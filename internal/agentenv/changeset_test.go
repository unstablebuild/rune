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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChangesetDocument(t *testing.T) {
	s, _ := newTestStore(t)
	upd, err := NewFileChange(s, "chat", "a.go", "", []byte("x\ny\n"), []byte("x\nz\n"), ByAgent)
	require.NoError(t, err)
	add, err := NewFileChange(s, "chat", "b.go", "", nil, []byte("new\n"), ByAgent)
	require.NoError(t, err)
	mv, err := NewFileChange(s, "chat", "c.go", "d.go", []byte("same\n"), []byte("same\n"), ByAgent)
	require.NoError(t, err)
	assert.Equal(t, []string{ChangeUpdate, ChangeAdd, ChangeMove}, []string{upd.Op, add.Op, mv.Op})

	d, err := s.Put("chat", ChangesetDocument("apply_patch", []FileChange{upd, add, mv}))
	require.NoError(t, err)
	assert.Equal(t, 3, d.Items)
	assert.Len(t, d.Blobs, 4, "x/y, x/z, new and same")
	text, _, err := s.ReadBytes("chat", d.ID, 0, 0)
	require.NoError(t, err)
	assert.Contains(t, text, "diff --git a/a.go b/a.go\n# update by agent, +1 -1\n--- a/a.go\n+++ b/a.go\n")
	assert.Contains(t, text, "--- /dev/null\n+++ b/b.go\n")
	assert.Contains(t, text, "diff --git a/c.go b/d.go\n# move by agent, +0 -0\n")

	got, err := Changes(s, "chat", d.ID)
	require.NoError(t, err)
	assert.Equal(t, []FileChange{upd, add, mv}, got)
	before, err := s.Blob("chat", got[0].Before)
	require.NoError(t, err)
	assert.Equal(t, "x\ny\n", string(before))
}

func TestCompose(t *testing.T) {
	sets := [][]FileChange{
		{{Path: "a", Op: ChangeUpdate, Before: "a0", After: "a1"}, {Path: "b", Op: ChangeAdd, After: "b1"}},
		{{Path: "a", Op: ChangeMove, MoveTo: "c", Before: "a1", After: "a2"}},
		{{Path: "c", Op: ChangeUpdate, Before: "a2", After: "a3"}, {Path: "b", Op: ChangeUpdate, Error: "conflict"}},
	}
	got := Compose(sets, []string{"d1", "d2", "d3"})
	assert.Equal(t, []Net{
		{Path: "c", Origin: "a", Before: "a0", After: "a3", Docs: []string{"d1", "d2", "d3"}},
		{Path: "b", Origin: "b", Before: "", After: "b1", Docs: []string{"d1"}},
	}, got)

	// Someone changed b from b1 to b2 between the changes of d1 and d4,
	// and deleted it after d4 removed it.
	sets = append(sets, []FileChange{{Path: "b", Op: ChangeDelete, Before: "b2"}},
		[]FileChange{{Path: "b", Op: ChangeAdd, After: "b3"}})
	got = Compose(sets, []string{"d1", "d2", "d3", "d4", "d5"})
	assert.Equal(t, []Net{
		{Path: "c", Origin: "a", Before: "a0", After: "a3", Docs: []string{"d1", "d2", "d3"}},
		{Path: "b", Origin: "b", Before: "", After: "b1", Docs: []string{"d1"}, Superseded: true},
		{Path: "b", Origin: "b", Before: "b2", After: "b3", Docs: []string{"d4", "d5"}, Interrupted: true, Prior: "b1"},
	}, got)
}
