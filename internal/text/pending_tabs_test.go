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

package text

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/handler/handlertest"
)

func TestPendingHandlerPointerLeaves(t *testing.T) {
	t.Parallel()
	uri, err := workspaceapi.ParseURI("ext:///日本語/🙂/a-uri-longer-than-the-placeholder-is-wide")
	require.NoError(t, err)
	tests := []struct {
		name    string
		pending func() *pendingHandler
	}{
		{name: "waiting", pending: func() *pendingHandler { return newPendingHandler(uri, PendingTabEffect{}) }},
		{name: "failed", pending: func() *pendingHandler {
			h := newPendingHandler(uri, PendingTabEffect{})
			h.fail(errors.New("the extension went away"))
			return h
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, size := range []struct{ width, height int }{{40, 10}, {1, 1}} {
				handlertest.RunPointerLeaves(t, tt.pending(), size.width, size.height)
			}
			requirePointerLeavesKeepState(t, tt.pending(), 40, 10,
				term.Coordinates{X: 3, Y: 2}, term.Coordinates{X: 12, Y: 4})
		})
	}
}

// starEffect stands for an effect: it draws its root with a star in its
// top left corner.
type starEffect struct {
	root          tui.Component
	width, height int
	closed        bool
}

func (e *starEffect) Resize(width, height int) {
	e.width, e.height = width, height
	e.root.Resize(width, height)
}

func (e *starEffect) Draw(w term.Writer) {
	e.root.Draw(w)
	w.SetCell(term.Coordinates{}, term.NewCell('*', 1, term.Attributes{}))
}

func (e *starEffect) Close() error {
	e.closed = true
	return nil
}

// pendingRig is a placeholder opened at the zero time, whose clock the
// test sets and whose effects it records.
type pendingRig struct {
	*pendingHandler
	clock  time.Time
	played []*starEffect
}

func newPendingRig(t *testing.T, delay time.Duration) *pendingRig {
	uri, err := workspaceapi.ParseURI("ext:///chat")
	require.NoError(t, err)
	r := &pendingRig{}
	r.pendingHandler = newPendingHandler(uri, r.effect(delay))
	r.opened = r.clock
	r.now = func() time.Time { return r.clock }
	r.Resize(48, 6)
	return r
}

// effect returns an effect that plays after delay as a starEffect.
func (r *pendingRig) effect(delay time.Duration) PendingTabEffect {
	return PendingTabEffect{Delay: delay, Play: func(root tui.Component) browser.ComponentCloser {
		e := &starEffect{root: root}
		r.played = append(r.played, e)
		return e
	}}
}

func (r *pendingRig) at(d time.Duration) { r.clock = time.Time{}.Add(d) }

// draw returns the text the placeholder draws, and whether an effect drew
// it.
func (r *pendingRig) draw() (string, bool) {
	w := cell.NewBufferWriter(context.Background(), r.width, r.height)
	r.Draw(w)
	var b strings.Builder
	for _, row := range w.RawCells() {
		for _, c := range row {
			b.WriteRune(max(c.Ch, ' '))
		}
	}
	return b.String(), w.RawCells()[0][0].Ch == '*'
}

func TestPendingHandlerEffect(t *testing.T) {
	t.Parallel()
	const (
		delay   = 200 * time.Millisecond
		waiting = "Waiting for the owning extension to open"
	)
	tests := []struct {
		name string
		act  func(r *pendingRig)
		// closed holds, for each effect played, whether it was closed.
		closed []bool
		shaded bool
		text   string
	}{
		{
			name: "not before it is due",
			act:  func(r *pendingRig) { r.at(delay - time.Nanosecond) },
			text: waiting,
		},
		{
			name:   "once it is due",
			act:    func(r *pendingRig) { r.at(delay) },
			closed: []bool{false}, shaded: true, text: waiting,
		},
		{
			name: "once while the tab waits",
			act: func(r *pendingRig) {
				r.at(delay)
				r.draw()
				r.at(10 * delay)
			},
			closed: []bool{false}, shaded: true, text: waiting,
		},
		{
			name: "at the size of the placeholder",
			act: func(r *pendingRig) {
				r.at(delay)
				r.draw()
				r.Resize(30, 4)
			},
			closed: []bool{false}, shaded: true, text: "Waiting for the owning",
		},
		{
			name: "none without an effect",
			act: func(r *pendingRig) {
				r.setEffect(PendingTabEffect{})
				r.at(delay)
			},
			text: waiting,
		},
		{
			name: "not once the tab failed to open",
			act: func(r *pendingRig) {
				r.at(delay)
				r.draw()
				r.fail(errors.New("the extension went away"))
			},
			closed: []bool{true}, text: "the extension went away",
		},
		{
			name: "not once the tab failed before it was due",
			act: func(r *pendingRig) {
				r.fail(errors.New("the extension went away"))
				r.at(delay)
			},
			text: "the extension went away",
		},
		{
			name: "not once the placeholder is closed",
			act: func(r *pendingRig) {
				r.at(delay)
				r.draw()
				_ = r.Close()
			},
			closed: []bool{true}, text: waiting,
		},
		{
			name: "over again when it changes",
			act: func(r *pendingRig) {
				r.at(delay)
				r.draw()
				r.setEffect(r.effect(delay))
			},
			closed: []bool{true, false}, shaded: true, text: waiting,
		},
		{
			name: "the new effect once it is due",
			act: func(r *pendingRig) {
				r.at(delay)
				r.draw()
				r.setEffect(r.effect(2 * delay))
			},
			closed: []bool{true}, text: waiting,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newPendingRig(t, delay)
			tt.act(r)
			text, shaded := r.draw()
			assert.Contains(t, text, tt.text)
			assert.Equal(t, tt.shaded, shaded)
			var closed []bool
			for _, e := range r.played {
				closed = append(closed, e.closed)
			}
			assert.Equal(t, tt.closed, closed)
			if len(r.played) > 0 && !r.played[len(r.played)-1].closed {
				e := r.played[len(r.played)-1]
				assert.Equal(t, [2]int{r.width, r.height}, [2]int{e.width, e.height},
					"the effect must take the size of the placeholder")
			}
		})
	}
}
