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
	"context"
	"fmt"
	"image"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/cell"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/text"
)

// BaseURI is the namespace of the panes, trees and composers of the
// reviews the workspace opens itself, on the memory scheme.
func BaseURI() workspaceapi.URI {
	return mustURI("memory:///diffview")
}

// PaneURI returns the address, under base, of the pane on side of a
// review of r in the repository at root. A review that is not of a range
// of the repository tells itself apart with key.
func PaneURI(base, root workspaceapi.URI, r vctrl.Range, key string, side Side) workspaceapi.URI {
	return reviewURI(base, "/pane", root, r, key, "pane", side.String())
}

// TreeURI returns the address, under base, of the tree of a review of r
// in the repository at root, told apart with key as PaneURI does.
func TreeURI(base, root workspaceapi.URI, r vctrl.Range, key string) workspaceapi.URI {
	return reviewURI(base, "/tree", root, r, key)
}

// ToolbarURI returns the address, under base, of the toolbar of a review
// of r in the repository at root, told apart with key as PaneURI does.
func ToolbarURI(base, root workspaceapi.URI, r vctrl.Range, key string) workspaceapi.URI {
	return reviewURI(base, "/toolbar", root, r, key)
}

// ComposerURI returns the address, under base, of the composer named
// name of a review of r in the repository at root, told apart with key
// as PaneURI does.
func ComposerURI(base, root workspaceapi.URI, r vctrl.Range, key, name string) workspaceapi.URI {
	return reviewURI(base, "/comment", root, r, key, "comment", name)
}

// reviewURI addresses a resource of a review under base and sub; params
// are pairs of a key and a value.
func reviewURI(base workspaceapi.URI, sub string, root workspaceapi.URI, r vctrl.Range, key string, params ...string) workspaceapi.URI {
	head := r.Head
	if head == "" {
		head = "worktree"
	}
	q := url.Values{}
	q.Set("base", r.Base)
	q.Set("head", head)
	if key != "" {
		q.Set("review", key)
	}
	for i := 0; i+1 < len(params); i += 2 {
		q.Set(params[i], params[i+1])
	}
	u := url.URL{
		Scheme: base.Scheme(), Host: base.Host(),
		Path: strings.TrimSuffix(base.Path(), "/") + sub + root.Path(), RawQuery: q.Encode(),
	}
	return mustURI(u.String())
}

func mustURI(s string) workspaceapi.URI {
	uri, err := workspaceapi.ParseURI(s)
	if err != nil {
		panic(fmt.Sprintf("diffview: unparseable uri %q: %v", s, err))
	}
	return uri
}

// Opener opens buf, addressed by uri, in the editor the user configured.
// The caller refuses the edits the editor makes to buf.
type Opener func(uri workspaceapi.URI, buf *cell.Buffer) (text.Handler, error)

// Pane shows the rows of a Session as one side does, in the editor the
// user configured, over a read-only buffer holding a line per row: its
// motions, searches and selections work as they do in a file. Around the
// editor the pane draws a gutter of line numbers, the tints of changed
// lines past their text, the stripes of the rows a side has no line on
// and the header of the file its first line belongs to.
//
// Enter on a file header or a click on it folds the file; on a gap it
// unfolds the unmodified lines and on a comment it runs OnComment. Every
// other key goes to the editor, unless OnKeys takes it. In an editor
// with modes, Enter and OnKeys only take a key while the editor is ready
// for a command, so that the keys a command of its own waits for, such
// as the o of zo, reach it. The pane refuses edits: entering the insert
// mode of such an editor runs OnInsert instead.
type Pane struct {
	session *Session
	side    Side
	uri     workspaceapi.URI
	styles  Styles
	hatch   tcomponent.HatchStyle
	hatches []tcomponent.Hatch

	buf     *cell.Buffer
	ed      text.Handler
	view    component.Virtual[text.Handler]
	content string
	// fills are the attributes of each row past its text.
	fills         []term.Attributes
	gutter        int
	width, height int
	keys          keyBuffer
	// mouseDown is whether the left button is held, and pressed whether
	// its press folded a file or unfolded a gap, so that the editor does
	// not see the drag that follows.
	mouseDown, pressed bool
	closed             bool

	// OnClose, when set, runs the first time the pane closes.
	OnClose func()
	// OnKeys, when set, sees the keys typed since a binding last ran or
	// a key last went to the editor; visual is whether the editor, which
	// has modes, is selecting rows.
	OnKeys func(keys []term.KeyComb, visual bool) Match
	// OnComment, when set, runs when the user activates the rows of
	// comment id.
	OnComment func(id int)
	// OnInsert, when set, runs when an editor with modes enters its insert
	// mode, which it leaves again, with the rows it selected, else that of
	// its cursor twice.
	OnInsert func(from, to int)
	// Modal is whether the editor has modes, as vi and Helix do.
	Modal bool
}

// NewPane returns a pane over s showing side, addressed by uri, in the
// editor open returns.
func NewPane(
	s *Session, side Side, uri workspaceapi.URI, styles Styles, hatch tcomponent.HatchStyle, open Opener,
) (*Pane, error) {
	p := &Pane{session: s, side: side, uri: uri, styles: styles, hatch: hatch, buf: cell.NewBuffer()}
	p.buf.WithEditor(readOnly{})
	p.load()
	ed, err := open(uri, p.buf)
	if err != nil {
		return nil, err
	}
	p.ed = ed
	p.view.C = ed
	ed.SetWrap(s.Options().WordWrap)
	p.Follow(true)
	return p, nil
}

// URI is the address of the pane.
func (p *Pane) URI() workspaceapi.URI {
	return p.uri
}

// Side is the side of the diff the pane shows.
func (p *Pane) Side() Side {
	return p.side
}

// FlushURI satisfies text.Flushable: it is the address of the pane.
func (p *Pane) FlushURI() workspaceapi.URI {
	return p.uri
}

// Session is the session the pane shows.
func (p *Pane) Session() *Session {
	return p.session
}

// Editor is the editor the pane shows its rows in.
func (p *Pane) Editor() text.Handler {
	return p.ed
}

// Refresh loads the rows and the options the session has now.
func (p *Pane) Refresh() {
	p.load()
	p.ed.SetWrap(p.session.Options().WordWrap)
	p.layout()
}

// Follow scrolls the editor so the first row of the session is its first
// line and, when cursor is set, moves its cursor to the cursor of the
// session, telling the session where that scrolled the editor to.
func (p *Pane) Follow(cursor bool) {
	s := p.session
	p.seekTo(p.lineOf(s.Top()))
	if !cursor {
		return
	}
	row, col := s.Cursor()
	p.ed.SetCursorAtScroll(term.Coordinates{X: col, Y: row})
	p.uncover(false)
	pos := p.ed.CursorAtScroll()
	s.setView(p.topRow(), pos.Y, pos.X)
}

func (p *Pane) load() {
	rows := p.session.Rows()
	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(p.rowText(r))
	}
	if content := b.String(); content != p.content {
		p.content = content
		p.buf.ReloadContents(context.Background(), content)
		// undoing a load would show rows the session does not have
		p.buf.ResetVersion()
	}
	p.paint(rows)
}

func (p *Pane) rowText(r Row) string {
	s := p.session
	switch r.Kind {
	case RowHeader:
		var b strings.Builder
		for _, part := range headerParts(s.Files()[r.File], p.styles) {
			b.WriteString(part.text)
		}
		return b.String()
	case RowGap:
		return gapText(r.Count)
	case RowNotice:
		return s.Notice(r.File)
	case RowComment:
		return p.commentText(r)
	}
	h, old := r.Half(p.side)
	return s.Text(r.File, h, old)
}

// commentBorder starts each row of a comment.
const commentBorder = "┃ "

// shows reports whether the pane draws comment c: in a split view, only
// the pane of its side does.
func (p *Pane) shows(c *Comment) bool {
	return c != nil && (p.side == SideUnified || c.side() == p.side)
}

func (p *Pane) commentText(r Row) string {
	c := p.session.comment(r.Comment)
	if !p.shows(c) {
		return ""
	}
	if r.Part > 0 {
		lines := bodyLines(c.Body)
		if r.Part > len(lines) {
			return commentBorder
		}
		return commentBorder + lines[r.Part-1]
	}
	who := "You"
	switch {
	case c.Outdated:
		who = "Outdated"
	case c.Author != "":
		who = c.Author
	}
	return commentBorder + who + " · " + c.Label()
}

func gapText(count int) string {
	if count == 1 {
		return "⋯ 1 unmodified line"
	}
	return fmt.Sprintf("⋯ %d unmodified lines", count)
}

type headerPart struct {
	text string
	attr term.Attributes
}

// headerParts are the pieces of the header of f, which the pane writes in
// a row and draws as the sticky header.
func headerParts(f *File, st Styles) []headerPart {
	caret := "▾"
	if f.Collapsed {
		caret = "▸"
	}
	statusAttr, letter := st.Status(f.Change.Status)
	name := f.Change.Path()
	if f.Change.OldPath != "" && f.Change.NewPath != "" && f.Change.OldPath != f.Change.NewPath {
		name = f.Change.OldPath + " → " + f.Change.NewPath
	}
	parts := []headerPart{
		{caret, st.Header},
		{" ", st.Header},
		{string(letter), withFg(st.Header, statusAttr)},
		{" " + name + "  ", st.Header},
	}
	if f.Change.Binary {
		return append(parts, headerPart{"binary", withFg(st.Header, st.Muted)})
	}
	return append(parts,
		headerPart{fmt.Sprintf("-%d", f.Change.Dels), withFg(st.Header, st.DelMarker)},
		headerPart{" ", st.Header},
		headerPart{fmt.Sprintf("+%d", f.Change.Adds), withFg(st.Header, st.AddMarker)},
	)
}

func (p *Pane) paint(rows []Row) {
	cells := p.buf.RawCells()
	opts := p.session.Options()
	p.fills = p.fills[:0]
	for y, r := range rows {
		fill := p.styles.Text
		if y < len(cells) {
			switch r.Kind {
			case RowHeader:
				fill = p.styles.Header
				x := 0
				for _, part := range headerParts(p.session.Files()[r.File], p.styles) {
					n := utf8.RuneCountInString(part.text)
					setAttr(cells[y], x, x+n, part.attr)
					x += n
				}
			case RowGap:
				fill = p.styles.Gap
				setAttr(cells[y], 0, len(cells[y]), fill)
			case RowNotice:
				setAttr(cells[y], 0, len(cells[y]), p.styles.Notice)
			case RowLine:
				fill = p.paintLine(cells[y], r, opts)
			case RowComment:
				fill = p.paintComment(cells[y], r)
			}
		}
		p.fills = append(p.fills, fill)
	}
}

// paintComment colours the cells of a row of a comment and returns the
// attributes of the row past its text.
func (p *Pane) paintComment(cells []term.Cell, r Row) term.Attributes {
	c := p.session.comment(r.Comment)
	if !p.shows(c) {
		return p.styles.Text
	}
	tint := withBg(p.styles.Text, p.styles.Comment)
	setAttr(cells, 0, len(cells), withFg(tint, p.styles.Comment))
	border := utf8.RuneCountInString(commentBorder)
	setAttr(cells, 0, border, withFg(tint, p.styles.CommentBorder))
	if r.Part == 0 {
		header := p.styles.CommentHeader
		if c.Outdated {
			header = p.styles.CommentOutdated
		}
		setAttr(cells, border, len(cells), withFg(tint, header))
	}
	return tint
}

// paintLine colours the cells of a source line and returns the
// attributes of the row past its text.
func (p *Pane) paintLine(cells []term.Cell, r Row, opts Options) term.Attributes {
	h, old := r.Half(p.side)
	line := p.styles.Text
	var emphasis term.Attributes
	if opts.Backgrounds {
		switch h.Kind {
		case LineAdd:
			line, emphasis = withBg(line, p.styles.AddLine), p.styles.AddEmphasis
		case LineDel:
			line, emphasis = withBg(line, p.styles.DelLine), p.styles.DelEmphasis
		}
	}
	setAttr(cells, 0, len(cells), line)
	side := SideNew
	if old {
		side = SideOld
	}
	at := runeCells(cells)
	for _, sp := range p.session.Syntax(r.File, side, h.Line) {
		for i := max(0, sp.From); i < sp.To && i < len(at); i++ {
			c := &cells[at[i]]
			if sp.Attr.Fg != term.ColorDefault {
				c.Fg = sp.Attr.Fg
			}
			c.Attrs |= sp.Attr.Attrs
		}
	}
	if emphasis != (term.Attributes{}) {
		for _, e := range p.session.Emphasis(r.File, side, h.Line) {
			for i := max(0, e.From); i < e.To && i < len(at); i++ {
				c := &cells[at[i]]
				c.SetAttributes(withBg(withFg(c.Attributes(), emphasis), emphasis))
			}
		}
	}
	return line
}

// runeCells maps the rune indexes of the text of cells to the cells
// holding them: a cell holds a rune and its combining marks.
func runeCells(cells []term.Cell) []int {
	ret := make([]int, 0, len(cells))
	for i, c := range cells {
		for range 1 + len(c.CombiningRunes()) {
			ret = append(ret, i)
		}
	}
	return ret
}

func setAttr(cells []term.Cell, from, to int, attr term.Attributes) {
	for i := max(0, from); i < to && i < len(cells); i++ {
		cells[i].SetAttributes(attr)
	}
}

// paneLine is a line of the editor: the row it shows and whether it is
// the first line of that row. row is -1 past the last row; bar marks the
// line the editor takes for its search prompt.
type paneLine struct {
	row   int
	first bool
	bar   bool
}

func (p *Pane) lines() []paneLine {
	ret := make([]paneLine, max(0, p.height))
	n := min(len(p.session.Rows()), p.buf.Rows())
	wrap := p.session.Options().WordWrap
	row, sub := p.ed.SeekOffset(), 0
	if wrap {
		row, sub = p.rowAtLine(row)
	}
	for y := range ret {
		switch {
		case y == len(ret)-1 && p.ed.IsSearchMode():
			ret[y] = paneLine{row: -1, bar: true}
			continue
		case row >= n:
			ret[y] = paneLine{row: -1}
			continue
		}
		ret[y] = paneLine{row: row, first: sub == 0}
		sub++
		if !wrap || sub >= p.wrapped(row) {
			row, sub = row+1, 0
		}
	}
	return ret
}

// wrapped is the number of lines the editor wraps row on, counted the
// way component.Scroll does.
func (p *Pane) wrapped(row int) int {
	cells := p.buf.RawCells()
	if row < 0 || row >= len(cells) {
		return 1
	}
	return wrappedLines(cells[row], p.width-p.gutter, p.session.Options().TabWidth)
}

func wrappedLines(cells []term.Cell, width, tabspaces int) int {
	if width <= 0 {
		return 1
	}
	lines, xoffset := 0, 0
	for x, c := range cells {
		if c.Ch == '\t' {
			xoffset += tabspaces - 1
		}
		xi := x + xoffset
		if c.Width > 1 {
			xoffset += int(c.Width) - 1
		}
		if xi >= width && xi/width > lines {
			lines++
		}
	}
	return lines + 1
}

// rowAtLine returns the row on line of the editor and which of its lines
// it is.
func (p *Pane) rowAtLine(line int) (row, sub int) {
	if !p.session.Options().WordWrap {
		return line, 0
	}
	n := p.buf.Rows()
	for row < n {
		h := p.wrapped(row)
		if line < h {
			return row, line
		}
		line -= h
		row++
	}
	return row, 0
}

func (p *Pane) lineOf(row int) int {
	if !p.session.Options().WordWrap {
		return row
	}
	line := 0
	for r := 0; r < row && r < p.buf.Rows(); r++ {
		line += p.wrapped(r)
	}
	return line
}

func (p *Pane) topRow() int {
	row, _ := p.rowAtLine(p.ed.SeekOffset())
	return row
}

func (p *Pane) seekTo(line int) {
	for p.ed.SeekOffset() > line && p.ed.SeekUp() {
	}
	for p.ed.SeekOffset() < line && p.ed.SeekDown() {
	}
}

// sticky returns the file whose header the pane draws over its first
// line: the file of the row there, unless the row is the header itself.
func (p *Pane) sticky(lines []paneLine) (int, bool) {
	rows := p.session.Rows()
	if p.height < StickyMinHeight || len(lines) == 0 || lines[0].row < 0 || lines[0].row >= len(rows) {
		return 0, false
	}
	if r := rows[lines[0].row]; r.Kind != RowHeader {
		return r.File, true
	}
	return 0, false
}

// uncover gets the cursor out from under the sticky header: a scroll
// that dragged it there moves it down a row, as undoing the scroll would
// leave the pane stuck, and a motion that took it there scrolls up.
func (p *Pane) uncover(scrolled bool) {
	if _, ok := p.sticky(p.lines()); !ok {
		return
	}
	pos, _, ok := p.ed.Cursor()
	if !ok || pos.Y != 0 {
		return
	}
	cur := p.ed.CursorAtScroll()
	if scrolled {
		cur.Y++
	} else {
		// Seeking drags the cursor along.
		p.ed.SeekUp()
	}
	p.ed.SetCursorAtScroll(cur)
}

// settle tells the session where the editor is after it handled an
// event, which started with the editor scrolled to offset.
func (p *Pane) settle(offset int) {
	p.uncover(p.ed.SeekOffset() > offset)
	pos := p.ed.CursorAtScroll()
	p.session.SetView(p.topRow(), pos.Y, pos.X)
}

func (p *Pane) layout() {
	p.gutter = min(p.session.GutterWidth(), max(0, p.width))
	p.view.Move(term.Coordinates{X: p.gutter})
	p.view.Resize(max(0, p.width-p.gutter), max(0, p.height))
}

// Resize satisfies tui.Component.
func (p *Pane) Resize(width, height int) {
	p.width, p.height = width, height
	p.layout()
}

// Draw satisfies tui.Component.
func (p *Pane) Draw(w term.Writer) {
	if p.width <= 0 || p.height <= 0 {
		return
	}
	lines := p.lines()
	for y, l := range lines {
		attr := p.styles.Text
		if l.row >= 0 && l.row < len(p.fills) {
			attr = p.fills[l.row]
		}
		if !l.bar {
			// The editor leaves the rest of each row as it finds it.
			fillRow(w, y, p.gutter, p.width, attr)
		}
	}
	p.view.Draw(w)
	rows := p.session.Rows()
	cursor := p.ed.CursorAtScroll().Y
	runs := 0
	from := -1
	flush := func(to int) {
		if from < 0 {
			return
		}
		if runs == len(p.hatches) {
			p.hatches = append(p.hatches, tcomponent.Hatch{})
		}
		p.hatches[runs].Style = p.hatch
		p.hatches[runs].Draw(w, image.Rect(p.gutter, from, p.width, to))
		runs++
		from = -1
	}
	for y, l := range lines {
		filler := !l.bar && (l.row < 0 || p.filler(rows[l.row]))
		switch {
		case filler && from < 0:
			from = y
		case !filler:
			flush(y)
		}
		if !l.bar {
			p.drawGutter(w, y, l, rows, cursor)
		}
	}
	flush(len(lines))
	if file, ok := p.sticky(lines); ok {
		p.drawHeader(w, 0, file)
	}
}

// filler reports whether the pane shows r as a line its side does not
// have, or as a comment of the other side.
func (p *Pane) filler(r Row) bool {
	if r.Kind == RowComment {
		return !p.shows(p.session.comment(r.Comment))
	}
	h, _ := r.Half(p.side)
	return r.Kind == RowLine && h.Kind == LineNone
}

func (p *Pane) drawGutter(w term.Writer, y int, l paneLine, rows []Row, cursor int) {
	if p.gutter == 0 {
		return
	}
	if l.row < 0 {
		fillRow(w, y, 0, p.gutter, p.styles.Text)
		return
	}
	r := rows[l.row]
	switch {
	case r.Kind == RowHeader:
		fillRow(w, y, 0, p.gutter, p.styles.Header)
		return
	case r.Kind == RowGap:
		fillRow(w, y, 0, p.gutter, p.styles.Gap)
		return
	case r.Kind == RowNotice, r.Kind == RowComment, p.filler(r):
		fillRow(w, y, 0, p.gutter, p.styles.Text)
		return
	}
	h, _ := r.Half(p.side)
	marker := p.styles.Number
	switch h.Kind {
	case LineAdd:
		marker = p.styles.AddMarker
	case LineDel:
		marker = p.styles.DelMarker
	}
	attr := withBg(withFg(p.styles.Text, marker), p.fills[l.row])
	if l.row == cursor {
		attr.Attrs |= term.AttrBold
	}
	fillRow(w, y, 0, p.gutter, attr)
	if !l.first {
		return
	}
	opts := p.session.Options()
	x := 0
	if opts.Indicator != IndicatorNone {
		x = 1
		switch {
		case h.Kind == LineContext:
		case opts.Indicator == IndicatorBars:
			drawText(w, 0, y, p.gutter, "▌", attr)
		case h.Kind == LineAdd:
			drawText(w, 0, y, p.gutter, "+", attr)
		default:
			drawText(w, 0, y, p.gutter, "-", attr)
		}
	}
	if opts.LineNumbers {
		drawText(w, x+1, y, p.gutter, fmt.Sprintf("%*d", p.gutter-x-2, h.Line+1), attr)
	}
}

func (p *Pane) drawHeader(w term.Writer, y, file int) {
	f := p.session.Files()[file]
	parts := headerParts(f, p.styles)
	fillRow(w, y, 0, p.width, p.styles.Header)
	// The stats keep to the right edge unless the name needs the room.
	name, stats := parts[:4], parts[4:]
	statsWidth := 0
	for _, part := range stats {
		statsWidth += utf8.RuneCountInString(part.text)
	}
	x := 1
	for _, part := range name {
		x = drawText(w, x, y, p.width, part.text, part.attr)
	}
	if statsX := p.width - statsWidth - 1; x <= statsX {
		x = statsX
	}
	for _, part := range stats {
		x = drawText(w, x, y, p.width, part.text, part.attr)
	}
}

// Close satisfies browserapi.Handler.
func (p *Pane) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	err := p.ed.Close()
	if p.OnClose != nil {
		p.OnClose()
	}
	return err
}

// Selection satisfies tui.Handler.
func (p *Pane) Selection() (string, bool) {
	return p.ed.Selection()
}

// Cursor satisfies tui.Handler.
func (p *Pane) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	pos, style, ok := p.ed.Cursor()
	if !ok {
		return pos, style, false
	}
	pos.X += p.gutter
	return pos, style, true
}

// SeekUp satisfies component.Scrollable.
func (p *Pane) SeekUp() bool {
	offset := p.ed.SeekOffset()
	ok := p.ed.SeekUp()
	p.settle(offset)
	return ok
}

// SeekDown satisfies component.Scrollable.
func (p *Pane) SeekDown() bool {
	offset := p.ed.SeekOffset()
	ok := p.ed.SeekDown()
	p.settle(offset)
	return ok
}

// SeekOffset satisfies component.Scrollable.
func (p *Pane) SeekOffset() int {
	return p.ed.SeekOffset()
}

// MaxSeekOffset satisfies component.Scrollable.
func (p *Pane) MaxSeekOffset() int {
	return p.ed.MaxSeekOffset()
}

// CursorAtScroll returns the cursor as the row of the session and the
// column in its line, as the editor counts them.
func (p *Pane) CursorAtScroll() term.Coordinates {
	return p.ed.CursorAtScroll()
}

// SetCursorAtScroll moves the cursor to a position CursorAtScroll
// returned and scrolls it into view.
func (p *Pane) SetCursorAtScroll(pos term.Coordinates) bool {
	offset := p.ed.SeekOffset()
	ok := p.ed.SetCursorAtScroll(pos)
	p.settle(offset)
	return ok
}

// Location satisfies text.Locator: the file and the position in the
// working tree the cursor is on, or why there is none; see Session.Locate.
func (p *Pane) Location() text.FileLocation {
	pos := p.ed.CursorAtScroll()
	uri, at, err := p.session.Locate(pos.Y, p.side, pos.X)
	if err != nil {
		return text.FileLocation{Reason: err.Error()}
	}
	return text.FileLocation{URI: uri, Position: at}
}

// Activate does what Enter does on row: folds or unfolds a file from
// its header, unfolds a gap and runs OnComment on a comment. It reports
// whether row has such action.
func (p *Pane) Activate(row int) bool {
	s := p.session
	rows := s.Rows()
	if row < 0 || row >= len(rows) {
		return false
	}
	switch r := rows[row]; r.Kind {
	case RowHeader:
		s.SetCollapsed(r.File, !s.Files()[r.File].Collapsed)
		s.SetCursor(s.Header(r.File), 0)
		return true
	case RowGap:
		s.SetCursor(row, 0)
		s.ExpandGap(row)
		return true
	case RowComment:
		if p.OnComment == nil || p.filler(r) {
			return false
		}
		s.SetCursor(row, 0)
		p.OnComment(r.Comment)
		return true
	}
	return false
}

// Handle satisfies tui.Handler.
func (p *Pane) Handle(ev term.Event) (exit, handled bool) {
	offset := p.ed.SeekOffset()
	switch {
	case ev.Type == term.EventMouse:
		exit, handled = p.handleMouse(ev)
	case ev.Type == term.EventKey && !p.ed.IsSearchMode():
		exit, handled = p.keys.handle(ev, p.OnKeys, p.key, p.keyState)
	default:
		exit, handled = p.ed.Handle(ev)
	}
	if !p.closed {
		p.settle(offset)
	}
	return exit, handled
}

func (p *Pane) key(ev term.Event) (exit, handled bool) {
	if ev.Key == term.KeyEnter && ev.Mod == 0 && p.ready() && p.Activate(p.ed.CursorAtScroll().Y) {
		return false, true
	}
	return p.insert(ev)
}

// insert hands ev to the editor and runs OnInsert when ev enters its
// insert mode.
func (p *Pane) insert(ev term.Event) (exit, handled bool) {
	if !p.Modal || p.OnInsert == nil {
		return p.ed.Handle(ev)
	}
	at := p.ed.CursorAtScroll()
	// Entering the insert mode drops the selection.
	from, to, ok := p.SelectedRows()
	if !ok {
		from, to = at.Y, at.Y
	}
	exit, handled = p.ed.Handle(ev)
	if m, ok := p.ed.(interface{ IsInsertMode() bool }); !ok || !m.IsInsertMode() {
		return exit, handled
	}
	_, _ = p.ed.Handle(term.Event{Type: term.EventKey, Key: term.KeyEsc})
	p.ed.SetCursorAtScroll(at)
	p.OnInsert(from, to)
	return exit, true
}

// ready reports whether the pane may take a key from the editor.
func (p *Pane) ready() bool {
	return !p.Modal || p.ed.IsNormalMode()
}

func (p *Pane) keyState() keyState {
	switch {
	case p.ready():
		return keysReady
	case p.selection() != nil:
		return keysVisual
	}
	return keysBusy
}

type selectionBounds interface {
	SelectionBounds() (from, to term.Coordinates, ok bool)
}

// selection returns the selection of the editor, or nil when it selects
// nothing.
func (p *Pane) selection() selectionBounds {
	sb, ok := p.ed.(selectionBounds)
	if !ok {
		return nil
	}
	if _, _, ok := sb.SelectionBounds(); !ok {
		return nil
	}
	return sb
}

// region is an editor whose region is apart from its selection, as that
// between the mark and the point of Emacs is.
type region interface {
	RegionBounds() (from, to term.Coordinates, ok bool)
	DeactivateRegion()
}

// SelectedRows returns the first and the last row the selection of the
// editor covers, or else its active region.
func (p *Pane) SelectedRows() (from, to int, ok bool) {
	var start, end term.Coordinates
	if sb := p.selection(); sb != nil {
		start, end, ok = sb.SelectionBounds()
	} else if r, is := p.ed.(region); is {
		start, end, ok = r.RegionBounds()
	}
	if !ok {
		return 0, 0, false
	}
	return min(start.Y, end.Y), max(start.Y, end.Y), true
}

// Unselect leaves the selection of the editor, as Esc does, and its
// region.
func (p *Pane) Unselect() {
	if p.selection() != nil {
		_, _ = p.ed.Handle(term.Event{Type: term.EventKey, Key: term.KeyEsc})
	}
	if r, ok := p.ed.(region); ok {
		r.DeactivateRegion()
	}
}

// Size returns the width and the height the pane was last resized to.
func (p *Pane) Size() (width, height int) {
	return p.width, p.height
}

func (p *Pane) handleMouse(ev term.Event) (exit, handled bool) {
	switch ev.Key {
	case term.MouseLeft:
		press := !p.mouseDown
		p.mouseDown = true
		if press {
			p.pressed = p.activateAt(ev.MouseY)
		}
		if p.pressed {
			return false, true
		}
	case term.MouseRelease:
		p.mouseDown = false
		if p.pressed {
			p.pressed = false
			return false, true
		}
	}
	ev.MouseX = max(0, ev.MouseX-p.gutter)
	return p.ed.Handle(ev)
}

// activateAt activates the header, the gap or the comment on line y.
func (p *Pane) activateAt(y int) bool {
	lines := p.lines()
	if y < 0 || y >= len(lines) {
		return false
	}
	if file, ok := p.sticky(lines); ok && y == 0 {
		return p.Activate(p.session.Header(file))
	}
	row := lines[y].row
	rows := p.session.Rows()
	if row < 0 || row >= len(rows) {
		return false
	}
	if k := rows[row].Kind; k == RowHeader || k == RowGap || k == RowComment {
		return p.Activate(row)
	}
	return false
}
