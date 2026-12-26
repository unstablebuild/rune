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

package diffview

import (
	"fmt"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/vctrl"
)

// Position is a line of one side of a file.
type Position struct {
	// Side is SideOld or SideNew.
	Side Side
	// Line is zero-based.
	Line int
}

// Anchor is what a comment is about: lines of a file, or the whole file.
type Anchor struct {
	// Path names the file: its new path, or its old path when the file
	// was deleted.
	Path string
	// File is a comment on the whole file; Start and End are unused.
	File bool
	// Start and End are the first and the last line, inclusive. They may
	// be on different sides, as a range from a deleted line to the line
	// that replaced it is.
	Start, End Position
}

// Label names the lines of a, as "line 41", "lines 40–41", or "lines
// -40 to +41" for a range across sides.
func (a Anchor) Label() string {
	switch {
	case a.File:
		return "file"
	case a.Start == a.End:
		return fmt.Sprintf("line %d", a.End.Line+1)
	case a.Start.Side == a.End.Side:
		return fmt.Sprintf("lines %d–%d", a.Start.Line+1, a.End.Line+1)
	}
	return fmt.Sprintf("lines %s%d to %s%d", a.Start.Side.sign(), a.Start.Line+1, a.End.Side.sign(), a.End.Line+1)
}

func (s Side) sign() string {
	if s == SideOld {
		return "-"
	}
	return "+"
}

// Comment is a comment of a review.
type Comment struct {
	// ID identifies the comment in its Session.
	ID int
	// Author names who wrote the comment, as "Agent"; empty for the
	// user.
	Author string
	Anchor
	Body string
	// Quote is the anchored lines as a unified diff shows them, each
	// prefixed with '-', '+' or ' '.
	Quote []string
	// Outdated means the anchored lines are no longer in the diff: the
	// comment keeps the anchor and the quote it was written on.
	Outdated bool
}

// side is the side of a split view that shows c.
func (c Comment) side() Side {
	if c.File {
		return SideNew
	}
	return c.End.Side
}

// Review is what a user submits of a review: a summary and comments.
type Review struct {
	Summary  string
	Comments []Comment
}

// Empty reports whether r has neither a summary nor a comment.
func (r Review) Empty() bool {
	return strings.TrimSpace(r.Summary) == "" && len(r.Comments) == 0
}

// Files returns the number of files r comments on.
func (r Review) Files() int {
	seen := make(map[string]bool, len(r.Comments))
	for _, c := range r.Comments {
		seen[c.Path] = true
	}
	return len(seen)
}

// Markdown renders r as Markdown: the title as a heading when set, the
// summary, then the comments under the path of their file, each after
// the lines it is on.
func (r Review) Markdown(title string) string {
	return r.API(title, workspaceapi.URI{}, vctrl.Range{}).Markdown(title)
}

// API returns r as extensions read it: the review titled title of the
// changes rng makes to the repository at root.
func (r Review) API(title string, root workspaceapi.URI, rng vctrl.Range) diffapi.Review {
	ret := diffapi.Review{Title: title, Root: root, Base: rng.Base, Head: rng.Head, Summary: r.Summary}
	for _, c := range r.Comments {
		ret.Comments = append(ret.Comments, diffapi.Comment{
			Path:     c.Path,
			Author:   c.Author,
			File:     c.File,
			Start:    c.Start.api(),
			End:      c.End.api(),
			Body:     c.Body,
			Quote:    slices.Clone(c.Quote),
			Outdated: c.Outdated,
		})
	}
	return ret
}

func (p Position) api() diffapi.Position {
	side := diffapi.SideNew
	if p.Side == SideOld {
		side = diffapi.SideOld
	}
	return diffapi.Position{Side: side, Line: p.Line}
}

// CommentOf returns c as a review holds it, without an ID. A comment on
// the whole file keeps no lines.
func CommentOf(c diffapi.Comment) Comment {
	ret := Comment{
		Author:   c.Author,
		Anchor:   Anchor{Path: c.Path, File: c.File},
		Body:     c.Body,
		Quote:    slices.Clone(c.Quote),
		Outdated: c.Outdated,
	}
	if !c.File {
		ret.Start, ret.End = positionOf(c.Start), positionOf(c.End)
	}
	return ret
}

func positionOf(p diffapi.Position) Position {
	side := SideNew
	if p.Side == diffapi.SideOld {
		side = SideOld
	}
	return Position{Side: side, Line: p.Line}
}

// diffLine is a line of a file as a unified diff shows it.
type diffLine struct {
	kind LineKind
	// old and new are the lines on each side, -1 on a side the line is
	// not on.
	old, new int
	text     string
}

func (l diffLine) quote() string {
	switch l.kind {
	case LineDel:
		return "-" + l.text
	case LineAdd:
		return "+" + l.text
	}
	return " " + l.text
}

func (l diffLine) at(p Position) bool {
	if p.Side == SideOld {
		return l.old == p.Line
	}
	return l.new == p.Line
}

func (l diffLine) line(side Side) int {
	if side == SideOld {
		return l.old
	}
	return l.new
}

// unified returns the lines of d in the order a unified diff shows them:
// the deletions of a change above its additions.
func (d *FileData) unified() []diffLine {
	ret := make([]diffLine, 0, max(len(d.Old), len(d.New)))
	prevOld, prevNew := 0, 0
	context := func(toOld, toNew int) {
		for n := range max(0, min(toOld-prevOld, toNew-prevNew)) {
			ret = append(ret, diffLine{
				kind: LineContext, old: prevOld + n, new: prevNew + n, text: d.New[prevNew+n],
			})
		}
	}
	for _, b := range d.blocks {
		context(b.oldStart, b.newStart)
		for j := range b.oldCount {
			ret = append(ret, diffLine{kind: LineDel, old: b.oldStart + j, new: -1, text: d.Old[b.oldStart+j]})
		}
		for j := range b.newCount {
			ret = append(ret, diffLine{kind: LineAdd, old: -1, new: b.newStart + j, text: d.New[b.newStart+j]})
		}
		prevOld, prevNew = b.oldStart+b.oldCount, b.newStart+b.newCount
	}
	context(len(d.Old), len(d.New))
	return ret
}

// quoteOf returns the lines from start to end as Comment.Quote holds
// them; ok is false unless start comes at or before end.
func quoteOf(lines []diffLine, start, end Position) (quote []string, ok bool) {
	from := -1
	for i, l := range lines {
		if from < 0 && l.at(start) {
			from = i
		}
		if from >= 0 && l.at(end) {
			for _, q := range lines[from : i+1] {
				quote = append(quote, q.quote())
			}
			return quote, true
		}
	}
	return nil, false
}

// relocate finds quote in lines, nearest the line start was on, and
// returns where its first and last lines are now.
func relocate(lines []diffLine, quote []string, start, end Position) (Position, Position, bool) {
	best, bestDist := -1, 0
	for i := 0; i+len(quote) <= len(lines); i++ {
		match := true
		for j, q := range quote {
			if lines[i+j].quote() != q {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		dist := lines[i].line(start.Side) - start.Line
		dist = max(dist, -dist)
		if best < 0 || dist < bestDist {
			best, bestDist = i, dist
		}
	}
	if best < 0 || len(quote) == 0 {
		return Position{}, Position{}, false
	}
	last := lines[best+len(quote)-1]
	return Position{Side: start.Side, Line: lines[best].line(start.Side)},
		Position{Side: end.Side, Line: last.line(end.Side)}, true
}
