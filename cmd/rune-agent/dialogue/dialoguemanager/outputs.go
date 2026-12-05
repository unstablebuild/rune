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
	"os"
	"path/filepath"
	"unicode/utf8"
)

// OutputStore saves the full output of tool calls, per dialogue, so that an
// output shortened before it entered the conversation can be read back.
// Compaction keeps a dialogue's ID, so its saved outputs stay readable.
type OutputStore struct {
	dir string
}

// NewOutputStore returns an OutputStore that keeps outputs next to the
// dialogue message bodies in messagesDir.
func NewOutputStore(messagesDir string) *OutputStore {
	return &OutputStore{dir: messagesDir}
}

func outputsDir(messagesDir, dialogueID string) string {
	return filepath.Join(messagesDir, encodedDialogueID(dialogueID)+".outputs")
}

func (s *OutputStore) path(dialogueID, callID string) string {
	return filepath.Join(outputsDir(s.dir, dialogueID), encodedDialogueID(callID))
}

// Put saves content as the output of the tool call callID, replacing any
// output saved for it. The write is atomic.
func (s *OutputStore) Put(dialogueID, callID, content string) error {
	if s.dir == "" {
		return fmt.Errorf("outputs dir is empty")
	}
	path := s.path(dialogueID, callID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create outputs dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp output file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write output: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp output file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename temp output file: %w", err)
	}
	return nil
}

// Read returns up to limit bytes of the output saved for callID, from byte
// offset on, and the output's total size in bytes. An offset inside a UTF-8
// character moves forward to the next one and the end moves back to a
// character boundary, so that consecutive pages never split a character. A
// non-positive limit reads to the end; an offset past the end returns no
// content. An output that was never saved returns an error that wraps
// fs.ErrNotExist.
func (s *OutputStore) Read(dialogueID, callID string, offset, limit int) (string, int, error) {
	b, err := os.ReadFile(s.path(dialogueID, callID))
	if err != nil {
		return "", 0, fmt.Errorf("read output of %q: %w", callID, err)
	}
	total := len(b)
	start := min(max(offset, 0), total)
	for start < total && !utf8.RuneStart(b[start]) {
		start++
	}
	end := total
	if limit > 0 && start+limit < total {
		end = start + limit
		for end > start && !utf8.RuneStart(b[end]) {
			end--
		}
	}
	return string(b[start:end]), total, nil
}
