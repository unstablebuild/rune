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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
)

// writeMemory writes the memory id, of type typ, in dir, declaring fetch as
// the body of its FetchConversation and extra as more methods.
func writeMemory(t *testing.T, dir, typ, id, fetch string, extra ...string) {
	t.Helper()
	src := fmt.Sprintf(`package main

import "context"

type %[1]s struct{}

func (%[1]s) ID() string      { return %[2]q }
func (%[1]s) Content() string { return "content of %[2]s" }
func (%[1]s) FetchConversation(ctx context.Context) (Dialogue, error) {
	%[3]s
}
%[4]s
func init() { Register(%[1]s{}) }
`, typ, id, fetch, strings.Join(extra, "\n"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, strings.ReplaceAll(id, "-", "_")+".go"), []byte(src), 0o644))
}

func TestRecallConversation(t *testing.T) {
	t.Parallel()
	memoryDir := t.TempDir()
	writeMemory(t, memoryDir, "HandlerRefactor", "handler-refactor", `return FetchDialogue(ctx, "d1")`)
	writeMemory(t, memoryDir, "LongTalk", "long-talk", `return FetchDialogue(ctx, "d-long")`)
	writeMemory(t, memoryDir, "NoSource", "no-source", `return Dialogue{}, nil`)
	writeMemory(t, memoryDir, "FromClaude", "from-claude", `return FetchClaudeDialogue(ctx, "proj/sess")`)
	writeMemory(t, memoryDir, "Gone", "gone", `return FetchDialogue(ctx, "deleted")`)
	updated := time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC)
	var long []llmapi.Message
	for i := range 40 {
		long = append(long, llmapi.Message{Role: llmapi.RoleUser, Content: fmt.Sprintf("question %d %s", i, strings.Repeat("x", 1000))})
	}
	store := &stubConversationStore{dialogues: map[string]dialoguemanager.Dialogue{
		"d1": {ID: "d1", WorkspaceURI: "file:///repo", UpdatedAt: updated, Messages: []llmapi.Message{
			{Role: llmapi.RoleUser, Content: "how do I fix this?"},
			{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{{ID: "c1", Function: llmapi.FunctionCall{Name: "read_file", Arguments: `{"path":"a.go"}`}}}},
			{Role: llmapi.RoleTool, ToolCallID: "c1", Content: "SECRET TOOL OUTPUT"},
			{Role: llmapi.RoleAssistant, Content: "Here's the fix."},
		}},
		"d-long": {ID: "d-long", WorkspaceURI: "file:///repo", UpdatedAt: updated, Messages: long},
	}}
	tool := NewRecallConversation(localFS{}, store, memoryDir, "/data/transcripts")
	run := func(t *testing.T, id string) string {
		t.Helper()
		result := tool.Execute(context.Background(), fmt.Sprintf(`{"memory_id":%q}`, id))
		require.False(t, result.IsError, result.Content)
		return result.Content
	}

	t.Run("shows the source conversation without tool output", func(t *testing.T) {
		got := run(t, "handler-refactor")

		assert.True(t, strings.HasPrefix(got, "## d1 · file:///repo · updated 2026-11-20T09:30:00Z · /data/transcripts/"+
			dialoguemanager.TranscriptName("d1")+"\n\nuser: how do I fix this?\n"), got)
		assert.Contains(t, got, "assistant: Here's the fix.")
		assert.NotContains(t, got, "SECRET TOOL OUTPUT")
	})

	t.Run("a long conversation is cut with a hint", func(t *testing.T) {
		got := run(t, "long-talk")

		assert.LessOrEqual(t, len([]rune(got)), recallLimit+300)
		assert.Contains(t, got, "question 0 ")
		assert.Regexp(t, `\n… 2\d more messages\. Use remember_deeply with conversation=d-long to find a part\.$`, got)
	})

	for _, tt := range []struct{ id, want string }{
		{"unknown", "Memory unknown not found."},
		{"no-source", "Memory no-source does not say which conversation it came from."},
		{"from-claude", "Memory from-claude came from Claude Code conversation proj/sess, which recall_conversation cannot read."},
		{"gone", "The conversation deleted that memory gone came from was deleted."},
	} {
		t.Run(tt.id, func(t *testing.T) {
			assert.Equal(t, tt.want, run(t, tt.id))
		})
	}
}

func TestRecallConversation_RequiresMemoryID(t *testing.T) {
	t.Parallel()
	result := NewRecallConversation(localFS{}, &stubConversationStore{}, t.TempDir(), "").Execute(context.Background(), `{}`)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content, "memory_id is required")
}
