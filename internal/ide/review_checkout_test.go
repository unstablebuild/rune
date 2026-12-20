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

package ide

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/handler/handlertest"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl/hostcli/hostclitest"
	"unstable.build/rune/internal/ide/vctrl/testgit"
	"unstable.build/rune/internal/term/programstatus"
)

const pullURL12 = "https://github.com/acme/widget/pull/12"

func TestReviewPullRequestChecksOutInPlace(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t)
	r.diffview(t, pullURL12)
	r.waitReviewing(t, "github.com/acme/widget#12")
	assert.Equal(t, r.f.Head, r.head(t), "the head is checked out")
	assert.Equal(t, "", r.branch(t), "detached")
	assert.Equal(t, "a1\nA2\na3\n", r.read(t, "alpha.txt"), "the code the review jumps to is the head's")
	assert.Equal(t, []string{"refs/rune/reviews/12/base", "refs/rune/reviews/12/head"}, r.refs(t))

	handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
		{Expected: reviewFrame12},
		{InputSequence: "q", Expected: noReviewFrame},
	})
	r.waitReleased(t)
	assert.Equal(t, "main", r.branch(t))
	assert.Equal(t, r.f.Main, r.head(t))
	assert.Empty(t, r.refs(t), "the refs of the review are gone")
}

func TestReviewPullRequestWhenBusy(t *testing.T) {
	t.Parallel()
	busy := []struct {
		name  string
		make  func(t *testing.T, r *reviewRig)
		frame string
	}{
		{
			name: "uncommitted changes",
			make: func(t *testing.T, r *reviewRig) { r.write(t, "alpha.txt", "edited\n") },
			frame: strings.Join([]string{
				"┌──────────────────────────────────────────────────────────────────────────────┐",
				"│                                                                              │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"█●██████████████████████████████████████████████████████████████████████████████",
				"│                                                                              │",
				"│  Review #12 «Fix argv quoting» here? widget has uncommitted changes.         │",
				"│                                                                              │",
				"│                                                                              │",
				"│         Review in a new workspace            Stash and review here           │",
				"│                                                                              │",
				"│                                   Cancel                                     │",
				"└──────────────────────────────────────────────────────────────────────────────┘",
				"│                                                                              │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│1 1  2 2                                                                      │",
				"└─────━━━──────────────────────────────────────────────────────────────────────┘",
			}, "\n"),
		},
		{
			name: "an unsaved file",
			make: func(t *testing.T, r *reviewRig) {
				r.edit(t, "README.md")
				handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{{
					InputSequence: "ix<esc>", Expected: strings.Join([]string{
						"┌━━━━━━━━━━━━──────────────────────────────────────────────────────────────────┐",
						"│o README.md*                                                                  │",
						"├──────────────────────────────────────────────────────────────────────────────┤",
						"│▐# widget                                                                     │",
						"│                                                                              │",
						"│                                                                              │",
						"│                                                                              │",
						"│                                                                              │",
						"│                                                                              │",
						"│                                                                              │",
						"│                                                                              │",
						"│                                                                              │",
						"│                                                                        NORMAL│",
						"├──────────────────────────────────────────────────────────────────────────────┤",
						"│1 1  2 2                                                                      │",
						"└─────━━━──────────────────────────────────────────────────────────────────────┘",
					}, "\n"),
				}})
			},
			frame: strings.Join([]string{
				"┌──────────────────────────────────────────────────────────────────────────────┐",
				"│o README.md*                                                                  │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"█●██████████████████████████████████████████████████████████████████████████████",
				"│                                                                              │",
				"│  Review #12 «Fix argv quoting» here? widget has an unsaved file.             │",
				"│                                                                              │",
				"│                                                                              │",
				"│         Review in a new workspace            Stash and review here           │",
				"│                                                                              │",
				"│                                   Cancel                                     │",
				"└──────────────────────────────────────────────────────────────────────────────┘",
				"│                                                                        NORMAL│",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│1 1  2 2                                                                      │",
				"└─────━━━──────────────────────────────────────────────────────────────────────┘",
			}, "\n"),
		},
		{
			name: "an agent chat in progress",
			make: func(t *testing.T, r *reviewRig) {
				chat := mustURI(t, "rune-agent://model/brave-fox")
				r.m.locked(func() {
					w := r.m.workspaces[r.m.focus]
					r.m.status.SetTabStatus(w.uri, &w.ex.comp, chat,
						programstatus.Report{State: programstatus.Working, Progress: -1})
				})
			},
			frame: strings.Join([]string{
				"┌──────────────────────────────────────────────────────────────────────────────┐",
				"│                                                                              │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"█●██████████████████████████████████████████████████████████████████████████████",
				"│                                                                              │",
				"│  Review #12 «Fix argv quoting» here? widget has an agent chat in progress.   │",
				"│                                                                              │",
				"│                                                                              │",
				"│                                                                              │",
				"│         Review in a new workspace            Stash and review here           │",
				"│                                                                              │",
				"│                                   Cancel                                     │",
				"└──────────────────────────────────────────────────────────────────────────────┘",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│1 1  2 2                                                                      │",
				"└─────━━━──────────────────────────────────────────────────────────────────────┘",
			}, "\n"),
		},
		{
			name: "a rebase in progress",
			make: func(t *testing.T, r *reviewRig) {
				r.git(t, "checkout", "-q", "-b", "other")
				r.write(t, "alpha.txt", "a1\nX2\na3\n")
				r.git(t, "commit", "-q", "-am", "X2")
				r.git(t, "checkout", "-q", "main")
				r.write(t, "alpha.txt", "a1\nY2\na3\n")
				r.git(t, "commit", "-q", "-am", "Y2")
				out, err := testgit.Command(t, r.dir, "rebase", "other").CombinedOutput()
				require.Error(t, err, "the rebase conflicts: %s", out)
			},
			frame: strings.Join([]string{
				"┌──────────────────────────────────────────────────────────────────────────────┐",
				"│                                                                              │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│       █●█████████████████████████████████████████████████████████████        │",
				"│       │                                                             │        │",
				"│       │  Review #12 «Fix argv quoting» here? widget has a rebase    │        │",
				"│       │  in progress and uncommitted changes.                       │        │",
				"│       │                                                             │        │",
				"│       │                                                             │        │",
				"│       │                                                             │        │",
				"│       │                                                             │        │",
				"│       │    Review in a new workspace            Cancel              │        │",
				"│       └─────────────────────────────────────────────────────────────┘        │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│1 1  2 2                                                                      │",
				"└─────━━━──────────────────────────────────────────────────────────────────────┘",
			}, "\n"),
		},
	}
	for _, tt := range busy {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newReviewRig(t)
			tt.make(t, r)
			before := r.head(t)
			r.diffview(t, pullURL12)
			r.waitPrompting(t)
			handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
				{Expected: tt.frame},
			})
			assert.Equal(t, before, r.head(t), "nothing changes before the answer")
		})
	}
}

func TestReviewPullRequestWhenBusyAnswers(t *testing.T) {
	t.Parallel()
	t.Run("review in a new workspace", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		r.write(t, "alpha.txt", "edited\n")
		r.diffview(t, pullURL12)
		r.waitPrompting(t)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{InputSequence: "<enter>", Expected: noReviewFrame},
		})
		r.waitReviewing(t, "github.com/acme/widget#12")
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{Expected: worktreeReviewFrame12},
		})
		var dir string
		r.m.locked(func() { dir = r.m.workspaces[r.m.focus].uri.Path() })
		assert.Equal(t, "pr-12", filepath.Base(dir))
		assert.Equal(t, r.f.Head, strings.TrimSpace(string(testgit.Run(t, dir, "rev-parse", "HEAD"))))
		assert.Equal(t, "main", r.branch(t), "the first workspace stays")
		assert.Equal(t, "edited\n", r.read(t, "alpha.txt"))
	})
	t.Run("stash and review here", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		r.write(t, "alpha.txt", "edited\n")
		r.diffview(t, pullURL12)
		r.waitPrompting(t)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{InputSequence: "<right><enter>", Expected: noReviewFrame},
		})
		r.waitReviewing(t, "github.com/acme/widget#12")
		assert.Equal(t, r.f.Head, r.head(t))
		assert.Equal(t, "a1\nA2\na3\n", r.read(t, "alpha.txt"))

		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{InputSequence: "q", Expected: noReviewFrame},
		})
		r.waitReleased(t)
		assert.Equal(t, "main", r.branch(t))
		assert.Equal(t, "edited\n", r.read(t, "alpha.txt"), "the stash is popped")
		assert.Empty(t, r.git(t, "stash", "list"))
	})
	t.Run("cancel", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		r.write(t, "alpha.txt", "edited\n")
		r.diffview(t, pullURL12)
		r.waitPrompting(t)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{InputSequence: "<right><right><enter>", Expected: noReviewFrame},
		})
		r.waitUntil(t, "the fetched refs to go", func() bool { return len(r.refs(t)) == 0 })
		assert.Equal(t, "main", r.branch(t))
		assert.Equal(t, r.f.Main, r.head(t))
		assert.Equal(t, "edited\n", r.read(t, "alpha.txt"))
	})
}

func TestReviewPullRequestShowsWhatItWaitsFor(t *testing.T) {
	t.Parallel()
	// lookUp has r look #12 up until answer is called, which has it fail
	// with err, if any.
	lookUp := func(t *testing.T, r *reviewRig) (e *ex, answer func(err error)) {
		t.Helper()
		gate := make(chan error)
		r.m.locked(func() {
			r.m.hostRunner = func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
				if err := <-gate; err != nil {
					return nil, err
				}
				return r.script.Run(ctx, name, args, stdin)
			}
			e = r.m.focusEx()
			e.loading.cfg = loadingCardConfig{enabled: true, frames: []string{"*"}}
		})
		r.diffview(t, pullURL12)
		r.waitUntil(t, "the card", func() bool { return e.loading.content != nil })
		return e, func(err error) {
			if err != nil {
				gate <- err
			}
			close(gate)
		}
	}
	waiting := func(r *reviewRig, e *ex) (loads int, msg string) {
		r.m.locked(func() { loads, msg = len(e.loading.loads), e.loading.message() })
		return loads, msg
	}
	t.Run("until it opens", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		e, answer := lookUp(t, r)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{Expected: strings.Join([]string{
				"┌──────────────────────────────────────────────────────────────────────────────┐",
				"│                                                                              │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│                                                                              │",
				"│                                                                              │",
				"│                                                                              │",
				"│          ┌────────────────────────────────────────────────────────┐          │",
				"│          │  * Looking up https://github.com/acme/widget/pull/12…  │          │",
				"│          └────────────────────────────────────────────────────────┘          │",
				"│                                                                              │",
				"│                                                                              │",
				"│                                                                              │",
				"│                                                                              │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│1 1  2 2                                                                      │",
				"└─────━━━──────────────────────────────────────────────────────────────────────┘",
			}, "\n")},
		})
		answer(nil)
		r.waitReviewing(t, "github.com/acme/widget#12")
		r.waitUntil(t, "nothing to load", func() bool { return len(e.loading.loads) == 0 })
	})
	t.Run("but not while it asks", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		r.write(t, "alpha.txt", "edited\n")
		e, answer := lookUp(t, r)
		answer(nil)
		r.waitPrompting(t)
		loads, msg := waiting(r, e)
		assert.Equal(t, 1, loads)
		assert.Empty(t, msg)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{InputSequence: "<right><right><enter>", Expected: noReviewFrame},
		})
		r.waitUntil(t, "nothing to load", func() bool { return len(e.loading.loads) == 0 })
	})
	t.Run("until it fails", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		e, answer := lookUp(t, r)
		answer(errors.New("the server hung up"))
		r.waitUntil(t, "nothing to load", func() bool { return len(e.loading.loads) == 0 })
	})
}

func TestReviewPullRequestInTheEmptySlotClones(t *testing.T) {
	t.Parallel()
	r := newReviewRigWithout(t)
	clone := r.scriptClone(t)
	r.m.locked(func() { r.m.switchToWorkspace(4) })
	r.diffview(t, pullURL12)
	r.waitReviewing(t, "github.com/acme/widget#12")

	slot, dir := r.focused(t)
	assert.Equal(t, 4, slot, "the review opens in the slot it was asked in")
	assert.Equal(t, clone, dir)
	assert.Equal(t, r.f.Head, strings.TrimSpace(string(testgit.Run(t, clone, "rev-parse", "HEAD"))))
	handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
		{Expected: strings.Join([]string{
			"┌━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━────────────────────────────────┐",
			"│\uf4d2  diff · #12 «Fix argv quoting» · acme/widget                                │",
			"├──────────────────────────────────────────────────────────────────────────────┤",
			"│  #12 «Fix ar  Post to GitHub   Copy link   Split   Collapse all   Settings   │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"└──────────────────────────────────────────────────────────────────────────────┘",
			"┌──────────────────────────────────────┐┌──────────────────────────────────────┐",
			"│   o alpha.txt                      M ││    ▐ M alpha.txt  -1 +1              │",
			"│   o feature.txt                    A ││  1 a1                                │",
			"│                                      ││▌ 2 a2                                │",
			"│                                      ││▌ 2 A2                                │",
			"├──────────────────────────────────────┘└──────────────────────────────────────┤",
			"│1 1  5 5                                                                      │",
			"└─────━━━──────────────────────────────────────────────────────────────────────┘",
		}, "\n")},
	})
}

func TestReviewARangeInTheEmptySlotFails(t *testing.T) {
	t.Parallel()
	r := newReviewRigWithout(t)
	r.m.locked(func() { r.m.switchToWorkspace(4) })
	var err error
	r.m.locked(func() { err = r.m.focusEx().dispatchCommand(commandDiffview, "main...HEAD") })
	assert.EqualError(t, err, "Open a repository, or paste a pull request's address.")
}

func TestReviewPullRequestOfAnotherRepositoryPrompts(t *testing.T) {
	other := func(t *testing.T, r *reviewRig) {
		dir := filepath.Join(r.root, "rune")
		testgit.Run(t, r.root, "init", "-q", "-b", "main", dir)
		testgit.Run(t, dir, "remote", "add", "origin", "https://github.com/ernestrc/rune.git")
		testgit.Run(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
		r.open(t, dir)
	}
	t.Run("open workspace", func(t *testing.T) {
		r := newReviewRigWithout(t)
		clone := r.scriptClone(t)
		other(t, r)
		r.diffview(t, pullURL12)
		r.waitPrompting(t)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{Expected: strings.Join([]string{
				"┌──────────────────────────────────────────────────────────────────────────────┐",
				"│                                                                              │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│        █●████████████████████████████████████████████████████████████        │",
				"│        │                                                            │        │",
				"│        │  #12 is in acme/widget, and this workspace holds           │        │",
				"│        │  ernestrc/rune. Open #12 in a new workspace?               │        │",
				"│        │                                                            │        │",
				"│        │                                                            │        │",
				"│        │                                                            │        │",
				"│        │                                                            │        │",
				"│        │           Open workspace              Cancel               │        │",
				"│        └────────────────────────────────────────────────────────────┘        │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│1 1  2 2                                                                      │",
				"└─────━━━──────────────────────────────────────────────────────────────────────┘",
			}, "\n")},
			{InputSequence: "<enter>", Expected: noReviewFrame},
		})
		r.waitReviewing(t, "github.com/acme/widget#12")
		slot, dir := r.focused(t)
		assert.Equal(t, 2, slot, "the next free slot")
		assert.Equal(t, clone, dir)
	})
	t.Run("a clone that a recent workspace is", func(t *testing.T) {
		r := newReviewRig(t)
		r.m.locked(func() {
			_, _, err := r.m.closeWorkspace()
			require.NoError(t, err)
		})
		r.m.quiesce()
		other(t, r)
		t.Setenv("HOME", r.root)
		r.diffview(t, pullURL12)
		r.waitPrompting(t)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{Expected: strings.Join([]string{
				"┌──────────────────────────────────────────────────────────────────────────────┐",
				"│                                                                              │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│        █●████████████████████████████████████████████████████████████        │",
				"│        │                                                            │        │",
				"│        │  #12 is in acme/widget, and this workspace holds           │        │",
				"│        │  ernestrc/rune. Open #12 in ~/widget?                      │        │",
				"│        │                                                            │        │",
				"│        │                                                            │        │",
				"│        │                                                            │        │",
				"│        │                                                            │        │",
				"│        │           Open workspace              Cancel               │        │",
				"│        └────────────────────────────────────────────────────────────┘        │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│1 1  2 2                                                                      │",
				"└─────━━━──────────────────────────────────────────────────────────────────────┘",
			}, "\n")},
			{InputSequence: "<enter>", Expected: noReviewFrame},
		})
		r.waitReviewing(t, "github.com/acme/widget#12")
		_, dir := r.focused(t)
		assert.Equal(t, r.dir, dir)
	})
	t.Run("cancel", func(t *testing.T) {
		r := newReviewRigWithout(t)
		other(t, r)
		r.diffview(t, pullURL12)
		r.waitPrompting(t)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{InputSequence: "<right><enter>", Expected: noReviewFrame},
		})
		r.m.quiesce()
		slot, _ := r.focused(t)
		assert.Equal(t, 1, slot)
		assert.NoDirExists(t, filepath.Join(r.data, "repos"))
	})
}

func TestReviewPullRequestSwitchesToTheSlotReviewingIt(t *testing.T) {
	t.Parallel()
	t.Run("the slot reviewing it", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		r.diffview(t, pullURL12)
		r.waitReviewing(t, "github.com/acme/widget#12")
		r.m.locked(func() { r.m.switchToWorkspace(0) })
		r.diffview(t, pullURL12)
		r.waitUntil(t, "the slot reviewing #12 in focus", func() bool { return r.m.focus == 1 })
		r.m.quiesce()
		assert.Len(t, r.script.Lines(), 3, "the pull request is looked up once more, and nothing else")
	})
	t.Run("a worktree at its head", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		r.git(t, "fetch", "-q", "origin", "refs/pull/12/head")
		wt := filepath.Join(r.root, "pr-12")
		r.git(t, "worktree", "add", "-q", "--detach", wt, r.f.Head)
		r.open(t, wt)
		r.m.locked(func() { r.m.switchToWorkspace(1) })
		r.diffview(t, pullURL12)
		r.waitReviewing(t, "github.com/acme/widget#12")
		slot, dir := r.focused(t)
		assert.Equal(t, 2, slot)
		assert.Equal(t, wt, dir)
		assert.Equal(t, r.f.Main, r.head(t), "the first workspace stays")
	})
}

func TestReviewPullRequestFromAFork(t *testing.T) {
	t.Parallel()
	fork := func(r *reviewRig, author string) {
		r.script.Add(
			hostclitest.Answer{Line: "gh api --hostname github.com repos/acme/widget/pulls/12", Out: strings.NewReplacer(
				`"user":{"login":"ernestrc"}`, `"user":{"login":"`+author+`"}`,
				`"head":{"sha":"`+r.f.Head+`","repo":{"full_name":"acme/widget"}}`,
				`"head":{"sha":"`+r.f.Head+`","repo":{"full_name":"`+author+`/widget"}}`,
			).Replace(r.pullJSON())},
			hostclitest.Answer{Line: "gh api --hostname github.com user", Out: `{"login":"ernestrc"}`},
		)
	}
	t.Run("of another author asks first", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		fork(r, "mallory")
		r.diffview(t, pullURL12)
		r.waitPrompting(t)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{Expected: strings.Join([]string{
				"┌──────────────────────────────────────────────────────────────────────────────┐",
				"│                                                                              │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│       █●█████████████████████████████████████████████████████████████        │",
				"│       │                                                             │        │",
				"│       │  Check out #12 from @mallory's fork? Language tools that    │        │",
				"│       │  build the project, such as rust-analyzer, run its code.    │        │",
				"│       │                                                             │        │",
				"│       │                                                             │        │",
				"│       │                                                             │        │",
				"│       │                                                             │        │",
				"│       │              Check out                Cancel                │        │",
				"│       └─────────────────────────────────────────────────────────────┘        │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│1 1  2 2                                                                      │",
				"└─────━━━──────────────────────────────────────────────────────────────────────┘",
			}, "\n")},
			{InputSequence: "<enter>", Expected: noReviewFrame},
		})
		r.waitReviewing(t, "github.com/acme/widget#12")
		assert.Equal(t, r.f.Head, r.head(t))
		assert.Equal(t, "origin", r.git(t, "remote"), "no remote is added")
	})
	t.Run("of another author, cancelled", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		fork(r, "mallory")
		r.diffview(t, pullURL12)
		r.waitPrompting(t)
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{InputSequence: "<right><enter>", Expected: noReviewFrame},
		})
		r.m.quiesce()
		assert.Equal(t, r.f.Main, r.head(t))
		assert.Empty(t, r.refs(t), "nothing is fetched before the answer")
	})
	t.Run("of the user", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		fork(r, "ernestrc")
		r.diffview(t, pullURL12)
		r.waitReviewing(t, "github.com/acme/widget#12")
		assert.Equal(t, r.f.Head, r.head(t))
	})
}

func TestReviewPullRequestWithAllSlotsTaken(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t)
	for i := range workspaceSlots - 2 {
		uri, err := workspaceapi.ParseURI("memory://" + filepath.Join(r.root, "full", strconv.Itoa(i)))
		require.NoError(t, err)
		require.NoError(t, r.m.addOrCreateWorkspace(uri))
		r.m.waitForWorkspace(t, uri)
	}
	r.m.locked(func() { r.m.switchToWorkspace(1) })
	r.write(t, "alpha.txt", "edited\n")
	r.diffview(t, pullURL12)
	r.waitPrompting(t)
	handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
		{InputSequence: "<enter>", Expected: strings.Join([]string{
			"┌──────────────────────────────────────────────────────────────────────────────┐",
			"│                                                                              │",
			"├──────────────────────────────────────────────────────────────────────────────┤",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                              workspaceWallpaper                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"├──────────────────────────────────────────────────────────────────────────────┤",
			"│1 1  2 2  3 3  4 4  5 5  6 6  7 7  8 8  9 9                                   │",
			"└─────━━━──────────────────────────────────────────────────────────────────────┘",
		}, "\n")},
	})
	r.waitFrame(t, strings.Join([]string{
		"┌────────────────────────────────────────────────────────────────┌─────────────┐",
		"│                                                                │ All 9       │",
		"├────────────────────────────────────────────────────────────────│ workspace   │",
		"│                                                                │ slots are   │",
		"│                                                                │ in use:     │",
		"│                                                                │ close one   │",
		"│                                                                │ to review   │",
		"│                              workspaceWallpaper                │ #12.        │",
		"│                                                                └─────────────┘",
		"│                                                                              │",
		"│                                                                              │",
		"│                                                                              │",
		"│                                                                              │",
		"├──────────────────────────────────────────────────────────────────────────────┤",
		"│1 1  2 2  3 3  4 4  5 5  6 6  7 7  8 8  9 9                                   │",
		"└─────━━━──────────────────────────────────────────────────────────────────────┘",
	}, "\n"))
}

func TestReviewWhileACommentedReviewIsOpen(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t)
	r.write(t, "alpha.txt", "edited\n")
	r.diffview(t)
	r.waitReviewing(t, "git:")
	r.waitDrawn(t, "Copy review")
	handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
		{InputSequence: "c", Expected: strings.Join([]string{
			"┌──────────────────────────────────────────────────────────────────────────────┐",
			"│\uf4d2  diff · HEAD → working tree · widget                                        │",
			"├───────────────────────────────────────█●█████████████████████████████████████┐",
			"│  HEAD → working  Copy review   Copy li│ Comment on alpha.txt                 │",
			"│                                       │ ▐                                    │",
			"│                                       │                                      │",
			"│                                       │                                      │",
			"└───────────────────────────────────────│ Close to save · empty to delete      │",
			"┌──────────────────────────────────────┐└──────────────────────────────────────┘",
			"│   o alpha.txt                      M ││    ▾ M alpha.txt  -3 +1              │",
			"│                                      ││▌ 1 a1                                │",
			"│                                      ││▌ 2 a2                                │",
			"│                                      ││▌ 3 a3                                │",
			"├──────────────────────────────────────┘└──────────────────────────────────────┤",
			"│1 1  2 2                                                                      │",
			"└─────━━━──────────────────────────────────────────────────────────────────────┘",
		}, "\n")},
		{InputSequence: "iRename<space>it<esc>", Expected: strings.Join([]string{
			"┌──────────────────────────────────────────────────────────────────────────────┐",
			"│\uf4d2  diff · HEAD → working tree · widget                                        │",
			"├───────────────────────────────────────█●█████████████████████████████████████┐",
			"│  HEAD → working  Copy review   Copy li│ Comment on alpha.txt                 │",
			"│                                       │ Rename i▐                            │",
			"│                                       │                                      │",
			"│                                       │                                      │",
			"└───────────────────────────────────────│ Close to save · empty to delete      │",
			"┌──────────────────────────────────────┐└──────────────────────────────────────┘",
			"│   o alpha.txt                      M ││    ▾ M alpha.txt  -3 +1              │",
			"│                                      ││▌ 1 a1                                │",
			"│                                      ││▌ 2 a2                                │",
			"│                                      ││▌ 3 a3                                │",
			"├──────────────────────────────────────┘└──────────────────────────────────────┤",
			"│1 1  2 2                                                                      │",
			"└─────━━━──────────────────────────────────────────────────────────────────────┘",
		}, "\n")},
	})
	r.m.locked(func() {
		e := r.m.focusEx()
		require.NoError(t, e.closeWindowContent(e.comp.Browser().Focus()))
	})
	r.diffview(t, pullURL12)
	r.waitPrompting(t)
	handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
		{Expected: strings.Join([]string{
			"┌──────────────────────────────────────────────────────────────────────────────┐",
			"│\uf4d2  diff · HEAD → working tree · widget                                        │",
			"├────────█●████████████████████████████████████████████████████████████────────┤",
			"│  HEAD →│                                                            │tings   │",
			"│        │  Copy your review?                                         │        │",
			"│        │                                                            │        │",
			"│        │  1 comment on 1 file. They're copied as Markdown, ready    │        │",
			"└────────│  to paste anywhere.                                        │────────┘",
			"┌────────│                                                            │────────┐",
			"│   o alp│                                                            │        │",
			"│        │                                                            │        │",
			"│        │      Copy review         Discard        Keep reviewing     │        │",
			"│        └────────────────────────────────────────────────────────────┘        │",
			"├──────────────────────────────────────┘└──────────────────────────────────────┤",
			"│1 1  2 2                                                                      │",
			"└─────━━━──────────────────────────────────────────────────────────────────────┘",
		}, "\n")},
	})
	assert.Empty(t, r.script.Lines(), "nothing is looked up before the review closes")

	handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
		{InputSequence: "<right><enter>", Expected: strings.Join([]string{
			"┌──────────────────────────────────────────────────────────────────────────────┐",
			"│                                                                              │",
			"├──────────────────────────────────────────────────────────────────────────────┤",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                              workspaceWallpaper                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"├──────────────────────────────────────────────────────────────────────────────┤",
			"│1 1  2 2                                                                      │",
			"└─────━━━──────────────────────────────────────────────────────────────────────┘",
		}, "\n")},
	})
	r.waitPrompting(t)
	assert.Equal(t, []string{"gh api --hostname github.com repos/acme/widget/pulls/12"}, r.script.Lines(),
		"the pull request is looked up once the review closes")
}

func TestReviewPullRequestReloadsOpenBuffersOnce(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t)
	r.edit(t, "alpha.txt")
	r.edit(t, "README.md")
	r.diffview(t, pullURL12)
	r.waitReviewing(t, "github.com/acme/widget#12")
	r.waitFrame(t, strings.Join([]string{
		"┌──────────────────────────━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┌─────────────┐",
		"│o alpha.txt  o README.md  \uf4d2  diff · #12 «Fix argv quoting» · acm│ Reloaded 1  │",
		"├────────────────────────────────────────────────────────────────│ open file   │",
		"│  #12 «Fix ar  Post to GitHub   Copy link   Split   Collapse all│ for #12.    │",
		"│                                                                └─────────────┘",
		"│                                                                              │",
		"│                                                                              │",
		"└──────────────────────────────────────────────────────────────────────────────┘",
		"┌──────────────────────────────────────┐┌──────────────────────────────────────┐",
		"│   o alpha.txt                      M ││    ▐ M alpha.txt  -1 +1              │",
		"│   o feature.txt                    A ││  1 a1                                │",
		"│                                      ││▌ 2 a2                                │",
		"│                                      ││▌ 2 A2                                │",
		"├──────────────────────────────────────┘└──────────────────────────────────────┤",
		"│1 1  2 2                                                                      │",
		"└─────━━━──────────────────────────────────────────────────────────────────────┘",
	}, "\n"))
}

func TestReviewPullRequestKeepsAChangedCheckout(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t)
	r.diffview(t, pullURL12)
	r.waitReviewing(t, "github.com/acme/widget#12")
	r.write(t, "alpha.txt", "edited\n")
	handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
		{InputSequence: "q", Expected: strings.Join([]string{
			"┌──────────────────────────────────────────────────────────────────────────────┐",
			"│                                                                              │",
			"├──────────────────────────────────────────────────────────────────────────────┤",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                              workspaceWallpaper                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"├──────────────────────────────────────────────────────────────────────────────┤",
			"│1 1  2 2                                                                      │",
			"└─────━━━──────────────────────────────────────────────────────────────────────┘",
		}, "\n")},
	})
	r.waitFrame(t, strings.Join([]string{
		"┌────────────────────────────────────────────────────────────────┌─────────────┐",
		"│                                                                │ The         │",
		"├────────────────────────────────────────────────────────────────│ checkout    │",
		"│                                                                │ stays at    │",
		"│                                                                │ #12         │",
		"│                                                                │ because it  │",
		"│                                                                │ changed     │",
		"│                              workspaceWallpaper                │ during the  │",
		"│                                                                │ review:     │",
		"│                                                                │ run         │",
		"│                                                                │ diffview    │",
		"│                                                                │ restore to  │",
		"│                                                                │ put main    │",
		"├────────────────────────────────────────────────────────────────│ back.       ┤",
		"│1 1  2 2                                                                      │",
		"└─────━━━──────────────────────────────────────────────────────────────────────┘",
	}, "\n"))
	assert.Equal(t, r.f.Head, r.head(t), "the checkout stays")
	assert.FileExists(t, filepath.Join(r.dir, ".git", "rune", "review.json"), "for diffview restore")

	r.diffview(t, "restore")
	r.waitFrame(t, strings.Join([]string{
		"┌────────────────────────────────────────────────────────────────┌─────────────┐",
		"│                                                                │ Commit or   │",
		"├────────────────────────────────────────────────────────────────│ stash your  │",
		"│                                                                │ changes,    │",
		"│                                                                │ then run    │",
		"│                                                                │ diffview    │",
		"│                                                                │ restore to  │",
		"│                              workspaceWallpaper                │ put main    │",
		"│                                                                │ back.       │",
		"│                                                                └─────────────┘",
		"│                                                                ┌─────────────┐",
		"│                                                                │ The         │",
		"│                                                                │ checkout    │",
		"├────────────────────────────────────────────────────────────────│ stays at    ┤",
		"│1 1  2 2                                                                      │",
		"└─────━━━──────────────────────────────────────────────────────────────────────┘",
	}, "\n"))
	assert.Equal(t, r.f.Head, r.head(t))

	r.git(t, "checkout", "--", "alpha.txt")
	r.diffview(t, "restore")
	r.waitReleased(t)
	assert.Equal(t, "main", r.branch(t))
	assert.Empty(t, r.refs(t))
}

func TestReviewLeftoverCheckoutAfterRestart(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t)
	r.diffview(t, pullURL12)
	r.waitReviewing(t, "github.com/acme/widget#12")
	r.stop(t)
	assert.Equal(t, r.f.Head, r.head(t), "closing Rune leaves the checkout")

	r.start(t)
	r.open(t, r.dir)
	r.waitFrame(t, strings.Join([]string{
		"┌────────────────────────────────────────────────────────────────┌─────────────┐",
		"│                                                                │ This        │",
		"├────────────────────────────────────────────────────────────────│ checkout    │",
		"│                                                                │ is still    │",
		"│                                                                │ at #12      │",
		"│                                                                │ from an     │",
		"│                                                                │ unfinished  │",
		"│                              workspaceWallpaper                │ review:     │",
		"│                                                                │ run         │",
		"│                                                                │ diffview    │",
		"│                                                                │ restore to  │",
		"│                                                                │ put it      │",
		"│                                                                │ back.       │",
		"├────────────────────────────────────────────────────────────────└─────────────┤",
		"│1 1  2 2                                                                      │",
		"└─────━━━──────────────────────────────────────────────────────────────────────┘",
	}, "\n"))
	r.diffview(t, "restore")
	r.waitReleased(t)
	assert.Equal(t, "main", r.branch(t))
	assert.Empty(t, r.refs(t))
}

func TestReviewPullRequestRefresh(t *testing.T) {
	t.Parallel()
	push := func(t *testing.T, r *reviewRig) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "author")
		testgit.Run(t, filepath.Dir(dir), "clone", "-q", r.f.Bare, dir)
		testgit.Run(t, dir, "fetch", "-q", "origin", "refs/pull/12/head")
		testgit.Run(t, dir, "checkout", "-q", "--detach", r.f.Head)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("f1\nf2\n"), 0o644))
		testgit.Run(t, dir, "commit", "-q", "-am", "f2")
		pushed := strings.TrimSpace(string(testgit.Run(t, dir, "rev-parse", "HEAD")))
		testgit.Run(t, dir, "push", "-q", "origin", "HEAD:refs/pull/12/head")
		r.script.Add(hostclitest.Answer{
			Line: "gh api --hostname github.com repos/acme/widget/pulls/12",
			Out:  strings.Replace(r.pullJSON(), r.f.Head, pushed, 1),
		})
		return pushed
	}
	t.Run("an untouched checkout moves to the new commits", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		r.diffview(t, pullURL12)
		r.waitReviewing(t, "github.com/acme/widget#12")
		pushed := push(t, r)
		r.diffview(t, "refresh")
		r.waitUntil(t, "the review of the new commits", func() bool {
			e := r.m.focusEx()
			return reviewLoaded(e) && reviewPane(e).Session().Range.Head == pushed
		})
		assert.Equal(t, pushed, r.head(t))
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{InputSequence: "]f", Expected: strings.Join([]string{
				"┌━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━────────────────────────────────┐",
				"│\uf4d2  diff · #12 «Fix argv quoting» · acme/widget                                │",
				"├──────────────────────────────────────────────────────────────────────────────┤",
				"│  #12 «Fix ar  Post to GitHub   Copy link   Split   Collapse all   Settings   │",
				"│                                                                              │",
				"│                                                                              │",
				"│                                                                              │",
				"└──────────────────────────────────────────────────────────────────────────────┘",
				"┌──────────────────────────────────────┐┌──────────────────────────────────────┐",
				"│   o alpha.txt                      M ││ ▾ M alpha.txt                  -1 +1 │",
				"│   o feature.txt                    A ││    ▐ A feature.txt  -0 +2            │",
				"│                                      ││▌ 1 f1                                │",
				"│                                      ││▌ 2 f2                                │",
				"├──────────────────────────────────────┘└──────────────────────────────────────┤",
				"│1 1  2 2                                                                      │",
				"└─────━━━──────────────────────────────────────────────────────────────────────┘",
			}, "\n")},
		})
		handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
			{InputSequence: "q", Expected: noReviewFrame},
		})
		r.waitReleased(t)
		assert.Equal(t, "main", r.branch(t), "the lease follows the head")
	})
	t.Run("a changed checkout stays", func(t *testing.T) {
		t.Parallel()
		r := newReviewRig(t)
		r.diffview(t, pullURL12)
		r.waitReviewing(t, "github.com/acme/widget#12")
		push(t, r)
		r.write(t, "alpha.txt", "edited\n")
		r.diffview(t, "refresh")
		r.waitFrame(t, strings.Join([]string{
			"┌━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━──────────────────┌─────────────┐",
			"│\uf4d2  diff · #12 «Fix argv quoting» · acme/widget                  │ #12 has     │",
			"├────────────────────────────────────────────────────────────────│ new         │",
			"│  #12 «Fix ar  Post to GitHub   Copy link   Split   Collapse all│ commits:    │",
			"│                                                                │ refresh     │",
			"│                                                                │ once your   │",
			"│                                                                │ changes     │",
			"└────────────────────────────────────────────────────────────────│ are         │",
			"┌──────────────────────────────────────┐┌────────────────────────│ committed   │",
			"│   o alpha.txt                      M ││    ▐ M alpha.txt  -1 +1│ or stashed. │",
			"│   o feature.txt                    A ││  1 a1                  └─────────────┘",
			"│                                      ││▌ 2 a2                                │",
			"│                                      ││▌ 2 A2                                │",
			"├──────────────────────────────────────┘└──────────────────────────────────────┤",
			"│1 1  2 2                                                                      │",
			"└─────━━━──────────────────────────────────────────────────────────────────────┘",
		}, "\n"))
		assert.Equal(t, r.f.Head, r.head(t))
	})
}

func TestReviewRangeChecksOutItsHead(t *testing.T) {
	t.Parallel()
	r := newReviewRig(t)
	r.git(t, "fetch", "-q", "origin", "refs/pull/12/head:feature")
	r.diffview(t, "main...feature")
	r.waitReviewing(t, "git:main...feature")
	assert.Equal(t, r.f.Head, r.head(t))
	assert.Empty(t, r.branch(t), "detached")
	handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{
		{Expected: strings.Join([]string{
			"┌━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━─────────────────────────────────────────────┐",
			"│\uf4d2  diff · main → feature · widget                                             │",
			"├──────────────────────────────────────────────────────────────────────────────┤",
			"│  main → feature  Copy review   Copy link   Split   Collapse all   Settings   │",
			"│                                                                              │",
			"│                                                                              │",
			"│                                                                              │",
			"└──────────────────────────────────────────────────────────────────────────────┘",
			"┌──────────────────────────────────────┐┌──────────────────────────────────────┐",
			"│   o alpha.txt                      M ││    ▐ M alpha.txt  -1 +1              │",
			"│   o feature.txt                    A ││  1 a1                                │",
			"│                                      ││▌ 2 a2                                │",
			"│                                      ││▌ 2 A2                                │",
			"├──────────────────────────────────────┘└──────────────────────────────────────┤",
			"│1 1  2 2                                                                      │",
			"└─────━━━──────────────────────────────────────────────────────────────────────┘",
		}, "\n")},
		{InputSequence: "q", Expected: noReviewFrame},
	})
	r.waitReleased(t)
	assert.Equal(t, "main", r.branch(t))
}

func TestReviewPullRequestDoesNotApplyItsWorkspaceConfig(t *testing.T) {
	t.Parallel()
	const wsConfig = "editor:\n  tabspaces: 2\n"
	r := newReviewRigWithout(t)
	var mu sync.Mutex
	var prompts []string
	trust := func(m *testWorkspaceManagerHandler) {
		m.workspaceConfigFilename = ".rune/config.yaml"
		m.workspaceTrust.prompt = func(_ context.Context, message string, _ []string) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			prompts = append(prompts, message)
			return workspaceTrustIgnore, nil
		}
	}
	asked := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), prompts...)
	}
	trust(r.m)

	// #15 adds a workspace config.
	author := filepath.Join(t.TempDir(), "author")
	testgit.Run(t, filepath.Dir(author), "clone", "-q", r.f.Bare, author)
	require.NoError(t, os.MkdirAll(filepath.Join(author, ".rune"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(author, ".rune", "config.yaml"), []byte(wsConfig), 0o644))
	testgit.Run(t, author, "add", ".rune")
	testgit.Run(t, author, "commit", "-q", "-m", "Add a workspace config")
	head := strings.TrimSpace(string(testgit.Run(t, author, "rev-parse", "HEAD")))
	testgit.Run(t, author, "push", "-q", "origin", "HEAD:refs/pull/15/head")
	r.script.Add(hostclitest.Answer{
		Line: "gh api --hostname github.com repos/acme/widget/pulls/15",
		Out: strings.NewReplacer(`"number":12`, `"number":15`, "pull/12", "pull/15", r.f.Head, head,
			"Fix argv quoting", "Add a workspace config").Replace(r.pullJSON()),
	}, hostclitest.Answer{Line: "gh api --hostname github.com --paginate repos/acme/widget/pulls/15/files", Out: "[]"})

	r.open(t, r.dir)
	r.diffview(t, "https://github.com/acme/widget/pull/15")
	r.waitReviewing(t, "github.com/acme/widget#15")
	assert.Equal(t, head, r.head(t))
	assert.Empty(t, asked(), "the checkout doesn't read the config it brings")

	r.stop(t)
	r.start(t)
	trust(r.m)
	r.open(t, r.dir)
	got := asked()
	require.Len(t, got, 1, "the workspace opened at the pull request asks first")
	assert.Contains(t, got[0], wsConfig)
}

func TestReviewCloneDir(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	m := &reviewCheckouts{h: &workspaceManagerHandler{homeInstallDir: "/data"}}
	for _, tt := range []struct{ dir, want string }{
		{dir: "$RUNE_DATADIR/repos", want: "/data/repos"},
		{dir: "${RUNE_DATADIR}/repos/", want: "/data/repos"},
		{dir: "~/src", want: filepath.Join(home, "src")},
		{dir: "/srv/clones", want: "/srv/clones"},
		{dir: "", want: "/data/repos"},
	} {
		assert.Equal(t, tt.want, m.cloneDir(idediff.Config{CloneDir: tt.dir}), tt.dir)
	}
}

// noReviewFrame is a workspace of 80x16 that shows nothing.
var noReviewFrame = strings.Join([]string{
	"┌──────────────────────────────────────────────────────────────────────────────┐",
	"│                                                                              │",
	"├──────────────────────────────────────────────────────────────────────────────┤",
	"│                                                                              │",
	"│                                                                              │",
	"│                                                                              │",
	"│                                                                              │",
	"│                              workspaceWallpaper                              │",
	"│                                                                              │",
	"│                                                                              │",
	"│                                                                              │",
	"│                                                                              │",
	"│                                                                              │",
	"├──────────────────────────────────────────────────────────────────────────────┤",
	"│1 1  2 2                                                                      │",
	"└─────━━━──────────────────────────────────────────────────────────────────────┘",
}, "\n")

// worktreeReviewFrame12 is the review of #12 in a third workspace, a
// worktree, that opened at 80x16.
var worktreeReviewFrame12 = strings.Join([]string{
	"┌━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━────────────────────────────────┐",
	"│\uf4d2  diff · #12 «Fix argv quoting» · acme/widget                                │",
	"├──────────────────────────────────────────────────────────────────────────────┤",
	"│  #12 «Fix ar  Post to GitHub   Copy link   Split   Collapse all   Settings   │",
	"└──────────────────────────────────────────────────────────────────────────────┘",
	"┌──────────────────────────────┐┌──────────────────────────────────────────────┐",
	"│   o alpha.txt              M ││    ▐ M alpha.txt  -1 +1                      │",
	"│   o feature.txt            A ││  1 a1                                        │",
	"│                              ││▌ 2 a2                                        │",
	"│                              ││▌ 2 A2                                        │",
	"│                              ││  3 a3                                        │",
	"│                              ││    ▾ A feature.txt  -0 +1                    │",
	"│                              ││▌ 1 f1                                        │",
	"├──────────────────────────────┘└──────────────────────────────────────────────┤",
	"│1 1  2 2  3 3                                                                 │",
	"└──────────━━━─────────────────────────────────────────────────────────────────┘",
}, "\n")

// reviewFrame12 is the review of #12 in a workspace of 80x16.
var reviewFrame12 = strings.Join([]string{
	"┌━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━────────────────────────────────┐",
	"│\uf4d2  diff · #12 «Fix argv quoting» · acme/widget                                │",
	"├──────────────────────────────────────────────────────────────────────────────┤",
	"│  #12 «Fix ar  Post to GitHub   Copy link   Split   Collapse all   Settings   │",
	"│                                                                              │",
	"│                                                                              │",
	"│                                                                              │",
	"└──────────────────────────────────────────────────────────────────────────────┘",
	"┌──────────────────────────────────────┐┌──────────────────────────────────────┐",
	"│   o alpha.txt                      M ││    ▐ M alpha.txt  -1 +1              │",
	"│   o feature.txt                    A ││  1 a1                                │",
	"│                                      ││▌ 2 a2                                │",
	"│                                      ││▌ 2 A2                                │",
	"├──────────────────────────────────────┘└──────────────────────────────────────┤",
	"│1 1  2 2                                                                      │",
	"└─────━━━──────────────────────────────────────────────────────────────────────┘",
}, "\n")

// reviewRig is a workspace with the clone of a repository on a code host
// whose pull requests a script of its command line tool describes.
type reviewRig struct {
	f   *testgit.PullFixture
	dir string
	// root holds dir, and data is the data directory of Rune.
	root, data string
	uri        workspaceapi.URI
	script     *hostclitest.Script
	m          *testWorkspaceManagerHandler
	// stopped quits m.
	stopped func()
}

func newReviewRig(t *testing.T) *reviewRig {
	t.Helper()
	r := newReviewRigWithout(t)
	require.NoError(t, r.m.addOrCreateWorkspace(r.uri))
	r.m.waitForWorkspace(t, r.uri)
	return r
}

// newReviewRigWithout returns a reviewRig without the workspace of its
// clone open.
func newReviewRigWithout(t *testing.T) *reviewRig {
	t.Helper()
	r := &reviewRig{f: testgit.NewPullFixture(t)}
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	r.dir = filepath.Join(root, "widget")
	r.f.Clone(t, r.dir)
	r.uri, err = workspaceapi.ParseURI("file://" + r.dir)
	require.NoError(t, err)
	r.script = hostclitest.New(t,
		hostclitest.Answer{Line: "gh api --hostname github.com repos/acme/widget/pulls/12", Out: r.pullJSON()},
		hostclitest.Answer{Line: "gh api --hostname github.com --paginate repos/acme/widget/pulls/12/files", Out: "[]"},
	)
	r.root = root
	r.data, err = filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	r.start(t)
	return r
}

// start starts Rune, with no workspace of the rig open.
func (r *reviewRig) start(t *testing.T) {
	t.Helper()
	cfg := defaultConfigWithWrap(false)
	// It would show in the frames of the tests that a slow machine runs.
	cfg.cfg["animations"] = map[string]any{"loading_diffview": false}
	m := newTestWorkspaceManagerHandlerWithDirs(t, cfg, r.root, r.data, nopShutdownShaderConfig())
	m.hostRunner = r.script.Run
	var once sync.Once
	r.stopped = func() { once.Do(func() { _ = m.Close() }) }
	t.Cleanup(r.stopped)
	r.m = m
}

// stop quits Rune, as when it quits mid-review.
func (r *reviewRig) stop(t *testing.T) {
	t.Helper()
	r.m.quiesce()
	r.stopped()
}

// open opens the workspace at dir, and focuses it.
func (r *reviewRig) open(t *testing.T, dir string) workspaceapi.URI {
	t.Helper()
	uri, err := workspaceapi.ParseURI("file://" + dir)
	require.NoError(t, err)
	require.NoError(t, r.m.addOrCreateWorkspace(uri))
	r.m.waitForWorkspace(t, uri)
	return uri
}

// focused returns the slot in focus and the directory of its workspace.
func (r *reviewRig) focused(t *testing.T) (int, string) {
	t.Helper()
	var slot int
	var dir string
	r.m.locked(func() {
		slot = r.m.focus
		if w := r.m.workspaces[slot]; w != nil {
			dir = w.uri.Path()
		}
	})
	return slot, dir
}

// scriptClone makes the script clone the repository of the rig into the
// clone directory.
func (r *reviewRig) scriptClone(t *testing.T) string {
	t.Helper()
	clone := filepath.Join(r.data, "repos", "github.com", "acme", "widget")
	r.script.Add(hostclitest.Answer{
		Line: "gh repo clone github.com/acme/widget " + clone + " -- --filter=blob:none --no-checkout",
		Do: func(args []string) error {
			out, err := testgit.Command(t, r.data, "clone", "-q", "--filter=blob:none", "--no-checkout",
				r.f.URL, args[3]).CombinedOutput()
			if err != nil {
				return fmt.Errorf("%v: %s", err, out)
			}
			return nil
		},
	})
	return clone
}

func (r *reviewRig) pullJSON() string {
	return `{"number":12,"html_url":"` + pullURL12 + `","title":"Fix argv quoting","state":"open",` +
		`"user":{"login":"ernestrc"},"head":{"sha":"` + r.f.Head + `","repo":{"full_name":"acme/widget"}},` +
		`"base":{"sha":"` + r.f.Main + `","ref":"main","repo":{"full_name":"acme/widget",` +
		`"clone_url":"` + r.f.URL + `"}}}`
}

// diffview runs the diffview command with args in the focused workspace.
func (r *reviewRig) diffview(t *testing.T, args ...string) {
	t.Helper()
	var err error
	r.m.locked(func() {
		e := r.m.focusEx()
		err = e.dispatchCommand(commandDiffview, args...)
	})
	require.NoError(t, err)
}

// waitReviewing waits until the focused workspace shows the review of
// key, with its files loaded.
func (r *reviewRig) waitReviewing(t *testing.T, key string) {
	t.Helper()
	r.waitUntil(t, "the review of "+key, func() bool {
		e := r.m.focusEx()
		return e.diffview != nil && e.diffview.Reviewing() == key && reviewLoaded(e)
	})
}

// waitReleased waits until the checkout of the review is put back.
func (r *reviewRig) waitReleased(t *testing.T) {
	t.Helper()
	r.waitUntil(t, "the checkout put back", func() bool {
		_, err := os.Stat(filepath.Join(r.dir, ".git", "rune", "review.json"))
		return os.IsNotExist(err)
	})
}

// waitFrame waits until Rune draws want at 80x16, as when a notification
// shows, and asserts it does. An empty want waits for the frame to change
// instead, to show what it changes to.
func (r *reviewRig) waitFrame(t *testing.T, want string) {
	t.Helper()
	draw := func() string {
		var got string
		r.m.locked(func() {
			r.m.Resize(80, 16)
			got = handlertest.DrawHandler(r.m.workspaceManagerHandler, 80, 16)
		})
		return got
	}
	first := draw()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		r.m.quiesce()
		if got := draw(); got == want || (want == "" && got != first) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	handlertest.RunHandlerSequence(t, newSafeHandler(r.m), 80, 16, []handlertest.SequenceTestCase{{Expected: want}})
}

// waitDrawn waits until Rune draws text at 80x16, as the button of a
// sink whose copy resolves off the UI goroutine.
func (r *reviewRig) waitDrawn(t *testing.T, text string) {
	t.Helper()
	r.waitUntil(t, text+" drawn", func() bool {
		r.m.Resize(80, 16)
		return strings.Contains(handlertest.DrawHandler(r.m.workspaceManagerHandler, 80, 16), text)
	})
}

// reviewPane returns the pane of the review in focus in e, nil when the
// focus shows none.
func reviewPane(e *ex) *diffview.Pane {
	content, err := e.comp.Browser().Focus().Content()
	if err != nil {
		return nil
	}
	tab, ok := content.(*browser.Tab)
	if !ok {
		return nil
	}
	pane, _ := tab.Handler().(*diffview.Pane)
	return pane
}

// waitPrompting waits until the focused workspace asks something.
func (r *reviewRig) waitPrompting(t *testing.T) {
	t.Helper()
	r.waitUntil(t, "a prompt", func() bool { return r.m.focusEx().comp.Browser().Prompting() })
}

// waitUntil waits until cond holds on the UI goroutine.
func (r *reviewRig) waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		r.m.quiesce()
		var ok bool
		r.m.locked(func() { ok = cond() })
		if ok {
			return
		}
		if time.Now().After(deadline) {
			var screen string
			r.m.locked(func() {
				r.m.Resize(100, 24)
				screen = handlertest.DrawHandler(r.m.workspaceManagerHandler, 100, 24)
			})
			t.Fatalf("timed out waiting for %s; host calls: %q; screen:\n%s", what, r.script.Lines(), screen)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (r *reviewRig) git(t *testing.T, args ...string) string {
	t.Helper()
	return strings.TrimSpace(string(testgit.Run(t, r.dir, args...)))
}

func (r *reviewRig) head(t *testing.T) string {
	return r.git(t, "rev-parse", "HEAD")
}

func (r *reviewRig) branch(t *testing.T) string {
	return r.git(t, "branch", "--show-current")
}

func (r *reviewRig) read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, rel))
	require.NoError(t, err)
	return string(b)
}

// refs lists the refs the reviews fetched.
func (r *reviewRig) refs(t *testing.T) []string {
	t.Helper()
	out := r.git(t, "for-each-ref", "--format=%(refname)", "refs/rune/")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func (r *reviewRig) write(t *testing.T, rel, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, rel), []byte(content), 0o644))
}

// edit opens rel of the clone in an editor of the focused workspace, and
// saves it. The watcher can hand over the clone's writes long after they
// happen, and an editor that never saved its file takes any event of it
// for a change on disk, prompting or reloading; one that saved it since
// takes it for its own save.
func (r *reviewRig) edit(t *testing.T, rel string) {
	t.Helper()
	path := filepath.Join(r.dir, rel)
	require.NoError(t, r.m.openFile(path, true))
	r.m.quiesce()
	uri, err := workspaceapi.ParseURI("file://" + path)
	require.NoError(t, err)
	var saved <-chan error
	open := false
	r.m.locked(func() {
		e := r.m.focusEx()
		var tab browserapi.Handler
		if tab, open = e.comp.Resource(uri); open {
			saved, err = e.comp.FlushTab(context.Background(), tab)
		}
	})
	require.True(t, open, "%s is open", path)
	require.NoError(t, err)
	select {
	case err := <-saved:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatalf("saving %s timed out", path)
	}
	r.m.quiesce()
}

// reviewLoaded reports whether the focus of e is the pane of a review
// whose files loaded.
func reviewLoaded(e *ex) bool {
	pane := reviewPane(e)
	if pane == nil {
		return false
	}
	for _, f := range pane.Session().Files() {
		if f.State != diffview.FileLoaded {
			return false
		}
	}
	return true
}
