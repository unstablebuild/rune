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

package agentools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/debugapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/ide/idedebug"
	"unstable.build/rune/internal/workspace"
)

type delveHarness struct {
	*debuggerHarness
	mgr *idedebug.Manager
}

// newDelveHarness drives a real Delve through idedebug.Manager, as the
// IDE does, over a copy of testdata/debugger.
func newDelveHarness(t *testing.T) *delveHarness {
	t.Helper()
	dlv := lookupDlv(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not found, skipping debugger e2e test")
	}
	root := copyDebuggerFixture(t)
	uri, err := workspaceapi.ParseURI("file://" + root)
	require.NoError(t, err)
	scheme, err := workspace.NewFileScheme(context.Background(), config.NopConfig(), uri)
	require.NoError(t, err)
	t.Cleanup(func() { _ = scheme.Close() })

	mgr := idedebug.New(uri, scheme, nil, idedebug.Config{
		MaxRetries:        1,
		InitializeTimeout: 10 * time.Second,
		Adapters: map[string]idedebug.AdapterConfig{"go": {
			Command:    []string{dlv, "dap", "--listen={addr}"},
			AdapterID:  "dlv-dap",
			LaunchArgs: map[string]string{"mode": "debug", "outputMode": "remote"},
			AttachArgs: map[string]string{"mode": "local"},
		}},
	})
	t.Cleanup(func() { _ = mgr.Close() })

	d := NewDebugger(mgr, scheme, uri, []string{"go"}, "chat")
	t.Cleanup(d.Close)
	return &delveHarness{
		debuggerHarness: &debuggerHarness{t: t, root: root, d: d, ctx: context.Background()},
		mgr:             mgr,
	}
}

func lookupDlv(t *testing.T) string {
	t.Helper()
	if bin, err := exec.LookPath("dlv"); err == nil {
		return bin
	}
	home := os.Getenv("HOME")
	for _, p := range []string{filepath.Join(home, ".rune", "bin", "dlv"), filepath.Join(home, "go", "bin", "dlv")} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skip("dlv not found, skipping debugger e2e test")
	return ""
}

// copyDebuggerFixture copies testdata/debugger to a directory of its
// own, by its real path: on macOS the temporary directory is behind a
// symlink, and Delve matches breakpoints against the resolved path the
// compiler records.
func copyDebuggerFixture(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	entries, err := os.ReadDir("testdata/debugger")
	require.NoError(t, err)
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join("testdata/debugger", e.Name()))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, e.Name()), data, 0o644))
	}
	return root
}

// lineOf returns the 1-based line of file in the fixture that contains
// text.
func (h *delveHarness) lineOf(file, text string) string {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(h.root, file))
	require.NoError(h.t, err)
	for i, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, text) {
			return fmt.Sprintf("%s:%d", file, i+1)
		}
	}
	h.t.Fatalf("%q not in %s", text, file)
	return ""
}

func TestDebuggerDelveLaunch(t *testing.T) {
	h := newDelveHarness(t)
	loc := h.lineOf("sum.go", "total += i")
	h.ok("set-breakpoint", loc, "--if", "i == 6")

	got := h.okYield(60000, "launch", "go", "--", ".")
	assert.Contains(t, got, "state: stopped (breakpoint")
	assert.Contains(t, got, "at "+loc+"  main.Sum  [frame ")
	assert.Contains(t, got, "i int = 6")
	assert.Contains(t, got, "total int = 15")
	assert.Contains(t, got, "n int = 5")
	assert.Contains(t, got, "main.main  "+h.lineOf("main.go", "Sum(5)"))

	assert.True(t, strings.HasPrefix(h.ok("evaluate", "total"), "15"))
	assert.Contains(t, h.okYield(30000, "next"), "state: stopped (step)")

	got = h.okYield(30000, "continue")
	assert.Contains(t, got, "state: exited (code 0)")
	assert.Contains(t, got, "sum=21")
}

func TestDebuggerDelveTest(t *testing.T) {
	h := newDelveHarness(t)
	loc := h.lineOf("sum_test.go", "Sum(5); got != 15")
	h.ok("set-breakpoint", loc)

	got := h.okYield(60000, "launch", "go", "--set", "mode=test", "--", ".", "-test.run", "^TestSum$")
	assert.Contains(t, got, "state: stopped (breakpoint")
	assert.Contains(t, got, "at "+loc+"  sum.TestSum  [frame ")

	got = h.okYield(30000, "continue")
	assert.Contains(t, got, "state: exited (code 1)")
	assert.Contains(t, got, "Sum(5) = 21, want 15")
}

func TestDebuggerDelveTerminate(t *testing.T) {
	h := newDelveHarness(t)
	h.ok("set-breakpoint", h.lineOf("sum.go", "total += i"))
	assert.Contains(t, h.okYield(60000, "launch", "go", "--", "."), "state: stopped (breakpoint")
	c, err := h.d.chat(context.Background())
	require.NoError(t, err)
	id := c.current().id

	assert.Contains(t, h.ok("terminate"), "state: ended (terminated)")
	_, err = h.mgr.Threads(context.Background(), id)
	assert.ErrorIs(t, err, debugapi.ErrSessionNotFound)
}

func TestDebuggerDelveRestart(t *testing.T) {
	h := newDelveHarness(t)
	loc := h.lineOf("sum.go", "total += i")
	h.ok("set-breakpoint", loc)
	assert.Contains(t, h.okYield(60000, "launch", "go", "--", "."), "at "+loc)
	c, err := h.d.chat(context.Background())
	require.NoError(t, err)
	old := c.current().id

	assert.Contains(t, h.okYield(60000, "restart"), "at "+loc)
	assert.NotEqual(t, old, c.current().id)
	_, err = h.mgr.Threads(context.Background(), old)
	assert.ErrorIs(t, err, debugapi.ErrSessionNotFound)

	h.ok("clear-breakpoint", "--all")
	got := h.okYield(30000, "continue")
	assert.Contains(t, got, "state: exited (code 0)")
	assert.Contains(t, got, "sum=21")
}
