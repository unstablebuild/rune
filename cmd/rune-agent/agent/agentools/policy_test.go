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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"unstable.build/rune/cmd/rune-agent/agent"
)

func TestPolicyTool(t *testing.T) {
	for _, tc := range []struct {
		name        string
		args        string
		host        fakePolicyHost
		want        string
		wantSources []string
		isError     bool
	}{
		{
			name: "show the default",
			args: `{"action":"show","source":null}`,
			want: "v0: the default policy is active.\n\n" + agent.PolicyReference,
		},
		{
			name: "show a version",
			args: `{"action":"show","source":null}`,
			host: fakePolicyHost{version: 2, source: "def revise(s):\n    return False\n"},
			want: "Active policy v2:\n```python\ndef revise(s):\n    return False\n```\n\n" + agent.PolicyReference,
		},
		{
			name:        "load stages the next version",
			args:        `{"action":"load","source":"def should_compact(s):\n    return False\n"}`,
			host:        fakePolicyHost{version: 2},
			want:        "staged v3 (hooks: should_compact); applies after this tool batch",
			wantSources: []string{"def should_compact(s):\n    return False\n"},
		},
		{
			name:        "a rejection returns the counterexample",
			args:        `{"action":"load","source":"x"}`,
			host:        fakePolicyHost{err: errors.New("rule I3 fails: a Run refuses at most 2 stops")},
			want:        "error: policy rejected: rule I3 fails: a Run refuses at most 2 stops",
			wantSources: []string{"x"},
			isError:     true,
		},
		{
			name:    "load needs source",
			args:    `{"action":"load","source":null}`,
			want:    "error: load needs source",
			isError: true,
		},
		{
			name:    "an unknown action",
			args:    `{"action":"drop","source":null}`,
			want:    `error: unknown action "drop"; use show or load`,
			isError: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newPolicy().Execute(agent.WithPolicyHost(t.Context(), &tc.host), tc.args)
			assert.Equal(t, tc.isError, r.IsError)
			assert.Equal(t, tc.want, r.Content)
			assert.Equal(t, tc.wantSources, tc.host.sources)
		})
	}

	r := newPolicy().Execute(t.Context(), `{"action":"show","source":null}`)
	assert.True(t, r.IsError)
	assert.Contains(t, r.Content, "not available")
}
