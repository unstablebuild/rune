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

// Package animframe is how what animates asks the event loop for its next
// frame, and how the loop and what it draws tell the draw of such a frame
// from a draw that may show something new.
package animframe

import (
	"bytes"
	"context"

	"github.com/unstablebuild/rune-go-sdk/term"
)

// payload is the payload of the interrupt of an animation frame, which
// the event loop pipes back into the context of the draw.
var payload = []byte("AnimationFrame")

// NewContext returns the context to Interrupt with for the next frame of
// an animation: a draw that shows nothing new but what depends on the
// time. A handler that draws what another process rendered draws the
// frame it has in such a draw, where any other draw has it ask for a new
// one and draw again once it comes.
//
// Code that also runs in extensions can use it: the host takes the
// animation frames that an extension publishes for plain interrupts, as
// the next frame of an extension's animation is one only it renders.
func NewContext(ctx context.Context) context.Context {
	return term.ContextWithPayload(ctx, payload)
}

// FromContext reports whether ctx is the context of an interrupt for an
// animation frame, or of the draw that such interrupts alone asked for.
func FromContext(ctx context.Context) bool {
	p, ok := term.PayloadFromContext(ctx)
	return ok && bytes.Equal(p, payload)
}

// IsEvent reports whether ev is the interrupt an Interrupter publishes
// for a context of NewContext.
func IsEvent(ev term.Event) bool {
	return ev.Type == term.EventInterrupt && ev.UserFunc == nil && bytes.Equal(ev.Raw, payload)
}

type drawKey struct{}

// ContextWithDraw returns ctx for the nth draw of an event loop that
// counts its draws. What took part in a draw and in the one before missed
// none between them, so that it can take an animation frame to show
// nothing new, as it could not after draws that left it out: those may be
// the ones that were asked for on its account.
func ContextWithDraw(ctx context.Context, n uint64) context.Context {
	return context.WithValue(ctx, drawKey{}, n)
}

// DrawFromContext returns the count of the draw that ctx is the context
// of, and false for a draw that no event loop counted.
func DrawFromContext(ctx context.Context) (n uint64, ok bool) {
	n, ok = ctx.Value(drawKey{}).(uint64)
	return n, ok
}

// Interrupter returns an Interrupter that interrupts i for an animation
// frame whatever the context it is interrupted with, for an animation
// that cannot tell where it plays.
func Interrupter(i term.Interrupter) term.Interrupter {
	return term.FuncInterrupter(func(ctx context.Context) error {
		return i.Interrupt(NewContext(ctx))
	})
}
