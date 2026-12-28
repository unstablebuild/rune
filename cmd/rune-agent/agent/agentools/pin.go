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
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/agentenv"
)

type pinTool struct{}

type pinArgs struct {
	ID *string `json:"id"`
}

func newPin() agent.Tool { return pinTool{} }

func (pinTool) NeedsDeterministicOrder() bool { return true }

// ResultKind implements agent.ResultKinder.
func (pinTool) ResultKind() agentenv.Kind { return agentenv.KindControl }

func (pinTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "pin",
			Description: "Pin a tool call so that compaction keeps it and its output verbatim. " +
				"Pin an output you will need exactly, such as a failing test's log or a spec " +
				"you are implementing.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{
						"type":        []string{"string", "null"},
						"description": "The tool call id to pin. Defaults to the latest tool result.",
					},
				},
				"required":             []string{"id"},
				"additionalProperties": false,
			},
		},
	}
}

func (pinTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args pinArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	host := agent.PolicyHostFromContext(ctx)
	if host == nil {
		return agent.ToolResult{Content: "error: pinning is not available in this session", IsError: true}
	}
	conv := agent.Conversation(ctx)
	var id string
	if args.ID != nil {
		id = strings.TrimSpace(*args.ID)
	}
	if id == "" {
		id = lastToolResult(conv)
		if id == "" {
			return agent.ToolResult{Content: "error: there is no tool result to pin", IsError: true}
		}
	} else if name := toolCallName(conv, id); name == "" {
		return agent.ToolResult{Content: fmt.Sprintf("error: no tool call with id %q", id), IsError: true}
	}
	if err := host.Pin(id); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: %v", err), IsError: true}
	}
	return agent.ToolResult{Content: fmt.Sprintf("Pinned %s (%s).", id, toolCallName(conv, id))}
}

func (pinTool) Summary(arguments string) string {
	var args pinArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || args.ID == nil {
		return ""
	}
	return *args.ID
}

// lastToolResult returns the tool call id of the latest tool result in
// conv.
func lastToolResult(conv []llmapi.Message) string {
	for i := len(conv) - 1; i >= 0; i-- {
		if conv[i].Role == llmapi.RoleTool && conv[i].ToolCallID != "" {
			return conv[i].ToolCallID
		}
	}
	return ""
}

// toolCallName returns the tool name of the call id in conv, empty when
// conv has no such call.
func toolCallName(conv []llmapi.Message, id string) string {
	for _, m := range conv {
		for _, tc := range m.ToolCalls {
			if tc.ID == id {
				return tc.Function.Name
			}
		}
	}
	return ""
}
