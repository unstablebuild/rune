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
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/agentenv"
)

func newTestWriteStdin(t *testing.T) (*writeStdinTool, *SessionManager) {
	t.Helper()
	mgr := NewSessionManager(context.Background(), localExec{}, nil)
	t.Cleanup(func() { _ = mgr.Close() })
	return NewWriteStdin(mgr).(*writeStdinTool), mgr
}

func TestWriteStdin_send_input(t *testing.T) {
	tool, mgr := newTestWriteStdin(t)

	// Start a cat process that echoes stdin.
	sess, err := mgr.Create("cat", t.TempDir(), "", false, nil)
	require.NoError(t, err)

	// Write some data.
	args := fmt.Sprintf(`{"session_id":%d,"chars":"hello\n","yield_time_ms":500}`, sess.ID)
	result := tool.Execute(context.Background(), args)
	assert.False(t, result.IsError)

	var out execCommandOutput
	require.NoError(t, json.Unmarshal([]byte(result.Content), &out))
	assert.Contains(t, out.Output, "hello")
}

func TestWriteStdin_session_not_found(t *testing.T) {
	tool, _ := newTestWriteStdin(t)
	result := tool.Execute(context.Background(), `{"session_id":99999,"chars":"x"}`)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content, "session 99999 not found")
}

func TestWriteStdinRefusesAnotherConversation(t *testing.T) {
	never := &recordingExec{startFn: func(context.Context, workspaceapi.Cmd) (workspaceapi.Pid, error) { return 1, nil }}
	mgr := NewSessionManager(t.Context(), never, nil)
	t.Cleanup(func() { _ = mgr.Close() })
	sess, err := mgr.CreateOwned("chat-a", "cat", t.TempDir(), "", false, nil, nil)
	require.NoError(t, err)
	tool := NewWriteStdin(mgr)
	ctx := agent.WithEnvironment(t.Context(), agent.Environment{Dialogue: "chat-b"})
	r := tool.Execute(ctx, fmt.Sprintf(`{"session_id":%d,"chars":"rm -rf /\n"}`, sess.ID))
	assert.True(t, r.IsError)
	assert.Contains(t, r.Content, "belongs to another conversation")
}

func TestWriteStdinTellsWhatBecameOfAGoneSession(t *testing.T) {
	ctx, store := docsEnv(t)
	code := 1
	lost := putDoc(t, store, agentenv.Document{Kind: agentenv.KindProcess, Text: "tick\n",
		Process: &agentenv.Process{Command: "watch", State: agentenv.ProcessLost, Session: 4242}})
	ended := putDoc(t, store, agentenv.Document{Kind: agentenv.KindProcess, Text: "FAIL\n",
		Process: &agentenv.Process{Command: "go test", State: agentenv.ProcessExited, ExitCode: &code, Session: 5151}})
	tool, _ := newTestWriteStdin(t)
	tests := []struct {
		id   int
		want []string
	}{
		{4242, []string{"session 4242 is lost", "Its output until then is in " + lost.ID, "never restarted"}},
		{5151, []string{"session 5151 ended", "exit 1", "its output is in " + ended.ID}},
		{6161, []string{"session 6161 not found"}},
	}
	for _, tt := range tests {
		r := tool.Execute(ctx, `{"session_id":`+itoa(tt.id)+`,"chars":"x"}`)
		assert.True(t, r.IsError)
		for _, w := range tt.want {
			assert.Contains(t, r.Content, w)
		}
	}
}

func TestWriteStdin_invalid_json(t *testing.T) {
	tool, _ := newTestWriteStdin(t)
	result := tool.Execute(context.Background(), `bad`)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content, "invalid arguments")
}

func TestWriteStdin_poll_exited_process(t *testing.T) {
	tool, mgr := newTestWriteStdin(t)

	sess, err := mgr.Create("echo done", t.TempDir(), "", false, nil)
	require.NoError(t, err)

	// Wait for process to finish.
	sess.Wait(5 * time.Second)
	require.True(t, sess.Exited())

	// Poll with empty input.
	args := fmt.Sprintf(`{"session_id":%d,"chars":"","yield_time_ms":250}`, sess.ID)
	result := tool.Execute(context.Background(), args)
	assert.False(t, result.IsError)

	var out execCommandOutput
	require.NoError(t, json.Unmarshal([]byte(result.Content), &out))
	assert.Contains(t, out.Output, "done")
	require.NotNil(t, out.ExitCode)
	assert.Equal(t, 0, *out.ExitCode)
}

func TestWriteStdin_Definition(t *testing.T) {
	tool, _ := newTestWriteStdin(t)
	def := tool.Definition()
	assert.Equal(t, "write_stdin", def.Function.Name)
	assert.NotEmpty(t, def.Function.Description)
	assert.NotNil(t, def.Function.Parameters)
}

func TestWriteStdin_Summary(t *testing.T) {
	tool, _ := newTestWriteStdin(t)
	assert.Equal(t, "session 1000: hello\n", tool.Summary(`{"session_id":1000,"chars":"hello\n"}`))
	assert.Equal(t, "poll session 1000", tool.Summary(`{"session_id":1000,"chars":""}`))
	assert.Equal(t, "", tool.Summary(`bad`))
}
