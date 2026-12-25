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

package agentools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"unstable.build/rune/cmd/rune-agent/memory"
)

func TestRemember(t *testing.T) {
	t.Parallel()
	memoryDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(memoryDir, "go.mod"), []byte("module memories\n"), 0o644))
	writeMemory(t, memoryDir, "CommitStyle", "commit-style", `return FetchDialogue(ctx, "d1")`,
		"func (CommitStyle) userPreference() {}", "func (CommitStyle) Confidence() Confidence { return Certain }")
	writeMemory(t, memoryDir, "ScrollFlicker", "scroll-flicker", `return FetchClaudeDialogue(ctx, "proj/sess")`,
		"func (ScrollFlicker) bugFix() {}")
	writeMemory(t, memoryDir, "PlanStore", "plan-store", `return Dialogue{}, nil`)
	require.NoError(t, os.WriteFile(filepath.Join(memoryDir, "broken.go"), []byte("package main\nfunc ("), 0o644))
	hit := func(name string, keywordRank int, z float64) searchapi.SemanticResult {
		return searchapi.SemanticResult{Path: name, Segment: "memory", KeywordRank: keywordRank, Z: z}
	}
	const (
		commitStyle   = "[commit-style] (user-preference · certain) content of commit-style\n  from conversation d1"
		scrollFlicker = "[scroll-flicker] (bug-fix) content of scroll-flicker\n  from Claude Code conversation proj/sess"
		planStore     = "[plan-store] content of plan-store"
		tip           = "\n\nTIP: If these are not what you're looking for, try remember_deeply, which searches all past conversations."
	)
	tests := []struct {
		name      string
		args      string
		search    *fakeDirSearcher
		want      string
		wantLimit int
	}{
		{
			name: "strong results are shown best first without a tip",
			args: `{"query":"commit messages"}`,
			search: &fakeDirSearcher{semantic: []searchapi.SemanticResult{
				hit("commit_style.go", 1, 0), hit("broken.go", 2, 0), hit("scroll_flicker.go", 0, 1), hit("plan_store.go", 0, 0.5),
			}},
			want:      commitStyle + "\n\n" + scrollFlicker + "\n\n" + planStore,
			wantLimit: 8,
		},
		{
			name:      "results that are all weak suggest remember_deeply",
			args:      `{"query":"plans"}`,
			search:    &fakeDirSearcher{semantic: []searchapi.SemanticResult{hit("commit_style.go", 0, 1), hit("scroll_flicker.go", 0, 1), hit("plan_store.go", 0, 2.9)}},
			want:      commitStyle + "\n\n" + scrollFlicker + "\n\n" + planStore + tip,
			wantLimit: 8,
		},
		{
			name:      "fewer than three results suggest remember_deeply",
			args:      `{"query":"plans","limit":100}`,
			search:    &fakeDirSearcher{semantic: []searchapi.SemanticResult{hit("plan_store.go", 0, 5)}},
			want:      planStore + tip,
			wantLimit: 20,
		},
		{
			name:      "a category keeps only its memories and asks for more",
			args:      `{"query":"anything","category":"bug-fix","limit":2}`,
			search:    &fakeDirSearcher{semantic: []searchapi.SemanticResult{hit("commit_style.go", 1, 0), hit("scroll_flicker.go", 1, 0)}},
			want:      scrollFlicker + tip,
			wantLimit: 6,
		},
		{
			name:      "an index still being built says so",
			args:      `{"query":"anything"}`,
			search:    &fakeDirSearcher{status: searchapi.SemanticStatus{Indexing: true, Message: "12 files left to index"}},
			want:      "No matching memories.\n\n(12 files left to index)" + tip,
			wantLimit: 8,
		},
		{
			name: "a search by words only says why",
			args: `{"query":"anything"}`,
			search: &fakeDirSearcher{status: searchapi.SemanticStatus{
				WordsOnly: true, Message: "matched by words only: the query could not be encoded: model failed to load",
			}},
			want:      "No matching memories.\n\n(matched by words only: the query could not be encoded: model failed to load)" + tip,
			wantLimit: 8,
		},
		{
			name:      "a host without directory search says so",
			args:      `{"query":"anything"}`,
			search:    &fakeDirSearcher{err: fmt.Errorf("old host: %w", searchapi.ErrUnsupported)},
			want:      "remember is unavailable here: old host: search: not supported",
			wantLimit: 8,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := NewRemember(tt.search, localFS{}, memoryDir).Execute(context.Background(), tt.args)

			assert.False(t, result.IsError, result.Content)
			assert.Equal(t, tt.want, result.Content)
			require.Len(t, tt.search.semReqs, 1)
			assert.Equal(t, memory.Directory(memoryDir), tt.search.dirs[0])
			assert.Equal(t, tt.wantLimit, tt.search.semReqs[0].Limit)
			assert.True(t, tt.search.semReqs[0].Meaning)
		})
	}

	t.Run("without a memory module there is nothing to search", func(t *testing.T) {
		search := &fakeDirSearcher{}
		result := NewRemember(search, localFS{}, t.TempDir()).Execute(context.Background(), `{"query":"x"}`)

		assert.False(t, result.IsError)
		assert.Contains(t, result.Content, "There are no memories yet.")
		assert.Empty(t, search.semReqs)
	})

	t.Run("a search error is a tool error", func(t *testing.T) {
		result := NewRemember(&fakeDirSearcher{err: fmt.Errorf("boom")}, localFS{}, memoryDir).Execute(context.Background(), `{"query":"x"}`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "boom")
	})
}
