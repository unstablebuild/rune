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
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// parse parses markdown content and returns a slice of block elements.
// Paragraphs made only of images become image blocks when
// imagesSupported, showing the pictures imgs opens.
func parse(content string, cfg *Config, imgs images, imagesSupported bool) ([]block, error) {
	blockParsers := parser.DefaultBlockParsers()
	if cfg.LiteralTags {
		// A block of HTML hides the text in it and any placeholder that
		// starts a line. Without its parser it is a paragraph with tags.
		blockParsers = slices.DeleteFunc(blockParsers, func(p util.PrioritizedValue) bool {
			return p.Value == parser.NewHTMLBlockParser()
		})
	}
	md := goldmark.New(
		goldmark.WithParser(parser.NewParser(
			parser.WithBlockParsers(blockParsers...),
			parser.WithInlineParsers(parser.DefaultInlineParsers()...),
			parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
		)),
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(parser.WithInlineParsers(
			util.Prioritized(imageAttributesParser{}, 100))),
	)
	source := []byte(content)
	doc := md.Parser().Parse(text.NewReader(source))

	walker := &blockWalker{
		source: source, cfg: cfg, images: imgs, imagesSupported: imagesSupported,
	}
	return walker.parseBlocks(doc), nil
}

// imageAttributesParser parses an attribute block written right after an
// image, as in ![alt](dest){cols=16 rows=8}, into the image's attributes
// so that it is never drawn as text. Reading the whole block here also
// keeps the underscores of maintain_aspect_ratio from starting emphasis.
type imageAttributesParser struct{}

func (imageAttributesParser) Trigger() []byte {
	return []byte{'{'}
}

func (imageAttributesParser) Parse(
	parent ast.Node, block text.Reader, _ parser.Context,
) ast.Node {
	// Pending text is appended before an inline parser runs, so the image
	// is the last child only when the block follows it immediately.
	img, ok := parent.LastChild().(*ast.Image)
	if !ok {
		return nil
	}
	attrs, ok := parser.ParseAttributes(block)
	if !ok {
		return nil
	}
	for _, attr := range attrs {
		img.SetAttribute(attr.Name, attr.Value)
	}
	// The node an inline parser returns is appended to parent, so the
	// image takes the attribute block's place by being returned.
	parent.RemoveChild(parent, img)
	return img
}

type blockWalker struct {
	source          []byte
	cfg             *Config
	images          images
	imagesSupported bool
}

// parseBlocks returns the blocks directly inside parent in document
// order, leaving out the kinds that are not drawn, such as HTML.
func (w *blockWalker) parseBlocks(parent ast.Node) []block {
	var blocks []block
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		if blk := w.parseBlock(child); blk != nil {
			blocks = append(blocks, blk)
		}
	}
	return blocks
}

func (w *blockWalker) parseBlock(n ast.Node) block {
	topLevel := n.Parent().Kind() == ast.KindDocument

	switch node := n.(type) {
	case *ast.Heading:
		h := newHeaderBlock(node.Level, w.parseInlineContent(node), w.cfg)
		if !topLevel && node.PreviousSibling() == nil {
			// It shares its row with the item's marker, or starts the quote.
			h.above = 0
		}
		return h

	case *ast.Paragraph:
		// The component only loads the images of top-level blocks, so
		// elsewhere an image is a link to it.
		if w.imagesSupported && topLevel {
			if items, ok := w.imageItems(node); ok {
				return newImageBlock(items, w.cfg)
			}
		}
		return w.parseParagraph(node)

	case *ast.TextBlock:
		return w.parseParagraph(node)

	case *ast.FencedCodeBlock:
		var lang string
		if node.Info != nil {
			lang = string(node.Info.Segment.Value(w.source))
		}
		return newCodeBlock(lang, w.extractCodeContent(node), w.cfg)

	case *ast.CodeBlock:
		return newCodeBlock("", w.extractCodeContent(node), w.cfg)

	case *ast.List:
		return w.parseList(node)

	case *ast.Blockquote:
		inner := *w
		inner.cfg = quotedConfig(w.cfg)
		return newBlockquoteBlock(inner.parseBlocks(node), w.cfg)

	case *ast.ThematicBreak:
		return newHorizontalRuleBlock(w.cfg)

	case *extast.Table:
		return w.parseTable(node)
	}
	return nil
}

func (w *blockWalker) parseInlineContent(n ast.Node) textRun {
	var run textRun
	w.walkInline(n, styleNone, &run)
	return run
}

func (w *blockWalker) parseParagraph(n ast.Node) block {
	content := w.parseInlineContent(n)
	if w.cfg.LiteralTags && strings.TrimSpace(content.String()) == "" {
		// It held only hidden tags, such as a </details> on its own line.
		return nil
	}
	return newParagraphBlock(content, w.cfg)
}

func (w *blockWalker) walkInline(n ast.Node, style inlineStyle, run *textRun) {
	key := styleNone // styleCode between <kbd> and </kbd>
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		tag, ok := child.(*ast.RawHTML)
		if !ok || !w.cfg.LiteralTags {
			w.walkInlineSingle(child, style|key, run)
			continue
		}
		raw := string(tag.Segments.Value(w.source))
		switch name := tagName(raw); {
		case name == "br":
			*run = append(*run, span{lineBreak: true})
		case name == "kbd":
			key = styleCode
		case name == "/kbd":
			key = styleNone
		case !isFormattingTag(name) && !strings.HasPrefix(raw, "<!--"):
			*run = append(*run, span{text: raw, style: style | key})
		}
	}
}

// tagName returns the name of an HTML tag, with the slash that starts a
// closing one: "/p" for "</p>".
func tagName(raw string) string {
	name := strings.TrimPrefix(raw, "<")
	slash := ""
	if rest, ok := strings.CutPrefix(name, "/"); ok {
		name, slash = rest, "/"
	}
	if end := strings.IndexAny(name, " \t\r\n/>"); end >= 0 {
		name = name[:end]
	}
	return slash + name
}

// isFormattingTag reports whether name, from tagName, is an element that
// GitHub keeps in markdown. It leaves out source, time and var, which are
// placeholders more often than markup when an agent writes them.
func isFormattingTag(name string) bool {
	switch strings.TrimPrefix(name, "/") {
	case "a", "abbr", "b", "bdo", "blockquote", "br", "caption", "cite",
		"code", "dd", "del", "details", "dfn", "div", "dl", "dt", "em",
		"figcaption", "figure", "h1", "h2", "h3", "h4", "h5", "h6", "hr",
		"i", "img", "ins", "kbd", "li", "mark", "ol", "p", "picture",
		"pre", "q", "rp", "rt", "ruby", "s", "samp", "small", "span",
		"strike", "strong", "sub", "summary", "sup", "table", "tbody",
		"td", "tfoot", "th", "thead", "tr", "tt", "ul", "wbr":
		return true
	}
	return false
}

// imageItems returns the images of a paragraph made only of images, each
// optionally wrapped in a link, separated by whitespace. It reports false
// for any other paragraph.
func (w *blockWalker) imageItems(p *ast.Paragraph) ([]imageItem, bool) {
	var items []imageItem
	var gap, newline bool
	for child := p.FirstChild(); child != nil; child = child.NextSibling() {
		var img *ast.Image
		var url string
		switch node := child.(type) {
		case *ast.Image:
			img = node
		case *ast.Link:
			inner, ok := node.FirstChild().(*ast.Image)
			if !ok || inner.NextSibling() != nil {
				return nil, false
			}
			img, url = inner, string(node.Destination)
		case *ast.Text:
			text := node.Segment.Value(w.source)
			if strings.TrimSpace(string(text)) != "" {
				return nil, false
			}
			if node.HardLineBreak() {
				newline = true
			} else if len(text) > 0 || node.SoftLineBreak() {
				gap = true
			}
			continue
		default:
			return nil, false
		}
		dest := string(img.Destination)
		if url == "" {
			url = dest
		}
		item := imageItem{
			alt:     w.parseInlineContent(img).String(),
			dest:    dest,
			url:     url,
			caption: imageCaption(img),
			size:    imageSizeOf(img),
			gap:     gap && len(items) > 0,
			newline: newline && len(items) > 0,
		}
		items = append(items, item)
		gap, newline = false, false
	}
	if len(items) == 0 {
		return nil, false
	}
	// Images are only resolved once the paragraph is known to be an
	// image block: an image block owns and closes them.
	for i := range items {
		if pic, ok := w.images.open(items[i].dest); ok {
			items[i].img = pic
		}
	}
	return items, true
}

func (w *blockWalker) extractCodeContent(n ast.Node) string {
	var buf []byte
	lines := n.Lines()
	for i := range lines.Len() {
		line := lines.At(i)
		buf = append(buf, line.Value(w.source)...)
	}
	return string(buf)
}

func (w *blockWalker) extractCodeSpanText(n *ast.CodeSpan) string {
	var buf []byte
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if text, ok := child.(*ast.Text); ok {
			buf = append(buf, text.Segment.Value(w.source)...)
		}
	}
	return string(buf)
}

func (w *blockWalker) parseList(n *ast.List) *listBlock {
	var items []listItem
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		item := listItem{blocks: w.parseBlocks(child)}
		if text := child.FirstChild(); text != nil {
			if checkbox, ok := text.FirstChild().(*extast.TaskCheckBox); ok {
				item.isTask = true
				item.checked = checkbox.IsChecked
			}
		}
		items = append(items, item)
	}
	list := newListBlock(n.IsOrdered(), n.Start, items, w.cfg)
	list.loose = !n.IsTight
	return list
}

func (w *blockWalker) walkInlineSingle(child ast.Node, style inlineStyle, run *textRun) {
	switch node := child.(type) {
	case *ast.Text:
		value := node.Segment.Value(w.source)
		if !node.IsRaw() {
			value = util.UnescapePunctuations(value)
		}
		text := string(value)
		if node.SoftLineBreak() || node.HardLineBreak() {
			text += " "
		}
		*run = append(*run, span{text: text, style: style})

	case *ast.String:
		*run = append(*run, span{text: string(node.Value), style: style})

	case *ast.Emphasis:
		newStyle := style
		if node.Level == 1 {
			newStyle |= styleItalic
		} else {
			newStyle |= styleBold
		}
		w.walkInline(node, newStyle, run)

	case *ast.CodeSpan:
		*run = append(*run, span{
			text:  w.extractCodeSpanText(node),
			style: style | styleCode,
		})

	case *ast.Link:
		linkRun := textRun{}
		w.walkInline(node, style|styleLink, &linkRun)
		for i := range linkRun {
			linkRun[i].url = string(node.Destination)
		}
		*run = append(*run, linkRun...)

	case *ast.AutoLink:
		url := string(node.URL(w.source))
		*run = append(*run, span{
			text:  url,
			style: style | styleLink,
			url:   url,
		})

	case *extast.Strikethrough:
		w.walkInline(node, style|styleStrikethrough, run)

	case *ast.Image:
		if !w.imagesSupported {
			w.walkInline(node, style, run)
			return
		}
		dest := string(node.Destination)
		*run = append(*run, span{
			text:  imageLabel(w.parseInlineContent(node).String(), dest),
			style: style | styleLink,
			url:   dest,
		})

	default:
		w.walkInline(child, style, run)
	}
}

func (w *blockWalker) parseTable(n *extast.Table) *tableBlock {
	var header []textRun
	var rows [][]textRun
	var alignments []tableAlignment

	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		switch row := child.(type) {
		case *extast.TableHeader:
			header = w.parseTableRow(row)
			alignments = w.parseTableAlignments(n)
		case *extast.TableRow:
			rows = append(rows, w.parseTableRow(row))
		}
	}
	return newTableBlock(header, rows, alignments, w.cfg)
}

func (w *blockWalker) parseTableRow(n ast.Node) []textRun {
	var cells []textRun
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if _, ok := child.(*extast.TableCell); ok {
			cells = append(cells, w.parseInlineContent(child))
		}
	}
	return cells
}

func (w *blockWalker) parseTableAlignments(n *extast.Table) []tableAlignment {
	alignments := make([]tableAlignment, len(n.Alignments))
	for i, a := range n.Alignments {
		switch a {
		case extast.AlignLeft:
			alignments[i] = alignLeft
		case extast.AlignRight:
			alignments[i] = alignRight
		case extast.AlignCenter:
			alignments[i] = alignCenter
		default:
			alignments[i] = alignLeft
		}
	}
	return alignments
}
