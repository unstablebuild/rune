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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"unstable.build/rune/internal/llm/llmmemory"
)

const commitStyleMemory = `package main

import "context"

type CommitStyle struct{}

func (CommitStyle) ID() string { return "commit-style" }
func (CommitStyle) Content() string {
	return "Subjects start with an allowed verb. Bodies wrap at ninety columns."
}
func (CommitStyle) userPreference() {}
func (CommitStyle) gitWorkflow()    {}
func (CommitStyle) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchDialogue(ctx, "brave-otter")
}

func init() { Register(CommitStyle{}) }
`

const engineFile = `package main

func Register(m Memory) {}

func main() {}
`

func TestMemoriesFormatRead(t *testing.T) {
	doc, err := MemoriesFormat().Read("commit_style.go", []byte(commitStyleMemory), "ignored")
	require.NoError(t, err)
	assert.Equal(t, Document{
		Title: "commit-style", Unit: segmentMemory, Count: 1,
		Passages: []Passage{{
			Text: "commit style\nuser-preference git-workflow\n" +
				"Subjects start with an allowed verb. Bodies wrap at ninety columns.",
			First: 1, Last: 1, Excerpt: "Subjects start with an allowed verb.",
		}},
	}, doc)

	_, err = MemoriesFormat().Read("main.go", []byte(engineFile), "")
	assert.ErrorIs(t, err, ErrNotDocument)

	f := MemoriesFormat()
	for name, want := range map[string]string{
		"commit_style.go": "", "commit_style_test.go": skipOtherType, "go.mod": skipOtherType, "README.md": skipOtherType,
	} {
		assert.Equal(t, want, f.Skip(name, nil), name)
	}
}

func memoryModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "commit_style.go", commitStyleMemory)
	writeFile(t, dir, "commit_style_test.go", "package main\n")
	writeFile(t, dir, "main.go", engineFile)
	writeFile(t, dir, "go.mod", "module memory\n")
	writeFile(t, dir, ".git/HEAD", "ref: refs/heads/main\n")
	return dir
}

func TestMemoriesIndexMatchesContent(t *testing.T) {
	ti := openFormatIndex(t, memoryModule(t), MemoriesFormat(), true)
	hits, st := ti.searchStatus(t, localModel(testModel), searchapi.SemanticRequest{Query: "ninety columns", Meaning: true})
	require.Len(t, hits, 1, "a word of the content, not the ID")
	assert.Equal(t, "commit_style.go", hits[0].Path)
	assert.Equal(t, llmmemory.SearchFormat, hits[0].Kind)
	assert.Equal(t, segmentMemory, hits[0].Segment)
	assert.Equal(t, 1, hits[0].Loc)
	assert.Equal(t, 1, hits[0].LocEnd)
	assert.False(t, st.WordsOnly)
	assert.Equal(t, map[string]int{stateDone: 1, stateSkipped: 1}, ti.idx.Status().Files,
		"the engine is skipped, tests and other files are not documents")
}

func TestMemoriesIndexWithoutTheModelAnswersByWords(t *testing.T) {
	ti := openFormatIndex(t, memoryModule(t), MemoriesFormat(), false)
	hits, st := ti.searchStatus(t, localModel(testModel), searchapi.SemanticRequest{Query: "ninety columns", Meaning: true})
	require.Len(t, hits, 1)
	assert.Equal(t, "commit_style.go", hits[0].Path)
	assert.True(t, st.WordsOnly)
	assert.Zero(t, ti.idx.Status().Vectors)
}
