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
	"encoding/json"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/configedit"
	"unstable.build/rune/internal/agentenv"
)

func itoa(n int) string { return strconv.Itoa(n) }

func TestStopSession(t *testing.T) {
	ctx, _ := docsEnv(t)
	proc := newFakeProcess()
	mgr := NewSessionManager(t.Context(), proc, nil)
	t.Cleanup(func() { _ = mgr.Close() })
	execTool := NewExecCommand(mgr, dirURI(t.TempDir()), configedit.NopConfig())
	started := execTool.Execute(ctx, `{"cmd":"sleep 100","yield_time_ms":250}`)
	var out execCommandOutput
	require.NoError(t, json.Unmarshal([]byte(started.Content), &out))
	require.NotZero(t, out.SessionID)
	args := `{"session_id":` + itoa(out.SessionID) + `}`

	other := agent.WithEnvironment(t.Context(), agent.Environment{Dialogue: "another"})
	r := NewStopSession(mgr).Execute(other, args)
	assert.True(t, r.IsError)
	assert.Contains(t, r.Content, "belongs to another conversation")

	r = NewStopSession(mgr).Execute(ctx, args)
	require.NotNil(t, r.Descriptor, r.Content)
	d := *r.Descriptor
	assert.False(t, d.Streaming)
	assert.Equal(t, agentenv.ProcessSignaled, d.Process.State)
	assert.Contains(t, d.Partial, "the agent stopped the command")
	assert.Equal(t, []syscall.Signal{syscall.SIGTERM}, proc.signals, "a command that ends on SIGTERM is not killed")
}
