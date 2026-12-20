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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler/handlertest"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/ide/vctrl"
)

func newTreeFixture(t *testing.T) *Tree {
	t.Helper()
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	files := []vctrl.FileChange{
		{OldPath: "README.md", NewPath: "README.md", Status: vctrl.ChangeModified, Adds: 2, Dels: 15},
		{OldPath: "internal/text/cmdenv/argv.go", NewPath: "internal/text/cmdenv/argv.go",
			Status: vctrl.ChangeModified, Adds: 15, Dels: 1},
		{NewPath: "internal/text/cmdenv/argv_test.go", Status: vctrl.ChangeAdded, Adds: 69},
		{OldPath: "old.go", Status: vctrl.ChangeDeleted, Dels: 3},
	}
	s := NewSession(vctrl.Range{Base: "abc"}, root, files, DefaultOptions())
	tree, err := NewTree(s, TreeURI(BaseURI(), root, s.Range, ""), Styles{}, Icons{}, viOpener())
	require.NoError(t, err)
	t.Cleanup(func() { _ = tree.Close() })
	return tree
}

func TestTreeDraw(t *testing.T) {
	handlertest.RunHandlerSequence(t, newTreeFixture(t), 26, 10, cases(
		handlertest.SequenceTestCase{
			Expected: `
 ▐ internal/text/cmdenv   
     argv.go            M 
     argv_test.go       A 
   README.md            M 
   old.go               D 
──────────────────────────
 Files                  4 
 Additions            +86 
 Deletions            -19 
 Comments               0 `,
		},
		handlertest.SequenceTestCase{
			InputSequence: "<enter>",
			Expected: `
 ▐ internal/text/cmdenv   
   README.md            M 
   old.go               D 
                          
                          
──────────────────────────
 Files                  4 
 Additions            +86 
 Deletions            -19 
 Comments               0 `,
		},
	))
}

func TestTreeWithoutRoomForTheFooter(t *testing.T) {
	handlertest.RunHandlerSequence(t, newTreeFixture(t), 26, 3, cases(
		handlertest.SequenceTestCase{
			Expected: `
 ▐ internal/text/cmdenv   
     argv.go            M 
     argv_test.go       A `,
		},
	))
}

func TestTreeHint(t *testing.T) {
	tests := []struct {
		name   string
		height int
		want   string
	}{
		{name: "under the stats", height: 10, want: `
 ▐ internal/text/cmdenv   
     argv.go            M 
     argv_test.go       A 
   README.md            M 
──────────────────────────
 Files                  4 
 Additions            +86 
 Deletions            -19 
 Comments               0 
 c to comment             `},
		{name: "without room for the stats", height: 3, want: `
 ▐ internal/text/cmdenv   
     argv.go            M 
 c to comment             `},
		{name: "without room for it", height: 1, want: `
 ▐ internal/text/cmdenv   `},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree := newTreeFixture(t)
			tree.Hint = "c to comment"
			handlertest.RunHandlerSequence(t, tree, 26, tt.height, cases(handlertest.SequenceTestCase{Expected: tt.want}))
		})
	}
}

func TestTreeOpensFiles(t *testing.T) {
	tests := []struct {
		name  string
		input []term.Event
		want  []int
	}{
		{
			name:  "enter on a file",
			input: []term.Event{{Type: term.EventKey, Ch: 'j'}, {Type: term.EventKey, Key: term.KeyEnter}},
			want:  []int{1},
		},
		{
			name:  "a click on a file",
			input: []term.Event{{Type: term.EventMouse, Key: term.MouseLeft, MouseY: 3}},
			want:  []int{0},
		},
		{
			name:  "enter on a directory folds it",
			input: []term.Event{{Type: term.EventKey, Key: term.KeyEnter}},
		},
		{
			name:  "a click on the footer",
			input: []term.Event{{Type: term.EventMouse, Key: term.MouseLeft, MouseY: 7}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree := newTreeFixture(t)
			tree.Resize(26, 10)
			var opened []int
			tree.OnOpen = func(i int) { opened = append(opened, i) }
			for _, ev := range tt.input {
				_, handled := tree.Handle(ev)
				assert.True(t, handled)
			}
			assert.Equal(t, tt.want, opened)
		})
	}
}

func TestTreeFollowUnfolds(t *testing.T) {
	tree := newTreeFixture(t)
	tree.Resize(26, 10)
	tree.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
	require.Len(t, tree.nodes, 3, "the directory folded")

	tree.Follow(2)
	require.Len(t, tree.nodes, 5, "the directory unfolded")
	assert.Equal(t, "argv_test.go", tree.nodes[tree.Editor().CursorAtScroll().Y].name)
}

func TestTreeKeys(t *testing.T) {
	tree := newTreeFixture(t)
	tree.Resize(26, 10)
	var seen [][]term.KeyComb
	tree.OnKeys = func(keys []term.KeyComb, _ bool) Match {
		seen = append(seen, append([]term.KeyComb(nil), keys...))
		if keys[0].Ch == 'q' {
			return MatchFull
		}
		return MatchNone
	}
	_, handled := tree.Handle(term.Event{Type: term.EventKey, Ch: 'q'})
	assert.True(t, handled, "OnKeys takes q")
	_, handled = tree.Handle(term.Event{Type: term.EventKey, Ch: 'j'})
	assert.True(t, handled, "the editor moves down")
	assert.Equal(t, 1, tree.Editor().CursorAtScroll().Y)
	_, handled = tree.Handle(term.Event{Type: term.EventKey, Ch: 'G'})
	assert.True(t, handled)
	assert.Equal(t, 4, tree.Editor().CursorAtScroll().Y, "G goes to the last entry")
	assert.Equal(t, [][]term.KeyComb{{{Ch: 'q'}}, {{Ch: 'j'}}, {{Ch: 'G'}}}, seen)
}

func TestTreeLeavesTheKeysOfACommandToTheEditor(t *testing.T) {
	tree := newTreeFixture(t)
	tree.Modal = true
	tree.Resize(26, 10)
	var ran []string
	tree.OnKeys = matchBindings(map[string]string{"o": "toggle", "q": "close"}, &ran)
	for _, ch := range `zo"qj` {
		tree.Handle(term.Event{Type: term.EventKey, Ch: ch})
	}
	assert.Empty(t, ran)
	assert.Equal(t, 1, tree.Editor().CursorAtScroll().Y, "j moves down")
	assert.True(t, tree.Editor().IsNormalMode(), "the editor is ready for a command")
}

func TestTreeShowsCommentCounts(t *testing.T) {
	tree := newTreeFixture(t)
	s := tree.session
	s.AddComment(Anchor{Path: "README.md", File: true}, "a")
	s.AddComment(Anchor{Path: "README.md", File: true}, "b")
	s.AddComment(Anchor{Path: "old.go", File: true}, "c")
	tc := cases(
		handlertest.SequenceTestCase{
			Expected: `
 ▐ internal/text/cmdenv   
     argv.go            M 
     argv_test.go       A 
   README.md        @ 2 M 
   old.go           @ 1 D 
──────────────────────────
 Files                  4 
 Additions            +86 
 Deletions            -19 
 Comments               3 `,
		},
	)
	tc[0].Expected = strings.ReplaceAll(tc[0].Expected, "@", string(commentIcon))
	handlertest.RunHandlerSequence(t, tree, 26, 10, tc)
}
