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
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	addonsState   = "/data/luals"
	addonsCatalog = addonsState + "/lls-addons"
	addonsInstall = addonsState + "/storage/addonManager/addons"
)

const catalogGitmodules = `[submodule "addons/busted/module"]
	path = addons/busted/module
	url = https://github.com/LuaCATS/busted.git
[submodule "addons/luassert/module"]
	path = addons/luassert/module
	url = https://github.com/LuaCATS/luassert.git
`

// fakeGit records the git commands an addonStore runs and lays out the
// files a clone of a repository would bring.
type fakeGit struct {
	fs     *fakeFS
	clones map[string]map[string]string
	calls  []string
}

func (g *fakeGit) run(_ context.Context, dir string, args ...string) (string, error) {
	g.calls = append(g.calls, dir+": git "+strings.Join(args, " "))
	if len(args) == 5 && args[0] == "clone" {
		dst := args[4]
		g.fs.addDir(filepath.Join(dst, ".git"))
		for rel, content := range g.clones[args[3]] {
			g.fs.writeFile(filepath.Join(dst, rel), content)
		}
	}
	return "", nil
}

func newAddonStore(fs *fakeFS) (addonStore, *fakeGit) {
	g := &fakeGit{fs: fs, clones: map[string]map[string]string{}}
	return addonStore{fs: fs, git: g.run, stateDir: addonsState}, g
}

func TestAddonStoreSyncClonesThenRefreshes(t *testing.T) {
	s, git := newAddonStore(newFakeFS("/ws"))
	require.NoError(t, s.sync(t.Context()))
	require.NoError(t, s.sync(t.Context()))
	assert.Equal(t, []string{
		addonsState + ": git clone --depth 1 https://github.com/LuaLS/LLS-Addons " + addonsCatalog,
		addonsCatalog + ": git fetch --depth 1 origin",
		addonsCatalog + ": git reset --hard FETCH_HEAD",
	}, git.calls)
}

func TestAddonStoreList(t *testing.T) {
	fs := newFakeFS("/ws").
		writeFile(addonsCatalog+"/addons/luassert/info.json", `{"name":"luassert","description":"Assertions"}`).
		writeFile(addonsCatalog+"/addons/busted/info.json", `{"name":"Busted","description":"Unit tests"}`).
		addDir(addonsCatalog + "/addons/bare").
		addFile(addonsCatalog + "/addons/README.md")
	s, _ := newAddonStore(fs)
	addons, err := s.list()
	require.NoError(t, err)
	assert.Equal(t, []addonInfo{
		{name: "bare"},
		{name: "busted", title: "Busted", description: "Unit tests"},
		{name: "luassert", title: "luassert", description: "Assertions"},
	}, addons)

	_, err = addonStore{fs: newFakeFS("/ws"), stateDir: addonsState}.list()
	require.ErrorContains(t, err, "read the addon catalog")
}

func TestAddonStoreInstall(t *testing.T) {
	tests := []struct {
		name      string
		addon     string
		wantErr   string
		wantClone string
	}{
		{
			name:  "clones the module the catalog names",
			addon: "busted",
			wantClone: addonsInstall + "/busted: git clone --depth 1 https://github.com/LuaCATS/busted.git " +
				addonsInstall + "/busted/module",
		},
		{name: "an addon the catalog lacks", addon: "defold", wantErr: "no addon named defold"},
		{name: "a name that escapes the store", addon: "../busted", wantErr: `invalid addon name "../busted"`},
		{name: "a clone that brought nothing", addon: "luassert", wantErr: "addon luassert did not install a module"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := newFakeFS("/ws").writeFile(addonsCatalog+"/.gitmodules", catalogGitmodules)
			s, git := newAddonStore(fs)
			git.clones["https://github.com/LuaCATS/busted.git"] = map[string]string{
				"config.json":        `{"name":"busted","settings":{"Lua.diagnostics.globals":["describe"]}}`,
				"library/busted.lua": "---@meta\n",
			}
			if tt.addon == "luassert" {
				s.git = func(context.Context, string, ...string) (string, error) { return "", nil }
			}

			h, err := s.install(t.Context(), tt.addon)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []string{tt.wantClone}, git.calls)
			assert.Equal(t, "busted", h.name)
			assert.Equal(t, []configChange{
				{Key: globalsKey, Action: "add", Value: "describe"},
				{Key: libraryKey, Action: "add", Value: "${addons}/busted/module/library"},
			}, h.changes)
			assert.Equal(t, []string{"busted"}, s.installed())
		})
	}
}

func TestAddonStoreRemove(t *testing.T) {
	fs := newFakeFS("/ws").
		writeFile(addonsInstall+"/busted/module/config.json", "{}").
		writeFile(addonsInstall+"/busted/module/library/busted.lua", "---@meta\n").
		addDir(addonsInstall + "/luassert/module")
	s, _ := newAddonStore(fs)

	library, err := s.remove("busted")
	require.NoError(t, err)
	assert.Equal(t, "${addons}/busted/module/library", library)
	_, err = fs.Stat(addonsInstall + "/busted")
	require.Error(t, err, "the addon directory must be gone")
	assert.Equal(t, []string{"luassert"}, s.installed())

	_, err = s.remove("busted")
	require.ErrorContains(t, err, "addon busted is not installed")
	_, err = s.remove("..")
	require.ErrorContains(t, err, "invalid addon name")
}
