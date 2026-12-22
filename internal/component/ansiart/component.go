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

package ansiart

import (
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
)

// artComponent draws the art of script in the middle of its area, on
// background.
type artComponent struct {
	scripts       *Scripts
	script        string
	background    term.Attributes
	width, height int
}

var _ component.Floating = (*artComponent)(nil)

// Resize satisfies tui.Component.
func (c *artComponent) Resize(width, height int) {
	c.width, c.height = max(0, width), max(0, height)
}

// Dimensions satisfies component.Floating. It is the size of the art,
// zero until the art is ready.
func (c *artComponent) Dimensions() (int, int) {
	return size(c.scripts.art(c.script))
}

// Draw satisfies tui.Component. It clips the art that does not fit,
// keeping its top left.
func (c *artComponent) Draw(w term.Writer) {
	if c.background != (term.Attributes{}) {
		bg := term.NewCell(' ', 1, c.background)
		for y := range c.height {
			for x := range c.width {
				w.SetCell(term.Coordinates{X: x, Y: y}, bg)
			}
		}
	}
	art := c.scripts.art(c.script)
	artWidth, artHeight := size(art)
	left := max(0, (c.width-artWidth)/2)
	top := max(0, (c.height-artHeight)/2)
	for y, row := range art[:min(len(art), c.height-top)] {
		x := left
		for _, cell := range row {
			if x+width(cell) > c.width {
				break
			}
			if cell.Bg == term.ColorDefault {
				cell.Bg = c.background.Bg
			}
			w.SetCell(term.Coordinates{X: x, Y: top + y}, cell)
			x += width(cell)
		}
	}
}

// size returns the columns and rows art takes on the screen.
func size(art [][]term.Cell) (int, int) {
	cols := 0
	for _, row := range art {
		n := 0
		for _, c := range row {
			n += width(c)
		}
		cols = max(cols, n)
	}
	return cols, len(art)
}
