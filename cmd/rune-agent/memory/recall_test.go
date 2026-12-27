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
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	sdkiterator "github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/ide/reviewcheckout"
	"unstable.build/rune/internal/llm/llmmemory"
)

// stubFileSystem implements workspaceapi.FileSystem for testing Available.
type stubFileSystem struct {
	statErr map[string]error
}

func (s *stubFileSystem) Stat(path string) (os.FileInfo, error) {
	if err, ok := s.statErr[path]; ok {
		return nil, err
	}
	return nil, nil // exists
}

func (s *stubFileSystem) URI(string) (workspaceapi.URI, error) {
	return workspaceapi.URI{}, nil
}
func (s *stubFileSystem) OpenFile(string, int, os.FileMode) (workspaceapi.File, error) {
	return nil, os.ErrNotExist
}
func (s *stubFileSystem) Remove(string) error                   { return nil }
func (s *stubFileSystem) ReadDir(string) ([]os.DirEntry, error) { return nil, nil }
func (s *stubFileSystem) MkdirAll(string, os.FileMode) error    { return nil }

func TestAvailable(t *testing.T) {
	t.Run("true when go.mod exists", func(t *testing.T) {
		fs := &stubFileSystem{statErr: map[string]error{}}
		assert.True(t, Available(fs, "/data/memories"))
	})

	t.Run("false when go.mod missing", func(t *testing.T) {
		fs := &stubFileSystem{statErr: map[string]error{
			"/data/memories/go.mod": os.ErrNotExist,
		}}
		assert.False(t, Available(fs, "/data/memories"))
	})

	t.Run("false on stat error", func(t *testing.T) {
		fs := &stubFileSystem{statErr: map[string]error{
			"/data/memories/go.mod": fmt.Errorf("permission denied"),
		}}
		assert.False(t, Available(fs, "/data/memories"))
	})
}

// mockExecutor records Start calls and simulates process completion.
type mockExecutor struct {
	startFn func(ctx context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error)
}

func (m *mockExecutor) Start(ctx context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	return m.startFn(ctx, cmd)
}

func (m *mockExecutor) Signal(workspaceapi.Pid, syscall.Signal) error { return nil }
func (m *mockExecutor) Close() error                                  { return nil }

func TestRecall_NoMatch(t *testing.T) {
	exec := &mockExecutor{
		startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
			// Empty stdout — no memories matched.
			cmd.Watcher.WatchProcess() <- nil
			return 0, nil
		},
	}

	out, err := Recall(context.Background(), exec, "/data/memories", RecallInput{
		Task: "fix the bug",
	})
	require.NoError(t, err)
	assert.Equal(t, "", out)
}

func TestRecall_WithOutput(t *testing.T) {
	const want = "[mem-1] Always run tests before committing"

	exec := &mockExecutor{
		startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
			// Verify args are built correctly.
			args := strings.Join(cmd.Args, " ")
			assert.Contains(t, args, "-task")
			assert.Contains(t, args, "-files")
			assert.Contains(t, args, "-budget")

			_, _ = io.WriteString(cmd.Stdout, want+"\n")
			cmd.Watcher.WatchProcess() <- nil
			return 0, nil
		},
	}

	out, err := Recall(context.Background(), exec, "/data/memories", RecallInput{
		Files: []string{"agent.go", "handler.go"},
		Task:  "fix deadlock",
	})
	require.NoError(t, err)
	assert.Equal(t, want, out)
}

func TestRecall_ProcessError(t *testing.T) {
	exec := &mockExecutor{
		startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
			_, _ = fmt.Fprintln(cmd.Stderr, "compilation error")
			cmd.Watcher.WatchProcess() <- fmt.Errorf("exit status 1")
			return 0, nil
		},
	}

	_, err := Recall(context.Background(), exec, "/data/memories", RecallInput{
		Task: "anything",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exit status 1")
	assert.Contains(t, err.Error(), "compilation error")
}

func TestRecallFailures(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		exit   error // nil leaves the process running past the deadline
		want   string
	}{
		{
			name:   "a compile error names the compile and leaves out the package -v names",
			stderr: "memories\n# memories\n./a.go:1:1: syntax error\n",
			exit:   errors.New("exit status 1"),
			want:   "compiling memories failed: exit status 1\n# memories\n./a.go:1:1: syntax error\n",
		},
		{
			name:   "an engine error names the engine",
			stderr: "-candidates: bad weight\n",
			exit:   errors.New("exit status 2"),
			want:   "the memory engine failed: exit status 2\n-candidates: bad weight\n",
		},
		{name: "a timeout while compiling says so", stderr: "memories\n", want: "timed out compiling memories"},
		{name: "a timeout while ranking says so", want: "timed out ranking memories"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exec := &mockExecutor{
				startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
					_, _ = io.WriteString(cmd.Stderr, tt.stderr)
					if tt.exit != nil {
						cmd.Watcher.WatchProcess() <- tt.exit
					}
					return 0, nil
				},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			_, err := Recall(ctx, exec, "/data/memories", RecallInput{Task: "anything"})
			require.Error(t, err)
			assert.Equal(t, tt.want, err.Error())
		})
	}
}

// recallReports records what a recall reports.
type recallReports struct {
	mu  sync.Mutex
	got []agent.RecallProgress
}

func (r *recallReports) context() context.Context {
	return agent.WithRecallReports(context.Background(), func(p agent.RecallProgress) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.got = append(r.got, p)
	})
}

func TestRecallerReportsWhatItDoes(t *testing.T) {
	var (
		searching = agent.RecallProgress{Stage: "searching memories"}
		ranking   = agent.RecallProgress{Stage: "ranking memories"}
		compiling = agent.RecallProgress{Stage: "compiling memories"}
	)
	tests := []struct {
		name   string
		search *fakeMemorySearch
		stderr string
		want   []agent.RecallProgress
	}{
		{
			name:   "a search by meaning",
			search: &fakeMemorySearch{paths: []string{"alpha_one.go"}},
			want:   []agent.RecallProgress{searching, {Note: "searched by meaning"}, ranking},
		},
		{
			name:   "a search by words",
			search: &fakeMemorySearch{paths: []string{"alpha_one.go"}, status: searchapi.SemanticStatus{WordsOnly: true}},
			want:   []agent.RecallProgress{searching, {Note: "searched by words"}, ranking},
		},
		{
			name: "a search of memories still being indexed",
			search: &fakeMemorySearch{paths: []string{"alpha_one.go"}, status: searchapi.SemanticStatus{
				Indexing: true, WordsOnly: true,
				Message: "12 memories left to index · matched by words only: the search index has no vectors yet",
			}},
			want: []agent.RecallProgress{searching, {Note: "searched by words · 12 memories left to index"}, ranking},
		},
		{
			name:   "a failed search says nothing of how it searched",
			search: &fakeMemorySearch{err: searchapi.ErrNoIndex},
			want:   []agent.RecallProgress{searching, ranking},
		},
		{
			name:   "an engine that compiles",
			search: &fakeMemorySearch{},
			stderr: "memories\ngithub.com/unstablebuild/rune-go-sdk/api/llmapi\n",
			want:   []agent.RecallProgress{searching, {Note: "searched by meaning"}, ranking, compiling},
		},
		{
			name: "without a search",
			want: []agent.RecallProgress{ranking},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exec := &mockExecutor{
				startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
					assert.Equal(t, []string{"run", "-v", "."}, cmd.Args[:3])
					_, _ = io.WriteString(cmd.Stderr, tt.stderr)
					_, _ = io.WriteString(cmd.Stdout, "[alpha-one] (go-idiom) Alpha\n")
					cmd.Watcher.WatchProcess() <- nil
					return 0, nil
				},
			}
			var search searchapi.Searcher
			if tt.search != nil {
				search = tt.search
			}
			reports := &recallReports{}

			memories, err := NewRecaller(&dirFileSystem{}, exec, memoryDir(t), "", search, nil).
				Recall(reports.context(), nil, "fix the deadlock", "")
			require.NoError(t, err)
			assert.Len(t, memories, 1)
			assert.Equal(t, tt.want, reports.got)
		})
	}
}

func TestRecall_Timeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled

	exec := &mockExecutor{
		startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
			// Never send on watcher — simulates a hung process.
			return 0, nil
		},
	}

	_, err := Recall(ctx, exec, "/data/memories", RecallInput{Task: "test"})
	require.Error(t, err)
}

func TestRecall_DefaultBudget(t *testing.T) {
	exec := &mockExecutor{
		startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
			args := strings.Join(cmd.Args, " ")
			assert.Contains(t, args, "-budget 10")
			cmd.Watcher.WatchProcess() <- nil
			return 0, nil
		},
	}

	_, _ = Recall(context.Background(), exec, "/data/memories", RecallInput{
		Task: "test",
	})
}

func TestRecaller_NotAvailable(t *testing.T) {
	fs := &stubFileSystem{statErr: map[string]error{
		"/data/memory/go.mod": os.ErrNotExist,
	}}
	exec := &mockExecutor{
		startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
			t.Error("executor should not be called when workspace is unavailable")
			return 0, nil
		},
	}

	r := NewRecaller(fs, exec, "/data/memory", "", nil, nil)
	_, err := r.Recall(context.Background(), nil, "fix the bug", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not available")
}

func TestRecaller_Available(t *testing.T) {
	const raw = "[mem-1] Always test"

	fs := &stubFileSystem{statErr: map[string]error{}}
	exec := &mockExecutor{
		startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
			_, _ = io.WriteString(cmd.Stdout, raw+"\n")
			cmd.Watcher.WatchProcess() <- nil
			return 0, nil
		},
	}

	r := NewRecaller(fs, exec, "/data/memory", "", nil, nil)
	memories, err := r.Recall(context.Background(), nil, "fix the bug", "")
	require.NoError(t, err)
	require.Len(t, memories, 1)
	assert.Equal(t, "mem-1", memories[0].ID)
	assert.Equal(t, "Always test", memories[0].Content)
}

func TestParseMemories(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []agent.Memory
	}{
		{
			name: "empty string",
			raw:  "",
			want: nil,
		},
		{
			name: "single memory",
			raw:  "[handler-refactor] (coding) When renaming handler methods, update mock registry.",
			want: []agent.Memory{
				{ID: "handler-refactor", Content: "(coding) When renaming handler methods, update mock registry."},
			},
		},
		{
			name: "multiple memories",
			raw: "[handler-refactor] (coding) When renaming handler methods, update mock registry.\n" +
				"[iterator-bug] (debugging) Iterator.Close must be called before reuse.",
			want: []agent.Memory{
				{ID: "handler-refactor", Content: "(coding) When renaming handler methods, update mock registry."},
				{ID: "iterator-bug", Content: "(debugging) Iterator.Close must be called before reuse."},
			},
		},
		{
			name: "skips blank lines",
			raw:  "\n[foo] bar\n\n[baz] qux\n",
			want: []agent.Memory{
				{ID: "foo", Content: "bar"},
				{ID: "baz", Content: "qux"},
			},
		},
		{
			name: "skips malformed lines",
			raw:  "no bracket here\n[good] content\nbad [] stuff",
			want: []agent.Memory{
				{ID: "good", Content: "content"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseMemories(tt.raw)
			assert.Equal(t, tt.want, got)
		})
	}
}

func (*mockExecutor) LookPath(context.Context, string, string) (string, error) {
	return "", errors.ErrUnsupported
}

func TestRecallerCandidates(t *testing.T) {
	tests := []struct {
		name     string
		search   *fakeMemorySearch
		wantArgs string // the -candidates value, empty for none
	}{
		{
			name:     "memories found by content are weighed by rank",
			search:   &fakeMemorySearch{paths: []string{"alpha_one.go", "notes.md", "beta_two.go", "alpha_one.go"}},
			wantArgs: "alpha-one=1,beta-two=0.5",
		},
		{
			name:   "a failed search leaves no candidates",
			search: &fakeMemorySearch{err: errors.New("no index")},
		},
		{
			name:   "a search past its deadline leaves no candidates",
			search: &fakeMemorySearch{err: context.DeadlineExceeded},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := memoryDir(t)
			var args []string
			exec := &mockExecutor{
				startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
					args = cmd.Args
					_, _ = io.WriteString(cmd.Stdout, "[alpha-one] (go-idiom) Alpha\n")
					cmd.Watcher.WatchProcess() <- nil
					return 0, nil
				},
			}

			r := NewRecaller(&dirFileSystem{}, exec, dir, "", tt.search, nil)
			memories, err := r.Recall(context.Background(), []string{"/repo/internal/iterator.go"}, "fix the deadlock", "/repo")
			require.NoError(t, err)
			assert.Len(t, memories, 1, "recall runs whatever the search did")

			assert.Equal(t, searchapi.Directory{Path: dir, Format: llmmemory.SearchFormat, Title: "Rune Agent's memories"}, tt.search.dir)
			assert.Equal(t, searchapi.SemanticRequest{Query: "fix the deadlock iterator.go", Meaning: true, Limit: 30}, tt.search.req)
			assert.Zero(t, tt.search.deadline, "a search answers from what is indexed, so it has no deadline")
			i := slices.Index(args, "-candidates")
			if tt.wantArgs == "" {
				assert.Equal(t, -1, i, "%v", args)
				return
			}
			require.Greater(t, i, 0, "%v", args)
			assert.Equal(t, tt.wantArgs, args[i+1])
		})
	}
}

func TestRecallerLogsInjectedMemories(t *testing.T) {
	db := storagestub.NewInMemoryService()
	log, err := NewRecallLog(db)
	require.NoError(t, err)
	exec := &mockExecutor{
		startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
			if slices.Contains(cmd.Args, "nothing") {
				cmd.Watcher.WatchProcess() <- nil
				return 0, nil
			}
			_, _ = io.WriteString(cmd.Stdout, "[mem-2] (bug-fix) Two\n[mem-1] (go-idiom) One\n")
			cmd.Watcher.WatchProcess() <- nil
			return 0, nil
		},
	}
	r := NewRecaller(&dirFileSystem{}, exec, memoryDir(t), "", nil, log)
	ctx := agent.WithDialogueID(context.Background(), "d1")
	before := time.Now()

	_, err = r.Recall(ctx, nil, "fix the bug", "")
	require.NoError(t, err)
	_, err = r.Recall(ctx, nil, "nothing", "")
	require.NoError(t, err)

	entries, err := log.Since(context.Background(), time.Time{})
	require.NoError(t, err)
	require.Len(t, entries, 1, "a message that recalls nothing is not logged")
	assert.Equal(t, "d1", entries[0].DialogueID)
	assert.Equal(t, "fix the bug", entries[0].Task)
	assert.Equal(t, []string{"mem-2", "mem-1"}, entries[0].Memories)
	assert.False(t, entries[0].At.Before(before))
}

func TestRecallerReachesEveryCheckoutOfTheRepository(t *testing.T) {
	tmp := t.TempDir()
	worktrees := filepath.Join(tmp, "data", "worktrees")
	checkout := filepath.Join(tmp, "src", "rune")
	// Worktrees go where Rune's worktreenew alias puts them; one sits
	// elsewhere, as a worktree added by hand would.
	worktree := reviewcheckout.WorktreeDir(filepath.Dir(worktrees), filepath.Join(checkout, ".git"), "RUNE-1")
	runeWorktrees := filepath.Dir(worktree)
	elsewhere := filepath.Join(tmp, "elsewhere", "RUNE-2")
	gone := filepath.Join(runeWorktrees, "gone")
	// ox has no worktree left, but memories may be scoped to those removed.
	ox := filepath.Join(tmp, "src", "ox")
	oxWorktrees := filepath.Dir(reviewcheckout.WorktreeDir(filepath.Dir(worktrees), filepath.Join(ox, ".git"), "OX-1"))
	bare := filepath.Join(tmp, "src", "bare.git")
	feature := reviewcheckout.WorktreeDir(filepath.Dir(worktrees), bare, "feature")
	submodule := filepath.Join(tmp, "src", "super", "lib")
	submoduleWorktrees := filepath.Dir(reviewcheckout.WorktreeDir(filepath.Dir(worktrees), filepath.Join(tmp, "src", "super", ".git", "modules", "lib"), "x"))
	rel := func(p string) string { return strings.TrimPrefix(p, tmp+string(filepath.Separator)) }
	for name, content := range map[string]string{
		"src/rune/.git/HEAD": "ref: refs/heads/main\n",
		"src/rune/.git/config": "[core]\n\tbare = false\n" +
			"[remote \"origin\"]\n\turl = git@github.com:unstablebuild/rune.git\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n" +
			"[remote \"backup\"]\n\turl = git@code-2.unstable.build:go-tui\n" +
			"[Remote \"fork\"]\n\tURL = https://github.com/someone/Rune/\n" +
			"[branch \"main\"]\n\tremote = origin\n\turl = not-a-remote\n",
		"src/rune/.git/worktrees/RUNE-1/commondir": "../..\n",
		"src/rune/.git/worktrees/RUNE-1/gitdir":    filepath.Join(worktree, ".git") + "\n",
		"src/rune/.git/worktrees/RUNE-2/commondir": "../..\n",
		"src/rune/.git/worktrees/RUNE-2/gitdir":    filepath.Join(elsewhere, ".git") + "\n",
		rel(worktree) + "/.git":                    "gitdir: " + filepath.Join(checkout, ".git", "worktrees", "RUNE-1") + "\n",
		rel(elsewhere) + "/.git":                   "gitdir: ../../src/rune/.git/worktrees/RUNE-2\n",
		rel(gone) + "/.git":                        "gitdir: " + filepath.Join(checkout, ".git", "worktrees", "gone") + "\n",
		"src/ox/.git/HEAD":                         "ref: refs/heads/main\n",
		"src/bare.git/HEAD":                        "ref: refs/heads/main\n",
		"src/bare.git/worktrees/feature/commondir": "../..\n",
		"src/bare.git/worktrees/feature/gitdir":    filepath.Join(feature, ".git") + "\n",
		rel(feature) + "/.git":                     "gitdir: " + filepath.Join(bare, "worktrees", "feature") + "\n",
		"src/super/.git/modules/lib/HEAD":          "ref: refs/heads/main\n",
		"src/super/lib/.git":                       "gitdir: ../.git/modules/lib\n",
		"src/plain/README.md":                      "not a repository\n",
	} {
		p := filepath.Join(tmp, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}

	tests := []struct {
		name      string
		root      string
		worktrees string   // where Rune adds worktrees, "" when unknown
		version   string   // of the memory module, "6" when empty
		want      []string // the -workspaces value, nil for none
		repos     []string // the -repos value, nil for none
	}{
		{"worktree", worktree, worktrees, "", []string{worktree, checkout, runeWorktrees, elsewhere}, []string{"rune", "go-tui"}},
		{"worktree elsewhere with a relative gitdir", elsewhere, worktrees, "", []string{elsewhere, checkout, runeWorktrees}, []string{"rune", "go-tui"}},
		{"main checkout", checkout, worktrees, "", []string{checkout, runeWorktrees, elsewhere}, []string{"rune", "go-tui"}},
		{"main checkout whose worktrees are all removed", ox, worktrees, "", []string{ox, oxWorktrees}, []string{"ox"}},
		{"main checkout, not knowing where Rune adds worktrees", checkout, "", "", []string{checkout, worktree, elsewhere}, []string{"rune", "go-tui"}},
		{"memory module whose engine reads no repos", checkout, worktrees, "5", []string{checkout, runeWorktrees, elsewhere}, nil},
		{"worktree of a bare repository", feature, worktrees, "", []string{feature, filepath.Dir(feature)}, []string{"bare"}},
		{"submodule", submodule, worktrees, "", []string{submodule, submoduleWorktrees}, []string{"lib"}},
		{"worktree whose git directory is gone", gone, worktrees, "", nil, nil},
		{"not a repository", filepath.Join(tmp, "src", "plain"), worktrees, "", nil, nil},
		{"no workspace", "", worktrees, "", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var args []string
			exec := &mockExecutor{
				startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
					args = cmd.Args
					cmd.Watcher.WatchProcess() <- nil
					return 0, nil
				},
			}
			dir := memoryDir(t)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "version"), []byte(cmp.Or(tt.version, "6")+"\n"), 0o644))
			_, err := NewRecaller(&dirFileSystem{}, exec, dir, tt.worktrees, nil, nil).
				Recall(context.Background(), nil, "fix the deadlock", tt.root)
			require.NoError(t, err)

			for flag, want := range map[string][]string{"-workspaces": tt.want, "-repos": tt.repos} {
				i := slices.Index(args, flag)
				if want == nil {
					assert.Equal(t, -1, i, "%s in %v", flag, args)
					continue
				}
				require.Greater(t, i, 0, "%s in %v", flag, args)
				assert.Equal(t, want, strings.Split(args[i+1], ","), flag)
			}
		})
	}
}

// fakeMemorySearch answers SearchDirectory with paths, or err.
type fakeMemorySearch struct {
	searchapi.Searcher
	paths    []string
	status   searchapi.SemanticStatus
	err      error
	dir      searchapi.Directory
	req      searchapi.SemanticRequest
	deadline time.Time
}

func (f *fakeMemorySearch) SearchDirectory(ctx context.Context, dir searchapi.Directory, req searchapi.SemanticRequest) (
	sdkiterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error,
) {
	f.dir, f.req = dir, req
	f.deadline, _ = ctx.Deadline()
	if f.err != nil {
		return nil, searchapi.SemanticStatus{}, f.err
	}
	var results []searchapi.SemanticResult
	for _, p := range f.paths {
		results = append(results, searchapi.SemanticResult{Path: p, Segment: "memory"})
	}
	return sdkiterator.FromSlice(results), f.status, nil
}

// dirFileSystem reads the real file system.
type dirFileSystem struct{ stubFileSystem }

func (*dirFileSystem) Stat(path string) (os.FileInfo, error) { return os.Stat(path) }
func (*dirFileSystem) OpenFile(path string, flag int, mode os.FileMode) (workspaceapi.File, error) {
	return os.OpenFile(path, flag, mode)
}
func (*dirFileSystem) ReadDir(path string) ([]os.DirEntry, error) { return os.ReadDir(path) }

// memoryDir returns a memory module with the memories alpha-one and
// beta-two.
func memoryDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range map[string]string{
		"go.mod":       "module memories\n",
		"alpha_one.go": memorySource("AlphaOne", "alpha-one"),
		"beta_two.go":  memorySource("BetaTwo", "beta-two"),
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644))
	}
	return dir
}

func memorySource(typ, id string) string {
	return fmt.Sprintf(`package main

type %[1]s struct{}

func (%[1]s) ID() string      { return %[2]q }
func (%[1]s) Content() string { return "content of %[2]s" }
func (%[1]s) goIdiom()        {}

func init() { Register(%[1]s{}) }
`, typ, id)
}
