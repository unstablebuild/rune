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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/extension/langext"
)

const testDebugDir = "/data/lib/lua/libexec/lua-debug"

// luaActionEnv is the command-prompt command over a fake workspace at
// /ws.
type luaActionEnv struct {
	h      textapi.CommandHandler
	fs     *fakeFS
	lsp    *requestLSP
	editor *fakeEditor
	wm     *fakeWM
	opener *recordingOpener
	notify *fakeNotifications
}

func newLuaActionEnv(t *testing.T, fs *fakeFS, answers map[string][]answer) *luaActionEnv {
	t.Helper()
	uri, err := fs.URI(".")
	require.NoError(t, err)
	env := &luaActionEnv{
		fs: fs, lsp: newRequestLSP(answers), editor: &fakeEditor{}, wm: &fakeWM{},
		opener: &recordingOpener{}, notify: &fakeNotifications{},
	}
	_, env.h = newLuaActionHandler(luaActionConfig{
		editor: env.editor, wm: env.wm, opener: env.opener, notify: env.notify,
		luals:    lualsClient{lsp: env.lsp},
		ws:       workspace{fs: fs, uri: uri, root: langext.Root{Dir: "/ws", URI: "file:///ws"}},
		debugDir: testDebugDir,
	})
	return env
}

// autoRequires decodes the argument of every lua.autoRequire sent.
func (env *luaActionEnv) autoRequires(t *testing.T) []map[string]string {
	t.Helper()
	var out []map[string]string
	for _, r := range env.lsp.recorded() {
		if r.command != "lua.autoRequire" {
			continue
		}
		require.Len(t, r.arguments, 1)
		var arg map[string]string
		require.NoError(t, json.Unmarshal(r.arguments[0], &arg))
		out = append(out, arg)
	}
	return out
}

func TestModuleName(t *testing.T) {
	tests := []struct {
		rel  string
		want string
	}{
		{"util.lua", "util"},
		{"lib/strings.lua", "lib.strings"},
		{"mod/init.lua", "mod"},
		{"init.lua", "init"},
		{"lua/myplugin/init.lua", "myplugin"},
		{"lua/myplugin/config.lua", "myplugin.config"},
		{"lua.lua", "lua"},
	}
	for _, tt := range tests {
		t.Run(tt.rel, func(t *testing.T) {
			assert.Equal(t, tt.want, moduleName(tt.rel))
		})
	}
}

func TestModuleFile(t *testing.T) {
	fs := newFakeFS("/ws").
		addFile("util.lua").addFile("mod/init.lua").addFile("lua/myplugin/init.lua").addFile("lua/myplugin/config.lua")
	tests := []struct {
		module string
		want   string
		wantOK bool
	}{
		{"util", "/ws/util.lua", true},
		{"mod", "/ws/mod/init.lua", true},
		{"myplugin", "/ws/lua/myplugin/init.lua", true},
		{"myplugin.config", "/ws/lua/myplugin/config.lua", true},
		{"missing", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.module, func(t *testing.T) {
			got, ok := moduleFile(fs, "/ws", tt.module)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestLuaActionRouter(t *testing.T) {
	env := newLuaActionEnv(t, newFakeFS("/ws"), nil)
	require.ErrorContains(t, env.h.HandleCommand(t.Context(), textapi.Command{Name: "ts"}), "unknown command: ts")
	require.ErrorContains(t, env.h.HandleCommand(t.Context(), textapi.Command{Name: "lua"}), "missing subcommand")
	require.ErrorContains(t, env.h.HandleCommand(t.Context(), textapi.Command{Name: "lua", Args: []string{"x"}}),
		"unknown lua subcommand: x")
	for _, sub := range []string{"require", "open-luarc", "debug-snippet"} {
		require.ErrorIs(t, env.h.HandleCommand(t.Context(), textapi.Command{Name: "lua", Args: []string{sub}}), errNoFile)
	}

	it, err := env.h.Complete(t.Context(), "lua", []string{"r"})
	require.NoError(t, err)
	names, err := iterator.ToSlice(t.Context(), it)
	require.NoError(t, err)
	assert.Equal(t, []string{"debug-snippet", "open-luarc", "require"}, names)
}

func TestRequireNamedModule(t *testing.T) {
	fs := newFakeFS("/ws").addFile("game/.luarc.json").addFile("game/main.lua").addFile("game/lib/strings.lua")
	env := newLuaActionEnv(t, fs, map[string][]answer{"lua.autoRequire": {{raw: `null`}}})

	require.NoError(t, env.h.HandleCommand(t.Context(), promptCmd(t, "/ws/game/main.lua", "require", "lib.strings")))
	assert.Equal(t, []map[string]string{{
		"uri": "file:///ws/game/main.lua", "target": "file:///ws/game/lib/strings.lua", "name": "strings",
	}}, env.autoRequires(t))
	assert.Equal(t, "lua@file:///ws/game", env.lsp.recorded()[0].serverID)

	err := env.h.HandleCommand(t.Context(), promptCmd(t, "/ws/game/main.lua", "require", "lib.missing"))
	require.ErrorContains(t, err, "no module lib.missing in /ws/game")
	err = env.h.HandleCommand(t.Context(), promptCmd(t, "/ws/game/main.lua", "require", "a", "b"))
	require.ErrorContains(t, err, "usage: lua require")
}

func TestRequirePicksAModule(t *testing.T) {
	fs := newFakeFS("/ws").addFile(".luarc.json").addFile("main.lua").addFile("util.lua").addFile("lib/strings.lua")
	env := newLuaActionEnv(t, fs, map[string][]answer{"lua.autoRequire": {{raw: `null`}}})

	done := make(chan error, 1)
	go func() { done <- env.h.HandleCommand(t.Context(), promptCmd(t, "/ws/main.lua", "require")) }()
	require.Eventually(t, func() bool { return env.wm.picker() != nil }, 5*time.Second, 10*time.Millisecond)
	picker := env.wm.picker()
	picker.Handle(term.Event{Type: term.EventKey, Key: term.KeyArrowDown})
	picker.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
	require.NoError(t, <-done)

	assert.Equal(t, []map[string]string{{
		"uri": "file:///ws/main.lua", "target": "file:///ws/util.lua", "name": "util",
	}}, env.autoRequires(t), "the modules are offered by name, the current file left out")
}

func TestRequirePickerDismissed(t *testing.T) {
	fs := newFakeFS("/ws").addFile("main.lua").addFile("util.lua")
	env := newLuaActionEnv(t, fs, nil)
	done := make(chan error, 1)
	go func() { done <- env.h.HandleCommand(t.Context(), promptCmd(t, "/ws/main.lua", "require")) }()
	require.Eventually(t, func() bool { return env.wm.picker() != nil }, 5*time.Second, 10*time.Millisecond)
	env.wm.picker().Handle(term.Event{Type: term.EventKey, Key: term.KeyEsc})
	require.NoError(t, <-done)
	assert.Empty(t, env.lsp.recorded())
}

func TestRequireWithoutOtherModules(t *testing.T) {
	env := newLuaActionEnv(t, newFakeFS("/ws").addFile("main.lua"), nil)
	require.NoError(t, env.h.HandleCommand(t.Context(), promptCmd(t, "/ws/main.lua", "require")))
	assert.Equal(t, []string{"No other Lua files in /ws"}, env.notify.messages())
	assert.Nil(t, env.wm.picker())
}

func TestOpenLuarc(t *testing.T) {
	tests := []struct {
		name       string
		fs         func() *fakeFS
		file       string
		want       string
		wantCreate bool
	}{
		{
			name: "the nearest config",
			fs: func() *fakeFS {
				return newFakeFS("/ws").addFile("game/.luarc.json").addFile("game/src/.luarc.jsonc").
					addFile("game/src/ui/menu.lua")
			},
			file: "/ws/game/src/ui/menu.lua",
			want: "/ws/game/src/.luarc.jsonc",
		},
		{
			name: "the project root's config",
			fs:   func() *fakeFS { return newFakeFS("/ws").addFile("game/.luarc.json").addFile("game/src/main.lua") },
			file: "/ws/game/src/main.lua",
			want: "/ws/game/.luarc.json",
		},
		{
			name: "a config above the project root is not the project's",
			fs: func() *fakeFS {
				return newFakeFS("/ws").addFile(".luarc.json").addFile("plugin/stylua.toml").addFile("plugin/init.lua")
			},
			file:       "/ws/plugin/init.lua",
			want:       "/ws/plugin/.luarc.json",
			wantCreate: true,
		},
		{
			name:       "created at the project root",
			fs:         func() *fakeFS { return newFakeFS("/ws").addFile("scripts/build.lua") },
			file:       "/ws/scripts/build.lua",
			want:       "/ws/.luarc.json",
			wantCreate: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newLuaActionEnv(t, tt.fs(), nil)
			require.NoError(t, env.h.HandleCommand(t.Context(), promptCmd(t, tt.file, "open-luarc")))
			assert.Equal(t, []string{"file://" + tt.want}, env.opener.openedURIs())
			win, content := env.wm.shown()
			assert.Equal(t, fakeWindow{id: editorWinID}, win)
			assert.Equal(t, "file://"+tt.want, content.(*stubResource).uri.String())
			if !tt.wantCreate {
				assert.Empty(t, env.notify.messages())
				return
			}
			content2, ok := env.fs.read(tt.want)
			require.True(t, ok)
			assert.Equal(t, "{}\n", content2)
			assert.Equal(t, []string{"Created " + tt.want}, env.notify.messages())
		})
	}
}

func TestDebugSnippet(t *testing.T) {
	const want = "local dbg = dofile(\"" + testDebugDir + "/script/debugger.lua\")\n" +
		"dbg:start(\"127.0.0.1:4278\"):event(\"wait\")\n"
	tests := []struct {
		name   string
		cursor term.Coordinates
		live   term.Coordinates
		wantAt term.Coordinates
	}{
		{name: "above the cursor line", cursor: term.Coordinates{X: 7, Y: 4}, wantAt: term.Coordinates{Y: 4}},
		{name: "a missing cursor is the live one", live: term.Coordinates{X: 2, Y: 9}, wantAt: term.Coordinates{Y: 9}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newLuaActionEnv(t, newFakeFS("/ws").addFile(testDebugDir+"/script/debugger.lua"), nil)
			env.editor.live = tt.live
			cmd := promptCmd(t, "/ws/main.lua", "debug-snippet")
			cmd.Cursor.Content = tt.cursor
			require.NoError(t, env.h.HandleCommand(t.Context(), cmd))
			assert.Equal(t, []recordedEdit{{start: tt.wantAt, end: tt.wantAt, text: want}}, env.editor.edits)
		})
	}
}

func TestDebugSnippetNeedsLuaDebug(t *testing.T) {
	env := newLuaActionEnv(t, newFakeFS("/ws"), nil)
	err := env.h.HandleCommand(t.Context(), promptCmd(t, "/ws/main.lua", "debug-snippet"))
	require.ErrorContains(t, err, "lua-debug is not installed")
	assert.Empty(t, env.editor.edits)
}
