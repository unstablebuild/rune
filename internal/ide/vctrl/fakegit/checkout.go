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

package fakegit

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"unstable.build/rune/internal/ide/vctrl"
)

// checkout is the vctrl.Checkout of the worktree holding dir, looked up
// on each call, as dir may be cloned later.
type checkout struct {
	g   *Git
	dir string
}

var _ vctrl.Checkout = (*checkout)(nil)

// in runs fn on the worktree of c with the Git locked.
func (c *checkout) in(ctx context.Context, fn func(w *Worktree) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.g.mu.Lock()
	defer c.g.mu.Unlock()
	w, err := c.g.worktree(c.dir)
	if err != nil {
		return err
	}
	return fn(w)
}

func (c *checkout) Remotes(ctx context.Context) (ret []vctrl.GitRemote, err error) {
	err = c.in(ctx, func(w *Worktree) error {
		ret = slices.Clone(w.repo.remotes)
		return nil
	})
	return ret, err
}

func (c *checkout) State(ctx context.Context) (s vctrl.CheckoutState, err error) {
	err = c.in(ctx, func(w *Worktree) error {
		changed, untracked, err := w.status()
		if err != nil {
			return err
		}
		s = vctrl.CheckoutState{
			Head: w.head, Branch: w.branch, Changed: changed, Untracked: untracked, Operation: w.operation,
			Root: w.root, GitDir: w.gitDir, CommonDir: w.repo.commonDir,
		}
		return nil
	})
	return s, err
}

func (c *checkout) Fetch(ctx context.Context, remote string, refspecs ...string) error {
	return c.in(ctx, func(w *Worktree) error {
		url := remote
		for _, r := range w.repo.remotes {
			if r.Name == remote {
				url = r.URL
			}
		}
		s := c.g.served[url]
		if s == nil {
			return &vctrl.GitError{
				Args: []string{"fetch"}, Err: vctrl.ErrNoGit,
				Stderr: fmt.Sprintf("fatal: repository '%s' not found", url),
			}
		}
		if s.err != nil {
			return s.err
		}
		for _, spec := range refspecs {
			src, dst, _ := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
			id, ok := s.refs[src]
			if _, isCommit := c.g.commits[src]; !ok && isCommit {
				id, ok = src, true
			}
			if !ok {
				return &vctrl.GitError{
					Args: []string{"fetch"}, Err: vctrl.ErrNoGit,
					Stderr: "fatal: couldn't find remote ref " + src,
				}
			}
			c.g.fetched(w.repo, id)
			if dst != "" {
				w.repo.refs[dst] = id
			}
		}
		return nil
	})
}

// Deepen fetches, as no repository here is shallow.
func (c *checkout) Deepen(ctx context.Context, remote string, _ int, refspecs ...string) error {
	return c.Fetch(ctx, remote, refspecs...)
}

func (c *checkout) HasCommit(ctx context.Context, commit string) (has bool) {
	_ = c.in(ctx, func(w *Worktree) error {
		has = w.repo.has[commit]
		return nil
	})
	return has
}

func (c *checkout) Resolve(ctx context.Context, rev string) (id string, err error) {
	err = c.in(ctx, func(w *Worktree) (err error) {
		id, err = w.resolve(rev)
		return err
	})
	return id, err
}

func (c *checkout) IsAncestor(ctx context.Context, a, b string) (is bool) {
	_ = c.in(ctx, func(*Worktree) error {
		is = slices.Contains(c.g.history(b), a)
		return nil
	})
	return is
}

func (c *checkout) MergeBase(ctx context.Context, a, b string) (id string, err error) {
	err = c.in(ctx, func(*Worktree) (err error) {
		id, err = c.g.mergeBase(a, b)
		return err
	})
	return id, err
}

func (c *checkout) Tracked(ctx context.Context, commit string, paths []string) (ret []string, err error) {
	err = c.in(ctx, func(w *Worktree) error {
		if !w.repo.has[commit] {
			return fmt.Errorf("unknown revision %q", commit)
		}
		for _, p := range paths {
			if _, ok := c.g.commits[commit].files[p]; ok {
				ret = append(ret, p)
			}
		}
		return nil
	})
	return ret, err
}

func (c *checkout) Detach(ctx context.Context, commit string) error {
	return c.in(ctx, func(w *Worktree) error {
		id, err := w.resolve(commit)
		if err != nil {
			return err
		}
		return w.checkout(id, "")
	})
}

func (c *checkout) Switch(ctx context.Context, branch string) error {
	return c.in(ctx, func(w *Worktree) error {
		id, ok := w.repo.refs["refs/heads/"+branch]
		if !ok {
			return fmt.Errorf("unknown branch %q", branch)
		}
		if other := c.g.worktreeOf(w, branch); other != "" {
			return fmt.Errorf("%s is already used by the worktree at %s", branch, other)
		}
		return w.checkout(id, branch)
	})
}

func (c *checkout) Stash(ctx context.Context, message string, untracked []string) (id string, err error) {
	err = c.in(ctx, func(w *Worktree) error {
		changed, _, err := w.status()
		if err != nil || len(changed)+len(untracked) == 0 {
			return err
		}
		head := c.g.commits[w.head].files
		s := stash{message: message, changed: map[string]*string{}, untracked: map[string]string{}}
		for _, p := range untracked {
			content, ok, err := w.read(p)
			if err != nil || !ok {
				return fmt.Errorf("stash %s: no such file: %v", p, err)
			}
			s.untracked[p] = content
			if err := w.remove(p); err != nil {
				return err
			}
		}
		for _, p := range changed {
			content, ok, err := w.read(p)
			if err != nil {
				return err
			}
			s.changed[p] = nil
			if ok {
				s.changed[p] = &content
			}
			if was, tracked := head[p]; tracked {
				err = w.write(p, was)
			} else {
				err = w.remove(p)
			}
			if err != nil {
				return err
			}
		}
		w.index = maps.Clone(head)
		id = c.g.commit(maps.Clone(head), w.head)
		w.repo.has[id] = true
		s.commit = id
		w.repo.stashes = append([]stash{s}, w.repo.stashes...)
		return nil
	})
	return id, err
}

func (c *checkout) PopStash(ctx context.Context, commit string) error {
	return c.in(ctx, func(w *Worktree) error {
		i := slices.IndexFunc(w.repo.stashes, func(s stash) bool { return s.commit == commit })
		if i < 0 {
			return vctrl.ErrNoStash
		}
		s := w.repo.stashes[i]
		base, now := c.g.commits[commit].files, c.g.commits[w.head].files
		for p := range s.changed {
			got, _, err := w.read(p)
			if err != nil || base[p] != now[p] || got != now[p] {
				return fmt.Errorf("%w: %s", vctrl.ErrStashConflict, p)
			}
		}
		for p := range s.untracked {
			if _, ok, err := w.read(p); ok || err != nil {
				return fmt.Errorf("%w: %s", vctrl.ErrStashConflict, p)
			}
		}
		for p, content := range s.changed {
			var err error
			if content == nil {
				err = w.remove(p)
			} else {
				err = w.write(p, *content)
			}
			if err != nil {
				return err
			}
		}
		for p, content := range s.untracked {
			if err := w.write(p, content); err != nil {
				return err
			}
		}
		w.repo.stashes = slices.Delete(w.repo.stashes, i, i+1)
		return nil
	})
}

func (c *checkout) HasStash(ctx context.Context, commit string) (has bool, err error) {
	err = c.in(ctx, func(w *Worktree) error {
		has = slices.ContainsFunc(w.repo.stashes, func(s stash) bool { return s.commit == commit })
		return nil
	})
	return has, err
}

func (c *checkout) AddWorktree(ctx context.Context, dir, commit string) (at string, err error) {
	err = c.in(ctx, func(w *Worktree) error {
		at = dir
		for i := 2; ; i++ {
			if _, err := os.Lstat(at); err != nil {
				break
			}
			at = fmt.Sprintf("%s-%d", dir, i)
		}
		_, err := w.add(at, commit, "")
		return err
	})
	return at, err
}

func (c *checkout) WorktreeOf(ctx context.Context, branch string) (dir string, err error) {
	err = c.in(ctx, func(w *Worktree) error {
		dir = c.g.worktreeOf(w, branch)
		return nil
	})
	return dir, err
}

// worktreeOf returns the worktree of the repository of w, other than w,
// that has branch checked out.
func (g *Git) worktreeOf(w *Worktree, branch string) string {
	for dir, other := range g.worktrees {
		if other != w && other.repo == w.repo && other.branch == branch {
			return dir
		}
	}
	return ""
}

func (c *checkout) SubmodulesChanged(ctx context.Context, from, to string) (changed bool, err error) {
	err = c.in(ctx, func(*Worktree) error {
		changed = c.g.commits[from].files[".gitmodules"] != c.g.commits[to].files[".gitmodules"]
		return nil
	})
	return changed, err
}

// UpdateSubmodules does nothing, as no worktree here has submodules set
// up.
func (c *checkout) UpdateSubmodules(ctx context.Context) error {
	return c.in(ctx, func(*Worktree) error { return nil })
}

// LFSMissing reports whether commit stores files in Git LFS, which isn't
// installed here.
func (c *checkout) LFSMissing(ctx context.Context, commit string) (missing bool) {
	_ = c.in(ctx, func(*Worktree) error {
		missing = strings.Contains(c.g.commits[commit].files[".gitattributes"], "filter=lfs")
		return nil
	})
	return missing
}

func (c *checkout) DeleteRefs(ctx context.Context, prefix string) error {
	return c.in(ctx, func(w *Worktree) error {
		maps.DeleteFunc(w.repo.refs, func(ref, _ string) bool { return strings.HasPrefix(ref, prefix) })
		return nil
	})
}
