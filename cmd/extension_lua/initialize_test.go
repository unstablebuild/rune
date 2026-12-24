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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLualsStateDir(t *testing.T) {
	assert.Empty(t, lualsStateDir(""))
	assert.Equal(t, "/data/luals", lualsStateDir("/data"))
}

func TestLuaInitializeParams(t *testing.T) {
	tests := []struct {
		name                         string
		stylua, stateDir, vimruntime string
		wantOptions                  map[string]any
	}{
		{
			name:   "everything known",
			stylua: "/data/bin/stylua", stateDir: "/data/luals", vimruntime: "/usr/share/nvim/runtime",
			wantOptions: map[string]any{
				"langID":      "lua",
				"command":     "/data/bin/lua-language-server",
				"storagePath": "/data/luals/storage",
				"env": map[string]any{
					"RUNE_LUALS_METAPATH": "/data/luals/meta",
					"RUNE_LUALS_LOGPATH":  "/data/luals/log",
					"VIMRUNTIME":          "/usr/share/nvim/runtime",
				},
				"alternate_commands": map[string]any{
					"textDocument/formatting":      "/data/bin/stylua --lsp",
					"textDocument/rangeFormatting": "/data/bin/stylua --lsp",
				},
			},
		},
		{
			name: "nothing but the server",
			wantOptions: map[string]any{
				"langID":  "lua",
				"command": "/data/bin/lua-language-server",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := luaInitializeParams("file:///ws", "/data/bin/lua-language-server",
				tt.stylua, tt.stateDir, tt.vimruntime)
			require.NoError(t, err)
			assert.Equal(t, "file:///ws", p.RootURI)
			var opts map[string]any
			require.NoError(t, json.Unmarshal(p.InitializeOptions, &opts))
			assert.Equal(t, tt.wantOptions, opts)
		})
	}
}

func TestLuaInitializeParamsKeepSettingsInLuarc(t *testing.T) {
	p, err := luaInitializeParams("file:///ws", "/bin/lua-language-server", "/bin/stylua", "/data/luals", "")
	require.NoError(t, err)
	for _, raw := range []json.RawMessage{p.InitializeOptions, p.Capabilities} {
		assert.NotContains(t, string(raw), "changeConfiguration",
			"LuaLS would send setting changes to the client instead of .luarc.json")
		assert.NotContains(t, string(raw), "statusBar")
	}

	var caps struct {
		TextDocument map[string]json.RawMessage `json:"textDocument"`
		Workspace    struct {
			Configuration  bool `json:"configuration"`
			ApplyEdit      bool `json:"applyEdit"`
			FileOperations struct {
				DidRename bool `json:"didRename"`
			} `json:"fileOperations"`
		} `json:"workspace"`
	}
	require.NoError(t, json.Unmarshal(p.Capabilities, &caps))
	assert.True(t, caps.Workspace.Configuration)
	assert.True(t, caps.Workspace.ApplyEdit, "lua.autoRequire and lua.setConfig edit through applyEdit")
	assert.True(t, caps.Workspace.FileOperations.DidRename, "renames rewrite requires")
	assert.NotContains(t, caps.TextDocument, "diagnostic", "LuaLS pushes diagnostics")
}
