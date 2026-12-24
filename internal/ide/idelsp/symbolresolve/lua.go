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

package symbolresolve

import (
	"path"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// Lua is the symbol-resolution spec for Lua. A module is the file
// require() loads it from, named by its dotted path from the workspace
// root the way the default package.path (`?.lua;?/init.lua`) spells it,
// so pkg/strings/init.lua is pkg.strings. Other modules reach its members
// through the local that binds the require (`local strings =
// require("pkg.strings")`). Lua has no visibility: whatever a module
// returns is reachable, which the definitions do not show, so every name
// is treated as visible. A package's init.lua re-exports the fields of
// the table it returns.
var Lua = &Spec{
	LangID: "lua",
	RefQueries: []RefQuery{
		{
			Query:         `(dot_index_expression table: (identifier) @pkg field: (identifier) @sym)`,
			Captures:      []string{"pkg", "sym"},
			RequireImport: true,
		},
		{
			Query:         `(method_index_expression table: (identifier) @pkg method: (identifier) @sym)`,
			Captures:      []string{"pkg", "sym"},
			RequireImport: true,
		},
	},
	ImportPathQuery:     luaRequireQuery,
	ImportPathCaptures:  []string{"path"},
	ImportAliasQuery:    luaRequireQuery,
	ImportAliasCaptures: []string{"alias", "path"},
	IsExported:          func(string) bool { return true },
	NestedModules:       true,
	Qualifier:           luaModuleFromURI,
	DisplayPathFromURI:  luaDirFromURI,
	Extensions:          []string{".lua"},
	// `function T.f()` and `function T:m()` both define a member of the
	// table T.
	MethodDefQuery: `(function_declaration name: [` +
		`(dot_index_expression table: (identifier) @recv field: (identifier) @method) ` +
		`(method_index_expression table: (identifier) @recv method: (identifier) @method)])`,
	MethodDefCaptures: []string{"recv", "method"},
	ReexportQuery: `(chunk (return_statement (expression_list ` +
		`(table_constructor (field name: (identifier) @name)))))`,
	ReexportCaptures: []string{"name"},
	ReexportFiles:    []string{"init.lua"},
}

// luaRequireQuery binds a local to a module: `local x = require("a.b")`
// or `local x = require "a.b"`. Only a require whose sole argument is a
// string literal names a statically known module.
const luaRequireQuery = `(variable_declaration (assignment_statement ` +
	`(variable_list . name: (identifier) @alias .) ` +
	`(expression_list . value: (function_call name: (identifier) @_require ` +
	`arguments: (arguments . (string content: (string_content) @path) .)) .)) ` +
	`(#eq? @_require "require"))`

// luaModuleFromURI derives the module name require() would load a file
// by: its path from the context root with dots for slashes, without the
// .lua extension or a trailing init, and without a leading lua directory,
// which Neovim puts on package.path for every plugin. A file outside the
// root keeps its base name, or its directory's for an init.lua.
func luaModuleFromURI(qc QualifierContext, uri string) string {
	parsed, err := workspaceapi.ParseURI(uri)
	if err != nil {
		return uri
	}
	rel := qc.relPath(parsed)
	if rel == "" {
		rel = path.Base(parsed.Path())
		if rel == "init.lua" {
			return path.Base(path.Dir(parsed.Path()))
		}
	}
	segments := strings.Split(strings.TrimSuffix(rel, ".lua"), "/")
	if len(segments) > 1 && segments[len(segments)-1] == "init" {
		segments = segments[:len(segments)-1]
	}
	if len(segments) > 1 && segments[0] == "lua" {
		segments = segments[1:]
	}
	return strings.Join(segments, ".")
}

// luaDirFromURI returns the directory path of a file URI.
func luaDirFromURI(uri string) string {
	parsed, err := workspaceapi.ParseURI(uri)
	if err != nil {
		return uri
	}
	return path.Dir(parsed.Path())
}
