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

package agentenv

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func lines(s string) []string { return SplitLines(s) }

func TestLineDiff(t *testing.T) {
	tests := []struct {
		name    string
		a, b    string
		context int
		want    string
	}{
		{
			name: "one change in the middle",
			a:    "1\n2\n3\n4\n5\n6\n7\n",
			b:    "1\n2\n3\nfour\n5\n6\n7\n",
			want: "--- a\n+++ b\n@@ -2,5 +2,5 @@\n 2\n 3\n-4\n+four\n 5\n 6\n",
		},
		{
			name: "changes far apart make two hunks",
			a:    "a\n1\n2\n3\n4\n5\n6\n7\n8\nb\n",
			b:    "A\n1\n2\n3\n4\n5\n6\n7\n8\nB\n",
			want: "--- a\n+++ b\n@@ -1,3 +1,3 @@\n-a\n+A\n 1\n 2\n@@ -8,3 +8,3 @@\n 7\n 8\n-b\n+B\n",
		},
		{
			name: "an added file",
			a:    "",
			b:    "x\ny\n",
			want: "--- a\n+++ b\n@@ -0,0 +1,2 @@\n+x\n+y\n",
		},
		{name: "no change", a: "same\n", b: "same\n", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tt.context
			if ctx == 0 {
				ctx = 2
			}
			got := Unified("a", "b", LineDiff(lines(tt.a), lines(tt.b), ctx))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestApplyHunks(t *testing.T) {
	before := lines("a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\n")
	after := lines("a\nB\nc\nd\ne\nf\ng\nh\ni\nj\nK\nl\n")
	hunks := LineDiff(before, after, 1)
	inverse := []Hunk{hunks[0].Invert(), hunks[1].Invert()}
	tests := []struct {
		name          string
		cur           []string
		want          []string
		wantApplied   []int
		wantConflicts []int
	}{
		{
			name:        "unchanged file reverts whole",
			cur:         after,
			want:        before,
			wantApplied: []int{0, 1},
		},
		{
			name:        "lines added above shift the hunks",
			cur:         append([]string{"new"}, after...),
			want:        append([]string{"new"}, before...),
			wantApplied: []int{0, 1},
		},
		{
			name:          "a hunk edited since conflicts and the other reverts",
			cur:           lines("a\nB!\nc\nd\ne\nf\ng\nh\ni\nj\nK\nl\n"),
			want:          lines("a\nB!\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\n"),
			wantApplied:   []int{1},
			wantConflicts: []int{0},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, applied, conflicts := ApplyHunks(tt.cur, inverse, 3)
			assert.Equal(t, strings.Join(tt.want, "\n"), strings.Join(got, "\n"))
			assert.Equal(t, tt.wantApplied, applied)
			assert.Equal(t, tt.wantConflicts, conflicts)
		})
	}
}

func TestHunkSides(t *testing.T) {
	h := LineDiff(lines("x\ny\n"), lines("x\nz\n"), 1)[0]
	assert.Equal(t, []string{"x", "y"}, h.Old())
	assert.Equal(t, []string{"x", "z"}, h.New())
	inv := h.Invert()
	assert.Equal(t, h.New(), inv.Old())
	added, removed := Stats([]Hunk{h})
	assert.Equal(t, 1, added)
	assert.Equal(t, 1, removed)
}
