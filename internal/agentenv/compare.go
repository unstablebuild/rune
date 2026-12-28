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
	"fmt"
	"slices"
	"strings"

	"github.com/sergi/go-diff/diffmatchpatch"
)

// DefaultContext is the unchanged lines a hunk shows around a change.
const DefaultContext = 3

// Hunk is a run of changed lines with the unchanged lines around them.
type Hunk struct {
	// OldStart and NewStart number the hunk's first line on each side,
	// 1-based, even when that side has no lines: it is then the line the
	// hunk would come before.
	OldStart int `json:"old_start"`
	OldLines int `json:"old_lines"`
	NewStart int `json:"new_start"`
	NewLines int `json:"new_lines"`
	// Lines are prefixed with ' ' for unchanged, '-' for removed and '+'
	// for added lines.
	Lines []string `json:"lines"`
}

// Header returns the hunk's unified diff header.
func (h Hunk) Header() string {
	side := func(start, n int) string {
		if n == 0 {
			start--
		}
		if n == 1 {
			return fmt.Sprint(start)
		}
		return fmt.Sprintf("%d,%d", start, n)
	}
	return fmt.Sprintf("@@ -%s +%s @@", side(h.OldStart, h.OldLines), side(h.NewStart, h.NewLines))
}

// Old returns the hunk's lines as they were.
func (h Hunk) Old() []string { return h.side('+') }

// New returns the hunk's lines as they are after it.
func (h Hunk) New() []string { return h.side('-') }

func (h Hunk) side(skip byte) []string {
	out := make([]string, 0, len(h.Lines))
	for _, l := range h.Lines {
		if l != "" && l[0] != skip {
			out = append(out, l[1:])
		}
	}
	return out
}

// Invert returns the hunk that undoes h.
func (h Hunk) Invert() Hunk {
	inv := Hunk{OldStart: h.NewStart, OldLines: h.NewLines, NewStart: h.OldStart, NewLines: h.OldLines}
	inv.Lines = make([]string, len(h.Lines))
	for i, l := range h.Lines {
		switch l[0] {
		case '-':
			inv.Lines[i] = "+" + l[1:]
		case '+':
			inv.Lines[i] = "-" + l[1:]
		default:
			inv.Lines[i] = l
		}
	}
	return inv
}

// Stats counts the lines hunks add and remove.
func Stats(hunks []Hunk) (added, removed int) {
	for _, h := range hunks {
		for _, l := range h.Lines {
			switch l[0] {
			case '+':
				added++
			case '-':
				removed++
			}
		}
	}
	return added, removed
}

// SplitLines splits text into lines without their line breaks.
func SplitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// LineDiff returns the hunks that change lines a into lines b, each with
// context unchanged lines around its changes.
func LineDiff(a, b []string, context int) []Hunk {
	type op struct {
		kind byte
		text string
	}
	dmp := diffmatchpatch.New()
	join := func(lines []string) string {
		if len(lines) == 0 {
			return ""
		}
		return strings.Join(lines, "\n") + "\n"
	}
	ca, cb, table := dmp.DiffLinesToChars(join(a), join(b))
	var ops []op
	for _, d := range dmp.DiffCharsToLines(dmp.DiffMain(ca, cb, false), table) {
		kind := byte(' ')
		switch d.Type {
		case diffmatchpatch.DiffDelete:
			kind = '-'
		case diffmatchpatch.DiffInsert:
			kind = '+'
		}
		for _, l := range SplitLines(d.Text) {
			ops = append(ops, op{kind, l})
		}
	}
	// oldAt[i] and newAt[i] number the line ops[i] is at on each side.
	oldAt, newAt := make([]int, len(ops)+1), make([]int, len(ops)+1)
	o, n := 1, 1
	for i, p := range ops {
		oldAt[i], newAt[i] = o, n
		if p.kind != '+' {
			o++
		}
		if p.kind != '-' {
			n++
		}
	}
	oldAt[len(ops)], newAt[len(ops)] = o, n

	var hunks []Hunk
	prevEnd := 0
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(i-context, prevEnd)
		j := i
		for {
			for j < len(ops) && ops[j].kind != ' ' {
				j++
			}
			k := j
			for k < len(ops) && ops[k].kind == ' ' {
				k++
			}
			if k == len(ops) || k-j > 2*context {
				break
			}
			j = k
		}
		end := min(j+context, len(ops))
		h := Hunk{OldStart: oldAt[start], NewStart: newAt[start]}
		for _, p := range ops[start:end] {
			h.Lines = append(h.Lines, string(p.kind)+p.text)
			if p.kind != '+' {
				h.OldLines++
			}
			if p.kind != '-' {
				h.NewLines++
			}
		}
		hunks = append(hunks, h)
		prevEnd, i = end, end
	}
	return hunks
}

// Unified renders hunks as a unified diff of oldName into newName.
func Unified(oldName, newName string, hunks []Hunk) string {
	if len(hunks) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", oldName, newName)
	for _, h := range hunks {
		b.WriteString(h.Header())
		b.WriteByte('\n')
		for _, l := range h.Lines {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// ApplyHunks applies hunks, which change some earlier version of a file,
// to cur, the lines it has now. A hunk applies where its old lines still
// are, at most maxShift lines away from where the hunk puts them; one
// that does not is a conflict and changes nothing, while the others
// still apply. It returns the new lines and the indexes of the hunks
// that applied and of those that conflicted.
func ApplyHunks(cur []string, hunks []Hunk, maxShift int) (out []string, applied, conflicts []int) {
	out = slices.Clone(cur)
	order := make([]int, len(hunks))
	for i := range order {
		order[i] = i
	}
	// From the last hunk back, so that applying one leaves the positions
	// of those before it as they were.
	slices.SortStableFunc(order, func(a, b int) int { return hunks[b].OldStart - hunks[a].OldStart })
	for _, i := range order {
		h := hunks[i]
		old := h.Old()
		at := -1
		want := h.OldStart - 1
		if len(old) == 0 {
			// Only a hunk that fills an empty file has no old lines to
			// find.
			if len(out) == 0 {
				at = 0
			}
		} else {
			for shift := 0; shift <= maxShift && at < 0; shift++ {
				for _, p := range []int{want - shift, want + shift} {
					if p >= 0 && p+len(old) <= len(out) && slices.Equal(out[p:p+len(old)], old) {
						at = p
						break
					}
				}
			}
		}
		if at < 0 {
			conflicts = append(conflicts, i)
			continue
		}
		out = slices.Concat(out[:at], h.New(), out[at+len(old):])
		applied = append(applied, i)
	}
	slices.Sort(applied)
	slices.Sort(conflicts)
	return out, applied, conflicts
}
