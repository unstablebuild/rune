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

package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/agentenv"
)

// commandOutput is what a command prints for input: many lines, some of
// them Unicode and one very long.
func commandOutput(input string) string {
	var b strings.Builder
	for i := 1; i <= 3000; i++ {
		fmt.Fprintf(&b, "%s line %d — ünïcödé\n", input, i)
		if i == 1500 {
			b.WriteString(strings.Repeat("long", 20_000) + "\n")
		}
	}
	return b.String()
}

func TestDocumentsOutliveCompactionAndReopen(t *testing.T) {
	dir := t.TempDir()
	docs := dialoguemanager.NewOutputStore(dir)
	var runs atomic.Int32
	input := "first"
	cmd := &mockTool{name: "deploy", executeFn: func(context.Context, string) ToolResult {
		runs.Add(1)
		return ToolResult{Content: commandOutput(input)}
	}}
	failed := &mockTool{name: "make", result: ToolResult{Content: "error: boom", IsError: true}}
	short := &mockTool{name: "pwd", result: ToolResult{Content: "/work"}}
	svc := &mockService{responses: []mockResponse{
		toolCallResponse("deploy", `{}`, "c1"),
		toolCallsResponse(call("c2", "make"), call("c3", "pwd")),
		// Providers may repeat a call ID; each result is a document.
		toolCallResponse("pwd", `{}`, "c3"),
		stopResponse("done"),
	}}
	store := newMockStore()
	ag := NewAgent(svc, NewRegistry(cmd, failed, short), noSkills(), store, NoMemory(), Config{
		SystemPrompt: "sys", Documents: docs,
	})
	events := collectEvents(t, ag.Run(t.Context(), "d", "deploy it"))
	require.Empty(t, eventsByType(events, EventError))
	input = "second"

	outputs := map[string]string{}
	for _, ev := range eventsByType(events, EventToolResult) {
		outputs[ev.ToolCallID] += ev.ToolOutput
	}
	deploy, err := docs.ByCall("d", "c1")
	require.NoError(t, err)
	require.Len(t, deploy, 1)
	d1 := deploy[0]
	assert.Contains(t, outputs["c1"], agentenv.ShortenedFooter(d1, estimateTokens(commandOutput("first")), 3001),
		"the model reads a preview that names the document")
	pwds, err := docs.ByCall("d", "c3")
	require.NoError(t, err)
	assert.Len(t, pwds, 2, "a repeated call ID stores each result")
	fails, err := docs.ByCall("d", "c2")
	require.NoError(t, err)
	require.Len(t, fails, 1)
	assert.True(t, fails[0].IsError, "failures are kept too")

	// Compact with the command's result masked.
	dlg, ok := store.getDialogue("d")
	require.True(t, ok)
	csvc := &mockService{responses: []mockResponse{stopResponse("summary")}}
	summarized := slices.Clone(dlg.Messages)
	var masked string
	for i, m := range summarized {
		if m.Role == llmapi.RoleTool && m.ToolCallID == "c1" {
			masked, err = ag.maskedOutput("d", m)
			require.NoError(t, err)
			summarized[i].Content = masked
		}
	}
	_, archivedID, err := CompactDialogue(t.Context(), csvc, llmapi.ModelEntry{}, store, dlg,
		WithSummarizedMessages(summarized))
	require.NoError(t, err)
	var sent strings.Builder
	for _, m := range csvc.requests[0].Messages {
		sent.WriteString(m.Content + "\n")
	}
	assert.Contains(t, sent.String(), agentenv.Trailer(fails[0]),
		"the summarizer sees the ids of the results it summarizes")
	assert.Contains(t, sent.String(), "cite its document id", "and is asked to keep them")
	assert.Contains(t, sent.String(), masked)
	assert.NotContains(t, sent.String(), "first line 1 ", "the masked result is not sent")
	archived, ok := store.getDialogue(archivedID)
	require.True(t, ok)
	assert.Equal(t, dlg.Messages, archived.Messages, "the archive keeps what was masked for the summary")
	assert.True(t, strings.HasPrefix(masked, "["+d1.ID+" masked · process") || strings.HasPrefix(masked, "["+d1.ID+" masked · text"),
		"masking keeps the id, type and provenance: %s", masked)
	id, ok := agentenv.ResultID(masked)
	require.True(t, ok)
	assert.Equal(t, d1.ID, id)

	// Reopen: another store over the same directory, as after a restart.
	reopened := dialoguemanager.NewOutputStore(dir)
	early, err := reopened.ReadLines("d", d1.ID, 1, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"first line 1 — ünïcödé", "first line 2 — ünïcödé"}, early)
	late, err := reopened.ReadLines("d", d1.ID, 3001, 3001)
	require.NoError(t, err)
	assert.Equal(t, []string{"first line 3000 — ünïcödé"}, late)
	text, _, err := reopened.ReadBytes("d", d1.ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, commandOutput("first"), text, "the original bytes, not a second run's")
	res, err := agentenv.Search(reopened, "d", []string{d1.ID}, agentenv.SearchOptions{Pattern: "line 2999 "}, "")
	require.NoError(t, err)
	require.Len(t, res.Hits, 1)
	assert.Equal(t, 3000, res.Hits[0].Line, "found by content, past the long line")
	assert.Equal(t, int32(1), runs.Load(), "nothing ran the command again")

	count, retained, err := reopened.Usage("d")
	require.NoError(t, err)
	assert.Equal(t, 4, count, "one document per result: the command, the failure and both reads")
	full := len(commandOutput("first"))
	assert.Less(t, retained, int64(full+1024), "the store keeps each result once, with little more")
	assert.Less(t, len(outputs["c1"]), shownOutputTokens*4+400, "the preview stays within its budget, however long the output")
	t.Logf("catalog: %d documents, %d bytes kept for a %d-byte output, %d-byte preview", count, retained, full, len(outputs["c1"]))
}

func TestMaskingResults(t *testing.T) {
	docs := dialoguemanager.NewOutputStore(t.TempDir())
	d, err := docs.Put("d", agentenv.Document{Text: "the whole output", Origin: agentenv.Origin{CallID: "run"}})
	require.NoError(t, err)
	msgs := []llmapi.Message{
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{call("run", "bash"), call("page", "document_read")}},
		{Role: llmapi.RoleTool, ToolCallID: "run", Name: "bash",
			Content: "the whole\n" + agentenv.ShortenedFooter(d, 5, 1)},
		// A page of a document gets no document of its own when it is read.
		{Role: llmapi.RoleTool, ToolCallID: "page", Name: "document_read", Content: "L1: a page"},
	}
	ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{Documents: docs})
	for _, tc := range []struct {
		msg  llmapi.Message
		want string
	}{
		{msgs[1], "the whole output"},
		{msgs[2], "L1: a page"},
	} {
		masked, err := ag.maskedOutput("d", tc.msg)
		require.NoError(t, err)
		id, ok := agentenv.ResultID(masked)
		require.True(t, ok, masked)
		text, _, err := docs.ReadBytes("d", id, 0, 0)
		require.NoError(t, err)
		assert.Equal(t, tc.want, text, "a masked result reads back from its document, never a preview of it")
	}
}

func TestMaskToFit(t *testing.T) {
	docs := dialoguemanager.NewOutputStore(t.TempDir())
	d := dialoguemanager.Dialogue{ID: "d", Messages: []llmapi.Message{{Role: llmapi.RoleUser, Content: "task"}}}
	// Providers may repeat a call ID, as the two largest results do.
	for _, r := range []struct{ id, output string }{
		{"c1", strings.Repeat("a", 24_000)},
		{"c2", "small"},
		{"c1", strings.Repeat("b", 32_000)},
		{"c3", strings.Repeat("c", 40_000)},
		{"c4", strings.Repeat("d", 40_000)},
	} {
		doc, err := docs.Put("d", agentenv.Document{Text: r.output, Origin: agentenv.Origin{CallID: r.id}})
		require.NoError(t, err)
		d.Messages = append(d.Messages,
			llmapi.Message{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{call(r.id, "bash")}},
			llmapi.Message{Role: llmapi.RoleTool, ToolCallID: r.id, Content: r.output + "\n" + agentenv.Trailer(doc)})
	}
	original := slices.Clone(d.Messages)
	const a, b = 2, 6 // the indexes of the masked results

	for _, tc := range []struct {
		name      string
		docs      agentenv.Store
		rejection *llmapi.ErrContextWindowExceeded
		want      []int
		wantErr   string
	}{
		{"the largest first", docs, &llmapi.ErrContextWindowExceeded{Count: 1000, Max: 1000}, []int{b}, ""},
		{"then the next, each as its own document", docs,
			&llmapi.ErrContextWindowExceeded{Count: 1200, Max: 1000}, []int{a, b}, ""},
		{"never the two newest", docs,
			&llmapi.ErrContextWindowExceeded{Count: 5000, Max: 1000}, nil, "cannot shed"},
		{"nothing without documents", nil,
			&llmapi.ErrContextWindowExceeded{Count: 1000, Max: 1000}, nil, "not stored as documents"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{Documents: tc.docs})
			got, masked, err := ag.maskToFit(d, "", 1000, 1000, tc.rejection)
			assert.Equal(t, original, d.Messages, "the dialogue is left as it is")
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, len(tc.want), masked)
			for i, m := range got {
				if !slices.Contains(tc.want, i) {
					assert.Equal(t, original[i], m)
					continue
				}
				id, ok := agentenv.ResultID(m.Content)
				require.True(t, ok, m.Content)
				text, _, err := docs.ReadBytes("d", id, 0, 0)
				require.NoError(t, err)
				assert.True(t, strings.HasPrefix(original[i].Content, text), "message %d reads back as another's result", i)
			}
		})
	}
}
