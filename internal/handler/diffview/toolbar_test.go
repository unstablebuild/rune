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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/handlertest"
	"github.com/unstablebuild/rune-go-sdk/term"
)

func plainButtons() ButtonStyle { return ButtonStyle{} }

func TestToolbarDraw(t *testing.T) {
	tests := []struct {
		name          string
		width         int
		split, folded bool
		host          string
		submit        string
		comments      int
		extra         []string
		want          string
	}{
		{
			name: "wide", width: 60,
			want: "  main → HEAD      Open   Split   Collapse all   Settings   ",
		},
		{
			name: "split and folded", width: 60, split: true, folded: true,
			want: "  main → HEAD      Open   Unified   Expand all   Settings   ",
		},
		{
			name: "a host button with another label", width: 59, host: "Browse",
			want: "  main → HEAD   Browse   Split   Collapse all   Settings   ",
		},
		{
			name: "narrow, dropping the buttons that do not fit", width: 32,
			want: "  ma  Collapse all   Settings   ",
		},
		{
			name: "a submit button counts the comments", width: 80, submit: "Send to agent", comments: 3,
			want: "  main → HEAD      Send to agent · 3   Open   Split   Collapse all   Settings   ",
		},
		{
			name: "a submit button without comments", width: 76, submit: "Send to agent",
			want: "  main → HEAD      Send to agent   Open   Split   Collapse all   Settings   ",
		},
		{
			name: "without a host button", width: 60, host: "-",
			want: "  main → HEAD             Split   Collapse all   Settings   ",
		},
		{
			name: "extra buttons left of the submit button", width: 90, submit: "Copy review",
			extra: []string{"Ask agent", "Lint"},
			want:  "  main → HEAD   Ask agent   Lint   Copy review   Open   Split   Collapse all   Settings   ",
		},
		{
			name: "narrow, dropping the extra buttons first", width: 74, submit: "Copy review",
			extra: []string{"Ask agent", "Lint"},
			want:  "  main → H  Lint   Copy review   Open   Split   Collapse all   Settings   ",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tb := NewToolbar("main → HEAD", Styles{}, plainButtons)
			tb.SetState(tt.split, tt.folded)
			switch tt.host {
			case "":
			case "-":
				tb.SetHostLabel("")
			default:
				tb.SetHostLabel(tt.host)
			}
			tb.SetSubmit(tt.submit, tt.comments)
			tb.SetExtra(tt.extra)
			handlertest.RunHandlerSequence(t, tb, tt.width, 1, []handlertest.SequenceTestCase{
				{Expected: tt.want},
			})
		})
	}
}

// imageStub draws an image over all of its area.
type imageStub struct{ width, height int }

func (s *imageStub) Resize(width, height int) { s.width, s.height = width, height }

func (s *imageStub) Draw(w term.Writer) {
	w.DrawImage(term.Image{Width: s.width, Height: s.height})
}

func TestToolbarButtonsLookLikeThePrompts(t *testing.T) {
	idle := term.Attributes{Fg: term.ColorSilver}
	selected := term.Attributes{Fg: term.ColorWhite, Bg: term.ColorBlue, Attrs: term.AttrBold}
	pressed := term.Attributes{Fg: term.ColorBlack, Bg: term.ColorPurple}
	background := term.Attributes{Bg: term.ColorNavy}
	plain := ButtonStyle{Idle: idle, Selected: selected, Pressed: pressed, Background: background}
	themed := plain
	themed.Images = &component.ButtonImages{
		Idle:   component.ButtonImage{Whole: &imageStub{}},
		Outset: component.ButtonOutset{Top: 1, Bottom: 1, Sides: 1},
	}
	tests := []struct {
		name  string
		style ButtonStyle
		// overflow is the rows around the toolbar its images may cover, as
		// the frame of its window has.
		overflow int
		// height is the rows the toolbar asks for, and rows those it gets.
		height int
		rows   int
		// settingsX is where the settings button starts.
		settingsX int
		// hover, press and idle are the attributes of the label of a
		// hovered, a pressed and an idle button.
		hover, press, idleLabel term.Attributes
		// images are the cells each image covers, the rows around the
		// toolbar included.
		images []image.Rectangle
	}{
		{
			name: "drawn in the attributes of the prompts", style: plain, height: 1, rows: 1, settingsX: 48,
			hover: selected, press: pressed, idleLabel: idle,
		},
		{
			name: "over the images of the prompts", style: themed, height: 3, rows: 3, settingsX: 47,
			hover:     term.Attributes{Fg: term.ColorWhite, Bg: term.ColorNavy, Attrs: term.AttrBold},
			press:     term.Attributes{Fg: term.ColorBlack, Bg: term.ColorNavy},
			idleLabel: term.Attributes{Fg: term.ColorSilver, Bg: term.ColorNavy},
			images: []image.Rectangle{
				image.Rect(13, 0, 21, 3), image.Rect(21, 0, 30, 3),
				image.Rect(30, 0, 46, 3), image.Rect(46, 0, 58, 3),
			},
		},
		{
			name: "over images that reach into the rows around it", style: themed,
			overflow: 1, height: 1, rows: 1, settingsX: 47,
			hover:     term.Attributes{Fg: term.ColorWhite, Bg: term.ColorNavy, Attrs: term.AttrBold},
			press:     term.Attributes{Fg: term.ColorBlack, Bg: term.ColorNavy},
			idleLabel: term.Attributes{Fg: term.ColorSilver, Bg: term.ColorNavy},
			images: []image.Rectangle{
				image.Rect(13, 0, 21, 3), image.Rect(21, 0, 30, 3),
				image.Rect(30, 0, 46, 3), image.Rect(46, 0, 58, 3),
			},
		},
		{
			name: "in the attributes of the prompts when the images do not fit", style: themed,
			height: 3, rows: 1, settingsX: 48,
			hover: selected, press: pressed, idleLabel: idle,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tb := NewToolbar("main → HEAD", Styles{Text: background}, func() ButtonStyle { return tt.style })
			tb.SetOverflow(tt.overflow, tt.overflow)
			require.Equal(t, tt.height, tb.Height())
			tb.Resize(60, tt.rows)
			x, w, ok := tb.ButtonPosition(ActionConfig)
			require.True(t, ok)
			require.Equal(t, tt.settingsX, x)
			y := tt.rows / 2
			// draw draws the toolbar as the frame of its window does: below
			// the rows the images may cover, clipped to its own.
			draw := func() *recorder {
				r := newRecorder()
				tb.Draw(&component.VirtualWriter{
					Writer: r, Offset: term.Coordinates{Y: tt.overflow}, Width: 60, Height: tt.rows,
				})
				return r
			}
			label := func(r *recorder, a Action) term.Attributes {
				x, _, ok := tb.ButtonPosition(a)
				require.True(t, ok)
				return r.cells[term.Coordinates{X: x + 1, Y: y + tt.overflow}].Attributes()
			}

			tb.Handle(term.Event{Type: term.EventMouse, MouseX: x + w - 1, MouseY: y})
			r := draw()
			assert.Equal(t, tt.hover, label(r, ActionConfig), "hovered")
			assert.Equal(t, tt.idleLabel, label(r, ActionView), "idle")
			assert.Equal(t, tt.images, r.visible, "an image under each button")
			assert.Equal(t, 'm', r.cells[term.Coordinates{X: 2, Y: y + tt.overflow}].Ch, "the title")

			tb.Handle(term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: x, MouseY: y})
			r = draw()
			assert.Equal(t, tt.press, label(r, ActionConfig), "pressed")
		})
	}
}

func TestToolbarClicks(t *testing.T) {
	press := func(x int) term.Event {
		return term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: x}
	}
	release := func(x int) term.Event {
		return term.Event{Type: term.EventMouse, Key: term.MouseRelease, MouseX: x}
	}
	tb := NewToolbar("main → HEAD", Styles{}, plainButtons)
	tb.SetSubmit("Post review", 1)
	tb.SetExtra([]string{"Ask agent", "Lint"})
	tb.Resize(100, 1)
	var clicked []Action
	var extra []int
	tb.OnClick = func(a Action) { clicked = append(clicked, a) }
	tb.OnExtra = func(i int) { extra = append(extra, i) }
	for _, a := range []Action{extraAction(1), ActionSubmit, ActionHost, ActionView, ActionFold, ActionConfig, extraAction(0)} {
		x, w, ok := tb.ButtonPosition(a)
		require.True(t, ok)
		tb.Handle(press(x + w - 1))
		tb.Handle(release(x))
	}
	tb.Handle(press(2))
	tb.Handle(release(2))
	x, _, _ := tb.ButtonPosition(ActionHost)
	tb.Handle(press(x))
	tb.Handle(release(2))
	_, handled := tb.Handle(term.Event{Type: term.EventKey, Ch: 'q'})
	assert.False(t, handled, "keys are left to the editor bindings")
	assert.Equal(t, []Action{ActionSubmit, ActionHost, ActionView, ActionFold, ActionConfig}, clicked,
		"a release away from the pressed button clicks nothing")
	assert.Equal(t, []int{1, 0}, extra, "the extra buttons run OnExtra")
}

func TestToolbarSubmitStandsOutWithComments(t *testing.T) {
	idle := term.Attributes{Fg: term.ColorSilver}
	selected := term.Attributes{Fg: term.ColorWhite, Bg: term.ColorBlue}
	style := func() ButtonStyle { return ButtonStyle{Idle: idle, Selected: selected} }
	tb := NewToolbar("main → HEAD", Styles{}, style)
	tb.Resize(80, 1)
	at := func() term.Attributes {
		x, _, ok := tb.ButtonPosition(ActionSubmit)
		require.True(t, ok)
		r := newRecorder()
		tb.Draw(r)
		return r.cells[term.Coordinates{X: x + 1}].Attributes()
	}
	tb.SetSubmit("Copy review", 0)
	assert.Equal(t, idle, at())
	tb.SetSubmit("Copy review", 2)
	assert.Equal(t, selected, at())
	tb.SetSubmit("", 2)
	_, _, ok := tb.ButtonPosition(ActionSubmit)
	assert.False(t, ok, "an empty label hides it")
}
