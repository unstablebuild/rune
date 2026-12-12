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

package shaderdevicetest_test

import (
	"image"
	"image/color"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/term/gui/shaderdevice/shaderdevicetest"
)

const positionSrc = `//kage:unit pixels

package main

var Resolution vec2

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	return vec4(dstPos.x/Resolution.x, dstPos.y/Resolution.y, 0, 1)
}
`

var position = gshader.MustProgram("position.kage", []byte(positionSrc))

// solid is a shader of a single colour.
type solid term.Color

func (s solid) Shade(int, int, gshader.Node) gshader.Node { return gshader.Solid(term.Color(s)) }

func TestHarnessRenders(t *testing.T) {
	h := shaderdevicetest.New(t)
	pixels, err := h.Render(gshader.FromProgram(position, nil), 0, 1, image.Pt(8, 4))
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, 32, 32), pixels.Rect, "cells of 4x8 pixels")
}

func TestHarnessReportsErrors(t *testing.T) {
	broken := gshader.MustProgram("broken.kage", []byte("//kage:unit pixels\n\npackage main\n\n"+
		"func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {\n\treturn undefined\n}\n"))
	h := shaderdevicetest.New(t)
	_, err := h.Render(gshader.FromProgram(broken, nil), 0, 1, image.Pt(8, 4))
	assert.ErrorContains(t, err, "undefined")
}

func TestHarnessDrawsPositionsFromTheRenderingsCorner(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	// Renderings sharing a texture with others would see positions on
	// that texture.
	for _, size := range []image.Point{{8, 4}, {6, 2}, {8, 4}} {
		pixels, err := h.Render(gshader.FromProgram(position, nil), 0, 1, size)
		require.NoError(t, err)
		w, h := pixels.Rect.Dx(), pixels.Rect.Dy()
		assertNear(t, color.RGBA{R: channel(0.5 / float64(w)), G: channel(0.5 / float64(h)), A: 0xff},
			pixels.RGBAAt(0, 0), "top left of %v", size)
		assertNear(t, color.RGBA{R: channel(1 - 0.5/float64(w)), G: channel(1 - 0.5/float64(h)), A: 0xff},
			pixels.RGBAAt(w-1, h-1), "bottom right of %v", size)
	}
}

func TestHarnessDrawsNodesOnTheGPU(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	red := color.RGBA{R: 0xff, A: 0xff}
	blue := color.RGBA{B: 0xff, A: 0xff}
	tests := []struct {
		name string
		sh   gshader.Shader
		at   image.Point
		want color.RGBA
	}{
		{name: "the background", sh: solid(term.ColorDefault), at: image.Pt(5, 5), want: color.RGBA{A: 0xff}},
		{name: "a colour", sh: solid(term.ColorRed), at: image.Pt(5, 5), want: red},
		{
			name: "inside a virtual rectangle",
			sh:   gshader.Mix(solid(term.ColorBlue), gshader.Virtual(solid(term.ColorRed), image.Rect(2, 1, 4, 3))),
			at:   image.Pt(9, 9), want: red,
		},
		{
			name: "outside a virtual rectangle",
			sh:   gshader.Mix(solid(term.ColorBlue), gshader.Virtual(solid(term.ColorRed), image.Rect(2, 1, 4, 3))),
			at:   image.Pt(7, 9), want: blue,
		},
		{
			name: "half way through a cross fade",
			sh:   gshader.Remap(gshader.CrossFade(gshader.DefaultCrossFadeParams(), solid(term.ColorRed), solid(term.ColorBlue)), func(int, int) int { return 50 }),
			at:   image.Pt(5, 5), want: color.RGBA{R: 0x80, B: 0x80, A: 0xff},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := shaderdevicetest.New(t)
			h.Theme.Resolve = func(c term.Color) color.RGBA {
				switch c {
				case term.ColorRed:
					return red
				case term.ColorBlue:
					return blue
				default:
					return h.Theme.Background
				}
			}
			pixels, err := h.Render(tt.sh, 0, 100, image.Pt(8, 4))
			require.NoError(t, err)
			assertNear(t, tt.want, pixels.RGBAAt(tt.at.X, tt.at.Y))
		})
	}
}

func channel(v float64) uint8 { return uint8(v*255 + 0.5) }

func TestHarnessReadsResourcesAtTheirOwnSize(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	red := color.RGBA{R: 0xff, A: 0xff}
	blue := color.RGBA{B: 0xff, A: 0xff}
	// 2x3, red at its top-left pixel and blue below it.
	pic := image.NewRGBA(image.Rect(0, 0, 2, 3))
	pic.SetRGBA(0, 0, red)
	pic.SetRGBA(0, 1, blue)
	resource := gshader.Resource(pic, term.NewImageID(), 1)
	program := func(body string) *gshader.Program {
		return gshader.MustProgram("resources.kage", []byte("//kage:unit pixels\n\npackage main\n\n"+
			"func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {\n\t"+body+"\n}\n"))
	}
	tests := []struct {
		name string
		sh   gshader.Shader
		at   image.Point
		want color.RGBA
	}{
		{
			name: "in its own pixels",
			sh:   gshader.Generator(program("return imageSrc1At(dstPos.xy)"), nil, gshader.Resource(nil, 1, 1), resource),
			at:   image.Pt(0, 1), want: blue,
		},
		{
			name: "transparent outside it",
			sh:   gshader.Generator(program("return imageSrc1At(dstPos.xy)"), nil, gshader.Resource(nil, 1, 1), resource),
			at:   image.Pt(2, 0), want: color.RGBA{},
		},
		{
			name: "with its size, and a pixel for an empty one",
			sh: gshader.Generator(program("return vec4(imageSrc0Size(), imageSrc1Size()) / 16"), nil,
				gshader.Resource(nil, 1, 1), resource),
			at: image.Pt(5, 5), want: color.RGBA{R: 16, G: 16, B: 32, A: 48},
		},
		{
			name: "beside an input the size of the run",
			sh: shaderFunc(func() gshader.Node {
				return gshader.Run(program("return imageSrc0At(srcPos) + imageSrc1At(srcPos)"), nil, solid(term.ColorBlue).Shade(0, 1, nil), resource)
			}),
			at: image.Pt(0, 0), want: color.RGBA{R: 0xff, B: 0xff, A: 0xff},
		},
		{
			name: "beside an input the size of the run, past the resource",
			sh: shaderFunc(func() gshader.Node {
				return gshader.Run(program("return imageSrc0At(srcPos) + imageSrc1At(srcPos)"), nil, solid(term.ColorBlue).Shade(0, 1, nil), resource)
			}),
			at: image.Pt(20, 20), want: blue,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := shaderdevicetest.New(t)
			h.Theme.Resolve = func(term.Color) color.RGBA { return blue }
			pixels, err := h.Render(tt.sh, 0, 1, image.Pt(8, 4))
			require.NoError(t, err)
			assertNear(t, tt.want, pixels.RGBAAt(tt.at.X, tt.at.Y))
		})
	}
}

// shaderFunc is a shader of the tree a function returns.
type shaderFunc func() gshader.Node

func (f shaderFunc) Shade(int, int, gshader.Node) gshader.Node { return f() }

// roundedFrameSrc is the frame of the styling guide's "Shader images",
// which rounds the corners of the window it frames.
const roundedFrameSrc = `//kage:unit pixels

package main

var Resolution vec2
var OutsideSides int
var InsideColor vec4

const Width = 3.0
const Radius = 14.0

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	// How far the pixel is from the sides of the window the slot faces.
	away := vec2(1000)
	if OutsideSides%2 == 1 {
		away.y = dstPos.y
	}
	if OutsideSides/2%2 == 1 {
		away.x = Resolution.x - dstPos.x
	}
	if OutsideSides/4%2 == 1 {
		away.y = Resolution.y - dstPos.y
	}
	if OutsideSides/8%2 == 1 {
		away.x = dstPos.x
	}
	// How far it is inside the window's rounded outline.
	inside := min(away.x, away.y)
	if away.x < Radius && away.y < Radius {
		inside = Radius - length(vec2(Radius)-away)
	}
	line := vec4(0.72, 0.64, 1, 1)
	onLine := 1 - smoothstep(Width-0.5, Width+0.5, inside)
	return mix(InsideColor, line, onLine) * smoothstep(-0.5, 0.5, inside)
}
`

func TestHarnessDrawsARoundedFrame(t *testing.T) {
	frame := gshader.MustProgram("frame.kage", []byte(roundedFrameSrc))
	navy := color.RGBA{B: 0x80, A: 0xff}
	line := color.RGBA{R: 184, G: 163, B: 255, A: 0xff}
	tests := []struct {
		name   string
		sides  int
		inside any
		at     image.Point
		want   color.RGBA
	}{
		{name: "outside the curve of a corner", sides: 1 | 8, inside: term.ColorNavy, at: image.Pt(1, 1)},
		{name: "on the line of a corner", sides: 1 | 8, inside: term.ColorNavy, at: image.Pt(20, 1), want: line},
		{name: "inside a corner, the window's colour", sides: 1 | 8, inside: term.ColorNavy, at: image.Pt(20, 20), want: navy},
		{name: "inside a corner where Rune paints nothing", sides: 1 | 8, inside: [4]float32{}, at: image.Pt(20, 20)},
		{name: "on the line of the bottom right corner", sides: 2 | 4, inside: term.ColorNavy, at: image.Pt(26, 20), want: line},
		{name: "inside a right edge", sides: 2, inside: term.ColorNavy, at: image.Pt(1, 1), want: navy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := shaderdevicetest.New(t)
			h.PixelSize = cell.PixelSize{Width: 14, Height: 34}
			h.Theme.ResolveCellBackground = func(term.Color) color.RGBA { return navy }
			pixels, err := h.Render(gshader.Generator(frame, gshader.Uniforms{
				gshader.UniformOutsideSides: tt.sides, gshader.UniformInsideColor: tt.inside,
			}), 0, 1, image.Pt(2, 1))
			require.NoError(t, err)
			shaderdevicetest.RequireGPU(t)
			assertNear(t, tt.want, pixels.RGBAAt(tt.at.X, tt.at.Y))
		})
	}
}

func TestHarnessDrawsTheInsideOfALineUnderIt(t *testing.T) {
	frame := gshader.MustProgram("frame.kage", []byte(roundedFrameSrc))
	tests := []struct {
		name   string
		inside color.RGBA
	}{
		{name: "an opaque window", inside: color.RGBA{B: 0x80, A: 0xff}},
		{name: "a translucent window", inside: color.RGBA{B: 0x40, A: 0x80}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const sides = 1 | 8
			full := gshader.Generator(frame, gshader.Uniforms{
				gshader.UniformOutsideSides: sides, gshader.UniformInsideColor: term.ColorNavy,
			})
			line := gshader.Generator(frame, gshader.Uniforms{gshader.UniformOutsideSides: sides})
			render := func(sh gshader.Shader) *image.RGBA {
				t.Helper()
				h := shaderdevicetest.New(t)
				h.PixelSize = cell.PixelSize{Width: 14, Height: 34}
				h.Theme.ResolveCellBackground = func(term.Color) color.RGBA { return tt.inside }
				pixels, err := h.Render(sh, 0, 1, image.Pt(2, 1))
				require.NoError(t, err)
				return pixels
			}
			want, over, under := render(full), render(line), render(gshader.Under(full, line))
			shaderdevicetest.RequireGPU(t)
			assertNear(t, tt.inside, under.RGBAAt(20, 20), "the inside")
			assertNear(t, color.RGBA{}, under.RGBAAt(20, 1), "under the line")
			assertNear(t, color.RGBA{}, under.RGBAAt(1, 1), "outside the line")
			b := want.Rect
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					o, u := over.RGBAAt(x, y), under.RGBAAt(x, y)
					composite := func(o, u uint8) uint8 {
						return uint8(int(o) + (int(u)*(0xff-int(over.RGBAAt(x, y).A))+0x7f)/0xff)
					}
					got := color.RGBA{
						R: composite(o.R, u.R), G: composite(o.G, u.G),
						B: composite(o.B, u.B), A: composite(o.A, u.A),
					}
					if assertNear(t, want.RGBAAt(x, y), got, "the line over the inside at %d,%d", x, y); t.Failed() {
						return
					}
				}
			}
		})
	}
}

func TestHarnessMasksTheOutsideOfALine(t *testing.T) {
	frame := gshader.MustProgram("frame.kage", []byte(roundedFrameSrc))
	const sides = 1 | 8
	full := gshader.Generator(frame, gshader.Uniforms{
		gshader.UniformOutsideSides: sides, gshader.UniformInsideColor: [4]float32{1, 1, 1, 1},
	})
	line := gshader.Generator(frame, gshader.Uniforms{gshader.UniformOutsideSides: sides})
	h := shaderdevicetest.New(t)
	h.PixelSize = cell.PixelSize{Width: 14, Height: 34}
	mask, err := h.Render(gshader.Outside(full, line), 0, 1, image.Pt(2, 1))
	require.NoError(t, err)
	shaderdevicetest.RequireGPU(t)
	white := color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	assertNear(t, color.RGBA{}, mask.RGBAAt(20, 20), "inside the line")
	assertNear(t, white, mask.RGBAAt(20, 1), "on the line")
	assertNear(t, white, mask.RGBAAt(1, 1), "outside the curve of the corner")
	// The top row is the line, and outside its curve, its outer edge
	// partly covered: none of it shows what is under the slot.
	for x := range mask.Rect.Dx() {
		got := mask.RGBAAt(x, 0)
		if assertNear(t, white, got, "on the top row at %d,0", x); t.Failed() {
			return
		}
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
