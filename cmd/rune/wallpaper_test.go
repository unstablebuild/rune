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

package main

import (
	"context"
	"image"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/term/gui/shaderdevice/shaderdevicetest"
)

// drawCells returns the cells c draws when it is w by h cells.
func drawCells(c tui.Component, w, h int) [][]term.Cell {
	c.Resize(w, h)
	buf := cell.NewBufferWriter(context.Background(), w, h)
	c.Draw(buf)
	return buf.RawCells()
}

// drawnArt returns the rows of cells drawn with something on them, trimmed
// of blanks, and where the first of them starts.
func drawnArt(cells [][]term.Cell) ([]string, image.Point) {
	var rows []string
	at := image.Pt(-1, -1)
	for y, row := range cells {
		var b strings.Builder
		for _, c := range row {
			if c.Ch == 0 {
				b.WriteRune(' ')
			} else {
				b.WriteRune(c.Ch)
			}
		}
		line := b.String()
		if strings.TrimSpace(line) == "" {
			continue
		}
		left := len(line) - len(strings.TrimLeft(line, " "))
		if at.Y < 0 {
			at = image.Pt(left, y)
		}
		at.X = min(at.X, left)
		rows = append(rows, line)
	}
	for i, row := range rows {
		rows[i] = strings.TrimRight(row[at.X:], " ")
	}
	return rows, at
}

func TestRuneArtSpellsRuneInTheMiddleOfTheWindow(t *testing.T) {
	art := strings.Split(runeArt, "\n")
	artWidth := 0
	for _, row := range art {
		artWidth = max(artWidth, len(row))
	}
	for _, size := range [][2]int{{80, 24}, {200, 60}, {31, 9}} {
		w, h := size[0], size[1]
		rows, at := drawnArt(drawCells(newRuneArt(), w, h))
		assert.Equal(t, art, rows, "%dx%d", w, h)
		assert.InDelta(t, (w-artWidth)/2, at.X, 1, "%dx%d: centered across", w, h)
		assert.InDelta(t, (h-len(art))/2, at.Y, 1, "%dx%d: centered down", w, h)
	}
}

func TestTerminalLogoIsRunesNameWithoutAnIntro(t *testing.T) {
	logo := makeTerminalLogo()
	assert.Zero(t, logo.ShaderDuration)
	w := logo.Wallpaper.NewComponent()
	defer w.Close()
	assert.Equal(t, drawCells(newRuneArt(), 120, 40), drawCells(w, 120, 40))
}

func TestRuneLogoHasItsIntro(t *testing.T) {
	logo := makeRuneLogo()
	assert.NotNil(t, logo.Wallpaper.NewComponent)
	assert.NotNil(t, logo.NewOnBackground)
	assert.Equal(t, 60, logo.ShaderFPS)
	assert.InDelta(t, 3.2/1.4, logo.ShaderDuration.Seconds(), 0.001)
}

func TestRuneWallpaperIsRunesNameWithoutAShaderDevice(t *testing.T) {
	for _, newWindow := range []func() browser.ComponentCloser{
		makeRuneLogo().Wallpaper.NewComponent, makeRuneLogo().NewOnBackground,
	} {
		w := newWindow()
		ctx := cell.ContextWithPixelSize(context.Background(), cell.PixelSize{Width: 9, Height: 20})
		w.Resize(120, 40)
		buf := cell.NewBufferWriter(ctx, 120, 40)
		w.Draw(buf)
		assert.Empty(t, buf.Images())
		assert.Equal(t, drawCells(newRuneArt(), 120, 40), buf.RawCells())
		require.NoError(t, w.Close())
	}
}

func TestRuneWallpaperSharesRenderingsAcrossEqualSizedWindows(t *testing.T) {
	logo := makeRuneLogo()
	device := &gshadertest.Device{}
	draw := func(w browser.ComponentCloser) term.Image {
		buf := cell.NewBufferWriter(device.Context(t.Context()), 80, 24)
		w.Draw(buf)
		require.Len(t, buf.Images(), 1)
		return buf.Images()[0]
	}
	for _, newWindow := range []func() browser.ComponentCloser{
		logo.Wallpaper.NewComponent, logo.NewOnBackground,
	} {
		a, b := newWindow(), newWindow()
		defer a.Close()
		defer b.Close()
		a.Resize(80, 24)
		b.Resize(80, 24)
		first := draw(a)
		for _, w := range []browser.ComponentCloser{b, a, b} {
			got := draw(w)
			assert.Equal(t, first.ID, got.ID)
			assert.Equal(t, first.Version, got.Version)
		}
	}
}

func TestRuneWallpaperDrawsTheMarkInThePaletteOfTheLiveTheme(t *testing.T) {
	w := makeRuneLogo().Wallpaper.NewComponent()
	defer w.Close()
	w.Resize(80, 24)
	device := &gshadertest.Device{}
	buf := cell.NewBufferWriter(device.Context(t.Context()), 80, 24)
	w.Draw(buf)
	require.Len(t, buf.Images(), 1)
	node := device.Calls[len(device.Calls)-1].Node.(gshader.RunNode)
	assert.Same(t, wallpaperProgram, node.Program)
	assert.Empty(t, node.Inputs, "the mark is drawn from its geometry alone")
	assert.EqualValues(t, 1, node.Uniforms["Total"], "the wallpaper at rest has no animation")
	// The device resolves these in whichever theme is on.
	assert.Equal(t, term.ColorYellow, node.Uniforms["Yellow"])
	assert.Equal(t, term.ColorRed, node.Uniforms["Red"])
	assert.Equal(t, term.ColorGreen, node.Uniforms["Green"])
}

func TestRuneWallpaperCompiles(t *testing.T) {
	h := shaderdevicetest.New(t)
	for _, wordmark := range []bool{false, true} {
		_, err := h.Render(logoShader(wordmark), 0, 1, image.Pt(80, 24))
		require.NoError(t, err)
	}
}

func TestRuneWallpaperCoversThePaneAcrossResizes(t *testing.T) {
	w := makeRuneLogo().Wallpaper.NewComponent()
	defer w.Close()
	device := &gshadertest.Device{CellSize: image.Pt(9, 20)}
	for _, tc := range []struct {
		size  image.Point
		frame int
	}{
		{image.Pt(121, 33), 0},
		{image.Pt(31, 48), 1},
	} {
		size := tc.size
		w.Resize(size.X, size.Y)
		ctx := device.Context(t.Context())
		if tc.frame != 0 {
			ctx = cell.ContextWithFrameBackdrop(ctx)
		}
		buf := cell.NewBufferWriter(ctx, size.X, size.Y)
		w.Draw(buf)
		require.Len(t, buf.Images(), 1)
		pane := image.Rectangle{Max: size}.Inset(-tc.frame)
		require.Equal(t, pane, buf.Images()[0].Bounds(), "the starfield reaches the frame")
		require.Equal(t, term.ImageLayerBelowText, buf.Images()[0].Layer)
		node := device.Calls[len(device.Calls)-1].Node.(gshader.RunNode)
		require.Equal(t, float32(wordmarkScale), node.Uniforms["LogoScale"])
		require.Equal(t, float32(1), node.Uniforms["Wordmark"])
	}
}

func TestRuneWallpaperDrawsTheMarkAloneOnAConfiguredBackground(t *testing.T) {
	const width, height = 120, 40
	cfg := browser.DefaultConfig()
	cfg.Wallpaper.NewComponent = makeRuneLogo().NewOnBackground
	cfg.Wallpaper.BackgroundAttr = term.Attributes{Bg: term.ColorBlue}
	b := browser.NewComponent(cfg)
	b.Resize(width, height)

	device := &gshadertest.Device{CellSize: image.Pt(9, 20)}
	buf := cell.NewBufferWriter(device.Context(t.Context()), width, height)
	b.Draw(buf)

	require.Len(t, device.Calls, 1)
	u := device.Calls[0].Node.(gshader.RunNode).Uniforms
	assert.NotContains(t, u, "Wordmark")
	assert.Equal(t, float32(knotScale), u["LogoScale"])
	require.Len(t, buf.Images(), 1)
	under := buf.Images()[0].Visible()
	for y := under.Min.Y; y < under.Max.Y; y++ {
		for x := under.Min.X; x < under.Max.X; x++ {
			c := buf.RawCells()[y][x]
			require.Equal(t, term.ColorBlue, c.Bg, "%d,%d", x, y)
		}
	}
}
