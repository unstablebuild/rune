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

package gui

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	ebiten "github.com/hajimehoshi/ebiten/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/cell"
)

// cellRow renders text as a cell row, expanding wide runes into a cell
// carrying the rune plus a Ch == 0 continuation half, as the writer does.
func cellRow(text string) []term.Cell {
	var row []term.Cell
	for _, r := range text {
		width := 1
		if utf8.RuneLen(r) > 2 {
			width = 2
		}
		row = append(row, term.Cell{Ch: r, Width: uint8(width)})
		for range width - 1 {
			row = append(row, term.Cell{})
		}
	}
	return row
}

// writeRow draws text at row y, one rune per cell.
func writeRow(w term.Writer, y int, text string) {
	x := 0
	for _, r := range text {
		w.SetCell(term.Coordinates{X: x, Y: y}, term.Cell{Ch: r, Width: 1})
		x++
	}
}

// runeRow builds a row one cell per rune, bypassing cellRow's UTF-8
// handling so a test can plant code points no string can hold.
func runeRow(runes ...rune) []term.Cell {
	row := make([]term.Cell, len(runes))
	for i, r := range runes {
		row[i] = term.Cell{Ch: r, Width: 1}
	}
	return row
}

// clusterCell renders one grapheme cluster the way the writer does: the
// leading code point in Ch, the rest of the cluster in Combining, and a
// Ch == 0 continuation half for every extra column it occupies.
func clusterCell(width int, runes ...rune) []term.Cell {
	cell := term.Cell{Ch: runes[0], Width: uint8(width)}
	if len(runes) > 1 {
		cell.SetCombining(runes[1:])
	}
	row := []term.Cell{cell}
	for range width - 1 {
		row = append(row, term.Cell{})
	}
	return row
}

const (
	zeroWidthJoiner  = '\u200d'
	combiningAcute   = '\u0301'
	variationSelect  = '\ufe0f'
	regionalJ        = '\U0001F1EF'
	regionalP        = '\U0001F1F5'
	skinToneModifier = '\U0001F3FD'
)

// markWrapped records on each listed row that its line overflowed and
// continues on the next one, which is how the terminal and the editor
// report a wrap.
func markWrapped(grid [][]term.Cell, rows ...int) [][]term.Cell {
	for _, y := range rows {
		row := grid[y]
		end := len(row)
		for end > 0 && row[end-1].Ch == 0 {
			end--
		}
		row[end-1].Bytes = cell.WrapMarker
	}
	return grid
}

func TestRowScannerScanRow(t *testing.T) {
	suite := []struct {
		description string
		row         []term.Cell
		expected    []linkSpan
	}{
		{
			description: "no urls",
			row:         cellRow("just some prose with a colon: here"),
		},
		{
			description: "bare https url",
			row:         cellRow("https://example.com"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 19, kind: linkScheme, text: "https://example.com"},
			},
		},
		{
			description: "trailing sentence punctuation is not part of the url",
			row:         cellRow("see https://example.com."),
			expected: []linkSpan{
				{y: 3, x0: 4, x1: 23, kind: linkScheme, text: "https://example.com"},
			},
		},
		{
			description: "repeated trailing punctuation is trimmed",
			row:         cellRow("really? https://example.com?!"),
			expected: []linkSpan{
				{y: 3, x0: 8, x1: 27, kind: linkScheme, text: "https://example.com"},
			},
		},
		{
			description: "unbalanced closing paren is trimmed",
			row:         cellRow("(see https://example.com/a)"),
			expected: []linkSpan{
				{y: 3, x0: 5, x1: 26, kind: linkScheme, text: "https://example.com/a"},
			},
		},
		{
			description: "balanced parens are kept",
			row:         cellRow("https://en.wikipedia.org/wiki/Go_(language)"),
			expected: []linkSpan{
				{
					y: 3, x0: 0, x1: 43,
					kind: linkScheme, text: "https://en.wikipedia.org/wiki/Go_(language)",
				},
			},
		},
		{
			description: "unbalanced closing bracket is trimmed",
			row:         cellRow("[https://example.com/a]"),
			expected: []linkSpan{
				{y: 3, x0: 1, x1: 22, kind: linkScheme, text: "https://example.com/a"},
			},
		},
		{
			description: "http scheme",
			row:         cellRow("http://localhost:8080/x"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 23, kind: linkScheme, text: "http://localhost:8080/x"},
			},
		},
		{
			description: "file scheme",
			row:         cellRow("file:///tmp/notes.md"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 20, kind: linkScheme, text: "file:///tmp/notes.md"},
			},
		},
		{
			description: "a file url carries a position",
			row:         cellRow("file:///x/y.go:7:2"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 18, kind: linkScheme, text: "file:///x/y.go:7:2"},
			},
		},
		{
			description: "a file url carries a line",
			row:         cellRow("file:///x/y.go:7"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 16, kind: linkScheme, text: "file:///x/y.go:7"},
			},
		},
		{
			description: "a url with a port is one link",
			row:         cellRow("https://example.com:443"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 23, kind: linkScheme, text: "https://example.com:443"},
			},
		},
		{
			description: "a compiler error names a file and a position",
			row:         cellRow("internal/x/y.go:76:7: undefined: foo"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 20, kind: linkPath, link: Link{
					Path: "internal/x/y.go", Line: 76, Col: 7,
				}},
			},
		},
		{
			description: "a test failure names a file and a line",
			row:         cellRow("    foo_test.go:42: expected 1"),
			expected: []linkSpan{
				{y: 3, x0: 4, x1: 18, kind: linkPath, link: Link{
					Path: "foo_test.go", Line: 42, Col: 0,
				}},
			},
		},
		{
			description: "a sentence period is not part of the position",
			row:         cellRow("see x.go:76."),
			expected: []linkSpan{
				{y: 3, x0: 4, x1: 11, kind: linkPath, link: Link{
					Path: "x.go", Line: 76, Col: 0,
				}},
			},
		},
		{
			description: "a parenthesised reference keeps the parenthesis out",
			row:         cellRow("(internal/x/y.go:76)"),
			expected: []linkSpan{
				{y: 3, x0: 1, x1: 19, kind: linkPath, link: Link{
					Path: "internal/x/y.go", Line: 76, Col: 0,
				}},
			},
		},
		{
			description: "a quoted reference keeps the quotes out",
			row:         cellRow(`"a/b.go:12:3"`),
			expected: []linkSpan{
				{y: 3, x0: 1, x1: 12, kind: linkPath, link: Link{
					Path: "a/b.go", Line: 12, Col: 3,
				}},
			},
		},
		{
			description: "a reference with a trailing colon keeps the colon out",
			row:         cellRow("./b.go:1:1:"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 10, kind: linkPath, link: Link{
					Path: "./b.go", Line: 1, Col: 1,
				}},
			},
		},
		{
			description: "a leading variable is part of the path",
			row:         cellRow("$RUNE_DATADIR/etc/go.yaml:12"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 28, kind: linkPath, link: Link{
					Path: "$RUNE_DATADIR/etc/go.yaml", Line: 12, Col: 0,
				}},
			},
		},
		{
			description: "a shell prompt is not part of the path",
			row:         cellRow("$ cat x.go:3"),
			expected: []linkSpan{
				{y: 3, x0: 6, x1: 12, kind: linkPath, link: Link{
					Path: "x.go", Line: 3, Col: 0,
				}},
			},
		},
		{
			description: "an address with a port is not a path",
			row:         cellRow("listening on 127.0.0.1:8080"),
		},
		{
			description: "a grep match starting with a digit leaves the line",
			row:         cellRow("data.csv:3:100,200"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 10, kind: linkPath, link: Link{
					Path: "data.csv", Line: 3, Col: 0,
				}},
			},
		},
		{
			description: "a grep match before a space leaves the line",
			row:         cellRow("main.go:42:5 apples"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 10, kind: linkPath, link: Link{
					Path: "main.go", Line: 42, Col: 0,
				}},
			},
		},
		{
			description: "a grep match before a hex literal leaves the line",
			row:         cellRow("main.go:7:0x10 := 1"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 9, kind: linkPath, link: Link{
					Path: "main.go", Line: 7, Col: 0,
				}},
			},
		},
		{
			description: "a scheme with a port stays one URL",
			row:         cellRow("http://h:8080"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme,
					text: "http://h:8080"},
			},
		},
		{
			description: "a version is not a path",
			row:         cellRow("go1.22:1"),
		},
		{
			description: "a ratio is not a path",
			row:         cellRow("ratio 1.5:1"),
		},
		{
			description: "a word with a colon is not a path",
			row:         cellRow("foo:1"),
		},
		{
			description: "a note is not a path",
			row:         cellRow("note:1"),
		},
		{
			description: "a time is not a path",
			row:         cellRow("12:30"),
		},
		{
			description: "a timestamp is not a path",
			row:         cellRow("2026-11-12T13:51:05Z level=info note: key: value"),
		},
		{
			description: "scheme with no host is not a link",
			row:         cellRow("https:// and http://"),
		},
		{
			description: "blank cells bound the scan",
			row: append(append(cellRow("https://a.com"),
				term.Cell{}),
				cellRow("https://b.com")...),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme, text: "https://a.com"},
				{y: 3, x0: 14, x1: 27, kind: linkScheme, text: "https://b.com"},
			},
		},
		{
			description: "adjacent urls separated by a space",
			row:         cellRow("https://a.com https://b.com"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme, text: "https://a.com"},
				{y: 3, x0: 14, x1: 27, kind: linkScheme, text: "https://b.com"},
			},
		},
		{
			description: "wide characters shift cell coordinates",
			row:         cellRow("日本 https://example.com"),
			expected: []linkSpan{
				{y: 3, x0: 5, x1: 24, kind: linkScheme, text: "https://example.com"},
			},
		},
		{
			description: "a trailing wide character stays in the url",
			row:         cellRow("https://example.com日"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 20, kind: linkScheme, text: "https://example.com日"},
			},
		},
		{
			description: "angle brackets delimit the url",
			row:         cellRow("<https://example.com>"),
			expected: []linkSpan{
				{y: 3, x0: 1, x1: 20, kind: linkScheme, text: "https://example.com"},
			},
		},
		{
			description: "https is not truncated to http",
			row:         cellRow("https://example.com/http://x"),
			expected: []linkSpan{
				{
					y: 3, x0: 0, x1: 28,
					kind: linkScheme, text: "https://example.com/http://x",
				},
			},
		},
		{
			description: "a false start does not hide the scheme behind it",
			row:         cellRow("hhttps://a.com"),
			expected: []linkSpan{
				{y: 3, x0: 1, x1: 14, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "a word starting with h is not a scheme",
			row:         cellRow("here we have http and file but no url"),
		},
		{
			description: "a truncated scheme at the end of the row",
			row:         cellRow("trailing http"),
		},

		// Degenerate rows.
		{
			description: "a nil row",
			row:         nil,
		},
		{
			description: "an empty row",
			row:         []term.Cell{},
		},
		{
			description: "a row of blank cells",
			row:         make([]term.Cell, 16),
		},
		{
			description: "a lone scheme-opening rune",
			row:         cellRow("h"),
		},
		{
			description: "a lone file-opening rune",
			row:         cellRow("f"),
		},
		{
			description: "nothing but scheme-opening runes",
			row:         cellRow("hhhhhffffff"),
		},

		// Scheme boundaries.
		{
			description: "a scheme one cell short of complete",
			row:         cellRow("https:/"),
		},
		{
			description: "https with no host at all",
			row:         cellRow("https://"),
		},
		{
			description: "http with no host at all",
			row:         cellRow("http://"),
		},
		{
			description: "file with no host at all",
			row:         cellRow("file://"),
		},
		{
			description: "a host of exactly one cell",
			row:         cellRow("https://a"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 9, kind: linkScheme, text: "https://a"},
			},
		},
		{
			description: "a blank cell inside the scheme breaks it",
			row:         runeRow('h', 't', 't', 'p', 's', 0, '/', '/', 'a'),
		},
		{
			description: "an uppercase scheme is not matched",
			row:         cellRow("HTTPS://A.COM"),
		},
		{
			description: "a capitalized scheme is not matched",
			row:         cellRow("Https://a.com"),
		},
		{
			description: "a scheme glued to the preceding word",
			row:         cellRow("xhttps://a.com"),
			expected: []linkSpan{
				{y: 3, x0: 1, x1: 14, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "a second scheme inside the first url is not split off",
			row:         cellRow("https://a.comhttp://b"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 21, kind: linkScheme, text: "https://a.comhttp://b"},
			},
		},

		// Trimming down to nothing.
		{
			description: "a scheme followed only by punctuation has no host",
			row:         cellRow("https://....."),
		},
		{
			description: "a scheme followed only by closing brackets has no host",
			row:         cellRow("https://)))"),
		},
		{
			description: "every trailing punctuation mark is trimmed",
			row:         cellRow("https://a.com...!?,;:"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "repeated unbalanced brackets are all trimmed",
			row:         cellRow("https://a.com]]]"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "an unbalanced brace is trimmed",
			row:         cellRow("https://a.com}"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "balanced braces are kept",
			row:         cellRow("https://a.com/{x}"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 17, kind: linkScheme, text: "https://a.com/{x}"},
			},
		},
		{
			description: "nested balanced brackets are kept",
			row:         cellRow("https://a.com/(x[y])"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 20, kind: linkScheme, text: "https://a.com/(x[y])"},
			},
		},

		// Terminators.
		{
			description: "a tab ends the url",
			row:         cellRow("https://a.com\tmore"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "a control character ends the url",
			row:         append(cellRow("https://a.com"), runeRow(0x01, 'x')...),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "delete ends the url",
			row:         append(cellRow("https://a.com"), runeRow(0x7f, 'x')...),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "every prose delimiter ends the url",
			row:         cellRow(`https://a.com"'` + "`" + `<>\|^`),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 13, kind: linkScheme, text: "https://a.com"},
			},
		},

		// Markdown links.
		{
			description: "a markdown link ends at its closing paren",
			row:         cellRow("[docs](https://rune.build/docs)"),
			expected: []linkSpan{
				{y: 3, x0: 7, x1: 30, kind: linkScheme, text: "https://rune.build/docs"},
			},
		},
		{
			description: "a markdown link whose text is its url",
			row:         cellRow("[https://a.com](https://a.com)"),
			expected: []linkSpan{
				{y: 3, x0: 1, x1: 14, kind: linkScheme, text: "https://a.com"},
				{y: 3, x0: 16, x1: 29, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "a markdown image nested in a markdown link",
			row: cellRow("[![Discord](https://img.shields.io/discord/1068976834382925865)]" +
				"(https://discord.gg/ZjZadyC7PK)"),
			expected: []linkSpan{
				{
					y: 3, x0: 12, x1: 62,
					kind: linkScheme, text: "https://img.shields.io/discord/1068976834382925865",
				},
				{y: 3, x0: 65, x1: 94, kind: linkScheme, text: "https://discord.gg/ZjZadyC7PK"},
			},
		},
		{
			description: "adjacent markdown links",
			row:         cellRow("[a](https://a.com)[b](https://b.com)"),
			expected: []linkSpan{
				{y: 3, x0: 4, x1: 17, kind: linkScheme, text: "https://a.com"},
				{y: 3, x0: 22, x1: 35, kind: linkScheme, text: "https://b.com"},
			},
		},
		{
			description: "a reference-style markdown link",
			row:         cellRow("[https://a.com][1]"),
			expected: []linkSpan{
				{y: 3, x0: 1, x1: 14, kind: linkScheme, text: "https://a.com"},
			},
		},
		{
			description: "a markdown link to a url with balanced parens",
			row:         cellRow("[Go](https://en.wikipedia.org/wiki/Go_(language))"),
			expected: []linkSpan{
				{
					y: 3, x0: 5, x1: 48,
					kind: linkScheme, text: "https://en.wikipedia.org/wiki/Go_(language)",
				},
			},
		},
		{
			description: "a markdown link to a url with nested brackets",
			row:         cellRow("[x](https://a.com/(x[y]))"),
			expected: []linkSpan{
				{y: 3, x0: 4, x1: 24, kind: linkScheme, text: "https://a.com/(x[y])"},
			},
		},
		{
			description: "a markdown link ending a sentence",
			row:         cellRow("see [a](https://a.com)."),
			expected: []linkSpan{
				{y: 3, x0: 8, x1: 21, kind: linkScheme, text: "https://a.com"},
			},
		},

		// Unicode.
		{
			description: "a narrow non-ascii host is kept whole",
			row:         cellRow("https://café.fr"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 15, kind: linkScheme, text: "https://café.fr"},
			},
		},
		{
			// A wide rune is followed by a Ch == 0 continuation half,
			// which is indistinguishable from a blank cell and so ends
			// the url. A wide host therefore links only its first rune.
			description: "a wide rune truncates the url at its continuation half",
			row:         cellRow("https://例え.jp"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 9, kind: linkScheme, text: "https://例"},
			},
		},
		{
			description: "an emoji ends the url but stays in it",
			row:         cellRow("https://a.com/😀"),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 15, kind: linkScheme, text: "https://a.com/😀"},
			},
		},
		{
			// The rendered host is café; opening cafe.fr instead would
			// silently send the user somewhere else.
			description: "a combining accent stays in the host",
			row: slices.Concat(
				cellRow("https://caf"),
				clusterCell(1, 'e', combiningAcute),
				cellRow(".fr"),
			),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 15, kind: linkScheme, text: "https://cafe\u0301.fr"},
			},
		},
		{
			description: "a zwj emoji cluster is kept whole",
			row: slices.Concat(
				cellRow("https://a.com/"),
				clusterCell(2, '👨', zeroWidthJoiner, '👧', zeroWidthJoiner, '👦'),
			),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 15, kind: linkScheme, text: "https://a.com/👨\u200d👧\u200d👦"},
			},
		},
		{
			description: "a regional indicator pair is kept whole",
			row: slices.Concat(
				cellRow("https://a.com/"),
				clusterCell(2, regionalJ, regionalP),
			),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 15, kind: linkScheme, text: "https://a.com/🇯🇵"},
			},
		},
		{
			description: "a skin tone modifier is kept whole",
			row: slices.Concat(
				cellRow("https://a.com/"),
				clusterCell(2, '👍', skinToneModifier),
			),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 15, kind: linkScheme, text: "https://a.com/👍\U0001F3FD"},
			},
		},
		{
			description: "a variation selector is kept whole",
			row: slices.Concat(
				cellRow("https://a.com/"),
				clusterCell(2, '❤', variationSelect),
			),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 15, kind: linkScheme, text: "https://a.com/❤\ufe0f"},
			},
		},
		{
			description: "an empty combining slice is harmless",
			row: append(cellRow("https://a"), term.Cell{
				Ch: 'b', Width: 1, Extra: &term.CellExtra{Combining: []rune{}},
			}),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 10, kind: linkScheme, text: "https://ab"},
			},
		},
		{
			description: "a cluster of blank base and marks is skipped",
			row: slices.Concat(
				cellRow("https://a"),
				[]term.Cell{{Ch: 0, Extra: &term.CellExtra{Combining: []rune{combiningAcute}}}},
				cellRow("b"),
			),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 9, kind: linkScheme, text: "https://a"},
			},
		},
		{
			// The cluster's continuation half is indistinguishable from
			// a blank cell, so it ends the url just as a wide rune does.
			description: "a cluster truncates the url at its continuation half",
			row: slices.Concat(
				cellRow("https://a.com/"),
				clusterCell(2, '👨', zeroWidthJoiner, '👧'),
				cellRow("/x"),
			),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 15, kind: linkScheme, text: "https://a.com/👨\u200d👧"},
			},
		},

		// Code points no well-formed frame should carry.
		{
			description: "a surrogate half is replaced, not fatal",
			row:         append(cellRow("https://a"), runeRow(0xD800)...),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 10, kind: linkScheme, text: "https://a\uFFFD"},
			},
		},
		{
			description: "a rune past the unicode range is replaced, not fatal",
			row:         append(cellRow("https://a"), runeRow(utf8.MaxRune+1)...),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 10, kind: linkScheme, text: "https://a\uFFFD"},
			},
		},
		{
			description: "a negative rune is replaced, not fatal",
			row:         append(cellRow("https://a"), runeRow(-1)...),
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 10, kind: linkScheme, text: "https://a\uFFFD"},
			},
		},
		{
			description: "a nonsense cell width is ignored",
			row: []term.Cell{
				{Ch: 'h', Width: 0}, {Ch: 't', Width: 200}, {Ch: 't'},
				{Ch: 'p', Width: 7}, {Ch: 's'}, {Ch: ':'}, {Ch: '/'},
				{Ch: '/'}, {Ch: 'a', Width: 255},
			},
			expected: []linkSpan{
				{y: 3, x0: 0, x1: 9, kind: linkScheme, text: "https://a"},
			},
		},
	}

	for _, tc := range suite {
		t.Run(tc.description, func(t *testing.T) {
			var s rowScanner
			got := s.scanRow(3, tc.row, nil)
			assert.Equal(t, tc.expected, got)
		})
	}
}

func TestRowScannerReusesScratchWithoutLeaking(t *testing.T) {
	var s rowScanner
	rows := []string{
		"https://first.example/aaaaaaaaaaaaaaaaaaaa",
		"https://second",
		"no link at all",
		"https://third",
	}
	for i, text := range rows {
		got := s.scanRow(i, cellRow(text), nil)
		if i == 2 {
			assert.Empty(t, got)
			continue
		}
		require.Len(t, got, 1)
		assert.Equal(t, text, got[0].text)
	}
}

func TestRowScannerScanRowHandlesAPathologicallyLongURL(t *testing.T) {
	text := "https://a.example/" + strings.Repeat("x", 8192)
	got := new(rowScanner).scanRow(0, cellRow(text), nil)
	require.Len(t, got, 1)
	assert.Equal(t, text, got[0].text)
	assert.Equal(t, len(text), got[0].x1)
}

func TestRowScannerScanRowHandlesManyURLsInOneRow(t *testing.T) {
	const count = 500
	var text strings.Builder
	for range count {
		text.WriteString("https://a.co ")
	}
	got := new(rowScanner).scanRow(0, cellRow(text.String()), nil)
	require.Len(t, got, count)
	for i, span := range got {
		assert.Equal(t, "https://a.co", span.text)
		assert.Equal(t, i*13, span.x0)
		assert.Equal(t, i*13+12, span.x1)
	}
}

func TestTrimURL(t *testing.T) {
	suite := []struct {
		raw, expected string
	}{
		{"", ""},
		{".", ""},
		{"....,,;;::!!??", ""},
		{")", ")"},
		{"()", "()"},
		{"a.", "a"},
		{"a", "a"},
		{"(a).", "(a)"},
		{"a.b.", "a.b"},
	}
	for _, tc := range suite {
		t.Run(tc.raw, func(t *testing.T) {
			assert.Equal(t, tc.expected, string(trimURL([]byte(tc.raw))))
		})
	}
}

func TestHasHost(t *testing.T) {
	suite := []struct {
		url      string
		expected bool
	}{
		{"", false},
		{"https", false},
		{"https:/", false},
		{"https://", false},
		{"https://a", true},
		{"://", false},
		{"://a", true},
		{"a://b", true},
	}
	for _, tc := range suite {
		t.Run(tc.url, func(t *testing.T) {
			assert.Equal(t, tc.expected, hasHost([]byte(tc.url)))
		})
	}
}

func TestIsURLRune(t *testing.T) {
	for _, r := range []rune{
		' ', '\t', '\n', '\r', 0, 0x01, 0x1f, 0x7f,
		'"', '\'', '`', '<', '>', '\\', '|', '^',
	} {
		assert.False(t, isURLRune(r), "%q must end a url", r)
	}
	for _, r := range []rune{
		'a', 'Z', '0', '/', ':', '?', '=', '&', '%', '#', '~', '+',
		'(', ')', '[', ']', '{', '}', '.', ',', ';', '!', '-', '_',
		'é', '例', '😀', 0x80, utf8.MaxRune,
	} {
		assert.True(t, isURLRune(r), "%q must stay in a url", r)
	}
}

func TestSchemeAt(t *testing.T) {
	suite := []struct {
		description string
		row         []term.Cell
		x           int
		width       int
		ok          bool
	}{
		{description: "empty row"},
		{description: "https", row: cellRow("https://"), width: 8, ok: true},
		{description: "http", row: cellRow("http://"), width: 7, ok: true},
		{description: "file", row: cellRow("file://"), width: 7, ok: true},
		{
			description: "offset into the row",
			row:         cellRow("xxhttp://"), x: 2, width: 7, ok: true,
		},
		{description: "one cell short", row: cellRow("http:/")},
		{
			description: "past the end of the row",
			row:         cellRow("http://"), x: 6,
		},
		{description: "start index at the row length", row: cellRow("a"), x: 1},
	}
	for _, tc := range suite {
		t.Run(tc.description, func(t *testing.T) {
			width, ok := schemeAt(tc.row, tc.x)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.width, width)
		})
	}
}

func TestRowScannerJoinsWrappedURLWithGraphemeCluster(t *testing.T) {
	first := cellRow("https://rune.build?aa")
	second := slices.Concat(
		clusterCell(1, 'e', combiningAcute),
		cellRow("b"),
		make([]term.Cell, len(first)-2),
	)
	const whole = "https://rune.build?aae\u0301b"

	got := new(rowScanner).scan(markWrapped([][]term.Cell{first, second}, 0), nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 0, x1: 21, kind: linkScheme, text: whole},
		{y: 1, x0: 0, x1: 2, kind: linkScheme, text: whole},
	}, got)
}

// FuzzRowScannerScan guards the hand-rolled cell walking against panics
// and against spans that would index outside the frame they came from.
func FuzzRowScannerScan(f *testing.F) {
	f.Add("https://example.com", 80)
	f.Add("see https://a.com. and file:///tmp/x", 12)
	f.Add("https://a.com/(x[y]{z})...", 7)
	f.Add("https://", 8)
	f.Add("hhhhffff", 1)
	f.Add("https://例え.jp/パス", 5)
	f.Add("https://a\x00b\x7fc\td", 4)
	f.Add("", 0)
	f.Add("https://cafe\u0301.fr", 9)
	f.Add("https://a.com/👨\u200d👧\u200d👦", 6)
	f.Add("\u0301\u0301\u0301https://a.com\ufe0f", 3)
	f.Add("[![a](https://a.com/(x)y)](https://b.com/[z])", 9)

	f.Fuzz(func(t *testing.T, text string, width int) {
		width = min(max(width, 1), 256)
		var cells [][]term.Cell
		row := make([]term.Cell, 0, width)
		for _, r := range text {
			// Fold marks onto the cell they decorate, as the writer's
			// grapheme clustering does.
			if len(row) > 0 && isClusterContinuation(r) {
				cell := &row[len(row)-1]
				cell.SetCombining(append(slices.Clone(cell.CombiningRunes()), r))
				continue
			}
			if len(row) == width {
				cells = append(cells, row)
				row = make([]term.Cell, 0, width)
			}
			row = append(row, term.Cell{Ch: r, Width: 1})
		}
		if len(row) > 0 {
			cells = append(cells, row)
		}

		// Mark every other row as overflowing, so the join runs and a
		// span cannot escape without the address it stands for.
		for y := 0; y < len(cells); y += 2 {
			if len(cells[y]) > 0 {
				cells[y][len(cells[y])-1].Bytes = cell.WrapMarker
			}
		}

		var s rowScanner
		for _, span := range s.scan(cells, nil) {
			require.GreaterOrEqual(t, span.y, 0)
			require.Less(t, span.y, len(cells))
			require.GreaterOrEqual(t, span.x0, 0)
			require.Greater(t, span.x1, span.x0)
			require.LessOrEqual(t, span.x1, len(cells[span.y]))
			if span.kind == linkScheme {
				require.NotEmpty(t, span.text)
			} else {
				require.NotEmpty(t, span.link.Path)
			}
		}
	})
}

// isClusterContinuation reports whether r extends the preceding cell's
// grapheme cluster rather than opening a cell of its own.
func isClusterContinuation(r rune) bool {
	switch r {
	case zeroWidthJoiner, variationSelect, '\ufe0e':
		return true
	}
	return unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r)
}

func TestRowScannerScanAllRows(t *testing.T) {
	var s rowScanner
	cells := [][]term.Cell{
		cellRow("nothing here"),
		cellRow("go to https://example.com now"),
		cellRow("file:///tmp/a"),
	}
	got := s.scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 1, x0: 6, x1: 25, kind: linkScheme, text: "https://example.com"},
		{y: 2, x0: 0, x1: 13, kind: linkScheme, text: "file:///tmp/a"},
	}, got)
}

func TestRowScannerDoesNotLinkAHalfPathFromTheRowAbove(t *testing.T) {
	// A path broken in the middle of its name is not a path relative to
	// the workspace root. Reading only the second half would open the
	// wrong file, so it is left unlinked.
	grid := markWrapped(linkGrid("error in cmd/rune/", "main.go:12:3: boom"), 0)

	got := new(rowScanner).scan(grid, nil)
	assert.Empty(t, got)
}

func TestRowScannerStillLinksAPathThatStartsTheRow(t *testing.T) {
	// The row above ended in ordinary prose, so the path on this row
	// does start here and must still be linked.
	grid := markWrapped(linkGrid("plain text here", "main.go:12:3"), 0)

	got := new(rowScanner).scan(grid, nil)
	assert.Equal(t, []linkSpan{
		{y: 1, x0: 0, x1: 12, kind: linkPath, link: Link{
			Path: "main.go", Line: 12, Col: 3,
		}},
	}, got)
}

func TestRowScannerKeepsANeighbouringPaneWhenJoiningAWrappedPath(t *testing.T) {
	// A wrapped link need not be the last one on its row. Joining it must
	// not touch the spans a neighbouring pane put after it.
	const width, paneWidth = 50, 24
	grid := markWrapped(pane(width, 0, "see a/b.go:1", "2 more"), 0)
	copy(grid[0][paneWidth:], cellRow("c/d.go:5"))

	got := new(rowScanner).scan(grid, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 4, x1: 12, kind: linkPath, link: Link{
			Path: "a/b.go", Line: 12, Col: 0,
		}},
		{y: 0, x0: paneWidth, x1: paneWidth + 8, kind: linkPath, link: Link{
			Path: "c/d.go", Line: 5, Col: 0,
		}},
		{y: 1, x0: 0, x1: 1, kind: linkPath, link: Link{
			Path: "a/b.go", Line: 12, Col: 0,
		}},
	}, got)
}

func TestRowScannerKeepsANeighbouringPaneWhenAWrappedURLFails(t *testing.T) {
	// The wrapped URL never reaches a host, so it is dropped, but the
	// neighbour's bare path on the same row must survive.
	const width, paneWidth = 50, 24
	grid := markWrapped(pane(width, 0, "see https://", ""), 0)
	copy(grid[0][paneWidth:], cellRow("x a/b.go:12"))

	got := new(rowScanner).scan(grid, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: paneWidth + 2, x1: paneWidth + 11, kind: linkPath, link: Link{
			Path: "a/b.go", Line: 12, Col: 0,
		}},
	}, got)
}

func TestRowScannerJoinsURLWrappedAcrossRows(t *testing.T) {
	suite := []struct {
		description string
		rows        []string
		// wrapped lists the rows whose line overflowed its pane.
		wrapped  []int
		expected []linkSpan
	}{
		{
			description: "url continued on the next row",
			rows: []string{
				"see https://rune.build?aaaa",
				"bbbb=cc",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 4, x1: 27, kind: linkScheme, text: "https://rune.build?aaaabbbb=cc"},
				{y: 1, x0: 0, x1: 7, kind: linkScheme, text: "https://rune.build?aaaabbbb=cc"},
			},
		},
		{
			description: "url spanning three rows",
			rows: []string{
				"https://rune.build?aaaaaa",
				"bbbbbbbbbbbbbbbbbbbbbbbbb",
				"cc done",
			},
			wrapped: []int{0, 1},
			expected: []linkSpan{
				{
					y: 0, x0: 0, x1: 25,
					kind: linkScheme, text: "https://rune.build?aaaaaabbbbbbbbbbbbbbbbbbbbbbbbbcc",
				},
				{
					y: 1, x0: 0, x1: 25,
					kind: linkScheme, text: "https://rune.build?aaaaaabbbbbbbbbbbbbbbbbbbbbbbbbcc",
				},
				{
					y: 2, x0: 0, x1: 2,
					kind: linkScheme, text: "https://rune.build?aaaaaabbbbbbbbbbbbbbbbbbbbbbbbbcc",
				},
			},
		},
		{
			description: "trailing punctuation on the continuation row is trimmed",
			rows: []string{
				"see https://rune.build?aaaa",
				"bbbb.",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 4, x1: 27, kind: linkScheme, text: "https://rune.build?aaaabbbb"},
				{y: 1, x0: 0, x1: 4, kind: linkScheme, text: "https://rune.build?aaaabbbb"},
			},
		},
		{
			description: "a url that stops short of the edge is not joined",
			rows: []string{
				"see https://rune.build/a and more",
				"bbbb",
			},
			expected: []linkSpan{
				{y: 0, x0: 4, x1: 24, kind: linkScheme, text: "https://rune.build/a"},
			},
		},
		{
			description: "a blank continuation row ends the url",
			rows: []string{
				"see https://rune.build?aaaa",
				"",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 4, x1: 27, kind: linkScheme, text: "https://rune.build?aaaa"},
			},
		},
		{
			description: "a continuation row starting with a space ends the url",
			rows: []string{
				"see https://rune.build?aaaa",
				" bbbb",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 4, x1: 27, kind: linkScheme, text: "https://rune.build?aaaa"},
			},
		},
		{
			description: "the last row of the frame ends the url",
			rows: []string{
				"see https://rune.build?aaaa",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 4, x1: 27, kind: linkScheme, text: "https://rune.build?aaaa"},
			},
		},
		{
			// Trimming eats the whole continuation, leaving it with no
			// cells to underline.
			description: "a continuation row of pure punctuation is dropped",
			rows: []string{
				"see https://rune.build?aaaa",
				"...",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 4, x1: 27, kind: linkScheme, text: "https://rune.build?aaaa"},
			},
		},
		{
			description: "a ragged frame does not misjudge the right edge",
			rows: []string{
				"https://rune.build?aa",
				"bb",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 0, x1: 21, kind: linkScheme, text: "https://rune.build?aabb"},
				{y: 1, x0: 0, x1: 2, kind: linkScheme, text: "https://rune.build?aabb"},
			},
		},
		{
			description: "a paren opened before the wrap is closed after it",
			rows: []string{
				"[Go](https://en.wikipedia.org/wiki/Go_(",
				"language)) rest",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{
					y: 0, x0: 5, x1: 39,
					kind: linkScheme, text: "https://en.wikipedia.org/wiki/Go_(language)",
				},
				{
					y: 1, x0: 0, x1: 9,
					kind: linkScheme, text: "https://en.wikipedia.org/wiki/Go_(language)",
				},
			},
		},
		{
			description: "a markdown link closed on the continuation row",
			rows: []string{
				"[![ci](https://rune.build?aaaa",
				"bbbb)](#ci)",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 7, x1: 30, kind: linkScheme, text: "https://rune.build?aaaabbbb"},
				{y: 1, x0: 0, x1: 4, kind: linkScheme, text: "https://rune.build?aaaabbbb"},
			},
		},
		{
			description: "a position continued on the next row",
			rows: []string{
				"see internal/x/y.go:7",
				"6:7 more",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 4, x1: 21, kind: linkPath, link: Link{
					Path: "internal/x/y.go", Line: 76, Col: 7,
				}},
				{y: 1, x0: 0, x1: 3, kind: linkPath, link: Link{
					Path: "internal/x/y.go", Line: 76, Col: 7,
				}},
			},
		},
		{
			description: "a reference whose path wrapped is not a link",
			rows: []string{
				"see internal/x/y.go",
				":12:3 more",
			},
			wrapped: []int{0},
		},
		{
			// A bare path and a URL on the same row: the bare path is
			// found after the scheme pass, so the URL must still join
			// across the wrap, and both spans must come out in x order.
			description: "a bare path beside a wrapped url",
			rows: []string{
				"a/b.go:1 https://rune.build?aaaa",
				"bbbb=cc",
			},
			wrapped: []int{0},
			expected: []linkSpan{
				{y: 0, x0: 0, x1: 8, kind: linkPath, link: Link{
					Path: "a/b.go", Line: 1, Col: 0,
				}},
				{y: 0, x0: 9, x1: 32, kind: linkScheme, text: "https://rune.build?aaaabbbb=cc"},
				{y: 1, x0: 0, x1: 7, kind: linkScheme, text: "https://rune.build?aaaabbbb=cc"},
			},
		},
	}

	for _, tc := range suite {
		t.Run(tc.description, func(t *testing.T) {
			var s rowScanner
			cells := markWrapped(linkGrid(tc.rows...), tc.wrapped...)
			assert.Equal(t, tc.expected, s.scan(cells, nil))
		})
	}
}

// linkTestGUI installs a handler drawing rows and returns the GUI plus the
// links its link observer received.
func linkTestGUI(t *testing.T, rows ...string) (*GUI, *mockInputManager, *[]Link) {
	t.Helper()
	var opened []Link
	mock := mockHandler{
		assertDraw: func(w term.Writer) {
			for y, row := range rows {
				writeRow(w, y, row)
			}
		},
		assertEvent: func(term.Event) (bool, bool) { return false, true },
	}
	g, input := newTestGUI(t, &mock)
	require.NoError(t, WithLinkObserver(func(l Link) {
		opened = append(opened, l)
	})(g))
	g.drawHandler(g.ctx)
	return g, input, &opened
}

func metaDown(m *mockInputManager) {
	m.events = []ebiten.InputEvent{press(ebiten.KeyMetaLeft, ebiten.KeyModSuper)}
}

func metaUp(m *mockInputManager) {
	m.events = []ebiten.InputEvent{release(ebiten.KeyMetaLeft)}
}

func TestGUIMetaTransitionSchedulesRenderWithoutMouseInput(t *testing.T) {
	g, input, _ := linkTestGUI(t, "see https://example.com")
	g.needsRender = false

	metaDown(input)
	require.NoError(t, g.Update())
	assert.True(t, g.links.meta)
	assert.True(t, g.needsRender)

	g.needsRender = false
	input.events = nil
	require.NoError(t, g.Update())
	assert.True(t, g.links.meta, "meta stays held with no further events")
	assert.False(t, g.needsRender, "a steady modifier does not force a render")

	g.needsRender = false
	metaUp(input)
	require.NoError(t, g.Update())
	assert.False(t, g.links.meta)
	assert.True(t, g.needsRender)
}

// linkGrid renders rows into a cell grid, padding every row to the
// width of the widest one as the writer does.
func linkGrid(rows ...string) [][]term.Cell {
	grid := make([][]term.Cell, len(rows))
	width := 0
	for i, row := range rows {
		grid[i] = cellRow(row)
		width = max(width, len(grid[i]))
	}
	for i := range grid {
		for len(grid[i]) < width {
			grid[i] = append(grid[i], term.Cell{})
		}
	}
	return grid
}

// urlLink returns the Link of a scheme link, for the expectations of
// the scanner tests.
func urlLink(raw string) Link {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	link := Link{URL: u}
	if u.Scheme == "file" {
		link.Path = u.Path
	}
	return link
}

// fileURL returns the URL of a file link.
func fileURL(path string) *url.URL {
	u, err := url.Parse("file://" + path)
	if err != nil {
		panic(err)
	}
	return u
}

func heldScanner(observer func(Link)) *linkScanner {
	p, _ := recordingPointer()
	l := newLinkScanner(p)
	if observer != nil {
		l.observer = observer
	}
	l.setMeta(true)
	return &l
}

func TestLinkScannerOverlayCopiesOnlyLinkedRows(t *testing.T) {
	cells := linkGrid(
		"no link on this row",
		"see https://example.com",
		"still nothing to see here",
	)
	before := make([][]term.Cell, len(cells))
	for y := range cells {
		before[y] = append([]term.Cell(nil), cells[y]...)
	}

	overlay := heldScanner(nil).overlay(cells)

	for y := range cells {
		assert.Equal(t, before[y], cells[y], "source row %d must be untouched", y)
	}
	for _, y := range []int{0, 2} {
		assert.Same(t, &cells[y][0], &overlay[y][0],
			"link-free row %d must not be copied", y)
	}
	assert.NotSame(t, &cells[1][0], &overlay[1][0], "the linked row must be copied")

	for x := 4; x < 23; x++ {
		assert.NotZero(t, overlay[1][x].Attrs&term.AttrUnderline,
			"cell %d should be underlined", x)
	}
	assert.Zero(t, overlay[1][3].Attrs&term.AttrUnderline)
	assert.Zero(t, overlay[1][23].Attrs&term.AttrUnderline)
}

func TestLinkScannerOverlayReturnsSourceWhenFrameHasNoLink(t *testing.T) {
	cells := linkGrid("no link here")
	assert.Equal(t, cells, heldScanner(nil).overlay(cells))
}

func TestLinkScannerOverlayReusesScratchAcrossFrames(t *testing.T) {
	l := heldScanner(nil)

	first := l.overlay(linkGrid("https://a.com", "plain"))
	assert.NotZero(t, first[0][0].Attrs&term.AttrUnderline)

	l.invalidate()
	second := l.overlay(linkGrid("plain", "https://b.com"))
	assert.Zero(t, second[0][0].Attrs&term.AttrUnderline,
		"a row that lost its link must not keep a stale underline")
	assert.NotZero(t, second[1][0].Attrs&term.AttrUnderline)
}

func TestLinkScannerHandleMouse(t *testing.T) {
	pathCells := linkGrid("see internal/x/y.go:76:7 here")
	fileCells := linkGrid("see file:///x/y.go:7:2 here")

	suite := []struct {
		description string
		cells       [][]term.Cell
		meta        bool
		events      []term.Event
		consumed    []bool
		opened      []Link
	}{
		{
			description: "meta click inside a span opens the link",
			meta:        true,
			events: []term.Event{
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6},
				{Type: term.EventMouse, Key: term.MouseRelease, MouseX: 6},
			},
			consumed: []bool{true, true},
			opened:   []Link{urlLink("https://example.com")},
		},
		{
			description: "meta click on a file url opens the file",
			meta:        true,
			events: []term.Event{
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 30},
			},
			consumed: []bool{true},
			opened:   []Link{urlLink("file:///tmp/a")},
		},
		{
			description: "meta click on a bare path opens the file at its position",
			cells:       pathCells,
			meta:        true,
			events: []term.Event{
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6},
			},
			consumed: []bool{true},
			// Prose in front of the path, so this is a reference in a
			// sentence and the column is part of it.
			opened: []Link{{
				Path: "internal/x/y.go", Line: 76, Col: 7,
			}},
		},
		{
			description: "meta click on a compiler reference keeps its column",
			cells:       linkGrid("see internal/x/y.go:76:7: undefined"),
			meta:        true,
			events: []term.Event{
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6},
			},
			consumed: []bool{true},
			// The colon after the column is the compiler's separator, so
			// the column is part of the reference.
			opened: []Link{{
				Path: "internal/x/y.go", Line: 76, Col: 7,
			}},
		},
		{
			description: "meta click on a file url opens the file at its position",
			cells:       fileCells,
			meta:        true,
			events: []term.Event{
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6},
			},
			consumed: []bool{true},
			opened: []Link{{
				URL:  fileURL("/x/y.go"),
				Path: "/x/y.go", Line: 7, Col: 2,
			}},
		},
		{
			description: "meta click outside every span is forwarded",
			meta:        true,
			events: []term.Event{
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 1},
			},
			consumed: []bool{false},
		},
		{
			description: "click without meta is forwarded",
			events: []term.Event{
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6},
				{Type: term.EventMouse, Key: term.MouseRelease, MouseX: 6},
			},
			consumed: []bool{false, false},
		},
		{
			description: "meta drag over a span opens the link once",
			meta:        true,
			events: []term.Event{
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6},
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 8},
				{Type: term.EventMouse, Key: term.MouseRelease, MouseX: 8},
				{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 8},
			},
			consumed: []bool{true, true, true, true},
			opened: []Link{
				urlLink("https://example.com"), urlLink("https://example.com"),
			},
		},
		{
			description: "right click on a span is forwarded",
			meta:        true,
			events: []term.Event{
				{Type: term.EventMouse, Key: term.MouseRight, MouseX: 6},
			},
			consumed: []bool{false},
		},
	}

	for _, tc := range suite {
		t.Run(tc.description, func(t *testing.T) {
			cells := tc.cells
			if cells == nil {
				cells = linkGrid("see https://example.com and file:///tmp/a")
			}
			var opened []Link
			l := heldScanner(func(l Link) {
				opened = append(opened, l)
			})
			l.setMeta(tc.meta)

			var consumed []bool
			for _, ev := range tc.events {
				consumed = append(consumed, l.handleMouse(ev, cells))
			}
			assert.Equal(t, tc.consumed, consumed)
			assert.Equal(t, tc.opened, opened)
		})
	}
}

func TestLinkScannerHandleMouseWithDefaultObserver(t *testing.T) {
	l := heldScanner(nil)
	cells := linkGrid("see https://example.com")
	assert.True(t, l.handleMouse(
		term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6}, cells))
}

func TestLinkScannerHandleMouseOnUnparseableURL(t *testing.T) {
	var opened []Link
	l := heldScanner(func(l Link) { opened = append(opened, l) })
	cells := linkGrid("https://a.com/%zz")

	assert.True(t, l.handleMouse(
		term.Event{Type: term.EventMouse, Key: term.MouseLeft}, cells))
	assert.Empty(t, opened)
}

func TestLinkScannerOverlayIgnoresSpansPastTheFrame(t *testing.T) {
	l := heldScanner(nil)
	l.scan(linkGrid("plain", "plain", "https://example.com"))
	require.Len(t, l.spans, 1)

	shrunk := linkGrid("plain")
	assert.NotPanics(t, func() { l.overlay(shrunk) })
}

func TestLinkScannerClickOnWrappedURLOpensWholeAddress(t *testing.T) {
	cells := markWrapped(linkGrid("see https://rune.build?aaaa", "bbbb=cc"), 0)
	const whole = "https://rune.build?aaaabbbb=cc"

	for _, ev := range []term.Event{
		{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6, MouseY: 0},
		{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 2, MouseY: 1},
	} {
		var opened []Link
		l := heldScanner(func(l Link) { opened = append(opened, l) })
		require.True(t, l.handleMouse(ev, cells))
		assert.Equal(t, []Link{urlLink(whole)}, opened)
	}
}

func TestLinkScannerUnderlinesEveryRowOfAWrappedURL(t *testing.T) {
	cells := markWrapped(linkGrid("see https://rune.build?aaaa", "bbbb=cc"), 0)
	overlay := heldScanner(nil).overlay(cells)

	for x := 4; x < 27; x++ {
		assert.NotZero(t, overlay[0][x].Attrs&term.AttrUnderline, "row 0 cell %d", x)
	}
	for x := range 7 {
		assert.NotZero(t, overlay[1][x].Attrs&term.AttrUnderline, "row 1 cell %d", x)
	}
	assert.Zero(t, overlay[1][7].Attrs&term.AttrUnderline, "past the wrapped tail")
}

func TestLinkScannerSetMetaReportsTransitions(t *testing.T) {
	p, _ := recordingPointer()
	l := newLinkScanner(p)
	assert.False(t, l.setMeta(false), "no transition")
	assert.False(t, l.armed())
	assert.True(t, l.setMeta(true))
	assert.True(t, l.armed())
	assert.False(t, l.setMeta(true))
	assert.True(t, l.setMeta(false))
	assert.False(t, l.armed())
}

func TestLinkScannerScanCachesUntilInvalidated(t *testing.T) {
	l := heldScanner(nil)
	l.scan(linkGrid("https://a.com"))
	require.Len(t, l.spans, 1)

	l.scan(linkGrid("https://b.com https://c.com"))
	assert.Equal(t, "https://a.com", l.spans[0].text, "cached spans are reused")

	l.invalidate()
	l.scan(linkGrid("https://b.com https://c.com"))
	assert.Len(t, l.spans, 2)
}

// recordingScanner is a meta-held scanner capturing every cursor shape
// it pushes to the window.
func recordingScanner() (*linkScanner, *[]ebiten.CursorShapeType) {
	p, shapes := recordingPointer()
	l := newLinkScanner(p)
	l.setMeta(true)
	return &l, shapes
}

func TestLinkScannerPointAtOffersTheLinkCursor(t *testing.T) {
	l, shapes := recordingScanner()
	cells := linkGrid("see https://example.com")

	l.pointAt(term.Coordinates{X: 1}, cells)
	assert.Empty(t, *shapes, "prose offers no link cursor")

	l.pointAt(term.Coordinates{X: 6}, cells)
	l.pointAt(term.Coordinates{X: 8}, cells)
	assert.Equal(t, []ebiten.CursorShapeType{ebiten.CursorShapePointer}, *shapes,
		"moving within a span must not push the shape again")

	l.pointAt(term.Coordinates{X: 1}, cells)
	assert.Equal(t, []ebiten.CursorShapeType{
		ebiten.CursorShapePointer, ebiten.CursorShapeDefault,
	}, *shapes)
}

func TestLinkScannerReleasingMetaRestoresTheCursor(t *testing.T) {
	l, shapes := recordingScanner()
	l.pointAt(term.Coordinates{X: 0}, linkGrid("https://example.com"))
	require.Equal(t, []ebiten.CursorShapeType{ebiten.CursorShapePointer}, *shapes)

	l.setMeta(false)
	assert.Equal(t, []ebiten.CursorShapeType{
		ebiten.CursorShapePointer, ebiten.CursorShapeDefault,
	}, *shapes)

	l.setMeta(true)
	assert.Len(t, *shapes, 2, "arming alone does not move the cursor")
}

func TestGUIMetaHoverSetsLinkCursor(t *testing.T) {
	mock := mockHandler{
		assertDraw: func(w term.Writer) {
			writeRow(w, 0, "https://example.com")
		},
		assertEvent: func(term.Event) (bool, bool) { return false, true },
	}
	g, input := newTestGUI(t, &mock)
	var shapes []ebiten.CursorShapeType
	g.pointer.setShape = func(s ebiten.CursorShapeType) { shapes = append(shapes, s) }
	g.drawHandler(g.ctx)

	// The headless cursor rests at cell 0,0, inside the link.
	metaDown(input)
	require.NoError(t, g.Update())
	assert.Equal(t, []ebiten.CursorShapeType{ebiten.CursorShapePointer}, shapes)

	metaUp(input)
	require.NoError(t, g.Update())
	assert.Equal(t, []ebiten.CursorShapeType{
		ebiten.CursorShapePointer, ebiten.CursorShapeDefault,
	}, shapes)
}

func TestGUIMetaClickOpensLinkAndIsNotForwarded(t *testing.T) {
	var handled []term.Event
	mock := mockHandler{
		assertDraw: func(w term.Writer) {
			writeRow(w, 0, "see https://example.com")
		},
		assertEvent: func(ev term.Event) (bool, bool) {
			handled = append(handled, ev)
			return false, true
		},
	}
	g, input := newTestGUI(t, &mock)
	var opened []Link
	require.NoError(t, WithLinkObserver(func(l Link) {
		opened = append(opened, l)
	})(g))
	g.drawHandler(g.ctx)

	metaDown(input)
	require.NoError(t, g.Update())
	input.events = nil

	g.pendingEvents = append(g.pendingEvents,
		term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6},
		term.Event{Type: term.EventMouse, Key: term.MouseRelease, MouseX: 6})
	require.NoError(t, g.Update())

	require.Len(t, opened, 1)
	assert.Equal(t, urlLink("https://example.com"), opened[0])
	assert.Empty(t, handled, "the whole gesture is consumed")
}

func TestGUIMetaClickOpensABarePathAndIsNotForwarded(t *testing.T) {
	var handled []term.Event
	mock := mockHandler{
		assertDraw: func(w term.Writer) {
			writeRow(w, 0, "see internal/x/y.go:76:7 here")
		},
		assertEvent: func(ev term.Event) (bool, bool) {
			handled = append(handled, ev)
			return false, true
		},
	}
	g, input := newTestGUI(t, &mock)
	var opened []Link
	require.NoError(t, WithLinkObserver(func(l Link) {
		opened = append(opened, l)
	})(g))
	g.drawHandler(g.ctx)

	metaDown(input)
	require.NoError(t, g.Update())
	input.events = nil

	g.pendingEvents = append(g.pendingEvents,
		term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6},
		term.Event{Type: term.EventMouse, Key: term.MouseRelease, MouseX: 6})
	require.NoError(t, g.Update())

	// The whole Link, not a field: the path, the line and the column all
	// reach the observer, and no URL does.
	require.Len(t, opened, 1)
	assert.Equal(t, Link{
		Path: "internal/x/y.go", Line: 76, Col: 7,
	}, opened[0])
	assert.Nil(t, opened[0].URL, "a bare path carries no URL")
	assert.Empty(t, handled, "the whole gesture is consumed")
}

func TestGUIClickWithoutMetaIsForwarded(t *testing.T) {
	var handled []term.Event
	mock := mockHandler{
		assertDraw: func(w term.Writer) {
			writeRow(w, 0, "see https://example.com")
		},
		assertEvent: func(ev term.Event) (bool, bool) {
			handled = append(handled, ev)
			return false, true
		},
	}
	g, _ := newTestGUI(t, &mock)
	var opened []Link
	require.NoError(t, WithLinkObserver(func(l Link) {
		opened = append(opened, l)
	})(g))
	g.drawHandler(g.ctx)

	g.pendingEvents = append(g.pendingEvents,
		term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6})
	require.NoError(t, g.Update())

	assert.Empty(t, opened)
	assert.Len(t, handled, 1)
}

func TestInputTracksMetaFromKeyTransitions(t *testing.T) {
	mock, in := newTestInput(t)
	assert.False(t, in.metaHeld())

	mock.events = []ebiten.InputEvent{press(ebiten.KeyMetaLeft, ebiten.KeyModSuper)}
	in.processEvents(nil)
	assert.True(t, in.metaHeld())

	// A chord typed while meta is held keeps the modifier down.
	mock.events = shortcut(press(ebiten.KeyA, ebiten.KeyModSuper), 'a')
	in.processEvents(nil)
	assert.True(t, in.metaHeld())

	// A key action reported without Super resynchronizes a missed release.
	mock.events = action(press(ebiten.KeyB), 'b')
	in.processEvents(nil)
	assert.False(t, in.metaHeld())

	mock.events = []ebiten.InputEvent{press(ebiten.KeyMetaRight, ebiten.KeyModSuper)}
	in.processEvents(nil)
	assert.True(t, in.metaHeld())

	mock.events = []ebiten.InputEvent{release(ebiten.KeyMetaRight)}
	in.processEvents(nil)
	assert.False(t, in.metaHeld())
}

// benchGrid builds a rows x cols frame where every linkEvery-th row ends
// in a URL, approximating a terminal or editor pane full of prose.
func benchGrid(rows, cols, linkEvery int) [][]term.Cell {
	grid := make([][]term.Cell, rows)
	for y := range grid {
		text := strings.Repeat("lorem ipsum dolor ", 1+cols/18)
		if linkEvery > 0 && y%linkEvery == 0 {
			text = fmt.Sprintf("see https://example.com/%d for details %s", y, text)
		}
		row := cellRow(text)
		if len(row) > cols {
			row = row[:cols]
		}
		for len(row) < cols {
			row = append(row, term.Cell{})
		}
		grid[y] = row
	}
	return grid
}

// benchFrames are the frame shapes a full-screen Rune window produces.
var benchFrames = []struct {
	name string
	rows int
	cols int
}{
	{"80x24", 24, 80},
	{"200x60", 60, 200},
	{"400x120", 120, 400},
}

func BenchmarkRowScannerScan(b *testing.B) {
	for _, frame := range benchFrames {
		for _, density := range []struct {
			name  string
			every int
		}{
			{"nolinks", 0},
			{"sparse", 10},
			{"dense", 1},
		} {
			cells := benchGrid(frame.rows, frame.cols, density.every)
			b.Run(frame.name+"/"+density.name, func(b *testing.B) {
				var s rowScanner
				var spans []linkSpan
				b.ReportAllocs()
				for b.Loop() {
					spans = s.scan(cells, spans[:0])
				}
			})
		}
	}
}

// benchCompilerGrid builds a frame of compiler output, where every row
// names a file and a position the way a build error does.
func benchCompilerGrid(rows, cols int) [][]term.Cell {
	grid := make([][]term.Cell, rows)
	for y := range grid {
		text := fmt.Sprintf(
			"internal/pkg/file%d.go:%d:%d: undefined: something went wrong here", y, y+1, y+2)
		row := cellRow(text)
		if len(row) > cols {
			row = row[:cols]
		}
		for len(row) < cols {
			row = append(row, term.Cell{})
		}
		grid[y] = row
	}
	return grid
}

func BenchmarkRowScannerScanCompilerOutput(b *testing.B) {
	for _, frame := range benchFrames {
		cells := benchCompilerGrid(frame.rows, frame.cols)
		b.Run(frame.name, func(b *testing.B) {
			var s rowScanner
			var spans []linkSpan
			b.ReportAllocs()
			for b.Loop() {
				spans = s.scan(cells, spans[:0])
			}
		})
	}
}

func BenchmarkLinkScannerOverlay(b *testing.B) {
	for _, frame := range benchFrames {
		cells := benchGrid(frame.rows, frame.cols, 10)

		// A frame where the handler redrew, so the spans are rescanned.
		b.Run(frame.name+"/rescan", func(b *testing.B) {
			l := heldScanner(nil)
			b.ReportAllocs()
			for b.Loop() {
				l.invalidate()
				l.overlay(cells)
			}
		})

		// An idle frame while meta stays held, which is the common case.
		b.Run(frame.name+"/cached", func(b *testing.B) {
			l := heldScanner(nil)
			l.overlay(cells)
			b.ReportAllocs()
			for b.Loop() {
				l.overlay(cells)
			}
		})
	}
}

func BenchmarkLinkScannerHandleMouse(b *testing.B) {
	cells := benchGrid(60, 200, 10)
	hit := term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 6, MouseY: 50}
	release := term.Event{Type: term.EventMouse, Key: term.MouseRelease}
	miss := term.Event{Type: term.EventMouse, Key: term.MouseLeft, MouseX: 2, MouseY: 51}

	b.Run("hit", func(b *testing.B) {
		l := heldScanner(func(Link) {})
		l.overlay(cells)
		b.ReportAllocs()
		for b.Loop() {
			l.handleMouse(hit, cells)
			l.handleMouse(release, cells)
		}
	})

	b.Run("miss", func(b *testing.B) {
		l := heldScanner(func(Link) {})
		l.overlay(cells)
		b.ReportAllocs()
		for b.Loop() {
			l.handleMouse(miss, cells)
		}
	})
}

// pane renders rows into a frame wider than they are, the way the
// composited screen holds a terminal beside a gutter and an icon bar.
// Nothing marks where the pane ends: the cells around it are simply
// blank.
func pane(width, left int, rows ...string) [][]term.Cell {
	grid := make([][]term.Cell, len(rows))
	for y, text := range rows {
		grid[y] = make([]term.Cell, width)
		copy(grid[y][left:], cellRow(text))
	}
	return grid
}

func TestRowScannerJoinsWrappedURLInsideAPane(t *testing.T) {
	const width, left, paneWidth = 60, 8, 34
	head := "https://rune.build?"
	first := head + strings.Repeat("a", paneWidth-len(head))
	cells := markWrapped(pane(width, left, first, "bbbb=cc"), 0)
	whole := first + "bbbb=cc"

	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: left, x1: left + paneWidth, kind: linkScheme, text: whole},
		{y: 1, x0: left, x1: left + 7, kind: linkScheme, text: whole},
	}, got)
}

func TestRowScannerJoinsWrappedURLWithShortContinuationRow(t *testing.T) {
	const width, left = 40, 8
	head := markWrapped(pane(width, left, "https://rune.build?aa"), 0)[0]
	cells := [][]term.Cell{head, cellRow("xy")}

	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: left, x1: left + 21, kind: linkScheme, text: "https://rune.build?aa"},
	}, got)
}

func TestRowScannerJoinsWrappedURLWithLaterCandidateOnTheSameRow(t *testing.T) {
	cells := markWrapped(pane(60, 0, "https://rune.build/aa", "bb"), 0)
	copy(cells[0][30:], cellRow("http://"))

	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 0, x1: 21, kind: linkScheme, text: "https://rune.build/aabb"},
		{y: 1, x0: 0, x1: 2, kind: linkScheme, text: "https://rune.build/aabb"},
	}, got)
}

func TestRowScannerJoinsWrappedURLBreakingOnPunctuation(t *testing.T) {
	const width = 40
	head := "xx api_url=https://rune-prod.us."
	cells := pane(width, 0, head, "auth0.com/api/v2/ done")
	cells[0][len(head)-1].Bytes = cell.WrapMarker

	whole := "https://rune-prod.us.auth0.com/api/v2/"
	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 11, x1: len(head), kind: linkScheme, text: whole},
		{y: 1, x0: 0, x1: 17, kind: linkScheme, text: whole},
	}, got)
}

func TestRowScannerJoinsWrappedURLBreakingOnPunctuationRepeatedly(t *testing.T) {
	cells := markWrapped(pane(30, 0,
		"https://rune.build/a,",
		"b.c(d)e,f.g/h?i=j,k.",
		"l.m/n",
	), 0, 1)

	whole := "https://rune.build/a,b.c(d)e,f.g/h?i=j,k.l.m/n"
	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 0, x1: 21, kind: linkScheme, text: whole},
		{y: 1, x0: 0, x1: 20, kind: linkScheme, text: whole},
		{y: 2, x0: 0, x1: 5, kind: linkScheme, text: whole},
	}, got)
}

func TestRowScannerTrimsWrappedURLOnlyAtItsEnd(t *testing.T) {
	cells := markWrapped(pane(30, 0, "https://rune.build/a.", "b/c."), 0)

	whole := "https://rune.build/a.b/c"
	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 0, x1: 21, kind: linkScheme, text: whole},
		{y: 1, x0: 0, x1: 3, kind: linkScheme, text: whole},
	}, got)
}

func TestRowScannerJoinsWrappedURLWithHostOnTheContinuation(t *testing.T) {
	cells := markWrapped(pane(30, 0, "https://", "rune.build/a"), 0)

	whole := "https://rune.build/a"
	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 0, x1: 8, kind: linkScheme, text: whole},
		{y: 1, x0: 0, x1: 12, kind: linkScheme, text: whole},
	}, got)
}

// framed renders rows into a pane the window drew chrome around: a
// border to its left and a scroll bar hard against its right margin,
// which is where a wrapped line ends.
func framed(width, left, paneWidth int, rows ...string) [][]term.Cell {
	grid := pane(width, left, rows...)
	for y := range grid {
		grid[y][left-1].Ch = '│'
		grid[y][left+paneWidth].Ch = '█'
	}
	return grid
}

func TestRowScannerJoinsWrappedURLInsideAFramedPane(t *testing.T) {
	const width, left, paneWidth = 30, 2, 21
	cells := framed(width, left, paneWidth, "https://rune.build/aa", "bb")
	cells[0][left+paneWidth-1].Bytes = cell.WrapMarker

	whole := "https://rune.build/aabb"
	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: left, x1: left + paneWidth, kind: linkScheme, text: whole},
		{y: 1, x0: left, x1: left + 2, kind: linkScheme, text: whole},
	}, got)
}

func TestRowScannerStopsAtTheChromeBesideAPane(t *testing.T) {
	const width, left, paneWidth = 30, 2, 21
	cells := framed(width, left, paneWidth, "https://rune.build/aa")

	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: left, x1: left + paneWidth, kind: linkScheme, text: "https://rune.build/aa"},
	}, got)
}

func TestRowScannerKeepsTheChromeOutOfABarePath(t *testing.T) {
	const width, left, paneWidth = 30, 2, 21
	cells := framed(width, left, paneWidth, "ab.go:12")

	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: left, x1: left + 8, kind: linkPath, link: Link{
			Path: "ab.go", Line: 12, Col: 0,
		}},
	}, got)
}

func TestRowScannerReadsAWideRunePath(t *testing.T) {
	// A wide rune owns two cells, and the second carries no rune of its
	// own. The run must reach back past it, or the path appears to
	// begin at its own extension.
	suite := []struct {
		description string
		row         string
		expected    []linkSpan
	}{
		{
			description: "a wide rune in the name",
			row:         "日本.go:12",
			expected: []linkSpan{
				{y: 0, x0: 0, x1: 10, kind: linkPath, link: Link{
					Path: "日本.go", Line: 12, Col: 0,
				}},
			},
		},
		{
			description: "a wide rune with a line and a column",
			row:         "日本.go:3:4",
			expected: []linkSpan{
				{y: 0, x0: 0, x1: 11, kind: linkPath, link: Link{
					Path: "日本.go", Line: 3, Col: 4,
				}},
			},
		},
		{
			description: "a wide rune against the chrome",
			row:         "╭日本.go:12",
			expected: []linkSpan{
				{y: 0, x0: 2, x1: 12, kind: linkPath, link: Link{
					Path: "日本.go", Line: 12, Col: 0,
				}},
			},
		},
	}

	for _, tc := range suite {
		t.Run(tc.description, func(t *testing.T) {
			got := new(rowScanner).scanRow(0, cellRow(tc.row), nil)
			assert.Equal(t, tc.expected, got)
		})
	}
}

func TestRowScannerJoinsAWideRunePositionAcrossRows(t *testing.T) {
	// The position the terminal broke at the margin is read from the
	// joined text, which must not carry the empty cell a wide rune
	// occupies.
	grid := markWrapped(linkGrid("日本.go:7", "6:7 more"), 0)

	got := new(rowScanner).scan(grid, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 0, x1: 9, kind: linkPath, link: Link{
			Path: "日本.go", Line: 76, Col: 7,
		}},
		{y: 1, x0: 0, x1: 3, kind: linkPath, link: Link{
			Path: "日本.go", Line: 76, Col: 7,
		}},
	}, got)
}

func TestRowScannerStopsAtTheMarkerBesideAnotherPane(t *testing.T) {
	const width, paneWidth = 40, 21
	cells := pane(width, 0, "https://rune.build/aa", "bb")
	copy(cells[0][paneWidth:], cellRow("neighbour/text"))
	cells[0][paneWidth-1].Bytes = cell.WrapMarker

	whole := "https://rune.build/aabb"
	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 0, x1: paneWidth, kind: linkScheme, text: whole},
		{y: 1, x0: 0, x1: 2, kind: linkScheme, text: whole},
	}, got)
}

func TestRowScannerJoinsWrappedURLAcrossFourRows(t *testing.T) {
	const width, margin = 110, 102
	rows := []string{
		"https://auth.rune.build/authorize?access_type=offline&client_id=XHBpJIm3q6PYazpxZMAhcwxAuR5Ks9B7&code_c",
		"hallenge=82mRxm5ftn_YTsr2kc0-imEjqLl9Q07b-gpFpb3z2QI&code_challenge_method=S256&redirect_uri=http%3A%2F",
		"%2F127.0.0.1%3A11524%2Fo%2Foauth2%2Fredirect&response_type=code&scope=offline_access+openid&state=435f9",
		"295-a571-4f50-bf70-7b00cbe5e44c",
	}
	cells := pane(width, 0, rows...)
	for _, y := range []int{0, 1, 2} {
		cells[y][margin].Bytes = cell.WrapMarker
	}

	whole := strings.Join(rows, "")
	got := new(rowScanner).scan(cells, nil)
	assert.Equal(t, []linkSpan{
		{y: 0, x0: 0, x1: margin + 1, kind: linkScheme, text: whole},
		{y: 1, x0: 0, x1: margin + 1, kind: linkScheme, text: whole},
		{y: 2, x0: 0, x1: margin + 1, kind: linkScheme, text: whole},
		{y: 3, x0: 0, x1: len(rows[3]), kind: linkScheme, text: whole},
	}, got)
}

// benchWrappedGrid builds a frame whose links overflow a pane and carry
// on across rows, so the join path is measured instead of skipped. Rows
// come in groups of three: a head and a middle that both overflow, then
// a tail that ends the address.
func benchWrappedGrid(rows, cols, left, paneWidth int) [][]term.Cell {
	const head = "https://example.com/"
	grid := make([][]term.Cell, rows)
	for y := range grid {
		grid[y] = make([]term.Cell, cols)
		text := strings.Repeat("b", paneWidth)
		if y%3 == 0 {
			text = head + strings.Repeat("a", paneWidth-len(head))
		}
		if y%3 == 2 {
			text = strings.Repeat("c", paneWidth/2)
		}
		copy(grid[y][left:], cellRow(text))
		if y%3 != 2 {
			markWrapped(grid, y)
		}
	}
	return grid
}

func BenchmarkRowScannerScanWrapped(b *testing.B) {
	for _, frame := range benchFrames {
		left := frame.cols / 8
		cells := benchWrappedGrid(frame.rows, frame.cols, left, frame.cols-2*left)
		b.Run(frame.name, func(b *testing.B) {
			var s rowScanner
			var spans []linkSpan
			b.ReportAllocs()
			for b.Loop() {
				spans = s.scan(cells, spans[:0])
			}
		})
	}
}

func TestSchemeLinkPositions(t *testing.T) {
	suite := []struct {
		description string
		text        string
		wantPath    string
		wantURL     string
		wantLine    int
		wantCol     int
	}{
		{description: "a file url with no position", text: "file:///x/y.go",
			wantPath: "/x/y.go", wantURL: "file:///x/y.go"},
		{description: "a file url with a line", text: "file:///x/y.go:7",
			wantPath: "/x/y.go", wantURL: "file:///x/y.go", wantLine: 7, wantCol: 0},
		{description: "a file url with a line and a column",
			text: "file:///x/y.go:7:2", wantPath: "/x/y.go",
			wantURL: "file:///x/y.go", wantLine: 7, wantCol: 2},
		{description: "a fragment names a line and a column",
			text: "file:///x/y.go#42:5", wantPath: "/x/y.go",
			wantURL: "file:///x/y.go", wantLine: 42, wantCol: 5},
		{description: "a fragment names a line", text: "file:///x/y.go#42",
			wantPath: "/x/y.go", wantURL: "file:///x/y.go", wantLine: 42, wantCol: 0},
		{description: "an ambiguous suffix stays in the path",
			text: "file:///x/y.go:7:2:4", wantPath: "/x/y.go:7:2:4",
			wantURL: "file:///x/y.go:7:2:4"},
		{description: "a non-file url carries no position",
			text: "https://example.com/#42", wantURL: "https://example.com/#42"},
	}

	for _, tc := range suite {
		t.Run(tc.description, func(t *testing.T) {
			link, ok := schemeLink(tc.text)
			require.True(t, ok)
			assert.Equal(t, tc.wantPath, link.Path)
			// The position is not part of the file's address: a tab
			// whose URI still carried it would open a second copy of a
			// file that is already open.
			assert.Equal(t, tc.wantURL, link.URL.String())
			assert.Equal(t, tc.wantLine, link.Line)
			assert.Equal(t, tc.wantCol, link.Col)
		})
	}
}

// benchLogGrid builds a frame of log output, which is mostly colons that
// do not start a position.
func benchLogGrid(rows, cols int) [][]term.Cell {
	const line = "2026-11-12T13:51:05Z level=info note: key: value"
	grid := make([][]term.Cell, rows)
	for y := range grid {
		row := cellRow(line)
		if len(row) > cols {
			row = row[:cols]
		}
		grid[y] = row
	}
	return grid
}

func BenchmarkRowScannerScanLogs(b *testing.B) {
	for _, frame := range benchFrames {
		cells := benchLogGrid(frame.rows, frame.cols)
		b.Run(frame.name, func(b *testing.B) {
			var s rowScanner
			var spans []linkSpan
			b.ReportAllocs()
			for b.Loop() {
				spans = s.scan(cells, spans[:0])
			}
		})
	}
}

func TestRowScannerDropsAHalfPathInAFramedPane(t *testing.T) {
	// The wrap marker sits at the pane's margin, not the row's last cell,
	// so the row above has to be read through the pane the span is in.
	const width, left, paneWidth = 40, 2, 18
	cells := framed(width, left, paneWidth, "error in cmd/rune/", "main.go:12:3: boom")
	cells[0][left+paneWidth-1].Bytes = cell.WrapMarker

	got := new(rowScanner).scan(cells, nil)
	assert.Empty(t, got, "main.go is the second half of cmd/rune/main.go")
}

func TestRowScannerDropsAHalfPathInARightHandPane(t *testing.T) {
	// The pane on the row above is not the first one, so the row's last
	// cell is the right pane's margin and the left pane's marker is
	// missed by a check that only looks at the end of the row.
	const width, left, paneWidth = 60, 8, 18
	cells := pane(width, left, "error in cmd/rune/", "main.go:12:3: boom")
	for y := range cells {
		cells[y][left-1].Ch = '│'
		cells[y][left+paneWidth].Ch = '█'
	}
	cells[0][left+paneWidth-1].Bytes = cell.WrapMarker
	// A right-hand pane whose margin is the row's last written cell.
	copy(cells[0][left+paneWidth+2:], cellRow("x.go:1"))

	got := new(rowScanner).scan(cells, nil)
	for _, span := range got {
		assert.NotEqual(t, "main.go", span.link.Path,
			"main.go is the second half of cmd/rune/main.go")
		assert.NotContains(t, span.link.Path, "main.go:12")
	}
}

func TestRowScannerKeepsAPathAfterAPendingURL(t *testing.T) {
	// A pending wrapped URL in the left pane and a path in the right one:
	// settling the URL must drop only the URL span, not the path span
	// that was appended after it, and the path must not leave the URL
	// pending with no text at all.
	const width, left, paneWidth = 60, 2, 12
	cells := pane(width, left, "see https://")
	for y := range cells {
		cells[y][left-1].Ch = '│'
		cells[y][left+paneWidth].Ch = '█'
	}
	cells[0][left+paneWidth-1].Bytes = cell.WrapMarker
	copy(cells[0][left+paneWidth+2:], cellRow("a/b.go:1 https://b.com"))

	got := new(rowScanner).scan(cells, nil)

	var paths, urls int
	for _, span := range got {
		switch span.kind {
		case linkPath:
			paths++
			assert.Equal(t, "a/b.go", span.link.Path)
			assert.Equal(t, 1, span.link.Line)
		case linkScheme:
			urls++
			assert.NotEmpty(t, span.text,
				"a scheme span must never reach the observer with no text")
		}
	}
	assert.Equal(t, 1, paths, "the path in the right pane must survive")
	assert.Equal(t, 1, urls, "only the right URL has a host")
}

func TestRowScannerReadsAGrepLineOnlyWhenThePathStartsItsPane(t *testing.T) {
	// A framed pane puts a border to the left of the text, so a check
	// that scans from column zero sees the border and stops treating
	// the reference as a grep line. The pane's own start is what
	// matters.
	const width, left, paneWidth = 40, 2, 30
	cells := framed(width, left, paneWidth, "data.csv:3:100,200")

	got := new(rowScanner).scan(cells, nil)
	require.Len(t, got, 1)
	assert.Equal(t, "data.csv", got[0].link.Path)
	assert.Equal(t, 3, got[0].link.Line)
	assert.Equal(t, 0, got[0].link.Col,
		"the match is grep output, not a column")
}
