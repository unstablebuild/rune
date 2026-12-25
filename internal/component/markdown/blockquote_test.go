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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/component/comptest"
	"github.com/unstablebuild/rune-go-sdk/term"
)

func TestBlockquoteDraw(t *testing.T) {
	tests := []struct {
		name          string
		src           string
		width, height int
		want          string
	}{
		{
			name:  "paragraphs draw on consecutive rows",
			src:   "> a\n>\n> b\n\nafter",
			width: 12, height: 5,
			want: `
|│ a         |
|│ b         |
|            |
|after       |
|            |`,
		},
		{
			name:  "a list draws between the paragraphs around it",
			src:   "> intro\n> - one\n> - two\n>\n> outro",
			width: 12, height: 5,
			want: `
|│ intro     |
|│ • one     |
|│ • two     |
|│ outro     |
|            |`,
		},
		{
			name:  "a heading that starts the quote has no blank row above it",
			src:   "> ## Plan\n> do:\n> ```\n> ls\n> ```",
			width: 12, height: 4,
			want: `
|│ ## Plan   |
|│ do:       |
|│ ls        |
|            |`,
		},
		{
			name:  "the border runs along the blank row above a heading",
			src:   "> a\n> ## B",
			width: 12, height: 4,
			want: `
|│ a         |
|│           |
|│ ## B      |
|            |`,
		},
		{
			name:  "text after a nested quote stays after it",
			src:   "> > in\n>\n> out\n\nafter",
			width: 12, height: 5,
			want: `
|│ │ in      |
|│ out       |
|            |
|after       |
|            |`,
		},
		{
			name:  "a quote in a list in a quote",
			src:   "> - a\n>   > b",
			width: 12, height: 3,
			want: `
|│ • a       |
|│   │ b     |
|            |`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			md, err := New(tt.src)
			require.NoError(t, err)
			md.Resize(tt.width, tt.height)
			w := framedScreen{term.NewStringWriter(tt.width, tt.height)}
			comptest.TestComponent(t, md, w, []comptest.TestCase{{Expected: tt.want}})
		})
	}
}

func TestBlockquoteStylesItsBlocks(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Blockquote = term.Attributes{Fg: term.ColorOlive, Bg: term.ColorNavy}
	md, err := NewWithConfig("> a\n> - b\n>\n> > c\n\nd", cfg)
	require.NoError(t, err)
	md.Resize(8, 6)
	w := term.NewStringWriter(8, 6)
	require.NoError(t, w.Clear(term.Attributes{}))
	md.Draw(w)

	quoted := map[rune]bool{'a': true, 'b': true, 'c': true, 'd': false}
	for _, cell := range w.Cells() {
		want, ok := quoted[cell.Ch]
		if !ok {
			continue
		}
		delete(quoted, cell.Ch)
		if want {
			assert.Equal(t, cfg.Blockquote, cell.Attributes(), "%c", cell.Ch)
		} else {
			assert.Equal(t, cfg.Paragraph, cell.Attributes(), "%c", cell.Ch)
		}
	}
	assert.Empty(t, quoted, "text that was not drawn")
}
