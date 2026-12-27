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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"gopkg.in/yaml.v3"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/audit"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/llm/turnpolicy"
)

func TestReadPolicyConfig(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cfg       map[string]any
		want      policyConfig
		wantNotes []string
	}{
		{
			name: "defaults",
			cfg:  map[string]any{},
			want: policyConfig{author: agent.PolicyAuthorOff, dirs: defaultPolicyDirs},
		},
		{
			name: "author, file and directories",
			cfg: map[string]any{
				"policies": []any{"~/policies"},
				"policy":   map[string]any{"author": " Side ", "file": "long-task"},
			},
			want: policyConfig{author: agent.PolicyAuthorSide, file: "long-task", dirs: []string{"~/policies"}},
		},
		{
			name: "the tool author is opted into",
			cfg:  map[string]any{"policy": map[string]any{"author": "tool"}},
			want: policyConfig{author: agent.PolicyAuthorTool, dirs: defaultPolicyDirs},
		},
		{
			name:      "an unknown author keeps the default",
			cfg:       map[string]any{"policy": map[string]any{"author": "robot"}},
			want:      policyConfig{author: agent.PolicyAuthorOff, dirs: defaultPolicyDirs},
			wantNotes: []string{`policy.author: unknown author "robot", expected tool, side or off`},
		},
		{
			name: "rules in name order; invalid ones are dropped",
			cfg: map[string]any{"policy": map[string]any{"rules": map[string]any{
				"keep-errors": map[string]any{
					"expr": "implies(b.is_error, compact_action(b, s) != DROP)",
					"doc":  "failed steps are never dropped",
				},
				"broken":   map[string]any{"expr": "implies(s.step >"},
				"empty":    map[string]any{"doc": "no expr"},
				"never":    map[string]any{"expr": "not should_compact(s)", "doc": "never compact"},
				"allow":    map[string]any{"expr": "allow_stop(s)"},
				"notamap":  "x",
				"unknowns": map[string]any{"expr": "s.budget > 0"},
			}}},
			want: policyConfig{author: agent.PolicyAuthorOff, dirs: defaultPolicyDirs, rules: []turnpolicy.Rule{
				{Name: "allow", Expr: "allow_stop(s)"},
				{Name: "keep-errors", Expr: "implies(b.is_error, compact_action(b, s) != DROP)",
					Doc: "failed steps are never dropped"},
			}},
			wantNotes: []string{
				"policy.rules.broken: ",
				"policy.rules.empty: expr is required",
				"policy.rules.never conflicts with the default policy, so it is ignored: rule never fails",
				"policy.rules.notamap: must be a map with expr and doc",
				"policy.rules.unknowns conflicts with the default policy",
			},
		},
		{
			name: "the documented example rule",
			cfg: map[string]any{"policy": map[string]any{"rules": map[string]any{
				"keep-failures": map[string]any{
					"expr": "implies(b.is_error and b.age < 10, compact_action(b, s) != DROP)",
					"doc":  "recent failed tool calls are never dropped",
				},
			}}},
			want: policyConfig{author: agent.PolicyAuthorOff, dirs: defaultPolicyDirs, rules: []turnpolicy.Rule{
				{Name: "keep-failures", Expr: "implies(b.is_error and b.age < 10, compact_action(b, s) != DROP)",
					Doc: "recent failed tool calls are never dropped"},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			noti := &capturingNotifications{}
			got := readPolicyConfig(config.MapConfig(tc.cfg), turnpolicy.DefaultCompactRatio, noti)
			assert.Equal(t, tc.want, got)
			notes := noti.captured()
			require.Len(t, notes, len(tc.wantNotes))
			for i, want := range tc.wantNotes {
				assert.Contains(t, notes[i].msg, want)
			}
		})
	}
}

func TestShippedConfigPolicies(t *testing.T) {
	data, err := os.ReadFile(agentYAMLPath)
	require.NoError(t, err)
	var doc struct {
		Extensions struct {
			RuneAgent struct {
				Config map[string]any `yaml:"config"`
			} `yaml:"rune-agent"`
		} `yaml:"extensions"`
	}
	require.NoError(t, yaml.Unmarshal(data, &doc))
	noti := &capturingNotifications{}
	got := readPolicyConfig(config.MapConfig(doc.Extensions.RuneAgent.Config), turnpolicy.DefaultCompactRatio, noti)
	assert.Equal(t, policyConfig{author: agent.PolicyAuthorOff, dirs: []string{".rune/policies", "~/.rune/policies"}}, got)
	assert.Empty(t, noti.captured())
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

// newTestPolicies returns policies for a workspace and a user policies
// directory under a temporary directory.
func newTestPolicies(t *testing.T, prompter *answeringPrompter) (*policies, string, string) {
	t.Helper()
	tmp := t.TempDir()
	ws, user := filepath.Join(tmp, "ws"), filepath.Join(tmp, "user")
	require.NoError(t, os.MkdirAll(ws, 0o755))
	p := &policies{
		cfg:   policyConfig{author: agent.PolicyAuthorTool, dirs: []string{".rune/policies", user}},
		ratio: turnpolicy.DefaultCompactRatio,
		trust: newPolicyTrust(storagestub.NewInMemoryService(), prompter),
		fs:    testLocalFS{root: ws},
		cwd:   mustURI(t, "file://"+ws),
		noti:  &capturingNotifications{},
	}
	return p, ws, user
}

func TestPoliciesFind(t *testing.T) {
	p, ws, user := newTestPolicies(t, nil)
	writeFile(t, filepath.Join(ws, ".rune/policies/a.star"), "# workspace a\n")
	writeFile(t, filepath.Join(user, "a.star"), "# user a\n")
	writeFile(t, filepath.Join(user, "b.star"), "# user b\n")
	writeFile(t, filepath.Join(user, "notes.txt"), "")
	writeFile(t, filepath.Join(ws, "custom/c.star"), "# c\n")

	for _, tc := range []struct {
		ref           string
		wantSource    string
		wantWorkspace bool
		wantErr       string
	}{
		{ref: "a", wantSource: "# workspace a\n", wantWorkspace: true},
		{ref: "b", wantSource: "# user b\n"},
		{ref: "custom/c.star", wantSource: "# c\n", wantWorkspace: true},
		{ref: filepath.Join(user, "b.star"), wantSource: "# user b\n"},
		{ref: "missing", wantErr: `no policy "missing"`},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			f, err := p.find(tc.ref)
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantSource, f.source)
			assert.Equal(t, tc.wantWorkspace, f.workspace)
		})
	}
	assert.Equal(t, []string{"a", "b"}, p.names())
	assert.Nil(t, (*policies)(nil).names())
}

func TestPoliciesLoadStarting(t *testing.T) {
	good := "def choose_effort(s):\n    return LOW\n"
	for _, tc := range []struct {
		name      string
		inUser    bool
		source    string
		answers   []int
		wantStart bool
		wantNote  string
		prompts   int
	}{
		{name: "a user policy loads without asking", inUser: true, source: good, wantStart: true},
		{name: "a trusted workspace policy loads", source: good, answers: []int{0}, wantStart: true, prompts: 1},
		{name: "an untrusted workspace policy does not", source: good, answers: []int{2}, prompts: 1,
			wantNote: "is not trusted"},
		{name: "a policy that fails the check does not", inUser: true,
			source: "def allow_stop(s):\n    return False\n", wantNote: "rule I3 fails"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompter := &answeringPrompter{answers: tc.answers}
			p, ws, user := newTestPolicies(t, prompter)
			dir := filepath.Join(ws, ".rune/policies")
			if tc.inUser {
				dir = user
			}
			writeFile(t, filepath.Join(dir, "start.star"), tc.source)
			p.cfg.file = "start"
			noti := p.noti.(*capturingNotifications)

			p.loadStarting(t.Context())
			assert.Eventually(t, func() bool {
				return (p.starting() != nil) == tc.wantStart && prompter.prompts() == tc.prompts &&
					(tc.wantNote == "" || len(noti.captured()) > 0)
			}, 5*time.Second, 10*time.Millisecond)
			if tc.wantNote != "" {
				assert.Contains(t, noti.captured()[0].msg, tc.wantNote)
			}
		})
	}
}

func TestPoliciesWriteRecordsTrust(t *testing.T) {
	prompter := &answeringPrompter{}
	p, ws, _ := newTestPolicies(t, prompter)
	f, err := p.write(t.Context(), "reflected", "def revise(s):\n    return False\n")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(ws, ".rune/policies/reflected.star"), f.path)

	read, err := p.find("reflected")
	require.NoError(t, err)
	assert.Equal(t, f.source, read.source)
	ok, err := p.trust.Allow(t.Context(), p.cwd, read)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Zero(t, prompter.prompts(), "Rune trusts what it wrote at the user's request")
}

func TestReflectionBrief(t *testing.T) {
	ctx := context.Background()
	cwd := mustURI(t, "file:///work/repo")
	store := newDiskDialogueStore(t)
	auditStore := audit.NewStore(storagestub.NewInMemoryService())
	for _, d := range []dialoguemanager.Dialogue{
		{ID: "mine", WorkspaceURI: cwd.String(), Messages: []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: "sys"},
			{Role: llmapi.RoleUser, Content: "Fix the flaky test\nin pkg/x"},
		}, TurnState: dialoguemanager.TurnState{
			Policy: &dialoguemanager.PolicyRecord{Version: 2, Source: "x", Origin: "tool"},
		}},
		{ID: "foreign", WorkspaceURI: "file:///work/other", Messages: []llmapi.Message{
			{Role: llmapi.RoleUser, Content: "elsewhere"},
		}},
		{ID: "child", WorkspaceURI: cwd.String(), SubAgent: true, Messages: []llmapi.Message{
			{Role: llmapi.RoleUser, Content: "sub-agent work"},
		}},
		{ID: "secret", WorkspaceURI: cwd.String(), Private: true, Messages: []llmapi.Message{
			{Role: llmapi.RoleUser, Content: "private work"},
		}},
	} {
		require.NoError(t, store.Create(ctx, d))
	}
	for _, d := range []audit.Decision{
		{Hook: turnpolicy.HookShouldCompact, Result: "true"},
		{Hook: turnpolicy.HookShouldCompact, Result: "false"},
		{Hook: turnpolicy.HookChooseEffort, Result: "high", Fallback: true, Err: "boom"},
	} {
		auditStore.AppendDecision(ctx, "mine", d)
	}

	tasks, digest, err := reflectionBrief(ctx, store, auditStore, cwd, reflectDialogues)
	require.NoError(t, err)
	assert.Equal(t, "- Fix the flaky test\n", tasks)
	assert.Contains(t, digest, "- mine: 2 messages")
	assert.Contains(t, digest, "turn policy v2 by the agent")
	assert.Contains(t, digest, "compactions the policy asked for: 1")
	assert.Contains(t, digest, "choose_effort failed 1 times")
	assert.NotContains(t, digest, "foreign")
	assert.NotContains(t, digest, "child")
	assert.NotContains(t, digest, "secret")

	_, _, err = reflectionBrief(ctx, store, nil, mustURI(t, "file:///work/empty"), reflectDialogues)
	assert.ErrorContains(t, err, "no chats")
}

func TestDescribePolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    dialoguemanager.PolicyRecord
		want string
	}{
		{"the default", dialoguemanager.PolicyRecord{}, "The default turn policy is active."},
		{"a default version", dialoguemanager.PolicyRecord{Version: 3, Origin: "user"},
			"Turn policy v3: the default policy, set by you."},
		{"a source", dialoguemanager.PolicyRecord{Version: 2, Source: "def revise(s):\n    return True\n", Origin: "side"},
			"Turn policy v2, written by the policy model:\n\n```python\ndef revise(s):\n    return True\n```"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, describePolicy(tc.r))
		})
	}
}
