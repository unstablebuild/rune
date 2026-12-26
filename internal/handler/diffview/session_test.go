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
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/ide/vctrl"
)

// The fixture modifies line 4 and inserts a line after line 6 of an
// eight line file, as "git diff -U0" reports it.
const (
	fixtureOld = "a\nb\nc\nd\ne\nf\ng\nh\n"
	fixtureNew = "a\nb\nc\nD\ne\nf\nX\ng\nh\n"
)

var fixtureHunks = []vctrl.Hunk{
	{OrigStartLine: 4, OrigLines: 1, NewStartLine: 4, NewLines: 1},
	{OrigStartLine: 6, OrigLines: 0, NewStartLine: 7, NewLines: 1},
}

func fixtureChange() vctrl.FileChange {
	return vctrl.FileChange{
		OldPath: "f.go", NewPath: "f.go", Status: vctrl.ChangeModified,
		Adds: 2, Dels: 1, InWorktree: true,
	}
}

func newFixtureSession(t *testing.T, opts Options, changes ...vctrl.FileChange) *Session {
	t.Helper()
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	if len(changes) == 0 {
		changes = []vctrl.FileChange{fixtureChange()}
	}
	s := NewSession(vctrl.Range{Base: "HEAD"}, root, changes, opts)
	for i, c := range changes {
		s.SetFileData(i, NewFileData(c, vctrl.FileDiff{Hunks: fixtureHunks},
			[]byte(fixtureOld), []byte(fixtureNew), opts.MaxEmphasisRunes))
	}
	return s
}

func halfString(h Half) string {
	switch h.Kind {
	case LineContext:
		return fmt.Sprintf("=%d", h.Line)
	case LineAdd:
		return fmt.Sprintf("+%d", h.Line)
	case LineDel:
		return fmt.Sprintf("-%d", h.Line)
	}
	return "~"
}

func rowStrings(rows []Row) []string {
	var ret []string
	for _, r := range rows {
		switch r.Kind {
		case RowHeader:
			ret = append(ret, fmt.Sprintf("H%d", r.File))
		case RowGap:
			ret = append(ret, fmt.Sprintf("G%d", r.Count))
		case RowNotice:
			ret = append(ret, "N")
		case RowLine:
			ret = append(ret, halfString(r.Old)+"|"+halfString(r.New))
		case RowComment:
			ret = append(ret, fmt.Sprintf("C%d.%d", r.Comment, r.Part))
		}
	}
	return ret
}

func TestSessionRows(t *testing.T) {
	tests := []struct {
		name   string
		opts   func(*Options)
		modify func(*Session)
		want   []string
	}{
		{
			name: "unified view folds what the context does not show",
			opts: func(o *Options) { o.ContextLines = 1 },
			want: []string{
				"H0", "G2", "=2|=2", "-3|~", "~|+3", "=4|=4", "=5|=5", "~|+6",
				"=6|=7", "G1",
			},
		},
		{
			name: "split view pairs deletions with additions",
			opts: func(o *Options) { o.ContextLines = 1; o.View = ViewSplit },
			want: []string{
				"H0", "G2", "=2|=2", "-3|+3", "=4|=4", "=5|=5", "~|+6", "=6|=7", "G1",
			},
		},
		{
			name: "no context folds every unmodified line",
			opts: func(o *Options) { o.ContextLines = 0 },
			want: []string{"H0", "G3", "-3|~", "~|+3", "G2", "~|+6", "G2"},
		},
		{
			name: "wide context shows the whole file",
			opts: func(o *Options) { o.ContextLines = 10; o.View = ViewSplit },
			want: []string{
				"H0", "=0|=0", "=1|=1", "=2|=2", "-3|+3", "=4|=4", "=5|=5", "~|+6",
				"=6|=7", "=7|=8",
			},
		},
		{
			name:   "a collapsed file shows its header only",
			modify: func(s *Session) { s.SetCollapsed(0, true) },
			want:   []string{"H0"},
		},
		{
			name: "an expanded gap shows its lines",
			opts: func(o *Options) { o.ContextLines = 1 },
			modify: func(s *Session) {
				require.True(t, s.ExpandGap(1))
			},
			want: []string{
				"H0", "=0|=0", "=1|=1", "=2|=2", "-3|~", "~|+3", "=4|=4", "=5|=5",
				"~|+6", "=6|=7", "G1",
			},
		},
		{
			name: "a file still loading shows a notice",
			modify: func(s *Session) {
				s.files[0].hasData = false
				s.SetFileState(0, FileLoading, nil)
			},
			want: []string{"H0", "N"},
		},
		{
			name:   "a file loading again shows what it showed",
			opts:   func(o *Options) { o.ContextLines = 0 },
			modify: func(s *Session) { s.SetFileState(0, FileLoading, nil) },
			want:   []string{"H0", "G3", "-3|~", "~|+3", "G2", "~|+6", "G2"},
		},
		{
			name:   "a file that failed shows why",
			modify: func(s *Session) { s.SetFileState(0, FileFailed, assert.AnError) },
			want:   []string{"H0", "N"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultOptions()
			if tc.opts != nil {
				tc.opts(&opts)
			}
			s := newFixtureSession(t, opts)
			if tc.modify != nil {
				tc.modify(s)
			}
			assert.Equal(t, tc.want, rowStrings(s.Rows()))
		})
	}
}

func TestSessionNotices(t *testing.T) {
	tests := []struct {
		name   string
		change vctrl.FileChange
		diff   vctrl.FileDiff
		old    string
		new    string
		want   string
	}{
		{
			name:   "binary",
			change: vctrl.FileChange{NewPath: "a.png", Binary: true},
			want:   "Binary file not shown.",
		},
		{
			name:   "pure rename",
			change: vctrl.FileChange{OldPath: "a", NewPath: "b", Status: vctrl.ChangeRenamed},
			old:    "x\n", new: "x\n",
			want: "File renamed without changes.",
		},
		{
			name:   "empty new file",
			change: vctrl.FileChange{NewPath: "a", Status: vctrl.ChangeUntracked},
			want:   "Empty file.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := NewFileData(tc.change, tc.diff, []byte(tc.old), []byte(tc.new), 100)
			assert.Equal(t, tc.want, d.Notice)
		})
	}
}

func TestSessionLocate(t *testing.T) {
	root, err := workspaceapi.ParseURI("file:///repo/f.go")
	require.NoError(t, err)
	tests := []struct {
		name    string
		view    View
		row     int
		side    Side
		col     int
		change  func(*vctrl.FileChange)
		want    term.Coordinates
		wantErr error
	}{
		{name: "header", row: 0, side: SideUnified, col: 5, want: term.Coordinates{}},
		{name: "gap", row: 1, side: SideUnified, wantErr: ErrFolded},
		{name: "context", row: 2, side: SideUnified, col: 0, want: term.Coordinates{Y: 2}},
		{name: "deleted", row: 3, side: SideUnified, wantErr: ErrDeletedLine},
		{name: "added", row: 4, side: SideUnified, col: 0, want: term.Coordinates{Y: 3}},
		{
			name: "column clamps to the line", row: 4, side: SideUnified, col: 9,
			want: term.Coordinates{Y: 3, X: 1},
		},
		{
			name: "old context maps to its new twin", view: ViewSplit, row: 7, side: SideOld,
			want: term.Coordinates{Y: 7},
		},
		{name: "old deletion", view: ViewSplit, row: 3, side: SideOld, wantErr: ErrDeletedLine},
		{name: "new addition", view: ViewSplit, row: 3, side: SideNew, want: term.Coordinates{Y: 3}},
		{name: "filler", view: ViewSplit, row: 6, side: SideOld, wantErr: ErrNoLine},
		{name: "past the end", row: 99, side: SideUnified, wantErr: ErrNoLine},
		{
			name: "head not checked out", row: 2, side: SideUnified,
			change:  func(c *vctrl.FileChange) { c.InWorktree = false },
			wantErr: ErrNotCheckedOut,
		},
		{
			name: "deleted file header", row: 0, side: SideUnified,
			change:  func(c *vctrl.FileChange) { c.NewPath = ""; c.Status = vctrl.ChangeDeleted },
			wantErr: ErrDeletedLine,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.ContextLines = 1
			opts.View = tc.view
			c := fixtureChange()
			if tc.change != nil {
				tc.change(&c)
			}
			s := newFixtureSession(t, opts, c)
			uri, pos, err := s.Locate(tc.row, tc.side, tc.col)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, root.String(), uri.String())
			assert.Equal(t, tc.want, pos)
		})
	}
}

func TestSessionNavigation(t *testing.T) {
	opts := DefaultOptions()
	opts.ContextLines = 1
	s := newFixtureSession(t, opts, fixtureChange(), fixtureChange())
	// H0 G2 =2 -3 +3 =4 =5 +6 =6 G1 H1 ...
	require.Equal(t, 20, len(s.Rows()))

	next, ok := s.NextHunk(0)
	assert.True(t, ok)
	assert.Equal(t, 3, next)
	next, ok = s.NextHunk(3)
	assert.True(t, ok)
	assert.Equal(t, 7, next)
	next, ok = s.NextHunk(7)
	assert.True(t, ok)
	assert.Equal(t, 13, next)
	prev, ok := s.PrevHunk(13)
	assert.True(t, ok)
	assert.Equal(t, 7, prev)
	_, ok = s.PrevHunk(3)
	assert.False(t, ok)

	file, ok := s.NextFile(4)
	assert.True(t, ok)
	assert.Equal(t, 10, file)
	_, ok = s.NextFile(10)
	assert.False(t, ok)
	file, ok = s.PrevFile(12)
	assert.True(t, ok)
	assert.Equal(t, 10, file)
}

func TestSessionCursorSurvivesRebuilds(t *testing.T) {
	opts := DefaultOptions()
	opts.ContextLines = 1
	a, b := fixtureChange(), fixtureChange()
	a.OldPath, a.NewPath = "a.go", "a.go"
	b.OldPath, b.NewPath = "b.go", "b.go"
	s := newFixtureSession(t, opts, a, b)
	// The added line 3 of the second file.
	s.SetCursor(14, 2)

	s.SetCollapsed(0, true)
	row, col := s.Cursor()
	assert.Equal(t, 5, row, "collapsing the first file moves the row up")
	assert.Equal(t, 2, col)
	assert.Equal(t, "~|+3", rowStrings(s.Rows())[row])

	o := s.Options()
	o.View = ViewSplit
	s.SetOptions(o)
	row, _ = s.Cursor()
	assert.Equal(t, "-3|+3", rowStrings(s.Rows())[row])

	o.View = ViewUnified
	s.SetOptions(o)
	row, _ = s.Cursor()
	assert.Equal(t, "~|+3", rowStrings(s.Rows())[row])

	id := s.AddComment(Anchor{Path: "b.go", Start: Position{SideNew, 3}, End: Position{SideNew, 3}}, "a\nb")
	s.SetCursor(row+2, 0)
	require.Equal(t, fmt.Sprintf("C%d.1", id), rowStrings(s.Rows())[row+2])
	s.SetCollapsed(0, false)
	row, _ = s.Cursor()
	assert.Equal(t, fmt.Sprintf("C%d.1", id), rowStrings(s.Rows())[row], "the cursor stays on the comment")
	o.View = ViewSplit
	s.SetOptions(o)
	row, _ = s.Cursor()
	assert.Equal(t, fmt.Sprintf("C%d.1", id), rowStrings(s.Rows())[row], "and on it across views")

	s.SetComment(id, "")
	row, _ = s.Cursor()
	assert.Equal(t, "-3|+3", rowStrings(s.Rows())[row], "deleting it leaves the cursor on its line")
}

func TestSessionRowOfUnfoldsTheGap(t *testing.T) {
	opts := DefaultOptions()
	opts.ContextLines = 1
	s := newFixtureSession(t, opts)
	s.SetCollapsed(0, true)

	row, ok := s.RowOf(0, 0)
	require.True(t, ok)
	assert.Equal(t, "=0|=0", rowStrings(s.Rows())[row])
	row, ok = s.RowOf(0, 8)
	require.True(t, ok)
	assert.Equal(t, "=7|=8", rowStrings(s.Rows())[row])
	_, ok = s.RowOf(0, 9)
	assert.False(t, ok)
}

func TestSessionView(t *testing.T) {
	opts := DefaultOptions()
	opts.ContextLines = 1
	tests := []struct {
		name            string
		set             func(s *Session)
		top, row, col   int
		notifiedChanges int
	}{
		{
			name: "moves the cursor and the first row",
			set:  func(s *Session) { s.SetView(3, 5, 2) },
			top:  3, row: 5, col: 2, notifiedChanges: 1,
		},
		{
			name: "clamps to the rows",
			set:  func(s *Session) { s.SetView(100, -4, -1) },
			top:  19, row: 0, col: 0, notifiedChanges: 1,
		},
		{
			name: "says nothing when nothing moves",
			set:  func(s *Session) { s.SetView(0, 0, 0) },
		},
		{
			name: "reveals a row at the top",
			set:  func(s *Session) { s.Reveal(10) },
			top:  10, row: 10, notifiedChanges: 1,
		},
		{
			name: "keeps the rows across a rebuild",
			set: func(s *Session) {
				// the added line 3 of the second file, scrolled to its
				// header
				s.SetView(10, 14, 1)
				s.SetCollapsed(0, true)
			},
			top: 1, row: 5, col: 1, notifiedChanges: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFixtureSession(t, opts, fixtureChange(), fixtureChange())
			require.Len(t, s.Rows(), 20)
			notified := 0
			s.OnChange = func(Change) { notified++ }
			tt.set(s)
			row, col := s.Cursor()
			assert.Equal(t, tt.top, s.Top(), "top")
			assert.Equal(t, tt.row, row, "row")
			assert.Equal(t, tt.col, col, "col")
			assert.Equal(t, tt.notifiedChanges, notified)
		})
	}
}

func TestSessionBatch(t *testing.T) {
	data := FileData{Notice: "binary"}
	tests := []struct {
		name string
		fn   func(s *Session)
		want []Change
	}{
		{name: "nothing changed", fn: func(*Session) {}},
		{
			name: "one change for all the files",
			fn: func(s *Session) {
				s.SetFileData(0, data)
				s.SetFileState(1, FileFailed, errors.New("gone"))
			},
			want: []Change{ChangeRows},
		},
		{
			name: "changes of every kind",
			fn: func(s *Session) {
				s.SetFileData(1, data)
				s.SetSummary("fine")
			},
			want: []Change{ChangeRows | ChangeComments},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			other := fixtureChange()
			other.OldPath, other.NewPath = "g.go", "g.go"
			s := newFixtureSession(t, DefaultOptions(), fixtureChange(), other)
			var got []Change
			s.OnChange = func(c Change) { got = append(got, c) }
			s.Batch(func() { tt.fn(s) })
			assert.Equal(t, tt.want, got)

			got = nil
			s.SetFileData(0, data)
			assert.Equal(t, []Change{ChangeRows}, got, "a change after the batch is told at once")
		})
	}
}

func TestSessionWaiting(t *testing.T) {
	tests := []struct {
		name   string
		modify func(s *Session)
		want   bool
	}{
		{name: "a file that loaded", modify: func(*Session) {}},
		{
			name:   "a file to load",
			modify: func(s *Session) { s.files[0] = &File{Change: fixtureChange()}; s.rowsDirty = true },
			want:   true,
		},
		{
			name: "a file that loads",
			modify: func(s *Session) {
				s.files[0] = &File{Change: fixtureChange()}
				s.SetFileState(0, FileLoading, nil)
			},
			want: true,
		},
		{
			name:   "a file that loads again shows what it showed",
			modify: func(s *Session) { s.SetFileState(0, FileLoading, nil) },
		},
		{
			name: "a folded file",
			modify: func(s *Session) {
				s.files[0] = &File{Change: fixtureChange()}
				s.SetCollapsed(0, true)
			},
		},
		{
			name: "a file that failed",
			modify: func(s *Session) {
				s.files[0] = &File{Change: fixtureChange()}
				s.SetFileState(0, FileFailed, errors.New("gone"))
			},
		},
		{
			name: "another file loads",
			modify: func(s *Session) {
				s.files[1] = &File{Change: fixtureChange()}
				s.SetFileState(1, FileLoading, nil)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			other := fixtureChange()
			other.OldPath, other.NewPath = "g.go", "g.go"
			s := newFixtureSession(t, DefaultOptions(), fixtureChange(), other)
			tt.modify(s)
			assert.Equal(t, tt.want, s.Waiting())
		})
	}
}

func TestSessionReplace(t *testing.T) {
	opts := DefaultOptions()
	opts.ContextLines = 1
	a, b := fixtureChange(), fixtureChange()
	a.OldPath, a.NewPath = "a.go", "a.go"
	b.OldPath, b.NewPath = "b.go", "b.go"
	s := newFixtureSession(t, opts, a, b)
	s.SetCollapsed(0, true)
	// the added line 3 of b.go
	s.SetCursor(5, 1)
	require.Equal(t, "~|+3", rowStrings(s.Rows())[5])

	c := fixtureChange()
	c.OldPath, c.NewPath = "0.go", "0.go"
	s.Replace(vctrl.Range{Base: "HEAD"}, []vctrl.FileChange{c, a, b})

	files := s.Files()
	require.Len(t, files, 3)
	assert.Equal(t, FilePending, files[2].State)
	assert.False(t, files[0].Collapsed)
	assert.True(t, files[1].Collapsed, "a.go stays folded")
	row, col := s.Cursor()
	assert.Equal(t, "~|+3", rowStrings(s.Rows())[row], "b.go shows its content until it reloads")
	assert.Equal(t, 2, s.Rows()[row].File)
	assert.Equal(t, 1, col)

	s.Replace(vctrl.Range{}, nil)
	assert.Empty(t, s.Rows())
}

func lineAnchor(side Side, line int) Anchor {
	return Anchor{Path: "f.go", Start: Position{side, line}, End: Position{side, line}}
}

func TestSessionComments(t *testing.T) {
	tests := []struct {
		name    string
		view    View
		modify  func(*Session)
		want    []string
		comment []int
		quiet   bool
	}{
		{
			name:   "a comment follows its line",
			modify: func(s *Session) { s.AddComment(lineAnchor(SideNew, 3), "nit") },
			want: []string{
				"H0", "G2", "=2|=2", "-3|~", "~|+3", "C1.0", "C1.1", "=4|=4", "=5|=5", "~|+6",
				"=6|=7", "G1",
			},
		},
		{
			name:   "a comment of the old side follows its deleted line",
			view:   ViewSplit,
			modify: func(s *Session) { s.AddComment(lineAnchor(SideOld, 3), "nit") },
			want: []string{
				"H0", "G2", "=2|=2", "-3|+3", "C1.0", "C1.1", "=4|=4", "=5|=5", "~|+6", "=6|=7", "G1",
			},
		},
		{
			name: "a range from a deleted line follows the line it ends on",
			modify: func(s *Session) {
				s.AddComment(Anchor{Path: "f.go", Start: Position{SideOld, 3}, End: Position{SideNew, 3}}, "a\nb")
			},
			want: []string{
				"H0", "G2", "=2|=2", "-3|~", "~|+3", "C1.0", "C1.1", "C1.2", "=4|=4", "=5|=5",
				"~|+6", "=6|=7", "G1",
			},
		},
		{
			name:   "a comment on the file follows its header",
			modify: func(s *Session) { s.AddComment(Anchor{Path: "f.go", File: true}, "\n\nwhy?  \n\n") },
			want: []string{
				"H0", "C1.0", "C1.1", "G2", "=2|=2", "-3|~", "~|+3", "=4|=4", "=5|=5", "~|+6",
				"=6|=7", "G1",
			},
		},
		{
			name:   "a folded line with a comment unfolds",
			modify: func(s *Session) { s.AddComment(lineAnchor(SideNew, 0), "nit") },
			want: []string{
				"H0", "=0|=0", "C1.0", "C1.1", "=1|=1", "=2|=2", "-3|~", "~|+3", "=4|=4", "=5|=5",
				"~|+6", "=6|=7", "G1",
			},
		},
		{
			name: "a collapsed file hides its comments",
			modify: func(s *Session) {
				s.AddComment(lineAnchor(SideNew, 3), "nit")
				s.SetCollapsed(0, true)
			},
			want: []string{"H0"},
		},
		{
			name: "commenting unfolds the file",
			modify: func(s *Session) {
				s.SetCollapsed(0, true)
				s.AddComment(Anchor{Path: "f.go", File: true}, "nit")
			},
			want: []string{
				"H0", "C1.0", "C1.1", "G2", "=2|=2", "-3|~", "~|+3", "=4|=4", "=5|=5", "~|+6",
				"=6|=7", "G1",
			},
		},
		{
			name: "a blank body deletes the comment",
			modify: func(s *Session) {
				id := s.AddComment(lineAnchor(SideNew, 3), "nit")
				s.SetComment(id, " \n ")
			},
			want: []string{
				"H0", "G2", "=2|=2", "-3|~", "~|+3", "=4|=4", "=5|=5", "~|+6", "=6|=7", "G1",
			},
		},
		{
			name:   "a blank comment is not added",
			modify: func(s *Session) { assert.Zero(t, s.AddComment(lineAnchor(SideNew, 3), "  ")) },
			want: []string{
				"H0", "G2", "=2|=2", "-3|~", "~|+3", "=4|=4", "=5|=5", "~|+6", "=6|=7", "G1",
			},
			quiet: true,
		},
		{
			name: "an edited comment takes the rows of its body",
			modify: func(s *Session) {
				id := s.AddComment(lineAnchor(SideNew, 3), "nit")
				s.SetComment(id, "a\nb\nc")
			},
			want: []string{
				"H0", "G2", "=2|=2", "-3|~", "~|+3", "C1.0", "C1.1", "C1.2", "C1.3", "=4|=4",
				"=5|=5", "~|+6", "=6|=7", "G1",
			},
		},
		{
			name: "comments on both sides of a split row follow it, the old side first",
			view: ViewSplit,
			modify: func(s *Session) {
				s.AddComment(lineAnchor(SideNew, 3), "new")
				s.AddComment(lineAnchor(SideOld, 3), "old")
			},
			want: []string{
				"H0", "G2", "=2|=2", "-3|+3", "C2.0", "C2.1", "C1.0", "C1.1", "=4|=4", "=5|=5",
				"~|+6", "=6|=7", "G1",
			},
			comment: []int{2, 1},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.ContextLines = 1
			opts.View = tc.view
			s := newFixtureSession(t, opts)
			var changes Change
			s.OnChange = func(c Change) { changes |= c }
			tc.modify(s)
			assert.Equal(t, tc.want, rowStrings(s.Rows()))
			if !tc.quiet {
				assert.NotZero(t, changes&ChangeComments, "observers hear of the comments")
				assert.NotZero(t, changes&ChangeRows)
			}
			for _, id := range tc.comment {
				_, ok := s.Comment(id)
				assert.True(t, ok)
			}
		})
	}
}

func TestSessionCommentsOrder(t *testing.T) {
	opts := DefaultOptions()
	a, b := fixtureChange(), fixtureChange()
	a.OldPath, a.NewPath = "a.go", "a.go"
	b.OldPath, b.NewPath = "b.go", "b.go"
	s := newFixtureSession(t, opts, a, b)
	s.AddComment(Anchor{Path: "b.go", Start: Position{SideNew, 3}, End: Position{SideNew, 3}}, "b3")
	s.AddComment(Anchor{Path: "a.go", Start: Position{SideNew, 6}, End: Position{SideNew, 6}}, "a6")
	s.AddComment(Anchor{Path: "a.go", File: true}, "a")
	s.AddComment(Anchor{Path: "a.go", Start: Position{SideOld, 3}, End: Position{SideOld, 3}}, "a3")

	var bodies []string
	for _, c := range s.Comments() {
		bodies = append(bodies, c.Body)
	}
	assert.Equal(t, []string{"a", "a3", "a6", "b3"}, bodies)
	assert.Equal(t, 3, s.CommentCount(0))
	assert.Equal(t, 1, s.CommentCount(1))

	var heads []string
	for row, ok := s.NextComment(-1); ok; row, ok = s.NextComment(row) {
		id, _ := s.CommentAt(row)
		c, _ := s.Comment(id)
		heads = append(heads, c.Body)
	}
	assert.Equal(t, []string{"a", "a3", "a6", "b3"}, heads, "next comment walks the rows")
	last := len(s.Rows())
	row, ok := s.PrevComment(last)
	require.True(t, ok)
	id, _ := s.CommentAt(row)
	c, _ := s.Comment(id)
	assert.Equal(t, "b3", c.Body)
	_, ok = s.CommentAt(0)
	assert.False(t, ok, "a header is no comment")
}

func TestSessionAnchorAt(t *testing.T) {
	newLine := func(side Side, line int) Anchor { return lineAnchor(side, line) }
	tests := []struct {
		name     string
		view     View
		from, to int
		side     Side
		want     Anchor
		wantErr  error
	}{
		{name: "header", from: 0, to: 0, want: Anchor{Path: "f.go", File: true}},
		{name: "header to a line", from: 0, to: 4, want: Anchor{Path: "f.go", File: true}},
		{name: "gap", from: 1, to: 1, wantErr: ErrNoLine},
		{name: "context", from: 2, to: 2, want: newLine(SideNew, 2)},
		{name: "deletion", from: 3, to: 3, want: newLine(SideOld, 3)},
		{name: "addition", from: 4, to: 4, want: newLine(SideNew, 3)},
		{
			name: "deletion to addition", from: 3, to: 4,
			want: Anchor{Path: "f.go", Start: Position{SideOld, 3}, End: Position{SideNew, 3}},
		},
		{
			name: "backwards", from: 4, to: 3,
			want: Anchor{Path: "f.go", Start: Position{SideOld, 3}, End: Position{SideNew, 3}},
		},
		{
			name: "a gap inside a range", from: 1, to: 2, want: newLine(SideNew, 2),
		},
		{name: "across files", from: 4, to: 12, wantErr: ErrAcrossFiles},
		{name: "past the end", from: 4, to: 99, wantErr: ErrNoLine},
		{name: "old context", view: ViewSplit, from: 2, to: 2, side: SideOld, want: newLine(SideOld, 2)},
		{name: "new context", view: ViewSplit, from: 2, to: 2, side: SideNew, want: newLine(SideNew, 2)},
		{name: "filler", view: ViewSplit, from: 6, to: 6, side: SideOld, wantErr: ErrNoLine},
		{name: "addition beside a filler", view: ViewSplit, from: 6, to: 6, side: SideNew, want: newLine(SideNew, 6)},
		{
			name: "a range skips fillers", view: ViewSplit, from: 5, to: 7, side: SideOld,
			want: Anchor{Path: "f.go", Start: Position{SideOld, 5}, End: Position{SideOld, 6}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.ContextLines = 1
			opts.View = tc.view
			a, b := fixtureChange(), fixtureChange()
			b.OldPath, b.NewPath = "g.go", "g.go"
			s := newFixtureSession(t, opts, a, b)
			got, err := s.AnchorAt(tc.from, tc.to, tc.side)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("comment row", func(t *testing.T) {
		s := newFixtureSession(t, DefaultOptions())
		s.AddComment(Anchor{Path: "f.go", File: true}, "x")
		require.Equal(t, RowComment, s.Rows()[1].Kind)
		_, err := s.AnchorAt(1, 1, SideUnified)
		require.ErrorIs(t, err, ErrNoLine)
	})
}

func TestSessionCommentsGoOutdated(t *testing.T) {
	opts := DefaultOptions()
	opts.ContextLines = 1
	s := newFixtureSession(t, opts)
	changed := fixtureChange()
	d := s.AddComment(lineAnchor(SideNew, 3), "on D")
	x := s.AddComment(lineAnchor(SideNew, 6), "on X")
	g := s.AddComment(Anchor{Path: "f.go", Start: Position{SideOld, 5}, End: Position{SideNew, 7}}, "f to g")
	file := s.AddComment(Anchor{Path: "f.go", File: true}, "file")
	get := func(id int) Comment {
		c, ok := s.Comment(id)
		require.True(t, ok)
		return c
	}
	require.Equal(t, []string{"+X", " g"}, get(g).Quote[1:])

	// A line inserted at the top shifts every new line down.
	shifted := "z\n" + fixtureNew
	s.SetFileData(0, NewFileData(changed, vctrl.FileDiff{Hunks: []vctrl.Hunk{
		{OrigStartLine: 0, OrigLines: 0, NewStartLine: 1, NewLines: 1},
		{OrigStartLine: 4, OrigLines: 1, NewStartLine: 5, NewLines: 1},
		{OrigStartLine: 6, OrigLines: 0, NewStartLine: 8, NewLines: 1},
	}}, []byte(fixtureOld), []byte(shifted), 0))
	assert.Equal(t, lineAnchor(SideNew, 4).Start, get(d).Start, "D moves with its line")
	assert.False(t, get(d).Outdated)
	assert.Equal(t, 7, get(x).End.Line)
	assert.Equal(t, Position{SideOld, 5}, get(g).Start, "the old side did not move")
	assert.Equal(t, Position{SideNew, 8}, get(g).End)
	assert.False(t, get(g).Outdated)

	// D is edited to E.
	edited := "a\nb\nc\nE\ne\nf\nX\ng\nh\n"
	var changes Change
	s.OnChange = func(c Change) { changes |= c }
	s.SetFileData(0, NewFileData(changed, vctrl.FileDiff{Hunks: fixtureHunks}, []byte(fixtureOld), []byte(edited), 0))
	assert.NotZero(t, changes&ChangeComments)
	assert.True(t, get(d).Outdated, "the line it quotes is gone")
	assert.Equal(t, []string{"+D"}, get(d).Quote, "it keeps its quote")
	assert.Equal(t, lineAnchor(SideNew, 4).Start, get(d).Start, "and where it was")
	assert.False(t, get(x).Outdated)
	assert.Equal(t, 6, get(x).End.Line)
	rows := rowStrings(s.Rows())
	assert.Equal(t, []string{"H0", fmt.Sprintf("C%d.0", d), fmt.Sprintf("C%d.1", d)}, rows[:3],
		"an outdated comment shows under the header")

	s.Replace(vctrl.Range{}, nil)
	for _, id := range []int{d, x, g, file} {
		assert.True(t, get(id).Outdated, "the file is gone")
	}
	s.Replace(vctrl.Range{}, []vctrl.FileChange{changed})
	assert.False(t, get(file).Outdated, "the file is back")
	assert.True(t, get(x).Outdated, "until it loads")
	s.SetFileData(0, NewFileData(changed, vctrl.FileDiff{Hunks: fixtureHunks}, []byte(fixtureOld), []byte(fixtureNew), 0))
	assert.False(t, get(x).Outdated)
	assert.False(t, get(d).Outdated, "D is back")
	assert.Equal(t, 3, get(d).Start.Line)
}

func TestSessionReviewQuotes(t *testing.T) {
	s := newFixtureSession(t, DefaultOptions())
	s.AddComment(Anchor{Path: "f.go", Start: Position{SideOld, 3}, End: Position{SideNew, 3}}, "change")
	s.AddComment(Anchor{Path: "f.go", Start: Position{SideNew, 2}, End: Position{SideNew, 4}}, "around")
	s.AddComment(lineAnchor(SideOld, 3), "deleted")
	s.AddComment(Anchor{Path: "f.go", File: true}, "file")
	s.SetSummary("\nLooks good.  \n")
	r := s.Review()
	assert.Equal(t, "Looks good.", r.Summary)
	quotes := map[string][]string{}
	for _, c := range r.Comments {
		quotes[c.Body] = c.Quote
	}
	assert.Equal(t, map[string][]string{
		"change":  {"-d", "+D"},
		"around":  {" c", "-d", "+D", " e"},
		"deleted": {"-d"},
		"file":    nil,
	}, quotes)
	assert.Equal(t, 1, r.Files())
	assert.False(t, r.Empty())
	assert.True(t, Review{Summary: " "}.Empty())

	restored := newFixtureSession(t, DefaultOptions())
	restored.SetReview(r)
	withoutIDs := func(cs []Comment) []Comment {
		for i := range cs {
			cs[i].ID = 0
		}
		return cs
	}
	assert.Equal(t, withoutIDs(r.Comments), withoutIDs(restored.Review().Comments), "a review restores")
}

func TestSessionAddCommentBy(t *testing.T) {
	tests := []struct {
		name   string
		author string
		anchor Anchor
		quote  []string
		want   Comment
	}{
		{
			name: "the author is kept and a missing quote filled", author: "Agent",
			anchor: lineAnchor(SideNew, 3),
			want:   Comment{Author: "Agent", Anchor: lineAnchor(SideNew, 3), Body: "nit", Quote: []string{"+D"}},
		},
		{
			name: "the user's", anchor: lineAnchor(SideOld, 3),
			want: Comment{Anchor: lineAnchor(SideOld, 3), Body: "nit", Quote: []string{"-d"}},
		},
		{
			name: "a quote of lines that moved follows them", author: "Agent",
			anchor: lineAnchor(SideNew, 1), quote: []string{"+X"},
			want: Comment{Author: "Agent", Anchor: lineAnchor(SideNew, 6), Body: "nit", Quote: []string{"+X"}},
		},
		{
			name: "a quote of lines that are gone is outdated", author: "Agent",
			anchor: lineAnchor(SideNew, 3), quote: []string{"+Y"},
			want: Comment{
				Author: "Agent", Anchor: lineAnchor(SideNew, 3), Body: "nit", Quote: []string{"+Y"}, Outdated: true,
			},
		},
		{
			name: "on the file", author: "Agent", anchor: Anchor{Path: "f.go", File: true},
			want: Comment{Author: "Agent", Anchor: Anchor{Path: "f.go", File: true}, Body: "nit"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFixtureSession(t, DefaultOptions())
			id := s.AddCommentBy(tt.author, tt.anchor, "nit\n", tt.quote)
			require.NotZero(t, id)
			got, ok := s.Comment(id)
			require.True(t, ok)
			got.ID = 0
			assert.Equal(t, tt.want, got)
		})
	}
}
