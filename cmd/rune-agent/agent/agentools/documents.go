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

package agentools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/agentenv"
)

const (
	documentReadDefaultBytes = 16_000
	documentReadMaxBytes     = 32_000
	// documentLineBytes bounds a line document_read shows whole; a
	// longer one is cut and says how to read the rest of it.
	documentLineBytes = 2_000
	// documentHitBytes bounds the text of a match document_search shows.
	documentHitBytes = 300
	// documentSearchDocs bounds the documents a search of all documents
	// looks at, newest first.
	documentSearchDocs  = 500
	documentListDefault = 50
	documentListMax     = 200
	documentDiffLines   = 20_000
)

// DocumentTools returns the tools that read the documents of the
// dialogue's results: document_list, document_read, document_search,
// document_sections and document_diff, and document_label, which gives
// them subjects.
func DocumentTools() []agent.Tool {
	return []agent.Tool{
		documentListTool{}, documentReadTool{}, documentSearchTool{}, documentSectionsTool{},
		documentDiffTool{}, documentLabelTool{},
	}
}

func docError(format string, args ...any) agent.ToolResult {
	return agent.ToolResult{Content: "error: " + fmt.Sprintf(format, args...), IsError: true}
}

// documents returns the environment of a document tool's call, or the
// error result of a session that keeps no documents.
func documents(ctx context.Context) (agent.Environment, *agent.ToolResult) {
	env := agent.EnvironmentFromContext(ctx)
	if env.Documents == nil || env.Dialogue == "" {
		r := docError("this session keeps no documents")
		return env, &r
	}
	return env, nil
}

// describeError says what went wrong reading document id, honestly: one
// that never existed, one whose content expired, or one whose content was
// withheld.
func describeError(env agent.Environment, id string, err error) agent.ToolResult {
	switch {
	case errors.Is(err, agentenv.ErrNotFound):
		return docError("this conversation has no document %q; document_list lists those it has", id)
	case errors.Is(err, agentenv.ErrWithheld):
		d, _ := env.Documents.Get(env.Dialogue, id)
		return docError("the content of %s was withheld (%s): %s", id, d.Withheld, agentenv.Summary(d))
	case errors.Is(err, agentenv.ErrExpired):
		d, _ := env.Documents.Get(env.Dialogue, id)
		return docError("the content of %s expired, as the conversation kept more than its storage cap: %s",
			id, agentenv.Summary(d))
	}
	return docError("%v", err)
}

func nullableInt(desc string) map[string]any {
	return map[string]any{"type": []string{"integer", "null"}, "description": desc}
}

func nullableString(desc string) map[string]any {
	return map[string]any{"type": []string{"string", "null"}, "description": desc}
}

func nullableBool(desc string) map[string]any {
	return map[string]any{"type": []string{"boolean", "null"}, "description": desc}
}

func objectSchema(props map[string]any) map[string]any {
	required := make([]string, 0, len(props))
	for k := range props {
		required = append(required, k)
	}
	slices.Sort(required)
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}
}

// documentListTool lists the dialogue's documents, newest first.
type documentListTool struct{}

type documentListArgs struct {
	Kind         *string `json:"kind"`
	Tool         *string `json:"tool"`
	Query        *string `json:"query"`
	ErrorsOnly   *bool   `json:"errors_only"`
	Limit        *int    `json:"limit"`
	Continuation *string `json:"continuation"`
}

func (documentListTool) NeedsDeterministicOrder() bool { return false }

func (documentListTool) ResultKind() agentenv.Kind { return agentenv.KindView }

func (documentListTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "document_list",
			Description: "List the documents of this conversation, newest first. Every tool result is " +
				"kept as an immutable document, named by the id in brackets at the end of the result, " +
				"such as [d12]; it stays readable after the result is shortened, masked or compacted " +
				"away. Each line shows the id, the document's subject in quotes when it has one (the " +
				"description you gave its call, or one you gave it with document_label), what it " +
				"holds, when its call ran, and the call that made it.",
			Parameters: objectSchema(map[string]any{
				"kind": nullableString("Only documents of this kind: source, process, text, matches, " +
					"locations, symbols, diagnostics, files, changeset, checkpoint, diff or reply."),
				"tool": nullableString("Only documents this tool produced, such as bash or read_file."),
				"query": nullableString("Only documents whose line contains this text, regardless of case: " +
					"a word of their subject, a path, a command, a time."),
				"errors_only": nullableBool("Only results that failed."),
				"limit":       nullableInt(fmt.Sprintf("Most documents to list (default %d, at most %d).", documentListDefault, documentListMax)),
				"continuation": nullableString("The continuation an earlier page of the same listing " +
					"ended with, to list the documents after it."),
			}),
		},
	}
}

func (documentListTool) Summary(arguments string) string {
	var args documentListArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	return strings.TrimSpace(deref(args.Kind) + " " + deref(args.Tool) + " " + deref(args.Query))
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func (documentListTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args documentListArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return docError("invalid arguments: %v", err)
	}
	env, errRes := documents(ctx)
	if errRes != nil {
		return *errRes
	}
	all, err := env.Documents.List(env.Dialogue)
	if err != nil {
		return docError("%v", err)
	}
	limit := documentListDefault
	if args.Limit != nil && *args.Limit > 0 {
		limit = min(*args.Limit, documentListMax)
	}
	query := agentenv.QueryKey(deref(args.Kind), deref(args.Tool), deref(args.Query), deref(args.ErrorsOnly), limit)
	before := 0
	if tok := deref(args.Continuation); tok != "" {
		c, err := agentenv.DecodeContinuation(tok, "list", nil, query)
		if err != nil {
			return docError("%v", err)
		}
		before = c.Line
	}
	needle := strings.ToLower(deref(args.Query))
	var b strings.Builder
	shown, last := 0, 0
	more := false
	for i := len(all) - 1; i >= 0; i-- {
		d := all[i]
		n, _ := agentenv.ParseDocumentID(d.ID)
		if before > 0 && n >= before {
			continue
		}
		if k := deref(args.Kind); k != "" && string(d.Kind) != k {
			continue
		}
		if t := deref(args.Tool); t != "" && d.Origin.Tool != t {
			continue
		}
		if deref(args.ErrorsOnly) && !d.IsError {
			continue
		}
		line := agentenv.Summary(d)
		if d.Origin.Tool != "" {
			line += " · by " + d.Origin.Tool
			if op := clipRunes(d.Origin.Operation, 80); op != "" && !strings.Contains(line, op) {
				line += " " + op
			}
		}
		if needle != "" && !strings.Contains(strings.ToLower(line), needle) {
			continue
		}
		if shown == limit {
			more = true
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
		shown++
		last = n
	}
	switch {
	case shown == 0 && before == 0:
		b.WriteString("No documents match.\n")
	case more:
		next := agentenv.Continuation{Op: "list", Query: query, Line: last}
		fmt.Fprintf(&b, "[%d listed; more are older: continuation=%s]\n", shown, next.Encode())
	default:
		fmt.Fprintf(&b, "[%d listed; no more]\n", shown)
	}
	return agent.ToolResult{Content: b.String()}
}

func clipRunes(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// documentReadTool reads a document in pages of lines or bytes.
type documentReadTool struct{}

type documentReadArgs struct {
	ID           string  `json:"id"`
	StartLine    *int    `json:"start_line"`
	EndLine      *int    `json:"end_line"`
	ByteOffset   *int64  `json:"byte_offset"`
	MaxBytes     *int    `json:"max_bytes"`
	Continuation *string `json:"continuation"`
}

func (documentReadTool) NeedsDeterministicOrder() bool { return false }

func (documentReadTool) ResultKind() agentenv.Kind { return agentenv.KindView }

func (documentReadTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "document_read",
			Description: "Read a document of this conversation: a page of its lines, numbered as the " +
				"document numbers them (a source document by the lines of its file, as the file read " +
				"when it was stored, not as it reads now). A shortened result names the lines it omits " +
				"and the document that keeps them. Pass byte_offset to read bytes instead, as for a very " +
				"long line. A page ends saying where the next one starts, or that the document ended, " +
				"and whether the document itself holds only part of its output.",
			Parameters: objectSchema(map[string]any{
				"id":         map[string]any{"type": "string", "description": "The document's id, such as d12."},
				"start_line": nullableInt("First line to read, inclusive. Defaults to the document's first."),
				"end_line":   nullableInt("Last line to read, inclusive. Defaults to the document's last."),
				"byte_offset": nullableInt("Read bytes of the document's text from this offset " +
					"instead of lines."),
				"max_bytes": nullableInt(fmt.Sprintf("Most bytes the page holds (default %d, at most %d).",
					documentReadDefaultBytes, documentReadMaxBytes)),
				"continuation": nullableString("The continuation the previous page ended with."),
			}),
		},
	}
}

func (documentReadTool) Summary(arguments string) string {
	var args documentReadArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	s := args.ID
	if args.StartLine != nil || args.EndLine != nil {
		s += fmt.Sprintf(":%d-%d", deref(args.StartLine), deref(args.EndLine))
	}
	return s
}

func (documentReadTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args documentReadArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return docError("invalid arguments: %v", err)
	}
	env, errRes := documents(ctx)
	if errRes != nil {
		return *errRes
	}
	id := strings.TrimSpace(args.ID)
	d, err := env.Documents.Get(env.Dialogue, id)
	if err != nil {
		return describeError(env, id, err)
	}
	if err := d.Readable(); err != nil {
		return describeError(env, id, err)
	}
	maxBytes := documentReadDefaultBytes
	if args.MaxBytes != nil && *args.MaxBytes > 0 {
		maxBytes = min(*args.MaxBytes, documentReadMaxBytes)
	}
	byteMode := args.ByteOffset != nil
	endLine := d.LastLine()
	if args.EndLine != nil {
		endLine = min(*args.EndLine, d.LastLine())
	}
	query := agentenv.QueryKey(byteMode, maxBytes, endLine)
	startLine := d.FirstLine()
	if args.StartLine != nil {
		startLine = max(*args.StartLine, d.FirstLine())
	}
	var offset int64
	if byteMode {
		offset = max(*args.ByteOffset, 0)
	}
	if tok := deref(args.Continuation); tok != "" {
		c, err := agentenv.DecodeContinuation(tok, "read", []string{d.ID}, query)
		if err != nil {
			return docError("%v", err)
		}
		startLine, offset = c.Line, c.Byte
	}

	var b strings.Builder
	b.WriteString(agentenv.Summary(d))
	if d.Source != nil {
		fmt.Fprintf(&b, " · as read, version %s", shortHash(d.Source.ContentHash))
	}
	b.WriteByte('\n')
	if byteMode {
		text, total, err := env.Documents.ReadBytes(env.Dialogue, d.ID, offset, maxBytes)
		if err != nil {
			return describeError(env, d.ID, err)
		}
		b.WriteString(text)
		end := offset + int64(len(text))
		if end < total {
			next := agentenv.Continuation{Op: "read", Docs: []string{d.ID}, Query: query, Byte: end}
			fmt.Fprintf(&b, "\n[bytes %d–%d of %d; next byte_offset=%d, continuation=%s]", offset, end, total, end, next.Encode())
		} else {
			fmt.Fprintf(&b, "\n[bytes %d–%d of %d; %s]", offset, end, total, endOfDocument(d))
		}
		return agent.ToolResult{Content: b.String()}
	}

	if startLine > endLine {
		fmt.Fprintf(&b, "[no lines in %d–%d; the document has lines %d–%d]", startLine, endLine, d.FirstLine(), d.LastLine())
		return agent.ToolResult{Content: b.String()}
	}
	budget := maxBytes
	line := startLine
	for line <= endLine && budget > 0 {
		chunk, err := env.Documents.ReadLines(env.Dialogue, d.ID, line, min(line+499, endLine))
		if err != nil {
			return describeError(env, d.ID, err)
		}
		if len(chunk) == 0 {
			break
		}
		stop := false
		for i, text := range chunk {
			n := line + i
			shown := text
			if len(text) > documentLineBytes {
				shown = cutAtRune(text, documentLineBytes)
				if start, _, err := env.Documents.LineSpan(env.Dialogue, d.ID, n); err == nil {
					shown += fmt.Sprintf(" …[line continues for %d more bytes; byte_offset=%d reads it]",
						len(text)-len(shown), start+int64(len(shown)))
				}
			}
			entry := fmt.Sprintf("L%d: %s\n", n, shown)
			if len(entry) > budget && n > startLine {
				line, stop = n, true
				break
			}
			b.WriteString(entry)
			budget -= len(entry)
		}
		if stop {
			break
		}
		line += len(chunk)
	}
	switch {
	case line <= endLine:
		next := agentenv.Continuation{Op: "read", Docs: []string{d.ID}, Query: query, Line: line}
		fmt.Fprintf(&b, "[lines %d–%d of %d–%d; next start_line=%d, continuation=%s]",
			startLine, line-1, d.FirstLine(), d.LastLine(), line, next.Encode())
	case endLine < d.LastLine():
		fmt.Fprintf(&b, "[lines %d–%d of %d–%d]", startLine, endLine, d.FirstLine(), d.LastLine())
	default:
		fmt.Fprintf(&b, "[lines %d–%d of %d–%d; %s]", startLine, endLine, d.FirstLine(), d.LastLine(), endOfDocument(d))
	}
	return agent.ToolResult{Content: b.String()}
}

// endOfDocument says what the end of d is: the end of the result, or only
// of what the document kept.
func endOfDocument(d agentenv.Descriptor) string {
	if d.Partial != "" {
		return "end of the document, which holds only part of the result: " + d.Partial
	}
	if d.Source != nil && d.Source.EndLine < d.Source.FileLines {
		return fmt.Sprintf("end of the document; the file went on to line %d", d.Source.FileLines)
	}
	return "end of the document"
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func cutAtRune(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// documentSearchTool searches documents, and keeps what it found as a
// document of its own.
type documentSearchTool struct{}

type documentSearchArgs struct {
	Pattern      string   `json:"pattern"`
	IDs          []string `json:"ids"`
	Literal      *bool    `json:"literal"`
	IgnoreCase   *bool    `json:"ignore_case"`
	Context      *int     `json:"context"`
	Limit        *int     `json:"limit"`
	Continuation *string  `json:"continuation"`
}

func (documentSearchTool) NeedsDeterministicOrder() bool { return false }

func (documentSearchTool) ResultKind() agentenv.Kind { return agentenv.KindMatches }

func (documentSearchTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "document_search",
			Description: "Search the documents of this conversation, the results of earlier tool calls, " +
				"for lines that match an RE2 regular expression: one document, the ones ids names, or " +
				"all of them. Each match shows its document and line, the file and line it came from " +
				"for source documents, and the lines around it when context is set. The matches are " +
				"kept as a document too.",
			Parameters: objectSchema(map[string]any{
				"pattern": map[string]any{"type": "string", "description": "RE2 regular expression, or text with literal."},
				"ids": map[string]any{
					"type":        []string{"array", "null"},
					"items":       map[string]any{"type": "string"},
					"description": "The documents to search, such as [\"d12\", \"d13\"]. Defaults to all.",
				},
				"literal":     nullableBool("Match pattern as plain text."),
				"ignore_case": nullableBool("Match regardless of case."),
				"context":     nullableInt(fmt.Sprintf("Lines to show before and after each match (at most %d).", agentenv.MaxSearchContext)),
				"limit": nullableInt(fmt.Sprintf("Most matches to show (default %d, at most %d).",
					agentenv.DefaultSearchLimit, agentenv.MaxSearchLimit)),
				"continuation": nullableString("The continuation an earlier page of the same search ended with."),
			}),
		},
	}
}

func (documentSearchTool) Summary(arguments string) string {
	var args documentSearchArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	if len(args.IDs) > 0 {
		return fmt.Sprintf("%s in %s", args.Pattern, strings.Join(args.IDs, ","))
	}
	return args.Pattern
}

func (documentSearchTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args documentSearchArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return docError("invalid arguments: %v", err)
	}
	env, errRes := documents(ctx)
	if errRes != nil {
		return *errRes
	}
	ids := args.IDs
	scope := strings.Join(ids, ", ")
	omitted := 0
	token := deref(args.Continuation)
	if len(ids) == 0 && token == "" {
		all, err := env.Documents.List(env.Dialogue)
		if err != nil {
			return docError("%v", err)
		}
		for i := len(all) - 1; i >= 0; i-- {
			d := all[i]
			// Earlier searches repeat what they found.
			if d.Readable() != nil || d.Origin.Tool == "document_search" {
				continue
			}
			if len(ids) == documentSearchDocs {
				omitted++
				continue
			}
			ids = append(ids, d.ID)
		}
		slices.Reverse(ids)
		scope = "all documents"
	}
	opts := agentenv.SearchOptions{
		Pattern:    args.Pattern,
		Literal:    deref(args.Literal),
		IgnoreCase: deref(args.IgnoreCase),
		Context:    deref(args.Context),
		Limit:      deref(args.Limit),
	}
	searchIDs := ids
	if token != "" && len(args.IDs) == 0 {
		searchIDs = nil
		scope = "the documents of the search it continues"
	}
	res, err := agentenv.Search(env.Documents, env.Dialogue, searchIDs, opts, token)
	if err != nil {
		return docError("%v", err)
	}

	var b strings.Builder
	doc := &agentenv.Document{Kind: agentenv.KindMatches, Title: fmt.Sprintf("%q in %s", args.Pattern, scope)}
	current := ""
	for _, h := range res.Hits {
		if h.Doc.ID != current {
			current = h.Doc.ID
			b.WriteString(agentenv.Summary(h.Doc))
			b.WriteByte('\n')
			doc.Parents = append(doc.Parents, h.Doc.ID)
		}
		for i, l := range h.Before {
			fmt.Fprintf(&b, "  L%d- %s\n", h.Line-len(h.Before)+i, clipAround(l, 0))
		}
		fmt.Fprintf(&b, "  L%d: %s\n", h.Line, clipAround(h.Text, h.Column))
		for i, l := range h.After {
			fmt.Fprintf(&b, "  L%d- %s\n", h.Line+1+i, clipAround(l, 0))
		}
		m := agentenv.Match{Doc: h.Doc.ID, DocLine: h.Line, Line: h.Line, Column: h.Column + 1, Text: h.Text}
		if h.Doc.Source != nil {
			m.Path = h.Doc.Source.Path
		}
		doc.Items = append(doc.Items, m)
		doc.Spans = append(doc.Spans, agentenv.Span{Doc: h.Doc.ID, Start: h.Line, End: h.Line})
	}
	if len(res.Hits) == 0 {
		fmt.Fprintf(&b, "No matches in %s.\n", plural(res.Searched, "document"))
	}
	for _, s := range res.Skipped {
		fmt.Fprintf(&b, "[not searched: %s]\n", s)
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "[the %d oldest documents were not searched; name them in ids to search them]\n", omitted)
		doc.Partial = fmt.Sprintf("the %d oldest documents were not searched", omitted)
	}
	if res.Next != "" {
		fmt.Fprintf(&b, "[%s; more may follow: continuation=%s]\n", plural(len(res.Hits), "match"), res.Next)
		doc.Partial = agentenv.JoinReasons(doc.Partial, "the search stopped at "+plural(len(res.Hits), "match"))
	}
	doc.Text = b.String()
	return agent.ToolResult{Content: b.String(), Document: doc, ContentLine: 1}
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	if strings.HasSuffix(unit, "ch") {
		return fmt.Sprintf("%d %ses", n, unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// clipAround cuts a long line to about documentHitBytes around byte col.
func clipAround(s string, col int) string {
	if len(s) <= documentHitBytes {
		return s
	}
	start := max(col-documentHitBytes/3, 0)
	for start > 0 && s[start]&0xC0 == 0x80 {
		start--
	}
	end := min(start+documentHitBytes, len(s))
	out := cutAtRune(s[start:], end-start)
	if start > 0 {
		out = "…" + out
	}
	if start+len(out) < len(s) {
		out += "…"
	}
	return out
}

// documentSectionsTool lists the sections of a document.
type documentSectionsTool struct{}

type documentSectionsArgs struct {
	ID string `json:"id"`
}

func (documentSectionsTool) NeedsDeterministicOrder() bool { return false }

func (documentSectionsTool) ResultKind() agentenv.Kind { return agentenv.KindView }

func (documentSectionsTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "document_sections",
			Description: "List the sections of a document with their line ranges: the files and hunks " +
				"of a diff, the declarations of source, the headings of markdown, the paths of a list " +
				"of locations, the tests of test output, or else chunks of lines.",
			Parameters: objectSchema(map[string]any{
				"id": map[string]any{"type": "string", "description": "The document's id, such as d12."},
			}),
		},
	}
}

func (documentSectionsTool) Summary(arguments string) string {
	var args documentSectionsArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	return args.ID
}

func (documentSectionsTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args documentSectionsArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return docError("invalid arguments: %v", err)
	}
	env, errRes := documents(ctx)
	if errRes != nil {
		return *errRes
	}
	id := strings.TrimSpace(args.ID)
	d, err := env.Documents.Get(env.Dialogue, id)
	if err != nil {
		return describeError(env, id, err)
	}
	res, err := agentenv.Sections(env.Documents, env.Dialogue, d.ID)
	if err != nil {
		return describeError(env, d.ID, err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s\n", agentenv.Summary(d), res.Structure)
	for _, s := range res.Sections {
		fmt.Fprintf(&b, "%sL%d–%d %s %s\n", strings.Repeat("  ", max(s.Level-1, 0)), s.Start, s.End, s.Kind, s.Title)
	}
	if res.Partial != "" {
		fmt.Fprintf(&b, "[%s]\n", res.Partial)
	}
	return agent.ToolResult{Content: b.String()}
}

// documentDiffTool compares two documents, or ranges of them.
type documentDiffTool struct{}

type documentDiffArgs struct {
	A          string `json:"a"`
	B          string `json:"b"`
	AStartLine *int   `json:"a_start_line"`
	AEndLine   *int   `json:"a_end_line"`
	BStartLine *int   `json:"b_start_line"`
	BEndLine   *int   `json:"b_end_line"`
	Context    *int   `json:"context"`
}

func (documentDiffTool) NeedsDeterministicOrder() bool { return false }

func (documentDiffTool) ResultKind() agentenv.Kind { return agentenv.KindDiff }

func (documentDiffTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "document_diff",
			Description: "Compare two documents of this conversation, or ranges of their lines, as a " +
				"unified diff numbered as each document numbers its lines: two runs of a command, a " +
				"file as read before and after a change. The diff is kept as a document too.",
			Parameters: objectSchema(map[string]any{
				"a":            map[string]any{"type": "string", "description": "The document to compare from, such as d12."},
				"b":            map[string]any{"type": "string", "description": "The document to compare to."},
				"a_start_line": nullableInt("First line of a to compare."),
				"a_end_line":   nullableInt("Last line of a to compare, inclusive."),
				"b_start_line": nullableInt("First line of b to compare."),
				"b_end_line":   nullableInt("Last line of b to compare, inclusive."),
				"context":      nullableInt(fmt.Sprintf("Unchanged lines around each change (default %d).", agentenv.DefaultContext)),
			}),
		},
	}
}

func (documentDiffTool) Summary(arguments string) string {
	var args documentDiffArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	return args.A + " " + args.B
}

func (documentDiffTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args documentDiffArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return docError("invalid arguments: %v", err)
	}
	env, errRes := documents(ctx)
	if errRes != nil {
		return *errRes
	}
	type side struct {
		d        agentenv.Descriptor
		from, to int
		lines    []string
	}
	load := func(id string, start, end *int) (side, *agent.ToolResult) {
		id = strings.TrimSpace(id)
		d, err := env.Documents.Get(env.Dialogue, id)
		if err != nil {
			r := describeError(env, id, err)
			return side{}, &r
		}
		s := side{d: d, from: d.FirstLine(), to: d.LastLine()}
		if start != nil {
			s.from = max(*start, s.from)
		}
		if end != nil {
			s.to = min(*end, s.to)
		}
		if s.to-s.from+1 > documentDiffLines {
			r := docError("%s L%d–%d is longer than %d lines; compare ranges of it", d.ID, s.from, s.to, documentDiffLines)
			return side{}, &r
		}
		if s.lines, err = env.Documents.ReadLines(env.Dialogue, d.ID, s.from, s.to); err != nil {
			r := describeError(env, d.ID, err)
			return side{}, &r
		}
		return s, nil
	}
	a, errRes := load(args.A, args.AStartLine, args.AEndLine)
	if errRes != nil {
		return *errRes
	}
	b, errRes := load(args.B, args.BStartLine, args.BEndLine)
	if errRes != nil {
		return *errRes
	}
	around := agentenv.DefaultContext
	if args.Context != nil && *args.Context >= 0 {
		around = min(*args.Context, 20)
	}
	hunks := agentenv.LineDiff(a.lines, b.lines, around)
	for i := range hunks {
		hunks[i].OldStart += a.from - 1
		hunks[i].NewStart += b.from - 1
	}
	name := func(s side) string {
		return fmt.Sprintf("%s L%d–%d (%s)", s.d.ID, s.from, s.to, agentenv.Describe(s.d))
	}
	added, removed := agentenv.Stats(hunks)
	var out strings.Builder
	if len(hunks) == 0 {
		fmt.Fprintf(&out, "No differences between %s and %s.\n", name(a), name(b))
	} else {
		fmt.Fprintf(&out, "%s against %s: +%d -%d in %s\n", a.d.ID, b.d.ID, added, removed, plural(len(hunks), "hunk"))
		out.WriteString(agentenv.Unified(name(a), name(b), hunks))
	}
	doc := &agentenv.Document{
		Kind:    agentenv.KindDiff,
		Title:   fmt.Sprintf("%s against %s", a.d.ID, b.d.ID),
		Text:    out.String(),
		Parents: []string{a.d.ID, b.d.ID},
		Spans:   []agentenv.Span{{Doc: a.d.ID, Start: a.from, End: a.to}, {Doc: b.d.ID, Start: b.from, End: b.to}},
	}
	return agent.ToolResult{Content: out.String(), Document: doc, ContentLine: 1}
}

// documentLabelTool gives documents a subject in the agent's own words.
type documentLabelTool struct{}

type documentLabelArgs struct {
	IDs     []string `json:"ids"`
	Subject string   `json:"subject"`
}

func (documentLabelTool) NeedsDeterministicOrder() bool { return true }

// ResultKind implements agent.ResultKinder: the result only acknowledges
// the labels, which document_list shows.
func (documentLabelTool) ResultKind() agentenv.Kind { return agentenv.KindControl }

func (documentLabelTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "document_label",
			Description: "Give documents of this conversation a subject in your own words, such as " +
				"\"test run before the fix\", so that you can find them again: document_list shows it " +
				"and its query matches it, after compactions too. It replaces the subject they had, " +
				"such as the description of the command that made them; an empty subject removes it. " +
				"Their content does not change.",
			Parameters: objectSchema(map[string]any{
				"ids": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "The documents to label, such as [\"d12\"].",
				},
				"subject": map[string]any{
					"type": "string",
					"description": fmt.Sprintf("What the documents are about, on one line of at most %d characters.",
						agentenv.MaxSubjectRunes),
				},
			}),
		},
	}
}

func (documentLabelTool) Summary(arguments string) string {
	var args documentLabelArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	return fmt.Sprintf("%s: %s", strings.Join(args.IDs, ", "), args.Subject)
}

func (documentLabelTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args documentLabelArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return docError("invalid arguments: %v", err)
	}
	if len(args.IDs) == 0 {
		return docError("ids must name at least one document")
	}
	env, errRes := documents(ctx)
	if errRes != nil {
		return *errRes
	}
	var b strings.Builder
	failed := false
	for _, id := range args.IDs {
		d, err := env.Documents.SetSubject(env.Dialogue, id, args.Subject)
		if err != nil {
			failed = true
			b.WriteString(describeError(env, strings.TrimSpace(id), err).Content)
			b.WriteByte('\n')
			continue
		}
		b.WriteString(agentenv.Summary(d))
		b.WriteByte('\n')
	}
	return agent.ToolResult{Content: b.String(), IsError: failed}
}
