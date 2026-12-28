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

package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/tcell/v3"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/handler/handlertest"
	"unstable.build/rune/internal/handler/quickmenu"
	"unstable.build/rune/internal/ide"
	"unstable.build/rune/internal/ide/hostenv"
	"unstable.build/rune/internal/ide/idepkg/pkgtrust"
	"unstable.build/rune/internal/sounds"
	"unstable.build/rune/internal/term/gui"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/textrpc"
)

// fakeHandler counts calls to each tui.Handler method so tests can
// assert delegation behavior.
type fakeHandler struct {
	resizeCalls    int
	lastResizeW    int
	lastResizeH    int
	drawCalls      int
	cursorCalls    int
	selectionCalls int
	handleCalls    int
	lastEv         term.Event

	cursorCoord term.Coordinates
	cursorStyle term.CursorStyle
	cursorShow  bool

	selectionText string
	selectionOK   bool

	handleExit    bool
	handleHandled bool
}

func (f *fakeHandler) Resize(w, h int) {
	f.resizeCalls++
	f.lastResizeW = w
	f.lastResizeH = h
}

func (f *fakeHandler) Draw(term.Writer) { f.drawCalls++ }

func (f *fakeHandler) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	f.cursorCalls++
	return f.cursorCoord, f.cursorStyle, f.cursorShow
}

func (f *fakeHandler) Selection() (string, bool) {
	f.selectionCalls++
	return f.selectionText, f.selectionOK
}

func (f *fakeHandler) Handle(ev term.Event) (exit, handled bool) {
	f.handleCalls++
	f.lastEv = ev
	return f.handleExit, f.handleHandled
}

func TestBootstrapHandlerDelegates(t *testing.T) {
	inner := &fakeHandler{
		cursorCoord:   term.Coordinates{X: 3, Y: 4},
		cursorShow:    true,
		selectionText: "selected",
		selectionOK:   true,
		handleHandled: true,
	}
	b := &bootstrapHandler{inner: inner}

	b.Resize(80, 24)
	require.Equal(t, 1, inner.resizeCalls)
	require.Equal(t, 80, inner.lastResizeW)
	require.Equal(t, 24, inner.lastResizeH)

	b.Draw(nil)
	require.Equal(t, 1, inner.drawCalls)

	c, _, show := b.Cursor()
	require.Equal(t, 1, inner.cursorCalls)
	require.Equal(t, term.Coordinates{X: 3, Y: 4}, c)
	require.True(t, show)

	sel, ok := b.Selection()
	require.Equal(t, 1, inner.selectionCalls)
	require.Equal(t, "selected", sel)
	require.True(t, ok)

	ev := term.Event{Type: term.EventKey}
	exit, handled := b.Handle(ev)
	require.Equal(t, 1, inner.handleCalls)
	require.Equal(t, ev, inner.lastEv)
	require.False(t, exit)
	require.True(t, handled)
}

func TestBootstrapHandlerPointerLeaves(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		realIDE *ide.IDE
	}{
		{name: "bootstrapping"},
		{name: "configured", realIDE: &ide.IDE{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, size := range [][2]int{{60, 15}, {1, 1}} {
				inner := &fakeHandler{handleHandled: true}
				b := &bootstrapHandler{inner: inner, realIDE: tt.realIDE}
				handlertest.RunPointerLeaves(t, b, size[0], size[1])
			}
		})
	}
}

func TestBootstrapHandlerPointerLeavesConfiguredIDE(t *testing.T) {
	b := newConfiguredBootstrapForEnvTest(t, configFilename,
		"editor:\n  mode: modal\n", t.TempDir())
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, size := range [][2]int{{60, 15}, {1, 1}} {
		handlertest.RunPointerLeaves(t, b, size[0], size[1])
	}
}

func TestBootstrapHandlerForwardsPointerLeave(t *testing.T) {
	t.Parallel()
	leaves := []term.Event{
		{Type: term.EventMouse, MouseX: -1, MouseY: 5},
		{Type: term.EventMouse, MouseX: 60, MouseY: 5},
		{Type: term.EventMouse, MouseX: 30, MouseY: -340},
		{Type: term.EventMouse, MouseX: 340, MouseY: 340},
	}
	tests := []struct {
		name    string
		realIDE *ide.IDE
	}{
		{name: "bootstrapping"},
		{name: "configured", realIDE: &ide.IDE{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, leave := range leaves {
				inner := &fakeHandler{handleHandled: true}
				b := &bootstrapHandler{inner: inner, realIDE: tt.realIDE}
				b.Resize(60, 15)
				exit, handled := b.Handle(leave)
				require.False(t, exit, "a pointer leave must not exit")
				require.True(t, handled)
				require.Equal(t, 1, inner.handleCalls,
					"the leave must reach the inner handler")
				require.Equal(t, leave, inner.lastEv,
					"the leave must be forwarded unchanged")
			}
		})
	}
}

func TestBootstrapHandlerSwapInner(t *testing.T) {
	a := &fakeHandler{}
	b := &fakeHandler{}
	bh := &bootstrapHandler{inner: a, chosenEditor: editorVim}
	bh.inner = b

	ev := term.Event{Type: term.EventKey}
	_, _ = bh.Handle(ev)
	require.Equal(t, 0, a.handleCalls, "old inner should not receive events after swap")
	require.Equal(t, 1, b.handleCalls, "new inner should receive events after swap")

	_, _ = bh.Handle(ev)
	require.Equal(t, 2, b.handleCalls)
}

func TestBootstrapHandlerResizesAfterSwap(t *testing.T) {
	pre := &fakeHandler{}
	post := &fakeHandler{}

	bh := &bootstrapHandler{inner: pre}
	bh.Resize(120, 40)
	require.Equal(t, 1, pre.resizeCalls)
	require.Equal(t, 120, pre.lastResizeW)
	require.Equal(t, 40, pre.lastResizeH)

	// Simulate the post-swap assignment + explicit Resize that
	// performSwap does for the configured IDE.
	bh.inner = post
	if bh.lastResizeW > 0 && bh.lastResizeH > 0 {
		bh.inner.Resize(bh.lastResizeW, bh.lastResizeH)
	}
	require.Equal(t, 1, post.resizeCalls, "new inner must be Resized after swap")
	require.Equal(t, 120, post.lastResizeW)
	require.Equal(t, 40, post.lastResizeH)
}

func TestQuickMenuCellsWithoutButtons(t *testing.T) {
	b := &bootstrapHandler{}
	require.Zero(t, b.quickMenuCells(),
		"an empty quick menu must not reserve a grid column")
}

func TestQuickMenuUnavailableWithoutButtons(t *testing.T) {
	b := &bootstrapHandler{publishEvent: func(term.Event) bool { return true }}
	require.False(t, b.quickMenuAvailable())

	b.setQuickMenuVisible(true)
	require.False(t, b.quickMenuVisible())
	require.Zero(t, b.quickMenuCells())
}

func TestReadQuickMenuKeepsValidEntries(t *testing.T) {
	const idle = "file:///terminal.png"
	terminal := `{"sprite": {"idle": "` + idle + `"}, "title": "New Terminal", "command": "terminalnew"}`
	wantButtons := []ide.QuickMenuButton{{Title: "New Terminal", Command: []string{"terminalnew"},
		Sprite: ide.QuickMenuSprite{Idle: idle, Hover: idle, Pressed: idle}}}
	tests := []struct {
		name        string
		config      string
		wantButtons []ide.QuickMenuButton
		wantSounds  quickmenu.Sounds
	}{
		{
			name: "invalid buttons are dropped",
			config: `config["gui"]["quick_menu"] = [` + terminal + `, ` +
				`{"command": "help"}]`,
			wantButtons: wantButtons,
		},
		{
			name: "a sound from sounds is kept and an unknown one plays none",
			config: `config["gui"]["quick_menu"] = [` + terminal + `]` + "\n" +
				`config["sounds"]["tick"] = "/tick.wav"` + "\n" +
				`config["gui"]["quick_menu_sounds"] = {"hover": "tick", "click": "tikc"}`,
			wantButtons: wantButtons,
			wantSounds:  quickmenu.Sounds{Hover: "tick"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.star")
			require.NoError(t, os.WriteFile(path, []byte(tt.config+"\n"), 0o644))
			buttons, soundNames := readQuickMenu(path)
			assert.Equal(t, tt.wantButtons, buttons)
			assert.Equal(t, tt.wantSounds, soundNames)
		})
	}
}

func TestNewQuickMenuBarPlaysTheConfiguredSounds(t *testing.T) {
	idle := "file:///nonexistent/help.png"
	menu := []ide.QuickMenuButton{{Title: "Help", Command: []string{"help"},
		Sprite: ide.QuickMenuSprite{Idle: idle, Hover: idle, Pressed: idle}}}
	var played, activated []string
	bar := newQuickMenuBar(menu, quickmenu.Sounds{Hover: "tick", Click: "clack"},
		imageuri.NewCache(storagestub.NewInMemoryService()), func(term.Event) bool { return true },
		sounds.PlayerFunc(func(name string) { played = append(played, name) }),
		func(id string) { activated = append(activated, id) })
	t.Cleanup(func() { assert.NoError(t, bar.Close()) })
	bar.Resize(80, 24)

	for _, ev := range []term.Event{
		{Type: term.EventMouse, MouseX: 76, MouseY: 4},
		{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 76, MouseY: 4},
		{Type: term.EventMouse, Key: term.MouseRelease, MouseX: 76, MouseY: 4},
	} {
		bar.Handle(ev)
	}
	assert.Equal(t, []string{"tick", "clack"}, played)
	assert.Equal(t, []string{"help"}, activated)
}

type quickMenuImageWriter struct {
	term.Writer
	img image.Image
}

func (w *quickMenuImageWriter) DrawImage(img term.Image) bool {
	w.img = img.Src
	return true
}

func TestQuickMenuKeepsStockArtworkAcrossThemes(t *testing.T) {
	original := tcell.GetColorValues()
	t.Cleanup(func() { tcell.SetColorValues(original) })
	cfg := mustLoadConfig(t, filepath.Join(t.TempDir(), "config.star"))
	guiCfg, err := cfg.GetConfig("gui")
	require.NoError(t, err)
	themes := getGUIColorThemes(nil, guiCfg)
	buttons := ide.QuickMenuButtons(cfg)
	require.NotEmpty(t, buttons)
	menu := buttons[:1]
	images := imageuri.NewCache(storagestub.NewInMemoryService())
	idle := menu[0].Sprite.Idle
	read := images.Refresh(t.Context(), []imageuri.Spec{{URI: idle}}, nil)
	images.Install(read)
	b := &bootstrapHandler{inner: &fakeHandler{}}
	b.quickMenuBar = newQuickMenuBar(menu, quickmenu.Sounds{}, images,
		func(term.Event) bool { return true }, nil, nil)
	t.Cleanup(func() { assert.NoError(t, b.quickMenuBar.Close()) })
	g, err := gui.New(b, gui.WithColorThemes("", themes))
	require.NoError(t, err)
	t.Cleanup(func() { _ = g.Close() })
	b.attachGUI(g, false)
	b.Resize(80, 24)
	draw := func() image.Image {
		w := &quickMenuImageWriter{Writer: term.NewStringWriter(80, 24)}
		b.Draw(w)
		require.NotNil(t, w.img)
		return w.img
	}
	stock := read.Images[idle].Image
	require.NotNil(t, stock)
	require.Same(t, stock, draw())
	for name := range themes {
		_, err := g.SetTheme(name)
		require.NoError(t, err)
		assert.Same(t, stock, draw(), name)
	}
}

func TestQuickMenuHidesWhileTheIDELoadsItsImages(t *testing.T) {
	red := color.NRGBA{R: 255, A: 255}
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, red)
	var spritePNG bytes.Buffer
	require.NoError(t, png.Encode(&spritePNG, img))
	gate := make(chan struct{})
	var release sync.Once
	open := func() { release.Do(func() { close(gate) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The frame image keeps the IDE loading; the sprite is at hand.
		if r.URL.Path == "/frame.png" {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(spritePNG.Bytes())
	}))
	t.Cleanup(srv.Close)
	// Before srv.Close, which waits for the requests in flight.
	t.Cleanup(open)

	spriteURI := srv.URL + "/open.png"
	b := newConfiguredBootstrapForEnvTest(t, configFilename, "editor:\n  mode: modal\n"+
		"browser:\n  window_manager:\n    frame_charset:\n      graphics:\n"+
		"        topleft: "+srv.URL+"/frame.png\n"+
		"gui:\n  quick_menu:\n    - {title: Open Project, command: workspaceopen, "+
		"sprite: {idle: "+spriteURI+"}}\n", t.TempDir())
	// draw reports whether the frame drew the sprite, and whether the IDE
	// covered the screen.
	draw := func() (sprite, loading bool) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.Resize(80, 24)
		w := &quickMenuImageWriter{Writer: term.NewStringWriter(80, 24)}
		b.Draw(w)
		sprite = w.img != nil && color.NRGBAModel.Convert(w.img.At(0, 0)) == red
		return sprite, b.realIDE.LoadingImages()
	}

	b.images.Prefetch(t.Context(), []imageuri.Spec{{URI: spriteURI}})
	// The bar's own wait for the sprite wakes along with Prefetch's.
	time.Sleep(100 * time.Millisecond)
	drew, loading := draw()
	assert.True(t, loading, "the IDE covers the screen while its images load")
	assert.False(t, drew, "the quick menu hides under the cover")

	open()
	require.Eventually(t, func() bool {
		sprite, loading := draw()
		return sprite && !loading
	}, 10*time.Second, 10*time.Millisecond, "the quick menu shows once the images are in")
}

func TestQuickMenuToggleReservesColumnAndRoutesClicks(t *testing.T) {
	stub := stubOpenPanel(t)
	b := newConfiguredBootstrapForEnvTest(t, configStarFilename,
		`config["gui"]["quick_menu"] = [`+
			`{"title": "Open Project", "command": "workspaceopen", `+
			`"sprite": {"idle": "file:///nonexistent/open.png"}},`+
			`]`+"\n", t.TempDir())
	require.NotNil(t, b.quickMenuBar)
	assert.True(t, b.quickMenuVisible(), "Rune draws the bar on every platform")
	assert.Equal(t, quickMenuColumnCells, b.realIDE.RightInset())
	require.NoError(t, b.subscribeQuickMenuCommand(b.realIDE))
	toggle := func() error {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.realIDE.DispatchCommand(cmdQuickMenu)
	}

	handle := func(key term.Key, x, y int) bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		_, handled := b.Handle(term.Event{Type: term.EventMouse, Key: key, MouseX: x, MouseY: y})
		return handled
	}
	b.mu.Lock()
	b.Resize(80, 24)
	b.mu.Unlock()
	// The bar fills the last 5 columns from row 3, and the first button
	// is right below its top.
	require.True(t, handle(term.MouseLeft, 76, 4))
	require.True(t, handle(term.MouseRelease, 76, 4))
	require.Len(t, stub.opts, 1, "the click must run the button's command")
	assert.Equal(t, appMenuPanelCommands["workspaceopen"], stub.opts[0])

	require.NoError(t, toggle())
	assert.Zero(t, b.realIDE.RightInset())
	handle(term.MouseLeft, 76, 4)
	handle(term.MouseRelease, 76, 4)
	assert.Len(t, stub.opts, 1, "a hidden bar must not take clicks")

	require.NoError(t, toggle())
	assert.Equal(t, quickMenuColumnCells, b.realIDE.RightInset())
	require.True(t, handle(term.MouseLeft, 76, 4))
	require.True(t, handle(term.MouseRelease, 76, 4))
	require.Len(t, stub.opts, 2)
	assert.Equal(t, appMenuPanelCommands["workspaceopen"], stub.opts[1])
}

func TestQuickMenuPanelCommandPrefillsPromptWithoutOpenPanel(t *testing.T) {
	stub := stubOpenPanel(t)
	stub.unavailable = true
	b := newConfiguredBootstrapForEnvTest(t, configFilename, "editor:\n  mode: modal\n"+
		"animations:\n  intro: false\n  loading_workspace: false\n  open_workspace: false\n"+
		"gui:\n  quick_menu:\n    - {title: Open Project, command: workspaceopen, "+
		"sprite: {idle: file:///nonexistent/open.png}}\n", t.TempDir())
	render := func() string {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.Resize(80, 24)
		w := term.NewStringWriter(80, 24)
		b.Draw(w)
		require.NoError(t, w.Flush())
		return w.String()
	}
	require.NotContains(t, render(), "workspaceopen")

	b.mu.Lock()
	_, pressed := b.Handle(term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 76, MouseY: 4})
	_, released := b.Handle(term.Event{Type: term.EventMouse, Key: term.MouseRelease, MouseX: 76, MouseY: 4})
	b.mu.Unlock()
	require.True(t, pressed && released, "the click must land on the button")

	assert.Empty(t, stub.opts, "there is no native panel to show")
	require.Eventually(t, func() bool {
		return strings.Contains(render(), "workspaceopen ")
	}, 10*time.Second, 10*time.Millisecond,
		"the command prompt must open pre-typed with the command")
}

// pointingHandler shows the text pointer for every mouse event.
type pointingHandler struct{ fakeHandler }

func (p *pointingHandler) Handle(ev term.Event) (exit, handled bool) {
	term.SetPointerShape(ev, term.PointerText)
	return p.fakeHandler.Handle(ev)
}

func TestQuickMenuBarRoutesTheMouse(t *testing.T) {
	inner := &pointingHandler{}
	idle := "file:///nonexistent/help.png"
	menu := []ide.QuickMenuButton{{Title: "Help", Command: []string{"help"},
		Sprite: ide.QuickMenuSprite{Idle: idle, Hover: idle, Pressed: idle}}}
	publish := func(term.Event) bool { return true }
	b := &bootstrapHandler{
		inner:        inner,
		storage:      storagestub.NewInMemoryService(),
		publishEvent: publish,
		quickMenu:    menu,
		quickMenuBar: newQuickMenuBar(menu, quickmenu.Sounds{}, nil, publish,
			sounds.Silent, func(string) {}),
	}
	t.Cleanup(func() { assert.NoError(t, b.Close()) })
	b.Resize(80, 24)

	steps := []struct {
		name          string
		key           term.Key
		x, y          int
		handled       bool
		reachesIDE    bool
		shape         term.PointerShape
		hideBeforeHit bool
	}{
		{name: "a motion over the bar", x: 76, y: 4,
			reachesIDE: true, shape: term.PointerLink},
		{name: "a motion over the editor", x: 10, y: 10,
			reachesIDE: true, shape: term.PointerText},
		{name: "a press on a button", key: term.MouseLeft, x: 76, y: 4,
			handled: true, shape: term.PointerLink},
		{name: "its drag off the button", key: term.MouseLeft, x: 10, y: 10,
			handled: true},
		{name: "its release off the button", key: term.MouseRelease, x: 10, y: 10,
			handled: true},
		{name: "a press in the editor", key: term.MouseLeft, x: 10, y: 10,
			reachesIDE: true, shape: term.PointerText},
		{name: "its release over the bar", key: term.MouseRelease, x: 76, y: 4,
			reachesIDE: true, shape: term.PointerText},
		{name: "a press on a hidden bar", key: term.MouseLeft, x: 76, y: 4,
			reachesIDE: true, shape: term.PointerText, hideBeforeHit: true},
	}
	for _, s := range steps {
		if s.hideBeforeHit {
			b.setQuickMenuVisible(false)
		}
		calls := inner.handleCalls
		p := new(term.Pointer)
		_, handled := b.Handle(term.Event{
			Type: term.EventMouse, Key: s.key, MouseX: s.x, MouseY: s.y,
			Context: term.ContextWithPointer(context.Background(), p),
		})
		assert.Equal(t, s.handled, handled, s.name)
		assert.Equal(t, s.reachesIDE, inner.handleCalls > calls, "%s reaches the IDE", s.name)
		shape, _ := p.Shape()
		assert.Equal(t, s.shape, shape, "%s pointer", s.name)
	}
}

func TestApplyInitialThemeAttrHoldsEventLoopLock(t *testing.T) {
	b := newConfiguredBootstrapForEnvTest(t, configFilename,
		"editor:\n  mode: modal\n", t.TempDir())

	done := make(chan struct{})
	b.mu.Lock()
	go func() {
		defer close(done)
		b.applyInitialThemeColors(b.realIDE)
	}()

	select {
	case <-done:
		b.mu.Unlock()
		t.Fatal("applyInitialThemeAttr must run under the event loop lock")
	case <-time.After(100 * time.Millisecond):
	}

	b.mu.Unlock()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("applyInitialThemeAttr did not complete after the lock was released")
	}
}

func TestBootstrapIDEsFetchSponsorsFromAPI(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configBody string
		ide        func(*bootstrapHandler) *ide.IDE
	}{
		{
			name: "first run",
			ide:  func(b *bootstrapHandler) *ide.IDE { return b.preIDE },
		},
		{
			name:       "configured",
			configBody: "editor:\n  mode: modal\n",
			ide:        func(b *bootstrapHandler) *ide.IDE { return b.realIDE },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requested := make(chan struct{}, 1)
			api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/sponsors" {
					http.NotFound(w, r)
					return
				}
				select {
				case requested <- struct{}{}:
				default:
				}
				_, _ = w.Write([]byte(`{"sponsor_url":"https://example.com/sponsor","tiers":[]}`))
			})
			b := newBootstrapForTest(t, configFilename, tc.configBody, t.TempDir(), api, nil)
			i := tc.ide(b)
			require.NotNil(t, i)

			b.mu.Lock()
			err := i.DispatchCommand("sponsors")
			b.mu.Unlock()
			require.NoError(t, err)

			select {
			case <-requested:
			case <-time.After(10 * time.Second):
				t.Fatal("sponsors never requested the API server's sponsor list")
			}
		})
	}
}

func TestConfigChangeHookAppliesThemes(t *testing.T) {
	const (
		envKey    = "RUNE_TEST_LIVE_APPLY_THEMES_ENV"
		envVal    = "/from/theme/package"
		themeDiff = "gui:\n  themes:\n    livetest:\n" +
			"      foreground: '#112233'\n      background: '#445566'\n"
	)
	writeYAML := func(gui string) func(t *testing.T, path string) {
		return func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("editor:\n  mode: modal\n"+gui), 0o644))
		}
	}

	tests := []struct {
		name         string
		filename     string
		initial      string
		writeChanged func(t *testing.T, path string)
		diff         string
		withoutGUI   bool
		wantPaths    [][]string
	}{
		{
			name:         "yaml config",
			filename:     configFilename,
			initial:      "editor:\n  mode: modal\n",
			writeChanged: writeYAML(themeDiff),
			diff:         themeDiff,
			wantPaths:    ide.HUDLivePaths,
		},
		{
			name:     "starlark config including a package config",
			filename: configStarFilename,
			initial:  "config[\"terminal\"][\"initial_reservoir\"] = 2\n",
			writeChanged: func(t *testing.T, path string) {
				etc := filepath.Join(filepath.Dir(path), "etc")
				require.NoError(t, os.MkdirAll(etc, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(etc, "theme.yaml"),
					[]byte(themeDiff), 0o644))
				require.NoError(t, os.WriteFile(path, []byte(
					"include(\"$RUNE_DATADIR/etc/theme.yaml\")\n"+
						"config[\"terminal\"][\"initial_reservoir\"] = 2\n"), 0o644))
			},
			diff:      themeDiff,
			wantPaths: ide.HUDLivePaths,
		},
		{
			name:         "no GUI attached",
			filename:     configFilename,
			initial:      "editor:\n  mode: modal\n",
			writeChanged: writeYAML(themeDiff),
			diff:         themeDiff,
			withoutGUI:   true,
			wantPaths:    ide.HUDLivePaths,
		},
		{
			name:     "env and themes",
			filename: configFilename,
			initial:  "editor:\n  mode: modal\n",
			writeChanged: writeYAML("gui:\n  env:\n    " + envKey + ": " + envVal + "\n" +
				"  themes:\n    livetest:\n      foreground: '#112233'\n      background: '#445566'\n"),
			diff: "gui:\n  env:\n    " + envKey + ": " + envVal + "\n" +
				"  themes:\n    livetest:\n      foreground: '#112233'\n      background: '#445566'\n",
			wantPaths: append([][]string{{"gui", "env"}}, ide.HUDLivePaths...),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(envKey, "")
			original := tcell.GetColorValues()
			t.Cleanup(func() { tcell.SetColorValues(original) })

			b := newConfiguredBootstrapForEnvTest(t, tt.filename, tt.initial, t.TempDir())
			var startupThemes []string
			var startupTheme string
			if !tt.withoutGUI {
				guiCfg, ok, err := getGUIConfig(b.config())
				require.NoError(t, err)
				require.True(t, ok)
				g, err := gui.New(b, gui.WithColorThemes("",
					getGUIColorThemes(b.browser(), guiCfg)))
				require.NoError(t, err)
				t.Cleanup(func() { _ = g.Close() })
				b.attachGUI(g, false)
				// Startup applies the GUI config once the GUI is attached.
				reloadHUD(t, b)
				startupThemes = g.Themes()
				startupTheme = g.Theme()
				require.NotEmpty(t, startupThemes, "the built-in themes are available at startup")
			}
			tt.writeChanged(t, b.configPath)

			result, err := b.configChangeHook(configChange(t, tt.diff))
			require.NoError(t, err)
			assert.ElementsMatch(t, tt.wantPaths, result.LivePaths)
			if tt.withoutGUI {
				return
			}

			require.Eventually(t, func() bool {
				b.mu.Lock()
				defer b.mu.Unlock()
				return slices.Contains(b.g.Themes(), "livetest")
			}, 10*time.Second, 10*time.Millisecond,
				"a theme a package installs must be available without a restart")
			b.mu.Lock()
			defer b.mu.Unlock()
			assert.Subset(t, b.g.Themes(), startupThemes,
				"the reloaded set keeps the themes available at startup")
			assert.Equal(t, startupTheme, b.g.Theme(), "installing a theme must not switch the active one")
			_, err = b.g.SetTheme("livetest")
			require.NoError(t, err)
		})
	}
}

func TestConfigChangeHookAfterCloseAppliesNothing(t *testing.T) {
	b := newConfiguredBootstrapForEnvTest(t, configFilename,
		"editor:\n  mode: modal\n", t.TempDir())
	require.NoError(t, b.Close())

	result, err := b.configChangeHook(configChange(t, "gui:\n  quick_menu: []\n"))
	require.NoError(t, err)
	assert.Empty(t, result.LivePaths, "a closed IDE has no HUD to reload")
}

// reloadHUD runs the reload that runectl screenshot asks for, and waits
// for the tick that applies it.
func reloadHUD(t *testing.T, b *bootstrapHandler) {
	t.Helper()
	b.reloadHUDAndScreenshot(b.realIDE, func(string, error) {})
	applied := make(chan struct{})
	require.True(t, b.scheduleNextTick(func() { close(applied) }))
	select {
	case <-applied:
	case <-time.After(10 * time.Second):
		t.Fatal("the HUD reload was not applied")
	}
}

func TestReloadHUDAppliesQuickMenu(t *testing.T) {
	const none = "gui:\n  quick_menu: []\n"
	sprite := func(uri string) string {
		return "gui:\n  quick_menu:\n" +
			"    - {title: Open Project, command: workspaceopen, sprite: {idle: " + uri + "}}\n"
	}
	const spriteA, spriteB = "file:///nonexistent/a.png", "file:///nonexistent/b.png"
	tests := []struct {
		name          string
		before, after string
		hide          bool
		wantDrawn     bool
		wantIdle      string
		wantInset     int
		wantSounds    quickmenu.Sounds
	}{
		{name: "new sprites", before: sprite(spriteA), after: sprite(spriteB),
			wantDrawn: true, wantIdle: spriteB, wantInset: quickMenuColumnCells},
		{name: "a new menu reserves its column", before: none, after: sprite(spriteA),
			wantDrawn: true, wantIdle: spriteA, wantInset: quickMenuColumnCells},
		{name: "a removed menu gives its column back", before: sprite(spriteA), after: none},
		{name: "a hidden menu stays hidden", before: sprite(spriteA), after: sprite(spriteB),
			hide: true, wantDrawn: true, wantIdle: spriteB},
		{name: "new sounds", before: sprite(spriteA),
			after:     sprite(spriteA) + "  quick_menu_sounds: {hover: info, click: success}\n",
			wantDrawn: true, wantIdle: spriteA, wantInset: quickMenuColumnCells,
			wantSounds: quickmenu.Sounds{Hover: sounds.Info, Click: sounds.Success}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newConfiguredBootstrapForEnvTest(t, configFilename,
				"editor:\n  mode: modal\n"+tt.before, t.TempDir())
			b.mu.Lock()
			b.Resize(80, 24)
			if tt.hide {
				b.setQuickMenuVisible(false)
			}
			before := b.quickMenuBar
			b.mu.Unlock()

			require.NoError(t, os.WriteFile(b.configPath,
				[]byte("editor:\n  mode: modal\n"+tt.after), 0o644))
			reloadHUD(t, b)

			b.mu.Lock()
			defer b.mu.Unlock()
			if tt.wantDrawn {
				require.NotNil(t, b.quickMenuBar, "Rune must draw the bar")
				assert.NotSame(t, before, b.quickMenuBar,
					"the bar must be rebuilt to draw sprites overwritten in place")
				require.Len(t, b.quickMenu, 1)
				assert.Equal(t, tt.wantIdle, b.quickMenu[0].Sprite.Idle)
			} else {
				assert.Nil(t, b.quickMenuBar)
			}
			assert.Equal(t, tt.wantInset, b.realIDE.RightInset())
			assert.Equal(t, tt.hide, b.quickMenuOff)
			assert.Equal(t, tt.wantSounds, b.quickMenuSounds)
		})
	}
}

func TestReloadHUDDrawsOverwrittenQuickMenuSprites(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(dir, "open.png")
	writePNG := func(c color.Color) {
		img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
		img.Set(0, 0, c)
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, img))
		require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o644))
	}
	writePNG(color.White)
	b := newConfiguredBootstrapForEnvTest(t, configFilename, "editor:\n  mode: modal\n"+
		"gui:\n  quick_menu:\n    - {title: Open Project, command: workspaceopen, "+
		"sprite: {idle: file://"+path+"}}\n", t.TempDir())
	firstFrame := func() color.Color {
		b.mu.Lock()
		defer b.mu.Unlock()
		require.NotNil(t, b.quickMenuBar)
		b.quickMenuBar.Resize(80, 24)
		w := &quickMenuImageWriter{Writer: term.NewStringWriter(80, 24)}
		b.quickMenuBar.Draw(w)
		require.NotNil(t, w.img, "the sprite must draw on the bar's first frame")
		return color.NRGBAModel.Convert(w.img.At(0, 0))
	}

	red := color.NRGBA{R: 255, A: 255}
	writePNG(red)
	reloadHUD(t, b)
	assert.Equal(t, red, firstFrame(), "a sprite overwritten in place")
}

func TestQuickMenuCommandWorksOnceAReloadAddsSprites(t *testing.T) {
	b := newConfiguredBootstrapForEnvTest(t, configFilename,
		"editor:\n  mode: modal\ngui:\n  quick_menu: []\n", t.TempDir())
	require.NoError(t, b.subscribeQuickMenuCommand(b.realIDE))
	dispatch := func(args ...string) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.realIDE.DispatchCommand(cmdQuickMenu, args...)
	}
	require.ErrorContains(t, dispatch("off"), "no quick menu buttons are configured")

	require.NoError(t, os.WriteFile(b.configPath, []byte("editor:\n  mode: modal\n"+
		"gui:\n  quick_menu:\n    - {title: Open Project, command: workspaceopen, "+
		"sprite: {idle: file:///nonexistent/open.png}}\n"), 0o644))
	reloadHUD(t, b)
	require.NoError(t, dispatch("off"))
	b.mu.Lock()
	defer b.mu.Unlock()
	assert.False(t, b.quickMenuVisible())
	assert.Zero(t, b.realIDE.RightInset())
}

func TestConfigReloadCommandAppliesHUD(t *testing.T) {
	b := newConfiguredBootstrapForEnvTest(t, configFilename,
		"editor:\n  mode: modal\ngui:\n  quick_menu: []\n", t.TempDir())
	require.NoError(t, b.subscribeConfigReloadCommand(b.realIDE))
	const sprite = "file:///nonexistent/open.png"
	require.NoError(t, os.WriteFile(b.configPath, []byte("editor:\n  mode: modal\n"+
		"gui:\n  quick_menu:\n    - {title: Open Project, command: workspaceopen, "+
		"sprite: {idle: "+sprite+"}}\n"), 0o644))
	reload := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		require.NoError(t, b.realIDE.DispatchCommand(cmdConfigReload))
	}
	bar := func() any {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.quickMenuBar
	}

	reload()
	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.quickMenu) == 1 && b.quickMenu[0].Sprite.Idle == sprite
	}, 10*time.Second, 10*time.Millisecond, "configreload must apply the config's HUD")
	b.mu.Lock()
	assert.Equal(t, quickMenuColumnCells, b.realIDE.RightInset())
	b.mu.Unlock()

	// The watcher saw the save too, and its reload may still be applying.
	var before any
	require.Eventually(t, func() bool {
		prev := before
		before = bar()
		return before == prev
	}, 10*time.Second, 500*time.Millisecond)
	reload()
	require.Eventually(t, func() bool { return bar() != before },
		10*time.Second, 10*time.Millisecond,
		"configreload must apply the HUD again, rebuilding the bar, when nothing changed")
	b.mu.Lock()
	defer b.mu.Unlock()
	require.Len(t, b.quickMenu, 1)
	assert.Equal(t, sprite, b.quickMenu[0].Sprite.Idle)
}

func TestScreenshotCommand(t *testing.T) {
	const sprite = "file:///nonexistent/open.png"
	tests := []struct {
		name        string
		args        []string
		wantErr     string
		wantClaimed bool
		// wantResult is a substring of the error the waiter receives.
		wantResult  string
		wantApplied bool
	}{
		{name: "unexpected argument", args: []string{"--now"}, wantErr: "expected [--reload]"},
		{name: "too many arguments", args: []string{"--reload", "x"}, wantErr: "expected [--reload]"},
		{name: "no GUI", wantErr: "screenshots require GUI mode"},
		{name: "reload answers the waiter after applying the HUD", args: []string{"--reload"},
			wantClaimed: true, wantResult: "screenshots require GUI mode", wantApplied: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newConfiguredBootstrapForEnvTest(t, configFilename,
				"editor:\n  mode: modal\ngui:\n  quick_menu: []\n", t.TempDir())
			require.NoError(t, b.subscribeScreenshotCommand(b.realIDE))
			require.NoError(t, os.WriteFile(b.configPath, []byte("editor:\n  mode: modal\n"+
				"gui:\n  quick_menu:\n    - {title: Open Project, command: workspaceopen, "+
				"sprite: {idle: "+sprite+"}}\n"), 0o644))

			w := &textrpc.Waiter{Ch: make(chan error, 1)}
			line := strings.Join(append([]string{cmdScreenshot}, tt.args...), " ")
			b.mu.Lock()
			err := b.realIDE.DispatchCommandLine(
				textrpc.ContextWithWaiter(context.Background(), w), line)
			b.mu.Unlock()
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.wantClaimed, w.Claimed)
			if !tt.wantClaimed {
				return
			}
			select {
			case err := <-w.Ch:
				require.ErrorContains(t, err, tt.wantResult)
			case <-time.After(10 * time.Second):
				t.Fatal("the screenshot did not report")
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			applied := len(b.quickMenu) == 1 && b.quickMenu[0].Sprite.Idle == sprite
			assert.Equal(t, tt.wantApplied, applied, "the HUD must be applied before the screenshot")
		})
	}
}

func TestTakeScreenshotReportsOnce(t *testing.T) {
	tests := []struct {
		name    string
		reload  bool
		accept  bool
		wantErr error
	}{
		{name: "not queued", wantErr: errScreenshotNotQueued},
		{name: "reload not queued", reload: true, wantErr: errScreenshotNotQueued},
		{name: "taken on the next tick", accept: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var queued []func()
			b := &bootstrapHandler{publishEvent: func(ev term.Event) bool {
				if tt.accept {
					queued = append(queued, ev.UserFunc)
				}
				return tt.accept
			}}
			var got []error
			b.takeScreenshot(tt.reload, func(_ string, err error) { got = append(got, err) })
			for _, f := range queued {
				f()
			}
			require.Len(t, got, 1)
			if tt.wantErr != nil {
				require.ErrorIs(t, got[0], tt.wantErr)
				return
			}
			// Without a GUI the tick reports why it took none.
			require.ErrorContains(t, got[0], "screenshots require GUI mode")
		})
	}
}

func TestReloadHUDAppliesChangedVolumeAndTheme(t *testing.T) {
	original := tcell.GetColorValues()
	t.Cleanup(func() { tcell.SetColorValues(original) })
	b := newConfiguredBootstrapForEnvTest(t, configFilename,
		"editor:\n  mode: modal\n", t.TempDir())
	g, err := gui.New(b, gui.WithColorThemes("", nil))
	require.NoError(t, err)
	t.Cleanup(func() { _ = g.Close() })
	b.attachGUI(g, false)

	steps := []struct {
		name          string
		volume, theme string
		pick          func(t *testing.T)
		wantVolume    float64
		wantTheme     string
	}{
		{name: "the config's are applied", volume: "0.5", theme: "livea",
			wantVolume: 0.5, wantTheme: "livea"},
		{name: "unchanged ones keep what the user picked", volume: "0.5", theme: "livea",
			pick: func(t *testing.T) {
				b.soundOutput.SetVolume(0.2)
				_, err := b.g.SetTheme("")
				require.NoError(t, err)
			},
			wantVolume: 0.2},
		{name: "changed ones are applied", volume: "0.7", theme: "liveb",
			wantVolume: 0.7, wantTheme: "liveb"},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(b.configPath, []byte("editor:\n  mode: modal\n"+
				"gui:\n  sound_volume: "+step.volume+"\n  default_theme: "+step.theme+"\n"+
				"  themes:\n"+
				"    livea: {foreground: '#112233', background: '#445566'}\n"+
				"    liveb: {foreground: '#778899', background: '#aabbcc'}\n"), 0o644))
			if step.pick != nil {
				b.mu.Lock()
				step.pick(t)
				b.mu.Unlock()
			}
			reloadHUD(t, b)

			b.mu.Lock()
			defer b.mu.Unlock()
			assert.Equal(t, step.wantVolume, b.soundOutput.Volume())
			assert.Equal(t, step.wantTheme, b.g.Theme())
			assert.Subset(t, b.g.Themes(), []string{"livea", "liveb"},
				"the reload must offer the themes of the config")
		})
	}
}

func TestPreviewThemeHandsTheThemeColorsOver(t *testing.T) {
	original := tcell.GetColorValues()
	t.Cleanup(func() { tcell.SetColorValues(original) })
	b := newConfiguredBootstrapForEnvTest(t, configFilename, "editor:\n  mode: modal\n"+
		"gui:\n  themes:\n"+
		"    livea: {foreground: '#112233', background: '#445566', focus_background: '#778899'}\n"+
		"    liveb: {foreground: '#aabbcc', background: '#ddeeff'}\n",
		t.TempDir())
	guiCfg, ok, err := getGUIConfig(b.config())
	require.NoError(t, err)
	require.True(t, ok)
	themes := getGUIColorThemes(b.browser(), guiCfg)
	g, err := gui.New(b, gui.WithColorThemes("", themes))
	require.NoError(t, err)
	t.Cleanup(func() { _ = g.Close() })
	b.attachGUI(g, false)

	b.mu.Lock()
	defer b.mu.Unlock()
	before, err := b.g.SetTheme("liveb")
	require.NoError(t, err)
	b.realIDE.SetThemeColors(themeColors(before))
	_, restore, ok := b.previewTheme(cmdThemeColors, "livea")
	require.True(t, ok)
	assert.Equal(t, "livea", b.g.Theme())
	assert.Equal(t, themeColors(themes["livea"]).Default, b.realIDE.DefaultAttributes(),
		"the preview hands the theme's colours over")

	restore()
	assert.Equal(t, "liveb", b.g.Theme())
	assert.Equal(t, themeColors(before).Default, b.realIDE.DefaultAttributes(),
		"the end of the preview hands the colours before back")

	restore, ok = b.previewColorTheme("livea")
	require.True(t, ok)
	assert.Equal(t, "livea", b.g.Theme(), "a package's color theme previews as guithemecolors does")
	restore()
	restore()
	assert.Equal(t, "liveb", b.g.Theme(), "restoring again shows the same theme")

	_, _, ok = b.previewTheme(cmdThemeColors, "missing")
	assert.False(t, ok, "a theme the GUI doesn't have previews nothing")
	_, ok = b.previewColorTheme("missing")
	assert.False(t, ok)
}

func TestReloadHUDAppliesAppIcon(t *testing.T) {
	dir := t.TempDir()
	iconPath := filepath.Join(dir, "icon.png")
	var icon bytes.Buffer
	require.NoError(t, png.Encode(&icon, image.NewNRGBA(image.Rect(0, 0, 2, 2))))
	require.NoError(t, os.WriteFile(iconPath, icon.Bytes(), 0o644))
	const base = "editor:\n  mode: modal\n"
	b := newConfiguredBootstrapForEnvTest(t, configFilename, base, t.TempDir())
	g, err := gui.New(b)
	require.NoError(t, err)
	t.Cleanup(func() { _ = g.Close() })
	b.attachGUI(g, false)

	steps := []struct {
		name     string
		config   string
		wantIcon bool
	}{
		{name: "an image is the icon", config: base + "gui:\n  app_icon: " + iconPath + "\n",
			wantIcon: true},
		{name: "a config that does not parse keeps the icon", config: "gui: [",
			wantIcon: true},
		{name: "an image that does not load restores the default",
			config: base + "gui:\n  app_icon: " + filepath.Join(dir, "missing.png") + "\n"},
		{name: "the image again", config: base + "gui:\n  app_icon: " + iconPath + "\n",
			wantIcon: true},
		{name: "no key restores the default", config: base},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(b.configPath, []byte(step.config), 0o644))
			reloadHUD(t, b)

			b.mu.Lock()
			defer b.mu.Unlock()
			assert.Equal(t, step.wantIcon, b.g.AppIcon() != nil)
		})
	}
}

func TestReloadHUDAppliesCursorEffect(t *testing.T) {
	dir := t.TempDir()
	shaderPath := filepath.Join(dir, "cursor.kage")
	require.NoError(t, os.WriteFile(shaderPath, gui.CursorTrailShader, 0o644))
	const base = "editor:\n  mode: modal\n"
	b := newConfiguredBootstrapForEnvTest(t, configFilename, base, t.TempDir())
	g, err := gui.New(b)
	require.NoError(t, err)
	t.Cleanup(func() { _ = g.Close() })
	b.attachGUI(g, false)

	steps := []struct {
		name         string
		config       string
		wantSrc      []byte
		wantDuration time.Duration
	}{
		{name: "turned on, the built-in trail plays",
			config:  base + "animations:\n  cursor: {enabled: true, duration: 400ms}\n",
			wantSrc: gui.CursorTrailShader, wantDuration: 400 * time.Millisecond},
		{name: "a shader file plays in its place",
			config:  base + "animations:\n  cursor: {enabled: true, shader: " + shaderPath + "}\n",
			wantSrc: gui.CursorTrailShader, wantDuration: defaultCursorEffectDuration},
		{name: "turned off, nothing plays", config: base + "animations:\n  cursor: false\n"},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(b.configPath, []byte(step.config), 0o644))
			reloadHUD(t, b)

			b.mu.Lock()
			defer b.mu.Unlock()
			assert.Equal(t, step.wantSrc, b.cursorEffect)
			assert.Equal(t, step.wantDuration, b.cursorEffectDuration)
		})
	}
}

func TestSetWindowTitle(t *testing.T) {
	var ticks []func()
	publish := func(ev term.Event) bool {
		ticks = append(ticks, ev.UserFunc)
		return true
	}

	t.Run("without a GUI there is no window to title", func(t *testing.T) {
		b := &bootstrapHandler{publishEvent: publish}
		b.setWindowTitle("api")
		assert.Empty(t, ticks)
	})

	b := &bootstrapHandler{g: new(gui.GUI), publishEvent: publish}
	steps := []struct {
		name      string
		workspace string
		wantTicks int
		want      string
	}{
		{name: "a workspace titles the window on a later tick",
			workspace: "api", wantTicks: 1, want: "api"},
		{name: "the title the window has costs no tick",
			workspace: "api", want: "api"},
		{name: "no workspace titles the window after Rune",
			workspace: "", wantTicks: 1, want: defaultWindowTitle},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			before := b.g.WindowTitle()
			b.setWindowTitle(step.workspace)
			require.Len(t, ticks, step.wantTicks)
			assert.Equal(t, before, b.g.WindowTitle(), "the GUI is only told on the tick")
			for _, tick := range ticks {
				tick()
			}
			ticks = nil
			assert.Equal(t, step.want, b.g.WindowTitle())
		})
	}
}

func TestWindowTitleFollowsTheFocusedWorkspace(t *testing.T) {
	b := newConfiguredBootstrapForEnvTest(t, configFilename, "editor:\n  mode: modal\n",
		t.TempDir())
	g, err := gui.New(b)
	require.NoError(t, err)
	t.Cleanup(func() { _ = g.Close() })
	b.attachGUI(g, false)

	dir := filepath.Join(t.TempDir(), "My Project")
	require.NoError(t, os.Mkdir(dir, 0o755))
	dispatch := func(cmd string, args ...string) {
		t.Helper()
		b.mu.Lock()
		defer b.mu.Unlock()
		require.NoError(t, b.realIDE.DispatchCommand(cmd, args...))
	}
	requireTitle := func(want string) {
		t.Helper()
		require.Eventually(t, func() bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			return b.g.WindowTitle() == want
		}, 10*time.Second, 10*time.Millisecond, "the window is not titled %q", want)
	}

	dispatch("workspaceopen", dir)
	b.realIDE.WaitWorkspaces()
	requireTitle("My Project")

	dispatch("workspacerename", "billing")
	requireTitle("billing")

	dispatch("workspaceclose")
	requireTitle(defaultWindowTitle)
}

func TestApplyHUDIgnoresTheGUIConfigOfAnOlderHUD(t *testing.T) {
	ctx := context.Background()
	b := newConfiguredBootstrapForEnvTest(t, configFilename,
		"editor:\n  mode: modal\n", t.TempDir())
	load := func(volume string) *ide.HUD {
		require.NoError(t, os.WriteFile(b.configPath, []byte("editor:\n  mode: modal\n"+
			"gui:\n  sound_volume: "+volume+"\n"), 0o644))
		hud, err := b.realIDE.LoadHUD(ctx, nil)
		require.NoError(t, err)
		return hud
	}
	older := load("0.3")
	newer := load("0.6")

	b.mu.Lock()
	defer b.mu.Unlock()
	b.applyHUD(b.realIDE, newer, guiAssets{})
	b.applyHUD(b.realIDE, older, guiAssets{})
	assert.Equal(t, 0.6, b.soundOutput.Volume())
}

func TestQueueScreenshotWaitsForSignalledExtensions(t *testing.T) {
	tests := []struct {
		name      string
		signalled int
		wantWait  []time.Duration
	}{
		{name: "no extension told", signalled: 0},
		{name: "extensions told", signalled: 2, wantWait: []time.Duration{extensionReloadSettle}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var waited []time.Duration
			var pending func()
			var queued int
			b := &bootstrapHandler{
				publishEvent: func(ev term.Event) bool {
					require.Equal(t, term.EventInterrupt, ev.Type)
					queued++
					return true
				},
				afterFunc: func(d time.Duration, f func()) {
					waited = append(waited, d)
					pending = f
				},
			}
			b.queueScreenshot(tt.signalled, func(string, error) {})
			assert.Equal(t, tt.wantWait, waited)
			if tt.wantWait == nil {
				assert.Equal(t, 1, queued, "queued on the next tick")
				return
			}
			assert.Zero(t, queued, "not before the extensions had time to redraw")
			require.NotNil(t, pending)
			pending()
			assert.Equal(t, 1, queued)
		})
	}
}

// newBootstrapForWorkspace builds a bootstrap handler whose workspace is
// the given directory, and the URLs it opens in the browser.
func newBootstrapForWorkspace(
	t *testing.T, workspace string,
) (*bootstrapHandler, *[]string) {
	t.Helper()

	dataDir := t.TempDir()
	configPath := filepath.Join(dataDir, "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte(
		"editor:\n  mode: modal\nupgrade:\n  auto_check_enabled: false\n"), 0o644))

	restoreFlags := overrideBootstrapFlags(t, bootstrapFlagOverrides{
		dataPath:       dataDir,
		configPath:     configPath,
		websiteAddress: "https://rune.test",
	})
	t.Cleanup(restoreFlags)

	mu := new(sync.Mutex)
	// b is set under mu, which the pump holds when it handles a key.
	var b *bootstrapHandler
	pump, stopPump := newBootstrapPublishPump(mu, func(ev term.Event) {
		if b != nil {
			b.Handle(ev)
		}
	})
	// The host loop does not run scheduled callbacks during ide.New;
	// hold them until construction returns, as runGUI's guiPublisher does.
	var publisher guiPublisher
	publishEvent := publisher.publish

	rootCfg, err := ide.Config(configPath, runeDefaultConfig())
	require.NoError(t, err)

	var opened []string
	soundOutput := gui.NewSounds()
	soundOutput.SetMuted(true)
	built, err := newBootstrapHandler(
		dataDir, configPath, workspace, "", /* shellRCDir */
		hostenv.New(dataDir, ""), nil, nil,
		ide.FuncExtensionsRunner(testE2EExtensionsRunner),
		mu, publishEvent, nil, /* cellPixelSize */
		func(u *url.URL) error {
			opened = append(opened, u.String())
			return nil
		},
		clipboard.NewInMemory(), soundOutput,
		dataDir, rootCfg, pkgtrust.NewStore(), nil, /* git */
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = built.Close() })
	t.Cleanup(stopPump)
	require.NotNil(t, built.realIDE, "the workspace must give the handler a real IDE")
	mu.Lock()
	b = built
	mu.Unlock()
	publisher.attach(pumpPublisher(pump))
	built.realIDE.WaitWorkspaces()
	return built, &opened
}

type pumpPublisher func(term.Event) bool

func (p pumpPublisher) PublishEvent(ev term.Event) bool { return p(ev) }

// tabLister is the part of the browser the link test needs.
type tabLister interface {
	Tabs() []*browser.Tab
}

// tabsOf returns the URIs of the tabs the browser holds.
func tabsOf(t *testing.T, b *bootstrapHandler) []workspaceapi.URI {
	t.Helper()
	lister, ok := b.browser().(tabLister)
	require.True(t, ok, "the browser must list its tabs")
	var uris []workspaceapi.URI
	for _, tab := range lister.Tabs() {
		uris = append(uris, tab.URI())
	}
	return uris
}

// cursorOf returns the editor cursor of the tab holding the given URI.
// It fails when no tab holds the URI or when the tab is not an editor.
func cursorOf(t *testing.T, b *bootstrapHandler, uri workspaceapi.URI) term.Coordinates {
	t.Helper()
	lister, ok := b.browser().(tabLister)
	require.True(t, ok, "the browser must list its tabs")
	for _, tab := range lister.Tabs() {
		if tab.URI() != uri {
			continue
		}
		h, ok := tab.Handler().(text.Handler)
		require.True(t, ok, "the tab must hold an editor")
		return h.CursorAtScroll()
	}
	t.Fatalf("no tab holds %s", uri)
	return term.Coordinates{}
}

func TestBootstrapLinkObserverOpensBarePaths(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "a"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "a", "b.go"),
		[]byte("one\ntwo\nthree\n"), 0o644))

	b, _ := newBootstrapForWorkspace(t, root)

	// The IDE runs on the event loop, which holds its mutex.
	b.mu.Lock()
	defer b.mu.Unlock()

	// A bare path opens the file the path names.
	require.NoError(t, b.openLink(gui.Link{Path: "a/b.go", Line: 3, Col: 2}))

	uri, err := workspaceapi.ParseURI("file://" + filepath.Join(root, "a", "b.go"))
	require.NoError(t, err)
	assert.Contains(t, tabsOf(t, b), uri,
		"the linked file must be open in a tab")
	// The position is 1-based, so line 3 and column 2 land the cursor on
	// row 2, column 1.
	assert.Equal(t, term.Coordinates{Y: 2, X: 1}, cursorOf(t, b, uri),
		"the link's line and column must place the cursor")

	// A link with a line but no column starts at the first column.
	require.NoError(t, b.openLink(gui.Link{Path: "a/b.go", Line: 2}))
	assert.Equal(t, term.Coordinates{Y: 1, X: 0}, cursorOf(t, b, uri),
		"a link with no column must start at the first column")

	// A link with no position leaves the cursor where it was.
	require.NoError(t, b.openLink(gui.Link{Path: "a/b.go"}))
	assert.Equal(t, term.Coordinates{Y: 1, X: 0}, cursorOf(t, b, uri),
		"a link with no position must not move the cursor")

	// A path that names no file is reported and opens no tab.
	err = b.openLink(gui.Link{Path: "missing.go", Line: 1})
	require.Error(t, err, "a path that names no file must be reported")

	missing, err := workspaceapi.ParseURI("file://" + filepath.Join(root, "missing.go"))
	require.NoError(t, err)
	assert.NotContains(t, tabsOf(t, b), missing,
		"a path that names no file must open no tab")

	// linkObserver, which the GUI calls, has no caller to return the
	// error to, so it raises it as a notification instead.
	notes := &recordingNotifications{}
	b.notifications = notes
	b.linkObserver(gui.Link{Path: "missing.go", Line: 1})
	b.linkObserver(gui.Link{URL: mustParseURL(t, missing.String())})
	assert.NotContains(t, tabsOf(t, b), missing,
		"linkObserver must not open a tab for a missing file")
	require.Len(t, notes.notes, 2, "each missing file must raise one notification")
	for _, note := range notes.notes {
		assert.Equal(t, browserapi.LevelError, note.level)
		assert.Contains(t, note.msg, "missing.go")
	}
}

func TestBootstrapLinkObserverOpensURLs(t *testing.T) {
	root := t.TempDir()
	b, opened := newBootstrapForWorkspace(t, root)

	// The IDE runs on the event loop, which holds its mutex.
	b.mu.Lock()
	defer b.mu.Unlock()

	// An http link opens in the browser, not in the editor. Go through
	// linkObserver, which is what the GUI calls, so the notification
	// wrapper is exercised too.
	b.linkObserver(gui.Link{URL: mustParseURL(t, "https://example.com")})
	assert.Equal(t, []string{"https://example.com/"}, *opened)
	assert.Empty(t, tabsOf(t, b), "a url link must open no tab")

	// A file link opens in the editor, and opening it again at a
	// position reuses the tab and moves the cursor.
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.go"),
		[]byte("package main\n\nfunc main() {\n\tprintln()\n}\n"), 0o644))
	uri, err := workspaceapi.ParseURI("file://" + filepath.Join(root, "a.go"))
	require.NoError(t, err)
	link := gui.Link{URL: mustParseURL(t, uri.String()), Path: uri.Path()}
	require.NoError(t, b.openLink(link))
	assert.Equal(t, []workspaceapi.URI{uri}, tabsOf(t, b),
		"a file link must open the file in a tab")

	link.Line, link.Col = 3, 2
	require.NoError(t, b.openLink(link))
	assert.Equal(t, []workspaceapi.URI{uri}, tabsOf(t, b),
		"re-opening the same file at a position must keep a single tab")
	assert.Equal(t, term.Coordinates{Y: 2, X: 1}, cursorOf(t, b, uri),
		"the link's line and column must place the cursor")

	// A file link that names no file is reported rather than opening an
	// empty buffer, the way a bare path is.
	missing, err := workspaceapi.ParseURI("file://" + filepath.Join(root, "gone.go"))
	require.NoError(t, err)
	assert.Error(t, b.openLink(gui.Link{URL: mustParseURL(t, missing.String())}),
		"a file link to a missing file must be reported")
	assert.NotContains(t, tabsOf(t, b), missing,
		"a missing file must open no tab")
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

func TestMetaPromptMessage(t *testing.T) {
	for _, tc := range []struct {
		goos, editor string
		contains     []string
		excludes     []string
	}{
		{
			goos: "linux", editor: editorStandard,
			contains: []string{"Linux desktops", "**alt**"},
		},
		{
			goos: "linux", editor: editorEmacs,
			contains: []string{"Linux desktops", "**ctrl+super**", "**alt+super**"},
		},
		{
			goos: "windows", editor: editorVim,
			contains: []string{"Windows key chords", "**alt** is the default"},
			excludes: []string{"Linux"},
		},
		{
			goos: "windows", editor: editorEmacs,
			contains: []string{"Windows key chords", "**alt+super**", "**ctrl+super**"},
			excludes: []string{"Linux"},
		},
	} {
		t.Run(tc.goos+"/"+tc.editor, func(t *testing.T) {
			msg := metaPromptMessage(tc.goos, tc.editor)
			for _, s := range tc.contains {
				require.Contains(t, msg, s)
			}
			for _, s := range tc.excludes {
				require.NotContains(t, msg, s)
			}
		})
	}
}
