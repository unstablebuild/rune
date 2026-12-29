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

package kageshader_test

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/kageshader"
	"unstable.build/rune/internal/term/gui/shaderdevice/shaderdevicetest"
)

var filters = []struct {
	name string
	sh   gshader.Shader
}{
	{name: "desaturate", sh: kageshader.Desaturate(kageshader.DefaultDesaturateParams())},
	{name: "vignette", sh: kageshader.Vignette(kageshader.DefaultVignetteParams())},
	{name: "scanlines", sh: kageshader.Scanlines(kageshader.ScanlinesParams{Strength: 0.25, Spacing: 3, Speed: 2})},
	{name: "shine", sh: kageshader.Shine(kageshader.DefaultShineParams())},
	{name: "water", sh: gshader.FromProgram(kageshader.WaterProgram(), nil)},
	{name: "warp", sh: gshader.FromProgram(kageshader.WarpProgram(), nil)},
}

func TestWarpLeavesInkStill(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	sh := gshader.FromProgram(kageshader.WarpProgram(), nil)
	black, white := color.RGBA{A: 255}, color.RGBA{255, 255, 255, 255}
	for _, tc := range []struct {
		name   string
		bg, fg color.RGBA
	}{
		{"dark", black, white},
		{"light", white, black},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := shaderdevicetest.New(t)
			h.Theme.Background, h.Theme.Foreground = tc.bg, tc.fg
			cells := make([][]term.Cell, 40)
			for y := range cells {
				cells[y] = make([]term.Cell, 36)
				cells[y][12].Bg = term.NewRGBColor(int32(tc.fg.R), int32(tc.fg.G), int32(tc.fg.B))
			}
			a, err := h.RenderOver(sh, 0, 120, cells)
			require.NoError(t, err)
			b, err := h.RenderOver(sh, 1, 120, cells)
			require.NoError(t, err)
			ink := h.PixelSize.Pixels(image.Rect(12, 0, 13, len(cells)))
			var moving int
			for y := range a.Rect.Dy() {
				for x := range a.Rect.Dx() {
					first, next := a.RGBAAt(x, y), b.RGBAAt(x, y)
					if image.Pt(x, y).In(ink) {
						assertNear(t, tc.fg, first)
						assertNear(t, tc.fg, next)
					} else if max(first.B, next.B)-min(first.B, next.B) > 8 {
						moving++
					}
				}
			}
			assert.Positive(t, moving)
			assert.Less(t, moving, a.Rect.Dx()*a.Rect.Dy()/4)
		})
	}
}

func TestArrival(t *testing.T) {
	h := shaderdevicetest.New(t)
	h.PixelSize.Width, h.PixelSize.Height = 10.5, 19.5
	size := image.Pt(25, 9)
	bounds := h.PixelSize.Pixels(image.Rectangle{Max: size})
	live := image.NewRGBA(bounds)
	bg := color.RGBA{12, 24, 35, 185}
	fg := color.RGBA{222, 147, 84, 240}
	draw.Draw(live, bounds, image.NewUniform(bg), image.Point{}, draw.Src)
	center := func(x, y int) image.Point {
		r := h.PixelSize.Pixels(image.Rect(x, y, x+1, y+1))
		return r.Min.Add(r.Max).Div(2)
	}
	middle, corner, light := center(12, 4), center(0, 0), center(24, 8)
	panel := h.PixelSize.Pixels(image.Rect(20, 6, 25, 9))
	draw.Draw(live, panel, image.White, image.Point{}, draw.Src)
	for _, p := range []image.Point{middle, corner, light} {
		// An off-centre stroke makes the point distinguishable from the glyph.
		stroke := image.Rect(-4, -5, -2, 6).Add(p)
		draw.Draw(live, stroke, image.NewUniform(fg), image.Point{}, draw.Src)
	}
	warp := gshader.Generator(kageshader.WarpProgram(), nil, gshader.Solid(term.ColorBlack))
	frozen, err := h.Render(warp, 53, 120, size)
	require.NoError(t, err)
	sh := gshader.Generator(kageshader.ArrivalProgram(), nil,
		gshader.Picture(live, term.NewImageID(), 1, term.ImageFitFill),
		gshader.Picture(frozen, term.NewImageID(), 1, term.ImageFitFill))
	frame := func(n int) *image.RGBA {
		img, err := h.Render(sh, n, 24, size)
		require.NoError(t, err)
		return img
	}
	first, points, wave, end := frame(0), frame(7), frame(15), frame(23)
	if !shaderdevicetest.GPU() {
		return
	}
	assert.True(t, bytes.Equal(frozen.Pix, first.Pix), "must start exactly on the pending frame")
	assert.True(t, bytes.Equal(live.Pix, end.Pix), "must finish on the unmodified pane")
	assert.Greater(t, points.RGBAAt(middle.X, middle.Y).B, uint8(90))
	assertNear(t, fg, wave.RGBAAt(middle.X-3, middle.Y))
	assert.Greater(t, wave.RGBAAt(corner.X, corner.Y).B, uint8(90))
	assert.InDelta(t, bg.A, wave.RGBAAt(corner.X, corner.Y-7).A, 2, "no opaque box behind a star")
	assertNear(t, bg, wave.RGBAAt(corner.X+11, corner.Y))
	point := wave.RGBAAt(light.X, light.Y)
	assert.Less(t, min(point.R, point.G, point.B), uint8(220), "a point on a white panel")
}

func TestWaterGlintsMoveAcrossOpenWater(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	sh := gshader.FromProgram(kageshader.WaterProgram(), nil)
	cells := make([][]term.Cell, 48)
	for i := range cells {
		cells[i] = make([]term.Cell, 128)
	}
	// A bright rim alone doesn't light the surface.
	var last *image.RGBA
	for _, frame := range []int{0, 240, 480} {
		img, err := h.RenderOver(sh, frame, 720, cells)
		require.NoError(t, err)
		interior := img.Rect.Inset(16)
		var bright, moved int
		for y := interior.Min.Y; y < interior.Max.Y; y++ {
			for x := interior.Min.X; x < interior.Max.X; x++ {
				if img.RGBAAt(x, y).R > 90 {
					bright++
					if last != nil && last.RGBAAt(x, y).R < 45 {
						moved++
					}
				}
			}
		}
		assert.Greater(t, bright, 8, "no highlights at frame %d", frame)
		assert.Less(t, bright, interior.Dx()*interior.Dy()/40, "too much glare at frame %d", frame)
		if last != nil {
			assert.Greater(t, moved, bright/2, "highlights repeated after eight seconds")
		}
		last = img
	}
}

func TestWaterDoesNotOutlineThePane(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	sh := gshader.FromProgram(kageshader.WaterProgram(), nil)
	cells := make([][]term.Cell, 48)
	for i := range cells {
		cells[i] = make([]term.Cell, 128)
	}
	for _, frame := range []int{0, 240, 480} {
		img, err := h.RenderOver(sh, frame, 720, cells)
		require.NoError(t, err)
		// A glint can cross any edge, but the first few pixels shouldn't
		// be brighter than the nearby water along most of the perimeter.
		var lit, total int
		check := func(x, y, dx, dy int) {
			var peak uint8
			for i := range 4 {
				peak = max(peak, img.RGBAAt(x+i*dx, y+i*dy).R)
			}
			if int(peak)-int(img.RGBAAt(x+10*dx, y+10*dy).R) > 12 {
				lit++
			}
			total++
		}
		for x := range img.Rect.Dx() {
			check(x, 0, 0, 1)
			check(x, img.Rect.Dy()-1, 0, -1)
		}
		for y := range img.Rect.Dy() {
			check(0, y, 1, 0)
			check(img.Rect.Dx()-1, y, -1, 0)
		}
		assert.Less(t, lit, total/2, "frame %d has a bright outline", frame)
	}
}

func TestWaterRefractsTheMessage(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	black, white := color.RGBA{A: 255}, color.RGBA{255, 255, 255, 255}
	sh := gshader.FromProgram(kageshader.WaterProgram(), nil)
	for _, tc := range []struct {
		name   string
		bg, fg color.RGBA
	}{
		{"dark", black, white},
		{"light", white, black},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := shaderdevicetest.New(t)
			h.Theme.Background, h.Theme.Foreground = tc.bg, tc.fg
			// The harness paints solid cells rather than glyphs. Alternate
			// ink and gaps across the two rows occupied by the message.
			cells := make([][]term.Cell, 40)
			for y := range cells {
				cells[y] = make([]term.Cell, 80)
			}
			ink := term.NewRGBColor(int32(tc.fg.R), int32(tc.fg.G), int32(tc.fg.B))
			for x := 20; x < 60; x += 2 {
				cells[19][x].Bg, cells[20][x].Bg = ink, ink
			}
			first, err := h.RenderOver(sh, 0, 240, cells)
			require.NoError(t, err)
			later, err := h.RenderOver(sh, 90, 240, cells)
			require.NoError(t, err)
			message := h.PixelSize.Pixels(image.Rect(20, 19, 60, 21))
			var refracted, inkPixels int
			var left, right, top, bottom bool
			for y := range first.Rect.Dy() {
				for x := range first.Rect.Dx() {
					a, b := first.RGBAAt(x, y), later.RGBAAt(x, y)
					if a.R != a.G || a.G != a.B || a.A != 255 || b.R != b.G || b.G != b.B || b.A != 255 {
						t.Fatalf("water tinted a neutral pane or changed its opacity at (%d,%d): %v, %v", x, y, a, b)
					}
					if image.Pt(x, y).In(message) {
						if (a.R > 127) == (tc.fg.R > 127) {
							inkPixels++
						}
						if (a.R > 127) != (b.R > 127) {
							refracted++
						}
					} else if max(a.R, b.R)-min(a.R, b.R) > 5 {
						left = left || x < 4
						right = right || x >= first.Rect.Dx()-4
						top = top || y < 4
						bottom = bottom || y >= first.Rect.Dy()-4
					}
				}
			}
			assert.InDelta(t, message.Dx()*message.Dy()/2, inkPixels, float64(message.Dx()*message.Dy())*0.1)
			assert.Positive(t, refracted, "the strokes must move, not just change brightness")
			assert.True(t, left && right && top && bottom, "the water must reach all four walls")
		})
	}
}

// picture is a shader that draws a picture of every colour, for filters to
// shade.
type picture struct{ src *image.RGBA }

func newPicture() picture {
	p := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			p.SetRGBA(x, y, color.RGBA{R: uint8(x * 16), G: uint8(y * 16), B: 0x80, A: 0xff})
		}
	}
	return picture{src: p}
}

func (p picture) Shade(int, int, gshader.Node) gshader.Node {
	return gshader.Picture(p.src, 1, 1, term.ImageFitFill)
}

func TestFiltersShadeWithTheTimeAlone(t *testing.T) {
	const total = 8
	for _, f := range filters {
		t.Run(f.name, func(t *testing.T) {
			sh := gshader.Mix(newPicture(), f.sh)
			shaderdevicetest.AssertDeterministic(t, sh, total, size)
			shaderdevicetest.AssertOrderIndependent(t, sh, total, size)
			shaderdevicetest.AssertSeamless(t, sh, total, size)
		})
	}
}

func TestFiltersRunOverCells(t *testing.T) {
	cells := [][]term.Cell{{{Ch: 'a', Bg: term.ColorRed}, {Ch: 'b'}}}
	for _, f := range filters {
		t.Run(f.name, func(t *testing.T) {
			_, err := shaderdevicetest.New(t).RenderOver(f.sh, 0, 8, cells)
			assert.NoError(t, err)
		})
	}
}

func TestFiltersOnTheGPU(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	red := color.RGBA{R: 0xff, A: 0xff}
	white := color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	grid := func(c term.Color) [][]term.Cell {
		cells := make([][]term.Cell, 4)
		for y := range cells {
			cells[y] = make([]term.Cell, 8)
			for x := range cells[y] {
				cells[y][x].Bg = c
			}
		}
		return cells
	}
	tests := []struct {
		name   string
		sh     gshader.Shader
		cells  [][]term.Cell
		frame  int
		checks func(t *testing.T, px *image.RGBA)
	}{
		{
			name: "desaturate turns red grey", sh: kageshader.Desaturate(kageshader.DefaultDesaturateParams()), cells: grid(term.ColorRed),
			checks: func(t *testing.T, px *image.RGBA) {
				assertNear(t, color.RGBA{R: 54, G: 54, B: 54, A: 0xff}, px.RGBAAt(5, 5))
			},
		},
		{
			name: "half desaturated", sh: kageshader.Desaturate(kageshader.DesaturateParams{Amount: 0.5}), cells: grid(term.ColorRed),
			checks: func(t *testing.T, px *image.RGBA) {
				assertNear(t, color.RGBA{R: 155, G: 27, B: 27, A: 0xff}, px.RGBAAt(5, 5))
			},
		},
		{
			name: "vignette darkens the corners alone", sh: kageshader.Vignette(kageshader.DefaultVignetteParams()), cells: grid(term.ColorWhite),
			checks: func(t *testing.T, px *image.RGBA) {
				assertNear(t, white, px.RGBAAt(16, 16), "the centre")
				assert.Less(t, px.RGBAAt(0, 0).R, uint8(0xd0), "a corner")
			},
		},
		{
			name: "scanlines darken every few rows", sh: kageshader.Scanlines(kageshader.DefaultScanlinesParams()), cells: grid(term.ColorWhite),
			checks: func(t *testing.T, px *image.RGBA) {
				assertNear(t, color.RGBA{R: 207, G: 207, B: 207, A: 0xff}, px.RGBAAt(3, 0), "on a line")
				assertNear(t, white, px.RGBAAt(3, 1), "between lines")
			},
		},
		{
			name: "shine is off at the start", sh: kageshader.Shine(kageshader.DefaultShineParams()), cells: grid(term.ColorRed),
			checks: func(t *testing.T, px *image.RGBA) {
				assertNear(t, red, px.RGBAAt(16, 16))
			},
		},
		{
			name: "shine crosses the middle half way", sh: kageshader.Shine(kageshader.DefaultShineParams()), cells: grid(term.ColorRed), frame: 4,
			checks: func(t *testing.T, px *image.RGBA) {
				assert.Greater(t, px.RGBAAt(16, 16).G, uint8(0xc0), "the middle shines")
			},
		},
		{
			name: "shine leaves the background alone", sh: kageshader.Shine(kageshader.DefaultShineParams()), cells: grid(term.ColorDefault), frame: 4,
			checks: func(t *testing.T, px *image.RGBA) {
				assertNear(t, color.RGBA{A: 0xff}, px.RGBAAt(16, 16))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := shaderdevicetest.New(t)
			h.Theme.Resolve = func(c term.Color) color.RGBA {
				switch c {
				case term.ColorRed:
					return red
				case term.ColorWhite:
					return white
				case term.ColorDefault:
					return h.Theme.Background
				default:
					r, g, b := c.RGB()
					return color.RGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: 0xff}
				}
			}
			px, err := h.RenderOver(tt.sh, tt.frame, 8, tt.cells)
			require.NoError(t, err)
			tt.checks(t, px)
		})
	}
}

func assertNear(t *testing.T, want, got color.RGBA, msgAndArgs ...any) {
	t.Helper()
	for _, d := range []int{
		int(want.R) - int(got.R), int(want.G) - int(got.G),
		int(want.B) - int(got.B), int(want.A) - int(got.A),
	} {
		if d > shaderdevicetest.Tolerance || d < -shaderdevicetest.Tolerance {
			assert.Equal(t, want, got, msgAndArgs...)
			return
		}
	}
}
