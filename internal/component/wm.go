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

package component

import (
	"context"
	"image"
	"slices"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/imageuri"
)

// WindowManagerConfig represents the configuration for a WindowManager
// to be initialized.
type WindowManagerConfig struct {
	Frame            bool
	FrameAttr        term.Attributes
	ScrollBarAttr    term.Attributes
	ScrollBarCharSet component.ScrollBarCharSet
	// ScrollBarOutset stretches each image of ScrollBarCharSet.Graphics
	// over this many cells left of its own, covering them. Where the
	// frame's scroll bar charset names an image, those cells grab the
	// thumb as the bar does. Negative values are 0.
	ScrollBarOutset int
	component.FrameCharSet
	// FloatingFrameCharSet overrides the normal frame of floating windows only.
	// Nil keeps FrameCharSet; a non-nil value is used without merging empty slots.
	FloatingFrameCharSet *component.FrameCharSet
	NoMaxSize            bool
	// FloatingOwnBorder tells that floating windows without the frame
	// Frame gives them draw a border of their own around their content:
	// a window at least 3 cells wide and tall leaves the cells under its
	// outermost ring as they are, for the transparent pixels of that
	// border's images to show them, and its background treats the ring
	// as a border.
	FloatingOwnBorder bool

	// WindowBar replaces the top frame line of floating windows with a
	// solid bar drawn with WindowBarCharSet, and displays CloseIcon at
	// the top-left of the bar. It has no effect when Frame is false.
	WindowBar        bool
	WindowBarCharSet WindowBarCharSet
	CloseIcon        rune
	CloseIconAttr    term.Attributes

	// Background is the background of every window that
	// Window.SetBackground gives none of its own.
	Background WindowBackground

	// FrameGraphicsImages holds the images of FrameCharSet.Graphics,
	// ScrollBarCharSet.Graphics, WindowBarCharSet.Graphics and the
	// windows' background graphics. Without it, or without Interrupter,
	// frames and window bars draw their runes only, and backgrounds their
	// colour only.
	FrameGraphicsImages *imageuri.Cache
	// Interrupter is signalled each time an image of the frames'
	// graphics loads, so the host repaints with it.
	Interrupter term.Interrupter
}

// WindowBarCharSet is the set of characters used to draw the window
// bar over a floating window's top frame line.
type WindowBarCharSet struct {
	Left, Horizontal, Right rune

	// Graphics names an image for each slot, which writers that can draw
	// images show in place of its rune, under the close icon and title.
	Graphics WindowBarGraphics
}

// WindowBarGraphics names an image for each slot of a WindowBarCharSet:
// Left for the bar's first cell, Right for its last and Horizontal for
// every cell between. An empty URI leaves the slot to its rune.
type WindowBarGraphics struct {
	Left, Horizontal, Right string

	// CornerWidth is how many cells of the bar each end's image covers,
	// from the end inward, in place of the Horizontal images there,
	// which an end that names no image or does not draw leaves to them.
	// The close icon keeps its cell under the left end, and the title
	// stays out of both. Outset reaches past those cells. 0 means 1.
	CornerWidth int

	// Outset stretches the Left and Right images past their cells.
	Outset WindowBarOutset

	// Overlay draws each image over its slot's rune, which shows through
	// the image's transparent pixels, and keeps the bar's colors behind
	// the close icon and title. Otherwise each image replaces its rune,
	// and the icon and title sit on the frame's background.
	Overlay bool
}

// Empty reports whether g names no image, whatever its CornerWidth,
// Outset and Overlay.
func (g WindowBarGraphics) Empty() bool {
	return g.Left == "" && g.Horizontal == "" && g.Right == ""
}

// WindowBarOutset is how far the images of a window bar's ends reach past
// their cells: Top rows above the bar, Bottom rows down the window's
// sides, Sides cells outward and Inward cells toward the bar's other end.
// HorizontalTop is how many rows above the bar each Horizontal image
// reaches, as one column. They cover whatever is drawn there before them,
// including the close icon, title and window content, are clipped at the
// window manager's edges, and change nothing the pointer reaches. Negative
// values are 0.
type WindowBarOutset struct {
	Top, Bottom, Sides, Inward, HorizontalTop int
}

// WindowBackground is what a window shows wherever its content, frame,
// scroll bar and window bar leave the default background. Graphics'
// images show through those cells, and the cells of the slices that
// show no image take Attr.Bg. Attr.Fg replaces the default foreground of
// those cells, image or not. A cell with AttrReverse keeps its colours.
// Attr's other attributes are ignored.
type WindowBackground struct {
	Attr     term.Attributes
	Graphics BackgroundGraphics
}

// Empty reports whether b leaves its window as the window draws itself.
func (b WindowBackground) Empty() bool {
	return b.Attr.Fg == term.ColorDefault && b.Attr.Bg == term.ColorDefault &&
		b.Graphics.Empty()
}

// WindowBarCloseIconX is the bar-local X offset at which the close
// icon is rendered on a floating window's bar.
const WindowBarCloseIconX = 1

// WindowManager wraps a TileTree to provide an easier API.
type WindowManager struct {
	tree          TileTree
	width, height int
	float         []*floatingNode
	config        WindowManagerConfig

	// this is cached and calculated to figure out
	// how to offset windows when there are minimized floating windows.
	minimizedDirty  bool
	minimizedOffset term.Coordinates
	minimizedHeight int
	minimizedWidth  int
	minimizedPos    map[uint64]windowPos

	graphics *FrameGraphics

	// bgWriter and bgBare are kept to draw backgrounds without
	// allocating.
	bgWriter backgroundWriter
	bgBare   []image.Rectangle
	masks    FrameMasks
	// barText are the images under the text of the window bar being
	// drawn, which drawWindowBar leaves to drawBarText.
	barText []deferredImage
	// barTextWriter is kept so that drawing through it allocates nothing.
	barTextWriter barTextWriter
	// The writers a draw goes through and the cells of a bar's text are
	// kept for the same reason: overflow holds back the tiles'
	// overflowing images, window is the area the minimized windows
	// leave, frame is a tile's, and bar draws a window bar's images. So
	// are the tiles being drawn. A draw must not start another of the
	// same WindowManager.
	overflow overflowDeferWriter
	window   component.VirtualWriter
	frame    component.VirtualWriter
	bar      cellImageWriter
	barCells []windowBarCell
	tiles    []*TileNode
}

// Draw satisfies tui.Component
func (wm *WindowManager) Draw(w term.Writer) {
	wm.DrawWindows(w, nil)
}

// DrawWindows draws every window like Draw, each through the writer
// style returns for it unless style is nil. Images that overflow a tile
// are drawn once every tile is, so that no tile covers them, and before
// the floating windows, which do.
func (wm *WindowManager) DrawWindows(
	w term.Writer, style func(win Window, w term.Writer) term.Writer,
) {
	wm.overflow = overflowDeferWriter{Writer: w, images: wm.overflow.images}
	// The tiles are listed before any is drawn: one that closes another
	// as it is drawn moves those left in the tree.
	wm.tiles = wm.tree.root.appendTiles(wm.tiles[:0])
	for _, t := range wm.tiles {
		if !t.Closed() {
			wm.drawStyled(wm.nodeToWindow(t), &wm.overflow, style)
		}
	}
	clear(wm.tiles)
	wm.overflow.flush()
	wm.overflow.Writer = nil
	for i := 0; i < len(wm.float); {
		fw := wm.float[i]
		wm.drawStyled(wm.nodeToWindow(fw), w, style)
		// A window that closes as it is drawn leaves its place to the
		// next.
		if i < len(wm.float) && wm.float[i] == fw {
			i++
		}
	}
}

func (wm *WindowManager) drawStyled(
	win Window, w term.Writer, style func(win Window, w term.Writer) term.Writer,
) {
	if style != nil {
		w = style(win, w)
	}
	wm.DrawWindow(win, w)
}

// FloatingWindows return a slice of all the open floating windows.
func (wm *WindowManager) FloatingWindows() (ret []Window) {
	for _, w := range wm.float {
		ret = append(ret, wm.nodeToWindow(w))
	}
	return
}

// TileTree returns a TileTree representing all the open tiles.
func (wm *WindowManager) TileTree() *TileTree {
	return &wm.tree
}

// TileLayout returns the current tiled window tree layout.
func (wm *WindowManager) TileLayout() TileLayout {
	layout := wm.tree.Layout()
	layout.Floating = make([]FloatingLayout, 0, len(wm.float))
	for _, win := range wm.float {
		layout.Floating = append(layout.Floating, win.layout())
	}
	return layout
}

// RestoreTileLayout replaces the current tiled layout and returns a map from
// old layout window IDs to newly allocated windows.
func (wm *WindowManager) RestoreTileLayout(
	layout TileLayout,
	content func(windowID uint64) tui.Component,
) map[uint64]Window {
	wm.tree.Iterate(func(node *TileNode) {
		closeTileLayoutContent(node.content)
	})
	for _, win := range wm.float {
		closeTileLayoutContent(win.Content())
		win.wm = nil
	}
	wm.float = make([]*floatingNode, 0)
	nodes := wm.tree.RestoreLayout(layout, func(windowID uint64) tui.Component {
		c := content(windowID)
		if c == nil {
			c = component.Nop()
		}
		if wm.config.Frame {
			c = wm.withFrame(c)
		}
		return c
	})
	ret := make(map[uint64]Window, len(nodes))
	for id, node := range nodes {
		ret[id] = wm.nodeToWindow(node)
	}
	for _, floatingLayout := range layout.Floating {
		c := content(floatingLayout.WindowID)
		if c == nil {
			c = component.Nop()
		}
		floating, ok := c.(component.Floating)
		if !ok {
			if h, ok := c.(tui.Handler); ok {
				floating = staticFloatingHandler{Handler: h, width: wm.width, height: wm.height}
			} else {
				floating = component.StaticFloating(c, wm.width, wm.height)
			}
		}
		if wm.config.Frame {
			floating = wm.withFrame(floating)
		}
		win := newFloatingNode(wm, floating, FloatingConfig{
			Alignment: floatingLayout.Alignment,
			Offset:    floatingLayout.Offset,
			NoBar:     floatingLayout.NoBar,
			Title:     floatingLayout.Title,
		}, wm.minimizedWidth, wm.minimizedHeight)
		win.moved = floatingLayout.Moved
		wm.applyWindowBar(win)
		wm.float = append(wm.float, win)
		ret[floatingLayout.WindowID] = wm.nodeToWindow(win)
		if floatingLayout.MinimizedAlignment != 0 {
			win.minimized = floatingLayout.MinimizedAlignment
			win.minimizedPadding = floatingLayout.MinimizedPadding
		}
	}
	wm.Resize(wm.width, wm.height)
	return ret
}

type staticFloatingHandler struct {
	tui.Handler
	width, height int
}

func (s staticFloatingHandler) Dimensions() (int, int) {
	return s.width, s.height
}

func (s staticFloatingHandler) Content() tui.Handler {
	return s.Handler
}

func closeTileLayoutContent(c tui.Component) {
	if frame, ok := c.(*component.Frame); ok {
		c = frame.Content()
	}
	if closer, ok := c.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
}

// DrawWindow can be used to arbitrarily draw floating windows returned
// by FloatingWindows. If win is not a floating window, this method will panic.
// A window with a background, or a floating window with images in its
// border, is cleared first and draws it last.
func (wm *WindowManager) DrawWindow(win Window, w term.Writer) {
	if wm.minimizedDirty {
		wm.Resize(wm.width, wm.height)
	}

	t, ok := wm.backgroundTarget(win)
	if !ok {
		wm.drawWindow(win, w)
		wm.drawBarText(w)
		return
	}
	wm.bgWriter.begin(w, t, &wm.masks)
	wm.drawWindow(win, &wm.bgWriter)
	wm.drawBackground(t)
}

// backgroundTarget is where a window draws its background, in cells of
// the window manager's writer.
type backgroundTarget struct {
	bg WindowBackground
	// area is the cells the window covers, and interior those of them
	// it clears, which leaves the cells under a floating window's border
	// showing through its images.
	area, interior image.Rectangle
	// framed reports that a border takes the outermost ring of area.
	framed bool
	// under reports that the cells under the border show what is under
	// the window, as those of a floating window do.
	under bool
	// backdrop reports that the window's content may draw a picture under
	// the cells of its frame, one cell thick, to show inside its lines.
	backdrop bool
}

// insides reports whether the window paints the inside of the lines its
// border's images draw with its colour. The default background is what
// a tile's border shows outside its lines already.
func (t backgroundTarget) insides() bool {
	return t.bg.Attr.Bg != term.ColorDefault || t.under
}

func (wm *WindowManager) backgroundTarget(win Window) (backgroundTarget, bool) {
	t := backgroundTarget{bg: win.Background()}
	switch n := win.node.(type) {
	case *floatingNode:
		if n.minimized != 0 {
			return backgroundTarget{}, false
		}
		t.area = image.Rect(0, 0, n.realWidth, n.realHeight).Add(
			image.Pt(n.realOffset.X, n.realOffset.Y))
		t.interior = t.area
		if frame, ok := n.bordered(); ok {
			pos := frame.ContentPosition()
			w, h := frame.ContentSize()
			t.interior = image.Rect(pos.X, pos.Y, pos.X+w, pos.Y+h).Add(t.area.Min)
			t.framed, t.under = true, true
		} else if inner, ok := n.ownBorderInterior(); ok {
			t.interior, t.framed, t.under = inner, true, true
		}
	case *TileNode:
		pos := n.Position()
		t.area = image.Rect(pos.X, pos.Y, pos.X+n.width, pos.Y+n.height)
		t.interior = t.area
		t.framed = wm.config.Frame
		if frame, ok := n.Content().(*component.Frame); ok && t.framed && wm.graphics != nil {
			w, h := frame.ContentSize()
			t.backdrop = frame.ContentPosition() == term.Coordinates{X: 1, Y: 1} &&
				w == n.width-2 && h == n.height-2
		}
	}
	if t.bg.Empty() && !t.backdrop && (!t.under || wm.graphics == nil) {
		return backgroundTarget{}, false
	}
	screen := image.Rect(0, 0, wm.minimizedWidth, wm.minimizedHeight)
	offset := image.Pt(wm.minimizedOffset.X, wm.minimizedOffset.Y)
	t.area = t.area.Intersect(screen).Add(offset)
	t.interior = t.interior.Intersect(screen).Add(offset)
	return t, !t.area.Empty()
}

func (wm *WindowManager) drawBackground(t backgroundTarget) {
	bg, area := t.bg, t.area
	w := wm.bgWriter.Writer
	bare := wm.bgBare[:0]
	if wm.graphics != nil && !bg.Graphics.Empty() {
		bare = wm.graphics.DrawBackground(w, bg.Graphics, area, bare)
	} else {
		bare = append(bare, area)
	}
	wm.bgBare = bare
	// The bar's text keeps what is under the window, which a writer
	// shows under the text along with the images drawn over it after.
	wm.barTextWriter = barTextWriter{backgroundWriter: &wm.bgWriter, inside: bg.Attr.Bg, bare: bare}
	wm.drawBarText(&wm.barTextWriter)
	// Unless a picture of the content goes under it.
	insides := t.insides()
	if insides || wm.bgWriter.backdrops {
		wm.fillBorderInsides(bg.Attr.Bg, insides, area, bare)
		wm.fillSpills(area, bare)
	}
	if bg.Attr.Fg == term.ColorDefault && bg.Attr.Bg == term.ColorDefault {
		return
	}
	if bg.Attr.Bg != term.ColorDefault {
		wm.fillShiftedGaps(bg.Attr.Bg, area, bare)
	}
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			d := wm.bgWriter.cells[(y-area.Min.Y)*area.Dx()+x-area.Min.X]
			if d&cellDefaultBg == 0 || d&(cellSprite|cellMasked) == cellSprite|cellMasked {
				continue
			}
			var attr term.Attributes
			if d&cellDefaultFg != 0 {
				attr.Fg = bg.Attr.Fg
			}
			p := image.Pt(x, y)
			// The window's colour would cover the picture the content
			// drew under the cell, or what the bar's text keeps under it.
			if slices.ContainsFunc(bare, p.In) && d&(cellBackdrop|cellMasked) == 0 {
				attr.Bg = bg.Attr.Bg
			}
			if attr != (term.Attributes{}) {
				w.UnionAttributes(term.Coordinates{X: x, Y: y}, attr)
			}
		}
	}
}

func (wm *WindowManager) fillBorderInsides(c term.Color, insides bool, area image.Rectangle, bare []image.Rectangle) {
	w := &wm.bgWriter
	for _, s := range w.sprites {
		i := s.i
		if w.cells[i]&(cellSprite|cellMasked) != cellSprite {
			continue
		}
		if gshader.IsRendering(s.img.Src) {
			// The shader paints the inside of its line itself, or the
			// outside over a picture of the content.
			w.cells[i] |= cellMasked
			continue
		}
		backdrop := w.cells[i]&cellBackdrop != 0
		if !backdrop && !insides {
			continue
		}
		p := image.Pt(area.Min.X+i%area.Dx(), area.Min.Y+i/area.Dx())
		if !slices.ContainsFunc(bare, p.In) {
			continue
		}
		sides := RingSides(p, area)
		var fill term.Image
		var ok bool
		if backdrop {
			fill, ok = wm.masks.Outside(s.img, sides, term.ColorDefault)
		} else {
			fill, ok = wm.masks.Inside(s.img, sides, c)
		}
		if !ok || !w.Writer.DrawImage(fill) {
			continue
		}
		w.cells[i] |= cellMasked
	}
}

func (wm *WindowManager) fillSpills(area image.Rectangle, bare []image.Rectangle) {
	w := &wm.bgWriter
	for y := area.Min.Y; y < area.Max.Y; y += max(1, area.Dy()-1) {
		for x := area.Min.X; x < area.Max.X; x++ {
			p := image.Pt(x, y)
			i, _ := w.index(term.Coordinates{X: x, Y: y})
			if w.cells[i]&cellMasked == 0 &&
				(w.cells[i]&cellKept == 0 || slices.ContainsFunc(bare, p.In)) {
				continue
			}
			sides := RingSides(p, area)
			n, ok := w.spill(i, sides)
			if !ok || w.cells[n]&cellDefaultBg != 0 || w.bg[n] == term.ColorDefault {
				continue
			}
			w.Writer.DrawImage(term.Image{
				Fill: true, FillColor: w.bg[n],
				Pos:   term.Coordinates{X: area.Min.X + n%area.Dx(), Y: area.Min.Y + n/area.Dx()},
				Width: 1, Height: 1,
				Layer:                        term.ImageLayerBelowText,
				VerticalRenderOffset:         sides == SideBottom,
				NegativeVerticalRenderOffset: sides == SideTop,
			})
		}
	}
}

func (wm *WindowManager) fillShiftedGaps(c term.Color, area image.Rectangle, bare []image.Rectangle) {
	w := wm.bgWriter.Writer
	for y := area.Min.Y; y < area.Max.Y; y++ {
		start := -1
		for x := area.Min.X; x <= area.Max.X; x++ {
			var d cellDefaults
			if x < area.Max.X {
				d = wm.bgWriter.cells[(y-area.Min.Y)*area.Dx()+x-area.Min.X]
			}
			shifted := d&(cellShifted|cellFilled) == cellShifted &&
				slices.ContainsFunc(bare, image.Pt(x, y).In)
			switch {
			case shifted && start < 0:
				start = x
			case !shifted && start >= 0:
				w.DrawImage(term.Image{
					Fill: true, FillColor: c,
					Pos:   term.Coordinates{X: start, Y: y},
					Width: x - start, Height: 1,
					Layer: term.ImageLayerBelowBackground,
				})
				start = -1
			}
		}
	}
}

// cellDefaults records which of a cell's colours are the default, and
// whether the renderer moves the cell and which way, its content fills
// under it, or an image of the border covers it, whether a fill paints
// the inside of that image's line, whether the cell still shows what is
// under the window, untouched, whether it keeps it under a cell written
// with AttrKeepBackground, and whether the content drew a picture under
// it.
type cellDefaults uint16

const (
	cellDefaultBg cellDefaults = 1 << iota
	cellDefaultFg
	cellShifted
	// cellShiftedUp is set along with cellShifted for a cell moved up.
	cellShiftedUp
	cellFilled
	cellSprite
	// cellMasked without cellSprite is a cell of a window bar's text over
	// an image whose inside is painted, which keeps what is under the
	// window but takes the window's foreground.
	cellMasked
	cellUnder
	cellKept
	cellBackdrop
)

func shiftFlags(prev cellDefaults, attrs term.AttrMask) cellDefaults {
	prev &= cellShifted | cellShiftedUp
	switch {
	case attrs&term.AttrVerticalRenderOffset != 0:
		return cellShifted
	case attrs&term.AttrNegativeVerticalRenderOffset != 0 && prev != cellShifted:
		return cellShifted | cellShiftedUp
	}
	return prev
}

// backgroundWriter forwards everything to Writer, and records, for each
// cell of area, which of its colours were last left the default and its
// background, and the images over the cells of its outermost ring when a
// border takes it. The images are kept in a slice reused across windows
// because a map would put each of these large values on the heap. Its
// context tells the content when it may draw a picture under that border,
// as cell.FrameBackdropFromContext reports, and answers shader images
// the colour the window paints inside the border's lines, or, once the
// content drew a picture under the border, as imageuri.Answers.Backdrop
// tells, that the border's shaders show it inside their lines.
type backgroundWriter struct {
	term.Writer
	area   image.Rectangle
	cells  []cellDefaults
	bg     []term.Color
	framed bool
	// sprites holds the last image of the border drawn over each cell,
	// at spriteIdx[cell]-1.
	sprites   []spriteAt
	spriteIdx []int32
	masks     *FrameMasks

	backdrop bool
	// backdrops reports that the content drew a picture under a cell of
	// the border.
	backdrops bool
	// notBorder reports that the images being drawn are not the border's,
	// though they go over its cells, as the parts of a window bar's images
	// past its row and those over its text in the bar's colours are: they
	// take neither the place of the border's images nor the window's
	// colour out of their cells.
	notBorder bool
	// ctx is the context of the window being drawn with style, derived
	// when it is first asked for, so that a window whose content and
	// images ask for none costs none.
	ctx      context.Context
	style    contextStyle
	contexts windowContexts
}

// contextStyle is what the context of a backgroundWriter tells of a
// window: that it has a backdrop, and that it paints inside inside the
// lines of its border when insides, or a picture of its content when
// drawn.
type contextStyle struct {
	backdrop, drawn, insides bool
	inside                   term.Color
}

// windowContexts derives the contexts of a backgroundWriter: one for
// each parent and style, so that the windows drawn alike in a frame
// share it, and carrying the same answers frame after frame, which a
// shader image tells it has looked at already. A frame draws in contexts
// of its own, so each costs the frame an allocation, or two with a
// backdrop.
type windowContexts struct {
	styles []styleAnswers
	ctxs   []derivedContext
	// next is the context to replace once ctxs holds maxWindowContexts.
	next int
}

// maxWindowContexts bounds the contexts and the styles a windowContexts
// keeps, which are those of the frames drawn last.
const maxWindowContexts = 16

type styleAnswers struct {
	style   contextStyle
	answers imageuri.Answerer
}

type derivedContext struct {
	parent context.Context
	style  contextStyle
	ctx    context.Context
}

// context returns parent with a backdrop, or without, and answering
// shader images the colour inside a border's lines: s.inside when
// s.insides, and transparent otherwise, and that a picture shows under
// the border when s.drawn.
func (c *windowContexts) context(parent context.Context, s contextStyle) context.Context {
	for i := range c.ctxs {
		if d := &c.ctxs[i]; d.parent == parent && d.style == s {
			return d.ctx
		}
	}
	ctx := parent
	if s.backdrop {
		ctx = cell.ContextWithFrameBackdrop(ctx)
	}
	d := derivedContext{parent: parent, style: s, ctx: c.answers(s).Context(ctx)}
	if len(c.ctxs) < maxWindowContexts {
		c.ctxs = append(c.ctxs, d)
		return d.ctx
	}
	c.ctxs[c.next] = d
	c.next = (c.next + 1) % len(c.ctxs)
	return d.ctx
}

func (c *windowContexts) answers(s contextStyle) *imageuri.Answerer {
	for i := range c.styles {
		if c.styles[i].style == s {
			return &c.styles[i].answers
		}
	}
	if len(c.styles) >= maxWindowContexts {
		clear(c.styles)
		c.styles = c.styles[:0]
	}
	var color any = [4]float32{}
	if s.insides {
		color = s.inside
	}
	c.styles = append(c.styles, styleAnswers{style: s, answers: imageuri.Answerer{Answers: imageuri.Answers{
		Uniforms: gshader.Uniforms{gshader.UniformInsideColor: color},
		Backdrop: s.drawn,
	}}})
	return &c.styles[len(c.styles)-1].answers
}

type spriteAt struct {
	i   int
	img term.Image
}

func (w *backgroundWriter) begin(dst term.Writer, t backgroundTarget, masks *FrameMasks) {
	w.Writer, w.area, w.framed, w.masks, w.backdrop = dst, t.area, t.framed, masks, t.backdrop
	w.backdrops = false
	w.ctx, w.style = nil, contextStyle{backdrop: t.backdrop, insides: t.insides()}
	if w.style.insides {
		w.style.inside = t.bg.Attr.Bg
	}
	n := t.area.Dx() * t.area.Dy()
	w.cells = slices.Grow(w.cells[:0], n)[:n]
	w.bg = slices.Grow(w.bg[:0], n)[:n]
	clear(w.cells)
	clear(w.bg)
	w.spriteIdx = slices.Grow(w.spriteIdx[:0], n)[:n]
	clear(w.spriteIdx)
	clear(w.sprites)
	w.sprites = w.sprites[:0]
	ring := cellDefaultBg | cellDefaultFg
	if t.under {
		ring |= cellUnder
	}
	// A window drawn here only for its backdrop draws its cells as it
	// would anywhere else.
	interior := t.interior
	if t.bg.Empty() && !t.under {
		interior = image.Rectangle{}
	}
	for y := t.area.Min.Y; y < t.area.Max.Y; y++ {
		for x := t.area.Min.X; x < t.area.Max.X; x++ {
			if image.Pt(x, y).In(interior) {
				w.SetCell(term.Coordinates{X: x, Y: y}, term.Cell{})
				continue
			}
			i, _ := w.index(term.Coordinates{X: x, Y: y})
			w.cells[i] = ring
		}
	}
}

// beginBorder makes the context answer the shader images of the border,
// drawn after the content, that the content drew a picture under it,
// when it did.
func (w *backgroundWriter) beginBorder() {
	if w.backdrops {
		w.ctx, w.style = nil, contextStyle{backdrop: w.backdrop, drawn: true}
	}
}

func (w *backgroundWriter) index(pos term.Coordinates) (int, bool) {
	if !image.Pt(pos.X, pos.Y).In(w.area) {
		return 0, false
	}
	return (pos.Y-w.area.Min.Y)*w.area.Dx() + pos.X - w.area.Min.X, true
}

func (w *backgroundWriter) spill(i int, sides Sides) (int, bool) {
	switch sides {
	case SideBottom:
		n := i - w.area.Dx()
		return n, w.cells[n]&(cellShifted|cellShiftedUp) == cellShifted
	case SideTop:
		n := i + w.area.Dx()
		return n, w.cells[n]&(cellShifted|cellShiftedUp) == cellShifted|cellShiftedUp
	}
	return 0, false
}

func (w *backgroundWriter) SetCell(pos term.Coordinates, c term.Cell) {
	if i, ok := w.index(pos); ok {
		d := w.cells[i] & cellDefaultBg
		if c.Attrs&term.AttrKeepBackground != 0 {
			if w.cells[i]&(cellUnder|cellKept) != 0 {
				d |= cellKept
			}
		} else {
			d = 0
			if c.Bg == term.ColorDefault {
				d = cellDefaultBg
			}
			w.bg[i] = c.Bg
		}
		if c.Fg == term.ColorDefault {
			d |= cellDefaultFg
		}
		if c.Attrs&term.AttrReverse != 0 {
			d = 0
			w.bg[i] = c.Fg
		}
		w.cells[i] = d | shiftFlags(0, c.Attrs) | w.cells[i]&cellBackdrop
	}
	w.Writer.SetCell(pos, c)
}

func (w *backgroundWriter) Context() context.Context {
	if w.ctx == nil {
		w.ctx = w.contexts.context(w.Writer.Context(), w.style)
	}
	return w.ctx
}

func (w *backgroundWriter) UnionAttributes(pos term.Coordinates, attr term.Attributes) {
	if i, ok := w.index(pos); ok {
		if attr.Bg != term.ColorDefault {
			w.cells[i] &^= cellDefaultBg
			w.bg[i] = attr.Bg
		}
		if attr.Fg != term.ColorDefault {
			w.cells[i] &^= cellDefaultFg
		}
		if attr.Attrs&term.AttrReverse != 0 {
			// The background is now the foreground, which is not recorded.
			w.cells[i] &= cellShifted | cellShiftedUp | cellUnder
			w.bg[i] = term.ColorDefault
		}
		w.cells[i] = w.cells[i]&^(cellShifted|cellShiftedUp) | shiftFlags(w.cells[i], attr.Attrs)
	}
	w.Writer.UnionAttributes(pos, attr)
}

func (w *backgroundWriter) DrawImage(img term.Image) bool {
	var ring Sides
	if w.framed && !w.notBorder && img.Width == 1 && img.Height == 1 {
		ring = RingSides(image.Pt(img.Pos.X, img.Pos.Y), w.area)
	}
	if ring != 0 && !img.Fill && img.Layer == term.ImageLayerAboveText {
		if i, _ := w.index(img.Pos); w.cells[i]&cellUnder != 0 && w.parts(img, ring) {
			w.SetCell(img.Pos, term.NewCell(' ', 1, term.Attributes{Attrs: term.AttrKeepBackground}))
		}
	}
	ok := w.Writer.DrawImage(img)
	if !ok {
		return ok
	}
	if w.backdrop && !img.Fill && img.Src != nil && img.Layer == term.ImageLayerBelowBackground {
		covered := img.Visible().Intersect(w.area)
		for y := covered.Min.Y; y < covered.Max.Y; y++ {
			for x := covered.Min.X; x < covered.Max.X; x++ {
				if RingSides(image.Pt(x, y), w.area) != 0 {
					i, _ := w.index(term.Coordinates{X: x, Y: y})
					w.cells[i] |= cellBackdrop
					w.backdrops = true
				}
			}
		}
	}
	if ring != 0 {
		i, _ := w.index(img.Pos)
		switch {
		case !img.Fill && img.Layer == term.ImageLayerAboveText:
			w.cells[i] |= cellSprite
			if j := w.spriteIdx[i]; j != 0 {
				w.sprites[j-1].img = img
			} else {
				w.sprites = append(w.sprites, spriteAt{i: i, img: img})
				w.spriteIdx[i] = int32(len(w.sprites))
			}
		case img.Fill && img.Src != nil && img.Layer == term.ImageLayerBelowText &&
			w.cells[i]&cellSprite != 0:
			w.cells[i] |= cellMasked
		}
	}
	if !img.Fill || img.Layer != term.ImageLayerBelowBackground {
		return ok
	}
	covered := img.Visible().Intersect(w.area)
	for y := covered.Min.Y; y < covered.Max.Y; y++ {
		for x := covered.Min.X; x < covered.Max.X; x++ {
			i, _ := w.index(term.Coordinates{X: x, Y: y})
			w.cells[i] |= cellFilled
		}
	}
	return ok
}

// parts reports whether the line that img, drawn over a cell of the ring
// whose outside sides are ring, draws parts the cell's inside from its
// outside. A shader paints its inside itself, so its picture is taken to
// part them without being read.
func (w *backgroundWriter) parts(img term.Image, ring Sides) bool {
	if gshader.IsRendering(img.Src) {
		return true
	}
	_, ok := w.masks.Inside(img, ring, term.ColorDefault)
	return ok
}

// barTextWriter draws through a backgroundWriter the images under a
// window bar's text. Each image of a single cell of the border whose cell
// keeps what is under the window, and whose line parts the cell's inside
// from its outside, gets its inside painted with inside first, as the
// border's own images do, unless it is a shader, which paints it itself,
// so that the window's colour stays out of the cell. Only the cells in
// bare get it, as no picture of the window's background covers them.
type barTextWriter struct {
	*backgroundWriter
	inside term.Color
	bare   []image.Rectangle
}

// DrawImage satisfies term.Writer.
func (w barTextWriter) DrawImage(img term.Image) bool {
	i, ok := w.index(img.Pos)
	p := image.Pt(img.Pos.X, img.Pos.Y)
	ring := RingSides(p, w.area)
	if !ok || ring == 0 || img.Width != 1 || img.Height != 1 || w.cells[i]&cellKept == 0 {
		return w.backgroundWriter.DrawImage(img)
	}
	masked := gshader.IsRendering(img.Src)
	if !masked && slices.ContainsFunc(w.bare, p.In) {
		if fill, ok := w.masks.Inside(img, ring, w.inside); ok {
			masked = w.Writer.DrawImage(fill)
		}
	}
	if !w.backgroundWriter.DrawImage(img) {
		return false
	}
	if masked {
		w.cells[i] |= cellMasked
	}
	return true
}

func (wm *WindowManager) drawWindow(win Window, w term.Writer) {
	wm.window = wm.nonMinimized(w)

	f, ok := win.node.(*floatingNode)
	if !ok {
		wm.tree.DrawTile(win.node.(*TileNode), &wm.window)
		if bw, ok := w.(*backgroundWriter); ok {
			bw.beginBorder()
		}
		wm.drawFrameGraphics(win, &wm.window)
		return
	}

	if f.minimized == 0 {
		f.Draw(&wm.window)
		wm.drawFloatingBorder(f, &wm.window)
		wm.drawWindowBar(f, &wm.window)
		return
	}

	winPos, ok := wm.minimizedPos[f.ID()]
	if !ok {
		panic("corrupt WindowManager: no pre-calculated minimized position for floating node")
	}

	if wm.minimizedOffset.Y < 0 || wm.minimizedOffset.X < 0 ||
		wm.minimizedWidth <= 0 || wm.minimizedHeight <= 0 {
		return
	}

	pos := winPos.from()
	length := winPos.length()
	switch f.minimized {
	case component.AlignmentTop:
		wm.drawMinimizedTop(w, f, pos, length)
	case component.AlignmentBottom:
		wm.drawMinimizedBottom(w, f, pos, length)
	case component.AlignmentLeft:
		wm.drawMinimizedLeft(w, f, pos, length)
	case component.AlignmentRight:
		wm.drawMinimizedRight(w, f, pos, length)
	}
}

func (wm *WindowManager) nonMinimized(w term.Writer) component.VirtualWriter {
	return component.VirtualWriter{
		Writer: w,
		Offset: wm.minimizedOffset,
		Height: wm.minimizedHeight,
		Width:  wm.minimizedWidth,
	}
}

func (wm *WindowManager) drawFrameGraphics(win Window, w term.Writer) {
	if wm.graphics == nil || !wm.config.Frame {
		return
	}
	width, height := win.node.Width(), win.node.Height()
	wm.frame = component.VirtualWriter{
		Writer: w, Offset: win.node.Position(), Width: width, Height: height,
	}
	frame := win.node.Content().(*component.Frame)
	wm.graphics.Draw(&wm.frame, frame, width, height)
	wm.graphics.DrawScrollBar(&wm.frame, frame, width, height, wm.config.ScrollBarOutset)
}

func (wm *WindowManager) drawFloatingBorder(f *floatingNode, w term.Writer) {
	frame, ok := f.bordered()
	if !ok {
		return
	}
	f.borderWriter = component.VirtualWriter{
		Writer: w, Offset: f.realOffset, Width: f.realWidth, Height: f.realHeight,
	}
	vw := &f.borderWriter
	wm.graphics.drawBorder(vw, frame, f.realWidth, f.realHeight, wm.hasWindowBar(f))
	if wm.graphics != nil {
		wm.graphics.DrawScrollBar(vw, frame, f.realWidth, f.realHeight, wm.config.ScrollBarOutset)
	}
}

// FrameGraphics returns the images that the frames' graphics are drawn
// with, to draw the same images elsewhere. It is nil when the config
// has no FrameGraphicsImages or Interrupter, which draws no images.
func (wm *WindowManager) FrameGraphics() *FrameGraphics {
	return wm.graphics
}

// Close releases the images of the frames' graphics. It does not close
// the windows.
func (wm *WindowManager) Close() error {
	if wm.graphics == nil {
		return nil
	}
	return wm.graphics.Close()
}

// NewWindowManager allocates storage for a new WindowManager and initializes it.
func NewWindowManager(
	content tui.Component, config WindowManagerConfig,
) (*WindowManager, Window) {
	ret := new(WindowManager)
	win := ret.Init(content, config)
	return ret, win
}

// Init initializes this WindowManager with content and config.
func (wm *WindowManager) Init(
	content tui.Component, config WindowManagerConfig,
) (n Window) {
	wm.float = make([]*floatingNode, 0)
	wm.minimizedDirty = true
	wm.config = config
	wm.minimizedPos = make(map[uint64]windowPos)
	if config.FrameGraphicsImages != nil && config.Interrupter != nil {
		wm.graphics = NewFrameGraphics(config.FrameGraphicsImages, config.Interrupter)
	}

	if wm.config.Frame {
		content = wm.withFrame(content)
	}
	node := wm.tree.Init(content)
	return wm.nodeToWindow(node)
}

// Iterate applies op to the content of all widnows of this WindowManager.
func (wm *WindowManager) Iterate(op func(Window)) {
	wm.tree.Iterate(func(node *TileNode) {
		op(wm.nodeToWindow(node))
	})
	// op may close the visited window, which calls closeFloatingWindow
	// and removes the entry from wm.float via slices.Delete. Re-read the
	// slice each step and advance only when the current slot is still the
	// same node, otherwise the deletion shifted a new node into this
	// index and we must visit it next.
	for i := 0; i < len(wm.float); {
		fw := wm.float[i]
		op(wm.nodeToWindow(fw))
		if i < len(wm.float) && wm.float[i] == fw {
			i++
		}
	}
}

// Resize satisfies tui.Component.
func (wm *WindowManager) Resize(width, height int) {
	wm.width, wm.height = width, height
	wm.calculateMinimizedOffsets()
	wm.tree.Resize(wm.minimizedWidth, wm.minimizedHeight)
	for _, fw := range wm.float {
		if fw.minimized == 0 || fw.minimizedPadding == 0 {
			fw.SetMaxSize(wm.minimizedWidth, wm.minimizedHeight)
		}
	}
	wm.minimizedDirty = false
}

// SizeTiles returns the number of tiled windows of this WindowManager.
func (wm *WindowManager) SizeTiles() int {
	return wm.tree.Size()
}

// SizeFloating returns the number of floating windows of this
// WindowManager.
func (wm *WindowManager) SizeFloating() int {
	return len(wm.float)
}

// SplitHorizontal creates a new Window by splitting the height of win in two and
// initializes it with content. It returns true if it succeeds or false if
// this window is a floating window created via FloatingWindow and so it's not a tile.
func (wm *WindowManager) SplitHorizontal(win Window, content tui.Component) (Window, bool) {
	t, ok := win.node.(*TileNode)
	if !ok {
		return Window{}, false
	}
	if wm.config.Frame {
		content = wm.withFrame(content)
	}
	node := wm.tree.SplitHorizontal(t, content)
	return wm.nodeToWindow(node), true
}

// SplitVertical creates a new Window by splitting the width of win in two and
// initializes it with content.
func (wm *WindowManager) SplitVertical(win Window, content tui.Component) (Window, bool) {
	t, ok := win.node.(*TileNode)
	if !ok {
		return Window{}, false
	}
	if wm.config.Frame {
		content = wm.withFrame(content)
	}
	node := wm.tree.SplitVertical(t, content)
	return wm.nodeToWindow(node), true
}

// SplitRoot inserts a new top-level tiled window at the given side of the root layout.
// Left/right create full-height columns; top/bottom create full-width rows.
func (wm *WindowManager) SplitRoot(alignment component.Alignment, content tui.Component) (Window, bool) {
	if wm.config.Frame {
		content = wm.withFrame(content)
	}
	var (
		direction splitDir
		idx       int
	)
	switch alignment {
	case component.AlignmentLeft:
		direction = vertical
		idx = 0
	case component.AlignmentRight:
		direction = vertical
		idx = len(wm.tree.root.children)
	case component.AlignmentTop:
		direction = horizontal
		idx = 0
	case component.AlignmentBottom:
		direction = horizontal
		idx = len(wm.tree.root.children)
	default:
		return Window{}, false
	}
	node := wm.tree.SplitRoot(direction, idx, content)
	return wm.nodeToWindow(node), true
}

// SetHeight fixes the height of the given window and returns true if possible,
// or returns false if not.
//
// Calling this method with height=0 resets the height: a floating window takes its
// content's height, and a tile shares the height evenly with its siblings.
func (wm *WindowManager) SetHeight(win Window, height int) bool {
	fn, ok := win.node.(*floatingNode)
	if ok {
		return fn.setHeight(height)
	}
	t := win.node.(*TileNode)
	// 0 resets, but less than 3 would make the window almost disappear
	if wm.config.Frame && height < 3 && height > 0 {
		return false
	}
	return t.SetFixedHeight(height)
}

// SetWidth fixes the width of the given window and returns true if possible,
// or returns false if not.
//
// Calling this method with width=0 resets the width: a floating window takes its
// content's width, and a tile its default width, set with SetDefaultWidth, or an even
// share with its siblings when it has none or the default does not fit.
func (wm *WindowManager) SetWidth(win Window, width int) bool {
	fn, ok := win.node.(*floatingNode)
	if ok {
		return fn.setWidth(width)
	}
	t := win.node.(*TileNode)
	// 0 resets, but less than 3 would make the window almost disappear
	if wm.config.Frame && width < 3 && width > 0 {
		return false
	}
	return t.SetFixedWidth(width)
}

// SetDefaultWidth sets the width the tile win is reset to, by SetWidth with 0 or by
// ResetTileEdge, and fixes it to that width as SetWidth does. The default is kept even
// when the width cannot be fixed now, and a width of 0 clears it. It returns false if
// win is floating, whose default is its content's width, or if the width cannot be
// fixed.
func (wm *WindowManager) SetDefaultWidth(win Window, width int) bool {
	t, ok := win.node.(*TileNode)
	if !ok || wm.config.Frame && width < 3 && width > 0 {
		return false
	}
	return t.SetDefaultWidth(width)
}

// MoveTileEdge moves the divider along the right edge of the tile win, or along its
// bottom edge for component.AlignmentBottom, onto the column or row to, in the coordinate
// space of Window.Position. It returns false if win is floating, edge is neither
// AlignmentRight nor AlignmentBottom, the edge is the manager's, or the move would leave
// a tile too small.
func (wm *WindowManager) MoveTileEdge(win Window, edge component.Alignment, to int) bool {
	t, ok := win.node.(*TileNode)
	if !ok {
		return false
	}
	dir, ok := edgeSplit(edge)
	if !ok {
		return false
	}
	split, idx, ok := t.divider(dir)
	if !ok {
		return false
	}
	// win's edge is the one owner ends at, so owner changes size by as
	// much as the edge moves.
	owner := split.children[idx].C
	pos := win.Position()
	size := owner.width + to - (pos.X + t.width - 1)
	if dir == horizontal {
		size = owner.height + to - (pos.Y + t.height - 1)
	}
	if size <= 0 || wm.config.Frame && size < 3 {
		return false
	}
	if dir == horizontal {
		return owner.SetFixedHeight(size)
	}
	return owner.SetFixedWidth(size)
}

// ResetTileEdge resets, as SetWidth or SetHeight with 0 do, the sizes of the two tiles
// that meet at the divider along the right edge of the tile win, or along its bottom
// edge for component.AlignmentBottom. As in MoveTileEdge, the divider may separate
// ancestors of win. It returns false if win is floating, edge is neither AlignmentRight
// nor AlignmentBottom, or the edge is the manager's.
func (wm *WindowManager) ResetTileEdge(win Window, edge component.Alignment) bool {
	t, ok := win.node.(*TileNode)
	if !ok {
		return false
	}
	dir, ok := edgeSplit(edge)
	if !ok {
		return false
	}
	split, idx, ok := t.divider(dir)
	if !ok {
		return false
	}
	split.resetDivider(idx)
	return true
}

func edgeSplit(edge component.Alignment) (splitDir, bool) {
	switch edge {
	case component.AlignmentRight:
		return vertical, true
	case component.AlignmentBottom:
		return horizontal, true
	}
	return noSplit, false
}

// WindowAt returns the window at pos.
func (wm *WindowManager) WindowAt(pos term.Coordinates) (Window, bool) {
	if pos.X < 0 || pos.Y < 0 || pos.X >= wm.width || pos.Y >= wm.height {
		return Window{}, false
	}

	if wm.minimizedDirty {
		wm.Resize(wm.width, wm.height)
	}

	// first return any floating window that might be rendered over everything else
	floating := -1
	inFloatingArea := wm.inFloatingArea(pos)
	for i, fw := range wm.float {
		if fw.minimized != 0 || !inFloatingArea {
			continue
		}
		fwpos := wm.nodeToWindow(fw).Position()
		fwidth, fheight := fw.Width(), fw.Height()
		if pos.X >= fwpos.X && pos.Y >= fwpos.Y &&
			pos.X < fwpos.X+fwidth && pos.Y < fwpos.Y+fheight {
			floating = i
		}
	}
	if floating >= 0 {
		return wm.nodeToWindow(wm.float[floating]), true
	}

	for _, winPos := range wm.minimizedPos {
		from, to := winPos.position()
		if pos.X >= from.X && pos.X < to.X && pos.Y >= from.Y && pos.Y < to.Y {
			return winPos.win, true
		}
	}

	pos.Y -= wm.minimizedOffset.Y
	pos.X -= wm.minimizedOffset.X
	return wm.nodeToWindow(wm.tree.TileAt(pos)), true
}

// InFloatingArea reports whether pos, in the coordinate space of
// Window.Position, lies where floating windows are drawn: inside the
// manager and off the bars of minimized windows. Floating windows
// moved past an edge are clipped to this area.
func (wm *WindowManager) InFloatingArea(pos term.Coordinates) bool {
	if wm.minimizedDirty {
		wm.Resize(wm.width, wm.height)
	}
	return wm.inFloatingArea(pos)
}

func (wm *WindowManager) inFloatingArea(pos term.Coordinates) bool {
	pos.X -= wm.minimizedOffset.X
	pos.Y -= wm.minimizedOffset.Y
	return pos.X >= 0 && pos.Y >= 0 &&
		pos.X < wm.minimizedWidth && pos.Y < wm.minimizedHeight
}

// TileAt returns the tiled window at pos, ignoring floating and minimized
// windows rendered over the tiled layout.
func (wm *WindowManager) TileAt(pos term.Coordinates) (Window, bool) {
	if pos.X < 0 || pos.Y < 0 || pos.X >= wm.width || pos.Y >= wm.height {
		return Window{}, false
	}

	if wm.minimizedDirty {
		wm.Resize(wm.width, wm.height)
	}

	pos.Y -= wm.minimizedOffset.Y
	pos.X -= wm.minimizedOffset.X
	if pos.X < 0 || pos.Y < 0 ||
		pos.X >= wm.tree.root.width || pos.Y >= wm.tree.root.height {
		return Window{}, false
	}
	return wm.nodeToWindow(wm.tree.TileAt(pos)), true
}

// SetFrameCharSet sets the defaultframe border cells used
// to draw borders around tiles.  Note that this has no effect if WindowManager was
// initialized with border == false.
func (wm *WindowManager) SetFrameCharSet(b component.FrameCharSet) {
	if !wm.config.Frame {
		return
	}

	wm.config.FrameCharSet = b
	wm.Iterate(func(w Window) {
		w.SetFrameCharSet(wm.normalFrameCharSet(w))
	})
}

func (wm *WindowManager) normalFrameCharSet(w Window) component.FrameCharSet {
	if w.IsFloating() && wm.config.FloatingFrameCharSet != nil {
		return *wm.config.FloatingFrameCharSet
	}
	return wm.config.FrameCharSet
}

// SetBackground draws every window without a background of its own, as
// Window.SetBackground gives one, with bg from the next Draw on, as
// Restyle does with a config of it.
func (wm *WindowManager) SetBackground(bg WindowBackground) {
	wm.config.Background = bg
}

// SetFrameAttr sets the default and focus window border attributes. Note that
// this has no effect if WindowManager was initialized with border == false.
func (wm *WindowManager) SetFrameAttr(attr term.Attributes) {
	if !wm.config.Frame {
		return
	}

	wm.config.FrameAttr = attr
	wm.Iterate(func(w Window) {
		w.node.Content().(*component.Frame).Attributes = attr
	})
}

// FloatingConfig abstracts configuration for
// creating floating windows.
type FloatingConfig struct {
	// Sets the alignment of the window.
	component.Alignment
	// Offset is to be applied to the position of the window after
	// alignment has been determined. A position before the manager's
	// top-left corner is clamped to it, and the window is trimmed to
	// the space left after its position.
	Offset term.Coordinates
	// NoBar keeps the plain window frame instead of the window bar
	// when the WindowManager is configured with WindowBar.
	NoBar bool
	// Title is rendered centered on the window bar.
	Title string
}

// FloatingWindow creates a floating window.
func (wm *WindowManager) FloatingWindow(
	content component.Floating, cfg FloatingConfig,
) Window {
	if wm.config.Frame {
		content = wm.withFrame(content)
	}
	f := newFloatingNode(wm, content, cfg, wm.minimizedWidth, wm.minimizedHeight)
	if wm.config.Frame {
		f.Content().(*component.Frame).FrameCharSet = wm.normalFrameCharSet(wm.nodeToWindow(f))
	}
	wm.applyWindowBar(f)
	wm.float = append(wm.float, f)
	wm.minimizedDirty = true
	return wm.nodeToWindow(f)
}

// Restyled returns c with the style of s: its frame, scroll bar and
// window bar attributes and charsets, ScrollBarOutset, close icon,
// Background and whether floating windows draw the window bar, which
// takes their top frame row either way. What changes the layout or how
// images load, Frame, NoMaxSize, FrameGraphicsImages and Interrupter,
// stays c's.
func (c WindowManagerConfig) Restyled(s WindowManagerConfig) WindowManagerConfig {
	c.FrameAttr = s.FrameAttr
	c.FrameCharSet = s.FrameCharSet
	c.FloatingFrameCharSet = s.FloatingFrameCharSet
	c.ScrollBarAttr = s.ScrollBarAttr
	c.ScrollBarCharSet = s.ScrollBarCharSet
	c.ScrollBarOutset = s.ScrollBarOutset
	c.WindowBar = s.WindowBar
	c.WindowBarCharSet = s.WindowBarCharSet
	c.CloseIcon = s.CloseIcon
	c.CloseIconAttr = s.CloseIconAttr
	c.Background = s.Background
	return c
}

// Restyle draws wm, from the next Draw on, with the style of cfg, as
// WindowManagerConfig.Restyled takes it, and opens new windows with it.
// A window whose frame attribute was set with Window.SetFrameAttr keeps
// it unless cfg changes FrameAttr.
func (wm *WindowManager) Restyle(cfg WindowManagerConfig) {
	prev := wm.config
	wm.config = wm.config.Restyled(cfg)
	if !wm.config.Frame {
		return
	}
	wm.Iterate(func(w Window) {
		w.SetFrameCharSet(wm.normalFrameCharSet(w))
		f := w.node.Content().(*component.Frame)
		f.ScrollBarAttributes = wm.config.ScrollBarAttr
		f.ScrollBarCharSet = wm.config.ScrollBarCharSet
		if wm.config.FrameAttr != prev.FrameAttr {
			f.Attributes = wm.config.FrameAttr
		}
	})
}

// DefaultWindowManagerConfig returns a sane WindowManagerConfig.
func DefaultWindowManagerConfig() WindowManagerConfig {
	charset := component.FrameCharSetDefault()
	return WindowManagerConfig{
		Frame:         true,
		FrameAttr:     term.Attributes{},
		FrameCharSet:  charset,
		NoMaxSize:     true,
		ScrollBarAttr: term.Attributes{Attrs: term.AttrBold},
		WindowBar:     true,
		WindowBarCharSet: WindowBarCharSet{
			Left:       '█',
			Horizontal: '█',
			Right:      '█',
		},
		CloseIcon:     '●',
		CloseIconAttr: term.Attributes{Fg: term.ColorRed},
	}
}

// barCharSet overrides the top frame characters of cs with the
// configured window bar characters, which the bar keeps over any
// graphics.
func (wm *WindowManager) barCharSet(cs component.FrameCharSet, f *floatingNode) component.FrameCharSet {
	bar := wm.windowBarCharSet(f)
	cs.TopLeft = bar.Left
	cs.HorizontalTop = bar.Horizontal
	cs.TopRight = bar.Right
	cs.Graphics.TopLeft = ""
	cs.Graphics.HorizontalTop = ""
	cs.Graphics.TopRight = ""
	return cs
}

func (wm *WindowManager) windowBarCharSet(f *floatingNode) WindowBarCharSet {
	if f.barCharSet != nil {
		return *f.barCharSet
	}
	return wm.config.WindowBarCharSet
}

// applyWindowBar overrides the top frame chars of a floating node's
// frame with the window bar charset when the bar is enabled.
func (wm *WindowManager) applyWindowBar(f *floatingNode) {
	if !wm.hasWindowBar(f) {
		return
	}
	frame := f.Content().(*component.Frame)
	frame.FrameCharSet = wm.barCharSet(frame.FrameCharSet, f)
}

func (wm *WindowManager) hasWindowBar(f *floatingNode) bool {
	return wm.config.Frame && wm.config.WindowBar && !f.noBar
}

// drawWindowBar draws a floating window's bar over the top row of its
// frame, which drawFloatingBorder leaves to it: the close icon and the
// window title over the bar's images, and each other cell's image over
// whatever is drawn under the window, or its rune. It leaves the images
// under the text to drawBarText. Each image goes a cell at a time, its
// picture cut into the cells it covers as a frame's corners are, so that
// those on the bar's row part their cells as the border's images do.
func (wm *WindowManager) drawWindowBar(f *floatingNode, w term.Writer) {
	if !wm.hasWindowBar(f) || f.realWidth < 3 || f.realHeight < 3 {
		return
	}
	wm.bar = cellImageWriter{Writer: w, deferred: &wm.barText}
	b := windowBar{
		wm: wm, w: w, f: f, frame: f.Content().(*component.Frame),
		gr: wm.windowBarCharSet(f).Graphics, limitX: f.realWidth - 1,
		cw: &wm.bar,
	}
	if wm.graphics == nil {
		b.gr = WindowBarGraphics{}
	}
	b.left, b.right = b.gr.corners()
	b.text = wm.windowBarText(f, b.frame.Attributes, b.left, b.right)
	o := b.gr.Outset
	column := image.Rect(0, -max(0, o.HorizontalTop), 1, 1)
	for x := 1; x < b.limitX; x++ {
		if !b.inLeft(x) && !b.inRight(x) {
			b.drawImage(b.gr.Horizontal, b.frame.HorizontalTop, x, column, false)
			continue
		}
		// A corner's cell takes what the strip leaves under its image,
		// for the end to go over.
		at := b.at(x, 0)
		switch i := b.textAt(x); {
		case i >= 0 && b.gr.Overlay:
			w.SetCell(at, b.text[i].solid)
		case i >= 0:
			w.SetCell(at, b.text[i].onImage)
		case b.gr.Overlay:
			under := term.NewCell(b.frame.HorizontalTop, 1, b.frame.Attributes)
			under.Attrs |= term.AttrKeepBackground
			w.SetCell(at, under)
		}
	}
	// The ends go last so that no cell of the bar covers their outsets,
	// and over the text of their cells.
	top, bottom := max(0, o.Top), max(0, o.Bottom)
	sides, inward := max(0, o.Sides), max(0, o.Inward)
	leftDrawn := b.drawImage(b.gr.Left, b.frame.TopLeft, 0,
		image.Rect(-sides, -top, b.left+inward, 1+bottom), true)
	rightDrawn := b.drawImage(b.gr.Right, b.frame.TopRight, b.limitX,
		image.Rect(1-b.right-inward, -top, 1+sides, 1+bottom), true)
	for x := 1; x < b.limitX; x++ {
		left, right := b.inLeft(x), b.inRight(x)
		if (left || right) && !(left && leftDrawn) && !(right && rightDrawn) {
			b.drawImage(b.gr.Horizontal, b.frame.HorizontalTop, x, column, false)
		}
	}
}

// windowBar is the bar of floating window f that drawWindowBar draws
// through w with gr, whose left and right ends cover that many cells of
// it, and the cells of its close icon and title.
type windowBar struct {
	wm     *WindowManager
	w      term.Writer
	f      *floatingNode
	frame  *component.Frame
	gr     WindowBarGraphics
	text   []windowBarCell
	limitX int

	left, right int
	// cw draws the bar's images, and is the window manager's because it
	// escapes to them.
	cw *cellImageWriter
}

func (b *windowBar) inLeft(x int) bool { return x < b.left }

func (b *windowBar) inRight(x int) bool { return b.limitX-x < b.right }

// at returns where the cell x cells right of the bar's first and y rows
// below it is.
func (b *windowBar) at(x, y int) term.Coordinates {
	return term.Coordinates{X: b.f.realOffset.X + x, Y: b.f.realOffset.Y + y}
}

// textAt returns the index in text of the bar's cell x, or -1 for a cell
// with no text.
func (b *windowBar) textAt(x int) int {
	return slices.IndexFunc(b.text, func(c windowBarCell) bool { return c.x == x })
}

// drawImage draws the picture of uri stretched over area, in cells from
// the bar's cell x, and ch in that cell where it draws none, as drawCell
// does for each cell of the bar's row. The cells past the bar's row or
// the window take their part over whatever is there, without parting the
// cells of the border under them. It reports whether it drew any cell of
// the bar's row.
func (b *windowBar) drawImage(uri string, ch rune, x int, area image.Rectangle, end bool) (drawn bool) {
	if uri == "" {
		return b.drawCell(uri, ch, x, image.Point{}, image.Point{}, end)
	}
	size := area.Size()
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for dx := area.Min.X; dx < area.Max.X; dx++ {
			cell := image.Pt(dx-area.Min.X, y-area.Min.Y)
			if bx := x + dx; y != 0 || bx < 0 || bx > b.limitX {
				b.cw.cell, b.cw.size, b.cw.keep, b.cw.layer = cell, size, true, term.ImageLayerAboveText
				b.drawPart(uri, b.at(bx, y), true)
				continue
			}
			var c rune
			if dx == 0 {
				c = ch
			}
			drawn = b.drawCell(uri, c, x+dx, cell, size, end) || drawn
		}
	}
	return drawn
}

// drawCell draws over the bar's cell x the part at cell of the picture of
// uri cut into size cells, under the cell's text unless the picture is an
// end's, and ch where it draws none, unless ch is 0.
func (b *windowBar) drawCell(uri string, ch rune, x int, cell, size image.Point, end bool) bool {
	at := b.at(x, 0)
	c := term.NewCell(ch, 1, b.frame.Attributes)
	i := -1
	if !end {
		i = b.textAt(x)
	}
	if uri == "" {
		if i >= 0 {
			c = b.text[i].solid
		}
		b.w.SetCell(at, c)
		return false
	}
	b.cw.cell, b.cw.size = cell, size
	if i >= 0 {
		b.cw.under, b.cw.fallback = b.text[i].onImage, b.text[i].solid
		if b.gr.Overlay {
			b.cw.under = b.text[i].solid
		}
		b.cw.keep, b.cw.layer = false, term.ImageLayerBelowText
		drawn := b.drawPart(uri, at, false)
		if !drawn {
			b.w.SetCell(at, b.text[i].solid)
		}
		return drawn
	}
	if b.gr.Overlay && ch != 0 {
		under := c
		under.Attrs |= term.AttrKeepBackground
		b.w.SetCell(at, under)
	}
	b.cw.keep, b.cw.layer = true, term.ImageLayerAboveText
	// An overlay's text under an end keeps the bar's colours.
	drawn := b.drawPart(uri, at, end && b.gr.Overlay && b.textAt(x) >= 0)
	if !drawn && !b.gr.Overlay && ch != 0 {
		b.w.SetCell(at, c)
	}
	return drawn
}

// drawPart draws through cw the image of uri over the cell at at, and
// reports whether it drew it. notBorder tells the window's background
// that the image is not one of the border's, though it goes over a cell
// of it.
func (b *windowBar) drawPart(uri string, at term.Coordinates, notBorder bool) bool {
	b.wm.bgWriter.notBorder = notBorder
	drawn := b.wm.graphics.drawCell(b.cw, uri, at)
	b.wm.bgWriter.notBorder = false
	return drawn
}

// corners returns how many cells of the bar its left and right ends
// cover: CornerWidth for an end that names an image, and 1 otherwise.
func (g WindowBarGraphics) corners() (left, right int) {
	left, right = 1, 1
	if g.Left != "" {
		left = max(1, g.CornerWidth)
	}
	if g.Right != "" {
		right = max(1, g.CornerWidth)
	}
	return left, right
}

// drawBarText draws through w the images drawWindowBar left under the
// text of a bar, and the cells they replace where w draws no image.
func (wm *WindowManager) drawBarText(w term.Writer) {
	vw := wm.nonMinimized(w)
	for _, d := range wm.barText {
		if !vw.DrawImage(d.img) {
			vw.SetCell(d.at, d.fallback)
		}
	}
	// Drop the Src references along with the placements.
	clear(wm.barText)
	wm.barText = wm.barText[:0]
}

// windowBarCell is a cell of a window bar's close icon or title, x cells
// from the bar's left end.
type windowBarCell struct {
	x int
	// solid is the cell over the bar's runes, which takes the bar's
	// foreground as its background so it reads as part of the bar.
	solid term.Cell
	// onImage is the cell over an image that replaces the bar's runes,
	// on whatever is under the window, so that the image's transparent
	// pixels show it like those of the rest of the bar.
	onImage term.Cell
}

// windowBarText returns the cells of f's close icon and title, from left
// to right, the title out of the left and right cells of the bar that
// its ends cover. They are valid until it is called again.
func (wm *WindowManager) windowBarText(
	f *floatingNode, barAttr term.Attributes, left, right int,
) []windowBarCell {
	wm.barCells = wm.barCells[:0]
	if wm.config.CloseIcon != 0 {
		solid, onImage := wm.config.CloseIconAttr, wm.config.CloseIconAttr
		solid.Bg = barAttr.Fg
		onImage.Bg, onImage.Attrs = term.ColorDefault, onImage.Attrs|term.AttrKeepBackground
		wm.barCells = append(wm.barCells,
			newWindowBarCell(WindowBarCloseIconX, wm.config.CloseIcon, solid, onImage))
	}
	if f.title == "" {
		return wm.barCells
	}
	// interior bar cells span [1, realWidth-2]; keep one bar cell
	// after the close icon so the icon stays distinguishable.
	minX := max(WindowBarCloseIconX+2, left)
	maxX := f.realWidth - 1 - right
	avail := maxX - minX + 1
	if avail < 3 {
		return wm.barCells
	}
	// The title goes between two spaces, cut to the cells there are.
	n := min(utf8.RuneCountInString(f.title)+2, avail)
	solid := term.Attributes{Fg: barAttr.Bg, Bg: barAttr.Fg}
	onImage := term.Attributes{Fg: barAttr.Fg, Attrs: term.AttrKeepBackground}
	start := minX + (avail-n)/2
	wm.barCells = append(wm.barCells, newWindowBarCell(start, ' ', solid, onImage))
	i := 1
	for _, r := range f.title {
		if i == n {
			break
		}
		wm.barCells = append(wm.barCells, newWindowBarCell(start+i, r, solid, onImage))
		i++
	}
	if i < n {
		wm.barCells = append(wm.barCells, newWindowBarCell(start+i, ' ', solid, onImage))
	}
	return wm.barCells
}

func newWindowBarCell(x int, r rune, solid, onImage term.Attributes) windowBarCell {
	return windowBarCell{x: x, solid: term.NewCell(r, 1, solid), onImage: term.NewCell(r, 1, onImage)}
}

// MoveWindow moves a floating window so its top-left corner sits at
// pos, given in the same coordinate space as Window.Position. From then
// on the window keeps its size, trimmed only to the manager's, and may
// extend past the manager's edges, where it is clipped; pos is clamped
// so that its top row stays on screen with at least three cells of it
// showing. It returns false if win is not a floating window or is
// minimized.
func (wm *WindowManager) MoveWindow(win Window, pos term.Coordinates) bool {
	fn, ok := win.node.(*floatingNode)
	if !ok || fn.minimized != 0 {
		return false
	}
	if wm.minimizedDirty {
		wm.Resize(wm.width, wm.height)
	}
	pos.X -= wm.minimizedOffset.X
	pos.Y -= wm.minimizedOffset.Y
	fn.maximized = false
	fn.alignment = 0
	fn.moved = true
	fn.updateDesiredDimensions()
	// Store the clamped position, so that a window dragged against an
	// edge stays there when the manager grows instead of jumping to
	// wherever the drag overshot.
	fn.desiredOffset = fn.reachableOffset(pos)
	fn.resize()
	return true
}

// ToggleMaximize grows a floating window to cover the whole window
// manager area, or restores its previous geometry when it is already
// maximized. It returns false if win is not a floating window or is
// minimized. Any later move or resize of the window drops the
// maximized state and keeps the new geometry.
func (wm *WindowManager) ToggleMaximize(win Window) bool {
	fn, ok := win.node.(*floatingNode)
	if !ok || fn.minimized != 0 {
		return false
	}
	if wm.minimizedDirty {
		wm.Resize(wm.width, wm.height)
	}
	if fn.maximized {
		fn.maximized = false
		fn.alignment = fn.restoreAlignment
		fn.desiredOffset = fn.restoreOffset
	} else {
		fn.restoreAlignment = fn.alignment
		fn.restoreOffset = fn.desiredOffset
		fn.maximized = true
		fn.alignment = 0
		fn.desiredOffset = term.Coordinates{}
	}
	fn.updateDesiredDimensions()
	fn.resize()
	return true
}

func (wm *WindowManager) withFrame(handler tui.Component) *component.Frame {
	f := component.NewFrame(handler)
	f.FrameCharSet = wm.config.FrameCharSet
	f.Attributes = wm.config.FrameAttr
	f.ScrollBarAttributes = wm.config.ScrollBarAttr
	f.ScrollBarCharSet = wm.config.ScrollBarCharSet
	return f
}

func (wm *WindowManager) closeFloatingWindow(w *floatingNode) {
	for i, f := range wm.float {
		if f == w {
			wm.float = slices.Delete(wm.float, i, i+1)
			break
		}
	}
}

// ForegroundFloating moves win to the top of the floating window z-order so
// it is drawn last (above other floating windows). It is a no-op for tiled
// windows or windows not managed here.
func (wm *WindowManager) ForegroundFloating(win Window) {
	fn, ok := win.node.(*floatingNode)
	if !ok {
		return
	}
	for i, f := range wm.float {
		if f == fn {
			if i == len(wm.float)-1 {
				return
			}
			wm.float = append(slices.Delete(wm.float, i, i+1), fn)
			return
		}
	}
}

func (wm *WindowManager) nodeToWindow(node windowNode) Window {
	return Window{node: node, wm: wm}
}

func (wm *WindowManager) calculateMinimizedOffsets() {
	clear(wm.minimizedPos)

	var offsetLeft, offsetTop, offsetBottom, offsetRight int
	for _, win := range wm.FloatingWindows() {
		fn := win.node.(*floatingNode)
		switch fn.minimized {
		case component.AlignmentTop:
			wm.minimizedPos[win.ID()] = windowPos{pos: offsetTop, win: win}
			offsetTop++
			offsetTop += fn.minimizedPadding
		case component.AlignmentBottom:
			wm.minimizedPos[win.ID()] = windowPos{pos: offsetBottom, win: win}
			offsetBottom++
			offsetBottom += fn.minimizedPadding
		case component.AlignmentLeft:
			wm.minimizedPos[win.ID()] = windowPos{pos: offsetLeft, win: win}
			offsetLeft++
			offsetLeft += fn.minimizedPadding
		case component.AlignmentRight:
			wm.minimizedPos[win.ID()] = windowPos{pos: offsetRight, win: win}
			offsetRight++
			offsetRight += fn.minimizedPadding
		default:
		}
	}
	wm.minimizedOffset = term.Coordinates{Y: offsetTop, X: offsetLeft}
	wm.minimizedHeight = max(0, wm.height-offsetBottom-offsetTop)
	wm.minimizedWidth = max(0, wm.width-offsetRight-offsetLeft)

	// now that we know where everything is positioned,
	// resize floating nodes with padding, aka that will
	// be partially rendered in calls to Draw
	for _, fn := range wm.float {
		if fn.minimizedPadding == 0 || fn.minimized == 0 {
			continue
		}
		switch fn.minimized {
		case component.AlignmentTop, component.AlignmentBottom:
			width := wm.width
			if wm.config.Frame {
				width -= 2
			}
			width = max(0, width)
			fn.Content().Resize(width, fn.minimizedPadding)
		case component.AlignmentLeft, component.AlignmentRight:
			height := wm.minimizedHeight
			if wm.config.Frame {
				height -= 2
			}
			height = max(0, height)
			fn.Content().Resize(fn.minimizedPadding, height)
		}
	}
}

func (wm *WindowManager) drawMinimizedContent(
	w term.Writer, f *floatingNode, at term.Coordinates,
) {
	vw := component.VirtualWriter{
		Writer: w,
		Offset: at,
		Height: wm.height,
		Width:  wm.width,
	}
	f.Content().Draw(&vw)
}

func (wm *WindowManager) drawMinimizedTop(
	w term.Writer, f *floatingNode, pos term.Coordinates, length int,
) {
	frameAttr := wm.config.FrameAttr
	if attr, ok := f.content.C.(component.WithAttributes); ok {
		frameAttr = attr.SetAttr(term.Attributes{})
		attr.SetAttr(frameAttr)
	}
	w.SetCell(pos, term.NewCell(wm.config.TopLeft, 1, frameAttr))
	for x := 1; x < length-1; x++ {
		w.SetCell(term.Coordinates{X: x, Y: pos.Y}, term.NewCell(wm.config.HorizontalTop, 1, frameAttr))
	}
	w.SetCell(term.Coordinates{X: length - 1, Y: pos.Y}, term.NewCell(wm.config.TopRight, 1, frameAttr))
	if f.minimizedPadding == 0 {
		return
	}
	for y := pos.Y + 1; y < pos.Y+1+f.minimizedPadding; y++ {
		w.SetCell(term.Coordinates{X: length - 1, Y: y}, term.NewCell(wm.config.VerticalRight, 1, frameAttr))
		w.SetCell(term.Coordinates{X: pos.X, Y: y}, term.NewCell(wm.config.VerticalLeft, 1, frameAttr))
	}
	at := pos
	if wm.config.Frame {
		at.X++
		at.Y++
	}
	wm.drawMinimizedContent(w, f, at)
}

func (wm *WindowManager) drawMinimizedBottom(
	w term.Writer, f *floatingNode, pos term.Coordinates, length int,
) {
	frameAttr := wm.config.FrameAttr
	if attr, ok := f.content.C.(component.WithAttributes); ok {
		frameAttr = attr.SetAttr(term.Attributes{})
		attr.SetAttr(frameAttr)
	}
	bottomFramePos := pos.Y + f.minimizedPadding
	w.SetCell(term.Coordinates{X: pos.X, Y: bottomFramePos}, term.NewCell(wm.config.BottomLeft, 1, frameAttr))
	for x := 1; x < length-1; x++ {
		w.SetCell(term.Coordinates{X: x, Y: bottomFramePos}, term.NewCell(wm.config.HorizontalBottom, 1, frameAttr))
	}
	w.SetCell(term.Coordinates{X: length - 1, Y: bottomFramePos}, term.NewCell(wm.config.BottomRight, 1, frameAttr))
	if f.minimizedPadding == 0 {
		return
	}
	for y := pos.Y; y < pos.Y+f.minimizedPadding; y++ {
		w.SetCell(term.Coordinates{X: length - 1, Y: y}, term.NewCell(wm.config.VerticalRight, 1, frameAttr))
		w.SetCell(term.Coordinates{X: pos.X, Y: y}, term.NewCell(wm.config.VerticalLeft, 1, frameAttr))
	}
	at := pos
	if wm.config.Frame {
		at.X++
		// no Y++ because top frame of bottom minimized window
		// is omitted.
	}
	wm.drawMinimizedContent(w, f, at)
}

func (wm *WindowManager) drawMinimizedLeft(
	w term.Writer, f *floatingNode, pos term.Coordinates, length int,
) {
	frameAttr := wm.config.FrameAttr
	if attr, ok := f.content.C.(component.WithAttributes); ok {
		frameAttr = attr.SetAttr(term.Attributes{})
		attr.SetAttr(frameAttr)
	}
	yOffset := wm.minimizedOffset.Y
	w.SetCell(pos, term.NewCell(wm.config.TopLeft, 1, frameAttr))
	for y := 1 + yOffset; y < yOffset+length-1; y++ {
		w.SetCell(term.Coordinates{X: pos.X, Y: y}, term.NewCell(wm.config.VerticalLeft, 1, frameAttr))
	}
	w.SetCell(term.Coordinates{X: pos.X, Y: yOffset + length - 1}, term.NewCell(wm.config.BottomLeft, 1, frameAttr))
	if f.minimizedPadding == 0 {
		return
	}
	for x := pos.X + 1; x < pos.X+1+f.minimizedPadding; x++ {
		w.SetCell(term.Coordinates{X: x, Y: pos.Y}, term.NewCell(wm.config.HorizontalTop, 1, frameAttr))
		w.SetCell(term.Coordinates{X: x, Y: yOffset + length - 1}, term.NewCell(wm.config.HorizontalBottom, 1, frameAttr))
	}
	at := pos
	if wm.config.Frame {
		at.X++
		at.Y++
	}
	wm.drawMinimizedContent(w, f, at)
}

func (wm *WindowManager) drawMinimizedRight(
	w term.Writer, f *floatingNode, pos term.Coordinates, length int,
) {
	frameAttr := wm.config.FrameAttr
	if attr, ok := f.content.C.(component.WithAttributes); ok {
		frameAttr = attr.SetAttr(term.Attributes{})
		attr.SetAttr(frameAttr)
	}
	yOffset := wm.minimizedOffset.Y
	rightFramePos := pos.X + f.minimizedPadding
	w.SetCell(term.Coordinates{X: rightFramePos, Y: pos.Y}, term.NewCell(wm.config.TopRight, 1, frameAttr))
	for y := 1 + yOffset; y < yOffset+length-1; y++ {
		w.SetCell(term.Coordinates{X: rightFramePos, Y: y}, term.NewCell(wm.config.VerticalRight, 1, frameAttr))
	}
	w.SetCell(term.Coordinates{X: rightFramePos, Y: yOffset + length - 1},
		term.NewCell(wm.config.BottomRight, 1, frameAttr))
	if f.minimizedPadding == 0 {
		return
	}
	for x := pos.X; x < rightFramePos; x++ {
		w.SetCell(term.Coordinates{X: x, Y: pos.Y}, term.NewCell(wm.config.HorizontalTop, 1, frameAttr))
		w.SetCell(term.Coordinates{X: x, Y: yOffset + length - 1}, term.NewCell(wm.config.HorizontalBottom, 1, frameAttr))
	}
	at := pos
	if wm.config.Frame {
		at.Y++
		// no X++ because left frame on right-side minimized window
		// is omitted.
	}
	wm.drawMinimizedContent(w, f, at)
}

func (wm *WindowManager) topMostTile() Window {
	return wm.nodeToWindow(wm.tree.root.leftMostChild())
}

func (wm *WindowManager) bottomMostTile() Window {
	return wm.nodeToWindow(wm.tree.root.rightMostChild())
}

func (wm *WindowManager) rightMostTile() Window {
	return wm.nodeToWindow(wm.tree.root.rightMostChild())
}

func (wm *WindowManager) leftMostTile() Window {
	return wm.nodeToWindow(wm.tree.root.leftMostChild())
}

// post-draw helper to find where minimized windows are positioned
type windowPos struct {
	win Window
	pos int
}

func (w windowPos) position() (term.Coordinates, term.Coordinates) {
	from := w.from()
	length := w.length()
	var to term.Coordinates
	fn := w.win.node.(*floatingNode)
	switch fn.minimized {
	case component.AlignmentTop, component.AlignmentBottom:
		to = from
		to.Y++
		to.Y += fn.minimizedPadding
		to.X += length
	case component.AlignmentLeft, component.AlignmentRight:
		to = from
		to.X++
		to.X += fn.minimizedPadding
		to.Y += length
	default:
		panic("invalid minimize alignment")
	}
	return from, to
}

func (w windowPos) from() term.Coordinates {
	fn := w.win.node.(*floatingNode)
	switch fn.minimized {
	case component.AlignmentTop:
		return term.Coordinates{X: 0, Y: w.pos}
	case component.AlignmentBottom:
		return term.Coordinates{X: 0, Y: w.win.wm.height - w.pos - 1 - fn.minimizedPadding}
	case component.AlignmentLeft:
		return term.Coordinates{X: w.pos, Y: w.win.wm.minimizedOffset.Y}
	case component.AlignmentRight:
		return term.Coordinates{
			X: w.win.wm.width - w.pos - 1 - fn.minimizedPadding,
			Y: w.win.wm.minimizedOffset.Y,
		}
	default:
		panic("invalid minimize alignment")
	}
}

func (w windowPos) length() int {
	switch w.win.node.(*floatingNode).minimized {
	case component.AlignmentTop:
		return w.win.wm.width
	case component.AlignmentBottom:
		return w.win.wm.width
	case component.AlignmentLeft:
		return w.win.wm.minimizedHeight
	case component.AlignmentRight:
		return w.win.wm.minimizedHeight
	default:
		panic("invalid minimize alignment")
	}
}
