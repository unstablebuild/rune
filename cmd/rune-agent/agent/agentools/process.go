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
	"strconv"
	"strings"
	"time"

	"unstable.build/rune/internal/agentenv"
)

// processOutcome is how a command stood when its output was taken.
type processOutcome struct {
	state    agentenv.ProcessState
	exitCode *int
	signal   string
	err      string
}

// outcomeOf tells how a command ended from the error its watcher reported:
// nil for a command that exited 0, an exit error, a killing signal, or the
// cancellation of its call when cancelled is set.
func outcomeOf(err error, cancelled bool) processOutcome {
	if cancelled || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return processOutcome{state: agentenv.ProcessCancelled}
	}
	if err == nil {
		zero := 0
		return processOutcome{state: agentenv.ProcessExited, exitCode: &zero}
	}
	type exitCoder interface{ ExitCode() int }
	var ec exitCoder
	if errors.As(err, &ec) && ec.ExitCode() >= 0 {
		code := ec.ExitCode()
		return processOutcome{state: agentenv.ProcessExited, exitCode: &code}
	}
	msg := err.Error()
	if sig, ok := strings.CutPrefix(msg, "signal: "); ok {
		return processOutcome{state: agentenv.ProcessSignaled, signal: sig}
	}
	// A remote executor reports the exit status in the error's text only.
	if rest, ok := strings.CutPrefix(msg, "exit status "); ok {
		if code, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil {
			return processOutcome{state: agentenv.ProcessExited, exitCode: &code}
		}
	}
	return processOutcome{state: agentenv.ProcessFailed, err: msg}
}

// processDocument is the document of a command's output: the output as
// the command wrote it, before any tool cut it for the model, and how the
// command stood. truncated counts what the producer dropped before it.
func processDocument(
	command, dir, output string, o processOutcome, ran time.Duration, session int, truncated int64, pty bool,
) *agentenv.Document {
	p := &agentenv.Process{
		Command:        command,
		Dir:            dir,
		State:          o.state,
		ExitCode:       o.exitCode,
		Signal:         o.signal,
		Error:          o.err,
		DurationMS:     ran.Milliseconds(),
		TruncatedBytes: truncated,
		PTY:            pty,
		Combined:       true,
	}
	var partial string
	switch o.state {
	case agentenv.ProcessRunning:
		p.Session = session
		partial = "the command was still running: this is its output so far"
	case agentenv.ProcessCancelled:
		partial = "the command was cancelled before it finished"
	case agentenv.ProcessSignaled:
		partial = "the command was killed by " + o.signal
	}
	if truncated > 0 {
		partial = agentenv.JoinReasons(partial,
			fmt.Sprintf("%d bytes of output were dropped before it was stored", truncated))
	}
	failed := o.state == agentenv.ProcessFailed || o.state == agentenv.ProcessSignaled ||
		(o.exitCode != nil && *o.exitCode != 0)
	return &agentenv.Document{
		Kind:    agentenv.KindProcess,
		Title:   command,
		Text:    output,
		Partial: partial,
		IsError: failed,
		Process: p,
	}
}

// sessionDocument is the document of what session sess wrote so far.
func sessionDocument(sess *Session) *agentenv.Document {
	o := processOutcome{state: agentenv.ProcessRunning}
	if sess.Exited() {
		o = outcomeOf(sess.ExitErr(), false)
	}
	ran := time.Duration(sess.WallTime() * float64(time.Second))
	return processDocument(sess.Command(), sess.Dir(), sess.Output(), o, ran, sess.ID, sess.Truncated(), sess.PTY())
}
