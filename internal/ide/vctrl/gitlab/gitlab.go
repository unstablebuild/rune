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

// Package gitlab reviews the merge requests of GitLab, self-hosted ones
// included, through the GitLab CLI, which holds the user's credentials.
package gitlab

import (
	"context"
	"crypto/sha1" //nolint:gosec // GitLab names diff lines by the SHA-1 of their path.
	"encoding/hex"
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

// Provider is GitLab, as an idediff.PullProvider.
type Provider struct {
	run hostcli.Runner
}

// New returns GitLab, reached through the glab tool run.
func New(run hostcli.Runner) *Provider {
	return &Provider{run: run}
}

// Name satisfies idediff.PullProvider.
func (p *Provider) Name() string {
	return "GitLab"
}

// Kind satisfies idediff.PullProvider.
func (p *Provider) Kind() vctrlcmd.Provider {
	return vctrlcmd.ProviderGitLab
}

// ParsePull satisfies idediff.PullProvider: the address of a merge
// request, https://host/group/project/-/merge_requests/N, on any host
// and in nested groups; what follows N, as /diffs, is left out.
func (p *Provider) ParsePull(arg string) (idediff.PullRef, bool) {
	u, err := url.Parse(strings.TrimSpace(arg))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return idediff.PullRef{}, false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	dash := -1
	for i, s := range segs {
		if s == "-" {
			dash = i
			break
		}
	}
	if dash < 2 || len(segs) < dash+3 || segs[dash+1] != "merge_requests" {
		return idediff.PullRef{}, false
	}
	for _, s := range segs[:dash] {
		if s == "" {
			return idediff.PullRef{}, false
		}
	}
	n, err := strconv.Atoi(segs[dash+2])
	if err != nil || n <= 0 || strings.ContainsAny(segs[dash+2], "+-") {
		return idediff.PullRef{}, false
	}
	return idediff.PullRef{
		Provider: vctrlcmd.ProviderGitLab, Host: strings.ToLower(u.Hostname()),
		Slug: strings.Join(segs[:dash], "/"), Number: n,
	}, true
}

type gitlabMerge struct {
	IID             int    `json:"iid"`
	WebURL          string `json:"web_url"`
	Title           string `json:"title"`
	State           string `json:"state"`
	Draft           bool   `json:"draft"`
	SHA             string `json:"sha"`
	TargetBranch    string `json:"target_branch"`
	SourceProjectID int    `json:"source_project_id"`
	TargetProjectID int    `json:"target_project_id"`
	Author          struct {
		Username string `json:"username"`
	} `json:"author"`
	References struct {
		Full string `json:"full"`
	} `json:"references"`
	DiffRefs struct {
		BaseSHA  string `json:"base_sha"`
		HeadSHA  string `json:"head_sha"`
		StartSHA string `json:"start_sha"`
	} `json:"diff_refs"`
}

type gitlabProject struct {
	PathWithNamespace string `json:"path_with_namespace"`
	HTTPURL           string `json:"http_url_to_repo"`
	SSHURL            string `json:"ssh_url_to_repo"`
}

// pull is mr, a merge request of slug on host.
func (mr gitlabMerge) pull(host, slug string) (idediff.Pull, error) {
	u, err := url.Parse(mr.WebURL)
	if err != nil {
		return idediff.Pull{}, fmt.Errorf("GitLab: the address of !%d: %w", mr.IID, err)
	}
	if full, _, ok := strings.Cut(mr.References.Full, "!"); ok && full != "" {
		slug = full
	}
	ret := idediff.Pull{
		PullRef: idediff.PullRef{Provider: vctrlcmd.ProviderGitLab, Host: host, Slug: slug, Number: mr.IID},
		URL:     u, Title: mr.Title, Author: mr.Author.Username,
		Head: mr.DiffRefs.HeadSHA, Base: mr.DiffRefs.StartSHA, BaseRef: mr.TargetBranch,
		MergeBase: mr.DiffRefs.BaseSHA,
		CloneURLs: []string{"https://" + host + "/" + slug + ".git"},
	}
	if ret.Head == "" {
		ret.Head = mr.SHA
	}
	switch {
	case mr.State == "merged":
		ret.State = idediff.PullMerged
	case mr.State != "opened":
		ret.State = idediff.PullClosed
	case mr.Draft:
		ret.State = idediff.PullDraft
	}
	return ret, nil
}

// Resolve satisfies idediff.PullProvider.
func (p *Provider) Resolve(ctx context.Context, ref idediff.PullRef) (idediff.Pull, error) {
	out, err := p.api(ctx, ref.Host, nil, fmt.Sprintf("%s/merge_requests/%d", project(ref.Slug), ref.Number))
	if err != nil {
		var te *hostcli.ToolError
		switch {
		case errors.As(err, &te) && strings.Contains(strings.ToLower(te.Message()), "not found"):
			return idediff.Pull{}, idediff.NotPostable(
				"There's no merge request !%d in %s on GitLab, or you can't see it.", ref.Number, ref.Slug)
		case errors.As(err, &te) && (strings.Contains(te.Message(), "403") || strings.Contains(te.Stderr, "HTTP 403")):
			return idediff.Pull{}, idediff.NotPostable(
				"GitLab doesn't let you see %s: %s.", ref.Slug, strings.TrimSuffix(te.Message(), "."))
		}
		return idediff.Pull{}, p.explain(err, "review merge requests")
	}
	var mr gitlabMerge
	if err := json.Unmarshal(out, &mr); err != nil {
		return idediff.Pull{}, fmt.Errorf("GitLab: read !%d: %w", ref.Number, err)
	}
	pull, err := mr.pull(ref.Host, ref.Slug)
	if err != nil {
		return idediff.Pull{}, err
	}
	if out, err := p.api(ctx, ref.Host, nil, "projects/"+strconv.Itoa(mr.TargetProjectID)); err == nil {
		var target gitlabProject
		if json.Unmarshal(out, &target) == nil && target.PathWithNamespace != "" {
			pull.Slug = target.PathWithNamespace
			pull.CloneURLs = nonEmpty(target.HTTPURL, target.SSHURL)
		}
	}
	if mr.SourceProjectID != mr.TargetProjectID {
		pull.Fork = "(deleted)"
		if out, err := p.api(ctx, ref.Host, nil, "projects/"+strconv.Itoa(mr.SourceProjectID)); err == nil {
			var source gitlabProject
			if json.Unmarshal(out, &source) == nil && source.PathWithNamespace != "" {
				pull.Fork = source.PathWithNamespace
			}
		}
	}
	return pull, nil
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

// FindPull satisfies idediff.PullProvider: the open merge request at the
// commit r shows, whose changes start where r does.
func (p *Provider) FindPull(ctx context.Context, repo idediff.Repo, r vctrl.Range) (idediff.Pull, error) {
	head, name, err := repo.Head(ctx, r)
	if err != nil {
		return idediff.Pull{}, err
	}
	proj := project(repo.Remote.Slug())
	out, err := p.api(ctx, repo.Remote.Host, nil, proj+"/repository/commits/"+head+"/merge_requests")
	if err != nil {
		if strings.Contains(err.Error(), "Commit Not Found") {
			return idediff.Pull{}, idediff.NotPostable("Push %s to GitLab to post this review.", name)
		}
		return idediff.Pull{}, p.explain(err, "post reviews")
	}
	var merges []gitlabMerge
	if err := json.Unmarshal(out, &merges); err != nil {
		return idediff.Pull{}, fmt.Errorf("GitLab: read the merge requests: %w", err)
	}
	var mr *gitlabMerge
	for i := range merges {
		if merges[i].State != "opened" {
			continue
		}
		if mr == nil || hostcli.SameCommit(merges[i].SHA, head) {
			mr = &merges[i]
		}
	}
	if mr == nil {
		return idediff.Pull{}, idediff.NotPostable("There's no merge request for %s on GitLab.", name)
	}
	out, err = p.api(ctx, repo.Remote.Host, nil, fmt.Sprintf("%s/merge_requests/%d", proj, mr.IID))
	if err != nil {
		return idediff.Pull{}, p.explain(err, "post reviews")
	}
	if err := json.Unmarshal(out, mr); err != nil {
		return idediff.Pull{}, fmt.Errorf("GitLab: read !%d: %w", mr.IID, err)
	}
	refs := mr.DiffRefs
	switch {
	case !hostcli.SameCommit(refs.HeadSHA, head):
		return idediff.Pull{}, idediff.NotPostable(
			"!%d is at another commit than this review: push or pull %s to post it.", mr.IID, name)
	case !hostcli.SameCommit(refs.BaseSHA, r.Base):
		return idediff.Pull{}, idediff.NotPostable("This review starts at another commit than !%d, which merges into %s: "+
			"review %s...%s to post it.", mr.IID, mr.TargetBranch, mr.TargetBranch, name)
	}
	return mr.pull(repo.Remote.Host, repo.Remote.Slug())
}

// Viewer satisfies idediff.PullProvider.
func (p *Provider) Viewer(ctx context.Context, host string) (string, error) {
	out, err := p.api(ctx, host, nil, "user")
	if err != nil {
		return "", p.explain(err, "review merge requests")
	}
	var v struct {
		Username string `json:"username"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return "", fmt.Errorf("GitLab: read the signed-in user: %w", err)
	}
	return v.Username, nil
}

// Clone satisfies idediff.PullProvider: a partial clone with nothing
// checked out. glab clones a project of gitlab.com as the user set it up
// to, and one of another host by its address.
func (p *Provider) Clone(ctx context.Context, pull idediff.Pull, dir string) error {
	repo := pull.Slug
	if pull.Host != "gitlab.com" {
		repo = "https://" + pull.Host + "/" + pull.Slug
	}
	_, err := p.run(ctx, "glab", []string{"repo", "clone", repo, dir, "--", "--filter=blob:none", "--no-checkout"}, nil)
	if err != nil {
		var te *hostcli.ToolError
		if errors.As(err, &te) && strings.Contains(te.Stderr, "terminal prompts disabled") {
			return idediff.NotPostable("Run glab auth login to fetch %s.", pull.Slug)
		}
		return p.explain(err, "clone repositories")
	}
	return nil
}

// HeadRef satisfies idediff.PullProvider.
func (p *Provider) HeadRef(ref idediff.PullRef) string {
	return fmt.Sprintf("refs/merge-requests/%d/head", ref.Number)
}

// Sink satisfies idediff.PullProvider.
func (p *Provider) Sink(pull idediff.Pull, fallback idediff.Sink) idediff.Sink {
	return &Sink{p: p, pull: pull, fallback: fallback}
}

// project is the path of the API of the project slug.
func project(slug string) string {
	return "projects/" + url.PathEscape(slug)
}

// api runs glab api with args on host.
func (p *Provider) api(ctx context.Context, host string, stdin []byte, args ...string) ([]byte, error) {
	return p.run(ctx, "glab", append([]string{"api", "--hostname", host}, args...), stdin)
}

// explain turns err, of glab, into a sentence for the user when it can,
// for glab failing to do what doing says.
func (p *Provider) explain(err error, doing string) error {
	var te *hostcli.ToolError
	switch {
	case !errors.As(err, &te):
		return err
	case te.Missing:
		return idediff.NotPostable("Install the GitLab CLI to %s.", doing)
	case te.Unauthenticated():
		return idediff.NotPostable("Run glab auth login to %s.", doing)
	}
	return fmt.Errorf("GitLab: %w", err)
}

type gitlabDiff struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	Diff        string `json:"diff"`
	NewFile     bool   `json:"new_file"`
	DeletedFile bool   `json:"deleted_file"`
	TooLarge    bool   `json:"too_large"`
}

type gitlabNote struct {
	Note     string          `json:"note"`
	Position *gitlabPosition `json:"position,omitempty"`
}

type gitlabPosition struct {
	PositionType string           `json:"position_type"`
	BaseSHA      string           `json:"base_sha"`
	StartSHA     string           `json:"start_sha"`
	HeadSHA      string           `json:"head_sha"`
	OldPath      string           `json:"old_path"`
	NewPath      string           `json:"new_path"`
	OldLine      int              `json:"old_line,omitempty"`
	NewLine      int              `json:"new_line,omitempty"`
	LineRange    *gitlabLineRange `json:"line_range,omitempty"`
}

type gitlabLineRange struct {
	Start gitlabRangeLine `json:"start"`
	End   gitlabRangeLine `json:"end"`
}

type gitlabRangeLine struct {
	LineCode string `json:"line_code"`
	Type     string `json:"type,omitempty"`
	OldLine  int    `json:"old_line,omitempty"`
	NewLine  int    `json:"new_line,omitempty"`
}

// Sink posts reviews on a merge request, as idediff.Sink and
// idediff.Checker. Its copy reads the diff of the merge request first:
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

// index is the diff of a merge request as GitLab shows it.
type index struct {
	hostcli.DiffIndex
	// unshown are the files whose lines GitLab doesn't show, being too
	// large: their comments go in the body of the review.
	unshown map[string]bool
}

// Copy satisfies idediff.Sink.
func (s *Sink) Copy(ctx context.Context) idediff.Copy {
	if _, err := s.load(ctx); err != nil {
		s.setFellBack(true)
		return idediff.FallbackCopy(ctx, s.fallback, "GitLab", err)
	}
	s.setFellBack(false)
	return idediff.Copy{
		Title: "Post your review to GitLab?",
		Detail: fmt.Sprintf("They're posted as one review on %s!%d, «%s», "+
			"visible to everyone with access to the merge request.", s.pull.Slug, s.pull.Number, s.pull.Title),
		Submit: "Post review", Discard: "Discard review", Button: "Post to GitLab",
	}
}

func (s *Sink) setFellBack(b bool) {
	s.mu.Lock()
	s.fellBack = b
	s.mu.Unlock()
}

// Submit satisfies idediff.Sink: a draft note per comment and one of the
// summary, published together. Should a draft fail, the drafts made are
// deleted.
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
		return ok && !ix.unshown[c.Path]
	})
	var notes []gitlabNote
	for _, c := range inline {
		start, end, _ := ix.Lines(c.Anchor)
		f := ix.File(c.Path)
		pos := &gitlabPosition{
			PositionType: "text", BaseSHA: s.pull.MergeBase, StartSHA: s.pull.Base, HeadSHA: s.pull.Head,
			OldPath: f.OldPath, NewPath: f.NewPath,
		}
		if pos.OldPath == "" {
			pos.OldPath = pos.NewPath
		}
		if pos.NewPath == "" {
			pos.NewPath = pos.OldPath
		}
		pos.OldLine, pos.NewLine = gitlabLines(end)
		if start != end {
			pos.LineRange = &gitlabLineRange{
				Start: gitlabRange(pos.NewPath, start), End: gitlabRange(pos.NewPath, end),
			}
		}
		notes = append(notes, gitlabNote{Note: c.Body, Position: pos})
	}
	if body != "" {
		notes = append(notes, gitlabNote{Note: body})
	}
	drafts := fmt.Sprintf("%s/merge_requests/%d/draft_notes", project(s.pull.Slug), s.pull.Number)
	var made []int
	discard := func(err error) (idediff.Result, error) {
		for _, id := range made {
			_, _ = s.p.api(context.WithoutCancel(ctx), s.pull.Host, nil, "-X", "DELETE", drafts+"/"+strconv.Itoa(id))
		}
		return idediff.Result{}, s.p.explain(err, "post reviews")
	}
	for _, n := range notes {
		in, err := json.Marshal(n)
		if err != nil {
			return discard(err)
		}
		out, err := s.p.api(ctx, s.pull.Host, in, "-X", "POST", drafts, "--input", "-", "-H", "Content-Type: application/json")
		if err != nil {
			return discard(err)
		}
		var made1 struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal(out, &made1); err != nil {
			return discard(fmt.Errorf("GitLab: read the draft note: %w", err))
		}
		made = append(made, made1.ID)
	}
	if _, err := s.p.api(ctx, s.pull.Host, nil, "-X", "POST", drafts+"/bulk_publish"); err != nil {
		return discard(err)
	}
	return idediff.Result{Message: fmt.Sprintf("Review posted on !%d.", s.pull.Number), URL: s.pull.URL}, nil
}

// gitlabLines numbers l as GitLab places a note on it: on the side it
// is on, or on both for a line both sides hold.
func gitlabLines(l hostcli.Line) (oldLine, newLine int) {
	switch l.Kind {
	case '-':
		return l.Old, 0
	case '+':
		return 0, l.New
	}
	return l.Old, l.New
}

// gitlabRange is l as an end of the lines a note spans.
func gitlabRange(path string, l hostcli.Line) gitlabRangeLine {
	sum := sha1.Sum([]byte(path)) //nolint:gosec // see the import.
	ret := gitlabRangeLine{LineCode: fmt.Sprintf("%s_%d_%d", hex.EncodeToString(sum[:]), l.Old, l.New)}
	ret.OldLine, ret.NewLine = gitlabLines(l)
	switch l.Kind {
	case '-':
		ret.Type = "old"
	case '+':
		ret.Type = "new"
	}
	return ret
}

// Check satisfies idediff.Checker: GitLab takes comments on the lines its
// diff shows, a hunk at a time. A file too large to show takes comments
// in the body of the review.
func (s *Sink) Check(a diffview.Anchor) error {
	s.mu.Lock()
	ix := s.index
	s.mu.Unlock()
	if ix == nil || a.File {
		return nil
	}
	if _, _, ok := ix.Lines(a); ok || ix.unshown[a.Path] {
		return nil
	}
	return errors.New("GitLab takes comments only on lines within 3 lines of a change")
}

// load reads the diff of the merge request, once.
func (s *Sink) load(ctx context.Context) (*index, error) {
	s.mu.Lock()
	ix := s.index
	s.mu.Unlock()
	if ix != nil {
		return ix, nil
	}
	out, err := s.p.api(ctx, s.pull.Host, nil, "--paginate",
		fmt.Sprintf("%s/merge_requests/%d/diffs?per_page=100", project(s.pull.Slug), s.pull.Number))
	if err != nil {
		return nil, s.p.explain(err, "post reviews")
	}
	diffs, err := hostcli.DecodeAll[gitlabDiff](out)
	if err != nil {
		return nil, fmt.Errorf("GitLab: read the diffs of !%d: %w", s.pull.Number, err)
	}
	ix = &index{unshown: map[string]bool{}}
	for _, d := range diffs {
		oldPath, newPath, key := d.OldPath, d.NewPath, d.NewPath
		switch {
		case d.NewFile:
			oldPath = ""
		case d.DeletedFile:
			newPath, key = "", d.OldPath
		}
		ix.Add(key, oldPath, newPath, d.Diff)
		if d.TooLarge {
			ix.unshown[key] = true
		}
	}
	s.mu.Lock()
	s.index = ix
	s.mu.Unlock()
	return ix, nil
}
