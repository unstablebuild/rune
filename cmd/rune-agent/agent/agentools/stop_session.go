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
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/agentenv"
)

// stopGrace is how long a stopped command has to end before it is killed.
const stopGrace = 3 * time.Second

type stopSessionTool struct {
	mgr *SessionManager
}

type stopSessionArgs struct {
	SessionID int `json:"session_id"`
}

// NewStopSession creates a stop_session tool that ends a running session
// of exec_command that the conversation started.
func NewStopSession(mgr *SessionManager) agent.Tool {
	return &stopSessionTool{mgr: mgr}
}

func (t *stopSessionTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "stop_session",
			Description: "Stops a running unified exec session that this conversation started: " +
				"SIGTERM, then SIGKILL if it has not ended after a few seconds. Returns its output and " +
				"how it ended; its document keeps all of it.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"session_id": map[string]any{
						"type":        "number",
						"description": "Identifier of the running unified exec session.",
					},
				},
				"required":             []string{"session_id"},
				"additionalProperties": false,
			},
		},
	}
}

func (t *stopSessionTool) Summary(arguments string) string {
	var args stopSessionArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return fmt.Sprintf("stop session %d", args.SessionID)
}

func (t *stopSessionTool) NeedsDeterministicOrder() bool { return true }

// ResultKind implements agent.ResultKinder.
func (t *stopSessionTool) ResultKind() agentenv.Kind { return agentenv.KindProcess }

func (t *stopSessionTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args stopSessionArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	sess, errRes := ownedSession(ctx, t.mgr, args.SessionID)
	if errRes != nil {
		return *errRes
	}
	t.mgr.Stop(sess, stopGrace)
	return sessionResult(sess)
}
