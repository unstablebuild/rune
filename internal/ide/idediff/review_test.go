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
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/hostcli/hostclitest"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

var (
	headSHA = strings.Repeat("a", 40)
	baseSHA = strings.Repeat("b", 40)
	tipSHA  = strings.Repeat("c", 40)
)

func newHostRevs() *hostclitest.Revs {
	return &hostclitest.Revs{
		Ref: "feature", Head: headSHA, Remote: "git@github.com:o/r.git",
		Bases: map[string]string{tipSHA + " " + headSHA: baseSHA},
		Ranges: map[string]vctrl.Range{
			"main...feature": {Base: baseSHA, Head: headSHA, BaseName: "main", HeadName: "feature"},
		},
	}
}

func TestRepoHead(t *testing.T) {
	tests := []struct {
		name       string
		rng        vctrl.Range
		ref        string
		dirty      []vctrl.FileChange
		wantCommit string
		wantName   string
		wantReason string
	}{
		{
			name: "a named head", rng: vctrl.Range{Base: baseSHA, Head: headSHA, HeadName: "topic"},
			wantCommit: headSHA, wantName: "topic",
		},
		{
			name: "HEAD is named by its branch", rng: vctrl.Range{Base: baseSHA, Head: headSHA, HeadName: "HEAD"},
			ref: "feature", wantCommit: headSHA, wantName: "feature",
		},
		{
			name: "a detached HEAD is named by its commit", rng: vctrl.Range{Base: baseSHA, Head: headSHA, HeadName: "HEAD"},
			ref: "HEAD", wantCommit: headSHA, wantName: "aaaaaaa",
		},
		{
			name: "a clean working tree shows HEAD", rng: vctrl.Range{Base: baseSHA},
			ref: "feature", wantCommit: headSHA, wantName: "feature",
		},
		{
			name: "a working tree with changes", rng: vctrl.Range{Base: baseSHA},
			ref: "feature", dirty: []vctrl.FileChange{{NewPath: "x.go"}},
			wantReason: "Commit and push your changes to post this review.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			revs := newHostRevs()
			revs.Ref, revs.Dirty = tt.ref, tt.dirty
			commit, name, err := Repo{Revs: revs}.Head(context.Background(), tt.rng)
			if tt.wantReason != "" {
				var np *NotPostableError
				require.ErrorAs(t, err, &np)
				assert.Equal(t, tt.wantReason, np.Reason)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantCommit, commit)
			assert.Equal(t, tt.wantName, name)
		})
	}
}

func TestRepoMergeBase(t *testing.T) {
	revs := newHostRevs()
	revs.Bases["origin/main "+headSHA] = baseSHA
	mb, err := Repo{Revs: revs}.MergeBase(context.Background(), headSHA, "gone", "origin/main")
	require.NoError(t, err)
	assert.Equal(t, baseSHA, mb)
	_, err = Repo{Revs: revs}.MergeBase(context.Background(), headSHA, "gone")
	assert.Error(t, err)
}

func TestPullLabel(t *testing.T) {
	p := Pull{PullRef: PullRef{Provider: vctrlcmd.ProviderGitHub, Number: 12}, Title: "Fix argv quoting"}
	assert.Equal(t, "#12 «Fix argv quoting»", p.Label())
	p.State = PullMerged
	assert.Equal(t, "#12 «Fix argv quoting» (merged)", p.Label())
	p.State = PullClosed
	assert.Equal(t, "#12 «Fix argv quoting» (closed)", p.Label())
	p.State, p.Provider = PullDraft, vctrlcmd.ProviderGitLab
	assert.Equal(t, "!12 «Fix argv quoting» (draft)", p.Label())
}

func TestPullRefKey(t *testing.T) {
	assert.Equal(t, "github.com/acme/widget#12",
		PullRef{Provider: vctrlcmd.ProviderGitHub, Host: "GitHub.com", Slug: "Acme/Widget", Number: 12}.Key())
	assert.Equal(t, "gitlab.com/g/sub/p!7",
		PullRef{Provider: vctrlcmd.ProviderGitLab, Host: "gitlab.com", Slug: "g/sub/p", Number: 7}.Key())
}

// fakeProvider parses the addresses of pull requests on hub.test as
// https://hub.test/owner/repo/pr/N, and finds the pull request find
// says, whose sink takes comments on every file but far.go.
type fakeProvider struct {
	kind vctrlcmd.Provider
	find func(context.Context, vctrl.Range) (Pull, error)

	mu     sync.Mutex
	finds  []vctrl.Range
	posted []diffview.Review
}

func (p *fakeProvider) Name() string            { return "Hub" }
func (p *fakeProvider) Kind() vctrlcmd.Provider { return p.kind }

func (p *fakeProvider) ParsePull(arg string) (PullRef, bool) {
	rest, ok := strings.CutPrefix(arg, "https://hub.test/")
	if !ok {
		return PullRef{}, false
	}
	segs := strings.Split(rest, "/")
	if len(segs) != 4 || segs[2] != "pr" || segs[3] != "1" {
		return PullRef{}, false
	}
	return PullRef{Provider: p.kind, Host: "hub.test", Slug: segs[0] + "/" + segs[1], Number: 1}, true
}

func (p *fakeProvider) Resolve(context.Context, PullRef) (Pull, error) {
	return Pull{}, errors.New("unused")
}

func (p *fakeProvider) FindPull(ctx context.Context, _ Repo, r vctrl.Range) (Pull, error) {
	p.mu.Lock()
	p.finds = append(p.finds, r)
	p.mu.Unlock()
	return p.find(ctx, r)
}

func (p *fakeProvider) Viewer(context.Context, string) (string, error) { return "me", nil }
func (p *fakeProvider) Clone(context.Context, Pull, string) error      { return nil }
func (p *fakeProvider) HeadRef(PullRef) string                         { return "refs/pr/1" }

func (p *fakeProvider) Sink(pull Pull, _ Sink) Sink {
	return &hubSink{p: p, pull: pull}
}

func (p *fakeProvider) found() []vctrl.Range {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]vctrl.Range(nil), p.finds...)
}

type hubSink struct {
	p    *fakeProvider
	pull Pull
}

func (s *hubSink) Copy(context.Context) Copy {
	return Copy{Title: "Post to Hub?", Detail: s.pull.Title, Button: "Post to Hub"}
}

func (s *hubSink) Submit(_ context.Context, rev diffview.Review) (Result, error) {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	s.p.posted = append(s.p.posted, rev)
	return Result{Message: "Posted on #1.", URL: s.pull.URL}, nil
}

func (s *hubSink) Check(a diffview.Anchor) error {
	if a.Path == "far.go" {
		return errors.New("too far")
	}
	return nil
}

type copyFallback struct {
	mu        sync.Mutex
	submitted []diffview.Review
}

func (f *copyFallback) Copy(context.Context) Copy {
	return Copy{Title: "Copy your review?", Detail: "Copied as Markdown.", Submit: "Copy review", Fallback: true}
}

func (f *copyFallback) Submit(_ context.Context, r diffview.Review) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submitted = append(f.submitted, r)
	return Result{Message: "Copied."}, nil
}

func hubPull(t *testing.T) Pull {
	u, err := url.Parse("https://hub/1")
	require.NoError(t, err)
	return Pull{PullRef: PullRef{Number: 1}, Title: "Add reviews", URL: u}
}

// readHubSource is a source of main...feature that read its changes.
func readHubSource(t *testing.T, revs *hostclitest.Revs) *GitSource {
	t.Helper()
	root, err := workspaceapi.FileURI("/repo")
	require.NoError(t, err)
	src := NewGitSource(revs, root, "main...feature", "")
	_, err = src.Read(context.Background())
	require.NoError(t, err)
	return src
}

func newResolvingSink(t *testing.T, p PullProvider, err error) (*ResolvingSink, *copyFallback) {
	fallback := &copyFallback{}
	return &ResolvingSink{
		Source: readHubSource(t, newHostRevs()), Fallback: fallback, Wait: 5 * time.Second,
		Resolve: func(ctx context.Context, r vctrl.Range) (PullProvider, Pull, error) {
			if p == nil {
				return nil, Pull{}, err
			}
			pull, err := p.FindPull(ctx, Repo{}, r)
			return p, pull, err
		},
	}, fallback
}

var hubReview = diffview.Review{Summary: "Close."}

func TestResolvingSinkPostsOnThePullRequest(t *testing.T) {
	p := &fakeProvider{find: func(context.Context, vctrl.Range) (Pull, error) { return hubPull(t), nil }}
	s, fallback := newResolvingSink(t, p, nil)

	assert.Equal(t, Copy{Title: "Post to Hub?", Detail: "Add reviews", Button: "Post to Hub"}, s.Copy(context.Background()))
	res, err := s.Submit(context.Background(), hubReview)
	require.NoError(t, err)
	assert.Equal(t, Result{Message: "Posted on #1.", URL: hubPull(t).URL}, res)
	assert.Equal(t, []diffview.Review{hubReview}, p.posted)
	assert.Empty(t, fallback.submitted)
	assert.Equal(t, []vctrl.Range{{Base: baseSHA, Head: headSHA, BaseName: "main", HeadName: "feature"}}, p.found())
}

func TestResolvingSinkFallsBack(t *testing.T) {
	tests := []struct {
		name       string
		provider   PullProvider
		err        error
		wantDetail string
	}{
		{name: "no host takes reviews", wantDetail: "Copied as Markdown."},
		{
			name: "the review can't be posted",
			provider: &fakeProvider{find: func(context.Context, vctrl.Range) (Pull, error) {
				return Pull{}, NotPostable("There's no pull request for feature on Hub.")
			}},
			wantDetail: "There's no pull request for feature on Hub. Copy the review as Markdown instead?",
		},
		{
			name: "the host fails",
			provider: &fakeProvider{find: func(context.Context, vctrl.Range) (Pull, error) {
				return Pull{}, errors.New("Hub: Not Found")
			}},
			wantDetail: "Looking up the pull request on Hub failed: Hub: Not Found. Copy the review as Markdown instead?",
		},
		{
			name:       "the host can't be told",
			err:        errors.New("no remote"),
			wantDetail: "Looking up the pull request failed: no remote. Copy the review as Markdown instead?",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, fallback := newResolvingSink(t, tt.provider, tt.err)
			cp := s.Copy(context.Background())
			assert.True(t, cp.Fallback)
			assert.Equal(t, "Copy your review?", cp.Title)
			assert.Equal(t, tt.wantDetail, cp.Detail)

			res, err := s.Submit(context.Background(), hubReview)
			require.NoError(t, err)
			assert.Equal(t, "Copied.", res.Message)
			assert.Equal(t, []diffview.Review{hubReview}, fallback.submitted)
			assert.NoError(t, s.Check(diffview.Anchor{Path: "far.go"}))
		})
	}
}

func TestResolvingSinkWithoutChangesReadFallsBack(t *testing.T) {
	root, err := workspaceapi.FileURI("/repo")
	require.NoError(t, err)
	p := &fakeProvider{find: func(context.Context, vctrl.Range) (Pull, error) { return hubPull(t), nil }}
	s := &ResolvingSink{
		Source: NewGitSource(newHostRevs(), root, "main...feature", ""), Fallback: &copyFallback{}, Wait: time.Second,
		Resolve: func(ctx context.Context, r vctrl.Range) (PullProvider, Pull, error) {
			pull, err := p.FindPull(ctx, Repo{}, r)
			return p, pull, err
		},
	}
	assert.True(t, s.Copy(context.Background()).Fallback)
	assert.Empty(t, p.found())
}

func TestResolvingSinkStopsWaitingForASlowHost(t *testing.T) {
	release := make(chan struct{})
	p := &fakeProvider{find: func(context.Context, vctrl.Range) (Pull, error) {
		<-release
		return hubPull(t), nil
	}}
	resolved := make(chan struct{}, 1)
	s, _ := newResolvingSink(t, p, nil)
	s.Wait = 10 * time.Millisecond
	s.Resolved = func() { resolved <- struct{}{} }

	cp := s.Copy(context.Background())
	assert.True(t, cp.Fallback)
	assert.Equal(t, "The code host didn't answer in time. Copy the review as Markdown instead?", cp.Detail)
	_, err := s.Submit(context.Background(), hubReview)
	require.NoError(t, err)
	assert.Empty(t, p.posted, "the copy given said the review is copied")

	close(release)
	select {
	case <-resolved:
	case <-time.After(5 * time.Second):
		t.Fatal("Resolved didn't run")
	}
	assert.Equal(t, "Post to Hub?", s.Copy(context.Background()).Title)
	assert.Len(t, p.found(), 1, "the lookup that finished stands")
}

func TestResolvingSinkLooksUpTheChangesTheReviewShows(t *testing.T) {
	p := &fakeProvider{find: func(context.Context, vctrl.Range) (Pull, error) { return hubPull(t), nil }}
	revs := newHostRevs()
	src := readHubSource(t, revs)
	s, _ := newResolvingSink(t, p, nil)
	s.Source = src
	s.Copy(context.Background())
	s.Copy(context.Background())
	require.Len(t, p.found(), 1, "a recent lookup stands")

	moved := vctrl.Range{Base: baseSHA, Head: tipSHA, BaseName: "main", HeadName: "feature"}
	revs.SetRange("main...feature", moved)
	_, err := src.Read(context.Background())
	require.NoError(t, err)
	s.Copy(context.Background())
	found := p.found()
	require.Len(t, found, 2)
	assert.Equal(t, moved, found[1])
}

func TestResolvingSinkCheck(t *testing.T) {
	p := &fakeProvider{find: func(context.Context, vctrl.Range) (Pull, error) { return hubPull(t), nil }}
	s, _ := newResolvingSink(t, p, nil)
	far := diffview.Anchor{Path: "far.go"}
	require.NoError(t, s.Check(far), "nothing is refused before the pull request is found")

	s.Copy(context.Background())
	require.EqualError(t, s.Check(far), "too far")
	require.NoError(t, s.Check(diffview.Anchor{Path: "a.go"}))
}

func TestMultiSourceParse(t *testing.T) {
	m := MultiSource{Providers: []PullProvider{&fakeProvider{kind: vctrlcmd.ProviderGitHub}}}
	pull := func(slug string, n int) Ref {
		return Ref{Pull: &PullRef{Provider: vctrlcmd.ProviderGitHub, Host: "hub.test", Slug: slug, Number: n}}
	}
	tests := []struct {
		arg     string
		want    Ref
		wantErr string
	}{
		{arg: "", want: Ref{}},
		{arg: "main", want: Ref{Range: "main"}},
		{arg: " main...HEAD ", want: Ref{Range: "main...HEAD"}},
		{arg: "a..b", want: Ref{Range: "a..b"}},
		{arg: "pull", want: Ref{Range: "pull"}},
		{arg: "HEAD@{1}", want: Ref{Range: "HEAD@{1}"}},
		{arg: "https://hub.test/acme/widget/pr/1", want: pull("acme/widget", 1)},
		{arg: "#12", want: Ref{Pull: &PullRef{Number: 12}}},
		{arg: "!7", want: Ref{Pull: &PullRef{Number: 7}}},
		{arg: "#0", wantErr: "#0 isn't a pull request: they're numbered from 1"},
		{arg: "#x", wantErr: "#x isn't a pull request: write its number, as #12"},
		{arg: "#-1", wantErr: "#-1 isn't a pull request: write its number, as #12"},
		{arg: "https://github.com/acme/widget", wantErr: hintRepository},
		{arg: "https://github.com/acme/widget.git", wantErr: hintRepository},
		{arg: "https://github.com/acme/widget/tree/main", wantErr: hintRepository},
		{arg: "https://gitlab.com/g/sub/p", wantErr: hintRepository},
		{arg: "git@github.com:acme/widget.git", wantErr: hintRepository},
		{arg: "ssh://git@github.com/acme/widget.git", wantErr: hintRepository},
		{
			arg:     "https://github.com/acme/widget/compare/main...feature",
			wantErr: "That's a comparison, not a pull request: review it as diffview main...feature.",
		},
		{
			arg:     "https://gitlab.com/g/p/-/compare/main...feature",
			wantErr: "That's a comparison, not a pull request: review it as diffview main...feature.",
		},
		{
			arg:     "https://github.com/acme/widget/commit/abc1234",
			wantErr: "That's a commit, not a pull request: review it as diffview abc1234~..abc1234.",
		},
		{arg: "https://bitbucket.org/acme/widget/pull-requests/3", wantErr: hintUnsupported},
		{arg: "https://gitea.com/acme/widget/pulls/3", wantErr: hintUnsupported},
		{arg: "https://codeberg.org/acme/widget/pulls/3/files", wantErr: hintUnsupported},
		{arg: "https://", wantErr: hintUnsupported},
		{arg: "https://%zz", wantErr: hintUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.arg, func(t *testing.T) {
			got, err := m.Parse(tt.arg)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMultiSourceShortFormUsesTheRemote(t *testing.T) {
	github := &fakeProvider{kind: vctrlcmd.ProviderGitHub}
	gitlab := &fakeProvider{kind: vctrlcmd.ProviderGitLab}
	tests := []struct {
		name         string
		remote       string
		remoteErr    error
		want         PullRef
		wantProvider PullProvider
		wantErr      string
	}{
		{
			name: "GitHub", remote: "git@github.com:acme/widget.git",
			want:         PullRef{Provider: vctrlcmd.ProviderGitHub, Host: "github.com", Slug: "acme/widget", Number: 12},
			wantProvider: github,
		},
		{
			name: "GitLab", remote: "https://gitlab.com/g/sub/p.git",
			want:         PullRef{Provider: vctrlcmd.ProviderGitLab, Host: "gitlab.com", Slug: "g/sub/p", Number: 12},
			wantProvider: gitlab,
		},
		{name: "an unknown host", remote: "git@example.com:acme/widget.git", wantErr: hintUnsupported},
		{name: "not a remote", remote: "/srv/widget.git", wantErr: hintUnsupported},
		{
			name: "no remote", remoteErr: errors.New("No such remote 'origin'"),
			wantErr: "#12 names a pull request of the remote origin, which this repository lacks: " +
				"paste the pull request's address instead.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var asked string
			m := MultiSource{
				Providers: []PullProvider{github, gitlab}, RemoteName: "origin",
				RemoteURL: func(_ context.Context, name string) (string, error) {
					asked = name
					return tt.remote, tt.remoteErr
				},
			}
			got, p, err := m.Locate(context.Background(), PullRef{Number: 12})
			assert.Equal(t, "origin", asked)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Same(t, tt.wantProvider, p)
		})
	}

	m := MultiSource{Providers: []PullProvider{github, gitlab}}
	ref := PullRef{Provider: vctrlcmd.ProviderGitLab, Host: "gitlab.com", Slug: "g/p", Number: 3}
	got, p, err := m.Locate(context.Background(), ref)
	require.NoError(t, err)
	assert.Equal(t, ref, got, "an address needs no remote")
	assert.Same(t, gitlab, p)
}
