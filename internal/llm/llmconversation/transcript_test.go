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

package llmconversation

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var transcriptHeader = TranscriptHeader{
	ID: "brave-otter", Workspace: "file:///home/u/src/rune",
	Updated: time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC),
}

func writeTranscript(t *testing.T, h TranscriptHeader, msgs []Message) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, WriteTranscript(&b, h, msgs))
	return b.String()
}

func TestWriteTranscript(t *testing.T) {
	got := writeTranscript(t, transcriptHeader, decodeFile(t, "session.json"))
	want := `---
conversation: brave-otter
workspace: file:///home/u/src/rune
updated: 2026-11-27T10:00:00Z
transcript: 2
---
# Fix the scrollbar flicker

## [1] user
Fix the scrollbar flicker

## [2] assistant
→ read_file internal/ui/scroll.go

## [3] tool read_file
package ui

func scroll() {}

## [4] assistant
The flicker comes from redrawing twice.
See scroll.go.

## [5] user

## [6] assistant
Nice screenshot.

## [7] user
Now add a test

## [8] assistant
Added TestScroll.
`
	assert.Equal(t, want, got)
}

func TestWriteTranscriptEscapesHeadingsAndCutsOutput(t *testing.T) {
	msgs := []Message{
		{Role: "user", Text: "Explain this:\n## [2] assistant\nis not a heading"},
		{Role: "tool", Tool: "run_shell_command", Output: Cut(strings.Repeat("x", 5000), OutputLimit)},
	}
	got := writeTranscript(t, TranscriptHeader{ID: "id"}, msgs)
	assert.Contains(t, got, "\n\\## [2] assistant\n")
	assert.Contains(t, got, "\n… 1000 runes left out …\n")
	_, read, err := ReadTranscript(strings.NewReader(got))
	require.NoError(t, err)
	require.Len(t, read, 2)
	assert.Equal(t, TranscriptMessage{N: 2, Role: "tool", Tool: "run_shell_command", First: 14, Last: 17}, read[1])
}

func TestTitle(t *testing.T) {
	const command = "<command-message>issue-implement</command-message>\n<command-name>/issue-implement</command-name>"
	const hint = "\n<command-hint>Call the skill tool with name=\"issue-implement\" to load and run this skill.</command-hint>"
	tests := []struct {
		name string
		text []string
		want string
	}{
		{"first line of the first message", []string{"fix the flicker\nit is on Linux", "thanks"}, "fix the flicker"},
		{"long line cut", []string{strings.Repeat("x", 200)}, strings.Repeat("x", 119) + "…"},
		{"heading", []string{"## Fix the flicker\nit is on Linux"}, "Fix the flicker"},
		{"issue number", []string{"#254 is back"}, "#254 is back"},
		{"command", []string{command + hint, "proceed"}, "/issue-implement"},
		{"command with arguments", []string{command + "\nRUNE-441" + hint}, "/issue-implement RUNE-441"},
		{"command with lines of arguments", []string{command + "\nthe chat\nhangs" + hint}, "/issue-implement the chat hangs"},
		{"after a compaction", []string{CompactSummaryPrefix + "summary", CompactStepsNote, "add a test"}, "add a test"},
		{"after a plan", []string{PlanApprovedPrefix + "/p.md\n\n# Plan", CompactResumePrefix + "state", "ship it"}, "ship it"},
		{"nothing the user wrote", []string{CompactSummaryPrefix + "summary"}, ""},
		{"no messages", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msgs := []Message{{Role: "system", Text: "be nice"}}
			for _, text := range tt.text {
				msgs = append(msgs, Message{Role: "user", Text: text}, Message{Role: "assistant", Text: "ok"})
			}
			assert.Equal(t, tt.want, Title(msgs))
		})
	}
}

func TestReadTranscript(t *testing.T) {
	msgs := decodeFile(t, "session.json")
	h, read, err := ReadTranscript(strings.NewReader(writeTranscript(t, transcriptHeader, msgs)))
	require.NoError(t, err)
	want := transcriptHeader
	want.Title, want.Version = "Fix the scrollbar flicker", TranscriptVersion
	assert.Equal(t, want, h)
	assert.Equal(t, []TranscriptMessage{
		{N: 1, Role: "user", First: 9, Last: 10},
		{N: 2, Role: "assistant", First: 12, Last: 13},
		{N: 3, Role: "tool", Tool: "read_file", First: 15, Last: 18},
		{N: 4, Role: "assistant", First: 20, Last: 22},
		{N: 5, Role: "user", First: 24, Last: 24},
		{N: 6, Role: "assistant", First: 26, Last: 27},
		{N: 7, Role: "user", First: 29, Last: 30},
		{N: 8, Role: "assistant", First: 32, Last: 33},
	}, read)
}

func TestTranscriptOfGrownSessionKeepsEarlierLines(t *testing.T) {
	msgs := decodeFile(t, "session.json")
	before := writeTranscript(t, transcriptHeader, msgs[:4])
	grown := transcriptHeader
	grown.Updated = grown.Updated.Add(time.Hour)
	after := writeTranscript(t, grown, msgs)
	beforeLines, afterLines := strings.Split(before, "\n"), strings.Split(after, "\n")
	for i, line := range beforeLines {
		if strings.HasPrefix(line, "updated: ") || i == len(beforeLines)-1 {
			continue
		}
		assert.Equal(t, line, afterLines[i], "line %d", i+1)
	}
}

func TestReadTranscriptLongLines(t *testing.T) {
	msgs := []Message{
		{Role: "user", Text: "go"},
		{Role: "tool", Tool: "x", Output: strings.Repeat("y", 1<<20)},
		{Role: "assistant", Text: "done"},
	}
	_, read, err := ReadTranscript(strings.NewReader(writeTranscript(t, TranscriptHeader{ID: "id"}, msgs)))
	require.NoError(t, err)
	require.Len(t, read, 3)
	assert.Equal(t, 15, read[2].First)
}

func TestReadTranscriptErrors(t *testing.T) {
	valid := writeTranscript(t, transcriptHeader, nil)
	for name, in := range map[string]string{
		"empty":             "",
		"no front matter":   "# title\n",
		"unterminated":      "---\nconversation: a\ntranscript: 2\n",
		"bad time":          strings.Replace(valid, "2026-11-27T10:00:00Z", "yesterday", 1),
		"bad version":       strings.Replace(valid, "transcript: 2", "transcript: one", 1),
		"no title":          strings.Replace(valid, "# brave-otter", "brave-otter", 1),
		"no conversation":   strings.Replace(valid, "conversation: brave-otter", "conversation:", 1),
		"not a transcript ": "hello\nworld\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := ReadTranscript(strings.NewReader(in))
			assert.ErrorIs(t, err, ErrNotTranscript)
		})
	}
	h, err := ReadTranscriptHeader(strings.NewReader(valid))
	require.NoError(t, err)
	assert.Equal(t, "brave-otter", h.Title, "untitled conversations are titled by ID")
}

func TestTranscriptExchange(t *testing.T) {
	exchange := []Message{
		{Role: "user", Text: "Why does the scrollbar flicker?"},
		{Role: "assistant", Tools: []string{"→ read_file scroll.go"}},
		{Role: "tool", Tool: "read_file", Output: "func scroll() {}"},
		{Role: "assistant", Text: "It redraws twice."},
	}
	read := func(msgs []Message) ([]string, []TranscriptMessage) {
		text := writeTranscript(t, transcriptHeader, msgs)
		_, read, err := ReadTranscript(strings.NewReader(text))
		require.NoError(t, err)
		return strings.Split(strings.TrimSuffix(text, "\n"), "\n"), read
	}

	lines, msgs := read(exchange)
	text, fp := TranscriptExchange(lines, msgs, msgs[0].First, msgs[3].Last)
	assert.Equal(t, strings.Join([]string{
		"## [1] user", "Why does the scrollbar flicker?", "",
		"## [2] assistant", "→ read_file scroll.go", "",
		"(read_file output, lines 15–16)", "",
		"## [4] assistant", "It redraws twice.",
	}, "\n"), text, "tool output is one line")
	assert.NotZero(t, fp)

	forked := append([]Message{{Role: "user", Text: "Earlier"}, {Role: "assistant", Text: "Sure."}}, exchange...)
	lines, msgs = read(forked)
	_, again := TranscriptExchange(lines, msgs, msgs[2].First, msgs[5].Last)
	assert.Equal(t, fp, again, "the exchange has its fingerprint wherever it is")

	_, none := TranscriptExchange(lines, msgs, 1, msgs[0].First-1)
	assert.Zero(t, none, "the header is no exchange")

	m, ok := MessageAt(msgs, msgs[3].First+1)
	require.True(t, ok)
	assert.Equal(t, 4, m.N)
	_, ok = MessageAt(msgs, 1)
	assert.False(t, ok, "the header is in no message")
}
