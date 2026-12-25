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
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// TranscriptVersion changes whenever WriteTranscript's output changes, so
// that the backfill rewrites transcripts written the old way.
const TranscriptVersion = 1

// SearchFormat is the searchapi.Directory Format of a directory of
// transcripts. Its results locate exchanges by line: Segment is "lines", and
// Loc and LocEnd are the exchange's first and last lines in the transcript.
const SearchFormat = "rune-conversations"

// titleLimit is the most runes of a transcript's title.
const titleLimit = 120

// headingPrefix starts every section heading; message lines that start
// with it are escaped.
const headingPrefix = "## ["

// ErrNotTranscript is reported by ReadTranscript for a file whose header
// does not parse.
var ErrNotTranscript = errors.New("llmconversation: not a transcript")

// TranscriptHeader is what a transcript says about its conversation.
type TranscriptHeader struct {
	ID, Workspace, Title string
	Updated              time.Time
	// Version is the TranscriptVersion that wrote the transcript; WriteTranscript
	// ignores it.
	Version int
}

// Title is the default title of a conversation: its first user message's
// first line, cut to 120 runes; empty when no user message has text.
func Title(msgs []Message) string {
	for _, m := range msgs {
		if opens(m) {
			line, _, _ := strings.Cut(strings.TrimSpace(m.Text), "\n")
			return clip(strings.TrimSpace(line), titleLimit)
		}
	}
	return ""
}

// WriteTranscript writes msgs as a line-oriented Markdown transcript: a
// header, then one section per message headed "## [N] role", where N is
// the message's 1-based position in the session. Message text lines that
// would read as a section heading are escaped with a leading backslash.
// An empty h.Title is Title(msgs), or the ID when that is empty too.
//
// The header has a fixed number of lines, so the sections of a session
// that grows keep their lines.
func WriteTranscript(w io.Writer, h TranscriptHeader, msgs []Message) error {
	bw := bufio.NewWriter(w)
	title := oneLine(h.Title)
	if title == "" {
		title = cmp.Or(Title(msgs), oneLine(h.ID))
	}
	fmt.Fprintf(bw, "---\nconversation: %s\nworkspace: %s\nupdated: %s\ntranscript: %d\n---\n# %s\n",
		oneLine(h.ID), oneLine(h.Workspace), h.Updated.UTC().Format(time.RFC3339), TranscriptVersion, title)
	for i, m := range msgs {
		fmt.Fprintf(bw, "\n%s%d] %s", headingPrefix, i+1, cmp.Or(oneLine(m.Role), "unknown"))
		if m.Tool != "" {
			fmt.Fprintf(bw, " %s", oneLine(m.Tool))
		}
		_ = bw.WriteByte('\n')
		writeLines(bw, m.Text)
		for _, t := range m.Tools {
			writeLines(bw, t)
		}
		writeLines(bw, m.Output)
	}
	return bw.Flush()
}

func writeLines(w *bufio.Writer, s string) {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return
	}
	for line := range strings.SplitSeq(s, "\n") {
		if strings.HasPrefix(line, headingPrefix) {
			_ = w.WriteByte('\\')
		}
		_, _ = w.WriteString(line)
		_ = w.WriteByte('\n')
	}
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// A TranscriptMessage is where message N is in a transcript: its heading
// is line First and its last line is Last.
type TranscriptMessage struct {
	N           int
	Role, Tool  string
	First, Last int
}

// ReadTranscript returns a transcript's header and where each message is.
// It reads headings only, so it is cheap on large transcripts. A header
// that does not parse is ErrNotTranscript.
func ReadTranscript(r io.Reader) (TranscriptHeader, []TranscriptMessage, error) {
	lr := lineReader{r: bufio.NewReaderSize(r, 64<<10)}
	h, err := readHeader(&lr)
	if err != nil {
		return TranscriptHeader{}, nil, err
	}
	var msgs []TranscriptMessage
	for {
		line, err := lr.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return h, msgs, err
		}
		m, ok := parseHeading(line)
		if !ok {
			continue
		}
		m.First = lr.n
		if len(msgs) > 0 {
			msgs[len(msgs)-1].Last = lr.n - 2
		}
		msgs = append(msgs, m)
	}
	if len(msgs) > 0 {
		msgs[len(msgs)-1].Last = lr.n
	}
	return h, msgs, nil
}

// ReadTranscriptHeader reads only a transcript's header.
func ReadTranscriptHeader(r io.Reader) (TranscriptHeader, error) {
	lr := lineReader{r: bufio.NewReaderSize(r, 4<<10)}
	return readHeader(&lr)
}

func readHeader(lr *lineReader) (TranscriptHeader, error) {
	var h TranscriptHeader
	bad := func(why string) (TranscriptHeader, error) {
		return TranscriptHeader{}, fmt.Errorf("%w: line %d: %s", ErrNotTranscript, lr.n, why)
	}
	if line, err := lr.next(); err != nil || line != "---" {
		return bad("no front matter")
	}
	for {
		line, err := lr.next()
		if err != nil {
			return bad("front matter does not end")
		}
		if line == "---" {
			break
		}
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			key, value = strings.TrimSuffix(line, ":"), ""
		}
		switch key {
		case "conversation":
			h.ID = value
		case "workspace":
			h.Workspace = value
		case "updated":
			if h.Updated, err = time.Parse(time.RFC3339, value); err != nil {
				return bad("updated: " + err.Error())
			}
		case "transcript":
			if h.Version, err = strconv.Atoi(value); err != nil {
				return bad("transcript: " + err.Error())
			}
		}
	}
	line, err := lr.next()
	if err != nil || !strings.HasPrefix(line, "# ") {
		return bad("no title")
	}
	h.Title = strings.TrimPrefix(line, "# ")
	if h.ID == "" || h.Version == 0 {
		return bad("no conversation or transcript version")
	}
	return h, nil
}

// parseHeading parses "## [N] role" and "## [N] tool name".
func parseHeading(line string) (TranscriptMessage, bool) {
	rest, ok := strings.CutPrefix(line, headingPrefix)
	if !ok {
		return TranscriptMessage{}, false
	}
	num, rest, ok := strings.Cut(rest, "] ")
	if !ok {
		return TranscriptMessage{}, false
	}
	n, err := strconv.Atoi(num)
	if err != nil || n < 1 {
		return TranscriptMessage{}, false
	}
	role, tool, _ := strings.Cut(rest, " ")
	return TranscriptMessage{N: n, Role: role, Tool: tool}, true
}

// lineReader reads lines, keeping only the first lineKeep bytes of each:
// tool output can hold lines of megabytes, and headings are short.
type lineReader struct {
	r *bufio.Reader
	n int
}

const lineKeep = 4 << 10

func (lr *lineReader) next() (string, error) {
	var kept []byte
	read := false
	for {
		chunk, isPrefix, err := lr.r.ReadLine()
		if err != nil {
			if read {
				break
			}
			return "", err
		}
		read = true
		if room := lineKeep - len(kept); room > 0 {
			kept = append(kept, chunk[:min(room, len(chunk))]...)
		}
		if !isPrefix {
			break
		}
	}
	lr.n++
	return string(kept), nil
}
