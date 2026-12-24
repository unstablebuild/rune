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

import _ "embed"

//go:embed under.kage
var underKage []byte

//go:embed outside.kage
var outsideKage []byte

// underProgram is what imageSrc0 has that imageSrc1, drawn over it, lets
// through.
var underProgram = MustProgram("under.kage", underKage)

// outsideProgram is the coverage of what underProgram leaves clear, in
// every channel.
var outsideProgram = MustProgram("outside.kage", outsideKage)

// Under returns a Shader of the picture that, with over's drawn over it,
// shows full's, and that is transparent where over's is opaque. It shows
// full's exactly when full's is over's with something drawn under it, as
// a frame's slot that paints the inside of its line is its line over that
// inside: Under is then the inside alone, which can go under the text
// while the line goes over it.
func Under(full, over Shader) Shader {
	return splitShader{program: underProgram, full: full, over: over}
}

// Outside returns a Shader of the coverage of what Under(full, over)
// leaves clear, opaque where over's picture is, as a mask: opaque white
// at that coverage, for a term.Image fill to paint its colour with. With
// full a frame's slot that paints the inside of its line opaque, and over
// its line alone, the mask is the outside of the line and the line
// itself, so that a picture under the slot shows only inside the line.
func Outside(full, over Shader) Shader {
	return splitShader{program: outsideProgram, full: full, over: over}
}

// splitShader runs program over the pictures of full and over.
type splitShader struct {
	program    *Program
	full, over Shader
}

func (s splitShader) Shade(frame, total int, src Node) Node {
	return Run(s.program, nil, s.full.Shade(frame, total, src), s.over.Shade(frame, total, src))
}
