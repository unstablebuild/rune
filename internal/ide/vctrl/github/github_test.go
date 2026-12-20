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

package github

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/hostcli/hostclitest"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

func TestParsePull(t *testing.T) {
	ref := func(host, slug string, n int) idediff.PullRef {
		return idediff.PullRef{Provider: vctrlcmd.ProviderGitHub, Host: host, Slug: slug, Number: n}
	}
	tests := []struct {
		arg    string
		want   idediff.PullRef
		wantOK bool
	}{
		{arg: "https://github.com/acme/widget/pull/12", want: ref("github.com", "acme/widget", 12), wantOK: true},
		{arg: "https://github.com/acme/widget/pull/12/files", want: ref("github.com", "acme/widget", 12), wantOK: true},
		{arg: "https://github.com/acme/widget/pull/12/files?w=1#diff-1", want: ref("github.com", "acme/widget", 12), wantOK: true},
		{arg: "https://github.com/acme/widget/pull/12#discussion_r1", want: ref("github.com", "acme/widget", 12), wantOK: true},
		{arg: "  https://GitHub.com/Acme/Widget/pull/12/  ", want: ref("github.com", "Acme/Widget", 12), wantOK: true},
		{arg: "https://code.acme.com/acme/widget/pull/7", want: ref("code.acme.com", "acme/widget", 7), wantOK: true},
		{arg: "http://github.acme.local/acme/widget/pull/7", want: ref("github.acme.local", "acme/widget", 7), wantOK: true},
		{arg: "https://github.com/acme/widget/pull/0"},
		{arg: "https://github.com/acme/widget/pull/+1"},
		{arg: "https://github.com/acme/widget/pull/x"},
		{arg: "https://github.com/acme/widget/pull"},
		{arg: "https://github.com/acme/widget/pulls/12"},
		{arg: "https://github.com/acme/widget"},
		{arg: "https://github.com/acme/widget/compare/a...b"},
		{arg: "https://gitlab.com/g/p/-/merge_requests/3"},
		{arg: "ssh://github.com/acme/widget/pull/12"},
		{arg: "#12"},
		{arg: "pull"},
	}
	for _, tt := range tests {
		t.Run(tt.arg, func(t *testing.T) {
			got, ok := New(nil).ParsePull(tt.arg)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

var (
	headSHA = strings.Repeat("a", 40)
	baseSHA = strings.Repeat("b", 40)
	tipSHA  = strings.Repeat("c", 40)
)

const (
	githubPull12 = "gh api --hostname github.com repos/acme/widget/pulls/12"
	githubPulls  = "gh api --hostname github.com repos/o/r/commits/" // + head + /pulls
	githubFiles  = "gh api --hostname github.com --paginate repos/o/r/pulls/431/files?per_page=100"
	githubPost   = "gh api --hostname github.com -X POST repos/o/r/pulls/431/reviews --input -"
	aPatch       = "@@ -10,4 +10,4 @@\n ctx\n-old\n+new\n ctx2\n ctx3"
	newPatch     = "@@ -0,0 +1,2 @@\n+a\n+b"
)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	require.NoError(t, err)
	return u
}

func reasonOf(t *testing.T, err error) string {
	t.Helper()
	var np *idediff.NotPostableError
	require.ErrorAs(t, err, &np)
	return np.Reason
}

func pullJSON(fields string) string {
	return `{"number":12,"html_url":"https://github.com/acme/widget/pull/12","title":"Fix argv quoting",` +
		`"user":{"login":"mallory"},"head":{"sha":"` + headSHA + `","repo":{"full_name":"acme/widget"}},` +
		`"base":{"sha":"` + tipSHA + `","ref":"main","repo":{"full_name":"acme/widget",` +
		`"clone_url":"https://github.com/acme/widget.git","ssh_url":"git@github.com:acme/widget.git"}}` + fields + `}`
}

func TestResolve(t *testing.T) {
	open := idediff.Pull{
		PullRef: idediff.PullRef{Provider: vctrlcmd.ProviderGitHub, Host: "github.com", Slug: "acme/widget", Number: 12},
		URL:     mustURL(t, "https://github.com/acme/widget/pull/12"), Title: "Fix argv quoting", Author: "mallory",
		Head: headSHA, Base: tipSHA, BaseRef: "main",
		CloneURLs: []string{"https://github.com/acme/widget.git", "git@github.com:acme/widget.git"},
	}
	with := func(f func(*idediff.Pull)) idediff.Pull {
		p := open
		f(&p)
		return p
	}
	tests := []struct {
		name       string
		answer     hostclitest.Answer
		want       idediff.Pull
		wantReason string
		wantErr    string
	}{
		{name: "open", answer: hostclitest.Answer{Out: pullJSON(`,"state":"open"`)}, want: open},
		{
			name:   "merged",
			answer: hostclitest.Answer{Out: pullJSON(`,"state":"closed","merged_at":"2026-01-01T00:00:00Z"`)},
			want:   with(func(p *idediff.Pull) { p.State = idediff.PullMerged }),
		},
		{
			name:   "closed",
			answer: hostclitest.Answer{Out: pullJSON(`,"state":"closed","merged_at":null`)},
			want:   with(func(p *idediff.Pull) { p.State = idediff.PullClosed }),
		},
		{
			name:   "draft",
			answer: hostclitest.Answer{Out: pullJSON(`,"state":"open","draft":true`)},
			want:   with(func(p *idediff.Pull) { p.State = idediff.PullDraft }),
		},
		{
			name: "from a fork",
			answer: hostclitest.Answer{Out: strings.Replace(pullJSON(`,"state":"open"`),
				`"repo":{"full_name":"acme/widget"}`, `"repo":{"full_name":"mallory/widget"}`, 1)},
			want: with(func(p *idediff.Pull) { p.Fork = "mallory/widget" }),
		},
		{
			name: "from a deleted fork",
			answer: hostclitest.Answer{Out: strings.Replace(pullJSON(`,"state":"open"`),
				`"repo":{"full_name":"acme/widget"}`, `"repo":null`, 1)},
			want: with(func(p *idediff.Pull) { p.Fork = "(deleted)" }),
		},
		{
			name: "renamed",
			answer: hostclitest.Answer{Out: strings.ReplaceAll(pullJSON(`,"state":"open"`),
				`"full_name":"acme/widget"`, `"full_name":"acme/gadget"`)},
			want: with(func(p *idediff.Pull) { p.Slug = "acme/gadget" }),
		},
		{
			name:       "not found",
			answer:     hostclitest.Answer{Exit: 1, Out: `{"message":"Not Found"}`, Stderr: "gh: Not Found (HTTP 404)"},
			wantReason: "There's no pull request #12 in acme/widget on GitHub, or you can't see it.",
		},
		{
			name: "no access",
			answer: hostclitest.Answer{Exit: 1, Out: `{"message":"Resource protected by organization SAML enforcement."}`,
				Stderr: "gh: Resource protected by organization SAML enforcement. (HTTP 403)"},
			wantReason: "GitHub doesn't let you see acme/widget: Resource protected by organization SAML enforcement.",
		},
		{name: "no GitHub CLI", answer: hostclitest.Answer{Missing: true}, wantReason: "Install the GitHub CLI to review pull requests."},
		{
			name:       "signed out",
			answer:     hostclitest.Answer{Exit: 4, Stderr: "To get started with GitHub CLI, please run:  gh auth login"},
			wantReason: "Run gh auth login to review pull requests.",
		},
		{
			name:    "an error of GitHub",
			answer:  hostclitest.Answer{Exit: 1, Out: `{"message":"Server Error"}`, Stderr: "gh: Server Error (HTTP 500)"},
			wantErr: "GitHub: Server Error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.answer.Line = githubPull12
			run := hostclitest.New(t, tt.answer)
			got, err := New(run.Run).Resolve(context.Background(), idediff.PullRef{
				Provider: vctrlcmd.ProviderGitHub, Host: "github.com", Slug: "acme/widget", Number: 12,
			})
			switch {
			case tt.wantReason != "":
				assert.Equal(t, tt.wantReason, reasonOf(t, err))
				return
			case tt.wantErr != "":
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func githubPullJSON(head, state string) string {
	return `[{"number":431,"html_url":"https://github.com/o/r/pull/431","title":"Add reviews","state":"` + state +
		`","user":{"login":"o"},"head":{"sha":"` + head + `","repo":{"full_name":"o/r"}},"base":{"sha":"` + tipSHA +
		`","ref":"main","repo":{"full_name":"o/r","clone_url":"https://github.com/o/r.git"}}}]`
}

func githubFilePages() string {
	return `[{"filename":"a.go","status":"modified","changes":2,"patch":` + jsonString(aPatch) + `}]` +
		`[{"filename":"new.go","status":"added","changes":2,"patch":` + jsonString(newPatch) + `},` +
		`{"filename":"moved.go","previous_filename":"old.go","status":"renamed","patch":""},` +
		`{"filename":"huge.go","status":"modified","changes":90000}]`
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

var githubRemote = vctrlcmd.Remote{Provider: vctrlcmd.ProviderGitHub, Host: "github.com", Owner: "o", Repo: "r"}

// newRevs is a repository at headSHA on branch feature, whose branch
// starts at baseSHA off tipSHA.
func newRevs() *hostclitest.Revs {
	return &hostclitest.Revs{
		Ref: "feature", Head: headSHA, Remote: "git@github.com:o/r.git",
		Bases: map[string]string{tipSHA + " " + headSHA: baseSHA},
		Ranges: map[string]vctrl.Range{
			"main...feature": {Base: baseSHA, Head: headSHA, BaseName: "main", HeadName: "feature"},
		},
	}
}

func testRepo(revs *hostclitest.Revs) idediff.Repo {
	return idediff.Repo{Revs: revs, RemoteName: "origin", Remote: githubRemote}
}

func TestFindPull(t *testing.T) {
	feature := vctrl.Range{Base: baseSHA, Head: headSHA, BaseName: "main", HeadName: "feature"}
	tests := []struct {
		name       string
		rng        vctrl.Range
		script     []hostclitest.Answer
		revs       func(*hostclitest.Revs)
		wantReason string
		wantErr    string
	}{
		{
			name: "an open pull request at the head", rng: feature,
			script: []hostclitest.Answer{{Line: githubPulls, Out: githubPullJSON(headSHA, "open")}},
		},
		{
			name: "a clean working tree reviews HEAD", rng: vctrl.Range{Base: baseSHA, BaseName: "main"},
			script: []hostclitest.Answer{{Line: githubPulls + headSHA, Out: githubPullJSON(headSHA, "open")}},
		},
		{
			name: "a base GitHub has and the repository lacks", rng: feature,
			script: []hostclitest.Answer{{Line: githubPulls, Out: githubPullJSON(headSHA, "open")}},
			revs: func(r *hostclitest.Revs) {
				r.Bases = map[string]string{"origin/main " + headSHA: baseSHA}
			},
		},
		{
			name: "no pull request", rng: feature,
			script:     []hostclitest.Answer{{Line: githubPulls, Out: `[]`}},
			wantReason: "There's no pull request for feature on GitHub.",
		},
		{
			name: "a closed pull request", rng: feature,
			script:     []hostclitest.Answer{{Line: githubPulls, Out: githubPullJSON(headSHA, "closed")}},
			wantReason: "There's no pull request for feature on GitHub.",
		},
		{
			name: "a pull request at another commit", rng: feature,
			script:     []hostclitest.Answer{{Line: githubPulls, Out: githubPullJSON(strings.Repeat("d", 40), "open")}},
			wantReason: "#431 is at another commit than this review: push or pull feature to post it.",
		},
		{
			name: "a review of another base", rng: feature,
			script:     []hostclitest.Answer{{Line: githubPulls, Out: githubPullJSON(headSHA, "open")}},
			revs:       func(r *hostclitest.Revs) { r.Bases[tipSHA+" "+headSHA] = strings.Repeat("e", 40) },
			wantReason: "This review starts at another commit than #431, which merges into main: review main...feature to post it.",
		},
		{
			name: "a base the repository lacks", rng: feature,
			script:     []hostclitest.Answer{{Line: githubPulls, Out: githubPullJSON(headSHA, "open")}},
			revs:       func(r *hostclitest.Revs) { r.Bases = nil },
			wantReason: "Run git fetch origin to post this review.",
		},
		{
			name: "a commit GitHub doesn't have", rng: feature,
			script: []hostclitest.Answer{{Line: githubPulls, Exit: 1,
				Out: `{"message":"No commit found for SHA: aaa"}`, Stderr: "gh: No commit found for SHA: aaa (HTTP 422)"}},
			wantReason: "Push feature to GitHub to post this review.",
		},
		{
			name: "changes to commit", rng: vctrl.Range{Base: baseSHA, BaseName: "main"},
			revs:       func(r *hostclitest.Revs) { r.Dirty = []vctrl.FileChange{{NewPath: "x.go"}} },
			wantReason: "Commit and push your changes to post this review.",
		},
		{
			name: "no GitHub CLI", rng: feature,
			script:     []hostclitest.Answer{{Line: "gh", Missing: true}},
			wantReason: "Install the GitHub CLI to post reviews.",
		},
		{
			name: "signed out of GitHub", rng: feature,
			script: []hostclitest.Answer{{Line: "gh", Exit: 4,
				Stderr: "To get started with GitHub CLI, please run:  gh auth login"}},
			wantReason: "Run gh auth login to post reviews.",
		},
		{
			name: "an error of GitHub", rng: feature,
			script:  []hostclitest.Answer{{Line: "gh", Exit: 1, Out: `{"message":"Not Found"}`}},
			wantErr: "GitHub: Not Found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			revs := newRevs()
			if tt.revs != nil {
				tt.revs(revs)
			}
			run := hostclitest.New(t, tt.script...)
			got, err := New(run.Run).FindPull(context.Background(), testRepo(revs), tt.rng)
			switch {
			case tt.wantReason != "":
				assert.Equal(t, tt.wantReason, reasonOf(t, err))
				return
			case tt.wantErr != "":
				require.EqualError(t, err, tt.wantErr)
				var np *idediff.NotPostableError
				assert.NotErrorAs(t, err, &np)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, pull431(t), got)
			assert.Equal(t, []string{githubPulls + headSHA + "/pulls"}, run.Lines())
		})
	}
}

// pull431 is #431 of o/r, whose diff shows lines 10 to 13 of a.go.
func pull431(t *testing.T) idediff.Pull {
	return idediff.Pull{
		PullRef: idediff.PullRef{Provider: vctrlcmd.ProviderGitHub, Host: "github.com", Slug: "o/r", Number: 431},
		URL:     mustURL(t, "https://github.com/o/r/pull/431"), Title: "Add reviews", Author: "o",
		Head: headSHA, Base: tipSHA, BaseRef: "main", MergeBase: baseSHA,
		CloneURLs: []string{"https://github.com/o/r.git"},
	}
}

func lineComment(path string, start, end diffview.Position, body string) diffview.Comment {
	return diffview.Comment{Anchor: diffview.Anchor{Path: path, Start: start, End: end}, Body: body}
}

func newLine(n int) diffview.Position { return diffview.Position{Side: diffview.SideNew, Line: n} }

func oldLine(n int) diffview.Position { return diffview.Position{Side: diffview.SideOld, Line: n} }

type fakeFallback struct {
	submitted []diffview.Review
}

func (f *fakeFallback) Copy(context.Context) idediff.Copy {
	return idediff.Copy{Title: "Copy your review?", Detail: "Copied as Markdown.", Submit: "Copy review", Fallback: true}
}

func (f *fakeFallback) Submit(_ context.Context, r diffview.Review) (idediff.Result, error) {
	f.submitted = append(f.submitted, r)
	return idediff.Result{Message: "Copied."}, nil
}

func TestSinkPost(t *testing.T) {
	inline := lineComment("a.go", newLine(10), newLine(10), "Why new?")
	span := lineComment("a.go", oldLine(10), newLine(10), "Swap these.")
	added := lineComment("new.go", newLine(0), newLine(1), "Nice.")
	far := lineComment("a.go", newLine(100), newLine(100), "Far away.")
	file := diffview.Comment{Anchor: diffview.Anchor{Path: "a.go", File: true}, Body: "Split it."}
	outdated := lineComment("a.go", newLine(11), newLine(11), "Gone.")
	outdated.Outdated = true
	huge := lineComment("huge.go", newLine(1), newLine(1), "Too big to show.")
	rev := diffview.Review{Summary: "Close.", Comments: []diffview.Comment{inline, span, added, far, file, outdated, huge}}

	run := hostclitest.New(t,
		hostclitest.Answer{Line: githubFiles, Out: githubFilePages()},
		hostclitest.Answer{Line: githubPost, Out: `{"id":1,"html_url":"https://github.com/o/r/pull/431#pullrequestreview-1"}`},
	)
	s := New(run.Run).Sink(pull431(t), &fakeFallback{})
	cp := s.Copy(context.Background())
	assert.Equal(t, idediff.Copy{
		Title: "Post your review to GitHub?",
		Detail: "They're posted as one review on o/r#431, «Add reviews», " +
			"visible to everyone with access to the pull request.",
		Submit: "Post review", Discard: "Discard review", Button: "Post to GitHub",
	}, cp)
	res, err := s.Submit(context.Background(), rev)
	require.NoError(t, err)
	assert.Equal(t, idediff.Result{
		Message: "Review posted on #431.", URL: mustURL(t, "https://github.com/o/r/pull/431#pullrequestreview-1"),
	}, res)

	calls := run.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, githubPost, calls[1].Line)
	var got githubReview
	require.NoError(t, json.Unmarshal([]byte(calls[1].Stdin), &got))
	assert.Equal(t, githubReview{
		CommitID: headSHA, Event: "COMMENT",
		Body: strings.TrimSpace(diffview.Review{Summary: "Close.", Comments: []diffview.Comment{far, file, outdated, huge}}.Markdown("")),
		Comments: []githubComment{
			{Path: "a.go", Body: "Why new?", Line: 11, Side: "RIGHT"},
			{Path: "a.go", Body: "Swap these.", Line: 11, Side: "RIGHT", StartLine: 11, StartSide: "LEFT"},
			{Path: "new.go", Body: "Nice.", Line: 2, Side: "RIGHT", StartLine: 1, StartSide: "RIGHT"},
		},
	}, got)
}

func TestSinkPostFails(t *testing.T) {
	run := hostclitest.New(t,
		hostclitest.Answer{Line: githubFiles, Out: githubFilePages()},
		hostclitest.Answer{Line: githubPost, Exit: 1,
			Out: `{"message":"Unprocessable Entity","errors":["Review comments is invalid"]}`},
	)
	s := New(run.Run).Sink(pull431(t), &fakeFallback{})
	s.Copy(context.Background())
	_, err := s.Submit(context.Background(), diffview.Review{Summary: "ok"})
	require.EqualError(t, err, "GitHub: Unprocessable Entity: Review comments is invalid")
}

func TestSinkFallsBackWithoutTheFiles(t *testing.T) {
	run := hostclitest.New(t, hostclitest.Answer{Line: githubFiles, Exit: 4,
		Stderr: "To get started with GitHub CLI, please run:  gh auth login"})
	fallback := &fakeFallback{}
	s := New(run.Run).Sink(pull431(t), fallback)
	cp := s.Copy(context.Background())
	assert.True(t, cp.Fallback)
	assert.Equal(t, "Run gh auth login to post reviews. Copy the review as Markdown instead?", cp.Detail)
	assert.NoError(t, s.(idediff.Checker).Check(diffview.Anchor{Path: "z.go", Start: newLine(1), End: newLine(1)}))

	res, err := s.Submit(context.Background(), diffview.Review{Summary: "ok"})
	require.NoError(t, err)
	assert.Equal(t, "Copied.", res.Message)
	assert.Equal(t, []diffview.Review{{Summary: "ok"}}, fallback.submitted)
}

func TestSinkCheck(t *testing.T) {
	refused := "GitHub takes comments only on lines within 3 lines of a change"
	tests := []struct {
		name  string
		pages string
		a     diffview.Anchor
		want  string
	}{
		{name: "a file", a: diffview.Anchor{Path: "z.go", File: true}},
		{name: "a changed line", a: diffview.Anchor{Path: "a.go", Start: newLine(10), End: newLine(10)}},
		{name: "context in the hunk", a: diffview.Anchor{Path: "a.go", Start: oldLine(9), End: oldLine(9)}},
		{name: "lines across sides", a: diffview.Anchor{Path: "a.go", Start: oldLine(10), End: newLine(12)}},
		{name: "a line past the hunk", a: diffview.Anchor{Path: "a.go", Start: newLine(20), End: newLine(20)}, want: refused},
		{name: "a range out of the hunk", a: diffview.Anchor{Path: "a.go", Start: newLine(12), End: newLine(20)}, want: refused},
		{name: "a file the pull request doesn't change", a: diffview.Anchor{Path: "z.go", Start: newLine(1), End: newLine(1)}, want: refused},
		{name: "a file too large to show", a: diffview.Anchor{Path: "huge.go", Start: newLine(1), End: newLine(1)}},
		{
			name:  "a file past the files GitHub lists",
			pages: `[` + strings.Repeat(`{"filename":"x.go","status":"modified","patch":"@@ -1 +1 @@\n-a\n+b"},`, maxFiles-1) + `{"filename":"y.go"}]`,
			a:     diffview.Anchor{Path: "z.go", Start: newLine(1), End: newLine(1)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pages := tt.pages
			if pages == "" {
				pages = githubFilePages()
			}
			run := hostclitest.New(t, hostclitest.Answer{Line: githubFiles, Out: pages})
			s := New(run.Run).Sink(pull431(t), &fakeFallback{})
			require.NoError(t, s.(idediff.Checker).Check(tt.a), "nothing is refused before the files are read")
			s.Copy(context.Background())
			err := s.(idediff.Checker).Check(tt.a)
			if tt.want == "" {
				assert.NoError(t, err)
				return
			}
			assert.EqualError(t, err, tt.want)
		})
	}
}

func TestViewer(t *testing.T) {
	run := hostclitest.New(t, hostclitest.Answer{Line: "gh api --hostname github.com user", Out: `{"login":"ernestrc"}`})
	got, err := New(run.Run).Viewer(context.Background(), "github.com")
	require.NoError(t, err)
	assert.Equal(t, "ernestrc", got)
}

func TestClone(t *testing.T) {
	pull := pull431(t)
	tests := []struct {
		name       string
		answer     hostclitest.Answer
		wantReason string
	}{
		{name: "a partial clone"},
		{
			name:       "credentials git can't ask for",
			answer:     hostclitest.Answer{Exit: 128, Stderr: "fatal: could not read Username for 'https://github.com': terminal prompts disabled"},
			wantReason: "Run gh auth setup-git to fetch o/r.",
		},
		{name: "no GitHub CLI", answer: hostclitest.Answer{Missing: true}, wantReason: "Install the GitHub CLI to clone repositories."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.answer.Line = "gh repo clone"
			run := hostclitest.New(t, tt.answer)
			err := New(run.Run).Clone(context.Background(), pull, "/src/o/r")
			assert.Equal(t, []string{"gh repo clone github.com/o/r /src/o/r -- --filter=blob:none --no-checkout"}, run.Lines())
			if tt.wantReason != "" {
				assert.Equal(t, tt.wantReason, reasonOf(t, err))
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestHeadRef(t *testing.T) {
	assert.Equal(t, "refs/pull/12/head", New(nil).HeadRef(idediff.PullRef{Number: 12}))
}
