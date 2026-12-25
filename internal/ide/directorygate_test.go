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

package ide

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	handlerapi "github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	sdkiterator "github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/ide/idepkg/idepkgtest"
	"unstable.build/rune/internal/ide/semanticsetup"
	"unstable.build/rune/internal/llm/llamacpp"
	"unstable.build/rune/internal/llm/llmmemory"
	"unstable.build/rune/internal/llm/llmsearch"
)

// gatePrompt is a prompt the gate opened.
type gatePrompt struct {
	msg     string
	opts    []string
	handler handlerapi.PromptHandler
}

// installedServer is a llama-server that is installed.
type installedServer struct{}

func (installedServer) Installed(context.Context) (installed, outdated bool, _ error) {
	return true, false, nil
}

func (installedServer) Install(context.Context, repl.ProgressWriter) error { return nil }

// gateHarness is a directory gate whose console runs the index line it is
// given as `search directory index` would.
type gateHarness struct {
	gate    *directoryGate
	dirs    *llmsearch.Directories
	notify  *recordingNotifications
	prompts chan gatePrompt

	mu         sync.Mutex
	lines      []string
	consoleErr error
}

func newGateHarness(t *testing.T) *gateHarness {
	t.Helper()
	reg, err := llamacpp.NewRegistry(t.TempDir())
	require.NoError(t, err)
	search := llmsearch.New(llmsearch.DefaultConfig(), llmsearch.NewFakeEmbedderFactory(), reg, nopCloser{})
	t.Cleanup(func() { _ = search.Close() })
	dirs, err := search.OpenDirectories(llmsearch.DirectoriesConfig{
		Storage: storagestub.NewInMemoryService(),
		FS:      openDirectoryFS,
		Formats: []llmsearch.Format{
			llmsearch.CodeFormat(llmsearch.DefaultOptions()), llmsearch.ConversationFormat(), llmsearch.MemoriesFormat(),
		},
		Notify:   idepkgtest.NewNotifications(t),
		Schedule: func(f func()) bool { f(); return true },
	})
	require.NoError(t, err)
	gh := &gateHarness{
		dirs:    dirs,
		notify:  &recordingNotifications{inner: idepkgtest.NewNotifications(t)},
		prompts: make(chan gatePrompt, 8),
	}
	var builds sync.WaitGroup
	t.Cleanup(builds.Wait)
	gh.gate = &directoryGate{
		dirs: dirs,
		setup: func() semanticsetup.Setup {
			return semanticsetup.Setup{Server: installedServer{}, Search: search}
		},
		resolve: func(_ context.Context, req searchapi.SemanticRequest) (searchapi.SemanticRequest, error) {
			req.Model = search.ConfiguredModel()
			return req, nil
		},
		schedule: func(f func()) bool { go f(); return true },
		prompt: func(msg string, opts []string, _ []term.KeyComb, h handlerapi.PromptHandler) {
			gh.prompts <- gatePrompt{msg: msg, opts: opts, handler: h}
		},
		console: func(line string) error {
			gh.mu.Lock()
			gh.lines = append(gh.lines, line)
			err := gh.consoleErr
			gh.mu.Unlock()
			if err != nil {
				return err
			}
			path := line[strings.LastIndex(line, " ")+1:]
			fields := strings.Fields(line)
			dir := searchapi.Directory{Path: path, Format: fields[4]}
			builds.Go(func() {
				_ = dirs.Index(context.Background(), dir, strings.Contains(line, "--words"), repl.NopProgressWriter(),
					func(context.Context, repl.ProgressWriter) error { return nil })
			})
			return nil
		},
		notify: gh.notify,
	}
	return gh
}

func (gh *gateHarness) consoleLines() []string {
	gh.mu.Lock()
	defer gh.mu.Unlock()
	return append([]string(nil), gh.lines...)
}

// awaitPrompt waits for the gate's prompt.
func (gh *gateHarness) awaitPrompt(t *testing.T) gatePrompt {
	t.Helper()
	select {
	case p := <-gh.prompts:
		return p
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the gate never prompted")
	}
	return gatePrompt{}
}

// searchResult is what a search of the gate returned.
type searchResult struct {
	paths []string
	err   error
}

// search searches dir for query in the background.
func (gh *gateHarness) search(ctx context.Context, dir searchapi.Directory, query string) <-chan searchResult {
	out := make(chan searchResult, 1)
	go func() {
		it, _, err := gh.gate.SearchDirectory(ctx, dir, searchapi.SemanticRequest{Query: query})
		if err != nil {
			out <- searchResult{err: err}
			return
		}
		hits, err := sdkiterator.ToSlice(context.Background(), it)
		var paths []string
		for _, h := range hits {
			paths = append(paths, h.Path)
		}
		out <- searchResult{paths: paths, err: err}
	}()
	return out
}

func awaitResult(t *testing.T, ch <-chan searchResult) searchResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the search never returned")
	}
	return searchResult{}
}

// gateNotes writes two Go files to a new directory called notes.
func gateNotes(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	dir = filepath.Join(dir, "notes")
	for name, content := range map[string]string{
		"invoice.go": "package notes\n\n// InvoiceTotal sums the invoice lines and the sales tax.\nfunc InvoiceTotal() {}\n",
		"route.go":   "package notes\n\n// ShortestRoute walks the map between two cities.\nfunc ShortestRoute() {}\n",
	} {
		p := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	return dir
}

func TestDirectoryGateIndexesOnceTheUserAgrees(t *testing.T) {
	tests := []struct {
		name     string
		opt      string
		wantLine string
	}{
		{name: "by meaning", opt: dirMeaningOpt, wantLine: "search directory index --format code %s"},
		{name: "words only", opt: dirWordsOpt, wantLine: "search directory index --format code --words %s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gh := newGateHarness(t)
			dir := searchapi.Directory{Path: gateNotes(t)}
			res := gh.search(context.Background(), dir, "invoice")
			p := gh.awaitPrompt(t)
			assert.Equal(t, "Make **notes** searchable? Rune will index 2 files in `"+dir.Path+"`. By meaning "+
				"also needs downloading the **ggml-org/embeddinggemma-2-GGUF:Q8_0** model from Hugging Face; "+
				"words only needs nothing more. Progress is shown in the console.", p.msg)
			assert.Equal(t, []string{dirMeaningOpt, dirWordsOpt, dirNotNowOpt, dirNeverOpt}, p.opts)

			p.handler.OnSelect(0, tt.opt)
			require.NoError(t, p.handler.OnClose(), "a dismissal after a choice changes nothing")
			r := awaitResult(t, res)
			require.NoError(t, r.err)
			assert.Equal(t, []string{"invoice.go"}, r.paths)
			assert.Equal(t, []string{fmt.Sprintf(tt.wantLine, dir.Path)}, gh.consoleLines())

			r = awaitResult(t, gh.search(context.Background(), dir, "route"))
			require.NoError(t, r.err)
			assert.Equal(t, []string{"route.go"}, r.paths, "an indexed directory is searched at once")
			assert.Empty(t, gh.prompts)
		})
	}
}

// gateMemories writes a memory module with one memory, whose content
// mentions ninety columns.
func gateMemories(t *testing.T) searchapi.Directory {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "commit_style.go"), []byte(`package main

type CommitStyle struct{}

func (CommitStyle) ID() string      { return "commit-style" }
func (CommitStyle) Content() string { return "Bodies wrap at ninety columns." }

func init() { Register(CommitStyle{}) }
`), 0o644))
	return searchapi.Directory{Path: dir, Format: llmmemory.SearchFormat}
}

func TestDirectoryGateSearchesMemoriesWithoutAsking(t *testing.T) {
	gh := newGateHarness(t)
	dir := gateMemories(t)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		r := awaitResult(t, gh.search(context.Background(), dir, "ninety columns"))
		require.NoError(c, r.err)
		assert.Equal(c, []string{"commit_style.go"}, r.paths)
	}, 10*time.Second, 10*time.Millisecond, "memories are indexed in the background")
	assert.Empty(t, gh.prompts)
	assert.Empty(t, gh.consoleLines())
}

func TestDirectoryGateSearchesMemoriesWhileTheyAreIndexed(t *testing.T) {
	gh := newGateHarness(t)
	dir := gateMemories(t)
	prepared, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	indexed := make(chan error, 1)
	go func() {
		indexed <- gh.dirs.Index(context.Background(), dir, false, repl.NopProgressWriter(),
			func(context.Context, repl.ProgressWriter) error {
				close(prepared)
				<-release
				return nil
			})
	}()
	<-prepared

	r := awaitResult(t, gh.search(context.Background(), dir, "ninety columns"))
	require.NoError(t, r.err, "a search does not wait for a build")

	releaseOnce.Do(func() { close(release) })
	require.NoError(t, <-indexed)
	r = awaitResult(t, gh.search(context.Background(), dir, "ninety columns"))
	require.NoError(t, r.err)
	assert.Equal(t, []string{"commit_style.go"}, r.paths)
	assert.Empty(t, gh.prompts)
}

func TestDirectoryGateDeclined(t *testing.T) {
	tests := []struct {
		name    string
		answer  func(p gatePrompt)
		forever bool
	}{
		{name: "not now", answer: func(p gatePrompt) { p.handler.OnSelect(2, dirNotNowOpt) }},
		{name: "esc", answer: func(p gatePrompt) { _ = p.handler.OnClose() }},
		{name: "never", answer: func(p gatePrompt) { p.handler.OnSelect(3, dirNeverOpt) }, forever: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gh := newGateHarness(t)
			dir := searchapi.Directory{Path: gateNotes(t)}
			res := gh.search(context.Background(), dir, "invoice")
			tt.answer(gh.awaitPrompt(t))
			assert.ErrorIs(t, awaitResult(t, res).err, searchapi.ErrNoIndex)
			st := gh.dirs.State(dir)
			assert.Equal(t, tt.forever, st.Declined)
			assert.Equal(t, !tt.forever, st.Postponed)

			assert.ErrorIs(t, awaitResult(t, gh.search(context.Background(), dir, "invoice")).err, searchapi.ErrNoIndex)
			assert.Empty(t, gh.prompts, "the user is not asked again")
			assert.Empty(t, gh.consoleLines())
		})
	}
}

func TestDirectoryGateAsksOnceForConcurrentSearches(t *testing.T) {
	gh := newGateHarness(t)
	dir := searchapi.Directory{Path: gateNotes(t)}
	var results []<-chan searchResult
	for range 5 {
		results = append(results, gh.search(context.Background(), dir, "invoice"))
	}
	gh.awaitPrompt(t).handler.OnSelect(0, dirMeaningOpt)
	for _, res := range results {
		r := awaitResult(t, res)
		require.NoError(t, r.err)
		assert.Equal(t, []string{"invoice.go"}, r.paths)
	}
	assert.Empty(t, gh.prompts)
	assert.Len(t, gh.consoleLines(), 1)
}

func TestDirectoryGateConsoleFailure(t *testing.T) {
	gh := newGateHarness(t)
	gh.notify.inner.(*idepkgtest.Notifications).ExpectErrorNotification = true
	gh.consoleErr = errors.New("console was closed before the command could run")
	dir := searchapi.Directory{Path: gateNotes(t)}
	res := gh.search(context.Background(), dir, "invoice")
	gh.awaitPrompt(t).handler.OnSelect(0, dirMeaningOpt)
	assert.ErrorIs(t, awaitResult(t, res).err, searchapi.ErrNoIndex)
	assert.Equal(t, llmsearch.DirectoryState{Postponed: true}, gh.dirs.State(dir))
	require.Eventually(t, func() bool {
		for _, n := range gh.notify.snapshot() {
			if n.level == browserapi.LevelError && strings.Contains(n.msg, "console was closed") {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
}

func TestDirectoryGateCancelledSearch(t *testing.T) {
	gh := newGateHarness(t)
	dir := searchapi.Directory{Path: gateNotes(t)}
	ctx, cancel := context.WithCancel(context.Background())
	res := gh.search(ctx, dir, "invoice")
	p := gh.awaitPrompt(t)
	cancel()
	assert.ErrorIs(t, awaitResult(t, res).err, context.Canceled)
	assert.True(t, gh.dirs.State(dir).Building, "the request outlives the search")

	p.handler.OnSelect(0, dirMeaningOpt)
	r := awaitResult(t, gh.search(context.Background(), dir, "invoice"))
	require.NoError(t, r.err)
	assert.Equal(t, []string{"invoice.go"}, r.paths)
}

func TestDirectoryGateUnsupported(t *testing.T) {
	gh := newGateHarness(t)
	notes := gateNotes(t)
	for _, dir := range []searchapi.Directory{
		{Path: "notes"},
		{Path: filepath.Join(notes, "gone")},
		{Path: filepath.Join(notes, "invoice.go")},
		{Path: notes, Format: "pdf"},
	} {
		_, _, err := gh.gate.SearchDirectory(context.Background(), dir, searchapi.SemanticRequest{Query: "x"})
		assert.ErrorIs(t, err, searchapi.ErrUnsupported, "%+v", dir)
	}
	assert.Empty(t, gh.prompts)
}
