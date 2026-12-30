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

// Package ansiart draws the ANSI art that bash scripts print.
package ansiart

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"

	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/term/vte"
)

// MaxSize bounds each side, in cells, of the art Render returns. Art
// larger than a window is clipped anyway.
const MaxSize = 256

// MaxOutput bounds, in bytes, the output Render replays.
const MaxOutput = 64 << 10

// Render replays data, the output of a program written for a terminal, on
// a terminal screen and returns the cells it drew, trimmed to the blank
// rows and columns around them. A space keeps its row or column when it
// has a background colour or an attribute. A row ends at the last cell
// data draws in it, so it may be shorter than the art is wide, or empty.
// Render returns nil when data draws nothing, and fails when data is
// longer than [MaxOutput]. The screen is [MaxSize] columns wide and has a
// row for every line of data, or up to the lowest row data moves the
// cursor to, up to [MaxSize]. It does not wrap lines: the end of a longer
// line is lost, and so are the first lines of longer output.
func Render(data []byte) ([][]term.Cell, error) {
	if len(data) > MaxOutput {
		return nil, fmt.Errorf("the output is longer than %d KiB", MaxOutput>>10)
	}
	// A pipe, unlike a terminal, leaves the carriage return out of the
	// line feeds a program prints.
	data = bytes.ReplaceAll(bytes.ReplaceAll(data, crlf, lf), lf, crlf)
	// Every glyph written costs as much as the screen has rows, so the
	// screen is no taller than the output.
	rows := bytes.Count(data, lf) + 1
	for _, m := range cursorRow.FindAllSubmatch(data, -1) {
		if row, err := strconv.Atoi(string(m[1])); err == nil {
			rows = max(rows, row)
		}
	}
	rows = min(MaxSize, rows)
	buf, _, err := vte.Replay(MaxSize, rows, append([]byte(noAutoWrap), data...))
	if err != nil {
		return nil, err
	}
	return trim(buf.RawCells()), nil
}

const noAutoWrap = "\x1b[?7l"

// cursorRow matches the sequences that move the cursor to a row: CUP, HVP
// and VPA.
var cursorRow = regexp.MustCompile(`\x1b\[(\d+)(?:;\d*)?[Hfd]`)

var (
	lf   = []byte("\n")
	crlf = []byte("\r\n")
)

// trim returns the part of cells between the blank rows and columns at
// their edges, or nil when every cell is blank. Blank cells take a column
// each, so the blank columns on the left are as many cells in every row
// that has more.
func trim(cells [][]term.Cell) [][]term.Cell {
	top, bottom := len(cells), 0
	left, right := -1, 0
	for y, row := range cells {
		col := 0
		for x, c := range row {
			if !blank(c) {
				top, bottom = min(top, y), y+1
				if left < 0 || x < left {
					left = x
				}
				right = max(right, col+width(c))
			}
			col += width(c)
		}
	}
	if left < 0 {
		return nil
	}
	ret := make([][]term.Cell, 0, bottom-top)
	for _, row := range cells[top:bottom] {
		row = row[min(left, len(row)):]
		end, col := 0, 0
		for end < len(row) && col < right-left {
			col += width(row[end])
			end++
		}
		ret = append(ret, row[:end])
	}
	return ret
}

// width returns the columns c takes on the screen.
func width(c term.Cell) int {
	return max(1, int(c.Width))
}

func blank(c term.Cell) bool {
	return (c.Ch == 0 || c.Ch == ' ') && c.Bg == term.ColorDefault && c.Attrs == 0
}
