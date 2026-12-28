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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearch(t *testing.T) {
	s, _ := newTestStore(t)
	_, err := s.Put("chat", Document{Text: "one\nSetEffort here\nthree\n"})
	require.NoError(t, err)
	_, err = s.Put("chat", Document{
		Kind: KindSource, Text: "func (a *Agent) SetEffort() {}\n",
		Source: &Source{Path: "agent.go", FileLines: 300, StartLine: 232, EndLine: 232},
	})
	require.NoError(t, err)
	_, err = s.Put("chat", Document{Text: "nothing"})
	require.NoError(t, err)

	type hit struct {
		doc  string
		line int
	}
	tests := []struct {
		name string
		ids  []string
		opts SearchOptions
		want []hit
	}{
		{"all documents", []string{"d1", "d2", "d3"}, SearchOptions{Pattern: "SetEffort"}, []hit{{"d1", 2}, {"d2", 232}}},
		{"selected documents", []string{"d2"}, SearchOptions{Pattern: "SetEffort"}, []hit{{"d2", 232}}},
		{"ignoring case", []string{"d1"}, SearchOptions{Pattern: "seteffort", IgnoreCase: true}, []hit{{"d1", 2}}},
		{"literal", []string{"d2"}, SearchOptions{Pattern: "(a *Agent)", Literal: true}, []hit{{"d2", 232}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := Search(s, "chat", tt.ids, tt.opts, "")
			require.NoError(t, err)
			var got []hit
			for _, h := range res.Hits {
				got = append(got, hit{h.Doc.ID, h.Line})
			}
			assert.Equal(t, tt.want, got)
			assert.Empty(t, res.Next)
		})
	}
}

func TestSearchContextAndContinuation(t *testing.T) {
	s, _ := newTestStore(t)
	var b strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&b, "line %d match\n", i)
	}
	_, err := s.Put("chat", Document{Text: b.String()})
	require.NoError(t, err)
	_, err = s.Put("chat", Document{Text: "last match"})
	require.NoError(t, err)
	ids := []string{"d1", "d2"}
	opts := SearchOptions{Pattern: "match", Context: 1, Limit: 4}

	var lines []string
	token := ""
	for page := range 5 {
		res, err := Search(s, "chat", ids, opts, token)
		require.NoError(t, err)
		for _, h := range res.Hits {
			lines = append(lines, fmt.Sprintf("%s:%d", h.Doc.ID, h.Line))
		}
		if page == 0 {
			assert.Equal(t, []string{"line 1 match"}, res.Hits[1].Before)
			assert.Equal(t, []string{"line 3 match"}, res.Hits[1].After)
		}
		if res.Next == "" {
			break
		}
		token = res.Next
	}
	assert.Len(t, lines, 11)
	assert.Equal(t, "d2:1", lines[10])

	_, err = Search(s, "chat", ids, SearchOptions{Pattern: "other"}, token)
	require.ErrorIs(t, err, ErrContinuation)
	_, err = Search(s, "chat", []string{"d1"}, opts, token)
	require.ErrorIs(t, err, ErrContinuation)
}

func TestSearchSkipsExpiredDocuments(t *testing.T) {
	s, _ := newTestStore(t, WithLimits(0, 8))
	_, err := s.Put("chat", Document{Text: "match one"})
	require.NoError(t, err)
	_, err = s.Put("chat", Document{Text: "match two"})
	require.NoError(t, err)
	res, err := Search(s, "chat", []string{"d1", "d2"}, SearchOptions{Pattern: "match"}, "")
	require.NoError(t, err)
	require.Len(t, res.Hits, 1)
	assert.Equal(t, []string{"d1: its content expired"}, res.Skipped)
}
