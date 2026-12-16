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

package agentshell

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
)

type recordingProgress struct{ calls [][3]any }

func (p *recordingProgress) Progress(progress, total int64, units string) {
	p.calls = append(p.calls, [3]any{progress, total, units})
}

func TestHandleTranscripts(t *testing.T) {
	ctx := context.Background()
	sessions := filepath.Join(t.TempDir(), "sessions")
	store := dialoguemanager.NewStore(storagestub.NewInMemoryService(), sessions)
	for _, id := range []string{"a", "b"} {
		require.NoError(t, store.Create(ctx, dialoguemanager.Dialogue{
			ID: id, Messages: []llmapi.Message{{Role: llmapi.RoleUser, Content: "hi"}},
		}))
	}
	transcript := filepath.Join(dialoguemanager.TranscriptsDir(sessions), dialoguemanager.TranscriptName("a"))
	require.NoError(t, os.Remove(transcript))
	s := &shell{store: store}

	tests := []struct {
		name         string
		args         []string
		wantText     string
		wantProgress [][3]any
	}{
		{
			name:         "missing only",
			wantText:     "2 conversations: 1 written, 0 unreadable, 0 removed",
			wantProgress: [][3]any{{int64(0), int64(1), "conversations"}, {int64(1), int64(1), "conversations"}},
		},
		{name: "nothing to do", wantText: "2 conversations: 0 written"},
		{
			name:     "rewrite",
			args:     []string{"--rewrite"},
			wantText: "2 conversations: 2 written",
			wantProgress: [][3]any{
				{int64(0), int64(2), "conversations"}, {int64(1), int64(2), "conversations"},
				{int64(2), int64(2), "conversations"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pw := &recordingProgress{}
			it, err := s.handleTranscripts(ctx, tc.args, pw)
			require.NoError(t, err)
			assert.Contains(t, drainText(t, it), tc.wantText)
			assert.Equal(t, tc.wantProgress, pw.calls)
		})
	}
	assert.FileExists(t, transcript)

	_, err := s.handleTranscripts(ctx, []string{"--all"}, nil)
	assert.ErrorContains(t, err, "usage: transcripts [--rewrite]")
}
