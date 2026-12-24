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
	"fmt"
	"path/filepath"

	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
)

// lualsStateDir holds what LuaLS writes on the workspace host: generated
// meta, logs, and the storage installed addons live in. It is "" when
// the data directory is unknown.
func lualsStateDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "luals")
}

// luaInitializeParams builds the InitializeParams for LuaLS. The langID,
// command, alternate_commands and env keys steer the host LSP shim; the
// rest is forwarded verbatim as LuaLS's initializationOptions.
//
// Three LuaLS behaviors shape the params:
//   - Given changeConfiguration, LuaLS sends settings changes through its
//     $/command notification, which Rune does not handle, instead of
//     writing them to .luarc.json. It is never set, nor is statusBar.
//   - LuaLS writes generated meta and logs into its install folder and
//     records that path in .luarc.json unless --metapath and --logpath
//     redirect them. The packaged lua-language-server adds both flags
//     from RUNE_LUALS_METAPATH and RUNE_LUALS_LOGPATH.
//   - LuaLS resolves ${addons} to <storagePath>/addonManager/addons.
//
// stylua, when found, formats instead of LuaLS. vimruntime, when known,
// lets a Neovim library resolve ${env:VIMRUNTIME}.
func luaInitializeParams(
	rootURI, server, stylua, stateDir, vimruntime string,
) (semanticapi.InitializeParams, error) {
	initOptions := map[string]any{
		"langID":  luaLanguageID,
		"command": server,
	}
	env := map[string]string{}
	if stateDir != "" {
		initOptions["storagePath"] = filepath.Join(stateDir, "storage")
		env["RUNE_LUALS_METAPATH"] = filepath.Join(stateDir, "meta")
		env["RUNE_LUALS_LOGPATH"] = filepath.Join(stateDir, "log")
	}
	if vimruntime != "" {
		env["VIMRUNTIME"] = vimruntime
	}
	if len(env) > 0 {
		initOptions["env"] = env
	}
	if stylua != "" {
		command := stylua + " --lsp"
		initOptions["alternate_commands"] = map[string]string{
			"textDocument/formatting":      command,
			"textDocument/rangeFormatting": command,
		}
	}
	initOptionsData, err := json.Marshal(initOptions)
	if err != nil {
		return semanticapi.InitializeParams{}, fmt.Errorf("marshal initialize options: %w", err)
	}

	// Completion items are advertised without snippetSupport, because
	// Rune inserts completion text verbatim.
	capabilities := map[string]any{
		"textDocument": map[string]any{
			"hover": map[string]any{
				"contentFormat": []string{"markdown", "plaintext"},
			},
			"definition":        map[string]any{"linkSupport": true},
			"typeDefinition":    map[string]any{"linkSupport": true},
			"implementation":    map[string]any{"linkSupport": true},
			"references":        map[string]any{},
			"documentSymbol":    map[string]any{"hierarchicalDocumentSymbolSupport": true},
			"completion":        map[string]any{},
			"signatureHelp":     map[string]any{},
			"formatting":        map[string]any{},
			"rangeFormatting":   map[string]any{},
			"rename":            map[string]any{"prepareSupport": true},
			"documentHighlight": map[string]any{},
			"inlayHint":         map[string]any{},
			"publishDiagnostics": map[string]any{
				"relatedInformation": true,
			},
			"codeAction": map[string]any{
				"codeActionLiteralSupport": map[string]any{
					"codeActionKind": map[string]any{
						"valueSet": []string{"quickfix", "refactor.rewrite", "source"},
					},
				},
			},
			"foldingRange": map[string]any{
				"lineFoldingOnly": false,
			},
			"selectionRange": map[string]any{},
			"semanticTokens": map[string]any{
				"requests": map[string]any{
					"full":  true,
					"range": true,
				},
				"tokenTypes": []string{
					"namespace", "type", "class",
					"enum", "interface", "struct",
					"typeParameter", "parameter",
					"variable", "property",
					"enumMember", "event",
					"function", "method", "macro",
					"keyword", "modifier",
					"comment", "string", "number",
					"regexp", "operator",
					"decorator", "label",
				},
				"tokenModifiers": []string{
					"declaration", "definition",
					"readonly", "static",
					"deprecated", "abstract",
					"async", "modification",
					"documentation",
					"defaultLibrary",
				},
				"formats": []string{"relative"},
			},
		},
		"workspace": map[string]any{
			"symbol": map[string]any{},
			"workspaceEdit": map[string]any{
				"documentChanges": true,
			},
			"configuration":    true,
			"applyEdit":        true,
			"workspaceFolders": true,
			"fileOperations": map[string]any{
				"didRename": true,
			},
		},
		"window": map[string]any{
			"workDoneProgress": true,
			"showMessage":      map[string]any{},
			"showDocument": map[string]any{
				"support": true,
			},
		},
	}
	capabilitiesData, err := json.Marshal(capabilities)
	if err != nil {
		return semanticapi.InitializeParams{}, fmt.Errorf("marshal capabilities: %w", err)
	}

	return semanticapi.InitializeParams{
		RootURI:           rootURI,
		Capabilities:      json.RawMessage(capabilitiesData),
		InitializeOptions: json.RawMessage(initOptionsData),
		Trace:             semanticapi.TraceValueOff,
	}, nil
}
