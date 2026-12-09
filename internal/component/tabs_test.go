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

package component

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/component/comptest"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/imageuri/imageuritest"
)

func TestTabsDraw(t *testing.T) {
	l := NewTabs()
	l.Resize(20, 4)
	fb := component.FrameCharSetDefault()
	fb.BottomLeft, fb.BottomRight = '├', '┤'
	l.SetFrameCharSet(fb)

	w := term.NewStringWriter(20, 9)

	tests := []comptest.TestCase{
		{
			nil, `
┌──────────────────┐
│                  │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		}, {
			func() { l.Add('X', "Atzari") }, `
┌━━━━━━━━──────────┐
│X Atzari          │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		}, {
			func() { l.Resize(20, 9) }, `
┌━━━━━━━━──────────┐
│                  │
│                  │
│                  │
│X Atzari          │
│                  │
│                  │
│                  │
├──────────────────┤`,
		}, {
			func() {
				l.Add('$', "Saturn")
				l.Resize(20, 4)
			}, `
┌━━━━━━━━──────────┐
│X Atzari  $ Satu  │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		}, {
			func() {
				assert.True(t, l.MoveLeft(1))
				assert.False(t, l.MoveLeft(0))
			}, `
┌────────━━━━━━━━──┐
│$ Satu  X Atzari  │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		}, {
			func() {
				assert.True(t, l.MoveTo(1, 0))
			}, `
┌━━━━━━━━──────────┐
│X Atzari  $ Satu  │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		}, {
			func() {
				assert.True(t, l.MoveTo(0, 1))
			}, `
┌────────━━━━━━━━──┐
│$ Satu  X Atzari  │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		}, {
			func() {
				assert.True(t, l.MoveRight(0))
				assert.False(t, l.MoveRight(1))
			}, `
┌━━━━━━━━──────────┐
│X Atzari  $ Satu  │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		},
		// ----------------------------------------------------------------
		// Resize algorithm: when not all tabs fit at full width, the
		// focused tab keeps its full label and the rest are truncated to
		// share the remaining inner width minus the reserved
		// tabBarRightPad cells. No scrolling, no "..", every tab stays
		// visible when min widths fit in the budget.
		// ----------------------------------------------------------------
		// State at this point: tabs = ["X Atzari" (focused), "$ Saturn"],
		// width=20, inner=18, budgetW=16 (innerW - tabBarRightPad).
		// Add "X Other" — three tabs of full widths 8, 8, 7 + 2
		// separators (2 chars each) = 27. Doesn't fit in budgetW=16.
		// Focused (idx 0) keeps full=8; remaining = 16 - 8 - 2*2 = 4
		// split equally between the two non-focused tabs (2 each → "$ ",
		// "X "). padAfter = innerW - used = 18 - 16 = 2.
		{
			func() { l.Add('X', "Other") }, `
┌━━━━━━━━──────────┐
│X Atzari  $   X   │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		},
		// Add "X Things" — 4 tabs, budgetW=16. Window prunes Things
		// (idx 3) so only [0..2] is visible: A(8, focused), Saturn=2,
		// Other=2 with 2 cells of trailing pad.
		{
			func() { l.Add('X', "Things") }, `
┌━━━━━━━━──────────┐
│X Atzari  $   X   │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		},
		{
			func() { l.SetFocus(2) }, `
┌──────━━━━━━━─────┐
│X  $  X Other  X  │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		},
		{
			func() { l.Add('#', "Morsins"); l.Add('#', "Morsillonins") }, `
┌───━━━━━━━────────┐
│$  X Other  X  #  │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		},
		{
			func() { l.SetFocus(5) }, `
┌━━━━━━━━━━━━━━────┐
│# Morsillonins    │
│                  │
├──────────────────┤
                    
                    
                    
                    
                    `,
		},
		// Borderless mode: innerW = full width = 20, budgetW=18.
		{
			func() { l.SetBorder(false); l.Resize(20, 1) }, `
#   # Morsillonins  
                    
                    
                    
                    
                    
                    
                    
                    `,
		},
		{
			func() { l.SetFocus(3) }, `
X   X Things  #  #  
                    
                    
                    
                    
                    
                    
                    
                    `,
		},
		{
			func() { l.SetBorder(false); l.Resize(4, 0) }, `
                    
                    
                    
                    
                    
                    
                    
                    
                    `,
		},
	}

	comptest.TestComponent(t, l, w, tests)
}

func TestTabsResetTabIcon(t *testing.T) {
	l := NewTabs()
	l.Add('A', "alpha")
	l.Add('B', "beta")

	assert.Equal(t, 'A', l.TabIcon(0))
	assert.Equal(t, 'B', l.TabIcon(1))

	l.SetTabIcon(0, '★')
	assert.Equal(t, '★', l.TabIcon(0))
	assert.Equal(t, 'B', l.TabIcon(1))

	l.ResetTabIcon(0)
	assert.Equal(t, 'A', l.TabIcon(0))

	// SetTabDefaultIcon changes what ResetTabIcon restores to.
	l.SetTabDefaultIcon(1, '☆')
	l.SetTabIcon(1, '?')
	l.ResetTabIcon(1)
	assert.Equal(t, '☆', l.TabIcon(1))
}

func TestTabsDrawFocusHighlightBorderless(t *testing.T) {
	l := NewTabs()
	l.SetBorder(false)
	l.Resize(20, 2)

	w := term.NewStringWriter(20, 2)

	tests := []comptest.TestCase{
		// Single focused tab "A alpha" (full=7) at innerW=20.
		// Fast path: 7 ≤ 20. Layout: A alpha + 13 trailing pad.
		// Highlight on y=0 covers columns [0..6].
		{
			func() { l.Add('A', "alpha") }, `
━━━━━━━             
A alpha             `,
		},
		// Two tabs A alpha (focused) + B beta. innerW=20, fast path
		// (7+6+2=15 ≤ 20). Highlight columns [0..6].
		{
			func() { l.Add('B', "beta") }, `
━━━━━━━             
A alpha  B beta     `,
		},
		// Focus moves to B beta (idx 1). Cell starts at column 9
		// (7 + 2 sep), width=6 → highlight columns [9..14].
		{
			func() { l.SetFocus(1) }, `
         ━━━━━━     
A alpha  B beta     `,
		},
	}

	comptest.TestComponent(t, l, w, tests)
}

func TestTabsDrawFocusHighlightCharAttr(t *testing.T) {
	l := NewTabs()
	l.SetBorder(false)
	l.Resize(20, 2)

	focusFrameAttr := term.Attributes{Fg: term.ColorRed, Attrs: term.AttrBold}
	l.SetAttr(term.Attributes{}, term.Attributes{},
		term.Attributes{}, term.Attributes{},
		focusFrameAttr, term.Attributes{}, term.Attributes{})
	l.SetFocusFrameChar('▀')

	l.Add('A', "alpha")
	l.Add('B', "beta")
	l.SetFocus(1)

	w := term.NewStringWriter(20, 2)
	l.Draw(w)
	cells := w.Cells()

	// y=0, columns [9..14] hold the focus highlight; outside that range
	// the row is left untouched by Tabs.Draw (Ch=0).
	for x := 0; x < 20; x++ {
		c := cells[x]
		if x >= 9 && x <= 14 {
			assert.Equal(t, '▀', c.Ch, "expected highlight rune at x=%d", x)
			assert.Equal(t, focusFrameAttr, c.Attributes(),
				"expected focus-frame attr at x=%d", x)
		} else {
			assert.NotEqual(t, '▀', c.Ch,
				"unexpected highlight at x=%d", x)
			assert.Equal(t, term.Attributes{}, c.Attributes(),
				"expected no attr at x=%d on highlight row", x)
		}
	}

	// y=1 carries the labels (sanity).
	assert.Equal(t, 'A', cells[20+0].Ch)
	assert.Equal(t, 'B', cells[20+9].Ch)
}

func TestTabsDrawHighlightDisabled(t *testing.T) {
	l := NewTabs()
	l.SetBorder(false)
	l.Resize(20, 2)
	l.SetAttr(term.Attributes{}, term.Attributes{},
		term.Attributes{}, term.Attributes{},
		term.Attributes{Fg: term.ColorRed}, term.Attributes{}, term.Attributes{})
	l.SetFocusFrameChar(0)
	l.Add('A', "alpha")
	l.Add('B', "beta")
	l.SetFocus(1)

	w := term.NewStringWriter(20, 2)
	l.Draw(w)
	cells := w.Cells()

	// y=0 (the highlight row) must be left untouched.
	for x := 0; x < 20; x++ {
		assert.Equal(t, rune(0), cells[x].Ch,
			"highlight row must be empty at x=%d", x)
		assert.Equal(t, term.Attributes{}, cells[x].Attributes(),
			"highlight row must carry no attr at x=%d", x)
	}
}

func TestTabsDrawBottomHighlight(t *testing.T) {
	l := NewTabs()
	l.SetBorder(false)
	l.SetBottomHighlight(true)
	l.Resize(20, 2)

	focusFrameAttr := term.Attributes{Fg: term.ColorRed}
	l.SetAttr(term.Attributes{}, term.Attributes{},
		term.Attributes{}, term.Attributes{},
		focusFrameAttr, term.Attributes{}, term.Attributes{})
	l.SetFocusFrameChar('━')

	l.Add('A', "alpha")
	l.Add('B', "beta")
	l.SetFocus(1)

	w := term.NewStringWriter(20, 2)
	l.Draw(w)
	cells := w.Cells()

	// y=0 carries the labels. "A alpha" then "  " separator then
	// "B beta" starting at column 9.
	assert.Equal(t, 'A', cells[0].Ch)
	assert.Equal(t, 'B', cells[9].Ch)

	// y=1 (the bottom row in a height=2 borderless bar) carries the
	// highlight only over the focused tab's cell columns (9..14).
	for x := 0; x < 20; x++ {
		c := cells[20+x]
		if x >= 9 && x <= 14 {
			assert.Equal(t, '━', c.Ch,
				"expected highlight rune at x=%d on bottom row", x)
			assert.Equal(t, focusFrameAttr, c.Attributes(),
				"expected focus-frame attr at x=%d on bottom row", x)
		} else {
			assert.NotEqual(t, '━', c.Ch,
				"unexpected highlight at x=%d on bottom row", x)
		}
	}
}

func TestTabsDrawGraphics(t *testing.T) {
	pics := newFramePictures(t)
	replace := LineGraphics{Start: "L", Middle: "h", End: "R"}
	overlay := replace
	overlay.Overlay = true
	const width = 20

	tests := []struct {
		name           string
		border, bottom bool
		height         int
		noChar         bool
		// idle, selected and highlighted name the picture of every image
		// of the state.
		idle, selected, highlighted rune
		// alsoFocus puts the first tab in focus too, without the highlight.
		alsoFocus  bool
		sides      int
		highlight  LineGraphics
		noGraphics bool
		noImages   bool
		expected   string
		// highlightImages counts the images drawn over the highlight.
		highlightImages int
	}{
		{
			name: "no graphics draws the runes", height: 2,
			idle: 'i', selected: 's', highlight: replace, noGraphics: true,
			expected: `
       ━━━━━        
1 ONE  2 TWO        `,
		},
		{
			name: "each tab is drawn over the images of its state", height: 2,
			idle: 'i', selected: 's',
			expected: `
iiiii  ━━━━━        
1iONE  2sTWO        `,
		},
		{
			name: "only the tabs in focus have images", height: 2,
			selected: 's',
			expected: `
       ━━━━━        
1 ONE  2sTWO        `,
		},
		{
			name: "the highlight replaces its runes with its images", height: 2,
			idle: 'i', selected: 's', highlight: replace,
			expected: `
iiiii  LhhhR        
1iONE  2sTWO        `,
			highlightImages: 5,
		},
		{
			name: "an overlay highlight keeps its runes over its images", height: 2,
			idle: 'i', selected: 's', highlight: overlay,
			expected: `
iiiii  ━━━━━        
1iONE  2sTWO        `,
			highlightImages: 5,
		},
		{
			name: "the tab images show through a highlight in place of its runes", height: 2,
			idle: 'i', selected: 's', highlight: LineGraphics{Middle: "t"},
			expected: `
iiiii  sssss        
1iONE  2sTWO        `,
			highlightImages: 5,
		},
		{
			name: "the tab images show through a highlight over its runes", height: 2,
			idle: 'i', selected: 's', highlight: LineGraphics{Middle: "t", Overlay: true},
			expected: `
iiiii  ━━━━━        
1iONE  2sTWO        `,
			highlightImages: 5,
		},
		{
			name: "the highlight draws its images without a rune", height: 2, noChar: true,
			idle: 'i', selected: 's', highlight: replace,
			expected: `
iiiii  LhhhR        
1iONE  2sTWO        `,
			highlightImages: 5,
		},
		{
			name: "a writer that cannot draw images gets the runes", height: 2,
			idle: 'i', selected: 's', highlight: replace, noImages: true,
			expected: `
       ━━━━━        
1 ONE  2 TWO        `,
		},
		{
			name:   "a writer that cannot draw images keeps a highlight without a rune blank",
			height: 2, noChar: true,
			idle: 'i', selected: 's', highlight: replace, noImages: true,
			expected: `
                    
1 ONE  2 TWO        `,
		},
		{
			name: "the highlight at the bottom", height: 2, bottom: true,
			idle: 'i', selected: 's', highlight: replace,
			expected: `
1iONE  2sTWO        
iiiii  LhhhR        `,
			highlightImages: 5,
		},
		{
			name: "a bordered bar keeps the images inside its border", height: 4, border: true,
			idle: 'i', selected: 's', sides: 1,
			expected: `
┌────────━━━━━─────┐
│i1iONEis2sTWOs    │
│iiiiiiisssssss    │
└──────────────────┘`,
		},
		{
			name: "the bar makes room for the first tab's outset", height: 2,
			idle: 'i', selected: 's', sides: 1,
			expected: `
iiiiiiis━━━━━s      
i1iONEis2sTWOs      `,
		},
		{
			name: "the highlighted tab is drawn over its own images", height: 2,
			idle: 'i', selected: 's', highlighted: 'v', alsoFocus: true,
			expected: `
sssss  ━━━━━        
1sONE  2vTWO        `,
		},
		{
			name: "the highlighted tab without its own images is drawn as any in focus", height: 2,
			idle: 'i', selected: 's', alsoFocus: true,
			expected: `
sssss  ━━━━━        
1sONE  2sTWO        `,
		},
		{
			name: "only the highlighted tab has images", height: 2,
			highlighted: 'v', alsoFocus: true,
			expected: `
       ━━━━━        
1 ONE  2vTWO        `,
		},
		{
			name: "the highlighted tab's images reach past it by the outset", height: 2,
			idle: 'i', highlighted: 'v', sides: 1,
			expected: `
iiiiiiiv━━━━━v      
i1iONEiv2vTWOv      `,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loaded := make(map[string]imageuri.Asset)
			for _, name := range "LRishtv" {
				loaded[pics.uris[string(name)]] = imageuri.Asset{Image: pics.imgs[name]}
			}
			g := NewFrameGraphics(imageuritest.NewAssetCache(loaded), term.NopInterrupter())
			t.Cleanup(func() { assert.NoError(t, g.Close()) })
			state := func(name rune) component.ButtonImage {
				if name == 0 {
					return component.ButtonImage{}
				}
				img := g.Image(pics.uris[string(name)])
				return component.ButtonImage{Left: img, Middle: img, Right: img}
			}
			images := &TabImages{
				ButtonImages: component.ButtonImages{
					Idle:     state(tt.idle),
					Selected: state(tt.selected),
					Outset:   component.ButtonOutset{Sides: tt.sides},
				},
				Highlighted: state(tt.highlighted),
			}
			highlight := tt.highlight
			for _, uri := range []*string{&highlight.Start, &highlight.Middle, &highlight.End} {
				*uri = pics.uris[*uri]
			}

			l := NewTabs()
			l.SetBorder(tt.border)
			l.SetBottomHighlight(tt.bottom)
			if tt.noChar {
				l.SetFocusFrameChar(0)
			}
			l.Resize(width, tt.height)
			l.Add('1', "ONE")
			l.Add('2', "TWO")
			l.ResetFocus()
			if tt.alsoFocus {
				l.SetFocus(0)
			}
			l.SetFocus(1)
			if !tt.noGraphics {
				l.SetGraphics(g, images, highlight)
			}

			s := newImageScreen(width, tt.height)
			s.noImages = tt.noImages
			l.Draw(s)
			assert.Equal(t, tt.expected, s.composite(t, pics))
			highlighted := 0
			for _, img := range s.images {
				assert.Equal(t, term.ImageLayerBelowText, img.Layer)
				if strings.ContainsRune("LRht", pics.name(img)) {
					highlighted++
				}
			}
			assert.Equal(t, tt.highlightImages, highlighted)
		})
	}
}

func TestTabsDrawPointer(t *testing.T) {
	pics := newFramePictures(t)
	const width, height = 24, 2
	// Tabs sit at 0-4, 7-11 and 14-18, with the middle one in focus.
	off := term.Coordinates{X: -1, Y: -1}
	tests := []struct {
		name string
		// idle, selected, hover and pressed name the picture of every
		// image of the state.
		idle, selected, hover, pressed rune
		pointer                        term.Coordinates
		pressedTab                     int
		armed                          bool
		expected                       string
	}{
		{
			name: "no pointer", idle: 'i', selected: 's', hover: 'v', pressed: 'p',
			pointer: off, pressedTab: -1,
			expected: `
iiiii  ━━━━━  iiiii     
1iONE  2sTWO  3iSIX     `,
		},
		{
			name: "the tab under the pointer is drawn over its hover images",
			idle: 'i', selected: 's', hover: 'v', pressed: 'p',
			pointer: term.Coordinates{X: 1, Y: 1}, pressedTab: -1,
			expected: `
vvvvv  ━━━━━  iiiii     
1vONE  2sTWO  3iSIX     `,
		},
		{
			name: "the separator after the tab in focus is part of it",
			idle: 'i', selected: 's', hover: 'v', pressed: 'p',
			pointer: term.Coordinates{X: 13, Y: 0}, pressedTab: -1,
			expected: `
iiiii  ━━━━━  iiiii     
1iONE  2sTWO  3iSIX     `,
		},
		{
			name: "the separator after a tab is part of it",
			idle: 'i', selected: 's', hover: 'v', pressed: 'p',
			pointer: term.Coordinates{X: 6, Y: 0}, pressedTab: -1,
			expected: `
vvvvv  ━━━━━  iiiii     
1vONE  2sTWO  3iSIX     `,
		},
		{
			name: "the tab in focus keeps its images under the pointer",
			idle: 'i', selected: 's', hover: 'v', pressed: 'p',
			pointer: term.Coordinates{X: 8, Y: 1}, pressedTab: -1,
			expected: `
iiiii  ━━━━━  iiiii     
1iONE  2sTWO  3iSIX     `,
		},
		{
			name: "past the last tab no tab is hovered",
			idle: 'i', selected: 's', hover: 'v', pressed: 'p',
			pointer: term.Coordinates{X: 22, Y: 1}, pressedTab: -1,
			expected: `
iiiii  ━━━━━  iiiii     
1iONE  2sTWO  3iSIX     `,
		},
		{
			name: "a pointer below the bar has left it",
			idle: 'i', selected: 's', hover: 'v', pressed: 'p',
			pointer: term.Coordinates{X: 1, Y: height}, pressedTab: -1,
			expected: `
iiiii  ━━━━━  iiiii     
1iONE  2sTWO  3iSIX     `,
		},
		{
			name: "a pressed tab with the pointer on it is drawn over its pressed images",
			idle: 'i', selected: 's', hover: 'v', pressed: 'p',
			pointer: term.Coordinates{X: 15, Y: 1}, pressedTab: 2, armed: true,
			expected: `
iiiii  ━━━━━  ppppp     
1iONE  2sTWO  3pSIX     `,
		},
		{
			name: "a press dragged off its tab shows no tab under the pointer",
			idle: 'i', selected: 's', hover: 'v', pressed: 'p',
			pointer: term.Coordinates{X: 1, Y: 1}, pressedTab: 2,
			expected: `
iiiii  ━━━━━  iiiii     
1iONE  2sTWO  3iSIX     `,
		},
		{
			name: "the pressed images fall back to the hover ones",
			idle: 'i', selected: 's', hover: 'v',
			pointer: term.Coordinates{X: 15, Y: 1}, pressedTab: 2, armed: true,
			expected: `
iiiii  ━━━━━  vvvvv     
1iONE  2sTWO  3vSIX     `,
		},
		{
			name: "the hover images fall back to the idle ones", idle: 'i', selected: 's',
			pointer: term.Coordinates{X: 1, Y: 1}, pressedTab: -1,
			expected: `
iiiii  ━━━━━  iiiii     
1iONE  2sTWO  3iSIX     `,
		},
		{
			name: "the tab in focus falls back to the idle images, not the hover ones",
			idle: 'i', hover: 'v',
			pointer: term.Coordinates{X: 15, Y: 1}, pressedTab: -1,
			expected: `
iiiii  ━━━━━  vvvvv     
1iONE  2iTWO  3vSIX     `,
		},
		{
			name: "without idle images only the tab under the pointer has images", hover: 'v',
			pointer: term.Coordinates{X: 15, Y: 1}, pressedTab: -1,
			expected: `
       ━━━━━  vvvvv     
1 ONE  2 TWO  3vSIX     `,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loaded := make(map[string]imageuri.Asset)
			for _, name := range "isvp" {
				loaded[pics.uris[string(name)]] = imageuri.Asset{Image: pics.imgs[name]}
			}
			g := NewFrameGraphics(imageuritest.NewAssetCache(loaded), term.NopInterrupter())
			t.Cleanup(func() { assert.NoError(t, g.Close()) })
			state := func(name rune) component.ButtonImage {
				if name == 0 {
					return component.ButtonImage{}
				}
				img := g.Image(pics.uris[string(name)])
				return component.ButtonImage{Left: img, Middle: img, Right: img}
			}

			l := NewTabs()
			l.SetBorder(false)
			l.Resize(width, height)
			l.Add('1', "ONE")
			l.Add('2', "TWO")
			l.Add('3', "SIX")
			l.ResetFocus()
			l.SetFocus(1)
			l.SetGraphics(g, &TabImages{ButtonImages: component.ButtonImages{
				Idle:     state(tt.idle),
				Selected: state(tt.selected),
				Hover:    state(tt.hover),
				Pressed:  state(tt.pressed),
			}}, LineGraphics{})
			// Drawn first, for the pointer and the press to redraw a
			// bar laid out already.
			l.Draw(newImageScreen(width, height))
			l.SetPointer(tt.pointer)
			l.SetPressed(tt.pressedTab, tt.armed)

			s := newImageScreen(width, height)
			l.Draw(s)
			assert.Equal(t, tt.expected, s.composite(t, pics))
		})
	}
}

func TestTabsDrawHoverAttr(t *testing.T) {
	const width, height = 24, 1
	focus := term.Attributes{Fg: term.ColorWhite, Attrs: term.AttrNegativeVerticalRenderOffset}
	nonFocus := term.Attributes{Fg: term.ColorGray, Attrs: term.AttrNegativeVerticalRenderOffset}
	focusIcon := term.Attributes{Fg: term.ColorYellow}
	nonFocusIcon := term.Attributes{Fg: term.ColorSilver}
	hover := term.Attributes{Fg: term.ColorAqua, Bg: term.ColorNavy, Attrs: term.AttrBold}
	status := term.Attributes{Fg: term.ColorRed}
	statusIcon := term.Attributes{Fg: term.ColorGreen}
	union := term.AttributesUnion
	// Tabs sit at 0-4, 7-11 and 14-18, with the middle one in focus: icon,
	// blank, then the name.
	type tab struct{ icon, blank, name term.Attributes }
	offset := term.Attributes{Attrs: term.AttrNegativeVerticalRenderOffset}
	hoverBlank := term.Attributes{Bg: term.ColorNavy, Attrs: term.AttrNegativeVerticalRenderOffset}
	idle := [3]tab{
		{nonFocusIcon, offset, nonFocus},
		{focusIcon, offset, focus},
		{nonFocusIcon, offset, nonFocus},
	}
	hovered := tab{union(nonFocusIcon, hover), hoverBlank, union(nonFocus, hover)}
	tests := []struct {
		name       string
		pointer    term.Coordinates
		pressedTab int
		armed      bool
		// status colours the name and icon of the last tab.
		status bool
		want   [3]tab
	}{
		{name: "no pointer", pointer: term.Coordinates{X: -1}, pressedTab: -1, want: idle},
		{
			name: "the tab under the pointer", pointer: term.Coordinates{X: 15}, pressedTab: -1,
			want: [3]tab{idle[0], idle[1], hovered},
		},
		{
			name: "the tab in focus keeps its attributes", pointer: term.Coordinates{X: 8},
			pressedTab: -1, want: idle,
		},
		{
			name: "a pressed tab with the pointer on it", pointer: term.Coordinates{X: 15},
			pressedTab: 2, armed: true, want: [3]tab{idle[0], idle[1], hovered},
		},
		{
			name: "a press dragged off its tab", pointer: term.Coordinates{X: 1},
			pressedTab: 2, want: idle,
		},
		{
			name: "the tab's own attributes win", pointer: term.Coordinates{X: 15},
			pressedTab: -1, status: true,
			want: [3]tab{idle[0], idle[1], {
				statusIcon, hoverBlank, union(union(nonFocus, hover), status),
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := NewTabs()
			l.SetBorder(false)
			l.Resize(width, height)
			l.SetAttr(focus, nonFocus, focusIcon, nonFocusIcon,
				term.Attributes{}, term.Attributes{}, term.Attributes{})
			l.SetHoverAttr(hover)
			l.Add('1', "ONE")
			l.Add('2', "TWO")
			l.Add('3', "SIX")
			l.ResetFocus()
			l.SetFocus(1)
			if tt.status {
				l.SetTabAttr(2, status)
				l.SetIconAttr(2, statusIcon)
			}
			l.Draw(term.NewStringWriter(width, height))
			l.SetPointer(tt.pointer)
			l.SetPressed(tt.pressedTab, tt.armed)

			w := term.NewStringWriter(width, height)
			l.Draw(w)
			cells := w.Cells()
			for i, want := range tt.want {
				x := i * 7
				assert.Equal(t, want.icon, cells[x].Attributes(), "icon of tab %d", i)
				assert.Equal(t, want.blank, cells[x+1].Attributes(), "blank of tab %d", i)
				for dx := 2; dx < 5; dx++ {
					assert.Equal(t, want.name, cells[x+dx].Attributes(), "name of tab %d", i)
				}
			}
		})
	}
}

func TestTabsOutsetLayout(t *testing.T) {
	for _, tc := range []struct {
		name string
		// sides is how far the tab images reach past each side of a tab,
		// and padding the room kept past that.
		sides, padding int
	}{
		{name: "images", sides: 3},
		{name: "padding", padding: 3},
		{name: "images and padding", sides: 1, padding: 2},
	} {
		margin := tc.sides + tc.padding
		for _, border := range []bool{false, true} {
			for width := 10; width <= 24; width++ {
				t.Run(fmt.Sprintf("%s border %v width %d", tc.name, border, width), func(t *testing.T) {
					g := NewFrameGraphics(imageuri.NewCache(storagestub.NewInMemoryService()), term.NopInterrupter())
					t.Cleanup(func() { assert.NoError(t, g.Close()) })
					l := NewTabs()
					l.SetBorder(border)
					l.Resize(width, 4)
					l.Add('1', "ONE")
					l.Add('2', "TWO")
					l.ResetFocus()
					l.SetFocus(1)
					l.SetGraphics(g, &TabImages{ButtonImages: component.ButtonImages{
						Outset: component.ButtonOutset{Sides: tc.sides},
					}}, LineGraphics{})
					l.SetPadding(tc.padding)
					l.Draw(term.NewStringWriter(width, 4))
					require.NotEmpty(t, l.layout.cells)

					left, right := 0, width
					if border {
						left, right = 1, width-1
					}
					first, last := l.layout.cells[0], l.layout.cells[len(l.layout.cells)-1]
					start, _, ok := l.tabBounds(first.idx)
					require.True(t, ok)
					assert.Equal(t, left+margin, start, "the first tab leaves room for its left outset")
					start, w, ok := l.tabBounds(last.idx)
					require.True(t, ok)
					assert.LessOrEqual(t, start+w+margin, right, "the last tab leaves room for its right outset")

					idx, ok := l.TabAt(term.Coordinates{X: left})
					assert.True(t, ok)
					assert.Equal(t, first.idx, idx, "the outset before the first tab is part of it")
					for _, cell := range l.layout.cells {
						start, _, _ := l.tabBounds(cell.idx)
						idx, ok := l.TabAt(term.Coordinates{X: start})
						assert.True(t, ok)
						assert.Equal(t, cell.idx, idx)
					}
				})
			}
		}
	}
}

func TestTabsDrawIconAttr(t *testing.T) {
	l := NewTabs()
	l.SetBorder(false)
	l.Resize(30, 1)

	focusAttr := term.Attributes{Fg: term.ColorWhite}
	nonFocusAttr := term.Attributes{Fg: term.ColorBlue}
	iconAttr := term.Attributes{Bg: term.ColorGreen, Attrs: term.AttrBold}
	l.SetAttr(focusAttr, nonFocusAttr, term.Attributes{}, term.Attributes{},
		term.Attributes{}, term.Attributes{}, term.Attributes{})

	l.Add('A', "alpha")
	l.Add('B', "beta")
	l.ResetFocus()
	l.SetFocus(0)
	l.SetIconAttr(1, iconAttr)

	w := term.NewStringWriter(30, 1)
	l.Draw(w)
	cells := w.Cells()

	assert.Equal(t, 'A', cells[0].Ch)
	assert.Equal(t, term.Attributes{}, cells[0].Attributes())
	assert.Equal(t, 'a', cells[2].Ch)
	assert.Equal(t, focusAttr, cells[2].Attributes())

	assert.Equal(t, 'B', cells[9].Ch)
	assert.Equal(t, iconAttr, cells[9].Attributes())
	assert.Equal(t, term.Attributes{}, cells[10].Attributes())
	assert.Equal(t, 'b', cells[11].Ch)
	assert.Equal(t, nonFocusAttr, cells[11].Attributes())
}

func TestTabsSetAttrIconAttrs(t *testing.T) {
	l := NewTabs()
	l.SetBorder(false)
	l.Resize(30, 1)

	focusAttr := term.Attributes{Fg: term.ColorWhite}
	nonFocusAttr := term.Attributes{Fg: term.ColorBlue}
	focusIconAttr := term.Attributes{Fg: term.ColorGreen, Attrs: term.AttrBold}
	nonFocusIconAttr := term.Attributes{Fg: term.ColorRed}
	l.SetAttr(focusAttr, nonFocusAttr, focusIconAttr, nonFocusIconAttr,
		term.Attributes{}, term.Attributes{}, term.Attributes{})

	l.Add('A', "alpha")
	l.Add('B', "beta")
	l.ResetFocus()
	l.SetFocus(0)

	w := term.NewStringWriter(30, 1)
	l.Draw(w)
	cells := w.Cells()

	assert.Equal(t, 'A', cells[0].Ch)
	assert.Equal(t, focusIconAttr, cells[0].Attributes())
	assert.Equal(t, 'a', cells[2].Ch)
	assert.Equal(t, focusAttr, cells[2].Attributes())

	assert.Equal(t, 'B', cells[9].Ch)
	assert.Equal(t, nonFocusIconAttr, cells[9].Attributes())
	assert.Equal(t, 'b', cells[11].Ch)
	assert.Equal(t, nonFocusAttr, cells[11].Attributes())
}

func TestTabsDrawCustomSeparator(t *testing.T) {
	l := NewTabs()
	l.Resize(20, 4)
	l.SetNameSeparator(" | ")

	w := term.NewStringWriter(20, 9)

	tests := []comptest.TestCase{
		{
			nil, `
┌──────────────────┐
│                  │
│                  │
└──────────────────┘
                    
                    
                    
                    
                    `,
		}, {
			func() { l.Add('#', "Atzari") }, `
┌━━━━━━━━──────────┐
│# Atzari          │
│                  │
└──────────────────┘
                    
                    
                    
                    
                    `,
		}, {
			// innerW=18, budgetW=16. "# Atzari" + " | " + "# Saturn" =
			// 8+3+8=19 > 16 → resize path. Focused (Atzari, full=8)
			// keeps full; Saturn gets 16 - 8 - 3 = 5 columns, hard-cut
			// to "# Sat".
			func() {
				l.Add('#', "Saturn")
			}, `
┌━━━━━━━━──────────┐
│# Atzari | # Sat  │
│                  │
└──────────────────┘
                    
                    
                    
                    
                    `,
		},
	}

	comptest.TestComponent(t, l, w, tests)
}

func setupOneTab(width, height int) *Tabs {
	l := NewTabs()
	l.Resize(width, height)

	const name = "blah"
	l.Add('#', name)

	return l
}

func TestTabsDrawResize(t *testing.T) {
	l := NewTabs()
	l.Resize(40, 4)

	w := term.NewStringWriter(40, 4)

	tests := []comptest.TestCase{
		// 4 tabs, focused idx 0. Full sum 7+6+7+7=27 + 3*2 seps = 33 ≤ 36.
		// Everyone renders full width; remaining 5 columns become
		// trailing pad.
		{
			func() {
				l.Add('A', "alpha")
				l.Add('B', "beta")
				l.Add('C', "gamma")
				l.Add('D', "delta")
			}, `
┌━━━━━━━───────────────────────────────┐
│A alpha  B beta  C gamma  D delta     │
│                                      │
└──────────────────────────────────────┘`,
		},
		// Add "E epsilon". Total full 42 + 4*2 seps = 50 > 36. Focused
		// (A, 7) keeps full; remaining = 36 - 7 - 8 = 21 over 4
		// non-focused. fairShare=5, leftover=1 → leftmost (B) gets +1
		// then caps cascade. Widths: A=7, B=6, C=6, D=5, E=5.
		{
			func() { l.Add('E', "epsilon") }, `
┌━━━━━━━───────────────────────────────┐
│A alpha  B beta  C gam  D del  E eps  │
│                                      │
└──────────────────────────────────────┘`,
		},
		// Shift focus to E (idx 4, full=9). remaining=36-9-8=19 over 4.
		// fairShare=4, leftover=3 → A,B,C get +1. Widths: A=5, B=5,
		// C=5, D=4, E=9.
		{
			func() { l.ResetFocus(); l.SetFocus(4) }, `
┌───────────────────────────━━━━━━━━━──┐
│A alp  B bet  C gam  D de  E epsilon  │
│                                      │
└──────────────────────────────────────┘`,
		},
		// Add "F zeta" (idx 5). 6 tabs, focus still E. remaining =
		// 36 - 9 - 5*2 = 17 over 5. fairShare=3, leftover=2 → A,B get
		// +1. Widths: A=4, B=4, C=3, D=3, F=3.
		{
			func() { l.Add('F', "zeta") }, `
┌──────────────────────━━━━━━━━━───────┐
│A al  B be  C g  D d  E epsilon  F z  │
│                                      │
└──────────────────────────────────────┘`,
		},
		// Resize to width=30, innerW=28, budgetW=26. Focus still E.
		// Window [0..5] at min fits: 9 + 5 + 10 = 24 ≤ 26. remaining =
		// 26 - 9 - 10 = 7 over 5. fairShare=1, leftover=2 → A,B get
		// +1. Widths: A=2, B=2, C=1, D=1, F=1.
		{
			func() { l.Resize(30, 4) }, `
┌──────────────━━━━━━━━━─────┐          
│A   B   C  D  E epsilon  F  │          
│                            │          
└────────────────────────────┘          `,
		},
		// Resize to width=20, innerW=18, budgetW=16. Focus still E
		// (idx 4). Window [0..5] at min 9+5+10=24 > 16 → prune until
		// [3..5] (min 9+2+4=15 ≤ 16). Visible: D, E (focused), F.
		// remaining = 16-9-4 = 3 over 2. fairShare=1, leftover=1 →
		// D gets +1. Widths: D=2, E=9, F=1.
		{
			func() { l.Resize(20, 4) }, `
┌────━━━━━━━━━─────┐                    
│D   E epsilon  F  │                    
│                  │                    
└──────────────────┘                    `,
		},
		// Focus to A (idx 0, full=7) at width=20, budgetW=16.
		// Window [0..5] min 22 > 16 → prune. Ends at [0..3] (min
		// 7+3+6=16 ≤ 16). remaining = 16-7-6 = 3 over 3. fairShare=1,
		// leftover=0. Widths: A=7, B=1, C=1, D=1.
		{
			func() { l.ResetFocus(); l.SetFocus(0) }, `
┌━━━━━━━───────────┐                    
│A alpha  B  C  D  │                    
│                  │                    
└──────────────────┘                    `,
		},
		// Focus to C (idx 2, full=7) at width=20 — tie-breaking in
		// window shrink. Window shrinks to [1..3] (min 7+2+4=13 ≤ 16).
		// remaining = 16-7-4 = 5 over 2. fairShare=2, leftover=1 →
		// B gets +1. Widths: B=3, C=7, D=2.
		{
			func() { l.ResetFocus(); l.SetFocus(2) }, `
┌───━━━━━━━────────┐                    
│B  C gamma  D  E  │                    
│                  │                    
└──────────────────┘                    `,
		},
	}

	comptest.TestComponent(t, l, w, tests)
}

func TestTabsTabRect(t *testing.T) {
	type want struct {
		x, y, width int
	}
	for _, tc := range []struct {
		name          string
		width, height int
		border        bool
		bottom        bool
		separator     string
		noIcon        bool
		action        rune
		tabs          []string
		focus         int
		want          map[int]want
	}{
		{
			name: "bordered", width: 20, height: 3, border: true,
			tabs: []string{"alpha", "beta"},
			want: map[int]want{0: {3, 1, 5}, 1: {12, 1, 4}},
		},
		{
			name: "bordered tall centres the label", width: 20, height: 9,
			border: true, tabs: []string{"alpha"},
			want: map[int]want{0: {3, 4, 5}},
		},
		{
			name: "borderless below highlight", width: 20, height: 2,
			tabs: []string{"alpha", "beta"},
			want: map[int]want{0: {2, 1, 5}, 1: {11, 1, 4}},
		},
		{
			name: "borderless tall below highlight", width: 20, height: 3,
			tabs: []string{"alpha", "beta"},
			want: map[int]want{0: {2, 2, 5}, 1: {11, 2, 4}},
		},
		{
			name: "borderless taller below highlight", width: 20, height: 4,
			tabs: []string{"alpha"},
			want: map[int]want{0: {2, 2, 5}},
		},
		{
			name: "borderless tallest below highlight", width: 20, height: 5,
			tabs: []string{"alpha"},
			want: map[int]want{0: {2, 3, 5}},
		},
		{
			name: "borderless tall bottom highlight", width: 20, height: 3,
			bottom: true, tabs: []string{"alpha"},
			want: map[int]want{0: {2, 1, 5}},
		},
		{
			name: "borderless bottom highlight", width: 20, height: 2,
			bottom: true, tabs: []string{"alpha", "beta"},
			want: map[int]want{0: {2, 0, 5}, 1: {11, 0, 4}},
		},
		{
			name: "borderless single row", width: 20, height: 1,
			tabs: []string{"alpha", "beta"},
			want: map[int]want{0: {2, 0, 5}, 1: {11, 0, 4}},
		},
		{
			name: "custom separator", width: 20, height: 1,
			separator: " | ", tabs: []string{"alpha", "beta"},
			want: map[int]want{0: {2, 0, 5}, 1: {12, 0, 4}},
		},
		{
			name: "without icons", width: 20, height: 1, noIcon: true,
			tabs: []string{"alpha", "beta"},
			want: map[int]want{0: {0, 0, 5}, 1: {7, 0, 4}},
		},
		{
			name: "action glyph", width: 30, height: 1, action: 'x',
			tabs: []string{"alpha", "beta"},
			want: map[int]want{0: {2, 0, 8}, 1: {14, 0, 7}},
		},
		{
			// Same geometry as TestTabsDrawResize at width 20 with
			// focus on E: D, E and F are visible, the rest are not,
			// and D and F shrank to their icons.
			name: "shrunk layout hides tabs", width: 20, height: 4,
			border: true, focus: 4,
			tabs: []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta"},
			want: map[int]want{4: {7, 1, 7}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := NewTabs()
			l.SetBorder(tc.border)
			l.SetBottomHighlight(tc.bottom)
			if tc.separator != "" {
				l.SetNameSeparator(tc.separator)
			}
			l.Resize(tc.width, tc.height)
			icon := func(idx int) rune {
				if tc.noIcon {
					return 0
				}
				return rune(tc.tabs[idx][0] - 'a' + 'A')
			}
			for idx, name := range tc.tabs {
				l.Add(icon(idx), name)
				if tc.action != 0 {
					l.SetTabAction(idx, tc.action, term.Attributes{})
				}
			}
			l.ResetFocus()
			l.SetFocus(tc.focus)

			_, _, ok := l.TabRect(0)
			assert.False(t, ok, "no layout before the first draw")

			w := term.NewStringWriter(tc.width, tc.height)
			l.Draw(w)
			cells := w.Cells()

			for idx := range tc.tabs {
				offset, width, ok := l.TabRect(idx)
				exp, visible := tc.want[idx]
				require.Equal(t, visible, ok, "tab %d", idx)
				if !visible {
					continue
				}
				assert.Equal(t, exp, want{offset.X, offset.Y, width}, "tab %d", idx)
				// The rect opens on the tab's name, leaving the icon
				// and the blank after it outside.
				row := cells[offset.Y*tc.width : (offset.Y+1)*tc.width]
				assert.Equal(t, rune(tc.tabs[idx][0]), row[offset.X].Ch, "tab %d", idx)
				if !tc.noIcon {
					assert.Equal(t, icon(idx), row[offset.X-2].Ch, "tab %d", idx)
					assert.Equal(t, ' ', row[offset.X-1].Ch, "tab %d", idx)
				}
			}
			_, _, ok = l.TabRect(len(tc.tabs))
			assert.False(t, ok, "an index past the tabs is not laid out")
		})
	}
}

func TestTabsTabBox(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		border        bool
		// sides is how far the tab images reach past each side of a tab.
		sides int
		want  map[int]image.Rectangle
	}{
		{
			name: "every row of a bordered bar", width: 20, height: 3, border: true,
			want: map[int]image.Rectangle{0: image.Rect(1, 0, 8, 3), 1: image.Rect(10, 0, 16, 3)},
		},
		{
			name: "a single row", width: 20, height: 1,
			want: map[int]image.Rectangle{0: image.Rect(0, 0, 7, 1), 1: image.Rect(9, 0, 15, 1)},
		},
		{
			name: "as far as the images reach", width: 20, height: 2, sides: 1,
			want: map[int]image.Rectangle{0: image.Rect(0, 0, 9, 2), 1: image.Rect(9, 0, 17, 2)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := NewTabs()
			l.SetBorder(tc.border)
			l.Resize(tc.width, tc.height)
			if tc.sides > 0 {
				g := NewFrameGraphics(imageuritest.NewCache(nil), term.NopInterrupter())
				t.Cleanup(func() { assert.NoError(t, g.Close()) })
				l.SetGraphics(g, &TabImages{ButtonImages: component.ButtonImages{
					Outset: component.ButtonOutset{Sides: tc.sides},
				}}, LineGraphics{})
			}
			names := []string{"alpha", "beta"}
			for _, name := range names {
				l.Add(rune(name[0]-'a'+'A'), name)
			}
			l.ResetFocus()
			l.SetFocus(0)

			_, ok := l.TabBox(0)
			assert.False(t, ok, "no layout before the first draw")

			w := term.NewStringWriter(tc.width, tc.height)
			l.Draw(w)
			cells := w.Cells()
			for idx, name := range names {
				box, ok := l.TabBox(idx)
				want, visible := tc.want[idx]
				require.Equal(t, visible, ok, "tab %d", idx)
				if !visible {
					continue
				}
				assert.Equal(t, want, box, "tab %d", idx)
				// The tab opens on its icon past the reach of its images.
				label, _, _ := l.TabRect(idx)
				row := cells[label.Y*tc.width : (label.Y+1)*tc.width]
				assert.Equal(t, rune(name[0]-'a'+'A'), row[label.X-2].Ch, "tab %d", idx)
				assert.Equal(t, label.X-2-tc.sides, box.Min.X, "tab %d", idx)
			}
			_, ok = l.TabBox(len(names))
			assert.False(t, ok, "an index past the tabs is not laid out")
		})
	}
}

func TestTabsTabAt(t *testing.T) {
	t.Run("should return false if no tab in list", func(t *testing.T) {
		l := NewTabs()
		_, ok := l.TabAt(term.Coordinates{})
		assert.False(t, ok)
	})

	t.Run("should return first tab if coordinates is zero", func(t *testing.T) {
		l := setupOneTab(4, 4)

		idx, ok := l.TabAt(term.Coordinates{})
		require.True(t, ok)
		assert.Equal(t, "blah", l.tabs[idx].name)
	})

	t.Run("should return first tab if size is 0", func(t *testing.T) {
		l := setupOneTab(0, 0)

		l.TabAt(term.Coordinates{})
		idx, ok := l.TabAt(term.Coordinates{})
		require.True(t, ok)
		assert.Equal(t, "blah", l.tabs[idx].name)
	})

	t.Run("should resolve the focused tab when not all tabs fit", func(t *testing.T) {
		l := setupOneTab(6, 4)

		l.Add(0, "1111")
		l.Add(0, "2222222222222222222")
		l.Add(0, "3")
		l.SetFocus(l.Add(0, "4"))

		// force calculating offsets
		w := term.NewStringWriter(6, 4)
		l.Draw(w)
		require.NoError(t, w.Flush())

		idx, ok := l.TabAt(term.Coordinates{})
		require.True(t, ok)
		assert.Equal(t, "4", l.tabs[idx].name)
	})
}

func TestTabsTabIconAt(t *testing.T) {
	const wide = '界'
	type tabSpec struct {
		icon   rune
		name   string
		action rune
	}
	letters := func(names ...string) []tabSpec {
		specs := make([]tabSpec, len(names))
		for i, name := range names {
			specs[i] = tabSpec{icon: rune(name[0] - 'a' + 'A'), name: name}
		}
		return specs
	}
	withAction := func(specs []tabSpec) []tabSpec {
		for i := range specs {
			specs[i].action = 'x'
		}
		return specs
	}
	for _, tc := range []struct {
		name          string
		width, height int
		border        bool
		bottom        bool
		separator     string
		tabs          []tabSpec
		focus         int
		row           int
		// icons maps each tab whose icon is drawn to its first column.
		icons map[int]int
	}{
		{
			name: "bordered", width: 20, height: 3, border: true,
			tabs: letters("alpha", "beta"), row: 1,
			icons: map[int]int{0: 1, 1: 10},
		},
		{
			name: "bordered tall centres the icon", width: 20, height: 9,
			border: true, tabs: letters("alpha"), row: 4,
			icons: map[int]int{0: 1},
		},
		{
			name: "borderless below highlight", width: 20, height: 2,
			tabs: letters("alpha", "beta"), row: 1,
			icons: map[int]int{0: 0, 1: 9},
		},
		{
			name: "borderless tall below highlight", width: 20, height: 3,
			tabs: letters("alpha", "beta"), row: 2,
			icons: map[int]int{0: 0, 1: 9},
		},
		{
			name: "borderless tallest below highlight", width: 20, height: 5,
			tabs: letters("alpha"), row: 3,
			icons: map[int]int{0: 0},
		},
		{
			name: "borderless bottom highlight", width: 20, height: 2,
			bottom: true, tabs: letters("alpha", "beta"), row: 0,
			icons: map[int]int{0: 0, 1: 9},
		},
		{
			name: "borderless single row", width: 20, height: 1,
			tabs: letters("alpha", "beta"), row: 0,
			icons: map[int]int{0: 0, 1: 9},
		},
		{
			name: "custom separator", width: 20, height: 1,
			separator: " | ", tabs: letters("alpha", "beta"), row: 0,
			icons: map[int]int{0: 0, 1: 10},
		},
		{
			name: "tabs without icons", width: 20, height: 1,
			tabs: []tabSpec{{name: "alpha"}, {name: "beta"}}, row: 0,
		},
		{
			name: "only the tabs with an icon", width: 20, height: 1,
			tabs: []tabSpec{{name: "alpha"}, {icon: 'B', name: "beta"}}, row: 0,
			icons: map[int]int{1: 7},
		},
		{
			name: "action glyph is not the icon", width: 30, height: 1,
			tabs: withAction(letters("alpha", "beta")), row: 0,
			icons: map[int]int{0: 0, 1: 12},
		},
		{
			// B and C shrink to two cells, too narrow for the action
			// glyph, so they drop it and keep their icons.
			name: "shrunk cell drops the action glyph", width: 20, height: 1,
			tabs: withAction(letters("alpha", "beta", "gamma")), row: 0,
			icons: map[int]int{0: 0, 1: 12, 2: 16},
		},
		{
			// B and C shrink to three cells, which the action glyph's
			// block takes whole, so they are drawn blank.
			name: "cell taken by the action glyph is blank", width: 22, height: 1,
			tabs: withAction(letters("alpha", "beta", "gamma")), row: 0,
			icons: map[int]int{0: 0},
		},
		{
			// Same geometry as TestTabsDrawResize at width 20 with
			// focus on E: D and F shrank to their icons and the rest
			// are scrolled out of view.
			name: "shrunk layout hides tabs", width: 20, height: 4,
			border: true, focus: 4, row: 1,
			tabs:  letters("alpha", "beta", "gamma", "delta", "epsilon", "zeta"),
			icons: map[int]int{3: 1, 4: 5, 5: 16},
		},
		{
			name: "wide icons", width: 20, height: 1, row: 0,
			tabs:  []tabSpec{{icon: wide, name: "alpha"}, {icon: wide, name: "beta"}},
			icons: map[int]int{0: 0, 1: 10},
		},
		{
			// The focused tab leaves a single cell to the last one,
			// which cannot hold a two-cell icon.
			name: "wide icon without room is left out", width: 18, height: 1,
			focus: 1, row: 0,
			tabs: []tabSpec{
				{icon: wide, name: "aaaa"},
				{icon: wide, name: "bbbbbbbbbb"},
				{icon: wide, name: "c"},
			},
			icons: map[int]int{1: 0},
		},
		{
			name:  "bar narrower than the focused tab keeps its icon",
			width: 3, height: 1, row: 0,
			tabs:  letters("alpha"),
			icons: map[int]int{0: 0},
		},
		{
			name:  "bar narrower than the focused tab's wide icon",
			width: 3, height: 1, row: 0,
			tabs: []tabSpec{{icon: wide, name: "alpha"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := NewTabs()
			l.SetBorder(tc.border)
			l.SetBottomHighlight(tc.bottom)
			if tc.separator != "" {
				l.SetNameSeparator(tc.separator)
			}
			l.Resize(tc.width, tc.height)
			icons := map[rune]bool{}
			for idx, spec := range tc.tabs {
				l.Add(spec.icon, spec.name)
				if spec.action != 0 {
					l.SetTabAction(idx, spec.action, term.Attributes{})
				}
				if spec.icon != 0 {
					icons[spec.icon] = true
				}
			}
			l.ResetFocus()
			l.SetFocus(tc.focus)

			w := term.NewStringWriter(tc.width, tc.height)
			l.Draw(w)
			cells := w.Cells()
			row := cells[tc.row*tc.width : (tc.row+1)*tc.width]

			want := map[term.Coordinates]int{}
			for idx, x := range tc.icons {
				icon := tc.tabs[idx].icon
				require.Equal(t, icon, row[x].Ch, "tab %d icon", idx)
				for dx := range runeCellWidth(icon) {
					want[term.Coordinates{X: x + dx, Y: tc.row}] = idx
				}
			}
			for x, c := range row {
				if icons[c.Ch] {
					_, ok := want[term.Coordinates{X: x, Y: tc.row}]
					assert.True(t, ok, "icon %q drawn at %d is not expected", c.Ch, x)
				}
			}

			for y := -1; y <= tc.height; y++ {
				for x := -1; x <= tc.width; x++ {
					pos := term.Coordinates{X: x, Y: y}
					wantIdx, wantOK := want[pos]
					if !wantOK {
						wantIdx = -1
					}
					idx, ok := l.TabIconAt(pos)
					assert.Equal(t, wantOK, ok, "at %+v", pos)
					assert.Equal(t, wantIdx, idx, "at %+v", pos)
				}
			}
		})
	}

	t.Run("not before the first draw", func(t *testing.T) {
		l := NewTabs()
		l.SetBorder(false)
		l.Resize(20, 1)
		l.Add('A', "alpha")

		_, ok := l.TabAt(term.Coordinates{})
		require.True(t, ok)
		_, ok = l.TabIconAt(term.Coordinates{})
		assert.False(t, ok)
	})

	t.Run("tab removed since the last draw", func(t *testing.T) {
		l := NewTabs()
		l.SetBorder(false)
		l.Resize(20, 1)
		l.Add('A', "alpha")
		l.Add('B', "beta")
		l.Draw(term.NewStringWriter(20, 1))

		idx, ok := l.TabIconAt(term.Coordinates{X: 9})
		require.True(t, ok)
		require.Equal(t, 1, idx)

		l.Remove(1)
		_, ok = l.TabIconAt(term.Coordinates{X: 9})
		assert.False(t, ok)
		idx, ok = l.TabIconAt(term.Coordinates{X: 0})
		assert.True(t, ok)
		assert.Equal(t, 0, idx)
	})

	t.Run("icon cleared since the last draw", func(t *testing.T) {
		l := NewTabs()
		l.SetBorder(false)
		l.Resize(20, 1)
		l.Add('A', "alpha")
		l.Draw(term.NewStringWriter(20, 1))

		l.SetTabIcon(0, 0)
		_, ok := l.TabIconAt(term.Coordinates{})
		assert.False(t, ok)
	})

	t.Run("no tabs", func(t *testing.T) {
		l := NewTabs()
		l.Resize(20, 3)
		l.Draw(term.NewStringWriter(20, 3))

		_, ok := l.TabIconAt(term.Coordinates{X: 1, Y: 1})
		assert.False(t, ok)
	})
}

func TestTabsDrawFocusLast(t *testing.T) {
	l := NewTabs()
	l.SetBorder(false)
	l.Resize(60, 1)

	w := term.NewStringWriter(60, 1)

	// Tab full widths (icon + space + name; we use icon=0 so full = name
	// width):
	//   ".golangci.yml" = 13
	//   "context.go"    = 10
	//   "events.go"     =  9
	//   "file.go"       =  7
	//   "handler_test.go" = 15
	//   "component.go"  = 12
	// Σ = 66, + 5 seps · 2 = 76 > budgetW=58 → resize path. Focus on
	// the last tab (idx 5, full=12). remaining = 58 − 12 − 10 = 36 over
	// 5. fairShare = 7, leftover = 1 → leftmost (.golangci.yml) gets
	// +1. Widths: .golangci.yml=8, context.go=7, events.go=7,
	// file.go=7 (cap), handler_test=7.
	tests := []comptest.TestCase{
		{
			func() {
				l.Add(0, ".golangci.yml")
				l.Add(0, "context.go")
				l.Add(0, "events.go")
				l.Add(0, "file.go")
				l.Add(0, "handler_test.go")
				l.Add(0, "component.go")
				l.ResetFocus()
				l.SetFocus(5)
			}, `
.golangc  context  events.  file.go  handler  component.go  `,
		},
	}

	comptest.TestComponent(t, l, w, tests)
}

func TestTabsDrawRightPadding(t *testing.T) {
	t.Run("fast path borderless", func(t *testing.T) {
		l := NewTabs()
		l.SetBorder(false)
		l.Resize(20, 1)
		// Two tabs summing to 17 cells + 2 sep = 19. Without the
		// reservation padAfter=1, leaving cell 19 untouched (Ch=0).
		l.Add('A', "alphaXX")
		l.Add('B', "beta56789")
		l.SetFocus(0)

		w := term.NewStringWriter(20, 1)
		l.Draw(w)
		require.NoError(t, w.Flush())
		cells := w.Cells()

		assert.Equal(t, ' ', cells[18].Ch,
			"cell at x=18 must be blank (reserved right pad)")
		assert.Equal(t, ' ', cells[19].Ch,
			"cell at x=19 must be blank (reserved right pad)")
	})

	t.Run("resize path borderless", func(t *testing.T) {
		l := NewTabs()
		l.SetBorder(false)
		l.Resize(20, 1)
		for _, n := range []string{
			"alpha", "beta", "gamma", "delta", "epsilon", "zeta",
		} {
			l.Add(0, n)
		}
		l.SetFocus(5)

		w := term.NewStringWriter(20, 1)
		l.Draw(w)
		require.NoError(t, w.Flush())
		cells := w.Cells()

		assert.Equal(t, ' ', cells[18].Ch,
			"cell at x=18 must be blank (reserved right pad)")
		assert.Equal(t, ' ', cells[19].Ch,
			"cell at x=19 must be blank (reserved right pad)")
	})

	t.Run("bordered fast path", func(t *testing.T) {
		l := NewTabs()
		l.Resize(20, 4)
		// innerW=18 (border eats 2). Two tabs summing to 15 cells + 2
		// sep = 17. Without reservation padAfter=1, leaving x=18
		// (inside the right border at column 18) untouched.
		l.Add('A', "alphaXX")
		l.Add('B', "beta567")
		l.SetFocus(0)

		w := term.NewStringWriter(20, 4)
		l.Draw(w)
		require.NoError(t, w.Flush())
		cells := w.Cells()

		// Tab labels live on y=1, columns [1..18] (inside the border).
		// Reserved pad lives at columns 17 and 18 on the label row.
		assert.Equal(t, ' ', cells[20+17].Ch,
			"label-row cell at x=17 must be blank (reserved right pad)")
		assert.Equal(t, ' ', cells[20+18].Ch,
			"label-row cell at x=18 must be blank (reserved right pad)")
	})

	t.Run("bordered resize path", func(t *testing.T) {
		l := NewTabs()
		l.Resize(20, 4)
		for _, n := range []string{
			"alpha", "beta", "gamma", "delta", "epsilon", "zeta",
		} {
			l.Add(0, n)
		}
		l.SetFocus(5)

		w := term.NewStringWriter(20, 4)
		l.Draw(w)
		require.NoError(t, w.Flush())
		cells := w.Cells()

		assert.Equal(t, ' ', cells[20+17].Ch,
			"label-row cell at x=17 must be blank (reserved right pad)")
		assert.Equal(t, ' ', cells[20+18].Ch,
			"label-row cell at x=18 must be blank (reserved right pad)")
	})

	// When innerW < tabBarRightPad the budget collapses to 0 and no
	// tabs can be laid out; the row stays empty so the reservation is
	// trivially honored.
	t.Run("narrower than reservation", func(t *testing.T) {
		l := NewTabs()
		l.SetBorder(false)
		l.Resize(1, 1)
		l.Add(0, "alpha")
		l.SetFocus(0)

		w := term.NewStringWriter(1, 1)
		l.Draw(w)
		require.NoError(t, w.Flush())

		assert.Empty(t, l.layout.cells)
	})
}

func TestTabsProgress(t *testing.T) {
	focusAttr := term.Attributes{Fg: term.ColorWhite}
	nonFocusAttr := term.Attributes{Fg: term.ColorBlue}
	doneAttr := term.Attributes{Fg: term.ColorGreen, Attrs: term.AttrBold}
	// "alphabet" is 8 cells wide, so each 12.5% is one cell.
	for _, tc := range []struct {
		name  string
		pct   int
		width int
		// single leaves out the second tab and focuses the first.
		single      bool
		wantPainted int
		wantShade   bool
		wantShadeX  int
		wantShadeW  int
	}{
		{name: "zero", pct: 0, width: 30, wantPainted: 0, wantShade: true, wantShadeX: 2, wantShadeW: 8},
		{name: "half", pct: 50, width: 30, wantPainted: 4, wantShade: true, wantShadeX: 6, wantShadeW: 4},
		{name: "rounds to nearest", pct: 30, width: 30, wantPainted: 2, wantShade: true, wantShadeX: 4, wantShadeW: 6},
		{name: "full", pct: 100, width: 30, wantPainted: 8, wantShade: false},
		{name: "clamped", pct: 250, width: 30, wantPainted: 8, wantShade: false},
		{name: "focused", pct: 50, width: 30, single: true, wantPainted: 4, wantShade: true, wantShadeX: 6, wantShadeW: 4},
		// At width 8 the tab draws "A alph" before the right pad: the
		// bar is a fraction of the four drawn name cells, not of the
		// full name.
		{name: "truncated", pct: 50, width: 8, single: true, wantPainted: 2, wantShade: true, wantShadeX: 4, wantShadeW: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := NewTabs()
			l.SetBorder(false)
			l.SetAttr(focusAttr, nonFocusAttr, term.Attributes{}, term.Attributes{},
				term.Attributes{}, term.Attributes{}, term.Attributes{})
			l.Resize(tc.width, 1)
			l.Add('A', "alphabet")
			l.ResetFocus()
			l.SetFocus(0)
			base := focusAttr
			if !tc.single {
				l.Add('B', "b")
				l.ResetFocus()
				l.SetFocus(1)
				base = nonFocusAttr
			}
			l.SetTabProgress(0, tc.pct, doneAttr)
			pct, attr := l.TabProgress(0)
			assert.Equal(t, max(0, min(100, tc.pct)), pct)
			assert.Equal(t, doneAttr, attr)

			w := term.NewStringWriter(tc.width, 1)
			l.Draw(w)
			cells := w.Cells()

			painted := term.AttributesUnion(base, doneAttr)
			_, nameW, _ := l.labelWidths(l.tabs[0], l.layout.cells[0].width)
			require.Positive(t, nameW)
			for i := range nameW {
				c := cells[2+i]
				assert.Equal(t, rune("alphabet"[i]), c.Ch, "cell %d", i)
				if i < tc.wantPainted {
					assert.Equal(t, painted, c.Attributes(), "cell %d painted", i)
				} else {
					assert.Equal(t, base, c.Attributes(), "cell %d plain", i)
				}
			}

			offset, width, ok := l.TabShadeRect(0)
			assert.Equal(t, tc.wantShade, ok)
			if tc.wantShade {
				assert.Equal(t, tc.wantShadeX, offset.X)
				assert.Equal(t, tc.wantShadeW, width)
			}

			l.ResetTabProgress(0)
			pct, attr = l.TabProgress(0)
			assert.Equal(t, -1, pct)
			assert.Equal(t, term.Attributes{}, attr)
			w = term.NewStringWriter(tc.width, 1)
			l.Draw(w)
			assert.Equal(t, base, w.Cells()[2].Attributes(), "reset removes the paint")
			rectOff, rectW, rectOK := l.TabRect(0)
			shadeOff, shadeW, shadeOK := l.TabShadeRect(0)
			assert.Equal(t, rectOK, shadeOK)
			assert.Equal(t, rectOff, shadeOff)
			assert.Equal(t, rectW, shadeW, "without progress the shade rect is the tab rect")
		})
	}
}

func TestTabsBadge(t *testing.T) {
	badgeAttr := term.Attributes{Fg: term.ColorRed}
	nonFocusAttr := term.Attributes{Fg: term.ColorBlue}
	for _, tc := range []struct {
		name   string
		width  int
		single bool
		badge  string
		want   string
	}{
		{name: "after the name", width: 30, badge: "²", want: "A main²  B b"},
		{name: "wide badge", width: 30, badge: "¹²", want: "A main¹²  B b"},
		{name: "none", width: 30, badge: "", want: "A main  B b"},
		// Width 8 leaves the tab 6 cells before the right pad: the
		// badge survives, the name loses its tail.
		{name: "kept over the name tail", width: 8, single: true, badge: "²", want: "A mai²  "},
		// A 2-cell tab holds the icon only, so the badge goes too.
		{name: "dropped with the name", width: 4, single: true, badge: "²", want: "A   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := NewTabs()
			l.SetBorder(false)
			l.SetAttr(term.Attributes{}, nonFocusAttr, term.Attributes{}, term.Attributes{},
				term.Attributes{}, term.Attributes{}, term.Attributes{})
			l.Resize(tc.width, 1)
			l.Add('A', "main")
			l.ResetFocus()
			l.SetFocus(0)
			nameAttr := term.Attributes{}
			if !tc.single {
				l.Add('B', "b")
				l.ResetFocus()
				l.SetFocus(1)
				nameAttr = nonFocusAttr
			}
			l.SetTabBadge(0, tc.badge, badgeAttr)
			assert.Equal(t, 6+stringCellWidth(tc.badge), tabFullWidth(l.tabs[0]))

			w := term.NewStringWriter(tc.width, 1)
			l.Draw(w)
			require.NoError(t, w.Flush())
			assert.Equal(t, tc.want, w.String()[:len(tc.want)])
			for i, c := range w.Cells() {
				switch c.Ch {
				case '¹', '²':
					assert.Equal(t, badgeAttr, c.Attributes(), "badge cell %d", i)
				case 'm':
					assert.Equal(t, nameAttr, c.Attributes(), "name cell %d", i)
				}
			}

			l.ResetTabBadge(0)
			assert.Equal(t, 6, tabFullWidth(l.tabs[0]))
		})
	}
}
