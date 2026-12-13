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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/llm/turnpolicy"
)

func TestTurnTrackerDigest(t *testing.T) {
	tracker := newTurnTracker(1000, turnpolicy.Default{}, nil)
	tracker.observeTokens(420)
	tracker.recordStep("c1", false)
	tracker.recordStep("c2", true)
	messages := []llmapi.Message{
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{call("c1", "bash"), call("c2", "bash"), call("c3", "read_file")}},
		{Role: llmapi.RoleTool, ToolCallID: "c1", Content: "12345678"},
		{Role: llmapi.RoleTool, ToolCallID: "c2", Content: "1234"},
		{Role: llmapi.RoleTool, ToolCallID: "c3", Content: "1234"},
	}
	got := tracker.digest(messages, "testing")
	assert.Contains(t, got, "Why now: testing.")
	assert.Contains(t, got, "Context: 42% of a 1000-token window.")
	assert.Contains(t, got, "consecutive errors: 1")
	assert.Contains(t, got, "Tool results in the transcript (4 tokens): bash x2, read_file x1.")
	assert.NotContains(t, got, "Hook failures")
}

func TestTurnTrackerStageDefault(t *testing.T) {
	tracker := newTurnTracker(0, turnpolicy.Default{}, nil)
	tracker.activate(mustTurnPolicy(t, "def choose_effort(s):\n    return LOW\n"),
		&dialoguemanager.PolicyRecord{Version: 2, Origin: policyOriginTool})
	assert.Equal(t, 3, tracker.stage(nil, policyOriginUser))
	p, r, ok := tracker.takeStaged()
	require.True(t, ok)
	assert.Nil(t, p)
	assert.Empty(t, r.Source)
	ts := tracker.turnState()
	require.NotNil(t, ts.Policy)
	assert.Equal(t, 3, ts.Policy.Version)
}
