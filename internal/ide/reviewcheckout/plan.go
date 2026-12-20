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
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

// Target is what a review checks out.
type Target struct {
	// Arg is the argument of diffview that names the target, which the
	// slot the review opens in runs again.
	Arg string
	// Key tells reviews apart, as the review of the target is keyed.
	Key string
	// Head is the commit the review checks out.
	Head string
	// Pull is the pull request, nil for a range of the focused
	// workspace; Pasted names it as the user did, with the slug of the
	// repository before a rename.
	Pull   *idediff.Pull
	Pasted idediff.PullRef
	// HeadRef is the ref of the repository of the pull request that holds
	// its head, and HostName names its code host, as "GitHub".
	HeadRef, HostName string
	// Range names a range, as "main...feature", when Pull is nil, and
	// Base is the commit it starts from.
	Range, Base string
}

// Label names the target in a sentence, as "#12".
func (t Target) Label() string {
	if t.Pull == nil {
		return t.Range
	}
	return t.Pull.Short()
}

// Name names the target in a question, as "#12 «Fix argv quoting»".
func (t Target) Name() string {
	if t.Pull == nil || t.Pull.Title == "" {
		return t.Label()
	}
	return t.Pull.Short() + " «" + t.Pull.Title + "»"
}

// WorktreeName is the name of the directory of a worktree for the
// target: pr-12, mr-12 on GitLab, review-<commit> for a range.
func (t Target) WorktreeName() string {
	switch {
	case t.Pull == nil:
		return "review-" + short(t.Head)
	case t.Pull.Provider == vctrlcmd.ProviderGitLab:
		return "mr-" + strconv.Itoa(t.Pull.Number)
	}
	return "pr-" + strconv.Itoa(t.Pull.Number)
}

// RefPrefix is the prefix of the refs that hold what a review of the
// target fetched.
func (t Target) RefPrefix() string {
	if t.Pull == nil {
		return ""
	}
	return "refs/rune/reviews/" + strconv.Itoa(t.Pull.Number) + "/"
}

// repos are the repositories, as lowercase host/slug, a remote of the
// pull request holds: base reports whether the repository is the one of
// the pull request, rather than its fork.
func (t Target) repos() map[string]bool {
	p := t.Pull
	ret := map[string]bool{}
	if p.Fork != "" {
		ret[strings.ToLower(p.Host+"/"+p.Fork)] = false
	}
	ret[strings.ToLower(p.Host+"/"+p.Slug)] = true
	if t.Pasted.Slug != "" {
		ret[strings.ToLower(t.Pasted.Host+"/"+t.Pasted.Slug)] = true
	}
	for _, u := range p.CloneURLs {
		if r, err := vctrlcmd.ParseRemote(u); err == nil {
			ret[strings.ToLower(r.Host+"/"+r.Slug())] = true
		}
	}
	return ret
}

// match returns the remote of remotes that holds the pull request, and
// whether any holds it or its fork.
func (t Target) match(remotes []vctrl.GitRemote) (base string, ok bool) {
	repos := t.repos()
	for _, r := range remotes {
		rem, err := vctrlcmd.ParseRemote(r.URL)
		if err != nil {
			continue
		}
		isBase, found := repos[strings.ToLower(rem.Host+"/"+rem.Slug())]
		if !found {
			continue
		}
		ok = true
		if isBase && base == "" {
			base = r.Name
		}
	}
	return base, ok
}

// sources are where to fetch the pull request from: the remote base of
// the repository, when it has one, or else the addresses of the
// repository of the pull request; none for a range.
func (t Target) sources(base string) []string {
	switch {
	case t.Pull == nil:
		return nil
	case base != "":
		return []string{base}
	}
	return t.Pull.CloneURLs
}

// World is what Plan knows of the workspaces.
type World struct {
	// Slots are the workspace slots, in order; Focused is the index of
	// the one the review was asked for in.
	Slots   []Slot
	Focused int
	// Known are the clones on this machine no slot has open.
	Known []Known
	// CloneDir is where new clones go, as host/slug under it, and
	// InstallDir the data directory of the host of the focused slot,
	// where its worktrees go.
	CloneDir, InstallDir string
	// Home abbreviates the paths of prompts to ~.
	Home string
	// Viewer is the user signed in to the code host, empty when unknown.
	Viewer string
	// Trusted are the authors, lowercase, whose forks the user agreed to
	// check out.
	Trusted map[string]bool
}

// Slot is a workspace slot.
type Slot struct {
	// URI is the workspace open in the slot, zero when it is empty.
	URI workspaceapi.URI
	// Name names the workspace in prompts.
	Name string
	// Git is the repository of the workspace, nil when it isn't one or
	// didn't say in time.
	Git *Git
	// Unsaved counts the buffers with unsaved changes, and Agents the
	// agent chats at work or waiting for an answer.
	Unsaved, Agents int
	// Reviewing is the key of the review open in the slot.
	Reviewing string
	// WorktreeOf is the key of the target the workspace is a worktree
	// made to review.
	WorktreeOf string
}

// Empty reports whether no workspace is open in s.
func (s Slot) Empty() bool {
	return s.URI.String() == ""
}

// Git is a repository of a workspace.
type Git struct {
	State   vctrl.CheckoutState
	Remotes []vctrl.GitRemote
	// Fetched reports whether the repository holds the head of the
	// target, and Overwritten lists the untracked files its checkout
	// would overwrite, once it does.
	Fetched     bool
	Overwritten []string
}

// Known is a clone of a repository on this machine.
type Known struct {
	Dir     string
	Remotes []vctrl.GitRemote
}

// Decision is what Plan decides: one of Switch, Review, Fetch,
// CheckOut, Open, AddWorktree, Trust, Prompt and Fail.
type Decision interface {
	decision()
}

// Switch focuses the slot Slot and, when Run is set, runs the diffview
// of the target in it.
type Switch struct {
	Slot int
	Run  bool
}

// Review opens the review in the focused slot, whose HEAD is the head.
type Review struct{}

// Fetch fetches the head of the target into the repository of the
// focused slot from the first of Sources, remote names or URLs, that
// has it, then plans again.
type Fetch struct {
	Sources []string
}

// CheckOut checks the head out in the focused slot, stashing the changes
// in the way when Stash is set, and opens the review.
type CheckOut struct {
	Stash bool
}

// Open opens Dir in the empty slot Slot, cloning the pull request into
// it and checking its head out first when Clone is set, and runs the
// diffview of the target there.
type Open struct {
	Slot  int
	Dir   string
	Clone bool
}

// AddWorktree adds a worktree of the repository of the focused slot at
// the head, opens it in the empty slot Slot and runs the diffview of
// the target there.
type AddWorktree struct {
	Slot int
}

// Trust remembers the user agreed to check out the forks of Author,
// then plans again.
type Trust struct {
	Author string
}

// Prompt asks Message, and goes on as the option the user picks says.
type Prompt struct {
	Message string
	Options []Option
}

// Option is an answer to a Prompt: Then is nil for Cancel.
type Option struct {
	Label string
	Then  Decision
}

// Fail tells the user why the review can't open.
type Fail struct {
	Message string
}

func (Switch) decision()      {}
func (Review) decision()      {}
func (Fetch) decision()       {}
func (CheckOut) decision()    {}
func (Open) decision()        {}
func (AddWorktree) decision() {}
func (Trust) decision()       {}
func (Prompt) decision()      {}
func (Fail) decision()        {}

var cancel = Option{Label: "Cancel"}

// Plan decides where the review of t opens, and what it checks out.
func Plan(w World, t Target) Decision {
	if t.Pull == nil {
		return planRange(w, t)
	}
	for i, s := range w.Slots {
		if s.Reviewing == t.Key {
			return Switch{Slot: i}
		}
	}
	for i, s := range w.Slots {
		if s.Git == nil || s.Git.State.Head != t.Head {
			continue
		}
		if _, ok := t.match(s.Git.Remotes); !ok {
			continue
		}
		if i == w.Focused {
			return Review{}
		}
		return Switch{Slot: i, Run: true}
	}
	if d := w.confirmFork(t); d != nil {
		return d
	}
	focused := w.Slots[w.Focused]
	if focused.Empty() {
		return w.planEmpty(t)
	}
	if g := focused.Git; g != nil {
		if base, ok := t.match(g.Remotes); ok {
			return w.inPlace(t, base)
		}
	}
	for i, s := range w.Slots {
		if s.Git != nil && i != w.Focused {
			if _, ok := t.match(s.Git.Remotes); ok {
				return Switch{Slot: i, Run: true}
			}
		}
	}
	free, ok := w.free()
	if !ok {
		return w.full(t)
	}
	lead := w.mismatch(t)
	if k, ok := w.known(t); ok {
		return Prompt{
			Message: fmt.Sprintf("%s Open %s in %s?", lead, t.Label(), w.tilde(k)),
			Options: []Option{{Label: "Open workspace", Then: Open{Slot: free, Dir: k}}, cancel},
		}
	}
	return Prompt{
		Message: fmt.Sprintf("%s Open %s in a new workspace?", lead, t.Label()),
		Options: []Option{{Label: "Open workspace", Then: Open{Slot: free, Dir: w.cloneDir(t), Clone: true}}, cancel},
	}
}

func planRange(w World, t Target) Decision {
	s := w.Slots[w.Focused]
	if s.Empty() {
		return Fail{Message: "Open a repository, or paste a pull request's address."}
	}
	if s.Git == nil {
		return Fail{Message: "This workspace isn't a git repository: open one, or paste a pull request's address."}
	}
	return w.inPlace(t, "")
}

// planEmpty plans the review of a pull request in the empty focused
// slot.
func (w World) planEmpty(t Target) Decision {
	if k, ok := w.known(t); ok {
		return Open{Slot: w.Focused, Dir: k}
	}
	dir := w.cloneDir(t)
	for i, s := range w.Slots {
		if s.URI.Scheme() == "file" && s.URI.Path() == dir {
			return Switch{Slot: i, Run: true}
		}
	}
	return Open{Slot: w.Focused, Dir: dir, Clone: true}
}

// confirmFork asks before checking out a fork of a user other than the
// viewer, nil when it needn't.
func (w World) confirmFork(t Target) Decision {
	p := t.Pull
	if p.Fork == "" || p.Author == "" || strings.EqualFold(p.Author, w.Viewer) || w.Trusted[strings.ToLower(p.Author)] {
		return nil
	}
	return Prompt{
		Message: fmt.Sprintf("Check out %s from @%s's fork? Language tools that build the project, "+
			"such as rust-analyzer, run its code.", t.Label(), p.Author),
		// The prompt makes every button as wide as the widest label, so
		// the labels carry the padding of the buttons.
		Options: []Option{{Label: "  Check out  ", Then: Trust{Author: p.Author}}, {Label: "Cancel "}},
	}
}

// inPlace plans the checkout of the head in the focused slot, whose
// remote base holds the pull request, if any does.
func (w World) inPlace(t Target, base string) Decision {
	s := w.Slots[w.Focused]
	g := s.Git
	if g.State.Head == t.Head {
		return Review{}
	}
	if !g.Fetched {
		return Fetch{Sources: t.sources(base)}
	}
	reasons := busy(s, t)
	if len(reasons) == 0 {
		return CheckOut{}
	}
	stash := CheckOut{Stash: len(g.State.Changed) > 0 || len(g.Overwritten) > 0}
	var newWorkspace Decision = w.full(t)
	if free, ok := w.free(); ok {
		newWorkspace = AddWorktree{Slot: free}
	}
	var opts []Option
	if s.WorktreeOf != t.Key {
		opts = append(opts, Option{Label: "Review in a new workspace", Then: newWorkspace})
	}
	if g.State.Operation == "" {
		opts = append(opts, Option{Label: "Stash and review here", Then: stash})
	}
	return Prompt{
		Message: fmt.Sprintf("Review %s here? %s has %s.", t.Name(), s.Name, list(reasons)),
		Options: append(opts, cancel),
	}
}

// busy lists what checking out the head in s would disturb.
func busy(s Slot, t Target) []string {
	var ret []string
	g := s.Git
	if op := g.State.Operation; op != "" {
		ret = append(ret, article(op)+" "+op+" in progress")
	}
	if len(g.State.Changed) > 0 {
		ret = append(ret, "uncommitted changes")
	}
	if s.Unsaved > 0 {
		ret = append(ret, count(s.Unsaved, "unsaved file"))
	}
	if s.Agents > 0 {
		ret = append(ret, count(s.Agents, "agent chat")+" in progress")
	}
	if n := len(g.Overwritten); n > 0 {
		ret = append(ret, fmt.Sprintf("%s that %s would overwrite", count(n, "untracked file"), t.Label()))
	}
	return ret
}

func article(word string) string {
	if strings.ContainsRune("aeiou", rune(word[0])) {
		return "an"
	}
	return "a"
}

// count says n of noun, as "an agent chat" or "2 unsaved files".
func count(n int, noun string) string {
	if n == 1 {
		return article(noun) + " " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// list joins items as "a, b and c".
func list(items []string) string {
	if len(items) == 1 {
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// mismatch says the focused workspace doesn't hold the pull request.
func (w World) mismatch(t Target) string {
	in := fmt.Sprintf("%s is in %s", t.Label(), t.Pull.Slug)
	g := w.Slots[w.Focused].Git
	if g == nil {
		return in + ", and this workspace isn't a git repository."
	}
	if slug := holds(g.Remotes); slug != "" {
		return fmt.Sprintf("%s, and this workspace holds %s.", in, slug)
	}
	return in + ", which this workspace doesn't hold."
}

// holds names the repository of remotes, origin's when it has one.
func holds(remotes []vctrl.GitRemote) string {
	var ret string
	for _, r := range remotes {
		rem, err := vctrlcmd.ParseRemote(r.URL)
		if err != nil {
			continue
		}
		if r.Name == "origin" {
			return rem.Slug()
		}
		if ret == "" {
			ret = rem.Slug()
		}
	}
	return ret
}

// known returns the directory of a clone of the pull request no slot has
// open.
func (w World) known(t Target) (string, bool) {
	for _, k := range w.Known {
		if _, ok := t.match(k.Remotes); ok {
			return k.Dir, true
		}
	}
	return "", false
}

func (w World) cloneDir(t Target) string {
	return path.Join(w.CloneDir, strings.ToLower(t.Pull.Host), t.Pull.Slug)
}

// free returns the first empty slot.
func (w World) free() (int, bool) {
	for i, s := range w.Slots {
		if s.Empty() {
			return i, true
		}
	}
	return 0, false
}

func (w World) full(t Target) Fail {
	return Fail{Message: fmt.Sprintf("All %d workspace slots are in use: close one to review %s.", len(w.Slots), t.Label())}
}

func (w World) tilde(dir string) string {
	if w.Home != "" && strings.HasPrefix(dir, w.Home+"/") {
		return "~" + dir[len(w.Home):]
	}
	return dir
}
