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

package debugshell

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/ide/idedebug"
	"unstable.build/rune/internal/ide/syntax/grammarfixture"
	"unstable.build/rune/internal/ide/syntax/treesitter"
	"unstable.build/rune/internal/text/texttest"
	"unstable.build/rune/internal/workspace"
)

// luaDefaultAttachAddr is the address the lua package's attach template
// and `lua debug-snippet` agree on; tests substitute a free port.
const luaDefaultAttachAddr = "127.0.0.1:4278"

// luaAdapterConfig mirrors the lua language package's config.yaml: the
// adapter listens on the port the manager binds and spawns the bundled
// interpreter for launches. luaArch selects the bundled runtime built
// for the host, since lua-debug otherwise assumes x86_64. Attach makes
// the adapter connect to a debuggee that listens on attachAddr, and
// stopOnEntry is off because lua-debug defaults it on, which would stop
// inside its own debugger.lua.
func luaAdapterConfig(luaDebugBin, attachAddr string) idedebug.AdapterConfig {
	return idedebug.AdapterConfig{
		Command:   []string{luaDebugBin, "{port}"},
		AdapterID: "lua",
		LaunchArgs: map[string]string{
			"request":    "launch",
			"type":       "lua",
			"console":    "internalConsole",
			"luaVersion": "lua54",
			"luaArch":    luaArch(),
		},
		AttachArgs: map[string]string{
			"request":     "attach",
			"type":        "lua",
			"address":     attachAddr,
			"client":      "true",
			"stopOnEntry": "false",
		},
	}
}

func luaArch() string {
	if runtime.GOARCH == "arm64" {
		return "arm64"
	}
	return "x86_64"
}

// luaRuntimePlatform is lua-debug's name for the host's bundled runtime
// directory under runtime/.
func luaRuntimePlatform(t *testing.T) string {
	t.Helper()
	goos := map[string]string{"darwin": "darwin", "linux": "linux"}[runtime.GOOS]
	arch := map[string]string{"arm64": "arm64", "amd64": "x64"}[runtime.GOARCH]
	if goos == "" || arch == "" {
		t.Skipf("lua-debug ships no runtime for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return goos + "-" + arch
}

// findLuaDebug returns the lua-debug adapter binary from $LUA_DEBUG or
// the lua package's install location, skipping the test when neither
// exists.
func findLuaDebug(t *testing.T) string {
	t.Helper()
	for _, p := range []string{
		os.Getenv("LUA_DEBUG"),
		filepath.Join(os.Getenv("HOME"), ".rune", "lib", "lua",
			"libexec", "lua-debug", "bin", "lua-debug"),
	} {
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	t.Skip("lua-debug not found, skipping lua debugger e2e test")
	return ""
}

// luaDebugDir is the lua-debug extension root holding bin/, script/ and
// runtime/.
func luaDebugDir(bin string) string {
	return filepath.Dir(filepath.Dir(bin))
}

type luaPkgManager struct {
	grammar []string
}

func (p *luaPkgManager) LibDir(
	_ context.Context, langID string,
) (iterator.Iterator[string], error) {
	if langID != "lua" {
		return iterator.FromSlice[string](nil), nil
	}
	return iterator.FromSlice(p.grammar), nil
}

// newLuaE2EHarness wires the committed Lua tree-sitter grammar so the
// parser-driven breakpoint and variables features run as they do for
// the other languages.
func newLuaE2EHarness(t *testing.T, dir string, adapter idedebug.AdapterConfig) *e2eHarness {
	t.Helper()
	scheme := newLocalScheme()
	uri, err := workspaceapi.ParseURI("file://" + dir)
	require.NoError(t, err)

	wd, err := os.Getwd()
	require.NoError(t, err)
	grammar := grammarfixture.LibDir(t,
		filepath.Join(wd, "..", "..", "..", "syntax", "syntaxtest", "lua"))
	pkg := &luaPkgManager{grammar: grammar}
	dapCfg := idedebug.Config{
		MaxRetries:        1,
		InitializeTimeout: 15 * time.Second,
		Adapters:          map[string]idedebug.AdapterConfig{"lua": adapter},
	}
	mgr := idedebug.New(uri, scheme, pkg, dapCfg)

	br := newFakeBrowser()
	tile := &fakeWindow{id: 1, content: &texttest.TestEditorHandler{}}
	shellW := &fakeWindow{id: 2, content: newFakeShellHandler()}
	br.windows = []*fakeWindow{tile, shellW}
	ed := newFakeTextapiEditor()
	mainBytes, err := os.ReadFile(filepath.Join(dir, "main.lua"))
	require.NoError(t, err)
	ed.cellView = &fakeCellView{cells: cellsFromString(string(mainBytes))}

	fs, err := workspace.NewFileScheme(
		context.Background(), config.NopConfig(), uri,
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fs.Close() })
	parser := treesitter.NewParser(fs, pkg, uri)
	h := New(mgr, br, ed, parser, fs, Config{
		WorkspaceURI: uri,
		Debugger:     dapCfg,
		ScheduleNextTick: func(fn func()) bool {
			fn()
			return true
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	hh := &e2eHarness{
		t:      t,
		ctx:    ctx,
		cancel: cancel,
		scheme: scheme,
		mgr:    mgr,
		h:      h,
		br:     br,
		ed:     ed,
	}
	hh.cond = sync.NewCond(&hh.mu)
	h.WithNotify(hh.notify)
	return hh
}

// setupBuggyLua copies testdata/buggy_lua to a fresh temp directory and
// returns its real path, so the adapter's reported source path matches
// the breakpoints.
func setupBuggyLua(t *testing.T) string {
	t.Helper()
	tmp, err := os.MkdirTemp("", "debugshell-lua-e2e-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	data, err := os.ReadFile(filepath.Join("testdata", "buggy_lua", "main.lua"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(tmp, "main.lua"), data, 0o644))
	return tmp
}

// luaLine returns the 1-based line of the first line in path whose
// trimmed content equals literal.
func luaLine(t *testing.T, path, literal string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	for i, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) == literal {
			return i + 1
		}
	}
	require.Failf(t, "literal not found", "path=%s literal=%q", path, literal)
	return 0
}

// luaFunctionLineRange returns the 0-based [start, end] line range of
// the named top-level local function in path.
func luaFunctionLineRange(t *testing.T, path, name string) (int, int) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(string(data), "\n")
	start := -1
	for i, line := range lines {
		if start < 0 && strings.HasPrefix(line, "local function "+name+"(") {
			start = i
		}
		if start >= 0 && line == "end" {
			return start, i
		}
	}
	require.Fail(t, "function not found", "could not locate %q in %s", name, path)
	return 0, 0
}

// luaVariables returns the stopped frame's parameters and locals by
// name. lua-debug marks the global and standard-library scopes
// expensive.
func (h *e2eHarness) luaVariables(t *testing.T, frameID int) map[string]string {
	t.Helper()
	sid := h.sessionID(t)
	scopes, err := h.mgr.Scopes(h.ctx, sid, &dap.ScopesArguments{FrameId: frameID})
	require.NoError(t, err)
	vars := map[string]string{}
	for _, s := range scopes {
		if s.Expensive {
			continue
		}
		vs, err := h.mgr.Variables(h.ctx, sid,
			&dap.VariablesArguments{VariablesReference: s.VariablesReference})
		require.NoError(t, err)
		for _, v := range vs {
			vars[v.Name] = v.Value
		}
	}
	return vars
}

// waitSessionClosed waits for the session to end. lua-debug exits with
// its debuggee without sending exited or terminated events, so the end
// is observed as the adapter closing the session.
func (h *e2eHarness) waitSessionClosed(t *testing.T, timeout time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool {
		h.h.mu.Lock()
		defer h.h.mu.Unlock()
		return h.h.sessionID == ""
	}, timeout, 50*time.Millisecond, "debug session did not end")
}

func TestE2E_Lua_Launch(t *testing.T) {
	t.Parallel()
	luaDebugBin := findLuaDebug(t)
	tmpDir := setupBuggyLua(t)
	mainPath := filepath.Join(tmpDir, "main.lua")

	h := newLuaE2EHarness(t, tmpDir, luaAdapterConfig(luaDebugBin, luaDefaultAttachAddr))
	defer h.close()
	ctx := h.ctx

	it, err := h.run(ctx, subInitialize, "lua")
	require.NoError(t, err)
	go h.drainIterator(it)

	_, err = h.run(ctx, subLaunch, mainPath)
	require.NoError(t, err)
	h.waitMilestone(t, "initialized", 15*time.Second)

	bpLine := luaLine(t, mainPath, "local total = 0")
	afterPrint := luaLine(t, mainPath, "return result")
	h.h.mu.Lock()
	h.h.breakpoints[mainPath] = []int{bpLine, afterPrint}
	h.h.mu.Unlock()
	_, err = h.run(ctx, subConfigured)
	require.NoError(t, err)
	h.waitMilestone(t, "stopped", 15*time.Second)

	threadID := h.firstThreadID(t)
	stack := h.stackTrace(t, threadID)
	require.NotEmpty(t, stack)
	assert.Equal(t, "sum_to", stack[0].Name)
	assert.Equal(t, bpLine, stack[0].Line)
	require.NotNil(t, stack[0].Source)
	assert.Equal(t, mainPath, stack[0].Source.Path)

	h.waitLocation(t, stoppedLocationID, 5*time.Second)
	stopLoc := h.findLocation(t, stoppedLocationID)
	assert.Equal(t, bpLine-1, stopLoc.From.Y,
		"stopped highlight must sit on the breakpoint line")
	assert.Contains(t, stopLoc.Message, "sum_to")

	// `other` reuses sum_to's local names, so a highlight there means
	// the lua grammar's scopes were not honored.
	h.waitLocation(t, variablesLocationID, 5*time.Second)
	varLoc := h.findLocation(t, variablesLocationID)
	assert.True(t, varLoc.To.X > varLoc.From.X,
		"expected variable name range, got %v..%v", varLoc.From, varLoc.To)
	assert.NotEmpty(t, varLoc.Message, "expected variable value as Message")
	assert.Equal(t, textapi.LocationPriorityCritical,
		h.locationPrio(t, variablesLocationID))
	otherStart, otherEnd := luaFunctionLineRange(t, mainPath, "other")
	for _, loc := range h.allLocations(t, variablesLocationID) {
		assert.False(t, loc.From.Y >= otherStart && loc.From.Y <= otherEnd,
			"variable highlight must not fall in other (line %d)", loc.From.Y+1)
	}

	assert.Equal(t, "5", h.luaVariables(t, stack[0].Id)["n"])

	ev, err := h.mgr.Evaluate(ctx, h.sessionID(t), &dap.EvaluateArguments{
		Expression: "n + 1",
		FrameId:    stack[0].Id,
		Context:    "repl",
	})
	require.NoError(t, err)
	assert.Equal(t, "6", ev.Result)
	evIt, err := h.run(ctx, subEvaluate, "n + 1")
	require.NoError(t, err)
	require.NotNil(t, evIt)
	defer evIt.Close()

	// Stepping over skips the blank line and stops on the loop header,
	// with `total` now bound.
	start := h.milestoneCount()
	_, err = h.run(ctx, subNext)
	require.NoError(t, err)
	h.waitMilestoneAfter(t, start, "stopped", 15*time.Second)
	stack = h.stackTrace(t, threadID)
	require.NotEmpty(t, stack)
	assert.Equal(t, luaLine(t, mainPath, "for i = 1, n + 1 do"), stack[0].Line)
	assert.Equal(t, "0", h.luaVariables(t, stack[0].Id)["total"])

	outPath := h.outputPath(t)
	require.NotEmpty(t, outPath, "output capture file path")
	start = h.milestoneCount()
	_, err = h.run(ctx, subContinue)
	require.NoError(t, err)
	h.waitMilestoneAfter(t, start, "stopped", 15*time.Second)
	stack = h.stackTrace(t, threadID)
	require.NotEmpty(t, stack)
	assert.Equal(t, "main", stack[0].Name)
	assert.Equal(t, afterPrint, stack[0].Line)
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(outPath)
		return err == nil && stdoutFromCapture(string(data)) == "Sum: 21\n"
	}, 5*time.Second, 50*time.Millisecond, "debuggee output was not captured")

	_, err = h.run(ctx, subContinue)
	require.NoError(t, err)
	h.waitSessionClosed(t, 15*time.Second)
}

func TestE2E_Lua_BreakpointAdjustment(t *testing.T) {
	t.Parallel()
	luaDebugBin := findLuaDebug(t)
	tmpDir := setupBuggyLua(t)
	mainPath := filepath.Join(tmpDir, "main.lua")

	h := newLuaE2EHarness(t, tmpDir, luaAdapterConfig(luaDebugBin, luaDefaultAttachAddr))
	defer h.close()
	ctx := h.ctx

	it, err := h.run(ctx, subInitialize, "lua")
	require.NoError(t, err)
	go h.drainIterator(it)

	// The blank line after `local total = 0` moves to the loop header.
	blank := luaLine(t, mainPath, "local total = 0") + 1
	hndl, err := h.runPromptOnHandler(ctx, mainPath,
		term.Coordinates{Y: blank - 1}, subSetBreakpoint)
	require.NoError(t, err)
	require.NotNil(t, hndl.LocationList)
	loc, ok := hndl.LocationList.Current()
	require.True(t, ok, "no breakpoint location installed")
	assert.Equal(t, blank, loc.From.Y,
		"breakpoint marker should sit on the next executable line")

	trailing := luaLine(t, mainPath,
		"-- trailing comment: a breakpoint target past the last statement")
	err = h.runPrompt(ctx, mainPath, term.Coordinates{Y: trailing - 1}, subSetBreakpoint)
	require.Error(t, err, "set-breakpoint past last statement must fail")
	assert.Contains(t, err.Error(), "no statement")
}

func TestE2E_Lua_Attach(t *testing.T) {
	t.Parallel()
	luaDebugBin := findLuaDebug(t)
	dir := luaDebugDir(luaDebugBin)
	interp := filepath.Join(dir, "runtime", luaRuntimePlatform(t), "lua54", "lua")
	if _, err := os.Stat(interp); err != nil {
		t.Skipf("bundled lua54 interpreter not found: %v", err)
	}
	tmpDir := setupBuggyLua(t)
	mainPath := filepath.Join(tmpDir, "main.lua")

	// There is a small window before the debuggee binds the reserved
	// port; the adapter keeps retrying the connection meanwhile.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	// This is the host-side snippet `lua debug-snippet` inserts, with
	// the reserved port in place of the default one.
	snippet := fmt.Sprintf(`dofile(%q):start(%q):event("wait")`,
		filepath.Join(dir, "script", "debugger.lua"), addr)
	cmd := exec.Command(interp, "-e", snippet, mainPath, "wait")
	cmd.Dir = tmpDir
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGKILL)
		_, _ = cmd.Process.Wait()
	})

	h := newLuaE2EHarness(t, tmpDir, luaAdapterConfig(luaDebugBin, addr))
	defer h.close()
	ctx := h.ctx

	it, err := h.run(ctx, subInitialize, "lua")
	require.NoError(t, err)
	go h.drainIterator(it)

	_, err = h.run(ctx, subAttach, mainPath)
	require.NoError(t, err)
	h.waitMilestone(t, "initialized", 30*time.Second)

	bpLine := luaLine(t, mainPath, "local total = 0")
	h.setBreakpoint(t, mainPath, bpLine)
	_, err = h.run(ctx, subConfigured)
	require.NoError(t, err)
	h.waitMilestone(t, "stopped", 30*time.Second)

	threadID := h.firstThreadID(t)
	stack := h.stackTrace(t, threadID)
	require.NotEmpty(t, stack)
	assert.Equal(t, "sum_to", stack[0].Name)
	assert.Equal(t, bpLine, stack[0].Line)
	require.NotNil(t, stack[0].Source)
	assert.Equal(t, mainPath, stack[0].Source.Path)
	assert.Equal(t, "5", h.luaVariables(t, stack[0].Id)["n"])

	_, _ = h.run(ctx, subTerminate)
}
