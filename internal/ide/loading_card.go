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
	"cmp"
	"image"
	"slices"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/term/graphemecluster"
	"github.com/unstablebuild/rune-go-sdk/tui"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/component/shader/shaderloop"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/handler"
)

// loadingCardDelay is how long something loads before the card shows it,
// so that what is quick to load doesn't flash one.
const loadingCardDelay = 200 * time.Millisecond

// loadingCardConfig is the animation of a loadingCard.
type loadingCardConfig struct {
	enabled bool
	// frames are the frames of the ASCII animation next to the message,
	// of a line or more each, which play over and over at effect.FPS.
	// None shows the message alone.
	frames []string
	// effect plays over the card. Its Outset is not used.
	effect handler.TabEffect
}

// loadingCardStyle is how the card is drawn.
type loadingCardStyle struct {
	// frame is nil for a card without one.
	frame *component.FrameCharSet
	// graphics draws the images frame names. It is nil when it names
	// none.
	graphics *tcomponent.FrameGraphics
	// attr are the attributes of what the frame, drawn with frameAttr,
	// holds.
	frameAttr, attr term.Attributes
	// defAttr resolves term.ColorDefault for the effect.
	defAttr term.Attributes
}

// loadingCard shows over the middle of a workspace what the workspace
// waits for, with an animation. It is drawn over the windows rather than
// in one of them, so that it takes neither the focus nor any input and
// the user can go on working. Its methods run on the UI goroutine.
type loadingCard struct {
	cfg         loadingCardConfig
	style       func() loadingCardStyle
	interrupter term.Interrupter
	sched       func(func()) bool
	afterFunc   func(time.Duration, func()) *time.Timer
	now         func() time.Time

	loads []*loading
	// timer shows the card once it is due. It is nil once it did and
	// while nothing loads.
	timer *time.Timer
	// anim plays over content. Both are nil while the card is hidden.
	anim    animation
	content *loadingContent
	// rect is where the card was drawn last.
	rect   image.Rectangle
	closed bool
}

func newLoadingCard(
	style func() loadingCardStyle, interrupter term.Interrupter, sched func(func()) bool,
) *loadingCard {
	return &loadingCard{
		style: style, interrupter: interrupter, sched: sched,
		afterFunc: time.AfterFunc, now: time.Now,
	}
}

// loading is something a workspace waits for.
type loading struct {
	card *loadingCard
	msg  string
}

// start shows that msg loads until the loading it returns is done. The
// card shows the last one started of those that load.
func (c *loadingCard) start(msg string) *loading {
	l := &loading{card: c, msg: msg}
	c.loads = append(c.loads, l)
	c.sync()
	return l
}

// setMessage replaces the message of l. While it is empty, l is not
// shown, as while it waits for the user.
func (l *loading) setMessage(msg string) {
	l.msg = msg
	l.card.sync()
}

func (l *loading) done() {
	c := l.card
	c.loads = slices.DeleteFunc(c.loads, func(o *loading) bool { return o == l })
	c.sync()
}

// message returns what the card is to show, empty for nothing.
func (c *loadingCard) message() string {
	if c.closed || !c.cfg.enabled {
		return ""
	}
	for _, l := range slices.Backward(c.loads) {
		if l.msg != "" {
			return l.msg
		}
	}
	return ""
}

func (c *loadingCard) sync() {
	msg := c.message()
	switch {
	case msg == "":
		c.hide()
	case c.content != nil:
		c.content.setMessage(msg)
	case c.timer == nil:
		var timer *time.Timer
		timer = c.afterFunc(loadingCardDelay, func() {
			debug.CapturePanicReport(func() {
				c.sched(func() {
					if c.timer == timer {
						c.show()
					}
				})
			})
		})
		c.timer = timer
	}
}

func (c *loadingCard) show() {
	c.timer = nil
	style := c.style()
	c.content = newLoadingContent(c.cfg, style, c.now)
	c.content.setMessage(c.message())
	c.anim = playEffect(c.cfg.effect, c.content, style.defAttr, c.interrupter)
}

// playEffect returns what plays e over root, a loop at a time, until it is
// closed, with defAttr resolving term.ColorDefault: Kage where it can run,
// and the effect e.Shader names in its place. Without either, root still
// redraws at e.FPS, as the ASCII animation of a loadingContent needs.
func playEffect(
	e handler.TabEffect, root tui.Component, defAttr term.Attributes, interrupter term.Interrupter,
) animation {
	fps, loop := cmp.Or(e.FPS, shaderloop.DefaultFPS), cmp.Or(e.Loop, shaderloop.DefaultLoop)
	cells := func() *shader.Component {
		inner, ok := shaderloop.New(e.Shader, defAttr, e.Params, loop)
		if !ok {
			inner = shader.Nop()
		}
		return shader.New(root, inner, interrupter, fps, shaderloop.Duration)
	}
	if e.Kage == nil {
		return cells()
	}
	frames := max(1, int(loop*time.Duration(fps)/time.Second))
	return gshader.New(root, gshader.Period(e.Kage, frames), gshader.Config{
		FPS: fps, Duration: shaderloop.Duration, Interrupter: interrupter,
		OnError: e.OnError, Fallback: shader.NewLazy(cells),
	})
}

func (c *loadingCard) hide() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if c.anim != nil {
		_ = c.anim.Close()
	}
	c.anim, c.content, c.rect = nil, nil, image.Rectangle{}
}

// draw draws the card, if it shows, in the middle of area of w. An empty
// area leaves it out.
func (c *loadingCard) draw(w term.Writer, area image.Rectangle) {
	if c.anim == nil || area.Empty() {
		c.rect = image.Rectangle{}
		return
	}
	width, height := c.content.Dimensions()
	width, height = min(width, area.Dx()), min(height, area.Dy())
	pos := area.Min.Add(image.Pt((area.Dx()-width)/2, (area.Dy()-height)/2))
	rect := image.Rect(0, 0, width, height).Add(pos)
	if rect.Size() != c.rect.Size() {
		c.anim.Resize(rect.Dx(), rect.Dy())
	}
	c.rect = rect
	c.anim.Draw(&component.VirtualWriter{
		Writer: w, Offset: term.Coordinates{X: pos.X, Y: pos.Y}, Width: width, Height: height,
	})
}

// covers reports whether the card was last drawn over pos.
func (c *loadingCard) covers(pos term.Coordinates) bool {
	return image.Pt(pos.X, pos.Y).In(c.rect)
}

func (c *loadingCard) close() {
	c.closed = true
	c.hide()
}

// loadingPadding is how many blank cells lie on either side of what a
// loadingContent shows.
const loadingPadding = 2

// loadingContent is what a loadingCard shows: a message, after the frame
// its ASCII animation is at, or under it when the frames are taller than
// a line.
type loadingContent struct {
	style      loadingCardStyle
	frames     []component.String
	fps        int
	artW, artH int
	msg        string
	now        func() time.Time
	started    time.Time

	width, height int
}

func newLoadingContent(cfg loadingCardConfig, style loadingCardStyle, now func() time.Time) *loadingContent {
	c := &loadingContent{
		style: style, fps: cmp.Or(cfg.effect.FPS, shaderloop.DefaultFPS), now: now, started: now(),
	}
	for _, f := range cfg.frames {
		s := component.NewStringWithConfig(strings.Trim(f, "\n"), component.StringConfig{Attributes: style.attr})
		w, h := s.Dimensions()
		c.artW, c.artH = max(c.artW, w), max(c.artH, h)
		c.frames = append(c.frames, s)
	}
	for _, f := range c.frames {
		f.Resize(c.artW, c.artH)
	}
	return c
}

func (c *loadingContent) setMessage(msg string) { c.msg = msg }

// border returns how many cells the frame takes on each side.
func (c *loadingContent) border() int {
	if c.style.frame == nil {
		return 0
	}
	return 1
}

// Dimensions returns the size the content takes in full.
func (c *loadingContent) Dimensions() (width, height int) {
	msg := graphemecluster.StringWidth(c.msg)
	switch {
	case c.artW == 0:
		width, height = msg, 1
	case c.artH == 1:
		width, height = c.artW+1+msg, 1
	default:
		width, height = max(c.artW, msg), c.artH+1
	}
	return width + 2*(loadingPadding+c.border()), height + 2*c.border()
}

// Resize satisfies tui.Component.
func (c *loadingContent) Resize(width, height int) {
	c.width, c.height = width, height
}

// Draw satisfies tui.Component.
func (c *loadingContent) Draw(w term.Writer) {
	blank := term.NewCell(' ', 1, c.style.attr)
	for y := range c.height {
		for x := range c.width {
			w.SetCell(term.Coordinates{X: x, Y: y}, blank)
		}
	}
	c.drawFrame(w)
	inside := image.Rect(0, 0, c.width, c.height).Inset(c.border())
	inside.Min.X += loadingPadding
	inside.Max.X -= loadingPadding
	if inside.Dx() <= 0 || inside.Dy() <= 0 {
		return
	}
	at := func(x, y int) term.Writer {
		return &component.VirtualWriter{
			Writer: w, Offset: term.Coordinates{X: x, Y: y},
			Width: max(0, inside.Max.X-x), Height: max(0, inside.Max.Y-y),
		}
	}
	msg := inside.Min
	switch {
	case len(c.frames) == 0:
	case c.artH == 1:
		c.frame().Draw(at(msg.X, msg.Y))
		msg.X += c.artW + 1
	default:
		c.frame().Draw(at(msg.X+max(0, inside.Dx()-c.artW)/2, msg.Y))
		msg.X += max(0, inside.Dx()-graphemecluster.StringWidth(c.msg)) / 2
		msg.Y = inside.Max.Y - 1
	}
	room := inside.Max.X - msg.X
	text := component.NewStringWithConfig(shortened(c.msg, room), component.StringConfig{Attributes: c.style.attr})
	text.Resize(room, 1)
	text.Draw(at(msg.X, msg.Y))
}

// frame returns the frame the animation is at.
func (c *loadingContent) frame() component.String {
	n := int(c.now().Sub(c.started) * time.Duration(c.fps) / time.Second)
	return c.frames[max(0, n)%len(c.frames)]
}

func (c *loadingContent) drawFrame(w term.Writer) {
	if c.style.frame == nil || c.width < 3 || c.height < 3 {
		return
	}
	component.DrawFrame(w, *c.style.frame, c.style.frameAttr, c.width-1, c.height-1)
	if c.style.graphics != nil {
		c.style.graphics.Draw(w, &component.Frame{
			FrameCharSet: *c.style.frame, Attributes: c.style.frameAttr,
		}, c.width, c.height)
	}
}

// shortened returns s cut to width cells, ending in an ellipsis when it
// is cut.
func shortened(s string, width int) string {
	if graphemecluster.StringWidth(s) <= width {
		return s
	}
	if width <= 0 {
		return ""
	}
	var b strings.Builder
	left, state := width-1, -1
	for len(s) > 0 {
		cluster, rest, w, next := graphemecluster.StepString(s, state)
		if left -= int(w); left < 0 {
			break
		}
		b.WriteString(cluster)
		s, state = rest, next
	}
	return b.String() + "…"
}
