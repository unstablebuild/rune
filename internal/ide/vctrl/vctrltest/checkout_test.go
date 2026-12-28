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

//go:build e2e

package vctrltest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/fakegit"
	"unstable.build/rune/internal/ide/vctrl/testgit"
	"unstable.build/rune/internal/workspace"
)

func newCheckout(t *testing.T, dir string) vctrl.Checkout {
	t.Helper()
	uri, err := workspaceapi.ParseURI("file://" + dir)
	require.NoError(t, err)
	scheme, err := workspace.NewFileScheme(context.Background(), config.NopConfig(), uri)
	require.NoError(t, err)
	return vctrl.NewGitCheckout(uri, testgit.NewExecutor(t), scheme)
}

// cloneFixture clones a PullFixture into a canonical temp directory.
func cloneFixture(t *testing.T) (*testgit.PullFixture, string) {
	t.Helper()
	f := testgit.NewPullFixture(t)
	dir := filepath.Join(canonicalTempDir(t), "widget")
	f.Clone(t, dir)
	return f, dir
}

func TestCheckoutState(t *testing.T) {
	f := testgit.NewPullFixture(t)
	tests := []struct {
		name  string
		setup func(t *testing.T, repo string)
		// at is the directory of the workspace, relative to the clone.
		at   string
		want func(repo string) vctrl.CheckoutState
	}{
		{
			name: "clean",
			want: func(repo string) vctrl.CheckoutState { return vctrl.CheckoutState{Head: f.Main, Branch: "main"} },
		},
		{
			name:  "a tracked change",
			setup: func(t *testing.T, repo string) { writeFile(t, repo, "alpha.txt", "changed\n") },
			want: func(string) vctrl.CheckoutState {
				return vctrl.CheckoutState{Head: f.Main, Branch: "main", Changed: []string{"alpha.txt"}}
			},
		},
		{
			name: "a staged change only",
			setup: func(t *testing.T, repo string) {
				writeFile(t, repo, "new.txt", "staged\n")
				testgit.Run(t, repo, "add", "new.txt")
			},
			want: func(string) vctrl.CheckoutState {
				return vctrl.CheckoutState{Head: f.Main, Branch: "main", Changed: []string{"new.txt"}}
			},
		},
		{
			name:  "untracked",
			setup: func(t *testing.T, repo string) { writeFile(t, repo, "dir/notes.txt", "mine\n") },
			want: func(string) vctrl.CheckoutState {
				return vctrl.CheckoutState{Head: f.Main, Branch: "main", Untracked: []string{"dir/notes.txt"}}
			},
		},
		{
			name: "a merge",
			setup: func(t *testing.T, repo string) {
				testgit.Run(t, repo, "fetch", "-q", "origin", "refs/pull/12/head:fix")
				writeFile(t, repo, "alpha.txt", "a1\nmain\na3\n")
				testgit.Run(t, repo, "commit", "-q", "-am", "conflict")
				_ = testgit.Command(t, repo, "merge", "fix").Run()
			},
			want: func(repo string) vctrl.CheckoutState {
				return vctrl.CheckoutState{
					Head: revParse(t, repo, "HEAD"), Branch: "main",
					Changed: []string{"alpha.txt", "feature.txt"}, Operation: vctrl.OpMerge,
				}
			},
		},
		{
			name: "a rebase that stopped",
			setup: func(t *testing.T, repo string) {
				testgit.Run(t, repo, "fetch", "-q", "origin", "refs/pull/12/head:fix")
				writeFile(t, repo, "alpha.txt", "a1\nmain\na3\n")
				testgit.Run(t, repo, "commit", "-q", "-am", "conflict")
				_ = testgit.Command(t, repo, "rebase", "--merge", "fix").Run()
			},
			want: func(string) vctrl.CheckoutState { return vctrl.CheckoutState{Operation: vctrl.OpRebase} },
		},
		{
			name: "an applied rebase that stopped",
			setup: func(t *testing.T, repo string) {
				testgit.Run(t, repo, "fetch", "-q", "origin", "refs/pull/12/head:fix")
				writeFile(t, repo, "alpha.txt", "a1\nmain\na3\n")
				testgit.Run(t, repo, "commit", "-q", "-am", "conflict")
				_ = testgit.Command(t, repo, "rebase", "--apply", "fix").Run()
			},
			want: func(string) vctrl.CheckoutState { return vctrl.CheckoutState{Operation: vctrl.OpRebase} },
		},
		{
			name: "a cherry-pick",
			setup: func(t *testing.T, repo string) {
				testgit.Run(t, repo, "fetch", "-q", "origin", "refs/pull/12/head:fix")
				writeFile(t, repo, "alpha.txt", "a1\nmain\na3\n")
				testgit.Run(t, repo, "commit", "-q", "-am", "conflict")
				_ = testgit.Command(t, repo, "cherry-pick", "fix").Run()
			},
			want: func(string) vctrl.CheckoutState { return vctrl.CheckoutState{Operation: vctrl.OpCherryPick} },
		},
		{
			name: "a revert",
			setup: func(t *testing.T, repo string) {
				writeFile(t, repo, "beta.txt", "b2\n")
				testgit.Run(t, repo, "commit", "-q", "-am", "conflict")
				_ = testgit.Command(t, repo, "revert", "--no-edit", "HEAD~1").Run()
			},
			want: func(string) vctrl.CheckoutState { return vctrl.CheckoutState{Operation: vctrl.OpRevert} },
		},
		{
			name:  "a bisect",
			setup: func(t *testing.T, repo string) { testgit.Run(t, repo, "bisect", "start") },
			want: func(string) vctrl.CheckoutState {
				return vctrl.CheckoutState{Head: f.Main, Branch: "main", Operation: vctrl.OpBisect}
			},
		},
		{
			name:  "detached",
			setup: func(t *testing.T, repo string) { testgit.Run(t, repo, "checkout", "-q", "--detach", "HEAD~1") },
			want:  func(string) vctrl.CheckoutState { return vctrl.CheckoutState{Head: f.Base} },
		},
		{
			name:  "unborn",
			setup: func(t *testing.T, repo string) { testgit.Run(t, repo, "checkout", "-q", "--orphan", "fresh") },
			want: func(string) vctrl.CheckoutState {
				return vctrl.CheckoutState{Branch: "fresh", Changed: []string{"README.md", "alpha.txt", "beta.txt"}}
			},
		},
		{
			name: "a subdirectory",
			setup: func(t *testing.T, repo string) {
				writeFile(t, repo, "sub/x.txt", "x\n")
				testgit.Run(t, repo, "add", "sub")
				testgit.Run(t, repo, "commit", "-q", "-m", "sub")
				writeFile(t, repo, "alpha.txt", "changed\n")
			},
			at: "sub",
			want: func(repo string) vctrl.CheckoutState {
				return vctrl.CheckoutState{Branch: "main", Changed: []string{"alpha.txt"}}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := filepath.Join(canonicalTempDir(t), "widget")
			f.Clone(t, repo)
			if tt.setup != nil {
				tt.setup(t, repo)
			}
			got, err := newCheckout(t, filepath.Join(repo, tt.at)).State(context.Background())
			require.NoError(t, err)
			want := tt.want(repo)
			assert.Equal(t, repo, got.Root)
			assert.Equal(t, filepath.Join(repo, ".git"), got.GitDir)
			assert.Equal(t, filepath.Join(repo, ".git"), filepath.Clean(got.CommonDir))
			assert.Equal(t, want.Operation, got.Operation)
			if want.Operation == vctrl.OpRebase || want.Operation == vctrl.OpCherryPick || want.Operation == vctrl.OpRevert {
				return
			}
			if tt.name != "a subdirectory" {
				assert.Equal(t, want.Head, got.Head)
			}
			assert.Equal(t, want.Branch, got.Branch)
			assert.Equal(t, want.Changed, got.Changed)
			assert.Equal(t, want.Untracked, got.Untracked)
			assert.Equal(t, len(got.Changed) > 0, got.Dirty())
		})
	}
}

func TestCheckoutStateOfALinkedWorktree(t *testing.T) {
	f, repo := cloneFixture(t)
	co := newCheckout(t, repo)
	wt, err := co.AddWorktree(context.Background(), filepath.Join(filepath.Dir(repo), "worktrees", "pr-12"), f.Main)
	require.NoError(t, err)
	got, err := newCheckout(t, wt).State(context.Background())
	require.NoError(t, err)
	assert.Equal(t, wt, got.Root)
	assert.Equal(t, filepath.Join(repo, ".git", "worktrees", "pr-12"), got.GitDir)
	assert.Equal(t, filepath.Join(repo, ".git"), filepath.Clean(got.CommonDir))
	assert.Equal(t, f.Main, got.Head)
	assert.Empty(t, got.Branch)
}

func TestCheckoutRemotes(t *testing.T) {
	f, repo := cloneFixture(t)
	testgit.Run(t, repo, "remote", "add", "fork", f.ForkURL)
	got, err := newCheckout(t, repo).Remotes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []vctrl.GitRemote{{Name: "fork", URL: f.ForkURL}, {Name: "origin", URL: f.URL}}, got)

	t.Run("of a partial clone", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "partial")
		testgit.Run(t, filepath.Dir(dir), "clone", "-q", "--filter=blob:none", "--no-checkout", f.URL, dir)
		got, err := newCheckout(t, dir).Remotes(context.Background())
		require.NoError(t, err)
		assert.Equal(t, []vctrl.GitRemote{{Name: "origin", URL: f.URL}}, got)
	})
}

func TestCheckoutFetch(t *testing.T) {
	ctx := context.Background()
	t.Run("a pull request into a private ref", func(t *testing.T) {
		f, repo := cloneFixture(t)
		co := newCheckout(t, repo)
		require.False(t, co.HasCommit(ctx, f.Head))
		require.NoError(t, co.Fetch(ctx, "origin", "+refs/pull/12/head:refs/rune/reviews/12/head",
			"+refs/heads/main:refs/rune/reviews/12/base"))
		assert.True(t, co.HasCommit(ctx, f.Head))
		got, err := co.Resolve(ctx, "refs/rune/reviews/12/head")
		require.NoError(t, err)
		assert.Equal(t, f.Head, got)
		assert.Empty(t, strings.TrimSpace(string(testgit.Run(t, repo, "branch", "--list", "fix"))), "no branch is made")
	})
	t.Run("by URL with no remote added", func(t *testing.T) {
		f, repo := cloneFixture(t)
		co := newCheckout(t, repo)
		require.NoError(t, co.Fetch(ctx, f.ForkURL, "+refs/heads/topic:refs/rune/reviews/14/head"))
		assert.True(t, co.HasCommit(ctx, f.ForkHead))
		assert.Equal(t, "origin\n", string(testgit.Run(t, repo, "remote")))
	})
	t.Run("a shallow repository", func(t *testing.T) {
		f := testgit.NewPullFixture(t)
		repo := filepath.Join(canonicalTempDir(t), "widget")
		testgit.Run(t, filepath.Dir(repo), "clone", "-q", "--depth=1", f.URL, repo)
		co := newCheckout(t, repo)
		s, err := co.State(ctx)
		require.NoError(t, err)
		require.True(t, s.Shallow)
		require.False(t, co.HasCommit(ctx, f.Base))
		require.NoError(t, co.Deepen(ctx, "origin", 1, "+refs/heads/main:refs/remotes/origin/main"))
		assert.True(t, co.HasCommit(ctx, f.Base), "deepened to the parent of main")
		require.NoError(t, co.Fetch(ctx, "origin", "+refs/pull/12/head:refs/rune/reviews/12/head"))
		assert.True(t, co.HasCommit(ctx, f.Head))
		require.NoError(t, co.Deepen(ctx, "origin", 0))
		s, err = co.State(ctx)
		require.NoError(t, err)
		assert.False(t, s.Shallow)
	})
	t.Run("the merge base of a shallow repository", func(t *testing.T) {
		f := testgit.NewPullFixture(t)
		repo := filepath.Join(canonicalTempDir(t), "widget")
		testgit.Run(t, filepath.Dir(repo), "clone", "-q", "--depth=1", f.URL, repo)
		co := newCheckout(t, repo)
		require.NoError(t, co.Fetch(ctx, "origin", "+refs/pull/12/head:refs/rune/reviews/12/head"))
		_, err := co.MergeBase(ctx, "main", "refs/rune/reviews/12/head")
		require.Error(t, err, "the history back to the base isn't there")
		require.NoError(t, co.Deepen(ctx, "origin", 1, "+refs/heads/main:refs/remotes/origin/main"))
		got, err := co.MergeBase(ctx, "main", "refs/rune/reviews/12/head")
		require.NoError(t, err)
		assert.Equal(t, f.Base, got)
	})
	t.Run("credentials it can't ask for fail at once", func(t *testing.T) {
		_, repo := cloneFixture(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("WWW-Authenticate", `Basic realm="widget"`)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		t.Cleanup(srv.Close)
		err := newCheckout(t, repo).Fetch(ctx, srv.URL+"/acme/widget.git", "refs/pull/12/head")
		var ge *vctrl.GitError
		require.ErrorAs(t, err, &ge)
		assert.Contains(t, ge.Stderr, "terminal prompts disabled")
	})
	t.Run("an option for a remote", func(t *testing.T) {
		_, repo := cloneFixture(t)
		assert.EqualError(t, newCheckout(t, repo).Fetch(ctx, "--upload-pack=touch x"), `invalid revision "--upload-pack=touch x"`)
	})
}

// hookedRepo is a clone whose core.hooksPath runs hooks that leave a mark
// in the file it returns.
func hookedRepo(t *testing.T) (*testgit.PullFixture, string, string) {
	t.Helper()
	f, repo := cloneFixture(t)
	hooks := filepath.Join(filepath.Dir(repo), "hooks")
	mark := filepath.Join(filepath.Dir(repo), "hooked")
	for _, h := range []string{"post-checkout", "reference-transaction", "pre-auto-gc", "post-rewrite"} {
		writeFile(t, hooks, h, "#!/bin/sh\necho "+h+" >> "+mark+"\n")
		require.NoError(t, os.Chmod(filepath.Join(hooks, h), 0o755))
	}
	testgit.Run(t, repo, "config", "core.hooksPath", hooks)
	return f, repo, mark
}

func TestCheckoutDetachStashAndPop(t *testing.T) {
	ctx := context.Background()
	t.Run("detaches and switches back without running hooks", func(t *testing.T) {
		f, repo, mark := hookedRepo(t)
		co := newCheckout(t, repo)
		require.NoError(t, co.Fetch(ctx, "origin", "+refs/pull/12/head:refs/rune/reviews/12/head"))
		require.NoError(t, co.Detach(ctx, f.Head))
		s, err := co.State(ctx)
		require.NoError(t, err)
		assert.Equal(t, f.Head, s.Head)
		assert.Empty(t, s.Branch)
		require.NoError(t, co.Switch(ctx, "main"))
		s, err = co.State(ctx)
		require.NoError(t, err)
		assert.Equal(t, "main", s.Branch)
		require.NoError(t, co.DeleteRefs(ctx, "refs/rune/reviews/12/"))
		assert.Empty(t, strings.TrimSpace(string(testgit.Run(t, repo, "for-each-ref", "refs/rune/"))))
		assert.NoFileExists(t, mark)

		testgit.Run(t, repo, "checkout", "-q", "--detach", "HEAD")
		assert.FileExists(t, mark, "the hooks of the fixture run for git itself")
	})
	t.Run("finds its stash by commit under others", func(t *testing.T) {
		_, repo, mark := hookedRepo(t)
		co := newCheckout(t, repo)
		writeFile(t, repo, "alpha.txt", "mine\n")
		writeFile(t, repo, "untracked.txt", "kept in place\n")
		ours, err := co.Stash(ctx, "rune: before reviewing #12", nil)
		require.NoError(t, err)
		require.NotEmpty(t, ours)
		assert.FileExists(t, filepath.Join(repo, "untracked.txt"), "an untracked file nothing overwrites stays")
		assert.NoFileExists(t, mark)
		writeFile(t, repo, "beta.txt", "theirs\n")
		testgit.Run(t, repo, "stash", "push", "-q", "-m", "another")
		require.NoError(t, os.Remove(mark))

		has, err := co.HasStash(ctx, ours)
		require.NoError(t, err)
		assert.True(t, has)
		require.NoError(t, co.PopStash(ctx, ours))
		assert.Equal(t, "mine\n", readFile(t, repo, "alpha.txt"))
		assert.Equal(t, "b1\n", readFile(t, repo, "beta.txt"))
		assert.Equal(t, "stash@{0}: On main: another\n", string(testgit.Run(t, repo, "stash", "list")))
		assert.ErrorIs(t, co.PopStash(ctx, ours), vctrl.ErrNoStash)
		assert.NoFileExists(t, mark)
	})
	t.Run("stashes the untracked files the checkout would overwrite", func(t *testing.T) {
		f, repo := cloneFixture(t)
		co := newCheckout(t, repo)
		require.NoError(t, co.Fetch(ctx, "origin", "+refs/pull/13/head:refs/rune/reviews/13/head"))
		writeFile(t, repo, "collide.txt", "mine\n")
		writeFile(t, repo, "other.txt", "mine too\n")
		assert.Error(t, co.Detach(ctx, f.Collide), "git refuses to overwrite an untracked file")

		s, err := co.State(ctx)
		require.NoError(t, err)
		overwritten, err := co.Tracked(ctx, f.Collide, s.Untracked)
		require.NoError(t, err)
		require.Equal(t, []string{"collide.txt"}, overwritten)
		stash, err := co.Stash(ctx, "rune: before reviewing #13", overwritten)
		require.NoError(t, err)
		require.NotEmpty(t, stash)
		assert.NoFileExists(t, filepath.Join(repo, "collide.txt"))
		assert.FileExists(t, filepath.Join(repo, "other.txt"))
		require.NoError(t, co.Detach(ctx, f.Collide))
		require.NoError(t, co.Switch(ctx, "main"))
		require.NoError(t, co.PopStash(ctx, stash))
		assert.Equal(t, "mine\n", readFile(t, repo, "collide.txt"))
	})
	t.Run("nothing to stash", func(t *testing.T) {
		_, repo := cloneFixture(t)
		got, err := newCheckout(t, repo).Stash(ctx, "rune", nil)
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("a pop that conflicts keeps the stash", func(t *testing.T) {
		_, repo := cloneFixture(t)
		co := newCheckout(t, repo)
		writeFile(t, repo, "alpha.txt", "mine\n")
		stash, err := co.Stash(ctx, "rune", nil)
		require.NoError(t, err)
		writeFile(t, repo, "alpha.txt", "committed meanwhile\n")
		testgit.Run(t, repo, "commit", "-q", "-am", "meanwhile")
		err = co.PopStash(ctx, stash)
		assert.ErrorIs(t, err, vctrl.ErrStashConflict)
		has, err := co.HasStash(ctx, stash)
		require.NoError(t, err)
		assert.True(t, has)
	})
}

func TestCheckoutAddWorktree(t *testing.T) {
	ctx := context.Background()
	f, repo, mark := hookedRepo(t)
	co := newCheckout(t, repo)
	dir := filepath.Join(filepath.Dir(repo), "worktrees", "widget-ab12", "pr-12")
	require.NoError(t, co.Fetch(ctx, "origin", "+refs/pull/12/head:refs/rune/reviews/12/head"))

	got, err := co.AddWorktree(ctx, dir, f.Head)
	require.NoError(t, err)
	assert.Equal(t, dir, got)
	s, err := newCheckout(t, got).State(ctx)
	require.NoError(t, err)
	assert.Equal(t, f.Head, s.Head)
	assert.Empty(t, s.Branch)
	assert.Equal(t, "f1\n", readFile(t, got, "feature.txt"))
	assert.NoFileExists(t, mark)

	require.NoError(t, os.RemoveAll(dir))
	got, err = co.AddWorktree(ctx, dir, f.Head)
	require.NoError(t, err)
	assert.Equal(t, dir, got, "the stale registration is pruned")

	other := filepath.Join(filepath.Dir(dir), "pr-13")
	writeFile(t, other, "notes.txt", "not a worktree\n")
	got, err = co.AddWorktree(ctx, other, f.Main)
	require.NoError(t, err)
	assert.Equal(t, other+"-2", got)

	wt, err := co.WorktreeOf(ctx, "main")
	require.NoError(t, err)
	assert.Empty(t, wt, "main is checked out here")
	testgit.Run(t, repo, "checkout", "-q", "--detach")
	testgit.Run(t, got, "checkout", "-q", "main")
	wt, err = co.WorktreeOf(ctx, "main")
	require.NoError(t, err)
	assert.Equal(t, got, wt)
}

func TestCheckoutSubmodules(t *testing.T) {
	ctx := context.Background()
	f := testgit.NewPullFixture(t)
	root := canonicalTempDir(t)
	lib := filepath.Join(root, "lib")
	testgit.Run(t, root, "init", "-q", "-b", "main", lib)
	writeFile(t, lib, "lib.txt", "v1\n")
	testgit.Run(t, lib, "add", "-A")
	testgit.Run(t, lib, "commit", "-q", "-m", "v1")
	v1 := strings.TrimSpace(string(testgit.Run(t, lib, "rev-parse", "HEAD")))
	writeFile(t, lib, "lib.txt", "v2\n")
	testgit.Run(t, lib, "commit", "-q", "-am", "v2")
	v2 := strings.TrimSpace(string(testgit.Run(t, lib, "rev-parse", "HEAD")))

	repo := filepath.Join(root, "widget")
	f.Clone(t, repo)
	testgit.Run(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "lib")
	testgit.Run(t, repo, "-C", "lib", "checkout", "-q", v1)
	testgit.Run(t, repo, "add", "lib")
	testgit.Run(t, repo, "commit", "-q", "-m", "lib at v1")
	atV1 := strings.TrimSpace(string(testgit.Run(t, repo, "rev-parse", "HEAD")))
	testgit.Run(t, repo, "-C", "lib", "checkout", "-q", v2)
	testgit.Run(t, repo, "add", "lib")
	testgit.Run(t, repo, "commit", "-q", "-m", "lib at v2")
	atV2 := strings.TrimSpace(string(testgit.Run(t, repo, "rev-parse", "HEAD")))
	writeFile(t, repo, ".gitmodules", readFile(t, repo, ".gitmodules")+"\n")
	testgit.Run(t, repo, "commit", "-q", "-am", "touch .gitmodules")
	touched := strings.TrimSpace(string(testgit.Run(t, repo, "rev-parse", "HEAD")))

	co := newCheckout(t, repo)
	changed, err := co.SubmodulesChanged(ctx, atV1, atV2)
	require.NoError(t, err)
	assert.False(t, changed)
	changed, err = co.SubmodulesChanged(ctx, atV2, touched)
	require.NoError(t, err)
	assert.True(t, changed)

	require.NoError(t, co.Detach(ctx, atV1))
	assert.Equal(t, "v2\n", readFile(t, repo, "lib/lib.txt"), "a checkout leaves the submodule as it was")
	require.NoError(t, co.UpdateSubmodules(ctx))
	assert.Equal(t, "v1\n", readFile(t, repo, "lib/lib.txt"))

	testgit.Run(t, repo, "submodule", "deinit", "-q", "-f", "lib")
	require.NoError(t, co.Detach(ctx, atV2))
	require.NoError(t, co.UpdateSubmodules(ctx))
	assert.NoFileExists(t, filepath.Join(repo, "lib", "lib.txt"), "a submodule not set up stays so")
}

func TestCheckoutLFSMissing(t *testing.T) {
	ctx := context.Background()
	_, repo := cloneFixture(t)
	co := newCheckout(t, repo)
	head := strings.TrimSpace(string(testgit.Run(t, repo, "rev-parse", "HEAD")))
	assert.False(t, co.LFSMissing(ctx, head))
	writeFile(t, repo, ".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n")
	testgit.Run(t, repo, "add", ".gitattributes")
	testgit.Run(t, repo, "commit", "-q", "-m", "lfs")
	head = strings.TrimSpace(string(testgit.Run(t, repo, "rev-parse", "HEAD")))
	_, lfsErr := exec.LookPath("git-lfs")
	assert.Equal(t, lfsErr != nil, co.LFSMissing(ctx, head))
}

func readFile(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, rel))
	require.NoError(t, err)
	return string(b)
}

// reviewSteps runs what reviews do on the clone in dir, whose worktrees
// open opens, and returns what each step gave, with names in place of
// the commits and of the directory holding dir.
func reviewSteps(
	t *testing.T, dir string, co vctrl.Checkout, revs vctrl.Revisions,
	open func(dir string) vctrl.Checkout, base, main, head string,
) []string {
	t.Helper()
	ctx := context.Background()
	const ref = "refs/rune/reviews/12/head"
	names := []string{base, "BASE", main, "MAIN", head, "HEAD12", filepath.Dir(dir), "$root"}
	var got []string
	record := func(step string, v any, err error) {
		outcome := "ok"
		switch {
		case errors.Is(err, vctrl.ErrNoStash):
			outcome = "no stash"
		case err != nil:
			outcome = "failed"
		}
		got = append(got, strings.NewReplacer(names...).Replace(fmt.Sprintf("%s: %s %+v", step, outcome, v)))
	}
	state := func(step string, co vctrl.Checkout) {
		s, err := co.State(ctx)
		record(step, s, err)
	}
	diff := func(step, spec string) {
		rng, err := revs.ParseRange(ctx, spec)
		record(step+" range", rng, err)
		if err != nil {
			return
		}
		files, err := revs.ChangedFiles(ctx, rng)
		record(step+" files", files, err)
		for _, f := range files {
			d, err := revs.RangeDiff(ctx, rng, f)
			for i := range d.Hunks {
				d.Hunks[i].Section = ""
			}
			record(step+" diff "+f.Path(), d, err)
		}
	}
	write := func(rel, content string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o644))
	}

	state("a clone", co)
	record("the head before a fetch", co.HasCommit(ctx, head), nil)
	record("a missing ref", nil, co.Fetch(ctx, "origin", "refs/pull/99/head"))
	record("fetch", nil, co.Fetch(ctx, "origin", "+refs/pull/12/head:"+ref))
	record("the head after a fetch", co.HasCommit(ctx, head), nil)
	mb, err := co.MergeBase(ctx, main, head)
	record("merge base", mb, err)
	record("ancestors", []bool{co.IsAncestor(ctx, base, head), co.IsAncestor(ctx, main, head)}, nil)
	tracked, err := co.Tracked(ctx, head, []string{"feature.txt", "beta.txt", "nope.txt"})
	record("tracked", tracked, err)
	diff("a pull request", "main..."+ref)
	diff("two dots", "main.."+ref)
	diff("against a revision", "main~1")
	diff("an unknown revision", "main...nope")
	for _, p := range []string{"alpha.txt", "nope.txt"} {
		content, err := revs.FileAt(ctx, head, p)
		record("file "+p, string(content), err)
	}

	write("alpha.txt", "mine\n")
	write("feature.txt", "untracked, and in the pull request\n")
	write("notes.txt", "untracked\n")
	state("changes", co)
	diff("the working tree", "")
	record("a checkout over changes", nil, co.Detach(ctx, head))
	state("after it", co)

	stash, err := co.Stash(ctx, "put aside", []string{"feature.txt"})
	require.NotEmpty(t, stash)
	names = append(names, stash, "STASH")
	record("stash", stash, err)
	state("stashed", co)
	parent, err := co.Resolve(ctx, stash+"^1")
	record("the parent of the stash", parent, err)
	record("detach", nil, co.Detach(ctx, head))
	state("detached", co)
	diff("checked out", "main...HEAD")
	record("alpha.txt", readFile(t, dir, "alpha.txt"), nil)
	record("switch", nil, co.Switch(ctx, "main"))
	record("pop", nil, co.PopStash(ctx, stash))
	state("popped", co)
	record("alpha.txt", readFile(t, dir, "alpha.txt"), nil)
	has, err := co.HasStash(ctx, stash)
	record("the stash is gone", has, err)
	record("pop again", nil, co.PopStash(ctx, stash))

	for range 2 {
		wt, err := co.AddWorktree(ctx, filepath.Join(filepath.Dir(dir), "wt"), head)
		record("add a worktree", wt, err)
		state("the worktree", open(wt))
		of, err := open(wt).WorktreeOf(ctx, "main")
		record("the worktree of main", of, err)
	}
	record("delete refs", nil, co.DeleteRefs(ctx, "refs/rune/reviews/12/"))
	id, err := co.Resolve(ctx, ref)
	record("a deleted ref", id, err)
	return got
}

func TestFakeGitMatchesGit(t *testing.T) {
	f, dir := cloneFixture(t)
	want := reviewSteps(t, dir, newCheckout(t, dir), setupGitRevisions(t, dir),
		func(dir string) vctrl.Checkout { return newCheckout(t, dir) }, f.Base, f.Main, f.Head)

	fake := fakegit.NewPullFixture()
	dir = filepath.Join(canonicalTempDir(t), "widget")
	_, err := fake.Clone(fake.URL, dir)
	require.NoError(t, err)
	at := func(dir string) workspaceapi.URI {
		uri, err := workspaceapi.ParseURI("file://" + dir)
		require.NoError(t, err)
		return uri
	}
	open := func(dir string) vctrl.Checkout { return fake.Checkout(at(dir), nil, nil) }
	got := reviewSteps(t, dir, open(dir), fake.Revisions(at(dir), nil, nil), open, fake.Base, fake.Main, fake.Head)

	assert.Equal(t, want, got)
}
