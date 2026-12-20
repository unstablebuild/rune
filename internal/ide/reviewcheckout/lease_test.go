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

package reviewcheckout

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/testgit"
	"unstable.build/rune/internal/workspace"
)

const refs12 = "refs/rune/reviews/12/"

// leaseRepo is a clone of a PullFixture on main that fetched #12.
type leaseRepo struct {
	f   *testgit.PullFixture
	dir string
	co  vctrl.Checkout
	fs  workspaceapi.FileSystem
}

func newLeaseRepo(t *testing.T) *leaseRepo {
	t.Helper()
	f := testgit.NewPullFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	dir := filepath.Join(root, "widget")
	f.Clone(t, dir)
	r := &leaseRepo{f: f, dir: dir}
	r.co, r.fs = checkoutOf(t, dir)
	require.NoError(t, r.co.Fetch(context.Background(), "origin", "+refs/pull/12/head:"+refs12+"head"))
	return r
}

func checkoutOf(t *testing.T, dir string) (vctrl.Checkout, workspaceapi.FileSystem) {
	t.Helper()
	uri, err := workspaceapi.ParseURI("file://" + dir)
	require.NoError(t, err)
	scheme, err := workspace.NewFileScheme(context.Background(), config.NopConfig(), uri)
	require.NoError(t, err)
	return vctrl.NewGitCheckout(uri, testExecutor(t), scheme), scheme
}

func testExecutor(t *testing.T) workspaceapi.Executor {
	return testgit.NewExecutor(t)
}

func (r *leaseRepo) take(t *testing.T, stash bool) *Lease {
	t.Helper()
	l, err := Take(context.Background(), r.co, r.fs, "https://github.com/acme/widget/pull/12", "#12", r.f.Head, refs12, stash)
	require.NoError(t, err)
	return l
}

func (r *leaseRepo) state(t *testing.T) vctrl.CheckoutState {
	t.Helper()
	s, err := r.co.State(context.Background())
	require.NoError(t, err)
	return s
}

func (r *leaseRepo) write(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(r.dir, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

func (r *leaseRepo) read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, rel))
	require.NoError(t, err)
	return string(b)
}

func (r *leaseRepo) git(t *testing.T, args ...string) string {
	t.Helper()
	return strings.TrimSpace(string(testgit.Run(t, r.dir, args...)))
}

func TestTakeChecksOutTheHead(t *testing.T) {
	r := newLeaseRepo(t)
	r.write(t, "alpha.txt", "mine\n")
	r.write(t, "feature.txt", "an untracked file the pull request adds\n")
	r.write(t, "notes.txt", "an untracked file of mine\n")
	l := r.take(t, true)

	s := r.state(t)
	assert.Equal(t, r.f.Head, s.Head)
	assert.Empty(t, s.Branch)
	assert.Empty(t, s.Changed)
	assert.Equal(t, []string{"notes.txt"}, s.Untracked)
	assert.Equal(t, "f1\n", r.read(t, "feature.txt"))
	assert.NotEmpty(t, l.Stash)
	assert.Equal(t, "stash@{0}: On main: rune: before reviewing #12", r.git(t, "stash", "list"))

	got, ok, err := Leftover(context.Background(), r.co, r.fs)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, Record{
		Target: "https://github.com/acme/widget/pull/12", Label: "#12", Branch: "main", Commit: r.f.Main,
		Head: r.f.Head, Stash: l.Stash, Refs: refs12,
	}, got.Record)
}

func TestTakeOverALeftoverFails(t *testing.T) {
	r := newLeaseRepo(t)
	r.take(t, false)
	_, err := Take(context.Background(), r.co, r.fs, "#13", "#13", r.f.Collide, "refs/rune/reviews/13/", false)
	assert.EqualError(t, err, "This checkout is still at #12 from an unfinished review: run diffview restore to put it back first.")
	assert.Equal(t, r.f.Head, r.state(t).Head)
}

func TestTakeThatFailsPutsTheStashBack(t *testing.T) {
	r := newLeaseRepo(t)
	r.write(t, "alpha.txt", "mine\n")
	r.write(t, "feature.txt/inside.txt", "a directory where the pull request has a file\n")
	_, err := Take(context.Background(), r.co, r.fs, "#12", "#12", r.f.Head, refs12, true)
	require.Error(t, err)

	s := r.state(t)
	assert.Equal(t, r.f.Main, s.Head)
	assert.Equal(t, "main", s.Branch)
	assert.Equal(t, "mine\n", r.read(t, "alpha.txt"))
	assert.Empty(t, r.git(t, "stash", "list"))
	_, ok, err := Leftover(context.Background(), r.co, r.fs)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestLeaseRelease(t *testing.T) {
	tests := []struct {
		name string
		// before runs before Take, and during between Take and Release.
		before, during func(t *testing.T, r *leaseRepo)
		stash          bool
		// reopen releases a lease Leftover finds, as after a crash.
		reopen     bool
		want       string
		wantBranch string
		// wantHead is the commit HEAD ends at, the head of the review when
		// empty and the checkout stays.
		wantHead   func(t *testing.T, r *leaseRepo) string
		wantRecord bool
		wantStash  bool
		check      func(t *testing.T, r *leaseRepo)
	}{
		{
			name: "untouched on a branch", want: "Back on main.", wantBranch: "main",
			wantHead: func(_ *testing.T, r *leaseRepo) string { return r.f.Main },
		},
		{
			name:   "untouched detached",
			before: func(t *testing.T, r *leaseRepo) { r.git(t, "checkout", "-q", "--detach", r.f.Base) },
			want:   "Back on %base.", wantHead: func(_ *testing.T, r *leaseRepo) string { return r.f.Base },
		},
		{
			name:   "stashed",
			before: func(t *testing.T, r *leaseRepo) { r.write(t, "alpha.txt", "mine\n") },
			stash:  true, want: "Back on main, with your changes.", wantBranch: "main",
			wantHead: func(_ *testing.T, r *leaseRepo) string { return r.f.Main },
			check:    func(t *testing.T, r *leaseRepo) { assert.Equal(t, "mine\n", r.read(t, "alpha.txt")) },
		},
		{
			name: "committed during the review",
			during: func(t *testing.T, r *leaseRepo) {
				r.write(t, "alpha.txt", "fixed\n")
				r.git(t, "commit", "-q", "-am", "fix during the review")
			},
			want:       "The checkout stays at #12 because it changed during the review: run diffview restore to put main back.",
			wantHead:   func(t *testing.T, r *leaseRepo) string { return r.git(t, "rev-parse", "HEAD") },
			wantRecord: true,
		},
		{
			name:   "edited during the review",
			before: func(t *testing.T, r *leaseRepo) { r.write(t, "beta.txt", "mine\n") },
			stash:  true,
			during: func(t *testing.T, r *leaseRepo) { r.write(t, "alpha.txt", "edited\n") },
			want: "The checkout stays at #12 because it changed during the review: run diffview restore to put main back. " +
				"Your earlier changes are in the stash «rune: before reviewing #12».",
			wantHead:   func(_ *testing.T, r *leaseRepo) string { return r.f.Head },
			wantRecord: true, wantStash: true,
		},
		{
			name:   "the branch is checked out in another worktree",
			before: func(t *testing.T, r *leaseRepo) { r.write(t, "alpha.txt", "mine\n") },
			stash:  true,
			during: func(t *testing.T, r *leaseRepo) {
				r.git(t, "worktree", "add", "-q", filepath.Join(filepath.Dir(r.dir), "other"), "main")
			},
			want: "The checkout stays at #12 because main is checked out in %other. " +
				"Your earlier changes are in the stash «rune: before reviewing #12».",
			wantHead:   func(_ *testing.T, r *leaseRepo) string { return r.f.Head },
			wantRecord: true, wantStash: true,
		},
		{
			name:   "the branch moved on from the stash",
			before: func(t *testing.T, r *leaseRepo) { r.write(t, "alpha.txt", "mine\n") },
			stash:  true,
			during: func(t *testing.T, r *leaseRepo) {
				r.git(t, "update-ref", "refs/heads/main", r.f.Base)
			},
			want:       "Back on main, but your earlier changes don't apply to it: they're in the stash «rune: before reviewing #12».",
			wantBranch: "main", wantHead: func(_ *testing.T, r *leaseRepo) string { return r.f.Base }, wantStash: true,
		},
		{
			name:   "a lease Rune quit before releasing",
			before: func(t *testing.T, r *leaseRepo) { r.write(t, "alpha.txt", "mine\n") },
			stash:  true, reopen: true, want: "Back on main, with your changes.", wantBranch: "main",
			wantHead: func(_ *testing.T, r *leaseRepo) string { return r.f.Main },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newLeaseRepo(t)
			if tt.before != nil {
				tt.before(t, r)
			}
			l := r.take(t, tt.stash)
			if tt.during != nil {
				tt.during(t, r)
			}
			if tt.reopen {
				var ok bool
				var err error
				co, fs := checkoutOf(t, r.dir)
				l, ok, err = Leftover(context.Background(), co, fs)
				require.NoError(t, err)
				require.True(t, ok)
			}
			got, err := l.Release(context.Background())
			require.NoError(t, err)
			want := strings.NewReplacer("%base", r.f.Base[:7], "%other", filepath.Join(filepath.Dir(r.dir), "other")).Replace(tt.want)
			assert.Equal(t, want, got)

			s := r.state(t)
			assert.Equal(t, tt.wantBranch, s.Branch)
			assert.Equal(t, tt.wantHead(t, r), s.Head)
			_, ok, err := Leftover(context.Background(), r.co, r.fs)
			require.NoError(t, err)
			assert.Equal(t, tt.wantRecord, ok)
			assert.Equal(t, tt.wantRecord, r.git(t, "for-each-ref", refs12) != "", "the refs go with the record")
			assert.Equal(t, tt.wantStash, r.git(t, "stash", "list") != "")
			if tt.check != nil {
				tt.check(t, r)
			}
		})
	}
}

func TestLeaseRestore(t *testing.T) {
	ctx := context.Background()
	t.Run("after commits made during the review", func(t *testing.T) {
		r := newLeaseRepo(t)
		l := r.take(t, false)
		r.write(t, "alpha.txt", "fixed\n")
		r.git(t, "commit", "-q", "-am", "fix during the review")
		fix := r.git(t, "rev-parse", "HEAD")
		got, err := l.Restore(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Back on main. The commits you made during the review are at "+fix[:7]+".", got)
		assert.Equal(t, "main", r.state(t).Branch)
	})
	t.Run("with changes", func(t *testing.T) {
		r := newLeaseRepo(t)
		l := r.take(t, false)
		r.write(t, "alpha.txt", "edited\n")
		got, err := l.Restore(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Commit or stash your changes, then run diffview restore to put main back.", got)
		assert.Equal(t, r.f.Head, r.state(t).Head)
		_, ok, err := Leftover(ctx, r.co, r.fs)
		require.NoError(t, err)
		assert.True(t, ok)
	})
	t.Run("a checkout that moved on", func(t *testing.T) {
		r := newLeaseRepo(t)
		r.write(t, "alpha.txt", "mine\n")
		l := r.take(t, true)
		r.git(t, "checkout", "-q", "-b", "elsewhere", r.f.Base)
		got, err := l.Restore(ctx)
		require.NoError(t, err)
		assert.Equal(t, "The checkout moved on since the review of #12: there's nothing to put back. "+
			"Your earlier changes are in the stash «rune: before reviewing #12».", got)
		s := r.state(t)
		assert.Equal(t, "elsewhere", s.Branch)
		assert.Equal(t, r.f.Base, s.Head)
		_, ok, err := Leftover(ctx, r.co, r.fs)
		require.NoError(t, err)
		assert.False(t, ok)
		assert.NotEmpty(t, r.git(t, "stash", "list"))
	})
}
