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
)

type policyTool struct{}

type policyArgs struct {
	Action string  `json:"action"`
	Source *string `json:"source"`
}

func newPolicy() agent.Tool { return policyTool{} }

func (policyTool) NeedsDeterministicOrder() bool { return true }

func (policyTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "policy",
			Description: "Show or load this chat's turn policy: Starlark hooks that decide when " +
				"the conversation is compacted, what survives compaction, how large tool outputs " +
				"are shortened, the reasoning effort and whether you may stop. Write one when the " +
				"task is long, compaction loses context you still need, or tool outputs flood the " +
				"context. Call show before writing one: it returns the reference. A loaded policy " +
				"is checked first; a rejection returns a counterexample to repair. It takes effect " +
				"after the current tool calls.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{
						"type":        "string",
						"enum":        []string{"show", "load"},
						"description": "show returns the active policy and the reference for writing one; load stages a new version.",
					},
					"source": map[string]any{
						"type": []string{"string", "null"},
						"description": "For load: the Starlark source. Hooks it does not define " +
							"keep their current definition.",
					},
				},
				"required":             []string{"action", "source"},
				"additionalProperties": false,
			},
		},
	}
}

func (policyTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args policyArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	host := agent.PolicyHostFromContext(ctx)
	if host == nil {
		return agent.ToolResult{Content: "error: turn policies are not available in this session", IsError: true}
	}
	switch args.Action {
	case "show":
		version, source := host.Show()
		if source == "" {
			return agent.ToolResult{Content: fmt.Sprintf("v%d: the default policy is active.\n\n%s",
				version, agent.PolicyReference)}
		}
		return agent.ToolResult{Content: fmt.Sprintf("Active policy v%d:\n```python\n%s\n```\n\n%s",
			version, strings.TrimRight(source, "\n"), agent.PolicyReference)}
	case "load":
		if args.Source == nil || strings.TrimSpace(*args.Source) == "" {
			return agent.ToolResult{Content: "error: load needs source", IsError: true}
		}
		version, hooks, err := host.Propose(*args.Source)
		if err != nil {
			return agent.ToolResult{Content: fmt.Sprintf("error: policy rejected: %v", err), IsError: true}
		}
		return agent.ToolResult{Content: fmt.Sprintf("staged v%d (hooks: %s); applies after this tool batch",
			version, strings.Join(hooks, ", "))}
	default:
		return agent.ToolResult{Content: fmt.Sprintf("error: unknown action %q; use show or load", args.Action), IsError: true}
	}
}

func (policyTool) Summary(arguments string) string {
	var args policyArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return args.Action
}
