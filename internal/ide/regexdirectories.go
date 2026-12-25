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

package ide

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/codesearch"
)

// directoryRegexRescan is how old the last look at a directory's files may
// be before a regexp search of it looks again: the agent writes them, so
// no editor event reports their changes.
const directoryRegexRescan = 10 * time.Second

// regexDirectories keeps one trigram index per directory searched with
// RegexpSearchDirectory, opened on first use and kept until Close. The
// indexes persist in dir, so a later start reconciles them instead of
// building them again.
type regexDirectories struct {
	dir      string
	schedule func(func()) bool
	fs       func(dir string) (workspaceapi.FileSystem, error)
	// rescan is the codesearch.Config.RescanBeforeSearch of the indexes.
	rescan time.Duration

	mu     sync.Mutex
	byPath map[string]*regexDirectory
	closed bool
}

// regexDirectory is the index of one directory, and the filesystem it
// reads.
type regexDirectory struct {
	idx *codesearch.Index
	fs  workspaceapi.FileSystem
}

func newRegexDirectories(
	dir string, schedule func(func()) bool, fs func(string) (workspaceapi.FileSystem, error),
) *regexDirectories {
	return &regexDirectories{
		dir: dir, schedule: schedule, fs: fs, rescan: directoryRegexRescan,
		byPath: map[string]*regexDirectory{},
	}
}

// RegexpSearchDirectory searches the files of dir for req, with paths and
// roots relative to dir. Its format and title do not change how files are
// read. It returns searchapi.ErrUnsupported for a path that is not an
// absolute directory, and for a root outside it.
func (r *regexDirectories) RegexpSearchDirectory(
	ctx context.Context, dir searchapi.Directory, req searchapi.RegexpRequest,
) (iterator.Iterator[searchapi.RegexpResult], error) {
	if !filepath.IsAbs(dir.Path) {
		return nil, fmt.Errorf("directory %q is not absolute: %w", dir.Path, searchapi.ErrUnsupported)
	}
	if fi, err := os.Stat(dir.Path); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("%q is not a directory: %w", dir.Path, searchapi.ErrUnsupported)
	}
	base := filepath.Clean(dir.Path)
	roots, err := relativeRoots(base, req.Roots)
	if err != nil {
		return nil, err
	}
	req.Roots = roots
	idx, err := r.index(base)
	if err != nil {
		return nil, err
	}
	return idx.RegexpSearch(ctx, req)
}

// relativeRoots returns roots relative to base, slash-separated.
func relativeRoots(base string, roots []string) ([]string, error) {
	out := make([]string, len(roots))
	for i, root := range roots {
		rel := root
		if filepath.IsAbs(root) {
			var err error
			if rel, err = filepath.Rel(base, root); err != nil {
				return nil, fmt.Errorf("root %s: %w", root, err)
			}
		}
		rel = path.Clean(filepath.ToSlash(rel))
		if rel == ".." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
			return nil, fmt.Errorf("root %s is outside %s: %w", root, base, searchapi.ErrUnsupported)
		}
		out[i] = rel
	}
	return out, nil
}

// index returns the index of the directory at base, opening it first.
func (r *regexDirectories) index(base string) (*codesearch.Index, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("directory search is closed")
	}
	if d, ok := r.byPath[base]; ok {
		return d.idx, nil
	}
	root, err := workspaceapi.CurrentUserHostURI(base)
	if err != nil {
		return nil, err
	}
	fsys, err := r.fs(base)
	if err != nil {
		return nil, err
	}
	idx := codesearch.Open(codesearch.Config{
		Root: root, FS: fsys, File: directoryIndexFile(r.dir, base),
		Schedule: r.schedule, Silent: true, RescanBeforeSearch: r.rescan,
	})
	r.byPath[base] = &regexDirectory{idx: idx, fs: fsys}
	return idx, nil
}

// directoryIndexFile is where the index of the directory at base persists
// in dir, apart from the index of a workspace opened at the same path.
func directoryIndexFile(dir, base string) string {
	sum := sha256.Sum256([]byte("directory:" + base))
	return filepath.Join(dir, "directory-"+hex.EncodeToString(sum[:16])+".idx")
}

// Close closes every index. It is safe to call more than once.
func (r *regexDirectories) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	var errs []error
	for base, d := range r.byPath {
		errs = append(errs, d.idx.Close())
		if c, ok := d.fs.(io.Closer); ok {
			errs = append(errs, c.Close())
		}
		delete(r.byPath, base)
	}
	return errors.Join(errs...)
}
