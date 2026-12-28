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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"

	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/configedit"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
	"unstable.build/rune/internal/debug"
)

// recordingWindowManager is a stub browserapi.WindowManager that records the
// arguments passed to Tab so tests can verify the visible label, the number
// of SetWindowContent calls, and every SetTabActivity call so tests can
// follow a chat tab's activity.
type recordingWindowManager struct {
	gotURI     workspaceapi.URI
	gotIcon    rune
	gotName    string
	gotHandler browserapi.Handler

	setContentCalls int

	statusMu  sync.Mutex
	statusURI workspaceapi.URI
	reports   []tabReport
	statusErr error
}

// tabReport is a status report and the URI it was made at.
type tabReport struct {
	uri    workspaceapi.URI
	status browserapi.TabStatus
}

func (m *recordingWindowManager) Focus() (browserapi.Window, error) { return nil, nil }
func (m *recordingWindowManager) Split(
	_ browserapi.Orientation, _ browserapi.Window, _ browserapi.Handler,
) (browserapi.Window, error) {
	return nil, nil
}
func (m *recordingWindowManager) Floating(
	_ browserapi.Floating, _ browserapi.FloatingConfig,
) (browserapi.Window, error) {
	return nil, nil
}
func (m *recordingWindowManager) Bar(_ browserapi.BarConfig, _ tui.Handler) error { return nil }
func (m *recordingWindowManager) Tab(
	uri workspaceapi.URI, icon rune, name string, h browserapi.Handler,
) (browserapi.Handler, error) {
	m.gotURI = uri
	m.gotIcon = icon
	m.gotName = name
	m.gotHandler = h
	return h, nil
}
func (m *recordingWindowManager) SetWindowContent(_ browserapi.Window, _ browserapi.Handler) error {
	m.setContentCalls++
	return nil
}
func (m *recordingWindowManager) CloseWindow(_ browserapi.Window) error { return nil }

func (m *recordingWindowManager) SetTabStatus(uri workspaceapi.URI, status browserapi.TabStatus) error {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	m.statusURI = uri
	m.reports = append(m.reports, tabReport{uri: uri, status: status})
	return m.statusErr
}

func (m *recordingWindowManager) tabStatuses() []browserapi.TabStatus {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	statuses := make([]browserapi.TabStatus, len(m.reports))
	for i, r := range m.reports {
		statuses[i] = r.status
	}
	return statuses
}

// tabReports returns the reports made at uri.
func (m *recordingWindowManager) tabReports(uri workspaceapi.URI) []browserapi.TabStatus {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	var statuses []browserapi.TabStatus
	for _, r := range m.reports {
		if sameURI(r.uri, uri) {
			statuses = append(statuses, r.status)
		}
	}
	return statuses
}

func (m *recordingWindowManager) reset() {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	m.reports = nil
}

// channelSender is a chatSender that takes every event, on itself.
type channelSender chan dialoguetui.MessageEvent

func (c channelSender) send(ev dialoguetui.MessageEvent) bool {
	c <- ev
	return true
}

// recordingOpener is a browserapi.ResourceOpener that records the
// resources it opens.
type recordingOpener struct {
	mu     sync.Mutex
	opened []workspaceapi.URI
}

func (o *recordingOpener) Open(uri workspaceapi.URI) (browserapi.Handler, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.opened = append(o.opened, uri)
	return nil, nil
}

func (o *recordingOpener) Show(workspaceapi.URI) error { return nil }

func (o *recordingOpener) openedURIs() []workspaceapi.URI {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.opened)
}

// newChatTestHandler returns a handler whose chats svc answers and
// store keeps, and the window manager it opens their tabs with.
func newChatTestHandler(
	t *testing.T, svc llmapi.Service, store dialoguemanager.Store,
) (*aiEditorHandler, *recordingWindowManager) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	wm := &recordingWindowManager{}
	fs := nopFileSystem{}
	return &aiEditorHandler{
		ctx:            ctx,
		llmSvc:         svc,
		defaultModel:   "test-model",
		dialogueStore:  store,
		wm:             wm,
		n:              stubNotifications{},
		o:              &recordingOpener{},
		p:              term.NopInterrupter(),
		config:         configedit.NopConfig(),
		skillRegistry:  skills.NewRegistry(fs, dirURI(""), nil, nil),
		toolRegistry:   agent.NewRegistry(),
		agentsConfig:   agent.NewConfig([]agent.Definition{{ID: "default", AllowAny: true}}),
		cwd:            dirURI(""),
		fs:             fs,
		memoryDataPath: t.TempDir(),
	}, wm
}

// openBareChat opens a view of a session of the chat id that runs no
// agent, for tests of what its views show. It must not be given
// commands, which no adapter handles.
func openBareChat(t *testing.T, h *aiEditorHandler, id string) (*chatSession, *chat) {
	t.Helper()
	if h.ctx == nil {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		h.ctx = ctx
	}
	if h.fs == nil {
		h.fs = nopFileSystem{}
	}
	uri, err := getModelUri(id, "test-model")
	require.NoError(t, err)
	s := newChatSession(h, id, uri)
	h.openChats.Store(id, s)
	c, err := s.attach(workspaceapi.URI{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, c.content.Close()) })
	return s, c
}

// stubNotifications is a no-op browserapi.Notifications. wrapDialogueHandler
// calls Notify(LevelInfo, "canceled completion request") when Ctrl-C cancels
// an in-flight completion; the test does not assert on it.
type stubNotifications struct{}

func (stubNotifications) Notify(_ browserapi.NotificationLevel, _ string, _ ...any) (string, error) {
	return "", nil
}
func (stubNotifications) NotifyOnce(_ browserapi.NotificationLevel, _ string, _ ...any) (string, error) {
	return "", nil
}
func (stubNotifications) UpdateNotificationProgress(_, _ string, _, _ int64) error { return nil }

// memDialogueStore is the minimum dialoguemanager.Store needed to drive the
// agent loop in tests.
type memDialogueStore struct {
	mu        sync.Mutex
	dialogues map[string]dialoguemanager.Dialogue
}

func newMemDialogueStore() *memDialogueStore {
	return &memDialogueStore{dialogues: make(map[string]dialoguemanager.Dialogue)}
}

func (s *memDialogueStore) Health(context.Context) error { return nil }

func (s *memDialogueStore) Create(_ context.Context, d dialoguemanager.Dialogue) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.dialogues[d.ID]; ok {
		return storageapi.ErrAlreadyExists
	}
	s.dialogues[d.ID] = d
	return nil
}

func (s *memDialogueStore) Get(_ context.Context, id string) (dialoguemanager.Dialogue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.dialogues[id]
	if !ok {
		return dialoguemanager.Dialogue{}, storageapi.ErrNotFound
	}
	return d, nil
}

func (s *memDialogueStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.dialogues, id)
	return nil
}

func (s *memDialogueStore) AppendMessages(
	_ context.Context, d dialoguemanager.Dialogue, msgs []llmapi.Message, _ llmapi.DialogueUsage,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing := s.dialogues[d.ID]
	existing.Messages = append(existing.Messages, msgs...)
	s.dialogues[d.ID] = existing
	return nil
}

func (s *memDialogueStore) List(
	context.Context,
) (iterator.Iterator[dialoguemanager.DialogueHeader], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	headers := make([]dialoguemanager.DialogueHeader, 0, len(s.dialogues))
	for _, d := range s.dialogues {
		headers = append(headers, d.Header())
	}
	slices.SortFunc(headers, func(a, b dialoguemanager.DialogueHeader) int {
		return strings.Compare(a.ID, b.ID)
	})
	return iterator.FromSlice(headers), nil
}

func (s *memDialogueStore) ArchiveAndReplace(
	_ context.Context, p dialoguemanager.ArchiveAndReplaceParams,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	archived := p.Dialogue
	archived.ID = p.ArchivedDialogueID
	s.dialogues[archived.ID] = archived
	replaced := p.Dialogue
	replaced.Messages = slices.Clone(p.Messages)
	replaced.ApprovedPlan = p.ApprovedPlan
	replaced.TurnState = p.TurnState
	s.dialogues[replaced.ID] = replaced
	return nil
}

func (s *memDialogueStore) SetTurnState(_ context.Context, id string, ts dialoguemanager.TurnState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.dialogues[id]
	if !ok {
		return storageapi.ErrNotFound
	}
	d.TurnState = ts
	s.dialogues[id] = d
	return nil
}

func (s *memDialogueStore) SetOverrides(_ context.Context, id string, o dialoguemanager.Overrides) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.dialogues[id]
	if !ok {
		return storageapi.ErrNotFound
	}
	d.Overrides = o
	s.dialogues[id] = d
	return nil
}

// promptFlusher wraps a wrapped chat tui.Handler with an async barrier
// that drains the dialogue handler's consumeIncoming goroutine and the
// scripted agent loop after every Handle. This lets
// handlertest.RunHandlerSequence drive the public handler interface
// (Handle/Draw/Cursor/Resize) and assert against the rendered frame the
// user would see — no private fields or component methods are touched.
type promptFlusher struct {
	t           *testing.T
	inner       tui.Handler
	interruptCh <-chan struct{}
	settle      time.Duration
}

func (a *promptFlusher) Handle(ev term.Event) (exit, handled bool) {
	exit, handled = a.inner.Handle(ev)
	a.flush()
	return
}

func (a *promptFlusher) Resize(w, h int)    { a.inner.Resize(w, h) }
func (a *promptFlusher) Draw(w term.Writer) { a.inner.Draw(w) }
func (a *promptFlusher) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	return a.inner.Cursor()
}
func (a *promptFlusher) Selection() (string, bool) { return a.inner.Selection() }

// flush waits for the dialogue tx consumer to publish at least one
// interrupt and then for it to stay quiet for the settle window, so
// any cascading agent-loop events triggered by the most recent input
// have rendered before the next assertion runs.
//
// The first interrupt may arrive after the agent loop reaches the
// prompter and the prompter sends the prompt event on tx, which can
// involve several goroutine hops. The first-event grace window is
// therefore generous; subsequent events use the shorter settle window
// to detect quiescence.
func (a *promptFlusher) flush() {
	const firstEventGrace = 500 * time.Millisecond
	deadline := time.After(3 * time.Second)
	gotAny := false
	for {
		grace := a.settle
		if !gotAny {
			grace = firstEventGrace
		}
		select {
		case <-a.interruptCh:
			gotAny = true
		case <-time.After(grace):
			return
		case <-deadline:
			a.t.Logf("promptFlusher: timed out draining interrupt channel")
			return
		}
	}
}

// nopFileSystem mirrors the helper from the agent package; redeclared here
// so the extension package does not depend on agent test files.
type nopFileSystem struct{}

func (nopFileSystem) URI(string) (workspaceapi.URI, error) {
	return workspaceapi.URI{}, nil
}
func (nopFileSystem) OpenFile(string, int, os.FileMode) (workspaceapi.File, error) {
	return nil, os.ErrNotExist
}
func (nopFileSystem) Remove(string) error                   { return nil }
func (nopFileSystem) Stat(string) (os.FileInfo, error)      { return nil, os.ErrNotExist }
func (nopFileSystem) ReadDir(string) ([]os.DirEntry, error) { return nil, nil }
func (nopFileSystem) MkdirAll(string, os.FileMode) error    { return nil }

// dirRecordingFS records the directories it is asked to create.
type dirRecordingFS struct {
	nopFileSystem

	mu   sync.Mutex
	dirs []string
}

func (f *dirRecordingFS) MkdirAll(path string, _ os.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dirs = append(f.dirs, path)
	return nil
}

// lookupExec answers LookPath with bin and err, runs every command
// successfully, and records the names it looked up and the commands it
// was given.
type lookupExec struct {
	bin string
	err error

	mu     sync.Mutex
	cmds   []workspaceapi.Cmd
	looked []string
}

func (e *lookupExec) Start(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	e.mu.Lock()
	e.cmds = append(e.cmds, cmd)
	e.mu.Unlock()
	cmd.Watcher.WatchProcess() <- nil
	return 1, nil
}

func (e *lookupExec) Signal(workspaceapi.Pid, syscall.Signal) error { return nil }
func (e *lookupExec) Close() error                                  { return nil }

func (e *lookupExec) commands() []workspaceapi.Cmd {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.cmds)
}

func (e *lookupExec) lookups() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.looked)
}

// fakeInstallRoot resolves paths under the data directory of a workspace
// host, as extensionapi.Workspace does with the install root the IDE
// resolved on that host.
type fakeInstallRoot struct {
	root string
	err  error
}

func (r fakeInstallRoot) FindInstalledResource(_ context.Context, relpath string) (string, error) {
	if r.err != nil {
		return "", r.err
	}
	return path.Join(r.root, relpath), nil
}

func dirURI(dir string) workspaceapi.URI {
	u, _ := workspaceapi.ParseURI("file://" + dir)
	return u
}

// promptHandlerOpts configures the e2e handler fixture.
type promptHandlerOpts struct {
	// toolArgs is the JSON payload the scripted llmapi.Service emits as
	// the ask_user_question arguments. When empty the agent loop is
	// never started (used by tests that drive prompt events directly).
	toolArgs string
	// extraPrompt, when set, is sent on the dialogue tx channel during
	// setup. Tests that exercise the PromptInputMode branch use this
	// to install a RequiresInput option that ask_user_question itself
	// never produces.
	extraPrompt *dialoguetui.MessageEvent
	// toolName is the tool the scripted llmapi.Service calls with
	// toolArgs; ask_user_question when empty. exit_plan_mode is
	// registered too, saving plans in a temporary directory.
	toolName string
}

// newPromptHandler wires a stub llmapi.Service through agent.Agent →
// ask_user_question → tuiPrompter → dialoguetui → wrapDialogueHandler
// and returns the resulting tui.Handler wrapped in promptFlusher so
// handlertest.RunHandlerSequence can drive it deterministically.
func newPromptHandler(t *testing.T, opts promptHandlerOpts) tui.Handler {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	toolName := opts.toolName
	if toolName == "" {
		toolName = "ask_user_question"
	}
	// Stub llmapi.Service: one scripted tool-call response, followed by
	// a stop reply so the agent loop terminates after the tool returns
	// "prompt dismissed".
	svc := llmtest.New(
		[]llmapi.ModelEntry{{Provider: "test", Name: "test-model", ContextWindow: 128_000}},
		llmtest.Response{
			ToolCalls: []llmapi.ToolCall{{
				ID:   "call-1",
				Type: llmapi.ToolTypeFunction,
				Function: llmapi.FunctionCall{
					Name:      toolName,
					Arguments: opts.toolArgs,
				},
			}},
			FinishReason: llmapi.FinishReasonToolCall,
		},
		llmtest.Response{
			Chunks:       []string{"done"},
			FinishReason: llmapi.FinishReasonStop,
		},
	)

	// The interrupter doubles as a barrier: every time the dialogue
	// consumer publishes one (after applying a MessageEvent), the
	// promptFlusher sees it and continues.
	interruptCh := make(chan struct{}, 64)
	interrupter := term.FuncInterrupter(func(context.Context) error {
		select {
		case interruptCh <- struct{}{}:
		default:
		}
		return nil
	})

	comp := dialoguetui.NewComponent(dialoguetui.ComponentConfig{})
	mu := new(sync.Mutex)
	dhandler, tx, rx := dialoguetui.Handler(ctx, mu, comp, interrupter)

	owner := &aiEditorHandler{n: stubNotifications{}, p: interrupter}
	syncComp := syncComponent{mu: mu, comp: comp, h: owner, tab: newTabStatusReporter(owner.wm, workspaceapi.URI{}, owner.n)}

	prompter := &tuiPrompter{tx: tx, chat: syncComp}
	askUser := agentools.NewAskUser(prompter)
	registry := agent.NewRegistry(askUser, agentools.NewExitPlan(t.TempDir(), prompter, nil))
	skillReg := skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
	store := newMemDialogueStore()
	ag := agent.NewAgent(svc, registry, skillReg, store, agent.NoMemory(), agent.Config{
		SystemPrompt: "test",
		Model:        llmapi.ModelEntry{Provider: "test", Name: "test-model", ContextWindow: 128_000},
		Prompter:     prompter,
	})

	wrapped, msgRx := owner.wrapDialogueHandler(ctx, syncComp, dhandler, rx, "e2e-fixture")

	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case req, ok := <-msgRx:
				if !ok {
					return
				}
				it := ag.Run(req.ctx, "test-dialogue", req.modelText)
				for {
					if _, more := it.Next(req.ctx); !more {
						break
					}
				}
				_ = it.Close()
			}
		}
	})

	if opts.extraPrompt != nil {
		tx <- *opts.extraPrompt
		// Wait for the dialogue handler's consumer to apply the event
		// before returning. Without this, the first key the test sends
		// may race ahead of the prompt becoming active.
		select {
		case <-interruptCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for extra prompt to be consumed")
		}
	}

	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})

	return &promptFlusher{
		t:           t,
		inner:       wrapped,
		interruptCh: interruptCh,
		settle:      50 * time.Millisecond,
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

const (
	frameWidth  = 40
	frameHeight = 10
	// promptFrameHeight leaves room for a selection prompt's key hint, so
	// the prompt's title stays on screen.
	promptFrameHeight = frameHeight + 3
)

// blanks builds a row of trailing spaces of frameWidth length.
func blanks() string { return strings.Repeat(" ", frameWidth) }

func pad(s string) string {
	if len(s) >= frameWidth {
		return s
	}
	return s + strings.Repeat(" ", frameWidth-len(s))
}

func frame(lines ...string) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = pad(l)
	}
	return strings.Join(out, "\n")
}

// applyPatchResponse scripts one apply_patch tool call that creates a
// new file via an Add File patch so the tool reports it as touched and
// the agent's auto-diagnostics candidate selection fires.
func applyPatchResponse(callID, path string) llmtest.Response {
	patch := "*** Begin Patch\n*** Add File: " + path + "\n+print('hi')\n*** End Patch"
	args, _ := json.Marshal(map[string]string{"patch": patch})
	return llmtest.Response{
		ToolCalls: []llmapi.ToolCall{{
			ID:   callID,
			Type: llmapi.ToolTypeFunction,
			Function: llmapi.FunctionCall{
				Name:      "apply_patch",
				Arguments: string(args),
			},
		}},
		FinishReason: llmapi.FinishReasonToolCall,
	}
}

// assistantSyntheticDiagCalls counts auto-injected check_file_errors
// tool calls (their IDs are prefixed "auto-diag-") carried on assistant
// messages in a captured request.
func assistantSyntheticDiagCalls(msgs []llmapi.Message) int {
	n := 0
	for _, m := range msgs {
		if m.Role != llmapi.RoleAssistant {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.Function.Name == "check_file_errors" &&
				strings.HasPrefix(tc.ID, "auto-diag-") {
				n++
			}
		}
	}
	return n
}

// utf8E2EHandler wires the real chat tab handler to a scripted
// llmapi.Service that emits a sequence of read_file / grep_files tool
// calls covering each Layer of the RUNE-179 fix. It returns the
// wrapped tui.Handler plus the scripted service so the test can
// inspect the captured request log after the sequence completes.
func utf8E2EHandler(t *testing.T, svc *llmtest.Service, workspaceDir string) tui.Handler {
	return agentE2EHandler(t, svc, workspaceDir, nil)
}

// agentE2EHandler wires a scripted llmapi.Service through the full agent
// loop against a real on-disk workspace, optionally installing a stub
// LSP so tests can exercise check_file_errors behavior. When lsp is nil
// the agent runs without a language server, matching the UTF-8 fixture.
func agentE2EHandler(t *testing.T, svc *llmtest.Service, workspaceDir string, lsp semanticapi.LSP) tui.Handler {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	interruptCh := make(chan struct{}, 64)
	interrupter := term.FuncInterrupter(func(context.Context) error {
		select {
		case interruptCh <- struct{}{}:
		default:
		}
		return nil
	})

	comp := dialoguetui.NewComponent(dialoguetui.ComponentConfig{})
	mu := new(sync.Mutex)
	dhandler, _, rx := dialoguetui.Handler(ctx, mu, comp, interrupter)

	cwd, err := workspaceapi.ParseURI("file://" + workspaceDir)
	require.NoError(t, err)

	fs := testLocalFS{root: workspaceDir}
	tools, tracker := agentools.DefaultTools(
		fs, testLocalExec{}, cwd, lsp, agentools.NoIndex(), agentools.Config{}, configedit.NopConfig(),
	)
	// LSP-backed tools (including check_file_errors) are only wired when
	// the fixture installs an LSP; they share DefaultTools' tracker so
	// auto-diagnostics can find the registered check_file_errors tool.
	if lsp != nil {
		tools = append(tools, agentools.LSPTools(lsp, fs, nil, cwd, tracker)...)
	}
	// DefaultTools does not include grep_files (the host-side ripgrep
	// integration covers that path in production). RUNE-179 fixed the
	// in-process grep_files implementation, so register it explicitly
	// for this e2e fixture.
	tools = append(tools, agentools.NewGrepFiles(fs, cwd, agentools.NewFileTracker(), agentools.NoIndex()))
	registry := agent.NewRegistry(tools...)
	skillReg := skills.NewRegistry(fs, cwd, nil, nil)
	store := newMemDialogueStore()
	ag := agent.NewAgent(svc, registry, skillReg, store, agent.NoMemory(), agent.Config{
		SystemPrompt: "test",
		Model:        llmapi.ModelEntry{Provider: "test", Name: "test-model", ContextWindow: 128_000},
		Workspace:    cwd,
	})

	owner := &aiEditorHandler{n: stubNotifications{}, p: interrupter}
	syncComp := syncComponent{mu: mu, comp: comp, h: owner, tab: newTabStatusReporter(owner.wm, workspaceapi.URI{}, owner.n)}
	wrapped, msgRx := owner.wrapDialogueHandler(ctx, syncComp, dhandler, rx, "e2e-fixture")

	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case req, ok := <-msgRx:
				if !ok {
					return
				}
				it := ag.Run(req.ctx, "test-dialogue", req.modelText)
				for {
					if _, more := it.Next(req.ctx); !more {
						break
					}
				}
				_ = it.Close()
			}
		}
	})

	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})

	return &promptFlusher{
		t:           t,
		inner:       wrapped,
		interruptCh: interruptCh,
		// Tool execution takes longer than ask_user prompts; bump the
		// quiescence window so the multi-tool scripted sequence
		// finishes before the test asserts on captured requests.
		settle: 150 * time.Millisecond,
	}
}

// findToolResult scans messages for the tool-role message that carries
// the result of the given tool-call ID. Returns ("", false) if absent.
func findToolResult(msgs []llmapi.Message, toolCallID string) (string, bool) {
	for _, m := range msgs {
		if m.Role == llmapi.RoleTool && m.ToolCallID == toolCallID {
			return m.Content, true
		}
	}
	return "", false
}

// nopSpawner is an agent.Spawner that is never expected to run: the
// scripted stop-reason fixtures emit no sub-agent tool calls.
type nopSpawner struct{}

func (nopSpawner) Run(context.Context, agent.RunRequest) (agent.RunHandle, error) {
	return agent.RunHandle{}, nil
}

// agentRouter is an llmapi.Service that answers every agent of a chat,
// the chat's own and the sub-agents it runs, from that agent's script.
// It tells them apart by a marker in their system prompt, so that tests
// do not depend on the order in which concurrent agents call the model.
// A request whose system prompt holds no marker, or more than one, fails.
type agentRouter struct {
	// Service only serves the model catalog.
	*llmtest.Service
	agents map[string]*llmtest.Service
}

// newAgentRouter returns a router for the agents whose system prompts
// hold markers, none of which has a script yet.
func newAgentRouter(models []llmapi.ModelEntry, markers ...string) *agentRouter {
	r := &agentRouter{Service: llmtest.New(models), agents: make(map[string]*llmtest.Service)}
	for _, marker := range markers {
		r.agents[marker] = llmtest.New(models)
	}
	return r
}

func (r *agentRouter) CreateCompletion(
	ctx context.Context, model llmapi.ModelEntry, req llmapi.Request,
) (iterator.Iterator[llmapi.Event], error) {
	var system string
	if len(req.Messages) > 0 && req.Messages[0].Role == llmapi.RoleSystem {
		system = req.Messages[0].Content
	}
	var matches []string
	for marker := range r.agents {
		if strings.Contains(system, marker) {
			matches = append(matches, marker)
		}
	}
	if len(matches) != 1 {
		return nil, fmt.Errorf("agentRouter: system prompt %q matches scripts %q", system, matches)
	}
	return r.agents[matches[0]].CreateCompletion(ctx, model, req)
}

// script appends responses to the script of the agent whose system
// prompt holds marker.
func (r *agentRouter) script(marker string, responses ...llmtest.Response) {
	r.agents[marker].Enqueue(responses...)
}

// requests returns the requests of the agent whose system prompt holds
// marker.
func (r *agentRouter) requests(marker string) []llmtest.Request {
	return r.agents[marker].Requests()
}

// recordingExec is a workspaceapi.Executor that runs nothing: it records
// the command lines it is asked to run and answers each with "ran" and
// the line, so that tests can tell which commands a tool let through
// without spawning processes.
type recordingExec struct {
	mu    sync.Mutex
	lines []string
}

func (e *recordingExec) Start(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	line := strings.Join(append([]string{cmd.Path}, cmd.Args...), " ")
	e.mu.Lock()
	e.lines = append(e.lines, line)
	e.mu.Unlock()
	if cmd.Stdout != nil {
		_, _ = fmt.Fprintf(cmd.Stdout, "ran %s", line)
	}
	if cmd.Watcher != nil {
		go debug.CapturePanicReport(func() { cmd.Watcher.WatchProcess() <- nil })
	}
	return 1, nil
}

func (e *recordingExec) Signal(workspaceapi.Pid, syscall.Signal) error { return nil }

func (e *recordingExec) LookPath(context.Context, string, string) (string, error) {
	return "", errors.ErrUnsupported
}

func (e *recordingExec) Close() error { return nil }

// ran returns the command lines e was asked to run, in order.
func (e *recordingExec) ran() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.lines)
}

// stopReasonE2EHandler wires the real floating chat handler through the
// production createAgentCompletions consumer — the same path
// handleChat builds — so tests exercise the agent-loop stop-reason
// handling (pause_turn resume, refusal) exactly as the shipped "agent"
// command does. Only llmapi.Service is stubbed.
func stopReasonE2EHandler(t *testing.T, svc *llmtest.Service) tui.Handler {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	interruptCh := make(chan struct{}, 64)
	interrupter := term.FuncInterrupter(func(context.Context) error {
		select {
		case interruptCh <- struct{}{}:
		default:
		}
		return nil
	})

	comp := dialoguetui.NewComponent(dialoguetui.ComponentConfig{})
	mu := new(sync.Mutex)
	dhandler, tx, rx := dialoguetui.Handler(ctx, mu, comp, interrupter)

	registry := agent.NewRegistry()
	skillReg := skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
	store := newMemDialogueStore()
	const dialogueID = "test-dialogue"
	ag := agent.NewAgent(svc, registry, skillReg, store, agent.NoMemory(), agent.Config{
		SystemPrompt: "test",
		Model:        llmapi.ModelEntry{Provider: "test", Name: "test-model", ContextWindow: 128_000},
	})

	owner := &aiEditorHandler{n: stubNotifications{}, p: interrupter}
	syncComp := syncComponent{mu: mu, comp: comp, h: owner, tab: newTabStatusReporter(owner.wm, workspaceapi.URI{}, owner.n)}
	wrapped, msgRx := owner.wrapDialogueHandler(ctx, syncComp, dhandler, rx, "e2e-fixture")

	childEvents := make(chan agent.ChildEvent)
	go debug.CapturePanicReport(func() {
		createAgentCompletions(ctx, cancel, tx, msgRx, ag, nopSpawner{},
			childEvents, skillReg, dialogueID, syncComp, nil, store)
	})

	t.Cleanup(cancel)

	return &promptFlusher{
		t:           t,
		inner:       wrapped,
		interruptCh: interruptCh,
		settle:      100 * time.Millisecond,
	}
}

// noopAgentPrompter is an agent.Prompter that never blocks; the
// sub-agent fixture wires no tools that prompt the user.
type noopAgentPrompter struct{}

func (noopAgentPrompter) Prompt(
	context.Context, agent.PromptRequest,
) (agent.PromptResponse, error) {
	return agent.PromptResponse{}, nil
}

// strictProviderService wraps a llmtest.Service so GetModel honours the
// Provider field, matching the host llmrouter contract that rejects a
// bare model name shared by more than one provider. The default
// llmtest.Service matches on Name alone and would hide the ambiguity
// the sub-agent spawn path must avoid.
type strictProviderService struct {
	*llmtest.Service
	models []llmapi.ModelEntry
}

func (s *strictProviderService) GetModel(
	_ context.Context, m llmapi.ModelEntry,
) (llmapi.ModelEntry, error) {
	if m.Provider == "" {
		return llmapi.ModelEntry{}, llmapi.ErrModelNotFound
	}
	for _, e := range s.models {
		if e.Name == m.Name && e.Provider == m.Provider {
			return e, nil
		}
	}
	return llmapi.ModelEntry{}, llmapi.ErrModelNotFound
}

// subAgentSpawnE2EHandler wires the real floating chat handler through
// the production createAgentCompletions consumer with a real
// agent.GoroutineSpawner and the "agent" tool registered, so the agent
// tool call spawns a sub-agent exactly as the shipped "agent" command
// does. Only the llmapi.Service and the spawner's service factory are
// stubbed.
func subAgentSpawnE2EHandler(
	t *testing.T,
	svc *llmtest.Service,
	serviceFactory agent.ServiceFactory,
	model llmapi.ModelEntry,
) (tui.Handler, *agent.Agent) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	interruptCh := make(chan struct{}, 64)
	interrupter := term.FuncInterrupter(func(context.Context) error {
		select {
		case interruptCh <- struct{}{}:
		default:
		}
		return nil
	})

	comp := dialoguetui.NewComponent(dialoguetui.ComponentConfig{})
	mu := new(sync.Mutex)
	dhandler, tx, rx := dialoguetui.Handler(ctx, mu, comp, interrupter)

	skillReg := skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
	store := newMemDialogueStore()
	const dialogueID = "test-dialogue"
	const agentID = "default"

	cfg := defaultAgentsConfig("test")
	spawner := agent.NewGoroutineSpawner(
		store, serviceFactory, cfg, skillReg, agent.NoMemory(), "",
		dialogueID, agentID, dirURI(""), noopAgentPrompter{},
	)
	childEvents := make(chan agent.ChildEvent, 64)
	sessionTools := agentools.SessionTools(spawner, spawner.ListAgents(), childEvents, skillReg)
	registry := agent.NewRegistry(sessionTools...)
	spawner.SetRegistry(registry)

	ag := agent.NewAgent(svc, registry, skillReg, store, agent.NoMemory(), agent.Config{
		SystemPrompt: "test",
		Model:        model,
		SessionKey:   dialogueID,
		AgentID:      agentID,
	})

	owner := &aiEditorHandler{n: stubNotifications{}, p: interrupter}
	syncComp := syncComponent{mu: mu, comp: comp, h: owner, tab: newTabStatusReporter(owner.wm, workspaceapi.URI{}, owner.n)}
	wrapped, msgRx := owner.wrapDialogueHandler(ctx, syncComp, dhandler, rx, "e2e-fixture")

	go debug.CapturePanicReport(func() {
		createAgentCompletions(ctx, cancel, tx, msgRx, ag, spawner,
			childEvents, skillReg, dialogueID, syncComp, nil, store)
	})

	t.Cleanup(cancel)

	return &promptFlusher{
		t:           t,
		inner:       wrapped,
		interruptCh: interruptCh,
		settle:      150 * time.Millisecond,
	}, ag
}

// maxTokensE2EHandler wires the real floating chat handler with a
// production commandAdapter as its CommandHandler, bound to a concrete
// model whose documented output ceiling is known. It mirrors the
// handleChat wiring (WithCommands(adapter)) so /max_tokens flows through
// the same validation path the shipped "agent" command uses. The agent
// is returned so the test can assert the override was not applied when
// validation rejects the value.
func maxTokensE2EHandler(t *testing.T, model llmapi.ModelEntry) (tui.Handler, *agent.Agent) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())

	interruptCh := make(chan struct{}, 64)
	interrupter := term.FuncInterrupter(func(context.Context) error {
		select {
		case interruptCh <- struct{}{}:
		default:
		}
		return nil
	})

	svc := llmtest.New([]llmapi.ModelEntry{model})
	comp := dialoguetui.NewComponent(dialoguetui.ComponentConfig{})
	mu := new(sync.Mutex)

	registry := agent.NewRegistry()
	skillReg := skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
	store := newMemDialogueStore()
	ag := agent.NewAgent(svc, registry, skillReg, store, agent.NoMemory(), agent.Config{
		SystemPrompt: "test",
		Model:        model,
	})

	adapter := &commandAdapter{agent: ag, skillRegistry: skillReg}
	dhandler, _, rx := dialoguetui.Handler(ctx, mu, comp, interrupter,
		dialoguetui.WithCommands(adapter),
	)

	owner := &aiEditorHandler{n: stubNotifications{}, p: interrupter}
	syncComp := syncComponent{mu: mu, comp: comp, h: owner, tab: newTabStatusReporter(owner.wm, workspaceapi.URI{}, owner.n)}
	wrapped, _ := owner.wrapDialogueHandler(ctx, syncComp, dhandler, rx, "e2e-fixture")

	t.Cleanup(cancel)

	return &promptFlusher{
		t:           t,
		inner:       wrapped,
		interruptCh: interruptCh,
		settle:      100 * time.Millisecond,
	}, ag
}

func (e *lookupExec) LookPath(_ context.Context, name, _ string) (string, error) {
	e.mu.Lock()
	e.looked = append(e.looked, name)
	e.mu.Unlock()
	return e.bin, e.err
}
