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
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/cmd/rune-agent/configedit"
)

// memConfig is an in-memory configedit.Getter that stores only
// force_builtin_tools, the only key the grep guard reads.
type memConfig struct {
	hasForce bool
	force    bool
}

func newMemConfig() *memConfig { return &memConfig{} }

func withForce(v bool) *memConfig {
	return &memConfig{hasForce: true, force: v}
}

func (m *memConfig) GetBool(key string) configedit.Bool {
	return configedit.NewBool(func(context.Context) (bool, error) {
		if key == forceBuiltinToolsKey && m.hasForce {
			return m.force, nil
		}
		return false, configedit.ErrNotFound
	})
}

func (m *memConfig) GetInt(string) configedit.Int             { return configedit.Int{} }
func (m *memConfig) GetFloat(string) configedit.Float         { return configedit.Float{} }
func (m *memConfig) GetString(string) configedit.String       { return configedit.String{} }
func (m *memConfig) GetMap(string) configedit.Map             { return configedit.Map{} }
func (m *memConfig) GetSlice(string) configedit.Slice         { return configedit.Slice{} }
func (m *memConfig) GetRune(string) configedit.Rune           { return configedit.Rune{} }
func (m *memConfig) GetColor(string) configedit.Color         { return configedit.Color{} }
func (m *memConfig) GetAttribute(string) configedit.Attribute { return configedit.Attribute{} }
func (m *memConfig) GetConfig(string) configedit.ConfigValue  { return configedit.ConfigValue{} }
func (m *memConfig) Iterate(func(string, any))                {}

func TestBash_force_builtin_tools(t *testing.T) {
	const grepCmd = `{"command": "grep foo .", "description": "search"}`
	const goTestCmd = `{"command": "go test ./...", "description": "tests"}`

	tests := []struct {
		name     string
		cfg      configedit.Getter
		args     string
		rejected bool
	}{
		{"config true rejects grep", withForce(true), grepCmd, true},
		{"absent rejects grep", newMemConfig(), grepCmd, true},
		{"config false runs grep", withForce(false), grepCmd, false},
		{"non-grep command bypasses guard", newMemConfig(), goTestCmd, false},
		{"grep of a log outside the workspace runs", newMemConfig(), `{"command":"make test > /var/log/t.log; grep FAIL /var/log/t.log"}`, false},
		{"git grep of a revision runs", newMemConfig(), `{"command":"git grep -n foo HEAD~1 -- a.go"}`, false},
		{"git grep of the work tree is rejected", newMemConfig(), `{"command":"git grep foo"}`, true},
		{"extracting and counting matches runs", newMemConfig(), `{"command":"for f in a b; do echo $f; grep -o foo src/a.go | head; grep foo src/a.go | wc -l; done"}`, false},
		{"grep in a working dir outside the workspace runs", newMemConfig(), `{"command":"grep -r foo .","working_dir":"/elsewhere"}`, false},
		{"grep in a working dir inside the workspace is rejected", newMemConfig(), `{"command":"grep -r foo .","working_dir":"sub"}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var n atomic.Int32
			ex := &recordingExec{startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
				n.Add(1)
				if cmd.Watcher != nil {
					cmd.Watcher.WatchProcess() <- nil
				}
				return 1, nil
			}}
			res := newBash(ex, dirURI("/tmp"), tt.cfg).Execute(context.Background(), tt.args)
			if tt.rejected {
				assert.True(t, res.IsError)
				assert.Contains(t, res.Content, "Do not use grep")
				assert.Contains(t, res.Content, "Nothing in this command ran")
				assert.Contains(t, res.Content, "search_content")
				assert.Equal(t, int32(0), n.Load())
				return
			}
			assert.False(t, res.IsError, res.Content)
			assert.Equal(t, int32(1), n.Load())
		})
	}
}

func TestExecCommand_force_builtin_tools(t *testing.T) {
	const grepCmd = `{"cmd":"grep foo ."}`

	tests := []struct {
		name     string
		cfg      configedit.Getter
		rejected bool
	}{
		{"config true rejects with grep_files message", withForce(true), true},
		{"absent rejects with grep_files message", newMemConfig(), true},
		{"config false runs", withForce(false), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mgr := NewSessionManager(context.Background(), localExec{}, nil)
			res := NewExecCommand(mgr, dirURI("/tmp"), tt.cfg).Execute(context.Background(), grepCmd)
			if tt.rejected {
				assert.True(t, res.IsError)
				assert.Contains(t, res.Content, "grep_files")
				assert.NotContains(t, res.Content, "search_content")
				return
			}
			// grep may exit 0 or 1 depending on matches; only the
			// canonical reject message matters.
			assert.NotContains(t, res.Content, "Do not use grep")
		})
	}
}
