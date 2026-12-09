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
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/agent"
)

const (
	readOutputDefaultLimit = 16_000
	readOutputMaxLimit     = 32_000
)

type readOutputTool struct{}

type readOutputArgs struct {
	ID     string `json:"id"`
	Offset *int   `json:"offset"`
	Limit  *int   `json:"limit"`
}

func newReadOutput() agent.Tool { return readOutputTool{} }

func (readOutputTool) NeedsDeterministicOrder() bool { return false }

func (readOutputTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "read_output",
			Description: "Read the full output of an earlier tool call that was shortened before " +
				"it reached you. A shortened output ends with `[full output: N tokens; read_output " +
				"id=<id>]` or reads `[output masked: N tokens; read_output id=<id>]`. Read it in " +
				"pages: pass the next offset the result reports to continue.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{
						"type":        "string",
						"description": "The tool call id named after read_output id=.",
					},
					"offset": map[string]any{
						"type":        []string{"integer", "null"},
						"description": "Byte offset to start reading at. Defaults to 0.",
					},
					"limit": map[string]any{
						"type": []string{"integer", "null"},
						"description": fmt.Sprintf("Maximum bytes to read. Defaults to %d, at most %d.",
							readOutputDefaultLimit, readOutputMaxLimit),
					},
				},
				"required":             []string{"id", "offset", "limit"},
				"additionalProperties": false,
			},
		},
	}
}

func (readOutputTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args readOutputArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return agent.ToolResult{Content: "error: id is required", IsError: true}
	}
	outputs := agent.OutputsFromContext(ctx)
	if outputs == nil {
		return agent.ToolResult{Content: "error: saved outputs are not available in this session", IsError: true}
	}
	offset, limit := 0, readOutputDefaultLimit
	if args.Offset != nil {
		offset = max(*args.Offset, 0)
	}
	if args.Limit != nil && *args.Limit > 0 {
		limit = min(*args.Limit, readOutputMaxLimit)
	}
	content, total, err := outputs.Read(agent.DialogueIDFromContext(ctx), id, offset, limit)
	if errors.Is(err, fs.ErrNotExist) {
		return agent.ToolResult{Content: fmt.Sprintf("error: no saved output for id %q", id), IsError: true}
	}
	if err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: %v", err), IsError: true}
	}
	start := min(offset, total)
	end := start + len(content)
	footer := fmt.Sprintf("[bytes %d-%d of %d; end of output]", start, end, total)
	if end < total {
		footer = fmt.Sprintf("[bytes %d-%d of %d; next offset=%d]", start, end, total, end)
	}
	return agent.ToolResult{Content: content + "\n" + footer}
}

func (readOutputTool) Summary(arguments string) string {
	var args readOutputArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return args.ID
}
