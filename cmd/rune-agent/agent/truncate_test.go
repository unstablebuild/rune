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
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/internal/agentenv"
)

func TestTruncateMiddle(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxBytes int
		check    func(t *testing.T, result string)
	}{
		{
			name:     "short content passes through unchanged",
			input:    "hello world",
			maxBytes: 100,
			check: func(t *testing.T, result string) {
				assert.Equal(t, "hello world", result)
			},
		},
		{
			name:     "exact limit passes through unchanged",
			input:    "hello",
			maxBytes: 5,
			check: func(t *testing.T, result string) {
				assert.Equal(t, "hello", result)
			},
		},
		{
			name:     "long content is truncated to within limit",
			input:    strings.Repeat("x", 1000),
			maxBytes: 200,
			check: func(t *testing.T, result string) {
				assert.LessOrEqual(t, len(result), 200+100, "result should be near the configured limit")
				assert.Contains(t, result, "bytes truncated")
				assert.True(t, strings.HasPrefix(result, "Total output lines:"))
			},
		},
		{
			name:     "marker includes correct byte count",
			input:    strings.Repeat("a", 500),
			maxBytes: 200,
			check: func(t *testing.T, result string) {
				// Extract the truncated byte count from the marker.
				idx := strings.Index(result, "…[")
				require.NotEqual(t, -1, idx)
				end := strings.Index(result[idx:], " bytes truncated]")
				require.NotEqual(t, -1, end)
				countStr := result[idx+len("…[") : idx+end]
				// The truncated bytes + kept bytes should equal original length.
				var truncated int
				_, err := fmt.Sscanf(countStr, "%d", &truncated)
				require.NoError(t, err)
				assert.Greater(t, truncated, 0)
			},
		},
		{
			name:     "UTF-8 multibyte characters are not split",
			input:    strings.Repeat("日本語テスト", 100), // 6 chars × 3 bytes each × 100 = 1800 bytes
			maxBytes: 200,
			check: func(t *testing.T, result string) {
				assert.True(t, utf8.ValidString(result), "result must be valid UTF-8")
				assert.Contains(t, result, "bytes truncated")
			},
		},
		{
			name:     "preserves prefix and suffix content",
			input:    "START" + strings.Repeat("m", 1000) + "END",
			maxBytes: 200,
			check: func(t *testing.T, result string) {
				// After the header, the prefix should start with "START".
				lines := strings.SplitN(result, "\n\n", 2)
				require.Len(t, lines, 2)
				body := lines[1]
				assert.True(t, strings.HasPrefix(body, "START"), "should preserve prefix")
				assert.True(t, strings.HasSuffix(body, "END"), "should preserve suffix")
			},
		},
		{
			name:     "includes total output lines header",
			input:    "line1\nline2\nline3\n" + strings.Repeat("x", 1000),
			maxBytes: 200,
			check: func(t *testing.T, result string) {
				assert.True(t, strings.HasPrefix(result, "Total output lines:"))
			},
		},
		{
			name:     "very small maxBytes still produces valid output",
			input:    strings.Repeat("x", 100),
			maxBytes: 10,
			check: func(t *testing.T, result string) {
				assert.True(t, utf8.ValidString(result))
				assert.Contains(t, result, "truncated")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := TruncateMiddle(tt.input, tt.maxBytes)
			tt.check(t, result)
		})
	}
}

func TestTruncateLine(t *testing.T) {
	marker := truncatedLineMarker // " [truncated line]"

	tests := []struct {
		name     string
		input    string
		max      int
		expected string
	}{
		{
			name:     "short line passes through unchanged",
			input:    "hello world",
			max:      100,
			expected: "hello world",
		},
		{
			name:     "exact limit passes through unchanged",
			input:    "hello",
			max:      5,
			expected: "hello",
		},
		{
			name:     "long line is truncated with marker",
			input:    strings.Repeat("x", 600),
			max:      500,
			expected: strings.Repeat("x", 500-len(marker)) + marker,
		},
		{
			name:  "multibyte characters are not split",
			input: strings.Repeat("日", 200), // 3 bytes each = 600 bytes
			max:   500,
			// (500-17)=483 bytes budget; 483/3=161 full runes = 483 bytes + 17 marker = 500
			expected: strings.Repeat("日", 161) + marker,
		},
		{
			name:     "very small max still produces valid output",
			input:    strings.Repeat("x", 100),
			max:      20,
			expected: strings.Repeat("x", 20-len(marker)) + marker, // 3 bytes + marker
		},
		{
			name:     "empty string passes through",
			input:    "",
			max:      500,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := TruncateLine(tt.input, tt.max)
			assert.True(t, utf8.ValidString(result), "result must be valid UTF-8")
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestCapToolResult(t *testing.T) {
	const maxOutput = 1000

	tests := []struct {
		name  string
		in    ToolResult
		check func(t *testing.T, r ToolResult)
	}{
		{
			name: "oversized success content is truncated",
			in: ToolResult{
				Content: strings.Repeat("x", maxOutput*4),
				IsError: false,
			},
			check: func(t *testing.T, r ToolResult) {
				assert.LessOrEqual(t, len(r.Content), maxOutput+100)
				assert.Contains(t, r.Content, "bytes truncated")
			},
		},
		{
			name: "oversized error content is truncated",
			in: ToolResult{
				Content: strings.Repeat("e", maxOutput*4),
				IsError: true,
			},
			check: func(t *testing.T, r ToolResult) {
				assert.LessOrEqual(t, len(r.Content), maxOutput+100)
				assert.Contains(t, r.Content, "bytes truncated")
			},
		},
		{
			name: "small content is untouched",
			in: ToolResult{
				Content: "ok",
			},
			check: func(t *testing.T, r ToolResult) {
				assert.Equal(t, "ok", r.Content)
			},
		},
		{
			name: "oversized image part is replaced with placeholder",
			in: ToolResult{
				Content: "summary",
				MultiContent: []llmapi.ContentPart{
					{Type: llmapi.ContentPartTypeText, Text: "summary"},
					{Type: llmapi.ContentPartTypeImageURL, ImageURL: strings.Repeat("d", MaxToolResultBytes+1)},
				},
			},
			check: func(t *testing.T, r ToolResult) {
				require.Len(t, r.MultiContent, 2)
				assert.Equal(t, llmapi.ContentPartTypeText, r.MultiContent[0].Type)
				assert.Equal(t, "summary", r.MultiContent[0].Text)
				assert.Equal(t, llmapi.ContentPartTypeText, r.MultiContent[1].Type)
				assert.Empty(t, r.MultiContent[1].ImageURL)
				assert.Equal(t,
					fmt.Sprintf("[image omitted: %d bytes exceeds limit]", MaxToolResultBytes+1),
					r.MultiContent[1].Text)
			},
		},
		{
			name: "small image part is untouched",
			in: ToolResult{
				MultiContent: []llmapi.ContentPart{
					{Type: llmapi.ContentPartTypeImageURL, ImageURL: "data:image/png;base64,AAAA"},
				},
			},
			check: func(t *testing.T, r ToolResult) {
				require.Len(t, r.MultiContent, 1)
				assert.Equal(t, llmapi.ContentPartTypeImageURL, r.MultiContent[0].Type)
				assert.Equal(t, "data:image/png;base64,AAAA", r.MultiContent[0].ImageURL)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.in
			capToolResult(&r, maxOutput)
			tt.check(t, r)
		})
	}
}

var (
	omittedLines = regexp.MustCompile(`\n…\[lines (\d+)–(\d+) omitted; document_read id=d1 start_line=(\d+) end_line=(\d+) reads them\]…`)
	omittedBytes = regexp.MustCompile(`\n…\[(\d+) bytes omitted; document_read id=d1 reads them\]…`)
)

// numbered returns n lines, the first numbered first.
func numbered(first, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "L%d: line %d\n", first+i, first+i)
	}
	return b.String()
}

func TestShortenOutput(t *testing.T) {
	for _, tc := range []struct {
		name        string
		in          string
		contentLine int // 0: the content's lines are not the document's
		budget      int
		wantLines   int
	}{
		{"head and tail", numbered(1, 1000), 1, 2000, 1000},
		{"numbered as the file", numbered(200, 1000), 200, 2000, 1000},
		{"lines that are not the document's", numbered(1, 1000), 0, 2000, 1000},
		{"no line breaks", strings.Repeat("x", 5000), 0, 1000, 1},
		{"utf-8", strings.Repeat("é", 3000), 0, 1000, 1},
		{"budget below the markers", numbered(1, 1000), 1, 10, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := max(tc.contentLine, 1)
			d := agentenv.Descriptor{ID: "d1", Lines: tc.wantLines}
			if tc.contentLine > 1 {
				d.Source = &agentenv.Source{StartLine: first, EndLine: first + tc.wantLines - 1}
			}
			got := shortenOutput(tc.in, d, tc.contentLine, tc.budget)
			assert.True(t, utf8.ValidString(got))
			assert.LessOrEqual(t, len(got), max(tc.budget, 300))

			footer := "\n" + agentenv.ShortenedFooter(d, estimateTokens(tc.in), tc.wantLines)
			require.True(t, strings.HasSuffix(got, footer), got)
			body := strings.TrimSuffix(got, footer)

			if tc.contentLine == 0 {
				loc := omittedBytes.FindStringSubmatchIndex(body)
				require.NotNil(t, loc, body)
				n, _ := strconv.Atoi(body[loc[2]:loc[3]])
				head, tail := body[:loc[0]], strings.TrimPrefix(body[loc[1]:], "\n")
				assert.True(t, strings.HasPrefix(tc.in, head))
				assert.True(t, strings.HasSuffix(strings.TrimSuffix(tc.in, "\n"), tail))
				assert.LessOrEqual(t, len(head)+n+len(tail), len(tc.in)+2, "the marker counts the omitted bytes")
				return
			}
			loc := omittedLines.FindStringSubmatchIndex(body)
			require.NotNil(t, loc, body)
			from, _ := strconv.Atoi(body[loc[2]:loc[3]])
			to, _ := strconv.Atoi(body[loc[4]:loc[5]])
			start, _ := strconv.Atoi(body[loc[6]:loc[7]])
			end, _ := strconv.Atoi(body[loc[8]:loc[9]])
			assert.Equal(t, []int{from, to}, []int{start, end})
			head, tail := body[:loc[0]], strings.TrimPrefix(body[loc[1]:], "\n")
			if head != "" {
				head += "\n"
			}
			if tail != "" {
				tail += "\n"
			}
			assert.Equal(t, tc.in, head+numbered(from, to-from+1)+tail, "the marker names exactly the omitted lines")
		})
	}
}

func TestShapeToolResult(t *testing.T) {
	big := strings.Repeat("0123456789\n", 1000) // 11000 bytes, 2750 tokens
	small := strings.Repeat("0123456789\n", 300)
	obs := &ReadObservation{Path: "f", EndLine: 1000}
	doc := &agentenv.Descriptor{ID: "d1", Lines: 1000}
	shortenedFooter := "\n" + agentenv.ShortenedFooter(*doc, 2750, 1000)
	read := numbered(100, 300) // 4500 bytes, 1125 tokens
	ranged := &agentenv.Descriptor{ID: "d1", Lines: 300, Source: &agentenv.Source{
		StartLine: 100, EndLine: 399, RequestedStart: 100, RequestedEnd: 399,
	}}
	toEnd := &agentenv.Descriptor{ID: "d1", Lines: 300, Source: &agentenv.Source{
		StartLine: 100, EndLine: 399, RequestedStart: 100,
	}}
	for _, tc := range []struct {
		name        string
		in          string
		doc         *agentenv.Descriptor
		contentLine int // 0 stands for 1
		maxOutput   int
		check       func(t *testing.T, r ToolResult)
	}{
		{
			name: "without a document it is left whole", in: big, maxOutput: 40_000,
			check: func(t *testing.T, r ToolResult) {
				assert.Equal(t, big, r.Content)
				assert.NotNil(t, r.ReadObservation)
			},
		},
		{
			name: "without a document it is still capped", in: big, maxOutput: 1000,
			check: func(t *testing.T, r ToolResult) {
				assert.Contains(t, r.Content, "bytes truncated")
				assert.NotContains(t, r.Content, "document_read")
				assert.Nil(t, r.ReadObservation)
			},
		},
		{
			name: "a short result is whole and names its document", in: small, doc: doc, maxOutput: 40_000,
			check: func(t *testing.T, r ToolResult) {
				assert.Equal(t, small+"\n[d1]", r.Content)
				assert.NotNil(t, r.ReadObservation, "the trailer does not cut what was read")
			},
		},
		{
			name: "a short result past the cap shortens with the document's markers", in: small, doc: doc,
			maxOutput: 1000,
			check: func(t *testing.T, r ToolResult) {
				assert.LessOrEqual(t, len(r.Content), 1000)
				assert.True(t, strings.HasSuffix(r.Content, "\n"+agentenv.ShortenedFooter(*doc, 825, 300)), r.Content)
				assert.NotContains(t, r.Content, "bytes truncated")
				assert.Nil(t, r.ReadObservation)
			},
		},
		{
			name: "a long result keeps its head and tail", in: big, doc: doc, maxOutput: 40_000,
			check: func(t *testing.T, r ToolResult) {
				assert.LessOrEqual(t, len(r.Content), shownOutputTokens*4)
				assert.True(t, strings.HasPrefix(r.Content, "0123456789\n"))
				assert.True(t, strings.HasSuffix(r.Content, "\n0123456789"+shortenedFooter))
				assert.Nil(t, r.ReadObservation)
			},
		},
		{
			name: "an empty result is its trailer", in: "", doc: doc, maxOutput: 40_000,
			check: func(t *testing.T, r ToolResult) {
				assert.Equal(t, "[d1]", r.Content)
			},
		},
		{
			name: "the hard cap keeps the footer", in: big, doc: doc, maxOutput: 1000,
			check: func(t *testing.T, r ToolResult) {
				assert.LessOrEqual(t, len(r.Content), 1000)
				assert.True(t, strings.HasSuffix(r.Content, shortenedFooter))
			},
		},
		{
			name: "a read of the lines asked for is whole", in: read, doc: ranged, contentLine: 100,
			maxOutput: 40_000,
			check: func(t *testing.T, r ToolResult) {
				assert.Equal(t, read+"\n[d1]", r.Content)
				assert.NotNil(t, r.ReadObservation)
			},
		},
		{
			name: "a read of the lines asked for is still capped", in: read, doc: ranged, contentLine: 100,
			maxOutput: 1000,
			check: func(t *testing.T, r ToolResult) {
				assert.LessOrEqual(t, len(r.Content), 1000)
				assert.Regexp(t, omittedLines, r.Content)
				assert.True(t, strings.HasSuffix(r.Content, "\n"+agentenv.ShortenedFooter(*ranged, 1125, 300)), r.Content)
				assert.Nil(t, r.ReadObservation)
			},
		},
		{
			name: "a read to the end of the file keeps its head and tail", in: read, doc: toEnd, contentLine: 100,
			maxOutput: 40_000,
			check: func(t *testing.T, r ToolResult) {
				assert.LessOrEqual(t, len(r.Content), shownOutputTokens*4)
				assert.True(t, strings.HasPrefix(r.Content, "L100: line 100\n"))
				assert.Regexp(t, omittedLines, r.Content)
				assert.True(t, strings.HasSuffix(r.Content, "\nL399: line 399\n"+agentenv.ShortenedFooter(*toEnd, 1125, 300)), r.Content)
				assert.Nil(t, r.ReadObservation)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := ToolResult{Content: tc.in, ReadObservation: obs, Descriptor: tc.doc, ContentLine: max(tc.contentLine, 1)}
			shapeToolResult(&r, tc.maxOutput)
			tc.check(t, r)
		})
	}
}
