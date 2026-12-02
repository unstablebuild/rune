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

// makeLinkFixture makes the versions v1 and v2, each holding a file naming
// it, and returns their dirs and the path of a link to them.
func makeLinkFixture(t *testing.T) (v1, v2, link string) {
	t.Helper()
	dir := t.TempDir()
	v1 = filepath.Join(dir, "pkg", "go", "v1")
	v2 = filepath.Join(dir, "pkg", "go", "v2")
	for _, v := range []string{v1, v2} {
		require.NoError(t, os.MkdirAll(v, 0o755))
		require.NoError(t, os.WriteFile(
			filepath.Join(v, "version"), []byte(filepath.Base(v)), 0o644))
	}
	link = filepath.Join(dir, "lib", "go")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
	return v1, v2, link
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

	resolved, err := filepath.EvalSymlinks(filepath.Join(link, "version"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(target, "version"), resolved)

	linkInfo, err := os.Stat(link)
	require.NoError(t, err)
	targetInfo, err := os.Stat(target)
	require.NoError(t, err)
	assert.True(t, os.SameFile(linkInfo, targetInfo))
}

func assertNoLeftovers(t *testing.T, link string) {
	t.Helper()
	for _, suffix := range []string{tmpLinkSuffix, oldLinkSuffix} {
		_, err := os.Lstat(link + suffix)
		assert.True(t, os.IsNotExist(err), "no leftover %s link", suffix)
	}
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
			v1, v2, link := makeLinkFixture(t)
			dirs := map[string]string{"v1": v1, "v2": v2}
			if tt.before != "" {
				require.NoError(t, swapDirLink(dirs[tt.before], link))
			}

			require.NoError(t, swapDirLink(dirs[tt.target], link))

			assertLinksTo(t, link, dirs[tt.target])
			assertNoLeftovers(t, link)
			for _, v := range dirs {
				_, err := os.Stat(filepath.Join(v, "version"))
				assert.NoError(t, err, "replacing the link keeps %s", v)
			}
		})
	}
}

func TestSwapDirLinkRemoveAllKeepsTarget(t *testing.T) {
	t.Parallel()
	v1, _, link := makeLinkFixture(t)
	require.NoError(t, swapDirLink(v1, link))

	require.NoError(t, os.RemoveAll(link))

	_, err := os.Lstat(link)
	assert.True(t, os.IsNotExist(err), "the link is removed")
	_, err = os.Stat(filepath.Join(v1, "version"))
	assert.NoError(t, err, "removing the link keeps its target")
}

func TestReplaceDirLinkFailureKeepsLink(t *testing.T) {
	t.Parallel()
	v1, _, link := makeLinkFixture(t)
	require.NoError(t, swapDirLink(v1, link))

	err := replaceDirLink(link+tmpLinkSuffix, link)

	require.Error(t, err, "there is no new link to put in place")
	assertLinksTo(t, link, v1)
	assertNoLeftovers(t, link)
}
