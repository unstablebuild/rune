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

package workspace

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/schemeapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/debug"
)

func TestLoggingSchemeStartCommandTracesTheCommandOnly(t *testing.T) {
	hook := traceLogs(t)
	running := &runningScheme{
		wrote: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{}),
	}
	uri, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	s := loggingScheme{scheme: "file", uri: uri, other: running}

	var stdout, stderr bytes.Buffer
	pid, err := s.StartCommand(context.Background(), workspaceapi.Cmd{
		Path: "git", Dir: "/repo", Args: []string{"status", "--porcelain"},
		Env:   []string{"GIT_TERMINAL_PROMPT=0"},
		Stdin: strings.NewReader("secret"), Stdout: &stdout, Stderr: &stderr,
	})
	close(running.stop)
	<-running.done
	require.NoError(t, err)
	assert.Equal(t, workspaceapi.Pid(7), pid)

	var got []string
	for _, e := range hook.AllEntries() {
		got = append(got, e.Message)
	}
	assert.Equal(t, []string{
		`StartCommand(git ["status" "--porcelain"] in "/repo")`,
		`StartCommand(git ["status" "--porcelain"] in "/repo"): 7, <nil>`,
	}, got)
}

// traceLogs turns on trace logging for the test and returns the hook that
// records it.
func traceLogs(t *testing.T) *logtest.Hook {
	t.Helper()
	std := log.StandardLogger()
	level, out := std.GetLevel(), std.Out
	hooks := std.ReplaceHooks(make(log.LevelHooks))
	hook := logtest.NewLocal(std)
	std.SetLevel(log.TraceLevel)
	std.SetOutput(io.Discard)
	t.Cleanup(func() {
		std.SetLevel(level)
		std.SetOutput(out)
		std.ReplaceHooks(hooks)
	})
	return hook
}

// runningScheme starts commands whose process keeps writing to their
// output until stop is closed, as a real one does after StartCommand
// returns. StartCommand returns once the process wrote.
type runningScheme struct {
	schemeapi.Scheme
	wrote, stop, done chan struct{}
}

func (s *runningScheme) StartCommand(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	go debug.CapturePanicReport(func() {
		defer close(s.done)
		for i := 0; ; i++ {
			select {
			case <-s.stop:
				return
			default:
				_, _ = cmd.Stdout.Write([]byte("M a.go\n"))
				_, _ = cmd.Stderr.Write([]byte("warning\n"))
				if i == 0 {
					close(s.wrote)
				}
			}
		}
	})
	<-s.wrote
	return 7, nil
}
