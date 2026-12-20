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

package gitlab

import (
	"context"
	"crypto/sha1" //nolint:gosec // GitLab names diff lines by the SHA-1 of their path.
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/hostcli"
	"unstable.build/rune/internal/ide/vctrl/hostcli/hostclitest"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

func TestParsePull(t *testing.T) {
	ref := func(host, slug string, n int) idediff.PullRef {
		return idediff.PullRef{Provider: vctrlcmd.ProviderGitLab, Host: host, Slug: slug, Number: n}
	}
	tests := []struct {
		arg    string
		want   idediff.PullRef
		wantOK bool
	}{
		{arg: "https://gitlab.com/g/p/-/merge_requests/7", want: ref("gitlab.com", "g/p", 7), wantOK: true},
		{arg: "https://gitlab.com/g/sub/p/-/merge_requests/7/diffs", want: ref("gitlab.com", "g/sub/p", 7), wantOK: true},
		{arg: "https://gitlab.com/g/p/-/merge_requests/7/diffs?commit_id=x#note_1", want: ref("gitlab.com", "g/p", 7), wantOK: true},
		{arg: "https://git.acme.com/a/b/c/d/-/merge_requests/70", want: ref("git.acme.com", "a/b/c/d", 70), wantOK: true},
		{arg: "http://gitlab.local/g/p/-/merge_requests/1", want: ref("gitlab.local", "g/p", 1), wantOK: true},
		{arg: "https://gitlab.com/p/-/merge_requests/7"},
		{arg: "https://gitlab.com/g/p/-/merge_requests/0"},
		{arg: "https://gitlab.com/g/p/-/merge_requests/x"},
		{arg: "https://gitlab.com/g/p/-/merge_requests"},
		{arg: "https://gitlab.com/g/p/-/issues/7"},
		{arg: "https://gitlab.com/g/p/merge_requests/7"},
		{arg: "https://gitlab.com/g/p/-/compare/a...b"},
		{arg: "https://github.com/acme/widget/pull/12"},
		{arg: "!7"},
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
	gitlabMR7      = "glab api --hostname gitlab.com projects/g%2Fp/merge_requests/7"
	gitlabTarget   = "glab api --hostname gitlab.com projects/1"
	gitlabSource   = "glab api --hostname gitlab.com projects/2"
	gitlabMerges   = "glab api --hostname gitlab.com projects/g%2Fp/repository/commits/"
	gitlabMR       = "glab api --hostname gitlab.com projects/g%2Fp/merge_requests/12"
	gitlabDiffs    = "glab api --hostname gitlab.com --paginate projects/g%2Fp/merge_requests/12/diffs?per_page=100"
	gitlabDrafts   = "glab api --hostname gitlab.com -X POST projects/g%2Fp/merge_requests/12/draft_notes"
	gitlabDelete   = "glab api --hostname gitlab.com -X DELETE projects/g%2Fp/merge_requests/12/draft_notes/"
	aPatch         = "@@ -10,4 +10,4 @@\n ctx\n-old\n+new\n ctx2\n ctx3"
	newPatch       = "@@ -0,0 +1,2 @@\n+a\n+b"
	targetProjJSON = `{"path_with_namespace":"g/p","http_url_to_repo":"https://gitlab.com/g/p.git","ssh_url_to_repo":"git@gitlab.com:g/p.git"}`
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

func mr7JSON(fields string) string {
	return `{"iid":7,"web_url":"https://gitlab.com/g/p/-/merge_requests/7","title":"Fix argv quoting",` +
		`"sha":"` + headSHA + `","target_branch":"main","source_project_id":1,"target_project_id":1,` +
		`"author":{"username":"mallory"},"references":{"full":"g/p!7"},` +
		`"diff_refs":{"base_sha":"` + baseSHA + `","head_sha":"` + headSHA + `","start_sha":"` + tipSHA + `"}` + fields + `}`
}

func TestResolve(t *testing.T) {
	open := idediff.Pull{
		PullRef: idediff.PullRef{Provider: vctrlcmd.ProviderGitLab, Host: "gitlab.com", Slug: "g/p", Number: 7},
		URL:     mustURL(t, "https://gitlab.com/g/p/-/merge_requests/7"), Title: "Fix argv quoting", Author: "mallory",
		Head: headSHA, Base: tipSHA, BaseRef: "main", MergeBase: baseSHA,
		CloneURLs: []string{"https://gitlab.com/g/p.git", "git@gitlab.com:g/p.git"},
	}
	with := func(f func(*idediff.Pull)) idediff.Pull {
		p := open
		f(&p)
		return p
	}
	target := hostclitest.Answer{Line: gitlabTarget, Out: targetProjJSON}
	tests := []struct {
		name       string
		script     []hostclitest.Answer
		want       idediff.Pull
		wantReason string
		wantErr    string
	}{
		{name: "open", script: []hostclitest.Answer{{Line: gitlabMR7, Out: mr7JSON(`,"state":"opened"`)}, target}, want: open},
		{
			name:   "merged",
			script: []hostclitest.Answer{{Line: gitlabMR7, Out: mr7JSON(`,"state":"merged"`)}, target},
			want:   with(func(p *idediff.Pull) { p.State = idediff.PullMerged }),
		},
		{
			name:   "closed",
			script: []hostclitest.Answer{{Line: gitlabMR7, Out: mr7JSON(`,"state":"closed"`)}, target},
			want:   with(func(p *idediff.Pull) { p.State = idediff.PullClosed }),
		},
		{
			name:   "draft",
			script: []hostclitest.Answer{{Line: gitlabMR7, Out: mr7JSON(`,"state":"opened","draft":true`)}, target},
			want:   with(func(p *idediff.Pull) { p.State = idediff.PullDraft }),
		},
		{
			name: "from a fork",
			script: []hostclitest.Answer{
				{Line: gitlabMR7, Out: strings.Replace(mr7JSON(`,"state":"opened"`), `"source_project_id":1`, `"source_project_id":2`, 1)},
				target,
				{Line: gitlabSource, Out: `{"path_with_namespace":"mallory/p"}`},
			},
			want: with(func(p *idediff.Pull) { p.Fork = "mallory/p" }),
		},
		{
			name: "from a deleted fork",
			script: []hostclitest.Answer{
				{Line: gitlabMR7, Out: strings.Replace(mr7JSON(`,"state":"opened"`), `"source_project_id":1`, `"source_project_id":2`, 1)},
				target,
				{Line: gitlabSource, Exit: 1, Out: `{"message":"404 Project Not Found"}`},
			},
			want: with(func(p *idediff.Pull) { p.Fork = "(deleted)" }),
		},
		{
			name: "moved",
			script: []hostclitest.Answer{
				{Line: gitlabMR7, Out: strings.Replace(mr7JSON(`,"state":"opened"`), `"full":"g/p!7"`, `"full":"g2/p!7"`, 1)},
				{Line: gitlabTarget, Out: `{"path_with_namespace":"g2/p","http_url_to_repo":"https://gitlab.com/g2/p.git"}`},
			},
			want: with(func(p *idediff.Pull) {
				p.Slug, p.CloneURLs = "g2/p", []string{"https://gitlab.com/g2/p.git"}
			}),
		},
		{
			name:       "not found",
			script:     []hostclitest.Answer{{Line: gitlabMR7, Exit: 1, Out: `{"message":"404 Not found"}`}},
			wantReason: "There's no merge request !7 in g/p on GitLab, or you can't see it.",
		},
		{
			name:       "no access",
			script:     []hostclitest.Answer{{Line: gitlabMR7, Exit: 1, Out: `{"message":"403 Forbidden"}`}},
			wantReason: "GitLab doesn't let you see g/p: 403 Forbidden.",
		},
		{
			name:       "no GitLab CLI",
			script:     []hostclitest.Answer{{Line: "glab", Missing: true}},
			wantReason: "Install the GitLab CLI to review merge requests.",
		},
		{
			name:       "signed out",
			script:     []hostclitest.Answer{{Line: "glab", Exit: 1, Stderr: "glab: 401 Unauthorized (HTTP 401)"}},
			wantReason: "Run glab auth login to review merge requests.",
		},
		{
			name:    "an error of GitLab",
			script:  []hostclitest.Answer{{Line: "glab", Exit: 1, Out: `{"message":"500 Internal Server Error"}`}},
			wantErr: "GitLab: 500 Internal Server Error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := hostclitest.New(t, tt.script...)
			got, err := New(run.Run).Resolve(context.Background(), idediff.PullRef{
				Provider: vctrlcmd.ProviderGitLab, Host: "gitlab.com", Slug: "g/p", Number: 7,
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

var gitlabRemote = vctrlcmd.Remote{Provider: vctrlcmd.ProviderGitLab, Host: "gitlab.com", Owner: "g", Repo: "p"}

func gitlabMergesJSON(state string) string {
	return `[{"iid":12,"web_url":"https://gitlab.com/g/p/-/merge_requests/12","title":"Add reviews","state":"` +
		state + `","sha":"` + headSHA + `","target_branch":"main"}]`
}

func gitlabMRJSON(head, base string) string {
	return `{"iid":12,"web_url":"https://gitlab.com/g/p/-/merge_requests/12","title":"Add reviews","state":"opened",` +
		`"sha":"` + head + `","target_branch":"main","author":{"username":"g"},"references":{"full":"g/p!12"},` +
		`"diff_refs":{"base_sha":"` + base + `","head_sha":"` + head + `","start_sha":"` + tipSHA + `"}}`
}

func gitlabDiffPages() string {
	return `[{"old_path":"a.go","new_path":"a.go","diff":` + jsonString(aPatch) + `}]` +
		`[{"old_path":"new.go","new_path":"new.go","new_file":true,"diff":` + jsonString(newPatch) + `},` +
		`{"old_path":"gone.go","new_path":"gone.go","deleted_file":true,"diff":"@@ -1 +0,0 @@\n-x"},` +
		`{"old_path":"huge.go","new_path":"huge.go","too_large":true,"diff":""}]`
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func newRevs() *hostclitest.Revs {
	return &hostclitest.Revs{
		Ref: "feature", Head: headSHA, Remote: "git@gitlab.com:g/p.git",
		Bases: map[string]string{tipSHA + " " + headSHA: baseSHA},
	}
}

// mr12 is !12 of g/p, whose diff shows lines 10 to 13 of a.go.
func mr12(t *testing.T) idediff.Pull {
	return idediff.Pull{
		PullRef: idediff.PullRef{Provider: vctrlcmd.ProviderGitLab, Host: "gitlab.com", Slug: "g/p", Number: 12},
		URL:     mustURL(t, "https://gitlab.com/g/p/-/merge_requests/12"), Title: "Add reviews", Author: "g",
		Head: headSHA, Base: tipSHA, BaseRef: "main", MergeBase: baseSHA,
		CloneURLs: []string{"https://gitlab.com/g/p.git"},
	}
}

func TestFindPull(t *testing.T) {
	feature := vctrl.Range{Base: baseSHA, Head: headSHA, BaseName: "main", HeadName: "feature"}
	found := []hostclitest.Answer{
		{Line: gitlabMerges, Out: gitlabMergesJSON("opened")},
		{Line: gitlabMR, Out: gitlabMRJSON(headSHA, baseSHA)},
	}
	tests := []struct {
		name       string
		script     []hostclitest.Answer
		wantReason string
		wantErr    string
	}{
		{name: "an open merge request at the head", script: found},
		{
			name:       "no merge request",
			script:     []hostclitest.Answer{{Line: gitlabMerges, Out: gitlabMergesJSON("merged")}},
			wantReason: "There's no merge request for feature on GitLab.",
		},
		{
			name: "a merge request at another commit",
			script: []hostclitest.Answer{{Line: gitlabMerges, Out: gitlabMergesJSON("opened")},
				{Line: gitlabMR, Out: gitlabMRJSON(strings.Repeat("d", 40), baseSHA)}},
			wantReason: "!12 is at another commit than this review: push or pull feature to post it.",
		},
		{
			name: "a review of another base",
			script: []hostclitest.Answer{{Line: gitlabMerges, Out: gitlabMergesJSON("opened")},
				{Line: gitlabMR, Out: gitlabMRJSON(headSHA, strings.Repeat("e", 40))}},
			wantReason: "This review starts at another commit than !12, which merges into main: review main...feature to post it.",
		},
		{
			name:       "a commit GitLab doesn't have",
			script:     []hostclitest.Answer{{Line: gitlabMerges, Exit: 1, Out: `{"message":"404 Commit Not Found"}`}},
			wantReason: "Push feature to GitLab to post this review.",
		},
		{
			name:       "no GitLab CLI",
			script:     []hostclitest.Answer{{Line: "glab", Missing: true}},
			wantReason: "Install the GitLab CLI to post reviews.",
		},
		{
			name:       "signed out of GitLab",
			script:     []hostclitest.Answer{{Line: "glab", Exit: 1, Stderr: "glab: 401 Unauthorized (HTTP 401)"}},
			wantReason: "Run glab auth login to post reviews.",
		},
		{
			name:    "an error of GitLab",
			script:  []hostclitest.Answer{{Line: "glab", Exit: 1, Out: `{"message":"404 Project Not Found"}`}},
			wantErr: "GitLab: 404 Project Not Found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := hostclitest.New(t, tt.script...)
			repo := idediff.Repo{Revs: newRevs(), RemoteName: "origin", Remote: gitlabRemote}
			got, err := New(run.Run).FindPull(context.Background(), repo, feature)
			switch {
			case tt.wantReason != "":
				assert.Equal(t, tt.wantReason, reasonOf(t, err))
				return
			case tt.wantErr != "":
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, mr12(t), got)
			assert.Equal(t, []string{gitlabMerges + headSHA + "/merge_requests", gitlabMR}, run.Lines())
		})
	}
}

func lineComment(path string, start, end diffview.Position, body string) diffview.Comment {
	return diffview.Comment{Anchor: diffview.Anchor{Path: path, Start: start, End: end}, Body: body}
}

func newLine(n int) diffview.Position { return diffview.Position{Side: diffview.SideNew, Line: n} }

func oldLine(n int) diffview.Position { return diffview.Position{Side: diffview.SideOld, Line: n} }

func lineCode(path string, old, cur int) string {
	sum := sha1.Sum([]byte(path)) //nolint:gosec // see the import.
	return hex.EncodeToString(sum[:]) + "_" + strconv.Itoa(old) + "_" + strconv.Itoa(cur)
}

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
	context2 := lineComment("a.go", oldLine(9), oldLine(9), "Context.")
	span := lineComment("a.go", oldLine(10), newLine(10), "Swap these.")
	added := lineComment("new.go", newLine(0), newLine(1), "Nice.")
	file := diffview.Comment{Anchor: diffview.Anchor{Path: "a.go", File: true}, Body: "Split it."}
	huge := lineComment("huge.go", newLine(1), newLine(1), "Too big to show.")
	rev := diffview.Review{Summary: "Close.", Comments: []diffview.Comment{inline, context2, span, added, file, huge}}

	run := hostclitest.New(t,
		hostclitest.Answer{Line: gitlabDiffs, Out: gitlabDiffPages()},
		hostclitest.Answer{Line: gitlabDrafts + "/bulk_publish", Out: ``},
		hostclitest.Answer{Line: gitlabDrafts, Out: `{"id":7}`},
	)
	s := New(run.Run).Sink(mr12(t), &fakeFallback{})
	assert.Equal(t, idediff.Copy{
		Title: "Post your review to GitLab?",
		Detail: "They're posted as one review on g/p!12, «Add reviews», " +
			"visible to everyone with access to the merge request.",
		Submit: "Post review", Discard: "Discard review", Button: "Post to GitLab",
	}, s.Copy(context.Background()))
	res, err := s.Submit(context.Background(), rev)
	require.NoError(t, err)
	assert.Equal(t, idediff.Result{Message: "Review posted on !12.", URL: mustURL(t, "https://gitlab.com/g/p/-/merge_requests/12")}, res)

	pos := func(oldPath, newPath string, old, cur int, lr *gitlabLineRange) *gitlabPosition {
		return &gitlabPosition{PositionType: "text", BaseSHA: baseSHA, StartSHA: tipSHA, HeadSHA: headSHA,
			OldPath: oldPath, NewPath: newPath, OldLine: old, NewLine: cur, LineRange: lr}
	}
	want := []gitlabNote{
		{Note: "Why new?", Position: pos("a.go", "a.go", 0, 11, nil)},
		{Note: "Context.", Position: pos("a.go", "a.go", 10, 10, nil)},
		{Note: "Swap these.", Position: pos("a.go", "a.go", 0, 11, &gitlabLineRange{
			Start: gitlabRangeLine{LineCode: lineCode("a.go", 11, 11), Type: "old", OldLine: 11},
			End:   gitlabRangeLine{LineCode: lineCode("a.go", 12, 11), Type: "new", NewLine: 11},
		})},
		{Note: "Nice.", Position: pos("new.go", "new.go", 0, 2, &gitlabLineRange{
			Start: gitlabRangeLine{LineCode: lineCode("new.go", 0, 1), Type: "new", NewLine: 1},
			End:   gitlabRangeLine{LineCode: lineCode("new.go", 0, 2), Type: "new", NewLine: 2},
		})},
		{Note: strings.TrimSpace(diffview.Review{Summary: "Close.", Comments: []diffview.Comment{file, huge}}.Markdown(""))},
	}
	calls := run.Calls()[1:]
	require.Len(t, calls, len(want)+1)
	for i, w := range want {
		assert.Equal(t, gitlabDrafts+" --input - -H Content-Type: application/json", calls[i].Line)
		var got gitlabNote
		require.NoError(t, json.Unmarshal([]byte(calls[i].Stdin), &got))
		assert.Equal(t, w, got, "note %d", i)
	}
	assert.Equal(t, gitlabDrafts+"/bulk_publish", calls[len(want)].Line)
}

func TestSinkPostDiscardsTheDraftsWhenOneFails(t *testing.T) {
	n := 0
	run := hostclitest.New(t,
		hostclitest.Answer{Line: gitlabDiffs, Out: gitlabDiffPages()},
		hostclitest.Answer{Line: gitlabDelete},
	)
	fails := func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
		line := name + " " + strings.Join(args, " ")
		if strings.HasPrefix(line, gitlabDrafts) {
			n++
			if n == 3 {
				return nil, &hostcli.ToolError{Name: "glab", Stdout: `{"message":"400 Bad request - Note {:line_code=>[\"can't be blank\"]}"}`}
			}
			return []byte(`{"id":` + strconv.Itoa(n) + `}`), nil
		}
		return run.Run(ctx, name, args, stdin)
	}
	rev := diffview.Review{Summary: "Close.", Comments: []diffview.Comment{
		lineComment("a.go", newLine(10), newLine(10), "one"),
		lineComment("a.go", newLine(11), newLine(11), "two"),
	}}
	s := New(fails).Sink(mr12(t), &fakeFallback{})
	s.Copy(context.Background())
	_, err := s.Submit(context.Background(), rev)
	require.EqualError(t, err, `GitLab: 400 Bad request - Note {:line_code=>["can't be blank"]}`)
	assert.Equal(t, []string{gitlabDiffs, gitlabDelete + "1", gitlabDelete + "2"}, run.Lines())
}

func TestSinkCheck(t *testing.T) {
	run := hostclitest.New(t, hostclitest.Answer{Line: gitlabDiffs, Out: gitlabDiffPages()})
	s := New(run.Run).Sink(mr12(t), &fakeFallback{})
	far := diffview.Anchor{Path: "a.go", Start: newLine(50), End: newLine(50)}
	require.NoError(t, s.(idediff.Checker).Check(far), "nothing is refused before the diffs are read")
	s.Copy(context.Background())
	assert.EqualError(t, s.(idediff.Checker).Check(far), "GitLab takes comments only on lines within 3 lines of a change")
	assert.NoError(t, s.(idediff.Checker).Check(diffview.Anchor{Path: "a.go", Start: newLine(10), End: newLine(10)}))
	assert.NoError(t, s.(idediff.Checker).Check(diffview.Anchor{Path: "huge.go", Start: newLine(1), End: newLine(1)}))
	assert.NoError(t, s.(idediff.Checker).Check(diffview.Anchor{Path: "a.go", File: true}))
}

func TestSinkFallsBackWithoutTheDiffs(t *testing.T) {
	run := hostclitest.New(t, hostclitest.Answer{Line: gitlabDiffs, Missing: true})
	fallback := &fakeFallback{}
	s := New(run.Run).Sink(mr12(t), fallback)
	cp := s.Copy(context.Background())
	assert.True(t, cp.Fallback)
	assert.Equal(t, "Install the GitLab CLI to post reviews. Copy the review as Markdown instead?", cp.Detail)
	_, err := s.Submit(context.Background(), diffview.Review{Summary: "ok"})
	require.NoError(t, err)
	assert.Equal(t, []diffview.Review{{Summary: "ok"}}, fallback.submitted)
}

func TestViewer(t *testing.T) {
	run := hostclitest.New(t, hostclitest.Answer{Line: "glab api --hostname gitlab.com user", Out: `{"username":"ernestrc"}`})
	got, err := New(run.Run).Viewer(context.Background(), "gitlab.com")
	require.NoError(t, err)
	assert.Equal(t, "ernestrc", got)
}

func TestClone(t *testing.T) {
	tests := []struct {
		name     string
		host     string
		wantLine string
	}{
		{name: "gitlab.com", host: "gitlab.com", wantLine: "glab repo clone g/p /src/g/p -- --filter=blob:none --no-checkout"},
		{name: "self-hosted", host: "git.acme.com", wantLine: "glab repo clone https://git.acme.com/g/p /src/g/p -- --filter=blob:none --no-checkout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := hostclitest.New(t, hostclitest.Answer{Line: "glab repo clone"})
			pull := mr12(t)
			pull.Host = tt.host
			require.NoError(t, New(run.Run).Clone(context.Background(), pull, "/src/g/p"))
			assert.Equal(t, []string{tt.wantLine}, run.Lines())
		})
	}
	run := hostclitest.New(t, hostclitest.Answer{Line: "glab repo clone", Exit: 128,
		Stderr: "fatal: could not read Username for 'https://gitlab.com': terminal prompts disabled"})
	assert.Equal(t, "Run glab auth login to fetch g/p.", reasonOf(t, New(run.Run).Clone(context.Background(), mr12(t), "/x")))
}

func TestHeadRef(t *testing.T) {
	assert.Equal(t, "refs/merge-requests/7/head", New(nil).HeadRef(idediff.PullRef{Number: 7}))
}
