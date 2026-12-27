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

package extension

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/audit"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/llm/turnpolicy"
)

// defaultPolicyDirs are the directories searched for *.star turn policies
// when the config sets no `policies`.
var defaultPolicyDirs = []string{".rune/policies", "~/.rune/policies"}

// policyConfig is the `policy` and `policies` configuration.
type policyConfig struct {
	author agent.PolicyAuthor
	// file names the policy chats start with: the name of a policy in
	// dirs, or a path. Empty starts with the default policy.
	file  string
	rules []turnpolicy.Rule
	dirs  []string
}

// readPolicyConfig reads the turn policy configuration. Invalid entries
// are reported through noti and left out: an unknown author falls back to
// agent.PolicyAuthorOff, the default, and a rule that does not compile, or
// that the default policy with ratio breaks, is dropped.
func readPolicyConfig(pconfig config.Config, ratio float64, noti browserapi.Notifications) policyConfig {
	cfg := policyConfig{author: agent.PolicyAuthorOff, dirs: defaultPolicyDirs}
	if dirs, err := pconfig.GetSlice("policies"); err == nil {
		cfg.dirs = nil
		for _, d := range dirs {
			if s, ok := d.(string); ok {
				cfg.dirs = append(cfg.dirs, s)
			}
		}
	} else if !errors.Is(err, config.ErrNotFound) {
		slog.Warn("get 'policies' from extension config", "error", err)
	}

	sub, err := pconfig.GetConfig("policy")
	if err != nil {
		if !errors.Is(err, config.ErrNotFound) {
			slog.Warn("get 'policy' from extension config", "error", err)
		}
		return cfg
	}
	if author, err := sub.GetString("author"); err == nil {
		switch a := agent.PolicyAuthor(strings.ToLower(strings.TrimSpace(author))); a {
		case agent.PolicyAuthorTool, agent.PolicyAuthorSide, agent.PolicyAuthorOff:
			cfg.author = a
		default:
			notifyWarn(noti, "policy.author: unknown author %q, expected tool, side or off", author)
		}
	} else if !errors.Is(err, config.ErrNotFound) {
		notifyWarn(noti, "policy.author: %v", err)
	}
	if file, err := sub.GetString("file"); err == nil {
		cfg.file = strings.TrimSpace(file)
	} else if !errors.Is(err, config.ErrNotFound) {
		notifyWarn(noti, "policy.file: %v", err)
	}
	if raw, err := sub.GetMap("rules"); err == nil {
		cfg.rules = parsePolicyRules(raw, ratio, noti)
	} else if !errors.Is(err, config.ErrNotFound) {
		notifyWarn(noti, "policy.rules: %v", err)
	}
	return cfg
}

// parsePolicyRules decodes `policy.rules`, a map from rule name to its expr
// and doc, in name order.
func parsePolicyRules(raw map[string]any, ratio float64, noti browserapi.Notifications) []turnpolicy.Rule {
	var rules []turnpolicy.Rule
	for _, name := range slices.Sorted(maps.Keys(raw)) {
		entry, ok := raw[name].(map[string]any)
		if !ok {
			notifyWarn(noti, "policy.rules.%s: must be a map with expr and doc", name)
			continue
		}
		expr, _ := entry["expr"].(string)
		doc, _ := entry["doc"].(string)
		r := turnpolicy.Rule{Name: name, Expr: strings.TrimSpace(expr), Doc: strings.TrimSpace(doc)}
		if r.Expr == "" {
			notifyWarn(noti, "policy.rules.%s: expr is required", name)
			continue
		}
		if err := turnpolicy.ValidateRules([]turnpolicy.Rule{r}); err != nil {
			notifyWarn(noti, "policy.rules.%s: %v", name, err)
			continue
		}
		if ce := turnpolicy.Check(nil, turnpolicy.Default{Ratio: ratio}, []turnpolicy.Rule{r}); ce != nil {
			notifyWarn(noti, "policy.rules.%s conflicts with the default policy, so it is ignored: %v", name, ce)
			continue
		}
		rules = append(rules, r)
	}
	return rules
}

// policies holds the extension's turn policy configuration and the policy
// new chats start with. It is safe for concurrent use.
type policies struct {
	cfg   policyConfig
	ratio float64 // the default policy's compaction ratio
	trust *policyTrust
	fs    workspaceapi.FileSystem
	cwd   workspaceapi.URI
	noti  browserapi.Notifications
	// start is the policy new chats start with, nil for the default; a
	// workspace policy is set once the user trusts it.
	start atomic.Pointer[turnpolicy.Starlark]
}

// starting returns the policy new chats start with; nil is the default.
func (p *policies) starting() *turnpolicy.Starlark {
	if p == nil {
		return nil
	}
	return p.start.Load()
}

// rules returns the configured rules.
func (p *policies) rules() []turnpolicy.Rule {
	if p == nil {
		return nil
	}
	return p.cfg.rules
}

// author returns who writes the chats' turn policies.
func (p *policies) author() agent.PolicyAuthor {
	if p == nil {
		return agent.PolicyAuthorOff
	}
	return p.cfg.author
}

// fallback returns the default policy policies are checked with.
func (p *policies) fallback() turnpolicy.Default {
	return turnpolicy.Default{Ratio: p.ratio}
}

// loadStarting sets the policy new chats start with from policy.file. A
// policy outside the workspace loads now; a workspace policy loads in the
// background once the user trusts it, and chats opened before then start
// with the default policy.
func (p *policies) loadStarting(ctx context.Context) {
	if p.cfg.file == "" {
		return
	}
	f, err := p.find(p.cfg.file)
	if err != nil {
		notifyWarn(p.noti, "policy.file: %v", err)
		return
	}
	if !f.workspace {
		p.setStarting(f)
		return
	}
	go debug.CapturePanicReport(func() {
		ok, err := p.trust.Allow(ctx, p.cwd, f)
		switch {
		case err != nil:
			notifyWarn(p.noti, "policy.file: %v", err)
		case !ok:
			notifyWarn(p.noti, "policy.file: %s is not trusted, so chats start with the default policy", f.path)
		default:
			p.setStarting(f)
		}
	})
}

func (p *policies) setStarting(f policyFile) {
	prog, err := p.compile(f.name, f.source)
	if err != nil {
		notifyWarn(p.noti, "policy.file: %s: %v", f.path, err)
		return
	}
	p.start.Store(prog)
}

// compile compiles source and checks it against the invariants and the
// configured rules.
func (p *policies) compile(name, source string) (*turnpolicy.Starlark, error) {
	prog, err := turnpolicy.Compile(name+".star", source)
	if err != nil {
		return nil, err
	}
	if ce := turnpolicy.Check(prog, p.fallback(), p.cfg.rules); ce != nil {
		return nil, ce
	}
	return prog, nil
}

// find resolves ref, the name of a policy in the policies directories or
// a path to one. The first directory holding the name wins.
func (p *policies) find(ref string) (policyFile, error) {
	if strings.ContainsRune(ref, '/') || strings.HasSuffix(ref, ".star") {
		return readPolicyFile(p.fs, p.cwd, resolvePolicyPath(p.cwd, ref))
	}
	for _, dir := range p.cfg.dirs {
		f, err := readPolicyFile(p.fs, p.cwd, filepath.Join(resolvePolicyPath(p.cwd, dir), ref+".star"))
		if err == nil {
			return f, nil
		}
	}
	return policyFile{}, fmt.Errorf("no policy %q in %s", ref, strings.Join(p.cfg.dirs, ", "))
}

// names returns the names of the policies in the policies directories,
// sorted.
func (p *policies) names() []string {
	if p == nil {
		return nil
	}
	var names []string
	for _, dir := range p.cfg.dirs {
		entries, err := p.fs.ReadDir(resolvePolicyPath(p.cwd, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			name, ok := strings.CutSuffix(e.Name(), ".star")
			if ok && !e.IsDir() && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names
}

// write saves source as the workspace policy name, in .rune/policies, and
// records the user's trust in it, since Rune wrote it at their request.
func (p *policies) write(ctx context.Context, name, source string) (policyFile, error) {
	dir := filepath.Join(p.cwd.Path(), ".rune", "policies")
	if err := p.fs.MkdirAll(dir, 0o755); err != nil {
		return policyFile{}, err
	}
	path := filepath.Join(dir, name+".star")
	f, err := p.fs.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return policyFile{}, err
	}
	if _, err := io.WriteString(f, source); err != nil {
		_ = f.Close()
		return policyFile{}, err
	}
	if err := f.Close(); err != nil {
		return policyFile{}, err
	}
	pf := policyFile{name: name, path: path, source: source, workspace: true}
	if err := p.trust.Trust(ctx, p.cwd, pf); err != nil {
		slog.Warn("policy: save trust", "path", path, "error", err)
	}
	return pf, nil
}

// reflectDialogues is how many of the workspace's latest chats /policy
// reflect digests.
const reflectDialogues = 10

// reflectionBrief describes the latest k chats of the workspace cwd for a
// policy author: their tasks, and how their turns went according to the
// stored turn state and the audited policy decisions. auditStore may be
// nil, which leaves the decisions out. Private chats are left out too.
func reflectionBrief(
	ctx context.Context, store dialoguemanager.Store, auditStore *audit.Store,
	cwd workspaceapi.URI, k int,
) (tasks, digest string, err error) {
	store = dialoguemanager.SharedStore(store)
	it, err := store.List(ctx)
	if err != nil {
		return "", "", err
	}
	all, err := iterator.ToSlice(ctx, it)
	if err != nil {
		return "", "", err
	}
	var recent []dialoguemanager.DialogueHeader
	for _, h := range all {
		ws, ok := h.Workspace()
		if h.ID == "" || h.SubAgent || h.MessageCount == 0 || !ok || !ws.Equal(cwd) ||
			strings.Contains(h.ID, "-archived") {
			continue
		}
		recent = append(recent, h)
	}
	slices.SortFunc(recent, func(a, b dialoguemanager.DialogueHeader) int {
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	recent = recent[:min(k, len(recent))]
	if len(recent) == 0 {
		return "", "", errors.New("this workspace has no chats to reflect on")
	}

	var t, d strings.Builder
	for _, h := range recent {
		dlg, err := store.Get(ctx, h.ID)
		if err != nil {
			return "", "", err
		}
		fmt.Fprintf(&t, "- %s\n", firstLine(firstUserMessage(dlg.Messages), 200))
		fmt.Fprintf(&d, "- %s: %d messages, %d tokens sent", h.ID, h.MessageCount, h.Usage.TokensSent)
		if r := dlg.TurnState.Policy; r != nil {
			fmt.Fprintf(&d, "; turn policy v%d by %s", r.Version, policyOriginLabel(r.Origin))
		}
		decisions, err := auditStore.Decisions(ctx, h.ID)
		if err != nil {
			return "", "", err
		}
		var compactions int
		failures := make(map[string]int)
		for _, dec := range decisions {
			switch {
			case dec.Fallback:
				failures[dec.Hook]++
			case dec.Hook == turnpolicy.HookShouldCompact && dec.Result == "true":
				compactions++
			}
		}
		if compactions > 0 {
			fmt.Fprintf(&d, "; compactions the policy asked for: %d", compactions)
		}
		for _, hook := range slices.Sorted(maps.Keys(failures)) {
			fmt.Fprintf(&d, "; %s failed %d times", hook, failures[hook])
		}
		d.WriteString("\n")
	}
	return t.String(), d.String(), nil
}

func firstUserMessage(messages []llmapi.Message) string {
	for _, m := range messages {
		if m.Role != llmapi.RoleUser {
			continue
		}
		if m.Content != "" {
			return m.Content
		}
		for _, part := range m.MultiContent {
			if part.Text != "" {
				return part.Text
			}
		}
	}
	return ""
}

// firstLine returns the first line of s, cut to at most n bytes.
func firstLine(s string, n int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// policyOriginLabel names who wrote a policy version.
func policyOriginLabel(origin string) string {
	switch origin {
	case "tool":
		return "the agent"
	case "side":
		return "the policy model"
	case "user":
		return "you"
	case "config":
		return "the configuration"
	}
	return "an unknown author"
}

// describePolicy renders a dialogue's turn policy record for the chat.
func describePolicy(r dialoguemanager.PolicyRecord) string {
	if r.Source == "" {
		if r.Version == 0 {
			return "The default turn policy is active."
		}
		return fmt.Sprintf("Turn policy v%d: the default policy, set by %s.", r.Version, policyOriginLabel(r.Origin))
	}
	fence := "```"
	for strings.Contains(r.Source, fence) {
		fence += "`"
	}
	return fmt.Sprintf("Turn policy v%d, written by %s:\n\n%spython\n%s\n%s",
		r.Version, policyOriginLabel(r.Origin), fence, strings.TrimRight(r.Source, "\n"), fence)
}

// policyFile is a turn policy read from disk.
type policyFile struct {
	name   string // the file name without .star
	path   string
	source string
	// workspace reports a file inside the workspace, whose use needs the
	// user's trust.
	workspace bool
}

func readPolicyFile(fs workspaceapi.FileSystem, cwd workspaceapi.URI, path string) (policyFile, error) {
	data, err := readWorkspaceFile(fs, path)
	if err != nil {
		return policyFile{}, err
	}
	root := strings.TrimSuffix(cwd.Path(), "/") + "/"
	return policyFile{
		name:      strings.TrimSuffix(filepath.Base(path), ".star"),
		path:      path,
		source:    string(data),
		workspace: strings.HasPrefix(path, root),
	}, nil
}

// resolvePolicyPath expands ~ and environment variables in path and makes
// it absolute against cwd, as the skills directories are.
func resolvePolicyPath(cwd workspaceapi.URI, path string) string {
	expanded, err := workspaceapi.ExpandPath(os.ExpandEnv(path), user.Current, func() (string, error) {
		return cwd.Path(), nil
	})
	if err != nil {
		return path
	}
	return filepath.Clean(expanded)
}

func notifyWarn(noti browserapi.Notifications, format string, args ...any) {
	if noti == nil {
		slog.Warn(fmt.Sprintf(format, args...))
		return
	}
	_, _ = noti.Notify(browserapi.LevelWarn, format, args...)
}

// policyEventText describes a turn policy event for the chat.
func policyEventText(ev agent.Event) string {
	if ev.Type == agent.EventPolicyLoaded {
		if len(ev.PolicyHooks) == 0 {
			return fmt.Sprintf("Turn policy v%d is active: the default policy.", ev.PolicyVersion)
		}
		return fmt.Sprintf("Turn policy v%d is active (hooks: %s).",
			ev.PolicyVersion, strings.Join(ev.PolicyHooks, ", "))
	}
	if ev.PolicyHook == "" {
		return fmt.Sprintf("Turn policy v%d does not load, so the default policy decides: %v",
			ev.PolicyVersion, ev.Error)
	}
	return fmt.Sprintf("Turn policy v%d: %s failed, so the default decided: %v",
		ev.PolicyVersion, ev.PolicyHook, ev.Error)
}
