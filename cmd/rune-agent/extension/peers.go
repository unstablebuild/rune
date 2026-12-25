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

package extension

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/cmd/rune-agent/llm/llmarg"
)

// consultTools are the only tools of the copy of an agent that another
// consults. They read past conversations, memories and the web, and
// nothing of the workspace, so that the copy of a dialogue of any
// workspace, whose files may not even be on this host, runs alike.
var consultTools = func() toolpolicy.Policy {
	p, err := toolpolicy.Parse([]string{
		"list_conversations", "search_conversations", "recall_conversation", "web_search",
	}, nil)
	if err != nil {
		panic(err)
	}
	return p
}()

// peerSpawner runs the copies of the agents consulted, and knows the
// sub-agents that consult them.
type peerSpawner interface {
	agent.Spawner
	agentools.SiblingLister
}

// peerHost opens the conversations of the agents of a chat, its own and
// its sub-agents', with copies of the agents of other dialogues, which the
// chat's spawner runs.
type peerHost struct {
	h       *aiEditorHandler
	spawner peerSpawner
}

// peerTargetError returns why the agent of the dialogue from cannot
// consult the agent of the dialogue d, or nil when it can: d must be
// neither archived nor from.
func peerTargetError(d dialoguemanager.DialogueHeader, from string) error {
	switch {
	case baseDialogueID(d.ID) != d.ID:
		return fmt.Errorf("%s is an archived dialogue", d.ID)
	case d.ID == from:
		return fmt.Errorf("%s is your own dialogue", d.ID)
	}
	return nil
}

// Open implements agentools.Peers. It continues the copy of to made for
// a conversation with from, the one last updated, or to itself when it is
// such a copy. A sub-agent naming no stored dialogue is pointed to the
// peers it can consult.
func (p *peerHost) Open(ctx context.Context, from, to string) (agentools.PeerConversation, error) {
	d, err := p.h.dialogueStore.Get(ctx, to)
	if errors.Is(err, storageapi.ErrNotFound) {
		if parent, _ := p.spawner.Siblings(from); parent != "" {
			return nil, fmt.Errorf("there is no dialogue %s; call %s for the IDs of your peers "+
				"and of the agent that started you", to, agentools.ListPeersToolName)
		}
		return nil, fmt.Errorf("there is no dialogue %s", to)
	}
	if err != nil {
		return nil, fmt.Errorf("get dialogue %s: %w", to, err)
	}
	if err := peerTargetError(d.Header(), from); err != nil {
		return nil, err
	}
	c := &peerConversation{spawner: p.spawner, from: from, to: to}
	if d.ForkOf != "" && d.Peer == from {
		c.copyID = d.ID
	} else {
		if c.copyID, err = p.copyFor(ctx, to, from); err != nil {
			return nil, err
		}
		if c.copyID == "" {
			c.system, c.history = agentools.ForkConversation(d.Messages)
		} else if d, err = p.h.dialogueStore.Get(ctx, c.copyID); err != nil {
			return nil, fmt.Errorf("get dialogue %s: %w", c.copyID, err)
		}
	}
	// d is now the copy, or the dialogue the first Send copies.
	c.model = p.model(ctx, d.Model)
	ws, ok := d.Workspace()
	c.omitInstructions = !ok || !ws.Equal(p.h.cwd)
	c.chat, _ = p.h.runningChat(to)
	return c, nil
}

// copyFor returns the copy of the dialogue to made for a conversation
// with from that was updated last, or "" when there is none.
func (p *peerHost) copyFor(ctx context.Context, to, from string) (string, error) {
	it, err := p.h.dialogueStore.List(ctx)
	if err != nil {
		return "", fmt.Errorf("dialogue store list: %w", err)
	}
	all, err := iterator.ToSlice(ctx, it)
	if err != nil {
		return "", fmt.Errorf("dialogue store list collect: %w", err)
	}
	var found dialoguemanager.DialogueHeader
	for _, d := range all {
		if d.ForkOf == to && d.Peer == from && peerTargetError(d, from) == nil &&
			(found.ID == "" || d.UpdatedAt.After(found.UpdatedAt)) {
			found = d
		}
	}
	return found.ID, nil
}

// model returns the model the copy of a dialogue stored with model
// answers with: that model, or the default one once it no longer
// resolves.
func (p *peerHost) model(ctx context.Context, model string) string {
	entry, err := llmarg.Resolve(ctx, p.h.llmSvc, cmp.Or(model, p.h.defaultModel))
	if err != nil {
		return p.h.defaultModel
	}
	return llmarg.Qualify(entry)
}

// peerConversation is a conversation of the agent of the dialogue from
// with a copy of the agent of the dialogue to.
type peerConversation struct {
	spawner  peerSpawner
	from, to string
	model    string
	// omitInstructions keeps this workspace's project instructions from
	// the copy of a dialogue of another.
	omitInstructions bool
	// copyID is the copy's dialogue, once known.
	copyID string
	// system and history seed the copy the first Send makes.
	system  string
	history []llmapi.Message
	// chat is the session of to, when it ran as the conversation opened.
	chat *chatSession
}

// Send implements agentools.PeerConversation. The copy runs as a turn of
// the caller, whose cancellation ends it and whose chat shows its prompts.
func (c *peerConversation) Send(ctx context.Context, text string) (iterator.Iterator[agent.Event], error) {
	req := agent.RunRequest{
		Label:                   c.from,
		Model:                   c.model,
		Message:                 agentools.PeerMessage(c.from, text),
		DisplayMessage:          text,
		Sender:                  agent.PeerSender(c.from),
		Tools:                   consultTools,
		OmitProjectInstructions: c.omitInstructions,
		Cleanup:                 "keep",
	}
	if c.copyID == "" {
		req.SystemPrompt, req.InitialMessages = c.system, c.history
		req.ForkOf, req.Peer = c.to, c.from
	} else {
		req.DialogueID = c.copyID
	}
	handle, err := c.spawner.Run(ctx, req)
	if err != nil {
		return nil, err
	}
	c.copyID = handle.DialogueID
	return handle.Events, nil
}

// Copy implements agentools.PeerConversation.
func (c *peerConversation) Copy() string {
	return c.copyID
}

// Show implements agentools.PeerConversation in the views of the chat of
// to, and in its log for the views that open later. It does not block.
func (c *peerConversation) Show(_ context.Context, cev agent.ChildEvent) {
	if c.chat == nil {
		return
	}
	var msg dialoguetui.MessageEvent
	switch cev.Event.Type {
	case agent.EventToolCall, agent.EventToolResult:
		msg = childToolMessage(cev.ParentToolCallID, cev.Event)
		msg.Detached = cev.ParentToolCallID == "" && cev.Event.Type == agent.EventToolCall
	case agent.EventToolsDropped:
		msg = dialoguetui.MessageEvent{
			Type:               dialoguetui.MessageEventToolsDropped,
			DroppedToolCallIDs: cev.Event.DroppedToolCallIDs,
		}
	case agent.EventDone:
		msg = childResultMessage(cev)
	default:
		return
	}
	c.chat.publish(messageEvent(msg))
}

// Close implements agentools.PeerConversation.
func (c *peerConversation) Close() {}
