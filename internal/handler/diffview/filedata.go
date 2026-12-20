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
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sergi/go-diff/diffmatchpatch"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/term/graphemecluster"

	"unstable.build/rune/internal/ide/vctrl"
)

// FileData is the content of one file of a diff. Build it with
// NewFileData off the UI goroutine and hand it to Session.SetFileData.
type FileData struct {
	Old, New []string
	// Notice, when set, is shown instead of the lines.
	Notice string

	blocks []block
}

// block is a run of changed lines: oldCount lines of the old side
// replaced by newCount lines of the new side.
type block struct {
	oldStart, oldCount int
	newStart, newCount int
	// oldEmph[j] and newEmph[j] are the changed runes of the j-th
	// deleted and added line; only lines paired across sides have any.
	oldEmph, newEmph [][]RuneRange
}

// emphasisTimeout bounds the word diff of one line pair.
const emphasisTimeout = 20 * time.Millisecond

// NewFileData builds the content of the file c from its zero-context
// hunks and the content of both sides. maxEmphasis bounds the length of
// the line pairs whose changed words are emphasised.
func NewFileData(c vctrl.FileChange, d vctrl.FileDiff, old, new []byte, maxEmphasis int) FileData {
	if c.Binary {
		return FileData{Notice: "Binary file not shown."}
	}
	ret := FileData{Old: splitLines(old), New: splitLines(new)}
	for _, h := range d.Hunks {
		b := block{oldCount: int(h.OrigLines), newCount: int(h.NewLines)}
		// git names the line an empty side follows rather than the
		// one it starts at.
		b.oldStart = int(h.OrigStartLine)
		if b.oldCount > 0 {
			b.oldStart--
		}
		b.newStart = int(h.NewStartLine)
		if b.newCount > 0 {
			b.newStart--
		}
		b.oldStart = min(max(0, b.oldStart), len(ret.Old))
		b.newStart = min(max(0, b.newStart), len(ret.New))
		b.oldCount = min(b.oldCount, len(ret.Old)-b.oldStart)
		b.newCount = min(b.newCount, len(ret.New)-b.newStart)
		if b.oldCount == 0 && b.newCount == 0 {
			continue
		}
		if n := len(ret.blocks); n > 0 {
			prev := ret.blocks[n-1]
			if b.oldStart < prev.oldStart+prev.oldCount ||
				b.newStart < prev.newStart+prev.newCount {
				continue
			}
		}
		ret.emphasize(&b, maxEmphasis)
		ret.blocks = append(ret.blocks, b)
	}
	if len(ret.blocks) == 0 {
		switch {
		case c.Status == vctrl.ChangeRenamed || c.Status == vctrl.ChangeCopied:
			ret.Notice = "File renamed without changes."
		case len(ret.New) == 0 && len(ret.Old) == 0:
			ret.Notice = "Empty file."
		default:
			ret.Notice = "No changes to show."
		}
	}
	return ret
}

func splitLines(content []byte) []string {
	if len(content) == 0 {
		return nil
	}
	lines := strings.Split(string(content), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

func (d *FileData) emphasize(b *block, maxRunes int) {
	pairs := min(b.oldCount, b.newCount)
	if maxRunes <= 0 || pairs == 0 {
		return
	}
	b.oldEmph = make([][]RuneRange, pairs)
	b.newEmph = make([][]RuneRange, pairs)
	for j := range pairs {
		b.oldEmph[j], b.newEmph[j] = wordDiff(
			d.Old[b.oldStart+j], d.New[b.newStart+j], maxRunes)
	}
}

// wordDiff returns the runes that differ between a line and the line
// that replaced it, or nothing when the two are too long to compare or
// too different for the emphasis to help.
func wordDiff(a, b string, maxRunes int) (old, new []RuneRange) {
	la, lb := utf8.RuneCountInString(a), utf8.RuneCountInString(b)
	if la > maxRunes || lb > maxRunes || (la == 0 && lb == 0) {
		return nil, nil
	}
	dmp := diffmatchpatch.New()
	dmp.DiffTimeout = emphasisTimeout
	diffs := dmp.DiffCleanupSemantic(dmp.DiffMain(a, b, false))

	var equal, x, y int
	for _, df := range diffs {
		n := utf8.RuneCountInString(df.Text)
		switch df.Type {
		case diffmatchpatch.DiffEqual:
			equal += n
			x += n
			y += n
		case diffmatchpatch.DiffDelete:
			old = append(old, RuneRange{From: x, To: x + n})
			x += n
		case diffmatchpatch.DiffInsert:
			new = append(new, RuneRange{From: y, To: y + n})
			y += n
		}
	}
	// Emphasis that covers most of both lines only repeats the tint.
	if equal*2 < max(la, lb) || equal == 0 {
		return nil, nil
	}
	return old, new
}

func (d *FileData) emphasis(side Side, line int) []RuneRange {
	switch side {
	case SideOld:
		i := sort.Search(len(d.blocks), func(i int) bool {
			return d.blocks[i].oldStart+d.blocks[i].oldCount > line
		})
		if i < len(d.blocks) {
			b := d.blocks[i]
			if j := line - b.oldStart; j >= 0 && j < len(b.oldEmph) {
				return b.oldEmph[j]
			}
		}
	case SideNew:
		i := sort.Search(len(d.blocks), func(i int) bool {
			return d.blocks[i].newStart+d.blocks[i].newCount > line
		})
		if i < len(d.blocks) {
			b := d.blocks[i]
			if j := line - b.newStart; j >= 0 && j < len(b.newEmph) {
				return b.newEmph[j]
			}
		}
	}
	return nil
}

// SyntaxSpans groups highlights of content, whose lines are lines, by
// line, keeping their order.
func SyntaxSpans(lines []string, locs []textapi.Location) [][]Span {
	ret := make([][]Span, len(lines))
	for _, l := range locs {
		for y := max(0, l.From.Y); y <= l.To.Y && y < len(lines); y++ {
			from, to := 0, utf8.RuneCountInString(lines[y])
			if y == l.From.Y {
				from = l.From.X
			}
			if y == l.To.Y {
				to = min(to, l.To.X)
			}
			if from >= to {
				continue
			}
			ret[y] = append(ret[y], Span{RuneRange: RuneRange{From: from, To: to}, Attr: l.Attr})
		}
	}
	return ret
}

// CellWidth is the number of cells r takes when drawn at column x.
func CellWidth(r rune, x, tabWidth int) int {
	if r == '\t' {
		return tabWidth - x%tabWidth
	}
	if r < 0x80 {
		return 1
	}
	return max(1, graphemecluster.StringWidth(string(r)))
}
