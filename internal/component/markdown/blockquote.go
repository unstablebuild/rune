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
	"github.com/unstablebuild/rune-go-sdk/term"
)

const blockquoteIndent = 2

type blockquoteBlock struct {
	blocks []block // in document order
	cfg    *Config

	// The layout for the width of the last Resize call.
	w, height int
	placed    blockStack
}

var _ block = (*blockquoteBlock)(nil)

func newBlockquoteBlock(blocks []block, cfg *Config) *blockquoteBlock {
	return &blockquoteBlock{blocks: blocks, cfg: cfg}
}

// quotedConfig returns cfg with Blockquote applied to the styles of text,
// for the blocks inside a quote.
func quotedConfig(cfg *Config) *Config {
	quoted := *cfg
	for _, attr := range []*term.Attributes{
		&quoted.Paragraph, &quoted.Bold, &quoted.Italic,
		&quoted.Strikethrough, &quoted.InlineCode, &quoted.Link,
	} {
		*attr = term.AttributesUnion(*attr, cfg.Blockquote)
	}
	return &quoted
}

func (b *blockquoteBlock) Height(width int) int {
	_, height := b.layout(width)
	return height
}

func (b *blockquoteBlock) Resize(width, _ int) {
	b.w = width
	b.placed, b.height = b.layout(width)
	b.placed.resize()
}

func (b *blockquoteBlock) Draw(w term.Writer) {
	border := term.NewCell(b.cfg.BlockquoteBorder, 1, b.cfg.Blockquote)
	bgAttr := term.Attributes{Bg: b.cfg.Blockquote.Bg}
	for y := range b.height - 1 {
		if bgAttr.Bg != term.ColorDefault {
			for x := range b.w {
				w.UnionAttributes(term.Coordinates{X: x, Y: y}, bgAttr)
			}
		}
		w.SetCell(term.Coordinates{X: 0, Y: y}, border)
	}
	b.placed.draw(w)
}

func (b *blockquoteBlock) Dimensions() (width, height int) {
	width, height = stackDimensions(b.blocks, 0)
	return blockquoteIndent + width, height + 1
}

func (b *blockquoteBlock) SpanAt(x, y int) (text, url string, ok bool) {
	return b.placed.spanAt(x, y)
}

func (b *blockquoteBlock) CharAt(x, y int) (rune, bool) {
	if x == 0 && y >= 0 && y < b.height-1 {
		return b.cfg.BlockquoteBorder, true
	}
	return b.placed.charAt(x, y)
}

// layout places the blocks at width and returns them with the height of
// the quote. A quote too narrow to show any text has no height and places
// nothing.
func (b *blockquoteBlock) layout(width int) (placed blockStack, height int) {
	if width <= blockquoteIndent {
		return nil, 0
	}
	bottom := placed.place(b.blocks, blockquoteIndent, 0, width-blockquoteIndent, 0)
	return placed, bottom + 1
}
