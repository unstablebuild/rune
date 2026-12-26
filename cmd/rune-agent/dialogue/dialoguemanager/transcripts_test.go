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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"unstable.build/rune/internal/llm/llmconversation"
)

type backfillFixture struct {
	s        store
	backend  storageapi.Service
	sessions string
}

func newBackfillFixture(t *testing.T, ids ...string) backfillFixture {
	t.Helper()
	backend := storagestub.NewInMemoryService()
	sessions := filepath.Join(t.TempDir(), "sessions")
	s := NewStore(backend, sessions).(store)
	for _, id := range ids {
		require.NoError(t, s.Create(context.Background(), Dialogue{
			ID: id, Messages: []llmapi.Message{{Role: llmapi.RoleUser, Content: "about " + id}},
		}))
	}
	return backfillFixture{s: s, backend: backend, sessions: sessions}
}

func (f backfillFixture) transcript(id string) string { return f.s.transcriptPath(id) }

func TestBackfillTranscripts(t *testing.T) {
	ctx := context.Background()
	f := newBackfillFixture(t, "missing", "stale", "old", "fresh", "corrupt")
	require.NoError(t, os.Remove(f.transcript("missing")))
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(f.transcript("stale"), past, past))
	old, err := os.ReadFile(f.transcript("old"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(f.transcript("old"),
		[]byte(strings.Replace(string(old),
			fmt.Sprintf("transcript: %d", llmconversation.TranscriptVersion), "transcript: 0", 1)), 0o600))
	require.NoError(t, os.WriteFile(f.s.messagesPathForID("corrupt"), []byte(`[{"Role":`), 0o600))
	require.NoError(t, os.Remove(f.transcript("corrupt")))
	orphan := filepath.Join(TranscriptsDir(f.sessions), TranscriptName("deleted"))
	require.NoError(t, os.WriteFile(orphan, []byte("x"), 0o600))
	freshInfo, err := os.Stat(f.transcript("fresh"))
	require.NoError(t, err)

	var progress [][2]int
	stats, err := BackfillTranscripts(ctx, f.s, BackfillOptions{
		Progress: func(done, total int) { progress = append(progress, [2]int{done, total}) },
	})
	require.NoError(t, err)
	assert.Equal(t, BackfillStats{Dialogues: 5, Written: 3, Failed: 1, Removed: 1}, stats)
	assert.Equal(t, [][2]int{{0, 4}, {1, 4}, {2, 4}, {3, 4}, {4, 4}}, progress)
	for _, id := range []string{"missing", "stale", "old"} {
		h, msgs := readTranscriptFile(t, f.transcript(id))
		assert.Equal(t, id, h.ID)
		assert.Equal(t, "about "+id, h.Title)
		assert.Len(t, msgs, 1)
	}
	info, err := os.Stat(f.transcript("fresh"))
	require.NoError(t, err)
	assert.Equal(t, freshInfo.ModTime(), info.ModTime(), "fresh transcripts are not rewritten")
	assert.NoFileExists(t, orphan)
	assert.NoFileExists(t, f.transcript("corrupt"))

	stats, err = BackfillTranscripts(ctx, f.s, BackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, BackfillStats{Dialogues: 5, Failed: 1}, stats, "a second run only retries what failed")

	stats, err = BackfillTranscripts(ctx, f.s, BackfillOptions{Rewrite: true})
	require.NoError(t, err)
	assert.Equal(t, BackfillStats{Dialogues: 5, Written: 4, Failed: 1}, stats)
}

func TestBackfillTranscriptsResumes(t *testing.T) {
	f := newBackfillFixture(t, "a", "b", "c")
	for _, id := range []string{"a", "b", "c"} {
		require.NoError(t, os.Remove(f.transcript(id)))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := BackfillTranscripts(ctx, f.s, BackfillOptions{Progress: func(done, _ int) {
		if done == 1 {
			cancel()
		}
	}})
	require.ErrorIs(t, err, context.Canceled)
	written := 0
	for _, id := range []string{"a", "b", "c"} {
		if _, err := os.Stat(f.transcript(id)); err == nil {
			written++
		}
	}
	assert.Equal(t, 1, written)

	stats, err := BackfillTranscripts(context.Background(), f.s, BackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, stats.Written, "the lease is released on cancel and the rest is written")
}

func TestBackfillTranscriptsOneProcessAtATime(t *testing.T) {
	f := newBackfillFixture(t, "a")
	other := NewStore(f.backend, f.sessions)
	started, finish := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := BackfillTranscripts(context.Background(), f.s, BackfillOptions{Progress: func(d, _ int) {
			if d == 0 {
				close(started)
				<-finish
			}
		}})
		done <- err
	}()
	<-started
	_, err := BackfillTranscripts(context.Background(), other, BackfillOptions{})
	assert.ErrorIs(t, err, ErrBackfillBusy)
	close(finish)
	require.NoError(t, <-done)

	_, err = BackfillTranscripts(context.Background(), other, BackfillOptions{})
	assert.NoError(t, err, "a finished backfill releases the lease")
}

func TestBackfillTranscriptsTakesOverStaleLease(t *testing.T) {
	ctx := context.Background()
	f := newBackfillFixture(t, "a")
	require.NoError(t, f.backend.Set(ctx, backfillLeaseID, &backfillLease{
		Owner: "crashed", HeartbeatAt: time.Now().Add(-backfillLeaseTTL - time.Second), Generation: 4,
	}))
	_, err := BackfillTranscripts(ctx, f.s, BackfillOptions{})
	require.NoError(t, err)

	require.NoError(t, f.backend.Set(ctx, backfillLeaseID, &backfillLease{
		Owner: "alive", HeartbeatAt: time.Now(), Generation: 7,
	}))
	_, err = BackfillTranscripts(ctx, f.s, BackfillOptions{})
	assert.ErrorIs(t, err, ErrBackfillBusy)
}

func TestBackfillTranscriptsRemovesOldTempFiles(t *testing.T) {
	f := newBackfillFixture(t, "a")
	dir := TranscriptsDir(f.sessions)
	oldTmp := filepath.Join(dir, TranscriptName("a")+".tmp-1")
	newTmp := filepath.Join(dir, TranscriptName("a")+".tmp-2")
	require.NoError(t, os.WriteFile(oldTmp, nil, 0o600))
	require.NoError(t, os.WriteFile(newTmp, nil, 0o600))
	past := time.Now().Add(-2 * staleTempAge)
	require.NoError(t, os.Chtimes(oldTmp, past, past))
	_, err := BackfillTranscripts(context.Background(), f.s, BackfillOptions{})
	require.NoError(t, err)
	assert.NoFileExists(t, oldTmp)
	assert.FileExists(t, newTmp, "a write in progress is left alone")
}
