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
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	// MaxSectionLines bounds the lines Sections reads.
	MaxSectionLines = 200_000
	// ChunkLines is the size of the sections of a text without any
	// structure Sections recognizes.
	ChunkLines = 200
	// maxSections bounds the sections one call returns.
	maxSections = 2000
)

// Section is a range of a document's lines, numbered as its FirstLine
// numbers them, inclusive.
type Section struct {
	// Kind is file or hunk for a diff, heading for markdown, declaration
	// for source, path for a list of locations, test for test output,
	// and chunk when nothing more is known.
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Level int    `json:"level"`
}

// SectionsResult holds the sections of a document and how they were
// found.
type SectionsResult struct {
	Sections []Section
	// Structure names what Sections recognized: diff, markdown, source,
	// locations, tests or chunks.
	Structure string
	// Partial says why the sections do not cover the whole document.
	Partial string
}

var (
	declPattern = regexp.MustCompile(`^(func|type|class|def|async def|interface|struct|enum|trait|impl|fn|pub|export|module|package|const|var|let|object|protocol|extension|local function|function)\b`)
	locPattern  = regexp.MustCompile(`^([^\s:][^:]*):(\d+)[:\s]`)
	testPattern = regexp.MustCompile(`^(=== RUN|--- (FAIL|PASS|SKIP)|FAIL\s|ok\s+\S|PASS$|FAIL$)`)
	mdHeading   = regexp.MustCompile(`^(#{1,6})\s+(.+)`)
)

// Sections divides document id into the sections its structure shows,
// falling back to chunks of ChunkLines lines.
func Sections(s Store, dialogue, id string) (SectionsResult, error) {
	d, err := s.Get(dialogue, id)
	if err != nil {
		return SectionsResult{}, err
	}
	last := min(d.LastLine(), d.FirstLine()+MaxSectionLines-1)
	lines, err := s.ReadLines(dialogue, d.ID, d.FirstLine(), last)
	if err != nil {
		return SectionsResult{}, err
	}
	res := SectionsResult{}
	if last < d.LastLine() {
		res.Partial = "only the first " + plural(MaxSectionLines, "line") + " were divided"
	}
	first := d.FirstLine()
	switch {
	case isDiff(lines):
		res.Structure, res.Sections = "diff", diffSections(lines, first)
	case isMarkdown(d, lines):
		res.Structure, res.Sections = "markdown", headingSections(lines, first)
	case d.Kind == KindSource:
		res.Structure, res.Sections = "source", declSections(lines, first)
	case d.Kind == KindMatches || d.Kind == KindLocations || d.Kind == KindDiagnostics || d.Kind == KindSymbols:
		res.Structure, res.Sections = "locations", pathSections(lines, first)
	case d.Kind == KindProcess && countMatches(lines, testPattern) >= 2:
		res.Structure, res.Sections = "tests", testSections(lines, first)
	}
	if len(res.Sections) == 0 {
		res.Structure, res.Sections = "chunks", chunkSections(len(lines), first)
	}
	closeSections := func(secs []Section, end int) {
		for i := range secs {
			secs[i].End = end
			for j := i + 1; j < len(secs); j++ {
				if secs[j].Level <= secs[i].Level {
					secs[i].End = secs[j].Start - 1
					break
				}
			}
		}
	}
	if res.Structure != "chunks" {
		closeSections(res.Sections, first+len(lines)-1)
	}
	if d.Kind == KindProcess && d.Items > 0 {
		diags, err := diagnosticSections(s, dialogue, d)
		if err != nil {
			return SectionsResult{}, err
		}
		res.Structure += " and diagnostics"
		res.Sections = append(res.Sections, diags...)
		slices.SortStableFunc(res.Sections, func(a, b Section) int { return a.Start - b.Start })
	}
	if len(res.Sections) > maxSections {
		res.Sections = res.Sections[:maxSections]
		res.Partial = JoinReasons(res.Partial, "only the first "+plural(maxSections, "section")+" are listed")
	}
	return res, nil
}

func isDiff(lines []string) bool {
	for i, l := range lines {
		if strings.HasPrefix(l, "diff --git ") ||
			(strings.HasPrefix(l, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ ")) {
			return true
		}
	}
	return false
}

func isMarkdown(d Descriptor, lines []string) bool {
	if d.Source != nil {
		ext := strings.ToLower(path.Ext(d.Source.Path))
		return ext == ".md" || ext == ".markdown"
	}
	return d.Kind == KindText && countMatches(lines, mdHeading) >= 2
}

func countMatches(lines []string, re *regexp.Regexp) int {
	n := 0
	for _, l := range lines {
		if re.MatchString(l) {
			n++
		}
	}
	return n
}

func diffSections(lines []string, first int) []Section {
	git := false
	for _, l := range lines {
		if strings.HasPrefix(l, "diff --git ") {
			git = true
			break
		}
	}
	var secs []Section
	for i, l := range lines {
		switch {
		case git && strings.HasPrefix(l, "diff --git "):
			secs = append(secs, Section{Kind: "file", Title: strings.TrimPrefix(l, "diff --git "), Start: first + i, Level: 1})
		case !git && strings.HasPrefix(l, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ "):
			secs = append(secs, Section{Kind: "file", Title: strings.TrimPrefix(lines[i+1], "+++ "), Start: first + i, Level: 1})
		case strings.HasPrefix(l, "@@ "):
			secs = append(secs, Section{Kind: "hunk", Title: l, Start: first + i, Level: 2})
		}
	}
	return secs
}

func headingSections(lines []string, first int) []Section {
	var secs []Section
	fence := false
	for i, l := range lines {
		if strings.HasPrefix(l, "```") {
			fence = !fence
		}
		if fence {
			continue
		}
		if m := mdHeading.FindStringSubmatch(l); m != nil {
			secs = append(secs, Section{Kind: "heading", Title: strings.TrimSpace(m[2]), Start: first + i, Level: len(m[1])})
		}
	}
	return secs
}

func declSections(lines []string, first int) []Section {
	var secs []Section
	for i, l := range lines {
		if declPattern.MatchString(l) {
			secs = append(secs, Section{Kind: "declaration", Title: clip(l), Start: first + i, Level: 1})
		}
	}
	return secs
}

func pathSections(lines []string, first int) []Section {
	var secs []Section
	cur := ""
	for i, l := range lines {
		m := locPattern.FindStringSubmatch(l)
		if m == nil || m[1] == cur {
			continue
		}
		cur = m[1]
		secs = append(secs, Section{Kind: "path", Title: cur, Start: first + i, Level: 1})
	}
	return secs
}

func testSections(lines []string, first int) []Section {
	var secs []Section
	for i, l := range lines {
		if strings.HasPrefix(l, "=== RUN") || strings.HasPrefix(l, "--- FAIL") || strings.HasPrefix(l, "FAIL\t") ||
			strings.HasPrefix(l, "ok ") {
			secs = append(secs, Section{Kind: "test", Title: strings.TrimSpace(l), Start: first + i, Level: 1})
		}
	}
	return secs
}

func chunkSections(n, first int) []Section {
	var secs []Section
	for start := 0; start < n; start += ChunkLines {
		end := min(start+ChunkLines, n)
		secs = append(secs, Section{
			Kind: "chunk", Title: "lines", Start: first + start, End: first + end - 1, Level: 1,
		})
	}
	return secs
}

// diagnosticSections are the lines of process document d that its
// diagnostics were read from.
func diagnosticSections(s Store, dialogue string, d Descriptor) ([]Section, error) {
	raw, err := s.ReadItems(dialogue, d.ID, 0, maxSections)
	if err != nil {
		return nil, err
	}
	secs := make([]Section, 0, len(raw))
	for _, r := range raw {
		var diag Diagnostic
		if json.Unmarshal(r, &diag) != nil || diag.DocLine == 0 {
			continue
		}
		secs = append(secs, Section{
			Kind:  "diagnostic",
			Title: clip(fmt.Sprintf("%s %s:%d: %s", diag.Severity, diag.Path, diag.Line, diag.Message)),
			Start: diag.DocLine, End: diag.DocLine, Level: 2,
		})
	}
	return secs, nil
}
