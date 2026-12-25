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

package agentsearch

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"unstable.build/rune/internal/handler/locationsearch"
	"unstable.build/rune/internal/llm/llmconversation"
)

var (
	conversations = corpus{command: ConversationsName, one: "conversation", many: "conversations", conversations: true}
	memories      = corpus{command: MemoriesName, one: "memory", many: "memories"}
)

func TestCorpusRead(t *testing.T) {
	dir := t.TempDir()
	chat := readDoc(t, conversations, writeTranscript(t, dir, "chat", scrollbarChat))
	assert.Equal(t, "Fix the scrollbar flicker", chat.name)
	assert.Equal(t, "updated "+updated.Local().Format(time.DateOnly), chat.detail)
	assert.Len(t, chat.msgs, len(scrollbarChat))
	assert.Equal(t, "Fix the scrollbar flicker", chat.lines[9], "lines are 0-based")

	memory := readDoc(t, memories, writeFile(t, dir, "commit_style.go", commitStyleMemory))
	assert.Equal(t, document{
		path: memory.path, name: "commit-style", detail: "user-preference, git-workflow",
		summary: "Subjects start with an allowed verb.",
	}, memory)

	for _, tt := range []struct {
		name string
		c    corpus
		data string
	}{
		{"not a transcript", conversations, "# notes\n"},
		{"the memory engine", memories, "package main\n\nfunc main() {}\n"},
	} {
		_, ok := tt.c.read("/x/engine.go", []byte(tt.data))
		assert.False(t, ok, tt.name)
	}
}

func TestCorpusMeaningResult(t *testing.T) {
	dir := t.TempDir()
	chat := readDoc(t, conversations, writeTranscript(t, dir, "chat", scrollbarChat))
	fork := readDoc(t, conversations, writeTranscript(t, dir, "fork",
		append([]llmconversation.Message{{Role: "user", Text: "Earlier"}, {Role: "assistant", Text: "Sure."}}, scrollbarChat...)))
	hit := searchapi.SemanticResult{
		Path: "chat.md", Segment: "lines", Loc: 9, LocEnd: 22, Score: 0.8, Z: 2.5, Cosine: 0.6, KeywordRank: 1,
		Excerpt: "Fix the «scrollbar» flicker",
	}
	gist, res, fp := conversations.meaningResult(chat, hit)
	assert.Equal(t, "Fix the scrollbar flicker", gist, "the entry shows the exchange's question")
	assert.Equal(t, result{location: chat.path + ":9", ann: locationsearch.Annotation{
		Status: "score 0.80 · meaning z 2.50 cos 0.60 · words #1",
		Detail: "lines 9–22 · " + chat.detail, First: 9, Last: 22, Terms: []string{"scrollbar"},
	}}, res)
	require.NotZero(t, fp)

	_, forked, forkFP := conversations.meaningResult(fork, searchapi.SemanticResult{Loc: 15, LocEnd: 28, Focus: 20})
	assert.Equal(t, fp, forkFP, "a fork's copy of the exchange is the same exchange")
	assert.Equal(t, fork.path+":20", forked.location, "the focus is where the entry opens")

	memory := readDoc(t, memories, writeFile(t, dir, "commit_style.go", commitStyleMemory))
	gist, res, fp = memories.meaningResult(memory, searchapi.SemanticResult{Score: 1, Segment: "memory", Loc: 1, LocEnd: 1})
	assert.Equal(t, "Subjects start with an allowed verb.", gist)
	assert.Equal(t, result{location: memory.path + ":1", ann: locationsearch.Annotation{
		Status: "score 1.00", Detail: "user-preference, git-workflow",
	}}, res)
	assert.Zero(t, fp)
}

func TestCorpusRegexpResult(t *testing.T) {
	dir := t.TempDir()
	chat := readDoc(t, conversations, writeTranscript(t, dir, "chat", scrollbarChat))
	tests := []struct {
		name string
		c    corpus
		m    searchapi.RegexpResult
		want result
	}{{
		name: "a line of a message",
		c:    conversations,
		m:    searchapi.RegexpResult{Line: 21, Text: "The flicker comes from redrawing twice.", Spans: [][2]int{{4, 11}}},
		want: result{location: chat.path + ":21:5", ann: locationsearch.Annotation{
			First: 21, Last: 21, Detail: "message 4 assistant · line 21", Terms: []string{"flicker"},
		}},
	}, {
		name: "a line of a tool's output",
		c:    conversations,
		m:    searchapi.RegexpResult{Line: 16, Text: "package ui", Spans: [][2]int{{0, 7}}},
		want: result{location: chat.path + ":16:1", ann: locationsearch.Annotation{
			First: 16, Last: 16, Detail: "message 3 tool read_file · line 16", Terms: []string{"package"},
		}},
	}, {
		name: "the header",
		c:    conversations,
		m:    searchapi.RegexpResult{Line: 7, Text: "# Fix the scrollbar flicker"},
		want: result{location: chat.path + ":7:1", ann: locationsearch.Annotation{
			First: 7, Last: 7, Detail: "header · line 7",
		}},
	}, {
		name: "a memory",
		c:    memories,
		m:    searchapi.RegexpResult{Line: 9, Text: "\treturn \"Subjects\"", Spans: [][2]int{{9, 17}}},
		want: result{location: chat.path + ":9:10", ann: locationsearch.Annotation{
			First: 9, Last: 9, Detail: "line 9", Terms: []string{"Subjects"},
		}},
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.c.regexpResult(&chat, tt.m))
		})
	}
}

func TestEntryText(t *testing.T) {
	long := strings.Repeat("é", nameWidth+5)
	assert.Equal(t, "commit-style · Subjects start", entryText("commit-style", "Subjects start"))
	assert.Equal(t, "commit-style", entryText("commit-style", ""))
	assert.Equal(t, "Fix it", entryText("Fix it", "Fix it"), "a question that is the title shows once")
	assert.Equal(t, strings.Repeat("é", nameWidth-1)+"… · x", entryText(long, "x"))
	assert.Equal(t, "indented", shown("\t  indented  "))
	assert.Equal(t, strings.Repeat("a", maxShown)+"…", shown(strings.Repeat("a", maxShown+10)))
}

func readDoc(t *testing.T, c corpus, path string) document {
	t.Helper()
	doc, ok := c.read(path, []byte(readString(t, path)))
	require.True(t, ok)
	return doc
}
