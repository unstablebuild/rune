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

package debugrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-dap"
	"github.com/unstablebuild/rune-go-sdk/api/debugapi"
	"github.com/unstablebuild/rune-go-sdk/api/debugapi/debugrpc"
	"github.com/unstablebuild/rune-go-sdk/api/schemeapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/joincontext"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"unstable.build/rune/internal/workspace/workspacerpc"
)

var _ debugrpc.DebuggerServer = (*Server)(nil)
var _ io.Closer = (*Server)(nil)

// releaseTimeout bounds the disconnect of a session whose stream ended
// before the session did.
const releaseTimeout = 5 * time.Second

const (
	// processTimeout bounds how long the command line of a process to
	// attach to is looked up for.
	processTimeout = 2 * time.Second
	// maxProcessRunes bounds that command line, which for some programs,
	// such as those of a JVM, runs to many pages.
	maxProcessRunes = 1000
)

// Server implements DebuggerServer by wrapping a debugapi.Debugger.
//
// gRPC dispatches each request on grpc-go's goroutine pool without the host
// holding the event-loop locker, so the wrapped Debugger must be safe for
// concurrent use.
type Server struct {
	debugrpc.UnimplementedDebuggerServer
	debugger   debugapi.Debugger
	exec       schemeapi.Executor
	authorizer workspacerpc.CommandAuthorizer
	ctx        context.Context
	cancelCtx  func()

	mu sync.Mutex // guards targets
	// targets holds, by session ID, the words that tell what the open
	// sessions debug with, since Launch and Attach only carry the ID.
	targets map[string][]string
}

// NewServer creates a new Server wrapping the given Debugger. d must be safe
// for concurrent use; see the Server doc comment.
//
// Launch and Attach only reach d once authorizer allows them. The debug
// adapter starts and controls programs itself, where no executor sees it, so
// authorizer gets a command that describes the request instead of one that
// is started. exec runs on the host of d, and is used to tell which process
// an Attach is for.
func NewServer(
	d debugapi.Debugger, exec schemeapi.Executor, authorizer workspacerpc.CommandAuthorizer,
) *Server {
	if authorizer == nil {
		panic("debugrpc: CommandAuthorizer is required")
	}
	ctx, cancelCtx := context.WithCancel(context.Background())
	return &Server{
		ctx: ctx, cancelCtx: cancelCtx, debugger: d, exec: exec, authorizer: authorizer,
		targets: make(map[string][]string),
	}
}

// Register registers this server with the given gRPC server.
func (s *Server) Register(srv *grpc.Server) {
	debugrpc.RegisterDebuggerServer(srv, s)
}

// CreateSession implements DebuggerServer. It creates a new
// session via the wrapped Debugger and streams the resulting
// SessionEvents back to the client. The first message is a
// SessionOpened carrying the new sessionID and adapter
// capabilities; subsequent messages carry DAP events; a final
// SessionClosed terminates the stream.
func (s *Server) CreateSession(
	req *debugrpc.CreateSessionRequest,
	stream grpc.ServerStreamingServer[debugrpc.SessionEvent],
) error {
	return s.serveSession(stream, []string{req.GetLangId()}, func(
		ctx context.Context, sub debugapi.EventSubscriber,
	) (string, *dap.Capabilities, error) {
		return s.debugger.CreateSession(ctx, req.GetLangId(),
			clientCapabilitiesFromProto(req.GetClient()), sub)
	})
}

// CreateSessionConnect implements DebuggerServer. It is
// CreateSession against an adapter already listening at the
// requested address. The address is authorized with the Launch
// or Attach that follows, so that one session asks once.
func (s *Server) CreateSessionConnect(
	req *debugrpc.CreateSessionConnectRequest,
	stream grpc.ServerStreamingServer[debugrpc.SessionEvent],
) error {
	target := []string{req.GetLangId(), "--connect", req.GetAddress()}
	return s.serveSession(stream, target, func(
		ctx context.Context, sub debugapi.EventSubscriber,
	) (string, *dap.Capabilities, error) {
		return s.debugger.CreateSessionConnect(ctx, req.GetLangId(),
			req.GetAddress(), clientCapabilitiesFromProto(req.GetClient()), sub)
	})
}

// serveSession creates a session with create and streams its
// SessionEvents to the client until the session closes, the stream
// is cancelled or the server shuts down. A session whose stream ends
// first is disconnected, so a closed or restarted extension does not
// leave its adapter and debuggee running. target tells what the
// session debugs with.
func (s *Server) serveSession(
	stream grpc.ServerStreamingServer[debugrpc.SessionEvent],
	target []string,
	create func(ctx context.Context, sub debugapi.EventSubscriber) (string, *dap.Capabilities, error),
) error {
	ctx, cancel := joincontext.New(stream.Context(), s.ctx)
	defer cancel()

	sub := newStreamSubscriber(stream)
	defer sub.detach()
	sessionID, caps, err := create(ctx, sub)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.targets[sessionID] = target
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.targets, sessionID)
	}()

	err = sub.send(&debugrpc.SessionEvent{
		Payload: &debugrpc.SessionEvent_Opened{Opened: &debugrpc.SessionOpened{
			SessionId:    sessionID,
			Capabilities: capabilitiesToProto(caps),
		}},
	})
	if err == nil {
		// Block until the subscriber observes a session close, the
		// stream context is cancelled, or the server is shutting
		// down. Errors from sub.run propagate back as the stream
		// status code.
		err = sub.run(ctx)
	}
	sub.detach()
	if !sub.sessionEnded() {
		s.releaseSession(sessionID)
	}
	return err
}

// releaseSession disconnects a session whose stream ended before the
// session did. Empty arguments let the adapter apply its default:
// terminate a launched debuggee, detach from an attached one.
func (s *Server) releaseSession(sessionID string) {
	// s.ctx is cancelled when the server is closing, which is one of
	// the cases that needs the disconnect.
	ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
	defer cancel()
	if err := s.debugger.Disconnect(ctx, sessionID, &dap.DisconnectArguments{}); err != nil {
		slog.Debug("disconnect orphaned debug session",
			"session", sessionID, "error", err)
	}
}

// streamSubscriber adapts a server-side SessionEvent stream to
// the debugapi.EventSubscriber interface. Events are forwarded
// to the stream synchronously; OnClose terminates the stream's
// run loop.
type streamSubscriber struct {
	stream grpc.ServerStreamingServer[debugrpc.SessionEvent]

	// mu is held across stream.Send: a stream must not be sent on
	// from two goroutines at once, nor after detach, which runs when
	// its handler returns.
	mu       sync.Mutex
	closed   bool
	ended    bool
	done     chan struct{}
	closeErr error
}

func newStreamSubscriber(
	stream grpc.ServerStreamingServer[debugrpc.SessionEvent],
) *streamSubscriber {
	return &streamSubscriber{
		stream: stream,
		done:   make(chan struct{}),
	}
}

// OnEvent implements debugapi.EventSubscriber.
func (s *streamSubscriber) OnEvent(ev dap.EventMessage) {
	pb, err := dapEventToProto(ev)
	if err != nil {
		return
	}
	_ = s.send(&debugrpc.SessionEvent{
		Payload: &debugrpc.SessionEvent_DapEvent{DapEvent: pb},
	})
}

// OnClose implements debugapi.EventSubscriber.
func (s *streamSubscriber) OnClose(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	if s.closed {
		return
	}
	_ = s.stream.Send(&debugrpc.SessionEvent{
		Payload: &debugrpc.SessionEvent_Closed{
			Closed: &debugrpc.SessionClosed{Reason: reason},
		},
	})
	s.closeLocked()
}

// send forwards ev to the stream unless the subscriber is closed. A
// failed send closes the subscriber and is reported by run.
func (s *streamSubscriber) send(ev *debugrpc.SessionEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.closeErr
	}
	if err := s.stream.Send(ev); err != nil {
		s.closeErr = err
		s.closeLocked()
		return err
	}
	return nil
}

// detach stops forwarding to the stream. It is idempotent.
func (s *streamSubscriber) detach() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closeLocked()
	}
}

func (s *streamSubscriber) closeLocked() {
	s.closed = true
	close(s.done)
}

// sessionEnded reports whether the session closed (OnClose ran), as
// opposed to its stream failing or being cancelled first.
func (s *streamSubscriber) sessionEnded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended
}

// run blocks until the subscriber reports a close or ctx is
// cancelled.
func (s *streamSubscriber) run(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		s.mu.Lock()
		err := s.closeErr
		s.mu.Unlock()
		return err
	}
}

// dapEventToProto, dapEventFromProto, and clientCapabilitiesFromProto
// are aliases for the helpers defined alongside the Client.
func dapEventToProto(ev dap.EventMessage) (*debugrpc.Event, error) {
	body, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	name := ""
	if e := ev.GetEvent(); e != nil {
		name = e.Event
	}
	return &debugrpc.Event{Event: name, Body: body}, nil
}

// decodeExtra decodes the JSON object carried in a launch/attach
// request's extra field. An empty field decodes to nil.
func decodeExtra(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "extra: %v", err)
	}
	extra, ok := v.(map[string]any)
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument,
			"extra: must be a JSON object, got %s", raw)
	}
	return extra, nil
}

func clientCapabilitiesFromProto(c *debugrpc.ClientCapabilities) debugapi.ClientCapabilities {
	if c == nil {
		return debugapi.ClientCapabilities{}
	}
	return debugapi.ClientCapabilities{
		ClientID:                     c.GetClientId(),
		ClientName:                   c.GetClientName(),
		Locale:                       c.GetLocale(),
		LinesStartAt1:                c.GetLinesStartAt_1(),
		ColumnsStartAt1:              c.GetColumnsStartAt_1(),
		PathFormat:                   c.GetPathFormat(),
		SupportsVariableType:         c.GetSupportsVariableType(),
		SupportsVariablePaging:       c.GetSupportsVariablePaging(),
		SupportsRunInTerminalRequest: c.GetSupportsRunInTerminalRequest(),
		SupportsMemoryReferences:     c.GetSupportsMemoryReferences(),
		SupportsProgressReporting:    c.GetSupportsProgressReporting(),
		SupportsInvalidatedEvent:     c.GetSupportsInvalidatedEvent(),
		SupportsMemoryEvent:          c.GetSupportsMemoryEvent(),
	}
}

// authorize returns an error unless the request cmd describes is
// allowed. It may wait for the user, for as long as ctx lasts.
func (s *Server) authorize(ctx context.Context, cmd workspaceapi.Cmd) error {
	if err := s.authorizer.AuthorizeCommand(ctx, cmd); err != nil {
		return fmt.Errorf("authorize debugger: %w", err)
	}
	return nil
}

// describe returns the command that tells an authorizer, and the user,
// what a request does. Its syntax is the one of the agent's debugger
// tool, with every argument of the request in it: what is left out is
// allowed unseen.
func (s *Server) describe(verb, sessionID string, words ...string) workspaceapi.Cmd {
	s.mu.Lock()
	defer s.mu.Unlock()
	return workspaceapi.Cmd{
		Path: "debugger",
		Args: slices.Concat([]string{verb}, s.targets[sessionID], words),
	}
}

func (s *Server) describeLaunch(sessionID string, args debugapi.LaunchRequestArguments) workspaceapi.Cmd {
	var words []string
	for _, name := range slices.Sorted(maps.Keys(args.Env)) {
		words = append(words, "-e", name+"="+args.Env[name])
	}
	if args.StopOnEntry {
		words = append(words, "--stop-on-entry")
	}
	if args.NoDebug {
		words = append(words, "--no-debug")
	}
	words = append(words, setFlags(args.Extra)...)
	words = append(words, "--", args.Program)
	cmd := s.describe("launch", sessionID, append(words, args.Args...)...)
	cmd.Dir = args.Cwd
	return cmd
}

func (s *Server) describeAttach(
	ctx context.Context, sessionID string, args debugapi.AttachRequestArguments,
) workspaceapi.Cmd {
	var words []string
	if args.PID != 0 {
		words = append(words, strconv.Itoa(args.PID))
		if process := s.processCommand(ctx, args.PID); process != "" {
			words = append(words, "--process", process)
		}
	}
	words = append(words, setFlags(args.Extra)...)
	if args.Program != "" {
		words = append(words, "--", args.Program)
	}
	return s.describe("attach", sessionID, words...)
}

// setFlags renders the adapter arguments of a request as --set flags,
// whose values are JSON when they parse as JSON and strings otherwise.
func setFlags(extra map[string]any) []string {
	var flags []string
	for _, key := range slices.Sorted(maps.Keys(extra)) {
		value, ok := extra[key].(string)
		if !ok || json.Valid([]byte(value)) {
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			// extra was decoded from JSON, so it encodes.
			_ = enc.Encode(extra[key])
			value = strings.TrimSuffix(b.String(), "\n")
		}
		flags = append(flags, "--set", key+"="+value)
	}
	return flags
}

// processCommand returns the command line of the process pid of the
// debugger's host, or "" when it cannot tell.
func (s *Server) processCommand(ctx context.Context, pid int) string {
	ctx, cancel := context.WithTimeout(ctx, processTimeout)
	defer cancel()
	var out bytes.Buffer
	exited := make(chan error, 1)
	_, err := s.exec.StartCommand(ctx, workspaceapi.Cmd{
		Path:    "ps",
		Args:    []string{"-ww", "-o", "command=", "-p", strconv.Itoa(pid)},
		Stdout:  &out,
		Watcher: workspaceapi.ChanProcessWatcher(exited),
	})
	if err == nil {
		select {
		case err = <-exited:
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err != nil {
		slog.Debug("look up process to attach to", "pid", pid, "error", err)
		return ""
	}
	line := []rune(strings.TrimSpace(out.String()))
	if len(line) > maxProcessRunes {
		return string(line[:maxProcessRunes]) + "…"
	}
	return string(line)
}

// Launch implements DebuggerServer.
func (s *Server) Launch(ctx context.Context, req *debugrpc.LaunchRequest) (*debugrpc.LaunchResponse, error) {
	extra, err := decodeExtra(req.GetExtra())
	if err != nil {
		return nil, err
	}
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := debugapi.LaunchRequestArguments{
		Program:     req.GetProgram(),
		Args:        req.GetArgs(),
		Cwd:         req.GetCwd(),
		Env:         req.GetEnv(),
		StopOnEntry: req.GetStopOnEntry(),
		NoDebug:     req.GetNoDebug(),
		Extra:       extra,
	}

	if err := s.authorize(ctx, s.describeLaunch(req.GetSessionId(), args)); err != nil {
		return nil, err
	}
	if err := s.debugger.Launch(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}

	return &debugrpc.LaunchResponse{}, nil
}

// Attach implements DebuggerServer.
func (s *Server) Attach(ctx context.Context, req *debugrpc.AttachRequest) (*debugrpc.AttachResponse, error) {
	extra, err := decodeExtra(req.GetExtra())
	if err != nil {
		return nil, err
	}
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := debugapi.AttachRequestArguments{
		PID:     int(req.GetPid()),
		Program: req.GetProgram(),
		Extra:   extra,
	}

	if err := s.authorize(ctx, s.describeAttach(ctx, req.GetSessionId(), args)); err != nil {
		return nil, err
	}
	if err := s.debugger.Attach(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}

	return &debugrpc.AttachResponse{}, nil
}

// ConfigurationDone implements DebuggerServer.
func (s *Server) ConfigurationDone(ctx context.Context, req *debugrpc.ConfigurationDoneRequest) (*debugrpc.ConfigurationDoneResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	if err := s.debugger.ConfigurationDone(ctx, req.GetSessionId()); err != nil {
		return nil, err
	}
	return &debugrpc.ConfigurationDoneResponse{}, nil
}

// Disconnect implements DebuggerServer.
func (s *Server) Disconnect(ctx context.Context, req *debugrpc.DisconnectRequest) (*debugrpc.DisconnectResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.DisconnectArguments{
		Restart:           req.GetRestart(),
		TerminateDebuggee: req.GetTerminateDebuggee(),
		SuspendDebuggee:   req.GetSuspendDebuggee(),
	}

	if err := s.debugger.Disconnect(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}

	return &debugrpc.DisconnectResponse{}, nil
}

// Terminate implements DebuggerServer.
func (s *Server) Terminate(ctx context.Context, req *debugrpc.TerminateRequest) (*debugrpc.TerminateResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.TerminateArguments{
		Restart: req.GetRestart(),
	}

	if err := s.debugger.Terminate(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}

	return &debugrpc.TerminateResponse{}, nil
}

// Restart implements DebuggerServer.
func (s *Server) Restart(ctx context.Context, req *debugrpc.RestartRequest) (*debugrpc.RestartResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	if err := s.debugger.Restart(ctx, req.GetSessionId()); err != nil {
		return nil, err
	}
	return &debugrpc.RestartResponse{}, nil
}

// SetBreakpoints implements DebuggerServer.
func (s *Server) SetBreakpoints(ctx context.Context, req *debugrpc.SetBreakpointsRequest) (*debugrpc.SetBreakpointsResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.SetBreakpointsArguments{
		Source:         sourceFromProto(req.GetSource()),
		Breakpoints:    sourceBreakpointsFromProto(req.GetBreakpoints()),
		SourceModified: req.GetSourceModified(),
	}

	bps, err := s.debugger.SetBreakpoints(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.SetBreakpointsResponse{
		Breakpoints: breakpointsToProto(bps),
	}, nil
}

// SetFunctionBreakpoints implements DebuggerServer.
func (s *Server) SetFunctionBreakpoints(ctx context.Context, req *debugrpc.SetFunctionBreakpointsRequest) (*debugrpc.SetFunctionBreakpointsResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.SetFunctionBreakpointsArguments{
		Breakpoints: functionBreakpointsFromProto(req.GetBreakpoints()),
	}

	bps, err := s.debugger.SetFunctionBreakpoints(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.SetFunctionBreakpointsResponse{
		Breakpoints: breakpointsToProto(bps),
	}, nil
}

// SetExceptionBreakpoints implements DebuggerServer.
func (s *Server) SetExceptionBreakpoints(ctx context.Context, req *debugrpc.SetExceptionBreakpointsRequest) (*debugrpc.SetExceptionBreakpointsResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.SetExceptionBreakpointsArguments{
		Filters: req.GetFilters(),
	}

	bps, err := s.debugger.SetExceptionBreakpoints(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.SetExceptionBreakpointsResponse{
		Breakpoints: breakpointsToProto(bps),
	}, nil
}

// Continue implements DebuggerServer.
func (s *Server) Continue(ctx context.Context, req *debugrpc.ContinueRequest) (*debugrpc.ContinueResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.ContinueArguments{
		ThreadId:     int(req.GetThreadId()),
		SingleThread: req.GetSingleThread(),
	}

	resp, err := s.debugger.Continue(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.ContinueResponse{
		AllThreadsContinued: resp.AllThreadsContinued,
	}, nil
}

// Pause implements DebuggerServer.
func (s *Server) Pause(ctx context.Context, req *debugrpc.PauseRequest) (*debugrpc.PauseResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.PauseArguments{
		ThreadId: int(req.GetThreadId()),
	}

	if err := s.debugger.Pause(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}
	return &debugrpc.PauseResponse{}, nil
}

// Next implements DebuggerServer.
func (s *Server) Next(ctx context.Context, req *debugrpc.NextRequest) (*debugrpc.NextResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.NextArguments{
		ThreadId:     int(req.GetThreadId()),
		SingleThread: req.GetSingleThread(),
		Granularity:  dap.SteppingGranularity(req.GetGranularity()),
	}

	if err := s.debugger.Next(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}
	return &debugrpc.NextResponse{}, nil
}

// StepIn implements DebuggerServer.
func (s *Server) StepIn(ctx context.Context, req *debugrpc.StepInRequest) (*debugrpc.StepInResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.StepInArguments{
		ThreadId:     int(req.GetThreadId()),
		SingleThread: req.GetSingleThread(),
		TargetId:     int(req.GetTargetId()),
		Granularity:  dap.SteppingGranularity(req.GetGranularity()),
	}

	if err := s.debugger.StepIn(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}
	return &debugrpc.StepInResponse{}, nil
}

// StepOut implements DebuggerServer.
func (s *Server) StepOut(ctx context.Context, req *debugrpc.StepOutRequest) (*debugrpc.StepOutResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.StepOutArguments{
		ThreadId:     int(req.GetThreadId()),
		SingleThread: req.GetSingleThread(),
		Granularity:  dap.SteppingGranularity(req.GetGranularity()),
	}

	if err := s.debugger.StepOut(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}
	return &debugrpc.StepOutResponse{}, nil
}

// StepBack implements DebuggerServer.
func (s *Server) StepBack(ctx context.Context, req *debugrpc.StepBackRequest) (*debugrpc.StepBackResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.StepBackArguments{
		ThreadId:     int(req.GetThreadId()),
		SingleThread: req.GetSingleThread(),
		Granularity:  dap.SteppingGranularity(req.GetGranularity()),
	}

	if err := s.debugger.StepBack(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}
	return &debugrpc.StepBackResponse{}, nil
}

// ReverseContinue implements DebuggerServer.
func (s *Server) ReverseContinue(ctx context.Context, req *debugrpc.ReverseContinueRequest) (*debugrpc.ReverseContinueResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.ReverseContinueArguments{
		ThreadId:     int(req.GetThreadId()),
		SingleThread: req.GetSingleThread(),
	}

	if err := s.debugger.ReverseContinue(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}
	return &debugrpc.ReverseContinueResponse{}, nil
}

// Threads implements DebuggerServer.
func (s *Server) Threads(ctx context.Context, req *debugrpc.ThreadsRequest) (*debugrpc.ThreadsResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	threads, err := s.debugger.Threads(ctx, req.GetSessionId())
	if err != nil {
		return nil, err
	}

	return &debugrpc.ThreadsResponse{
		Threads: threadsToProto(threads),
	}, nil
}

// StackTrace implements DebuggerServer.
func (s *Server) StackTrace(ctx context.Context, req *debugrpc.StackTraceRequest) (*debugrpc.StackTraceResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.StackTraceArguments{
		ThreadId:   int(req.GetThreadId()),
		StartFrame: int(req.GetStartFrame()),
		Levels:     int(req.GetLevels()),
	}

	resp, err := s.debugger.StackTrace(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.StackTraceResponse{
		StackFrames: stackFramesToProto(resp.StackFrames),
		TotalFrames: int32(resp.TotalFrames),
	}, nil
}

// Scopes implements DebuggerServer.
func (s *Server) Scopes(ctx context.Context, req *debugrpc.ScopesRequest) (*debugrpc.ScopesResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.ScopesArguments{
		FrameId: int(req.GetFrameId()),
	}

	scopes, err := s.debugger.Scopes(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.ScopesResponse{
		Scopes: scopesToProto(scopes),
	}, nil
}

// Variables implements DebuggerServer.
func (s *Server) Variables(ctx context.Context, req *debugrpc.VariablesRequest) (*debugrpc.VariablesResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.VariablesArguments{
		VariablesReference: int(req.GetVariablesReference()),
		Filter:             req.GetFilter(),
		Start:              int(req.GetStart()),
		Count:              int(req.GetCount()),
	}

	vars, err := s.debugger.Variables(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.VariablesResponse{
		Variables: variablesToProto(vars),
	}, nil
}

// SetVariable implements DebuggerServer.
func (s *Server) SetVariable(ctx context.Context, req *debugrpc.SetVariableRequest) (*debugrpc.SetVariableResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.SetVariableArguments{
		VariablesReference: int(req.GetVariablesReference()),
		Name:               req.GetName(),
		Value:              req.GetValue(),
	}

	resp, err := s.debugger.SetVariable(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.SetVariableResponse{
		Value:              resp.Value,
		Type:               resp.Type,
		VariablesReference: int32(resp.VariablesReference),
		NamedVariables:     int32(resp.NamedVariables),
		IndexedVariables:   int32(resp.IndexedVariables),
	}, nil
}

// Source implements DebuggerServer.
func (s *Server) Source(ctx context.Context, req *debugrpc.SourceRequest) (*debugrpc.SourceResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.SourceArguments{
		SourceReference: int(req.GetSourceReference()),
		Source:          sourceFromProtoPtr(req.GetSource()),
	}

	resp, err := s.debugger.Source(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.SourceResponse{
		Content:  resp.Content,
		MimeType: resp.MimeType,
	}, nil
}

// Evaluate implements DebuggerServer.
func (s *Server) Evaluate(ctx context.Context, req *debugrpc.EvaluateRequest) (*debugrpc.EvaluateResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.EvaluateArguments{
		Expression: req.GetExpression(),
		FrameId:    int(req.GetFrameId()),
		Context:    req.GetContext(),
	}

	resp, err := s.debugger.Evaluate(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.EvaluateResponse{
		Result:             resp.Result,
		Type:               resp.Type,
		VariablesReference: int32(resp.VariablesReference),
		NamedVariables:     int32(resp.NamedVariables),
		IndexedVariables:   int32(resp.IndexedVariables),
		MemoryReference:    resp.MemoryReference,
	}, nil
}

// SetExpression implements DebuggerServer.
func (s *Server) SetExpression(ctx context.Context, req *debugrpc.SetExpressionRequest) (*debugrpc.SetExpressionResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.SetExpressionArguments{
		Expression: req.GetExpression(),
		Value:      req.GetValue(),
		FrameId:    int(req.GetFrameId()),
	}

	resp, err := s.debugger.SetExpression(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.SetExpressionResponse{
		Value:              resp.Value,
		Type:               resp.Type,
		VariablesReference: int32(resp.VariablesReference),
		NamedVariables:     int32(resp.NamedVariables),
		IndexedVariables:   int32(resp.IndexedVariables),
	}, nil
}

// Completions implements DebuggerServer.
func (s *Server) Completions(ctx context.Context, req *debugrpc.CompletionsRequest) (*debugrpc.CompletionsResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.CompletionsArguments{
		FrameId: int(req.GetFrameId()),
		Text:    req.GetText(),
		Column:  int(req.GetColumn()),
		Line:    int(req.GetLine()),
	}

	items, err := s.debugger.Completions(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.CompletionsResponse{
		Targets: completionItemsToProto(items),
	}, nil
}

// ExceptionInfo implements DebuggerServer.
func (s *Server) ExceptionInfo(ctx context.Context, req *debugrpc.ExceptionInfoRequest) (*debugrpc.ExceptionInfoResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.ExceptionInfoArguments{
		ThreadId: int(req.GetThreadId()),
	}

	resp, err := s.debugger.ExceptionInfo(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.ExceptionInfoResponse{
		ExceptionId: resp.ExceptionId,
		Description: resp.Description,
		BreakMode:   string(resp.BreakMode),
	}, nil
}

// Modules implements DebuggerServer.
func (s *Server) Modules(ctx context.Context, req *debugrpc.ModulesRequest) (*debugrpc.ModulesResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.ModulesArguments{
		StartModule: int(req.GetStartModule()),
		ModuleCount: int(req.GetModuleCount()),
	}

	resp, err := s.debugger.Modules(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.ModulesResponse{
		Modules:      modulesToProto(resp.Modules),
		TotalModules: int32(resp.TotalModules),
	}, nil
}

// LoadedSources implements DebuggerServer.
func (s *Server) LoadedSources(ctx context.Context, req *debugrpc.LoadedSourcesRequest) (*debugrpc.LoadedSourcesResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	sources, err := s.debugger.LoadedSources(ctx, req.GetSessionId())
	if err != nil {
		return nil, err
	}

	return &debugrpc.LoadedSourcesResponse{
		Sources: sourcesToProto(sources),
	}, nil
}

// ReadMemory implements DebuggerServer.
func (s *Server) ReadMemory(ctx context.Context, req *debugrpc.ReadMemoryRequest) (*debugrpc.ReadMemoryResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.ReadMemoryArguments{
		MemoryReference: req.GetMemoryReference(),
		Offset:          int(req.GetOffset()),
		Count:           int(req.GetCount()),
	}

	resp, err := s.debugger.ReadMemory(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.ReadMemoryResponse{
		Address:         resp.Address,
		UnreadableBytes: int32(resp.UnreadableBytes),
		Data:            []byte(resp.Data),
	}, nil
}

// WriteMemory implements DebuggerServer.
func (s *Server) WriteMemory(ctx context.Context, req *debugrpc.WriteMemoryRequest) (*debugrpc.WriteMemoryResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.WriteMemoryArguments{
		MemoryReference: req.GetMemoryReference(),
		Offset:          int(req.GetOffset()),
		Data:            string(req.GetData()),
		AllowPartial:    req.GetAllowPartial(),
	}

	resp, err := s.debugger.WriteMemory(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.WriteMemoryResponse{
		Offset:       int64(resp.Offset),
		BytesWritten: int32(resp.BytesWritten),
	}, nil
}

// Disassemble implements DebuggerServer.
func (s *Server) Disassemble(ctx context.Context, req *debugrpc.DisassembleRequest) (*debugrpc.DisassembleResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.DisassembleArguments{
		MemoryReference:   req.GetMemoryReference(),
		Offset:            int(req.GetOffset()),
		InstructionOffset: int(req.GetInstructionOffset()),
		InstructionCount:  int(req.GetInstructionCount()),
		ResolveSymbols:    req.GetResolveSymbols(),
	}

	instructions, err := s.debugger.Disassemble(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.DisassembleResponse{
		Instructions: instructionsToProto(instructions),
	}, nil
}

// GotoTargets implements DebuggerServer.
func (s *Server) GotoTargets(ctx context.Context, req *debugrpc.GotoTargetsRequest) (*debugrpc.GotoTargetsResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.GotoTargetsArguments{
		Source: sourceFromProto(req.GetSource()),
		Line:   int(req.GetLine()),
		Column: int(req.GetColumn()),
	}

	targets, err := s.debugger.GotoTargets(ctx, req.GetSessionId(), args)
	if err != nil {
		return nil, err
	}

	return &debugrpc.GotoTargetsResponse{
		Targets: gotoTargetsToProto(targets),
	}, nil
}

// Goto implements DebuggerServer.
func (s *Server) Goto(ctx context.Context, req *debugrpc.GotoRequest) (*debugrpc.GotoResponse, error) {
	ctx, cancel := joincontext.New(ctx, s.ctx)
	defer cancel()
	args := &dap.GotoArguments{
		ThreadId: int(req.GetThreadId()),
		TargetId: int(req.GetTargetId()),
	}

	if err := s.debugger.Goto(ctx, req.GetSessionId(), args); err != nil {
		return nil, err
	}

	return &debugrpc.GotoResponse{}, nil
}

// Close closes all resources associated with this Server.
func (s *Server) Close() error {
	s.cancelCtx()
	return nil
}

func capabilitiesToProto(c *dap.Capabilities) *debugrpc.Capabilities {
	if c == nil {
		return nil
	}
	return &debugrpc.Capabilities{
		SupportsConfigurationDoneRequest:      c.SupportsConfigurationDoneRequest,
		SupportsFunctionBreakpoints:           c.SupportsFunctionBreakpoints,
		SupportsConditionalBreakpoints:        c.SupportsConditionalBreakpoints,
		SupportsHitConditionalBreakpoints:     c.SupportsHitConditionalBreakpoints,
		SupportsEvaluateForHovers:             c.SupportsEvaluateForHovers,
		SupportsStepBack:                      c.SupportsStepBack,
		SupportsSetVariable:                   c.SupportsSetVariable,
		SupportsRestartFrame:                  c.SupportsRestartFrame,
		SupportsGotoTargetsRequest:            c.SupportsGotoTargetsRequest,
		SupportsStepInTargetsRequest:          c.SupportsStepInTargetsRequest,
		SupportsCompletionsRequest:            c.SupportsCompletionsRequest,
		SupportsModulesRequest:                c.SupportsModulesRequest,
		SupportsRestartRequest:                c.SupportsRestartRequest,
		SupportsExceptionOptions:              c.SupportsExceptionOptions,
		SupportsValueFormattingOptions:        c.SupportsValueFormattingOptions,
		SupportsExceptionInfoRequest:          c.SupportsExceptionInfoRequest,
		SupportTerminateDebuggee:              c.SupportTerminateDebuggee,
		SupportSuspendDebuggee:                c.SupportSuspendDebuggee,
		SupportsDelayedStackTraceLoading:      c.SupportsDelayedStackTraceLoading,
		SupportsLoadedSourcesRequest:          c.SupportsLoadedSourcesRequest,
		SupportsLogPoints:                     c.SupportsLogPoints,
		SupportsTerminateThreadsRequest:       c.SupportsTerminateThreadsRequest,
		SupportsSetExpression:                 c.SupportsSetExpression,
		SupportsTerminateRequest:              c.SupportsTerminateRequest,
		SupportsDataBreakpoints:               c.SupportsDataBreakpoints,
		SupportsReadMemoryRequest:             c.SupportsReadMemoryRequest,
		SupportsWriteMemoryRequest:            c.SupportsWriteMemoryRequest,
		SupportsDisassembleRequest:            c.SupportsDisassembleRequest,
		SupportsCancelRequest:                 c.SupportsCancelRequest,
		SupportsBreakpointLocationsRequest:    c.SupportsBreakpointLocationsRequest,
		SupportsClipboardContext:              c.SupportsClipboardContext,
		SupportsSteppingGranularity:           c.SupportsSteppingGranularity,
		SupportsInstructionBreakpoints:        c.SupportsInstructionBreakpoints,
		SupportsExceptionFilterOptions:        c.SupportsExceptionFilterOptions,
		SupportsSingleThreadExecutionRequests: c.SupportsSingleThreadExecutionRequests,
	}
}

func sourceFromProto(s *debugrpc.Source) dap.Source {
	if s == nil {
		return dap.Source{}
	}
	return dap.Source{
		Name:             s.GetName(),
		Path:             s.GetPath(),
		SourceReference:  int(s.GetSourceReference()),
		PresentationHint: s.GetPresentationHint(),
		Origin:           s.GetOrigin(),
	}
}

func sourceFromProtoPtr(s *debugrpc.Source) *dap.Source {
	if s == nil {
		return nil
	}
	src := sourceFromProto(s)
	return &src
}

func sourceToProto(s *dap.Source) *debugrpc.Source {
	if s == nil {
		return nil
	}
	return &debugrpc.Source{
		Name:             s.Name,
		Path:             s.Path,
		SourceReference:  int32(s.SourceReference),
		PresentationHint: string(s.PresentationHint),
		Origin:           s.Origin,
	}
}

func sourcesToProto(sources []dap.Source) []*debugrpc.Source {
	result := make([]*debugrpc.Source, len(sources))
	for i := range sources {
		result[i] = sourceToProto(&sources[i])
	}
	return result
}

func sourceBreakpointsFromProto(bps []*debugrpc.SourceBreakpoint) []dap.SourceBreakpoint {
	result := make([]dap.SourceBreakpoint, len(bps))
	for i, bp := range bps {
		result[i] = dap.SourceBreakpoint{
			Line:         int(bp.GetLine()),
			Column:       int(bp.GetColumn()),
			Condition:    bp.GetCondition(),
			HitCondition: bp.GetHitCondition(),
			LogMessage:   bp.GetLogMessage(),
		}
	}
	return result
}

func functionBreakpointsFromProto(bps []*debugrpc.FunctionBreakpoint) []dap.FunctionBreakpoint {
	result := make([]dap.FunctionBreakpoint, len(bps))
	for i, bp := range bps {
		result[i] = dap.FunctionBreakpoint{
			Name:         bp.GetName(),
			Condition:    bp.GetCondition(),
			HitCondition: bp.GetHitCondition(),
		}
	}
	return result
}

func breakpointsToProto(bps []dap.Breakpoint) []*debugrpc.Breakpoint {
	result := make([]*debugrpc.Breakpoint, len(bps))
	for i, bp := range bps {
		result[i] = &debugrpc.Breakpoint{
			Id:                   int32(bp.Id),
			Verified:             bp.Verified,
			Message:              bp.Message,
			Source:               sourceToProto(bp.Source),
			Line:                 int32(bp.Line),
			Column:               int32(bp.Column),
			EndLine:              int32(bp.EndLine),
			EndColumn:            int32(bp.EndColumn),
			InstructionReference: bp.InstructionReference,
			Offset:               int32(bp.Offset),
		}
	}
	return result
}

func threadsToProto(threads []dap.Thread) []*debugrpc.Thread {
	result := make([]*debugrpc.Thread, len(threads))
	for i, t := range threads {
		result[i] = &debugrpc.Thread{
			Id:   int32(t.Id),
			Name: t.Name,
		}
	}
	return result
}

func stackFramesToProto(frames []dap.StackFrame) []*debugrpc.StackFrame {
	result := make([]*debugrpc.StackFrame, len(frames))
	for i, f := range frames {
		var moduleId int32
		if mid, ok := f.ModuleId.(int); ok {
			moduleId = int32(mid)
		}
		result[i] = &debugrpc.StackFrame{
			Id:                          int32(f.Id),
			Name:                        f.Name,
			Source:                      sourceToProto(f.Source),
			Line:                        int32(f.Line),
			Column:                      int32(f.Column),
			EndLine:                     int32(f.EndLine),
			EndColumn:                   int32(f.EndColumn),
			CanRestart:                  f.CanRestart,
			InstructionPointerReference: f.InstructionPointerReference,
			ModuleId:                    moduleId,
			PresentationHint:            f.PresentationHint,
		}
	}
	return result
}

func scopesToProto(scopes []dap.Scope) []*debugrpc.Scope {
	result := make([]*debugrpc.Scope, len(scopes))
	for i, s := range scopes {
		result[i] = &debugrpc.Scope{
			Name:               s.Name,
			PresentationHint:   s.PresentationHint,
			VariablesReference: int32(s.VariablesReference),
			NamedVariables:     int32(s.NamedVariables),
			IndexedVariables:   int32(s.IndexedVariables),
			Expensive:          s.Expensive,
			Source:             sourceToProto(s.Source),
			Line:               int32(s.Line),
			Column:             int32(s.Column),
			EndLine:            int32(s.EndLine),
			EndColumn:          int32(s.EndColumn),
		}
	}
	return result
}

func variablesToProto(vars []dap.Variable) []*debugrpc.Variable {
	result := make([]*debugrpc.Variable, len(vars))
	for i, v := range vars {
		var hint string
		if v.PresentationHint != nil {
			hint = v.PresentationHint.Kind
		}
		result[i] = &debugrpc.Variable{
			Name:               v.Name,
			Value:              v.Value,
			Type:               v.Type,
			PresentationHint:   hint,
			EvaluateName:       v.EvaluateName,
			VariablesReference: int32(v.VariablesReference),
			NamedVariables:     int32(v.NamedVariables),
			IndexedVariables:   int32(v.IndexedVariables),
			MemoryReference:    v.MemoryReference,
		}
	}
	return result
}

func instructionsToProto(instructions []dap.DisassembledInstruction) []*debugrpc.DisassembledInstruction {
	result := make([]*debugrpc.DisassembledInstruction, len(instructions))
	for i, inst := range instructions {
		result[i] = &debugrpc.DisassembledInstruction{
			Address:          inst.Address,
			InstructionBytes: inst.InstructionBytes,
			Instruction:      inst.Instruction,
			Symbol:           inst.Symbol,
			Location:         sourceToProto(inst.Location),
			Line:             int32(inst.Line),
			Column:           int32(inst.Column),
			EndLine:          int32(inst.EndLine),
			EndColumn:        int32(inst.EndColumn),
		}
	}
	return result
}

func completionItemsToProto(items []dap.CompletionItem) []*debugrpc.CompletionItem {
	result := make([]*debugrpc.CompletionItem, len(items))
	for i, item := range items {
		result[i] = &debugrpc.CompletionItem{
			Label:           item.Label,
			Text:            item.Text,
			SortText:        item.SortText,
			Detail:          item.Detail,
			Type:            string(item.Type),
			Start:           int32(item.Start),
			Length:          int32(item.Length),
			SelectionStart:  int32(item.SelectionStart),
			SelectionLength: int32(item.SelectionLength),
		}
	}
	return result
}

func modulesToProto(modules []dap.Module) []*debugrpc.Module {
	result := make([]*debugrpc.Module, len(modules))
	for i, m := range modules {
		var id string
		switch v := m.Id.(type) {
		case int:
			id = string(rune(v))
		case string:
			id = v
		}
		result[i] = &debugrpc.Module{
			Id:             id,
			Name:           m.Name,
			Path:           m.Path,
			IsOptimized:    m.IsOptimized,
			IsUserCode:     m.IsUserCode,
			Version:        m.Version,
			SymbolStatus:   m.SymbolStatus,
			SymbolFilePath: m.SymbolFilePath,
			DateTimeStamp:  m.DateTimeStamp,
			AddressRange:   m.AddressRange,
		}
	}
	return result
}

func gotoTargetsToProto(targets []dap.GotoTarget) []*debugrpc.GotoTarget {
	result := make([]*debugrpc.GotoTarget, len(targets))
	for i, t := range targets {
		result[i] = &debugrpc.GotoTarget{
			Id:                          int32(t.Id),
			Label:                       t.Label,
			Line:                        int32(t.Line),
			Column:                      int32(t.Column),
			EndLine:                     int32(t.EndLine),
			EndColumn:                   int32(t.EndColumn),
			InstructionPointerReference: t.InstructionPointerReference,
		}
	}
	return result
}
