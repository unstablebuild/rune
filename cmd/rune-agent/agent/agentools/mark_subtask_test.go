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

func TestMarkSubtask(t *testing.T) {
	for _, tc := range []struct {
		name, args, want string
		wantMarks        []string
		isError          bool
	}{
		{"a note", `{"note":" fix the parser "}`, "Subtask started: fix the parser", []string{"fix the parser"}, false},
		{"an empty note", `{"note":"  "}`, "error: note is required", nil, true},
		{"invalid arguments", `{`, "error: invalid arguments: unexpected end of JSON input", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &fakePolicyHost{}
			r := newMarkSubtask().Execute(agent.WithPolicyHost(t.Context(), host), tc.args)
			assert.Equal(t, tc.isError, r.IsError)
			assert.Equal(t, tc.want, r.Content)
			assert.Equal(t, tc.wantMarks, host.marks)
		})
	}

	r := newMarkSubtask().Execute(t.Context(), `{"note":"x"}`)
	assert.True(t, r.IsError)
	assert.Contains(t, r.Content, "not available")
}
