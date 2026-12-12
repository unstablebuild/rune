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
