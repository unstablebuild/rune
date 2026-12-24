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

package ide

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/blue/release"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/ide/idepkg"
	"unstable.build/rune/internal/ide/idepkg/idepkgtest"
)

func TestNewColorThemePicker(t *testing.T) {
	t.Parallel()
	gui := func(defaultTheme string) map[string]any {
		return map[string]any{"gui": map[string]any{"default_theme": defaultTheme}}
	}
	many := make([]string, 12)
	for i := range many {
		many[i] = fmt.Sprintf("t%02d", i)
	}
	tests := []struct {
		name       string
		old, cur   string
		themes     []string
		pkgDefault string
		want       []string
		wantMsg    string
		keepWrites bool
	}{
		{
			name: "one color theme", old: "romero", cur: "romero", themes: []string{"sentry"},
			want:    []string{"  sentry  ", "  Keep romero  "},
			wantMsg: "**themepkg** added the color theme **sentry**. Use it?",
		},
		{
			name: "the package's default comes first", old: "romero", cur: "romero",
			themes: []string{"a", "b", "sentry"}, pkgDefault: "sentry",
			want:    []string{"  sentry  ", "  a  ", "  b  ", "  Keep romero  "},
			wantMsg: "**themepkg** added 3 color themes. Pick the one to use:",
		},
		{
			name: "the package's default took over", old: "romero", cur: "sentry",
			themes: []string{"sentry"}, pkgDefault: "sentry",
			want: []string{"  sentry  ", "  Keep romero  "}, keepWrites: true,
		},
		{
			name: "without a color theme before", themes: []string{"sentry"},
			want: []string{"  sentry  ", "  Keep current  "},
		},
		{
			name: "a large collection is cut short", old: "romero", cur: "romero", themes: many,
			want: append(append(wrapOptions(many[:10]), "  2 more…  "), "  Keep romero  "),
			wantMsg: "**themepkg** added 12 color themes. Pick the one to use:\n\n" +
				"Try the other 2 with `guithemecolors`",
		},
		{name: "no color theme", old: "romero", cur: "romero"},
		{name: "only the one in effect already", old: "sentry", cur: "sentry", themes: []string{"sentry"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			change := ConfigChange{Old: gui(tt.old), New: gui(tt.cur)}
			p, ok := newColorThemePicker(change, "themepkg", tt.themes, tt.pkgDefault)
			if tt.want == nil {
				assert.False(t, ok)
				return
			}
			require.True(t, ok)
			assert.Equal(t, tt.want, p.options())
			assert.Contains(t, p.message(), tt.wantMsg)
			assert.Equal(t, tt.keepWrites, p.keepWrites)
		})
	}
}

func TestOfferColorThemes(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	etc := idepkg.EtcDir(dataDir)
	require.NoError(t, os.MkdirAll(filepath.Join(etc, "x"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(etc, "x", "a.yaml"),
		[]byte("gui:\n  themes:\n    a1: {}\n    a2: {}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(etc, "b.star"),
		[]byte(`config["gui"]["themes"]["b1"] = {}`+"\n"), 0o644))
	added := ConfigChange{
		Old: map[string]any{"gui": map[string]any{"themes": map[string]any{}}},
		New: map[string]any{"gui": map[string]any{"themes": map[string]any{"a1": nil, "b1": nil}}},
	}
	tests := []struct {
		name    string
		pkgs    []string
		change  ConfigChange
		preview bool
		want    int
	}{
		{name: "a package that added color themes", pkgs: []string{"x/a"}, change: added, preview: true, want: 1},
		{name: "every package that did", pkgs: []string{"b", "c", "x/a"}, change: added, preview: true, want: 1},
		{name: "a reload no package caused", change: added, preview: true},
		{name: "nothing added", pkgs: []string{"x/a"}, change: ConfigChange{Old: added.New, New: added.New}, preview: true},
		{name: "nothing to preview them with", pkgs: []string{"x/a"}, change: added},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var scheduled int
			h := &workspaceManagerHandler{
				sixDir:           dataDir,
				scheduleNextTick: func(func()) bool { scheduled++; return true },
			}
			if tt.preview {
				h.colorThemePreview = func(string) (func(), bool) { return func() {}, true }
			}
			offerColorThemes(h, tt.pkgs, tt.change)
			assert.Equal(t, tt.want, scheduled, "the first picker opens on the event loop")
		})
	}

	themes, pkgDefault := packageColorThemes(dataDir, "b", added.Old)
	assert.Equal(t, []string{"b1"}, themes, "a Starlark package config edits the tree under it")
	assert.Empty(t, pkgDefault)
	assert.Empty(t, added.Old["gui"].(map[string]any)["themes"], "the tree under it is a copy")
}

func TestEditorOffersTheColorThemesAPackageInstalls(t *testing.T) {
	const pkgConfig = "gui:\n  default_theme: sentry\n  themes:\n" +
		"    sentry: {background: '#000000'}\n    sentry_light: {background: '#ffffff'}\n"
	right, enter, esc := term.KeyArrowRight, term.KeyEnter, term.KeyEsc
	tests := []struct {
		name         string
		userConfig   string
		keys         []term.Key
		wantPreviews []string
		wantTheme    string
	}{
		{
			name:       "enter uses the color theme focused",
			userConfig: "gui:\n  default_theme: romero # mine\n",
			keys:       []term.Key{right, enter},
			// The pick stays shown rather than flash back before the reload.
			wantPreviews: []string{"sentry", "sentry_light"},
			wantTheme:    "default_theme: sentry_light # before themepkg: romero # mine",
		},
		{
			name:         "esc shows again what was shown",
			userConfig:   "gui:\n  default_theme: romero\n",
			keys:         []term.Key{right, esc},
			wantPreviews: []string{"sentry", "sentry_light", "restore"},
			wantTheme:    "default_theme: romero\n",
		},
		{
			name:         "keep writes the color theme the package's default took over",
			userConfig:   "editor:\n  mode: modal\n",
			keys:         []term.Key{right, right, enter},
			wantPreviews: []string{"sentry", "sentry_light", ""},
			wantTheme:    "default_theme: \"\" # set by themepkg",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newRestartHostWithConfig(t, tt.userConfig)
			h.rm = idepkgtest.NewReleaseManager(
				idepkgtest.MakePackages(release.Package{Name: "themepkg", Latest: "1"}),
				idepkgtest.MakeBundles([]release.Bundle{{Package: "themepkg", Version: "1"}}))
			h.rm.SetMissProgressComplete(true)
			h.rm.SetTarball("themepkg", filesTarball(t, map[string]string{
				"config.yaml": pkgConfig, "lib/readme.txt": "themepkg\n",
			}))
			e := h.start(t, launch{})

			require.NoError(t, e.PackageManager().InstallPackageVersion(context.Background(),
				"themepkg", "1", repl.NopProgressWriter()))
			e.drain()
			assert.Contains(t, flatScreen(e.screen()), "themepkg added 2 color themes. Pick the one to use:")
			assert.Equal(t, []string{"sentry"}, h.takePreviews(), "opening shows the first")

			for _, key := range tt.keys {
				e.pressKey(key)
			}
			assert.Equal(t, tt.wantPreviews[1:], h.takePreviews())
			require.Eventually(t, func() bool {
				e.drain()
				return strings.Contains(h.readConfig(t), tt.wantTheme)
			}, 10*time.Second, 20*time.Millisecond, "the config ends with %q:\n%s", tt.wantTheme, h.readConfig(t))
			assert.NotContains(t, flatScreen(e.screen()), "Pick the one to use")
		})
	}
}

func wrapOptions(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = "  " + name + "  "
	}
	return out
}
