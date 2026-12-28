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

type markSubtaskTool struct{}

type markSubtaskArgs struct {
	Note string `json:"note"`
}

func newMarkSubtask() agent.Tool { return markSubtaskTool{} }

func (markSubtaskTool) NeedsDeterministicOrder() bool { return true }

// ResultKind implements agent.ResultKinder.
func (markSubtaskTool) ResultKind() agentenv.Kind { return agentenv.KindControl }

func (markSubtaskTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "mark_subtask",
			Description: "Mark the start of a new subtask. Tool calls before the mark belong to " +
				"finished subtasks, which the turn policy can compact more aggressively.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"note": map[string]any{
						"type":        "string",
						"description": "A short description of the subtask that starts now.",
					},
				},
				"required":             []string{"note"},
				"additionalProperties": false,
			},
		},
	}
}

func (markSubtaskTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args markSubtaskArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	note := strings.TrimSpace(args.Note)
	if note == "" {
		return agent.ToolResult{Content: "error: note is required", IsError: true}
	}
	host := agent.PolicyHostFromContext(ctx)
	if host == nil {
		return agent.ToolResult{Content: "error: subtask marks are not available in this session", IsError: true}
	}
	if err := host.Mark(note); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: %v", err), IsError: true}
	}
	return agent.ToolResult{Content: "Subtask started: " + note}
}

func (markSubtaskTool) Summary(arguments string) string {
	var args markSubtaskArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return args.Note
}
