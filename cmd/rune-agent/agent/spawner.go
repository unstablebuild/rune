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

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
)

// Spawner abstracts the ability to run sub-agents.
type Spawner interface {
	Run(ctx context.Context, req RunRequest) (RunHandle, error)
}

// RunRequest is a request to run a sub-agent.
type RunRequest struct {
	Message string
	// DisplayMessage is persisted and shown in transcripts when it differs
	// from the model-facing Message.
	DisplayMessage string
	// Attachments are ordered content parts appended after Message.
	Attachments []llmapi.ContentPart
	// AdditionalContext is prepended only to the provider request.
	AdditionalContext string
	Label             string
	AgentID           string
	// Skill, when set, names the agent skill the sub-agent runs, which
	// gives it the skill's body as system prompt and the skill's tool
	// policy. Unlike an AgentID, it never names an agent definition, so
	// that one sharing the skill's name cannot run without the skill's
	// restrictions. AgentID is then ignored.
	Skill string
	Model string
	// Effort, when set, is the reasoning effort the sub-agent runs at, as
	// if chosen for it (see Agent.SetEffort), whatever its model or its
	// caller's.
	Effort llmapi.ReasoningEffort
	// Tools restricts the tools of the sub-agent. It is combined with the
	// restrictions of the caller, which the context of Run carries (see
	// WithToolPolicy), so a sub-agent never gets more than its parent.
	Tools        toolpolicy.Policy
	SystemPrompt string // if non-empty, overrides the agent definition's prompt
	Cleanup      string // "delete" or "keep"

	// InitialMessages, when non-empty, are prepended to the child
	// dialogue (after the child agent's own system prompt) before the
	// current Message is appended. This is used to seed a sub-agent with
	// a snapshot of the parent dialogue so it can act on existing
	// conversation context (see skills.Skill.ContextSharing).
	InitialMessages []llmapi.Message

	// DialogueID, when set, runs the turn on that existing child
	// dialogue instead of a new one, which continues its conversation.
	// InitialMessages and ForkOf are then ignored.
	DialogueID string
	// ForkOf, when set, makes the child dialogue a copy of the dialogue
	// it names, seeded with InitialMessages: it is named after it and Peer
	// (see dialoguemanager.NextPeerCopyID), or after it alone without a
	// Peer (see dialoguemanager.NextForkID), keeps its agent, workspace, sub-agent
	// flag, approved plan and turn state, and records ForkOf and Peer. An
	// original not stored yet, as a live agent's before its first tool
	// calls end, is taken to be of the spawner's workspace and agent, and a
	// sub-agent's unless it is the spawner's chat. A copy is not one of the
	// caller's sub-agents, so it has no peers and is no one's peer (see
	// GoroutineSpawner.Siblings).
	ForkOf string
	// Peer names the dialogue on the other side of the conversation the
	// copy ForkOf makes is for.
	Peer string
	// AutoCompactRatio is the context usage at which the default turn
	// policy compacts the child dialogue; 0 uses the default ratio.
	AutoCompactRatio float64
	// OmitProjectInstructions keeps the project instructions of the
	// spawner's workspace from the sub-agent, as from the copy of a
	// dialogue of another workspace.
	OmitProjectInstructions bool
	// ExtraTools are tools only this sub-agent has, on top of those its
	// tool policy allows.
	ExtraTools []Tool
	// Sender, when set, marks Message as written by someone other than
	// the caller (see WithSender).
	Sender string
	// ToolCallResults follow Message as tool calls the sub-agent made and
	// their results (see WithToolCallResults).
	ToolCallResults []ToolCallResult
	// Documents name documents of the dialogue GrantFrom that the
	// sub-agent gets copies of, under IDs of its own, before it runs, as
	// Message then says. It gets no other document of that dialogue. A
	// private document is refused, which fails the run.
	Documents []string
	GrantFrom string
}

// TalkToAgentToolName names the tool with which an agent talks with a copy
// of the agent of another dialogue, or with a new agent of another model.
const TalkToAgentToolName = "talk_to_agent"

// WaitAgentToolName names the tool that consults a dialogue after its current turn.
const WaitAgentToolName = "wait_agent"

// PeerAgent is a sub-agent that runs beside another for the same parent.
type PeerAgent struct {
	DialogueID string
	// Label is the description its parent gave it.
	Label string
	// Prompt is the message it started with.
	Prompt  string
	Running bool
}

// RunHandle is the result of a Run call.
type RunHandle struct {
	SessionKey string
	DialogueID string
	Label      string
	Events     iterator.Iterator[Event]
}

// AgentSummary describes an agent for listing purposes.
//
//nolint:revive // Preserved imported API name for compatibility and clarity.
type AgentSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ChildEvent wraps an agent Event with the parent tool call ID
// that spawned the sub-agent, so the TUI can nest it.
type ChildEvent struct {
	ParentToolCallID string
	Event            Event
}
