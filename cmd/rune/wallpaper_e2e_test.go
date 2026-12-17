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
	"math"
	"testing"

	"github.com/stretchr/testify/require"
	"unstable.build/rune/internal/term/gui/shaderdevice/shaderdevicetest"
)

func init() { runTests = shaderdevicetest.Main }

func TestRuneFogFeathersOnlyTheLogoEdge(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	size := image.Pt(200, 75)
	plain, err := h.Render(logoShader("romero", false), 0, 1, size)
	require.NoError(t, err)
	fog, err := h.Render(logoShader("romero", true), 0, 1, size)
	require.NoError(t, err)

	// Start on the first fully opaque pixel of the top fold so normal
	// antialiasing at the silhouette can't account for the difference.
	x, y := plain.Bounds().Dx()/2, 0
	for y < plain.Bounds().Dy()/2 && plain.RGBAAt(x, y).A != 255 {
		y++
	}
	require.Less(t, y, plain.Bounds().Dy()/2)
	shift := func(inset float64) float64 {
		row := y + int(inset*logoScale*float64(plain.Bounds().Dy()))
		a, b := plain.RGBAAt(x, row), fog.RGBAAt(x, row)
		require.Equal(t, a.A, b.A)
		return max(
			math.Abs(float64(a.R)-float64(b.R)),
			math.Abs(float64(a.G)-float64(b.G)),
			math.Abs(float64(a.B)-float64(b.B)),
		)
	}
	edge, inside := shift(0), shift(0.02)
	require.Greater(t, edge, 100.0, "the fog strongly tints the silhouette")
	require.Less(t, inside, edge/4, "the tint falls off quickly")
	require.Zero(t, shift(0.03), "the inner facet stays crisp")
}

func TestRuneFogIsDiffuseAndAsymmetric(t *testing.T) {
	shaderdevicetest.RequireGPU(t)
	h := shaderdevicetest.New(t)
	fog, err := h.Render(logoShader("romero", true), 0, 1, image.Pt(200, 75))
	require.NoError(t, err)

	// Compare opacity outside the logo mask so the artwork and the four
	// different palette colors can't account for the asymmetry.
	width, height := fog.Bounds().Dx(), fog.Bounds().Dy()
	var across, nearby, samples int
	for y := height / 4; y < 3*height/4; y += 4 {
		for x := width / 5; x < 3*width/10; x += 4 {
			left, right := fog.RGBAAt(x, y).A, fog.RGBAAt(width-1-x, y).A
			across += int(max(left, right) - min(left, right))
			for _, col := range []int{x, width - 1 - x} {
				a, b := fog.RGBAAt(col, y).A, fog.RGBAAt(col, y+height/64).A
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
		sh := logoShader("romero", fog)
		render := func(frame, total int) []byte {
			pixels, err := h.Render(sh, frame, total, image.Pt(80, 24))
			require.NoError(t, err)
			return pixels.Pix
		}
		first, middle, last := render(0, 60), render(30, 60), render(59, 60)
		require.False(t, bytes.Equal(first, middle), "the logo appears during the intro (fog=%t)", fog)
		require.False(t, bytes.Equal(middle, last), "the reveal completes (fog=%t)", fog)
		require.True(t, bytes.Equal(last, render(0, 1)), "the still matches the final frame (fog=%t)", fog)
	}
}
