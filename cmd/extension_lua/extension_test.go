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
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/extensionapi"
	"github.com/unstablebuild/rune-go-sdk/api/pkgapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/extension/langext"
	"unstable.build/rune/internal/extension/langext/langexttest"
)

// packagedLua is a lua package shipping LuaLS and StyLua.
func packagedLua() *langexttest.Installer {
	return &langexttest.Installer{Files: []string{
		"/data/lib/lua/bin/lua-language-server",
		"/data/lib/lua/bin/stylua",
	}}
}

// luaExtensionEnv is the extension brought up against a fake workspace
// at /ws whose Rune data directory is /data.
type luaExtensionEnv struct {
	lsp     *captureLSP
	editor  *fakeEditor
	notify  *fakeNotifications
	console textapi.CommandManual
	prompt  textapi.CommandManual
	err     error
}

func runLuaExtension(t *testing.T, fs *fakeFS, inst *langexttest.Installer) luaExtensionEnv {
	t.Helper()
	env := luaExtensionEnv{lsp: newCaptureLSP(), editor: &fakeEditor{}, notify: &fakeNotifications{}}
	env.err = (&luaExtension{}).extendWorkspaceWith(context.Background(), luaDeps{
		fs: fs, exec: newFakeExecutor(), notify: env.notify, lsp: env.lsp, editor: env.editor,
		wm: &fakeWM{}, opener: &recordingOpener{}, inst: inst, cfg: stubConfig{}, dataDir: "/data",
		registerREPL: func(m textapi.CommandManual, _ textapi.REPLHandler) error {
			env.console = m
			return nil
		},
		registerCommand: func(m textapi.CommandManual, _ textapi.CommandHandler) error {
			env.prompt = m
			return nil
		},
	})
	return env
}

func (env luaExtensionEnv) rootURIs() []string {
	var uris []string
	for _, p := range env.lsp.captured() {
		uris = append(uris, p.RootURI)
	}
	return uris
}

func TestNewExtensionMetadata(t *testing.T) {
	_, meta := NewExtension()
	assert.Equal(t, "lua", meta.ExtensionID)
	assert.Equal(t, debug.Tag, meta.ExtensionVersion)
	for _, p := range []extensionapi.Permission{
		extensionapi.PermissionLSP,
		extensionapi.PermissionPackages,
		extensionapi.PermissionCommands,
		extensionapi.PermissionExecute,
		extensionapi.PermissionFileSystem,
		extensionapi.PermissionBrowserWindowManager,
		extensionapi.PermissionBrowserResourceOpener,
	} {
		assert.Contains(t, meta.Permissions, p)
	}
}

func TestIsLuaFile(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/ws/main.lua", true},
		{"/ws/lua/plugin/init.lua", true},
		{"/ws/.luarc.json", false},
		{"/ws/main.luau", false},
		{"/ws/lua", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			uri, err := workspaceapi.ParseURI("file://" + tt.path)
			require.NoError(t, err)
			assert.Equal(t, tt.want, isLuaFile(uri))
		})
	}
}

func TestHasMarker(t *testing.T) {
	for _, marker := range luaMarkers {
		t.Run(marker, func(t *testing.T) {
			assert.True(t, hasMarker(newFakeFS("/ws").addFile(marker), "/ws"))
		})
	}
	t.Run("sources alone are no project", func(t *testing.T) {
		assert.False(t, hasMarker(newFakeFS("/ws").addFile("main.lua").addFile("sub/stylua.toml"), "/ws"))
	})
}

func TestExtendWorkspaceInitializesMarkedRoot(t *testing.T) {
	env := runLuaExtension(t, newFakeFS("/ws").addFile(".luarc.json"), packagedLua())
	require.NoError(t, env.err)

	inits := env.lsp.captured()
	require.Len(t, inits, 1)
	assert.Equal(t, "file:///ws", inits[0].RootURI)
	var opts map[string]any
	require.NoError(t, json.Unmarshal(inits[0].InitializeOptions, &opts))
	assert.Equal(t, "lua", opts["langID"])
	assert.Equal(t, "/data/lib/lua/bin/lua-language-server", opts["command"])
	assert.Equal(t, "/data/luals/storage", opts["storagePath"])
	assert.Equal(t, map[string]any{
		"textDocument/formatting":      "/data/lib/lua/bin/stylua --lsp",
		"textDocument/rangeFormatting": "/data/lib/lua/bin/stylua --lsp",
	}, opts["alternate_commands"])
}

func TestExtendWorkspaceFailsWithoutServer(t *testing.T) {
	inst := &langexttest.Installer{Err: pkgapi.ErrNotInstalled}
	env := runLuaExtension(t, newFakeFS("/ws").addFile("stylua.toml"), inst)
	require.ErrorContains(t, env.err, "no Lua language server found")
	assert.Empty(t, env.lsp.captured())
	require.Len(t, env.notify.messages(), 1)
	assert.Contains(t, env.notify.messages()[0], "could not locate lua-language-server")
}

func TestExtendWorkspaceDiscovery(t *testing.T) {
	tests := []struct {
		name     string
		fs       func() *fakeFS
		open     string
		wantRoot string
	}{
		{
			name:     "nested project initializes at its marker",
			fs:       func() *fakeFS { return newFakeFS("/ws").addFile("game/.luarc.json").addFile("game/src/main.lua") },
			open:     "/ws/game/src/main.lua",
			wantRoot: "file:///ws/game",
		},
		{
			name: "the nearest marker wins",
			fs: func() *fakeFS {
				return newFakeFS("/ws").addFile("dotfiles/selene.toml").
					addFile("dotfiles/nvim/stylua.toml").addFile("dotfiles/nvim/lua/plugin/init.lua")
			},
			open:     "/ws/dotfiles/nvim/lua/plugin/init.lua",
			wantRoot: "file:///ws/dotfiles/nvim",
		},
		{
			name:     "a loose script is served from the workspace root",
			fs:       func() *fakeFS { return newFakeFS("/ws").addFile("scripts/build.lua") },
			open:     "/ws/scripts/build.lua",
			wantRoot: "file:///ws",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := runLuaExtension(t, tt.fs(), packagedLua())
			require.NoError(t, env.err)
			require.Empty(t, env.lsp.captured(), "an unmarked root is not brought up eagerly")

			env.editor.open(t, tt.open)
			env.lsp.waitForInit(t)
			assert.Equal(t, []string{tt.wantRoot}, env.rootURIs())
		})
	}
}

func TestExtendWorkspaceLooseScriptKeepsNestedProjects(t *testing.T) {
	fs := newFakeFS("/ws").addFile("build.lua").addFile("game/.luarc.json").addFile("game/main.lua")
	env := runLuaExtension(t, fs, packagedLua())
	require.NoError(t, env.err)

	env.editor.open(t, "/ws/build.lua")
	env.lsp.waitForInit(t)
	env.editor.open(t, "/ws/game/main.lua")
	env.lsp.waitForInit(t)
	env.editor.open(t, "/ws/tools.lua")
	select {
	case <-env.lsp.ch:
		t.Fatalf("the workspace root came up twice: %v", env.rootURIs())
	case <-time.After(200 * time.Millisecond):
	}
	assert.Equal(t, []string{"file:///ws", "file:///ws/game"}, env.rootURIs())
}

func TestRootFallbackRestartsOnlyARootItBroughtUp(t *testing.T) {
	var roots []string
	f := &rootFallback{
		ws: workspace{root: langext.Root{Dir: "/ws", URI: "file:///ws"}},
		bringUp: func(_ context.Context, root langext.Root) error {
			roots = append(roots, root.URI)
			return nil
		},
	}
	require.NoError(t, f.restart(t.Context()))
	assert.Empty(t, roots)

	require.NoError(t, f.ensure(t.Context()))
	require.NoError(t, f.ensure(t.Context()))
	require.NoError(t, f.restart(t.Context()))
	assert.Equal(t, []string{"file:///ws", "file:///ws"}, roots)
}

func TestExtendWorkspaceIgnoresUnrelatedOpens(t *testing.T) {
	env := runLuaExtension(t, newFakeFS("/ws").addFile("main.go"), packagedLua())
	require.NoError(t, env.err)

	env.editor.open(t, "/ws/main.go")
	env.editor.open(t, "/other/outside.lua")
	select {
	case <-env.lsp.ch:
		t.Fatalf("unexpected bring-up: %v", env.rootURIs())
	case <-time.After(200 * time.Millisecond):
	}
}

func TestExtendWorkspaceRegistersCommands(t *testing.T) {
	env := runLuaExtension(t, newFakeFS("/ws"), packagedLua())
	require.NoError(t, env.err)
	assert.Equal(t, "lua", env.console.Name)
	assert.Equal(t, "lua", env.prompt.Name)
	var prompt []string
	for _, c := range env.prompt.Commands {
		prompt = append(prompt, c.Name)
	}
	assert.ElementsMatch(t, []string{"require", "open-luarc", "debug-snippet"}, prompt)
	var console []string
	for _, c := range env.console.Commands {
		console = append(console, c.Name)
	}
	assert.ElementsMatch(t, luaSubcommandNames, append(console, "help"))
}

func TestWorkspaceProjectRoot(t *testing.T) {
	fs := newFakeFS("/ws").addFile("app/.luarc.json").addFile("app/src/main.lua").addFile("tools/gen.lua")
	uri, err := fs.URI(".")
	require.NoError(t, err)
	ws := workspace{fs: fs, uri: uri, root: langext.Root{Dir: "/ws", URI: "file:///ws"}}
	tests := []struct {
		name string
		root langext.Root
		want string
	}{
		{"a file below a marker", ws.projectRoot(mustURI(t, "/ws/app/src/main.lua")), "/ws/app"},
		{"a loose file", ws.projectRoot(mustURI(t, "/ws/tools/gen.lua")), "/ws"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.root.Dir)
			assert.Equal(t, "file://"+tt.want, tt.root.URI)
		})
	}
}

func TestFocusTrackerRemembersTheLastLuaFile(t *testing.T) {
	f := &focusTracker{wsDir: "/ws"}
	_, ok := f.lastFile()
	require.False(t, ok)

	focus := func(path string) {
		f.Handle(context.Background(), textapi.Event{Type: textapi.EventTypeFocus, URI: mustURI(t, path)})
	}
	focus("/ws/main.lua")
	focus("/ws/README.md")
	focus("/elsewhere/other.lua")
	f.Handle(context.Background(), textapi.Event{Type: textapi.EventTypeOpen, URI: mustURI(t, "/ws/util.lua")})

	got, ok := f.lastFile()
	require.True(t, ok)
	assert.Equal(t, "/ws/main.lua", got.Path(), "only focusing a workspace Lua file moves it")
}

func TestInsideDir(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/ws", true},
		{"/ws/a.lua", true},
		{"/ws/sub/a.lua", true},
		{"/wsx/a.lua", false},
		{"/a.lua", false},
		{"/ws/../etc/passwd", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			assert.Equal(t, tt.want, insideDir("/ws", tt.path))
		})
	}
}

func mustURI(t *testing.T, path string) workspaceapi.URI {
	t.Helper()
	uri, err := workspaceapi.ParseURI("file://" + path)
	require.NoError(t, err)
	return uri
}
