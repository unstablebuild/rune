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
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf8"

	"unstable.build/rune/internal/llm/llmconversation"
)

const (
	// conversationStretch is the most characters of an exchange one passage
	// holds; longer exchanges are cut into several.
	conversationStretch = 3000
	maxTranscriptBytes  = 64 << 20
	// searchResultTask is EmbeddingGemma's task for general retrieval.
	searchResultTask = "search result"
)

// ConversationFormat reads Rune Agent's conversation transcripts: one
// passage per exchange, a user message and what answers it, without tool
// output. Results locate the exchange's lines in the transcript.
func ConversationFormat() Format { return conversationFormat{} }

type conversationFormat struct{}

func (conversationFormat) Name() string { return llmconversation.SearchFormat }
func (conversationFormat) Fingerprint() string {
	return fmt.Sprintf("rune-conversations1 transcript%d stretch%d",
		llmconversation.TranscriptVersion, conversationStretch)
}
func (conversationFormat) Noun() (string, string) { return "conversation", "conversations" }
func (conversationFormat) Limit(string) int64     { return maxTranscriptBytes }
func (conversationFormat) QueryTask() string      { return searchResultTask }
func (conversationFormat) Ask() bool              { return true }

func (conversationFormat) Skip(name string, _ func() (io.ReadCloser, error)) string {
	if path.Ext(name) != ".md" {
		return skipOtherType
	}
	return ""
}

func (conversationFormat) Read(_ string, data []byte, _ string) (Document, error) {
	h, msgs, err := llmconversation.ReadTranscript(bytes.NewReader(data))
	if err != nil {
		return Document{}, err
	}
	lines := splitLines(string(data))
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	doc := Document{Title: h.Title, Unit: segmentLines, Count: len(lines), Lines: len(lines)}
	for _, ex := range transcriptExchanges(msgs) {
		text, ask := exchangeText(lines, msgs[ex.first:ex.last])
		first, last := msgs[ex.first].First, msgs[ex.last-1].Last
		for _, pc := range splitExchange(text) {
			doc.Passages = append(doc.Passages, Passage{Text: pc, First: first, Last: last, Excerpt: ask})
		}
	}
	if len(doc.Passages) == 0 {
		return Document{}, fmt.Errorf("no exchanges: %w", ErrNotDocument)
	}
	return doc, nil
}

// transcriptExchange is msgs[first:last]: a user section with text and the
// sections up to the next one.
type transcriptExchange struct{ first, last int }

// transcriptExchanges finds exchanges by their user sections with text: a
// section with text has lines after its heading.
func transcriptExchanges(msgs []llmconversation.TranscriptMessage) []transcriptExchange {
	var out []transcriptExchange
	for i, m := range msgs {
		if m.Role != "user" || m.Last <= m.First {
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].last = i
		}
		out = append(out, transcriptExchange{first: i})
	}
	if len(out) > 0 {
		out[len(out)-1].last = len(msgs)
	}
	return out
}

// exchangeText is what an exchange says, its user and assistant sections
// with their tool lines, and the first line the user asked.
func exchangeText(lines []string, msgs []llmconversation.TranscriptMessage) (text, ask string) {
	var b strings.Builder
	for _, m := range msgs {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		body := lines[min(m.First, len(lines)):min(m.Last, len(lines))]
		if len(body) == 0 {
			continue
		}
		if ask == "" && m.Role == "user" {
			ask = excerpt(unescape(body[0]), excerptLimit)
		}
		b.WriteString(m.Role)
		b.WriteString(":\n")
		for _, l := range body {
			b.WriteString(unescape(l))
			b.WriteByte('\n')
		}
	}
	return b.String(), ask
}

// unescape undoes WriteTranscript's escaping of lines that read as headings.
func unescape(line string) string {
	if strings.HasPrefix(line, `\## [`) {
		return line[1:]
	}
	return line
}

// splitExchange cuts an exchange longer than conversationStretch into
// stretches of whole lines.
func splitExchange(text string) []string {
	if utf8.RuneCountInString(text) <= conversationStretch {
		return []string{text}
	}
	pieces := lines(text, conversationStretch)
	out := make([]string, len(pieces))
	for i, pc := range pieces {
		out[i] = pc.text
	}
	return out
}
