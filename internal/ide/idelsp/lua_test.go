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

//go:build e2e

package idelsp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
)

// pinnedLuaLSVersion is the LuaLS release rune-language-lua ships. The
// expectations below are exact for it.
const pinnedLuaLSVersion = "3.19.2"

// findLuaTool resolves name on PATH or in the installed lua package,
// returning "" when it is absent.
func findLuaTool(name string) string {
	if bin, err := exec.LookPath(name); err == nil {
		return bin
	}
	home := os.Getenv("HOME")
	for _, bin := range []string{
		filepath.Join(home, ".rune", "lib", "lua", "bin", name),
		filepath.Join(home, ".rune", "bin", name),
	} {
		if _, err := os.Stat(bin); err == nil {
			return bin
		}
	}
	return ""
}

// findLuaLS locates lua-language-server or skips, and fails when the
// one found diverges from the distributed pin.
func findLuaLS(t *testing.T) string {
	t.Helper()
	bin := findLuaTool("lua-language-server")
	if bin == "" {
		t.Skip("lua-language-server not found, skipping lua e2e test")
	}
	out, err := exec.Command(bin, "--version").CombinedOutput()
	require.NoError(t, err, "lua-language-server --version: %s", out)
	require.Contains(t, string(out), pinnedLuaLSVersion,
		"lua-language-server diverges from the distributed pin; update the pin "+
			"and e2e expectations together")
	return bin
}

// luaInitParams advertises what rune-language-lua's extension does on
// top of the common capabilities: answering workspace/configuration,
// applying edits LuaLS asks for, and taking renames so LuaLS can
// rewrite require paths.
func luaInitParams(t *testing.T, root string) semanticapi.InitializeParams {
	t.Helper()
	params := autoInitParams("file://" + root)
	var caps map[string]any
	require.NoError(t, json.Unmarshal(params.Capabilities, &caps))
	ws := caps["workspace"].(map[string]any)
	ws["configuration"] = true
	ws["applyEdit"] = true
	ws["workspaceFolders"] = true
	ws["fileOperations"] = map[string]any{"didRename": true}
	caps["window"].(map[string]any)["showMessage"] = map[string]any{}
	raw, err := json.Marshal(caps)
	require.NoError(t, err)
	params.Capabilities = raw
	params.WorkspaceFolders = []semanticapi.WorkspaceFolder{
		{URI: "file://" + root, Name: filepath.Base(root)},
	}
	return params
}

// setupLuaManager drives a real LuaLS through the Manager against the
// Lua fixture, started the way the package's shim starts it: with its
// generated meta and logs outside the install folder. StyLua serves
// formatting through an alternate command when it is installed.
// main.lua and util.lua are opened through the editor-event path.
func setupLuaManager(
	t *testing.T, ctx context.Context, cb *testCallback,
) (mgr *Manager, root string, stylua string) {
	t.Helper()
	luals := findLuaLS(t)
	stylua = findLuaTool("stylua")

	root = setupTestWorkspace(t, filepath.Join("testdata", "lua"))
	state := t.TempDir()
	uri := makeURI(t, "file://"+root)
	scheme := newTestScheme()
	mgr = New(uri, scheme, scheme, &stubPkgManager{bin: luals}, nil, nil, Config{
		Callback:           cb,
		MaxRetries:         1,
		NoInitializeServer: true,
		InitializeTimeout:  30 * time.Second,
	})
	t.Cleanup(func() { _ = mgr.Close() })

	opts := map[string]any{
		"langID": "lua",
		"command": luals +
			" --metapath=" + filepath.Join(state, "meta") +
			" --logpath=" + filepath.Join(state, "log"),
	}
	if stylua != "" {
		opts["alternate_commands"] = map[string]string{
			"textDocument/formatting":      stylua + " --lsp",
			"textDocument/rangeFormatting": stylua + " --lsp",
		}
	}
	params := luaInitParams(t, root)
	var err error
	params.InitializeOptions, err = json.Marshal(opts)
	require.NoError(t, err)
	_, err = mgr.Initialize(ctx, params)
	require.NoError(t, err)

	for _, name := range []string{"util.lua", "main.lua"} {
		content, err := os.ReadFile(filepath.Join(root, name))
		require.NoError(t, err)
		require.NoError(t, mgr.handle(textapi.Event{
			Type:    textapi.EventTypeOpen,
			URI:     makeURI(t, "file://"+filepath.Join(root, name)),
			Content: string(content),
		}))
	}
	waitForLuaReady(t, ctx, mgr, root)
	return mgr, root, stylua
}

// waitForLuaReady polls LuaLS until it resolves util.add across the
// require, so assertions do not race its workspace load.
func waitForLuaReady(t *testing.T, ctx context.Context, mgr *Manager, root string) {
	t.Helper()
	main := filepath.Join(root, "main.lua")
	call := locateTSPosition(t, main, "util.add(", "add(")
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		res, err := mgr.Definition(ctx, semanticapi.DefinitionParams{
			TextDocument: semanticapi.TextDocumentIdentifier{URI: "file://" + main},
			Position:     call,
		})
		if err == nil {
			for _, l := range tsLocations(res) {
				if strings.HasSuffix(l.URI, "/util.lua") {
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("context cancelled waiting for LuaLS: %v", ctx.Err())
		case <-time.After(300 * time.Millisecond):
		}
	}
	t.Fatal("timed out waiting for LuaLS to become ready")
}

// editTexts maps the base name of every file a workspace edit touches
// to the texts it inserts there.
func editTexts(edit semanticapi.WorkspaceEdit) map[string][]string {
	out := map[string][]string{}
	for uri, edits := range edit.Changes {
		for _, e := range edits {
			out[filepath.Base(uri)] = append(out[filepath.Base(uri)], e.NewText)
		}
	}
	for _, dc := range edit.DocumentChanges {
		if dc.TextDocumentEdit == nil {
			continue
		}
		name := filepath.Base(dc.TextDocumentEdit.TextDocument.URI)
		for _, e := range dc.TextDocumentEdit.Edits {
			out[name] = append(out[name], e.NewText)
		}
	}
	return out
}

func TestE2ELua(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	cb := &testCallback{
		onShowMessageRequest: func(p semanticapi.ShowMessageRequestParams) *semanticapi.MessageActionItem {
			if len(p.Actions) == 0 {
				return nil
			}
			return &p.Actions[0]
		},
	}
	mgr, root, stylua := setupLuaManager(t, ctx, cb)
	uriOf := func(name string) string { return "file://" + filepath.Join(root, name) }
	utilURI, mainURI := uriOf("util.lua"), uriOf("main.lua")
	addDef := locateTSPosition(t, filepath.Join(root, "util.lua"), "function M.add(", "add(")
	addCall := locateTSPosition(t, filepath.Join(root, "main.lua"), "util.add(", "add(")
	vimRef := locateTSPosition(t, filepath.Join(root, "main.lua"), "vim.notify", "vim")

	// applyEditsSince returns the edits LuaLS asked Rune to apply after
	// the n-th one.
	applyEditsSince := func(n int) []semanticapi.ApplyWorkspaceEditParams {
		cb.mu.Lock()
		defer cb.mu.Unlock()
		return append([]semanticapi.ApplyWorkspaceEditParams(nil), cb.applyEdits[n:]...)
	}
	applyEditCount := func() int {
		cb.mu.Lock()
		defer cb.mu.Unlock()
		return len(cb.applyEdits)
	}
	undefinedVim := func() *semanticapi.Diagnostic {
		for _, d := range cb.PublishedDiagnostics(mainURI) {
			if d.Code == "undefined-global" && strings.Contains(d.Message, "vim") {
				return &d
			}
		}
		return nil
	}

	tests := []struct {
		name string
		fn   func(t *testing.T)
	}{
		{
			name: "Hover shows the util.add documentation",
			fn: func(t *testing.T) {
				h, err := mgr.Hover(ctx, semanticapi.HoverParams{
					TextDocument: semanticapi.TextDocumentIdentifier{URI: mainURI},
					Position:     addCall,
				})
				require.NoError(t, err)
				require.NotNil(t, h)
				assert.Contains(t, h.Contents.Value, "function M.add(a: number, b: number)")
				assert.Contains(t, h.Contents.Value, "Adds two numbers.")
			},
		},
		{
			name: "Definition follows the require into util.lua",
			fn: func(t *testing.T) {
				res, err := mgr.Definition(ctx, semanticapi.DefinitionParams{
					TextDocument: semanticapi.TextDocumentIdentifier{URI: mainURI},
					Position:     addCall,
				})
				require.NoError(t, err)
				locs := tsLocations(res)
				require.NotEmpty(t, locs)
				assert.Equal(t, utilURI, locs[0].URI)
				assert.Equal(t, addDef.Line, locs[0].Range.Start.Line)
			},
		},
		{
			name: "References span the requiring files",
			fn: func(t *testing.T) {
				locs, err := mgr.References(ctx, semanticapi.ReferenceParams{
					TextDocument: semanticapi.TextDocumentIdentifier{URI: utilURI},
					Position:     addDef,
					Context:      semanticapi.ReferenceContext{IncludeDeclaration: true},
				})
				require.NoError(t, err)
				files := map[string]bool{}
				for _, l := range locs {
					files[filepath.Base(l.URI)] = true
				}
				assert.True(t, files["util.lua"], "declaration")
				assert.True(t, files["main.lua"], "caller")
				assert.True(t, files["app.lua"], "closed caller")
			},
		},
		{
			name: "Rename add rewrites every caller",
			fn: func(t *testing.T) {
				edit, err := mgr.Rename(ctx, semanticapi.RenameParams{
					TextDocument: semanticapi.TextDocumentIdentifier{URI: utilURI},
					Position:     addDef,
					NewName:      "sum",
				})
				require.NoError(t, err)
				require.NotNil(t, edit)
				texts := editTexts(*edit)
				assert.Equal(t, []string{"sum"}, texts["util.lua"])
				assert.Equal(t, []string{"sum"}, texts["main.lua"])
				assert.Equal(t, []string{"sum"}, texts["app.lua"])
			},
		},
		{
			name: "Completion after util. offers its functions",
			fn: func(t *testing.T) {
				orig, err := os.ReadFile(filepath.Join(root, "main.lua"))
				require.NoError(t, err)
				base := strings.TrimRight(string(orig), "\n") + "\n"
				probe := base + "util.\n"
				require.NoError(t, mgr.DidChange(ctx, semanticapi.DidChangeTextDocumentParams{
					TextDocument:   semanticapi.VersionedTextDocumentIdentifier{URI: mainURI, Version: 5},
					ContentChanges: []semanticapi.TextDocumentContentChangeEvent{{Text: probe}},
				}))
				res, err := mgr.Completion(ctx, semanticapi.CompletionParams{
					TextDocument: semanticapi.TextDocumentIdentifier{URI: mainURI},
					Position: semanticapi.Position{
						Line: uint32(strings.Count(base, "\n")), Character: 5,
					},
				})
				require.NoError(t, err)
				labels := make([]string, len(res.Items))
				for i, it := range res.Items {
					labels[i] = it.Label
				}
				assert.Contains(t, labels, "add(a, b)")
				assert.Contains(t, labels, "point(x, y)")
				require.NoError(t, mgr.DidChange(ctx, semanticapi.DidChangeTextDocumentParams{
					TextDocument:   semanticapi.VersionedTextDocumentIdentifier{URI: mainURI, Version: 6},
					ContentChanges: []semanticapi.TextDocumentContentChangeEvent{{Text: string(orig)}},
				}))
			},
		},
		{
			name: "Diagnostics flag the undefined vim global",
			fn: func(t *testing.T) {
				require.Eventually(t, func() bool { return undefinedVim() != nil },
					60*time.Second, 200*time.Millisecond,
					"LuaLS must push undefined-global for vim")
				d := undefinedVim()
				assert.Equal(t, vimRef.Line, d.Range.Start.Line)
			},
		},
		{
			name: "Quick fix marks vim as a defined global in .luarc.json",
			fn: func(t *testing.T) {
				require.Eventually(t, func() bool { return undefinedVim() != nil },
					60*time.Second, 200*time.Millisecond)
				diag := *undefinedVim()
				actions, err := mgr.CodeAction(ctx, semanticapi.CodeActionParams{
					TextDocument: semanticapi.TextDocumentIdentifier{URI: mainURI},
					Range:        semanticapi.Range{Start: vimRef, End: vimRef},
					Context: semanticapi.CodeActionContext{
						Diagnostics: []semanticapi.Diagnostic{diag},
						Only:        []semanticapi.CodeActionKind{"quickfix"},
					},
				})
				require.NoError(t, err)
				var mark *semanticapi.CodeAction
				var titles []string
				for _, a := range actions {
					if a.CodeAction == nil {
						continue
					}
					titles = append(titles, a.CodeAction.Title)
					if strings.Contains(a.CodeAction.Title, "Mark `vim` as defined global") {
						mark = a.CodeAction
					}
				}
				require.NotNil(t, mark, "quick fixes: %q", titles)
				require.NotNil(t, mark.Command)

				_, err = mgr.ExecuteCommand(ctx, semanticapi.ExecuteCommandParams{
					Command:   mark.Command.Command,
					Arguments: mark.Command.Arguments,
				})
				require.NoError(t, err)
				require.Eventually(t, func() bool {
					data, err := os.ReadFile(filepath.Join(root, ".luarc.json"))
					return err == nil && strings.Contains(string(data), `"vim"`)
				}, 10*time.Second, 100*time.Millisecond, ".luarc.json must list vim")
				data, err := os.ReadFile(filepath.Join(root, ".luarc.json"))
				require.NoError(t, err)
				assert.Contains(t, string(data), "Lua 5.4", "existing settings must survive")
			},
		},
		{
			name: "autoRequire asks for the module name and inserts the require",
			fn: func(t *testing.T) {
				before := applyEditCount()
				_, err := mgr.ExecuteCommand(ctx, semanticapi.ExecuteCommandParams{
					Command: "lua.autoRequire",
					Arguments: []json.RawMessage{mustJSON(t, map[string]string{
						"uri":    uriOf("app.lua"),
						"target": uriOf("lib/strings.lua"),
						"name":   "strings",
					})},
				})
				require.NoError(t, err)
				var inserted []string
				require.Eventually(t, func() bool {
					for _, e := range applyEditsSince(before) {
						inserted = append(inserted, editTexts(e.Edit)["app.lua"]...)
					}
					return len(inserted) > 0
				}, 10*time.Second, 100*time.Millisecond, "LuaLS must insert the require")
				require.Len(t, inserted, 1)
				assert.Regexp(t, `^local strings = require\("(lib\.)?strings"\)\n$`, inserted[0])
			},
		},
		{
			name: "Formatting runs StyLua",
			fn: func(t *testing.T) {
				if stylua == "" {
					t.Skip("stylua not found")
				}
				content, err := os.ReadFile(filepath.Join(root, "ugly.lua"))
				require.NoError(t, err)
				require.NoError(t, mgr.handle(textapi.Event{
					Type:    textapi.EventTypeOpen,
					URI:     makeURI(t, uriOf("ugly.lua")),
					Content: string(content),
				}))
				edits, err := mgr.Formatting(ctx, semanticapi.DocumentFormattingParams{
					TextDocument: semanticapi.TextDocumentIdentifier{URI: uriOf("ugly.lua")},
					Options:      semanticapi.FormattingOptions{TabSize: 4, InsertSpaces: false},
				})
				require.NoError(t, err)
				assert.Equal(t, "local x = { 1, 2, 3 }\nreturn x",
					strings.TrimSpace(applyASCIIEdits(string(content), edits)))
			},
		},
		{
			// .luarc.json ignores _integration, whose files LuaLS still
			// analyzes once asked about them, so the tools answer from
			// that seed.
			name: "SymbolToolsAnswerFromIgnoredSeed",
			fn: func(t *testing.T) {
				add := locateIn(t, filepath.Join(root, "util.lua"), "function M.add(a, b)", "add")
				call := locateIn(t, filepath.Join(root, "main.lua"), "util.add(1, 2)", "add")
				assertSymbolToolsAnswer(t, ctx, mgr, root, []string{"lua"},
					"util.add", filepath.Join("_integration", "smoke.lua"), []symbolToolCase{
						{tool: "find_definition", want: []string{fmt.Sprintf("util.lua:%d", add.Line+1)}},
						{tool: "find_implementations", want: []string{fmt.Sprintf("util.lua:%d", add.Line+1)}},
						{tool: "find_references", want: []string{
							fmt.Sprintf("main.lua:%d:local total = util.add(1, 2)", call.Line+1),
						}},
						{tool: "describe_symbol", want: []string{"function M.add(a: number, b: number)"}},
					})
			},
		},
		{
			// Last: it moves util.lua.
			name: "DidRenameFiles rewrites the require path",
			fn: func(t *testing.T) {
				before := applyEditCount()
				oldPath := filepath.Join(root, "util.lua")
				newPath := filepath.Join(root, "lib", "util.lua")
				require.NoError(t, os.Rename(oldPath, newPath))
				require.NoError(t, mgr.DidRenameFiles(ctx, semanticapi.RenameFilesParams{
					Files: []semanticapi.FileRename{{OldURI: "file://" + oldPath, NewURI: "file://" + newPath}},
				}))
				var rewritten map[string][]string
				require.Eventually(t, func() bool {
					rewritten = map[string][]string{}
					for _, e := range applyEditsSince(before) {
						for name, texts := range editTexts(e.Edit) {
							rewritten[name] = append(rewritten[name], texts...)
						}
					}
					return len(rewritten) > 0
				}, 20*time.Second, 100*time.Millisecond, "LuaLS must offer to rewrite the requires")
				assert.Equal(t, []string{`"lib.util"`}, rewritten["main.lua"])
				assert.Equal(t, []string{`"lib.util"`}, rewritten["app.lua"])
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, tt.fn)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return data
}

// applyASCIIEdits applies non-overlapping edits to an ASCII text,
// whose LSP characters are bytes.
func applyASCIIEdits(text string, edits []semanticapi.TextEdit) string {
	lineStarts := []int{0}
	for i, c := range text {
		if c == '\n' {
			lineStarts = append(lineStarts, i+1)
		}
	}
	offset := func(p semanticapi.Position) int {
		if int(p.Line) >= len(lineStarts) {
			return len(text)
		}
		return min(lineStarts[p.Line]+int(p.Character), len(text))
	}
	sorted := slices.Clone(edits)
	slices.SortStableFunc(sorted, func(a, b semanticapi.TextEdit) int {
		return offset(b.Range.Start) - offset(a.Range.Start)
	})
	for _, e := range sorted {
		text = text[:offset(e.Range.Start)] + e.NewText + text[offset(e.Range.End):]
	}
	return text
}
