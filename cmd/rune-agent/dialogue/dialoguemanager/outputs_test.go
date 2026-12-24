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

package dialoguemanager

import (
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOutputStore(t *testing.T) {
	s := NewOutputStore(t.TempDir())
	require.NoError(t, s.Put("d/1", "call/../x", "héllo world"))

	for _, tc := range []struct {
		name          string
		offset, limit int
		want          string
	}{
		{"all", 0, 0, "héllo world"},
		{"head", 0, 3, "hé"},
		{"inside a character", 2, 4, "llo "},
		{"ending inside a character", 0, 2, "h"},
		{"tail", 7, 0, "world"},
		{"past the end", 50, 10, ""},
		{"negative offset", -3, 1, "h"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, total, err := s.Read("d/1", "call/../x", tc.offset, tc.limit)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, len("héllo world"), total)
		})
	}

	require.NoError(t, s.Put("d/1", "call/../x", "replaced"))
	got, _, err := s.Read("d/1", "call/../x", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "replaced", got)

	_, _, err = s.Read("d/1", "missing", 0, 0)
	assert.ErrorIs(t, err, fs.ErrNotExist)
	_, _, err = s.Read("other", "call/../x", 0, 0)
	assert.ErrorIs(t, err, fs.ErrNotExist, "outputs are per dialogue")
}
