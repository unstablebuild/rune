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
	"image"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler/handlertest"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/cell"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/emacs"
	"unstable.build/rune/internal/text/helix"
	"unstable.build/rune/internal/text/standard"
	"unstable.build/rune/internal/text/vi"
)

// viOpener opens buffers in vim, the editor the user configured.
func viOpener() Opener {
	return editorOpener(vi.Editor())
}

func editorOpener(ed text.Editor) Opener {
	return func(uri workspaceapi.URI, buf *cell.Buffer) (text.Handler, error) {
		return ed.Edit(text.WithoutAutoCenter(context.Background()), uri, buf, true, false)
	}
}

func newPaneOver(t *testing.T, s *Session, side Side) *Pane {
	t.Helper()
	return newPaneIn(t, s, side, viOpener())
}

func newPaneIn(t *testing.T, s *Session, side Side, open Opener) *Pane {
	t.Helper()
	p, err := NewPane(s, side, PaneURI(BaseURI(), s.Root(), s.Range, "", side), Styles{}, tcomponent.HatchStyle{}, open)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	// a pane follows the session it shows, as a review makes it
	s.OnChange = func(ch Change) {
		if ch&ChangeRows != 0 {
			p.Refresh()
		}
		p.Follow(true)
	}
	return p
}

func newFixturePane(t *testing.T, side Side, mutate func(*Options)) *Pane {
	t.Helper()
	opts := DefaultOptions()
	opts.ContextLines = 1
	if side != SideUnified {
		opts.View = ViewSplit
	}
	if mutate != nil {
		mutate(&opts)
	}
	return newPaneOver(t, newFixtureSession(t, opts), side)
}

// cases drops the newline that opens every expected frame, which is
// there only so the frames line up in the source.
func cases(cs ...handlertest.SequenceTestCase) []handlertest.SequenceTestCase {
	for i := range cs {
		cs[i].Expected = strings.TrimPrefix(cs[i].Expected, "\n")
	}
	return cs
}

func TestPaneUnified(t *testing.T) {
	p := newFixturePane(t, SideUnified, nil)
	handlertest.RunHandlerSequence(t, p, 24, 11, cases(
		handlertest.SequenceTestCase{
			Expected: `
    ▐ M f.go  -1 +2     
    ⋯ 2 unmodified lines
  3 c                   
▌ 4 d                   
▌ 4 D                   
  5 e                   
  6 f                   
▌ 7 X                   
  8 g                   
    ⋯ 1 unmodified line 
                        `,
		},
		handlertest.SequenceTestCase{
			InputSequence: "jjj",
			Expected: `
    ▾ M f.go  -1 +2     
    ⋯ 2 unmodified lines
  3 c                   
▌ 4 ▐                   
▌ 4 D                   
  5 e                   
  6 f                   
▌ 7 X                   
  8 g                   
    ⋯ 1 unmodified line 
                        `,
		},
		handlertest.SequenceTestCase{
			InputSequence: "G",
			Expected: `
    ▾ M f.go  -1 +2     
    ⋯ 2 unmodified lines
  3 c                   
▌ 4 d                   
▌ 4 D                   
  5 e                   
  6 f                   
▌ 7 X                   
  8 g                   
    ▐ 1 unmodified line 
                        `,
		},
		handlertest.SequenceTestCase{
			InputSequence: "gg",
			Expected: `
    ▐ M f.go  -1 +2     
    ⋯ 2 unmodified lines
  3 c                   
▌ 4 d                   
▌ 4 D                   
  5 e                   
  6 f                   
▌ 7 X                   
  8 g                   
    ⋯ 1 unmodified line 
                        `,
		},
		handlertest.SequenceTestCase{
			InputSequence: "j<enter>",
			Expected: `
    ▾ M f.go  -1 +2     
  1 ▐                   
  2 b                   
  3 c                   
▌ 4 d                   
▌ 4 D                   
  5 e                   
  6 f                   
▌ 7 X                   
  8 g                   
    ⋯ 1 unmodified line `,
		},
		handlertest.SequenceTestCase{
			InputSequence: "gg<enter>",
			Expected: `
    ▐ M f.go  -1 +2     
                        
                        
                        
                        
                        
                        
                        
                        
                        
                        `,
		},
	))
}

func TestPaneSplit(t *testing.T) {
	old := newFixturePane(t, SideOld, nil)
	handlertest.RunHandlerSequence(t, old, 16, 9, cases(handlertest.SequenceTestCase{
		InputSequence: "3j",
		Expected: `
    ▾ M f.go  -1
    ⋯ 2 unmodifi
  3 c           
▌ 4 ▐           
  5 e           
  6 f           
                
  7 g           
    ⋯ 1 unmodifi`,
	}))
	newPane := newPaneOver(t, old.Session(), SideNew)
	handlertest.RunHandlerSequence(t, newPane, 16, 9, cases(handlertest.SequenceTestCase{
		Expected: `
    ▾ M f.go  -1
    ⋯ 2 unmodifi
  3 c           
▌ 4 ▐           
  5 e           
  6 f           
▌ 7 X           
  8 g           
    ⋯ 1 unmodifi`,
	}))
}

func TestPaneIndicatorsAndNumbers(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Options)
		want   string
	}{
		{
			name:   "signs",
			mutate: func(o *Options) { o.Indicator = IndicatorSigns },
			want: `
    ▐ M f.
    ⋯ 2 un
  3 c     
- 4 d     
+ 4 D     `,
		},
		{
			name:   "no indicator and no numbers",
			mutate: func(o *Options) { o.Indicator = IndicatorNone; o.LineNumbers = false },
			want: `
 ▐ M f.go 
 ⋯ 2 unmod
 c        
 d        
 D        `,
		},
		{
			name:   "word wrap numbers the first line of a row",
			mutate: func(o *Options) { o.WordWrap = true; o.ContextLines = 0 },
			want: `
    ▐ M f.
    go  -1
     +2   
    ⋯ 3 un
    modifi`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newFixturePane(t, SideUnified, tc.mutate)
			handlertest.RunHandlerSequence(t, p, 10, 5,
				cases(handlertest.SequenceTestCase{Expected: tc.want}))
		})
	}
}

func TestPaneKeyBindings(t *testing.T) {
	defaults := map[string]string{"]c": "next hunk", "q": "close", "o": "toggle"}
	tests := []struct {
		name     string
		bindings map[string]string
		modeless bool
		input    string
		ran      []string
		cursorY  int
		cursorX  int
	}{
		{name: "a sequence runs its binding", input: "]c", ran: []string{"next hunk"}},
		{name: "a single key runs its binding", input: "q", ran: []string{"close"}},
		{
			name:  "keys no binding takes reach the editor in order",
			input: "]j", cursorY: 1,
		},
		{name: "motions reach the editor", input: "3jl", cursorY: 3, cursorX: 0},
		{name: "counts reach the editor", input: "2j", cursorY: 2},
		{
			name:  "the key a command of the editor waits for reaches the editor",
			input: "zoj", cursorY: 1,
		},
		{name: "a register name reaches the editor", input: `"qj`, cursorY: 1},
		{
			name:     "a binding can start with the key of a command of the editor",
			bindings: map[string]string{"zo": "expand"},
			input:    "zoj", ran: []string{"expand"}, cursorY: 1,
		},
		{
			name:     "a key that may start a binding waits in the pane",
			bindings: map[string]string{"zo": "expand"},
			input:    "z",
		},
		{
			name:     "the rest of a command of the editor reaches it at once",
			bindings: map[string]string{"zo": "expand"},
			input:    "zz",
		},
		{
			name:  "an editor without modes leaves every key to the bindings",
			input: "oq", modeless: true, ran: []string{"toggle", "close"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			open := viOpener()
			if tt.modeless {
				open = editorOpener(standard.Editor())
			}
			opts := DefaultOptions()
			opts.ContextLines = 1
			p := newPaneIn(t, newFixtureSession(t, opts), SideUnified, open)
			p.Modal = !tt.modeless
			p.Resize(24, 11)
			bindings := defaults
			if tt.bindings != nil {
				bindings = tt.bindings
			}
			var ran []string
			p.OnKeys = matchBindings(bindings, &ran)
			for _, ch := range tt.input {
				p.Handle(term.Event{Type: term.EventKey, Ch: ch})
			}
			assert.Equal(t, tt.ran, ran)
			assert.Equal(t, term.Coordinates{X: tt.cursorX, Y: tt.cursorY}, p.CursorAtScroll())
			if !tt.modeless {
				assert.True(t, p.Editor().IsNormalMode(), "the editor is ready for a command")
			}
		})
	}
}

// matchBindings matches the keys typed against bindings, from keys to
// the subcommand they run, and records the subcommands that ran.
func matchBindings(bindings map[string]string, ran *[]string) func([]term.KeyComb, bool) Match {
	return func(keys []term.KeyComb, _ bool) Match {
		var typed strings.Builder
		for _, k := range keys {
			typed.WriteRune(k.Ch)
		}
		match := MatchNone
		for spec, sub := range bindings {
			switch {
			case spec == typed.String():
				*ran = append(*ran, sub)
				return MatchFull
			case strings.HasPrefix(spec, typed.String()):
				match = MatchPrefix
			}
		}
		return match
	}
}

func TestPaneEnterOnAHeader(t *testing.T) {
	tests := []struct {
		name   string
		keys   []term.Event
		folded bool
	}{
		{
			name:   "folds the file",
			keys:   []term.Event{{Type: term.EventKey, Key: term.KeyEnter}},
			folded: true,
		},
		{
			name: "finishes a command of the editor instead",
			keys: []term.Event{{Type: term.EventKey, Ch: 'z'}, {Type: term.EventKey, Key: term.KeyEnter}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newFixturePane(t, SideUnified, nil)
			p.Modal = true
			p.Resize(24, 11)
			require.Equal(t, RowHeader, p.Session().Rows()[p.CursorAtScroll().Y].Kind)
			for _, ev := range tt.keys {
				p.Handle(ev)
			}
			assert.Equal(t, tt.folded, p.Session().Files()[0].Collapsed)
			assert.True(t, p.Editor().IsNormalMode(), "the editor is ready for a command")
		})
	}
}

func TestPaneIsReadOnly(t *testing.T) {
	p := newFixturePane(t, SideUnified, nil)
	p.Resize(24, 11)
	before := p.Editor().CellView().String()
	for _, ch := range "jjjddxiedits" {
		p.Handle(term.Event{Type: term.EventKey, Ch: ch})
	}
	p.Handle(term.Event{Type: term.EventKey, Key: term.KeyEsc})
	p.Handle(term.Event{Type: term.EventKey, Ch: 'u'})
	assert.Equal(t, before, p.Editor().CellView().String(), "the user cannot edit the rows")

	p.Session().SetCollapsed(0, true)
	folded := p.Editor().CellView().String()
	require.NotEqual(t, before, folded)
	p.Handle(term.Event{Type: term.EventKey, Ch: 'u'})
	assert.Equal(t, folded, p.Editor().CellView().String(), "undo does not bring back rows the session dropped")
}

func TestPaneInsertModeRunsOnInsert(t *testing.T) {
	type insert struct{ from, to int }
	paste := func(s string) []term.Event {
		evs := []term.Event{{Type: term.EventPasteStart}}
		for _, ch := range s {
			evs = append(evs, term.Event{Type: term.EventKey, Ch: ch})
		}
		return append(evs, term.Event{Type: term.EventPasteEnd})
	}
	type editor struct {
		ed    text.Editor
		modal bool
	}
	vim := editor{ed: vi.Editor(), modal: true}
	hx := editor{ed: helix.Editor(), modal: true}
	std := editor{ed: standard.Editor()}
	emc := editor{ed: emacs.Editor()}
	tests := []struct {
		name   string
		editor editor
		keys   string
		events []term.Event
		want   []insert
	}{
		{name: "vi inserts", editor: vim, keys: "i", want: []insert{{3, 3}}},
		{name: "vi appends", editor: vim, keys: "a", want: []insert{{3, 3}}},
		{name: "vi opens a line above", editor: vim, keys: "O", want: []insert{{3, 3}}},
		{name: "vi changes the lines it selects", editor: vim, keys: "Vjs", want: []insert{{3, 4}}},
		{name: "vi moves", editor: vim, keys: "jk"},
		{name: "vi waits for the motion of an operator", editor: vim, keys: "d"},
		{name: "vi selects", editor: vim, keys: "Vj"},
		{name: "vi searches for text", editor: vim, keys: "/i"},
		{name: "helix inserts", editor: hx, keys: "i", want: []insert{{3, 3}}},
		{name: "vi is pasted text in normal mode", editor: vim, events: paste("Why?")},
		{name: "standard has no insert mode to enter", editor: std, keys: "Why?"},
		{name: "standard is pasted text", editor: std, events: paste("Why?")},
		{name: "emacs has no insert mode to enter", editor: emc, keys: "Why?"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.ContextLines = 1
			p := newPaneIn(t, newFixtureSession(t, opts), SideUnified, editorOpener(tt.editor.ed))
			p.Modal = tt.editor.modal
			p.Resize(24, 11)
			p.SetCursorAtScroll(term.Coordinates{Y: 3})
			before := p.Editor().CellView().String()
			var got []insert
			p.OnInsert = func(from, to int) { got = append(got, insert{from, to}) }

			evs := tt.events
			for _, ch := range tt.keys {
				evs = append(evs, term.Event{Type: term.EventKey, Ch: ch})
			}
			for _, ev := range evs {
				p.Handle(ev)
			}

			assert.Equal(t, tt.want, got)
			assert.Equal(t, before, p.Editor().CellView().String(), "the rows stay as they are")
			if tt.want != nil {
				assert.Equal(t, tt.want[0].to, p.CursorAtScroll().Y, "the cursor stays on its line")
				assert.Equal(t, tt.editor.modal, p.Editor().IsNormalMode(), "the editor leaves its insert mode")
			}
		})
	}
}

func TestPaneSelectedRows(t *testing.T) {
	setMark := term.Event{Type: term.EventKey, Key: term.KeySpace, Mod: term.ModCtrl}
	quit := term.Event{Type: term.EventKey, Ch: 'g', Mod: term.ModCtrl}
	down := term.Event{Type: term.EventKey, Key: term.KeyArrowDown}
	up := term.Event{Type: term.EventKey, Key: term.KeyArrowUp}
	extend := term.Event{Type: term.EventKey, Key: term.KeyArrowDown, Mod: term.ModShift}
	tests := []struct {
		name     string
		editor   text.Editor
		events   []term.Event
		from, to int
		selected bool
	}{
		{name: "standard, nothing", editor: standard.Editor(), events: []term.Event{down}},
		{name: "standard, shift and a motion", editor: standard.Editor(), events: []term.Event{extend}, from: 3, to: 4, selected: true},
		{name: "emacs, nothing", editor: emacs.Editor(), events: []term.Event{down}},
		{name: "emacs, shift and a motion", editor: emacs.Editor(), events: []term.Event{extend}, from: 3, to: 4, selected: true},
		{name: "emacs, the region below the mark", editor: emacs.Editor(), events: []term.Event{setMark, down, down}, from: 3, to: 5, selected: true},
		{name: "emacs, the region above the mark", editor: emacs.Editor(), events: []term.Event{setMark, up}, from: 2, to: 3, selected: true},
		{name: "emacs, a region the user quit", editor: emacs.Editor(), events: []term.Event{setMark, down, quit}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.ContextLines = 1
			p := newPaneIn(t, newFixtureSession(t, opts), SideUnified, editorOpener(tt.editor))
			p.Resize(24, 11)
			p.SetCursorAtScroll(term.Coordinates{Y: 3})
			for _, ev := range tt.events {
				p.Handle(ev)
			}
			from, to, ok := p.SelectedRows()
			assert.Equal(t, tt.selected, ok)
			assert.Equal(t, [2]int{tt.from, tt.to}, [2]int{from, to})

			at := p.CursorAtScroll()
			p.Unselect()
			_, _, ok = p.SelectedRows()
			assert.False(t, ok, "Unselect leaves nothing selected")
			assert.Equal(t, at, p.CursorAtScroll(), "the cursor stays")
		})
	}
}

func TestPaneMouse(t *testing.T) {
	p := newFixturePane(t, SideUnified, nil)
	p.Resize(24, 11)
	s := p.Session()
	mouse := func(key term.Key, x, y int) {
		t.Helper()
		_, handled := p.Handle(term.Event{Type: term.EventMouse, Key: key, MouseX: x, MouseY: y})
		if key != term.MouseRelease {
			require.True(t, handled)
		}
	}

	mouse(term.MouseLeft, 4, 4)
	mouse(term.MouseRelease, 4, 4)
	row, _ := s.Cursor()
	assert.Equal(t, 4, row, "a click on a line puts the cursor there")

	mouse(term.MouseLeft, 6, 1)
	mouse(term.MouseLeft, 6, 5)
	mouse(term.MouseRelease, 6, 5)
	assert.Equal(t, "=0|=0", rowStrings(s.Rows())[1], "a click on a gap unfolds it")
	_, selected := p.Selection()
	assert.False(t, selected, "the drag after it selects nothing")

	mouse(term.MouseLeft, 0, 0)
	mouse(term.MouseRelease, 0, 0)
	assert.True(t, s.Files()[0].Collapsed, "a click on a header folds the file")
}

func TestPaneStickyHeader(t *testing.T) {
	p := newFixturePane(t, SideUnified, nil)
	handlertest.RunHandlerSequence(t, p, 24, 6, cases(
		handlertest.SequenceTestCase{
			InputSequence: "<mouse-wheel-down>",
			Expected: `
 ▾ M f.go         -1 +2 
  3 ▐                   
▌ 4 d                   
▌ 4 D                   
  5 e                   
  6 f                   `,
		},
	))

	s := p.Session()
	_, handled := p.Handle(term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 5})
	assert.True(t, handled)
	assert.True(t, s.Files()[0].Collapsed, "a click on the sticky header folds its file")
	row, _ := s.Cursor()
	assert.Equal(t, s.Header(0), row)
}

func TestPaneKeepsTheCursorOutFromUnderTheStickyHeader(t *testing.T) {
	p := newFixturePane(t, SideUnified, func(o *Options) { o.ContextLines = 10 })
	p.Resize(24, 5)
	for _, ch := range "Gk" {
		p.Handle(term.Event{Type: term.EventKey, Ch: ch})
	}
	for range 6 {
		p.Handle(term.Event{Type: term.EventKey, Ch: 'k'})
		pos, _, ok := p.Cursor()
		require.True(t, ok)
		if p.SeekOffset() > 0 {
			assert.NotZero(t, pos.Y, "the cursor shows below the sticky header")
		}
	}
}

func TestPaneLocationIsTheColumnOfTheEditor(t *testing.T) {
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	c := vctrl.FileChange{NewPath: "a.go", Status: vctrl.ChangeUntracked, InWorktree: true}
	opts := DefaultOptions()
	opts.Indicator = IndicatorNone
	opts.LineNumbers = false
	s := NewSession(vctrl.Range{}, root, []vctrl.FileChange{c}, opts)
	s.SetFileData(0, NewFileData(c, vctrl.FileDiff{Hunks: []vctrl.Hunk{
		{NewStartLine: 1, NewLines: 1},
	}}, nil, []byte("\t日本x\n"), 0))
	p := newPaneOver(t, s, SideUnified)
	p.Resize(20, 4)

	// gutter 1 + tab 4 + 日 2 + 本 2: x is at cell 9
	p.Handle(term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 9, MouseY: 1})
	p.Handle(term.Event{Type: term.EventMouse, Key: term.MouseRelease, MouseX: 9, MouseY: 1})
	loc := p.Location()
	assert.Equal(t, "file:///repo/a.go", loc.URI.String())
	assert.Equal(t, term.Coordinates{X: 3, Y: 0}, loc.Position)

	p.Handle(term.Event{Type: term.EventKey, Ch: '0'})
	assert.Equal(t, term.Coordinates{X: 0, Y: 0}, p.Location().Position)
	p.Handle(term.Event{Type: term.EventKey, Ch: '$'})
	assert.Equal(t, term.Coordinates{X: 3, Y: 0}, p.Location().Position)
}

func TestPaneScrollable(t *testing.T) {
	p := newFixturePane(t, SideUnified, func(o *Options) { o.ContextLines = 10 })
	p.Resize(20, 4)
	assert.Equal(t, 0, p.SeekOffset())
	assert.Equal(t, 7, p.MaxSeekOffset())
	assert.False(t, p.SeekUp())
	assert.True(t, p.SeekDown())
	assert.Equal(t, 1, p.SeekOffset())
	assert.Equal(t, 1, p.Session().Top(), "the session scrolls along")
	for p.SeekDown() {
	}
	assert.Equal(t, 7, p.SeekOffset())
}

func TestPaneFollowWithoutTheCursorOnlyScrolls(t *testing.T) {
	p := newFixturePane(t, SideUnified, func(o *Options) { o.ContextLines = 10 })
	p.Resize(20, 4)
	s := p.Session()
	s.OnChange = nil
	s.SetView(5, 6, 0)
	p.Follow(false)
	assert.Equal(t, 5, p.SeekOffset())
	assert.Equal(t, 5, p.Editor().CursorAtScroll().Y, "the editor drags its cursor into view, no further")
	p.Follow(true)
	assert.Equal(t, 6, p.Editor().CursorAtScroll().Y)
}

// recorder keeps what a pane draws on a writer of a graphical
// terminal.
type recorder struct {
	ctx    context.Context
	cells  map[term.Coordinates]term.Cell
	images []image.Rectangle
	// visible is the part of each image its clip leaves.
	visible []image.Rectangle
}

func newRecorder() *recorder {
	return &recorder{
		ctx:   cell.ContextWithPixelSize(context.Background(), cell.PixelSize{Width: 8, Height: 16}),
		cells: make(map[term.Coordinates]term.Cell),
	}
}

func (r *recorder) Context() context.Context { return r.ctx }

func (r *recorder) SetCell(pos term.Coordinates, c term.Cell) { r.cells[pos] = c }

func (r *recorder) UnionAttributes(pos term.Coordinates, attr term.Attributes) {
	c := r.cells[pos]
	c.SetAttributes(attr)
	r.cells[pos] = c
}

func (r *recorder) DrawImage(img term.Image) bool {
	r.images = append(r.images, image.Rect(img.Pos.X, img.Pos.Y, img.Pos.X+img.Width, img.Pos.Y+img.Height))
	r.visible = append(r.visible, img.Visible())
	return true
}

func TestPaneTintsPastTheTextAndHatchesFillers(t *testing.T) {
	add := term.Attributes{Bg: term.ColorGreen}
	opts := DefaultOptions()
	opts.ContextLines = 1
	opts.View = ViewSplit
	s := newFixtureSession(t, opts)
	p, err := NewPane(s, SideOld, PaneURI(BaseURI(), s.Root(), s.Range, "", SideOld),
		Styles{AddLine: add, DelLine: term.Attributes{Bg: term.ColorRed}}, tcomponent.HatchStyle{}, viOpener())
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	p.Resize(16, 12)
	w := newRecorder()
	p.Draw(w)

	// the deleted line 4 is on row 3, its text "d" at x 4
	assert.Equal(t, term.ColorRed, w.cells[term.Coordinates{X: 4, Y: 3}].Bg)
	assert.Equal(t, term.ColorRed, w.cells[term.Coordinates{X: 15, Y: 3}].Bg, "the tint reaches the edge")
	assert.Equal(t, term.ColorDefault, w.cells[term.Coordinates{X: 15, Y: 2}].Bg, "context lines are not tinted")
	assert.Equal(t, []image.Rectangle{
		image.Rect(4, 6, 16, 7),  // the old side has no line next to X
		image.Rect(4, 9, 16, 12), // past the last row, as editors draw past the end of a file
	}, w.images)
}

func TestPaneDrawsComments(t *testing.T) {
	tests := []struct {
		name string
		side Side
		want string
	}{
		{
			name: "unified",
			side: SideUnified,
			want: `
    ▐ M f.go  -1 +2         
    ┃ You · file            
    ┃ Split it.             
    ⋯ 2 unmodified lines    
  3 c                       
▌ 4 d                       
    ┃ Agent · line 4        
    ┃ Gone?                 
▌ 4 D                       
    ┃ You · lines -4 to +4  
    ┃ Why?                  
    ┃ Really.               
  5 e                       `,
		},
		{
			name: "the old side of a split view draws the comments of the old side",
			side: SideOld,
			want: `
    ▐ M f.go  -1 +2         
                            
                            
    ⋯ 2 unmodified lines    
  3 c                       
▌ 4 d                       
    ┃ Agent · line 4        
    ┃ Gone?                 
                            
                            
                            
  5 e                       
  6 f                       `,
		},
		{
			name: "the new side draws the others",
			side: SideNew,
			want: `
    ▐ M f.go  -1 +2         
    ┃ You · file            
    ┃ Split it.             
    ⋯ 2 unmodified lines    
  3 c                       
▌ 4 D                       
                            
                            
    ┃ You · lines -4 to +4  
    ┃ Why?                  
    ┃ Really.               
  5 e                       
  6 f                       `,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newFixturePane(t, tc.side, nil)
			s := p.Session()
			s.AddComment(Anchor{Path: "f.go", File: true}, "Split it.")
			s.AddComment(Anchor{Path: "f.go", Start: Position{SideOld, 3}, End: Position{SideNew, 3}}, "Why?\nReally.")
			s.AddCommentBy("Agent", Anchor{Path: "f.go", Start: Position{SideOld, 3}, End: Position{SideOld, 3}}, "Gone?", nil)
			s.SetCursor(0, 0)
			handlertest.RunHandlerSequence(t, p, 28, 13, cases(handlertest.SequenceTestCase{Expected: tc.want}))
		})
	}
}

func TestPaneDrawsOutdatedComments(t *testing.T) {
	p := newFixturePane(t, SideUnified, nil)
	s := p.Session()
	s.AddComment(Anchor{Path: "f.go", Start: Position{SideNew, 3}, End: Position{SideNew, 3}}, "On D.")
	s.SetFileData(0, NewFileData(fixtureChange(), vctrl.FileDiff{Hunks: fixtureHunks},
		[]byte(fixtureOld), []byte(strings.Replace(fixtureNew, "D", "E", 1)), 0))
	s.SetCursor(0, 0)
	handlertest.RunHandlerSequence(t, p, 28, 4, cases(handlertest.SequenceTestCase{Expected: `
    ▐ M f.go  -1 +2         
    ┃ Outdated · line 4     
    ┃ On D.                 
    ⋯ 2 unmodified lines    `}))
}

func TestPaneEnterOnACommentEditsIt(t *testing.T) {
	tests := []struct {
		name  string
		side  Side
		event func(p *Pane) term.Event
		want  []int
	}{
		{
			name:  "enter",
			side:  SideUnified,
			event: func(*Pane) term.Event { return term.Event{Type: term.EventKey, Key: term.KeyEnter} },
			want:  []int{1},
		},
		{
			name: "click",
			side: SideUnified,
			event: func(*Pane) term.Event {
				return term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6, MouseY: 6}
			},
			want: []int{1},
		},
		{
			name:  "enter on the filler of the other side",
			side:  SideOld,
			event: func(*Pane) term.Event { return term.Event{Type: term.EventKey, Key: term.KeyEnter} },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newFixturePane(t, tc.side, nil)
			p.Modal = true
			p.Resize(28, 13)
			var edited []int
			p.OnComment = func(id int) { edited = append(edited, id) }
			s := p.Session()
			s.AddComment(Anchor{Path: "f.go", Start: Position{SideNew, 3}, End: Position{SideNew, 3}}, "nit")
			row, ok := s.NextComment(0)
			require.True(t, ok)
			s.SetCursor(row+1, 0)
			p.Handle(tc.event(p))
			assert.Equal(t, tc.want, edited)
		})
	}
}

func TestPaneKeysWhileSelecting(t *testing.T) {
	p := newFixturePane(t, SideUnified, nil)
	p.Modal = true
	p.Resize(24, 11)
	type seen struct {
		key    rune
		visual bool
	}
	var got []seen
	p.OnKeys = func(keys []term.KeyComb, visual bool) Match {
		got = append(got, seen{keys[len(keys)-1].Ch, visual})
		if keys[0].Ch == 'c' {
			return MatchFull
		}
		return MatchNone
	}
	for _, ch := range "jjVjc" {
		p.Handle(term.Event{Type: term.EventKey, Ch: ch})
	}
	assert.Equal(t, []seen{{'j', false}, {'j', false}, {'V', false}, {'j', true}, {'c', true}}, got)
	from, to, ok := p.SelectedRows()
	require.True(t, ok, "the binding leaves the selection to read")
	assert.Equal(t, [2]int{2, 3}, [2]int{from, to})
}
