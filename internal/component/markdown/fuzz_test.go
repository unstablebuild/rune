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
	"context"
	"image"
	"testing"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/cell"
)

func FuzzParse(f *testing.F) {
	f.Add("# Hello")
	f.Add("Hello **world**")
	f.Add("- item\n- item2")
	f.Add("```go\ncode\n```")
	f.Add("> quote")
	f.Add("---")
	f.Add("| a | b |\n|---|---|\n| 1 | 2 |")
	f.Add("")
	f.Add("# H1\n\n## H2\n\n### H3")
	f.Add("*italic* **bold** `code` ~~strike~~")
	f.Add("[link](http://example.com)")
	f.Add("- a\n  > b\n\n  ```\n  c\n  ```\n-\n- > # d")

	cfg := DefaultConfig()
	f.Fuzz(func(t *testing.T, input string) {
		_, err := parse(input, &cfg, images{}, false)
		if err != nil {
			t.Skip()
		}
	})
}

func FuzzRender(f *testing.F) {
	f.Add("# Hello", 80, 24)
	f.Add("Hello **world**", 40, 10)
	f.Add("- item\n- item2", 20, 5)
	f.Add("", 10, 10)
	f.Add("# Title\n\nParagraph", 1, 1)
	f.Add("Long text that needs to wrap around", 5, 3)
	f.Add("![a](a.png) [![b](bb.png)](u)\n![](c.png)\\\n![dddd](d)", 7, 4)
	f.Add("Text ![a](a.png)\n\n- ![b](b.png)\n\n> ![c](c.png)", 12, 6)
	f.Add(`[![a](a.png "Acme"){cols=4}](u) ![bb](bb.png "B"){rows=1000 cols=1000 maintain_aspect_ratio=false}`, 9, 5)
	f.Add("1. a\n   ```\n   b\n   ```\n   > - c\n   >   > ![d](d.png)\n\n   | e |\n   |---|", 9, 5)
	f.Add("<a>\n<esc> <kbd>b</kbd><br><br/>\n\n| <br>c<br> |\n|---|\n\n- <!--\n- </p>\n> <br>", 6, 5)

	f.Fuzz(func(t *testing.T, input string, width, height int) {
		if width < 0 || height < 0 || width > 1000 || height > 1000 {
			t.Skip()
		}

		for _, images := range []bool{false, true} {
			cfg := DefaultConfig()
			cfg.LiteralTags = images
			if images {
				cfg.ImagesConfig = ImagesConfig{
					Storage:     storagestub.NewInMemoryService(),
					Interrupter: term.NopInterrupter(),
					FS:          pictureFS{},
				}
			}
			md, err := NewWithConfig(input, cfg)
			if err != nil {
				t.Skip()
			}
			// Sizes vary with the destination; every third one fails.
			fakes := make(map[string]*fakeImage)
			for _, i := range md.imageBlocks {
				for _, it := range md.blocks[i].(*imageBlock).items {
					n := len(it.dest) % 3
					fakes[it.dest] = loaded(image.Pt(n*len(it.dest)*20, n*30))
				}
			}
			useFakes(md, fakes)
			md.Resize(width, height)

			if width > 0 && height > 0 {
				w := term.NewStringWriter(width, height)
				w.SetContext = cell.ContextWithPixelSize(context.Background(),
					cell.PixelSize{Width: 10, Height: 20})
				md.Draw(w)
				md.SeekTo(md.MaxSeekOffset())
				md.Draw(w)
			}
			_ = md.Close()
		}
	})
}

// FuzzHTML checks on any document what drawAll does.
func FuzzHTML(f *testing.F) {
	f.Add("<p>a <b>b</b> &#27;[2J&#x9b;<br>c <a href=\"java&#10;script:d\">e</a></p>", 12, true)
	f.Add("<ul><li>a<ol start=9><li>b</ol><li><p>c<blockquote>d</ul>\n\n- <i>e\n> </i>f", 9, false)
	f.Add("<table><caption>a<tr><th colspan=2 align=right>b<tr><td rowspan=9>c<td>d<td>e</table>", 14, false)
	f.Add("<table>\n<tr><td>\n\n**a**\n\n</td><td><pre lang=go>b</pre></table>\n<h1><img src=c.png alt=d width=9>", 20, true)
	f.Add("a <!-- b\n\n<!-- c --><script>d</script><style>e\n<details><summary>f</summary>", 30, true)
	f.Add("<<b>a</<b>><c d='\u202e'><DIV/>\x00\xff\r<q><sup>1</q>|<br>|\n|-|\n|<b>e|</b>f|", 5, true)
	f.Fuzz(func(t *testing.T, input string, width int, literal bool) {
		if width < 1 || width > 300 || len(input) > 4096 {
			t.Skip()
		}
		cfg := DefaultConfig()
		cfg.LiteralTags = literal
		md, err := NewWithConfig(input, cfg)
		if err != nil {
			t.Skip()
		}
		drawAll(t, md, width)
		_ = md.Close()
	})
}

func FuzzScroll(f *testing.F) {
	f.Add("# H1\n\n# H2\n\n# H3", 10)
	f.Add("Line\nLine\nLine\nLine\nLine\nLine\nLine\nLine\nLine\nLine\n", 5)
	f.Add("Short", 100)

	f.Fuzz(func(t *testing.T, input string, scrollOps int) {
		if scrollOps < 0 || scrollOps > 1000 {
			t.Skip()
		}

		md, err := New(input)
		if err != nil {
			t.Skip()
		}
		md.Resize(40, 5)

		for range scrollOps {
			if scrollOps%2 == 0 {
				md.SeekDown()
			} else {
				md.SeekUp()
			}
		}

		if md.SeekOffset() < 0 {
			t.Errorf("offset became negative: %d", md.SeekOffset())
		}
		if md.SeekOffset() > md.MaxSeekOffset() {
			t.Errorf("offset exceeded max: %d > %d", md.SeekOffset(), md.MaxSeekOffset())
		}
	})
}
