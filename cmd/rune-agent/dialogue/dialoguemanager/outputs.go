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
	"fmt"
	"path/filepath"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/internal/agentenv"
)

// OutputStore keeps the documents of the results of each dialogue's tool
// calls next to its message bodies. Compaction keeps a dialogue's ID, so
// its documents stay readable, and deleting the dialogue deletes them.
type OutputStore struct {
	*agentenv.FileStore
}

// NewOutputStore returns an OutputStore that keeps documents next to the
// dialogue message bodies in messagesDir.
func NewOutputStore(messagesDir string, opts ...agentenv.FileStoreOption) *OutputStore {
	return &OutputStore{newDocumentStore(messagesDir, opts...)}
}

func newDocumentStore(messagesDir string, opts ...agentenv.FileStoreOption) *agentenv.FileStore {
	return agentenv.NewFileStore(func(id string) string { return outputsDir(messagesDir, id) }, opts...)
}

// outputsDir holds a dialogue's documents.
func outputsDir(messagesDir, dialogueID string) string {
	return filepath.Join(messagesDir, encodedDialogueID(dialogueID)+".outputs")
}

// CopyDocuments gives dialogue to the documents of dialogue from, as a
// fork or an archive of from inherits them: all but those of the tool
// calls of dropped, the messages of from that to does not copy, and of
// the operations nested in those calls. Documents whose calls compaction
// took out of the messages come before every message, so they are kept.
// Documents keep their IDs, and files are linked rather than copied where
// the file system allows. A store that keeps no files has nothing to
// copy.
func CopyDocuments(st Store, from, to string, dropped []llmapi.Message) error {
	s, ok := baseStore(st).(store)
	if !ok || s.messagesDir == "" {
		return nil
	}
	return copyOutputs(s.messagesDir, from, to, dropped)
}

func copyOutputs(messagesDir, from, to string, dropped []llmapi.Message) error {
	if from == to || messagesDir == "" {
		return nil
	}
	var calls []string
	for _, m := range dropped {
		if m.ToolCallID != "" {
			calls = append(calls, m.ToolCallID)
		}
		for _, tc := range m.ToolCalls {
			calls = append(calls, tc.ID)
		}
	}
	keep := func(callID string) bool {
		for _, c := range calls {
			// Nested operations are named <call>.<n>.
			if callID == c || strings.HasPrefix(callID, c+".") {
				return false
			}
		}
		return true
	}
	if err := newDocumentStore(messagesDir).Fork(from, to, keep); err != nil {
		return fmt.Errorf("copy documents of %q to %q: %w", from, to, err)
	}
	return nil
}

// baseStore returns the store that st wraps.
func baseStore(st Store) Store {
	for {
		switch w := st.(type) {
		case privateStore:
			st = w.Store
		case sharedStore:
			st = w.Store
		default:
			return st
		}
	}
}
