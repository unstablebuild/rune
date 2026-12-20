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

// Package testgit provides hardened helpers for invoking git from
// tests. It strips inherited GIT_* environment variables and points
// git at the test temp directory so that tests cannot accidentally
// mutate the developer's git repository.
package testgit

import (
	"context"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/debug"
)

// Env returns a hardened environment for invoking git in a test temp
// directory. It strips inherited GIT_* vars, points HOME and
// XDG_CONFIG_HOME at dir, disables reads of the host's global and
// system gitconfig, caps git's repo discovery at the dir's parent,
// marks every directory safe via GIT_CONFIG_COUNT, and supplies
// deterministic author and committer identity. PATH and other non-GIT
// vars are inherited so the git binary itself can be found.
func Env(dir string) []string {
	base := os.Environ()
	env := make([]string, 0, len(base)+12)
	for _, kv := range base {
		if strings.HasPrefix(kv, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	ceiling := filepath.Dir(dir)
	env = append(env,
		"HOME="+dir,
		"XDG_CONFIG_HOME="+dir,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CEILING_DIRECTORIES="+ceiling,
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=safe.directory",
		"GIT_CONFIG_VALUE_0=*",
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@test.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@test.com",
	)
	return env
}

// Command returns an *exec.Cmd ready to run "git args..." in dir with
// the hardened env. Callers may further customise cmd.Env (e.g. by
// appending GIT_AUTHOR_DATE) or cmd.Stdin before running.
func Command(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = Env(dir)
	return cmd
}

// Run executes "git args..." in dir with the hardened env and fails
// the test on non-zero exit. Returns CombinedOutput.
func Run(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	out, err := Command(t, dir, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return out
}

// HTTPBackend returns a handler serving every repository under root
// (worktree or bare) over smart HTTP through `git http-backend`, so
// real git clients get the protocol features they negotiate, such as
// shallow fetches and protocol v2. It runs with the hardened env and
// skips the test when git is not on PATH.
func HTTPBackend(t *testing.T, root string) http.Handler {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available on PATH")
	}
	return &cgi.Handler{
		Path: gitBin,
		Args: []string{"http-backend"},
		Dir:  root,
		Env:  append(Env(root), "GIT_PROJECT_ROOT="+root, "GIT_HTTP_EXPORT_ALL=1"),
	}
}

// PullFixture is a repository on a code host, served over smart HTTP,
// with pull requests:
//   - main is at Main, a commit after Base;
//   - refs/pull/12/head, and refs/merge-requests/7/head, are at Head, a
//     commit off Base that changes alpha.txt and adds feature.txt;
//   - refs/pull/13/head is at Collide, a commit off Main that adds
//     collide.txt;
//   - refs/pull/14/head is at ForkHead, a commit off Main pushed to the
//     fork, which the host copies into the repository as GitHub does.
type PullFixture struct {
	// URL is the address of the repository, and ForkURL of its fork.
	URL, ForkURL string
	// Bare is the path of the repository.
	Bare                                string
	Base, Main, Head, Collide, ForkHead string
}

// NewPullFixture builds a PullFixture served until the test ends.
func NewPullFixture(t *testing.T) *PullFixture {
	t.Helper()
	root := t.TempDir()
	work := filepath.Join(root, "work")
	Run(t, root, "init", "-q", "-b", "main", work)
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(work, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(msg string) string {
		t.Helper()
		Run(t, work, "add", "-A")
		Run(t, work, "commit", "-q", "-m", msg)
		return strings.TrimSpace(string(Run(t, work, "rev-parse", "HEAD")))
	}
	f := &PullFixture{}
	write("README.md", "# widget\n")
	write("alpha.txt", "a1\na2\na3\n")
	f.Base = commit("base")
	write("beta.txt", "b1\n")
	f.Main = commit("main moves on")
	Run(t, work, "checkout", "-q", "-b", "fix", f.Base)
	write("alpha.txt", "a1\nA2\na3\n")
	write("feature.txt", "f1\n")
	f.Head = commit("Fix argv quoting")
	Run(t, work, "checkout", "-q", "-b", "collide", f.Main)
	write("collide.txt", "from the pull request\n")
	f.Collide = commit("Add collide.txt")
	Run(t, work, "checkout", "-q", "-b", "topic", f.Main)
	write("fork.txt", "from the fork\n")
	f.ForkHead = commit("Add fork.txt")
	Run(t, work, "checkout", "-q", "main")

	f.Bare = filepath.Join(root, "acme", "widget.git")
	fork := filepath.Join(root, "mallory", "widget.git")
	for _, bare := range []string{f.Bare, fork} {
		Run(t, root, "init", "-q", "--bare", "-b", "main", bare)
		Run(t, bare, "config", "uploadpack.allowFilter", "true")
		Run(t, bare, "config", "uploadpack.allowAnySHA1InWant", "true")
		Run(t, bare, "config", "http.uploadpack", "true")
	}
	Run(t, work, "push", "-q", f.Bare, "main:refs/heads/main", "fix:refs/pull/12/head",
		"fix:refs/merge-requests/7/head", "collide:refs/pull/13/head", "topic:refs/pull/14/head")
	Run(t, work, "push", "-q", fork, "main:refs/heads/main", "topic:refs/heads/topic")

	srv := httptest.NewServer(HTTPBackend(t, root))
	t.Cleanup(srv.Close)
	f.URL = srv.URL + "/acme/widget.git"
	f.ForkURL = srv.URL + "/mallory/widget.git"
	return f
}

// Clone clones the repository into dir, with main checked out and the
// remote origin pointing at it.
func (f *PullFixture) Clone(t *testing.T, dir string) {
	t.Helper()
	Run(t, filepath.Dir(dir), "clone", "-q", f.URL, dir)
}

// Executor runs commands as a workspace runs them, but with the hardened
// env of a test temp directory Home, so the configuration of the
// machine, such as its hooks and credential helpers, stays out. It skips
// the test when git is not on PATH.
type Executor struct {
	Home string
}

// NewExecutor returns an Executor whose home is a temp directory of t.
func NewExecutor(t *testing.T) Executor {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available on PATH")
	}
	return Executor{Home: t.TempDir()}
}

// Start satisfies workspaceapi.Executor.
func (e Executor) Start(ctx context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	c := exec.CommandContext(ctx, cmd.Path, cmd.Args...)
	c.Dir, c.Stdin, c.Stdout, c.Stderr = cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr
	c.Env = append(Env(e.Home), cmd.Env...)
	if err := c.Start(); err != nil {
		return 0, err
	}
	go debug.CapturePanicReport(func() { cmd.Watcher.WatchProcess() <- c.Wait() })
	return workspaceapi.Pid(c.Process.Pid), nil
}

// Signal satisfies workspaceapi.Executor.
func (Executor) Signal(workspaceapi.Pid, syscall.Signal) error { return nil }

// Close satisfies workspaceapi.Executor.
func (Executor) Close() error { return nil }

// LookPath satisfies workspaceapi.Executor.
func (Executor) LookPath(_ context.Context, name, _ string) (string, error) {
	return exec.LookPath(name)
}
