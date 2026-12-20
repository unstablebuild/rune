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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/handlertest"
	"github.com/unstablebuild/rune-go-sdk/term"
)

func TestConfigPanel(t *testing.T) {
	s := newFixtureSession(t, DefaultOptions())
	c := NewConfigPanel(s, Styles{}, plainButtons)
	width, height := c.Dimensions()
	handlertest.RunHandlerSequence(t, c, width, height, cases(
		handlertest.SequenceTestCase{
			Expected: `
› Backgrounds           On   Off  
  Line numbers          On   Off  
  Word wrap             On   Off  
  Indicator      Bars   ±   None  `,
		},
		handlertest.SequenceTestCase{
			InputSequence: "<enter>jj<space>",
			Expected: `
  Backgrounds           On   Off  
  Line numbers          On   Off  
› Word wrap             On   Off  
  Indicator      Bars   ±   None  `,
		},
	))
	o := s.Options()
	assert.False(t, o.Backgrounds)
	assert.True(t, o.WordWrap)

	c.Handle(term.Event{Type: term.EventKey, Ch: 'l'})
	assert.False(t, s.Options().WordWrap, "l picks the button on the right")
	c.Handle(term.Event{Type: term.EventKey, Ch: 'j'})
	c.Handle(term.Event{Type: term.EventKey, Ch: 'l'})
	assert.Equal(t, IndicatorSigns, s.Options().Indicator)
	c.Handle(term.Event{Type: term.EventKey, Ch: 'l'})
	c.Handle(term.Event{Type: term.EventKey, Ch: 'l'})
	assert.Equal(t, IndicatorNone, s.Options().Indicator, "l stops at the last button")
	c.Handle(term.Event{Type: term.EventKey, Key: term.KeyArrowLeft})
	assert.Equal(t, IndicatorSigns, s.Options().Indicator)
}

func TestConfigPanelButtonsLookLikeThePrompts(t *testing.T) {
	idle := term.Attributes{Fg: term.ColorSilver}
	selected := term.Attributes{Fg: term.ColorWhite, Bg: term.ColorBlue}
	plain := ButtonStyle{Idle: idle, Selected: selected}
	themed := plain
	themed.Images = &component.ButtonImages{
		Idle:   component.ButtonImage{Whole: &imageStub{}},
		Outset: component.ButtonOutset{Top: 1, Bottom: 1, Sides: 1},
	}
	tests := []struct {
		name   string
		style  ButtonStyle
		height int
		// rows are the rows the buttons are on.
		rows []int
	}{
		{name: "a row each", style: plain, height: 4, rows: []int{0, 1, 2, 3}},
		{name: "apart by the reach of their images", style: themed, height: 12, rows: []int{1, 4, 7, 10}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFixtureSession(t, DefaultOptions())
			c := NewConfigPanel(s, Styles{}, func() ButtonStyle { return tt.style })
			width, height := c.Dimensions()
			require.Equal(t, tt.height, height)
			c.Resize(width, height)
			r := newRecorder()
			c.Draw(r)
			// Backgrounds, line numbers and word wrap: on, on, off.
			for row, chosen := range []int{0, 0, 1} {
				for seg, x := range c.segmentsX(row) {
					attr := r.cells[term.Coordinates{X: x + 1, Y: tt.rows[row]}].Attributes()
					if tt.style.Images != nil {
						assert.Equal(t, term.ColorDefault, attr.Bg, "row %d: images paint the background", row)
						continue
					}
					want := idle
					if seg == chosen {
						want = selected
					}
					assert.Equal(t, want, attr, "row %d button %d", row, seg)
				}
			}

			click := func(row, seg int) {
				x := c.segmentsX(row)[seg]
				for _, key := range []term.Key{term.MouseLeft, term.MouseRelease} {
					_, handled := c.Handle(term.Event{
						Type: term.EventMouse, Key: key, MouseX: x, MouseY: tt.rows[row],
					})
					assert.True(t, handled)
				}
			}
			click(panelLineNumbers, 1)
			assert.False(t, s.Options().LineNumbers)
			click(panelIndicator, 2)
			assert.Equal(t, IndicatorNone, s.Options().Indicator)
			click(panelIndicator, 0)
			assert.Equal(t, IndicatorBars, s.Options().Indicator)
		})
	}
}

func TestConfigPanelExits(t *testing.T) {
	for _, ev := range []term.Event{
		{Type: term.EventKey, Key: term.KeyEsc},
		{Type: term.EventKey, Ch: 'q'},
		{Type: term.EventKey, Ch: 'c', Mod: term.ModCtrl},
	} {
		c := NewConfigPanel(newFixtureSession(t, DefaultOptions()), Styles{}, plainButtons)
		exit, handled := c.Handle(ev)
		assert.True(t, exit, "%+v", ev)
		assert.True(t, handled, "%+v", ev)
	}
	c := NewConfigPanel(newFixtureSession(t, DefaultOptions()), Styles{}, plainButtons)
	closed := 0
	c.OnClose = func() { closed++ }
	assert.NoError(t, c.Close())
	assert.NoError(t, c.Close())
	assert.Equal(t, 1, closed)
}
