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

package ide

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/component/comptest"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/shader"
)

// markShader marks every cell it shades with ch.
type markShader struct{ ch rune }

func (s markShader) Shade(_, _ int, in [][]term.Cell) {
	for _, row := range in {
		for x := range row {
			row[x] = term.NewCell(s.ch, 1, row[x].Attributes())
		}
	}
}

func TestLoadingCover(t *testing.T) {
	defAttr := term.Attributes{Fg: term.ColorWhite, Bg: term.ColorNavy}
	tests := []struct {
		name    string
		loading func(term.Attributes) shader.Shader
		want    string
	}{
		{
			name:    "plays the loading animation over the background",
			loading: func(term.Attributes) shader.Shader { return markShader{ch: 'L'} },
			want: `
LLLLL
LLLLL
LLLLL`,
		},
		{
			name:    "a loading animation that shades nothing shows the background",
			loading: func(term.Attributes) shader.Shader { return shader.Nop() },
			want: `
     
     
     `,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newLoadingCover(term.NopInterrupter(), defAttr,
				loadingShaderConfig{shader: tt.loading, fps: 1, duration: time.Minute})
			t.Cleanup(func() { assert.NoError(t, c.Close()) })
			assert.False(t, c.drawn())
			comptest.TestComponent(t, c, term.NewStringWriter(5, 3), []comptest.TestCase{
				{Action: func() { c.Resize(5, 3) }, Expected: tt.want},
			})
			assert.True(t, c.drawn())
		})
	}
}

func TestLoadingCoverSnapshot(t *testing.T) {
	const width, height = 4, 2
	defAttr := term.Attributes{Fg: term.ColorWhite, Bg: term.ColorNavy}
	var fade *shader.GrayFadeShader
	c := newLoadingCover(term.NopInterrupter(), defAttr, loadingShaderConfig{
		shader: func(attr term.Attributes) shader.Shader {
			params := shader.DefaultGrayFadeParams()
			params.FadeFrames = 1000
			fade = shader.GrayFade(params, attr)
			return fade
		},
		fps: 100, duration: time.Minute,
	})
	t.Cleanup(func() { assert.NoError(t, c.Close()) })
	c.Resize(width, height)
	require.Eventually(t, func() bool {
		c.Draw(term.NewStringWriter(width, height))
		return fade.Progress() > 0
	}, 5*time.Second, 10*time.Millisecond, "the gray fade advances")

	from := c.snapshot()
	assert.Equal(t, fade.Progress(), from.Desaturation,
		"the reveal starts from the gray the fade reached")
	require.Len(t, from.Cells, height)
	for y, row := range from.Cells {
		require.Len(t, row, width)
		for x, got := range row {
			assert.Equal(t, ' ', got.Ch, "cell %d,%d", x, y)
			assert.Equal(t, defAttr.Bg, got.Attributes().Bg, "cell %d,%d", x, y)
		}
	}
}
