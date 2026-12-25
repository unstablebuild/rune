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

package markdown

import (
	"slices"
	"strconv"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/component"
)

type listItem struct {
	isTask  bool
	checked bool
	// blocks is everything in the item in document order, usually
	// starting with the paragraph next to the marker. It is empty for an
	// item that is only a marker.
	blocks []block
}

type listBlock struct {
	ordered bool
	start   int
	items   []listItem
	// loose marks a list whose source separates items, or the blocks
	// inside one, with blank lines; CommonMark renders the text of those
	// items as paragraphs, so all of them get a blank line between them.
	loose bool
	cfg   *Config

	// The layout for the width of the last Resize call. rows holds the
	// row of each item's marker.
	w, height int
	rows      []int
	placed    blockStack
}

var _ block = (*listBlock)(nil)

func newListBlock(
	ordered bool, start int, items []listItem, cfg *Config,
) *listBlock {
	return &listBlock{
		ordered: ordered,
		start:   start,
		items:   items,
		cfg:     cfg,
	}
}

func (l *listBlock) Height(width int) int {
	_, _, height := l.layout(width)
	return height
}

func (l *listBlock) Resize(width, _ int) {
	l.w = width
	l.rows, l.placed, l.height = l.layout(width)
	l.placed.resize()
}

func (l *listBlock) Draw(w term.Writer) {
	if l.cfg.Paragraph.Bg != term.ColorDefault {
		bgAttr := term.Attributes{Bg: l.cfg.Paragraph.Bg}
		for y := range l.height - 1 {
			for x := range l.w {
				w.UnionAttributes(term.Coordinates{X: x, Y: y}, bgAttr)
			}
		}
	}
	for i, y := range l.rows {
		component.WriteText(w, 0, y, l.w, l.marker(i, l.items[i]), l.cfg.Paragraph)
	}
	l.placed.draw(w)
}

func (l *listBlock) Dimensions() (width, height int) {
	itemIndent := l.itemIndent()
	for i, item := range l.items {
		if i > 0 {
			height += l.gap()
		}
		w, h := stackDimensions(item.blocks, l.gap())
		width = max(width, itemIndent+w)
		height += max(h, 1)
	}
	return width, height + 1
}

func (l *listBlock) SpanAt(x, y int) (text, url string, ok bool) {
	return l.placed.spanAt(x, y)
}

func (l *listBlock) CharAt(x, y int) (rune, bool) {
	if i := slices.Index(l.rows, y); i >= 0 {
		itemIndent := l.itemIndent()
		if x >= 0 && x < itemIndent {
			bullet := textRun{{text: l.bullet(i, l.items[i], itemIndent)}}
			return charAtInLine(bullet, x)
		}
	}
	return l.placed.charAt(x, y)
}

// layout places the items at width and returns the row of each item's
// marker, the blocks of all items and the height of the list. A list too
// narrow to show any text has no height and places nothing.
func (l *listBlock) layout(width int) (rows []int, placed blockStack, height int) {
	itemIndent := l.itemIndent()
	if width <= itemIndent {
		return nil, nil, 0
	}
	y := 0
	for i, item := range l.items {
		if i > 0 {
			y += l.gap()
		}
		rows = append(rows, y)
		bottom := placed.place(item.blocks, itemIndent, y, width-itemIndent, l.gap())
		y = max(bottom, y+1)
	}
	return rows, placed, y + 1
}

// gap reports the blank rows between items and between the blocks inside
// an item.
func (l *listBlock) gap() int {
	if l.loose {
		return 1
	}
	return 0
}

func (l *listBlock) marker(index int, item listItem) string {
	switch {
	case item.isTask && item.checked:
		return string(l.cfg.TaskListChecked)
	case item.isTask:
		return string(l.cfg.TaskListUnchecked)
	case l.ordered:
		return strconv.Itoa(l.start+index) + "."
	}
	return string(l.cfg.ListBullet)
}

// itemIndent is the column every item's text starts at: one blank past
// the widest marker the list draws. Markers differ in width within a
// list, "9." against "10." or a checkbox against a number, and every
// item's text has to line up.
func (l *listBlock) itemIndent() int {
	var indent int
	for i, item := range l.items {
		indent = max(indent, textWidth(l.marker(i, item))+1)
	}
	return indent
}

// bullet is the item's marker padded with blanks up to the item column,
// the cells drawn in front of the item's first row of text.
func (l *listBlock) bullet(index int, item listItem, itemIndent int) string {
	m := l.marker(index, item)
	return m + strings.Repeat(" ", max(itemIndent-textWidth(m), 0))
}
