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

// Package llmmemory reads the memory files of Rune Agent's memory module
// without building or running them. Rune and Rune Agent share it so that
// both read memories the same way.
package llmmemory

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// SearchFormat is the searchapi.Directory Format of a memory module. Its
// results are whole memories: Segment is "memory", and Loc and LocEnd are 1.
const SearchFormat = "rune-memories"

// ErrNotMemory is reported by Parse for a file that does not declare exactly
// one memory it can read.
var ErrNotMemory = errors.New("llmmemory: not a memory file")

// Scope limits applicability. Empty dimensions impose no constraint.
type Scope struct {
	Workspaces, Repos, Languages, PathGlobs []string
}

// Trigger describes the conditions declared for episodic recall.
type Trigger struct {
	Files, Errors, Actions []string
}

// Memory is what a memory file declares about its memory.
type Memory struct {
	// Type is the struct's name; ID and Content are what ID() and Content()
	// return.
	Type, ID, Content string
	// Categories are the tags of the marker methods, in file order: the
	// method testingPattern() is "testing-pattern".
	Categories []string
	// Source is the dialogue ID FetchConversation passes to FetchDialogue or
	// FetchClaudeDialogue; empty when it is not a literal. ClaudeSource
	// reports the latter.
	Source       string
	ClaudeSource bool
	// Confidence is "tentative", "confirmed" or "certain"; empty when the
	// file does not declare it as a constant.
	Confidence string
	Pinned     bool
	// OccurredAt is zero for memories that are not episodic, or whose time
	// is not a time.Date of constants.
	OccurredAt time.Time
	Supersedes []string
	Scope      Scope
	// ScopeUnknown means Scope was declared but could not be read in full.
	// Callers must exclude this memory rather than assume it is unscoped.
	ScopeUnknown bool
	// Each declaration below is omitted in full if any part is dynamic.
	TriggerOn                                  Trigger
	SurfaceBefore, DependsOn, ConsolidatedFrom []string
}

// Parse reads one memory file. It returns ErrNotMemory for files that don't
// register exactly one memory with literal ID() and Content(), such as the
// engine's own files and tests.
func Parse(name string, src []byte) (Memory, error) {
	if strings.HasSuffix(name, "_test.go") || !strings.HasSuffix(name, ".go") {
		return Memory{}, fmt.Errorf("%s: %w", name, ErrNotMemory)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return Memory{}, fmt.Errorf("%s: %w: %w", name, ErrNotMemory, err)
	}
	registered := registrations(f)
	if len(registered) != 1 {
		return Memory{}, fmt.Errorf("%s: %d registrations: %w", name, len(registered), ErrNotMemory)
	}
	m := Memory{Type: registered[0]}
	var hasID, hasContent bool
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || receiver(fn) != m.Type {
			continue
		}
		if fn.Body == nil {
			if fn.Name.Name == "Scope" {
				m.ScopeUnknown = true
			}
			continue
		}
		ret := soleReturn(fn)
		switch name := fn.Name.Name; name {
		case "ID":
			m.ID, hasID = stringValue(ret)
		case "Content":
			m.Content, hasContent = stringValue(ret)
		case "Confidence":
			if id, ok := ret.(*ast.Ident); ok {
				m.Confidence = strings.ToLower(id.Name)
			}
		case "Pinned":
			id, ok := ret.(*ast.Ident)
			m.Pinned = ok && id.Name == "true"
		case "OccurredAt":
			m.OccurredAt = timeValue(ret)
		case "Supersedes":
			m.Supersedes = stringsValue(ret)
		case "Scope":
			fields, ok := staticFields(ret, "Scope", "Workspaces", "Repos", "Languages", "PathGlobs")
			m.ScopeUnknown = !ok
			m.Scope = Scope{
				Workspaces: fields["Workspaces"], Repos: fields["Repos"],
				Languages: fields["Languages"], PathGlobs: fields["PathGlobs"],
			}
		case "TriggerOn":
			fields, _ := staticFields(ret, "Trigger", "Files", "Errors", "Actions")
			m.TriggerOn = Trigger{Files: fields["Files"], Errors: fields["Errors"], Actions: fields["Actions"]}
		case "SurfaceBefore":
			m.SurfaceBefore, _ = staticStrings(ret)
		case "DependsOn":
			m.DependsOn, _ = staticStrings(ret)
		case "ConsolidatedFrom":
			m.ConsolidatedFrom, _ = staticStrings(ret)
		case "FetchConversation":
			m.Source, m.ClaudeSource = source(fn)
		default:
			if marker(fn) {
				m.Categories = append(m.Categories, Tag(name))
			}
		}
	}
	if !hasID || !hasContent {
		return Memory{}, fmt.Errorf("%s: ID or Content is not a constant: %w", name, ErrNotMemory)
	}
	return m, nil
}

// Tag is the category tag of a marker method name: "testingPattern" is
// "testing-pattern", and an acronym stays one word, so "httpAPIClient" is
// "http-api-client".
func Tag(method string) string {
	runes := []rune(method)
	var b strings.Builder
	for i, r := range runes {
		if unicode.IsUpper(r) {
			afterWord := i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]))
			endsAcronym := i > 0 && unicode.IsUpper(runes[i-1]) && i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if afterWord || endsAcronym {
				b.WriteByte('-')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// File is the conventional file name of a memory ID: "a-b" is "a_b.go".
func File(id string) string {
	return strings.ReplaceAll(id, "-", "_") + ".go"
}

// Find returns the file of the memory id in the root of fsys: File(id) when
// it declares id, else the first file found by parsing every file. It
// reports fs.ErrNotExist when no file declares id.
func Find(fsys fs.FS, id string) (string, Memory, error) {
	name := File(id)
	if m, err := parseFile(fsys, name); err == nil && m.ID == id {
		return name, m, nil
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return "", Memory{}, err
	}
	for _, e := range entries {
		if e.IsDir() || e.Name() == name || path.Ext(e.Name()) != ".go" {
			continue
		}
		if m, err := parseFile(fsys, e.Name()); err == nil && m.ID == id {
			return e.Name(), m, nil
		}
	}
	return "", Memory{}, fmt.Errorf("memory %s: %w", id, fs.ErrNotExist)
}

func parseFile(fsys fs.FS, name string) (Memory, error) {
	src, err := fs.ReadFile(fsys, name)
	if err != nil {
		return Memory{}, err
	}
	return Parse(name, src)
}

// registrations returns the types of the T{} or &T{} literals passed to
// Register calls in init functions.
func registrations(f *ast.File) []string {
	var out []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "init" || fn.Recv != nil || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); !ok || id.Name != "Register" {
				return true
			}
			arg := call.Args[0]
			if u, ok := arg.(*ast.UnaryExpr); ok && u.Op == token.AND {
				arg = u.X
			}
			if lit, ok := arg.(*ast.CompositeLit); ok {
				if id, ok := lit.Type.(*ast.Ident); ok {
					out = append(out, id.Name)
				}
			}
			return true
		})
	}
	return out
}

func receiver(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return ""
	}
	t := fn.Recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// marker reports whether fn is a category marker: unexported, with no
// parameters, results or statements.
func marker(fn *ast.FuncDecl) bool {
	return !ast.IsExported(fn.Name.Name) && fn.Type.Params.NumFields() == 0 &&
		fn.Type.Results.NumFields() == 0 && len(fn.Body.List) == 0
}

// soleReturn is the expression fn returns when its body is one return
// statement with one result.
func soleReturn(fn *ast.FuncDecl) ast.Expr {
	if len(fn.Body.List) != 1 {
		return nil
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return nil
	}
	return ret.Results[0]
}

// stringValue folds a constant string expression, such as literals joined
// with +.
func stringValue(e ast.Expr) (string, bool) {
	v := constValue(e)
	if v == nil || v.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(v), true
}

func constValue(e ast.Expr) constant.Value {
	switch e := e.(type) {
	case *ast.BasicLit:
		v := constant.MakeFromLiteral(e.Value, e.Kind, 0)
		if v.Kind() == constant.Unknown {
			return nil
		}
		return v
	case *ast.ParenExpr:
		return constValue(e.X)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return nil
		}
		x, y := constValue(e.X), constValue(e.Y)
		if x == nil || y == nil || x.Kind() != y.Kind() {
			return nil
		}
		return constant.BinaryOp(x, e.Op, y)
	default:
		return nil
	}
}

// Partial results could turn an unreadable restriction into an unrestricted dimension.
func staticFields(e ast.Expr, typ string, names ...string) (map[string][]string, bool) {
	lit, ok := ast.Unparen(e).(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	id, ok := lit.Type.(*ast.Ident)
	if !ok || id.Name != typ {
		return nil, false
	}
	fields := make(map[string][]string, len(names))
	for i, elt := range lit.Elts {
		_, firstKeyed := lit.Elts[0].(*ast.KeyValueExpr)
		pair, keyed := elt.(*ast.KeyValueExpr)
		if keyed != firstKeyed {
			return nil, false
		}
		var name string
		if keyed {
			key, ok := pair.Key.(*ast.Ident)
			if !ok || !slices.Contains(names, key.Name) {
				return nil, false
			}
			name, elt = key.Name, pair.Value
		} else {
			if len(lit.Elts) != len(names) {
				return nil, false
			}
			name = names[i]
		}
		values, ok := staticStrings(elt)
		if _, duplicate := fields[name]; !ok || duplicate {
			return nil, false
		}
		fields[name] = values
	}
	return fields, true
}

func staticStrings(e ast.Expr) ([]string, bool) {
	e = ast.Unparen(e)
	if id, ok := e.(*ast.Ident); ok && id.Name == "nil" {
		return nil, true
	}
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	typ, ok := lit.Type.(*ast.ArrayType)
	if !ok || typ.Len != nil {
		return nil, false
	}
	id, ok := typ.Elt.(*ast.Ident)
	if !ok || id.Name != "string" {
		return nil, false
	}
	var out []string
	for _, elt := range lit.Elts {
		s, ok := stringValue(elt)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func stringsValue(e ast.Expr) []string {
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	var out []string
	for _, elt := range lit.Elts {
		if s, ok := stringValue(elt); ok {
			out = append(out, s)
		}
	}
	return out
}

// timeValue reads time.Date(y, m, d, h, min, s, ns, time.UTC) with constant
// arguments; the month may be a number or a time.Month constant.
func timeValue(e ast.Expr) time.Time {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 8 || !selector(call.Fun, "time", "Date") || !selector(call.Args[7], "time", "UTC") {
		return time.Time{}
	}
	var n [7]int
	for i, arg := range call.Args[:7] {
		if i == 1 {
			if m, ok := month(arg); ok {
				n[i] = m
				continue
			}
		}
		v := constValue(arg)
		if v == nil || v.Kind() != constant.Int {
			return time.Time{}
		}
		x, _ := constant.Int64Val(v)
		n[i] = int(x)
	}
	return time.Date(n[0], time.Month(n[1]), n[2], n[3], n[4], n[5], n[6], time.UTC)
}

func month(e ast.Expr) (int, bool) {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || !selector(sel, "time", sel.Sel.Name) {
		return 0, false
	}
	for m := time.January; m <= time.December; m++ {
		if m.String() == sel.Sel.Name {
			return int(m), true
		}
	}
	return 0, false
}

func selector(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg
}

// source finds the literal dialogue ID FetchConversation fetches.
func source(fn *ast.FuncDecl) (id string, claude bool) {
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || id != "" || len(call.Args) != 2 {
			return id == ""
		}
		fun, ok := call.Fun.(*ast.Ident)
		if !ok || (fun.Name != "FetchDialogue" && fun.Name != "FetchClaudeDialogue") {
			return true
		}
		lit, ok := call.Args[1].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		if s, err := strconv.Unquote(lit.Value); err == nil {
			id, claude = s, fun.Name == "FetchClaudeDialogue"
		}
		return false
	})
	return id, claude
}
