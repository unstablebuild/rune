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

package agentools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"unstable.build/rune/internal/agentenv"
)

const fooSource = `package pkg

// Foo does it.
func Foo() {
	work()
}

func Bar() {
	Foo()
}
`

func span(startLine, startChar, endLine, endChar uint32) semanticapi.Range {
	return semanticapi.Range{
		Start: semanticapi.Position{Line: startLine, Character: startChar},
		End:   semanticapi.Position{Line: endLine, Character: endChar},
	}
}

// fooLSP is a language server for fooSource in dir: Foo is defined on
// line 4 and referenced from Bar on line 9.
func fooLSP(t *testing.T, dir string, seeds *[]semanticapi.Position) *stubLSP {
	uri := "file://" + filepath.Join(dir, "pkg", "foo.go")
	return &stubLSP{
		workspaceSymbolFn: func(semanticapi.WorkspaceSymbolParams) ([]semanticapi.SymbolInformation, error) {
			return []semanticapi.SymbolInformation{symInfo("Foo", semanticapi.SymbolKindFunction, uri, 3)}, nil
		},
		definitionFn: func(semanticapi.DefinitionParams) (semanticapi.LocationResult, error) {
			return semanticapi.LocationResult{Location: &semanticapi.Location{URI: uri, Range: span(3, 5, 3, 8)}}, nil
		},
		documentSymbolFn: func(semanticapi.DocumentSymbolParams) (semanticapi.DocumentSymbolResult, error) {
			return semanticapi.DocumentSymbolResult{DocumentSymbols: []semanticapi.DocumentSymbol{
				{Name: "Foo", Detail: "func()", Kind: semanticapi.SymbolKindFunction, Range: span(3, 0, 5, 1), SelectionRange: span(3, 5, 3, 8)},
				{Name: "Bar", Kind: semanticapi.SymbolKindFunction, Range: span(7, 0, 9, 1), SelectionRange: span(7, 5, 7, 8)},
			}}, nil
		},
		referencesFn: func(p semanticapi.ReferenceParams) ([]semanticapi.Location, error) {
			*seeds = append(*seeds, p.Position)
			return []semanticapi.Location{
				{URI: uri, Range: span(3, 5, 3, 8)},
				{URI: uri, Range: span(8, 1, 8, 4)},
			}, nil
		},
	}
}

// flatOutline makes lsp outline files as gopls does for a client that
// does not ask for an outline's hierarchy: the top-level symbols, flat,
// with their whole ranges and no detail.
func flatOutline(lsp *stubLSP) {
	hierarchical := lsp.documentSymbolFn
	lsp.documentSymbolFn = func(p semanticapi.DocumentSymbolParams) (semanticapi.DocumentSymbolResult, error) {
		res, err := hierarchical(p)
		var flat []semanticapi.SymbolInformation
		for _, s := range res.DocumentSymbols {
			flat = append(flat, semanticapi.SymbolInformation{
				Name: s.Name, Kind: s.Kind, Location: semanticapi.Location{URI: p.TextDocument.URI, Range: s.Range},
			})
		}
		return semanticapi.DocumentSymbolResult{SymbolInformation: flat}, err
	}
}

// outlineShapes names the shapes a language server may outline a file
// in, for the tests that run with each.
var outlineShapes = map[string]bool{"hierarchical outline": false, "flat outline": true}

func TestFindDefinitionShowsTheDefinitionWithAHandle(t *testing.T) {
	for name, flat := range outlineShapes {
		t.Run(name, func(t *testing.T) { definitionWithAHandle(t, flat) })
	}
}

func definitionWithAHandle(t *testing.T, flat bool) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "pkg"), 0o755))
	writeTestFile(t, dir, "pkg/foo.go", fooSource)
	ctx, store := docsEnv(t)
	var seeds []semanticapi.Position
	lsp := fooLSP(t, dir, &seeds)
	if flat {
		flatOutline(lsp)
	}
	fs, cwd := localFS{root: dir}, dirURI(dir)
	def := &findDefinitionTool{lsp: lsp, fs: fs, parser: &fakeParser{}, cwd: cwd, tracker: NewFileTracker()}
	refs := &findReferencesTool{lsp: lsp, fs: fs, parser: &fakeParser{}, cwd: cwd, tracker: NewFileTracker()}

	r := run(t, ctx, def, map[string]any{"symbol": "Foo"})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "pkg/foo.go:4\n\n@s1 · "+symbolKindName(semanticapi.SymbolKindFunction)+
		" Foo · pkg/foo.go:4–6\nL4: func Foo() {\nL5: \twork()\nL6: }\n")
	require.NotNil(t, r.Document)
	assert.Equal(t, agentenv.KindSource, r.Document.Kind)
	assert.Equal(t, "func Foo() {\n\twork()\n}\n", r.Document.Text)
	assert.Equal(t, 4, r.Document.Source.StartLine)
	assert.Equal(t, 4-5, r.ContentLine, "the content's numbered lines are the file's, after a hint and the location")
	sym, err := store.Symbol("chat", "s1")
	require.NoError(t, err)
	assert.Equal(t, agentenv.HashOf([]byte(fooSource)), sym.ContentHash)
	assert.Equal(t, "call-1", sym.CallID)

	r = run(t, ctx, refs, map[string]any{"symbol": "@s1"})
	require.False(t, r.IsError, r.Content)
	assert.Equal(t, []semanticapi.Position{{Line: 3, Character: 5}}, seeds, "a handle names the place it was resolved at")
	assert.NotContains(t, r.Content, "fuzzy workspace search", "no search resolved the handle")
	assert.Contains(t, r.Content, "pkg/foo.go:9  in Bar\n    Foo()")
	require.NotNil(t, r.Document)
	require.Len(t, r.Document.Items, 2)
	assert.Equal(t, agentenv.Location{Path: "pkg/foo.go", Line: 4, Column: 6, Text: "func Foo() {", Enclosing: "Foo",
		Declaration: true}, r.Document.Items[0])

	writeTestFile(t, dir, "pkg/foo.go", "\n"+fooSource)
	r = run(t, ctx, refs, map[string]any{"symbol": "@s1"})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "pkg/foo.go changed since @s1 was resolved there, so Foo was resolved again by name.")
	assert.Contains(t, r.Content, "fuzzy workspace search", "the name the handle fell back to was searched")

	r = run(t, ctx, refs, map[string]any{"symbol": "@s9"})
	assert.True(t, r.IsError)
	assert.Contains(t, r.Content, "no symbol handle @s9")

	elsewhere := &findReferencesTool{lsp: lsp, fs: fs, parser: &fakeParser{}, cwd: dirURI(t.TempDir()), tracker: NewFileTracker()}
	r = run(t, ctx, elsewhere, map[string]any{"symbol": "@s1"})
	assert.True(t, r.IsError, "a path of another workspace names another file")
	assert.Contains(t, r.Content, "@s1 names Foo as resolved in another workspace")
}

func TestFindDefinitionOfManyShowsNoBody(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "pkg"), 0o755))
	writeTestFile(t, dir, "pkg/foo.go", fooSource)
	ctx, _ := docsEnv(t)
	var seeds []semanticapi.Position
	lsp := fooLSP(t, dir, &seeds)
	uri := "file://" + filepath.Join(dir, "pkg", "foo.go")
	lsp.definitionFn = func(semanticapi.DefinitionParams) (semanticapi.LocationResult, error) {
		return semanticapi.LocationResult{Locations: []semanticapi.Location{
			{URI: uri, Range: span(3, 5, 3, 8)}, {URI: uri, Range: span(7, 5, 7, 8)},
		}}, nil
	}
	def := &findDefinitionTool{lsp: lsp, fs: localFS{root: dir}, parser: &fakeParser{}, cwd: dirURI(dir), tracker: NewFileTracker()}
	r := run(t, ctx, def, map[string]any{"symbol": "Foo"})
	require.False(t, r.IsError, r.Content)
	assert.NotContains(t, r.Content, "@s1", "candidates show where they are, not an arbitrary body")
	require.NotNil(t, r.Document)
	assert.Equal(t, agentenv.KindLocations, r.Document.Kind)
	assert.Len(t, r.Document.Items, 2)
}
