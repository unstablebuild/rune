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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
	"unstable.build/rune/internal/debug"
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
	h.fs = testLocalFS{root: t.TempDir()}
	h.transcriptsDir = filepath.Join(t.TempDir(), "transcripts")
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
	spawner.TrackTurn = h.turns.start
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

// inviteTestModels are the models of the tests of invitations: the chats'
// own, and other-model, which they invite.
var inviteTestModels = append(slices.Clone(sessionTestModels), llmapi.ModelEntry{Provider: "test", Name: "other-model"})

// inviteContext returns a context that carries the conversation of the
// agent that invites another, as it calls talk_to_agent.
func inviteContext(ctx context.Context) context.Context {
	return agent.WithConversation(ctx, []llmapi.Message{
		{Role: llmapi.RoleSystem, Content: "owl"},
		{Role: llmapi.RoleUser, Content: "Which name?"},
		{Role: llmapi.RoleAssistant, ToolCalls: []llmapi.ToolCall{{ID: "call-1",
			Function: llmapi.FunctionCall{Name: agent.TalkToAgentToolName}}}},
	})
}

func TestPeerTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var turns peerTurns
		endParent, _ := turns.start("", "parent")
		endChild, _ := turns.start("parent", "child")
		endPeer, copied := turns.start("", "peer")
		wait := func(ctx context.Context) <-chan error {
			result := make(chan error, 1)
			go debug.CapturePanicReport(func() {
				release, err := turns.wait(ctx, "child", "peer")
				assert.Equal(t, err == nil, release != nil)
				if release != nil {
					release()
				}
				result <- err
			})
			return result
		}
		ctx, cancel := context.WithCancel(t.Context())
		first, second := wait(ctx), wait(t.Context())
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-first, context.Canceled)
		synctest.Wait()
		assert.Empty(t, second, "canceling one wait leaves the other waiting")
		_, err := turns.wait(t.Context(), "peer", "parent")
		require.ErrorContains(t, err, "cycle", "parent waits for child, child waits for peer")
		_, err = turns.wait(t.Context(), "peer", "peer")
		require.ErrorContains(t, err, "cycle")
		endPeer(nil)
		endNext, _ := turns.start("", "peer")
		require.NoError(t, <-second, "a later turn does not prolong a wait")
		copied()
		endNext(nil)
		endChild(nil)
		endParent(nil)
		assert.Empty(t, turns.active)
	})
}

func TestWaitAndOpenClosedChat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newPeerTestHandler(t, llmtest.New(sessionTestModels))
		seedChat(t, h, peerToID, "old history")
		s, _ := openBareChat(t, h, peerToID)
		require.NoError(t, s.submit(dialoguetui.SubmitMessage{Text: "work"}))
		host := newTestPeerHost(t, h, peerFromID)
		result := make(chan error, 1)
		go debug.CapturePanicReport(func() {
			peer, err := host.WaitAndOpen(t.Context(), peerFromID, peerToID)
			if peer != nil {
				peer.Close()
			}
			result <- err
		})
		synctest.Wait()
		s.end(sessionEndChatClose)
		require.ErrorIs(t, <-result, errChatClosed, "the last checkpoint is not a finished turn")
	})
}

func TestWaitAndOpenBeforeSubAgentDeletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := llmtest.New(sessionTestModels,
			llmtest.Response{Chunks: []string{"Tests passed."}}, llmtest.Response{Chunks: []string{"All green."}})
		h := newPeerTestHandler(t, svc)
		host := newTestPeerHost(t, h, peerFromID)
		ctx := agent.WithCurrentModel(t.Context(), sessionTestModels[0])
		child, err := host.spawner.Run(ctx, agent.RunRequest{Message: "Test it.", Cleanup: "delete"})
		require.NoError(t, err)
		var peer agentools.PeerConversation
		var openErr error
		go debug.CapturePanicReport(func() {
			peer, openErr = host.WaitAndOpen(ctx, peerFromID, child.DialogueID)
		})
		synctest.Wait()
		for {
			if _, ok := child.Events.Next(ctx); !ok {
				break
			}
		}
		synctest.Wait()
		require.NoError(t, openErr)
		require.NotNil(t, peer)
		defer peer.Close()
		closed := make(chan error, 1)
		go debug.CapturePanicReport(func() { closed <- child.Events.Close() })
		synctest.Wait()
		_, err = h.dialogueStore.Get(ctx, child.DialogueID)
		assert.NoError(t, err, "the first Send still needs the original's metadata and documents")
		events, err := peer.Send(ctx, "How did it go?")
		require.NoError(t, err)
		require.NoError(t, <-closed, "cleanup should not wait for inference on the copy")
		_, err = h.dialogueStore.Get(ctx, child.DialogueID)
		assert.ErrorIs(t, err, storageapi.ErrNotFound)
		assert.Equal(t, "All green.", drainTurn(t, events))
		assert.Contains(t, svc.Requests()[1].Request.Messages, llmapi.Message{Role: llmapi.RoleAssistant, Content: "Tests passed."})
	})
}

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
			name: "archived",
			d:    dialoguemanager.DialogueHeader{ID: peerToID + "-archived-2", WorkspaceURI: cwd.String()},
		},
		{
			name: "its own archive",
			d:    dialoguemanager.DialogueHeader{ID: peerFromID + "-archived", WorkspaceURI: cwd.String()},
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
		{ID: "private-chat", Private: true},
		{ID: peerToID + "-archived", WorkspaceURI: h.cwd.String()},
	} {
		require.NoError(t, h.dialogueStore.Create(t.Context(), d))
	}
	chats, err := (&conversationCompleter{h: h, id: peerFromID}).chats(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, chats, "private-chat")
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
		{name: "archived", to: peerToID + "-archived"},
		{name: "private", to: "private-chat", wantErr: "there is no dialogue private-chat"},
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
			name:     "a private copy is never resumed",
			existing: []dialoguemanager.Dialogue{{ID: "private-copy", Private: true, ForkOf: peerToID, Peer: peerFromID}},
			to:       peerToID,
		},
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
			name:     "naming an archive of a copy made for the caller",
			existing: []dialoguemanager.Dialogue{copyOf(peerToID+"-fork-archived", peerToID, peerFromID, 0)},
			to:       peerToID + "-fork-archived",
		},
		{
			name: "a copy of an archive made for the caller",
			existing: []dialoguemanager.Dialogue{
				{ID: peerToID + "-archived"},
				copyOf(peerToID+"-earlier-with-"+peerFromID, peerToID+"-archived", peerFromID, 0),
			},
			to:   peerToID + "-archived",
			want: peerToID + "-earlier-with-" + peerFromID,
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
			host := newTestPeerHost(t, h, peerFromID)
			for _, open := range []func(context.Context, string, string) (agentools.PeerConversation, error){
				host.Open, host.WaitAndOpen,
			} {
				conv, err := open(t.Context(), peerFromID, tt.to)
				require.NoError(t, err)
				assert.Equal(t, tt.want, conv.Dialogue())
				conv.Close()
			}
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
	wsTools := []string{"bash", "list_conversations", "read_file", "web_search"}
	tests := []struct {
		name string
		// workspace is the workspace of the chat consulted.
		workspace string
		// model is the model the chat consulted was stored with, and
		// overrides the model and effort it is set to.
		model     string
		overrides dialoguemanager.Overrides
		subAgent  bool
		// defaultEffort is the effort of new chats.
		defaultEffort    llmapi.ReasoningEffort
		wantModel        string
		wantEffort       llmapi.ReasoningEffort
		wantInstructions bool
		wantTools        []string
	}{
		{
			name: "a chat of the workspace", workspace: "/workspace", wantModel: "test-model", wantInstructions: true,
			wantTools: wsTools,
		},
		{
			name: "a chat of another workspace", workspace: "/elsewhere", wantModel: "test-model",
			wantTools: []string{"list_conversations", "web_search"},
		},
		{name: "a chat set to another model", workspace: "/workspace", model: "test-model",
			overrides: dialoguemanager.Overrides{Model: "test/other-model"}, wantModel: "other-model",
			wantInstructions: true, wantTools: wsTools},
		{name: "a chat set to no model follows the default", workspace: "/workspace", model: "other-model",
			wantModel: "test-model", wantInstructions: true, wantTools: wsTools},
		{name: "a chat set to a model that is gone", workspace: "/workspace",
			overrides: dialoguemanager.Overrides{Model: "test/gone-model", Effort: llmapi.ReasoningEffortLow},
			wantModel: "test-model", wantEffort: llmapi.ReasoningEffortLow, wantInstructions: true, wantTools: wsTools},
		{name: "a chat set to an effort", workspace: "/workspace",
			overrides: dialoguemanager.Overrides{Effort: llmapi.ReasoningEffortLow}, defaultEffort: llmapi.ReasoningEffortMedium,
			wantModel: "test-model", wantEffort: llmapi.ReasoningEffortLow, wantInstructions: true, wantTools: wsTools},
		{name: "a chat set to no effort runs at the default one", workspace: "/workspace",
			defaultEffort: llmapi.ReasoningEffortMedium,
			wantModel:     "test-model", wantEffort: llmapi.ReasoningEffortMedium, wantInstructions: true, wantTools: wsTools},
		{name: "a sub-agent on another model", workspace: "/workspace", model: "other-model", subAgent: true,
			defaultEffort: llmapi.ReasoningEffortMedium,
			wantModel:     "other-model", wantInstructions: true, wantTools: wsTools},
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
			h.defaultEffort = tt.defaultEffort
			history := []llmapi.Message{
				{Role: llmapi.RoleSystem, Content: "fox"},
				{Role: llmapi.RoleUser, Content: "We need a name for X."},
				{Role: llmapi.RoleAssistant, Content: "Noted."},
			}
			require.NoError(t, h.dialogueStore.Create(t.Context(), dialoguemanager.Dialogue{
				ID: peerToID, WorkspaceURI: dirURI(tt.workspace).String(), Model: tt.model,
				Overrides: tt.overrides, SubAgent: tt.subAgent, Messages: history,
			}))
			p := newTestPeerHost(t, h, peerFromID)
			conv, err := p.Open(t.Context(), peerFromID, peerToID)
			require.NoError(t, err)
			assert.Empty(t, conv.Dialogue())
			consultOnly := !tt.wantInstructions
			assert.Equal(t, consultOnly, conv.ConsultOnly())

			events, err := conv.Send(t.Context(), "Pick a name.")
			require.NoError(t, err)
			assert.Equal(t, "How about owl?", drainTurn(t, events))
			copyID := conv.Dialogue()
			assert.Equal(t, peerToID+"-with-"+peerFromID, copyID)
			events, err = conv.Send(t.Context(), "Owl it is.")
			require.NoError(t, err)
			assert.Equal(t, "Glad we agree.", drainTurn(t, events))
			assert.Equal(t, copyID, conv.Dialogue(), "the copy carries the whole conversation")
			conv.Close()

			again, err := p.Open(t.Context(), peerFromID, peerToID)
			require.NoError(t, err)
			assert.Equal(t, copyID, again.Dialogue(), "a later conversation continues the copy")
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
				assert.Equal(t, tt.wantEffort, req.Request.ReasoningEffort)
				assert.Equal(t, tt.wantTools, requestTools(req.Request),
					"only the copy of a chat of this workspace can reach its files")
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
			assert.Contains(t, modelText(asked), agentools.PeerMessage(peerFromID, "Pick a name.", consultOnly))
			if tt.wantInstructions {
				assert.Contains(t, modelText(asked), "Follow AGENTS.md.")
			} else {
				assert.NotContains(t, modelText(asked), "Follow AGENTS.md.",
					"a chat of another workspace does not get this one's instructions")
			}

			copied, err := h.dialogueStore.Get(t.Context(), copyID)
			require.NoError(t, err)
			assert.Equal(t, tt.subAgent, copied.SubAgent, "a copy of a chat is a chat")
			assert.Equal(t, tt.overrides, copied.Overrides, "the copy is set to what the chat is")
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

func TestPeerHostInvite(t *testing.T) {
	tests := []struct {
		name  string
		model string
		// noDataDir leaves the workspace host without a data directory.
		noDataDir bool
		wantModel string
		wantErr   string
	}{
		{name: "a model", model: "test/other-model", wantModel: "test/other-model"},
		{name: "a model's bare name", model: "other-model", wantModel: "test/other-model"},
		{name: "an unknown model", model: "test/gone-model", wantErr: `model "test/gone-model" is not available`},
		{name: "no data directory", model: "test/other-model", noDataDir: true,
			wantErr: "this workspace has no data directory for the transcript of your conversation"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newPeerTestHandler(t, llmtest.New(inviteTestModels))
			h.systemPrompt = "You are a Rune agent."
			if tt.noDataDir {
				h.transcriptsDir = ""
			}
			conv, err := newTestPeerHost(t, h, peerFromID).Invite(inviteContext(t.Context()), peerFromID, tt.model)
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				if h.transcriptsDir != "" {
					entries, _ := os.ReadDir(h.transcriptsDir)
					assert.Empty(t, entries, "no transcript is written")
				}
				list, err := h.dialogueStore.List(t.Context())
				require.NoError(t, err)
				all, err := iterator.ToSlice(t.Context(), list)
				require.NoError(t, err)
				assert.Empty(t, all, "no chat is made")
				return
			}
			require.NoError(t, err)
			defer conv.Close()
			id := conv.Dialogue()
			require.NotEmpty(t, id)
			assert.False(t, conv.ConsultOnly(), "an invited agent has the chats' tools")

			d, err := h.dialogueStore.Get(t.Context(), id)
			require.NoError(t, err)
			assert.Equal(t, tt.wantModel, d.Model)
			assert.Equal(t, dialoguemanager.Overrides{Model: tt.wantModel}, d.Overrides,
				"the user who opens the chat finds the invited model")
			assert.Equal(t, chatAgentID, d.AgentID)
			assert.Equal(t, h.cwd.String(), d.WorkspaceURI)
			assert.False(t, d.SubAgent, "the invited agent's dialogue is a chat")
			assert.Empty(t, d.ForkOf)
			assert.Equal(t, peerFromID, d.Peer)
			assert.Equal(t, []llmapi.Message{{
				Role: llmapi.RoleSystem, Content: "You are a Rune agent." + agent.ProviderToolAddendum("test"),
			}}, d.Messages)
			data, err := os.ReadFile(filepath.Join(h.transcriptsDir, id+".md"))
			require.NoError(t, err)
			assert.Contains(t, string(data), "## User\n\nWhich name?\n")
			assert.NotContains(t, string(data), agent.TalkToAgentToolName, "the call inviting it is not part of it")
		})
	}
}

func TestInvitedConversationAnswersInItsChat(t *testing.T) {
	svc := llmtest.New(inviteTestModels,
		llmtest.Response{Chunks: []string{"Use owl."}},
		llmtest.Response{Chunks: []string{"Sure."}},
	)
	h := newPeerTestHandler(t, svc)
	h.systemPrompt = "You are a Rune agent."
	conv, err := newTestPeerHost(t, h, peerFromID).Invite(inviteContext(t.Context()), peerFromID, "test/other-model")
	require.NoError(t, err)
	id := conv.Dialogue()
	events, err := conv.Send(t.Context(), "Pick a name.")
	require.NoError(t, err)
	assert.Equal(t, "Use owl.", drainTurn(t, events))
	events, err = conv.Send(t.Context(), "Owl it is.")
	require.NoError(t, err)
	assert.Equal(t, "Sure.", drainTurn(t, events))
	assert.Equal(t, id, conv.Dialogue(), "the invited agent answers in its chat")
	conv.Close()

	requests := svc.Requests()
	require.Len(t, requests, 2)
	for _, req := range requests {
		assert.Equal(t, "other-model", req.Model.Name)
		assert.Equal(t, []string{"bash", "list_conversations", "read_file", "web_search"}, requestTools(req.Request),
			"the invited agent has the chats' tools")
	}
	path := filepath.Join(h.transcriptsDir, id+".md")
	first := requests[0].Request.Messages
	require.GreaterOrEqual(t, len(first), 4)
	assert.Equal(t, "You are a Rune agent.", first[0].Content)
	invite, call, read := first[len(first)-3], first[len(first)-2], first[len(first)-1]
	assert.Equal(t, "agent:quiet-owl", invite.Name)
	assert.Contains(t, modelText(invite), agentools.InviteMessage(peerFromID, "Pick a name.", path))
	assert.Contains(t, modelText(invite), "Follow AGENTS.md.")
	require.Len(t, call.ToolCalls, 1)
	assert.Equal(t, "read_file", call.ToolCalls[0].Function.Name)
	var args struct {
		Path          string
		Offset, Limit int
	}
	require.NoError(t, json.Unmarshal([]byte(call.ToolCalls[0].Function.Arguments), &args))
	assert.Equal(t, path, args.Path)
	assert.Equal(t, 1, args.Offset, "a short transcript is read whole")
	assert.Equal(t, llmapi.RoleTool, read.Role)
	assert.True(t, strings.HasPrefix(read.Content, "L1: # Conversation of quiet-owl\n"), read.Content)
	assert.Contains(t, read.Content, ": Which name?\n")
	second := requests[1].Request.Messages
	assert.Contains(t, modelText(second[len(second)-1]), agentools.AgentMessage(peerFromID, "Owl it is."))

	d, err := h.dialogueStore.Get(t.Context(), id)
	require.NoError(t, err)
	var got []string
	for _, m := range d.Messages[1:] {
		got = append(got, string(m.Role)+" "+m.Name+": "+m.Content)
	}
	assert.Equal(t, []string{
		"user agent:quiet-owl: Pick a name.",
		"assistant : ",
		"tool read_file: " + read.Content,
		"assistant : Use owl.",
		"user agent:quiet-owl: Owl it is.",
		"assistant : Sure.",
	}, got)
	_, running := h.runningChat(id)
	assert.False(t, running)
}

func TestInvitedConversationRunsAtTheEffortOfItsChat(t *testing.T) {
	other := llmapi.ModelEntry{Provider: "test", Name: "other-model"}
	for _, tt := range []struct {
		name          string
		model         string
		defaultEffort llmapi.ReasoningEffort
		want          llmapi.ReasoningEffort
	}{
		{name: "a model", model: "test/other-model"},
		{name: "an alias", model: "fast", want: llmapi.ReasoningEffortLow},
		{name: "an alias with a default effort", model: "fast", defaultEffort: llmapi.ReasoningEffortMedium,
			want: llmapi.ReasoningEffortMedium},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := llmtest.New(inviteTestModels, llmtest.Response{Chunks: []string{"Use owl."}})
			svc.SetAlias("fast", withEffort(other, llmapi.ReasoningEffortLow))
			h := newPeerTestHandler(t, svc)
			h.defaultEffort = tt.defaultEffort
			conv, err := newTestPeerHost(t, h, peerFromID).Invite(inviteContext(t.Context()), peerFromID, tt.model)
			require.NoError(t, err)
			defer conv.Close()
			events, err := conv.Send(t.Context(), "Pick a name.")
			require.NoError(t, err)
			assert.Equal(t, "Use owl.", drainTurn(t, events))

			requests := svc.Requests()
			require.Len(t, requests, 1)
			assert.Equal(t, other.Name, requests[0].Model.Name)
			assert.Equal(t, tt.want, requests[0].Request.ReasoningEffort, "it runs as its chat reopens")
		})
	}
}

func TestTranscript(t *testing.T) {
	lines, sections := transcript(peerFromID, []llmapi.Message{
		{Role: llmapi.RoleSystem, Content: "owl"},
		{Role: llmapi.RoleUser, Content: "Name X."},
		{Role: llmapi.RoleUser, Name: agent.PeerSender(peerToID), Content: "Owl?", MultiContent: []llmapi.ContentPart{
			{Type: llmapi.ContentPartTypeText, Text: "<agent-message from=\"rolling-fox\">\nOwl?\n</agent-message>"},
		}},
		{Role: llmapi.RoleAssistant, Content: "Let me check.", ToolCalls: []llmapi.ToolCall{
			{ID: "c1", Function: llmapi.FunctionCall{Name: "bash", Arguments: `{"command":"ls"}`}},
		}},
		{Role: llmapi.RoleTool, ToolCallID: "c1", Content: "a.go\nb.go"},
		{Role: llmapi.RoleUser, MultiContent: []llmapi.ContentPart{
			{Type: llmapi.ContentPartTypeText, Text: "See this."},
			{Type: llmapi.ContentPartTypeImageURL},
		}},
		{Role: llmapi.RoleAssistant, Content: "Owl."},
	})
	want := strings.Join([]string{
		"# Conversation of quiet-owl\n\nThe conversation of the Rune agent of quiet-owl, oldest message " +
			"first: the messages it was sent, its own, the tools it called and their results.\n",
		"## User\n\nName X.\n",
		"## Agent of rolling-fox\n\n<agent-message from=\"rolling-fox\">\nOwl?\n</agent-message>\n",
		"## Assistant\n\nLet me check.\n\nTool call `bash`:\n\n````json\n{\n  \"command\": \"ls\"\n}\n````\n",
		"## Result of `bash`\n\n````text\na.go\nb.go\n````\n",
		"## User\n\nSee this.\n\n[image]\n",
		"## Assistant\n\nOwl.\n",
	}, "\n")
	assert.Equal(t, want, strings.Join(lines, "\n"))
	var headings []string
	for _, i := range sections {
		headings = append(headings, lines[i])
	}
	assert.Equal(t, []string{
		"## User", "## Agent of rolling-fox", "## Assistant", "## Result of `bash`", "## User", "## Assistant",
	}, headings)
}

func TestTranscriptRead(t *testing.T) {
	// doc returns n lines of width bytes, with a section every each lines
	// from first.
	doc := func(n, width, first, each int) ([]string, []int) {
		lines := make([]string, n)
		for i := range lines {
			lines[i] = strings.Repeat("x", width)
		}
		var sections []int
		for i := first; i < n; i += each {
			sections = append(sections, i)
		}
		return lines, sections
	}
	tests := []struct {
		name                  string
		n, width, first, each int
		wantOffset, wantLimit int
	}{
		{name: "a page reads whole", n: 10, width: 1, first: 4, each: 3, wantOffset: 1, wantLimit: 10},
		{name: "from the first section in the page", n: 1000, width: 1, first: 0, each: 130,
			wantOffset: 651, wantLimit: 350},
		{name: "a last section longer than a page", n: 1000, width: 1, first: 4, each: 1000,
			wantOffset: 601, wantLimit: 400},
		{name: "long lines fill the page sooner", n: 100, width: 1000, first: 0, each: 10,
			wantOffset: 41, wantLimit: 60},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lines, sections := doc(tt.n, tt.width, tt.first, tt.each)
			read := transcriptRead("/data/t.md", lines, sections)
			assert.Equal(t, "read_file", read.ToolName)
			assert.JSONEq(t, fmt.Sprintf(`{"path":"/data/t.md","offset":%d,"limit":%d}`, tt.wantOffset, tt.wantLimit),
				read.Arguments)
			got := strings.Split(strings.TrimSuffix(read.Content, "\n"), "\n")
			require.Len(t, got, tt.wantLimit)
			line := agent.TruncateLine(lines[0], agent.DefaultMaxLineBytes)
			assert.Equal(t, fmt.Sprintf("L%d: %s", tt.wantOffset, line), got[0])
			assert.Equal(t, fmt.Sprintf("L%d: %s", tt.n, line), got[len(got)-1])
		})
	}
}
