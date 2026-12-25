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

package markdown

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/term"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden files in testdata")

// goldenCase is a document drawn at a width. Its golden is what a reader
// gets: the screen, the text that has a style and where the links go.
type goldenCase struct {
	name   string
	src    string
	width  int  // 40 when zero
	tags   bool // Config.LiteralTags
	images bool // whether images are supported
}

// testGolden compares cases with testdata/<file>.golden, which holds them
// all so that they can be reviewed together. Run with -update to rewrite
// it, and read the difference: it is the assertion.
func testGolden(t *testing.T, file string, cases []goldenCase) {
	t.Helper()
	path := filepath.Join("testdata", file+".golden")
	want := map[string]string{}
	if !*updateGolden {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		for _, section := range strings.Split(string(data), "\n=== ")[1:] {
			name, body, _ := strings.Cut(section, "\n")
			want[name] = strings.TrimSuffix(body, "\n")
		}
	}
	var all strings.Builder
	all.WriteString("Written by go test -update. Each case is its source, then what is drawn.\n")
	seen := map[string]bool{}
	for _, tt := range cases {
		require.False(t, seen[tt.name], "two cases are called %q", tt.name)
		seen[tt.name] = true
		got := renderGolden(t, tt)
		fmt.Fprintf(&all, "\n=== %s\n%s\n", tt.name, got)
		if *updateGolden {
			continue
		}
		t.Run(tt.name, func(t *testing.T) {
			require.Contains(t, want, tt.name, "not in %s; run with -update", path)
			assert.Equal(t, want[tt.name], got)
		})
	}
	if *updateGolden {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(path, []byte(all.String()), 0o644))
		return
	}
	for name := range want {
		assert.True(t, seen[name], "%s has %q, which is not a case", path, name)
	}
}

func renderGolden(t *testing.T, tt goldenCase) string {
	t.Helper()
	if tt.width == 0 {
		tt.width = 40
	}
	cfg := DefaultConfig()
	cfg.LiteralTags = tt.tags
	if tt.images {
		cfg.ImagesConfig = ImagesConfig{
			Storage:     storagestub.NewInMemoryService(),
			Interrupter: term.NopInterrupter(),
			FS:          pictureFS{},
		}
	}
	md, err := NewWithConfig(tt.src, cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, md.Close()) }()

	var b strings.Builder
	for line := range strings.Lines(tt.src) {
		// Quoted when the source has characters that would not show.
		if q := fmt.Sprintf("%+q", strings.TrimSuffix(line, "\n")); strings.Contains(q, `\u`) ||
			strings.Contains(q, `\x`) || strings.Contains(q, `\a`) || strings.Contains(q, `\r`) {
			line = q + "\n"
		}
		b.WriteString("  " + strings.TrimSuffix(line, "\n") + "\n")
	}
	b.WriteString("---\n")

	screen, md := drawAll(t, md, tt.width)
	for _, row := range strings.Split(screen.String(), "\n") {
		b.WriteString("|" + row + "|\n")
	}
	names := []struct {
		name string
		attr term.Attributes
	}{
		{"h1", cfg.H1}, {"h2", cfg.H2}, {"h3", cfg.H3}, {"h4", cfg.H4}, {"h5", cfg.H5}, {"h6", cfg.H6},
		{"bold", cfg.Bold}, {"italic", cfg.Italic}, {"strike", cfg.Strikethrough},
		{"code", cfg.InlineCode}, {"link", cfg.Link}, {"quote", cfg.Blockquote},
	}
	styleOf := func(cell term.Cell) string {
		for _, s := range names {
			if cell.Attributes() == s.attr {
				return s.name
			}
		}
		return ""
	}
	cells := screen.Cells()
	for y := range len(cells) / tt.width {
		row := cells[y*tt.width : (y+1)*tt.width]
		for x := 0; x < len(row); {
			style, url := styleOf(row[x]), ""
			if link := md.LinkAt(x, y); link != nil {
				url = link.URL
			}
			start := x
			var text strings.Builder
			for ; x < len(row) && styleOf(row[x]) == style; x++ {
				to := ""
				if link := md.LinkAt(x, y); link != nil {
					to = link.URL
				}
				if to != url {
					break
				}
				if row[x].Ch != 0 {
					text.WriteRune(row[x].Ch)
				}
			}
			if s := strings.TrimSpace(text.String()); s != "" && (style != "" || url != "") {
				fmt.Fprintf(&b, "%d:%d %s %q", y, start, style, s)
				if url != "" {
					fmt.Fprintf(&b, " -> %s", url)
				}
				b.WriteString("\n")
			}
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// drawAll draws the whole of md at width and checks what holds for any
// document: heights add up, the text that can be copied is the text that is
// drawn, and nothing drawn can act on a terminal.
func drawAll(t testing.TB, md *Component, width int) (*term.StringWriter, *Component) {
	t.Helper()
	height := md.Height(width)
	md.Resize(width, max(height, 1))
	require.Equal(t, height, md.totalHeight, "Height and the layout disagree")
	w := term.NewStringWriter(width, max(height, 1))
	require.NoError(t, w.Clear(term.Attributes{}))
	md.Draw(w)
	require.NoError(t, w.Flush())

	y := 0
	for i, blk := range md.blocks {
		for row := range md.blockHeights[i] {
			for x := range width {
				cell := w.Cells()[(y+row)*width+x]
				for _, r := range append([]rune{cell.Ch}, cell.CombiningRunes()...) {
					if isTerminalControl(r) && r != 0 || isBidiOverride(r) {
						t.Fatalf("%U is on the screen at (%d, %d)", r, x, y+row)
					}
				}
				if ch, ok := blk.CharAt(x, row); cell.Ch != 0 && cell.Ch != ' ' && (!ok || ch != cell.Ch) {
					t.Fatalf("CharAt(%d, %d) of a %T is %q but %q is drawn", x, row, blk, ch, cell.Ch)
				}
				if link := md.LinkAt(x, y+row-md.offset); link != nil &&
					(link.URL == "" || drawable(link.URL) != link.URL) {
					t.Fatalf("a link to %q at (%d, %d)", link.URL, x, y+row)
				}
			}
		}
		y += md.blockHeights[i]
	}
	return w, md
}
