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
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	sdkiterator "github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/codesearch"
)

// newTestRegexDirectories returns regexp search of directories, counting
// the filesystems it opens, which rescans before every search.
func newTestRegexDirectories(t *testing.T) (*regexDirectories, *atomic.Int32) {
	t.Helper()
	var opened atomic.Int32
	r := newRegexDirectories(t.TempDir(), func(f func()) bool { f(); return true },
		func(dir string) (workspaceapi.FileSystem, error) {
			opened.Add(1)
			return openDirectoryFS(dir)
		})
	r.rescan = time.Nanosecond
	t.Cleanup(func() { _ = r.Close() })
	return r, &opened
}

func regexpPaths(t *testing.T, r *regexDirectories, dir, pattern string, roots ...string) []string {
	t.Helper()
	it, err := r.RegexpSearchDirectory(context.Background(), searchapi.Directory{Path: dir},
		searchapi.RegexpRequest{Pattern: pattern, Roots: roots})
	require.NoError(t, err)
	matches, err := sdkiterator.ToSlice(context.Background(), it)
	require.NoError(t, err)
	var out []string
	for _, m := range matches {
		out = append(out, fmt.Sprintf("%s:%d", m.Path, m.Line))
	}
	return out
}

func TestRegexDirectories(t *testing.T) {
	r, opened := newTestRegexDirectories(t)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "2026"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "2026", "a.md"), []byte("# retry\nbackoff\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.md"), []byte("retry\n"), 0o644))

	assert.Equal(t, []string{"2026/a.md:1", "b.md:1"}, regexpPaths(t, r, dir, "retry"),
		"results are relative to the directory")
	assert.Equal(t, []string{"2026/a.md:1"}, regexpPaths(t, r, dir, "retry", filepath.Join(dir, "2026")))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "c.md"), []byte("retry later\n"), 0o644))
	assert.Equal(t, []string{"2026/a.md:1", "b.md:1", "c.md:1"}, regexpPaths(t, r, dir, "retry"),
		"a file written after the first search is found by the next")
	assert.Equal(t, int32(1), opened.Load(), "one index per directory")

	for _, d := range []searchapi.Directory{
		{Path: "notes"},
		{Path: filepath.Join(dir, "gone")},
		{Path: filepath.Join(dir, "b.md")},
	} {
		_, err := r.RegexpSearchDirectory(context.Background(), d, searchapi.RegexpRequest{Pattern: "retry"})
		assert.ErrorIs(t, err, searchapi.ErrUnsupported, "%+v", d)
	}
	_, err := r.RegexpSearchDirectory(context.Background(), searchapi.Directory{Path: dir},
		searchapi.RegexpRequest{Pattern: "retry", Roots: []string{filepath.Dir(dir)}})
	assert.ErrorIs(t, err, searchapi.ErrUnsupported, "a root outside the directory")

	require.NoError(t, r.Close())
	_, err = r.RegexpSearchDirectory(context.Background(), searchapi.Directory{Path: dir},
		searchapi.RegexpRequest{Pattern: "retry"})
	assert.Error(t, err)
}

func TestDirectoryIndexFileIsApartFromTheWorkspaceIndex(t *testing.T) {
	dir := t.TempDir()
	root, err := workspaceapi.CurrentUserHostURI("/home/me/notes")
	require.NoError(t, err)
	assert.NotEqual(t, codesearch.IndexFile(dir, root), directoryIndexFile(dir, "/home/me/notes"),
		"a workspace opened at the directory keeps its own index")
	assert.Equal(t, directoryIndexFile(dir, "/home/me/notes"), directoryIndexFile(dir, "/home/me/notes"))
	assert.NotEqual(t, directoryIndexFile(dir, "/home/me/notes"), directoryIndexFile(dir, "/home/me/other"))
}
