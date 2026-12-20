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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler/handlertest"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/emacs"
	"unstable.build/rune/internal/text/helix"
	"unstable.build/rune/internal/text/standard"
	"unstable.build/rune/internal/text/vi"
)

func newComposer(t *testing.T, ed text.Editor, body string) *Composer {
	t.Helper()
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	c := NewComposer("Comment on line 4 · f.go", "Close to save · empty to delete", body,
		ComposerURI(BaseURI(), root, vctrl.Range{Base: "abc"}, "", "1"), Styles{}, ed)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestComposerDraw(t *testing.T) {
	c := newComposer(t, vi.Editor(), "Why?")
	handlertest.RunHandlerSequence(t, c, 34, 5, cases(handlertest.SequenceTestCase{Expected: `
 Comment on line 4 · f.go         
 ▐hy?                             
                                  
                                  
 Close to save · empty to delete  `}))
}

func TestComposerGrowsWithItsText(t *testing.T) {
	c := newComposer(t, standard.Editor(), "")
	w, h := c.Dimensions()
	assert.Equal(t, composerWidth, w)
	assert.Equal(t, composerMinRows+2, h, "a title, three rows and a hint")
	c.Resize(w, h)
	for range 5 {
		c.Handle(term.Event{Type: term.EventKey, Ch: 'x'})
		c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
	}
	_, h = c.Dimensions()
	assert.Equal(t, 6+2, h, "a row for each line")
	for range 20 {
		c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
	}
	_, h = c.Dimensions()
	assert.Equal(t, composerMaxRows+2, h, "up to twelve rows")
}

func TestComposerWrapsWhatTheUserTypes(t *testing.T) {
	const typed = "WithPages is not used, (only in tests) so how is this ever matching anything at all " +
		"when the store is only set up by the tests of the agent package and nothing in production ever calls it"
	editors := []struct {
		name  string
		ed    func() text.Editor
		modal bool
	}{
		{name: "vi", ed: func() text.Editor { return vi.Editor() }, modal: true},
		{name: "helix", ed: func() text.Editor { return helix.Editor() }, modal: true},
		{name: "standard", ed: func() text.Editor { return standard.Editor() }},
		{name: "emacs", ed: func() text.Editor { return emacs.Editor() }},
	}
	for _, ed := range editors {
		// limit is the widest the window lets the composer be.
		for _, limit := range []int{200, 40} {
			t.Run(fmt.Sprintf("%s in %d columns", ed.name, limit), func(t *testing.T) {
				c := newComposer(t, ed.ed(), "")
				c.Modal = ed.modal
				layout := func() (int, int) {
					w, h := c.Dimensions()
					w = min(w, limit)
					c.Resize(w, h)
					c.Draw(term.NoopWriter{})
					return w, h
				}
				layout()
				c.Insert()
				for _, ch := range typed {
					ev := term.Event{Type: term.EventKey, Ch: ch}
					if ch == ' ' {
						ev = term.Event{Type: term.EventKey, Key: term.KeySpace}
					}
					c.Handle(ev)
					layout()
				}
				w, h := layout()
				assert.Equal(t, typed, c.Text())
				assert.Equal(t, max(composerMinRows, len(typed)/(w-2)+1)+2, h, "a row for each line it wraps to")
				pos, _, _ := c.Cursor()
				assert.Equal(t, term.Coordinates{X: 1 + len(typed)%(w-2), Y: 1 + len(typed)/(w-2)}, pos)
			})
		}
	}
}

func TestComposerInsert(t *testing.T) {
	tests := []struct {
		name   string
		editor text.Editor
		modal  bool
		body   string
		want   string
	}{
		{name: "vi inserts after the text", editor: vi.Editor(), modal: true, body: "Why?\nHow", want: "Why?\nHow!"},
		{name: "helix inserts after the text", editor: helix.Editor(), modal: true, body: "Why", want: "Why!"},
		{name: "vi inserts in an empty comment", editor: vi.Editor(), modal: true, want: "!"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newComposer(t, tc.editor, tc.body)
			c.Modal = tc.modal
			c.Resize(c.Dimensions())
			c.Insert()
			c.Handle(term.Event{Type: term.EventKey, Ch: '!'})
			assert.Equal(t, tc.want, c.Text())
		})
	}
}

func TestComposerCloses(t *testing.T) {
	tests := []struct {
		name   string
		editor text.Editor
		modal  bool
		keys   []term.Event
		closes bool
		want   string
	}{
		{
			name: "ctrl-w closes a modal editor", editor: vi.Editor(), modal: true,
			keys: []term.Event{
				{Type: term.EventKey, Ch: 'A'}, {Type: term.EventKey, Ch: '!'},
				{Type: term.EventKey, Key: term.KeyEsc}, {Type: term.EventKey, Ch: 'w', Mod: term.ModCtrl},
			},
			closes: true, want: "Why?!",
		},
		{
			name: "esc leaves the insert mode of a modal editor", editor: vi.Editor(), modal: true,
			keys: []term.Event{{Type: term.EventKey, Ch: 'i'}, {Type: term.EventKey, Key: term.KeyEsc}},
		},
		{
			name: "esc closes a modeless editor", editor: standard.Editor(),
			keys:   []term.Event{{Type: term.EventKey, Ch: '!'}, {Type: term.EventKey, Key: term.KeyEsc}},
			closes: true, want: "!Why?",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newComposer(t, tc.editor, "Why?")
			c.Modal = tc.modal
			c.Resize(60, 5)
			var reported []string
			c.OnClose = func(body string) { reported = append(reported, body) }
			exit := false
			for _, ev := range tc.keys {
				exit, _ = c.Handle(ev)
			}
			assert.Equal(t, tc.closes, exit)
			if !exit {
				return
			}
			require.NoError(t, c.Close())
			require.NoError(t, c.Close())
			assert.Equal(t, []string{tc.want}, reported, "closing reports the text once")
		})
	}
}
