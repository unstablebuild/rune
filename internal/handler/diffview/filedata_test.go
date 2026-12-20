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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/ide/vctrl"
)

func TestWordDiff(t *testing.T) {
	tests := []struct {
		name     string
		a, b     string
		max      int
		old, new []RuneRange
	}{
		{
			name: "changed word",
			a:    "return foo(bar)", b: "return foo(baz)", max: 100,
			old: []RuneRange{{From: 13, To: 14}}, new: []RuneRange{{From: 13, To: 14}},
		},
		{
			name: "insertion only",
			a:    "f(a)", b: "f(a, b)", max: 100,
			new: []RuneRange{{From: 3, To: 6}},
		},
		{
			name: "multibyte runes count once",
			a:    "héllo wörld", b: "héllo wårld", max: 100,
			old: []RuneRange{{From: 7, To: 8}}, new: []RuneRange{{From: 7, To: 8}},
		},
		{name: "too different", a: "abcdef", b: "uvwxyz", max: 100},
		{name: "too long", a: "return foo(bar)", b: "return foo(baz)", max: 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			old, new := wordDiff(tc.a, tc.b, tc.max)
			assert.Equal(t, tc.old, old)
			assert.Equal(t, tc.new, new)
		})
	}
}

func TestFileDataEmphasis(t *testing.T) {
	c := vctrl.FileChange{OldPath: "a", NewPath: "a"}
	d := NewFileData(c, vctrl.FileDiff{Hunks: []vctrl.Hunk{
		{OrigStartLine: 2, OrigLines: 1, NewStartLine: 2, NewLines: 2},
	}}, []byte("x\nfoo(bar)\ny\n"), []byte("x\nfoo(baz)\nnew\ny\n"), 100)

	assert.Equal(t, []RuneRange{{From: 6, To: 7}}, d.emphasis(SideOld, 1))
	assert.Equal(t, []RuneRange{{From: 6, To: 7}}, d.emphasis(SideNew, 1))
	assert.Nil(t, d.emphasis(SideNew, 2), "an unpaired addition has no emphasis")
	assert.Nil(t, d.emphasis(SideOld, 0), "a context line has no emphasis")
}

func TestFileDataStripsCarriageReturns(t *testing.T) {
	d := NewFileData(vctrl.FileChange{NewPath: "a"}, vctrl.FileDiff{Hunks: []vctrl.Hunk{
		{NewStartLine: 1, NewLines: 2},
	}}, nil, []byte("a\r\nb\r\n"), 0)
	assert.Equal(t, []string{"a", "b"}, d.New)
}

func TestSyntaxSpans(t *testing.T) {
	kw := term.Attributes{Fg: term.ColorRed}
	str := term.Attributes{Fg: term.ColorGreen}
	got := SyntaxSpans([]string{"func f() {", "  `multi", "line`", "}"}, []textapi.Location{
		{From: term.Coordinates{X: 0, Y: 0}, To: term.Coordinates{X: 4, Y: 0}, Attr: kw},
		{From: term.Coordinates{X: 2, Y: 1}, To: term.Coordinates{X: 5, Y: 2}, Attr: str},
		{From: term.Coordinates{X: 0, Y: 9}, To: term.Coordinates{X: 1, Y: 9}, Attr: kw},
	})
	assert.Equal(t, [][]Span{
		{{RuneRange: RuneRange{From: 0, To: 4}, Attr: kw}},
		{{RuneRange: RuneRange{From: 2, To: 8}, Attr: str}},
		{{RuneRange: RuneRange{From: 0, To: 5}, Attr: str}},
		nil,
	}, got)
}
