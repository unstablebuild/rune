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
	"log/slog"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
)

// goplsDebugOptions controls gopls debug instrumentation. All fields are
// optional; the zero value keeps gopls's normal stderr logging.
type goplsDebugOptions struct {
	// RPCTrace adds `-rpc.trace` to the gopls command, causing gopls to
	// log every JSON-RPC message it sends/receives.
	RPCTrace bool
	// LogFile adds `-logfile=PATH` to the gopls command. The literal
	// "auto" makes gopls write to a per-pid file under $TMPDIR.
	LogFile string
	// DebugAddr adds `-debug=ADDR` to the gopls command, enabling the
	// gopls HTTP debug endpoint (pprof, /rpc, /cache, /session/*, …) at
	// http://ADDR/. Example: "localhost:6060".
	DebugAddr string
	LogLevel  string
	// Trace sets the InitializeParams.trace value, which controls
	// $/logTrace messages from the server. Valid values are "off",
	// "messages", and "verbose".
	Trace semanticapi.TraceValue
}

// goplsReservedKeys are Rune routing fields. Rune strips them from the
// options before the request reaches gopls, so a user map must not clobber
// them. A user who wants another gopls binary sets lsp_path instead of
// command. env and alternate_commands launch the server process: Rune
// applies env values itself and rejects non-string ones, and
// alternate_commands may spawn extra servers, so neither is forwarded to
// gopls folder options.
var goplsReservedKeys = map[string]bool{
	"langID":             true,
	"command":            true,
	"env":                true,
	"alternate_commands": true,
}

func goplsInitializeParams(
	rootURI string, dbg goplsDebugOptions, binPath string, userSettings map[string]any,
) (semanticapi.InitializeParams, error) {
	command := goplsCommand(dbg, binPath)
	initOptions := map[string]any{
		"langID":         "go",
		"command":        command,
		"semanticTokens": true,
		"codelenses": map[string]any{
			"gc_details":         true,
			"generate":           true,
			"regenerate_cgo":     true,
			"run_govulncheck":    true,
			"test":               true,
			"tidy":               true,
			"upgrade_dependency": true,
			"vendor":             true,
		},
		"hints": map[string]any{
			"assignVariableTypes":    true,
			"compositeLiteralFields": true,
			"compositeLiteralTypes":  true,
			"constantValues":         true,
			"functionTypeParameters": true,
			"parameterNames":         true,
			"rangeVariableTypes":     true,
		},
	}

	// User keys win over the defaults, except the reserved ones. A user
	// map merges key by key into a default map, so one entry can flip
	// without replacing the rest.
	for k, v := range userSettings {
		if goplsReservedKeys[k] {
			continue
		}
		defaultMap, hasDefault := initOptions[k].(map[string]any)
		if !hasDefault {
			initOptions[k] = v
			continue
		}
		userMap, isMap := v.(map[string]any)
		if !isMap {
			// A scalar where Rune's default is a map would replace the
			// whole map with something gopls cannot read, silently
			// dropping every default. Keep the defaults and say so.
			slog.Warn("gopls setting ignored: expected a map",
				"setting", k)
			continue
		}
		merged := make(map[string]any, len(defaultMap)+len(userMap))
		for dk, dv := range defaultMap {
			merged[dk] = dv
		}
		for uk, uv := range userMap {
			if _, ok := uv.(bool); !ok {
				// gopls rejects a whole bool map when one value is not a
				// bool, which would silently drop every hint or lens.
				// Drop the invalid entry instead and say so.
				slog.Warn("gopls setting ignored: expected a bool",
					"setting", k, "entry", uk)
				continue
			}
			merged[uk] = uv
		}
		initOptions[k] = merged
	}

	initOptionsData, err := json.Marshal(initOptions)
	if err != nil {
		return semanticapi.InitializeParams{}, fmt.Errorf("marshal initialize options: %w", err)
	}

	capabilities := map[string]any{
		"textDocument": map[string]any{
			"implementation": map[string]any{
				"linkSupport": true,
			},
			"completion":     map[string]any{},
			"hover":          map[string]any{},
			"signatureHelp":  map[string]any{},
			"definition":     map[string]any{},
			"declaration":    map[string]any{},
			"typeDefinition": map[string]any{},
			"references":     map[string]any{},
			"documentSymbol": map[string]any{},
			"formatting":     map[string]any{},
			"rename": map[string]any{
				"prepareSupport": true,
			},
			"codeAction": map[string]any{
				"codeActionLiteralSupport": map[string]any{
					"codeActionKind": map[string]any{
						"valueSet": []string{
							"quickfix",
							"refactor",
							"refactor.extract",
							"refactor.inline",
							"refactor.rewrite",
							"source",
							"source.organizeImports",
							"source.fixAll",
						},
					},
				},
			},
			"codeLens": map[string]any{},
			"foldingRange": map[string]any{
				"lineFoldingOnly": false,
			},
			"selectionRange":    map[string]any{},
			"documentHighlight": map[string]any{},
			"callHierarchy":     map[string]any{},
			"inlayHint":         map[string]any{},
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
			"symbol": map[string]any{
				"symbolKind": map[string]any{
					"valueSet": []int{
						int(semanticapi.SymbolKindFile),
						int(semanticapi.SymbolKindModule),
						int(semanticapi.SymbolKindNamespace),
						int(semanticapi.SymbolKindPackage),
						int(semanticapi.SymbolKindClass),
						int(semanticapi.SymbolKindMethod),
						int(semanticapi.SymbolKindProperty),
						int(semanticapi.SymbolKindField),
						int(semanticapi.SymbolKindConstructor),
						int(semanticapi.SymbolKindEnum),
						int(semanticapi.SymbolKindInterface),
						int(semanticapi.SymbolKindFunction),
						int(semanticapi.SymbolKindVariable),
						int(semanticapi.SymbolKindConstant),
						int(semanticapi.SymbolKindString),
						int(semanticapi.SymbolKindNumber),
						int(semanticapi.SymbolKindBoolean),
						int(semanticapi.SymbolKindArray),
						int(semanticapi.SymbolKindObject),
						int(semanticapi.SymbolKindKey),
						int(semanticapi.SymbolKindNull),
						int(semanticapi.SymbolKindEnumMember),
						int(semanticapi.SymbolKindStruct),
						int(semanticapi.SymbolKindEvent),
						int(semanticapi.SymbolKindOperator),
						int(semanticapi.SymbolKindTypeParameter),
					},
				},
			},
			"diagnostics": map[string]any{},
			"workspaceEdit": map[string]any{
				"documentChanges": true,
			},
			"configuration": true,
		},
		"window": map[string]any{
			"workDoneProgress": true,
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
		Trace:             dbg.Trace,
	}, nil
}

// goplsCommand builds the gopls invocation. Debug flags are top-level
// flags on the gopls binary itself and must appear *before* the `serve`
// subcommand; placing them after `serve` makes gopls exit with status 2.
//
// binPath overrides the binary location. When empty, the bare name
// "gopls" is used and the executor must resolve it through $PATH.
func goplsCommand(dbg goplsDebugOptions, binPath string) string {
	bin := binPath
	if bin == "" {
		bin = "gopls"
	}
	parts := []string{bin}
	if dbg.RPCTrace {
		parts = append(parts, "-rpc.trace")
	}
	if dbg.LogFile != "" {
		parts = append(parts, "-logfile="+dbg.LogFile)
	}
	if dbg.DebugAddr != "" {
		parts = append(parts, "-debug="+dbg.DebugAddr)
	}
	switch dbg.LogLevel {
	case "debug":
		parts = append(parts, "-v")
	case "trace":
		parts = append(parts, "-vv")
	}
	parts = append(parts, "serve")
	return strings.Join(parts, " ")
}
