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

package agentenv

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// maxTitleRunes bounds the titles and commands Summary shows.
const maxTitleRunes = 80

// TimeLayout is how a description shows when its operation ran: to the
// second, so that two runs of a command tell apart, in local time.
const TimeLayout = "Jan 2 15:04:05"

// Summary describes d in one line, starting with its ID, such as
// `d12 · "the failing test" · process "go test ./..." exit 1 · 40 lines ·
// error · Jan 2 15:04:05`.
func Summary(d Descriptor) string {
	var b strings.Builder
	b.WriteString(d.ID)
	b.WriteString(" · ")
	b.WriteString(Describe(d))
	return b.String()
}

// Describe is Summary without the ID: the subject, quoted, what the
// document holds, flags, and when its operation ran.
func Describe(d Descriptor) string {
	var parts []string
	if d.Subject != "" {
		parts = append(parts, strconv.Quote(d.Subject))
	}
	parts = append(parts, what(d))
	switch {
	case d.Process != nil:
		parts = append(parts, plural(d.Lines, "line"))
		if d.Items > 0 {
			parts = append(parts, plural(d.Items, "diagnostic"))
		}
	case d.Items > 0:
		parts = append(parts, plural(d.Items, "item"))
	case d.Source == nil:
		parts = append(parts, plural(d.Lines, "line"))
	}
	if d.IsError {
		parts = append(parts, "error")
	}
	if d.Partial != "" {
		parts = append(parts, "partial: "+d.Partial)
	}
	if d.Expired {
		parts = append(parts, "expired")
	}
	if d.Withheld != "" {
		parts = append(parts, "withheld")
	}
	if d.Origin.ImportedFrom != "" {
		parts = append(parts, "shared from "+d.Origin.ImportedFrom)
	}
	if t := d.Origin.Time; !t.IsZero() {
		parts = append(parts, t.In(time.Local).Format(TimeLayout))
	}
	return strings.Join(parts, " · ")
}

func what(d Descriptor) string {
	switch {
	case d.Source != nil:
		s := d.Source
		span := "whole file"
		switch {
		case s.EndLine < s.StartLine:
			span = "no lines"
		case !s.Full():
			span = fmt.Sprintf("L%d–%d", s.StartLine, s.EndLine)
		}
		return fmt.Sprintf("source %s %s of %s", s.Path, span, plural(s.FileLines, "line"))
	case d.Process != nil:
		p := d.Process
		state := string(p.State)
		switch {
		case p.State == ProcessExited && p.ExitCode != nil:
			state = "exit " + strconv.Itoa(*p.ExitCode)
		case p.State == ProcessSignaled && p.Signal != "":
			state = "killed by " + p.Signal
		case p.State == ProcessRunning && p.Session != 0:
			state = fmt.Sprintf("running as session %d", p.Session)
		}
		return fmt.Sprintf("process %q %s", clip(p.Command), state)
	}
	title := clip(d.Title)
	if title == "" {
		title = d.Origin.Tool
	}
	if d.Kind == KindText || title == "" {
		return strings.TrimSpace(string(d.Kind) + " " + title)
	}
	return string(d.Kind) + " " + title
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(n) + " " + unit + "s"
}

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= maxTitleRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxTitleRunes-1]) + "…"
}

// Trailer is the line that follows a result the model sees whole: it
// names the document that keeps it.
func Trailer(d Descriptor) string { return "[" + d.ID + "]" }

// ShortenedFooter is the line that follows a result the model sees only
// part of.
func ShortenedFooter(d Descriptor, tokens, lines int) string {
	return fmt.Sprintf("[%s · shortened from %d tokens, %s; document_read id=%s reads the rest]",
		d.ID, tokens, plural(lines, "line"), d.ID)
}

// OmittedLines marks the lines of document d that a shortened result left
// out, numbered as d numbers them.
func OmittedLines(d Descriptor, from, to int) string {
	return fmt.Sprintf("…[lines %d–%d omitted; document_read id=%s start_line=%d end_line=%d reads them]…",
		from, to, d.ID, from, to)
}

// OmittedBytes marks bytes a shortened result left out when its lines are
// not the document's.
func OmittedBytes(d Descriptor, n int) string {
	return fmt.Sprintf("…[%d bytes omitted; document_read id=%s reads them]…", n, d.ID)
}

// Masked is what a compaction leaves of a result it masks: what the
// document is and how to read it.
func Masked(d Descriptor, tokens int) string {
	return fmt.Sprintf("[%s masked · %s · %d tokens; document_read id=%s reads it]",
		d.ID, Describe(d), tokens, d.ID)
}

var resultIDPattern = regexp.MustCompile(`^\[(` + DocumentPrefix + `[1-9][0-9]*)[\] ]`)

// ResultID returns the ID of the document that a result the model was
// shown names in its last line, as Trailer, ShortenedFooter and Masked
// write it.
func ResultID(content string) (string, bool) {
	last := content
	if i := strings.LastIndexByte(strings.TrimRight(content, "\n"), '\n'); i >= 0 {
		last = content[i+1:]
	}
	m := resultIDPattern.FindStringSubmatch(strings.TrimSpace(last))
	if m == nil {
		return "", false
	}
	return m[1], true
}

// NumberLines renders lines as the model reads files: each prefixed with
// "L<number>: ", starting at first.
func NumberLines(lines []string, first int) string {
	var b strings.Builder
	for i, l := range lines {
		fmt.Fprintf(&b, "L%d: %s\n", first+i, l)
	}
	return b.String()
}
