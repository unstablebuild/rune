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

func TestRuntimeSetting(t *testing.T) {
	tests := []struct {
		arg    string
		want   string
		wantOK bool
	}{
		{"5.1", "Lua 5.1", true},
		{"5.5", "Lua 5.5", true},
		{"luajit", "LuaJIT", true},
		{"LuaJIT", "LuaJIT", true},
		{"lua 5.3", "Lua 5.3", true},
		{"5.0", "", false},
		{"luau", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.arg, func(t *testing.T) {
			got, ok := runtimeSetting(tt.arg)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestInterpreterNames(t *testing.T) {
	assert.Equal(t, []string{"luajit"}, interpreterNames("LuaJIT"))
	assert.Equal(t, []string{"lua5.4", "lua54", "lua"}, interpreterNames("Lua 5.4"))
}

func TestRunsVersion(t *testing.T) {
	tests := []struct {
		out     string
		setting string
		want    bool
	}{
		{"Lua 5.4.6  Copyright (C) 1994-2023 Lua.org, PUC-Rio\n", "Lua 5.4", true},
		{"Lua 5.1.5  Copyright (C) 1994-2012 Lua.org, PUC-Rio", "Lua 5.4", false},
		{"Lua 5.5 Copyright", "Lua 5.5", true},
		{"Lua 5.41", "Lua 5.4", false},
		{"LuaJIT 2.1.1713484068 -- Copyright (C) 2005-2023 Mike Pall.", "LuaJIT", true},
		{"LuaJIT 2.1", "Lua 5.1", false},
	}
	for _, tt := range tests {
		t.Run(tt.out, func(t *testing.T) {
			assert.Equal(t, tt.want, runsVersion(tt.out, tt.setting))
		})
	}
}

func TestBundledRuntimeDir(t *testing.T) {
	assert.Equal(t, "lua54", bundledRuntimeDir("Lua 5.4"))
	assert.Equal(t, "lua51", bundledRuntimeDir("Lua 5.1"))
	assert.Equal(t, "luajit", bundledRuntimeDir("LuaJIT"))
}

func TestFindInterpreter(t *testing.T) {
	const debugDir = "/data/lib/lua/libexec/lua-debug"
	bundled := func() *fakeFS {
		return newFakeFS("/ws").addFile(debugDir + "/runtime/darwin-arm64/lua54/lua")
	}
	uname := func(e *fakeExecutor) *fakeExecutor {
		return e.onPath("uname", "/usr/bin/uname").respond("/usr/bin/uname -s -m", scriptedCmd{stdout: "Darwin arm64\n"})
	}
	tests := []struct {
		name     string
		exec     *fakeExecutor
		fs       *fakeFS
		debugDir string
		want     string
		wantErr  string
	}{
		{
			name: "a versioned interpreter on PATH",
			exec: newFakeExecutor().onPath("lua5.4", "/usr/bin/lua5.4").
				respond("/usr/bin/lua5.4 -v", scriptedCmd{stdout: "Lua 5.4.6  Copyright"}),
			fs: bundled(), debugDir: debugDir,
			want: "/usr/bin/lua5.4",
		},
		{
			name: "a bare lua that reports the version",
			exec: newFakeExecutor().onPath("lua", "/usr/bin/lua").
				respond("/usr/bin/lua -v", scriptedCmd{stderr: "Lua 5.4.7  Copyright"}),
			fs: bundled(), debugDir: debugDir,
			want: "/usr/bin/lua",
		},
		{
			name: "lua-debug's interpreter when PATH's is another version",
			exec: uname(newFakeExecutor().onPath("lua", "/usr/bin/lua").
				respond("/usr/bin/lua -v", scriptedCmd{stdout: "Lua 5.1.5"})),
			fs: bundled(), debugDir: debugDir,
			want: debugDir + "/runtime/darwin-arm64/lua54/lua",
		},
		{
			name:     "none",
			exec:     uname(newFakeExecutor()),
			fs:       newFakeFS("/ws"),
			debugDir: debugDir,
			wantErr:  "no Lua 5.4 interpreter found",
		},
		{
			name:    "none without lua-debug",
			exec:    newFakeExecutor(),
			fs:      bundled(),
			wantErr: "no Lua 5.4 interpreter found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := findInterpreter(t.Context(), tt.exec, tt.fs, "Lua 5.4", tt.debugDir)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestHostPlatform(t *testing.T) {
	tests := []struct {
		uname   string
		want    string
		wantErr string
	}{
		{"Darwin arm64\n", "darwin-arm64", ""},
		{"Darwin x86_64\n", "darwin-x64", ""},
		{"Linux aarch64\n", "linux-arm64", ""},
		{"Linux x86_64\n", "linux-x64", ""},
		{"FreeBSD amd64\n", "", "lua-debug bundles no interpreter for FreeBSD amd64"},
		{"Linux\n", "", "unexpected uname output"},
	}
	for _, tt := range tests {
		t.Run(tt.uname, func(t *testing.T) {
			exec := newFakeExecutor().onPath("uname", "/usr/bin/uname").
				respond("/usr/bin/uname -s -m", scriptedCmd{stdout: tt.uname})
			got, err := hostPlatform(t.Context(), exec)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
