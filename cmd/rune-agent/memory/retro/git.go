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

package retro

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/ide/vctrl/gitenv"
)

const (
	gitTimeout = 30 * time.Second
	// emptyTree is git's empty tree, which a module with no commit before a
	// retrospective's period is compared with.
	emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
)

// git runs git with args in dir and returns what it writes to stdout.
func git(ctx context.Context, exec workspaceapi.Executor, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	watcher := workspaceapi.ChanProcessWatcher(make(chan error, 1))
	_, err := exec.Start(ctx, workspaceapi.Cmd{
		Path:    "git",
		Args:    args,
		Dir:     dir,
		Env:     gitenv.Environ(),
		Stdout:  &stdout,
		Stderr:  &stderr,
		Watcher: watcher,
	})
	if err != nil {
		return "", fmt.Errorf("start git %s: %w", args[0], err)
	}
	select {
	case err := <-watcher.WatchProcess():
		if err != nil {
			return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
		}
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return stdout.String(), nil
}
