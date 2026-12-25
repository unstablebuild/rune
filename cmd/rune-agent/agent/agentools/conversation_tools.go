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
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	sdkiterator "github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/llm/llmconversation"
)

// conversationAuditPrefix is the key prefix used for audit entries in
// the dialogue store. Duplicated here because llmapi.auditKeyPrefix is
// unexported.
const conversationAuditPrefix = "audit:"

const (
	searchConversationsDefaultLimit = 50
	searchConversationsMaxLimit     = 200
	searchConversationsPerFile      = 5
	// matchTextLimit is the most runes of a matching line shown.
	matchTextLimit = 300
)

type listConversationsTool struct {
	store          dialoguemanager.Store
	transcriptsDir string
}

func (t *listConversationsTool) NeedsDeterministicOrder() bool { return false }

func (t *listConversationsTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "list_conversations",
			Description: `List past user to agent conversations.

Returns a table with conversation ID, workspace, transcript path, and last
updated time for each stored conversation. Each transcript is a Markdown file
of the conversation, tool calls and their shortened output included: read_file
it with an offset and limit. Use search_conversations to find exact names,
errors or code across all conversations, and remember_deeply to search them by
meaning.`,
			Parameters: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
	}
}

func (t *listConversationsTool) Summary(_ string) string {
	return ""
}

func (t *listConversationsTool) Execute(ctx context.Context, _ string) agent.ToolResult {
	it, err := t.store.List(ctx)
	if err != nil {
		return agent.ToolResult{
			Content: fmt.Sprintf("error: %v", err),
			IsError: true,
		}
	}
	headers, err := sdkiterator.ToSlice(ctx, it)
	_ = it.Close()
	if err != nil {
		return agent.ToolResult{
			Content: fmt.Sprintf("error: %v", err),
			IsError: true,
		}
	}

	var sb strings.Builder
	count := 0
	for _, h := range headers {
		if strings.HasPrefix(h.ID, conversationAuditPrefix) {
			continue
		}
		if count > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "%s  workspace=%s  path=%s  updated=%s",
			h.ID, h.WorkspaceURI, filepath.Join(t.transcriptsDir, dialoguemanager.TranscriptName(h.ID)),
			h.UpdatedAt.Format("2006-01-02T15:04:05Z"))
		count++
	}

	if count == 0 {
		return agent.ToolResult{Content: "No conversations found."}
	}
	return agent.ToolResult{Content: sb.String()}
}

type searchConversationsTool struct {
	searcher       searchapi.Searcher
	store          dialoguemanager.Store
	fs             workspaceapi.FileSystem
	transcriptsDir string
}

type searchConversationsArgs struct {
	Pattern            string `json:"pattern"`
	IgnoreCase         bool   `json:"ignore_case"`
	Conversation       string `json:"conversation"`
	Limit              *int   `json:"limit"`
	MaxPerConversation *int   `json:"max_per_conversation"`
}

func (t *searchConversationsTool) NeedsDeterministicOrder() bool { return false }

func (t *searchConversationsTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "search_conversations",
			Description: `Search all your past conversations with the user by regular expression, line by
line, including tool calls and their (shortened) output. Use it for exact names,
error messages, paths, commands and code; use remember_deeply to search by
meaning. Returns matching lines grouped by conversation, each with its line
number and the message it belongs to. Each conversation is a Markdown transcript
file: read_file its path with an offset to read around a match. The current
conversation is excluded.`,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pattern": map[string]any{
						"type":        "string",
						"description": "Go RE2 regular expression matched against each transcript line.",
					},
					"ignore_case": map[string]any{
						"type":        "boolean",
						"description": "Match case-insensitively (default false).",
					},
					"conversation": map[string]any{
						"type":        "string",
						"description": "Only this conversation and its archived copies.",
					},
					"limit": map[string]any{
						"type": "integer",
						"description": fmt.Sprintf("Most matching lines to return (default %d, at most %d).",
							searchConversationsDefaultLimit, searchConversationsMaxLimit),
					},
					"max_per_conversation": map[string]any{
						"type":        "integer",
						"description": fmt.Sprintf("Most matching lines from one conversation (default %d).", searchConversationsPerFile),
					},
				},
				"required":             []string{"pattern"},
				"additionalProperties": false,
			},
		},
	}
}

func (t *searchConversationsTool) Summary(arguments string) string {
	var args searchConversationsArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return args.Pattern
}

func (t *searchConversationsTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args searchConversationsArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	if args.Pattern == "" {
		return agent.ToolResult{Content: "error: pattern is required", IsError: true}
	}
	if _, err := regexp.Compile(args.Pattern); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid regex: %v", err), IsError: true}
	}
	limit := clampLimit(args.Limit, searchConversationsDefaultLimit, searchConversationsMaxLimit)
	req := searchapi.RegexpRequest{
		Pattern:    args.Pattern,
		IgnoreCase: args.IgnoreCase,
		Limit:      limit,
		MaxPerFile: clampLimit(args.MaxPerConversation, searchConversationsPerFile, limit),
	}
	if args.Conversation != "" {
		roots, err := conversationRoots(ctx, t.store, args.Conversation)
		if err != nil {
			return agent.ToolResult{Content: fmt.Sprintf("error: %v", err), IsError: true}
		}
		req.Roots = roots
	}

	it, err := t.searcher.RegexpSearchDirectory(ctx, dialoguemanager.TranscriptsSearchDirectory(t.transcriptsDir), req)
	if errors.Is(err, searchapi.ErrUnsupported) {
		return agent.ToolResult{Content: fmt.Sprintf("search_conversations is unavailable here: %v", err)}
	}
	if err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: search conversations: %v", err), IsError: true}
	}
	results, err := sdkiterator.ToSlice(ctx, it)
	_ = it.Close()
	if err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: search conversations: %v", err), IsError: true}
	}

	current := agent.DialogueIDFromContext(ctx)
	var blocks []string
	for start := 0; start < len(results); {
		end := start
		for end < len(results) && results[end].Path == results[start].Path {
			end++
		}
		if block, ok := t.conversationMatches(results[start:end], current); ok {
			blocks = append(blocks, block)
		}
		start = end
	}
	if len(blocks) == 0 {
		return agent.ToolResult{Content: "No matching lines in past conversations."}
	}
	out := strings.Join(blocks, "\n\n")
	if len(results) >= limit {
		out += "\n\n(more matches: narrow the pattern or pass conversation)"
	}
	return agent.ToolResult{Content: out}
}

// conversationMatches renders the matches in one transcript, attributing
// each line to its message; false for the current conversation or a file
// that is not a transcript.
func (t *searchConversationsTool) conversationMatches(matches []searchapi.RegexpResult, current string) (string, bool) {
	path := filepath.Join(t.transcriptsDir, filepath.FromSlash(matches[0].Path))
	f, err := t.fs.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return "", false
	}
	h, msgs, err := llmconversation.ReadTranscript(f)
	_ = f.Close()
	if err != nil || h.ID == current {
		return "", false
	}
	var b strings.Builder
	b.WriteString(conversationHeading(h, path))
	for _, m := range matches {
		where := "header"
		if msg, ok := llmconversation.MessageAt(msgs, m.Line); ok {
			where = fmt.Sprintf("%d %s", msg.N, msg.Role)
			if msg.Tool != "" {
				where += " " + msg.Tool
			}
		}
		fmt.Fprintf(&b, "\nL%d [%s]: %s", m.Line, where, matchText(m))
	}
	return b.String(), true
}

// matchText cuts a matching line to matchTextLimit runes around its first
// match.
func matchText(m searchapi.RegexpResult) string {
	runes := []rune(m.Text)
	if len(runes) <= matchTextLimit {
		return m.Text
	}
	at := 0
	if len(m.Spans) > 0 {
		at = len([]rune(m.Text[:min(m.Spans[0][0], len(m.Text))]))
	}
	start := min(max(at-matchTextLimit/3, 0), len(runes)-matchTextLimit)
	text := string(runes[start : start+matchTextLimit])
	if start > 0 {
		text = "…" + text
	}
	if start+matchTextLimit < len(runes) {
		text += "…"
	}
	return text
}
