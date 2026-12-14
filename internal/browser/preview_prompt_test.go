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

package browser

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
)

func TestPreviewPromptKeysMoveFocus(t *testing.T) {
	key := func(k term.Key) term.Event { return term.Event{Type: term.EventKey, Key: k} }
	ctrl := func(ch rune) term.Event { return term.Event{Type: term.EventKey, Ch: ch, Mod: term.ModCtrl} }
	left, right := key(term.KeyArrowLeft), key(term.KeyArrowRight)
	tests := []struct {
		name   string
		events []term.Event
		want   []int
	}{
		{name: "right steps to the next option", events: []term.Event{right, right}, want: []int{1, 2}},
		{name: "left steps back", events: []term.Event{right, right, left}, want: []int{1, 2, 1}},
		{name: "right stops at the last option", events: []term.Event{right, right, right}, want: []int{1, 2}},
		{name: "left stops at the first option", events: []term.Event{left}},
		{name: "ctrl-l and ctrl-h step like right and left", events: []term.Event{ctrl('l'), ctrl('h')}, want: []int{1, 0}},
		{
			name:   "other keys keep the focus",
			events: []term.Event{{Type: term.EventKey, Ch: 'x'}, {Type: term.EventKey, Key: term.KeyArrowRight, Mod: term.ModShift}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []int
			p := newTestPreviewPrompt([]string{"Aaa", "Bbb", "Ccc"},
				func(i int) { got = append(got, i) }, func(int) {})
			drawPreviewPrompt(t, p)
			for _, ev := range tt.events {
				p.Handle(ev)
			}
			assert.Equal(t, tt.want, got)

			w := drawPreviewPrompt(t, p)
			for i, label := range []string{"Aaa", "Bbb", "Ccc"} {
				_, attr := previewCell(t, w, label)
				want := previewOptionAttr.Fg
				if i == p.focus {
					want = previewHighlightAttr.Fg
				}
				assert.Equal(t, want, attr.Fg, "the prompt highlights the option reported, %s", label)
			}
		})
	}
}

func TestPreviewPromptMouse(t *testing.T) {
	var log []string
	p := newTestPreviewPrompt([]string{"Aaa", "Bbb", "Ccc"},
		func(i int) { log = append(log, fmt.Sprintf("focus %d", i)) },
		func(i int) { log = append(log, fmt.Sprintf("select %d", i)) })
	w := drawPreviewPrompt(t, p)
	b, _ := previewCell(t, w, "Bbb")
	c, _ := previewCell(t, w, "Ccc")
	mouse := func(key term.Key, at term.Coordinates) term.Event {
		return term.Event{Type: term.EventMouse, Key: key, MouseX: at.X, MouseY: at.Y}
	}

	p.Handle(mouse(0, c))
	p.Handle(mouse(0, c))
	p.Handle(mouse(0, term.Coordinates{X: 0, Y: 0}))
	assert.Equal(t, []string{"focus 2"}, log, "hovering focuses once, leaving keeps it")

	exit, _ := p.Handle(mouse(term.MouseLeft, b))
	require.False(t, exit)
	exit, _ = p.Handle(mouse(term.MouseRelease, b))
	assert.True(t, exit)
	assert.Equal(t, []string{"focus 2", "focus 1", "select 1"}, log,
		"a click focuses the option before picking it")
}

func TestPreviewPromptWrapsOptionsOntoRows(t *testing.T) {
	for _, n := range []int{1, 3, 12, 40} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			options := make([]string, n)
			for i := range options {
				options[i] = fmt.Sprintf("theme-%02d", i)
			}
			p := newTestPreviewPrompt(options, func(int) {}, func(int) {})
			w := drawPreviewPrompt(t, p)

			rows := map[int]int{}
			seen := map[term.Coordinates]bool{}
			for i, label := range options {
				at, _ := previewCell(t, w, label)
				assert.False(t, seen[at], "%s overlaps another option", label)
				seen[at] = true
				rows[at.Y]++
				assert.Equal(t, i, p.OptionAt(at.X, at.Y), "%s is the option under it", label)
			}
			perRow := 0
			for _, count := range rows {
				perRow = max(perRow, count)
			}
			assert.LessOrEqual(t, perRow, previewPromptColumns+1, "a row holds a few options")
			assert.Len(t, rows, (n+perRow-1)/perRow, "the options fill their rows")
		})
	}
}

var (
	previewOptionAttr    = term.Attributes{Fg: term.ColorWhite}
	previewHighlightAttr = term.Attributes{Fg: term.ColorRed}
)

func newTestPreviewPrompt(
	options []string, onFocus func(int), onSelect func(int),
) *previewPrompt {
	return newPreviewPrompt(handler.PromptConfig{
		PromptConfig:  component.PromptConfig{Message: "Pick one", Options: options},
		PromptHandler: handler.FuncPromptHandler(func(i int, _ string) { onSelect(i) }, nil),
		OptionAttr:    previewOptionAttr,
		HighlightAttr: previewHighlightAttr,
	}, onFocus)
}

func drawPreviewPrompt(t *testing.T, p *previewPrompt) previewDrawing {
	t.Helper()
	width, height := p.Dimensions()
	p.Resize(width, height)
	w := term.NewStringWriter(width, height)
	p.Draw(w)
	require.NoError(t, w.Flush())
	return previewDrawing{w: w, width: width}
}

type previewDrawing struct {
	w     *term.StringWriter
	width int
}

func previewCell(t *testing.T, d previewDrawing, label string) (term.Coordinates, term.Attributes) {
	t.Helper()
	cells := d.w.Cells()
	width := d.width
	for i := range cells {
		if i%width+len(label) > width {
			continue
		}
		match := true
		for j, ch := range label {
			if cells[i+j].Ch != ch {
				match = false
				break
			}
		}
		if match {
			return term.Coordinates{X: i % width, Y: i / width}, cells[i].Attributes()
		}
	}
	require.Failf(t, "not drawn", "%q in:\n%s", label, d.w.String())
	return term.Coordinates{}, term.Attributes{}
}
