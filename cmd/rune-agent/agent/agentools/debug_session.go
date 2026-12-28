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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/go-dap"
	"google.golang.org/grpc/status"
	"unstable.build/rune/internal/debug"
)

const (
	debuggerDefaultYield = 10 * time.Second
	debuggerMinYield     = 250 * time.Millisecond
	debuggerMaxYield     = 60 * time.Second
	// debuggerMinWait is the least a wait command waits, so that a
	// model polling a running program does not spin.
	debuggerMinWait = 5 * time.Second
	// configureTimeout bounds the requests that configure a session
	// once the adapter is ready.
	configureTimeout = 30 * time.Second
	teardownTimeout  = 5 * time.Second

	snapshotFrames    = 10
	snapshotVariables = 50
	nestedVariables   = 20
	valueRunes        = 200
	sourceLineRunes   = 300
	sourceContext     = 3
	freshOutputBytes  = 8 * 1024
	allOutputBytes    = 256 * 1024
)

// sessionPhase orders the life of a session: phases from phaseExited
// on are final for the debuggee.
type sessionPhase int

const (
	// phaseStarting: the adapter has not yet asked to be configured.
	phaseStarting sessionPhase = iota
	phaseConfiguring
	phaseRunning
	phaseStopped
	// phaseExited: the debuggee exited with a known exit code.
	phaseExited
	// phaseEnded: the session ended without an exit code.
	phaseEnded
	phaseFailed
)

type stopInfo struct {
	reason      string
	description string
	text        string
	threadID    int
	hitIDs      []int
}

type waitResult int

const (
	waitSettled waitResult = iota
	waitTimedOut
	waitInterrupted
)

// debugSession is one DAP session of a dialogue. The SDK delivers its
// events synchronously on the stream that carries them, so OnEvent and
// OnClose only queue them; a worker applies them in order.
type debugSession struct {
	t    *Debugger
	chat *debugChat
	spec launchSpec
	id   string

	// ctx ends when the session is abandoned, stopping the worker.
	ctx    context.Context
	cancel context.CancelFunc

	qmu     sync.Mutex
	queue   []dap.EventMessage
	qclosed bool
	qreason string
	qsignal chan struct{}
	done    chan struct{}

	mu sync.Mutex
	// caps is written before the worker starts and merged by it after.
	caps  dap.Capabilities
	phase sessionPhase
	// settled counts the events a command that runs the program waits
	// for: a stop, the debuggee exiting, the session ending or failing.
	settled   uint64
	changed   chan struct{}
	stop      *stopInfo
	runningAt time.Time
	exitCode  *int
	closed    bool
	reason    string
	failure   string
	// bpsSent is set once the breakpoints went to the adapter, from
	// when changes to them are sent right away.
	bpsSent     bool
	notes       []string
	progress    string
	frames      []dap.StackFrame
	totalFrames int
	framesFor   uint64
	selected    int
	all         *HeadTailBuffer
	fresh       *HeadTailBuffer
}

func newDebugSession(t *Debugger, c *debugChat, spec launchSpec) *debugSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &debugSession{
		t:       t,
		chat:    c,
		spec:    spec,
		ctx:     ctx,
		cancel:  cancel,
		qsignal: make(chan struct{}, 1),
		done:    make(chan struct{}),
		changed: make(chan struct{}),
		all:     NewHeadTailBuffer(allOutputBytes, allOutputBytes),
		fresh:   NewHeadTailBuffer(freshOutputBytes/2, freshOutputBytes/2),
	}
}

// OnEvent implements debugapi.EventSubscriber.
func (s *debugSession) OnEvent(ev dap.EventMessage) {
	if ev == nil {
		return
	}
	s.qmu.Lock()
	if !s.qclosed {
		s.queue = append(s.queue, ev)
	}
	s.qmu.Unlock()
	s.signal()
}

// OnClose implements debugapi.EventSubscriber.
func (s *debugSession) OnClose(reason string) {
	s.qmu.Lock()
	if !s.qclosed {
		s.qclosed = true
		s.qreason = reason
	}
	s.qmu.Unlock()
	s.signal()
}

func (s *debugSession) signal() {
	select {
	case s.qsignal <- struct{}{}:
	default:
	}
}

func (s *debugSession) start() {
	go debug.CapturePanicReport(s.run)
}

func (s *debugSession) run() {
	defer close(s.done)
	for {
		select {
		case <-s.qsignal:
		case <-s.ctx.Done():
			return
		}
		s.qmu.Lock()
		evs, closed, reason := s.queue, s.qclosed, s.qreason
		s.queue = nil
		s.qmu.Unlock()
		for _, ev := range evs {
			if s.ctx.Err() != nil {
				return
			}
			s.apply(ev)
		}
		if closed {
			s.markClosed(reason)
			return
		}
	}
}

func (s *debugSession) apply(ev dap.EventMessage) {
	switch e := ev.(type) {
	case *dap.InitializedEvent:
		s.configure()
	case *dap.StoppedEvent:
		s.mu.Lock()
		s.phase = phaseStopped
		s.stop = &stopInfo{
			reason:      e.Body.Reason,
			description: e.Body.Description,
			text:        e.Body.Text,
			threadID:    e.Body.ThreadId,
			hitIDs:      e.Body.HitBreakpointIds,
		}
		s.selected = 0
		s.frames = nil
		s.settleLocked()
		s.mu.Unlock()
		s.chat.markHit(e.Body.HitBreakpointIds)
	case *dap.ContinuedEvent:
		s.mu.Lock()
		if s.phase == phaseStopped {
			s.setRunningLocked()
		}
		s.mu.Unlock()
	case *dap.ExitedEvent:
		s.mu.Lock()
		code := e.Body.ExitCode
		s.exitCode = &code
		if s.phase != phaseFailed {
			s.phase = phaseExited
			s.stop = nil
		}
		s.settleLocked()
		s.mu.Unlock()
	case *dap.TerminatedEvent:
		s.mu.Lock()
		// A command that ends the session sets its reason first and
		// disconnects on its own: disconnecting again here would
		// terminate a program a disconnect asked to leave running.
		ending := s.reason != ""
		if s.phase < phaseExited {
			s.phase = phaseEnded
			s.stop = nil
			if !ending {
				s.reason = "terminated"
			}
		}
		s.settleLocked()
		s.mu.Unlock()
		// Adapters such as Delve keep running after the debuggee does
		// until they are disconnected.
		if !ending {
			s.disconnectAsync()
		}
	case *dap.OutputEvent:
		if e.Body.Category == "telemetry" {
			return
		}
		out := withoutAdapterBanners(e.Body)
		if out == "" {
			return
		}
		s.mu.Lock()
		_, _ = s.all.Write([]byte(out))
		_, _ = s.fresh.Write([]byte(out))
		s.mu.Unlock()
	case *dap.BreakpointEvent:
		if note := s.chat.updateBreakpoint(e.Body.Reason, e.Body.Breakpoint, s.t.displayPath); note != "" {
			s.note(note)
		}
	case *dap.ProcessEvent:
		note := "process started: " + e.Body.Name
		if e.Body.SystemProcessId != 0 {
			note += fmt.Sprintf(" (pid %d)", e.Body.SystemProcessId)
		}
		s.note(note)
	case *dap.CapabilitiesEvent:
		changed, err := json.Marshal(e.Body.Capabilities)
		if err != nil {
			return
		}
		s.mu.Lock()
		// Only the capabilities the adapter turns on are encoded, so
		// decoding them over the current ones merges them.
		_ = json.Unmarshal(changed, &s.caps)
		s.mu.Unlock()
	case *dap.ProgressStartEvent:
		s.setProgress(strings.TrimSpace(e.Body.Title + " " + e.Body.Message))
	case *dap.ProgressUpdateEvent:
		if e.Body.Message != "" {
			s.setProgress(e.Body.Message)
		}
	case *dap.ProgressEndEvent:
		s.setProgress("")
	}
}

// configure sends the dialogue's breakpoints and ends the
// configuration, answering the adapter's initialized event. It holds
// the chat's opMu while sending breakpoints so that a breakpoint
// changed meanwhile is either in the snapshot or sent afterwards.
func (s *debugSession) configure() {
	s.mu.Lock()
	if s.phase == phaseStarting {
		s.phase = phaseConfiguring
		s.notifyLocked()
	}
	caps := s.caps
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(s.ctx, configureTimeout)
	defer cancel()
	s.chat.opMu.Lock()
	for _, path := range s.chat.breakpointFiles() {
		if err := s.sendFile(ctx, path); err != nil {
			s.note(fmt.Sprintf("breakpoints in %s: %s", s.t.displayPath(path), adapterMessage(err)))
		}
	}
	if caps.SupportsFunctionBreakpoints && len(s.chat.functionBreakpoints()) > 0 {
		if err := s.sendFunctionBreakpoints(ctx); err != nil {
			s.note("function breakpoints: " + adapterMessage(err))
		}
	}
	if len(caps.ExceptionBreakpointFilters) > 0 {
		if err := s.sendExceptionFilters(ctx); err != nil {
			s.note("exception breakpoints: " + adapterMessage(err))
		}
	}
	s.mu.Lock()
	s.bpsSent = true
	s.mu.Unlock()
	s.chat.opMu.Unlock()

	if caps.SupportsConfigurationDoneRequest {
		if err := s.t.dbg.ConfigurationDone(ctx, s.id); err != nil {
			s.fail(err)
			return
		}
	}
	s.mu.Lock()
	if s.phase == phaseConfiguring {
		s.setRunningLocked()
	}
	s.mu.Unlock()
}

// sendFile sends every breakpoint of the file at path, as DAP replaces
// a source's breakpoints as a whole. The caller holds the chat's opMu.
func (s *debugSession) sendFile(ctx context.Context, path string) error {
	got, err := s.t.dbg.SetBreakpoints(ctx, s.id, &dap.SetBreakpointsArguments{
		Source:      dap.Source{Name: baseName(path), Path: path},
		Breakpoints: s.chat.sourceBreakpoints(path),
	})
	if err != nil {
		return err
	}
	s.chat.applySourceResults(path, got)
	return nil
}

// sendFunctionBreakpoints sends every function breakpoint. The caller
// holds the chat's opMu.
func (s *debugSession) sendFunctionBreakpoints(ctx context.Context) error {
	got, err := s.t.dbg.SetFunctionBreakpoints(ctx, s.id, &dap.SetFunctionBreakpointsArguments{
		Breakpoints: s.chat.functionBreakpoints(),
	})
	if err != nil {
		return err
	}
	s.chat.applyFunctionResults(got)
	return nil
}

// sendExceptionFilters sends the chosen exception filters, or the
// adapter's defaults when none were chosen. The caller holds the
// chat's opMu.
func (s *debugSession) sendExceptionFilters(ctx context.Context) error {
	_, err := s.t.dbg.SetExceptionBreakpoints(ctx, s.id, &dap.SetExceptionBreakpointsArguments{
		Filters: s.chat.exceptionFilters(s.capsSnapshot()),
	})
	return err
}

func (s *debugSession) fail(err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.phase = phaseFailed
	s.failure = adapterMessage(err)
	s.stop = nil
	s.settleLocked()
	s.mu.Unlock()
	s.disconnectAsync()
}

func (s *debugSession) markClosed(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.reason == "" {
		s.reason = reason
	}
	if s.phase < phaseExited {
		s.phase = phaseEnded
		s.stop = nil
	}
	s.settleLocked()
}

func (s *debugSession) disconnectAsync() {
	go debug.CapturePanicReport(func() {
		ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
		defer cancel()
		_ = s.t.dbg.Disconnect(ctx, s.id, &dap.DisconnectArguments{TerminateDebuggee: s.launched()})
	})
}

// launched reports whether the session started its program. One it
// attached to is not the session's to stop unless the agent asks for it.
func (s *debugSession) launched() bool { return s.spec.mode == "launch" }

// end ends a session nobody asked to terminate: it stops a program the
// session launched, and leaves one it attached to running. Like teardown,
// it is bounded by its own timeouts.
func (s *debugSession) end() {
	if s.launched() {
		s.teardown()
		return
	}
	if !s.isClosed() {
		ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
		defer cancel()
		_ = s.disconnect(ctx, false)
	}
	s.abandon("disconnected")
}

// teardown stops the debuggee and ends the session, giving the adapter
// a chance to terminate it gracefully first. It is bounded by its own
// timeouts, so it also works once a caller's context is gone.
func (s *debugSession) teardown() {
	s.ending("terminated")
	if !s.isClosed() {
		s.mu.Lock()
		alive := s.phase < phaseExited
		canTerminate := s.caps.SupportsTerminateRequest
		s.mu.Unlock()
		if alive && canTerminate {
			since := s.settledSeq()
			ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
			err := s.t.dbg.Terminate(ctx, s.id, &dap.TerminateArguments{})
			cancel()
			if err == nil {
				s.waitFor(context.Background(), since, teardownTimeout)
			}
		}
		if !s.isClosed() {
			ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
			_ = s.t.dbg.Disconnect(ctx, s.id, &dap.DisconnectArguments{TerminateDebuggee: true})
			cancel()
			s.waitClosed(teardownTimeout)
		}
	}
	s.abandon("terminated")
}

// disconnect ends the session. Unless terminate is set, it leaves a
// process the session attached to running.
func (s *debugSession) disconnect(ctx context.Context, terminate bool) error {
	s.ending("disconnected")
	err := s.t.dbg.Disconnect(ctx, s.id, &dap.DisconnectArguments{TerminateDebuggee: terminate})
	if err != nil {
		return err
	}
	s.waitClosed(teardownTimeout)
	s.abandon("disconnected")
	return nil
}

// discard ends a session that never became the chat's, whose worker did
// not start. It never terminates a process that was running before it: the
// user may just have refused to let the agent attach to it.
func (s *debugSession) discard() {
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	_ = s.t.dbg.Disconnect(ctx, s.id, &dap.DisconnectArguments{TerminateDebuggee: s.launched()})
	s.abandon("terminated")
}

// ending records why a command is ending the session, unless it already
// ended for another reason, before the command asks the adapter to.
func (s *debugSession) ending(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reason == "" {
		s.reason = reason
	}
}

// abandon ends the session locally and stops its worker.
func (s *debugSession) abandon(reason string) {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		if s.reason == "" {
			s.reason = reason
		}
	}
	if s.phase < phaseExited {
		s.phase = phaseEnded
		s.stop = nil
	}
	s.settleLocked()
	s.mu.Unlock()
	s.cancel()
}

func (s *debugSession) settleLocked() {
	s.settled++
	s.notifyLocked()
}

func (s *debugSession) notifyLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *debugSession) setRunningLocked() {
	s.phase = phaseRunning
	s.stop = nil
	s.frames = nil
	s.runningAt = time.Now()
	s.notifyLocked()
}

func (s *debugSession) note(n string) {
	s.mu.Lock()
	s.notes = append(s.notes, n)
	s.mu.Unlock()
}

func (s *debugSession) setProgress(p string) {
	s.mu.Lock()
	s.progress = p
	s.mu.Unlock()
}

func (s *debugSession) settledSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settled
}

func (s *debugSession) currentPhase() sessionPhase {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase
}

func (s *debugSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *debugSession) capsSnapshot() dap.Capabilities {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caps
}

// active reports whether the debuggee may still run.
func (s *debugSession) active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.phase < phaseExited
}

// configured reports whether breakpoint changes go to the adapter now.
func (s *debugSession) configured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bpsSent && !s.closed && s.phase < phaseExited
}

// brief describes the state in a few words, for errors.
func (s *debugSession) brief() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.phase {
	case phaseStopped:
		if len(s.frames) > 0 {
			return "stopped at " + s.t.frameLocation(s.frames[0])
		}
		return "stopped"
	case phaseRunning:
		return "running"
	default:
		return "starting"
	}
}

// markRunning records that a request let the program run, unless it
// stopped or ended since the request was sent.
func (s *debugSession) markRunning(since uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled == since && s.phase == phaseStopped {
		s.setRunningLocked()
	}
}

// waitFor waits for an event settled after since: a stop, the debuggee
// exiting, or the session ending or failing.
func (s *debugSession) waitFor(ctx context.Context, since uint64, d time.Duration) waitResult {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		s.mu.Lock()
		if s.settled > since {
			s.mu.Unlock()
			return waitSettled
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-changed:
		case <-timer.C:
			return waitTimedOut
		case <-ctx.Done():
			return waitInterrupted
		}
	}
}

func (s *debugSession) waitClosed(d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		s.mu.Lock()
		closed, changed := s.closed, s.changed
		s.mu.Unlock()
		if closed {
			return
		}
		select {
		case <-changed:
		case <-timer.C:
			return
		}
	}
}

// threadID returns the thread that stopped, or the first thread when
// the adapter did not say.
func (s *debugSession) threadID(ctx context.Context) (int, error) {
	s.mu.Lock()
	st := s.stop
	s.mu.Unlock()
	if st != nil && st.threadID != 0 {
		return st.threadID, nil
	}
	threads, err := s.t.dbg.Threads(ctx, s.id)
	if err != nil {
		return 0, err
	}
	if len(threads) == 0 {
		return 0, errors.New("the adapter reports no threads")
	}
	s.mu.Lock()
	if st != nil && s.stop == st {
		st.threadID = threads[0].Id
	}
	s.mu.Unlock()
	return threads[0].Id, nil
}

// stackFrames returns at least levels frames of the stopped thread, or
// all of them when there are fewer, and the total: -1 when the adapter
// does not tell and there may be more.
func (s *debugSession) stackFrames(ctx context.Context, levels int) ([]dap.StackFrame, int, error) {
	s.mu.Lock()
	if s.frames != nil && s.framesFor == s.settled &&
		(len(s.frames) >= levels || len(s.frames) == s.totalFrames) {
		frames, total := slices.Clone(s.frames), s.totalFrames
		s.mu.Unlock()
		return frames, total, nil
	}
	seq := s.settled
	s.mu.Unlock()
	thread, err := s.threadID(ctx)
	if err != nil {
		return nil, 0, err
	}
	body, err := s.t.dbg.StackTrace(ctx, s.id, &dap.StackTraceArguments{ThreadId: thread, Levels: levels})
	if err != nil {
		return nil, 0, err
	}
	frames, total := body.StackFrames, body.TotalFrames
	switch {
	case total == 0 && len(frames) < levels:
		total = len(frames)
	case total == 0:
		total = -1
	case total < len(frames):
		total = len(frames)
	}
	if frames == nil {
		frames = []dap.StackFrame{}
	}
	s.mu.Lock()
	if s.settled == seq {
		s.frames, s.totalFrames, s.framesFor = frames, total, seq
	}
	s.mu.Unlock()
	return slices.Clone(frames), total, nil
}

// selectedFrame returns the frame selected with the frame command, the
// top one after a stop.
func (s *debugSession) selectedFrame(ctx context.Context) (dap.StackFrame, error) {
	s.mu.Lock()
	sel := s.selected
	s.mu.Unlock()
	frames, _, err := s.stackFrames(ctx, max(sel+1, snapshotFrames))
	if err != nil {
		return dap.StackFrame{}, err
	}
	if sel >= len(frames) {
		if len(frames) == 0 {
			return dap.StackFrame{}, errors.New("the stopped thread has no stack frames")
		}
		sel = 0
	}
	return frames[sel], nil
}

func (s *debugSession) selectFrame(ctx context.Context, n int) (dap.StackFrame, error) {
	seq := s.settledSeq()
	frames, _, err := s.stackFrames(ctx, max(n+1, snapshotFrames))
	if err != nil {
		return dap.StackFrame{}, err
	}
	if n >= len(frames) {
		return dap.StackFrame{}, fmt.Errorf("frame %d does not exist; the stack has %d frames", n, len(frames))
	}
	s.mu.Lock()
	if s.settled == seq {
		s.selected = n
	}
	s.mu.Unlock()
	return frames[n], nil
}

func (s *debugSession) takeFresh() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.fresh.String()
	s.fresh.Reset()
	return out
}

func (s *debugSession) allOutput() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.all.String()
}

func (s *debugSession) takeNotes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	notes := s.notes
	s.notes = nil
	return notes
}

// summary describes the state without asking the adapter anything, for
// when the caller's context is gone.
func (s *debugSession) summary() string {
	s.mu.Lock()
	phase := s.phase
	s.mu.Unlock()
	switch phase {
	case phaseRunning:
		return "running"
	case phaseStopped:
		return "stopped"
	case phaseExited, phaseEnded:
		return "ended"
	case phaseFailed:
		return "failed"
	default:
		return "starting"
	}
}

// report renders the state of the session with the output and events
// since the last report, which it consumes.
func (s *debugSession) report(ctx context.Context) string {
	s.mu.Lock()
	phase, st, failure, progress := s.phase, s.stop, s.failure, s.progress
	reason, runningAt := s.reason, s.runningAt
	exitCode := 0
	if s.exitCode != nil {
		exitCode = *s.exitCode
	}
	s.mu.Unlock()

	var b strings.Builder
	label := s.spec.label()
	var hint string
	switch phase {
	case phaseStarting, phaseConfiguring:
		fmt.Fprintf(&b, "state: starting · %s\n", label)
		if progress != "" {
			fmt.Fprintf(&b, "progress: %s\n", progress)
		}
		hint = "The program has not started yet; the adapter may still be building it. " +
			"Call wait to keep waiting. If the output shows a build error, fix it, " +
			"then terminate and launch again."
	case phaseRunning:
		elapsed := ""
		if !runningAt.IsZero() {
			elapsed = " for " + time.Since(runningAt).Round(100*time.Millisecond).String()
		}
		fmt.Fprintf(&b, "state: running%s · %s\n", elapsed, label)
		hint = "The program is still running: call wait to keep waiting, or pause to interrupt it."
	case phaseStopped:
		s.renderStop(ctx, &b, st)
	case phaseExited:
		fmt.Fprintf(&b, "state: exited (code %d) · %s\n", exitCode, label)
		if never := s.chat.neverHit(s.t.displayPath); len(never) > 0 {
			fmt.Fprintf(&b, "Breakpoints never hit: %s\n", strings.Join(never, ", "))
		}
		hint = "Run restart to run it again with the same arguments and breakpoints."
	case phaseEnded:
		fmt.Fprintf(&b, "state: ended (%s) · %s\n", reason, label)
		hint = "Run restart to run it again with the same arguments and breakpoints."
	case phaseFailed:
		fmt.Fprintf(&b, "state: failed · %s\nerror: %s\n", label, failure)
		hint = "Fix the problem, then run restart or launch."
	}
	if out := s.takeFresh(); out != "" {
		b.WriteString("Output (new):\n")
		writeIndented(&b, out, "  ")
	}
	if notes := s.takeNotes(); len(notes) > 0 {
		b.WriteString("Events:\n")
		for _, n := range notes {
			b.WriteString("  " + n + "\n")
		}
	}
	if hint != "" {
		b.WriteString(hint + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *debugSession) renderStop(ctx context.Context, b *strings.Builder, st *stopInfo) {
	if st == nil {
		st = &stopInfo{}
	}
	label := s.spec.label()
	thread, err := s.threadID(ctx)
	if err != nil {
		fmt.Fprintf(b, "state: stopped (%s) · %s\nthreads: error: %s\n", stopReason(st), label, adapterMessage(err))
		return
	}
	fmt.Fprintf(b, "state: stopped (%s) · thread %d · %s\n", stopReason(st), thread, label)
	frames, total, err := s.stackFrames(ctx, snapshotFrames)
	if err != nil {
		fmt.Fprintf(b, "stack: error: %s\n", adapterMessage(err))
		return
	}
	if len(frames) == 0 {
		b.WriteString("(no stack frames)\n")
		return
	}
	if src := frames[0].Source; src != nil {
		s.chat.markHitAt(src.Path, frames[0].Line)
	}
	s.mu.Lock()
	sel := s.selected
	s.mu.Unlock()
	if sel >= len(frames) {
		sel = 0
	}
	s.renderFrame(ctx, b, frames[sel])
	if st.reason == "exception" {
		s.renderException(ctx, b, thread)
	}
	b.WriteString("Stack:\n")
	for i, f := range frames {
		mark := ""
		if i == sel && sel != 0 {
			mark = "  (selected)"
		}
		fmt.Fprintf(b, "  #%d %s  %s  [frame %d]%s\n", i, f.Name, s.t.frameLocation(f), f.Id, mark)
	}
	switch {
	case total > len(frames):
		fmt.Fprintf(b, "  … %d more (stack-trace --start %d)\n", total-len(frames), len(frames))
	case total < 0:
		fmt.Fprintf(b, "  … maybe more (stack-trace --start %d)\n", len(frames))
	}
}

// renderFrame renders where f is, its source and the variables of its
// scopes.
func (s *debugSession) renderFrame(ctx context.Context, b *strings.Builder, f dap.StackFrame) {
	fmt.Fprintf(b, "at %s  %s  [frame %d]\n", s.t.frameLocation(f), f.Name, f.Id)
	if lines, err := s.sourceLines(ctx, f.Source); err == nil {
		writeExcerpt(b, lines, f.Line, sourceContext)
	}
	s.renderScopes(ctx, b, f.Id, 1)
}

func (s *debugSession) renderScopes(ctx context.Context, b *strings.Builder, frameID, depth int) {
	scopes, err := s.t.dbg.Scopes(ctx, s.id, &dap.ScopesArguments{FrameId: frameID})
	if err != nil {
		fmt.Fprintf(b, "scopes: error: %s\n", adapterMessage(err))
		return
	}
	for _, sc := range scopes {
		switch {
		case sc.VariablesReference == 0:
			fmt.Fprintf(b, "%s: (empty)\n", sc.Name)
		case sc.Expensive:
			fmt.Fprintf(b, "%s [ref %d]: (expensive; run variables %d)\n",
				sc.Name, sc.VariablesReference, sc.VariablesReference)
		default:
			fmt.Fprintf(b, "%s [ref %d]:\n", sc.Name, sc.VariablesReference)
			s.writeVariables(ctx, b, sc.VariablesReference, 0, snapshotVariables, depth, "  ")
		}
	}
}

// writeVariables renders up to count children of ref from start, and
// their children down to depth levels.
func (s *debugSession) writeVariables(
	ctx context.Context, b *strings.Builder, ref, start, count, depth int, indent string,
) {
	// One more than shown tells whether there are more.
	vars, err := s.t.dbg.Variables(ctx, s.id, &dap.VariablesArguments{
		VariablesReference: ref, Start: start, Count: count + 1,
	})
	if err != nil {
		fmt.Fprintf(b, "%serror: %s\n", indent, adapterMessage(err))
		return
	}
	if len(vars) == 0 {
		b.WriteString(indent + "(none)\n")
		return
	}
	shown := vars
	if len(shown) > count {
		shown = shown[:count]
	}
	for _, v := range shown {
		b.WriteString(indent + formatVariable(v) + "\n")
		if depth > 1 && v.VariablesReference > 0 {
			s.writeVariables(ctx, b, v.VariablesReference, 0, nestedVariables, depth-1, indent+"  ")
		}
	}
	if more := len(vars) - len(shown); more > 0 {
		fmt.Fprintf(b, "%s… more (variables %d --start %d)\n", indent, ref, start+len(shown))
	}
}

func (s *debugSession) renderException(ctx context.Context, b *strings.Builder, thread int) {
	if !s.capsSnapshot().SupportsExceptionInfoRequest {
		return
	}
	body, err := s.t.dbg.ExceptionInfo(ctx, s.id, &dap.ExceptionInfoArguments{ThreadId: thread})
	if err != nil {
		fmt.Fprintf(b, "exception info: error: %s\n", adapterMessage(err))
		return
	}
	writeExceptionInfo(b, body)
}

func (s *debugSession) sourceLines(ctx context.Context, src *dap.Source) ([]string, error) {
	if src == nil {
		return nil, errors.New("no source")
	}
	if src.Path != "" {
		if data, err := readFile(s.t.fs, src.Path); err == nil {
			return splitLines(string(data)), nil
		}
	}
	if src.SourceReference > 0 {
		body, err := s.t.dbg.Source(ctx, s.id, &dap.SourceArguments{
			Source: src, SourceReference: src.SourceReference,
		})
		if err != nil {
			return nil, err
		}
		return splitLines(body.Content), nil
	}
	return nil, errors.New("source unavailable")
}

func stopReason(st *stopInfo) string {
	reason := st.reason
	if reason == "" {
		reason = "paused"
	}
	if reason == "breakpoint" && len(st.hitIDs) > 0 {
		ids := make([]string, len(st.hitIDs))
		for i, id := range st.hitIDs {
			ids[i] = strconv.Itoa(id)
		}
		return "breakpoint " + strings.Join(ids, ", ")
	}
	if reason == "exception" {
		if detail := cmp.Or(st.text, st.description); detail != "" {
			return "exception: " + detail
		}
	}
	return reason
}

func writeExceptionInfo(b *strings.Builder, body *dap.ExceptionInfoResponseBody) {
	if body == nil {
		return
	}
	fmt.Fprintf(b, "Exception: %s", body.ExceptionId)
	if body.Description != "" {
		fmt.Fprintf(b, ": %s", body.Description)
	}
	b.WriteString("\n")
	if d := body.Details; d != nil {
		if d.TypeName != "" || d.Message != "" {
			fmt.Fprintf(b, "  %s\n", strings.TrimPrefix(d.TypeName+": "+d.Message, ": "))
		}
		if d.StackTrace != "" {
			lines := splitLines(d.StackTrace)
			if len(lines) > 15 {
				lines = append(lines[:15], fmt.Sprintf("… %d more lines", len(lines)-15))
			}
			for _, l := range lines {
				b.WriteString("  " + l + "\n")
			}
		}
	}
}

func formatVariable(v dap.Variable) string {
	s := v.Name
	if v.Type != "" {
		s += " " + v.Type
	}
	s += " = " + truncateRunes(v.Value, valueRunes)
	if v.VariablesReference > 0 {
		s += fmt.Sprintf(" [ref %d]", v.VariablesReference)
	}
	return s
}

// writeExcerpt writes the lines around line, 1-based, marking it.
func writeExcerpt(b *strings.Builder, lines []string, line, around int) {
	if line < 1 || line > len(lines) {
		return
	}
	first, last := max(1, line-around), min(len(lines), line+around)
	width := max(4, len(strconv.Itoa(last)))
	for n := first; n <= last; n++ {
		marker := ' '
		if n == line {
			marker = '>'
		}
		fmt.Fprintf(b, "%c%*d | %s\n", marker, width, n, truncateRunes(lines[n-1], sourceLineRunes))
	}
}

func writeIndented(b *strings.Builder, text, indent string) {
	for _, l := range splitLines(strings.TrimRight(text, "\n")) {
		b.WriteString(indent + l + "\n")
	}
}

func splitLines(s string) []string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// adapterMessage returns the adapter's message without the RPC status
// wrapping it.
func adapterMessage(err error) string {
	if st, ok := status.FromError(err); ok {
		return st.Message()
	}
	return err.Error()
}

// adapterBanners start the lines adapters print to their debug console
// on every session. They say nothing about the program and point to a
// console of the adapter's own, which this tool is not.
var adapterBanners = []string{
	"Type 'dlv help' for list of commands.",
	"To get started with the debug console try ",
	"For more information visit https://lldb.llvm.org/use/lldbdap.html",
}

// withoutAdapterBanners returns the output without the lines of adapter
// banners. Only debugger messages can be banners: the program's own
// output is kept whole.
func withoutAdapterBanners(out dap.OutputEventBody) string {
	// DAP assumes console when an adapter names no category.
	if out.Category != "console" && out.Category != "" {
		return out.Output
	}
	var b strings.Builder
	for _, line := range strings.SplitAfter(out.Output, "\n") {
		text := strings.TrimSpace(line)
		if !slices.ContainsFunc(adapterBanners, func(p string) bool { return strings.HasPrefix(text, p) }) {
			b.WriteString(line)
		}
	}
	return b.String()
}
