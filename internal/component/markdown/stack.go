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
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
)

// placedBlock is a block inside a list item or a quote. Its position is
// relative to the list or quote that draws it.
type placedBlock struct {
	block
	x, y, width, height int
}

// blockStack is the blocks inside a list or a quote, from top to bottom.
type blockStack []placedBlock

// place adds blocks from row y down in the column at x, gap blank rows
// apart, and returns the row below the last one. It leaves out the blank
// row every block ends with: that spaces top-level blocks, and lists and
// quotes space their own.
func (s *blockStack) place(blocks []block, x, y, width, gap int) int {
	for i, blk := range blocks {
		if i > 0 {
			y += gap
		}
		height := max(blk.Height(width)-1, 0)
		*s = append(*s, placedBlock{block: blk, x: x, y: y, width: width, height: height})
		y += height
	}
	return y
}

func (s blockStack) resize() {
	for _, p := range s {
		p.Resize(p.width, p.height)
	}
}

func (s blockStack) draw(w term.Writer) {
	for _, p := range s {
		p.Draw(&component.VirtualWriter{
			Writer: w,
			Offset: term.Coordinates{X: p.x, Y: p.y},
			Width:  p.width,
			Height: p.height,
		})
	}
}

func (s blockStack) spanAt(x, y int) (text, url string, ok bool) {
	if p, ok := s.at(x, y); ok {
		return p.SpanAt(x-p.x, y-p.y)
	}
	return
}

func (s blockStack) charAt(x, y int) (rune, bool) {
	if p, ok := s.at(x, y); ok {
		return p.CharAt(x-p.x, y-p.y)
	}
	return 0, false
}

func (s blockStack) at(x, y int) (placedBlock, bool) {
	for _, p := range s {
		if y >= p.y && y < p.y+p.height && x >= p.x && x < p.x+p.width {
			return p, true
		}
	}
	return placedBlock{}, false
}

// stackDimensions returns the ideal size of blocks placed gap rows apart,
// without the blank row the last one ends with.
func stackDimensions(blocks []block, gap int) (width, height int) {
	for i, blk := range blocks {
		if i > 0 {
			height += gap
		}
		w, h := blk.Dimensions()
		width = max(width, w)
		height += max(h-1, 0)
	}
	return width, height
}

// eachCodeBlock calls fn with every code block in blk, itself included,
// and its position given that blk is at (x, y). Code blocks inside lists
// and quotes are only found once those have been resized.
func eachCodeBlock(blk block, x, y int, fn func(cb *codeBlock, x, y int)) {
	var inside blockStack
	switch b := blk.(type) {
	case *codeBlock:
		fn(b, x, y)
	case *listBlock:
		inside = b.placed
	case *blockquoteBlock:
		inside = b.placed
	}
	for _, p := range inside {
		eachCodeBlock(p.block, x+p.x, y+p.y, fn)
	}
}

// closeBlocks cancels the highlighting of the code blocks in blocks and
// closes their images, at any depth.
func closeBlocks(blocks []block) {
	for _, blk := range blocks {
		switch b := blk.(type) {
		case *codeBlock:
			b.close()
		case *imageBlock:
			b.close()
		case *listBlock:
			for _, item := range b.items {
				closeBlocks(item.blocks)
			}
		case *blockquoteBlock:
			closeBlocks(b.blocks)
		}
	}
}
