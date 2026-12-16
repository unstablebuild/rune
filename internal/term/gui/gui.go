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

package gui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	ebiten "github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/ebitenutil"
	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/blue/logging"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"github.com/unstablebuild/tcell/v3"
	xdraw "golang.org/x/image/draw"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/term/animframe"
	"unstable.build/rune/internal/term/gui/appicon"
	"unstable.build/rune/internal/term/gui/drawrect"
	"unstable.build/rune/internal/term/gui/font"
	"unstable.build/rune/internal/term/gui/shaderdevice"
)

var (
	_ ebiten.Game = (*GUI)(nil)

	// ErrHandlerExited is returned by GUI.Run to indicate that
	// the root tui.Handler exited.
	ErrHandlerExited = errors.New("tui handler exited")

	// ErrNoDisplay is wrapped by the error New returns when the windowing
	// system cannot start, such as when no display server is reachable.
	// No GUI can be created in the process after that.
	ErrNoDisplay = errors.New("no display available")

	// ErrOffscreenUnsupported is returned by NewOffscreen on platforms
	// without a windowless mode.
	ErrOffscreenUnsupported = errors.New("running without a window is supported only on macOS and Linux")
)

const (
	defaultWidth, defaultHeight = 800, 600
	// echoPollInterval is the sleep slice while awaiting a
	// post-keystroke interrupt.
	echoPollInterval        = 50 * time.Microsecond
	publishClosed    uint64 = 1 << 63
)

// echoWaitBudget bounds the once-per-tick wait for the focused
// handler's asynchronous post-keystroke update (a pty echo), letting it
// render in the keystroke's own frame instead of the next one. It must
// stay well under a frame period: with vsync the present time is
// unchanged as long as Update plus Draw still fit the frame. It is a
// variable so tests can widen it for deterministic timing margins.
var echoWaitBudget = 2 * time.Millisecond

// GUI implements a graphical TUI runtime as an alternative runtime to what
// the tui packages provides.
type GUI struct {
	ctx               context.Context
	cancelCtx         func()
	mu                sync.Locker
	fontManager       *font.Manager
	updateChan        chan term.Event
	handler           tui.Handler
	writer            *cell.BufferWriter
	mouse             *mouse
	input             *input
	drag              *dragPoller
	theme             string
	bgOpacity         float64
	fgOpacity         float64
	defaultWidth      int
	defaultHeight     int
	explicitSize      bool
	offscreen         bool
	startPositionX    int
	startPositionY    int
	printFPS          bool
	bgBlurRadius      int
	enableTransparent bool
	enableLigatures   bool
	forceFullRepaint  bool
	cursorAttributes  term.Attributes
	defaultAttr       term.Attributes
	renderer          *renderer
	// shaders renders the gshader trees the handler draws. Its textures
	// outlive the renderer, which a resize replaces.
	shaders     *shaderdevice.Device
	shaderTheme shaderdevice.Theme
	// shaderClock tells which frames are due of the animations shaders
	// plays, shaderDue is when the next of them is, zero when it is not
	// known, and shaderTimer wakes the loop for it, setting shaderWoken.
	shaderClock func() time.Time
	shaderDue   time.Time
	shaderTimer *time.Timer
	shaderWoken atomic.Bool

	originalColorValues map[tcell.Color]int32
	originalValuesColor map[int32]tcell.Color
	initialTheme        string
	colorThemes         map[string]Theme

	cursor struct {
		pos   term.Coordinates
		style term.CursorStyle
		show  bool
	}
	cursorEffect cursorEffect

	pendingEvents []term.Event
	needsDraw     bool
	needsRender   bool
	hasContent    bool
	screenshotDir string
	width         int
	height        int
	lastPositionX int
	lastPositionY int
	iteration     int64
	// draws counts the draws of the handler, for what it draws to tell
	// whether it took part in the one before.
	draws       uint64
	deviceScale float64
	// cellPixelSize is the cell pitch in device pixels, packed as
	// width<<32|height and published on every resize for readers off
	// the event loop.
	cellPixelSize atomic.Uint64

	pointer *pointer
	links   linkScanner

	// echoLikely arms the once-per-tick echo wait. It is learned, not
	// configured: an interrupt pending at tick entry right after a
	// single-key tick means the focused handler echoes asynchronously
	// (a terminal); a timed-out wait disarms it, so handlers that
	// update synchronously (the editor) never pay the wait.
	echoLikely  bool
	prevTickKey bool

	interruptPending atomic.Bool
	// animationPending coalesces the interrupts of animation frames, which
	// the next draw shows, whatever it is drawn for.
	animationPending atomic.Bool
	started          atomic.Bool
	// publish is publishClosed plus the count of in-flight enqueues.
	publish  atomic.Uint64
	enqueued chan struct{}
	// processWindowClosed turns a pending window close request into
	// events for the handler. WithCloseRequestEvent installs it; it
	// defaults to a no-op, leaving ebiten's default behavior in place.
	processWindowClosed func() []term.Event
	closingHandled      bool
	closeOnce           sync.Once

	// appIcon is the icon SetAppIcon set last, which Update has yet to
	// show while appIconPending.
	appIcon        *AppIcon
	appIconPending bool
	// setAppIcon shows images, smallest first, as the window and
	// application icon, or the default icon when there are none. It
	// must run on the main thread.
	setAppIcon func(images []image.Image)

	// windowTitle is the title Run or SetWindowTitle set last, which
	// Update has yet to show while windowTitlePending.
	windowTitle        string
	windowTitlePending bool
	// setWindowTitle titles the window. It must run on the main thread.
	setWindowTitle func(title string)
}

// appIconSizes are the sides of the pictures of an AppIcon, from the
// smallest a window title shows to the largest the macOS Dock does.
var appIconSizes = []int{16, 32, 48, 64, 128, 256}

// AppIcon is an application icon scaled to the sizes that window managers
// and docks pick from.
type AppIcon struct {
	// images are square, one per appIconSizes in the same order.
	images []image.Image
}

// NewAppIcon scales img, keeping its aspect ratio, to the center of square
// transparent pictures of the sizes that window managers and docks show. It
// returns nil when img is nil or empty. Scaling a large img is slow; it is
// safe to call from any goroutine.
func NewAppIcon(img image.Image) *AppIcon {
	if img == nil || img.Bounds().Empty() {
		return nil
	}
	n := len(appIconSizes)
	icon := &AppIcon{images: make([]image.Image, n)}
	largest, picture := scaleToSquare(img, img.Bounds(), appIconSizes[n-1])
	icon.images[n-1] = largest
	for i, side := range appIconSizes[:n-1] {
		// Scaling the largest picture is much faster than scaling img,
		// which can be thousands of pixels wide.
		icon.images[i], _ = scaleToSquare(largest, picture, side)
	}
	return icon
}

// scaleToSquare scales the sr part of src to fit, centered, in a
// transparent square of the given side. It returns the square and the part
// of it that the picture covers.
func scaleToSquare(src image.Image, sr image.Rectangle, side int) (*image.RGBA, image.Rectangle) {
	w, h := side, side
	if sr.Dx() > sr.Dy() {
		h = max(1, side*sr.Dy()/sr.Dx())
	} else {
		w = max(1, side*sr.Dx()/sr.Dy())
	}
	x, y := (side-w)/2, (side-h)/2
	dr := image.Rect(x, y, x+w, y+h)
	// An RGBA destination takes the fast paths of the scaler.
	dst := image.NewRGBA(image.Rect(0, 0, side, side))
	xdraw.CatmullRom.Scale(dst, dr, src, sr, xdraw.Src, nil)
	return dst, dr
}

// showAppIcon is the default GUI.setAppIcon. Each platform ignores the call
// it does not support: macOS windows have no icon, and only macOS has an
// application icon apart from that of its windows.
func showAppIcon(images []image.Image) {
	ebiten.SetWindowIcon(images)
	var largest image.Image
	if len(images) > 0 {
		largest = images[len(images)-1]
	}
	appicon.Set(largest)
}

// New allocates storage for a new GUI and initializes it with the given
// tui.Handler and options.
func New(handler tui.Handler, options ...Option) (*GUI, error) {
	// Any other ebiten call would initialize the windowing system too, but
	// it panics when that fails.
	if err := ebiten.Init(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoDisplay, err)
	}
	return newGUI(handler, nil, options)
}

// offscreenSize is the fixed size of an offscreen GUI.
type offscreenSize struct {
	width, height int
	deviceScale   float64
}

// OffscreenSupported reports whether NewOffscreen can create a GUI on this
// platform. On Linux, Run also needs Mesa's EGL, and fails without it.
func OffscreenSupported() bool {
	return runtime.GOOS == "darwin" || runtime.GOOS == "linux"
}

// NewOffscreen is New for a GUI without a window, a Dock icon or an
// application menu. Frames are drawn into a texture nothing displays, so
// Screenshot still works, and there is no input: the handler only gets the
// events published to the GUI. The GUI is width by height device-independent
// pixels of deviceScale device pixels each, whatever monitors are attached;
// WithSize and WithPosition have no effect.
//
// NewOffscreen must create the first GUI of the process, before any other
// ebiten call. It returns ErrOffscreenUnsupported on platforms other than
// macOS and Linux, and an error if a dimension or the scale is not positive.
func NewOffscreen(
	handler tui.Handler, width, height int, deviceScale float64, options ...Option,
) (*GUI, error) {
	if !OffscreenSupported() {
		return nil, ErrOffscreenUnsupported
	}
	if width <= 0 || height <= 0 || !(deviceScale > 0) {
		return nil, fmt.Errorf("invalid offscreen size %dx%d at scale %v", width, height, deviceScale)
	}
	ebiten.SetOffscreen(width, height, deviceScale)
	if err := ebiten.Init(); err != nil {
		return nil, err
	}
	return newGUI(handler, &offscreenSize{width, height, deviceScale}, options)
}

func newGUI(handler tui.Handler, offscreen *offscreenSize, options []Option) (*GUI, error) {
	drawrect.Init()
	const (
		cellOverlapX = 0
		cellOverlapY = 0
	)
	fontManager, err := font.NewManager(cellOverlapX, cellOverlapY)
	if err != nil {
		return nil, fmt.Errorf("font manager: %v", err)
	}
	ret := &GUI{
		mu:               new(sync.Mutex),
		handler:          handler,
		updateChan:       make(chan term.Event, 4096),
		enqueued:         make(chan struct{}),
		bgOpacity:        1,
		fgOpacity:        1,
		fontManager:      fontManager,
		enableLigatures:  true,
		cursorAttributes: term.Attributes{Bg: term.FromTcellColor(tcell.ColorRed)},
		startPositionX:   0,
		startPositionY:   0,
		defaultWidth:     defaultWidth,
		defaultHeight:    defaultHeight,
		setAppIcon:       showAppIcon,
		setWindowTitle:   ebiten.SetWindowTitle,
	}
	ret.shaders = shaderdevice.New(ret.renderCells)
	ret.shaderClock = time.Now
	ret.input = newInput(ret.fontManager)
	ret.mouse = newMouse(ret.fontManager)
	ret.drag = newDragPoller(ret.mouse)
	ret.pointer = newPointer()
	ret.links = newLinkScanner(ret.pointer)
	ret.cursorEffect.now = time.Now
	ret.cursorEffect.wake = func() { debug.CapturePanicReport(ret.scheduleFrame) }
	ret.ctx = context.Background()
	ret.ctx, ret.cancelCtx = context.WithCancel(ret.ctx)

	ret.defaultAttr.Fg = term.FromTcellColor(tcell.ColorWhite)
	ret.defaultAttr.Bg = term.FromTcellColor(tcell.ColorBlack)
	for _, option := range options {
		if err := option(ret); err != nil {
			return nil, fmt.Errorf("option: %w", err)
		}
	}
	if ret.processWindowClosed == nil {
		ret.processWindowClosed = func() []term.Event { return nil }
	}
	if offscreen != nil {
		ret.offscreen = true
		ret.defaultWidth, ret.defaultHeight = offscreen.width, offscreen.height
		ret.explicitSize = true
		// The application icon belongs to the Dock, which an offscreen GUI
		// stays out of.
		ret.setAppIcon = func([]image.Image) {}
	}

	// clone original values for restoration
	ret.originalColorValues = tcell.GetColorValues()
	ret.originalValuesColor = tcell.GetValuesColor()

	if ret.initialTheme != "" {
		ret.setTheme(ret.initialTheme, ret.colorThemes[ret.initialTheme])
	}

	// initialze renderer, writer, etc.
	ret.resize(ret.defaultWidth, ret.defaultHeight, ret.fontManager.DeviceScale())

	return ret, nil
}

// Run starts the main loop and runs the graphical TUI with the specified
// options, in a window titled title until SetWindowTitle changes it. It
// closes g once the loop returns. A panic on the loop propagates with g
// left open, as Close would run the ticks still queued over state the
// panic interrupted.
func (g *GUI) Run(title string) error {
	// Before the loop, so the window is titled when it first shows.
	g.windowTitle = title
	g.setWindowTitle(title)
	ebiten.SetScreenClearedEveryFrame(false)
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)
	ebiten.SetRunnableOnUnfocused(true)
	// A frame only runs when an OS input event or ScheduleFrame arrives.
	// TPS must stay synced to frames: a finite TPS would quantize event
	// pickup back onto a tick grid.
	ebiten.SetFPSMode(ebiten.FPSModeVsyncOffMinimum)
	ebiten.SetTPS(ebiten.SyncWithFPS)

	ebiten.SetWindowPosition(g.startPositionX, g.startPositionY)
	width, height := g.defaultWidth, g.defaultHeight
	// On the first launch there is no stored size, so size the window to
	// the screen instead of the small built-in default.
	if !g.explicitSize {
		// ebiten.Monitor can be nil before the window is associated with a
		// monitor; only query its size when one is available.
		if m := ebiten.Monitor(); m != nil {
			if w, h := m.Size(); w > 0 && h > 0 {
				width, height = w, h
			}
		}
	}
	ebiten.SetWindowSize(width, height)

	if g.bgBlurRadius != 0 && g.enableTransparent {
		ebiten.SetWindowBackgroundBlur(g.bgBlurRadius)
	}
	ebiten.SetWindowDecorations(ebiten.DecorationsButtonsOnly)
	if g.closingHandled {
		ebiten.SetWindowClosingHandled(true)
	}

	gameOpts := g.buildRunGameOptions()
	err := ebiten.RunGameWithOptions(g, &gameOpts)
	_ = g.Close()
	return err
}

// Close runs the UserFuncs of accepted events and rejects new ones. It is
// idempotent and must not run concurrently with Update.
func (g *GUI) Close() error {
	g.closeOnce.Do(func() {
		if g.publish.Or(publishClosed) != 0 {
			<-g.enqueued
		}
		g.runAcceptedUserFuncs()
		g.cancelCtx()
		g.cursorEffect.close()
		if g.shaderTimer != nil {
			g.shaderTimer.Stop()
		}
		g.shaders.Close()
		if g.renderer != nil {
			g.renderer.deallocate()
			g.renderer = nil
		}
		tcell.SetColorValues(g.originalColorValues)
	})
	return nil
}

func (g *GUI) runAcceptedUserFuncs() {
	for len(g.updateChan) > 0 {
		g.pendingEvents = append(g.pendingEvents, <-g.updateChan)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, ev := range g.pendingEvents {
		if ev.Type == term.EventInterrupt && ev.UserFunc != nil {
			ev.UserFunc()
		}
	}
	clear(g.pendingEvents)
	g.pendingEvents = g.pendingEvents[:0]
}

// x11WMClass is the ICCCM WM_CLASS instance/class reported by the window.
// It must match StartupWMClass in deploy/rune-linux/rune.desktop so X11
// desktop environments (e.g. KDE Plasma) group the running window under the
// pinned launcher instead of showing a second, generic-icon task.
const x11WMClass = "rune"

func (g *GUI) buildRunGameOptions() ebiten.RunGameOptions {
	return ebiten.RunGameOptions{
		SingleThread:      true,
		ScreenTransparent: g.enableTransparent,
		X11ClassName:      x11WMClass,
		X11InstanceName:   x11WMClass,
	}
}

// Draw satisfies ebiten.Game. It renders the terminal GUI to the ebtien window.
func (g *GUI) Draw(screen *ebiten.Image) {
	if !g.needsRender && !g.cursorEffect.needsFrame() {
		return
	}
	g.render(screen)
	g.needsRender = false
}

func (g *GUI) render(screen *ebiten.Image) {
	screen.Clear()
	cells := g.writer.RawCells()
	if g.links.armed() {
		cells = g.links.overlay(cells)
	}
	g.renderer.Draw(screen, cells, g.writer.Images(), g.cursor.show,
		g.cursor.pos, g.cursor.style)
	if g.printFPS {
		ebitenutil.DebugPrint(screen, fmt.Sprintf("FPS: %0.2f", ebiten.ActualFPS()))
	}
}

// Screenshot saves a PNG of the latest drawn handler content and returns its
// path after the file is closed. It must run on the GUI event loop. It returns
// an error if the GUI is unavailable, closed, has no drawn content since its
// last resize, or has no configured screenshot directory.
func (g *GUI) Screenshot() (string, error) {
	if g == nil {
		return "", errors.New("screenshots require GUI mode; unavailable with --tui")
	}
	if g.screenshotDir == "" {
		return "", errors.New("screenshot directory is not configured")
	}
	if g.publish.Load()&publishClosed != 0 {
		return "", errors.New("cannot take a screenshot: GUI is closed")
	}
	if !g.hasContent {
		return "", errors.New("cannot take a screenshot: no rendered content available")
	}
	width := int(float64(g.width) * g.deviceScale)
	height := int(float64(g.height) * g.deviceScale)
	screen := ebiten.NewImage(width, height)
	defer screen.Deallocate()
	g.render(screen)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	screen.ReadPixels(img.Pix)
	return writeScreenshot(g.screenshotDir, img)
}

func writeScreenshot(dir string, img image.Image) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("create screenshots directory: %w", err)
	}
	// Consumers discover completed screenshots by their non-hidden filenames.
	name := ".screenshot-" + time.Now().UTC().Format("20060102T150405.000000000Z") + "-*.png"
	f, err := os.CreateTemp(dir, name)
	if err != nil {
		return "", fmt.Errorf("create screenshot: %w", err)
	}
	defer os.Remove(f.Name())
	err = png.Encode(f, img)
	err = errors.Join(err, f.Close())
	if err != nil {
		return "", fmt.Errorf("write screenshot: %w", err)
	}
	path := filepath.Join(dir, filepath.Base(f.Name())[1:])
	if err := os.Rename(f.Name(), path); err != nil {
		return "", fmt.Errorf("publish screenshot: %w", err)
	}
	return path, nil
}

// NeedsRender reports whether the next Draw will repaint the screen,
// i.e. the handler produced new content since the last render. It is
// false on an idle frame that Draw would early-out. Draw clears the flag
// after repainting.
func (g *GUI) NeedsRender() bool {
	return g.needsRender
}

// SetForceFullRepaint selects whether Draw repaints the entire retained frame.
// Changing the mode schedules a render so callers can compare strategies for
// the current cell buffer without dispatching another handler event.
func (g *GUI) SetForceFullRepaint(force bool) {
	g.forceFullRepaint = force
	if g.renderer != nil {
		g.renderer.forceFullRepaint = force
	}
	g.needsRender = true
}

// SetAppIcon shows icon, from the next Update on, as the window icon on
// Linux and as the Dock and application switcher icon on macOS, or restores
// the default icon when icon is nil. It must run on the GUI event loop or
// before Run.
func (g *GUI) SetAppIcon(icon *AppIcon) {
	if icon == nil && g.appIcon == nil {
		return
	}
	g.appIcon = icon
	g.appIconPending = true
}

// AppIcon returns the icon SetAppIcon set last, or nil for the default
// icon. It must run on the GUI event loop.
func (g *GUI) AppIcon() *AppIcon {
	return g.appIcon
}

// SetWindowTitle titles the window title from the next Update on: the name
// that the taskbar, the window switcher and Mission Control show for it.
// It must run on the GUI event loop.
func (g *GUI) SetWindowTitle(title string) {
	if title == g.windowTitle {
		return
	}
	g.windowTitle = title
	g.windowTitlePending = true
}

// WindowTitle returns the title Run or SetWindowTitle set last. It must
// run on the GUI event loop.
func (g *GUI) WindowTitle() string {
	return g.windowTitle
}

// PublishEvent returns true only if ev's UserFunc will run exactly once.
func (g *GUI) PublishEvent(ev term.Event) bool {
	if ev.Type == term.EventInterrupt && ev.Raw == nil && ev.UserFunc == nil {
		g.interruptPending.Store(true)
		g.scheduleFrame()
		return true
	}
	if animframe.IsEvent(ev) {
		g.animationPending.Store(true)
		g.scheduleFrame()
		return true
	}
	if !g.beginEnqueue() {
		return false
	}
	select {
	case g.updateChan <- ev:
		g.endEnqueue()
		g.scheduleFrame()
		return true
	default:
		g.endEnqueue()
		return false
	}
}

func (g *GUI) beginEnqueue() bool {
	for {
		v := g.publish.Load()
		if v&publishClosed != 0 {
			return false
		}
		if g.publish.CompareAndSwap(v, v+1) {
			return true
		}
	}
}

func (g *GUI) endEnqueue() {
	if g.publish.Add(^uint64(0)) == publishClosed {
		close(g.enqueued)
	}
}

// scheduleFrame wakes the run loop. Before ebiten's first Game callback
// the UI is still being set up on the main thread and the wake-up traps
// inside GLFW; the first frame picks up whatever was published.
func (g *GUI) scheduleFrame() {
	if !g.started.Load() {
		return
	}
	ebiten.ScheduleFrame()
}

// awaitEchoInterrupt reports whether an interrupt was published within
// the echo budget. It sleeps in short slices because interrupts arrive
// on an atomic flag with no signalling channel; with vsync the sleep
// shifts Draw later within the same frame rather than delaying the
// present.
func (g *GUI) awaitEchoInterrupt() bool {
	deadline := time.Now().Add(echoWaitBudget)
	for !g.interruptPending.Load() {
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(echoPollInterval)
	}
	return true
}

// Update satisfies ebiten.Game. It's called every time a new frame is to be scheduled.
func (g *GUI) Update() error {
	g.started.Store(true)
	g.pendingEvents = append(g.pendingEvents, g.mouse.processMouse()...)
	g.pendingEvents = g.input.processEvents(g.pendingEvents)
	g.pendingEvents = append(g.pendingEvents, g.processWindowClosed()...)
	// A shader runs under the UI lock, as in the Draw that placed it. The
	// loop also wakes between the frames of one that plays, and those
	// ticks leave the lock to whoever waits for it.
	if woken := g.shaderWoken.Swap(false); g.shaders.Playing() &&
		(woken || !g.shaderClock().Before(g.shaderDue)) {
		g.mu.Lock()
		g.playShaders()
		g.mu.Unlock()
	}
	needsDraw := g.needsDraw

	// Underlines must appear and disappear on the modifier alone, with no
	// mouse movement and no handler event, so a transition renders by itself.
	if g.links.setMeta(g.input.metaHeld()) {
		g.needsRender = true
	}
	if g.links.armed() {
		g.links.pointAt(g.mouse.clampedCoordinates(), g.writer.RawCells())
	}
	// Before the idle return: a handler may have set the shape of the
	// last mouse event after it was dispatched.
	g.pointer.sync()

	interruptPending := g.interruptPending.Swap(false)
	animationFrame := g.animationPending.Swap(false)
	for len(g.updateChan) > 0 {
		g.pendingEvents = append(g.pendingEvents, <-g.updateChan)
	}
	if interruptPending {
		g.pendingEvents = append(g.pendingEvents, term.Event{Type: term.EventInterrupt})
		if g.prevTickKey {
			g.echoLikely = true
		}
	}

	// The loop wakes on every vsync whether or not anything happened.
	// Taking the UI lock to do nothing would contend, for no benefit,
	// with the extension RPC goroutines that need it, and the loop holds
	// it for the whole tick. An empty queue means no interrupt was
	// pending either, so no draw and no echo wait can be owed.
	if len(g.pendingEvents) == 0 && !needsDraw && !animationFrame && g.drag.idle() &&
		!g.appIconPending && !g.windowTitlePending {
		g.prevTickKey = false
		g.iteration++
		return nil
	}

	// set context with default iteration
	ctx := tui.ContextWithIteration(g.ctx, g.iteration)

	g.mu.Lock()
	defer g.mu.Unlock()

	// protect drag callback handler with mutex
	// so it can safely update UI state
	needsDraw = g.drag.poll() || needsDraw

	keyEvents := 0
	sawInterrupt := interruptPending
	for i, ev := range g.pendingEvents {
		switch ev.Type {
		case term.EventInterrupt:
			sawInterrupt = true
			if ev.UserFunc != nil {
				// Off the queue before it runs: Close runs the ticks left on
				// it, and one that panicked must not run again.
				g.pendingEvents[i].UserFunc = nil
				ev.UserFunc()
				needsDraw = true
				continue
			}
			var payloadCtx context.Context
			if ev.Raw == nil {
				payloadCtx = context.Background() // no iterationID
			} else {
				if id, ok := tui.IterationFromRawBytes(ev.Raw); ok {
					// override writer context with a specific iteration ID
					// that might not be this tick's iteration ID
					payloadCtx = tui.ContextWithIteration(g.ctx, id)
				} else {
					// override writer context with a user-payload
					payloadCtx = term.ContextWithPayload(g.ctx, ev.Raw)
				}
			}
			needsDraw, animationFrame = false, false
			g.drawHandler(payloadCtx)
		case term.EventError, term.EventResize:
			/* not dispatched by GUI */
		case term.EventMouse:
			if g.links.handleMouse(ev, g.writer.RawCells()) {
				continue
			}
			if ev.Context == nil {
				ev.Context = context.Background()
			}
			ev.Context = term.ContextWithPointer(ev.Context, g.pointer.next())
			fallthrough
		default:
			if ev.Type == term.EventKey {
				keyEvents++
			}
			needsDraw = true
			exit, _ := g.handler.Handle(ev)
			if exit {
				if ebiten.IsFocused() {
					g.lastPositionX, g.lastPositionY = ebiten.WindowPosition()
				}
				n := copy(g.pendingEvents, g.pendingEvents[i+1:])
				clear(g.pendingEvents[n:])
				g.pendingEvents = g.pendingEvents[:n]
				return ErrHandlerExited
			}
		}
	}
	g.pointer.sync()
	g.prevTickKey = keyEvents == 1
	// A lone keystroke on an echoing handler misses its own frame by
	// microseconds: the echo arrives right after this loop. Waiting is
	// bounded per tick, never per event, so backlogged repeat bursts
	// cannot compound it (the per-event wait removed in ff378cf3af froze
	// under key repeat).
	if keyEvents == 1 && !sawInterrupt && g.echoLikely && len(g.updateChan) == 0 {
		if g.awaitEchoInterrupt() && g.interruptPending.Swap(false) {
			needsDraw, animationFrame = false, false
			g.drawHandler(context.Background())
		} else {
			g.echoLikely = false
		}
	}
	if needsDraw {
		g.drawHandler(ctx)
	} else if animationFrame {
		g.drawHandler(animframe.NewContext(g.ctx))
	}
	// After the events, so an icon a UserFunc set shows in its own frame.
	if g.appIconPending {
		g.appIconPending = false
		var images []image.Image
		if g.appIcon != nil {
			images = g.appIcon.images
		}
		g.setAppIcon(images)
	}
	if g.windowTitlePending {
		g.windowTitlePending = false
		g.setWindowTitle(g.windowTitle)
	}

	// Zero the slots before truncating: term.Event contains heap pointers
	// (Err, Raw, UserFunc, Context) and a bare [:0] reslice would otherwise
	// keep payloads from previously-buffered events reachable until overwritten.
	clear(g.pendingEvents)
	g.pendingEvents = g.pendingEvents[:0]
	g.iteration++
	return nil
}

// Layout satisfies ebiten.Game. It provides the terminal gui size in pixels.
func (g *GUI) Layout(width, height int) (int, int) {
	g.started.Store(true)
	s := g.fontManager.DeviceScale()

	// resize handler only if effective size has changed
	if g.width != width || g.height != height || g.deviceScale != s {
		if g.deviceScale != s {
			g.log(log.DebugLevel, "reloading font due to "+
				"device scale change: %f vs %f", g.deviceScale, s)
			// reloading font shouldn't really fail
			_ = g.fontManager.ReloadFont()
		}
		g.mu.Lock()
		g.resize(width, height, s)
		g.mu.Unlock()
	}

	return int(float64(width) * s), int(float64(height) * s)
}

// MinimizeWindow minimizes the window.
func (g *GUI) MinimizeWindow() {
	ebiten.MinimizeWindow()
}

// Offscreen reports whether NewOffscreen created g, so that it has no
// window for platform UI to attach to.
func (g *GUI) Offscreen() bool {
	return g.offscreen
}

// MaximizeWindow maximizes the window.
func (g *GUI) MaximizeWindow() {
	ebiten.MaximizeWindow()
}

// RestoreWindow restores the window from its maximized or minimized state.
func (g *GUI) RestoreWindow() {
	ebiten.RestoreWindow()
}

// SetFullscreen changes the current mode to fullscreen or not.
//
// When on, the GUI screen is automatically enlarged
// to fit with the monitor. The current scale value is ignored.
//
// On desktops, Ebitengine uses 'windowed' fullscreen mode, which doesn't change
// your monitor's resolution.
//
// SetFullscreen does nothing on macOS when the window is fullscreened
// natively by the macOS desktop instead of SetFullscreen(true).
func (g *GUI) SetFullscreen(fullscreen bool) {
	ebiten.SetFullscreen(fullscreen)
}

// SetWindowPosition sets the window position.
// The position is an offset from the upper-left corner of the current monitor,
// in device-independent pixels.
// It sets the original window position in fullscreen mode.
func (g *GUI) SetWindowPosition(x, y int) {
	ebiten.SetWindowPosition(x, y)
}

// SetWindowSize sets the window size,
// even if the application is in fullscreen mode,
// it will set the original window size.
//
// SetWindowSize panics if width or height is not a positive number.
func (g *GUI) SetWindowSize(width, height int) {
	ebiten.SetWindowSize(width, height)
}

// IncreaseFontSize increases the size of the rendered font,
// making the interface appear bigger.
func (g *GUI) IncreaseFontSize() error {
	err := g.fontManager.IncreaseSize()
	if err == nil {
		g.resize(g.width, g.height, g.fontManager.DeviceScale())
	}
	return err
}

// DecreaseFontSize increases the size of the rendered font,
// making the interface appear bigger.
func (g *GUI) DecreaseFontSize() error {
	err := g.fontManager.DecreaseSize()
	if err == nil {
		g.resize(g.width, g.height, g.fontManager.DeviceScale())
	}
	return err
}

// IncreaseCellWidth increases the width of the rendered font cells.
func (g *GUI) IncreaseCellWidth() error {
	err := g.fontManager.IncreaseCellWidth()
	if err == nil {
		g.resize(g.width, g.height, g.fontManager.DeviceScale())
	}
	return err
}

// DecreaseCellWidth decreases the width of the rendered font cells.
func (g *GUI) DecreaseCellWidth() error {
	err := g.fontManager.DecreaseCellWidth()
	if err == nil {
		g.resize(g.width, g.height, g.fontManager.DeviceScale())
	}
	return err
}

// IncreaseLineHeight increases the size of the rendered font,
// making the interface appear bigger.
func (g *GUI) IncreaseLineHeight() error {
	err := g.fontManager.IncreaseLineHeight()
	if err == nil {
		g.resize(g.width, g.height, g.fontManager.DeviceScale())
	}
	return err
}

// DecreaseLineHeight increases the size of the rendered font,
// making the interface appear bigger.
func (g *GUI) DecreaseLineHeight() error {
	err := g.fontManager.DecreaseLineHeight()
	if err == nil {
		g.resize(g.width, g.height, g.fontManager.DeviceScale())
	}
	return err
}

// SetFont sets the font collection identified by the given family name.
// If family is set to an empty string, the default builtin font is used.
func (g *GUI) SetFont(family string) error {
	err := g.fontManager.SetFontByFamilyName(family)
	if err == nil {
		g.resize(g.width, g.height, g.fontManager.DeviceScale())
	}
	return err
}

// SetTheme sets the color theme to be used in the next render iteration.
// The theme must have been passed via WithColorThemes option before, otherwise
// this function returns an error.
func (g *GUI) SetTheme(name string) (Theme, error) {
	defer g.resize(g.width, g.height, g.fontManager.DeviceScale())

	g.resetTheme()
	if name == "" {
		return Theme{}, nil
	}

	theme, ok := g.colorThemes[name]
	if !ok {
		return Theme{}, fmt.Errorf("unkown theme '%s'", name)
	}
	g.setTheme(name, theme)
	return theme, nil
}

// SetColorThemes replaces the set of themes available to SetTheme and Themes.
// If the active theme is in themes, it is re-applied so a redefinition takes
// effect, and its definition is returned with true. Otherwise it returns
// false and the current colors are left alone: an active theme missing from
// themes keeps rendering until the next SetTheme.
// Like SetTheme, it must be called on the GUI loop.
func (g *GUI) SetColorThemes(themes map[string]Theme) (Theme, bool) {
	g.colorThemes = themes
	if g.theme == "" {
		return Theme{}, false
	}
	if _, ok := themes[g.theme]; !ok {
		return Theme{}, false
	}
	theme, err := g.SetTheme(g.theme)
	return theme, err == nil
}

// Theme returns the current theme. An empty string
// indicates that no theme is set, so the default color scheme,
// is used.
func (g *GUI) Theme() string {
	return g.theme
}

// Themes returns the list of themes configured via WithColorThemes.
func (g *GUI) Themes() []string {
	var themes []string
	for name := range g.colorThemes {
		themes = append(themes, name)
	}
	return themes
}

// SetOpacity sets the background and foreground opacity.
// It has no effect if WithTransparentBackground has not
// been passed as an option to this GUI.
func (g *GUI) SetOpacity(background, foreground float64) {
	g.bgOpacity = background
	g.fgOpacity = foreground
	g.resize(g.width, g.height, g.fontManager.DeviceScale())
}

// SetBackgroundBlur sets the background blur of the window.
// It has no effect until the opacity is changed to be < 1.
// It has no effect if WithTransparentBackground has not
// been passed as an option to this GUI.
func (g *GUI) SetBackgroundBlur(radius int) {
	// if user is trying to remove blur, it will naturally
	// try to set it to 0, but radius 0 is interpreted as no-op
	// by ebiten.
	if radius == 0 {
		radius = 1
	}
	ebiten.SetWindowBackgroundBlur(radius)
	g.resize(g.width, g.height, g.fontManager.DeviceScale())
}

// AvailableFontFamilies returns an iterator with the available
// font families on the system.
func (g *GUI) AvailableFontFamilies() (iterator.Iterator[string], error) {
	return g.fontManager.AvailableFontFamilies()
}

// Size returns the current window width and height in pixels.
func (g *GUI) Size() (width, height int) {
	return g.width, g.height
}

// LastPosition returns the last window position in pixels offset, before
// GUI exits. If GUI is still running, this method returns 0, 0.
func (g *GUI) LastPosition() (x, y int) {
	return g.lastPositionX, g.lastPositionY
}

func (g *GUI) drawHandler(ctx context.Context) {
	g.draws++
	ctx = animframe.ContextWithDraw(ctx, g.draws)
	// Every draw redraws the whole handler, so whatever the device
	// rendered for an earlier draw and not for this one is no longer
	// placed, and End can free it.
	g.shaders.Begin(pixelSize(g.fontManager), g.shaderTheme)
	g.writer.SetContext(gshader.ContextWithDevice(frameContext(ctx, g.fontManager), g.shaders))
	_ = g.writer.Clear(g.defaultAttr)
	g.handler.Draw(g.writer)
	g.shaders.End(g.shaderClock())
	g.cursor.pos, g.cursor.style, g.cursor.show = g.handler.Cursor()
	g.hasContent = true
	g.needsDraw = false
	g.needsRender = true
	g.links.invalidate()
	g.playShaders()
}

// playShaders renders the frames now due of the animations the last draw
// left the device playing, such as a wallpaper's, and wakes the loop when
// the next is due. The window is rendered again with them, but nothing is
// drawn: a frame costs no draw of the windows around it. A draw follows
// only an animation that stopped, for its component to see that it did.
func (g *GUI) playShaders() {
	now := g.shaderClock()
	changed, stopped, next := g.shaders.Advance(now)
	g.needsRender = g.needsRender || changed
	if stopped {
		g.needsDraw = true
		g.scheduleFrame()
	}
	g.shaderDue = next
	if next.IsZero() {
		return
	}
	wait := max(time.Millisecond, next.Sub(now))
	if g.shaderTimer == nil {
		g.shaderTimer = time.AfterFunc(wait, func() { debug.CapturePanicReport(g.wakeForShaders) })
		return
	}
	g.shaderTimer.Reset(wait)
}

// wakeForShaders wakes the loop to play the shaders, whatever shaderClock
// makes of the time by then: a clock that went back must not leave an
// animation waiting for a wake that already came.
func (g *GUI) wakeForShaders() {
	g.shaderWoken.Store(true)
	g.scheduleFrame()
}

func (g *GUI) resize(width, height int, deviceScale float64) {
	g.width = width
	g.height = height
	g.deviceScale = deviceScale

	cellsWidth := g.fontManager.CellsWidth(g.width)
	cellsHeight := g.fontManager.CellsHeight(g.height)
	g.log(log.DebugLevel, "resize: pixels width: %d, height: %d, "+
		"device scale %f; cells width: %d, height: %d",
		width, height, deviceScale, cellsWidth, cellsHeight)

	g.handler.Resize(cellsWidth, cellsHeight)
	g.mouse.resize(cellsWidth, cellsHeight)
	g.cellPixelSize.Store(uint64(math.Round(g.fontManager.PixelX(1)))<<32 |
		uint64(math.Round(g.fontManager.PixelY(1))))
	g.writer = cell.NewBufferWriter(g.ctx, cellsWidth, cellsHeight)
	g.hasContent = false
	if g.renderer != nil {
		g.renderer.deallocate()
	}
	g.renderer = newRenderer(g.width, g.height, g.deviceScale,
		g.fontManager, g.bgOpacity, g.fgOpacity, g.enableLigatures,
		g.cursorAttributes, g.defaultAttr)
	g.renderer.forceFullRepaint = g.forceFullRepaint
	g.renderer.cursorEffect = &g.cursorEffect
	g.shaderTheme = g.renderer.shaderTheme()
	// The palette may have changed with the theme, which Begin cannot
	// tell from the default colours alone.
	g.shaders.Invalidate()
	g.cursorEffect.reset()
	g.needsDraw = true
}

// renderCells is the shaderdevice.CellRenderer of the GUI's device: cells
// drawn as the current renderer draws the window.
func (g *GUI) renderCells(dst *ebiten.Image, cells [][]term.Cell, images []term.Image) {
	g.renderer.renderCells(dst, cells, images)
}

// SetAltModifier selects which Alt key produces layout characters. It must
// be called before Run or on the event loop, such as from Handle or a
// UserFunc.
func (g *GUI) SetAltModifier(modifier AltModifier) {
	g.input.setAltModifier(modifier)
}

// SetKeyMapping replaces the key remapping table applied to GUI input before
// events reach the handler. The map is keyed by the term.KeyComb a physical
// key would naturally produce, including keys such as CapsLock that produce
// no event unless remapped, and maps it to the combination to deliver
// instead. A nil map removes every remap. Like SetAltModifier, it must be
// called before Run or on the event loop.
func (g *GUI) SetKeyMapping(m map[term.KeyComb]term.KeyComb) {
	g.input.setKeyMapping(m)
}

// SetCursorEffect plays the Kage shader src over the whole window for
// duration every time the cursor jumps. The shader reads the window, as
// drawn below the cursor, from imageSrc0, and the color it returns
// replaces the pixel. The uniforms it may declare are:
//
//   - Time float: seconds since the cursor jumped.
//   - Duration float: duration in seconds.
//   - Cursor vec4: x, y, width and height in pixels of the cursor.
//   - PreviousCursor vec4: the same, for where the cursor jumped from.
//   - CursorColor vec4: the cursor color, premultiplied.
//
// A jump is a move of at least MinJumpRows rows, or of at least
// MinJumpColumns columns along a row, which the shader may declare as
// integer constants of at least 1. They default to 2 and 9, so typing,
// Enter and line wraps play nothing; a shader that sets both to 1 plays
// on every keystroke and pays for it on every frame while typing.
// Smaller moves keep a playing effect going, with Cursor following them.
//
// A nil src or a non-positive duration turns the effect off. An error,
// which also turns it off, means src did not compile, declares one of the
// uniforms above with another type, or sets a jump constant to anything
// but an integer literal of at least 1. Like SetKeyMapping, it must be
// called before Run or on the event loop.
func (g *GUI) SetCursorEffect(src []byte, duration time.Duration) error {
	g.cursorEffect.shader = nil
	g.cursorEffect.reset()
	if src == nil || duration <= 0 {
		return nil
	}
	shader, jump, err := compileCursorEffect(src)
	if err != nil {
		return err
	}
	g.cursorEffect.shader, g.cursorEffect.jump = shader, jump
	g.cursorEffect.duration = duration
	return nil
}

// CellPixelSize reports the cell pitch in device pixels, which is what
// image placements are scaled by and what the kitty graphics protocol
// advertises to clients. It is zero before the first resize and safe
// to call from any goroutine.
func (g *GUI) CellPixelSize() (width, height int) {
	packed := g.cellPixelSize.Load()
	return int(packed >> 32), int(packed & 0xffffffff)
}

func (g *GUI) log(level log.Level, msg string, args ...any) {
	if !log.IsLevelEnabled(level) {
		return
	}
	log.WithFields(log.Fields{
		logging.KeyClass: "gui",
	}).Logf(level, msg, args...)
}

func (g *GUI) resetTheme() {
	tcell.SetColorValues(g.originalColorValues)

	g.theme = ""
	g.defaultAttr.Fg = term.FromTcellColor(tcell.ColorWhite)
	g.defaultAttr.Bg = term.FromTcellColor(tcell.ColorBlack)
	g.cursorAttributes = term.Attributes{Bg: term.FromTcellColor(tcell.ColorRed)}
}

func (g *GUI) setTheme(name string, theme Theme) {
	m := make(map[tcell.Color]int32, len(theme.Colors))
	for color, value := range theme.Colors {
		m[color] = value.Hex()
	}
	tcell.MergeColorValues(m)

	g.theme = name
	g.defaultAttr.Fg = term.FromTcellColor(theme.Foreground)
	g.defaultAttr.Bg = term.FromTcellColor(theme.Background)
	g.cursorAttributes = term.Attributes{Bg: term.FromTcellColor(theme.Cursor)}
}
