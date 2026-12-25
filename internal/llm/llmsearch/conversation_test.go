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
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"unstable.build/rune/internal/llm/llmconversation"
)

var flickerConversation = []llmconversation.Message{
	{Role: "user", Text: "Fix the scrollbar flicker"},
	{Role: "assistant", Tools: []string{"→ read_file internal/ui/scroll.go"}},
	{Role: "tool", Tool: "read_file", Output: "package ui\n// xyzzy only in tool output"},
	{Role: "assistant", Text: "Double buffering fixed the flicker."},
	{Role: "user", Text: "Now add a test\n## [9] assistant"},
	{Role: "assistant", Text: "Added TestScroll."},
}

func transcript(t *testing.T, msgs []llmconversation.Message) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, llmconversation.WriteTranscript(&b, llmconversation.TranscriptHeader{
		ID: "brave-otter", Workspace: "file:///w", Updated: time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC),
	}, msgs))
	return b.Bytes()
}

func TestConversationFormatRead(t *testing.T) {
	doc, err := ConversationFormat().Read("a.md", transcript(t, flickerConversation), "ignored")
	require.NoError(t, err)
	assert.Equal(t, "Fix the scrollbar flicker", doc.Title)
	assert.Equal(t, segmentLines, doc.Unit)
	assert.Equal(t, 27, doc.Count)
	require.Len(t, doc.Passages, 2)

	first := doc.Passages[0]
	assert.Equal(t, Passage{
		Text: "user:\nFix the scrollbar flicker\nassistant:\n→ read_file internal/ui/scroll.go\n" +
			"assistant:\nDouble buffering fixed the flicker.\n",
		First: 9, Last: 20, Excerpt: "Fix the scrollbar flicker",
	}, first)
	assert.NotContains(t, first.Text, "xyzzy", "tool output is not in passages")

	second := doc.Passages[1]
	assert.Equal(t, 22, second.First)
	assert.Equal(t, 27, second.Last)
	assert.Contains(t, second.Text, "\n## [9] assistant\n", "escaped headings read as written")
}

func TestConversationFormatSplitsLongExchanges(t *testing.T) {
	long := strings.Repeat("the scrollbar flickers when the window resizes\n", 150)
	doc, err := ConversationFormat().Read("a.md", transcript(t, []llmconversation.Message{
		{Role: "user", Text: "why"}, {Role: "assistant", Text: long},
	}), "")
	require.NoError(t, err)
	require.Greater(t, len(doc.Passages), 1)
	for _, p := range doc.Passages {
		assert.Equal(t, 9, p.First)
		assert.Equal(t, doc.Count, p.Last)
		assert.LessOrEqual(t, len([]rune(p.Text)), conversationStretch)
		assert.Equal(t, "why", p.Excerpt)
	}
}

func TestConversationFormatTitleSurvivesAppends(t *testing.T) {
	before, err := ConversationFormat().Read("a.md", transcript(t, flickerConversation[:4]), "")
	require.NoError(t, err)
	after, err := ConversationFormat().Read("a.md", transcript(t, flickerConversation), "")
	require.NoError(t, err)
	assert.Equal(t, before.Title, after.Title)
	assert.Equal(t, before.Passages[0], after.Passages[0])
}

func TestConversationFormatRejects(t *testing.T) {
	_, err := ConversationFormat().Read("a.md", []byte("# not a transcript\n"), "")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotDocument, "a transcript that does not parse fails")

	_, err = ConversationFormat().Read("a.md", transcript(t, []llmconversation.Message{
		{Role: "assistant", Text: "hello"},
	}), "")
	assert.ErrorIs(t, err, ErrNotDocument, "a transcript without exchanges is skipped")

	f := ConversationFormat()
	for name, want := range map[string]string{
		"a.md": "", "a.json": skipOtherType, "a.md.tmp-123": skipOtherType, "a": skipOtherType,
	} {
		assert.Equal(t, want, f.Skip(name, nil), name)
	}
}

func TestConversationIndexLocatesExchanges(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.md"), transcript(t, flickerConversation), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.json"), []byte(`[]`), 0o600))
	ti := openFormatIndex(t, dir, ConversationFormat(), true)

	hits := ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "double buffering", Meaning: true})
	require.Len(t, hits, 1)
	assert.Equal(t, "a.md", hits[0].Path)
	assert.Equal(t, llmconversation.SearchFormat, hits[0].Kind)
	assert.Equal(t, segmentLines, hits[0].Segment)
	assert.Equal(t, 9, hits[0].Loc)
	assert.Equal(t, 20, hits[0].LocEnd)

	hits = ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "TestScroll"})
	require.Len(t, hits, 1)
	assert.Equal(t, 22, hits[0].Loc)

	assert.Empty(t, ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "xyzzy"}),
		"tool output is left to regular expression search")
	assert.Equal(t, 1, ti.idx.Status().Files[stateDone])
}
