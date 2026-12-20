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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

func TestPlan(t *testing.T) {
	clone := "/data/repos/github.com/acme/widget"
	busyPrompt := func(reasons string, opts ...Option) Prompt {
		return Prompt{Message: "Review #12 «Fix argv quoting» here? widget has " + reasons + ".", Options: opts}
	}
	newWorkspace := Option{Label: "Review in a new workspace", Then: AddWorktree{Slot: 2}}
	stash := Option{Label: "Stash and review here", Then: CheckOut{Stash: true}}
	tests := []struct {
		name   string
		world  World
		target Target
		want   Decision
	}{
		{
			name:   "a slot reviews it",
			world:  world(0, runeSlot(), widget("h12"), reviewing(widget("main"), pull12Key)),
			target: pull12(),
			want:   Switch{Slot: 2},
		},
		{
			name:   "a slot is at the head",
			world:  world(0, runeSlot(), widget("h12")),
			target: pull12(),
			want:   Switch{Slot: 1, Run: true},
		},
		{
			name:   "the focused slot is at the head",
			world:  world(1, runeSlot(), widget("h12")),
			target: pull12(),
			want:   Review{},
		},
		{
			name:   "a slot of another repository at the same commit",
			world:  world(0, fetched(widget("main")), repoSlot("other", "h12", origin("https://github.com/acme/other.git"))),
			target: pull12(),
			want:   CheckOut{},
		},
		{
			name:   "the empty slot clones",
			world:  world(1, runeSlot()),
			target: pull12(),
			want:   Open{Slot: 1, Dir: clone, Clone: true},
		},
		{
			name:   "the empty slot opens the known clone",
			world:  known(world(1, runeSlot()), "/Users/me/src/widget", origin("git@github.com:acme/widget.git")),
			target: pull12(),
			want:   Open{Slot: 1, Dir: "/Users/me/src/widget"},
		},
		{
			name:   "the empty slot switches to the slot of the clone",
			world:  world(0, Slot{}, repoAt("file://"+clone, "widget", "main")),
			target: pull12(),
			want:   Switch{Slot: 1, Run: true},
		},
		{
			name:   "in place fetches from the remote first",
			world:  world(0, widget("main")),
			target: pull12(),
			want:   Fetch{Sources: []string{"origin"}},
		},
		{
			name: "in place fetches by address when only the fork is a remote",
			world: world(0, repoSlot("widget", "main",
				origin("git@github.com:mallory/widget.git"))),
			target: forkOf(pull12(), "ernestrc"),
			want:   Fetch{Sources: []string{"https://github.com/acme/widget.git", "git@github.com:acme/widget.git"}},
		},
		{
			name: "in place fetches from the remote of the base when the fork is another",
			world: world(0, repoSlot("widget", "main",
				origin("git@github.com:mallory/widget.git"), vctrl.GitRemote{Name: "upstream", URL: "https://github.com/acme/widget"})),
			target: forkOf(pull12(), "ernestrc"),
			want:   Fetch{Sources: []string{"upstream"}},
		},
		{
			name:   "in place untouched",
			world:  world(0, fetched(widget("main"))),
			target: pull12(),
			want:   CheckOut{},
		},
		{
			name:   "a repository renamed since",
			world:  world(0, fetched(repoSlot("rune", "main", origin("https://github.com/acme/gadget.git")))),
			target: renamedFrom(pull12(), "acme/gadget"),
			want:   CheckOut{},
		},
		{
			name: "a remote on the ssh host of an enterprise",
			world: world(0, fetched(repoSlot("rune", "main",
				origin("git@ssh.github.example.com:acme/widget.git")))),
			target: withCloneURLs(pull12(), "https://github.example.com/acme/widget.git", "git@ssh.github.example.com:acme/widget.git"),
			want:   CheckOut{},
		},
		{
			name:   "busy with uncommitted changes",
			world:  world(0, changed(fetched(widget("main"))), runeSlot()),
			target: pull12(),
			want:   busyPrompt("uncommitted changes", newWorkspace, stash, cancel),
		},
		{
			name:   "busy with an unsaved file has nothing to stash",
			world:  world(0, unsaved(fetched(widget("main")), 1), runeSlot()),
			target: pull12(),
			want: busyPrompt("an unsaved file", newWorkspace,
				Option{Label: "Stash and review here", Then: CheckOut{}}, cancel),
		},
		{
			name:   "busy with an agent chat",
			world:  world(0, agents(fetched(widget("main")), 2), runeSlot()),
			target: pull12(),
			want: busyPrompt("2 agent chats in progress", newWorkspace,
				Option{Label: "Stash and review here", Then: CheckOut{}}, cancel),
		},
		{
			name:   "busy with untracked files the head overwrites",
			world:  world(0, overwrites(fetched(widget("main")), "feature.txt"), runeSlot()),
			target: pull12(),
			want:   busyPrompt("an untracked file that #12 would overwrite", newWorkspace, stash, cancel),
		},
		{
			name: "busy for several reasons",
			world: world(0, overwrites(agents(unsaved(changed(fetched(widget("main"))), 2), 1),
				"a.txt", "b.txt"), runeSlot()),
			target: pull12(),
			want: busyPrompt("uncommitted changes, 2 unsaved files, an agent chat in progress and "+
				"2 untracked files that #12 would overwrite", newWorkspace, stash, cancel),
		},
		{
			name:   "busy with a rebase in progress",
			world:  world(0, operation(changed(fetched(widget("main"))), vctrl.OpRebase), runeSlot()),
			target: pull12(),
			want:   busyPrompt("a rebase in progress and uncommitted changes", newWorkspace, cancel),
		},
		{
			name:   "busy with an interrupted cherry-pick",
			world:  world(0, operation(fetched(widget("main")), vctrl.OpCherryPick), runeSlot()),
			target: pull12(),
			want:   busyPrompt("a cherry-pick in progress", newWorkspace, cancel),
		},
		{
			name:   "the review worktree of the target busy",
			world:  world(0, worktreeOf(changed(fetched(widget("main"))), pull12Key), runeSlot()),
			target: pull12(),
			want:   busyPrompt("uncommitted changes", stash, cancel),
		},
		{
			name:   "busy with all slots taken",
			world:  full(world(0, changed(fetched(widget("main"))))),
			target: pull12(),
			want: busyPrompt("uncommitted changes",
				Option{Label: "Review in a new workspace", Then: Fail{
					Message: "All 9 workspace slots are in use: close one to review #12.",
				}}, stash, cancel),
		},
		{
			name:   "another slot holds the repository",
			world:  world(0, runeSlot(), widget("main")),
			target: pull12(),
			want:   Switch{Slot: 1, Run: true},
		},
		{
			name:   "a remote workspace holds the repository",
			world:  world(0, runeSlot(), repoAt("ssh://dev.example.com/home/me/widget", "widget", "main")),
			target: pull12(),
			want:   Switch{Slot: 1, Run: true},
		},
		{
			name:   "a known clone holds the repository",
			world:  known(world(0, runeSlot()), "/Users/me/src/widget", origin("https://github.com/acme/widget")),
			target: pull12(),
			want: Prompt{
				Message: "#12 is in acme/widget, and this workspace holds ernestrc/rune. Open #12 in ~/src/widget?",
				Options: []Option{{Label: "Open workspace", Then: Open{Slot: 1, Dir: "/Users/me/src/widget"}}, cancel},
			},
		},
		{
			name:   "nothing holds the repository",
			world:  known(world(0, runeSlot()), "/Users/me/src/other", origin("https://github.com/acme/other")),
			target: pull12(),
			want: Prompt{
				Message: "#12 is in acme/widget, and this workspace holds ernestrc/rune. Open #12 in a new workspace?",
				Options: []Option{{Label: "Open workspace", Then: Open{Slot: 1, Dir: clone, Clone: true}}, cancel},
			},
		},
		{
			name:   "a workspace that isn't a repository",
			world:  world(0, Slot{URI: uri("docs:///"), Name: "docs"}),
			target: pull12(),
			want: Prompt{
				Message: "#12 is in acme/widget, and this workspace isn't a git repository. Open #12 in a new workspace?",
				Options: []Option{{Label: "Open workspace", Then: Open{Slot: 1, Dir: clone, Clone: true}}, cancel},
			},
		},
		{
			name:   "a repository without remotes",
			world:  world(0, repoSlot("scratch", "main")),
			target: pull12(),
			want: Prompt{
				Message: "#12 is in acme/widget, which this workspace doesn't hold. Open #12 in a new workspace?",
				Options: []Option{{Label: "Open workspace", Then: Open{Slot: 1, Dir: clone, Clone: true}}, cancel},
			},
		},
		{
			name:   "a slot whose git didn't answer in time",
			world:  world(0, runeSlot(), Slot{URI: uri("file:///Users/me/src/widget"), Name: "widget"}),
			target: pull12(),
			want: Prompt{
				Message: "#12 is in acme/widget, and this workspace holds ernestrc/rune. Open #12 in a new workspace?",
				Options: []Option{{Label: "Open workspace", Then: Open{Slot: 2, Dir: clone, Clone: true}}, cancel},
			},
		},
		{
			name:   "all slots taken",
			world:  full(world(0, runeSlot())),
			target: pull12(),
			want:   Fail{Message: "All 9 workspace slots are in use: close one to review #12."},
		},
		{
			name:   "a fork of another author",
			world:  world(0, fetched(widget("main"))),
			target: forkOf(pull12(), "mallory"),
			want: Prompt{
				Message: "Check out #12 from @mallory's fork? Language tools that build the project, " +
					"such as rust-analyzer, run its code.",
				Options: []Option{{Label: "  Check out  ", Then: Trust{Author: "mallory"}}, {Label: "Cancel "}},
			},
		},
		{
			name:   "a fork of another author before placement",
			world:  world(0, runeSlot()),
			target: forkOf(pull12(), "mallory"),
			want: Prompt{
				Message: "Check out #12 from @mallory's fork? Language tools that build the project, " +
					"such as rust-analyzer, run its code.",
				Options: []Option{{Label: "  Check out  ", Then: Trust{Author: "mallory"}}, {Label: "Cancel "}},
			},
		},
		{
			name:   "a fork of another author already checked out",
			world:  world(0, widget("h12")),
			target: forkOf(pull12(), "mallory"),
			want:   Review{},
		},
		{
			name:   "a fork of an author trusted",
			world:  trusting(world(0, fetched(widget("main"))), "mallory"),
			target: forkOf(pull12(), "Mallory"),
			want:   CheckOut{},
		},
		{
			name:   "a fork of the viewer",
			world:  world(0, fetched(widget("main"))),
			target: forkOf(pull12(), "ErnestRC"),
			want:   CheckOut{},
		},
		{
			name:   "a range whose head is checked out",
			world:  world(0, widget("f1")),
			target: rangeTarget(),
			want:   Review{},
		},
		{
			name:   "a range whose head isn't checked out",
			world:  world(0, widget("main")),
			target: rangeTarget(),
			want:   Fetch{},
		},
		{
			name:   "a range checked out in place",
			world:  world(0, fetched(widget("main")), widget("f1")),
			target: rangeTarget(),
			want:   CheckOut{},
		},
		{
			name:   "a range busy",
			world:  world(0, changed(fetched(widget("main")))),
			target: rangeTarget(),
			want: Prompt{
				Message: "Review main...feature here? widget has uncommitted changes.",
				Options: []Option{{Label: "Review in a new workspace", Then: AddWorktree{Slot: 1}}, stash, cancel},
			},
		},
		{
			name:   "a range in the empty slot",
			world:  world(1, widget("main")),
			target: rangeTarget(),
			want:   Fail{Message: "Open a repository, or paste a pull request's address."},
		},
		{
			name:   "a range in a workspace that isn't a repository",
			world:  world(0, Slot{URI: uri("file:///Users/me/notes"), Name: "notes"}),
			target: rangeTarget(),
			want:   Fail{Message: "This workspace isn't a git repository: open one, or paste a pull request's address."},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Plan(tt.world, tt.target))
		})
	}
}

func TestPlanGitLab(t *testing.T) {
	mr := idediff.Pull{
		PullRef: idediff.PullRef{Provider: vctrlcmd.ProviderGitLab, Host: "gitlab.com", Slug: "group/sub/widget", Number: 7},
		Title:   "Fix argv quoting", Head: "h7",
	}
	target := Target{Key: mr.Key(), Head: "h7", Pull: &mr, Pasted: mr.PullRef}
	assert.Equal(t, "mr-7", target.WorktreeName())
	assert.Equal(t, Fetch{Sources: []string{"origin"}},
		Plan(world(0, repoSlot("widget", "main", origin("git@gitlab.com:group/sub/widget.git"))), target))
	assert.Equal(t, Prompt{
		Message: "!7 is in group/sub/widget, and this workspace holds ernestrc/rune. Open !7 in a new workspace?",
		Options: []Option{{Label: "Open workspace", Then: Open{Slot: 1, Dir: "/data/repos/gitlab.com/group/sub/widget", Clone: true}}, cancel},
	}, Plan(world(0, runeSlot()), target))
}

func TestTarget(t *testing.T) {
	p := pull12()
	assert.Equal(t, "#12", p.Label())
	assert.Equal(t, "#12 «Fix argv quoting»", p.Name())
	assert.Equal(t, "pr-12", p.WorktreeName())
	assert.Equal(t, "refs/rune/reviews/12/", p.RefPrefix())
	r := rangeTarget()
	assert.Equal(t, "main...feature", r.Label())
	assert.Equal(t, "main...feature", r.Name())
	assert.Equal(t, "review-f1", r.WorktreeName())
	assert.Empty(t, r.RefPrefix())
}

const pull12Key = "github.com/acme/widget#12"

func pull12() Target {
	p := idediff.Pull{
		PullRef:   idediff.PullRef{Provider: vctrlcmd.ProviderGitHub, Host: "github.com", Slug: "acme/widget", Number: 12},
		Title:     "Fix argv quoting",
		Author:    "ernestrc",
		Head:      "h12",
		CloneURLs: []string{"https://github.com/acme/widget.git", "git@github.com:acme/widget.git"},
	}
	return Target{Arg: "https://github.com/acme/widget/pull/12", Key: pull12Key, Head: "h12", Pull: &p, Pasted: p.PullRef}
}

func forkOf(t Target, author string) Target {
	t.Pull.Fork, t.Pull.Author = "mallory/widget", author
	return t
}

func renamedFrom(t Target, slug string) Target {
	t.Pasted.Slug = slug
	return t
}

func withCloneURLs(t Target, urls ...string) Target {
	t.Pull.CloneURLs = urls
	return t
}

func rangeTarget() Target {
	return Target{Arg: "main...feature", Key: "range:main...feature", Head: "f1", Range: "main...feature"}
}

func world(focused int, slots ...Slot) World {
	for len(slots) < 9 {
		slots = append(slots, Slot{})
	}
	return World{
		Slots: slots, Focused: focused, CloneDir: "/data/repos", Home: "/Users/me", Viewer: "ernestrc",
	}
}

func full(w World) World {
	for i := range w.Slots {
		if w.Slots[i].Empty() {
			w.Slots[i] = repoSlot("other", "main")
		}
	}
	return w
}

func known(w World, dir string, remotes ...vctrl.GitRemote) World {
	w.Known = append(w.Known, Known{Dir: dir, Remotes: remotes})
	return w
}

func trusting(w World, author string) World {
	w.Trusted = map[string]bool{author: true}
	return w
}

func uri(s string) workspaceapi.URI {
	u, err := workspaceapi.ParseURI(s)
	if err != nil {
		panic(err)
	}
	return u
}

func origin(url string) vctrl.GitRemote {
	return vctrl.GitRemote{Name: "origin", URL: url}
}

func repoAt(u, name, head string, remotes ...vctrl.GitRemote) Slot {
	if len(remotes) == 0 {
		remotes = []vctrl.GitRemote{origin("https://github.com/acme/widget.git")}
	}
	return Slot{URI: uri(u), Name: name, Git: &Git{State: vctrl.CheckoutState{Head: head}, Remotes: remotes}}
}

func repoSlot(name, head string, remotes ...vctrl.GitRemote) Slot {
	return Slot{
		URI: uri("file:///Users/me/src/" + name), Name: name,
		Git: &Git{State: vctrl.CheckoutState{Head: head}, Remotes: remotes},
	}
}

func widget(head string) Slot {
	return repoSlot("widget", head, origin("git@github.com:acme/widget.git"))
}

func runeSlot() Slot {
	return repoSlot("rune", "r1", origin("git@github.com:ernestrc/rune.git"))
}

func fetched(s Slot) Slot {
	s.Git.Fetched = true
	return s
}

func changed(s Slot) Slot {
	s.Git.State.Changed = []string{"alpha.txt"}
	return s
}

func overwrites(s Slot, paths ...string) Slot {
	s.Git.Overwritten = paths
	return s
}

func operation(s Slot, op string) Slot {
	s.Git.State.Operation = op
	return s
}

func unsaved(s Slot, n int) Slot {
	s.Unsaved = n
	return s
}

func agents(s Slot, n int) Slot {
	s.Agents = n
	return s
}

func reviewing(s Slot, key string) Slot {
	s.Reviewing = key
	return s
}

func worktreeOf(s Slot, key string) Slot {
	s.WorktreeOf = key
	return s
}
