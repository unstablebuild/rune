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

// Package github reviews the pull requests of GitHub and GitHub
// Enterprise through the GitHub CLI, which holds the user's credentials.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/hostcli"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

// maxFiles is the most files GitHub lists of a pull request.
const maxFiles = 3000

// Provider is GitHub, as an idediff.PullProvider.
type Provider struct {
	run hostcli.Runner
}

// New returns GitHub, reached through the gh tool run.
func New(run hostcli.Runner) *Provider {
	return &Provider{run: run}
}

// Name satisfies idediff.PullProvider.
func (p *Provider) Name() string {
	return "GitHub"
}

// Kind satisfies idediff.PullProvider.
func (p *Provider) Kind() vctrlcmd.Provider {
	return vctrlcmd.ProviderGitHub
}

// ParsePull satisfies idediff.PullProvider: the address of a pull
// request, https://host/owner/repo/pull/N, on any host, as GitHub
// Enterprise has its own; what follows N, as /files, is left out.
func (p *Provider) ParsePull(arg string) (idediff.PullRef, bool) {
	u, err := url.Parse(strings.TrimSpace(arg))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return idediff.PullRef{}, false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) < 4 || segs[0] == "" || segs[1] == "" || segs[2] != "pull" {
		return idediff.PullRef{}, false
	}
	n, err := strconv.Atoi(segs[3])
	if err != nil || n <= 0 || !isDigits(segs[3]) {
		return idediff.PullRef{}, false
	}
	return idediff.PullRef{
		Provider: vctrlcmd.ProviderGitHub, Host: strings.ToLower(u.Hostname()),
		Slug: segs[0] + "/" + segs[1], Number: n,
	}, true
}

func isDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

type githubRepo struct {
	FullName string `json:"full_name"`
	CloneURL string `json:"clone_url"`
	SSHURL   string `json:"ssh_url"`
}

type githubPull struct {
	Number   int     `json:"number"`
	HTMLURL  string  `json:"html_url"`
	Title    string  `json:"title"`
	State    string  `json:"state"`
	Draft    bool    `json:"draft"`
	MergedAt *string `json:"merged_at"`
	User     struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		SHA  string      `json:"sha"`
		Repo *githubRepo `json:"repo"`
	} `json:"head"`
	Base struct {
		SHA  string      `json:"sha"`
		Ref  string      `json:"ref"`
		Repo *githubRepo `json:"repo"`
	} `json:"base"`
}

// pull is gp, a pull request of slug on host.
func (gp githubPull) pull(host, slug string) (idediff.Pull, error) {
	u, err := url.Parse(gp.HTMLURL)
	if err != nil {
		return idediff.Pull{}, fmt.Errorf("GitHub: the address of #%d: %w", gp.Number, err)
	}
	ret := idediff.Pull{
		PullRef: idediff.PullRef{Provider: vctrlcmd.ProviderGitHub, Host: host, Slug: slug, Number: gp.Number},
		URL:     u, Title: gp.Title, Author: gp.User.Login,
		Head: gp.Head.SHA, Base: gp.Base.SHA, BaseRef: gp.Base.Ref,
	}
	if r := gp.Base.Repo; r != nil && r.FullName != "" {
		ret.Slug = r.FullName
		ret.CloneURLs = nonEmpty(r.CloneURL, r.SSHURL)
	}
	if len(ret.CloneURLs) == 0 {
		ret.CloneURLs = []string{"https://" + host + "/" + ret.Slug + ".git"}
	}
	switch r := gp.Head.Repo; {
	case r == nil:
		ret.Fork = "(deleted)"
	case !strings.EqualFold(r.FullName, ret.Slug):
		ret.Fork = r.FullName
	}
	switch {
	case gp.MergedAt != nil:
		ret.State = idediff.PullMerged
	case gp.State != "open":
		ret.State = idediff.PullClosed
	case gp.Draft:
		ret.State = idediff.PullDraft
	}
	return ret, nil
}

func nonEmpty(ss ...string) []string {
	var ret []string
	for _, s := range ss {
		if s != "" {
			ret = append(ret, s)
		}
	}
	return ret
}

// Resolve satisfies idediff.PullProvider.
func (p *Provider) Resolve(ctx context.Context, ref idediff.PullRef) (idediff.Pull, error) {
	out, err := p.api(ctx, ref.Host, nil, fmt.Sprintf("repos/%s/pulls/%d", ref.Slug, ref.Number))
	if err != nil {
		var te *hostcli.ToolError
		switch {
		case errors.As(err, &te) && strings.Contains(te.Message(), "Not Found"):
			return idediff.Pull{}, idediff.NotPostable(
				"There's no pull request #%d in %s on GitHub, or you can't see it.", ref.Number, ref.Slug)
		case errors.As(err, &te) && strings.Contains(te.Stderr, "HTTP 403"):
			return idediff.Pull{}, idediff.NotPostable(
				"GitHub doesn't let you see %s: %s.", ref.Slug, strings.TrimSuffix(te.Message(), "."))
		}
		return idediff.Pull{}, p.explain(err, "review pull requests")
	}
	var gp githubPull
	if err := json.Unmarshal(out, &gp); err != nil {
		return idediff.Pull{}, fmt.Errorf("GitHub: read #%d: %w", ref.Number, err)
	}
	return gp.pull(ref.Host, ref.Slug)
}

// FindPull satisfies idediff.PullProvider: the open pull request at the
// commit r shows, whose changes start where r does.
func (p *Provider) FindPull(ctx context.Context, repo idediff.Repo, r vctrl.Range) (idediff.Pull, error) {
	head, name, err := repo.Head(ctx, r)
	if err != nil {
		return idediff.Pull{}, err
	}
	out, err := p.api(ctx, repo.Remote.Host, nil, "repos/"+repo.Remote.Slug()+"/commits/"+head+"/pulls")
	if err != nil {
		if strings.Contains(err.Error(), "No commit found") {
			return idediff.Pull{}, idediff.NotPostable("Push %s to GitHub to post this review.", name)
		}
		return idediff.Pull{}, p.explain(err, "post reviews")
	}
	var pulls []githubPull
	if err := json.Unmarshal(out, &pulls); err != nil {
		return idediff.Pull{}, fmt.Errorf("GitHub: read the pull requests: %w", err)
	}
	var gp *githubPull
	for i := range pulls {
		if pulls[i].State != "open" {
			continue
		}
		if gp == nil || hostcli.SameCommit(pulls[i].Head.SHA, head) {
			gp = &pulls[i]
		}
	}
	switch {
	case gp == nil:
		return idediff.Pull{}, idediff.NotPostable("There's no pull request for %s on GitHub.", name)
	case !hostcli.SameCommit(gp.Head.SHA, head):
		return idediff.Pull{}, idediff.NotPostable(
			"#%d is at another commit than this review: push or pull %s to post it.", gp.Number, name)
	}
	base, err := repo.MergeBase(ctx, head, gp.Base.SHA, repo.RemoteName+"/"+gp.Base.Ref)
	if err != nil {
		return idediff.Pull{}, idediff.NotPostable("Run git fetch %s to post this review.", repo.RemoteName)
	}
	if !hostcli.SameCommit(base, r.Base) {
		return idediff.Pull{}, idediff.NotPostable("This review starts at another commit than #%d, which merges into %s: "+
			"review %s...%s to post it.", gp.Number, gp.Base.Ref, gp.Base.Ref, name)
	}
	pull, err := gp.pull(repo.Remote.Host, repo.Remote.Slug())
	if err != nil {
		return idediff.Pull{}, err
	}
	pull.MergeBase = base
	return pull, nil
}

// Viewer satisfies idediff.PullProvider.
func (p *Provider) Viewer(ctx context.Context, host string) (string, error) {
	out, err := p.api(ctx, host, nil, "user")
	if err != nil {
		return "", p.explain(err, "review pull requests")
	}
	var v struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return "", fmt.Errorf("GitHub: read the signed-in user: %w", err)
	}
	return v.Login, nil
}

// Clone satisfies idediff.PullProvider: a partial clone, as the user
// set gh up to clone, with nothing checked out.
func (p *Provider) Clone(ctx context.Context, pull idediff.Pull, dir string) error {
	_, err := p.run(ctx, "gh", []string{
		"repo", "clone", pull.Host + "/" + pull.Slug, dir, "--", "--filter=blob:none", "--no-checkout",
	}, nil)
	if err != nil {
		var te *hostcli.ToolError
		if errors.As(err, &te) && strings.Contains(te.Stderr, "terminal prompts disabled") {
			return idediff.NotPostable("Run gh auth setup-git to fetch %s.", pull.Slug)
		}
		return p.explain(err, "clone repositories")
	}
	return nil
}

// HeadRef satisfies idediff.PullProvider.
func (p *Provider) HeadRef(ref idediff.PullRef) string {
	return fmt.Sprintf("refs/pull/%d/head", ref.Number)
}

// Sink satisfies idediff.PullProvider.
func (p *Provider) Sink(pull idediff.Pull, fallback idediff.Sink) idediff.Sink {
	return &Sink{p: p, pull: pull, fallback: fallback}
}

// api runs gh api with args on host.
func (p *Provider) api(ctx context.Context, host string, stdin []byte, args ...string) ([]byte, error) {
	return p.run(ctx, "gh", append([]string{"api", "--hostname", host}, args...), stdin)
}

// explain turns err, of gh, into a sentence for the user when it can,
// for gh failing to do what doing says.
func (p *Provider) explain(err error, doing string) error {
	var te *hostcli.ToolError
	switch {
	case !errors.As(err, &te):
		return err
	case te.Missing:
		return idediff.NotPostable("Install the GitHub CLI to %s.", doing)
	case te.Unauthenticated():
		return idediff.NotPostable("Run gh auth login to %s.", doing)
	}
	return fmt.Errorf("GitHub: %w", err)
}

type githubFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
	Status           string `json:"status"`
	Changes          int    `json:"changes"`
	Patch            string `json:"patch"`
}

type githubReview struct {
	CommitID string          `json:"commit_id"`
	Event    string          `json:"event"`
	Body     string          `json:"body,omitempty"`
	Comments []githubComment `json:"comments"`
}

type githubComment struct {
	Path      string `json:"path"`
	Body      string `json:"body"`
	Line      int    `json:"line"`
	Side      string `json:"side"`
	StartLine int    `json:"start_line,omitempty"`
	StartSide string `json:"start_side,omitempty"`
}

// Sink posts reviews on a pull request, as idediff.Sink and
// idediff.Checker. Its copy reads the diff of the pull request first:
// until then, it refuses no comment.
type Sink struct {
	p        *Provider
	pull     idediff.Pull
	fallback idediff.Sink

	mu    sync.Mutex
	index *index
	// fellBack means the last copy given was of the fallback.
	fellBack bool
}

// index is the diff of a pull request as GitHub shows it.
type index struct {
	hostcli.DiffIndex
	// unshown are the files whose lines GitHub doesn't show, as it
	// lists only so many files and patches only so large: their
	// comments go in the body of the review.
	unshown   map[string]bool
	truncated bool
}

// shows reports whether GitHub lists the file path.
func (ix *index) shows(path string) bool {
	return ix.File(path) != nil && !ix.unshown[path]
}

// Copy satisfies idediff.Sink.
func (s *Sink) Copy(ctx context.Context) idediff.Copy {
	if _, err := s.load(ctx); err != nil {
		s.setFellBack(true)
		return idediff.FallbackCopy(ctx, s.fallback, "GitHub", err)
	}
	s.setFellBack(false)
	return idediff.Copy{
		Title: "Post your review to GitHub?",
		Detail: fmt.Sprintf("They're posted as one review on %s#%d, «%s», "+
			"visible to everyone with access to the pull request.", s.pull.Slug, s.pull.Number, s.pull.Title),
		Submit: "Post review", Discard: "Discard review", Button: "Post to GitHub",
	}
}

func (s *Sink) setFellBack(b bool) {
	s.mu.Lock()
	s.fellBack = b
	s.mu.Unlock()
}

// Submit satisfies idediff.Sink: one review of comments, which GitHub
// posts at once or not at all.
func (s *Sink) Submit(ctx context.Context, rev diffview.Review) (idediff.Result, error) {
	s.mu.Lock()
	fellBack := s.fellBack
	s.mu.Unlock()
	if fellBack {
		return s.fallback.Submit(ctx, rev)
	}
	ix, err := s.load(ctx)
	if err != nil {
		return idediff.Result{}, err
	}
	inline, body := hostcli.Split(rev, func(c diffview.Comment) bool {
		_, _, ok := ix.Lines(c.Anchor)
		return ok && ix.shows(c.Path)
	})
	payload := githubReview{CommitID: s.pull.Head, Event: "COMMENT", Body: body, Comments: []githubComment{}}
	for _, c := range inline {
		gc := githubComment{Path: c.Path, Body: c.Body, Line: c.End.Line + 1, Side: githubSide(c.End.Side)}
		if c.Start != c.End {
			gc.StartLine, gc.StartSide = c.Start.Line+1, githubSide(c.Start.Side)
		}
		payload.Comments = append(payload.Comments, gc)
	}
	in, err := json.Marshal(payload)
	if err != nil {
		return idediff.Result{}, err
	}
	out, err := s.p.api(ctx, s.pull.Host, in, "-X", "POST",
		fmt.Sprintf("repos/%s/pulls/%d/reviews", s.pull.Slug, s.pull.Number), "--input", "-")
	if err != nil {
		return idediff.Result{}, s.p.explain(err, "post reviews")
	}
	res := idediff.Result{Message: fmt.Sprintf("Review posted on #%d.", s.pull.Number), URL: s.pull.URL}
	var posted struct {
		HTMLURL string `json:"html_url"`
	}
	if json.Unmarshal(out, &posted) == nil && posted.HTMLURL != "" {
		if u, err := url.Parse(posted.HTMLURL); err == nil {
			res.URL = u
		}
	}
	return res, nil
}

func githubSide(s diffview.Side) string {
	if s == diffview.SideOld {
		return "LEFT"
	}
	return "RIGHT"
}

// Check satisfies idediff.Checker: GitHub takes comments on the lines
// its diff shows, a hunk at a time. A file whose lines it doesn't show
// takes comments in the body of the review.
func (s *Sink) Check(a diffview.Anchor) error {
	s.mu.Lock()
	ix := s.index
	s.mu.Unlock()
	if ix == nil || a.File {
		return nil
	}
	if _, _, ok := ix.Lines(a); ok || ix.unshown[a.Path] || (ix.truncated && ix.File(a.Path) == nil) {
		return nil
	}
	return errors.New("GitHub takes comments only on lines within 3 lines of a change")
}

// load reads the diff of the pull request, once.
func (s *Sink) load(ctx context.Context) (*index, error) {
	s.mu.Lock()
	ix := s.index
	s.mu.Unlock()
	if ix != nil {
		return ix, nil
	}
	out, err := s.p.api(ctx, s.pull.Host, nil, "--paginate",
		fmt.Sprintf("repos/%s/pulls/%d/files?per_page=100", s.pull.Slug, s.pull.Number))
	if err != nil {
		return nil, s.p.explain(err, "post reviews")
	}
	files, err := hostcli.DecodeAll[githubFile](out)
	if err != nil {
		return nil, fmt.Errorf("GitHub: read the files of #%d: %w", s.pull.Number, err)
	}
	ix = &index{unshown: map[string]bool{}, truncated: len(files) >= maxFiles}
	for _, f := range files {
		oldPath, newPath := f.Filename, f.Filename
		switch {
		case f.Status == "added":
			oldPath = ""
		case f.Status == "removed":
			newPath = ""
		case f.PreviousFilename != "":
			oldPath = f.PreviousFilename
		}
		ix.Add(f.Filename, oldPath, newPath, f.Patch)
		if f.Patch == "" && f.Changes > 0 {
			ix.unshown[f.Filename] = true
		}
	}
	s.mu.Lock()
	s.index = ix
	s.mu.Unlock()
	return ix, nil
}
