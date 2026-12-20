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
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/handler/input"
	"unstable.build/rune/internal/text"
)

const (
	composerMinRows  = 3
	composerMaxRows  = 12
	composerWidth    = 72
	composerMaxWidth = 100
	// composerPadX is the margin around the title, the text and the
	// hint.
	composerPadX = 1
)

// ComposerMaxHeight is the most rows a composer asks for.
const ComposerMaxHeight = composerMaxRows + 2

// Composer is a floating input of the body of a comment, or of the
// summary of a review: a title, an input.Box in the editor the user
// configured, between 3 and 12 rows tall to fit its text, and a hint.
// <c-w> closes it, and so does Esc in an editor without modes, since an
// editor with modes needs Esc to leave its insert mode. Closing reports
// the text it holds to OnClose.
type Composer struct {
	title, hint string
	uri         workspaceapi.URI
	styles      Styles
	box         *input.Box

	width, height int
	closed        bool

	// Modal is whether the editor has modes, as vi and Helix do.
	Modal bool
	// OnClose, when set, runs the first time the composer closes, with
	// the text it holds.
	OnClose func(body string)
}

// NewComposer returns a composer titled title over body, addressed by
// uri, that writes with ed.
func NewComposer(title, hint, body string, uri workspaceapi.URI, styles Styles, ed text.Editor) *Composer {
	buf := cell.NewBuffer()
	if body != "" {
		buf.ReloadContents(context.Background(), body)
		buf.ResetVersion()
	}
	return &Composer{
		title: title, hint: hint, uri: uri, styles: styles,
		box: input.NewBox(buf, ed, input.BoxConfig{
			MinHeight: composerMinRows, MaxHeight: composerMaxRows, Frameless: true,
		}),
	}
}

// FlushURI satisfies text.Flushable: it is the address of the composer.
func (c *Composer) FlushURI() workspaceapi.URI {
	return c.uri
}

// Text returns the text the composer holds.
func (c *Composer) Text() string {
	return c.box.Buffer().String()
}

// Insert leaves the editor at the end of the text, inserting: what the
// user types next goes after it. An editor with modes that is in the
// middle of something else stays where it is.
func (c *Composer) Insert() {
	if c.Modal && !c.box.IsNormalMode() {
		return
	}
	view := c.box.Buffer().View()
	if last := view.Rows() - 1; last >= 0 {
		c.box.SetCursorAtScroll(term.Coordinates{X: view.Columns(last), Y: last})
	}
	if c.Modal {
		_, _ = c.box.Handle(term.Event{Type: term.EventKey, Ch: 'A'})
	}
}

// Dimensions satisfies component.Floating. The width only depends on the
// title and the hint, so that the lines do not wrap elsewhere as the user
// types.
func (c *Composer) Dimensions() (int, int) {
	width := min(composerMaxWidth, max(composerWidth,
		utf8.RuneCountInString(c.title)+2*composerPadX, utf8.RuneCountInString(c.hint)+2*composerPadX))
	wrap := width
	if c.width > 0 {
		// A window too narrow for the composer wraps the text sooner.
		wrap = min(wrap, c.width)
	}
	return width, max(composerMinRows, c.box.Height(wrap-2*composerPadX)) + 2
}

// Resize satisfies tui.Component.
func (c *Composer) Resize(width, height int) {
	c.width, c.height = width, height
	c.box.Resize(max(0, width-2*composerPadX), max(0, height-2))
}

// Draw satisfies tui.Component.
func (c *Composer) Draw(w term.Writer) {
	if c.width <= 0 || c.height <= 0 {
		return
	}
	for y := range c.height {
		fillRow(w, y, 0, c.width, c.styles.Text)
	}
	drawText(w, composerPadX, 0, c.width-composerPadX, c.title, withFg(c.styles.Text, c.styles.CommentHeader))
	c.box.Draw(&component.VirtualWriter{
		Writer: w, Offset: term.Coordinates{X: composerPadX, Y: 1},
		Width: max(0, c.width-2*composerPadX), Height: max(0, c.height-2),
	})
	if c.height > 2 {
		drawText(w, composerPadX, c.height-1, c.width-composerPadX, c.hint, withFg(c.styles.Text, c.styles.Muted))
	}
}

// Handle satisfies tui.Handler.
func (c *Composer) Handle(ev term.Event) (exit, handled bool) {
	switch ev.Type {
	case term.EventKey:
		if c.box.IsSearchMode() {
			break
		}
		if (ev.Ch == 'w' && ev.Mod == term.ModCtrl) || (ev.Key == term.KeyEsc && ev.Mod == 0 && !c.Modal) {
			return true, true
		}
	case term.EventMouse:
		// A motion past the top or the left edge says the pointer left,
		// which the editor has to hear as such.
		left := ev.Key == 0 && (ev.MouseX < 0 || ev.MouseY < 0)
		ev.MouseX -= composerPadX
		ev.MouseY--
		if !left {
			ev.MouseX, ev.MouseY = max(0, ev.MouseX), max(0, ev.MouseY)
		}
	}
	return c.box.Handle(ev)
}

// Cursor satisfies tui.Handler.
func (c *Composer) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	pos, style, ok := c.box.Cursor()
	pos.X += composerPadX
	pos.Y++
	return pos, style, ok
}

// Selection satisfies tui.Handler.
func (c *Composer) Selection() (string, bool) {
	return c.box.Selection()
}

// Close satisfies browserapi.Handler.
func (c *Composer) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	body := c.Text()
	err := c.box.Close()
	if c.OnClose != nil {
		c.OnClose(body)
	}
	return err
}
