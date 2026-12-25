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

package llmsearch

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/llm/llamacpp"
	"unstable.build/rune/internal/llm/llmmemory"
	"unstable.build/rune/internal/workspace"
)

// testDirectories are Directories over in-memory storage, reopened with
// open.
type testDirectories struct {
	storage storageapi.Service
	svc     *Service
	notify  *recordingNotifications
	dirs    *Directories
	// delay is the DirectoriesConfig.Delay the directories open with.
	delay time.Duration
}

func newTestDirectories(t *testing.T, reg *llamacpp.Registry, embed EmbedderFactory) *testDirectories {
	t.Helper()
	storage := storagestub.NewInMemoryService()
	t.Cleanup(func() { _ = storage.Close() })
	td := &testDirectories{storage: storage, svc: newService(t, reg, embed), notify: &recordingNotifications{}}
	td.open(t)
	return td
}

// open closes the directories, if open, and opens them again.
func (td *testDirectories) open(t *testing.T) {
	t.Helper()
	if td.dirs != nil {
		require.NoError(t, td.dirs.Close())
	}
	dirs, err := td.svc.OpenDirectories(DirectoriesConfig{
		Storage: td.storage,
		FS: func(dir string) (workspaceapi.FileSystem, error) {
			root, err := workspaceapi.CurrentUserHostURI(dir)
			if err != nil {
				return nil, err
			}
			return workspace.NewFileScheme(context.Background(), config.NopConfig(), root)
		},
		Formats:  []Format{CodeFormat(DefaultOptions()), ConversationFormat(), MemoriesFormat()},
		Notify:   td.notify,
		Schedule: syncTick,
		Delay:    td.delay,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = dirs.Close() })
	td.dirs = dirs
}

func (td *testDirectories) search(
	t *testing.T, dir searchapi.Directory, query string,
) ([]searchapi.SemanticResult, searchapi.SemanticStatus) {
	t.Helper()
	it, st, err := td.dirs.Search(context.Background(), dir,
		searchapi.SemanticRequest{Query: query, Meaning: true, Model: localModel(testModel)})
	require.NoError(t, err)
	hits, err := iterator.ToSlice(context.Background(), it)
	require.NoError(t, err)
	return hits, st
}

func noPrepare(context.Context, repl.ProgressWriter) error { return nil }

func TestDirectoriesStates(t *testing.T) {
	td := newTestDirectories(t, newRegistry(t, true), NewFakeEmbedderFactory())
	dir := searchapi.Directory{Path: manyFiles(t, 3)}
	assert.Equal(t, DirectoryState{}, td.dirs.State(dir))
	assert.True(t, td.dirs.Request(dir))
	assert.False(t, td.dirs.Request(dir), "a request is in flight")
	assert.Equal(t, DirectoryState{Building: true}, td.dirs.State(dir))

	var during DirectoryState
	prepare := func(context.Context, repl.ProgressWriter) error {
		during = td.dirs.State(dir)
		return nil
	}
	require.NoError(t, td.dirs.Index(context.Background(), dir, false, repl.NopProgressWriter(), prepare))
	assert.Equal(t, DirectoryState{Building: true}, during)
	assert.Equal(t, DirectoryState{Open: true}, td.dirs.State(dir))
	_, _, err := td.dirs.Search(context.Background(), searchapi.Directory{Path: t.TempDir()},
		searchapi.SemanticRequest{Model: localModel(testModel)})
	assert.ErrorIs(t, err, ErrNoIndex)
	_, _, err = td.dirs.Search(context.Background(), dir, searchapi.SemanticRequest{})
	assert.ErrorIs(t, err, searchapi.ErrUnsupported, "the model must be local")
	hits, _ := td.search(t, dir, "quokka01")
	assert.Equal(t, []string{"f01.go"}, paths(hits))

	td.delay = time.Hour
	td.open(t)
	assert.Equal(t, DirectoryState{Open: true}, td.dirs.State(dir), "an enabled directory opens again")
	list := td.dirs.List()
	require.Len(t, list, 1)
	assert.Equal(t, "code", list[0].Directory.Format)
	hits, _ = td.search(t, dir, "quokka02")
	assert.Equal(t, []string{"f02.go"}, paths(hits), "a search does not wait out the delay")
	assert.True(t, td.dirs.Request(dir), "a request after the last one ended is the first again")
	notified, _ := td.notify.snapshot()
	assert.Empty(t, notified, "directories are silent")
}

func TestDirectoriesDecline(t *testing.T) {
	td := newTestDirectories(t, newRegistry(t, true), NewFakeEmbedderFactory())
	never := searchapi.Directory{Path: manyFiles(t, 1)}
	later := searchapi.Directory{Path: manyFiles(t, 1)}
	ctx := context.Background()
	for _, dir := range []searchapi.Directory{never, later} {
		require.True(t, td.dirs.Request(dir))
	}
	require.NoError(t, td.dirs.Decline(ctx, never, true))
	require.NoError(t, td.dirs.Decline(ctx, later, false))
	assert.Equal(t, DirectoryState{Declined: true}, td.dirs.State(never))
	assert.Equal(t, DirectoryState{Postponed: true}, td.dirs.State(later))

	td.open(t)
	assert.Equal(t, DirectoryState{Declined: true}, td.dirs.State(never), "Never is saved")
	assert.Equal(t, DirectoryState{}, td.dirs.State(later), "a postponement lasts the session")

	require.NoError(t, td.dirs.Index(ctx, never, true, repl.NopProgressWriter(), noPrepare))
	assert.Equal(t, DirectoryState{Open: true, Words: true}, td.dirs.State(never), "indexing by hand clears Never")
	require.NoError(t, td.dirs.Decline(ctx, never, true))
	require.NoError(t, td.dirs.Remove(ctx, never))
	assert.Equal(t, DirectoryState{}, td.dirs.State(never), "Remove forgets Never")
	td.open(t)
	assert.Equal(t, DirectoryState{}, td.dirs.State(never))
	assert.Empty(t, td.dirs.List(), "a postponed directory is not saved")
}

func TestDirectoriesWaitWakes(t *testing.T) {
	errPrepare := errors.New("download failed")
	tests := []struct {
		name string
		end  func(d *Directories, dir searchapi.Directory) error
		want DirectoryState
	}{
		{
			name: "index",
			end: func(d *Directories, dir searchapi.Directory) error {
				return d.Index(context.Background(), dir, false, repl.NopProgressWriter(), noPrepare)
			},
			want: DirectoryState{Open: true},
		},
		{
			name: "failed prepare",
			end: func(d *Directories, dir searchapi.Directory) error {
				err := d.Index(context.Background(), dir, false, repl.NopProgressWriter(),
					func(context.Context, repl.ProgressWriter) error { return errPrepare })
				if !errors.Is(err, errPrepare) {
					return err
				}
				return nil
			},
			want: DirectoryState{},
		},
		{
			name: "decline",
			end: func(d *Directories, dir searchapi.Directory) error {
				return d.Decline(context.Background(), dir, false)
			},
			want: DirectoryState{Postponed: true},
		},
		{
			name: "interrupted",
			end: func(d *Directories, dir searchapi.Directory) error {
				ctx, cancel := context.WithCancel(context.Background())
				err := d.Index(ctx, dir, false, repl.NopProgressWriter(), func(context.Context, repl.ProgressWriter) error {
					cancel()
					return context.Canceled
				})
				if !errors.Is(err, context.Canceled) {
					return err
				}
				return nil
			},
			want: DirectoryState{Postponed: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := newTestDirectories(t, newRegistry(t, true), NewFakeEmbedderFactory())
			dir := searchapi.Directory{Path: manyFiles(t, 2)}
			require.True(t, td.dirs.Request(dir))
			waited := make(chan error, 1)
			go func() { waited <- td.dirs.Wait(context.Background(), dir) }()
			require.NoError(t, tt.end(td.dirs, dir))
			require.NoError(t, <-waited)
			assert.Equal(t, tt.want, td.dirs.State(dir))
		})
	}
}

func TestDirectoriesLeaveTheWorkspaceIndexAtTheSamePathAlone(t *testing.T) {
	ti := openTestIndex(t, true, DefaultOptions())
	before := ti.idx.Status()
	td := &testDirectories{storage: storagestub.NewInMemoryService(), svc: ti.svc, notify: &recordingNotifications{}}
	t.Cleanup(func() { _ = td.storage.Close() })
	td.open(t)
	dir := searchapi.Directory{Path: ti.dir}
	require.NoError(t, td.dirs.Index(context.Background(), dir, true, repl.NopProgressWriter(), noPrepare))
	require.NoError(t, td.dirs.Remove(context.Background(), dir))

	idx, ok := ti.svc.Index(ti.root)
	require.True(t, ok)
	assert.Same(t, ti.idx, idx)
	ti.wait(t)
	assert.Equal(t, before.Files, ti.idx.Status().Files)
	assert.NotEmpty(t, ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "radius"}))
}

func TestDirectoriesEnableMemories(t *testing.T) {
	for _, downloaded := range []bool{false, true} {
		t.Run(map[bool]string{false: "words", true: "meaning"}[downloaded], func(t *testing.T) {
			td := newTestDirectories(t, newRegistry(t, downloaded), NewFakeEmbedderFactory())
			dir := searchapi.Directory{Path: memoryModule(t), Format: llmmemory.SearchFormat}
			assert.Error(t, td.dirs.Enable(context.Background(), searchapi.Directory{Path: dir.Path}),
				"code asks before it is indexed")
			require.NoError(t, td.dirs.Enable(context.Background(), dir))
			idx, ok := td.dirs.index(dir)
			require.True(t, ok)
			require.NoError(t, idx.Wait(context.Background()))
			st, ok := td.dirs.Status(dir)
			require.True(t, ok)
			assert.Equal(t, map[string]int{stateDone: 1, stateSkipped: 1}, st.Files)
			assert.Equal(t, downloaded, st.Vectors > 0)
			assert.Equal(t, DirectoryState{Open: true}, td.dirs.State(dir))
			hits, sst := td.search(t, dir, "ninety columns")
			require.NotEmpty(t, hits)
			assert.Equal(t, !downloaded, sst.WordsOnly)
		})
	}
}

// documentGate holds every embedding of documents until open is closed,
// and embeds queries at once.
type documentGate struct {
	fakeEmbedder
	entered chan struct{}
	once    sync.Once
	open    chan struct{}
}

func (e *documentGate) EmbedTexts(ctx context.Context, texts []string) ([][]float32, error) {
	if !strings.HasPrefix(texts[0], "task: ") {
		e.once.Do(func() { close(e.entered) })
		select {
		case <-e.open:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return e.fakeEmbedder.EmbedTexts(ctx, texts)
}

func TestDirectoriesSearchMemoriesWhileTheyAreIndexed(t *testing.T) {
	embed := &documentGate{entered: make(chan struct{}), open: make(chan struct{})}
	td := newTestDirectories(t, newRegistry(t, true), embedWith(embed))
	dir := searchapi.Directory{Path: memoryModule(t), Format: llmmemory.SearchFormat}
	require.NoError(t, td.dirs.Enable(context.Background(), dir))
	<-embed.entered

	assert.Equal(t, DirectoryState{Open: true}, td.dirs.State(dir), "indexing memories in the background is no build")
	require.NoError(t, td.dirs.Enable(context.Background(), dir), "an open directory is on already")
	hits, st := td.search(t, dir, "ninety columns")
	assert.Empty(t, hits)
	assert.True(t, st.Indexing)
	assert.Regexp(t, `^\d memor(y|ies) left to index`, st.Message)

	close(embed.open)
	idx, ok := td.dirs.index(dir)
	require.True(t, ok)
	require.NoError(t, idx.Wait(context.Background()))
	hits, st = td.search(t, dir, "ninety columns")
	assert.Equal(t, []string{"commit_style.go"}, paths(hits))
	assert.Zero(t, st)
}

func TestDirectoriesIndexByWordsThenMeaning(t *testing.T) {
	embed := newCountingEmbedder()
	td := newTestDirectories(t, newRegistry(t, true), embedWith(embed))
	dir := searchapi.Directory{Path: manyFiles(t, 3)}
	prepared := 0
	prepare := func(context.Context, repl.ProgressWriter) error {
		prepared++
		return nil
	}
	require.NoError(t, td.dirs.Index(context.Background(), dir, true, repl.NopProgressWriter(), prepare))
	assert.Zero(t, prepared)
	assert.Zero(t, embed.count())
	hits, st := td.search(t, dir, "quokka02")
	assert.Equal(t, []string{"f02.go"}, paths(hits))
	assert.Equal(t, searchapi.SemanticStatus{WordsOnly: true, Message: "searched by words only"}, st)
	assert.True(t, td.dirs.List()[0].State.Words)

	require.NoError(t, td.dirs.Index(context.Background(), dir, false, repl.NopProgressWriter(), prepare))
	assert.Equal(t, 1, prepared)
	assert.Positive(t, embed.count())
	hits, st = td.search(t, dir, "quokka02")
	require.NotEmpty(t, hits)
	assert.Equal(t, "f02.go", hits[0].Path)
	assert.True(t, meaningOf(hits))
	assert.Zero(t, st)
	assert.False(t, td.dirs.List()[0].State.Words)
}
