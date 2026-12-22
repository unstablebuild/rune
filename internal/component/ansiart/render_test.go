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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
)

// text returns the characters of art, a row per line.
func text(art [][]term.Cell) []string {
	var ret []string
	for _, row := range art {
		var b strings.Builder
		for _, c := range row {
			if c.Ch == 0 {
				c.Ch = ' '
			}
			b.WriteRune(c.Ch)
		}
		ret = append(ret, b.String())
	}
	return ret
}

func TestRender(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want []string
	}{
		{name: "empty", data: "", want: nil},
		{name: "blank", data: "  \n\t\n   \n", want: nil},
		{name: "line feeds start lines", data: "ab\ncd", want: []string{"ab", "cd"}},
		{name: "trailing line feed keeps the first row", data: "ab\ncd\n", want: []string{"ab", "cd"}},
		{name: "carriage return and line feed", data: "ab\r\ncd\r\n", want: []string{"ab", "cd"}},
		{name: "carriage return overwrites", data: "abc\rX", want: []string{"Xbc"}},
		{name: "blank rows and columns around", data: "\n\n   ab  \n    cd\n\n", want: []string{"ab ", " cd"}},
		{name: "empty line inside the art", data: "    ab\n\n    cd", want: []string{"ab", "", "cd"}},
		{name: "cursor position", data: "\x1b[2;3Hx\x1b[1;1Hy", want: []string{"y  ", "  x"}},
		{name: "tab stop", data: "a\tb", want: []string{"a       b"}},
		{name: "wide characters", data: "界界\n a", want: []string{"界界", " a"}},
		{name: "colours alone are not art", data: "\x1b[31m  \x1b[0m\nx", want: []string{"x"}},
		{name: "long lines are cut", data: strings.Repeat("x", MaxSize+10) + "\ny", want: []string{strings.Repeat("x", MaxSize), "y"}},
		{name: "long output loses its first lines", data: "a\n" + strings.Repeat("\n", MaxSize) + "b", want: []string{"b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			art, err := Render([]byte(tc.data))
			require.NoError(t, err)
			assert.Equal(t, tc.want, text(art))
		})
	}
}

func TestRenderKeepsAttributes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		data   string
		want   []string
		fg, bg term.Color
		attrs  term.AttrMask
	}{
		{
			name: "palette colour", data: "\x1b[0;31m▐\x1b[0m",
			want: []string{"▐"}, fg: term.ColorMaroon, bg: term.ColorDefault,
		},
		{
			name: "256 colours", data: "\x1b[38;5;196;48;5;21m█\x1b[0m",
			want: []string{"█"}, fg: term.PaletteColor(196), bg: term.PaletteColor(21),
		},
		{
			name: "rgb colours", data: "\x1b[38;2;1;2;3;48;2;4;5;6m█\x1b[0m",
			want: []string{"█"}, fg: term.NewRGBColor(1, 2, 3), bg: term.NewRGBColor(4, 5, 6),
		},
		{
			name: "space with a background", data: "\x1b[44m \x1b[0m",
			want: []string{" "}, fg: term.ColorDefault, bg: term.ColorNavy,
		},
		{
			name: "space with an attribute", data: "\x1b[7m \x1b[0m",
			want: []string{" "}, fg: term.ColorDefault, bg: term.ColorDefault, attrs: term.AttrReverse,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			art, err := Render([]byte(tc.data))
			require.NoError(t, err)
			require.Equal(t, tc.want, text(art))
			c := art[0][0]
			assert.Equal(t, tc.fg, c.Fg)
			assert.Equal(t, tc.bg, c.Bg)
			assert.Equal(t, tc.attrs, c.Attrs)
		})
	}
}
