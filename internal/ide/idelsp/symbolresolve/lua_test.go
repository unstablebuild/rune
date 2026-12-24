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

package symbolresolve_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/idelsp/symbolresolve"
	"unstable.build/rune/internal/ide/syntax/grammarfixture"
	"unstable.build/rune/internal/ide/syntax/treesitter"
	"unstable.build/rune/internal/workspace"
)

func TestResolveLuaE2E(t *testing.T) {
	t.Parallel()

	env := setupLuaEnv(t)

	mainURI := env.fileURI("main.lua")
	utilURI := env.fileURI("util.lua")
	otherUtilURI := env.fileURI("other/util.lua")
	stringsInitURI := env.fileURI("pkg/strings/init.lua")
	implURI := env.fileURI("pkg/strings/impl.lua")
	coreURI := env.fileURI("lua/plugin/core.lua")
	brokenURI := env.fileURI("broken.lua")

	tests := []struct {
		name            string
		symbol          string
		wantURIs        []string
		wantErrIs       error
		wantErrContains string
	}{
		{
			// The reference phase surfaces the call site through the
			// local that binds the require.
			name:     "required module member resolves to call site",
			symbol:   "util.add",
			wantURIs: []string{mainURI},
		},
		{
			name:     "require without parentheses binds the module too",
			symbol:   "strings.trim",
			wantURIs: []string{mainURI},
		},
		{
			name:     "module function resolves via its file",
			symbol:   "util.sub",
			wantURIs: []string{utilURI},
		},
		{
			// Lua has no visibility, so a local function still resolves.
			name:     "local function is still resolvable",
			symbol:   "util.clamp",
			wantURIs: []string{utilURI},
		},
		{
			name:     "colon method resolves to its definition",
			symbol:   "util.Point.length",
			wantURIs: []string{utilURI},
		},
		{
			name:     "dot method resolves to its definition",
			symbol:   "util.Point.new",
			wantURIs: []string{utilURI},
		},
		{
			name:     "method resolves without its module",
			symbol:   "Point.length",
			wantURIs: []string{utilURI},
		},
		{
			name:            "missing method returns not-found",
			symbol:          "util.Point.missing",
			wantErrContains: "no symbols found",
		},
		{
			// An init.lua names its directory, and the fields of the
			// table it returns are its definitions.
			name:     "init.lua re-export resolves to the init file",
			symbol:   "strings.pad",
			wantURIs: []string{stringsInitURI},
		},
		{
			name:     "init.lua definition resolves by the full module path",
			symbol:   "pkg.strings.trim",
			wantURIs: []string{stringsInitURI},
		},
		{
			name:     "nested module resolves by its dotted path",
			symbol:   "pkg.strings.impl.pad",
			wantURIs: []string{implURI},
		},
		{
			// Neovim puts every plugin's lua directory on package.path.
			name:     "neovim plugin module drops the lua directory",
			symbol:   "plugin.core.teardown",
			wantURIs: []string{coreURI},
		},
		{
			name:     "neovim plugin module resolves by its last segment",
			symbol:   "core.teardown",
			wantURIs: []string{coreURI},
		},
		{
			name:     "neovim plugin member resolves to call site",
			symbol:   "core.setup",
			wantURIs: []string{mainURI},
		},
		{
			name:     "homonymous module resolves by symbol name",
			symbol:   "util.mul",
			wantURIs: []string{otherUtilURI},
		},
		{
			name:     "homonymous module resolves by its full path",
			symbol:   "other.util.mul",
			wantURIs: []string{otherUtilURI},
		},
		{
			name:            "valid symbol in the wrong module returns not-found",
			symbol:          "other.util.sub",
			wantErrContains: "no symbols found",
		},
		{
			name:     "declaration before a syntax error still resolves",
			symbol:   "broken.stable",
			wantURIs: []string{brokenURI},
		},
		{
			name:            "missing symbol returns not-found",
			symbol:          "util.missing",
			wantErrContains: "no symbols found",
		},
		{
			name:      "name without dot returns ErrNoDot",
			symbol:    "JustAName",
			wantErrIs: syntaxapi.ErrNoDot,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := &recordingProgress{}
			matches, err := symbolresolve.Resolve(
				context.Background(), env.parser, env.qc,
				specIter(symbolresolve.Lua), tt.symbol, rec,
			)
			if tt.wantErrIs != nil {
				require.Error(t, err)
				assert.Truef(t, errors.Is(err, tt.wantErrIs),
					"want errors.Is(%v, %v)", err, tt.wantErrIs)
				return
			}
			if tt.wantErrContains != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErrContains)
				return
			}
			require.NoError(t, err)
			assert.NotEmpty(t, rec.events, "Resolve must report progress on success")
			assert.ElementsMatchf(t, tt.wantURIs, uriStrings(matches),
				"resolved URIs mismatch; matches=%+v", matches)
		})
	}
}

func TestListReferencesLuaE2E(t *testing.T) {
	t.Parallel()

	env := setupLuaEnv(t)
	got := listReferences(t, env.parser, env.qc, specIter(symbolresolve.Lua))

	for _, name := range []string{
		"util.add", "util.Point", "strings.trim", "core.setup",
		"util.sub", "util.clamp", "util.Point.new", "util.Point.length",
		"strings.pad", "pkg.strings.trim", "plugin.core.teardown",
		"other.util.mul", "broken.stable", "impl.pad",
	} {
		assert.Truef(t, got[name], "expected %q to be listed", name)
	}
	// Fields of tables no require binds are not module references.
	for _, name := range []string{"math.sqrt", "string.rep", "p.length"} {
		assert.Falsef(t, got[name], "%q must not be listed", name)
	}
}

func TestLuaModuleQualifier(t *testing.T) {
	t.Parallel()

	root, err := workspaceapi.ParseURI("file:///ws")
	require.NoError(t, err)
	qc := symbolresolve.QualifierContext{Root: root, Exists: func(string) bool { return false }}
	tests := []struct {
		uri  string
		want string
	}{
		{"file:///ws/util.lua", "util"},
		{"file:///ws/pkg/strings.lua", "pkg.strings"},
		{"file:///ws/pkg/strings/init.lua", "pkg.strings"},
		{"file:///ws/lua/plugin/core.lua", "plugin.core"},
		{"file:///ws/lua/plugin/init.lua", "plugin"},
		{"file:///ws/lua.lua", "lua"},
		{"file:///ws/init.lua", "init"},
		{"file:///elsewhere/lib/json.lua", "json"},
		{"file:///elsewhere/lib/init.lua", "lib"},
	}
	for _, tt := range tests {
		t.Run(tt.uri, func(t *testing.T) {
			assert.Equal(t, tt.want, symbolresolve.Lua.Qualifier(qc, tt.uri))
		})
	}
}

func setupLuaEnv(t *testing.T) *resolveEnv {
	t.Helper()

	root := t.TempDir()
	copyDirT(t, "testdata_lua", root)

	uri, err := workspaceapi.ParseURI("file://" + root)
	require.NoError(t, err)
	scheme, err := workspace.NewFileScheme(context.Background(), config.NopConfig(), uri)
	require.NoError(t, err)
	t.Cleanup(func() { _ = scheme.Close() })

	wd, err := os.Getwd()
	require.NoError(t, err)
	langDir := filepath.Join(wd, "..", "..", "syntax", "syntaxtest", "lua")
	files := grammarfixture.LibDir(t, langDir)
	require.Lenf(t, files, 6, "incomplete tree-sitter fixture %s", langDir)

	return &resolveEnv{
		root:   root,
		parser: treesitter.NewParser(scheme, &stubPkgManager{files: files}, uri),
		qc:     symbolresolve.NewQualifierContext(scheme, uri),
	}
}
