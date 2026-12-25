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

package dream

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

//go:embed template
var templateFS embed.FS

const templateVersion = 5

// moduleOwned are the template files that belong to the memory module once
// written: dream edits them, so upgrades only write those that are missing.
var moduleOwned = map[string]bool{
	"categories.go": true,
	"recall.go":     true,
}

// bootstrapAction describes the action taken by bootstrap.
type bootstrapAction int

const (
	actionNoop     bootstrapAction = iota // already up-to-date
	actionCreated                         // freshly created
	actionUpgraded                        // templates upgraded
)

// bootstrapResult carries the action taken and the pre-upgrade version.
type bootstrapResult struct {
	Action      bootstrapAction
	FromVersion int // workspace version before upgrade (0 = fresh/noop)
}

// bootstrap initializes or upgrades the memory workspace at dataPath.
// Returns the action taken so the caller can run post-bootstrap steps
// (go mod tidy, fix agent for upgrades). beforeUpgrade, when set, runs
// before an upgrade changes any file, and an error from it stops the
// upgrade.
func bootstrap(fsys workspaceapi.FileSystem, dataPath string,
	beforeUpgrade func() error) (bootstrapResult, error) {
	_, err := fsys.Stat(filepath.Join(dataPath, "go.mod"))
	if errors.Is(err, os.ErrNotExist) {
		// Fresh bootstrap.
		if mkErr := fsys.MkdirAll(dataPath, 0o755); mkErr != nil {
			return bootstrapResult{}, fmt.Errorf("mkdir %s: %w", dataPath, mkErr)
		}
		if wErr := writeTemplates(fsys, dataPath, nil); wErr != nil {
			return bootstrapResult{}, fmt.Errorf("bootstrap: %w", wErr)
		}
		if vErr := writeVersion(fsys, dataPath); vErr != nil {
			return bootstrapResult{}, fmt.Errorf("write version: %w", vErr)
		}
		return bootstrapResult{Action: actionCreated}, nil
	}
	if err != nil {
		return bootstrapResult{}, fmt.Errorf("stat go.mod: %w", err)
	}

	// go.mod exists — check template version.
	current := readVersion(fsys, dataPath)
	if current >= templateVersion {
		return bootstrapResult{}, nil
	}

	if beforeUpgrade != nil {
		if err := beforeUpgrade(); err != nil {
			return bootstrapResult{}, fmt.Errorf("before upgrade: %w", err)
		}
	}
	if current < 5 {
		if err := migrateV5(fsys, dataPath); err != nil {
			return bootstrapResult{}, fmt.Errorf("migrate to v5: %w", err)
		}
	}

	// Upgrade: rewrite Rune-owned template files, preserving memory files
	// and the module-owned files dream edits.
	if wErr := writeTemplates(fsys, dataPath, moduleOwned); wErr != nil {
		return bootstrapResult{}, fmt.Errorf("upgrade: %w", wErr)
	}
	if vErr := writeVersion(fsys, dataPath); vErr != nil {
		return bootstrapResult{}, fmt.Errorf("write version: %w", vErr)
	}
	return bootstrapResult{Action: actionUpgraded, FromVersion: current}, nil
}

// writeTemplates writes the embedded template files to dataPath, except
// those in keep that already exist.
func writeTemplates(fsys workspaceapi.FileSystem, dataPath string, keep map[string]bool) error {
	return fs.WalkDir(templateFS, "template", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}

		data, readErr := templateFS.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("read embedded %s: %w", path, readErr)
		}

		// Strip "template/" prefix and ".tmpl" suffix to get the target filename.
		rel := strings.TrimPrefix(path, "template/")
		rel = strings.TrimSuffix(rel, ".tmpl")
		target := filepath.Join(dataPath, rel)
		if keep[rel] {
			if _, statErr := fsys.Stat(target); statErr == nil {
				return nil
			}
		}

		f, createErr := fsys.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if createErr != nil {
			return fmt.Errorf("create %s: %w", target, createErr)
		}
		defer func() { _ = f.Close() }()

		if _, writeErr := f.Write(data); writeErr != nil {
			return fmt.Errorf("write %s: %w", target, writeErr)
		}
		return nil
	})
}

// readVersion reads the template version from the version
// file. Returns 0 if the file is missing or unparseable.
func readVersion(fsys workspaceapi.FileSystem, dataPath string) int {
	f, err := fsys.OpenFile(filepath.Join(dataPath, "version"), os.O_RDONLY, 0)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(f)
	if err != nil {
		return 0
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return v
}

// writeVersion writes the current template version to the
// version file.
func writeVersion(fsys workspaceapi.FileSystem, dataPath string) error {
	f, err := fsys.OpenFile(
		filepath.Join(dataPath, "version"),
		os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644,
	)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = fmt.Fprintf(f, "%d\n", templateVersion)
	return err
}
