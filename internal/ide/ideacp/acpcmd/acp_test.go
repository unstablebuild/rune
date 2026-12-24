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

package acpcmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/acpapi"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/term/programstatus"
)

// fakeManager forgets a session once it is closed, as ideacp.Manager
// does.
type fakeManager struct {
	agents []acpapi.AgentInfo

	mu       sync.Mutex
	sessions map[string]*fakeSession
	created  []acpapi.NewSessionRequest
	list     func(context.Context, string) (iterator.Iterator[acp.SessionInfo], error)
	load     func(context.Context, string, string, acp.SessionId) (acpapi.Session, error)
}

func newFakeManager(agents []string, sessions ...string) *fakeManager {
	m := &fakeManager{sessions: make(map[string]*fakeSession)}
	for _, a := range agents {
		m.agents = append(m.agents, acpapi.AgentInfo{Name: a})
	}
	for _, name := range sessions {
		s := newFakeSession()
		s.info.Name = name
		s.follow = true
		m.sessions[name] = s
	}
	return m
}

func (m *fakeManager) Agents(context.Context) iterator.Iterator[acpapi.AgentInfo] {
	return iterator.FromSlice(m.agents)
}

func (m *fakeManager) ListSessions(ctx context.Context, agent string) (iterator.Iterator[acp.SessionInfo], error) {
	if m.list == nil {
		return iterator.Empty[acp.SessionInfo](), nil
	}
	return m.list(ctx, agent)
}

func (m *fakeManager) LoadSession(ctx context.Context, agent, name string, id acp.SessionId) (acpapi.Session, error) {
	if m.load == nil {
		return nil, acpapi.ErrNotFound
	}
	return m.load(ctx, agent, name, id)
}

func (m *fakeManager) NewSession(_ context.Context, req acpapi.NewSessionRequest) (acpapi.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.created = append(m.created, req)
	s := newFakeSession()
	s.info = acpapi.SessionInfo{Name: req.Name, Agent: req.Agent}
	s.follow = true
	m.sessions[req.Name] = s
	return s, nil
}

func (m *fakeManager) Sessions(context.Context) iterator.Iterator[acpapi.SessionInfo] {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []acpapi.SessionInfo
	for _, s := range m.sessions {
		if !s.snapshot().closed {
			out = append(out, s.info)
		}
	}
	slices.SortFunc(out, func(a, b acpapi.SessionInfo) int { return strings.Compare(a.Name, b.Name) })
	return iterator.FromSlice(out)
}

func (m *fakeManager) OpenSession(_ context.Context, name string) (acpapi.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[name]; ok && !s.snapshot().closed {
		return s, nil
	}
	return nil, fmt.Errorf("acp session %q: %w", name, acpapi.ErrNotFound)
}

// live adds a session of claude called name, whose events the test logs.
func (m *fakeManager) live(t *testing.T, name string) *fakeSession {
	s := newFakeSession()
	s.info = acpapi.SessionInfo{Name: name, Agent: "claude"}
	s.log = acpapi.NewLog()
	t.Cleanup(func() { s.log.Close(nil) })
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[name] = s
	return s
}

func (m *fakeManager) createdSessions() []acpapi.NewSessionRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.created)
}

type window uint64

func (w window) WindowID() uint64 { return uint64(w) }

// fakeWM keeps a tab per URI like the browser does, and records which tab
// each window shows, and status the reports of sessions no tab shows.
type fakeWM struct {
	browserapi.WindowManager
	t      *testing.T
	status *fakeStatus

	mu    sync.Mutex
	tabs  map[workspaceapi.URI]*tab
	shown map[browserapi.Window]*tab
}

type tab struct {
	browserapi.Handler
	uri   workspaceapi.URI
	label string
}

func (w *fakeWM) Tab(uri workspaceapi.URI, _ rune, name string, h browserapi.Handler) (browserapi.Handler, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if tb, ok := w.tabs[uri]; ok {
		return tb, nil
	}
	tb := &tab{Handler: h, uri: uri, label: name}
	w.tabs[uri] = tb
	w.t.Cleanup(func() { _ = h.Close() })
	return tb, nil
}

func (w *fakeWM) SetWindowContent(win browserapi.Window, h browserapi.Handler) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.shown[win] = h.(*tab)
	return nil
}

func (w *fakeWM) Focus() (browserapi.Window, error) { return window(9), nil }

// closeTab closes the tab of uri like the user would.
func (w *fakeWM) closeTab(uri workspaceapi.URI) error {
	w.mu.Lock()
	tb := w.tabs[uri]
	delete(w.tabs, uri)
	w.mu.Unlock()
	return tb.Close()
}

func (w *fakeWM) shownIn(win browserapi.Window) *tab {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.shown[win]
}

// fakeStatus keeps the reports made at each uri.
type fakeStatus struct {
	mu      sync.Mutex
	reports map[string][]programstatus.Report
}

func (s *fakeStatus) SetTabStatus(uri workspaceapi.URI, r programstatus.Report) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reports == nil {
		s.reports = make(map[string][]programstatus.Report)
	}
	s.reports[uri.String()] = append(s.reports[uri.String()], r)
	return nil
}

func (s *fakeStatus) at(uri string) []programstatus.Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reports[uri])
}

// waitReports waits for the reports made at uri to be want.
func (s *fakeStatus) waitReports(t *testing.T, uri string, want ...programstatus.Report) {
	t.Helper()
	require.Eventually(t, func() bool { return slices.Equal(s.at(uri), want) },
		10*time.Second, 10*time.Millisecond, "reports at %s: %+v", uri, s.at(uri))
}

func newTestHandler(t *testing.T, m Manager) (*Handler, *fakeWM) {
	t.Helper()
	wm := &fakeWM{
		t:      t,
		status: &fakeStatus{},
		tabs:   make(map[workspaceapi.URI]*tab),
		shown:  make(map[browserapi.Window]*tab),
	}
	return New(m, Config{
		WindowManager: wm,
		Interrupter:   term.NopInterrupter(),
		Root:          mustURI(t, "file:///work"),
		Chat:          dialoguetui.DefaultComponentConfig(),
		Status:        wm.status,
	}), wm
}

func mustURI(t *testing.T, s string) workspaceapi.URI {
	t.Helper()
	u, err := workspaceapi.ParseURI(s)
	require.NoError(t, err)
	return u
}

func TestHandlerNew(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		agents  []string
		args    []string
		wantErr string
		wantURI string
	}{
		{
			name:    "named",
			agents:  []string{"claude"},
			args:    []string{"new", "claude", "review"},
			wantURI: "acp://claude/review",
		},
		{
			name:    "unknown agent",
			agents:  []string{"claude", "codex"},
			args:    []string{"new", "gemini"},
			wantErr: `unknown agent "gemini", choose one of: claude, codex`,
		},
		{
			name:    "no agents",
			args:    []string{"new", "claude"},
			wantErr: `unknown agent "claude": configure agents under acp.agents`,
		},
		{
			name:    "usage",
			agents:  []string{"claude"},
			args:    []string{"new"},
			wantErr: "usage: acp new <agent> [<name>]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newFakeManager(tt.agents, "taken")
			h, wm := newTestHandler(t, m)
			err := h.HandleCommand(context.Background(), textapi.Command{
				Name: Name, Args: tt.args, Window: window(1),
			})
			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			shown := wm.shownIn(window(1))
			require.NotNil(t, shown)
			assert.Equal(t, tt.wantURI, shown.uri.String())
			assert.Equal(t, "review", shown.label)
			require.Eventually(t, func() bool { return len(m.createdSessions()) == 1 },
				10*time.Second, 10*time.Millisecond)
			assert.Equal(t, []acpapi.NewSessionRequest{{Agent: "claude", Name: "review"}},
				m.createdSessions())
			require.ErrorIs(t, h.HandleCommand(t.Context(), textapi.Command{Args: tt.args, Window: window(2)}), acpapi.ErrExists)
			assert.Nil(t, wm.shownIn(window(2)), "new does not focus a running session")
		})
	}
}

func TestHandlerNewPetname(t *testing.T) {
	t.Parallel()
	m := newFakeManager([]string{"claude"})
	h, wm := newTestHandler(t, m)
	require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
		Name: Name, Args: []string{"new", "claude"},
	}))
	shown := wm.shownIn(window(9))
	require.NotNil(t, shown)
	require.NotEmpty(t, shown.label)
	assert.Equal(t, "acp://claude/"+shown.label, shown.uri.String())
	require.Eventually(t, func() bool { return len(m.createdSessions()) == 1 },
		10*time.Second, 10*time.Millisecond)
	assert.Equal(t, []acpapi.NewSessionRequest{{Agent: "claude", Name: shown.label}},
		m.createdSessions())
}

func TestHandlerOpen(t *testing.T) {
	t.Parallel()

	t.Run("unknown session", func(t *testing.T) {
		t.Parallel()
		h, _ := newTestHandler(t, newFakeManager([]string{"claude"}))
		err := h.HandleCommand(context.Background(), textapi.Command{
			Name: Name, Args: []string{"open", "nope"},
		})
		assert.ErrorIs(t, err, acpapi.ErrNotFound)
	})

	t.Run("reuses an open tab", func(t *testing.T) {
		t.Parallel()
		h, wm := newTestHandler(t, newFakeManager([]string{"claude"}, "brave-fox"))
		open := textapi.Command{Name: Name, Args: []string{"open", "brave-fox"}, Window: window(1)}
		require.NoError(t, h.HandleCommand(context.Background(), open))
		first := wm.shownIn(window(1))
		require.NotNil(t, first)
		assert.Equal(t, "acp://claude/brave-fox", first.uri.String())

		open.Window = window(2)
		require.NoError(t, h.HandleCommand(context.Background(), open))
		assert.Same(t, first, wm.shownIn(window(2)))
	})

	t.Run("reopens a closed tab", func(t *testing.T) {
		t.Parallel()
		m := newFakeManager([]string{"claude"})
		require.NoError(t, m.live(t, "brave-fox").log.Prompt(nil))
		h, wm := newTestHandler(t, m)
		open := textapi.Command{Name: Name, Args: []string{"open", "brave-fox"}, Window: window(1)}
		require.NoError(t, h.HandleCommand(context.Background(), open))
		first := wm.shownIn(window(1))
		require.NoError(t, wm.closeTab(first.uri))

		require.NoError(t, h.HandleCommand(context.Background(), open))
		second := wm.shownIn(window(1))
		assert.NotSame(t, first, second)
		assert.NotSame(t, first.Handler, second.Handler)
	})

	t.Run("mirrors a running conversation", func(t *testing.T) {
		t.Parallel()
		m := newFakeManager([]string{"claude"}, "brave-fox")
		h, wm := newTestHandler(t, m)
		open := func(win window, args ...string) *tab {
			t.Helper()
			require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
				Name: Name, Args: args, Window: win,
			}))
			shown := wm.shownIn(win)
			require.NotNil(t, shown)
			return shown
		}
		first := open(1, "open", "brave-fox")
		second := open(2, "mirror", "brave-fox")
		assert.Equal(t, "acp://claude/brave-fox/2", second.uri.String())
		assert.Equal(t, "brave-fox (2)", second.label)
		assert.NotSame(t, first.Handler, second.Handler, "each tab has its own chat")
		assert.Same(t, first, open(3, "open", "brave-fox"), "open reuses the first tab")
		assert.Equal(t, "acp://claude/brave-fox/3", open(4, "mirror", "brave-fox").uri.String())

		require.NoError(t, wm.closeTab(first.uri))
		assert.Same(t, second, open(5, "open", "brave-fox"), "the first tab left")
		again := open(6, "mirror", "brave-fox")
		assert.Equal(t, "acp://claude/brave-fox", again.uri.String(), "the lowest free number")
		assert.Equal(t, "brave-fox", again.label)
		assert.False(t, m.sessions["brave-fox"].snapshot().closed, "the session's other tabs stay")
	})
}

func TestHandlerOpenSaved(t *testing.T) {
	m := newFakeManager([]string{"claude", "codex"})
	h, wm := newTestHandler(t, m)
	ctx := t.Context()
	selectID := func(agent string, win window) *tab {
		t.Helper()
		require.NoError(t, h.HandleCommand(ctx, textapi.Command{
			Args: []string{"open", agent, "sess_42"}, Window: win,
		}))
		tab := wm.shownIn(win)
		require.NotNil(t, tab)
		return tab
	}
	await := func(tab *tab) (acpapi.Session, error) {
		t.Helper()
		wait, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		h.mu.Lock()
		c := h.tabs[view{session: tab.label, n: 1}].chat
		h.mu.Unlock()
		return c.waitSession(wait)
	}
	// An existing Rune session with the same ID belongs to another agent.
	s := m.live(t, "other")
	s.info.Agent, s.info.ID = "codex", "sess_42"
	sameName := m.live(t, "sess_42")
	sameName.info.ID = "different-id"
	calls := make(chan acpapi.SessionInfo, 4)
	resume := make(chan error, 4)
	m.load = func(ctx context.Context, agent, name string, id acp.SessionId) (acpapi.Session, error) {
		info := acpapi.SessionInfo{Agent: agent, Name: name, ID: id}
		calls <- info
		select {
		case err := <-resume:
			if err != nil {
				return nil, err
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		s := newFakeSession()
		s.info, s.follow = info, true
		m.sessions[name] = s
		return s, nil
	}

	err := h.HandleCommand(ctx, textapi.Command{Args: []string{"open", "gemini", "sess_42"}, Window: window(4)})
	require.EqualError(t, err, `unknown agent "gemini", choose one of: claude, codex`)
	require.Nil(t, wm.shownIn(window(4)), "an unknown agent opens no tab")

	first := selectID("claude", 1)
	require.NotEqual(t, sameName.info.Name, first.label, "agent-qualified open matches the server ID, not a local name")
	require.Same(t, first, selectID("claude", 2), "still loading")
	resume <- acpapi.ErrNotFound
	_, err = await(first)
	require.ErrorIs(t, err, acpapi.ErrNotFound)
	require.Equal(t, acpapi.SessionInfo{Agent: "claude", Name: first.label, ID: "sess_42"}, <-calls)

	retry := selectID("claude", 1)
	require.NotSame(t, first, retry, "a stale-ID error must not capture the next selection")
	resume <- nil
	loaded, err := await(retry)
	require.NoError(t, err)
	require.Equal(t, loaded.Info(), <-calls)
	require.Same(t, retry, selectID("claude", 2), "registered and live")
	require.NoError(t, h.HandleCommand(ctx, textapi.Command{Args: []string{"open", retry.label}, Window: window(3)}))
	require.Same(t, retry, wm.shownIn(window(3)))
	require.Equal(t, "other", selectID("codex", 2).label, "running but without a tab")
	assert.Empty(t, calls)
	assert.Empty(t, m.createdSessions())
}

func TestHandlerViews(t *testing.T) {
	t.Parallel()
	say := func(log *acpapi.Log, text string) {
		log.Update(acp.SessionUpdate{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{
			Content: acp.TextBlock(text),
		}})
	}
	m := newFakeManager([]string{"claude"})
	s := m.live(t, "brave-fox")
	say(s.log, "the walrus says hi")
	h, wm := newTestHandler(t, m)
	const height = 12
	views := []struct {
		args  []string
		width int
		tab   *tab
	}{
		{args: []string{"open", "brave-fox"}, width: 40},
		{args: []string{"mirror", "brave-fox"}, width: 70},
	}
	for i := range views {
		v := &views[i]
		require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
			Name: Name, Args: v.args, Window: window(i + 1),
		}))
		v.tab = wm.shownIn(window(i + 1))
		v.tab.Resize(v.width, height)
	}
	require.NotSame(t, views[0].tab.Handler, views[1].tab.Handler)
	screen := func(i int) string {
		w := term.NewStringWriter(views[i].width, height)
		views[i].tab.Draw(w)
		_ = w.Flush()
		return w.String()
	}
	shows := func(text string) {
		t.Helper()
		for i := range views {
			require.Eventually(t, func() bool { return strings.Contains(screen(i), text) },
				10*time.Second, 10*time.Millisecond, "the tab %d wide shows %q:\n%s",
				views[i].width, text, screen(i))
		}
	}
	shows("the walrus says hi")
	say(s.log, " and bye")
	shows("the walrus says hi and bye")
}

func TestHandlerPreview(t *testing.T) {
	t.Parallel()
	const status = "acp://claude/brave-fox/session"
	say := func(log *acpapi.Log, text string) {
		log.Update(acp.SessionUpdate{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{
			Content: acp.TextBlock(text),
		}})
	}
	shows := func(t *testing.T, c tui.Component, width, height int, text string) {
		t.Helper()
		screen := func() string {
			w := term.NewStringWriter(width, height)
			c.Draw(w)
			_ = w.Flush()
			return w.String()
		}
		require.Eventually(t, func() bool { return strings.Contains(screen(), text) },
			10*time.Second, 10*time.Millisecond, "the preview shows %q:\n%s", text, screen())
	}
	open := func(t *testing.T, h *Handler) {
		t.Helper()
		require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
			Name: Name, Args: []string{"open", "brave-fox"}, Window: window(1),
		}))
	}

	t.Run("a chat of its own on a tab's session", func(t *testing.T) {
		t.Parallel()
		m := newFakeManager([]string{"claude"})
		s := m.live(t, "brave-fox")
		say(s.log, "the walrus says hi")
		h, wm := newTestHandler(t, m)
		open(t, h)
		shown := wm.shownIn(window(1))
		preview, ok := h.Preview(shown.uri)
		require.True(t, ok)
		c, closePreview := preview(70, 12)
		shows(t, c, 70, 12, "the walrus says hi")
		say(s.log, " and bye")
		shows(t, c, 70, 12, "the walrus says hi and bye")
		h.mu.Lock()
		assert.Len(t, h.tabs, 1, "it is none of the session's chats")
		h.mu.Unlock()

		require.NoError(t, wm.closeTab(shown.uri))
		require.Eventually(t, func() bool { return s.snapshot().closed },
			10*time.Second, 10*time.Millisecond, "it keeps no idle session from ending with its last tab")
		closePreview()
	})

	t.Run("closing it leaves the session be", func(t *testing.T) {
		t.Parallel()
		m := newFakeManager([]string{"claude"})
		s := m.live(t, "brave-fox")
		h, wm := newTestHandler(t, m)
		open(t, h)
		preview, ok := h.Preview(wm.shownIn(window(1)).uri)
		require.True(t, ok)
		_, closePreview := preview(40, 12)
		closePreview()
		_, followed := h.awayAt(mustURI(t, status))
		assert.False(t, followed)
		assert.False(t, s.snapshot().closed)
		assert.NotNil(t, wm.shownIn(window(1)), "the tab stays")
	})

	t.Run("a session whose last tab closed mid-turn", func(t *testing.T) {
		t.Parallel()
		m := newFakeManager([]string{"claude"})
		s := m.live(t, "brave-fox")
		say(s.log, "the walrus works")
		require.NoError(t, s.log.Prompt(nil))
		h, wm := newTestHandler(t, m)
		open(t, h)
		require.NoError(t, wm.closeTab(wm.shownIn(window(1)).uri))
		wm.status.waitReports(t, status, programstatus.Report{
			State: programstatus.Working, Progress: -1, App: "brave-fox",
		})
		preview, ok := h.Preview(mustURI(t, status))
		require.True(t, ok)
		c, closePreview := preview(50, 12)
		shows(t, c, 50, 12, "the walrus works")
		closePreview()
		_, followed := h.awayAt(mustURI(t, status))
		assert.True(t, followed, "it is still followed")
	})

	t.Run("no session", func(t *testing.T) {
		t.Parallel()
		h, _ := newTestHandler(t, newFakeManager([]string{"claude"}))
		_, ok := h.Preview(mustURI(t, "acp://claude/brave-fox"))
		assert.False(t, ok)
	})
}

func TestHandlerCloseTab(t *testing.T) {
	t.Parallel()
	const status = "acp://claude/brave-fox/session"
	report := func(state programstatus.State, msg string) programstatus.Report {
		return programstatus.Report{State: state, Progress: -1, App: "brave-fox", Msg: msg}
	}
	working := report(programstatus.Working, "")
	blocked := report(programstatus.Blocked, "Run ls")
	blocked.Kind, blocked.Title = programstatus.KindPermission, "Run ls"
	ask := func(t *testing.T, log *acpapi.Log) {
		title := "Run ls"
		go debug.CapturePanicReport(func() {
			_, _ = log.Ask(context.Background(), acp.RequestPermissionRequest{
				ToolCall: acp.ToolCallUpdate{ToolCallId: "t1", Title: &title},
				Options:  []acp.PermissionOption{allowOnce},
			})
		})
		require.Eventually(t, func() bool { return len(log.State().Pending) == 1 },
			10*time.Second, 10*time.Millisecond)
	}
	answer := func(log *acpapi.Log) {
		_ = log.Respond(log.State().Pending[0].ID, acp.NewRequestPermissionOutcomeSelected("allow"))
	}
	endTurn := func(log *acpapi.Log) { log.Done(acpapi.TurnEnd{StopReason: acp.StopReasonEndTurn}) }

	tests := []struct {
		name string
		// before is what the session did before its tab closed, and after
		// what it does once the session reported want[0].
		before func(*testing.T, *acpapi.Log)
		after  func(*acpapi.Log)
		want   []programstatus.Report
		ends   bool
	}{
		{
			name:   "idle session ends",
			before: func(*testing.T, *acpapi.Log) {},
			ends:   true,
		},
		{
			name: "idle after a turn ends",
			before: func(_ *testing.T, log *acpapi.Log) {
				_ = log.Prompt(nil)
				endTurn(log)
			},
			ends: true,
		},
		{
			name:   "running turn reports until it ends",
			before: func(_ *testing.T, log *acpapi.Log) { _ = log.Prompt(nil) },
			after:  endTurn,
			want:   []programstatus.Report{working, report(programstatus.Done, "Turn completed.")},
		},
		{
			name:   "failed turn",
			before: func(_ *testing.T, log *acpapi.Log) { _ = log.Prompt(nil) },
			after: func(log *acpapi.Log) {
				log.Done(acpapi.TurnEnd{StopReason: acpapi.StopReasonError, Error: "agent claude\nexited"})
			},
			want: []programstatus.Report{working, report(programstatus.Error, "agent claude exited")},
		},
		{
			name: "pending permission",
			before: func(t *testing.T, log *acpapi.Log) {
				_ = log.Prompt(nil)
				ask(t, log)
			},
			after: func(log *acpapi.Log) {
				answer(log)
				endTurn(log)
			},
			want: []programstatus.Report{blocked, working, report(programstatus.Done, "Turn completed.")},
		},
		{
			name:   "permission outside a turn",
			before: ask,
			after:  answer,
			want:   []programstatus.Report{blocked, report(programstatus.Done, "")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newFakeManager([]string{"claude"})
			s := m.live(t, "brave-fox")
			tt.before(t, s.log)
			h, wm := newTestHandler(t, m)
			require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
				Name: Name, Args: []string{"open", "brave-fox"}, Window: window(1),
			}))
			require.NoError(t, wm.closeTab(wm.shownIn(window(1)).uri))
			if tt.ends {
				require.Eventually(t, func() bool { return s.snapshot().closed },
					10*time.Second, 10*time.Millisecond, "the session ends with its last tab")
				assert.Empty(t, wm.status.at(status))
				return
			}
			wm.status.waitReports(t, status, tt.want[0])
			tt.after(s.log)
			wm.status.waitReports(t, status, tt.want...)
			assert.False(t, s.snapshot().closed, "the session runs on")
		})
	}

	t.Run("the last of two tabs ends it", func(t *testing.T) {
		t.Parallel()
		m := newFakeManager([]string{"claude"})
		s := m.live(t, "brave-fox")
		h, wm := newTestHandler(t, m)
		for i, args := range [][]string{{"open", "brave-fox"}, {"mirror", "brave-fox"}} {
			require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
				Name: Name, Args: args, Window: window(i + 1),
			}))
		}
		require.NoError(t, wm.closeTab(wm.shownIn(window(1)).uri))
		_, followed := h.awayAt(mustURI(t, status))
		assert.False(t, followed, "the session still has a tab")
		assert.False(t, s.snapshot().closed)
		require.NoError(t, wm.closeTab(wm.shownIn(window(2)).uri))
		require.Eventually(t, func() bool { return s.snapshot().closed },
			10*time.Second, 10*time.Millisecond, "the session ends with its last tab")
	})
}

func TestHandlerAway(t *testing.T) {
	t.Parallel()
	const status = "acp://claude/brave-fox/session"
	working := programstatus.Report{State: programstatus.Working, Progress: -1, App: "brave-fox"}
	cleared := programstatus.Report{State: programstatus.Clear, Progress: -1}
	// away runs a turn in brave-fox and closes its tab.
	away := func(t *testing.T) (*Handler, *fakeWM, *fakeSession) {
		t.Helper()
		m := newFakeManager([]string{"claude"})
		s := m.live(t, "brave-fox")
		require.NoError(t, s.log.Prompt(nil))
		h, wm := newTestHandler(t, m)
		require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
			Name: Name, Args: []string{"open", "brave-fox"}, Window: window(1),
		}))
		require.NoError(t, wm.closeTab(wm.shownIn(window(1)).uri))
		wm.status.waitReports(t, status, working)
		return h, wm, s
	}
	run := func(t *testing.T, h *Handler, args ...string) {
		t.Helper()
		require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
			Name: Name, Args: args, Window: window(1),
		}))
	}

	t.Run("reopening withdraws the status", func(t *testing.T) {
		t.Parallel()
		h, wm, s := away(t)
		run(t, h, "open", "brave-fox")
		assert.Equal(t, "acp://claude/brave-fox", wm.shownIn(window(1)).uri.String())
		wm.status.waitReports(t, status, working, cleared)

		require.NoError(t, wm.closeTab(wm.shownIn(window(1)).uri))
		wm.status.waitReports(t, status, working, cleared, working)
		assert.False(t, s.snapshot().closed)
	})

	t.Run("acp close ends it", func(t *testing.T) {
		t.Parallel()
		h, wm, s := away(t)
		run(t, h, "close", "brave-fox")
		wm.status.waitReports(t, status, working, cleared)
		require.Eventually(t, func() bool { return s.snapshot().closed },
			10*time.Second, 10*time.Millisecond)
	})

	t.Run("ending on its own withdraws the status", func(t *testing.T) {
		t.Parallel()
		h, wm, s := away(t)
		s.log.Close(errors.New("agent claude exited"))
		wm.status.waitReports(t, status, working, cleared)
		ok, err := h.ShowStatus(mustURI(t, status))
		assert.False(t, ok, "nothing reports there any more")
		assert.NoError(t, err)
	})

	t.Run("ShowStatus opens it", func(t *testing.T) {
		t.Parallel()
		h, wm, _ := away(t)
		ok, err := h.ShowStatus(mustURI(t, "acp://claude/brave-fox"))
		assert.False(t, ok, "only its status uri")
		assert.NoError(t, err)

		ok, err = h.ShowStatus(mustURI(t, status))
		require.True(t, ok)
		require.NoError(t, err)
		shown := wm.shownIn(window(9))
		require.NotNil(t, shown, "in the focused window")
		assert.Equal(t, "acp://claude/brave-fox", shown.uri.String())
		wm.status.waitReports(t, status, working, cleared)
	})

	t.Run("CloseStatus ends it", func(t *testing.T) {
		t.Parallel()
		h, wm, s := away(t)
		ok, err := h.CloseStatus(mustURI(t, status))
		require.True(t, ok)
		require.NoError(t, err)
		wm.status.waitReports(t, status, working, cleared)
		require.Eventually(t, func() bool { return s.snapshot().closed },
			10*time.Second, 10*time.Millisecond)
	})
}

func TestHandlerRestyle(t *testing.T) {
	t.Parallel()
	const width, height = 60, 10
	h, wm := newTestHandler(t, newFakeManager([]string{"claude"}))
	newChat := func(name string, win window) *tab {
		t.Helper()
		require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
			Name: Name, Args: []string{"new", "claude", name}, Window: win,
		}))
		shown := wm.shownIn(win)
		require.NotNil(t, shown)
		shown.Resize(width, height)
		return shown
	}
	screenIn := func(tb *tab, ctx context.Context) string {
		w := term.NewStringWriter(width, height)
		w.SetContext = ctx
		tb.Draw(w)
		_ = w.Flush()
		return w.String()
	}
	screen := func(tb *tab) string { return screenIn(tb, nil) }
	focused := term.ContextWithWindowFocus(context.Background(), true)
	inputBg := func(tb *tab, bg term.Color) bool {
		w := term.NewStringWriter(width, height)
		tb.Draw(w)
		for _, c := range w.Cells() {
			if c.Ch == '┌' {
				return c.Bg == bg
			}
		}
		return false
	}
	style := func(marker, bg string) config.Config {
		return config.MapConfig(map[string]any{
			"status_bar":               map[string]any{"layout": "{{ .Conversation }} " + marker},
			"input_background_color":   bg,
			"user_msg_attr":            map[string]any{"bg": bg},
			"user_msg_background_attr": map[string]any{"bg": bg},
			"focus": map[string]any{
				"status_bar": map[string]any{"layout": "{{ .Conversation }} focus " + marker},
			},
		})
	}
	// sentBg returns the background of the message "asked", which it
	// sends in tb's chat the first time.
	sent := make(map[*chat]bool)
	sentBg := func(tb *tab) term.Color {
		t.Helper()
		h.mu.Lock()
		var c *chat
		for _, open := range h.tabs {
			if open.uri == tb.uri {
				c = open.chat
			}
		}
		h.mu.Unlock()
		require.NotNil(t, c, "the chat of %s", tb.uri)
		if !sent[c] {
			sent[c] = true
			c.mu.Lock()
			c.comp.AddSendMessage("asked")
			c.mu.Unlock()
		}
		w := term.NewStringWriter(width, height)
		tb.Draw(w)
		cells := w.Cells()
		for i := range len(cells) - 4 {
			if string([]rune{cells[i].Ch, cells[i+1].Ch, cells[i+2].Ch, cells[i+3].Ch, cells[i+4].Ch}) == "asked" {
				return cells[i].Bg
			}
		}
		require.Fail(t, "the sent message is not drawn")
		return term.ColorDefault
	}
	open := newChat("open", window(1))
	require.Equal(t, term.ColorDefault, sentBg(open), "opened")
	closed := newChat("closed", window(2))
	require.NoError(t, wm.closeTab(closed.uri))

	h.Restyle(style("@@", "red"), config.NopConfig())
	h.Restyle(style("##", "blue"), config.NopConfig())
	require.Eventually(t, func() bool { return strings.Contains(screen(open), "open ##") },
		10*time.Second, 10*time.Millisecond, "the open chat takes the last style:\n%s", screen(open))
	assert.True(t, inputBg(open, term.ColorBlue), "the open chat's compose box")
	assert.Equal(t, term.ColorBlue, sentBg(open), "the open chat's sent message")
	assert.Contains(t, screenIn(open, focused), "open focus ##", "the open chat in focus")
	next := newChat("next", window(3))
	assert.Contains(t, screen(next), "next ##", "a chat opened next")
	assert.True(t, inputBg(next, term.ColorBlue), "a chat opened next: compose box")
	assert.Equal(t, term.ColorBlue, sentBg(next), "a chat opened next: sent message")
	assert.Contains(t, screenIn(next, focused), "next focus ##", "a chat opened next in focus")
}

func TestHandlerClose(t *testing.T) {
	t.Parallel()
	m := newFakeManager([]string{"claude"}, "brave-fox")
	h, _ := newTestHandler(t, m)
	require.NoError(t, h.HandleCommand(context.Background(), textapi.Command{
		Name: Name, Args: []string{"close", "brave-fox"},
	}))
	require.Eventually(t, func() bool { return m.sessions["brave-fox"].snapshot().closed },
		10*time.Second, 10*time.Millisecond)

	err := h.HandleCommand(context.Background(), textapi.Command{
		Name: Name, Args: []string{"close", "nope"},
	})
	assert.ErrorIs(t, err, acpapi.ErrNotFound)
}

func TestHandlerUsage(t *testing.T) {
	t.Parallel()
	h, _ := newTestHandler(t, newFakeManager(nil))
	tests := []struct {
		args []string
		want string
	}{
		{want: "usage: acp <subcommand> [<args>]"},
		{args: []string{"open"}, want: "usage: acp open <local-name> | <agent> <id>"},
		{args: []string{"mirror"}, want: "usage: acp mirror <local-name>"},
		{args: []string{"mirror", "claude", "id"}, want: "usage: acp mirror <local-name>"},
		{args: []string{"new", "claude", ""}, want: "usage: acp new <agent> [<name>]"},
		{args: []string{"new", "claude", "review", "other"}, want: "usage: acp new <agent> [<name>]"},
		{args: []string{"close", "a", "b"}, want: "usage: acp close <session>"},
		{args: []string{"restart"}, want: `acp: unknown subcommand "restart"`},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			t.Parallel()
			err := h.HandleCommand(context.Background(), textapi.Command{Name: Name, Args: tt.args})
			assert.EqualError(t, err, tt.want)
		})
	}
}

func TestHandlerComplete(t *testing.T) {
	t.Parallel()
	h, _ := newTestHandler(t, newFakeManager([]string{"claude", "codex"}, "brave-fox", "calm-owl"))
	tests := []struct {
		args []string
		want []string
	}{
		{want: []string{"close", "mirror", "new", "open"}},
		{args: []string{"o"}, want: []string{"open"}},
		{args: []string{"new", ""}, want: []string{"claude", "codex"}},
		{args: []string{"new", "cl"}, want: []string{"claude"}},
		{args: []string{"open", ""}, want: []string{"brave-fox", "calm-owl", "claude", "codex"}},
		{args: []string{"open", "-"}},
		{args: []string{"mirror", ""}, want: []string{"brave-fox", "calm-owl"}},
		{args: []string{"close", "b"}, want: []string{"brave-fox"}},
		{args: []string{"close", "brave-fox", ""}},
		{args: []string{"new", "claude", ""}},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			t.Parallel()
			it, expanded, err := h.Complete(context.Background(), textapi.Command{Name: Name, Args: tt.args})
			require.NoError(t, err)
			assert.Empty(t, expanded)
			got, err := collect(context.Background(), it)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestHandlerCompleteSaved(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		want  []string
		lists int
	}{
		{[]string{"new", "claude", ""}, nil, 0},
		{[]string{"new", "claude", "te"}, nil, 0},
		{[]string{"open", "claude", ""}, []string{"sess_42", "'team $$HOME'"}, 1},
		{[]string{"open", "claude", "te"}, []string{"'team $$HOME'"}, 1},
		{[]string{"mirror", "claude", "te"}, nil, 0},
		{[]string{"open", "claude", "gone"}, nil, 1},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			m := newFakeManager([]string{"claude", "codex"}, "local-chat")
			h, _ := newTestHandler(t, m)
			calls := 0
			m.list = func(_ context.Context, agent string) (iterator.Iterator[acp.SessionInfo], error) {
				calls++
				require.Equal(t, "claude", agent)
				return iterator.FromSlice([]acp.SessionInfo{
					{SessionId: "sess_42", Cwd: "/work/b"}, {SessionId: "team $HOME", Cwd: "/work/c"},
				}), nil
			}
			it, _, err := h.Complete(t.Context(), textapi.Command{Args: tc.args})
			require.NoError(t, err)
			require.Zero(t, calls, "Complete must not wait for agent initialization")
			got, err := collect(t.Context(), it)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.lists, calls)
			assert.Empty(t, m.createdSessions())
		})
	}
}
