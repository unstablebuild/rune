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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/component/braille"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/term/gui/shaderdevice/shaderdevicetest"
)

var allLogoThemes = []string{
	"default", "furman", "romero", "carmack", "reynolds", "brevik",
	"thompson", "pike", "hopper", "kernighan", "wozniak", "auge",
	"ritchie", "kelleher", "sanfilippo", "greig", "mullen",
}

func TestLogoForThemeReturnsVariant(t *testing.T) {
	for _, theme := range allLogoThemes {
		t.Run(theme, func(t *testing.T) {
			img := logoForTheme(theme)
			require.NotNil(t, img)
			require.False(t, img.Bounds().Empty())
			require.Equal(t, logoImageBase.Bounds(), img.Bounds(),
				"variants must lay out like the base logo")
		})
	}
}

func TestLogoForThemeFallsBackToBase(t *testing.T) {
	for _, theme := range []string{"", "default", "carmack", "does-not-exist"} {
		require.Same(t, logoImageBase, logoForTheme(theme))
	}
}

func TestLogoForThemeHopperIsDistinctVariant(t *testing.T) {
	require.Same(t, logoImageHopper, logoForTheme("hopper"))
	require.NotSame(t, logoImageBase, logoForTheme("hopper"))
}

func TestLogoForThemeReturnsStableGlobal(t *testing.T) {
	for _, theme := range allLogoThemes {
		require.Same(t, logoForTheme(theme), logoForTheme(theme))
	}
}

func TestLogoPictureForThemeIsASharperLogo(t *testing.T) {
	for _, theme := range allLogoThemes {
		t.Run(theme, func(t *testing.T) {
			picture := logoPictureForTheme(theme).Src
			logo := logoForTheme(theme).Bounds()
			require.Greater(t, picture.Bounds().Dy(), logo.Dy())
			assert.InDelta(t,
				float64(logo.Dx())/float64(logo.Dy()),
				float64(picture.Bounds().Dx())/float64(picture.Bounds().Dy()), 0.005,
				"the picture is stretched over the logo's layout")
		})
	}
	assert.NotEqual(t, logoPictureForTheme("default").Src, logoPictureForTheme("hopper").Src)
}

// drawCells returns the cells c draws when it is w by h cells.
func drawCells(c tui.Component, w, h int) [][]term.Cell {
	c.Resize(w, h)
	buf := cell.NewBufferWriter(context.Background(), w, h)
	c.Draw(buf)
	return buf.RawCells()
}

func TestLogoWallpaperIsBlocksOnBlankBraille(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {200, 60}, {30, 10}} {
		w, h := size[0], size[1]
		cells := drawCells(newLogoSpan(logoThemeDefault, nil), w, h)

		blocks := 0
		for y, row := range cells {
			for x, c := range row {
				require.Contains(t, []rune{braille.Blank, braille.Block}, c.Ch,
					"%dx%d: cell %d,%d", w, h, x, y)
				require.Equal(t, term.ColorDefault, c.Bg)
				if c.Ch == braille.Block {
					blocks++
				}
			}
		}
		assert.Equal(t, braille.Blank, cells[0][0].Ch, "%dx%d: padding is blank", w, h)
		assert.Equal(t, braille.Blank, cells[h-1][w-1].Ch, "%dx%d: padding is blank", w, h)
		assert.Positive(t, blocks, "%dx%d: no logo drawn", w, h)
	}
}

func TestLogoWallpaperFitsTheCenteredLogo(t *testing.T) {
	cellSize := func() (int, int) { return 9, 20 }
	for _, size := range [][2]int{{200, 60}, {120, 40}, {80, 24}} {
		w, h := size[0], size[1]
		var logo image.Rectangle
		for y, row := range drawCells(newLogoSpan(logoThemeDefault, cellSize), w, h) {
			for x, c := range row {
				if c.Ch != braille.Blank {
					logo = logo.Union(image.Rect(x, y, x+1, y+1))
				}
			}
		}
		// Windows this wide fit the logo to their height.
		assert.InDelta(t, 0.384*float64(h), float64(logo.Dy()), 1, "%dx%d: %v", w, h, logo)
		assert.InDelta(t, float64(w)/2, float64(logo.Min.X+logo.Max.X)/2, 1,
			"%dx%d: %v is centered", w, h, logo)
	}
}

func newThemedWallpaper(t *testing.T, themeName func() string) *themedWallpaper {
	t.Helper()
	w, ok := makeRuneLogo(themeName, nil).Wallpaper.NewComponent().(*themedWallpaper)
	require.True(t, ok)
	return w
}

func drawThemedWallpaper(t *testing.T, w *themedWallpaper) {
	t.Helper()
	w.Resize(80, 24)
	writer := cell.NewBufferWriter(context.Background(), 80, 24)
	w.Draw(writer)
}

func TestThemedWallpaperSwapsLogoOnThemeChange(t *testing.T) {
	theme := "carmack"
	w := newThemedWallpaper(t, func() string { return theme })

	drawThemedWallpaper(t, w)
	require.Equal(t, "carmack", w.current)
	first := w.child
	require.NotNil(t, first)

	drawThemedWallpaper(t, w)
	require.Same(t, first, w.child, "child should be reused when theme is unchanged")

	theme = "hopper"
	drawThemedWallpaper(t, w)
	require.Equal(t, "hopper", w.current)
	require.NotSame(t, first, w.child, "child should be rebuilt on theme change")
}

func TestThemedWallpaperNilThemeNameUsesDefault(t *testing.T) {
	w := newThemedWallpaper(t, nil)
	require.Equal(t, logoThemeDefault, w.resolveTheme())

	drawThemedWallpaper(t, w)
	require.Equal(t, logoThemeDefault, w.current)
	require.NotNil(t, w.child)
}

func TestThemedWallpaperDrawsForTheCellSize(t *testing.T) {
	cellSize := func() (int, int) { return 10, 10 }
	themed := makeRuneLogo(nil, cellSize).Wallpaper.NewComponent()
	themed.Resize(80, 24)
	got := cell.NewBufferWriter(context.Background(), 80, 24)
	themed.Draw(got)

	assert.Equal(t, drawCells(newLogoSpan(logoThemeDefault, cellSize), 80, 24), got.RawCells())
	assert.NotEqual(t, drawCells(newLogoSpan(logoThemeDefault, nil), 80, 24), got.RawCells(),
		"square cells must draw the logo differently than tall ones")
}

func TestThemedWallpaperFallsBackToACenteredPicture(t *testing.T) {
	cellSize := func() (int, int) { return 9, 20 }
	ctx := cell.ContextWithPixelSize(context.Background(), cell.PixelSize{Width: 9, Height: 20})
	for _, theme := range []string{"default", "hopper"} {
		themeName := func() string { return theme }
		wallpaper := makeRuneLogo(themeName, cellSize).Wallpaper.NewComponent()
		wallpaper.Resize(120, 40)
		buf := cell.NewBufferWriter(ctx, 120, 40)
		wallpaper.Draw(buf)

		for y, row := range buf.RawCells() {
			for x, c := range row {
				require.Equal(t, braille.Blank, c.Ch, "%s: %d,%d", theme, x, y)
			}
		}
		require.Len(t, buf.Images(), 1, theme)
		picture := buf.Images()[0]
		rect := picture.Visible()
		assert.InDelta(t, 60, (rect.Min.X+rect.Max.X)/2, 1, theme)
		assert.InDelta(t, 20, (rect.Min.Y+rect.Max.Y)/2, 1, theme)
		assert.InDelta(t, 0.384*40, rect.Dy(), 1, theme)
		assert.Equal(t, term.ImageFitFill, picture.Fit, theme)
	}
}

func TestRuneWallpaperReusesRenderingAcrossWindows(t *testing.T) {
	theme := "romero"
	wallpaper := makeRuneLogo(func() string { return theme }, nil).Wallpaper
	a, b := wallpaper.NewComponent(), wallpaper.NewComponent()
	defer a.Close()
	defer b.Close()
	device := &gshadertest.Device{}
	draw := func(w browser.ComponentCloser) term.Image {
		buf := cell.NewBufferWriter(device.Context(t.Context()), 80, 24)
		w.Draw(buf)
		require.Len(t, buf.Images(), 1)
		return buf.Images()[0]
	}
	a.Resize(80, 24)
	b.Resize(80, 24)
	first := draw(a)
	for _, name := range []string{"romero", "carmack", "hopper"} {
		theme = name
		left, right := draw(a), draw(b)
		assert.Equal(t, first.ID, left.ID)
		assert.Equal(t, left.ID, right.ID)
		assert.Equal(t, left.Version, right.Version, name)
		if name == "hopper" {
			assert.Greater(t, left.Version, first.Version, "a different picture invalidates the rendering")
		} else {
			assert.Equal(t, first.Version, left.Version, "the base picture keeps its resource ID")
		}
	}
}

func TestRuneWallpaperUsesTheLivePaletteAndLogo(t *testing.T) {
	theme := "romero"
	w := makeRuneLogo(func() string { return theme }, nil).Wallpaper.NewComponent()
	defer w.Close()
	w.Resize(80, 24)
	device := &gshadertest.Device{}
	for _, name := range []string{"romero", "hopper"} {
		theme = name
		buf := cell.NewBufferWriter(device.Context(t.Context()), 80, 24)
		w.Draw(buf)
		require.Len(t, buf.Images(), 1)
		node := device.Calls[len(device.Calls)-1].Node.(gshader.RunNode)
		assert.Same(t, wallpaperProgram, node.Program)
		assert.EqualValues(t, 1, node.Uniforms["Total"], "the wallpaper at rest has no animation")
		assert.Equal(t, term.ColorRed, node.Uniforms["Red"])
		assert.Equal(t, term.ColorYellow, node.Uniforms["Yellow"])
		assert.Equal(t, term.ColorFuchsia, node.Uniforms["Fuchsia"])
		assert.Equal(t, term.ColorBlue, node.Uniforms["Blue"])
		require.Len(t, node.Inputs, 2)
		assert.Same(t, logoPictureForTheme(name).Src, node.Inputs[1].(gshader.ResourceNode).Src)
	}
}

func TestRuneWallpaperCompiles(t *testing.T) {
	h := shaderdevicetest.New(t)
	for _, fog := range []bool{false, true} {
		_, err := h.Render(logoShader("romero", fog), 0, 1, image.Pt(80, 24))
		require.NoError(t, err)
	}
}

func TestRuneGlowFollowsTheLogoSilhouette(t *testing.T) {
	mask := logoGlow().(gshader.ResourceNode).Src
	width, height := mask.Bounds().Dx(), mask.Bounds().Dy()
	halo := func(x, y int) uint32 {
		r, _, _, _ := mask.At(x, y).RGBA()
		return r
	}
	assert.Zero(t, halo(0, height/2), "the local glow fades into the wider fog")
	assert.Positive(t, halo(width/4-1, height/2), "light spills past the left elbow")
	assert.Greater(t, halo(5*width/8, 3*height/8), halo(3*width/8, 5*height/8),
		"the mask follows the upper right bend rather than a centered oval")
}

func TestRuneWallpaperCoversThePaneAcrossResizes(t *testing.T) {
	w := makeRuneLogo(nil, func() (int, int) { return 9, 20 }).Wallpaper.NewComponent()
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
		require.Equal(t, pane, buf.Images()[0].Bounds(), "the fog reaches the frame")
		require.Equal(t, term.ImageLayerBelowText, buf.Images()[0].Layer)
		node := device.Calls[len(device.Calls)-1].Node.(gshader.RunNode)
		require.Equal(t, float32(0.384), node.Uniforms["LogoScale"])
		require.Equal(t, float32(1), node.Uniforms["Fog"])
	}
}

func TestThemedWallpaperDrawsThePictureOnAConfiguredBackground(t *testing.T) {
	const width, height = 120, 40
	cellSize := func() (int, int) { return 9, 20 }
	cfg := browser.DefaultConfig()
	cfg.Wallpaper.NewComponent = makeRuneLogo(nil, cellSize).NewOnBackground
	cfg.Wallpaper.BackgroundAttr = term.Attributes{Bg: term.ColorBlue}
	b := browser.NewComponent(cfg)
	b.Resize(width, height)

	device := &gshadertest.Device{CellSize: image.Pt(9, 20)}
	buf := cell.NewBufferWriter(device.Context(t.Context()), width, height)
	b.Draw(buf)

	require.Len(t, device.Calls, 1)
	assert.NotContains(t, device.Calls[0].Node.(gshader.RunNode).Uniforms, "Fog")
	require.Len(t, buf.Images(), 1)
	under := buf.Images()[0].Visible()
	for y := under.Min.Y; y < under.Max.Y; y++ {
		for x := under.Min.X; x < under.Max.X; x++ {
			c := buf.RawCells()[y][x]
			require.Equal(t, term.ColorBlue, c.Bg, "%d,%d", x, y)
		}
	}
}

func TestUnstableBuildLogoForTheme(t *testing.T) {
	base := unstableBuildLogoForTheme("default")
	for _, theme := range allLogoThemes {
		t.Run(theme, func(t *testing.T) {
			img := unstableBuildLogoForTheme(theme)
			require.Same(t, img, unstableBuildLogoForTheme(theme))
			require.Equal(t, base.Bounds(), img.Bounds(),
				"variants must lay out like the base logo")
			if theme == "hopper" {
				assert.NotEqual(t, base, img)
			} else {
				assert.Same(t, base, img)
			}
		})
	}
}

func drawUnstableBuildWallpaper(theme string, w, h int) [][]term.Cell {
	return drawCells(makeUnstableBuildWallpaper(func() string { return theme }).NewComponent(), w, h)
}

func TestUnstableBuildWallpaperIsAsciiArtOnThinSpaces(t *testing.T) {
	const w, h = 120, 40
	for _, theme := range []string{"default", "hopper"} {
		thin, blocks := 0, 0
		for y, row := range drawUnstableBuildWallpaper(theme, w, h) {
			for x, c := range row {
				switch c.Ch {
				case '\u2009':
					thin++
				case '▓':
					blocks++
				default:
					require.Contains(t, []rune{0, ' '}, c.Ch, "%s: %d,%d", theme, x, y)
				}
			}
		}
		assert.Positive(t, thin, "%s: no blank cells drawn", theme)
		assert.Positive(t, blocks, "%s: no logo drawn", theme)
	}
	assert.NotEqual(t, drawUnstableBuildWallpaper("default", w, h),
		drawUnstableBuildWallpaper("hopper", w, h), "hopper has its own logo")
}

func TestRuneLogoHasItsIntro(t *testing.T) {
	logo := makeRuneLogo(func() string { return "hopper" }, func() (int, int) { return 9, 20 })
	assert.NotNil(t, logo.Wallpaper.NewComponent)
	assert.Positive(t, logo.ShaderFPS)
	assert.Positive(t, logo.ShaderDuration)
}

func TestUnstableBuildLogoHasNoIntro(t *testing.T) {
	logo := makeUnstableBuildLogo()
	assert.NotNil(t, logo.Wallpaper.NewComponent)
	assert.Zero(t, logo.ShaderDuration)
}
