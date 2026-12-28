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
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
	"unstable.build/rune/cmd/rune-agent/llm/llmarg"
	"unstable.build/rune/internal/agentenv"
)

// Peers opens conversations with copies of the agents of stored dialogues, and with new
// agents of other models.
type Peers interface {
	// Open starts a conversation of the agent of the dialogue from with a copy of the
	// agent of the dialogue to: a chat of any workspace, a sub-agent's dialogue, or an
	// archived one, whose agent knows what a compaction left out. It fails when to is no
	// stored dialogue, or is from.
	Open(ctx context.Context, from, to string) (PeerConversation, error)
	// Invite starts a conversation of the agent of the dialogue from with a new agent
	// that runs model, in a chat of its own that it keeps, with the tools of the chats of
	// the workspace. The agent is given a transcript of the conversation that ctx
	// carries (see agent.Conversation). Invite fails when model names no model.
	Invite(ctx context.Context, from, model string) (PeerConversation, error)
}

// PeerConversation is a conversation with another agent: a copy of the agent of a
// dialogue, which answers in a dialogue of its own and leaves the original's history
// as it is, or an invited agent. A copy of a dialogue of this workspace has the tools
// of its chats; one of another workspace only consults: it answers from what its
// conversation knows, without the tools that read or change the workspace. A
// conversation continues the copy an earlier one with the same agent made; otherwise
// the first Send makes the copy, from the dialogue's conversation as it is then.
type PeerConversation interface {
	// Send has the other agent answer text, a message from the opener, in a turn whose
	// events the iterator yields.
	Send(ctx context.Context, text string) (iterator.Iterator[agent.Event], error)
	// Dialogue returns the ID of the dialogue in which the other agent answers: the
	// invited agent's, or the copy's, which is "" before the first Send makes it.
	Dialogue() string
	// ConsultOnly reports whether the other agent only consults.
	ConsultOnly() bool
	// Show shows ev in the chat of the dialogue, when it runs, nested under the tool
	// call ev.ParentToolCallID or, without one, as a tool call that the end of the
	// chat's turns does not cancel. It returns once ev is shown, or once ctx is done.
	Show(ctx context.Context, ev agent.ChildEvent)
	// Close ends the conversation. The other agent's dialogue is kept.
	Close()
}

// DocumentSharer is a PeerConversation that can give the other agent
// copies of documents of the opener's dialogue, with the next Send. A
// conversation that is not one cannot share documents.
type DocumentSharer interface {
	// Share has the next Send give the other agent copies of the
	// documents ids of the dialogue from.
	Share(from string, ids []string)
}

// maxConversationRounds bounds the replies a conversation waits for, so
// that two agents that never agree stop.
const maxConversationRounds = 10

const endConversationToolName = "end_conversation"

// NoPeers keeps the agents of a conversation from opening conversations of
// their own, so that they never wait on others.
var NoPeers = func() toolpolicy.Policy {
	p, err := toolpolicy.Parse(nil, []string{agent.TalkToAgentToolName, ListPeersToolName})
	if err != nil {
		panic(err)
	}
	return p
}()

const (
	agentMessageFormat = "<agent-message from=\"%s\">\n%s\n</agent-message>"
	peerMessageFormat  = agentMessageFormat + "\n\n" +
		"This message is from the Rune agent of %[1]s, not from the user, who consults you. " +
		"You answer it in a copy of this conversation made for %[1]s%[3]s Your final message " +
		"each turn is sent back to %[1]s as your reply."
	consultOnlyNote = ", from what the conversation knows: you cannot read files, run commands " +
		"or change anything, since your only tools search past conversations, memories and the web."
	inviteMessageFormat = agentMessageFormat + "\n\n" +
		"This message is from the Rune agent of %[1]s, not from the user: it invited you to talk " +
		"with it. The transcript of its conversation so far is in %[3]s. Your final message each " +
		"turn is sent back to %[1]s as your reply."
	forkFirstFormat = "You are continuing the conversation above, talking on its behalf " +
		"with %[1]s.\n\n" +
		"You sent:\n\n<agent-message to=\"%[2]s\">\n%[3]s\n</agent-message>\n\n" +
		"It answered:\n\n<agent-message from=\"%[2]s\">\n%[4]s\n</agent-message>\n\n" +
		"%[5]sEach final message you write is sent to %[2]s, and its answer comes back to you. " +
		"Push back where you disagree. When the task is done or cannot progress, call " +
		endConversationToolName + " with a summary for the user: what was decided and done, " +
		"any disagreement and how it was settled."
	copyIntroFormat   = "a copy of the Rune agent of %s, which knows its conversation"
	inviteIntroFormat = "%s, a new Rune agent running %s that you invited, which was given " +
		"a transcript of this conversation"
	adviseOnlyFormat = "%s can only advise: it cannot read files, run commands or change " +
		"anything, so do any such work yourself, and check what it claims. "
)

// The results of a conversation start with these, which name the agent it
// was with (see TalkedTo).
const (
	endedPrefix, endedInfix   = "Conversation with ", " ended after "
	failedPrefix, failedInfix = "The conversation with ", " failed: "
	endedFormat               = endedPrefix + "%[1]s" + endedInfix + "%[2]d rounds.\n\n%[3]s\n\n" +
		"It was carried by %[4]s, and %[5]s."
	failedFormat = failedPrefix + "%s" + failedInfix + "%s."
)

// PeerMessage returns what the model of the copy of a dialogue's agent
// reads of text, a message the agent of the dialogue from wrote it: who
// wrote it, whether it can only advise, and that its reply goes back there.
func PeerMessage(from, text string, consultOnly bool) string {
	note := "."
	if consultOnly {
		note = consultOnlyNote
	}
	return fmt.Sprintf(peerMessageFormat, from, text, note)
}

// InviteMessage returns what the model of an invited agent first reads of
// text, a message the agent of the dialogue from wrote it: who wrote it, the
// path of the transcript of its conversation, and that its reply goes back
// there.
func InviteMessage(from, text, transcript string) string {
	return fmt.Sprintf(inviteMessageFormat, from, text, transcript)
}

// AgentMessage returns what the model of an agent in a conversation reads
// of text, the next message the agent of the dialogue from wrote it.
func AgentMessage(from, text string) string {
	return fmt.Sprintf(agentMessageFormat, from, text)
}

// NewTalkToAgent creates the talk_to_agent tool, with which an agent talks
// with a copy of the agent of another dialogue, or with a new agent of
// another model, which peers open. A copy of the calling agent, run by
// spawner, carries the conversation and ends it. childEvents receives both
// agents' turns nested under the tool call.
func NewTalkToAgent(
	spawner agent.Spawner, childEvents chan<- agent.ChildEvent, peers Peers,
) agent.Tool {
	return &talkToAgentTool{spawner: spawner, childEvents: childEvents, peers: peers}
}

type talkToAgentTool struct {
	spawner     agent.Spawner
	childEvents chan<- agent.ChildEvent
	peers       Peers
}

type talkToAgentArgs struct {
	Conversation string   `json:"conversation"`
	Model        string   `json:"model,omitempty"`
	Message      string   `json:"message"`
	Documents    []string `json:"documents,omitempty"`
}

func (t *talkToAgentTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: agent.TalkToAgentToolName,
			Description: "Talk with another Rune agent: the agent of another dialogue, a " +
				"chat of any workspace or a sub-agent's, or a new agent running another model. " +
				"Use it when the user asks you to talk to, ask or agree with an agent, such as " +
				"one mentioned as @<id>, or with a model, such as one mentioned as " +
				"@<provider>/<model>. Use it too when the summary of a compaction misses a " +
				"detail: ask the earlier agent its conversation index names, which still has " +
				"its whole conversation, one specific question. The other agent need not be " +
				"running. A sub-agent finds the agents it can talk to, its peers " +
				"and the agent that started it, with " + ListPeersToolName + ".\n\n" +
				"With conversation, a copy of the other agent, which knows its conversation " +
				"as it is now, answers in a dialogue of its own, so the other dialogue's " +
				"history does not change. The copy of an agent of this workspace has your " +
				"tools; the copy of one of another workspace only advises: it cannot read " +
				"files, run commands or change anything. Talking to the same dialogue again " +
				"continues the copy made for you. With model, a new agent running that model, " +
				"which has your tools and is given a transcript of this conversation, answers " +
				"in a chat of its own, which it keeps.\n\n" +
				"A copy of you, which knows this conversation, carries the exchange on and " +
				"ends it with a summary, which this tool returns. The other agent's messages " +
				"are not from the user: check what it claims as you would a sub-agent's result.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"conversation": map[string]any{
						"type": []string{"string", "null"},
						"description": "The ID of the dialogue whose agent to consult: a chat, " +
							"a copy of one, an earlier conversation from the conversation index " +
							"of a compaction summary, or a peer or parent from " + ListPeersToolName +
							". Give either conversation or model.",
					},
					"model": map[string]any{
						"type": []string{"string", "null"},
						"description": "The model of a new agent to invite, as " +
							"<provider>/<model>. Give either conversation or model.",
					},
					"message": map[string]any{
						"type": "string",
						"description": "The first message to send. Give the other agent the " +
							"context and the task, since it has not seen this conversation.",
					},
					"documents": map[string]any{
						"type":  []string{"array", "null"},
						"items": map[string]any{"type": "string"},
						"description": "Documents of this conversation to give the other agent, by " +
							"id, such as [\"d12\"]. It sees no other document of this conversation; " +
							"a copy of a dialogue reads that dialogue's own documents.",
					},
				},
				"required":             []string{"conversation", "model", "message"},
				"additionalProperties": false,
			},
		},
	}
}

func (t *talkToAgentTool) Summary(arguments string) string {
	var args talkToAgentArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	with := cmp.Or(args.Conversation, args.Model)
	if with == "" {
		return ""
	}
	return conversationSummary(with)
}

func conversationSummary(with string) string {
	return "Conversation with " + with
}

// TalkedTo returns the dialogue whose agent a talk_to_agent call talked
// with, given the call's arguments and its output so far: the dialogue it
// names or, once the output tells, the one of the agent it invited. It
// returns "" for a call that is invalid or did not start a conversation.
func TalkedTo(arguments, output string) string {
	var args talkToAgentArgs
	if json.Unmarshal([]byte(arguments), &args) != nil || strings.HasPrefix(output, "error: ") {
		return ""
	}
	switch {
	case args.Conversation != "" && args.Model == "":
		return args.Conversation
	case args.Conversation != "" || args.Model == "":
		return ""
	}
	for _, f := range [][2]string{{endedPrefix, endedInfix}, {failedPrefix, failedInfix}} {
		if rest, ok := strings.CutPrefix(output, f[0]); ok {
			if id, _, ok := strings.Cut(rest, f[1]); ok {
				return id
			}
		}
	}
	return ""
}

func (t *talkToAgentTool) NeedsDeterministicOrder() bool { return false }

func (t *talkToAgentTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args talkToAgentArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	if args.Message == "" || (args.Conversation == "") == (args.Model == "") {
		return agent.ToolResult{
			Content: "error: message, and either conversation or model, are required", IsError: true,
		}
	}
	callID := agent.ParentToolCallID(ctx)
	if callID == "" {
		panic("talk_to_agent called without ParentToolCallID")
	}
	from := agent.DialogueIDFromContext(ctx)
	var peer PeerConversation
	var err error
	if args.Model != "" {
		peer, err = t.peers.Invite(ctx, from, args.Model)
	} else {
		peer, err = t.peers.Open(ctx, from, args.Conversation)
	}
	if err != nil {
		return agent.ToolResult{Content: "error: " + err.Error(), IsError: true}
	}
	defer peer.Close()
	if len(args.Documents) > 0 {
		sharer, ok := peer.(DocumentSharer)
		if !ok {
			return agent.ToolResult{Content: "error: documents cannot be given to this agent", IsError: true}
		}
		sharer.Share(from, args.Documents)
	}
	to := cmp.Or(args.Conversation, peer.Dialogue())
	c := &conversation{
		tool: t, peer: peer, from: from, to: to, start: time.Now(),
		intro: fmt.Sprintf(copyIntroFormat, to),
		views: []conversationView{
			{chat: childChannel(t.childEvents), root: callID},
			{chat: peer, root: callID + ":peer"},
		},
	}
	if args.Model != "" {
		c.intro = fmt.Sprintf(inviteIntroFormat, to, args.Model)
	}
	if peer.ConsultOnly() {
		c.caveat = fmt.Sprintf(adviseOnlyFormat, to)
	}
	argsJSON, _ := json.Marshal(talkToAgentArgs{Conversation: from, Message: args.Message})
	peer.Show(ctx, agent.ChildEvent{Event: agent.Event{
		Type:          agent.EventToolCall,
		ToolCallID:    c.peerView().root,
		ToolName:      agent.TalkToAgentToolName,
		ToolArgs:      string(argsJSON),
		ToolSummary:   conversationSummary(from),
		ToolStartTime: c.start,
	}})
	c.shared = args.Documents
	return c.run(ctx, args.Message)
}

// ResultKind implements agent.ResultKinder.
func (t *talkToAgentTool) ResultKind() agentenv.Kind { return agentenv.KindReply }

// sharedNote says what of this conversation the other agent was given.
func sharedNote(ids []string) string {
	if len(ids) == 0 {
		return "[shared: the messages of the conversation; no document of this one]"
	}
	return "[shared: the messages of the conversation and copies of " + strings.Join(ids, ", ") + "]"
}

// conversation is a conversation a talk_to_agent call holds between a copy
// of the agent of the dialogue from and the agent of the dialogue to: a
// copy of it, or the agent invited in it. The caller's chat shows it, as
// does the chat of to while it runs.
type conversation struct {
	tool     *talkToAgentTool
	peer     PeerConversation
	from, to string
	start    time.Time
	// intro tells the copy of the caller who it talks with, and caveat,
	// when not empty, what the other agent cannot do.
	intro, caveat string
	// views are the caller's chat, then the peer's.
	views []conversationView
	// rows counts the speaker turns shown.
	rows int
	// shared are the documents the other agent was given.
	shared []string
}

// chatView shows the events of the rows of a conversation in a chat.
type chatView interface {
	Show(ctx context.Context, ev agent.ChildEvent)
}

// conversationView shows a conversation in a chat as the rows nested
// under the tool call root.
type conversationView struct {
	chat chatView
	root string
}

// row returns the ID of the row of the speaker turn n.
func (v conversationView) row(n int) string {
	return fmt.Sprintf("%s:turn:%d", v.root, n)
}

// childChannel shows the rows in the chat of the agent that runs the tool,
// whose child events it carries.
type childChannel chan<- agent.ChildEvent

func (c childChannel) Show(ctx context.Context, ev agent.ChildEvent) {
	select {
	case c <- ev:
	case <-ctx.Done():
	}
}

func (c *conversation) peerView() conversationView {
	return c.views[1]
}

func (c *conversation) run(ctx context.Context, message string) agent.ToolResult {
	system, history := ForkConversation(agent.Conversation(ctx))
	end := &endConversationTool{}
	var reply, forkID string
	for round := 1; round <= maxConversationRounds; round++ {
		events, err := c.peer.Send(ctx, message)
		if err != nil {
			return c.fail(ctx, err.Error(), reply)
		}
		reply, err = c.relayRow(ctx, c.to, message, events, nil)
		if err != nil {
			return c.fail(ctx, err.Error(), reply)
		}
		if strings.TrimSpace(reply) == "" {
			return c.fail(ctx, "its agent ended its turn without a reply", "")
		}

		req := agent.RunRequest{
			Label:          c.to,
			Model:          llmarg.Qualify(agent.CurrentModel(ctx)),
			Sender:         agent.PeerSender(c.to),
			Tools:          NoPeers,
			ExtraTools:     []agent.Tool{end},
			Cleanup:        "keep",
			DisplayMessage: reply,
		}
		if forkID == "" {
			req.SystemPrompt = system
			req.InitialMessages = history
			req.ForkOf, req.Peer = c.from, c.to
			req.Message = fmt.Sprintf(forkFirstFormat, c.intro, c.to, message, reply, c.caveat)
		} else {
			req.DialogueID = forkID
			req.Message = AgentMessage(c.to, reply)
		}
		handle, err := c.tool.spawner.Run(ctx, req)
		if err != nil {
			return c.fail(ctx, err.Error(), reply)
		}
		forkID = handle.DialogueID
		next, err := c.relayRow(ctx, c.from, reply, handle.Events, end)
		if err != nil {
			return c.fail(ctx, err.Error(), reply)
		}
		if summary, ended := end.result(); ended {
			peerID := c.peer.Dialogue()
			other, self := "a copy of "+c.to+", in dialogue "+peerID, "a copy of this chat, in dialogue "+peerID
			if peerID == c.to {
				other, self = c.to+", in its own dialogue", "this chat"
			}
			return c.finish(ctx,
				agent.ToolResult{Content: fmt.Sprintf(endedFormat, c.to, round, summary,
					"your copy, in dialogue "+forkID, other)},
				fmt.Sprintf(endedFormat, c.from, round, summary, self,
					"a copy of "+c.from+", in dialogue "+forkID))
		}
		if strings.TrimSpace(next) == "" {
			return c.fail(ctx, fmt.Sprintf("the copy of %s ended its turn without a message or %s",
				c.from, endConversationToolName), reply)
		}
		message = next
	}
	return c.fail(ctx, fmt.Sprintf("it did not end after %d rounds", maxConversationRounds), reply)
}

// fail ends the conversation for reason, telling the caller the peer's
// last reply.
func (c *conversation) fail(ctx context.Context, reason, lastReply string) agent.ToolResult {
	if ctx.Err() != nil {
		reason = "the conversation was cancelled"
	}
	content := fmt.Sprintf(failedFormat, c.to, reason)
	if lastReply != "" {
		content += fmt.Sprintf("\n\nIts last reply:\n\n%s", lastReply)
	}
	return c.finish(ctx, agent.ToolResult{Content: content, IsError: true}, fmt.Sprintf(failedFormat, c.from, reason))
}

// finish completes the conversation's rows: the caller's with the result
// tr it returns, and the peer's with peerOutput. The peer's row is not the
// result of a tool of its chat, so it is completed even once ctx is done.
func (c *conversation) finish(ctx context.Context, tr agent.ToolResult, peerOutput string) agent.ToolResult {
	if !tr.IsError {
		tr.Content += "\n\n" + sharedNote(c.shared)
	}
	forwardResult(ctx, c.tool.childEvents, c.views[0].root, tr)
	peerCtx := context.WithoutCancel(ctx)
	root := c.peerView().root
	c.peer.Show(peerCtx, agent.ChildEvent{ParentToolCallID: root, Event: agent.Event{
		Type: agent.EventDone, Text: peerOutput, IsError: tr.IsError,
	}})
	c.peer.Show(peerCtx, agent.ChildEvent{Event: agent.Event{
		Type:         agent.EventToolResult,
		ToolCallID:   root,
		ToolName:     agent.TalkToAgentToolName,
		ToolSummary:  conversationSummary(c.from),
		ToolOutput:   peerOutput,
		IsError:      tr.IsError,
		ToolDuration: time.Since(c.start),
	}})
	return tr
}

// relayRow shows a speaker's turn as the next row of the conversation: a
// child tool call named after the speaker, holding the tool calls of the
// turn, whose output is the turn's message. answering is the message the
// turn answers. When the turn ends the conversation with end, it returns
// an empty message.
func (c *conversation) relayRow(
	ctx context.Context, speaker, answering string,
	events iterator.Iterator[agent.Event], end *endConversationTool,
) (string, error) {
	c.rows++
	n := c.rows
	argsJSON, _ := json.Marshal(map[string]string{"message": answering})
	start := time.Now()
	c.showRow(ctx, n, agent.Event{
		Type:          agent.EventToolCall,
		ToolName:      speaker,
		ToolArgs:      string(argsJSON),
		ToolSummary:   "replying",
		ToolStartTime: start,
	})
	reply, err := relayTurn(ctx, events, c.views, n)
	output := reply
	switch _, ended := end.result(); {
	case err != nil:
		output = err.Error()
	case ended && strings.TrimSpace(reply) == "":
		output = "Ended the conversation."
	}
	c.showRow(ctx, n, agent.Event{
		Type:         agent.EventToolResult,
		ToolName:     speaker,
		ToolArgs:     string(argsJSON),
		ToolSummary:  firstLine(output),
		ToolOutput:   output,
		IsError:      err != nil,
		ToolDuration: time.Since(start),
	})
	return reply, err
}

// showRow shows ev, the call or result of the row n, in every chat.
func (c *conversation) showRow(ctx context.Context, n int, ev agent.Event) {
	for _, v := range c.views {
		ev.ToolCallID = v.row(n)
		v.chat.Show(ctx, agent.ChildEvent{ParentToolCallID: v.root, Event: ev})
	}
}

// relayTurn shows the tool calls of a turn in every view, nested under the
// row n, and returns the turn's final message: its text since the last
// request. An error the turn reports is returned, as is one the iterator
// ends with.
func relayTurn(
	ctx context.Context, events iterator.Iterator[agent.Event], views []conversationView, n int,
) (string, error) {
	defer events.Close() //nolint:errcheck
	var reply strings.Builder
	var turnErr error
	for {
		ev, ok := events.Next(ctx)
		if !ok {
			break
		}
		switch ev.Type {
		case agent.EventInferenceStart:
			reply.Reset()
		case agent.EventText:
			reply.WriteString(ev.Text)
		case agent.EventError:
			if ev.Error != nil {
				turnErr = ev.Error
			}
		case agent.EventToolCall, agent.EventToolRunning, agent.EventToolResult, agent.EventToolsDropped:
			for _, v := range views {
				v.chat.Show(ctx, agent.ChildEvent{ParentToolCallID: v.row(n), Event: ev})
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return reply.String(), err
	}
	if turnErr != nil {
		return reply.String(), turnErr
	}
	return reply.String(), events.Err()
}

// ForkConversation splits a live conversation into its system prompt and
// the messages that follow, without the trailing assistant message whose
// tool calls have no results yet, such as the one calling talk_to_agent.
// The messages are copied.
func ForkConversation(messages []llmapi.Message) (string, []llmapi.Message) {
	var system string
	if len(messages) > 0 && messages[0].Role == llmapi.RoleSystem {
		system = messages[0].Content
		messages = messages[1:]
	}
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != llmapi.RoleAssistant {
			continue
		}
		if len(m.ToolCalls) > 0 && !hasToolResults(messages[i+1:], m.ToolCalls) {
			messages = messages[:i]
		}
		break
	}
	if len(messages) == 0 {
		return system, nil
	}
	return system, append([]llmapi.Message(nil), messages...)
}

func hasToolResults(messages []llmapi.Message, calls []llmapi.ToolCall) bool {
	for _, m := range messages {
		if m.Role != llmapi.RoleTool {
			continue
		}
		for _, c := range calls {
			if c.ID == m.ToolCallID {
				return true
			}
		}
	}
	return false
}

func firstLine(s string) string {
	const maxRunes = 80
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes]) + "…"
}

// endConversationTool lets the copy of the agent that carries a
// conversation end it. It belongs to one conversation.
type endConversationTool struct {
	mu      sync.Mutex
	ended   bool
	summary string
}

type endConversationArgs struct {
	Summary string `json:"summary"`
}

func (t *endConversationTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: endConversationToolName,
			Description: "End your conversation with the other agent. This ends your turn: " +
				"call it alone, once the task is done or cannot progress.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"summary": map[string]any{
						"type": "string",
						"description": "A summary for the user: what was decided and done, " +
							"any disagreement and how it was settled.",
					},
				},
				"required":             []string{"summary"},
				"additionalProperties": false,
			},
		},
	}
}

func (t *endConversationTool) Summary(string) string { return "" }

func (t *endConversationTool) NeedsDeterministicOrder() bool { return false }

func (t *endConversationTool) Execute(_ context.Context, arguments string) agent.ToolResult {
	var args endConversationArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{Content: fmt.Sprintf("error: invalid arguments: %v", err), IsError: true}
	}
	if strings.TrimSpace(args.Summary) == "" {
		return agent.ToolResult{Content: "error: summary is required", IsError: true}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ended, t.summary = true, args.Summary
	return agent.ToolResult{Content: "The conversation ended.", EndTurn: true}
}

// result returns the summary the conversation ended with, and false while
// it has not ended or t is nil.
func (t *endConversationTool) result() (summary string, ended bool) {
	if t == nil {
		return "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.summary, t.ended
}
