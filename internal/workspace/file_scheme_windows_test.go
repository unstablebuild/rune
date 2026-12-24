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

package workspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"golang.org/x/sys/windows"
)

const consoleProcessesEnv = "RUNE_TEST_PRINT_CONSOLE_PROCESSES"

var procGetConsoleProcessList = windows.NewLazySystemDLL("kernel32.dll").
	NewProc("GetConsoleProcessList")

// consoleProcessCount returns how many processes are attached to this
// process's console, or 0 when it has none.
func consoleProcessCount() uint32 {
	pids := make([]uint32, 64)
	n, _, _ := procGetConsoleProcessList.Call(
		uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return uint32(n)
}

func TestFileSchemeStartCommandHidesConsole(t *testing.T) {
	// Without a console to share, a child gets one of its own whatever its
	// creation flags, and the count below cannot tell them apart.
	if consoleProcessCount() == 0 {
		t.Skip("the test process has no console")
	}
	dir := t.TempDir()
	uri, err := workspaceapi.ParseURI("file:///" + filepath.ToSlash(dir))
	require.NoError(t, err)
	s, err := newTestFileScheme(uri)
	require.NoError(t, err)
	defer s.Close()

	var stdout bytes.Buffer
	ch := make(chan error, 1)
	_, err = s.StartCommand(context.Background(), workspaceapi.Cmd{
		Path:    os.Args[0],
		Args:    []string{"-test.run=^TestPrintConsoleProcesses$"},
		Dir:     dir,
		Env:     []string{consoleProcessesEnv + "=1"},
		Stdout:  &stdout,
		Watcher: workspaceapi.ChanProcessWatcher(ch),
	})
	require.NoError(t, err)
	require.NoError(t, <-ch)
	assert.Equal(t, "1", strings.TrimSpace(stdout.String()),
		"the child must get a console of its own, which has no window, "+
			"instead of sharing the test's")
}

func TestPrintConsoleProcesses(t *testing.T) {
	if os.Getenv(consoleProcessesEnv) != "1" {
		t.Skip("runs as the child of TestFileSchemeStartCommandHidesConsole")
	}
	fmt.Print(consoleProcessCount())
	os.Exit(0)
}

func TestFileSchemeWindowsPaths(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file.txt"), []byte("x"), 0o600))
	root, err := makeLocalURI(dir)
	require.NoError(t, err)
	s := &fileScheme{osStat: os.Stat, getUser: user.Current, lookupUser: user.Lookup}
	require.NoError(t, s.init(root))
	defer s.Close()

	for _, tc := range []struct {
		name, path string
	}{
		{name: "URL path", path: root.Path() + "/file.txt"},
		{name: "URL path joined by filepath", path: filepath.Join(root.Path(), "file.txt")},
		{name: "local path", path: filepath.Join(dir, "file.txt")},
		{name: "relative path", path: "file.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info, err := s.Stat(tc.path)
			require.NoError(t, err)
			assert.Equal(t, "file.txt", info.Name())

			uri, err := s.URI(tc.path)
			require.NoError(t, err)
			assert.Equal(t, root.String()+"/file.txt", uri.String())
		})
	}
}
