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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/agent"
)

// fakePolicyHost records what the policy tools ask of the agent loop.
type fakePolicyHost struct {
	pins    []string
	marks   []string
	sources []string
	err     error
	version int
	source  string
}

func (h *fakePolicyHost) Pin(id string) error {
	h.pins = append(h.pins, id)
	return h.err
}

func (h *fakePolicyHost) Mark(note string) error {
	h.marks = append(h.marks, note)
	return h.err
}

func (h *fakePolicyHost) Propose(source string) (int, []string, error) {
	h.sources = append(h.sources, source)
	if h.err != nil {
		return 0, nil, h.err
	}
	return h.version + 1, []string{"should_compact"}, nil
}

func (h *fakePolicyHost) Show() (int, string) { return h.version, h.source }

func TestPin(t *testing.T) {
	conv := []llmapi.Message{
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{
			{ID: "c1", Function: llmapi.FunctionCall{Name: "read_file"}},
			{ID: "c2", Function: llmapi.FunctionCall{Name: "bash"}},
		}},
		{Role: llmapi.RoleTool, ToolCallID: "c1", Content: "spec"},
		{Role: llmapi.RoleTool, ToolCallID: "c2", Content: "FAIL"},
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{{ID: "c3", Function: llmapi.FunctionCall{Name: "pin"}}}},
	}
	for _, tc := range []struct {
		name     string
		args     string
		conv     []llmapi.Message
		hostErr  error
		want     string
		wantPins []string
		isError  bool
	}{
		{"an id", `{"id":"c1"}`, conv, nil, "Pinned c1 (read_file).", []string{"c1"}, false},
		{"the latest result by default", `{"id":null}`, conv, nil, "Pinned c2 (bash).", []string{"c2"}, false},
		{"an unknown id", `{"id":"c9"}`, conv, nil, `error: no tool call with id "c9"`, nil, true},
		{"no result to pin", `{"id":null}`, conv[:1], nil, "error: there is no tool result to pin", nil, true},
		{"the host refuses", `{"id":"c1"}`, conv, errors.New("full"), "error: full", []string{"c1"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &fakePolicyHost{err: tc.hostErr}
			ctx := agent.WithConversation(agent.WithPolicyHost(t.Context(), host), tc.conv)
			r := newPin().Execute(ctx, tc.args)
			assert.Equal(t, tc.isError, r.IsError)
			assert.Equal(t, tc.want, r.Content)
			assert.Equal(t, tc.wantPins, host.pins)
		})
	}

	r := newPin().Execute(agent.WithConversation(t.Context(), conv), `{"id":"c1"}`)
	assert.True(t, r.IsError)
	assert.Contains(t, r.Content, "not available")
}
