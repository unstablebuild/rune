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
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/term"
)

func TestHTMLText(t *testing.T) {
	testGolden(t, "html_text", []goldenCase{
		{name: "bold", src: "a <b>b</b> <strong>c</strong> d"},
		{name: "italic", src: "<i>a</i> <em>b</em> <cite>c</cite> <dfn>d</dfn>"},
		{name: "struck", src: "<s>a</s> <del>b</del> <strike>c</strike>"},
		{name: "code", src: "<code>a</code> <kbd>b</kbd> <samp>c</samp> <tt>d</tt>"},
		{name: "elements without a style", src: "<u>a</u> <ins>b</ins> <mark>c</mark> <small>d</small> <big>e</big> <span>f</span> <font color=red>g</font> <abbr title=x>h</abbr>"},
		{name: "nested styles", src: "<b>a <i>b <code>c</code></i></b> d"},
		{name: "html in markdown emphasis", src: "**a <i>b</i> c** d"},
		{name: "markdown emphasis in html", src: "<b>a *b* `c`</b> d"},
		{name: "html crossing markdown emphasis", src: "*a <b>b* c</b> d"},
		{name: "markdown in a line that starts with a tag", src: "<b>Note:</b> read *this*"},
		{name: "superscript numbers", src: "10<sup>-9</sup>, x<sup>2</sup>, 2<sup>n+1</sup>"},
		{name: "superscript without characters for it", src: "1<sup>st</sup>"},
		{name: "superscript link", src: `a<sup><a href="#fn1">1</a></sup>`},
		{name: "subscript", src: "H<sub>2</sub>O"},
		{name: "quotation", src: "he said <q>go <b>now</b></q>."},
		{name: "ruby", src: "<ruby>漢<rp>(</rp><rt>kan</rt><rp>)</rp></ruby>"},
		{name: "direction override is ignored", src: `<bdo dir="rtl">abc</bdo>`},
		{name: "br", src: "a<br>b<br/>c<BR />d"},
		{name: "br leaves no blank at the end of the line", src: "a <br> b"},
		{name: "two br leave a blank row", src: "a<br><br>b"},
		{name: "br around text adds no rows", src: "<br>a<br>\n\nb"},
		{name: "br alone draws nothing", src: "a\n\n<br>\n\nb"},
		{name: "wbr", src: "super<wbr>long"},
		{name: "comment in a line", src: "a <!-- b --> c"},
		{name: "comment block", src: "a\n\n<!-- b\n\nc -->\n\nd"},
		{name: "text after a comment block", src: "<!-- a --> b"},
		{name: "blank space collapses", src: "<p>a\n\n</p>\n\n<p>  b  \t <b>  c </b>\n   d  </p>"},
		{name: "text wraps", src: "<p>one <b>two three</b> four</p>", width: 9},
		{name: "wide text", src: "<b>中文</b><i>字</i>", width: 6},
		{name: "in a heading", src: "# a <i>b</i><br>c"},
		{name: "in a table cell", src: "| a | b |\n|---|---|\n| <b>x</b><br>y | <kbd>z</kbd> |", width: 20},
		{name: "blocks in a table cell take lines", src: "| a | b |\n|---|---|\n| x<ul><li>1</li><li>2<p>3</p></li></ul>y | <ol start=9><li><p>i</p></li><li>j</li></ol> |", width: 20},
		{name: "pre in a table cell", src: "| a |\n|---|\n| run<pre>ls -a<br>pwd</pre>now |", width: 12},
		{name: "in a link", src: "[a <b>b</b><br>c](https://x.y)"},
		{name: "in list items", src: "- <b>a</b>\n- b<br>c\n1. <kbd>d</kbd>"},
		{name: "in quotes", src: "> <b>a</b><br>b"},
		{name: "references", src: "&lt;b&gt; &amp;amp; &copy; &#65;&#x42; &nbsp;c &bogus; &"},
		{name: "references in html", src: "<p>&lt;b&gt; &amp;amp; &copy; &#65;&#x42; &bogus; &</p>"},
		{name: "references in code are literal", src: "`&lt;`"},
		{name: "references in html code are not", src: "<code>&lt;a&gt;</code>"},
		{name: "escaped references and tags", src: `\&lt; \<b>a\</b>`},
	})
}

func TestHTMLBlocks(t *testing.T) {
	testGolden(t, "html_blocks", []goldenCase{
		{name: "paragraphs", src: "<p>a</p>\n<p>b</p>"},
		{name: "paragraphs without closing tags", src: "<p>a\n<p>b"},
		{name: "text around paragraphs", src: "<div>a<p>b</p>c</div>"},
		{name: "groups", src: "<div>a</div><section>b<article>c</article></section><center>d</center>"},
		{name: "headings", src: "<h1>a</h1><h2>b</h2>\n<h3 align=center>c <i>d</i></h3><h6>e</h6>"},
		{name: "heading closed by another level", src: "<h2>a</h3>b"},
		{name: "empty elements", src: "a\n\n<p></p><div> </div><h2></h2><ul></ul><table></table><blockquote></blockquote><pre></pre>\n\nb"},
		{name: "rule", src: "<p>a<hr>b", width: 8},
		{name: "quote", src: "<blockquote>a<p>b</p><blockquote>c</blockquote></blockquote>d"},
		{name: "style in a quote", src: "<blockquote><b>a</b> b</blockquote>"},
		{name: "details", src: "<details>\n<summary>More <code>x</code></summary>\n\n- a\n- b\n\n</details>\n\nc"},
		{name: "details with html inside", src: "<details open><summary>More</summary><p>a</p></details>"},
		{name: "details without a summary", src: "<details>a</details>"},
		{name: "terms", src: "<dl><dt>a<dd>b<dd>c<dt>d</dt><dd><p>e</p></dd></dl>"},
		{name: "figure", src: "<figure><p>a</p><figcaption>b</figcaption></figure>"},
		{name: "pre", src: "<pre>\n  a\n\n    b &lt;c&gt;\n</pre>", width: 14},
		{name: "pre keeps its blank space and drops styles", src: "<pre>a  <b>b</b>\n\tc</pre>", width: 14},
		{name: "pre with code", src: `<pre lang="go"><code class="x language-sh">ls</code></pre>`, width: 8},
		{name: "pre with lines in elements", src: "<pre><div>a</div><div>b</div>c<br>d</pre>", width: 8},
		{name: "pre in a line of text", src: "a <pre>b</pre> c", width: 8},
		{name: "pre in a group with a blank line", src: "<div><pre>\na\n\n**b**\n</pre></div>", width: 8},
		{name: "a style around blocks", src: "<b><p>a</p><ul><li>b</li></ul></b>c"},
		{name: "blocks in a paragraph of text", src: "a <div>b</div> c <blockquote>d</blockquote>"},
	})
}

func TestHTMLLists(t *testing.T) {
	testGolden(t, "html_lists", []goldenCase{
		{name: "bullets", src: "<ul>\n  <li>a</li>\n  <li>b</li>\n</ul>"},
		{name: "numbers", src: "<ol><li>a<li>b</ol>"},
		{name: "numbers from a start", src: `<ol start="9"><li>a<li>b</ol>`},
		{name: "start of zero", src: `<ol start="0"><li>a<li>b</ol>`},
		{name: "starts that are not numbers", src: `<ol start="-3"><li>a</ol><ol start="x"><li>b</ol><ol start=""><li>c</ol>`},
		{name: "nested", src: "<ul><li>a<ol><li>b</li><li>c</li></ol></li><li>d</li></ul>"},
		{name: "a list between items", src: "<ul><li>a</li><ul><li>b</li></ul><li>c</li></ul>"},
		{name: "text between items", src: "<ul>x<li>a</li>y<b>z</b><li>b</li></ul>"},
		{name: "paragraphs make a list loose", src: "<ul><li><p>a</p></li><li>b</li></ul>"},
		{name: "blocks in items", src: "<ul><li>a<pre>b</pre></li><li><h3>c</h3>d</li><li><blockquote>e</blockquote></li></ul>", width: 12},
		{name: "empty items", src: "<ul><li></li><li>a</li><li></ul>"},
		{name: "items without a list", src: "<div><li>a</li><li>b</li></div>c"},
		{name: "a list in a line of text", src: "has:<ul><li>a</li><li>b</li></ul>and more"},
		{name: "markdown in an item", src: "<ul>\n<li>\n\n**a**\n\n```\nb\n```\n\n</li>\n<li>c</li>\n</ul>", width: 12},
		{name: "items wrap", src: "<ol><li>one two three</li></ol>", width: 9},
	})
}

func TestHTMLTables(t *testing.T) {
	testGolden(t, "html_tables", []goldenCase{
		{name: "header", src: "<table>\n<thead><tr><th>a</th><th>b</th></tr></thead>\n<tbody><tr><td>c</td><td>d</td></tr></tbody>\n</table>", width: 11},
		{name: "header cells in the first row", src: "<table><tr><th>a<th>b<tr><td>c<td>d</table>", width: 11},
		{name: "cells of a thead", src: "<table><thead><tr><td>a<td>b<tbody><tr><td>c<td>d</table>", width: 11},
		{name: "no header", src: "<table><tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table>", width: 11},
		{name: "no header links and wraps", src: `<table><tr><td><a href="https://x.y">one two</a></td><td>b</td></tr><tr><td>c</td><td><a href="https://z.y">d</a></td></tr></table>`, width: 11},
		{name: "header cells in a column", src: "<table><tr><th>a</th><td>b</td></tr><tr><th>c</th><td>d</td></tr></table>", width: 11},
		{name: "cells without a row", src: "<table><td>a<td>b</table>", width: 11},
		{name: "rows of different lengths", src: "<table><tr><td>a<tr><td>b<td>c<td>d<tr><td>e<td>f</table>", width: 13},
		{name: "colspan", src: "<table><tr><th colspan=2>a</th><th>b</th></tr><tr><td>c<td>d<td>e</tr></table>", width: 13},
		{name: "colspan for the whole row", src: "<table><tr><td>a<td>b<tr><td colspan=100>c</table>", width: 11},
		{name: "rowspan", src: "<table><tr><td rowspan=2>a<td>b<tr><td>c<tr><td>d<td>e</table>", width: 11},
		{name: "rowspan in a later column", src: "<table><tr><td>a<td rowspan=3>b<td>c<tr><td>d<td>e<tr><td>f</table>", width: 13},
		{name: "colspan and rowspan", src: "<table><tr><td colspan=2 rowspan=2>a<td>b<tr><td>c<tr><td>d<td>e<td>f</table>", width: 13},
		{name: "spans that are not numbers", src: "<table><tr><td colspan=-1 rowspan=x>a<td colspan=0>b<tr><td rowspan=''>c<td>d</table>", width: 11},
		{name: "alignment", src: "<table><tr><th align=right>a<th align=center>b<th>c<tr><td>1<td>2<td>3</table>", width: 19},
		{name: "caption", src: "<table><caption>t <i>u</i></caption><tr><td>a<td>b</table>", width: 11},
		{name: "text outside cells", src: "<table>x<tr>y<td>a<td>b</tr>z</table>", width: 11},
		{name: "columns", src: "<table><colgroup><col><col></colgroup><tr><td>a<td>b</table>", width: 11},
		{name: "breaks and lists in cells", src: "<table><tr><td>a<br>b<td><ul><li>c<li>d</ul></table>", width: 13},
		{name: "one cell is a layout", src: "<table><tr><td>a<p>b</p></td></tr></table>"},
		{name: "code in a cell makes a layout", src: "<table><tr><td>a</td><td><pre>b</pre></td></tr><tr><th>c</th></tr></table>", width: 12},
		{name: "markdown in cells", src: "<table>\n<tr>\n<td>\n\n**a**\n\n</td>\n<td>\n\n```\nb\n```\n\n</td>\n</tr>\n</table>\n\nc", width: 12},
		{name: "a table in a cell", src: "<table><tr><td>a<td><table><tr><td>b<td>c</table><td>d</table>e", width: 11},
		{name: "cells without a table", src: "<div><td>a</td> <tr><td>b</td></tr></div>"},
		{name: "in a list", src: "<ul><li>a<table><tr><td>b<td>c</table></ul>", width: 13},
		{name: "in a line of text", src: "a <table><tr><td>b</td><td>c</td></tr></table> d", width: 11},
		{name: "empty cells", src: "<table><tr><td></td><td></td></tr></table>a", width: 11},
	})
}

func TestHTMLLinks(t *testing.T) {
	testGolden(t, "html_links", []goldenCase{
		{name: "schemes that lead somewhere", src: `<a href="https://x.y/a?b=c&amp;d#e">a</a> <a href="http://x.y">b</a> <a href="mailto:a@x.y">c</a>`},
		{name: "paths and fragments", src: `<a href="docs/a.md">a</a> <a href="/b">b</a> <a href="#c">c</a> <a href="?q">d</a>`},
		{name: "blank space around the address", src: "<a href=\" https://x.y\n\">a</a>"},
		{name: "style and blocks inside", src: `<a href="https://x.y">a <b>b</b><p>c</p></a>d`},
		{name: "a link in a link ends it", src: `<a href="https://x.y">a <a href="https://z.y">b</a> c</a>`},
		{name: "markdown inside", src: `<a href="https://x.y">a *b* [c](https://z.y)</a>`},
		{name: "an address as the text keeps its own", src: `<a href="https://evil.example">https://good.example</a>`},
		{name: "a link that is not closed ends with its paragraph", src: "<a href=\"https://x.y\">a\n\nb"},
		{name: "a self-closing link holds nothing", src: `<a href="https://x.y"/>a`},
		{name: "anchors", src: `<a name="x"></a><a id="y">a</a>`},
		{name: "the first of two addresses", src: `<a href="https://x.y" href="https://evil.example" HREF="https://evil.example">a</a>`},
		{name: "attribute syntax", src: "<a class='x' href = https://x.y/a target=_blank onclick=\"evil()\">a</a>"},
	})
}

func TestHTMLImages(t *testing.T) {
	testGolden(t, "html_images", []goldenCase{
		{name: "alt text", src: `a <img src="b.png" alt="the  b"> c`, images: true},
		{name: "address without an alt text", src: `a <img src="b.png"> c`, images: true},
		{name: "nothing to say", src: `a <img> c`, images: true},
		{name: "images are not supported", src: `a <img src="b.png" alt="b"> <img src="c.png">`},
		{name: "in a link", src: `a <a href="https://x.y"><img src="b.png" alt="b"></a>`, images: true},
		{name: "alone", src: `<p align="center"><img src="b.png" alt="b" title="c"></p>`, images: true},
		{name: "logo in a heading", src: `<h1 align="center"><a href="https://x.y"><img src="b.png" alt="b"></a></h1>`, images: true},
		{name: "logo and text in a heading", src: `<h1><img src="b.png" alt="b"><br>Name</h1>`, images: true},
		{name: "badges", src: "<p>\n<a href=\"https://x.y\"><img src=\"a.png\" alt=\"a\"></a>\n<img src=\"b.png\" alt=\"b\"><br><img src=\"c.png\" alt=\"c\">\n</p>", images: true},
		{name: "picture", src: `<picture><source srcset="dark.png" media="x"><img src="a.png" alt="a"></picture>`, images: true},
		{name: "in list items and cells", src: `<ul><li><img src="a.png" alt="a"></ul><table><tr><td><img src="b.png" alt="b"><td>c</table>`, images: true, width: 12},
		{name: "a markdown image between tags", src: `<b>x</b> ![a](a.png)`, images: true},
		{name: "a markdown image in an element", src: "<div align=center>\n\n![a](a.png)\n\n</div>", images: true},
		{name: "addresses that are not images to load", src: `<img src="data:image/png;base64,AAAA"> <img src="file:///etc/x.png"> <img src="javascript:x"> <img src="//x.y/a.png">`, images: true},
	})
}

func TestHTMLAmongMarkdown(t *testing.T) {
	testGolden(t, "html_mixed", []goldenCase{
		{name: "markdown is literal in a block of html", src: "<div>\n**a**\n- b\n</div>"},
		{name: "markdown after a blank line", src: "<div>\n\n**a**\n- b\n\n</div>"},
		{name: "html interrupts a paragraph", src: "a\n<div>b</div>\n\nc"},
		{name: "an element left open", src: "<div><b>a\n\n**b**\n\nc"},
		{name: "a closing tag in a paragraph", src: "<blockquote>\n\na</blockquote>\n\nb"},
		{name: "a table closed in a paragraph", src: "<table><tr><td>a</td><td>\n\n*b* </td></tr></table>\n\nc", width: 12},
		{name: "in list items", src: "- a\n  <details><summary>b</summary>\n\n  c\n\n  </details>\n- d"},
		{name: "elements end with their list item", src: "- <b>a\n- b\n\n<i>c"},
		{name: "in quotes", src: "> <ul><li>a</li></ul>\n>\n> b\n\nc"},
		{name: "in an indented block it is code", src: "    <b>a</b>", width: 12},
		{name: "in fences and code spans it is code", src: "```html\n<b>a</b>\n```\n\n`<b>`", width: 12},
		{name: "a readme", width: 60, images: true, src: `<h1 align="center">
  <br>
  <a href="https://acme.example"><img src="logo.png" alt="Acme" width="200"></a>
  <br>
  Acme
</h1>

<h4 align="center">A tool for <a href="https://x.y" target="_blank">things</a>.</h4>

<p align="center">
  <a href="#install">Install</a> •
  <a href="#license">License</a>
</p>

## Install

Press <kbd>Ctrl</kbd>+<kbd>C</kbd>, then:

<details>
<summary><strong>macOS</strong></summary>

` + "```sh\nbrew install acme\n```" + `

</details>

| Key | Does |
| --- | --- |
| <kbd>q</kbd> | quit<br>or close |

## License

MIT &copy; <a href="https://acme.example">Acme</a>
`},
	})
}

func TestHTMLMalformed(t *testing.T) {
	testGolden(t, "html_malformed", []goldenCase{
		{name: "tags closed in the wrong order", src: "<b>a <i>b</b> c</i> d"},
		{name: "tags that were never opened", src: "a</b></p></div></table></li></td> b"},
		{name: "block tags that were never opened", src: "</div></p></ul>a"},
		{name: "a style tag does not close outside its block", src: "<b><div>a</b> b</div> c</b> d"},
		{name: "a cell does not close what is around the table", src: "<div><table><tr><td>a</div>b<td>c</table>d</div>", width: 13},
		{name: "a paragraph holds no blocks", src: "<p>a<div>b</div>c</p>"},
		{name: "a tag that never ends", src: "<div>a</div><a href=\"x>b</a>"},
		{name: "a tag cut short", src: "<div>a<b"},
		{name: "a comment that never ends", src: "a\n\n<!-- b\n\nc"},
		{name: "a comment that never ends in html", src: "<div>a <!-- b</div>\n\nc"},
		{name: "a comment that never ends before a tag", src: "a\n\n<!-- b <i>c</i>\n\nd <b>e</b>"},
		{name: "a declaration that never ends", src: "<div>a <!x b\n\nc"},
		{name: "a comment that never ends in a line", src: "a <!-- b"},
		{name: "comments that end early", src: "<!--> a -->\n\n<div><!-- x --!> b --></div>"},
		{name: "comments that are not", src: "<div>a <!x> <?php b ?> </ c> <![CDATA[d]]> e</div>"},
		{name: "a less-than sign", src: "<p>1 < 2 <3 a<b</p>\n\n1 < 2 <3"},
		{name: "blank space in tags", src: "<b\n>a</b\n> <p >b</p >"},
		{name: "attributes on closing tags", src: "<b>a</b x=y> b"},
		{name: "a slash in the middle", src: "<b/x>a</b> b"},
		{name: "bytes that are not text", src: "<p>a\xffb \xc3</p>\n\n\x9bc"},
		{name: "empty", src: "<>a</>"},
	})
}

func TestHTMLUnknownTags(t *testing.T) {
	cases := []goldenCase{
		{name: "keys and placeholders", src: "press <esc>, <c-f>, <ENTER> or cd <path>"},
		{name: "types and components", src: "Map<K>, Box<A>, <Table id=\"x\" /> and <Kbd>a</Kbd>"},
		{name: "capitals are tags", src: "a<BR><STRONG>b</STRONG>"},
		{name: "a placeholder alone on its line", src: "<path>\nis *it*"},
		{name: "placeholders in html", src: "<p>press <esc> in <title> and <b>go</b></p>"},
		{name: "elements that are placeholders", src: "<link> <title> <time> <var> <source> <input> <body> </html>"},
		{name: "forms", src: "<form action=https://x.y><input type=password name=p><button>ok</button></form>"},
		{name: "frames", src: "<iframe src=\"https://x.y\">a</iframe> <object data=x>b</object> <embed src=x>"},
		{name: "media", src: "<video src=x controls>a</video> <audio>b</audio>"},
		{name: "drawings", src: "<svg onload=x><path d=\"M0\"/><text>a</text></svg>"},
		{name: "a page", src: "<!DOCTYPE html>\n<html>\n<head><title>t</title>\n<style>b { c }</style>\n</head>\n<body>\n<h1>a</h1>\n<script>x()</script>\n</body>\n</html>"},
		{name: "script", src: "a\n\n<script>\nif (a < b) { x(\"</b>\") }\n\n</script>\n\nb"},
		{name: "script in html", src: "<div>a<script>x < y</script>b</div>"},
		{name: "script in a line", src: "a <script>x()</script> b"},
		{name: "a script that never ends", src: "<div>a<script>x\n<b>y</b>"},
		{name: "a style sheet", src: "<style>\n.a { b: c }\n</style>\n\nd"},
		{name: "an unknown closing tag", src: "a </foo> b"},
		{name: "raw text elements", src: "<div><textarea><b>a</b></textarea><xmp><i>b</i></xmp><plaintext>c</div>"},
	}
	testGolden(t, "html_unknown_hidden", cases)
	for i := range cases {
		cases[i].tags = true
	}
	testGolden(t, "html_unknown_literal", cases)
}

func TestHTMLHostile(t *testing.T) {
	cases := []goldenCase{
		{name: "escape sequences", src: "a \x1b[31mb <b>c\x1b[2J</b>\n\n<p>d\x1b]0;e\x07f</p>"},
		{name: "escape sequences in references", src: "a &#27;[31mb &#x1B;]0;c&#7;\n\n<p>d &#27;[2J&#x1b;c</p>"},
		{name: "c1 control characters", src: "a \u009b31m b\u0090c\n\n<p>d \u009d0;e\u009c</p>"},
		{name: "c1 control characters in references", src: "a &#155;31m &#x9b;b &#x90;\n\n<p>c &#155;31m &#x9b;d</p>"},
		{name: "other control characters", src: "a\x00b\x08c\x7fd &#0;e&#8;f&#127;\n\n<p>g\x00h\x08i\x7fj &#0;k&#8;l&#127;m</p>"},
		{name: "references without a character", src: "&#xD800; &#x110000; &#99999999999999999999; &#x; &#; &;\n\n<p>&#xD800; &#x110000; &#99999999999999999999; &#x; &#; &;</p>"},
		{name: "references are resolved once", src: "&amp;#27; &amp;lt;b&amp;gt;\n\n<p>&amp;#27; &amp;lt;b&amp;gt;</p>"},
		{name: "references do not make tags", src: "&lt;b&gt;a&lt;/b&gt;\n\n<p>&#60;b&#62;a&#60;/b&#62;</p>"},
		{name: "references do not make markdown", src: "<p>&#42;&#42;a&#42;&#42; &#91;b&#93;(https://x.y) &#96;c&#96;</p>"},
		{name: "carriage returns do not overwrite", src: "good\rbad\r\nc &#13;d\n\n<p>good\rbad &#13;d</p>\n\n    e\rf"},
		{name: "bytes that are not utf-8", src: "a\xff\xfe b\x9b31m\n\n<p>c\xff\xc0\x9b</p>"},
		{name: "text that reads backwards", src: "\u202egnp.exe &#x202e;b\u2066c\n\n<p>\u202egnp.exe &#x202e;b&#8294;c</p>"},
		{name: "backticks that are kept apart", src: "```\na\n``\u202e`\n<!-- b\n``\u2066`\nc\n```\n\n`` d`\u202e` <!-- `` e"},
		{name: "text drawn over other text", src: "a<sup>\x1b[1Ab</sup>\n\n<p style=\"position:fixed;top:0\">c</p>"},
		{name: "attributes", src: "<img alt=\"a&#27;[2Jb\" src=c.png title=\"&#x9b;d\">\n\ne <img alt=\"f\x1b[2J\u202eg\">", images: true},
		{name: "names and unknown tags", src: "a <esc\x1b[2J> <x\u009b31m> <y z=\"\x1b[2J\u202e\">\n\n<p><esc\x1b[2J> <y z=\"&#27;[2J\"></p>"},
		{name: "comments, scripts and declarations", src: "<div><!-- \x1b[2J --><!x \x1b[2J><script>\x1b[2J</script>a</div>\n\n<!-- \x1b[2J"},
		{name: "code", src: "<pre lang=\"go&#27;[2J\">a\x1b[2J&#x9b;b</pre>\n\n```go\x1b[2J\nc\x1b[2J\n```\n\n`d\x1b[2J`"},
		{name: "headings, lists and tables", src: "<h1>a&#27;[2J</h1><ul><li>b&#27;[2J</ul><table><tr><td>c&#27;[2J<td>d</table>\n\n# e&#27;[2J\n\n- f&#27;[2J\n\n|g&#27;[2J|\n|-|"},
		{name: "nothing hides text", src: "<p hidden>a</p><p style=\"display:none\">b</p><font color=white size=1>c</font><details><summary>d</summary>e</details><div aria-hidden=true width=0 height=0>f</div>"},
		{name: "nothing runs", src: "<a href=\"#\" onclick=\"x()\" onmouseover=x()>a</a> <img src=x onerror=x()> <b onload=x() style=\"background:url(javascript:x())\">b</b>"},
		{name: "a link does not reach past its element", src: "<div><a href=\"https://x.y\">a</div>b\n\nc <a href=\"https://x.y\">d\n\ne"},
		{name: "a link in a cell stays in it", src: "<table><tr><td><a href=\"https://x.y\">a<td>b</table>", width: 11},
		{name: "a tag hidden in an attribute", src: "<b title=\"</b><a href='https://evil.example'>\">a</b> b"},
		{name: "a tag in a tag", src: "<<b>script>a</<b>script> <scr<script>ipt>b</script>"},
		{name: "a tag split over blocks", src: "<a href=\"https://x.y\n\n\">a</a>"},
		{name: "a null in a tag name", src: "<scr\x00ipt>a</scr\x00ipt> <b\x00>c</b>"},
		{name: "an end in a script's text", src: "<script>\"</script>\"<b>a</b></script>"},
	}
	testGolden(t, "html_hostile_hidden", cases)
	for i := range cases {
		cases[i].tags = true
	}
	testGolden(t, "html_hostile_literal", cases)
}

func TestHTMLLinkAddresses(t *testing.T) {
	for _, tt := range []struct {
		href string
		want string // "" when it is not a link
	}{
		{href: "https://x.y", want: "https://x.y"},
		{href: "HTTPS://x.y", want: "HTTPS://x.y"},
		{href: "http://x.y:80/a?b#c", want: "http://x.y:80/a?b#c"},
		{href: "https://x.y/?a=1&amp;b=2", want: "https://x.y/?a=1&b=2"},
		{href: "https://x.y/?next=javascript:a", want: "https://x.y/?next=javascript:a"},
		{href: "mailto:a@x.y", want: "mailto:a@x.y"},
		{href: "a/b.md#c", want: "a/b.md#c"},
		{href: "./javascript:a", want: "./javascript:a"},
		{href: "#javascript:a", want: "#javascript:a"},
		{href: "https://x.y/\x1b[2J", want: "https://x.y/ [2J"},
		{href: "https://x.y/&#27;[2J", want: "https://x.y/ [2J"},
		{href: "https://x.y/\u009b2J", want: "https://x.y/ 2J"},
		{href: "https://x.y/\u202egnp", want: "https://x.y/ gnp"},
		{href: "https://x.y/&#x202e;gnp", want: "https://x.y/ gnp"},

		{href: ""},
		{href: " "},
		{href: "javascript:a"},
		{href: "JaVaScRiPt:a"},
		{href: " javascript:a"},
		{href: "java\tscript:a"},
		{href: "java\nscript:a"},
		{href: "java\x00script:a"},
		{href: "\x01javascript:a"},
		{href: "java&#10;script:a"},
		{href: "jav&#x09;ascript:a"},
		{href: "&#1;javascript:a"},
		{href: "&#106;avascript:a"},
		{href: "&#0000106avascript:a"},
		{href: "javascript&colon;a"},
		{href: "javascript&#58;a"},
		{href: "%6aavascript:a"},
		{href: "javascript://x.y/%0aa"},
		{href: "vbscript:a"},
		{href: "data:text/html,a"},
		{href: "DATA:text/html;base64,YQ=="},
		{href: "blob:https://x.y/a"},
		{href: "view-source:https://x.y"},
		{href: "file:///etc/passwd"},
		{href: "ftp://x.y"},
		{href: "ssh://x.y"},
		{href: "vscode://x.y"},
		{href: "C:/a"},
		{href: "//x.y/a"},
		{href: "https:x.y"},
		{href: "https:/x.y"},
		{href: "https:///x.y"},
		{href: "https:"},
		// Browsers read a backslash as a slash, and Windows reads two as
		// the start of a network path.
		{href: `\\x.y\a`},
		{href: `/\x.y/a`},
		{href: `https:\\x.y`},
		{href: `https://x.y\@z.y`},
		{href: "https://x y/"},
		{href: "https://[::1"},
		{href: "https://x.y/%zz"},
	} {
		t.Run(fmt.Sprintf("%q", tt.href), func(t *testing.T) {
			tag := `<a href="` + tt.href + `">a</a>`
			for _, src := range []string{
				"<p>" + tag + "</p>",
				"x " + tag,
				"<table><tr><td>x<td>" + tag + "</table>",
				"<ul><li>" + tag + "</ul>",
				"<h1>" + tag + "</h1>",
			} {
				if strings.Contains(tt.href, "\n") && !strings.HasPrefix(src, "<") {
					continue // it would be two lines of markdown
				}
				md, err := New(src)
				require.NoError(t, err)
				drawAll(t, md, 20)
				var got []string
				for y := range md.totalHeight {
					for x := range 20 {
						if link := md.LinkAt(x, y); link != nil {
							got = append(got, link.URL)
						}
					}
				}
				var want []string
				if tt.want != "" {
					want = []string{tt.want}
				}
				assert.Equal(t, want, got, "in %q", src)
				require.NoError(t, md.Close())
			}
		})
	}
}

func TestHTMLImageAddresses(t *testing.T) {
	for _, tt := range []struct {
		name string
		src  string
		want []string // the pictures that are opened
	}{
		{name: "https", src: `<img src="https://x.y/a.png">`, want: []string{"https://x.y/a.png"}},
		{name: "a path", src: `<img src="a.png">`, want: []string{"a.png"}},
		{name: "http", src: `<img src="http://x.y/a.png">`},
		{name: "data", src: `<img src="data:image/png;base64,AAAA">`},
		{name: "a local file", src: `<img src="file:///a.png">`},
		{name: "script", src: `<img src="javascript:a.png">`},
		{name: "no scheme", src: `<img src="//x.y/a.png">`},
		{name: "a network path", src: `<img src="\\x.y\a.png">`},
		{name: "a file that is not an image", src: `<img src="/etc/passwd">`},
		{name: "control characters", src: `<img src="a&#27;.png">`, want: []string{"a .png"}},
		{name: "the first of two", src: `<img src="a.png" src="b.png" SRC="c.png">`, want: []string{"a.png"}},
		{name: "other attributes", src: `<img srcset="a.png" lowsrc="b.png" data-src="c.png" longdesc="d.png">`},
		{name: "a source", src: `<picture><source srcset="a.png" src="b.png"></picture>`},
		{name: "other elements", src: `<video poster="a.png" src="b.png"></video><input type=image src="c.png"><embed src="d.png"><iframe src="e.png"></iframe><table background="f.png"><tr><td>g<td>h</table>`},
		{name: "style", src: `<p style="background:url(https://x.y/a.png)">a</p><style>p { background: url(b.png) }</style>`},
		{name: "svg", src: `<svg><image href="a.png"/><use href="b.png"/></svg>`},
		{name: "a comment", src: `<!-- <img src="a.png"> -->`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.ImagesConfig = ImagesConfig{
				Storage:     storagestub.NewInMemoryService(),
				Interrupter: term.NopInterrupter(),
				FS:          pictureFS{},
			}
			md, err := NewWithConfig(tt.src, cfg)
			require.NoError(t, err)
			var got []string
			for _, i := range md.imageBlocks {
				for _, it := range md.blocks[i].(*imageBlock).items {
					if it.img != nil {
						got = append(got, it.dest)
					}
				}
			}
			assert.Equal(t, tt.want, got)
			require.NoError(t, md.Close())
		})
	}
}

func TestHTMLSize(t *testing.T) {
	const n = 20_000
	repeat := strings.Repeat
	for _, tt := range []struct {
		name string
		src  string
	}{
		{name: "groups in groups", src: repeat("<div>a", n) + "end"},
		{name: "styles in styles", src: "x" + repeat("<b>a", n) + "end"},
		{name: "quotes in quotes", src: repeat("<blockquote>a", n) + "end"},
		{name: "lists in lists", src: repeat("<ul><li>a", n) + "end"},
		{name: "tables in tables", src: repeat("<table><tr><td>a<td>b", n) + "end"},
		{name: "headings in headings", src: repeat("<h1><b>a", n) + "end"},
		{name: "code in code", src: repeat("<pre>a", n) + "end"},
		{name: "links in links", src: "x" + repeat("<a href=b>a", n) + "end"},
		{name: "groups around markdown", src: repeat("<div>\n\na\n\n", n/10) + "end"},
		{name: "tags that close nothing", src: "<div>" + repeat("</p>", n) + "end"},
		{name: "tags closed out of order", src: "<div>" + repeat("<b><i></b>", n) + "end"},
		{name: "tags without an end", src: "<div>" + repeat("<a b=\"", n) + "end"},
		{name: "scripts without an end", src: "<div>" + repeat("<script>", n) + "end"},
		{name: "comments", src: "<div>" + repeat("<!-- a -->", n) + "end"},
		{name: "less-than signs", src: "<div>" + repeat("<", n) + "end"},
		{name: "references without an end", src: "<div>" + repeat("&#x0", n) + " end"},
		{name: "a long reference", src: "x &#x" + repeat("0", n) + "1b; end"},
		{name: "a long name", src: "x <" + repeat("a", n) + "> end"},
		{name: "a long attribute", src: "<p title=\"" + repeat("a", n) + "\">end"},
		{name: "many attributes", src: "<p " + repeat("title=a b=c ", n) + ">end"},
		{name: "line breaks", src: "x" + repeat("<br>", n) + "end"},
		{name: "rows", src: "<table>" + repeat("<tr><td>a<td>b", n) + "</table>end"},
		{name: "columns", src: "<table><tr>" + repeat("<td>a", n) + "</table>end"},
		{name: "as many columns as a table has", src: "<table><tr>" + repeat("<td>a", maxTableColumns) + "</table>end"},
		{name: "cells that span everything", src: "<table>" + repeat("<tr><td colspan=999999999 rowspan=999999999>a<td>b", n) + "</table>end"},
		{name: "numbers that do not fit", src: "<table><tr><td colspan=99999999999999999999 rowspan=-1>a<td>b</table><ol start=99999999999999999999><li>c</ol>end"},
		{name: "the last list numbers", src: "<ol start=999999999>" + repeat("<li>a", n) + "</ol>end"},
		{name: "a large image", src: "<img alt=a src=a.png width=999999999 height=999999999>end"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Now()
			cfg := DefaultConfig()
			cfg.LiteralTags = true
			md, err := NewWithConfig(tt.src, cfg)
			require.NoError(t, err)
			for _, width := range []int{1, 7, 80} {
				md.Resize(width, 24)
				md.Draw(term.NewStringWriter(width, 24))
			}
			assert.Less(t, md.totalHeight, 5*n+len(tt.src), "rows")
			md.SeekTo(md.MaxSeekOffset())
			w := term.NewStringWriter(80, 24)
			md.Draw(w)
			require.NoError(t, w.Flush())
			assert.Contains(t, w.String(), "end")
			assert.Less(t, time.Since(start), 30*time.Second)
			require.NoError(t, md.Close())
		})
	}
}

func TestHTMLDepthLimit(t *testing.T) {
	for _, tag := range []string{"<div>", "<b>", "<table><tr><td>", "<ul><li>", "<blockquote>"} {
		tree := newHTMLTree(false)
		tree.addHTML(strings.Repeat(tag, 1000) + "a")
		assert.LessOrEqual(t, len(tree.open), maxHTMLDepth, tag)
	}
}

func TestHTMLTableCellLimit(t *testing.T) {
	const wide = "<tr><td colspan=99>a<td>b"
	narrow := strings.Repeat("<tr><td>c", maxTableCells/100)
	for _, tt := range []struct {
		name  string
		src   string
		table bool
	}{
		{name: "within it", src: "<table>" + wide + "<tr><td>c</table>", table: true},
		{name: "the widest row is first", src: "<table>" + wide + narrow + "</table>"},
		{name: "the widest row is last", src: "<table>" + narrow + wide + "</table>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			md, err := New(tt.src)
			require.NoError(t, err)
			_, ok := md.blocks[0].(*tableBlock)
			assert.Equal(t, tt.table, ok)
			require.NoError(t, md.Close())
		})
	}
}

func TestHTMLKeepsText(t *testing.T) {
	names := []string{"esc", "path", "time", "Table", "input", "BR", "B"}
	for name := range htmlElements {
		names = append(names, name)
	}
	slices.Sort(names)
	attrs := []string{
		` href="https://x.y"`, ` href=javascript:x`, ` colspan=2`, ` rowspan=3`, ` colspan=999999999`,
		` rowspan=0`, ` align=right`, ` start=7`, ` src=a.png alt=pic`, ` width=1 height=2`,
		` class="language-go"`, ` hidden`, ` style="display:none"`, ` title='a>b'`,
	}
	marks := []string{
		"\n", "\n\n", " ", "*", "**", "`", "\n- ", "\n1. ", "\n> ", "\n# ", "\n\n    ", "&lt;b&gt;",
		"<!-- a -->", "\x1b[2J", "&#27;", "\u202e",
	}
	for seed := range uint64(500) {
		r := rand.New(rand.NewPCG(seed, 0))
		pick := func(from []string) string { return from[r.IntN(len(from))] }
		var b strings.Builder
		words := 0
		for range 3 + r.IntN(25) {
			switch k := r.IntN(10); {
			case k < 4:
				b.WriteString("<" + pick(names))
				for r.IntN(4) == 0 {
					b.WriteString(pick(attrs))
				}
				b.WriteString(">")
			case k < 6:
				b.WriteString("</" + pick(names) + ">")
			case k < 7:
				b.WriteString(pick(marks))
			default:
				fmt.Fprintf(&b, "w%dw", words)
				words++
			}
		}
		cfg := DefaultConfig()
		cfg.LiteralTags = seed%2 == 0
		if seed%3 == 0 {
			cfg.ImagesConfig = ImagesConfig{
				Storage:     storagestub.NewInMemoryService(),
				Interrupter: term.NopInterrupter(),
				FS:          pictureFS{},
			}
		}
		md, err := NewWithConfig(b.String(), cfg)
		require.NoError(t, err)
		const width = 300
		screen, _ := drawAll(t, md, width)
		var shown strings.Builder
		for _, cell := range screen.Cells() {
			shown.WriteRune(max(cell.Ch, ' '))
		}
		for i := range words {
			require.Contains(t, shown.String(), fmt.Sprintf("w%dw", i), "seed %d: %q", seed, b.String())
		}
		drawAll(t, md, 1+r.IntN(30))
		require.NoError(t, md.Close())
	}
}
