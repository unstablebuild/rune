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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/debugapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
	"unstable.build/rune/internal/text"
)

const sessionTestID = "rolling-fox"

var sessionTestModels = []llmapi.ModelEntry{{Provider: "test", Name: "test-model", ContextWindow: 128_000}}

// openChat opens a view of the chat id and sizes it width by height.
// The view closes with the test unless the test closes it.
func openChat(t *testing.T, h *aiEditorHandler, id string, width, height int) *chat {
	t.Helper()
	c, err := h.newChat(textapi.Command{Name: commandChat, Args: []string{id}}, workspaceapi.URI{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, c.content.Close()) })
	c.content.Resize(width, height)
	return c
}

// typeInto has c handle the keys of seq, spelled as term.ParseKeys reads
// them but for spaces, which stand for themselves.
func typeInto(t *testing.T, c *chat, seq string) {
	t.Helper()
	keys, err := term.ParseKeys(strings.ReplaceAll(seq, " ", "<space>"))
	require.NoError(t, err)
	for _, k := range keys {
		c.content.Handle(term.Event{Type: term.EventKey, Mod: k.Mod, Key: k.Key, Ch: k.Ch})
	}
}

// drawChat draws c, sized width by height, and returns the screen.
func drawChat(c *chat, width, height int) string {
	w := term.NewStringWriter(width, height)
	c.content.Draw(w)
	_ = w.Flush()
	return w.String()
}

// awaitScreen waits for c, sized width by height, to show every one of
// want, and returns the screen.
func awaitScreen(t *testing.T, c *chat, width, height int, want ...string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		screen := drawChat(c, width, height)
		if !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(screen, w) }) {
			return screen
		}
		if time.Now().After(deadline) {
			require.Failf(t, "the chat never showed it", "want %q in:\n%s", want, screen)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// awaitClosed waits for the session s to end.
func awaitClosed(t *testing.T, s *chatSession) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		require.Fail(t, "the chat session never ended")
	}
}

func TestChatSessionShowsSubmitInEveryView(t *testing.T) {
	const msg = "a message long enough to wrap"
	svc := llmtest.New(sessionTestModels, llmtest.Response{Chunks: []string{"Hi there."}})
	h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
	narrow := openChat(t, h, sessionTestID, 24, 12)
	wide := openChat(t, h, sessionTestID, 60, 12)
	assert.Equal(t, narrow.uri.String()+"?view=2", wide.uri.String(), "the second view is a tab of its own")

	typeInto(t, narrow, msg+"<enter>")

	narrowScreen := awaitScreen(t, narrow, 24, 12, "Hi there.")
	wideScreen := awaitScreen(t, wide, 60, 12, "Hi there.")
	assert.Equal(t, 1, strings.Count(wideScreen, msg), "the view it was not typed in shows it once:\n%s", wideScreen)
	assert.NotContains(t, narrowScreen, msg, "the narrow view wraps it:\n%s", narrowScreen)
	assert.Equal(t, 1, strings.Count(narrowScreen, "a message"),
		"the view it was typed in shows it once:\n%s", narrowScreen)
	require.Len(t, svc.Requests(), 1, "the session answers it once")
}

func TestChatSessionLateViewReplaysTurnInFlight(t *testing.T) {
	args := mustJSON(t, map[string]any{
		"questions": []map[string]any{{
			"question": "Pick one", "header": "Choice",
			"options": []map[string]any{
				{"label": "A", "description": ""},
				{"label": "B", "description": ""},
			},
			"multiSelect": false,
		}},
	})
	svc := llmtest.New(sessionTestModels,
		llmtest.Response{
			Chunks: []string{"Let me ask."},
			ToolCalls: []llmapi.ToolCall{{
				ID: "call-1", Type: llmapi.ToolTypeFunction,
				Function: llmapi.FunctionCall{Name: "ask_user_question", Arguments: args},
			}},
			FinishReason: llmapi.FinishReasonToolCall,
		},
		llmtest.Response{Chunks: []string{"You picked A."}},
	)
	h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
	layout, err := dialoguetui.ParseStatusBarLayout(`{{ .Model }}`)
	require.NoError(t, err)
	h.cfg.StatusBar = dialoguetui.StatusBarConfig{Enabled: true, Layout: layout}
	const width, height = 60, 24
	first := openChat(t, h, sessionTestID, width, height)
	typeInto(t, first, "ask me<enter>")
	awaitScreen(t, first, width, height, "Let me ask.", "Pick one", "> A")

	late := openChat(t, h, sessionTestID, width, height)
	awaitScreen(t, late, width, height, "ask me", "Let me ask.", "Pick one", "> A", "test-model")

	typeInto(t, late, "<enter>")
	for name, c := range map[string]*chat{"first": first, "late": late} {
		screen := awaitScreen(t, c, width, height, "You picked A.")
		assert.NotContains(t, screen, "> A", "the %s view takes the prompt down:\n%s", name, screen)
	}
	requests := svc.Requests()
	require.Len(t, requests, 2)
	got, ok := findToolResult(requests[1].Request.Messages, "call-1")
	require.True(t, ok)
	assert.Contains(t, got, "A")

	typeInto(t, first, "<enter>")
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, svc.Requests(), 2, "the prompt is answered once")
}

func TestChatSessionQueuesFollowUpsForEveryView(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc := llmtest.New(sessionTestModels,
		llmtest.Response{Chunks: []string{"First reply."}},
		llmtest.Response{Chunks: []string{"Second reply."}},
	)
	svc.BeforeCompletion = func() {
		once.Do(func() {
			close(started)
			<-release
		})
	}
	h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
	const width, height = 60, 16
	first := openChat(t, h, sessionTestID, width, height)
	second := openChat(t, h, sessionTestID, width, height)
	typeInto(t, first, "one<enter>")
	<-started

	typeInto(t, second, "two<enter>")
	awaitScreen(t, first, width, height, "one", "two")
	close(release)

	for _, c := range []*chat{first, second} {
		screen := awaitScreen(t, c, width, height, "First reply.", "Second reply.")
		assert.Less(t, strings.Index(screen, "First reply."), strings.Index(screen, "two"), screen)
	}
	requests := svc.Requests()
	require.Len(t, requests, 2)
	msgs := requests[1].Request.Messages
	assert.Equal(t, "two", msgs[len(msgs)-1].Content)
}

func TestChatSessionKeepsFollowUpsQueuedAcrossCompaction(t *testing.T) {
	toolCall := func(name string) llmtest.Response {
		return llmtest.Response{ToolCalls: []llmapi.ToolCall{{
			ID: "c1", Type: llmapi.ToolTypeFunction,
			Function: llmapi.FunctionCall{Name: name, Arguments: "{}"},
		}}, FinishReason: llmapi.FinishReasonToolCall}
	}
	type gate struct{ reached, release chan struct{} }
	tests := []struct {
		name string
		tool agent.Tool
		call string
		auto bool
	}{
		{name: "compact tool", tool: compactStubTool{}, call: "compact"},
		{name: "auto compaction", tool: summaryStubTool{}, call: "bash", auto: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := llmtest.New(sessionTestModels,
				toolCall(tc.call),
				llmtest.Response{Chunks: []string{"summary of the work so far"}},
				llmtest.Response{Chunks: []string{"First reply."}},
				llmtest.Response{Chunks: []string{"Second reply."}},
			)
			svc.SetAlias(agent.CompactModelAlias, sessionTestModels[0])
			// The turn waits before its first inference, and before the
			// one that follows the compaction.
			gates := map[int]gate{
				0: {reached: make(chan struct{}), release: make(chan struct{})},
				2: {reached: make(chan struct{}), release: make(chan struct{})},
			}
			svc.BeforeCompletion = func() {
				if g, ok := gates[svc.CallCount()]; ok {
					close(g.reached)
					<-g.release
				}
			}
			if tc.auto {
				svc.CountTokensFn = func(llmapi.ModelEntry, []llmapi.Message) (int, error) {
					if svc.CallCount() == 1 {
						return 120_000, nil
					}
					return 0, nil
				}
			}
			h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
			h.baseTools = []agent.Tool{tc.tool}
			const width, height = 60, 24
			c := openChat(t, h, sessionTestID, width, height)
			typeInto(t, c, "one<enter>")
			<-gates[0].reached

			typeInto(t, c, "two<enter>")
			awaitScreen(t, c, width, height, "two")
			close(gates[0].release)

			<-gates[2].reached
			late := openChat(t, h, sessionTestID, width, height)
			for _, v := range []*chat{c, late} {
				awaitScreen(t, v, width, height, "Conversation compacted", "two")
			}
			close(gates[2].release)

			for _, v := range []*chat{c, late} {
				screen := awaitScreen(t, v, width, height, "First reply.", "Second reply.")
				assert.Less(t, strings.Index(screen, "First reply."), strings.Index(screen, "two"), screen)
			}
			requests := svc.Requests()
			require.Len(t, requests, 4)
			msgs := requests[3].Request.Messages
			assert.Equal(t, "two", msgs[len(msgs)-1].Content)
		})
	}
}

func TestChatSessionReplaceShowsFollowUpsQueued(t *testing.T) {
	tests := []struct {
		name string
		step func(t *testing.T, s *chatSession)
		want []string
		gone []string
	}{
		{
			name: "all queued",
			step: func(_ *testing.T, s *chatSession) { s.replace(nil) },
			want: []string{"first", "second"},
		},
		{
			name: "taken back since",
			step: func(t *testing.T, s *chatSession) {
				s.replace(nil)
				_, ok := s.TakeLast()
				require.True(t, ok)
			},
			want: []string{"first"},
			gone: []string{"second"},
		},
		{
			// The views are told it was taken back only once the
			// transcript is replaced.
			name: "taken back before",
			step: func(t *testing.T, s *chatSession) {
				s.pubMu.Lock()
				defer s.pubMu.Unlock()
				_, ok := s.TakeLast()
				require.True(t, ok)
				s.replaceLocked(nil)
			},
			want: []string{"first"},
			gone: []string{"second"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := &aiEditorHandler{p: term.NopInterrupter()}
			s, c := openBareChat(t, h, sessionTestID)
			const width, height = 60, 12
			c.content.Resize(width, height)
			s.mu.Lock()
			s.busy = true
			s.mu.Unlock()
			for _, text := range []string{"first", "second"} {
				require.NoError(t, s.submit(dialoguetui.SubmitMessage{Text: text}))
			}
			awaitScreen(t, c, width, height, "first", "second")

			tc.step(t, s)

			shown := func() bool {
				screen := drawChat(c, width, height)
				return !slices.ContainsFunc(tc.want, func(w string) bool { return !strings.Contains(screen, w) }) &&
					!slices.ContainsFunc(tc.gone, func(g string) bool { return strings.Contains(screen, g) })
			}
			require.Eventually(t, shown, 5*time.Second, 10*time.Millisecond,
				"want %q and not %q in:\n%s", tc.want, tc.gone, drawChat(c, width, height))
			assert.Never(t, func() bool { return !shown() }, 100*time.Millisecond, 10*time.Millisecond,
				"the follow-ups shown must stay the ones queued")
		})
	}
}

func TestChatSessionCompactCommandQueuesFollowUps(t *testing.T) {
	tests := []struct {
		name    string
		summary llmtest.Response
		// wantPrior is what the turn of the follow-up reads before it.
		wantPrior string
		wantShown string
	}{
		{
			name:      "compacted",
			summary:   llmtest.Response{Chunks: []string{"<summary>done</summary>"}},
			wantPrior: "done",
			wantShown: "done",
		},
		{
			name:      "compaction failed",
			summary:   llmtest.Response{Err: errors.New("no summary")},
			wantPrior: "First reply.",
			wantShown: "no summary",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			compacting, release := make(chan struct{}), make(chan struct{})
			svc := llmtest.New(sessionTestModels, tc.summary, llmtest.Response{Chunks: []string{"Second reply."}})
			var calls atomic.Int32
			svc.BeforeCompletion = func() {
				if calls.Add(1) == 1 {
					close(compacting)
					<-release
				}
			}
			store := newMemDialogueStore()
			require.NoError(t, store.Create(t.Context(), dialoguemanager.Dialogue{
				ID: sessionTestID, Model: "test-model",
				Messages: []llmapi.Message{
					{Role: llmapi.RoleSystem, Content: "system"},
					{Role: llmapi.RoleUser, Content: "one"},
					{Role: llmapi.RoleAssistant, Content: "First reply."},
				},
			}))
			h, _ := newChatTestHandler(t, svc, store)
			const width, height = 60, 24
			c := openChat(t, h, sessionTestID, width, height)
			typeInto(t, c, "/compact test/test-model<enter>")
			<-compacting

			typeInto(t, c, "two<enter>")
			awaitScreen(t, c, width, height, "two")
			close(release)

			screen := awaitScreen(t, c, width, height, tc.wantShown, "two", "Second reply.")
			assert.Less(t, strings.Index(screen, "two"), strings.Index(screen, "Second reply."), screen)
			assert.Equal(t, 1, strings.Count(screen, "two"), "the follow-up sent is not shown queued too:\n%s", screen)
			requests := svc.Requests()
			require.Len(t, requests, 2)
			msgs := requests[1].Request.Messages
			assert.Equal(t, "two", msgs[len(msgs)-1].Content)
			assert.Contains(t, msgs[len(msgs)-2].Content, tc.wantPrior)
			d, err := store.Get(t.Context(), sessionTestID)
			require.NoError(t, err)
			assert.Equal(t, "Second reply.", d.Messages[len(d.Messages)-1].Content)
		})
	}
}

func TestChatSessionRejectsCompactCommandWhileBusy(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc := llmtest.New(sessionTestModels,
		llmtest.Response{Chunks: []string{"First reply."}},
		llmtest.Response{Chunks: []string{"Second reply."}},
	)
	svc.BeforeCompletion = func() {
		once.Do(func() {
			close(started)
			<-release
		})
	}
	h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
	const width, height = 60, 16
	c := openChat(t, h, sessionTestID, width, height)
	typeInto(t, c, "one<enter>")
	<-started

	typeInto(t, c, "/compact test/test-model<enter>")
	awaitScreen(t, c, width, height, errChatBusy.Error())
	close(release)

	awaitScreen(t, c, width, height, "First reply.")
	typeInto(t, c, "two<enter>")
	awaitScreen(t, c, width, height, "Second reply.")
	requests := svc.Requests()
	require.Len(t, requests, 2, "the chat must not be compacted")
	msgs := requests[1].Request.Messages
	assert.Equal(t, "two", msgs[len(msgs)-1].Content)
	assert.Equal(t, "First reply.", msgs[len(msgs)-2].Content)
}

func TestChatSessionOutlivesItsLastViewWhileBusy(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc := llmtest.New(sessionTestModels, llmtest.Response{Chunks: []string{"Done at last."}})
	svc.BeforeCompletion = func() {
		once.Do(func() {
			close(started)
			<-release
		})
	}
	store := newMemDialogueStore()
	h, wm := newChatTestHandler(t, svc, store)
	const width, height = 60, 12
	c, err := h.newChat(textapi.Command{Name: commandChat, Args: []string{sessionTestID}}, workspaceapi.URI{})
	require.NoError(t, err)
	c.content.Resize(width, height)
	drawChat(c, width, height)
	typeInto(t, c, "work hard<enter>")
	<-started

	require.NoError(t, c.content.Close())
	s, ok := h.runningChat(sessionTestID)
	require.True(t, ok, "a busy chat outlives its tab")
	assert.True(t, s.detached())
	assert.Equal(t, []string{sessionTestID}, h.runningChats())

	close(release)
	awaitClosed(t, s)
	_, ok = h.runningChat(sessionTestID)
	assert.False(t, ok, "the chat ends once idle with no view")
	d, err := store.Get(t.Context(), sessionTestID)
	require.NoError(t, err)
	require.NotEmpty(t, d.Messages)
	assert.Equal(t, "Done at last.", d.Messages[len(d.Messages)-1].Content, "the turn completes")
	statuses := wm.tabStatuses()
	require.NotEmpty(t, statuses)
	assert.Equal(t, browserapi.TabDone, statuses[len(statuses)-1].State)
	assert.Equal(t, s.uri, wm.statusURI, "the chat no tab shows reports at its own URI")

	reopened := openChat(t, h, sessionTestID, width, height)
	awaitScreen(t, reopened, width, height, "work hard", "Done at last.")
}

func TestChatCloseOfDetachedChatClearsItsStatus(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc := llmtest.New(sessionTestModels, llmtest.Response{Chunks: []string{"Never."}})
	svc.BeforeCompletion = func() {
		once.Do(func() {
			close(started)
			<-release
		})
	}
	// The backend never answers, as one that ignores its context.
	defer close(release)
	h, wm := newChatTestHandler(t, svc, newMemDialogueStore())
	const width, height = 60, 12
	c, err := h.newChat(textapi.Command{Name: commandChat, Args: []string{sessionTestID}}, workspaceapi.URI{})
	require.NoError(t, err)
	c.content.Resize(width, height)
	drawChat(c, width, height)
	typeInto(t, c, "work hard<enter>")
	<-started
	require.NoError(t, c.content.Close())
	s, ok := h.runningChat(sessionTestID)
	require.True(t, ok)
	require.Eventually(t, func() bool {
		reports := wm.tabReports(s.uri)
		return len(reports) > 0 && reports[len(reports)-1].State == browserapi.TabWorking
	}, 5*time.Second, 10*time.Millisecond, "the chat no tab shows is listed as working")

	h.turns.mu.Lock()
	turn := h.turns.active[sessionTestID]
	h.turns.mu.Unlock()
	require.NotNil(t, turn, "a detached chat still has a turn to wait for")
	require.NoError(t, h.HandleCommand(t.Context(), textapi.Command{Name: commandClose, Args: []string{sessionTestID}}))
	awaitClosed(t, s)
	select {
	case <-turn.done:
	default:
		t.Fatal("closing a chat must release waiters even if its backend never returns")
	}

	reports := wm.tabReports(s.uri)
	require.NotEmpty(t, reports)
	assert.Equal(t, browserapi.TabStatus{State: browserapi.TabClear, Progress: -1}, reports[len(reports)-1],
		"a chat that ended is not listed any more")
}

func TestChatSessionLastIdleViewClosesWithoutStatus(t *testing.T) {
	svc := llmtest.New(sessionTestModels, llmtest.Response{Chunks: []string{"Hi there."}})
	h, wm := newChatTestHandler(t, svc, newMemDialogueStore())
	const width, height = 60, 12
	c, err := h.newChat(textapi.Command{Name: commandChat, Args: []string{sessionTestID}}, workspaceapi.URI{})
	require.NoError(t, err)
	c.content.Resize(width, height)
	drawChat(c, width, height)
	typeInto(t, c, "hello<enter>")
	awaitScreen(t, c, width, height, "Hi there.")
	s, ok := h.runningChat(sessionTestID)
	require.True(t, ok)
	require.Eventually(t, func() bool {
		reports := wm.tabStatuses()
		return len(reports) > 0 && reports[len(reports)-1].State == browserapi.TabDone
	}, 5*time.Second, 10*time.Millisecond)
	before := len(wm.tabStatuses())

	require.NoError(t, c.content.Close())
	awaitClosed(t, s)

	assert.Equal(t, before, len(wm.tabStatuses()),
		"the outcome the tab showed is not listed again for a chat that ended")
}

func TestChatSessionEndClosesDebugger(t *testing.T) {
	svc := llmtest.New(sessionTestModels, llmtest.Response{Chunks: []string{"Hi there."}})
	h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
	dbg := &fakeDebugger{}
	h.hostConfig = debuggerHostConfig(map[string]any{"go": map[string]any{"command": "dlv dap --listen={addr}"}})
	h.newDebugger = func(context.Context) debugapi.Debugger { return dbg }
	c, err := h.newChat(textapi.Command{Name: commandChat, Args: []string{sessionTestID}}, workspaceapi.URI{})
	require.NoError(t, err)
	s, ok := h.runningChat(sessionTestID)
	require.True(t, ok)
	require.NotNil(t, s.debugger)

	res := s.debugger.Execute(agent.WithPrompter(t.Context(), allowPrompter{}),
		`{"command":["launch","go","./app"],"yield_time_ms":250}`)
	require.False(t, res.IsError, res.Content)
	assert.Contains(t, res.Content, "state: starting")

	require.NoError(t, c.content.Close())
	awaitClosed(t, s)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		calls, closed := dbg.state()
		assert.Equal(c, []string{"CreateSession go", "Disconnect s1"}, calls, "the chat's debug session ends")
		assert.True(c, closed, "the chat's debugger client is closed")
	}, 5*time.Second, 10*time.Millisecond)
}

// openPreview opens a preview of the chat c shows, as the host's status
// inbox does, and sizes it width by height. The preview closes with the
// test unless the test closes it.
func openPreview(t *testing.T, h *aiEditorHandler, c *chat, width, height int) *chat {
	t.Helper()
	uri, err := workspaceapi.ParseURI(c.uri.String() + "?" + text.PreviewQuery)
	require.NoError(t, err)
	p, err := h.OpenResource(t.Context(), uri)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, p.Close()) })
	p.Resize(width, height)
	return &chat{content: p, id: c.id, uri: uri}
}

func TestChatSessionPreview(t *testing.T) {
	const msg = "a message long enough to wrap"
	t.Run("follows the chat at a size of its own", func(t *testing.T) {
		svc := llmtest.New(sessionTestModels, llmtest.Response{Chunks: []string{"Hi there."}})
		h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
		c := openChat(t, h, sessionTestID, 60, 12)
		p := openPreview(t, h, c, 24, 12)
		s, ok := h.runningChat(sessionTestID)
		require.True(t, ok)
		assert.Len(t, s.shownIn(), 1, "a preview is none of the chat's views")

		typeInto(t, c, msg+"<enter>")
		screen := awaitScreen(t, p, 24, 12, "Hi there.")
		assert.NotContains(t, screen, msg, "it wraps at its own width:\n%s", screen)
		assert.Contains(t, screen, "a message", screen)

		_, handled := p.content.Handle(term.Event{Type: term.EventKey, Ch: 'x'})
		assert.False(t, handled, "it takes no input")
	})

	t.Run("keeps no idle chat from ending", func(t *testing.T) {
		h, _ := newChatTestHandler(t, llmtest.New(sessionTestModels), newMemDialogueStore())
		c, err := h.newChat(textapi.Command{Name: commandChat, Args: []string{sessionTestID}}, workspaceapi.URI{})
		require.NoError(t, err)
		p := openPreview(t, h, c, 40, 10)
		s, ok := h.runningChat(sessionTestID)
		require.True(t, ok)
		require.NoError(t, c.content.Close())
		awaitClosed(t, s)
		awaitScreen(t, p, 40, 10, chatClosedText)
	})

	t.Run("closing it leaves the chat be", func(t *testing.T) {
		h, _ := newChatTestHandler(t, llmtest.New(sessionTestModels), newMemDialogueStore())
		c := openChat(t, h, sessionTestID, 40, 10)
		p := openPreview(t, h, c, 40, 10)
		require.NoError(t, p.content.Close())
		s, ok := h.runningChat(sessionTestID)
		require.True(t, ok, "the chat runs on")
		assert.Len(t, s.shownIn(), 1)
		assert.False(t, s.isEnded())
	})

	t.Run("answers no prompt", func(t *testing.T) {
		args := mustJSON(t, map[string]any{
			"questions": []map[string]any{{
				"question": "Pick one", "header": "Choice",
				"options": []map[string]any{
					{"label": "A", "description": ""},
					{"label": "B", "description": ""},
				},
				"multiSelect": false,
			}},
		})
		svc := llmtest.New(sessionTestModels,
			llmtest.Response{
				Chunks: []string{"Let me ask."},
				ToolCalls: []llmapi.ToolCall{{
					ID: "call-1", Type: llmapi.ToolTypeFunction,
					Function: llmapi.FunctionCall{Name: "ask_user_question", Arguments: args},
				}},
				FinishReason: llmapi.FinishReasonToolCall,
			},
			llmtest.Response{Chunks: []string{"You picked A."}},
		)
		h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
		const width, height = 60, 24
		c := openChat(t, h, sessionTestID, width, height)
		typeInto(t, c, "ask me<enter>")
		awaitScreen(t, c, width, height, "Pick one")
		p := openPreview(t, h, c, width, height)
		awaitScreen(t, p, width, height, "Let me ask.", "Pick one", "> A")
		typeInto(t, p, "<enter>")
		time.Sleep(50 * time.Millisecond)
		assert.Len(t, svc.Requests(), 1, "the preview answers nothing")

		typeInto(t, c, "<enter>")
		screen := awaitScreen(t, p, width, height, "You picked A.")
		assert.NotContains(t, screen, "> A", "the preview takes the prompt down:\n%s", screen)
	})

	t.Run("of a chat that does not run", func(t *testing.T) {
		h, _ := newChatTestHandler(t, llmtest.New(sessionTestModels), newMemDialogueStore())
		uri, err := getModelUri(sessionTestID, "test-model")
		require.NoError(t, err)
		uri, err = workspaceapi.ParseURI(uri.String() + "?" + text.PreviewQuery)
		require.NoError(t, err)
		_, err = h.OpenResource(t.Context(), uri)
		require.ErrorContains(t, err, "is not running")
		_, ok := h.runningChat(sessionTestID)
		assert.False(t, ok, "a preview starts no chat")
	})
}

func TestChatSessionEndsWithItsLastIdleView(t *testing.T) {
	svc := llmtest.New(sessionTestModels)
	h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
	first, err := h.newChat(textapi.Command{Name: commandChat, Args: []string{sessionTestID}}, workspaceapi.URI{})
	require.NoError(t, err)
	second, err := h.newChat(textapi.Command{Name: commandChat, Args: []string{sessionTestID}}, workspaceapi.URI{})
	require.NoError(t, err)
	s, ok := h.runningChat(sessionTestID)
	require.True(t, ok)

	require.NoError(t, first.content.Close())
	_, ok = h.runningChat(sessionTestID)
	assert.True(t, ok, "a view still shows the chat")
	assert.Equal(t, second.uri, s.shownURI())

	require.NoError(t, second.content.Close())
	awaitClosed(t, s)
	_, ok = h.runningChat(sessionTestID)
	assert.False(t, ok)
}

func TestChatCloseEndsChatInEveryView(t *testing.T) {
	tests := []struct {
		name  string
		close func(t *testing.T, h *aiEditorHandler, first *chat)
	}{
		{
			name: "chatclose",
			close: func(t *testing.T, h *aiEditorHandler, _ *chat) {
				require.NoError(t, h.HandleCommand(t.Context(),
					textapi.Command{Name: commandClose, Args: []string{sessionTestID}}))
			},
		},
		{
			name: "chatclose in the chat's tab",
			close: func(t *testing.T, h *aiEditorHandler, first *chat) {
				require.NoError(t, h.HandleCommand(t.Context(), textapi.Command{Name: commandClose, URI: first.uri}))
			},
		},
		{
			name: "/exit in a view",
			close: func(t *testing.T, _ *aiEditorHandler, first *chat) {
				typeInto(t, first, "/exit<enter>")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := llmtest.New(sessionTestModels)
			h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
			const width, height = 40, 10
			first := openChat(t, h, sessionTestID, width, height)
			second := openChat(t, h, sessionTestID, width, height)
			s, ok := h.runningChat(sessionTestID)
			require.True(t, ok)

			tt.close(t, h, first)
			awaitClosed(t, s)
			_, ok = h.runningChat(sessionTestID)
			assert.False(t, ok)
			for _, c := range []*chat{first, second} {
				awaitScreen(t, c, width, height, chatClosedText)
				exit, _ := c.content.Handle(term.Event{Type: term.EventKey, Ch: 'x'})
				assert.True(t, exit, "the view closes its tab")
			}
		})
	}
}
