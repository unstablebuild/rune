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
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/agentenv"
)

// docsEnv returns a context whose environment keeps the documents of the
// dialogue "chat" in a store of its own.
func docsEnv(t *testing.T, opts ...agentenv.FileStoreOption) (context.Context, *dialoguemanager.OutputStore) {
	t.Helper()
	store := dialoguemanager.NewOutputStore(t.TempDir(), opts...)
	ctx := agent.WithParentToolCallID(t.Context(), "call-1")
	return agent.WithEnvironment(ctx, agent.Environment{Dialogue: "chat", Documents: store}), store
}

func putDoc(t *testing.T, store *dialoguemanager.OutputStore, doc agentenv.Document) agentenv.Descriptor {
	t.Helper()
	d, err := store.Put("chat", doc)
	require.NoError(t, err)
	return d
}

func run(t *testing.T, ctx context.Context, tool agent.Tool, args any) agent.ToolResult {
	t.Helper()
	b, err := json.Marshal(args)
	require.NoError(t, err)
	return tool.Execute(ctx, string(b))
}

func numberedText(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

var continuationRe = regexp.MustCompile(`continuation=(c1\.[A-Za-z0-9_-]+)`)

func TestDocumentRead(t *testing.T) {
	ctx, store := docsEnv(t)
	text := putDoc(t, store, agentenv.Document{Text: numberedText(10), Origin: agentenv.Origin{Tool: "bash"}})
	src := putDoc(t, store, agentenv.Document{
		Kind: agentenv.KindSource, Text: "func A() {}\nfunc B() {}\n",
		Source: &agentenv.Source{Path: "a.go", ContentHash: strings.Repeat("ab", 32), FileLines: 90, StartLine: 40, EndLine: 41},
	})
	partial := putDoc(t, store, agentenv.Document{Text: "head\n", Partial: "the command was cancelled before it finished"})
	long := putDoc(t, store, agentenv.Document{Text: strings.Repeat("x", documentLineBytes+50) + "\n"})
	tests := []struct {
		name    string
		args    map[string]any
		want    []string
		notWant []string
	}{
		{
			name: "whole document",
			args: map[string]any{"id": text.ID},
			want: []string{"L1: line 1\n", "L10: line 10\n", "[lines 1–10 of 1–10; end of the document]"},
		},
		{
			name:    "a range",
			args:    map[string]any{"id": text.ID, "start_line": 3, "end_line": 4},
			want:    []string{"L3: line 3\nL4: line 4\n[lines 3–4 of 1–10]"},
			notWant: []string{"L5:"},
		},
		{
			name: "a source document numbers lines as its file",
			args: map[string]any{"id": src.ID, "start_line": 41},
			want: []string{"source a.go L40–41 of 90 lines", "version abababababab", "L41: func B() {}",
				"end of the document; the file went on to line 90"},
			notWant: []string{"L40:"},
		},
		{
			name: "a partial document says its end is not the output's",
			args: map[string]any{"id": partial.ID},
			want: []string{"which holds only part of the result: the command was cancelled"},
		},
		{
			name: "a very long line says how to read the rest of it",
			args: map[string]any{"id": long.ID},
			want: []string{fmt.Sprintf("line continues for 50 more bytes; byte_offset=%d reads it", documentLineBytes)},
		},
		{
			name: "bytes",
			args: map[string]any{"id": text.ID, "byte_offset": 7, "max_bytes": 6},
			want: []string{"\nline 2\n[bytes 7–13 of 71; next byte_offset=13"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := run(t, ctx, documentReadTool{}, tt.args)
			require.False(t, r.IsError, r.Content)
			for _, w := range tt.want {
				assert.Contains(t, r.Content, w)
			}
			for _, w := range tt.notWant {
				assert.NotContains(t, r.Content, w)
			}
		})
	}
}

func TestReadingADocumentIsNoReadOfItsFile(t *testing.T) {
	ctx, store := docsEnv(t)
	dir := t.TempDir()
	fs, cwd, tracker := localFS{root: dir}, dirURI(dir), NewFileTracker()
	writeTestFile(t, dir, "a.txt", "one\n")
	r := run(t, ctx, newReadFile(fs, cwd, tracker, 0), map[string]any{"path": "a.txt"})
	require.False(t, r.IsError, r.Content)
	read := keep(t, store, "read_file", r)
	writeTestFile(t, dir, "a.txt", "two\n")

	r = run(t, ctx, documentReadTool{}, map[string]any{"id": read.ID})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "one")
	r = run(t, ctx, documentSearchTool{}, map[string]any{"pattern": "one"})
	require.False(t, r.IsError, r.Content)

	r = run(t, ctx, newApplyPatch(fs, cwd, tracker, &stubLSP{}), map[string]any{
		"patch": "*** Begin Patch\n*** Update File: a.txt\n@@\n-two\n+2\n*** End Patch"})
	assert.True(t, r.IsError, "the document holds the file as it was, so an edit still needs a fresh read")
	assert.Contains(t, r.Content, "has changed since it was last read")
	assert.Equal(t, "two\n", readTestFile(t, dir, "a.txt"))
}

func TestDocumentReadPages(t *testing.T) {
	ctx, store := docsEnv(t)
	d := putDoc(t, store, agentenv.Document{Text: numberedText(3000)})
	var got []string
	args := map[string]any{"id": d.ID, "max_bytes": 5000}
	for range 20 {
		r := run(t, ctx, documentReadTool{}, args)
		require.False(t, r.IsError, r.Content)
		for _, l := range strings.Split(r.Content, "\n") {
			if strings.HasPrefix(l, "L") {
				got = append(got, l)
			}
		}
		m := continuationRe.FindStringSubmatch(r.Content)
		if m == nil {
			assert.Contains(t, r.Content, "end of the document")
			break
		}
		args = map[string]any{"id": d.ID, "max_bytes": 5000, "continuation": m[1]}
	}
	require.Len(t, got, 3000, "the pages hold every line once")
	assert.Equal(t, "L3000: line 3000", got[2999])

	other := putDoc(t, store, agentenv.Document{Text: "x\n"})
	tok := continuationRe.FindStringSubmatch(run(t, ctx, documentReadTool{}, map[string]any{"id": d.ID, "max_bytes": 100}).Content)[1]
	r := run(t, ctx, documentReadTool{}, map[string]any{"id": other.ID, "continuation": tok})
	assert.True(t, r.IsError, "a continuation continues only its own document")
}

func TestDocumentReadErrors(t *testing.T) {
	ctx, store := docsEnv(t, agentenv.WithLimits(0, 8))
	putDoc(t, store, agentenv.Document{Text: "aaaaaa"})
	putDoc(t, store, agentenv.Document{Text: "bbbbbb"})
	tests := []struct {
		name string
		ctx  context.Context
		id   string
		want string
	}{
		{"unknown", ctx, "d9", `this conversation has no document "d9"`},
		{"expired", ctx, "d1", "the content of d1 expired"},
		{"no store", t.Context(), "d1", "keeps no documents"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := run(t, tt.ctx, documentReadTool{}, map[string]any{"id": tt.id})
			assert.True(t, r.IsError)
			assert.Contains(t, r.Content, tt.want)
		})
	}
}

func TestDocumentSearch(t *testing.T) {
	ctx, store := docsEnv(t)
	a := putDoc(t, store, agentenv.Document{Text: "one\nSetEffort here\nthree\n", Origin: agentenv.Origin{Tool: "bash"}})
	b := putDoc(t, store, agentenv.Document{
		Kind: agentenv.KindSource, Text: "func (a *Agent) SetEffort() {}\n",
		Source: &agentenv.Source{Path: "agent.go", FileLines: 300, StartLine: 232, EndLine: 232},
	})
	// An earlier search repeats its matches, and is not searched again.
	putDoc(t, store, agentenv.Document{Kind: agentenv.KindMatches, Text: "SetEffort", Origin: agentenv.Origin{Tool: "document_search"}})

	r := run(t, ctx, documentSearchTool{}, map[string]any{"pattern": "SetEffort", "context": 1})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, agentenv.Summary(a)+"\n  L1- one\n  L2: SetEffort here\n  L3- three\n")
	assert.Contains(t, r.Content, agentenv.Summary(b)+"\n  L232: func (a *Agent) SetEffort() {}\n")
	require.NotNil(t, r.Document)
	assert.Equal(t, agentenv.KindMatches, r.Document.Kind)
	assert.Equal(t, []string{a.ID, b.ID}, r.Document.Parents)
	require.Len(t, r.Document.Items, 2)
	assert.Equal(t, agentenv.Match{Doc: b.ID, DocLine: 232, Path: "agent.go", Line: 232, Column: 17,
		Text: "func (a *Agent) SetEffort() {}"}, r.Document.Items[1])

	r = run(t, ctx, documentSearchTool{}, map[string]any{"pattern": "three", "ids": []string{b.ID}})
	assert.Contains(t, r.Content, "No matches in 1 document.")
}

func TestDocumentSearchContinues(t *testing.T) {
	ctx, store := docsEnv(t)
	putDoc(t, store, agentenv.Document{Text: numberedText(30)})
	seen := 0
	args := map[string]any{"pattern": "line", "limit": 7}
	for range 10 {
		r := run(t, ctx, documentSearchTool{}, args)
		require.False(t, r.IsError, r.Content)
		seen += strings.Count(r.Content, ": line ")
		m := continuationRe.FindStringSubmatch(r.Content)
		if m == nil {
			break
		}
		assert.Contains(t, r.Document.Partial, "the search stopped at 7 matches")
		args = map[string]any{"pattern": "line", "limit": 7, "continuation": m[1]}
	}
	assert.Equal(t, 30, seen)
}

func TestDocumentList(t *testing.T) {
	ctx, store := docsEnv(t)
	putDoc(t, store, agentenv.Document{Text: "ok", Subject: "Baseline before the fix",
		Origin: agentenv.Origin{Tool: "bash", Operation: "go test ./..."}})
	putDoc(t, store, agentenv.Document{Text: "boom", IsError: true, Origin: agentenv.Origin{Tool: "bash", Operation: "make lint"}})
	putDoc(t, store, agentenv.Document{Kind: agentenv.KindSource, Text: "x\n", Origin: agentenv.Origin{Tool: "read_file"},
		Source: &agentenv.Source{Path: "a.go", FileLines: 1, StartLine: 1, EndLine: 1}})
	tests := []struct {
		name string
		args map[string]any
		want []string
	}{
		{"newest first", map[string]any{}, []string{"d3", "d2", "d1"}},
		{"by tool", map[string]any{"tool": "bash"}, []string{"d2", "d1"}},
		{"by kind", map[string]any{"kind": "source"}, []string{"d3"}},
		{"failures", map[string]any{"errors_only": true}, []string{"d2"}},
		{"by query", map[string]any{"query": "go test"}, []string{"d1"}},
		{"by subject regardless of case", map[string]any{"query": "baseline"}, []string{"d1"}},
	}
	idRe := regexp.MustCompile(`(?m)^(d\d+) · `)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := run(t, ctx, documentListTool{}, tt.args)
			require.False(t, r.IsError, r.Content)
			var got []string
			for _, m := range idRe.FindAllStringSubmatch(r.Content, -1) {
				got = append(got, m[1])
			}
			assert.Equal(t, tt.want, got)
		})
	}

	r := run(t, ctx, documentListTool{}, map[string]any{"limit": 2})
	m := continuationRe.FindStringSubmatch(r.Content)
	require.NotNil(t, m, r.Content)
	r = run(t, ctx, documentListTool{}, map[string]any{"limit": 2, "continuation": m[1]})
	assert.Contains(t, r.Content, "d1 · ")
	assert.NotContains(t, r.Content, "d3 · ")
}

func TestDocumentListLine(t *testing.T) {
	ctx, store := docsEnv(t)
	ran := time.Date(2026, 12, 28, 14, 32, 5, 0, time.Local)
	one := 1
	putDoc(t, store, agentenv.Document{
		Kind: agentenv.KindProcess, Text: "FAIL\n", IsError: true, Subject: "Run the agent tests",
		Process: &agentenv.Process{Command: "go test ./agent/...", State: agentenv.ProcessExited, ExitCode: &one},
		Origin:  agentenv.Origin{Tool: "bash", Operation: "go test ./agent/...", Time: ran},
	})
	r := run(t, ctx, documentListTool{}, map[string]any{})
	require.False(t, r.IsError, r.Content)
	assert.Equal(t, `d1 · "Run the agent tests" · process "go test ./agent/..." exit 1 · 1 line · error · `+
		"Dec 28 14:32:05 · by bash\n[1 listed; no more]\n", r.Content,
		"the line shows the subject and the time, and the command once")
}

func TestDocumentLabel(t *testing.T) {
	ctx, store := docsEnv(t)
	a := putDoc(t, store, agentenv.Document{Text: "PASS", Subject: "run the tests"})
	b := putDoc(t, store, agentenv.Document{Text: "FAIL"})

	r := run(t, ctx, documentLabelTool{}, map[string]any{"ids": []string{a.ID, b.ID}, "subject": "runs before the fix"})
	require.False(t, r.IsError, r.Content)
	for _, id := range []string{a.ID, b.ID} {
		d, err := store.Get("chat", id)
		require.NoError(t, err)
		assert.Equal(t, "runs before the fix", d.Subject)
		assert.Contains(t, r.Content, agentenv.Summary(d))
	}
	list := run(t, ctx, documentListTool{}, map[string]any{"query": "before the fix"})
	assert.Contains(t, list.Content, "[2 listed; no more]")

	r = run(t, ctx, documentLabelTool{}, map[string]any{"ids": []string{a.ID, "d9"}, "subject": ""})
	assert.True(t, r.IsError)
	assert.Contains(t, r.Content, `this conversation has no document "d9"`)
	d, err := store.Get("chat", a.ID)
	require.NoError(t, err)
	assert.Empty(t, d.Subject, "an empty subject removes it, and the known ids are labelled anyway")
	text, _, err := store.ReadBytes("chat", a.ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "PASS", text)
}

func TestDocumentSections(t *testing.T) {
	ctx, store := docsEnv(t)
	d := putDoc(t, store, agentenv.Document{
		Kind: agentenv.KindChangeset,
		Text: "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n",
	})
	r := run(t, ctx, documentSectionsTool{}, map[string]any{"id": d.ID})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "· diff\nL1–6 file a/x b/x\n  L4–6 hunk @@ -1 +1 @@\n")
}

func TestDocumentDiff(t *testing.T) {
	ctx, store := docsEnv(t)
	first := putDoc(t, store, agentenv.Document{Text: "ok  a\nFAIL b\nok  c\n"})
	second := putDoc(t, store, agentenv.Document{Text: "ok  a\nok  b\nok  c\n"})
	r := run(t, ctx, documentDiffTool{}, map[string]any{"a": first.ID, "b": second.ID, "context": 0})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "d1 against d2: +1 -1 in 1 hunk\n")
	assert.Contains(t, r.Content, "@@ -2 +2 @@\n-FAIL b\n+ok  b\n")
	require.NotNil(t, r.Document)
	assert.Equal(t, []string{first.ID, second.ID}, r.Document.Parents)

	r = run(t, ctx, documentDiffTool{}, map[string]any{"a": first.ID, "b": first.ID})
	assert.Contains(t, r.Content, "No differences")
}
