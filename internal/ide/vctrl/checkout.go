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

package vctrl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"syscall"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// Checkout changes what a worktree has checked out, for reviews. It runs
// no hook, whatever the repository configures, so the commits it checks
// out run no code of theirs, and it never prompts: a fetch that needs
// credentials git can't find fails. Its methods run off the UI
// goroutine.
type Checkout interface {
	// Remotes lists the remotes of the repository.
	Remotes(ctx context.Context) ([]GitRemote, error)
	// State reads where the worktree stands.
	State(ctx context.Context) (CheckoutState, error)
	// Fetch fetches refspecs from remote, a name or a URL. A URL adds
	// no remote.
	Fetch(ctx context.Context, remote string, refspecs ...string) error
	// Deepen fetches depth more commits of the history of refspecs from
	// remote into a shallow repository, or the whole history when depth
	// is 0.
	Deepen(ctx context.Context, remote string, depth int, refspecs ...string) error
	// HasCommit reports whether the repository holds commit.
	HasCommit(ctx context.Context, commit string) bool
	// Resolve returns the commit rev names.
	Resolve(ctx context.Context, rev string) (string, error)
	// IsAncestor reports whether the commit a is an ancestor of the
	// commit b, or b itself.
	IsAncestor(ctx context.Context, a, b string) bool
	// MergeBase returns the best common ancestor of the commits a and b,
	// an error when the repository holds none, as a shallow one may not.
	MergeBase(ctx context.Context, a, b string) (string, error)
	// Tracked returns those of paths that commit tracks.
	Tracked(ctx context.Context, commit string, paths []string) ([]string, error)
	// Detach checks commit out with HEAD detached.
	Detach(ctx context.Context, commit string) error
	// Switch checks the branch out.
	Switch(ctx context.Context, branch string) error
	// Stash stashes the changes of the tracked files and the untracked
	// files of paths, as message, and returns the commit of the stash;
	// empty when there was nothing to stash.
	Stash(ctx context.Context, message string, untracked []string) (string, error)
	// PopStash applies the stash of commit and drops it. Should it
	// conflict, the stash stays and the error wraps ErrStashConflict.
	// A stash that is gone is ErrNoStash.
	PopStash(ctx context.Context, commit string) error
	// HasStash reports whether the stash of commit is still stashed.
	HasStash(ctx context.Context, commit string) (bool, error)
	// AddWorktree adds a worktree at dir with commit checked out and HEAD
	// detached, and returns where: the registration of a worktree gone
	// from dir is pruned, and dir taken by something else gets a suffix,
	// as dir-2.
	AddWorktree(ctx context.Context, dir, commit string) (string, error)
	// WorktreeOf returns the worktree, other than this one, that has
	// branch checked out; empty when none has.
	WorktreeOf(ctx context.Context, branch string) (string, error)
	// SubmodulesChanged reports whether .gitmodules differs between the
	// commits from and to.
	SubmodulesChanged(ctx context.Context, from, to string) (bool, error)
	// UpdateSubmodules checks out, in the submodules already set up, the
	// commits the worktree records.
	UpdateSubmodules(ctx context.Context) error
	// LFSMissing reports whether commit stores files in Git LFS, which
	// isn't installed.
	LFSMissing(ctx context.Context, commit string) bool
	// DeleteRefs deletes the refs under prefix, as "refs/rune/reviews/12/".
	DeleteRefs(ctx context.Context, prefix string) error
}

// GitRemote is a remote of a repository.
type GitRemote struct {
	Name string
	URL  string
}

// The operations a CheckoutState names, which a checkout would disrupt.
const (
	OpMerge      = "merge"
	OpRebase     = "rebase"
	OpCherryPick = "cherry-pick"
	OpRevert     = "revert"
	OpBisect     = "bisect"
)

// CheckoutState is where a worktree stands.
type CheckoutState struct {
	// Head is the commit HEAD is at, empty on a branch without commits.
	Head string
	// Branch is the branch HEAD is on, empty when detached.
	Branch string
	// Changed are the tracked files with changes, staged or not, relative
	// to Root.
	Changed []string
	// Untracked are the files neither tracked nor ignored, relative to
	// Root.
	Untracked []string
	// Operation is the operation in progress, as OpRebase, or empty.
	Operation string
	// Root is the top level of the worktree, GitDir its git directory,
	// and CommonDir the git directory its worktrees share.
	Root, GitDir, CommonDir string
	// Shallow means the repository lacks history past some commits.
	Shallow bool
}

// Dirty reports whether tracked files have changes.
func (s CheckoutState) Dirty() bool {
	return len(s.Changed) > 0
}

var (
	// ErrStashConflict is a stash that doesn't apply cleanly.
	ErrStashConflict = errors.New("the stash conflicts with the checkout")
	// ErrNoStash is a stash that is gone.
	ErrNoStash = errors.New("the stash is gone")
)

// GitError is a git command that failed.
type GitError struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *GitError) Error() string {
	name := "git"
	for _, a := range e.Args {
		if !strings.HasPrefix(a, "-") && !strings.Contains(a, "=") {
			name += " " + a
			break
		}
	}
	if msg := strings.Join(strings.Fields(e.Stderr), " "); msg != "" {
		return name + ": " + msg
	}
	return fmt.Sprintf("%s: %v", name, e.Err)
}

func (e *GitError) Unwrap() error {
	return e.Err
}

// Git opens the repositories reviews read and check out.
type Git interface {
	// Checkout returns the Checkout of the worktree holding dir, on the
	// host exec and fs reach.
	Checkout(dir workspaceapi.URI, exec workspaceapi.Executor, fs workspaceapi.FileSystem) Checkout
	// Revisions returns the Revisions of the repository holding cwd, on
	// the host exec and fs reach.
	Revisions(cwd workspaceapi.URI, exec workspaceapi.Executor, fs workspaceapi.FileSystem) Revisions
}

// GitCLI is the Git of the git command line tool.
type GitCLI struct{}

// Checkout satisfies Git.
func (GitCLI) Checkout(dir workspaceapi.URI, exec workspaceapi.Executor, fs workspaceapi.FileSystem) Checkout {
	return NewGitCheckout(dir, exec, fs)
}

// Revisions satisfies Git.
func (GitCLI) Revisions(cwd workspaceapi.URI, exec workspaceapi.Executor, fs workspaceapi.FileSystem) Revisions {
	return NewGitRevisions(cwd, exec, fs)
}

// ErrNoGit is what the operations of NoGit fail with.
var ErrNoGit = errors.New("git is not available")

// NoGit is a Git that starts no process: what needs git fails with
// ErrNoGit.
type NoGit struct{}

// Checkout satisfies Git.
func (NoGit) Checkout(dir workspaceapi.URI, _ workspaceapi.Executor, fs workspaceapi.FileSystem) Checkout {
	return NewGitCheckout(dir, noGitExecutor{}, fs)
}

// Revisions satisfies Git.
func (NoGit) Revisions(cwd workspaceapi.URI, _ workspaceapi.Executor, fs workspaceapi.FileSystem) Revisions {
	return NewGitRevisions(cwd, noGitExecutor{}, fs)
}

type noGitExecutor struct{}

func (noGitExecutor) Start(context.Context, workspaceapi.Cmd) (workspaceapi.Pid, error) {
	return 0, ErrNoGit
}

func (noGitExecutor) Signal(workspaceapi.Pid, syscall.Signal) error { return ErrNoGit }

func (noGitExecutor) LookPath(context.Context, string, string) (string, error) {
	return "", ErrNoGit
}

func (noGitExecutor) Close() error { return nil }

// NewGitCheckout returns the Checkout of the worktree holding dir,
// powered by the git CLI run through exec.
func NewGitCheckout(dir workspaceapi.URI, exec workspaceapi.Executor, fs workspaceapi.FileSystem) Checkout {
	return &gitCheckout{exec: exec, fs: fs, dir: dir.Path()}
}

type gitCheckout struct {
	exec workspaceapi.Executor
	fs   workspaceapi.FileSystem
	dir  string
}

// hardened are the options of every command: no hook runs, and a
// detached HEAD draws no advice.
var hardened = []string{"-c", "core.hooksPath=/dev/null", "-c", "advice.detachedHead=false"}

// readEnv keeps git from prompting for credentials, and a partial clone
// from fetching what a read lacks, such as the commit HasCommit looks
// for. writeEnv lets a partial clone fetch the files a checkout writes.
var (
	writeEnv = []string{"GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never"}
	readEnv  = append(append([]string(nil), writeEnv...), "GIT_NO_LAZY_FETCH=1")
)

func (g *gitCheckout) run(ctx context.Context, dir string, stdin []byte, args ...string) (string, error) {
	return g.runEnv(ctx, readEnv, dir, stdin, args...)
}

// write runs a command that writes the files of the checkout.
func (g *gitCheckout) write(ctx context.Context, dir string, stdin []byte, args ...string) (string, error) {
	return g.runEnv(ctx, writeEnv, dir, stdin, args...)
}

func (g *gitCheckout) runEnv(
	ctx context.Context, env []string, dir string, stdin []byte, args ...string,
) (string, error) {
	var stdout, stderr bytes.Buffer
	ch := make(chan error, 1)
	cmd := workspaceapi.Cmd{
		Path: "git", Dir: dir, Args: append(append([]string(nil), hardened...), args...), Env: env,
		Stdout: &stdout, Stderr: &stderr, Watcher: workspaceapi.ChanProcessWatcher(ch),
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if _, err := g.exec.Start(ctx, cmd); err != nil {
		return "", &GitError{Args: args, Err: err}
	}
	if err := <-ch; err != nil {
		return stdout.String(), &GitError{Args: args, Stderr: stderr.String(), Err: err}
	}
	return stdout.String(), nil
}

func (g *gitCheckout) git(ctx context.Context, args ...string) (string, error) {
	out, err := g.run(ctx, g.dir, nil, args...)
	return strings.TrimSpace(out), err
}

func (g *gitCheckout) Remotes(ctx context.Context) ([]GitRemote, error) {
	out, err := g.git(ctx, "remote", "-v")
	if err != nil {
		return nil, err
	}
	var ret []GitRemote
	for line := range strings.SplitSeq(out, "\n") {
		// A partial clone follows with its filter, as "[blob:none]".
		f := strings.Fields(line)
		if len(f) >= 3 && f[2] == "(fetch)" {
			ret = append(ret, GitRemote{Name: f[0], URL: f[1]})
		}
	}
	return ret, nil
}

func (g *gitCheckout) State(ctx context.Context) (CheckoutState, error) {
	out, err := g.git(ctx, "rev-parse", "--show-toplevel", "--absolute-git-dir", "--git-common-dir",
		"--is-shallow-repository")
	if err != nil {
		return CheckoutState{}, err
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 4 {
		return CheckoutState{}, fmt.Errorf("git rev-parse: unexpected %q", out)
	}
	s := CheckoutState{Root: lines[0], GitDir: lines[1], CommonDir: lines[2], Shallow: lines[3] == "true"}
	if !path.IsAbs(s.CommonDir) {
		s.CommonDir = path.Join(g.dir, s.CommonDir)
	}
	s.Head, _ = g.git(ctx, "rev-parse", "--verify", "--quiet", "HEAD")
	s.Branch, _ = g.git(ctx, "symbolic-ref", "--short", "--quiet", "HEAD")
	if s.Head == "" && s.Branch == "" {
		return CheckoutState{}, errors.New("git: HEAD is neither a commit nor a branch")
	}
	status, err := g.run(ctx, s.Root, nil, "-c", "core.quotePath=false", "status", "--porcelain=v1", "-z",
		"--untracked-files=all", "--no-renames")
	if err != nil {
		return CheckoutState{}, err
	}
	for entry := range strings.SplitSeq(status, "\x00") {
		if len(entry) < 4 {
			continue
		}
		if entry[:2] == "??" {
			s.Untracked = append(s.Untracked, entry[3:])
		} else {
			s.Changed = append(s.Changed, entry[3:])
		}
	}
	s.Operation = g.operation(s.GitDir)
	return s, nil
}

// operation returns the operation in progress in the worktree of the git
// directory gitDir.
func (g *gitCheckout) operation(gitDir string) string {
	for _, op := range []struct{ file, op string }{
		{"rebase-merge", OpRebase}, {"rebase-apply", OpRebase}, {"MERGE_HEAD", OpMerge},
		{"CHERRY_PICK_HEAD", OpCherryPick}, {"REVERT_HEAD", OpRevert}, {"BISECT_LOG", OpBisect},
	} {
		if _, err := g.fs.Stat(path.Join(gitDir, op.file)); err == nil {
			return op.op
		}
	}
	return ""
}

func (g *gitCheckout) Fetch(ctx context.Context, remote string, refspecs ...string) error {
	if err := checkRev(remote); err != nil {
		return err
	}
	_, err := g.git(ctx, append([]string{"fetch", "--quiet", "--no-tags", "--", remote}, refspecs...)...)
	return err
}

func (g *gitCheckout) Deepen(ctx context.Context, remote string, depth int, refspecs ...string) error {
	if err := checkRev(remote); err != nil {
		return err
	}
	arg := "--unshallow"
	if depth > 0 {
		arg = fmt.Sprintf("--deepen=%d", depth)
	}
	_, err := g.git(ctx, append([]string{"fetch", "--quiet", "--no-tags", arg, "--", remote}, refspecs...)...)
	return err
}

func (g *gitCheckout) HasCommit(ctx context.Context, commit string) bool {
	if checkRev(commit) != nil {
		return false
	}
	_, err := g.git(ctx, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

func (g *gitCheckout) Resolve(ctx context.Context, rev string) (string, error) {
	if err := checkRev(rev); err != nil {
		return "", err
	}
	out, err := g.git(ctx, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil || out == "" {
		return "", fmt.Errorf("unknown revision %q", rev)
	}
	return out, nil
}

func (g *gitCheckout) MergeBase(ctx context.Context, a, b string) (string, error) {
	if err := errors.Join(checkRev(a), checkRev(b)); err != nil {
		return "", err
	}
	out, err := g.git(ctx, "merge-base", a, b)
	if err != nil {
		return "", err
	}
	if out == "" {
		return "", fmt.Errorf("%s and %s have no common ancestor", a, b)
	}
	return out, nil
}

func (g *gitCheckout) IsAncestor(ctx context.Context, a, b string) bool {
	if checkRev(a) != nil || checkRev(b) != nil {
		return false
	}
	_, err := g.git(ctx, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

func (g *gitCheckout) Tracked(ctx context.Context, commit string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if err := checkRev(commit); err != nil {
		return nil, err
	}
	s, err := g.State(ctx)
	if err != nil {
		return nil, err
	}
	out, err := g.run(ctx, s.Root, nil, "-c", "core.quotePath=false", "ls-tree", "-r", "-z", "--name-only", commit)
	if err != nil {
		return nil, err
	}
	tracked := map[string]bool{}
	for p := range strings.SplitSeq(out, "\x00") {
		tracked[p] = true
	}
	var ret []string
	for _, p := range paths {
		if tracked[p] {
			ret = append(ret, p)
		}
	}
	return ret, nil
}

func (g *gitCheckout) Detach(ctx context.Context, commit string) error {
	if err := checkRev(commit); err != nil {
		return err
	}
	_, err := g.write(ctx, g.dir, nil, "checkout", "--quiet", "--detach", commit, "--")
	return err
}

func (g *gitCheckout) Switch(ctx context.Context, branch string) error {
	if err := checkRev(branch); err != nil {
		return err
	}
	_, err := g.write(ctx, g.dir, nil, "checkout", "--quiet", branch, "--")
	return err
}

func (g *gitCheckout) Stash(ctx context.Context, message string, untracked []string) (string, error) {
	s, err := g.State(ctx)
	if err != nil {
		return "", err
	}
	if len(s.Changed) == 0 && len(untracked) == 0 {
		return "", nil
	}
	before, _ := g.git(ctx, "rev-parse", "--verify", "--quiet", "refs/stash")
	var specs bytes.Buffer
	for _, p := range append(append([]string(nil), s.Changed...), untracked...) {
		specs.WriteString(":(literal)" + p)
		specs.WriteByte(0)
	}
	args := []string{"stash", "push", "--quiet", "--message", message, "--pathspec-from-file=-", "--pathspec-file-nul"}
	if len(untracked) > 0 {
		args = append(args, "--include-untracked")
	}
	if _, err := g.write(ctx, s.Root, specs.Bytes(), args...); err != nil {
		return "", err
	}
	after, err := g.git(ctx, "rev-parse", "--verify", "--quiet", "refs/stash")
	if err != nil || after == before {
		return "", nil
	}
	return after, nil
}

// stashIndex returns the index in the stash list of the stash of commit,
// -1 when it is gone.
func (g *gitCheckout) stashIndex(ctx context.Context, commit string) (int, error) {
	out, err := g.git(ctx, "stash", "list", "--format=%H")
	if err != nil {
		return -1, err
	}
	for i, h := range strings.Fields(out) {
		if h == commit {
			return i, nil
		}
	}
	return -1, nil
}

func (g *gitCheckout) HasStash(ctx context.Context, commit string) (bool, error) {
	i, err := g.stashIndex(ctx, commit)
	return i >= 0, err
}

func (g *gitCheckout) PopStash(ctx context.Context, commit string) error {
	i, err := g.stashIndex(ctx, commit)
	switch {
	case err != nil:
		return err
	case i < 0:
		return ErrNoStash
	}
	ref := fmt.Sprintf("stash@{%d}", i)
	if _, err := g.write(ctx, g.dir, nil, "stash", "pop", "--quiet", "--index", ref); err == nil {
		return nil
	}
	if still, _ := g.HasStash(ctx, commit); !still {
		return nil
	}
	if s, err := g.State(ctx); err == nil && s.Dirty() {
		return fmt.Errorf("%w: git stash pop %s", ErrStashConflict, ref)
	}
	if _, err := g.write(ctx, g.dir, nil, "stash", "pop", "--quiet", ref); err != nil {
		return fmt.Errorf("%w: %w", ErrStashConflict, err)
	}
	return nil
}

func (g *gitCheckout) AddWorktree(ctx context.Context, dir, commit string) (string, error) {
	if err := checkRev(commit); err != nil {
		return "", err
	}
	if _, err := g.git(ctx, "worktree", "prune"); err != nil {
		return "", err
	}
	for n := 1; n < 100; n++ {
		at := dir
		if n > 1 {
			at = fmt.Sprintf("%s-%d", dir, n)
		}
		if _, err := g.fs.Stat(at); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if _, err := g.write(ctx, g.dir, nil, "worktree", "add", "--quiet", "--detach", at, commit); err != nil {
			return "", err
		}
		return at, nil
	}
	return "", fmt.Errorf("git worktree add: %s and its alternatives are taken", dir)
}

func (g *gitCheckout) WorktreeOf(ctx context.Context, branch string) (string, error) {
	s, err := g.State(ctx)
	if err != nil {
		return "", err
	}
	out, err := g.git(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	var wt string
	for line := range strings.SplitSeq(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			wt = strings.TrimPrefix(line, "worktree ")
		case line == "branch refs/heads/"+branch && wt != s.Root:
			return wt, nil
		}
	}
	return "", nil
}

func (g *gitCheckout) SubmodulesChanged(ctx context.Context, from, to string) (bool, error) {
	if err := errors.Join(checkRev(from), checkRev(to)); err != nil {
		return false, err
	}
	_, err := g.git(ctx, "diff", "--quiet", from, to, "--", ":(top).gitmodules")
	var ge *GitError
	switch {
	case err == nil:
		return false, nil
	case errors.As(err, &ge) && ge.Stderr == "":
		return true, nil
	}
	return false, err
}

func (g *gitCheckout) UpdateSubmodules(ctx context.Context) error {
	s, err := g.State(ctx)
	if err != nil {
		return err
	}
	_, err = g.write(ctx, s.Root, nil, "submodule", "--quiet", "update", "--recursive")
	return err
}

func (g *gitCheckout) LFSMissing(ctx context.Context, commit string) bool {
	if checkRev(commit) != nil {
		return false
	}
	attrs, err := g.git(ctx, "cat-file", "blob", commit+":.gitattributes")
	if err != nil || !strings.Contains(attrs, "filter=lfs") {
		return false
	}
	_, err = g.git(ctx, "lfs", "version")
	return err != nil
}

func (g *gitCheckout) DeleteRefs(ctx context.Context, prefix string) error {
	if !strings.HasPrefix(prefix, "refs/") {
		return fmt.Errorf("invalid ref prefix %q", prefix)
	}
	out, err := g.git(ctx, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil || out == "" {
		return err
	}
	var in bytes.Buffer
	for ref := range strings.SplitSeq(out, "\n") {
		fmt.Fprintf(&in, "delete %s\n", ref)
	}
	_, err = g.run(ctx, g.dir, in.Bytes(), "update-ref", "--stdin")
	return err
}
