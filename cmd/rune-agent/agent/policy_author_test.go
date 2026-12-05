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

package agent

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"go.starlark.net/starlark"
	"unstable.build/rune/internal/llm/turnpolicy"
)

func TestAuthorPolicy(t *testing.T) {
	refuse := "def allow_stop(s):\n    return False\n"
	low := "def choose_effort(s):\n    return LOW\n"
	for _, tc := range []struct {
		name      string
		current   string
		responses []mockResponse
		wantHooks []string
		wantErr   error
		wantNotes []string // tool results and nudges sent back, in order
	}{
		{
			name:      "the first submission passes",
			responses: []mockResponse{submitResponse("a1", low)},
			wantHooks: []string{turnpolicy.HookChooseEffort},
		},
		{
			name:      "a counterexample goes back for repair",
			responses: []mockResponse{submitResponse("a1", refuse), submitResponse("a2", low)},
			wantHooks: []string{turnpolicy.HookChooseEffort},
			wantNotes: []string{"Rejected: rule I3 fails"},
		},
		{
			name:      "a reply without a submission is asked again",
			responses: []mockResponse{stopResponse("thinking"), submitResponse("a1", low)},
			wantHooks: []string{turnpolicy.HookChooseEffort},
			wantNotes: []string{"Submit the policy with the submit_policy tool."},
		},
		{
			name:      "a submission keeps the hooks it leaves out",
			current:   low,
			responses: []mockResponse{submitResponse("a1", "def revise(s):\n    return s.consecutive_errors > 3\n")},
			wantHooks: []string{turnpolicy.HookChooseEffort, turnpolicy.HookRevise},
		},
		{
			name: "no submission passes within the rounds",
			responses: []mockResponse{
				submitResponse("a1", refuse), submitResponse("a2", refuse),
				submitResponse("a3", refuse), submitResponse("a4", refuse),
			},
			wantErr: ErrNoPolicy,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &mockService{responses: tc.responses}
			req := AuthorRequest{Task: "fix the build", Digest: "Why now: testing."}
			if tc.current != "" {
				req.Current = mustTurnPolicy(t, tc.current)
			}
			src, err := AuthorPolicy(t.Context(), svc, llmapi.ModelEntry{}, req)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.ErrorContains(t, err, "rule I3 fails")
				assert.Equal(t, maxAuthorRounds, svc.getCallCount())
				return
			}
			require.NoError(t, err)
			p, err := turnpolicy.Compile("got.star", src)
			require.NoError(t, err)
			assert.Equal(t, tc.wantHooks, p.Defined())

			first := svc.requests[0].Messages
			require.Len(t, first, 2)
			assert.Contains(t, first[0].Content, PolicyReference)
			assert.Contains(t, first[1].Content, "fix the build")
			assert.Contains(t, first[1].Content, "Why now: testing.")

			last := svc.requests[len(svc.requests)-1].Messages
			var notes []string
			for _, m := range last[2:] {
				if m.Role == llmapi.RoleTool || m.Role == llmapi.RoleUser {
					notes = append(notes, m.Content)
				}
			}
			require.Len(t, notes, len(tc.wantNotes))
			for i, want := range tc.wantNotes {
				assert.True(t, strings.HasPrefix(notes[i], want), "note %d: %q", i, notes[i])
			}
		})
	}
}

func TestPolicyReference(t *testing.T) {
	var want []string
	for _, hook := range turnpolicy.Hooks {
		want = append(want, "`"+hook+"(")
	}
	for _, v := range []starlark.Value{
		turnpolicy.StateValue(turnpolicy.State{}),
		turnpolicy.StepValue(turnpolicy.Step{}),
		turnpolicy.OutputValue(turnpolicy.Output{}),
	} {
		for _, field := range v.(starlark.HasAttrs).AttrNames() {
			want = append(want, "`"+field+"`")
		}
	}
	for name := range turnpolicy.Constants() {
		want = append(want, "`"+name+"`")
	}
	for _, w := range want {
		assert.True(t, strings.Contains(PolicyReference, w), "the reference does not document %s", w)
	}

	m := regexp.MustCompile("(?s)```python\n(.*?)```").FindStringSubmatch(PolicyReference)
	require.NotNil(t, m, "the reference has an example policy")
	p, err := turnpolicy.Compile("example.star", m[1])
	require.NoError(t, err)
	assert.Nil(t, turnpolicy.Check(p, turnpolicy.Default{}, nil), "the example passes the check")
}
