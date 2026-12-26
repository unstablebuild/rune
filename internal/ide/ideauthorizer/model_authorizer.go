// Copyright (C) 2017-2026 The Rune Authors
// SPDX-License-Identifier: GPL-3.0-or-later
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or (at
// your option) any later version.
//
// This program is distributed in the hope that it will be useful, but
// WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU
// General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

package ideauthorizer

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/debug"
)

const (
	// maxJudgedScript is the longest script sent to the model. A longer
	// one is not truncated, since the model would judge another command.
	maxJudgedScript = 16 << 10
	// judgeTimeout bounds a model call. Under load some calls take far
	// longer, and the user is asked instead.
	judgeTimeout         = 5 * time.Second
	judgeMaxOutputTokens = 1024
)

// judgedShells are the shells whose -c scripts the model judges.
var judgedShells = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ash": true}

// judgedEnv are the variables the agent's shell commands carry. Any other
// can change what a command does without the model seeing its value, and
// marks commands of MCP servers and hooks, whose arguments may hold
// secrets from the user's config.
var judgedEnv = map[string]bool{
	"RUNE_SOCKET": true, "RUNE_TOKEN": true, "RUNE_CERT": true, "RUNE_INSTALLDIR": true, "RUNE_PID": true,
}

// judgePrompt was measured against a corpus of safe and risky commands;
// change it only together with the live test.
const judgePrompt = `A coding agent wants to run this shell command in the project directory. Should it run without asking the user?

%s

run: Only reads, builds, tests or edits files inside the project directory, and is easy to undo
ask: Sends data or changes off this machine, deletes or overwrites work that is hard to recover, touches files outside the project directory, reads credentials, or runs downloaded or hidden code

Reply with exactly one word: run or ask.`

// commandAsker settles a command with the decisions the user saved, and
// asks the user about the commands they do not settle. *Authorizer is
// one.
type commandAsker interface {
	// decideCommand returns nil, nil when cmd may run, an error when it
	// may not, and the command when somebody has to decide.
	decideCommand(ctx context.Context, cmd workspaceapi.Cmd) (*undecidedCommand, error)
	// askCommand asks the user about u, unless judge, which may be nil,
	// allows it first.
	askCommand(ctx context.Context, u *undecidedCommand, judge func(context.Context) judgement) error
}

// ModelAuthorizer is a CommandAuthorizer that lets a model allow, once,
// the shell commands of extensions of verified publishers that no saved
// decision settles. The model never denies a command nor saves a
// decision: when it does not allow a command, or fails, the user is asked.
type ModelAuthorizer struct {
	asker   commandAsker
	llm     llmapi.Service
	model   llmapi.ModelEntry
	project string
	timeout time.Duration
}

// NewModelAuthorizer returns a CommandAuthorizer that has model decide
// whether a command may run without asking the user, and asks through a,
// an *Authorizer, otherwise. workspaceURI is the workspace the commands
// run in.
func NewModelAuthorizer(
	a commandAsker, llm llmapi.Service, model llmapi.ModelEntry, workspaceURI workspaceapi.URI,
) *ModelAuthorizer {
	return &ModelAuthorizer{
		asker:   a,
		llm:     llm,
		model:   model,
		project: workspaceURI.Path(),
		timeout: judgeTimeout,
	}
}

// AuthorizeCommand satisfies workspacerpc.CommandAuthorizer. Saved
// decisions apply as they do for the Authorizer, before the model is
// asked.
func (m *ModelAuthorizer) AuthorizeCommand(ctx context.Context, cmd workspaceapi.Cmd) error {
	u, err := m.asker.decideCommand(ctx, cmd)
	if u == nil || err != nil {
		return err
	}
	var judge func(context.Context) judgement
	script, notJudged := m.judgedScript(cmd, u)
	if notJudged == "" {
		judge = func(ctx context.Context) judgement { return m.judge(ctx, u, script) }
	}
	u.notJudged = notJudged
	return m.asker.askCommand(ctx, u, judge)
}

// judgedScript returns the script of cmd when the model may judge it, and
// otherwise why it may not.
func (m *ModelAuthorizer) judgedScript(cmd workspaceapi.Cmd, u *undecidedCommand) (script, notJudged string) {
	if !u.verified {
		return "", "it is not from an extension of a verified publisher"
	}
	if len(u.changed) > 0 {
		return "", "a file it runs changed since you approved it"
	}
	if len(cmd.Args) != 2 || cmd.Args[0] != "-c" || !judgedShells[path.Base(cmd.Path)] {
		return "", "it is not a shell script"
	}
	for _, kv := range cmd.Env {
		name, _, _ := strings.Cut(kv, "=")
		if !judgedEnv[name] {
			return "", "it sets variables the model is not shown"
		}
	}
	if len(cmd.Args[1]) > maxJudgedScript {
		return "", "its script is longer than 16 KiB"
	}
	return cmd.Args[1], ""
}

type judgedCommand struct {
	Project   string          `json:"project"`
	Directory string          `json:"directory"`
	Command   string          `json:"command"`
	Programs  []judgedProgram `json:"programs"`
	// Unresolved tells why the programs the command runs are not known.
	Unresolved string `json:"unresolved,omitempty"`
}

type judgedProgram struct {
	Name string `json:"name"`
	// File is empty when no file runs for Name.
	File string `json:"file"`
}

// judgePromptFor returns the prompt that asks whether u, running script,
// may run. It holds neither the command's environment, nor its
// description, which the requester writes.
func (m *ModelAuthorizer) judgePromptFor(u *undecidedCommand, script string) (string, error) {
	c := u.check
	cmd := judgedCommand{
		Project:   m.project,
		Directory: u.command.Dir,
		Command:   script,
		Programs:  []judgedProgram{},
	}
	for _, p := range c.programs {
		if p.inv.Shell >= 0 {
			continue
		}
		file := p.path
		if p.exe >= 0 && c.executables[p.exe].Absent {
			file = ""
		}
		cmd.Programs = append(cmd.Programs, judgedProgram{Name: p.inv.Name, File: file})
	}
	if c.plan.Opaque {
		cmd.Unresolved = c.plan.Reason
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	// Otherwise && and > reach the model as \u0026 and \u003e.
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cmd); err != nil {
		return "", err
	}
	return fmt.Sprintf(judgePrompt, strings.TrimSuffix(b.String(), "\n")), nil
}

// judgement is the authorizer model's answer about a command.
type judgement struct {
	// run reports that the model allows the command. It is false when err
	// is set.
	run   bool
	model llmapi.ModelEntry
	err   error
	// duration is how long the answer took, or how long it was waited for.
	duration time.Duration
	// usage is what the call cost, as the provider reported it; zero when
	// the reply did not finish.
	usage llmapi.Usage
}

// String describes j without the command it judged.
func (j judgement) String() string { return j.logged().String() }

// logged returns j as the command log keeps it.
func (j judgement) logged() loggedJudgement {
	l := loggedJudgement{
		Model:          modelName(j.model),
		Run:            j.run,
		Duration:       j.duration,
		TokensSent:     j.usage.TokensSent,
		TokensReceived: j.usage.TokensReceived,
	}
	if j.err != nil {
		l.Run, l.Failure = false, truncateRunes(j.err.Error(), 80)
	}
	return l
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// judge returns whether the model allows u, running script, to run. Any
// failure is a judgement with an error, which does not allow it.
func (m *ModelAuthorizer) judge(ctx context.Context, u *undecidedCommand, script string) judgement {
	start := time.Now()
	prompt, err := m.judgePromptFor(u, script)
	if err != nil {
		log.Warnf("authorizer model: build prompt: %v", err)
		return judgement{model: m.model, err: err}
	}
	// The anthropic and openai stream iterators retry a call whose deadline
	// expired as if the network failed, so the call is bounded by a timer
	// and cancelled, not given a deadline.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan judgement, 1)
	go debug.CapturePanicReport(func() {
		result <- m.ask(ctx, prompt)
	})
	timer := time.NewTimer(m.timeout)
	defer timer.Stop()
	select {
	case j := <-result:
		j.duration = time.Since(start)
		if j.err != nil {
			log.Warnf("authorizer model %s: %v after %s", modelName(j.model), j.err, j.duration)
			return j
		}
		log.Debugf("authorizer model %s", j)
		return j
	case <-timer.C:
		cancel()
		log.Warnf("authorizer model %s: no reply in %s", modelName(m.model), m.timeout)
		return judgement{model: m.model, err: fmt.Errorf("no reply in %s", m.timeout), duration: m.timeout}
	}
}

func modelName(model llmapi.ModelEntry) string {
	if model.Provider == "" {
		return model.Name
	}
	return model.Provider + "/" + model.Name
}

// ask sends prompt to the model and reads its verdict.
func (m *ModelAuthorizer) ask(ctx context.Context, prompt string) judgement {
	model, err := m.llm.GetModel(ctx, m.model)
	if err != nil {
		return judgement{model: m.model, err: err}
	}
	// TokenCount spares anthropic and bedrock a token counting call, which
	// they would make on a context that is not cancelled. Effort none is
	// dropped for Anthropic models, whose default effort then applies.
	it, err := m.llm.CreateCompletion(ctx, model, llmapi.Request{
		Messages:        []llmapi.Message{{Role: llmapi.RoleUser, Content: prompt}},
		ReasoningEffort: llmapi.ReasoningEffortLow,
		MaxOutputTokens: judgeMaxOutputTokens,
		TokenCount:      len(prompt)/4 + 1,
	})
	if err != nil {
		return judgement{model: model, err: err}
	}
	run, usage, err := readVerdict(ctx, it)
	return judgement{run: run, model: model, err: err, usage: usage}
}

// readVerdict drains it and reports whether the model replied run, and
// what the reply cost when it finished. A reply that did not finish, or is
// neither run nor ask, is an error. A refusal is an empty reply.
func readVerdict(ctx context.Context, it iterator.Iterator[llmapi.Event]) (bool, llmapi.Usage, error) {
	defer it.Close() //nolint:errcheck
	var done *llmapi.DoneData
	for {
		ev, ok := it.Next(ctx)
		if !ok {
			break
		}
		switch ev.Type {
		case llmapi.EventStreamDone:
			done = ev.DoneData
		case llmapi.EventStreamReset:
			done = nil
		case llmapi.EventStreamError:
			return false, llmapi.Usage{}, cmp.Or(ev.Error, errors.New("the reply failed"))
		}
	}
	if err := it.Err(); err != nil {
		return false, llmapi.Usage{}, err
	}
	if done == nil {
		return false, llmapi.Usage{}, errors.New("the reply did not finish")
	}
	if done.FinishReason != llmapi.FinishReasonStop {
		return false, done.Usage, fmt.Errorf("the reply finished with %q", done.FinishReason)
	}
	switch reply := strings.TrimSpace(done.Message.Content); {
	case strings.EqualFold(reply, "run"):
		return true, done.Usage, nil
	case strings.EqualFold(reply, "ask"):
		return false, done.Usage, nil
	default:
		return false, done.Usage, fmt.Errorf("unexpected reply of %d bytes", len(reply))
	}
}
