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
	merged := &Answers{Canvas: a.Canvas, Backdrop: a.Backdrop}
	parent := answersFromContext(ctx)
	if parent != nil {
		if !validCanvas(merged.Canvas) {
			merged.Canvas = parent.Canvas
		}
		merged.Backdrop = merged.Backdrop || parent.Backdrop
	}
	if parent != nil && len(parent.Uniforms) > 0 || len(a.Uniforms) > 0 {
		merged.Uniforms = make(gshader.Uniforms, len(a.Uniforms))
		if parent != nil {
			maps.Copy(merged.Uniforms, parent.Uniforms)
		}
		maps.Copy(merged.Uniforms, a.Uniforms)
	}
	return context.WithValue(ctx, answersKey{}, merged)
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
