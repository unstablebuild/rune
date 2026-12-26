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

// Package diffview renders a multi-file diff the way a code review shows
// it: one or two panes of file sections with folded unmodified lines,
// a tree of the changed files and a toolbar.
package diffview

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/ide/vctrl"
)

// Side selects what a pane shows of each row.
type Side uint8

const (
	// SideUnified interleaves both sides, deletions above additions.
	SideUnified Side = iota
	// SideOld is the left pane of a split view.
	SideOld
	// SideNew is the right pane of a split view.
	SideNew
)

func (s Side) String() string {
	switch s {
	case SideOld:
		return "old"
	case SideNew:
		return "new"
	}
	return "unified"
}

// View is how the panes lay out the two sides of a diff.
type View uint8

const (
	// ViewUnified shows one pane with both sides interleaved.
	ViewUnified View = iota
	// ViewSplit shows the old side and the new side in two panes.
	ViewSplit
)

// Indicator is what the gutter shows next to a changed line.
type Indicator uint8

const (
	// IndicatorBars is a coloured bar.
	IndicatorBars Indicator = iota
	// IndicatorSigns is a "+" or "-".
	IndicatorSigns
	// IndicatorNone leaves the colours of the line to tell.
	IndicatorNone
)

// Options configure how a Session lays out its rows.
type Options struct {
	View View
	// ContextLines is how many unmodified lines are shown around each
	// change; the rest fold into a gap row.
	ContextLines int
	// Backgrounds tints changed lines.
	Backgrounds bool
	LineNumbers bool
	WordWrap    bool
	Indicator   Indicator
	// MaxEmphasisRunes bounds the length of the line pairs whose changed
	// words are emphasised; 0 disables the emphasis.
	MaxEmphasisRunes int
	TabWidth         int
}

// DefaultOptions are the Options a Session starts with when the
// configuration says nothing.
func DefaultOptions() Options {
	return Options{
		ContextLines:     3,
		Backgrounds:      true,
		LineNumbers:      true,
		Indicator:        IndicatorBars,
		MaxEmphasisRunes: 400,
		TabWidth:         4,
	}
}

// RowKind classifies a row of a Session.
type RowKind uint8

const (
	// RowHeader names a file and toggles its section.
	RowHeader RowKind = iota
	// RowGap stands for unmodified lines folded away.
	RowGap
	// RowLine is a source line, on one side or both.
	RowLine
	// RowNotice explains why a file shows no lines.
	RowNotice
	// RowComment is a line of a comment: its header, then a row per line
	// of its body.
	RowComment
)

// LineKind classifies one side of a RowLine.
type LineKind uint8

const (
	// LineNone is a side the row has no line on: a filler in a split
	// view.
	LineNone LineKind = iota
	// LineContext is a line both sides share.
	LineContext
	// LineAdd is a line only the new side has.
	LineAdd
	// LineDel is a line only the old side has.
	LineDel
)

// Half is what a row holds on one side.
type Half struct {
	Kind LineKind
	// Line is the zero-based line on that side.
	Line int
}

// Row is one logical row of a Session; with word wrap on, a row can take
// more than one display line.
type Row struct {
	Kind RowKind
	File int
	// Old and New are the sides of a RowLine. For a RowGap they hold the
	// first line of the unmodified region the gap belongs to, and for a
	// RowComment the sides of the line it follows.
	Old, New Half
	// Count is the number of lines a RowGap folds.
	Count int
	// Comment is the ID of the comment of a RowComment, and Part which of
	// its rows it is: 0 is its header, 1 on the lines of its body.
	Comment, Part int
}

// RuneRange is the half-open range [From, To) of rune indexes of a line.
type RuneRange struct {
	From, To int
}

// Span styles a RuneRange of a line.
type Span struct {
	RuneRange
	Attr term.Attributes
}

// FileState is how far the content of a file has loaded.
type FileState uint8

const (
	// FilePending has not been asked for.
	FilePending FileState = iota
	// FileLoading is being read.
	FileLoading
	// FileLoaded holds its content.
	FileLoaded
	// FileFailed could not be read.
	FileFailed
)

// File is one file of a Session.
type File struct {
	Change    vctrl.FileChange
	State     FileState
	Err       error
	Data      FileData
	Collapsed bool

	syntax   [2][][]Span
	expanded map[int]bool
	// hasData keeps the content of a file that is loading again on
	// screen until the new content replaces it.
	hasData bool
}

// Change tells an observer of a Session what changed.
type Change uint8

const (
	// ChangeRows means the rows were rebuilt.
	ChangeRows Change = 1 << iota
	// ChangeCursor means the cursor moved.
	ChangeCursor
	// ChangeOptions means the Options changed.
	ChangeOptions
	// ChangeComments means a comment or the summary changed.
	ChangeComments
)

var (
	// ErrDeletedLine is what locating a deleted line reports: the line
	// is not in the working tree.
	ErrDeletedLine = errors.New("deleted line: not in the working tree")
	// ErrNotCheckedOut is what locating a line reports when the new side
	// of its file is not the copy in the working tree.
	ErrNotCheckedOut = errors.New("head revision isn't checked out")
	// ErrFolded is what locating a gap reports.
	ErrFolded = errors.New("unmodified lines are folded: expand them first")
	// ErrNoLine is what locating a row without a source line reports.
	ErrNoLine = errors.New("no source line here")
	// ErrAcrossFiles is what anchoring a comment to rows of two files
	// reports.
	ErrAcrossFiles = errors.New("a comment can't span files")
)

// Session holds a multi-file diff, the rows it lays out to and the
// first row and the cursor its panes share. It is not safe for concurrent use: content
// read off the UI goroutine is handed over with SetFileData.
type Session struct {
	Range vctrl.Range
	root  workspaceapi.URI
	opts  Options
	files []*File

	rows        []Row
	headers     []int
	blockStarts []int
	maxLine     int
	rowsDirty   bool

	// top is the first row the panes show.
	top    int
	curRow int
	curCol int
	// anchors, when set, are where the next rebuild puts the cursor and
	// the top row, instead of where they are in the current rows.
	anchors *[2]anchor

	comments  []*Comment
	commentID int
	summary   string
	// placed indexes the comments by where the rows show them, as of the
	// last rebuild.
	placed placement

	// OnChange, when set, is called after every change of the rows, the
	// cursor or the options.
	OnChange func(Change)
	// batching is set while Batch gathers its changes in batched.
	batching bool
	batched  Change
}

// NewSession returns a Session over changes, whose paths are relative to
// the repository at root. Every file starts pending; collapsed lists the
// files that start folded.
func NewSession(
	r vctrl.Range, root workspaceapi.URI, changes []vctrl.FileChange, opts Options,
) *Session {
	s := &Session{Range: r, root: root, opts: normalize(opts), rowsDirty: true}
	for _, c := range changes {
		s.files = append(s.files, &File{Change: c})
	}
	return s
}

func normalize(o Options) Options {
	o.ContextLines = max(0, o.ContextLines)
	if o.TabWidth <= 0 {
		o.TabWidth = 4
	}
	return o
}

// Root is the URI of the repository the paths of the files are relative
// to.
func (s *Session) Root() workspaceapi.URI {
	return s.root
}

// Options returns the current options.
func (s *Session) Options() Options {
	return s.opts
}

// SetOptions replaces the options, keeping the cursor on the same line.
func (s *Session) SetOptions(o Options) {
	o = normalize(o)
	if o == s.opts {
		return
	}
	s.opts = o
	s.rowsDirty = true
	s.notify(ChangeOptions | ChangeRows)
}

// Files returns the files of the session in path order.
func (s *Session) Files() []*File {
	return s.files
}

// Stats returns the number of files, added and deleted lines.
func (s *Session) Stats() (files, adds, dels int) {
	for _, f := range s.files {
		adds += f.Change.Adds
		dels += f.Change.Dels
	}
	return len(s.files), adds, dels
}

// SetFileState records how far file i has loaded.
func (s *Session) SetFileState(i int, state FileState, err error) {
	f := s.files[i]
	f.State, f.Err = state, err
	s.rowsDirty = true
	s.notify(ChangeRows)
}

// SetFileData hands the content of file i over to the session.
func (s *Session) SetFileData(i int, d FileData) {
	f := s.files[i]
	f.State, f.Err, f.Data, f.hasData = FileLoaded, nil, d, true
	f.syntax = [2][][]Span{}
	s.rowsDirty = true
	c := ChangeRows
	if s.recheck(func(j int) bool { return j == i }) {
		c |= ChangeComments
	}
	s.notify(c)
}

// Replace swaps the files of the session for changes across r. A file
// still there keeps its folded state, its unfolded gaps and its content
// until it loads again; every file starts pending. The cursor and the
// top row stay on the same lines where they still exist. The comments
// of a file that is gone are outdated.
func (s *Session) Replace(r vctrl.Range, changes []vctrl.FileChange) {
	s.Rows()
	anchors := [2]anchor{s.anchorAt(s.curRow), s.anchorAt(s.top)}

	byPath := make(map[string]*File, len(s.files))
	for _, f := range s.files {
		byPath[f.Change.Path()] = f
	}
	newIndex := make(map[*File]int, len(changes))
	files := make([]*File, 0, len(changes))
	for _, c := range changes {
		f := &File{Change: c}
		if prev, ok := byPath[c.Path()]; ok {
			f.Collapsed, f.expanded = prev.Collapsed, prev.expanded
			f.Data, f.hasData, f.syntax = prev.Data, prev.hasData, prev.syntax
			newIndex[prev] = len(files)
		}
		files = append(files, f)
	}
	for k, a := range anchors {
		if !a.ok {
			continue
		}
		i, ok := newIndex[s.files[a.file]]
		switch {
		case len(files) == 0:
			anchors[k] = anchor{}
			continue
		case !ok:
			anchors[k] = anchor{ok: true, file: min(a.file, len(files)-1)}
			continue
		}
		a.file, a.row.File = i, i
		anchors[k] = a
	}
	s.Range = r
	s.files = files
	s.anchors = &anchors
	s.rowsDirty = true
	c := ChangeRows
	if s.recheck(func(int) bool { return true }) {
		c |= ChangeComments
	}
	s.notify(c)
}

// SetSyntax sets the syntax highlighting of one side of file i, one
// slice of spans per line. Later spans override earlier ones.
func (s *Session) SetSyntax(i int, side Side, spans [][]Span) {
	if side == SideUnified {
		return
	}
	s.files[i].syntax[side-SideOld] = spans
}

// Syntax returns the highlighting of a line of one side of file i.
func (s *Session) Syntax(i int, side Side, line int) []Span {
	if side == SideUnified {
		return nil
	}
	spans := s.files[i].syntax[side-SideOld]
	if line < 0 || line >= len(spans) {
		return nil
	}
	return spans[line]
}

// Emphasis returns the changed runes of a line of one side of file i.
func (s *Session) Emphasis(i int, side Side, line int) []RuneRange {
	return s.files[i].Data.emphasis(side, line)
}

// SetCollapsed folds or unfolds the section of file i.
func (s *Session) SetCollapsed(i int, collapsed bool) {
	if s.files[i].Collapsed == collapsed {
		return
	}
	s.files[i].Collapsed = collapsed
	s.rowsDirty = true
	s.notify(ChangeRows)
}

// SetAllCollapsed folds or unfolds every file.
func (s *Session) SetAllCollapsed(collapsed bool) {
	for _, f := range s.files {
		f.Collapsed = collapsed
	}
	s.rowsDirty = true
	s.notify(ChangeRows)
}

// FileIndex returns the index of the file whose new or old path is p.
func (s *Session) FileIndex(p string) (int, bool) {
	for i, f := range s.files {
		if f.Change.NewPath == p || f.Change.OldPath == p {
			return i, true
		}
	}
	return 0, false
}

// ExpandGap unfolds the gap at row and reports whether there was one.
func (s *Session) ExpandGap(row int) bool {
	rows := s.Rows()
	if row < 0 || row >= len(rows) || rows[row].Kind != RowGap {
		return false
	}
	r := rows[row]
	f := s.files[r.File]
	if f.expanded == nil {
		f.expanded = make(map[int]bool)
	}
	f.expanded[r.New.Line] = true
	s.rowsDirty = true
	s.notify(ChangeRows)
	return true
}

// Batch runs fn and then calls OnChange once for all that fn changed, if
// anything, rather than after each change: showing a change costs time in
// proportion to all the rows. fn must not call Batch.
func (s *Session) Batch(fn func()) {
	s.batching = true
	fn()
	c := s.batched
	s.batching, s.batched = false, 0
	if c != 0 {
		s.notify(c)
	}
}

// Waiting reports whether the cursor is on a file that shows none of its
// lines because they are still loading.
func (s *Session) Waiting() bool {
	rows := s.Rows()
	if s.curRow >= len(rows) {
		return false
	}
	f := s.files[rows[s.curRow].File]
	return !f.Collapsed && !f.hasData && (f.State == FilePending || f.State == FileLoading)
}

func (s *Session) notify(c Change) {
	if s.batching {
		s.batched |= c
		return
	}
	if s.OnChange != nil {
		s.OnChange(c)
	}
}

// Rows returns the rows of the session, rebuilding them if a change
// invalidated them.
func (s *Session) Rows() []Row {
	if s.rowsDirty {
		s.rebuild()
	}
	return s.rows
}

// Header returns the row of the header of file i.
func (s *Session) Header(i int) int {
	s.Rows()
	return s.headers[i]
}

// FileAt returns the file row belongs to.
func (s *Session) FileAt(row int) (int, bool) {
	rows := s.Rows()
	if row < 0 || row >= len(rows) {
		return 0, false
	}
	return rows[row].File, true
}

type anchor struct {
	ok   bool
	row  Row
	file int
}

func (s *Session) anchorAt(row int) anchor {
	if row < 0 || row >= len(s.rows) {
		return anchor{}
	}
	return anchor{ok: true, row: s.rows[row], file: s.rows[row].File}
}

func (s *Session) rebuild() {
	cur, top := s.anchorAt(s.curRow), s.anchorAt(s.top)
	if s.anchors != nil {
		cur, top = s.anchors[0], s.anchors[1]
		s.anchors = nil
	}

	s.rows = s.rows[:0]
	s.headers = make([]int, len(s.files))
	s.blockStarts = s.blockStarts[:0]
	s.maxLine = 0
	s.place()
	for i, f := range s.files {
		s.headers[i] = len(s.rows)
		header := Row{Kind: RowHeader, File: i}
		s.rows = append(s.rows, header)
		s.maxLine = max(s.maxLine, len(f.Data.Old), len(f.Data.New))
		if f.Collapsed {
			continue
		}
		for _, c := range s.placed.header[i] {
			s.appendComment(header, c)
		}
		if !showsLines(f) {
			s.rows = append(s.rows, Row{Kind: RowNotice, File: i})
			continue
		}
		s.appendFile(i, f)
	}
	s.rowsDirty = false

	s.curRow = s.findAnchor(cur)
	if top.ok {
		s.top = s.findAnchor(top)
	}
	s.top = min(s.top, max(0, len(s.rows)-1))
}

// showsLines reports whether the rows show the lines of f rather than a
// notice.
func showsLines(f *File) bool {
	showData := f.State == FileLoaded || (f.hasData && f.State != FileFailed)
	return showData && f.Data.Notice == ""
}

// placement is where the rows show the comments.
type placement struct {
	// after holds the comments shown after the line they end on.
	after map[placeKey][]*Comment
	// header holds, by file, the comments shown under the header: those
	// on the file, those outdated and those whose lines are not shown.
	header map[int][]*Comment
	// kept holds, by file, the lines comments start and end on, which
	// stay unfolded.
	kept map[int][]Position
}

type placeKey struct {
	file int
	pos  Position
}

func (s *Session) place() {
	p := placement{
		after:  make(map[placeKey][]*Comment),
		header: make(map[int][]*Comment),
		kept:   make(map[int][]Position),
	}
	for _, c := range s.comments {
		i, ok := s.fileOf(c.Path)
		switch {
		case !ok:
		case c.File || c.Outdated || !showsLines(s.files[i]):
			p.header[i] = append(p.header[i], c)
		default:
			k := placeKey{file: i, pos: c.End}
			p.after[k] = append(p.after[k], c)
			p.kept[i] = append(p.kept[i], c.Start, c.End)
		}
	}
	s.placed = p
}

// appendLine appends a RowLine and the comments that end on it.
func (s *Session) appendLine(r Row) {
	s.rows = append(s.rows, r)
	for _, h := range [...]struct {
		side Side
		half Half
	}{{SideOld, r.Old}, {SideNew, r.New}} {
		if h.half.Kind == LineNone {
			continue
		}
		for _, c := range s.placed.after[placeKey{file: r.File, pos: Position{Side: h.side, Line: h.half.Line}}] {
			s.appendComment(r, c)
		}
	}
}

func (s *Session) appendComment(after Row, c *Comment) {
	for part := range 1 + len(bodyLines(c.Body)) {
		s.rows = append(s.rows, Row{
			Kind: RowComment, File: after.File, Old: after.Old, New: after.New,
			Comment: c.ID, Part: part,
		})
	}
}

func bodyLines(body string) []string {
	return strings.Split(body, "\n")
}

// findAnchor finds the row a showed before a rebuild: the same row if
// it is still there, else the first row of its file at or past its
// line, else the file header.
func (s *Session) findAnchor(a anchor) int {
	if !a.ok || len(s.rows) == 0 {
		return 0
	}
	if a.file >= len(s.headers) {
		return len(s.rows) - 1
	}
	start := s.headers[a.file]
	end := len(s.rows)
	if a.file+1 < len(s.headers) {
		end = s.headers[a.file+1]
	}
	pos, hasPos := rowPos(a.row)
	fallback := start
	if a.row.Kind == RowComment {
		// The rows of a comment follow it across views, up to its last
		// one when its body shrank.
		last := -1
		for r := start; r < end; r++ {
			if row := s.rows[r]; row.Kind == RowComment && row.Comment == a.row.Comment {
				if row.Part == a.row.Part {
					return r
				}
				last = r
			}
		}
		if last >= 0 {
			return last
		}
	}
	for r := start; r < end; r++ {
		row := s.rows[r]
		if row == a.row {
			return r
		}
		if p, ok := rowPos(row); hasPos && ok && p >= pos && fallback == start {
			fallback = r
		}
	}
	if (a.row.Kind == RowLine || a.row.Kind == RowComment) && a.row.New.Kind == LineNone && a.row.Old.Kind != LineNone {
		// A deletion moving between views keeps its old line, and so does
		// a comment that followed one.
		for r := start; r < end; r++ {
			if row := s.rows[r]; row.Kind == RowLine && row.Old == a.row.Old {
				return r
			}
		}
	}
	return fallback
}

// rowPos orders the rows of a file by their new-side line; a comment
// takes the line it follows.
func rowPos(r Row) (int, bool) {
	switch {
	case r.Kind == RowGap:
		return r.New.Line, true
	case (r.Kind == RowLine || r.Kind == RowComment) && r.New.Kind != LineNone:
		return r.New.Line, true
	}
	return 0, false
}

func (s *Session) appendFile(i int, f *File) {
	d := &f.Data
	prevOld, prevNew := 0, 0
	for k := 0; k <= len(d.blocks); k++ {
		nextOld, nextNew := len(d.Old), len(d.New)
		if k < len(d.blocks) {
			nextOld, nextNew = d.blocks[k].oldStart, d.blocks[k].newStart
		}
		if n := min(nextOld-prevOld, nextNew-prevNew); n > 0 {
			s.appendUnmodified(i, f, prevOld, prevNew, n, k == 0, k == len(d.blocks))
		}
		if k < len(d.blocks) {
			b := d.blocks[k]
			s.appendBlock(i, b)
			prevOld, prevNew = b.oldStart+b.oldCount, b.newStart+b.newCount
		}
	}
}

func (s *Session) appendUnmodified(i int, f *File, oldStart, newStart, n int, first, last bool) {
	head, tail := s.opts.ContextLines, s.opts.ContextLines
	if first {
		head = 0
	}
	if last {
		tail = 0
	}
	context := func(from, to int) {
		for j := from; j < to; j++ {
			s.appendLine(Row{
				Kind: RowLine, File: i,
				Old: Half{Kind: LineContext, Line: oldStart + j},
				New: Half{Kind: LineContext, Line: newStart + j},
			})
		}
	}
	if f.expanded[newStart] || n <= head+tail || s.keeps(i, oldStart+head, newStart+head, n-head-tail) {
		context(0, n)
		return
	}
	context(0, head)
	s.rows = append(s.rows, Row{
		Kind: RowGap, File: i,
		Old:   Half{Line: oldStart},
		New:   Half{Line: newStart},
		Count: n - head - tail,
	})
	context(n-tail, n)
}

// keeps reports whether a comment of file i starts or ends in the n
// unmodified lines from oldStart and newStart.
func (s *Session) keeps(i, oldStart, newStart, n int) bool {
	for _, p := range s.placed.kept[i] {
		start := newStart
		if p.Side == SideOld {
			start = oldStart
		}
		if p.Line >= start && p.Line < start+n {
			return true
		}
	}
	return false
}

func (s *Session) appendBlock(i int, b block) {
	s.blockStarts = append(s.blockStarts, len(s.rows))
	del := func(j int) Half { return Half{Kind: LineDel, Line: b.oldStart + j} }
	add := func(j int) Half { return Half{Kind: LineAdd, Line: b.newStart + j} }
	if s.opts.View == ViewUnified {
		for j := range b.oldCount {
			s.appendLine(Row{Kind: RowLine, File: i, Old: del(j)})
		}
		for j := range b.newCount {
			s.appendLine(Row{Kind: RowLine, File: i, New: add(j)})
		}
		return
	}
	for j := range max(b.oldCount, b.newCount) {
		r := Row{Kind: RowLine, File: i}
		if j < b.oldCount {
			r.Old = del(j)
		}
		if j < b.newCount {
			r.New = add(j)
		}
		s.appendLine(r)
	}
}

// MaxLineNumber is the largest line number any loaded file shows, for
// sizing the gutters alike.
func (s *Session) MaxLineNumber() int {
	s.Rows()
	return s.maxLine
}

// Half returns the half a pane on side shows of r: for the unified
// side, the new line unless the row only has an old one.
func (r Row) Half(side Side) (h Half, old bool) {
	switch side {
	case SideOld:
		return r.Old, true
	case SideNew:
		return r.New, false
	}
	if r.New.Kind != LineNone {
		return r.New, false
	}
	return r.Old, true
}

// Text returns the text of a half of a row of file i.
func (s *Session) Text(i int, h Half, old bool) string {
	if h.Kind == LineNone {
		return ""
	}
	lines := s.files[i].Data.New
	if old {
		lines = s.files[i].Data.Old
	}
	if h.Line < 0 || h.Line >= len(lines) {
		return ""
	}
	return lines[h.Line]
}

// Notice returns the text of the notice row of file i.
func (s *Session) Notice(i int) string {
	f := s.files[i]
	switch f.State {
	case FilePending, FileLoading:
		return "Loading…"
	case FileFailed:
		return fmt.Sprintf("Could not load the diff: %v", f.Err)
	}
	return f.Data.Notice
}

// GutterWidth is the width of the gutter of every pane.
func (s *Session) GutterWidth() int {
	s.Rows()
	return s.gutterWidth()
}

func (s *Session) gutterWidth() int {
	w := 0
	if s.opts.Indicator != IndicatorNone {
		w++
	}
	if s.opts.LineNumbers {
		return w + digits(s.maxLine) + 2
	}
	return w + 1
}

func digits(n int) int {
	d := 1
	for n >= 10 {
		n /= 10
		d++
	}
	return d
}

// Top is the first row the panes show.
func (s *Session) Top() int {
	s.Rows()
	return s.top
}

// Cursor returns the row of the cursor and its column in that row.
func (s *Session) Cursor() (row, col int) {
	s.Rows()
	return s.curRow, s.curCol
}

// SetCursor moves the cursor, clamping it to the rows.
func (s *Session) SetCursor(row, col int) {
	s.Rows()
	s.SetView(s.top, row, col)
}

// SetView scrolls the panes to show top first and moves the cursor,
// clamping both to the rows.
func (s *Session) SetView(top, row, col int) {
	if s.setView(top, row, col) {
		s.notify(ChangeCursor)
	}
}

// setView is SetView without the notification, for a pane telling the
// session where its editor scrolled to on its own.
func (s *Session) setView(top, row, col int) (changed bool) {
	rows := s.Rows()
	last := max(0, len(rows)-1)
	top = min(max(0, top), last)
	row = min(max(0, row), last)
	col = max(0, col)
	if top == s.top && row == s.curRow && col == s.curCol {
		return false
	}
	s.top, s.curRow, s.curCol = top, row, col
	return true
}

// StickyMinHeight is the height from which panes keep the header of
// the file their first line belongs to drawn over that line.
const StickyMinHeight = 4

// Reveal puts the cursor on row and scrolls row to the top of the
// panes.
func (s *Session) Reveal(row int) {
	s.Rows()
	s.SetView(row, row, 0)
}

// NextHunk returns the first row of the change block after row.
func (s *Session) NextHunk(row int) (int, bool) {
	s.Rows()
	i := sort.SearchInts(s.blockStarts, row+1)
	if i >= len(s.blockStarts) {
		return 0, false
	}
	return s.blockStarts[i], true
}

// PrevHunk returns the first row of the change block before row.
func (s *Session) PrevHunk(row int) (int, bool) {
	s.Rows()
	i := sort.SearchInts(s.blockStarts, row) - 1
	if i < 0 {
		return 0, false
	}
	return s.blockStarts[i], true
}

// NextFile returns the header row of the file after the one at row.
func (s *Session) NextFile(row int) (int, bool) {
	s.Rows()
	i := sort.SearchInts(s.headers, row+1)
	if i >= len(s.headers) {
		return 0, false
	}
	return s.headers[i], true
}

// PrevFile returns the header row of the file before row, or of the
// file of row when row is past its header.
func (s *Session) PrevFile(row int) (int, bool) {
	s.Rows()
	i := sort.SearchInts(s.headers, row) - 1
	if i < 0 {
		return 0, false
	}
	return s.headers[i], true
}

// Locate maps a rune column of row, as a pane on side shows it, to the
// file and position it is in the working tree. Context lines of the old
// side map to their twins on the new side; deleted lines, fillers, gaps
// and notices have no position there.
func (s *Session) Locate(row int, side Side, col int) (workspaceapi.URI, term.Coordinates, error) {
	rows := s.Rows()
	if row < 0 || row >= len(rows) {
		return workspaceapi.URI{}, term.Coordinates{}, ErrNoLine
	}
	r := rows[row]
	f := s.files[r.File]
	var line int
	switch r.Kind {
	case RowGap:
		return workspaceapi.URI{}, term.Coordinates{}, ErrFolded
	case RowNotice, RowComment:
		return workspaceapi.URI{}, term.Coordinates{}, ErrNoLine
	case RowHeader:
		if f.Change.NewPath == "" {
			return workspaceapi.URI{}, term.Coordinates{}, ErrDeletedLine
		}
		col = 0
	case RowLine:
		h, _ := r.Half(side)
		switch h.Kind {
		case LineNone:
			return workspaceapi.URI{}, term.Coordinates{}, ErrNoLine
		case LineDel:
			return workspaceapi.URI{}, term.Coordinates{}, ErrDeletedLine
		}
		// A context line of the old side has the same text as its twin.
		line = r.New.Line
		col = min(col, len([]rune(s.Text(r.File, r.New, false))))
	}
	if !f.Change.InWorktree {
		return workspaceapi.URI{}, term.Coordinates{}, ErrNotCheckedOut
	}
	return workspaceapi.Join(s.root, f.Change.NewPath), term.Coordinates{X: col, Y: line}, nil
}

// RowOf returns the row that shows line of the new side of file i,
// unfolding the gap that hides it; ok is false when the file has no such
// line or its content has not loaded.
func (s *Session) RowOf(i int, line int) (int, bool) {
	f := s.files[i]
	if f.State != FileLoaded || line < 0 || line >= len(f.Data.New) {
		return 0, false
	}
	if f.Collapsed {
		s.SetCollapsed(i, false)
	}
	for range 2 {
		rows := s.Rows()
		start := s.headers[i]
		end := len(rows)
		if i+1 < len(s.headers) {
			end = s.headers[i+1]
		}
		for r := start; r < end; r++ {
			row := rows[r]
			if row.Kind == RowLine && row.New.Kind != LineNone && row.New.Line == line {
				return r, true
			}
			if row.Kind == RowGap && row.New.Line <= line {
				head := s.opts.ContextLines
				if row.Old.Line == 0 && row.New.Line == 0 {
					// The unmodified lines that start the file show no
					// context above the gap.
					head = 0
				}
				if line >= row.New.Line+head && line < row.New.Line+head+row.Count {
					s.ExpandGap(r)
					break
				}
			}
		}
	}
	return 0, false
}

// fileOf returns the index of the file whose path, as FileChange.Path
// names it, is p.
func (s *Session) fileOf(p string) (int, bool) {
	for i, f := range s.files {
		if f.Change.Path() == p {
			return i, true
		}
	}
	return 0, false
}

// positionAt returns the line a pane on side shows on r: in the unified
// view, the old line of a deletion and the new line of anything else.
func positionAt(r Row, side Side) (Position, bool) {
	if r.Kind != RowLine {
		return Position{}, false
	}
	switch {
	case side == SideOld && r.Old.Kind != LineNone:
		return Position{Side: SideOld, Line: r.Old.Line}, true
	case side == SideNew && r.New.Kind != LineNone:
		return Position{Side: SideNew, Line: r.New.Line}, true
	case side != SideUnified:
		return Position{}, false
	case r.Old.Kind == LineDel:
		return Position{Side: SideOld, Line: r.Old.Line}, true
	case r.New.Kind != LineNone:
		return Position{Side: SideNew, Line: r.New.Line}, true
	}
	return Position{}, false
}

// AnchorAt returns what a comment on the rows from from to to, as a pane
// on side shows them, is about: the whole file from its header, else
// the lines from the first to the last row with a line on side. The
// rows must be of one file and hold a line.
func (s *Session) AnchorAt(from, to int, side Side) (Anchor, error) {
	rows := s.Rows()
	if from > to {
		from, to = to, from
	}
	if from < 0 || to >= len(rows) {
		return Anchor{}, ErrNoLine
	}
	if rows[from].File != rows[to].File {
		return Anchor{}, ErrAcrossFiles
	}
	a := Anchor{Path: s.files[rows[from].File].Change.Path()}
	if rows[from].Kind == RowHeader {
		a.File = true
		return a, nil
	}
	first, last := -1, -1
	for r := from; r <= to; r++ {
		if p, ok := positionAt(rows[r], side); ok {
			if first < 0 {
				first, a.Start = r, p
			}
			last, a.End = r, p
		}
	}
	if first < 0 || last < 0 {
		return Anchor{}, ErrNoLine
	}
	return a, nil
}

// trimBody drops the blank lines around a body and the spaces ending it.
func trimBody(body string) string {
	body = strings.TrimRight(body, " \t\r\n")
	for {
		line, rest, ok := strings.Cut(body, "\n")
		if !ok || strings.TrimSpace(line) != "" {
			return body
		}
		body = rest
	}
}

// AddComment adds a comment with body on a, unfolding the file it is
// on, and returns its ID. A blank body adds nothing and returns 0.
func (s *Session) AddComment(a Anchor, body string) int {
	return s.AddCommentBy("", a, body, nil)
}

// AddCommentBy adds a comment as AddComment does, written by author, as
// "Agent", or by the user when author is empty. quote is the lines the
// comment was written on, as Comment.Quote holds them: when they moved
// the comment follows them, and when they are gone it is outdated. A
// nil quote takes the lines of a.
func (s *Session) AddCommentBy(author string, a Anchor, body string, quote []string) int {
	body = trimBody(body)
	if strings.TrimSpace(body) == "" {
		return 0
	}
	s.commentID++
	c := &Comment{ID: s.commentID, Author: author, Anchor: a, Body: body, Quote: slices.Clone(quote)}
	s.comments = append(s.comments, c)
	s.recheck(func(int) bool { return true }, c)
	if i, ok := s.fileOf(a.Path); ok {
		s.files[i].Collapsed = false
	}
	s.rowsDirty = true
	s.notify(ChangeRows | ChangeComments)
	return c.ID
}

// SetComment replaces the body of comment id; a blank body deletes it.
func (s *Session) SetComment(id int, body string) {
	body = trimBody(body)
	for k, c := range s.comments {
		if c.ID != id {
			continue
		}
		if strings.TrimSpace(body) == "" {
			s.comments = append(s.comments[:k], s.comments[k+1:]...)
		} else if body == c.Body {
			return
		} else {
			c.Body = body
		}
		s.rowsDirty = true
		s.notify(ChangeRows | ChangeComments)
		return
	}
}

// Comment returns comment id.
func (s *Session) Comment(id int) (Comment, bool) {
	c := s.comment(id)
	if c == nil {
		return Comment{}, false
	}
	ret := *c
	ret.Quote = slices.Clone(c.Quote)
	return ret, true
}

func (s *Session) comment(id int) *Comment {
	for _, c := range s.comments {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// CommentAt returns the comment row is a row of.
func (s *Session) CommentAt(row int) (int, bool) {
	rows := s.Rows()
	if row < 0 || row >= len(rows) || rows[row].Kind != RowComment {
		return 0, false
	}
	return rows[row].Comment, true
}

// Comments returns the comments in the order of their files, those on a
// whole file first, then by line. Comments of a file no longer in the
// session come last.
func (s *Session) Comments() []Comment {
	type keyed struct {
		c    Comment
		file int
	}
	ret := make([]keyed, 0, len(s.comments))
	for _, c := range s.comments {
		i, ok := s.fileOf(c.Path)
		if !ok {
			i = len(s.files)
		}
		k := keyed{c: *c, file: i}
		k.c.Quote = slices.Clone(c.Quote)
		ret = append(ret, k)
	}
	sort.SliceStable(ret, func(a, b int) bool {
		x, y := ret[a], ret[b]
		switch {
		case x.file != y.file:
			return x.file < y.file
		case x.c.Path != y.c.Path:
			return x.c.Path < y.c.Path
		case x.c.File != y.c.File:
			return x.c.File
		case x.c.End.Line != y.c.End.Line:
			return x.c.End.Line < y.c.End.Line
		case x.c.End.Side != y.c.End.Side:
			return x.c.End.Side < y.c.End.Side
		}
		return x.c.ID < y.c.ID
	})
	comments := make([]Comment, len(ret))
	for k, c := range ret {
		comments[k] = c.c
	}
	return comments
}

// CommentCount returns the number of comments on file i.
func (s *Session) CommentCount(i int) int {
	p := s.files[i].Change.Path()
	n := 0
	for _, c := range s.comments {
		if c.Path == p {
			n++
		}
	}
	return n
}

// SetSummary replaces the summary of the review.
func (s *Session) SetSummary(summary string) {
	summary = trimBody(summary)
	if summary == s.summary {
		return
	}
	s.summary = summary
	s.notify(ChangeComments)
}

// Summary returns the summary of the review.
func (s *Session) Summary() string {
	return s.summary
}

// SetReview replaces the summary and the comments with those of r,
// which get new IDs. A comment whose lines moved since its quote was
// taken follows them; one whose lines are gone is outdated.
func (s *Session) SetReview(r Review) {
	s.summary = trimBody(r.Summary)
	s.comments = s.comments[:0]
	for _, c := range r.Comments {
		body := trimBody(c.Body)
		if strings.TrimSpace(body) == "" {
			continue
		}
		s.commentID++
		s.comments = append(s.comments, &Comment{
			ID: s.commentID, Author: c.Author, Anchor: c.Anchor, Body: body,
			Quote: slices.Clone(c.Quote), Outdated: c.Outdated,
		})
	}
	s.recheck(func(int) bool { return true })
	s.rowsDirty = true
	s.notify(ChangeRows | ChangeComments)
}

// Review returns the summary and the comments, as Comments orders them.
func (s *Session) Review() Review {
	return Review{Summary: s.summary, Comments: s.Comments()}
}

// NextComment returns the first row of the comment after row.
func (s *Session) NextComment(row int) (int, bool) {
	rows := s.Rows()
	for r := max(0, row+1); r < len(rows); r++ {
		if rows[r].Kind == RowComment && rows[r].Part == 0 {
			return r, true
		}
	}
	return 0, false
}

// PrevComment returns the first row of the comment before row.
func (s *Session) PrevComment(row int) (int, bool) {
	rows := s.Rows()
	for r := min(row, len(rows)) - 1; r >= 0; r-- {
		if rows[r].Kind == RowComment && rows[r].Part == 0 {
			return r, true
		}
	}
	return 0, false
}

// recheck checks that the comments of the files only accepts, or of
// cs when given, are still on the lines they quote, moving those whose
// lines moved and outdating those whose lines are gone. File -1 stands
// for a file no longer in the session. It reports whether a comment
// changed.
func (s *Session) recheck(only func(file int) bool, cs ...*Comment) bool {
	if len(cs) == 0 {
		cs = s.comments
	}
	lines := make(map[int][]diffLine)
	changed := false
	for _, c := range cs {
		i, ok := s.fileOf(c.Path)
		if !ok {
			i = -1
		}
		if !only(i) {
			continue
		}
		before := *c
		switch {
		case !ok:
			c.Outdated = true
		case c.File:
			c.Outdated = false
		case !s.files[i].hasData:
		default:
			ls, ok := lines[i]
			if !ok {
				ls = s.files[i].Data.unified()
				lines[i] = ls
			}
			if q, ok := quoteOf(ls, c.Start, c.End); ok && (len(c.Quote) == 0 || slices.Equal(q, c.Quote)) {
				c.Quote, c.Outdated = q, false
			} else if start, end, ok := relocate(ls, c.Quote, c.Start, c.End); ok {
				c.Start, c.End, c.Outdated = start, end, false
			} else {
				c.Outdated = true
			}
		}
		if c.Outdated != before.Outdated || c.Start != before.Start || c.End != before.End ||
			len(c.Quote) != len(before.Quote) {
			changed = true
		}
	}
	return changed
}
