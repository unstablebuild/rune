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

import "time"

// BlendProgram is the program CrossFade fades with.
var BlendProgram = blendProgram

// UnderProgram is the program Under runs.
var UnderProgram = underProgram

// OutsideProgram is the program Outside runs.
var OutsideProgram = outsideProgram

// SetClock replaces the clock c reads the time from and schedules its
// frames with.
func SetClock(c *Component, now func() time.Time, afterFunc func(time.Duration, func()) func() bool) {
	c.now, c.afterFunc = now, afterFunc
}
