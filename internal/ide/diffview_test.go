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

package ide

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/idecursor"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/idelsp/lspcmd"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/emacs"
	"unstable.build/rune/internal/text/vi"
)

// reviewRevisions is a repository at / whose working tree changes the
// second line of a.go.
type reviewRevisions struct{ vctrl.Service }

func (reviewRevisions) RepoRoot(context.Context) (string, error) { return "/", nil }

func (reviewRevisions) ParseRange(context.Context, string) (vctrl.Range, error) {
	return vctrl.Range{Base: "abc123", BaseName: "HEAD"}, nil
}

func (reviewRevisions) MergeBase(context.Context, string, string) (string, error) {
	return "abc123", nil
}

func (reviewRevisions) ChangedFiles(context.Context, vctrl.Range) ([]vctrl.FileChange, error) {
	return []vctrl.FileChange{{
		OldPath: "a.go", NewPath: "a.go", Status: vctrl.ChangeModified,
		Adds: 1, Dels: 1, InWorktree: true,
	}}, nil
}

func (reviewRevisions) RangeDiff(context.Context, vctrl.Range, vctrl.FileChange) (vctrl.FileDiff, error) {
	diffs, err := vctrl.ParseGitDiff("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n" +
		"@@ -2 +2 @@\n-\treturn old\n+\treturn new\n")
	if err != nil {
		return vctrl.FileDiff{}, err
	}
	return diffs[0], nil
}

func (reviewRevisions) FileAt(_ context.Context, rev, path string) ([]byte, error) {
	if rev == "" {
		return []byte("func f() {\n\treturn new\n}\n"), nil
	}
	return []byte("func f() {\n\treturn old\n}\n"), nil
}

// settleUntil runs what e schedules until done holds.
func settleUntil(t *testing.T, e testEx, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		e.flushScheduled()
		time.Sleep(time.Millisecond)
	}
	e.flushScheduled()
}

func focusedTab(t *testing.T, e testEx) *browser.Tab {
	t.Helper()
	content, err := e.comp.Browser().Focus().Content()
	require.NoError(t, err)
	tab, ok := content.(*browser.Tab)
	require.True(t, ok, "the focus shows a tab, not %T", content)
	return tab
}

func key(k term.Key) term.Event { return term.Event{Type: term.EventKey, Key: k} }

func char(ch rune) term.Event { return term.Event{Type: term.EventKey, Ch: ch} }

// newDiffviewEx returns an ex editing with the editor ed returns, and
// the diffview of reviewRevisions installed in it.
func newDiffviewEx(t *testing.T, ed testEditor) (testEx, *idediff.Diffview) {
	t.Helper()
	root, err := workspaceapi.ParseURI("file:///")
	require.NoError(t, err)
	registry := new(editorWorkspaceRegistry)
	e := newExForTesting(t, ed.open(root, registry))
	registry.editor = e.Editor()
	t.Cleanup(func() { _ = e.Close() })
	e.Resize(120, 40)
	cfg := idediff.DefaultConfig()
	cfg.Modal = ed.modal
	return e, installDiffview(t, e, ed.open(root, nil), cfg)
}

// installDiffview installs in e the diffview of reviewRevisions, whose
// panes open in reviewEd.
func installDiffview(t *testing.T, e testEx, reviewEd text.Editor, cfg idediff.Config) *idediff.Diffview {
	t.Helper()
	root, err := workspaceapi.ParseURI("file:///")
	require.NoError(t, err)
	d, err := idediff.New(newDiffviewHost(e.ex, reviewEd, cfg), root, reviewRevisions{Service: vctrl.NopService()})
	require.NoError(t, err)
	require.NoError(t, e.comp.SubscribeCommand(idediff.Manual(), d))
	e.diffview = d
	return d
}

// openDiffview opens the review of d and returns its pane once its file
// loaded.
func openDiffview(t *testing.T, e testEx, d *idediff.Diffview) (*browser.Tab, *diffview.Pane) {
	t.Helper()
	require.NoError(t, e.dispatchCommand("diffview"))
	settleUntil(t, e, func() bool {
		_, open := d.SavedLayout()
		return open
	})
	paneTab := focusedTab(t, e)
	pane, ok := paneTab.Handler().(*diffview.Pane)
	require.True(t, ok, "the review focuses its pane")
	settleUntil(t, e, func() bool {
		return pane.Session().Files()[0].State == diffview.FileLoaded
	})
	return paneTab, pane
}

// testEditor opens the editor of a workspace, which has modes or not.
type testEditor struct {
	open  func(root workspaceapi.URI, r text.WorkspaceCommandRegistry) text.Editor
	modal bool
}

var (
	emacsEditor = testEditor{open: func(root workspaceapi.URI, r text.WorkspaceCommandRegistry) text.Editor {
		return emacs.Editor(emacs.WithWorkspaceCommandRegistry(root, r))
	}}
	viEditor = testEditor{modal: true, open: func(root workspaceapi.URI, r text.WorkspaceCommandRegistry) text.Editor {
		return vi.Editor(vi.WithWorkspaceCommandRegistry(root, r))
	}}
)

func TestDiffviewJumpsToCodeAndComesBack(t *testing.T) {
	tests := []struct {
		name            string
		editor          testEditor
		down, up, right term.Event
	}{
		{name: "emacs", editor: emacsEditor,
			down: key(term.KeyArrowDown), up: key(term.KeyArrowUp), right: key(term.KeyArrowRight)},
		{name: "vi", editor: viEditor, down: char('j'), up: char('k'), right: char('l')},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, d := newDiffviewEx(t, tt.editor)
			root, err := workspaceapi.ParseURI("file:///")
			require.NoError(t, err)
			apibrowser := newBrowserAdapter(e.Browser())
			e.cursorHistory, err = idecursor.WithHistory(e.Editor(), storagestub.NewInMemoryService(),
				apibrowser, apibrowser, e.comp.TabLocation, e.workspace,
				nil, nil, root, e.sched)
			require.NoError(t, err)
			var probed textapi.Command
			var probeErr error
			require.NoError(t, e.comp.SubscribeCommand(textapi.CommandManual{Name: "probe"},
				text.FuncCommandHandler(func(ctx context.Context, cmd textapi.Command) error {
					probed, probeErr = cmd, text.LocationError(ctx)
					return nil
				}, nil)))

			// the working tree file the review shows, open behind the
			// file the review covers
			file, err := workspaceapi.ParseURI("file:///a.go")
			require.NoError(t, err)
			_, err = e.editFileURI(file, e.invokeWindow(), false)
			require.NoError(t, err)
			fileEd, err := e.Editor().Editor(file)
			require.NoError(t, err)
			fileEd.CellEditor().Edit(context.Background(), term.Coordinates{}, term.Coordinates{},
				"func f() {\n\treturn new\n}\n")
			start, err := workspaceapi.ParseURI("file:///main.go")
			require.NoError(t, err)
			_, err = e.editFileURI(start, e.invokeWindow(), false)
			require.NoError(t, err)
			paneTab, pane := openDiffview(t, e, d)

			require.NoError(t, e.dispatchCommand("diffview", "next", "hunk"))
			e.flushScheduled()
			for _, ev := range []term.Event{tt.down, tt.right} {
				_, handled := e.Handle(ev)
				require.True(t, handled)
			}
			require.NoError(t, e.dispatchCommand("probe"))
			require.NoError(t, probeErr)
			assert.Equal(t, "file:///a.go", probed.URI.String(), "commands act on the file")
			assert.Equal(t, term.Coordinates{X: 1, Y: 1}, probed.Cursor.Content,
				"commands act on the line of the added line, past its tab")

			_, handled := e.Handle(tt.up)
			require.True(t, handled)
			require.NoError(t, e.dispatchCommand("probe"))
			assert.EqualError(t, probeErr, diffview.ErrDeletedLine.Error())
			assert.Equal(t, "", probed.URI.String())
			_, handled = e.Handle(tt.down)
			require.True(t, handled)

			// the jump lsp definition makes, in the window of the pane
			target, err := workspaceapi.ParseURI("file:///b.go")
			require.NoError(t, err)
			_, err = e.editFileURI(target, e.invokeWindow(), false)
			require.NoError(t, err)
			require.Equal(t, target.String(), focusedTab(t, e).URI().String())
			_, stillOpen := e.comp.Resource(pane.URI())
			require.True(t, stillOpen, "the review stays open")

			require.NoError(t, e.dispatchCommand("cursorhistory", "prev"))
			e.flushScheduled()
			back := focusedTab(t, e)
			assert.Equal(t, "file:///a.go", back.URI().String(), "the jump comes back to the file")
			ed, ok := back.Handler().(text.Handler)
			require.True(t, ok, "in an editor")
			assert.Equal(t, term.Coordinates{X: 1, Y: 1}, ed.CursorAtScroll(), "at the line the jump left")

			e.comp.Browser().Focus().SetContent(paneTab)
			require.NoError(t, e.dispatchCommand("diffview", "close"))
			e.flushScheduled()
			assert.Equal(t, start.String(), focusedTab(t, e).URI().String(), "closing restores the layout")
		})
	}
}

// definitionLSP answers every definition with b.go, recording what it
// was asked.
type definitionLSP struct {
	semanticapi.LSP
	mu    sync.Mutex
	asked []semanticapi.DefinitionParams
}

func (l *definitionLSP) Definition(
	_ context.Context, p semanticapi.DefinitionParams,
) (semanticapi.LocationResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asked = append(l.asked, p)
	return semanticapi.LocationResult{Locations: []semanticapi.Location{{URI: "file:///b.go"}}}, nil
}

func (l *definitionLSP) DocumentHighlight(
	context.Context, semanticapi.DocumentHighlightParams,
) ([]semanticapi.DocumentHighlight, error) {
	return nil, nil
}

func (l *definitionLSP) SignatureHelp(
	context.Context, semanticapi.SignatureHelpParams,
) (*semanticapi.SignatureHelp, error) {
	return nil, nil
}

func (l *definitionLSP) ReferenceLocations(
	context.Context, semanticapi.ReferenceParams,
) ([]semanticapi.Location, bool, error) {
	return nil, false, nil
}

func (l *definitionLSP) params() []semanticapi.DefinitionParams {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.asked)
}

// paneOf returns the window of e showing the pane of side.
func paneOf(t *testing.T, e testEx, side diffview.Side) (browser.Window, *diffview.Pane) {
	t.Helper()
	var win browser.Window
	var pane *diffview.Pane
	e.comp.Browser().IterateWindows(func(w browser.Window) {
		content, err := w.Content()
		if err != nil {
			return
		}
		if tab, ok := content.(*browser.Tab); ok {
			if p, ok := tab.Handler().(*diffview.Pane); ok && p.Side() == side {
				win, pane = w, p
			}
		}
	})
	require.NotNil(t, pane, "a window shows the pane of side %d", side)
	return win, pane
}

func TestDiffviewRunsLSPCommandsOnTheFileUnderTheCursor(t *testing.T) {
	tests := []struct {
		name string
		view string
		side diffview.Side
		keys string
		want semanticapi.Position
	}{
		{name: "the added line of a unified view", view: "unified", side: diffview.SideUnified,
			keys: "jjjl", want: semanticapi.Position{Line: 1, Character: 1}},
		{name: "the added line of a split view", view: "split", side: diffview.SideNew,
			keys: "jjl", want: semanticapi.Position{Line: 1, Character: 1}},
		{name: "a line the old side of a split view keeps", view: "split", side: diffview.SideOld,
			keys: "jl", want: semanticapi.Position{Line: 0, Character: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, d := newDiffviewEx(t, viEditor)
			root, err := workspaceapi.ParseURI("file:///")
			require.NoError(t, err)
			lsp := &definitionLSP{}
			apibrowser := newBrowserAdapter(e.Browser())
			cfg := lspcmd.DefaultConfig()
			cfg.RootURI = root
			cfg.ScheduleNextTick = e.sched
			h, err := lspcmd.AllHandler(lsp, newEditorAdapter(e.Editor()),
				apibrowser, apibrowser, apibrowser, apibrowser, e.workspace, nil, cfg)
			require.NoError(t, err)
			require.NoError(t, e.comp.SubscribeCommand(lspcmd.Manual(),
				text.FuncCommandHandler(h.HandleCommand, nil)))

			openDiffview(t, e, d)
			require.NoError(t, e.dispatchCommand("diffview", "view", tt.view))
			e.flushScheduled()
			win, pane := paneOf(t, e, tt.side)
			e.comp.Browser().SetFocus(win)
			for _, ch := range "gg" + tt.keys {
				_, handled := e.Handle(char(ch))
				require.True(t, handled)
			}
			e.flushScheduled()

			require.NoError(t, e.dispatchCommand("lsp", "definition"))
			settleUntil(t, e, func() bool {
				return len(lsp.params()) == 1 && focusedTab(t, e).URI().String() == "file:///b.go"
			})
			asked := lsp.params()[0]
			assert.Equal(t, "file:///a.go", asked.TextDocument.URI, "the file under the cursor")
			assert.Equal(t, tt.want, asked.Position, "the line and column under the cursor")
			_, open := e.comp.Resource(pane.URI())
			assert.True(t, open, "the jump keeps the review open")
		})
	}
}

// fileEventRecorder records the type and URI of the events on files it
// handles.
type fileEventRecorder struct{ events []string }

func (r *fileEventRecorder) Handle(_ context.Context, ev textapi.Event) bool {
	if ev.URI.Scheme() == "file" {
		r.events = append(r.events, fmt.Sprintf("%d %s", ev.Type, ev.URI))
	}
	return false
}

func TestDiffviewPrimesTheLanguagesOfTheChanges(t *testing.T) {
	e, d := newDiffviewEx(t, viEditor)
	root, err := workspaceapi.ParseURI("file:///")
	require.NoError(t, err)
	apibrowser := newBrowserAdapter(e.Browser())
	e.cursorHistory, err = idecursor.WithHistory(e.Editor(), storagestub.NewInMemoryService(),
		apibrowser, apibrowser, e.comp.TabLocation, e.workspace,
		nil, nil, root, e.sched)
	require.NoError(t, err)
	rec := &fileEventRecorder{}
	require.NoError(t, e.comp.SubscribeEvents(
		[]textapi.EventType{textapi.EventTypeOpen, textapi.EventTypeClose}, rec))

	openDiffview(t, e, d)
	file := "file:///a.go"
	assert.Equal(t, []string{
		fmt.Sprintf("%d %s", textapi.EventTypeOpen, file),
		fmt.Sprintf("%d %s", textapi.EventTypeClose, file),
	}, rec.events, "the changed file opens and closes out of sight")
	_ = e.dispatchCommand("cursorhistory", "prev")
	e.flushScheduled()
	assert.NotEqual(t, file, focusedTab(t, e).URI().String(), "no jump to the file it opened")

	uri, err := workspaceapi.ParseURI(file)
	require.NoError(t, err)
	_, err = e.editFileURI(uri, e.invokeWindow(), false)
	require.NoError(t, err, "the file still opens in an editor")
}

func TestDiffviewReviewsRun(t *testing.T) {
	tests := []struct {
		name string
		// sched stands for the UI goroutine: it runs fn now, holds it in
		// held for later, or refuses it.
		sched   func(fn func(), held *[]func()) bool
		ctxDone bool
		wantErr error
		wantRan bool
	}{
		{
			name:    "on the UI goroutine",
			sched:   func(fn func(), _ *[]func()) bool { fn(); return true },
			wantRan: true,
		},
		{
			name:    "in a workspace that closed",
			sched:   func(func(), *[]func()) bool { return false },
			wantErr: errWorkspaceClosed,
		},
		{
			name: "once the caller gave up",
			sched: func(fn func(), held *[]func()) bool {
				*held = append(*held, fn)
				return true
			},
			ctxDone: true,
			wantErr: context.Canceled,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var held []func()
			r := diffviewReviews{sched: func(fn func()) bool { return tt.sched(fn, &held) }}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.ctxDone {
				cancel()
			}
			ran := false
			err := r.run(ctx, func() { ran = true })
			for _, fn := range held {
				fn()
			}
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.wantRan, ran)
		})
	}
}

func TestDiffviewReviewsReadTheOpenReview(t *testing.T) {
	e, d := newDiffviewEx(t, viEditor)
	var scheduled atomic.Int32
	reviews := diffviewReviews{d: d, sched: func(fn func()) bool {
		scheduled.Add(1)
		return e.sched(fn)
	}}
	// call runs fn off the UI goroutine, as the server of the reviews
	// does, while the test runs what it schedules.
	call := func(fn func()) {
		t.Helper()
		done := make(chan struct{})
		go debug.CapturePanicReport(func() {
			defer close(done)
			fn()
		})
		settleUntil(t, e, func() bool {
			select {
			case <-done:
				return true
			default:
				return false
			}
		})
	}
	current := func() (diffapi.Review, bool) {
		t.Helper()
		var (
			rev diffapi.Review
			ok  bool
			err error
		)
		call(func() { rev, ok, err = reviews.Current(context.Background()) })
		require.NoError(t, err)
		return rev, ok
	}

	_, ok := current()
	assert.False(t, ok, "no review is open")
	var events []diffapi.EventType
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var err error
	call(func() {
		err = reviews.Subscribe(ctx, func(ev diffapi.Event) { events = append(events, ev.Type) })
	})
	require.NoError(t, err)

	openDiffview(t, e, d)
	rev, ok := current()
	require.True(t, ok)
	assert.Equal(t, "file:///", rev.Root.String())
	assert.Equal(t, "abc123", rev.Base)
	assert.Equal(t, []diffapi.EventType{diffapi.EventOpen}, events)

	before := scheduled.Load()
	cancel()
	settleUntil(t, e, func() bool { return scheduled.Load() > before })
	require.NoError(t, e.dispatchCommand("diffview", "close"))
	settleUntil(t, e, func() bool {
		_, open := d.SavedLayout()
		return !open
	})
	assert.Equal(t, []diffapi.EventType{diffapi.EventOpen}, events, "a cancelled subscription hears nothing")
}

func TestDiffviewPanesMoveWithTheMotionsOfVi(t *testing.T) {
	e, d := newDiffviewEx(t, viEditor)
	_, pane := openDiffview(t, e, d)
	last := len(pane.Session().Rows()) - 1
	require.Positive(t, last)

	for _, step := range []struct {
		keys string
		row  int
	}{
		{keys: "G", row: last},
		{keys: "gg", row: 0},
		{keys: "2j", row: 2},
		{keys: "k", row: 1},
		{keys: "zoj", row: 2},
		{keys: "fo", row: 2},
		{keys: `"qk`, row: 1},
	} {
		for _, ch := range step.keys {
			e.Handle(char(ch))
		}
		e.flushScheduled()
		row, _ := pane.Session().Cursor()
		assert.Equal(t, step.row, row, step.keys)
		assert.Equal(t, step.row, pane.Editor().CursorAtScroll().Y, step.keys)
		assert.True(t, pane.Editor().IsNormalMode(), "%s leaves the editor ready for a command", step.keys)
	}
	_, open := d.SavedLayout()
	assert.True(t, open, "q named a register rather than closing the review")
}

func TestDiffviewFoldsFilesWithTheFoldKeysOfVi(t *testing.T) {
	e, d := newDiffviewEx(t, viEditor)
	_, pane := openDiffview(t, e, d)
	s := pane.Session()
	folded := func() bool { return s.Files()[0].Collapsed }

	for _, step := range []struct {
		keys   string
		folded bool
	}{
		{keys: "ggzc", folded: true},
		{keys: "zo", folded: false},
		{keys: "zM", folded: true},
		{keys: "zO", folded: false},
	} {
		for _, ch := range step.keys {
			e.Handle(char(ch))
		}
		e.flushScheduled()
		assert.Equal(t, step.folded, folded(), step.keys)
		assert.True(t, pane.Editor().IsNormalMode(), "%s leaves the editor ready for a command", step.keys)
	}
	e.Handle(char('j'))
	e.flushScheduled()
	assert.Equal(t, 1, pane.Editor().CursorAtScroll().Y, "j moves the cursor after zO")
}

// hoverEverywhere moves the pointer across the whole screen of e.
func hoverEverywhere(e testEx, width, height int) {
	for y := 0; y < height; y += 2 {
		for x := 0; x < width; x += 5 {
			e.Handle(term.Event{Type: term.EventMouse, MouseX: x, MouseY: y})
		}
	}
}

func TestDiffviewPointerSurvivesLayoutChanges(t *testing.T) {
	const width, height = 120, 40
	steps := []struct {
		name    string
		command []string
	}{
		{name: "split view", command: []string{"view", "split"}},
		{name: "unified view", command: []string{"view", "unified"}},
		{name: "close", command: []string{"close"}},
		{name: "reopen", command: nil},
		{name: "close again", command: []string{"close"}},
	}
	e := newExForTesting(t, emacs.Editor())
	t.Cleanup(func() { _ = e.Close() })
	e.Resize(width, height)
	d := installDiffview(t, e, emacs.Editor(), idediff.DefaultConfig())
	require.NoError(t, e.dispatchCommand("diffview"))
	settleUntil(t, e, func() bool {
		_, open := d.SavedLayout()
		return open
	})

	for _, step := range steps {
		hoverEverywhere(e, width, height)
		require.NoError(t, e.dispatchCommand("diffview", step.command...), step.name)
		e.flushScheduled()
		require.NotPanics(t, func() { hoverEverywhere(e, width, height) }, step.name)
	}
}

func TestDiffviewSavesWithTheWriteCommand(t *testing.T) {
	tests := []struct {
		name    string
		command string
		editor  testEditor
		// insert are the keys that start a comment in the pane.
		insert []term.Event
	}{
		{name: "vi", command: "write", editor: viEditor, insert: []term.Event{char('i')}},
		{name: "vi, forced", command: "write!", editor: viEditor, insert: []term.Event{char('i')}},
		{name: "vi, and quit", command: "writequit", editor: viEditor, insert: []term.Event{char('i')}},
		{name: "emacs", command: "write", editor: emacsEditor, insert: []term.Event{char('c')}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, d := newDiffviewEx(t, tt.editor)
			paneTab, pane := openDiffview(t, e, d)
			require.NoError(t, e.dispatchCommand("diffview", "next", "hunk"))
			e.flushScheduled()
			for _, ev := range append(tt.insert, char('W'), char('h'), char('y'), char('?')) {
				e.Handle(ev)
				e.flushScheduled()
			}
			require.True(t, e.comp.Browser().Focus().IsFloating(), "they open a composer")

			require.NoError(t, e.dispatchCommand(tt.command))
			e.flushScheduled()
			assert.Same(t, paneTab, focusedTab(t, e), "saving the comment closes its composer")
			comments := pane.Session().Comments()
			require.Len(t, comments, 1)
			assert.Equal(t, "Why?", comments[0].Body)
			assert.False(t, e.comp.Browser().Prompting())

			require.NoError(t, e.dispatchCommand(tt.command))
			settleUntil(t, e, func() bool { return e.comp.Browser().Prompting() })
			_, open := d.SavedLayout()
			assert.True(t, open, "saving the pane asks to submit the review")
			assert.False(t, e.exit, "and Rune stays open")
		})
	}
}

func TestDiffviewCommentsWithTheKeysOfVi(t *testing.T) {
	tests := []struct {
		name  string
		keys  string
		start diffview.Position
		quote []string
	}{
		{name: "the line under the cursor", keys: "ggjjjc",
			start: diffview.Position{Side: diffview.SideNew, Line: 1}, quote: []string{"+\treturn new"}},
		{name: "the selected lines", keys: "ggjjVjc",
			start: diffview.Position{Side: diffview.SideOld, Line: 1}, quote: []string{"-\treturn old", "+\treturn new"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, d := newDiffviewEx(t, viEditor)
			paneTab, pane := openDiffview(t, e, d)
			type keys = []term.Event
			send := func(evs keys) {
				for _, ev := range evs {
					e.Handle(ev)
					e.flushScheduled()
				}
			}
			var evs keys
			for _, ch := range tt.keys {
				evs = append(evs, char(ch))
			}
			send(evs)
			require.True(t, e.comp.Browser().Focus().IsFloating(), "the composer takes the focus")

			send(keys{char('i'), char('W'), char('h'), char('y'), char('?'), key(term.KeyEsc)})
			require.True(t, e.comp.Browser().Focus().IsFloating(), "esc leaves the insert mode of vi")
			send(keys{{Type: term.EventKey, Ch: 'w', Mod: term.ModCtrl}})

			assert.Same(t, paneTab, focusedTab(t, e), "the pane takes the focus back")
			comments := pane.Session().Comments()
			require.Len(t, comments, 1)
			assert.Equal(t, "Why?", comments[0].Body)
			assert.Equal(t, "a.go", comments[0].Path)
			assert.Equal(t, tt.start, comments[0].Start)
			assert.Equal(t, diffview.Position{Side: diffview.SideNew, Line: 1}, comments[0].End)
			assert.Equal(t, tt.quote, comments[0].Quote)
		})
	}
}
