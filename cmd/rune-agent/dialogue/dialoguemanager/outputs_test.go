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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"unstable.build/rune/internal/agentenv"
)

func TestOutputStoreDocumentsLiveWithTheirDialogue(t *testing.T) {
	ctx := t.Context()
	sessions := t.TempDir()
	store := NewStore(storagestub.NewInMemoryService(), sessions)
	docs := NewOutputStore(sessions)
	require.NoError(t, store.Create(ctx, Dialogue{ID: "chat"}))
	d, err := docs.Put("chat", agentenv.Document{Text: "new", Origin: agentenv.Origin{CallID: "c1"}})
	require.NoError(t, err)
	assert.Equal(t, "d1", d.ID)
	other, err := docs.Put("other", agentenv.Document{Text: "another chat's"})
	require.NoError(t, err)

	require.NoError(t, store.Delete(ctx, "chat"))
	_, err = docs.Get("chat", "d1")
	require.ErrorIs(t, err, agentenv.ErrNotFound, "deleting a dialogue deletes its documents")
	_, err = os.Stat(outputsDir(sessions, "chat"))
	require.ErrorIs(t, err, fs.ErrNotExist)
	_, err = docs.Get("other", other.ID)
	require.NoError(t, err, "documents are per dialogue")
}

func TestCopyDocuments(t *testing.T) {
	ctx := t.Context()
	sessions := t.TempDir()
	store := PrivateStore(NewStore(storagestub.NewInMemoryService(), sessions))
	docs := NewOutputStore(sessions)
	// "compacted" ran before a compaction took its call out of the
	// messages; "later.1" is an operation nested in the call "later".
	for _, call := range []string{"compacted", "kept", "later", "later.1"} {
		_, err := docs.Put("chat", agentenv.Document{Text: "out of " + call, Origin: agentenv.Origin{CallID: call}})
		require.NoError(t, err)
	}
	prefix := []llmapi.Message{
		{Role: llmapi.RoleUser, Content: "Summary: the run is d1."},
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{{ID: "kept"}}},
		{Role: llmapi.RoleTool, ToolCallID: "kept"},
	}
	rest := []llmapi.Message{
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{{ID: "later"}}},
		{Role: llmapi.RoleTool, ToolCallID: "later"},
	}
	require.NoError(t, store.Create(ctx, Dialogue{ID: "fork", Messages: prefix}))

	require.NoError(t, CopyDocuments(store, "chat", "fork", rest))
	got, err := docs.List("fork")
	require.NoError(t, err)
	ids := make([]string, len(got))
	for i, d := range got {
		ids[i] = d.ID
	}
	assert.ElementsMatch(t, []string{"d1", "d2"}, ids,
		"a fork inherits what came before its fork point, the results compaction took out of the messages too")
	text, _, err := docs.ReadBytes("fork", "d2", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "out of kept", text)

	next, err := docs.Put("fork", agentenv.Document{Text: "fork's own"})
	require.NoError(t, err)
	assert.Equal(t, "d5", next.ID, "the fork's IDs never repeat one its original had")
}

func TestArchiveKeepsDocuments(t *testing.T) {
	ctx := t.Context()
	sessions := filepath.Join(t.TempDir(), "sessions")
	store := NewStore(storagestub.NewInMemoryService(), sessions)
	docs := NewOutputStore(sessions)
	msgs := []llmapi.Message{
		{Role: llmapi.RoleUser, Content: "Summary of an earlier compaction: the run is d1."},
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{{ID: "c1"}}},
		{Role: llmapi.RoleTool, ToolCallID: "c1", Content: "out\n[d2]"},
	}
	require.NoError(t, store.Create(ctx, Dialogue{ID: "chat", Messages: msgs}))
	for _, call := range []string{"c0", "c1"} {
		_, err := docs.Put("chat", agentenv.Document{Text: "out of " + call, Origin: agentenv.Origin{CallID: call}})
		require.NoError(t, err)
	}
	d, err := store.Get(ctx, "chat")
	require.NoError(t, err)

	require.NoError(t, store.ArchiveAndReplace(ctx, ArchiveAndReplaceParams{
		Dialogue: d, ArchivedDialogueID: "chat-archived",
		Messages: []llmapi.Message{{Role: llmapi.RoleUser, Content: "summary"}},
	}))
	require.NoError(t, store.Delete(ctx, "chat"))
	for id, want := range map[string]string{"d1": "out of c0", "d2": "out of c1"} {
		text, _, err := docs.ReadBytes("chat-archived", id, 0, 0)
		require.NoError(t, err, "the archive keeps every document of the conversation it archives, "+
			"those of an earlier compaction too")
		assert.Equal(t, want, text)
	}
}
