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
	"bufio"
	"bytes"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	goldhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	nethtml "golang.org/x/net/html"
)

// HTML in markdown comes from whoever wrote the document: a web page, a
// repository or a model that read either. It is parsed into the elements
// listed in htmlElements and drawn with the blocks markdown uses. It is
// never turned back into markdown, where its text could become markup.
//
// Of its attributes only those in htmlAttributes are read. Nothing can
// hide text, such as style or hidden, so what a reader sees is what the
// document says, and nothing can run.

// The limits below keep a small document from asking for a layout that
// is too deep or too large to compute. What is past a limit is still
// drawn, only with less structure.
const (
	// maxHTMLDepth bounds open elements, and so the recursion over them.
	maxHTMLDepth = 64
	// maxHTMLIndents bounds the open lists and quotes, which take columns
	// from the text inside them.
	maxHTMLIndents = 16
	// maxTableColumns and maxTableCells bound the grid of a table with
	// its spans filled in.
	maxTableColumns = 100
	maxTableCells   = 1 << 16
	// maxHTMLNumber bounds start, colspan and rowspan. It is the largest
	// number markdown allows for a list item.
	maxHTMLNumber = 999_999_999
)

type htmlKind uint8

const (
	htmlText     htmlKind = iota // text, in htmlNode.text
	htmlMarkdown                 // a block of markdown, in htmlNode.markdown
	htmlInline                   // styles the text in it
	htmlBreak
	htmlImage
	htmlMetadata // draws nothing and holds nothing
	htmlGroup    // stands apart from the text around it
	htmlParagraph
	htmlHeading
	htmlTitle // a group in bold: a summary, a caption or a term
	htmlQuote
	htmlList
	htmlItem
	htmlPre
	htmlRule
	htmlTable
	htmlRowGroup
	htmlRow
	htmlCell
)

type htmlElement struct {
	kind  htmlKind
	style inlineStyle
}

// htmlElements are the elements that are drawn. They are the ones GitHub
// keeps in markdown, without the ones that are more often placeholders
// when an agent writes them: time and var. Every other tag is unknown;
// see Config.LiteralTags.
var htmlElements = map[string]htmlElement{
	"a": {kind: htmlInline}, "abbr": {kind: htmlInline}, "bdi": {kind: htmlInline},
	"bdo": {kind: htmlInline}, "big": {kind: htmlInline}, "font": {kind: htmlInline},
	"ins": {kind: htmlInline}, "mark": {kind: htmlInline}, "picture": {kind: htmlInline},
	"q": {kind: htmlInline}, "rp": {kind: htmlInline}, "rt": {kind: htmlInline},
	"ruby": {kind: htmlInline}, "small": {kind: htmlInline}, "span": {kind: htmlInline},
	"sub": {kind: htmlInline}, "sup": {kind: htmlInline}, "u": {kind: htmlInline},

	"b": {htmlInline, styleBold}, "strong": {htmlInline, styleBold},
	"cite": {htmlInline, styleItalic}, "dfn": {htmlInline, styleItalic},
	"em": {htmlInline, styleItalic}, "i": {htmlInline, styleItalic},
	"code": {htmlInline, styleCode}, "kbd": {htmlInline, styleCode},
	"samp": {htmlInline, styleCode}, "tt": {htmlInline, styleCode},
	"del": {htmlInline, styleStrikethrough}, "s": {htmlInline, styleStrikethrough},
	"strike": {htmlInline, styleStrikethrough},

	"br": {kind: htmlBreak}, "img": {kind: htmlImage}, "hr": {kind: htmlRule},
	"col": {kind: htmlMetadata}, "colgroup": {kind: htmlMetadata},
	"source": {kind: htmlMetadata}, "wbr": {kind: htmlMetadata},

	"address": {kind: htmlGroup}, "article": {kind: htmlGroup}, "aside": {kind: htmlGroup},
	"center": {kind: htmlGroup}, "dd": {kind: htmlGroup}, "details": {kind: htmlGroup},
	"div": {kind: htmlGroup}, "dl": {kind: htmlGroup}, "figcaption": {kind: htmlGroup},
	"figure": {kind: htmlGroup}, "section": {kind: htmlGroup},

	"caption": {htmlTitle, styleBold}, "dt": {htmlTitle, styleBold},
	"summary": {htmlTitle, styleBold},

	"h1": {kind: htmlHeading}, "h2": {kind: htmlHeading}, "h3": {kind: htmlHeading},
	"h4": {kind: htmlHeading}, "h5": {kind: htmlHeading}, "h6": {kind: htmlHeading},

	"p": {kind: htmlParagraph}, "blockquote": {kind: htmlQuote}, "pre": {kind: htmlPre},
	"ol": {kind: htmlList}, "ul": {kind: htmlList}, "li": {kind: htmlItem},

	"table": {kind: htmlTable}, "tbody": {kind: htmlRowGroup}, "tfoot": {kind: htmlRowGroup},
	"thead": {kind: htmlRowGroup}, "tr": {kind: htmlRow}, "td": {kind: htmlCell},
	"th": {kind: htmlCell},
}

var htmlAttributes = map[string]bool{
	"align": true, "alt": true, "class": true, "colspan": true, "height": true,
	"href": true, "lang": true, "rowspan": true, "src": true, "start": true,
	"title": true, "width": true,
}

// lookupHTML returns the element a tag name names. Names in capitals are
// HTML too, but not mixed ones or a single capital, which are components
// and type parameters: Table, or the A of Box<A>.
func lookupHTML(name string) (string, htmlElement, bool) {
	if len(name) > 1 && name == strings.ToUpper(name) {
		name = strings.ToLower(name)
	}
	el, ok := htmlElements[name]
	return name, el, ok
}

// tagName returns the name in an HTML tag, with the slash that starts a
// closing one: "/p" for "</p>".
func tagName(raw string) string {
	name := strings.TrimPrefix(raw, "<")
	slash := ""
	if rest, ok := strings.CutPrefix(name, "/"); ok {
		name, slash = rest, "/"
	}
	if end := strings.IndexAny(name, " \t\r\n\f/>"); end >= 0 {
		name = name[:end]
	}
	return slash + name
}

// isScript reports whether name is an element whose content is a program
// or a style sheet rather than text.
func isScript(name string) bool {
	return strings.EqualFold(name, "script") || strings.EqualFold(name, "style")
}

// htmlBlockParser is goldmark's parser of HTML blocks for the elements
// that are drawn. Any other tag that starts a line is part of a
// paragraph, so the markdown after it is still markdown.
type htmlBlockParser struct {
	parser.BlockParser
}

func (p htmlBlockParser) Open(
	parent ast.Node, reader text.Reader, pc parser.Context,
) (ast.Node, parser.State) {
	line, _ := reader.PeekLine()
	tag := strings.TrimLeft(string(line), " ")
	name := strings.TrimPrefix(tagName(tag), "/")
	if _, _, ok := lookupHTML(name); !ok && !isScript(name) &&
		!strings.HasPrefix(tag, "<!--") {
		return nil, parser.NoChildren
	}
	return p.BlockParser.Open(parent, reader, pc)
}

// drawable returns s without what a terminal could act on. Control
// characters, which include the C1 ones that start escape sequences, are
// blanks, and so are bidirectional overrides, which make text read as
// something else. None are dropped: that could join the backticks around
// one into the end of a code block. Bytes that are not UTF-8 are replaced,
// and line endings are all newlines.
func drawable(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return r == '\r' || isTerminalControl(r) || isBidiOverride(r)
	}) {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\r':
			return '\n'
		case isTerminalControl(r), isBidiOverride(r):
			return ' '
		}
		return r
	}, s)
}

func isTerminalControl(r rune) bool {
	return unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r'
}

func isBidiOverride(r rune) bool {
	return r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}

// resolveText returns markdown text with its backslash escapes and
// character references resolved. An escaped reference, such as \&amp;,
// stays literal.
func resolveText(raw []byte) string {
	if !bytes.ContainsAny(raw, `&\`) {
		return string(raw)
	}
	var b bytes.Buffer
	w := bufio.NewWriterSize(&b, len(raw))
	goldhtml.DefaultWriter.Write(w, raw)
	_ = w.Flush()
	return drawable(html.UnescapeString(b.String()))
}

// safeURL returns ref when it is a web address, a mail address, a path or
// a fragment, and "" for anything else, such as a script, inline data or a
// local file. Hosts decide what a click does; this keeps the others from
// ever reaching them. ref is an attribute, so it is already drawable.
func safeURL(ref string) string {
	ref = strings.TrimSpace(ref)
	u, err := url.Parse(ref)
	// Browsers read a backslash as a slash, so \\x.y is an address with a
	// host, and on Windows it is a network path.
	if err != nil || strings.Contains(ref, `\`) {
		return ""
	}
	switch u.Scheme {
	case "http", "https":
		if u.Host == "" {
			return ""
		}
	case "mailto":
	case "":
		if u.Host != "" {
			return ""
		}
	default:
		return ""
	}
	return ref
}

type htmlNode struct {
	kind     htmlKind
	style    inlineStyle
	name     string
	attrs    map[string]string
	children []*htmlNode
	text     span
	markdown ast.Node
}

// number returns the attribute as a whole number from 1 to limit, or zero
// when it is not one.
func (n *htmlNode) number(attr string, limit int) int {
	v, err := strconv.Atoi(strings.TrimSpace(n.attrs[attr]))
	if err != nil || v < 1 {
		return 0
	}
	return min(v, limit)
}

// containsHTML reports whether a node of one of kinds is among nodes or
// inside them.
func containsHTML(nodes []*htmlNode, kinds ...htmlKind) bool {
	for _, n := range nodes {
		for _, kind := range kinds {
			if n.kind == kind {
				return true
			}
		}
		if containsHTML(n.children, kinds...) {
			return true
		}
	}
	return false
}

// htmlTree builds a tree out of tags, text and markdown in document
// order. Like a browser it takes tags in any order: a tag that cannot be
// where it is closes what it has to, or is ignored, and elements left open
// end with the tree. It never drops text.
type htmlTree struct {
	root *htmlNode
	open []*htmlNode // root first
	// base is the index in open that tags do not reach past: the paragraph
	// of markdown they are in, or root.
	base    int
	literal bool // Config.LiteralTags
}

func newHTMLTree(literal bool) *htmlTree {
	root := &htmlNode{kind: htmlGroup}
	return &htmlTree{root: root, open: []*htmlNode{root}, literal: literal}
}

func (t *htmlTree) add(n *htmlNode) {
	top := t.open[len(t.open)-1]
	top.children = append(top.children, n)
}

func (t *htmlTree) push(n *htmlNode) {
	t.add(n)
	if len(t.open) >= maxHTMLDepth {
		return
	}
	if n.kind == htmlList || n.kind == htmlQuote {
		indents := 0
		for _, o := range t.open {
			if o.kind == htmlList || o.kind == htmlQuote {
				indents++
			}
		}
		if indents >= maxHTMLIndents {
			return
		}
	}
	t.open = append(t.open, n)
}

func (t *htmlTree) addText(sp span) {
	if sp.text != "" || sp.lineBreak {
		t.add(&htmlNode{kind: htmlText, text: sp})
	}
}

// addParagraph adds a paragraph of markdown that has tags in it. Elements
// opened in it end with it, but it may close ones opened before it.
func (t *htmlTree) addParagraph(run textRun) {
	outer, depth := t.base, len(t.open)
	p := &htmlNode{kind: htmlParagraph, name: "p"}
	t.add(p)
	t.open, t.base = append(t.open, p), depth
	var unmatched []string
	for _, sp := range run {
		if !sp.tag {
			t.addText(sp)
		} else if name, ok := t.addTag(sp, nil); !ok {
			unmatched = append(unmatched, name)
		}
	}
	t.open, t.base = t.open[:depth], outer
	for _, name := range unmatched {
		t.end(name)
	}
}

// addTag adds the tag that sp holds the source of. attrs are its
// attributes when they have been parsed. It returns false and the name of
// a closing tag that closed nothing.
func (t *htmlTree) addTag(sp span, attrs []nethtml.Attribute) (name string, ok bool) {
	raw := sp.text
	name, closing := strings.CutPrefix(tagName(raw), "/")
	name, el, known := lookupHTML(name)
	if name == "source" {
		known = t.open[len(t.open)-1].name == "picture"
	}
	switch {
	case strings.HasPrefix(raw, "<!--"):
		return "", true
	case !known:
		if t.literal {
			sp.text, sp.tag = drawable(raw), false
			t.addText(sp)
		}
		return "", true
	case closing:
		return name, t.end(name)
	}
	selfClosing := strings.HasSuffix(raw, "/>")
	if attrs == nil && strings.ContainsAny(raw, " \t\r\n\f/") {
		z := nethtml.NewTokenizer(strings.NewReader(raw))
		z.Next()
		attrs = z.Token().Attr
	}
	n := &htmlNode{kind: el.kind, style: el.style, name: name}
	for _, attr := range attrs {
		if _, seen := n.attrs[attr.Key]; seen || !htmlAttributes[attr.Key] {
			continue
		}
		if n.attrs == nil {
			n.attrs = make(map[string]string)
		}
		n.attrs[attr.Key] = drawable(attr.Val)
	}
	t.start(n, selfClosing)
	return "", true
}

// find returns the index in open of the innermost element that match
// accepts, looking no further out than one that stop accepts. It returns
// zero when there is none.
func (t *htmlTree) find(match, stop func(*htmlNode) bool) int {
	for i := len(t.open) - 1; i > t.base; i-- {
		if match(t.open[i]) {
			return i
		}
		if stop != nil && stop(t.open[i]) {
			break
		}
	}
	return 0
}

func (t *htmlTree) start(n *htmlNode, selfClosing bool) {
	kind := func(kinds ...htmlKind) func(*htmlNode) bool {
		return func(o *htmlNode) bool {
			for _, k := range kinds {
				if o.kind == k {
					return true
				}
			}
			return false
		}
	}
	closeOpen := func(match, stop func(*htmlNode) bool) {
		if i := t.find(match, stop); i > 0 {
			t.open = t.open[:i]
		}
	}
	notInline := func(o *htmlNode) bool { return o.kind != htmlInline }

	switch n.kind {
	case htmlInline:
		if n.name == "a" {
			closeOpen(func(o *htmlNode) bool { return o.name == "a" }, notInline)
		}
	case htmlBreak, htmlImage, htmlMetadata:
		t.add(n)
		return
	case htmlRowGroup, htmlRow, htmlCell:
		table := t.find(kind(htmlTable), nil)
		if table == 0 {
			return
		}
		// Row groups hold rows and rows hold cells, so close up to the
		// innermost one of those in the table.
		parent := table
		for i := table + 1; i < len(t.open); i++ {
			if k := t.open[i].kind; k == htmlRowGroup && n.kind != htmlRowGroup ||
				k == htmlRow && n.kind == htmlCell {
				parent = i
			}
		}
		t.open = t.open[:parent+1]
		if n.kind == htmlCell && t.open[parent].kind != htmlRow {
			t.push(&htmlNode{kind: htmlRow, name: "tr"})
		}
	case htmlItem:
		closeOpen(kind(htmlItem), kind(htmlList, htmlTable))
		if t.find(kind(htmlList), kind(htmlTable)) == 0 {
			t.push(&htmlNode{kind: htmlList, name: "ul"})
		}
	default:
		closeOpen(kind(htmlParagraph), notInline)
		switch n.name {
		case "dt", "dd":
			closeOpen(func(o *htmlNode) bool { return o.name == "dt" || o.name == "dd" },
				func(o *htmlNode) bool { return o.name == "dl" || o.kind == htmlTable })
		case "caption":
			if table := t.find(kind(htmlTable), nil); table > 0 {
				t.open = t.open[:table+1]
			}
		}
	}
	if selfClosing || n.kind == htmlRule {
		t.add(n)
		return
	}
	t.push(n)
}

// end closes the innermost open element called name, with everything in
// it. It returns false when name is not open or is out of the tag's reach:
// a table ends only with its own tag, a list item's tag does not leave its
// list, and tags that style text do not leave a block.
func (t *htmlTree) end(name string) bool {
	el := htmlElements[name]
	i := t.find(func(o *htmlNode) bool {
		return o.name == name || o.kind == htmlHeading && el.kind == htmlHeading
	}, func(o *htmlNode) bool {
		switch el.kind {
		case htmlInline:
			return o.kind != htmlInline
		case htmlItem:
			return o.kind == htmlList || o.kind == htmlTable
		case htmlTable:
			return false
		}
		return o.kind == htmlTable ||
			o.kind == htmlCell && el.kind != htmlRow && el.kind != htmlRowGroup
	})
	if i == 0 {
		return false
	}
	t.open = t.open[:i]
	return true
}

// addHTML adds a block of HTML.
func (t *htmlTree) addHTML(raw string) {
	z := nethtml.NewTokenizer(strings.NewReader(raw))
	for {
		kind := z.Next()
		src := string(z.Raw())
		switch kind {
		case nethtml.ErrorToken:
			// The start of a tag that never ends.
			t.addText(span{text: drawable(src)})
			return
		case nethtml.TextToken:
			t.addText(span{text: drawable(z.Token().Data)})
		case nethtml.CommentToken, nethtml.DoctypeToken:
			// One without an end would hide the rest of the block.
			comment := strings.HasPrefix(src, "<!--")
			ended := strings.HasSuffix(src, ">")
			if comment {
				ended = strings.HasSuffix(src, "-->") || strings.HasSuffix(src, "--!>")
			}
			if !ended || !comment && t.literal {
				t.addText(span{text: drawable(src)})
			}
		case nethtml.StartTagToken, nethtml.SelfClosingTagToken:
			if isScript(tagName(src)) {
				t.addScript(z, src)
				continue
			}
			attrs := z.Token().Attr
			// The tokenizer reads the content of elements such as title
			// as text, which here would keep the tags after a
			// placeholder of that name from being read.
			z.NextIsNotRawText()
			t.addTag(span{text: src}, attrs)
		case nethtml.EndTagToken:
			t.addTag(span{text: src}, nil)
		}
	}
}

// addScript adds the script or style sheet that starts with the tag src as
// code when tags are literal, and drops it when they are not. One without
// an end is always added, since it holds the rest of the block.
func (t *htmlTree) addScript(z *nethtml.Tokenizer, src string) {
	var b strings.Builder
	b.WriteString(src)
	ended := false
	for !ended {
		kind := z.Next()
		b.Write(z.Raw())
		if kind == nethtml.ErrorToken {
			break
		}
		ended = kind == nethtml.EndTagToken
	}
	if ended && !t.literal {
		return
	}
	t.add(&htmlNode{kind: htmlPre, name: "pre", children: []*htmlNode{
		{kind: htmlText, text: span{text: drawable(b.String())}},
	}})
}

// htmlContext is what the elements around a piece of text give it.
type htmlContext struct {
	style  inlineStyle
	url    string
	raised bool
}

func (c htmlContext) enter(n *htmlNode) htmlContext {
	c.style |= n.style
	switch n.name {
	case "a":
		if ref := safeURL(n.attrs["href"]); ref != "" {
			c.url = ref
			c.style |= styleLink
		}
	case "sup":
		c.raised = true
	case "th":
		c.style |= styleBold
	}
	return c
}

func (c htmlContext) apply(sp span) span {
	sp.style |= c.style
	if sp.url == "" {
		sp.url = c.url
	}
	if c.raised {
		sp.text = raise(sp.text)
	}
	return sp
}

var superscripts = map[rune]rune{
	'0': '⁰', '1': '¹', '2': '²', '3': '³', '4': '⁴', '5': '⁵', '6': '⁶', '7': '⁷',
	'8': '⁸', '9': '⁹', '+': '⁺', '-': '⁻', '−': '⁻', '=': '⁼', '(': '⁽', ')': '⁾',
	'i': 'ⁱ', 'n': 'ⁿ', 'x': 'ˣ', 'y': 'ʸ',
}

// raise returns text in superscript characters, so that 10<sup>9</sup>
// does not read as 109. Text that has none for some of it is unchanged.
func raise(text string) string {
	if strings.ContainsFunc(text, func(r rune) bool { return superscripts[r] == 0 }) {
		return text
	}
	return strings.Map(func(r rune) rune { return superscripts[r] }, text)
}

// lineBuilder builds a run out of HTML text, in which any amount of blank
// space is one blank and only elements break lines.
type lineBuilder struct {
	run textRun
	// apart puts what comes next on a line of its own, unless marker is
	// set: then it goes after the marker of the list item it is in.
	apart, marker bool
}

func (b *lineBuilder) atLineStart() bool {
	return len(b.run) == 0 || b.run[len(b.run)-1].lineBreak
}

func (b *lineBuilder) trimBlank() {
	if b.atLineStart() {
		return
	}
	last := &b.run[len(b.run)-1]
	if last.text = strings.TrimSuffix(last.text, " "); last.text == "" {
		b.run = b.run[:len(b.run)-1]
	}
}

func (b *lineBuilder) add(sp span) {
	if sp.lineBreak {
		b.lineBreak()
		return
	}
	sp.text = collapseBlanks(sp.text)
	if strings.TrimSpace(sp.text) != "" {
		if b.apart && !b.marker && !b.atLineStart() {
			b.lineBreak()
		}
		b.apart, b.marker = false, false
	}
	if b.atLineStart() || strings.HasSuffix(b.run[len(b.run)-1].text, " ") {
		sp.text = strings.TrimPrefix(sp.text, " ")
	}
	if sp.text != "" {
		b.run = append(b.run, sp)
	}
}

func (b *lineBuilder) lineBreak() {
	b.trimBlank()
	b.run = append(b.run, span{lineBreak: true})
}

// finish returns the run without blank lines around it, nil when it shows
// nothing, and starts a new one.
func (b *lineBuilder) finish() textRun {
	run := b.run
	*b = lineBuilder{}
	for len(run) > 0 && run[0].lineBreak {
		run = run[1:]
	}
	for len(run) > 0 {
		last := &run[len(run)-1]
		if last.text = strings.TrimRight(last.text, " "); last.text != "" {
			return run
		}
		run = run[:len(run)-1]
	}
	return nil
}

func collapseBlanks(s string) string {
	if !strings.ContainsFunc(s, unicode.IsSpace) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	blank := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			blank = true
			continue
		}
		if blank {
			b.WriteByte(' ')
			blank = false
		}
		b.WriteRune(r)
	}
	if blank {
		b.WriteByte(' ')
	}
	return b.String()
}

// flatten adds nodes to b for places that hold a single run, such as a
// table cell: what would be a block takes lines of its own. nodes must not
// hold markdown blocks.
func (w *blockWalker) flatten(b *lineBuilder, nodes []*htmlNode, ctx htmlContext) {
	for _, n := range nodes {
		inner := ctx.enter(n)
		switch n.kind {
		case htmlText:
			b.add(ctx.apply(n.text))
		case htmlInline:
			w.flatten(b, n.content(), inner)
		case htmlBreak:
			b.lineBreak()
		case htmlImage:
			b.add(ctx.apply(w.imageLabel(n)))
		case htmlMetadata:
		case htmlCell:
			b.add(span{text: " "})
			w.flatten(b, n.children, inner)
			b.add(span{text: " "})
		case htmlPre:
			for line := range strings.Lines(preText(n.children)) {
				b.apart = true
				b.add(ctx.apply(span{text: line, style: styleCode}))
			}
			b.apart = true
		case htmlList:
			number := n.firstNumber()
			for _, child := range n.children {
				if child.kind != htmlItem {
					w.flatten(b, []*htmlNode{child}, inner)
					continue
				}
				marker := string(w.cfg.ListBullet)
				if n.name == "ol" {
					marker = strconv.Itoa(number) + "."
				}
				number++
				b.apart = true
				b.add(span{text: marker + " "})
				b.marker = true
				w.flatten(b, child.children, inner)
				b.apart, b.marker = true, false
			}
		default:
			b.apart = true
			w.flatten(b, n.children, inner)
			b.apart = true
		}
	}
}

// preText returns the text in nodes with its blank space as it is.
func preText(nodes []*htmlNode) string {
	var b strings.Builder
	var add func(nodes []*htmlNode)
	add = func(nodes []*htmlNode) {
		for _, n := range nodes {
			switch n.kind {
			case htmlText:
				b.WriteString(n.text.text)
				if n.text.lineBreak {
					b.WriteByte('\n')
				}
			case htmlBreak:
				b.WriteByte('\n')
			case htmlImage:
				b.WriteString(n.attrs["alt"])
			case htmlInline:
				add(n.children)
			default:
				newline := func() {
					if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") {
						b.WriteByte('\n')
					}
				}
				newline()
				add(n.children)
				newline()
			}
		}
	}
	add(nodes)
	return b.String()
}

// imageLabel is the text shown in place of an image, as for one of
// markdown: a link to it when images are supported.
func (w *blockWalker) imageLabel(n *htmlNode) span {
	src := safeURL(n.attrs["src"])
	label := strings.TrimSpace(collapseBlanks(n.attrs["alt"]))
	if label == "" {
		label = src
	}
	if label == "" {
		label = "image"
	}
	if !w.imagesSupported || src == "" {
		return span{text: label}
	}
	return span{text: label, style: styleLink, url: src}
}

// htmlFlow lays nodes out as blocks. Text and elements that style it
// gather in line, which becomes a paragraph where a block starts or ends.
type htmlFlow struct {
	w *blockWalker
	// topLevel is whether the blocks go directly in the document, the only
	// place where the component loads images.
	topLevel bool
	blocks   []block

	line lineBuilder
	// images are the ones in line. They are shown rather than labelled
	// when there is nothing else in it, which mixed tells.
	images       []imageItem
	mixed        bool
	gap, newline bool // before the next image
}

// layout returns the blocks of nodes inside the block being laid out.
func (w *blockWalker) layout(nodes []*htmlNode, ctx htmlContext) []block {
	f := htmlFlow{w: w}
	f.add(nodes, ctx)
	f.endLine()
	if len(f.blocks) > 0 {
		if h, ok := f.blocks[0].(*headerBlock); ok {
			// It shares its row with the item's marker, or starts the quote.
			h.above = 0
		}
	}
	return f.blocks
}

func (f *htmlFlow) addBlock(blk block) {
	f.endLine()
	if blk != nil {
		f.blocks = append(f.blocks, blk)
	}
}

func (f *htmlFlow) endLine() {
	line, images, mixed := f.line.finish(), f.images, f.mixed
	f.images, f.mixed, f.gap, f.newline = nil, false, false, false
	switch {
	case len(images) > 0 && !mixed && f.topLevel:
		f.blocks = append(f.blocks, newImageBlock(f.w.openImages(images), f.w.cfg))
	case line != nil:
		f.blocks = append(f.blocks, newParagraphBlock(line, f.w.cfg))
	}
}

func (f *htmlFlow) add(nodes []*htmlNode, ctx htmlContext) {
	for _, n := range nodes {
		inner := ctx.enter(n)
		switch n.kind {
		case htmlText:
			if strings.TrimSpace(n.text.text) != "" {
				f.mixed = true
			}
			f.gap = f.gap || n.text.text != ""
			f.line.add(ctx.apply(n.text))
		case htmlMarkdown:
			f.addBlock(f.w.parseBlock(n.markdown, f.topLevel))
		case htmlInline:
			f.add(n.content(), inner)
		case htmlBreak:
			f.newline = true
			f.line.lineBreak()
		case htmlImage:
			f.addImage(n, ctx)
		case htmlMetadata:
		case htmlHeading:
			f.addHeading(n, inner)
		case htmlQuote:
			if blocks := f.w.quoted().layout(n.children, inner); len(blocks) > 0 {
				f.addBlock(newBlockquoteBlock(blocks, f.w.cfg))
			}
		case htmlList:
			f.addList(n, inner)
		case htmlPre:
			f.addPre(n)
		case htmlRule:
			f.addBlock(newHorizontalRuleBlock(f.w.cfg))
		case htmlTable:
			f.addTable(n, inner)
		default:
			f.endLine()
			f.add(n.children, inner)
			f.endLine()
		}
	}
}

func (f *htmlFlow) addImage(n *htmlNode, ctx htmlContext) {
	label := ctx.apply(f.w.imageLabel(n))
	f.line.add(label)
	src := safeURL(n.attrs["src"])
	if !f.w.imagesSupported || src == "" {
		f.mixed = true
		return
	}
	f.images = append(f.images, imageItem{
		alt:     label.text,
		dest:    src,
		url:     label.url,
		caption: strings.TrimSpace(collapseBlanks(n.attrs["title"])),
		size:    n.imageSize(),
		gap:     f.gap && len(f.images) > 0,
		newline: f.newline && len(f.images) > 0,
	})
	f.gap, f.newline = false, false
}

func (n *htmlNode) imageSize() imageSize {
	size := imageSize{width: n.pixels("width"), height: n.pixels("height")}
	size.stretch = size.width > 0 && size.height > 0
	return size
}

// pixels returns a side of an image in CSS pixels, or zero to leave it to
// the picture, as for a percentage.
func (n *htmlNode) pixels(attr string) int {
	v, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(n.attrs[attr]), "px"))
	if err != nil || v < 1 || v > maxImageCells*githubLineHeight {
		return 0
	}
	return v
}

func (f *htmlFlow) addHeading(n *htmlNode, ctx htmlContext) {
	f.endLine()
	// A logo is often in a heading. One that cannot be a line of text is
	// laid out as what it holds.
	if containsHTML(n.children, htmlImage, htmlMarkdown, htmlPre, htmlTable, htmlList, htmlQuote) {
		ctx.style |= styleBold
		f.add(n.children, ctx)
		f.endLine()
		return
	}
	var b lineBuilder
	f.w.flatten(&b, n.children, ctx)
	if run := b.finish(); run != nil {
		f.addBlock(newHeaderBlock(int(n.name[1]-'0'), run, f.w.cfg))
	}
}

func (f *htmlFlow) addList(n *htmlNode, ctx htmlContext) {
	var items []listItem
	loose := false
	for i := 0; i < len(n.children); i++ {
		if child := n.children[i]; child.kind == htmlItem {
			items = append(items, listItem{blocks: f.w.layout(child.children, ctx)})
			for _, c := range child.children {
				loose = loose || c.kind == htmlParagraph || c.isParagraph()
			}
			continue
		}
		// What is between items goes with the one before it.
		first := i
		for i+1 < len(n.children) && n.children[i+1].kind != htmlItem {
			i++
		}
		blocks := f.w.layout(n.children[first:i+1], ctx)
		switch {
		case len(blocks) == 0:
		case len(items) == 0:
			items = append(items, listItem{blocks: blocks})
		default:
			last := &items[len(items)-1]
			last.blocks = append(last.blocks, blocks...)
		}
	}
	f.endLine()
	if len(items) == 0 {
		return
	}
	list := newListBlock(n.name == "ol", n.firstNumber(), items, f.w.cfg)
	list.loose = loose
	f.addBlock(list)
}

// firstNumber returns the number of the first item of a list.
func (n *htmlNode) firstNumber() int {
	if strings.TrimSpace(n.attrs["start"]) == "0" {
		return 0
	}
	return max(n.number("start", maxHTMLNumber), 1)
}

func (n *htmlNode) isParagraph() bool {
	return n.kind == htmlMarkdown && n.markdown.Kind() == ast.KindParagraph
}

// content returns what an inline element shows.
func (n *htmlNode) content() []*htmlNode {
	if n.name != "q" {
		return n.children
	}
	mark := func(s string) []*htmlNode {
		return []*htmlNode{{kind: htmlText, text: span{text: s}}}
	}
	return slices.Concat(mark("“"), n.children, mark("”"))
}

func (f *htmlFlow) addPre(n *htmlNode) {
	lang := n.attrs["lang"]
	for _, child := range n.children {
		if child.name != "code" {
			continue
		}
		for _, class := range strings.Fields(child.attrs["class"]) {
			if name, ok := strings.CutPrefix(class, "language-"); ok {
				lang = name
			}
		}
	}
	if strings.ContainsFunc(lang, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("+-_#", r)
	}) {
		lang = ""
	}
	addCode := func(nodes []*htmlNode) {
		code := strings.TrimPrefix(preText(nodes), "\n")
		if strings.TrimSpace(code) != "" {
			f.addBlock(newCodeBlock(lang, strings.TrimSuffix(code, "\n")+"\n", f.w.cfg))
		}
	}
	// A blank line ends a block of HTML, so what follows it in an element
	// is markdown even in a pre that is not at the start of its block.
	first := 0
	for i, child := range n.children {
		if containsHTML([]*htmlNode{child}, htmlMarkdown) {
			addCode(n.children[first:i])
			f.endLine()
			f.add([]*htmlNode{child}, htmlContext{})
			f.endLine()
			first = i + 1
		}
	}
	addCode(n.children[first:])
}

type htmlTableRow struct {
	cells []*htmlNode
	head  bool
}

func (f *htmlFlow) addTable(n *htmlNode, ctx htmlContext) {
	f.endLine()
	var rows []htmlTableRow
	cells := 0
	var collect func(nodes []*htmlNode, head bool)
	collect = func(nodes []*htmlNode, head bool) {
		for _, c := range nodes {
			switch c.kind {
			case htmlRowGroup:
				collect(c.children, c.name == "thead")
			case htmlRow:
				row := htmlTableRow{head: true}
				for _, cell := range c.children {
					if cell.kind != htmlCell {
						f.add([]*htmlNode{cell}, ctx)
						continue
					}
					row.cells = append(row.cells, cell)
					row.head = row.head && (head || cell.name == "th")
				}
				if len(row.cells) > 0 {
					rows = append(rows, row)
					cells += len(row.cells)
				}
			default:
				// A caption, or content that is not in a cell. It goes
				// before the table.
				f.add([]*htmlNode{c}, ctx)
			}
		}
	}
	collect(n.children, false)
	f.endLine()

	if cells > 1 && !containsHTML(n.children, htmlMarkdown, htmlPre, htmlQuote, htmlTable) {
		if table, ok := f.w.tableOf(rows, ctx); ok {
			if table != nil {
				f.addBlock(table)
			}
			return
		}
	}
	// The table is there for layout, or its cells hold more than a grid can
	// show, so they follow each other.
	for _, row := range rows {
		for _, cell := range row.cells {
			f.add(cell.children, ctx.enter(cell))
			f.endLine()
		}
	}
}

// tableOf returns the grid of rows, nil when it shows nothing. It returns
// false when the grid would be too large.
func (w *blockWalker) tableOf(rows []htmlTableRow, ctx htmlContext) (*tableBlock, bool) {
	var (
		grid       [][]textRun
		alignments []tableAlignment
		used       []bool // columns that a cell starts in
		spanned    []int  // rows a cell above still takes in each column
		text       bool
	)
	for _, row := range rows {
		var line []textRun
		skip := func() {
			for len(line) < len(spanned) && spanned[len(line)] > 0 {
				spanned[len(line)]--
				line = append(line, nil)
			}
		}
		for _, cell := range row.cells {
			skip()
			col := len(line)
			if col >= maxTableColumns {
				return nil, false
			}
			var b lineBuilder
			w.flatten(&b, cell.children, ctx.enter(cell))
			run := b.finish()
			text = text || run != nil
			width := min(max(cell.number("colspan", maxTableColumns), 1), maxTableColumns-col)
			for len(used) < col+width {
				used = append(used, false)
				spanned = append(spanned, 0)
				alignments = append(alignments, alignLeft)
			}
			if !used[col] {
				used[col] = true
				alignments[col] = cell.alignment()
			}
			line = append(line, run)
			line = append(line, make([]textRun, width-1)...)
			if height := cell.number("rowspan", len(rows)); height > 1 {
				for i := col; i < col+width; i++ {
					spanned[i] = height - 1
				}
			}
		}
		for len(line) < len(spanned) {
			spanned[len(line)] = max(spanned[len(line)]-1, 0)
			line = append(line, nil)
		}
		grid = append(grid, line)
		if len(grid)*len(used) > maxTableCells {
			return nil, false
		}
	}
	if !text {
		return nil, true
	}
	// A cell may span columns that no row has a cell in, as colspan=100
	// does to mean the whole row.
	keep := func(col int) bool { return used[col] }
	for i, line := range grid {
		// Rows need not have the same length.
		line = append(line, make([]textRun, len(used)-len(line))...)
		grid[i] = keepColumns(line, keep)
	}
	table := newTableBlock(grid[0], grid[1:], keepColumns(alignments, keep), w.cfg)
	table.headless = !rows[0].head
	return table, true
}

func keepColumns[T any](row []T, keep func(col int) bool) []T {
	kept := row[:0]
	for i, cell := range row {
		if keep(i) {
			kept = append(kept, cell)
		}
	}
	return kept
}

func (n *htmlNode) alignment() tableAlignment {
	switch strings.ToLower(strings.TrimSpace(n.attrs["align"])) {
	case "center":
		return alignCenter
	case "right":
		return alignRight
	}
	return alignLeft
}
