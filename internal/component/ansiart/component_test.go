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
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/cell"
)

// readyComponent returns the component of a script that prints out, once
// its art is ready.
func readyComponent(t *testing.T, out string, background term.Attributes) component.Floating {
	t.Helper()
	ready := make(chan struct{})
	s := NewScripts(func(context.Context, string) ([]byte, error) {
		return []byte(out), nil
	}, nil, func(func()) bool {
		close(ready)
		return true
	})
	c := s.Component("art", background)
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("the art is not ready")
	}
	return c
}

func draw(c tui.Component, width, height int) [][]term.Cell {
	c.Resize(width, height)
	w := cell.NewBufferWriter(context.Background(), width, height)
	c.Draw(w)
	return w.RawCells()
}

func TestArtComponentDraw(t *testing.T) {
	for _, tc := range []struct {
		name          string
		out           string
		width, height int
		want          []string
	}{
		{
			name: "centred", out: "ab\ncd", width: 6, height: 4,
			want: []string{"      ", "  ab  ", "  cd  ", "      "},
		},
		{
			name: "odd remainders", out: "abc", width: 6, height: 2,
			want: []string{" abc  ", "      "},
		},
		{
			name: "clipped", out: "abcd\nefgh\nijkl", width: 2, height: 2,
			want: []string{"ab", "ef"},
		},
		{
			name: "wide character that does not fit", out: "a界", width: 2, height: 1,
			want: []string{"a "},
		},
		{
			name: "wide character", out: "界a", width: 3, height: 1,
			want: []string{"界 a"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := readyComponent(t, tc.out, term.Attributes{})
			assert.Equal(t, tc.want, text(draw(c, tc.width, tc.height)))
		})
	}
}

func TestArtComponentDrawsOnBackground(t *testing.T) {
	c := readyComponent(t, "\x1b[41mx\x1b[0my", term.Attributes{Bg: term.ColorNavy})
	cells := draw(c, 3, 2)
	assert.Equal(t, []string{"xy ", "   "}, text(cells))
	var bgs []term.Color
	for _, row := range cells {
		for _, c := range row {
			bgs = append(bgs, c.Bg)
		}
	}
	assert.Equal(t, []term.Color{
		term.ColorMaroon, term.ColorNavy, term.ColorNavy,
		term.ColorNavy, term.ColorNavy, term.ColorNavy,
	}, bgs)
}
