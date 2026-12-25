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

package agentools

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-dap"
	"github.com/unstablebuild/rune-go-sdk/api/debugapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/utf8validate"
	"unstable.build/rune/internal/debug"
)

const (
	// debuggerCommandTimeout bounds the adapter requests of a command,
	// on top of the time it waits for the program.
	debuggerCommandTimeout = time.Minute

	defaultStackLevels  = 20
	maxStackLevels      = 200
	maxVariableDepth    = 3
	maxVariableCount    = 500
	maxThreads          = 50
	maxModules          = 100
	maxLoadedSources    = 200
	defaultInstructions = 20
	maxInstructions     = 200
	defaultMemoryBytes  = 64
	maxMemoryBytes      = 4096
	evaluateRunes       = 20000
	labelRunes          = 80
)

// debuggerClientCapabilities tell adapters to use 1-based lines and
// columns and file paths, as read_file does.
var debuggerClientCapabilities = debugapi.ClientCapabilities{
	ClientID:                  "rune",
	ClientName:                "Rune Agent",
	LinesStartAt1:             true,
	ColumnsStartAt1:           true,
	PathFormat:                "path",
	SupportsVariableType:      true,
	SupportsVariablePaging:    true,
	SupportsMemoryReferences:  true,
	SupportsProgressReporting: true,
}

// reservedSetKeys are launch and attach arguments that have their own
// syntax, so --set cannot override them.
var reservedSetKeys = map[string]string{
	"program":     "pass the program as an argument",
	"args":        "pass the program's arguments after it",
	"cwd":         "use --cwd",
	"env":         "use -e KEY=VALUE",
	"stopOnEntry": "use --stop-on-entry",
	"noDebug":     "the program always runs under the debugger",
	"processId":   "pass the pid as an argument",
}

var (
	errNoSession      = errors.New("no active session; run launch or attach")
	errDebuggerClosed = errors.New("the debugger is closed because the chat ended")
)

// Debugger is the debugger tool: it drives Debug Adapter Protocol
// sessions through the IDE's debug adapters. Every agent that calls it
// gets its own session and breakpoints, keyed by the agent's dialogue
// ID, so sub-agents do not drive each other's programs.
type Debugger struct {
	dbg         debugapi.Debugger
	fs          workspaceapi.FileSystem
	cwd         workspaceapi.URI
	languages   []string
	dialogueID  string
	description string

	mu    sync.Mutex
	chats map[string]*debugChat
	// approvals holds the programs the user allowed for the rest of
	// the chat, by launchSpec.approvalKey.
	approvals map[string]bool
	closed    bool
}

var _ agent.Tool = (*Debugger)(nil)

// NewDebugger returns a debugger tool over dbg for the given language
// IDs, those with a configured debug adapter. fs reads source files and
// cwd is the workspace root that relative paths resolve against.
// dialogueID names the session of calls whose context carries no
// dialogue ID. The tool owns dbg: Close closes it when it is an
// io.Closer.
func NewDebugger(
	dbg debugapi.Debugger, fs workspaceapi.FileSystem, cwd workspaceapi.URI,
	languages []string, dialogueID string,
) *Debugger {
	languages = slices.Clone(languages)
	slices.Sort(languages)
	languages = slices.Compact(languages)
	return &Debugger{
		dbg:         dbg,
		fs:          fs,
		cwd:         cwd,
		languages:   languages,
		dialogueID:  dialogueID,
		description: debuggerDescription(languages),
		chats:       make(map[string]*debugChat),
		approvals:   make(map[string]bool),
	}
}

type debuggerArgs struct {
	Command     []string `json:"command"`
	YieldTimeMs *int     `json:"yield_time_ms"`
}

// Definition satisfies agent.Tool.
func (t *Debugger) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name:        "debugger",
			Description: t.description,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "The debugger command and its arguments, one array element per argument.",
					},
					"yield_time_ms": map[string]any{
						"type": []string{"number", "null"},
						"description": "How long a command that runs the program waits for it to stop or exit " +
							"before returning with state running (default 10000, 250 to 60000).",
					},
				},
				"required":             []string{"command"},
				"additionalProperties": false,
			},
		},
	}
}

// Summary satisfies agent.Tool.
func (t *Debugger) Summary(arguments string) string {
	var args debuggerArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return strings.Join(args.Command, " ")
}

// NeedsDeterministicOrder satisfies agent.Tool: commands act on the
// state of one program, so their order matters.
func (t *Debugger) NeedsDeterministicOrder() bool { return true }

// Execute satisfies agent.Tool.
func (t *Debugger) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args debuggerArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return debuggerError("", fmt.Errorf("invalid arguments: %w", err))
	}
	if len(args.Command) == 0 {
		return debuggerError("", errors.New(`command is required, e.g. ["status"]`))
	}
	name := args.Command[0]
	cmd, ok := debuggerCommands[name]
	if !ok {
		return debuggerError("", fmt.Errorf("unknown command %q; the commands are: %s",
			name, strings.Join(slices.Sorted(maps.Keys(debuggerCommands)), ", ")))
	}
	p, err := parseDebuggerArgs(args.Command[1:], cmd.flags, cmd.stopAfter)
	if err == nil && (len(p.pos) < cmd.minPos || (cmd.maxPos >= 0 && len(p.pos) > cmd.maxPos)) {
		err = errors.New("wrong number of arguments")
	}
	if err != nil {
		return debuggerError(name, fmt.Errorf("%w\nusage: %s", err, cmd.usage))
	}
	c, err := t.chat(ctx)
	if err != nil {
		return debuggerError(name, err)
	}
	c.cmdMu.Lock()
	defer c.cmdMu.Unlock()

	call := &debuggerCall{name: name, c: c, p: p, yield: debuggerYield(args.YieldTimeMs)}
	// Commands that start a program bound their requests themselves,
	// after the user approves it.
	if !cmd.approves {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, call.yield+debuggerCommandTimeout)
		defer cancel()
	}
	out, err := cmd.run(t, ctx, call)
	if err != nil {
		return debuggerError(name, err)
	}
	return agent.ToolResult{Content: utf8validate.Sanitize(out)}
}

// Close ends every session the tool started and then closes its
// debugger client. It returns without waiting for them to end, and
// later calls fail. It is safe to call more than once.
func (t *Debugger) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	var sessions []*debugSession
	for _, c := range t.chats {
		if s := c.current(); s != nil {
			sessions = append(sessions, s)
		}
	}
	t.mu.Unlock()
	go debug.CapturePanicReport(func() {
		var wg sync.WaitGroup
		for _, s := range sessions {
			wg.Add(1)
			go debug.CapturePanicReport(func() {
				defer wg.Done()
				s.teardown()
			})
		}
		wg.Wait()
		// Closing the client also ends, on the host, any session whose
		// teardown did not get through.
		if closer, ok := t.dbg.(io.Closer); ok {
			_ = closer.Close()
		}
	})
}

func (t *Debugger) chat(ctx context.Context) (*debugChat, error) {
	id := agent.DialogueIDFromContext(ctx)
	if id == "" {
		id = t.dialogueID
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, errDebuggerClosed
	}
	c := t.chats[id]
	if c == nil {
		c = &debugChat{files: make(map[string][]*sourceBreakpoint)}
		t.chats[id] = c
	}
	return c, nil
}

func debuggerYield(ms *int) time.Duration {
	if ms == nil {
		return debuggerDefaultYield
	}
	return min(max(time.Duration(*ms)*time.Millisecond, debuggerMinYield), debuggerMaxYield)
}

func debuggerError(command string, err error) agent.ToolResult {
	msg := "error: "
	if command != "" {
		msg += command + ": "
	}
	return agent.ToolResult{Content: msg + adapterMessage(err), IsError: true}
}

// displayPath returns path relative to the workspace root when it is
// inside it, and as is otherwise.
func (t *Debugger) displayPath(path string) string {
	if path == "" || !filepath.IsAbs(path) {
		return path
	}
	rel, err := filepath.Rel(t.cwd.Path(), path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return rel
}

// frameLocation returns where f is as path:line, or the source name
// and its reference when the source has no path.
func (t *Debugger) frameLocation(f dap.StackFrame) string {
	src := f.Source
	if src == nil || (src.Path == "" && src.Name == "") {
		return "(no source)"
	}
	loc := t.displayPath(src.Path)
	if loc == "" {
		loc = src.Name
	}
	if f.Line > 0 {
		loc += ":" + strconv.Itoa(f.Line)
	}
	if src.Path == "" && src.SourceReference > 0 {
		loc += fmt.Sprintf(" [source-ref %d]", src.SourceReference)
	}
	return loc
}

// parseLocation parses file:line, resolving the file as read_file does.
func (t *Debugger) parseLocation(arg string) (string, int, error) {
	i := strings.LastIndex(arg, ":")
	if i <= 0 {
		return "", 0, fmt.Errorf("%q is not file:line, e.g. path/to/file:40", arg)
	}
	line, err := strconv.Atoi(arg[i+1:])
	if err != nil || line < 1 {
		return "", 0, fmt.Errorf("%q is not file:line with a line from 1, e.g. path/to/file:40", arg)
	}
	return resolvePath(t.cwd, arg[:i]), line, nil
}

func baseName(path string) string {
	return filepath.Base(path)
}

// approve asks the user to allow starting spec, unless they already
// allowed it for the rest of the chat. The debug adapter starts
// programs with the IDE's own executor, so they skip the approval that
// shell commands go through.
func (t *Debugger) approve(ctx context.Context, spec launchSpec) error {
	key := spec.approvalKey()
	t.mu.Lock()
	ok := t.approvals[key]
	t.mu.Unlock()
	if ok {
		return nil
	}
	prompter := agent.PrompterFromContext(ctx)
	if prompter == nil {
		return errors.New("starting a program under the debugger needs the user's approval, and there is no one to ask")
	}
	resp, err := prompter.Prompt(ctx, agent.PromptRequest{
		Title:  spec.promptTitle(),
		Header: "debugger",
		Body:   spec.promptBody(),
		Kind:   agent.PromptKindPermission,
		Options: []agent.PromptOption{
			{Value: "once", Label: "Allow once", Description: "Allow it this time"},
			{Value: "chat", Label: "Allow in this chat",
				Description: "Don't ask again for this program until the chat ends"},
			{Value: "deny", Label: "Deny", Description: "Don't start it"},
		},
	})
	if err == nil && len(resp.Values) > 0 {
		switch resp.Values[0] {
		case "once":
			return nil
		case "chat":
			t.mu.Lock()
			t.approvals[key] = true
			t.mu.Unlock()
			return nil
		}
	}
	return errors.New("the user did not allow it; ask them how to proceed")
}

// launchSpec is what a launch or attach command asked for, kept to
// restart it.
type launchSpec struct {
	lang string
	// mode is "launch" or "attach".
	mode        string
	program     string
	args        []string
	env         []string
	cwd         string
	stopOnEntry bool
	pid         int
	addr        string
	sets        []string
	extra       map[string]any
	title       string
}

func (l launchSpec) label() string { return l.title }

// approvalKey identifies what the user allows for the rest of a chat:
// the program, and the environment and adapter arguments that can
// change what runs, but not the program's arguments.
func (l launchSpec) approvalKey() string {
	sets := slices.Sorted(slices.Values(l.sets))
	switch {
	case l.addr != "":
		return strings.Join(append([]string{l.lang, "connect:" + l.addr}, sets...), "\x00")
	case l.mode == "attach":
		return strings.Join(append([]string{l.lang, "pid:" + strconv.Itoa(l.pid)}, sets...), "\x00")
	}
	env := slices.Sorted(slices.Values(l.env))
	key := append([]string{l.lang, "launch", l.program}, env...)
	return strings.Join(append(append(key, "\x01"), sets...), "\x00")
}

func (l launchSpec) promptTitle() string {
	switch {
	case l.addr != "":
		return "Connect the debugger to " + l.addr + "?"
	case l.mode == "attach":
		return fmt.Sprintf("Attach the debugger to process %d?", l.pid)
	}
	return "Run a program under the debugger?"
}

func (l launchSpec) promptBody() string {
	shell := func(words ...string) string { return agent.CodeSpan(agent.CommandLine(words)) }
	var b strings.Builder
	switch {
	case l.addr != "":
		fmt.Fprintf(&b, "The agent asks to connect the **%s** debugger to the debug adapter "+
			"listening at %s and control the program it debugs.\n\n", l.lang, shell(l.addr))
	case l.mode == "attach":
		fmt.Fprintf(&b, "The agent asks to attach the **%s** debugger to process %d "+
			"and control it.\n\n", l.lang, l.pid)
	default:
		fmt.Fprintf(&b, "The agent asks to run a program under the **%s** debugger. "+
			"The debugger starts it directly, without the approval shell commands "+
			"go through.\n\n", l.lang)
	}
	if l.program != "" {
		fmt.Fprintf(&b, "- Program: %s\n", shell(l.program))
	}
	if len(l.args) > 0 {
		fmt.Fprintf(&b, "- Arguments: %s\n", shell(l.args...))
	}
	if len(l.env) > 0 {
		fmt.Fprintf(&b, "- Environment: %s\n", shell(l.env...))
	}
	if l.cwd != "" {
		fmt.Fprintf(&b, "- Working directory: %s\n", shell(l.cwd))
	}
	if len(l.sets) > 0 {
		fmt.Fprintf(&b, "- Debugger arguments: %s\n", shell(l.sets...))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (l launchSpec) launchArgs() debugapi.LaunchRequestArguments {
	var env map[string]string
	if len(l.env) > 0 {
		env = make(map[string]string, len(l.env))
		for _, kv := range l.env {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
	}
	return debugapi.LaunchRequestArguments{
		Program:     l.program,
		Args:        l.args,
		Cwd:         l.cwd,
		Env:         env,
		StopOnEntry: l.stopOnEntry,
		Extra:       l.extra,
	}
}

func (l launchSpec) attachArgs() debugapi.AttachRequestArguments {
	return debugapi.AttachRequestArguments{PID: l.pid, Program: l.program, Extra: l.extra}
}

func (t *Debugger) checkLanguage(lang string) error {
	if !slices.Contains(t.languages, lang) {
		return fmt.Errorf("no debugger is configured for %q; the configured languages are: %s",
			lang, strings.Join(t.languages, ", "))
	}
	return nil
}

func (t *Debugger) parseLaunch(p parsedArgs) (launchSpec, error) {
	lang := p.pos[0]
	if err := t.checkLanguage(lang); err != nil {
		return launchSpec{}, err
	}
	if len(p.pos) < 2 {
		return launchSpec{}, errors.New("the program is missing")
	}
	env := p.list("e")
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); !ok || k == "" {
			return launchSpec{}, fmt.Errorf("-e takes KEY=VALUE, not %q", kv)
		}
	}
	extra, err := parseSets(p.list("set"))
	if err != nil {
		return launchSpec{}, err
	}
	spec := launchSpec{
		lang:        lang,
		mode:        "launch",
		program:     resolvePath(t.cwd, p.pos[1]),
		args:        p.pos[2:],
		env:         env,
		stopOnEntry: p.has("stop-on-entry"),
		sets:        p.list("set"),
		extra:       extra,
	}
	if cwd := p.str("cwd"); cwd != "" {
		spec.cwd = resolvePath(t.cwd, cwd)
	}
	spec.title = truncateRunes(strings.Join(append([]string{lang, t.displayPath(spec.program)}, spec.args...), " "), labelRunes)
	return spec, nil
}

func (t *Debugger) parseAttach(p parsedArgs) (launchSpec, error) {
	lang := p.pos[0]
	if err := t.checkLanguage(lang); err != nil {
		return launchSpec{}, err
	}
	extra, err := parseSets(p.list("set"))
	if err != nil {
		return launchSpec{}, err
	}
	spec := launchSpec{lang: lang, mode: "attach", sets: p.list("set"), extra: extra}
	if addr := p.str("connect"); addr != "" {
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return launchSpec{}, fmt.Errorf("--connect takes host:port, not %q", addr)
		}
		spec.addr = addr
		spec.title = lang + " connect " + addr
		if len(p.pos) > 1 {
			spec.program = resolvePath(t.cwd, p.pos[1])
			spec.title += " " + t.displayPath(spec.program)
		}
		return spec, nil
	}
	if len(p.pos) != 2 {
		return launchSpec{}, errors.New("attach takes a pid, or --connect host:port")
	}
	pid, err := strconv.Atoi(p.pos[1])
	if err != nil || pid <= 0 {
		return launchSpec{}, fmt.Errorf("%q is not a process ID", p.pos[1])
	}
	spec.pid = pid
	spec.title = fmt.Sprintf("%s pid %d", lang, pid)
	return spec, nil
}

// parseSets turns --set key=value arguments into adapter arguments:
// values are JSON when they parse as JSON and strings otherwise, and
// dotted keys nest.
func parseSets(sets []string) (map[string]any, error) {
	if len(sets) == 0 {
		return nil, nil
	}
	extra := make(map[string]any)
	for _, kv := range sets {
		key, raw, ok := strings.Cut(kv, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("--set takes key=value, not %q", kv)
		}
		parts := strings.Split(key, ".")
		if slices.Contains(parts, "") {
			return nil, fmt.Errorf("--set %s: empty key", key)
		}
		if hint, ok := reservedSetKeys[parts[0]]; ok {
			return nil, fmt.Errorf("--set %s is not allowed: %s", parts[0], hint)
		}
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			v = raw
		}
		m := extra
		for _, part := range parts[:len(parts)-1] {
			next, ok := m[part].(map[string]any)
			if !ok {
				if _, exists := m[part]; exists {
					return nil, fmt.Errorf("--set %s conflicts with --set %s", key, part)
				}
				next = make(map[string]any)
				m[part] = next
			}
			m = next
		}
		m[parts[len(parts)-1]] = v
	}
	return extra, nil
}

// start creates a session for spec, launches or attaches, and waits
// for the program as a command that runs it does.
func (t *Debugger) start(ctx context.Context, c *debugChat, spec launchSpec, yield time.Duration) (string, error) {
	s := newDebugSession(t, c, spec)
	var (
		id   string
		caps *dap.Capabilities
		err  error
	)
	if spec.addr != "" {
		id, caps, err = t.dbg.CreateSessionConnect(ctx, spec.lang, spec.addr, debuggerClientCapabilities, s)
	} else {
		id, caps, err = t.dbg.CreateSession(ctx, spec.lang, debuggerClientCapabilities, s)
	}
	if err != nil {
		s.cancel()
		return "", fmt.Errorf("start the %s debugger: %s", spec.lang, adapterMessage(err))
	}
	s.id = id
	if caps != nil {
		s.caps = *caps
	}
	t.mu.Lock()
	closed := t.closed
	var old *debugSession
	if !closed {
		old = c.replace(s, spec)
	}
	t.mu.Unlock()
	s.start()
	if closed {
		go debug.CapturePanicReport(s.teardown)
		return "", errDebuggerClosed
	}
	if old != nil && !old.isClosed() {
		go debug.CapturePanicReport(old.teardown)
	}

	since := s.settledSeq()
	if spec.mode == "attach" {
		err = t.dbg.Attach(ctx, id, spec.attachArgs())
	} else {
		err = t.dbg.Launch(ctx, id, spec.launchArgs())
	}
	if err != nil {
		go debug.CapturePanicReport(s.teardown)
		return "", fmt.Errorf("%s: %s", spec.mode, adapterMessage(err))
	}
	return capabilitySummary(s.capsSnapshot()) + t.await(ctx, s, since, yield), nil
}

// await waits for the program to stop or the session to end, then
// reports the state.
func (t *Debugger) await(ctx context.Context, s *debugSession, since uint64, d time.Duration) string {
	if s.waitFor(ctx, since, d) == waitInterrupted {
		return fmt.Sprintf("interrupted while waiting; the program is %s. Call status or wait.", s.summary())
	}
	return s.report(ctx)
}

// runAndWait sends a request that lets the program run, then waits.
func (t *Debugger) runAndWait(
	ctx context.Context, s *debugSession, yield time.Duration, req func() error,
) (string, error) {
	since := s.settledSeq()
	if err := req(); err != nil {
		return "", err
	}
	s.markRunning(since)
	return t.await(ctx, s, since, yield), nil
}

func capabilitySummary(caps dap.Capabilities) string {
	var feats []string
	add := func(ok bool, name string) {
		if ok {
			feats = append(feats, name)
		}
	}
	add(caps.SupportsConditionalBreakpoints, "--if")
	add(caps.SupportsHitConditionalBreakpoints, "--hits")
	add(caps.SupportsLogPoints, "--log")
	add(caps.SupportsFunctionBreakpoints, "function-breakpoint")
	add(caps.SupportsStepBack, "step-back")
	add(caps.SupportsGotoTargetsRequest, "goto")
	add(caps.SupportsSetVariable, "set-variable")
	add(caps.SupportsSetExpression, "set-expression")
	add(caps.SupportsExceptionInfoRequest, "exception-info")
	add(caps.SupportsModulesRequest, "modules")
	add(caps.SupportsLoadedSourcesRequest, "loaded-sources")
	add(caps.SupportsDisassembleRequest, "disassemble")
	add(caps.SupportsReadMemoryRequest, "read-memory")
	add(caps.SupportsWriteMemoryRequest, "write-memory")
	var b strings.Builder
	if len(feats) == 0 {
		b.WriteString("debugger supports: no optional features\n")
	} else {
		fmt.Fprintf(&b, "debugger supports: %s\n", strings.Join(feats, ", "))
	}
	if len(caps.ExceptionBreakpointFilters) > 0 {
		filters := make([]string, len(caps.ExceptionBreakpointFilters))
		for i, f := range caps.ExceptionBreakpointFilters {
			filters[i] = f.Filter
			if f.Default {
				filters[i] += " (default)"
			}
		}
		fmt.Fprintf(&b, "exception filters: %s\n", strings.Join(filters, ", "))
	}
	return b.String()
}

// debuggerCall is one command of a dialogue.
type debuggerCall struct {
	name  string
	c     *debugChat
	p     parsedArgs
	yield time.Duration
}

// thread returns the --thread option, or else the thread that stopped.
func (call *debuggerCall) thread(ctx context.Context, s *debugSession) (int, error) {
	if call.p.has("thread") {
		return call.p.intOpt("thread", 0)
	}
	return s.threadID(ctx)
}

// frameID returns the --frame option, or else the selected frame.
func (call *debuggerCall) frameID(ctx context.Context, s *debugSession) (int, error) {
	if call.p.has("frame") {
		return call.p.intOpt("frame", 0)
	}
	f, err := s.selectedFrame(ctx)
	if err != nil {
		return 0, err
	}
	return f.Id, nil
}

type debuggerCmd struct {
	usage string
	flags flagSet
	// minPos and maxPos bound the positional arguments; maxPos -1
	// leaves them unbounded.
	minPos, maxPos int
	// stopAfter, when positive, makes every argument after that many
	// positional ones positional too.
	stopAfter int
	// approves marks commands that ask the user before running a
	// program, so their wait for the answer is not bounded.
	approves bool
	run      func(t *Debugger, ctx context.Context, call *debuggerCall) (string, error)
}

const clearBreakpointUsage = "clear-breakpoint <file:line> | <file> | --function <name> | --all"

var debuggerCommands = map[string]debuggerCmd{
	"launch": {
		usage:  "launch <lang> [-e K=V]... [--cwd dir] [--stop-on-entry] [--set key=value]... [--] <program> [args...]",
		flags:  flagSet{"e": flagList, "cwd": flagValue, "stop-on-entry": flagBool, "set": flagList},
		minPos: 2, maxPos: -1, stopAfter: 2, approves: true,
		run: (*Debugger).cmdLaunch,
	},
	"attach": {
		usage:  "attach <lang> <pid> [--set key=value]... | attach <lang> --connect host:port [program]",
		flags:  flagSet{"connect": flagValue, "set": flagList},
		minPos: 1, maxPos: 2, approves: true,
		run: (*Debugger).cmdAttach,
	},
	"restart": {
		usage: "restart", maxPos: 0, approves: true,
		run: (*Debugger).cmdRestart,
	},
	"terminate": {
		usage: "terminate", maxPos: 0,
		run: (*Debugger).cmdTerminate,
	},
	"disconnect": {
		usage: "disconnect [--terminate]", flags: flagSet{"terminate": flagBool}, maxPos: 0,
		run: (*Debugger).cmdDisconnect,
	},
	"status": {
		usage: "status", maxPos: 0,
		run: (*Debugger).cmdStatus,
	},
	"wait": {
		usage: "wait", maxPos: 0,
		run: (*Debugger).cmdWait,
	},
	"output": {
		usage: "output [--tail n]", flags: flagSet{"tail": flagValue}, maxPos: 0,
		run: (*Debugger).cmdOutput,
	},
	"set-breakpoint": {
		usage:  "set-breakpoint <file:line> [--if expr] [--hits n] [--log message]",
		flags:  flagSet{"if": flagValue, "hits": flagValue, "log": flagValue},
		minPos: 1, maxPos: 1,
		run: (*Debugger).cmdSetBreakpoint,
	},
	"clear-breakpoint": {
		usage:  clearBreakpointUsage,
		flags:  flagSet{"function": flagValue, "all": flagBool},
		maxPos: 1,
		run:    (*Debugger).cmdClearBreakpoint,
	},
	"function-breakpoint": {
		usage:  "function-breakpoint <name> [--if expr] [--hits n]",
		flags:  flagSet{"if": flagValue, "hits": flagValue},
		minPos: 1, maxPos: 1,
		run: (*Debugger).cmdFunctionBreakpoint,
	},
	"exception-breakpoints": {
		usage: "exception-breakpoints [filter...] | --none", flags: flagSet{"none": flagBool}, maxPos: -1,
		run: (*Debugger).cmdExceptionBreakpoints,
	},
	"breakpoints": {
		usage: "breakpoints", maxPos: 0,
		run: (*Debugger).cmdBreakpoints,
	},
	"continue":         stepCommand("continue"),
	"next":             stepCommand("next"),
	"step-in":          stepCommand("step-in"),
	"step-out":         stepCommand("step-out"),
	"step-back":        stepCommand("step-back"),
	"reverse-continue": stepCommand("reverse-continue"),
	"pause": {
		usage: "pause [--thread id]", flags: flagSet{"thread": flagValue}, maxPos: 0,
		run: (*Debugger).cmdPause,
	},
	"goto": {
		usage: "goto <file:line>", minPos: 1, maxPos: 1,
		run: (*Debugger).cmdGoto,
	},
	"threads": {
		usage: "threads", maxPos: 0,
		run: (*Debugger).cmdThreads,
	},
	"stack-trace": {
		usage:  "stack-trace [--thread id] [--start n] [--levels n]",
		flags:  flagSet{"thread": flagValue, "start": flagValue, "levels": flagValue},
		maxPos: 0,
		run:    (*Debugger).cmdStackTrace,
	},
	"frame": {
		usage: "frame <n>", minPos: 1, maxPos: 1,
		run: (*Debugger).cmdFrame,
	},
	"scopes": {
		usage: "scopes [--frame id]", flags: flagSet{"frame": flagValue}, maxPos: 0,
		run: (*Debugger).cmdScopes,
	},
	"variables": {
		usage:  "variables [ref] [--depth n] [--start n] [--count n]",
		flags:  flagSet{"depth": flagValue, "start": flagValue, "count": flagValue},
		maxPos: 1,
		run:    (*Debugger).cmdVariables,
	},
	"evaluate": {
		usage:  "evaluate [--frame id] [--context repl|watch|hover|clipboard] [--] <expr...>",
		flags:  flagSet{"frame": flagValue, "context": flagValue},
		minPos: 1, maxPos: -1,
		run: (*Debugger).cmdEvaluate,
	},
	"set-variable": {
		usage: "set-variable <name> <value> [--ref scope-ref]", flags: flagSet{"ref": flagValue},
		minPos: 2, maxPos: 2,
		run: (*Debugger).cmdSetVariable,
	},
	"set-expression": {
		usage: "set-expression <expr> <value>", minPos: 2, maxPos: 2,
		run: (*Debugger).cmdSetExpression,
	},
	"exception-info": {
		usage: "exception-info [--thread id]", flags: flagSet{"thread": flagValue}, maxPos: 0,
		run: (*Debugger).cmdExceptionInfo,
	},
	"modules": {
		usage: "modules", maxPos: 0,
		run: (*Debugger).cmdModules,
	},
	"loaded-sources": {
		usage: "loaded-sources", maxPos: 0,
		run: (*Debugger).cmdLoadedSources,
	},
	"source": {
		usage: "source <source-ref>", minPos: 1, maxPos: 1,
		run: (*Debugger).cmdSource,
	},
	"disassemble": {
		usage: "disassemble <memref> [count] [--offset n]", flags: flagSet{"offset": flagValue},
		minPos: 1, maxPos: 2,
		run: (*Debugger).cmdDisassemble,
	},
	"read-memory": {
		usage: "read-memory <memref> [count] [--offset n]", flags: flagSet{"offset": flagValue},
		minPos: 1, maxPos: 2,
		run: (*Debugger).cmdReadMemory,
	},
	"write-memory": {
		usage: "write-memory <memref> <base64> [--offset n]", flags: flagSet{"offset": flagValue},
		minPos: 2, maxPos: 2,
		run: (*Debugger).cmdWriteMemory,
	},
}

func stepCommand(name string) debuggerCmd {
	return debuggerCmd{
		usage: name + " [--thread id]", flags: flagSet{"thread": flagValue}, maxPos: 0,
		run: (*Debugger).cmdStep,
	}
}

func (t *Debugger) cmdLaunch(ctx context.Context, call *debuggerCall) (string, error) {
	spec, err := t.parseLaunch(call.p)
	if err != nil {
		return "", err
	}
	return t.begin(ctx, call, spec)
}

func (t *Debugger) cmdAttach(ctx context.Context, call *debuggerCall) (string, error) {
	spec, err := t.parseAttach(call.p)
	if err != nil {
		return "", err
	}
	return t.begin(ctx, call, spec)
}

// begin starts a session for spec once the user allows it.
func (t *Debugger) begin(ctx context.Context, call *debuggerCall, spec launchSpec) (string, error) {
	if s := call.c.current(); s != nil && s.active() {
		return "", fmt.Errorf("a session is already active (%s); terminate it or use restart", s.brief())
	}
	if err := t.approve(ctx, spec); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, call.yield+debuggerCommandTimeout)
	defer cancel()
	return t.start(ctx, call.c, spec, call.yield)
}

// cmdRestart ends the session and starts the last launch or attach
// again. It does not use the DAP restart request, which adapters
// implement differently, and also works once the program exited.
func (t *Debugger) cmdRestart(ctx context.Context, call *debuggerCall) (string, error) {
	spec, ok := call.c.lastSpec()
	if !ok {
		return "", errors.New("nothing to restart; run launch or attach")
	}
	if err := t.approve(ctx, spec); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, call.yield+debuggerCommandTimeout)
	defer cancel()
	if s := call.c.current(); s != nil {
		s.teardown()
	}
	return t.start(ctx, call.c, spec, call.yield)
}

func (t *Debugger) cmdTerminate(ctx context.Context, call *debuggerCall) (string, error) {
	s := call.c.current()
	if s == nil || s.isClosed() {
		return "", errNoSession
	}
	s.teardown()
	return s.report(ctx), nil
}

// cmdDisconnect ends the session. DAP cannot ask to keep the program
// running, as an unset terminateDebuggee leaves it to the adapter, so
// only --terminate is offered.
func (t *Debugger) cmdDisconnect(ctx context.Context, call *debuggerCall) (string, error) {
	s := call.c.current()
	if s == nil || s.isClosed() {
		return "", errNoSession
	}
	s.ending("disconnected")
	err := t.dbg.Disconnect(ctx, s.id, &dap.DisconnectArguments{TerminateDebuggee: call.p.has("terminate")})
	if err != nil {
		return "", err
	}
	s.waitClosed(teardownTimeout)
	s.abandon("disconnected")
	return s.report(ctx), nil
}

func (t *Debugger) cmdStatus(ctx context.Context, call *debuggerCall) (string, error) {
	s := call.c.current()
	if s == nil {
		return fmt.Sprintf("state: no session · breakpoints: %d, sent when the program starts\n"+
			"Run launch or attach to start one.", call.c.breakpointCount()), nil
	}
	return s.report(ctx), nil
}

func (t *Debugger) cmdWait(ctx context.Context, call *debuggerCall) (string, error) {
	s := call.c.current()
	if s == nil {
		return "", errNoSession
	}
	if s.currentPhase() == phaseStopped || !s.active() {
		return s.report(ctx), nil
	}
	return t.await(ctx, s, s.settledSeq(), max(call.yield, debuggerMinWait)), nil
}

func (t *Debugger) cmdOutput(_ context.Context, call *debuggerCall) (string, error) {
	s := call.c.current()
	if s == nil {
		return "", errNoSession
	}
	tail, err := call.p.intOpt("tail", 0)
	if err != nil {
		return "", err
	}
	out := strings.TrimRight(s.allOutput(), "\n")
	s.takeFresh()
	if tail > 0 {
		if lines := splitLines(out); len(lines) > tail {
			out = strings.Join(lines[len(lines)-tail:], "\n")
		}
	}
	if out == "" {
		return "(no output yet) · " + s.spec.label(), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Output · %s:\n", s.spec.label())
	writeIndented(&b, out, "  ")
	return strings.TrimRight(b.String(), "\n"), nil
}

// checkBreakpointCaps rejects breakpoint options the session's adapter
// does not support. Without a session the adapter is not known yet.
func (call *debuggerCall) checkBreakpointCaps(function bool) error {
	s := call.c.current()
	if s == nil || !s.active() {
		return nil
	}
	caps := s.capsSnapshot()
	switch {
	case function && !caps.SupportsFunctionBreakpoints:
		return fmt.Errorf("the %s debugger does not support function breakpoints", s.spec.lang)
	case call.p.str("if") != "" && !caps.SupportsConditionalBreakpoints:
		return fmt.Errorf("the %s debugger does not support conditions (--if)", s.spec.lang)
	case call.p.str("hits") != "" && !caps.SupportsHitConditionalBreakpoints:
		return fmt.Errorf("the %s debugger does not support hit counts (--hits)", s.spec.lang)
	case call.p.str("log") != "" && !caps.SupportsLogPoints:
		return fmt.Errorf("the %s debugger does not support logpoints (--log)", s.spec.lang)
	}
	return nil
}

func (t *Debugger) cmdSetBreakpoint(ctx context.Context, call *debuggerCall) (string, error) {
	path, line, err := t.parseLocation(call.p.pos[0])
	if err != nil {
		return "", err
	}
	if _, err := t.fs.Stat(path); err != nil {
		return "", fmt.Errorf("%s: %w", t.displayPath(path), err)
	}
	if err := call.checkBreakpointCaps(false); err != nil {
		return "", err
	}
	c := call.c
	c.opMu.Lock()
	defer c.opMu.Unlock()
	updated := c.setSource(path, sourceBreakpoint{
		line: line, cond: call.p.str("if"), hits: call.p.str("hits"), log: call.p.str("log"),
	})
	verb := "set"
	if updated {
		verb = "updated"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "breakpoint %s at %s:%d", verb, t.displayPath(path), line)
	if s := c.current(); s != nil && s.configured() {
		if err := s.sendFile(ctx, path); err != nil {
			return "", err
		}
		b.WriteString(": " + c.sourceStatus(path, line))
	} else {
		b.WriteString("; queued, sent when the program starts")
	}
	b.WriteString("\n")
	if data, err := readFile(t.fs, path); err == nil {
		writeExcerpt(&b, splitLines(string(data)), line, 0)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdClearBreakpoint(ctx context.Context, call *debuggerCall) (string, error) {
	c, p := call.c, call.p
	c.opMu.Lock()
	defer c.opMu.Unlock()
	var (
		files     []string
		functions bool
		msg       string
	)
	switch {
	case p.has("all") && len(p.pos) == 0 && !p.has("function"):
		var n int
		files, functions, n = c.clearAll()
		msg = fmt.Sprintf("cleared %d breakpoints", n)
	case p.has("function") && len(p.pos) == 0 && !p.has("all"):
		name := p.str("function")
		if !c.removeFunction(name) {
			return "", fmt.Errorf("no function breakpoint on %q; run breakpoints to list them", name)
		}
		functions = true
		msg = "cleared the function breakpoint on " + name
	case len(p.pos) == 1 && !p.has("all") && !p.has("function"):
		if path, line, err := t.parseLocation(p.pos[0]); err == nil {
			if !c.removeSource(path, line) {
				return "", fmt.Errorf("no breakpoint at %s:%d; run breakpoints to list them", t.displayPath(path), line)
			}
			files = []string{path}
			msg = fmt.Sprintf("cleared the breakpoint at %s:%d", t.displayPath(path), line)
		} else {
			path := resolvePath(t.cwd, p.pos[0])
			n := c.removeFile(path)
			if n == 0 {
				return "", fmt.Errorf("no breakpoints in %s; run breakpoints to list them", t.displayPath(path))
			}
			files = []string{path}
			msg = fmt.Sprintf("cleared %d breakpoints in %s", n, t.displayPath(path))
		}
	default:
		return "", errors.New("pass one of file:line, a file, --function <name> or --all\nusage: " +
			clearBreakpointUsage)
	}
	defer c.dropEmpty()
	s := c.current()
	if s == nil || !s.configured() {
		return msg, nil
	}
	for _, path := range files {
		if err := s.sendFile(ctx, path); err != nil {
			return "", fmt.Errorf("%s, but the debugger did not take it: %s", msg, adapterMessage(err))
		}
	}
	if functions && s.capsSnapshot().SupportsFunctionBreakpoints {
		if err := s.sendFunctionBreakpoints(ctx); err != nil {
			return "", fmt.Errorf("%s, but the debugger did not take it: %s", msg, adapterMessage(err))
		}
	}
	return msg, nil
}

func (t *Debugger) cmdFunctionBreakpoint(ctx context.Context, call *debuggerCall) (string, error) {
	if err := call.checkBreakpointCaps(true); err != nil {
		return "", err
	}
	c, name := call.c, call.p.pos[0]
	c.opMu.Lock()
	defer c.opMu.Unlock()
	updated := c.setFunction(functionBreakpoint{name: name, cond: call.p.str("if"), hits: call.p.str("hits")})
	verb := "set"
	if updated {
		verb = "updated"
	}
	msg := fmt.Sprintf("function breakpoint %s on %s", verb, name)
	if s := c.current(); s != nil && s.configured() {
		if err := s.sendFunctionBreakpoints(ctx); err != nil {
			return "", err
		}
		return msg + ": " + c.functionStatus(name), nil
	}
	return msg + "; queued, sent when the program starts", nil
}

func (t *Debugger) cmdExceptionBreakpoints(ctx context.Context, call *debuggerCall) (string, error) {
	c, p := call.c, call.p
	s := c.current()
	var caps *dap.Capabilities
	if s != nil {
		cs := s.capsSnapshot()
		caps = &cs
	}
	if len(p.pos) == 0 && !p.has("none") {
		return c.describeFilters(caps), nil
	}
	if p.has("none") && len(p.pos) > 0 {
		return "", errors.New("pass filters or --none, not both")
	}
	filters := slices.Clone(p.pos)
	if filters == nil {
		filters = []string{}
	}
	if caps != nil {
		known := make([]string, len(caps.ExceptionBreakpointFilters))
		for i, f := range caps.ExceptionBreakpointFilters {
			known[i] = f.Filter
		}
		for _, f := range filters {
			if !slices.Contains(known, f) {
				return "", fmt.Errorf("the %s debugger has no exception filter %q; it has: %s",
					s.spec.lang, f, strings.Join(known, ", "))
			}
		}
	}
	c.opMu.Lock()
	defer c.opMu.Unlock()
	c.setFilters(filters)
	msg := "exception breakpoints: none"
	if len(filters) > 0 {
		msg = "exception breakpoints: " + strings.Join(filters, ", ")
	}
	if s == nil || !s.configured() {
		return msg + "; sent when the program starts", nil
	}
	if len(caps.ExceptionBreakpointFilters) > 0 {
		if err := s.sendExceptionFilters(ctx); err != nil {
			return "", err
		}
	}
	return msg, nil
}

func (t *Debugger) cmdBreakpoints(_ context.Context, call *debuggerCall) (string, error) {
	var caps *dap.Capabilities
	if s := call.c.current(); s != nil {
		cs := s.capsSnapshot()
		caps = &cs
	}
	return call.c.describe(t.displayPath, caps), nil
}

func (t *Debugger) cmdStep(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.stopped()
	if err != nil {
		return "", err
	}
	if (call.name == "step-back" || call.name == "reverse-continue") && !s.capsSnapshot().SupportsStepBack {
		return "", fmt.Errorf("the %s debugger does not support stepping back", s.spec.lang)
	}
	thread, err := call.thread(ctx, s)
	if err != nil {
		return "", err
	}
	return t.runAndWait(ctx, s, call.yield, func() error {
		switch call.name {
		case "continue":
			_, err := t.dbg.Continue(ctx, s.id, &dap.ContinueArguments{ThreadId: thread})
			return err
		case "next":
			return t.dbg.Next(ctx, s.id, &dap.NextArguments{ThreadId: thread})
		case "step-in":
			return t.dbg.StepIn(ctx, s.id, &dap.StepInArguments{ThreadId: thread})
		case "step-out":
			return t.dbg.StepOut(ctx, s.id, &dap.StepOutArguments{ThreadId: thread})
		case "step-back":
			return t.dbg.StepBack(ctx, s.id, &dap.StepBackArguments{ThreadId: thread})
		default:
			return t.dbg.ReverseContinue(ctx, s.id, &dap.ReverseContinueArguments{ThreadId: thread})
		}
	})
}

func (t *Debugger) cmdPause(ctx context.Context, call *debuggerCall) (string, error) {
	s := call.c.current()
	if s == nil || !s.active() {
		return "", errNoSession
	}
	switch s.currentPhase() {
	case phaseStopped:
		return "", errors.New("the program is already stopped")
	case phaseStarting, phaseConfiguring:
		return "", errors.New("the program has not started yet; run wait")
	}
	thread, err := call.thread(ctx, s)
	if err != nil {
		return "", err
	}
	return t.runAndWait(ctx, s, call.yield, func() error {
		return t.dbg.Pause(ctx, s.id, &dap.PauseArguments{ThreadId: thread})
	})
}

func (t *Debugger) cmdGoto(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.stopped()
	if err != nil {
		return "", err
	}
	if !s.capsSnapshot().SupportsGotoTargetsRequest {
		return "", fmt.Errorf("the %s debugger does not support goto", s.spec.lang)
	}
	path, line, err := t.parseLocation(call.p.pos[0])
	if err != nil {
		return "", err
	}
	targets, err := t.dbg.GotoTargets(ctx, s.id, &dap.GotoTargetsArguments{
		Source: dap.Source{Name: baseName(path), Path: path}, Line: line,
	})
	if err != nil {
		return "", err
	}
	if len(targets) == 0 {
		return "", fmt.Errorf("execution cannot move to %s:%d", t.displayPath(path), line)
	}
	thread, err := call.thread(ctx, s)
	if err != nil {
		return "", err
	}
	return t.runAndWait(ctx, s, call.yield, func() error {
		return t.dbg.Goto(ctx, s.id, &dap.GotoArguments{ThreadId: thread, TargetId: targets[0].Id})
	})
}

func (t *Debugger) cmdThreads(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.live()
	if err != nil {
		return "", err
	}
	threads, err := t.dbg.Threads(ctx, s.id)
	if err != nil {
		return "", err
	}
	stopped := 0
	if s.currentPhase() == phaseStopped {
		stopped, _ = s.threadID(ctx)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Threads (%d):\n", len(threads))
	for i, th := range threads {
		if i == maxThreads {
			fmt.Fprintf(&b, "  … %d more\n", len(threads)-maxThreads)
			break
		}
		mark := ""
		if th.Id == stopped {
			mark = "  (stopped)"
		}
		fmt.Fprintf(&b, "  [thread %d] %s%s\n", th.Id, th.Name, mark)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdStackTrace(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.stopped()
	if err != nil {
		return "", err
	}
	thread, err := call.thread(ctx, s)
	if err != nil {
		return "", err
	}
	start, err := call.p.intOpt("start", 0)
	if err != nil {
		return "", err
	}
	levels, err := call.p.intOpt("levels", defaultStackLevels)
	if err != nil {
		return "", err
	}
	levels = min(max(levels, 1), maxStackLevels)
	body, err := t.dbg.StackTrace(ctx, s.id, &dap.StackTraceArguments{
		ThreadId: thread, StartFrame: max(start, 0), Levels: levels,
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Stack of thread %d:\n", thread)
	for i, f := range body.StackFrames {
		fmt.Fprintf(&b, "  #%d %s  %s  [frame %d]", max(start, 0)+i, f.Name, t.frameLocation(f), f.Id)
		if f.InstructionPointerReference != "" {
			fmt.Fprintf(&b, "  ip %s", f.InstructionPointerReference)
		}
		b.WriteString("\n")
	}
	if len(body.StackFrames) == 0 {
		b.WriteString("  (no frames)\n")
	}
	next := max(start, 0) + len(body.StackFrames)
	switch {
	case body.TotalFrames > next:
		fmt.Fprintf(&b, "  … %d more (stack-trace --start %d)\n", body.TotalFrames-next, next)
	case body.TotalFrames == 0 && len(body.StackFrames) == levels:
		fmt.Fprintf(&b, "  … maybe more (stack-trace --start %d)\n", next)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdFrame(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.stopped()
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(call.p.pos[0])
	if err != nil || n < 0 {
		return "", fmt.Errorf("%q is not a frame number like the #n of the stack", call.p.pos[0])
	}
	f, err := s.selectFrame(ctx, n)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "frame #%d selected\n", n)
	s.renderFrame(ctx, &b, f)
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdScopes(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.stopped()
	if err != nil {
		return "", err
	}
	frameID, err := call.frameID(ctx, s)
	if err != nil {
		return "", err
	}
	scopes, err := t.dbg.Scopes(ctx, s.id, &dap.ScopesArguments{FrameId: frameID})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Scopes of [frame %d]:\n", frameID)
	for _, sc := range scopes {
		fmt.Fprintf(&b, "  %s [ref %d]", sc.Name, sc.VariablesReference)
		if n := sc.NamedVariables + sc.IndexedVariables; n > 0 {
			fmt.Fprintf(&b, "  %d variables", n)
		}
		if sc.Expensive {
			b.WriteString("  (expensive)")
		}
		b.WriteString("\n")
	}
	if len(scopes) == 0 {
		b.WriteString("  (none)\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdVariables(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.stopped()
	if err != nil {
		return "", err
	}
	depth, err := call.p.intOpt("depth", 1)
	if err != nil {
		return "", err
	}
	depth = min(max(depth, 1), maxVariableDepth)
	var b strings.Builder
	if len(call.p.pos) == 0 {
		f, err := s.selectedFrame(ctx)
		if err != nil {
			return "", err
		}
		s.renderScopes(ctx, &b, f.Id, depth)
		return strings.TrimRight(b.String(), "\n"), nil
	}
	ref, err := strconv.Atoi(call.p.pos[0])
	if err != nil || ref <= 0 {
		return "", fmt.Errorf("%q is not a variables reference like the N of [ref N]", call.p.pos[0])
	}
	start, err := call.p.intOpt("start", 0)
	if err != nil {
		return "", err
	}
	count, err := call.p.intOpt("count", snapshotVariables)
	if err != nil {
		return "", err
	}
	s.writeVariables(ctx, &b, ref, max(start, 0), min(max(count, 1), maxVariableCount), depth, "")
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdEvaluate(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.live()
	if err != nil {
		return "", err
	}
	caps := s.capsSnapshot()
	evalCtx := call.p.str("context")
	switch evalCtx {
	case "":
		evalCtx = "repl"
		// The clipboard context asks adapters for whole values, where
		// the others may truncate them.
		if caps.SupportsClipboardContext {
			evalCtx = "clipboard"
		}
	case "repl", "watch", "hover", "clipboard":
	default:
		return "", fmt.Errorf("--context takes repl, watch, hover or clipboard, not %q", evalCtx)
	}
	frameID := 0
	switch {
	case call.p.has("frame"):
		if frameID, err = call.p.intOpt("frame", 0); err != nil {
			return "", err
		}
	case s.currentPhase() == phaseStopped:
		if f, err := s.selectedFrame(ctx); err == nil {
			frameID = f.Id
		}
	}
	body, err := t.dbg.Evaluate(ctx, s.id, &dap.EvaluateArguments{
		Expression: strings.Join(call.p.pos, " "), FrameId: frameID, Context: evalCtx,
	})
	if err != nil {
		return "", err
	}
	out := truncateRunes(body.Result, evaluateRunes)
	var meta []string
	if body.Type != "" {
		meta = append(meta, "type "+body.Type)
	}
	if body.VariablesReference > 0 {
		meta = append(meta, fmt.Sprintf("[ref %d]", body.VariablesReference))
	}
	if len(meta) > 0 {
		out += "\n(" + strings.Join(meta, ", ") + ")"
	}
	return out, nil
}

func (t *Debugger) cmdSetVariable(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.stopped()
	if err != nil {
		return "", err
	}
	if !s.capsSnapshot().SupportsSetVariable {
		return "", fmt.Errorf("the %s debugger does not support set-variable; try set-expression", s.spec.lang)
	}
	name, value := call.p.pos[0], call.p.pos[1]
	ref, err := call.p.intOpt("ref", 0)
	if err != nil {
		return "", err
	}
	if ref == 0 {
		if ref, err = t.findVariable(ctx, s, name); err != nil {
			return "", err
		}
	}
	body, err := t.dbg.SetVariable(ctx, s.id, &dap.SetVariableArguments{
		VariablesReference: ref, Name: name, Value: value,
	})
	if err != nil {
		return "", err
	}
	return formatVariable(dap.Variable{
		Name: name, Value: body.Value, Type: body.Type, VariablesReference: body.VariablesReference,
	}), nil
}

// findVariable returns the scope of the selected frame that holds
// name, looking at local scopes first and skipping expensive ones.
func (t *Debugger) findVariable(ctx context.Context, s *debugSession, name string) (int, error) {
	f, err := s.selectedFrame(ctx)
	if err != nil {
		return 0, err
	}
	scopes, err := t.dbg.Scopes(ctx, s.id, &dap.ScopesArguments{FrameId: f.Id})
	if err != nil {
		return 0, err
	}
	slices.SortStableFunc(scopes, func(a, b dap.Scope) int {
		al := strings.Contains(strings.ToLower(a.Name), "local")
		bl := strings.Contains(strings.ToLower(b.Name), "local")
		switch {
		case al && !bl:
			return -1
		case bl && !al:
			return 1
		}
		return 0
	})
	for _, sc := range scopes {
		if sc.Expensive || sc.VariablesReference == 0 {
			continue
		}
		vars, err := t.dbg.Variables(ctx, s.id, &dap.VariablesArguments{VariablesReference: sc.VariablesReference})
		if err != nil {
			return 0, err
		}
		for _, v := range vars {
			if v.Name == name {
				return sc.VariablesReference, nil
			}
		}
	}
	return 0, fmt.Errorf("no variable %q in the scopes of the selected frame; pass --ref with its scope's ref", name)
}

func (t *Debugger) cmdSetExpression(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.live()
	if err != nil {
		return "", err
	}
	if !s.capsSnapshot().SupportsSetExpression {
		return "", fmt.Errorf("the %s debugger does not support set-expression", s.spec.lang)
	}
	frameID := 0
	if s.currentPhase() == phaseStopped {
		if f, err := s.selectedFrame(ctx); err == nil {
			frameID = f.Id
		}
	}
	expr := call.p.pos[0]
	body, err := t.dbg.SetExpression(ctx, s.id, &dap.SetExpressionArguments{
		Expression: expr, Value: call.p.pos[1], FrameId: frameID,
	})
	if err != nil {
		return "", err
	}
	return formatVariable(dap.Variable{
		Name: expr, Value: body.Value, Type: body.Type, VariablesReference: body.VariablesReference,
	}), nil
}

func (t *Debugger) cmdExceptionInfo(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.stopped()
	if err != nil {
		return "", err
	}
	if !s.capsSnapshot().SupportsExceptionInfoRequest {
		return "", fmt.Errorf("the %s debugger does not support exception-info", s.spec.lang)
	}
	thread, err := call.thread(ctx, s)
	if err != nil {
		return "", err
	}
	body, err := t.dbg.ExceptionInfo(ctx, s.id, &dap.ExceptionInfoArguments{ThreadId: thread})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	writeExceptionInfo(&b, body)
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdModules(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.live()
	if err != nil {
		return "", err
	}
	if !s.capsSnapshot().SupportsModulesRequest {
		return "", fmt.Errorf("the %s debugger does not support modules", s.spec.lang)
	}
	body, err := t.dbg.Modules(ctx, s.id, &dap.ModulesArguments{})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Modules (%d):\n", max(body.TotalModules, len(body.Modules)))
	for i, m := range body.Modules {
		if i == maxModules {
			fmt.Fprintf(&b, "  … %d more\n", len(body.Modules)-maxModules)
			break
		}
		fmt.Fprintf(&b, "  %s", m.Name)
		if m.Path != "" {
			fmt.Fprintf(&b, "  %s", t.displayPath(m.Path))
		}
		if m.SymbolStatus != "" {
			fmt.Fprintf(&b, "  (%s)", m.SymbolStatus)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdLoadedSources(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.live()
	if err != nil {
		return "", err
	}
	if !s.capsSnapshot().SupportsLoadedSourcesRequest {
		return "", fmt.Errorf("the %s debugger does not support loaded-sources", s.spec.lang)
	}
	sources, err := t.dbg.LoadedSources(ctx, s.id)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Loaded sources (%d):\n", len(sources))
	for i, src := range sources {
		if i == maxLoadedSources {
			fmt.Fprintf(&b, "  … %d more\n", len(sources)-maxLoadedSources)
			break
		}
		name := t.displayPath(src.Path)
		if name == "" {
			name = src.Name
		}
		b.WriteString("  " + name)
		if src.SourceReference > 0 {
			fmt.Fprintf(&b, " [source-ref %d]", src.SourceReference)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdSource(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.live()
	if err != nil {
		return "", err
	}
	ref, err := strconv.Atoi(call.p.pos[0])
	if err != nil || ref <= 0 {
		return "", fmt.Errorf("%q is not a source reference like the N of [source-ref N]", call.p.pos[0])
	}
	body, err := t.dbg.Source(ctx, s.id, &dap.SourceArguments{
		Source: &dap.Source{SourceReference: ref}, SourceReference: ref,
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for i, line := range splitLines(strings.TrimRight(body.Content, "\n")) {
		fmt.Fprintf(&b, "%5d | %s\n", i+1, truncateRunes(line, sourceLineRunes))
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdDisassemble(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.live()
	if err != nil {
		return "", err
	}
	if !s.capsSnapshot().SupportsDisassembleRequest {
		return "", fmt.Errorf("the %s debugger does not support disassemble", s.spec.lang)
	}
	count, err := call.p.posInt(1, defaultInstructions)
	if err != nil {
		return "", err
	}
	offset, err := call.p.intOpt("offset", 0)
	if err != nil {
		return "", err
	}
	insts, err := t.dbg.Disassemble(ctx, s.id, &dap.DisassembleArguments{
		MemoryReference:   call.p.pos[0],
		InstructionOffset: offset,
		InstructionCount:  min(max(count, 1), maxInstructions),
		ResolveSymbols:    true,
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, in := range insts {
		fmt.Fprintf(&b, "%s  %s", in.Address, in.Instruction)
		if in.Symbol != "" {
			fmt.Fprintf(&b, "  <%s>", in.Symbol)
		}
		if in.Location != nil && in.Line > 0 {
			fmt.Fprintf(&b, "  %s:%d", t.displayPath(cmp.Or(in.Location.Path, in.Location.Name)), in.Line)
		}
		b.WriteString("\n")
	}
	if len(insts) == 0 {
		return "(no instructions)", nil
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdReadMemory(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.live()
	if err != nil {
		return "", err
	}
	if !s.capsSnapshot().SupportsReadMemoryRequest {
		return "", fmt.Errorf("the %s debugger does not support read-memory", s.spec.lang)
	}
	count, err := call.p.posInt(1, defaultMemoryBytes)
	if err != nil {
		return "", err
	}
	offset, err := call.p.intOpt("offset", 0)
	if err != nil {
		return "", err
	}
	body, err := t.dbg.ReadMemory(ctx, s.id, &dap.ReadMemoryArguments{
		MemoryReference: call.p.pos[0], Offset: offset, Count: min(max(count, 1), maxMemoryBytes),
	})
	if err != nil {
		return "", err
	}
	data, err := base64.StdEncoding.DecodeString(body.Data)
	if err != nil {
		return "", fmt.Errorf("decode the memory the debugger returned: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d bytes at %s", len(data), body.Address)
	if body.UnreadableBytes > 0 {
		fmt.Fprintf(&b, " (%d more unreadable)", body.UnreadableBytes)
	}
	b.WriteString(":\n")
	base, baseErr := strconv.ParseUint(body.Address, 0, 64)
	writeHexDump(&b, data, base, baseErr == nil)
	return strings.TrimRight(b.String(), "\n"), nil
}

func (t *Debugger) cmdWriteMemory(ctx context.Context, call *debuggerCall) (string, error) {
	s, err := call.c.live()
	if err != nil {
		return "", err
	}
	if !s.capsSnapshot().SupportsWriteMemoryRequest {
		return "", fmt.Errorf("the %s debugger does not support write-memory", s.spec.lang)
	}
	data, err := base64.StdEncoding.DecodeString(call.p.pos[1])
	if err != nil {
		return "", fmt.Errorf("the data must be base64: %w", err)
	}
	offset, err := call.p.intOpt("offset", 0)
	if err != nil {
		return "", err
	}
	body, err := t.dbg.WriteMemory(ctx, s.id, &dap.WriteMemoryArguments{
		MemoryReference: call.p.pos[0], Offset: offset, Data: call.p.pos[1],
	})
	if err != nil {
		return "", err
	}
	written := len(data)
	if body != nil && body.BytesWritten > 0 {
		written = body.BytesWritten
	}
	return fmt.Sprintf("wrote %d bytes at %s%+d", written, call.p.pos[0], offset), nil
}

func writeHexDump(b *strings.Builder, data []byte, base uint64, hasBase bool) {
	for off := 0; off < len(data); off += 16 {
		row := data[off:min(off+16, len(data))]
		if hasBase {
			fmt.Fprintf(b, "  0x%x ", base+uint64(off))
		} else {
			fmt.Fprintf(b, "  +%04x ", off)
		}
		for i := range 16 {
			if i < len(row) {
				fmt.Fprintf(b, " %02x", row[i])
			} else {
				b.WriteString("   ")
			}
		}
		b.WriteString("  ")
		for _, c := range row {
			if c < 0x20 || c > 0x7e {
				c = '.'
			}
			b.WriteByte(c)
		}
		b.WriteString("\n")
	}
}

// debugChat is the debugger state of one dialogue: its session and the
// breakpoints that outlive sessions.
type debugChat struct {
	// cmdMu serializes the dialogue's commands.
	cmdMu sync.Mutex
	// opMu serializes sending breakpoints between the commands that
	// change them and a session being configured.
	opMu sync.Mutex

	mu      sync.Mutex
	session *debugSession
	last    *launchSpec
	// files holds source breakpoints by absolute path, by line.
	files     map[string][]*sourceBreakpoint
	functions []*functionBreakpoint
	// filters are the chosen exception filters; nil uses the
	// adapter's defaults.
	filters []string
}

// bpResult is what the adapter of the current session said about a
// breakpoint.
type bpResult struct {
	sent     bool
	id       int
	verified bool
	line     int
	message  string
	hit      bool
}

func (r *bpResult) apply(bp dap.Breakpoint) {
	r.sent = true
	r.id = bp.Id
	r.verified = bp.Verified
	r.line = bp.Line
	r.message = bp.Message
}

// status describes the result for a breakpoint requested at line, 0
// for a function breakpoint.
func (r bpResult) status(line int) string {
	id := ""
	if r.id != 0 {
		id = fmt.Sprintf(" [id %d]", r.id)
	}
	switch {
	case !r.sent:
		return "queued"
	case !r.verified && r.message != "":
		return "not verified: " + r.message + id
	case !r.verified:
		return "not verified" + id
	case line > 0 && r.line > 0 && r.line != line:
		return fmt.Sprintf("verified at line %d%s", r.line, id)
	}
	return "verified" + id
}

type sourceBreakpoint struct {
	line            int
	cond, hits, log string
	bpResult
}

func (bp *sourceBreakpoint) options() string {
	var opts []string
	if bp.cond != "" {
		opts = append(opts, "if "+bp.cond)
	}
	if bp.hits != "" {
		opts = append(opts, "hits "+bp.hits)
	}
	if bp.log != "" {
		opts = append(opts, "log "+strconv.Quote(bp.log))
	}
	if len(opts) == 0 {
		return ""
	}
	return "  " + strings.Join(opts, ", ")
}

type functionBreakpoint struct {
	name, cond, hits string
	bpResult
}

func (c *debugChat) current() *debugSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

func (c *debugChat) lastSpec() (launchSpec, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil {
		return launchSpec{}, false
	}
	return *c.last, true
}

// replace makes s the current session, forgetting what the previous
// session's adapter said about the breakpoints, and returns the
// previous session.
func (c *debugChat) replace(s *debugSession, spec launchSpec) *debugSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.session
	c.session = s
	c.last = &spec
	for _, bps := range c.files {
		for _, bp := range bps {
			bp.bpResult = bpResult{}
		}
	}
	for _, bp := range c.functions {
		bp.bpResult = bpResult{}
	}
	return old
}

// stopped returns the session when its program is stopped.
func (c *debugChat) stopped() (*debugSession, error) {
	s := c.current()
	if s == nil {
		return nil, errNoSession
	}
	switch s.currentPhase() {
	case phaseStopped:
		return s, nil
	case phaseRunning:
		return nil, errors.New("the program is running; run pause or wait")
	case phaseStarting, phaseConfiguring:
		return nil, errors.New("the program has not started yet; run wait")
	}
	return nil, errors.New("the session has ended; run restart or launch")
}

// live returns the session while its program may run.
func (c *debugChat) live() (*debugSession, error) {
	s := c.current()
	if s == nil {
		return nil, errNoSession
	}
	if !s.active() {
		return nil, errors.New("the session has ended; run restart or launch")
	}
	return s, nil
}

func (c *debugChat) breakpointCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(c.functions)
	for _, bps := range c.files {
		n += len(bps)
	}
	return n
}

// setSource adds bp, or replaces the breakpoint at its line and
// reports true. The caller holds opMu.
func (c *debugChat) setSource(path string, bp sourceBreakpoint) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	bps := c.files[path]
	i, found := slices.BinarySearchFunc(bps, bp.line, func(b *sourceBreakpoint, line int) int {
		return b.line - line
	})
	if found {
		bp.bpResult = bps[i].bpResult
		*bps[i] = bp
		return true
	}
	c.files[path] = slices.Insert(bps, i, &bp)
	return false
}

// removeSource removes the breakpoint at line, where it was requested
// or where the adapter placed it. The caller holds opMu.
func (c *debugChat) removeSource(path string, line int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	bps := c.files[path]
	i := slices.IndexFunc(bps, func(b *sourceBreakpoint) bool { return b.line == line })
	if i < 0 {
		i = slices.IndexFunc(bps, func(b *sourceBreakpoint) bool { return b.verified && b.bpResult.line == line })
	}
	if i < 0 {
		return false
	}
	c.files[path] = slices.Delete(bps, i, i+1)
	return true
}

// removeFile removes the breakpoints of path, leaving it with none so
// that sending it clears them. The caller holds opMu.
func (c *debugChat) removeFile(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(c.files[path])
	if n > 0 {
		c.files[path] = nil
	}
	return n
}

// clearAll removes every source and function breakpoint and returns
// the files that had some, whether there were function breakpoints,
// and how many breakpoints there were. The caller holds opMu.
func (c *debugChat) clearAll() ([]string, bool, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var files []string
	n := len(c.functions)
	for path, bps := range c.files {
		if len(bps) > 0 {
			files = append(files, path)
			n += len(bps)
			c.files[path] = nil
		}
	}
	functions := len(c.functions) > 0
	c.functions = nil
	slices.Sort(files)
	return files, functions, n
}

// dropEmpty forgets files left without breakpoints.
func (c *debugChat) dropEmpty() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for path, bps := range c.files {
		if len(bps) == 0 {
			delete(c.files, path)
		}
	}
}

// setFunction adds bp, or replaces the one on the same function and
// reports true. The caller holds opMu.
func (c *debugChat) setFunction(bp functionBreakpoint) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range c.functions {
		if b.name == bp.name {
			bp.bpResult = b.bpResult
			*b = bp
			return true
		}
	}
	c.functions = append(c.functions, &bp)
	return false
}

// removeFunction removes the breakpoint on name. The caller holds opMu.
func (c *debugChat) removeFunction(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.functions, func(b *functionBreakpoint) bool { return b.name == name })
	if i < 0 {
		return false
	}
	c.functions = slices.Delete(c.functions, i, i+1)
	return true
}

func (c *debugChat) setFilters(filters []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.filters = filters
}

// breakpointFiles returns the files with breakpoints.
func (c *debugChat) breakpointFiles() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var files []string
	for path, bps := range c.files {
		if len(bps) > 0 {
			files = append(files, path)
		}
	}
	slices.Sort(files)
	return files
}

func (c *debugChat) sourceBreakpoints(path string) []dap.SourceBreakpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	bps := c.files[path]
	out := make([]dap.SourceBreakpoint, len(bps))
	for i, bp := range bps {
		out[i] = dap.SourceBreakpoint{Line: bp.line, Condition: bp.cond, HitCondition: bp.hits, LogMessage: bp.log}
	}
	return out
}

// applySourceResults records the adapter's answer to sending the
// breakpoints of path, which comes in the order they were sent.
func (c *debugChat) applySourceResults(path string, got []dap.Breakpoint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, bp := range c.files[path] {
		if i < len(got) {
			bp.apply(got[i])
		} else {
			bp.bpResult = bpResult{sent: true, message: "the debugger did not answer for it"}
		}
	}
}

func (c *debugChat) functionBreakpoints() []dap.FunctionBreakpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]dap.FunctionBreakpoint, len(c.functions))
	for i, bp := range c.functions {
		out[i] = dap.FunctionBreakpoint{Name: bp.name, Condition: bp.cond, HitCondition: bp.hits}
	}
	return out
}

func (c *debugChat) applyFunctionResults(got []dap.Breakpoint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, bp := range c.functions {
		if i < len(got) {
			bp.apply(got[i])
		} else {
			bp.bpResult = bpResult{sent: true, message: "the debugger did not answer for it"}
		}
	}
}

// exceptionFilters returns the chosen exception filters, or else the
// adapter's defaults.
func (c *debugChat) exceptionFilters(caps dap.Capabilities) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.filters != nil {
		return slices.Clone(c.filters)
	}
	out := []string{}
	for _, f := range caps.ExceptionBreakpointFilters {
		if f.Default {
			out = append(out, f.Filter)
		}
	}
	return out
}

func (c *debugChat) sourceStatus(path string, line int) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, bp := range c.files[path] {
		if bp.line == line {
			return bp.status(line)
		}
	}
	return "removed"
}

func (c *debugChat) functionStatus(name string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, bp := range c.functions {
		if bp.name == name {
			return bp.status(0)
		}
	}
	return "removed"
}

// markHit records that the breakpoints with the adapter's ids stopped
// the program.
func (c *debugChat) markHit(ids []int) {
	if len(ids) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, bps := range c.files {
		for _, bp := range bps {
			if bp.id != 0 && slices.Contains(ids, bp.id) {
				bp.hit = true
			}
		}
	}
	for _, bp := range c.functions {
		if bp.id != 0 && slices.Contains(ids, bp.id) {
			bp.hit = true
		}
	}
}

// markHitAt records that the program stopped at a line of path, for
// adapters that do not say which breakpoint stopped it.
func (c *debugChat) markHitAt(path string, line int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, bp := range c.files[path] {
		if bp.line == line || (bp.verified && bp.bpResult.line == line) {
			bp.hit = true
		}
	}
}

// updateBreakpoint applies a breakpoint event and returns a note about
// it, or "" when it is about no known breakpoint.
func (c *debugChat) updateBreakpoint(reason string, bp dap.Breakpoint, display func(string) string) string {
	if bp.Id == 0 {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var (
		r    *bpResult
		desc string
		line int
	)
	for path, bps := range c.files {
		for _, b := range bps {
			if b.id == bp.Id {
				r, line = &b.bpResult, b.line
				desc = fmt.Sprintf("%s:%d", display(path), b.line)
			}
		}
	}
	for _, b := range c.functions {
		if b.id == bp.Id {
			r, desc = &b.bpResult, "function "+b.name
		}
	}
	if r == nil {
		if reason == "new" && bp.Source != nil && bp.Line > 0 {
			return fmt.Sprintf("the debugger added breakpoint %d at %s:%d", bp.Id, display(bp.Source.Path), bp.Line)
		}
		return ""
	}
	switch reason {
	case "removed":
		*r = bpResult{sent: true, message: "removed by the debugger"}
		return fmt.Sprintf("breakpoint at %s removed by the debugger", desc)
	default:
		hit := r.hit
		r.apply(bp)
		r.hit = hit
		return fmt.Sprintf("breakpoint at %s: %s", desc, r.status(line))
	}
}

// neverHit lists the breakpoints sent to the current session that
// never stopped the program. Logpoints never stop it, so they are left
// out.
func (c *debugChat) neverHit(display func(string) string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, path := range slices.Sorted(maps.Keys(c.files)) {
		for _, bp := range c.files[path] {
			if bp.sent && !bp.hit && bp.log == "" {
				out = append(out, fmt.Sprintf("%s:%d (%s)", display(path), bp.line, bp.status(bp.line)))
			}
		}
	}
	for _, bp := range c.functions {
		if bp.sent && !bp.hit {
			out = append(out, fmt.Sprintf("function %s (%s)", bp.name, bp.status(0)))
		}
	}
	return out
}

// describe lists the breakpoints and exception filters; caps are the
// current session's, nil without one.
func (c *debugChat) describe(display func(string) string, caps *dap.Capabilities) string {
	c.mu.Lock()
	var b strings.Builder
	n := 0
	for _, path := range slices.Sorted(maps.Keys(c.files)) {
		for _, bp := range c.files[path] {
			if n == 0 {
				b.WriteString("Breakpoints:\n")
			}
			n++
			fmt.Fprintf(&b, "  %s:%d%s  %s", display(path), bp.line, bp.options(), bp.status(bp.line))
			if bp.hit {
				b.WriteString("  hit")
			}
			b.WriteString("\n")
		}
	}
	if len(c.functions) > 0 {
		b.WriteString("Function breakpoints:\n")
	}
	for _, bp := range c.functions {
		fmt.Fprintf(&b, "  %s", bp.name)
		if bp.cond != "" {
			fmt.Fprintf(&b, "  if %s", bp.cond)
		}
		if bp.hits != "" {
			fmt.Fprintf(&b, "  hits %s", bp.hits)
		}
		fmt.Fprintf(&b, "  %s", bp.status(0))
		if bp.hit {
			b.WriteString("  hit")
		}
		b.WriteString("\n")
	}
	if n == 0 && len(c.functions) == 0 {
		b.WriteString("No breakpoints.\n")
	}
	c.mu.Unlock()
	b.WriteString(c.filterLine(caps))
	return strings.TrimRight(b.String(), "\n")
}

// filterLine describes the exception filters that are or will be on.
func (c *debugChat) filterLine(caps *dap.Capabilities) string {
	c.mu.Lock()
	chosen := c.filters
	c.mu.Unlock()
	switch {
	case chosen != nil && len(chosen) == 0:
		return "Exception breakpoints: none\n"
	case chosen != nil:
		return "Exception breakpoints: " + strings.Join(chosen, ", ") + "\n"
	case caps == nil:
		return "Exception breakpoints: the debugger's defaults\n"
	}
	defaults := c.exceptionFilters(*caps)
	if len(defaults) == 0 {
		return "Exception breakpoints: none (the debugger's defaults)\n"
	}
	return "Exception breakpoints: " + strings.Join(defaults, ", ") + " (the debugger's defaults)\n"
}

// describeFilters lists the adapter's exception filters, marking the
// ones that are or will be on.
func (c *debugChat) describeFilters(caps *dap.Capabilities) string {
	if caps == nil {
		return strings.TrimRight(c.filterLine(nil), "\n") +
			"\nThe debugger's filters are listed once a session starts."
	}
	if len(caps.ExceptionBreakpointFilters) == 0 {
		return "The debugger has no exception filters."
	}
	on := c.exceptionFilters(*caps)
	var b strings.Builder
	b.WriteString("Exception filters:\n")
	for _, f := range caps.ExceptionBreakpointFilters {
		mark := "off"
		if slices.Contains(on, f.Filter) {
			mark = "on"
		}
		fmt.Fprintf(&b, "  %s  %s  (%s", f.Filter, f.Label, mark)
		if f.Default {
			b.WriteString(", default")
		}
		b.WriteString(")")
		if f.Description != "" {
			b.WriteString("  " + f.Description)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

type flagKind int

const (
	flagValue flagKind = iota
	flagBool
	flagList
)

type flagSet map[string]flagKind

// parsedArgs are a command's positional arguments and options.
type parsedArgs struct {
	pos  []string
	opts map[string][]string
}

// parseDebuggerArgs parses options anywhere among the arguments, as
// -name or --name, with the value in the next argument or after "=".
// Arguments after "--", and after stopAfter positional ones, are all
// positional. An unknown argument that starts with a single "-" is
// positional too, so that negative numbers and expressions need no
// "--".
func parseDebuggerArgs(args []string, flags flagSet, stopAfter int) (parsedArgs, error) {
	p := parsedArgs{opts: make(map[string][]string)}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if stopAfter > 0 && len(p.pos) >= stopAfter {
			p.pos = append(p.pos, args[i:]...)
			break
		}
		if a == "--" {
			p.pos = append(p.pos, args[i+1:]...)
			break
		}
		if len(a) < 2 || a[0] != '-' {
			p.pos = append(p.pos, a)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(a[1:], "-"), "=")
		kind, ok := flags[name]
		if !ok {
			if strings.HasPrefix(a, "--") {
				return parsedArgs{}, fmt.Errorf("unknown option %s (put -- before arguments that start with -)", a)
			}
			p.pos = append(p.pos, a)
			continue
		}
		if kind == flagBool {
			if hasValue {
				return parsedArgs{}, fmt.Errorf("--%s takes no value", name)
			}
			p.opts[name] = []string{"true"}
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return parsedArgs{}, fmt.Errorf("--%s needs a value", name)
			}
			i++
			value = args[i]
		}
		if kind == flagList {
			p.opts[name] = append(p.opts[name], value)
		} else {
			p.opts[name] = []string{value}
		}
	}
	return p, nil
}

func (p parsedArgs) has(name string) bool {
	_, ok := p.opts[name]
	return ok
}

func (p parsedArgs) str(name string) string {
	if v := p.opts[name]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

func (p parsedArgs) list(name string) []string {
	return p.opts[name]
}

func (p parsedArgs) intOpt(name string, def int) (int, error) {
	if !p.has(name) {
		return def, nil
	}
	n, err := strconv.Atoi(p.str(name))
	if err != nil {
		return 0, fmt.Errorf("--%s takes a number, not %q", name, p.str(name))
	}
	return n, nil
}

// posInt returns the positional argument at i as a number, or def when
// there is none.
func (p parsedArgs) posInt(i, def int) (int, error) {
	if i >= len(p.pos) {
		return def, nil
	}
	n, err := strconv.Atoi(p.pos[i])
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", p.pos[i])
	}
	return n, nil
}

const debuggerIntro = `Drive a debugger (Debug Adapter Protocol) to see what a program does at
runtime: stop at a line, inspect variables and the call stack, step through
code and evaluate expressions.

Use it when a test fails or a program misbehaves and the cause is not evident
from the code. It answers "what is X here?" without editing code; prefer a
logpoint (set-breakpoint <file:line> --log "n={n}") to adding print statements.
`

const debuggerUsage = `
Pass one command per call as an array of arguments:
["set-breakpoint", "path/to/file:40"], ["continue"].

Each chat has one debug session at a time. Breakpoints persist across sessions
and are sent when the program starts, so set them before launch. Paths are
relative to the workspace root or absolute; lines are 1-based as read_file
shows them. Values in brackets are IDs for later commands: [frame 1000],
[ref 1003].

Commands that run the program return when it stops or exits, or after
yield_time_ms (default 10000) with state "running": call wait to keep waiting
or pause to interrupt. Every stop shows the location, source, variables, call
stack and new program output, so you rarely need stack-trace or variables
right after one. Terminate the session when you are done.

Session:
  launch <lang> [-e K=V]... [--cwd dir] [--stop-on-entry] [--set key=value]... [--] <program> [args...]
                         Run program under the debugger (the user approves it).
                         Options go before the program; what follows it are
                         the program's arguments
  attach <lang> <pid> [--set key=value]...
  attach <lang> --connect host:port [program]
                         Connect to an adapter already listening (e.g. debugpy --listen)
  restart                Terminate and launch again with the same arguments
  terminate              Stop the program and end the session
  disconnect [--terminate]
                         End the session; without --terminate the adapter
                         decides whether the program keeps running
  status | wait          The state now | wait for the next stop or exit
  output [--tail n]      All program output captured in this session

Breakpoints:
  set-breakpoint <file:line> [--if expr] [--hits n] [--log message]
  clear-breakpoint <file:line> | <file> | --function <name> | --all
  function-breakpoint <name> [--if expr] [--hits n]
  exception-breakpoints [filter...] | --none    (no arguments: list filters)
  breakpoints

Execution (default thread: the one that stopped):
  continue | next | step-in | step-out | step-back | reverse-continue [--thread id]
  pause [--thread id]
  goto <file:line>       Move execution to a line without running the code between

Inspection (default frame: the one selected with frame; the top after a stop):
  threads
  stack-trace [--thread id] [--start n] [--levels n]
  frame <n>              Select frame #n; show its source and variables
  scopes [--frame id]
  variables [ref] [--depth n] [--start n] [--count n]   (no ref: the frame's scopes)
  evaluate [--frame id] [--context repl|watch|hover|clipboard] [--] <expr...>
  set-variable <name> <value> [--ref scope-ref]
  set-expression <expr> <value>
  exception-info [--thread id]
  modules | loaded-sources | source <source-ref>
  disassemble <memref> [count] [--offset n]       (memref: a frame's ip)
  read-memory <memref> [count] [--offset n] | write-memory <memref> <base64> [--offset n]

--set passes adapter-specific launch/attach arguments: values are JSON when
they parse as JSON and strings otherwise; dotted keys nest.

To get readable answers, build the program with debug info and without
optimizations, as the recipes below show: optimized code has unreadable
locals and skips lines. attach debugs a program that is already running,
such as a server; adapters usually leave a program they attached to running
when the session disconnects.

Adapters usually stop where the program crashes, as stopped (exception: ...).
exception-breakpoints with no arguments lists the adapter's filters for the
exceptions it can also stop at, such as caught ones; the filters you pass
replace its defaults. Where no filter covers a panic, set a
function-breakpoint on the function that starts it.

`

const goRecipes = `Go (Delve):
  a test:            ["launch","go","--set","mode=test","--","./internal/sum","-test.run","^TestSum$"]
  a built binary:    ["launch","go","--set","mode=exec","--","./bin/app"]
  build tags:        ["launch","go","--set","buildFlags=-tags=integration","--","./cmd/app"]
  a running process: ["attach","go","<pid>"]
  Delve builds the program first. If launch stays "starting", the build may
  have failed: run go build or go vet to see why, then terminate. Build what
  you launch with mode=exec or attach to with go build -gcflags='all=-N -l'.
  Delve has no exception filters and stops at unrecovered panics; to stop at
  every panic, recovered or not: function-breakpoint runtime.gopanic.
`

const pythonRecipes = `Python (debugpy):
  a script:          ["launch","python","--","app.py","--flag"]
  a process started with python -m debugpy --listen 127.0.0.1:5678 app.py:
                     ["attach","python","--connect","127.0.0.1:5678"]
  debugpy stops at uncaught exceptions by default; to also stop where caught
  ones are raised: exception-breakpoints raised uncaught.
`

const lldbRecipes = `Rust, Zig, C and C++ (lldb-dap), each under its own language name:
  a built binary:    ["launch","rust","--","./target/debug/app","--flag"]
                     ["launch","c","--","./app"]
  a running process: ["attach","cpp","<pid>"]
  lldb-dap does not build the program: build it with cargo build (not
  --release), cc -g -O0 (c++ for C++), or zig build-exe in its default Debug
  mode. Crashes such as SIGSEGV or SIGABRT stop on their own. To stop where a
  C++ exception is thrown: exception-breakpoints cpp_throw. A Rust panic
  unwinds and exits instead: function-breakpoint rust_panic stops where it
  starts.
`

func debuggerDescription(languages []string) string {
	var b strings.Builder
	b.WriteString(debuggerIntro)
	fmt.Fprintf(&b, "\nConfigured languages: %s.\n", strings.Join(languages, ", "))
	b.WriteString(debuggerUsage)
	if slices.Contains(languages, "go") {
		b.WriteString(goRecipes)
	}
	if slices.Contains(languages, "python") {
		b.WriteString(pythonRecipes)
	}
	if slices.ContainsFunc(languages, func(l string) bool {
		return l == "rust" || l == "zig" || l == "c" || l == "cpp"
	}) {
		b.WriteString(lldbRecipes)
	}
	return strings.TrimRight(b.String(), "\n")
}
