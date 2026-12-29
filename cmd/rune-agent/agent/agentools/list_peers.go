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
	"fmt"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/agent"
)

// ListPeersToolName names the tool with which a sub-agent finds the agent
// that started it and its peers.
const ListPeersToolName = "list_peers"

// SiblingLister finds the sub-agents that run for the same parent.
type SiblingLister interface {
	// Siblings returns the dialogue of the agent that started the
	// sub-agent id, and the other sub-agents it started whose runs
	// overlap the run of id. It returns "" and no peers when id is no
	// sub-agent it knows.
	Siblings(id string) (parent string, peers []agent.PeerAgent)
}

// NewListPeers creates the list_peers tool, which tells a sub-agent the
// agent that started it and its peers, as siblings knows them.
func NewListPeers(siblings SiblingLister) agent.Tool {
	return &listPeersTool{siblings: siblings}
}

type listPeersTool struct {
	siblings SiblingLister
}

func (t *listPeersTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: ListPeersToolName,
			Description: "List the agent that started you and your peers: the other sub-agents " +
				"it started that run, or ran, while you do. For each peer it gives its ID, the " +
				"description it was given, whether it is running or finished, and its full " +
				"prompt, so you can tell who else works on the task and on what part.\n\n" +
				"Call " + agent.TalkToAgentToolName + " with a peer's or parent's ID to consult a copy " +
				"now. Use " + agent.WaitAgentToolName + " to wait for a peer to finish first. " +
				"Don't wait on your parent: it is waiting for you.",
			Parameters: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
	}
}

func (t *listPeersTool) Summary(string) string { return "" }

func (t *listPeersTool) NeedsDeterministicOrder() bool { return false }

func (t *listPeersTool) Execute(ctx context.Context, _ string) agent.ToolResult {
	parent, peers := t.siblings.Siblings(agent.DialogueIDFromContext(ctx))
	if parent == "" {
		return agent.ToolResult{Content: "You were not started by another agent, so you have no peers."}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You were started by %s.\n\n", parent)
	if len(peers) == 0 {
		fmt.Fprintf(&b, "You have no peers: %s started no other sub-agent that ran while you did.", parent)
		return agent.ToolResult{Content: b.String()}
	}
	fmt.Fprintf(&b, "Your peers, the other sub-agents %s started that ran while you did:\n", parent)
	for _, p := range peers {
		status := "finished"
		if p.Running {
			status = "running"
		}
		fmt.Fprintf(&b, "\n<peer id=%q status=%q>\n<description>%s</description>\n<prompt>\n%s\n</prompt>\n</peer>\n",
			p.DialogueID, status, p.Label, p.Prompt)
	}
	return agent.ToolResult{Content: b.String()}
}
