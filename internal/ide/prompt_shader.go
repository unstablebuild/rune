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
	"cmp"
	"image"
	"time"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/browser"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/component/shader/glslshader"
	"unstable.build/rune/internal/component/shader/timeshader"
)

const (
	promptShaderFPS      = 30
	promptShaderDuration = time.Minute
	promptShaderLoop     = 1200 * time.Millisecond
)

type drawFunc func(term.Writer)

func (f drawFunc) Draw(w term.Writer) { f(w) }
func (drawFunc) Resize(int, int)      {}

// newPromptShader returns what plays over the prompt in win, offset from
// the screen's corner, while root draws the screen: cfg's Kage program
// over the prompt alone, with the radar where it cannot run, or the
// radar round the prompt's frame.
func newPromptShader(
	charSet component.FrameCharSet, frameAttr term.Attributes,
	separator tcomponent.SeparatorCharSet,
	win browser.Window, offset term.Coordinates,
	root tui.Component, interrupter term.Interrupter,
	cfg commandPromptShaderConfig,
) animation {
	loop := cmp.Or(cfg.loop, promptShaderLoop)
	radar := func() *shader.Component {
		params := glslshader.DefaultRadarFrameParams(charSet)
		params.Runes = []rune{
			separator.Left, separator.HorizontalLeft,
			separator.HorizontalRight, separator.Right,
		}
		if cfg.colorSet {
			params.Color = cfg.color
		}
		if cfg.angularWidth > 0 {
			params.AngularWidth = cfg.angularWidth
		}
		if cfg.cycles > 0 {
			params.Cycles = cfg.cycles
		}
		inner := glslshader.RadarFrame(params, frameAttr)
		cycles := max(1, int(promptShaderDuration/loop))
		virt := dynamicVirtual(timeshader.Loop(inner, cycles), win, offset)
		return shader.New(
			root, virt, interrupter, promptShaderFPS, promptShaderDuration,
		)
	}
	if cfg.kage == nil {
		return radar()
	}
	gcfg := gshader.Config{
		FPS: promptShaderFPS, Duration: promptShaderDuration,
		Interrupter: interrupter, OnError: cfg.kage.onError,
		Area: func() image.Rectangle {
			r, _ := windowArea(win, offset)
			return r
		},
	}
	if !cfg.noRadar {
		gcfg.Fallback = shader.NewLazy(radar)
	}
	frames := max(1, int(loop*promptShaderFPS/time.Second))
	return gshader.New(root, gshader.Period(cfg.kage.shader(), frames), gcfg)
}

type dynamicVirtualShader struct {
	inner  shader.Shader
	win    browser.Window
	offset term.Coordinates
}

func dynamicVirtual(
	inner shader.Shader, win browser.Window, offset term.Coordinates,
) shader.Shader {
	return &dynamicVirtualShader{inner: inner, win: win, offset: offset}
}

func (s *dynamicVirtualShader) Shade(frame, total int, cells [][]term.Cell) {
	if view, _, ok := s.view(cells); ok {
		s.inner.Shade(frame, total, view)
	}
}

// ShadeImages satisfies shader.ImageShader. It hands inner the images in
// the coordinates of the window's cells, and returns them in the
// screen's.
func (s *dynamicVirtualShader) ShadeImages(
	frame, total int, cells [][]term.Cell, images []term.Image,
) []term.Image {
	view, pos, ok := s.view(cells)
	if !ok {
		return images
	}
	for i := range images {
		images[i] = images[i].Translated(term.Coordinates{X: -pos.X, Y: -pos.Y})
	}
	images = shader.ShadeImages(s.inner, frame, total, view, images)
	for i := range images {
		images[i] = images[i].Translated(pos)
	}
	return images
}

// view returns the cells of the window, and where they start, or false
// if none of them are on the screen.
func (s *dynamicVirtualShader) view(
	cells [][]term.Cell,
) ([][]term.Cell, term.Coordinates, bool) {
	r, ok := windowArea(s.win, s.offset)
	pos := term.Coordinates{X: r.Min.X, Y: r.Min.Y}
	if !ok || pos.X < 0 || pos.Y < 0 || pos.Y >= len(cells) {
		return nil, term.Coordinates{}, false
	}
	maxY := min(r.Max.Y, len(cells))
	view := make([][]term.Cell, 0, maxY-pos.Y)
	for y := pos.Y; y < maxY; y++ {
		row := cells[y]
		if pos.X >= len(row) {
			view = append(view, nil)
			continue
		}
		end := min(r.Max.X, len(row))
		view = append(view, row[pos.X:end])
	}
	return view, pos, true
}

// windowArea returns the cells win covers on the screen, where offset is
// the position of win's window manager on it, reporting false while win
// shows nowhere.
func windowArea(win browser.Window, offset term.Coordinates) (image.Rectangle, bool) {
	if win == nil || win.Closed() {
		return image.Rectangle{}, false
	}
	width, height := win.Width(), win.Height()
	if width <= 0 || height <= 0 {
		return image.Rectangle{}, false
	}
	pos := win.Position()
	pos.X += offset.X
	pos.Y += offset.Y
	return image.Rect(pos.X, pos.Y, pos.X+width, pos.Y+height), true
}
