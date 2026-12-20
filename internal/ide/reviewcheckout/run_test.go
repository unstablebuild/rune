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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/testgit"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

func TestRunChecksOutInPlace(t *testing.T) {
	r := newLeaseRepo(t)
	env := newFakeEnv(t, r.dir)
	require.NoError(t, Run(context.Background(), env, fixturePull(r.f)))

	assert.Equal(t, []string{"quiet #12", "review " + r.f.Base + ".." + r.f.Head + " leased"}, env.calls)
	assert.Equal(t, []string{"origin"}, env.sources)
	assert.Equal(t, []string{"Fetching #12…", "Checking out #12…"}, env.progress)
	assert.Empty(t, env.asked)
	s := r.state(t)
	assert.Equal(t, r.f.Head, s.Head)
	assert.Empty(t, s.Branch)
	assert.Empty(t, r.git(t, "branch", "--list", "fix"), "no branch is made")
	assert.Equal(t, "origin", r.git(t, "remote"), "no remote is added")

	msg, err := env.lease.Release(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "Back on main.", msg)
	assert.Empty(t, r.git(t, "for-each-ref", "refs/rune/"))
}

func TestRunWhenBusy(t *testing.T) {
	question := "Review #12 «Fix argv quoting» here? widget has uncommitted changes."
	t.Run("stash", func(t *testing.T) {
		r := newLeaseRepo(t)
		r.write(t, "alpha.txt", "mine\n")
		env := newFakeEnv(t, r.dir, "Stash and review here")
		require.NoError(t, Run(context.Background(), env, fixturePull(r.f)))
		assert.Equal(t, []string{question}, env.asked)
		assert.Equal(t, []string{"quiet #12", "review " + r.f.Base + ".." + r.f.Head + " leased"}, env.calls)
		assert.Equal(t, "a1\nA2\na3\n", r.read(t, "alpha.txt"))

		msg, err := env.lease.Release(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "Back on main, with your changes.", msg)
		assert.Equal(t, "mine\n", r.read(t, "alpha.txt"))
	})
	t.Run("a new workspace", func(t *testing.T) {
		r := newLeaseRepo(t)
		r.write(t, "alpha.txt", "mine\n")
		env := newFakeEnv(t, r.dir, "Review in a new workspace")
		require.NoError(t, Run(context.Background(), env, fixturePull(r.f)))
		assert.Equal(t, []string{question}, env.asked)
		dir := WorktreeDir(env.world.InstallDir, filepath.Join(r.dir, ".git"), "pr-12")
		assert.Equal(t, []string{"open 1 file://" + dir}, env.calls)
		assert.Equal(t, []string{"Fetching #12…", "Checking out #12…"}, env.progress)
		assert.Equal(t, r.f.Head, strings.TrimSpace(string(testgit.Run(t, dir, "rev-parse", "HEAD"))))
		assert.Equal(t, "main", r.state(t).Branch, "the workspace stays as it was")
		assert.Equal(t, "mine\n", r.read(t, "alpha.txt"))
	})
	t.Run("cancel", func(t *testing.T) {
		r := newLeaseRepo(t)
		r.write(t, "alpha.txt", "mine\n")
		env := newFakeEnv(t, r.dir, "Cancel")
		require.NoError(t, Run(context.Background(), env, fixturePull(r.f)))
		assert.Equal(t, []string{question}, env.asked)
		assert.Empty(t, env.calls)
		assert.Equal(t, "main", r.state(t).Branch)
		assert.Empty(t, r.git(t, "stash", "list"))
	})
}

func TestRunOpensTheWorktreeAtTheSubdirectory(t *testing.T) {
	r := newLeaseRepo(t)
	r.write(t, "docs/guide.md", "guide\n")
	r.git(t, "add", "docs")
	r.git(t, "commit", "-q", "-m", "docs")
	r.git(t, "checkout", "-q", "-b", "side")
	r.write(t, "docs/guide.md", "a better guide\n")
	r.git(t, "commit", "-q", "-am", "a better guide")
	r.git(t, "push", "-q", r.f.Bare, "HEAD:refs/pull/15/head")
	head := r.git(t, "rev-parse", "HEAD")
	r.git(t, "checkout", "-q", "main")
	r.write(t, "alpha.txt", "mine\n")
	env := newFakeEnv(t, filepath.Join(r.dir, "docs"), "Review in a new workspace")
	co, fs := checkoutOf(t, r.dir)
	env.co, env.fs = co, fs
	tgt := fixturePull(r.f)
	tgt.Head, tgt.HeadRef, tgt.Pull.Number = head, "refs/pull/15/head", 15
	require.NoError(t, Run(context.Background(), env, tgt))
	dir := WorktreeDir(env.world.InstallDir, filepath.Join(r.dir, ".git"), "pr-15")
	assert.Equal(t, []string{"open 1 file://" + dir + "/docs"}, env.calls)
}

func TestRunInTheEmptySlotClones(t *testing.T) {
	r := newLeaseRepo(t)
	env := newFakeEnv(t, r.dir)
	env.world.Slots[0] = Slot{}
	require.NoError(t, Run(context.Background(), env, fixturePull(r.f)))
	dir := filepath.Join(env.world.CloneDir, "github.com", "acme", "widget")
	assert.Equal(t, []string{"clone " + dir, "open 0 file://" + dir}, env.calls)
	assert.Equal(t, []string{"Cloning acme/widget…", "Fetching #12…", "Checking out #12…"}, env.progress)
	assert.Equal(t, r.f.Head, strings.TrimSpace(string(testgit.Run(t, dir, "rev-parse", "HEAD"))))
}

func TestRunAFork(t *testing.T) {
	r := newLeaseRepo(t)
	env := newFakeEnv(t, r.dir, "Check out")
	tgt := fixturePull(r.f)
	tgt.Pull.Fork, tgt.Pull.Author = "mallory/widget", "mallory"
	require.NoError(t, Run(context.Background(), env, tgt))
	assert.Equal(t, []string{"Check out #12 from @mallory's fork? Language tools that build the project, " +
		"such as rust-analyzer, run its code."}, env.asked)
	assert.Equal(t, []string{"trust mallory", "quiet #12", "review " + r.f.Base + ".." + r.f.Head + " leased"}, env.calls)
}

func TestRunAtTheHeadAlready(t *testing.T) {
	r := newLeaseRepo(t)
	r.git(t, "checkout", "-q", "--detach", r.f.Head)
	r.git(t, "update-ref", "-d", refs12+"head")
	env := newFakeEnv(t, r.dir)
	require.NoError(t, Run(context.Background(), env, fixturePull(r.f)))
	assert.Equal(t, []string{"review " + r.f.Base + ".." + r.f.Head}, env.calls)
	assert.Empty(t, env.progress, "nothing is fetched or checked out")
}

func TestRunARange(t *testing.T) {
	r := newLeaseRepo(t)
	r.git(t, "checkout", "-q", "-b", "feature", r.f.Base)
	r.write(t, "gamma.txt", "g\n")
	r.git(t, "add", "gamma.txt")
	r.git(t, "commit", "-q", "-m", "gamma")
	feature := r.git(t, "rev-parse", "HEAD")
	r.git(t, "checkout", "-q", "main")
	env := newFakeEnv(t, r.dir)
	tgt := Target{Arg: "main...feature", Key: "range", Range: "main...feature", Base: r.f.Base, Head: feature}
	require.NoError(t, Run(context.Background(), env, tgt))
	assert.Equal(t, []string{"quiet main...feature", "review " + r.f.Base + ".." + feature + " leased"}, env.calls)
	assert.Equal(t, []string{"Checking out main...feature…"}, env.progress)
	assert.Equal(t, feature, r.state(t).Head)
}

func TestRunFails(t *testing.T) {
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="widget"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(unauthorized.Close)
	tests := []struct {
		name  string
		setup func(t *testing.T, r *leaseRepo, tgt *Target, env *fakeEnv)
		want  string
	}{
		{
			name: "a head not published yet",
			setup: func(_ *testing.T, _ *leaseRepo, tgt *Target, _ *fakeEnv) {
				tgt.Head = strings.Repeat("1", 40)
			},
			want: "GitHub hasn't published #12's latest commit yet: try again in a moment.",
		},
		{
			name: "credentials to fetch",
			setup: func(t *testing.T, r *leaseRepo, tgt *Target, env *fakeEnv) {
				u := unauthorized.URL + "/acme/widget.git"
				r.git(t, "remote", "set-url", "origin", u)
				tgt.Pull.CloneURLs = []string{u}
			},
			want: "Run gh auth setup-git to fetch acme/widget.",
		},
		{
			name: "all slots taken",
			setup: func(t *testing.T, r *leaseRepo, _ *Target, env *fakeEnv) {
				r.write(t, "alpha.txt", "mine\n")
				env.answers = []string{"Review in a new workspace"}
				env.world = full(env.world)
			},
			want: "All 9 workspace slots are in use: close one to review #12.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func(d time.Duration) { retryDelay = d }(retryDelay)
			retryDelay = time.Millisecond
			r := newLeaseRepo(t)
			env := newFakeEnv(t, r.dir)
			tgt := fixturePull(r.f)
			tt.setup(t, r, &tgt, env)
			err := Run(context.Background(), env, tgt)
			var np *idediff.NotPostableError
			require.ErrorAs(t, err, &np)
			assert.Equal(t, tt.want, np.Reason)
			assert.Equal(t, "main", r.state(t).Branch)
		})
	}
}

func TestWorktreeDir(t *testing.T) {
	assert.Equal(t, "/data/worktrees/rune-8718/pr-12", WorktreeDir("/data", "/Users/me/src/rune/.git", "pr-12"))
}

func fixturePull(f *testgit.PullFixture) Target {
	p := idediff.Pull{
		PullRef:   idediff.PullRef{Provider: vctrlcmd.ProviderGitHub, Host: "github.com", Slug: "acme/widget", Number: 12},
		Title:     "Fix argv quoting",
		Author:    "ernestrc",
		Head:      f.Head,
		Base:      f.Main,
		BaseRef:   "main",
		CloneURLs: []string{f.URL},
	}
	return Target{
		Arg: "https://github.com/acme/widget/pull/12", Key: p.Key(), Head: f.Head, Pull: &p, Pasted: p.PullRef,
		HeadRef: "refs/pull/12/head", HostName: "GitHub",
	}
}

// fakeEnv is an Env of nine slots whose first, focused, is the workspace
// at dir. Ask picks the options labelled answers, in order.
type fakeEnv struct {
	t       *testing.T
	world   World
	co      vctrl.Checkout
	fs      workspaceapi.FileSystem
	answers []string
	asked   []string
	calls   []string
	lease   *Lease
	sources []string
	// progress is what Run said it did.
	progress []string
}

func newFakeEnv(t *testing.T, dir string, answers ...string) *fakeEnv {
	t.Helper()
	co, fs := checkoutOf(t, dir)
	s, err := co.State(context.Background())
	require.NoError(t, err)
	remotes, err := co.Remotes(context.Background())
	require.NoError(t, err)
	w := world(0, Slot{URI: uri("file://" + dir), Name: filepath.Base(s.Root), Git: &Git{State: s, Remotes: remotes}})
	w.CloneDir, w.InstallDir = t.TempDir(), t.TempDir()
	return &fakeEnv{t: t, world: w, co: co, fs: fs, answers: answers}
}

func (e *fakeEnv) World(ctx context.Context, _ Target) (World, error) {
	if g := e.world.Slots[0].Git; g != nil {
		var err error
		if g.State, err = e.co.State(ctx); err != nil {
			return World{}, err
		}
		if g.Remotes, err = e.co.Remotes(ctx); err != nil {
			return World{}, err
		}
	}
	return e.world, nil
}

func (e *fakeEnv) Checkout() (vctrl.Checkout, workspaceapi.FileSystem) {
	return e.co, e.fs
}

func (e *fakeEnv) Ask(_ context.Context, p Prompt) (int, error) {
	e.asked = append(e.asked, p.Message)
	if len(e.answers) == 0 {
		e.t.Errorf("unexpected prompt %q", p.Message)
		return -1, nil
	}
	answer := e.answers[0]
	e.answers = e.answers[1:]
	for i, o := range p.Options {
		if strings.TrimSpace(o.Label) == answer {
			return i, nil
		}
	}
	e.t.Errorf("prompt %q has no option %q", p.Message, answer)
	return -1, nil
}

func (e *fakeEnv) Switch(slot int, run bool) error {
	e.calls = append(e.calls, fmt.Sprintf("switch %d %v", slot, run))
	return nil
}

func (e *fakeEnv) Open(slot int, uri workspaceapi.URI) error {
	e.calls = append(e.calls, fmt.Sprintf("open %d %s", slot, uri))
	return nil
}

func (e *fakeEnv) Clone(_ context.Context, t Target, dir string) (vctrl.Checkout, error) {
	e.calls = append(e.calls, "clone "+dir)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	testgit.Run(e.t, filepath.Dir(dir), "clone", "-q", "--no-checkout", t.Pull.CloneURLs[0], dir)
	co, _ := checkoutOf(e.t, dir)
	return co, nil
}

func (e *fakeEnv) Trust(author string) {
	e.calls = append(e.calls, "trust "+author)
}

func (e *fakeEnv) Quiet(label string) func() {
	e.calls = append(e.calls, "quiet "+label)
	return func() {}
}

func (e *fakeEnv) Review(o Opening) error {
	call := "review " + o.Range
	if o.Lease != nil {
		call += " leased"
	}
	e.calls = append(e.calls, call)
	e.lease, e.sources = o.Lease, o.Sources
	return nil
}

func (e *fakeEnv) Progress(msg string) {
	e.progress = append(e.progress, msg)
}

func (e *fakeEnv) Notify(msg string) {
	e.calls = append(e.calls, "notify "+msg)
}
