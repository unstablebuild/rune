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
	"time"

	"github.com/stretchr/testify/assert"
	"unstable.build/rune/internal/component/gshader"
)

func TestAnimationAt(t *testing.T) {
	start := time.Unix(100, 0)
	tests := []struct {
		name      string
		loop      bool
		after     time.Duration
		wantFrame int
		wantNext  time.Duration
		wantOver  bool
	}{
		{name: "before it starts", after: -time.Second, wantNext: 100 * time.Millisecond},
		{name: "as it starts", wantNext: 100 * time.Millisecond},
		{name: "within a frame", after: 199 * time.Millisecond, wantFrame: 1, wantNext: 200 * time.Millisecond},
		{name: "the last frame", after: 950 * time.Millisecond, wantFrame: 9, wantNext: time.Second},
		{
			name: "a run that is over stays on it", after: time.Second,
			wantFrame: 9, wantNext: 1100 * time.Millisecond, wantOver: true,
		},
		{
			name: "a loop starts over", loop: true, after: 1250 * time.Millisecond,
			wantFrame: 2, wantNext: 1300 * time.Millisecond,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := gshader.Animation{Start: start, FPS: 10, Total: 10, Loop: tt.loop}
			frame, next, over := a.At(start.Add(tt.after))
			assert.Equal(t, tt.wantFrame, frame)
			assert.Equal(t, start.Add(tt.wantNext), next)
			assert.Equal(t, tt.wantOver, over)
		})
	}
}
