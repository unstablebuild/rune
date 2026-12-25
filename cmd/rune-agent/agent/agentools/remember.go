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
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/llm/llmmemory"
)

const (
	rememberDefaultLimit = 8
	rememberMaxLimit     = 20
	// rememberStrongMin is how many results remember wants, with one of
	// them strong, before it stops suggesting remember_deeply.
	rememberStrongMin = 3
)

type rememberTool struct {
	searcher  searchapi.Searcher
	fs        workspaceapi.FileSystem
	memoryDir string
}

type rememberArgs struct {
	Query    string `json:"query"`
	Category string `json:"category"`
	Limit    *int   `json:"limit"`
}

// NewRemember returns the remember tool, which searches the memories of the
// memory module in memoryDir by meaning and words.
func NewRemember(searcher searchapi.Searcher, fs workspaceapi.FileSystem, memoryDir string) agent.Tool {
	return &rememberTool{searcher: searcher, fs: fs, memoryDir: memoryDir}
}

func (t *rememberTool) NeedsDeterministicOrder() bool { return false }

func (t *rememberTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "remember",
			Description: `Search the memories you have built from past conversations with the user: their
preferences, decisions, designs, and bugs and how they were fixed. Describe what
you want to recall in plain words ("how the user wants commit messages written",
"why plan approvals are stored out of band"). Returns the best-matching memories,
best first, each with its ID, categories, confidence and the conversation it came
from. Memories are summaries. Use remember_deeply to search the conversations
themselves, and recall_conversation to read the conversation a memory came from.`,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "What to recall, in plain words.",
					},
					"category": map[string]any{
						"type":        "string",
						"description": `Only memories of this category, such as "user-preference" or "bug-fix".`,
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": fmt.Sprintf("Most memories to return (default %d, at most %d).", rememberDefaultLimit, rememberMaxLimit),
					},
				},
				"required":             []string{"query"},
				"additionalProperties": false,
			},
		},
	}
}

func (t *rememberTool) Summary(arguments string) string {
	var args rememberArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return args.Query
}

func (t *rememberTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args rememberArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	if strings.TrimSpace(args.Query) == "" {
		return agent.ToolResult{Content: "error: query is required", IsError: true}
	}
	if !memory.Available(t.fs, t.memoryDir) {
		return agent.ToolResult{Content: "There are no memories yet. Rune Agent makes them from past " +
			"conversations when the user runs `agent dream` or `agent retro`. Use remember_deeply " +
			"to search the conversations themselves."}
	}
	limit := clampLimit(args.Limit, rememberDefaultLimit, rememberMaxLimit)
	ask := limit
	if args.Category != "" {
		ask = 3 * limit
	}

	it, st, err := t.searcher.SearchDirectory(ctx, memory.Directory(t.memoryDir),
		searchapi.SemanticRequest{Query: args.Query, Meaning: true, Limit: ask})
	if errors.Is(err, searchapi.ErrUnsupported) {
		return agent.ToolResult{Content: fmt.Sprintf("remember is unavailable here: %v", err)}
	}
	if err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: search memories: %v", err), IsError: true}
	}
	defer func() { _ = it.Close() }()

	var blocks []string
	strong := false
	for len(blocks) < limit {
		hit, ok := it.Next(ctx)
		if !ok {
			break
		}
		data, err := readFile(t.fs, filepath.Join(t.memoryDir, filepath.FromSlash(hit.Path)))
		if err != nil {
			slog.Debug("remember: read memory", "path", hit.Path, "error", err)
			continue
		}
		m, err := llmmemory.Parse(filepath.Base(hit.Path), data)
		if err != nil {
			continue
		}
		if args.Category != "" && !slices.Contains(m.Categories, args.Category) {
			continue
		}
		blocks = append(blocks, formatRecalledMemory(m))
		strong = strong || (hit.KeywordRank >= 1 && hit.KeywordRank <= 3) || hit.Z >= 3
	}
	if err := it.Err(); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: search memories: %v", err), IsError: true}
	}

	var b strings.Builder
	if len(blocks) == 0 {
		b.WriteString("No matching memories.")
	} else {
		b.WriteString(strings.Join(blocks, "\n\n"))
	}
	if st.Message != "" {
		fmt.Fprintf(&b, "\n\n(%s)", st.Message)
	}
	if len(blocks) < rememberStrongMin || !strong {
		b.WriteString("\n\nTIP: If these are not what you're looking for, try remember_deeply, " +
			"which searches all past conversations.")
	}
	return agent.ToolResult{Content: b.String()}
}

// formatRecalledMemory writes m as <memory-context> does, so that its ID
// can be passed to recall_conversation, with its confidence and source.
func formatRecalledMemory(m llmmemory.Memory) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] ", m.ID)
	tags := strings.Join(m.Categories, ", ")
	if m.Confidence != "" {
		tags = strings.TrimPrefix(tags+" · "+m.Confidence, " · ")
	}
	if tags != "" {
		fmt.Fprintf(&b, "(%s) ", tags)
	}
	b.WriteString(m.Content)
	switch {
	case m.ClaudeSource:
		fmt.Fprintf(&b, "\n  from Claude Code conversation %s", m.Source)
	case m.Source != "":
		fmt.Fprintf(&b, "\n  from conversation %s", m.Source)
	}
	return b.String()
}

// clampLimit returns limit, or def when it is unset or below 1, at most
// maxLimit.
func clampLimit(limit *int, def, maxLimit int) int {
	if limit == nil || *limit < 1 {
		return min(def, maxLimit)
	}
	return min(*limit, maxLimit)
}
