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

package diffview

import (
	"fmt"
	"image"
	"slices"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
)

// toolbarPadX is the columns between each side of the toolbar and its
// title or the images of its last button, which keep them off the frame.
const toolbarPadX = 2

// Action is what a toolbar button asks for.
type Action uint8

const (
	// ActionHost opens the diff on the code host of the repository.
	ActionHost Action = iota
	// ActionView toggles between the split and the unified view.
	ActionView
	// ActionFold folds every file, or unfolds them all when all are
	// folded.
	ActionFold
	// ActionConfig opens the panel of display settings.
	ActionConfig
	// ActionSubmit submits the review.
	ActionSubmit
	actionNone
)

// extraAction is the action of the button at i of those SetExtra adds.
func extraAction(i int) Action {
	return actionNone + 1 + Action(i)
}

// extra returns the index of the button SetExtra added that a is the
// action of; ok is false for any other action.
func (a Action) extra() (i int, ok bool) {
	if a <= actionNone {
		return 0, false
	}
	return int(a - actionNone - 1), true
}

type toolbarButton struct {
	action Action
	x      int
	label  string
}

// Toolbar is a bar with the title of a diff on the left and buttons for
// the most used diffview commands on the right, which look like the
// options of the workspace's prompts.
type Toolbar struct {
	title   string
	styles  Styles
	buttons func() ButtonStyle
	host    string
	submit  string
	// comments is the number of comments the submit button counts.
	comments int
	// extra are the labels of the buttons SetExtra added.
	extra []string

	width, height int
	// overflowTop and overflowBottom are the rows above and below the
	// toolbar that the images of its buttons may cover.
	overflowTop, overflowBottom int
	split, folded               bool
	pressed, hover              Action
	layout                      []toolbarButton
	closed                      bool

	// URI is the address of the toolbar, which FlushURI returns.
	URI workspaceapi.URI
	// OnClick, when set, runs when a button is clicked.
	OnClick func(Action)
	// OnExtra, when set, runs with the index of the button of those
	// SetExtra added that is clicked.
	OnExtra func(i int)
	// OnClose, when set, runs the first time the toolbar closes.
	OnClose func()
}

// NewToolbar returns a toolbar titled title whose buttons look as
// buttons returns, which it asks each time it lays them out or draws
// them.
func NewToolbar(title string, styles Styles, buttons func() ButtonStyle) *Toolbar {
	return &Toolbar{
		title: title, styles: styles, buttons: buttons, host: "Open",
		pressed: actionNone, hover: actionNone,
	}
}

// FlushURI satisfies text.Flushable.
func (t *Toolbar) FlushURI() workspaceapi.URI {
	return t.URI
}

// SetStyles replaces the attributes the toolbar draws with.
func (t *Toolbar) SetStyles(s Styles) {
	t.styles = s
}

// SetHostLabel names what the button of ActionHost does; an empty label
// hides the button.
func (t *Toolbar) SetHostLabel(label string) {
	t.host = label
	t.lay()
}

// SetSubmit names what the button of ActionSubmit does and the number
// of comments it submits, which it shows and stands out with. An empty
// label hides the button.
func (t *Toolbar) SetSubmit(label string, count int) {
	if t.submit == label && t.comments == count {
		return
	}
	t.submit, t.comments = label, count
	t.lay()
}

// SetExtra replaces the buttons left of the submit button with buttons
// labelled labels, in their order. They are the first to go when the
// toolbar is too narrow for all of its buttons.
func (t *Toolbar) SetExtra(labels []string) {
	if slices.Equal(t.extra, labels) {
		return
	}
	t.extra = slices.Clone(labels)
	t.lay()
}

// SetState tells the toolbar what its toggles show: whether the view is
// split and whether every file is folded.
func (t *Toolbar) SetState(split, folded bool) {
	if t.split == split && t.folded == folded {
		return
	}
	t.split, t.folded = split, folded
	t.lay()
}

// Height is the rows the toolbar takes: its own and those the images of
// its buttons reach above and below it past the rows SetOverflow lends.
func (t *Toolbar) Height() int {
	o := t.buttons().outset()
	return 1 + max(0, o.Top-t.overflowTop) + max(0, o.Bottom-t.overflowBottom)
}

// SetOverflow lends the images of the buttons top rows above the toolbar
// and bottom rows below it, such as the rows of the frame of its window,
// so that the toolbar needs fewer rows of its own for them.
func (t *Toolbar) SetOverflow(top, bottom int) {
	t.overflowTop, t.overflowBottom = max(0, top), max(0, bottom)
	t.lay()
}

// style is how the buttons look in the rows the toolbar got: without
// their images when those would reach past it, as in a window shorter
// than Height, so that the labels still show.
func (t *Toolbar) style() ButtonStyle {
	s := t.buttons()
	if t.height < t.Height() {
		s.Images = nil
	}
	return s
}

func (t *Toolbar) labels() []toolbarButton {
	view, fold := "Split", "Collapse all"
	if t.split {
		view = "Unified"
	}
	if t.folded {
		fold = "Expand all"
	}
	var ret []toolbarButton
	for i, l := range t.extra {
		ret = append(ret, toolbarButton{action: extraAction(i), label: " " + l + " "})
	}
	if t.submit != "" {
		label := " " + t.submit + " "
		if t.comments > 0 {
			label = fmt.Sprintf(" %s · %d ", t.submit, t.comments)
		}
		ret = append(ret, toolbarButton{action: ActionSubmit, label: label})
	}
	if t.host != "" {
		ret = append(ret, toolbarButton{action: ActionHost, label: " " + t.host + " "})
	}
	return append(ret,
		toolbarButton{action: ActionView, label: " " + view + " "},
		toolbarButton{action: ActionFold, label: " " + fold + " "},
		toolbarButton{action: ActionConfig, label: " Settings "},
	)
}

// lay places the buttons from the right edge, dropping from the left
// those that do not fit between the paddings.
func (t *Toolbar) lay() {
	style := t.style()
	sides := style.outset().Sides
	buttons := t.labels()
	x := t.width - toolbarPadX - sides
	first := len(buttons)
	for i := len(buttons) - 1; i >= 0; i-- {
		w := utf8.RuneCountInString(buttons[i].label)
		if x-w-sides < toolbarPadX {
			break
		}
		x -= w
		buttons[i].x = x
		x -= style.gap()
		first = i
	}
	t.layout = buttons[first:]
}

// ButtonPosition returns the column a button starts at and its width.
func (t *Toolbar) ButtonPosition(a Action) (x, width int, ok bool) {
	for _, b := range t.layout {
		if b.action == a {
			return b.x, utf8.RuneCountInString(b.label), true
		}
	}
	return 0, 0, false
}

// ExtraButtonPosition returns the column the button at i of those
// SetExtra added starts at and its width; ok is false when it does not
// show.
func (t *Toolbar) ExtraButtonPosition(i int) (x, width int, ok bool) {
	return t.ButtonPosition(extraAction(i))
}

func (t *Toolbar) buttonAt(x, y int) Action {
	if y < 0 || y >= t.height {
		return actionNone
	}
	for _, b := range t.layout {
		if x >= b.x && x < b.x+utf8.RuneCountInString(b.label) {
			return b.action
		}
	}
	return actionNone
}

// Resize satisfies tui.Component.
func (t *Toolbar) Resize(width, height int) {
	t.width, t.height = width, height
	t.lay()
}

// Draw satisfies tui.Component.
func (t *Toolbar) Draw(w term.Writer) {
	for y := 0; y < t.height; y++ {
		fillRow(w, y, 0, t.width, t.styles.Text)
	}
	style := t.style()
	o := style.outset()
	y := max(0, o.Top-t.overflowTop)
	if y >= t.height {
		return
	}
	if style.Images != nil && (t.overflowTop > 0 || t.overflowBottom > 0) {
		w = overflowWriter{Writer: w, clip: image.Rect(0, -t.overflowTop, t.width, t.height+t.overflowBottom)}
	}
	end := t.width - toolbarPadX
	if len(t.layout) > 0 {
		end = t.layout[0].x - style.gap()
	}
	title := t.styles.Text
	title.Attrs |= term.AttrBold
	drawText(w, toolbarPadX, y, end, t.title, title)
	for _, b := range t.layout {
		st := component.ButtonIdle
		switch b.action {
		case t.pressed:
			st = component.ButtonPressed
		case t.hover:
			st = component.ButtonHover
		}
		if st == component.ButtonIdle && b.action == ActionSubmit && t.comments > 0 {
			st = component.ButtonSelected
		}
		style.draw(w, b.x, y, b.label, st)
	}
}

// overflowWriter lets the images drawn through it reach past the bounds
// of the writers it forwards them through, up to clip.
type overflowWriter struct {
	term.Writer
	clip image.Rectangle
}

// DrawImage satisfies term.Writer.
func (w overflowWriter) DrawImage(img term.Image) bool {
	img, ok := img.Clipped(w.clip)
	if !ok {
		return true
	}
	img.Overflow = true
	return w.Writer.DrawImage(img)
}

// Handle satisfies tui.Handler. A motion away from the toolbar tells it
// the pointer left.
func (t *Toolbar) Handle(ev term.Event) (exit, handled bool) {
	if ev.Type != term.EventMouse {
		return false, false
	}
	at := t.buttonAt(ev.MouseX, ev.MouseY)
	t.hover = at
	if at != actionNone {
		term.SetPointerShape(ev, term.PointerLink)
	} else {
		term.SetPointerShape(ev, term.PointerDefault)
	}
	switch ev.Key {
	case 0:
		return false, at != actionNone
	case term.MouseLeft:
		t.pressed = at
		return false, true
	case term.MouseRelease:
		a := t.pressed
		t.pressed = actionNone
		if a == actionNone || a != at {
			return false, true
		}
		if i, ok := a.extra(); ok {
			if t.OnExtra != nil {
				t.OnExtra(i)
			}
		} else if t.OnClick != nil {
			t.OnClick(a)
		}
		return false, true
	}
	return false, false
}

// Cursor satisfies tui.Handler.
func (t *Toolbar) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	return term.Coordinates{}, term.CursorStyleDefault, false
}

// Selection satisfies tui.Handler.
func (t *Toolbar) Selection() (string, bool) {
	return "", false
}

// Close satisfies browserapi.Handler.
func (t *Toolbar) Close() error {
	if t.closed {
		return nil
	}
	t.closed = true
	if t.OnClose != nil {
		t.OnClose()
	}
	return nil
}
