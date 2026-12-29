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
	"slices"
	"strings"
	"sync"
)

// maxSearchHistory is the number of search patterns a searchHistory keeps.
const maxSearchHistory = 100

// sharedSearchHistory is the default history. Every vi editor uses it, so
// a pattern searched in one buffer can be recalled in another, as in Vim.
var sharedSearchHistory = &searchHistory{}

// searchHistory holds the patterns submitted with `/` and `?`, oldest first.
type searchHistory struct {
	mu      sync.Mutex
	entries []string
}

// add records pattern as the newest entry. A pattern that is already in
// the history moves to the newest slot instead of being stored twice.
func (h *searchHistory) add(pattern string) {
	if pattern == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries = slices.DeleteFunc(h.entries, func(e string) bool { return e == pattern })
	h.entries = append(h.entries, pattern)
	if extra := len(h.entries) - maxSearchHistory; extra > 0 {
		h.entries = slices.Delete(h.entries, 0, extra)
	}
}

// snapshot returns a copy of the entries, oldest first.
func (h *searchHistory) snapshot() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.entries)
}

// searchHistoryBrowse is the state of Up/Down recall in one search prompt.
// The zero value means the user is not browsing.
type searchHistoryBrowse struct {
	active  bool
	entries []string // history snapshot taken when browsing started
	idx     int      // shown entry; len(entries) means the typed text
	typed   string   // text typed before browsing, used as the prefix filter
}

// recall returns the text the prompt shows after one Up (older) or Down
// step, like Vim's command line: only entries that start with the text
// typed before browsing count, and stepping past the newest entry returns
// that typed text. current is the prompt text when browsing starts. ok is
// false when there is nothing older to show.
func (b *searchHistoryBrowse) recall(h *searchHistory, current string, older bool) (text string, ok bool) {
	if !b.active {
		*b = searchHistoryBrowse{active: true, entries: h.snapshot(), typed: current}
		b.idx = len(b.entries)
	}
	step := 1
	if older {
		step = -1
	}
	for i := b.idx + step; i >= 0; i += step {
		if i >= len(b.entries) {
			b.idx = len(b.entries)
			return b.typed, true
		}
		if strings.HasPrefix(b.entries[i], b.typed) {
			b.idx = i
			return b.entries[i], true
		}
	}
	return "", false
}
