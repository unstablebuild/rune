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

package imageuri_test

import (
	"context"
	"image"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/imageuri"
)

func TestContextWithAnswers(t *testing.T) {
	navy := term.ColorNavy
	tests := []struct {
		name    string
		answers []imageuri.Answers
		want    imageuri.Answers
	}{
		{name: "none"},
		{
			name:    "one",
			answers: []imageuri.Answers{{Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 9}}},
			want:    imageuri.Answers{Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 9}},
		},
		{
			name: "an inner answer merges over the outer",
			answers: []imageuri.Answers{
				{Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{gshader.UniformInsideColor: navy, gshader.UniformOutsideSides: 1}},
				{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 4}},
			},
			want: imageuri.Answers{Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{
				gshader.UniformInsideColor: navy, gshader.UniformOutsideSides: 4,
			}},
		},
		{
			name: "an inner canvas wins",
			answers: []imageuri.Answers{
				{Canvas: image.Pt(2, 2)},
				{Canvas: image.Pt(3, 1)},
			},
			want: imageuri.Answers{Canvas: image.Pt(3, 1)},
		},
		{
			name: "a canvas without a side is no answer",
			answers: []imageuri.Answers{
				{Canvas: image.Pt(2, 2)},
				{Canvas: image.Pt(0, 5)},
			},
			want: imageuri.Answers{Canvas: image.Pt(2, 2)},
		},
		{
			name: "a picture under the shader stays under it",
			answers: []imageuri.Answers{
				{Backdrop: true},
				{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 4}},
			},
			want: imageuri.Answers{Backdrop: true, Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 4}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			for _, a := range tt.answers {
				ctx = imageuri.ContextWithAnswers(ctx, a)
			}
			assert.Equal(t, tt.want, imageuri.AnswersFromContext(ctx))
		})
	}
}

func TestContextWithAnswersCopiesUniforms(t *testing.T) {
	u := gshader.Uniforms{gshader.UniformOutsideSides: 1}
	ctx := imageuri.ContextWithAnswers(context.Background(), imageuri.Answers{Uniforms: u})
	u[gshader.UniformOutsideSides] = 2
	assert.Equal(t, 1, imageuri.AnswersFromContext(ctx).Uniforms[gshader.UniformOutsideSides])
}

func TestContextWithOnlyAnswers(t *testing.T) {
	navy := term.ColorNavy
	outer := imageuri.ContextWithAnswers(context.Background(), imageuri.Answers{
		Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{gshader.UniformInsideColor: navy},
	})
	tests := []struct {
		name string
		a    imageuri.Answers
	}{
		{name: "in place of the outer", a: imageuri.Answers{Canvas: image.Pt(3, 1), Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 4}}},
		{name: "none in place of the outer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.a, imageuri.AnswersFromContext(imageuri.ContextWithOnlyAnswers(outer, tt.a)))
		})
	}
}

func TestAnswerer(t *testing.T) {
	navy, teal := term.ColorNavy, term.ColorTeal
	sides := imageuri.Answers{Canvas: image.Pt(2, 1), Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 4}}
	inside := func(c term.Color) *imageuri.Answers {
		return &imageuri.Answers{Backdrop: true, Uniforms: gshader.Uniforms{gshader.UniformInsideColor: c}}
	}
	type key struct{}
	// frame returns the context of another frame, which carries outer
	// unless it is nil.
	frame := func(outer *imageuri.Answers) context.Context {
		ctx := context.WithValue(context.Background(), key{}, new(int))
		if outer != nil {
			ctx = imageuri.ContextWithAnswers(ctx, *outer)
		}
		return ctx
	}
	tests := []struct {
		name string
		// frames are the answers the context of each frame carries, in
		// the order contexts are derived from them, nil for none.
		frames []*imageuri.Answers
	}{
		{name: "frames that carry no answers", frames: []*imageuri.Answers{nil, nil}},
		{name: "frames that carry the same", frames: []*imageuri.Answers{inside(navy), inside(navy)}},
		{name: "a frame that carries others", frames: []*imageuri.Answers{inside(navy), inside(teal)}},
		{name: "a frame that carries none after one that did", frames: []*imageuri.Answers{inside(navy), nil}},
		{name: "a frame that carries some after one that did not", frames: []*imageuri.Answers{nil, inside(navy)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := imageuri.Answerer{Answers: sides}
			for i, outer := range tt.frames {
				parent := frame(outer)
				ctx := a.Context(parent)
				assert.Equal(t, imageuri.AnswersFromContext(imageuri.ContextWithAnswers(parent, sides)),
					imageuri.AnswersFromContext(ctx), "frame %d", i)
				assert.Same(t, parent.Value(key{}), ctx.Value(key{}), "frame %d keeps what its context carries", i)
				assert.True(t, ctx == a.Context(parent), "the same context for frame %d again", i)
				assert.Zero(t, testing.AllocsPerRun(5, func() { a.Context(parent) }), "frame %d again", i)
			}

			// The answers stay merged for the frames that carry the same.
			var frames [8]context.Context
			for i := range frames {
				frames[i] = frame(tt.frames[len(tt.frames)-1])
			}
			next := 0
			assert.LessOrEqual(t, testing.AllocsPerRun(len(frames)-1, func() {
				a.Context(frames[next])
				next++
			}), 1.0, "the context alone")
		})
	}
}

func TestAnswererWithoutAnswers(t *testing.T) {
	var a imageuri.Answerer
	ctx := imageuri.ContextWithAnswers(context.Background(), imageuri.Answers{Canvas: image.Pt(2, 2)})
	assert.Equal(t, imageuri.Answers{Canvas: image.Pt(2, 2)}, imageuri.AnswersFromContext(a.Context(ctx)))
	assert.Equal(t, imageuri.Answers{}, imageuri.AnswersFromContext(a.Context(context.Background())))
}
