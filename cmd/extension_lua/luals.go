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
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"google.golang.org/grpc/status"
	"unstable.build/rune/internal/extension/langext"
)

// configChange is one entry of LuaLS's lua.setConfig command. Action is
// "add" (append to a list), "set" or "prop" (set Prop of an object);
// LuaLS has no remove.
type configChange struct {
	Key    string `json:"key"`
	Action string `json:"action"`
	Prop   string `json:"prop,omitempty"`
	Value  any    `json:"value"`
	URI    string `json:"uri"`
}

// psiNode is a node of LuaLS's $/psi/view syntax tree.
type psiNode struct {
	Name     string    `json:"name"`
	Children []psiNode `json:"children"`
}

// lualsClient sends LuaLS's own requests to the server of one project
// root. Targeting the root keeps a nested project's settings out of its
// parent's .luarc.json: a server applies lua.setConfig to every folder
// containing the changed URI.
type lualsClient struct {
	lsp semanticapi.LSP
}

// lualsServerID addresses the LuaLS server rooted at root.
func lualsServerID(root langext.Root) string {
	return luaLanguageID + "@" + root.URI
}

func (c lualsClient) request(
	ctx context.Context, root langext.Root, method string, params any,
) (json.RawMessage, error) {
	data, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshal %s params: %w", method, err)
	}
	raw, err := c.lsp.ExecuteRequest(ctx, semanticapi.ExecuteRequestParams{
		Method: method, Params: data, ServerID: lualsServerID(root),
	})
	if err != nil {
		msg := lspErrorMessage(err)
		if strings.Contains(msg, "no language server") {
			return nil, fmt.Errorf("the Lua language server is not running for %s; open a Lua file first", root.Dir)
		}
		return nil, fmt.Errorf("%s: %s", method, msg)
	}
	return raw, nil
}

// command runs a LuaLS workspace command and returns its result.
func (c lualsClient) command(
	ctx context.Context, root langext.Root, command string, args ...any,
) (json.RawMessage, error) {
	return c.request(ctx, root, "workspace/executeCommand", map[string]any{
		"command": command, "arguments": args,
	})
}

// getConfig returns the effective value of key for root.
func (c lualsClient) getConfig(ctx context.Context, root langext.Root, key string) (json.RawMessage, error) {
	return c.command(ctx, root, "lua.getConfig", map[string]string{"key": key, "uri": root.URI})
}

// getList returns the string entries of the list setting key.
func (c lualsClient) getList(ctx context.Context, root langext.Root, key string) ([]string, error) {
	raw, err := c.getConfig(ctx, root, key)
	if err != nil {
		return nil, err
	}
	var list []string
	if isNull(raw) {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("%s is not a list of strings: %s", key, raw)
	}
	return list, nil
}

// setConfig applies changes to root's settings, which LuaLS writes to
// the root's .luarc.json. A change without a URI targets root.
func (c lualsClient) setConfig(ctx context.Context, root langext.Root, changes ...configChange) error {
	args := make([]any, len(changes))
	for i, ch := range changes {
		if ch.URI == "" {
			ch.URI = root.URI
		}
		args[i] = ch
	}
	_, err := c.command(ctx, root, "lua.setConfig", args...)
	return err
}

// removeFromList drops values from the list setting key, which LuaLS
// can only do by setting the whole list. It returns the values that were
// present.
func (c lualsClient) removeFromList(
	ctx context.Context, root langext.Root, key string, values []string,
) ([]string, error) {
	list, err := c.getList(ctx, root, key)
	if err != nil {
		return nil, err
	}
	var removed []string
	kept := []string{}
	for _, v := range list {
		if slices.Contains(values, v) {
			removed = append(removed, v)
			continue
		}
		kept = append(kept, v)
	}
	if len(removed) == 0 {
		return nil, nil
	}
	return removed, c.setConfig(ctx, root, configChange{Key: key, Action: "set", Value: kept})
}

// psiView returns LuaLS's syntax tree of the file at uri, or nil when
// LuaLS does not know the file.
func (c lualsClient) psiView(ctx context.Context, root langext.Root, uri string) (*psiNode, error) {
	raw, err := c.request(ctx, root, "$/psi/view", map[string]string{"uri": uri})
	if err != nil {
		return nil, err
	}
	if isNull(raw) {
		return nil, nil
	}
	var view struct {
		Data psiNode `json:"data"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		return nil, fmt.Errorf("decode syntax tree: %w", err)
	}
	return &view.Data, nil
}

func isNull(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null"
}

// lspErrorMessage extracts the server-reported message, which gRPC's
// status rendering ("rpc error: code = Unknown desc = ...") buries.
func lspErrorMessage(err error) string {
	if s, ok := status.FromError(err); ok {
		return s.Message()
	}
	return err.Error()
}
