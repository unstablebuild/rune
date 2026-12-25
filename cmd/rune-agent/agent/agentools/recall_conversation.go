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
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/llm/llmconversation"
	"unstable.build/rune/internal/llm/llmmemory"
)

// recallLimit is the most runes of a conversation recall_conversation
// shows.
const recallLimit = 16000

type recallConversationTool struct {
	fs             workspaceapi.FileSystem
	store          dialoguemanager.Store
	memoryPath     string
	transcriptsDir string
}

type recallConversationArgs struct {
	MemoryID string `json:"memory_id"`
}

// NewRecallConversation returns a tool that shows the conversation a memory
// of the module in memoryPath came from, without its tool output.
func NewRecallConversation(
	fs workspaceapi.FileSystem, store dialoguemanager.Store, memoryPath, transcriptsDir string,
) agent.Tool {
	return &recallConversationTool{fs: fs, store: store, memoryPath: memoryPath, transcriptsDir: transcriptsDir}
}

func (t *recallConversationTool) NeedsDeterministicOrder() bool { return false }

func (t *recallConversationTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "recall_conversation",
			Description: `Show the conversation a memory came from, without tool output.

Use this when a memory, from <memory-context> or remember, is too terse and you
need the discussion behind it. Pass the memory ID shown in brackets (e.g.
"[handler-refactor]" → memory_id = "handler-refactor"). Long conversations are
cut short; the heading gives the transcript path to read_file the rest, tool
output included.`,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"memory_id": map[string]any{
						"type":        "string",
						"description": "The ID of the memory whose source conversation to show.",
					},
				},
				"required":             []string{"memory_id"},
				"additionalProperties": false,
			},
		},
	}
}

func (t *recallConversationTool) Summary(arguments string) string {
	var args recallConversationArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return args.MemoryID
}

func (t *recallConversationTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args recallConversationArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{
			Content: fmt.Sprintf("error: invalid arguments: %v", err),
			IsError: true,
		}
	}
	if args.MemoryID == "" {
		return agent.ToolResult{
			Content: "error: memory_id is required",
			IsError: true,
		}
	}

	_, m, err := llmmemory.Find(DirFS(t.fs, t.memoryPath), args.MemoryID)
	if errors.Is(err, fs.ErrNotExist) {
		return agent.ToolResult{Content: fmt.Sprintf("Memory %s not found.", args.MemoryID)}
	}
	if err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: find memory %s: %v", args.MemoryID, err), IsError: true}
	}
	switch {
	case m.Source == "":
		return agent.ToolResult{Content: fmt.Sprintf(
			"Memory %s does not say which conversation it came from.", m.ID)}
	case m.ClaudeSource:
		return agent.ToolResult{Content: fmt.Sprintf(
			"Memory %s came from Claude Code conversation %s, which recall_conversation cannot read.",
			m.ID, m.Source)}
	}

	d, err := t.store.Get(ctx, m.Source)
	if errors.Is(err, storageapi.ErrNotFound) {
		return agent.ToolResult{Content: fmt.Sprintf(
			"The conversation %s that memory %s came from was deleted.", m.Source, m.ID)}
	}
	if err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: get conversation %s: %v", m.Source, err), IsError: true}
	}

	heading := conversationHeading(llmconversation.TranscriptHeader{
		ID: d.ID, Workspace: d.WorkspaceURI, Updated: d.UpdatedAt,
	}, filepath.Join(t.transcriptsDir, dialoguemanager.TranscriptName(d.ID)))
	return agent.ToolResult{Content: heading + "\n\n" + renderConversation(llmconversation.FromLLM(d.Messages), d.ID)}
}

// renderConversation renders msgs without tool output, up to recallLimit
// runes, saying how many messages were left out and how to find them.
func renderConversation(msgs []llmconversation.Message, id string) string {
	var b strings.Builder
	runes := 0
	for i := range msgs {
		part := llmconversation.Render(msgs, i+1, i+1)
		if part == "" {
			continue
		}
		n := len([]rune(part)) + 1
		if runes+n > recallLimit {
			left := 0
			for j := i; j < len(msgs); j++ {
				if llmconversation.Render(msgs, j+1, j+1) != "" {
					left++
				}
			}
			fmt.Fprintf(&b, "\n… %d more messages. Use remember_deeply with conversation=%s to find a part.", left, id)
			break
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(part)
		runes += n
	}
	return b.String()
}
