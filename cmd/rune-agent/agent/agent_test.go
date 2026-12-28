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
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent/audit"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/hooks"
	"unstable.build/rune/internal/agentenv"
	"unstable.build/rune/internal/llm/anthropic"
	"unstable.build/rune/internal/llm/llmconversation"
	"unstable.build/rune/internal/llm/openai"
	"unstable.build/rune/internal/llm/turnpolicy"
)

func TestConversationReadersShareContextPrefixes(t *testing.T) {
	assert.Equal(t, CompactSummaryPrefix, llmconversation.CompactSummaryPrefix)
	assert.Equal(t, CompactStepsNote, llmconversation.CompactStepsNote)
	assert.Equal(t, CompactResumePrefix, llmconversation.CompactResumePrefix)
	plan := approvedPlanMessages(&dialoguemanager.ApprovedPlan{Path: "/tmp/p.md", Body: "body"})
	require.Len(t, plan, 1)
	assert.True(t, strings.HasPrefix(plan[0].Content, llmconversation.PlanApprovedPrefix), plan[0].Content)
}

func TestAgentRun(t *testing.T) {
	tests := []struct {
		name      string
		responses []mockResponse
		tools     []Tool
		setup     func(store *mockStore, ag *Agent) // pre-test setup
		config    Config
		assertFn  func(t *testing.T, events []Event, store *mockStore, svc *mockService)
	}{
		{
			name:      "single turn no tools produces text and done",
			responses: []mockResponse{stopResponse("Hello ", "world!")},
			config:    Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				textEvents := eventsByType(events, EventText)
				require.Len(t, textEvents, 2)
				assert.Equal(t, "Hello ", textEvents[0].Text)
				assert.Equal(t, "world!", textEvents[1].Text)
				assert.True(t, hasEventType(events, EventDone))

				d, ok := store.getDialogue("d")
				require.True(t, ok)
				assert.Len(t, d.Messages, 3) // system + user + assistant
				assert.Equal(t, llmapi.RoleSystem, d.Messages[0].Role)
				assert.Equal(t, "test", d.Messages[0].Content)
				assert.Equal(t, llmapi.RoleUser, d.Messages[1].Role)
				assert.Equal(t, llmapi.RoleAssistant, d.Messages[2].Role)
				assert.Equal(t, "Hello world!", d.Messages[2].Content)
			},
		},
		{
			name: "single tool call → result → final response",
			responses: []mockResponse{
				toolCallResponse("my_tool", `{"a":1}`, "call_1"),
				stopResponse("Done!"),
			},
			tools:  []Tool{&mockTool{name: "my_tool", result: ToolResult{Content: "tool output"}}},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				toolCalls := eventsByType(events, EventToolCall)
				require.Len(t, toolCalls, 1)
				assert.Equal(t, "my_tool", toolCalls[0].ToolName)
				assert.Equal(t, `{"a":1}`, toolCalls[0].ToolArgs)

				toolResults := eventsByType(events, EventToolResult)
				require.Len(t, toolResults, 1)
				assert.Equal(t, "tool output", toolResults[0].ToolOutput)
				assert.False(t, toolResults[0].IsError)

				assert.True(t, hasEventType(events, EventDone))

				// Verify the second LLM call included the tool result message
				require.Equal(t, 2, svc.getCallCount())
				secondReq := svc.requests[1]
				var foundToolMsg bool
				for _, msg := range secondReq.Messages {
					if msg.Role == llmapi.RoleTool && msg.ToolCallID == "call_1" {
						foundToolMsg = true
						assert.Equal(t, "tool output", msg.Content)
						// The tool-result message must carry its function
						// name; Gemini rejects function_response with an
						// empty name (RUNE: "Name cannot be empty").
						assert.Equal(t, "my_tool", msg.Name)
					}
				}
				assert.True(t, foundToolMsg, "second request should contain tool result message")
			},
		},
		{
			name: "multiple parallel tool calls in single response",
			responses: []mockResponse{
				{
					chunks:       []string{""},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls: []llmapi.ToolCall{
						{ID: "c1", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "tool_a", Arguments: "{}"}},
						{ID: "c2", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "tool_b", Arguments: "{}"}},
					},
				},
				stopResponse("both done"),
			},
			tools: []Tool{
				&mockTool{name: "tool_a", result: ToolResult{Content: "a result"}},
				&mockTool{name: "tool_b", result: ToolResult{Content: "b result"}},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				toolCalls := eventsByType(events, EventToolCall)
				assert.Len(t, toolCalls, 2)
				toolResults := eventsByType(events, EventToolResult)
				assert.Len(t, toolResults, 2)
				assert.True(t, hasEventType(events, EventDone))

				// Both tool messages should be in the second request
				require.Equal(t, 2, svc.getCallCount())
				var toolMsgCount int
				for _, msg := range svc.requests[1].Messages {
					if msg.Role == llmapi.RoleTool {
						toolMsgCount++
					}
				}
				assert.Equal(t, 2, toolMsgCount)
			},
		},
		{
			name: "multi-step tool chain: read → edit → verify",
			responses: []mockResponse{
				toolCallResponse("read", "{}", "c1"),
				toolCallResponse("edit", "{}", "c2"),
				toolCallResponse("read", "{}", "c3"),
				stopResponse("All done"),
			},
			tools: []Tool{
				&mockTool{name: "read", result: ToolResult{Content: "file contents"}},
				&mockTool{name: "edit", result: ToolResult{Content: "edited ok"}},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				assert.Equal(t, 4, svc.getCallCount())
				assert.Len(t, eventsByType(events, EventToolCall), 3)
				assert.Len(t, eventsByType(events, EventToolResult), 3)
				assert.True(t, hasEventType(events, EventDone))
			},
		},
		{
			name: "unknown tool sends error result back to LLM",
			responses: []mockResponse{
				toolCallResponse("nonexistent", "{}", "c1"),
				stopResponse("sorry"),
			},
			tools:  nil, // no tools registered
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				results := eventsByType(events, EventToolResult)
				require.Len(t, results, 1)
				assert.True(t, results[0].IsError)
				assert.Contains(t, results[0].ToolOutput, "unknown tool")
				assert.True(t, hasEventType(events, EventDone))

				// The error message should be fed back as role=tool
				require.Equal(t, 2, svc.getCallCount())
				var foundToolMsg bool
				for _, msg := range svc.requests[1].Messages {
					if msg.Role == llmapi.RoleTool {
						foundToolMsg = true
						assert.Contains(t, msg.Content, "unknown tool")
					}
				}
				assert.True(t, foundToolMsg)
			},
		},
		{
			name: "tool execution error is fed back to LLM",
			responses: []mockResponse{
				toolCallResponse("fail_tool", "{}", "c1"),
				stopResponse("I see the error"),
			},
			tools:  []Tool{&mockTool{name: "fail_tool", result: ToolResult{Content: "boom!", IsError: true}}},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				results := eventsByType(events, EventToolResult)
				require.Len(t, results, 1)
				assert.True(t, results[0].IsError)
				assert.Equal(t, "boom!", results[0].ToolOutput)
				assert.True(t, hasEventType(events, EventDone))
			},
		},
		{
			name: "max iterations reached",
			responses: func() []mockResponse {
				r := make([]mockResponse, 5)
				for i := range r {
					r[i] = toolCallResponse("t", "{}", "c")
				}
				return r
			}(),
			tools:  []Tool{&mockTool{name: "t", result: ToolResult{Content: "ok"}}},
			config: Config{SystemPrompt: "test", MaxIterations: 3},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				errs := eventsByType(events, EventError)
				require.NotEmpty(t, errs)
				var foundMaxIter bool
				for _, e := range errs {
					if e.Error != nil && assert.Contains(t, e.Error.Error(), "max iterations") {
						foundMaxIter = true
					}
				}
				assert.True(t, foundMaxIter)
				assert.Equal(t, 3, svc.getCallCount())
				assert.False(t, hasEventType(events, EventDone))

				// Messages should still be persisted
				_, ok := store.getDialogue("d")
				assert.True(t, ok, "dialogue should be persisted even on max iterations")
			},
		},
		{
			name: "CreateCompletion returns error",
			responses: []mockResponse{
				{err: errors.New("api error")},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				errs := eventsByType(events, EventError)
				require.Len(t, errs, 1)
				assert.Contains(t, errs[0].Error.Error(), "api error")
				assert.False(t, hasEventType(events, EventDone))
			},
		},
		{
			name: "stream error after consuming chunks",
			responses: []mockResponse{
				{
					chunks:       []string{"partial "},
					finishReason: llmapi.FinishReasonStop,
					streamErr:    errors.New("connection reset"),
				},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				// Should get the text then an error
				assert.True(t, hasEventType(events, EventText))
				errs := eventsByType(events, EventError)
				require.NotEmpty(t, errs)
				assert.Contains(t, errs[0].Error.Error(), "connection reset")
				assert.False(t, hasEventType(events, EventDone))
			},
		},
		{
			name: "tool_calls finish reason with nil tool calls emits error",
			responses: []mockResponse{
				{
					chunks:       []string{""},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls:    nil, // no tool calls
				},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				errs := eventsByType(events, EventError)
				require.NotEmpty(t, errs)
				assert.Contains(t, errs[0].Error.Error(), "no tool calls")
				assert.False(t, hasEventType(events, EventDone))
			},
		},
		{
			name: "tool_calls finish reason with empty ToolCalls emits error",
			responses: []mockResponse{
				{
					chunks:       []string{""},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls:    []llmapi.ToolCall{}, // empty
				},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				errs := eventsByType(events, EventError)
				require.NotEmpty(t, errs)
				assert.Contains(t, errs[0].Error.Error(), "no tool calls")
			},
		},
		{
			name: "finish reason length persists partial message",
			responses: []mockResponse{
				{chunks: []string{"truncated"}, finishReason: llmapi.FinishReasonLength},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				// FinishReasonLength is not an error — it indicates the
				// output was truncated by token limits. The partial
				// message should be persisted so the user can continue.
				assert.Empty(t, eventsByType(events, EventError),
					"FinishReasonLength must not emit an error")
				doneEvents := eventsByType(events, EventDone)
				require.Len(t, doneEvents, 1)
				assert.Equal(t, llmapi.FinishReasonLength, doneEvents[0].FinishReason)
				d, err := store.Get(context.Background(), "d")
				require.NoError(t, err)
				var found bool
				for _, m := range d.Messages {
					if m.Role == llmapi.RoleAssistant && m.Content == "truncated" {
						found = true
					}
				}
				assert.True(t, found, "partial assistant message must be persisted")
			},
		},
		{
			name: "unexpected finish reason (content_filter) emits error",
			responses: []mockResponse{
				{chunks: []string{""}, finishReason: llmapi.FinishReasonContentFilter},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				errs := eventsByType(events, EventError)
				require.NotEmpty(t, errs)
				assert.Contains(t, errs[0].Error.Error(), "unexpected finish reason")
			},
		},
		{
			name:      "resumes existing dialogue from store",
			responses: []mockResponse{stopResponse("continued")},
			config:    Config{SystemPrompt: "test"},
			setup: func(store *mockStore, ag *Agent) {
				store.mu.Lock()
				store.data["d"] = dialoguemanager.Dialogue{
					ID: "d",
					Messages: []llmapi.Message{
						{Role: llmapi.RoleSystem, Content: "old system prompt"},
						{Role: llmapi.RoleUser, Content: "previous question"},
						{Role: llmapi.RoleAssistant, Content: "previous answer"},
					},
					Version: 1,
				}
				store.mu.Unlock()
			},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				assert.True(t, hasEventType(events, EventDone))

				// The request should include the old messages + new user message
				// (no skills message: the agent has no skill tool)
				require.Equal(t, 1, svc.getCallCount())
				msgs := svc.requests[0].Messages
				assert.Equal(t, llmapi.RoleSystem, msgs[0].Role)
				assert.Equal(t, "old system prompt", msgs[0].Content)
				assert.Equal(t, "previous question", msgs[1].Content)
				assert.Equal(t, "previous answer", msgs[2].Content)
				assert.Equal(t, "test message", msgs[len(msgs)-1].Content)

				// Should use AppendMessages (existing dialogue)
				store.mu.Lock()
				assert.Contains(t, store.appended, "d")
				store.mu.Unlock()
			},
		},
		{
			name:      "orphaned tool calls are stripped from stored dialogue",
			responses: []mockResponse{stopResponse("continued")},
			config:    Config{SystemPrompt: "test"},
			setup: func(store *mockStore, ag *Agent) {
				store.mu.Lock()
				store.data["d"] = dialoguemanager.Dialogue{
					ID: "d",
					Messages: []llmapi.Message{
						{Role: llmapi.RoleSystem, Content: "sys"},
						{Role: llmapi.RoleUser, Content: "do things"},
						// Assistant message with a tool call but no
						// matching tool result — simulates a truncated
						// turn that was persisted before tools ran.
						{
							Role:    llmapi.RoleAssistant,
							Content: "Let me help",
							ToolCalls: []llmapi.ToolCall{
								{ID: "call_orphan", Function: llmapi.FunctionCall{Name: "read_file", Arguments: `{"path":"x"}`}},
							},
						},
					},
					Version: 1,
				}
				store.mu.Unlock()
			},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				assert.True(t, hasEventType(events, EventDone))
				require.Equal(t, 1, svc.getCallCount())
				for _, msg := range svc.requests[0].Messages {
					if msg.Role == llmapi.RoleAssistant {
						assert.Empty(t, msg.ToolCalls,
							"orphaned tool calls must be stripped before sending to LLM")
						assert.Equal(t, "Let me help", msg.Content,
							"text content must be preserved")
					}
				}
			},
		},
		{
			name:      "orphaned tool results are stripped from stored dialogue",
			responses: []mockResponse{stopResponse("continued")},
			config:    Config{SystemPrompt: "test"},
			setup: func(store *mockStore, ag *Agent) {
				store.mu.Lock()
				store.data["d"] = dialoguemanager.Dialogue{
					ID: "d",
					Messages: []llmapi.Message{
						{Role: llmapi.RoleSystem, Content: "sys"},
						{Role: llmapi.RoleUser, Content: "do things"},
						// Tool result with no matching assistant tool call.
						{Role: llmapi.RoleTool, Content: "file contents", ToolCallID: "call_ghost"},
					},
					Version: 1,
				}
				store.mu.Unlock()
			},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				assert.True(t, hasEventType(events, EventDone))
				require.Equal(t, 1, svc.getCallCount())
				for _, msg := range svc.requests[0].Messages {
					assert.NotEqual(t, llmapi.RoleTool, msg.Role,
						"orphaned tool result must be removed before sending to LLM")
				}
			},
		},
		{
			name:      "context resources are included in messages",
			responses: []mockResponse{stopResponse("I see the file")},
			config:    Config{SystemPrompt: "test"},
			setup: func(store *mockStore, ag *Agent) {
				uri, _ := workspaceapi.ParseURI("file:///test.go")
				_ = ag.AddContextResource(context.Background(), uri, "package main")
			},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				assert.True(t, hasEventType(events, EventDone))

				require.Equal(t, 1, svc.getCallCount())
				msgs := svc.requests[0].Messages
				var foundResource bool
				for _, msg := range msgs {
					if msg.Role == llmapi.RoleSystem && assert.Condition(t, func() bool {
						return len(msg.Content) > 0
					}) {
						if contains(msg.Content, "package main") {
							foundResource = true
						}
					}
				}
				assert.True(t, foundResource, "request should include context resource")
			},
		},
		{
			name: "reasoning model emits EventReasoning events",
			responses: []mockResponse{
				stopResponseWithReasoning(
					[]string{"Let me think", " about this"},
					"Hello ", "world!",
				),
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				reasoningEvents := eventsByType(events, EventReasoning)
				require.Len(t, reasoningEvents, 2)
				assert.Equal(t, "Let me think", reasoningEvents[0].Reasoning)
				assert.Equal(t, " about this", reasoningEvents[1].Reasoning)

				textEvents := eventsByType(events, EventText)
				require.Len(t, textEvents, 2)
				assert.Equal(t, "Hello ", textEvents[0].Text)
				assert.Equal(t, "world!", textEvents[1].Text)

				assert.True(t, hasEventType(events, EventDone))
			},
		},
		{
			name: "reasoning content is persisted on assistant message",
			responses: []mockResponse{
				stopResponseWithReasoning(
					[]string{"step 1", " step 2"},
					"", "result",
				),
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				d, ok := store.getDialogue("d")
				require.True(t, ok)
				require.Len(t, d.Messages, 3) // system + user + assistant
				assert.Equal(t, "step 1 step 2", d.Messages[2].ReasoningContent)
				assert.Equal(t, "result", d.Messages[2].Content)
			},
		},
		{
			name: "ToolSummary is set on tool call and result events",
			responses: []mockResponse{
				toolCallResponse("my_tool", `{"a":1}`, "call_1"),
				stopResponse("Done!"),
			},
			tools: []Tool{&mockTool{
				name:    "my_tool",
				result:  ToolResult{Content: "ok"},
				summary: "custom summary",
			}},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				toolCalls := eventsByType(events, EventToolCall)
				require.Len(t, toolCalls, 1)
				assert.Equal(t, "custom summary", toolCalls[0].ToolSummary)

				toolResults := eventsByType(events, EventToolResult)
				require.Len(t, toolResults, 1)
				assert.Equal(t, "custom summary", toolResults[0].ToolSummary)
			},
		},
		{
			name:      "tools are passed in request",
			responses: []mockResponse{stopResponse("hi")},
			tools:     []Tool{&mockTool{name: "my_tool", result: ToolResult{Content: "ok"}}},
			config:    Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				require.Equal(t, 1, svc.getCallCount())
				require.Len(t, svc.requests[0].Tools, 1)
				assert.Equal(t, "my_tool", svc.requests[0].Tools[0].Function.Name)
			},
		},
		{
			name: "usage is accumulated and persisted across tool call iterations",
			responses: []mockResponse{
				{
					chunks:       []string{""},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls: []llmapi.ToolCall{
						{ID: "c1", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "my_tool", Arguments: "{}"}},
					},
					usage: llmapi.Usage{TokensSent: 100, TokensReceived: 20, TokensReasoned: 5, TokensCached: 10},
				},
				{
					chunks:       []string{"Done!"},
					finishReason: llmapi.FinishReasonStop,
					usage:        llmapi.Usage{TokensSent: 150, TokensReceived: 30, TokensReasoned: 8, TokensCached: 15},
				},
			},
			tools:  []Tool{&mockTool{name: "my_tool", result: ToolResult{Content: "ok"}}},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				d, ok := store.getDialogue("d")
				require.True(t, ok)

				assert.Equal(t, 250, d.Usage.TokensSent)    // 100 + 150
				assert.Equal(t, 50, d.Usage.TokensReceived) // 20 + 30
				assert.Equal(t, 13, d.Usage.TokensReasoned) // 5 + 8
				assert.Equal(t, 25, d.Usage.TokensCached)   // 10 + 15
				assert.Equal(t, 2, d.Usage.Completions)
				assert.Equal(t, 1, d.Usage.ToolCalls)
				assert.True(t, d.Usage.TotalDuration > 0, "TotalDuration should be > 0")
				assert.True(t, d.Usage.InferenceDuration > 0, "InferenceDuration should be > 0")
				assert.True(t, d.Usage.ToolCallDuration > 0, "ToolCallDuration should be > 0")
			},
		},
		{
			name: "rate limit warnings pass through to agent events",
			responses: []mockResponse{
				{
					chunks:       []string{"Hello!"},
					finishReason: llmapi.FinishReasonStop,
					rateLimitWarnings: []*llmapi.RateLimitInfo{
						{Message: "Rate limited. Waiting 2s before retrying (attempt 1/3)."},
					},
				},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				warnings := eventsByType(events, EventRateLimitWarning)
				require.Len(t, warnings, 1)
				require.NotNil(t, warnings[0].RateLimit)
				assert.Contains(t, warnings[0].RateLimit.Message, "Rate limited")
				assert.Contains(t, warnings[0].RateLimit.Message, "attempt 1/3")

				// Text and done should still arrive.
				textEvents := eventsByType(events, EventText)
				require.NotEmpty(t, textEvents)
				assert.Equal(t, "Hello!", textEvents[0].Text)
				assert.True(t, hasEventType(events, EventDone))
			},
		},
		{
			name: "pause_turn resumes loop with partial message preserved",
			responses: []mockResponse{
				{chunks: []string{"thinking out loud"}, finishReason: llmapi.FinishReasonPause},
				{chunks: []string{"final answer"}, finishReason: llmapi.FinishReasonStop},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				require.Equal(t, 2, svc.getCallCount(), "pause must re-enter the loop")

				// No "unexpected finish reason" error.
				for _, e := range eventsByType(events, EventError) {
					assert.NotContains(t, e.Error.Error(), "unexpected finish reason")
				}

				// Exactly one EventDone (from the final stop), not from the pause.
				assert.Len(t, eventsByType(events, EventDone), 1)

				// The partial assistant message must be re-sent on the resume.
				require.Len(t, svc.requests, 2)
				resume := svc.requests[1].Messages
				var found bool
				for _, m := range resume {
					if m.Role == llmapi.RoleAssistant && m.Content == "thinking out loud" {
						found = true
					}
				}
				assert.True(t, found, "partial assistant message must be preserved on resume")
			},
		},
		{
			name: "refusal terminates with refusal event",
			responses: []mockResponse{
				{chunks: []string{"I can't help with that"}, finishReason: llmapi.FinishReasonRefusal},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				require.Equal(t, 1, svc.getCallCount())
				assert.True(t, hasEventType(events, EventRefusal), "must emit EventRefusal")
				assert.False(t, hasEventType(events, EventDone))
				for _, e := range eventsByType(events, EventError) {
					assert.NotContains(t, e.Error.Error(), "unexpected finish reason")
				}
			},
		},
		{
			name: "unknown finish reason still errors",
			responses: []mockResponse{
				{chunks: []string{""}, finishReason: llmapi.FinishReasonNull},
			},
			config: Config{SystemPrompt: "test"},
			assertFn: func(t *testing.T, events []Event, store *mockStore, svc *mockService) {
				errs := eventsByType(events, EventError)
				require.NotEmpty(t, errs)
				assert.Contains(t, errs[0].Error.Error(), "unexpected finish reason")
				assert.False(t, hasEventType(events, EventDone))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &mockService{responses: tt.responses}
			store := newMockStore()
			registry := NewRegistry(tt.tools...)
			ag := NewAgent(svc, registry, noSkills(), store, NoMemory(), tt.config)

			if tt.setup != nil {
				tt.setup(store, ag)
			}

			it := ag.Run(context.Background(), "d", "test message")
			events := collectEvents(t, it)

			tt.assertFn(t, events, store, svc)
		})
	}
}

func twoToolCallResponse(name1, name2 string) mockResponse {
	return mockResponse{
		chunks:       []string{""},
		finishReason: llmapi.FinishReasonToolCall,
		toolCalls: []llmapi.ToolCall{
			{ID: "c1", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: name1, Arguments: "{}"}},
			{ID: "c2", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: name2, Arguments: "{}"}},
		},
	}
}

func TestAgentRun_FSMutatorBatchRunsSequentially(t *testing.T) {
	t.Run("batch with a mutator runs in array order", func(t *testing.T) {
		var mu sync.Mutex
		var mutEnd, otherStart time.Time

		mut := &mockTool{name: "tool_mut", needsOrder: true}
		mut.executeFn = func(context.Context, string) ToolResult {
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			mutEnd = time.Now()
			mu.Unlock()
			return ToolResult{Content: "mut"}
		}
		other := &mockTool{name: "tool_other"}
		other.executeFn = func(context.Context, string) ToolResult {
			mu.Lock()
			otherStart = time.Now()
			mu.Unlock()
			return ToolResult{Content: "other"}
		}

		svc := &mockService{responses: []mockResponse{
			twoToolCallResponse("tool_mut", "tool_other"),
			stopResponse("done"),
		}}
		ag := NewAgent(svc, NewRegistry(mut, other), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))

		require.Len(t, eventsByType(events, EventToolResult), 2)
		mu.Lock()
		defer mu.Unlock()
		assert.True(t, otherStart.After(mutEnd),
			"second tool must start after the mutator finished; mutEnd=%v otherStart=%v", mutEnd, otherStart)
	})

	for _, tt := range []struct {
		name       string
		needsOrder bool
	}{
		{"batch with a mutator reports each result as soon as it finishes", true},
		{"batch without a mutator reports each result as soon as it finishes", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			release := make(chan struct{})
			var released atomic.Bool
			fast := &mockTool{name: "tool_fast", needsOrder: tt.needsOrder, result: ToolResult{Content: "fast"}}
			slow := &mockTool{name: "tool_slow"}
			slow.executeFn = func(context.Context, string) ToolResult {
				select {
				case <-release:
					released.Store(true)
				case <-time.After(5 * time.Second):
				}
				return ToolResult{Content: "slow"}
			}

			svc := &mockService{responses: []mockResponse{
				twoToolCallResponse("tool_fast", "tool_slow"),
				stopResponse("done"),
			}}
			ag := NewAgent(svc, NewRegistry(fast, slow), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})

			ctx := context.Background()
			it := ag.Run(ctx, "d", "go")
			var results []Event
			for {
				ev, ok := it.Next(ctx)
				if !ok {
					break
				}
				if ev.Type != EventToolResult {
					continue
				}
				results = append(results, ev)
				if ev.ToolCallID == "c1" {
					close(release)
				}
			}

			require.Len(t, results, 2)
			assert.Equal(t, "c1", results[0].ToolCallID)
			assert.True(t, released.Load(),
				"the fast tool's result must be reported while the slow tool is still running")
		})
	}

	t.Run("batch without a mutator runs in parallel", func(t *testing.T) {
		var mu sync.Mutex
		var aStart, aEnd, bStart, bEnd time.Time

		mk := func(start, end *time.Time) func(context.Context, string) ToolResult {
			return func(context.Context, string) ToolResult {
				mu.Lock()
				*start = time.Now()
				mu.Unlock()
				time.Sleep(30 * time.Millisecond)
				mu.Lock()
				*end = time.Now()
				mu.Unlock()
				return ToolResult{Content: "x"}
			}
		}
		toolA := &mockTool{name: "tool_a", executeFn: mk(&aStart, &aEnd)}
		toolB := &mockTool{name: "tool_b", executeFn: mk(&bStart, &bEnd)}

		svc := &mockService{responses: []mockResponse{
			twoToolCallResponse("tool_a", "tool_b"),
			stopResponse("done"),
		}}
		ag := NewAgent(svc, NewRegistry(toolA, toolB), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))

		require.Len(t, eventsByType(events, EventToolResult), 2)
		mu.Lock()
		defer mu.Unlock()
		assert.True(t, aStart.Before(bEnd) && bStart.Before(aEnd),
			"non-mutator tools should overlap; a=[%v,%v] b=[%v,%v]", aStart, aEnd, bStart, bEnd)
	})
}

func TestAgentRun_QueuedToolCalls(t *testing.T) {
	type step struct {
		typ    EventType
		queued bool
	}
	call := func(id, name string) llmapi.ToolCall {
		return llmapi.ToolCall{ID: id, Type: llmapi.ToolTypeFunction,
			Function: llmapi.FunctionCall{Name: name, Arguments: "{}"}}
	}
	ran := []step{{EventToolCall, false}, {EventToolResult, false}}
	waited := []step{{EventToolCall, true}, {EventToolRunning, false}, {EventToolResult, false}}
	tests := []struct {
		name  string
		calls []llmapi.ToolCall
		// want holds the steps by call, since the start of a call and the
		// result of the one before it are reported in either order.
		want map[string][]step
	}{
		{
			name:  "an ordered batch queues the calls after the first",
			calls: []llmapi.ToolCall{call("c1", "ordered"), call("c2", "plain"), call("c3", "missing")},
			want:  map[string][]step{"c1": ran, "c2": waited, "c3": waited},
		},
		{
			name:  "a parallel batch queues nothing",
			calls: []llmapi.ToolCall{call("c1", "plain"), call("c2", "plain")},
			want:  map[string][]step{"c1": ran, "c2": ran},
		},
		{
			name:  "a lone ordered call is not queued",
			calls: []llmapi.ToolCall{call("c1", "ordered")},
			want:  map[string][]step{"c1": ran},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var orderedEnd time.Time
			ordered := &mockTool{name: "ordered", needsOrder: true, executeFn: func(context.Context, string) ToolResult {
				time.Sleep(20 * time.Millisecond)
				orderedEnd = time.Now()
				return ToolResult{Content: "ok"}
			}}
			plain := &mockTool{name: "plain", result: ToolResult{Content: "ok"}}
			svc := &mockService{responses: []mockResponse{toolCallsResponse(tt.calls...), stopResponse("done")}}
			ag := NewAgent(svc, NewRegistry(ordered, plain), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})

			got := make(map[string][]step)
			for _, ev := range collectEvents(t, ag.Run(context.Background(), "d", "go")) {
				switch ev.Type {
				case EventToolCall:
					assert.Equal(t, ev.ToolQueued, ev.ToolStartTime.IsZero(), "only a queued call has not started")
				case EventToolRunning:
					assert.False(t, ev.ToolStartTime.Before(orderedEnd), "a queued call starts after the one before it")
				case EventToolResult:
				default:
					continue
				}
				got[ev.ToolCallID] = append(got[ev.ToolCallID], step{ev.Type, ev.ToolQueued})
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAgentRun_DeleteThenAddSamePathSucceeds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "foo.txt")
	require.NoError(t, os.WriteFile(path, []byte("old\n"), 0o644))
	const body = "new content\n"

	rm := &mockTool{name: "bash", needsOrder: true}
	rm.executeFn = func(context.Context, string) ToolResult {
		time.Sleep(20 * time.Millisecond)
		if err := os.Remove(path); err != nil {
			return ToolResult{Content: err.Error(), IsError: true}
		}
		return ToolResult{Content: "removed"}
	}
	add := &mockTool{name: "apply_patch", needsOrder: true}
	add.executeFn = func(context.Context, string) ToolResult {
		if _, err := os.Stat(path); err == nil {
			return ToolResult{Content: "applied 0/1 operations; errors: file already exists", IsError: true}
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			return ToolResult{Content: err.Error(), IsError: true}
		}
		return ToolResult{Content: "applied 1/1 operations successfully"}
	}

	svc := &mockService{responses: []mockResponse{
		twoToolCallResponse("bash", "apply_patch"),
		stopResponse("done"),
	}}
	ag := NewAgent(svc, NewRegistry(rm, add), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})

	events := collectEvents(t, ag.Run(context.Background(), "d", "delete and recreate foo.txt"))

	results := eventsByType(events, EventToolResult)
	require.Len(t, results, 2)
	var addResult Event
	for _, ev := range results {
		if ev.ToolName == "apply_patch" {
			addResult = ev
		}
	}
	assert.False(t, addResult.IsError, "apply_patch must succeed; got: %s", addResult.ToolOutput)
	assert.Equal(t, "applied 1/1 operations successfully", addResult.ToolOutput)

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, body, string(got))
}

func TestUnknownToolHintsReplacement(t *testing.T) {
	t.Run("excluded-and-replaced tool hints the replacement", func(t *testing.T) {
		svc := &mockService{responses: []mockResponse{
			toolCallResponse("bash", "{}", "c1"),
			stopResponse("ok"),
		}}
		store := newMockStore()
		registry := NewRegistry(&mockTool{name: "bash"})
		registry.RegisterReplacement("openai", "bash", &mockTool{name: "exec_command"})
		ag := NewAgent(svc, registry, noSkills(), store, NoMemory(), Config{
			SystemPrompt: "test",
			Model:        llmapi.ModelEntry{Name: "m", Provider: "openai"},
		})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))

		results := eventsByType(events, EventToolResult)
		require.Len(t, results, 1)
		assert.True(t, results[0].IsError)
		assert.Contains(t, results[0].ToolOutput, "unknown tool")
		assert.Contains(t, results[0].ToolOutput, `use the "exec_command" tool instead`)
	})

	t.Run("truly unknown tool keeps the plain message", func(t *testing.T) {
		svc := &mockService{responses: []mockResponse{
			toolCallResponse("nonexistent", "{}", "c1"),
			stopResponse("ok"),
		}}
		store := newMockStore()
		registry := NewRegistry(&mockTool{name: "bash"})
		registry.RegisterReplacement("openai", "bash", &mockTool{name: "exec_command"})
		ag := NewAgent(svc, registry, noSkills(), store, NoMemory(), Config{
			SystemPrompt: "test",
			Model:        llmapi.ModelEntry{Name: "m", Provider: "openai"},
		})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))

		results := eventsByType(events, EventToolResult)
		require.Len(t, results, 1)
		assert.True(t, results[0].IsError)
		assert.Contains(t, results[0].ToolOutput, "unknown tool")
		assert.NotContains(t, results[0].ToolOutput, "tool instead")
	})
}

func TestCompactDialoguePreservesPlanContent(t *testing.T) {
	plan := &dialoguemanager.ApprovedPlan{Path: "/tmp/plan.md", Body: "Plan approved.\n\n## Step 1\nDo X"}

	svc := &mockService{
		responses: []mockResponse{
			stopResponse("Summary of work"),
		},
	}
	store := newMockStore()

	d := dialoguemanager.Dialogue{
		ID:           "d",
		ApprovedPlan: plan,
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys prompt"},
			{Role: llmapi.RoleAssistant, Content: "Working on step 1..."},
			{Role: llmapi.RoleUser, Content: "continue"},
			{Role: llmapi.RoleAssistant, Content: "Done with step 1"},
		},
		Version: 1,
	}
	store.mu.Lock()
	store.data["d"] = d
	store.mu.Unlock()

	compactedMsgs, archivedID, err := CompactDialogue(context.Background(), svc, llmapi.ModelEntry{}, store, d)
	require.NoError(t, err)
	assert.NotEmpty(t, archivedID)

	require.Len(t, compactedMsgs, 3)
	assert.Equal(t, llmapi.RoleUser, compactedMsgs[1].Role,
		"approved plan must be persisted as a user-anchor message so subsequent assistant tool_use turns are valid")
	assert.Contains(t, compactedMsgs[1].Content, "/tmp/plan.md")
	assert.Contains(t, compactedMsgs[1].Content, "Do X")
}

func TestCompactDialogueWithApprovedPlanUsesResumeProgressMessage(t *testing.T) {
	planContent := "Plan approved. Saved to /tmp/plan.md\n\n## Step 1\nDo X\n## Step 2\nDo Y"

	svc := &mockService{
		responses: []mockResponse{
			stopResponse("Current progress: Step 1 is complete. Step 2 is next."),
		},
	}
	store := newMockStore()

	d := dialoguemanager.Dialogue{
		ID:           "d",
		ApprovedPlan: &dialoguemanager.ApprovedPlan{Path: "/tmp/plan.md", Body: planContent},
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys prompt"},
			{Role: llmapi.RoleAssistant, Content: "Finished step 1 and preparing step 2."},
			{Role: llmapi.RoleUser, Content: "continue implementing"},
		},
		Version: 1,
	}
	store.mu.Lock()
	store.data["d"] = d
	store.mu.Unlock()

	compactedMsgs, archivedID, err := CompactDialogue(context.Background(), svc, llmapi.ModelEntry{}, store, d)
	require.NoError(t, err)
	assert.NotEmpty(t, archivedID)

	require.Len(t, compactedMsgs, 3)
	assert.Equal(t, llmapi.RoleSystem, compactedMsgs[0].Role)
	assert.Equal(t, llmapi.RoleUser, compactedMsgs[1].Role,
		"approved plan must be persisted as a user-anchor message so subsequent assistant tool_use turns are valid")
	assert.Contains(t, compactedMsgs[1].Content, "/tmp/plan.md")
	assert.Equal(t, llmapi.RoleUser, compactedMsgs[2].Role)
	assert.Contains(t, compactedMsgs[2].Content, "Continue executing the approved plan immediately")
	assert.Contains(t, compactedMsgs[2].Content, "Do NOT create a new plan")
	assert.Contains(t, compactedMsgs[2].Content, "Current progress: Step 1 is complete. Step 2 is next.")
	assert.NotContains(t, compactedMsgs[2].Content, CompactSummaryPrefix)

	assert.Contains(t, compactedMsgs[2].Content, "Keep implementing")
}

func TestCompactDialoguePreservesSkillContent(t *testing.T) {
	skillContent := `<skill_content name="review">` + "\nReview the code.\n</skill_content>"

	svc := &mockService{
		responses: []mockResponse{
			stopResponse("Summary"),
		},
	}
	store := newMockStore()

	d := dialoguemanager.Dialogue{
		ID: "d",
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "review this"},
			{Role: llmapi.RoleTool, Content: skillContent, ToolCallID: "c1"},
			{Role: llmapi.RoleAssistant, Content: "reviewing..."},
		},
		Version: 1,
	}
	store.mu.Lock()
	store.data["d"] = d
	store.mu.Unlock()

	compactedMsgs, _, err := CompactDialogue(context.Background(), svc, llmapi.ModelEntry{}, store, d)
	require.NoError(t, err)

	var foundSkill bool
	for _, msg := range compactedMsgs {
		if msg.Role == llmapi.RoleSystem && strings.Contains(msg.Content, `<skill_content name="review">`) {
			foundSkill = true
		}
	}
	assert.True(t, foundSkill, "skill content must survive CompactDialogue")
}

func TestCompactDialogueRejectsTruncatedSummary(t *testing.T) {
	svc := &mockService{
		responses: []mockResponse{{
			chunks:       []string{"<summary>\n1. Primary Request: port the parser\n```go\nfunc parse("},
			finishReason: llmapi.FinishReasonLength,
		}},
	}
	store := newMockStore()
	d := dialoguemanager.Dialogue{
		ID: "d",
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, Content: "hi there"},
		},
		Version: 1,
	}
	store.mu.Lock()
	store.data["d"] = d
	store.mu.Unlock()

	compacted, archivedID, err := CompactDialogue(context.Background(), svc, llmapi.ModelEntry{}, store, d,
		WithMaxOutputTokens(8192))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "summary truncated at the 8192-token output budget")
	assert.Nil(t, compacted)
	assert.Empty(t, archivedID)

	current, ok := store.getDialogue("d")
	require.True(t, ok)
	assert.Equal(t, d.Messages, current.Messages)
	_, archived := store.getDialogue(ArchivedID("d"))
	assert.False(t, archived, "a truncated summary must not archive the dialogue")
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchSubstring(s, substr)
}

func searchSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestCompactDialoguePlumbsMaxOutputTokens(t *testing.T) {
	t.Run("set option forwards to summarize request", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{stopResponse("Summary")},
		}
		store := newMockStore()

		d := dialoguemanager.Dialogue{
			ID: "d",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleUser, Content: "hello"},
				{Role: llmapi.RoleAssistant, Content: "world"},
			},
			Version: 1,
		}
		store.mu.Lock()
		store.data["d"] = d
		store.mu.Unlock()

		_, _, err := CompactDialogue(
			context.Background(), svc, llmapi.ModelEntry{}, store, d,
			WithMaxOutputTokens(8192),
		)
		require.NoError(t, err)

		require.GreaterOrEqual(t, svc.getCallCount(), 1)
		assert.Equal(t, 8192, svc.requests[0].MaxOutputTokens,
			"summarize request must carry the session max-output-token budget so long summaries are not truncated mid-sentence")
	})

	t.Run("unset option leaves field at zero", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{stopResponse("Summary")},
		}
		store := newMockStore()

		d := dialoguemanager.Dialogue{
			ID: "d",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleUser, Content: "hello"},
				{Role: llmapi.RoleAssistant, Content: "world"},
			},
			Version: 1,
		}
		store.mu.Lock()
		store.data["d"] = d
		store.mu.Unlock()

		_, _, err := CompactDialogue(context.Background(), svc, llmapi.ModelEntry{}, store, d)
		require.NoError(t, err)

		require.GreaterOrEqual(t, svc.getCallCount(), 1)
		assert.Equal(t, 0, svc.requests[0].MaxOutputTokens,
			"provider fallback default must apply when caller does not pass a budget")
	})

	t.Run("explicit zero option leaves field at zero", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{stopResponse("Summary")},
		}
		store := newMockStore()

		d := dialoguemanager.Dialogue{
			ID: "d",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleUser, Content: "hello"},
				{Role: llmapi.RoleAssistant, Content: "world"},
			},
			Version: 1,
		}
		store.mu.Lock()
		store.data["d"] = d
		store.mu.Unlock()

		_, _, err := CompactDialogue(
			context.Background(), svc, llmapi.ModelEntry{}, store, d,
			WithMaxOutputTokens(0),
		)
		require.NoError(t, err)

		require.GreaterOrEqual(t, svc.getCallCount(), 1)
		assert.Equal(t, 0, svc.requests[0].MaxOutputTokens,
			"explicit zero must not become a positive budget")
	})
}

func TestSummarizeMaxOutputTokens(t *testing.T) {
	capped := llmapi.ModelEntry{Provider: anthropic.LLMProvider, Name: anthropic.ClaudeOpus4Dot5}
	uncapped := llmapi.ModelEntry{Provider: "llamacpp", Name: "local"}

	tests := []struct {
		name         string
		sessionValue int
		model        llmapi.ModelEntry
		want         int
	}{
		{"no override falls back to the default", 0, capped, defaultSummarizeMaxTokens},
		{"default clamped to the ceiling", 0, llmapi.ModelEntry{
			Provider: openai.LLMProvider, Name: openai.GPT4o,
		}, 16384},
		{"override under the ceiling is respected", 50_000, capped, 50_000},
		{"override above the ceiling is clamped", 128_000, capped, 64_000},
		{"override kept when the ceiling is unknown", 128_000, uncapped, 128_000},
		{"no override and unknown ceiling leaves the provider default", 0, uncapped, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, SummarizeMaxOutputTokens(tt.sessionValue, tt.model))
		})
	}
}

func TestAgentRun_StoreGetError(t *testing.T) {
	svc := &mockService{responses: []mockResponse{stopResponse("hi")}}
	store := newMockStore()
	store.getErr = errors.New("db connection failed")
	registry := NewRegistry()
	ag := NewAgent(svc, registry, noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

	it := ag.Run(context.Background(), "d", "hi")
	events := collectEvents(t, it)

	errs := eventsByType(events, EventError)
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Error.Error(), "db connection failed")
	assert.False(t, hasEventType(events, EventDone))
	assert.Equal(t, 0, svc.getCallCount(), "should not call LLM if store.Get fails")
}

func TestAgentContextResources(t *testing.T) {
	t.Run("add and remove", func(t *testing.T) {
		ag := NewAgent(&mockService{responses: []mockResponse{stopResponse("ok")}},
			NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})
		ctx := context.Background()
		uri, err := workspaceapi.ParseURI("file:///test.go")
		require.NoError(t, err)

		require.NoError(t, ag.AddContextResource(ctx, uri, "data"))

		err = ag.RemoveContextResource(ctx, uri)
		assert.NoError(t, err)
	})

	t.Run("remove nonexistent returns error", func(t *testing.T) {
		ag := NewAgent(&mockService{responses: []mockResponse{stopResponse("ok")}},
			NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})
		ctx := context.Background()
		uri, err := workspaceapi.ParseURI("file:///nonexistent.go")
		require.NoError(t, err)

		err = ag.RemoveContextResource(ctx, uri)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestAgentCancellation(t *testing.T) {
	tests := []struct {
		name     string
		setup    func() (context.Context, context.CancelFunc, *mockService, []Tool)
		assertFn func(t *testing.T, events []Event, svc *mockService)
	}{
		{
			name: "pre-cancelled context prevents LLM call",
			setup: func() (context.Context, context.CancelFunc, *mockService, []Tool) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				svc := &mockService{
					responses: []mockResponse{stopResponse("should not see this")},
				}
				return ctx, cancel, svc, nil
			},
			assertFn: func(t *testing.T, events []Event, svc *mockService) {
				assert.False(t, hasEventType(events, EventDone))
			},
		},
		{
			name: "cancellation during tool execution stops loop",
			setup: func() (context.Context, context.CancelFunc, *mockService, []Tool) {
				ctx, cancel := context.WithCancel(context.Background())
				svc := &mockService{
					responses: []mockResponse{
						toolCallResponse("slow_tool", "{}", "c1"),
						stopResponse("should not reach"),
					},
				}
				tool := &mockTool{
					name: "slow_tool",
					executeFn: func(ctx context.Context, args string) ToolResult {
						cancel() // cancel while executing
						return ToolResult{Content: "ok"}
					},
				}
				return ctx, cancel, svc, []Tool{tool}
			},
			assertFn: func(t *testing.T, events []Event, svc *mockService) {
				// The agent might emit some events but should not reach Done
				// because the second LLM call will fail on cancelled context
				assert.False(t, hasEventType(events, EventDone))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel, svc, tools := tt.setup()
			defer cancel()
			store := newMockStore()
			registry := NewRegistry(tools...)
			ag := NewAgent(svc, registry, noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

			it := ag.Run(ctx, "d", "hi")
			events := collectEventsWithTimeout(t, it, 5*time.Second)

			tt.assertFn(t, events, svc)
		})
	}
}

func TestAgentConcurrency(t *testing.T) {
	t.Run("concurrent runs on different dialogues", func(t *testing.T) {
		// Build enough responses for all concurrent runs
		responses := make([]mockResponse, 10)
		for i := range responses {
			responses[i] = stopResponse("ok")
		}
		svc := &mockService{responses: responses}
		store := newMockStore()
		registry := NewRegistry()
		ag := NewAgent(svc, registry, noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

		const goroutines = 5
		var wg sync.WaitGroup
		wg.Add(goroutines)
		errCh := make(chan error, goroutines)

		for i := range goroutines {
			go func(i int) {
				defer wg.Done()
				dialogueID := string(rune('a' + i))
				it := ag.Run(context.Background(), dialogueID, "hello")
				events := collectEvents(t, it)
				if !hasEventType(events, EventDone) {
					errCh <- errors.New("missing Done event for dialogue " + dialogueID)
				}
			}(i)
		}

		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Error(err)
		}

		assert.Equal(t, goroutines, svc.getCallCount())
	})

	t.Run("concurrent add/remove context resources", func(t *testing.T) {
		ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})
		ctx := context.Background()

		const goroutines = 20
		var wg sync.WaitGroup
		wg.Add(goroutines * 2) // adds + removes

		for i := range goroutines {
			uri, _ := workspaceapi.ParseURI("file:///file" + string(rune('0'+i)) + ".go")
			go func() {
				defer wg.Done()
				_ = ag.AddContextResource(ctx, uri, "data")
			}()
			go func() {
				defer wg.Done()
				// May fail if add hasn't happened yet — that's fine
				_ = ag.RemoveContextResource(ctx, uri)
			}()
		}

		wg.Wait()
		// Should not panic — that's the main assertion
	})

	t.Run("tool execution happens in parallel within a dialogue", func(t *testing.T) {
		var executing atomic.Int32
		var maxConcurrent atomic.Int32

		svc := &mockService{
			responses: []mockResponse{
				{
					chunks:       []string{""},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls: []llmapi.ToolCall{
						{ID: "c1", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "t", Arguments: "{}"}},
						{ID: "c2", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "t", Arguments: "{}"}},
						{ID: "c3", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "t", Arguments: "{}"}},
					},
				},
				stopResponse("done"),
			},
		}
		tool := &mockTool{
			name: "t",
			executeFn: func(ctx context.Context, args string) ToolResult {
				cur := executing.Add(1)
				for {
					old := maxConcurrent.Load()
					if cur <= old || maxConcurrent.CompareAndSwap(old, cur) {
						break
					}
				}
				time.Sleep(50 * time.Millisecond) // simulate work — ensures overlap
				executing.Add(-1)
				return ToolResult{Content: "ok"}
			},
		}
		store := newMockStore()
		registry := NewRegistry(tool)
		ag := NewAgent(svc, registry, noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "go")
		events := collectEvents(t, it)
		assert.True(t, hasEventType(events, EventDone))
		// Tools within a single dialogue are now executed in parallel
		assert.Greater(t, maxConcurrent.Load(), int32(1),
			"tools should execute in parallel within a dialogue")
	})
}

func TestParallelToolExecution(t *testing.T) {
	t.Run("results are ordered by original call index", func(t *testing.T) {
		// Tool "fast" returns instantly, "slow" takes longer.
		// The LLM returns [slow, fast]; the tool result messages
		// fed to the second LLM call must still be [slow, fast].
		svc := &mockService{
			responses: []mockResponse{
				{
					chunks:       []string{""},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls: []llmapi.ToolCall{
						{ID: "c1", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "slow", Arguments: "{}"}},
						{ID: "c2", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "fast", Arguments: "{}"}},
					},
				},
				stopResponse("done"),
			},
		}
		slow := &mockTool{
			name: "slow",
			executeFn: func(ctx context.Context, args string) ToolResult {
				time.Sleep(50 * time.Millisecond)
				return ToolResult{Content: "slow-result"}
			},
		}
		fast := &mockTool{
			name: "fast",
			executeFn: func(ctx context.Context, args string) ToolResult {
				return ToolResult{Content: "fast-result"}
			},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(slow, fast), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
		assert.True(t, hasEventType(events, EventDone))

		// Second LLM call must have tool messages in original call order.
		require.Equal(t, 2, svc.getCallCount())
		secondReq := svc.requests[1]
		var toolIDs []string
		for _, msg := range secondReq.Messages {
			if msg.Role == llmapi.RoleTool {
				toolIDs = append(toolIDs, msg.ToolCallID)
			}
		}
		assert.Equal(t, []string{"c1", "c2"}, toolIDs,
			"tool result messages must be in original call order")
	})

	t.Run("all EventToolCall emitted before any execution starts", func(t *testing.T) {
		started := make(chan struct{})
		svc := &mockService{
			responses: []mockResponse{
				{
					chunks:       []string{""},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls: []llmapi.ToolCall{
						{ID: "c1", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "t", Arguments: "{}"}},
						{ID: "c2", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "t", Arguments: "{}"}},
					},
				},
				stopResponse("done"),
			},
		}
		tool := &mockTool{
			name: "t",
			executeFn: func(ctx context.Context, args string) ToolResult {
				<-started // block until test releases
				return ToolResult{Content: "ok"}
			},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})
		it := ag.Run(context.Background(), "d", "go")
		ctx := context.Background()

		// Read events until we see 2 EventToolCall
		var toolCallCount int
		for toolCallCount < 2 {
			ev, ok := it.Next(ctx)
			require.True(t, ok, "should have more events")
			if ev.Type == EventToolCall {
				toolCallCount++
			}
			// Must not see a result before we release the tools
			assert.NotEqual(t, EventToolResult, ev.Type)
		}
		// Now let tools proceed
		close(started)
		// Drain remaining events
		events := collectEvents(t, it)
		results := eventsByType(events, EventToolResult)
		assert.Len(t, results, 2)
	})

	t.Run("parent tool call ID is propagated via context", func(t *testing.T) {
		var receivedIDs []string
		var mu sync.Mutex
		svc := &mockService{
			responses: []mockResponse{
				{
					chunks:       []string{""},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls: []llmapi.ToolCall{
						{ID: "call-abc", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "t", Arguments: "{}"}},
					},
				},
				stopResponse("done"),
			},
		}
		tool := &mockTool{
			name: "t",
			executeFn: func(ctx context.Context, args string) ToolResult {
				mu.Lock()
				receivedIDs = append(receivedIDs, ParentToolCallID(ctx))
				mu.Unlock()
				return ToolResult{Content: "ok"}
			},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})
		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
		assert.True(t, hasEventType(events, EventDone))

		mu.Lock()
		defer mu.Unlock()
		require.Len(t, receivedIDs, 1)
		assert.Equal(t, "call-abc", receivedIDs[0])
	})
}

func TestBuildToolCallMessages(t *testing.T) {
	msgs := buildToolCallMessages([]ToolCallResult{
		{ToolName: "bash", Arguments: `{"command":"ls"}`, Content: "out"},
		{ToolName: "read_file", Arguments: `{"path":"a.go"}`, Content: "data"},
	})
	require.Len(t, msgs, 3) // 1 assistant + 2 tool results

	assert.Equal(t, llmapi.RoleAssistant, msgs[0].Role)
	require.Len(t, msgs[0].ToolCalls, 2)

	for i, want := range []string{"bash", "read_file"} {
		msg := msgs[i+1]
		assert.Equal(t, llmapi.RoleTool, msg.Role)
		assert.Equal(t, want, msg.Name)
		assert.Equal(t, msgs[0].ToolCalls[i].ID, msg.ToolCallID)
	}
}

func TestAutoDiagnostics(t *testing.T) {
	t.Run("single-file apply_patch injects check_file_errors", func(t *testing.T) {
		// LLM calls apply_patch (which reports one touched file).
		// The agent should auto-inject a check_file_errors call.
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("apply_patch", `{"patch":"p"}`, "c1"),
				stopResponse("done"),
			},
		}
		patchTool := &mockTool{
			name: "apply_patch",
			result: ToolResult{
				Content:      "applied 1/1 operations successfully",
				TouchedFiles: []string{"/workspace/main.go"},
			},
		}
		diagTool := &mockTool{
			name:   "check_file_errors",
			result: ToolResult{Content: "no errors or warnings"},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(patchTool, diagTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
		assert.True(t, hasEventType(events, EventDone))

		// Should have 2 EventToolCall: apply_patch + auto check_file_errors
		toolCalls := eventsByType(events, EventToolCall)
		require.Len(t, toolCalls, 2)
		assert.Equal(t, "apply_patch", toolCalls[0].ToolName)
		assert.Equal(t, "check_file_errors", toolCalls[1].ToolName)

		// Should have 2 EventToolResult in the same order
		toolResults := eventsByType(events, EventToolResult)
		require.Len(t, toolResults, 2)
		assert.Equal(t, "apply_patch", toolResults[0].ToolName)
		assert.Equal(t, "check_file_errors", toolResults[1].ToolName)
		assert.Equal(t, "auto-diag-c1", toolResults[1].ToolCallID)

		// Second LLM call should have both tool result messages
		require.Equal(t, 2, svc.getCallCount())
		secondReq := svc.requests[1]
		var toolIDs []string
		toolNames := map[string]string{}
		for _, msg := range secondReq.Messages {
			if msg.Role == llmapi.RoleTool {
				toolIDs = append(toolIDs, msg.ToolCallID)
				toolNames[msg.ToolCallID] = msg.Name
			}
		}
		assert.Equal(t, []string{"c1", "auto-diag-c1"}, toolIDs)
		// Gemini requires function_response.name; the synthetic auto-diagnostics
		// tool result must carry the tool name, not just the call ID.
		assert.Equal(t, "check_file_errors", toolNames["auto-diag-c1"])

		// The assistant message should have both tool calls
		var assistantToolCalls int
		for _, msg := range secondReq.Messages {
			if msg.Role == llmapi.RoleAssistant {
				assistantToolCalls = len(msg.ToolCalls)
			}
		}
		assert.Equal(t, 2, assistantToolCalls)

		// check_file_errors tool should have been executed exactly once
		assert.Equal(t, int32(1), diagTool.execCount.Load())
	})

	t.Run("multi-file apply_patch skips auto-diagnostics", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("apply_patch", `{"patch":"p"}`, "c1"),
				stopResponse("done"),
			},
		}
		patchTool := &mockTool{
			name: "apply_patch",
			result: ToolResult{
				Content:      "applied 2/2 operations successfully",
				TouchedFiles: []string{"/workspace/a.go", "/workspace/b.go"},
			},
		}
		diagTool := &mockTool{
			name:   "check_file_errors",
			result: ToolResult{Content: "no errors or warnings"},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(patchTool, diagTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
		assert.True(t, hasEventType(events, EventDone))

		// Only 1 tool call (apply_patch), no auto-diagnostics
		toolCalls := eventsByType(events, EventToolCall)
		assert.Len(t, toolCalls, 1)
		assert.Equal(t, "apply_patch", toolCalls[0].ToolName)

		// check_file_errors should NOT have been called
		assert.Equal(t, int32(0), diagTool.execCount.Load())
	})

	t.Run("failed apply_patch skips auto-diagnostics", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("apply_patch", `{"patch":"p"}`, "c1"),
				stopResponse("done"),
			},
		}
		patchTool := &mockTool{
			name: "apply_patch",
			result: ToolResult{
				Content:      "applied 0/1 operations; errors:\nhunk mismatch",
				IsError:      true,
				TouchedFiles: nil, // no files touched on error
			},
		}
		diagTool := &mockTool{
			name:   "check_file_errors",
			result: ToolResult{Content: "no errors or warnings"},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(patchTool, diagTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
		assert.True(t, hasEventType(events, EventDone))

		// Only 1 tool call (apply_patch)
		toolCalls := eventsByType(events, EventToolCall)
		assert.Len(t, toolCalls, 1)

		// check_file_errors should NOT have been called
		assert.Equal(t, int32(0), diagTool.execCount.Load())
	})

	t.Run("delete-only apply_patch skips auto-diagnostics", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("apply_patch", `{"patch":"p"}`, "c1"),
				stopResponse("done"),
			},
		}
		patchTool := &mockTool{
			name: "apply_patch",
			result: ToolResult{
				Content:      "applied 1/1 operations successfully",
				TouchedFiles: nil, // no non-delete files
			},
		}
		diagTool := &mockTool{
			name:   "check_file_errors",
			result: ToolResult{Content: "no errors or warnings"},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(patchTool, diagTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
		assert.True(t, hasEventType(events, EventDone))

		toolCalls := eventsByType(events, EventToolCall)
		assert.Len(t, toolCalls, 1)
		assert.Equal(t, int32(0), diagTool.execCount.Load())
	})

	t.Run("unsupported-language apply_patch disables auto-diagnostics for that language for the session", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			file    string
			diagErr string
		}{
			{"not supported yet", "/workspace/main.py",
				"error: diagnostic: python language LSP is not supported yet"},
			{"server not running", "/workspace/main.py",
				"error: diagnostic: no language server: server python not running"},
			{"shared server not running", "/workspace/main.c",
				"error: diagnostic: rpc error: code = Unknown desc = no language server: server ccpp not running"},
			{"server rejects pull diagnostics", "/workspace/main.c",
				"error: diagnostic: rpc error: code = Unknown desc = method not found"},
			{"server rejects pull diagnostics capitalized", "/workspace/main.rs",
				"error: diagnostic: rpc error: code = Unknown desc = Method not found"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				svc := &mockService{
					responses: []mockResponse{
						toolCallResponse("apply_patch", `{"patch":"p"}`, "c1"),
						toolCallResponse("apply_patch", `{"patch":"p"}`, "c2"),
						stopResponse("done"),
					},
				}
				patchTool := &mockTool{
					name: "apply_patch",
					result: ToolResult{
						Content:      "applied 1/1 operations successfully",
						TouchedFiles: []string{tc.file},
					},
				}
				diagTool := &mockTool{
					name:   "check_file_errors",
					result: ToolResult{Content: tc.diagErr, IsError: true},
				}
				store := newMockStore()
				ag := NewAgent(svc, NewRegistry(patchTool, diagTool), noSkills(), store, NoMemory(),
					Config{SystemPrompt: "test"})

				events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
				assert.True(t, hasEventType(events, EventDone))

				// Auto-injection ran only on the first turn.
				assert.Equal(t, int32(1), diagTool.execCount.Load())

				// First turn carries the synthetic auto-diag call with IsError.
				diagResults := eventsByType(events, EventToolResult)
				var synthetic []Event
				for _, ev := range diagResults {
					if ev.ToolCallID == "auto-diag-c1" {
						synthetic = append(synthetic, ev)
					}
				}
				require.Len(t, synthetic, 1)
				assert.True(t, synthetic[0].IsError)

				// Second turn must not emit a synthetic call for the language.
				for _, ev := range diagResults {
					assert.NotEqual(t, "auto-diag-c2", ev.ToolCallID)
				}
			})
		}
	})

	t.Run("supported-language apply_patch keeps auto-diagnostics for every turn", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("apply_patch", `{"patch":"p"}`, "c1"),
				toolCallResponse("apply_patch", `{"patch":"p"}`, "c2"),
				stopResponse("done"),
			},
		}
		patchTool := &mockTool{
			name: "apply_patch",
			result: ToolResult{
				Content:      "applied 1/1 operations successfully",
				TouchedFiles: []string{"/workspace/main.go"},
			},
		}
		diagTool := &mockTool{
			name:   "check_file_errors",
			result: ToolResult{Content: "no errors or warnings"},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(patchTool, diagTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
		assert.True(t, hasEventType(events, EventDone))

		// Successful diagnostics never disable a language; both turns inject.
		assert.Equal(t, int32(2), diagTool.execCount.Load())
	})

	t.Run("generic diagnostic error does not disable the language", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("apply_patch", `{"patch":"p"}`, "c1"),
				toolCallResponse("apply_patch", `{"patch":"p"}`, "c2"),
				stopResponse("done"),
			},
		}
		patchTool := &mockTool{
			name: "apply_patch",
			result: ToolResult{
				Content:      "applied 1/1 operations successfully",
				TouchedFiles: []string{"/workspace/main.py"},
			},
		}
		diagTool := &mockTool{
			name: "check_file_errors",
			result: ToolResult{
				Content: "error: diagnostic: context deadline exceeded",
				IsError: true,
			},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(patchTool, diagTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
		assert.True(t, hasEventType(events, EventDone))

		// A generic error must not poison the skip set; both turns inject.
		assert.Equal(t, int32(2), diagTool.execCount.Load())
	})

	t.Run("diagnostics results are appended after original tool results", func(t *testing.T) {
		// LLM requests two tools: apply_patch and another tool.
		// The auto-diagnostics message should appear after all original results.
		svc := &mockService{
			responses: []mockResponse{
				{
					chunks:       []string{""},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls: []llmapi.ToolCall{
						{ID: "c1", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "apply_patch", Arguments: `{"patch":"p"}`}},
						{ID: "c2", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "other", Arguments: "{}"}},
					},
				},
				stopResponse("done"),
			},
		}
		patchTool := &mockTool{
			name: "apply_patch",
			result: ToolResult{
				Content:      "applied 1/1 operations successfully",
				TouchedFiles: []string{"/workspace/main.go"},
			},
		}
		otherTool := &mockTool{
			name:   "other",
			result: ToolResult{Content: "other result"},
		}
		diagTool := &mockTool{
			name:   "check_file_errors",
			result: ToolResult{Content: "2:1 error: undefined: foo [compiler]"},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(patchTool, otherTool, diagTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
		assert.True(t, hasEventType(events, EventDone))

		// Second LLM call should have 3 tool messages: c1, c2, auto-diag-c1
		require.Equal(t, 2, svc.getCallCount())
		secondReq := svc.requests[1]
		var toolIDs []string
		for _, msg := range secondReq.Messages {
			if msg.Role == llmapi.RoleTool {
				toolIDs = append(toolIDs, msg.ToolCallID)
			}
		}
		assert.Equal(t, []string{"c1", "c2", "auto-diag-c1"}, toolIDs)
	})

	t.Run("auto-diagnostics injects synthetic ProviderItem on Responses replay",
		func(t *testing.T) {
			// On the Responses API replay path, the assistant message
			// carries opaque provider items in addition to ToolCalls. The
			// converter prefers ProviderItems over ToolCalls, so the
			// auto-diagnostics injection must also append a synthetic
			// `function_call` provider item — otherwise the next request's
			// `function_call_output` for `auto-diag-*` has no matching call
			// and the Codex/Responses backend returns
			// 400 "No tool call found for function call output ...".
			origCallID := "call_O4Ah"
			origFnCall := json.RawMessage(`{"type":"function_call","call_id":"` +
				origCallID + `","name":"apply_patch","arguments":"{\"patch\":\"p\"}"}`)
			reasoning := json.RawMessage(
				`{"type":"reasoning","id":"rs_1","encrypted_content":"ENC"}`)

			svc := &mockService{
				responses: []mockResponse{
					{
						chunks:       []string{""},
						finishReason: llmapi.FinishReasonToolCall,
						toolCalls: []llmapi.ToolCall{
							{
								ID:   origCallID,
								Type: llmapi.ToolTypeFunction,
								Function: llmapi.FunctionCall{
									Name:      "apply_patch",
									Arguments: `{"patch":"p"}`,
								},
							},
						},
						providerItems: []json.RawMessage{reasoning, origFnCall},
					},
					stopResponse("done"),
				},
			}
			patchTool := &mockTool{
				name: "apply_patch",
				result: ToolResult{
					Content:      "applied 1/1 operations successfully",
					TouchedFiles: []string{"/workspace/main.go"},
				},
			}
			diagTool := &mockTool{
				name:   "check_file_errors",
				result: ToolResult{Content: "no errors or warnings"},
			}
			store := newMockStore()
			ag := NewAgent(svc, NewRegistry(patchTool, diagTool), noSkills(), store,
				NoMemory(), Config{SystemPrompt: "test"})

			events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
			assert.True(t, hasEventType(events, EventDone))

			// The persisted assistant message in the second request must
			// carry both the synthetic ToolCall and a matching synthetic
			// function_call ProviderItem appended after the original items.
			require.Equal(t, 2, svc.getCallCount())
			secondReq := svc.requests[1]
			var assistantMsg llmapi.Message
			for _, m := range secondReq.Messages {
				if m.Role == llmapi.RoleAssistant {
					assistantMsg = m
				}
			}
			require.Len(t, assistantMsg.ToolCalls, 2)
			assert.Equal(t, "auto-diag-"+origCallID,
				assistantMsg.ToolCalls[1].ID)

			require.Len(t, assistantMsg.ProviderItems, 3,
				"synthetic function_call provider item must be appended")
			var synthetic map[string]any
			require.NoError(t, json.Unmarshal(
				assistantMsg.ProviderItems[2], &synthetic))
			assert.Equal(t, "function_call", synthetic["type"])
			assert.Equal(t, "auto-diag-"+origCallID, synthetic["call_id"])
			assert.Equal(t, "check_file_errors", synthetic["name"])
			assert.Equal(t, `{"path":"/workspace/main.go"}`,
				synthetic["arguments"])

			// Original provider items must remain untouched and in order.
			assert.JSONEq(t, string(reasoning),
				string(assistantMsg.ProviderItems[0]))
			assert.JSONEq(t, string(origFnCall),
				string(assistantMsg.ProviderItems[1]))
		})
}

func TestAutoDiagnosticsSkipsFileCheckedLaterInBatch(t *testing.T) {
	call := func(id, name, args string) llmapi.ToolCall {
		return llmapi.ToolCall{
			ID:       id,
			Type:     llmapi.ToolTypeFunction,
			Function: llmapi.FunctionCall{Name: name, Arguments: args},
		}
	}
	patch := func(id string) llmapi.ToolCall { return call(id, "apply_patch", `{"patch":"p"}`) }
	check := func(id, args string) llmapi.ToolCall { return call(id, "check_file_errors", args) }

	tests := []struct {
		name          string
		calls         []llmapi.ToolCall
		wantDiagExecs int32
		wantAutoDiag  []string
	}{
		{
			name: "session repro",
			calls: []llmapi.ToolCall{
				patch("p1"),
				patch("p2"),
				call("b1", "bash", `{"command":"go build ./..."}`),
				check("k1", `{"path":"/workspace/main.go"}`),
				check("k2", `{"path":"main.go"}`),
				check("k3", `{"file_path":"./main.go"}`),
			},
			wantDiagExecs: 3,
		},
		{
			name:          "relative file_path checked after patch",
			calls:         []llmapi.ToolCall{patch("p1"), check("k1", `{"file_path":"./main.go"}`)},
			wantDiagExecs: 1,
		},
		{
			name:          "check before patch",
			calls:         []llmapi.ToolCall{check("k1", `{"path":"main.go"}`), patch("p1")},
			wantDiagExecs: 2,
			wantAutoDiag:  []string{"auto-diag-p1"},
		},
		{
			name: "patch between checks",
			calls: []llmapi.ToolCall{
				check("k1", `{"path":"main.go"}`),
				patch("p1"),
				check("k2", `{"path":"main.go"}`),
			},
			wantDiagExecs: 2,
		},
		{
			name:          "different file checked",
			calls:         []llmapi.ToolCall{patch("p1"), check("k1", `{"path":"other.go"}`)},
			wantDiagExecs: 2,
			wantAutoDiag:  []string{"auto-diag-p1"},
		},
		{
			name:          "unparsable args",
			calls:         []llmapi.ToolCall{patch("p1"), check("k1", `{bad`), check("k2", `{bad`)},
			wantDiagExecs: 3,
			wantAutoDiag:  []string{"auto-diag-p1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &mockService{
				responses: []mockResponse{toolCallsResponse(tt.calls...), stopResponse("done")},
			}
			patchTool := &mockTool{
				name:       "apply_patch",
				needsOrder: true,
				result: ToolResult{
					Content:      "applied 1/1 operations successfully",
					TouchedFiles: []string{"/workspace/main.go"},
				},
			}
			bashTool := &mockTool{name: "bash", needsOrder: true, result: ToolResult{Content: "ok"}}
			diagTool := &mockTool{
				name:   "check_file_errors",
				result: ToolResult{Content: "no errors or warnings"},
			}
			ag := NewAgent(svc, NewRegistry(patchTool, bashTool, diagTool), noSkills(), newMockStore(), NoMemory(),
				Config{SystemPrompt: "test", Workspace: dirURI("/workspace")})

			events := collectEvents(t, ag.Run(context.Background(), "d", "go"))
			require.True(t, hasEventType(events, EventDone))

			assert.Equal(t, tt.wantDiagExecs, diagTool.execCount.Load())

			var autoDiag []string
			for _, ev := range eventsByType(events, EventToolResult) {
				if strings.HasPrefix(ev.ToolCallID, "auto-diag-") {
					autoDiag = append(autoDiag, ev.ToolCallID)
				}
			}
			assert.ElementsMatch(t, tt.wantAutoDiag, autoDiag)

			require.Equal(t, 2, svc.getCallCount())
			toolMsgs := map[string][]llmapi.Message{}
			for _, msg := range svc.requests[1].Messages {
				if msg.Role == llmapi.RoleTool {
					toolMsgs[msg.ToolCallID] = append(toolMsgs[msg.ToolCallID], msg)
				}
			}
			for _, c := range tt.calls {
				assert.Len(t, toolMsgs[c.ID], 1, "tool messages for %s", c.ID)
			}
			var gotAutoMsgs []string
			for id := range toolMsgs {
				if strings.HasPrefix(id, "auto-diag-") {
					gotAutoMsgs = append(gotAutoMsgs, id)
				}
			}
			assert.ElementsMatch(t, tt.wantAutoDiag, gotAutoMsgs)
		})
	}
}

func TestChannelIterator(t *testing.T) {
	t.Run("Err returns nil when no errors", func(t *testing.T) {
		ch := make(chan Event, 1)
		ch <- Event{Type: EventText, Text: "hi"}
		close(ch)

		done := make(chan struct{})
		close(done)
		it := &channelIterator{ch: ch, done: done}
		ev, ok := it.Next(context.Background())
		assert.True(t, ok)
		assert.Equal(t, "hi", ev.Text)

		_, ok = it.Next(context.Background())
		assert.False(t, ok)
		assert.NoError(t, it.Err())
	})

	t.Run("Err returns error from EventError", func(t *testing.T) {
		ch := make(chan Event, 1)
		ch <- Event{Type: EventError, Error: errors.New("bad")}
		close(ch)

		done := make(chan struct{})
		close(done)
		it := &channelIterator{ch: ch, done: done}
		ev, ok := it.Next(context.Background())
		assert.True(t, ok)
		assert.Equal(t, EventError, ev.Type)

		_, ok = it.Next(context.Background())
		assert.False(t, ok)
		assert.EqualError(t, it.Err(), "bad")
	})

	t.Run("Err returns context error on cancellation", func(t *testing.T) {
		ch := make(chan Event) // unbuffered, will block
		done := make(chan struct{})
		close(done)
		it := &channelIterator{ch: ch, done: done}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, ok := it.Next(ctx)
		assert.False(t, ok)
		assert.ErrorIs(t, it.Err(), context.Canceled)
	})

	t.Run("Close returns nil", func(t *testing.T) {
		ch := make(chan Event)
		close(ch)
		done := make(chan struct{})
		close(done)
		it := &channelIterator{ch: ch, done: done}
		assert.NoError(t, it.Close())
	})
}

func TestAgentCompact(t *testing.T) {
	t.Run("compact creates new dialogue and continues", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("compact", "{}", "c1"),
				// summarize() call — returns summary text
				stopResponse("Summary of work so far"),
				// post-compaction iteration
				stopResponse("Continuing from summary"),
			},
		}
		store := newMockStore()
		tool := &mockTool{
			name:   "compact",
			result: ToolResult{Content: "Compacting conversation...", Compact: true},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test system prompt"})

		it := ag.Run(context.Background(), "d", "do stuff")
		events := collectEvents(t, it)

		// 3 LLM calls: main → summarize → post-compact
		require.Equal(t, 3, svc.getCallCount())

		// summarize call has no tools
		assert.Empty(t, svc.requests[1].Tools)

		// summarize call must not contain unpaired assistant tool_calls —
		// the OpenAI API rejects messages where an assistant message with
		// tool_calls is not followed by matching tool result messages.
		summarizeMsgs := svc.requests[1].Messages
		for i, msg := range summarizeMsgs {
			if msg.Role == llmapi.RoleAssistant && len(msg.ToolCalls) > 0 {
				for _, tc := range msg.ToolCalls {
					found := false
					for j := i + 1; j < len(summarizeMsgs); j++ {
						if summarizeMsgs[j].Role == llmapi.RoleTool && summarizeMsgs[j].ToolCallID == tc.ID {
							found = true
							break
						}
					}
					assert.True(t, found,
						"summarize messages contain unpaired tool_call %q (would cause API error)", tc.ID)
				}
			}
		}

		// post-compact call has compacted summary as user message
		postMsgs := svc.requests[2].Messages
		require.Len(t, postMsgs, 2)
		assert.Equal(t, llmapi.RoleSystem, postMsgs[0].Role)
		assert.Equal(t, "test system prompt", postMsgs[0].Content)
		assert.Equal(t, llmapi.RoleUser, postMsgs[1].Role)
		assert.Equal(t, CompactSummaryPrefix+"Conversation index, oldest first:\n"+
			"- `d-archived`: The user asked: do stuff\n\nSummary of work so far", postMsgs[1].Content)

		// Archived dialogue exists with old messages
		archived, ok := store.getDialogue("d-archived")
		assert.True(t, ok)
		assert.NotEmpty(t, archived.Messages)

		// Current dialogue (same ID) has compacted messages
		// plus the post-compaction response
		d, ok := store.getDialogue("d")
		assert.True(t, ok)
		require.GreaterOrEqual(t, len(d.Messages), 3)
		assert.Equal(t, llmapi.RoleSystem, d.Messages[0].Role)
		assert.Equal(t, llmapi.RoleUser, d.Messages[1].Role)
		assert.True(t, strings.HasPrefix(d.Messages[1].Content, CompactSummaryPrefix))
		assert.Equal(t, llmapi.RoleAssistant, d.Messages[2].Role)

		// Events include compacting/compacted/done in correct order
		assert.True(t, hasEventType(events, EventCompacting))
		assert.True(t, hasEventType(events, EventCompacted))
		assert.True(t, hasEventType(events, EventDone))
	})

	t.Run("summarizes with the model the compact alias names at the time", func(t *testing.T) {
		chat := llmapi.ModelEntry{Provider: "p", Name: "chat", ContextWindow: 1000}
		small := llmapi.ModelEntry{Provider: "p", Name: "small", ContextWindow: 8000}
		large := llmapi.ModelEntry{Provider: "p", Name: "large", ContextWindow: 16000}
		svc := &mockService{
			aliases: map[string]llmapi.ModelEntry{CompactModelAlias: small},
			responses: []mockResponse{
				toolCallResponse("compact", "{}", "c1"), stopResponse("first summary"), stopResponse("ok"),
				toolCallResponse("compact", "{}", "c2"), stopResponse("second summary"), stopResponse("ok"),
			},
		}
		tool := &mockTool{name: "compact", result: ToolResult{Compact: true}}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), newMockStore(), NoMemory(),
			Config{SystemPrompt: "sys", Model: chat})

		require.Empty(t, eventsByType(collectEvents(t, ag.Run(t.Context(), "d", "one")), EventError))
		svc.mu.Lock()
		svc.aliases[CompactModelAlias] = large
		svc.mu.Unlock()
		require.Empty(t, eventsByType(collectEvents(t, ag.Run(t.Context(), "d", "two")), EventError))

		assert.Equal(t, []llmapi.ModelEntry{chat, small, chat, chat, large, chat}, svc.models)
	})

	t.Run("compact forwards tool instructions to the summarizer", func(t *testing.T) {
		tests := []struct {
			name         string
			instructions string
			wantPrompt   string
		}{
			{name: "without instructions", wantPrompt: SummarizePrompt},
			{
				name:         "with instructions",
				instructions: "Keep the failing test output verbatim.",
				wantPrompt: SummarizePrompt + "\n\nAdditional instructions for this summary:\n" +
					"Keep the failing test output verbatim.",
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				svc := &mockService{
					responses: []mockResponse{
						toolCallResponse("compact", "{}", "c1"),
						stopResponse("Summary of work so far"),
						stopResponse("Continuing from summary"),
					},
				}
				tool := &mockTool{
					name: "compact",
					result: ToolResult{
						Content:             "Compacting conversation...",
						Compact:             true,
						CompactInstructions: tt.instructions,
					},
				}
				ag := NewAgent(svc, NewRegistry(tool), noSkills(), newMockStore(), NoMemory(),
					Config{SystemPrompt: "test system prompt"})

				collectEvents(t, ag.Run(context.Background(), "d", "do stuff"))

				require.Equal(t, 3, svc.getCallCount())
				summarizeMsgs := svc.requests[1].Messages
				require.NotEmpty(t, summarizeMsgs)
				last := summarizeMsgs[len(summarizeMsgs)-1]
				assert.Equal(t, llmapi.RoleUser, last.Role)
				assert.Equal(t, tt.wantPrompt, last.Content)
			})
		}
	})

	t.Run("compact failure LLM error falls through", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("compact", "{}", "c1"),
				// summarize() fails
				{err: errors.New("api timeout")},
				// agent continues with error fed back
				stopResponse("I see the error"),
			},
		}
		store := newMockStore()
		tool := &mockTool{
			name:   "compact",
			result: ToolResult{Content: "Compacting conversation...", Compact: true},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "do stuff")
		events := collectEvents(t, it)

		require.Equal(t, 3, svc.getCallCount())

		// Original messages + error tool result in third call
		thirdMsgs := svc.requests[2].Messages
		var foundErrorTool bool
		for _, msg := range thirdMsgs {
			if msg.Role == llmapi.RoleTool && contains(msg.Content, "Compaction failed") {
				foundErrorTool = true
			}
		}
		assert.True(t, foundErrorTool, "should contain error tool result")

		// EventCompacting emitted, but NOT EventCompacted
		assert.True(t, hasEventType(events, EventCompacting))
		assert.False(t, hasEventType(events, EventCompacted))
		assert.True(t, hasEventType(events, EventDone))

		// No archived dialogue in store (compaction failed)
		_, ok := store.getDialogue("d-archived")
		assert.False(t, ok)
	})

	t.Run("compact failure stream error falls through", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("compact", "{}", "c1"),
				// summarize() stream error
				{chunks: []string{"partial"}, finishReason: llmapi.FinishReasonStop, streamErr: errors.New("connection reset")},
				stopResponse("I see"),
			},
		}
		store := newMockStore()
		tool := &mockTool{
			name:   "compact",
			result: ToolResult{Content: "Compacting conversation...", Compact: true},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "do stuff")
		events := collectEvents(t, it)

		assert.True(t, hasEventType(events, EventCompacting))
		assert.False(t, hasEventType(events, EventCompacted))
		assert.True(t, hasEventType(events, EventDone))

		_, ok := store.getDialogue("d-archived")
		assert.False(t, ok)
	})

	t.Run("Ctrl-C during compaction cancels gracefully", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("compact", "{}", "c1"),
				// summarize() fails because context is cancelled
				{err: context.Canceled},
				// never reached — context cancelled
				stopResponse("unreachable"),
			},
		}
		store := newMockStore()
		tool := &mockTool{
			name: "compact",
			executeFn: func(_ context.Context, _ string) ToolResult {
				cancel() // simulate Ctrl-C
				return ToolResult{Content: "Compacting conversation...", Compact: true}
			},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(ctx, "d", "do stuff")
		events := collectEventsWithTimeout(t, it, 5*time.Second)

		// No compacted dialogue should be created
		assert.False(t, hasEventType(events, EventCompacted))
		assert.False(t, hasEventType(events, EventDone))

		// No archive created
		_, ok := store.getDialogue("d-archived")
		assert.False(t, ok)
	})

	t.Run("compact overwrites dialogue and archives old messages", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("compact", "{}", "c1"),
				stopResponse("Summary text"),
				stopResponse("Post-compact response"),
			},
		}
		store := newMockStore()
		// Pre-populate with history
		oldMessages := []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "old question"},
			{Role: llmapi.RoleAssistant, Content: "old answer"},
		}
		store.mu.Lock()
		store.data["d"] = dialoguemanager.Dialogue{
			ID: "d", Messages: oldMessages, Version: 1,
		}
		store.mu.Unlock()

		tool := &mockTool{
			name:   "compact",
			result: ToolResult{Content: "Compacting conversation...", Compact: true},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys"})

		it := ag.Run(context.Background(), "d", "new question")
		_ = collectEvents(t, it)

		// Current dialogue (same ID) now has compacted messages
		curD, ok := store.getDialogue("d")
		assert.True(t, ok)
		require.GreaterOrEqual(t, len(curD.Messages), 2)
		assert.True(t, strings.HasPrefix(curD.Messages[1].Content, CompactSummaryPrefix),
			"dialogue should be overwritten with compacted summary")

		// Archived dialogue has old messages
		archivedD, ok := store.getDialogue("d-archived")
		assert.True(t, ok)
		assert.NotEmpty(t, archivedD.Messages)
	})

	t.Run("re-compaction does not overwrite previous archive", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("compact", "{}", "c1"),
				stopResponse("Re-summary"),
				stopResponse("Continuing"),
			},
		}
		store := newMockStore()
		store.mu.Lock()
		store.data["d"] = dialoguemanager.Dialogue{
			ID: "d",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleUser, Content: "prev summary"},
			},
			Version: 1,
		}
		// Pre-existing archive from a first compaction.
		store.data["d-archived"] = dialoguemanager.Dialogue{
			ID: "d-archived",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleUser, Content: "original messages"},
			},
			Version: 1,
		}
		store.mu.Unlock()

		tool := &mockTool{
			name:   "compact",
			result: ToolResult{Content: "Compacting conversation...", Compact: true},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys"})

		it := ag.Run(context.Background(), "d", "more work")
		events := collectEvents(t, it)

		compactedEvents := eventsByType(events, EventCompacted)
		require.Len(t, compactedEvents, 1)

		// The first archive must not have been overwritten.
		first, ok := store.getDialogue("d-archived")
		assert.True(t, ok, "first archive must still exist")
		assert.Equal(t, "original messages", first.Messages[1].Content,
			"first archive content must be preserved")

		// The second archive should be stored under d-archived-2.
		second, ok := store.getDialogue("d-archived-2")
		assert.True(t, ok, "second archive should exist as d-archived-2")
		assert.Equal(t, "prev summary", second.Messages[1].Content)

		// Event should reference the actual archived ID.
		assert.Equal(t, "d-archived-2", compactedEvents[0].ArchivedDialogueID)
	})

	t.Run("EventCompacting and EventCompacted emitted in correct order", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("compact", "{}", "c1"),
				stopResponse("Summary"),
				stopResponse("Done"),
			},
		}
		store := newMockStore()
		tool := &mockTool{
			name:   "compact",
			result: ToolResult{Content: "Compacting conversation...", Compact: true},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "go")
		events := collectEvents(t, it)

		var compactingIdx, compactedIdx, doneIdx int
		for i, ev := range events {
			switch ev.Type {
			case EventCompacting:
				compactingIdx = i
			case EventCompacted:
				compactedIdx = i
			case EventDone:
				doneIdx = i
			}
		}
		assert.Less(t, compactingIdx, compactedIdx, "compacting before compacted")
		assert.Less(t, compactedIdx, doneIdx, "compacted before done")
	})

	t.Run("compact emits EventDone before post-compaction events", func(t *testing.T) {
		// Reproduces the "com" bug: after compaction the agent loop
		// continues to a new LLM call without emitting EventDone.
		// The TUI never receives a turn boundary, so:
		//  - the compact Turn is never closed (currentTurn stays set)
		//  - any short text the LLM streams before its next tool
		//    call is finalized as a standalone message ("com")
		//  - the next tool call merges into the compact Turn
		//
		// The fix emits EventDone after successful compaction so the
		// TUI can close the compact Turn before new events arrive.
		svc := &mockService{
			responses: []mockResponse{
				// 1. LLM generates text, then calls compact
				{
					chunks:       []string{"Let me compact"},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls: []llmapi.ToolCall{{
						ID: "c1", Type: llmapi.ToolTypeFunction,
						Function: llmapi.FunctionCall{Name: "compact", Arguments: "{}"},
					}},
				},
				// 2. summarize() call
				stopResponse("Summary of work"),
				// 3. post-compaction: LLM generates short text + tool call
				{
					chunks:       []string{"com"},
					finishReason: llmapi.FinishReasonToolCall,
					toolCalls: []llmapi.ToolCall{{
						ID: "c2", Type: llmapi.ToolTypeFunction,
						Function: llmapi.FunctionCall{Name: "read_file", Arguments: `{"path":"x"}`},
					}},
				},
				// 4. after read_file result, LLM finishes
				stopResponse("Done"),
			},
		}
		store := newMockStore()
		compactTool := &mockTool{
			name:   "compact",
			result: ToolResult{Content: "Compacting conversation...", Compact: true},
		}
		readTool := &mockTool{
			name:   "read_file",
			result: ToolResult{Content: "file contents"},
		}
		ag := NewAgent(svc, NewRegistry(compactTool, readTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "do stuff")
		events := collectEvents(t, it)

		// Find the compact tool result and the first post-compaction text.
		var compactResultIdx, firstPostTextIdx int
		compactResultFound := false
		for i, ev := range events {
			if ev.Type == EventToolResult && ev.ToolName == "compact" {
				compactResultIdx = i
				compactResultFound = true
			}
			if compactResultFound && ev.Type == EventText && ev.Text == "com" {
				firstPostTextIdx = i
				break
			}
		}
		require.True(t, compactResultFound, "should have compact tool result")
		require.NotZero(t, firstPostTextIdx, "should have post-compaction text")

		// There must be an EventDone between the compact result and
		// the post-compaction text, so the TUI can close the compact
		// Turn before new events arrive.
		var doneFound bool
		for i := compactResultIdx + 1; i < firstPostTextIdx; i++ {
			if events[i].Type == EventDone {
				doneFound = true
				break
			}
		}
		assert.True(t, doneFound,
			"EventDone must appear between compact tool result and post-compaction text")
	})

	t.Run("compact preserves activated skill content", func(t *testing.T) {
		// Simulate: user asks something, LLM activates skill tool,
		// then LLM calls compact. After compaction the skill content
		// should be re-injected into the compacted messages.
		svc := &mockService{
			responses: []mockResponse{
				// 1. LLM calls the skill tool
				toolCallResponse("skill", `{"name":"review"}`, "c1"),
				// 2. LLM calls compact
				toolCallResponse("compact", "{}", "c2"),
				// 3. Summarize call
				stopResponse("Summary of work"),
				// 4. Post-compaction
				stopResponse("Continuing"),
			},
		}
		store := newMockStore()

		skillContent := `<skill_content name="review">` +
			"\nReview the code.\n</skill_content>"
		skillTool := &mockTool{
			name:   "skill",
			result: ToolResult{Content: skillContent},
		}
		compactTool := &mockTool{
			name:   "compact",
			result: ToolResult{Content: "compacting...", Compact: true},
		}
		ag := NewAgent(svc, NewRegistry(skillTool, compactTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "review this")
		_ = collectEvents(t, it)

		// Compacted dialogue (same ID) should have skill content at position 1.
		d, ok := store.getDialogue("d")
		require.True(t, ok)
		require.GreaterOrEqual(t, len(d.Messages), 3,
			"should have system + skill + summary")
		assert.Equal(t, llmapi.RoleSystem, d.Messages[1].Role)
		assert.Contains(t, d.Messages[1].Content, `<skill_content name="review">`)

		// Post-compaction LLM request should include the preserved skill.
		postReq := svc.requests[len(svc.requests)-1]
		var foundSkill bool
		for _, msg := range postReq.Messages {
			if msg.Role == llmapi.RoleSystem &&
				contains(msg.Content, `<skill_content name="review">`) {
				foundSkill = true
			}
		}
		assert.True(t, foundSkill,
			"post-compaction request should include preserved skill content")
	})

	t.Run("compact deduplicates multiple activations of same skill", func(t *testing.T) {
		msgs := []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleTool, Content: `<skill_content name="x">` + "\nbody\n</skill_content>", ToolCallID: "c1"},
			{Role: llmapi.RoleTool, Content: `<skill_content name="x">` + "\nbody\n</skill_content>", ToolCallID: "c2"},
			{Role: llmapi.RoleTool, Content: `<skill_content name="y">` + "\nother\n</skill_content>", ToolCallID: "c3"},
		}
		preserved := extractSkillContent(msgs)
		assert.Len(t, preserved, 2, "should deduplicate identical skill content")
	})

	t.Run("compact preserves resource messages after compaction", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("compact", "{}", "c1"),
				stopResponse("Summary"),
				stopResponse("Done"),
			},
		}
		store := newMockStore()
		tool := &mockTool{
			name:   "compact",
			result: ToolResult{Content: "Compacting conversation...", Compact: true},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		uri, _ := workspaceapi.ParseURI("file:///test.go")
		_ = ag.AddContextResource(context.Background(), uri, "package main")

		it := ag.Run(context.Background(), "d", "go")
		_ = collectEvents(t, it)

		// Post-compaction request should have resource message
		require.Equal(t, 3, svc.getCallCount())
		postMsgs := svc.requests[2].Messages
		var foundResource bool
		for _, msg := range postMsgs {
			if msg.Role == llmapi.RoleSystem && contains(msg.Content, "package main") {
				foundResource = true
			}
		}
		assert.True(t, foundResource, "post-compaction request should include resource messages")
	})
}

func TestClearContext(t *testing.T) {
	t.Run("wraps plan with markers and emits EventCompacted", func(t *testing.T) {
		planContent := "Plan approved. Saved to /tmp/plan.md\n\n## Step 1\nDo something"
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("exit_plan", "{}", "ep1"),
				// After clearContext the agent continues with a new LLM call.
				stopResponse("Starting work on the plan"),
			},
		}
		store := newMockStore()
		tool := &mockTool{
			name:   "exit_plan",
			result: ToolResult{Content: planContent, ApprovedPlan: &dialoguemanager.ApprovedPlan{Path: "/tmp/plan.md", Body: planContent}, ClearContext: true},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys"})

		it := ag.Run(context.Background(), "d", "create a plan")
		events := collectEvents(t, it)

		compactedEvents := eventsByType(events, EventCompacted)
		require.Len(t, compactedEvents, 1)
		assert.Equal(t, "d-archived", compactedEvents[0].ArchivedDialogueID)

		// The stored dialogue must persist the approved plan as first-class state.
		d, ok := store.getDialogue("d")
		require.True(t, ok)
		require.NotNil(t, d.ApprovedPlan, "stored dialogue should contain approved plan metadata")
		assert.Equal(t, "/tmp/plan.md", d.ApprovedPlan.Path)
		assert.Equal(t, planContent, d.ApprovedPlan.Body)
	})

	t.Run("persists user message anchoring approved plan so follow-ups have a user turn", func(t *testing.T) {
		// Regression: after exit_plan_mode approval the agent used to persist
		// only [system] as the new dialogue messages, with the plan kept as
		// out-of-band ApprovedPlan metadata. When implementation finished and
		// the user followed up, the persisted dialogue shape was
		//
		//	[system, assistant(tool_use), tool, ..., assistant(text), user(followup)]
		//
		// which Anthropic rejects because messages.0 is an assistant tool_use
		// without a preceding user turn (the system block is extracted out of
		// the messages array). The fix is to persist the approved plan as a
		// RoleUser message inside Messages, matching the TUI's replay path.
		planContent := "## Step 1\nDo something"
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("exit_plan", "{}", "ep1"),
				toolCallResponse("read_file", `{"path":"x"}`, "rf1"),
				stopResponse("Implementation complete"),
			},
		}
		store := newMockStore()
		exitPlan := &mockTool{
			name: "exit_plan",
			result: ToolResult{
				Content:      "Plan approved. Saved to /tmp/plan.md\n\n" + planContent,
				ApprovedPlan: &dialoguemanager.ApprovedPlan{Path: "/tmp/plan.md", Body: planContent},
				ClearContext: true,
			},
		}
		readFile := &mockTool{
			name:   "read_file",
			result: ToolResult{Content: "file contents"},
		}
		ag := NewAgent(svc, NewRegistry(exitPlan, readFile), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys"})

		_ = collectEvents(t, ag.Run(context.Background(), "d", "create a plan"))

		stored, ok := store.getDialogue("d")
		require.True(t, ok)
		require.GreaterOrEqual(t, len(stored.Messages), 2,
			"cleared dialogue must have at least system+user anchoring the plan")
		assert.Equal(t, llmapi.RoleSystem, stored.Messages[0].Role)
		assert.Equal(t, llmapi.RoleUser, stored.Messages[1].Role,
			"second message must be a user turn so subsequent assistant tool_use turns are valid")
		assert.Contains(t, stored.Messages[1].Content, "Plan approved. Saved to /tmp/plan.md")
		assert.Contains(t, stored.Messages[1].Content, planContent)

		// Assistant tool-use messages must come AFTER the user anchor, never
		// before it.
		var sawUser bool
		for _, msg := range stored.Messages {
			if msg.Role == llmapi.RoleUser {
				sawUser = true
				continue
			}
			if msg.Role == llmapi.RoleAssistant && len(msg.ToolCalls) > 0 {
				assert.True(t, sawUser,
					"assistant tool_use message appeared before any user message: %+v", msg)
			}
		}
	})

	t.Run("follow-up after exit_plan does not start with assistant tool_use", func(t *testing.T) {
		// Drives a full turn after clearContext + a follow-up user message,
		// then asserts the captured LLM request would be valid for Anthropic
		// (which rejects messages.0 being assistant or messages.N being a
		// tool_use without an immediately following tool_result).
		planContent := "## Step 1\nImplement"
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("exit_plan", "{}", "ep1"),
				toolCallResponse("read_file", `{"path":"x"}`, "rf1"),
				stopResponse("All done."),
				stopResponse("Follow-up answer"),
			},
		}
		store := newMockStore()
		exitPlan := &mockTool{
			name: "exit_plan",
			result: ToolResult{
				Content:      "Plan approved. Saved to /tmp/plan.md\n\n" + planContent,
				ApprovedPlan: &dialoguemanager.ApprovedPlan{Path: "/tmp/plan.md", Body: planContent},
				ClearContext: true,
			},
		}
		readFile := &mockTool{
			name:   "read_file",
			result: ToolResult{Content: "file contents"},
		}
		ag := NewAgent(svc, NewRegistry(exitPlan, readFile), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys"})

		_ = collectEvents(t, ag.Run(context.Background(), "d", "create a plan"))
		_ = collectEvents(t, ag.Run(context.Background(), "d", "any follow-up question"))

		require.GreaterOrEqual(t, len(svc.requests), 4,
			"expected at least one request for the follow-up turn after clearContext")
		followUpReq := svc.requests[len(svc.requests)-1]
		require.NotEmpty(t, followUpReq.Messages)

		// Strip system messages to mirror what providers like Anthropic do
		// when extracting the system block out of the messages array.
		var nonSystem []llmapi.Message
		for _, msg := range followUpReq.Messages {
			if msg.Role == llmapi.RoleSystem {
				continue
			}
			nonSystem = append(nonSystem, msg)
		}
		require.NotEmpty(t, nonSystem, "follow-up request must contain at least one non-system message")
		assert.Equal(t, llmapi.RoleUser, nonSystem[0].Role,
			"first non-system message must be a user turn (Anthropic rejects assistant-first)")
		for i, msg := range nonSystem {
			if msg.Role != llmapi.RoleAssistant || len(msg.ToolCalls) == 0 {
				continue
			}
			require.Less(t, i+1, len(nonSystem),
				"assistant tool_use at end of request has no following tool_result")
			next := nonSystem[i+1]
			assert.Equal(t, llmapi.RoleTool, next.Role,
				"assistant tool_use must be immediately followed by a tool_result (got %s at index %d)",
				next.Role, i+1)
		}
	})

	t.Run("plan survives auto-compaction with file path", func(t *testing.T) {
		planPath := "/tmp/plans/20260319-120000-my-feature.md"
		planBody := "## The Plan\nStep 1: Do X\nStep 2: Do Y"
		planContent := fmt.Sprintf("Plan approved. Saved to %s\n\n%s", planPath, planBody)
		countCalls := 0
		svc := &mockService{
			responses: []mockResponse{
				// 1st call (from the resumed agent after clearContext): summarize for auto-compact
				stopResponse("Summary of work so far"),
				// 2nd call: post-compaction response
				stopResponse("Continuing after compaction"),
			},
			contextWindowN: 1000,
			countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
				countCalls++
				if countCalls <= 1 {
					return 900, nil // triggers auto-compact
				}
				return 100, nil
			},
		}
		store := newMockStore()

		// Pre-seed the store with approved-plan metadata plus some work.
		store.mu.Lock()
		store.data["d"] = dialoguemanager.Dialogue{
			ID:           "d",
			ApprovedPlan: &dialoguemanager.ApprovedPlan{Path: planPath, Body: planContent},
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleAssistant, Content: "I'll start working on step 1..."},
			},
			Version: 1,
		}
		store.mu.Unlock()

		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys", Model: llmapi.ModelEntry{ContextWindow: 1000}})

		it := ag.Run(context.Background(), "d", "continue working")
		events := collectEvents(t, it)

		// Auto-compact should have triggered.
		assert.True(t, hasEventType(events, EventCompacted))

		// After compaction, the plan (including file path) must be in the stored dialogue.
		d, ok := store.getDialogue("d")
		require.True(t, ok)
		require.NotNil(t, d.ApprovedPlan, "approved plan metadata must survive auto-compaction")
		assert.Contains(t, d.ApprovedPlan.Path, planPath,
			"plan file path must be preserved after compaction")
		assert.Contains(t, d.ApprovedPlan.Body, planBody,
			"plan body must be preserved after compaction")
	})

	t.Run("plan survives repeated compactions", func(t *testing.T) {
		planContent := "Plan approved.\n\n## The Plan\nStep 1: Do X"
		countCalls := 0
		svc := &mockService{
			responses: []mockResponse{
				// 1st: summarize for first auto-compact
				stopResponse("First summary"),
				// 2nd: summarize for second auto-compact
				stopResponse("Second summary"),
				// 3rd: post-compaction response
				stopResponse("Done"),
			},
			contextWindowN: 1000,
			countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
				countCalls++
				if countCalls <= 2 {
					return 900, nil // triggers auto-compact twice
				}
				return 100, nil
			},
		}
		store := newMockStore()

		// Pre-seed with approved-plan metadata (as if one compaction already happened).
		store.mu.Lock()
		store.data["d"] = dialoguemanager.Dialogue{
			ID:           "d",
			ApprovedPlan: &dialoguemanager.ApprovedPlan{Body: planContent},
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleUser, Content: CompactSummaryPrefix + "Prior summary"},
				{Role: llmapi.RoleAssistant, Content: "Working on it..."},
			},
			Version: 1,
		}
		store.mu.Unlock()

		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys", Model: llmapi.ModelEntry{ContextWindow: 1000}})

		it := ag.Run(context.Background(), "d", "keep going")
		events := collectEvents(t, it)

		compactedEvents := eventsByType(events, EventCompacted)
		require.GreaterOrEqual(t, len(compactedEvents), 1,
			"at least one compaction should occur")

		// After repeated compaction, the plan must still be present.
		d, ok := store.getDialogue("d")
		require.True(t, ok)
		require.NotNil(t, d.ApprovedPlan)
		assert.Contains(t, d.ApprovedPlan.Body, planContent,
			"approved plan must survive repeated compactions")
	})

	t.Run("approved plan compaction keeps resume instructions across repeats", func(t *testing.T) {
		planContent := "Plan approved. Saved to /tmp/plan.md\n\n## The Plan\nStep 1: Do X"
		countCalls := 0
		svc := &mockService{
			responses: []mockResponse{
				stopResponse("Progress after compact 1"),
				stopResponse("Progress after compact 2"),
				stopResponse("Done"),
			},
			contextWindowN: 1000,
			countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
				countCalls++
				if countCalls <= 2 {
					return 900, nil
				}
				return 100, nil
			},
		}
		store := newMockStore()

		store.mu.Lock()
		store.data["d"] = dialoguemanager.Dialogue{
			ID:           "d",
			ApprovedPlan: &dialoguemanager.ApprovedPlan{Path: "/tmp/plan.md", Body: planContent},
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleAssistant, Content: "Working on it..."},
			},
			Version: 1,
		}
		store.mu.Unlock()

		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys", Model: llmapi.ModelEntry{ContextWindow: 1000}})

		it := ag.Run(context.Background(), "d", "keep going")
		events := collectEvents(t, it)
		assert.True(t, hasEventType(events, EventCompacted))

		stored, ok := store.getDialogue("d")
		require.True(t, ok)
		require.GreaterOrEqual(t, len(stored.Messages), 3)
		require.NotNil(t, stored.ApprovedPlan)
		assert.Equal(t, planContent, stored.ApprovedPlan.Body)
		assert.Equal(t, llmapi.RoleUser, stored.Messages[2].Role)
		assert.Contains(t, stored.Messages[2].Content, "Continue executing the approved plan immediately")
		assert.Contains(t, stored.Messages[2].Content, "Do NOT create a new plan")
	})
}

// assertToolCallPresent verifies that a tool result message with the given
// ToolCallID exists and has the expected content.
func assertToolCallPresent(t *testing.T, msgs []llmapi.Message, toolCallID, wantContent string) {
	t.Helper()
	for _, msg := range msgs {
		if msg.Role == llmapi.RoleTool && msg.ToolCallID == toolCallID {
			assert.Equal(t, wantContent, msg.Content)
			return
		}
	}
	t.Errorf("expected tool result %q to be present, but not found", toolCallID)
}

func TestToolResultsNotDropped(t *testing.T) {
	t.Run("DropToolResultIDs returned by tools are ignored", func(t *testing.T) {
		// Turn 1: LLM calls read → gets content (call_r1)
		// Turn 2: LLM calls read again → returns DropToolResultIDs for call_r1
		// Turn 3: LLM produces final response
		// Verify: call_r1 is still present (drops are disabled for cache stability)
		var callCount int
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("read", `{"path":"a.txt"}`, "call_r1"),
				toolCallResponse("read", `{"path":"a.txt"}`, "call_r2"),
				stopResponse("done"),
			},
		}
		store := newMockStore()
		readTool := &mockTool{
			name: "read",
			executeFn: func(_ context.Context, _ string) ToolResult {
				callCount++
				if callCount == 1 {
					return ToolResult{Content: "file contents v1"}
				}
				return ToolResult{
					Content:           "file contents v2",
					DropToolResultIDs: []string{"call_r1"},
				}
			},
		}
		ag := NewAgent(svc, NewRegistry(readTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "read a.txt twice")
		events := collectEvents(t, it)
		assert.True(t, hasEventType(events, EventDone))

		// Both reads should be present — drops are disabled.
		require.Equal(t, 3, svc.getCallCount())
		thirdReq := svc.requests[2]
		assertToolCallPresent(t, thirdReq.Messages, "call_r1", "file contents v1")
		assertToolCallPresent(t, thirdReq.Messages, "call_r2", "file contents v2")
	})
}

func TestStaleReadsRetained(t *testing.T) {
	t.Run("read_file called twice retains both results", func(t *testing.T) {
		// Drops are disabled for prompt caching stability.
		// Both reads should remain in the conversation.
		var callCount int
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("read", `{"path":"a.txt"}`, "call_r1"),
				toolCallResponse("read", `{"path":"a.txt"}`, "call_r2"),
				stopResponse("done"),
			},
		}
		store := newMockStore()
		readTool := &mockTool{
			name: "read",
			executeFn: func(_ context.Context, _ string) ToolResult {
				callCount++
				if callCount == 1 {
					return ToolResult{Content: "file contents v1"}
				}
				return ToolResult{
					Content:           "file contents v2",
					DropToolResultIDs: []string{"call_r1"},
				}
			},
		}
		ag := NewAgent(svc, NewRegistry(readTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "read a.txt twice")
		events := collectEvents(t, it)
		assert.True(t, hasEventType(events, EventDone))

		require.Equal(t, 3, svc.getCallCount())
		thirdReq := svc.requests[2]
		assertToolCallPresent(t, thirdReq.Messages, "call_r1", "file contents v1")
		assertToolCallPresent(t, thirdReq.Messages, "call_r2", "file contents v2")
	})

	t.Run("apply_patch after read_file retains the read result", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("read", `{"path":"a.txt"}`, "call_r1"),
				toolCallResponse("patch", `{}`, "call_p1"),
				stopResponse("done"),
			},
		}
		store := newMockStore()
		readTool := &mockTool{
			name:   "read",
			result: ToolResult{Content: "file contents"},
		}
		patchTool := &mockTool{
			name: "patch",
			executeFn: func(_ context.Context, _ string) ToolResult {
				return ToolResult{
					Content:           "applied 1/1 operations successfully",
					DropToolResultIDs: []string{"call_r1"},
				}
			},
		}
		ag := NewAgent(svc, NewRegistry(readTool, patchTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "read then patch")
		events := collectEvents(t, it)
		assert.True(t, hasEventType(events, EventDone))

		require.Equal(t, 3, svc.getCallCount())
		thirdReq := svc.requests[2]
		assertToolCallPresent(t, thirdReq.Messages, "call_r1", "file contents")
	})
}

func TestSupersededErrorsRetained(t *testing.T) {
	t.Run("successful retry retains previous error", func(t *testing.T) {
		// Drops are disabled for prompt caching stability.
		// The errored result stays in the conversation alongside the success.
		var callCount int
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("run", `{"cmd":"go test"}`, "call_e1"),
				toolCallResponse("run", `{"cmd":"go test"}`, "call_s1"),
				stopResponse("done"),
			},
		}
		store := newMockStore()
		runTool := &mockTool{
			name: "run",
			executeFn: func(_ context.Context, _ string) ToolResult {
				callCount++
				if callCount == 1 {
					return ToolResult{Content: "FAIL: compilation error", IsError: true}
				}
				return ToolResult{Content: "PASS: all tests passed"}
			},
		}
		ag := NewAgent(svc, NewRegistry(runTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "run tests")
		events := collectEvents(t, it)
		assert.True(t, hasEventType(events, EventDone))

		require.Equal(t, 3, svc.getCallCount())
		thirdReq := svc.requests[2]
		assertToolCallPresent(t, thirdReq.Messages, "call_e1", "FAIL: compilation error")
		assertToolCallPresent(t, thirdReq.Messages, "call_s1", "PASS: all tests passed")
	})

	t.Run("multiple errors all retained after success", func(t *testing.T) {
		var callCount int
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("run", `{"cmd":"go test"}`, "call_e1"),
				toolCallResponse("run", `{"cmd":"go test"}`, "call_e2"),
				toolCallResponse("run", `{"cmd":"go test"}`, "call_s1"),
				stopResponse("done"),
			},
		}
		store := newMockStore()
		runTool := &mockTool{
			name: "run",
			executeFn: func(_ context.Context, _ string) ToolResult {
				callCount++
				if callCount <= 2 {
					return ToolResult{Content: "FAIL", IsError: true}
				}
				return ToolResult{Content: "PASS"}
			},
		}
		ag := NewAgent(svc, NewRegistry(runTool), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test"})

		it := ag.Run(context.Background(), "d", "run tests")
		events := collectEvents(t, it)
		assert.True(t, hasEventType(events, EventDone))

		require.Equal(t, 4, svc.getCallCount())
		fourthReq := svc.requests[3]
		assertToolCallPresent(t, fourthReq.Messages, "call_e1", "FAIL")
		assertToolCallPresent(t, fourthReq.Messages, "call_e2", "FAIL")
		assertToolCallPresent(t, fourthReq.Messages, "call_s1", "PASS")
	})
}

func TestNoTransientContextHint(t *testing.T) {
	// The dynamic context hint was removed because its varying content
	// (percentage, token count) landed on the system cache breakpoint
	// and busted the prompt cache every iteration. Compaction guidance
	// is now static in the system prompt.
	svc := &mockService{
		responses: []mockResponse{stopResponse("noted")},
		// Simulate 80% context usage.
		countTokensFn:  func(llmapi.ModelEntry, []llmapi.Message) (int, error) { return 8000, nil },
		contextWindowN: 10000,
	}
	store := newMockStore()
	store.mu.Lock()
	store.data["d"] = dialoguemanager.Dialogue{
		ID: "d", Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "q"},
			{Role: llmapi.RoleAssistant, Content: "a"},
		}, Version: 1,
	}
	store.mu.Unlock()

	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{
		SystemPrompt: "sys",
		Model:        llmapi.ModelEntry{ContextWindow: 10000},
	})
	it := ag.Run(context.Background(), "d", "new")
	_ = collectEvents(t, it)

	require.Equal(t, 1, svc.getCallCount())
	for _, msg := range svc.requests[0].Messages {
		if msg.Role == llmapi.RoleSystem {
			assert.NotContains(t, msg.Content, "tokens)",
				"no transient context hint should be injected — compaction guidance is in the static system prompt")
		}
	}
}

func dirURI(dir string) workspaceapi.URI {
	u, _ := workspaceapi.ParseURI("file://" + dir)
	return u
}

type nopFileSystem struct{}

func (nopFileSystem) URI(path string) (workspaceapi.URI, error) { return workspaceapi.URI{}, nil }
func (nopFileSystem) OpenFile(string, int, os.FileMode) (workspaceapi.File, error) {
	return nil, os.ErrNotExist
}
func (nopFileSystem) Remove(string) error                   { return nil }
func (nopFileSystem) Stat(string) (os.FileInfo, error)      { return nil, os.ErrNotExist }
func (nopFileSystem) ReadDir(string) ([]os.DirEntry, error) { return nil, nil }
func (nopFileSystem) MkdirAll(string, os.FileMode) error    { return nil }

type osFileSystem struct{}

func (osFileSystem) URI(path string) (workspaceapi.URI, error) {
	return workspaceapi.CurrentUserHostURI(path)
}
func (osFileSystem) OpenFile(path string, flag int, mode os.FileMode) (workspaceapi.File, error) {
	return os.OpenFile(path, flag, mode)
}
func (osFileSystem) Remove(path string) error                   { return os.Remove(path) }
func (osFileSystem) Stat(path string) (os.FileInfo, error)      { return os.Stat(path) }
func (osFileSystem) ReadDir(name string) ([]os.DirEntry, error) { return os.ReadDir(name) }
func (osFileSystem) MkdirAll(path string, perm os.FileMode) error {
	return os.MkdirAll(path, perm)
}

func TestDefaultSystemPrompt(t *testing.T) {
	prompt := DefaultSystemPrompt(dirURI("/workspace"))
	assert.Contains(t, prompt, "/workspace")
	assert.Contains(t, prompt, "coding assistant")
	assert.Contains(t, prompt, "tools")
	assert.Contains(t, prompt, "compact")

	// Tool strategy section recommends semantic tools.
	assert.Contains(t, prompt, "find_definition")
	assert.Contains(t, prompt, "outline_file")
	assert.Contains(t, prompt, "read_file")

	// Stronger directive language.
	assert.Contains(t, prompt, "always use")
	assert.Contains(t, prompt, "Do NOT")

	// Rune manages the context; the agent marks and pins rather than
	// watching its size.
	assert.Contains(t, prompt, "You do\n  not need to track the context's size")
	assert.NotContains(t, prompt, "Consider compaction")
	for _, tool := range []string{"document_read", "document_search", "document_list", pinToolName, markSubtaskTool, policyToolName} {
		assert.Contains(t, strings.ToLower(prompt), tool)
	}
	assert.NotContains(t, prompt, "read_output", "results are read as documents")
}

func TestSkillsInjectedPerTurn(t *testing.T) {
	// Create a temp skill directory with a skill.
	skillDir := t.TempDir()
	dir := filepath.Join(skillDir, "greet")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(`---
name: greet
description: Say hello
---
Greet the user warmly.
`), 0o644))

	registry := skills.NewRegistry(osFileSystem{}, dirURI(""), []string{skillDir}, nil)
	_, ok := registry.Get("greet")
	require.True(t, ok)

	svc := &mockService{responses: []mockResponse{stopResponse("hi")}}
	store := newMockStore()
	ag := NewAgent(svc, NewRegistry(&mockTool{name: "skill"}), registry, store, NoMemory(), Config{
		SystemPrompt: "test",
	})

	it := ag.Run(context.Background(), "d", "hello")
	_ = collectEvents(t, it)

	// The LLM request should include a transient skills system message.
	require.Equal(t, 1, svc.getCallCount())
	req := svc.requests[0]
	require.True(t, len(req.Messages) >= 3, "expected at least 3 messages (system + skills + user)")
	assert.Equal(t, llmapi.RoleSystem, req.Messages[1].Role)
	assert.Contains(t, req.Messages[1].Content, "greet")
	assert.Contains(t, req.Messages[1].Content, "skill tool")
	assert.Contains(t, req.Messages[1].Content, "- rune-hud:")
	assert.Contains(t, req.Messages[1].Content, "<builtin>/rune-hud/SKILL.md")

	// The persisted messages should NOT contain the skills message.
	d, ok := store.getDialogue("d")
	require.True(t, ok)
	for _, msg := range d.Messages {
		if msg.Role == llmapi.RoleSystem && msg.Content != "test" {
			t.Errorf("persisted messages should not contain transient skills message, found: %s", msg.Content)
		}
	}
}

func TestAgentDuplicateReadReturnsToolErrorWithoutPausing(t *testing.T) {
	svc := &mockService{}
	for i := range 25 {
		svc.responses = append(svc.responses, toolCallResponse("read_file", `{}`, fmt.Sprint(i)))
	}
	svc.responses = append(svc.responses, stopResponse("continued normally"))
	tool := &mockTool{name: "read_file", result: ToolResult{
		Content:         "L10: content\nL11: content\n",
		ReadObservation: &ReadObservation{Path: "/file", StartLine: 9, EndLine: 11},
	}}
	store := newMockStore()
	ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})
	events := collectEvents(t, ag.Run(context.Background(), "d", "read"))
	results := eventsByType(events, EventToolResult)
	require.GreaterOrEqual(t, len(results), 2)
	assert.False(t, results[0].IsError)
	assert.True(t, results[1].IsError)
	assert.Contains(t, results[1].ToolOutput, "already read lines 10–11")
	assert.NotContains(t, results[1].ToolOutput, "L10: content")
	assert.Empty(t, eventsByType(events, EventError))
	assert.Equal(t, 26, svc.getCallCount())
	thirdRequest := svc.requests[2].Messages
	duplicate := thirdRequest[len(thirdRequest)-1]
	assert.Equal(t, llmapi.RoleTool, duplicate.Role)
	assert.Equal(t, "1", duplicate.ToolCallID)
	assert.Contains(t, duplicate.Content, "already read lines 10–11")
	d, _ := store.getDialogue("d")
	for _, m := range d.Messages {
		assert.NotContains(t, m.Content, "Read progress warning")
		assert.NotContains(t, m.Content, "Paused this turn")
	}
	assert.Equal(t, "continued normally", d.Messages[len(d.Messages)-1].Content)
}

func TestReadCoverage(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prior      [][2]int
		start, end int
		duplicate  bool
	}{
		{"exact", [][2]int{{10, 20}}, 10, 20, true},
		{"subset", [][2]int{{10, 20}}, 12, 18, true},
		{"union", [][2]int{{15, 20}, {10, 15}}, 10, 20, true},
		{"overlapping union", [][2]int{{10, 17}, {15, 20}}, 12, 20, true},
		{"gap", [][2]int{{10, 14}, {15, 20}}, 10, 20, false},
		{"new first line", [][2]int{{10, 20}}, 9, 20, false},
		{"new last line", [][2]int{{10, 20}}, 10, 21, false},
		{"new section", [][2]int{{10, 20}}, 20, 30, false},
		{"empty range", [][2]int{{10, 20}}, 20, 20, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads readCoverage
			for _, span := range tc.prior {
				reads.record(&ReadObservation{Path: "/file", StartLine: span[0], EndLine: span[1]})
			}
			o := &ReadObservation{Path: "/file", StartLine: tc.start, EndLine: tc.end}
			assert.Equal(t, tc.duplicate, reads.contains(o))
			o.Path = "/other"
			assert.False(t, reads.contains(o))
			o.Path, o.ContentHash = "/file", [32]byte{1}
			assert.False(t, reads.contains(o))
		})
	}
}

func TestReadCoverageMutationAndBounds(t *testing.T) {
	var reads readCoverage
	for i := range 1000 {
		reads.record(&ReadObservation{Path: fmt.Sprint(i), EndLine: 10})
		require.LessOrEqual(t, len(reads.coverage), 256)
	}
	reads = readCoverage{}
	original := &ReadObservation{Path: "/file", EndLine: 10}
	reads.record(original)
	assert.True(t, reads.contains(original))
	changed := &ReadObservation{Path: "/file", EndLine: 10, ContentHash: [32]byte{1}}
	assert.False(t, reads.contains(changed))
	reads.record(changed)
	assert.False(t, reads.contains(original), "reverting a changed file must permit a fresh read")
	require.Len(t, reads.coverage, 1)
}

func TestAgentReadCoverageResetsEachRun(t *testing.T) {
	svc := &mockService{}
	for i := range 2 {
		svc.responses = append(svc.responses, toolCallResponse("read_file", `{}`, fmt.Sprint(i)), stopResponse("done"))
	}
	tool := &mockTool{name: "read_file", result: ToolResult{Content: "unchanged", ReadObservation: &ReadObservation{Path: "/file", EndLine: 100}}}
	ag := NewAgent(svc, NewRegistry(tool), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})
	for range 2 {
		events := collectEvents(t, ag.Run(context.Background(), "d", "read"))
		results := eventsByType(events, EventToolResult)
		require.Len(t, results, 1)
		assert.False(t, results[0].IsError)
		assert.Empty(t, eventsByType(events, EventError))
	}
}

func TestAgentReadCoverageIgnoresCappedAndFailedReads(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint(failed), func(t *testing.T) {
			svc := &mockService{}
			for i := range 20 {
				svc.responses = append(svc.responses, toolCallResponse("read_file", `{}`, fmt.Sprint(i)))
			}
			svc.responses = append(svc.responses, stopResponse("done"))
			tool := &mockTool{name: "read_file", result: ToolResult{
				Content: strings.Repeat("text\n", 1000), IsError: failed,
				ReadObservation: &ReadObservation{Path: "/file", EndLine: 1000},
			}}
			ag := NewAgent(svc, NewRegistry(tool), noSkills(), newMockStore(), NoMemory(), Config{
				SystemPrompt: "test", MaxToolOutputBytes: 100,
			})
			events := collectEvents(t, ag.Run(context.Background(), "d", "read"))
			assert.Empty(t, eventsByType(events, EventError))
			assert.Equal(t, 21, svc.getCallCount())
			for _, result := range eventsByType(events, EventToolResult) {
				assert.NotContains(t, result.ToolOutput, "already read")
			}
		})
	}
}

func TestAgentReadCoverageResetsAfterCompaction(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		t.Run(fmt.Sprint(automatic), func(t *testing.T) {
			first := toolCallResponse("read_file", `{}`, "read1")
			responses := []mockResponse{first}
			cfg := Config{SystemPrompt: "test"}
			if automatic {
				responses[0].usage = llmapi.Usage{TokensSent: 90000}
				cfg.Model.ContextWindow = 100000
			} else {
				responses = append(responses, toolCallResponse("compact", `{}`, "compact"))
			}
			responses = append(responses, stopResponse("summary"), toolCallResponse("read_file", `{}`, "read2"), stopResponse("done"))
			svc := &mockService{responses: responses}
			read := &mockTool{name: "read_file", result: ToolResult{Content: "content", ReadObservation: &ReadObservation{Path: "/file", EndLine: 10}}}
			compact := &mockTool{name: "compact", result: ToolResult{Compact: true}}
			ag := NewAgent(svc, NewRegistry(read, compact), noSkills(), newMockStore(), NoMemory(), cfg)
			events := collectEvents(t, ag.Run(context.Background(), "d", "read"))
			assert.Empty(t, eventsByType(events, EventError))
			require.NotEmpty(t, eventsByType(events, EventCompacted))
			reads := 0
			for _, result := range eventsByType(events, EventToolResult) {
				if result.ToolName == "read_file" {
					reads++
					assert.False(t, result.IsError, result.ToolOutput)
				}
			}
			assert.Equal(t, 2, reads)
		})
	}
}

func TestAgentDuplicateReadsInParallelBatch(t *testing.T) {
	response := toolCallResponse("read_file", `{}`, "read1")
	response.toolCalls = append(response.toolCalls, toolCallResponse("read_file", `{}`, "read2").toolCalls...)
	svc := &mockService{responses: []mockResponse{response, stopResponse("done")}}
	tool := &mockTool{name: "read_file", result: ToolResult{Content: "content", ReadObservation: &ReadObservation{Path: "/file", EndLine: 10}}}
	ag := NewAgent(svc, NewRegistry(tool), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})
	events := collectEvents(t, ag.Run(context.Background(), "d", "read"))
	assert.Empty(t, eventsByType(events, EventError))
	results := eventsByType(events, EventToolResult)
	require.Len(t, results, 2)
	assert.False(t, results[0].IsError)
	assert.True(t, results[1].IsError)
	assert.Contains(t, results[1].ToolOutput, "already read")
}

func TestCommitAttributionInjectedWithoutPersistence(t *testing.T) {
	svc := &mockService{responses: []mockResponse{stopResponse("hi")}}
	store := newMockStore()
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{
		SystemPrompt: "test",
		Attribution:  DefaultAttribution(),
		Model: llmapi.ModelEntry{
			Provider: "openai",
			Name:     "gpt-test",
		},
	})

	it := ag.Run(context.Background(), "d", "hello")
	_ = collectEvents(t, it)

	require.Equal(t, 1, svc.getCallCount())
	require.GreaterOrEqual(t, len(svc.requests[0].Messages), 3)
	assert.Contains(t, svc.requests[0].Messages[1].Content,
		"Co-Authored-By: Rune Agent (openai/gpt-test) <agent@rune.build>")

	d, ok := store.getDialogue("d")
	require.True(t, ok)
	for _, msg := range d.Messages {
		assert.NotContains(t, msg.Content, "Co-Authored-By: Rune Agent")
	}
}

func TestSkillsNotInjectedWhenEmpty(t *testing.T) {
	svc := &mockService{responses: []mockResponse{stopResponse("hi")}}
	reg := skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
	ag := NewAgent(svc, NewRegistry(&mockTool{name: "skill"}), reg, newMockStore(), NoMemory(), Config{
		SystemPrompt: "test",
	})

	it := ag.Run(context.Background(), "d", "hello")
	_ = collectEvents(t, it)

	require.Equal(t, 1, svc.getCallCount())
	req := svc.requests[0]
	// system + skills (builtins) + user messages.
	assert.Equal(t, 3, len(req.Messages))
	assert.Equal(t, llmapi.RoleSystem, req.Messages[0].Role)
	assert.Equal(t, llmapi.RoleSystem, req.Messages[1].Role) // builtin skills
	assert.Equal(t, llmapi.RoleUser, req.Messages[2].Role)
	assert.Contains(t, req.Messages[1].Content, "explore")
	assert.Contains(t, req.Messages[1].Content, "plan")
}

func TestSkillsListFollowsTheToolPolicy(t *testing.T) {
	skillDir := t.TempDir()
	for _, name := range []string{"acme-notes", "other"} {
		require.NoError(t, os.MkdirAll(filepath.Join(skillDir, name), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(skillDir, name, "SKILL.md"),
			[]byte("---\nname: "+name+"\ndescription: The "+name+" skill\n---\nbody\n"), 0o644))
	}
	reg := skills.NewRegistry(osFileSystem{}, dirURI(""), []string{skillDir}, nil)
	acmeOnly, err := toolpolicy.Parse([]string{"read_file", "skill(acme-*)"}, nil)
	require.NoError(t, err)

	cases := []struct {
		name    string
		tools   []Tool
		policy  toolpolicy.Policy
		want    []string
		notWant []string
	}{
		{name: "every skill without a policy", tools: []Tool{&mockTool{name: "skill"}},
			want: []string{"acme-notes:", "other:", "rune-hud:", "explore (agent)"}},
		{name: "only the skills the policy allows", tools: []Tool{&mockTool{name: "skill"}},
			policy: acmeOnly, want: []string{"acme-notes:"},
			notWant: []string{"other", "rune-hud", "explore"}},
		{name: "none without a skill tool", tools: []Tool{&mockTool{name: "read_file"}},
			notWant: []string{"acme-notes", "skill tool"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &mockService{responses: []mockResponse{stopResponse("hi")}}
			ag := NewAgent(svc, NewRegistry(tc.tools...), reg, newMockStore(), NoMemory(), Config{
				SystemPrompt: "test", Tools: tc.policy,
			})
			_ = collectEvents(t, ag.Run(context.Background(), "d", "hello"))

			require.Equal(t, 1, svc.getCallCount())
			var system []string
			for _, m := range svc.requests[0].Messages {
				if m.Role == llmapi.RoleSystem {
					system = append(system, m.Content)
				}
			}
			all := strings.Join(system, "\n")
			for _, w := range tc.want {
				assert.Contains(t, all, "- "+w)
			}
			for _, w := range tc.notWant {
				assert.NotContains(t, all, w)
			}
		})
	}
}

func TestAgentRun_UnlimitedIterations(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config Config
	}{
		{name: "default", config: Config{SystemPrompt: "test"}},
		{name: "explicit zero", config: Config{SystemPrompt: "test", MaxIterations: 0}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			responses := make([]mockResponse, 501)
			for i := range responses {
				responses[i] = toolCallResponse("t", "{}", fmt.Sprintf("c%d", i))
			}
			responses = append(responses, stopResponse("Done!"))
			svc := &mockService{responses: responses}
			store := newMockStore()
			registry := NewRegistry(&mockTool{name: "t", result: ToolResult{Content: "ok"}})
			ag := NewAgent(svc, registry, noSkills(), store, NoMemory(), tt.config)

			events := collectEvents(t, ag.Run(context.Background(), "d", "keep going"))

			assert.Equal(t, len(responses), svc.getCallCount())
			assert.Empty(t, eventsByType(events, EventError))
			assert.Len(t, eventsByType(events, EventToolResult), 501)
			assert.Len(t, eventsByType(events, EventDone), 1)
			d, ok := store.getDialogue("d")
			require.True(t, ok)
			require.NotEmpty(t, d.Messages)
			assert.Equal(t, "Done!", d.Messages[len(d.Messages)-1].Content)
		})
	}
}

func TestNewAgent_DefaultMaxIterations(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config Config
		want   int
	}{
		{name: "default", config: Config{}, want: 0},
		{name: "explicit zero", config: Config{MaxIterations: 0}, want: 0},
		{name: "negative uses default", config: Config{MaxIterations: -5}, want: 0},
		{name: "positive limit", config: Config{MaxIterations: 10}, want: 10},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), newMockStore(), NoMemory(), tt.config)
			assert.Equal(t, tt.want, ag.config.MaxIterations)
		})
	}
}

func TestAgentMaxOutputTokens(t *testing.T) {
	svc := &mockService{responses: []mockResponse{stopResponse("hi")}}
	ag := NewAgent(svc, NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{SystemPrompt: "test"})

	assert.Zero(t, ag.MaxOutputTokens())
	ag.SetMaxOutputTokens(8192)
	assert.Equal(t, 8192, ag.MaxOutputTokens())

	it := ag.Run(context.Background(), "d", "hello")
	_ = collectEvents(t, it)

	require.Equal(t, 1, svc.getCallCount())
	require.Len(t, svc.requests, 1)
	assert.Equal(t, 8192, svc.requests[0].MaxOutputTokens)
}

func TestPersistMessages_AppendFallback(t *testing.T) {
	// Test that when Create returns ErrAlreadyExists, AppendMessages is called
	store := newMockStore()
	ctx := context.Background()

	// Pre-populate store so Create returns ErrAlreadyExists
	store.mu.Lock()
	store.data["d"] = dialoguemanager.Dialogue{ID: "d", Messages: []llmapi.Message{
		{Role: llmapi.RoleUser, Content: "old"},
	}}
	store.mu.Unlock()

	svc := &mockService{responses: []mockResponse{stopResponse("hi")}}
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

	it := ag.Run(ctx, "d", "new message")
	_ = collectEvents(t, it)

	store.mu.Lock()
	assert.Contains(t, store.appended, "d", "should have called AppendMessages")
	store.mu.Unlock()
}

func TestPersistMessages_AppendError(t *testing.T) {
	// When AppendMessages fails, the agent must surface the failure as a
	// visible EventError so a dropped turn is not lost silently.
	store := newMockStore()
	store.appendErr = errors.New("write error")

	// Pre-populate so Create → ErrAlreadyExists → AppendMessages → error
	store.mu.Lock()
	store.data["d"] = dialoguemanager.Dialogue{ID: "d", Messages: []llmapi.Message{
		{Role: llmapi.RoleUser, Content: "old"},
	}}
	store.mu.Unlock()

	svc := &mockService{responses: []mockResponse{stopResponse("hi")}}
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

	it := ag.Run(context.Background(), "d", "msg")
	events := collectEvents(t, it)

	errs := eventsByType(events, EventError)
	require.NotEmpty(t, errs, "persist failure must be surfaced as EventError")
	assert.ErrorContains(t, errs[0].Error, "persist messages")
	assert.ErrorContains(t, errs[0].Error, "write error")
}

func TestPersistMessages_ReloadsFullContextAcrossRuns(t *testing.T) {
	// A successful first turn must be reloaded so the second Run sees the
	// prior user+assistant messages, not just the latest user message.
	store := newMockStore()
	svc := &mockService{responses: []mockResponse{
		stopResponse("first answer"),
		stopResponse("second answer"),
	}}
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
		Config{SystemPrompt: "test"})

	_ = collectEvents(t, ag.Run(context.Background(), "d", "first question"))
	_ = collectEvents(t, ag.Run(context.Background(), "d", "second question"))

	svc.mu.Lock()
	defer svc.mu.Unlock()
	require.Len(t, svc.requests, 2)

	var contents []string
	for _, m := range svc.requests[1].Messages {
		contents = append(contents, m.Content)
	}
	assert.Contains(t, contents, "first question",
		"second turn must reload prior user message")
	assert.Contains(t, contents, "first answer",
		"second turn must reload prior assistant message")
	assert.Contains(t, contents, "second question")
}

func TestAgentAppendTurn(t *testing.T) {
	call := llmapi.Message{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{{
		ID: "skill-1", Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionCall{Name: "skill", Arguments: `{"name":"research"}`},
	}}}
	result := llmapi.Message{Role: llmapi.RoleTool, Content: "The notes say hi.", Name: "skill", ToolCallID: "skill-1"}
	reply := llmapi.Message{Role: llmapi.RoleAssistant, Content: "The notes say hi."}
	system := llmapi.Message{Role: llmapi.RoleSystem, Content: "test"}
	earlier := []llmapi.Message{
		system, {Role: llmapi.RoleUser, Content: "hello"}, {Role: llmapi.RoleAssistant, Content: "hi"},
	}
	image := llmapi.ContentPart{Type: llmapi.ContentPartTypeImageURL, ImageURL: "data:image/png;base64,AA=="}

	tests := []struct {
		name     string
		existing []llmapi.Message
		message  string
		opts     []RunOption
		replies  []llmapi.Message
		canceled bool
		want     []llmapi.Message
	}{
		{
			name:    "new dialogue",
			message: "/research go",
			replies: []llmapi.Message{call, result, reply},
			want:    []llmapi.Message{system, {Role: llmapi.RoleUser, Content: "/research go"}, call, result, reply},
		},
		{
			name:     "existing dialogue",
			existing: earlier,
			message:  "/research go",
			replies:  []llmapi.Message{call, result, reply},
			want:     append(slices.Clone(earlier), llmapi.Message{Role: llmapi.RoleUser, Content: "/research go"}, call, result, reply),
		},
		{
			name:    "display text and attachments",
			message: "see <attachment-1>",
			opts:    []RunOption{WithDisplayMessage("see shot.png"), WithAttachments([]llmapi.ContentPart{image})},
			replies: []llmapi.Message{call, result, reply},
			want: []llmapi.Message{system, {
				Role: llmapi.RoleUser, Content: "see shot.png",
				MultiContent: []llmapi.ContentPart{{Type: llmapi.ContentPartTypeText, Text: "see <attachment-1>"}, image},
			}, call, result, reply},
		},
		{
			name:    "tool result without output",
			message: "/research go",
			replies: []llmapi.Message{call, {Role: llmapi.RoleTool, Name: "skill", ToolCallID: "skill-1"}},
			want: []llmapi.Message{system, {Role: llmapi.RoleUser, Content: "/research go"}, call,
				{Role: llmapi.RoleTool, Content: emptyToolResultPlaceholder, Name: "skill", ToolCallID: "skill-1"}},
		},
		{
			name:     "canceled context",
			existing: earlier,
			message:  "/research go",
			replies:  []llmapi.Message{call, {Role: llmapi.RoleTool, Content: "sub-agent cancelled", Name: "skill", ToolCallID: "skill-1"}},
			canceled: true,
			want: append(slices.Clone(earlier), llmapi.Message{Role: llmapi.RoleUser, Content: "/research go"}, call,
				llmapi.Message{Role: llmapi.RoleTool, Content: "sub-agent cancelled", Name: "skill", ToolCallID: "skill-1"}),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := newMockStore()
			if tc.existing != nil {
				store.data["d"] = dialoguemanager.Dialogue{ID: "d", Messages: tc.existing}
			}
			ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), store, NoMemory(), Config{
				SystemPrompt: "test", AgentID: "default", Model: llmapi.ModelEntry{Name: "m"},
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			replies := slices.Clone(tc.replies)

			require.NoError(t, ag.AppendTurn(ctx, "d", tc.message, replies, tc.opts...))

			d, ok := store.getDialogue("d")
			require.True(t, ok)
			assert.Equal(t, tc.want, d.Messages)
			assert.Equal(t, tc.replies, replies, "the caller's replies must not change")
			if tc.existing == nil {
				assert.Equal(t, "default", d.AgentID)
				assert.Equal(t, "m", d.Model)
			}
		})
	}
}

func TestAgentAppendTurnStoreErrors(t *testing.T) {
	tests := []struct {
		name    string
		store   func(*mockStore)
		wantErr string
	}{
		{name: "get", store: func(s *mockStore) { s.getErr = errors.New("read error") }, wantErr: "get dialogue: read error"},
		{name: "create", store: func(s *mockStore) { s.createErr = errors.New("write error") }, wantErr: "write error"},
		{name: "append", store: func(s *mockStore) {
			s.data["d"] = dialoguemanager.Dialogue{ID: "d"}
			s.appendErr = errors.New("write error")
		}, wantErr: "write error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := newMockStore()
			tc.store(store)
			ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})
			assert.EqualError(t, ag.AppendTurn(t.Context(), "d", "/research go", nil), tc.wantErr)
		})
	}
}

func TestAgentRunAfterAppendTurn(t *testing.T) {
	store := newMockStore()
	svc := &mockService{responses: []mockResponse{stopResponse("You're welcome.")}}
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})
	call := llmapi.ToolCall{
		ID: "skill-1", Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionCall{Name: "skill", Arguments: `{"name":"research"}`},
	}
	require.NoError(t, ag.AppendTurn(t.Context(), "d", "/research go", []llmapi.Message{
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{call}},
		{Role: llmapi.RoleTool, Content: "The notes say hi.", Name: "skill", ToolCallID: "skill-1"},
		{Role: llmapi.RoleAssistant, Content: "The notes say hi."},
	}))

	_ = collectEvents(t, ag.Run(t.Context(), "d", "thanks"))

	svc.mu.Lock()
	defer svc.mu.Unlock()
	require.Len(t, svc.requests, 1)
	var turn []llmapi.Message
	for _, m := range svc.requests[0].Messages {
		if m.Role != llmapi.RoleSystem {
			turn = append(turn, llmapi.Message{Role: m.Role, Content: m.Content, ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID})
		}
	}
	assert.Equal(t, []llmapi.Message{
		{Role: llmapi.RoleUser, Content: "/research go"},
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{call}},
		{Role: llmapi.RoleTool, Content: "The notes say hi.", ToolCallID: "skill-1"},
		{Role: llmapi.RoleAssistant, Content: "The notes say hi."},
		{Role: llmapi.RoleUser, Content: "thanks"},
	}, turn, "the agent must answer follow-ups knowing the skill's run")
}

func TestPersistMessages_SaveOnCancelledContext(t *testing.T) {
	// When the session context is cancelled (e.g. tab closed), messages
	// should still be persisted using a background context.
	t.Run("new dialogue persisted after context cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		store := newMockStore()
		svc := &mockService{
			responses: []mockResponse{stopResponse("hello back")},
		}
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

		// Cancel context right before the agent runs, so that
		// CreateCompletion fails with context.Canceled but the
		// user message should still be persisted.
		svc.beforeCompletion = func() { cancel() }

		it := ag.Run(ctx, "d", "hello")
		_ = collectEventsWithTimeout(t, it, 5*time.Second)

		d, ok := store.getDialogue("d")
		require.True(t, ok, "dialogue should exist in store after cancellation")
		// Should have at least the system prompt + user message
		assert.GreaterOrEqual(t, len(d.Messages), 2, "should persist system prompt + user message")
		assert.Equal(t, "hello", d.Messages[len(d.Messages)-1].Content)
	})

	t.Run("existing dialogue appended after context cancellation during tool execution", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		store := newMockStore()

		// Pre-populate store with an existing dialogue
		store.mu.Lock()
		store.data["d"] = dialoguemanager.Dialogue{
			ID: "d",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "test"},
				{Role: llmapi.RoleUser, Content: "old message"},
				{Role: llmapi.RoleAssistant, Content: "old response"},
			},
		}
		store.mu.Unlock()

		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("my_tool", `{"arg":"val"}`, "c1"),
				stopResponse("should not reach"),
			},
		}
		tool := &mockTool{
			name: "my_tool",
			executeFn: func(ctx context.Context, args string) ToolResult {
				cancel() // cancel context during tool execution (simulates tab close)
				return ToolResult{Content: "tool output"}
			},
		}
		ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

		it := ag.Run(ctx, "d", "use the tool")
		_ = collectEventsWithTimeout(t, it, 5*time.Second)

		d, ok := store.getDialogue("d")
		require.True(t, ok, "dialogue should exist in store after cancellation")
		// Should have the original messages + new user message + assistant tool call + tool result
		assert.GreaterOrEqual(t, len(d.Messages), 5,
			"should persist user msg, assistant tool call, and tool result: got %d messages", len(d.Messages))

		// Verify the append was called (not create)
		store.mu.Lock()
		assert.Contains(t, store.appended, "d", "should have used AppendMessages for existing dialogue")
		store.mu.Unlock()
	})
}

func TestAgentRun_CheckpointsAfterToolIteration(t *testing.T) {
	store := newMockStore()
	secondCallStarted := make(chan struct{})
	allowSecondCall := make(chan struct{})

	svc := &mockService{
		responses: []mockResponse{
			toolCallResponse("my_tool", `{"arg":"val"}`, "c1"),
			stopResponse("all done"),
		},
	}
	svc.beforeCompletion = func() {
		if svc.getCallCount() != 1 {
			return
		}
		close(secondCallStarted)
		<-allowSecondCall
	}

	tool := &mockTool{name: "my_tool", result: ToolResult{Content: "tool output"}}
	ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

	it := ag.Run(context.Background(), "d", "use the tool")

	select {
	case <-secondCallStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second completion to start")
	}

	d, ok := store.getDialogue("d")
	require.True(t, ok, "dialogue should be checkpointed before the next completion starts")
	require.Len(t, d.Messages, 4)
	assert.Equal(t, llmapi.RoleSystem, d.Messages[0].Role)
	assert.Equal(t, llmapi.RoleUser, d.Messages[1].Role)
	assert.Equal(t, llmapi.RoleAssistant, d.Messages[2].Role)
	require.Len(t, d.Messages[2].ToolCalls, 1)
	assert.Equal(t, "c1", d.Messages[2].ToolCalls[0].ID)
	assert.Equal(t, llmapi.RoleTool, d.Messages[3].Role)
	assert.Equal(t, "c1", d.Messages[3].ToolCallID)
	assert.Equal(t, "tool output", d.Messages[3].Content)

	close(allowSecondCall)
	_ = collectEventsWithTimeout(t, it, 5*time.Second)
}

func TestRegistry(t *testing.T) {
	t.Run("empty registry", func(t *testing.T) {
		r := NewRegistry()
		assert.Empty(t, r.AllTools())
		_, ok := r.Get("anything", "")
		assert.False(t, ok)
	})

	t.Run("get registered tool", func(t *testing.T) {
		tool := &mockTool{name: "my_tool", result: ToolResult{Content: "ok"}}
		r := NewRegistry(tool)

		got, ok := r.Get("my_tool", "")
		assert.True(t, ok)
		assert.Equal(t, tool, got)

		tools := r.AllTools()
		assert.Len(t, tools, 1)
		assert.Equal(t, "my_tool", tools[0].Function.Name)
	})

	t.Run("multiple tools", func(t *testing.T) {
		t1 := &mockTool{name: "a"}
		t2 := &mockTool{name: "b"}
		t3 := &mockTool{name: "c"}
		r := NewRegistry(t1, t2, t3)

		assert.Len(t, r.AllTools(), 3)
		for _, name := range []string{"a", "b", "c"} {
			_, ok := r.Get(name, "")
			assert.True(t, ok, "should find tool %q", name)
		}
	})
}

type mockService struct {
	mu        sync.Mutex
	callCount int
	responses []mockResponse
	// captured requests for assertion
	requests []llmapi.Request
	// captured model entry passed to each CreateCompletion call
	models []llmapi.ModelEntry

	// Optional overrides for token counting / context window.
	countTokensFn  func(llmapi.ModelEntry, []llmapi.Message) (int, error)
	contextWindowN int

	// modelCatalog backs Models() / GetModel(). Tests that care about
	// catalog behaviour seed this; defaults to a single synthetic entry.
	modelCatalog []llmapi.ModelEntry
	// aliases resolves bare names like the router, before the catalog.
	aliases map[string]llmapi.ModelEntry

	// beforeCompletion is called just before processing the mock
	// response, allowing tests to cancel contexts etc.
	beforeCompletion func()
}

type mockResponse struct {
	chunks            []string
	reasoningChunks   []string
	finishReason      llmapi.FinishReason
	toolCalls         []llmapi.ToolCall
	usage             llmapi.Usage
	err               error
	eventErr          error                   // error delivered as an in-band stream event
	streamErr         error                   // error to return from iterator.Err() after consuming
	rateLimitWarnings []*llmapi.RateLimitInfo // warnings to emit before text deltas
	// providerItems are forwarded into DoneData.Message.ProviderItems so
	// tests can simulate a Responses API stream that emits opaque items
	// (reasoning blobs, function_call entries) which must be replayed
	// verbatim on the next request.
	providerItems []json.RawMessage
	// reasoningBlocks are forwarded into DoneData.Message.ReasoningBlocks so
	// tests can simulate an Anthropic extended-thinking stream whose signed
	// thinking blocks must be replayed on the next request.
	reasoningBlocks []llmapi.ReasoningBlock
}

func (m *mockService) CanGenerateImages(context.Context, llmapi.ModelEntry) (bool, error) {
	return false, nil
}

func (m *mockService) GenerateImage(context.Context, llmapi.ModelEntry, llmapi.ImageRequest) (llmapi.Image, error) {
	return llmapi.Image{}, llmapi.ErrImageGenerationUnsupported
}

func (m *mockService) CreateCompletion(
	ctx context.Context, model llmapi.ModelEntry, req llmapi.Request,
) (iterator.Iterator[llmapi.Event], error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if m.beforeCompletion != nil {
		m.beforeCompletion()
	}

	// Re-check after hook — the hook may have cancelled the context.
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	m.mu.Lock()
	idx := m.callCount
	m.callCount++
	m.requests = append(m.requests, req)
	m.models = append(m.models, model)
	m.mu.Unlock()

	if idx >= len(m.responses) {
		return nil, errors.New("no more mock responses")
	}

	resp := m.responses[idx]
	if resp.err != nil {
		return nil, resp.err
	}
	if resp.eventErr != nil {
		return iterator.FromSlice([]llmapi.Event{{Type: llmapi.EventStreamError, Error: resp.eventErr}}), nil
	}

	var items []llmapi.Event

	// Emit rate limit warnings (before text/reasoning).
	for _, rl := range resp.rateLimitWarnings {
		items = append(items, llmapi.Event{
			Type:      llmapi.EventRateLimitWarning,
			RateLimit: rl,
		})
	}

	// Emit reasoning deltas.
	for i, chunk := range resp.reasoningChunks {
		if i < len(resp.chunks) {
			// Paired with a text chunk — will be emitted below.
			continue
		}
		items = append(items, llmapi.Event{Type: llmapi.EventReasoningDelta, Reasoning: chunk})
	}

	// Emit text deltas, interleaving any paired reasoning deltas.
	for i, chunk := range resp.chunks {
		if i < len(resp.reasoningChunks) {
			items = append(items, llmapi.Event{Type: llmapi.EventReasoningDelta, Reasoning: resp.reasoningChunks[i]})
		}
		if chunk != "" {
			items = append(items, llmapi.Event{Type: llmapi.EventTextDelta, Text: chunk})
		}
	}

	// Emit individual tool call done events.
	for i := range resp.toolCalls {
		tc := resp.toolCalls[i]
		items = append(items, llmapi.Event{Type: llmapi.EventToolCallDone, ToolCall: &tc})
	}

	// Build the final assistant message for DoneData.
	content := strings.Join(resp.chunks, "")
	reasoning := strings.Join(resp.reasoningChunks, "")
	msg := llmapi.Message{
		Role:             llmapi.RoleAssistant,
		Content:          content,
		ReasoningContent: reasoning,
		ToolCalls:        resp.toolCalls,
		ProviderItems:    resp.providerItems,
		ReasoningBlocks:  resp.reasoningBlocks,
	}

	items = append(items, llmapi.Event{
		Type: llmapi.EventStreamDone,
		DoneData: &llmapi.DoneData{
			Message:      msg,
			FinishReason: resp.finishReason,
			Usage:        resp.usage,
		},
	})

	if resp.streamErr != nil {
		return &errorAfterIterator{
			inner: iterator.FromSlice(items),
			err:   resp.streamErr,
		}, nil
	}

	return iterator.FromSlice(items), nil
}

func (m *mockService) CountTokens(model llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
	if m.countTokensFn != nil {
		return m.countTokensFn(model, msgs)
	}
	return 0, nil
}

func (m *mockService) Models() iterator.Iterator[llmapi.ModelEntry] {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.modelCatalog) == 0 {
		return iterator.FromSlice([]llmapi.ModelEntry{m.defaultEntry()})
	}
	entries := make([]llmapi.ModelEntry, len(m.modelCatalog))
	copy(entries, m.modelCatalog)
	return iterator.FromSlice(entries)
}

func (m *mockService) GetModel(_ context.Context, model llmapi.ModelEntry) (llmapi.ModelEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if alias, ok := m.aliases[model.Name]; ok && model.Provider == "" {
		return alias, nil
	}
	for _, e := range m.modelCatalog {
		if e.Name == model.Name {
			return e, nil
		}
	}
	if len(m.modelCatalog) == 0 {
		entry := m.defaultEntry()
		if model.Name != "" {
			entry.Name = model.Name
		}
		return entry, nil
	}
	return llmapi.ModelEntry{}, llmapi.ErrModelNotFound
}

// defaultEntry constructs the synthetic ModelEntry that callers see when
// the test has not populated modelCatalog. It mirrors the old
// ContextWindow() default (math.MaxInt) so existing test expectations
// remain valid without explicit catalog setup.
func (m *mockService) defaultEntry() llmapi.ModelEntry {
	cw := m.contextWindowN
	if cw <= 0 {
		cw = math.MaxInt
	}
	return llmapi.ModelEntry{Name: "mock-model", Provider: "mock", ContextWindow: cw}
}

func (m *mockService) getCallCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.callCount
}

// errorAfterIterator wraps an iterator and returns an error after exhaustion.
type errorAfterIterator struct {
	inner iterator.Iterator[llmapi.Event]
	err   error
}

func (e *errorAfterIterator) Next(ctx context.Context) (llmapi.Event, bool) {
	return e.inner.Next(ctx)
}

func (e *errorAfterIterator) Err() error {
	if err := e.inner.Err(); err != nil {
		return err
	}
	return e.err
}

func (e *errorAfterIterator) Close() error {
	return e.inner.Close()
}

type mockStore struct {
	mu        sync.Mutex
	data      map[string]dialoguemanager.Dialogue
	created   []string
	appended  []string
	getErr    error // injected error for Get
	createErr error // injected error for Create (non-AlreadyExists)
	appendErr error // injected error for AppendMessages
}

func newMockStore() *mockStore {
	return &mockStore{data: make(map[string]dialoguemanager.Dialogue)}
}

func noSkills() *skills.SkillRegistry {
	return skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
}

func (s *mockStore) Health(ctx context.Context) error { return nil }

func (s *mockStore) Create(ctx context.Context, d dialoguemanager.Dialogue) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.createErr != nil {
		return s.createErr
	}
	if _, ok := s.data[d.ID]; ok {
		return storageapi.ErrAlreadyExists
	}
	s.data[d.ID] = d
	s.created = append(s.created, d.ID)
	return nil
}

func (s *mockStore) Get(ctx context.Context, id string) (dialoguemanager.Dialogue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return dialoguemanager.Dialogue{}, s.getErr
	}
	d, ok := s.data[id]
	if !ok {
		return dialoguemanager.Dialogue{}, storageapi.ErrNotFound
	}
	return d, nil
}

func (s *mockStore) Delete(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, id)
	return nil
}

func (s *mockStore) AppendMessages(ctx context.Context, d dialoguemanager.Dialogue, msgs []llmapi.Message, usage llmapi.DialogueUsage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.appendErr != nil {
		return s.appendErr
	}
	existing := s.data[d.ID]
	if existing.ApprovedPlan == nil {
		existing.ApprovedPlan = d.ApprovedPlan
	}
	existing.Messages = append(existing.Messages, msgs...)
	existing.Usage.TokensSent += usage.TokensSent
	existing.Usage.TokensReceived += usage.TokensReceived
	existing.Usage.TokensReasoned += usage.TokensReasoned
	existing.Usage.TokensCached += usage.TokensCached
	existing.Usage.Completions += usage.Completions
	existing.Usage.ToolCalls += usage.ToolCalls
	existing.Usage.TotalDuration += usage.TotalDuration
	existing.Usage.InferenceDuration += usage.InferenceDuration
	existing.Usage.ToolCallDuration += usage.ToolCallDuration
	s.data[d.ID] = existing
	s.appended = append(s.appended, d.ID)
	return nil
}

func (s *mockStore) List(ctx context.Context) (iterator.Iterator[dialoguemanager.DialogueHeader], error) {
	return iterator.FromSlice[dialoguemanager.DialogueHeader](nil), nil
}

func (s *mockStore) ArchiveAndReplace(_ context.Context, p dialoguemanager.ArchiveAndReplaceParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	archived := p.Dialogue
	archived.ID = p.ArchivedDialogueID
	s.data[p.ArchivedDialogueID] = archived
	replaced := p.Dialogue
	replaced.Messages = p.Messages
	replaced.ApprovedPlan = p.ApprovedPlan
	replaced.TurnState = p.TurnState
	replaced.MessageCount = len(p.Messages)
	s.data[p.Dialogue.ID] = replaced
	return nil
}

func (s *mockStore) SetTurnState(_ context.Context, id string, ts dialoguemanager.TurnState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.data[id]
	if !ok {
		return storageapi.ErrNotFound
	}
	d.TurnState = ts
	s.data[id] = d
	return nil
}

func (s *mockStore) SetOverrides(_ context.Context, id string, o dialoguemanager.Overrides) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.data[id]
	if !ok {
		return storageapi.ErrNotFound
	}
	d.Overrides = o
	s.data[id] = d
	return nil
}

func (s *mockStore) getDialogue(id string) (dialoguemanager.Dialogue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.data[id]
	return d, ok
}

type mockTool struct {
	name        string
	description string
	result      ToolResult
	summary     string
	needsOrder  bool
	execCount   atomic.Int32
	executeFn   func(ctx context.Context, arguments string) ToolResult
}

func (t *mockTool) Definition() llmapi.Tool {
	desc := t.description
	if desc == "" {
		desc = "mock tool"
	}
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name:        t.name,
			Description: desc,
			Parameters:  map[string]any{"type": "object"},
		},
	}
}

func (t *mockTool) Execute(ctx context.Context, arguments string) ToolResult {
	t.execCount.Add(1)
	if t.executeFn != nil {
		return t.executeFn(ctx, arguments)
	}
	return t.result
}

func (t *mockTool) Summary(_ string) string {
	return t.summary
}

func (t *mockTool) NeedsDeterministicOrder() bool { return t.needsOrder }

func collectEvents(t *testing.T, it iterator.Iterator[Event]) []Event {
	t.Helper()
	ctx := context.Background()
	var events []Event
	for {
		ev, ok := it.Next(ctx)
		if !ok {
			break
		}
		events = append(events, ev)
	}
	return events
}

func collectEventsWithTimeout(t *testing.T, it iterator.Iterator[Event], timeout time.Duration) []Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var events []Event
	for {
		ev, ok := it.Next(ctx)
		if !ok {
			break
		}
		events = append(events, ev)
	}
	return events
}

func eventsByType(events []Event, typ EventType) []Event {
	var ret []Event
	for _, ev := range events {
		if ev.Type == typ {
			ret = append(ret, ev)
		}
	}
	return ret
}

func hasEventType(events []Event, typ EventType) bool {
	return len(eventsByType(events, typ)) > 0
}

func toolCallResponse(toolName, args, callID string) mockResponse {
	return mockResponse{
		chunks:       []string{""},
		finishReason: llmapi.FinishReasonToolCall,
		toolCalls: []llmapi.ToolCall{
			{
				ID:       callID,
				Type:     llmapi.ToolTypeFunction,
				Function: llmapi.FunctionCall{Name: toolName, Arguments: args},
			},
		},
	}
}

func toolCallsResponse(calls ...llmapi.ToolCall) mockResponse {
	return mockResponse{
		chunks:       []string{""},
		finishReason: llmapi.FinishReasonToolCall,
		toolCalls:    calls,
	}
}

func TestStreamReset(t *testing.T) {
	t.Run("agent resets builders and emits EventDone on EventStreamReset", func(t *testing.T) {
		// Simulate a stream that delivers partial text, then resets (mid-stream
		// retry), then delivers the complete response.
		streamEvents := []llmapi.Event{
			{Type: llmapi.EventTextDelta, Text: "partial "},
			{Type: llmapi.EventReasoningDelta, Reasoning: "thinking..."},
			{Type: llmapi.EventStreamReset},
			{Type: llmapi.EventRateLimitWarning, RateLimit: &llmapi.RateLimitInfo{
				WaitDuration: time.Second,
				Message:      "Connection lost (connection reset by peer), retrying in 1s (attempt 1/3).",
			}},
			{Type: llmapi.EventTextDelta, Text: "complete answer"},
			{Type: llmapi.EventStreamDone, DoneData: &llmapi.DoneData{
				Message:      llmapi.Message{Role: llmapi.RoleAssistant, Content: "complete answer"},
				FinishReason: llmapi.FinishReasonStop,
			}},
		}

		svc := &streamResetMockService{events: streamEvents}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{
			SystemPrompt: "test",
		})

		events := collectEvents(t, ag.Run(context.Background(), "d1", "hello"))

		// Verify the event sequence contains:
		// 1. EventText "partial " (from before reset)
		// 2. EventReasoning "thinking..." (from before reset)
		// 3. EventDone (emitted by agent on reset)
		// 4. EventRateLimitWarning
		// 5. EventText "complete answer" (from retried stream)
		// 6. EventDone (final)

		var textEvents []string
		var doneCount int
		var warningCount int
		for _, ev := range events {
			switch ev.Type {
			case EventText:
				textEvents = append(textEvents, ev.Text)
			case EventDone:
				doneCount++
			case EventRateLimitWarning:
				warningCount++
				assert.Contains(t, ev.RateLimit.Message, "Connection lost")
			}
		}

		assert.Equal(t, []string{"partial ", "complete answer"}, textEvents)
		assert.Equal(t, 2, doneCount, "should have 2 done events: one for reset, one for completion")
		assert.Equal(t, 1, warningCount, "should have 1 rate limit warning")

		// Verify persisted message uses the final content (after reset), not partial.
		d, ok := store.getDialogue("d1")
		require.True(t, ok)
		// Last message should be the assistant message with "complete answer".
		lastMsg := d.Messages[len(d.Messages)-1]
		assert.Equal(t, llmapi.RoleAssistant, lastMsg.Role)
		assert.Equal(t, "complete answer", lastMsg.Content)
	})
}

// streamResetMockService returns a pre-built event sequence that includes
// EventStreamReset for testing mid-stream retry handling in the agent.
type streamResetMockService struct {
	events []llmapi.Event
}

func (m *streamResetMockService) CanGenerateImages(context.Context, llmapi.ModelEntry) (bool, error) {
	return false, nil
}

func (m *streamResetMockService) GenerateImage(context.Context, llmapi.ModelEntry, llmapi.ImageRequest) (llmapi.Image, error) {
	return llmapi.Image{}, llmapi.ErrImageGenerationUnsupported
}

func (m *streamResetMockService) CreateCompletion(
	_ context.Context, _ llmapi.ModelEntry, _ llmapi.Request,
) (iterator.Iterator[llmapi.Event], error) {
	return iterator.FromSlice(m.events), nil
}

func (m *streamResetMockService) CountTokens(_ llmapi.ModelEntry, _ []llmapi.Message) (int, error) {
	return 0, nil
}

func (m *streamResetMockService) Models() iterator.Iterator[llmapi.ModelEntry] {
	return iterator.FromSlice([]llmapi.ModelEntry{{Name: "stream-reset", ContextWindow: 1_000_000}})
}

func (m *streamResetMockService) GetModel(_ context.Context, model llmapi.ModelEntry) (llmapi.ModelEntry, error) {
	entry := llmapi.ModelEntry{Name: "stream-reset", ContextWindow: 1_000_000}
	if model.Name != "" {
		entry.Name = model.Name
	}
	return entry, nil
}

func stopResponse(chunks ...string) mockResponse {
	return mockResponse{
		chunks:       chunks,
		finishReason: llmapi.FinishReasonStop,
	}
}

func stopResponseWithReasoning(reasoning []string, chunks ...string) mockResponse {
	return mockResponse{
		chunks:          chunks,
		reasoningChunks: reasoning,
		finishReason:    llmapi.FinishReasonStop,
	}
}

func TestAgentRun_MultiContentInjectsSyntheticUserMessage(t *testing.T) {
	imageParts := []llmapi.ContentPart{
		{Type: llmapi.ContentPartTypeText, Text: "Read image file: photo.png"},
		{Type: llmapi.ContentPartTypeImageURL, ImageURL: "data:image/png;base64,AAAA"},
	}
	svc := &mockService{
		responses: []mockResponse{
			toolCallResponse("read_file", `{"path":"photo.png"}`, "call_1"),
			stopResponse("I can see the image!"),
		},
	}
	store := newMockStore()
	tool := &mockTool{
		name: "read_file",
		result: ToolResult{
			Content:      "Read image file: photo.png (100 bytes, image/png)",
			MultiContent: imageParts,
		},
	}
	ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

	events := collectEvents(t, ag.Run(context.Background(), "d", "describe this image"))
	assert.True(t, hasEventType(events, EventDone))

	// The second LLM call should contain a synthetic user message with MultiContent.
	require.Equal(t, 2, svc.getCallCount())
	secondReq := svc.requests[1]
	var foundImageMsg bool
	for _, msg := range secondReq.Messages {
		if msg.Role == llmapi.RoleUser && len(msg.MultiContent) > 0 {
			foundImageMsg = true
			assert.Equal(t, imageParts, msg.MultiContent)
		}
	}
	assert.True(t, foundImageMsg, "second request should contain synthetic user message with image MultiContent")

	// Verify the synthetic user message is also persisted.
	d, ok := store.getDialogue("d")
	require.True(t, ok)
	var persistedImageMsg bool
	for _, msg := range d.Messages {
		if msg.Role == llmapi.RoleUser && len(msg.MultiContent) > 0 {
			persistedImageMsg = true
		}
	}
	assert.True(t, persistedImageMsg, "synthetic user message should be persisted")
}

func TestAgentRunWithAttachments(t *testing.T) {
	parts := []llmapi.ContentPart{
		{Type: llmapi.ContentPartTypeText, Text: "Attached image /tmp/photo.png:"},
		{Type: llmapi.ContentPartTypeImageURL, ImageURL: "data:image/png;base64,AAAA"},
	}
	svc := &mockService{responses: []mockResponse{stopResponse("seen")}}
	store := newMockStore()
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

	events := collectEvents(t, ag.Run(context.Background(), "d", "look",
		WithAttachments(parts)))
	assert.True(t, hasEventType(events, EventDone))

	require.Equal(t, 1, svc.getCallCount())
	last := svc.requests[0].Messages[len(svc.requests[0].Messages)-1]
	assert.Equal(t, llmapi.RoleUser, last.Role)
	assert.Equal(t, "look", last.Content)
	require.Len(t, last.MultiContent, 3)
	assert.Equal(t, llmapi.ContentPart{
		Type: llmapi.ContentPartTypeText, Text: "look",
	}, last.MultiContent[0])
	assert.Equal(t, parts, last.MultiContent[1:])

	d, ok := store.getDialogue("d")
	require.True(t, ok)
	persisted := d.Messages[len(d.Messages)-2]
	assert.Equal(t, llmapi.RoleUser, persisted.Role)
	assert.Len(t, persisted.MultiContent, 3)
}

func TestAgentRunSeparatesDisplayAndModelText(t *testing.T) {
	parts := []llmapi.ContentPart{{
		Type: llmapi.ContentPartTypeText,
		Text: `Rune attachment v1: {"id":"attachment-1"}`,
	}}
	svc := &mockService{responses: []mockResponse{stopResponse("seen")}}
	store := newMockStore()
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
		Config{SystemPrompt: "test"})

	events := collectEvents(t, ag.Run(context.Background(), "d",
		"inspect <attachment-1>",
		WithDisplayMessage("inspect config.go"),
		WithAdditionalContext("transient context"),
		WithAttachments(parts)))
	assert.True(t, hasEventType(events, EventDone))

	req := svc.requests[0].Messages[len(svc.requests[0].Messages)-1]
	assert.Equal(t, "inspect config.go", req.Content)
	require.Len(t, req.MultiContent, 2)
	assert.Equal(t, "transient context\n\ninspect <attachment-1>",
		req.MultiContent[0].Text)
	assert.Equal(t, parts[0], req.MultiContent[1])

	d, ok := store.getDialogue("d")
	require.True(t, ok)
	persisted := d.Messages[len(d.Messages)-2]
	assert.Equal(t, "inspect config.go", persisted.Content)
	require.Len(t, persisted.MultiContent, 2)
	assert.Equal(t, "inspect <attachment-1>", persisted.MultiContent[0].Text)
	assert.Equal(t, parts[0], persisted.MultiContent[1])
}

func TestAgentRunPersistsModelTextWithoutAttachments(t *testing.T) {
	svc := &mockService{responses: []mockResponse{stopResponse("seen")}}
	store := newMockStore()
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
		Config{SystemPrompt: "test"})

	collectEvents(t, ag.Run(context.Background(), "d", "model text",
		WithDisplayMessage("display text")))

	d, ok := store.getDialogue("d")
	require.True(t, ok)
	persisted := d.Messages[len(d.Messages)-2]
	assert.Equal(t, "display text", persisted.Content)
	require.Len(t, persisted.MultiContent, 1)
	assert.Equal(t, "model text", persisted.MultiContent[0].Text)
}

func TestAgentRunWithSender(t *testing.T) {
	tests := []struct {
		name      string
		opts      []RunOption
		wantName  string
		wantParts []llmapi.ContentPart
	}{
		{
			name:     "from another agent",
			opts:     []RunOption{WithSender("agent:quiet-owl"), WithDisplayMessage("hi")},
			wantName: "agent:quiet-owl",
			wantParts: []llmapi.ContentPart{{
				Type: llmapi.ContentPartTypeText, Text: "<agent-message>hi</agent-message>",
			}},
		},
		{
			name:     "same display and model text",
			opts:     []RunOption{WithSender("agent:quiet-owl")},
			wantName: "agent:quiet-owl",
			wantParts: []llmapi.ContentPart{{
				Type: llmapi.ContentPartTypeText, Text: "<agent-message>hi</agent-message>",
			}},
		},
		{
			name: "from the user",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &mockService{responses: []mockResponse{stopResponse("ok")}}
			store := newMockStore()
			ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
				Config{SystemPrompt: "test"})

			collectEvents(t, ag.Run(context.Background(), "d",
				"<agent-message>hi</agent-message>", tt.opts...))

			d, ok := store.getDialogue("d")
			require.True(t, ok)
			persisted := d.Messages[len(d.Messages)-2]
			assert.Equal(t, llmapi.RoleUser, persisted.Role)
			assert.Equal(t, tt.wantName, persisted.Name)
			assert.Equal(t, tt.wantParts, persisted.MultiContent)
		})
	}
}

func TestAgentRunToolEndsTurn(t *testing.T) {
	tests := []struct {
		name      string
		endTurn   bool
		wantCalls int
	}{
		{name: "ends the turn", endTurn: true, wantCalls: 1},
		{name: "continues the turn", endTurn: false, wantCalls: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &mockService{responses: []mockResponse{
				toolCallResponse("end_conversation", `{}`, "call_1"),
				stopResponse("more"),
			}}
			store := newMockStore()
			tool := &mockTool{name: "end_conversation",
				result: ToolResult{Content: "ended", EndTurn: tt.endTurn}}
			ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
				Config{SystemPrompt: "test"})

			events := collectEvents(t, ag.Run(context.Background(), "d", "start"))

			assert.Equal(t, tt.wantCalls, svc.getCallCount())
			require.NotEmpty(t, events)
			last := events[len(events)-1]
			assert.Equal(t, EventDone, last.Type)
			assert.Equal(t, llmapi.FinishReasonStop, last.FinishReason)
			d, ok := store.getDialogue("d")
			require.True(t, ok)
			if tt.endTurn {
				require.Len(t, d.Messages, 4)
				assert.Equal(t, llmapi.RoleTool, d.Messages[3].Role)
				assert.Equal(t, "ended", d.Messages[3].Content)
			}
		})
	}
}

func TestToolContextCarriesModelEntry(t *testing.T) {
	var gotModel llmapi.ModelEntry
	tool := &mockTool{
		name:   "capture",
		result: ToolResult{Content: "ok"},
		executeFn: func(ctx context.Context, _ string) ToolResult {
			gotModel = CurrentModel(ctx)
			return ToolResult{Content: "ok"}
		},
	}
	svc := &mockService{responses: []mockResponse{
		toolCallResponse("capture", "{}", "c1"),
		stopResponse("done"),
	}}
	want := llmapi.ModelEntry{Name: "claude-opus-4-8", Provider: "anthropic"}
	ag := NewAgent(svc, NewRegistry(tool), noSkills(), newMockStore(), NoMemory(), Config{
		SystemPrompt: "test",
		Model:        want,
	})

	collectEvents(t, ag.Run(context.Background(), "d", "go"))

	assert.Equal(t, want, gotModel)
}

func TestSwapService(t *testing.T) {
	t.Run("swaps service and model for next run", func(t *testing.T) {
		svc1 := &mockService{responses: []mockResponse{stopResponse("from svc1")}}
		svc2 := &mockService{responses: []mockResponse{stopResponse("from svc2")}}
		store := newMockStore()
		ag := NewAgent(svc1, NewRegistry(), noSkills(), store, NoMemory(), Config{
			SystemPrompt: "test",
			Model:        llmapi.ModelEntry{Name: "model-a", Provider: "openai"},
		})

		// First run uses svc1.
		events := collectEvents(t, ag.Run(context.Background(), "d1", "hello"))
		assert.True(t, hasEventType(events, EventDone))
		assert.Equal(t, 1, svc1.getCallCount())
		assert.Equal(t, 0, svc2.getCallCount())

		d1, ok := store.getDialogue("d1")
		require.True(t, ok)
		assert.Equal(t, "model-a", d1.Model)

		// Swap to svc2 / model-b.
		ag.SwapService(svc2, llmapi.ModelEntry{Name: "model-b", Provider: "anthropic"})
		assert.Equal(t, "model-b", ag.Model())

		// Second run uses svc2.
		events = collectEvents(t, ag.Run(context.Background(), "d2", "world"))
		assert.True(t, hasEventType(events, EventDone))
		assert.Equal(t, 1, svc1.getCallCount())
		assert.Equal(t, 1, svc2.getCallCount())

		d2, ok := store.getDialogue("d2")
		require.True(t, ok)
		assert.Equal(t, "model-b", d2.Model)
	})
}

func TestAutoCompact(t *testing.T) {
	t.Run("auto-compacts when usage exceeds threshold", func(t *testing.T) {
		countCalls := 0
		svc := &mockService{
			responses: []mockResponse{
				// 1st call: summarize (triggered by auto-compact)
				stopResponse("Summary of conversation"),
				// 2nd call: post-compaction normal response
				stopResponse("Continuing after compaction"),
			},
			contextWindowN: 1000,
			countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
				countCalls++
				if countCalls <= 1 {
					// First count: 90% usage triggers auto-compact.
					return 900, nil
				}
				// After compaction, usage is low.
				return 100, nil
			},
		}
		store := newMockStore()
		// Seed prior conversation so the auto-compact guard (which
		// skips compaction on the first user turn when there is
		// nothing to summarize) does not short-circuit.
		require.NoError(t, store.Create(context.Background(), dialoguemanager.Dialogue{
			ID: "d",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "test system prompt"},
				{Role: llmapi.RoleUser, Content: "prior"},
				{Role: llmapi.RoleAssistant, Content: "prior answer"},
			},
		}))
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test system prompt", Model: llmapi.ModelEntry{ContextWindow: 1000}})

		it := ag.Run(context.Background(), "d", "do stuff")
		events := collectEvents(t, it)

		// 2 LLM calls: summarize + post-compact
		require.Equal(t, 2, svc.getCallCount())

		// Events include compacting and compacted signals.
		assert.True(t, hasEventType(events, EventCompacting))
		assert.True(t, hasEventType(events, EventCompacted))
		assert.True(t, hasEventType(events, EventDone))

		// Archived dialogue exists.
		_, ok := store.getDialogue("d-archived")
		assert.True(t, ok)
	})

	t.Run("no transient hint below auto-compact threshold", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				stopResponse("Done"),
			},
			contextWindowN: 1000,
			countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
				// 80% usage: above old hint threshold but below auto-compact
				return 800, nil
			},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test", Model: llmapi.ModelEntry{ContextWindow: 1000}})

		it := ag.Run(context.Background(), "d", "test message")
		events := collectEvents(t, it)

		// Should not auto-compact.
		assert.False(t, hasEventType(events, EventCompacting))

		// No transient context hint — compaction guidance is static
		// in the system prompt to avoid busting the prompt cache.
		require.Equal(t, 1, svc.getCallCount())
		for _, msg := range svc.requests[0].Messages {
			if msg.Role == llmapi.RoleSystem {
				assert.NotContains(t, msg.Content, "tokens)",
					"no transient context hint should be injected")
			}
		}
	})

	t.Run("auto-compact failure degrades gracefully", func(t *testing.T) {
		callCount := 0
		svc := &mockService{
			responses: []mockResponse{
				// 1st call: summarize fails (returned as stream error)
				{chunks: []string{""}, finishReason: llmapi.FinishReasonStop,
					streamErr: errors.New("summarize failed")},
				// 2nd call: normal response (after fallthrough)
				stopResponse("Kept going despite compact failure"),
			},
			contextWindowN: 1000,
			countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
				callCount++
				if callCount <= 1 {
					// First count: above threshold → triggers auto-compact
					return 900, nil
				}
				// After failed compact, report lower usage so we don't
				// trigger auto-compact again (simulates no change).
				return 100, nil
			},
		}
		store := newMockStore()
		// Seed prior conversation so the first-turn auto-compact guard
		// does not short-circuit the failure-path branch under test.
		require.NoError(t, store.Create(context.Background(), dialoguemanager.Dialogue{
			ID: "d",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "test"},
				{Role: llmapi.RoleUser, Content: "prior"},
				{Role: llmapi.RoleAssistant, Content: "prior answer"},
			},
		}))
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test", Model: llmapi.ModelEntry{ContextWindow: 1000}})

		it := ag.Run(context.Background(), "d", "test message")
		events := collectEvents(t, it)

		// Should still complete with a response.
		assert.True(t, hasEventType(events, EventDone))
		textEvents := eventsByType(events, EventText)
		require.NotEmpty(t, textEvents)
		assert.Equal(t, "Kept going despite compact failure", textEvents[0].Text)
	})

	t.Run("auto-compact with a truncated summary keeps the full dialogue", func(t *testing.T) {
		countCalls := 0
		svc := &mockService{
			responses: []mockResponse{
				{
					chunks:       []string{"<summary>\n1. Primary Request: port the parser\n```go\nfunc parse("},
					finishReason: llmapi.FinishReasonLength,
				},
				stopResponse("Kept going with full context"),
			},
			contextWindowN: 1000,
			countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
				countCalls++
				if countCalls <= 1 {
					return 900, nil
				}
				return 100, nil
			},
		}
		store := newMockStore()
		require.NoError(t, store.Create(context.Background(), dialoguemanager.Dialogue{
			ID: "d",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "test"},
				{Role: llmapi.RoleUser, Content: "prior"},
				{Role: llmapi.RoleAssistant, Content: "prior answer"},
			},
		}))
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "test", Model: llmapi.ModelEntry{ContextWindow: 1000}})

		it := ag.Run(context.Background(), "d", "test message")
		events := collectEvents(t, it)

		errEvents := eventsByType(events, EventError)
		require.Len(t, errEvents, 1)
		assert.Contains(t, errEvents[0].Error.Error(), "summary truncated")
		assert.False(t, hasEventType(events, EventCompacted))

		require.Equal(t, 2, svc.getCallCount())
		var contents []string
		for _, m := range svc.requests[1].Messages {
			contents = append(contents, m.Content)
		}
		assert.Contains(t, contents, "prior answer")
		for _, c := range contents {
			assert.NotContains(t, c, "<summary>")
		}

		_, archived := store.getDialogue(ArchivedID("d"))
		assert.False(t, archived)
		textEvents := eventsByType(events, EventText)
		require.NotEmpty(t, textEvents)
		assert.Equal(t, "Kept going with full context", textEvents[0].Text)
	})

	t.Run("auto-compact with project instructions does not panic", func(t *testing.T) {
		// Regression test: after auto-compaction, userMsgIdx pointed past
		// the end of the (now shorter) messages slice, causing a panic
		// when project instructions were injected at that stale index.
		// The bug requires prior conversation history so userMsgIdx is high:
		//   messages = [system, user1, asst1, user2, asst2, userMsg] → userMsgIdx=5
		// After compact:
		//   messages = [system, summary] → len=2
		// but userMsgIdx is still 5, causing out-of-bounds access.
		countCalls := 0
		svc := &mockService{
			responses: []mockResponse{
				// 1st call: summarize (triggered by auto-compact)
				stopResponse("Summary of conversation"),
				// 2nd call: post-compaction normal response
				stopResponse("Continuing after compaction"),
			},
			contextWindowN: 1000,
			countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
				countCalls++
				if countCalls <= 1 {
					// First count: 90% usage triggers auto-compact.
					return 900, nil
				}
				// After compaction, usage is low.
				return 100, nil
			},
		}
		store := newMockStore()
		// Pre-seed the dialogue with conversation history so userMsgIdx > 1.
		err := store.Create(context.Background(), dialoguemanager.Dialogue{
			ID: "d",
			Messages: []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "test system prompt"},
				{Role: llmapi.RoleUser, Content: "first question"},
				{Role: llmapi.RoleAssistant, Content: "first answer"},
				{Role: llmapi.RoleUser, Content: "second question"},
				{Role: llmapi.RoleAssistant, Content: "second answer"},
			},
		})
		require.NoError(t, err)
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
			Config{
				SystemPrompt:        "test system prompt",
				ProjectInstructions: "You are working on project X.",
				Model:               llmapi.ModelEntry{ContextWindow: 1000},
			})

		it := ag.Run(context.Background(), "d", "do stuff")
		events := collectEvents(t, it)

		// Must not panic and must complete successfully.
		assert.True(t, hasEventType(events, EventCompacting))
		assert.True(t, hasEventType(events, EventCompacted))
		assert.True(t, hasEventType(events, EventDone))

		// Post-compact call should have project instructions injected
		// into the user message (the summary).
		require.GreaterOrEqual(t, svc.getCallCount(), 2)
		postCompactMsgs := svc.requests[1].Messages
		var foundProjectInstructions bool
		for _, msg := range postCompactMsgs {
			if msg.Role == llmapi.RoleUser && contains(msg.Content, "project-instructions") {
				foundProjectInstructions = true
			}
		}
		assert.True(t, foundProjectInstructions,
			"post-compact user message should contain project instructions")
	})
}

func TestAutoCompactOnContextWindowError(t *testing.T) {
	overflow := &llmapi.ErrContextWindowExceeded{Count: 1100, Max: 1000}
	for _, tc := range []struct {
		name      string
		rejection mockResponse
	}{
		{"create", mockResponse{err: overflow}},
		{"iterator", mockResponse{streamErr: fmt.Errorf("provider: %w", overflow)}},
		{"stream event", mockResponse{eventErr: errors.New("openai responses API: Your input exceeds the context window of this model.")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chatModel := llmapi.ModelEntry{Name: "chat", ContextWindow: 1000}
			compactModel := llmapi.ModelEntry{Name: "summarizer", ContextWindow: 8000}
			svc := &mockService{
				aliases: map[string]llmapi.ModelEntry{CompactModelAlias: compactModel},
				responses: []mockResponse{
					toolCallResponse("lookup", `{}`, "call-1"), tc.rejection,
					stopResponse("lookup complete"), stopResponse("answer"),
				},
			}
			store := newMockStore()
			tool := &mockTool{name: "lookup", result: ToolResult{Content: "lookup result"}}
			ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(), Config{
				MaxIterations: 2, SystemPrompt: "sys", Model: chatModel,
			})
			events := collectEvents(t, ag.Run(t.Context(), "d", "look it up"))
			require.Empty(t, eventsByType(events, EventError))
			require.Len(t, eventsByType(events, EventCompacting), 1)
			require.Len(t, eventsByType(events, EventCompacted), 1)
			assert.Equal(t, llmapi.FinishReasonStop, events[len(events)-1].FinishReason)
			assert.EqualValues(t, 1, tool.execCount.Load())
			assert.Equal(t, []llmapi.ModelEntry{chatModel, chatModel, compactModel, chatModel}, svc.models)
			require.Len(t, svc.requests, 4)
			assert.Equal(t, 0, svc.requests[3].TokenCount)
			archive, ok := store.getDialogue(ArchivedID("d"))
			require.True(t, ok)
			require.Len(t, archive.Messages, 4)
			assert.Equal(t, "lookup result", archive.Messages[3].Content)
			d, ok := store.getDialogue("d")
			require.True(t, ok)
			require.Len(t, d.Messages, 3)
			assert.Equal(t, CompactSummaryPrefix+"Conversation index, oldest first:\n"+
				"- `d-archived`: The user asked: look it up\n\nlookup complete", d.Messages[1].Content)
			assert.Equal(t, "answer", d.Messages[2].Content)
		})
	}
}

func TestAutoCompactOnContextWindowErrorStops(t *testing.T) {
	overflow := &llmapi.ErrContextWindowExceeded{Count: 1100, Max: 1000}
	quota := errors.New("rate limit exceeded")
	summaryErr := errors.New("summarizer unavailable")
	for _, tc := range []struct {
		name         string
		history      bool
		blockCompact bool
		responses    []mockResponse
		compacts     int
		wantErr      error
	}{
		{"no history", false, false, []mockResponse{{err: overflow}}, 0, overflow},
		{"unrelated error", true, false, []mockResponse{{eventErr: quota}}, 0, quota},
		{"compaction blocked by hook", true, true, []mockResponse{{err: overflow}}, 0, overflow},
		{"summary failed", true, false, []mockResponse{{err: overflow}, {err: summaryErr}}, 1, summaryErr},
		{"retry still too large", true, false, []mockResponse{{err: overflow}, stopResponse("summary"), {err: overflow}}, 1, overflow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newMockStore()
			if tc.history {
				require.NoError(t, store.Create(t.Context(), dialoguemanager.Dialogue{ID: "d", Messages: []llmapi.Message{
					{Role: llmapi.RoleSystem, Content: "sys"},
					{Role: llmapi.RoleUser, Content: "hi"},
					{Role: llmapi.RoleAssistant, Content: "hello"},
				}}))
			}
			svc := &mockService{responses: tc.responses}
			cfg := Config{SystemPrompt: "sys"}
			if tc.blockCompact {
				cfg.Hooks = hooks.NewRunner(hookCfg(hooks.EventPreCompact, "*", "exit 2"), blockingHookExec{}, nil, "")
			}
			ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), cfg)
			events := collectEvents(t, ag.Run(t.Context(), "d", "continue"))
			assert.Len(t, eventsByType(events, EventCompacting), tc.compacts)
			errEvents := eventsByType(events, EventError)
			require.Len(t, errEvents, 1)
			assert.ErrorIs(t, errEvents[0].Error, tc.wantErr)
			assert.Equal(t, len(tc.responses), svc.getCallCount())
			if !hasEventType(events, EventCompacted) {
				d, ok := store.getDialogue("d")
				require.True(t, ok)
				assert.Equal(t, "continue", d.Messages[len(d.Messages)-1].Content)
			}
		})
	}
}

func TestAutoCompactPlumbsMaxOutputTokens(t *testing.T) {
	countCalls := 0
	svc := &mockService{
		responses: []mockResponse{
			// 1st call: summarize (triggered by auto-compact)
			stopResponse("Summary of conversation"),
			// 2nd call: post-compaction normal response
			stopResponse("Continuing after compaction"),
		},
		contextWindowN: 1000,
		countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
			countCalls++
			if countCalls <= 1 {
				// First count: 90% usage triggers auto-compact.
				return 900, nil
			}
			// After compaction, usage is low.
			return 100, nil
		},
	}
	store := newMockStore()
	require.NoError(t, store.Create(context.Background(), dialoguemanager.Dialogue{
		ID: "d",
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "test system prompt"},
			{Role: llmapi.RoleUser, Content: "prior"},
			{Role: llmapi.RoleAssistant, Content: "prior answer"},
		},
	}))

	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{
		SystemPrompt: "test system prompt",
		Model: llmapi.ModelEntry{
			Provider:      "anthropic",
			Name:          "claude-haiku-4-5",
			ContextWindow: 1000,
		},
	})
	ag.SetMaxOutputTokens(8192)

	it := ag.Run(context.Background(), "d", "do stuff")
	events := collectEvents(t, it)

	// 2 LLM calls: summarize + post-compact
	require.Equal(t, 2, svc.getCallCount())
	assert.Equal(t, 8192, svc.requests[0].MaxOutputTokens,
		"auto-compact summarize request must use the session max-output-token budget")
	assert.True(t, hasEventType(events, EventCompacting))
	assert.True(t, hasEventType(events, EventCompacted))
	assert.True(t, hasEventType(events, EventDone))
}

func TestAutoCompactUsesDefaultMaxOutputTokens(t *testing.T) {
	countCalls := 0
	svc := &mockService{
		responses: []mockResponse{
			// 1st call: summarize (triggered by auto-compact)
			stopResponse("Summary of conversation"),
			// 2nd call: post-compaction normal response
			stopResponse("Continuing after compaction"),
		},
		aliases: map[string]llmapi.ModelEntry{CompactModelAlias: {
			Provider:      "anthropic",
			Name:          "claude-haiku-4-5",
			ContextWindow: 1000,
		}},
		contextWindowN: 1000,
		countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
			countCalls++
			if countCalls <= 1 {
				// First count: 90% usage triggers auto-compact.
				return 900, nil
			}
			// After compaction, usage is low.
			return 100, nil
		},
	}
	store := newMockStore()
	require.NoError(t, store.Create(context.Background(), dialoguemanager.Dialogue{
		ID: "d",
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "test system prompt"},
			{Role: llmapi.RoleUser, Content: "prior"},
			{Role: llmapi.RoleAssistant, Content: "prior answer"},
		},
	}))

	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{
		SystemPrompt: "test system prompt",
		Model: llmapi.ModelEntry{
			Provider:      "anthropic",
			Name:          "claude-haiku-4-5",
			ContextWindow: 1000,
		},
	})
	// No SetMaxOutputTokens call: the agent should pick a model-capped default
	// higher than the provider fallback.

	it := ag.Run(context.Background(), "d", "do stuff")
	events := collectEvents(t, it)

	// 2 LLM calls: summarize + post-compact
	require.Equal(t, 2, svc.getCallCount())
	assert.Equal(t, 32768, svc.requests[0].MaxOutputTokens,
		"auto-compact summarize request must use the model-capped default budget")
	assert.True(t, hasEventType(events, EventCompacting))
	assert.True(t, hasEventType(events, EventCompacted))
	assert.True(t, hasEventType(events, EventDone))
}

func TestAutoCompact_SkipsWhenNothingToCompact(t *testing.T) {
	svc := &mockService{
		// Only one real response slot: if the guard fires, we go
		// straight to the model. If the guard is missing and we
		// compact, Summarize will consume this response and then the
		// post-compact call will fail due to lack of mock responses.
		responses:      []mockResponse{stopResponse("hi")},
		contextWindowN: 1000,
		countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
			return 900, nil // 90% → would trigger auto-compact
		},
	}
	store := newMockStore()
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
		Config{SystemPrompt: "big system prompt", Model: llmapi.ModelEntry{ContextWindow: 1000}})

	it := ag.Run(context.Background(), "d", "hello")
	events := collectEvents(t, it)

	// Must NOT have auto-compacted.
	assert.False(t, hasEventType(events, EventCompacting),
		"auto-compact must not trigger on the first user turn — "+
			"there is no conversation to summarize")
	// And the agent must still produce a normal response.
	assert.True(t, hasEventType(events, EventDone))
	assert.Equal(t, 1, svc.getCallCount(),
		"agent should make exactly one LLM call (no wasted Summarize call)")
}

func TestAutoCompact_DoesNotLoopWhenCompactionCannotReduceUsage(t *testing.T) {
	svc := &mockService{
		responses: []mockResponse{
			// Summarize response (consumed by the single auto-compact).
			stopResponse("Summary of prior work"),
			// Normal post-compact response. If the guard is broken and
			// we auto-compact again, we'll reach for a third response
			// slot and the test rig will fail.
			stopResponse("continuing"),
		},
		contextWindowN: 1000,
		countTokensFn: func(_ llmapi.ModelEntry, msgs []llmapi.Message) (int, error) {
			// Usage stays above threshold even after compaction (this
			// is the realistic small-ctx case: tools + system prompt
			// alone exceed the budget).
			return 900, nil
		},
	}
	store := newMockStore()
	require.NoError(t, store.Create(context.Background(), dialoguemanager.Dialogue{
		ID: "d",
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "prior"},
			{Role: llmapi.RoleAssistant, Content: "prior answer"},
		},
	}))
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(),
		Config{SystemPrompt: "sys", Model: llmapi.ModelEntry{ContextWindow: 1000}})

	it := ag.Run(context.Background(), "d", "do stuff")
	events := collectEvents(t, it)

	// Exactly one EventCompacting — no loop.
	compactingCount := 0
	for _, ev := range events {
		if ev.Type == EventCompacting {
			compactingCount++
		}
	}
	assert.Equal(t, 1, compactingCount,
		"auto-compact must fire at most once per Run() — otherwise "+
			"a persistently-over-threshold context locks the agent in a loop")
	assert.True(t, hasEventType(events, EventDone))
}

func mustTurnPolicy(t *testing.T, src string) *turnpolicy.Starlark {
	t.Helper()
	p, err := turnpolicy.Compile("test.star", src)
	require.NoError(t, err)
	return p
}

// seededStore returns a store whose dialogue "d" already has an exchange
// that a compaction can summarize.
func seededStore(t *testing.T) *mockStore {
	t.Helper()
	store := newMockStore()
	require.NoError(t, store.Create(context.Background(), dialoguemanager.Dialogue{
		ID: "d",
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "prior"},
			{Role: llmapi.RoleAssistant, Content: "prior answer"},
		},
	}))
	return store
}

func TestTurnPolicyForcedCompaction(t *testing.T) {
	defer95 := "def should_compact(s):\n    return False\n"
	for _, tc := range []struct {
		name       string
		tokens     int
		wantCompac bool
	}{
		{"deferred below 95%", 940, false},
		{"forced at 95%", 950, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := 0
			responses := []mockResponse{stopResponse("answer")}
			if tc.wantCompac {
				responses = []mockResponse{stopResponse("summary"), stopResponse("answer")}
			}
			svc := &mockService{
				responses:      responses,
				contextWindowN: 1000,
				countTokensFn: func(llmapi.ModelEntry, []llmapi.Message) (int, error) {
					counts++
					if counts == 1 {
						return tc.tokens, nil
					}
					return 100, nil
				},
			}
			ag := NewAgent(svc, NewRegistry(), noSkills(), seededStore(t), NoMemory(), Config{
				SystemPrompt: "sys", Model: llmapi.ModelEntry{ContextWindow: 1000},
				Policy: mustTurnPolicy(t, defer95),
			})
			events := collectEvents(t, ag.Run(t.Context(), "d", "go"))
			assert.Equal(t, tc.wantCompac, hasEventType(events, EventCompacted))
			assert.Equal(t, len(responses), svc.getCallCount())
		})
	}
}

func TestTurnPolicyAntiThrashing(t *testing.T) {
	early := "def should_compact(s):\n    return s.ctx_tokens * 100 >= s.window * 30\n"
	for _, tc := range []struct {
		name        string
		sentAfter   int
		compactions int
	}{
		{"blocked until the context grows", 350, 1},
		{"allowed once the context grows to 4/3", 500, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			toolCall := toolCallResponse("lookup", `{}`, "c1")
			toolCall.usage = llmapi.Usage{TokensSent: tc.sentAfter}
			responses := []mockResponse{stopResponse("summary"), toolCall}
			if tc.compactions == 2 {
				responses = append(responses, stopResponse("summary 2"))
			}
			responses = append(responses, stopResponse("done"))
			counts := 0
			svc := &mockService{
				responses:      responses,
				contextWindowN: 1000,
				countTokensFn: func(llmapi.ModelEntry, []llmapi.Message) (int, error) {
					counts++
					if counts == 1 {
						return 400, nil
					}
					return 300, nil
				},
			}
			tool := &mockTool{name: "lookup", result: ToolResult{Content: "found"}}
			ag := NewAgent(svc, NewRegistry(tool), noSkills(), seededStore(t), NoMemory(), Config{
				SystemPrompt: "sys", Model: llmapi.ModelEntry{ContextWindow: 1000},
				Policy: mustTurnPolicy(t, early),
			})
			events := collectEvents(t, ag.Run(t.Context(), "d", "go"))
			require.Empty(t, eventsByType(events, EventError))
			assert.Len(t, eventsByType(events, EventCompacted), tc.compactions)
			assert.Equal(t, len(responses), svc.getCallCount())
		})
	}
}

func TestTurnPolicyFallback(t *testing.T) {
	svc := &mockService{responses: []mockResponse{
		toolCallResponse("lookup", `{}`, "c1"),
		stopResponse("done"),
	}}
	auditStore := audit.NewStore(storagestub.NewInMemoryService())
	tool := &mockTool{name: "lookup", result: ToolResult{Content: "found"}}
	ag := NewAgent(svc, NewRegistry(tool), noSkills(), newMockStore(), NoMemory(), Config{
		SystemPrompt: "sys",
		Policy:       mustTurnPolicy(t, "def choose_effort(s):\n    return s.budget\n"),
		Audit:        auditStore,
	})
	ag.SetEffort(llmapi.ReasoningEffortHigh)

	events := collectEvents(t, ag.Run(t.Context(), "d", "go"))
	fallbacks := eventsByType(events, EventPolicyFallback)
	require.Len(t, fallbacks, 1, "reported once per Run and hook")
	assert.Equal(t, turnpolicy.HookChooseEffort, fallbacks[0].PolicyHook)
	assert.Equal(t, 1, fallbacks[0].PolicyVersion)
	assert.ErrorContains(t, fallbacks[0].Error, "no .budget attribute")
	require.Len(t, svc.requests, 2)
	for _, req := range svc.requests {
		assert.Equal(t, llmapi.ReasoningEffortHigh, req.ReasoningEffort, "the default decides")
	}

	decisions, err := auditStore.Decisions(t.Context(), "d")
	require.NoError(t, err)
	require.Len(t, decisions, 2)
	for _, d := range decisions {
		assert.True(t, d.Fallback)
		assert.Equal(t, string(llmapi.ReasoningEffortHigh), d.Result)
	}
}

func TestTurnPolicyEffort(t *testing.T) {
	svc := &mockService{responses: []mockResponse{
		toolCallResponse("lookup", `{}`, "c1"),
		stopResponse("done"),
	}}
	tool := &mockTool{name: "lookup", result: ToolResult{Content: "found"}}
	ag := NewAgent(svc, NewRegistry(tool), noSkills(), newMockStore(), NoMemory(), Config{
		SystemPrompt: "sys",
		Policy:       mustTurnPolicy(t, "def choose_effort(s):\n    return LOW if s.step == 0 else ULTRA\n"),
	})
	ag.SetEffort(llmapi.ReasoningEffortHigh)

	collectEvents(t, ag.Run(t.Context(), "d", "go"))
	require.Len(t, svc.requests, 2)
	assert.Equal(t, llmapi.ReasoningEffortLow, svc.requests[0].ReasoningEffort)
	assert.Equal(t, llmapi.ReasoningEffortHigh, svc.requests[1].ReasoningEffort, "I4 caps at the chat's effort")
}

func TestTurnPolicyStop(t *testing.T) {
	refuse := `
def allow_stop(s):
    return False

def stop_note(s):
    return "verify first (%d)" % s.stop_refusals
`
	for _, tc := range []struct {
		name      string
		stopHook  bool
		wantNotes []string
	}{
		{"refused twice, then forced", false, []string{"verify first (0)", "verify first (1)"}},
		{"the Stop hook cannot refuse past I3", true, []string{"verify first (0)", "verify first (1)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &mockService{responses: []mockResponse{
				stopResponse("a"), stopResponse("b"), stopResponse("c"),
			}}
			cfg := Config{SystemPrompt: "sys", Policy: mustTurnPolicy(t, refuse)}
			if tc.stopHook {
				cfg.Hooks = hooks.NewRunner(hookCfg(hooks.EventStop, "*", "exit 2"), blockingHookExec{}, nil, "")
			}
			store := newMockStore()
			ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), cfg)
			events := collectEvents(t, ag.Run(t.Context(), "d", "go"))
			require.Empty(t, eventsByType(events, EventError))
			assert.Equal(t, 3, svc.getCallCount())

			d, ok := store.getDialogue("d")
			require.True(t, ok)
			var notes []string
			for _, m := range d.Messages[2:] {
				if m.Role == llmapi.RoleUser {
					notes = append(notes, m.Content)
				}
			}
			assert.Equal(t, tc.wantNotes, notes)
		})
	}
}

func TestTurnPolicyStopHookAfterOneRefusal(t *testing.T) {
	svc := &mockService{responses: []mockResponse{
		stopResponse("a"), stopResponse("b"), stopResponse("c"),
	}}
	once := "def allow_stop(s):\n    return s.stop_refusals > 0\n"
	store := newMockStore()
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{
		SystemPrompt: "sys",
		Policy:       mustTurnPolicy(t, once),
		Hooks:        hooks.NewRunner(hookCfg(hooks.EventStop, "*", "exit 2"), blockingHookExec{}, nil, ""),
	})
	collectEvents(t, ag.Run(t.Context(), "d", "go"))
	assert.Equal(t, 3, svc.getCallCount(), "the policy refuses once, then the hook once")

	d, ok := store.getDialogue("d")
	require.True(t, ok)
	var notes []string
	for _, m := range d.Messages[2:] {
		if m.Role == llmapi.RoleUser {
			notes = append(notes, m.Content)
		}
	}
	assert.Equal(t, []string{"Continue", "blocked by hook"}, notes)
}

func TestSummarizeEmptySummaryReturnsError(t *testing.T) {
	tests := []struct {
		name   string
		chunks []string
	}{
		{"empty string", []string{""}},
		{"whitespace only", []string{"  ", "\t", "  "}},
		{"newlines only", []string{"\n", "\n\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &mockService{
				responses: []mockResponse{stopResponse(tt.chunks...)},
			}
			msgs := []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleUser, Content: "hello"},
				{Role: llmapi.RoleAssistant, Content: "hi there"},
			}
			_, _, err := Summarize(context.Background(), svc, llmapi.ModelEntry{}, msgs, 0, "", 0)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "empty summary")
		})
	}
}

func TestSummarizeTruncatedSummaryError(t *testing.T) {
	capped := llmapi.ModelEntry{Provider: anthropic.LLMProvider, Name: anthropic.ClaudeOpus4Dot5}
	tests := []struct {
		name      string
		model     llmapi.ModelEntry
		budget    int
		want      string
		wantRaise bool
	}{
		{
			name:      "provider default limit",
			want:      "summary truncated at the provider's default output limit",
			wantRaise: true,
		},
		{
			name:      "budget below the model ceiling",
			model:     capped,
			budget:    32768,
			want:      "summary truncated at the 32768-token output budget",
			wantRaise: true,
		},
		{
			name:   "budget at the model ceiling",
			model:  capped,
			budget: 64000,
			want:   "summary truncated at the 64000-token output budget; compact with a model that allows longer output",
		},
		{
			name:  "model that rejects output overrides",
			model: llmapi.ModelEntry{Provider: "codex", Name: "gpt-5"},
			want:  "summary truncated at the provider's default output limit; compact with a model that allows longer output",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &mockService{responses: []mockResponse{{
				chunks:       []string{"<summary>\n1. Primary Request"},
				finishReason: llmapi.FinishReasonLength,
			}}}
			msgs := []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "sys"},
				{Role: llmapi.RoleUser, Content: "hello"},
				{Role: llmapi.RoleAssistant, Content: "hi there"},
			}
			_, _, err := Summarize(context.Background(), svc, tt.model, msgs, tt.budget, "", 0)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			if tt.wantRaise {
				assert.Contains(t, err.Error(), "raise /max_tokens")
			} else {
				assert.NotContains(t, err.Error(), "/max_tokens")
			}
		})
	}
}

func TestCompactDialogueNormalizesMessagesBeforeSummarizing(t *testing.T) {
	t.Parallel()

	svc := &mockService{
		responses: []mockResponse{stopResponse("Summary of work so far")},
	}
	store := newMockStore()
	d := dialoguemanager.Dialogue{
		ID: "d",
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, Content: "", ToolCalls: []llmapi.ToolCall{{
				ID:       "orphaned_1",
				Function: llmapi.FunctionCall{Name: "read_file", Arguments: `{"path":"x"}`},
			}}},
			{Role: llmapi.RoleUser, Content: "try again"},
		},
	}

	compacted, archivedID, err := CompactDialogue(context.Background(), svc, llmapi.ModelEntry{}, store, d)
	require.NoError(t, err)
	assert.Equal(t, ArchivedID("d"), archivedID)

	require.Equal(t, 1, svc.getCallCount())
	req := svc.requests[0]
	assert.Equal(t, []llmapi.Message{
		{Role: llmapi.RoleSystem, Content: "sys"},
		{Role: llmapi.RoleUser, Content: "hello"},
		{Role: llmapi.RoleUser, Content: "try again"},
		{Role: llmapi.RoleUser, Content: SummarizePrompt},
	}, req.Messages)

	assert.Equal(t, []llmapi.Message{
		{Role: llmapi.RoleSystem, Content: "sys"},
		{Role: llmapi.RoleUser, Content: CompactSummaryPrefix + "Conversation index, oldest first:\n" +
			"- `d-archived`: The user asked: hello\n\n" + recoveryTip + "\n\nSummary of work so far"},
	}, compacted)

	archived, ok := store.getDialogue(archivedID)
	require.True(t, ok)
	assert.Equal(t, d.Messages, archived.Messages)

	current, ok := store.getDialogue("d")
	require.True(t, ok)
	assert.Equal(t, compacted, current.Messages)
}

func TestCleanSummary(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "plain text passthrough",
			raw:  "Summary of work so far",
			want: "Summary of work so far",
		},
		{
			name: "analysis and summary tags",
			raw:  "<analysis>\nthinking about the task...\n</analysis>\n\n<summary>\n1. Primary Request\n2. Key Concepts\n</summary>",
			want: "Summary:\n1. Primary Request\n2. Key Concepts",
		},
		{
			name: "summary only no analysis",
			raw:  "<summary>\nContent here\n</summary>",
			want: "Summary:\nContent here",
		},
		{
			name: "dollar signs kept literally",
			raw:  "<summary>\nSet $HOME and ran ./build.sh $1; cost was $5\n</summary>",
			want: "Summary:\nSet $HOME and ran ./build.sh $1; cost was $5",
		},
		{
			name: "analysis only no summary",
			raw:  "<analysis>\nthinking\n</analysis>\nSome leftover text",
			want: "Some leftover text",
		},
		{
			name: "multiple blank lines collapsed",
			raw:  "Line 1\n\n\n\nLine 2",
			want: "Line 1\nLine 2",
		},
		{
			name: "whitespace trimmed",
			raw:  "  \n Summary text \n  ",
			want: "Summary text",
		},
		{
			name: "empty after strip",
			raw:  "<analysis>\nthinking\n</analysis>\n\n",
			want: "",
		},
		{
			name: "unclosed summary tag",
			raw:  "<analysis>\nthinking\n</analysis>\n<summary>\n1. Primary Request\n2. Key Concepts",
			want: "Summary:\n1. Primary Request\n2. Key Concepts",
		},
		{
			name: "trailing tool-call closing tags",
			raw:  "<summary>\nContent here\n</summary>\n</parameter>\n</invoke>\n</parameter>\n</invoke>",
			want: "Summary:\nContent here",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cleanSummary(tt.raw)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAgentSpeed(t *testing.T) {
	tests := []struct {
		name  string
		speed llmapi.Speed
	}{
		{"fast reaches every request", llmapi.SpeedFast},
		{"unset sends no speed", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &mockService{
				responses: []mockResponse{
					toolCallResponse("my_tool", "{}", "c1"),
					stopResponse("done"),
				},
			}
			ag := NewAgent(svc, NewRegistry(&mockTool{
				name:   "my_tool",
				result: ToolResult{Content: "ok"},
			}), noSkills(), newMockStore(), NoMemory(),
				Config{SystemPrompt: "sys"})
			ag.SetSpeed(tt.speed)
			assert.Equal(t, tt.speed, ag.Speed())

			collectEvents(t, ag.Run(context.Background(), "d", "go"))
			require.Equal(t, 2, svc.getCallCount())
			assert.Equal(t, tt.speed, svc.requests[0].Speed)
			assert.Equal(t, tt.speed, svc.requests[1].Speed)
		})
	}
}

func TestPromptCacheKey(t *testing.T) {
	t.Run("sets PromptCacheKey to dialogue ID on every request", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("my_tool", "{}", "c1"),
				stopResponse("done"),
			},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(&mockTool{
			name:   "my_tool",
			result: ToolResult{Content: "ok"},
		}), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys"})

		collectEvents(t, ag.Run(context.Background(), "my-dialogue", "go"))
		require.Equal(t, 2, svc.getCallCount())

		// Every request must carry the dialogue ID as cache key.
		assert.Equal(t, "my-dialogue", svc.requests[0].PromptCacheKey)
		assert.Equal(t, "my-dialogue", svc.requests[1].PromptCacheKey)
	})

	t.Run("sends full messages on every iteration", func(t *testing.T) {
		svc := &mockService{
			responses: []mockResponse{
				toolCallResponse("my_tool", "{}", "c1"),
				stopResponse("done"),
			},
		}
		store := newMockStore()
		ag := NewAgent(svc, NewRegistry(&mockTool{
			name:   "my_tool",
			result: ToolResult{Content: "ok"},
		}), noSkills(), store, NoMemory(),
			Config{SystemPrompt: "sys"})

		collectEvents(t, ag.Run(context.Background(), "d", "go"))
		require.Equal(t, 2, svc.getCallCount())

		// Second request must include the full conversation
		// (user, assistant, tool) — no delta optimization.
		req2 := svc.requests[1]
		var hasUser, hasAssistant, hasTool bool
		for _, msg := range req2.Messages {
			switch msg.Role {
			case llmapi.RoleUser:
				hasUser = true
			case llmapi.RoleAssistant:
				hasAssistant = true
			case llmapi.RoleTool:
				hasTool = true
			}
		}
		assert.True(t, hasUser)
		assert.True(t, hasAssistant)
		assert.True(t, hasTool)
	})
}

func TestContextSnapshotShowsCurrentNotCumulative(t *testing.T) {
	// Regression: ContextSnapshot.TokensSent used to accumulate across all
	// completions (cumulative), inflating the displayed context usage
	// (e.g. 8m tokens / 3834%). It should reflect the current completion's
	// sent token count, not the sum across every iteration.

	store := newMockStore()
	tool := &mockTool{name: "my_tool", result: ToolResult{Content: "ok"}}

	svc := &mockService{
		contextWindowN: 200_000,
		responses: []mockResponse{
			{
				chunks:       []string{""},
				finishReason: llmapi.FinishReasonToolCall,
				toolCalls: []llmapi.ToolCall{{
					ID:       "call_1",
					Type:     llmapi.ToolTypeFunction,
					Function: llmapi.FunctionCall{Name: "my_tool", Arguments: `{}`},
				}},
				usage: llmapi.Usage{TokensSent: 50_000, TokensReceived: 500},
			},
			{
				chunks:       []string{"done"},
				finishReason: llmapi.FinishReasonStop,
				usage:        llmapi.Usage{TokensSent: 55_000, TokensReceived: 600},
			},
		},
	}

	ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(),
		Config{SystemPrompt: "test", Model: llmapi.ModelEntry{ContextWindow: 200_000}})

	events := collectEvents(t, ag.Run(context.Background(), "d", "go"))

	// The EventUsageUpdate after the first completion (tool call iteration).
	usageUpdates := eventsByType(events, EventUsageUpdate)
	require.NotEmpty(t, usageUpdates, "expected at least one EventUsageUpdate")
	first := usageUpdates[0]
	assert.Equal(t, 50_000, first.Context.TokensSent,
		"ContextSnapshot.TokensSent should be the current completion's sent tokens, not cumulative")
	assert.Equal(t, 500, first.Context.TokensReceived,
		"ContextSnapshot.TokensReceived should be the current completion's received tokens")

	// Cumulative usage in Usage field should still accumulate.
	assert.Equal(t, 50_000, first.Usage.TokensSent,
		"Usage.TokensSent should accumulate (first iteration only)")

	// The EventDone at the end should also use per-completion values.
	doneEvents := eventsByType(events, EventDone)
	require.NotEmpty(t, doneEvents)
	last := doneEvents[len(doneEvents)-1]
	assert.Equal(t, 55_000, last.Context.TokensSent,
		"final ContextSnapshot.TokensSent should be the last completion's sent tokens")
	assert.Equal(t, 600, last.Context.TokensReceived,
		"final ContextSnapshot.TokensReceived should be the last completion's received tokens")
}

// staticMemory is a MemoryRecaller that always returns the same memories.
type staticMemory struct {
	memories []Memory
}

func (m staticMemory) Recall(_ context.Context, _ []string, _ string, _ string) ([]Memory, error) {
	return m.memories, nil
}

// dialogueMemory records the dialogue ID each recall's context carries.
type dialogueMemory struct {
	dialogues []string
}

func (m *dialogueMemory) Recall(ctx context.Context, _ []string, _ string, _ string) ([]Memory, error) {
	m.dialogues = append(m.dialogues, DialogueIDFromContext(ctx))
	return nil, nil
}

func TestRecallKnowsTheDialogue(t *testing.T) {
	mem := &dialogueMemory{}
	ag := NewAgent(&mockService{responses: []mockResponse{stopResponse("ok")}}, NewRegistry(),
		noSkills(), newMockStore(), mem, Config{})

	events := collectEvents(t, ag.Run(context.Background(), "d1", "hello"))

	require.True(t, hasEventType(events, EventDone))
	assert.Equal(t, []string{"d1"}, mem.dialogues)
}

// recallFunc is a MemoryRecaller that recalls with f.
type recallFunc func(ctx context.Context) ([]Memory, error)

func (f recallFunc) Recall(ctx context.Context, _ []string, _ string, _ string) ([]Memory, error) {
	return f(ctx)
}

func TestRecallProgress(t *testing.T) {
	found := []Memory{{ID: "m1", Content: "One"}}
	tests := []struct {
		name string
		// report has the recall report a stage, and slow has it then wait
		// for its progress to show before it reports another.
		report, slow bool
		memories     []Memory
		err          error
		want         []string
	}{
		{
			name: "a slow recall shows what it does, then what it found", report: true, slow: true,
			memories: found,
			want:     []string{"progress: searching memories", "progress: compiling memories", "recall [m1] searched by meaning"},
		},
		{
			name: "a slow recall that finds nothing says so", report: true, slow: true,
			want: []string{"progress: searching memories", "progress: compiling memories", "recall [] searched by meaning"},
		},
		{
			name: "a slow recall that fails says why", report: true, slow: true, err: errors.New("timed out"),
			want: []string{"progress: searching memories", "progress: compiling memories", "recall [] searched by meaning: timed out"},
		},
		{
			name: "a quick recall shows only what it found", report: true, memories: found,
			want: []string{"recall [m1] "},
		},
		{name: "a quick recall that finds nothing shows nothing", report: true},
		{
			name: "a quick recall that fails says why", report: true, err: errors.New("go: not found"),
			want: []string{"recall [] : go: not found"},
		},
		{name: "a recall that never got under way keeps its failure to the log", err: errors.New("no memory module")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shown := make(chan struct{})
			mem := recallFunc(func(ctx context.Context) ([]Memory, error) {
				if tt.report {
					ReportRecall(ctx, RecallProgress{Stage: "searching memories"})
				}
				if tt.slow {
					<-shown
					ReportRecall(ctx, RecallProgress{Stage: "compiling memories", Note: "searched by meaning"})
				}
				return tt.memories, tt.err
			})
			ag := NewAgent(&mockService{responses: []mockResponse{stopResponse("ok")}}, NewRegistry(),
				noSkills(), newMockStore(), mem, Config{})
			before := time.Now()

			it := ag.Run(context.Background(), "d1", "hello")
			var got []string
			for {
				ev, ok := it.Next(context.Background())
				if !ok {
					break
				}
				switch ev.Type {
				case EventMemoryRecallProgress:
					if len(got) == 0 {
						close(shown)
					}
					assert.False(t, ev.MemoryStart.Before(before), "progress counts from the recall's start")
					got = append(got, "progress: "+ev.Text)
				case EventMemoryRecall:
					ids := make([]string, len(ev.Memories))
					for i, m := range ev.Memories {
						ids[i] = m.ID
					}
					line := fmt.Sprintf("recall %v %s", ids, ev.Text)
					if ev.Error != nil {
						line += ": " + ev.Error.Error()
					}
					got = append(got, line)
					assert.Positive(t, ev.MemoryDuration)
				}
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCachePrefixStability(t *testing.T) {
	// Simulates a realistic 4-iteration coding session:
	//   0: LLM calls read_file
	//   1: LLM calls apply_patch
	//   2: LLM calls bash (run tests)
	//   3: LLM responds "done"
	//
	// We capture every request and verify the message prefix is
	// strictly append-only — any prefix mutation between consecutive
	// requests means the prompt cache will miss.

	svc := &mockService{
		responses: []mockResponse{
			toolCallResponse("read_file", `{"path":"main.go"}`, "c1"),
			toolCallResponse("apply_patch", `{"patch":"..."}`, "c2"),
			toolCallResponse("bash", `{"cmd":"go test"}`, "c3"),
			stopResponse("All tests pass."),
		},
	}
	store := newMockStore()
	readTool := &mockTool{name: "read_file", result: ToolResult{Content: "package main\n"}}
	patchTool := &mockTool{name: "apply_patch", result: ToolResult{Content: "applied 1/1"}}
	bashTool := &mockTool{name: "bash", result: ToolResult{Content: "PASS"}}

	mem := staticMemory{memories: []Memory{
		{ID: "pref-1", Content: "User prefers concise code."},
	}}

	ag := NewAgent(svc, NewRegistry(readTool, patchTool, bashTool),
		noSkills(), store, mem,
		Config{SystemPrompt: "You are a coding assistant."})

	it := ag.Run(context.Background(), "d", "Fix the bug in main.go")
	events := collectEvents(t, it)
	require.True(t, hasEventType(events, EventDone))
	require.Equal(t, 4, svc.getCallCount(), "expected 4 LLM requests")

	// For each consecutive pair of requests, the earlier request's
	// messages must be an exact prefix of the later request's messages.
	// Any divergence means the prompt cache will miss.
	for i := 0; i+1 < len(svc.requests); i++ {
		prev := svc.requests[i].Messages
		curr := svc.requests[i+1].Messages

		if len(curr) < len(prev) {
			t.Errorf("request %d→%d: message count shrank (%d → %d); prefix destroyed",
				i, i+1, len(prev), len(curr))
			continue
		}

		// The previous request's messages must be a prefix of the
		// current request's messages (same role and content at each index).
		for j := range prev {
			if j >= len(curr) {
				break
			}
			if prev[j].Role != curr[j].Role {
				t.Errorf("request %d→%d: message[%d] role changed: %q → %q",
					i, i+1, j, prev[j].Role, curr[j].Role)
			}
			if prev[j].Content != curr[j].Content {
				// Truncate for readability.
				pc := prev[j].Content
				cc := curr[j].Content
				if len(pc) > 80 {
					pc = pc[:80] + "..."
				}
				if len(cc) > 80 {
					cc = cc[:80] + "..."
				}
				t.Errorf("request %d→%d: message[%d] (role=%s) content changed:\n  was:  %q\n  now:  %q",
					i, i+1, j, prev[j].Role, pc, cc)
			}
		}
	}

	// Log all requests for visibility.
	for i, req := range svc.requests {
		t.Logf("=== Request %d (%d messages) ===", i, len(req.Messages))
		for j, msg := range req.Messages {
			c := msg.Content
			if len(c) > 100 {
				c = c[:100] + "..."
			}
			t.Logf("  [%d] role=%-9s toolCallID=%-6s content=%q tcs=%d",
				j, msg.Role, msg.ToolCallID, c, len(msg.ToolCalls))
		}
	}
}

func TestNormalizeMessages(t *testing.T) {
	toolCall := func(id string) llmapi.ToolCall {
		return llmapi.ToolCall{
			ID:   id,
			Type: llmapi.ToolTypeFunction,
			Function: llmapi.FunctionCall{
				Name:      "read_file",
				Arguments: `{"path":"x"}`,
			},
		}
	}

	t.Run("drops empty assistant messages after stripping orphaned tool calls", func(t *testing.T) {
		// Simulates a model switch scenario: an assistant message has tool calls
		// but no text content (common for OpenAI). When tool calls are orphaned
		// (no matching tool results), stripping them leaves a completely empty
		// assistant message that would cause Anthropic's API to reject with
		// "text content blocks must be non-empty".
		msgs := normalizeMessages([]llmapi.Message{
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, Content: "", ToolCalls: []llmapi.ToolCall{
				{ID: "orphaned_1", Function: llmapi.FunctionCall{Name: "read_file", Arguments: `{"path":"x"}`}},
			}},
			{Role: llmapi.RoleUser, Content: "try again"},
		})
		// The assistant message should be dropped entirely.
		require.Len(t, msgs, 2)
		assert.Equal(t, llmapi.RoleUser, msgs[0].Role)
		assert.Equal(t, "hello", msgs[0].Content)
		assert.Equal(t, llmapi.RoleUser, msgs[1].Role)
		assert.Equal(t, "try again", msgs[1].Content)
	})

	t.Run("keeps assistant messages with content after stripping tool calls", func(t *testing.T) {
		msgs := normalizeMessages([]llmapi.Message{
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, Content: "Sure, let me check.", ToolCalls: []llmapi.ToolCall{
				{ID: "orphaned_1", Function: llmapi.FunctionCall{Name: "read_file", Arguments: `{"path":"x"}`}},
			}},
			{Role: llmapi.RoleUser, Content: "thanks"},
		})
		require.Len(t, msgs, 3)
		assert.Equal(t, llmapi.RoleAssistant, msgs[1].Role)
		assert.Equal(t, "Sure, let me check.", msgs[1].Content)
		assert.Empty(t, msgs[1].ToolCalls)
	})

	t.Run("drops matched tool calls and results that are not adjacent", func(t *testing.T) {
		msgs := normalizeMessages([]llmapi.Message{
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, Content: "I'll check.", ToolCalls: []llmapi.ToolCall{toolCall("late_1")}},
			{Role: llmapi.RoleUser, Content: "actually, continue"},
			{Role: llmapi.RoleTool, ToolCallID: "late_1", Content: "result"},
			{Role: llmapi.RoleAssistant, Content: "done"},
		})

		require.Len(t, msgs, 4)
		assert.Equal(t, llmapi.RoleUser, msgs[0].Role)
		assert.Equal(t, llmapi.RoleAssistant, msgs[1].Role)
		assert.Equal(t, "I'll check.", msgs[1].Content)
		assert.Empty(t, msgs[1].ToolCalls)
		assert.Equal(t, llmapi.RoleUser, msgs[2].Role)
		assert.Equal(t, llmapi.RoleAssistant, msgs[3].Role)
	})

	t.Run("keeps only immediate tool calls with results from partial group", func(t *testing.T) {
		msgs := normalizeMessages([]llmapi.Message{
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{toolCall("immediate_1"), toolCall("missing_1")}},
			{Role: llmapi.RoleTool, ToolCallID: "immediate_1", Content: "result"},
			{Role: llmapi.RoleUser, Content: "next"},
		})

		require.Len(t, msgs, 4)
		assert.Equal(t, llmapi.RoleAssistant, msgs[1].Role)
		require.Len(t, msgs[1].ToolCalls, 1)
		assert.Equal(t, "immediate_1", msgs[1].ToolCalls[0].ID)
		assert.Equal(t, llmapi.RoleTool, msgs[2].Role)
		assert.Equal(t, "immediate_1", msgs[2].ToolCallID)
	})

	t.Run("drops late tool result even when earlier assistant call has immediate result", func(t *testing.T) {
		msgs := normalizeMessages([]llmapi.Message{
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{toolCall("call_1")}},
			{Role: llmapi.RoleTool, ToolCallID: "call_1", Content: "first result"},
			{Role: llmapi.RoleAssistant, Content: "got it"},
			{Role: llmapi.RoleTool, ToolCallID: "call_1", Content: "duplicate late result"},
			{Role: llmapi.RoleUser, Content: "next"},
		})

		require.Len(t, msgs, 5)
		assert.Equal(t, llmapi.RoleTool, msgs[2].Role)
		assert.Equal(t, "first result", msgs[2].Content)
		for _, msg := range msgs[3:] {
			assert.NotEqual(t, llmapi.RoleTool, msg.Role)
		}
	})

	t.Run("keeps reasoning-only assistant message with replayable thinking block", func(t *testing.T) {
		msgs := normalizeMessages([]llmapi.Message{
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, ReasoningBlocks: []llmapi.ReasoningBlock{
				{Kind: "thinking", Text: "thinking out loud", Signature: "sig-1"},
			}},
			{Role: llmapi.RoleUser, Content: "next"},
		})

		require.Len(t, msgs, 3)
		assert.Equal(t, llmapi.RoleAssistant, msgs[1].Role)
		assert.Empty(t, msgs[1].Content, "reasoning must not be promoted to visible content")
		require.Len(t, msgs[1].ReasoningBlocks, 1)
		assert.Equal(t, "sig-1", msgs[1].ReasoningBlocks[0].Signature)
	})

	t.Run("drops legacy reasoning-only assistant message without replayable blocks", func(t *testing.T) {
		msgs := normalizeMessages([]llmapi.Message{
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, ReasoningContent: "legacy thinking, no signature"},
			{Role: llmapi.RoleUser, Content: "next"},
		})

		require.Len(t, msgs, 2)
		assert.Equal(t, llmapi.RoleUser, msgs[0].Role)
		assert.Equal(t, llmapi.RoleUser, msgs[1].Role)
		assert.Equal(t, "next", msgs[1].Content)
	})

	// Gemini rejects a function_response with an empty name. Legacy sessions
	// (saved before tool results carried Name) and any missed injection site
	// must be repaired by backfilling Name from the matching tool call.
	t.Run("backfills tool result Name from matching tool call", func(t *testing.T) {
		msgs := normalizeMessages([]llmapi.Message{
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{toolCall("c1")}},
			{Role: llmapi.RoleTool, ToolCallID: "c1", Content: "out"}, // Name omitted (legacy)
			{Role: llmapi.RoleUser, Content: "next"},
		})
		require.Len(t, msgs, 4)
		assert.Equal(t, llmapi.RoleTool, msgs[2].Role)
		assert.Equal(t, "read_file", msgs[2].Name)
	})

	t.Run("does not overwrite an existing tool result Name", func(t *testing.T) {
		msgs := normalizeMessages([]llmapi.Message{
			{Role: llmapi.RoleUser, Content: "hello"},
			{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{toolCall("c1")}},
			{Role: llmapi.RoleTool, ToolCallID: "c1", Name: "explicit", Content: "out"},
			{Role: llmapi.RoleUser, Content: "next"},
		})
		require.Len(t, msgs, 4)
		assert.Equal(t, "explicit", msgs[2].Name)
	})
}

func TestAgentRun_NormalizesNonAdjacentToolResultsBeforeReplay(t *testing.T) {
	t.Parallel()

	store := newMockStore()
	replayCall := llmapi.ToolCall{
		ID:   "late_1",
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionCall{
			Name:      "read_file",
			Arguments: `{"path":"x"}`,
		},
	}
	store.data["d"] = dialoguemanager.Dialogue{
		ID: "d",
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "inspect"},
			{Role: llmapi.RoleAssistant, Content: "I'll inspect.", ToolCalls: []llmapi.ToolCall{replayCall}},
			{Role: llmapi.RoleUser, Content: "continue instead"},
			{Role: llmapi.RoleTool, ToolCallID: "late_1", Content: "late result"},
		},
	}

	svc := &mockService{responses: []mockResponse{stopResponse("done")}}
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "sys"})

	events := collectEvents(t, ag.Run(context.Background(), "d", "continue"))
	assert.True(t, hasEventType(events, EventDone))
	require.Equal(t, 1, svc.getCallCount())
	require.Len(t, svc.requests, 1)

	for _, msg := range svc.requests[0].Messages {
		assert.NotEqual(t, llmapi.RoleTool, msg.Role,
			"late non-adjacent tool results must not be replayed to providers")
		for _, tc := range msg.ToolCalls {
			assert.NotEqual(t, "late_1", tc.ID,
				"tool calls without immediate results must not be replayed to providers")
		}
	}
}

func TestAgentRun_ContinueAfterReasoningOnlyTruncatedTurnWithRealStore(t *testing.T) {
	t.Parallel()
	const partialReasoning = "Let me analyze this step by step..."

	// A truncated turn that produced only reasoning text with no replayable
	// signature cannot be faithfully replayed: promoting private reasoning to
	// visible Content would mislabel it as speech, and providers that require
	// reasoning replay (Anthropic) reject unsigned thinking. So on the next
	// turn the legacy reasoning-only message is dropped, not promoted.
	svc := &mockService{
		responses: []mockResponse{
			{
				reasoningChunks: []string{partialReasoning},
				finishReason:    llmapi.FinishReasonLength,
			},
			stopResponse("...doing X and Y."),
		},
	}

	store := dialoguemanager.NewStore(storagestub.NewInMemoryService(), t.TempDir())
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

	_ = collectEventsWithTimeout(t, ag.Run(context.Background(), "d", "explain this"), 5*time.Second)
	_ = collectEventsWithTimeout(t, ag.Run(context.Background(), "d", "please continue"), 5*time.Second)

	require.Equal(t, 2, svc.getCallCount(), "expected 2 LLM requests across both turns")
	secondReq := svc.requests[1]
	for _, msg := range secondReq.Messages {
		assert.NotEqualf(t, partialReasoning, msg.Content,
			"legacy reasoning-only turn must not be replayed as visible content (role=%v)", msg.Role)
	}
}

func TestAgentRun_ReplaysSignedThinkingBlockOnContinuation(t *testing.T) {
	t.Parallel()
	const partialReasoning = "Let me analyze this step by step..."

	// A turn that carries a signed thinking block must replay that block on
	// the next request — as a reasoning block, never as visible content — so
	// the provider can verify the signature.
	svc := &mockService{
		responses: []mockResponse{
			{
				reasoningChunks: []string{partialReasoning},
				reasoningBlocks: []llmapi.ReasoningBlock{
					{Kind: "thinking", Text: partialReasoning, Signature: "sig-xyz"},
				},
				finishReason: llmapi.FinishReasonLength,
			},
			stopResponse("...doing X and Y."),
		},
	}

	store := dialoguemanager.NewStore(storagestub.NewInMemoryService(), t.TempDir())
	ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "test"})

	_ = collectEventsWithTimeout(t, ag.Run(context.Background(), "d", "explain this"), 5*time.Second)
	_ = collectEventsWithTimeout(t, ag.Run(context.Background(), "d", "please continue"), 5*time.Second)

	require.Equal(t, 2, svc.getCallCount(), "expected 2 LLM requests across both turns")
	secondReq := svc.requests[1]
	var foundBlock bool
	for _, msg := range secondReq.Messages {
		assert.NotEqual(t, partialReasoning, msg.Content,
			"reasoning must be replayed as a block, not promoted to content")
		for _, rb := range msg.ReasoningBlocks {
			if rb.Signature == "sig-xyz" && rb.Text == partialReasoning {
				foundBlock = true
			}
		}
	}
	assert.True(t, foundBlock,
		"second LLM request must replay the signed thinking block from the first turn")
}

func TestAssistantMessageHasReplayableContent(t *testing.T) {
	tests := []struct {
		name string
		msg  llmapi.Message
		want bool
	}{
		{"text", llmapi.Message{Content: "hi"}, true},
		{"tool call", llmapi.Message{ToolCalls: []llmapi.ToolCall{{ID: "c"}}}, true},
		{"multi content", llmapi.Message{MultiContent: []llmapi.ContentPart{{Text: "x"}}}, true},
		{"signed thinking block", llmapi.Message{ReasoningBlocks: []llmapi.ReasoningBlock{{Kind: "thinking", Signature: "s"}}}, true},
		{"redacted block with data", llmapi.Message{ReasoningBlocks: []llmapi.ReasoningBlock{{Kind: "redacted", Data: "d"}}}, true},
		{"empty", llmapi.Message{}, false},
		{"reasoning content only", llmapi.Message{ReasoningContent: "thought"}, false},
		{"unsigned thinking block", llmapi.Message{ReasoningBlocks: []llmapi.ReasoningBlock{{Kind: "thinking", Text: "t"}}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, assistantMessageHasReplayableContent(tt.msg))
		})
	}
}

func TestToolOutputSanitizedForWire(t *testing.T) {
	svc := &mockService{
		responses: []mockResponse{
			toolCallResponse("read", "{\"path\":\"a\xfftxt\"}", "call_r1"),
			stopResponse("done"),
		},
	}
	store := newMockStore()
	readTool := &mockTool{
		name: "read",
		executeFn: func(_ context.Context, _ string) ToolResult {
			return ToolResult{Content: "ok\xffbad"}
		},
	}
	ag := NewAgent(svc, NewRegistry(readTool), noSkills(), store, NoMemory(),
		Config{SystemPrompt: "system\xffprompt"})

	it := ag.Run(context.Background(), "d", "go\xffuser")
	events := collectEvents(t, it)
	require.True(t, hasEventType(events, EventDone))

	require.GreaterOrEqual(t, svc.getCallCount(), 2)
	for k, req := range svc.requests {
		for i, msg := range req.Messages {
			assert.Truef(t, utf8.ValidString(msg.Content),
				"request %d message %d content has invalid UTF-8: %q", k, i, msg.Content)
			for j, tc := range msg.ToolCalls {
				assert.Truef(t, utf8.ValidString(tc.Function.Arguments),
					"request %d message %d toolcall %d arguments has invalid UTF-8: %q",
					k, i, j, tc.Function.Arguments)
			}
		}
	}

	// The tool result content should be the sanitized version, with
	// U+FFFD in place of the stray 0xff byte.
	lastReq := svc.requests[svc.getCallCount()-1]
	var found bool
	for _, msg := range lastReq.Messages {
		if msg.Role == llmapi.RoleTool && msg.ToolCallID == "call_r1" {
			assert.Equal(t, "ok\ufffdbad", msg.Content)
			found = true
		}
	}
	assert.True(t, found, "expected sanitized tool result message in last request")
}

func TestTurnPolicyOutputShaping(t *testing.T) {
	big := strings.Repeat("line of output\n", 2000)
	trim := `
def output_action(o, s):
    return TRIM if o.tool == "dump" else KEEP

def output_tokens(o, s):
    return 600
`
	for _, tc := range []struct {
		name      string
		documents bool
		wantTrim  bool
	}{
		{"trimmed with a footer naming its document", true, true},
		{"kept without a document store", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &mockService{responses: []mockResponse{
				toolCallResponse("dump", `{}`, "c1"),
				stopResponse("done"),
			}}
			docs := dialoguemanager.NewOutputStore(t.TempDir())
			cfg := Config{SystemPrompt: "sys", Policy: mustTurnPolicy(t, trim)}
			if tc.documents {
				cfg.Documents = docs
			}
			tool := &mockTool{name: "dump", result: ToolResult{Content: big}}
			ag := NewAgent(svc, NewRegistry(tool), noSkills(), newMockStore(), NoMemory(), cfg)
			events := collectEvents(t, ag.Run(t.Context(), "d", "go"))

			results := eventsByType(events, EventToolResult)
			require.Len(t, results, 1)
			require.Len(t, svc.requests, 2)
			sent := svc.requests[1].Messages[len(svc.requests[1].Messages)-1]
			require.Equal(t, llmapi.RoleTool, sent.Role)
			assert.Equal(t, results[0].ToolOutput, sent.Content, "the chat shows what the model sees")
			stored, err := docs.ByCall("d", "c1")
			require.NoError(t, err)
			if tc.wantTrim {
				require.Len(t, stored, 1)
				d := stored[0]
				assert.LessOrEqual(t, len(sent.Content), 600*4+60)
				assert.True(t, strings.HasSuffix(sent.Content,
					agentenv.ShortenedFooter(d, len(big)/4, 2000)), sent.Content)
				assert.Regexp(t, `\n…\[lines \d+–\d+ omitted; document_read id=`+d.ID+` start_line=\d+ end_line=\d+ reads them\]…\n`, sent.Content)
				text, total, err := docs.ReadBytes("d", d.ID, 0, 0)
				require.NoError(t, err)
				assert.Equal(t, big, text)
				assert.Equal(t, int64(len(big)), total)
			} else {
				assert.Equal(t, TruncateMiddle(big, DefaultMaxToolOutputBytes), sent.Content)
				assert.Empty(t, stored)
			}
		})
	}
}

// kindTool is a mockTool that declares the kind of its results.
type kindTool struct {
	*mockTool
	kind agentenv.Kind
}

func (t kindTool) ResultKind() agentenv.Kind { return t.kind }

func TestOperations(t *testing.T) {
	docs := dialoguemanager.NewOutputStore(t.TempDir())
	reader := &mockTool{name: "reader", executeFn: func(_ context.Context, args string) ToolResult {
		return ToolResult{Content: "read " + args, Document: &agentenv.Document{
			Kind: agentenv.KindMatches, Items: []any{agentenv.Match{Path: "a.go", Line: 3}},
		}}
	}}
	ack := kindTool{&mockTool{name: "ack", result: ToolResult{Content: "done"}}, agentenv.KindControl}
	type invoked struct {
		result ToolResult
		err    error
	}
	var got []invoked
	var available []llmapi.Tool
	script := &mockTool{name: "script", executeFn: func(ctx context.Context, _ string) ToolResult {
		ops := EnvironmentFromContext(ctx).Operations
		available = ops.Available()
		for _, name := range []string{"reader", "reader", "ack", "hidden"} {
			r, err := ops.Invoke(ctx, name, `{"n":1}`)
			got = append(got, invoked{r, err})
		}
		return ToolResult{Content: "ran"}
	}}
	svc := &mockService{responses: []mockResponse{toolCallResponse("script", `{}`, "s1"), stopResponse("done")}}
	ag := NewAgent(svc, NewRegistry(script, reader, ack), noSkills(), newMockStore(), NoMemory(), Config{
		SystemPrompt: "sys", Documents: docs,
	})
	collectEvents(t, ag.Run(t.Context(), "d", "go"))

	require.Len(t, got, 4)
	assert.Equal(t, int32(2), reader.execCount.Load(), "each invocation runs the tool once")
	for i, id := range []string{"s1.1", "s1.2"} {
		require.NoError(t, got[i].err)
		require.NotNil(t, got[i].result.Descriptor, "a nested result is a document of the dialogue")
		d := *got[i].result.Descriptor
		assert.Equal(t, id, d.Origin.CallID)
		assert.Equal(t, "s1", d.Origin.Script, "it names the call that ran it")
		assert.Equal(t, "reader", d.Origin.Tool)
		assert.Equal(t, 1, d.Items, "and keeps its typed rows")
		raw, err := docs.ReadItems("d", d.ID, 0, 0)
		require.NoError(t, err)
		assert.JSONEq(t, `{"path":"a.go","line":3,"text":""}`, string(raw[0]))
	}
	assert.NotEqual(t, got[0].result.Descriptor.ID, got[1].result.Descriptor.ID)
	require.ErrorContains(t, got[2].err, "steers the conversation")
	assert.Zero(t, ack.execCount.Load())
	require.ErrorContains(t, got[3].err, `no tool "hidden"`)
	var names []string
	for _, def := range available {
		names = append(names, def.Function.Name)
	}
	assert.Equal(t, []string{"reader", "script"}, names)
}

func TestEveryInformativeResultIsStored(t *testing.T) {
	svc := &mockService{responses: []mockResponse{
		toolCallsResponse(
			llmapi.ToolCall{ID: "small", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "small"}},
			llmapi.ToolCall{ID: "large", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "large"}},
			llmapi.ToolCall{ID: "page", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "page"}},
			llmapi.ToolCall{ID: "ack", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "ack"}},
			llmapi.ToolCall{ID: "failed", Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: "failed"}},
		),
		stopResponse("done"),
	}}
	docs := dialoguemanager.NewOutputStore(t.TempDir())
	small := &mockTool{name: "small", result: ToolResult{Content: "short"}}
	large := &mockTool{name: "large", result: ToolResult{Content: strings.Repeat("l", minShapeBytes+1)}}
	page := kindTool{&mockTool{name: "page", result: ToolResult{Content: strings.Repeat("p", 16_000)}}, agentenv.KindView}
	ack := kindTool{&mockTool{name: "ack", result: ToolResult{Content: "done"}}, agentenv.KindControl}
	failed := &mockTool{name: "failed", result: ToolResult{Content: "error: boom", IsError: true}}
	ag := NewAgent(svc, NewRegistry(small, large, page, ack, failed), noSkills(), newMockStore(), NoMemory(), Config{
		SystemPrompt: "sys", Documents: docs,
	})
	events := collectEvents(t, ag.Run(t.Context(), "d", "go"))

	byCall := func(id string) []agentenv.Descriptor {
		ds, err := docs.ByCall("d", id)
		require.NoError(t, err)
		return ds
	}
	for _, id := range []string{"small", "large", "failed"} {
		require.Len(t, byCall(id), 1, "%s is stored", id)
	}
	assert.True(t, byCall("failed")[0].IsError)
	assert.Empty(t, byCall("page"), "a page of a document is not stored again")
	assert.Empty(t, byCall("ack"), "an acknowledgement needs no document")
	for _, tool := range []*mockTool{small, large, page.mockTool, ack.mockTool, failed} {
		assert.Equal(t, int32(1), tool.execCount.Load(), "%s ran once", tool.name)
	}
	outputs := make(map[string]string)
	for _, ev := range eventsByType(events, EventToolResult) {
		outputs[ev.ToolName] = ev.ToolOutput
	}
	d := byCall("small")[0]
	assert.Equal(t, "short\n"+agentenv.Trailer(d), outputs["small"], "a whole result names its document")
	assert.Equal(t, page.result.Content, outputs["page"], "the default policy does not trim a page")
	assert.Equal(t, "done", outputs["ack"])
	text, _, err := docs.ReadBytes("d", d.ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "short", text)
	assert.Equal(t, "small", d.Origin.Tool)
	assert.Equal(t, "small", d.Origin.CallID)
}

func call(id, name string) llmapi.ToolCall {
	return llmapi.ToolCall{ID: id, Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: name, Arguments: "{}"}}
}

func TestCompactDialogueStepActions(t *testing.T) {
	big := strings.Repeat("x", 4000)
	d := dialoguemanager.Dialogue{
		ID: "d",
		Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "task"},
			{Role: llmapi.RoleAssistant, Content: "reading", ToolCalls: []llmapi.ToolCall{
				call("c1", "read_file"), call("c2", "bash"), call("c3", "search"),
			}},
			{Role: llmapi.RoleTool, ToolCallID: "c1", Content: big},
			{Role: llmapi.RoleTool, ToolCallID: "c2", Content: "PASS"},
			{Role: llmapi.RoleTool, ToolCallID: "c3", Content: "matches"},
			{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{call("c4", "bash")}},
			{Role: llmapi.RoleTool, ToolCallID: "c4", Content: "noise"},
			{Role: llmapi.RoleAssistant, Content: "done"},
		},
		TurnState: dialoguemanager.TurnState{Pins: []string{"c2", "c3", "c4"}, Marks: []string{"subtask"}},
	}
	for _, tc := range []struct {
		name          string
		actions       map[string]turnpolicy.Action
		wantSummarize []string // tool call IDs the summarizer sees
		wantCarried   []llmapi.Message
		wantPins      []string
	}{
		{
			name:          "without actions every step is summarized",
			wantSummarize: []string{"c1", "c2", "c3", "c4"},
		},
		{
			name: "kept and masked steps follow the summary, dropped ones vanish",
			actions: map[string]turnpolicy.Action{
				"c1": turnpolicy.Mask, "c2": turnpolicy.Keep, "c4": turnpolicy.Drop,
			},
			wantSummarize: []string{"c3"},
			wantCarried: []llmapi.Message{
				{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{call("c1", "read_file"), call("c2", "bash")}},
				{Role: llmapi.RoleTool, ToolCallID: "c1", Name: "read_file", Content: "[output masked: 1000 tokens]"},
				{Role: llmapi.RoleTool, ToolCallID: "c2", Name: "bash", Content: "PASS"},
				{Role: llmapi.RoleUser, Content: CompactStepsNote},
			},
			wantPins: []string{"c2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &mockService{responses: []mockResponse{stopResponse("summary")}}
			store := newMockStore()
			require.NoError(t, store.Create(t.Context(), d))

			var opts []CompactOption
			if tc.actions != nil {
				opts = append(opts, WithStepActions(tc.actions))
			}
			msgs, _, err := CompactDialogue(t.Context(), svc, llmapi.ModelEntry{}, store, d, opts...)
			require.NoError(t, err)

			var summarized []string
			for _, m := range svc.requests[0].Messages {
				if m.Role == llmapi.RoleTool {
					summarized = append(summarized, m.ToolCallID)
				}
			}
			assert.Equal(t, tc.wantSummarize, summarized)
			require.GreaterOrEqual(t, len(msgs), 2)
			assert.Equal(t, CompactSummaryPrefix+"Conversation index, oldest first:\n"+
				"- `d-archived`: The user asked: task\n\n"+recoveryTip+"\n\nsummary", msgs[1].Content)
			if tc.wantCarried == nil {
				assert.Empty(t, msgs[2:])
			} else {
				assert.Equal(t, tc.wantCarried, msgs[2:])
			}

			stored, ok := store.getDialogue("d")
			require.True(t, ok)
			if tc.wantPins == nil {
				assert.Empty(t, stored.TurnState.Pins)
			} else {
				assert.Equal(t, tc.wantPins, stored.TurnState.Pins)
			}
			assert.Empty(t, stored.TurnState.Marks)
		})
	}
}

func TestSplitStepsWithoutActions(t *testing.T) {
	msgs := []llmapi.Message{
		{Role: llmapi.RoleUser, Content: "task"},
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{call("c1", "bash")}},
		{Role: llmapi.RoleTool, ToolCallID: "c1", Content: "out"},
	}
	summarized, carried := splitSteps(msgs, nil, nil)
	assert.Equal(t, msgs, summarized)
	assert.Nil(t, carried)
}

// proposeTool proposes source through the policy host, as the policy
// tool does.
type proposeTool struct{ source string }

func (proposeTool) Definition() llmapi.Tool {
	return llmapi.Tool{Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionDefinition{Name: "propose"}}
}

func (p proposeTool) Execute(ctx context.Context, _ string) ToolResult {
	version, _, err := PolicyHostFromContext(ctx).Propose(p.source)
	if err != nil {
		return ToolResult{Content: err.Error(), IsError: true}
	}
	return ToolResult{Content: fmt.Sprintf("staged v%d", version)}
}

func (proposeTool) Summary(string) string         { return "" }
func (proposeTool) NeedsDeterministicOrder() bool { return true }

func TestTurnPolicyStagedAfterBatch(t *testing.T) {
	big := strings.Repeat("line of output\n", 2000)
	src := `
def choose_effort(s):
    return LOW

def output_action(o, s):
    return PREVIEW
`
	svc := &mockService{responses: []mockResponse{
		toolCallsResponse(call("c1", "propose"), call("c2", "dump")),
		stopResponse("done"),
	}}
	store := newMockStore()
	dump := &mockTool{name: "dump", result: ToolResult{Content: big}}
	docs := dialoguemanager.NewOutputStore(t.TempDir())
	ag := NewAgent(svc, NewRegistry(proposeTool{source: src}, dump), noSkills(), store, NoMemory(), Config{
		SystemPrompt: "sys", Documents: docs,
	})
	ag.SetEffort(llmapi.ReasoningEffortHigh)
	events := collectEvents(t, ag.Run(t.Context(), "d", "go"))
	require.Empty(t, eventsByType(events, EventError))

	loaded := eventsByType(events, EventPolicyLoaded)
	require.Len(t, loaded, 1)
	assert.Equal(t, 1, loaded[0].PolicyVersion)
	assert.Equal(t, []string{turnpolicy.HookChooseEffort, turnpolicy.HookOutputAction}, loaded[0].PolicyHooks)

	require.Len(t, svc.requests, 2)
	assert.Equal(t, llmapi.ReasoningEffortHigh, svc.requests[0].ReasoningEffort)
	assert.Equal(t, llmapi.ReasoningEffortLow, svc.requests[1].ReasoningEffort, "the staged policy applies after the batch")
	last := svc.requests[1].Messages[len(svc.requests[1].Messages)-1]
	require.Equal(t, "c2", last.ToolCallID)
	stored, err := docs.ByCall("d", "c2")
	require.NoError(t, err)
	require.Len(t, stored, 1)
	shaped := ToolResult{Content: big, Descriptor: &stored[0], ContentLine: 1}
	shapeToolResult(&shaped, turnpolicy.OutputTrim, turnpolicy.DefaultOutputTokens, DefaultMaxToolOutputBytes)
	assert.Equal(t, shaped.Content, last.Content,
		"the batch that staged the policy is shaped by the policy it ran under, not PREVIEW")
	assert.True(t, slices.ContainsFunc(svc.requests[1].Messages, func(m llmapi.Message) bool {
		return m.Role == llmapi.RoleSystem && strings.HasPrefix(m.Content, "Active turn policy v1")
	}))

	d, ok := store.getDialogue("d")
	require.True(t, ok)
	require.NotNil(t, d.TurnState.Policy)
	assert.Equal(t, 1, d.TurnState.Policy.Version)
	assert.Equal(t, "tool", d.TurnState.Policy.Origin)
	assert.Equal(t, turnpolicy.Hash(d.TurnState.Policy.Source), d.TurnState.Policy.Hash)
}

func TestTurnPolicyStoredReload(t *testing.T) {
	low := "def choose_effort(s):\n    return LOW\n"
	policyTool := []Tool{&mockTool{name: policyToolName}}
	for _, tc := range []struct {
		name         string
		author       PolicyAuthor
		tools        []Tool
		stored       *dialoguemanager.PolicyRecord
		configured   string
		wantEffort   llmapi.ReasoningEffort
		wantFallback bool
		wantVersion  int
	}{
		{
			name:        "the stored version decides",
			author:      PolicyAuthorTool,
			tools:       policyTool,
			stored:      &dialoguemanager.PolicyRecord{Version: 3, Source: low, Hash: turnpolicy.Hash(low), Origin: "tool"},
			wantEffort:  llmapi.ReasoningEffortLow,
			wantVersion: 3,
		},
		{
			name:        "the stored version wins over the configured policy",
			tools:       policyTool,
			stored:      &dialoguemanager.PolicyRecord{Version: 3, Source: low, Origin: "tool"},
			configured:  "def choose_effort(s):\n    return MINIMAL\n",
			wantEffort:  llmapi.ReasoningEffortLow,
			wantVersion: 3,
		},
		{
			name:        "a version the policy model wrote decides for the side author",
			author:      PolicyAuthorSide,
			stored:      &dialoguemanager.PolicyRecord{Version: 3, Source: low, Origin: "side"},
			wantEffort:  llmapi.ReasoningEffortLow,
			wantVersion: 3,
		},
		{
			name:       "without an author, the agent's version is dropped",
			author:     PolicyAuthorOff,
			stored:     &dialoguemanager.PolicyRecord{Version: 3, Source: low, Origin: "tool"},
			wantEffort: llmapi.ReasoningEffortHigh,
		},
		{
			name:        "without an author, the policy model's version gives way to the configured policy",
			author:      PolicyAuthorOff,
			stored:      &dialoguemanager.PolicyRecord{Version: 3, Source: low, Origin: "side"},
			configured:  "def choose_effort(s):\n    return MINIMAL\n",
			wantEffort:  llmapi.ReasoningEffortMinimal,
			wantVersion: 1,
		},
		{
			name:        "without an author, the version the user loaded decides",
			author:      PolicyAuthorOff,
			stored:      &dialoguemanager.PolicyRecord{Version: 2, Source: low, Origin: "user"},
			wantEffort:  llmapi.ReasoningEffortLow,
			wantVersion: 2,
		},
		{
			name:        "a stored default version ignores the configured policy",
			stored:      &dialoguemanager.PolicyRecord{Version: 2, Origin: "user"},
			configured:  low,
			wantEffort:  llmapi.ReasoningEffortHigh,
			wantVersion: 2,
		},
		{
			name:         "a stored version that no longer compiles falls back",
			tools:        policyTool,
			stored:       &dialoguemanager.PolicyRecord{Version: 4, Source: "def choose_effort(s):\n    for", Origin: "tool"},
			wantEffort:   llmapi.ReasoningEffortHigh,
			wantFallback: true,
			wantVersion:  4,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &mockService{responses: []mockResponse{stopResponse("done")}}
			store := newMockStore()
			require.NoError(t, store.Create(t.Context(), dialoguemanager.Dialogue{
				ID:        "d",
				Messages:  []llmapi.Message{{Role: llmapi.RoleSystem, Content: "sys"}},
				TurnState: dialoguemanager.TurnState{Policy: tc.stored},
			}))
			cfg := Config{SystemPrompt: "sys", PolicyAuthor: tc.author}
			if tc.configured != "" {
				cfg.Policy = mustTurnPolicy(t, tc.configured)
			}
			ag := NewAgent(svc, NewRegistry(tc.tools...), noSkills(), store, NoMemory(), cfg)
			ag.SetEffort(llmapi.ReasoningEffortHigh)
			shown, err := ag.ShowPolicy(t.Context(), "d")
			require.NoError(t, err)
			assert.Equal(t, tc.wantVersion, shown.Version)
			events := collectEvents(t, ag.Run(t.Context(), "d", "go"))
			require.Len(t, svc.requests, 1)
			assert.Equal(t, tc.wantEffort, svc.requests[0].ReasoningEffort)
			assert.Equal(t, tc.wantFallback, hasEventType(events, EventPolicyFallback))
		})
	}
}

func TestSetOverrides(t *testing.T) {
	o := dialoguemanager.Overrides{Model: "test/other", Effort: llmapi.ReasoningEffortLow}

	t.Run("a stored dialogue stores them at once", func(t *testing.T) {
		store := seededStore(t)
		ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "sys"})

		require.NoError(t, ag.SetOverrides(t.Context(), "d", o))
		d, ok := store.getDialogue("d")
		require.True(t, ok)
		assert.Equal(t, o, d.Overrides)
	})

	t.Run("a dialogue not stored yet is stored with them", func(t *testing.T) {
		store := newMockStore()
		svc := &mockService{responses: []mockResponse{stopResponse("done"), stopResponse("again")}}
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "sys"})

		require.NoError(t, ag.SetOverrides(t.Context(), "new", o))
		_, ok := store.getDialogue("new")
		require.False(t, ok, "choosing a model stores no dialogue")

		collectEvents(t, ag.Run(t.Context(), "new", "go"))
		d, ok := store.getDialogue("new")
		require.True(t, ok)
		assert.Equal(t, o, d.Overrides)

		require.NoError(t, store.Delete(t.Context(), "new"))
		collectEvents(t, ag.Run(t.Context(), "new", "go"))
		d, ok = store.getDialogue("new")
		require.True(t, ok)
		assert.Zero(t, d.Overrides, "the overrides are stored with the dialogue once")
	})
}

func TestLoadPolicy(t *testing.T) {
	low := "def choose_effort(s):\n    return LOW\n"
	stop := "def allow_stop(s):\n    return s.consecutive_errors == 0 or s.stop_refusals >= 2\n"

	t.Run("a stored dialogue keeps the version for its next Run", func(t *testing.T) {
		store := seededStore(t)
		svc := &mockService{responses: []mockResponse{stopResponse("done")}}
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "sys"})
		ag.SetEffort(llmapi.ReasoningEffortHigh)

		version, hooks, err := ag.LoadPolicy(t.Context(), "d", low)
		require.NoError(t, err)
		assert.Equal(t, 1, version)
		assert.Equal(t, []string{turnpolicy.HookChooseEffort}, hooks)

		version, hooks, err = ag.LoadPolicy(t.Context(), "d", stop)
		require.NoError(t, err)
		assert.Equal(t, 2, version)
		assert.Equal(t, []string{turnpolicy.HookChooseEffort, turnpolicy.HookAllowStop}, hooks,
			"hooks the new source leaves out keep their definition")

		r, err := ag.ShowPolicy(t.Context(), "d")
		require.NoError(t, err)
		assert.Equal(t, 2, r.Version)
		assert.Equal(t, "user", r.Origin)

		collectEvents(t, ag.Run(t.Context(), "d", "go"))
		assert.Equal(t, llmapi.ReasoningEffortLow, svc.requests[0].ReasoningEffort)

		version, hooks, err = ag.LoadPolicy(t.Context(), "d", "")
		require.NoError(t, err)
		assert.Equal(t, 3, version)
		assert.Empty(t, hooks)
		r, err = ag.ShowPolicy(t.Context(), "d")
		require.NoError(t, err)
		assert.Empty(t, r.Source)
	})

	t.Run("a dialogue not stored yet starts with it and stores it", func(t *testing.T) {
		store := newMockStore()
		svc := &mockService{responses: []mockResponse{stopResponse("done")}}
		ag := NewAgent(svc, NewRegistry(), noSkills(), store, NoMemory(), Config{SystemPrompt: "sys"})
		ag.SetEffort(llmapi.ReasoningEffortHigh)

		_, _, err := ag.LoadPolicy(t.Context(), "new", low)
		require.NoError(t, err)
		r, err := ag.ShowPolicy(t.Context(), "new")
		require.NoError(t, err)
		assert.Equal(t, 1, r.Version)

		collectEvents(t, ag.Run(t.Context(), "new", "go"))
		assert.Equal(t, llmapi.ReasoningEffortLow, svc.requests[0].ReasoningEffort)
		d, ok := store.getDialogue("new")
		require.True(t, ok)
		require.NotNil(t, d.TurnState.Policy)
		assert.Equal(t, low, d.TurnState.Policy.Source)
	})

	t.Run("a policy that breaks an invariant is rejected", func(t *testing.T) {
		ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), seededStore(t), NoMemory(), Config{SystemPrompt: "sys"})
		_, _, err := ag.LoadPolicy(t.Context(), "d", "def allow_stop(s):\n    return False\n")
		var ce *turnpolicy.Counterexample
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, "I3", ce.Rule)
	})

	t.Run("an operator rule rejects a policy", func(t *testing.T) {
		ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), seededStore(t), NoMemory(), Config{
			SystemPrompt: "sys",
			Rules:        []turnpolicy.Rule{{Name: "no-low", Expr: "choose_effort(s) != LOW", Doc: "never low"}},
		})
		_, _, err := ag.LoadPolicy(t.Context(), "d", low)
		var ce *turnpolicy.Counterexample
		require.ErrorAs(t, err, &ce)
		assert.Equal(t, "no-low", ce.Rule)
	})

	t.Run("the configured policy shows until the dialogue has its own", func(t *testing.T) {
		ag := NewAgent(&mockService{}, NewRegistry(), noSkills(), seededStore(t), NoMemory(), Config{
			SystemPrompt: "sys", Policy: mustTurnPolicy(t, low),
		})
		r, err := ag.ShowPolicy(t.Context(), "d")
		require.NoError(t, err)
		assert.Equal(t, dialoguemanager.PolicyRecord{
			Version: 1, Source: low, Hash: turnpolicy.Hash(low), Origin: "config",
		}, r)
	})
}

func submitResponse(id, source string) mockResponse {
	args, _ := json.Marshal(map[string]string{"source": source})
	return toolCallResponse(submitPolicyTool, string(args), id)
}

func TestTurnPolicySideAuthor(t *testing.T) {
	refuse := "def allow_stop(s):\n    return False\n"
	low := "def choose_effort(s):\n    return LOW\n"
	svc := &mockService{responses: []mockResponse{
		submitResponse("a1", refuse),
		submitResponse("a2", low),
		stopResponse("done"),
	}}
	store := newMockStore()
	tool := &mockTool{name: "policy"}
	ag := NewAgent(svc, NewRegistry(tool), noSkills(), store, NoMemory(), Config{
		SystemPrompt: "sys", PolicyAuthor: PolicyAuthorSide,
	})
	ag.SetEffort(llmapi.ReasoningEffortHigh)
	events := collectEvents(t, ag.Run(t.Context(), "d", "fix the flaky test"))
	require.Empty(t, eventsByType(events, EventError))
	require.Len(t, svc.requests, 3)

	authoring := svc.requests[0]
	require.Len(t, authoring.Tools, 1)
	assert.Equal(t, submitPolicyTool, authoring.Tools[0].Function.Name)
	assert.Contains(t, authoring.Messages[1].Content, "fix the flaky test")
	rejection := svc.requests[1].Messages[len(svc.requests[1].Messages)-1]
	assert.Equal(t, llmapi.RoleTool, rejection.Role)
	assert.Contains(t, rejection.Content, "rule I3 fails")

	acting := svc.requests[2]
	assert.Equal(t, llmapi.ReasoningEffortLow, acting.ReasoningEffort)
	for _, m := range acting.Messages {
		assert.NotContains(t, m.Content, submitPolicyTool, "the acting transcript never sees the author")
	}
	loaded := eventsByType(events, EventPolicyLoaded)
	require.Len(t, loaded, 1)
	d, ok := store.getDialogue("d")
	require.True(t, ok)
	require.NotNil(t, d.TurnState.Policy)
	assert.Equal(t, "side", d.TurnState.Policy.Origin)
}

func TestReviseWithToolAuthor(t *testing.T) {
	for _, tc := range []struct {
		name     string
		author   PolicyAuthor
		tools    []Tool
		fired    bool
		wantNote string
	}{
		{"fired with the policy tool", PolicyAuthorTool, []Tool{&mockTool{name: policyToolName}}, true, policyReviseNote},
		{"the default author is the tool", "", []Tool{&mockTool{name: policyToolName}}, true, policyReviseNote},
		{"not fired", PolicyAuthorTool, []Tool{&mockTool{name: policyToolName}}, false, ""},
		{"without the policy tool", PolicyAuthorTool, nil, true, ""},
		{"off", PolicyAuthorOff, []Tool{&mockTool{name: policyToolName}}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ag := NewAgent(&mockService{}, NewRegistry(tc.tools...), noSkills(), newMockStore(), NoMemory(), Config{
				PolicyAuthor: tc.author,
			})
			tracker := newTurnTracker(0, turnpolicy.Default{}, nil)
			assert.Equal(t, tc.wantNote, ag.revise(t.Context(), tracker, "task", nil, 1, tc.fired))
		})
	}
}

func TestReviseWithSideAuthor(t *testing.T) {
	low := "def choose_effort(s):\n    return LOW\n"
	svc := &mockService{responses: []mockResponse{submitResponse("a1", low), submitResponse("a2", low)}}
	ag := NewAgent(svc, NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{PolicyAuthor: PolicyAuthorSide})
	tracker := newTurnTracker(1000, turnpolicy.Default{}, nil)

	for _, step := range []struct {
		iteration int
		trigger   func()
		fired     bool
		wantCalls int
	}{
		{iteration: 1, wantCalls: 0},
		{iteration: 2, trigger: func() { tracker.noteFallback("should_compact", errors.New("boom")) }, wantCalls: 1},
		{iteration: 4, fired: true, wantCalls: 1},
		{iteration: 7, fired: true, wantCalls: 2},
		{iteration: 8, trigger: func() { tracker.startCompaction(); tracker.startCompaction() }, wantCalls: 2},
	} {
		if step.trigger != nil {
			step.trigger()
		}
		assert.Empty(t, ag.revise(t.Context(), tracker, "task", nil, step.iteration, step.fired))
		assert.Equal(t, step.wantCalls, svc.getCallCount(), "iteration %d", step.iteration)
	}

	p, r, ok := tracker.takeStaged()
	require.True(t, ok)
	assert.Equal(t, []string{turnpolicy.HookChooseEffort}, p.Defined())
	assert.Equal(t, 2, r.Version, "each authoring stages the next version")
	assert.Equal(t, policyOriginSide, r.Origin)
	assert.Contains(t, svc.requests[0].Messages[1].Content, "Why now: the should_compact hook failed.")
	assert.Contains(t, svc.requests[0].Messages[1].Content, "- should_compact: boom")
	assert.Contains(t, svc.requests[1].Messages[1].Content, "Why now: the policy's revise hook fired.")
}

func TestReviseWithSideAuthorAfterACompactionFallback(t *testing.T) {
	low := "def choose_effort(s):\n    return LOW\n"
	svc := &mockService{responses: []mockResponse{submitResponse("a1", low)}}
	ag := NewAgent(svc, NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{PolicyAuthor: PolicyAuthorSide})
	tracker := newTurnTracker(1000, turnpolicy.Default{}, nil)
	tracker.compactFellBack("test/test-model")

	assert.Empty(t, ag.revise(t.Context(), tracker, "task", nil, 1, false))
	require.Equal(t, 1, svc.getCallCount(), "a fallback asks the policy model for a revision")
	assert.Contains(t, svc.requests[0].Messages[1].Content, "Why now: compaction fell back to test/test-model.")
	assert.Contains(t, svc.requests[0].Messages[1].Content, "Compaction fallbacks this turn: 1.")
	_, _, ok := tracker.takeStaged()
	assert.True(t, ok)
}
