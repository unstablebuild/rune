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
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"unstable.build/rune/internal/agentenv"
)

type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitError) ExitCode() int { return int(e) }

func TestOutcomeOf(t *testing.T) {
	code := func(n int) *int { return &n }
	tests := []struct {
		name      string
		err       error
		cancelled bool
		want      processOutcome
	}{
		{"exited cleanly", nil, false, processOutcome{state: agentenv.ProcessExited, exitCode: code(0)}},
		{"exit code", fmt.Errorf("wait: %w", exitError(2)), false, processOutcome{state: agentenv.ProcessExited, exitCode: code(2)}},
		{"exit status in text", errors.New("exit status 3"), false, processOutcome{state: agentenv.ProcessExited, exitCode: code(3)}},
		{"signal", errors.New("signal: killed"), false, processOutcome{state: agentenv.ProcessSignaled, signal: "killed"}},
		{"cancelled call", context.Canceled, false, processOutcome{state: agentenv.ProcessCancelled}},
		{"cancelled before it ended", nil, true, processOutcome{state: agentenv.ProcessCancelled}},
		{"unknown", errors.New("connection lost"), false, processOutcome{state: agentenv.ProcessFailed, err: "connection lost"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, outcomeOf(tt.err, tt.cancelled))
		})
	}
}

func TestProcessDocument(t *testing.T) {
	running := processDocument("make", "/w", "so far", processOutcome{state: agentenv.ProcessRunning},
		time.Second, 4242, 10, true)
	assert.Equal(t, agentenv.KindProcess, running.Kind)
	assert.Equal(t, 4242, running.Process.Session)
	assert.Equal(t, int64(1000), running.Process.DurationMS)
	assert.Contains(t, running.Partial, "still running")
	assert.Contains(t, running.Partial, "10 bytes of output were dropped")
	assert.False(t, running.IsError)

	failed := processDocument("false", "/w", "", outcomeOf(exitError(1), false), 0, 0, 0, false)
	assert.True(t, failed.IsError)
	assert.Zero(t, failed.Process.Session, "a session handle is only for a command that may still run")
	assert.Empty(t, failed.Partial)
}
