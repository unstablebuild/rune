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
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/llm/llmmemory"
)

const (
	consolidatePhaseName = "consolidate"
	// duplicateRatio is how close to the score of a memory's own file a
	// memory of its category must score, searched for by its content, to
	// join its cluster.
	duplicateRatio = 0.6
	// consolidateNeighbours is how many memories each search returns.
	consolidateNeighbours = 8
	// consolidateBatchClusters and consolidateBatchMemories bound what one
	// merging agent reads.
	consolidateBatchClusters = 10
	consolidateBatchMemories = 40
	// drySampleClusters is how many clusters a dry run shows per category.
	drySampleClusters = 5
	// uncategorized names the memories without a category.
	uncategorized = "uncategorized"
)

// memoryFile is a memory and the file of the memory module declaring it.
type memoryFile struct {
	file string
	llmmemory.Memory
}

// cluster is memories of one category that may repeat each other.
type cluster []memoryFile

// memoryCategory holds the memories whose first category is name.
type memoryCategory struct {
	name     string
	memories []memoryFile
}

// consolidatePhase merges the memories that repeat each other, once: it runs
// until it has gone through every category, and again only when deps ask.
func consolidatePhase() Phase {
	return Phase{
		Name:        consolidatePhaseName,
		Description: "Consolidate duplicate memories",
		Ready: func(_ context.Context, deps Deps, state DreamState) (bool, error) {
			return deps.Consolidate || (!state.Consolidated && deps.Search != nil), nil
		},
		Run: runConsolidatePhase,
	}
}

// runConsolidatePhase merges the clusters of each category, largest
// category first, and commits each category on its own so that it can be
// reverted. It resumes after the categories state records as done.
func runConsolidatePhase(ctx context.Context, ch chan<- Progress, deps Deps,
	state *DreamState, stateStore *dreamStateStore) error {
	if deps.Search == nil {
		emit(ctx, ch, Progress{Type: ProgressNote, Message: "skipped: memories can't be searched here"})
		return nil
	}
	done := state.ConsolidatedCategories
	if state.Consolidated {
		done = nil
	}
	cats, err := memoryCategories(deps)
	if err != nil {
		return err
	}
	hasGit := gitAvailable()
	if hasGit && !deps.DryRun {
		// Keeps what extract wrote out of the first category's commit.
		if err := gitCommitAll(ctx, deps.Exec, deps.DataPath, "dream: update memories"); err != nil {
			return fmt.Errorf("git commit: %w", err)
		}
	}

	for _, c := range cats {
		if slices.Contains(done, c.name) {
			continue
		}
		clusters, err := clusterMemories(ctx, deps.Search, deps.DataPath, c.memories)
		if errors.Is(err, searchapi.ErrNoIndex) || errors.Is(err, searchapi.ErrUnsupported) {
			emit(ctx, ch, Progress{Type: ProgressNote, Message: fmt.Sprintf("skipped: memories can't be searched: %v", err)})
			return nil
		}
		if err != nil {
			return fmt.Errorf("cluster %s memories: %w", c.name, err)
		}
		if deps.DryRun {
			reportClusters(ctx, ch, c, clusters)
			continue
		}
		if err := mergeClusters(ctx, ch, deps, c.name, clusters); err != nil {
			return fmt.Errorf("consolidate %s memories: %w", c.name, err)
		}
		if hasGit {
			if err := gitCommitAll(ctx, deps.Exec, deps.DataPath, "dream: consolidate "+c.name); err != nil {
				return fmt.Errorf("git commit: %w", err)
			}
		}
		done = append(done, c.name)
		state.Consolidated = false
		state.ConsolidatedCategories = done
		if err := stateStore.save(ctx, *state); err != nil {
			return err
		}
	}
	if deps.DryRun {
		return nil
	}
	state.Consolidated = true
	state.ConsolidatedCategories = nil
	return stateStore.save(ctx, *state)
}

// memoryCategories returns the memories of the module by their first
// category, largest category first. Memories another supersedes are left
// out: they already have their replacement.
func memoryCategories(deps Deps) ([]memoryCategory, error) {
	dir := agentools.DirFS(deps.FS, deps.DataPath)
	entries, err := dir.ReadDir(".")
	if err != nil {
		return nil, fmt.Errorf("read memories: %w", err)
	}
	var all []memoryFile
	superseded := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || path.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := fs.ReadFile(dir, name)
		if err != nil {
			return nil, fmt.Errorf("read memory %s: %w", name, err)
		}
		m, err := llmmemory.Parse(name, data)
		if err != nil {
			continue
		}
		all = append(all, memoryFile{file: name, Memory: m})
		for _, id := range m.Supersedes {
			superseded[id] = true
		}
	}

	byName := map[string]*memoryCategory{}
	var cats []*memoryCategory
	for _, m := range all {
		if superseded[m.ID] {
			continue
		}
		name := uncategorized
		if len(m.Categories) > 0 {
			name = m.Categories[0]
		}
		c := byName[name]
		if c == nil {
			c = &memoryCategory{name: name}
			byName[name] = c
			cats = append(cats, c)
		}
		c.memories = append(c.memories, m)
	}
	slices.SortFunc(cats, func(a, b *memoryCategory) int {
		return cmp.Or(cmp.Compare(len(b.memories), len(a.memories)), cmp.Compare(a.name, b.name))
	})
	out := make([]memoryCategory, len(cats))
	for i, c := range cats {
		out[i] = *c
	}
	return out, nil
}

// clusterMemories searches the memory module for the content of each memory
// not yet in a cluster. A memory found joins the cluster of the one searched
// for when they are of the same category, mems, and it scores at least
// duplicateRatio times the score of the searched memory's own file. Clusters
// are returned largest first, their memories by ID.
func clusterMemories(
	ctx context.Context, search searchapi.Searcher, dataPath string, mems []memoryFile,
) ([]cluster, error) {
	index := make(map[string]int, len(mems))
	parent := make([]int, len(mems))
	for i, m := range mems {
		index[m.file] = i
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	clustered := make([]bool, len(mems))
	for i, m := range mems {
		if clustered[i] {
			continue
		}
		hits, err := searchMemories(ctx, search, dataPath, m.Content)
		if err != nil {
			return nil, err
		}
		if len(hits) == 0 {
			continue
		}
		own := hits[0].Score
		for _, h := range hits {
			if path.Clean(h.Path) == m.file {
				own = h.Score
				break
			}
		}
		for _, h := range hits {
			j, ok := index[path.Clean(h.Path)]
			if !ok || j == i || h.Score < duplicateRatio*own {
				continue
			}
			parent[find(j)] = find(i)
			clustered[i], clustered[j] = true, true
		}
	}

	groups := map[int]cluster{}
	var roots []int
	for i, m := range mems {
		r := find(i)
		if _, ok := groups[r]; !ok {
			roots = append(roots, r)
		}
		groups[r] = append(groups[r], m)
	}
	var clusters []cluster
	for _, r := range roots {
		if c := groups[r]; len(c) > 1 {
			slices.SortFunc(c, func(a, b memoryFile) int { return cmp.Compare(a.ID, b.ID) })
			clusters = append(clusters, c)
		}
	}
	slices.SortStableFunc(clusters, func(a, b cluster) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a[0].ID, b[0].ID))
	})
	return clusters, nil
}

func searchMemories(
	ctx context.Context, search searchapi.Searcher, dataPath, query string,
) ([]searchapi.SemanticResult, error) {
	it, _, err := search.SearchDirectory(ctx, memory.Directory(dataPath),
		searchapi.SemanticRequest{Query: query, Meaning: true, Limit: consolidateNeighbours})
	if err != nil {
		return nil, err
	}
	defer func() { _ = it.Close() }()
	return iterator.ToSlice(ctx, it)
}

// reportClusters tells what consolidating category c would merge.
func reportClusters(ctx context.Context, ch chan<- Progress, c memoryCategory, clusters []cluster) {
	clustered := 0
	for _, cl := range clusters {
		clustered += len(cl)
	}
	emit(ctx, ch, Progress{Type: ProgressNote, Message: fmt.Sprintf(
		"%s: %d memories, %d clusters of %d memories", c.name, len(c.memories), len(clusters), clustered)})
	for _, cl := range clusters[:min(len(clusters), drySampleClusters)] {
		ids := make([]string, len(cl))
		for i, m := range cl {
			ids[i] = m.ID
		}
		emit(ctx, ch, Progress{Type: ProgressNote, Message: fmt.Sprintf("%s cluster: %s", c.name, strings.Join(ids, ", "))})
	}
}

// mergeClusters runs one agent for each batch of clusters to merge the
// memories that repeat each other.
func mergeClusters(ctx context.Context, ch chan<- Progress, deps Deps, category string, clusters []cluster) error {
	batches := batchClusters(clusters)
	for i, batch := range batches {
		emit(ctx, ch, Progress{
			Type:     ProgressAnalyzing,
			Message:  fmt.Sprintf("merging %s memories", category),
			Progress: i,
			Total:    len(batches),
			Units:    "batches",
		})
		err := runAgentPhase(ctx, ch, deps, consolidatePhaseName, consolidateSystemPrompt(),
			consolidateMessage(category, batch))
		if err != nil {
			return err
		}
	}
	return nil
}

// batchClusters groups clusters, in order, into batches of at most
// consolidateBatchClusters clusters and consolidateBatchMemories memories; a
// larger cluster is a batch of its own.
func batchClusters(clusters []cluster) [][]cluster {
	var batches [][]cluster
	var cur []cluster
	n := 0
	for _, c := range clusters {
		if len(cur) > 0 && (len(cur) == consolidateBatchClusters || n+len(c) > consolidateBatchMemories) {
			batches = append(batches, cur)
			cur, n = nil, 0
		}
		cur = append(cur, c)
		n += len(c)
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}
	return batches
}

func consolidateMessage(category string, batch []cluster) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Each cluster below holds %s memories that may repeat each other. Read "+
		"their files and consolidate each cluster following the rules in your system prompt.\n", category)
	for i, c := range batch {
		fmt.Fprintf(&b, "\n### Cluster %d\n\n", i+1)
		for _, m := range c {
			fmt.Fprintf(&b, "- [%s] (%s) %s\n", m.ID, m.file, m.Content)
		}
	}
	return b.String()
}
