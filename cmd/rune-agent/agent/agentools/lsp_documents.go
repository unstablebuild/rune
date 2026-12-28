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
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/agentenv"
)

// handlePrefix starts a symbol handle where a tool takes a symbol name:
// "@s7" cannot be a name in the languages Rune knows.
const handlePrefix = "@"

// maxEnclosingFiles bounds the files whose outline find_references asks
// for to name what encloses each reference.
const maxEnclosingFiles = 50

// maxSignatureFiles bounds the files whose outline search_symbols asks
// for to give its matches their containers and signatures: it is asked
// often, and its first matches are those that matter most.
const maxSignatureFiles = 20

// parseHandle returns the handle ID of a symbol argument such as "@s7".
func parseHandle(symbol string) (string, bool) {
	id, ok := strings.CutPrefix(strings.TrimSpace(symbol), handlePrefix)
	if !ok {
		return "", false
	}
	_, ok = agentenv.ParseSymbolID(id)
	return id, ok
}

// resolveTarget resolves the symbol argument of an LSP tool: a handle of
// this conversation to the place it names, when its file has not changed
// since, and a name as resolveSymbol resolves it. A handle whose file
// changed is resolved again by its name, and note says so; one resolved
// in another workspace is an error, since its path means another file.
func resolveTarget(
	ctx context.Context, lsp semanticapi.LSP, parser syntaxapi.Parser, fs workspaceapi.FileSystem,
	cwd workspaceapi.URI, symbol string,
) (locs []semanticapi.Location, truncated bool, name, note string, err error) {
	id, ok := parseHandle(symbol)
	if !ok {
		locs, truncated, err = resolveSymbol(ctx, lsp, parser, symbol)
		return locs, truncated, symbol, "", err
	}
	env := agent.EnvironmentFromContext(ctx)
	if env.Documents == nil {
		return nil, false, "", "", fmt.Errorf("symbol handles need a conversation that keeps documents")
	}
	sym, err := env.Documents.Symbol(env.Dialogue, id)
	if err != nil {
		return nil, false, "", "", fmt.Errorf("this conversation has no symbol handle %s", symbol)
	}
	if sym.Workspace != "" && sym.Workspace != cwd.Path() {
		return nil, false, sym.Name, "", fmt.Errorf("%s names %s as resolved in another workspace, %s; "+
			"look it up by name here", symbol, sym.Name, sym.Workspace)
	}
	path := resolvePath(cwd, sym.Path)
	data, err := readFile(fs, path)
	if err != nil {
		return nil, false, sym.Name, "", fmt.Errorf("%s names %s in %s, which cannot be read now: %w",
			symbol, sym.Name, sym.Path, err)
	}
	if sym.ContentHash == "" || agentenv.HashOf(data) != sym.ContentHash {
		note = fmt.Sprintf("%s changed since %s was resolved there, so %s was resolved again by name.",
			sym.Path, symbol, sym.Name)
		locs, truncated, err = resolveSymbol(ctx, lsp, parser, sym.Name)
		return locs, truncated, sym.Name, note, err
	}
	uri, err := fs.URI(path)
	if err != nil {
		return nil, false, sym.Name, "", fmt.Errorf("resolve %s: %w", sym.Path, err)
	}
	pos := semanticapi.Position{Line: uint32(max(sym.Line-1, 0)), Character: uint32(max(sym.Column-1, 0))}
	return []semanticapi.Location{{URI: uri.String(), Range: semanticapi.Range{Start: pos, End: pos}}},
		false, sym.Name, "", nil
}

// locationsOf flattens the shapes of a location result.
func locationsOf(result semanticapi.LocationResult) []semanticapi.Location {
	switch {
	case result.Location != nil:
		return []semanticapi.Location{*result.Location}
	case len(result.Locations) > 0:
		return result.Locations
	}
	locs := make([]semanticapi.Location, 0, len(result.LocationLinks))
	for _, link := range result.LocationLinks {
		locs = append(locs, semanticapi.Location{URI: link.TargetURI, Range: link.TargetRange})
	}
	return locs
}

// outlines caches the document symbols of files, so that one call asks
// for each outline once, and for at most max of them.
type outlines struct {
	lsp   semanticapi.LSP
	max   int
	cache map[string][]semanticapi.DocumentSymbol
}

func newOutlines(lsp semanticapi.LSP) *outlines {
	return &outlines{lsp: lsp, max: maxEnclosingFiles, cache: make(map[string][]semanticapi.DocumentSymbol)}
}

// enclosing returns the innermost symbol of uri whose range holds pos,
// and its name qualified by the symbols around it. It finds none when
// the language server cannot outline the file, or o is nil. A server
// that outlines files flat, as gopls and pyright do for Rune, gives no
// selection ranges: the symbols nest gives them have empty ones.
func (o *outlines) enclosing(ctx context.Context, uri string, pos semanticapi.Position) (semanticapi.DocumentSymbol, string, bool) {
	return o.innermost(ctx, uri, func(r semanticapi.Range) bool { return contains(r, pos) })
}

// enclosingLine is enclosing for a whole line, 0-based: the innermost
// symbol whose range spans line. A range may start at the symbol's name,
// as Rune's syntax fallback outlines, so the line's first character need
// not be in it.
func (o *outlines) enclosingLine(ctx context.Context, uri string, line uint32) (string, bool) {
	_, name, ok := o.innermost(ctx, uri, func(r semanticapi.Range) bool {
		return r.Start.Line <= line && line <= r.End.Line
	})
	return name, ok
}

// innermost returns the innermost symbol of uri whose range holds is
// true of, and its qualified name.
func (o *outlines) innermost(
	ctx context.Context, uri string, holds func(semanticapi.Range) bool,
) (semanticapi.DocumentSymbol, string, bool) {
	if o == nil {
		return semanticapi.DocumentSymbol{}, "", false
	}
	syms, ok := o.cache[uri]
	if !ok {
		if len(o.cache) >= o.max {
			return semanticapi.DocumentSymbol{}, "", false
		}
		res, err := o.lsp.DocumentSymbol(ctx, semanticapi.DocumentSymbolParams{
			TextDocument: semanticapi.TextDocumentIdentifier{URI: uri},
		})
		if err == nil {
			syms = res.DocumentSymbols
			if len(syms) == 0 {
				syms = nest(res.SymbolInformation)
			}
		}
		o.cache[uri] = syms
	}
	var found semanticapi.DocumentSymbol
	name, ok := "", false
	for level := syms; ; {
		next := false
		for _, s := range level {
			if holds(s.Range) {
				found, ok = s, true
				if name != "" {
					name += "."
				}
				name += s.Name
				level, next = s.Children, true
				break
			}
		}
		if !next {
			break
		}
	}
	return found, name, ok
}

func contains(r semanticapi.Range, p semanticapi.Position) bool {
	after := p.Line > r.Start.Line || (p.Line == r.Start.Line && p.Character >= r.Start.Character)
	before := p.Line < r.End.Line || (p.Line == r.End.Line && p.Character <= r.End.Character)
	return after && before
}

// nest arranges symbols that a server outlined flat, each with the whole
// range of its declaration, into an outline: each symbol among the
// children of the one whose range holds it. Their selection ranges are
// unknown, so each is empty, at the start of the symbol's range.
func nest(flat []semanticapi.SymbolInformation) []semanticapi.DocumentSymbol {
	before := func(a, b semanticapi.Position) int {
		if a.Line != b.Line {
			return int(a.Line) - int(b.Line)
		}
		return int(a.Character) - int(b.Character)
	}
	sorted := slices.Clone(flat)
	// Those that start first, and of those the longest, hold the others.
	slices.SortStableFunc(sorted, func(a, b semanticapi.SymbolInformation) int {
		if c := before(a.Location.Range.Start, b.Location.Range.Start); c != 0 {
			return c
		}
		return before(b.Location.Range.End, a.Location.Range.End)
	})
	var root []semanticapi.DocumentSymbol
	var add func(level *[]semanticapi.DocumentSymbol, s semanticapi.DocumentSymbol)
	add = func(level *[]semanticapi.DocumentSymbol, s semanticapi.DocumentSymbol) {
		if n := len(*level); n > 0 {
			if last := &(*level)[n-1]; contains(last.Range, s.Range.Start) && contains(last.Range, s.Range.End) {
				add(&last.Children, s)
				return
			}
		}
		*level = append(*level, s)
	}
	for _, si := range sorted {
		r := si.Location.Range
		add(&root, semanticapi.DocumentSymbol{
			Name: si.Name, Kind: si.Kind, Range: r, SelectionRange: semanticapi.Range{Start: r.Start, End: r.Start},
		})
	}
	return root
}

// nameAt is where the name of sym is, for a symbol that loc, a location
// of its declaration, names: its selection range, when the server gave
// one, and loc otherwise.
func nameAt(sym semanticapi.DocumentSymbol, loc semanticapi.Location) semanticapi.Position {
	if sym.SelectionRange.Start != sym.SelectionRange.End {
		return sym.SelectionRange.Start
	}
	return loc.Range.Start
}

// lastName is the last part of a qualified name, without the receiver
// or container that servers write it with: "Handle" of "(*Server).Handle"
// and of "Server.Handle".
func lastName(name string) string {
	return name[strings.LastIndex(name, ".")+1:]
}

// outlineContext tells what an outline says of the symbol name at pos,
// given the innermost symbol of the outline around pos and its qualified
// name: the names of the symbols that contain it, and its signature and
// last line when the outline has the symbol itself rather than only what
// holds it.
func outlineContext(
	found semanticapi.DocumentSymbol, qualified, name string, pos semanticapi.Position,
) (container, signature string, endLine int) {
	if lastName(found.Name) != lastName(name) && !contains(found.SelectionRange, pos) {
		return qualified, "", 0
	}
	container = strings.TrimSuffix(strings.TrimSuffix(qualified, found.Name), ".")
	return container, found.Detail, int(found.Range.End.Line) + 1
}

// definitionBody returns the document of the definition at loc, the
// lines its symbol spans as the file reads now, and how the model sees
// it: a line naming the symbol by a new handle, when the conversation
// keeps documents, then the numbered lines. It finds none when the
// language server cannot outline the file.
func definitionBody(
	ctx context.Context, o *outlines, fs workspaceapi.FileSystem, cwd workspaceapi.URI,
	loc semanticapi.Location, requested string,
) (*agentenv.Document, string, bool) {
	sym, name, ok := o.enclosing(ctx, loc.URI, loc.Range.Start)
	if !ok {
		return nil, "", false
	}
	parsed, err := workspaceapi.ParseURI(loc.URI)
	if err != nil {
		return nil, "", false
	}
	data, err := readFile(fs, parsed.Path())
	if err != nil {
		return nil, "", false
	}
	start, end := int(sym.Range.Start.Line), int(sym.Range.End.Line)+1
	path := docPath(cwd, parsed.Path())
	doc := sourceDocument(path, data, 0, 0, start, end)
	doc.Title = "definition of " + requested
	src := doc.Source
	doc.Items = []any{agentenv.SymbolInfo{
		Kind: symbolKindName(sym.Kind), Name: name, Signature: sym.Detail,
		Path: path, Line: src.StartLine, EndLine: src.EndLine,
	}}

	header := fmt.Sprintf("%s %s · %s:%d–%d", symbolKindName(sym.Kind), name, path, src.StartLine, src.EndLine)
	if env := agent.EnvironmentFromContext(ctx); env.Documents != nil {
		at := nameAt(sym, loc)
		h, err := env.Documents.PutSymbol(env.Dialogue, agentenv.Symbol{
			Name:        name,
			Kind:        symbolKindName(sym.Kind),
			Signature:   sym.Detail,
			Path:        path,
			Line:        int(at.Line) + 1,
			EndLine:     src.EndLine,
			Column:      int(at.Character) + 1,
			ContentHash: src.ContentHash,
			Workspace:   cwd.Path(),
			CallID:      agent.ParentToolCallID(ctx),
		})
		if err == nil {
			header = handlePrefix + h.ID + " · " + header
			doc.Items = []any{agentenv.SymbolInfo{
				Handle: h.ID, Kind: h.Kind, Name: h.Name, Signature: h.Signature,
				Path: path, Line: src.StartLine, EndLine: src.EndLine,
			}}
		}
	}
	lines := agentenv.SplitLines(doc.Text)
	return doc, header + "\n" + agentenv.NumberLines(lines, src.StartLine), true
}

// locationsDocument is the document of locations, with the text of the
// result that shows them.
func locationsDocument(title, text string, locs []agentenv.Location, partial string) *agentenv.Document {
	doc := &agentenv.Document{Kind: agentenv.KindLocations, Title: title, Text: text, Partial: partial}
	for _, l := range locs {
		doc.Items = append(doc.Items, l)
	}
	return doc
}

// toLocations converts LSP locations to document items, relative to cwd.
func toLocations(cwd workspaceapi.URI, locs []semanticapi.Location) []agentenv.Location {
	out := make([]agentenv.Location, 0, len(locs))
	for _, l := range locs {
		out = append(out, agentenv.Location{
			Path:    uriToRelPath(l.URI, cwd),
			Line:    int(l.Range.Start.Line) + 1,
			EndLine: int(l.Range.End.Line) + 1,
			Column:  int(l.Range.Start.Character) + 1,
		})
	}
	return out
}
