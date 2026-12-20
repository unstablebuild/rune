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

package ide

import (
	"context"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	sdkhandler "github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/handler"
	"unstable.build/rune/internal/text/texttest"
)

// cardRig is a loadingCard whose clock and timers the test runs.
type cardRig struct {
	*loadingCard
	clock time.Time
	// due are what the timers the card started run.
	due []func()
}

func newCardRig(t *testing.T, cfg loadingCardConfig) *cardRig {
	t.Helper()
	frame := component.FrameCharSetDefault()
	r := &cardRig{clock: time.Unix(0, 0)}
	r.loadingCard = newLoadingCard(
		func() loadingCardStyle { return loadingCardStyle{frame: &frame} },
		term.NopInterrupter(), func(fn func()) bool { fn(); return true },
	)
	r.cfg = cfg
	r.now = func() time.Time { return r.clock }
	r.afterFunc = func(d time.Duration, fn func()) *time.Timer {
		require.Equal(t, loadingCardDelay, d)
		r.due = append(r.due, fn)
		return time.NewTimer(time.Hour)
	}
	t.Cleanup(r.close)
	return r
}

// elapse runs the timers started so far.
func (r *cardRig) elapse() {
	due := r.due
	r.due = nil
	for _, fn := range due {
		fn()
	}
}

// screen returns what the card draws in a window of the given size
// filled with dots.
func (r *cardRig) screen(width, height int) string {
	w := term.NewStringWriter(width, height)
	for y := range height {
		for x := range width {
			w.SetCell(term.Coordinates{X: x, Y: y}, term.NewCell('.', 1, term.Attributes{}))
		}
	}
	r.draw(w, image.Rect(0, 0, width, height))
	_ = w.Flush()
	return w.String()
}

func TestLoadingCardDraws(t *testing.T) {
	cat := []string{"/\\_/\\\n(o.o)", "/\\_/\\\n(-.-)"}
	tests := []struct {
		name          string
		frames        []string
		msg           string
		elapsed       time.Duration
		width, height int
		want          []string
	}{
		{
			name: "a spinner before the message", frames: []string{"a", "b", "c"}, msg: "Reading…",
			width: 20, height: 5,
			want: []string{
				"....................",
				"..┌──────────────┐..",
				"..│  a Reading…  │..",
				"..└──────────────┘..",
				"....................",
			},
		},
		{
			name: "the next frame", frames: []string{"a", "b", "c"}, msg: "Reading…", elapsed: 100 * time.Millisecond,
			width: 16, height: 3,
			want: []string{
				"┌──────────────┐",
				"│  b Reading…  │",
				"└──────────────┘",
			},
		},
		{
			name: "the first frame after the last", frames: []string{"a", "b", "c"}, msg: "Reading…", elapsed: 300 * time.Millisecond,
			width: 16, height: 3,
			want: []string{
				"┌──────────────┐",
				"│  a Reading…  │",
				"└──────────────┘",
			},
		},
		{
			name: "frames of several lines over the message", frames: cat, msg: "Reading…", elapsed: 100 * time.Millisecond,
			width: 14, height: 5,
			want: []string{
				"┌────────────┐",
				"│   /\\_/\\    │",
				"│   (-.-)    │",
				"│  Reading…  │",
				"└────────────┘",
			},
		},
		{
			name: "a message narrower than its frames", frames: cat, msg: "Hi",
			width: 11, height: 5,
			want: []string{
				"┌─────────┐",
				"│  /\\_/\\  │",
				"│  (o.o)  │",
				"│   Hi    │",
				"└─────────┘",
			},
		},
		{
			name: "no frames", msg: "Reading…",
			width: 14, height: 3,
			want: []string{
				"┌────────────┐",
				"│  Reading…  │",
				"└────────────┘",
			},
		},
		{
			name: "a message wider than the window", frames: []string{"a"}, msg: "Looking up a pull request…",
			width: 18, height: 3,
			want: []string{
				"┌────────────────┐",
				"│  a Looking u…  │",
				"└────────────────┘",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newCardRig(t, loadingCardConfig{
				enabled: true, frames: tt.frames, effect: handler.TabEffect{FPS: 10},
			})
			r.start(tt.msg)
			r.elapse()
			r.clock = r.clock.Add(tt.elapsed)
			assert.Equal(t, strings.Join(tt.want, "\n"), r.screen(tt.width, tt.height))
		})
	}
}

func TestLoadingCardFitsAnySize(t *testing.T) {
	r := newCardRig(t, loadingCardConfig{enabled: true, frames: []string{"⠋", "a\nb"}})
	r.start("Reading the changes…")
	r.elapse()
	for width := range 32 {
		for height := range 8 {
			assert.NotPanics(t, func() { r.screen(width, height) }, "%dx%d", width, height)
		}
	}
}

func TestLoadingCardShowsWhatLoads(t *testing.T) {
	// message returns what r shows, empty while it is hidden.
	message := func(r *cardRig) string {
		if r.content == nil {
			return ""
		}
		return r.content.msg
	}
	tests := []struct {
		name string
		off  bool
		do   func(r *cardRig)
		want string
	}{
		{name: "nothing", do: func(r *cardRig) { r.elapse() }},
		{name: "not before it is due", do: func(r *cardRig) { r.start("one") }},
		{name: "once it is due", do: func(r *cardRig) { r.start("one"); r.elapse() }, want: "one"},
		{name: "nothing when it is off", off: true, do: func(r *cardRig) { r.start("one"); r.elapse() }},
		{
			name: "nothing for what loaded before it was due",
			do:   func(r *cardRig) { r.start("one").done(); r.elapse() },
		},
		{
			name: "nothing due from what loaded before",
			do: func(r *cardRig) {
				r.start("one").done()
				due := r.due
				r.due = nil
				r.start("two")
				due[0]()
			},
		},
		{name: "nothing once it loaded", do: func(r *cardRig) { l := r.start("one"); r.elapse(); l.done() }},
		{
			name: "the message of then",
			do:   func(r *cardRig) { l := r.start("one"); l.setMessage("two"); r.elapse() },
			want: "two",
		},
		{
			name: "a message set later",
			do:   func(r *cardRig) { l := r.start("one"); r.elapse(); l.setMessage("two") },
			want: "two",
		},
		{
			name: "the last that started",
			do:   func(r *cardRig) { r.start("one"); r.elapse(); r.start("two") },
			want: "two",
		},
		{
			name: "what still loads, without a pause",
			do:   func(r *cardRig) { r.start("one"); r.elapse(); r.start("two").done() },
			want: "one",
		},
		{
			name: "nothing while the user is asked",
			do:   func(r *cardRig) { l := r.start("one"); r.elapse(); l.setMessage(""); r.elapse() },
		},
		{
			name: "again after the user answered",
			do: func(r *cardRig) {
				l := r.start("one")
				r.elapse()
				l.setMessage("")
				l.setMessage("one")
				r.elapse()
			},
			want: "one",
		},
		{name: "nothing once it closed", do: func(r *cardRig) { r.start("one"); r.close(); r.start("two"); r.elapse() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newCardRig(t, loadingCardConfig{enabled: !tt.off})
			tt.do(r)
			assert.Equal(t, tt.want, message(r))
			assert.Equal(t, tt.want != "", r.anim != nil, "the animation plays only while the card shows")
		})
	}
}

func TestLoadingCardCovers(t *testing.T) {
	r := newCardRig(t, loadingCardConfig{enabled: true})
	l := r.start("Hi")
	r.elapse()
	middle, corner := term.Coordinates{X: 10, Y: 2}, term.Coordinates{}
	assert.False(t, r.covers(middle), "before it is drawn")
	r.screen(20, 5)
	assert.True(t, r.covers(middle))
	assert.False(t, r.covers(corner))
	r.draw(term.NewStringWriter(20, 5), image.Rectangle{})
	assert.False(t, r.covers(middle), "left out")
	r.screen(20, 5)
	l.done()
	assert.False(t, r.covers(middle), "hidden")
}

func TestLoadingCardPlaysItsEffect(t *testing.T) {
	kage := (&kageAnimation{program: revealProgram(t), uniforms: gshader.Uniforms{}}).shader()
	tests := []struct {
		name   string
		effect handler.TabEffect
		device bool
		// wantPlayed is whether the effect colors the card's cells.
		wantPlayed bool
	}{
		{name: "a cell shader", effect: handler.TabEffect{Shader: "blaze"}, wantPlayed: true},
		{name: "a Kage shader", effect: handler.TabEffect{Shader: "blaze", Kage: kage, Loop: 2 * time.Second}, device: true},
		{name: "its fallback where it cannot run", effect: handler.TabEffect{Shader: "blaze", Kage: kage}, wantPlayed: true},
		{name: "no fallback", effect: handler.TabEffect{Kage: kage}},
		{name: "none", effect: handler.TabEffect{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newCardRig(t, loadingCardConfig{enabled: true, frames: []string{"a"}, effect: tt.effect})
			r.start("Hi")
			r.elapse()
			if tt.device {
				dev := &gshadertest.Device{}
				w := &gshadertest.Writer{Ctx: dev.Context(context.Background())}
				r.draw(w, image.Rect(0, 0, 20, 5))
				require.Len(t, dev.Calls, 1)
				assert.Equal(t, image.Pt(10, 3), dev.Calls[0].Size, "the card is all the program sees")
				assert.Equal(t, 'a', dev.Calls[0].Src.Cells[1][3].Ch)
				run, ok := dev.Calls[0].Node.(gshader.RunNode)
				require.True(t, ok)
				assert.Equal(t, float32(60), run.Uniforms[gshader.UniformTotal], "a run lasts the loop")
				require.Len(t, w.Images, 1)
				assert.Equal(t, term.Coordinates{X: 5, Y: 1}, w.Images[0].Pos)
				return
			}
			w := term.NewStringWriter(20, 5)
			r.draw(w, image.Rect(0, 0, 20, 5))
			card := w.Cells()[2*20+8]
			assert.Equal(t, 'a', card.Ch)
			assert.Equal(t, tt.wantPlayed, card.Fg != term.ColorDefault)
		})
	}
}

func TestLoadingCardInterruptsToAnimate(t *testing.T) {
	for _, effect := range []string{"shine", ""} {
		t.Run(effect, func(t *testing.T) {
			frames := make(chan struct{}, 1)
			r := newCardRig(t, loadingCardConfig{enabled: true, effect: handler.TabEffect{Shader: effect, FPS: 100}})
			r.interrupter = term.FuncInterrupter(func(ctx context.Context) error {
				select {
				case frames <- struct{}{}:
				default:
				}
				return nil
			})
			r.start("Hi")
			r.elapse()
			select {
			case <-frames:
			case <-time.After(5 * time.Second):
				t.Fatal("the card asked for no frame")
			}
		})
	}
}

func TestExLoadingCard(t *testing.T) {
	const msg = "Reading the changes…"
	shows := func(b testEx) bool {
		w := term.NewStringWriter(40, 12)
		b.Draw(w)
		require.NoError(t, w.Flush())
		return strings.Contains(w.String(), msg)
	}
	newEx := func(t *testing.T) testEx {
		b := newExForTesting(t, texttest.NopEditor())
		t.Cleanup(func() { _ = b.Close() })
		b.Resize(40, 12)
		b.ex.loading.cfg = loadingCardConfig{enabled: true}
		b.ex.loading.start(msg)
		b.ex.loading.show()
		return b
	}
	t.Run("over the windows", func(t *testing.T) {
		assert.True(t, shows(newEx(t)))
	})
	t.Run("not over a prompt", func(t *testing.T) {
		b := newEx(t)
		win := b.comp.Browser().Prompt(browserapi.PromptConfig{Message: "Sure?", Options: []string{"Yes"}}, sdkhandler.NopPromptHandler())
		assert.False(t, shows(b))
		require.NoError(t, win.Close())
		assert.True(t, shows(b))
	})
	t.Run("not over the command prompt", func(t *testing.T) {
		b := newEx(t)
		b.ex.openCommandPrompt()
		assert.False(t, shows(b))
		require.NoError(t, b.ex.cmdWin.Close())
		assert.True(t, shows(b))
	})
	t.Run("not once it closed", func(t *testing.T) {
		b := newEx(t)
		require.NoError(t, b.Close())
		assert.Nil(t, b.ex.loading.anim)
	})
}
