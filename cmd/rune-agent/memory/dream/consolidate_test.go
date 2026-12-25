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

package dream

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
)

// fakeMemorySearcher answers a search of the memory module with the hits
// listed for its query.
type fakeMemorySearcher struct {
	hits map[string][]searchapi.SemanticResult
	err  error

	mu      sync.Mutex
	queries []string
}

func (s *fakeMemorySearcher) SearchDirectory(
	_ context.Context, _ searchapi.Directory, req searchapi.SemanticRequest,
) (iterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error) {
	s.mu.Lock()
	s.queries = append(s.queries, req.Query)
	s.mu.Unlock()
	if s.err != nil {
		return nil, searchapi.SemanticStatus{}, s.err
	}
	return iterator.FromSlice(s.hits[req.Query]), searchapi.SemanticStatus{}, nil
}

func (s *fakeMemorySearcher) searches() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queries)
}

func (*fakeMemorySearcher) RegexpSearch(context.Context, searchapi.RegexpRequest) (
	iterator.Iterator[searchapi.RegexpResult], error) {
	return nil, searchapi.ErrUnsupported
}

func (*fakeMemorySearcher) SemanticSearch(context.Context, searchapi.SemanticRequest) (
	iterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error) {
	return nil, searchapi.SemanticStatus{}, searchapi.ErrUnsupported
}

func (*fakeMemorySearcher) RegexpSearchDirectory(context.Context, searchapi.Directory, searchapi.RegexpRequest) (
	iterator.Iterator[searchapi.RegexpResult], error) {
	return nil, searchapi.ErrUnsupported
}

func hit(file string, score float64) searchapi.SemanticResult {
	return searchapi.SemanticResult{Path: file, Score: score, Segment: "memory"}
}

func memoryFiles(ids ...string) []memoryFile {
	mems := make([]memoryFile, len(ids))
	for i, id := range ids {
		mems[i] = memoryFile{file: id + ".go"}
		mems[i].ID = id
		mems[i].Content = "content of " + id
	}
	return mems
}

func clusterIDs(clusters []cluster) [][]string {
	out := make([][]string, len(clusters))
	for i, c := range clusters {
		for _, m := range c {
			out[i] = append(out[i], m.ID)
		}
	}
	return out
}

func TestClusterMemories(t *testing.T) {
	tests := []struct {
		name string
		ids  []string
		hits map[string][]searchapi.SemanticResult
		want [][]string
	}{
		{
			name: "joins the memories scoring at least 0.6 of the memory's own score",
			ids:  []string{"a", "b", "c", "d"},
			hits: map[string][]searchapi.SemanticResult{
				"content of a": {hit("a.go", 1), hit("b.go", 0.7), hit("c.go", 0.5)},
				"content of c": {hit("c.go", 1), hit("d.go", 0.9)},
			},
			want: [][]string{{"a", "b"}, {"c", "d"}},
		},
		{
			name: "scores against the memory's own hit, not the best",
			ids:  []string{"a", "b"},
			hits: map[string][]searchapi.SemanticResult{
				"content of a": {hit("other.go", 3), hit("a.go", 1), hit("b.go", 0.6)},
			},
			want: [][]string{{"a", "b"}},
		},
		{
			name: "leaves out memories of other categories",
			ids:  []string{"a", "b"},
			hits: map[string][]searchapi.SemanticResult{
				"content of a": {hit("a.go", 1), hit("other.go", 0.9)},
				"content of b": {hit("b.go", 1), hit("other.go", 0.9)},
			},
			want: [][]string{},
		},
		{
			name: "joins clusters that share a memory, largest first",
			ids:  []string{"a", "b", "c", "x", "y"},
			hits: map[string][]searchapi.SemanticResult{
				"content of a": {hit("a.go", 1), hit("b.go", 0.8)},
				"content of c": {hit("c.go", 1), hit("b.go", 0.8)},
				"content of x": {hit("x.go", 1), hit("y.go", 0.8)},
			},
			want: [][]string{{"a", "b", "c"}, {"x", "y"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clusters, err := clusterMemories(context.Background(), &fakeMemorySearcher{hits: tt.hits},
				"/memory", memoryFiles(tt.ids...))
			require.NoError(t, err)
			got := clusterIDs(clusters)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMemoryCategories(t *testing.T) {
	deps := validDeps(t, t.TempDir())
	dir := deps.DataPath
	writeMemory(t, dir, "BugA", "bug-a", "a", "func (BugA) bugFix() {}")
	writeMemory(t, dir, "BugB", "bug-b", "b", "func (BugB) bugFix() {}", "func (BugB) goIdiom() {}")
	writeMemory(t, dir, "IdiomA", "idiom-a", "c", "func (IdiomA) goIdiom() {}")
	writeMemory(t, dir, "Loose", "loose", "d")
	writeMemory(t, dir, "Old", "old", "e", "func (Old) bugFix() {}")
	writeMemory(t, dir, "New", "new", "f", "func (New) goIdiom() {}",
		`func (New) Supersedes() []string { return []string{"old"} }`)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "engine.go"), []byte("package main\n\nfunc Register(any) {}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bug_a_test.go"), []byte("package main\n"), 0o644))

	cats, err := memoryCategories(deps)
	require.NoError(t, err)
	var got []string
	for _, c := range cats {
		var ids []string
		for _, m := range c.memories {
			ids = append(ids, m.ID)
		}
		got = append(got, c.name+": "+strings.Join(ids, " "))
	}
	assert.Equal(t, []string{"bug-fix: bug-a bug-b", "go-idiom: idiom-a new", "uncategorized: loose"}, got)
}

func TestBatchClusters(t *testing.T) {
	sizes := func(batches [][]cluster) [][]int {
		out := make([][]int, len(batches))
		for i, b := range batches {
			for _, c := range b {
				out[i] = append(out[i], len(c))
			}
		}
		return out
	}
	of := func(ns ...int) []cluster {
		var out []cluster
		for _, n := range ns {
			out = append(out, make(cluster, n))
		}
		return out
	}
	assert.Equal(t, [][]int{{2, 2, 2, 2, 2, 2, 2, 2, 2, 2}, {2, 2}},
		sizes(batchClusters(of(2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2))))
	assert.Equal(t, [][]int{{15, 15}, {15}}, sizes(batchClusters(of(15, 15, 15))))
	assert.Equal(t, [][]int{{2}, {50}, {3}}, sizes(batchClusters(of(2, 50, 3))))
	assert.Empty(t, batchClusters(nil))
}

// consolidateDeps returns deps over a memory module holding two duplicate
// bug fixes, a distinct one, and two duplicate Go idioms, with a searcher that
// finds the duplicates.
func consolidateDeps(t *testing.T) (Deps, *fakeMemorySearcher, *[]string) {
	t.Helper()
	deps := validDeps(t, t.TempDir())
	dir := deps.DataPath
	writeMemory(t, dir, "BugA", "bug-a", "close the iterator", "func (BugA) bugFix() {}")
	writeMemory(t, dir, "BugB", "bug-b", "always close iterators", "func (BugB) bugFix() {}")
	writeMemory(t, dir, "BugC", "bug-c", "lock the map", "func (BugC) bugFix() {}")
	writeMemory(t, dir, "IdiomA", "idiom-a", "use table tests", "func (IdiomA) goIdiom() {}")
	writeMemory(t, dir, "IdiomB", "idiom-b", "tests are table-driven", "func (IdiomB) goIdiom() {}")
	search := &fakeMemorySearcher{hits: map[string][]searchapi.SemanticResult{
		"close the iterator": {hit("bug_a.go", 1), hit("bug_b.go", 0.9), hit("bug_c.go", 0.2)},
		"use table tests":    {hit("idiom_a.go", 1), hit("idiom_b.go", 0.8)},
	}}
	deps.Search = search
	var commits []string
	var mu sync.Mutex
	deps.Exec = &mockExec{started: func(cmd workspaceapi.Cmd) {
		if cmd.Path == "git" && len(cmd.Args) >= 2 && cmd.Args[len(cmd.Args)-2] == "-m" {
			mu.Lock()
			commits = append(commits, cmd.Args[len(cmd.Args)-1])
			mu.Unlock()
		}
	}}
	return deps, search, &commits
}

func userPrompts(svc *mockLLMService) []string {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	var out []string
	for _, req := range svc.requests {
		for _, m := range req.Messages {
			if m.Role == llmapi.RoleUser {
				out = append(out, m.Content)
			}
		}
	}
	return out
}

func loadState(t *testing.T, deps Deps) DreamState {
	t.Helper()
	state, err := newDreamState(deps.Storage).load(context.Background())
	require.NoError(t, err)
	return state
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available on PATH")
	}
}

func TestConsolidatePhase(t *testing.T) {
	t.Run("merges each category in a commit of its own, largest first", func(t *testing.T) {
		requireGit(t)
		deps, _, commits := consolidateDeps(t)
		svc := answers(2)

		dreamOnce(t, deps, svc)
		prompts := userPrompts(svc)
		require.Len(t, prompts, 2)
		assert.Equal(t, "Each cluster below holds bug-fix memories that may repeat each other. Read "+
			"their files and consolidate each cluster following the rules in your system prompt.\n\n"+
			"### Cluster 1\n\n"+
			"- [bug-a] (bug_a.go) close the iterator\n"+
			"- [bug-b] (bug_b.go) always close iterators\n", prompts[0])
		assert.Contains(t, prompts[1], "[idiom-a] (idiom_a.go) use table tests")

		var consolidated []string
		for _, c := range *commits {
			if strings.HasPrefix(c, "dream: consolidate") {
				consolidated = append(consolidated, c)
			}
		}
		assert.Equal(t, []string{"dream: consolidate bug-fix", "dream: consolidate go-idiom"}, consolidated)
		assert.Equal(t, DreamState{Consolidated: true}, loadState(t, deps))
	})

	t.Run("runs once unless asked again", func(t *testing.T) {
		deps, search, _ := consolidateDeps(t)
		dreamOnce(t, deps, answers(2))
		searches := search.searches()

		svc := &mockLLMService{}
		dreamOnce(t, deps, svc)
		assert.Equal(t, searches, search.searches())
		assert.Zero(t, svc.getCallCount())

		deps.Consolidate = true
		svc = answers(2)
		dreamOnce(t, deps, svc)
		assert.Equal(t, 2*searches, search.searches())
		assert.Equal(t, 2, svc.getCallCount())
	})

	t.Run("resumes after the categories it has done", func(t *testing.T) {
		deps, _, _ := consolidateDeps(t)
		require.NoError(t, newDreamState(deps.Storage).save(context.Background(),
			DreamState{ConsolidatedCategories: []string{"bug-fix"}}))
		svc := answers(1)

		dreamOnce(t, deps, svc)
		prompts := userPrompts(svc)
		require.Len(t, prompts, 1)
		assert.Contains(t, prompts[0], "go-idiom memories")
		assert.True(t, loadState(t, deps).Consolidated)
	})

	t.Run("a failed category is done again on the next dream", func(t *testing.T) {
		deps, _, _ := consolidateDeps(t)
		svc := answers(1)

		deps.LLM = svc
		it, err := Dream(context.Background(), deps)
		require.NoError(t, err)
		_ = collectProgress(t, it)
		require.Error(t, it.Err())
		assert.Equal(t, DreamState{ConsolidatedCategories: []string{"bug-fix"}}, loadState(t, deps))

		svc = answers(1)
		dreamOnce(t, deps, svc)
		prompts := userPrompts(svc)
		require.Len(t, prompts, 1)
		assert.Contains(t, prompts[0], "go-idiom memories")
	})

	t.Run("a dry run reports the clusters and runs no agent", func(t *testing.T) {
		deps, _, commits := consolidateDeps(t)
		deps.Store = &mockDialogueStore{dialogues: []dialoguemanager.Dialogue{
			{ID: "d1", Version: 1, Messages: talk("unread question")},
		}}
		deps.Consolidate, deps.DryRun = true, true
		svc := &mockLLMService{}

		var notes []string
		for _, p := range dreamOnce(t, deps, svc) {
			if p.Type == ProgressNote {
				notes = append(notes, p.Message)
			}
		}
		assert.Zero(t, svc.getCallCount())
		assert.Equal(t, []string{
			"bug-fix: 3 memories, 1 clusters of 2 memories",
			"bug-fix cluster: bug-a, bug-b",
			"go-idiom: 2 memories, 1 clusters of 2 memories",
			"go-idiom cluster: idiom-a, idiom-b",
		}, notes)
		for _, c := range *commits {
			assert.NotContains(t, c, "consolidate")
		}
		assert.Equal(t, DreamState{}, loadState(t, deps))
	})

	t.Run("is skipped without a searcher", func(t *testing.T) {
		deps, _, _ := consolidateDeps(t)
		deps.Search = nil
		svc := &mockLLMService{}
		for _, p := range dreamOnce(t, deps, svc) {
			assert.NotContains(t, p.Message, "Consolidate")
		}

		deps.Consolidate = true
		var notes []string
		for _, p := range dreamOnce(t, deps, svc) {
			if p.Type == ProgressNote {
				notes = append(notes, p.Message)
			}
		}
		assert.Equal(t, []string{"skipped: memories can't be searched here"}, notes)
		assert.Zero(t, svc.getCallCount())
		assert.False(t, loadState(t, deps).Consolidated)
	})

	t.Run("is skipped while memories can't be searched", func(t *testing.T) {
		deps, search, _ := consolidateDeps(t)
		search.err = fmt.Errorf("index: %w", searchapi.ErrNoIndex)
		svc := &mockLLMService{}

		var notes []string
		for _, p := range dreamOnce(t, deps, svc) {
			if p.Type == ProgressNote {
				notes = append(notes, p.Message)
			}
		}
		require.Len(t, notes, 1)
		assert.Contains(t, notes[0], "skipped: memories can't be searched")
		assert.Zero(t, svc.getCallCount())
		assert.False(t, loadState(t, deps).Consolidated)
	})
}
