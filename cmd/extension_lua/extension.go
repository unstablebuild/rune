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
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/extensionapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/extension/langext"
)

// luaLanguageID keys the LuaLS server of each project root and names the
// Rune package.
const luaLanguageID = "lua"

var luaMarkers = []string{
	".luarc.json", ".luarc.jsonc", ".emmyrc.json",
	"stylua.toml", ".stylua.toml", "selene.toml", ".luacheckrc",
	"lux.toml", ".busted", "game.project",
}

// NewExtension returns the Lua extension and its metadata.
func NewExtension() (extensionapi.WorkspaceExtension, extensionapi.Metadata) {
	ext := &luaExtension{}
	meta := extensionapi.Metadata{
		DeveloperID:    "Unstable Build",
		DeveloperEmail: "it@unstable.build",
		DeveloperKey:   "064D4ABCFA6D9338",
		ExtensionID:    "lua",
		ExtensionName:  "Lua Language Extension",
		// debug.Tag is stamped by the rune-language-lua build with the package's release tag.
		ExtensionVersion: debug.Tag,
		Permissions: extensionapi.NewPermissions(
			extensionapi.PermissionLSP,
			extensionapi.PermissionEditor,
			extensionapi.PermissionCommands,
			extensionapi.PermissionConfig,
			extensionapi.PermissionBrowserWindowManager,
			extensionapi.PermissionBrowserResourceOpener,
			extensionapi.PermissionNotifications,
			extensionapi.PermissionExecute,
			extensionapi.PermissionFileSystem,
			extensionapi.PermissionPackages,
		),
	}
	return ext, meta
}

type luaExtension struct{}

func (e *luaExtension) ExtendWorkspace(
	ctx context.Context, w *extensionapi.Workspace, cfg config.Config,
) error {
	return e.extendWorkspaceWith(ctx, luaDeps{
		fs:              w.FileSystem(ctx),
		exec:            w.Executor(ctx),
		notify:          w.Notifications(ctx),
		lsp:             w.LSP(ctx),
		editor:          w.Editor(ctx),
		wm:              w.WindowManager(ctx),
		opener:          w.ResourceOpener(ctx),
		inst:            w,
		cfg:             cfg,
		dataDir:         hostDataDir(ctx, w),
		registerREPL:    w.RegisterREPLCommand,
		registerCommand: w.RegisterCommand,
	})
}

type installRoot interface {
	FindInstalledResource(ctx context.Context, relpath string) (string, error)
}

// hostDataDir is Rune's data directory on the workspace host, which holds
// the lua package's lua-debug and the LuaLS state. It is "" when unknown.
func hostDataDir(ctx context.Context, root installRoot) string {
	dir, err := root.FindInstalledResource(ctx, ".")
	if err != nil {
		slog.Warn("resolve data directory on the workspace host; lua-debug and LuaLS state disabled",
			"error", err)
		return ""
	}
	return dir
}

// luaDeps groups the workspace services the extension is built from.
type luaDeps struct {
	fs              workspaceapi.FileSystem
	exec            workspaceapi.Executor
	notify          browserapi.Notifications
	lsp             semanticapi.LSP
	editor          textapi.Editor
	wm              browserapi.WindowManager
	opener          browserapi.ResourceOpener
	inst            langext.Installer
	cfg             config.Config
	dataDir         string
	registerREPL    func(textapi.CommandManual, textapi.REPLHandler) error
	registerCommand func(textapi.CommandManual, textapi.CommandHandler) error
}

func (e *luaExtension) extendWorkspaceWith(ctx context.Context, d luaDeps) error {
	cwd, err := d.fs.URI(".")
	if err != nil {
		return fmt.Errorf("resolve cwd uri: %w", err)
	}
	ws := workspace{fs: d.fs, uri: cwd, root: langext.Root{Dir: cwd.Path(), URI: "file://" + cwd.Path()}}
	vimruntime := &vimRuntime{exec: d.exec}

	init := langext.NewInitializer(ctx, d.fs, d.editor, d.inst, langext.ProjectConfig{
		LanguageID: luaLanguageID,
		Markers:    luaMarkers,
		FileMatch:  isLuaFile,
		Tools:      []string{"lua-language-server", "stylua", "selene"},
		InitRoot: func(ctx context.Context, root langext.Root, tools *langext.Tools) error {
			return initializeLuaRoot(ctx, d, tools, vimruntime, root)
		},
	})
	if err := init.Start(); err != nil {
		return fmt.Errorf("subscribe lua open events: %w", err)
	}
	fallback := &rootFallback{baseCtx: ctx, ws: ws, bringUp: func(ctx context.Context, root langext.Root) error {
		return initializeLuaRoot(ctx, d, init.Tools(), vimruntime, root)
	}}
	if err := d.editor.SubscribeEvents([]textapi.EventType{textapi.EventTypeOpen}, fallback); err != nil {
		return fmt.Errorf("subscribe lua fallback events: %w", err)
	}
	focus := &focusTracker{wsDir: ws.root.Dir}
	if err := d.editor.SubscribeEvents([]textapi.EventType{textapi.EventTypeFocus}, focus); err != nil {
		return fmt.Errorf("subscribe lua focus events: %w", err)
	}

	luals := lualsClient{lsp: d.lsp}
	manual, handler := newLuaHandler(luaHandlerConfig{
		exec:    d.exec,
		ws:      ws,
		focus:   focus,
		luals:   luals,
		dataDir: d.dataDir,
		server: func(ctx context.Context) string {
			return resolveServer(ctx, d.cfg, d.notify, d.exec, init.Tools())
		},
		tool: func(ctx context.Context, name string) string {
			return findTool(ctx, init.Tools(), d.notify, d.exec, name)
		},
		nvim: func(ctx context.Context) bool { return vimruntime.get(ctx) != "" },
		restart: func(ctx context.Context) error {
			return errors.Join(init.Reinitialize(ctx), fallback.restart(ctx))
		},
	})
	if err := d.registerREPL(manual, handler); err != nil {
		return fmt.Errorf("register lua command: %w", err)
	}
	actionManual, actionHandler := newLuaActionHandler(luaActionConfig{
		editor: d.editor, wm: d.wm, opener: d.opener, notify: d.notify,
		luals: luals, ws: ws, debugDir: luaDebugDir(d.dataDir),
	})
	if err := d.registerCommand(actionManual, actionHandler); err != nil {
		return fmt.Errorf("register lua action command: %w", err)
	}

	if hasMarker(d.fs, ws.root.Dir) {
		return init.InitializeAt(ctx, ws.root)
	}
	return nil
}

func initializeLuaRoot(
	ctx context.Context, d luaDeps, tools *langext.Tools, vimruntime *vimRuntime, root langext.Root,
) error {
	server := resolveServer(ctx, d.cfg, d.notify, d.exec, tools)
	if server == "" {
		return errors.New("no Lua language server found")
	}
	stylua := findTool(ctx, tools, d.notify, d.exec, "stylua")
	params, err := luaInitializeParams(root.URI, server, stylua, lualsStateDir(d.dataDir), vimruntime.get(ctx))
	if err != nil {
		return fmt.Errorf("build init params: %w", err)
	}
	if _, err := d.lsp.Initialize(ctx, params); err != nil {
		return fmt.Errorf("initialize lua lsp: %w", err)
	}
	slog.Info("lua lsp initialized", "root", root.Dir, "server", server, "stylua", stylua)
	return nil
}

func isLuaFile(uri workspaceapi.URI) bool {
	return filepath.Ext(uri.Path()) == ".lua"
}

// hasMarker reports whether dir holds a Lua project marker.
func hasMarker(fs workspaceapi.FileSystem, dir string) bool {
	for _, marker := range luaMarkers {
		if _, err := fs.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

// workspace locates the project root, and so the LuaLS server, that
// serves a workspace file.
type workspace struct {
	fs   workspaceapi.FileSystem
	uri  workspaceapi.URI
	root langext.Root
}

// projectRoot returns the root of the server the extension brings up for
// the file at uri: its nearest marked directory, else the workspace
// root, which serves loose files.
func (w workspace) projectRoot(uri workspaceapi.URI) langext.Root {
	if root, ok := langext.FindProjectRoot(w.fs, w.uri, uri, luaMarkers); ok {
		return root
	}
	return w.root
}

// rootFallback brings up the workspace root for a workspace file with no
// enclosing marker, so a loose script still gets a server. It does so
// itself rather than through the Initializer, which would then skip
// every file below the root: a nested project must still get its own
// server, since LuaLS reads only its root's .luarc.json.
type rootFallback struct {
	// baseCtx outlives the per-event context, which the editor cancels
	// as soon as Handle returns.
	baseCtx context.Context
	ws      workspace
	bringUp func(ctx context.Context, root langext.Root) error

	mu sync.Mutex
	up bool
}

func (f *rootFallback) Handle(_ context.Context, ev textapi.Event) bool {
	if ev.Type != textapi.EventTypeOpen || !isLuaFile(ev.URI) || !insideDir(f.ws.root.Dir, ev.URI.Path()) {
		return false
	}
	if _, found := langext.FindProjectRoot(f.ws.fs, f.ws.uri, ev.URI, luaMarkers); found {
		return false
	}
	go debug.CapturePanicReport(func() {
		if err := f.ensure(f.baseCtx); err != nil {
			slog.Warn("lua workspace root bring-up failed", "root", f.ws.root.Dir, "error", err)
		}
	})
	return false
}

// ensure brings up the workspace root unless it is up. A failed bring-up
// is retried by the next loose file opened.
func (f *rootFallback) ensure(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.up {
		return nil
	}
	if err := f.bringUp(ctx, f.ws.root); err != nil {
		return err
	}
	f.up = true
	return nil
}

// restart brings the workspace root up again if it is up.
func (f *rootFallback) restart(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.up {
		return nil
	}
	return f.bringUp(ctx, f.ws.root)
}

// focusTracker remembers the workspace Lua file focused last, which the
// commands fall back to when no file is named. Focusing anything else
// does not clear it.
type focusTracker struct {
	wsDir string

	mu   sync.Mutex
	file workspaceapi.URI
}

var _ textapi.EventHandler = (*focusTracker)(nil)

func (f *focusTracker) Handle(_ context.Context, ev textapi.Event) bool {
	if ev.Type != textapi.EventTypeFocus || !isLuaFile(ev.URI) || !insideDir(f.wsDir, ev.URI.Path()) {
		return false
	}
	f.mu.Lock()
	f.file = ev.URI
	f.mu.Unlock()
	return false
}

// lastFile returns the Lua file focused last, if any.
func (f *focusTracker) lastFile() (workspaceapi.URI, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.file, f.file.String() != ""
}

// insideDir reports whether path is dir or below it.
func insideDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
