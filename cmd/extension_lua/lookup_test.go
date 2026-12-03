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
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/pkgapi"
	"unstable.build/rune/internal/extension/langext"
	"unstable.build/rune/internal/extension/langext/langexttest"
)

// luaTools is the lookup bring-up gets for a lua package holding inst's
// files.
func luaTools(t *testing.T, inst *langexttest.Installer) *langext.Tools {
	return langext.NewInitializer(t.Context(), nil, nil, inst, langext.ProjectConfig{
		LanguageID: luaLanguageID, Tools: []string{"lua-language-server", "stylua", "selene"},
	}).Tools()
}

func TestReadLspPath(t *testing.T) {
	tests := []struct {
		name   string
		cfg    stubConfig
		want   string
		wantOK bool
	}{
		{"absent", stubConfig{}, "", false},
		{"empty override ignored", stubConfig{strings: map[string]string{"lsp_path": ""}}, "", false},
		{"override set", stubConfig{strings: map[string]string{"lsp_path": "/opt/luals"}}, "/opt/luals", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := readLspPath(tt.cfg, &fakeNotifications{})
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantOK, ok)
		})
	}
	got, ok := readLspPath(nil, &fakeNotifications{})
	assert.Empty(t, got)
	assert.False(t, ok)
}

func TestResolveServer(t *testing.T) {
	notInstalled := &langexttest.Installer{Err: fmt.Errorf("lua: %w", pkgapi.ErrNotInstalled)}
	unreachable := &langexttest.Installer{Err: errors.New("host unreachable"), ProbeErr: errors.New("no probe")}
	onPath := func() *fakeExecutor {
		return newFakeExecutor().onPath("lua-language-server", "/usr/local/bin/lua-language-server")
	}
	tests := []struct {
		name       string
		cfg        stubConfig
		exec       *fakeExecutor
		inst       *langexttest.Installer
		want       string
		wantNotify string
	}{
		{
			name: "lsp_path override wins",
			cfg:  stubConfig{strings: map[string]string{"lsp_path": "/opt/luals"}},
			exec: onPath(), inst: packagedLua(),
			want: "/opt/luals",
		},
		{
			name: "the package beats PATH",
			exec: onPath(), inst: packagedLua(),
			want: "/data/lib/lua/bin/lua-language-server",
		},
		{
			name: "PATH when the package is not installed",
			exec: onPath(), inst: notInstalled,
			want: "/usr/local/bin/lua-language-server",
		},
		{
			name: "PATH when the package lookup fails, with a warning",
			exec: onPath(), inst: unreachable,
			want:       "/usr/local/bin/lua-language-server",
			wantNotify: "Could not find lua-language-server in the lua package",
		},
		{
			name: "a relative PATH hit is not trusted",
			exec: newFakeExecutor().onPath("lua-language-server", "lua-language-server"), inst: notInstalled,
			wantNotify: "We could not locate lua-language-server",
		},
		{
			name: "nothing found warns",
			exec: newFakeExecutor(), inst: notInstalled,
			wantNotify: "We could not locate lua-language-server",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			notify := &fakeNotifications{}
			got := resolveServer(t.Context(), tt.cfg, notify, tt.exec, luaTools(t, tt.inst))
			assert.Equal(t, tt.want, got)
			if tt.wantNotify == "" {
				assert.Empty(t, notify.messages())
				return
			}
			require.Len(t, notify.messages(), 1)
			assert.Contains(t, notify.messages()[0], tt.wantNotify)
		})
	}
}

func TestFindToolFallsBackQuietlyToPATH(t *testing.T) {
	notify := &fakeNotifications{}
	exec := newFakeExecutor().onPath("selene", "/usr/bin/selene")
	got := findTool(t.Context(), luaTools(t, packagedLua()), notify, exec, "selene")
	assert.Equal(t, "/usr/bin/selene", got)
	assert.Len(t, notify.messages(), 1, "a package without selene is a packaging defect worth a warning")

	notify = &fakeNotifications{}
	assert.Empty(t, findTool(t.Context(), nil, notify, newFakeExecutor(), "stylua"))
	assert.Empty(t, notify.messages())
}

func TestLuaDebugDir(t *testing.T) {
	assert.Empty(t, luaDebugDir(""))
	assert.Equal(t, "/data/lib/lua/libexec/lua-debug", luaDebugDir("/data"))
}

func TestCommandOutput(t *testing.T) {
	exec := newFakeExecutor().
		respond("/usr/bin/lua -v", scriptedCmd{stderr: "Lua 5.1.5\n"}).
		respond("/usr/bin/lua -e boom", scriptedCmd{stdout: "partial", err: errors.New("exit status 1")})

	out, err := commandOutput(t.Context(), exec, "/usr/bin/lua", "-v")
	require.NoError(t, err)
	assert.Equal(t, "Lua 5.1.5\n", out, "interpreters print their version on stderr")

	_, err = commandOutput(t.Context(), exec, "/usr/bin/lua", "-e", "boom")
	require.ErrorContains(t, err, "/usr/bin/lua -e boom: exit status 1")
}
