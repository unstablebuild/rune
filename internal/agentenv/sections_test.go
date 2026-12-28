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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSections(t *testing.T) {
	type sec struct {
		kind       string
		start, end int
	}
	tests := []struct {
		name          string
		doc           Document
		wantStructure string
		want          []sec
	}{
		{
			name: "git diff files and hunks",
			doc: Document{Text: "diff --git a/x b/x\nindex 1..2\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n" +
				"diff --git a/y b/y\n--- a/y\n+++ b/y\n@@ -2 +2 @@\n-c\n+d\n"},
			wantStructure: "diff",
			want:          []sec{{"file", 1, 7}, {"hunk", 5, 7}, {"file", 8, 13}, {"hunk", 11, 13}},
		},
		{
			name: "source declarations numbered as the file",
			doc: Document{Kind: KindSource, Text: "package a\n\nfunc A() {\n}\n\ntype B struct{}\n",
				Source: &Source{Path: "a.go", FileLines: 20, StartLine: 5, EndLine: 10}},
			wantStructure: "source",
			want:          []sec{{"declaration", 5, 6}, {"declaration", 7, 9}, {"declaration", 10, 10}},
		},
		{
			name:          "markdown headings nest",
			doc:           Document{Text: "# A\ntext\n## B\nmore\n# C\n"},
			wantStructure: "markdown",
			want:          []sec{{"heading", 1, 4}, {"heading", 3, 4}, {"heading", 5, 5}},
		},
		{
			name: "matches grouped by path",
			doc: Document{Kind: KindMatches, Text: "a.go:1:x\na.go:4:y\nb.go:2:z\n",
				Items: []any{Match{}, Match{}, Match{}}},
			wantStructure: "locations",
			want:          []sec{{"path", 1, 2}, {"path", 3, 3}},
		},
		{
			name:          "plain text in chunks",
			doc:           Document{Text: strings.Repeat("x\n", ChunkLines+5)},
			wantStructure: "chunks",
			want:          []sec{{"chunk", 1, ChunkLines}, {"chunk", ChunkLines + 1, ChunkLines + 5}},
		},
		{
			name: "a command's output with its diagnostics",
			doc: Document{Kind: KindProcess, Text: "building\na.go:3:1: bad\nb.go:9:2: worse\n",
				Process: &Process{Command: "go build", State: ProcessExited},
				Items:   []any{Diagnostic{Path: "a.go", Line: 3, DocLine: 2}, Diagnostic{Path: "b.go", Line: 9, DocLine: 3}}},
			wantStructure: "chunks and diagnostics",
			want:          []sec{{"chunk", 1, 3}, {"diagnostic", 2, 2}, {"diagnostic", 3, 3}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newTestStore(t)
			d, err := s.Put("chat", tt.doc)
			require.NoError(t, err)
			res, err := Sections(s, "chat", d.ID)
			require.NoError(t, err)
			assert.Equal(t, tt.wantStructure, res.Structure)
			var got []sec
			for _, s := range res.Sections {
				got = append(got, sec{s.Kind, s.Start, s.End})
			}
			assert.Equal(t, tt.want, got)
		})
	}
}
