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

package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/internal/llm/turnpolicy"
)

// PolicyModelAlias names the model that writes turn policies outside the
// acting transcript. It is resolved on every use, so changing the alias
// takes effect without restarting a chat.
const PolicyModelAlias = "policy"

// PolicyReference documents how to write a turn policy: the hooks, the state
// they read, the language and the invariants. The policy tool returns it to
// the acting model, and the side-channel author is prompted with it.
//
//go:embed policy_reference.md
var PolicyReference string

// maxAuthorRounds bounds the submissions AuthorPolicy asks for.
const maxAuthorRounds = 4

const submitPolicyTool = "submit_policy"

// ErrNoPolicy reports that the policy author did not submit a policy that
// passed the check.
var ErrNoPolicy = errors.New("no submitted policy passed the check")

// AuthorRequest is what the policy author is told.
type AuthorRequest struct {
	// Task is the work the policy is for: the acting model's task, or the
	// recent tasks of a workspace.
	Task string
	// Current is the policy a submission revises; nil is the default
	// policy. Hooks a submission leaves out keep their Current definition.
	Current *turnpolicy.Starlark
	// Fallback is the default policy a submission is checked with.
	Fallback turnpolicy.Default
	// Rules are the operator rules a submission must satisfy on top of the
	// invariants.
	Rules []turnpolicy.Rule
	// Digest describes how turns went under Current.
	Digest string
}

// AuthorPolicy asks model for a turn policy and returns its source, merged
// with req.Current, compiled and checked against the invariants and
// req.Rules. A submission that fails goes back to the model as a tool error
// with the compile error or counterexample. When no submission passes
// within maxAuthorRounds rounds, the error wraps ErrNoPolicy and the caller
// keeps its current policy.
func AuthorPolicy(
	ctx context.Context, svc llmapi.Service, model llmapi.ModelEntry, req AuthorRequest,
) (string, error) {
	messages := []llmapi.Message{
		{Role: llmapi.RoleSystem, Content: authorSystemPrompt()},
		{Role: llmapi.RoleUser, Content: authorBrief(req)},
	}
	tools := []llmapi.Tool{submitPolicyDefinition()}
	lastErr := errors.New("the model did not submit a policy")
	for range maxAuthorRounds {
		reply, err := completeMessage(ctx, svc, model, llmapi.Request{
			Messages: normalizeMessages(slices.Clone(messages)),
			Tools:    tools,
		})
		if err != nil {
			return "", fmt.Errorf("author policy: %w", err)
		}
		messages = append(messages, reply)
		if len(reply.ToolCalls) == 0 {
			messages = append(messages, llmapi.Message{
				Role:    llmapi.RoleUser,
				Content: "Submit the policy with the " + submitPolicyTool + " tool.",
			})
			continue
		}
		var accepted string
		for _, tc := range reply.ToolCalls {
			result := "Ignored: a policy was already accepted."
			if accepted == "" {
				src, err := checkSubmission(tc, req)
				if err != nil {
					lastErr = err
					result = "Rejected: " + err.Error()
				} else {
					accepted, result = src, "Accepted."
				}
			}
			messages = append(messages, llmapi.Message{
				Role: llmapi.RoleTool, ToolCallID: tc.ID, Content: result,
			})
		}
		if accepted != "" {
			return accepted, nil
		}
	}
	return "", fmt.Errorf("%w: %w", ErrNoPolicy, lastErr)
}

// checkSubmission returns the merged source of a submit_policy call that
// compiles and passes the check.
func checkSubmission(tc llmapi.ToolCall, req AuthorRequest) (string, error) {
	if tc.Function.Name != submitPolicyTool {
		return "", fmt.Errorf("unknown tool %q; call %s", tc.Function.Name, submitPolicyTool)
	}
	var args struct {
		Source string `json:"source"`
	}
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	merged, err := turnpolicy.Merge(req.Current, args.Source)
	if err != nil {
		return "", err
	}
	p, err := turnpolicy.Compile("policy.star", merged)
	if err != nil {
		return "", err
	}
	if ce := turnpolicy.Check(p, req.Fallback, req.Rules); ce != nil {
		return "", ce
	}
	return merged, nil
}

// completeMessage sends req and returns the model's reply.
func completeMessage(
	ctx context.Context, svc llmapi.Service, model llmapi.ModelEntry, req llmapi.Request,
) (llmapi.Message, error) {
	sanitizeRequest(&req)
	it, err := svc.CreateCompletion(ctx, model, req)
	if err != nil {
		return llmapi.Message{}, err
	}
	defer it.Close() //nolint:errcheck
	var done *llmapi.DoneData
	var text strings.Builder
	for {
		ev, ok := it.Next(ctx)
		if !ok {
			break
		}
		switch ev.Type {
		case llmapi.EventTextDelta:
			text.WriteString(ev.Text)
		case llmapi.EventStreamDone:
			done = ev.DoneData
		case llmapi.EventStreamReset:
			text.Reset()
			done = nil
		case llmapi.EventStreamError:
			return llmapi.Message{}, ev.Error
		}
	}
	if err := it.Err(); err != nil {
		return llmapi.Message{}, err
	}
	if done == nil {
		return llmapi.Message{Role: llmapi.RoleAssistant, Content: text.String()}, nil
	}
	if done.FinishReason == llmapi.FinishReasonLength {
		return llmapi.Message{}, errors.New("the reply was truncated at the output limit")
	}
	msg := done.Message
	msg.Role = llmapi.RoleAssistant
	return msg, nil
}

func submitPolicyDefinition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: submitPolicyTool,
			Description: "Submit a turn policy. It is compiled and checked; a rejection returns " +
				"the error or a counterexample to repair.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"source": map[string]any{
						"type":        "string",
						"description": "Starlark source defining the hooks that should change.",
					},
				},
				"required":             []string{"source"},
				"additionalProperties": false,
			},
		},
	}
}

const authorPreamble = `You write the turn policy of a coding agent. You never see the agent's ` +
	`conversation: you see its task, the active policy and a digest of how its turns went. ` +
	`Write a policy that fits the task and submit it with the ` + submitPolicyTool + ` tool. ` +
	`Submit only the hooks that should change; the others keep their current definition. ` +
	`If the active policy already fits, submit it unchanged. ` +
	`The reference below is written for the agent: where it says to load a policy with ` +
	`the policy tool, use ` + submitPolicyTool + ` instead.`

func authorSystemPrompt() string {
	return authorPreamble + "\n\n" + PolicyReference
}

func authorBrief(req AuthorRequest) string {
	var b strings.Builder
	b.WriteString("Task:\n")
	b.WriteString(strings.TrimSpace(req.Task))
	b.WriteString("\n\n")
	if req.Current == nil {
		b.WriteString("The default policy is active.\n\n")
	} else {
		fmt.Fprintf(&b, "Active policy:\n```python\n%s\n```\n\n", strings.TrimSpace(req.Current.Source()))
	}
	if len(req.Rules) > 0 {
		b.WriteString("Operator rules, which the policy must also satisfy:\n")
		for _, r := range req.Rules {
			fmt.Fprintf(&b, "- %s: %s", r.Name, r.Expr)
			if r.Doc != "" {
				fmt.Fprintf(&b, " (%s)", r.Doc)
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if req.Digest != "" {
		b.WriteString("Digest:\n")
		b.WriteString(strings.TrimSpace(req.Digest))
		b.WriteString("\n")
	}
	return b.String()
}
