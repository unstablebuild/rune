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

package gshader

import (
	"image"
	"maps"
)

// Region is a part of what Regions shades, in cells.
type Region struct {
	// Rect is the part inner runs over, as if it were all there was, and
	// whose pixels the run replaces. An empty Rect is skipped.
	Rect image.Rectangle
	// Tab is where the tab the run is for lies, which it reads as the
	// uniform Tab, from the corner of Rect. It may reach past Rect, and
	// an empty Tab is all of Rect.
	Tab image.Rectangle
}

// Regions returns a Shader that runs inner over each Region regions
// returns. regions is called on every frame, so the shaded parts follow
// layout changes. Each Region is shaded from what Regions shades, so where
// Regions overlap the last one shows. The uniform Tab is set over those of
// the RunNode at the root of what inner returns, and a run without one
// there gets none.
func Regions(inner Shader, regions func() []Region) Shader {
	return regionsShader{inner: inner, regions: regions}
}

type regionsShader struct {
	inner   Shader
	regions func() []Region
}

func (s regionsShader) Shade(frame, total int, src Node) Node {
	n := src
	for _, r := range s.regions() {
		if r.Rect.Empty() {
			continue
		}
		tab := r.Tab
		if tab.Empty() {
			tab = r.Rect
		}
		// Cropping src rather than n keeps the tree growing linearly with
		// the rectangles: n is already in the tree once, as Under.
		over := s.inner.Shade(frame, total, Crop(src, r.Rect))
		n = Place(withUniform(over, UniformTab, CellRect(tab.Sub(r.Rect.Min))), n, r.Rect)
	}
	return n
}

// withUniform returns n with the uniform name set to v when n is a
// RunNode, and n as it is otherwise.
func withUniform(n Node, name string, v any) Node {
	run, ok := n.(RunNode)
	if !ok {
		return n
	}
	u := make(Uniforms, len(run.Uniforms)+1)
	maps.Copy(u, run.Uniforms)
	u[name] = v
	run.Uniforms = u
	return run
}
