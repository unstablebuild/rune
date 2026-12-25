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
	"bytes"
	"cmp"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"unstable.build/rune/internal/handler/locationsearch"
	"unstable.build/rune/internal/llm/llmconversation"
	"unstable.build/rune/internal/llm/llmmemory"
)

// nameWidth is the most runes of a conversation's title or a memory's ID
// that an entry shows.
const nameWidth = 60

// maxShown is how many bytes of a matching line its entry shows at most.
const maxShown = 240

// corpus is a directory a command searches, and how it reads the files
// its results are in.
type corpus struct {
	command string
	dir     searchapi.Directory
	// include limits a search by regular expression to the files that may
	// hold a conversation or a memory.
	include []string
	// one and many name what it holds.
	one, many string
	// conversations is set for transcripts, and unset for memories.
	conversations bool
}

// document is what the entries of a file's results say about it.
type document struct {
	// path is the file's absolute path.
	path string
	// name leads the entries: a conversation's title or a memory's ID.
	name string
	// detail is when a conversation was updated, or a memory's categories.
	detail string
	// summary is the first line of a memory's content.
	summary string
	// msgs are where a transcript's messages are, and lines its lines.
	msgs  []llmconversation.TranscriptMessage
	lines []string
}

func (c corpus) noun(n int) string { return plural(n, c.one, c.many) }

// read returns the document at path, whose content is data; false when it
// holds no conversation or memory, such as the memory module's engine.
func (c corpus) read(path string, data []byte) (document, bool) {
	doc := document{path: path}
	if !c.conversations {
		m, err := llmmemory.Parse(filepath.Base(path), data)
		if err != nil {
			return document{}, false
		}
		doc.name, doc.detail = m.ID, strings.Join(m.Categories, ", ")
		doc.summary, _, _ = strings.Cut(strings.TrimSpace(m.Content), "\n")
		return doc, true
	}
	h, msgs, err := llmconversation.ReadTranscript(bytes.NewReader(data))
	if err != nil {
		return document{}, false
	}
	doc.name, doc.detail = cmp.Or(h.Title, h.ID), "updated "+h.Updated.Local().Format(time.DateOnly)
	doc.msgs = msgs
	doc.lines = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	return doc, true
}

// meaningResult describes hit, a result in doc: what its entry shows after
// doc's name, where it points, and the fingerprint of the exchange it is in;
// 0 for a memory.
func (c corpus) meaningResult(doc document, hit searchapi.SemanticResult) (string, result, uint64) {
	a := locationsearch.Annotation{Status: score(hit), Detail: doc.detail, Terms: marked(hit.Excerpt)}
	if !c.conversations {
		return doc.summary, result{location: doc.path + ":1", ann: a}, 0
	}
	first, last := max(hit.Loc, 1), min(max(hit.LocEnd, hit.Loc), len(doc.lines))
	_, fp := llmconversation.TranscriptExchange(doc.lines, doc.msgs, first, last)
	a.First, a.Last = first, last
	a.Detail = fmt.Sprintf("lines %d–%d · %s", first, last, doc.detail)
	gist := cmp.Or(userLine(doc, first, last), shown(hit.Text))
	return gist, result{location: fmt.Sprintf("%s:%d", doc.path, cmp.Or(hit.Focus, first)), ann: a}, fp
}

// regexpResult describes m, a matching line of doc.
func (c corpus) regexpResult(doc *document, m searchapi.RegexpResult) result {
	col := 1
	if len(m.Spans) > 0 {
		col += utf8.RuneCountInString(m.Text[:m.Spans[0][0]])
	}
	a := locationsearch.Annotation{First: m.Line, Last: m.Line, Detail: fmt.Sprintf("line %d", m.Line)}
	for _, s := range m.Spans {
		a.Terms = append(a.Terms, m.Text[s[0]:s[1]])
	}
	if c.conversations {
		where := "header"
		if msg, ok := llmconversation.MessageAt(doc.msgs, m.Line); ok {
			where = fmt.Sprintf("message %d %s", msg.N, msg.Role)
			if msg.Tool != "" {
				where += " " + msg.Tool
			}
		}
		a.Detail = where + " · " + a.Detail
	}
	return result{location: fmt.Sprintf("%s:%d:%d", doc.path, m.Line, col), ann: a}
}

// userLine is the first line of the first user message that starts within
// lines first..last of doc; "" when none does.
func userLine(doc document, first, last int) string {
	for _, m := range doc.msgs {
		if m.First < first || m.First > last || m.Role != string(llmapi.RoleUser) {
			continue
		}
		for i := m.First; i < m.Last && i < len(doc.lines); i++ {
			if line := shown(doc.lines[i]); line != "" {
				return line
			}
		}
	}
	return ""
}

// score says how hit ranked.
func score(hit searchapi.SemanticResult) string {
	parts := []string{"score " + strconv.FormatFloat(hit.Score, 'f', 2, 64)}
	if hit.Cosine != 0 {
		parts = append(parts, fmt.Sprintf("meaning z %.2f cos %.2f", hit.Z, hit.Cosine))
	}
	if hit.KeywordRank > 0 {
		parts = append(parts, fmt.Sprintf("words #%d", hit.KeywordRank))
	}
	return strings.Join(parts, " · ")
}

// marked returns the «marked» words of an excerpt.
func marked(excerpt string) []string {
	var words []string
	for {
		_, rest, ok := strings.Cut(excerpt, "«")
		if !ok {
			return words
		}
		word, after, ok := strings.Cut(rest, "»")
		if !ok {
			return words
		}
		if word != "" {
			words = append(words, word)
		}
		excerpt = after
	}
}

// entryText is the entry of a result in a document named name: the name,
// cut short, then text unless it is the name.
func entryText(name, text string) string {
	shortName := name
	if r := []rune(name); len(r) > nameWidth {
		shortName = string(r[:nameWidth-1]) + "…"
	}
	if text == "" || text == name {
		return shortName
	}
	return shortName + " · " + text
}

// shown is what an entry shows of a line.
func shown(line string) string {
	line = strings.TrimSpace(line)
	if len(line) <= maxShown {
		return line
	}
	cut := maxShown
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + "…"
}
