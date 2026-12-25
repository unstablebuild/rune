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
	"fmt"
	"sync"

	"unstable.build/rune/internal/handler/locationsearch"
)

// results is what one search found so far: the picker's entries, where
// each points and what is known about it. The search writes it and the
// picker reads it as it draws.
type results struct {
	mu sync.Mutex
	// status describes the search, and failed says that it failed.
	status  string
	failed  bool
	entries map[string]result
}

// result is where an entry points and what the picker says about it.
type result struct {
	// location is the entry's `path:line[:col]`.
	location string
	// ann describes the entry; an empty Status is the search's.
	ann locationsearch.Annotation
}

func newResults(query string) *results {
	return &results{status: fmt.Sprintf("Searching for “%s”…", query), entries: map[string]result{}}
}

// add records res and returns its entry: entry, numbered when another
// result already has it.
func (r *results) add(entry string, res result) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	unique := entry
	for n := 2; ; n++ {
		if _, dup := r.entries[unique]; !dup {
			break
		}
		unique = fmt.Sprintf("%s (%d)", entry, n)
	}
	r.entries[unique] = res
	return unique
}

// setStatus describes the search while it runs.
func (r *results) setStatus(status string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = status
}

// finish describes the search once it is over, and whether it failed.
func (r *results) finish(status string, failed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status, r.failed = status, failed
}

// locate implements locationsearch.Config.Locate.
func (r *results) locate(entry string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[entry].location
}

// annotate implements locationsearch.Config.Annotate.
func (r *results) annotate(entry string) locationsearch.Annotation {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.entries[entry].ann
	if a.Status == "" {
		a.Status, a.Error = r.status, r.failed
	}
	return a
}
