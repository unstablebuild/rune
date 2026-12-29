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

package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/internal/agentenv"
)

const (
	// DefaultMaxToolOutputBytes is the default maximum size for tool output
	// before middle-out truncation is applied (~10k tokens).
	DefaultMaxToolOutputBytes = 40_000

	// DefaultMaxLineBytes is the default maximum size for a single line
	// in tool output (e.g. read_file). Lines exceeding this are truncated
	// at a UTF-8 character boundary with a "…" suffix.
	DefaultMaxLineBytes = 500
)

// MaxToolResultBytes is the per-result ceiling enforced before a tool result
// is appended to the conversation. It sits well under the 16 MiB host gRPC
// cap so a single oversized result can never wedge the agent loop. Capping at
// creation time is cache-safe: it never rewrites already-sent history.
const MaxToolResultBytes = 8 * 1024 * 1024

// capToolResult bounds the size of a tool result in place. Textual content is
// middle-out truncated to maxOutput regardless of success or error, and any
// oversized image part is replaced with a short text placeholder.
func capToolResult(r *ToolResult, maxOutput int) {
	r.Content = TruncateMiddle(r.Content, maxOutput)
	capToolImages(r)
}

// capToolImages replaces any oversized image part of a tool result with a
// short text placeholder.
func capToolImages(r *ToolResult) {
	for i := range r.MultiContent {
		p := &r.MultiContent[i]
		if len(p.ImageURL) > MaxToolResultBytes {
			n := len(p.ImageURL)
			*p = llmapi.ContentPart{
				Type: llmapi.ContentPartTypeText,
				Text: fmt.Sprintf("[image omitted: %d bytes exceeds limit]", n),
			}
		}
	}
}

// shownOutputTokens is the size above which the model is shown only the
// head and tail of a tool result that has a document. Shortening is cheap
// to undo: the document holds the rest, which the agent reads on demand.
// A read of the lines the model asked for is exempt: it bounded the read
// itself, and shortening it only makes the model ask again in smaller
// pieces.
const shownOutputTokens = 1000

// shapeToolResult shortens the textual content of a tool result that has a
// document to shownOutputTokens, unless it reads a range the model asked
// for, then caps it to maxOutput. A result with a document ends with a line
// that names it: whole, as a trailer, and shortened, as a footer that says
// how to read the rest. The read observation is dropped when the content is
// cut, since it no longer covers what the model sees.
func shapeToolResult(r *ToolResult, maxOutput int) {
	full := r.Content
	cut := false
	if d := r.Descriptor; d != nil {
		trailer := agentenv.Trailer(*d)
		asked := d.Source != nil && d.Source.RequestedEnd > 0
		switch {
		case !asked && estimateTokens(r.Content) > shownOutputTokens:
			r.Content = shortenOutput(r.Content, *d, r.ContentLine, min(shownOutputTokens*4, maxOutput))
			cut = true
		case len(r.Content)+len(trailer)+1 > maxOutput:
			r.Content = shortenOutput(r.Content, *d, r.ContentLine, maxOutput)
			cut = true
		case r.Content == "":
			r.Content = trailer
		default:
			r.Content += "\n" + trailer
		}
	}
	capToolResult(r, maxOutput)
	if cut || (r.Descriptor == nil && r.Content != full) {
		r.ReadObservation = nil
	}
}

// shortenOutput fits s, the content of a result whose document is d, in
// about budget bytes: its head and tail. The marker in place
// of what it omits names the lines of d they show when contentLine, the
// line of d that s starts with, is known, so that document_read can read
// exactly them, and the footer tells the model how to read the rest.
// Fitting the budget, including maxOutput, keeps the cap from cutting the
// marker out.
func shortenOutput(s string, d agentenv.Descriptor, contentLine, budget int) string {
	lines := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		lines++
	}
	footer := "\n" + agentenv.ShortenedFooter(d, estimateTokens(s), lines)
	// The omitted lines are those after the head's last line break and
	// before the tail's first line, numbered as d numbers them. Lines s
	// shows past the document's, such as a command's exit status, are
	// not the document's to name.
	marker := func(from, to int) string {
		first := max(contentLine+strings.Count(s[:from], "\n"), d.FirstLine())
		last := min(contentLine+strings.Count(s[:to], "\n")-1, d.LastLine())
		if to > from && !strings.HasSuffix(s[:to], "\n") {
			// The omitted part ends inside a line, which is then one of
			// those to read.
			last = min(last+1, d.LastLine())
		}
		if contentLine == 0 || first > last {
			return "\n" + agentenv.OmittedBytes(d, to-from)
		}
		return "\n" + agentenv.OmittedLines(d, first, last)
	}
	widest := "\n" + agentenv.OmittedLines(d, d.LastLine()+lines, d.LastLine()+lines)
	room := max(budget-len(footer)-len(widest)-1, 0)
	headEnd, tailStart := room/2, len(s)-(room-room/2)
	for headEnd > 0 && !utf8.RuneStart(s[headEnd]) {
		headEnd--
	}
	if nl := strings.LastIndexByte(s[:headEnd], '\n'); nl > headEnd/2 || (contentLine != 0 && nl >= 0) {
		headEnd = nl + 1
	}
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	if nl := strings.IndexByte(s[tailStart:], '\n'); nl >= 0 && (nl < (len(s)-tailStart)/2 || contentLine != 0) {
		tailStart += nl + 1
	}
	head := strings.TrimSuffix(s[:headEnd], "\n")
	out := head + marker(headEnd, tailStart)
	if tailStart < len(s) {
		out += "\n" + s[tailStart:]
	}
	return strings.TrimSuffix(out, "\n") + footer
}

// TruncateMiddle truncates s using a middle-out strategy if len(s) > maxBytes.
// It preserves the first and last portions of the string, replacing the middle
// with a marker indicating how many bytes were removed. The cuts are snapped to
// UTF-8 character boundaries. When truncation occurs, a "Total output lines: N"
// header is prepended.
func TruncateMiddle(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}

	totalLines := strings.Count(s, "\n") + 1

	// Reserve space for the marker. We don't know the exact truncated byte
	// count yet, but a generous estimate keeps us under the budget.
	markerMax := fmt.Sprintf("\n…[%d bytes truncated]…\n", len(s))
	headerMax := fmt.Sprintf("Total output lines: %d\n\n", totalLines)
	overhead := len(markerMax) + len(headerMax)

	budget := maxBytes - overhead
	if budget < 2 {
		// Degenerate case: maxBytes too small to hold even the marker.
		// Just return the marker with the header.
		return fmt.Sprintf("Total output lines: %d\n\n…[%d bytes truncated]…", totalLines, len(s))
	}

	half := budget / 2
	prefixEnd := half
	suffixStart := len(s) - (budget - half)

	// Snap prefixEnd forward to a UTF-8 boundary (don't split a rune).
	for prefixEnd > 0 && !utf8.RuneStart(s[prefixEnd]) {
		prefixEnd--
	}

	// Snap suffixStart forward to a UTF-8 boundary.
	for suffixStart < len(s) && !utf8.RuneStart(s[suffixStart]) {
		suffixStart++
	}

	truncatedBytes := suffixStart - prefixEnd
	marker := fmt.Sprintf("\n…[%d bytes truncated]…\n", truncatedBytes)
	header := fmt.Sprintf("Total output lines: %d\n\n", totalLines)

	return header + s[:prefixEnd] + marker + s[suffixStart:]
}

// truncatedLineMarker is appended to lines that exceed the byte limit.
const truncatedLineMarker = " [truncated line]"

// TruncateLine truncates a single line to maxBytes at a UTF-8 character
// boundary, appending a marker when content is removed.
func TruncateLine(line string, maxBytes int) string {
	if len(line) <= maxBytes {
		return line
	}
	cut := maxBytes - len(truncatedLineMarker)
	if cut < 0 {
		cut = 0
	}
	// Snap backward to a UTF-8 character boundary.
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + truncatedLineMarker
}
