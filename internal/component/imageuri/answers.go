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

package imageuri

import (
	"context"
	"image"
	"maps"

	"unstable.build/rune/internal/component/gshader"
)

// Answers are what the parent of a shader image tells the shader about
// where it is drawn, through the context of the writer it draws on. A
// parent with nothing to tell gives no answer, and a uniform that no
// parent sets is zero.
type Answers struct {
	// Canvas is the size in cells the shader renders over, which the
	// picture is then placed from in the component's cells with its
	// Style.Fit. A side that is not positive renders over the
	// component's own cells.
	Canvas image.Point
	// Uniforms are values of the shader's uniforms, such as
	// gshader.UniformInsideColor. Those the shader does not declare are
	// ignored.
	Uniforms gshader.Uniforms
	// Backdrop reports that a picture shows under the shader's cells up
	// to the line of the frame whose slot it draws, as a wallpaper does
	// under a tile's frame. A shader above the text that declares
	// gshader.UniformInsideColor then paints nothing inside its line, and
	// the default background fills the outside of the line under the
	// text, as it fills the cells around the frame (see gshader.Outside).
	Backdrop bool
}

type answersKey struct{}

// ContextWithAnswers returns ctx carrying a merged over the answers ctx
// carries already: a's Canvas, unless a side of it is not positive, and
// each of a's Uniforms in place of theirs. The Backdrop of either is
// kept. a.Uniforms may be modified once it returns.
func ContextWithAnswers(ctx context.Context, a Answers) context.Context {
	return context.WithValue(ctx, answersKey{}, mergeAnswers(answersFromContext(ctx), a))
}

// mergeAnswers returns a merged over base, which is nil for none, as
// ContextWithAnswers merges it over the answers of a context. It shares
// no map with either.
func mergeAnswers(base *Answers, a Answers) *Answers {
	merged := &Answers{Canvas: a.Canvas, Backdrop: a.Backdrop}
	if base != nil {
		if !validCanvas(merged.Canvas) {
			merged.Canvas = base.Canvas
		}
		merged.Backdrop = merged.Backdrop || base.Backdrop
	}
	if base != nil && len(base.Uniforms) > 0 || len(a.Uniforms) > 0 {
		merged.Uniforms = make(gshader.Uniforms, len(a.Uniforms))
		if base != nil {
			maps.Copy(merged.Uniforms, base.Uniforms)
		}
		maps.Copy(merged.Uniforms, a.Uniforms)
	}
	return merged
}

// sameAnswers reports whether a and b give the same answers, nil giving
// none.
func sameAnswers(a, b *Answers) bool {
	if a == b {
		return true
	}
	var none Answers
	if a == nil {
		a = &none
	}
	if b == nil {
		b = &none
	}
	return a.Canvas == b.Canvas && a.Backdrop == b.Backdrop && a.Uniforms.Equal(b.Uniforms)
}

// Answerer gives Answers to the shader images drawn in the contexts it
// derives, as ContextWithAnswers does, for a parent that draws every
// frame in a context of its own: Context returns the context it derived
// last for the same parent, and keeps the answers it merged for the next
// parent that carries the same, so that a frame allocates its context
// alone. Answers must not be modified once Context has been called.
type Answerer struct {
	Answers Answers

	parent, ctx context.Context
	// merged are Answers over base, those of the parent they were merged
	// for.
	base, merged *Answers
}

// Context returns parent carrying a's Answers merged over those it
// carries already.
func (a *Answerer) Context(parent context.Context) context.Context {
	if a.ctx != nil && parent == a.parent {
		return a.ctx
	}
	base := answersFromContext(parent)
	if a.merged == nil || !sameAnswers(base, a.base) {
		a.merged = mergeAnswers(base, a.Answers)
	}
	a.base = base
	a.parent, a.ctx = parent, context.WithValue(parent, answersKey{}, a.merged)
	return a.ctx
}

// ContextWithOnlyAnswers returns ctx carrying a in place of the answers ctx
// carries already, for a shader whose answers come from elsewhere, such
// as one an extension draws, which must not take those of where the host
// draws it. a.Uniforms must not be modified once it returns.
func ContextWithOnlyAnswers(ctx context.Context, a Answers) context.Context {
	return context.WithValue(ctx, answersKey{}, &a)
}

// AnswersFromContext returns the answers ctx carries, which are zero
// when it carries none. Their Uniforms must not be modified.
func AnswersFromContext(ctx context.Context) Answers {
	if a := answersFromContext(ctx); a != nil {
		return *a
	}
	return Answers{}
}

// answersFromContext returns the answers ctx carries, nil when it carries
// none. The same derivation returns the same pointer, which tells a
// component drawn over many cells through one context that it need not
// look at them again.
func answersFromContext(ctx context.Context) *Answers {
	if ctx == nil {
		return nil
	}
	a, _ := ctx.Value(answersKey{}).(*Answers)
	return a
}

func validCanvas(p image.Point) bool { return p.X > 0 && p.Y > 0 }
