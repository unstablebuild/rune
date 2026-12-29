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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/llm/llmarg"
	"unstable.build/rune/internal/llm"
)

// consultTools are the only tools of the copy of an agent of another
// workspace that an agent consults. They read past conversations, memories
// and the web, and nothing of the workspace, so that the copy of a
// dialogue of any workspace, whose files may not even be on this host,
// runs alike.
var consultTools = func() toolpolicy.Policy {
	p, err := toolpolicy.Parse([]string{
		"list_conversations", "search_conversations", "recall_conversation", "web_search",
	}, nil)
	if err != nil {
		panic(err)
	}
	return p
}()

// archivedCompactRatio is the context usage at which the copy of an
// archived conversation compacts.
const archivedCompactRatio = 0.95

// peerSpawner runs the copies of the agents consulted and the agents
// invited, and knows the sub-agents that consult them.
type peerSpawner interface {
	agent.Spawner
	agentools.SiblingLister
}

// peerHost opens the conversations of the agents of a chat, its own and
// its sub-agents', with copies of the agents of other dialogues and with
// invited agents, which the chat's spawner runs.
type peerHost struct {
	h       *aiEditorHandler
	spawner peerSpawner
}

// peerTurns tracks only live, shared turns. Waits name a particular turn,
// not the dialogue, so a queued follow-up cannot prolong a wait.
type peerTurns struct {
	mu     sync.Mutex
	active map[string]*peerTurn
}

type peerTurn struct {
	done   chan struct{}
	err    error // published by closing done
	copies sync.WaitGroup
	// Parallel tool calls can wait for the same turn independently.
	waits map[*peerTurn]int
}

func (ts *peerTurns) start(parent, id string) (finish func(error), waitForCopies func()) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.active == nil {
		ts.active = make(map[string]*peerTurn)
	}
	t := &peerTurn{done: make(chan struct{}), waits: make(map[*peerTurn]int)}
	// A spawned agent's parent already waits for it, even without wait_agent.
	p := ts.active[parent]
	if p != nil {
		p.waits[t]++
	}
	ts.active[id] = t
	return func(err error) {
		ts.mu.Lock()
		defer ts.mu.Unlock()
		if ts.active[id] == t {
			delete(ts.active, id)
		}
		if p != nil {
			delete(p.waits, t)
		}
		t.err = err
		close(t.done)
	}, t.copies.Wait
}

func (t *peerTurn) dependsOn(other *peerTurn, seen map[*peerTurn]bool) bool {
	if t == other {
		return true
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	for next := range t.waits {
		if next.dependsOn(other, seen) {
			return true
		}
	}
	return false
}

// wait returns nil for an idle dialogue. Otherwise the caller must release
// the source once its copy has inherited the dialogue and documents.
func (ts *peerTurns) wait(ctx context.Context, from, to string) (release func(), err error) {
	ts.mu.Lock()
	caller, target := ts.active[from], ts.active[to]
	if target == nil {
		ts.mu.Unlock()
		return nil, ctx.Err()
	}
	if caller != nil {
		if target.dependsOn(caller, make(map[*peerTurn]bool)) {
			ts.mu.Unlock()
			return nil, fmt.Errorf("waiting for %s would create a wait cycle", to)
		}
		caller.waits[target]++
		defer func() {
			ts.mu.Lock()
			defer ts.mu.Unlock()
			caller.waits[target]--
			if caller.waits[target] == 0 {
				delete(caller.waits, target)
			}
		}()
	}
	// finish removes the turn under this same lock before cleanup can wait.
	target.copies.Add(1)
	ts.mu.Unlock()
	select {
	case <-target.done:
		err = target.err
	case <-ctx.Done():
	}
	if err = cmp.Or(ctx.Err(), err); err != nil {
		target.copies.Done()
		return nil, err
	}
	return target.copies.Done, nil
}

// peerTargetError returns why the agent of the dialogue from cannot
// consult the agent of the dialogue d, or nil when it can: d must not be
// from. An archived dialogue, such as one the conversation index of a
// compaction summary names, can be consulted.
func peerTargetError(d dialoguemanager.DialogueHeader, from string) error {
	switch {
	case d.Private:
		return fmt.Errorf("there is no dialogue %s", d.ID)
	case d.ID == from:
		return fmt.Errorf("%s is your own dialogue", d.ID)
	}
	return nil
}

func archivedDialogue(id string) bool {
	return baseDialogueID(id) != id
}

// Open implements agentools.Peers. It continues the copy of to made for
// a conversation with from, the one last updated, or to itself when it is
// such a copy, unless archived: an archive stays as it is. A sub-agent
// naming no stored dialogue is pointed to the peers it can consult.
func (p *peerHost) Open(ctx context.Context, from, to string) (agentools.PeerConversation, error) {
	return p.open(ctx, from, to, nil)
}

func (p *peerHost) WaitAndOpen(ctx context.Context, from, to string) (agentools.PeerConversation, error) {
	// A first turn might not have stored its dialogue yet.
	release, err := p.h.turns.wait(ctx, from, to)
	if err != nil {
		return nil, err
	}
	peer, err := p.open(ctx, from, to, release)
	if err != nil && release != nil {
		release()
	}
	return peer, err
}

func (p *peerHost) open(ctx context.Context, from, to string, release func()) (agentools.PeerConversation, error) {
	shared := dialoguemanager.SharedStore(p.h.dialogueStore)
	d, err := shared.Get(ctx, to)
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
	if archivedDialogue(to) {
		c.compactRatio = archivedCompactRatio
	}
	if release != nil {
		// A previous copy would not know the turn that just finished.
		c.release = release
		c.system, c.history = agentools.ForkConversation(d.Messages)
	} else if d.ForkOf != "" && d.Peer == from && !archivedDialogue(to) {
		c.copyID = d.ID
	} else {
		if c.copyID, err = p.copyFor(ctx, to, from); err != nil {
			return nil, err
		}
		if c.copyID == "" {
			c.system, c.history = agentools.ForkConversation(d.Messages)
		} else if d, err = shared.Get(ctx, c.copyID); err != nil {
			return nil, fmt.Errorf("get dialogue %s: %w", c.copyID, err)
		}
	}
	// d is now the copy, or the dialogue the first Send copies. Only a
	// dialogue of this workspace can reach its files.
	c.model, c.effort = p.settings(ctx, d)
	ws, ok := d.Workspace()
	c.consultOnly = !ok || !ws.Equal(p.h.cwd)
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
			!archivedDialogue(d.ID) &&
			(found.ID == "" || d.UpdatedAt.After(found.UpdatedAt)) {
			found = d
		}
	}
	return found.ID, nil
}

// settings returns the model and effort the copy of d answers with: those
// the chat of d reopens with, as startChat chooses them. A sub-agent set to
// no model answers on the one it ran on, at the effort the spawner gives a
// sub-agent on it.
func (p *peerHost) settings(ctx context.Context, d dialoguemanager.Dialogue) (string, llmapi.ReasoningEffort) {
	o := d.Overrides
	if d.SubAgent && o.Model == "" {
		return p.model(ctx, d.Model), o.Effort
	}
	entry, err := llmarg.Resolve(ctx, p.h.llmSvc, cmp.Or(o.Model, p.h.defaultModel))
	if err != nil {
		entry, err = llmarg.Resolve(ctx, p.h.llmSvc, p.h.defaultModel)
	}
	if err != nil {
		return p.h.defaultModel, o.Effort
	}
	return llmarg.Qualify(entry), p.effort(entry, o.Effort)
}

// effort returns the effort a chat on entry runs at when it is set to
// chosen. The agent it is given to runs on the model's name, which has
// lost the effort of the alias entry may have been resolved from.
func (p *peerHost) effort(entry llmapi.ModelEntry, chosen llmapi.ReasoningEffort) llmapi.ReasoningEffort {
	return llm.Effort(entry, cmp.Or(chosen, p.h.getDefaultEffort()))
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

// Invite implements agentools.Peers. The invited agent's chat is a new
// chat of this workspace that records from as its peer. Its first message
// points it to a transcript of the conversation ctx carries, written to
// the data directory of the workspace host, where its tools read, and
// comes with a read of the transcript's latest part, so the agent can read
// on.
func (p *peerHost) Invite(ctx context.Context, from, model string) (agentools.PeerConversation, error) {
	if p.h.transcriptsDir == "" {
		return nil, errors.New("this workspace has no data directory for the transcript of your conversation")
	}
	entry, err := llmarg.Resolve(ctx, p.h.llmSvc, model)
	if err != nil {
		return nil, err
	}
	id := dialoguemanager.GenerateUniqueID(ctx, p.h.dialogueStore, "")
	c := &invitedConversation{
		spawner:    p.spawner,
		from:       from,
		id:         id,
		model:      llmarg.Qualify(entry),
		effort:     p.effort(entry, ""),
		transcript: path.Join(p.h.transcriptsDir, id+".md"),
	}
	_, history := agentools.ForkConversation(agent.Conversation(ctx))
	lines, sections := transcript(from, history)
	if err := p.writeFile(c.transcript, strings.Join(lines, "\n")); err != nil {
		return nil, fmt.Errorf("write the transcript for %s: %w", id, err)
	}
	c.read = transcriptRead(c.transcript, lines, sections)
	err = p.h.dialogueStore.Create(ctx, dialoguemanager.Dialogue{
		ID:           id,
		AgentID:      chatAgentID,
		Model:        c.model,
		WorkspaceURI: p.h.cwd.String(),
		Overrides:    dialoguemanager.Overrides{Model: overrideModel(model, p.h.defaultModel, entry)},
		Peer:         from,
		Messages: []llmapi.Message{{
			Role: llmapi.RoleSystem, Content: p.h.systemPrompt + agent.ProviderToolAddendum(entry.Provider),
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("create dialogue %s: %w", id, err)
	}
	return c, nil
}

func (p *peerHost) writeFile(name, content string) error {
	if err := p.h.fs.MkdirAll(path.Dir(name), 0o700); err != nil {
		return err
	}
	f, err := p.h.fs.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, content); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// peerConversation is a conversation of the agent of the dialogue from
// with a copy of the agent of the dialogue to.
type peerConversation struct {
	spawner  peerSpawner
	from, to string
	model    string
	effort   llmapi.ReasoningEffort
	// consultOnly is set for the copy of a dialogue of another workspace,
	// which gets neither the tools nor the project instructions of this
	// one.
	consultOnly bool
	// compactRatio is the RunRequest.AutoCompactRatio of the copy's turns.
	// An archived conversation was often compacted for being nearly full,
	// and its copy must not compact it again before it answers.
	compactRatio float64
	// copyID is the copy's dialogue, once known.
	copyID string
	// system and history seed the copy the first Send makes.
	system  string
	history []llmapi.Message
	// release lets a temporary source dialogue be deleted once copied.
	release func()
	// shared is what the next Send gives the copy.
	shared grant
}

// grant is documents of the dialogue from to give the other agent of a
// conversation with its next turn.
type grant struct {
	from string
	ids  []string
}

// take sets req to give the documents of g, once.
func (g *grant) take(req *agent.RunRequest) {
	if len(g.ids) > 0 {
		req.Documents, req.GrantFrom = g.ids, g.from
		*g = grant{}
	}
}

// Share implements agentools.DocumentSharer.
func (c *peerConversation) Share(from string, ids []string) { c.shared = grant{from: from, ids: ids} }

// Send implements agentools.PeerConversation. The copy runs as a turn of
// the caller, whose cancellation ends it and whose chat shows its prompts.
func (c *peerConversation) Send(ctx context.Context, text string) (iterator.Iterator[agent.Event], error) {
	defer c.releaseSource()
	tools := agentools.NoPeers
	if c.consultOnly {
		tools = consultTools
	}
	req := agent.RunRequest{
		Label:                   c.from,
		Model:                   c.model,
		Effort:                  c.effort,
		Message:                 agentools.PeerMessage(c.from, text, c.consultOnly),
		DisplayMessage:          text,
		Sender:                  agent.PeerSender(c.from),
		Tools:                   tools,
		OmitProjectInstructions: c.consultOnly,
		AutoCompactRatio:        c.compactRatio,
		Cleanup:                 "keep",
	}
	if c.copyID == "" {
		req.SystemPrompt, req.InitialMessages = c.system, c.history
		req.ForkOf, req.Peer = c.to, c.from
	} else {
		req.DialogueID = c.copyID
	}
	c.shared.take(&req)
	handle, err := c.spawner.Run(ctx, req)
	if err != nil {
		return nil, err
	}
	c.copyID = handle.DialogueID
	return handle.Events, nil
}

// Dialogue implements agentools.PeerConversation.
func (c *peerConversation) Dialogue() string {
	return c.copyID
}

// ConsultOnly implements agentools.PeerConversation.
func (c *peerConversation) ConsultOnly() bool {
	return c.consultOnly
}

func (c *peerConversation) releaseSource() {
	if c.release != nil {
		c.release()
		c.release = nil
	}
}

// Close also releases the source if the call ended before the first Send.
func (c *peerConversation) Close() { c.releaseSource() }

// invitedConversation is a conversation of the agent of the dialogue from
// with an agent invited in the chat id.
type invitedConversation struct {
	spawner         peerSpawner
	from, id, model string
	effort          llmapi.ReasoningEffort
	// transcript is the path of the transcript of the conversation of
	// from, and read the read of its latest part that the first message
	// comes with.
	transcript string
	read       agent.ToolCallResult
	invited    bool
	shared     grant
}

// Share implements agentools.DocumentSharer.
func (c *invitedConversation) Share(from string, ids []string) {
	c.shared = grant{from: from, ids: ids}
}

// Send implements agentools.PeerConversation. The invited agent runs as a
// turn of the caller, whose cancellation ends it and whose chat shows its
// prompts.
func (c *invitedConversation) Send(ctx context.Context, text string) (iterator.Iterator[agent.Event], error) {
	req := agent.RunRequest{
		DialogueID:     c.id,
		Label:          c.from,
		Model:          c.model,
		Effort:         c.effort,
		Message:        agentools.AgentMessage(c.from, text),
		DisplayMessage: text,
		Sender:         agent.PeerSender(c.from),
		Tools:          agentools.NoPeers,
		Cleanup:        "keep",
	}
	if !c.invited {
		req.Message = agentools.InviteMessage(c.from, text, c.transcript)
		req.ToolCallResults = []agent.ToolCallResult{c.read}
	}
	c.shared.take(&req)
	handle, err := c.spawner.Run(ctx, req)
	if err != nil {
		return nil, err
	}
	c.invited = true
	return handle.Events, nil
}

// Dialogue implements agentools.PeerConversation.
func (c *invitedConversation) Dialogue() string {
	return c.id
}

// ConsultOnly implements agentools.PeerConversation.
func (c *invitedConversation) ConsultOnly() bool {
	return false
}

// Close implements agentools.PeerConversation.
func (c *invitedConversation) Close() {}

const (
	// transcriptPageLines and transcriptPageBytes bound the part of a
	// transcript that an invited agent is first given.
	transcriptPageLines = 400
	transcriptPageBytes = 32 << 10
)

// transcript renders messages, the conversation of the agent of the
// dialogue id, as markdown for another agent to read, with a section per
// message, oldest first. It returns the document's lines and the indexes
// of those that start a section.
func transcript(id string, messages []llmapi.Message) (lines []string, sections []int) {
	toolNames := make(map[string]string)
	for _, m := range messages {
		for _, tc := range m.ToolCalls {
			toolNames[tc.ID] = tc.Function.Name
		}
	}
	add := func(section string) {
		lines = append(lines, strings.Split(section, "\n")...)
	}
	add(fmt.Sprintf("# Conversation of %[1]s\n\nThe conversation of the Rune agent of %[1]s, "+
		"oldest message first: the messages it was sent, its own, the tools it called and "+
		"their results.\n", id))
	for _, m := range messages {
		var b strings.Builder
		switch m.Role {
		case llmapi.RoleUser:
			if from, ok := agent.PeerFromSender(m.Name); ok {
				fmt.Fprintf(&b, "## Agent of %s\n\n", from)
			} else {
				b.WriteString("## User\n\n")
			}
			b.WriteString(messageText(m))
			b.WriteString("\n")
		case llmapi.RoleAssistant:
			b.WriteString("## Assistant\n\n")
			if m.Content != "" {
				b.WriteString(m.Content)
				b.WriteString("\n\n")
			}
			for _, tc := range m.ToolCalls {
				fmt.Fprintf(&b, "Tool call `%s`:\n\n", tc.Function.Name)
				writePreviewCode(&b, "json", indentJSON(tc.Function.Arguments))
			}
		case llmapi.RoleTool:
			fmt.Fprintf(&b, "## Result of `%s`\n\n", cmp.Or(m.Name, toolNames[m.ToolCallID], "a tool"))
			writePreviewCode(&b, "text", messageText(m))
		default:
			continue
		}
		sections = append(sections, len(lines))
		add(strings.TrimRight(b.String(), "\n") + "\n")
	}
	return lines, sections
}

// messageText returns the text of m that its model read, with its images
// marked.
func messageText(m llmapi.Message) string {
	if len(m.MultiContent) == 0 {
		return m.Content
	}
	parts := make([]string, 0, len(m.MultiContent))
	for _, p := range m.MultiContent {
		if p.Type == llmapi.ContentPartTypeText {
			parts = append(parts, p.Text)
		} else {
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n\n")
}

func indentJSON(s string) string {
	var v any
	if json.Unmarshal([]byte(s), &v) != nil {
		return s
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return s
	}
	return string(b)
}

// transcriptRead returns a read_file call of the latest part of the
// transcript lines at name, and its result as the tool returns it: from
// the earliest section that fits in a page, or the page's lines when the
// last section does not.
func transcriptRead(name string, lines []string, sections []int) agent.ToolCallResult {
	start, size := len(lines), 0
	for start > 0 && len(lines)-start < transcriptPageLines {
		size += min(len(lines[start-1]), agent.DefaultMaxLineBytes) + 1
		if size > transcriptPageBytes {
			break
		}
		start--
	}
	if i, _ := slices.BinarySearch(sections, start); start > 0 && i < len(sections) {
		start = sections[i]
	}
	start = min(start, len(lines)-1)
	var b strings.Builder
	for i := start; i < len(lines); i++ {
		fmt.Fprintf(&b, "L%d: %s\n", i+1, agent.TruncateLine(lines[i], agent.DefaultMaxLineBytes))
	}
	args, _ := json.Marshal(map[string]any{"path": name, "offset": start + 1, "limit": len(lines) - start})
	return agent.ToolCallResult{ToolName: "read_file", Arguments: string(args), Content: b.String()}
}
