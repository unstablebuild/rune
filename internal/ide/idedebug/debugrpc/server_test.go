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

package debugrpc_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/debugapi"
	clientpkg "github.com/unstablebuild/rune-go-sdk/api/debugapi/debugrpc"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"unstable.build/rune/internal/ide/idedebug/debugrpc"
	"unstable.build/rune/internal/workspace/workspacetest"
)

// fakeDebugger is a minimal debugapi.Debugger implementation
// that the server-side debugrpc.Server wraps. Behaviour for
// CreateSession and CreateSessionConnect is fully controllable;
// Launch, Attach and Disconnect record their arguments; the rest is
// unimplemented because these tests focus on the session lifecycle.
type fakeDebugger struct {
	mu sync.Mutex

	// CreateSession and CreateSessionConnect behaviour.
	createCallsLang []string
	createCallsCaps []debugapi.ClientCapabilities
	connectCalls    [][2]string // {langID, addr}
	sessionID       string
	caps            *dap.Capabilities
	createErr       error
	// subscriberCh is signalled with the EventSubscriber once
	// CreateSession is invoked. Tests can use it to drive the
	// event stream after SessionOpened has reached the client.
	subscriberCh chan debugapi.EventSubscriber
	// blockCreate, if set, blocks CreateSession until closed.
	// Used to test caller-side cancellation while the adapter
	// is still starting up.
	blockCreate chan struct{}

	launchCalls     []debugapi.LaunchRequestArguments
	attachCalls     []debugapi.AttachRequestArguments
	disconnectCalls []string
}

func (f *fakeDebugger) CreateSession(
	ctx context.Context, langID string,
	client debugapi.ClientCapabilities, sub debugapi.EventSubscriber,
) (string, *dap.Capabilities, error) {
	f.mu.Lock()
	f.createCallsLang = append(f.createCallsLang, langID)
	f.createCallsCaps = append(f.createCallsCaps, client)
	f.mu.Unlock()
	return f.create(ctx, sub)
}

func (f *fakeDebugger) CreateSessionConnect(
	ctx context.Context, langID, addr string,
	client debugapi.ClientCapabilities, sub debugapi.EventSubscriber,
) (string, *dap.Capabilities, error) {
	f.mu.Lock()
	f.connectCalls = append(f.connectCalls, [2]string{langID, addr})
	f.createCallsCaps = append(f.createCallsCaps, client)
	f.mu.Unlock()
	return f.create(ctx, sub)
}

func (f *fakeDebugger) create(
	ctx context.Context, sub debugapi.EventSubscriber,
) (string, *dap.Capabilities, error) {
	f.mu.Lock()
	err := f.createErr
	sid := f.sessionID
	caps := f.caps
	subCh := f.subscriberCh
	block := f.blockCreate
	f.mu.Unlock()
	if err != nil {
		return "", nil, err
	}
	if subCh != nil {
		select {
		case subCh <- sub:
		default:
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return "", nil, ctx.Err()
		}
	}
	return sid, caps, nil
}

func (f *fakeDebugger) Launch(_ context.Context, _ string, args debugapi.LaunchRequestArguments) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.launchCalls = append(f.launchCalls, args)
	return nil
}

func (f *fakeDebugger) Attach(_ context.Context, _ string, args debugapi.AttachRequestArguments) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attachCalls = append(f.attachCalls, args)
	return nil
}

func (f *fakeDebugger) Disconnect(_ context.Context, sessionID string, _ *dap.DisconnectArguments) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disconnectCalls = append(f.disconnectCalls, sessionID)
	return nil
}

func (f *fakeDebugger) disconnects() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.disconnectCalls)
}

// The remaining methods are unused by these tests but must be
// present so fakeDebugger satisfies debugapi.Debugger.
func (f *fakeDebugger) ConfigurationDone(context.Context, string) error { return nil }
func (f *fakeDebugger) Terminate(context.Context, string, *dap.TerminateArguments) error {
	return nil
}
func (f *fakeDebugger) Restart(context.Context, string) error { return nil }
func (f *fakeDebugger) SetBreakpoints(
	context.Context, string, *dap.SetBreakpointsArguments,
) ([]dap.Breakpoint, error) {
	return nil, nil
}
func (f *fakeDebugger) SetFunctionBreakpoints(
	context.Context, string, *dap.SetFunctionBreakpointsArguments,
) ([]dap.Breakpoint, error) {
	return nil, nil
}
func (f *fakeDebugger) SetExceptionBreakpoints(
	context.Context, string, *dap.SetExceptionBreakpointsArguments,
) ([]dap.Breakpoint, error) {
	return nil, nil
}
func (f *fakeDebugger) Continue(
	context.Context, string, *dap.ContinueArguments,
) (*dap.ContinueResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) Next(context.Context, string, *dap.NextArguments) error { return nil }
func (f *fakeDebugger) StepIn(context.Context, string, *dap.StepInArguments) error {
	return nil
}
func (f *fakeDebugger) StepOut(context.Context, string, *dap.StepOutArguments) error {
	return nil
}
func (f *fakeDebugger) StepBack(context.Context, string, *dap.StepBackArguments) error {
	return nil
}
func (f *fakeDebugger) ReverseContinue(context.Context, string, *dap.ReverseContinueArguments) error {
	return nil
}
func (f *fakeDebugger) Pause(context.Context, string, *dap.PauseArguments) error {
	return nil
}
func (f *fakeDebugger) Threads(context.Context, string) ([]dap.Thread, error) {
	return nil, nil
}
func (f *fakeDebugger) StackTrace(
	context.Context, string, *dap.StackTraceArguments,
) (*dap.StackTraceResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) Scopes(context.Context, string, *dap.ScopesArguments) ([]dap.Scope, error) {
	return nil, nil
}
func (f *fakeDebugger) Variables(
	context.Context, string, *dap.VariablesArguments,
) ([]dap.Variable, error) {
	return nil, nil
}
func (f *fakeDebugger) SetVariable(
	context.Context, string, *dap.SetVariableArguments,
) (*dap.SetVariableResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) Source(
	context.Context, string, *dap.SourceArguments,
) (*dap.SourceResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) Evaluate(
	context.Context, string, *dap.EvaluateArguments,
) (*dap.EvaluateResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) SetExpression(
	context.Context, string, *dap.SetExpressionArguments,
) (*dap.SetExpressionResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) Completions(
	context.Context, string, *dap.CompletionsArguments,
) ([]dap.CompletionItem, error) {
	return nil, nil
}
func (f *fakeDebugger) ExceptionInfo(
	context.Context, string, *dap.ExceptionInfoArguments,
) (*dap.ExceptionInfoResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) Modules(
	context.Context, string, *dap.ModulesArguments,
) (*dap.ModulesResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) LoadedSources(context.Context, string) ([]dap.Source, error) {
	return nil, nil
}
func (f *fakeDebugger) ReadMemory(
	context.Context, string, *dap.ReadMemoryArguments,
) (*dap.ReadMemoryResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) WriteMemory(
	context.Context, string, *dap.WriteMemoryArguments,
) (*dap.WriteMemoryResponseBody, error) {
	return nil, nil
}
func (f *fakeDebugger) Disassemble(
	context.Context, string, *dap.DisassembleArguments,
) ([]dap.DisassembledInstruction, error) {
	return nil, nil
}
func (f *fakeDebugger) GotoTargets(
	context.Context, string, *dap.GotoTargetsArguments,
) ([]dap.GotoTarget, error) {
	return nil, nil
}
func (f *fakeDebugger) Goto(context.Context, string, *dap.GotoArguments) error { return nil }

var _ debugapi.Debugger = (*fakeDebugger)(nil)

// recordingSubscriber captures every event/close delivered to a
// debugapi.EventSubscriber so tests can assert on the sequence
// of forwarded messages.
type recordingSubscriber struct {
	mu      sync.Mutex
	events  []dap.EventMessage
	closed  bool
	reason  string
	closeCh chan struct{}
}

func newRecordingSubscriber() *recordingSubscriber {
	return &recordingSubscriber{closeCh: make(chan struct{})}
}

func (s *recordingSubscriber) OnEvent(ev dap.EventMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
}

func (s *recordingSubscriber) OnClose(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.reason = reason
	close(s.closeCh)
}

func (s *recordingSubscriber) waitClose(t *testing.T) string {
	t.Helper()
	select {
	case <-s.closeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("OnClose never called")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reason
}

// testEnv runs a real Server over an in-process gRPC unix socket
// connected to a real Client, exercising the full RPC code path.
type testEnv struct {
	srv    *grpc.Server
	server *debugrpc.Server
	dbg    *fakeDebugger
	auth   *fakeAuthorizer
	ps     *fakePS
	conn   *grpc.ClientConn
	client *clientpkg.Client
	cancel func()
}

// fakeAuthorizer records the commands it is asked about, and refuses
// them with err.
type fakeAuthorizer struct {
	mu   sync.Mutex
	cmds []workspaceapi.Cmd
	err  error
}

func (f *fakeAuthorizer) AuthorizeCommand(_ context.Context, cmd workspaceapi.Cmd) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, cmd)
	return f.err
}

// fakePS is a host whose only program is a ps that prints out and exits
// with exit, or that does not start when startErr is set.
type fakePS struct {
	workspacetest.NopScheme
	out      string
	exit     error
	startErr error
}

func (f *fakePS) StartCommand(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	if f.startErr != nil {
		return 0, f.startErr
	}
	if want := []string{"-ww", "-o", "command=", "-p", "42"}; cmd.Path != "ps" || !slices.Equal(cmd.Args, want) {
		return 0, fmt.Errorf("unexpected command %s %q", cmd.Path, cmd.Args)
	}
	_, _ = cmd.Stdout.Write([]byte(f.out))
	cmd.Watcher.WatchProcess() <- f.exit
	return 1, nil
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "dbgrpc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	sock := filepath.Join(tmpDir, "s.sock")
	lis, err := net.Listen("unix", sock)
	require.NoError(t, err)

	dbg := &fakeDebugger{
		sessionID: "session-1",
		caps:      &dap.Capabilities{SupportsTerminateRequest: true},
	}
	srv := grpc.NewServer()
	auth, ps := &fakeAuthorizer{}, &fakePS{}
	server := debugrpc.NewServer(dbg, ps, auth)
	server.Register(srv)
	go func() { _ = srv.Serve(lis) }()

	conn, err := grpc.NewClient(
		"unix:"+sock,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	client := clientpkg.NewClient(ctx, conn)

	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		cancel()
		_ = conn.Close()
		srv.Stop()
	})
	return &testEnv{
		srv:    srv,
		server: server,
		dbg:    dbg,
		auth:   auth,
		ps:     ps,
		conn:   conn,
		client: client,
		cancel: cancel,
	}
}

// makeOutputEvent returns a marshallable DAP OutputEvent fixture.
func makeOutputEvent(category, output string) *dap.OutputEvent {
	return &dap.OutputEvent{
		Event: dap.Event{
			ProtocolMessage: dap.ProtocolMessage{Type: "event"},
			Event:           "output",
		},
		Body: dap.OutputEventBody{Category: category, Output: output},
	}
}

func TestServer_CreateSession(t *testing.T) {
	cases := []struct {
		name string
		// drive runs after CreateSession returns successfully
		// (i.e. SessionOpened has reached the client). It is
		// passed the server-side EventSubscriber so the test
		// can push events / OnClose deterministically.
		drive  func(env *testEnv, sub debugapi.EventSubscriber)
		assert func(t *testing.T, env *testEnv, sub *recordingSubscriber,
			sid string, caps *dap.Capabilities)
	}{
		{
			name: "returns sessionID and capabilities on success",
			drive: func(_ *testEnv, sub debugapi.EventSubscriber) {
				sub.OnClose("terminated")
			},
			assert: func(t *testing.T, env *testEnv, sub *recordingSubscriber,
				sid string, caps *dap.Capabilities) {
				assert.Equal(t, "session-1", sid)
				require.NotNil(t, caps)
				assert.True(t, caps.SupportsTerminateRequest)
				assert.Equal(t, []string{"go"}, env.dbg.createCallsLang)
				require.Len(t, env.dbg.createCallsCaps, 1)
				assert.Equal(t, "rune",
					env.dbg.createCallsCaps[0].ClientID)
				assert.Equal(t, "terminated", sub.waitClose(t))
			},
		},
		{
			name: "forwards DAP events to the subscriber in order",
			drive: func(_ *testEnv, sub debugapi.EventSubscriber) {
				sub.OnEvent(makeOutputEvent("stdout", "first\n"))
				sub.OnEvent(makeOutputEvent("stderr", "second\n"))
				sub.OnClose("terminated")
			},
			assert: func(t *testing.T, _ *testEnv, sub *recordingSubscriber,
				_ string, _ *dap.Capabilities) {
				assert.Equal(t, "terminated", sub.waitClose(t))
				sub.mu.Lock()
				defer sub.mu.Unlock()
				require.Len(t, sub.events, 2)
				e0, ok := sub.events[0].(*dap.OutputEvent)
				require.True(t, ok)
				assert.Equal(t, "stdout", e0.Body.Category)
				assert.Equal(t, "first\n", e0.Body.Output)
				e1, ok := sub.events[1].(*dap.OutputEvent)
				require.True(t, ok)
				assert.Equal(t, "stderr", e1.Body.Category)
				assert.Equal(t, "second\n", e1.Body.Output)
			},
		},
		{
			name: "OnClose carries adapter-supplied reason",
			drive: func(_ *testEnv, sub debugapi.EventSubscriber) {
				sub.OnClose("crashed")
			},
			assert: func(t *testing.T, _ *testEnv, sub *recordingSubscriber,
				_ string, _ *dap.Capabilities) {
				assert.Equal(t, "crashed", sub.waitClose(t))
			},
		},
		{
			name: "empty close reason maps to terminated",
			drive: func(_ *testEnv, sub debugapi.EventSubscriber) {
				// An adapter that closes without a
				// reason must surface as "terminated".
				sub.OnClose("")
			},
			assert: func(t *testing.T, _ *testEnv, sub *recordingSubscriber,
				_ string, _ *dap.Capabilities) {
				assert.Equal(t, "terminated", sub.waitClose(t))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			env.dbg.subscriberCh = make(chan debugapi.EventSubscriber, 1)
			sub := newRecordingSubscriber()
			ctx, cancel := context.WithTimeout(context.Background(),
				2*time.Second)
			defer cancel()
			sid, caps, err := env.client.CreateSession(ctx, "go",
				debugapi.ClientCapabilities{
					ClientID: "rune", LinesStartAt1: true,
				}, sub)
			require.NoError(t, err)

			// At this point SessionOpened has reached the
			// client; drain the server-side subscriber and
			// drive whatever events the case requires.
			var serverSub debugapi.EventSubscriber
			select {
			case serverSub = <-env.dbg.subscriberCh:
			case <-time.After(2 * time.Second):
				t.Fatal("server never received subscriber")
			}
			tc.drive(env, serverSub)
			tc.assert(t, env, sub, sid, caps)
		})
	}
}
func TestServer_CreateSession_BubblesUpDebuggerError(t *testing.T) {
	env := newTestEnv(t)
	env.dbg.createErr = errors.New("adapter spawn failed")

	sub := newRecordingSubscriber()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, err := env.client.CreateSession(ctx, "go",
		debugapi.ClientCapabilities{}, sub)
	require.Error(t, err)
	st, ok := status.FromError(errors.Unwrap(err))
	if !ok {
		// Some grpc versions wrap differently; accept the raw err
		// as long as it carries the message.
		assert.Contains(t, err.Error(), "adapter spawn failed")
	} else {
		assert.Equal(t, codes.Unknown, st.Code())
		assert.Contains(t, st.Message(), "adapter spawn failed")
	}
	assert.False(t, sub.closed,
		"OnClose should not fire when the handshake itself fails")
}

func TestServer_CreateSession_CallerCancelAbortsHandshake(t *testing.T) {
	env := newTestEnv(t)
	// Block CreateSession on the server so the SessionOpened
	// handshake never reaches the client.
	env.dbg.blockCreate = make(chan struct{})
	t.Cleanup(func() { close(env.dbg.blockCreate) })

	sub := newRecordingSubscriber()
	ctx, cancel := context.WithTimeout(context.Background(),
		100*time.Millisecond)
	defer cancel()
	_, _, err := env.client.CreateSession(ctx, "go",
		debugapi.ClientCapabilities{}, sub)
	require.Error(t, err)
	assert.True(t,
		errors.Is(err, context.DeadlineExceeded) ||
			errors.Is(err, context.Canceled),
		"expected deadline/cancel, got %v", err)
}

func TestServer_CreateSessionConnect(t *testing.T) {
	cases := []struct {
		name       string
		createErr  error
		drive      func(sub debugapi.EventSubscriber)
		wantErr    string
		wantEvents int
		wantReason string
	}{
		{
			name:       "opens the session at the address",
			drive:      func(sub debugapi.EventSubscriber) { sub.OnClose("terminated") },
			wantReason: "terminated",
		},
		{
			name: "forwards events and close",
			drive: func(sub debugapi.EventSubscriber) {
				sub.OnEvent(makeOutputEvent("stdout", "hi\n"))
				sub.OnClose("disconnected")
			},
			wantEvents: 1,
			wantReason: "disconnected",
		},
		{
			name:      "debugger errors reach the caller",
			createErr: fmt.Errorf("%w: ruby", debugapi.ErrNoAdapterConfigured),
			wantErr:   "no debug adapter configured for language: ruby",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			env.dbg.createErr = tc.createErr
			env.dbg.subscriberCh = make(chan debugapi.EventSubscriber, 1)
			sub := newRecordingSubscriber()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			sid, caps, err := env.client.CreateSessionConnect(ctx, "python",
				"127.0.0.1:5678", debugapi.ClientCapabilities{ClientID: "rune"}, sub)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "session-1", sid)
			require.NotNil(t, caps)
			assert.True(t, caps.SupportsTerminateRequest)

			env.dbg.mu.Lock()
			assert.Equal(t, [][2]string{{"python", "127.0.0.1:5678"}}, env.dbg.connectCalls)
			assert.Empty(t, env.dbg.createCallsLang)
			require.Len(t, env.dbg.createCallsCaps, 1)
			assert.Equal(t, "rune", env.dbg.createCallsCaps[0].ClientID)
			env.dbg.mu.Unlock()

			select {
			case serverSub := <-env.dbg.subscriberCh:
				tc.drive(serverSub)
			case <-time.After(2 * time.Second):
				t.Fatal("server never received subscriber")
			}
			assert.Equal(t, tc.wantReason, sub.waitClose(t))
			sub.mu.Lock()
			defer sub.mu.Unlock()
			assert.Len(t, sub.events, tc.wantEvents)
		})
	}
}

func TestServer_LaunchAttachExtra(t *testing.T) {
	cases := []struct {
		name       string
		call       func(ctx context.Context, env *testEnv) error
		wantCode   codes.Code
		wantErr    string
		wantLaunch []debugapi.LaunchRequestArguments
		wantAttach []debugapi.AttachRequestArguments
	}{
		{
			name: "launch extra round-trips",
			call: func(ctx context.Context, env *testEnv) error {
				return env.client.Launch(ctx, "session-1", debugapi.LaunchRequestArguments{
					Program: "/tmp/pkg",
					Extra: map[string]any{
						"mode":       "test",
						"buildFlags": "-tags=e2e",
						"connect":    map[string]any{"port": 5678},
					},
				})
			},
			wantLaunch: []debugapi.LaunchRequestArguments{{
				Program: "/tmp/pkg",
				Extra: map[string]any{
					"mode":       "test",
					"buildFlags": "-tags=e2e",
					"connect":    map[string]any{"port": float64(5678)},
				},
			}},
		},
		{
			name: "attach extra round-trips",
			call: func(ctx context.Context, env *testEnv) error {
				return env.client.Attach(ctx, "session-1", debugapi.AttachRequestArguments{
					PID:   42,
					Extra: map[string]any{"mode": "remote"},
				})
			},
			wantAttach: []debugapi.AttachRequestArguments{{
				PID:   42,
				Extra: map[string]any{"mode": "remote"},
			}},
		},
		{
			name: "empty extra arrives as nil",
			call: func(ctx context.Context, env *testEnv) error {
				return env.client.Launch(ctx, "session-1", debugapi.LaunchRequestArguments{
					Program: "/tmp/app",
					Extra:   map[string]any{},
				})
			},
			wantLaunch: []debugapi.LaunchRequestArguments{{Program: "/tmp/app"}},
		},
		{
			name: "launch rejects a non-object extra",
			call: func(ctx context.Context, env *testEnv) error {
				_, err := clientpkg.NewDebuggerClient(env.conn).Launch(ctx,
					&clientpkg.LaunchRequest{SessionId: "session-1", Extra: []byte("[1]")})
				return err
			},
			wantCode: codes.InvalidArgument,
			wantErr:  "must be a JSON object",
		},
		{
			name: "attach rejects malformed extra",
			call: func(ctx context.Context, env *testEnv) error {
				_, err := clientpkg.NewDebuggerClient(env.conn).Attach(ctx,
					&clientpkg.AttachRequest{SessionId: "session-1", Extra: []byte("{")})
				return err
			},
			wantCode: codes.InvalidArgument,
			wantErr:  "extra",
		},
		{
			name: "client rejects extra that does not encode",
			call: func(ctx context.Context, env *testEnv) error {
				return env.client.Launch(ctx, "session-1", debugapi.LaunchRequestArguments{
					Extra: map[string]any{"ch": make(chan int)},
				})
			},
			wantCode: codes.Unknown,
			wantErr:  "marshal extra arguments",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			err := tc.call(ctx, env)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Equal(t, tc.wantCode, status.Code(err))
			} else {
				require.NoError(t, err)
			}
			env.dbg.mu.Lock()
			defer env.dbg.mu.Unlock()
			assert.Equal(t, tc.wantLaunch, env.dbg.launchCalls)
			assert.Equal(t, tc.wantAttach, env.dbg.attachCalls)
		})
	}
}

func TestServer_AuthorizesLaunchAndAttach(t *testing.T) {
	launch := func(args debugapi.LaunchRequestArguments) func(context.Context, *testEnv) error {
		return func(ctx context.Context, env *testEnv) error {
			return env.client.Launch(ctx, "session-1", args)
		}
	}
	attach := func(args debugapi.AttachRequestArguments) func(context.Context, *testEnv) error {
		return func(ctx context.Context, env *testEnv) error {
			return env.client.Attach(ctx, "session-1", args)
		}
	}
	cases := []struct {
		name    string
		connect string
		ps      *fakePS
		call    func(context.Context, *testEnv) error
		want    workspaceapi.Cmd
	}{
		{
			name: "launch shows everything it was asked for",
			call: launch(debugapi.LaunchRequestArguments{
				Program: "/ws/pkg", Args: []string{"-test.run", "^TestSum$", "--set"}, Cwd: "/ws/sub",
				Env:         map[string]string{"B": "2", "A": "x y"},
				StopOnEntry: true, NoDebug: true,
				Extra: map[string]any{
					"mode": "test", "port": "1", "stop": true,
					"initCommands": []any{"platform shell a && b"},
					"connect":      map[string]any{"port": 5678},
				},
			}),
			want: workspaceapi.Cmd{Path: "debugger", Dir: "/ws/sub", Args: []string{
				"launch", "go", "-e", "A=x y", "-e", "B=2", "--stop-on-entry", "--no-debug",
				"--set", `connect={"port":5678}`, "--set", `initCommands=["platform shell a && b"]`,
				"--set", "mode=test", "--set", `port="1"`, "--set", "stop=true",
				"--", "/ws/pkg", "-test.run", "^TestSum$", "--set",
			}},
		},
		{
			name: "attach shows the process",
			ps:   &fakePS{out: "/opt/rune/bin/rune -G /ws\n"},
			call: attach(debugapi.AttachRequestArguments{PID: 42, Extra: map[string]any{"mode": "local"}}),
			want: workspaceapi.Cmd{Path: "debugger", Args: []string{
				"attach", "go", "42", "--process", "/opt/rune/bin/rune -G /ws", "--set", "mode=local",
			}},
		},
		{
			name: "attach shortens a long command line",
			ps:   &fakePS{out: strings.Repeat("é", 1001)},
			call: attach(debugapi.AttachRequestArguments{PID: 42}),
			want: workspaceapi.Cmd{Path: "debugger", Args: []string{
				"attach", "go", "42", "--process", strings.Repeat("é", 1000) + "…",
			}},
		},
		{
			name: "attach to a process that is gone",
			ps:   &fakePS{exit: errors.New("exit status 1")},
			call: attach(debugapi.AttachRequestArguments{PID: 42}),
			want: workspaceapi.Cmd{Path: "debugger", Args: []string{"attach", "go", "42"}},
		},
		{
			name: "attach on a host without ps",
			ps:   &fakePS{startErr: errors.New("ps: not found")},
			call: attach(debugapi.AttachRequestArguments{PID: 42}),
			want: workspaceapi.Cmd{Path: "debugger", Args: []string{"attach", "go", "42"}},
		},
		{
			name:    "attach through an adapter that is listening",
			connect: "127.0.0.1:5678",
			call:    attach(debugapi.AttachRequestArguments{Program: "/ws/app.py"}),
			want: workspaceapi.Cmd{Path: "debugger", Args: []string{
				"attach", "go", "--connect", "127.0.0.1:5678", "--", "/ws/app.py",
			}},
		},
	}
	for _, tc := range cases {
		for _, refused := range []error{nil, errors.New("not allowed")} {
			t.Run(fmt.Sprintf("%s/refused=%t", tc.name, refused != nil), func(t *testing.T) {
				env := newTestEnv(t)
				env.auth.err = refused
				if tc.ps != nil {
					env.ps.out, env.ps.exit, env.ps.startErr = tc.ps.out, tc.ps.exit, tc.ps.startErr
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				var err error
				if tc.connect != "" {
					_, _, err = env.client.CreateSessionConnect(ctx, "go", tc.connect,
						debugapi.ClientCapabilities{}, newRecordingSubscriber())
				} else {
					_, _, err = env.client.CreateSession(ctx, "go",
						debugapi.ClientCapabilities{}, newRecordingSubscriber())
				}
				require.NoError(t, err)

				err = tc.call(ctx, env)

				env.auth.mu.Lock()
				defer env.auth.mu.Unlock()
				assert.Equal(t, []workspaceapi.Cmd{tc.want}, env.auth.cmds, "one session asks once")
				env.dbg.mu.Lock()
				defer env.dbg.mu.Unlock()
				reached := len(env.dbg.launchCalls) + len(env.dbg.attachCalls)
				if refused != nil {
					require.ErrorContains(t, err, "authorize debugger: not allowed")
					assert.Zero(t, reached, "a refused request does not reach the debugger")
					return
				}
				require.NoError(t, err)
				assert.Equal(t, 1, reached)
			})
		}
	}
}

func TestServer_DisconnectsOrphanedSessions(t *testing.T) {
	cases := []struct {
		name           string
		connect        bool
		end            func(env *testEnv, serverSub debugapi.EventSubscriber)
		wantDisconnect bool
	}{
		{
			name:           "client close disconnects the session",
			end:            func(env *testEnv, _ debugapi.EventSubscriber) { _ = env.client.Close() },
			wantDisconnect: true,
		},
		{
			name:           "server close disconnects the session",
			end:            func(env *testEnv, _ debugapi.EventSubscriber) { _ = env.server.Close() },
			wantDisconnect: true,
		},
		{
			name:           "client close disconnects a connect session",
			connect:        true,
			end:            func(env *testEnv, _ debugapi.EventSubscriber) { _ = env.client.Close() },
			wantDisconnect: true,
		},
		{
			name: "a session that ended is not disconnected",
			end: func(_ *testEnv, serverSub debugapi.EventSubscriber) {
				serverSub.OnClose("terminated")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			env.dbg.subscriberCh = make(chan debugapi.EventSubscriber, 1)
			sub := newRecordingSubscriber()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			var err error
			if tc.connect {
				_, _, err = env.client.CreateSessionConnect(ctx, "python",
					"127.0.0.1:5678", debugapi.ClientCapabilities{}, sub)
			} else {
				_, _, err = env.client.CreateSession(ctx, "go",
					debugapi.ClientCapabilities{}, sub)
			}
			require.NoError(t, err)
			var serverSub debugapi.EventSubscriber
			select {
			case serverSub = <-env.dbg.subscriberCh:
			case <-time.After(2 * time.Second):
				t.Fatal("server never received subscriber")
			}

			tc.end(env, serverSub)
			if tc.wantDisconnect {
				require.Eventually(t, func() bool {
					return slices.Equal([]string{"session-1"}, env.dbg.disconnects())
				}, 2*time.Second, 10*time.Millisecond)
				return
			}
			sub.waitClose(t)
			assert.Never(t, func() bool { return len(env.dbg.disconnects()) > 0 },
				200*time.Millisecond, 10*time.Millisecond)
		})
	}
}
