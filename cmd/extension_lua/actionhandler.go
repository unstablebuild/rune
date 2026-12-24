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
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/ide/idelsp/lspcmd"
)

// luaDefaultAttachAddr is where `lua debug-snippet` makes the host
// program listen, and where the lua package's attach configuration
// connects.
const luaDefaultAttachAddr = "127.0.0.1:4278"

var errNoFile = errors.New("no file open; open a file first")

// luaActionConfig groups the dependencies of the command-prompt handler.
// debugDir is lua-debug's install directory on the workspace host, ""
// when unknown.
type luaActionConfig struct {
	editor   textapi.Editor
	wm       browserapi.WindowManager
	opener   browserapi.ResourceOpener
	notify   browserapi.Notifications
	luals    lualsClient
	ws       workspace
	debugDir string
}

// newLuaActionHandler builds the `lua` command-prompt handler: edits at
// the cursor and jumps that need no console output.
func newLuaActionHandler(cfg luaActionConfig) (textapi.CommandManual, textapi.CommandHandler) {
	handlers := map[string]textapi.CommandHandler{
		"require":       &requireCmd{cfg: cfg},
		"open-luarc":    &openLuarcCmd{cfg: cfg},
		"debug-snippet": &debugSnippetCmd{cfg: cfg},
	}
	manual := textapi.CommandManual{
		Name:     luaCommandName,
		Summary:  "Lua commands powered by the Lua language server",
		Synopsis: "<subcommand> [<args>...]",
		Commands: []textapi.CommandManual{
			{Name: "require", Summary: "Require another module of the project, picked from its files or named",
				Synopsis: "[<module>]"},
			{Name: "open-luarc", Summary: "Open the .luarc.json that configures the current file, creating one at the project root if there is none"},
			{Name: "debug-snippet", Summary: "Insert the lines that let `debugger attach lua` attach to the program running this file"},
		},
	}
	return manual, &luaActionRouter{handlers: handlers, editor: cfg.editor}
}

var _ textapi.CommandHandler = (*luaActionRouter)(nil)

type luaActionRouter struct {
	handlers map[string]textapi.CommandHandler
	editor   textapi.Editor
}

func (r *luaActionRouter) HandleCommand(ctx context.Context, cmd textapi.Command) error {
	if cmd.Name != luaCommandName {
		return fmt.Errorf("unknown command: %s", cmd.Name)
	}
	if len(cmd.Args) == 0 {
		return fmt.Errorf("missing subcommand")
	}
	cmd.Name, cmd.Args = cmd.Args[0], cmd.Args[1:]
	h, ok := r.handlers[cmd.Name]
	if !ok {
		return fmt.Errorf("unknown lua subcommand: %s", cmd.Name)
	}
	r.refreshCursor(&cmd)
	return h.HandleCommand(ctx, cmd)
}

// refreshCursor replaces a zero cursor snapshot with the live editor
// cursor. Dispatch paths that cannot capture a cursor (a non-text window
// in focus, a stale tab handler) deliver {0,0} alongside a valid
// resource, which would edit the top of the file.
func (r *luaActionRouter) refreshCursor(cmd *textapi.Command) {
	if cmd.Resource == nil || cmd.Cursor.Content != (term.Coordinates{}) {
		return
	}
	if live, err := r.editor.Cursor(cmd.Resource); err == nil {
		cmd.Cursor.Content = live
	}
}

func (r *luaActionRouter) Complete(
	ctx context.Context, cmd string, args []string,
) (iterator.Iterator[string], error) {
	if cmd != luaCommandName {
		return nil, fmt.Errorf("unknown command: %s", cmd)
	}
	if len(args) == 0 {
		return iterator.Empty[string](), nil
	}
	if h, ok := r.handlers[args[0]]; ok {
		return h.Complete(ctx, args[0], args[1:])
	}
	names := make([]string, 0, len(r.handlers))
	for name := range r.handlers {
		names = append(names, name)
	}
	sort.Strings(names)
	return iterator.FromSlice(names), nil
}

// requireCmd asks LuaLS to require another module of the project in the
// current file. LuaLS asks which module name to require it by when
// several resolve, and inserts the line.
type requireCmd struct {
	cfg luaActionConfig
}

var _ textapi.CommandHandler = (*requireCmd)(nil)

func (c *requireCmd) HandleCommand(ctx context.Context, cmd textapi.Command) error {
	if cmd.Resource == nil {
		return errNoFile
	}
	if len(cmd.Args) > 1 {
		return fmt.Errorf("usage: %s require [<module>]", luaCommandName)
	}
	root := c.cfg.ws.projectRoot(cmd.URI)
	var target string
	if len(cmd.Args) == 1 {
		var ok bool
		if target, ok = moduleFile(c.cfg.ws.fs, root.Dir, cmd.Args[0]); !ok {
			return fmt.Errorf("no module %s in %s", cmd.Args[0], root.Dir)
		}
	} else {
		var err error
		if target, err = c.pick(ctx, root.Dir, cmd.URI.Path()); err != nil || target == "" {
			return err
		}
	}
	rel, err := filepath.Rel(root.Dir, target)
	if err != nil {
		return err
	}
	module := moduleName(rel)
	name := module[strings.LastIndex(module, ".")+1:]
	targetURI, err := c.cfg.ws.fs.URI(target)
	if err != nil {
		return err
	}
	_, err = c.cfg.luals.command(ctx, root, "lua.autoRequire", map[string]string{
		"uri":    lspcmd.URIToLSP(cmd.URI),
		"target": lspcmd.URIToLSP(targetURI),
		"name":   name,
	})
	return err
}

// pick offers the project's other Lua files by module name and returns
// the chosen one, or "" when the picker is dismissed.
func (c *requireCmd) pick(ctx context.Context, rootDir, current string) (string, error) {
	type candidate struct{ module, path string }
	var candidates []candidate
	for _, rel := range luaFiles(c.cfg.ws.fs, rootDir) {
		if path := filepath.Join(rootDir, rel); path != current {
			candidates = append(candidates, candidate{moduleName(rel), path})
		}
	}
	if len(candidates) == 0 {
		_, _ = c.cfg.notify.Notify(browserapi.LevelInfo, "No other Lua files in %s", rootDir)
		return "", nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].module < candidates[j].module })
	labels := make([]string, len(candidates))
	for i, cand := range candidates {
		labels[i] = cand.module
	}
	ch := make(chan int, 1)
	if _, err := c.cfg.wm.Floating(newListPicker(labels, ch), browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	}); err != nil {
		return "", fmt.Errorf("show modules: %w", err)
	}
	select {
	case idx := <-ch:
		if idx < 0 || idx >= len(candidates) {
			return "", nil
		}
		return candidates[idx].path, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *requireCmd) Complete(context.Context, string, []string) (iterator.Iterator[string], error) {
	return iterator.Empty[string](), nil
}

// moduleName is the require name of the Lua file at rel, a path relative
// to its project root: an init.lua names its directory, and a Neovim
// plugin's lua/ directory is on the runtime path rather than part of the
// name.
func moduleName(rel string) string {
	parts := strings.Split(filepath.ToSlash(strings.TrimSuffix(rel, ".lua")), "/")
	if len(parts) > 1 && parts[len(parts)-1] == "init" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 1 && parts[0] == "lua" {
		parts = parts[1:]
	}
	return strings.Join(parts, ".")
}

// moduleFile finds the file that module names under rootDir, the
// inverse of moduleName.
func moduleFile(fs workspaceapi.FileSystem, rootDir, module string) (string, bool) {
	rel := filepath.FromSlash(strings.ReplaceAll(module, ".", "/"))
	for _, c := range []string{
		rel + ".lua",
		filepath.Join(rel, "init.lua"),
		filepath.Join("lua", rel+".lua"),
		filepath.Join("lua", rel, "init.lua"),
	} {
		if p := filepath.Join(rootDir, c); isFile(fs, p) {
			return p, true
		}
	}
	return "", false
}

// openLuarcCmd opens the .luarc.json that configures the current file:
// the nearest one between the file and its project root.
type openLuarcCmd struct {
	cfg luaActionConfig
}

var _ textapi.CommandHandler = (*openLuarcCmd)(nil)

func (c *openLuarcCmd) HandleCommand(ctx context.Context, cmd textapi.Command) error {
	if cmd.Resource == nil {
		return errNoFile
	}
	win, err := c.cfg.wm.Focus()
	if err != nil {
		return err
	}
	fs := c.cfg.ws.fs
	root := c.cfg.ws.projectRoot(cmd.URI)
	path := ""
	for dir := filepath.Dir(cmd.URI.Path()); path == "" && insideDir(root.Dir, dir); dir = filepath.Dir(dir) {
		for _, name := range []string{".luarc.jsonc", ".luarc.json"} {
			if p := filepath.Join(dir, name); isFile(fs, p) {
				path = p
				break
			}
		}
		if dir == root.Dir {
			break
		}
	}
	if path == "" {
		path = filepath.Join(root.Dir, ".luarc.json")
		if err := createFile(fs, path, "{}\n"); err != nil {
			return err
		}
		_, _ = c.cfg.notify.Notify(browserapi.LevelInfo, "Created %s", path)
	}
	return openLocation(c.cfg.editor, c.cfg.wm, c.cfg.opener, win, cmd.URI,
		semanticapi.Location{URI: "file://" + path})
}

func (c *openLuarcCmd) Complete(context.Context, string, []string) (iterator.Iterator[string], error) {
	return iterator.Empty[string](), nil
}

// debugSnippetCmd inserts, above the cursor line, the lines that start
// lua-debug in a host program and wait for `debugger attach lua`.
type debugSnippetCmd struct {
	cfg luaActionConfig
}

var _ textapi.CommandHandler = (*debugSnippetCmd)(nil)

func (c *debugSnippetCmd) HandleCommand(ctx context.Context, cmd textapi.Command) error {
	if cmd.Resource == nil {
		return errNoFile
	}
	script := filepath.Join(c.cfg.debugDir, "script", "debugger.lua")
	if c.cfg.debugDir == "" || !isFile(c.cfg.ws.fs, script) {
		return errors.New("lua-debug is not installed; install the lua package")
	}
	snippet := fmt.Sprintf("local dbg = dofile(%q)\ndbg:start(%q):event(\"wait\")\n", script, luaDefaultAttachAddr)
	at := term.Coordinates{Y: cmd.Cursor.Content.Y}
	_, _, _, err := c.cfg.editor.CellEditor(cmd.Resource).Edit(ctx, at, at, snippet)
	return err
}

func (c *debugSnippetCmd) Complete(context.Context, string, []string) (iterator.Iterator[string], error) {
	return iterator.Empty[string](), nil
}

// createFile writes content to a new file at path, failing if one
// exists.
func createFile(fs workspaceapi.FileSystem, path, content string) error {
	f, err := fs.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := f.Write([]byte(content)); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	return f.Close()
}

// openLocation opens the file at loc in win and moves the cursor to the
// start of loc's range. win must be captured before any floating window
// opens, since a float holds the focus while it is up. base is any URI
// of the workspace, used to rebase the server's file:// location onto
// the workspace scheme.
func openLocation(
	editor textapi.Editor, wm browserapi.WindowManager,
	opener browserapi.ResourceOpener, win browserapi.Window,
	base workspaceapi.URI, loc semanticapi.Location,
) error {
	uri, err := lspcmd.LspToURI(base, loc.URI)
	if err != nil {
		return err
	}
	h, err := opener.Open(uri)
	if err != nil {
		return fmt.Errorf("open %s: %w", uri.Name(), err)
	}
	// The window content must be the opener's handler: the browser
	// recognizes only its own tokens.
	if err := wm.SetWindowContent(win, h); err != nil && !errors.Is(err, browserapi.ErrTabNotFree) {
		return err
	}
	eh, err := editor.Editor(uri)
	if err != nil {
		return err
	}
	target := lspcmd.PosToCoord(loc.Range.Start)
	if err := editor.SetCursor(eh, target); err != nil {
		if cur, curErr := editor.Cursor(eh); curErr == nil && cur == target {
			return nil
		}
		return err
	}
	return nil
}
