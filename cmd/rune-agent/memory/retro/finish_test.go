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

package retro

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
)

func TestFinish(t *testing.T) {
	ctx := context.Background()
	const commit = "git -c user.name=rune-agent -c user.email=rune-agent@localhost -c commit.gpgsign=false " +
		"commit --allow-empty -q -m retrospective: 2026-05-08"

	t.Run("commits the retrospective and records it", func(t *testing.T) {
		exec := &scriptedExec{out: map[string][]string{
			"git rev-parse --verify -q HEAD": {"before1\n", "after1\n"},
			"git diff --stat before1 after1": {" bug_a.go | 2 +-\n 1 file changed\n"},
		}}
		storage := storagestub.NewInMemoryService()
		tool := &finishTool{exec: exec, storage: storage, dataPath: "/memory", now: func() time.Time { return briefNow }}

		res := tool.Execute(ctx, "{}")
		require.False(t, res.IsError, res.Content)
		assert.Equal(t, "Committed the retrospective:\n\n bug_a.go | 2 +-\n 1 file changed", res.Content)
		assert.Equal(t, []string{commit}, exec.ran("git -c"))
		state, err := LoadState(ctx, storage)
		require.NoError(t, err)
		assert.Equal(t, "after1", state.LastCommit)
		assert.True(t, briefNow.Equal(state.LastAt))
	})

	t.Run("says when no memory changed", func(t *testing.T) {
		exec := &scriptedExec{out: map[string][]string{
			"git rev-parse --verify -q HEAD": {"before1\n", "after1\n"},
		}}
		tool := &finishTool{exec: exec, storage: storagestub.NewInMemoryService(), dataPath: "/memory",
			now: func() time.Time { return briefNow }}

		res := tool.Execute(ctx, "{}")
		require.False(t, res.IsError, res.Content)
		assert.Equal(t, "Committed the retrospective. No memory changed.", res.Content)
	})

	t.Run("returns failing tests and commits nothing", func(t *testing.T) {
		exec := &scriptedExec{
			out:  map[string][]string{"go test ./...": {"--- FAIL: TestBugA\n"}},
			fail: map[string]error{"go test ./...": errors.New("exit status 1")},
		}
		storage := storagestub.NewInMemoryService()
		tool := &finishTool{exec: exec, storage: storage, dataPath: "/memory", now: func() time.Time { return briefNow }}

		res := tool.Execute(ctx, "{}")
		assert.True(t, res.IsError)
		assert.Contains(t, res.Content, "--- FAIL: TestBugA")
		assert.Empty(t, exec.ran("git"))
		state, err := LoadState(ctx, storage)
		require.NoError(t, err)
		assert.Equal(t, State{}, state)
	})
}
