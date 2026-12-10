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

// underProgram is what imageSrc0 has that imageSrc1, drawn over it, lets
// through.
var underProgram = MustProgram("under.kage", underKage)

// Under returns a Shader of the picture that, with over's drawn over it,
// shows full's, and that is transparent where over's is opaque. It shows
// full's exactly when full's is over's with something drawn under it, as
// a frame's slot that paints the inside of its line is its line over that
// inside: Under is then the inside alone, which can go under the text
// while the line goes over it.
func Under(full, over Shader) Shader {
	return underShader{full: full, over: over}
}

type underShader struct {
	full, over Shader
}

func (s underShader) Shade(frame, total int, src Node) Node {
	return Run(underProgram, nil, s.full.Shade(frame, total, src), s.over.Shade(frame, total, src))
}
