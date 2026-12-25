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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
)

func TestConversationCompleter(t *testing.T) {
	cwd := dirURI("/workspace")
	now := time.Now()
	chat := func(id string, age time.Duration) dialoguemanager.Dialogue {
		return dialoguemanager.Dialogue{ID: id, WorkspaceURI: cwd.String(), UpdatedAt: now.Add(-age)}
	}
	farChat := func(id string, age time.Duration) dialoguemanager.Dialogue {
		d := chat(id, age)
		d.WorkspaceURI = dirURI("/elsewhere").String()
		return d
	}
	copyOf := func(d dialoguemanager.Dialogue, forkOf string) dialoguemanager.Dialogue {
		d.ForkOf = forkOf
		return d
	}
	store := newMemDialogueStore()
	for _, d := range []dialoguemanager.Dialogue{
		chat("old-chat", time.Hour),
		chat("new-chat", time.Minute),
		copyOf(chat("new-chat-fork", 0), "new-chat"),
		chat("shown-chat", 2*time.Hour),
		chat("detached-chat", 3*time.Hour),
		chat(peerFromID, 0),
		{ID: "sub-agent-explore-1", WorkspaceURI: cwd.String(), SubAgent: true},
		chat("old-chat-archived-1", 0),
		farChat("far-old", time.Hour),
		farChat("far-new", time.Minute),
		copyOf(farChat("far-new-fork", 0), "far-new"),
		{ID: "legacy-chat", UpdatedAt: now.Add(-time.Second)},
	} {
		require.NoError(t, store.Create(t.Context(), d))
	}
	h := &aiEditorHandler{cwd: cwd, dialogueStore: store, llmSvc: llmtest.New([]llmapi.ModelEntry{
		{Provider: "acme", Name: "m2"}, {Provider: "acme", Name: "m1"},
	})}
	shown := &chatSession{id: "shown-chat", views: []*chatView{{}}}
	h.openChats.Store(shown.id, shown)
	h.openChats.Store("detached-chat", &chatSession{id: "detached-chat"})
	c := &conversationCompleter{h: h, id: peerFromID}

	it, err := c.Candidates(t.Context(), "")
	require.NoError(t, err)
	got, err := iterator.ToSlice(t.Context(), it)
	require.NoError(t, err)
	icon := string(dialoguetui.ConversationIcon) + " "
	model := string(dialoguetui.ModelIcon) + " "
	assert.Equal(t, []string{
		icon + "detached-chat", icon + "shown-chat",
		icon + "new-chat", icon + "old-chat", icon + "new-chat-fork",
		icon + "legacy-chat", icon + "far-new", icon + "far-old", icon + "far-new-fork",
		model + "acme/m2", model + "acme/m1",
	}, got, "the agents of running chats first, then this workspace's, then the rest, each lot "+
		"originals before copies and the most recently updated first, never this chat's, "+
		"sub-agents' or archives'; then the models of the catalog")

	tests := []struct {
		candidate string
		want      dialoguetui.Attachment
		ok        bool
	}{
		{candidate: icon + "new-chat", want: dialoguetui.NewConversationAttachment("new-chat"), ok: true},
		{candidate: model + "acme/m2", want: dialoguetui.NewModelAttachment("acme/m2"), ok: true},
		{candidate: icon},
		{candidate: model},
		{candidate: string(dialoguetui.SymbolIcon) + " new-chat"},
	}
	for _, tt := range tests {
		t.Run(tt.candidate, func(t *testing.T) {
			a, ok := c.Resolve(tt.candidate)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, a)
		})
	}
}
