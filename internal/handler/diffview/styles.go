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
	"image"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/ide/vctrl"
)

// Styles are the attributes the panes, the tree, the toolbar and the
// configuration panel draw with.
type Styles struct {
	Text   term.Attributes
	Header term.Attributes
	Gap    term.Attributes
	Notice term.Attributes
	Number term.Attributes
	// AddLine and DelLine tint changed lines; only their backgrounds
	// are used, so syntax colours show through.
	AddLine, DelLine term.Attributes
	// AddEmphasis and DelEmphasis mark the changed words of a line.
	AddEmphasis, DelEmphasis term.Attributes
	// AddMarker and DelMarker colour the indicator and the line number
	// of changed lines.
	AddMarker, DelMarker term.Attributes
	// Added, Deleted, Modified and Renamed colour files by status.
	Added, Deleted, Modified, Renamed term.Attributes
	// Muted draws secondary text such as the stats labels.
	Muted term.Attributes
	// Comment tints the rows of a comment, CommentBorder the bar along
	// its left edge and CommentHeader its first row, or CommentOutdated
	// the first row of an outdated comment.
	Comment, CommentBorder, CommentHeader, CommentOutdated term.Attributes
	// CommentBadge draws the number of comments of a file in the tree.
	CommentBadge term.Attributes
}

// DefaultStyles are the Styles of the named colours, which every colour
// theme sets.
func DefaultStyles() Styles {
	return Styles{
		Header:      term.Attributes{Bg: term.ColorGray, Attrs: term.AttrBold},
		Gap:         term.Attributes{Fg: term.ColorSilver, Bg: term.ColorNavy},
		Notice:      term.Attributes{Fg: term.ColorSilver, Attrs: term.AttrItalic},
		Number:      term.Attributes{Fg: term.ColorGray},
		AddLine:     term.Attributes{Bg: term.ColorGreen},
		DelLine:     term.Attributes{Bg: term.ColorMaroon},
		AddEmphasis: term.Attributes{Fg: term.ColorBlack, Bg: term.ColorLime},
		DelEmphasis: term.Attributes{Fg: term.ColorWhite, Bg: term.ColorRed},
		AddMarker:   term.Attributes{Fg: term.ColorGreen},
		DelMarker:   term.Attributes{Fg: term.ColorRed},
		Added:       term.Attributes{Fg: term.ColorGreen},
		Deleted:     term.Attributes{Fg: term.ColorRed},
		Modified:    term.Attributes{Fg: term.ColorYellow},
		Renamed:     term.Attributes{Fg: term.ColorBlue},
		Muted:       term.Attributes{Fg: term.ColorSilver},

		Comment:         term.Attributes{Bg: term.ColorBlack},
		CommentBorder:   term.Attributes{Fg: term.ColorYellow},
		CommentHeader:   term.Attributes{Fg: term.ColorYellow, Attrs: term.AttrBold},
		CommentOutdated: term.Attributes{Fg: term.ColorSilver, Attrs: term.AttrItalic},
		CommentBadge:    term.Attributes{Fg: term.ColorYellow},
	}
}

// ButtonStyle is how the buttons of the toolbar and the configuration
// panel look in each state: as the options of the workspace's prompts,
// so that a theme styles them all at once.
type ButtonStyle struct {
	// Idle, Selected, Hover and Pressed are the attributes of a button
	// in each component.ButtonState. A zero Hover or Pressed is
	// Selected.
	Idle, Selected, Hover, Pressed term.Attributes
	// Background is the attributes around the buttons.
	Background term.Attributes
	// Images, when not nil, are drawn under the buttons.
	Images *component.ButtonImages
}

func (b ButtonStyle) attr(st component.ButtonState) term.Attributes {
	switch {
	case st == component.ButtonHover && b.Hover != (term.Attributes{}):
		return b.Hover
	case st == component.ButtonPressed && b.Pressed != (term.Attributes{}):
		return b.Pressed
	case st != component.ButtonIdle:
		return b.Selected
	}
	return b.Idle
}

// outset is how far the images of the buttons reach past their labels.
func (b ButtonStyle) outset() component.ButtonOutset {
	if b.Images == nil {
		return component.ButtonOutset{}
	}
	o := b.Images.Outset
	return component.ButtonOutset{Top: max(0, o.Top), Bottom: max(0, o.Bottom), Sides: max(0, o.Sides)}
}

// gap is the fewest cells between two buttons, so that their images do
// not overlap.
func (b ButtonStyle) gap() int {
	return max(1, 2*b.outset().Sides)
}

// draw draws a button labelled label at x, y in state st, over its
// images when it has them and w draws them.
func (b ButtonStyle) draw(w term.Writer, x, y int, label string, st component.ButtonState) {
	attr := b.attr(st)
	end := x + utf8.RuneCountInString(label)
	if b.Images != nil {
		// Over its images, a label keeps the colour of its state but not
		// its background, which would paint the images over.
		drawText(w, x, y, end, label, term.Attributes{
			Fg: attr.Fg, Bg: b.Background.Bg, Attrs: attr.Attrs &^ term.AttrReverse,
		})
		if b.Images.Draw(w, image.Rect(x, y, end, y+1), st) {
			return
		}
	}
	drawText(w, x, y, end, label, attr)
}

// Status returns the attributes and the letter that stand for a status.
func (s Styles) Status(st vctrl.ChangeStatus) (term.Attributes, rune) {
	switch st {
	case vctrl.ChangeAdded:
		return s.Added, 'A'
	case vctrl.ChangeUntracked:
		return s.Added, 'U'
	case vctrl.ChangeDeleted:
		return s.Deleted, 'D'
	case vctrl.ChangeRenamed:
		return s.Renamed, 'R'
	case vctrl.ChangeCopied:
		return s.Renamed, 'C'
	case vctrl.ChangeTypeChanged:
		return s.Modified, 'T'
	}
	return s.Modified, 'M'
}

// withBg returns a with the background of b, when b has one.
func withBg(a, b term.Attributes) term.Attributes {
	if b.Bg != term.ColorDefault {
		a.Bg = b.Bg
	}
	return a
}

// withFg returns a with the foreground and text attributes of b.
func withFg(a, b term.Attributes) term.Attributes {
	if b.Fg != term.ColorDefault {
		a.Fg = b.Fg
	}
	a.Attrs |= b.Attrs
	return a
}
