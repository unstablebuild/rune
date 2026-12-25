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

package dream

import (
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/llm/llmmemory"
)

// categoryTag pairs a category interface with the tag recall shows for it.
type categoryTag struct {
	Interface string
	Tag       string
}

// migrateV5 moves a memory module from template version 4 or earlier to
// the v5 layout without losing the categories dream added. categories.go
// keeps every declaration that engine.go does not now declare, and
// registers each category main.go's categories function tagged, in its
// order, then each other marker interface under a tag derived from its
// marker method. main.go and main_test.go, which engine.go replaces, are
// removed. A module without categories.go is left for bootstrap to give
// the template's.
func migrateV5(fsys workspaceapi.FileSystem, dataPath string) error {
	catsPath := filepath.Join(dataPath, "categories.go")
	old, err := readModuleFile(fsys, catsPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		mainSrc, err := readModuleFile(fsys, filepath.Join(dataPath, "main.go"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		tags, err := categoryTags(mainSrc)
		if err != nil {
			slog.Warn("dream: deriving category tags from marker methods", "error", err)
		}
		engine, err := templateFS.ReadFile("template/engine.go.tmpl")
		if err != nil {
			return fmt.Errorf("read embedded engine.go: %w", err)
		}
		names, err := declaredNames(engine)
		if err != nil {
			return fmt.Errorf("parse embedded engine.go: %w", err)
		}
		src, err := migrateCategories(old, tags, names)
		if err != nil {
			return fmt.Errorf("categories.go: %w", err)
		}
		if err := writeModuleFile(fsys, catsPath, src); err != nil {
			return err
		}
	}
	for _, name := range []string{"main.go", "main_test.go"} {
		if err := fsys.Remove(filepath.Join(dataPath, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", name, err)
		}
	}
	return nil
}

// migrateCategories rewrites a v4 categories.go: a declaration is dropped
// when engine holds every name it declares, and an init registers tags.
func migrateCategories(old []byte, tags []categoryTag, engine map[string]bool) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "categories.go", old, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	text := func(doc *ast.CommentGroup, from, to token.Pos) string {
		if doc != nil {
			from = doc.Pos()
		}
		return string(old[fset.Position(from).Offset:fset.Position(to).Offset])
	}

	var body []string
	var markers []categoryTag
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			var kept []ast.Spec
			for _, spec := range d.Specs {
				if declaresOnly(spec, engine) {
					continue
				}
				kept = append(kept, spec)
				if ts, ok := spec.(*ast.TypeSpec); ok {
					if m := markerMethod(ts); m != "" {
						markers = append(markers, categoryTag{Interface: ts.Name.Name, Tag: llmmemory.Tag(m)})
					}
				}
			}
			switch {
			case len(kept) == 0:
			case len(kept) == len(d.Specs):
				body = append(body, text(d.Doc, d.Pos(), d.End()))
			default:
				var b strings.Builder
				b.WriteString(d.Tok.String() + " (\n")
				for _, spec := range kept {
					b.WriteString(text(specDoc(spec), spec.Pos(), spec.End()) + "\n")
				}
				b.WriteString(")")
				body = append(body, b.String())
			}
		case *ast.FuncDecl:
			if d.Recv == nil && engine[d.Name.Name] {
				continue
			}
			body = append(body, text(d.Doc, d.Pos(), d.End()))
		}
	}

	tagged := make(map[string]bool)
	for _, t := range tags {
		tagged[t.Interface] = true
	}
	for _, m := range markers {
		if !tagged[m.Interface] {
			tags = append(tags, m)
		}
	}

	used, err := usedPackages(strings.Join(body, "\n\n"))
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("package main\n\n")
	var imports []string
	for _, imp := range f.Imports {
		if name := importName(imp); name == "_" || name == "." || used[name] {
			imports = append(imports, text(imp.Doc, imp.Pos(), imp.End()))
		}
	}
	if len(imports) > 0 {
		b.WriteString("import (\n" + strings.Join(imports, "\n") + "\n)\n\n")
	}
	if header := templateCategoriesHeader(); header != "" {
		b.WriteString(header + "\n\n")
	}
	for _, part := range body {
		b.WriteString(part + "\n\n")
	}
	b.WriteString("func init() {\n")
	for _, t := range tags {
		fmt.Fprintf(&b, "\tRegisterCategory(%q, Is[%s])\n", t.Tag, t.Interface)
	}
	b.WriteString("}\n")
	return format.Source([]byte(b.String()))
}

// categoryTags collects the pairs main.go's categories function tags, in
// order: each `if _, ok := m.(X); ok { cats = append(cats, "tag") }`.
func categoryTags(mainSrc []byte) ([]categoryTag, error) {
	if mainSrc == nil {
		return nil, nil
	}
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", mainSrc, 0)
	if err != nil {
		return nil, err
	}
	var tags []categoryTag
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "categories" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			stmt, ok := n.(*ast.IfStmt)
			if !ok {
				return true
			}
			iface := assertedType(stmt.Init)
			if iface == "" {
				return true
			}
			for _, tag := range appendedStrings(stmt.Body) {
				tags = append(tags, categoryTag{Interface: iface, Tag: tag})
			}
			return true
		})
	}
	return tags, nil
}

// assertedType returns X in `_, ok := m.(X)`.
func assertedType(init ast.Stmt) string {
	assign, ok := init.(*ast.AssignStmt)
	if !ok || len(assign.Rhs) != 1 {
		return ""
	}
	assert, ok := assign.Rhs[0].(*ast.TypeAssertExpr)
	if !ok {
		return ""
	}
	if id, ok := assert.Type.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// appendedStrings returns the string literals appended in body.
func appendedStrings(body *ast.BlockStmt) []string {
	var out []string
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if fn, ok := call.Fun.(*ast.Ident); !ok || fn.Name != "append" || len(call.Args) < 2 {
			return true
		}
		for _, arg := range call.Args[1:] {
			lit, ok := arg.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			if s, err := strconv.Unquote(lit.Value); err == nil {
				out = append(out, s)
			}
		}
		return false
	})
	return out
}

// declaredNames returns the package-level names src declares, leaving
// out methods.
func declaredNames(src []byte) (map[string]bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, 0)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool)
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				for _, n := range specNames(spec) {
					names[n] = true
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil {
				names[d.Name.Name] = true
			}
		}
	}
	return names, nil
}

func specNames(spec ast.Spec) []string {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		return []string{s.Name.Name}
	case *ast.ValueSpec:
		var out []string
		for _, n := range s.Names {
			out = append(out, n.Name)
		}
		return out
	}
	return nil
}

// declaresOnly reports whether every name spec declares is in names.
func declaresOnly(spec ast.Spec, names map[string]bool) bool {
	declared := specNames(spec)
	for _, n := range declared {
		if !names[n] {
			return false
		}
	}
	return len(declared) > 0
}

func specDoc(spec ast.Spec) *ast.CommentGroup {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		return s.Doc
	case *ast.ValueSpec:
		return s.Doc
	}
	return nil
}

// markerMethod returns the marker method of a category interface: its
// only method, unexported and without parameters or results.
func markerMethod(ts *ast.TypeSpec) string {
	iface, ok := ts.Type.(*ast.InterfaceType)
	if !ok || ts.TypeParams != nil {
		return ""
	}
	marker := ""
	for _, field := range iface.Methods.List {
		if len(field.Names) == 0 {
			continue
		}
		fn, ok := field.Type.(*ast.FuncType)
		if marker != "" || len(field.Names) != 1 || field.Names[0].IsExported() || !ok ||
			fn.Params.NumFields() != 0 || fn.Results.NumFields() != 0 {
			return ""
		}
		marker = field.Names[0].Name
	}
	return marker
}

// usedPackages returns the names that src uses as package qualifiers.
func usedPackages(src string) (map[string]bool, error) {
	f, err := parser.ParseFile(token.NewFileSet(), "", "package main\n\n"+src, 0)
	if err != nil {
		return nil, err
	}
	used := make(map[string]bool)
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})
	return used, nil
}

// importName returns the name a file refers to an import by. Without an
// explicit name it guesses from the path, dropping a major version suffix
// and a gopkg.in style ".vN".
func importName(imp *ast.ImportSpec) string {
	if imp.Name != nil {
		return imp.Name.Name
	}
	p, err := strconv.Unquote(imp.Path.Value)
	if err != nil {
		return ""
	}
	base := path.Base(p)
	if len(base) > 1 && base[0] == 'v' && strings.Trim(base[1:], "0123456789") == "" && path.Dir(p) != "." {
		base = path.Base(path.Dir(p))
	}
	if i := strings.Index(base, "."); i > 0 {
		base = base[:i]
	}
	return base
}

// templateCategoriesHeader returns the comment that opens the template's
// categories.go, which tells dream what the file is for.
func templateCategoriesHeader() string {
	src, err := templateFS.ReadFile("template/categories.go.tmpl")
	if err != nil {
		return ""
	}
	f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.ParseComments)
	if err != nil || len(f.Comments) == 0 || len(f.Decls) == 0 || f.Comments[0].End() > f.Decls[0].Pos() {
		return ""
	}
	var lines []string
	for _, c := range f.Comments[0].List {
		lines = append(lines, c.Text)
	}
	return strings.Join(lines, "\n")
}

func readModuleFile(fsys workspaceapi.FileSystem, name string) ([]byte, error) {
	f, err := fsys.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return data, nil
}

func writeModuleFile(fsys workspaceapi.FileSystem, name string, data []byte) error {
	f, err := fsys.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	return f.Close()
}
