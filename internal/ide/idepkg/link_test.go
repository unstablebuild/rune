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

package idepkg

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// linkFixture is a link to swap between the versions v1 and v2, each
// holding a file naming it, and the aside path to stage the swap at.
type linkFixture struct {
	v1, v2, link, aside string
}

func makeLinkFixture(t *testing.T) linkFixture {
	t.Helper()
	dir := t.TempDir()
	f := linkFixture{
		v1:    filepath.Join(dir, "pkg", "go", "v1"),
		v2:    filepath.Join(dir, "pkg", "go", "v2"),
		link:  filepath.Join(dir, "lib", "go"),
		aside: filepath.Join(dir, "libswap", "go"),
	}
	for _, v := range []string{f.v1, f.v2} {
		require.NoError(t, os.MkdirAll(v, 0o755))
		require.NoError(t, os.WriteFile(
			filepath.Join(v, "version"), []byte(filepath.Base(v)), 0o644))
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(f.link), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(f.aside), 0o755))
	return f
}

func (f linkFixture) swap(target string) error {
	return swapDirLink(target, f.link, f.aside)
}

// assertLinksTo checks every way the package manager and the grammar
// loader read link.
func assertLinksTo(t *testing.T, link, target string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(link, "version"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Base(target), string(got))

	readlink, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, target, readlink)

	// The temp dir may itself be below a symlink, such as /var on macOS.
	wantResolved, err := filepath.EvalSymlinks(target)
	require.NoError(t, err)
	resolved, err := filepath.EvalSymlinks(filepath.Join(link, "version"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(wantResolved, "version"), resolved)

	linkInfo, err := os.Stat(link)
	require.NoError(t, err)
	targetInfo, err := os.Stat(target)
	require.NoError(t, err)
	assert.True(t, os.SameFile(linkInfo, targetInfo))
}

// assertNoLeftovers checks that the swap left nothing staged and created
// nothing next to the link.
func assertNoLeftovers(t *testing.T, f linkFixture) {
	t.Helper()
	staged, err := os.ReadDir(filepath.Dir(f.aside))
	require.NoError(t, err)
	assert.Empty(t, staged)
	libEntries, err := os.ReadDir(filepath.Dir(f.link))
	require.NoError(t, err)
	var names []string
	for _, e := range libEntries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{filepath.Base(f.link)}, names)
}

func TestSwapDirLink(t *testing.T) {
	tests := []struct {
		name   string
		before string // "", "v1" or "v2": what link names first
		target string // "v1" or "v2"
	}{
		{name: "creates the link", target: "v2"},
		{name: "replaces the link", before: "v1", target: "v2"},
		{name: "replaces the link with the same target", before: "v2", target: "v2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := makeLinkFixture(t)
			dirs := map[string]string{"v1": f.v1, "v2": f.v2}
			if tt.before != "" {
				require.NoError(t, f.swap(dirs[tt.before]))
			}

			require.NoError(t, f.swap(dirs[tt.target]))

			assertLinksTo(t, f.link, dirs[tt.target])
			assertNoLeftovers(t, f)
			for _, v := range dirs {
				_, err := os.Stat(filepath.Join(v, "version"))
				assert.NoError(t, err, "replacing the link keeps %s", v)
			}
		})
	}
}

func TestSwapDirLinkRemoveAllKeepsTarget(t *testing.T) {
	t.Parallel()
	f := makeLinkFixture(t)
	require.NoError(t, f.swap(f.v1))

	require.NoError(t, os.RemoveAll(f.link))

	_, err := os.Lstat(f.link)
	assert.True(t, os.IsNotExist(err), "the link is removed")
	_, err = os.Stat(filepath.Join(f.v1, "version"))
	assert.NoError(t, err, "removing the link keeps its target")
}

func TestReplaceDirLinkFailureKeepsLink(t *testing.T) {
	t.Parallel()
	f := makeLinkFixture(t)
	require.NoError(t, f.swap(f.v1))

	err := replaceDirLink(f.aside+tmpLinkSuffix, f.link, f.aside+oldLinkSuffix)

	require.Error(t, err, "there is no new link to put in place")
	assertLinksTo(t, f.link, f.v1)
	assertNoLeftovers(t, f)
}
