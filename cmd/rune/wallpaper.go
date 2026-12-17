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
	_ "embed"
	"image"
	"sync"
	"time"

	"github.com/disintegration/imaging"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/component/asciiart"
	"unstable.build/rune/internal/component/braille"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/ide"
)

//go:embed wallpaper.kage
var wallpaperKage []byte

var wallpaperProgram = gshader.MustProgram("wallpaper.kage", wallpaperKage)

const logoScale = 0.384

// Both logo variants share a silhouette. Packing the broad halo and narrow
// edge coverage together lets the shader sample both with one filter.
var logoGlow = sync.OnceValue(func() gshader.Node {
	size := logoImageBase.Bounds().Size()
	logo := imaging.Resize(logoImageBase, size.X/2, size.Y/2, imaging.Linear)
	padded := imaging.PasteCenter(image.NewNRGBA(logoImageBase.Bounds()), logo)
	height := float64(logo.Bounds().Dy())
	halo := imaging.Blur(padded, 0.10*height)
	edge := imaging.Blur(padded, 0.024*height)
	mask := image.NewRGBA(padded.Bounds())
	for i := 0; i < len(mask.Pix); i += 4 {
		mask.Pix[i] = halo.Pix[i+3]
		mask.Pix[i+1] = edge.Pix[i+3]
		mask.Pix[i+3] = 255
	}
	return gshader.Resource(mask, term.NewImageID(), 0)
})

// makeRuneLogo returns the Rune logo of the GUI, drawn for the live GUI
// theme themeName reports and the font cellPixelSize reports, with its
// intro.
func makeRuneLogo(
	themeName func() string, cellPixelSize func() (width, height int),
) ide.Logo {
	newLogo := func(theme string) tui.Component { return newLogoSpan(theme, cellPixelSize) }
	makeWindow := func(fog bool) func() browser.ComponentCloser {
		key := term.NewImageID()
		return func() browser.ComponentCloser {
			return &themedWallpaper{themeName: themeName, newLogo: newLogo, key: key, fog: fog}
		}
	}
	return ide.Logo{
		Wallpaper:       browser.Wallpaper{NewComponent: makeWindow(true)},
		NewOnBackground: makeWindow(false),
		ShaderFPS:       60,
		ShaderDuration:  1800 * time.Millisecond,
	}
}

// makeUnstableBuildLogo returns the Unstable Build logo of the terminal,
// which has no intro.
func makeUnstableBuildLogo() ide.Logo {
	return ide.Logo{
		Wallpaper: makeUnstableBuildWallpaper(func() string { return logoThemeDefault }),
	}
}

// Without a shader device, keep the same centered logo as a picture or,
// on writers without images, as blocks.
func newLogoSpan(theme string, cellPixelSize func() (width, height int)) tui.Component {
	art := braille.NewComponent(logoForTheme(theme), cellPixelSize, braille.Blocks)
	art.WithPicture(func() image.Image { return logoPictureForTheme(theme).Src })
	span := component.NewSpan(art, component.SpanConfig{
		PadHorizontalPerc: 1 - logoScale,
		PadVerticalPerc:   1 - logoScale,
		ContentAlignment:  component.AlignmentCentered,
	})
	return component.NewBackground(span, term.NewCell(braille.Blank, 1, term.Attributes{}))
}

func logoShader(theme string, fog bool) gshader.Shader {
	u := gshader.Uniforms{
		"LogoScale": float32(logoScale),
		"Red":       term.ColorRed,
		"Yellow":    term.ColorYellow,
		"Fuchsia":   term.ColorFuchsia,
		"Blue":      term.ColorBlue,
	}
	if fog {
		u["Fog"] = float32(1)
	}
	return gshader.Generator(wallpaperProgram, u, logoGlow(), logoPictureForTheme(theme))
}

func makeUnstableBuildWallpaper(themeName func() string) browser.Wallpaper {
	return browser.Wallpaper{
		NewComponent: func() browser.ComponentCloser {
			return &themedWallpaper{themeName: themeName, newLogo: func(theme string) tui.Component {
				return newUnstableBuildSpan(unstableBuildLogoForTheme(theme))
			}}
		},
	}
}

// newUnstableBuildSpan builds the centered ascii art that renders img as a
// wallpaper, leaving its darkest cells blank.
func newUnstableBuildSpan(img image.Image) tui.Component {
	cfg := asciiart.DefaultConfig()
	cfg.Color = true
	cfg.MaintainAspectRatio = true
	cfg.DensityCharacters = "\u2009▓▓▓▓▓▓▓▓▓"
	art := asciiart.NewComponent(img, cfg)
	return component.NewSpan(art, component.SpanConfig{
		PadHorizontalPerc: 0.4,
		PadVerticalPerc:   0.2,
		ContentAlignment:  component.AlignmentCentered,
	})
}

// themedWallpaper follows the live theme. Only the GUI logo has a GPU
// rendering, shared by windows of the same size and background style.
type themedWallpaper struct {
	themeName func() string
	newLogo   func(theme string) tui.Component
	key       term.ImageID
	fog       bool
	shader    gshader.Shader
	start     time.Time
	current   string
	child     tui.Component
	width     int
	height    int
}

func (w *themedWallpaper) resolveTheme() string {
	return resolveLogoTheme(w.themeName)
}

func resolveLogoTheme(themeName func() string) string {
	if themeName == nil {
		return logoThemeDefault
	}
	if name := themeName(); name != "" {
		return name
	}
	return logoThemeDefault
}

func (w *themedWallpaper) Resize(width, height int) {
	w.width, w.height = width, height
	if w.child != nil {
		w.child.Resize(width, height)
	}
}

func (w *themedWallpaper) Draw(writer term.Writer) {
	theme := w.resolveTheme()
	var cfg gshader.Config
	if w.key != 0 {
		cfg = ide.WallpaperIntroFromContext(writer.Context())
	}
	if w.child == nil || theme != w.current || !cfg.Start.Equal(w.start) {
		_ = w.Close()
		w.child = w.newLogo(theme)
		if w.key != 0 {
			if w.shader == nil || theme != w.current {
				w.shader = logoShader(theme, w.fog)
			}
			cfg.Key, cfg.Layer, cfg.Backdrop = w.key, term.ImageLayerBelowText, w.fog
			cfg.Fallback = w.child
			w.child = gshader.New(nil, w.shader, cfg)
		}
		w.current, w.start = theme, cfg.Start
		w.child.Resize(w.width, w.height)
	}
	w.child.Draw(writer)
}

func (w *themedWallpaper) Close() error {
	if c, ok := w.child.(browser.ComponentCloser); ok {
		return c.Close()
	}
	return nil
}
