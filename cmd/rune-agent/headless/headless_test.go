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

package headless

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
)

func TestRunRequiresInstructionsFile(t *testing.T) {
	_, err := Run(context.Background(), Options{})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "instructions file is required")
}

func TestRunRejectsUnreadableInstructions(t *testing.T) {
	_, err := Run(context.Background(), Options{
		InstructionsFile: filepath.Join(t.TempDir(), "missing.md"),
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "read instructions")
}

func TestRunRequiresPluginEnvironment(t *testing.T) {
	t.Setenv("RUNE_SOCKET", "")
	t.Setenv("RUNE_DATADIR", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "instructions.md")
	require.NoError(t, os.WriteFile(path, []byte("do it"), 0o600))

	_, err := Run(context.Background(), Options{InstructionsFile: path})

	assert.ErrorIs(t, err, ErrNotInRune)
}

func TestRunLeavesWorkspaceUnmodified(t *testing.T) {
	t.Setenv("RUNE_SOCKET", "")
	t.Setenv("RUNE_DATADIR", "")
	workspace := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(workspace, "main.go"), []byte("package main\n"), 0o600))
	instructions := filepath.Join(t.TempDir(), "instructions.md")
	require.NoError(t, os.WriteFile(instructions, []byte("do it"), 0o600))

	before := treeDigest(t, workspace)
	chdir(t, workspace)

	var out strings.Builder
	_, err := Run(context.Background(), Options{
		InstructionsFile: instructions, Stdout: &out,
	})

	require.Error(t, err)
	assert.Equal(t, before, treeDigest(t, workspace))
	assert.Empty(t, out.String())
}

func TestDrive(t *testing.T) {
	persist := agent.Event{Type: agent.EventError, Error: errors.New("persist messages: disk full")}
	text := agent.Event{Type: agent.EventText, Text: "working"}
	usage := agent.Event{Type: agent.EventUsageUpdate}
	done := agent.Event{Type: agent.EventDone}

	tests := []struct {
		name    string
		events  []agent.Event
		iterErr error
		wantErr string
	}{
		{name: "done", events: []agent.Event{text, usage, done}},
		{
			name:   "a recovered error succeeds",
			events: []agent.Event{text, usage, persist, text, usage, persist, done},
		},
		{
			name:    "an error that ends the loop fails",
			events:  []agent.Event{text, usage, persist},
			wantErr: "persist messages: disk full",
		},
		{
			name: "an error after a recovery fails",
			events: []agent.Event{persist, done,
				{Type: agent.EventError, Error: errors.New("boom")}},
			wantErr: "boom",
		},
		{
			name:    "an error without a cause fails",
			events:  []agent.Event{text, {Type: agent.EventError}},
			wantErr: "the agent loop terminated with an error",
		},
		{
			name:    "the stream failing fails",
			events:  []agent.Event{text, usage},
			iterErr: errors.New("stream broke"),
			wantErr: "stream broke",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			it := iterator.FromSlice(tt.events)
			if tt.iterErr != nil {
				it = iterator.Aggregate(it, iterator.Error[agent.Event](tt.iterErr))
			}
			var out strings.Builder
			builder := NewBuilder(BuilderConfig{})
			stream := newStreamer(&out, builder)

			err := drive(context.Background(), it, stream)

			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantErr)
			}
			traj := builder.Finish()
			if tt.wantErr == "" {
				assert.NotContains(t, traj.Extra, "status")
			}
			assert.Equal(t, len(tt.events), strings.Count(out.String(), "\n"),
				"every event is streamed")
		})
	}
}

func chdir(t *testing.T, dir string) {
	t.Helper()
	prev, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { require.NoError(t, os.Chdir(prev)) })
}

// treeDigest fingerprints every path and file body under root.
func treeDigest(t *testing.T, root string) string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			entries = append(entries, "d "+rel)
			return nil
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		entries = append(entries,
			fmt.Sprintf("f %s %x", rel, sha256.Sum256(body)))
		return nil
	})
	require.NoError(t, err)
	sort.Strings(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\n")))
	return hex.EncodeToString(sum[:])
}
