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

// Package reviewcheckout checks out the commits a review shows, so the
// tools of the workspace read them, and puts the checkout back when the
// review closes. Plan decides where a review opens; Run carries the
// decision out; a Lease puts back what it changed.
package reviewcheckout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sync"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
)

// Record is what a Lease keeps of a checkout, in the git directory of
// the worktree, so a review a crash cut short can be put back.
type Record struct {
	// Target is what the review reviews, as the diffview command takes
	// it.
	Target string `json:"target"`
	// Label names the target in notices, as "#12".
	Label string `json:"label"`
	// Branch is the branch HEAD was on, empty when it was detached at
	// Commit, the commit it was at.
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit"`
	// Head is the commit the review checked out.
	Head string `json:"head"`
	// Stash is the commit of the stash of the changes put aside, empty
	// when none were.
	Stash string `json:"stash,omitempty"`
	// Refs is the prefix of the refs fetched for the review, deleted with
	// the record.
	Refs string `json:"refs,omitempty"`
}

// StashMessage is the message of the stash of the changes put aside to
// review label.
func StashMessage(label string) string {
	return "rune: before reviewing " + label
}

// recordPath is where the record of the worktree of the git directory
// gitDir is.
func recordPath(gitDir string) string {
	return path.Join(gitDir, "rune", "review.json")
}

// Lease is a checkout a review made, which it puts back when the review
// closes. Its methods run off the UI goroutine.
type Lease struct {
	co   vctrl.Checkout
	fs   workspaceapi.FileSystem
	path string

	mu sync.Mutex
	Record
}

// Take checks out head to review what target and label say: it stashes
// the changes of the tracked files, and the untracked files head
// overwrites, when stash is set, and records how to put them back. A
// checkout that fails pops the stash back and leaves nothing changed.
func Take(
	ctx context.Context, co vctrl.Checkout, fsys workspaceapi.FileSystem,
	target, label, head, refs string, stash bool,
) (*Lease, error) {
	s, err := co.State(ctx)
	if err != nil {
		return nil, err
	}
	if s.Head == "" {
		return nil, fmt.Errorf("%s has no commit to come back to", s.Branch)
	}
	if left, ok, err := Leftover(ctx, co, fsys); err != nil {
		return nil, err
	} else if ok {
		return nil, idediff.NotPostable("%s: run diffview restore to put it back first.", left.Notice())
	}
	l := &Lease{co: co, fs: fsys, path: recordPath(s.GitDir), Record: Record{
		Target: target, Label: label, Branch: s.Branch, Commit: s.Head, Head: head, Refs: refs,
	}}
	if stash {
		overwritten, err := co.Tracked(ctx, head, s.Untracked)
		if err != nil {
			return nil, err
		}
		if l.Stash, err = co.Stash(ctx, StashMessage(label), overwritten); err != nil {
			return nil, fmt.Errorf("stash your changes: %w", err)
		}
	}
	if err := l.write(); err != nil {
		return nil, errors.Join(err, l.unstash(ctx))
	}
	if err := co.Detach(ctx, head); err != nil {
		return nil, errors.Join(err, l.unstash(ctx), l.remove())
	}
	return l, nil
}

// unstash pops the stash Take made back.
func (l *Lease) unstash(ctx context.Context) error {
	if l.Stash == "" {
		return nil
	}
	return l.co.PopStash(ctx, l.Stash)
}

// Leftover returns the lease a review of the worktree co checks out left
// unreleased, as when Rune quit before the review closed; false when
// none did.
func Leftover(ctx context.Context, co vctrl.Checkout, fsys workspaceapi.FileSystem) (*Lease, bool, error) {
	s, err := co.State(ctx)
	if err != nil {
		return nil, false, err
	}
	l := &Lease{co: co, fs: fsys, path: recordPath(s.GitDir)}
	f, err := fsys.OpenFile(l.path, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(b, &l.Record); err != nil || l.Commit == "" || l.Head == "" {
		return nil, false, fmt.Errorf("read %s: not a review record", l.path)
	}
	return l, true, nil
}

func (l *Lease) write() error {
	b, err := json.Marshal(l.Record)
	if err != nil {
		return err
	}
	if err := l.fs.MkdirAll(path.Dir(l.path), 0o755); err != nil {
		return err
	}
	f, err := l.fs.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (l *Lease) remove() error {
	if err := l.fs.Remove(l.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Notice says the checkout is still at the head of the review, as when
// Rune quit before the review closed.
func (l *Lease) Notice() string {
	return fmt.Sprintf("This checkout is still at %s from an unfinished review", l.Label)
}

// prior names what HEAD was on, as "main" or "abc1234".
func (l *Lease) prior() string {
	if l.Branch != "" {
		return l.Branch
	}
	return short(l.Commit)
}

func short(commit string) string {
	return commit[:min(len(commit), 7)]
}

// stashNote says where the stash is, when there is one.
func (l *Lease) stashNote() string {
	if l.Stash == "" {
		return ""
	}
	return fmt.Sprintf(" Your earlier changes are in the stash «%s».", StashMessage(l.Label))
}

// Release puts the checkout back, as the review closes, unless it
// changed during the review: then it stays, and the record with it, for
// Restore. It returns the notice of what became of the checkout.
func (l *Lease) Release(ctx context.Context) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.co.State(ctx)
	if err != nil {
		return "", err
	}
	if s.Head != l.Head || s.Dirty() {
		return fmt.Sprintf("The checkout stays at %s because it changed during the review: "+
			"run diffview restore to put %s back.%s", l.Label, l.prior(), l.stashNote()), nil
	}
	return l.restore(ctx, "")
}

// Restore puts the checkout back on the user's say, as diffview restore
// does: the commits made during the review stay where they are, and a
// checkout with changes stays until they are committed or stashed. A
// checkout the user moved elsewhere has nothing to put back: Restore
// then forgets the lease.
func (l *Lease) Restore(ctx context.Context) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, err := l.co.State(ctx)
	if err != nil {
		return "", err
	}
	switch {
	case s.Dirty():
		return fmt.Sprintf("Commit or stash your changes, then run diffview restore to put %s back.", l.prior()), nil
	case s.Head == l.Head:
		return l.restore(ctx, "")
	case s.Branch == "" && l.co.IsAncestor(ctx, l.Head, s.Head):
		return l.restore(ctx, fmt.Sprintf(" The commits you made during the review are at %s.", short(s.Head)))
	}
	if err := l.forget(ctx); err != nil {
		return "", err
	}
	return fmt.Sprintf("The checkout moved on since the review of %s: there's nothing to put back.%s",
		l.Label, l.stashNote()), nil
}

// restore checks out what HEAD was on, pops the stash, and forgets the
// lease; note ends the notice of a restore.
func (l *Lease) restore(ctx context.Context, note string) (string, error) {
	if l.Branch != "" {
		wt, err := l.co.WorktreeOf(ctx, l.Branch)
		if err != nil {
			return "", err
		}
		if wt != "" {
			return fmt.Sprintf("The checkout stays at %s because %s is checked out in %s.%s",
				l.Label, l.Branch, wt, l.stashNote()), nil
		}
		err = l.co.Switch(ctx, l.Branch)
		if err != nil {
			return "", fmt.Errorf("put %s back: %w", l.Branch, err)
		}
	} else if err := l.co.Detach(ctx, l.Commit); err != nil {
		return "", fmt.Errorf("put %s back: %w", short(l.Commit), err)
	}
	msg := "Back on " + l.prior() + "."
	if l.Stash != "" {
		msg = l.pop(ctx)
	}
	if err := l.forget(ctx); err != nil {
		return "", err
	}
	return msg + note, nil
}

// pop pops the stash onto the checkout put back, unless it moved on from
// the commit the stash was made at, and says how it went.
func (l *Lease) pop(ctx context.Context) string {
	kept := fmt.Sprintf("Back on %s, but your earlier changes don't apply to it: they're in the stash «%s».",
		l.prior(), StashMessage(l.Label))
	if base, err := l.co.Resolve(ctx, l.Stash+"^1"); err != nil {
		return kept
	} else if s, err := l.co.State(ctx); err != nil || s.Head != base {
		return kept
	}
	switch err := l.co.PopStash(ctx, l.Stash); {
	case errors.Is(err, vctrl.ErrNoStash):
		return "Back on " + l.prior() + "."
	case err != nil:
		return kept
	}
	return "Back on " + l.prior() + ", with your changes."
}

// move checks out head, the head of the review now, in place of the
// head it checked out, unless the checkout changed during the review.
func (l *Lease) move(ctx context.Context, head string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.co.Detach(ctx, head); err != nil {
		return err
	}
	l.Head = head
	return l.write()
}

// forget deletes the record and the refs of the review.
func (l *Lease) forget(ctx context.Context) error {
	if l.Refs != "" {
		if err := l.co.DeleteRefs(ctx, l.Refs); err != nil {
			return err
		}
	}
	return l.remove()
}
