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
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/llm/llmconversation"
)

func TestRememberDeeply(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	chat := writeTranscript(t, dir, "chat", scrollbarChat)
	fork := writeTranscript(t, dir, "chat-fork", scrollbarChat)
	current := writeTranscript(t, dir, "current", scrollbarChat)
	other := writeTranscript(t, dir, "other", []llmconversation.Message{
		{Role: "user", Text: "Store plan approvals out of band"},
		{Role: "assistant", Text: "Done."},
	})
	store := newStubStore(
		dialoguemanager.DialogueHeader{ID: "chat"},
		dialoguemanager.DialogueHeader{ID: "chat-archived"},
		dialoguemanager.DialogueHeader{ID: "chat-archived-3"},
		dialoguemanager.DialogueHeader{ID: "chat-fork"},
	)
	exchange := func(path string, loc, end int) searchapi.SemanticResult {
		return searchapi.SemanticResult{Path: filepath.Base(path), Segment: "lines", Loc: loc, LocEnd: end}
	}
	const firstExchange = "## [1] user\nFix the scrollbar flicker\n\n## [2] assistant\n→ read_file internal/ui/scroll.go\n\n" +
		"(read_file output, lines 15–18)\n\n## [4] assistant\nThe flicker comes from redrawing twice.\nSee scroll.go."
	const tip = "\n\nTIP: For exact names, errors or code, search_conversations searches all past conversations by regular expression."
	tests := []struct {
		name    string
		args    string
		search  *fakeDirSearcher
		want    string
		wantReq searchapi.SemanticRequest
	}{
		{
			name: "exchanges are shown with their conversation, collapsing tool output",
			args: `{"query":"scrollbar flicker"}`,
			search: &fakeDirSearcher{semantic: []searchapi.SemanticResult{
				exchange(current, 9, 22), exchange(chat, 9, 22), exchange(fork, 9, 22), exchange(other, 9, 13), exchange(chat, 24, 28),
			}},
			want: heading("chat", chat) + ":9-22\n" + firstExchange + "\n\n" +
				heading("other", other) + ":9-13\n## [1] user\nStore plan approvals out of band\n\n## [2] assistant\nDone.\n\n" +
				heading("chat", chat) + ":24-28\n## [5] user\nNow add a test\n\n## [6] assistant\nAdded TestScroll.",
			wantReq: searchapi.SemanticRequest{Query: "scrollbar flicker", Meaning: true, Limit: 10},
		},
		{
			name:    "a range past the end of a rewritten transcript is clamped",
			args:    `{"query":"test","limit":1}`,
			search:  &fakeDirSearcher{semantic: []searchapi.SemanticResult{exchange(chat, 24, 400)}},
			want:    heading("chat", chat) + ":24-28\n## [5] user\nNow add a test\n\n## [6] assistant\nAdded TestScroll.",
			wantReq: searchapi.SemanticRequest{Query: "test", Meaning: true, Limit: 2},
		},
		{
			name:   "conversation limits the search to it and its archived copies",
			args:   `{"query":"x","conversation":"chat","limit":100}`,
			search: &fakeDirSearcher{status: searchapi.SemanticStatus{WordsOnly: true, Message: "searched by words only"}},
			want:   "No matching past conversations.\n\n(searched by words only)" + tip,
			wantReq: searchapi.SemanticRequest{Query: "x", Meaning: true, Limit: 40, Roots: []string{
				dialoguemanager.TranscriptName("chat"), dialoguemanager.TranscriptName("chat-archived"), dialoguemanager.TranscriptName("chat-archived-3"),
			}},
		},
		{
			name:    "an index still being built says so",
			args:    `{"query":"x"}`,
			search:  &fakeDirSearcher{status: searchapi.SemanticStatus{Indexing: true, Message: "120 conversations left to index"}},
			want:    "No matching past conversations.\n\n(120 conversations left to index)" + tip,
			wantReq: searchapi.SemanticRequest{Query: "x", Meaning: true, Limit: 10},
		},
		{
			name:    "declined indexing points to search_conversations",
			args:    `{"query":"x"}`,
			search:  &fakeDirSearcher{err: fmt.Errorf("not indexed: %w", searchapi.ErrNoIndex)},
			want:    "Past conversations are not indexed by meaning: the user declined or setup failed. Do not ask about indexing. Use search_conversations to search them by regular expression.",
			wantReq: searchapi.SemanticRequest{Query: "x", Meaning: true, Limit: 10},
		},
		{
			name:    "a host without directory search says so",
			args:    `{"query":"x"}`,
			search:  &fakeDirSearcher{err: fmt.Errorf("old host: %w", searchapi.ErrUnsupported)},
			want:    "remember_deeply is unavailable here: old host: search: not supported",
			wantReq: searchapi.SemanticRequest{Query: "x", Meaning: true, Limit: 10},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := &rememberDeeplyTool{searcher: tt.search, store: store, fs: localFS{}, transcriptsDir: dir}

			result := tool.Execute(agent.WithDialogueID(context.Background(), "current"), tt.args)

			assert.False(t, result.IsError, result.Content)
			assert.Equal(t, tt.want, result.Content)
			require.Len(t, tt.search.semReqs, 1)
			assert.Equal(t, tt.wantReq, tt.search.semReqs[0])
			assert.Equal(t, dialoguemanager.TranscriptsSearchDirectory(dir), tt.search.dirs[0])
		})
	}

	t.Run("a search error is a tool error", func(t *testing.T) {
		tool := &rememberDeeplyTool{searcher: &fakeDirSearcher{err: fmt.Errorf("boom")}, store: store, fs: localFS{}, transcriptsDir: dir}

		result := tool.Execute(context.Background(), `{"query":"x"}`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "boom")
	})
}
