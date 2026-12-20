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

package idelsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/debug"
)

const lifecycleRoot = "file:///workspace"

func newLifecycleTestManager(
	t *testing.T, exec *fakeProcExecutor, notifs *mockNotifications, cfg Config,
) *Manager {
	t.Helper()
	cfg.NoInitializeServer = true
	m := New(makeURI(t, lifecycleRoot), nil, exec, nil, notifs, nil, cfg)
	t.Cleanup(func() { _ = m.Close() })
	return m
}

func goInitParams(t *testing.T, command string) semanticapi.InitializeParams {
	t.Helper()
	opts, err := json.Marshal(map[string]any{
		"langID": "go", "command": command, "semanticTokens": true,
	})
	require.NoError(t, err)
	return semanticapi.InitializeParams{RootURI: lifecycleRoot, InitializeOptions: opts}
}

func onlyServer(t *testing.T, m *Manager) ServerStatus {
	t.Helper()
	servers := m.Servers()
	require.Len(t, servers, 1)
	return servers[0]
}

func TestInitializeSpawnFailureIsReported(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	spawnErr := errors.New("fork/exec /Users/me/go/bin/gopls: no such file or directory")
	exec.setStartErr(spawnErr)
	notifs := &mockNotifications{}
	m := newLifecycleTestManager(t, exec, notifs, Config{})

	_, err := m.Initialize(t.Context(), goInitParams(t, "/Users/me/go/bin/gopls serve"))
	require.ErrorIs(t, err, spawnErr)

	st := onlyServer(t, m)
	assert.Equal(t, "go", st.Language)
	assert.Equal(t, "go", st.Name)
	assert.Equal(t, lifecycleRoot, st.RootURI)
	assert.Equal(t, ServerFailed, st.State)
	assert.Equal(t, "/Users/me/go/bin/gopls", st.Path)
	assert.Equal(t, []string{"serve"}, st.Args)
	assert.Zero(t, st.Pid, "no process was ever started")
	assert.ErrorIs(t, st.LastError, spawnErr)
	assert.Nil(t, st.Result)

	var sent map[string]any
	require.NoError(t, json.Unmarshal(st.Params, &sent))
	assert.Equal(t, lifecycleRoot, sent["rootUri"])
	assert.Equal(t, map[string]any{"semanticTokens": true}, sent["initializationOptions"],
		"the params are the ones sent to the server, without rune's own options")
	assert.Contains(t, sent, "clientInfo")

	_, err = m.serverForURI(lifecycleRoot + "/main.go")
	require.ErrorIs(t, err, ErrNoServer)
	assert.Contains(t, err.Error(), "server go not running")
	assert.Contains(t, err.Error(), spawnErr.Error(),
		"requests must say why the server is missing")

	notifs.mu.Lock()
	defer notifs.mu.Unlock()
	require.Len(t, notifs.notified, 1)
	assert.Equal(t, browserapi.LevelError, notifs.notified[0].level)
	assert.Contains(t, notifs.notified[0].msg, spawnErr.Error())
}

func TestInitializeReportsExitOfServerThatDiesDuringInitialize(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	exec.dieOnInit = errors.New("exit status 2")
	m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{})

	_, err := m.Initialize(t.Context(), goInitParams(t, "/bin/gopls serve"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exit status 2",
		"the exit status explains the failure better than the broken connection")

	st := onlyServer(t, m)
	assert.Equal(t, ServerFailed, st.State)
	assert.Equal(t, workspaceapi.Pid(1), st.Pid,
		"the failed process is kept so its output can be inspected")
}

func TestServersReportsRunningServer(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{})

	_, err := m.Initialize(t.Context(), goInitParams(t, "/bin/gopls serve"))
	require.NoError(t, err)

	st := onlyServer(t, m)
	assert.Equal(t, ServerRunning, st.State)
	assert.Equal(t, workspaceapi.Pid(1), st.Pid)
	assert.False(t, st.Started.IsZero())
	assert.NoError(t, st.LastError)
	assert.JSONEq(t, string(exec.initResult), string(st.Result),
		"the raw response keeps fields InitializeResult does not model")
}

func TestRestartBringsUpNewProcessAndReopensFiles(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	restarted := make(chan struct{})
	exec.resumeAfterShutdown = restarted
	m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{})
	_, err := m.Initialize(t.Context(), goInitParams(t, "/bin/gopls serve"))
	require.NoError(t, err)
	openURI := lifecycleRoot + "/main.go"
	m.mu.Lock()
	m.files[openURI] = newFile(makeURI(t, openURI), "package main\n", "go",
		serverKey{languageID: "go", rootURI: lifecycleRoot})
	m.mu.Unlock()

	err = m.Restart(t.Context(), "go", lifecycleRoot)
	close(restarted)
	require.NoError(t, err)

	st := onlyServer(t, m)
	assert.Equal(t, ServerRunning, st.State)
	assert.Equal(t, workspaceapi.Pid(2), st.Pid)
	assert.Equal(t, 1, st.Restarts)
	// The old process must be able to read exit after Restart returns.
	assert.Eventually(t, func() bool {
		oldMethods, _ := exec.proc(1).received()
		return slices.Contains(oldMethods, "shutdown") && slices.Contains(oldMethods, "exit")
	}, 5*time.Second, 10*time.Millisecond, "the old server must be shut down cleanly")
	assert.Eventually(t, func() bool {
		_, opens := exec.proc(2).received()
		return len(opens) == 1 && opens[0] == openURI
	}, 5*time.Second, 10*time.Millisecond, "open files must be reopened on the new server")
	_, err = m.serverForURI(openURI)
	assert.NoError(t, err)
}

func TestInitializeRunningServerRestartsWithNewParams(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	restarted := make(chan struct{})
	exec.resumeAfterShutdown = restarted
	m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{})
	_, err := m.Initialize(t.Context(), goInitParams(t, "/bin/gopls serve"))
	require.NoError(t, err)
	openURI := lifecycleRoot + "/main.go"
	m.mu.Lock()
	m.files[openURI] = newFile(makeURI(t, openURI), "package main\n", "go",
		serverKey{languageID: "go", rootURI: lifecycleRoot})
	m.mu.Unlock()

	_, err = m.Initialize(t.Context(), goInitParams(t, "/bin/gopls serve -rpc.trace"))
	close(restarted)
	require.NoError(t, err)

	st := onlyServer(t, m)
	assert.Equal(t, ServerRunning, st.State)
	assert.Equal(t, workspaceapi.Pid(2), st.Pid)
	exec.mu.Lock()
	require.Len(t, exec.cmds, 2)
	assert.Equal(t, []string{"serve", "-rpc.trace"}, exec.cmds[1].Args,
		"the new process must run with the new initialize params")
	exec.mu.Unlock()
	assert.Eventually(t, func() bool {
		oldMethods, _ := exec.proc(1).received()
		return slices.Contains(oldMethods, "shutdown") && slices.Contains(oldMethods, "exit")
	}, 5*time.Second, 10*time.Millisecond, "the old server must be shut down cleanly")
	assert.Eventually(t, func() bool {
		_, opens := exec.proc(2).received()
		return len(opens) == 1 && opens[0] == openURI
	}, 5*time.Second, 10*time.Millisecond, "open files must be reopened on the new server")
	m.mu.Lock()
	assert.Len(t, m.servers, 1)
	m.mu.Unlock()
}

func TestStopAndStart(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{})
	ctx := t.Context()
	_, err := m.Initialize(ctx, goInitParams(t, "/bin/gopls serve"))
	require.NoError(t, err)

	require.NoError(t, m.Stop(ctx, "go", lifecycleRoot))
	assert.Equal(t, ServerStopped, onlyServer(t, m).State)
	_, err = m.serverForURI(lifecycleRoot + "/main.go")
	require.ErrorIs(t, err, ErrNoServer)
	assert.Contains(t, err.Error(), "stopped")
	require.ErrorIs(t, m.Stop(ctx, "go", lifecycleRoot), ErrNoServer)

	require.NoError(t, m.Start(ctx, "go", lifecycleRoot))
	st := onlyServer(t, m)
	assert.Equal(t, ServerRunning, st.State)
	assert.Equal(t, workspaceapi.Pid(2), st.Pid)
	assert.Error(t, m.Start(ctx, "go", lifecycleRoot), "the server is already running")
	assert.ErrorIs(t, m.Start(ctx, "rust", lifecycleRoot), ErrNoServer,
		"a server that was never initialized has nothing to start from")
}

func TestStartAfterFailedInitialize(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	exec.setStartErr(errors.New("no such file or directory"))
	m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{})
	ctx := t.Context()
	_, err := m.Initialize(ctx, goInitParams(t, "/bin/gopls serve"))
	require.Error(t, err)

	exec.setStartErr(nil)
	require.NoError(t, m.Start(ctx, "go", lifecycleRoot))
	assert.Equal(t, ServerRunning, onlyServer(t, m).State)
}

func TestCrashedServerRestartIsTracked(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{MaxRetries: 2})
	_, err := m.Initialize(t.Context(), goInitParams(t, "/bin/gopls serve"))
	require.NoError(t, err)

	require.NoError(t, exec.Signal(1, syscall.SIGKILL))

	require.Eventually(t, func() bool {
		st := onlyServer(t, m)
		return st.State == ServerRunning && st.Pid == 2
	}, 5*time.Second, 10*time.Millisecond)
	st := onlyServer(t, m)
	assert.Equal(t, 1, st.Restarts)
	assert.Error(t, st.LastError, "the reason for the restart is kept")
}

func TestCrashedServerThatCannotRestartIsFailed(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	notifs := &mockNotifications{}
	m := newLifecycleTestManager(t, exec, notifs, Config{MaxRetries: 1})
	_, err := m.Initialize(t.Context(), goInitParams(t, "/bin/gopls serve"))
	require.NoError(t, err)
	spawnErr := errors.New("no such file or directory")
	exec.setStartErr(spawnErr)

	require.NoError(t, exec.Signal(1, syscall.SIGKILL))

	require.Eventually(t, func() bool {
		return onlyServer(t, m).State == ServerFailed
	}, 5*time.Second, 10*time.Millisecond)
	assert.ErrorIs(t, onlyServer(t, m).LastError, spawnErr)
}

func TestPendingOpenReachesEveryMultiServerChild(t *testing.T) {
	t.Parallel()
	exec := newFakeProcExecutor()
	m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{})
	openURI := lifecycleRoot + "/main.py"
	require.NoError(t, m.handle(textapi.Event{
		Type: textapi.EventTypeOpen, URI: makeURI(t, openURI), Content: "x = 1\n",
	}))

	opts, err := json.Marshal(map[string]any{
		"langID":  "python",
		"command": "/bin/ty server",
		"alternate_commands": map[string]string{
			"textDocument/formatting": "/bin/ruff server",
		},
	})
	require.NoError(t, err)
	_, err = m.Initialize(t.Context(), semanticapi.InitializeParams{
		RootURI: lifecycleRoot, InitializeOptions: opts,
	})
	require.NoError(t, err)

	for _, pid := range []workspaceapi.Pid{1, 2} {
		assert.Eventually(t, func() bool {
			_, opens := exec.proc(pid).received()
			return slices.Equal(opens, []string{openURI})
		}, 5*time.Second, 10*time.Millisecond,
			"child %d must receive didOpen, or it rejects every later didChange", pid)
	}
}

func TestExecuteCommandRoutesToAdvertisingServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		command string
		// wantSent counts the executeCommand requests each peer, by
		// pid, receives.
		wantSent map[workspaceapi.Pid]int
		want     string
		wantErr  bool
	}{
		{
			name:     "reaches only the first server's command",
			command:  "a.fix",
			wantSent: map[workspaceapi.Pid]int{1: 1, 2: 0},
			want:     `"done a.fix"`,
		},
		{
			name:     "reaches only the second server's command",
			command:  "b.fix",
			wantSent: map[workspaceapi.Pid]int{1: 0, 2: 1},
			want:     `"done b.fix"`,
		},
		{
			name:     "broadcasts a command no server advertises",
			command:  "c.hidden",
			wantSent: map[workspaceapi.Pid]int{1: 1, 2: 1},
			wantErr:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			exec := newFakeProcExecutor()
			m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{})
			for _, peer := range []struct{ root, command string }{
				{lifecycleRoot + "/a", "a.fix"},
				{lifecycleRoot + "/b", "b.fix"},
			} {
				exec.mu.Lock()
				exec.initResult = json.RawMessage(
					`{"capabilities":{"executeCommandProvider":{"commands":["` + peer.command + `"]}}}`)
				exec.mu.Unlock()
				params := goInitParams(t, "/bin/gopls serve")
				params.RootURI = peer.root
				_, err := m.Initialize(t.Context(), params)
				require.NoError(t, err)
			}

			got, err := m.ExecuteCommand(t.Context(), semanticapi.ExecuteCommandParams{Command: tt.command})
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err, "a server not sent the command must not contribute an error")
				assert.Equal(t, tt.want, got)
			}
			for pid, want := range tt.wantSent {
				methods, _ := exec.proc(pid).received()
				sent := 0
				for _, method := range methods {
					if method == "workspace/executeCommand" {
						sent++
					}
				}
				assert.Equal(t, want, sent, "executeCommand requests received by pid %d", pid)
			}
		})
	}
}

func TestExecuteRequestTargetsServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		serverID string
		// wantPids are the peers that may receive the request; every
		// other peer must receive none.
		wantPids []workspaceapi.Pid
		wantErr  bool
	}{
		{name: "language id reaches its servers", serverID: "go", wantPids: []workspaceapi.Pid{1, 2}},
		{name: "root narrows to one server", serverID: "go@" + lifecycleRoot + "/b", wantPids: []workspaceapi.Pid{2}},
		{name: "language id reaches a multi-server's primary", serverID: "python", wantPids: []workspaceapi.Pid{3}},
		{name: "primary name still matches", serverID: "ty", wantPids: []workspaceapi.Pid{3}},
		{name: "language id and root", serverID: "python@" + lifecycleRoot + "/c", wantPids: []workspaceapi.Pid{3}},
		{name: "root without that server", serverID: "go@" + lifecycleRoot + "/c", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			exec := newFakeProcExecutor()
			exec.mu.Lock()
			exec.initResult = json.RawMessage(
				`{"capabilities":{"executeCommandProvider":{"commands":["x.fix"]}}}`)
			exec.mu.Unlock()
			m := newLifecycleTestManager(t, exec, &mockNotifications{}, Config{})
			for _, root := range []string{lifecycleRoot + "/a", lifecycleRoot + "/b"} {
				params := goInitParams(t, "/bin/gopls serve")
				params.RootURI = root
				_, err := m.Initialize(t.Context(), params)
				require.NoError(t, err)
			}
			opts, err := json.Marshal(map[string]any{
				"langID":  "python",
				"command": "/bin/ty server",
				"alternate_commands": map[string]string{
					"textDocument/formatting": "/bin/ruff server",
				},
			})
			require.NoError(t, err)
			_, err = m.Initialize(t.Context(), semanticapi.InitializeParams{
				RootURI: lifecycleRoot + "/c", InitializeOptions: opts,
			})
			require.NoError(t, err)

			got, err := m.ExecuteRequest(t.Context(), semanticapi.ExecuteRequestParams{
				Method:   "workspace/executeCommand",
				Params:   json.RawMessage(`{"command":"x.fix"}`),
				ServerID: tt.serverID,
			})
			if tt.wantErr {
				require.ErrorIs(t, err, ErrNoServer)
			} else {
				require.NoError(t, err)
				assert.JSONEq(t, `"done x.fix"`, string(got))
			}
			for pid := workspaceapi.Pid(1); pid <= 4; pid++ {
				if slices.Contains(tt.wantPids, pid) {
					continue
				}
				methods, _ := exec.proc(pid).received()
				assert.NotContains(t, methods, "workspace/executeCommand",
					"pid %d must not receive the request", pid)
			}
		})
	}
}

func TestInstallRestartedRefusesServerNoLongerRegistered(t *testing.T) {
	t.Parallel()
	m := New(makeURI(t, lifecycleRoot), nil, nil, nil, nil, nil,
		Config{NoInitializeServer: true})
	t.Cleanup(func() { _ = m.Close() })
	key := serverKey{languageID: "go", rootURI: lifecycleRoot}
	old := &langServer{cfg: langConfig{id: "go"}, rootURI: lifecycleRoot}
	replacement := &langServer{cfg: langConfig{id: "go"}, rootURI: lifecycleRoot}

	assert.False(t, m.installRestarted(key, old, replacement),
		"a server stopped while restarting must not be resurrected")
	m.mu.Lock()
	_, registered := m.servers[key]
	m.mu.Unlock()
	assert.False(t, registered)
}

func TestFilesRenamedQueueBehindEditorEvents(t *testing.T) {
	t.Parallel()
	m := New(makeURI(t, lifecycleRoot), nil, nil, nil, nil, nil,
		Config{Callback: &testCallback{}, NoInitializeServer: true})
	t.Cleanup(func() { _ = m.Close() })
	srv := &fakeChild{childName: "lua", rootURI: lifecycleRoot, alive: true, release: make(chan struct{})}
	m.mu.Lock()
	m.servers[srv.key()] = srv
	m.mu.Unlock()
	renames := []semanticapi.FileRename{{
		OldURI: "file:///workspace/util.lua", NewURI: "file:///workspace/helpers.lua",
	}}

	// The editor reports the renamed buffer first, and the server is not
	// reading it yet when the file explorer reports the rename.
	m.Handle(context.Background(), textapi.Event{
		Type: textapi.EventTypeRename, URI: makeURI(t, "file:///workspace/helpers.lua"),
	})
	returned := make(chan struct{})
	go debug.CapturePanicReport(func() {
		m.FilesRenamed(renames)
		close(returned)
	})
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("FilesRenamed waited for a server that is not reading")
	}
	close(srv.release)

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Equal(c, []string{"workspace/didChangeWatchedFiles", "workspace/didRenameFiles"},
			srv.notifyMethods())
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []semanticapi.RenameFilesParams{{Files: renames}}, srv.didRenames())
}

func TestEventTypeClose_evictsFilesCache(t *testing.T) {
	t.Parallel()
	workspaceURI := makeURI(t, "file:///workspace")
	m := New(workspaceURI, nil, nil, nil, nil, nil,
		Config{NoInitializeServer: true})
	t.Cleanup(func() { _ = m.Close() })

	openURI := makeURI(t, "file:///workspace/open.go")
	m.mu.Lock()
	m.files[openURI.String()] = newFile(openURI, "package open\n", "go",
		serverKey{languageID: "go", rootURI: "file:///workspace"})
	m.mu.Unlock()

	require.Len(t, m.files, 1)

	err := m.handle(textapi.Event{
		Type: textapi.EventTypeClose,
		URI:  openURI,
	})
	require.NoError(t, err)

	m.mu.Lock()
	defer m.mu.Unlock()
	assert.Empty(t, m.files,
		"EventTypeClose must evict the cached file entry")
}

func TestPendingOpenIgnoresEditsAndRefreshesOnFlush(t *testing.T) {
	t.Parallel()
	workspaceURI := makeURI(t, "file:///workspace")
	m := New(workspaceURI, nil, nil, nil, nil, nil,
		Config{NoInitializeServer: true})
	t.Cleanup(func() { _ = m.Close() })

	openURI := makeURI(t, "file:///workspace/open.go")
	const opened = "package main\n\nfunc main() {}\n"
	require.NoError(t, m.handle(textapi.Event{
		Type:    textapi.EventTypeOpen,
		URI:     openURI,
		Content: opened,
	}))

	require.NoError(t, m.handle(textapi.Event{
		Type:    textapi.EventTypeEdit,
		URI:     openURI,
		Start:   term.Coordinates{Y: 2, X: 13},
		End:     term.Coordinates{Y: 2, X: 13},
		Content: "println(\"ready\")",
	}), "edit before server init must be swallowed, not logged as error")
	m.mu.Lock()
	pending := m.pendingOpens[openURI.String()]
	m.mu.Unlock()
	assert.Equal(t, opened, pending.Content,
		"edit before server init must not mutate the snapshot")

	const flushed = "package main\n\nfunc main() { println(\"ready\") }\n"
	require.NoError(t, m.handle(textapi.Event{
		Type:    textapi.EventTypeFlush,
		URI:     openURI,
		Content: flushed,
	}))
	m.mu.Lock()
	pending = m.pendingOpens[openURI.String()]
	m.mu.Unlock()
	assert.Equal(t, flushed, pending.Content,
		"flush carries the authoritative buffer and must refresh the snapshot")

	notOpenURI := makeURI(t, "file:///workspace/never_opened.go")
	require.Error(t, m.handle(textapi.Event{
		Type:    textapi.EventTypeFlush,
		URI:     notOpenURI,
		Content: "package main\n",
	}), "flush for a file with no pending open must still surface the error")
}

func TestManagerConcurrentStateAccess(t *testing.T) {
	t.Parallel()
	workspaceURI := makeURI(t, "file:///workspace")
	m := New(workspaceURI, nil, nil, nil, nil, nil,
		Config{NoInitializeServer: true})

	const workers = 8
	files := []workspaceapi.URI{
		makeURI(t, "file:///workspace/a.go"),
		makeURI(t, "file:///workspace/b.go"),
		makeURI(t, "file:///workspace/c.go"),
	}

	var wg sync.WaitGroup
	for i := range workers {
		uri := files[i%len(files)]
		wg.Go(func() {
			for range 50 {
				_ = m.handle(textapi.Event{Type: textapi.EventTypeOpen, URI: uri,
					Content: "package a\n"})
				m.mu.Lock()
				m.files[uri.String()] = newFile(uri, "package a\n", "go",
					serverKey{languageID: "go", rootURI: "file:///workspace"})
				m.mu.Unlock()
				_, _ = m.getFile(uri.String())
				_ = m.allServers()
				_ = m.handle(textapi.Event{Type: textapi.EventTypeClose, URI: uri})
			}
		})
	}

	wg.Go(func() {
		_ = m.Close()
	})

	wg.Wait()
}

func TestManagerMaxRetriesPropagatesFromConfig(t *testing.T) {
	uri := makeURI(t, "file:///workspace")

	t.Run("explicit value is propagated", func(t *testing.T) {
		m := New(uri, nil, nil, nil, nil, nil, Config{MaxRetries: 7})
		t.Cleanup(func() { _ = m.Close() })
		assert.Equal(t, uint(7), m.maxRetries)
	})

	t.Run("zero falls back to default", func(t *testing.T) {
		m := New(uri, nil, nil, nil, nil, nil, Config{})
		t.Cleanup(func() { _ = m.Close() })
		assert.Equal(t, uint(3), m.maxRetries)
	})
}

func TestDidChangeWatchedFiles_invalidatesOnDelete(t *testing.T) {
	t.Parallel()
	uri := makeURI(t, "file:///workspace")

	t.Run("deletion event triggers InvalidateAllPending", func(t *testing.T) {
		t.Parallel()
		callback := &testCallback{}
		m := New(uri, nil, nil, nil, nil, nil,
			Config{Callback: callback, NoInitializeServer: true})
		t.Cleanup(func() { _ = m.Close() })

		err := m.DidChangeWatchedFiles(context.Background(),
			semanticapi.DidChangeWatchedFilesParams{
				Changes: []semanticapi.FileEvent{
					{URI: "file:///workspace/a.go", Type: semanticapi.FileChangeTypeChanged},
					{URI: "file:///workspace/b.go", Type: semanticapi.FileChangeTypeDeleted},
				},
			})
		require.NoError(t, err)

		callback.mu.Lock()
		got := callback.invalidateAllPendingCount
		callback.mu.Unlock()
		assert.Equal(t, 1, got)
	})

	t.Run("rename-as-delete+create triggers InvalidateAllPending", func(t *testing.T) {
		t.Parallel()
		callback := &testCallback{}
		m := New(uri, nil, nil, nil, nil, nil,
			Config{Callback: callback, NoInitializeServer: true})
		t.Cleanup(func() { _ = m.Close() })

		err := m.DidChangeWatchedFiles(context.Background(),
			semanticapi.DidChangeWatchedFilesParams{
				Changes: []semanticapi.FileEvent{
					{URI: "file:///workspace/old.go", Type: semanticapi.FileChangeTypeDeleted},
					{URI: "file:///workspace/new.go", Type: semanticapi.FileChangeTypeCreated},
				},
			})
		require.NoError(t, err)

		callback.mu.Lock()
		got := callback.invalidateAllPendingCount
		callback.mu.Unlock()
		assert.Equal(t, 1, got)
	})

	t.Run("add+change only does not trigger InvalidateAllPending", func(t *testing.T) {
		t.Parallel()
		callback := &testCallback{}
		m := New(uri, nil, nil, nil, nil, nil,
			Config{Callback: callback, NoInitializeServer: true})
		t.Cleanup(func() { _ = m.Close() })

		err := m.DidChangeWatchedFiles(context.Background(),
			semanticapi.DidChangeWatchedFilesParams{
				Changes: []semanticapi.FileEvent{
					{URI: "file:///workspace/a.go", Type: semanticapi.FileChangeTypeCreated},
					{URI: "file:///workspace/b.go", Type: semanticapi.FileChangeTypeChanged},
				},
			})
		require.NoError(t, err)

		callback.mu.Lock()
		got := callback.invalidateAllPendingCount
		callback.mu.Unlock()
		assert.Equal(t, 0, got)
	})
}

func TestDidChangeWatchedFiles_marksOpenFilePending(t *testing.T) {
	t.Parallel()
	uri := makeURI(t, "file:///workspace")
	callback := &testCallback{}
	m := New(uri, nil, nil, nil, nil, nil,
		Config{Callback: callback, NoInitializeServer: true})
	t.Cleanup(func() { _ = m.Close() })

	// Simulate the file being open in the editor.
	openURI := makeURI(t, "file:///workspace/open.go")
	m.mu.Lock()
	m.files[openURI.String()] = newFile(openURI, "package open\n", "go",
		serverKey{languageID: "go", rootURI: "file:///workspace"})
	m.mu.Unlock()

	// An apply_patch-style Changed event arrives for the open file.
	err := m.DidChangeWatchedFiles(context.Background(),
		semanticapi.DidChangeWatchedFilesParams{
			Changes: []semanticapi.FileEvent{
				{URI: openURI.String(), Type: semanticapi.FileChangeTypeChanged},
			},
		})
	require.NoError(t, err)

	// The callback must have received an out-of-band change marked
	// as open so a subsequent WaitFileProcessed blocks for a newer
	// version rather than releasing on a stale push.
	callback.mu.Lock()
	got := callback.fileDidChangeCalls
	callback.mu.Unlock()
	require.Len(t, got, 1)
	assert.Equal(t, openURI.String(), got[0].uri)
	assert.True(t, got[0].open)
	assert.True(t, got[0].oob)
}

// filesystem with a single fake python server rooted at rootPath.
func newTransientTestManager(
	t *testing.T, rootPath string,
) (*Manager, *fakeChild) {
	t.Helper()
	rootURI := "file://" + rootPath
	uri := makeURI(t, rootURI)
	m := New(uri, newTestScheme(), nil, nil, nil, nil,
		Config{NoInitializeServer: true})
	t.Cleanup(func() { _ = m.Close() })

	srv := &fakeChild{childName: "python"}
	m.mu.Lock()
	m.servers[serverKey{languageID: "python", rootURI: rootURI}] = srv
	m.mu.Unlock()
	return m, srv
}

func TestTransientOpenForUnopenedFile(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "mod.py")
	require.NoError(t, os.WriteFile(filePath, []byte("x = 1"), 0o644))
	fileURI := "file://" + filePath

	m, srv := newTransientTestManager(t, tmpDir)

	_, err := m.Definition(context.Background(), semanticapi.DefinitionParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{
		"notify:textDocument/didOpen",
		"call:textDocument/definition",
		"notify:textDocument/didClose",
	}, srv.eventLog(), "didOpen must precede the call and didClose must follow")

	opens := srv.didOpens()
	require.Len(t, opens, 1)
	assert.Equal(t, fileURI, opens[0].TextDocument.URI)
	assert.Equal(t, "python", opens[0].TextDocument.LanguageID)
	assert.Equal(t, int32(firstFileVersion), opens[0].TextDocument.Version)
	assert.Equal(t, "x = 1\n", opens[0].TextDocument.Text)

	m.mu.Lock()
	_, cached := m.files[fileURI]
	m.mu.Unlock()
	assert.False(t, cached, "transient open must not cache the file in m.files")
}

func TestTypeScriptDialectsShareServerWithPerFileLanguageID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		file      string
		transient bool
		wantDocID string
	}{
		{"index.ts", false, "typescript"},
		{"App.tsx", false, "typescriptreact"},
		{"index.js", false, "javascript"},
		{"App.jsx", false, "javascriptreact"},
		{"lib.mts", true, "typescript"},
		{"Widget.tsx", true, "typescriptreact"},
		{"lib.cjs", true, "javascript"},
		{"Widget.jsx", true, "javascriptreact"},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			t.Parallel()
			tmpDir := t.TempDir()
			filePath := filepath.Join(tmpDir, tt.file)
			require.NoError(t, os.WriteFile(filePath, []byte("export {}\n"), 0o644))
			fileURI := "file://" + filePath
			rootURI := "file://" + tmpDir

			m := New(makeURI(t, rootURI), newTestScheme(), nil, nil, nil, nil,
				Config{NoInitializeServer: true})
			t.Cleanup(func() { _ = m.Close() })
			srv := &fakeChild{childName: "typescript", rootURI: rootURI}
			m.mu.Lock()
			m.servers[serverKey{languageID: "typescript", rootURI: rootURI}] = srv
			m.mu.Unlock()

			if tt.transient {
				_, err := m.Hover(context.Background(), semanticapi.HoverParams{
					TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
				})
				require.NoError(t, err)
			} else {
				require.NoError(t, m.handle(textapi.Event{
					Type:    textapi.EventTypeOpen,
					URI:     makeURI(t, fileURI),
					Content: "export {}\n",
				}))
			}

			opens := srv.didOpens()
			require.Len(t, opens, 1)
			assert.Equal(t, fileURI, opens[0].TextDocument.URI)
			assert.Equal(t, tt.wantDocID, opens[0].TextDocument.LanguageID)
		})
	}
}

func TestCAndCppShareClangdWithPerFileLanguageID(t *testing.T) {
	t.Parallel()
	files := []struct {
		name      string
		wantDocID string
	}{
		{"main.c", "c"},
		{"util.h", "cpp"},
		{"main.cpp", "cpp"},
		{"util.hpp", "cpp"},
	}
	tmpDir := t.TempDir()
	rootURI := "file://" + tmpDir
	m := New(makeURI(t, rootURI), newTestScheme(), nil, nil, nil, nil,
		Config{NoInitializeServer: true})
	t.Cleanup(func() { _ = m.Close() })
	srv := &fakeChild{childName: "ccpp", rootURI: rootURI}
	m.mu.Lock()
	m.servers[serverKey{languageID: "ccpp", rootURI: rootURI}] = srv
	m.mu.Unlock()

	for _, f := range files {
		filePath := filepath.Join(tmpDir, f.name)
		require.NoError(t, os.WriteFile(filePath, []byte("int x;\n"), 0o644))
		require.NoError(t, m.handle(textapi.Event{
			Type:    textapi.EventTypeOpen,
			URI:     makeURI(t, "file://"+filePath),
			Content: "int x;\n",
		}))
	}

	opens := srv.didOpens()
	require.Len(t, opens, len(files), "every file must reach the one clangd")
	for i, f := range files {
		assert.Equal(t, "file://"+filepath.Join(tmpDir, f.name), opens[i].TextDocument.URI)
		assert.Equal(t, f.wantDocID, opens[i].TextDocument.LanguageID)
	}
	m.mu.Lock()
	assert.Len(t, m.servers, 1, "no second server may be registered")
	m.mu.Unlock()
}

func TestCodeActionCarriesPublishedDiagnosticsToPushOnlyServer(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "main.c")
	require.NoError(t, os.WriteFile(filePath, []byte("int x;\n"), 0o644))
	fileURI := "file://" + filePath
	rootURI := "file://" + tmpDir
	at := func(line uint32) semanticapi.Range {
		return semanticapi.Range{
			Start: semanticapi.Position{Line: line, Character: 0},
			End:   semanticapi.Position{Line: line, Character: 5},
		}
	}
	published := []semanticapi.Diagnostic{
		{Range: at(0), Message: "on the requested line"},
		{Range: at(7), Message: "elsewhere"},
	}
	pullCaps := json.RawMessage(`{"textDocument":{"diagnostic":{}}}`)
	pullRes := semanticapi.InitializeResult{
		Capabilities: semanticapi.ServerCapabilities{
			DiagnosticProvider: &semanticapi.DiagnosticOptions{},
		},
	}

	cases := []struct {
		name      string
		srv       *fakeChild
		sent      []semanticapi.Diagnostic
		published []semanticapi.Diagnostic
		want      []semanticapi.Diagnostic
	}{
		{
			name:      "push-only server gets the overlapping diagnostics",
			srv:       &fakeChild{childName: "ccpp", rootURI: rootURI},
			sent:      []semanticapi.Diagnostic{},
			published: published,
			want:      published[:1],
		},
		{
			name: "nothing published keeps the empty slice",
			srv:  &fakeChild{childName: "ccpp", rootURI: rootURI},
			sent: []semanticapi.Diagnostic{},
			want: []semanticapi.Diagnostic{},
		},
		{
			name:      "caller diagnostics are forwarded untouched",
			srv:       &fakeChild{childName: "ccpp", rootURI: rootURI},
			sent:      published[1:],
			published: published,
			want:      published[1:],
		},
		{
			name: "pull-capable server is left to compute its own",
			srv: &fakeChild{childName: "ccpp", rootURI: rootURI,
				clientCaps: pullCaps, initRes: pullRes},
			sent:      []semanticapi.Diagnostic{},
			published: published,
			want:      []semanticapi.Diagnostic{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cb := &testCallback{}
			m := New(makeURI(t, rootURI), newTestScheme(), nil, nil, nil, nil,
				Config{NoInitializeServer: true, Callback: cb})
			t.Cleanup(func() { _ = m.Close() })
			m.mu.Lock()
			m.servers[tc.srv.key()] = tc.srv
			m.mu.Unlock()
			if tc.published != nil {
				require.NoError(t, cb.PublishDiagnostics(t.Context(),
					semanticapi.PublishDiagnosticsParams{URI: fileURI, Diagnostics: tc.published}))
			}

			_, err := m.CodeAction(t.Context(), semanticapi.CodeActionParams{
				TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
				Range:        at(0),
				Context:      semanticapi.CodeActionContext{Diagnostics: tc.sent},
			})
			require.NoError(t, err)

			tc.srv.mu.Lock()
			defer tc.srv.mu.Unlock()
			require.Len(t, tc.srv.params, 1)
			sent, ok := tc.srv.params[0].(semanticapi.CodeActionParams)
			require.True(t, ok)
			assert.Equal(t, tc.want, sent.Context.Diagnostics)
		})
	}
}

func TestLocationRequestDecodesSingleLocation(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "mod.py")
	require.NoError(t, os.WriteFile(filePath, []byte("x = 1"), 0o644))
	fileURI := "file://" + filePath

	m, srv := newTransientTestManager(t, tmpDir)
	srv.callResult = json.RawMessage(`{"uri":"` + fileURI + `",` +
		`"range":{"start":{"line":3,"character":7},` +
		`"end":{"line":3,"character":10}}}`)

	res, err := m.Definition(context.Background(), semanticapi.DefinitionParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
	})
	require.NoError(t, err)
	require.NotNil(t, res.Location)
	assert.Equal(t, fileURI, res.Location.URI)
	assert.Equal(t, uint32(3), res.Location.Range.Start.Line)
	assert.Equal(t, uint32(7), res.Location.Range.Start.Character)
}

func TestNoTransientOpenForOpenFile(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "mod.py")
	require.NoError(t, os.WriteFile(filePath, []byte("x = 1"), 0o644))
	fileURI := "file://" + filePath

	m, srv := newTransientTestManager(t, tmpDir)
	key := serverKey{languageID: "python", rootURI: "file://" + tmpDir}
	uri := makeURI(t, fileURI)
	m.mu.Lock()
	m.files[fileURI] = newFile(uri, "x = 1\n", "python", key)
	m.mu.Unlock()

	_, err := m.Definition(context.Background(), semanticapi.DefinitionParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"call:textDocument/definition"}, srv.eventLog(),
		"an already-open file must not trigger didOpen/didClose")
}

func TestTransientOpenReadErrorSurfaces(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	fileURI := "file://" + filepath.Join(tmpDir, "missing.py")

	m, srv := newTransientTestManager(t, tmpDir)

	_, err := m.Definition(context.Background(), semanticapi.DefinitionParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
	})
	require.Error(t, err)
	assert.Empty(t, srv.eventLog(),
		"a read error must fail before any didOpen or call")
}

func TestTransientOpenNoServerPreservesErrNoServer(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	goURI := "file://" + filepath.Join(tmpDir, "main.go")

	m, _ := newTransientTestManager(t, tmpDir)

	_, err := m.Definition(context.Background(), semanticapi.DefinitionParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: goURI},
	})
	require.ErrorIs(t, err, ErrNoServer)
}

func TestTransientOpenWrapsDirectCallMethods(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "mod.py")
	require.NoError(t, os.WriteFile(filePath, []byte("x = 1"), 0o644))
	fileURI := "file://" + filePath

	m, srv := newTransientTestManager(t, tmpDir)

	_, err := m.Hover(context.Background(), semanticapi.HoverParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{
		"notify:textDocument/didOpen",
		"call:textDocument/hover",
		"notify:textDocument/didClose",
	}, srv.eventLog())
}

func TestTransientOpenWrapsDocumentSymbol(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "mod.py")
	require.NoError(t, os.WriteFile(filePath, []byte("x = 1"), 0o644))
	fileURI := "file://" + filePath

	m, srv := newTransientTestManager(t, tmpDir)

	_, err := m.DocumentSymbol(context.Background(), semanticapi.DocumentSymbolParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{
		"notify:textDocument/didOpen",
		"call:textDocument/documentSymbol",
		"notify:textDocument/didClose",
	}, srv.eventLog())

	m.mu.Lock()
	_, cached := m.files[fileURI]
	m.mu.Unlock()
	assert.False(t, cached, "transient open must not cache the file in m.files")
}

func TestDiagnosticSettleTimeoutDoesNotFail(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "mod.py")
	require.NoError(t, os.WriteFile(filePath, []byte("x = 1"), 0o644))
	fileURI := "file://" + filePath
	rootURI := "file://" + tmpDir

	cb := NewCallbackHandler(nil, nil, nil, nil, caseFS{}, rootURI,
		CallbackHandlerConfig{ScheduleNextTick: func(func()) bool { return true }})
	uri := makeURI(t, rootURI)
	m := New(uri, newTestScheme(), nil, nil, nil, nil,
		Config{NoInitializeServer: true, Callback: cb})
	t.Cleanup(func() { _ = m.Close() })
	srv := &fakeChild{childName: "python", clientCaps: pullClientCaps, initRes: pullServerCaps()}
	m.mu.Lock()
	m.servers[serverKey{languageID: "python", rootURI: rootURI}] = srv
	m.mu.Unlock()

	// The file must be open in the editor for the settle wait to run at
	// all; an unopened file skips it (see
	// TestDiagnosticUnopenedFileSkipsSettleWait).
	fileURIParsed := makeURI(t, fileURI)
	m.mu.Lock()
	m.files[fileURI] = newFile(fileURIParsed, "x = 1\n", "python",
		serverKey{languageID: "python", rootURI: rootURI})
	m.mu.Unlock()

	// Track a pending version the server will never acknowledge with a
	// publishDiagnostics push, so WaitFileProcessed would block.
	cb.FileDidChange(fileURI, 1, true, false)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	_, err := m.Diagnostic(ctx, semanticapi.DocumentDiagnosticParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
	})
	require.NoError(t, err)
	assert.Less(t, time.Since(start), 10*time.Second,
		"Diagnostic must not block on the full caller deadline waiting "+
			"for a publishDiagnostics that never arrives")
	assert.Contains(t, srv.eventLog(), "call:textDocument/diagnostic",
		"the pull request must still be issued after the settle wait")
}

func TestDiagnosticUnopenedFileSkipsSettleWait(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "mod.py")
	require.NoError(t, os.WriteFile(filePath, []byte("x = 1"), 0o644))
	fileURI := "file://" + filePath
	rootURI := "file://" + tmpDir

	cb := NewCallbackHandler(nil, nil, nil, nil, caseFS{}, rootURI,
		CallbackHandlerConfig{ScheduleNextTick: func(func()) bool { return true }})
	uri := makeURI(t, rootURI)
	m := New(uri, newTestScheme(), nil, nil, nil, nil,
		Config{NoInitializeServer: true, Callback: cb})
	t.Cleanup(func() { _ = m.Close() })
	srv := &fakeChild{childName: "python", clientCaps: pullClientCaps, initRes: pullServerCaps()}
	m.mu.Lock()
	m.servers[serverKey{languageID: "python", rootURI: rootURI}] = srv
	m.mu.Unlock()

	// Mark a pending version the server will never acknowledge. Because
	// the file is not open, the settle wait must be skipped entirely
	// rather than waiting out diagnosticSettleTimeout.
	cb.FileDidChange(fileURI, 1, true, false)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	_, err := m.Diagnostic(ctx, semanticapi.DocumentDiagnosticParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
	})
	require.NoError(t, err)
	assert.Less(t, time.Since(start), diagnosticSettleTimeout,
		"Diagnostic for an unopened file must not pay the settle wait")
	// Transient open/close must bracket the pull, and the pull must run.
	assert.Equal(t, []string{
		"notify:textDocument/didOpen",
		"call:textDocument/diagnostic",
		"notify:textDocument/didClose",
	}, srv.eventLog())
}

func TestDiagnosticPropagatesCancellation(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "mod.py")
	require.NoError(t, os.WriteFile(filePath, []byte("x = 1"), 0o644))
	fileURI := "file://" + filePath
	rootURI := "file://" + tmpDir

	cb := NewCallbackHandler(nil, nil, nil, nil, caseFS{}, rootURI,
		CallbackHandlerConfig{ScheduleNextTick: func(func()) bool { return true }})
	uri := makeURI(t, rootURI)
	m := New(uri, newTestScheme(), nil, nil, nil, nil,
		Config{NoInitializeServer: true, Callback: cb})
	t.Cleanup(func() { _ = m.Close() })
	srv := &fakeChild{childName: "python"}
	m.mu.Lock()
	m.servers[serverKey{languageID: "python", rootURI: rootURI}] = srv
	m.mu.Unlock()

	cb.FileDidChange(fileURI, 1, true, false)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := m.Diagnostic(ctx, semanticapi.DocumentDiagnosticParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
	})
	require.ErrorIs(t, err, context.Canceled)
}

func TestDiagnosticPushOnlyServerServesPublishedDiagnostics(t *testing.T) {
	t.Parallel()
	diag := semanticapi.Diagnostic{
		Range: semanticapi.Range{
			Start: semanticapi.Position{Line: 0, Character: 0},
			End:   semanticapi.Position{Line: 0, Character: 3},
		},
		Severity: semanticapi.DiagnosticSeverityWarning,
		Source:   "Lua Diagnostics.",
		Message:  "Undefined global `vim`.",
	}

	tests := []struct {
		name       string
		open       bool
		wantEvents []string
	}{
		{
			name: "unopened file is transiently opened and its publish returned",
			wantEvents: []string{
				"notify:textDocument/didOpen",
				"notify:textDocument/didClose",
			},
		},
		{
			name: "open file returns the cached publish",
			open: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tmpDir := t.TempDir()
			filePath := filepath.Join(tmpDir, "mod.lua")
			require.NoError(t, os.WriteFile(filePath, []byte("vim.notify()\n"), 0o644))
			fileURI := "file://" + filePath
			rootURI := "file://" + tmpDir

			cb := NewCallbackHandler(nil, nil, nil, nil, caseFS{}, rootURI,
				CallbackHandlerConfig{ScheduleNextTick: func(func()) bool { return true }})
			m := New(makeURI(t, rootURI), newTestScheme(), nil, nil, nil, nil,
				Config{NoInitializeServer: true, Callback: cb})
			t.Cleanup(func() { _ = m.Close() })

			publish := func(diags ...semanticapi.Diagnostic) {
				assert.NoError(t, cb.PublishDiagnostics(context.Background(),
					semanticapi.PublishDiagnosticsParams{URI: fileURI, Diagnostics: diags}))
			}
			// Like lua-language-server: no diagnosticProvider, so pulls
			// would be rejected; diagnostics arrive as a push after
			// didOpen and are cleared again on didClose.
			srv := &fakeChild{childName: "lua", onNotify: func(method string, _ any) {
				switch method {
				case "textDocument/didOpen":
					go debug.CapturePanicReport(func() { publish(diag) })
				case "textDocument/didClose":
					publish()
				}
			}}
			m.mu.Lock()
			m.servers[serverKey{languageID: "lua", rootURI: rootURI}] = srv
			if tt.open {
				m.files[fileURI] = newFile(makeURI(t, fileURI), "vim.notify()\n", "lua",
					serverKey{languageID: "lua", rootURI: rootURI})
			}
			m.mu.Unlock()
			if tt.open {
				publish(diag)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			start := time.Now()
			report, err := m.Diagnostic(ctx, semanticapi.DocumentDiagnosticParams{
				TextDocument: semanticapi.TextDocumentIdentifier{URI: fileURI},
			})
			require.NoError(t, err)
			assert.Less(t, time.Since(start), diagnosticSettleTimeout,
				"the publish must end the wait, not the settle timeout")
			assert.Equal(t, "full", report.Kind)
			assert.Equal(t, []semanticapi.Diagnostic{diag}, report.Items)
			assert.Equal(t, tt.wantEvents, srv.eventLog(),
				"a push-only server must never be sent textDocument/diagnostic")
		})
	}
}

func TestAnyServerRunning(t *testing.T) {
	t.Parallel()

	newManager := func(t *testing.T) *Manager {
		t.Helper()
		uri := makeURI(t, "file:///workspace")
		m := New(uri, newTestScheme(), nil, nil, nil, nil,
			Config{NoInitializeServer: true})
		t.Cleanup(func() { _ = m.Close() })
		return m
	}

	t.Run("no servers: false", func(t *testing.T) {
		t.Parallel()
		m := newManager(t)
		assert.False(t, m.AnyServerRunning())
	})

	t.Run("alive server: true", func(t *testing.T) {
		t.Parallel()
		m := newManager(t)
		m.mu.Lock()
		m.servers[serverKey{languageID: "python", rootURI: "file:///workspace"}] =
			&fakeChild{childName: "python", alive: true}
		m.mu.Unlock()
		assert.True(t, m.AnyServerRunning())
	})

	t.Run("only dead servers: false", func(t *testing.T) {
		t.Parallel()
		m := newManager(t)
		m.mu.Lock()
		m.servers[serverKey{languageID: "python", rootURI: "file:///workspace"}] =
			&fakeChild{childName: "python", alive: false}
		m.mu.Unlock()
		assert.False(t, m.AnyServerRunning())
	})
}

// pullClientCaps is the client half of the pull-diagnostics gate: raw
// InitializeParams.Capabilities advertising textDocument.diagnostic.
var pullClientCaps = json.RawMessage(`{"textDocument":{"diagnostic":{}}}`)

// pullServerCaps is the server half of the gate: an initialize result
// advertising diagnosticProvider.
func pullServerCaps() semanticapi.InitializeResult {
	return semanticapi.InitializeResult{
		Capabilities: semanticapi.ServerCapabilities{
			DiagnosticProvider: &semanticapi.DiagnosticOptions{},
		},
	}
}

const testPullDebounce = 30 * time.Millisecond

// newPullTestManager builds a Manager rooted at a temp dir with srv
// registered as the python backend and a short pull debounce, and
// returns the manager, the recording callback and a python file URI
// inside the root.
func newPullTestManager(
	t *testing.T, srv *fakeChild,
) (*Manager, *testCallback, string) {
	t.Helper()
	tmpDir := t.TempDir()
	rootURI := "file://" + tmpDir
	filePath := filepath.Join(tmpDir, "mod.py")
	require.NoError(t, os.WriteFile(filePath, []byte("x = 1\n"), 0o644))

	callback := &testCallback{}
	m := New(makeURI(t, rootURI), newTestScheme(), nil, nil, nil, nil,
		Config{
			NoInitializeServer:      true,
			Callback:                callback,
			PullDiagnosticsDebounce: testPullDebounce,
		})
	t.Cleanup(func() { _ = m.Close() })

	srv.rootURI = rootURI
	m.mu.Lock()
	m.servers[serverKey{languageID: "python", rootURI: rootURI}] = srv
	m.mu.Unlock()
	return m, callback, "file://" + filePath
}

// openPullFile drives the open event so the file is tracked in m.files
// and waits for the open-triggered pull to settle.
func openPullFile(t *testing.T, m *Manager, fileURI string) {
	t.Helper()
	require.NoError(t, m.handle(textapi.Event{
		Type:    textapi.EventTypeOpen,
		URI:     makeURI(t, fileURI),
		Content: "x = 1\n",
	}))
}

func pullCount(srv *fakeChild) int {
	n := 0
	for _, c := range srv.callMethods() {
		if c == "textDocument/diagnostic" {
			n++
		}
	}
	return n
}

func publishedDiagnostics(cb *testCallback) []publishedDiagnostic {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return append([]publishedDiagnostic(nil), cb.publishes...)
}

func TestPullDiagnosticsBridge_PublishesReport(t *testing.T) {
	t.Parallel()
	diag := semanticapi.Diagnostic{
		Range: semanticapi.Range{
			Start: semanticapi.Position{Line: 3, Character: 4},
			End:   semanticapi.Position{Line: 3, Character: 9},
		},
		Severity: semanticapi.DiagnosticSeverityError,
		Source:   "rust-analyzer",
		Message:  "expected u32, found &str",
	}
	srv := &fakeChild{
		childName:  "python",
		clientCaps: pullClientCaps,
		initRes:    pullServerCaps(),
		diagReport: semanticapi.DocumentDiagnosticReport{
			Kind:  "full",
			Items: []semanticapi.Diagnostic{diag},
		},
	}
	m, cb, fileURI := newPullTestManager(t, srv)
	openPullFile(t, m, fileURI)

	require.Eventually(t, func() bool {
		return len(publishedDiagnostics(cb)) > 0
	}, time.Second, 5*time.Millisecond,
		"open must schedule a pull and republish its report")

	got := publishedDiagnostics(cb)[0]
	assert.Equal(t, fileURI, got.params.URI)
	assert.Equal(t, []semanticapi.Diagnostic{diag}, got.params.Diagnostics)
	assert.Equal(t, int32(firstFileVersion), got.params.Version,
		"the publish must carry the file's current version so the "+
			"callback's version tracking settles")
	assert.Equal(t, "python:pull", got.metadata.ServerName,
		"the bridge must publish under its own server slot")
	assert.Equal(t, srv.key().rootURI, got.metadata.RootURI)
}

func TestPullDiagnosticsBridge_DebouncesEdits(t *testing.T) {
	t.Parallel()
	srv := &fakeChild{
		childName:  "python",
		clientCaps: pullClientCaps,
		initRes:    pullServerCaps(),
		diagReport: semanticapi.DocumentDiagnosticReport{Kind: "full"},
	}
	m, cb, fileURI := newPullTestManager(t, srv)
	openPullFile(t, m, fileURI)
	require.Eventually(t, func() bool {
		return pullCount(srv) == 1
	}, time.Second, 5*time.Millisecond)

	const edits = 5
	for range edits {
		require.NoError(t, m.handle(textapi.Event{
			Type:    textapi.EventTypeEdit,
			URI:     makeURI(t, fileURI),
			Content: "y",
		}))
	}
	require.Eventually(t, func() bool {
		return pullCount(srv) == 2
	}, time.Second, 5*time.Millisecond,
		"a burst of edits must collapse into one additional pull")
	time.Sleep(4 * testPullDebounce)
	assert.Equal(t, 2, pullCount(srv),
		"no further pulls may fire after the burst settles")

	// The publish must reflect the version the edits produced, not the
	// version at the time the timer was armed.
	publishes := publishedDiagnostics(cb)
	require.NotEmpty(t, publishes)
	assert.Equal(t, int32(firstFileVersion+edits),
		publishes[len(publishes)-1].params.Version)
}

func TestPullDiagnosticsBridge_SaveTriggersPull(t *testing.T) {
	t.Parallel()
	srv := &fakeChild{
		childName:  "python",
		clientCaps: pullClientCaps,
		initRes:    pullServerCaps(),
		diagReport: semanticapi.DocumentDiagnosticReport{Kind: "full"},
	}
	m, _, fileURI := newPullTestManager(t, srv)
	openPullFile(t, m, fileURI)
	require.Eventually(t, func() bool {
		return pullCount(srv) == 1
	}, time.Second, 5*time.Millisecond)

	require.NoError(t, m.handle(textapi.Event{
		Type:    textapi.EventTypeFlush,
		URI:     makeURI(t, fileURI),
		Content: "x = 2\n",
	}))
	require.Eventually(t, func() bool {
		return pullCount(srv) == 2
	}, time.Second, 5*time.Millisecond)
}

func TestPullDiagnosticsBridge_Gates(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		clientCaps json.RawMessage
		initRes    semanticapi.InitializeResult
	}{
		{
			name:       "server omits diagnosticProvider",
			clientCaps: pullClientCaps,
			initRes:    semanticapi.InitializeResult{},
		},
		{
			name:       "client omits textDocument.diagnostic",
			clientCaps: json.RawMessage(`{"textDocument":{"hover":{}}}`),
			initRes:    pullServerCaps(),
		},
		{
			name:    "no capabilities at all",
			initRes: semanticapi.InitializeResult{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := &fakeChild{
				childName:  "python",
				clientCaps: tt.clientCaps,
				initRes:    tt.initRes,
				diagReport: semanticapi.DocumentDiagnosticReport{Kind: "full"},
			}
			m, cb, fileURI := newPullTestManager(t, srv)
			openPullFile(t, m, fileURI)
			time.Sleep(4 * testPullDebounce)
			assert.Zero(t, pullCount(srv),
				"a server without the full handshake must never be pulled")
			assert.Empty(t, publishedDiagnostics(cb))
		})
	}
}

func TestPullDiagnosticsBridge_UnchangedReportSkipsPublish(t *testing.T) {
	t.Parallel()
	srv := &fakeChild{
		childName:  "python",
		clientCaps: pullClientCaps,
		initRes:    pullServerCaps(),
		diagReport: semanticapi.DocumentDiagnosticReport{
			Kind: "unchanged", ResultID: "abc",
		},
	}
	m, cb, fileURI := newPullTestManager(t, srv)
	openPullFile(t, m, fileURI)
	require.Eventually(t, func() bool {
		return pullCount(srv) == 1
	}, time.Second, 5*time.Millisecond)
	time.Sleep(2 * testPullDebounce)
	assert.Empty(t, publishedDiagnostics(cb),
		"an unchanged report must leave the cached diagnostics alone")
}

func TestPullDiagnosticsBridge_RefreshRePullsOpenFiles(t *testing.T) {
	t.Parallel()
	srv := &fakeChild{
		childName:  "python",
		clientCaps: pullClientCaps,
		initRes:    pullServerCaps(),
		diagReport: semanticapi.DocumentDiagnosticReport{Kind: "full"},
	}
	m, cb, fileURI := newPullTestManager(t, srv)
	openPullFile(t, m, fileURI)
	require.Eventually(t, func() bool {
		return pullCount(srv) == 1
	}, time.Second, 5*time.Millisecond)

	require.NoError(t, m.callback.DiagnosticRefresh(t.Context()))
	require.Eventually(t, func() bool {
		return pullCount(srv) == 2
	}, time.Second, 5*time.Millisecond)

	cb.mu.Lock()
	forwarded := cb.diagnosticRefreshCount
	cb.mu.Unlock()
	assert.Equal(t, 1, forwarded,
		"the decorator must forward the refresh to the configured callback")
}

func TestPullDiagnosticsBridge_CloseCancelsPending(t *testing.T) {
	t.Parallel()
	srv := &fakeChild{
		childName:  "python",
		clientCaps: pullClientCaps,
		initRes:    pullServerCaps(),
		diagReport: semanticapi.DocumentDiagnosticReport{Kind: "full"},
	}
	m, _, fileURI := newPullTestManager(t, srv)
	require.NoError(t, m.handle(textapi.Event{
		Type:    textapi.EventTypeOpen,
		URI:     makeURI(t, fileURI),
		Content: "x = 1\n",
	}))
	require.NoError(t, m.handle(textapi.Event{
		Type: textapi.EventTypeClose,
		URI:  makeURI(t, fileURI),
	}))
	time.Sleep(4 * testPullDebounce)
	assert.Zero(t, pullCount(srv),
		"closing the document must cancel the pending pull")
}

func TestWithEnsuredOpenWaitsForAStartingServer(t *testing.T) {
	tests := []struct {
		name string
		// starting records a server of the language as starting.
		starting bool
		// then is what becomes of it while the request waits.
		then    ServerState
		wantErr error
	}{
		{name: "a server that comes up answers", starting: true, then: ServerRunning},
		{name: "a server that fails to start ends the wait", starting: true, then: ServerFailed, wantErr: ErrNoServer},
		{name: "no server starting fails at once", wantErr: ErrNoServer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			rootURI := "file://" + dir
			path := filepath.Join(dir, "main.lua")
			require.NoError(t, os.WriteFile(path, []byte("require(\"util\")\n"), 0o644))
			m := New(makeURI(t, rootURI), newTestScheme(), nil, nil, nil, nil,
				Config{NoInitializeServer: true, Callback: &testCallback{}})
			t.Cleanup(func() { _ = m.Close() })
			key := serverKey{languageID: "lua", rootURI: rootURI}
			id := serverID{key: key, name: "lua"}
			srv := &fakeChild{childName: "lua", rootURI: rootURI,
				callResult: json.RawMessage(`[{"uri":"` + rootURI + `/util.lua","range":{}}]`)}
			if tt.starting {
				m.mu.Lock()
				m.statuses[id] = ServerStatus{State: ServerStarting}
				m.mu.Unlock()
				go debug.CapturePanicReport(func() {
					time.Sleep(3 * serverPoll)
					m.mu.Lock()
					defer m.mu.Unlock()
					m.statuses[id] = ServerStatus{State: tt.then}
					if tt.then == ServerRunning {
						m.servers[key] = srv
					}
				})
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			res, err := m.Definition(ctx, semanticapi.DefinitionParams{
				TextDocument: semanticapi.TextDocumentIdentifier{URI: "file://" + path},
			})
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Len(t, res.Locations, 1)
			assert.Equal(t, rootURI+"/util.lua", res.Locations[0].URI)
			assert.Contains(t, srv.calls, "textDocument/definition")
		})
	}
}
