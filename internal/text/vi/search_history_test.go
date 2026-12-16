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

package vi

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearchHistoryAdd(t *testing.T) {
	t.Run("repeated pattern moves to the newest slot", func(t *testing.T) {
		h := &searchHistory{}
		h.add("foo")
		h.add("bar")
		h.add("foo")
		assert.Equal(t, []string{"bar", "foo"}, h.snapshot())
	})

	t.Run("empty pattern is not recorded", func(t *testing.T) {
		h := &searchHistory{}
		h.add("")
		assert.Empty(t, h.snapshot())
	})

	t.Run("oldest entries drop past the limit", func(t *testing.T) {
		h := &searchHistory{}
		for i := range maxSearchHistory + 5 {
			h.add(fmt.Sprintf("p%d", i))
		}
		got := h.snapshot()
		require.Len(t, got, maxSearchHistory)
		assert.Equal(t, "p5", got[0])
		assert.Equal(t, fmt.Sprintf("p%d", maxSearchHistory+4), got[len(got)-1])
	})
}

func TestSearchHistoryBrowseRecall(t *testing.T) {
	type step struct {
		older    bool
		wantText string
		wantOK   bool
	}
	type tc struct {
		name    string
		history []string
		typed   string
		steps   []step
	}
	suite := []tc{
		{
			name:    "empty history has nothing older",
			history: nil,
			typed:   "f",
			steps:   []step{{older: true, wantOK: false}},
		},
		{
			name:    "down before up returns the typed text",
			history: []string{"foo"},
			typed:   "f",
			steps:   []step{{older: false, wantText: "f", wantOK: true}},
		},
		{
			name:    "up walks to the oldest entry and stops",
			history: []string{"foo", "bar", "fizz"},
			steps: []step{
				{older: true, wantText: "fizz", wantOK: true},
				{older: true, wantText: "bar", wantOK: true},
				{older: true, wantText: "foo", wantOK: true},
				{older: true, wantOK: false},
				{older: false, wantText: "bar", wantOK: true},
			},
		},
		{
			name:    "typed text filters by prefix",
			history: []string{"foo", "bar", "fizz"},
			typed:   "f",
			steps: []step{
				{older: true, wantText: "fizz", wantOK: true},
				{older: true, wantText: "foo", wantOK: true},
				{older: false, wantText: "fizz", wantOK: true},
				{older: false, wantText: "f", wantOK: true},
			},
		},
	}
	for _, tcase := range suite {
		t.Run(tcase.name, func(t *testing.T) {
			h := &searchHistory{}
			for _, e := range tcase.history {
				h.add(e)
			}
			var b searchHistoryBrowse
			for i, s := range tcase.steps {
				text, ok := b.recall(h, tcase.typed, s.older)
				assert.Equal(t, s.wantOK, ok, "step %d", i)
				if s.wantOK {
					assert.Equal(t, s.wantText, text, "step %d", i)
				}
			}
		})
	}

	t.Run("snapshot ignores entries added while browsing", func(t *testing.T) {
		h := &searchHistory{}
		h.add("foo")
		var b searchHistoryBrowse
		text, ok := b.recall(h, "", true)
		require.True(t, ok)
		require.Equal(t, "foo", text)
		h.add("bar")
		_, ok = b.recall(h, "", true)
		assert.False(t, ok)
	})
}
