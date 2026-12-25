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

package llmsearch

import (
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"unstable.build/rune/internal/llm/llmmemory"
)

const (
	// segmentMemory is the unit of a memory: the whole of it.
	segmentMemory  = "memory"
	maxMemoryBytes = 256 << 10
)

// MemoriesFormat reads Rune Agent's memory module: one passage per memory
// file, made of its ID's words, its categories and its content. Files that
// do not declare a memory, such as the engine and tests, are skipped.
func MemoriesFormat() Format { return memoriesFormat{} }

type memoriesFormat struct{}

func (memoriesFormat) Name() string           { return llmmemory.SearchFormat }
func (memoriesFormat) Fingerprint() string    { return "rune-memories1" }
func (memoriesFormat) Noun() (string, string) { return "memory", "memories" }
func (memoriesFormat) Limit(string) int64     { return maxMemoryBytes }
func (memoriesFormat) QueryTask() string      { return searchResultTask }
func (memoriesFormat) Ask() bool              { return false }

func (memoriesFormat) Skip(name string, _ func() (io.ReadCloser, error)) string {
	if path.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
		return skipOtherType
	}
	return ""
}

func (memoriesFormat) Read(rel string, data []byte, _ string) (Document, error) {
	m, err := llmmemory.Parse(path.Base(rel), data)
	if errors.Is(err, llmmemory.ErrNotMemory) {
		return Document{}, fmt.Errorf("%w: %w", ErrNotDocument, err)
	}
	if err != nil {
		return Document{}, err
	}
	text := strings.ReplaceAll(m.ID, "-", " ") + "\n"
	if len(m.Categories) > 0 {
		text += strings.Join(m.Categories, " ") + "\n"
	}
	text += m.Content
	return Document{
		Title: m.ID, Unit: segmentMemory, Count: 1,
		Passages: []Passage{{Text: text, First: 1, Last: 1, Excerpt: firstSentence(m.Content)}},
	}, nil
}

// firstSentence is text up to its first full stop followed by a space, in
// one line of at most excerptLimit characters.
func firstSentence(text string) string {
	if i := strings.Index(text, ". "); i >= 0 {
		text = text[:i+1]
	}
	return excerpt(text, excerptLimit)
}
