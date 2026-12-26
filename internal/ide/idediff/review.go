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

package idediff

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

// Changes is what a Source reviews.
type Changes struct {
	Range vctrl.Range
	// Root is the directory the paths of Files are relative to.
	Root  workspaceapi.URI
	Files []vctrl.FileChange
	Title string
	// Live means the review reads the changes again when a file is
	// saved, as a review of the working tree does.
	Live bool
}

// Source is what a review reviews. Its methods run off the UI
// goroutine.
type Source interface {
	// Key tells reviews apart: opening a source with the key of the open
	// review shows that review.
	Key() string
	// Read lists the changes.
	Read(ctx context.Context) (Changes, error)
	// Load reads the content of f, one of the files Read listed with r.
	Load(ctx context.Context, r vctrl.Range, f vctrl.FileChange, cfg Config) (diffview.FileData, error)
}

// Linker is a Source whose changes a code host shows: the code host
// button of the toolbar opens them.
type Linker interface {
	// CompareURL returns the address of the comparison of r on the code
	// host of remote.
	CompareURL(ctx context.Context, remote string, r vctrl.Range) (string, error)
}

// Sink is where a review goes when the user submits it. Its methods run
// off the UI goroutine.
type Sink interface {
	// Copy is the copy of the prompts and of the submit button. It may
	// take a while, such as to find where the review goes.
	Copy(ctx context.Context) Copy
	// Submit delivers r. An error keeps the review open, so the user
	// can try again.
	Submit(ctx context.Context, r diffview.Review) (Result, error)
}

// Checker is a Sink that takes comments only on some lines.
type Checker interface {
	// Check returns why a comment on a is refused, or nil.
	Check(a diffview.Anchor) error
}

// Copy is the copy of the prompts of a Sink.
type Copy struct {
	// Title asks whether to submit, as "Send your review to the agent?".
	Title string
	// Detail says what submitting does. It follows a count of the
	// comments.
	Detail string
	// Submit and Discard label the options that submit and discard the
	// review.
	Submit, Discard string
	// Button labels the submit button of the toolbar.
	Button string
	// Fallback means the sink can only copy the review as Markdown,
	// because where it meant to send it can't take it; Detail says why.
	Fallback bool
}

// withDefaults fills the labels c leaves empty.
func (c Copy) withDefaults() Copy {
	if c.Title == "" {
		c.Title = "Submit your review?"
	}
	if c.Submit == "" {
		c.Submit = "Submit"
	}
	if c.Discard == "" {
		c.Discard = "Discard"
	}
	if c.Button == "" {
		c.Button = c.Submit
	}
	return c
}

// Result is what a Sink says once it delivered a review.
type Result struct {
	// Message is the notice of the delivery.
	Message string
	// URL, when set, is where the review now is, which the review opens
	// or copies as Config.HostLink says.
	URL *url.URL
}

// Request opens a review.
type Request struct {
	Source Source
	// Sink is where the review goes; nil sends a review of a GitSource
	// where Diffview.SetSinks says, and any other review to the
	// clipboard.
	Sink Sink
	// Review is the summary and the comments the review opens with.
	Review diffview.Review
	// OnOpen, when set, hears whether the review opened, on the UI
	// goroutine: nil once it is shown, or the reason it is not, which it
	// is then left to report.
	OnOpen func(err error)
	// OnClose, when set, runs once the review that opened closes, or the
	// review is sent to the sink of another request.
	OnClose func()
	// Target is the argument of the diffview command that opens the
	// review again, which then shows it rather than asking to close it.
	Target string
	// Lease, when set, is the checkout the review made, which goes back
	// when the review closes, unless the workspace closes with it.
	Lease Lease
}

// Lease is a checkout a review made.
type Lease interface {
	// Release puts the checkout back, unless it changed during the
	// review, off the UI goroutine, and returns the notice of what became
	// of it.
	Release(ctx context.Context) (string, error)
}

// Refresher is a Source whose changes move on, such as a pull request
// pushed to: a refresh of its review brings them up to date first.
type Refresher interface {
	// Refresh brings the changes up to date, and returns where the
	// review goes from then on; nil when that doesn't change. An error
	// wrapping a *NotPostableError says why the changes can't move on.
	Refresh(ctx context.Context) (Sink, error)
}

// reviewCount counts the comments of r, as "3 comments on 2 files", and
// those others wrote, as "5 comments on 2 files, 3 from Agent".
func reviewCount(r diffview.Review) string {
	n, files := len(r.Comments), r.Files()
	if n == 0 {
		return "A summary without comments"
	}
	ret := fmt.Sprintf("%d %s on %d %s", n, plural(n, "comment"), files, plural(files, "file"))
	var authors []string
	by := map[string]int{}
	for _, c := range r.Comments {
		if c.Author == "" {
			continue
		}
		if by[c.Author] == 0 {
			authors = append(authors, c.Author)
		}
		by[c.Author]++
	}
	for _, a := range authors {
		ret += fmt.Sprintf(", %d from %s", by[a], a)
	}
	return ret
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// GitSource reviews a range of a git repository. Build it with
// NewGitSource or Diffview.GitSource.
type GitSource struct {
	// Title, when set, replaces the title the source gives its range.
	Title string

	revs vctrl.Revisions
	cwd  workspaceapi.URI
	spec string
	id   string

	mu   sync.Mutex
	read *Changes
}

// NewGitSource returns a source of the range spec, as the diffview
// command takes it, of the repository holding cwd, read through revs. A
// source with an id is a review of its own, apart from a review of the
// same range with another id.
func NewGitSource(revs vctrl.Revisions, cwd workspaceapi.URI, spec, id string) *GitSource {
	return &GitSource{revs: revs, cwd: cwd, spec: strings.TrimSpace(spec), id: id}
}

// Last returns the changes the source last read, which the review shows
// once it opened or refreshed; false before the first read.
func (s *GitSource) Last() (Changes, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.read == nil {
		return Changes{}, false
	}
	return *s.read, true
}

// Spec is the range the source reviews, as the diffview command takes
// it.
func (s *GitSource) Spec() string {
	return s.spec
}

// Revisions reads the repository the source reviews.
func (s *GitSource) Revisions() vctrl.Revisions {
	return s.revs
}

// Dir is a directory of the repository the source reviews.
func (s *GitSource) Dir() workspaceapi.URI {
	return s.cwd
}

// Key satisfies Source: the ID the source was built with, or its range.
func (s *GitSource) Key() string {
	if s.id != "" {
		return s.id
	}
	return "git:" + s.spec
}

// Read satisfies Source.
func (s *GitSource) Read(ctx context.Context) (Changes, error) {
	r, err := s.revs.ParseRange(ctx, s.spec)
	if err != nil {
		return Changes{}, err
	}
	rootPath, err := s.revs.RepoRoot(ctx)
	if err != nil {
		return Changes{}, err
	}
	root, err := workspaceapi.WithPath(s.cwd, rootPath)
	if err != nil {
		return Changes{}, err
	}
	files, err := s.revs.ChangedFiles(ctx, r)
	if err != nil {
		return Changes{}, err
	}
	head := r.HeadName
	if head == "" {
		head = "working tree"
	}
	title := s.Title
	if title == "" {
		title = fmt.Sprintf("%s → %s · %s", r.BaseName, head, path.Base(rootPath))
	}
	c := Changes{Range: r, Root: root, Files: files, Title: title, Live: r.WorkingTree()}
	s.mu.Lock()
	s.read = &c
	s.mu.Unlock()
	return c, nil
}

// Load satisfies Source.
func (s *GitSource) Load(
	ctx context.Context, r vctrl.Range, f vctrl.FileChange, cfg Config,
) (diffview.FileData, error) {
	fd, err := s.revs.RangeDiff(ctx, r, f)
	if err != nil {
		return diffview.FileData{}, err
	}
	var old, cur []byte
	if f.OldPath != "" && !f.Binary {
		if old, err = s.revs.FileAt(ctx, r.Base, f.OldPath); err != nil {
			return diffview.FileData{}, err
		}
	}
	if f.NewPath != "" && !f.Binary {
		if cur, err = s.revs.FileAt(ctx, r.Head, f.NewPath); err != nil {
			return diffview.FileData{}, err
		}
	}
	if cfg.MaxFileBytes > 0 && max(len(old), len(cur)) > cfg.MaxFileBytes {
		return diffview.FileData{Notice: "Large file: diff not shown."}, nil
	}
	return diffview.NewFileData(f, fd, old, cur, cfg.Options.MaxEmphasisRunes), nil
}

// CompareURL satisfies Linker. A side named HEAD becomes the branch HEAD
// is on, or the commit when HEAD is detached; the working tree compares
// as the current branch.
func (s *GitSource) CompareURL(ctx context.Context, remote string, r vctrl.Range) (string, error) {
	remoteURL, err := s.revs.RemoteURL(ctx, s.cwd, remote)
	if err != nil {
		return "", fmt.Errorf("git remote %s: %w", remote, err)
	}
	branch := func(fallback string) string {
		if ref, err := s.revs.ShortRef(ctx, s.cwd); err == nil && ref != "" && ref != "HEAD" {
			return ref
		}
		return fallback
	}
	base := r.BaseName
	if base == "HEAD" {
		base = r.Base
	}
	head := r.HeadName
	switch head {
	case "":
		head = branch(r.Base)
	case "HEAD":
		head = branch(r.Head)
	}
	return vctrlcmd.CompareURL(remoteURL, base, head)
}

// MarkdownSink copies a review to the clipboard as Markdown.
type MarkdownSink struct {
	Host Host
	// Title heads the Markdown.
	Title string
	// Reason, when set, says why the review is copied rather than sent
	// where it was meant to go, in place of the detail of the prompts.
	Reason string
}

// Copy satisfies Sink.
func (s MarkdownSink) Copy(context.Context) Copy {
	detail := "They're copied as Markdown, ready to paste anywhere."
	if s.Reason != "" {
		detail = s.Reason
	}
	return Copy{
		Title: "Copy your review?", Detail: detail,
		Submit: "Copy review", Discard: "Discard", Button: "Copy review",
		Fallback: true,
	}
}

// Submit satisfies Sink.
func (s MarkdownSink) Submit(_ context.Context, r diffview.Review) (Result, error) {
	if err := copyText(s.Host, r.Markdown(s.Title)); err != nil {
		return Result{}, fmt.Errorf("copy the review: %w", err)
	}
	return Result{Message: "Review copied as Markdown."}, nil
}

// NotPostableError says, in a sentence for the user, why a review can't
// be opened or posted.
type NotPostableError struct {
	// Reason is a sentence for the user, as "Commit and push your
	// changes to post this review."
	Reason string
}

func (e *NotPostableError) Error() string {
	return e.Reason
}

// NotPostable returns a *NotPostableError of the sentence format makes.
func NotPostable(format string, args ...any) error {
	return &NotPostableError{Reason: fmt.Sprintf(format, args...)}
}

// FallbackCopy is the copy of fallback for a review that host, as
// "GitHub", can't take for err: it says why and offers fallback instead.
// An empty host means the host isn't known.
func FallbackCopy(ctx context.Context, fallback Sink, host string, err error) Copy {
	why := err.Error()
	var np *NotPostableError
	switch {
	case errors.As(err, &np):
		why = np.Reason
	case host == "":
		why = "Looking up the pull request failed: " + strings.TrimSuffix(why, ".") + "."
	default:
		why = "Looking up the pull request on " + host + " failed: " + strings.TrimSuffix(why, ".") + "."
	}
	return fallbackCopy(ctx, fallback, why)
}

func fallbackCopy(ctx context.Context, fallback Sink, why string) Copy {
	cp := fallback.Copy(ctx)
	cp.Detail = why + " Copy the review as Markdown instead?"
	return cp
}

// Repo is a repository whose reviews a code host takes, through the
// remote RemoteName.
type Repo struct {
	Revs vctrl.Revisions
	// Dir is a directory of the repository.
	Dir        workspaceapi.URI
	RemoteName string
	Remote     vctrlcmd.Remote
}

// Head returns the commit whose changes rng shows, and a name for it:
// the branch, when the review doesn't name one, that HEAD is on. A
// review of the working tree shows the commit HEAD is at when the
// working tree has no changes, and is not postable otherwise.
func (r Repo) Head(ctx context.Context, rng vctrl.Range) (commit, name string, err error) {
	name = rng.HeadName
	if name == "" || name == "HEAD" {
		if ref, err := r.Revs.ShortRef(ctx, r.Dir); err == nil && ref != "" && ref != "HEAD" {
			name = ref
		}
	}
	if !rng.WorkingTree() {
		if name == "" || name == "HEAD" {
			name = shortCommit(rng.Head)
		}
		return rng.Head, name, nil
	}
	dirty := NotPostable("Commit and push your changes to post this review.")
	wt, err := r.Revs.ParseRange(ctx, "")
	if err != nil {
		return "", "", err
	}
	files, err := r.Revs.ChangedFiles(ctx, wt)
	if err != nil {
		return "", "", err
	}
	if len(files) > 0 || wt.Base == "" {
		return "", "", dirty
	}
	if name == "" || name == "HEAD" {
		name = shortCommit(wt.Base)
	}
	return wt.Base, name, nil
}

// MergeBase returns the merge base of head and the first of bases the
// repository holds.
func (r Repo) MergeBase(ctx context.Context, head string, bases ...string) (string, error) {
	err := errors.New("no base")
	for _, b := range bases {
		var mb string
		if mb, err = r.Revs.MergeBase(ctx, b, head); err == nil {
			return mb, nil
		}
	}
	return "", err
}

func shortCommit(c string) string {
	return c[:min(len(c), 7)]
}

// PullRef names a pull request: a merge request, on GitLab.
type PullRef struct {
	Provider vctrlcmd.Provider
	// Host is the domain of the code host, as "github.com".
	Host string
	// Slug names the repository on its host, as "acme/widget" or, on
	// GitLab, "group/subgroup/project". It is empty for #N and !N until
	// the remote they refer to says.
	Slug   string
	Number int
}

// Short names the pull request in its repository, as "#12", or "!12" on
// GitLab.
func (p PullRef) Short() string {
	if p.Provider == vctrlcmd.ProviderGitLab {
		return "!" + strconv.Itoa(p.Number)
	}
	return "#" + strconv.Itoa(p.Number)
}

// Key tells pull requests apart, as "github.com/acme/widget#12".
func (p PullRef) Key() string {
	return strings.ToLower(p.Host+"/"+p.Slug) + p.Short()
}

// PullState is where a pull request stands.
type PullState uint8

// The states of pull requests.
const (
	PullOpen PullState = iota
	PullDraft
	PullMerged
	PullClosed
)

// Pull is a pull request as its host describes it.
type Pull struct {
	// PullRef names the pull request, with the slug its host now gives
	// the repository, which a rename or a transfer changes.
	PullRef
	URL    *url.URL
	Title  string
	State  PullState
	Author string
	// Fork is the slug of the repository the changes come from, when it
	// isn't the repository of the pull request.
	Fork string
	// Head is the commit the pull request is at, and Base the tip of the
	// branch BaseRef it merges into.
	Head, Base string
	BaseRef    string
	// MergeBase is the commit the changes start from, when the host or
	// the repository said.
	MergeBase string
	// CloneURLs are the addresses of the repository of the pull request,
	// in the order to try them.
	CloneURLs []string
}

// Label names p for a title, as "#12 «Fix argv quoting»", with its
// state unless it is open.
func (p Pull) Label() string {
	ret := fmt.Sprintf("%s «%s»", p.Short(), p.Title)
	switch p.State {
	case PullDraft:
		ret += " (draft)"
	case PullMerged:
		ret += " (merged)"
	case PullClosed:
		ret += " (closed)"
	}
	return ret
}

// PullProvider is a code host whose pull requests Rune reviews. Its
// methods other than Name, Kind, ParsePull and HeadRef run off the UI
// goroutine.
type PullProvider interface {
	// Name names the host, as "GitHub".
	Name() string
	// Kind is the code host the provider is.
	Kind() vctrlcmd.Provider
	// ParsePull parses the address of a pull request of the host, false
	// for anything else.
	ParsePull(arg string) (PullRef, bool)
	// Resolve looks up p. An error wrapping a *NotPostableError says why
	// in a sentence for the user.
	Resolve(ctx context.Context, p PullRef) (Pull, error)
	// FindPull returns the open pull request whose changes r, a range of
	// repo, shows. An error wrapping a *NotPostableError says why a
	// review of r can't be posted.
	FindPull(ctx context.Context, repo Repo, r vctrl.Range) (Pull, error)
	// Viewer returns the user signed in to host.
	Viewer(ctx context.Context, host string) (string, error)
	// Clone clones the repository of p into dir, a directory that
	// doesn't exist yet, fetching file contents only as needed.
	Clone(ctx context.Context, p Pull, dir string) error
	// HeadRef is the ref of the repository of p that holds its head,
	// forks included.
	HeadRef(p PullRef) string
	// Sink returns where a review of p goes: on p, or to fallback when
	// the host can't take it.
	Sink(p Pull, fallback Sink) Sink
}

// resolveTTL is how long a pull request found stands for the changes it
// was found for, before the next Copy looks for it again.
const resolveTTL = 30 * time.Second

// resolveTimeout bounds a lookup of the pull request.
const resolveTimeout = 30 * time.Second

// ResolvingSink posts the reviews of a GitSource on the pull request of
// their changes, once found, and hands them to Fallback when no host
// takes them. The review goes where the copy last given said.
type ResolvingSink struct {
	Source *GitSource
	// Resolve returns the host of the repository of Source and the pull
	// request of the changes r; a nil host means no host takes reviews of
	// the repository.
	Resolve  func(ctx context.Context, r vctrl.Range) (PullProvider, Pull, error)
	Fallback Sink
	// Wait bounds how long Copy waits for the pull request. Past it, Copy
	// gives the copy of the fallback, and Resolved runs once the pull
	// request is found, or not.
	Wait time.Duration
	// Resolved, when set, runs off the UI goroutine once a pull request
	// Copy stopped waiting for is resolved.
	Resolved func()

	mu sync.Mutex
	// cur is the last lookup of the pull request, shown the one the last
	// Copy gave the copy of; nil when it gave the copy of the fallback.
	cur, shown *lookup
}

// lookup is a search for the pull request of the changes of rng.
type lookup struct {
	done chan struct{}
	rng  vctrl.Range
	// late means a Copy stopped waiting for the lookup.
	late bool

	at   time.Time
	sink Sink
	copy Copy
	host string
	err  error
}

// Copy satisfies Sink.
func (s *ResolvingSink) Copy(ctx context.Context) Copy {
	l := s.lookup(ctx)
	timer := time.NewTimer(s.Wait)
	defer timer.Stop()
	select {
	case <-l.done:
	case <-ctx.Done():
		s.show(nil)
		return s.Fallback.Copy(ctx)
	case <-timer.C:
		s.mu.Lock()
		select {
		case <-l.done:
			s.mu.Unlock()
		default:
			l.late, s.shown = true, nil
			s.mu.Unlock()
			return fallbackCopy(ctx, s.Fallback, "The code host didn't answer in time.")
		}
	}
	s.show(l)
	switch {
	case l.err != nil:
		return FallbackCopy(ctx, s.Fallback, l.host, l.err)
	case l.sink == nil:
		return s.Fallback.Copy(ctx)
	}
	return l.copy
}

// Submit satisfies Sink.
func (s *ResolvingSink) Submit(ctx context.Context, rev diffview.Review) (Result, error) {
	if l := s.postable(); l != nil {
		return l.sink.Submit(ctx, rev)
	}
	return s.Fallback.Submit(ctx, rev)
}

// Check satisfies Checker: the anchors the pull request the review goes
// to refuses.
func (s *ResolvingSink) Check(a diffview.Anchor) error {
	if l := s.postable(); l != nil {
		if c, ok := l.sink.(Checker); ok {
			return c.Check(a)
		}
	}
	return nil
}

// postable is the lookup the last copy given was of, nil unless it found
// a pull request.
func (s *ResolvingSink) postable() *lookup {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.shown; l != nil && l.sink != nil && l.err == nil {
		return l
	}
	return nil
}

func (s *ResolvingSink) show(l *lookup) {
	s.mu.Lock()
	s.shown = l
	s.mu.Unlock()
}

// lookup returns the lookup of the pull request of the changes the
// review shows, started now unless one is running or recent.
func (s *ResolvingSink) lookup(ctx context.Context) *lookup {
	c, ok := s.Source.Last()
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.cur; l != nil && l.rng == c.Range {
		select {
		case <-l.done:
			if time.Since(l.at) < resolveTTL {
				return l
			}
		default:
			return l
		}
	}
	l := &lookup{done: make(chan struct{}), rng: c.Range}
	s.cur = l
	if !ok || s.Resolve == nil {
		l.at = time.Now()
		close(l.done)
		return l
	}
	go debug.CapturePanicReport(func() {
		ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
		defer cancel()
		host, pull, err := s.Resolve(ctx, l.rng)
		var (
			sink Sink
			cp   Copy
			name string
		)
		if host != nil {
			name = host.Name()
		}
		if err == nil && host != nil {
			sink = host.Sink(pull, s.Fallback)
			cp = sink.Copy(ctx)
		}
		s.mu.Lock()
		l.sink, l.copy, l.host, l.err, l.at = sink, cp, name, err, time.Now()
		late := l.late
		close(l.done)
		s.mu.Unlock()
		if late && s.Resolved != nil {
			s.Resolved()
		}
	})
	return l
}

// Ref is what the diffview command reviews: a range of the repository,
// or a pull request.
type Ref struct {
	// Range is a range as Revisions.ParseRange takes it.
	Range string
	// Pull, when set, is the pull request to review instead.
	Pull *PullRef
}

// The hints of the targets of diffview that Rune can't review.
const (
	hintRepository  = "That's a repository, not a pull request: paste a pull request's address, or review a range such as main...HEAD."
	hintUnsupported = "Rune reviews pull requests on GitHub and GitLab."
)

// MultiSource reads the targets of the diffview command.
type MultiSource struct {
	// Providers parse the addresses of pull requests, in order.
	Providers []PullProvider
	// RemoteName names the remote #N and !N refer to.
	RemoteName string
	// RemoteURL returns the URL of the remote name.
	RemoteURL func(ctx context.Context, name string) (string, error)
}

// Parse parses arg, a target of diffview, without reading anything: the
// address of a pull request of one of the providers, #N or !N for pull
// request N of the remote RemoteName, else a range. The address of
// anything else is an error that says what to review instead.
func (m MultiSource) Parse(arg string) (Ref, error) {
	arg = strings.TrimSpace(arg)
	for _, p := range m.Providers {
		if ref, ok := p.ParsePull(arg); ok {
			return Ref{Pull: &ref}, nil
		}
	}
	if arg != "" && (arg[0] == '#' || arg[0] == '!') {
		n, err := strconv.Atoi(arg[1:])
		switch {
		case err != nil || strings.HasPrefix(arg[1:], "+") || strings.HasPrefix(arg[1:], "-"):
			return Ref{}, fmt.Errorf("%s isn't a pull request: write its number, as #12", arg)
		case n == 0:
			return Ref{}, fmt.Errorf("%s isn't a pull request: they're numbered from 1", arg)
		}
		return Ref{Pull: &PullRef{Number: n}}, nil
	}
	if err := rejectAddress(arg); err != nil {
		return Ref{}, err
	}
	return Ref{Range: arg}, nil
}

// rejectAddress returns why arg, unless it isn't an address, is not a
// pull request Rune reviews.
func rejectAddress(arg string) error {
	if !strings.Contains(arg, "://") {
		if r, err := vctrlcmd.ParseRemote(arg); err == nil && strings.Contains(arg, "@") && r.Host != "" {
			return NotPostable(hintRepository)
		}
		return nil
	}
	u, err := url.Parse(arg)
	if err != nil || u.Hostname() == "" {
		return NotPostable(hintUnsupported)
	}
	switch u.Scheme {
	case "ssh", "git", "git+ssh":
		return NotPostable(hintRepository)
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, s := range segs {
		if i < 2 || i == len(segs)-1 {
			continue
		}
		rest := strings.Join(segs[i+1:], "/")
		switch s {
		case "compare":
			return NotPostable("That's a comparison, not a pull request: review it as diffview %s.", rest)
		case "commit":
			return NotPostable("That's a commit, not a pull request: review it as diffview %s~..%s.", rest, rest)
		}
	}
	rem, err := vctrlcmd.ParseRemote(u.Scheme + "://" + u.Host + u.Path)
	switch {
	case err != nil:
		return NotPostable(hintUnsupported)
	case strings.HasSuffix(u.Path, ".git") || len(segs) == 2:
		return NotPostable(hintRepository)
	case rem.Provider == vctrlcmd.ProviderGitHub || rem.Provider == vctrlcmd.ProviderGitLab:
		if !strings.Contains(u.Path, "/pull") && !strings.Contains(u.Path, "/merge_requests") {
			return NotPostable(hintRepository)
		}
	}
	return NotPostable(hintUnsupported)
}

// Locate returns the provider of p, and p with the host and the slug of
// the repository RemoteName points at when it is #N or !N. An error says
// why in a sentence for the user.
func (m MultiSource) Locate(ctx context.Context, p PullRef) (PullRef, PullProvider, error) {
	if p.Host == "" {
		raw := ""
		var err error
		if m.RemoteURL != nil {
			raw, err = m.RemoteURL(ctx, m.RemoteName)
		}
		if err != nil || raw == "" {
			return p, nil, NotPostable("#%d names a pull request of the remote %s, which this repository lacks: "+
				"paste the pull request's address instead.", p.Number, m.RemoteName)
		}
		rem, err := vctrlcmd.ParseRemote(raw)
		if err != nil {
			return p, nil, NotPostable(hintUnsupported)
		}
		p.Provider, p.Host, p.Slug = rem.Provider, rem.Host, rem.Slug()
	}
	for _, prov := range m.Providers {
		if prov.Kind() == p.Provider {
			return p, prov, nil
		}
	}
	return p, nil, NotPostable(hintUnsupported)
}
