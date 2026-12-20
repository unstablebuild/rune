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

package idecursor

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/schemeapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/localstorage/writeasync"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/texttest"
	"unstable.build/rune/internal/workspace"
)

// focusOn is the EventTypeFocus of an editor of uri.
func focusOn(uri workspaceapi.URI) textapi.Event {
	return textapi.Event{Type: textapi.EventTypeFocus, URI: uri, Resource: texttest.NewTestHandler()}
}

// cursorAt is the EventTypeCursor of an editor of uri at line.
func cursorAt(uri workspaceapi.URI, line int) textapi.Event {
	return textapi.Event{
		Type: textapi.EventTypeCursor, URI: uri, Resource: texttest.NewTestHandler(),
		From: term.Coordinates{Y: line},
	}
}

func noLocation(workspaceapi.URI) (text.FileLocation, bool) {
	return text.FileLocation{}, false
}

type stubWorkspaceManager struct{}

func (stubWorkspaceManager) AcquireWorkspace(context.Context, workspaceapi.URI) (workspace.Workspace, error) {
	return nil, nil
}
func (stubWorkspaceManager) Workspace(workspaceapi.URI) (workspace.Workspace, bool, error) {
	return nil, true, nil
}
func (stubWorkspaceManager) RegisterScheme(string, schemeapi.SchemeFunc) error {
	return nil
}
func (stubWorkspaceManager) UnregisterScheme(string) error { return nil }
func (stubWorkspaceManager) ReleaseWorkspace(workspaceapi.URI) (workspace.Workspace, bool) {
	return nil, false
}

type stubOpener struct{ opened []workspaceapi.URI }

func (s *stubOpener) Open(uri workspaceapi.URI) (browserapi.Handler, error) {
	s.opened = append(s.opened, uri)
	return texttest.NewTestHandler(), nil
}

func (s *stubOpener) Show(workspaceapi.URI) error { return nil }

type stubWM struct{ set bool }

func (stubWM) Focus() (browserapi.Window, error) { return stubWindow(1), nil }
func (stubWM) Split(browserapi.Orientation, browserapi.Window, browserapi.Handler) (browserapi.Window, error) {
	return nil, nil
}
func (stubWM) Floating(browserapi.Floating, browserapi.FloatingConfig) (browserapi.Window, error) {
	return stubWindow(2), nil
}
func (stubWM) Bar(browserapi.BarConfig, tui.Handler) error { return nil }
func (stubWM) Tab(workspaceapi.URI, rune, string, browserapi.Handler) (browserapi.Handler, error) {
	return nil, nil
}
func (s *stubWM) SetWindowContent(browserapi.Window, browserapi.Handler) error {
	s.set = true
	return nil
}
func (stubWM) CloseWindow(browserapi.Window) error { return nil }

func (stubWM) SetTabStatus(workspaceapi.URI, browserapi.TabStatus) error { return nil }

type stubWindow uint64

func (s stubWindow) WindowID() uint64 { return uint64(s) }

type stubFS struct{}

func (stubFS) URI(path string) (workspaceapi.URI, error) {
	return workspaceapi.ParseURI("file://" + path)
}
func (stubFS) OpenFile(string, int, os.FileMode) (workspaceapi.File, error) {
	return nil, assert.AnError
}
func (stubFS) Remove(string) error                   { return nil }
func (stubFS) Stat(string) (os.FileInfo, error)      { return nil, nil }
func (stubFS) ReadDir(string) ([]os.DirEntry, error) { return nil, nil }
func (stubFS) MkdirAll(string, os.FileMode) error    { return nil }

func TestWithHistorySubscribes(t *testing.T) {
	var subscribed bool
	ed := texttest.NopEditorWithCallback(func() { subscribed = true })
	ws, err := workspaceapi.ParseURI("file:///workspace")
	require.NoError(t, err)
	closer, err := WithHistory(ed, storagestub.NewInMemoryService(), &stubOpener{}, &stubWM{}, noLocation, stubFS{}, nil, stubWorkspaceManager{}, ws, func(fn func()) bool { fn(); return true })
	require.NoError(t, err)
	require.NoError(t, closer.Close())
	assert.True(t, subscribed)
}

func TestHandlerCompleteOrdersEntries(t *testing.T) {
	ws, err := workspaceapi.ParseURI("file:///workspace")
	require.NoError(t, err)
	h := &handler{workspaceURI: ws}
	h.doc = historyDocument{WorkspaceURI: ws.String(), Entries: []location{
		{URI: "file:///workspace/a.go", Cursor: term.Coordinates{Y: 1, X: 1}},
		{URI: "file:///workspace/b.go", Cursor: term.Coordinates{Y: 2, X: 2}},
		{URI: "file:///workspace/c.go", Cursor: term.Coordinates{Y: 3, X: 3}},
	}, Index: 1}

	// Top-level complete returns empty (framework auto-appends subcommands).
	iter, _, err := h.Complete(context.Background(), textapi.Command{Name: commandName, Args: nil})
	require.NoError(t, err)
	var topLevel []string
	for v, ok := iter.Next(context.Background()); ok; v, ok = iter.Next(context.Background()) {
		topLevel = append(topLevel, v)
	}
	assert.Empty(t, topLevel, "top-level complete should be empty")

	// Subcommand "prev" returns locations in prev-first order.
	iter, _, err = h.Complete(context.Background(), textapi.Command{Name: commandName, Args: []string{"prev"}})
	require.NoError(t, err)
	vals := []string{}
	for v, ok := iter.Next(context.Background()); ok; v, ok = iter.Next(context.Background()) {
		vals = append(vals, v)
	}
	assert.Equal(t, []string{"a.go:2:2", "c.go:4:4"}, vals)
}

// retryCreateOnceStore wraps an in-memory storageapi.Service and
// simulates the firstmover retry-on-transient-failure behaviour that
// can produce ErrAlreadyExists on the second Create attempt: the
// underlying write actually succeeded on the first call, but the
// caller saw a transport error and the retry now races with itself.
// load must treat that ErrAlreadyExists as success rather than
// surfacing it as a fatal init error to the workspace manager.
type retryCreateOnceStore struct {
	storageapi.Service
	createAlreadyExistsOnce bool
}

func (s *retryCreateOnceStore) Create(ctx context.Context, id string, doc any) error {
	if !s.createAlreadyExistsOnce {
		s.createAlreadyExistsOnce = true
		// Simulate that the first Create succeeded on the backend
		// but the retry sees the doc already exists.
		if err := s.Service.Create(ctx, id, doc); err != nil {
			return err
		}
		return storageapi.ErrAlreadyExists
	}
	return s.Service.Create(ctx, id, doc)
}

func TestWithHistoryToleratesAlreadyExistsOnCreate(t *testing.T) {
	store := &retryCreateOnceStore{Service: storagestub.NewInMemoryService()}
	ed := texttest.NopEditorWithCallback(func() {})
	ws, err := workspaceapi.ParseURI("file:///workspace")
	require.NoError(t, err)
	closer, err := WithHistory(ed, store, &stubOpener{}, &stubWM{}, noLocation, stubFS{},
		nil, stubWorkspaceManager{}, ws,
		func(fn func()) bool { fn(); return true })
	require.NoError(t, err, "ErrAlreadyExists on retried Create must "+
		"not propagate as a load failure")
	require.NotNil(t, closer)
	require.NoError(t, closer.Close())

	// Sanity: the document the second WithHistory would see is the
	// one persisted by the first Create attempt — not a brand-new
	// in-memory shadow that drops history.
	var doc historyDocument
	require.NoError(t, store.Get(context.Background(), documentID(ws), &doc))
	assert.Equal(t, ws.String(), doc.WorkspaceURI)
}

func TestHandleSkipsSkipListedURI(t *testing.T) {
	ws, err := workspaceapi.ParseURI("file:///workspace")
	require.NoError(t, err)
	skipURI, err := workspaceapi.ParseURI("memory:///fexplorer")
	require.NoError(t, err)
	fileURI, err := workspaceapi.ParseURI("file:///workspace/a.go")
	require.NoError(t, err)

	h := &handler{
		store:        storagestub.NewInMemoryService(),
		workspaceURI: ws,
		docID:        documentID(ws),
		doc:          newHistoryDocument(ws),
		skip:         []workspaceapi.URI{skipURI},
	}

	// Seed the history with a real file so a subsequent jump would be
	// recorded if the pseudo-URI were not skipped.
	h.Handle(context.Background(), focusOn(fileURI))
	// A cursor event on the file explorer pseudo-URI must be dropped.
	h.Handle(context.Background(), cursorAt(skipURI, 40))

	for _, e := range h.doc.Entries {
		assert.NotEqual(t, skipURI.String(), e.URI,
			"file explorer pseudo-URI must not be recorded in cursor history")
	}
}

func TestHandleSkipsURIsUnderSkippedPrefix(t *testing.T) {
	ws, err := workspaceapi.ParseURI("file:///workspace")
	require.NoError(t, err)
	prefix, err := workspaceapi.ParseURI("memory:///gitshow")
	require.NoError(t, err)
	popup, err := workspaceapi.ParseURI("memory:///gitshow/a.go.diff?n=2")
	require.NoError(t, err)
	fileURI, err := workspaceapi.ParseURI("file:///workspace/a.go")
	require.NoError(t, err)

	h := &handler{
		store:        storagestub.NewInMemoryService(),
		workspaceURI: ws,
		docID:        documentID(ws),
		doc:          newHistoryDocument(ws),
		skip:         []workspaceapi.URI{prefix},
	}

	h.Handle(context.Background(), focusOn(fileURI))
	h.Handle(context.Background(), cursorAt(popup, 40))

	for _, e := range h.doc.Entries {
		assert.NotEqual(t, popup.String(), e.URI,
			"a resource under a skipped namespace must not enter cursor history")
	}
}

func TestQuietRecordsNothing(t *testing.T) {
	ws, err := workspaceapi.ParseURI("file:///workspace")
	require.NoError(t, err)
	a, err := workspaceapi.ParseURI("file:///workspace/a.go")
	require.NoError(t, err)
	b, err := workspaceapi.ParseURI("file:///workspace/b.go")
	require.NoError(t, err)
	h := &handler{
		store:        storagestub.NewInMemoryService(),
		workspaceURI: ws,
		docID:        documentID(ws),
		doc:          newHistoryDocument(ws),
	}
	history := &History{h: h}

	h.Handle(context.Background(), focusOn(a))
	history.Quiet(func() {
		h.Handle(context.Background(), focusOn(b))
	})
	h.Handle(context.Background(), cursorAt(a, 1))

	for _, e := range h.doc.Entries {
		assert.NotEqual(t, b.String(), e.URI, "what Quiet opens is not a jump")
	}
	assert.False(t, h.suppress, "recording resumes after Quiet")
}

// heldStorage holds every update made to it while held is set, until
// release is closed.
type heldStorage struct {
	storageapi.Service
	held    atomic.Bool
	release chan struct{}
}

func (s *heldStorage) Update(
	ctx context.Context, id string, updates []storageapi.Update,
	preconditions ...storageapi.Precondition,
) error {
	if s.held.Load() {
		<-s.release
	}
	return s.Service.Update(ctx, id, updates, preconditions...)
}

func places(doc historyDocument) []string {
	var ret []string
	for i, e := range doc.Entries {
		current := ""
		if i == doc.Index {
			current = "*"
		}
		ret = append(ret, fmt.Sprintf("%s%s:%d:%d", current, e.URI, e.Cursor.Y, e.Cursor.X))
	}
	return ret
}

func TestHandlerPersistsBehindTheCaller(t *testing.T) {
	ws, err := workspaceapi.ParseURI("file:///workspace")
	require.NoError(t, err)
	a, err := workspaceapi.ParseURI("file:///workspace/a.go")
	require.NoError(t, err)
	b, err := workspaceapi.ParseURI("file:///workspace/b.go")
	require.NoError(t, err)
	tests := []struct {
		name   string
		events []textapi.Event
	}{
		{name: "a jump", events: []textapi.Event{focusOn(a), focusOn(b)}},
		{
			name:   "a jump amended by moving in the file it focused",
			events: []textapi.Event{focusOn(a), focusOn(b), cursorAt(b, 30)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			storage := &heldStorage{
				Service: storagestub.NewInMemoryService(),
				release: make(chan struct{}),
			}
			store := writeasync.New(storage)
			newHandler := func() (*handler, error) {
				h := &handler{
					store:        store,
					workspaceURI: ws,
					docID:        documentID(ws),
					doc:          newHistoryDocument(ws),
				}
				return h, h.load(context.Background())
			}
			h, err := newHandler()
			require.NoError(t, err)
			storage.held.Store(true)
			released := false
			release := func() {
				if !released {
					released = true
					close(storage.release)
				}
			}
			defer release()

			handled := make(chan struct{})
			go debug.CapturePanicReport(func() {
				defer close(handled)
				for _, ev := range tt.events {
					h.Handle(context.Background(), ev)
				}
			})
			select {
			case <-handled:
			case <-time.After(time.Second):
				t.Fatal("the editor event waited for the storage")
			}
			require.NotEmpty(t, h.doc.Entries)

			var reopened *handler
			loaded := make(chan struct{})
			go debug.CapturePanicReport(func() {
				defer close(loaded)
				reopened, err = newHandler()
			})
			select {
			case <-loaded:
				t.Error("loading did not wait for the history being written")
			case <-time.After(50 * time.Millisecond):
			}
			release()
			<-loaded
			require.NoError(t, err)
			assert.Equal(t, places(h.doc), places(reopened.doc))
		})
	}
}

func TestHandleRecordsFileLocations(t *testing.T) {
	ws, err := workspaceapi.ParseURI("file:///workspace")
	require.NoError(t, err)
	a, err := workspaceapi.ParseURI("file:///workspace/a.go")
	require.NoError(t, err)
	b, err := workspaceapi.ParseURI("file:///workspace/b.go")
	require.NoError(t, err)
	pane, err := workspaceapi.ParseURI("memory:///diffview/pane/workspace?base=abc&head=worktree&pane=unified")
	require.NoError(t, err)
	terminal, err := workspaceapi.ParseURI("term:///1")
	require.NoError(t, err)
	paneFocus := textapi.Event{Type: textapi.EventTypeFocus, URI: pane}
	paneUnfocus := textapi.Event{Type: textapi.EventTypeUnfocus, URI: pane}
	tests := []struct {
		name   string
		events []textapi.Event
		// pane is where the cursor of the pane is each time it is asked.
		pane []text.FileLocation
		want []string
	}{
		{
			name:   "a jump between files",
			events: []textapi.Event{focusOn(a), focusOn(b)},
			want:   []string{"file:///workspace/a.go:0:0", "*file:///workspace/b.go:0:0"},
		},
		{
			name:   "moving in the file it focused amends the jump",
			events: []textapi.Event{focusOn(a), focusOn(b), cursorAt(b, 30)},
			want:   []string{"file:///workspace/a.go:0:0", "*file:///workspace/b.go:30:0"},
		},
		{
			name:   "a jump from a pane lands in the file",
			events: []textapi.Event{paneFocus, paneUnfocus, focusOn(b)},
			pane: []text.FileLocation{
				{URI: a, Position: term.Coordinates{Y: 3}},
				{URI: a, Position: term.Coordinates{X: 2, Y: 40}},
			},
			want: []string{"file:///workspace/a.go:40:2", "*file:///workspace/b.go:0:0"},
		},
		{
			name:   "a line of a pane on no file records nothing",
			events: []textapi.Event{focusOn(a), paneFocus, paneUnfocus},
			pane:   []text.FileLocation{{Reason: "removed line"}, {Reason: "removed line"}},
		},
		{
			name:   "an editor losing the focus records nothing",
			events: []textapi.Event{focusOn(a), {Type: textapi.EventTypeUnfocus, URI: a, Resource: texttest.NewTestHandler()}},
		},
		{
			name: "opening a tab out of sight records nothing",
			events: []textapi.Event{
				focusOn(a), {Type: textapi.EventTypeOpen, URI: b, Resource: texttest.NewTestHandler()},
			},
		},
		{
			name:   "a tab on no file records nothing",
			events: []textapi.Event{focusOn(a), {Type: textapi.EventTypeFocus, URI: terminal}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			located := tt.pane
			h := &handler{
				store:        storagestub.NewInMemoryService(),
				workspaceURI: ws,
				docID:        documentID(ws),
				doc:          newHistoryDocument(ws),
				locate: func(uri workspaceapi.URI) (text.FileLocation, bool) {
					if uri.String() != pane.String() {
						return text.FileLocation{}, false
					}
					require.NotEmpty(t, located, "the pane is asked once more than expected")
					loc := located[0]
					located = located[1:]
					return loc, true
				},
			}
			for _, ev := range tt.events {
				h.Handle(context.Background(), ev)
			}
			assert.Equal(t, tt.want, places(h.doc))
			assert.Empty(t, located, "the pane is asked where its cursor is as it takes and loses the focus")
		})
	}
}
