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

package memory

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
)

func TestRecallLog(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	entries := []RecallEntry{
		{DialogueID: "d2", At: t0.Add(2 * time.Hour), Task: "third", Memories: []string{"c"}},
		{DialogueID: "d1", At: t0, Task: "first", Memories: []string{"a", "b"}},
		{DialogueID: "d1", At: t0.Add(time.Hour), Task: "second", Memories: []string{"b"}},
	}
	newLog := func(t *testing.T) *RecallLog {
		t.Helper()
		log, err := NewRecallLog(storagestub.NewInMemoryService())
		require.NoError(t, err)
		for _, e := range entries {
			require.NoError(t, log.Append(ctx, e))
		}
		return log
	}
	tasks := func(t *testing.T, log *RecallLog, since time.Time) string {
		t.Helper()
		got, err := log.Since(ctx, since)
		require.NoError(t, err)
		var out []string
		for _, e := range got {
			out = append(out, e.Task)
		}
		return strings.Join(out, ",")
	}

	t.Run("Since returns the entries at or after a time, oldest first", func(t *testing.T) {
		log := newLog(t)

		assert.Equal(t, "first,second,third", tasks(t, log, time.Time{}))
		assert.Equal(t, "second,third", tasks(t, log, t0.Add(time.Hour)))
		assert.Empty(t, tasks(t, log, t0.Add(3*time.Hour)))
	})

	t.Run("an entry keeps its dialogue, time and memories", func(t *testing.T) {
		got, err := newLog(t).Since(ctx, t0)
		require.NoError(t, err)
		require.NotEmpty(t, got)
		assert.Equal(t, "d1", got[0].DialogueID)
		assert.True(t, t0.Equal(got[0].At))
		assert.Equal(t, []string{"a", "b"}, got[0].Memories)
	})

	t.Run("Prune deletes the entries before a time", func(t *testing.T) {
		log := newLog(t)

		require.NoError(t, log.Prune(ctx, t0.Add(time.Hour)))

		assert.Equal(t, "second,third", tasks(t, log, time.Time{}))
	})

	t.Run("Append cuts the task to 2,000 runes", func(t *testing.T) {
		log, err := NewRecallLog(storagestub.NewInMemoryService())
		require.NoError(t, err)

		require.NoError(t, log.Append(ctx, RecallEntry{DialogueID: "d", At: t0, Task: strings.Repeat("é", 2500)}))

		got, err := log.Since(ctx, time.Time{})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, strings.Repeat("é", 2000), got[0].Task)
	})

	t.Run("the log is apart from the rest of storage", func(t *testing.T) {
		db := storagestub.NewInMemoryService()
		require.NoError(t, db.Set(ctx, "other", map[string]any{"Task": "not a recall"}))
		log, err := NewRecallLog(db)
		require.NoError(t, err)

		assert.Empty(t, tasks(t, log, time.Time{}))
	})
}
