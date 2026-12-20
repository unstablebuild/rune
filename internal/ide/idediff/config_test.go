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

package idediff

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/term"
)

func TestParseConfigTintsTheLinesWithTheThemeBackground(t *testing.T) {
	theme := func(background string) map[string]any {
		ret := map[string]any{"green": "#98be65", "maroon": "#ff6c6b"}
		if background != "" {
			ret["background"] = background
		}
		return ret
	}
	root := func(theme map[string]any, diffview map[string]any) config.Config {
		ret := map[string]any{}
		if theme != nil {
			ret["gui"] = map[string]any{"default_theme": "test", "themes": map[string]any{"test": theme}}
		}
		if diffview != nil {
			ret["diffview"] = diffview
		}
		return config.MapConfig(ret)
	}
	tests := []struct {
		name     string
		root     config.Config
		add, del term.Color
	}{
		{
			name: "a dark theme darkens them",
			root: root(theme("#000000"), nil),
			add:  term.NewHexColor(0x3d4c28),
			del:  term.NewHexColor(0x662b2b),
		},
		{
			name: "a light theme lightens them",
			root: root(theme("#ffffff"), nil),
			add:  term.NewHexColor(0xd6e5c1),
			del:  term.NewHexColor(0xffc4c4),
		},
		{
			name: "colors of the diffview section take the tint too",
			root: root(theme("#000000"), map[string]any{"add_attr": map[string]any{"bg": "green"}}),
			add:  term.NewHexColor(0x3d4c28),
			del:  term.NewHexColor(0x662b2b),
		},
		{
			name: "hex colors stay as they are set",
			root: root(theme("#000000"), map[string]any{
				"add_attr": map[string]any{"bg": "#203a20"}, "del_attr": map[string]any{"bg": "#3a2020"},
			}),
			add: term.NewHexColor(0x203a20),
			del: term.NewHexColor(0x3a2020),
		},
		{
			name: "a theme with no background leaves them alone",
			root: root(theme(""), nil),
			add:  term.ColorGreen,
			del:  term.ColorMaroon,
		},
		{
			name: "no theme leaves them to the terminal",
			root: root(nil, nil),
			add:  term.ColorGreen,
			del:  term.ColorMaroon,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, errs := ParseConfig(tt.root)
			assert.Empty(t, errs)
			assert.Equal(t, tt.add, cfg.Styles.AddLine.Bg, "added lines")
			assert.Equal(t, tt.del, cfg.Styles.DelLine.Bg, "deleted lines")
		})
	}
}
