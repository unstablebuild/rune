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
	"testing"

	"github.com/stretchr/testify/assert"
	"unstable.build/rune/cmd/rune-agent/agent"
)

type fakeSiblings struct {
	parent string
	peers  []agent.PeerAgent
	asked  string
}

func (f *fakeSiblings) Siblings(id string) (string, []agent.PeerAgent) {
	f.asked = id
	return f.parent, f.peers
}

func TestListPeers(t *testing.T) {
	tests := []struct {
		name     string
		siblings fakeSiblings
		want     string
	}{
		{
			name: "peers",
			siblings: fakeSiblings{parent: "quiet-owl", peers: []agent.PeerAgent{
				{DialogueID: "sub-agent-a", Label: "Review the API", Prompt: "Review it.\nAll of it.", Running: true},
				{DialogueID: "sub-agent-b", Label: "Write docs", Prompt: "Write them."},
			}},
			want: "You were started by quiet-owl.\n\n" +
				"Your peers, the other sub-agents quiet-owl started that ran while you did:\n" +
				"\n<peer id=\"sub-agent-a\" status=\"running\">\n<description>Review the API</description>\n" +
				"<prompt>\nReview it.\nAll of it.\n</prompt>\n</peer>\n" +
				"\n<peer id=\"sub-agent-b\" status=\"finished\">\n<description>Write docs</description>\n" +
				"<prompt>\nWrite them.\n</prompt>\n</peer>\n",
		},
		{
			name:     "no peers",
			siblings: fakeSiblings{parent: "quiet-owl"},
			want: "You were started by quiet-owl.\n\n" +
				"You have no peers: quiet-owl started no other sub-agent that ran while you did.",
		},
		{
			name: "no parent",
			want: "You were not started by another agent, so you have no peers.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := NewListPeers(&tt.siblings)
			res := tool.Execute(agent.WithDialogueID(t.Context(), "sub-agent-c"), `{}`)
			assert.False(t, res.IsError)
			assert.Equal(t, tt.want, res.Content)
			assert.Equal(t, "sub-agent-c", tt.siblings.asked)
		})
	}
}
