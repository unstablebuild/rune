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

package memory

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/llm/llmmemory"
)

const (
	recallTimeout = 30 * time.Second
	maxCandidates = 30
	// reposVersion is the first memory module version whose engine reads
	// -repos: an older one fails on the flag until dream upgrades it.
	reposVersion = 6
)

// Available reports whether the memory workspace at dataPath is
// bootstrapped (go.mod exists) and ready to query.
func Available(fs workspaceapi.FileSystem, dataPath string) bool {
	_, err := fs.Stat(filepath.Join(dataPath, "go.mod"))
	return err == nil
}

// Recaller implements agent.MemoryRecaller by delegating to the
// memory query engine. It checks Available on each call so it
// picks up a newly bootstrapped workspace without restart.
type Recaller struct {
	fs        workspaceapi.FileSystem
	exec      workspaceapi.Executor
	dataPath  string
	worktrees string
	search    searchapi.Searcher
	log       *RecallLog
}

// Directory is the memory module in dataPath as the searcher indexes it.
func Directory(dataPath string) searchapi.Directory {
	return searchapi.Directory{
		Path:   dataPath,
		Format: llmmemory.SearchFormat,
		Title:  "Rune Agent's memories",
	}
}

// NewRecaller creates a Recaller for the memory workspace at dataPath.
// worktrees is the directory Rune adds the worktrees of every repository
// in on the workspace host, or "" when it is unknown. With a search,
// recall also matches memories by their content; with a log, it records
// the memories it injects. Either may be nil.
func NewRecaller(
	fs workspaceapi.FileSystem, exec workspaceapi.Executor, dataPath string,
	worktrees string, search searchapi.Searcher, log *RecallLog,
) *Recaller {
	return &Recaller{fs: fs, exec: exec, dataPath: dataPath, worktrees: worktrees, search: search, log: log}
}

// Recall returns relevant memories for the given context, or an error
// if the workspace is not bootstrapped or the query engine fails. A
// failed search of memory contents only loses its candidates. A memory
// scoped to the checkout it was learned in applies in every checkout of
// the same repository: work moves between worktrees, which come and go,
// even once they are all removed. Recall also names the workspace's
// repository, so the memory module can apply Scope.Repos.
func (r *Recaller) Recall(
	ctx context.Context, files []string, task string, workspaceRoot string,
) ([]agent.Memory, error) {
	if !Available(r.fs, r.dataPath) {
		return nil, errors.New("memory module not available")
	}
	in := RecallInput{
		Files:         files,
		Task:          task,
		WorkspaceRoot: workspaceRoot,
		Candidates:    r.candidates(ctx, files, task),
	}
	repo := r.repositoryOf(workspaceRoot)
	if r.moduleVersion() >= reposVersion {
		in.Repos = repo.names
	}
	// The workspace goes first: the engine reads a file's path relative to
	// the first workspace holding it, and a worktree may sit inside another
	// checkout.
	if len(repo.checkouts) > 0 {
		in.Workspaces = append([]string{workspaceRoot}, repo.checkouts...)
	}
	raw, err := Recall(ctx, r.exec, r.dataPath, in)
	if err != nil {
		return nil, err
	}
	memories := parseMemories(raw)
	if r.log != nil && len(memories) > 0 {
		ids := make([]string, len(memories))
		for i, m := range memories {
			ids[i] = m.ID
		}
		if err := r.log.Append(ctx, RecallEntry{
			DialogueID: agent.DialogueIDFromContext(ctx),
			At:         time.Now(),
			Task:       task,
			Memories:   ids,
		}); err != nil {
			slog.Warn("memory recall log", "error", err)
		}
	}
	return memories, nil
}

// candidates searches the memories' contents for the task and the
// files' names, and weighs each memory found by its rank: 1 for the best
// down to 1/n for the last of n.
func (r *Recaller) candidates(ctx context.Context, files []string, task string) map[string]float64 {
	if r.search == nil {
		return nil
	}
	agent.ReportRecall(ctx, agent.RecallProgress{Stage: "searching memories"})
	words := []string{task}
	for _, f := range files {
		words = append(words, filepath.Base(f))
	}
	query := strings.Join(words, " ")
	if q := []rune(query); len(q) > maxRecallTaskRunes {
		query = string(q[:maxRecallTaskRunes])
	}
	it, st, err := r.search.SearchDirectory(ctx, Directory(r.dataPath),
		searchapi.SemanticRequest{Query: query, Meaning: true, Limit: maxCandidates})
	if err != nil {
		slog.Debug("memory candidates", "error", err)
		return nil
	}
	defer func() { _ = it.Close() }()
	var paths []string
	for {
		hit, ok := it.Next(ctx)
		if !ok {
			break
		}
		paths = append(paths, hit.Path)
	}
	if err := it.Err(); err != nil {
		slog.Debug("memory candidates", "error", err)
		return nil
	}
	note := "searched by meaning"
	if st.WordsOnly {
		note = "searched by words"
	}
	if st.Indexing {
		// The index answers from what it has read so far, so the note
		// says why a memory may be missing.
		progress, _, _ := strings.Cut(st.Message, " · ")
		note += " · " + progress
	}
	agent.ReportRecall(ctx, agent.RecallProgress{Note: note})

	cands := make(map[string]float64)
	for rank, p := range paths {
		m, err := r.parse(p)
		if err != nil {
			slog.Debug("memory candidate", "path", p, "error", err)
			continue
		}
		if _, seen := cands[m.ID]; !seen {
			cands[m.ID] = 1 - float64(rank)/float64(len(paths))
		}
	}
	return cands
}

func (r *Recaller) parse(rel string) (llmmemory.Memory, error) {
	src, err := r.read(filepath.Join(r.dataPath, rel))
	if err != nil {
		return llmmemory.Memory{}, err
	}
	return llmmemory.Parse(filepath.Base(rel), src)
}

// moduleVersion returns the version of the memory module, or 0 when it
// has none.
func (r *Recaller) moduleVersion() int {
	b, err := r.read(filepath.Join(r.dataPath, "version"))
	if err != nil {
		return 0
	}
	v, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return v
}

// repository is what recall knows of the repository a workspace is a
// checkout of.
type repository struct {
	// checkouts are the directories that hold its other checkouts.
	checkouts []string
	// names are the names it goes by, as repoName writes them.
	names []string
}

// repositoryOf describes the repository root is the top of a checkout
// of, or returns no repository when root is not. Its other checkouts are
// its main working tree, the directory Rune adds its worktrees in, which
// also held those removed since, and its linked worktrees outside that
// directory. Its names are those of its directory and of the repository
// each of its remotes points at, so a renamed repository keeps its former
// names while a remote still uses them.
func (r *Recaller) repositoryOf(root string) repository {
	common := r.commonDir(root)
	if common == "" {
		return repository{}
	}
	root = filepath.Clean(root)
	var repo repository
	add := func(dir string) {
		for _, d := range append([]string{root}, repo.checkouts...) {
			if within(d, dir) {
				return
			}
		}
		repo.checkouts = append(repo.checkouts, dir)
	}
	// A bare repository has no main working tree.
	if filepath.Base(common) == ".git" {
		add(filepath.Dir(common))
	}
	if r.worktrees != "" {
		// Rune's worktreenew alias adds the worktrees of the repository
		// whose git directory is common in <data dir>/worktrees/<name>-<hash>,
		// as reviewcheckout.WorktreeDir does.
		base := filepath.Dir(common)
		sum := sha256.Sum256([]byte(base))
		add(filepath.Join(r.worktrees, filepath.Base(base)+"-"+hex.EncodeToString(sum[:])[:4]))
	}
	entries, _ := r.fs.ReadDir(filepath.Join(common, "worktrees"))
	for _, e := range entries {
		dir := filepath.Join(common, "worktrees", e.Name())
		if gitFile, err := r.read(filepath.Join(dir, "gitdir")); err == nil {
			add(filepath.Dir(resolvePath(dir, string(gitFile))))
		}
	}

	dir := common
	if filepath.Base(common) == ".git" {
		dir = filepath.Dir(common)
	}
	config, _ := r.read(filepath.Join(common, "config"))
	for _, name := range append([]string{repoName(dir)}, remoteRepos(string(config))...) {
		if name != "" && !slices.Contains(repo.names, name) {
			repo.names = append(repo.names, name)
		}
	}
	return repo
}

// remoteRepos returns the name of the repository each remote of a git
// config file points at.
func remoteRepos(config string) []string {
	var names []string
	inRemote := false
	for _, line := range strings.Split(config, "\n") {
		line = strings.TrimSpace(line)
		if section, ok := strings.CutPrefix(line, "["); ok {
			section, _, _ = strings.Cut(section, " ")
			inRemote = strings.EqualFold(section, "remote")
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if inRemote && ok && strings.EqualFold(strings.TrimSpace(key), "url") {
			names = append(names, repoName(value))
		}
	}
	return names
}

// repoName returns the name of the repository a remote URL or a directory
// names: its last element, lower-cased and without a .git suffix.
func repoName(s string) string {
	s = strings.TrimRight(strings.Trim(strings.TrimSpace(s), `"`), `/\`)
	s = strings.TrimSuffix(s, ".git")
	return strings.ToLower(s[strings.LastIndexAny(s, `/\:`)+1:])
}

// within reports whether p is dir or lies inside it.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// commonDir returns the git directory the checkouts of root's repository
// share, or "" when root is not the top of a checkout. A checkout whose
// own git directory names no common one, such as a submodule, shares its
// own.
func (r *Recaller) commonDir(root string) string {
	if root == "" {
		return ""
	}
	dotGit := filepath.Join(root, ".git")
	if fi, err := r.fs.Stat(dotGit); err != nil {
		return ""
	} else if fi.IsDir() {
		return filepath.Clean(dotGit)
	}
	gitFile, err := r.read(dotGit)
	if err != nil {
		return ""
	}
	gitDir, ok := strings.CutPrefix(string(gitFile), "gitdir:")
	if !ok {
		return ""
	}
	gitDir = resolvePath(root, gitDir)
	common, err := r.read(filepath.Join(gitDir, "commondir"))
	if err != nil {
		// A worktree whose git directory is gone is no checkout.
		if _, err := r.fs.Stat(gitDir); err != nil {
			return ""
		}
		return gitDir
	}
	return resolvePath(gitDir, string(common))
}

func (r *Recaller) read(path string) ([]byte, error) {
	f, err := r.fs.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

// resolvePath resolves p, as git writes it in a .git or commondir file,
// against the directory dir that file is relative to.
func resolvePath(dir, p string) string {
	if p = strings.TrimSpace(p); !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return filepath.Clean(p)
}

// parseMemories parses the output of the memory recall engine into
// structured Memory entries. Each line has the format:
//
//	[id] (categories) content
//
// Lines that don't match the expected format are skipped.
func parseMemories(raw string) []agent.Memory {
	if raw == "" {
		return nil
	}
	var memories []agent.Memory
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "[") {
			continue
		}
		closeBracket := strings.Index(line, "] ")
		if closeBracket < 0 {
			continue
		}
		id := line[1:closeBracket]
		rest := line[closeBracket+2:]
		memories = append(memories, agent.Memory{ID: id, Content: rest})
	}
	return memories
}

// RecallInput holds parameters for Recall.
type RecallInput struct {
	Files         []string
	Errors        []string
	Task          string
	Budget        int // 0 uses default (10).
	WorkspaceRoot string
	Workspaces    []string
	// Repos are the names the workspace's repository goes by, as repoName
	// writes them.
	Repos []string
	// Candidates are memories found by searching their contents, each
	// with a weight in (0,1].
	Candidates map[string]float64
}

// Recall runs the memory query engine (`go run .`) with the given
// context flags and returns the formatted output. Returns ("", nil)
// if the engine produces no output (no memories matched). It reports
// whether it is compiling the engine or ranking the memories through
// agent.ReportRecall.
func Recall(
	ctx context.Context, exec workspaceapi.Executor,
	dataPath string, input RecallInput,
) (string, error) {
	budget := input.Budget
	if budget <= 0 {
		budget = 10
	}

	// -v names each package as its compile starts, which is how recall
	// tells compiling from ranking.
	args := []string{"run", "-v", "."}
	if len(input.Files) > 0 {
		args = append(args, "-files", strings.Join(input.Files, ","))
	}
	if len(input.Errors) > 0 {
		args = append(args, "-errors", strings.Join(input.Errors, ","))
	}
	if input.Task != "" {
		args = append(args, "-task", input.Task)
	}
	if input.WorkspaceRoot != "" {
		args = append(args, "-workspace-root", input.WorkspaceRoot)
	}
	if len(input.Workspaces) > 0 {
		args = append(args, "-workspaces", strings.Join(input.Workspaces, ","))
	}
	if len(input.Repos) > 0 {
		args = append(args, "-repos", strings.Join(input.Repos, ","))
	}
	if len(input.Candidates) > 0 {
		args = append(args, "-candidates", formatCandidates(input.Candidates))
	}
	args = append(args, "-budget", strconv.Itoa(budget))

	agent.ReportRecall(ctx, agent.RecallProgress{Stage: "ranking memories"})
	return runGoCommand(ctx, exec, dataPath, args)
}

// formatCandidates writes candidates as "id=weight,…", heaviest first.
func formatCandidates(cands map[string]float64) string {
	ids := slices.Collect(maps.Keys(cands))
	slices.SortFunc(ids, func(a, b string) int {
		return cmp.Or(cmp.Compare(cands[b], cands[a]), strings.Compare(a, b))
	})
	pairs := make([]string, len(ids))
	for i, id := range ids {
		pairs[i] = id + "=" + strconv.FormatFloat(cands[id], 'g', 3, 64)
	}
	return strings.Join(pairs, ",")
}

// runGoCommand executes `go <args>` in the memory workspace directory,
// captures stdout, and returns the trimmed output. Returns ("", nil)
// when stdout is empty.
func runGoCommand(
	ctx context.Context, exec workspaceapi.Executor,
	dataPath string, args []string,
) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, recallTimeout)
	defer cancel()

	var stdout bytes.Buffer
	stderr := &goStderr{ctx: ctx}
	watcher := workspaceapi.ChanProcessWatcher(make(chan error, 1))

	_, err := exec.Start(runCtx, workspaceapi.Cmd{
		Path:    "go",
		Args:    args,
		Dir:     dataPath,
		Env:     os.Environ(),
		Stdout:  &stdout,
		Stderr:  stderr,
		Watcher: watcher,
	})
	if err != nil {
		return "", fmt.Errorf("start: %w", err)
	}

	select {
	case procErr := <-watcher.WatchProcess():
		if procErr != nil {
			out := stderr.String()
			what := "the memory engine failed"
			if strings.HasPrefix(out, "# ") {
				what = "compiling memories failed"
			}
			return "", fmt.Errorf("%s: %w\n%s", what, procErr, out)
		}
	case <-runCtx.Done():
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			if stderr.compiling() {
				return "", errors.New("timed out compiling memories")
			}
			return "", errors.New("timed out ranking memories")
		}
		return "", runCtx.Err()
	}

	out := strings.TrimSpace(stdout.String())
	if out == "" {
		return "", nil
	}
	return out, nil
}

// goStderr keeps what `go run -v` writes to stderr but for the package
// paths -v names as their compile starts: the first one reports that
// recall is compiling the memories.
type goStderr struct {
	ctx context.Context

	mu       sync.Mutex
	partial  []byte
	kept     strings.Builder
	compiled bool
}

func (w *goStderr) Write(p []byte) (int, error) {
	w.mu.Lock()
	started := false
	w.partial = append(w.partial, p...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			break
		}
		line := string(w.partial[:i])
		w.partial = w.partial[i+1:]
		if !isPackagePath(line) {
			w.kept.WriteString(line + "\n")
			continue
		}
		if !w.compiled {
			w.compiled, started = true, true
		}
	}
	w.mu.Unlock()
	if started {
		agent.ReportRecall(w.ctx, agent.RecallProgress{Stage: "compiling memories"})
	}
	return len(p), nil
}

// compiling reports whether go started compiling.
func (w *goStderr) compiling() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.compiled
}

// String returns what was kept.
func (w *goStderr) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.kept.String() + string(w.partial)
}

// isPackagePath reports whether line could be a package path, as -v
// prints them, rather than a message of go or of the engine.
func isPackagePath(line string) bool {
	if line == "" {
		return false
	}
	for _, r := range line {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '/', r == '-', r == '_', r == '~', r == '+':
		default:
			return false
		}
	}
	return true
}
