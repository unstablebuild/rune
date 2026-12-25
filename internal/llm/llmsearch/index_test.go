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
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"unstable.build/rune/internal/llm/llamacpp"
	"unstable.build/rune/internal/workspace"
)

func (ti *testIndex) event(t *testing.T, typ textapi.EventType, rel string) bool {
	t.Helper()
	uri, err := ti.fs.URI(rel)
	require.NoError(t, err)
	return ti.idx.Handle(context.Background(), textapi.Event{Type: typ, URI: uri})
}

func embedWith(e Embedder) EmbedderFactory { return func(llmapi.ModelEntry) Embedder { return e } }

func meaningOf(hits []searchapi.SemanticResult) bool {
	for _, h := range hits {
		if h.Z != 0 {
			return true
		}
	}
	return false
}

func TestIndexScansTheWorkspace(t *testing.T) {
	ti := openTestIndex(t, true, DefaultOptions())
	st := ti.idx.Status()
	assert.True(t, st.Loaded)
	assert.True(t, st.Scanned)
	assert.Equal(t, map[string]int{stateDone: len(fixtureCode) - 1, stateSkipped: 1}, st.Files)
	assert.Positive(t, st.Vectors)
	assert.Greater(t, st.Segments, len(fixtureCode))
	assert.Equal(t, "fake@0000000 fake fp32", st.VectorSource)
	assert.Equal(t, "fake@0000000 fake fp32 | code1 lines1800", st.Fingerprint)
	assert.Empty(t, st.Stalled)
	assert.Equal(t, 1, st.Skipped[skipSecret])
	assert.Equal(t, 2, st.SkippedFolders[skipVendoredFolder])

	notified, updates := ti.notify.snapshot()
	assert.Equal(t, []string{"Indexing the workspace for semantic search"}, notified)
	require.NotEmpty(t, updates)
	assert.Equal(t, "Indexed 13 files for semantic search 13/13", updates[len(updates)-1])
}

func TestIndexServesFromStorageAfterReopen(t *testing.T) {
	embed := newCountingEmbedder()
	ti := openTestIndexWith(t, newRegistry(t, true), embedWith(embed), DefaultOptions())
	before, embedded := ti.idx.Status(), embed.count()
	notified, _ := ti.notify.snapshot()
	require.NoError(t, ti.idx.Close())

	ti.open(t, DefaultOptions())
	assert.Equal(t, embedded, embed.count(), "nothing is embedded again")
	again, _ := ti.notify.snapshot()
	assert.Equal(t, notified, again, "an index that is up to date posts no progress")
	after := ti.idx.Status()
	assert.Equal(t, before.Files, after.Files)
	assert.Equal(t, before.Vectors, after.Vectors)
	hits := ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "great circle radius earth", Meaning: true})
	require.NotEmpty(t, hits)
	assert.Equal(t, "geo/distance.py", hits[0].Path)
	assert.GreaterOrEqual(t, hits[0].Z, zGate)
}

func TestIndexProgressNotification(t *testing.T) {
	tests := []struct {
		name         string
		files        map[string]string
		wantNotified []string
		wantUpdates  []string
	}{
		{name: "empty workspace", files: nil},
		{
			name:         "one file",
			files:        map[string]string{"main.go": "package main\n\nfunc main() {}\n"},
			wantNotified: []string{"Indexing the workspace for semantic search"},
			wantUpdates:  []string{"Indexed 1 file for semantic search 1/1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tt.files {
				writeFile(t, dir, name, content)
			}
			root, err := workspaceapi.CurrentUserHostURI(dir)
			require.NoError(t, err)
			fsys, err := workspace.NewFileScheme(context.Background(), config.NopConfig(), root)
			require.NoError(t, err)
			t.Cleanup(func() { _ = fsys.Close() })
			ti := &testIndex{
				dir: dir, root: root, fs: fsys, db: storagestub.NewInMemoryService(),
				notify: &recordingNotifications{}, svc: newService(t, newRegistry(t, true), NewFakeEmbedderFactory()),
			}
			ti.open(t, DefaultOptions())

			notified, updates := ti.notify.snapshot()
			assert.Equal(t, tt.wantNotified, notified)
			assert.Equal(t, tt.wantUpdates, updates)
			assert.True(t, ti.idx.Status().Scanned)
		})
	}
}

func TestIndexHandleReindexesOneFile(t *testing.T) {
	embed := newCountingEmbedder()
	ti := openTestIndexWith(t, newRegistry(t, true), embedWith(embed), DefaultOptions())
	before := embed.count()
	req := searchapi.SemanticRequest{Query: "zanzibar"}
	require.Empty(t, ti.search(t, localModel(testModel), req))

	writeFile(t, ti.dir, "geo/distance.py", "def zanzibar():\n    return 'spice'\n")
	writeFile(t, ti.dir, "data.csv", "zanzibar,1\n")
	assert.False(t, ti.event(t, textapi.EventTypeFlush, "data.csv"))
	assert.False(t, ti.event(t, textapi.EventTypeEdit, "geo/distance.py"))
	ti.idx.mu.Lock()
	assert.Empty(t, ti.idx.dirty, "data and buffer edits are not indexed")
	ti.idx.mu.Unlock()

	assert.False(t, ti.event(t, textapi.EventTypeFlush, "geo/distance.py"))
	ti.wait(t)
	assert.Equal(t, before+1, embed.count(), "only the saved file is embedded again")
	assert.Equal(t, []string{"geo/distance.py"}, paths(ti.search(t, localModel(testModel), req)))
}

func TestIndexHandleFolders(t *testing.T) {
	ti := openTestIndex(t, true, DefaultOptions())
	require.NoError(t, os.RemoveAll(filepath.Join(ti.dir, "billing")))
	ti.event(t, textapi.EventTypeRemove, "billing")
	writeFile(t, ti.dir, "shipping/parcel.go", "package shipping\n\n// Parcel weighs a zanzibar parcel.\n")
	ti.event(t, textapi.EventTypeCreate, "shipping")
	ti.wait(t)

	assert.Equal(t, map[string]int{stateDone: len(fixtureCode) - 2, stateSkipped: 1}, ti.idx.Status().Files)
	assert.Empty(t, ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "INV7Q3X42"}))
	assert.Equal(t, []string{"shipping/parcel.go"},
		paths(ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "zanzibar"})))
}

func TestIndexHandleRename(t *testing.T) {
	embed := newCountingEmbedder()
	ti := openTestIndexWith(t, newRegistry(t, true), embedWith(embed), DefaultOptions())
	before := embed.count()
	require.NoError(t, os.Rename(filepath.Join(ti.dir, "billing/tax.py"), filepath.Join(ti.dir, "billing/rates.py")))
	ti.event(t, textapi.EventTypeRename, "billing/tax.py")
	ti.event(t, textapi.EventTypeCreate, "billing/rates.py")
	ti.wait(t)

	assert.Equal(t, before, embed.count(), "a rename embeds nothing")
	got := paths(ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "sales tax rate"}))
	assert.Contains(t, got, "billing/rates.py")
	assert.NotContains(t, got, "billing/tax.py")
}

func TestIndexIgnoresEventsOutsideTheWorkspace(t *testing.T) {
	ti := openTestIndex(t, false, DefaultOptions())
	other, _, _ := newWorkspace(t)
	uri, err := ti.fs.URI(filepath.Join(other, "geo/distance.py"))
	require.NoError(t, err)
	ti.idx.Handle(context.Background(), textapi.Event{Type: textapi.EventTypeFlush, URI: uri})
	ti.idx.Handle(context.Background(), textapi.Event{Type: textapi.EventTypeFlush, URI: ti.root})
	ti.idx.mu.Lock()
	defer ti.idx.mu.Unlock()
	assert.Empty(t, ti.idx.dirty)
}

func TestIndexKeywordOnlyUntilTheModelIsDownloaded(t *testing.T) {
	ti := openTestIndex(t, false, DefaultOptions())
	st := ti.idx.Status()
	assert.Equal(t, map[string]int{stateDone: len(fixtureCode) - 1, stateSkipped: 1}, st.Files)
	assert.Zero(t, st.Vectors)
	assert.Empty(t, st.VectorSource)

	req := searchapi.SemanticRequest{Query: "great circle radius earth", Meaning: true}
	for range 2 {
		hits, st := ti.searchStatus(t, localModel(testModel), req)
		require.NotEmpty(t, hits, "keyword search works without the model")
		assert.False(t, meaningOf(hits))
		assert.True(t, st.WordsOnly)
		assert.False(t, st.Indexing)
		assert.Equal(t, "matched by words only: the embedding model is not downloaded: "+
			"run `models local download ggml-org/embeddinggemma-2-GGUF:Q8_0`", st.Message)
	}
	notified, _ := ti.notify.snapshot()
	assert.Equal(t, 1, strings.Count(strings.Join(notified, "\n"),
		"models local download ggml-org/embeddinggemma-2-GGUF:Q8_0"), "%q", notified)
	assert.Equal(t, encoderNotDownloaded, ti.idx.Status().Encoder)

	seedModel(t, ti.reg, testModel)
	entry, err := ti.svc.EmbeddingModel(context.Background())
	require.NoError(t, err)
	hits, sst := ti.searchStatus(t, entry, req)
	assert.False(t, meaningOf(hits), "the index has no vectors yet")
	assert.True(t, sst.WordsOnly)
	assert.Contains(t, sst.Message, "matched by words only: the search index has no vectors yet")
	ti.wait(t)
	st = ti.idx.Status()
	assert.Equal(t, "fake@0000000 fake fp32", st.VectorSource, "the search woke the indexer for the model")
	assert.Positive(t, st.Vectors)
	hits, sst = ti.searchStatus(t, entry, req)
	require.NotEmpty(t, hits)
	assert.GreaterOrEqual(t, hits[0].Z, zGate)
	assert.Zero(t, sst, "a finished index answers by meaning")
	assert.Equal(t, encoderReady, ti.idx.Status().Encoder)
}

// otherEmbedder makes vectors no index here was built with.
type otherEmbedder struct{ fakeEmbedder }

func (otherEmbedder) Info() EmbedderInfo {
	return EmbedderInfo{Model: "other", Revision: "1234567", Runtime: "fake", Dtype: "fp32", Dim: dims}
}

func TestIndexKeywordOnlyWithAnotherModel(t *testing.T) {
	const otherModel = "huggingface.co/x/other-GGUF:Q4_0"
	reg := newRegistry(t, true)
	seedModel(t, reg, otherModel)
	ti := openTestIndexWith(t, reg, func(entry llmapi.ModelEntry) Embedder {
		if entry.Name == otherModel {
			return otherEmbedder{}
		}
		return fakeEmbedder{}
	}, DefaultOptions())

	hits, st := ti.searchStatus(t, localModel(otherModel), searchapi.SemanticRequest{Query: "great circle radius earth", Meaning: true})
	require.NotEmpty(t, hits)
	assert.False(t, meaningOf(hits), "vectors of different models never meet")
	assert.Equal(t, searchapi.SemanticStatus{
		WordsOnly: true,
		Message:   "matched by words only: the search index was built with fake@0000000 fake fp32, not other@1234567 fake fp32",
	}, st)
	notified, _ := ti.notify.snapshot()
	assert.Contains(t, notified,
		"Meaning search is off: the search index was built with fake@0000000 fake fp32, not other@1234567 fake fp32")
	ti.wait(t)
	assert.Equal(t, "fake@0000000 fake fp32", ti.idx.Status().VectorSource, "the index keeps its model")
}

func TestIndexStallsWhenTheModelGoes(t *testing.T) {
	ti := openTestIndex(t, true, DefaultOptions())
	ref, err := llamacpp.ParseReference(testModel)
	require.NoError(t, err)
	require.NoError(t, ti.reg.Delete(context.Background(), ref))

	writeFile(t, ti.dir, "geo/distance.py", "def zanzibar():\n    return 'spice'\n")
	ti.event(t, textapi.EventTypeFlush, "geo/distance.py")
	ti.wait(t)
	st := ti.idx.Status()
	assert.Contains(t, st.Stalled, "not downloaded")
	assert.Equal(t, 1, st.Files[statePending], "files wait for the model; vectors are not mixed")
	assert.Equal(t, "fake@0000000 fake fp32", st.VectorSource)
	_, sst := ti.searchStatus(t, localModel(testModel), searchapi.SemanticRequest{Query: "zanzibar"})
	assert.True(t, sst.Indexing)
	assert.False(t, sst.WordsOnly, "a search by words is not asked to rank by meaning")
	assert.Equal(t, "indexing stalled: "+st.Stalled, sst.Message)

	seedModel(t, ti.reg, testModel)
	ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "zanzibar", Meaning: true})
	ti.wait(t)
	st = ti.idx.Status()
	assert.Empty(t, st.Stalled)
	assert.Zero(t, st.Files[statePending])
}

func TestIndexStallFinishesTheProgressNotification(t *testing.T) {
	embed := newCountingEmbedder()
	embed.err = errors.New("llama-server exited")
	ti := openTestIndexWith(t, newRegistry(t, true), embedWith(embed), DefaultOptions())
	assert.Contains(t, ti.idx.Status().Stalled, "llama-server exited")
	assert.Contains(t, ti.idx.Status().Unavailable(), "llama-server exited")

	notified, updates := ti.notify.snapshot()
	assert.Equal(t, []string{"Indexing the workspace for semantic search"}, notified)
	require.NotEmpty(t, updates)
	last := updates[len(updates)-1]
	assert.Contains(t, last, "Indexing for semantic search stopped: llmsearch: embedder: llama-server exited")
	assert.True(t, strings.HasSuffix(last, " 1/1"), "the notification is finished: %q", last)
}

func TestStatusUnavailable(t *testing.T) {
	tests := []struct {
		name string
		st   Status
		want string
	}{
		{"ready", Status{Encoder: encoderReady}, ""},
		{"not searched yet", Status{}, ""},
		{"not downloaded", Status{Encoder: encoderNotDownloaded}, ""},
		{"query not encoded", Status{Encoder: encoderUnavailable + ": server exited"}, "server exited"},
		{"stalled", Status{Stalled: "embedder: boom", Encoder: encoderReady}, "embedder: boom"},
		{"stalled before the query failed", Status{Stalled: "embedder: boom", Encoder: encoderUnavailable + ": server exited"}, "server exited"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.st.Unavailable())
		})
	}
}

func TestStatusSemantic(t *testing.T) {
	scanned := Status{Loaded: true, Scanned: true, Files: map[string]int{stateDone: 3}}
	tests := []struct {
		name      string
		st        Status
		wordsOnly string
		want      searchapi.SemanticStatus
	}{
		{"finished", scanned, "", searchapi.SemanticStatus{}},
		{
			"first scan running",
			Status{Loaded: true, Files: map[string]int{}},
			"",
			searchapi.SemanticStatus{Indexing: true, Message: "still indexing"},
		},
		{
			"one file pending",
			Status{Loaded: true, Scanned: true, Files: map[string]int{statePending: 1}},
			"",
			searchapi.SemanticStatus{Indexing: true, Message: "1 file left to index"},
		},
		{
			"files pending before the first scan ends",
			Status{Loaded: true, Files: map[string]int{statePending: 1204}},
			"",
			searchapi.SemanticStatus{Indexing: true, Message: "1204 files left to index"},
		},
		{
			"stalled",
			Status{Loaded: true, Scanned: true, Files: map[string]int{statePending: 2}, Stalled: "embedder: boom"},
			"",
			searchapi.SemanticStatus{Indexing: true, Message: "indexing stalled: embedder: boom"},
		},
		{
			"words only",
			scanned,
			"the query could not be encoded: server exited",
			searchapi.SemanticStatus{WordsOnly: true, Message: "matched by words only: the query could not be encoded: server exited"},
		},
		{
			"indexing and words only",
			Status{Loaded: true, Scanned: true, Files: map[string]int{statePending: 7}},
			"the search index has no vectors yet",
			searchapi.SemanticStatus{
				Indexing: true, WordsOnly: true,
				Message: "7 files left to index · matched by words only: the search index has no vectors yet",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.st.semantic(tt.wordsOnly, CodeFormat(DefaultOptions())))
		})
	}
}

func TestIndexRescanAdoptsTheModel(t *testing.T) {
	const changed = "The embedding model changed: rebuilding the search index"
	embed := newCountingEmbedder()
	reg := newRegistry(t, false)
	ti := openTestIndexWith(t, reg, embedWith(embed), DefaultOptions())
	require.Empty(t, ti.idx.Status().VectorSource)

	seedModel(t, reg, testModel)
	ti.idx.Rescan()
	ti.wait(t)
	st := ti.idx.Status()
	assert.Equal(t, "fake@0000000 fake fp32", st.VectorSource)
	assert.Positive(t, st.Vectors)
	notified, _ := ti.notify.snapshot()
	assert.NotContains(t, notified, changed, "a first model is no change")

	embed.info = &EmbedderInfo{Model: "other", Revision: "1234567", Runtime: "fake", Dtype: "fp32", Dim: dims}
	ti.idx.Rescan()
	ti.wait(t)
	assert.Equal(t, "other@1234567 fake fp32", ti.idx.Status().VectorSource)
	notified, _ = ti.notify.snapshot()
	assert.Contains(t, notified, changed)
}

func TestIndexReindex(t *testing.T) {
	embed := newCountingEmbedder()
	ti := openTestIndexWith(t, newRegistry(t, true), embedWith(embed), DefaultOptions())
	before, embedded := ti.idx.Status(), embed.count()
	require.NoError(t, ti.idx.Reindex())
	ti.wait(t)
	assert.Equal(t, 2*embedded, embed.count(), "everything is embedded again")
	after := ti.idx.Status()
	assert.Equal(t, before.Files, after.Files)
	assert.Equal(t, before.Vectors, after.Vectors)
}

func TestIndexReleasesVectorsWhenIdle(t *testing.T) {
	opts := DefaultOptions()
	opts.IdleTimeout = 20 * time.Millisecond
	ti := openTestIndex(t, true, opts)
	hits := ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "great circle radius earth", Meaning: true})
	require.NotEmpty(t, hits)
	assert.Eventually(t, func() bool {
		ti.idx.cat.mu.Lock()
		defer ti.idx.cat.mu.Unlock()
		return ti.idx.cat.vec == nil
	}, waitTimeout, 5*time.Millisecond)

	hits = ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "great circle radius earth", Meaning: true})
	require.NotEmpty(t, hits)
	assert.GreaterOrEqual(t, hits[0].Z, zGate, "the next meaning search loads them again")
}

func TestIndexDropsHitsOfMissingFiles(t *testing.T) {
	ti := openTestIndex(t, true, DefaultOptions())
	require.NoError(t, os.Remove(filepath.Join(ti.dir, "billing/invoice.py")))
	assert.Empty(t, ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "INV7Q3X42"}))
}

func TestIndexSearchWithinRoots(t *testing.T) {
	ti := openTestIndex(t, true, DefaultOptions())
	hits := ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "palindrome", Roots: []string{"./dup/"}})
	assert.Equal(t, []string{"dup/a.go", "dup/b.go"}, paths(hits))
	hits = ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "palindrome", Roots: []string{"retry"}})
	assert.Empty(t, hits)
	hits = ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "palindrome", Roots: []string{"."}, Limit: 1})
	assert.Len(t, hits, 1)
}

func TestIndexWaitAfterClose(t *testing.T) {
	ti := openTestIndex(t, false, DefaultOptions())
	require.NoError(t, ti.idx.Close())
	assert.ErrorIs(t, ti.idx.Wait(context.Background()), errClosed)
	assert.False(t, ti.event(t, textapi.EventTypeFlush, "geo/distance.py"))
}

func TestIndexDelay(t *testing.T) {
	tests := []struct {
		name  string
		delay time.Duration
		// act runs once the index was opened.
		act        func(t *testing.T, ctx context.Context, ti *testIndex)
		wantLoaded bool
	}{
		{
			name:  "the index waits its delay before it reads the storage",
			delay: time.Hour,
		},
		{
			name:       "the index reads the storage and scans once its delay passed",
			delay:      50 * time.Millisecond,
			act:        func(t *testing.T, _ context.Context, ti *testIndex) { ti.wait(t) },
			wantLoaded: true,
		},
		{
			name:  "a search does not wait for the delay",
			delay: time.Hour,
			act: func(t *testing.T, ctx context.Context, ti *testIndex) {
				_, _, err := ti.idx.search(ctx, searchapi.SemanticRequest{Query: "palindrome"})
				require.NoError(t, err)
			},
			wantLoaded: true,
		},
		{
			name:  "a reindex does not wait for the delay",
			delay: time.Hour,
			act: func(t *testing.T, _ context.Context, ti *testIndex) {
				require.NoError(t, ti.idx.Reindex())
			},
			wantLoaded: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
			defer cancel()
			ti := newTestIndex(t, newRegistry(t, true), NewFakeEmbedderFactory())
			ti.delay = tt.delay
			ti.start(t, DefaultOptions())
			if tt.act != nil {
				tt.act(t, ctx, ti)
			}
			if !tt.wantLoaded {
				assert.Never(t, func() bool { return ti.idx.Status().Loaded }, 100*time.Millisecond,
					5*time.Millisecond, "the index read the storage before its delay")
				return
			}
			ti.wait(t)
			st := ti.idx.Status()
			assert.True(t, st.Loaded)
			assert.True(t, st.Scanned)
			assert.Positive(t, st.Files[stateDone])
		})
	}
}

// blockingEmbedder holds every EmbedTexts until its context ends.
type blockingEmbedder struct {
	fakeEmbedder
	entered chan struct{}
	once    sync.Once
}

func (e *blockingEmbedder) EmbedTexts(ctx context.Context, _ []string) ([][]float32, error) {
	e.once.Do(func() { close(e.entered) })
	<-ctx.Done()
	return nil, ctx.Err()
}

// undroppable is storage that cannot be dropped, though its partitions
// can.
type undroppable struct{ storageapi.Service }

func countDocs(t *testing.T, db storageapi.Service, part string) int {
	t.Helper()
	p, err := db.Partition(part)
	require.NoError(t, err)
	n := 0
	require.NoError(t, list(context.Background(), p, func(struct{ ID uint32 }) error {
		n++
		return nil
	}))
	return n
}

func TestIndexRemove(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		// blocking holds the scan, which Remove stops.
		blocking    bool
		undroppable bool
		// concurrent is how many Remove calls race, of which one
		// removes the index and the rest fail; 0 is one call.
		concurrent int
		// before runs on the open index, before Remove.
		before          func(t *testing.T, ti *testIndex)
		wantErr         error
		wantErrContains string
		// wantMeta and wantFiles are set when the index's marker and file
		// records are left.
		wantMeta, wantFiles bool
	}{
		{
			name: "deletes what the index persisted",
		},
		{
			name:     "stops the scan under way",
			blocking: true,
		},
		{
			name:       "removes once when asked at once",
			concurrent: 4,
		},
		{
			name: "fails once closed",
			before: func(t *testing.T, ti *testIndex) {
				require.NoError(t, ti.idx.Close())
			},
			wantErr:   errClosed,
			wantMeta:  true,
			wantFiles: true,
		},
		{
			name: "fails once removed",
			before: func(t *testing.T, ti *testIndex) {
				require.NoError(t, ti.idx.Remove(ctx))
			},
			wantErr: errClosed,
		},
		{
			name:            "reports storage it cannot drop",
			undroppable:     true,
			wantErrContains: "does not support dropping",
			wantMeta:        true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ideStorage := storagestub.NewInMemoryService()
			t.Cleanup(func() { _ = ideStorage.Close() })
			workspaceDB := func(root workspaceapi.URI) storageapi.Service {
				return storageapi.WithPartition(storageapi.WithPartition(ideStorage, PartitionName), root.String())
			}
			dir, root, fsys := newWorkspace(t)
			reg := newRegistry(t, true)
			embed := EmbedderFactory(NewFakeEmbedderFactory())
			blocking := &blockingEmbedder{entered: make(chan struct{})}
			if tt.blocking {
				embed = embedWith(blocking)
			}
			ti := &testIndex{
				dir: dir, root: root, fs: fsys, db: workspaceDB(root),
				notify: &recordingNotifications{}, svc: newService(t, reg, embed), reg: reg,
			}
			if tt.undroppable {
				ti.db = undroppable{ti.db}
			}
			other, err := workspaceapi.ParseURI(root.String() + "-other")
			require.NoError(t, err)
			otherDB := workspaceDB(other)
			require.NoError(t, otherDB.Set(ctx, metaID, metaDoc{Version: schemaVersion}))

			ti.start(t, DefaultOptions())
			if tt.blocking {
				select {
				case <-blocking.entered:
				case <-time.After(waitTimeout):
					t.Fatal("the scan never embedded")
				}
			} else {
				ti.wait(t)
				require.NotZero(t, countDocs(t, ti.db, filesPartition))
			}
			if tt.before != nil {
				tt.before(t, ti)
			}

			switch {
			case tt.concurrent > 0:
				errs := make(chan error, tt.concurrent)
				for range tt.concurrent {
					go func() { errs <- ti.idx.Remove(ctx) }()
				}
				removed := 0
				for range tt.concurrent {
					if err := <-errs; err == nil {
						removed++
					} else {
						assert.ErrorIs(t, err, errClosed)
					}
				}
				assert.Equal(t, 1, removed)
			case tt.wantErrContains != "":
				assert.ErrorContains(t, ti.idx.Remove(ctx), tt.wantErrContains)
			default:
				assert.ErrorIs(t, ti.idx.Remove(ctx), tt.wantErr)
			}

			var m metaDoc
			assert.Equal(t, tt.wantMeta, ti.db.Get(ctx, metaID, &m) == nil, "the index's marker is left")
			assert.Equal(t, tt.wantFiles, countDocs(t, ti.db, filesPartition) > 0, "the file records are left")
			if !tt.wantFiles {
				for _, part := range []string{segmentsPartition, vectorsPartition} {
					assert.Zero(t, countDocs(t, ti.db, part), "%s is deleted", part)
				}
			}
			assert.NoError(t, otherDB.Get(ctx, metaID, &m), "the index of another workspace is kept")

			_, ok := ti.svc.Index(root)
			assert.False(t, ok, "the workspace has no index")
			_, _, err = ti.svc.Search(ctx, root, searchapi.SemanticRequest{Query: "radius", Model: localModel(testModel)})
			assert.ErrorIs(t, err, ErrNoIndex)
			assert.False(t, ti.event(t, textapi.EventTypeFlush, "geo/distance.py"))
			assert.ErrorIs(t, ti.idx.Reindex(), errClosed)
			assert.ErrorIs(t, ti.idx.Wait(ctx), errClosed)
			require.NoError(t, ti.idx.Close())
			if tt.wantErr != nil || tt.wantErrContains != "" {
				return
			}

			counting := newCountingEmbedder()
			ti.svc = newService(t, reg, embedWith(counting))
			ti.open(t, DefaultOptions())
			assert.Positive(t, counting.count(), "the workspace is embedded again")
			assert.Equal(t, map[string]int{stateDone: len(fixtureCode) - 1, stateSkipped: 1}, ti.idx.Status().Files,
				"opened again, the index is built from scratch")
		})
	}
}

// recordingProgress records the progress reports of a build, and calls
// onProgress with each.
type recordingProgress struct {
	mu         sync.Mutex
	reports    []string
	onProgress func(done int64)
}

func (p *recordingProgress) Progress(done, total int64, units string) {
	p.mu.Lock()
	p.reports = append(p.reports, fmt.Sprintf("%d/%d %s", done, total, units))
	p.mu.Unlock()
	if p.onProgress != nil {
		p.onProgress(done)
	}
}

func (p *recordingProgress) snapshot() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.reports)
}

// manyFiles writes n Go files to a new directory, file i mentioning the
// word quokka<i>.
func manyFiles(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	for i := range n {
		writeFile(t, dir, fmt.Sprintf("f%02d.go", i), fmt.Sprintf("package p\n\n// Quokka%02d hops.\nfunc F%02d() {}\n", i, i))
	}
	return dir
}

func TestIndexManualLeavesBigBacklogsToBuild(t *testing.T) {
	embed := newCountingEmbedder()
	n := manualBackgroundLimit + 8
	ti := openDirIndex(t, manyFiles(t, n), newRegistry(t, true), embedWith(embed), IndexConfig{Manual: true})
	st := ti.idx.Status()
	assert.Equal(t, map[string]int{statePending: n}, st.Files)
	assert.Zero(t, embed.count(), "the background embeds nothing")
	assert.Equal(t, "40 files are too many to index in the background", st.Waiting)
	assert.False(t, st.Rebuild)
	_, sst := ti.searchStatus(t, localModel(testModel), searchapi.SemanticRequest{Query: "quokka03"})
	assert.Equal(t, "waiting for a build: "+st.Waiting, sst.Message)
	assert.False(t, ti.idx.LastScan().IsZero())
	notified, _ := ti.notify.snapshot()
	assert.Empty(t, notified, "a build in the background posts no progress")

	pw := &recordingProgress{}
	require.NoError(t, ti.idx.Build(context.Background(), pw))
	st = ti.idx.Status()
	assert.Equal(t, map[string]int{stateDone: n}, st.Files)
	assert.Empty(t, st.Waiting)
	assert.Positive(t, st.Vectors)
	reports := pw.snapshot()
	require.Len(t, reports, n+1)
	assert.Equal(t, "0/40 files", reports[0])
	assert.Equal(t, "40/40 files", reports[n])

	before := embed.count()
	writeFile(t, ti.dir, "g.go", "package p\n\n// Wombat burrows.\n")
	ti.idx.Rescan()
	ti.wait(t)
	assert.Equal(t, before+1, embed.count(), "a few documents are embedded in the background")
	assert.Equal(t, []string{"g.go"}, paths(ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "wombat"})))
}

func TestIndexBuildCancelledKeepsWhatItIndexed(t *testing.T) {
	n := flushFiles + 8
	ti := openDirIndex(t, manyFiles(t, n), newRegistry(t, true), NewFakeEmbedderFactory(), IndexConfig{Manual: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pw := &recordingProgress{onProgress: func(done int64) {
		if done > 0 {
			cancel()
		}
	}}
	require.ErrorIs(t, ti.idx.Build(ctx, pw), context.Canceled)
	st := ti.idx.Status()
	assert.Positive(t, st.Files[stateDone])
	assert.Positive(t, st.Files[statePending])
	assert.Equal(t, n, st.Files[stateDone]+st.Files[statePending])
	hits := ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "hops", Meaning: true, Limit: 100})
	assert.Len(t, hits, st.Files[stateDone], "the partial index answers")
}

func TestIndexManualKeepsItsModelInTheBackground(t *testing.T) {
	embed := newCountingEmbedder()
	ti := openDirIndex(t, manyFiles(t, 3), newRegistry(t, true), embedWith(embed), IndexConfig{Manual: true})
	require.Equal(t, "fake@0000000 fake fp32", ti.idx.Status().VectorSource, "a new index adopts the model")

	embed.info = &EmbedderInfo{Model: "other", Revision: "1234567", Runtime: "fake", Dtype: "fp32", Dim: dims}
	before := embed.count()
	writeFile(t, ti.dir, "g.go", "package p\n\n// Wombat burrows.\n")
	ti.idx.Rescan()
	ti.wait(t)
	st := ti.idx.Status()
	assert.Equal(t, "fake@0000000 fake fp32", st.VectorSource)
	assert.Equal(t, "the index was built with fake@0000000 fake fp32, not other@1234567 fake fp32", st.Waiting)
	assert.True(t, st.Rebuild)
	assert.Equal(t, before, embed.count(), "nothing is embedded with another model")
	assert.Equal(t, 1, st.Files[statePending])

	require.NoError(t, ti.idx.Build(context.Background(), repl.NopProgressWriter()))
	st = ti.idx.Status()
	assert.Equal(t, "other@1234567 fake fp32", st.VectorSource)
	assert.Empty(t, st.Waiting)
	assert.Equal(t, map[string]int{stateDone: 4}, st.Files)
}

func TestIndexSilent(t *testing.T) {
	tests := []struct {
		name       string
		downloaded bool
		embed      func() *countingEmbedder
		then       func(t *testing.T, ti *testIndex, embed *countingEmbedder)
	}{
		{
			name: "model missing",
			then: func(t *testing.T, ti *testIndex, _ *countingEmbedder) {
				_, st := ti.searchStatus(t, localModel(testModel), searchapi.SemanticRequest{Query: "hops", Meaning: true})
				assert.True(t, st.WordsOnly)
			},
		},
		{
			name:       "server failing",
			downloaded: true,
			embed: func() *countingEmbedder {
				e := newCountingEmbedder()
				e.err = errors.New("llama-server exited")
				return e
			},
			then: func(t *testing.T, ti *testIndex, _ *countingEmbedder) {
				assert.Contains(t, ti.idx.Status().Stalled, "llama-server exited")
			},
		},
		{
			name:       "model changed",
			downloaded: true,
			then: func(t *testing.T, ti *testIndex, embed *countingEmbedder) {
				embed.info = &EmbedderInfo{Model: "other", Revision: "1234567", Runtime: "fake", Dtype: "fp32", Dim: dims}
				ti.idx.Rescan()
				ti.wait(t)
				assert.Equal(t, "other@1234567 fake fp32", ti.idx.Status().VectorSource)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			embed := newCountingEmbedder()
			if tt.embed != nil {
				embed = tt.embed()
			}
			ti := openDirIndex(t, manyFiles(t, 3), newRegistry(t, tt.downloaded), embedWith(embed), IndexConfig{Silent: true})
			tt.then(t, ti, embed)
			ti.wait(t)
			notified, updates := ti.notify.snapshot()
			assert.Empty(t, notified)
			assert.Empty(t, updates)
		})
	}
}

func TestIndexEmbeddingServerNotifications(t *testing.T) {
	tests := []struct {
		name   string
		silent bool
	}{
		{name: "notifying index"},
		{name: "silent index", silent: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			embed := newCountingEmbedder()
			ti := openDirIndex(t, manyFiles(t, 3), newRegistry(t, true), embedWith(embed), IndexConfig{Silent: tt.silent})
			calls, notifying := embed.notifications()
			require.Positive(t, calls)
			if tt.silent {
				assert.Zero(t, notifying, "a silent index's embedding server posts nothing")
			} else {
				assert.Equal(t, calls, notifying, "indexing in the background notifies")
			}

			hits := ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "quokka01", Meaning: true})
			require.True(t, meaningOf(hits))
			afterCalls, afterNotifying := embed.notifications()
			assert.Equal(t, calls+1, afterCalls, "the query is embedded")
			assert.Equal(t, notifying, afterNotifying,
				"a query's embedding server posts nothing: the search's status says why it failed")
		})
	}
}

func TestIndexWordsOnly(t *testing.T) {
	embed := newCountingEmbedder()
	ti := openDirIndex(t, manyFiles(t, 3), newRegistry(t, true), embedWith(embed), IndexConfig{WordsOnly: true})
	st := ti.idx.Status()
	assert.Equal(t, map[string]int{stateDone: 3}, st.Files)
	assert.Zero(t, st.Vectors)
	assert.Empty(t, st.Stalled)
	assert.Zero(t, embed.count())
	hits, sst := ti.searchStatus(t, localModel(testModel), searchapi.SemanticRequest{Query: "quokka01", Meaning: true})
	assert.Equal(t, []string{"f01.go"}, paths(hits))
	assert.Equal(t, searchapi.SemanticStatus{WordsOnly: true, Message: "searched by words only"}, sst)
	assert.Zero(t, embed.count(), "the query is not embedded")

	ti.reopen(t, IndexConfig{})
	st = ti.idx.Status()
	assert.Equal(t, map[string]int{stateDone: 3}, st.Files)
	assert.Positive(t, st.Vectors)
	notified, _ := ti.notify.snapshot()
	assert.NotContains(t, notified, "The embedding model changed: rebuilding the search index")
	hits = ti.search(t, localModel(testModel), searchapi.SemanticRequest{Query: "quokka01", Meaning: true})
	assert.True(t, meaningOf(hits))
}
