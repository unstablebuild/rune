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
	"strings"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

func newTestSession(t *testing.T) *debugSession {
	t.Helper()
	d := NewDebugger(newFakeDebugger(""), localFS{}, workspaceapi.URI{}, []string{"go"}, "chat")
	c, err := d.chat(context.Background())
	require.NoError(t, err)
	s := newDebugSession(d, c, launchSpec{title: "go app"})
	s.start()
	t.Cleanup(func() { s.abandon("test") })
	return s
}

func TestDebugSessionWaitFor(t *testing.T) {
	s := newTestSession(t)
	since := s.settledSeq()

	// An event settled before waiting still counts.
	s.OnEvent(stoppedEvent("breakpoint", 1))
	assert.Equal(t, waitSettled, s.waitFor(context.Background(), since, 5*time.Second))
	assert.Equal(t, phaseStopped, s.currentPhase())

	since = s.settledSeq()
	s.OnEvent(&dap.ContinuedEvent{Event: dap.Event{Event: "continued"}})
	s.OnEvent(outputEvent("stdout", "x\n"))
	assert.Equal(t, waitTimedOut, s.waitFor(context.Background(), since, 50*time.Millisecond),
		"continued and output events do not settle")
	assert.Equal(t, phaseRunning, s.currentPhase())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.Equal(t, waitInterrupted, s.waitFor(ctx, since, 5*time.Second))

	s.OnEvent(exitedEvent(2))
	s.OnClose("terminated")
	assert.Equal(t, waitSettled, s.waitFor(context.Background(), since, 5*time.Second))
	s.waitClosed(5 * time.Second)
	assert.True(t, s.isClosed())
	assert.Equal(t, phaseExited, s.currentPhase())
	assert.Equal(t, "x\n", s.takeFresh())
	assert.Empty(t, s.takeFresh(), "taking the new output resets it")
	assert.Equal(t, "x\n", s.allOutput())
}

func TestDebugSessionEventsAfterClose(t *testing.T) {
	s := newTestSession(t)
	s.OnClose("adapter_failed")
	s.OnEvent(outputEvent("stdout", "late\n"))
	s.waitClosed(5 * time.Second)
	assert.Equal(t, "state: ended (adapter_failed) · go app\n"+
		"Run restart to run it again with the same arguments and breakpoints.", s.report(context.Background()))
}

func TestStopReason(t *testing.T) {
	cases := []struct {
		stop stopInfo
		want string
	}{
		{stopInfo{}, "paused"},
		{stopInfo{reason: "step"}, "step"},
		{stopInfo{reason: "breakpoint"}, "breakpoint"},
		{stopInfo{reason: "breakpoint", hitIDs: []int{2, 3}}, "breakpoint 2, 3"},
		{stopInfo{reason: "exception", description: "Paused on panic"}, "exception: Paused on panic"},
		{stopInfo{reason: "exception", text: "boom", description: "Paused on panic"}, "exception: boom"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			assert.Equal(t, tc.want, stopReason(&tc.stop))
		})
	}
}

func TestFormatVariable(t *testing.T) {
	cases := []struct {
		name string
		v    dap.Variable
		want string
	}{
		{"untyped", dap.Variable{Name: "x", Value: "1"}, "x = 1"},
		{"typed with children", dap.Variable{Name: "s", Type: "[]int", Value: "[1]", VariablesReference: 7}, "s []int = [1] [ref 7]"},
		{"long value", dap.Variable{Name: "b", Value: strings.Repeat("é", valueRunes+5)}, "b = " + strings.Repeat("é", valueRunes) + "…"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, formatVariable(tc.v))
		})
	}
}

func TestWriteExcerpt(t *testing.T) {
	lines := splitLines("a\r\nb\nc\nd\ne")
	cases := []struct {
		name   string
		line   int
		around int
		want   string
	}{
		{"middle", 3, 1, "    2 | b\n>   3 | c\n    4 | d\n"},
		{"first", 1, 2, ">   1 | a\n    2 | b\n    3 | c\n"},
		{"last", 5, 1, "    4 | d\n>   5 | e\n"},
		{"past the end", 6, 1, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			writeExcerpt(&b, lines, tc.line, tc.around)
			assert.Equal(t, tc.want, b.String())
		})
	}
}
