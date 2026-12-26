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

package ideauthorizer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	blueauth "github.com/unstablebuild/blue/auth"
	"github.com/unstablebuild/rune-go-sdk/api/extensionapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/text/texttest"
)

// loggedCommands returns the commands l keeps, newest first.
func loggedCommands(t *testing.T, l *commandLog) []commandRecord {
	t.Helper()
	records, _, err := l.latest(context.Background(), commandLogSize)
	require.NoError(t, err)
	return records
}

func testWorkspaceURI(t *testing.T, s string) workspaceapi.URI {
	t.Helper()
	uri, err := workspaceapi.ParseURI(s)
	require.NoError(t, err)
	return uri
}

func TestCommandLogDropsTheOldestPastItsSize(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	storage := storagestub.NewInMemoryService()
	l := newCommandLog(storage, testWorkspace)
	l.size = 5
	for i := range 8 {
		l.add(commandRecord{Command: fmt.Sprint(i)})
	}

	records, idx, err := l.latest(ctx, 100)
	require.NoError(t, err)
	var commands []string
	for _, r := range records {
		commands = append(commands, r.Command)
	}
	assert.Equal(t, []string{"7", "6", "5", "4", "3"}, commands)
	assert.Equal(t, int64(5), idx.N)
	assert.Equal(t, int64(8), idx.Next)
	for seq := range int64(3) {
		var r commandRecord
		assert.ErrorIs(t, storage.Get(ctx, commandRecordID(seq), &r), storageapi.ErrNotFound,
			"command %d is dropped from storage", seq)
	}

	records, _, err = l.latest(ctx, 2)
	require.NoError(t, err)
	require.Len(t, records, 2)
	assert.Equal(t, "7", records[0].Command)
}

func TestCommandLogOutlivesTheAuthorizer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	storage := storagestub.NewInMemoryService()
	before := newCommandLog(storage, testWorkspace)
	before.add(commandRecord{Command: "go test ./..."})
	before.addJudgement(judgement{run: true})
	require.NoError(t, before.flush(ctx))

	reopened := newCommandLog(storage, testWorkspace)
	reopened.add(commandRecord{Command: "make lint"})
	records, idx, err := reopened.latest(ctx, 10)
	require.NoError(t, err)
	require.Len(t, records, 2)
	assert.Equal(t, "make lint", records[0].Command)
	assert.Equal(t, "go test ./...", records[1].Command)
	assert.Equal(t, int64(1), idx.ModelCalls)
}

func TestCommandLogIsSharedByWorkspaces(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	storage := storagestub.NewInMemoryService()
	logs := []*commandLog{
		newCommandLog(storage, testWorkspaceURI(t, "file:///a")),
		newCommandLog(storage, testWorkspaceURI(t, "file:///b")),
	}
	const each = 20
	var wg sync.WaitGroup
	for _, l := range logs {
		for i := range each {
			wg.Go(func() { l.add(commandRecord{Command: fmt.Sprint(i)}) })
		}
	}
	wg.Wait()
	require.NoError(t, logs[1].flush(ctx))

	records, idx, err := logs[0].latest(ctx, 100)
	require.NoError(t, err)
	assert.Len(t, records, 2*each, "no write is lost to another workspace's")
	assert.Equal(t, int64(2*each), idx.N)
	workspaces := map[string]int{}
	for _, r := range records {
		workspaces[r.Workspace]++
	}
	assert.Equal(t, map[string]int{"file:///a": each, "file:///b": each}, workspaces)
}

func TestCommandLogAddsUpModelCalls(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	l := newCommandLog(storagestub.NewInMemoryService(), testWorkspace)
	l.addJudgement(judgement{run: true, usage: llmapi.Usage{TokensSent: 300, TokensReceived: 1}})
	l.addJudgement(judgement{usage: llmapi.Usage{TokensSent: 320, TokensReceived: 2}})
	l.addJudgement(judgement{err: errors.New("unauthorized")})
	_, idx, err := l.latest(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(3), idx.ModelCalls)
	assert.Equal(t, int64(1), idx.ModelAllowed)
	assert.Equal(t, int64(1), idx.ModelFailed)
	assert.Equal(t, int64(620), idx.TokensSent)
	assert.Equal(t, int64(3), idx.TokensReceived)
}

// blockingStorage blocks writing records until release is closed, and
// closes entered when it starts the first.
type blockingStorage struct {
	storageapi.Service
	entered, release chan struct{}
	once             sync.Once
}

func newBlockingStorage() *blockingStorage {
	return &blockingStorage{
		Service: storagestub.NewInMemoryService(),
		entered: make(chan struct{}), release: make(chan struct{}),
	}
}

func (s *blockingStorage) Set(ctx context.Context, id string, doc any) error {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	return s.Service.Set(ctx, id, doc)
}

func TestCommandLogWritesInTheBackground(t *testing.T) {
	t.Parallel()

	storage := newBlockingStorage()
	ext := testRegularExtension(extensionapi.NewPermissions(extensionapi.PermissionExecute))
	ext.VerifiedPublisher = testVerifiedPublisher
	a, err := NewAuthorizer(texttest.NopEditor(), &stubPromptOpener{decision: PermissionDenyOnce},
		storagestub.NewInMemoryService(), syncScheduleNextTick, &capturingStatus{}, testTrustStore(t),
		newFakeHost(), testWorkspace, Config{
			AutoAuthorizeCommands:          true,
			AutoAuthorizeVerifiedPublisher: true,
			CommandLog:                     storage,
		})
	require.NoError(t, err)
	ctx := blueauth.ContextWithClaims(context.Background(), blueauth.UserClaims[Extension]{Extra: ext})
	require.NoError(t, a.AuthorizeCommand(ctx, workspaceapi.Cmd{Path: "/bin/grep", Args: []string{"foo"}}))
	select {
	case <-storage.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the record was never written")
	}

	read := make(chan []commandRecord, 1)
	go debug.CapturePanicReport(func() { read <- loggedCommands(t, a.commands) })
	select {
	case <-read:
		t.Fatal("reading the log does not wait for the records being written")
	case <-time.After(20 * time.Millisecond):
	}
	close(storage.release)
	select {
	case records := <-read:
		require.Len(t, records, 1)
		assert.Equal(t, commandSourceModeOff, records[0].Source)
	case <-time.After(5 * time.Second):
		t.Fatal("reading the log did not finish")
	}
}

func TestCommandLogDropsRecordsStorageCannotKeepUpWith(t *testing.T) {
	t.Parallel()

	storage := newBlockingStorage()
	l := newCommandLog(storage, testWorkspace)
	l.maxQueued = 3
	l.add(commandRecord{Command: "0"})
	<-storage.entered
	for i := range 5 {
		l.add(commandRecord{Command: fmt.Sprint(i + 1)})
	}
	close(storage.release)

	var commands []string
	for _, r := range loggedCommands(t, l) {
		commands = append(commands, r.Command)
	}
	assert.Equal(t, []string{"3", "2", "1", "0"}, commands, "the writes past the cap are dropped")
}

func TestCommandLogFlushHonorsTheContext(t *testing.T) {
	t.Parallel()

	storage := newBlockingStorage()
	defer close(storage.release)
	l := newCommandLog(storage, testWorkspace)
	l.add(commandRecord{Command: "ls"})
	<-storage.entered
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, _, err := l.latest(ctx, 10)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

// failingStorage fails every call.
type failingStorage struct {
	storageapi.Service
}

var errFailingStorage = errors.New("disk full")

func (failingStorage) Create(context.Context, string, any) error { return errFailingStorage }
func (failingStorage) Set(context.Context, string, any) error    { return errFailingStorage }
func (failingStorage) Get(context.Context, string, any) error    { return errFailingStorage }
func (failingStorage) Delete(context.Context, string) error      { return errFailingStorage }
func (failingStorage) Update(
	context.Context, string, []storageapi.Update, ...storageapi.Precondition,
) error {
	return errFailingStorage
}

func TestCommandLogWithoutStorage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for name, l := range map[string]*commandLog{
		"nil":        nil,
		"no storage": newCommandLog(nil, testWorkspace),
		"failing":    newCommandLog(failingStorage{}, testWorkspace),
	} {
		l.add(commandRecord{Command: "ls"})
		l.addJudgement(judgement{run: true})
		records, _, err := l.latest(ctx, 10)
		if name == "failing" {
			assert.ErrorIs(t, err, errFailingStorage)
			continue
		}
		require.NoError(t, err, name)
		assert.Empty(t, records, name)
	}
}

func TestCommandLogWritesEveryDecisionToRunesLog(t *testing.T) {
	hook := logtest.NewGlobal()
	t.Cleanup(hook.Reset)
	ctx := context.Background()
	l := newCommandLog(storagestub.NewInMemoryService(), testWorkspace)
	afterAsk := commandRecord{
		Command: "bash -c 'bluectl issue edit RUNE-437' in /ws", Fingerprint: "a1b2c3d4",
		Requester: "extension Rune Agent", Source: commandSourceUser,
		Judgement: &loggedJudgement{Model: "anthropic/claude-haiku-5-5", Duration: time.Second, TokensSent: 400},
	}
	skipped := commandRecord{
		Command: "bash -c 'git push' in /ws", Fingerprint: "e5f6a7b8", Requester: "extension Rune Agent",
		Source: commandSourceUser, Note: "a file it runs changed since you approved it",
	}
	l.add(afterAsk)
	l.add(skipped)
	require.NoError(t, l.flush(ctx))

	var lines []string
	for _, e := range hook.AllEntries() {
		if e.Level <= logrus.InfoLevel && strings.HasPrefix(e.Message, "authorizer: command ") {
			lines = append(lines, e.Message)
		}
	}
	require.Len(t, lines, 2, "%q", lines)
	assert.Contains(t, lines[0], "command sha256:a1b2c3d4 refused by you, after the model "+
		"(anthropic/claude-haiku-5-5: ask in 1s, 400 tokens sent, 0 received)")
	assert.Contains(t, lines[1], "command sha256:e5f6a7b8 refused by you, without the model: "+
		"a file it runs changed since you approved it")
	for _, line := range lines {
		assert.Contains(t, line, "for extension Rune Agent, workspace "+testWorkspace.String())
		assert.NotContains(t, line, "bluectl", "Rune's log never holds the command")
		assert.NotContains(t, line, "git push")
	}
}

func TestCommandRecordString(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 25, 14, 2, 11, 0, time.Local)
	record := func(allowed bool, source commandSource) commandRecord {
		return commandRecord{
			Time: at, Workspace: "file:///ws", Requester: "extension Rune Agent",
			Command: "bash -c 'git push' in /ws", Fingerprint: "a1b2c3d4", Allowed: allowed, Source: source,
		}
	}
	const model = "anthropic/claude-haiku-5-5"
	byModel := record(true, commandSourceModel)
	byModel.Judgement = &loggedJudgement{Model: model, Run: true, Duration: 612 * time.Millisecond,
		TokensSent: 312, TokensReceived: 1}
	afterModel := record(false, commandSourceUser)
	afterModel.Judgement = &loggedJudgement{Model: model, Duration: 700 * time.Millisecond}
	failedModel := record(false, commandSourceUser)
	failedModel.Judgement = &loggedJudgement{Model: model, Failure: "no reply in 5s", Duration: 5 * time.Second}
	withoutModel := record(true, commandSourceUser)
	withoutModel.Note = "it is not a shell script"
	failed := record(false, commandSourceError)
	failed.Note = "storage unavailable"
	const suffix = " — bash -c 'git push' in /ws (sha256:a1b2c3d4), for extension Rune Agent, workspace file:///ws"
	for _, tt := range []struct {
		record commandRecord
		want   string
	}{
		{byModel, "2026-12-25 14:02:11 allowed by the model (anthropic/claude-haiku-5-5: run in 610ms, " +
			"312 tokens sent, 1 received)"},
		{afterModel, "2026-12-25 14:02:11 refused by you, after the model (anthropic/claude-haiku-5-5: " +
			"ask in 700ms, 0 tokens sent, 0 received)"},
		{failedModel, "2026-12-25 14:02:11 refused by you, after the model (anthropic/claude-haiku-5-5: " +
			"failed: no reply in 5s in 5s, 0 tokens sent, 0 received)"},
		{withoutModel, "2026-12-25 14:02:11 allowed by you, without the model: it is not a shell script"},
		{record(true, commandSourceSaved), "2026-12-25 14:02:11 allowed by a saved decision"},
		{record(false, commandSourceRecent), "2026-12-25 14:02:11 refused by a recent decision"},
		{record(true, commandSourceModeOff), "2026-12-25 14:02:11 allowed by authorizer.mode off"},
		{record(true, commandSourceShared), "2026-12-25 14:02:11 allowed as an identical command at the same time"},
		{failed, "2026-12-25 14:02:11 refused as checking it failed: storage unavailable"},
	} {
		assert.Equal(t, tt.want+suffix, tt.record.String())
	}
}
