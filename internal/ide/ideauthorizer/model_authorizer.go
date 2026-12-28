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
	"io"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/rune-go-sdk/api/extensionapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/debug"
)

const (
	// maxJudgedScript is the longest script sent to the model. A longer
	// one is not truncated, since the model would judge another command.
	maxJudgedScript = 16 << 10
	// judgeTimeout bounds a judgement, the files the model reads included.
	// Under load some calls take far longer, and the user is asked instead.
	judgeTimeout = 15 * time.Second
	// judgeMaxOutputTokens leaves room for the thinking of a model that
	// asks, and words why: with 1024, Haiku ran out on 2 of 360 commands.
	judgeMaxOutputTokens = 2048
	// judgeMaxTurns bounds the replies of a judgement, each of which may
	// read files, so that a model that keeps reading is asked about once.
	judgeMaxTurns = 6
	// maxReadBytes bounds what one read_file call returns; the model reads
	// on from an offset.
	maxReadBytes = 32 << 10
	readFileTool = "read_file"
	// maxModelReasonRunes bounds why the model asks, which prompts show.
	maxModelReasonRunes = 200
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

// judgePrompt leaves the decision to the model: it says what the user cares
// about and what the model cannot see, not which commands to allow. Measure
// a change with the live test.
const judgePrompt = `A coding agent wants to run this shell command. Should it run without asking the user?

%s

You decide. The user is busy with something else, trusts the agent with the everyday work on the project, such as editing, building, testing, committing and cleaning up, and wants to be asked only about what they would want a say in. Be mindful of destructive changes: think of what would be lost if the command is wrong, and whether it could be recovered or made again. Be mindful too of what leaves this machine, of credentials, and of code that hides what it does. You will seldom have proof: go by what is likely, and by how bad it would be to be wrong.

memory_directory, when given, belongs to the agent, which keeps a .go file and a _test.go file there for each of its memories. Tending them is its own job, which the user does not follow: it adds, rewrites, merges and deletes memories all day. Losing a few matters little; losing them all would.

You are not shown what the files the command runs hold, such as a script. When that matters, read them with ` + readFileTool + `, which reads any file of the machine.

Reply with run alone, or with ask: followed by at most 20 words of plain text that tell the user what to look at before they decide.`

// changedNote follows the command in judgePrompt when executables it runs
// changed.
const changedNote = `The files under "changed" run in commands the user approved, and changed since, as a rebuild or an upgrade does.`

// debuggerNote follows a request to the debugger in judgePrompt.
const debuggerNote = `This is a request to the editor's debugger, not a shell command. launch starts the program after --, or builds and starts it when it is a package. attach takes control of a process that is already running, whose command line --process shows, and with --connect, of what the debug adapter listening there debugs. -e sets variables of the program's environment. --set passes arguments to the debug adapter, and some of those run commands. Debugging is part of the everyday work. Once this is allowed, the agent can pause the program, change its memory and run code in it without being asked about again.`

// renewPrompt asks about a command the user already approved, of which
// only executables changed. Judged as a new command, an approved git push
// would be asked about after every upgrade of git.
const renewPrompt = `The user already approved this command for a coding agent, to run without asking. Since then, the files under "changed", which it runs, changed. That is nearly always a rebuild, an edit of the user's own script, or an upgrade by a package manager or the system. Should it still run without asking the user, or does anything here suggest something else, which they would want to see first?

%s

You decide, about the changes only: the user already accepted what the command does. Nothing here can prove what changed a file, and neither can the user, who is shown the same facts, so go by what is likely. Be mindful of a program replaced by what nobody would expect there, and of a script that now does more than it should.

links_to is where the file links now; where it linked before is not known. ` + readFileTool + ` reads any file of the machine, such as a changed script, and reports a compiled program as not a text file.

Reply with run alone, or with ask: followed by at most 20 words of plain text that tell the user what about the change to look at before they decide.`

// commandAsker settles a command with the decisions the user saved, and
// asks the user about the commands they do not settle. *Authorizer is
// one.
type commandAsker interface {
	// decideCommand returns nil, nil when cmd may run under perm, an
	// error when it may not, and the command when somebody has to decide.
	decideCommand(
		ctx context.Context, cmd workspaceapi.Cmd, perm extensionapi.Permission,
	) (*undecidedCommand, error)
	// askCommand asks the user about u, unless judge, which may be nil,
	// allows it first.
	askCommand(ctx context.Context, u *undecidedCommand, judge func(context.Context) judgement) error
}

// ModelAuthorizer is a CommandAuthorizer that lets a model allow, once,
// the shell commands of extensions that no saved decision settles. The model never denies a command nor saves a
// decision: when it does not allow a command, or fails, the user is asked.
type ModelAuthorizer struct {
	asker   commandAsker
	llm     llmapi.Service
	model   llmapi.ModelEntry
	project string
	memory  string
	files   hostFiles
	timeout time.Duration
}

// hostFiles reads the files of the workspace host for the model.
type hostFiles interface {
	Open(path string) (workspaceapi.File, error)
	Readlink(path string) (string, error)
}

// NewModelAuthorizer returns a CommandAuthorizer that has model decide
// whether a command may run without asking the user, and asks through a,
// an *Authorizer, otherwise. workspaceURI is the workspace the commands
// run in; files reads the files of its host, which the model may read any
// of. memoryDir, the agent's memory directory on that host, is as much in
// scope as the project, and is empty when there is none.
func NewModelAuthorizer(
	a commandAsker, llm llmapi.Service, model llmapi.ModelEntry, workspaceURI workspaceapi.URI,
	files hostFiles, memoryDir string,
) *ModelAuthorizer {
	return &ModelAuthorizer{
		asker:   a,
		llm:     llm,
		model:   model,
		project: workspaceURI.Path(),
		memory:  memoryDir,
		files:   files,
		timeout: judgeTimeout,
	}
}

// AuthorizeCommand satisfies workspacerpc.CommandAuthorizer. Saved
// decisions apply as they do for the Authorizer, before the model is
// asked.
func (m *ModelAuthorizer) AuthorizeCommand(ctx context.Context, cmd workspaceapi.Cmd) error {
	return m.authorize(ctx, cmd, extensionapi.PermissionExecute)
}

// AuthorizeDebugger returns whether a request to the debugger may go
// ahead, as Authorizer.AuthorizeDebugger does, once the model was asked.
func (m *ModelAuthorizer) AuthorizeDebugger(ctx context.Context, cmd workspaceapi.Cmd) error {
	return m.authorize(ctx, cmd, extensionapi.PermissionDebugger)
}

func (m *ModelAuthorizer) authorize(
	ctx context.Context, cmd workspaceapi.Cmd, perm extensionapi.Permission,
) error {
	u, err := m.asker.decideCommand(ctx, cmd, perm)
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
	if u.ext.Plugin {
		return "", "it is not from an extension"
	}
	if u.perm == extensionapi.PermissionDebugger {
		script = shellJoin(cmd.Path, cmd.Args)
		if len(script) > maxJudgedScript {
			return "", "it is longer than 16 KiB"
		}
		return script, ""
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
	Project string `json:"project"`
	Memory  string `json:"memory_directory,omitempty"`
	// Directory is where the command starts.
	Directory string          `json:"directory"`
	Command   string          `json:"command"`
	Programs  []judgedProgram `json:"programs"`
	// Unresolved tells why the programs the command runs are not known.
	Unresolved string `json:"unresolved,omitempty"`
	// Changed are the executables whose contents changed since the user
	// approved commands that run them, and Now tells how long ago.
	Changed []judgedChange `json:"changed,omitempty"`
	Now     string         `json:"now,omitempty"`
}

type judgedChange struct {
	File string `json:"file"`
	// ApprovedCommands are the commands the user approved that run File.
	ApprovedCommands []string      `json:"approved_commands"`
	Approved         judgedVersion `json:"approved"`
	Current          judgedVersion `json:"current"`
}

type judgedVersion struct {
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	// LinksTo is where the file points when it is a symbolic link, which
	// for many package managers names the version installed. It is only
	// known of the current version.
	LinksTo string `json:"links_to,omitempty"`
}

func newJudgedVersion(f ExecutableFingerprint) judgedVersion {
	return judgedVersion{Size: f.Size, Modified: f.ModTime.UTC().Format(time.RFC3339)}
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
		Memory:    m.memory,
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
	debugger := u.perm == extensionapi.PermissionDebugger
	if c.plan.Opaque && !debugger {
		cmd.Unresolved = c.plan.Reason
	}
	for _, change := range c.executableChanges(u.changed) {
		judged := judgedChange{
			File:             change.Path,
			ApprovedCommands: change.Scopes,
			Approved:         newJudgedVersion(change.Old),
			Current:          newJudgedVersion(change.New),
		}
		if m.files != nil {
			// Most files are no links, which is an error too.
			judged.Current.LinksTo, _ = m.files.Readlink(change.Path)
		}
		cmd.Changed = append(cmd.Changed, judged)
		cmd.Now = time.Now().UTC().Format(time.RFC3339)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	// Otherwise && and > reach the model as \u0026 and \u003e.
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cmd); err != nil {
		return "", err
	}
	described := strings.TrimSuffix(b.String(), "\n")
	switch {
	case u.renew:
		return fmt.Sprintf(renewPrompt, described), nil
	case debugger:
		return fmt.Sprintf(judgePrompt, described+"\n\n"+debuggerNote), nil
	case len(cmd.Changed) > 0:
		return fmt.Sprintf(judgePrompt, described+"\n\n"+changedNote), nil
	default:
		return fmt.Sprintf(judgePrompt, described), nil
	}
}

// judgement is the authorizer model's answer about a command.
type judgement struct {
	// run reports that the model allows the command. It is false when err
	// is set.
	run bool
	// reason tells why the model asks the user, in its words, on one
	// line. It may be empty when the model asks.
	reason string
	model  llmapi.ModelEntry
	err    error
	// duration is how long the answer took, or how long it was waited for.
	duration time.Duration
	// usage is what the calls cost, as the provider reported it, over the
	// replies that finished.
	usage llmapi.Usage
	// reads counts the files the model read.
	reads int
}

// String describes j without the command it judged.
func (j judgement) String() string { return j.logged().String() }

// logged returns j as the command log keeps it.
func (j judgement) logged() loggedJudgement {
	l := loggedJudgement{
		Model:          modelName(j.model),
		Run:            j.run,
		Reason:         j.reason,
		Duration:       j.duration,
		Reads:          j.reads,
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
		result <- m.ask(ctx, prompt, cmp.Or(u.command.Dir, m.project))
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

// ask sends prompt to the model, answers the files it asks to read, and
// reads its verdict. dir is where the command starts, which relative
// paths are read from.
func (m *ModelAuthorizer) ask(ctx context.Context, prompt, dir string) judgement {
	model, err := m.llm.GetModel(ctx, m.model)
	if err != nil {
		return judgement{model: m.model, err: err}
	}
	j := judgement{model: model}
	messages := []llmapi.Message{{Role: llmapi.RoleUser, Content: prompt}}
	for range judgeMaxTurns {
		// TokenCount spares anthropic and bedrock a token counting call, which
		// they would make on a context that is not cancelled. The effort is
		// the authorizer alias's, which is low unless the user sets one.
		it, err := m.llm.CreateCompletion(ctx, model, llmapi.Request{
			Messages:        messages,
			Tools:           []llmapi.Tool{readFileDefinition()},
			MaxOutputTokens: judgeMaxOutputTokens,
			TokenCount:      estimateTokens(messages),
		})
		if err != nil {
			j.err = err
			return j
		}
		done, err := readReply(ctx, it)
		if done != nil {
			j.usage.TokensSent += done.Usage.TokensSent
			j.usage.TokensReceived += done.Usage.TokensReceived
		}
		if err != nil {
			j.err = err
			return j
		}
		// Providers differ in the finish reason of a reply that calls tools.
		if len(done.Message.ToolCalls) > 0 {
			reply := done.Message
			reply.Role = llmapi.RoleAssistant
			messages = append(messages, reply)
			for _, tc := range done.Message.ToolCalls {
				j.reads++
				messages = append(messages, llmapi.Message{
					Role: llmapi.RoleTool, ToolCallID: tc.ID, Content: m.runTool(tc, dir),
				})
			}
			continue
		}
		j.run, j.reason, j.err = verdict(done)
		return j
	}
	j.err = fmt.Errorf("no verdict after %d replies", judgeMaxTurns)
	return j
}

func estimateTokens(messages []llmapi.Message) int {
	n := 0
	for _, msg := range messages {
		n += len(msg.Content)
		for _, tc := range msg.ToolCalls {
			n += len(tc.Function.Arguments)
		}
	}
	return n/4 + 1
}

func readFileDefinition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: readFileTool,
			Description: fmt.Sprintf("Read a text file of the machine the command runs on. A relative path "+
				"is relative to the directory the command starts in. Returns at most %d bytes from offset.",
				maxReadBytes),
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":   map[string]any{"type": "string"},
					"offset": map[string]any{"type": "integer", "description": "byte offset to read from"},
				},
				"required":             []string{"path"},
				"additionalProperties": false,
			},
		},
	}
}

// runTool answers a tool call of the model. A failure is the answer, for
// the model to judge with.
func (m *ModelAuthorizer) runTool(tc llmapi.ToolCall, dir string) string {
	if tc.Function.Name != readFileTool {
		return fmt.Sprintf("error: unknown tool %q; the only tool is %s", tc.Function.Name, readFileTool)
	}
	var args struct {
		Path   string `json:"path"`
		Offset int64  `json:"offset"`
	}
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil || args.Path == "" {
		return "error: expected {\"path\": \"...\", \"offset\": 0}"
	}
	if m.files == nil {
		return "error: files cannot be read"
	}
	p := args.Path
	if !path.IsAbs(p) {
		p = path.Join(dir, p)
	}
	content, err := m.readFile(p, max(args.Offset, 0))
	if err != nil {
		return "error: " + err.Error()
	}
	return content
}

func (m *ModelAuthorizer) readFile(p string, offset int64) (string, error) {
	f, err := m.files.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck
	if offset > 0 {
		if _, err := io.CopyN(io.Discard, f, offset); err != nil {
			if errors.Is(err, io.EOF) {
				return "", fmt.Errorf("%s is shorter than offset %d", p, offset)
			}
			return "", err
		}
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxReadBytes+1))
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(buf, 0) >= 0 {
		return "", fmt.Errorf("%s is not a text file", p)
	}
	if len(buf) <= maxReadBytes {
		return string(buf), nil
	}
	return fmt.Sprintf("%s\n[truncated; read on from offset %d]", buf[:maxReadBytes], offset+maxReadBytes), nil
}

// readReply drains it and returns the reply, when it finished.
func readReply(ctx context.Context, it iterator.Iterator[llmapi.Event]) (*llmapi.DoneData, error) {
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
			return nil, cmp.Or(ev.Error, errors.New("the reply failed"))
		}
	}
	if err := it.Err(); err != nil {
		return nil, err
	}
	if done == nil {
		return nil, errors.New("the reply did not finish")
	}
	return done, nil
}

// verdict reports whether done replies run and, when it asks, why. The
// reply starts with run or ask, and what follows explains it, unless it
// goes on with the sentence the word began, as in "run it only after".
// Any other reply, or one that did not stop, is an error. A refusal is an
// empty reply.
func verdict(done *llmapi.DoneData) (run bool, reason string, err error) {
	if done.FinishReason != llmapi.FinishReasonStop {
		return false, "", fmt.Errorf("the reply finished with %q", done.FinishReason)
	}
	reply := strings.TrimSpace(done.Message.Content)
	end := strings.IndexFunc(reply, func(r rune) bool { return !unicode.IsLetter(r) })
	if end < 0 {
		end = len(reply)
	}
	const separators = ":.,;-–—"
	word, rest := strings.ToLower(reply[:end]), strings.TrimLeft(reply[end:], " \t")
	if r, _ := utf8.DecodeRuneInString(rest); rest != "" && !unicode.IsSpace(r) && !strings.ContainsRune(separators, r) {
		word = ""
	}
	switch word {
	case "run":
		return true, "", nil
	case "ask":
		rest = strings.TrimLeftFunc(rest, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune(separators, r)
		})
		return false, oneLine(rest, maxModelReasonRunes), nil
	default:
		return false, "", fmt.Errorf("unexpected reply of %d bytes", len(reply))
	}
}
