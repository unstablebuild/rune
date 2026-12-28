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
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/vctrl"
)

// revisions is the vctrl.Revisions of the repository holding dir. It
// finds no renames, and its hunks have no Section.
type revisions struct {
	g   *Git
	dir string
}

var _ vctrl.Revisions = (*revisions)(nil)

func (r *revisions) in(ctx context.Context, fn func(w *Worktree) error) error {
	return (&checkout{g: r.g, dir: r.dir}).in(ctx, fn)
}

// Diff is not supported.
func (r *revisions) Diff(context.Context, workspaceapi.URI) (vctrl.FileDiff, error) {
	return vctrl.FileDiff{}, vctrl.ErrUnsupported
}

// WorkingDiff is not supported.
func (r *revisions) WorkingDiff(context.Context, workspaceapi.URI, int) ([]vctrl.FileDiff, error) {
	return nil, vctrl.ErrUnsupported
}

func (r *revisions) CurrentCommit(ctx context.Context, _ workspaceapi.URI) (id string, err error) {
	err = r.in(ctx, func(w *Worktree) error {
		id = w.head
		return nil
	})
	return id, err
}

func (r *revisions) ShortRef(ctx context.Context, _ workspaceapi.URI) (ref string, err error) {
	err = r.in(ctx, func(w *Worktree) error {
		ref = cmp.Or(w.branch, "HEAD")
		return nil
	})
	return ref, err
}

func (r *revisions) RemoteURL(ctx context.Context, _ workspaceapi.URI, name string) (url string, err error) {
	err = r.in(ctx, func(w *Worktree) error {
		for _, remote := range w.repo.remotes {
			if remote.Name == name {
				url = remote.URL
				return nil
			}
		}
		return fmt.Errorf("no such remote %q", name)
	})
	return url, err
}

func (r *revisions) ListRemotes(ctx context.Context, _ workspaceapi.URI) (names []string, err error) {
	err = r.in(ctx, func(w *Worktree) error {
		for _, remote := range w.repo.remotes {
			names = append(names, remote.Name)
		}
		return nil
	})
	return names, err
}

func (r *revisions) RelPath(ctx context.Context, file string) (rel string, err error) {
	err = r.in(ctx, func(w *Worktree) (err error) {
		rel, err = filepath.Rel(w.root, file)
		return err
	})
	return rel, err
}

func (r *revisions) RepoRoot(ctx context.Context) (root string, err error) {
	err = r.in(ctx, func(w *Worktree) error {
		root = w.root
		return nil
	})
	return root, err
}

func (r *revisions) MergeBase(ctx context.Context, a, b string) (string, error) {
	return (&checkout{g: r.g, dir: r.dir}).MergeBase(ctx, a, b)
}

func (r *revisions) ParseRange(ctx context.Context, spec string) (rng vctrl.Range, err error) {
	err = r.in(ctx, func(w *Worktree) (err error) {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			rng = vctrl.Range{Base: "HEAD", BaseName: "HEAD"}
			return nil
		}
		a, b, isRange := strings.Cut(spec, "..")
		b, symmetric := strings.CutPrefix(b, ".")
		a, b = cmp.Or(strings.TrimSpace(a), "HEAD"), cmp.Or(strings.TrimSpace(b), "HEAD")
		from, err := w.resolve(a)
		if err != nil {
			return err
		}
		to, err := w.resolve(b)
		if err != nil {
			return err
		}
		if symmetric || !isRange {
			if from, err = r.g.mergeBase(from, to); err != nil {
				return err
			}
		}
		rng = vctrl.Range{Base: from, BaseName: a}
		if isRange {
			rng.Head, rng.HeadName, rng.HeadCheckedOut = to, b, to == w.head
		}
		return nil
	})
	return rng, err
}

// side returns the files of rev, or the tracked ones of the worktree when
// rev is empty.
func (r *revisions) side(w *Worktree, rev string) (map[string]string, error) {
	if rev != "" {
		id, err := w.resolve(rev)
		if err != nil {
			return nil, err
		}
		return r.g.commits[id].files, nil
	}
	files := map[string]string{}
	for p := range w.index {
		content, ok, err := w.read(p)
		if err != nil {
			return nil, err
		}
		if ok {
			files[p] = content
		}
	}
	return files, nil
}

func (r *revisions) ChangedFiles(ctx context.Context, rng vctrl.Range) (ret []vctrl.FileChange, err error) {
	err = r.in(ctx, func(w *Worktree) error {
		base, err := r.side(w, rng.Base)
		if err != nil {
			return err
		}
		head, err := r.side(w, rng.Head)
		if err != nil {
			return err
		}
		dirty, untracked, err := w.status()
		if err != nil {
			return err
		}
		add := func(c vctrl.FileChange, was, is string) {
			for _, h := range vctrl.LineDiff([]byte(was), []byte(is)).Hunks {
				for line := range strings.Lines(h.Body) {
					switch line[0] {
					case '+':
						c.Adds++
					case '-':
						c.Dels++
					}
				}
			}
			c.InWorktree = c.NewPath != "" &&
				(rng.Head == "" || (rng.HeadCheckedOut && !slices.Contains(dirty, c.NewPath)))
			ret = append(ret, c)
		}
		for p, was := range base {
			switch is, ok := head[p]; {
			case !ok:
				add(vctrl.FileChange{OldPath: p, Status: vctrl.ChangeDeleted}, was, "")
			case is != was:
				add(vctrl.FileChange{OldPath: p, NewPath: p, Status: vctrl.ChangeModified}, was, is)
			}
		}
		for p, is := range head {
			if _, ok := base[p]; !ok {
				add(vctrl.FileChange{NewPath: p, Status: vctrl.ChangeAdded}, "", is)
			}
		}
		if rng.Head == "" {
			for _, p := range untracked {
				is, _, err := w.read(p)
				if err != nil {
					return err
				}
				add(vctrl.FileChange{NewPath: p, Status: vctrl.ChangeUntracked}, "", is)
			}
		}
		slices.SortFunc(ret, func(a, b vctrl.FileChange) int { return strings.Compare(a.Path(), b.Path()) })
		return nil
	})
	return ret, err
}

func (r *revisions) RangeDiff(
	ctx context.Context, rng vctrl.Range, f vctrl.FileChange,
) (d vctrl.FileDiff, err error) {
	var was, is []byte
	if f.OldPath != "" {
		if was, err = r.FileAt(ctx, rng.Base, f.OldPath); err != nil {
			return vctrl.FileDiff{}, err
		}
	}
	if f.NewPath != "" {
		if is, err = r.FileAt(ctx, rng.Head, f.NewPath); err != nil {
			return vctrl.FileDiff{}, err
		}
	}
	d = vctrl.LineDiff(was, is)
	d.OrigName, d.NewName = cmp.Or(f.OldPath, "/dev/null"), cmp.Or(f.NewPath, "/dev/null")
	return d, nil
}

func (r *revisions) FileAt(ctx context.Context, rev, path string) (content []byte, err error) {
	err = r.in(ctx, func(w *Worktree) error {
		if rev == "" {
			s, ok, err := w.read(path)
			if err != nil || !ok {
				return fmt.Errorf("read %s: no such file: %v", path, err)
			}
			content = []byte(s)
			return nil
		}
		id, err := w.resolve(rev)
		if err != nil {
			return err
		}
		s, ok := r.g.commits[id].files[path]
		if !ok {
			return fmt.Errorf("%s does not exist in %s", path, rev)
		}
		content = []byte(s)
		return nil
	})
	return content, err
}
