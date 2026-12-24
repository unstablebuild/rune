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
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/ide"
)

//go:embed wallpaper.kage
var wallpaperKage []byte

var wallpaperProgram = gshader.MustProgram("wallpaper.kage", wallpaperKage)

// logoScale is the share of the window's height the mark spans, or of its
// width in a window too narrow for that.
const logoScale = 0.384

// runeArt is Rune's name, drawn where there are no graphics.
var runeArt = strings.Join([]string{
	` ____  _   _ _   _ _____`,
	`|  _ \| | | | \ | | ____|`,
	`| |_) | | | |  \| |  _|`,
	`|  _ <| |_| | |\  | |___`,
	`|_| \_\\___/|_| \_|_____|`,
}, "\n")

// makeRuneLogo returns the Rune logo of the GUI: the mark, drawn in the
// colors of the live theme, with its intro.
func makeRuneLogo() ide.Logo {
	makeWindow := func(fog bool) func() browser.ComponentCloser {
		key := term.NewImageID()
		return func() browser.ComponentCloser {
			return &runeWallpaper{key: key, fog: fog}
		}
	}
	return ide.Logo{
		Wallpaper:       browser.Wallpaper{NewComponent: makeWindow(true)},
		NewOnBackground: makeWindow(false),
		ShaderFPS:       60,
		ShaderDuration:  3200 * time.Millisecond,
	}
}

// makeTerminalLogo returns the Rune logo of the terminal, which has no
// intro.
func makeTerminalLogo() ide.Logo {
	return ide.Logo{
		Wallpaper: browser.Wallpaper{NewComponent: func() browser.ComponentCloser {
			return browser.NopCloser(newRuneArt())
		}},
	}
}

func newRuneArt() tui.Component {
	return component.NewStringWithConfig(runeArt, component.StringConfig{
		Alignment: component.AlignmentCentered,
	})
}

func logoShader(fog bool) gshader.Shader {
	u := gshader.Uniforms{
		"LogoScale": float32(logoScale),
		"Yellow":    term.ColorYellow,
		"Red":       term.ColorRed,
		"Green":     term.ColorGreen,
	}
	if fog {
		u["Fog"] = float32(1)
	}
	return gshader.Generator(wallpaperProgram, u)
}

// runeWallpaper draws the mark where the GPU can, restarting it with each
// intro, and Rune's name elsewhere. Windows of the same size and
// background style share one rendering.
type runeWallpaper struct {
	key    term.ImageID
	fog    bool
	start  time.Time
	child  *gshader.Component
	width  int
	height int
}

func (w *runeWallpaper) Resize(width, height int) {
	w.width, w.height = width, height
	if w.child != nil {
		w.child.Resize(width, height)
	}
}

func (w *runeWallpaper) Draw(writer term.Writer) {
	cfg := ide.WallpaperIntroFromContext(writer.Context())
	if w.child == nil || !cfg.Start.Equal(w.start) {
		_ = w.Close()
		cfg.Key, cfg.Layer, cfg.Backdrop = w.key, term.ImageLayerBelowText, w.fog
		cfg.Fallback = newRuneArt()
		w.child = gshader.New(nil, logoShader(w.fog), cfg)
		w.start = cfg.Start
		w.child.Resize(w.width, w.height)
	}
	w.child.Draw(writer)
}

func (w *runeWallpaper) Close() error {
	if w.child == nil {
		return nil
	}
	return w.child.Close()
}
