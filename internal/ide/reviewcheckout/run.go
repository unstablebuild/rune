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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

// Env is what Run acts through. Run calls its methods off the UI
// goroutine, one at a time.
type Env interface {
	// World describes the slots for the review of t. A slot whose git
	// doesn't answer in time has no Git.
	World(ctx context.Context, t Target) (World, error)
	// Checkout returns the repository of the workspace of the focused
	// slot, and the file system of its host.
	Checkout() (vctrl.Checkout, workspaceapi.FileSystem)
	// Ask asks p, and returns the index of the option the user picked;
	// -1 when they dismissed it.
	Ask(ctx context.Context, p Prompt) (int, error)
	// Switch focuses the slot and, when run is set, runs the diffview
	// of the target in it.
	Switch(slot int, run bool) error
	// Open opens the workspace uri in the empty slot, and runs the
	// diffview of the target in it once it is ready.
	Open(slot int, uri workspaceapi.URI) error
	// Clone clones the repository of the pull request of t into dir, on
	// this machine, and returns its checkout.
	Clone(ctx context.Context, t Target, dir string) (vctrl.Checkout, error)
	// Trust remembers, for the session, that the user agreed to check
	// out the forks of author.
	Trust(author string)
	// Quiet gathers the notices of the files of the focused workspace
	// reloaded from disk until done, into one that names label.
	Quiet(label string) (done func())
	// Review opens the review o in the focused slot.
	Review(o Opening) error
	// Notify tells the user msg.
	Notify(msg string)
	// Progress says what Run does from then on, which takes a while.
	Progress(msg string)
}

// Opening is a review Run opens in the focused slot.
type Opening struct {
	// Range is the range of the review, as base..head commits.
	Range string
	// Lease, when set, is the checkout to put back when the review
	// closes.
	Lease *Lease
	// Sources are where to fetch the pull request from, as Fetch has
	// them.
	Sources []string
}

// retryDelay is how long Run waits for a head that the code host hasn't
// published yet, as one just pushed, before it fetches it again.
var retryDelay = 2 * time.Second

// maxSteps bounds the decisions of a Run.
const maxSteps = 8

// Run opens the review of t where Plan decides, asking the user what it
// says to ask. An error wrapping an idediff.NotPostableError says why in
// a sentence for the user.
func Run(ctx context.Context, env Env, t Target) error {
	w, err := env.World(ctx, t)
	if err != nil {
		return err
	}
	r := &runner{env: env, t: t, w: w}
	again := true
	for step := 0; again && err == nil; step++ {
		if step == maxSteps {
			err = fmt.Errorf("found no workspace to review %s in", t.Label())
			break
		}
		again, err = r.do(ctx, Plan(r.w, t))
	}
	if !r.opened && r.source != "" {
		// What was fetched for a review that didn't open goes.
		co, _ := env.Checkout()
		_ = co.DeleteRefs(context.WithoutCancel(ctx), t.RefPrefix())
	}
	return err
}

type runner struct {
	env Env
	t   Target
	w   World
	// source is where the pull request was fetched from, once it was.
	source string
	// opened is set once the review opened, or a workspace to open it.
	opened bool
}

// do carries d out, and reports whether to plan again.
func (r *runner) do(ctx context.Context, d Decision) (bool, error) {
	switch d := d.(type) {
	case Prompt:
		i, err := r.env.Ask(ctx, d)
		if err != nil || i < 0 || i >= len(d.Options) || d.Options[i].Then == nil {
			return false, err
		}
		return r.do(ctx, d.Options[i].Then)
	case Fail:
		return false, idediff.NotPostable("%s", d.Message)
	case Trust:
		r.env.Trust(d.Author)
		if r.w.Trusted == nil {
			r.w.Trusted = map[string]bool{}
		}
		r.w.Trusted[strings.ToLower(d.Author)] = true
		return true, nil
	case Switch:
		return false, r.opening(r.env.Switch(d.Slot, d.Run))
	case Fetch:
		return true, r.fetch(ctx, d.Sources)
	case Review:
		return false, r.opening(r.review(ctx, nil))
	case CheckOut:
		return false, r.opening(r.checkOut(ctx, d.Stash))
	case Open:
		return false, r.opening(r.open(ctx, d))
	case AddWorktree:
		return false, r.opening(r.addWorktree(ctx, d.Slot))
	}
	return false, fmt.Errorf("unknown decision %T", d)
}

// opening records that the review opened, or a workspace to open it,
// unless err.
func (r *runner) opening(err error) error {
	if err == nil {
		r.opened = true
	}
	return err
}

// progress says that Run does what doing says to the target.
func (r *runner) progress(doing string) {
	r.env.Progress(fmt.Sprintf("%s %s…", doing, r.t.Label()))
}

func (r *runner) focused() Slot {
	return r.w.Slots[r.w.Focused]
}

// fetch fetches the pull request into the repository of the focused
// slot, and finds the untracked files its checkout would overwrite.
func (r *runner) fetch(ctx context.Context, sources []string) error {
	co, _ := r.env.Checkout()
	g := r.focused().Git
	if r.t.Pull != nil {
		r.progress("Fetching")
		src, err := fetchPull(ctx, co, r.t, sources, g.State.Shallow)
		if err != nil {
			return err
		}
		r.source = src
	}
	over, err := co.Tracked(ctx, r.t.Head, g.State.Untracked)
	if err != nil {
		return err
	}
	g.Fetched, g.Overwritten = true, over
	return nil
}

func refspecs(t Target) []string {
	p := t.RefPrefix()
	ret := []string{"+" + t.HeadRef + ":" + p + "head"}
	if b := t.Pull.BaseRef; b != "" {
		ret = append(ret, "+refs/heads/"+b+":"+p+"base")
	}
	return ret
}

// fetchPull fetches the head and the base of the pull request of t into
// co from the first of sources that has them, and the history back to
// where they part, should co be shallow. It returns the source it
// fetched from.
func fetchPull(ctx context.Context, co vctrl.Checkout, t Target, sources []string, shallow bool) (string, error) {
	specs := refspecs(t)
	err := errors.New("nowhere to fetch from")
	var source string
	for _, src := range sources {
		if err = co.Fetch(ctx, src, specs...); err == nil {
			source = src
			break
		}
	}
	if err != nil {
		return "", explain(t, err)
	}
	if !co.HasCommit(ctx, t.Head) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(retryDelay):
		}
		if err := co.Fetch(ctx, source, specs...); err != nil {
			return "", explain(t, err)
		}
		if !co.HasCommit(ctx, t.Head) {
			return "", idediff.NotPostable("%s hasn't published %s's latest commit yet: try again in a moment.",
				t.HostName, t.Label())
		}
	}
	if !shallow {
		return source, nil
	}
	for _, depth := range []int{100, 1000, 0} {
		if _, err := mergeBase(ctx, co, t); err == nil {
			break
		}
		if err := co.Deepen(ctx, source, depth, specs...); err != nil {
			return "", explain(t, err)
		}
	}
	return source, nil
}

// explain says how to get past a fetch of the pull request of t that
// failed for want of credentials.
func explain(t Target, err error) error {
	msg := err.Error()
	for _, s := range []string{"terminal prompts disabled", "could not read Username", "Authentication failed"} {
		if strings.Contains(msg, s) {
			login := "gh auth setup-git"
			if t.Pull.Provider == vctrlcmd.ProviderGitLab {
				login = "glab auth login"
			}
			return idediff.NotPostable("Run %s to fetch %s.", login, t.Pull.Slug)
		}
	}
	return fmt.Errorf("fetch %s: %w", t.Label(), err)
}

// mergeBase returns the commit the changes of the pull request of t
// start from.
func mergeBase(ctx context.Context, co vctrl.Checkout, t Target) (string, error) {
	p := t.Pull
	err := errors.New("no base")
	for _, base := range []string{t.RefPrefix() + "base", p.Base, p.MergeBase} {
		if base == "" {
			continue
		}
		var mb string
		if mb, err = co.MergeBase(ctx, base, t.Head); err == nil {
			return mb, nil
		}
	}
	return "", err
}

// review opens the review in the focused slot, whose HEAD is the head.
func (r *runner) review(ctx context.Context, lease *Lease) error {
	if r.t.Pull == nil {
		return r.env.Review(Opening{Range: r.t.Base + ".." + r.t.Head, Lease: lease})
	}
	co, _ := r.env.Checkout()
	mb, err := mergeBase(ctx, co, r.t)
	if err != nil && r.source == "" {
		g := r.focused().Git
		base, _ := r.t.match(g.Remotes)
		r.progress("Fetching")
		if r.source, err = fetchPull(ctx, co, r.t, r.t.sources(base), g.State.Shallow); err != nil {
			return err
		}
		mb, err = mergeBase(ctx, co, r.t)
	}
	if err != nil {
		return fmt.Errorf("find where %s starts: %w", r.t.Label(), err)
	}
	sources := []string{r.source}
	if r.source == "" {
		base, _ := r.t.match(r.focused().Git.Remotes)
		sources = r.t.sources(base)
	}
	return r.env.Review(Opening{Range: mb + ".." + r.t.Head, Lease: lease, Sources: sources})
}

// checkOut checks the head out in the focused slot, and opens the review
// there.
func (r *runner) checkOut(ctx context.Context, stash bool) error {
	co, fsys := r.env.Checkout()
	r.progress("Checking out")
	done := r.env.Quiet(r.t.Label())
	lease, err := Take(ctx, co, fsys, r.t.Arg, r.t.Label(), r.t.Head, r.t.RefPrefix(), stash)
	done()
	if err != nil {
		return fmt.Errorf("check out %s: %w", r.t.Label(), err)
	}
	r.notices(ctx, co, lease.Commit)
	if err := r.review(ctx, lease); err != nil {
		if msg, rerr := lease.Release(ctx); rerr == nil {
			r.env.Notify(msg)
		}
		return err
	}
	return nil
}

// notices updates the submodules set up, and says what the checkout of
// the head from prior can't do.
func (r *runner) notices(ctx context.Context, co vctrl.Checkout, prior string) {
	if changed, err := co.SubmodulesChanged(ctx, prior, r.t.Head); err == nil && changed {
		r.env.Notify(fmt.Sprintf("%s changes submodules: run git submodule update --init to fetch them.", r.t.Label()))
	}
	if err := co.UpdateSubmodules(ctx); err != nil {
		r.env.Notify(fmt.Sprintf("Update the submodules of %s: %v", r.t.Label(), err))
	}
	if co.LFSMissing(ctx, r.t.Head) {
		r.env.Notify(fmt.Sprintf("%s stores files in Git LFS, which isn't installed: they show as pointers.", r.t.Label()))
	}
}

// open opens the directory of d in its slot, cloning the pull request
// into it first when d says.
func (r *runner) open(ctx context.Context, d Open) error {
	if d.Clone {
		r.env.Progress(fmt.Sprintf("Cloning %s…", r.t.Pull.Slug))
		co, err := r.env.Clone(ctx, r.t, d.Dir)
		if err != nil {
			return err
		}
		r.progress("Fetching")
		if _, err := fetchPull(ctx, co, r.t, []string{"origin"}, false); err != nil {
			return err
		}
		r.progress("Checking out")
		if err := co.Detach(ctx, r.t.Head); err != nil {
			return fmt.Errorf("check out %s: %w", r.t.Label(), err)
		}
	}
	uri, err := workspaceapi.ParseURI("file://" + d.Dir)
	if err != nil {
		return err
	}
	return r.env.Open(d.Slot, uri)
}

// addWorktree adds a worktree of the repository of the focused slot at
// the head, and opens it in slot at the directory the focused workspace
// is at in its repository, when the head has it.
func (r *runner) addWorktree(ctx context.Context, slot int) error {
	co, fsys := r.env.Checkout()
	r.progress("Checking out")
	s := r.focused()
	st := s.Git.State
	dir, err := co.AddWorktree(ctx, WorktreeDir(r.w.InstallDir, st.CommonDir, r.t.WorktreeName()), r.t.Head)
	if err != nil {
		return fmt.Errorf("add a worktree for %s: %w", r.t.Label(), err)
	}
	if rel, ok := strings.CutPrefix(s.URI.Path(), st.Root+"/"); ok {
		if fi, err := fsys.Stat(path.Join(dir, rel)); err == nil && fi.IsDir() {
			dir = path.Join(dir, rel)
		}
	}
	uri, err := workspaceapi.WithPath(s.URI, dir)
	if err != nil {
		return err
	}
	return r.env.Open(slot, uri)
}

// WorktreeDir is where a worktree named name of the repository whose
// git directory is commonDir goes, under the data directory installDir
// of its host: where the worktreenew command puts it.
func WorktreeDir(installDir, commonDir, name string) string {
	root := path.Dir(commonDir)
	sum := sha256.Sum256([]byte(root))
	return path.Join(installDir, "worktrees", path.Base(root)+"-"+hex.EncodeToString(sum[:])[:4], name)
}
