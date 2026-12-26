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

package extension

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
)

// fakeDiff is a diffview with one review open, or none.
type fakeDiff struct {
	// Service is nil: the tests register no sink or action.
	diffapi.Service
	mu    sync.Mutex
	cur   diffapi.Review
	open  bool
	added []diffapi.Comment
}

func (f *fakeDiff) Current(context.Context) (diffapi.Review, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur, f.open, nil
}

func (f *fakeDiff) Subscribe(context.Context, diffapi.EventHandler) error { return nil }

func (f *fakeDiff) AddComments(
	_ context.Context, root workspaceapi.URI, head string, cs []diffapi.Comment,
) ([]error, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.open || root.Path() != f.cur.Root.Path() || head != f.cur.Head {
		return nil, diffapi.ErrNoReview
	}
	f.added = append(f.added, cs...)
	return make([]error, len(cs)), nil
}

func (f *fakeDiff) comments() []diffapi.Comment {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.added)
}

// userText returns the text of the user messages of req.
func userText(req llmtest.Request) string {
	var b strings.Builder
	for _, m := range req.Request.Messages {
		if m.Role == llmapi.RoleUser {
			b.WriteString(m.Content)
		}
	}
	return b.String()
}

func TestReviewPrompt(t *testing.T) {
	repo, work := dirURI("/repo"), dirURI("/work")
	const ask = "Post each finding with add_review_comment on the lines it is about. " +
		"Don't edit any file. When you are done, reply with a short summary of the review."
	tests := []struct {
		name   string
		review diffapi.Review
		cwd    workspaceapi.URI
		want   string
	}{
		{
			name:   "the working tree",
			review: diffapi.Review{Title: "main → working tree · repo", Root: repo, Base: "abc123"},
			cwd:    repo,
			want: "Review main → working tree · repo: the changes in the working tree since abc123. " +
				"`git diff abc123` shows them, and `git status` lists the new files it leaves out.\n\n" + ask,
		},
		{
			name: "commits of another repository, with comments",
			review: diffapi.Review{
				Title: "topic", Root: repo, Base: "abc123", Head: "def456", Summary: "Mostly good.",
				Comments: []diffapi.Comment{{Path: "a.go", File: true, Body: "Split it."}},
			},
			cwd: work,
			want: "Review topic: the changes from abc123 to def456. `git -C /repo diff abc123 def456` shows them.\n\n" +
				"The review so far, which you shouldn't repeat:\n\n" +
				"Mostly good.\n\n### a.go\n\nSplit it.\n\n" + ask,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, reviewPrompt(tt.review, tt.cwd))
		})
	}
}

func TestReviewNote(t *testing.T) {
	review := diffapi.Review{Title: "topic", Root: dirURI("/repo"), Base: "abc123", Head: "def456"}
	withComments := review
	withComments.Comments = []diffapi.Comment{
		{Path: "a.go", File: true, Body: "Split it."},
		{Path: "a.go", File: true, Author: agentools.ReviewAuthor, Body: "Name it."},
		{Path: "b.go", File: true, Body: "Remove it."},
	}
	tests := []struct {
		name string
		diff diffapi.Service
		want string
	}{
		{name: "no diffview"},
		{name: "no review open", diff: &fakeDiff{}},
		{
			name: "a review without comments",
			diff: &fakeDiff{open: true, cur: review},
			want: "The user has topic (abc123..def456) open in diffview, with no comments.",
		},
		{
			name: "a review with comments",
			diff: &fakeDiff{open: true, cur: withComments},
			want: "The user has topic (abc123..def456) open in diffview, with 3 comments, 1 of them yours.",
		},
		{
			name: "the working tree",
			diff: &fakeDiff{open: true, cur: diffapi.Review{Title: "changes", Root: dirURI("/repo"), Base: "abc123"}},
			want: "The user has changes (abc123..the working tree) open in diffview, with no comments.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &aiEditorHandler{reviews: tt.diff}
			assert.Equal(t, tt.want, h.reviewNote(t.Context()))
		})
	}
}

func TestReadReviewConfig(t *testing.T) {
	svc := llmtest.New([]llmapi.ModelEntry{
		{Provider: "test", Name: "test-model"}, {Provider: "test", Name: "reviewer"},
	})
	tests := []struct {
		name      string
		cfg       map[string]any
		wantAgent string
		wantModel string
		wantNote  string
	}{
		{name: "unset", cfg: map[string]any{}, wantModel: "default"},
		{name: "empty", cfg: map[string]any{"review_agent": "", "review_model": ""}, wantModel: "default"},
		{
			name: "an agent and a model", cfg: map[string]any{"review_agent": " scout ", "review_model": "reviewer"},
			wantAgent: "scout", wantModel: "test/reviewer",
		},
		{
			name: "no such model", cfg: map[string]any{"review_model": "nope"}, wantModel: "default",
			wantNote: `review_model: model "nope" is not available. Available models: test/reviewer, test/test-model; ` +
				"reviews use the default model",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noti := &capturingNotifications{}
			agent, model := readReviewConfig(t.Context(), config.MapConfig(tt.cfg), svc, "default", noti)
			assert.Equal(t, tt.wantAgent, agent)
			assert.Equal(t, tt.wantModel, model)
			var want []capturedNote
			if tt.wantNote != "" {
				want = []capturedNote{{level: browserapi.LevelWarn, msg: tt.wantNote}}
			}
			assert.Equal(t, want, noti.captured())
		})
	}
}

func TestReviewActionRun(t *testing.T) {
	review := diffapi.Review{Title: "main → working tree · repo", Root: dirURI("/repo"), Base: "abc123"}
	tests := []struct {
		name        string
		reviewAgent string
		// marker is the agent the review is asked of.
		marker  string
		wantErr string
	}{
		{name: "the default agent", marker: chatAgent},
		{name: "an agent skill", reviewAgent: "scout", marker: scoutAgent},
		{name: "an instruction skill", reviewAgent: "notes", wantErr: "review_agent: no agent skill named notes"},
		{name: "no such skill", reviewAgent: "missing", wantErr: "review_agent: no agent skill named missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newSkillChat(t, newSkillDir(t))
			c.h.reviewAgent = tt.reviewAgent
			shown := c.wm.setContentCalls
			if tt.marker != "" {
				c.llm.script(tt.marker, llmtest.Response{Chunks: []string{"One finding."}})
			}

			res, err := reviewAction{h: c.h}.Run(t.Context(), review)

			last, _ := c.h.lastChatID.Load().(*string)
			require.NotNil(t, last)
			assert.Equal(t, skillChatID, *last, "the chat focused last keeps the reviews sent to the agent")
			assert.Equal(t, shown, c.wm.setContentCalls, "the review's chat opens in no window")
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				assert.Equal(t, skillChatID, c.wm.gotName, "no chat opens")
				return
			}
			require.NoError(t, err)
			id := c.wm.gotName
			require.NotEqual(t, skillChatID, id)
			t.Cleanup(func() { _ = c.wm.gotHandler.Close() })
			assert.Equal(t, diffapi.Result{Message: "The agent is reviewing main → working tree · repo in a new chat, " +
				id + "."}, res)
			prompt := reviewPrompt(review, c.h.cwd)
			require.Eventually(t, func() bool {
				reqs := c.llm.requests(tt.marker)
				return len(reqs) == 1 && strings.Contains(userText(reqs[0]), prompt)
			}, 5*time.Second, 10*time.Millisecond)
		})
	}
}

func TestReviewActionPostsTheAgentsFindings(t *testing.T) {
	c := newSkillChat(t, newSkillDir(t))
	diff := &fakeDiff{open: true, cur: diffapi.Review{Title: "changes", Root: c.h.cwd, Base: "abc123"}}
	c.h.reviews = diff
	c.h.baseToolsMu.Lock()
	c.h.baseTools = append(c.h.baseTools,
		agentools.NewReviewComment(c.h.ctx, diff, agentools.NewGitReviewRepo(c.exec, c.h.fs, c.h.cwd)))
	c.h.baseToolsMu.Unlock()
	c.llm.script(chatAgent,
		toolCallsResponse(toolCall("comment", "add_review_comment",
			`{"path":"notes.txt","line":1,"code":"hi","body":"Say hello."}`)),
		llmtest.Response{Chunks: []string{"One finding, on notes.txt."}})

	_, err := reviewAction{h: c.h}.Run(t.Context(), diff.cur)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.wm.gotHandler.Close() })

	require.Eventually(t, func() bool { return len(c.llm.requests(chatAgent)) == 2 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []diffapi.Comment{{
		Path: "notes.txt", Author: agentools.ReviewAuthor, Body: "Say hello.",
		Start: diffapi.Position{Side: diffapi.SideNew}, End: diffapi.Position{Side: diffapi.SideNew},
	}}, diff.comments())
	reqs := c.llm.requests(chatAgent)
	assert.Contains(t, userText(reqs[0]),
		"The user has changes (abc123..the working tree) open in diffview, with no comments.")
	msgs := reqs[1].Request.Messages
	require.NotEmpty(t, msgs)
	assert.Equal(t, llmapi.RoleTool, msgs[len(msgs)-1].Role)
	assert.Equal(t, "Added to changes: notes.txt, line 1.", msgs[len(msgs)-1].Content)
}
