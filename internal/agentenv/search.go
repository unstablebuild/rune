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

package agentenv

import (
	"errors"
	"fmt"
	"regexp"
)

const (
	// DefaultSearchLimit is the matches a page holds when its search sets
	// no limit.
	DefaultSearchLimit = 50
	// MaxSearchLimit bounds the matches of one page.
	MaxSearchLimit = 500
	// MaxSearchContext bounds the lines shown around a match.
	MaxSearchContext = 10
	// MaxSearchBytes bounds the text one page scans, so that a search of
	// a long conversation stops and continues rather than reading it all.
	MaxSearchBytes   = 64 << 20
	searchChunkLines = 2000
)

// SearchOptions select what Search matches.
type SearchOptions struct {
	// Pattern is an RE2 regular expression, or a literal with Literal.
	Pattern    string
	Literal    bool
	IgnoreCase bool
	// Context is the lines to show before and after each match.
	Context int
	Limit   int
}

func (o SearchOptions) key() string {
	return QueryKey(o.Pattern, o.Literal, o.IgnoreCase, o.Context, o.Limit)
}

// SearchHit is a line of a document that matches.
type SearchHit struct {
	Doc Descriptor
	// Line numbers the line as Doc.FirstLine numbers them.
	Line int
	// Column is the byte offset of the match in Text.
	Column int
	Text   string
	Before []string
	After  []string
}

// SearchResult is a page of matches.
type SearchResult struct {
	Hits []SearchHit
	// Next continues the search, when it stopped before the end.
	Next string
	// Searched counts the documents the page looked at; Skipped lists
	// those it could not read, with why.
	Searched int
	Skipped  []string
}

// Search finds the lines of the documents ids of dialogue that match
// opts, in the order ids name them. A non-empty token resumes the search
// an earlier page's Next continues, over the documents it searched then;
// ids may then be nil, and must otherwise name the same documents.
func Search(s Store, dialogue string, ids []string, opts SearchOptions, token string) (SearchResult, error) {
	if opts.Pattern == "" {
		return SearchResult{}, errors.New("pattern is required")
	}
	expr := opts.Pattern
	if opts.Literal {
		expr = regexp.QuoteMeta(expr)
	}
	if opts.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return SearchResult{}, fmt.Errorf("invalid pattern: %w", err)
	}
	opts.Context = min(max(opts.Context, 0), MaxSearchContext)
	if opts.Limit <= 0 {
		opts.Limit = DefaultSearchLimit
	}
	opts.Limit = min(opts.Limit, MaxSearchLimit)
	pos := Continuation{Op: "search", Docs: ids, Query: opts.key()}
	if token != "" {
		c, err := DecodeContinuation(token, "search", ids, pos.Query)
		if err != nil {
			return SearchResult{}, err
		}
		pos, ids = c, c.Docs
	}
	var res SearchResult
	var scanned int64
	for ; pos.Doc < len(ids); pos.Doc, pos.Line = pos.Doc+1, 0 {
		d, err := s.Get(dialogue, ids[pos.Doc])
		if err != nil {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", ids[pos.Doc], err))
			continue
		}
		switch {
		case d.Withheld != "":
			res.Skipped = append(res.Skipped, d.ID+": its content was withheld")
			continue
		case d.Expired:
			res.Skipped = append(res.Skipped, d.ID+": its content expired")
			continue
		}
		res.Searched++
		line := max(pos.Line, d.FirstLine())
		for line <= d.LastLine() {
			if scanned >= MaxSearchBytes {
				pos.Line = line
				res.Next = pos.Encode()
				return res, nil
			}
			lines, err := s.ReadLines(dialogue, d.ID, line, line+searchChunkLines-1)
			if err != nil {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %v", d.ID, err))
				break
			}
			if len(lines) == 0 {
				break
			}
			for i, text := range lines {
				scanned += int64(len(text)) + 1
				loc := re.FindStringIndex(text)
				if loc == nil {
					continue
				}
				n := line + i
				hit := SearchHit{Doc: d, Line: n, Column: loc[0], Text: text}
				if opts.Context > 0 {
					hit.Before, _ = s.ReadLines(dialogue, d.ID, n-opts.Context, n-1)
					hit.After, _ = s.ReadLines(dialogue, d.ID, n+1, n+opts.Context)
				}
				res.Hits = append(res.Hits, hit)
				if len(res.Hits) == opts.Limit {
					next := pos
					next.Line = n + 1
					if next.Line > d.LastLine() {
						next.Doc, next.Line = next.Doc+1, 0
					}
					if next.Doc < len(ids) {
						res.Next = next.Encode()
					}
					return res, nil
				}
			}
			line += len(lines)
		}
	}
	return res, nil
}
