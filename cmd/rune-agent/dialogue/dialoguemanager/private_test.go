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
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
)

func headersByID(t *testing.T, s Store) map[string]DialogueHeader {
	t.Helper()
	it, err := s.List(context.Background())
	require.NoError(t, err)
	headers, err := iterator.ToSlice(context.Background(), it)
	require.NoError(t, err)
	byID := make(map[string]DialogueHeader, len(headers))
	for _, h := range headers {
		byID[h.ID] = h
	}
	return byID
}

func TestIsPrivate(t *testing.T) {
	raw := NewStore(newRealBackend(t), t.TempDir())
	assert.True(t, IsPrivate(PrivateStore(raw)))
	assert.True(t, IsPrivate(SharedStore(PrivateStore(raw))))
	assert.False(t, IsPrivate(raw))
	assert.False(t, IsPrivate(SharedStore(raw)))
}

func TestPrivateStoreKeepsEveryDialoguePrivate(t *testing.T) {
	ctx := context.Background()
	backend := newRealBackend(t)
	sessions := filepath.Join(t.TempDir(), "sessions")
	raw := NewStore(backend, sessions)
	ask := []llmapi.Message{{Role: llmapi.RoleUser, Content: "canary"}}

	require.NoError(t, raw.Create(ctx, Dialogue{ID: "shared", Messages: ask}))
	private := PrivateStore(raw)
	require.NoError(t, private.Create(ctx, Dialogue{ID: "chat", Messages: ask}))
	d, err := private.Get(ctx, "chat")
	require.NoError(t, err)
	require.NoError(t, private.AppendMessages(ctx, d, ask, llmapi.DialogueUsage{}))
	require.NoError(t, private.SetTurnState(ctx, "chat", TurnState{Pins: []string{"p"}}))
	// The dialogue an agent compacts may be one it built rather than read.
	require.NoError(t, private.ArchiveAndReplace(ctx, ArchiveAndReplaceParams{
		Dialogue: Dialogue{ID: "chat", Messages: ask}, ArchivedDialogueID: "chat-archived", Messages: ask,
	}))
	// A private dialogue stays private when what works on it is not.
	d, err = raw.Get(ctx, "chat")
	require.NoError(t, err)
	require.NoError(t, raw.AppendMessages(ctx, d, ask, llmapi.DialogueUsage{}))
	require.NoError(t, raw.ArchiveAndReplace(ctx, ArchiveAndReplaceParams{
		Dialogue: d, ArchivedDialogueID: "chat-archived-2", Messages: ask,
	}))

	restarted := NewStore(backend, sessions)
	headers := headersByID(t, restarted)
	for _, id := range []string{"chat", "chat-archived", "chat-archived-2"} {
		d, err := restarted.Get(ctx, id)
		require.NoError(t, err, id)
		assert.True(t, d.Private, id)
		assert.NotEmpty(t, d.Messages, id)
		assert.True(t, headers[id].Private, id)
	}
	assert.False(t, headers["shared"].Private)

	_, err = BackfillTranscripts(ctx, restarted, BackfillOptions{Rewrite: true})
	require.NoError(t, err)
	entries, err := os.ReadDir(TranscriptsDir(sessions))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, TranscriptName("shared"), entries[0].Name())
}

func TestSharedStoreHidesPrivateDialogues(t *testing.T) {
	ctx := context.Background()
	raw := newTempStore(t, newRealBackend(t))
	require.NoError(t, raw.Create(ctx, Dialogue{ID: "shared"}))
	require.NoError(t, raw.Create(ctx, Dialogue{ID: "private", Private: true}))

	shared := SharedStore(raw)
	headers := headersByID(t, shared)
	assert.Len(t, headers, 1)
	assert.Contains(t, headers, "shared")

	d, err := shared.Get(ctx, "shared")
	require.NoError(t, err)
	assert.Equal(t, "shared", d.ID)
	_, err = shared.Get(ctx, "private")
	require.ErrorIs(t, err, storageapi.ErrNotFound)
}

func TestBackfillRemovesTranscriptsOfPrivateDialogues(t *testing.T) {
	ctx := context.Background()
	f := newBackfillFixture(t, "shared")
	require.NoError(t, f.s.Create(ctx, Dialogue{ID: "private", Private: true}))
	require.NoError(t, os.WriteFile(f.transcript("private"), []byte("canary"), 0o600))

	stats, err := BackfillTranscripts(ctx, f.s, BackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Removed)
	assert.NoFileExists(t, f.transcript("private"))
	assert.FileExists(t, f.transcript("shared"))
}
