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

//go:build e2e

package main

import (
	"bytes"
	"image"
	"image/color"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/term/gui/shaderdevice/shaderdevicetest"
)

func init() { runTests = shaderdevicetest.Main }

func TestRuneFogStaysBehindTheKnot(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	size := image.Pt(200, 75)
	plain, err := h.Render(logoShader(false), 0, 1, size)
	require.NoError(t, err)
	fog, err := h.Render(logoShader(true), 0, 1, size)
	require.NoError(t, err)

	// Start at full coverage: a translucent pixel on the silhouette
	// should show the mist behind it, but the knot itself should not.
	x, y := plain.Bounds().Dx()/2, 0
	for y < plain.Bounds().Dy()/2 && plain.RGBAAt(x, y).A != 255 {
		y++
	}
	require.Less(t, y, plain.Bounds().Dy()/2)
	for ; plain.RGBAAt(x, y).A == 255; y++ {
		require.Equal(t, plain.RGBAAt(x, y), fog.RGBAAt(x, y))
	}

	// Only the soft haze should be visible above the crown as it appears.
	peak := func(fog bool, frame int) uint8 {
		pixels, err := h.Render(logoShader(fog), frame, 101, size)
		require.NoError(t, err)
		var alpha uint8
		for row := 0; row < pixels.Bounds().Dy()/4; row++ {
			alpha = max(alpha, pixels.RGBAAt(x, row).A)
		}
		return alpha
	}
	require.Zero(t, peak(false, 10))
	require.Zero(t, peak(false, 100))
	require.Less(t, peak(true, 10), peak(true, 100))
}

func TestRuneIntroWispsConvergeFromThreeSides(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	for _, tc := range []struct {
		fog   bool
		frame int
	}{
		{true, 12},
		{false, 12},
		{true, 100},
	} {
		pixels, err := h.Render(logoShader(tc.fog), tc.frame, 101, image.Pt(200, 75))
		require.NoError(t, err)
		// Look for bright cores outside the mark without pinning the trails to exact paths.
		w, h := pixels.Bounds().Dx(), pixels.Bounds().Dy()
		for _, region := range []image.Rectangle{
			image.Rect(w/3, 0, 2*w/3, 29*h/100),
			image.Rect(0, h/3, w/3, h),
			image.Rect(2*w/3, h/3, w, h),
		} {
			var peak uint8
			for y := region.Min.Y; y < region.Max.Y; y++ {
				for x := region.Min.X; x < region.Max.X; x++ {
					peak = max(peak, pixels.RGBAAt(x, y).A)
				}
			}
			require.Equal(t, tc.fog && tc.frame == 12, peak > 160, "region %v, frame %d, fog=%t, peak=%d", region, tc.frame, tc.fog, peak)
		}
	}
}

func TestRuneIntroDrawsOnlyWhereTheCometsHavePassed(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	sh := logoShader(false) // Isolate the ink from the mist and incoming lights.
	render := func(frame int) *image.RGBA {
		pixels, err := h.Render(sh, frame, 101, image.Pt(200, 75))
		require.NoError(t, err)
		return pixels
	}
	before, drawing, after := render(12), render(32), render(70)
	var painted, untouched int
	for i := 3; i < len(after.Pix); i += 4 {
		if after.Pix[i] != 255 {
			continue
		}
		if before.Pix[i] != 0 {
			t.Fatal("the knot is visible before the first comet arrives")
		}
		switch drawing.Pix[i] {
		case 255:
			painted++
		case 0:
			untouched++
		}
	}
	require.Positive(t, painted, "the comets leave solid strokes")
	require.Greater(t, untouched, painted, "the rest of the knot is still transparent")
}

func TestRuneIntroSplitsOnlyTheMovingLight(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	// A neutral palette isolates the color fringes from the band's gradient.
	h.Theme.Resolve = func(term.Color) color.RGBA { return color.RGBA{128, 128, 128, 255} }
	sh := logoShader(false)
	fringes := func(frame int) (int, int) {
		pixels, err := h.Render(sh, frame, 101, image.Pt(200, 75))
		require.NoError(t, err)
		var red, blue int
		for i := 0; i < len(pixels.Pix); i += 4 {
			d := int(pixels.Pix[i]) - int(pixels.Pix[i+2])
			red, blue = max(red, d), max(blue, -d)
		}
		return red, blue
	}
	red, blue := fringes(30)
	require.Greater(t, min(red, blue), 8)
	red, blue = fringes(100)
	require.LessOrEqual(t, max(red, blue), 1)
}

func TestRuneFogIsDiffuseAndAsymmetric(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	fog, err := h.Render(logoShader(true), 0, 1, image.Pt(200, 75))
	require.NoError(t, err)

	// Sample clear of the knot so its silhouette can't affect the comparison.
	width, height := fog.Bounds().Dx(), fog.Bounds().Dy()
	var across, nearby, samples int
	for y := height / 4; y < 3*height/4; y += 4 {
		for x := width / 9; x < width/5; x += 4 {
			left, right := fog.RGBAAt(x, y).A, fog.RGBAAt(width-1-x, y).A
			across += int(max(left, right) - min(left, right))
			for _, col := range []int{x, width - 1 - x} {
				a, b := fog.RGBAAt(col, y).A, fog.RGBAAt(col, y+1).A
				nearby += int(max(a, b) - min(a, b))
			}
			samples++
		}
	}
	require.Greater(t, across, 4*samples, "opposite sides should differ by more than dithering")
	require.Less(t, nearby, 3*samples, "nearby opacity should vary by less than 1.5 levels on average")
}

func TestRuneIntroSettlesOnTheStillWallpaper(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	for _, fog := range []bool{false, true} {
		sh := logoShader(fog)
		render := func(frame, total int) []byte {
			pixels, err := h.Render(sh, frame, total, image.Pt(80, 24))
			require.NoError(t, err)
			return pixels.Pix
		}
		first, middle, last := render(0, 60), render(30, 60), render(59, 60)
		require.Equal(t, make([]byte, len(first)), first, "start on the bare window (fog=%t)", fog)
		require.False(t, bytes.Equal(first, middle), "the logo appears during the intro (fog=%t)", fog)
		require.False(t, bytes.Equal(middle, last), "the reveal completes (fog=%t)", fog)
		require.True(t, bytes.Equal(last, render(0, 1)), "the still matches the final frame (fog=%t)", fog)
		if !fog {
			for frame := 42; frame < 59; frame++ {
				require.True(t, bytes.Equal(render(frame, 60), last), "the knot stays still after the reveal (frame %d)", frame)
			}
		}
	}
}

func TestRuneMarkTakesTheColorsOfTheTheme(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	for _, palette := range []map[term.Color]color.RGBA{
		{term.ColorYellow: {0xec, 0xbe, 0x7b, 0xff}, term.ColorRed: {0x99, 0x00, 0x00, 0xff}, term.ColorGreen: {0x98, 0xbe, 0x65, 0xff}},
		{term.ColorYellow: {0xe0, 0xd5, 0x61, 0xff}, term.ColorRed: {0xf4, 0x00, 0x5f, 0xff}, term.ColorGreen: {0x98, 0xe0, 0x24, 0xff}},
	} {
		h.Theme.Resolve = func(c term.Color) color.RGBA { return palette[c] }
		h.Device.Invalidate()
		pixels, err := h.Render(logoShader(false), 0, 1, image.Pt(200, 75))
		require.NoError(t, err)

		// The tips of the curve, in the units of the artwork's square,
		// each in the color its band shades from.
		width, height := float64(pixels.Bounds().Dx()), float64(pixels.Bounds().Dy())
		unit := logoScale * min(width/206.166, height/192.577)
		sample := func(x, y float64) color.RGBA {
			return pixels.RGBAAt(int(width/2+x*0.994*unit), int(height/2+(y*0.994+11)*unit))
		}
		for _, tip := range []struct {
			x, y  float64
			color term.Color
		}{
			{0, -95.48, term.ColorYellow},
			{82.68811, 47.74, term.ColorRed},
			{-82.68811, 47.74, term.ColorGreen},
		} {
			got := sample(tip.x, tip.y)
			want := palette[tip.color]
			for i, c := range [][2]uint8{{got.R, want.R}, {got.G, want.G}, {got.B, want.B}, {got.A, want.A}} {
				assert.InDelta(t, c[1], c[0], 2, "%v channel %d: got %v, want %v", tip.color, i, got, want)
			}
		}

		// Beyond the gradient's red stop the original mark is solid, not textured.
		red := sample(88, 32)
		for x := 86.0; x <= 94; x++ {
			for y := 22.0; y <= 44; y++ {
				require.Equal(t, red, sample(x, y), "right loop at (%v, %v)", x, y)
			}
		}
	}
}
