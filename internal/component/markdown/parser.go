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
	for i, p := range blockParsers {
		if p.Value == parser.NewHTMLBlockParser() {
			blockParsers[i].Value = htmlBlockParser{parser.NewHTMLBlockParser()}
		}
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
	source := []byte(drawable(content))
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
// order.
func (w *blockWalker) parseBlocks(parent ast.Node) []block {
	tree := newHTMLTree(w.cfg.LiteralTags)
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		switch node := child.(type) {
		case *ast.HTMLBlock:
			raw := w.extractCodeContent(node)
			if node.HasClosure() {
				raw += string(node.ClosureLine.Value(w.source))
			}
			tree.addHTML(raw)
			continue
		case *ast.Paragraph, *ast.TextBlock:
			var run textRun
			w.walkInline(node, styleNone, &run)
			if run.hasTags() {
				tree.addParagraph(run)
				continue
			}
		}
		tree.add(&htmlNode{kind: htmlMarkdown, markdown: child})
	}
	if parent.Kind() != ast.KindDocument {
		return w.layout(tree.root.children, htmlContext{})
	}
	f := htmlFlow{w: w, topLevel: true}
	f.add(tree.root.children, htmlContext{})
	f.endLine()
	return f.blocks
}

// quoted returns a walker for the blocks inside a quote.
func (w *blockWalker) quoted() *blockWalker {
	inner := *w
	inner.cfg = quotedConfig(w.cfg)
	return &inner
}

// parseBlock returns the block of a markdown node, or nil for the kinds
// that are not drawn.
func (w *blockWalker) parseBlock(n ast.Node, topLevel bool) block {
	switch node := n.(type) {
	case *ast.Heading:
		return newHeaderBlock(node.Level, w.parseInlineContent(node), w.cfg)

	case *ast.Paragraph:
		// The component only loads the images of top-level blocks, so
		// elsewhere an image is a link to it.
		if w.imagesSupported && topLevel {
			if items, ok := w.imageItems(node); ok {
				return newImageBlock(w.openImages(items), w.cfg)
			}
		}
		return newParagraphBlock(w.parseInlineContent(node), w.cfg)

	case *ast.TextBlock:
		return newParagraphBlock(w.parseInlineContent(node), w.cfg)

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
		return newBlockquoteBlock(w.quoted().parseBlocks(node), w.cfg)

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
	if !run.hasTags() {
		return run
	}
	tree := newHTMLTree(w.cfg.LiteralTags)
	tree.addParagraph(run)
	var b lineBuilder
	w.flatten(&b, tree.root.children, htmlContext{})
	return b.finish()
}

// walkInline adds the content of n to run. HTML tags are added as they
// are; parseInlineContent and parseBlocks resolve them.
func (w *blockWalker) walkInline(n ast.Node, style inlineStyle, run *textRun) {
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		w.walkInlineSingle(child, style, run)
	}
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
	return items, true
}

// openImages opens the pictures of items, which it returns. Call it only
// for the items of an image block, which owns and closes them.
func (w *blockWalker) openImages(items []imageItem) []imageItem {
	for i := range items {
		if pic, ok := w.images.open(items[i].dest); ok {
			items[i].img = pic
		}
	}
	return items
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
		text := string(value)
		if !node.IsRaw() {
			text = resolveText(value)
		}
		if node.SoftLineBreak() || node.HardLineBreak() {
			text += " "
		}
		*run = append(*run, span{text: text, style: style})

	case *ast.String:
		*run = append(*run, span{text: string(node.Value), style: style})

	case *ast.RawHTML:
		*run = append(*run, span{
			text: string(node.Segments.Value(w.source)), style: style, tag: true,
		})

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
