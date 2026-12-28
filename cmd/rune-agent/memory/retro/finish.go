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

package retro

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/memory/dream"
	"unstable.build/rune/internal/agentenv"
)

type finishTool struct {
	exec     workspaceapi.Executor
	storage  storageapi.Service
	dataPath string
	now      func() time.Time
}

// NewFinish returns finish_retrospective, which verifies the memory module
// in dataPath, commits it, and records in storage that the retrospective
// is over, so that the next one starts from here.
func NewFinish(exec workspaceapi.Executor, storage storageapi.Service, dataPath string) agent.Tool {
	return &finishTool{exec: exec, storage: storage, dataPath: dataPath, now: time.Now}
}

func (t *finishTool) NeedsDeterministicOrder() bool { return true }

// ResultKind implements agent.ResultKinder.
func (t *finishTool) ResultKind() agentenv.Kind { return agentenv.KindControl }

func (t *finishTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "finish_retrospective",
			Description: `Finish the retrospective once the user is done: run the memory module's tests,
commit the memories changed, and record the retrospective so that the next one
covers what happens after it. When the tests fail, it returns their output; fix
the memories and call it again.`,
			Parameters: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
	}
}

func (t *finishTool) Summary(string) string { return "" }

func (t *finishTool) Execute(ctx context.Context, _ string) agent.ToolResult {
	if err := dream.Verify(ctx, t.exec, t.dataPath); err != nil {
		return agent.ToolResult{
			Content: fmt.Sprintf("The memory module's tests fail. Fix them, then call finish_retrospective again.\n\n%v", err),
			IsError: true,
		}
	}
	now := t.now()
	before, err := t.head(ctx)
	if err != nil {
		return toolError(err)
	}
	if _, err := git(ctx, t.exec, t.dataPath, "add", "-A"); err != nil {
		return toolError(err)
	}
	_, err = git(ctx, t.exec, t.dataPath,
		"-c", "user.name=rune-agent", "-c", "user.email=rune-agent@localhost", "-c", "commit.gpgsign=false",
		"commit", "--allow-empty", "-q", "-m", "retrospective: "+now.Format(dateLayout))
	if err != nil {
		return toolError(err)
	}
	after, err := t.head(ctx)
	if err != nil {
		return toolError(err)
	}
	if err := saveState(ctx, t.storage, State{LastAt: now, LastCommit: after}); err != nil {
		return toolError(err)
	}
	stat := ""
	if before != "" {
		if stat, err = git(ctx, t.exec, t.dataPath, "diff", "--stat", before, after); err != nil {
			return toolError(err)
		}
	}
	if strings.TrimSpace(stat) == "" {
		return agent.ToolResult{Content: "Committed the retrospective. No memory changed."}
	}
	return agent.ToolResult{Content: "Committed the retrospective:\n\n" + strings.TrimRight(stat, "\n")}
}

// head returns the module's HEAD commit, or "" before its first.
func (t *finishTool) head(ctx context.Context) (string, error) {
	out, err := git(ctx, t.exec, t.dataPath, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		if _, verr := git(ctx, t.exec, t.dataPath, "rev-parse", "--git-dir"); verr == nil {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func toolError(err error) agent.ToolResult {
	return agent.ToolResult{Content: fmt.Sprintf("error: %v", err), IsError: true}
}
