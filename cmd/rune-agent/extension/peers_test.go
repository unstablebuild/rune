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
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
)

const (
	peerFromID = "quiet-owl"
	peerToID   = "rolling-fox"
)

// peerTestTools are the tools of the agents of a peer test's chats: some
// that only consult, and some that the copies they consult must not get.
var peerTestTools = []agent.Tool{
	stubTool{name: "read_file"}, stubTool{name: "bash"},
	stubTool{name: "list_conversations"}, stubTool{name: "web_search"},
}

// newPeerTestHandler returns a handler whose chats svc answers, in a
// workspace of its own.
func newPeerTestHandler(t *testing.T, svc llmapi.Service) *aiEditorHandler {
	t.Helper()
	h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
	h.cwd = dirURI("/workspace")
	h.baseTools = peerTestTools
	return h
}

// newTestPeerHost returns the peer host of the chat chatID, whose
// spawner runs the copies with peerTestTools and the project
// instructions "Follow AGENTS.md.".
func newTestPeerHost(t *testing.T, h *aiEditorHandler, chatID string) *peerHost {
	t.Helper()
	spawner := agent.NewGoroutineSpawner(
		h.dialogueStore,
		func(model string) (llmapi.Service, llmapi.ModelEntry, error) {
			return h.modelService(h.ctx, model)
		},
		h.agentsConfig, h.skillRegistry, agent.NoMemory(), "Follow AGENTS.md.",
		chatID, "default", h.cwd, allowPrompter{},
	)
	spawner.SetRegistry(agent.NewRegistry(peerTestTools...))
	return &peerHost{h: h, spawner: spawner}
}

// seedChat stores the chat id of the handler's workspace, whose agent
// runs with the system prompt system.
func seedChat(t *testing.T, h *aiEditorHandler, id, system string) {
	t.Helper()
	require.NoError(t, h.dialogueStore.Create(t.Context(), dialoguemanager.Dialogue{
		ID: id, WorkspaceURI: h.cwd.String(),
		Messages: []llmapi.Message{{Role: llmapi.RoleSystem, Content: system}},
	}))
}

// fakeSiblingSpawner is a peerSpawner whose sub-agents have the parent
// parent, and that runs nothing.
type fakeSiblingSpawner struct {
	nopSpawner
	parent string
}

func (s fakeSiblingSpawner) Siblings(string) (string, []agent.PeerAgent) { return s.parent, nil }

func TestPeerTargetError(t *testing.T) {
	cwd := dirURI("/work")
	tests := []struct {
		name    string
		d       dialoguemanager.DialogueHeader
		wantErr string
	}{
		{name: "a chat of the workspace", d: dialoguemanager.DialogueHeader{ID: peerToID, WorkspaceURI: cwd.String()}},
		{name: "a chat of another workspace", d: dialoguemanager.DialogueHeader{
			ID: peerToID, WorkspaceURI: dirURI("/elsewhere").String(),
		}},
		{name: "no workspace", d: dialoguemanager.DialogueHeader{ID: peerToID}},
		{name: "a sub-agent", d: dialoguemanager.DialogueHeader{ID: "sub-agent-x", SubAgent: true}},
		{name: "a copy", d: dialoguemanager.DialogueHeader{ID: peerToID + "-fork", ForkOf: peerToID}},
		{
			name:    "archived",
			d:       dialoguemanager.DialogueHeader{ID: peerToID + "-archived-2", WorkspaceURI: cwd.String()},
			wantErr: "is an archived dialogue",
		},
		{
			name:    "itself",
			d:       dialoguemanager.DialogueHeader{ID: peerFromID, WorkspaceURI: cwd.String()},
			wantErr: "quiet-owl is your own dialogue",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := peerTargetError(tt.d, peerFromID)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestPeerHostOpen(t *testing.T) {
	h := newPeerTestHandler(t, llmtest.New(sessionTestModels))
	seedChat(t, h, peerFromID, "owl")
	seedChat(t, h, peerToID, "fox")
	for _, d := range []dialoguemanager.Dialogue{
		{ID: "sub-agent-default-1", WorkspaceURI: h.cwd.String(), SubAgent: true},
		{ID: "far-chat", WorkspaceURI: dirURI("/elsewhere").String()},
		{ID: peerToID + "-archived", WorkspaceURI: h.cwd.String()},
	} {
		require.NoError(t, h.dialogueStore.Create(t.Context(), d))
	}
	tests := []struct {
		name string
		to   string
		// parent is the agent that started the caller, when it is a
		// sub-agent.
		parent  string
		wantErr string
	}{
		{name: "a chat", to: peerToID},
		{name: "a chat of another workspace", to: "far-chat"},
		{name: "a sub-agent", to: "sub-agent-default-1"},
		{name: "itself", to: peerFromID, wantErr: "quiet-owl is your own dialogue"},
		{name: "archived", to: peerToID + "-archived", wantErr: "rolling-fox-archived is an archived dialogue"},
		{name: "unknown", to: "no-such-chat", wantErr: "there is no dialogue no-such-chat"},
		{
			name: "unknown to a sub-agent", to: "no-such-chat", parent: "some-chat",
			wantErr: "there is no dialogue no-such-chat; call list_peers for the IDs of your peers " +
				"and of the agent that started you",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &peerHost{h: h, spawner: fakeSiblingSpawner{parent: tt.parent}}
			conv, err := p.Open(t.Context(), peerFromID, tt.to)
			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			conv.Close()
			_, running := h.runningChat(tt.to)
			assert.False(t, running, "the dialogue consulted does not start")
		})
	}
}

func TestPeerHostOpenResumes(t *testing.T) {
	now := time.Now()
	copyOf := func(id, forkOf, peer string, age time.Duration) dialoguemanager.Dialogue {
		return dialoguemanager.Dialogue{ID: id, ForkOf: forkOf, Peer: peer, UpdatedAt: now.Add(-age)}
	}
	tests := []struct {
		name     string
		existing []dialoguemanager.Dialogue
		to       string
		// want is the copy the conversation continues, or "" when the
		// first Send makes one.
		want string
	}{
		{name: "no copy yet", to: peerToID},
		{
			name:     "a copy made for the caller",
			existing: []dialoguemanager.Dialogue{copyOf(peerToID+"-fork", peerToID, peerFromID, 0)},
			to:       peerToID,
			want:     peerToID + "-fork",
		},
		{
			name: "the copy made for the caller updated last",
			existing: []dialoguemanager.Dialogue{
				copyOf(peerToID+"-fork", peerToID, peerFromID, time.Hour),
				copyOf(peerToID+"-fork-2", peerToID, peerFromID, time.Minute),
				copyOf(peerToID+"-fork-3", peerToID, "other-chat", 0),
			},
			to:   peerToID,
			want: peerToID + "-fork-2",
		},
		{
			name:     "a copy made for another caller",
			existing: []dialoguemanager.Dialogue{copyOf(peerToID+"-fork", peerToID, "other-chat", 0)},
			to:       peerToID,
		},
		{
			name:     "an archive of a copy made for the caller",
			existing: []dialoguemanager.Dialogue{copyOf(peerToID+"-fork-archived", peerToID, peerFromID, 0)},
			to:       peerToID,
		},
		{
			name:     "naming a copy made for the caller",
			existing: []dialoguemanager.Dialogue{copyOf(peerToID+"-fork", peerToID, peerFromID, 0)},
			to:       peerToID + "-fork",
			want:     peerToID + "-fork",
		},
		{
			name:     "naming a copy made for another caller",
			existing: []dialoguemanager.Dialogue{copyOf(peerToID+"-fork", peerToID, "other-chat", 0)},
			to:       peerToID + "-fork",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newPeerTestHandler(t, llmtest.New(sessionTestModels))
			seedChat(t, h, peerToID, "fox")
			for _, d := range tt.existing {
				require.NoError(t, h.dialogueStore.Create(t.Context(), d))
			}
			conv, err := newTestPeerHost(t, h, peerFromID).Open(t.Context(), peerFromID, tt.to)
			require.NoError(t, err)
			defer conv.Close()
			assert.Equal(t, tt.want, conv.Copy())
		})
	}
}

// drainTurn returns the text of the turn events yields.
func drainTurn(t *testing.T, events iterator.Iterator[agent.Event]) string {
	t.Helper()
	defer events.Close() //nolint:errcheck
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var text strings.Builder
	for {
		ev, ok := events.Next(ctx)
		if !ok {
			break
		}
		if ev.Type == agent.EventText {
			text.WriteString(ev.Text)
		}
	}
	require.NoError(t, events.Err())
	return text.String()
}

// modelText returns the text the model reads of m.
func modelText(m llmapi.Message) string {
	var b strings.Builder
	b.WriteString(m.Content)
	for _, part := range m.MultiContent {
		b.WriteString(part.Text)
	}
	return b.String()
}

// requestTools returns the names of the tools of a request.
func requestTools(req llmapi.Request) []string {
	var names []string
	for _, tool := range req.Tools {
		names = append(names, tool.Function.Name)
	}
	return names
}

func TestPeerConversationAnswersInACopy(t *testing.T) {
	tests := []struct {
		name string
		// workspace is the workspace of the chat consulted.
		workspace string
		// model is the model the chat consulted was stored with.
		model            string
		wantModel        string
		wantInstructions bool
	}{
		{name: "a chat of the workspace", workspace: "/workspace", wantModel: "test-model", wantInstructions: true},
		{name: "a chat of another workspace", workspace: "/elsewhere", wantModel: "test-model"},
		{name: "a chat on another model", workspace: "/workspace", model: "other-model", wantModel: "other-model",
			wantInstructions: true},
		{name: "a chat on a model that is gone", workspace: "/workspace", model: "gone-model",
			wantModel: "test-model", wantInstructions: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			models := append(slices.Clone(sessionTestModels), llmapi.ModelEntry{Provider: "test", Name: "other-model"})
			svc := llmtest.New(models,
				llmtest.Response{Chunks: []string{"How about owl?"}},
				llmtest.Response{Chunks: []string{"Glad we agree."}},
				llmtest.Response{Chunks: []string{"Still owl."}},
			)
			h := newPeerTestHandler(t, svc)
			history := []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "fox"},
				{Role: llmapi.RoleUser, Content: "We need a name for X."},
				{Role: llmapi.RoleAssistant, Content: "Noted."},
			}
			require.NoError(t, h.dialogueStore.Create(t.Context(), dialoguemanager.Dialogue{
				ID: peerToID, WorkspaceURI: dirURI(tt.workspace).String(), Model: tt.model, Messages: history,
			}))
			p := newTestPeerHost(t, h, peerFromID)
			conv, err := p.Open(t.Context(), peerFromID, peerToID)
			require.NoError(t, err)
			assert.Empty(t, conv.Copy())

			events, err := conv.Send(t.Context(), "Pick a name.")
			require.NoError(t, err)
			assert.Equal(t, "How about owl?", drainTurn(t, events))
			copyID := conv.Copy()
			assert.Equal(t, peerToID+"-fork", copyID)
			events, err = conv.Send(t.Context(), "Owl it is.")
			require.NoError(t, err)
			assert.Equal(t, "Glad we agree.", drainTurn(t, events))
			assert.Equal(t, copyID, conv.Copy(), "the copy carries the whole conversation")
			conv.Close()

			again, err := p.Open(t.Context(), peerFromID, peerToID)
			require.NoError(t, err)
			assert.Equal(t, copyID, again.Copy(), "a later conversation continues the copy")
			events, err = again.Send(t.Context(), "Still owl?")
			require.NoError(t, err)
			assert.Equal(t, "Still owl.", drainTurn(t, events))
			again.Close()

			_, running := h.runningChat(peerToID)
			assert.False(t, running, "the chat consulted does not start")
			stored, err := h.dialogueStore.Get(t.Context(), peerToID)
			require.NoError(t, err)
			assert.Equal(t, history, stored.Messages, "the chat's history does not change")

			requests := svc.Requests()
			require.Len(t, requests, 3)
			for _, req := range requests {
				assert.Equal(t, tt.wantModel, req.Model.Name)
				assert.Equal(t, []string{"list_conversations", "web_search"}, requestTools(req.Request),
					"the copy only consults")
			}
			first := requests[0].Request.Messages
			var known []llmapi.Message
			for i, m := range first[:len(first)-1] {
				if i == 0 || m.Role != llmapi.RoleSystem {
					known = append(known, m)
				}
			}
			assert.Equal(t, history, known, "the copy knows the chat's conversation")
			asked := first[len(first)-1]
			assert.Equal(t, "agent:quiet-owl", asked.Name)
			assert.Contains(t, modelText(asked), agentools.PeerMessage(peerFromID, "Pick a name."))
			if tt.wantInstructions {
				assert.Contains(t, modelText(asked), "Follow AGENTS.md.")
			} else {
				assert.NotContains(t, modelText(asked), "Follow AGENTS.md.",
					"a chat of another workspace does not get this one's instructions")
			}

			copied, err := h.dialogueStore.Get(t.Context(), copyID)
			require.NoError(t, err)
			assert.False(t, copied.SubAgent, "a copy of a chat is a chat")
			assert.Equal(t, peerToID, copied.ForkOf)
			assert.Equal(t, peerFromID, copied.Peer)
			assert.Equal(t, dirURI(tt.workspace).String(), copied.WorkspaceURI)
			var got []string
			for _, m := range copied.Messages[len(history):] {
				got = append(got, string(m.Role)+" "+m.Name+": "+m.Content)
			}
			assert.Equal(t, []string{
				"user agent:quiet-owl: Pick a name.",
				"assistant : How about owl?",
				"user agent:quiet-owl: Owl it is.",
				"assistant : Glad we agree.",
				"user agent:quiet-owl: Still owl?",
				"assistant : Still owl.",
			}, got)
		})
	}
}

func TestPeerConversationShowsRowInRunningChat(t *testing.T) {
	const width, height = 80, 20
	tests := []struct {
		name string
		// open opens the chat consulted in a tab first.
		open bool
	}{
		{name: "a running chat shows it", open: true},
		{name: "a chat not running does not start"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newPeerTestHandler(t, llmtest.New(sessionTestModels))
			seedChat(t, h, peerToID, "fox")
			var c *chat
			if tt.open {
				c = openChat(t, h, peerToID, width, height)
			}
			conv, err := newTestPeerHost(t, h, peerFromID).Open(t.Context(), peerFromID, peerToID)
			require.NoError(t, err)
			defer conv.Close()

			conv.Show(t.Context(), agent.ChildEvent{Event: agent.Event{
				Type: agent.EventToolCall, ToolCallID: "call-1:peer", ToolName: agent.TalkToAgentToolName,
				ToolSummary: "Conversation with quiet-owl",
			}})
			conv.Show(t.Context(), agent.ChildEvent{ParentToolCallID: "call-1:peer", Event: agent.Event{
				Type: agent.EventToolCall, ToolCallID: "call-1:peer:turn:1", ToolName: peerToID, ToolSummary: "replying",
			}})
			s, running := h.runningChat(peerToID)
			if !tt.open {
				assert.False(t, running, "showing the conversation does not start the chat")
				return
			}
			require.True(t, running)
			awaitScreen(t, c, width, height, "talk_to_agent Conversation with quiet-owl", "rolling-fox replying")
			later := openChat(t, h, peerToID, width, height)
			awaitScreen(t, later, width, height, "talk_to_agent Conversation with quiet-owl", "rolling-fox replying")

			events, _ := s.log.snapshot()
			var detached []string
			for _, ev := range events {
				if ev.Message != nil && ev.Message.Detached {
					detached = append(detached, ev.Message.ToolCallID)
				}
			}
			assert.Equal(t, []string{"call-1:peer"}, detached, "the chat's turns do not end the conversation's row")
		})
	}
}
