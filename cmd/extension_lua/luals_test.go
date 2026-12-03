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
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"unstable.build/rune/internal/extension/langext"
)

var gameRoot = langext.Root{Dir: "/ws/game", URI: "file:///ws/game"}

func TestLualsClientTargetsTheRootsServer(t *testing.T) {
	lsp := newRequestLSP(map[string][]answer{"lua.getConfig": {{raw: `"LuaJIT"`}}})
	raw, err := lualsClient{lsp: lsp}.getConfig(t.Context(), gameRoot, runtimeKey)
	require.NoError(t, err)
	assert.JSONEq(t, `"LuaJIT"`, string(raw))

	reqs := lsp.recorded()
	require.Len(t, reqs, 1)
	assert.Equal(t, "lua@file:///ws/game", reqs[0].serverID)
	assert.Equal(t, "workspace/executeCommand", reqs[0].method)
	require.Len(t, reqs[0].arguments, 1)
	assert.JSONEq(t, `{"key":"Lua.runtime.version","uri":"file:///ws/game"}`, string(reqs[0].arguments[0]))
}

func TestLualsClientSetConfigDefaultsToTheRoot(t *testing.T) {
	lsp := newRequestLSP(map[string][]answer{"lua.setConfig": {{raw: `null`}}})
	err := lualsClient{lsp: lsp}.setConfig(t.Context(), gameRoot,
		configChange{Key: globalsKey, Action: "add", Value: "love"},
		configChange{Key: "Lua.runtime.special", Action: "prop", Prop: "include", Value: "require", URI: "file:///ws/game/src"},
	)
	require.NoError(t, err)
	assert.Equal(t, []configChange{
		{Key: globalsKey, Action: "add", Value: "love", URI: "file:///ws/game"},
		{Key: "Lua.runtime.special", Action: "prop", Prop: "include", Value: "require", URI: "file:///ws/game/src"},
	}, lsp.changesSent(t))
}

func TestLualsClientGetList(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []string
		wantErr string
	}{
		{"a list", `["love", "game_state"]`, []string{"love", "game_state"}, ""},
		{"unset", `null`, nil, ""},
		{"not a list", `"love"`, nil, "is not a list of strings"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lsp := newRequestLSP(map[string][]answer{"lua.getConfig": {{raw: tt.raw}}})
			got, err := lualsClient{lsp: lsp}.getList(t.Context(), gameRoot, globalsKey)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestLualsClientRemoveFromList(t *testing.T) {
	tests := []struct {
		name        string
		remove      []string
		wantRemoved []string
		wantSet     []configChange
	}{
		{
			name:        "sets the list without the values",
			remove:      []string{"b", "z"},
			wantRemoved: []string{"b"},
			wantSet: []configChange{{
				Key: globalsKey, Action: "set", Value: []any{"a", "c"}, URI: "file:///ws/game",
			}},
		},
		{
			name:   "leaves a list without them alone",
			remove: []string{"z"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lsp := newRequestLSP(map[string][]answer{
				"lua.getConfig": {{raw: `["a","b","c"]`}},
				"lua.setConfig": {{raw: `null`}},
			})
			removed, err := lualsClient{lsp: lsp}.removeFromList(t.Context(), gameRoot, globalsKey, tt.remove)
			require.NoError(t, err)
			assert.Equal(t, tt.wantRemoved, removed)
			assert.Equal(t, tt.wantSet, lsp.changesSent(t))
		})
	}
}

func TestLualsClientRequestErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "no server for the root",
			err:  status.Error(codes.Unknown, "no language server for lua@file:///ws/game"),
			want: "the Lua language server is not running for /ws/game; open a Lua file first",
		},
		{
			name: "the server's own message",
			err:  status.Error(codes.Unknown, "unknown command"),
			want: "workspace/executeCommand: unknown command",
		},
		{
			name: "a plain error",
			err:  errors.New("closed"),
			want: "workspace/executeCommand: closed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lsp := newRequestLSP(map[string][]answer{"lua.reloadFFIMeta": {{err: tt.err}}})
			_, err := lualsClient{lsp: lsp}.command(t.Context(), gameRoot, "lua.reloadFFIMeta")
			assert.EqualError(t, err, tt.want)
		})
	}
}

func TestLualsClientPsiView(t *testing.T) {
	lsp := newRequestLSP(map[string][]answer{"$/psi/view": {
		{raw: `{"data":{"name":"main@[0:0]","children":[{"name":"local@[0:0]","children":[]}]}}`},
		{raw: `null`},
	}})
	c := lualsClient{lsp: lsp}
	tree, err := c.psiView(t.Context(), gameRoot, "file:///ws/game/main.lua")
	require.NoError(t, err)
	assert.Equal(t, &psiNode{Name: "main@[0:0]", Children: []psiNode{{Name: "local@[0:0]", Children: []psiNode{}}}}, tree)
	var params map[string]string
	require.NoError(t, json.Unmarshal(lsp.recorded()[0].params, &params))
	assert.Equal(t, map[string]string{"uri": "file:///ws/game/main.lua"}, params)

	tree, err = c.psiView(t.Context(), gameRoot, "file:///ws/game/other.lua")
	require.NoError(t, err)
	assert.Nil(t, tree, "an unloaded file has no tree")
}
