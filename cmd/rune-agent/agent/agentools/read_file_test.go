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

package agentools

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unstable.build/rune/internal/agentenv"
)

func TestReadFileSourceDocument(t *testing.T) {
	long := strings.Repeat("é", 400)
	content := "one\ntwo\n" + long + "\nfour\n"
	tests := []struct {
		name          string
		args          map[string]any
		wantText      string
		wantStart     int
		wantEnd       int
		wantRequested [2]int
	}{
		{
			name: "whole file", args: map[string]any{"path": "f.txt"},
			wantText: content, wantStart: 1, wantEnd: 4,
		},
		{
			name: "a range keeps its long line whole", args: map[string]any{"path": "sub/../f.txt", "offset": 2, "limit": 2},
			wantText: "two\n" + long + "\n", wantStart: 2, wantEnd: 3, wantRequested: [2]int{2, 3},
		},
		{
			name: "a range past the end holds what there is", args: map[string]any{"path": "f.txt", "offset": 4, "limit": 10},
			wantText: "four\n", wantStart: 4, wantEnd: 4, wantRequested: [2]int{4, 13},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, dir, "f.txt", content)
			tool := newReadFile(localFS{root: dir}, dirURI(dir), NewFileTracker(), 0)
			r := run(t, t.Context(), tool, tt.args)
			require.False(t, r.IsError, r.Content)
			require.NotNil(t, r.Document)
			assert.Equal(t, agentenv.KindSource, r.Document.Kind)
			assert.Equal(t, tt.wantText, r.Document.Text)
			src := r.Document.Source
			assert.Equal(t, "f.txt", src.Path)
			assert.Equal(t, 4, src.FileLines)
			assert.Equal(t, int64(len(content)), src.FileBytes)
			assert.Equal(t, agentenv.HashOf([]byte(content)), src.ContentHash)
			assert.Equal(t, [2]int{tt.wantStart, tt.wantEnd}, [2]int{src.StartLine, src.EndLine})
			assert.Equal(t, tt.wantRequested, [2]int{src.RequestedStart, src.RequestedEnd})
			assert.Equal(t, tt.wantStart, r.ContentLine, "the content's lines are the file's")
			if strings.Contains(tt.wantText, long) {
				assert.Contains(t, r.Content, "[truncated line]", "the model sees the line cut")
			}
		})
	}
}
