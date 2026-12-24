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

package idepkg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const testThemePkg = "github.com/x/rune-theme-sentry"

func TestSetDefaultThemeLine(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		src     string
		theme   string
		want    string
		wantErr error
	}{
		{
			name:  "empty config gets a gui block",
			src:   "",
			theme: "sentry",
			want:  "gui:\n  default_theme: sentry # set by " + testThemePkg + "\n",
		},
		{
			name:  "config without gui gets a block at its end",
			src:   "editor:\n  mode: vim",
			theme: "sentry",
			want:  "editor:\n  mode: vim\ngui:\n  default_theme: sentry # set by " + testThemePkg + "\n",
		},
		{
			name:  "gui without default_theme gets it first, at its indent",
			src:   "gui:\n    # fonts\n    font_size: 12\nterminal: {}\n",
			theme: "sentry",
			want: "gui:\n    default_theme: sentry # set by " + testThemePkg +
				"\n    # fonts\n    font_size: 12\nterminal: {}\n",
		},
		{
			name:  "empty gui",
			src:   "gui:\neditor: {}\n",
			theme: "sentry",
			want:  "gui:\n  default_theme: sentry # set by " + testThemePkg + "\neditor: {}\n",
		},
		{
			name:  "value replaced in place, keeping the user's comment",
			src:   "# header\ngui:\n  font_size: 12\n  default_theme: romero   # my pick\n  sound_volume: 1\n",
			theme: "sentry",
			want: "# header\ngui:\n  font_size: 12\n  default_theme: sentry # before " + testThemePkg +
				": romero # my pick\n  sound_volume: 1\n",
		},
		{
			name:  "quoted value and keyword name",
			src:   "gui:\n  default_theme: \"my theme\"\n",
			theme: "true",
			want:  "gui:\n  default_theme: \"true\" # before " + testThemePkg + ": \"my theme\"\n",
		},
		{
			name:  "plain value with a space is quoted in the marker",
			src:   "gui:\n  default_theme: my theme\n",
			theme: "sentry",
			want:  "gui:\n  default_theme: sentry # before " + testThemePkg + ": \"my theme\"\n",
		},
		{
			name:  "empty value",
			src:   "gui:\n  default_theme:\n",
			theme: "sentry",
			want:  "gui:\n  default_theme: sentry # before " + testThemePkg + ": \"\"\n",
		},
		{
			name:  "carriage returns are kept",
			src:   "gui:\r\n  default_theme: romero\r\n",
			theme: "sentry",
			want:  "gui:\r\n  default_theme: sentry # before " + testThemePkg + ": romero\r\n",
		},
		{
			name:  "the package's own marker is updated, not repeated",
			src:   "gui:\n  default_theme: sentry # before " + testThemePkg + ": romero\n",
			theme: "sentry_light",
			want:  "gui:\n  default_theme: sentry_light # before " + testThemePkg + ": romero\n",
		},
		{
			name:  "going back to the value replaced drops the marker",
			src:   "gui:\n  default_theme: sentry # before " + testThemePkg + ": romero # my pick\n",
			theme: "romero",
			want:  "gui:\n  default_theme: romero # my pick\n",
		},
		{
			name:  "another package's marker is kept after this one",
			src:   "gui:\n  default_theme: linear # before other/linear: romero\n",
			theme: "sentry",
			want: "gui:\n  default_theme: sentry # before " + testThemePkg +
				": linear # before other/linear: romero\n",
		},
		{
			name:  "the value already set changes nothing",
			src:   "gui:\n  default_theme: sentry\n",
			theme: "sentry",
			want:  "gui:\n  default_theme: sentry\n",
		},
		{name: "flow gui", src: "gui: {default_theme: romero}\n", theme: "sentry", wantErr: ErrConfigNotEditable},
		{name: "flow root", src: "{gui: {}}\n", theme: "sentry", wantErr: ErrConfigNotEditable},
		{name: "anchored gui", src: "gui: &g\n  default_theme: romero\n", theme: "sentry", wantErr: ErrConfigNotEditable},
		{name: "aliased gui", src: "x: &g\n  a: 1\ngui: *g\n", theme: "sentry", wantErr: ErrConfigNotEditable},
		{name: "merged gui", src: "gui:\n  <<: {a: 1}\n", theme: "sentry", wantErr: ErrConfigNotEditable},
		{name: "gui from a root merge key", src: "<<: {gui: {}}\n", theme: "sentry", wantErr: ErrConfigNotEditable},
		{name: "null gui", src: "gui: ~\n", theme: "sentry", wantErr: ErrConfigNotEditable},
		{
			name: "value on the next line", src: "gui:\n  default_theme:\n    romero\n",
			theme: "sentry", wantErr: ErrConfigNotEditable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := setDefaultThemeLine([]byte(tt.src), testThemePkg, tt.theme)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(got))

			var cfg struct {
				GUI struct {
					DefaultTheme string `yaml:"default_theme"`
				} `yaml:"gui"`
			}
			require.NoError(t, yaml.Unmarshal(got, &cfg))
			assert.Equal(t, tt.theme, cfg.GUI.DefaultTheme)
		})
	}
}

func TestRestoreDefaultThemeLine(t *testing.T) {
	t.Parallel()
	names := []string{"sentry", "sentry_light"}
	tests := []struct {
		name  string
		src   string
		names []string
		want  string
	}{
		{
			name:  "replaced value is put back",
			src:   "gui:\n  default_theme: sentry # before " + testThemePkg + ": romero # my pick\n  font_size: 1\n",
			names: names,
			want:  "gui:\n  default_theme: romero # my pick\n  font_size: 1\n",
		},
		{
			name:  "quoted value is put back as it was",
			src:   "gui:\n  default_theme: sentry # before " + testThemePkg + ": 'my theme'\n",
			names: names,
			want:  "gui:\n  default_theme: 'my theme'\n",
		},
		{
			name:  "inserted key is removed",
			src:   "gui:\n  default_theme: sentry # set by " + testThemePkg + "\n  font_size: 1\n",
			names: names,
			want:  "gui:\n  font_size: 1\n",
		},
		{
			name:  "a gui left empty is removed with it",
			src:   "editor: {}\ngui:\n  default_theme: sentry # set by " + testThemePkg + "\nterminal: {}\n",
			names: names,
			want:  "editor: {}\nterminal: {}\n",
		},
		{
			name:  "a value the user changed since only loses the marker",
			src:   "gui:\n  default_theme: carmack # before " + testThemePkg + ": romero\n",
			names: names,
			want:  "gui:\n  default_theme: carmack\n",
		},
		{
			name:  "a value another package wrote since keeps its marker",
			src:   "gui:\n  default_theme: linear # before other/linear: sentry # before " + testThemePkg + ": romero\n",
			names: names,
			want:  "gui:\n  default_theme: linear # before other/linear: sentry\n",
		},
		{
			name: "without the package's color themes only the marker counts",
			src:  "gui:\n  default_theme: anything # before " + testThemePkg + ": romero\n",
			want: "gui:\n  default_theme: romero\n",
		},
		{
			name:  "another package's marker is left alone",
			src:   "gui:\n  default_theme: linear # before other/linear: romero\n",
			names: names,
			want:  "gui:\n  default_theme: linear # before other/linear: romero\n",
		},
		{
			name:  "unmarked value",
			src:   "gui:\n  default_theme: sentry\n",
			names: names,
			want:  "gui:\n  default_theme: sentry\n",
		},
		{name: "no gui", src: "editor: {}\n", names: names, want: "editor: {}\n"},
		{name: "flow gui", src: "gui: {default_theme: sentry}\n", names: names, want: "gui: {default_theme: sentry}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, string(restoreDefaultThemeLine([]byte(tt.src), testThemePkg, tt.names)))
		})
	}
}

func TestDefaultThemeLineRoundTrip(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"",
		"editor:\n  mode: vim\n",
		"gui:\n  font_size: 12\n",
		"# mine\ngui:\n  default_theme: romero # my pick\n  font_size: 12\n",
		"gui:\n  default_theme: \"my theme\"\n",
	} {
		set, err := setDefaultThemeLine([]byte(src), testThemePkg, "sentry")
		require.NoError(t, err)
		assert.Equal(t, src, string(restoreDefaultThemeLine(set, testThemePkg, []string{"sentry"})),
			"removing the package undoes what it set in:\n%s", set)
	}
}
