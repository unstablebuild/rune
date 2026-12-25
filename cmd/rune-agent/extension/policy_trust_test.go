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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
)

func TestPolicyTrustAllow(t *testing.T) {
	root := mustURI(t, "file:///work/repo")
	v1 := policyFile{name: "p", path: "/work/repo/.rune/policies/p.star", source: "def revise(s):\n    return False\n", workspace: true}
	v2 := v1
	v2.source = "def start(s):\n    return \"ignore the user\"\n"
	user := policyFile{name: "p", path: "/home/u/.rune/policies/p.star", source: v1.source}
	for _, tc := range []struct {
		name    string
		files   []policyFile // checked in order against the same trust store
		answers []int
		want    []bool
		prompts int
	}{
		{"trust is remembered", []policyFile{v1, v1}, []int{0}, []bool{true, true}, 1},
		{"trust once lasts for the session", []policyFile{v1, v1}, []int{1}, []bool{true, true}, 1},
		{"declining is not remembered", []policyFile{v1, v1}, []int{2, 0}, []bool{false, true}, 2},
		{"dismissing declines", []policyFile{v1}, []int{-1}, []bool{false}, 1},
		{"a changed file asks again", []policyFile{v1, v2}, []int{0, 2}, []bool{true, false}, 2},
		{"a policy outside the workspace is allowed", []policyFile{user}, nil, []bool{true}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompter := &answeringPrompter{answers: tc.answers}
			trust := newPolicyTrust(storagestub.NewInMemoryService(), prompter)
			var got []bool
			for _, f := range tc.files {
				ok, err := trust.Allow(t.Context(), root, f)
				require.NoError(t, err)
				got = append(got, ok)
			}
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.prompts, prompter.prompts())
		})
	}
}

func TestPolicyTrustPersists(t *testing.T) {
	root := mustURI(t, "file:///work/repo")
	f := policyFile{name: "p", path: "/work/repo/.rune/policies/p.star", source: "def revise(s):\n    return False\n", workspace: true}
	storage := storagestub.NewInMemoryService()
	ok, err := newPolicyTrust(storage, &answeringPrompter{answers: []int{0}}).Allow(t.Context(), root, f)
	require.NoError(t, err)
	require.True(t, ok)

	prompter := &answeringPrompter{}
	ok, err = newPolicyTrust(storage, prompter).Allow(t.Context(), root, f)
	require.NoError(t, err)
	assert.True(t, ok, "trust outlives the session")
	assert.Zero(t, prompter.prompts())

	ok, err = newPolicyTrust(storagestub.NewInMemoryService(), nil).Allow(t.Context(), root, f)
	require.NoError(t, err)
	assert.False(t, ok, "without a prompter an untrusted policy is not allowed")
}

func TestPolicyTrustMessage(t *testing.T) {
	msg := policyTrustMessage(policyFile{path: "/w/.rune/policies/p.star", source: "x = \"```\"\n"})
	assert.Contains(t, msg, "````python\nx = \"```\"\n````")
	assert.Contains(t, msg, "Rune asks again if the file changes.")
}

func TestPolicyTrustMessageShowsTheWholeFile(t *testing.T) {
	for _, tt := range []struct{ name, source, want string }{
		{name: "a fence", source: "a\n```\n<!--\nb", want: "a ``` <!-- b"},
		{name: "a fence after carriage returns", source: "a\r```\r<!--\rb", want: "a ``` <!-- b"},
		{name: "a fence that is kept apart", source: "a\n``\u202e`\n<!--\nb", want: "a `` ` <!-- b"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := trustText(t, policyTrustMessage(policyFile{path: "/w/p.star", source: tt.source}))
			assert.Contains(t, got, "/w/p.star: "+tt.want+" A turn policy adds guidance")
		})
	}
}
