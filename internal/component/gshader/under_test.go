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

package gshader_test

import (
	"testing"

	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
)

func TestUnder(t *testing.T) {
	full, over := timed("full"), timed("over")
	src := gshader.Source()
	gshadertest.AssertEqual(t,
		gshader.Run(gshader.UnderProgram, nil, full.Shade(3, 10, src), over.Shade(3, 10, src)),
		gshader.Under(full, over).Shade(3, 10, src), "both at the frame it shades")
}

func TestOutside(t *testing.T) {
	full, over := timed("full"), timed("over")
	src := gshader.Source()
	gshadertest.AssertEqual(t,
		gshader.Run(gshader.OutsideProgram, nil, full.Shade(3, 10, src), over.Shade(3, 10, src)),
		gshader.Outside(full, over).Shade(3, 10, src), "both at the frame it shades")
}
