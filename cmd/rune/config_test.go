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
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/term"
	"go.uber.org/mock/gomock"

	"unstable.build/rune/internal/browser/browsertest"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/ide"
	"unstable.build/rune/internal/ide/idestatus"
	"unstable.build/rune/internal/sounds"
	"unstable.build/rune/internal/term/gui"
)

func TestIDEConfigOverlaySubscriptResolvesDefaultTree(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.star")
	require.NoError(t, os.WriteFile(path,
		[]byte("config[\"terminal\"][\"initial_reservoir\"] = 2\n"), 0o644))

	cfg, err := rootConfig(path)
	require.NoError(t, err)

	term, err := cfg.GetConfig("terminal")
	require.NoError(t, err)
	got, err := term.GetInt("initial_reservoir")
	require.NoError(t, err)
	assert.Equal(t, 2, got)
}

func TestRootConfigIncludesFromTheDataDir(t *testing.T) {
	dataDir := t.TempDir()
	prev := *flagDataPath
	*flagDataPath = dataDir
	t.Cleanup(func() { *flagDataPath = prev })
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, "etc"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "etc", "pkg.yaml"),
		[]byte("telemetry:\n  enabled: false\n"), 0o644))

	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path,
		[]byte("include:\n  - $RUNE_DATADIR/etc/pkg.yaml\n"), 0o644))

	cfg, err := rootConfig(path)
	require.NoError(t, err)
	assert.False(t, ide.TelemetryEnabled(cfg))
}

func TestTelemetryEnabledFromUserConfig(t *testing.T) {
	dir := t.TempDir()
	assert.True(t, ide.TelemetryEnabled(mustLoadConfig(t,
		filepath.Join(dir, "missing.yaml"))))

	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path,
		[]byte("telemetry:\n  enabled: false\n"), 0o644))
	assert.False(t, ide.TelemetryEnabled(mustLoadConfig(t, path)))
}

func TestDefaultSearchIndexing(t *testing.T) {
	cfg := mustLoadConfig(t, filepath.Join(t.TempDir(), "config.star"))
	for _, tt := range []struct {
		section, key string
		want         bool
	}{
		{"search", "regex_enabled", true},
		{"search", "symbols_enabled", true},
		{"search", "semantic_enabled", false},
	} {
		t.Run(tt.section+"."+tt.key, func(t *testing.T) {
			section, err := cfg.GetConfig(tt.section)
			require.NoError(t, err)
			got, err := section.GetBool(tt.key)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDefaultConfigShowsTheLogoWithItsIntro(t *testing.T) {
	cfg := mustLoadConfig(t, filepath.Join(t.TempDir(), "config.star"))

	workspace, err := cfg.GetConfig("workspace")
	require.NoError(t, err)
	for key, want := range map[string]string{
		"wallpaper_script":             "",
		"wallpaper_image_ascii":        "",
		"wallpaper_ascii":              "",
		"wallpaper_density_characters": " ▓▓▓▓",
	} {
		got, err := workspace.GetString(key)
		require.NoError(t, err, key)
		assert.Equal(t, want, got, key)
	}
	image, err := workspace.GetMap("wallpaper_image")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"path": "", "width": "60%", "height": "60%", "fit": "contain",
	}, image)
	shader, err := workspace.GetConfig("wallpaper_shader")
	require.NoError(t, err)
	name, err := shader.GetString("shader")
	require.NoError(t, err)
	assert.Empty(t, name, "no shader, so the logo shows")
	fps, err := shader.GetInt("fps")
	require.NoError(t, err)
	assert.Equal(t, 30, fps)
	duration, err := shader.GetString("duration")
	require.NoError(t, err)
	assert.Equal(t, "10s", duration)
	animate, err := shader.GetBool("animate")
	require.NoError(t, err)
	assert.True(t, animate)
	underFrame, err := shader.GetBool("under_frame")
	require.NoError(t, err)
	assert.True(t, underFrame, "the GUI's frame draws its lines along the outer edge of its cells")

	animations, err := cfg.GetConfig("animations")
	require.NoError(t, err)
	intro, err := animations.GetBool("intro")
	require.NoError(t, err)
	assert.True(t, intro)
}

func TestPendingTabRevealDefaults(t *testing.T) {
	for _, tt := range []struct {
		file, overlay, waiting, reveal string
	}{
		{"defaults.yaml", "", "warp", ""},
		{"theme.yaml", "animations:\n  pending_tab:\n    shader: water\n", "water", ""},
		{"config.star", `config["animations"]["pending_tab"]["reveal"]["shader"] = "custom.kage"`, "warp", "custom.kage"},
	} {
		t.Run(tt.file, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tt.file)
			if tt.overlay != "" {
				require.NoError(t, os.WriteFile(path, []byte(tt.overlay), 0o644))
			}
			cfg, err := ide.Config(path, ide.StarlarkDefaultConfig(defaultStarlarkConfig, true, false))
			require.NoError(t, err)
			animations, err := cfg.GetConfig("animations")
			require.NoError(t, err)
			pending, err := animations.GetConfig("pending_tab")
			require.NoError(t, err)
			shader, err := pending.GetString("shader")
			require.NoError(t, err)
			assert.Equal(t, tt.waiting, shader)
			reveal, err := pending.GetConfig("reveal")
			require.NoError(t, err)
			shader, err = reveal.GetString("shader")
			require.NoError(t, err)
			assert.Equal(t, tt.reveal, shader)
			duration, err := reveal.GetString("duration")
			require.NoError(t, err)
			assert.Equal(t, "400ms", duration)
			fps, err := reveal.GetInt("fps")
			require.NoError(t, err)
			assert.Equal(t, 60, fps)
		})
	}
}

func TestWallpaperImageOverridesTheDefaultSection(t *testing.T) {
	section := func(path string) map[string]any {
		return map[string]any{"path": path, "width": "60%", "height": "60%", "fit": "contain"}
	}
	tests := []struct {
		name   string
		file   string
		config string
		want   any
	}{
		{
			name:   "a path in YAML",
			file:   "config.yaml",
			config: "workspace:\n  wallpaper_image: ~/a.png\n",
			want:   "~/a.png",
		},
		{
			name:   "a section in YAML",
			file:   "config.yaml",
			config: "workspace:\n  wallpaper_image:\n    path: ~/a.png\n    fit: cover\n",
			want:   map[string]any{"path": "~/a.png", "width": "60%", "height": "60%", "fit": "cover"},
		},
		{
			name:   "a path in Starlark",
			file:   "config.star",
			config: "config[\"workspace\"][\"wallpaper_image\"] = \"~/a.png\"\n",
			want:   "~/a.png",
		},
		{
			name:   "the path of the section in Starlark",
			file:   "config.star",
			config: "config[\"workspace\"][\"wallpaper_image\"][\"path\"] = \"~/a.png\"\n",
			want:   section("~/a.png"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tt.file)
			require.NoError(t, os.WriteFile(path, []byte(tt.config), 0o644))
			workspace, err := mustLoadConfig(t, path).GetConfig("workspace")
			require.NoError(t, err)
			var got any
			workspace.Iterate(func(k string, v any) {
				if k == "wallpaper_image" {
					got = v
				}
			})
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDeprecatedWallpaperKeyIsKeptOverTheDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("workspace:\n  wallpaper: art\n"), 0o644))

	workspace, err := mustLoadConfig(t, path).GetConfig("workspace")
	require.NoError(t, err)
	old, err := workspace.GetString("wallpaper")
	require.NoError(t, err)
	assert.Equal(t, "art", old)
	ascii, err := workspace.GetString("wallpaper_ascii")
	require.NoError(t, err)
	assert.Empty(t, ascii, "the empty default defers to the deprecated key")
}

func mustLoadConfig(t *testing.T, path string) config.Config {
	t.Helper()
	cfg, err := rootConfig(path)
	require.NoError(t, err)
	return cfg
}

func TestDefaultQuickMenuButtons(t *testing.T) {
	cfg, err := ide.Config(filepath.Join(t.TempDir(), "config.star"),
		runeDefaultConfig())
	require.NoError(t, err)

	guiCfg, err := cfg.GetConfig("gui")
	require.NoError(t, err)
	entries, err := guiCfg.GetSlice("quick_menu")
	require.NoError(t, err)
	require.Len(t, entries, 17)

	buttons := ide.QuickMenuButtons(cfg)
	assert.Len(t, buttons, len(entries),
		"every shipped quick menu entry must survive validation")

	var specs []imageuri.Spec
	for _, button := range buttons {
		for _, uri := range []string{button.Sprite.Idle, button.Sprite.Hover, button.Sprite.Pressed} {
			specs = append(specs, imageuri.Spec{URI: uri})
		}
	}
	images := imageuri.NewCache(storagestub.NewInMemoryService()).
		Refresh(t.Context(), specs, nil).Images
	require.Len(t, images, 3*len(buttons), "each stock button ships distinct idle, hover and pressed sprites")
	seen := make(map[string]bool, len(buttons))
	for _, button := range buttons {
		for _, uri := range []string{button.Sprite.Idle, button.Sprite.Hover, button.Sprite.Pressed} {
			require.Contains(t, uri, "builtin://quickmenu/")
			require.NotNil(t, images[uri].Image, "%s must decode offline", uri)
			assert.Equal(t, image.Pt(96, 96), images[uri].Image.Bounds().Size(), uri)
		}
		assert.NotEmpty(t, button.Title, "%q has no title", button.ID())
		assert.False(t, seen[button.ID()], "duplicate command %q", button.ID())
		seen[button.ID()] = true
	}
}

func TestGetGUIKeyMapping(t *testing.T) {
	t.Run("parses valid mappings", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		b := browsertest.NewMockBrowser(ctrl)

		cfg := config.MapConfig(map[string]any{
			"key_mapping": map[string]any{
				"<capslock>": "<esc>",
				"<numlock>":  "a",
			},
		})

		got := getGUIKeyMapping(b, cfg)
		want := map[term.KeyComb]term.KeyComb{
			{Key: term.KeyCapsLock}: {Key: term.KeyEsc},
			{Key: term.KeyNumLock}:  {Ch: 'a'},
		}
		assert.Equal(t, want, got)
	})

	t.Run("returns nil when absent", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		b := browsertest.NewMockBrowser(ctrl)

		got := getGUIKeyMapping(b, config.MapConfig(map[string]any{}))
		assert.Nil(t, got)
	})

	t.Run("skips invalid entries and notifies", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		b := browsertest.NewMockBrowser(ctrl)
		// One report for the bad source, one for the bad target, one for
		// the non-string value.
		b.EXPECT().Notify(gomock.Any(), gomock.Any(), gomock.Any()).
			Return("", nil).Times(3)

		cfg := config.MapConfig(map[string]any{
			"key_mapping": map[string]any{
				"<capslock>":   "<esc>",
				"<not-a-key>":  "<esc>",
				"<numlock>":    "<also-bad>",
				"<scrolllock>": 42,
			},
		})

		got := getGUIKeyMapping(b, cfg)
		want := map[term.KeyComb]term.KeyComb{
			{Key: term.KeyCapsLock}: {Key: term.KeyEsc},
		}
		assert.Equal(t, want, got)
	})
}

func TestGetGUIAltModifier(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.Config
		want gui.AltModifier
	}{
		{"absent reserves neither", config.MapConfig(map[string]any{}), gui.AltModifierNone},
		{"none", config.MapConfig(map[string]any{"alt_modifier": "none"}), gui.AltModifierNone},
		{"right", config.MapConfig(map[string]any{"alt_modifier": "right"}), gui.AltModifierRight},
		{"left", config.MapConfig(map[string]any{"alt_modifier": "left"}), gui.AltModifierLeft},
		{"case-insensitive", config.MapConfig(map[string]any{"alt_modifier": "Right"}), gui.AltModifierRight},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			b := browsertest.NewMockBrowser(ctrl)
			require.Equal(t, tc.want, getGUIAltModifier(b, tc.cfg))
		})
	}

	t.Run("invalid value reserves neither", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		b := browsertest.NewMockBrowser(ctrl)
		b.EXPECT().Notify(gomock.Any(), gomock.Any(), gomock.Any()).Return("", nil)

		got := getGUIAltModifier(b, config.MapConfig(map[string]any{"alt_modifier": "middle"}))
		require.Equal(t, gui.AltModifierNone, got)
	})
}

func TestGetGUIAltModifierUnconfigured(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path,
		[]byte("gui:\n  default_theme: romero\n"), 0o644))

	guiCfg, err := mustLoadConfig(t, path).GetConfig("gui")
	require.NoError(t, err)

	ctrl := gomock.NewController(t)
	b := browsertest.NewMockBrowser(ctrl)
	require.Equal(t, gui.AltModifierNone, getGUIAltModifier(b, guiCfg))
}

func TestGetCursorEffect(t *testing.T) {
	dir := t.TempDir()
	shaderPath := filepath.Join(dir, "cursor.kage")
	require.NoError(t, os.WriteFile(shaderPath, []byte("package main"), 0o644))
	t.Setenv("RUNE_TEST_SHADER_DIR", dir)
	cursor := func(v any) config.Config {
		return config.MapConfig(map[string]any{
			"animations": map[string]any{"cursor": v},
		})
	}

	cases := []struct {
		name         string
		cfg          config.Config
		wantSrc      []byte
		wantDuration time.Duration
		wantNotify   bool
	}{
		{name: "no animations is off", cfg: config.MapConfig(map[string]any{})},
		{
			name: "absent is off",
			cfg:  config.MapConfig(map[string]any{"animations": map[string]any{}}),
		},
		{
			name: "animations of the wrong type is off",
			cfg:  config.MapConfig(map[string]any{"animations": "off"}),
		},
		{name: "false is off", cfg: cursor(false)},
		{
			name:         "true plays the built-in trail",
			cfg:          cursor(true),
			wantSrc:      gui.CursorTrailShader,
			wantDuration: defaultCursorEffectDuration,
		},
		{
			name:       "cursor of the wrong type",
			cfg:        cursor("yes"),
			wantNotify: true,
		},
		{
			name: "disabled",
			cfg:  cursor(map[string]any{"enabled": false, "duration": "1s"}),
		},
		{
			name:       "enabled of the wrong type",
			cfg:        cursor(map[string]any{"enabled": "yes"}),
			wantNotify: true,
		},
		{
			name:         "enabled",
			cfg:          cursor(map[string]any{"enabled": true}),
			wantSrc:      gui.CursorTrailShader,
			wantDuration: defaultCursorEffectDuration,
		},
		{
			name:         "a section is on unless disabled",
			cfg:          cursor(map[string]any{}),
			wantSrc:      gui.CursorTrailShader,
			wantDuration: defaultCursorEffectDuration,
		},
		{
			name:         "duration",
			cfg:          cursor(map[string]any{"duration": "400ms"}),
			wantSrc:      gui.CursorTrailShader,
			wantDuration: 400 * time.Millisecond,
		},
		{
			name:       "invalid duration",
			cfg:        cursor(map[string]any{"duration": "soon"}),
			wantNotify: true,
		},
		{
			name:       "non-positive duration",
			cfg:        cursor(map[string]any{"duration": "0s"}),
			wantNotify: true,
		},
		{
			name:         "shader file with variables expanded",
			cfg:          cursor(map[string]any{"shader": "$RUNE_TEST_SHADER_DIR/cursor.kage"}),
			wantSrc:      []byte("package main"),
			wantDuration: defaultCursorEffectDuration,
		},
		{
			name:       "missing shader file",
			cfg:        cursor(map[string]any{"shader": filepath.Join(dir, "missing.kage")}),
			wantNotify: true,
		},
		{
			name:       "shader of the wrong type",
			cfg:        cursor(map[string]any{"shader": 42}),
			wantNotify: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			b := browsertest.NewMockBrowser(ctrl)
			if tc.wantNotify {
				b.EXPECT().Notify(gomock.Any(), gomock.Any(), gomock.Any()).Return("", nil)
			}
			src, duration := getCursorEffect(b, tc.cfg)
			assert.Equal(t, tc.wantSrc, src)
			assert.Equal(t, tc.wantDuration, duration)
		})
	}
}

func TestGetCursorEffectFromUserConfig(t *testing.T) {
	cases := []struct {
		name         string
		file         string
		config       string
		wantSrc      []byte
		wantDuration time.Duration
	}{
		{name: "off by default", file: "config.star"},
		{
			name:         "enabled in Starlark",
			file:         "config.star",
			config:       "config[\"animations\"][\"cursor\"][\"enabled\"] = True\n",
			wantSrc:      gui.CursorTrailShader,
			wantDuration: defaultCursorEffectDuration,
		},
		{
			name:         "true in YAML",
			file:         "config.yaml",
			config:       "animations:\n  cursor: true\n",
			wantSrc:      gui.CursorTrailShader,
			wantDuration: defaultCursorEffectDuration,
		},
		{
			name:         "enabled with a duration in YAML",
			file:         "config.yaml",
			config:       "animations:\n  cursor:\n    enabled: true\n    duration: 400ms\n",
			wantSrc:      gui.CursorTrailShader,
			wantDuration: 400 * time.Millisecond,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.file)
			require.NoError(t, os.WriteFile(path, []byte(tc.config), 0o644))

			ctrl := gomock.NewController(t)
			src, duration := getCursorEffect(browsertest.NewMockBrowser(ctrl),
				mustLoadConfig(t, path))
			assert.Equal(t, tc.wantSrc, src)
			assert.Equal(t, tc.wantDuration, duration)
		})
	}
}

func TestGetGUIFontSize(t *testing.T) {
	t.Run("returns 0 when absent to select DPI-aware default", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		b := browsertest.NewMockBrowser(ctrl)

		got := getGUIFontSize(b, config.MapConfig(map[string]any{}))
		assert.Equal(t, float64(0), got)
	})

	t.Run("returns configured size when set", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		b := browsertest.NewMockBrowser(ctrl)

		cfg := config.MapConfig(map[string]any{"font_size": 15.0})
		got := getGUIFontSize(b, cfg)
		assert.Equal(t, float64(15), got)
	})
}

func TestGetGUISoundVolume(t *testing.T) {
	cases := []struct {
		name string
		cfg  map[string]any
		want float64
		warn bool
	}{
		{name: "absent", cfg: map[string]any{}, want: 1},
		{name: "in range", cfg: map[string]any{"sound_volume": 0.4}, want: 0.4},
		{name: "mute", cfg: map[string]any{"sound_volume": 0}, want: 0},
		{name: "above range", cfg: map[string]any{"sound_volume": 3}, want: 1, warn: true},
		{name: "below range", cfg: map[string]any{"sound_volume": -1}, want: 0, warn: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			b := browsertest.NewMockBrowser(ctrl)
			if tc.warn {
				b.EXPECT().Notify(browserapi.LevelWarn, gomock.Any(), gomock.Any()).
					Return("", nil)
			}
			assert.Equal(t, tc.want, getGUISoundVolume(b, config.MapConfig(tc.cfg)))
		})
	}
}

func TestGetGUIMaxFPS(t *testing.T) {
	cases := []struct {
		name  string
		cfg   map[string]any
		want  int
		error bool
	}{
		{name: "absent", cfg: map[string]any{}, want: 60},
		{name: "set", cfg: map[string]any{"max_fps": 120}, want: 120},
		{name: "one", cfg: map[string]any{"max_fps": 1}, want: 1},
		{name: "zero", cfg: map[string]any{"max_fps": 0}, want: 60, error: true},
		{name: "negative", cfg: map[string]any{"max_fps": -30}, want: 60, error: true},
		{name: "not a number", cfg: map[string]any{"max_fps": "fast"}, want: 60, error: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			b := browsertest.NewMockBrowser(ctrl)
			if tc.error {
				b.EXPECT().Notify(browserapi.LevelError, gomock.Any(), gomock.Any()).
					Return("", nil)
			}
			assert.Equal(t, tc.want, getGUIMaxFPS(b, config.MapConfig(tc.cfg)))
		})
	}
}

func TestGetGUIColorThemesFocusBackground(t *testing.T) {
	cases := []struct {
		name  string
		theme map[string]any
		want  term.Color
		warn  bool
	}{
		{name: "absent is none", theme: map[string]any{"background": "#ffffff"}, want: term.ColorDefault},
		{
			name:  "a colour",
			theme: map[string]any{"focus_background": "#102030"},
			want:  term.NewRGBColor(0x10, 0x20, 0x30),
		},
		{name: "default is none", theme: map[string]any{"focus_background": "default"}, want: term.ColorDefault},
		{
			name:  "invalid",
			theme: map[string]any{"focus_background": map[string]any{}}, want: term.ColorDefault, warn: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			b := browsertest.NewMockBrowser(ctrl)
			if tc.warn {
				b.EXPECT().Notify(browserapi.LevelWarn, gomock.Any(), "test", gomock.Any()).
					Return("", nil)
			}
			themes := getGUIColorThemes(b, config.MapConfig(map[string]any{
				"themes": map[string]any{"test": tc.theme},
			}))
			assert.Equal(t, tc.want, themeColors(themes["test"]).FocusBackground)
		})
	}
}

func TestBuiltInThemesFocusBackground(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("editor:\n  mode: modal\n"), 0o644))
	cfg, err := ide.Config(path, runeDefaultConfig())
	require.NoError(t, err)
	guiCfg, ok, err := getGUIConfig(cfg)
	require.NoError(t, err)
	require.True(t, ok)
	ctrl := gomock.NewController(t)
	themes := getGUIColorThemes(browsertest.NewMockBrowser(ctrl), guiCfg)
	require.NotEmpty(t, themes)
	light := map[string]bool{"pike": true, "ritchie": true}
	for name, theme := range themes {
		colors := themeColors(theme)
		got := colors.FocusBackground
		if !light[name] {
			assert.Equal(t, term.ColorDefault, got,
				"%s keeps the look it has without a focus background", name)
			continue
		}
		require.NotEqual(t, term.ColorDefault, got, "%s colours the focus window", name)
		// The focus window reads as the theme's background highlighted, not
		// as another colour: a small step brighter. A channel already at 255
		// has no room to move.
		fr, fg, fb := got.RGB()
		br, bg, bb := colors.Default.Bg.RGB()
		brighter := false
		for _, step := range []int32{fr - br, fg - bg, fb - bb} {
			assert.True(t, step >= 0 && step <= 10,
				"%s steps %d from its background, want 0 to 10 brighter", name, step)
			brighter = brighter || step > 0
		}
		assert.True(t, brighter, "%s is brighter than its background", name)
	}
}

func TestBuiltInThemesSidebarShade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("editor:\n  mode: modal\n"), 0o644))
	cfg, err := ide.Config(path, runeDefaultConfig())
	require.NoError(t, err)
	guiCfg, ok, err := getGUIConfig(cfg)
	require.NoError(t, err)
	require.True(t, ok)
	themes := getGUIColorThemes(browsertest.NewMockBrowser(gomock.NewController(t)), guiCfg)
	require.NotEmpty(t, themes)
	// gap is the largest difference between the channels of a and b.
	gap := func(a, b term.Color) int32 {
		ar, ag, ab := a.RGB()
		br, bg, bb := b.RGB()
		return max(ar-br, br-ar, ag-bg, bg-ag, ab-bb, bb-ab)
	}
	for name, theme := range themes {
		def := themeColors(theme).Default
		shade := idestatus.SidebarShade(def)
		require.NotEqual(t, term.ColorDefault, shade, "%s shades its inbox's sidebar", name)
		gray, ok := theme.Colors[term.ColorGray.Tcell()]
		require.True(t, ok, "%s names its gray", name)
		for _, other := range []struct {
			what  string
			color term.Color
		}{
			{"the window's background", def.Bg},
			{"the selected card's and muted text's gray", term.FromTcellColor(gray)},
			{"the text", def.Fg},
		} {
			assert.GreaterOrEqual(t, gap(shade, other.color), int32(8),
				"%s's sidebar, %s, stands apart from %s, %s", name, shade, other.what, other.color)
		}
	}
}

func TestGetGUIAppIcon(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RUNE_TEST_ICON_DIR", dir)
	writePNG := func(name string, w, h int) string {
		path := filepath.Join(dir, name)
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, w, h))))
		require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o644))
		return path
	}
	iconPath := writePNG("icon.png", 64, 32)
	largePath := writePNG("large.png", maxAppIconSize+1, 1)
	textPath := filepath.Join(dir, "icon.txt")
	require.NoError(t, os.WriteFile(textPath, []byte("not an image"), 0o644))

	cases := []struct {
		name       string
		cfg        map[string]any
		wantIcon   bool
		wantNotify bool
	}{
		{name: "absent", cfg: map[string]any{}},
		{name: "empty", cfg: map[string]any{"app_icon": ""}},
		{name: "png", cfg: map[string]any{"app_icon": iconPath}, wantIcon: true},
		{
			name:     "variables expanded",
			cfg:      map[string]any{"app_icon": "$RUNE_TEST_ICON_DIR/icon.png"},
			wantIcon: true,
		},
		{
			name:       "missing file",
			cfg:        map[string]any{"app_icon": filepath.Join(dir, "missing.png")},
			wantNotify: true,
		},
		{name: "not an image", cfg: map[string]any{"app_icon": textPath}, wantNotify: true},
		{name: "too large", cfg: map[string]any{"app_icon": largePath}, wantNotify: true},
		{name: "wrong type", cfg: map[string]any{"app_icon": 42}, wantNotify: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			b := browsertest.NewMockBrowser(ctrl)
			if tc.wantNotify {
				b.EXPECT().Notify(browserapi.LevelError, gomock.Any(), gomock.Any()).
					Return("", nil).Times(1)
			}
			icon := getGUIAppIcon(b, config.MapConfig(tc.cfg))
			assert.Equal(t, tc.wantIcon, icon != nil)
		})
	}
}

func TestSoundDefaults(t *testing.T) {
	cfg := mustLoadConfig(t, filepath.Join(t.TempDir(), "missing.yaml"))
	guiCfg, err := cfg.GetConfig("gui")
	require.NoError(t, err)
	volume, err := guiCfg.GetFloat("sound_volume")
	require.NoError(t, err)
	assert.Equal(t, 1.0, volume)

	terminalCfg, err := cfg.GetConfig("terminal")
	require.NoError(t, err)
	bell, err := terminalCfg.GetString("bell")
	require.NoError(t, err)
	assert.Equal(t, sounds.Warning, bell)

	entries, err := cfg.GetMap("sounds")
	require.NoError(t, err)
	assert.Empty(t, entries)
}
