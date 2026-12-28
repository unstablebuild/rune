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

// Package fakegit is a vctrl.Git for tests that starts no process.
// Commits, refs and stashes are in memory; the files of a worktree are on
// disk, where the code under test opens and edits them.
package fakegit

import (
	"crypto/sha1"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/vctrl"
)

// Git holds the repositories of a test: those served at a URL, and the
// worktrees of their clones. It is safe for concurrent use.
type Git struct {
	mu        sync.Mutex
	commits   map[string]commit
	served    map[string]*served
	worktrees map[string]*Worktree
}

var _ vctrl.Git = (*Git)(nil)

type commit struct {
	parents []string
	files   map[string]string
}

// served is a repository a clone fetches from.
type served struct {
	refs map[string]string
	err  error
}

// repo is what the worktrees of a clone share.
type repo struct {
	commonDir string
	// has are the commits fetched or made here.
	has     map[string]bool
	refs    map[string]string
	remotes []vctrl.GitRemote
	stashes []stash
}

type stash struct {
	commit, message string
	// changed are the contents put aside by path, nil for a deleted file.
	changed   map[string]*string
	untracked map[string]string
}

// New returns a Git without repositories.
func New() *Git {
	return &Git{commits: map[string]commit{}, served: map[string]*served{}, worktrees: map[string]*Worktree{}}
}

// Commit makes a commit of the files of parent with edits, content by
// path, applied. An empty parent makes a root commit.
func (g *Git) Commit(parent string, edits map[string]string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	files := maps.Clone(g.commits[parent].files)
	if files == nil {
		files = map[string]string{}
	}
	maps.Copy(files, edits)
	return g.commit(files, parent)
}

func (g *Git) commit(files map[string]string, parents ...string) string {
	id := fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "commit %d", len(g.commits))))
	parents = slices.DeleteFunc(parents, func(p string) bool { return p == "" })
	g.commits[id] = commit{parents: parents, files: files}
	return id
}

// Serve sets ref of the repository at url to commit.
func (g *Git) Serve(url, ref, commit string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.at(url).refs[ref] = commit
}

// Refuse has every fetch from url fail with err.
func (g *Git) Refuse(url string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.at(url).err = err
}

func (g *Git) at(url string) *served {
	if g.served[url] == nil {
		g.served[url] = &served{refs: map[string]string{}}
	}
	return g.served[url]
}

// Clone clones the repository at url into dir, with main checked out and
// the remote origin at url.
func (g *Git) Clone(url, dir string) (*Worktree, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.served[url]
	if s == nil {
		return nil, fmt.Errorf("repository %q not found", url)
	}
	if s.err != nil {
		return nil, s.err
	}
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		return nil, err
	}
	r := &repo{
		commonDir: gitDir, has: map[string]bool{}, refs: map[string]string{},
		remotes: []vctrl.GitRemote{{Name: "origin", URL: url}},
	}
	w := &Worktree{g: g, repo: r, root: dir, gitDir: gitDir, index: map[string]string{}}
	head := s.refs["refs/heads/main"]
	g.fetched(r, head)
	r.refs["refs/heads/main"], r.refs["refs/remotes/origin/main"] = head, head
	if err := w.checkout(head, "main"); err != nil {
		return nil, err
	}
	g.worktrees[dir] = w
	return w, nil
}

// fetched records that r has commit and its history.
func (g *Git) fetched(r *repo, commit string) {
	for _, c := range g.history(commit) {
		r.has[c] = true
	}
}

// history lists commit and its ancestors, nearest first.
func (g *Git) history(commit string) []string {
	var ret []string
	seen := map[string]bool{}
	for queue := []string{commit}; len(queue) > 0; queue = queue[1:] {
		c := queue[0]
		if _, ok := g.commits[c]; !ok || seen[c] {
			continue
		}
		seen[c] = true
		ret = append(ret, c)
		queue = append(queue, g.commits[c].parents...)
	}
	return ret
}

func (g *Git) mergeBase(a, b string) (string, error) {
	of := g.history(a)
	for _, c := range g.history(b) {
		if slices.Contains(of, c) {
			return c, nil
		}
	}
	return "", fmt.Errorf("no merge base between %q and %q", a, b)
}

// Worktree returns the worktree holding dir, failing t when none does.
func (g *Git) Worktree(t testing.TB, dir string) *Worktree {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	w, err := g.worktree(dir)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func (g *Git) worktree(dir string) (*Worktree, error) {
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if w := g.worktrees[d]; w != nil {
			return w, nil
		}
		if d == filepath.Dir(d) {
			return nil, fmt.Errorf("%s is not in a git repository", dir)
		}
	}
}

// Checkout satisfies vctrl.Git. Neither exec nor fs is used.
func (g *Git) Checkout(dir workspaceapi.URI, _ workspaceapi.Executor, _ workspaceapi.FileSystem) vctrl.Checkout {
	return &checkout{g: g, dir: dir.Path()}
}

// Revisions satisfies vctrl.Git. Neither exec nor fs is used.
func (g *Git) Revisions(cwd workspaceapi.URI, _ workspaceapi.Executor, _ workspaceapi.FileSystem) vctrl.Revisions {
	return &revisions{g: g, dir: cwd.Path()}
}

// Worktree is a worktree as the git commands of its user leave it: what
// a test does to it stands for what the user runs in a terminal.
type Worktree struct {
	g            *Git
	repo         *repo
	root, gitDir string
	head, branch string
	index        map[string]string
	operation    string
}

// Head returns the commit HEAD is at.
func (w *Worktree) Head() string {
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	return w.head
}

// Branch returns the branch HEAD is on, empty when detached.
func (w *Worktree) Branch() string {
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	return w.branch
}

// Refs lists the refs under prefix, sorted.
func (w *Worktree) Refs(prefix string) []string {
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	var ret []string
	for ref := range w.repo.refs {
		if strings.HasPrefix(ref, prefix) {
			ret = append(ret, ref)
		}
	}
	slices.Sort(ret)
	return ret
}

// SetRef points ref at commit, and deletes it when commit is empty. The
// worktrees that have a branch checked out stay where they are.
func (w *Worktree) SetRef(ref, commit string) {
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	if commit == "" {
		delete(w.repo.refs, ref)
		return
	}
	w.g.fetched(w.repo, commit)
	w.repo.refs[ref] = commit
}

// Remotes lists the remotes of the repository.
func (w *Worktree) Remotes() []vctrl.GitRemote {
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	return slices.Clone(w.repo.remotes)
}

// SetRemote points the remote name at url, adding it when there is none.
func (w *Worktree) SetRemote(name, url string) {
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	for i := range w.repo.remotes {
		if w.repo.remotes[i].Name == name {
			w.repo.remotes[i].URL = url
			return
		}
	}
	w.repo.remotes = append(w.repo.remotes, vctrl.GitRemote{Name: name, URL: url})
}

// Stashes lists the messages of the stashes, latest first.
func (w *Worktree) Stashes() []string {
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	var ret []string
	for _, s := range w.repo.stashes {
		ret = append(ret, s.message)
	}
	return ret
}

// SetOperation has the worktree be in the middle of op, as
// vctrl.OpRebase, or of nothing when op is empty.
func (w *Worktree) SetOperation(op string) {
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	w.operation = op
}

// Commit commits the changes of the tracked files, and the untracked
// files of add, on HEAD, and returns the commit.
func (w *Worktree) Commit(t testing.TB, add ...string) string {
	t.Helper()
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	files := map[string]string{}
	for _, p := range append(slices.Collect(maps.Keys(w.index)), add...) {
		content, ok, err := w.read(p)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			files[p] = content
		}
	}
	id := w.g.commit(files, w.head)
	w.repo.has[id] = true
	w.head, w.index = id, maps.Clone(files)
	if w.branch != "" {
		w.repo.refs["refs/heads/"+w.branch] = id
	}
	return id
}

// CheckOut checks commit out on branch, which it makes or moves there,
// or with HEAD detached when branch is empty.
func (w *Worktree) CheckOut(t testing.TB, commit, branch string) {
	t.Helper()
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	w.g.fetched(w.repo, commit)
	if err := w.checkout(commit, branch); err != nil {
		t.Fatal(err)
	}
	if branch != "" {
		w.repo.refs["refs/heads/"+branch] = commit
	}
}

// AddWorktree adds a worktree at dir, as CheckOut leaves it.
func (w *Worktree) AddWorktree(t testing.TB, dir, commit, branch string) *Worktree {
	t.Helper()
	w.g.mu.Lock()
	defer w.g.mu.Unlock()
	w.g.fetched(w.repo, commit)
	ret, err := w.add(dir, commit, branch)
	if err != nil {
		t.Fatal(err)
	}
	return ret
}

func (w *Worktree) add(dir, commit, branch string) (*Worktree, error) {
	gitDir := filepath.Join(w.repo.commonDir, "worktrees", filepath.Base(dir))
	if err := errors.Join(os.MkdirAll(gitDir, 0o755), os.MkdirAll(dir, 0o755)); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o644); err != nil {
		return nil, err
	}
	ret := &Worktree{g: w.g, repo: w.repo, root: dir, gitDir: gitDir, index: map[string]string{}}
	if err := ret.checkout(commit, branch); err != nil {
		return nil, err
	}
	w.g.worktrees[dir] = ret
	return ret, nil
}

// read returns the file at the slash separated rel, false when there is
// none.
func (w *Worktree) read(rel string) (string, bool, error) {
	b, err := os.ReadFile(filepath.Join(w.root, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return string(b), err == nil, err
}

func (w *Worktree) write(rel, content string) error {
	p := filepath.Join(w.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func (w *Worktree) remove(rel string) error {
	err := os.Remove(filepath.Join(w.root, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// status lists the tracked files that differ from HEAD and the untracked
// ones, sorted.
func (w *Worktree) status() (changed, untracked []string, err error) {
	head := w.g.commits[w.head].files
	tracked := maps.Clone(w.index)
	maps.Copy(tracked, head)
	for p := range tracked {
		content, ok, err := w.read(p)
		if err != nil {
			return nil, nil, err
		}
		if want, inHead := head[p]; !ok || !inHead || content != want {
			changed = append(changed, p)
		}
	}
	err = filepath.WalkDir(w.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(w.root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if _, ok := tracked[rel]; !ok {
			untracked = append(untracked, rel)
		}
		return nil
	})
	slices.Sort(changed)
	slices.Sort(untracked)
	return changed, untracked, err
}

// checkout moves the files and HEAD to commit. As git does, it carries
// over the changes of files that are the same in both commits, and fails
// without touching anything when it would overwrite others or untracked
// files.
func (w *Worktree) checkout(commit, branch string) error {
	c, ok := w.g.commits[commit]
	if !ok {
		return fmt.Errorf("unknown revision %q", commit)
	}
	writes := map[string]string{}
	var removes []string
	for p, content := range c.files {
		have, tracked := w.index[p]
		if tracked && have == content {
			continue
		}
		if tracked {
			if got, ok, err := w.read(p); err != nil || !ok || got != have {
				return fmt.Errorf("your local changes to %s would be overwritten by checkout", p)
			}
		} else if _, err := os.Lstat(filepath.Join(w.root, filepath.FromSlash(p))); err == nil {
			return fmt.Errorf("the untracked file %s would be overwritten by checkout", p)
		}
		writes[p] = content
	}
	for p, have := range w.index {
		if _, ok := c.files[p]; ok {
			continue
		}
		if got, ok, err := w.read(p); err != nil || (ok && got != have) {
			return fmt.Errorf("your local changes to %s would be overwritten by checkout", p)
		}
		removes = append(removes, p)
	}
	for _, p := range removes {
		if err := w.remove(p); err != nil {
			return err
		}
	}
	for p, content := range writes {
		if err := w.write(p, content); err != nil {
			return err
		}
	}
	w.head, w.branch, w.index = commit, branch, maps.Clone(c.files)
	return nil
}

// resolve returns the commit rev names: a commit, HEAD, a ref or a
// branch, with any ^, ^1 and ~n after it.
func (w *Worktree) resolve(rev string) (string, error) {
	unknown := fmt.Errorf("unknown revision %q", rev)
	name, suffix := rev, ""
	if i := strings.IndexAny(rev, "^~"); i >= 0 {
		name, suffix = rev[:i], rev[i:]
	}
	id := ""
	switch {
	case name == "HEAD":
		id = w.head
	case w.repo.has[name]:
		id = name
	default:
		for _, prefix := range []string{"", "refs/", "refs/heads/", "refs/remotes/"} {
			if c, ok := w.repo.refs[prefix+name]; ok {
				id = c
				break
			}
		}
	}
	for suffix != "" && id != "" {
		op := suffix[0]
		suffix = suffix[1:]
		end := strings.IndexAny(suffix, "^~")
		if end < 0 {
			end = len(suffix)
		}
		n := 1
		if end > 0 {
			var err error
			if n, err = strconv.Atoi(suffix[:end]); err != nil {
				return "", unknown
			}
		}
		suffix = suffix[end:]
		if op == '^' && n != 1 {
			return "", unknown
		}
		for ; n > 0 && id != ""; n-- {
			if parents := w.g.commits[id].parents; len(parents) > 0 {
				id = parents[0]
			} else {
				id = ""
			}
		}
	}
	if id == "" {
		return "", unknown
	}
	return id, nil
}
