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

// Animation is a Shader played over time: Total frames to a run, FPS of
// them a second, the first at Start.
type Animation struct {
	Shader Shader
	Start  time.Time
	FPS    int
	Total  int
	// Loop repeats the run. Otherwise it stays on its last frame.
	Loop bool
}

// At returns the frame that plays at now, which is the first until Start,
// when the next one is due and whether a run that does not loop is over.
func (a Animation) At(now time.Time) (frame int, next time.Time, over bool) {
	fps := float64(a.FPS)
	played := int(max(0, now.Sub(a.Start)).Seconds() * fps)
	next = a.Start.Add(time.Duration(float64(played+1) * float64(time.Second) / fps))
	switch {
	case a.Loop:
		frame = played % a.Total
	case played >= a.Total:
		frame, over = a.Total-1, true
	default:
		frame = played
	}
	return frame, next, over
}
