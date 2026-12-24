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
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/extension/langext"
)

const testServer = "/opt/luals/bin/lua-language-server"

// renderText draws the console output and returns its text, one line
// per row.
func renderText(t *testing.T, it iterator.Iterator[component.Responsive]) string {
	t.Helper()
	out, err := iterator.ToSlice(context.Background(), it)
	require.NoError(t, err)
	var b strings.Builder
	for _, c := range out {
		md, ok := c.(*markdown.Component)
		require.True(t, ok, "console output must be markdown, got %T", c)
		const width = 200
		height := md.Height(width)
		md.Resize(width, height)
		b.WriteString(md.TextRange(term.Coordinates{}, term.Coordinates{Y: height}))
	}
	return b.String()
}

// luaHandlerEnv is the console command over a fake workspace at /ws whose
// Rune data directory is /data.
type luaHandlerEnv struct {
	h        textapi.REPLHandler
	fs       *fakeFS
	exec     *fakeExecutor
	lsp      *requestLSP
	focus    *focusTracker
	server   string
	tools    map[string]string
	nvim     bool
	restarts int
}

func newLuaHandlerEnv(t *testing.T, fs *fakeFS, answers map[string][]answer) *luaHandlerEnv {
	t.Helper()
	uri, err := fs.URI(".")
	require.NoError(t, err)
	env := &luaHandlerEnv{
		fs: fs, exec: newFakeExecutor(), lsp: newRequestLSP(answers), focus: &focusTracker{wsDir: "/ws"},
		server: testServer, tools: map[string]string{},
	}
	_, env.h = newLuaHandler(luaHandlerConfig{
		exec:    env.exec,
		ws:      workspace{fs: fs, uri: uri, root: langext.Root{Dir: "/ws", URI: "file:///ws"}},
		focus:   env.focus,
		luals:   lualsClient{lsp: env.lsp},
		dataDir: "/data",
		server:  func(context.Context) string { return env.server },
		tool:    func(_ context.Context, name string) string { return env.tools[name] },
		nvim:    func(context.Context) bool { return env.nvim },
		restart: func(context.Context) error {
			env.restarts++
			return nil
		},
	})
	return env
}

func (env *luaHandlerEnv) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	it, err := env.h.HandleCommand(t.Context(), repl.Command{Name: luaCommandName, Args: args}, repl.NopProgressWriter())
	if err != nil {
		return "", err
	}
	return renderText(t, it), nil
}

func (env *luaHandlerEnv) focusFile(t *testing.T, path string) {
	t.Helper()
	env.focus.Handle(t.Context(), textapi.Event{Type: textapi.EventTypeFocus, URI: mustURI(t, path)})
}

func (env *luaHandlerEnv) complete(t *testing.T, args ...string) []string {
	t.Helper()
	it, err := env.h.Complete(t.Context(), luaCommandName, args)
	require.NoError(t, err)
	out, err := iterator.ToSlice(t.Context(), it)
	require.NoError(t, err)
	return out
}

func TestLuaHandlerStatus(t *testing.T) {
	fs := newFakeFS("/ws").
		writeFile("/opt/luals/meta/3rd/love2d/config.json", love2dConfig).
		addFile("/data/lib/lua/libexec/lua-debug/bin/lua-debug")
	env := newLuaHandlerEnv(t, fs, map[string][]answer{"lua.getConfig": {
		{raw: `"LuaJIT"`}, {raw: `["${3rd}/love2d/library"]`}, {raw: `["game_state"]`},
	}})
	env.tools["stylua"] = "/data/bin/stylua"
	env.exec.respond(testServer+" --version", scriptedCmd{stdout: "3.19.2\n"})

	out, err := env.run(t, "status")
	require.NoError(t, err)
	for _, want := range []string{
		testServer + " 3.19.2", "LuaJIT", "${3rd}/love2d/library", "game_state", "love2d",
		"/data/bin/stylua", "selene: not found", "/data/lib/lua/libexec/lua-debug",
	} {
		assert.Contains(t, out, want)
	}
}

func TestLuaHandlerStatusWithoutServer(t *testing.T) {
	env := newLuaHandlerEnv(t, newFakeFS("/ws"), map[string][]answer{"lua.getConfig": {
		{err: errors.New("no language server for lua@file:///ws")},
	}})
	env.server = ""
	out, err := env.run(t, "status")
	require.NoError(t, err)
	assert.Contains(t, out, "Language server: not found")
	assert.Contains(t, out, "the Lua language server is not running for /ws")
	assert.Contains(t, out, "lua-debug: not found")
}

func TestLuaHandlerScopeIsTheFocusedFilesProject(t *testing.T) {
	fs := newFakeFS("/ws").addFile("game/.luarc.json").addFile("game/src/main.lua")
	env := newLuaHandlerEnv(t, fs, map[string][]answer{"lua.getConfig": {{raw: `"Lua 5.1"`}, {raw: `"Lua 5.1"`}}})

	out, err := env.run(t, "runtime")
	require.NoError(t, err)
	assert.Contains(t, out, ". targets Lua 5.1")

	env.focusFile(t, "/ws/game/src/main.lua")
	out, err = env.run(t, "runtime")
	require.NoError(t, err)
	assert.Contains(t, out, "game targets Lua 5.1")

	reqs := env.lsp.recorded()
	require.Len(t, reqs, 2)
	assert.Equal(t, "lua@file:///ws", reqs[0].serverID)
	assert.Equal(t, "lua@file:///ws/game", reqs[1].serverID)
}

func TestLuaHandlerRuntime(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		answers     map[string][]answer
		want        string
		wantErr     string
		wantChanges []configChange
	}{
		{
			name:    "an unset runtime is LuaLS's default",
			answers: map[string][]answer{"lua.getConfig": {{raw: `null`}}},
			want:    "targets Lua 5.4",
		},
		{
			name:        "set",
			args:        []string{"5.1"},
			answers:     map[string][]answer{"lua.setConfig": {{raw: `null`}}},
			want:        "now targets Lua 5.1",
			wantChanges: []configChange{{Key: runtimeKey, Action: "set", Value: "Lua 5.1", URI: "file:///ws"}},
		},
		{name: "an unknown version", args: []string{"5.0"}, wantErr: `unknown Lua version "5.0"`},
		{name: "too many arguments", args: []string{"5.1", "5.2"}, wantErr: "usage: lua runtime"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newLuaHandlerEnv(t, newFakeFS("/ws"), tt.answers)
			out, err := env.run(t, append([]string{"runtime"}, tt.args...)...)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, out, tt.want)
			assert.Equal(t, tt.wantChanges, env.lsp.changesSent(t))
		})
	}
}

func TestLuaHandlerListSettings(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		answers     map[string][]answer
		want        string
		wantErr     string
		wantChanges []configChange
	}{
		{
			name:    "list globals",
			args:    []string{"globals"},
			answers: map[string][]answer{"lua.getConfig": {{raw: `["love","game_state"]`}}},
			want:    "game_state",
		},
		{
			name:    "an empty list",
			args:    []string{"globals"},
			answers: map[string][]answer{"lua.getConfig": {{raw: `[]`}}},
			want:    "Lua.diagnostics.globals of . is empty",
		},
		{
			name:    "add globals",
			args:    []string{"globals", "add", "love", "game_state"},
			answers: map[string][]answer{"lua.setConfig": {{raw: `null`}}},
			want:    "Added love, game_state",
			wantChanges: []configChange{
				{Key: globalsKey, Action: "add", Value: "love", URI: "file:///ws"},
				{Key: globalsKey, Action: "add", Value: "game_state", URI: "file:///ws"},
			},
		},
		{
			name: "remove a global",
			args: []string{"globals", "remove", "love"},
			answers: map[string][]answer{
				"lua.getConfig": {{raw: `["love","game_state"]`}},
				"lua.setConfig": {{raw: `null`}},
			},
			want:        "Removed love",
			wantChanges: []configChange{{Key: globalsKey, Action: "set", Value: []any{"game_state"}, URI: "file:///ws"}},
		},
		{
			name:    "remove a missing global",
			args:    []string{"globals", "remove", "vim"},
			answers: map[string][]answer{"lua.getConfig": {{raw: `["love"]`}}},
			want:    "has none of vim",
		},
		{
			name:    "library entries stay portable",
			args:    []string{"library", "add", "./types/", "/opt/stubs", "${3rd}/luv/library"},
			answers: map[string][]answer{"lua.setConfig": {{raw: `null`}}},
			want:    "Added types, /opt/stubs, ${3rd}/luv/library",
			wantChanges: []configChange{
				{Key: libraryKey, Action: "add", Value: "types", URI: "file:///ws"},
				{Key: libraryKey, Action: "add", Value: "/opt/stubs", URI: "file:///ws"},
				{Key: libraryKey, Action: "add", Value: "${3rd}/luv/library", URI: "file:///ws"},
			},
		},
		{name: "nothing to add", args: []string{"globals", "add"}, wantErr: "usage: lua globals"},
		{name: "an unknown action", args: []string{"library", "set", "x"}, wantErr: "usage: lua library"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newLuaHandlerEnv(t, newFakeFS("/ws"), tt.answers)
			out, err := env.run(t, tt.args...)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, out, tt.want)
			assert.Equal(t, tt.wantChanges, env.lsp.changesSent(t))
		})
	}
}

func TestLuaHandlerHost(t *testing.T) {
	hostsFS := func() *fakeFS {
		return newFakeFS("/ws").writeFile("/opt/luals/meta/3rd/love2d/config.json", love2dConfig)
	}

	t.Run("lists the hosts and marks the applied", func(t *testing.T) {
		env := newLuaHandlerEnv(t, hostsFS(), map[string][]answer{"lua.getConfig": {{raw: `["${3rd}/love2d/library"]`}}})
		env.nvim = true
		out, err := env.run(t, "host")
		require.NoError(t, err)
		assert.Contains(t, out, "love2d LÖVE (applied)")
		assert.Contains(t, out, "nvim Neovim\n")
	})

	t.Run("Neovim needs nvim", func(t *testing.T) {
		env := newLuaHandlerEnv(t, hostsFS(), map[string][]answer{"lua.getConfig": {{raw: `null`}}})
		out, err := env.run(t, "host")
		require.NoError(t, err)
		assert.NotContains(t, out, "nvim")
		_, err = env.run(t, "host", "nvim")
		require.ErrorContains(t, err, `unknown host "nvim"`)
	})

	t.Run("no hosts", func(t *testing.T) {
		env := newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
		out, err := env.run(t, "host")
		require.NoError(t, err)
		assert.Contains(t, out, "No host libraries found")
	})

	t.Run("applies a built-in library", func(t *testing.T) {
		env := newLuaHandlerEnv(t, hostsFS(), map[string][]answer{"lua.setConfig": {{raw: `null`}}})
		out, err := env.run(t, "host", "LOVE2D")
		require.NoError(t, err)
		assert.Contains(t, out, "Applied love2d to .")
		assert.Equal(t, []configChange{
			{Key: "Lua.runtime.special", Action: "prop", Prop: "love.filesystem.load", Value: "loadfile", URI: "file:///ws"},
			{Key: runtimeKey, Action: "set", Value: "LuaJIT", URI: "file:///ws"},
			{Key: libraryKey, Action: "add", Value: "${3rd}/luasocket/library", URI: "file:///ws"},
			{Key: libraryKey, Action: "add", Value: "${3rd}/love2d/library", URI: "file:///ws"},
		}, env.lsp.changesSent(t))
	})

	t.Run("applies an installed addon", func(t *testing.T) {
		fs := newFakeFS("/ws").addDir(addonsInstall + "/busted/module/library")
		env := newLuaHandlerEnv(t, fs, map[string][]answer{"lua.setConfig": {{raw: `null`}}})
		_, err := env.run(t, "host", "busted")
		require.NoError(t, err)
		assert.Equal(t, []configChange{
			{Key: libraryKey, Action: "add", Value: "${addons}/busted/module/library", URI: "file:///ws"},
		}, env.lsp.changesSent(t))
	})

	t.Run("applies Neovim", func(t *testing.T) {
		env := newLuaHandlerEnv(t, newFakeFS("/ws"), map[string][]answer{"lua.setConfig": {{raw: `null`}}})
		env.nvim = true
		_, err := env.run(t, "host", "nvim")
		require.NoError(t, err)
		assert.Equal(t, []configChange{
			{Key: runtimeKey, Action: "set", Value: "LuaJIT", URI: "file:///ws"},
			{Key: globalsKey, Action: "add", Value: "vim", URI: "file:///ws"},
			{Key: libraryKey, Action: "add", Value: "${env:VIMRUNTIME}/lua", URI: "file:///ws"},
			{Key: libraryKey, Action: "add", Value: "${3rd}/luv/library", URI: "file:///ws"},
		}, env.lsp.changesSent(t))
	})

	t.Run("usage", func(t *testing.T) {
		env := newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
		_, err := env.run(t, "host", "a", "b")
		require.ErrorContains(t, err, "usage: lua host")
	})
}

// gitCatalog makes git on the fake executor serve a cloned catalog and
// clone the busted addon's module.
func gitCatalog(env *luaHandlerEnv) {
	env.fs.addDir(addonsCatalog+"/.git").
		writeFile(addonsCatalog+"/.gitmodules", catalogGitmodules).
		writeFile(addonsCatalog+"/addons/busted/info.json", `{"name":"Busted","description":"Unit tests"}`).
		addDir(addonsCatalog + "/addons/luassert")
	env.exec.onPath("git", "/usr/bin/git").handle = func(cmd workspaceapi.Cmd) (scriptedCmd, bool) {
		if cmd.Path != "/usr/bin/git" {
			return scriptedCmd{}, false
		}
		if cmd.Args[0] == "clone" {
			env.fs.writeFile(filepath.Join(cmd.Args[4], "library", "busted.lua"), "---@meta\n")
		}
		return scriptedCmd{}, true
	}
}

func TestLuaHandlerAddon(t *testing.T) {
	t.Run("lists the catalog", func(t *testing.T) {
		env := newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
		gitCatalog(env)
		env.fs.addDir(addonsInstall + "/luassert/module")
		out, err := env.run(t, "addon", "list")
		require.NoError(t, err)
		assert.Contains(t, out, "busted Busted Unit tests")
		assert.Contains(t, out, "luassert (installed)")
		assert.Equal(t, []string{
			"/usr/bin/git fetch --depth 1 origin",
			"/usr/bin/git reset --hard FETCH_HEAD",
		}, env.exec.callsSnapshot())
	})

	t.Run("installs and applies", func(t *testing.T) {
		env := newLuaHandlerEnv(t, newFakeFS("/ws"), map[string][]answer{"lua.setConfig": {{raw: `null`}}})
		gitCatalog(env)
		out, err := env.run(t, "addon", "install", "busted")
		require.NoError(t, err)
		assert.Contains(t, out, "Installed addon busted and applied it to .")
		assert.Contains(t, env.exec.callsSnapshot(),
			"/usr/bin/git clone --depth 1 https://github.com/LuaCATS/busted.git "+addonsInstall+"/busted/module")
		assert.Equal(t, []configChange{
			{Key: libraryKey, Action: "add", Value: "${addons}/busted/module/library", URI: "file:///ws"},
		}, env.lsp.changesSent(t))
	})

	t.Run("removes and drops its library", func(t *testing.T) {
		fs := newFakeFS("/ws").addDir(addonsInstall + "/busted/module/library")
		env := newLuaHandlerEnv(t, fs, map[string][]answer{
			"lua.getConfig": {{raw: `["${addons}/busted/module/library","types"]`}},
			"lua.setConfig": {{raw: `null`}},
		})
		out, err := env.run(t, "addon", "remove", "busted")
		require.NoError(t, err)
		assert.Contains(t, out, "Removed addon busted")
		assert.Equal(t, []configChange{
			{Key: libraryKey, Action: "set", Value: []any{"types"}, URI: "file:///ws"},
		}, env.lsp.changesSent(t))
	})

	t.Run("needs git", func(t *testing.T) {
		env := newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
		_, err := env.run(t, "addon", "list")
		require.ErrorContains(t, err, "addons need git on the workspace host")
	})

	for _, args := range [][]string{{}, {"list", "x"}, {"install"}, {"upgrade", "x"}} {
		t.Run("usage "+strings.Join(args, " "), func(t *testing.T) {
			env := newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
			_, err := env.run(t, append([]string{"addon"}, args...)...)
			require.ErrorContains(t, err, "usage: lua addon")
		})
	}
}

func TestLuaHandlerConfig(t *testing.T) {
	tests := []struct {
		name        string
		fs          *fakeFS
		args        []string
		answers     map[string][]answer
		want        string
		wantChanges []configChange
	}{
		{
			name: "shows .luarc.json",
			fs:   newFakeFS("/ws").writeFile("/ws/.luarc.json", `{"runtime.version": "LuaJIT"}`+"\n"),
			want: `{"runtime.version": "LuaJIT"}`,
		},
		{
			name: ".luarc.jsonc wins",
			fs: newFakeFS("/ws").writeFile("/ws/.luarc.json", `{}`).
				writeFile("/ws/.luarc.jsonc", `// settings`),
			want: "// settings",
		},
		{name: "no .luarc.json", fs: newFakeFS("/ws"), want: ". has no .luarc.json"},
		{
			name:    "gets a setting",
			fs:      newFakeFS("/ws"),
			args:    []string{"runtime.path"},
			answers: map[string][]answer{"lua.getConfig": {{raw: `["?.lua","?/init.lua"]`}}},
			want:    `"?/init.lua"`,
		},
		{
			name:        "sets a JSON value",
			fs:          newFakeFS("/ws"),
			args:        []string{"Lua.hint.enable", "true"},
			answers:     map[string][]answer{"lua.setConfig": {{raw: `null`}}},
			want:        "Set Lua.hint.enable of .",
			wantChanges: []configChange{{Key: "Lua.hint.enable", Action: "set", Value: true, URI: "file:///ws"}},
		},
		{
			name:        "sets text that is not JSON",
			fs:          newFakeFS("/ws"),
			args:        []string{"runtime.version", "Lua", "5.3"},
			answers:     map[string][]answer{"lua.setConfig": {{raw: `null`}}},
			want:        "Set Lua.runtime.version",
			wantChanges: []configChange{{Key: runtimeKey, Action: "set", Value: "Lua 5.3", URI: "file:///ws"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newLuaHandlerEnv(t, tt.fs, tt.answers)
			out, err := env.run(t, append([]string{"config"}, tt.args...)...)
			require.NoError(t, err)
			assert.Contains(t, out, tt.want)
			assert.Equal(t, tt.wantChanges, env.lsp.changesSent(t))
		})
	}
}

func TestLuaHandlerFFI(t *testing.T) {
	env := newLuaHandlerEnv(t, newFakeFS("/ws"), map[string][]answer{
		"lua.getConfig":     {{raw: `"Lua 5.4"`}, {raw: `"LuaJIT"`}},
		"lua.reloadFFIMeta": {{raw: `null`}},
	})
	out, err := env.run(t, "ffi", "reload")
	require.NoError(t, err)
	assert.Contains(t, out, "only for LuaJIT projects")

	out, err = env.run(t, "ffi", "reload")
	require.NoError(t, err)
	assert.Contains(t, out, "Generated FFI stubs for .")
	reqs := env.lsp.recorded()
	assert.Equal(t, "lua.reloadFFIMeta", reqs[len(reqs)-1].command)

	_, err = env.run(t, "ffi")
	require.ErrorContains(t, err, "usage: lua ffi reload")
}

func TestLuaHandlerSyntaxTree(t *testing.T) {
	fs := newFakeFS("/ws").addFile("game/.luarc.json").addFile("game/main.lua")
	env := newLuaHandlerEnv(t, fs, map[string][]answer{"$/psi/view": {
		{raw: `{"data":{"name":"main@[0:0]","children":[{"name":"local@[0:0]"}]}}`},
		{raw: `null`},
	}})

	_, err := env.run(t, "syntax-tree")
	require.ErrorContains(t, err, "no Lua file focused")

	env.focusFile(t, "/ws/game/main.lua")
	out, err := env.run(t, "syntax-tree")
	require.NoError(t, err)
	assert.Contains(t, out, "main@[0:0]\n  local@[0:0]")
	assert.Equal(t, "lua@file:///ws/game", env.lsp.recorded()[0].serverID)

	_, err = env.run(t, "syntax-tree", "game/main.lua")
	require.ErrorContains(t, err, "has not loaded game/main.lua")

	_, err = env.run(t, "syntax-tree", "../etc/passwd.lua")
	require.ErrorContains(t, err, "outside the workspace")
}

func TestLuaHandlerCheck(t *testing.T) {
	const report = `{"file:///ws/warn.lua":[{"code":"undefined-global","message":"Undefined global undefined_thing.",` +
		`"severity":2,"range":{"start":{"line":0,"character":6}}}]}`
	tests := []struct {
		name       string
		args       []string
		report     string
		exitErr    error
		want       string
		wantTarget string
		wantErr    string
	}{
		{
			name: "reports the findings", report: report, exitErr: errors.New("exit status 1"),
			want: "warn.lua:1:7 Warning undefined-global: Undefined global undefined_thing.", wantTarget: "/ws",
		},
		{name: "a clean project", args: []string{"lib"}, report: "[]", want: "No problems in lib", wantTarget: "/ws/lib"},
		{name: "no report", exitErr: errors.New("exit status 2"), wantErr: "exit status 2", wantTarget: "/ws"},
		{name: "outside the workspace", args: []string{"/etc"}, wantErr: "/etc is outside the workspace"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
			var target string
			env.exec.handle = func(cmd workspaceapi.Cmd) (scriptedCmd, bool) {
				if cmd.Path != testServer {
					return scriptedCmd{}, false
				}
				for _, arg := range cmd.Args {
					if p, ok := strings.CutPrefix(arg, "--check_out_path="); ok && tt.report != "" {
						env.fs.writeFile(p, tt.report)
					}
					if p, ok := strings.CutPrefix(arg, "--check="); ok {
						target = p
					}
				}
				assert.Equal(t, []string{
					"RUNE_LUALS_METAPATH=/data/luals/meta", "RUNE_LUALS_LOGPATH=/data/luals/log",
				}, cmd.Env)
				return scriptedCmd{err: tt.exitErr}, true
			}
			out, err := env.run(t, append([]string{"check"}, tt.args...)...)
			assert.Equal(t, tt.wantTarget, target)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, out, tt.want)
			env.fs.mu.Lock()
			defer env.fs.mu.Unlock()
			assert.Len(t, env.fs.removed, 1, "the report is removed")
		})
	}
}

func TestLuaHandlerCheckNeedsAServer(t *testing.T) {
	env := newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
	env.server = ""
	_, err := env.run(t, "check")
	require.ErrorIs(t, err, errNoServer)
}

func TestLuaHandlerTools(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		setup    func(env *luaHandlerEnv)
		want     string
		wantErr  string
		wantCall string
		wantDir  string
	}{
		{
			name: "fmt formats the project",
			args: []string{"fmt"},
			setup: func(env *luaHandlerEnv) {
				env.tools["stylua"] = "/bin/stylua"
				env.exec.respond("/bin/stylua .", scriptedCmd{})
			},
			want:     "StyLua found nothing to report in game",
			wantCall: "/bin/stylua .", wantDir: "/ws/game",
		},
		{
			name: "lint passes its arguments",
			args: []string{"lint", "unused.lua"},
			setup: func(env *luaHandlerEnv) {
				env.tools["selene"] = "/bin/selene"
				env.exec.respond("/bin/selene unused.lua", scriptedCmd{stdout: "warning[unused_variable]: x is assigned\n"})
			},
			want:     "In game:\n\nwarning[unused_variable]",
			wantCall: "/bin/selene unused.lua", wantDir: "/ws/game",
		},
		{
			name: "lint findings fail with the output",
			args: []string{"lint"},
			setup: func(env *luaHandlerEnv) {
				env.tools["selene"] = "/bin/selene"
				env.exec.respond("/bin/selene .", scriptedCmd{stdout: "error[undefined_variable]", err: errors.New("exit status 1")})
			},
			wantErr: "selene . (in game): exit status 1\nerror[undefined_variable]",
		},
		{name: "fmt without StyLua", args: []string{"fmt"}, wantErr: "StyLua is not installed"},
		{
			name: "test runs the project's busted",
			args: []string{"test", "--verbose"},
			setup: func(env *luaHandlerEnv) {
				env.fs.addFile("/ws/game/lua_modules/bin/busted")
				env.exec.respond("/ws/game/lua_modules/bin/busted --verbose", scriptedCmd{stdout: "3 successes"})
			},
			want:     "3 successes",
			wantCall: "/ws/game/lua_modules/bin/busted --verbose", wantDir: "/ws/game",
		},
		{
			name: "test falls back to PATH",
			args: []string{"test"},
			setup: func(env *luaHandlerEnv) {
				env.exec.onPath("busted", "/usr/bin/busted").respond("/usr/bin/busted", scriptedCmd{stdout: "ok"})
			},
			want: "ok", wantCall: "/usr/bin/busted", wantDir: "/ws/game",
		},
		{name: "test without busted", args: []string{"test"}, wantErr: "busted is not installed"},
		{
			name: "rocks passes through",
			args: []string{"rocks", "install", "busted"},
			setup: func(env *luaHandlerEnv) {
				env.exec.onPath("luarocks", "/usr/bin/luarocks").
					respond("/usr/bin/luarocks install busted", scriptedCmd{stdout: "busted 2.2.0 is now installed"})
			},
			want:     "busted 2.2.0 is now installed",
			wantCall: "/usr/bin/luarocks install busted", wantDir: "/ws/game",
		},
		{name: "rocks without LuaRocks", args: []string{"rocks", "list"}, wantErr: "LuaRocks is not installed"},
		{name: "rocks without arguments", args: []string{"rocks"}, wantErr: "usage: lua rocks"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newLuaHandlerEnv(t, newFakeFS("/ws").addFile("game/stylua.toml").addFile("game/main.lua"), nil)
			env.focusFile(t, "/ws/game/main.lua")
			if tt.setup != nil {
				tt.setup(env)
			}
			out, err := env.run(t, tt.args...)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, out, tt.want)
			calls := env.exec.callsSnapshot()
			require.NotEmpty(t, calls)
			assert.Equal(t, tt.wantCall, calls[len(calls)-1])
			env.exec.mu.Lock()
			defer env.exec.mu.Unlock()
			assert.Equal(t, tt.wantDir, env.exec.dirs[len(env.exec.dirs)-1])
		})
	}
}

func TestLuaHandlerRun(t *testing.T) {
	fs := newFakeFS("/ws").addFile("game/.luarc.json").addFile("game/main.lua")
	env := newLuaHandlerEnv(t, fs, map[string][]answer{"lua.getConfig": {{raw: `"LuaJIT"`}}})
	env.exec.onPath("luajit", "/usr/bin/luajit").
		respond("/usr/bin/luajit -v", scriptedCmd{stdout: "LuaJIT 2.1.1713484068"}).
		respond("/usr/bin/luajit /ws/game/main.lua 1 2", scriptedCmd{stdout: "3\n"})

	out, err := env.run(t, "run", "game/main.lua", "1", "2")
	require.NoError(t, err)
	assert.Contains(t, out, "In game:\n\n3")
	assert.Equal(t, "lua@file:///ws/game", env.lsp.recorded()[0].serverID,
		"the runtime is the run file's project's, not the focused one's")

	_, err = env.run(t, "run")
	require.ErrorContains(t, err, "usage: lua run")
}

func TestLuaHandlerRestart(t *testing.T) {
	env := newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
	out, err := env.run(t, "restart")
	require.NoError(t, err)
	assert.Contains(t, out, "Restarted the Lua language servers.")
	assert.Equal(t, 1, env.restarts)
}

func TestLuaHandlerVersion(t *testing.T) {
	fs := newFakeFS("/ws").writeFile("/data/lib/lua/libexec/lua-debug/package.json", `{"version":"2.3.0"}`)
	env := newLuaHandlerEnv(t, fs, nil)
	env.tools["stylua"] = "/bin/stylua"
	env.exec.respond(testServer+" --version", scriptedCmd{stdout: "3.19.2\n"}).
		respond("/bin/stylua --version", scriptedCmd{stdout: "stylua 2.6.0\n"})

	out, err := env.run(t, "version")
	require.NoError(t, err)
	for _, want := range []string{
		"Language server: 3.19.2 (" + testServer + ")",
		"StyLua: 2.6.0 (/bin/stylua)",
		"selene: not found",
		"lua-debug: 2.3.0 (/data/lib/lua/libexec/lua-debug)",
	} {
		assert.Contains(t, out, want)
	}

	env = newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
	env.server = ""
	out, err = env.run(t, "version")
	require.NoError(t, err)
	assert.Contains(t, out, "Language server: not found")
	assert.Contains(t, out, "lua-debug: not installed")
}

func TestLuaHandlerHelp(t *testing.T) {
	env := newLuaHandlerEnv(t, newFakeFS("/ws"), nil)
	for _, args := range [][]string{nil, {"help"}} {
		out, err := env.run(t, args...)
		require.NoError(t, err)
		assert.Contains(t, out, "Subcommands")
		assert.Contains(t, out, "addon list | install <name> | remove <name>")
		assert.Contains(t, out, "the nearest directory above it")
	}
	out, err := env.run(t, "help", "runtime")
	require.NoError(t, err)
	assert.Contains(t, out, "Usage: runtime [5.1|5.2|5.3|5.4|5.5|luajit]")
	assert.NotContains(t, out, "Subcommands")

	_, err = env.run(t, "frobnicate")
	require.ErrorContains(t, err, "unknown command: frobnicate")
}

func TestLuaHandlerComplete(t *testing.T) {
	fs := newFakeFS("/ws").
		addFile("main.lua").addFile("lib/strings.lua").addFile(".git/hooks/x.lua").
		addFile("lua_modules/share/dep.lua").addFile("README.md").
		writeFile("/opt/luals/meta/3rd/love2d/config.json", love2dConfig).
		addDir(addonsCatalog + "/addons/busted").
		addDir(addonsInstall + "/luassert/module")
	env := newLuaHandlerEnv(t, fs, nil)
	env.nvim = true
	tests := []struct {
		args []string
		want []string
	}{
		{[]string{"r"}, []string{"restart", "rocks", "run", "runtime"}},
		{[]string{"runtime", "5"}, []string{"5.1", "5.2", "5.3", "5.4", "5.5"}},
		{[]string{"globals", ""}, []string{"add", "remove"}},
		{[]string{"addon", ""}, []string{"install", "list", "remove"}},
		{[]string{"addon", "install", ""}, []string{"busted"}},
		{[]string{"addon", "remove", ""}, []string{"luassert"}},
		{[]string{"host", ""}, []string{"love2d", "luassert", "nvim"}},
		{[]string{"ffi", ""}, []string{"reload"}},
		{[]string{"run", ""}, []string{"lib/strings.lua", "main.lua"}},
		{[]string{"check", "l"}, []string{"lib/strings.lua"}},
		{[]string{"fmt", ""}, []string{}},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			got := env.complete(t, tt.args...)
			if len(tt.want) == 0 {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, tt.want, got)
		})
	}
	all := env.complete(t)
	assert.True(t, slices.IsSorted(all))
	assert.Equal(t, luaSubcommandNames, all)
}

func TestLuaFilesIsBounded(t *testing.T) {
	fs := newFakeFS("/ws")
	deep := "/ws"
	for range luaFileScanDepth + 2 {
		deep = filepath.Join(deep, "d")
		fs.addFile(filepath.Join(deep, "x.lua"))
	}
	files := luaFiles(fs, "/ws")
	assert.Len(t, files, luaFileScanDepth, "a deep tree is cut at the scan depth")
	assert.Equal(t, "d/x.lua", files[len(files)-1])
}
