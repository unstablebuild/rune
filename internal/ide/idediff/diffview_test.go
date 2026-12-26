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

package idediff

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/imageuri/imageuritest"
	thandler "unstable.build/rune/internal/handler"
	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/emacs"
	"unstable.build/rune/internal/text/helix"
	"unstable.build/rune/internal/text/standard"
	"unstable.build/rune/internal/text/vi"
)

type nopHandler struct{}

func (nopHandler) Resize(int, int)                {}
func (nopHandler) Draw(term.Writer)               {}
func (nopHandler) Handle(term.Event) (bool, bool) { return false, false }
func (nopHandler) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	return term.Coordinates{}, 0, false
}
func (nopHandler) Selection() (string, bool) { return "", false }
func (nopHandler) Close() error              { return nil }

type testHost struct {
	b   *browser.Component
	api *testBrowser
	cfg Config

	editor text.Editor

	mu     sync.Mutex
	queue  []func()
	notes  []string
	events []textapi.EventHandler
	// progress holds the progress notifications shown, of which
	// progressDone are done.
	progress     []string
	progressDone int
	// shown are the URIs Show showed, opened those Open opened.
	shown   []string
	opened  []string
	texts   []string
	prompts []prompt
	// loading are the messages of what the host shows loads.
	loading []string
}

// prompt is a prompt a review asked.
type prompt struct {
	cfg browserapi.PromptConfig
	h   handler.PromptHandler
}

func (h *testHost) Prompt(cfg browserapi.PromptConfig, ph handler.PromptHandler) (browserapi.Window, error) {
	h.prompts = append(h.prompts, prompt{cfg: cfg, h: ph})
	return nil, nil
}

// answer picks option of the last prompt, with answers to its fields,
// as a Prompt does, and closes it.
func (h *testHost) answer(t *testing.T, option string, answers ...string) {
	t.Helper()
	require.NotEmpty(t, h.prompts, "a prompt is open")
	p := h.prompts[len(h.prompts)-1]
	h.prompts = h.prompts[:len(h.prompts)-1]
	if option != "" {
		idx := slices.Index(p.cfg.Options, option)
		require.GreaterOrEqual(t, idx, 0, "%q is an option of %v", option, p.cfg.Options)
		if ah, ok := p.h.(handler.AnswerHandler); ok {
			if answers == nil && len(p.cfg.Fields) > 0 {
				for _, f := range p.cfg.Fields {
					answers = append(answers, f.Answer)
				}
			}
			ah.OnAnswer(idx, option, answers)
		} else {
			p.h.OnSelect(idx, option)
		}
	}
	require.NoError(t, p.h.OnClose())
	h.settle(t, func() bool { return true })
}

func newTestHost(cfg Config, opts ...func(*browser.Config)) *testHost {
	bcfg := browser.DefaultConfig()
	bcfg.Frame = false
	bcfg.FrameUnion = false
	bcfg.Dim = false
	bcfg.TabBarHeight = 1
	for _, opt := range opts {
		opt(&bcfg)
	}
	h := &testHost{b: browser.NewComponent(bcfg), cfg: cfg, editor: vi.Editor()}
	// as the workspace's host does, from its prompts
	h.cfg.ButtonImages = h.b.ButtonImages
	h.api = &testBrowser{c: h.b, host: h, owned: map[string]browserapi.Handler{}}
	h.b.Subscribe(focusEvents{h})
	return h
}

func (h *testHost) Browser() Browser              { return h.api }
func (h *testHost) Prompter() browserapi.Prompter { return h }

func (h *testHost) SubscribeEvents(_ []textapi.EventType, sub textapi.EventHandler) error {
	h.events = append(h.events, sub)
	return nil
}

// dispatch tells the subscribers of h of ev, as the workspace does.
func (h *testHost) dispatch(ev textapi.Event) {
	for _, sub := range h.events {
		sub.Handle(context.Background(), ev)
	}
}

func (h *testHost) Sched(fn func()) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.queue = append(h.queue, fn)
	return true
}

func (h *testHost) Parser() syntaxapi.Parser      { return nil }
func (h *testHost) Config() Config                { return h.cfg }
func (h *testHost) Clipboard() clipboard.Register { return (*testClipboard)(h) }

func (h *testHost) Edit(uri workspaceapi.URI, buf *cell.Buffer) (text.Handler, error) {
	return h.editor.Edit(text.WithoutAutoCenter(context.Background()), uri, buf, true, false)
}

func (h *testHost) Composer() text.Editor { return h.editor }

func (h *testHost) Loading(msg string) func() {
	h.loading = append(h.loading, msg)
	return func() {
		i := slices.Index(h.loading, msg)
		h.loading = slices.Delete(h.loading, i, i+1)
	}
}

func (h *testHost) Opened(uri workspaceapi.URI) bool {
	_, ok := h.b.Tab(uri)
	return ok
}

// testClipboard records the texts copied to it in texts.
type testClipboard testHost

func (c *testClipboard) Copy(_ string, data clipboard.Data) error {
	c.texts = append(c.texts, data.Text)
	return nil
}

func (c *testClipboard) Paste(string) (clipboard.Data, error) { return clipboard.Data{}, nil }

// focusEvents tells the subscribers of the host that a tab takes the
// focus, as the workspace does.
type focusEvents struct{ h *testHost }

func (f focusEvents) OnFocus(_, focus thandler.Window) {
	w, ok := f.h.b.Window(focus.ID())
	if !ok {
		return
	}
	if content, err := w.Content(); err == nil {
		if tab, ok := content.(*browser.Tab); ok {
			f.h.dispatch(textapi.Event{Type: textapi.EventTypeFocus, URI: tab.URI()})
		}
	}
}

// testBrowser is c as an extension sees it, as the workspace serves it:
// a tab is shown by its URI, and CloseTab closes those Tab and Open
// created only.
type testBrowser struct {
	c     *browser.Component
	host  *testHost
	owned map[string]browserapi.Handler
	// focuses counts the calls of SetFocus.
	focuses int
}

var _ Browser = (*testBrowser)(nil)

func (b *testBrowser) window(w browserapi.Window) (browser.Window, error) {
	if w == nil {
		return nil, errors.New("no window")
	}
	bw, ok := b.c.Window(w.WindowID())
	if !ok || bw.Closed() {
		return nil, fmt.Errorf("window %d not found", w.WindowID())
	}
	return bw, nil
}

func (b *testBrowser) live(h browserapi.Handler) (browserapi.Handler, error) {
	t, ok := h.(*browser.Tab)
	if !ok {
		return h, nil
	}
	live, ok := b.c.Tab(t.URI())
	if !ok {
		return nil, fmt.Errorf("tab %s is closed", t.URI())
	}
	return live, nil
}

func (b *testBrowser) Focus() (browserapi.Window, error) { return b.c.Focus(), nil }

func (b *testBrowser) Split(o browserapi.Orientation, w browserapi.Window, h browserapi.Handler) (browserapi.Window, error) {
	bw, err := b.window(w)
	if err != nil {
		return nil, err
	}
	if h, err = b.live(h); err != nil {
		return nil, err
	}
	win, ok := b.c.Split(o, bw, h)
	if !ok {
		return nil, errors.New("cannot split")
	}
	return win, nil
}

func (b *testBrowser) Floating(h browserapi.Floating, cfg browserapi.FloatingConfig) (browserapi.Window, error) {
	return b.c.Floating(h, cfg), nil
}

func (b *testBrowser) Bar(cfg browserapi.BarConfig, h tui.Handler) error {
	b.c.Bar(cfg, h)
	return nil
}

func (b *testBrowser) Tab(uri workspaceapi.URI, icon rune, name string, h browserapi.Handler) (browserapi.Handler, error) {
	if t, ok := b.c.Tab(uri); ok {
		return t, nil
	}
	t := b.c.NewTab(uri, icon, name, h, nil)
	b.owned[uri.String()] = t
	return t, nil
}

func (b *testBrowser) SetWindowContent(w browserapi.Window, h browserapi.Handler) error {
	bw, err := b.window(w)
	if err != nil {
		return err
	}
	if h, err = b.live(h); err != nil {
		return err
	}
	return bw.SetContent(h)
}

func (b *testBrowser) CloseWindow(w browserapi.Window) error {
	bw, err := b.window(w)
	if err != nil {
		return err
	}
	return bw.Close()
}

func (b *testBrowser) SetTabStatus(workspaceapi.URI, browserapi.TabStatus) error { return nil }

func (b *testBrowser) Layout() (browser.Layout, error) { return b.c.Layout(), nil }

func (b *testBrowser) SetFocus(w browserapi.Window) error {
	b.focuses++
	bw, err := b.window(w)
	if err != nil {
		return err
	}
	b.c.SetFocus(bw)
	return nil
}

func (b *testBrowser) SetWindowSize(w browserapi.Window, width, height int) error {
	bw, err := b.window(w)
	if err != nil {
		return err
	}
	if !b.c.SetWindowSize(bw, width, height) {
		return errors.New("cannot size the window")
	}
	return nil
}

func (b *testBrowser) CloseTab(uri workspaceapi.URI) error {
	t, ok := b.c.Tab(uri)
	if owned, mine := b.owned[uri.String()]; !ok || !mine || owned != t {
		return browser.ErrNotOwner
	}
	delete(b.owned, uri.String())
	b.c.RemoveTab(t)
	return nil
}

func (b *testBrowser) OnWindowClose(fn func(browserapi.Handler)) func() {
	return b.c.SubscribeWindowClose(fn)
}

func (b *testBrowser) Interrupt(context.Context) error { return nil }
func (b *testBrowser) PublishEventNone() error         { return nil }

func (b *testBrowser) Open(uri workspaceapi.URI) (browserapi.Handler, error) {
	b.host.opened = append(b.host.opened, uri.String())
	if t, ok := b.c.Tab(uri); ok {
		return t, nil
	}
	t := b.c.NewTab(uri, 'o', uri.Name(), nopHandler{}, nil)
	b.owned[uri.String()] = t
	return t, nil
}

func (b *testBrowser) Show(uri workspaceapi.URI) error {
	b.host.shown = append(b.host.shown, uri.String())
	return nil
}

func (b *testBrowser) Notify(_ browserapi.NotificationLevel, format string, args ...any) (string, error) {
	b.host.notes = append(b.host.notes, fmt.Sprintf(format, args...))
	return strconv.Itoa(len(b.host.notes)), nil
}

func (b *testBrowser) NotifyOnce(level browserapi.NotificationLevel, format string, args ...any) (string, error) {
	return b.Notify(level, format, args...)
}

func (b *testBrowser) UpdateNotificationProgress(id, _ string, progress, total int64) error {
	i, err := strconv.Atoi(id)
	if err != nil {
		return err
	}
	switch {
	case progress == 0:
		b.host.progress = append(b.host.progress, b.host.notes[i-1])
		b.host.notes = slices.Delete(b.host.notes, i-1, i)
	case progress == total:
		b.host.progressDone++
	}
	return nil
}

func (b *testBrowser) Close() error { return nil }

// closed reports whether the window w had closed.
func (h *testHost) closed(w browserapi.Window) bool {
	bw, ok := h.b.Window(w.WindowID())
	return !ok || bw.Closed()
}

// win returns the window of the browser of h with the ID of w.
func (h *testHost) win(w browserapi.Window) browser.Window {
	bw, _ := h.b.Window(w.WindowID())
	return bw
}

// settle runs what is scheduled on the UI goroutine until done holds.
func (h *testHost) settle(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		queue := h.queue
		h.queue = nil
		h.mu.Unlock()
		for _, fn := range queue {
			fn()
		}
		if len(queue) == 0 && done() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the review")
		}
		time.Sleep(time.Millisecond)
	}
}

type nopEditor struct{}

func (nopEditor) SubscribeCommand(textapi.CommandManual, text.CommandHandler) error { return nil }

type fakeRevisions struct {
	vctrl.Service
	files    []vctrl.FileChange
	diffs    map[string]string
	contents map[string]string
}

func (f *fakeRevisions) RepoRoot(context.Context) (string, error) { return "/repo", nil }

func (f *fakeRevisions) ParseRange(_ context.Context, spec string) (vctrl.Range, error) {
	switch spec {
	case "":
		return vctrl.Range{Base: "abc123", BaseName: "HEAD", HeadCheckedOut: true}, nil
	case "main":
		return vctrl.Range{Base: "def456", BaseName: "main", HeadCheckedOut: true}, nil
	}
	return vctrl.Range{}, fmt.Errorf("unknown revision %q", spec)
}

func (f *fakeRevisions) MergeBase(context.Context, string, string) (string, error) {
	return "abc123", nil
}

func (f *fakeRevisions) ChangedFiles(context.Context, vctrl.Range) ([]vctrl.FileChange, error) {
	return f.files, nil
}

func (f *fakeRevisions) RangeDiff(_ context.Context, _ vctrl.Range, c vctrl.FileChange) (vctrl.FileDiff, error) {
	diffs, err := vctrl.ParseGitDiff(f.diffs[c.Path()])
	if err != nil || len(diffs) == 0 {
		return vctrl.FileDiff{}, err
	}
	return diffs[0], nil
}

func (f *fakeRevisions) FileAt(_ context.Context, rev, path string) ([]byte, error) {
	content, ok := f.contents[rev+":"+path]
	if !ok {
		return nil, fmt.Errorf("%s:%s does not exist", rev, path)
	}
	return []byte(content), nil
}

func newFakeRevisions() *fakeRevisions {
	return &fakeRevisions{
		Service: vctrl.NopService(),
		files: []vctrl.FileChange{
			{OldPath: "a.go", NewPath: "a.go", Status: vctrl.ChangeModified, Adds: 1, Dels: 1, InWorktree: true},
			{OldPath: "", NewPath: "b.go", Status: vctrl.ChangeAdded, Adds: 1, InWorktree: true},
		},
		diffs: map[string]string{
			"a.go": "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -2 +2 @@\n-old\n+new\n",
			"b.go": "diff --git a/b.go b/b.go\n--- /dev/null\n+++ b/b.go\n@@ -0,0 +1 @@\n+package b\n",
		},
		contents: map[string]string{
			"abc123:a.go": "x\nold\ny\n",
			":a.go":       "x\nnew\ny\n",
			":b.go":       "package b\n",
		},
	}
}

// testFile opens a tab for path in the window win.
func testFile(t *testing.T, b *browser.Component, win browser.Window, path string) *browser.Tab {
	t.Helper()
	uri, err := workspaceapi.ParseURI("file:///repo/" + path)
	require.NoError(t, err)
	tab := b.NewTab(uri, 'o', path, nopHandler{}, nil)
	require.NoError(t, win.SetContent(tab))
	return tab
}

// shape describes the tiles of b by the tabs their windows show.
func shape(b *browser.Component) string {
	var walk func(l tcomponent.TileLayout) string
	walk = func(l tcomponent.TileLayout) string {
		if len(l.Children) == 0 {
			w, ok := b.Window(l.WindowID)
			if !ok {
				return "?"
			}
			content, err := w.Content()
			if err != nil {
				return "?"
			}
			if tab, ok := content.(*browser.Tab); ok {
				return tab.URI().String()
			}
			return fmt.Sprintf("%T", content)
		}
		parts := make([]string, len(l.Children))
		for i, c := range l.Children {
			parts[i] = walk(c)
		}
		return fmt.Sprintf("%d(%s)", l.Split, strings.Join(parts, ", "))
	}
	return walk(b.TileLayout())
}

// openReview opens a review of spec with two files open side by side,
// b.go in focus, and returns the review.
func openReview(t *testing.T, cfg Config, spec string, opts ...func(*browser.Config)) (*Diffview, *testHost) {
	t.Helper()
	host := newTestHost(cfg, opts...)
	b := host.b
	testFile(t, b, b.Focus(), "a.go")
	right, ok := b.Split(browserapi.OrientationRight, b.Focus(), nopHandler{})
	require.True(t, ok)
	testFile(t, b, right, "b.go")
	b.SetFocus(right)
	b.Resize(120, 40)

	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	d, err := New(host, root, newFakeRevisions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{
		Name: commandName, Args: strings.Fields("open " + spec),
	}))
	host.settle(t, func() bool { return !d.opening })
	return d, host
}

func TestOpenLaysOutTheReview(t *testing.T) {
	tests := []struct {
		name  string
		view  diffview.View
		panes []string
	}{
		{name: "unified", view: diffview.ViewUnified, panes: []string{"unified"}},
		{name: "split", view: diffview.ViewSplit, panes: []string{"old", "new"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Options.View = tt.view
			d, host := openReview(t, cfg, "")
			r := d.cur
			require.NotNil(t, r)
			b := host.b
			b.Draw(term.NewStringWriter(120, 40))

			require.Len(t, r.panes, len(tt.panes))
			for i, side := range tt.panes {
				assert.Equal(t, side, r.panes[i].Side().String())
				assert.NotNil(t, d.paneWindow(d.layoutNow(), r, i), "pane %s is shown", side)
				assert.Contains(t, r.panes[i].URI().String(), "pane="+side)
			}
			require.NotNil(t, r.treeWin)
			assert.Equal(t, cfg.TreeWidth, host.win(r.treeWin).Width())
			require.NotNil(t, r.tbWin)
			assert.Equal(t, 1, host.win(r.tbWin).Height())
			assert.Equal(t, 120, host.win(r.tbWin).Width(), "the toolbar spans the screen")

			content, err := b.Focus().Content()
			require.NoError(t, err)
			assert.Same(t, r.tabs[0], content, "the first pane takes the focus")
			for _, p := range r.panes {
				assert.True(t, strings.HasPrefix(p.Editor().Resource().String(), "memory:///diffview/pane/"),
					"the pane is an editor over its rows")
			}
			assert.True(t, strings.HasPrefix(r.tree.Editor().Resource().String(), "memory:///diffview/tree/"),
				"so is the tree")

			host.settle(t, func() bool {
				for _, f := range r.Files() {
					if f.State != diffview.FileLoaded {
						return false
					}
				}
				return true
			})
		})
	}
}

func TestToolbarGetsTheRowsItAsksFor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "button.png")
	require.NoError(t, os.WriteFile(path, imageuritest.StatusBarLeftPNG, 0o600))
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	images := browser.PromptImages{
		Idle:   browser.PromptButtonImage{Left: uri, Middle: uri, Right: uri},
		Outset: component.ButtonOutset{Top: 1, Bottom: 1, Sides: 1},
	}
	tests := []struct {
		name    string
		frame   bool
		padding component.Padding
		images  browser.PromptImages
		// rows are the rows of the toolbar, and height those of its window.
		rows   int
		height int
	}{
		{name: "plain buttons", rows: 1, height: 1},
		{name: "plain buttons in a frame", frame: true, rows: 1, height: 3},
		{name: "buttons over images", images: images, rows: 3, height: 3},
		{
			name: "buttons over images that reach into the frame", frame: true, images: images,
			rows: 1, height: 3,
		},
		{
			name: "buttons over images that reach into a padded frame", frame: true,
			padding: component.Padding{Top: 1, Bottom: 1}, images: images, rows: 1, height: 5,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host := openReview(t, DefaultConfig(), "", func(c *browser.Config) {
				c.Frame = tt.frame
				c.WindowManagerConfig.FrameCharSet.Padding = tt.padding
				c.WindowManagerConfig.FocusFrameCharSet.Padding = tt.padding
				c.PromptConfig.Images = tt.images
				c.Interrupter = nopInterrupter{}
				c.WindowManagerConfig.FrameGraphicsImages = imageuri.NewCache(storagestub.NewInMemoryService())
			})
			t.Cleanup(func() { _ = host.b.Close() })
			r := d.cur
			require.NotNil(t, r)
			require.NotNil(t, r.tbWin)
			require.Equal(t, tt.rows, r.toolbar.Height())
			w := term.NewStringWriter(120, 40)
			host.b.Draw(w)
			require.NoError(t, w.Flush())

			_, rows := host.b.ContentSize(host.win(r.tbWin))
			assert.Equal(t, tt.rows, rows, "the window holds the toolbar")
			assert.Equal(t, tt.height, host.win(r.tbWin).Height(), "the window is no taller")
			screen := w.String()
			assert.Contains(t, screen, r.title)
			assert.Contains(t, screen, " Copy link ")
			assert.Contains(t, screen, " Settings ")
		})
	}
}

type nopInterrupter struct{}

func (nopInterrupter) Interrupt(context.Context) error { return nil }

func TestOpenWithoutChanges(t *testing.T) {
	host := newTestHost(DefaultConfig())
	testFile(t, host.b, host.b.Focus(), "a.go")
	before := shape(host.b)
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	revs := newFakeRevisions()
	revs.files = nil
	d, err := New(host, root, revs)
	require.NoError(t, err)
	require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{Name: commandName}))
	host.settle(t, func() bool { return !d.opening })

	assert.Nil(t, d.cur)
	assert.Equal(t, before, shape(host.b))
	assert.Equal(t, []string{"diffview: no changes in HEAD → working tree · repo"}, host.notes)
}

func TestOpenBadRange(t *testing.T) {
	host := newTestHost(DefaultConfig())
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	d, err := New(host, root, newFakeRevisions())
	require.NoError(t, err)
	require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{
		Name: commandName, Args: []string{"nope"},
	}))
	host.settle(t, func() bool { return !d.opening })
	assert.Nil(t, d.cur)
	assert.Equal(t, []string{`diffview: unknown revision "nope"`}, host.notes)
}

func TestViewSwapsThePanes(t *testing.T) {
	d, host := openReview(t, DefaultConfig(), "")
	r := d.cur
	unified := r.panes[0].URI()
	run := func(args string) {
		t.Helper()
		require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{
			Name: commandName, Args: strings.Fields(args),
		}))
	}
	sides := func() []string {
		var ret []string
		for i, p := range r.panes {
			if d.paneWindow(d.layoutNow(), r, i) != nil {
				ret = append(ret, p.Side().String())
			}
		}
		return ret
	}

	run("view split")
	assert.Equal(t, []string{"old", "new"}, sides())
	_, ok := host.b.Tab(unified)
	assert.False(t, ok, "the unified tab is gone")
	assert.Equal(t, diffview.ViewSplit, r.Options().View)
	assert.Same(t, r, d.cur, "swapping the panes keeps the review open")

	run("view toggle")
	assert.Equal(t, []string{"unified"}, sides())

	assert.Error(t, d.HandleCommand(context.Background(), textapi.Command{
		Name: commandName, Args: []string{"view", "sideways"},
	}))
}

// explorerHandler is a window that is no tab, which Show opens again
// from its URI, as the file explorer is.
type explorerHandler struct {
	nopHandler
	uri workspaceapi.URI
}

func (e explorerHandler) ReopenURI() workspaceapi.URI { return e.uri }

func TestCloseRestoresTheLayout(t *testing.T) {
	const (
		a = "file:///repo/a.go"
		b = "file:///repo/b.go"
		c = "file:///repo/c.go"
	)
	tests := []struct {
		name string
		// explorer puts the explorer left of the files.
		explorer bool
		// during runs while the review is open.
		during func(t *testing.T, host *testHost)
		want   string
		// wantFocus is the tab in focus after the review closed, and
		// wantShown what Show showed again.
		wantFocus string
		wantShown []string
	}{
		{
			name:      "every window comes back",
			want:      "0(" + a + ", 1(" + b + ", " + c + "))",
			wantFocus: b,
		},
		{
			name: "a window whose tab closed meanwhile is left out",
			during: func(t *testing.T, host *testHost) {
				uri, err := workspaceapi.ParseURI(b)
				require.NoError(t, err)
				tab, ok := host.b.Tab(uri)
				require.True(t, ok)
				require.True(t, host.b.RemoveTab(tab))
			},
			want: "0(" + a + ", " + c + ")",
		},
		{
			name: "the first window's tab closed meanwhile",
			during: func(t *testing.T, host *testHost) {
				uri, err := workspaceapi.ParseURI(a)
				require.NoError(t, err)
				tab, ok := host.b.Tab(uri)
				require.True(t, ok)
				require.True(t, host.b.RemoveTab(tab))
			},
			want:      "1(" + b + ", " + c + ")",
			wantFocus: b,
		},
		{
			name:      "the explorer is shown again from its URI",
			explorer:  true,
			want:      "0(" + a + ", 1(" + b + ", " + c + "))",
			wantFocus: b,
			wantShown: []string{"file:///repo"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := newTestHost(DefaultConfig())
			br := host.b
			testFile(t, br, br.Focus(), "a.go")
			right, ok := br.Split(browserapi.OrientationRight, br.Focus(), nopHandler{})
			require.True(t, ok)
			testFile(t, br, right, "b.go")
			below, ok := br.Split(browserapi.OrientationBottom, right, nopHandler{})
			require.True(t, ok)
			testFile(t, br, below, "c.go")
			root, err := workspaceapi.ParseURI("file:///repo")
			require.NoError(t, err)
			if tt.explorer {
				_, ok := br.SplitRoot(component.AlignmentLeft, explorerHandler{uri: root})
				require.True(t, ok)
			}
			br.SetFocus(right)

			d, err := New(host, root, newFakeRevisions())
			require.NoError(t, err)
			require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{Name: commandName}))
			host.settle(t, func() bool { return !d.opening })
			require.NotNil(t, d.cur)
			paneURI := d.cur.panes[0].URI()
			if tt.during != nil {
				tt.during(t, host)
			}

			require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{
				Name: commandName, Args: []string{"close"},
			}))
			assert.Nil(t, d.cur)
			assert.Equal(t, tt.want, shape(br))
			if tt.wantFocus != "" {
				content, err := br.Focus().Content()
				require.NoError(t, err)
				tab, ok := content.(*browser.Tab)
				require.True(t, ok, "a tab is in focus, not %T", content)
				assert.Equal(t, tt.wantFocus, tab.URI().String(),
					"the window in focus before the review is in focus again")
			}
			assert.Equal(t, tt.wantShown, host.shown)
			_, ok = br.Tab(paneURI)
			assert.False(t, ok, "the tabs of the review are gone")
			assert.ErrorIs(t, d.HandleCommand(context.Background(), textapi.Command{
				Name: commandName, Args: []string{"close"},
			}), errNoReview)
		})
	}
}

func TestClosingAPartClosesTheReview(t *testing.T) {
	type closer func(t *testing.T, d *Diffview, host *testHost, r *review)
	// tabs closes the tabs of the panes of r, by their index, as tabclose
	// does in a window that shows one.
	tabs := func(panes ...int) closer {
		return func(t *testing.T, _ *Diffview, host *testHost, r *review) {
			handles := slices.Clone(r.tabs)
			for _, i := range panes {
				require.True(t, host.b.RemoveTab(handles[i]))
			}
		}
	}
	pane := func(i int) func(*Diffview, *review) browserapi.Window {
		return func(d *Diffview, r *review) browserapi.Window { return d.paneWindow(d.layoutNow(), r, i) }
	}
	tree := func(_ *Diffview, r *review) browserapi.Window { return r.treeWin }
	toolbar := func(_ *Diffview, r *review) browserapi.Window { return r.tbWin }
	// window closes the window of a part, as windowclose does.
	window := func(of func(*Diffview, *review) browserapi.Window) closer {
		return func(t *testing.T, d *Diffview, host *testHost, r *review) {
			require.NoError(t, host.win(of(d, r)).Close())
		}
	}
	// content closes what the window of a part shows, as tabclose does.
	content := func(of func(*Diffview, *review) browserapi.Window) closer {
		return func(t *testing.T, d *Diffview, host *testHost, r *review) {
			host.b.RemoveWindowContent(host.win(of(d, r)))
		}
	}
	tests := []struct {
		name  string
		view  diffview.View
		close closer
		// elsewhere means the panes kept reviewing show again, but not
		// where they were.
		elsewhere bool
	}{
		{name: "the tab of the unified pane", view: diffview.ViewUnified, close: tabs(0)},
		{name: "the tab of the old side", view: diffview.ViewSplit, close: tabs(0)},
		{name: "the tab of the new side", view: diffview.ViewSplit, close: tabs(1)},
		{name: "the tabs of both sides at once", view: diffview.ViewSplit, close: tabs(0, 1), elsewhere: true},
		{name: "the window of the unified pane", view: diffview.ViewUnified, close: window(pane(0))},
		{name: "the window of the old side", view: diffview.ViewSplit, close: window(pane(0))},
		{name: "the window of the new side", view: diffview.ViewSplit, close: window(pane(1))},
		{name: "the window of the tree", view: diffview.ViewUnified, close: window(tree)},
		{name: "the window of the toolbar", view: diffview.ViewSplit, close: window(toolbar)},
		{name: "the tree, in its window", view: diffview.ViewSplit, close: content(tree)},
		{name: "the toolbar, in its window", view: diffview.ViewUnified, close: content(toolbar)},
	}
	open := func(t *testing.T, view diffview.View) (*Diffview, *testHost, *review) {
		t.Helper()
		cfg := DefaultConfig()
		cfg.Options.View = view
		d, host := openReview(t, cfg, "")
		require.NotNil(t, d.cur)
		return d, host, d.cur
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host, r := open(t, tt.view)
			panes := slices.Clone(r.panes)
			tt.close(t, d, host, r)
			host.settle(t, func() bool { return true })

			assert.Nil(t, d.cur)
			assert.True(t, r.closing)
			assert.Equal(t, "0(file:///repo/a.go, file:///repo/b.go)", shape(host.b), "the windows come back")
			for _, p := range panes {
				_, ok := host.b.Tab(p.URI())
				assert.False(t, ok, "the %s tab is gone", p.Side())
			}
		})
		t.Run(tt.name+", with comments the user keeps reviewing", func(t *testing.T) {
			d, host, r := open(t, tt.view)
			r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
			var sides []string
			for _, p := range r.panes {
				sides = append(sides, p.Side().String())
			}
			before := shape(host.b)
			treeWidth := func() int {
				// as drawing does, which lays out the sizes set meanwhile
				host.b.Resize(120, 40)
				wl, ok := tile(d.layoutNow(), r.treeWin)
				require.True(t, ok, "the tree shows")
				return wl.Width
			}
			width := treeWidth()
			tt.close(t, d, host, r)
			host.settle(t, func() bool { return !r.asking || len(host.prompts) > 0 })
			require.Len(t, host.prompts, 1, "it asks once")
			host.answer(t, keepReviewing)

			assert.Empty(t, host.prompts)
			assert.Same(t, r, d.cur, "the review stays open")
			var got []string
			for i, p := range r.panes {
				if d.paneWindow(d.layoutNow(), r, i) != nil {
					got = append(got, p.Side().String())
				}
			}
			assert.Equal(t, sides, got, "every pane is shown again")
			if !tt.elsewhere {
				assert.Equal(t, before, shape(host.b), "where it was")
			}
			assert.Equal(t, width, treeWidth(), "the tree keeps its width")
			content, err := host.b.Focus().Content()
			require.NoError(t, err)
			assert.Same(t, r.tabs[0], content, "the first pane takes the focus")
			assert.Len(t, r.Comments(), 1, "the comment stays")
		})
	}
	t.Run("another file in the window of a pane", func(t *testing.T) {
		d, host, r := open(t, diffview.ViewUnified)
		testFile(t, host.b, host.win(d.paneWindow(d.layoutNow(), r, 0)), "c.go")
		host.settle(t, func() bool { return true })

		assert.Same(t, r, d.cur, "the review stays open, to come back to")
		assert.Empty(t, host.prompts)
	})
	t.Run("the window of the pane, with no tab of the layout it covered left", func(t *testing.T) {
		d, host, r := open(t, diffview.ViewUnified)
		for _, wl := range r.snap.Tiles.Leaves() {
			require.True(t, host.b.RemoveTab(wl.Content))
		}
		require.NoError(t, host.win(d.paneWindow(d.layoutNow(), r, 0)).Close())
		host.settle(t, func() bool { return true })

		assert.Nil(t, d.cur)
		assert.NotContains(t, shape(host.b), "diffview", "the window left shows none of the review")
	})
}

func TestKeyBindingsRunSubcommands(t *testing.T) {
	d, host := openReview(t, DefaultConfig(), "")
	r := d.cur
	host.settle(t, func() bool { return r.Files()[1].State == diffview.FileLoaded })
	p := r.panes[0]
	keys := func(h interface {
		Handle(term.Event) (bool, bool)
	}, input string) {
		t.Helper()
		for _, ch := range input {
			_, handled := h.Handle(term.Event{Type: term.EventKey, Ch: ch})
			require.True(t, handled, "%q", ch)
		}
		host.settle(t, func() bool { return true })
	}

	keys(p, "]f")
	row, _ := r.Cursor()
	assert.Equal(t, r.Header(1), row, "]f moves to the next file")
	assert.Equal(t, row, p.Editor().CursorAtScroll().Y, "the editor of the pane follows")

	keys(p, "[f")
	row, _ = r.Cursor()
	assert.Equal(t, r.Header(0), row, "[f moves to the previous file")

	keys(p, "]c")
	row, _ = r.Cursor()
	next, ok := r.NextHunk(r.Header(0))
	require.True(t, ok)
	assert.Equal(t, next, row, "]c moves to the next change")

	keys(p, "gg")
	row, _ = r.Cursor()
	assert.Equal(t, 0, row, "unbound keys reach the editor: gg goes to the top")
	keys(p, "G")
	row, _ = r.Cursor()
	assert.Equal(t, len(r.Rows())-1, row, "G goes to the bottom")

	keys(r.tree, "q")
	host.settle(t, func() bool { return d.cur == nil })
}

func TestFoldKeysOfViFoldFiles(t *testing.T) {
	tests := []struct {
		keys   string
		folded []bool
		want   []bool
	}{
		{keys: "zc", folded: []bool{false, false}, want: []bool{true, false}},
		{keys: "zo", folded: []bool{true, false}, want: []bool{false, false}},
		{keys: "za", folded: []bool{false, false}, want: []bool{true, false}},
		{keys: "zM", folded: []bool{false, false}, want: []bool{true, true}},
		{keys: "zC", folded: []bool{false, false}, want: []bool{true, true}},
		{keys: "zR", folded: []bool{true, true}, want: []bool{false, false}},
		{keys: "zO", folded: []bool{true, false}, want: []bool{false, false}},
	}
	for _, tt := range tests {
		t.Run(tt.keys, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Modal = true
			d, host := openReview(t, cfg, "")
			r := d.cur
			host.settle(t, func() bool { return r.Files()[1].State == diffview.FileLoaded })
			for i, folded := range tt.folded {
				r.SetCollapsed(i, folded)
			}
			r.SetCursor(r.Header(0), 0)
			p := r.panes[0]
			require.True(t, p.Modal, "the pane knows its editor has modes")
			require.True(t, r.tree.Modal, "so does the tree")

			for _, ch := range tt.keys {
				p.Handle(term.Event{Type: term.EventKey, Ch: ch})
			}
			host.settle(t, func() bool { return true })
			var got []bool
			for _, f := range r.Files() {
				got = append(got, f.Collapsed)
			}
			assert.Equal(t, tt.want, got)
			assert.True(t, p.Editor().IsNormalMode(), "the editor is ready for a command")

			p.Handle(term.Event{Type: term.EventKey, Ch: 'j'})
			assert.Equal(t, 1, p.Editor().CursorAtScroll().Y, "j moves the cursor")
		})
	}
}

func TestSplitPanesScrollTogether(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Options.View = diffview.ViewSplit
	cfg.Options.ContextLines = 100
	revs := newFakeRevisions()
	var old, cur strings.Builder
	for i := range 60 {
		fmt.Fprintf(&old, "line %d\n", i)
		fmt.Fprintf(&cur, "line %d\n", i)
	}
	revs.contents["abc123:a.go"] = "x\nold\ny\n" + old.String()
	revs.contents[":a.go"] = "x\nnew\ny\n" + cur.String()
	revs.diffs["a.go"] = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -2 +2 @@\n-old\n+new\n" +
		"@@ -40 +40 @@\n-line 36\n+line 36!\n"
	revs.contents[":a.go"] = strings.Replace(revs.contents[":a.go"], "line 36\n", "line 36!\n", 1)

	host := newTestHost(cfg)
	testFile(t, host.b, host.b.Focus(), "a.go")
	host.b.Resize(120, 20)
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	d, err := New(host, root, revs)
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{Name: commandName}))
	host.settle(t, func() bool { return !d.opening && d.cur != nil })
	r := d.cur
	host.settle(t, func() bool { return r.Files()[0].State == diffview.FileLoaded })
	host.b.Draw(term.NewStringWriter(120, 20))
	require.Len(t, r.panes, 2)
	left, right := r.panes[0], r.panes[1]

	for _, ch := range "]c]c" {
		_, handled := left.Handle(term.Event{Type: term.EventKey, Ch: ch})
		require.True(t, handled)
		host.settle(t, func() bool { return true })
	}
	row, _ := r.Cursor()
	require.Equal(t, row, left.Editor().CursorAtScroll().Y)
	assert.Positive(t, left.SeekOffset(), "the second change is below the first screen")
	assert.Equal(t, left.SeekOffset(), right.SeekOffset(), "the other pane scrolls along")
	_, height := right.Editor().Dimensions()
	assert.GreaterOrEqual(t, right.Editor().CursorAtScroll().Y, right.SeekOffset(), "its cursor stays in view")
	assert.Less(t, right.Editor().CursorAtScroll().Y, right.SeekOffset()+height, "its cursor stays in view")

	w := d.paneWindow(d.layoutNow(), r, 1)
	require.NotNil(t, w)
	host.b.SetFocus(host.win(w))
	assert.Equal(t, row, right.Editor().CursorAtScroll().Y, "the pane taking the focus takes the cursor")
}

func TestSavedLayoutIsTheReplacedLayout(t *testing.T) {
	host := newTestHost(DefaultConfig())
	b := host.b
	aTab := testFile(t, b, b.Focus(), "a.go")
	id := b.Focus().WindowID()
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	d, err := New(host, root, newFakeRevisions())
	require.NoError(t, err)
	_, ok := d.SavedLayout()
	assert.False(t, ok)

	require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{Name: commandName}))
	host.settle(t, func() bool { return !d.opening })
	saved, ok := d.SavedLayout()
	require.True(t, ok)
	leaves := saved.Tiles.Leaves()
	require.Len(t, leaves, 1)
	assert.Equal(t, id, leaves[0].Window.WindowID(), "by the ID the window had")
	assert.Same(t, aTab, leaves[0].Content)
	assert.Equal(t, id, saved.Focus)
	assert.Empty(t, saved.Floating)
}

func TestCompareURL(t *testing.T) {
	tests := []struct {
		name string
		rng  vctrl.Range
		want string
	}{
		{
			name: "working tree against HEAD",
			rng:  vctrl.Range{Base: "abc123", BaseName: "HEAD"},
			want: "https://github.com/acme/rune/compare/abc123...feature",
		},
		{
			name: "working tree against a branch",
			rng:  vctrl.Range{Base: "def456", BaseName: "main"},
			want: "https://github.com/acme/rune/compare/main...feature",
		},
		{
			name: "two revisions",
			rng:  vctrl.Range{Base: "def456", BaseName: "main", Head: "0a1b2c", HeadName: "v1.2"},
			want: "https://github.com/acme/rune/compare/main...v1.2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Diffview{revs: remoteRevisions{Revisions: newFakeRevisions()}}
			got, err := d.GitSource("", "").CompareURL(context.Background(), "origin", tt.rng)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

type remoteRevisions struct{ vctrl.Revisions }

func (remoteRevisions) RemoteURL(context.Context, workspaceapi.URI, string) (string, error) {
	return "git@github.com:acme/rune.git", nil
}

func (remoteRevisions) ShortRef(context.Context, workspaceapi.URI) (string, error) {
	return "feature", nil
}

func TestHostButtonCopiesOrOpensTheComparison(t *testing.T) {
	const link = "https://github.com/acme/rune/compare/abc123...feature"
	tests := []struct {
		name                string
		link                HostLink
		label               string
		wantCopied, wantURL []string
	}{
		{name: "copy", link: HostLinkCopy, label: " Copy link ", wantCopied: []string{link}},
		{name: "open", link: HostLinkOpen, label: " Open ", wantURL: []string{link}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.HostLink = tt.link
			host := newTestHost(cfg)
			host.b.Resize(120, 40)
			root, err := workspaceapi.ParseURI("file:///repo")
			require.NoError(t, err)
			d, err := New(host, root, remoteRevisions{Revisions: newFakeRevisions()})
			require.NoError(t, err)
			t.Cleanup(func() { _ = d.Close() })
			require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{Name: commandName}))
			host.settle(t, func() bool { return !d.opening && d.cur != nil })

			x, w, ok := d.cur.toolbar.ButtonPosition(diffview.ActionHost)
			require.True(t, ok)
			assert.Equal(t, len(tt.label), w, "labelled %q", tt.label)
			for _, key := range []term.Key{term.MouseLeft, term.MouseRelease} {
				d.cur.toolbar.Handle(term.Event{Type: term.EventMouse, Key: key, MouseX: x})
			}
			host.settle(t, func() bool { return len(host.texts)+len(host.shown) > 0 })
			assert.Equal(t, tt.wantCopied, host.texts)
			assert.Equal(t, tt.wantURL, host.shown)
		})
	}
}

func TestConfigPanelFloatsUnderTheToolbar(t *testing.T) {
	d, host := openReview(t, DefaultConfig(), "")
	r := d.cur
	host.b.Draw(term.NewStringWriter(120, 40))
	require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{
		Name: commandName, Args: []string{"config"},
	}))
	require.NotNil(t, r.panel)
	assert.True(t, host.win(r.panel).IsFloating())
	panel := r.panel

	require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{
		Name: commandName, Args: []string{"config"},
	}))
	assert.Nil(t, r.panel, "config toggles the panel")
	assert.True(t, host.closed(panel))
}

func TestOpenPrimesTheLanguagesOfTheChanges(t *testing.T) {
	revs := newFakeRevisions()
	revs.files = []vctrl.FileChange{
		{OldPath: "a.go", NewPath: "a.go", Status: vctrl.ChangeModified, Adds: 1, Dels: 1, InWorktree: true},
		{OldPath: "gone.py", Status: vctrl.ChangeDeleted, Dels: 1, InWorktree: true},
		{OldPath: "lua/x.lua", NewPath: "lua/x.lua", Status: vctrl.ChangeModified, Adds: 1, Dels: 1, InWorktree: true},
		{OldPath: "lua/y.lua", NewPath: "lua/y.lua", Status: vctrl.ChangeModified, Adds: 1, Dels: 1, InWorktree: true},
		{OldPath: "old.rs", NewPath: "old.rs", Status: vctrl.ChangeModified, Adds: 1, Dels: 1},
	}
	want := []string{"file:///repo/a.go", "file:///repo/lua/x.lua"}
	tests := []struct {
		name string
		open string
		// owned opens open with the browser of the review, which then
		// owns its tab.
		owned bool
		// opened are the files the review opened, and tabs the tabs open
		// once the review opened.
		opened, tabs []string
	}{
		{name: "one file of each language", opened: want},
		{
			name: "a file open already stays open", open: "a.go",
			opened: want[1:], tabs: []string{"file:///repo/a.go"},
		},
		{
			name: "a file the browser of the review opened before stays open", open: "a.go", owned: true,
			opened: want[1:], tabs: []string{"file:///repo/a.go"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := newTestHost(DefaultConfig())
			switch {
			case tt.owned:
				uri, err := workspaceapi.ParseURI("file:///repo/" + tt.open)
				require.NoError(t, err)
				tab, err := host.api.Open(uri)
				require.NoError(t, err)
				require.NoError(t, host.api.SetWindowContent(host.b.Focus(), tab))
				host.opened = nil
			case tt.open != "":
				testFile(t, host.b, host.b.Focus(), tt.open)
			}
			host.b.Resize(120, 40)
			root, err := workspaceapi.ParseURI("file:///repo")
			require.NoError(t, err)
			d, err := New(host, root, revs)
			require.NoError(t, err)
			t.Cleanup(func() { _ = d.Close() })

			for range 2 {
				require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{Name: commandName}))
				host.settle(t, func() bool { return !d.opening && d.cur != nil })
				assert.Equal(t, tt.opened, host.opened, "once per language")
				var tabs []string
				for _, f := range want {
					uri, err := workspaceapi.ParseURI(f)
					require.NoError(t, err)
					if _, ok := host.b.Tab(uri); ok {
						tabs = append(tabs, f)
					}
				}
				assert.Equal(t, tt.tabs, tabs, "the files open out of sight close again")
				require.NoError(t, d.HandleCommand(context.Background(),
					textapi.Command{Name: commandName, Args: []string{"close"}}))
				host.settle(t, func() bool { return d.cur == nil })
			}
		})
	}
}

// openModalReview opens a review in vi with every file loaded.
func openModalReview(t *testing.T, view diffview.View) (*Diffview, *testHost, *review) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.Modal = true
	cfg.Options.View = view
	d, host := openReview(t, cfg, "")
	r := d.cur
	host.settle(t, func() bool {
		for _, f := range r.Files() {
			if f.State != diffview.FileLoaded {
				return false
			}
		}
		return true
	})
	host.b.Draw(term.NewStringWriter(120, 40))
	return d, host, r
}

// press sends keys, as term.ParseKeys reads them, to what has the focus
// and runs what they schedule.
func press(t *testing.T, host *testHost, keys string) {
	t.Helper()
	combs, err := term.ParseKeys(keys)
	require.NoError(t, err)
	for _, k := range combs {
		host.b.Handle(term.Event{Type: term.EventKey, Key: k.Key, Ch: k.Ch, Mod: k.Mod})
		host.settle(t, func() bool { return true })
	}
}

// rowWhere returns the first row of r that match accepts.
func rowWhere(t *testing.T, r *review, match func(diffview.Row) bool) int {
	t.Helper()
	for i, row := range r.Rows() {
		if match(row) {
			return i
		}
	}
	t.Fatal("no such row")
	return 0
}

func lineRow(file int, kind diffview.LineKind) func(diffview.Row) bool {
	return func(row diffview.Row) bool {
		return row.Kind == diffview.RowLine && row.File == file &&
			(row.Old.Kind == kind || row.New.Kind == kind)
	}
}

// composer returns the composer open on r.
func composer(t *testing.T, r *review) *diffview.Composer {
	t.Helper()
	require.NotNil(t, r.composer, "a composer is open")
	require.NotNil(t, r.composerH)
	return r.composerH
}

func TestCommentOnTheCursorLine(t *testing.T) {
	tests := []struct {
		name string
		view diffview.View
		pane int
		row  func(diffview.Row) bool
		want diffview.Anchor
	}{
		{
			name: "an added line", view: diffview.ViewUnified, row: lineRow(0, diffview.LineAdd),
			want: diffview.Anchor{Path: "a.go", Start: diffview.Position{Side: diffview.SideNew, Line: 1},
				End: diffview.Position{Side: diffview.SideNew, Line: 1}},
		},
		{
			name: "a deleted line", view: diffview.ViewUnified, row: lineRow(0, diffview.LineDel),
			want: diffview.Anchor{Path: "a.go", Start: diffview.Position{Side: diffview.SideOld, Line: 1},
				End: diffview.Position{Side: diffview.SideOld, Line: 1}},
		},
		{
			name: "a context line of the old side", view: diffview.ViewSplit, row: lineRow(0, diffview.LineContext),
			want: diffview.Anchor{Path: "a.go", Start: diffview.Position{Side: diffview.SideOld, Line: 0},
				End: diffview.Position{Side: diffview.SideOld, Line: 0}},
		},
		{
			name: "a context line of the new side", view: diffview.ViewSplit, pane: 1, row: lineRow(0, diffview.LineContext),
			want: diffview.Anchor{Path: "a.go", Start: diffview.Position{Side: diffview.SideNew, Line: 0},
				End: diffview.Position{Side: diffview.SideNew, Line: 0}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, host, r := openModalReview(t, tt.view)
			p := r.panes[tt.pane]
			host.b.SetFocus(mustPaneWindow(t, r, tt.pane))
			p.SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, tt.row)})
			press(t, host, "c")
			c := composer(t, r)
			assert.True(t, c.Modal, "the composer knows its editor has modes")
			press(t, host, "iLooks<space>good<esc><c-w>")

			assert.Nil(t, r.composer, "<c-w> closes the composer")
			comments := r.Comments()
			require.Len(t, comments, 1)
			assert.Equal(t, tt.want, comments[0].Anchor)
			assert.Equal(t, "Looks good", comments[0].Body)
			content, err := host.b.Focus().Content()
			require.NoError(t, err)
			assert.Same(t, r.tabs[tt.pane], content, "the pane takes the focus back")
		})
	}
}

func TestClosingTheComposerGivesThePaneTheFocus(t *testing.T) {
	tests := []struct {
		name string
		// close closes the composer of r before its review hears of it.
		close func(host *testHost, r *review)
		// tree moves the focus to the tree meanwhile.
		tree bool
		// summary opens the composer of the summary from the toolbar,
		// rather than of a comment from the pane.
		summary bool
		// wantFocuses is how many times the review moves the focus once
		// the composer closed: the focus back on the pane needs no move,
		// which would race with the keys and clicks of the user when the
		// review runs in an extension.
		wantFocuses int
	}{
		{
			name:  "the workspace closes its window",
			close: func(host *testHost, r *review) { require.NoError(t, host.win(r.composer).Close()) },
		},
		{
			name:  "it closes before its window, as an extension's does",
			close: func(_ *testHost, r *review) { require.NoError(t, r.composerH.Close()) },
		},
		{
			name:  "unless the user moved the focus meanwhile",
			close: func(host *testHost, r *review) { require.NoError(t, host.win(r.composer).Close()) },
			tree:  true,
		},
		{
			name:        "the summary, opened from the toolbar",
			close:       func(host *testHost, r *review) { require.NoError(t, host.win(r.composer).Close()) },
			summary:     true,
			wantFocuses: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host, r := openModalReview(t, diffview.ViewUnified)
			if tt.summary {
				host.b.SetFocus(host.win(r.tbWin))
				require.NoError(t, d.compose(r, draft{summary: true}))
			} else {
				host.b.SetFocus(mustPaneWindow(t, r, 0))
				r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, lineRow(0, diffview.LineAdd))})
				press(t, host, "c")
			}
			win := r.composer
			composer(t, r)

			tt.close(host, r)
			host.api.focuses = 0
			want := host.win(mustPaneWindow(t, r, 0))
			if tt.tree {
				want = host.win(r.treeWin)
				host.b.SetFocus(want)
			}
			host.settle(t, func() bool { return true })

			assert.True(t, host.closed(win), "the window of the composer closes")
			assert.Equal(t, want.WindowID(), host.b.Focus().WindowID())
			assert.Equal(t, tt.wantFocuses, host.api.focuses)
		})
	}
}

func mustPaneWindow(t *testing.T, r *review, i int) browser.Window {
	t.Helper()
	w, ok := r.tabs[i].(*browser.Tab).Window()
	require.True(t, ok)
	return w
}

func TestCommentOnTheSelection(t *testing.T) {
	_, host, r := openModalReview(t, diffview.ViewUnified)
	p := r.panes[0]
	p.SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, lineRow(0, diffview.LineDel))})
	press(t, host, "Vjc")
	composer(t, r)
	assert.True(t, p.Editor().IsNormalMode(), "commenting leaves the selection")
	press(t, host, "iRename<esc><c-w>")

	comments := r.Comments()
	require.Len(t, comments, 1)
	assert.Equal(t, diffview.Anchor{
		Path:  "a.go",
		Start: diffview.Position{Side: diffview.SideOld, Line: 1},
		End:   diffview.Position{Side: diffview.SideNew, Line: 1},
	}, comments[0].Anchor, "from the deleted line to the line that replaced it")
	assert.Equal(t, []string{"-old", "+new"}, comments[0].Quote)
}

func TestStartingACommentInEachEditor(t *testing.T) {
	added := diffview.Position{Side: diffview.SideNew, Line: 1}
	deleted := diffview.Position{Side: diffview.SideOld, Line: 1}
	line := diffview.Anchor{Path: "a.go", Start: added, End: added}
	tests := []struct {
		name   string
		editor text.Editor
		modal  bool
		row    func(diffview.Row) bool
		keys   string
		want   diffview.Anchor
		body   string
	}{
		{name: "vi inserts", editor: vi.Editor(), modal: true, row: lineRow(0, diffview.LineAdd),
			keys: "iWhy?<esc><c-w>", want: line, body: "Why?"},
		{name: "vi appends", editor: vi.Editor(), modal: true, row: lineRow(0, diffview.LineAdd),
			keys: "aWhy?<esc><c-w>", want: line, body: "Why?"},
		{name: "vi changes the lines it selects", editor: vi.Editor(), modal: true, row: lineRow(0, diffview.LineDel),
			keys: "VjsWhy?<esc><c-w>", want: diffview.Anchor{Path: "a.go", Start: deleted, End: added}, body: "Why?"},
		{name: "helix inserts", editor: helix.Editor(), modal: true, row: lineRow(0, diffview.LineAdd),
			keys: "iWhy?<esc><c-w>", want: line, body: "Why?"},
		{name: "standard presses the key", editor: standard.Editor(), row: lineRow(0, diffview.LineAdd),
			keys: "cWhy?<esc>", want: line, body: "Why?"},
		{name: "standard types the keys of the review in a comment", editor: standard.Editor(), row: lineRow(0, diffview.LineAdd),
			keys: "ccan<space>it<space>so<space>quit?<esc>", want: line, body: "can it so quit?"},
		{name: "standard presses the key on a selection", editor: standard.Editor(), row: lineRow(0, diffview.LineDel),
			keys: "<s-down>cWhy?<esc>", want: diffview.Anchor{Path: "a.go", Start: deleted, End: added}, body: "Why?"},
		{name: "emacs presses the key", editor: emacs.Editor(), row: lineRow(0, diffview.LineAdd),
			keys: "cWhy?<esc>", want: line, body: "Why?"},
		{name: "emacs presses the key on the region", editor: emacs.Editor(), row: lineRow(0, diffview.LineDel),
			keys: "<c-space><c-n>cWhy?<esc>", want: diffview.Anchor{Path: "a.go", Start: deleted, End: added}, body: "Why?"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host := newTestDiffview(t)
			host.editor, host.cfg.Modal = tt.editor, tt.modal
			r := openWorkingTree(t, d, host, &fakeSink{copy: agentCopy()})
			host.b.Draw(term.NewStringWriter(120, 40))
			r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, tt.row)})
			press(t, host, tt.keys)

			assert.Nil(t, r.composer, "the composer closed")
			comments := r.Comments()
			require.Len(t, comments, 1)
			assert.Equal(t, tt.want, comments[0].Anchor)
			assert.Equal(t, tt.body, comments[0].Body)
			assert.Equal(t, tt.modal, r.panes[0].Editor().IsNormalMode(), "the pane is ready for a command")
			// Helix always selects the character under its cursor.
			from, to, _ := r.panes[0].SelectedRows()
			assert.Equal(t, from, to, "commenting leaves the selection")
		})
	}
}

func TestKeysTypedRightAfterTheCommentKeyGoInTheComment(t *testing.T) {
	tests := []struct {
		name  string
		keys  string
		tree  bool
		modal bool
		want  diffview.Anchor
	}{
		{name: "on a line", keys: "cso<space>quit<space>c?",
			want: diffview.Anchor{Path: "a.go", Start: diffview.Position{Side: diffview.SideNew, Line: 1},
				End: diffview.Position{Side: diffview.SideNew, Line: 1}}},
		{name: "on the file", keys: "Cso<space>quit<space>c?", want: diffview.Anchor{Path: "a.go", File: true}},
		{name: "from the tree", keys: "Cso<space>quit<space>c?", tree: true, want: diffview.Anchor{Path: "a.go", File: true}},
		{name: "in vi", keys: "cAso<space>quit<space>c?", modal: true,
			want: diffview.Anchor{Path: "a.go", Start: diffview.Position{Side: diffview.SideNew, Line: 1},
				End: diffview.Position{Side: diffview.SideNew, Line: 1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host := newTestDiffview(t)
			host.cfg.Modal = tt.modal
			if !tt.modal {
				host.editor = standard.Editor()
			}
			r := openWorkingTree(t, d, host, &fakeSink{copy: agentCopy()})
			host.b.Draw(term.NewStringWriter(120, 40))
			r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, lineRow(0, diffview.LineAdd))})
			if tt.tree {
				host.b.SetFocus(host.win(r.treeWin))
			}
			combs, err := term.ParseKeys(tt.keys)
			require.NoError(t, err)
			// The keys come before what the first one schedules runs.
			for _, k := range combs {
				host.b.Handle(term.Event{Type: term.EventKey, Key: k.Key, Ch: k.Ch, Mod: k.Mod})
			}
			host.settle(t, func() bool { return true })

			require.Same(t, r, d.cur, "the review stays open")
			assert.Equal(t, "so quit c?", composer(t, r).Text())
			d.closeComposer(r)
			comments := r.Comments()
			require.Len(t, comments, 1)
			assert.Equal(t, tt.want, comments[0].Anchor)
		})
	}
}

func TestTheCommentKeyWaitsForTheKeysBeforeIt(t *testing.T) {
	d, host := newTestDiffview(t)
	host.editor, host.cfg.Modal = standard.Editor(), false
	r := openWorkingTree(t, d, host, &fakeSink{copy: agentCopy()})
	r.panes[0].SetCursorAtScroll(term.Coordinates{})
	for _, ch := range "]fc" {
		host.b.Handle(term.Event{Type: term.EventKey, Ch: ch})
	}
	host.settle(t, func() bool { return true })
	composer(t, r)
	assert.Equal(t, diffview.Anchor{Path: "b.go", File: true}, r.composing.anchor, "on the file ]f moved to")
	assert.Zero(t, d.waiting)
}

func TestTypingWithoutModesStartsNoComment(t *testing.T) {
	for name, ed := range map[string]text.Editor{"standard": standard.Editor(), "emacs": emacs.Editor()} {
		t.Run(name, func(t *testing.T) {
			d, host := newTestDiffview(t)
			host.editor, host.cfg.Modal = ed, false
			r := openWorkingTree(t, d, host, &fakeSink{copy: agentCopy()})
			r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, lineRow(0, diffview.LineAdd))})
			press(t, host, "Why?")
			assert.Nil(t, r.composer)
			assert.Empty(t, host.notes)
			assert.Same(t, r, d.cur)
		})
	}
}

func TestTheKeyThatCommentsIsShown(t *testing.T) {
	bind := func(keys, sub string) KeyBinding { return KeyBinding{Keys: mustKeys(keys), Subcommand: sub} }
	tests := []struct {
		name     string
		modal    bool
		bindings []KeyBinding
		// wantHint is what the tree shows, and wantNote what submitting
		// a review without comments says.
		wantHint, wantNote string
	}{
		{name: "the default", bindings: DefaultConfig().KeyBindings,
			wantHint: "c to comment", wantNote: "Nothing to submit yet: add a comment with c."},
		{name: "the user's", bindings: []KeyBinding{bind("C", "comment file"), bind("<a-;>", "comment")},
			wantHint: "<alt-;> to comment", wantNote: "Nothing to submit yet: add a comment with <alt-;>."},
		{name: "a sequence", bindings: []KeyBinding{bind("gc", "comment")},
			wantHint: "gc to comment", wantNote: "Nothing to submit yet: add a comment with gc."},
		{name: "none", bindings: []KeyBinding{bind("q", "close")},
			wantNote: "Nothing to submit yet: add a comment with diffview comment."},
		{name: "with modes, where inserting comments", modal: true, bindings: DefaultConfig().KeyBindings,
			wantNote: "Nothing to submit yet: add a comment with c."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host := newTestDiffview(t)
			host.cfg.Modal, host.cfg.KeyBindings = tt.modal, tt.bindings
			if !tt.modal {
				host.editor = standard.Editor()
			}
			r := openWorkingTree(t, d, host, &fakeSink{copy: agentCopy()})
			assert.Equal(t, tt.wantHint, r.tree.Hint)
			w := term.NewStringWriter(120, 40)
			host.b.Draw(w)
			require.NoError(t, w.Flush())
			assert.Equal(t, tt.wantHint != "", strings.Contains(w.String(), "to comment"))

			subcommand(t, d, "submit")
			host.settle(t, func() bool { return true })
			assert.Contains(t, host.notes, tt.wantNote)
		})
	}
}

func TestWritingOnACommentEditsIt(t *testing.T) {
	_, host, r := openModalReview(t, diffview.ViewUnified)
	id := r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Hi")
	r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, func(row diffview.Row) bool {
		return row.Kind == diffview.RowComment && row.Comment == id
	})})
	press(t, host, "i<space>there<esc><c-w>")
	c, ok := r.Comment(id)
	require.True(t, ok)
	assert.Equal(t, "Hi there", c.Body)
	assert.Len(t, r.Comments(), 1, "writing on a comment adds no other")
}

func TestWritingWhereNoCommentGoesNotifies(t *testing.T) {
	d, host, r := openWithSink(t, checkingSink{&fakeSink{copy: agentCopy()}})
	r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, lineRow(0, diffview.LineAdd))})
	press(t, host, "i")
	assert.Nil(t, r.composer)
	assert.Contains(t, host.notes, "diffview: comments on added lines are refused")
	assert.Same(t, r, d.cur)
	assert.True(t, r.panes[0].Editor().IsNormalMode())
}

func TestSavingAWindowOfAReview(t *testing.T) {
	file, err := workspaceapi.ParseURI("file:///repo/a.go")
	require.NoError(t, err)
	outside, err := workspaceapi.ParseURI("file:///elsewhere/a.go")
	require.NoError(t, err)
	tests := []struct {
		name string
		// uri is what the user saves.
		uri func(r *review) workspaceapi.URI
		// comment is whether the review has a comment, and compose
		// whether a composer is open on another.
		comment, compose bool
		// wantPrompt is whether it asks to submit the review, wantSaved
		// how many comments it has then.
		wantPrompt bool
		wantSaved  int
		wantNote   string
	}{
		{name: "the composer", uri: func(r *review) workspaceapi.URI { return r.composerH.FlushURI() },
			compose: true, wantSaved: 1},
		{name: "a pane", uri: func(r *review) workspaceapi.URI { return r.panes[0].FlushURI() },
			comment: true, wantPrompt: true, wantSaved: 1},
		{name: "the tree", uri: func(r *review) workspaceapi.URI { return r.tree.FlushURI() },
			comment: true, wantPrompt: true, wantSaved: 1},
		{name: "the toolbar", uri: func(r *review) workspaceapi.URI { return r.toolbar.FlushURI() },
			comment: true, wantPrompt: true, wantSaved: 1},
		{name: "a pane while a composer is open", uri: func(r *review) workspaceapi.URI { return r.panes[0].FlushURI() },
			comment: true, compose: true, wantPrompt: true, wantSaved: 2},
		{name: "a pane without comments", uri: func(r *review) workspaceapi.URI { return r.panes[0].FlushURI() },
			wantNote: "Nothing to submit yet: add a comment with c."},
		{name: "a file of the repository", uri: func(*review) workspaceapi.URI { return file },
			comment: true, wantSaved: 1},
		{name: "a file elsewhere", uri: func(*review) workspaceapi.URI { return outside },
			comment: true, wantSaved: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host, r := openWithSink(t, &fakeSink{copy: copyCopy()})
			host.b.Draw(term.NewStringWriter(120, 40))
			d.AddAction(diffapi.ActionConfig{Label: "Send to agent", Submit: true}, &testAction{})
			if tt.comment {
				r.AddComment(diffview.Anchor{Path: "b.go", File: true}, "Rename it")
			}
			if tt.compose {
				r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, lineRow(0, diffview.LineAdd))})
				press(t, host, "iWhy?")
				composer(t, r)
			}
			host.dispatch(textapi.Event{Type: textapi.EventTypeFlush, URI: tt.uri(r)})
			host.settle(t, func() bool { return !r.asking || len(host.prompts) > 0 })

			assert.Same(t, r, d.cur, "the review stays open")
			assert.Nil(t, r.composer, "no composer is open")
			assert.Len(t, r.Comments(), tt.wantSaved)
			if !tt.wantPrompt {
				assert.Empty(t, host.prompts)
			} else if assert.Len(t, host.prompts, 1) {
				assert.Equal(t, []string{"Copy review", "Send to agent", "Keep reviewing"}, host.prompts[0].cfg.Options)
			}
			if tt.wantNote != "" {
				assert.Contains(t, host.notes, tt.wantNote)
			}
		})
	}
}

func TestCommentOnAHeaderCommentsOnTheFile(t *testing.T) {
	tests := []struct {
		name string
		keys string
		row  func(r *review) int
	}{
		{name: "c on the header", keys: "c", row: func(r *review) int { return r.Header(1) }},
		{name: "C on a line", keys: "C", row: func(r *review) int { return r.Header(1) + 1 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, host, r := openModalReview(t, diffview.ViewUnified)
			r.panes[0].SetCursorAtScroll(term.Coordinates{Y: tt.row(r)})
			press(t, host, tt.keys)
			press(t, host, "iSplit<space>this<space>file<esc><c-w>")
			comments := r.Comments()
			require.Len(t, comments, 1)
			assert.Equal(t, diffview.Anchor{Path: "b.go", File: true}, comments[0].Anchor)
			assert.Equal(t, 1, r.CommentCount(1))
		})
	}
}

func TestEnterOnACommentEditsIt(t *testing.T) {
	_, host, r := openModalReview(t, diffview.ViewUnified)
	a, err := r.AnchorAt(r.Header(1)+1, r.Header(1)+1, diffview.SideUnified)
	require.NoError(t, err)
	id := r.AddComment(a, "Hi")
	r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, func(row diffview.Row) bool {
		return row.Kind == diffview.RowComment && row.Comment == id
	})})
	press(t, host, "<enter>")
	assert.Equal(t, "Hi", composer(t, r).Text(), "the composer holds the comment")
	press(t, host, "A<space>there<esc><c-w>")
	c, ok := r.Comment(id)
	require.True(t, ok)
	assert.Equal(t, "Hi there", c.Body)
	assert.Len(t, r.Comments(), 1, "editing adds no comment")
}

func TestEmptyCommentIsDeleted(t *testing.T) {
	tests := []struct {
		name string
		keys string
	}{
		{name: "emptied in the composer", keys: "<enter>dd<c-w>"},
		{name: "deleted with the subcommand"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host, r := openModalReview(t, diffview.ViewUnified)
			a, err := r.AnchorAt(r.Header(1)+1, r.Header(1)+1, diffview.SideUnified)
			require.NoError(t, err)
			id := r.AddComment(a, "Hi")
			r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, func(row diffview.Row) bool {
				return row.Kind == diffview.RowComment && row.Comment == id
			})})
			if tt.keys != "" {
				press(t, host, tt.keys)
			} else {
				require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{
					Name: commandName, Args: []string{"comment", "delete"},
				}))
			}
			assert.Empty(t, r.Comments())
		})
	}
}

func TestNextCommentMovesTheCursor(t *testing.T) {
	_, host, r := openModalReview(t, diffview.ViewUnified)
	first := r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "One")
	second := r.AddComment(diffview.Anchor{Path: "b.go", File: true}, "Two")
	at := func() int {
		id, ok := r.CommentAt(r.panes[0].Editor().CursorAtScroll().Y)
		require.True(t, ok, "the cursor is on a comment")
		return id
	}
	r.panes[0].SetCursorAtScroll(term.Coordinates{})
	press(t, host, "]m")
	assert.Equal(t, first, at())
	press(t, host, "]m")
	assert.Equal(t, second, at())
	press(t, host, "[m")
	assert.Equal(t, first, at())
}

func TestVisualModeLeavesOtherBindingsToTheEditor(t *testing.T) {
	d, host, r := openModalReview(t, diffview.ViewUnified)
	p := r.panes[0]
	p.SetCursorAtScroll(term.Coordinates{Y: r.Header(0) + 1})
	press(t, host, "Vjoq")
	assert.Same(t, r, d.cur, "q does not close the review while selecting")
	assert.False(t, r.Files()[0].Collapsed, "o goes to the other end of the selection")
	assert.Equal(t, r.Header(0)+1, p.Editor().CursorAtScroll().Y)
	from, to, ok := p.SelectedRows()
	require.True(t, ok, "the editor still selects")
	assert.Equal(t, [2]int{r.Header(0) + 1, r.Header(0) + 2}, [2]int{from, to})
}

// fakeSink records the reviews submitted to it, failing with err.
type fakeSink struct {
	copy      Copy
	err       error
	result    Result
	mu        sync.Mutex
	submitted []diffview.Review
	refuse    error
}

func (s *fakeSink) Copy(context.Context) Copy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copy
}

func (s *fakeSink) Submit(_ context.Context, r diffview.Review) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.submitted = append(s.submitted, r)
	return s.result, s.err
}

func (s *fakeSink) reviews() []diffview.Review {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.submitted)
}

// checkingSink is a fakeSink that refuses comments on added lines.
type checkingSink struct{ *fakeSink }

func (s checkingSink) Check(a diffview.Anchor) error {
	if !a.File && a.End.Side == diffview.SideNew {
		return errors.New("comments on added lines are refused")
	}
	return nil
}

func agentCopy() Copy {
	return Copy{
		Title: "Send your review to the agent?", Detail: "They go with your next message.",
		Submit: "Send to agent", Discard: "Discard review", Button: "Send to agent",
	}
}

// newTestDiffview returns a Diffview of the repository at file:///repo,
// in vi.
func newTestDiffview(t *testing.T) (*Diffview, *testHost) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.Modal = true
	host := newTestHost(cfg)
	host.b.Resize(120, 40)
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	d, err := New(host, root, newFakeRevisions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	return d, host
}

// openWithSink opens a review of the working tree that goes to sink,
// with every file loaded, in vi.
func openWithSink(t *testing.T, sink Sink) (*Diffview, *testHost, *review) {
	t.Helper()
	d, host := newTestDiffview(t)
	return d, host, openWorkingTree(t, d, host, sink)
}

// openWorkingTree opens a review of the working tree in d that goes to
// sink, with every file loaded.
func openWorkingTree(t *testing.T, d *Diffview, host *testHost, sink Sink) *review {
	t.Helper()
	require.NoError(t, d.Open(Request{Source: d.GitSource("", ""), Sink: sink}))
	host.settle(t, func() bool { return d.cur != nil && d.cur.copy.Button != "" })
	r := d.cur
	host.settle(t, func() bool {
		for _, f := range r.Files() {
			if f.State != diffview.FileLoaded {
				return false
			}
		}
		return true
	})
	return r
}

func subcommand(t *testing.T, d *Diffview, args ...string) {
	t.Helper()
	require.NoError(t, d.HandleCommand(context.Background(), textapi.Command{Name: commandName, Args: args}))
}

func TestSubmitPromptsWithTheCopyOfTheSink(t *testing.T) {
	sink := &fakeSink{copy: agentCopy(), result: Result{Message: "Review attached to your next message."}}
	d, host, r := openWithSink(t, sink)
	x, _, ok := r.toolbar.ButtonPosition(diffview.ActionSubmit)
	require.True(t, ok, "the toolbar has a submit button")
	r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
	r.SetSummary("Draft")

	for _, key := range []term.Key{term.MouseLeft, term.MouseRelease} {
		r.toolbar.Handle(term.Event{Type: term.EventMouse, Key: key, MouseX: x})
	}
	host.settle(t, func() bool { return len(host.prompts) == 1 })
	p := host.prompts[0]
	assert.Equal(t, "**Send your review to the agent?**\n\n1 comment on 1 file. They go with your next message.",
		p.cfg.Message)
	assert.Equal(t, []string{"Send to agent", "Keep reviewing"}, p.cfg.Options)
	require.Len(t, p.cfg.Fields, 1)
	assert.Equal(t, browserapi.Field{Question: "Summary", Answer: "Draft", Placeholder: "Add a summary (optional)"},
		p.cfg.Fields[0])

	host.answer(t, "Send to agent", "Looks good overall")
	host.settle(t, func() bool { return d.cur == nil })
	reviews := sink.reviews()
	require.Len(t, reviews, 1)
	assert.Equal(t, "Looks good overall", reviews[0].Summary, "the summary of the prompt goes with it")
	require.Len(t, reviews[0].Comments, 1)
	assert.Equal(t, "Rename it", reviews[0].Comments[0].Body)
	assert.Contains(t, host.notes, "Review attached to your next message.")
}

func TestSubmitWithoutCommentsNotifies(t *testing.T) {
	sink := &fakeSink{copy: agentCopy()}
	d, host, r := openWithSink(t, sink)
	subcommand(t, d, "submit")
	host.settle(t, func() bool { return true })
	assert.Empty(t, host.prompts)
	assert.Contains(t, host.notes, "Nothing to submit yet: add a comment with c.")
	assert.Same(t, r, d.cur)
}

func TestSubmitFailureKeepsTheReview(t *testing.T) {
	sink := &fakeSink{copy: agentCopy(), err: errors.New("the agent chat is gone")}
	d, host, r := openWithSink(t, sink)
	r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
	subcommand(t, d, "submit")
	host.settle(t, func() bool { return len(host.prompts) == 1 })
	host.answer(t, "Send to agent")
	host.settle(t, func() bool { return len(sink.reviews()) == 1 && !r.submitting })
	assert.Same(t, r, d.cur, "the review stays open")
	assert.Len(t, r.Comments(), 1, "with its comments")
	assert.Contains(t, host.notes, "diffview: the agent chat is gone")
	assert.Equal(t, []string{"Submitting your review…"}, host.progress)
	assert.Equal(t, 1, host.progressDone, "the progress ends with the submission")
}

func TestSubmitSuccessClosesAndNotifies(t *testing.T) {
	posted, err := url.Parse("https://github.com/acme/rune/pull/7#pullrequestreview-1")
	require.NoError(t, err)
	sink := &fakeSink{copy: agentCopy(), result: Result{Message: "Review posted on #7.", URL: posted}}
	d, host, r := openWithSink(t, sink)
	r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
	subcommand(t, d, "submit")
	host.settle(t, func() bool { return len(host.prompts) == 1 })
	host.answer(t, "Send to agent")
	host.settle(t, func() bool { return d.cur == nil })
	assert.True(t, r.closing)
	assert.Contains(t, host.notes, "Review posted on #7.")
	assert.Equal(t, []string{posted.String()}, host.texts, "the review's address is copied as host_link says")
	assert.Equal(t, []string{"Submitting your review…"}, host.progress)
	assert.Equal(t, 1, host.progressDone, "the progress ends with the submission")
}

func TestCloseWithCommentsPrompts(t *testing.T) {
	triggers := []struct {
		name  string
		close func(t *testing.T, d *Diffview, host *testHost, r *review)
	}{
		{name: "close", close: func(t *testing.T, d *Diffview, _ *testHost, _ *review) { subcommand(t, d, "close") }},
		{name: "q", close: func(t *testing.T, _ *Diffview, host *testHost, _ *review) { press(t, host, "q") }},
		{name: "the last pane closed", close: func(_ *testing.T, _ *Diffview, host *testHost, r *review) {
			host.b.RemoveTab(r.tabs[0])
		}},
		{name: "another review opened", close: func(t *testing.T, d *Diffview, _ *testHost, _ *review) {
			subcommand(t, d, "open", "main")
		}},
	}
	answers := []struct {
		answer    string
		submitted bool
		closed    bool
	}{
		{answer: "Send to agent", submitted: true, closed: true},
		{answer: "Discard review", closed: true},
		{answer: "Keep reviewing"},
		{answer: ""},
	}
	for _, tr := range triggers {
		for _, a := range answers {
			name := a.answer
			if name == "" {
				name = "dismissed"
			}
			t.Run(tr.name+"/"+name, func(t *testing.T) {
				sink := &fakeSink{copy: agentCopy()}
				d, host, r := openWithSink(t, sink)
				r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
				tr.close(t, d, host, r)
				host.settle(t, func() bool { return len(host.prompts) == 1 })
				assert.Equal(t, []string{"Send to agent", "Discard review", "Keep reviewing"},
					host.prompts[0].cfg.Options)
				host.answer(t, a.answer)
				host.settle(t, func() bool { return !r.submitting && !d.opening })

				assert.Equal(t, a.submitted, len(sink.reviews()) == 1, "submitted")
				assert.Equal(t, a.closed, r.closing, "closed")
				switch {
				case !a.closed:
					assert.Same(t, r, d.cur, "the review stays open")
					assert.Len(t, r.Comments(), 1)
					assert.NotEmpty(t, r.panes, "with its panes")
					if tr.name == "another review opened" {
						assert.Contains(t, host.notes, "Finish the open review first.")
					}
				case tr.name == "another review opened":
					require.NotNil(t, d.cur, "the other review opens")
					assert.Equal(t, "git:main", d.cur.key)
				default:
					assert.Nil(t, d.cur)
				}
			})
		}
	}
}

func TestCloseWithoutCommentsDoesNotPrompt(t *testing.T) {
	d, host, r := openWithSink(t, &fakeSink{copy: agentCopy()})
	subcommand(t, d, "close")
	host.settle(t, func() bool { return true })
	assert.Empty(t, host.prompts)
	assert.True(t, r.closing)
}

func copyCopy() Copy {
	return Copy{Title: "Copy your review?", Submit: "Copy review", Discard: "Discard", Button: "Copy review"}
}

func TestPromptsOfferTheActionsThatSubmit(t *testing.T) {
	tests := []struct {
		name   string
		labels []string
		submit []string
		close  []string
	}{
		{
			name:   "none",
			submit: []string{"Copy review", "Keep reviewing"},
			close:  []string{"Copy review", "Discard", "Keep reviewing"},
		},
		{
			name:   "one",
			labels: []string{"Send to agent"},
			submit: []string{"Copy review", "Send to agent", "Keep reviewing"},
			close:  []string{"Copy review", "Send to agent", "Discard", "Keep reviewing"},
		},
		{
			name:   "two, in the order they were added",
			labels: []string{"Send to agent", "Create draft PR"},
			submit: []string{"Copy review", "Send to agent", "Create draft PR", "Keep reviewing"},
			close:  []string{"Copy review", "Send to agent", "Create draft PR", "Discard", "Keep reviewing"},
		},
	}
	for _, tt := range tests {
		for _, sub := range []string{"submit", "close"} {
			t.Run(tt.name+"/"+sub, func(t *testing.T) {
				d, host, r := openWithSink(t, &fakeSink{copy: copyCopy()})
				for _, label := range tt.labels {
					d.AddAction(diffapi.ActionConfig{Label: label, Submit: true}, &testAction{})
				}
				d.AddAction(diffapi.ActionConfig{Label: "Ask agent"}, &testAction{})
				r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
				subcommand(t, d, sub)
				host.settle(t, func() bool { return len(host.prompts) == 1 })
				want := tt.submit
				if sub == "close" {
					want = tt.close
				}
				assert.Equal(t, want, host.prompts[0].cfg.Options)
				assert.Equal(t, "Copy review", r.copy.Button, "the toolbar submits to the review's own sink")
				assert.Equal(t, []string{"Ask agent"}, d.buttonLabels(), "the toolbar shows the buttons only")
			})
		}
	}
}

func TestSubmitToAnAction(t *testing.T) {
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	review := func(summary string) diffapi.Review {
		return diffapi.Review{
			Title: "HEAD → working tree · repo", Root: root, Base: "abc123", Summary: summary,
			Comments: []diffapi.Comment{{
				Path: "a.go", File: true, Body: "Rename it",
				Start: diffapi.Position{Side: diffapi.SideNew}, End: diffapi.Position{Side: diffapi.SideNew},
			}},
		}
	}
	tests := []struct {
		name string
		// via is the subcommand whose prompt the user answers.
		via    string
		err    error
		remove bool
		want   []diffapi.Review
		closed bool
		note   string
	}{
		{
			name: "submitted", via: "submit",
			want: []diffapi.Review{review("Looks good")}, closed: true,
			note: "Review attached to your next message in the agent chat.",
		},
		{
			name: "closed", via: "close",
			want: []diffapi.Review{review("")}, closed: true,
			note: "Review attached to your next message in the agent chat.",
		},
		{
			name: "failed", via: "submit", err: errors.New("Open an agent chat to send it the review"),
			want: []diffapi.Review{review("Looks good")},
			note: "diffview: Open an agent chat to send it the review",
		},
		{
			name: "removed while the prompt is open", via: "submit", remove: true,
			note: "diffview: Send to agent is no longer available",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			own := &fakeSink{copy: copyCopy()}
			d, host, r := openWithSink(t, own)
			extra := &testAction{
				result: diffapi.Result{Message: "Review attached to your next message in the agent chat."},
				err:    tt.err,
			}
			remove := d.AddAction(diffapi.ActionConfig{Label: "Send to agent", Submit: true}, extra)
			r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
			subcommand(t, d, tt.via)
			host.settle(t, func() bool { return len(host.prompts) == 1 })
			if tt.remove {
				remove()
			}
			host.answer(t, "Send to agent", "Looks good")
			host.settle(t, func() bool { return !r.submitting })

			assert.Equal(t, tt.want, extra.reviews())
			assert.Empty(t, own.reviews(), "the review's own sink gets nothing")
			assert.Equal(t, tt.closed, r.closing, "closed")
			if !tt.closed {
				assert.Same(t, r, d.cur, "the review stays open")
				assert.Len(t, r.Comments(), 1, "with its comments")
			}
			assert.Contains(t, host.notes, tt.note)
		})
	}
}

func TestSubscribeHearsOfTheReviews(t *testing.T) {
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	review := func(summary string, comments ...diffapi.Comment) diffapi.Review {
		return diffapi.Review{
			Title: "HEAD → working tree · repo", Root: root, Base: "abc123", Summary: summary, Comments: comments,
		}
	}
	onFile := diffapi.Comment{
		Path: "a.go", File: true, Body: "Rename it",
		Start: diffapi.Position{Side: diffapi.SideNew}, End: diffapi.Position{Side: diffapi.SideNew},
	}

	d, host := newTestDiffview(t)
	_, ok := d.Current()
	assert.False(t, ok, "no review is open")
	var events []diffapi.Event
	cancel := d.Subscribe(func(ev diffapi.Event) { events = append(events, ev) })

	r := openWorkingTree(t, d, host, &fakeSink{copy: copyCopy()})
	r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
	r.SetSummary("Mostly good")
	cur, ok := d.Current()
	require.True(t, ok)
	assert.Equal(t, review("Mostly good", onFile), cur)
	again, _ := d.Current()
	assert.Equal(t, cur, again, "reading changes nothing")
	assert.Same(t, r, d.cur)

	subcommand(t, d, "close")
	host.settle(t, func() bool { return len(host.prompts) == 1 })
	host.answer(t, "Discard")
	_, ok = d.Current()
	assert.False(t, ok, "the review closed")
	assert.Equal(t, []diffapi.Event{
		{Type: diffapi.EventOpen, Review: review("")},
		{Type: diffapi.EventChange, Review: review("", onFile)},
		{Type: diffapi.EventChange, Review: review("Mostly good", onFile)},
		{Type: diffapi.EventClose, Review: review("Mostly good", onFile)},
	}, events)

	cancel()
	events = nil
	openWorkingTree(t, d, host, &fakeSink{copy: copyCopy()})
	assert.Empty(t, events, "a cancelled subscription hears nothing")
}

func TestAddComments(t *testing.T) {
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	other, err := workspaceapi.ParseURI("file:///other")
	require.NoError(t, err)
	onNew := func(line int, body string, quote ...string) diffapi.Comment {
		p := diffapi.Position{Side: diffapi.SideNew, Line: line}
		return diffapi.Comment{Path: "a.go", Author: "Agent", Start: p, End: p, Body: body, Quote: quote}
	}
	onOld := func(line int, body string) diffapi.Comment {
		p := diffapi.Position{Side: diffapi.SideOld, Line: line}
		return diffapi.Comment{Path: "a.go", Author: "Agent", Start: p, End: p, Body: body}
	}
	tests := []struct {
		name string
		// closed means no review is open.
		closed   bool
		sink     Sink
		root     workspaceapi.URI
		head     string
		comments []diffapi.Comment
		wantErrs []string
		wantErr  error
		// want is the comments of the review once they are added.
		want []diffapi.Comment
	}{
		{
			name: "added, their quotes taken from the review", root: root,
			comments: []diffapi.Comment{
				onNew(1, "Why new?"),
				{Path: "b.go", Author: "Agent", File: true, Body: "A new file."},
			},
			wantErrs: []string{"", ""},
			want: []diffapi.Comment{
				onNew(1, "Why new?", "+new"),
				{
					Path: "b.go", Author: "Agent", File: true, Body: "A new file.",
					Start: diffapi.Position{Side: diffapi.SideNew}, End: diffapi.Position{Side: diffapi.SideNew},
				},
			},
		},
		{
			name: "a quote that moved follows its lines", root: root,
			comments: []diffapi.Comment{onNew(0, "Why new?", "+new")},
			wantErrs: []string{""},
			want:     []diffapi.Comment{onNew(1, "Why new?", "+new")},
		},
		{
			name: "a quote that is gone is outdated", root: root,
			comments: []diffapi.Comment{onNew(1, "Why?", "+gone")},
			wantErrs: []string{""},
			want: []diffapi.Comment{func() diffapi.Comment {
				c := onNew(1, "Why?", "+gone")
				c.Outdated = true
				return c
			}()},
		},
		{
			name: "refused", root: root, sink: checkingSink{&fakeSink{copy: agentCopy()}},
			comments: []diffapi.Comment{
				{Path: "x.go", Author: "Agent", File: true, Body: "Where?"},
				onNew(1, "Refused"),
				onOld(1, " \n"),
				onOld(1, "Taken"),
			},
			wantErrs: []string{
				"x.go is not in the review", "comments on added lines are refused", "the comment is blank", "",
			},
			want: []diffapi.Comment{func() diffapi.Comment {
				c := onOld(1, "Taken")
				c.Quote = []string{"-old"}
				return c
			}()},
		},
		{name: "no review", closed: true, root: root, comments: []diffapi.Comment{onNew(1, "x")}, wantErr: diffapi.ErrNoReview},
		{name: "another head", root: root, head: "def456", comments: []diffapi.Comment{onNew(1, "x")}, wantErr: diffapi.ErrNoReview},
		{name: "another root", root: other, comments: []diffapi.Comment{onNew(1, "x")}, wantErr: diffapi.ErrNoReview},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host := newTestDiffview(t)
			var events []diffapi.Event
			d.Subscribe(func(ev diffapi.Event) { events = append(events, ev) })
			if !tt.closed {
				sink := tt.sink
				if sink == nil {
					sink = &fakeSink{copy: agentCopy()}
				}
				openWorkingTree(t, d, host, sink)
			}
			events = nil
			errs, err := d.AddComments(tt.root, tt.head, tt.comments)
			require.ErrorIs(t, err, tt.wantErr)
			if tt.wantErr != nil {
				assert.Empty(t, events)
				return
			}
			var got []string
			for _, e := range errs {
				msg := ""
				if e != nil {
					msg = e.Error()
				}
				got = append(got, msg)
			}
			assert.Equal(t, tt.wantErrs, got)
			cur, ok := d.Current()
			require.True(t, ok)
			assert.Equal(t, tt.want, cur.Comments)
			require.Len(t, events, 1, "one change for all the comments")
			assert.Equal(t, diffapi.EventChange, events[0].Type)
			assert.Equal(t, tt.want, events[0].Review.Comments)
		})
	}
}

func TestSubmitPromptCountsTheCommentsOfOthers(t *testing.T) {
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	d, host, r := openWithSink(t, &fakeSink{copy: agentCopy()})
	r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
	errs, err := d.AddComments(root, "", []diffapi.Comment{
		{Path: "a.go", Author: "Agent", File: true, Body: "Split it"},
		{Path: "b.go", Author: "Agent", File: true, Body: "Document it"},
	})
	require.NoError(t, err)
	assert.Equal(t, []error{nil, nil}, errs)
	subcommand(t, d, "submit")
	host.settle(t, func() bool { return len(host.prompts) == 1 })
	assert.Equal(t,
		"**Send your review to the agent?**\n\n3 comments on 2 files, 2 from Agent. They go with your next message.",
		host.prompts[0].cfg.Message)
}

// testAction is an action that records the reviews it runs on, waits
// for release when it is set, and answers with result and err.
type testAction struct {
	result  diffapi.Result
	err     error
	release chan struct{}
	mu      sync.Mutex
	ran     []diffapi.Review
}

func (a *testAction) Run(_ context.Context, r diffapi.Review) (diffapi.Result, error) {
	a.mu.Lock()
	a.ran = append(a.ran, r)
	a.mu.Unlock()
	if a.release != nil {
		<-a.release
	}
	return a.result, a.err
}

func (a *testAction) runs() int {
	return len(a.reviews())
}

func (a *testAction) reviews() []diffapi.Review {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.ran)
}

func TestActionsAddButtonsToTheToolbar(t *testing.T) {
	clickExtra := func(t *testing.T, r *review) {
		t.Helper()
		x, _, ok := r.toolbar.ExtraButtonPosition(0)
		require.True(t, ok, "the toolbar shows the button")
		for _, key := range []term.Key{term.MouseLeft, term.MouseRelease} {
			r.toolbar.Handle(term.Event{Type: term.EventMouse, Key: key, MouseX: x})
		}
	}
	tests := []struct {
		name   string
		action *testAction
		// twice clicks again while the first run waits; remove removes
		// the action while it runs.
		twice, remove bool
		wantRuns      int
		note          string
		// copied is the address of the result, which host_link copies.
		copied []string
	}{
		{
			name:     "a result",
			action:   &testAction{result: diffapi.Result{Message: "The agent is reviewing it in a new chat."}},
			wantRuns: 1, note: "The agent is reviewing it in a new chat.",
		},
		{
			name: "a result with an address",
			action: &testAction{result: diffapi.Result{
				Message: "Lint started.", URL: "https://ci.example.com/runs/7",
			}},
			wantRuns: 1, note: "Lint started.", copied: []string{"https://ci.example.com/runs/7"},
		},
		{
			name:     "an error",
			action:   &testAction{err: errors.New("review_agent: no agent skill named rev")},
			wantRuns: 1, note: "Ask agent: review_agent: no agent skill named rev",
		},
		{
			name: "a click while it runs is ignored", twice: true,
			action:   &testAction{result: diffapi.Result{Message: "Done"}, release: make(chan struct{})},
			wantRuns: 1, note: "Done",
		},
		{
			name: "removed while it runs", remove: true,
			action:   &testAction{result: diffapi.Result{Message: "Done"}, release: make(chan struct{})},
			wantRuns: 1, note: "Done",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host, r := openWithSink(t, &fakeSink{copy: agentCopy()})
			remove := d.AddAction(diffapi.ActionConfig{Label: "Ask agent"}, tt.action)
			r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
			clickExtra(t, r)
			if tt.twice {
				require.Eventually(t, func() bool { return tt.action.runs() == 1 }, 5*time.Second, time.Millisecond)
				clickExtra(t, r)
			}
			if tt.remove {
				remove()
				_, _, ok := r.toolbar.ExtraButtonPosition(0)
				assert.False(t, ok, "the button is gone")
			}
			if tt.action.release != nil {
				close(tt.action.release)
			}
			host.settle(t, func() bool { return slices.Contains(host.notes, tt.note) })
			assert.Equal(t, tt.wantRuns, tt.action.runs())
			assert.Equal(t, "Rename it", tt.action.reviews()[0].Comments[0].Body, "it runs on the review as it is")
			assert.Equal(t, tt.copied, host.texts)
			assert.Same(t, r, d.cur, "the review stays open")
		})
	}
}

func TestOpenWhileAReviewHasComments(t *testing.T) {
	sink := &fakeSink{copy: agentCopy()}
	d, host, r := openWithSink(t, sink)
	r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
	assert.ErrorIs(t, d.Open(Request{Source: d.GitSource("main", "")}), ErrReviewOpen)
	assert.Same(t, r, d.cur)

	other := &fakeSink{copy: Copy{Button: "Copy review"}}
	closed := 0
	r.onClose = func() { closed++ }
	require.NoError(t, d.Open(Request{Source: d.GitSource("", ""), Sink: other}),
		"opening the open review again")
	assert.Equal(t, 1, closed, "tells the request it replaces that it is done")
	assert.Same(t, other, r.sink, "sends the review where the new request says")
	host.settle(t, func() bool { return r.copy.Button == "Copy review" })
}

func TestOpenRestoresTheReviewOfTheRequest(t *testing.T) {
	host := newTestHost(DefaultConfig())
	host.b.Resize(120, 40)
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	d, err := New(host, root, newFakeRevisions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	want := diffview.Review{Summary: "Fine", Comments: []diffview.Comment{{
		Anchor: diffview.Anchor{Path: "a.go", Start: diffview.Position{Side: diffview.SideNew, Line: 1},
			End: diffview.Position{Side: diffview.SideNew, Line: 1}},
		Body: "Why?", Quote: []string{"+new"},
	}}}
	closed := false
	require.NoError(t, d.Open(Request{
		Source: d.GitSource("", "agent"), Review: want, OnClose: func() { closed = true },
	}))
	host.settle(t, func() bool { return d.cur != nil && d.cur.Files()[0].State == diffview.FileLoaded })
	got := d.cur.Review()
	require.Len(t, got.Comments, 1)
	got.Comments[0].ID = 0
	assert.Equal(t, want, got)
	assert.Contains(t, d.cur.panes[0].URI().String(), "review=agent", "a review with an id has resources of its own")

	subcommand(t, d, "close")
	host.settle(t, func() bool { return len(host.prompts) == 1 })
	host.answer(t, "Discard")
	assert.True(t, closed, "the request hears that the review closed")
}

func TestOpenReportsToOnOpen(t *testing.T) {
	host := newTestHost(DefaultConfig())
	host.b.Resize(120, 40)
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	revs := newFakeRevisions()
	d, err := New(host, root, revs)
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })

	var reports []error
	onOpen := func(err error) { reports = append(reports, err) }
	require.NoError(t, d.Open(Request{Source: d.GitSource("", "agent"), OnOpen: onOpen}))
	host.settle(t, func() bool { return !d.opening })
	require.NotNil(t, d.cur)
	assert.Equal(t, []error{nil}, reports)

	require.NoError(t, d.Open(Request{Source: d.GitSource("", "agent"), OnOpen: onOpen}),
		"opening the open review again")
	assert.Equal(t, []error{nil, nil}, reports)

	d.closeReview(d.cur, true)
	revs.files = nil
	reports = nil
	require.NoError(t, d.Open(Request{Source: d.GitSource("", "agent"), OnOpen: onOpen}))
	host.settle(t, func() bool { return !d.opening })
	require.Len(t, reports, 1)
	require.ErrorIs(t, reports[0], ErrNoChanges)
	assert.EqualError(t, reports[0], "no changes in HEAD → working tree · repo")
	assert.Empty(t, host.notes, "a request that hears the outcome reports it")
}

func TestMarkdownSinkCopiesTheReview(t *testing.T) {
	d, host, r := openWithSink(t, nil)
	assert.Equal(t, "Copy review", r.copy.Button, "a review without a sink is copied")
	r.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
	subcommand(t, d, "submit")
	host.settle(t, func() bool { return len(host.prompts) == 1 })
	assert.Equal(t, "**Copy your review?**\n\n1 comment on 1 file. They're copied as Markdown, ready to paste anywhere.",
		host.prompts[0].cfg.Message)
	host.answer(t, "Copy review", "")
	host.settle(t, func() bool { return d.cur == nil })
	require.Len(t, host.texts, 1)
	assert.Equal(t, "## HEAD → working tree · repo\n\n### a.go\n\nRename it\n", host.texts[0])
	assert.Contains(t, host.notes, "Review copied as Markdown.")
}

func TestCheckerRefusesComments(t *testing.T) {
	d, host, r := openWithSink(t, checkingSink{&fakeSink{copy: agentCopy()}})
	r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, lineRow(0, diffview.LineAdd))})
	err := d.HandleCommand(context.Background(), textapi.Command{Name: commandName, Args: []string{"comment"}})
	assert.EqualError(t, err, "comments on added lines are refused")
	assert.Nil(t, r.composer)

	r.panes[0].SetCursorAtScroll(term.Coordinates{Y: rowWhere(t, r, lineRow(0, diffview.LineDel))})
	press(t, host, "c")
	assert.NotNil(t, r.composer, "a comment on a deleted line is taken")
}

func TestOpenHandsTargetsToTheCheckouts(t *testing.T) {
	tests := []struct {
		arg     string
		want    Ref
		wantErr string
	}{
		{arg: "https://hub.test/acme/widget/pr/1", want: Ref{Pull: &PullRef{
			Provider: vctrlcmd.ProviderGitHub, Host: "hub.test", Slug: "acme/widget", Number: 1,
		}}},
		{arg: "#12", want: Ref{Pull: &PullRef{Number: 12}}},
		{arg: "main...feature", want: Ref{Range: "main...feature"}},
		{arg: "", want: Ref{}},
		{
			arg: "https://hub.test/acme/widget",
			wantErr: "That's a repository, not a pull request: paste a pull request's address, " +
				"or review a range such as main...HEAD.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.arg, func(t *testing.T) {
			d, host, c := newCheckoutDiffview(t)
			err := d.HandleCommand(context.Background(), textapi.Command{Name: commandName, Args: strings.Fields(tt.arg)})
			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				assert.Empty(t, c.calls)
				return
			}
			require.NoError(t, err)
			host.settle(t, func() bool { return true })
			assert.Equal(t, []checkoutCall{{arg: tt.arg, ref: tt.want}}, c.calls)
			assert.Nil(t, d.cur, "the checkouts open the review")
		})
	}
}

func TestOpenAsksToCloseACommentedReviewBeforeTheCheckout(t *testing.T) {
	d, host, c := newCheckoutDiffview(t)
	require.NoError(t, d.Open(Request{Source: d.GitSource("", ""), Sink: &fakeSink{copy: agentCopy()}}))
	host.settle(t, func() bool { return d.cur != nil })
	d.cur.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")

	subcommand(t, d, "https://hub.test/acme/widget/pr/1")
	host.settle(t, func() bool { return len(host.prompts) == 1 })
	assert.Empty(t, c.calls, "nothing is checked out before the review closes")
	host.answer(t, "Discard review")
	assert.Len(t, c.calls, 1)
}

func TestOpenTheTargetOfTheOpenReviewShowsIt(t *testing.T) {
	d, host, c := newCheckoutDiffview(t)
	lease := &fakeLease{msg: "Back on main."}
	require.NoError(t, d.Open(Request{Source: d.GitSource("", "hub.test/acme/widget#1"), Target: "#1", Lease: lease}))
	host.settle(t, func() bool { return d.cur != nil })
	d.cur.AddComment(diffview.Anchor{Path: "a.go", File: true}, "Rename it")
	subcommand(t, d, "#1")
	host.settle(t, func() bool { return true })
	assert.Empty(t, host.prompts)
	assert.Len(t, c.calls, 1)
	assert.Equal(t, "hub.test/acme/widget#1", d.Reviewing())
	assert.Zero(t, lease.released(), "the checkout stays")
}

func TestCloseReleasesTheLease(t *testing.T) {
	tests := []struct {
		name  string
		close func(t *testing.T, d *Diffview)
		want  int
		note  string
	}{
		{name: "close", close: func(t *testing.T, d *Diffview) { subcommand(t, d, "close") }, want: 1, note: "Back on main."},
		{name: "restore", close: func(t *testing.T, d *Diffview) { subcommand(t, d, "restore") }, want: 1, note: "Back on main."},
		{name: "another target", close: func(t *testing.T, d *Diffview) { subcommand(t, d, "main") }, want: 1, note: "Back on main."},
		{name: "the workspace closes", close: func(_ *testing.T, d *Diffview) { _ = d.Close() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host, _ := newCheckoutDiffview(t)
			lease := &fakeLease{msg: "Back on main."}
			require.NoError(t, d.Open(Request{Source: d.GitSource("", "hub.test/acme/widget#1"), Target: "#1", Lease: lease}))
			host.settle(t, func() bool { return d.cur != nil })
			tt.close(t, d)
			<-d.Releasing()
			host.settle(t, func() bool { return true })
			assert.Equal(t, tt.want, lease.released())
			if tt.note != "" {
				assert.Contains(t, host.notes, tt.note)
			}
		})
	}
}

func TestRestoreSubcommand(t *testing.T) {
	d, host, c := newCheckoutDiffview(t)
	subcommand(t, d, "restore")
	host.settle(t, func() bool { return true })
	assert.Equal(t, 1, c.restores)
}

func TestRefreshBringsARefresherUpToDate(t *testing.T) {
	d, host, _ := newCheckoutDiffview(t)
	src := &refreshingSource{GitSource: d.GitSource("", "hub.test/acme/widget#1"), sink: &fakeSink{copy: Copy{Button: "Post"}}}
	require.NoError(t, d.Open(Request{Source: src}))
	host.settle(t, func() bool { return d.cur != nil })
	subcommand(t, d, "refresh")
	host.settle(t, func() bool { return !d.refreshing })
	assert.Same(t, src.sink, d.cur.sink)
	host.settle(t, func() bool { return d.cur.copy.Button == "Post" })

	src.err = NotPostable("#1 has new commits: refresh once your changes are committed or stashed.")
	subcommand(t, d, "refresh")
	host.settle(t, func() bool { return !d.refreshing })
	assert.Contains(t, host.notes, "#1 has new commits: refresh once your changes are committed or stashed.")
}

// gatedSource is a GitSource that reads its changes, and loads each file,
// once told to go on.
type gatedSource struct {
	*GitSource
	read  chan error
	files map[string]chan struct{}
}

func newGatedSource(d *Diffview) *gatedSource {
	return &gatedSource{
		GitSource: d.GitSource("", ""), read: make(chan error),
		files: map[string]chan struct{}{"a.go": make(chan struct{}), "b.go": make(chan struct{})},
	}
}

func (s *gatedSource) Read(ctx context.Context) (Changes, error) {
	select {
	case err := <-s.read:
		if err != nil {
			return Changes{}, err
		}
		return s.GitSource.Read(ctx)
	case <-ctx.Done():
		return Changes{}, ctx.Err()
	}
}

func (s *gatedSource) Load(
	ctx context.Context, r vctrl.Range, f vctrl.FileChange, cfg Config,
) (diffview.FileData, error) {
	select {
	case <-s.files[f.Path()]:
		return s.GitSource.Load(ctx, r, f, cfg)
	case <-ctx.Done():
		return diffview.FileData{}, ctx.Err()
	}
}

// openGated opens a review of a gatedSource whose changes it read.
func openGated(t *testing.T) (*Diffview, *testHost, *gatedSource) {
	t.Helper()
	d, host, _ := newCheckoutDiffview(t)
	src := newGatedSource(d)
	require.NoError(t, d.Open(Request{Source: src}))
	src.read <- nil
	host.settle(t, func() bool { return d.cur != nil })
	return d, host, src
}

func TestLoadingWhileTheChangesAreRead(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want []string
	}{
		{name: "until the file under the cursor loads", want: []string{readingChanges}},
		{name: "until reading them fails", err: errors.New("no such revision"), want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host, _ := newCheckoutDiffview(t)
			src := newGatedSource(d)
			require.NoError(t, d.Open(Request{Source: src}))
			assert.Equal(t, []string{readingChanges}, host.loading)
			src.read <- tt.err
			host.settle(t, func() bool { return !d.opening })
			assert.Equal(t, tt.want, host.loading)
		})
	}
}

func TestLoadingFollowsTheFileUnderTheCursor(t *testing.T) {
	loaded := func(d *Diffview, i int) func() bool {
		return func() bool { return d.cur.Files()[i].State == diffview.FileLoaded }
	}
	t.Run("the file the cursor is on", func(t *testing.T) {
		d, host, src := openGated(t)
		close(src.files["a.go"])
		host.settle(t, loaded(d, 0))
		assert.Empty(t, host.loading, "b.go loads out of the way")

		subcommand(t, d, "next", "file")
		assert.Equal(t, []string{readingChanges}, host.loading, "b.go")
		close(src.files["b.go"])
		host.settle(t, loaded(d, 1))
		assert.Empty(t, host.loading)
	})
	t.Run("a review that closes", func(t *testing.T) {
		d, host, _ := openGated(t)
		require.Equal(t, []string{readingChanges}, host.loading)
		d.closeReview(d.cur, true)
		assert.Empty(t, host.loading)
	})
}

func TestLoadingWhileTheReviewRefreshes(t *testing.T) {
	tests := []struct {
		name    string
		refresh func(d *Diffview) error
		want    []string
	}{
		{
			name:    "as the user asked",
			refresh: func(d *Diffview) error { return d.refresh(true) },
			want:    []string{"Refreshing the review…"},
		},
		{
			name:    "after a file is saved",
			refresh: func(d *Diffview) error { return d.refresh(false) },
			want:    []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, host, src := openGated(t)
			close(src.files["a.go"])
			close(src.files["b.go"])
			host.settle(t, func() bool { return len(host.loading) == 0 })
			require.NoError(t, tt.refresh(d))
			assert.Equal(t, tt.want, host.loading)
			src.read <- nil
			host.settle(t, func() bool { return !d.refreshing })
			assert.Empty(t, host.loading, "the files show what they showed as they load again")
		})
	}
}

func TestFilesThatLoadTogetherShowAtOnce(t *testing.T) {
	d, host, src := openGated(t)
	r := d.cur
	// as after showing files of a massive diff
	r.loads.pause = 50 * time.Millisecond
	changes, onChange := 0, r.OnChange
	r.OnChange = func(c diffview.Change) {
		if c&diffview.ChangeRows != 0 {
			changes++
		}
		onChange(c)
	}
	close(src.files["a.go"])
	close(src.files["b.go"])
	host.settle(t, func() bool {
		return r.Files()[0].State == diffview.FileLoaded && r.Files()[1].State == diffview.FileLoaded
	})
	assert.Equal(t, 1, changes)
}

type checkoutCall struct {
	arg string
	ref Ref
}

type fakeCheckouts struct {
	calls    []checkoutCall
	restores int
}

func (c *fakeCheckouts) Checkout(arg string, ref Ref) error {
	c.calls = append(c.calls, checkoutCall{arg: arg, ref: ref})
	return nil
}

func (c *fakeCheckouts) Restore() error {
	c.restores++
	return nil
}

type fakeLease struct {
	msg string
	n   atomic.Int32
}

func (l *fakeLease) Release(context.Context) (string, error) {
	l.n.Add(1)
	return l.msg, nil
}

func (l *fakeLease) released() int {
	return int(l.n.Load())
}

type refreshingSource struct {
	*GitSource
	sink Sink
	err  error
}

func (s *refreshingSource) Refresh(context.Context) (Sink, error) {
	return s.sink, s.err
}

func newCheckoutDiffview(t *testing.T) (*Diffview, *testHost, *fakeCheckouts) {
	t.Helper()
	host := newTestHost(DefaultConfig())
	host.b.Resize(120, 40)
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	d, err := New(host, root, newFakeRevisions())
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	c := &fakeCheckouts{}
	d.SetCheckouts(MultiSource{
		Providers:  []PullProvider{&fakeProvider{kind: vctrlcmd.ProviderGitHub}},
		RemoteName: "origin",
	}, c)
	return d, host, c
}
