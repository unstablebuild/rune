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

package agentools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

type fakeReviewService struct {
	mu     sync.Mutex
	cur    diffapi.Review
	open   bool
	refuse error
	added  [][]diffapi.Comment
	h      diffapi.EventHandler
}

func (f *fakeReviewService) Current(context.Context) (diffapi.Review, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur, f.open, nil
}

func (f *fakeReviewService) Subscribe(_ context.Context, h diffapi.EventHandler) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.h = h
	return nil
}

func (f *fakeReviewService) AddComments(
	_ context.Context, root workspaceapi.URI, head string, cs []diffapi.Comment,
) ([]error, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.open || root.String() != f.cur.Root.String() || head != f.cur.Head {
		return nil, diffapi.ErrNoReview
	}
	errs := make([]error, len(cs))
	for i := range errs {
		errs[i] = f.refuse
	}
	if f.refuse == nil {
		f.added = append(f.added, cs)
	}
	return errs, nil
}

// openReview opens r as the user would, telling the subscriber.
func (f *fakeReviewService) openReview(r diffapi.Review) {
	f.mu.Lock()
	f.cur, f.open = r, true
	h := f.h
	f.mu.Unlock()
	if h != nil {
		h.Handle(context.Background(), diffapi.Event{Type: diffapi.EventOpen, Review: r})
	}
}

// awaitAdded waits for AddComments to have added n batches of comments,
// and returns them.
func (f *fakeReviewService) awaitAdded(t *testing.T, n int) [][]diffapi.Comment {
	t.Helper()
	require.Eventually(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.added) >= n
	}, 5*time.Second, time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.added)
}

type fakeReviewRepo struct {
	root    workspaceapi.URI
	commits map[string]string
	// files maps rev+":"+path to its text; rev is empty for the
	// working tree.
	files map[string]string
}

func (f *fakeReviewRepo) Root(context.Context) (workspaceapi.URI, error) { return f.root, nil }

func (f *fakeReviewRepo) Commit(_ context.Context, rev string) (string, error) {
	if c, ok := f.commits[rev]; ok {
		return c, nil
	}
	return "", fmt.Errorf("unknown revision %s", rev)
}

func (f *fakeReviewRepo) Read(_ context.Context, _ workspaceapi.URI, rev, p string) (string, error) {
	if text, ok := f.files[rev+":"+p]; ok {
		return text, nil
	}
	return "", os.ErrNotExist
}

func newReviewRepo() *fakeReviewRepo {
	return &fakeReviewRepo{
		root:    dirURI("/repo"),
		commits: map[string]string{"HEAD": "c1", "main": "c1", "topic": "c2"},
		files: map[string]string{
			":a.go":   "one\ntwo\n  three\nfour\n",
			"c1:a.go": "one\nold two\n",
			"c2:a.go": "two\n",
		},
	}
}

func workingTreeReview() diffapi.Review {
	return diffapi.Review{Title: "Changes", Root: dirURI("/repo"), Base: "c1"}
}

func TestReviewComment(t *testing.T) {
	tests := []struct {
		name   string
		review *diffapi.Review
		refuse error
		args   string
		want   string
		err    bool
		added  []diffapi.Comment
	}{
		{
			name:   "posted to the open review",
			review: new(workingTreeReview()),
			args:   `{"path":"a.go","line":2,"code":"two","body":"Rename it."}`,
			want:   "Added to Changes: a.go, line 2.",
			added: []diffapi.Comment{{
				Path: "a.go", Author: "Agent", Body: "Rename it.",
				Start: diffapi.Position{Side: diffapi.SideNew, Line: 1},
				End:   diffapi.Position{Side: diffapi.SideNew, Line: 1},
			}},
		},
		{
			name:   "code matches but for the spaces around it",
			review: new(workingTreeReview()),
			args:   `{"path":"a.go","line":3,"end_line":4,"code":"three ","body":"Indent."}`,
			want:   "Added to Changes: a.go, lines 3–4.",
			added: []diffapi.Comment{{
				Path: "a.go", Author: "Agent", Body: "Indent.",
				Start: diffapi.Position{Side: diffapi.SideNew, Line: 2},
				End:   diffapi.Position{Side: diffapi.SideNew, Line: 3},
			}},
		},
		{
			name:   "code off by some lines moves the comment",
			review: new(workingTreeReview()),
			args:   `{"path":"a.go","line":1,"end_line":2,"code":"three","body":"Indent."}`,
			want: `Added to Changes: a.go, lines 3–4. Line 1 does not read "three", ` +
				`so the comment is on line 3, which does.`,
			added: []diffapi.Comment{{
				Path: "a.go", Author: "Agent", Body: "Indent.",
				Start: diffapi.Position{Side: diffapi.SideNew, Line: 2},
				End:   diffapi.Position{Side: diffapi.SideNew, Line: 3},
			}},
		},
		{
			name:   "no line reads code",
			review: new(workingTreeReview()),
			args:   `{"path":"a.go","line":2,"code":"five","body":"Hm."}`,
			want:   `error: line 2 of a.go reads "two", not "five", and no line does`,
			err:    true,
		},
		{
			name:   "line past the end",
			review: new(workingTreeReview()),
			args:   `{"path":"a.go","line":9,"code":"five","body":"Hm."}`,
			want:   `error: a.go has 4 lines, and none reads "five"`,
			err:    true,
		},
		{
			name:   "old side reads the base",
			review: new(workingTreeReview()),
			args:   `{"path":"a.go","side":"old","line":2,"code":"old two","body":"Why remove it?"}`,
			want:   "Added to Changes: a.go, line 2.",
			added: []diffapi.Comment{{
				Path: "a.go", Author: "Agent", Body: "Why remove it?",
				Start: diffapi.Position{Side: diffapi.SideOld, Line: 1},
				End:   diffapi.Position{Side: diffapi.SideOld, Line: 1},
			}},
		},
		{
			name:   "whole file",
			review: new(workingTreeReview()),
			args:   `{"path":"a.go","body":"Split this file."}`,
			want:   "Added to Changes: a.go, file.",
			added:  []diffapi.Comment{{Path: "a.go", Author: "Agent", File: true, Body: "Split this file."}},
		},
		{
			name:   "base and head naming the open review",
			review: &diffapi.Review{Title: "Topic", Root: dirURI("/repo"), Base: "c1", Head: "c2"},
			args:   `{"path":"a.go","line":1,"code":"two","body":"Hm.","base":"main","head":"topic"}`,
			want:   "Added to Topic: a.go, line 1.",
			added: []diffapi.Comment{{
				Path: "a.go", Author: "Agent", Body: "Hm.",
				Start: diffapi.Position{Side: diffapi.SideNew, Line: 0},
				End:   diffapi.Position{Side: diffapi.SideNew, Line: 0},
			}},
		},
		{
			name:   "head naming another review holds the comment",
			review: new(workingTreeReview()),
			args:   `{"path":"a.go","line":1,"code":"two","body":"Hm.","base":"main","head":"topic"}`,
			want:   "No review of main...topic is open; 1 comment held until the user opens it.",
		},
		{
			name: "no review open holds the comment",
			args: `{"path":"a.go","line":2,"code":"two","body":"Hm."}`,
			want: "No review of HEAD...working tree is open; 1 comment held until the user opens it.",
		},
		{
			name:   "refused by the review",
			review: new(workingTreeReview()),
			refuse: errors.New("GitHub takes only lines in the diff"),
			args:   `{"path":"a.go","line":2,"code":"two","body":"Hm."}`,
			want:   "error: the review refused the comment: GitHub takes only lines in the diff",
			err:    true,
		},
		{
			name: "line without code",
			args: `{"path":"a.go","line":2,"body":"Hm."}`,
			want: "error: code is required with line: pass the exact text of the line",
			err:  true,
		},
		{
			name: "blank body",
			args: `{"path":"a.go","body":" "}`,
			want: "error: body is required",
			err:  true,
		},
		{
			name: "path outside the repository",
			args: `{"path":"../b.go","body":"Hm."}`,
			want: `error: path "../b.go" must be relative to the root of the repository`,
			err:  true,
		},
		{
			name: "unknown side",
			args: `{"path":"a.go","side":"left","body":"Hm."}`,
			want: `error: side "left" must be new or old`,
			err:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeReviewService{refuse: tt.refuse}
			if tt.review != nil {
				svc.cur, svc.open = *tt.review, true
			}
			tool := NewReviewComment(t.Context(), svc, newReviewRepo())

			res := tool.Execute(t.Context(), tt.args)

			assert.Equal(t, tt.want, res.Content)
			assert.Equal(t, tt.err, res.IsError)
			var added []diffapi.Comment
			for _, cs := range svc.added {
				added = append(added, cs...)
			}
			assert.Equal(t, tt.added, added)
		})
	}
}

func TestReviewCommentHeldUntilTheReviewOpens(t *testing.T) {
	svc := &fakeReviewService{}
	repo := newReviewRepo()
	tool := NewReviewComment(t.Context(), svc, repo)

	for _, args := range []string{
		`{"path":"a.go","line":2,"code":"two","body":"Rename it."}`,
		`{"path":"a.go","body":"Split this file."}`,
		`{"path":"a.go","line":1,"code":"two","body":"Elsewhere.","head":"topic"}`,
	} {
		require.False(t, tool.Execute(t.Context(), args).IsError)
	}
	// The file changes before the user opens the review, so the comment
	// is located again.
	repo.files[":a.go"] = "zero\none\ntwo\n"

	svc.openReview(workingTreeReview())

	added := svc.awaitAdded(t, 1)
	require.Len(t, added, 1)
	assert.Equal(t, []diffapi.Comment{
		{
			Path: "a.go", Author: "Agent", Body: "Rename it.",
			Start: diffapi.Position{Side: diffapi.SideNew, Line: 2},
			End:   diffapi.Position{Side: diffapi.SideNew, Line: 2},
		},
		{Path: "a.go", Author: "Agent", File: true, Body: "Split this file."},
	}, added[0])

	// The comments are added once: opening the review again adds none,
	// so the next batch is the other review's.
	svc.openReview(workingTreeReview())
	svc.openReview(diffapi.Review{Title: "Topic", Root: dirURI("/repo"), Base: "c1", Head: "c2"})
	added = svc.awaitAdded(t, 2)
	require.Len(t, added, 2)
	require.Len(t, added[1], 1)
	assert.Equal(t, "Elsewhere.", added[1][0].Body)
}

func TestReviewCommentHeldFallsBackToWhereItWas(t *testing.T) {
	svc := &fakeReviewService{}
	repo := newReviewRepo()
	tool := NewReviewComment(t.Context(), svc, repo)
	require.False(t, tool.Execute(t.Context(), `{"path":"a.go","line":2,"code":"two","body":"Hm."}`).IsError)
	repo.files[":a.go"] = "gone\n"

	svc.openReview(workingTreeReview())

	added := svc.awaitAdded(t, 1)
	assert.Equal(t, diffapi.Position{Side: diffapi.SideNew, Line: 1}, added[0][0].Start)
}

func TestGitReviewRepo(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.go"), []byte("tree\n"), 0o600))
	tests := []struct {
		name     string
		read     func(ReviewRepo) (string, error)
		stdout   string
		want     string
		wantArgs []string
		wantDir  string
	}{
		{
			name:     "root",
			read:     func(r ReviewRepo) (string, error) { u, err := r.Root(t.Context()); return u.Path(), err },
			stdout:   dir + "\n",
			want:     dir,
			wantArgs: []string{"rev-parse", "--show-toplevel"},
			wantDir:  "/cwd",
		},
		{
			name:     "commit",
			read:     func(r ReviewRepo) (string, error) { return r.Commit(t.Context(), "main") },
			stdout:   "c1\n",
			want:     "c1",
			wantArgs: []string{"rev-parse", "--verify", "--end-of-options", "main^{commit}"},
			wantDir:  "/cwd",
		},
		{
			name:     "a revision",
			read:     func(r ReviewRepo) (string, error) { return r.Read(t.Context(), dirURI(dir), "c1", "a.go") },
			stdout:   "old\n",
			want:     "old\n",
			wantArgs: []string{"show", "c1:a.go"},
			wantDir:  dir,
		},
		{
			name: "the working tree",
			read: func(r ReviewRepo) (string, error) { return r.Read(t.Context(), dirURI(dir), "", "a.go") },
			want: "tree\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got workspaceapi.Cmd
			exec := &recordingExec{startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
				got = cmd
				_, _ = io.WriteString(cmd.Stdout, tt.stdout)
				cmd.Watcher.WatchProcess() <- nil
				return 1, nil
			}}
			repo := NewGitReviewRepo(exec, localFS{}, dirURI("/cwd"))

			out, err := tt.read(repo)

			require.NoError(t, err)
			assert.Equal(t, tt.want, out)
			assert.Equal(t, tt.wantArgs, got.Args)
			assert.Equal(t, tt.wantDir, got.Dir)
		})
	}
}
