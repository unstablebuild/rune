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
	"log/slog"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
	"unstable.build/rune/cmd/rune-agent/configedit"
	"unstable.build/rune/internal/agentenv"
)

const (
	defaultYieldTimeMs = 10000
	minYieldTimeMs     = 250
	maxYieldTimeMs     = 30000
)

type execCommandTool struct {
	mgr    *SessionManager
	cwd    workspaceapi.URI
	guard  grepGuard
	policy toolpolicy.Policy
}

type execCommandArgs struct {
	Cmd         string `json:"cmd"`
	WorkDir     string `json:"workdir"`
	Shell       string `json:"shell"`
	TTY         *bool  `json:"tty"`
	YieldTimeMs *int   `json:"yield_time_ms"`
}

type execCommandOutput struct {
	SessionID       int     `json:"session_id,omitempty"`
	ExitCode        *int    `json:"exit_code,omitempty"`
	Output          string  `json:"output"`
	WallTimeSeconds float64 `json:"wall_time_seconds"`
}

// NewExecCommand creates an exec_command tool backed by the given
// SessionManager. It is intended as an OpenAI-specific override that
// replaces the stateless bash tool with persistent sessions. The guard
// rejects bare grep invocations unless force_builtin_tools is false in
// cfg.
func NewExecCommand(
	mgr *SessionManager,
	cwd workspaceapi.URI,
	cfg configedit.Getter,
) agent.Tool {
	return &execCommandTool{
		mgr:   mgr,
		cwd:   cwd,
		guard: newGrepGuard(cfg),
	}
}

// WithPolicy implements agent.PolicyTool: the copy rejects the commands p
// does not allow before running them.
func (t *execCommandTool) WithPolicy(p toolpolicy.Policy) agent.Tool {
	c := *t
	c.policy = p
	return &c
}

func (t *execCommandTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "exec_command",
			Description: withCommandHelp(`Runs a command in a PTY, returning output or a session ID for ongoing interaction.

Do NOT use this tool for tasks that have a dedicated tool:
• grep/rg/ag → use grep_files or search_symbols
• cat/head/tail → use read_file
• gofmt/goimports → use format_file
• find → use find_files
• Symbol search → use search_symbols or find_definition

Use exec_command only for running tests, build commands, git, or other
tasks with no dedicated tool.`, t.policy),
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"cmd": map[string]any{
						"type":        "string",
						"description": "Shell command to execute.",
					},
					"workdir": map[string]any{
						"type":        []string{"string", "null"},
						"description": "Optional working directory to run the command in; defaults to the workspace root.",
					},
					"shell": map[string]any{
						"type":        []string{"string", "null"},
						"description": "Shell binary to launch. Defaults to the user's default shell.",
					},
					"tty": map[string]any{
						"type":        []string{"boolean", "null"},
						"description": "Whether to allocate a TTY for the command. Defaults to false (plain pipes); set to true to open a PTY and access TTY process.",
					},
					"yield_time_ms": map[string]any{
						"type":        []string{"number", "null"},
						"description": "How long to wait (in milliseconds) for output before yielding.",
					},
				},
				"required":             []string{"cmd"},
				"additionalProperties": false,
			},
		},
	}
}

func (t *execCommandTool) Summary(arguments string) string {
	var args execCommandArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	return args.Cmd
}

func (t *execCommandTool) NeedsDeterministicOrder() bool { return true }

func (t *execCommandTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args execCommandArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}

	if args.Cmd == "" {
		return agent.ToolResult{Content: "error: cmd must not be empty", IsError: true}
	}

	// The session runs the command with the shell the model picks, so
	// the check plans that shell, whatever it is.
	shell := args.Shell
	if shell == "" {
		shell = "bash"
	}
	if rejected, ok := checkCommand(t.policy, shell, args.Cmd); ok {
		return rejected
	}

	workDir := t.cwd.Path()
	if args.WorkDir != "" {
		workDir = resolvePath(t.cwd, args.WorkDir)
	}
	if searchesWorkspace(t.cwd.Path(), workDir, args.Cmd) && t.guard.rejectGrep(ctx) {
		return agent.ToolResult{
			Content: builtinToolsErrorMessage("openai"),
			IsError: true,
		}
	}

	tty := false
	if args.TTY != nil {
		tty = *args.TTY
	}

	yieldMs := defaultYieldTimeMs
	if args.YieldTimeMs != nil {
		yieldMs = *args.YieldTimeMs
	}
	yieldMs = clamp(yieldMs, minYieldTimeMs, maxYieldTimeMs)

	env := agent.EnvironmentFromContext(ctx)
	sess, err := t.mgr.CreateOwned(env.Dialogue, args.Cmd, workDir, args.Shell, tty, runeEnv(t.cwd),
		outputStream(ctx, args.Cmd, workDir, tty))
	if err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: %v", err), IsError: true}
	}

	// Wait for process exit or yield timeout.
	yieldDuration := time.Duration(yieldMs) * time.Millisecond
	exited := sess.Wait(yieldDuration)

	// If not exited, wait a bit more for output to settle.
	if !exited {
		sess.buf.WaitForData(time.Now().Add(50 * time.Millisecond))
	}

	return t.buildResult(sess)
}

// ResultKind implements agent.ResultKinder.
func (t *execCommandTool) ResultKind() agentenv.Kind { return agentenv.KindProcess }

func (t *execCommandTool) buildResult(sess *Session) agent.ToolResult {
	return sessionResult(sess)
}

// sessionResult reports what session sess wrote so far and how it
// stands, as exec_command and write_stdin answer. A session whose output
// goes to a document names that document, which each answer names again
// as it grows, rather than storing its output once more.
func sessionResult(sess *Session) agent.ToolResult {
	out := execCommandOutput{
		Output:          sess.Output(),
		WallTimeSeconds: sess.WallTime(),
	}
	if sess.Exited() {
		code := sess.ExitCode()
		out.ExitCode = &code
	} else {
		out.SessionID = sess.ID
	}

	data, err := json.Marshal(out)
	if err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: marshal output: %v", err), IsError: true}
	}

	isError := out.ExitCode != nil && *out.ExitCode != 0
	if st := sess.Stream(); st != nil {
		d := st.Descriptor()
		return agent.ToolResult{Content: string(data), IsError: isError, Descriptor: &d}
	}
	return agent.ToolResult{Content: string(data), IsError: isError, Document: sessionDocument(sess)}
}

// outputStream returns what opens the document of the output of command,
// which runs in dir, as a document of the dialogue ctx runs in, or nil
// when the dialogue keeps no documents.
func outputStream(ctx context.Context, command, dir string, tty bool) func(id int) agentenv.Stream {
	env := agent.EnvironmentFromContext(ctx)
	if env.Documents == nil {
		return nil
	}
	origin := agent.CallOriginFromContext(ctx)
	return func(id int) agentenv.Stream {
		st, err := env.Documents.OpenStream(env.Dialogue, agentenv.Document{
			Kind:    agentenv.KindProcess,
			Title:   command,
			Partial: "the command is still running: this is its output so far",
			Origin:  origin,
			Private: env.Private,
			Process: &agentenv.Process{
				Command: command, Dir: dir, State: agentenv.ProcessRunning, Session: id, PTY: tty, Combined: true,
			},
		})
		if err != nil {
			slog.Warn("exec_command: open output document", "error", err)
			return nil
		}
		return st
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
