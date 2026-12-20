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
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
)

const (
	panelBackgrounds = iota
	panelLineNumbers
	panelWordWrap
	panelIndicator
	panelRows
)

// panelLabelWidth is the width of the widest label of the panel.
const panelLabelWidth = 12

var panelLabels = [panelRows]string{"Backgrounds", "Line numbers", "Word wrap", "Indicator"}

var (
	onOffLabels     = []string{" On ", " Off "}
	indicatorLabels = []string{" Bars ", " ± ", " None "}
)

// ConfigPanel is a floating panel of the display options of a Session:
// backgrounds, line numbers, word wrap and the indicator, each a row of
// buttons that look like the options of the workspace's prompts. Esc
// closes it.
type ConfigPanel struct {
	session *Session
	styles  Styles
	buttons func() ButtonStyle
	focus   int
	width   int
	height  int
	// hover and pressed are the row and segment under the pointer and
	// the one a press holds, or -1.
	hover, pressed [2]int
	closed         bool

	// OnClose, when set, runs the first time the panel closes.
	OnClose func()
}

// NewConfigPanel returns a panel that edits the options of s, whose
// buttons look as buttons returns.
func NewConfigPanel(s *Session, styles Styles, buttons func() ButtonStyle) *ConfigPanel {
	return &ConfigPanel{
		session: s, styles: styles, buttons: buttons,
		hover: [2]int{-1, -1}, pressed: [2]int{-1, -1},
	}
}

func segments(row int) []string {
	if row == panelIndicator {
		return indicatorLabels
	}
	return onOffLabels
}

// pitch is the rows from one row of buttons to the next, so that their
// images do not overlap.
func (c *ConfigPanel) pitch() int {
	o := c.buttons().outset()
	return 1 + o.Top + o.Bottom
}

// Dimensions satisfies component.Floating.
func (c *ConfigPanel) Dimensions() (int, int) {
	style := c.buttons()
	width := 2 + panelLabelWidth + 2 + max(1, style.outset().Sides)
	for i, l := range indicatorLabels {
		if i > 0 {
			width += style.gap()
		}
		width += utf8.RuneCountInString(l)
	}
	return width, panelRows * c.pitch()
}

// Resize satisfies tui.Component.
func (c *ConfigPanel) Resize(width, height int) {
	c.width, c.height = width, height
}

// value returns the segment of row the options of the session choose.
func (c *ConfigPanel) value(row int) int {
	o := c.session.Options()
	var on bool
	switch row {
	case panelIndicator:
		return int(o.Indicator)
	case panelBackgrounds:
		on = o.Backgrounds
	case panelLineNumbers:
		on = o.LineNumbers
	case panelWordWrap:
		on = o.WordWrap
	}
	if on {
		return 0
	}
	return 1
}

func (c *ConfigPanel) choose(row, seg int) {
	o := c.session.Options()
	switch row {
	case panelBackgrounds:
		o.Backgrounds = seg == 0
	case panelLineNumbers:
		o.LineNumbers = seg == 0
	case panelWordWrap:
		o.WordWrap = seg == 0
	case panelIndicator:
		o.Indicator = Indicator(seg)
	}
	c.session.SetOptions(o)
}

// segmentsX returns where the buttons of row start, right-aligned.
func (c *ConfigPanel) segmentsX(row int) []int {
	style := c.buttons()
	labels := segments(row)
	xs := make([]int, len(labels))
	x := c.width - max(1, style.outset().Sides)
	for i := len(labels) - 1; i >= 0; i-- {
		x -= utf8.RuneCountInString(labels[i])
		xs[i] = x
		x -= style.gap()
	}
	return xs
}

// at returns the row and segment at x, y, with a segment of -1 off the
// buttons, or a row of -1 off every row.
func (c *ConfigPanel) at(x, y int) (row, seg int) {
	if y < 0 || x < 0 || x >= c.width {
		return -1, -1
	}
	row = y / c.pitch()
	if row >= panelRows {
		return -1, -1
	}
	for i, sx := range c.segmentsX(row) {
		if x >= sx && x < sx+utf8.RuneCountInString(segments(row)[i]) {
			return row, i
		}
	}
	return row, -1
}

// Draw satisfies tui.Component.
func (c *ConfigPanel) Draw(w term.Writer) {
	style := c.buttons()
	for y := 0; y < c.height; y++ {
		fillRow(w, y, 0, c.width, c.styles.Text)
	}
	for row := range panelRows {
		y := row*c.pitch() + style.outset().Top
		if y >= c.height {
			return
		}
		label := c.styles.Text
		if row == c.focus {
			label.Attrs |= term.AttrBold
			drawText(w, 0, y, c.width, "›", label)
		}
		drawText(w, 2, y, c.width, panelLabels[row], label)
		chosen := c.value(row)
		for i, sx := range c.segmentsX(row) {
			st := component.ButtonIdle
			switch {
			case c.pressed == [2]int{row, i}:
				st = component.ButtonPressed
			case c.hover == [2]int{row, i}:
				st = component.ButtonHover
			case i == chosen:
				st = component.ButtonSelected
			}
			style.draw(w, sx, y, segments(row)[i], st)
		}
	}
}

// Handle satisfies tui.Handler.
func (c *ConfigPanel) Handle(ev term.Event) (exit, handled bool) {
	switch ev.Type {
	case term.EventMouse:
		return false, c.handleMouse(ev)
	case term.EventKey:
		switch {
		case ev.Key == term.KeyEsc || ev.Ch == 'q' || (ev.Ch == 'c' && ev.Mod == term.ModCtrl):
			return true, true
		case ev.Mod != 0:
			return false, false
		case ev.Key == term.KeyArrowDown || ev.Ch == 'j' || ev.Key == term.KeyTab:
			c.focus = (c.focus + 1) % panelRows
		case ev.Key == term.KeyArrowUp || ev.Ch == 'k':
			c.focus = (c.focus + panelRows - 1) % panelRows
		case ev.Key == term.KeyEnter || ev.Key == term.KeySpace || ev.Ch == ' ':
			c.choose(c.focus, (c.value(c.focus)+1)%len(segments(c.focus)))
		case ev.Key == term.KeyArrowLeft || ev.Ch == 'h':
			c.choose(c.focus, max(0, c.value(c.focus)-1))
		case ev.Key == term.KeyArrowRight || ev.Ch == 'l':
			c.choose(c.focus, min(len(segments(c.focus))-1, c.value(c.focus)+1))
		}
		return false, true
	}
	return false, false
}

func (c *ConfigPanel) handleMouse(ev term.Event) bool {
	row, seg := c.at(ev.MouseX, ev.MouseY)
	c.hover = [2]int{-1, -1}
	if seg >= 0 {
		c.hover = [2]int{row, seg}
		term.SetPointerShape(ev, term.PointerLink)
	} else {
		term.SetPointerShape(ev, term.PointerDefault)
	}
	switch ev.Key {
	case 0:
		return seg >= 0
	case term.MouseLeft:
		if row >= 0 {
			c.focus = row
		}
		c.pressed = c.hover
		return true
	case term.MouseRelease:
		pressed := c.pressed
		c.pressed = [2]int{-1, -1}
		if pressed[1] >= 0 && pressed == c.hover {
			c.choose(pressed[0], pressed[1])
		}
		return true
	}
	return false
}

// Cursor satisfies tui.Handler.
func (c *ConfigPanel) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	return term.Coordinates{}, term.CursorStyleDefault, false
}

// Selection satisfies tui.Handler.
func (c *ConfigPanel) Selection() (string, bool) {
	return "", false
}

// Close satisfies browserapi.Handler.
func (c *ConfigPanel) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	if c.OnClose != nil {
		c.OnClose()
	}
	return nil
}
