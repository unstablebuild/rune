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
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/pkgapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/extension/langext"
)

const toolResolutionTimeout = 5 * time.Second

// readLspPath reads the optional extensions.lua.config.lsp_path
// override. A missing key is not an error; a non-string value warns and
// is ignored. The returned bool reports whether a non-empty override was
// supplied.
func readLspPath(cfg config.Config, notify browserapi.Notifications) (string, bool) {
	if cfg == nil {
		return "", false
	}
	v, err := cfg.GetString("lsp_path")
	if err != nil {
		if !errors.Is(err, config.ErrNotFound) && notify != nil {
			_, _ = notify.Notify(browserapi.LevelWarn,
				"extensions.lua.config.lsp_path must be a string: %v", err)
		}
		return "", false
	}
	return v, v != ""
}

// resolveServer returns the lua-language-server to run, in order of
// preference: the lsp_path override, the one the lua package ships, and
// one on the workspace host's PATH. A miss warns and returns "".
func resolveServer(
	ctx context.Context,
	cfg config.Config,
	notify browserapi.Notifications,
	exec workspaceapi.Executor,
	tools *langext.Tools,
) string {
	if p, ok := readLspPath(cfg, notify); ok {
		return p
	}
	if p := findTool(ctx, tools, notify, exec, "lua-language-server"); p != "" {
		return p
	}
	if notify != nil {
		_, _ = notify.Notify(browserapi.LevelWarn,
			"We could not locate lua-language-server. Install the lua package, add it "+
				"to PATH, or set the extensions.lua.config.lsp_path property in your config "+
				"and reload the workspace")
	}
	return ""
}

// findTool returns name from the lua package, else from the workspace
// host's PATH, else "". A package that ended up not installed has already
// been explained to the user; any other packaged miss is worth a warning.
func findTool(
	ctx context.Context, tools *langext.Tools, notify browserapi.Notifications,
	exec workspaceapi.Executor, name string,
) string {
	if tools != nil {
		bin, err := tools.Find(ctx, name)
		if err == nil && bin != "" {
			return bin
		}
		if err != nil && !errors.Is(err, pkgapi.ErrNotInstalled) && notify != nil {
			_, _ = notify.NotifyOnce(browserapi.LevelWarn,
				"Could not find %s in the lua package: %v. Looking for one on PATH instead.",
				name, err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, toolResolutionTimeout)
	defer cancel()
	bin, err := lookPath(ctx, exec, name)
	if err != nil {
		return ""
	}
	return bin
}

// luaDebugDir is where the lua package installs lua-debug on the
// workspace host, "" when the data directory is unknown.
func luaDebugDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "lib", luaLanguageID, "libexec", "lua-debug")
}

// lookPath returns the absolute path name resolves to on the workspace
// host's PATH. It runs no command, so the user is not asked to approve
// one.
func lookPath(ctx context.Context, exec workspaceapi.Executor, name string) (string, error) {
	bin, err := exec.LookPath(ctx, name, "")
	if err != nil {
		return "", err
	}
	if !path.IsAbs(bin) {
		return "", fmt.Errorf("%s resolved to %q, not an absolute path", name, bin)
	}
	return bin, nil
}

// commandOutput runs bin with args and returns its stdout and stderr as
// one transcript: interpreters print their version on either stream.
func commandOutput(
	ctx context.Context, exec workspaceapi.Executor, bin string, args ...string,
) (string, error) {
	var out lockedBuffer
	ch := make(chan error, 1)
	cmd := workspaceapi.Cmd{
		Path:    bin,
		Args:    args,
		Stdout:  &out,
		Stderr:  &out,
		Watcher: workspaceapi.ChanProcessWatcher(ch),
	}
	if _, err := exec.Start(ctx, cmd); err != nil {
		return "", fmt.Errorf("start %s: %w", bin, err)
	}
	var runErr error
	select {
	case runErr = <-ch:
	case <-ctx.Done():
		runErr = ctx.Err()
	}
	if runErr != nil {
		return "", fmt.Errorf("%s %s: %w", bin, strings.Join(args, " "), runErr)
	}
	return out.String(), nil
}

// lockedBuffer collects a process's stdout and stderr, which the
// executor may copy concurrently.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
