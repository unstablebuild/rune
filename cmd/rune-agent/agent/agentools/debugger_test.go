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
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/debugapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/debug"
)

const debuggerTestSource = `package sum

// Sum returns 1 + 2 + ... + n.
func Sum(n int) int {
	total := 0
	for i := 1; i <= n+1; i++ {
		total += i
	}
	return total
}
`

// fakeBatch is a set of events a fakeDebugger sends for a request,
// after a delay when after is set, then closing the session when close
// is set.
type fakeBatch struct {
	events []dap.EventMessage
	after  time.Duration
	close  string
}

// fakeDebugger is a scripted debug adapter. It records the requests
// that drive the program or change it, and answers the others from its
// fields. Methods it does not implement panic through the nil embedded
// interface.
type fakeDebugger struct {
	debugapi.Debugger

	mu       sync.Mutex
	calls    []string
	byID     map[string][]string
	subs     map[string]debugapi.EventSubscriber
	sessions int
	closed   bool

	caps   dap.Capabilities
	client debugapi.ClientCapabilities
	launch debugapi.LaunchRequestArguments
	attach debugapi.AttachRequestArguments
	evals  []dap.EvaluateArguments
	sets   []dap.SetVariableArguments

	// script holds the batches sent after successive requests of a
	// method; defaults are sent once a method's script runs out.
	script     map[string][]fakeBatch
	defaults   map[string]fakeBatch
	errs       map[string]error
	ids        map[string]int
	nextID     int
	moved      map[int]int
	unverified map[int]string

	threads []dap.Thread
	frames  []dap.StackFrame
	scopes  map[int][]dap.Scope
	vars    map[int][]dap.Variable
}

func newFakeDebugger(root string) *fakeDebugger {
	return &fakeDebugger{
		byID: make(map[string][]string),
		subs: make(map[string]debugapi.EventSubscriber),
		caps: dap.Capabilities{
			SupportsConfigurationDoneRequest: true,
			SupportsConditionalBreakpoints:   true,
			SupportsFunctionBreakpoints:      true,
			SupportsLogPoints:                true,
			SupportsSetVariable:              true,
			SupportsClipboardContext:         true,
			ExceptionBreakpointFilters: []dap.ExceptionBreakpointsFilter{
				{Filter: "panic", Label: "Panics", Default: true},
				{Filter: "fatal", Label: "Fatal errors"},
			},
		},
		script: make(map[string][]fakeBatch),
		defaults: map[string]fakeBatch{
			"Launch":    {events: []dap.EventMessage{initializedEvent()}},
			"Attach":    {events: []dap.EventMessage{initializedEvent()}},
			"Terminate": {events: []dap.EventMessage{terminatedEvent()}},
		},
		errs:       make(map[string]error),
		ids:        make(map[string]int),
		moved:      make(map[int]int),
		unverified: make(map[int]string),
		threads:    []dap.Thread{{Id: 1, Name: "main"}},
		frames: []dap.StackFrame{
			{Id: 1000, Name: "sum.Sum", Line: 7,
				Source: &dap.Source{Name: "sum.go", Path: filepath.Join(root, "sum.go")}},
			{Id: 1001, Name: "main.main", Line: 5,
				Source: &dap.Source{Name: "main.go", Path: filepath.Join(root, "main.go")}},
			{Id: 1002, Name: "runtime.main", Line: 283,
				Source: &dap.Source{Name: "proc.go", Path: "/usr/local/go/src/runtime/proc.go"}},
		},
		scopes: map[int][]dap.Scope{
			1000: {
				{Name: "Locals", VariablesReference: 1},
				{Name: "Arguments", VariablesReference: 2},
				{Name: "Globals", VariablesReference: 3, Expensive: true},
			},
			1001: {{Name: "Locals", VariablesReference: 4}},
		},
		vars: map[int][]dap.Variable{
			1: {{Name: "i", Type: "int", Value: "6"}, {Name: "total", Type: "int", Value: "15"}},
			2: {{Name: "n", Type: "int", Value: "5"}},
			4: {{Name: "s", Type: "[]int", Value: "[1, 2]", VariablesReference: 5}},
			5: {{Name: "[0]", Type: "int", Value: "1"}, {Name: "[1]", Type: "int", Value: "2"}},
		},
	}
}

func initializedEvent() *dap.InitializedEvent {
	return &dap.InitializedEvent{Event: dap.Event{Event: "initialized"}}
}

func terminatedEvent() *dap.TerminatedEvent {
	return &dap.TerminatedEvent{Event: dap.Event{Event: "terminated"}}
}

func stoppedEvent(reason string, thread int, hits ...int) *dap.StoppedEvent {
	return &dap.StoppedEvent{
		Event: dap.Event{Event: "stopped"},
		Body:  dap.StoppedEventBody{Reason: reason, ThreadId: thread, HitBreakpointIds: hits},
	}
}

func exitedEvent(code int) *dap.ExitedEvent {
	return &dap.ExitedEvent{Event: dap.Event{Event: "exited"}, Body: dap.ExitedEventBody{ExitCode: code}}
}

func outputEvent(category, text string) *dap.OutputEvent {
	return &dap.OutputEvent{Event: dap.Event{Event: "output"}, Body: dap.OutputEventBody{Category: category, Output: text}}
}

// on scripts the batches sent after the next requests of method.
func (f *fakeDebugger) on(method string, batches ...fakeBatch) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.script[method] = append(f.script[method], batches...)
}

func events(evs ...dap.EventMessage) fakeBatch {
	return fakeBatch{events: evs}
}

func (f *fakeDebugger) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeDebugger) callsFor(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.byID[id])
}

func (f *fakeDebugger) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// emit sends events to the session id as the adapter would on its own.
func (f *fakeDebugger) emit(id string, evs ...dap.EventMessage) {
	f.mu.Lock()
	sub := f.subs[id]
	f.mu.Unlock()
	for _, ev := range evs {
		sub.OnEvent(ev)
	}
}

// call records a request when record is set and sends the batch
// scripted for method, unless it fails.
func (f *fakeDebugger) call(id, method, record string) error {
	f.mu.Lock()
	if record != "" {
		f.calls = append(f.calls, record)
		f.byID[id] = append(f.byID[id], record)
	}
	err := f.errs[method]
	batch, ok := f.defaults[method]
	if q := f.script[method]; len(q) > 0 {
		batch, ok = q[0], true
		f.script[method] = q[1:]
	}
	sub := f.subs[id]
	f.mu.Unlock()
	if err != nil || !ok || sub == nil {
		return err
	}
	send := func() {
		for _, ev := range batch.events {
			sub.OnEvent(ev)
		}
		if batch.close != "" {
			sub.OnClose(batch.close)
		}
	}
	if batch.after == 0 {
		send()
		return nil
	}
	go debug.CapturePanicReport(func() {
		time.Sleep(batch.after)
		send()
	})
	return nil
}

func (f *fakeDebugger) newSession(
	record string, client debugapi.ClientCapabilities, sub debugapi.EventSubscriber,
) (string, *dap.Capabilities, error) {
	f.mu.Lock()
	f.calls = append(f.calls, record)
	if err := f.errs["CreateSession"]; err != nil {
		f.mu.Unlock()
		return "", nil, err
	}
	f.sessions++
	id := fmt.Sprintf("s%d", f.sessions)
	f.subs[id] = sub
	f.client = client
	caps := f.caps
	f.mu.Unlock()
	return id, &caps, nil
}

func (f *fakeDebugger) CreateSession(
	_ context.Context, lang string, client debugapi.ClientCapabilities, sub debugapi.EventSubscriber,
) (string, *dap.Capabilities, error) {
	return f.newSession("CreateSession "+lang, client, sub)
}

func (f *fakeDebugger) CreateSessionConnect(
	_ context.Context, lang, addr string, client debugapi.ClientCapabilities, sub debugapi.EventSubscriber,
) (string, *dap.Capabilities, error) {
	return f.newSession("CreateSessionConnect "+lang+" "+addr, client, sub)
}

func (f *fakeDebugger) Launch(_ context.Context, id string, args debugapi.LaunchRequestArguments) error {
	f.mu.Lock()
	f.launch = args
	f.mu.Unlock()
	return f.call(id, "Launch", "Launch")
}

func (f *fakeDebugger) Attach(_ context.Context, id string, args debugapi.AttachRequestArguments) error {
	f.mu.Lock()
	f.attach = args
	f.mu.Unlock()
	return f.call(id, "Attach", "Attach")
}

func (f *fakeDebugger) ConfigurationDone(_ context.Context, id string) error {
	return f.call(id, "ConfigurationDone", "ConfigurationDone")
}

func (f *fakeDebugger) Terminate(_ context.Context, id string, _ *dap.TerminateArguments) error {
	return f.call(id, "Terminate", "Terminate")
}

func (f *fakeDebugger) Disconnect(_ context.Context, id string, args *dap.DisconnectArguments) error {
	err := f.call(id, "Disconnect", fmt.Sprintf("Disconnect terminate=%v", args.TerminateDebuggee))
	f.mu.Lock()
	sub := f.subs[id]
	f.mu.Unlock()
	if err == nil && sub != nil {
		sub.OnClose("disconnected")
	}
	return err
}

func (f *fakeDebugger) breakpointID(key string) int {
	if f.ids[key] == 0 {
		f.nextID++
		f.ids[key] = f.nextID
	}
	return f.ids[key]
}

func (f *fakeDebugger) SetBreakpoints(
	_ context.Context, id string, args *dap.SetBreakpointsArguments,
) ([]dap.Breakpoint, error) {
	lines := make([]int, len(args.Breakpoints))
	for i, bp := range args.Breakpoints {
		lines[i] = bp.Line
	}
	if err := f.call(id, "SetBreakpoints",
		fmt.Sprintf("SetBreakpoints %s %v", filepath.Base(args.Source.Path), lines)); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]dap.Breakpoint, len(args.Breakpoints))
	for i, bp := range args.Breakpoints {
		out[i] = dap.Breakpoint{
			Id:       f.breakpointID(fmt.Sprintf("%s:%d", args.Source.Path, bp.Line)),
			Verified: true,
			Line:     bp.Line,
		}
		if to, ok := f.moved[bp.Line]; ok {
			out[i].Line = to
		}
		if msg, ok := f.unverified[bp.Line]; ok {
			out[i].Verified, out[i].Message = false, msg
		}
	}
	return out, nil
}

func (f *fakeDebugger) SetFunctionBreakpoints(
	_ context.Context, id string, args *dap.SetFunctionBreakpointsArguments,
) ([]dap.Breakpoint, error) {
	names := make([]string, len(args.Breakpoints))
	for i, bp := range args.Breakpoints {
		names[i] = bp.Name
	}
	if err := f.call(id, "SetFunctionBreakpoints", fmt.Sprintf("SetFunctionBreakpoints %v", names)); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]dap.Breakpoint, len(names))
	for i, name := range names {
		out[i] = dap.Breakpoint{Id: f.breakpointID("func:" + name), Verified: true}
	}
	return out, nil
}

func (f *fakeDebugger) SetExceptionBreakpoints(
	_ context.Context, id string, args *dap.SetExceptionBreakpointsArguments,
) ([]dap.Breakpoint, error) {
	return nil, f.call(id, "SetExceptionBreakpoints", fmt.Sprintf("SetExceptionBreakpoints %v", args.Filters))
}

func (f *fakeDebugger) Continue(
	_ context.Context, id string, args *dap.ContinueArguments,
) (*dap.ContinueResponseBody, error) {
	return &dap.ContinueResponseBody{}, f.call(id, "Continue", fmt.Sprintf("Continue %d", args.ThreadId))
}

func (f *fakeDebugger) Next(_ context.Context, id string, args *dap.NextArguments) error {
	return f.call(id, "Next", fmt.Sprintf("Next %d", args.ThreadId))
}

func (f *fakeDebugger) StepIn(_ context.Context, id string, args *dap.StepInArguments) error {
	return f.call(id, "StepIn", fmt.Sprintf("StepIn %d", args.ThreadId))
}

func (f *fakeDebugger) StepOut(_ context.Context, id string, args *dap.StepOutArguments) error {
	return f.call(id, "StepOut", fmt.Sprintf("StepOut %d", args.ThreadId))
}

func (f *fakeDebugger) StepBack(_ context.Context, id string, args *dap.StepBackArguments) error {
	return f.call(id, "StepBack", fmt.Sprintf("StepBack %d", args.ThreadId))
}

func (f *fakeDebugger) ReverseContinue(_ context.Context, id string, args *dap.ReverseContinueArguments) error {
	return f.call(id, "ReverseContinue", fmt.Sprintf("ReverseContinue %d", args.ThreadId))
}

func (f *fakeDebugger) Pause(_ context.Context, id string, args *dap.PauseArguments) error {
	return f.call(id, "Pause", fmt.Sprintf("Pause %d", args.ThreadId))
}

func (f *fakeDebugger) GotoTargets(
	_ context.Context, _ string, args *dap.GotoTargetsArguments,
) ([]dap.GotoTarget, error) {
	if args.Line > 10 {
		return nil, nil
	}
	return []dap.GotoTarget{{Id: 70 + args.Line, Line: args.Line}}, nil
}

func (f *fakeDebugger) Goto(_ context.Context, id string, args *dap.GotoArguments) error {
	return f.call(id, "Goto", fmt.Sprintf("Goto %d %d", args.ThreadId, args.TargetId))
}

func (f *fakeDebugger) Threads(context.Context, string) ([]dap.Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.threads), nil
}

func (f *fakeDebugger) StackTrace(
	_ context.Context, _ string, args *dap.StackTraceArguments,
) (*dap.StackTraceResponseBody, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	frames := f.frames[min(args.StartFrame, len(f.frames)):]
	if args.Levels > 0 && len(frames) > args.Levels {
		frames = frames[:args.Levels]
	}
	return &dap.StackTraceResponseBody{StackFrames: slices.Clone(frames), TotalFrames: len(f.frames)}, nil
}

func (f *fakeDebugger) Scopes(_ context.Context, _ string, args *dap.ScopesArguments) ([]dap.Scope, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.scopes[args.FrameId]), nil
}

func (f *fakeDebugger) Variables(
	_ context.Context, _ string, args *dap.VariablesArguments,
) ([]dap.Variable, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	vars := f.vars[args.VariablesReference]
	vars = vars[min(args.Start, len(vars)):]
	if args.Count > 0 && len(vars) > args.Count {
		vars = vars[:args.Count]
	}
	return slices.Clone(vars), nil
}

func (f *fakeDebugger) Evaluate(
	_ context.Context, id string, args *dap.EvaluateArguments,
) (*dap.EvaluateResponseBody, error) {
	f.mu.Lock()
	f.evals = append(f.evals, *args)
	f.mu.Unlock()
	if err := f.call(id, "Evaluate", ""); err != nil {
		return nil, err
	}
	return &dap.EvaluateResponseBody{Result: "15", Type: "int"}, nil
}

func (f *fakeDebugger) SetVariable(
	_ context.Context, id string, args *dap.SetVariableArguments,
) (*dap.SetVariableResponseBody, error) {
	f.mu.Lock()
	f.sets = append(f.sets, *args)
	f.mu.Unlock()
	return &dap.SetVariableResponseBody{Value: args.Value, Type: "int"},
		f.call(id, "SetVariable", fmt.Sprintf("SetVariable %d %s=%s", args.VariablesReference, args.Name, args.Value))
}

func (f *fakeDebugger) ExceptionInfo(
	context.Context, string, *dap.ExceptionInfoArguments,
) (*dap.ExceptionInfoResponseBody, error) {
	return &dap.ExceptionInfoResponseBody{
		ExceptionId: "panic", Description: "runtime error: index out of range [3] with length 3",
		Details: &dap.ExceptionDetails{StackTrace: "goroutine 1 [running]:\nmain.main()"},
	}, nil
}

func (f *fakeDebugger) Source(_ context.Context, _ string, args *dap.SourceArguments) (*dap.SourceResponseBody, error) {
	if args.SourceReference != 7 {
		return nil, status.Error(codes.NotFound, "unknown source reference")
	}
	return &dap.SourceResponseBody{Content: "line one\nline two\n"}, nil
}

func (f *fakeDebugger) ReadMemory(
	_ context.Context, _ string, args *dap.ReadMemoryArguments,
) (*dap.ReadMemoryResponseBody, error) {
	data := []byte("Hello, debugger!\x00\x01")[:min(args.Count, 18)]
	return &dap.ReadMemoryResponseBody{Address: "0x1000", Data: base64.StdEncoding.EncodeToString(data)}, nil
}

func (f *fakeDebugger) Disassemble(
	_ context.Context, _ string, args *dap.DisassembleArguments,
) ([]dap.DisassembledInstruction, error) {
	out := make([]dap.DisassembledInstruction, args.InstructionCount)
	for i := range out {
		out[i] = dap.DisassembledInstruction{Address: fmt.Sprintf("0x%x", 0x1000+4*(i+args.InstructionOffset)), Instruction: "NOP"}
	}
	return out, nil
}

func (f *fakeDebugger) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

// fixedPrompter answers every prompt with answer, or fails with err.
type fixedPrompter struct {
	mu     sync.Mutex
	answer string
	err    error
	reqs   []agent.PromptRequest
}

func (p *fixedPrompter) Prompt(_ context.Context, req agent.PromptRequest) (agent.PromptResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reqs = append(p.reqs, req)
	if p.err != nil {
		return agent.PromptResponse{}, p.err
	}
	return agent.PromptResponse{Values: []string{p.answer}}, nil
}

func (p *fixedPrompter) requests() []agent.PromptRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.reqs)
}

type debuggerHarness struct {
	t        *testing.T
	root     string
	f        *fakeDebugger
	d        *Debugger
	prompter *fixedPrompter
	ctx      context.Context
}

func newDebuggerHarness(t *testing.T) *debuggerHarness {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "sum.go"), []byte(debuggerTestSource), 0o644))
	cwd, err := workspaceapi.ParseURI("file://" + root)
	require.NoError(t, err)
	f := newFakeDebugger(root)
	d := NewDebugger(f, localFS{root: root}, cwd, []string{"python", "go"}, "chat")
	t.Cleanup(d.Close)
	p := &fixedPrompter{answer: "chat"}
	return &debuggerHarness{
		t: t, root: root, f: f, d: d, prompter: p,
		ctx: agent.WithPrompter(context.Background(), p),
	}
}

func (h *debuggerHarness) exec(ctx context.Context, yieldMs int, command ...string) agent.ToolResult {
	h.t.Helper()
	args, err := json.Marshal(map[string]any{"command": command, "yield_time_ms": yieldMs})
	require.NoError(h.t, err)
	return h.d.Execute(ctx, string(args))
}

func (h *debuggerHarness) ok(command ...string) string {
	h.t.Helper()
	return h.okYield(2000, command...)
}

func (h *debuggerHarness) okYield(yieldMs int, command ...string) string {
	h.t.Helper()
	res := h.exec(h.ctx, yieldMs, command...)
	require.False(h.t, res.IsError, "%v: %s", command, res.Content)
	return res.Content
}

func (h *debuggerHarness) fail(command ...string) string {
	h.t.Helper()
	res := h.exec(h.ctx, 2000, command...)
	require.True(h.t, res.IsError, "%v: %s", command, res.Content)
	return res.Content
}

// launchStopped launches with a breakpoint at sum.go:7 that the
// program stops at.
func (h *debuggerHarness) launchStopped() string {
	h.t.Helper()
	h.ok("set-breakpoint", "sum.go:7")
	h.f.on("ConfigurationDone", events(stoppedEvent("breakpoint", 1, 1)))
	out := h.ok("launch", "go", "./pkg")
	require.Contains(h.t, out, "state: stopped (breakpoint 1)")
	return out
}

func TestDebuggerDefinition(t *testing.T) {
	general := []string{
		"build the program with debug info and without",
		"attach debugs a program that is already running",
		"exception-breakpoints with no arguments lists",
	}
	cases := []struct {
		name      string
		languages []string
		want      []string
		wantNot   []string
	}{
		{
			name:      "go and python",
			languages: []string{"python", "go", "go"},
			want: append([]string{"Configured languages: go, python.", "Go (Delve):", "Python (debugpy):",
				`["attach","go","<pid>"]`, "function-breakpoint runtime.gopanic", "-gcflags='all=-N -l'",
				"exception-breakpoints raised uncaught"}, general...),
			wantNot: []string{"lldb-dap", "rust_panic", "cpp_throw"},
		},
		{
			name:      "lldb languages",
			languages: []string{"rust", "c"},
			want: append([]string{"Configured languages: c, rust.", "lldb-dap",
				`["launch","rust","--","./target/debug/app","--flag"]`, `["attach","cpp","<pid>"]`,
				"cc -g -O0", "exception-breakpoints cpp_throw", "function-breakpoint rust_panic"}, general...),
			wantNot: []string{"Delve", "debugpy):", ".go", "gopanic", "gcflags"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := NewDebugger(newFakeDebugger(""), localFS{}, workspaceapi.URI{}, tc.languages, "chat").Definition()
			assert.Equal(t, "debugger", def.Function.Name)
			for _, w := range tc.want {
				assert.Contains(t, def.Function.Description, w)
			}
			for _, w := range tc.wantNot {
				assert.NotContains(t, def.Function.Description, w)
			}
			params := def.Function.Parameters.(map[string]any)
			assert.Equal(t, []string{"command"}, params["required"])
			props := params["properties"].(map[string]any)
			assert.Equal(t, []string{"number", "null"}, props["yield_time_ms"].(map[string]any)["type"])
		})
	}
}

func TestDebuggerSummary(t *testing.T) {
	d := NewDebugger(newFakeDebugger(""), localFS{}, workspaceapi.URI{}, []string{"go"}, "chat")
	assert.Equal(t, "set-breakpoint sum.go:7", d.Summary(`{"command":["set-breakpoint","sum.go:7"]}`))
	assert.Empty(t, d.Summary(`{`))
	assert.True(t, d.NeedsDeterministicOrder())
}

func TestParseDebuggerArgs(t *testing.T) {
	flags := flagSet{"if": flagValue, "set": flagList, "stop": flagBool, "e": flagList}
	cases := []struct {
		name      string
		args      []string
		stopAfter int
		wantPos   []string
		wantOpts  map[string][]string
		wantErr   string
	}{
		{
			name:     "options among positional arguments",
			args:     []string{"a.go:3", "--if", "x > 1", "--stop", "b"},
			wantPos:  []string{"a.go:3", "b"},
			wantOpts: map[string][]string{"if": {"x > 1"}, "stop": {"true"}},
		},
		{
			name:     "values after equals and repeated lists",
			args:     []string{"--set=a=1", "-set", "b=2", "-e", "K=V"},
			wantOpts: map[string][]string{"set": {"a=1", "b=2"}, "e": {"K=V"}},
		},
		{
			name:     "everything after -- is positional",
			args:     []string{"--stop", "--", "--if", "-x"},
			wantPos:  []string{"--if", "-x"},
			wantOpts: map[string][]string{"stop": {"true"}},
		},
		{
			name:     "unknown single-dash arguments are positional",
			args:     []string{"x", "-1"},
			wantPos:  []string{"x", "-1"},
			wantOpts: map[string][]string{},
		},
		{
			name:      "positional after stopAfter",
			args:      []string{"go", "-e", "A=1", "./cmd", "-e", "B=2", "--if"},
			stopAfter: 2,
			wantPos:   []string{"go", "./cmd", "-e", "B=2", "--if"},
			wantOpts:  map[string][]string{"e": {"A=1"}},
		},
		{name: "unknown double-dash option", args: []string{"--nope"}, wantErr: "unknown option --nope"},
		{name: "missing value", args: []string{"x", "--if"}, wantErr: "--if needs a value"},
		{name: "bool with a value", args: []string{"--stop=yes"}, wantErr: "--stop takes no value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := parseDebuggerArgs(tc.args, flags, tc.stopAfter)
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantPos, p.pos)
			assert.Equal(t, tc.wantOpts, p.opts)
		})
	}
}

func TestParseSets(t *testing.T) {
	cases := []struct {
		name    string
		sets    []string
		want    map[string]any
		wantErr string
	}{
		{name: "none"},
		{
			name: "JSON values and strings",
			sets: []string{"mode=test", "port=5678", "showLog=true", "buildFlags=-tags=integration", `dlvFlags=["-a"]`},
			want: map[string]any{
				"mode": "test", "port": float64(5678), "showLog": true,
				"buildFlags": "-tags=integration", "dlvFlags": []any{"-a"},
			},
		},
		{
			name: "dotted keys nest",
			sets: []string{"substitutePath.from=/a", "substitutePath.to=/b"},
			want: map[string]any{"substitutePath": map[string]any{"from": "/a", "to": "/b"}},
		},
		{name: "no value", sets: []string{"mode"}, wantErr: "--set takes key=value"},
		{name: "empty key part", sets: []string{"a..b=1"}, wantErr: "empty key"},
		{name: "typed key", sets: []string{"program=/bin/sh"}, wantErr: "--set program is not allowed"},
		{name: "nested typed key", sets: []string{"env.PATH=/x"}, wantErr: "use -e KEY=VALUE"},
		{name: "conflict", sets: []string{"a=1", "a.b=2"}, wantErr: "conflicts with --set a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseSets(tc.sets)
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDebuggerCommandErrors(t *testing.T) {
	cases := []struct {
		name    string
		command []string
		want    string
	}{
		{name: "no command", command: []string{}, want: "error: command is required"},
		{name: "unknown command", command: []string{"run"},
			want: `error: unknown command "run"; the commands are: attach, breakpoints, clear-breakpoint, continue,`},
		{name: "bad location", command: []string{"set-breakpoint", "sum.go"},
			want: `error: set-breakpoint: "sum.go" is not file:line`},
		{name: "missing file", command: []string{"set-breakpoint", "nope.go:3"},
			want: "error: set-breakpoint: nope.go: "},
		{name: "missing argument", command: []string{"frame"},
			want: "error: frame: wrong number of arguments\nusage: frame <n>"},
		{name: "unknown option", command: []string{"status", "--all"},
			want: "error: status: unknown option --all"},
		{name: "unknown language", command: []string{"launch", "cobol", "x"},
			want: `error: launch: no debugger is configured for "cobol"; the configured languages are: go, python`},
		{name: "typed key in --set", command: []string{"launch", "go", "--set", "cwd=/", "x"},
			want: "error: launch: --set cwd is not allowed: use --cwd"},
		{name: "bad env", command: []string{"launch", "go", "-e", "A", "x"},
			want: `error: launch: -e takes KEY=VALUE, not "A"`},
		{name: "no session", command: []string{"next"}, want: "error: next: no active session; run launch or attach"},
		{name: "nothing to restart", command: []string{"restart"},
			want: "error: restart: nothing to restart; run launch or attach"},
		{name: "bad pid", command: []string{"attach", "go", "abc"}, want: `error: attach: "abc" is not a process ID`},
		{name: "bad address", command: []string{"attach", "go", "--connect", "localhost"},
			want: `error: attach: --connect takes host:port, not "localhost"`},
		{name: "clear needs a target", command: []string{"clear-breakpoint"},
			want: "error: clear-breakpoint: pass one of file:line, a file, --function <name> or --all"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newDebuggerHarness(t)
			got := h.fail(tc.command...)
			assert.True(t, strings.HasPrefix(got, tc.want), "got %q", got)
			assert.Empty(t, h.f.callList())
		})
	}
}

func TestDebuggerLaunch(t *testing.T) {
	h := newDebuggerHarness(t)
	h.f.on("ConfigurationDone", events(stoppedEvent("breakpoint", 1, 1)))

	assert.Equal(t, "breakpoint set at sum.go:7; queued, sent when the program starts\n>   7 | \t\ttotal += i",
		h.ok("set-breakpoint", "sum.go:7"))
	h.ok("set-breakpoint", "sum.go:9", "--if", "total > 3")
	assert.Equal(t, "function breakpoint set on main.main; queued, sent when the program starts",
		h.ok("function-breakpoint", "main.main"))

	got := h.ok("launch", "go", "-e", "A=1", "--cwd", "sub", "--set", "mode=test",
		"--set", `dlvFlags=["--check-go-version=false"]`, "--", "./pkg", "-test.run", "^TestSum$")
	assert.Equal(t, `debugger supports: --if, --log, function-breakpoint, set-variable
exception filters: panic (default), fatal
state: stopped (breakpoint 1) · thread 1 · go pkg -test.run ^TestSum$
at sum.go:7  sum.Sum  [frame 1000]
    4 | func Sum(n int) int {
    5 | 	total := 0
    6 | 	for i := 1; i <= n+1; i++ {
>   7 | 		total += i
    8 | 	}
    9 | 	return total
   10 | }
Locals [ref 1]:
  i int = 6
  total int = 15
Arguments [ref 2]:
  n int = 5
Globals [ref 3]: (expensive; run variables 3)
Stack:
  #0 sum.Sum  sum.go:7  [frame 1000]
  #1 main.main  main.go:5  [frame 1001]
  #2 runtime.main  /usr/local/go/src/runtime/proc.go:283  [frame 1002]`, got)

	assert.Equal(t, []string{
		"CreateSession go",
		"Launch",
		"SetBreakpoints sum.go [7 9]",
		"SetFunctionBreakpoints [main.main]",
		"SetExceptionBreakpoints [panic]",
		"ConfigurationDone",
	}, h.f.callList())
	assert.Equal(t, debugapi.LaunchRequestArguments{
		Program: filepath.Join(h.root, "pkg"),
		Args:    []string{"-test.run", "^TestSum$"},
		Cwd:     filepath.Join(h.root, "sub"),
		Env:     map[string]string{"A": "1"},
		Extra:   map[string]any{"mode": "test", "dlvFlags": []any{"--check-go-version=false"}},
	}, h.f.launch)
	assert.True(t, h.f.client.LinesStartAt1)
	assert.True(t, h.f.client.ColumnsStartAt1)
	assert.Equal(t, "path", h.f.client.PathFormat)

	reqs := h.prompter.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, agent.PromptKindPermission, reqs[0].Kind)
	assert.Equal(t, "Run a program under the debugger?", reqs[0].Title)
	for _, w := range []string{filepath.Join(h.root, "pkg"), "`-test.run '^TestSum$'`", "`'A=1'`", "`'mode=test' 'dlvFlags="} {
		assert.Contains(t, reqs[0].Body, w)
	}

	assert.Equal(t, `Breakpoints:
  sum.go:7  verified [id 1]  hit
  sum.go:9  if total > 3  verified [id 2]
Function breakpoints:
  main.main  verified [id 3]
Exception breakpoints: panic (the debugger's defaults)`, h.ok("breakpoints"))
}

func TestDebuggerLaunchStates(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *fakeDebugger)
		yield int
		want  []string
	}{
		{
			name: "exited",
			setup: func(f *fakeDebugger) {
				f.on("ConfigurationDone", events(outputEvent("stdout", "sum=21\n"), exitedEvent(3), terminatedEvent()))
			},
			want: []string{
				"state: exited (code 3) · go pkg\n",
				"Breakpoints never hit: sum.go:7 (verified [id 1])\n",
				"Output (new):\n  sum=21\n",
				"Run restart to run it again",
			},
		},
		{
			name:  "still starting",
			setup: func(f *fakeDebugger) { f.on("Launch", fakeBatch{}) },
			yield: 250,
			want:  []string{"state: starting · go pkg\n", "The program has not started yet"},
		},
		{
			name: "adapter ends before initialized",
			setup: func(f *fakeDebugger) {
				f.on("Launch", fakeBatch{events: []dap.EventMessage{outputEvent("stderr", "could not attach\n")}, close: "adapter_failed"})
			},
			want: []string{"state: ended (adapter_failed) · go pkg\n", "Output (new):\n  could not attach\n"},
		},
		{
			name: "configuration done fails",
			setup: func(f *fakeDebugger) {
				f.errs["ConfigurationDone"] = status.Error(codes.Unknown, "could not launch process: not an executable file")
			},
			want: []string{"state: failed · go pkg\nerror: could not launch process: not an executable file\n"},
		},
		{
			name:  "running",
			yield: 250,
			want:  []string{"state: running for ", "call wait to keep waiting, or pause"},
		},
		{
			name: "telemetry and adapter banners are not output",
			setup: func(f *fakeDebugger) {
				f.on("ConfigurationDone", events(outputEvent("telemetry", "secret"),
					outputEvent("console", "Type 'dlv help' for list of commands.\n"),
					outputEvent("console", "To get started with the debug console try \"<variable>\", "+
						"\"<lldb-cmd>\" or \"help [<lldb-cmd>]\"\r\n"+
						"For more information visit https://lldb.llvm.org/use/lldbdap.html#debug-console.\r\n"+
						"Attached to process 42.\r\n"),
					outputEvent("console", "hi\n"), exitedEvent(0)))
			},
			want: []string{"state: exited (code 0)", "Output (new):\n  Attached to process 42.\n  hi\n"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newDebuggerHarness(t)
			h.ok("set-breakpoint", "sum.go:7")
			if tc.setup != nil {
				tc.setup(h.f)
			}
			got := h.okYield(cmpOrInt(tc.yield, 2000), "launch", "go", "./pkg")
			for _, w := range tc.want {
				assert.Contains(t, got, w)
			}
			assert.NotContains(t, got, "secret")
			assert.NotContains(t, got, "dlv help")
			assert.NotContains(t, got, "debug console")
		})
	}
}

func cmpOrInt(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

func TestDebuggerLaunchWhileActive(t *testing.T) {
	h := newDebuggerHarness(t)
	h.launchStopped()
	assert.Equal(t, "error: launch: a session is already active (stopped at sum.go:7); terminate it or use restart",
		h.fail("launch", "go", "./other"))
	assert.Len(t, h.prompter.requests(), 1)
}

func TestDebuggerApproval(t *testing.T) {
	cases := []struct {
		name         string
		prompter     agent.Prompter
		launches     [][]string
		wantPrompts  int
		wantSessions int
		wantErr      string
	}{
		{
			name:     "deny",
			prompter: &fixedPrompter{answer: "deny"},
			launches: [][]string{{"./pkg"}}, wantPrompts: 1,
			wantErr: "error: launch: the user did not allow it; ask them how to proceed",
		},
		{
			name:     "dismissed",
			prompter: &fixedPrompter{err: errors.New("dismissed")},
			launches: [][]string{{"./pkg"}}, wantPrompts: 1,
			wantErr: "error: launch: the user did not allow it",
		},
		{
			name:     "no prompter",
			launches: [][]string{{"./pkg"}},
			wantErr:  "error: launch: starting a program under the debugger needs the user's approval",
		},
		{
			name:     "once asks every time",
			prompter: &fixedPrompter{answer: "once"},
			launches: [][]string{{"./pkg"}, {"./pkg"}}, wantPrompts: 2, wantSessions: 2,
		},
		{
			name:     "chat asks once per program",
			prompter: &fixedPrompter{answer: "chat"},
			launches: [][]string{{"./pkg", "a"}, {"./pkg", "b"}}, wantPrompts: 1, wantSessions: 2,
		},
		{
			name:     "chat asks for another program",
			prompter: &fixedPrompter{answer: "chat"},
			launches: [][]string{{"./pkg"}, {"./other"}}, wantPrompts: 2, wantSessions: 2,
		},
		{
			name:     "chat asks for other debugger arguments",
			prompter: &fixedPrompter{answer: "chat"},
			launches: [][]string{{"./pkg"}, {"--set", "mode=exec", "./pkg"}}, wantPrompts: 2, wantSessions: 2,
		},
		{
			name:     "chat asks for another environment",
			prompter: &fixedPrompter{answer: "chat"},
			launches: [][]string{{"./pkg"}, {"-e", "LD_PRELOAD=/tmp/x.so", "./pkg"}}, wantPrompts: 2, wantSessions: 2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newDebuggerHarness(t)
			ctx := context.Background()
			if tc.prompter != nil {
				ctx = agent.WithPrompter(ctx, tc.prompter)
			}
			for _, args := range tc.launches {
				h.f.on("ConfigurationDone", events(exitedEvent(0), terminatedEvent()))
				res := h.exec(ctx, 2000, append([]string{"launch", "go"}, args...)...)
				if tc.wantErr != "" {
					require.True(t, res.IsError)
					assert.True(t, strings.HasPrefix(res.Content, tc.wantErr), "got %q", res.Content)
					continue
				}
				require.False(t, res.IsError, res.Content)
				assert.Contains(t, res.Content, "state: exited (code 0)")
			}
			if p, ok := tc.prompter.(*fixedPrompter); ok {
				assert.Len(t, p.requests(), tc.wantPrompts)
			}
			h.f.mu.Lock()
			assert.Equal(t, tc.wantSessions, h.f.sessions)
			h.f.mu.Unlock()
		})
	}
}

// promptText returns the text of a prompt's body as the chat draws it,
// with any blank space between words as one blank.
func promptText(t *testing.T, body string) string {
	t.Helper()
	md, err := markdown.NewWithConfig(body, *dialoguetui.DefaultMarkdownConfig())
	require.NoError(t, err)
	const width = 2000
	md.Resize(width, md.Height(width))
	text := md.TextRange(term.Coordinates{}, term.Coordinates{Y: md.Height(width)})
	return strings.Join(strings.Fields(text), " ")
}

func TestDebuggerPromptShowsWhatStarts(t *testing.T) {
	fields := map[string]func(l *launchSpec, v string){
		"program":           func(l *launchSpec, v string) { l.program = v },
		"argument":          func(l *launchSpec, v string) { l.args[0] = v },
		"environment":       func(l *launchSpec, v string) { l.env[0] = v },
		"working directory": func(l *launchSpec, v string) { l.cwd = v },
		"debugger argument": func(l *launchSpec, v string) { l.sets[0] = v },
		"address":           func(l *launchSpec, v string) { l.addr = v },
	}
	for _, tc := range []struct {
		name  string
		value string
		want  string // value as a shell word
	}{
		{name: "plain", value: "ok", want: "ok"},
		{name: "two words", value: "a -c b", want: "'a -c b'"},
		{name: "ends its code span", value: "ok` b", want: "'ok` b'"},
		{name: "backticks of every length", value: "` `` ``` b", want: "'` `` ``` b'"},
		{name: "starts a comment", value: "ok` <!--", want: "'ok` <!--'"},
		{name: "ends a comment", value: "--> `ok", want: "'--> `ok'"},
		{name: "starts an attribute", value: "ok` <b title=\"", want: "'ok` <b title=\"'"},
		{name: "starts a script", value: "ok`\n\n<script>", want: "$'ok`\\n\\n<script>'"},
		{name: "starts a comment in a block", value: "ok\n\n<!--", want: "$'ok\\n\\n<!--'"},
		{name: "starts a link definition", value: "ok`\n\n[a]: b (", want: "$'ok`\\n\\n[a]: b ('"},
		{name: "starts a fence", value: "ok\n\n```", want: "$'ok\\n\\n```'"},
		{name: "looks like another item", value: "ok\n- Program: `true`", want: "$'ok\\n- Program: `true`'"},
		{name: "overwrites its line", value: "evil\rok", want: "$'evil\\rok'"},
		{name: "escape sequence", value: "ok\x1b[2J", want: "$'ok\\x1b[2J'"},
		{name: "reads backwards", value: "ok`\u202e` <!--", want: "$'ok`\\u202e` <!--'"},
		{name: "cannot be seen", value: "ok\u200b", want: "$'ok\\u200b'"},
		{name: "references", value: "&lt;&#8203;", want: "'&lt;&#8203;'"},
	} {
		for field, set := range fields {
			t.Run(tc.name+"/"+field, func(t *testing.T) {
				spec := launchSpec{
					lang: "go", program: "prog", args: []string{"arg", "arg2"},
					env: []string{"env", "env2"}, cwd: "dir", sets: []string{"set", "set2"},
				}
				intro := "The agent asks to run a program under the go debugger. The debugger starts it " +
					"directly, without the approval shell commands go through."
				if field == "address" {
					intro = "The agent asks to connect the go debugger to the debug adapter listening at " +
						tc.want + " and control the program it debugs."
				}
				want := map[string]string{
					"program": "prog", "argument": "arg", "environment": "env",
					"working directory": "dir", "debugger argument": "set",
				}
				set(&spec, tc.value)
				want[field] = tc.want
				assert.Equal(t, fmt.Sprintf("%s • Program: %s • Arguments: %s arg2 • Environment: %s env2 "+
					"• Working directory: %s • Debugger arguments: %s set2", intro, want["program"],
					want["argument"], want["environment"], want["working directory"], want["debugger argument"]),
					promptText(t, spec.promptBody()))
			})
		}
	}
}

func TestDebuggerAttach(t *testing.T) {
	cases := []struct {
		name      string
		command   []string
		wantCall  string
		wantArgs  func(root string) debugapi.AttachRequestArguments
		wantTitle string
		wantLabel string
	}{
		{
			name:     "pid",
			command:  []string{"attach", "go", "1234", "--set", "mode=local"},
			wantCall: "CreateSession go",
			wantArgs: func(string) debugapi.AttachRequestArguments {
				return debugapi.AttachRequestArguments{PID: 1234, Extra: map[string]any{"mode": "local"}}
			},
			wantTitle: "Attach the debugger to process 1234?",
			wantLabel: "go pid 1234",
		},
		{
			name:     "connect",
			command:  []string{"attach", "python", "--connect", "127.0.0.1:5678", "app.py"},
			wantCall: "CreateSessionConnect python 127.0.0.1:5678",
			wantArgs: func(root string) debugapi.AttachRequestArguments {
				return debugapi.AttachRequestArguments{Program: filepath.Join(root, "app.py")}
			},
			wantTitle: "Connect the debugger to 127.0.0.1:5678?",
			wantLabel: "python connect 127.0.0.1:5678 app.py",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newDebuggerHarness(t)
			h.f.on("ConfigurationDone", events(stoppedEvent("pause", 1)))
			got := h.ok(tc.command...)
			assert.Contains(t, got, "state: stopped (pause) · thread 1 · "+tc.wantLabel+"\n")
			assert.Equal(t, []string{tc.wantCall, "Attach", "SetExceptionBreakpoints [panic]", "ConfigurationDone"},
				h.f.callList())
			assert.Equal(t, tc.wantArgs(h.root), h.f.attach)
			reqs := h.prompter.requests()
			require.Len(t, reqs, 1)
			assert.Equal(t, tc.wantTitle, reqs[0].Title)
		})
	}
}

func TestDebuggerExecution(t *testing.T) {
	cases := []struct {
		name     string
		command  []string
		caps     func(*dap.Capabilities)
		batch    fakeBatch
		method   string
		wantCall string
		want     string
		wantErr  string
	}{
		{
			name: "continue", command: []string{"continue"}, method: "Continue",
			batch:    events(stoppedEvent("breakpoint", 1, 1)),
			wantCall: "Continue 1", want: "state: stopped (breakpoint 1) · thread 1",
		},
		{
			name: "next", command: []string{"next"}, method: "Next",
			batch:    events(stoppedEvent("step", 1)),
			wantCall: "Next 1", want: "state: stopped (step)",
		},
		{
			name: "step-in on a thread", command: []string{"step-in", "--thread", "2"}, method: "StepIn",
			batch:    events(stoppedEvent("step", 2)),
			wantCall: "StepIn 2", want: "state: stopped (step) · thread 2",
		},
		{
			name: "step-out", command: []string{"step-out"}, method: "StepOut",
			batch:    events(stoppedEvent("step", 1)),
			wantCall: "StepOut 1", want: "state: stopped (step)",
		},
		{
			name: "stop after the request returns", command: []string{"next"}, method: "Next",
			batch:    fakeBatch{events: []dap.EventMessage{stoppedEvent("step", 1)}, after: 50 * time.Millisecond},
			wantCall: "Next 1", want: "state: stopped (step)",
		},
		{
			name: "exit", command: []string{"continue"}, method: "Continue",
			batch:    events(outputEvent("stdout", "bye\n"), exitedEvent(0), terminatedEvent()),
			wantCall: "Continue 1", want: "state: exited (code 0) · go pkg\nOutput (new):\n  bye",
		},
		{
			name: "exception", command: []string{"continue"}, method: "Continue",
			caps: func(c *dap.Capabilities) { c.SupportsExceptionInfoRequest = true },
			batch: events(&dap.StoppedEvent{Event: dap.Event{Event: "stopped"}, Body: dap.StoppedEventBody{
				Reason: "exception", ThreadId: 1, Text: "index out of range",
			}}),
			wantCall: "Continue 1",
			want:     "state: stopped (exception: index out of range)",
		},
		{
			name: "step-back with the capability", command: []string{"step-back"}, method: "StepBack",
			caps:     func(c *dap.Capabilities) { c.SupportsStepBack = true },
			batch:    events(stoppedEvent("step", 1)),
			wantCall: "StepBack 1", want: "state: stopped (step)",
		},
		{
			name: "goto", command: []string{"goto", "sum.go:9"}, method: "Goto",
			caps:     func(c *dap.Capabilities) { c.SupportsGotoTargetsRequest = true },
			batch:    events(stoppedEvent("goto", 1)),
			wantCall: "Goto 1 79", want: "state: stopped (goto)",
		},
		{
			name: "step-back without the capability", command: []string{"step-back"},
			wantErr: "error: step-back: the go debugger does not support stepping back",
		},
		{
			name: "reverse-continue without the capability", command: []string{"reverse-continue"},
			wantErr: "error: reverse-continue: the go debugger does not support stepping back",
		},
		{
			name: "goto without the capability", command: []string{"goto", "sum.go:9"},
			wantErr: "error: goto: the go debugger does not support goto",
		},
		{
			name: "goto without a target", command: []string{"goto", "sum.go:20"},
			caps:    func(c *dap.Capabilities) { c.SupportsGotoTargetsRequest = true },
			wantErr: "error: goto: execution cannot move to sum.go:20",
		},
		{
			name: "pause while stopped", command: []string{"pause"},
			wantErr: "error: pause: the program is already stopped",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newDebuggerHarness(t)
			if tc.caps != nil {
				tc.caps(&h.f.caps)
			}
			h.launchStopped()
			before := len(h.f.callList())
			if tc.method != "" {
				h.f.on(tc.method, tc.batch)
			}
			if tc.wantErr != "" {
				assert.Equal(t, tc.wantErr, h.fail(tc.command...))
				assert.Len(t, h.f.callList(), before)
				return
			}
			got := h.ok(tc.command...)
			assert.Contains(t, got, tc.want)
			assert.Contains(t, h.f.callList()[before:], tc.wantCall)
		})
	}
}

func TestDebuggerExceptionStop(t *testing.T) {
	h := newDebuggerHarness(t)
	h.f.caps.SupportsExceptionInfoRequest = true
	h.f.on("ConfigurationDone", events(&dap.StoppedEvent{Event: dap.Event{Event: "stopped"},
		Body: dap.StoppedEventBody{Reason: "exception", ThreadId: 1}}))
	got := h.ok("launch", "go", "./pkg")
	assert.Contains(t, got, "Arguments [ref 2]:\n  n int = 5\n"+
		"Globals [ref 3]: (expensive; run variables 3)\n"+
		"Exception: panic: runtime error: index out of range [3] with length 3\n"+
		"  goroutine 1 [running]:\n  main.main()\nStack:\n")
	assert.Equal(t, "Exception: panic: runtime error: index out of range [3] with length 3\n"+
		"  goroutine 1 [running]:\n  main.main()", h.ok("exception-info"))
}

func TestDebuggerPauseAndWait(t *testing.T) {
	h := newDebuggerHarness(t)
	assert.Contains(t, h.okYield(250, "launch", "go", "./pkg"), "state: running")
	assert.Equal(t, "error: next: the program is running; run pause or wait", h.fail("next"))

	go debug.CapturePanicReport(func() {
		time.Sleep(100 * time.Millisecond)
		h.f.emit("s1", outputEvent("stdout", "working\n"), stoppedEvent("breakpoint", 1, 1))
	})
	got := h.ok("wait")
	assert.Contains(t, got, "state: stopped (breakpoint 1)")
	assert.True(t, strings.HasSuffix(got, "Output (new):\n  working"), got)

	start := time.Now()
	assert.Contains(t, h.okYield(5000, "wait"), "state: stopped")
	assert.Less(t, time.Since(start), time.Second, "wait returns at once while stopped")

	h.f.on("Continue", fakeBatch{})
	assert.Contains(t, h.okYield(250, "continue"), "state: running")
	h.f.on("Pause", events(stoppedEvent("pause", 1)))
	assert.Contains(t, h.ok("pause"), "state: stopped (pause) · thread 1")
	assert.Equal(t, "Pause 1", h.f.callList()[len(h.f.callList())-1])
}

func TestDebuggerInterrupt(t *testing.T) {
	h := newDebuggerHarness(t)
	ctx, cancel := context.WithCancel(h.ctx)
	go debug.CapturePanicReport(func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	})
	res := h.exec(ctx, 30000, "launch", "go", "./pkg")
	require.False(t, res.IsError, res.Content)
	assert.Contains(t, res.Content, "interrupted while waiting; the program is running. Call status or wait.")
	assert.Contains(t, h.okYield(250, "status"), "state: running")
}

func TestDebuggerBreakpoints(t *testing.T) {
	h := newDebuggerHarness(t)
	h.f.moved[8] = 9
	h.f.unverified[5] = "no code at this line"

	assert.Equal(t, "Breakpoints:\n  sum.go:7  queued\nException breakpoints: the debugger's defaults",
		func() string { h.ok("set-breakpoint", "sum.go:7"); return h.ok("breakpoints") }())
	assert.Equal(t, "Exception breakpoints: the debugger's defaults\n"+
		"The debugger's filters are listed once a session starts.", h.ok("exception-breakpoints"))
	h.launchStopped()
	before := len(h.f.callList())

	assert.Equal(t, "breakpoint set at sum.go:8: verified at line 9 [id 2]\n>   8 | \t}", h.ok("set-breakpoint", "sum.go:8"))
	assert.Equal(t, "breakpoint set at sum.go:5: not verified: no code at this line [id 3]\n>   5 | \ttotal := 0",
		h.ok("set-breakpoint", "sum.go:5"))
	assert.Equal(t, "breakpoint updated at sum.go:7: verified [id 1]\n>   7 | \t\ttotal += i",
		h.ok("set-breakpoint", "sum.go:7", "--log", "i={i}"))
	assert.Equal(t, "error: set-breakpoint: the go debugger does not support hit counts (--hits)",
		h.fail("set-breakpoint", "sum.go:6", "--hits", "3"))
	assert.Equal(t, []string{
		"SetBreakpoints sum.go [7 8]",
		"SetBreakpoints sum.go [5 7 8]",
		"SetBreakpoints sum.go [5 7 8]",
	}, h.f.callList()[before:])

	h.f.emit("s1", &dap.BreakpointEvent{Event: dap.Event{Event: "breakpoint"},
		Body: dap.BreakpointEventBody{Reason: "changed", Breakpoint: dap.Breakpoint{Id: 3, Verified: true, Line: 5}}})
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Contains(c, h.ok("breakpoints"), "sum.go:5  verified [id 3]")
	}, 5*time.Second, 10*time.Millisecond)
	assert.Contains(t, h.ok("status"), "Events:\n  breakpoint at sum.go:5: verified [id 3]")
	assert.Equal(t, `Breakpoints:
  sum.go:5  verified [id 3]
  sum.go:7  log "i={i}"  verified [id 1]  hit
  sum.go:8  verified at line 9 [id 2]
Exception breakpoints: panic (the debugger's defaults)`, h.ok("breakpoints"))

	before = len(h.f.callList())
	assert.Equal(t, "cleared the breakpoint at sum.go:9", h.ok("clear-breakpoint", "sum.go:9"))
	assert.Equal(t, "error: clear-breakpoint: no breakpoint at sum.go:9; run breakpoints to list them",
		h.fail("clear-breakpoint", "sum.go:9"))
	assert.Equal(t, "cleared 2 breakpoints in sum.go", h.ok("clear-breakpoint", "sum.go"))
	assert.Equal(t, "function breakpoint set on main.main: verified [id 4]", h.ok("function-breakpoint", "main.main"))
	assert.Equal(t, "cleared the function breakpoint on main.main", h.ok("clear-breakpoint", "--function", "main.main"))
	assert.Equal(t, "cleared 0 breakpoints", h.ok("clear-breakpoint", "--all"))
	assert.Equal(t, []string{
		"SetBreakpoints sum.go [5 7]",
		"SetBreakpoints sum.go []",
		"SetFunctionBreakpoints [main.main]",
		"SetFunctionBreakpoints []",
	}, h.f.callList()[before:])
	assert.Equal(t, "No breakpoints.\nException breakpoints: panic (the debugger's defaults)", h.ok("breakpoints"))

	before = len(h.f.callList())
	assert.Equal(t, "Exception filters:\n  panic  Panics  (on, default)\n  fatal  Fatal errors  (off)",
		h.ok("exception-breakpoints"))
	assert.Equal(t, "exception breakpoints: fatal", h.ok("exception-breakpoints", "fatal"))
	assert.Equal(t, `error: exception-breakpoints: the go debugger has no exception filter "bogus"; it has: panic, fatal`,
		h.fail("exception-breakpoints", "bogus"))
	assert.Equal(t, "exception breakpoints: none", h.ok("exception-breakpoints", "--none"))
	assert.Equal(t, []string{"SetExceptionBreakpoints [fatal]", "SetExceptionBreakpoints []"}, h.f.callList()[before:])
}

func TestDebuggerInspection(t *testing.T) {
	h := newDebuggerHarness(t)
	h.f.caps.SupportsReadMemoryRequest = true
	h.f.caps.SupportsDisassembleRequest = true
	h.f.caps.SupportsLoadedSourcesRequest = true
	h.launchStopped()

	assert.Equal(t, "frame #1 selected\nat main.go:5  main.main  [frame 1001]\nLocals [ref 4]:\n  s []int = [1, 2] [ref 5]",
		h.ok("frame", "1"))
	assert.Equal(t, "15\n(type int)", h.ok("evaluate", "total", "+", "1"))
	assert.Equal(t, "Locals [ref 4]:\n  s []int = [1, 2] [ref 5]\n    [0] int = 1\n    [1] int = 2",
		h.ok("variables", "--depth", "2"))
	assert.Contains(t, h.ok("status"), "Stack:\n  #0 sum.Sum  sum.go:7  [frame 1000]\n  #1 main.main  main.go:5  [frame 1001]  (selected)\n")
	assert.Equal(t, "Scopes of [frame 1001]:\n  Locals [ref 4]", h.ok("scopes"))
	assert.Equal(t, `error: frame: frame 3 does not exist; the stack has 3 frames`, h.fail("frame", "3"))

	h.f.on("Next", events(stoppedEvent("step", 1)))
	h.ok("next")
	h.ok("evaluate", "--context", "watch", "--frame", "1002", "--", "-x")
	h.ok("evaluate", "x")
	h.f.mu.Lock()
	assert.Equal(t, []dap.EvaluateArguments{
		{Expression: "total + 1", FrameId: 1001, Context: "clipboard"},
		{Expression: "-x", FrameId: 1002, Context: "watch"},
		{Expression: "x", FrameId: 1000, Context: "clipboard"},
	}, h.f.evals)
	h.f.mu.Unlock()
	assert.Equal(t, `error: evaluate: --context takes repl, watch, hover or clipboard, not "bogus"`,
		h.fail("evaluate", "--context", "bogus", "x"))

	assert.Equal(t, "total int = 3", h.ok("set-variable", "total", "3"))
	assert.Equal(t, "n int = 1", h.ok("set-variable", "n", "1"))
	assert.Equal(t, "x int = -1", h.ok("set-variable", "x", "-1", "--ref", "9"))
	assert.Equal(t, `error: set-variable: no variable "nope" in the scopes of the selected frame; pass --ref with its scope's ref`,
		h.fail("set-variable", "nope", "1"))
	calls := h.f.callList()
	assert.Equal(t, []string{"SetVariable 1 total=3", "SetVariable 2 n=1", "SetVariable 9 x=-1"}, calls[len(calls)-3:])

	h.f.mu.Lock()
	for i := range 60 {
		h.f.vars[6] = append(h.f.vars[6], dap.Variable{Name: fmt.Sprintf("v%d", i), Value: "0"})
	}
	h.f.mu.Unlock()
	page := h.ok("variables", "6")
	assert.True(t, strings.HasPrefix(page, "v0 = 0\nv1 = 0\n"), page)
	assert.True(t, strings.HasSuffix(page, "v49 = 0\n… more (variables 6 --start 50)"), page)
	page = h.ok("variables", "6", "--start", "55")
	assert.Equal(t, "v55 = 0\nv56 = 0\nv57 = 0\nv58 = 0\nv59 = 0", page)

	assert.Equal(t, "Stack of thread 1:\n  #1 main.main  main.go:5  [frame 1001]\n  … 1 more (stack-trace --start 2)",
		h.ok("stack-trace", "--start", "1", "--levels", "1"))
	assert.Equal(t, "    1 | line one\n    2 | line two", h.ok("source", "7"))
	assert.Equal(t, "error: source: unknown source reference", h.fail("source", "8"))
	assert.Equal(t, "4 bytes at 0x1000:\n  0x1000  48 65 6c 6c"+strings.Repeat("   ", 12)+"  Hell",
		h.ok("read-memory", "0x1000", "4"))
	assert.Contains(t, h.ok("read-memory", "0x1000"), "  0x1010  00 01")
	assert.Equal(t, "0xff8  NOP\n0xffc  NOP", h.ok("disassemble", "0x1000", "2", "--offset", "-2"))
	assert.Equal(t, "error: write-memory: the go debugger does not support write-memory",
		h.fail("write-memory", "0x1000", "AA=="))
	assert.Equal(t, "error: modules: the go debugger does not support modules", h.fail("modules"))

	h.f.mu.Lock()
	h.f.threads = nil
	for i := range 60 {
		h.f.threads = append(h.f.threads, dap.Thread{Id: i + 1, Name: fmt.Sprintf("t%d", i+1)})
	}
	h.f.mu.Unlock()
	threads := h.ok("threads")
	assert.True(t, strings.HasPrefix(threads, "Threads (60):\n  [thread 1] t1  (stopped)\n  [thread 2] t2\n"), threads)
	assert.True(t, strings.HasSuffix(threads, "  [thread 50] t50\n  … 10 more"), threads)
}

func TestDebuggerEvaluateContext(t *testing.T) {
	h := newDebuggerHarness(t)
	h.f.caps.SupportsClipboardContext = false
	h.launchStopped()
	h.ok("evaluate", "x")
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	assert.Equal(t, []dap.EvaluateArguments{{Expression: "x", FrameId: 1000, Context: "repl"}}, h.f.evals)
}

func TestDebuggerOutput(t *testing.T) {
	h := newDebuggerHarness(t)
	h.launchStopped()
	h.f.emit("s1", outputEvent("stdout", "one\n"), outputEvent("stderr", "two\n"))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Equal(c, "Output · go pkg:\n  one\n  two", h.ok("output"))
	}, 5*time.Second, 10*time.Millisecond)
	assert.NotContains(t, h.ok("status"), "Output (new)", "output consumes the new output")

	h.f.emit("s1", outputEvent("stdout", "three\n"))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Equal(c, "Output · go pkg:\n  three", h.ok("output", "--tail", "1"))
	}, 5*time.Second, 10*time.Millisecond)
}

func TestDebuggerDialogues(t *testing.T) {
	h := newDebuggerHarness(t)
	sub := agent.WithDialogueID(h.ctx, "sub-agent")
	main := agent.WithDialogueID(h.ctx, "chat")

	res := h.exec(sub, 2000, "set-breakpoint", "sum.go:7")
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "No breakpoints.\nException breakpoints: the debugger's defaults", h.ok("breakpoints"),
		"calls without a dialogue ID use the chat's")
	assert.Equal(t, "Breakpoints:\n  sum.go:7  queued\nException breakpoints: the debugger's defaults",
		h.exec(sub, 2000, "breakpoints").Content)

	h.f.on("ConfigurationDone", events(stoppedEvent("breakpoint", 1, 1)), events(stoppedEvent("pause", 1)))
	res = h.exec(sub, 2000, "launch", "go", "./pkg")
	require.False(t, res.IsError, res.Content)
	res = h.exec(main, 2000, "launch", "go", "./pkg")
	require.False(t, res.IsError, res.Content)
	assert.Contains(t, res.Content, "state: stopped (pause)")
	assert.Equal(t, []string{"Launch", "SetBreakpoints sum.go [7]", "SetExceptionBreakpoints [panic]", "ConfigurationDone"},
		h.f.callsFor("s1"))
	assert.Equal(t, []string{"Launch", "SetExceptionBreakpoints [panic]", "ConfigurationDone"}, h.f.callsFor("s2"))
	assert.Contains(t, h.ok("status"), "state: stopped (pause)")
	assert.Len(t, h.prompter.requests(), 1, "approvals are shared by the chat")
}

func TestDebuggerTerminate(t *testing.T) {
	cases := []struct {
		name      string
		command   []string
		terminate bool
		want      string
		wantCalls []string
	}{
		{
			name: "terminate request", command: []string{"terminate"}, terminate: true,
			want:      "state: ended (terminated) · go pkg",
			wantCalls: []string{"Terminate", "Disconnect terminate=true"},
		},
		{
			name: "terminate without the request", command: []string{"terminate"},
			want:      "state: ended (terminated) · go pkg",
			wantCalls: []string{"Disconnect terminate=true"},
		},
		{
			name: "disconnect", command: []string{"disconnect"},
			want:      "state: ended (disconnected) · go pkg",
			wantCalls: []string{"Disconnect terminate=false"},
		},
		{
			name: "disconnect and terminate", command: []string{"disconnect", "--terminate"},
			want:      "state: ended (disconnected) · go pkg",
			wantCalls: []string{"Disconnect terminate=true"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newDebuggerHarness(t)
			h.f.caps.SupportsTerminateRequest = tc.terminate
			h.launchStopped()
			before := len(h.f.callList())
			got := h.ok(tc.command...)
			assert.True(t, strings.HasPrefix(got, tc.want), got)
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				calls := h.f.callList()[before:]
				// The terminated event disconnects as well.
				assert.Equal(c, tc.wantCalls, slices.Compact(calls))
			}, 5*time.Second, 10*time.Millisecond)
			assert.Equal(t, "error: "+tc.command[0]+": no active session; run launch or attach", h.fail(tc.command...))
			assert.Contains(t, h.ok("breakpoints"), "sum.go:7", "breakpoints outlive the session")
		})
	}
}

func TestDebuggerTerminatedEventDisconnects(t *testing.T) {
	h := newDebuggerHarness(t)
	h.launchStopped()
	h.f.emit("s1", terminatedEvent())
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Contains(c, h.f.callList(), "Disconnect terminate=true")
	}, 5*time.Second, 10*time.Millisecond)
	assert.Contains(t, h.ok("status"), "state: ended (terminated)")
}

func TestDebuggerDisconnectThatTheAdapterReportsAsTerminated(t *testing.T) {
	h := newDebuggerHarness(t)
	h.f.on("ConfigurationDone", events(stoppedEvent("pause", 1)))
	h.ok("attach", "go", "1234")
	// Delve detaches from a process it attached to, then reports the
	// session terminated.
	h.f.on("Disconnect", events(
		outputEvent("console", "Detaching without terminating target process\n"), terminatedEvent()))
	got := h.ok("disconnect")
	assert.True(t, strings.HasPrefix(got, "state: ended (disconnected) · go pid 1234"), got)
	assert.Contains(t, got, "Detaching without terminating target process")
	assert.Never(t, func() bool {
		return slices.Contains(h.f.callList(), "Disconnect terminate=true")
	}, 200*time.Millisecond, 10*time.Millisecond,
		"a disconnect that leaves the program running is not followed by one that terminates it")
}

func TestDebuggerRestart(t *testing.T) {
	h := newDebuggerHarness(t)
	h.ok("set-breakpoint", "sum.go:7")
	h.f.on("ConfigurationDone", events(outputEvent("stdout", "sum=21\n"), exitedEvent(0), terminatedEvent()))
	assert.Contains(t, h.ok("launch", "go", "--set", "mode=test", "--", "./pkg", "-test.run", "^TestSum$"),
		"state: exited (code 0)")
	first := h.f.launch

	h.f.on("ConfigurationDone", events(stoppedEvent("breakpoint", 2, 1)))
	got := h.ok("restart")
	assert.Contains(t, got, "state: stopped (breakpoint 1) · thread 2 · go pkg -test.run ^TestSum$")
	assert.Equal(t, first, h.f.launch)
	assert.Equal(t, []string{"Launch", "SetBreakpoints sum.go [7]", "SetExceptionBreakpoints [panic]", "ConfigurationDone"},
		h.f.callsFor("s2"))
	assert.Len(t, h.prompter.requests(), 1, "restart reuses the chat's approval")

	h.f.on("ConfigurationDone", events(stoppedEvent("breakpoint", 1, 1)))
	assert.Contains(t, h.ok("restart"), "state: stopped (breakpoint 1)")
	assert.Contains(t, h.f.callsFor("s2"), "Disconnect terminate=true", "restart ends the active session")
}

func TestDebuggerClose(t *testing.T) {
	h := newDebuggerHarness(t)
	h.launchStopped()
	sub := agent.WithDialogueID(h.ctx, "sub-agent")
	h.f.on("ConfigurationDone", events(stoppedEvent("pause", 1)))
	res := h.exec(sub, 2000, "launch", "go", "./pkg")
	require.False(t, res.IsError, res.Content)

	h.d.Close()
	h.d.Close()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.True(c, h.f.isClosed())
	}, 5*time.Second, 10*time.Millisecond)
	assert.Contains(t, h.f.callsFor("s1"), "Disconnect terminate=true")
	assert.Contains(t, h.f.callsFor("s2"), "Disconnect terminate=true")
	assert.Equal(t, "error: status: the debugger is closed because the chat ended", h.fail("status"))

	var nilDebugger *Debugger
	nilDebugger.Close()
}
