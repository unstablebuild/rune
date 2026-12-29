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

func TestRuneWallpaperCentersTheKnotAndNameTogether(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	for _, size := range []image.Point{image.Pt(200, 75), image.Pt(42, 48), image.Pt(200, 12)} {
		pixels, err := h.Render(logoShader(true), 0, 1, size)
		require.NoError(t, err)
		w, h := pixels.Bounds().Dx(), pixels.Bounds().Dy()
		var glyphs []image.Rectangle
		for x := 0; x < w; x++ {
			for y := 0; y < h; y++ {
				// Even the brightest stars are translucent.
				if pixels.RGBAAt(x, y).A < 224 {
					continue
				}
				if len(glyphs) == 0 || glyphs[len(glyphs)-1].Max.X < x {
					glyphs = append(glyphs, image.Rectangle{})
				}
				last := &glyphs[len(glyphs)-1]
				*last = last.Union(image.Rect(x, y, x+1, y+1))
			}
		}
		require.Len(t, glyphs, 5, "knot and four letters in %v: %v", size, glyphs)
		knot := glyphs[0]
		bounds := knot.Union(glyphs[4])
		assert.InDelta(t, wordmarkScale, max(float64(bounds.Dx())/float64(w), float64(bounds.Dy())/float64(h)), 0.01)
		assert.InDelta(t, knot.Min.X, w-glyphs[4].Max.X, 1)
		assert.InDelta(t, knot.Min.Y, h-knot.Max.Y, 1)
		assert.InDelta(t, 1.07*float64(knot.Dy()), knot.Dx(), 2, "the knot keeps its proportions")
		for _, letter := range glyphs[1:] {
			assert.Less(t, letter.Dy(), knot.Dy())
			assert.InDelta(t, glyphs[1].Max.Y, letter.Max.Y, 3, "shared baseline")
		}
	}
}

func TestRuneIntroOrbitSolidifiesAsTheStarRevealsTheName(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	sh := logoShader(true)
	render := func(frame int) *image.RGBA {
		pixels, err := h.Render(sh, frame, 101, image.Pt(200, 75))
		require.NoError(t, err)
		return pixels
	}
	first, orbit, escape, still := render(4), render(67), render(77), render(100)
	w, height := still.Bounds().Dx(), still.Bounds().Dy()
	// Use the opaque pixels of the final artwork as a mask to exclude the sky.
	coverage := func(frame *image.RGBA, from, to int) float64 {
		var ink, alpha int
		for y := 0; y < height; y++ {
			for x := from; x < to; x++ {
				if still.RGBAAt(x, y).A == 255 {
					ink++
					alpha += int(frame.RGBAAt(x, y).A)
				}
			}
		}
		require.Positive(t, ink)
		return float64(alpha) / float64(255*ink)
	}
	gap := w * 2 / 5
	// The first arc heads down the right side. The left loop hasn't been traced yet.
	assert.Less(t, coverage(first, 0, w*29/100), 0.005)
	assert.Greater(t, coverage(first, 0, gap), 0.01, "the star is already drawing the knot")
	early, middle, late := coverage(render(20), 0, gap), coverage(render(40), 0, gap), coverage(render(55), 0, gap)
	assert.Less(t, early, 0.15, "the first lap leaves mostly empty sky")
	assert.Greater(t, middle, early+0.07)
	assert.Less(t, middle, 0.40, "the orbit is still building halfway through the laps")
	assert.Greater(t, late, middle+0.15)
	assert.Less(t, late, 0.80, "the final laps finish filling the knot")
	assert.Greater(t, coverage(orbit, 0, gap), 0.97, "the orbit fills the entire knot before launch")
	assert.Less(t, coverage(orbit, gap, w), 0.02, "the name waits for the star to escape")
	assert.Greater(t, coverage(escape, 0, gap), 0.97, "only the material changes during the sweep")
	assert.Greater(t, coverage(escape, gap, w/2), 0.8, "R appears first")
	assert.Less(t, coverage(escape, w*3/5, w), 0.3, "the last letters are still hidden")
}

func TestRuneIntroTrailHasSoftEdgesUntilRelease(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	sh := logoShader(true)
	size := image.Pt(200, 75)
	still, err := h.Render(sh, 0, 1, size)
	require.NoError(t, err)
	for _, frame := range []int{55, 67, 72} {
		trail, err := h.Render(sh, frame, 101, size)
		require.NoError(t, err)
		// Sample across the finished knot's edges, not the moving bright core.
		var inside, outside int
		for y := 0; y < still.Bounds().Dy(); y++ {
			for x := 2; x < still.Bounds().Dx()*2/5; x++ {
				if still.RGBAAt(x, y).A == 255 && still.RGBAAt(x-2, y).A < 32 {
					inside += int(trail.RGBAAt(x, y).R)
					outside += int(trail.RGBAAt(x-2, y).R)
				}
			}
		}
		assert.Greater(t, outside, inside/2, "the wake shouldn't stop at the ribbon edge at frame %d", frame)
	}
}

func TestRuneIntroCometLeadsTheTrailBeforeThePaletteAppears(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	sh := logoShader(true)
	render := func(frame int) *image.RGBA {
		pixels, err := h.Render(sh, frame, 101, image.Pt(200, 75))
		require.NoError(t, err)
		return pixels
	}
	orbit, still := render(67), render(100)
	// The sky and the hot trail must not pick up the knot's palette until release.
	h.Theme.Resolve = func(term.Color) color.RGBA { return color.RGBA{R: 255, B: 255, A: 255} }
	h.Device.Invalidate()
	assert.True(t, bytes.Equal(orbit.Pix, render(67).Pix))
	assert.False(t, bytes.Equal(still.Pix, render(100).Pix))

	// A tiny white point against an equally bright trail gets lost at speed.
	var core, total, brightness int
	for y := 0; y < still.Bounds().Dy(); y++ {
		for x := 0; x < still.Bounds().Dx()*2/5; x++ {
			if still.RGBAAt(x, y).A != 255 {
				continue
			}
			c := orbit.RGBAAt(x, y)
			if min(c.R, c.G, c.B) > 225 {
				core++
			}
			brightness += int(c.G)
			total++
		}
	}
	assert.Greater(t, core, 18)
	assert.Less(t, brightness, 125*total)
}

func TestRuneIntroStarAcceleratesAroundTheKnot(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	sh := logoShader(true)
	// Track successive visits of the white-hot core to the crown of the knot.
	var visits []int
	inside := false
	for frame := 10; frame < 146; frame++ {
		pixels, err := h.Render(sh, frame, 201, image.Pt(160, 40))
		require.NoError(t, err)
		w, h := pixels.Bounds().Dx(), pixels.Bounds().Dy()
		bright := false
		for y := h * 35 / 100; y < h*45/100; y++ {
			for x := w * 29 / 100; x < w*36/100; x++ {
				c := pixels.RGBAAt(x, y)
				if min(c.R, c.G, c.B) > 225 {
					bright = true
				}
			}
		}
		if bright && !inside {
			visits = append(visits, frame)
		}
		inside = bright
	}
	require.Len(t, visits, 7, "crown passes at %v", visits)
	assert.Less(t, visits[6]-visits[4], visits[2]-visits[0])
}

func TestRuneIntroCometExitsOnTheMiddleTangent(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	sh := logoShader(true)
	// The right-facing tangent is horizontal at C(0) = (0, -28.52).
	lastX := 0
	for frame := 73; frame <= 81; frame++ {
		pixels, err := h.Render(sh, frame, 101, image.Pt(200, 75))
		require.NoError(t, err)
		w, height := pixels.Bounds().Dx(), pixels.Bounds().Dy()
		unit := wordmarkScale * float64(w) / 756.166
		wantY := height/2 + int((15.5-28.52*0.994)*unit)
		// The core is the rightmost white light, ahead of the lettering.
		var head image.Point
		for y := 0; y < height; y++ {
			for x := w - 1; x > head.X; x-- {
				c := pixels.RGBAAt(x, y)
				if min(c.R, c.G, c.B) > 245 {
					head = image.Pt(x, y)
					break
				}
			}
		}
		if frame == 73 {
			assert.InDelta(t, w/2-int(275*unit), head.X, 8, "leave from the middle arc")
		}
		assert.InDelta(t, wantY, head.Y, 3, "frame %d", frame)
		assert.Greater(t, head.X, lastX, "frame %d", frame)
		lastX = head.X
	}
}

func TestRuneIntroBrightStarsTwinkleThenSettle(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	sh := logoShader(true)
	var frames []*image.RGBA
	for frame := 40; frame <= 100; frame += 4 {
		pixels, err := h.Render(sh, frame, 101, image.Pt(200, 75))
		require.NoError(t, err)
		frames = append(frames, pixels)
	}
	still := frames[len(frames)-1]
	// Above the orbit, look for repeated pulses at the final star positions.
	end := still.PixOffset(0, still.Bounds().Dy()/5)
	assert.True(t, bytes.Equal(still.Pix[:end], frames[len(frames)-2].Pix[:end]))
	blinking := 0
	for y := 0; y < still.Bounds().Dy()/5; y++ {
		for x := 0; x < still.Bounds().Dx(); x++ {
			if still.RGBAAt(x, y).A < 80 {
				continue
			}
			peaks, dim := 0, false
			for _, frame := range frames {
				v := frame.RGBAAt(x, y).A
				if v < 70 {
					dim = true
				} else if dim && v > 120 {
					peaks++
					dim = false
				}
			}
			if peaks >= 2 {
				blinking++
			}
		}
	}
	assert.Positive(t, blinking)
}

func TestRuneStarfieldIsFixedAndFadesTowardTheBottom(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	size := image.Pt(200, 75)
	pixels, err := h.Render(logoShader(true), 0, 1, size)
	require.NoError(t, err)
	h.Device.Invalidate() // Compare independent renders, not a cache hit.
	other, err := h.Render(logoShader(true), 0, 1, size)
	require.NoError(t, err)
	w, height := pixels.Bounds().Dx(), pixels.Bounds().Dy()
	// Compare only the sky, clear of the wordmark.
	end := pixels.PixOffset(0, height/3)
	assert.True(t, bytes.Equal(pixels.Pix[:end], other.Pix[:end]))
	var top, bottom, lit int
	for y := 0; y < height/10; y++ {
		for x := 0; x < w; x++ {
			a := pixels.RGBAAt(x, y).A
			top += int(a)
			bottom += int(pixels.RGBAAt(x, height-1-y).A)
			if a > 0 {
				lit++
			}
		}
	}
	assert.Greater(t, lit, 100, "small stars fill the sky")
	assert.Less(t, lit, w*height/200, "most of the sky stays clear")
	assert.Greater(t, top, 3*bottom)

	// Small stars have short glints, not long vertical flare streaks.
	longest := 0
	for x := 0; x < w; x++ {
		run := 0
		for y := 0; y < height/3; y++ {
			if pixels.RGBAAt(x, y).A < 20 {
				run = 0
				continue
			}
			run++
			longest = max(longest, run)
		}
	}
	assert.Less(t, longest, 16)
}

func TestRuneIntroSettlesOnTheStillWallpaper(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	for _, wordmark := range []bool{false, true} {
		sh := logoShader(wordmark)
		render := func(frame, total int) []byte {
			pixels, err := h.Render(sh, frame, total, image.Pt(80, 24))
			require.NoError(t, err)
			return pixels.Pix
		}
		first, middle, last := render(0, 60), render(30, 60), render(59, 60)
		require.Equal(t, make([]byte, len(first)), first, "start on the bare window (wordmark=%t)", wordmark)
		require.False(t, bytes.Equal(first, middle), "the logo appears during the intro (wordmark=%t)", wordmark)
		require.False(t, bytes.Equal(middle, last), "the reveal completes (wordmark=%t)", wordmark)
		require.True(t, bytes.Equal(last, render(0, 1)), "the still matches the final frame (wordmark=%t)", wordmark)
		if !wordmark {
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
		unit := knotScale * min(width/206.166, height/192.577)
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
