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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	sdkiterator "github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/llm/llmconversation"
)

const (
	rememberDeeplyDefaultLimit = 5
	rememberDeeplyMaxLimit     = 20
	// exchangeLimit is the most runes of one exchange remember_deeply shows.
	exchangeLimit = 4000
)

// conversationsDirectory is the transcripts directory as the searcher
// indexes it.
func conversationsDirectory(transcriptsDir string) searchapi.Directory {
	return searchapi.Directory{
		Path:   transcriptsDir,
		Format: llmconversation.SearchFormat,
		Title:  "your past conversations with Rune Agent",
	}
}

type rememberDeeplyTool struct {
	searcher       searchapi.Searcher
	store          dialoguemanager.Store
	fs             workspaceapi.FileSystem
	transcriptsDir string
}

type rememberDeeplyArgs struct {
	Query        string `json:"query"`
	Conversation string `json:"conversation"`
	Limit        *int   `json:"limit"`
}

func (t *rememberDeeplyTool) NeedsDeterministicOrder() bool { return false }

func (t *rememberDeeplyTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "remember_deeply",
			Description: `Search all your past conversations with the user by meaning and words. Try
remember first: memories are shorter and answer most questions. Use this when
they don't, or to find the exact discussion behind a memory by passing its
conversation. Describe what you want to recall in plain words ("how we decided to
store plan approvals", "the scrollbar flicker bug"), not keywords or regular
expressions; use search_conversations for exact names, errors and code. Returns
the best-matching exchanges, best first, each with its conversation ID,
workspace, last update, and transcript path and line range, then the exchange
itself with tool output collapsed (read_file the transcript to see it). The
current conversation is excluded. Conversations changed in the last few minutes
may show an earlier version. The first use may ask the user to index their
conversations and wait while Rune indexes them.`,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "What to recall, in plain words.",
					},
					"conversation": map[string]any{
						"type":        "string",
						"description": "Only this conversation and its archived copies.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": fmt.Sprintf("Most exchanges to return (default %d, at most %d).", rememberDeeplyDefaultLimit, rememberDeeplyMaxLimit),
					},
				},
				"required":             []string{"query"},
				"additionalProperties": false,
			},
		},
	}
}

func (t *rememberDeeplyTool) Summary(arguments string) string {
	var args rememberDeeplyArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return args.Query
}

func (t *rememberDeeplyTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args rememberDeeplyArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	if strings.TrimSpace(args.Query) == "" {
		return agent.ToolResult{Content: "error: query is required", IsError: true}
	}
	limit := clampLimit(args.Limit, rememberDeeplyDefaultLimit, rememberDeeplyMaxLimit)
	req := searchapi.SemanticRequest{Query: args.Query, Meaning: true, Limit: 2 * limit}
	if args.Conversation != "" {
		roots, err := conversationRoots(ctx, t.store, args.Conversation)
		if err != nil {
			return agent.ToolResult{Content: fmt.Sprintf("error: %v", err), IsError: true}
		}
		req.Roots = roots
	}

	it, st, err := t.searcher.SearchDirectory(ctx, conversationsDirectory(t.transcriptsDir), req)
	switch {
	case errors.Is(err, searchapi.ErrNoIndex):
		return agent.ToolResult{Content: "Past conversations are not indexed by meaning: the user " +
			"declined or setup failed. Do not ask about indexing. Use search_conversations to " +
			"search them by regular expression."}
	case errors.Is(err, searchapi.ErrUnsupported):
		return agent.ToolResult{Content: fmt.Sprintf("remember_deeply is unavailable here: %v", err)}
	case err != nil:
		return agent.ToolResult{Content: fmt.Sprintf("error: search conversations: %v", err), IsError: true}
	}
	blocks, err := t.exchanges(ctx, it, limit)
	if err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: search conversations: %v", err), IsError: true}
	}

	var b strings.Builder
	if len(blocks) == 0 {
		b.WriteString("No matching past conversations.")
	} else {
		b.WriteString(strings.Join(blocks, "\n\n"))
	}
	if st.Message != "" {
		fmt.Fprintf(&b, "\n\n(%s)", st.Message)
	}
	if st.WordsOnly || st.Indexing {
		b.WriteString("\n\nTIP: For exact names, errors or code, search_conversations searches " +
			"all past conversations by regular expression.")
	}
	return agent.ToolResult{Content: b.String()}
}

// exchanges renders up to limit hits, leaving out the current conversation
// and exchanges an earlier hit already showed.
func (t *rememberDeeplyTool) exchanges(
	ctx context.Context, it sdkiterator.Iterator[searchapi.SemanticResult], limit int,
) ([]string, error) {
	defer func() { _ = it.Close() }()
	current := agent.DialogueIDFromContext(ctx)
	seen := make(map[uint64]bool)
	var blocks []string
	for len(blocks) < limit {
		hit, ok := it.Next(ctx)
		if !ok {
			break
		}
		path := filepath.Join(t.transcriptsDir, filepath.FromSlash(hit.Path))
		data, err := readFile(t.fs, path)
		if err != nil {
			slog.Debug("remember_deeply: read transcript", "path", path, "error", err)
			continue
		}
		h, msgs, err := llmconversation.ReadTranscript(bytes.NewReader(data))
		if err != nil || h.ID == current {
			continue
		}
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		first, last := max(hit.Loc, 1), min(max(hit.LocEnd, hit.Loc), len(lines))
		text, fp := renderExchange(lines, msgs, first, last)
		if fp != 0 && seen[fp] {
			continue
		}
		seen[fp] = true
		blocks = append(blocks, fmt.Sprintf("%s:%d-%d\n%s",
			conversationHeading(h, path), first, last, llmconversation.Cut(text, exchangeLimit)))
	}
	return blocks, it.Err()
}

// renderExchange writes transcript lines first..last, each tool section as
// one line saying where its output is, and fingerprints the exchange by its
// first user message and first assistant text, so that the same exchange
// in a fork or an archived copy prints the same; 0 when it has neither.
func renderExchange(lines []string, msgs []llmconversation.TranscriptMessage, first, last int) (string, uint64) {
	var b strings.Builder
	var user, assistant []string
	for i := first; i <= last; {
		m, ok := messageAt(msgs, i)
		if !ok {
			if len(msgs) > 0 && i > msgs[0].First {
				b.WriteString(lines[i-1] + "\n")
			}
			i++
			continue
		}
		if m.Role == string(llmapi.RoleTool) {
			fmt.Fprintf(&b, "(%s output, lines %d–%d)\n", m.Tool, m.First, m.Last)
			i = m.Last + 1
			continue
		}
		end := min(m.Last, last)
		section := lines[i-1 : end]
		b.WriteString(strings.Join(section, "\n") + "\n")
		body := section
		if i == m.First {
			body = section[1:]
		}
		switch {
		case m.Role == string(llmapi.RoleUser) && user == nil:
			user = body
		case m.Role == string(llmapi.RoleAssistant) && assistant == nil && user != nil && hasText(body):
			assistant = body
		}
		i = end + 1
	}
	text := strings.TrimRight(b.String(), "\n")
	if user == nil && assistant == nil {
		return text, 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join(user, "\n")))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.Join(assistant, "\n")))
	return text, h.Sum64()
}

// hasText reports whether an assistant section says something besides its
// tool calls, which a transcript writes as "→ tool …" lines.
func hasText(body []string) bool {
	for _, l := range body {
		if strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "→ ") {
			return true
		}
	}
	return false
}

// messageAt returns the message whose section holds transcript line n.
func messageAt(msgs []llmconversation.TranscriptMessage, n int) (llmconversation.TranscriptMessage, bool) {
	for _, m := range msgs {
		if m.First <= n && n <= m.Last {
			return m, true
		}
	}
	return llmconversation.TranscriptMessage{}, false
}

// conversationHeading introduces a transcript in tool output.
func conversationHeading(h llmconversation.TranscriptHeader, path string) string {
	return fmt.Sprintf("## %s · %s · updated %s · %s",
		h.ID, h.Workspace, h.Updated.UTC().Format("2006-01-02T15:04:05Z"), path)
}

// conversationRoots returns the transcript names of conversation id and of
// the archived copies the store holds.
func conversationRoots(ctx context.Context, store dialoguemanager.Store, id string) ([]string, error) {
	roots := []string{dialoguemanager.TranscriptName(id)}
	it, err := store.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer func() { _ = it.Close() }()
	base := agent.ArchivedID(id)
	for {
		h, ok := it.Next(ctx)
		if !ok {
			break
		}
		if h.ID == id {
			continue
		}
		if rest, ok := strings.CutPrefix(h.ID, base); ok && (rest == "" || isArchiveNumber(rest)) {
			roots = append(roots, dialoguemanager.TranscriptName(h.ID))
		}
	}
	if err := it.Err(); err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	return roots, nil
}

// isArchiveNumber reports whether s is the "-N" NextArchivedID appends.
func isArchiveNumber(s string) bool {
	digits, ok := strings.CutPrefix(s, "-")
	return ok && digits != "" && strings.Trim(digits, "0123456789") == ""
}
