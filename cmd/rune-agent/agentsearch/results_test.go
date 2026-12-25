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

package agentsearch

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"unstable.build/rune/internal/handler/locationsearch"
)

func TestResults(t *testing.T) {
	r := newResults("flicker")
	assert.Equal(t, locationsearch.Annotation{Status: "Searching for “flicker”…"}, r.annotate(""))

	first := r.add("Fix the scrollbar · flicker", result{location: "/t/a.md:9:1", ann: locationsearch.Annotation{First: 9}})
	second := r.add("Fix the scrollbar · flicker", result{location: "/t/b.md:9:1", ann: locationsearch.Annotation{Status: "score 1.00"}})
	assert.Equal(t, "Fix the scrollbar · flicker", first)
	assert.Equal(t, "Fix the scrollbar · flicker (2)", second, "entries are unique")
	assert.Equal(t, "/t/a.md:9:1", r.locate(first))
	assert.Equal(t, "/t/b.md:9:1", r.locate(second))
	assert.Empty(t, r.locate("unknown"))

	r.finish("Search failed: boom", true)
	assert.Equal(t, locationsearch.Annotation{Status: "Search failed: boom", Error: true, First: 9}, r.annotate(first),
		"an entry without a status of its own shows the search's")
	assert.Equal(t, locationsearch.Annotation{Status: "score 1.00"}, r.annotate(second))
}
