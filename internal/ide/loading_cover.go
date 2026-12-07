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
	"context"

	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/component/shader"
)

// loadingCover is drawn in place of the screen while the images it shows
// load: the loading-workspace animation over the default background.
type loadingCover struct {
	background coverBackground
	loading    shader.Shader
	anim       *shader.Component
	// shown is set once the cover is drawn, so that it was on screen.
	shown bool
}

// newLoadingCover returns the cover that plays the loading shader of cfg,
// which must have one.
func newLoadingCover(
	interrupter term.Interrupter, defAttr term.Attributes, cfg loadingShaderConfig,
) *loadingCover {
	c := &loadingCover{
		background: coverBackground{defAttr: defAttr},
		loading:    cfg.shader(defAttr),
	}
	duration := cfg.duration
	if duration <= 0 {
		duration = defaultLoadingShaderDuration
	}
	c.anim = shader.New(&c.background, c.loading, interrupter, cfg.fps, duration)
	return c
}

func (c *loadingCover) Resize(width, height int) {
	c.anim.Resize(width, height)
}

func (c *loadingCover) Draw(w term.Writer) {
	c.shown = true
	c.anim.Draw(w)
}

// drawn reports whether the cover was drawn, so that it was on screen.
func (c *loadingCover) drawn() bool {
	return c.shown
}

// snapshot returns the cover as it shows, for the open-workspace
// animation to reveal the screen from, as it does from a workspace that
// loaded.
func (c *loadingCover) snapshot() shader.Snapshot {
	buf := cell.NewBufferWriter(context.Background(), c.background.width, c.background.height)
	c.background.Draw(buf)
	from := shader.Snapshot{Cells: buf.RawCells()}
	if gf, ok := c.loading.(*shader.GrayFadeShader); ok {
		from.Desaturation = gf.Progress()
	}
	return from
}

func (c *loadingCover) Close() error {
	return c.anim.Close()
}

// coverBackground fills its cells with the default background.
type coverBackground struct {
	defAttr       term.Attributes
	width, height int
}

func (b *coverBackground) Resize(width, height int) {
	b.width, b.height = width, height
}

func (b *coverBackground) Draw(w term.Writer) {
	background := term.NewCell(' ', 1, b.defAttr)
	for y := range b.height {
		for x := range b.width {
			w.SetCell(term.Coordinates{X: x, Y: y}, background)
		}
	}
}
