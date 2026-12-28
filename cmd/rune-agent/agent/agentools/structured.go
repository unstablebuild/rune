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
	"strconv"
	"strings"

	"unstable.build/rune/internal/agentenv"
)

// matchesDocument is the document of search matches, each a
// "path:line:text" line, which text shows one per line; partial says why
// they may not be all.
func matchesDocument(title, text string, results []string, partial string) *agentenv.Document {
	doc := &agentenv.Document{Kind: agentenv.KindMatches, Title: title, Text: text, Partial: partial}
	for _, r := range results {
		if m, ok := parseMatch(r); ok {
			doc.Items = append(doc.Items, m)
		}
	}
	return doc
}

// parseMatch parses "path:line:text" or "path:line:column:text".
func parseMatch(s string) (agentenv.Match, bool) {
	path, rest, ok := strings.Cut(s, ":")
	if !ok {
		return agentenv.Match{}, false
	}
	num, text, ok := strings.Cut(rest, ":")
	line, err := strconv.Atoi(num)
	if !ok || err != nil {
		return agentenv.Match{}, false
	}
	return agentenv.Match{Path: path, Line: line, Text: text}, true
}

// filesDocument is the document of a list of paths, which text shows one
// per line; a path that ends with "/" is a directory.
func filesDocument(title, text string, paths []string, partial string) *agentenv.Document {
	doc := &agentenv.Document{Kind: agentenv.KindFiles, Title: title, Text: text, Partial: partial}
	for _, p := range paths {
		dir := strings.HasSuffix(p, "/")
		doc.Items = append(doc.Items, agentenv.FileEntry{Path: strings.TrimSuffix(p, "/"), Dir: dir})
	}
	return doc
}
