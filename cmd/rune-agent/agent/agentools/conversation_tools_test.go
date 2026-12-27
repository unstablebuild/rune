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
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/llm/llmconversation"
)

// stubConversationStore is a minimal in-memory Store for testing the
// conversation tools.
type stubConversationStore struct {
	dialoguemanager.Store
	headers   []dialoguemanager.DialogueHeader
	dialogues map[string]dialoguemanager.Dialogue
	listErr   error
}

func (s *stubConversationStore) List(_ context.Context) (iterator.Iterator[dialoguemanager.DialogueHeader], error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return iterator.FromSlice(s.headers), nil
}

func (s *stubConversationStore) Get(_ context.Context, id string) (dialoguemanager.Dialogue, error) {
	d, ok := s.dialogues[id]
	if !ok {
		return dialoguemanager.Dialogue{}, storageapi.ErrNotFound
	}
	return d, nil
}

func newStubStore(headers ...dialoguemanager.DialogueHeader) *stubConversationStore {
	return &stubConversationStore{headers: headers}
}

// fakeDirSearcher answers the directory searches with canned results and
// records what it was asked.
type fakeDirSearcher struct {
	searchapi.Searcher
	semantic []searchapi.SemanticResult
	status   searchapi.SemanticStatus
	regexp   []searchapi.RegexpResult
	err      error

	dirs     []searchapi.Directory
	semReqs  []searchapi.SemanticRequest
	regexReq []searchapi.RegexpRequest
}

func (f *fakeDirSearcher) SearchDirectory(_ context.Context, dir searchapi.Directory, req searchapi.SemanticRequest) (
	iterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error,
) {
	f.dirs, f.semReqs = append(f.dirs, dir), append(f.semReqs, req)
	if f.err != nil {
		return nil, searchapi.SemanticStatus{}, f.err
	}
	return iterator.FromSlice(f.semantic), f.status, nil
}

func (f *fakeDirSearcher) RegexpSearchDirectory(_ context.Context, dir searchapi.Directory, req searchapi.RegexpRequest) (
	iterator.Iterator[searchapi.RegexpResult], error,
) {
	f.dirs, f.regexReq = append(f.dirs, dir), append(f.regexReq, req)
	if f.err != nil {
		return nil, f.err
	}
	return iterator.FromSlice(f.regexp), nil
}

var transcriptUpdated = time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)

// scrollbarChat is a conversation whose transcript has these sections:
// lines 9-10 the user, 12-13 an assistant tool call, 15-18 its read_file
// output, 20-22 the answer, then 24-25 a second user message and 27-28
// its answer.
var scrollbarChat = []llmconversation.Message{
	{Role: "user", Text: "Fix the scrollbar flicker"},
	{Role: "assistant", Tools: []string{"→ read_file internal/ui/scroll.go"}},
	{Role: "tool", Tool: "read_file", Output: "package ui\n\nfunc scroll() {}"},
	{Role: "assistant", Text: "The flicker comes from redrawing twice.\nSee scroll.go."},
	{Role: "user", Text: "Now add a test"},
	{Role: "assistant", Text: "Added TestScroll."},
}

// writeTranscript writes the transcript of conversation id in dir and
// returns its path.
func writeTranscript(t *testing.T, dir, id string, msgs []llmconversation.Message) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, llmconversation.WriteTranscript(&b, llmconversation.TranscriptHeader{
		ID: id, Workspace: "file:///repo", Updated: transcriptUpdated,
	}, msgs))
	path := filepath.Join(dir, dialoguemanager.TranscriptName(id))
	require.NoError(t, os.WriteFile(path, b.Bytes(), 0o644))
	return path
}

func heading(id, path string) string {
	return fmt.Sprintf("## %s · file:///repo · updated 2026-11-20T09:30:00Z · %s", id, path)
}

func TestListConversations_Empty(t *testing.T) {
	t.Parallel()
	tool := &listConversationsTool{store: newStubStore(), transcriptsDir: "/data/transcripts"}
	result := tool.Execute(context.Background(), "{}")
	assert.False(t, result.IsError)
	assert.Equal(t, "No conversations found.", result.Content)
}

func TestListConversations_ShowsTranscriptPaths(t *testing.T) {
	t.Parallel()
	now := time.Date(2025, 1, 15, 10, 30, 0, 0, time.UTC)
	store := newStubStore(
		dialoguemanager.DialogueHeader{ID: "conv-1", WorkspaceURI: "file:///home/user/project", UpdatedAt: now},
		dialoguemanager.DialogueHeader{ID: "audit:abc123", UpdatedAt: now},
		dialoguemanager.DialogueHeader{ID: "conv-2", WorkspaceURI: "file:///home/user/other", UpdatedAt: now.Add(-time.Hour)},
	)

	tool := &listConversationsTool{store: store, transcriptsDir: "/data/transcripts"}
	result := tool.Execute(context.Background(), "{}")
	require.False(t, result.IsError)

	assert.Equal(t, fmt.Sprintf("conv-1  workspace=file:///home/user/project  path=/data/transcripts/%s  updated=2025-01-15T10:30:00Z\n"+
		"conv-2  workspace=file:///home/user/other  path=/data/transcripts/%s  updated=2025-01-15T09:30:00Z",
		dialoguemanager.TranscriptName("conv-1"), dialoguemanager.TranscriptName("conv-2")), result.Content)
}

func TestListConversations_ListError(t *testing.T) {
	t.Parallel()
	store := &stubConversationStore{listErr: fmt.Errorf("db unavailable")}
	tool := &listConversationsTool{store: store, transcriptsDir: "/data/transcripts"}
	result := tool.Execute(context.Background(), "{}")
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content, "db unavailable")
}

func TestSearchConversations(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	chat := writeTranscript(t, dir, "chat", scrollbarChat)
	current := writeTranscript(t, dir, "current", scrollbarChat)
	archived := writeTranscript(t, dir, "current-archived", scrollbarChat)
	match := func(path string, line int, text string) searchapi.RegexpResult {
		return searchapi.RegexpResult{Path: filepath.Base(path), Line: line, Text: text, Spans: [][2]int{{0, 1}}}
	}
	store := newStubStore(
		dialoguemanager.DialogueHeader{ID: "current"},
		dialoguemanager.DialogueHeader{ID: "current-archived"},
		dialoguemanager.DialogueHeader{ID: "current-archived-2"},
		dialoguemanager.DialogueHeader{ID: "current-archivedx"},
		dialoguemanager.DialogueHeader{ID: "chat"},
	)
	tests := []struct {
		name     string
		args     string
		search   *fakeDirSearcher
		want     string
		wantReq  searchapi.RegexpRequest
		wantFail bool
	}{
		{
			name: "matches are grouped by conversation and attributed to their message",
			args: `{"pattern":"scroll"}`,
			search: &fakeDirSearcher{regexp: []searchapi.RegexpResult{
				match(chat, 2, "conversation: chat"),
				match(chat, 13, "→ read_file internal/ui/scroll.go"),
				match(chat, 17, "func scroll() {}"),
				match(current, 9, "Fix the scrollbar flicker"),
				match(archived, 9, "Fix the scrollbar flicker"),
			}},
			want: heading("chat", chat) + "\n" +
				"L2 [header]: conversation: chat\n" +
				"L13 [2 assistant]: → read_file internal/ui/scroll.go\n" +
				"L17 [3 tool read_file]: func scroll() {}\n\n" +
				heading("current-archived", archived) + "\n" +
				"L9 [1 user]: Fix the scrollbar flicker",
			wantReq: searchapi.RegexpRequest{Pattern: "scroll", Limit: 50, MaxPerFile: 5},
		},
		{
			name:    "conversation limits the search to it and its archived copies",
			args:    `{"pattern":"x","conversation":"current","ignore_case":true,"limit":1000,"max_per_conversation":2}`,
			search:  &fakeDirSearcher{},
			want:    "No matching lines in past conversations.",
			wantReq: searchapi.RegexpRequest{Pattern: "x", IgnoreCase: true, Limit: 200, MaxPerFile: 2, Roots: []string{dialoguemanager.TranscriptName("current"), dialoguemanager.TranscriptName("current-archived"), dialoguemanager.TranscriptName("current-archived-2")}},
		},
		{
			name:    "a full page says there are more",
			args:    `{"pattern":"Fix","limit":1}`,
			search:  &fakeDirSearcher{regexp: []searchapi.RegexpResult{match(chat, 9, "Fix the scrollbar flicker")}},
			want:    heading("chat", chat) + "\nL9 [1 user]: Fix the scrollbar flicker\n\n(more matches: narrow the pattern or pass conversation)",
			wantReq: searchapi.RegexpRequest{Pattern: "Fix", Limit: 1, MaxPerFile: 1},
		},
		{
			name:    "a long line is cut around its match",
			args:    `{"pattern":"needle"}`,
			search:  &fakeDirSearcher{regexp: []searchapi.RegexpResult{{Path: filepath.Base(chat), Line: 20, Text: strings.Repeat("a", 500) + "needle" + strings.Repeat("b", 500), Spans: [][2]int{{500, 506}}}}},
			want:    heading("chat", chat) + "\nL20 [4 assistant]: …" + strings.Repeat("a", 100) + "needle" + strings.Repeat("b", 194) + "…",
			wantReq: searchapi.RegexpRequest{Pattern: "needle", Limit: 50, MaxPerFile: 5},
		},
		{
			name:    "a host without directory search says so",
			args:    `{"pattern":"x"}`,
			search:  &fakeDirSearcher{err: fmt.Errorf("old host: %w", searchapi.ErrUnsupported)},
			want:    "search_conversations is unavailable here: old host: search: not supported",
			wantReq: searchapi.RegexpRequest{Pattern: "x", Limit: 50, MaxPerFile: 5},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := &searchConversationsTool{searcher: tt.search, store: store, fs: localFS{}, transcriptsDir: dir}

			result := tool.Execute(agent.WithDialogueID(context.Background(), "current"), tt.args)

			assert.False(t, result.IsError, result.Content)
			assert.Equal(t, tt.want, result.Content)
			require.Len(t, tt.search.regexReq, 1)
			assert.Equal(t, tt.wantReq, tt.search.regexReq[0])
			assert.Equal(t, dialoguemanager.TranscriptsSearchDirectory(dir), tt.search.dirs[0])
		})
	}

	t.Run("an invalid pattern is an error before any search", func(t *testing.T) {
		search := &fakeDirSearcher{}
		tool := &searchConversationsTool{searcher: search, store: store, fs: localFS{}, transcriptsDir: dir}

		result := tool.Execute(context.Background(), `{"pattern":"("}`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "missing closing )")
		assert.Empty(t, search.regexReq)
	})
}

func TestSearchConversations_Summary(t *testing.T) {
	t.Parallel()
	tool := &searchConversationsTool{}
	assert.Equal(t, "bug", tool.Summary(`{"pattern":"bug"}`))
	assert.Equal(t, "", tool.Summary(`invalid`))
}

func TestConversationTools(t *testing.T) {
	t.Parallel()
	store := newStubStore(
		dialoguemanager.DialogueHeader{ID: "shared"}, dialoguemanager.DialogueHeader{ID: "secret", Private: true})
	tools := ConversationTools(store, localFS{}, &fakeDirSearcher{}, t.TempDir())
	listed := tools[0].Execute(t.Context(), "{}")
	assert.Contains(t, listed.Content, "shared")
	assert.NotContains(t, listed.Content, "secret")

	var names []string
	for _, tool := range tools {
		names = append(names, tool.Definition().Function.Name)
	}
	assert.Equal(t, []string{"list_conversations", "remember_deeply", "search_conversations"}, names)

	for _, tool := range MemoryTools(localFS{}, &fakeDirSearcher{}, store, t.TempDir(), t.TempDir()) {
		names = append(names, tool.Definition().Function.Name)
	}
	assert.ElementsMatch(t, HistoryTools, names)
}
