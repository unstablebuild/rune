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
	"fmt"
	"image"
	"slices"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/term/graphemecluster"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/cell"
)

var (
	defaultFocusAttr    = term.Attributes{Fg: term.ColorRed}
	defaultNonFocusAttr = term.Attributes{Fg: term.ColorDefault}
	defaultScrollAttr   = term.Attributes{Fg: term.ColorWhite}
	defaultFrameAttr    = term.Attributes{Fg: term.ColorRed}
	defaultSeparator    = "  "
)

// defaultFocusFrameChar is the highlight rune drawn on the top row over
// the focused tab's cell columns. U+2501 BOX DRAWINGS HEAVY HORIZONTAL.
const defaultFocusFrameChar = '━'

// minTabCellWidth is the smallest cell width a non-focused tab can shrink
// to. The focused tab is never shrunk below its full label width unless
// the inner width is smaller than that label.
const minTabCellWidth = 1

// tabBarRightPad is the minimum number of trailing blank cells reserved
// on the right of the last visible tab. The reservation is unconditional
// so the rightmost tab never sits flush against the viewport edge across
// the fast-path and resize-path width distributions.
const tabBarRightPad = 2

// verticalRenderOffsets are the attributes that move a cell's text and
// background half a cell, which the blanks of a label must share with
// its text for their backgrounds to line up.
const verticalRenderOffsets = term.AttrVerticalRenderOffset | term.AttrNegativeVerticalRenderOffset

// tabCellLayout describes how a single tab is rendered: which tab (idx)
// and how many cells of the bar it occupies.
type tabCellLayout struct {
	idx   int
	width int
}

// tabLayout is the rendered geometry of all visible tabs.
type tabLayout struct {
	cells    []tabCellLayout
	padAfter int
}

type tab struct {
	name     string
	defName  string
	icon     rune
	defIcon  rune
	iconAttr *term.Attributes
	focus    bool
	defAttr  term.Attributes
	attr     term.Attributes
	// action is an optional trailing glyph, padded on both sides, that
	// callers hit-test separately from the tab body via TabActionAt.
	action     rune
	actionAttr term.Attributes
	// progress, when not -1, paints the first progress% of the drawn
	// name cells with progressAttr layered over the name attributes.
	progress     int
	progressAttr term.Attributes
	// badge is drawn right after the name with badgeAttr and is kept in
	// preference to the name's tail when the tab is truncated.
	badge     string
	badgeAttr term.Attributes
}

// TabImages are the images Tabs draws its tabs over, in the states
// SetGraphics tells. Highlighted is for the tab SetHighlight highlights;
// without images that tab is drawn as any other tab in focus. Every
// image reaches past its tab by Outset.
type TabImages struct {
	component.ButtonImages
	Highlighted component.ButtonImage
}

// Tabs is a simple component that draws a list of component
// names which can in in Focus (highlighted) or not.
type Tabs struct {
	fileListBuf   *cell.Buffer
	fileListFrame tui.Component
	tabs          []*tab
	width, height int
	focusIdx      int
	highlightIdx  int
	layout        tabLayout

	border           bool
	focusAttr        term.Attributes
	nonFocusAttr     term.Attributes
	focusIconAttr    term.Attributes
	nonFocusIconAttr term.Attributes
	backgroundAttr   term.Attributes
	frameAttr        term.Attributes
	focusFrameAttr   term.Attributes
	focusFrameChar   rune
	bottomHighlight  bool
	frameBorders     component.FrameCharSet
	separator        string
	// padding is the room kept at both ends of the bar past the images'
	// side outset, as SetPadding tells.
	padding int
	dirty   bool

	graphics *FrameGraphics
	images   *TabImages
	// highlighted draws the Highlighted images of images, nil without.
	highlighted *component.ButtonImages
	highlight   LineGraphics

	hoverAttr term.Attributes
	// pointer is where the pointer is, relative to the bar, and hoverIdx
	// the tab under it as of the last layout, -1 for none.
	pointer  term.Coordinates
	hoverIdx int
	// pressed is the tab a press is held on, -1 for none, and armed
	// reports that the pointer is still over it.
	pressed int
	armed   bool
}

func newListFrame(
	scrollAttr, frameAttr term.Attributes, buf *cell.Buffer, border bool,
	frameBorders component.FrameCharSet,
) (content tui.Component) {
	scroll := new(Scroll)
	scroll.InitPerformance(buf)
	scroll.Attributes = scrollAttr
	background := term.NewCell(0, 0, term.Attributes{Bg: scroll.Attributes.Bg})
	spanCfg := component.SpanConfig{
		ContentAlignment: component.AlignmentCentered,
		PadVertical:      -1,
	}
	span := component.WithBackground(component.NewSpan(scroll, spanCfg), background)
	if !border {
		return span
	}

	f := component.NewFrame(span)
	f.FrameCharSet = frameBorders
	f.Attributes = frameAttr
	return f
}

// NewTabs allocates storage for a new instance of Tabs and initializes it.
func NewTabs() *Tabs {
	t := new(Tabs)
	t.Init()
	return t
}

// Init initializes this Tab and effectively resets all content.
func (t *Tabs) Init() {
	t.border = true
	t.focusAttr = defaultFocusAttr
	t.nonFocusAttr = defaultNonFocusAttr
	t.focusFrameChar = defaultFocusFrameChar
	t.highlightIdx = -1
	t.pointer = term.Coordinates{X: -1, Y: -1}
	t.hoverIdx = -1
	t.pressed = -1
	t.frameBorders = component.FrameCharSetDefault()
	t.fileListBuf = new(cell.Buffer)
	t.fileListBuf.InitPerformance(1, 10, ' ')
	t.fileListFrame = newListFrame(
		defaultScrollAttr, defaultFrameAttr, t.fileListBuf,
		t.border, t.frameBorders)
	t.separator = defaultSeparator
	t.dirty = true
}

// SetAttr sets the attributes of the text in focus, text not in focus, the icon
// of the tab in focus, the icon of tabs not in focus, the focus-frame highlight
// drawn on top of the focused tab, the tabs frame and the tabs background.
func (t *Tabs) SetAttr(
	focusTab, tab, focusIcon, icon, focusFrame, frame, background term.Attributes,
) {
	t.focusAttr = focusTab
	t.nonFocusAttr = tab
	t.focusIconAttr = focusIcon
	t.nonFocusIconAttr = icon
	t.backgroundAttr = background
	t.frameAttr = frame
	t.focusFrameAttr = focusFrame
	t.fileListFrame = newListFrame(t.backgroundAttr,
		t.frameAttr, t.fileListBuf, t.border, t.frameBorders)
	t.fileListFrame.Resize(t.width, t.height)
	t.dirty = true
}

// SetBorder defines whether this Tabs draws a border around or not.
// The default is true.
func (t *Tabs) SetBorder(border bool) {
	t.border = border
	t.fileListFrame = newListFrame(
		t.backgroundAttr, t.frameAttr, t.fileListBuf, t.border, t.frameBorders)
	t.fileListFrame.Resize(t.width, t.height)
	t.dirty = true
}

// SetNameSeparator defines the separator used to separate the different tab names.
// By default two spaces are used.
func (t *Tabs) SetNameSeparator(separator string) {
	t.separator = separator
	t.fileListFrame = newListFrame(
		t.backgroundAttr, t.frameAttr, t.fileListBuf, t.border, t.frameBorders)
	t.fileListFrame.Resize(t.width, t.height)
	t.dirty = true
}

// SetPadding keeps n more blank cells before the first tab and after the
// last than the images' side outset does, so that effects drawn past the
// sides of a tab have room at the ends of the bar too. A negative n is 0.
func (t *Tabs) SetPadding(n int) {
	t.padding = max(0, n)
	t.dirty = true
}

// SetFrameCharSet defines the characters used to draw a frame border.
// Note that this has no effect if border is set to false on this Tabs.
func (t *Tabs) SetFrameCharSet(fb component.FrameCharSet) {
	t.frameBorders = fb
	t.fileListFrame = newListFrame(
		t.backgroundAttr, t.frameAttr, t.fileListBuf, t.border, t.frameBorders)
	t.fileListFrame.Resize(t.width, t.height)
	t.dirty = true
}

// SetFocusFrameChar defines the rune drawn on the top row of the tab bar
// over the focused tab's cell columns. The default is `━` (U+2501).
func (t *Tabs) SetFocusFrameChar(r rune) {
	t.focusFrameChar = r
	t.dirty = true
}

// SetBottomHighlight controls where the focus-frame highlight is drawn.
// When true the highlight is rendered on the bottom row of the tab bar
// (above the bottom frame in bordered mode), and labels stay anchored
// to y=0 in borderless mode. When false (the default) the highlight is
// drawn on the top row and labels are pushed down by one row in
// borderless mode.
func (t *Tabs) SetBottomHighlight(on bool) {
	t.bottomHighlight = on
	t.dirty = true
}

// SetGraphics sets the images that writers that can draw images show:
// images under each tab, across the rows inside the bar's border, and
// highlight over the cells of the focus-frame highlight, which it draws
// even without a focus-frame rune. Both go under the text of the labels.
// The highlighted tab is drawn over the Highlighted images or, without
// them, as any other tab in focus. A tab in focus is drawn over
// ButtonSelected's images or, without them, ButtonIdle's. One not in
// focus is drawn over ButtonPressed's while pressed with the pointer
// still on it, ButtonHover's while the pointer is on it and no press is
// held, and ButtonIdle's otherwise, falling back as
// component.ButtonImages does. images must be taken from g, and a nil g
// draws no images. The bar keeps as many blank cells as the images'
// side outset before the first tab and at least as many after the last,
// for the outsets to show.
func (t *Tabs) SetGraphics(
	g *FrameGraphics, images *TabImages, highlight LineGraphics,
) {
	t.graphics, t.images, t.highlight, t.highlighted = g, images, highlight, nil
	if g == nil {
		t.images, t.highlight = nil, LineGraphics{}
	}
	if t.images != nil && !t.images.Highlighted.Empty() {
		t.highlighted = &component.ButtonImages{
			Idle: t.images.Highlighted, Outset: t.images.Outset,
		}
	}
	t.dirty = true
}

// SetHoverAttr sets the attributes layered over the label of a tab not
// in focus while it shows the pointer on it, as SetGraphics tells,
// under the tab's own attributes and its icon's.
func (t *Tabs) SetHoverAttr(attr term.Attributes) {
	t.hoverAttr = attr
	t.dirty = true
}

// SetPointer records that the pointer is at pos, relative to the bar. A
// pos outside the bar means the pointer is elsewhere.
func (t *Tabs) SetPointer(pos term.Coordinates) {
	t.pointer = pos
	if idx, _ := t.TabUnder(pos); idx != t.hoverIdx {
		t.dirty = true
	}
}

// SetPressed records that a press is held on the tab at idx, -1 for
// none, and whether the pointer is still on it.
func (t *Tabs) SetPressed(idx int, armed bool) {
	if idx == t.pressed && armed == t.armed {
		return
	}
	t.pressed, t.armed = idx, armed
	t.dirty = true
}

// TabUnder returns the tab that pos, relative to the bar, belongs to, as
// TabAt does. It reports false outside the bar and past the last tab.
func (t *Tabs) TabUnder(pos term.Coordinates) (int, bool) {
	if pos.X < 0 || pos.Y < 0 || pos.X >= t.width || pos.Y >= t.height {
		return -1, false
	}
	return t.TabAt(pos)
}

// Focused reports whether the tab at idx is in focus. It is false for
// an idx with no tab.
func (t *Tabs) Focused(idx int) bool {
	return idx >= 0 && idx < len(t.tabs) && t.tabs[idx].focus
}

// lit reports whether the tab at idx shows the pointer on it, and
// whether pressed, as SetGraphics tells.
func (t *Tabs) lit(idx int) (lit, pressed bool) {
	if t.tabs[idx].focus {
		return false, false
	}
	if t.pressed >= 0 {
		pressed = idx == t.pressed && t.armed
		return pressed, pressed
	}
	return idx == t.hoverIdx, false
}

// outset is the side outset of the tab images, which the bar keeps room
// for at both ends.
func (t *Tabs) outset() int {
	if t.images == nil {
		return 0
	}
	return max(0, t.images.Outset.Sides)
}

// margin is the room the bar keeps before its first tab and at least
// after its last.
func (t *Tabs) margin() int {
	return t.outset() + t.padding
}

// Resize : tui.Component
func (t *Tabs) Resize(width, height int) {
	t.width, t.height = width, height
	t.dirty = true
	t.fileListFrame.Resize(width, height)
}

// Draw : tui.Component
func (t *Tabs) Draw(w term.Writer) {
	if t.dirty {
		t.prepareFileList()
		t.dirty = false
	}

	// In borderless mode with at least 2 rows, push the labels down by
	// one row so y=0 is reserved for the focus highlight. Bordered mode
	// already places labels on y>=1 because the frame occupies y=0.
	// When the highlight is rendered at the bottom, labels stay
	// anchored to y=0 in both modes — the highlight overlays the
	// bottom frame row in bordered mode and the trailing blank row in
	// borderless mode.
	if !t.border && t.height >= 2 && !t.bottomHighlight {
		vw := &component.VirtualWriter{
			Writer: w,
			Offset: term.Coordinates{Y: 1},
			Width:  t.width,
			Height: t.height - 1,
		}
		t.fileListFrame.Draw(vw)
	} else {
		t.fileListFrame.Draw(w)
	}
	t.drawFocusHighlight(w)
	// Drawn after the highlight's runes, which would otherwise cover them.
	t.drawTabImages(w)
	t.drawHighlightGraphics(w)
}

// drawFocusHighlight overlays the focus-frame rune across the columns
// of the highlighted tab's cell, or the blanks its images replace it
// with, before the tab images, which those cells would cover.
func (t *Tabs) drawFocusHighlight(w term.Writer) {
	from, length, ok := t.highlightSpan()
	if !ok {
		return
	}
	cell := t.highlightRowCell(from.Y)
	switch {
	case t.graphics != nil && !t.highlight.Empty() &&
		(t.focusFrameChar != 0 || !t.highlight.Overlay):
		t.highlight.DrawCells(w, from, length, false, cell)
	case t.focusFrameChar != 0:
		for dx := range length {
			w.SetCell(term.Coordinates{X: from.X + dx, Y: from.Y}, cell)
		}
	}
}

// drawHighlightGraphics draws the highlight images over the cells of the
// focus-frame highlight.
func (t *Tabs) drawHighlightGraphics(w term.Writer) {
	if t.graphics == nil || t.highlight.Empty() {
		return
	}
	from, length, ok := t.highlightSpan()
	if !ok {
		return
	}
	t.graphics.DrawLine(w, t.highlight, from, length, false,
		t.highlightRowCell(from.Y), term.ImageLayerBelowText)
}

// highlightRowCell is the cell the highlight row shows at y: the
// focus-frame rune or, without one, the border or the blank under it.
func (t *Tabs) highlightRowCell(y int) term.Cell {
	switch {
	case t.focusFrameChar != 0:
		return term.NewCell(t.focusFrameChar, 1, t.focusFrameAttr)
	case t.border && y == 0:
		return term.NewCell(t.frameBorders.HorizontalTop, 1, t.frameAttr)
	case t.border:
		return term.NewCell(t.frameBorders.HorizontalBottom, 1, t.frameAttr)
	}
	return term.NewCell(' ', 1, term.Attributes{Bg: t.backgroundAttr.Bg})
}

// highlightSpan returns where the focus-frame highlight goes: the first
// of its cells and how many there are. It reports false when the
// highlight is disabled, when there are no tabs, when the bar has no
// second row to host labels or when nothing is drawable.
func (t *Tabs) highlightSpan() (from term.Coordinates, length int, ok bool) {
	if t.highlightIdx < 0 || t.height < 2 || t.width <= 0 {
		return term.Coordinates{}, 0, false
	}
	start, width, ok := t.drawnTabBounds(t.highlightIdx)
	if !ok {
		return term.Coordinates{}, 0, false
	}
	y := 0
	if t.bottomHighlight {
		y = t.height - 1
	}
	return term.Coordinates{X: start, Y: y}, width, true
}

// drawTabImages draws the images of each drawn tab under its label.
func (t *Tabs) drawTabImages(w term.Writer) {
	if t.images == nil {
		return
	}
	xLeft, xRight, top, rows := 0, t.width, 0, t.height
	if t.border {
		xLeft, xRight, top, rows = 1, t.width-1, 1, t.height-2
	}
	if xRight <= xLeft || rows <= 0 {
		return
	}
	inner := &component.VirtualWriter{
		Writer: w,
		Offset: term.Coordinates{X: xLeft, Y: top},
		Width:  xRight - xLeft,
		Height: rows,
	}
	for _, cell := range t.layout.cells {
		start, width, ok := t.drawnTabBounds(cell.idx)
		if !ok {
			continue
		}
		images, st := &t.images.ButtonImages, component.ButtonIdle
		switch lit, pressed := t.lit(cell.idx); {
		case cell.idx == t.highlightIdx && t.highlighted != nil:
			images = t.highlighted
		case t.tabs[cell.idx].focus && !t.images.Selected.Empty():
			st = component.ButtonSelected
		case pressed:
			st = component.ButtonPressed
		case lit:
			st = component.ButtonHover
		}
		images.Draw(inner, image.Rect(start-xLeft, 0, start-xLeft+width, rows), st)
	}
}

// drawnTabBounds is tabBounds of a tab of the drawn layout, cut to the
// columns inside the border.
func (t *Tabs) drawnTabBounds(idx int) (start, width int, ok bool) {
	if len(t.layout.cells) == 0 {
		return 0, 0, false
	}
	start, width, ok = t.tabBounds(idx)
	if !ok {
		return 0, 0, false
	}
	xLeft := 0
	xRight := t.width
	if t.border {
		xLeft = 1
		xRight = t.width - 1
	}
	end := min(start+width, xRight)
	start = max(start, xLeft)
	if end <= start {
		return 0, 0, false
	}
	return start, end - start, true
}

// ResetFocus resets the focus of all the tabs to false.
func (t *Tabs) ResetFocus() {
	for _, tab := range t.tabs {
		tab.focus = false
	}
	t.focusIdx = 0
	t.highlightIdx = -1
	t.dirty = true
}

// SetFocus sets the focus to the tab at idx. If the tab at idx does not exist,
// this method will panic.
func (t *Tabs) SetFocus(idx int) {
	t.tabs[idx].focus = true
	t.focusIdx = idx
	t.highlightIdx = idx
	t.dirty = true
}

// ResetHighlight disables the focus-frame highlight overlay. After this
// call no tab is highlighted until SetHighlight is invoked.
func (t *Tabs) ResetHighlight() {
	t.highlightIdx = -1
	t.dirty = true
}

// SetHighlight enables the focus-frame highlight overlay on the tab at
// idx. If the tab at idx does not exist, this method will panic.
func (t *Tabs) SetHighlight(idx int) {
	if idx < 0 || idx >= len(t.tabs) {
		panic(fmt.Sprintf("Tabs.SetHighlight: idx %d out of range", idx))
	}
	t.highlightIdx = idx
	t.dirty = true
}

// SetTabAttr sets the attributes of the tab at idx. If the tab at idx does not exist,
// this method will panic.
func (t *Tabs) SetTabAttr(idx int, attr term.Attributes) {
	t.tabs[idx].attr = attr
	t.dirty = true
}

// SetIconAttr overrides the attributes of the icon at idx. If the tab at idx does
// not exist, this method will panic.
func (t *Tabs) SetIconAttr(idx int, attr term.Attributes) {
	t.tabs[idx].iconAttr = &attr
	t.dirty = true
}

// ResetIconAttr restores the focus-dependent icon attributes of the
// tab at idx. If the tab at idx does not exist, this method will panic.
func (t *Tabs) ResetIconAttr(idx int) {
	t.tabs[idx].iconAttr = nil
	t.dirty = true
}

// TabIconAttr returns the attributes the icon of the tab at idx is
// drawn with: the override set via SetIconAttr or, without one, the
// focus-dependent ones. If the tab at idx does not exist, this method
// will panic.
func (t *Tabs) TabIconAttr(idx int) term.Attributes {
	tab := t.tabs[idx]
	if tab.iconAttr != nil {
		return *tab.iconAttr
	}
	if tab.focus {
		return t.focusIconAttr
	}
	return t.nonFocusIconAttr
}

// TabAttr returns the attributes of the tab at idx. If the tab at idx does not exist,
// this method will panic.
func (t *Tabs) TabAttr(idx int) term.Attributes {
	return t.tabs[idx].attr
}

// TabDefaultAttr returns the default attributes of the tab at idx.
// If the tab at idx does not exist, this method will panic.
func (t *Tabs) TabDefaultAttr(idx int) term.Attributes {
	return t.tabs[idx].defAttr
}

// TabIcon returns the icon of the tab at idx.
// If the tab at idx does not exist, this method will panic.
func (t *Tabs) TabIcon(idx int) rune {
	return t.tabs[idx].icon
}

// DefaultTabIcon returns the icon ResetTabIcon restores for the tab at
// idx. If the tab at idx does not exist, this method will panic.
func (t *Tabs) DefaultTabIcon(idx int) rune {
	return t.tabs[idx].defIcon
}

// SetTabDefaultAttr sets the default attributes of the tab at idx. Calls to ResetTabAttr
// will reset the tab attributes to the given attributes.
// If the tab at idx does not exist, this method will panic.
func (t *Tabs) SetTabDefaultAttr(idx int, attr term.Attributes) {
	t.tabs[idx].defAttr = attr
	t.dirty = true
}

// ResetTabAttr resets the attributes of the tab at idx. If the tab at idx does not exist,
// this method will panic.
func (t *Tabs) ResetTabAttr(idx int) {
	t.tabs[idx].attr = t.tabs[idx].defAttr
	t.dirty = true
}

// SetTabName sets the name of the tab at idx. If the tab at idx does not exist,
// this method will panic.
func (t *Tabs) SetTabName(idx int, name string) {
	t.tabs[idx].name = name
	t.dirty = true
}

// SetTabIcon sets the icon of the tab at idx. If the tab at idx does not exist,
// this method will panic.
func (t *Tabs) SetTabIcon(idx int, icon rune) {
	t.tabs[idx].icon = icon
	t.dirty = true
}

// SetTabAction gives the tab at idx a trailing action glyph rendered
// with attr and a blank column on either side. A zero rune removes it.
// Clicks on the glyph are resolved with TabActionAt.
func (t *Tabs) SetTabAction(idx int, action rune, attr term.Attributes) {
	t.tabs[idx].action = action
	t.tabs[idx].actionAttr = attr
	t.dirty = true
}

// SetTabProgress paints the leading pct percent of the name of the tab
// at idx with attr layered over its usual attributes. pct is clamped
// to 0 to 100. If the tab at idx does not exist, this method will
// panic.
func (t *Tabs) SetTabProgress(idx int, pct int, attr term.Attributes) {
	t.tabs[idx].progress = max(0, min(100, pct))
	t.tabs[idx].progressAttr = attr
	t.dirty = true
}

// ResetTabProgress removes the progress painting of the tab at idx.
func (t *Tabs) ResetTabProgress(idx int) {
	t.tabs[idx].progress = -1
	t.tabs[idx].progressAttr = term.Attributes{}
	t.dirty = true
}

// TabProgress returns the progress painted on the tab at idx and its
// attributes, or -1 without any. If the tab at idx does not exist,
// this method will panic.
func (t *Tabs) TabProgress(idx int) (int, term.Attributes) {
	return t.tabs[idx].progress, t.tabs[idx].progressAttr
}

// SetTabBadge draws text with attr right after the name of the tab at
// idx. The badge counts towards the tab's width and survives
// truncation ahead of the name's tail. An empty text removes it.
func (t *Tabs) SetTabBadge(idx int, text string, attr term.Attributes) {
	t.tabs[idx].badge = text
	t.tabs[idx].badgeAttr = attr
	t.dirty = true
}

// ResetTabBadge removes the badge of the tab at idx.
func (t *Tabs) ResetTabBadge(idx int) {
	t.SetTabBadge(idx, "", term.Attributes{})
}

// TabBadge returns the badge of the tab at idx and its attributes. If
// the tab at idx does not exist, this method will panic.
func (t *Tabs) TabBadge(idx int) (string, term.Attributes) {
	return t.tabs[idx].badge, t.tabs[idx].badgeAttr
}

// SetTabDefaultIcon sets the default icon of the tab at idx. Calls to
// ResetTabIcon will reset the tab icon to the given icon. If the tab
// at idx does not exist, this method will panic.
func (t *Tabs) SetTabDefaultIcon(idx int, icon rune) {
	t.tabs[idx].defIcon = icon
	t.dirty = true
}

// ResetTabIcon resets the icon of the tab at idx to either the initial
// icon given to this tab or the last icon set via SetTabDefaultIcon.
// If the tab at idx does not exist, this method will panic.
func (t *Tabs) ResetTabIcon(idx int) {
	t.tabs[idx].icon = t.tabs[idx].defIcon
	t.dirty = true
}

// SetTabDefaultName sets the default name of the tab at idx. Calls to ResetTabName
// will reset the tab name to the given name. If the tab at idx does not exist,
// this method will panic.
func (t *Tabs) SetTabDefaultName(idx int, name string) {
	t.tabs[idx].defName = name
	t.dirty = true
}

// ResetTabName resets the name of the tab at idx to either the initial name
// given to this tab or the last name set via SetDefaultTabName.
// If the tab at idx does not exist, this method will panic.
func (t *Tabs) ResetTabName(idx int) {
	t.tabs[idx].name = t.tabs[idx].defName
	t.dirty = true
}

// TabName returns the name of the tab at idx.
// If the tab at idx does not exist, this method will panic.
func (t *Tabs) TabName(idx int) string {
	return t.tabs[idx].name
}

// DefaultTabName returns the default name of the tab at idx.
// If the tab at idx does not exist, this method will panic.
func (t *Tabs) DefaultTabName(idx int) string {
	return t.tabs[idx].defName
}

// Add adds a tab with the given name and icon.
func (t *Tabs) Add(icon rune, name string) int {
	t.dirty = true
	tt := &tab{
		defAttr:  term.Attributes{},
		attr:     term.Attributes{},
		defName:  name,
		icon:     icon,
		defIcon:  icon,
		name:     name,
		progress: -1,
	}
	if t.tabs == nil {
		t.tabs = make([]*tab, 1)
		tt.focus = true
		t.focusIdx = 0
		t.highlightIdx = 0
		t.tabs[0] = tt
		return 0
	}
	idx := len(t.tabs)
	t.tabs = append(t.tabs, tt)
	return idx
}

// Remove removes the tab at idx.
func (t *Tabs) Remove(idx int) bool {
	focused := t.currentFocusTab()
	highlighted := t.currentHighlightTab()
	t.doRemoveTab(idx)
	t.restoreFocusIdx(focused)
	t.restoreHighlightIdx(highlighted)
	t.dirty = true
	return true
}

// MoveRight moves the tab at idx to the right.
func (t *Tabs) MoveRight(idx int) bool {
	if idx >= len(t.tabs)-1 {
		return false
	}
	focused := t.currentFocusTab()
	highlighted := t.currentHighlightTab()
	tt := t.doRemoveTab(idx)
	idx++
	t.doInsertTab(idx, tt)
	t.restoreFocusIdx(focused)
	t.restoreHighlightIdx(highlighted)
	t.dirty = true
	return true
}

// MoveLeft moves the tab at idx to the left.
func (t *Tabs) MoveLeft(idx int) bool {
	if idx <= 0 {
		return false
	}
	focused := t.currentFocusTab()
	highlighted := t.currentHighlightTab()
	tt := t.doRemoveTab(idx)
	idx--
	t.doInsertTab(idx, tt)
	t.restoreFocusIdx(focused)
	t.restoreHighlightIdx(highlighted)
	t.dirty = true
	return true
}

// MoveTo moves the tab at curridx to the given idx.
func (t *Tabs) MoveTo(curridx, idx int) bool {
	if curridx < 0 || idx < 0 || curridx >= len(t.tabs) || idx >= len(t.tabs) {
		return false
	}
	focused := t.currentFocusTab()
	highlighted := t.currentHighlightTab()
	tt := t.doRemoveTab(curridx)
	t.doInsertTab(idx, tt)
	t.restoreFocusIdx(focused)
	t.restoreHighlightIdx(highlighted)
	t.dirty = true
	return true
}

// RemoveAll removes all tabs.
func (t *Tabs) RemoveAll() bool {
	ret := t.Size() != 0
	// Clear pointers before truncating so removed *tab values can be GC'd
	// without waiting for subsequent appends.
	clear(t.tabs)
	t.tabs = t.tabs[:0]
	t.focusIdx = 0
	t.dirty = true
	return ret
}

// TabAt returns the idx of the tab at pos, or panics if pos is
// out of bounds.
func (t *Tabs) TabAt(pos term.Coordinates) (int, bool) {
	if len(t.tabs) == 0 {
		return -1, false
	}

	// If we have a current layout (the component has been drawn at
	// least once), use it: it is the authoritative geometry.
	if len(t.layout.cells) > 0 {
		posX := pos.X
		if t.border {
			if posX <= 0 {
				return t.layout.cells[0].idx, true
			}
			posX--
		}
		if posX -= t.margin(); posX < 0 {
			return t.layout.cells[0].idx, true
		}
		sepLen := len(t.separator)
		x := 0
		for i, cell := range t.layout.cells {
			end := x + cell.width
			if posX >= x && posX < end {
				return cell.idx, true
			}
			x = end
			if i < len(t.layout.cells)-1 {
				if posX >= x && posX < x+sepLen {
					return cell.idx, true
				}
				x += sepLen
			}
		}
		return -1, false
	}

	// Fallback: no layout computed yet (component never drawn / never
	// resized). Hit-test against a natural-width layout so callers can
	// resolve clicks before a draw cycle has happened.
	sepLen := len(t.separator)
	x := t.margin()
	for i, tab := range t.tabs {
		w := tabFullWidth(tab)
		end := x + w
		if pos.X >= x && pos.X < end {
			return i, true
		}
		x = end
		if i < len(t.tabs)-1 {
			if pos.X >= x && pos.X < x+sepLen {
				return i, true
			}
			x += sepLen
		}
	}
	return 0, true
}

// TabActionAt returns the tab whose trailing action glyph covers pos.
// It reports false when pos is elsewhere in the tab, so callers can give
// the glyph its own behavior.
func (t *Tabs) TabActionAt(pos term.Coordinates) (int, bool) {
	idx, ok := t.TabAt(pos)
	if !ok || idx < 0 || idx >= len(t.tabs) {
		return -1, false
	}
	tab := t.tabs[idx]
	actionW := tabActionWidth(tab)
	if actionW == 0 {
		return -1, false
	}
	start, width, ok := t.tabBounds(idx)
	if !ok || width < actionW {
		return -1, false
	}
	// The glyph sits between the two padding columns at the cell's end.
	glyph := start + width - actionW + 1
	if pos.X >= glyph && pos.X < glyph+runeCellWidth(tab.action) {
		return idx, true
	}
	return -1, false
}

// TabIconAt returns the tab whose icon is drawn at pos. It reports false
// anywhere else in the tab, including the row above or below the icon,
// for tabs without an icon or shrunk too narrow to draw it, and before
// the first Draw, since only drawn icons can be pointed at.
func (t *Tabs) TabIconAt(pos term.Coordinates) (int, bool) {
	if len(t.layout.cells) == 0 || pos.Y != t.labelRow() {
		return -1, false
	}
	idx, ok := t.TabAt(pos)
	if !ok || idx < 0 || idx >= len(t.tabs) {
		return -1, false
	}
	tab := t.tabs[idx]
	if tab.icon == 0 {
		return -1, false
	}
	start, width, ok := t.tabBounds(idx)
	if !ok {
		return -1, false
	}
	// Mirrors insertTabCell: the action glyph's block is reserved first,
	// and a cell with no room for the icon is drawn blank.
	if actionW := tabActionWidth(tab); actionW <= width {
		width -= actionW
	}
	iconW := runeCellWidth(tab.icon)
	if width < iconW {
		return -1, false
	}
	if pos.X >= start && pos.X < start+iconW {
		return idx, true
	}
	return -1, false
}

// tabBounds returns the first column and width of the tab at idx in the
// same coordinate space TabAt accepts.
func (t *Tabs) tabBounds(idx int) (start, width int, ok bool) {
	if t.border {
		start = 1
	}
	start += t.margin()
	sepLen := len(t.separator)
	if len(t.layout.cells) > 0 {
		for i, cell := range t.layout.cells {
			if cell.idx == idx {
				return start, cell.width, true
			}
			start += cell.width
			if i < len(t.layout.cells)-1 {
				start += sepLen
			}
		}
		return 0, 0, false
	}
	for i, tab := range t.tabs {
		w := tabFullWidth(tab)
		if i == idx {
			return start, w, true
		}
		start += w + sepLen
	}
	return 0, 0, false
}

// TabRect returns where the label of the tab at idx was last drawn,
// past its icon: its first cell and its width, on the single row that
// hosts the labels. The icon is left out because its attributes are
// what set the focused tab apart. It reports false when idx is not part
// of the last drawn layout, such as a tab scrolled out of view or one
// added since the last Draw, or when the tab shrank to its icon.
func (t *Tabs) TabRect(idx int) (offset term.Coordinates, width int, ok bool) {
	if len(t.layout.cells) == 0 {
		return term.Coordinates{}, 0, false
	}
	x, width, ok := t.tabBounds(idx)
	if !ok {
		return term.Coordinates{}, 0, false
	}
	if tab := t.tabs[idx]; tab.icon != 0 {
		// Mirrors insertTabCell: the action glyph's block is reserved
		// first, and a cell with no room for the icon is drawn blank.
		iconW := runeCellWidth(tab.icon)
		labelW := width
		if actionW := tabActionWidth(tab); actionW <= width {
			labelW -= actionW
		}
		if labelW < iconW {
			return term.Coordinates{}, 0, false
		}
		skip := iconW
		if labelW > iconW {
			// The blank that parts the icon from the name.
			skip++
		}
		x += skip
		width -= skip
	}
	xRight := t.width
	if t.border {
		xRight--
	}
	width = min(width, xRight-x)
	if width <= 0 {
		return term.Coordinates{}, 0, false
	}
	return term.Coordinates{X: x, Y: t.labelRow()}, width, true
}

// TabShadeRect is TabRect minus the cells SetTabProgress painted, or
// TabRect itself without progress. It reports false when TabRect does
// or when the painted part covers the whole rect.
func (t *Tabs) TabShadeRect(idx int) (offset term.Coordinates, width int, ok bool) {
	offset, width, ok = t.TabRect(idx)
	if !ok {
		return term.Coordinates{}, 0, false
	}
	tab := t.tabs[idx]
	if tab.progress < 0 {
		return offset, width, true
	}
	_, cellW, _ := t.tabBounds(idx)
	_, nameW, _ := t.labelWidths(tab, cellW)
	painted := min(paintedCells(tab, nameW), width)
	if painted >= width {
		return term.Coordinates{}, 0, false
	}
	offset.X += painted
	return offset, width - painted, true
}

// TabBox returns the cells of the tab at idx as last drawn: its columns,
// widened by as far as its images reach past it, across every row of the
// bar, which hold its label wherever the renderer moves its text. It
// reports false when idx is not part of the last drawn layout.
func (t *Tabs) TabBox(idx int) (image.Rectangle, bool) {
	start, width, ok := t.drawnTabBounds(idx)
	if !ok {
		return image.Rectangle{}, false
	}
	sides := t.outset()
	return image.Rect(start-sides, 0, start+width+sides, t.height), true
}

// labelWidths splits the cells of a tab drawn cellW wide, past its icon
// and action glyph, between the name and the badge. The badge is
// dropped when it does not fit on its own.
func (t *Tabs) labelWidths(tab *tab, cellW int) (iconSkip, nameW, badgeW int) {
	remaining := cellW
	if actionW := tabActionWidth(tab); actionW <= remaining {
		remaining -= actionW
	}
	if tab.icon != 0 {
		iconW := runeCellWidth(tab.icon)
		if remaining < iconW {
			return cellW, 0, 0
		}
		iconSkip = iconW
		remaining -= iconW
		if remaining > 0 {
			iconSkip++
			remaining--
		}
	}
	if badgeW = stringCellWidth(tab.badge); badgeW > remaining {
		badgeW = 0
	}
	_, nameW = runesThatFit([]rune(tab.name), remaining-badgeW)
	return iconSkip, nameW, badgeW
}

// paintedCells is how many of nameW drawn name cells the tab's progress
// covers, rounded to the nearest cell.
func paintedCells(tab *tab, nameW int) int {
	if tab.progress < 0 {
		return 0
	}
	return (tab.progress*nameW + 50) / 100
}

// labelRow is the row Draw puts the labels on. They sit in a span that
// is vertically centred within the rows the frame leaves free, and a
// span under three rows is not padded. A highlight on top of a
// borderless bar moves that span down a row without shrinking it.
func (t *Tabs) labelRow() int {
	top, rows := 0, t.height
	switch {
	case t.border:
		top, rows = 1, t.height-2
	case t.height >= 2 && !t.bottomHighlight:
		top = 1
	}
	if rows >= 3 {
		return top + (rows-1)/2
	}
	return top
}

// Tab returns the name of the tab at idx.
func (t *Tabs) Tab(idx int) (string, bool) {
	if idx >= len(t.tabs) {
		return "", false
	}
	return t.tabs[idx].name, true
}

// Size returns the number of tabs.
func (t *Tabs) Size() int {
	return len(t.tabs)
}

func (t *Tabs) prepareFileList() {
	t.fileListBuf.Reset()
	t.layout = tabLayout{}
	t.hoverIdx = -1

	if t.width == 0 || t.height == 0 {
		return
	}

	t.layout = t.calculateLayout()
	if len(t.layout.cells) == 0 {
		return
	}
	t.hoverIdx, _ = t.TabUnder(t.pointer)

	next := term.Coordinates{}
	for range t.margin() {
		next = t.fileListBuf.Insert(next, ' ')
	}
	for i, cell := range t.layout.cells {
		next = t.insertTabCell(next, cell)
		if i < len(t.layout.cells)-1 {
			_, next = t.fileListBuf.InsertString(next, t.separator)
		}
	}
	for i := 0; i < t.layout.padAfter; i++ {
		next = t.fileListBuf.Insert(next, ' ')
	}
}

// insertTabCell writes a single tab into the buffer using exactly
// cell.width cells. When cell.width >= the tab's full width the label is
// rendered in full; otherwise the icon (if any) is written first and the
// rest of the cells are filled with as many name graphemes as fit.
func (t *Tabs) insertTabCell(pos term.Coordinates, cell tabCellLayout) term.Coordinates {
	tab := t.tabs[cell.idx]
	attr := tab.attr
	iconAttr := tab.iconAttr
	if tab.focus {
		attr = term.AttributesUnion(t.focusAttr, attr)
		if iconAttr == nil {
			iconAttr = &t.focusIconAttr
		}
	} else {
		base, icon := t.nonFocusAttr, t.nonFocusIconAttr
		if lit, _ := t.lit(cell.idx); lit {
			base = term.AttributesUnion(base, t.hoverAttr)
			icon = term.AttributesUnion(icon, t.hoverAttr)
		}
		attr = term.AttributesUnion(base, attr)
		if iconAttr == nil {
			iconAttr = &icon
		}
	}
	// The label's blanks take its background, for one set on hover not
	// to stop at the gap between the icon and the name.
	blank := term.Attributes{Bg: attr.Bg, Attrs: attr.Attrs & verticalRenderOffsets}

	remaining := cell.width
	// The action glyph is anchored to the right edge of the cell, so its
	// block is reserved before the name competes for the space.
	actionW := tabActionWidth(tab)
	if actionW > remaining {
		actionW = 0
	}
	remaining -= actionW
	if tab.icon != 0 {
		iconWidth := runeCellWidth(tab.icon)
		if remaining >= iconWidth {
			pos = t.fileListBuf.InsertWithAttr(pos, tab.icon, *iconAttr)
			remaining -= iconWidth
			if remaining > 0 {
				pos = t.fileListBuf.InsertWithAttr(pos, ' ', blank)
				remaining--
			}
		} else {
			// No room for the icon: fill the cell with blanks.
			for range cell.width {
				pos = t.fileListBuf.InsertWithAttr(pos, ' ', blank)
			}
			return pos
		}
	}

	name := []rune(tab.name)
	badgeW := stringCellWidth(tab.badge)
	if badgeW > remaining {
		badgeW = 0
	}
	nameLen, usedNameWidth := runesThatFit(name, remaining-badgeW)
	painted := paintedCells(tab, usedNameWidth)
	paintedAttr := term.AttributesUnion(attr, tab.progressAttr)
	drawn := 0
	for _, r := range name[:nameLen] {
		if drawn < painted {
			pos = t.fileListBuf.InsertWithAttr(pos, r, paintedAttr)
		} else {
			pos = t.fileListBuf.InsertWithAttr(pos, r, attr)
		}
		drawn += runeCellWidth(r)
	}
	remaining -= usedNameWidth
	if badgeW > 0 {
		for _, r := range tab.badge {
			pos = t.fileListBuf.InsertWithAttr(pos, r, tab.badgeAttr)
		}
		remaining -= badgeW
	}
	for remaining > 0 {
		pos = t.fileListBuf.InsertWithAttr(pos, ' ', blank)
		remaining--
	}
	if actionW > 0 {
		pos = t.fileListBuf.InsertWithAttr(pos, ' ', blank)
		pos = t.fileListBuf.InsertWithAttr(pos, tab.action, tab.actionAttr)
		pos = t.fileListBuf.InsertWithAttr(pos, ' ', blank)
	}
	return pos
}

// calculateLayout decides the visible window of tabs and the width
// allocated to each. See the algorithm description in tabs_test.go.
func (t *Tabs) calculateLayout() tabLayout {
	innerW := t.innerWidth() - t.margin()
	if len(t.tabs) == 0 || innerW <= 0 {
		return tabLayout{}
	}
	// Reserve tabBarRightPad trailing cells so the rightmost tab is
	// never flush against the viewport edge, or more for the right
	// outset of its images and the padding. All width-budget decisions
	// run against budgetW; padAfter naturally fills the reservation plus
	// any extra slack when the row is drawn.
	budgetW := innerW - max(tabBarRightPad, t.margin())
	if budgetW < 0 {
		budgetW = 0
	}

	sepLen := len(t.separator)
	fullWidths := make([]int, len(t.tabs))
	totalFull := 0
	for i, tab := range t.tabs {
		fullWidths[i] = tabFullWidth(tab)
		totalFull += fullWidths[i]
	}

	// Fast path: everything fits at full width.
	if totalFull+sepLen*(len(t.tabs)-1) <= budgetW {
		layout := tabLayout{cells: make([]tabCellLayout, len(t.tabs))}
		for i := range t.tabs {
			layout.cells[i] = tabCellLayout{idx: i, width: fullWidths[i]}
		}
		layout.padAfter = innerW - totalFull - sepLen*(len(t.tabs)-1)
		return layout
	}

	focusIdx := t.focusedIndex()
	start, end := t.visibleRangeForFocus(focusIdx, fullWidths[focusIdx], sepLen, budgetW)
	if start > end {
		return tabLayout{}
	}

	visibleCount := end - start + 1
	cellBudget := budgetW - sepLen*(visibleCount-1)
	if cellBudget < 0 {
		cellBudget = 0
	}

	widths := make([]int, len(t.tabs))
	focusWidth := fullWidths[focusIdx]
	if focusWidth > cellBudget {
		focusWidth = cellBudget
	}
	if focusWidth < 0 {
		focusWidth = 0
	}
	widths[focusIdx] = focusWidth

	remaining := cellBudget - focusWidth
	nonFocusedCount := visibleCount - 1
	if nonFocusedCount > 0 {
		fairShare := remaining / nonFocusedCount
		leftover := remaining - fairShare*nonFocusedCount

		// First pass: equal share + the first `leftover` non-focused
		// tabs (in visible order) get +1, all capped at full width.
		used := 0
		nfIdx := 0
		for i := start; i <= end; i++ {
			if i == focusIdx {
				continue
			}
			w := fairShare
			if nfIdx < leftover {
				w++
			}
			if w < minTabCellWidth {
				w = minTabCellWidth
			}
			if w > fullWidths[i] {
				w = fullWidths[i]
			}
			widths[i] = w
			used += w
			nfIdx++
		}

		// Second pass: distribute any surplus from caps to the leftmost
		// non-focused tabs that still have room.
		surplus := remaining - used
		for surplus > 0 {
			progressed := false
			for i := start; i <= end && surplus > 0; i++ {
				if i == focusIdx {
					continue
				}
				if widths[i] < fullWidths[i] {
					widths[i]++
					surplus--
					progressed = true
				}
			}
			if !progressed {
				break
			}
		}
	}

	layout := tabLayout{cells: make([]tabCellLayout, 0, visibleCount)}
	used := 0
	for i := start; i <= end; i++ {
		w := widths[i]
		if w <= 0 {
			continue
		}
		layout.cells = append(layout.cells, tabCellLayout{idx: i, width: w})
		used += w
	}
	used += sepLen * max(0, len(layout.cells)-1)
	if used < innerW {
		layout.padAfter = innerW - used
	}
	return layout
}

// visibleRangeForFocus returns the inclusive [start, end] indices of
// tabs that should be visible. Tabs farther from focusIdx are dropped
// first when even minTabCellWidth cannot fit all of them. On ties the
// start side is dropped.
func (t *Tabs) visibleRangeForFocus(focusIdx, focusFullWidth, sepLen, budgetW int) (int, int) {
	start, end := 0, len(t.tabs)-1
	for start < end {
		count := end - start + 1
		minTotal := focusFullWidth + (count-1)*minTabCellWidth + (count-1)*sepLen
		if minTotal <= budgetW {
			break
		}
		if focusIdx-start >= end-focusIdx {
			start++
		} else {
			end--
		}
	}
	return start, end
}

func (t *Tabs) focusedIndex() int {
	if t.focusIdx >= 0 && t.focusIdx < len(t.tabs) {
		if t.tabs[t.focusIdx].focus {
			return t.focusIdx
		}
	}
	for i, tab := range t.tabs {
		if tab.focus {
			return i
		}
	}
	return 0
}

func (t *Tabs) currentFocusTab() *tab {
	if t.focusIdx >= 0 && t.focusIdx < len(t.tabs) {
		return t.tabs[t.focusIdx]
	}
	return nil
}

func (t *Tabs) currentHighlightTab() *tab {
	if t.highlightIdx >= 0 && t.highlightIdx < len(t.tabs) {
		return t.tabs[t.highlightIdx]
	}
	return nil
}

func (t *Tabs) restoreFocusIdx(focused *tab) {
	if focused != nil {
		for i, tab := range t.tabs {
			if tab == focused {
				t.focusIdx = i
				return
			}
		}
	}
	for i, tab := range t.tabs {
		if tab.focus {
			t.focusIdx = i
			return
		}
	}
	if t.focusIdx >= len(t.tabs) {
		if len(t.tabs) == 0 {
			t.focusIdx = 0
		} else {
			t.focusIdx = len(t.tabs) - 1
		}
	}
}

func (t *Tabs) restoreHighlightIdx(highlighted *tab) {
	if highlighted == nil {
		t.highlightIdx = -1
		return
	}
	for i, tab := range t.tabs {
		if tab == highlighted {
			t.highlightIdx = i
			return
		}
	}
	t.highlightIdx = -1
}

func (t *Tabs) innerWidth() int {
	if t.border {
		return max(0, t.width-2)
	}
	return t.width
}

func tabFullWidth(t *tab) int {
	w := stringCellWidth(t.name) + stringCellWidth(t.badge) + tabActionWidth(t)
	if t.icon != 0 {
		w += runeCellWidth(t.icon) + 1
	}
	return w
}

// tabActionWidth is the width the action glyph occupies including the
// blank column on either side.
func tabActionWidth(t *tab) int {
	if t.action == 0 {
		return 0
	}
	return runeCellWidth(t.action) + 2
}

func stringCellWidth(s string) int {
	return graphemecluster.StringWidth(s)
}

func runeCellWidth(r rune) int {
	return stringCellWidth(string(r))
}

// runesThatFit returns how many runes from the prefix fit into budget
// cells, and the actual cell width consumed.
func runesThatFit(runes []rune, budget int) (int, int) {
	used := 0
	for i, r := range runes {
		w := runeCellWidth(r)
		if used+w > budget {
			return i, used
		}
		used += w
	}
	return len(runes), used
}

func (t *Tabs) doRemoveTab(idx int) *tab {
	ret := t.tabs[idx]
	// slices.Delete clears the tail slot so the removed *tab is not
	// retained in the backing array past len.
	t.tabs = slices.Delete(t.tabs, idx, idx+1)
	return ret
}

func (t *Tabs) doInsertTab(idx int, tt *tab) {
	t.tabs = append(t.tabs, nil)
	copy(t.tabs[idx+1:], t.tabs[idx:])
	t.tabs[idx] = tt
}
