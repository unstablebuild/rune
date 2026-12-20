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
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/text"
)

// Icons are the glyphs the tree draws before its entries.
type Icons struct {
	// Extensions maps a file extension, dot included, to its icon.
	Extensions    map[string]rune
	Directory     rune
	OpenDirectory rune
	Default       rune
}

const (
	// treeFooterHeight is the divider and the four stats rows.
	treeFooterHeight = 5
	// treePad is the margin left of the entries.
	treePad = 1
)

// commentIcon stands for the comments of a file in the tree.
const commentIcon = '\uf27b'

type treeNode struct {
	// name is what the tree shows: a file name, or the path of a run
	// of directories that hold a single directory each.
	name  string
	path  string
	depth int
	dir   bool
	file  int
}

type treeDir struct {
	dirs  map[string]*treeDir
	files []int
}

// Tree lists the files of a Session as a directory tree, in the editor
// the user configured over a read-only buffer with a line per entry,
// with the number of comments of each file, above the stats of the
// diff. Enter or a click opens the entry under it: a file reveals in the
// panes and a directory folds. Every other key goes to the editor,
// unless OnKeys takes it. In an editor with modes, Enter and OnKeys only
// take a key while the editor is ready for a command, as in a Pane.
type Tree struct {
	session *Session
	styles  Styles
	icons   Icons
	uri     workspaceapi.URI

	buf           *cell.Buffer
	ed            text.Handler
	view          component.Virtual[text.Handler]
	content       string
	nodes         []treeNode
	collapsed     map[string]bool
	width, height int
	keys          keyBuffer
	mouseDown     bool
	closed        bool

	// OnOpen, when set, runs when the user opens file i of the session.
	OnOpen func(i int)
	// OnClose, when set, runs the first time the tree closes.
	OnClose func()
	// OnKeys, when set, sees the keys typed since a binding last ran or
	// a key last went to the editor. The tree is never visual.
	OnKeys func(keys []term.KeyComb, visual bool) Match
	// Modal is whether the editor has modes, as vi and Helix do.
	Modal bool
	// Hint, when set, is the last row of the tree, given room for an
	// entry above it.
	Hint string
}

// NewTree returns a tree over the files of s, addressed by uri, in the
// editor open returns.
func NewTree(s *Session, uri workspaceapi.URI, styles Styles, icons Icons, open Opener) (*Tree, error) {
	t := &Tree{
		session: s, styles: styles, icons: icons, uri: uri,
		buf: cell.NewBuffer(), collapsed: make(map[string]bool),
	}
	t.buf.WithEditor(readOnly{})
	t.rebuild()
	t.load()
	ed, err := open(uri, t.buf)
	if err != nil {
		return nil, err
	}
	t.ed = ed
	t.view.C = ed
	t.view.Move(term.Coordinates{X: treePad})
	ed.SetWrap(false)
	return t, nil
}

// URI is the address of the tree.
func (t *Tree) URI() workspaceapi.URI {
	return t.uri
}

// FlushURI satisfies text.Flushable: it is the address of the tree.
func (t *Tree) FlushURI() workspaceapi.URI {
	return t.uri
}

// Editor is the editor the tree shows its entries in.
func (t *Tree) Editor() text.Handler {
	return t.ed
}

// Refresh rebuilds the tree from the files the session has now, keeping
// the cursor on its entry.
func (t *Tree) Refresh() {
	t.reload(t.cursorPath())
}

func (t *Tree) cursorPath() string {
	if n := t.ed.CursorAtScroll().Y; n >= 0 && n < len(t.nodes) {
		return t.nodes[n].path
	}
	return ""
}

// reload rebuilds the entries and puts the cursor on the one at p.
func (t *Tree) reload(p string) {
	t.rebuild()
	t.load()
	for n, node := range t.nodes {
		if node.path == p {
			t.ed.SetCursorAtScroll(term.Coordinates{Y: n})
			return
		}
	}
}

func (t *Tree) rebuild() {
	root := &treeDir{dirs: make(map[string]*treeDir)}
	for i, f := range t.session.Files() {
		dir := root
		parts := strings.Split(f.Change.Path(), "/")
		for _, p := range parts[:len(parts)-1] {
			next, ok := dir.dirs[p]
			if !ok {
				next = &treeDir{dirs: make(map[string]*treeDir)}
				dir.dirs[p] = next
			}
			dir = next
		}
		dir.files = append(dir.files, i)
	}
	t.nodes = t.nodes[:0]
	t.flatten(root, "", 0)
}

func (t *Tree) flatten(d *treeDir, prefix string, depth int) {
	names := make([]string, 0, len(d.dirs))
	for name := range d.dirs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		sub := d.dirs[name]
		label := name
		// a directory holding a single directory and no file says
		// nothing on its own line
		for len(sub.files) == 0 && len(sub.dirs) == 1 {
			for only, next := range sub.dirs {
				label += "/" + only
				sub = next
			}
		}
		p := path.Join(prefix, label)
		t.nodes = append(t.nodes, treeNode{name: label, path: p, depth: depth, dir: true})
		if !t.collapsed[p] {
			t.flatten(sub, p, depth+1)
		}
	}
	files := t.session.Files()
	for _, i := range d.files {
		p := files[i].Change.Path()
		t.nodes = append(t.nodes, treeNode{name: path.Base(p), path: p, depth: depth, file: i})
	}
}

// entry returns the text of node and where its name starts in it.
func (t *Tree) entry(n treeNode) (string, int) {
	var b strings.Builder
	b.WriteString(strings.Repeat("  ", n.depth))
	if n.dir {
		if t.collapsed[n.path] {
			b.WriteString("▸ ")
		} else {
			b.WriteString("▾ ")
		}
	} else {
		b.WriteString("  ")
	}
	start := utf8.RuneCountInString(b.String())
	if icon := t.icon(n); icon != 0 {
		b.WriteRune(icon)
		b.WriteByte(' ')
	}
	b.WriteString(n.name)
	return b.String(), start
}

func (t *Tree) load() {
	lines := make([]string, len(t.nodes))
	starts := make([]int, len(t.nodes))
	for n, node := range t.nodes {
		lines[n], starts[n] = t.entry(node)
	}
	if content := strings.Join(lines, "\n"); content != t.content {
		t.content = content
		t.buf.ReloadContents(context.Background(), content)
		t.buf.ResetVersion()
	}
	cells := t.buf.RawCells()
	files := t.session.Files()
	for n, node := range t.nodes {
		if n >= len(cells) {
			break
		}
		setAttr(cells[n], 0, len(cells[n]), t.styles.Text)
		if node.dir {
			setAttr(cells[n], 0, starts[n], withFg(t.styles.Text, t.styles.Muted))
			continue
		}
		status, _ := t.styles.Status(files[node.file].Change.Status)
		setAttr(cells[n], starts[n], len(cells[n]), withFg(t.styles.Text, status))
	}
}

// Follow moves the cursor to file i, unfolding the directories that
// hold it.
func (t *Tree) Follow(i int) {
	files := t.session.Files()
	if i < 0 || i >= len(files) {
		return
	}
	p := files[i].Change.Path()
	changed := false
	for dir, folded := range t.collapsed {
		if folded && strings.HasPrefix(p, dir+"/") {
			t.collapsed[dir] = false
			changed = true
		}
	}
	if changed {
		t.rebuild()
		t.load()
	}
	for n, node := range t.nodes {
		if !node.dir && node.file == i {
			if t.ed.CursorAtScroll().Y != n {
				t.ed.SetCursorAtScroll(term.Coordinates{Y: n})
			}
			return
		}
	}
}

// hintHeight is the rows Hint takes.
func (t *Tree) hintHeight() int {
	if t.Hint == "" || t.height < 2 {
		return 0
	}
	return 1
}

func (t *Tree) listHeight() int {
	h := t.height - t.hintHeight()
	if h >= treeFooterHeight+3 {
		return h - treeFooterHeight
	}
	return h
}

// Resize satisfies tui.Component.
func (t *Tree) Resize(width, height int) {
	t.width, t.height = width, height
	t.view.Resize(max(0, width-treePad), t.listHeight())
}

// Close satisfies browserapi.Handler.
func (t *Tree) Close() error {
	if t.closed {
		return nil
	}
	t.closed = true
	err := t.ed.Close()
	if t.OnClose != nil {
		t.OnClose()
	}
	return err
}

// Selection satisfies tui.Handler.
func (t *Tree) Selection() (string, bool) {
	return t.ed.Selection()
}

// Cursor satisfies tui.Handler.
func (t *Tree) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	pos, style, ok := t.ed.Cursor()
	pos.X += treePad
	return pos, style, ok
}

// SeekUp satisfies component.Scrollable.
func (t *Tree) SeekUp() bool {
	return t.ed.SeekUp()
}

// SeekDown satisfies component.Scrollable.
func (t *Tree) SeekDown() bool {
	return t.ed.SeekDown()
}

// SeekOffset satisfies component.Scrollable.
func (t *Tree) SeekOffset() int {
	return t.ed.SeekOffset()
}

// MaxSeekOffset satisfies component.Scrollable.
func (t *Tree) MaxSeekOffset() int {
	return t.ed.MaxSeekOffset()
}

func (t *Tree) icon(n treeNode) rune {
	if n.dir {
		if t.collapsed[n.path] {
			return t.icons.Directory
		}
		return t.icons.OpenDirectory
	}
	if r, ok := t.icons.Extensions[path.Ext(n.name)]; ok {
		return r
	}
	return t.icons.Default
}

// Draw satisfies tui.Component.
func (t *Tree) Draw(w term.Writer) {
	if t.width <= 0 || t.height <= 0 {
		return
	}
	h := t.listHeight()
	for y := range h {
		fillRow(w, y, 0, t.width, t.styles.Text)
	}
	t.view.Draw(w)
	files := t.session.Files()
	// The status letters and the comment counts keep to the right edge,
	// whatever the editor scrolled to.
	for y := range h {
		n := t.ed.SeekOffset() + y
		if n >= len(t.nodes) || t.nodes[n].dir || t.width < 8 {
			continue
		}
		file := t.nodes[n].file
		status, letter := t.styles.Status(files[file].Change.Status)
		drawText(w, t.width-2, y, t.width, string(letter), withFg(t.styles.Text, status))
		if count := t.session.CommentCount(file); count > 0 {
			badge := fmt.Sprintf(" %c %d ", commentIcon, count)
			x := t.width - 2 - utf8.RuneCountInString(badge)
			drawText(w, max(0, x), y, t.width-2, badge, withFg(t.styles.Text, t.styles.CommentBadge))
		}
	}
	hint := t.hintHeight()
	if h < t.height-hint {
		t.drawFooter(w, h)
	}
	if hint > 0 {
		fillRow(w, t.height-1, 0, t.width, t.styles.Text)
		drawText(w, treePad, t.height-1, t.width, t.Hint, withFg(t.styles.Text, t.styles.Muted))
	}
}

func (t *Tree) drawFooter(w term.Writer, y int) {
	files, adds, dels := t.session.Stats()
	for x := 0; x < t.width; x++ {
		w.SetCell(term.Coordinates{X: x, Y: y}, term.NewCell('─', 1, t.styles.Muted))
	}
	rows := []struct {
		label, value string
		attr         term.Attributes
	}{
		{"Files", fmt.Sprint(files), t.styles.Text},
		{"Additions", fmt.Sprintf("+%d", adds), withFg(t.styles.Text, t.styles.AddMarker)},
		{"Deletions", fmt.Sprintf("-%d", dels), withFg(t.styles.Text, t.styles.DelMarker)},
		{"Comments", fmt.Sprint(len(t.session.comments)), withFg(t.styles.Text, t.styles.CommentBadge)},
	}
	for i, r := range rows {
		ry := y + 1 + i
		fillRow(w, ry, 0, t.width, t.styles.Text)
		drawText(w, 1, ry, t.width, r.label, t.styles.Muted)
		drawText(w, max(1, t.width-1-utf8.RuneCountInString(r.value)), ry, t.width, r.value, r.attr)
	}
}

// open acts on entry n: a file reveals in the panes, a directory folds.
func (t *Tree) open(n int) bool {
	if n < 0 || n >= len(t.nodes) {
		return false
	}
	node := t.nodes[n]
	if node.dir {
		t.collapsed[node.path] = !t.collapsed[node.path]
		t.reload(node.path)
		return true
	}
	if t.OnOpen != nil {
		t.OnOpen(node.file)
	}
	return true
}

// Handle satisfies tui.Handler.
func (t *Tree) Handle(ev term.Event) (exit, handled bool) {
	switch {
	case ev.Type == term.EventMouse:
		return t.handleMouse(ev)
	case ev.Type == term.EventKey && !t.ed.IsSearchMode():
		return t.keys.handle(ev, t.OnKeys, t.key, t.keyState)
	}
	return t.ed.Handle(ev)
}

func (t *Tree) key(ev term.Event) (exit, handled bool) {
	if ev.Key == term.KeyEnter && ev.Mod == 0 && t.ready() && t.open(t.ed.CursorAtScroll().Y) {
		return false, true
	}
	return t.ed.Handle(ev)
}

// ready reports whether the tree may take a key from the editor.
func (t *Tree) ready() bool {
	return !t.Modal || t.ed.IsNormalMode()
}

func (t *Tree) keyState() keyState {
	if t.ready() {
		return keysReady
	}
	return keysBusy
}

// handleMouse opens the entry a click presses on rather than starting a
// selection, and ignores the drag that follows.
func (t *Tree) handleMouse(ev term.Event) (exit, handled bool) {
	switch ev.Key {
	case term.MouseLeft:
		press := !t.mouseDown
		t.mouseDown = true
		if press && ev.MouseY >= 0 && ev.MouseY < t.listHeight() {
			n := t.ed.SeekOffset() + ev.MouseY
			if n < len(t.nodes) {
				t.ed.SetCursorAtScroll(term.Coordinates{Y: n})
				t.open(n)
			}
		}
		return false, true
	case term.MouseRelease:
		t.mouseDown = false
		return false, true
	}
	return t.ed.Handle(ev)
}

func fillRow(w term.Writer, y, from, to int, attr term.Attributes) {
	for x := from; x < to; x++ {
		w.SetCell(term.Coordinates{X: x, Y: y}, term.NewCell(' ', 1, attr))
	}
}

// drawText draws text from x, clipped before to, and returns where it
// ended.
func drawText(w term.Writer, x, y, to int, text string, attr term.Attributes) int {
	for _, r := range text {
		cw := CellWidth(r, 0, 1)
		if x+cw > to {
			break
		}
		w.SetCell(term.Coordinates{X: x, Y: y}, term.NewCell(r, uint8(cw), attr))
		x += cw
	}
	return x
}
