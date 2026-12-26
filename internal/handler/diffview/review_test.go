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

package diffview

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/vctrl"
)

func TestReviewMarkdown(t *testing.T) {
	tests := []struct {
		name   string
		title  string
		review Review
		want   string
	}{
		{
			name:  "summary and comments by file",
			title: "main → working tree · rune",
			review: Review{
				Summary: "Mostly good.",
				Comments: []Comment{
					{Anchor: Anchor{Path: "internal/foo.go", File: true}, Body: "Split this file."},
					{
						Anchor: Anchor{Path: "internal/foo.go", Start: Position{SideNew, 39}, End: Position{SideNew, 40}},
						Body:   "This should use baz.",
						Quote:  []string{"+foo := bar()", " baz()"},
					},
					{
						Anchor: Anchor{Path: "internal/foo.go", Start: Position{SideOld, 9}, End: Position{SideNew, 9}},
						Body:   "Why?",
						Quote:  []string{"-a", "+b"},
					},
					{
						Anchor:   Anchor{Path: "main.go", Start: Position{SideOld, 2}, End: Position{SideOld, 2}},
						Body:     "Gone.",
						Quote:    []string{"-x := 1"},
						Outdated: true,
					},
				},
			},
			want: "## main → working tree · rune\n\n" +
				"Mostly good.\n\n" +
				"### internal/foo.go\n\n" +
				"Split this file.\n\n" +
				"**Lines 40–41** (new)\n```diff\n+foo := bar()\n baz()\n```\nThis should use baz.\n\n" +
				"**Lines -10 to +10**\n```diff\n-a\n+b\n```\nWhy?\n\n" +
				"### main.go\n\n" +
				"**Line 3** (old, outdated)\n```diff\n-x := 1\n```\nGone.\n",
		},
		{
			name: "a quote with a fence takes a longer one",
			review: Review{Comments: []Comment{{
				Anchor: Anchor{Path: "README.md", Start: Position{SideNew, 0}, End: Position{SideNew, 0}},
				Body:   "ok",
				Quote:  []string{"+```go"},
			}}},
			want: "### README.md\n\n**Line 1** (new)\n````diff\n+```go\n````\nok\n",
		},
		{
			name:   "summary only",
			review: Review{Summary: "LGTM"},
			want:   "LGTM\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.review.Markdown(tc.title))
		})
	}
}

func TestAnchorLabel(t *testing.T) {
	tests := []struct {
		anchor Anchor
		want   string
	}{
		{Anchor{File: true}, "file"},
		{Anchor{Start: Position{SideNew, 40}, End: Position{SideNew, 40}}, "line 41"},
		{Anchor{Start: Position{SideNew, 39}, End: Position{SideNew, 40}}, "lines 40–41"},
		{Anchor{Start: Position{SideOld, 40}, End: Position{SideNew, 40}}, "lines -41 to +41"},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.want, tc.anchor.Label())
	}
}

func TestReviewAPI(t *testing.T) {
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	tests := []struct {
		name   string
		review Review
		rng    vctrl.Range
		want   diffapi.Review
	}{
		{
			name: "the working tree",
			review: Review{Summary: "LGTM", Comments: []Comment{
				{ID: 1, Anchor: Anchor{Path: "a.go", File: true}, Body: "Split it."},
				{
					ID:     2,
					Author: "Agent",
					Anchor: Anchor{Path: "a.go", Start: Position{SideOld, 9}, End: Position{SideNew, 9}},
					Body:   "Why?", Quote: []string{"-a", "+b"}, Outdated: true,
				},
			}},
			rng: vctrl.Range{Base: "abc", BaseName: "HEAD"},
			want: diffapi.Review{
				Title: "HEAD → working tree", Root: root, Base: "abc", Summary: "LGTM",
				Comments: []diffapi.Comment{
					{Path: "a.go", File: true, Start: diffapi.Position{Side: diffapi.SideNew}, End: diffapi.Position{Side: diffapi.SideNew}, Body: "Split it."},
					{
						Path: "a.go", Author: "Agent",
						Start: diffapi.Position{Side: diffapi.SideOld, Line: 9}, End: diffapi.Position{Side: diffapi.SideNew, Line: 9},
						Body: "Why?", Quote: []string{"-a", "+b"}, Outdated: true,
					},
				},
			},
		},
		{
			name:   "a range",
			review: Review{Summary: "ok"},
			rng:    vctrl.Range{Base: "abc", Head: "def"},
			want:   diffapi.Review{Title: "HEAD → working tree", Root: root, Base: "abc", Head: "def", Summary: "ok"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.review.API("HEAD → working tree", root, tc.rng)
			assert.Equal(t, tc.want, got)
			for i, c := range got.Comments {
				if want := tc.review.Comments[i]; !want.File {
					want.ID = 0
					assert.Equal(t, want, CommentOf(c), "CommentOf undoes API")
				}
			}
		})
	}
}
