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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
)

func TestRecall(t *testing.T) {
	outputs := dialoguemanager.NewOutputStore(t.TempDir())
	full := strings.Repeat("a", 10) + strings.Repeat("b", 10)
	require.NoError(t, outputs.Put("d", "c1", full))
	ctx := agent.WithOutputs(agent.WithDialogueID(t.Context(), "d"), outputs)

	for _, tc := range []struct {
		name, args, want string
		isError          bool
	}{
		{"whole output", `{"id":"c1","offset":null,"limit":null}`, full + "\n[bytes 0-20 of 20; end of output]", false},
		{"first page", `{"id":"c1","offset":null,"limit":10}`, strings.Repeat("a", 10) + "\n[bytes 0-10 of 20; next offset=10]", false},
		{"next page", `{"id":"c1","offset":10,"limit":10}`, strings.Repeat("b", 10) + "\n[bytes 10-20 of 20; end of output]", false},
		{"unknown id", `{"id":"c9","offset":null,"limit":null}`, `error: no saved output for id "c9"`, true},
		{"missing id", `{"id":" ","offset":null,"limit":null}`, "error: id is required", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReadOutput().Execute(ctx, tc.args)
			assert.Equal(t, tc.isError, r.IsError)
			assert.Equal(t, tc.want, r.Content)
		})
	}

	r := newReadOutput().Execute(agent.WithDialogueID(t.Context(), "d"), `{"id":"c1","offset":null,"limit":null}`)
	assert.True(t, r.IsError)
	assert.Contains(t, r.Content, "not available")
}
