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
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
)

// fakePeerConversation answers each message with the next of turns, or
// fails with sendErr, and records what its chat is shown. With an id, it
// is an invited agent's.
type fakePeerConversation struct {
	turns       [][]agent.Event
	sendErr     error
	id          string
	consultOnly bool
	sent        []string
	shown       []agent.ChildEvent
	closed      bool
}

func (c *fakePeerConversation) Send(_ context.Context, text string) (iterator.Iterator[agent.Event], error) {
	c.sent = append(c.sent, text)
	if c.sendErr != nil {
		return nil, c.sendErr
	}
	i := min(len(c.sent), len(c.turns)) - 1
	return newMockEventIterator(c.turns[i]...), nil
}

func (c *fakePeerConversation) Dialogue() string {
	if c.id != "" {
		return c.id
	}
	if len(c.sent) == 0 || c.sendErr != nil {
		return ""
	}
	return "sub-agent-copy"
}

func (c *fakePeerConversation) ConsultOnly() bool { return c.consultOnly }

func (c *fakePeerConversation) Show(_ context.Context, ev agent.ChildEvent) {
	c.shown = append(c.shown, ev)
}

func (c *fakePeerConversation) Close() { c.closed = true }

type fakePeers struct {
	conv            *fakePeerConversation
	err             error
	from, to, model string
}

func (p *fakePeers) Open(_ context.Context, from, to string) (PeerConversation, error) {
	p.from, p.to = from, to
	if p.err != nil {
		return nil, p.err
	}
	return p.conv, nil
}

func (p *fakePeers) Invite(_ context.Context, from, model string) (PeerConversation, error) {
	p.from, p.model = from, model
	if p.err != nil {
		return nil, p.err
	}
	return p.conv, nil
}

// forkTurn scripts a turn of the agent's copy: a message, or a call of
// end_conversation with end as arguments.
type forkTurn struct {
	text string
	end  string
}

type fakeForkSpawner struct {
	turns []forkTurn
	reqs  []agent.RunRequest
}

func (s *fakeForkSpawner) Run(ctx context.Context, req agent.RunRequest) (agent.RunHandle, error) {
	s.reqs = append(s.reqs, req)
	turn := s.turns[min(len(s.reqs), len(s.turns))-1]
	events := []agent.Event{{Type: agent.EventInferenceStart}}
	if turn.end != "" {
		var end agent.Tool
		for _, tool := range req.ExtraTools {
			if tool.Definition().Function.Name == endConversationToolName {
				end = tool
			}
		}
		if end == nil {
			return agent.RunHandle{}, errors.New("no end_conversation tool")
		}
		res := end.Execute(ctx, turn.end)
		events = append(events,
			agent.Event{Type: agent.EventToolCall, ToolCallID: "end-1", ToolName: endConversationToolName},
			agent.Event{Type: agent.EventToolResult, ToolCallID: "end-1", ToolName: endConversationToolName,
				ToolOutput: res.Content})
	} else {
		events = append(events, agent.Event{Type: agent.EventText, Text: turn.text})
	}
	events = append(events, agent.Event{Type: agent.EventDone, FinishReason: llmapi.FinishReasonStop})
	return agent.RunHandle{DialogueID: "sub-agent-fork", Events: newMockEventIterator(events...)}, nil
}

func peerReply(text string) []agent.Event {
	return []agent.Event{
		{Type: agent.EventInferenceStart},
		{Type: agent.EventText, Text: text},
		{Type: agent.EventDone, FinishReason: llmapi.FinishReasonStop},
	}
}

func talkContext(ctx context.Context) context.Context {
	ctx = agent.WithParentToolCallID(ctx, "call-1")
	ctx = agent.WithDialogueID(ctx, "quiet-owl")
	ctx = agent.WithCurrentModel(ctx, llmapi.ModelEntry{Provider: "acme", Name: "m1"})
	return agent.WithConversation(ctx, []llmapi.Message{
		{Role: llmapi.RoleSystem, Content: "sys"},
		{Role: llmapi.RoleUser, Content: "talk to @rolling-fox"},
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{{ID: "call-1",
			Function: llmapi.FunctionCall{Name: agent.TalkToAgentToolName}}}},
	})
}

func TestTalkToAgent(t *testing.T) {
	const args = `{"conversation":"rolling-fox","message":"hello"}`
	tests := []struct {
		name      string
		ctx       func() context.Context
		openErr   error
		peer      *fakePeerConversation
		fork      []forkTurn
		wantErr   bool
		want      []string
		wantPeer  []string
		wantSent  []string
		wantForks int
	}{
		{
			name: "ends with the summary",
			peer: &fakePeerConversation{turns: [][]agent.Event{peerReply("r1")}},
			fork: []forkTurn{{end: `{"summary":"agreed on owl"}`}},
			want: []string{
				"Conversation with rolling-fox ended after 1 rounds.\n\nagreed on owl\n\n" +
					"It was carried by your copy, in dialogue sub-agent-fork, " +
					"and a copy of rolling-fox, in dialogue sub-agent-copy.",
			},
			wantPeer: []string{
				"Conversation with quiet-owl ended after 1 rounds.\n\nagreed on owl\n\n" +
					"It was carried by a copy of this chat, in dialogue sub-agent-copy, " +
					"and a copy of quiet-owl, in dialogue sub-agent-fork.",
			},
			wantSent:  []string{"hello"},
			wantForks: 1,
		},
		{
			name: "a copy named directly",
			peer: &fakePeerConversation{id: "rolling-fox", turns: [][]agent.Event{peerReply("r1")}},
			fork: []forkTurn{{end: `{"summary":"agreed"}`}},
			want: []string{
				"It was carried by your copy, in dialogue sub-agent-fork, " +
					"and rolling-fox, in its own dialogue.",
			},
			wantPeer: []string{
				"It was carried by this chat, and a copy of quiet-owl, in dialogue sub-agent-fork.",
			},
			wantSent:  []string{"hello"},
			wantForks: 1,
		},
		{
			name:      "continues until the copy ends it",
			peer:      &fakePeerConversation{turns: [][]agent.Event{peerReply("r1"), peerReply("r2")}},
			fork:      []forkTurn{{text: "m2"}, {end: `{"summary":"done"}`}},
			want:      []string{"ended after 2 rounds.", "done"},
			wantPeer:  []string{"ended after 2 rounds.", "done"},
			wantSent:  []string{"hello", "m2"},
			wantForks: 2,
		},
		{
			name:      "stops at the round cap",
			peer:      &fakePeerConversation{turns: [][]agent.Event{peerReply("again")}},
			fork:      []forkTurn{{text: "more"}},
			wantErr:   true,
			want:      []string{"did not end after 10 rounds", "Its last reply:\n\nagain"},
			wantPeer:  []string{"The conversation with quiet-owl failed: it did not end after 10 rounds."},
			wantForks: maxConversationRounds,
		},
		{
			name:     "a peer error ends it",
			peer:     &fakePeerConversation{sendErr: errors.New("rolling-fox closed")},
			wantErr:  true,
			want:     []string{"The conversation with rolling-fox failed: rolling-fox closed."},
			wantPeer: []string{"The conversation with quiet-owl failed: rolling-fox closed."},
			wantSent: []string{"hello"},
		},
		{
			name: "an error of the peer's turn ends it",
			peer: &fakePeerConversation{turns: [][]agent.Event{{
				{Type: agent.EventInferenceStart},
				{Type: agent.EventText, Text: "partial"},
				{Type: agent.EventError, Error: errors.New("rate limited")},
			}}},
			wantErr:  true,
			want:     []string{"failed: rate limited.", "Its last reply:\n\npartial"},
			wantSent: []string{"hello"},
		},
		{
			name:     "an empty reply ends it",
			peer:     &fakePeerConversation{turns: [][]agent.Event{peerReply("")}},
			wantErr:  true,
			want:     []string{"without a reply"},
			wantSent: []string{"hello"},
		},
		{
			name:      "the copy must end it or answer",
			peer:      &fakePeerConversation{turns: [][]agent.Event{peerReply("r1")}},
			fork:      []forkTurn{{text: " "}},
			wantErr:   true,
			want:      []string{"without a message or end_conversation"},
			wantSent:  []string{"hello"},
			wantForks: 1,
		},
		{
			name:    "an open error ends it",
			openErr: errors.New("rolling-fox is this chat"),
			wantErr: true,
			want:    []string{"error: rolling-fox is this chat"},
		},
		{
			name: "cancellation ends both chats' rows",
			ctx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
			peer:     &fakePeerConversation{turns: [][]agent.Event{peerReply("r1")}},
			wantErr:  true,
			want:     []string{"the conversation was cancelled"},
			wantPeer: []string{"the conversation was cancelled"},
			wantSent: []string{"hello"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.ctx != nil {
				ctx = tt.ctx()
			}
			peers := &fakePeers{conv: tt.peer, err: tt.openErr}
			spawner := &fakeForkSpawner{turns: tt.fork}
			childEvents := make(chan agent.ChildEvent, 1024)
			tool := NewTalkToAgent(spawner, childEvents, peers)

			res := tool.Execute(talkContext(ctx), args)

			assert.Equal(t, tt.wantErr, res.IsError, res.Content)
			for _, w := range tt.want {
				assert.Contains(t, res.Content, w)
			}
			assert.Equal(t, "quiet-owl", peers.from)
			assert.Equal(t, "rolling-fox", peers.to)
			assert.Empty(t, peers.model)
			assert.Len(t, spawner.reqs, tt.wantForks)
			if tt.peer == nil {
				return
			}
			assert.True(t, tt.peer.closed)
			if tt.wantSent != nil {
				assert.Equal(t, tt.wantSent, tt.peer.sent)
			}
			require.NotEmpty(t, tt.peer.shown)
			first, last := tt.peer.shown[0], tt.peer.shown[len(tt.peer.shown)-1]
			assert.Equal(t, agent.ChildEvent{Event: agent.Event{
				Type:          agent.EventToolCall,
				ToolCallID:    "call-1:peer",
				ToolName:      agent.TalkToAgentToolName,
				ToolArgs:      `{"conversation":"quiet-owl","message":"hello"}`,
				ToolSummary:   "Conversation with quiet-owl",
				ToolStartTime: first.Event.ToolStartTime,
			}}, first, "the peer's chat shows a row of its own")
			assert.Equal(t, agent.EventToolResult, last.Event.Type, "the peer's row is completed")
			assert.Equal(t, "call-1:peer", last.Event.ToolCallID)
			assert.Empty(t, last.ParentToolCallID)
			assert.Equal(t, tt.wantErr, last.Event.IsError)
			for _, w := range tt.wantPeer {
				assert.Contains(t, last.Event.ToolOutput, w)
			}
		})
	}
}

func TestTalkToAgentForkRequests(t *testing.T) {
	peer := &fakePeerConversation{turns: [][]agent.Event{peerReply("r1"), peerReply("r2")}}
	spawner := &fakeForkSpawner{turns: []forkTurn{{text: "m2"}, {end: `{"summary":"done"}`}}}
	tool := NewTalkToAgent(spawner, make(chan agent.ChildEvent, 64), &fakePeers{conv: peer})

	res := tool.Execute(talkContext(context.Background()), `{"conversation":"rolling-fox","message":"hello"}`)
	require.False(t, res.IsError, res.Content)

	require.Len(t, spawner.reqs, 2)
	first, second := spawner.reqs[0], spawner.reqs[1]
	assert.Equal(t, "sys", first.SystemPrompt)
	assert.Equal(t, []llmapi.Message{{Role: llmapi.RoleUser, Content: "talk to @rolling-fox"}},
		first.InitialMessages)
	assert.Empty(t, first.DialogueID)
	assert.Equal(t, "quiet-owl", first.ForkOf, "the copy carrying the conversation is a copy of the caller")
	assert.Equal(t, "rolling-fox", first.Peer)
	assert.Equal(t, fmt.Sprintf(forkFirstFormat,
		"a copy of the Rune agent of rolling-fox, which knows its conversation", "rolling-fox", "hello", "r1", ""),
		first.Message)
	assert.Equal(t, "r1", first.DisplayMessage)
	for _, req := range spawner.reqs {
		assert.Equal(t, "acme/m1", req.Model)
		assert.Equal(t, "agent:rolling-fox", req.Sender)
		assert.Equal(t, "keep", req.Cleanup)
		assert.False(t, req.Tools.AllowsTool(agent.TalkToAgentToolName), "the copy opens no conversation of its own")
		assert.False(t, req.Tools.AllowsTool(ListPeersToolName))
		assert.True(t, req.Tools.AllowsTool("bash"), "the copy keeps the caller's other tools")
		require.Len(t, req.ExtraTools, 1)
		assert.Equal(t, endConversationToolName, req.ExtraTools[0].Definition().Function.Name)
	}
	assert.Equal(t, "sub-agent-fork", second.DialogueID)
	assert.Empty(t, second.ForkOf)
	assert.Empty(t, second.SystemPrompt)
	assert.Nil(t, second.InitialMessages)
	assert.Equal(t, "<agent-message from=\"rolling-fox\">\nr2\n</agent-message>", second.Message)
	assert.Equal(t, "r2", second.DisplayMessage)
}

func TestTalkToAgentIntroducesThePeer(t *testing.T) {
	tests := []struct {
		name      string
		args      string
		peer      *fakePeerConversation
		wantTo    string
		wantModel string
		want      string
		wantNot   string
	}{
		{
			name:    "a copy with the caller's tools",
			args:    `{"conversation":"rolling-fox","model":null,"message":"hello"}`,
			peer:    &fakePeerConversation{},
			wantTo:  "rolling-fox",
			want:    "talking on its behalf with a copy of the Rune agent of rolling-fox, which knows its conversation.",
			wantNot: "can only advise",
		},
		{
			name:   "a copy that only consults",
			args:   `{"conversation":"rolling-fox","message":"hello"}`,
			peer:   &fakePeerConversation{consultOnly: true},
			wantTo: "rolling-fox",
			want:   "rolling-fox can only advise: it cannot read files, run commands or change anything",
		},
		{
			name:      "an invited agent",
			args:      `{"conversation":null,"model":"acme/m2","message":"hello"}`,
			peer:      &fakePeerConversation{id: "lucky-elk"},
			wantModel: "acme/m2",
			want: "talking on its behalf with lucky-elk, a new Rune agent running acme/m2 that you invited, " +
				"which was given a transcript of this conversation.",
			wantNot: "can only advise",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.peer.turns = [][]agent.Event{peerReply("r1")}
			peers := &fakePeers{conv: tt.peer}
			spawner := &fakeForkSpawner{turns: []forkTurn{{end: `{"summary":"done"}`}}}
			tool := NewTalkToAgent(spawner, make(chan agent.ChildEvent, 64), peers)

			res := tool.Execute(talkContext(context.Background()), tt.args)
			require.False(t, res.IsError, res.Content)

			assert.Equal(t, tt.wantTo, peers.to)
			assert.Equal(t, tt.wantModel, peers.model)
			require.Len(t, spawner.reqs, 1)
			req := spawner.reqs[0]
			to := tt.peer.Dialogue()
			if tt.wantTo != "" {
				to = tt.wantTo
			}
			assert.Equal(t, to, req.Label)
			assert.Equal(t, to, req.Peer)
			assert.Contains(t, req.Message, tt.want)
			if tt.wantNot != "" {
				assert.NotContains(t, req.Message, tt.wantNot)
			}
			assert.Equal(t, to, TalkedTo(tt.args, res.Content), "the result names the agent talked with")
		})
	}
}

func TestTalkToAgentArguments(t *testing.T) {
	tests := []struct {
		name string
		args string
	}{
		{name: "neither conversation nor model", args: `{"message":"hello"}`},
		{name: "both conversation and model", args: `{"conversation":"rolling-fox","model":"acme/m2","message":"hello"}`},
		{name: "no message", args: `{"conversation":"rolling-fox"}`},
		{name: "not JSON", args: `{`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			peers := &fakePeers{conv: &fakePeerConversation{}}
			spawner := &fakeForkSpawner{}
			tool := NewTalkToAgent(spawner, make(chan agent.ChildEvent, 64), peers)

			res := tool.Execute(talkContext(context.Background()), tt.args)

			assert.True(t, res.IsError)
			assert.Contains(t, res.Content, "error: ")
			assert.Empty(t, peers.from, "no conversation is opened")
			assert.Empty(t, spawner.reqs)
		})
	}
}

func TestTalkedTo(t *testing.T) {
	tests := []struct {
		name   string
		args   string
		output string
		want   string
	}{
		{name: "a named dialogue", args: `{"conversation":"rolling-fox"}`, want: "rolling-fox"},
		{
			name: "a named dialogue once ended", args: `{"conversation":"rolling-fox","model":null}`,
			output: "Conversation with rolling-fox ended after 1 rounds.", want: "rolling-fox",
		},
		{name: "an invited agent while it runs", args: `{"model":"acme/m2"}`},
		{
			name: "an invited agent once ended", args: `{"conversation":null,"model":"acme/m2"}`,
			output: "Conversation with lucky-elk ended after 2 rounds.\n\ndone", want: "lucky-elk",
		},
		{
			name: "an invited agent once failed", args: `{"model":"acme/m2"}`,
			output: "The conversation with lucky-elk failed: rate limited.", want: "lucky-elk",
		},
		{name: "an invitation that failed", args: `{"model":"acme/m9"}`, output: "error: no model acme/m9"},
		{name: "a dialogue that could not be opened", args: `{"conversation":"x"}`, output: "error: there is no dialogue x"},
		{name: "both", args: `{"conversation":"rolling-fox","model":"acme/m2"}`},
		{name: "invalid", args: `{`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, TalkedTo(tt.args, tt.output))
		})
	}
}

// shownRow is how a chat shows an event of a conversation.
type shownRow struct {
	parent string
	typ    agent.EventType
	id     string
	name   string
	output string
}

func shownRowOf(cev agent.ChildEvent) shownRow {
	ev := cev.Event
	output := ev.ToolOutput
	if ev.Type == agent.EventDone {
		output = ev.Text
	}
	return shownRow{cev.ParentToolCallID, ev.Type, ev.ToolCallID, ev.ToolName, output}
}

func TestTalkToAgentShowsBothChats(t *testing.T) {
	peer := &fakePeerConversation{turns: [][]agent.Event{{
		{Type: agent.EventInferenceStart},
		{Type: agent.EventText, Text: "let me look"},
		{Type: agent.EventToolCall, ToolCallID: "b1", ToolName: "bash"},
		{Type: agent.EventToolRunning, ToolCallID: "b1", ToolName: "bash"},
		{Type: agent.EventToolResult, ToolCallID: "b1", ToolName: "bash", ToolOutput: "ok"},
		{Type: agent.EventInferenceStart},
		{Type: agent.EventText, Text: "r1"},
		{Type: agent.EventDone, FinishReason: llmapi.FinishReasonStop},
	}}}
	spawner := &fakeForkSpawner{turns: []forkTurn{{end: `{"summary":"done"}`}}}
	childEvents := make(chan agent.ChildEvent, 64)
	tool := NewTalkToAgent(spawner, childEvents, &fakePeers{conv: peer})

	res := tool.Execute(talkContext(context.Background()), `{"conversation":"rolling-fox","message":"hello"}`)
	require.False(t, res.IsError, res.Content)
	close(childEvents)

	var caller []shownRow
	for cev := range childEvents {
		caller = append(caller, shownRowOf(cev))
	}
	assert.Equal(t, []shownRow{
		{"call-1", agent.EventToolCall, "call-1:turn:1", "rolling-fox", ""},
		{"call-1:turn:1", agent.EventToolCall, "b1", "bash", ""},
		{"call-1:turn:1", agent.EventToolRunning, "b1", "bash", ""},
		{"call-1:turn:1", agent.EventToolResult, "b1", "bash", "ok"},
		{"call-1", agent.EventToolResult, "call-1:turn:1", "rolling-fox", "r1"},
		{"call-1", agent.EventToolCall, "call-1:turn:2", "quiet-owl", ""},
		{"call-1:turn:2", agent.EventToolCall, "end-1", endConversationToolName, ""},
		{"call-1:turn:2", agent.EventToolResult, "end-1", endConversationToolName, "The conversation ended."},
		{"call-1", agent.EventToolResult, "call-1:turn:2", "quiet-owl", "Ended the conversation."},
		{"call-1", agent.EventDone, "", "", res.Content},
	}, caller)

	var got []shownRow
	for _, cev := range peer.shown {
		got = append(got, shownRowOf(cev))
	}
	peerOutput := got[len(got)-1].output
	assert.Contains(t, peerOutput, "Conversation with quiet-owl ended after 1 rounds.")
	assert.Equal(t, []shownRow{
		{"", agent.EventToolCall, "call-1:peer", agent.TalkToAgentToolName, ""},
		{"call-1:peer", agent.EventToolCall, "call-1:peer:turn:1", "rolling-fox", ""},
		{"call-1:peer:turn:1", agent.EventToolCall, "b1", "bash", ""},
		{"call-1:peer:turn:1", agent.EventToolRunning, "b1", "bash", ""},
		{"call-1:peer:turn:1", agent.EventToolResult, "b1", "bash", "ok"},
		{"call-1:peer", agent.EventToolResult, "call-1:peer:turn:1", "rolling-fox", "r1"},
		{"call-1:peer", agent.EventToolCall, "call-1:peer:turn:2", "quiet-owl", ""},
		{"call-1:peer:turn:2", agent.EventToolCall, "end-1", endConversationToolName, ""},
		{"call-1:peer:turn:2", agent.EventToolResult, "end-1", endConversationToolName, "The conversation ended."},
		{"call-1:peer", agent.EventToolResult, "call-1:peer:turn:2", "quiet-owl", "Ended the conversation."},
		{"call-1:peer", agent.EventDone, "", "", peerOutput},
		{"", agent.EventToolResult, "call-1:peer", agent.TalkToAgentToolName, peerOutput},
	}, got)
}

func TestForkConversation(t *testing.T) {
	sys := llmapi.Message{Role: llmapi.RoleSystem, Content: "sys"}
	user := llmapi.Message{Role: llmapi.RoleUser, Content: "hi"}
	call := llmapi.Message{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{{ID: "c1"}}}
	result := llmapi.Message{Role: llmapi.RoleTool, ToolCallID: "c1", Content: "out"}
	text := llmapi.Message{Role: llmapi.RoleAssistant, Content: "done"}
	image := llmapi.Message{Role: llmapi.RoleUser, MultiContent: []llmapi.ContentPart{{Type: llmapi.ContentPartTypeImageURL}}}
	tests := []struct {
		name        string
		messages    []llmapi.Message
		wantSystem  string
		wantHistory []llmapi.Message
	}{
		{name: "empty"},
		{name: "only the system prompt", messages: []llmapi.Message{sys}, wantSystem: "sys"},
		{
			name:        "drops the pending tool call",
			messages:    []llmapi.Message{sys, user, call},
			wantSystem:  "sys",
			wantHistory: []llmapi.Message{user},
		},
		{
			name:        "drops the pending tool call and what an earlier tool of its batch added",
			messages:    []llmapi.Message{sys, user, call, image},
			wantSystem:  "sys",
			wantHistory: []llmapi.Message{user},
		},
		{
			name:        "keeps answered tool calls",
			messages:    []llmapi.Message{sys, user, call, result, text},
			wantSystem:  "sys",
			wantHistory: []llmapi.Message{user, call, result, text},
		},
		{
			name:        "keeps a tool call with results",
			messages:    []llmapi.Message{sys, user, call, result},
			wantSystem:  "sys",
			wantHistory: []llmapi.Message{user, call, result},
		},
		{
			name:        "no system prompt",
			messages:    []llmapi.Message{user, text},
			wantHistory: []llmapi.Message{user, text},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := append([]llmapi.Message(nil), tt.messages...)
			system, history := ForkConversation(tt.messages)
			assert.Equal(t, tt.wantSystem, system)
			assert.Equal(t, tt.wantHistory, history)
			if len(history) > 0 {
				history[0].Content = "changed"
				assert.Equal(t, before, tt.messages, "the history is a copy")
			}
		})
	}
}

func TestPeerMessage(t *testing.T) {
	const consult = "you cannot read files, run commands or change anything"
	for _, consultOnly := range []bool{false, true} {
		t.Run(fmt.Sprint("consult only: ", consultOnly), func(t *testing.T) {
			text := PeerMessage("quiet-owl", "hello", consultOnly)
			assert.True(t, strings.HasPrefix(text, "<agent-message from=\"quiet-owl\">\nhello\n</agent-message>\n\n"))
			assert.Contains(t, text, "not from the user")
			assert.Contains(t, text, "in a copy of this conversation made for quiet-owl")
			assert.Contains(t, text, "sent back to quiet-owl as your reply.")
			if consultOnly {
				assert.Contains(t, text, consult)
			} else {
				assert.Contains(t, text, "made for quiet-owl. Your final message")
				assert.NotContains(t, text, consult)
			}
		})
	}
}

func TestInviteMessage(t *testing.T) {
	text := InviteMessage("quiet-owl", "hello", "/data/transcripts/lucky-elk.md")
	assert.True(t, strings.HasPrefix(text, "<agent-message from=\"quiet-owl\">\nhello\n</agent-message>\n\n"))
	assert.Contains(t, text, "not from the user: it invited you")
	assert.Contains(t, text, "The transcript of its conversation so far is in /data/transcripts/lucky-elk.md.")
	assert.Contains(t, text, "sent back to quiet-owl as your reply.")
}

func TestEndConversationTool(t *testing.T) {
	tests := []struct {
		name        string
		args        string
		wantErr     bool
		wantSummary string
	}{
		{name: "summary", args: `{"summary":"s"}`, wantSummary: "s"},
		{name: "no summary", args: `{}`, wantErr: true},
		{name: "invalid", args: `{`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			end := &endConversationTool{}
			res := end.Execute(context.Background(), tt.args)
			summary, ended := end.result()
			assert.Equal(t, tt.wantErr, res.IsError)
			assert.Equal(t, !tt.wantErr, res.EndTurn)
			assert.Equal(t, !tt.wantErr, ended)
			assert.Equal(t, tt.wantSummary, summary)
		})
	}
}
