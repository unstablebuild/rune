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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// love2dConfig is the config.json LuaLS ships for LÖVE.
const love2dConfig = `{
	"name": "LÖVE",
	"words": ["love%.%w+"],
	"settings": {
		"Lua.runtime.version": "LuaJIT",
		"Lua.runtime.special": {"love.filesystem.load": "loadfile"},
		"Lua.workspace.library": ["${3rd}/luasocket/library"]
	}
}`

func TestNewHostAppliesSettingsLikeLuaLS(t *testing.T) {
	h := newHost("love2d", "${3rd}/love2d/library", hostConfig{
		Name: "LÖVE",
		Settings: map[string]any{
			"Lua.runtime.version":     "LuaJIT",
			"Lua.runtime.special":     map[string]any{"love.filesystem.load": "loadfile", "love.thread": "require"},
			"Lua.diagnostics.globals": []any{"love"},
		},
	})
	assert.Equal(t, "love2d", h.name)
	assert.Equal(t, "LÖVE", h.title)
	assert.Equal(t, []string{"${3rd}/love2d/library"}, h.libraries)
	assert.Equal(t, []configChange{
		{Key: globalsKey, Action: "add", Value: "love"},
		{Key: "Lua.runtime.special", Action: "prop", Prop: "love.filesystem.load", Value: "loadfile"},
		{Key: "Lua.runtime.special", Action: "prop", Prop: "love.thread", Value: "require"},
		{Key: runtimeKey, Action: "set", Value: "LuaJIT"},
		{Key: libraryKey, Action: "add", Value: "${3rd}/love2d/library"},
	}, h.changes)
}

func TestNvimHost(t *testing.T) {
	h := nvimHost()
	assert.Equal(t, []string{"${env:VIMRUNTIME}/lua", "${3rd}/luv/library"}, h.libraries)
	assert.Equal(t, []configChange{
		{Key: runtimeKey, Action: "set", Value: "LuaJIT"},
		{Key: globalsKey, Action: "add", Value: "vim"},
		{Key: libraryKey, Action: "add", Value: "${env:VIMRUNTIME}/lua"},
		{Key: libraryKey, Action: "add", Value: "${3rd}/luv/library"},
	}, h.changes)
}

func TestThirdPartyDir(t *testing.T) {
	tests := []struct {
		name   string
		fs     *fakeFS
		server string
		want   string
		wantOK bool
	}{
		{
			name:   "a release install",
			fs:     newFakeFS("/ws").addDir("/opt/luals/meta/3rd"),
			server: "/opt/luals/bin/lua-language-server",
			want:   "/opt/luals/meta/3rd", wantOK: true,
		},
		{
			name:   "the lua package's bin shim",
			fs:     newFakeFS("/ws").addDir("/data/lib/lua/libexec/luals/meta/3rd"),
			server: "/data/lib/lua/bin/lua-language-server",
			want:   "/data/lib/lua/libexec/luals/meta/3rd", wantOK: true,
		},
		{
			name:   "the shim linked into Rune's bin",
			fs:     newFakeFS("/ws").addDir("/data/lib/lua/libexec/luals/meta/3rd"),
			server: "/data/bin/lua-language-server",
			want:   "/data/lib/lua/libexec/luals/meta/3rd", wantOK: true,
		},
		{
			name:   "a server without its meta",
			fs:     newFakeFS("/ws").addFile("/usr/bin/lua-language-server"),
			server: "/usr/bin/lua-language-server",
		},
		{
			name: "no server",
			fs:   newFakeFS("/ws"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := thirdPartyDir(tt.fs, tt.server)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestBuiltinHosts(t *testing.T) {
	fs := newFakeFS("/ws").
		writeFile("/opt/luals/meta/3rd/love2d/config.json", love2dConfig).
		writeFile("/opt/luals/meta/3rd/broken/config.json", "{").
		addDir("/opt/luals/meta/3rd/noconfig/library").
		addFile("/opt/luals/meta/3rd/README.md")
	hosts := builtinHosts(fs, "/opt/luals/bin/lua-language-server")
	require.Len(t, hosts, 1, "only libraries with a readable config.json are hosts")
	h := hosts[0]
	assert.Equal(t, "love2d", h.name)
	assert.Equal(t, "LÖVE", h.title)
	assert.Equal(t, []configChange{
		{Key: "Lua.runtime.special", Action: "prop", Prop: "love.filesystem.load", Value: "loadfile"},
		{Key: runtimeKey, Action: "set", Value: "LuaJIT"},
		{Key: libraryKey, Action: "add", Value: "${3rd}/luasocket/library"},
		{Key: libraryKey, Action: "add", Value: "${3rd}/love2d/library"},
	}, h.changes)

	assert.Empty(t, builtinHosts(fs, ""))
}

func TestAddonHosts(t *testing.T) {
	const dir = "/data/luals/storage/addonManager/addons"
	fs := newFakeFS("/ws").
		writeFile(dir+"/busted/module/config.json", `{"name":"busted","settings":{"Lua.diagnostics.globals":["describe"]}}`).
		addDir(dir + "/plain/module/library").
		addDir(dir + "/stray")
	hosts := addonHosts(fs, dir)
	sortHosts(hosts)
	require.Len(t, hosts, 2, "a directory without a module is no addon")
	assert.Equal(t, "busted", hosts[0].name)
	assert.Equal(t, []configChange{
		{Key: globalsKey, Action: "add", Value: "describe"},
		{Key: libraryKey, Action: "add", Value: "${addons}/busted/module/library"},
	}, hosts[0].changes)
	assert.Equal(t, "plain", hosts[1].name)
	assert.Equal(t, []configChange{
		{Key: libraryKey, Action: "add", Value: "${addons}/plain/module/library"},
	}, hosts[1].changes, "an addon without config.json contributes only its library")

	assert.Empty(t, addonHosts(fs, ""))
}

func TestFindHostIgnoresCase(t *testing.T) {
	hosts := []luaHost{{name: "love2d"}, {name: "OpenResty"}}
	h, ok := findHost(hosts, "openresty")
	require.True(t, ok)
	assert.Equal(t, "OpenResty", h.name)
	_, ok = findHost(hosts, "defold")
	assert.False(t, ok)
}

func TestAppliedHosts(t *testing.T) {
	hosts := []luaHost{
		nvimHost(),
		{name: "love2d", libraries: []string{"${3rd}/love2d/library"}},
		{name: "empty"},
	}
	tests := []struct {
		name    string
		library []string
		want    []string
	}{
		{"none", nil, nil},
		{"every library of a host", []string{"${3rd}/luv/library", "${env:VIMRUNTIME}/lua", "./types"}, []string{"nvim"}},
		{"some libraries of a host", []string{"${3rd}/luv/library", "${3rd}/love2d/library"}, []string{"love2d"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, appliedHosts(hosts, tt.library))
		})
	}
}

func TestVimRuntime(t *testing.T) {
	const probe = "/usr/bin/nvim --clean --headless -c lua io.stdout:write(vim.env.VIMRUNTIME) -c qa!"
	tests := []struct {
		name      string
		exec      *fakeExecutor
		want      string
		wantCalls int
	}{
		{
			name: "probed once",
			exec: newFakeExecutor().onPath("nvim", "/usr/bin/nvim").
				respond(probe, scriptedCmd{stdout: "/usr/share/nvim/runtime", stderr: "\nnvim: warning\n"}),
			want:      "/usr/share/nvim/runtime",
			wantCalls: 1,
		},
		{
			name: "no nvim",
			exec: newFakeExecutor(),
		},
		{
			name:      "a failed probe is retried",
			exec:      newFakeExecutor().onPath("nvim", "/usr/bin/nvim"),
			wantCalls: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := &vimRuntime{exec: tt.exec}
			assert.Equal(t, tt.want, v.get(t.Context()))
			assert.Equal(t, tt.want, v.get(t.Context()))
			assert.Len(t, tt.exec.callsSnapshot(), tt.wantCalls)
		})
	}
}
