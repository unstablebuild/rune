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

package headless

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/agent"
)

// fixedClock keeps golden output stable.
func fixedClock() func() time.Time {
	ts := time.Date(2026, 8, 11, 8, 52, 33, 0, time.UTC)
	return func() time.Time { return ts }
}

func newTestBuilder(t *testing.T) *Builder {
	t.Helper()
	b := NewBuilder(BuilderConfig{
		AgentVersion:    "v1.2.3",
		SessionID:       "run-1",
		ModelName:       "claude-opus-4-6",
		ReasoningEffort: "high",
	})
	b.now = fixedClock()
	return b
}

func TestBuilderStepSequencing(t *testing.T) {
	b := newTestBuilder(t)
	b.AddUserStep("do the thing")
	b.AddEvent(agent.Event{Type: agent.EventText, Text: "on it"})
	b.AddEvent(agent.Event{Type: agent.EventUsageUpdate})
	b.AddEvent(agent.Event{Type: agent.EventText, Text: "done"})
	b.AddEvent(agent.Event{Type: agent.EventUsageUpdate})

	traj := b.Finish()

	require.Len(t, traj.Steps, 3)
	for i, s := range traj.Steps {
		assert.Equal(t, i+1, s.StepID)
	}
	assert.Equal(t, SchemaVersion, traj.SchemaVersion)
	assert.Equal(t, "rune-agent", traj.Agent.Name)
	assert.Equal(t, 3, traj.FinalMetrics.TotalSteps)
}

func TestBuilderOmitsAgentFieldsOnNonAgentSteps(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(b *Builder)
		index int
	}{
		{
			name:  "user step",
			build: func(b *Builder) { b.AddUserStep("hello") },
			index: 0,
		},
		{
			name: "refusal system step",
			build: func(b *Builder) {
				b.AddEvent(agent.Event{Type: agent.EventRefusal})
			},
			index: 0,
		},
		{
			name: "error system step",
			build: func(b *Builder) {
				b.AddEvent(agent.Event{
					Type: agent.EventError, Error: errors.New("boom")})
			},
			index: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newTestBuilder(t)
			tc.build(b)

			step := b.Finish().Steps[tc.index]

			assert.Empty(t, step.ModelName)
			assert.Empty(t, step.ReasoningEffort)
			assert.Empty(t, step.ReasoningContent)
			assert.Empty(t, step.ToolCalls)
			assert.Nil(t, step.Metrics)
			assert.Zero(t, step.LLMCallCount)
		})
	}
}

func TestBuilderTerminalStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		event  agent.Event
		status string
		msg    string
	}{
		{
			name:   "refusal",
			event:  agent.Event{Type: agent.EventRefusal},
			status: "refused",
			msg:    "the model refused to continue",
		},
		{
			name:   "error",
			event:  agent.Event{Type: agent.EventError, Error: errors.New("boom")},
			status: "error",
			msg:    "boom",
		},
		{
			name:   "error without cause",
			event:  agent.Event{Type: agent.EventError},
			status: "error",
			msg:    "the agent loop terminated with an error",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newTestBuilder(t)
			b.AddUserStep("go")
			b.AddEvent(agent.Event{Type: agent.EventText, Text: "trying"})
			b.AddEvent(tc.event)

			traj := b.Finish()

			last := traj.Steps[len(traj.Steps)-1]
			assert.Equal(t, SourceSystem, last.Source)
			assert.Equal(t, tc.msg, last.Message)
			assert.Equal(t, tc.status, traj.Extra["status"])
			// The partial agent turn is preserved ahead of the
			// system step.
			assert.Equal(t, "trying", traj.Steps[1].Message)
			assert.Equal(t, SourceAgent, traj.Steps[1].Source)
		})
	}
}

func TestBuilderReasoningAndToolCalls(t *testing.T) {
	b := newTestBuilder(t)
	b.AddEvent(agent.Event{Type: agent.EventReasoning, Reasoning: "think "})
	b.AddEvent(agent.Event{Type: agent.EventReasoning, Reasoning: "harder"})
	b.AddEvent(agent.Event{Type: agent.EventText, Text: "reading"})
	b.AddEvent(agent.Event{
		Type:       agent.EventToolCall,
		ToolCallID: "call-1",
		ToolName:   "read_file",
		ToolArgs:   `{"path":"main.go"}`,
	})
	b.AddEvent(agent.Event{Type: agent.EventUsageUpdate})

	step := b.Finish().Steps[0]

	assert.Equal(t, SourceAgent, step.Source)
	assert.Equal(t, "claude-opus-4-6", step.ModelName)
	assert.Equal(t, "high", step.ReasoningEffort)
	assert.Equal(t, "think harder", step.ReasoningContent)
	assert.Equal(t, "reading", step.Message)
	assert.Equal(t, 1, step.LLMCallCount)
	require.Len(t, step.ToolCalls, 1)
	assert.Equal(t, "call-1", step.ToolCalls[0].ToolCallID)
	assert.Equal(t, "read_file", step.ToolCalls[0].FunctionName)
	assert.Equal(t,
		map[string]any{"path": "main.go"}, step.ToolCalls[0].Arguments)
}

func TestBuilderCountsUsageWithoutAnOpenStep(t *testing.T) {
	first := llmapi.DialogueUsage{TokensSent: 100, TokensReceived: 10, TokensCached: 40}
	// An empty completion: no text, reasoning or tool call before its usage.
	empty := llmapi.DialogueUsage{TokensSent: 250, TokensReceived: 15, TokensCached: 90,
		TokensCacheCreated: 30}
	last := llmapi.DialogueUsage{TokensSent: 400, TokensReceived: 30, TokensCached: 150,
		TokensCacheCreated: 30}
	usage := func(u llmapi.DialogueUsage) agent.Event {
		return agent.Event{Type: agent.EventUsageUpdate, Usage: u}
	}

	tests := []struct {
		name   string
		events []agent.Event
		total  llmapi.DialogueUsage
		// want are the agent steps' messages, metrics and LLM call counts.
		want []Step
	}{
		{
			name: "the next step carries it",
			events: []agent.Event{
				{Type: agent.EventText, Text: "a"}, usage(first),
				usage(empty),
				{Type: agent.EventText, Text: "b"}, usage(last),
			},
			total: last,
			want: []Step{
				{Message: "a", LLMCallCount: 1, Metrics: &Metrics{
					PromptTokens: 100, CompletionTokens: 10, CachedTokens: 40}},
				{Message: "b", LLMCallCount: 2, Metrics: &Metrics{
					PromptTokens: 300, CompletionTokens: 20, CachedTokens: 110,
					Extra: map[string]any{"cache_creation_input_tokens": 30}}},
			},
		},
		{
			name: "a step of its own ends the run",
			events: []agent.Event{
				{Type: agent.EventText, Text: "a"}, usage(first),
				usage(empty),
			},
			total: empty,
			want: []Step{
				{Message: "a", LLMCallCount: 1, Metrics: &Metrics{
					PromptTokens: 100, CompletionTokens: 10, CachedTokens: 40}},
				{LLMCallCount: 1, Metrics: &Metrics{
					PromptTokens: 150, CompletionTokens: 5, CachedTokens: 50,
					Extra: map[string]any{"cache_creation_input_tokens": 30}}},
			},
		},
		{
			name: "a step of its own comes before an error",
			events: []agent.Event{
				{Type: agent.EventText, Text: "a"}, usage(first),
				usage(empty),
				{Type: agent.EventError, Error: errors.New("boom")},
			},
			total: empty,
			want: []Step{
				{Message: "a", LLMCallCount: 1, Metrics: &Metrics{
					PromptTokens: 100, CompletionTokens: 10, CachedTokens: 40}},
				{LLMCallCount: 1, Metrics: &Metrics{
					PromptTokens: 150, CompletionTokens: 5, CachedTokens: 50,
					Extra: map[string]any{"cache_creation_input_tokens": 30}}},
				{Source: SourceSystem, Message: "boom"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newTestBuilder(t)
			for _, ev := range tt.events {
				b.AddEvent(ev)
			}

			traj := b.Finish()

			require.Len(t, traj.Steps, len(tt.want))
			for i, want := range tt.want {
				got := traj.Steps[i]
				if want.Source == "" {
					want.Source = SourceAgent
				}
				assert.Equal(t, want.Source, got.Source, "step %d", i)
				assert.Equal(t, want.Message, got.Message, "step %d", i)
				assert.Equal(t, want.Metrics, got.Metrics, "step %d", i)
				assert.Equal(t, want.LLMCallCount, got.LLMCallCount, "step %d", i)
			}
			assert.Equal(t, tt.total.TokensSent, traj.FinalMetrics.TotalPromptTokens)
			assert.Equal(t, tt.total.TokensReceived, traj.FinalMetrics.TotalCompletionTokens)
			assert.Equal(t, tt.total.TokensCached, traj.FinalMetrics.TotalCachedTokens)
		})
	}
}

func TestBuilderRecoveredErrors(t *testing.T) {
	persist := agent.Event{Type: agent.EventError, Error: errors.New("persist messages: disk full")}
	done := agent.Event{Type: agent.EventDone}
	text := agent.Event{Type: agent.EventText, Text: "working"}

	tests := []struct {
		name      string
		events    []agent.Event
		status    any
		recovered any
	}{
		{
			name:      "an error the run recovered from",
			events:    []agent.Event{text, persist, text, done},
			recovered: []string{"persist messages: disk full"},
		},
		{
			name:   "an error that ended the run",
			events: []agent.Event{text, persist},
			status: "error",
		},
		{
			name: "an error after a recovery",
			events: []agent.Event{
				persist, done,
				{Type: agent.EventError, Error: errors.New("boom")},
			},
			status:    "error",
			recovered: []string{"persist messages: disk full"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newTestBuilder(t)
			for _, ev := range tt.events {
				b.AddEvent(ev)
			}

			traj := b.Finish()

			assert.Equal(t, tt.status, traj.Extra["status"])
			assert.Equal(t, tt.recovered, traj.Extra["recovered_errors"])
			var messages []string
			for _, s := range traj.Steps {
				if s.Source == SourceSystem {
					messages = append(messages, s.Message)
				}
			}
			assert.Contains(t, messages, "persist messages: disk full",
				"every error keeps its system step")
		})
	}
}

func TestBuilderGolden(t *testing.T) {
	b := NewBuilder(BuilderConfig{
		AgentVersion:    "v1.2.3",
		SessionID:       "run-1",
		ModelName:       "claude-opus-4-6",
		ReasoningEffort: "high",
		ToolDefinitions: []llmapi.Tool{{
			Type: "function",
			Function: llmapi.FunctionDefinition{
				Name:        "read_file",
				Description: "Read a file.",
				Parameters:  map[string]any{"type": "object"},
			},
		}},
		Extra: map[string]any{"workspace": "file:///w"},
	})
	b.now = fixedClock()

	b.AddUserStep("read main.go")
	b.AddEvent(agent.Event{Type: agent.EventText, Text: "reading"})
	b.AddEvent(agent.Event{
		Type:       agent.EventToolCall,
		ToolCallID: "call-1",
		ToolName:   "read_file",
		ToolArgs:   `{"path":"main.go"}`,
	})
	b.AddEvent(agent.Event{
		Type: agent.EventUsageUpdate,
		Usage: llmapi.DialogueUsage{
			TokensSent: 160, TokensReceived: 20, TokensCached: 50,
		},
	})
	b.AddEvent(agent.Event{
		Type:       agent.EventToolResult,
		ToolCallID: "call-1",
		ToolName:   "read_file",
		ToolOutput: "package main",
	})
	b.AddEvent(agent.Event{Type: agent.EventText, Text: "all done"})
	b.AddEvent(agent.Event{
		Type: agent.EventUsageUpdate,
		Usage: llmapi.DialogueUsage{
			TokensSent: 400, TokensReceived: 35, TokensCached: 150,
			TokensCacheCreated: 90,
		},
	})

	got, err := json.MarshalIndent(b.Finish(), "", "  ")
	require.NoError(t, err)
	assert.JSONEq(t, goldenTrajectory, string(got))
}

const goldenTrajectory = `{
  "schema_version": "ATIF-v1.7",
  "session_id": "run-1",
  "agent": {
    "name": "rune-agent",
    "version": "v1.2.3",
    "model_name": "claude-opus-4-6",
    "tool_definitions": [
      {
        "type": "function",
        "function": {
          "name": "read_file",
          "description": "Read a file.",
          "parameters": {"type": "object"}
        }
      }
    ]
  },
  "steps": [
    {
      "step_id": 1,
      "timestamp": "2026-08-11T08:52:33Z",
      "source": "user",
      "message": "read main.go"
    },
    {
      "step_id": 2,
      "timestamp": "2026-08-11T08:52:33Z",
      "source": "agent",
      "model_name": "claude-opus-4-6",
      "reasoning_effort": "high",
      "message": "reading",
      "tool_calls": [
        {
          "tool_call_id": "call-1",
          "function_name": "read_file",
          "arguments": {"path": "main.go"}
        }
      ],
      "observation": {
        "results": [
          {"source_call_id": "call-1", "content": "package main"}
        ]
      },
      "metrics": {
        "prompt_tokens": 160,
        "completion_tokens": 20,
        "cached_tokens": 50
      },
      "llm_call_count": 1
    },
    {
      "step_id": 3,
      "timestamp": "2026-08-11T08:52:33Z",
      "source": "agent",
      "model_name": "claude-opus-4-6",
      "reasoning_effort": "high",
      "message": "all done",
      "metrics": {
        "prompt_tokens": 240,
        "completion_tokens": 15,
        "cached_tokens": 100,
        "extra": {"cache_creation_input_tokens": 90}
      },
      "llm_call_count": 1
    }
  ],
  "final_metrics": {
    "total_prompt_tokens": 400,
    "total_completion_tokens": 35,
    "total_cached_tokens": 150,
    "total_steps": 3
  },
  "extra": {"workspace": "file:///w"}
}`
