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

package animframe

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
)

func TestFrame(t *testing.T) {
	frame := NewContext(context.Background())
	payload, _ := term.PayloadFromContext(frame)
	tests := []struct {
		name      string
		ctx       context.Context
		ev        term.Event
		want      bool
		wantEvent bool
	}{
		{
			name: "the interrupt of an animation frame and the draw it asks for",
			ctx:  frame, ev: term.Event{Type: term.EventInterrupt, Raw: payload, Context: frame},
			want: true, wantEvent: true,
		},
		{
			name: "a plain interrupt",
			ctx:  context.Background(), ev: term.Event{Type: term.EventInterrupt},
		},
		{
			name: "the draw of a tick",
			ctx:  tui.ContextWithIteration(context.Background(), 7),
			ev:   term.Event{Type: term.EventInterrupt, Raw: []byte("7")},
		},
		{
			name: "another payload",
			ctx:  term.ContextWithPayload(context.Background(), []byte("AsyncClient:0x1")),
			ev:   term.Event{Type: term.EventInterrupt, Raw: []byte("AsyncClient:0x1")},
		},
		{
			name: "an event that is no interrupt",
			ctx:  frame, ev: term.Event{Type: term.EventKey, Raw: payload},
			want: true,
		},
		{
			name: "an interrupt that runs a function",
			ctx:  frame, ev: term.Event{Type: term.EventInterrupt, Raw: payload, UserFunc: func() {}},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, FromContext(tt.ctx))
			assert.Equal(t, tt.wantEvent, IsEvent(tt.ev))
		})
	}
	_, isTick := tui.IterationFromContext(frame)
	assert.False(t, isTick, "an animation frame is the draw of no tick")
}

func TestDrawFromContext(t *testing.T) {
	tests := []struct {
		name   string
		ctx    context.Context
		want   uint64
		wantOK bool
	}{
		{name: "a draw that is not counted", ctx: NewContext(context.Background())},
		{
			name: "a counted draw",
			ctx:  ContextWithDraw(context.Background(), 7),
			want: 7, wantOK: true,
		},
		{
			name: "the counted draw of an animation frame",
			ctx:  ContextWithDraw(NewContext(context.Background()), 8),
			want: 8, wantOK: true,
		},
		{
			name: "a draw counted again",
			ctx:  ContextWithDraw(ContextWithDraw(context.Background(), 7), 9),
			want: 9, wantOK: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := DrawFromContext(tt.ctx)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
	assert.True(t, FromContext(ContextWithDraw(NewContext(context.Background()), 8)),
		"counting a draw leaves it the draw of an animation frame")
}

func TestInterrupter(t *testing.T) {
	type key struct{}
	failed := errors.New("failed")
	tests := []struct {
		name string
		ctx  context.Context
		err  error
	}{
		{name: "a plain context", ctx: context.Background()},
		{name: "a context with values", ctx: context.WithValue(context.Background(), key{}, "kept")},
		{name: "a context of an animation frame", ctx: NewContext(context.Background())},
		{name: "an interrupter that fails", ctx: context.Background(), err: failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []context.Context
			i := Interrupter(term.FuncInterrupter(func(ctx context.Context) error {
				got = append(got, ctx)
				return tt.err
			}))

			assert.Equal(t, tt.err, i.Interrupt(tt.ctx))

			require.Len(t, got, 1)
			assert.True(t, FromContext(got[0]))
			assert.Equal(t, tt.ctx.Value(key{}), got[0].Value(key{}))
		})
	}
}
