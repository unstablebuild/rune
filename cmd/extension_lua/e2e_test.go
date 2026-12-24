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

//go:build e2e

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/pkgapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/extension/langext/langexttest"
	"unstable.build/rune/internal/ide/idelsp"
)

// lualsShim is the lua package's bin/lua-language-server: it runs the
// release under libexec/luals with LuaLS's generated meta and logs
// redirected to where the extension asks.
const lualsShim = `#!/bin/sh
dir=$(cd "$(dirname "$0")" && pwd)
if [ -n "$RUNE_LUALS_LOGPATH" ]; then set -- --logpath="$RUNE_LUALS_LOGPATH" "$@"; fi
if [ -n "$RUNE_LUALS_METAPATH" ]; then set -- --metapath="$RUNE_LUALS_METAPATH" "$@"; fi
exec "$dir/../libexec/luals/bin/lua-language-server" "$@"
`

// packagedLuaLS lays out a LuaLS release found on the host the way the
// lua package does, a bin shim over libexec/luals, and returns the shim,
// or skips when no release is installed.
func packagedLuaLS(t *testing.T) string {
	t.Helper()
	var candidates []string
	if bin, err := exec.LookPath("lua-language-server"); err == nil {
		candidates = append(candidates, bin)
	}
	home := os.Getenv("HOME")
	candidates = append(candidates,
		filepath.Join(home, ".rune", "lib", "lua", "bin", "lua-language-server"),
		filepath.Join(home, ".rune", "bin", "lua-language-server"))
	for _, bin := range candidates {
		real, err := filepath.EvalSymlinks(bin)
		if err != nil {
			continue
		}
		dir := filepath.Dir(filepath.Dir(real))
		if _, err := os.Stat(filepath.Join(dir, "libexec", "luals", "meta", "3rd")); err == nil {
			return real
		}
		if _, err := os.Stat(filepath.Join(dir, "meta", "3rd")); err != nil {
			continue
		}
		pkg := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(pkg, "bin"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(pkg, "libexec"), 0o755))
		require.NoError(t, os.Symlink(dir, filepath.Join(pkg, "libexec", "luals")))
		shim := filepath.Join(pkg, "bin", "lua-language-server")
		require.NoError(t, os.WriteFile(shim, []byte(lualsShim), 0o755))
		return shim
	}
	t.Skip("lua-language-server not found, skipping e2e test")
	return ""
}

func requireTool(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s not on PATH", name)
	}
}

// copyFixture copies each testdata/<fixture> into dir/<fixture>.
func copyFixtures(t *testing.T, dir string, fixtures ...string) {
	t.Helper()
	for _, fixture := range fixtures {
		src := filepath.Join("testdata", fixture)
		require.NoError(t, filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(src, path)
			if err != nil {
				return err
			}
			dst := filepath.Join(dir, fixture, rel)
			if d.IsDir() {
				return os.MkdirAll(dst, 0o755)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(dst, data, 0o644)
		}))
	}
}

// luaE2E is the extension brought up the way Rune runs it: the editor's
// events reach both the extension and the idelsp.Manager it initializes
// servers through, and the Manager runs the real LuaLS.
type luaE2E struct {
	dir     string
	dataDir string
	mgr     *idelsp.Manager
	inits   *initRecorder
	cb      *luaCallback
	editor  *fakeEditor
	notify  *fakeNotifications
	console textapi.REPLHandler
	prompt  textapi.CommandHandler
}

// initRecorder hands every call to the Manager and records the roots
// the extension asks it to start a server for.
type initRecorder struct {
	*idelsp.Manager
	mu    sync.Mutex
	roots []string
}

func (r *initRecorder) Initialize(
	ctx context.Context, p semanticapi.InitializeParams,
) (semanticapi.InitializeResult, error) {
	res, err := r.Manager.Initialize(ctx, p)
	r.mu.Lock()
	r.roots = append(r.roots, p.RootURI)
	r.mu.Unlock()
	return res, err
}

func (r *initRecorder) rootURIs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.roots)
}

func startLuaExtension(t *testing.T, dir, server string) *luaE2E {
	t.Helper()
	uri, err := workspaceapi.ParseURI("file://" + dir)
	require.NoError(t, err)
	scheme := &localScheme{root: dir, procs: map[workspaceapi.Pid]*os.Process{}, next: 1}
	env := &luaE2E{
		dir: dir, dataDir: t.TempDir(), cb: &luaCallback{}, editor: &fakeEditor{},
		notify: &fakeNotifications{},
	}
	env.mgr = idelsp.New(uri, scheme, scheme, stubPkgManager{}, nil, nil, idelsp.Config{
		Callback:           env.cb,
		MaxRetries:         1,
		NoInitializeServer: true,
		InitializeTimeout:  30 * time.Second,
	})
	t.Cleanup(func() { _ = env.mgr.Close() })
	require.NoError(t, env.editor.SubscribeEvents(nil, env.mgr))
	env.inits = &initRecorder{Manager: env.mgr}

	require.NoError(t, (&luaExtension{}).extendWorkspaceWith(t.Context(), luaDeps{
		fs: scheme, exec: scheme, notify: env.notify, lsp: env.inits, editor: env.editor,
		wm: &fakeWM{}, opener: &recordingOpener{},
		inst:    &langexttest.Installer{Err: pkgapi.ErrNotInstalled},
		cfg:     stubConfig{strings: map[string]string{"lsp_path": server}},
		dataDir: env.dataDir,
		registerREPL: func(_ textapi.CommandManual, h textapi.REPLHandler) error {
			env.console = h
			return nil
		},
		registerCommand: func(_ textapi.CommandManual, h textapi.CommandHandler) error {
			env.prompt = h
			return nil
		},
	}))
	return env
}

func (env *luaE2E) runConsole(t *testing.T, args ...string) (string, error) {
	t.Helper()
	it, err := env.console.HandleCommand(t.Context(),
		repl.Command{Name: luaCommandName, Args: args}, repl.NopProgressWriter())
	if err != nil {
		return "", err
	}
	return renderText(t, it), nil
}

// waitForRoot waits until a server was initialized for dir.
func (env *luaE2E) waitForRoot(t *testing.T, dir string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return slices.Contains(env.inits.rootURIs(), "file://"+dir)
	}, 30*time.Second, 50*time.Millisecond, "no server for %s; roots: %v", dir, env.inits.rootURIs())
}

// hasDiagnostic reports whether the latest diagnostics of path carry
// code.
func (env *luaE2E) hasDiagnostic(path, code string) bool {
	return slices.ContainsFunc(env.cb.diagnosticsFor("file://"+path), func(d semanticapi.Diagnostic) bool {
		return strings.Contains(string(d.Code), code)
	})
}

func TestE2ELua(t *testing.T) {
	server := packagedLuaLS(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	copyFixtures(t, dir, "project", "nvim-plugin", "loose")
	project := filepath.Join(dir, "project")
	env := startLuaExtension(t, dir, server)

	main := filepath.Join(project, "main.lua")
	game := filepath.Join(project, "game.lua")
	env.editor.open(t, main)
	env.editor.open(t, game)
	env.editor.focus(t, main)
	env.waitForRoot(t, project)
	// LuaLS answers lua.autoRequire with nothing until it has loaded the
	// file; its syntax tree waits for that.
	_, err = env.runConsole(t, "syntax-tree", "project/main.lua")
	require.NoError(t, err)

	t.Run("the server keeps its meta out of its install", func(t *testing.T) {
		require.Eventually(t, func() bool {
			entries, err := os.ReadDir(filepath.Join(env.dataDir, "luals", "meta"))
			return err == nil && len(entries) > 0
		}, 30*time.Second, 100*time.Millisecond)
	})

	t.Run("require inserts a require", func(t *testing.T) {
		require.NoError(t, env.prompt.HandleCommand(t.Context(), promptCmd(t, main, "require", "lib.strings")))
		// LuaLS sends the edit after answering the command.
		require.Eventually(t, func() bool { return len(env.cb.insertedInto("file://"+main)) > 0 },
			10*time.Second, 20*time.Millisecond)
		assert.Regexp(t, `local strings = require\("(lib\.)?strings"\)`,
			strings.Join(env.cb.insertedInto("file://"+main), ""))
	})

	t.Run("runtime luajit writes .luarc.json", func(t *testing.T) {
		out, err := env.runConsole(t, "runtime", "luajit")
		require.NoError(t, err)
		assert.Contains(t, out, "now targets LuaJIT")
		require.Eventually(t, func() bool {
			data, err := os.ReadFile(filepath.Join(project, ".luarc.json"))
			return err == nil && strings.Contains(string(data), "LuaJIT")
		}, 10*time.Second, 50*time.Millisecond)
		out, err = env.runConsole(t, "runtime")
		require.NoError(t, err)
		assert.Contains(t, out, "targets LuaJIT")
	})

	t.Run("host love2d defines love", func(t *testing.T) {
		require.Eventually(t, func() bool { return env.hasDiagnostic(game, "undefined-global") },
			30*time.Second, 100*time.Millisecond, "love must start undefined")
		out, err := env.runConsole(t, "host")
		require.NoError(t, err)
		assert.Contains(t, out, "love2d")
		_, err = env.runConsole(t, "host", "love2d")
		require.NoError(t, err)
		require.Eventually(t, func() bool { return !env.hasDiagnostic(game, "undefined-global") },
			30*time.Second, 100*time.Millisecond, "love2d must define love")
		out, err = env.runConsole(t, "status")
		require.NoError(t, err)
		assert.Contains(t, out, "love2d")
	})

	t.Run("globals and library edit .luarc.json", func(t *testing.T) {
		_, err := env.runConsole(t, "globals", "add", "game_state")
		require.NoError(t, err)
		out, err := env.runConsole(t, "globals")
		require.NoError(t, err)
		assert.Contains(t, out, "game_state")
		_, err = env.runConsole(t, "globals", "remove", "game_state")
		require.NoError(t, err)
		out, err = env.runConsole(t, "globals")
		require.NoError(t, err)
		assert.NotContains(t, out, "game_state")

		_, err = env.runConsole(t, "library", "add", "./types")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			data, err := os.ReadFile(filepath.Join(project, ".luarc.json"))
			return err == nil && strings.Contains(string(data), `"types"`)
		}, 10*time.Second, 50*time.Millisecond)
	})

	t.Run("check reports the seeded warning", func(t *testing.T) {
		out, err := env.runConsole(t, "check")
		require.NoError(t, err)
		assert.Contains(t, out, "warn.lua:1:7")
		assert.Contains(t, out, "undefined_thing")
	})

	t.Run("syntax-tree renders the focused file", func(t *testing.T) {
		out, err := env.runConsole(t, "syntax-tree")
		require.NoError(t, err)
		assert.Contains(t, out, "main@[")
		assert.Contains(t, out, "local@[")
	})

	t.Run("fmt formats with StyLua", func(t *testing.T) {
		requireTool(t, "stylua")
		_, err := env.runConsole(t, "fmt", "ugly.lua")
		require.NoError(t, err)
		data, err := os.ReadFile(filepath.Join(project, "ugly.lua"))
		require.NoError(t, err)
		assert.Equal(t, "local t = { 1, 2, 3 }\nreturn t\n", string(data))
	})

	t.Run("lint reports the seeded selene finding", func(t *testing.T) {
		requireTool(t, "selene")
		out, err := env.runConsole(t, "lint", "unused.lua")
		if err != nil {
			out = err.Error()
		}
		assert.Contains(t, out, "unused_variable")
	})

	t.Run("run uses an interpreter for the project's runtime", func(t *testing.T) {
		requireTool(t, "luajit")
		out, err := env.runConsole(t, "run", "project/main.lua")
		require.NoError(t, err)
		assert.Contains(t, out, "3")
	})

	t.Run("a loose file is served from the workspace root", func(t *testing.T) {
		env.editor.open(t, filepath.Join(dir, "loose", "script.lua"))
		env.waitForRoot(t, dir)
	})

	t.Run("a nested project gets its own server", func(t *testing.T) {
		plugin := filepath.Join(dir, "nvim-plugin")
		init := filepath.Join(plugin, "lua", "myplugin", "init.lua")
		env.editor.open(t, init)
		env.waitForRoot(t, plugin)
		// The workspace root's server took the file until the plugin's
		// came up; once the plugin's has loaded it, every later
		// diagnostic is its.
		_, err := env.runConsole(t, "syntax-tree", "nvim-plugin/lua/myplugin/init.lua")
		require.NoError(t, err)

		requireTool(t, "nvim")
		require.Eventually(t, func() bool { return env.hasDiagnostic(init, "undefined-global") },
			30*time.Second, 100*time.Millisecond, "vim must start undefined")
		env.editor.focus(t, init)
		_, err = env.runConsole(t, "host", "nvim")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			data, err := os.ReadFile(filepath.Join(plugin, ".luarc.json"))
			return err == nil && strings.Contains(string(data), "VIMRUNTIME")
		}, 10*time.Second, 50*time.Millisecond)
		require.Eventually(t, func() bool { return !env.hasDiagnostic(init, "undefined-global") },
			30*time.Second, 100*time.Millisecond, "the Neovim runtime must define vim")
	})
}

// luaCallback implements idelsp.Callback: it records published
// diagnostics and applied edits, and answers every message request with
// its first action, as a user accepting LuaLS's suggestion would.
type luaCallback struct {
	mu          sync.Mutex
	diagnostics map[string][]semanticapi.Diagnostic
	edits       []semanticapi.WorkspaceEdit
}

func (c *luaCallback) diagnosticsFor(uri string) []semanticapi.Diagnostic {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.diagnostics[uri]
}

// insertedInto returns the text of every applied edit to uri.
func (c *luaCallback) insertedInto(uri string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, e := range c.edits {
		for u, edits := range e.Changes {
			if u == uri {
				for _, te := range edits {
					out = append(out, te.NewText)
				}
			}
		}
		for _, dc := range e.DocumentChanges {
			if te := dc.TextDocumentEdit; te != nil && te.TextDocument.URI == uri {
				for _, edit := range te.Edits {
					out = append(out, edit.NewText)
				}
			}
		}
	}
	return out
}

func (c *luaCallback) PublishDiagnostics(_ context.Context, p semanticapi.PublishDiagnosticsParams) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.diagnostics == nil {
		c.diagnostics = map[string][]semanticapi.Diagnostic{}
	}
	c.diagnostics[p.URI] = p.Diagnostics
	return nil
}

func (c *luaCallback) ShowMessage(context.Context, semanticapi.ShowMessageParams) error { return nil }
func (c *luaCallback) LogMessage(context.Context, semanticapi.LogMessageParams) error   { return nil }
func (c *luaCallback) Progress(context.Context, semanticapi.ProgressParams) error       { return nil }
func (c *luaCallback) LogTrace(context.Context, semanticapi.LogTraceParams) error       { return nil }
func (c *luaCallback) ShowDocument(
	context.Context, semanticapi.ShowDocumentParams,
) (semanticapi.ShowDocumentResult, error) {
	return semanticapi.ShowDocumentResult{Success: true}, nil
}
func (c *luaCallback) ShowMessageRequest(
	_ context.Context, p semanticapi.ShowMessageRequestParams,
) (*semanticapi.MessageActionItem, error) {
	if len(p.Actions) == 0 {
		return nil, nil
	}
	return &p.Actions[0], nil
}
func (c *luaCallback) WorkDoneProgressCreate(
	context.Context, semanticapi.WorkDoneProgressCreateParams,
) error {
	return nil
}
func (c *luaCallback) ApplyEdit(
	_ context.Context, p semanticapi.ApplyWorkspaceEditParams,
) (semanticapi.ApplyWorkspaceEditResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.edits = append(c.edits, p.Edit)
	return semanticapi.ApplyWorkspaceEditResult{Applied: true}, nil
}
func (c *luaCallback) WorkspaceFolders(context.Context) ([]semanticapi.WorkspaceFolder, error) {
	return nil, nil
}
func (c *luaCallback) Configuration(
	_ context.Context, params semanticapi.ConfigurationParams,
) ([]json.RawMessage, error) {
	result := make([]json.RawMessage, len(params.Items))
	for i := range result {
		result[i] = json.RawMessage(`null`)
	}
	return result, nil
}
func (c *luaCallback) RegisterCapability(context.Context, semanticapi.RegistrationParams) error {
	return nil
}
func (c *luaCallback) UnregisterCapability(context.Context, semanticapi.UnregistrationParams) error {
	return nil
}
func (c *luaCallback) CodeLensRefresh(context.Context) error                { return nil }
func (c *luaCallback) SemanticTokensRefresh(context.Context) error          { return nil }
func (c *luaCallback) InlayHintRefresh(context.Context) error               { return nil }
func (c *luaCallback) DiagnosticRefresh(context.Context) error              { return nil }
func (c *luaCallback) FileDidChange(string, int32, bool, bool)              {}
func (c *luaCallback) InvalidateAllPending()                                {}
func (c *luaCallback) WaitFileProcessed(context.Context, string) error      { return nil }
func (c *luaCallback) PublishedDiagnostics(string) []semanticapi.Diagnostic { return nil }
func (c *luaCallback) HandleNotification(context.Context, string, json.RawMessage) error {
	return nil
}

// localScheme implements schemeapi.FileSystem and schemeapi.Executor
// over the local OS, rooted at a directory so relative paths resolve
// into the test workspace. Like Rune's, it adds a command's Env to the
// process environment and resolves names on PATH.
type localScheme struct {
	root  string
	mu    sync.Mutex
	procs map[workspaceapi.Pid]*os.Process
	next  workspaceapi.Pid
}

func (s *localScheme) resolve(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(s.root, path)
}

func (s *localScheme) URI(path string) (workspaceapi.URI, error) {
	return workspaceapi.ParseURI("file://" + s.resolve(path))
}
func (s *localScheme) Create(name string) (workspaceapi.File, error) {
	return os.Create(s.resolve(name))
}
func (s *localScheme) Open(name string) (workspaceapi.File, error) { return os.Open(s.resolve(name)) }
func (s *localScheme) OpenFile(name string, flag int, perm os.FileMode) (workspaceapi.File, error) {
	return os.OpenFile(s.resolve(name), flag, perm)
}
func (s *localScheme) Stat(name string) (os.FileInfo, error)  { return os.Stat(s.resolve(name)) }
func (s *localScheme) Lstat(name string) (os.FileInfo, error) { return os.Lstat(s.resolve(name)) }
func (s *localScheme) Rename(o, n string) error               { return os.Rename(s.resolve(o), s.resolve(n)) }
func (s *localScheme) Remove(name string) error               { return os.Remove(s.resolve(name)) }
func (s *localScheme) Join(elem ...string) string             { return filepath.Join(elem...) }
func (s *localScheme) TempFile(dir, prefix string) (workspaceapi.File, error) {
	return os.CreateTemp(s.resolve(dir), prefix)
}
func (s *localScheme) Symlink(o, n string) error            { return os.Symlink(s.resolve(o), s.resolve(n)) }
func (s *localScheme) Readlink(link string) (string, error) { return os.Readlink(s.resolve(link)) }
func (s *localScheme) ReadDir(path string) ([]os.DirEntry, error) {
	return os.ReadDir(s.resolve(path))
}
func (s *localScheme) MkdirAll(name string, perm os.FileMode) error {
	return os.MkdirAll(s.resolve(name), perm)
}

func (s *localScheme) Start(ctx context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	return s.StartCommand(ctx, cmd)
}

func (s *localScheme) StartCommand(ctx context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	c := exec.CommandContext(ctx, cmd.Path, cmd.Args...)
	c.Dir = cmd.Dir
	c.Env = append(os.Environ(), cmd.Env...)
	c.Stdin, c.Stdout, c.Stderr = cmd.Stdin, cmd.Stdout, cmd.Stderr
	if err := c.Start(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	pid := s.next
	s.next++
	s.procs[pid] = c.Process
	s.mu.Unlock()
	if cmd.Watcher != nil {
		ch := cmd.Watcher.WatchProcess()
		go debug.CapturePanicReport(func() { ch <- c.Wait() })
	}
	return pid, nil
}

func (s *localScheme) Signal(pid workspaceapi.Pid, sig syscall.Signal) error {
	s.mu.Lock()
	proc, ok := s.procs[pid]
	s.mu.Unlock()
	if !ok {
		return os.ErrProcessDone
	}
	return proc.Signal(sig)
}

func (*localScheme) LookPath(_ context.Context, name, _ string) (string, error) {
	return exec.LookPath(name)
}

func (s *localScheme) Close() error { return nil }

// stubPkgManager resolves no package files: the extension hands the
// Manager an absolute server path.
type stubPkgManager struct{}

func (stubPkgManager) LibDir(context.Context, string) (iterator.Iterator[string], error) {
	return iterator.FromSlice([]string(nil)), nil
}
