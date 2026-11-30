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
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/debug"
)

func TestExitPlanTool(t *testing.T) {
	t.Run("approved plan writes file and returns success", func(t *testing.T) {
		dir := t.TempDir()
		mp := &mockPrompter{responses: []agent.PromptResponse{
			{Values: []string{approveValue}},
		}}
		tool := NewExitPlan(dir, mp, nil)
		result := tool.Execute(context.Background(), `{
			"title": "Add auth middleware",
			"plan": "## Plan\n\n1. Create middleware\n2. Add tests"
		}`)

		assert.False(t, result.IsError)
		assert.True(t, result.ClearContext, "approved plan must clear context")
		assert.Contains(t, result.Content, "Plan approved")
		assert.Contains(t, result.Content, "add-auth-middleware.md")
		assert.Contains(t, result.Content, "## Plan", "plan content must be in result for context carry-over")

		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, entries, 1)

		data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
		require.NoError(t, err)
		assert.Equal(t, "## Plan\n\n1. Create middleware\n2. Add tests", string(data))
	})

	t.Run("feedback returns user feedback", func(t *testing.T) {
		dir := t.TempDir()
		mp := &mockPrompter{responses: []agent.PromptResponse{
			{Values: []string{feedbackValue}},
		}}
		tool := NewExitPlan(dir, mp, nil)
		result := tool.Execute(context.Background(), `{
			"title": "Fix bug",
			"plan": "the plan"
		}`)

		assert.False(t, result.IsError)
		assert.False(t, result.ClearContext, "feedback must not clear context")
		assert.Contains(t, result.Content, "feedback")

		// Plan file is still written even when feedback is given.
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Len(t, entries, 1)
	})

	t.Run("custom feedback value is returned", func(t *testing.T) {
		dir := t.TempDir()
		mp := &mockPrompter{responses: []agent.PromptResponse{
			{Values: []string{feedbackValue}, TextInput: "Add error handling to step 3"},
		}}
		tool := NewExitPlan(dir, mp, nil)
		result := tool.Execute(context.Background(), `{
			"title": "Fix bug",
			"plan": "the plan"
		}`)

		assert.False(t, result.IsError)
		assert.Contains(t, result.Content, "Add error handling to step 3")
	})

	t.Run("creates plans directory if missing", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "nested", "plans")
		mp := &mockPrompter{responses: []agent.PromptResponse{
			{Values: []string{approveValue}},
		}}
		tool := NewExitPlan(dir, mp, nil)
		result := tool.Execute(context.Background(), `{
			"title": "Fix bug",
			"plan": "the plan"
		}`)

		assert.False(t, result.IsError)
		_, err := os.Stat(dir)
		assert.NoError(t, err)
	})

	t.Run("prompter error returns retry instruction", func(t *testing.T) {
		mp := &mockPrompter{err: errors.New("dismissed")}
		tool := NewExitPlan(t.TempDir(), mp, nil)
		result := tool.Execute(context.Background(), `{
			"title": "Fix bug",
			"plan": "the plan"
		}`)

		assert.False(t, result.IsError, "prompt dismiss should not be an error")
		assert.Contains(t, result.Content, "dismissed the prompt")
		assert.Contains(t, result.Content, "call exit_plan_mode again")
	})

	t.Run("prompt without an editor offers no edit", func(t *testing.T) {
		mp := &mockPrompter{responses: []agent.PromptResponse{
			{Values: []string{approveValue}},
		}}
		tool := NewExitPlan(t.TempDir(), mp, nil)
		tool.Execute(context.Background(), `{
			"title": "Test",
			"plan": "content"
		}`)

		require.Len(t, mp.calls, 1)
		assert.Equal(t, "Plan", mp.calls[0].Header)
		assert.Len(t, mp.calls[0].Options, 2)
		assert.Equal(t, "Approve", mp.calls[0].Options[0].Label)
		assert.Equal(t, "Give feedback", mp.calls[0].Options[1].Label)
	})

	t.Run("missing title returns error", func(t *testing.T) {
		mp := &mockPrompter{}
		tool := NewExitPlan(t.TempDir(), mp, nil)
		result := tool.Execute(context.Background(), `{
			"title": "",
			"plan": "content"
		}`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "title and plan are required")
	})

	t.Run("missing plan returns error", func(t *testing.T) {
		mp := &mockPrompter{}
		tool := NewExitPlan(t.TempDir(), mp, nil)
		result := tool.Execute(context.Background(), `{
			"title": "something",
			"plan": ""
		}`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "title and plan are required")
	})

	t.Run("invalid JSON returns error", func(t *testing.T) {
		mp := &mockPrompter{}
		tool := NewExitPlan(t.TempDir(), mp, nil)
		result := tool.Execute(context.Background(), `bad json`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "invalid arguments")
	})

	t.Run("definition has correct name and schema", func(t *testing.T) {
		mp := &mockPrompter{}
		tool := NewExitPlan(t.TempDir(), mp, nil)
		def := tool.Definition()

		assert.Equal(t, llmapi.ToolTypeFunction, def.Type)
		assert.Equal(t, "exit_plan_mode", def.Function.Name)
		assert.NotEmpty(t, def.Function.Description)
	})

	t.Run("summary returns truncated title", func(t *testing.T) {
		mp := &mockPrompter{}
		tool := NewExitPlan(t.TempDir(), mp, nil)
		assert.Equal(t, "Fix the bug", tool.Summary(`{"title":"Fix the bug","plan":"x"}`))
		assert.Equal(t, "", tool.Summary(`bad json`))
	})
}

// askedPrompt is a prompt the tool asked, which the test answers or
// sees withdrawn.
type askedPrompt struct {
	req    agent.PromptRequest
	ctx    context.Context
	answer chan askedAnswer
}

type askedAnswer struct {
	resp agent.PromptResponse
	err  error
}

func (a askedPrompt) choose(value string, text string) {
	a.answer <- askedAnswer{resp: agent.PromptResponse{Values: []string{value}, TextInput: text}}
}

func (a askedPrompt) dismiss() {
	a.answer <- askedAnswer{err: errors.New("prompt dismissed")}
}

func (a askedPrompt) labels() []string {
	labels := make([]string, len(a.req.Options))
	for i, o := range a.req.Options {
		labels[i] = o.Label
	}
	return labels
}

func (a askedPrompt) requireWithdrawn(t *testing.T) {
	t.Helper()
	select {
	case <-a.ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("prompt %q was not withdrawn", a.req.Title)
	}
}

// chatPrompter hands the test each prompt as the chat shows it: until it
// is answered or withdrawn.
type chatPrompter struct{ asked chan askedPrompt }

func (p *chatPrompter) Prompt(ctx context.Context, req agent.PromptRequest) (agent.PromptResponse, error) {
	a := askedPrompt{req: req, ctx: ctx, answer: make(chan askedAnswer, 1)}
	select {
	case p.asked <- a:
	case <-ctx.Done():
		return agent.PromptResponse{}, ctx.Err()
	}
	select {
	case ans := <-a.answer:
		return ans.resp, ans.err
	case <-ctx.Done():
		return agent.PromptResponse{}, ctx.Err()
	}
}

func (p *chatPrompter) next(t *testing.T) askedPrompt {
	t.Helper()
	select {
	case a := <-p.asked:
		return a
	case <-time.After(5 * time.Second):
		t.Fatal("no prompt was asked")
		return askedPrompt{}
	}
}

// fakePlanEdit is a plan the tool showed in a fakePlanEditor.
type fakePlanEdit struct {
	ctx           context.Context
	path          string
	saved, closed func()
}

type fakePlanEditor struct {
	err    error
	opened chan fakePlanEdit
}

func (e *fakePlanEditor) EditPlan(ctx context.Context, path string, saved, closed func()) error {
	if e.err != nil {
		return e.err
	}
	e.opened <- fakePlanEdit{ctx: ctx, path: path, saved: saved, closed: closed}
	return nil
}

func (e *fakePlanEditor) next(t *testing.T) fakePlanEdit {
	t.Helper()
	select {
	case edit := <-e.opened:
		return edit
	case <-time.After(5 * time.Second):
		t.Fatal("the plan was not shown")
		return fakePlanEdit{}
	}
}

func requireResult(t *testing.T, results <-chan agent.ToolResult) agent.ToolResult {
	t.Helper()
	select {
	case r := <-results:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("exit_plan_mode did not return")
		return agent.ToolResult{}
	}
}

func TestExitPlanToolEdit(t *testing.T) {
	const (
		plan   = "## Plan\n\n1. Add the handler\n2. Add tests"
		edited = "## Plan\n\n1. Add the handler\n2. Add table-driven tests\n3. Update the docs\n"
	)
	reviewLabels := []string{"Approve", "Give feedback", "Edit plan"}
	editedLabels := []string{"Approve", "Send review", "Give feedback", "Edit plan"}

	// start runs exit_plan_mode with plan saved to the returned path.
	start := func(t *testing.T, editor *fakePlanEditor) (*chatPrompter, string, <-chan agent.ToolResult) {
		path := filepath.Join(t.TempDir(), "plan.md")
		p := &chatPrompter{asked: make(chan askedPrompt)}
		tool := NewExitPlan(filepath.Dir(path), p, editor)
		tool.GeneratePlanPath = func(string) string { return path }
		args, err := json.Marshal(exitPlanArgs{Title: "Edit me", Plan: plan})
		require.NoError(t, err)
		results := make(chan agent.ToolResult, 1)
		go debug.CapturePanicReport(func() {
			results <- tool.Execute(context.Background(), string(args))
		})
		return p, path, results
	}

	// edit opens the plan for editing from the review prompt and checks
	// the chat shows it unchanged.
	edit := func(t *testing.T, p *chatPrompter, editor *fakePlanEditor, path string) (fakePlanEdit, askedPrompt) {
		t.Helper()
		review := p.next(t)
		require.Equal(t, reviewLabels, review.labels())
		review.choose(editValue, "")
		e := editor.next(t)
		assert.Equal(t, path, e.path)
		editing := p.next(t)
		assert.Equal(t, plan, editing.req.Body)
		assert.Contains(t, editing.req.Title, "Editing plan.md (no changes yet)")
		assert.Equal(t, []string{"Done editing"}, editing.labels())
		return e, editing
	}

	// saveAndClose saves edited as the user would and closes the tab,
	// and returns the review prompt that follows.
	saveAndClose := func(t *testing.T, p *chatPrompter, e fakePlanEdit, editing askedPrompt, path string) askedPrompt {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(edited), 0o644))
		e.saved()
		editing.requireWithdrawn(t)
		saved := p.next(t)
		assert.Equal(t, edited, saved.req.Body, "the chat shows the plan as last saved")
		assert.Contains(t, saved.req.Title, "+2 -1 since the agent's version")
		e.closed()
		saved.requireWithdrawn(t)
		review := p.next(t)
		assert.Equal(t, editedLabels, review.labels())
		assert.Equal(t, edited, review.req.Body)
		assert.Contains(t, review.req.Title, "Edited plan ready for review (+2 -1)")
		return review
	}

	tests := []struct {
		name   string
		choice string
		text   string
		check  func(t *testing.T, r agent.ToolResult, path string)
	}{
		{
			name:   "approve takes the edited plan",
			choice: approveValue,
			check: func(t *testing.T, r agent.ToolResult, path string) {
				assert.True(t, r.ClearContext)
				require.NotNil(t, r.ApprovedPlan)
				assert.Equal(t, path, r.ApprovedPlan.Path)
				assert.Equal(t, edited, r.ApprovedPlan.Body)
				assert.Contains(t, r.Content, edited)
			},
		},
		{
			name:   "send review hands the agent the diff and the edited plan",
			choice: reviewValue,
			check: func(t *testing.T, r agent.ToolResult, path string) {
				assert.False(t, r.ClearContext)
				assert.Nil(t, r.ApprovedPlan)
				assert.Contains(t, r.Content, path)
				assert.Contains(t, r.Content, "<plan_diff>\n--- a/plan.md\n+++ b/plan.md\n"+
					"@@ -1,4 +1,5 @@\n ## Plan\n \n 1. Add the handler\n-2. Add tests\n"+
					"+2. Add table-driven tests\n+3. Update the docs\n</plan_diff>")
				assert.Contains(t, r.Content, "<edited_plan>\n## Plan\n\n1. Add the handler\n"+
					"2. Add table-driven tests\n3. Update the docs\n</edited_plan>")
				assert.Contains(t, r.Content, "call exit_plan_mode")
			},
		},
		{
			name:   "feedback carries the edits",
			choice: feedbackValue,
			text:   "Split step 2",
			check: func(t *testing.T, r agent.ToolResult, _ string) {
				assert.False(t, r.ClearContext)
				assert.Contains(t, r.Content, "User feedback: Split step 2")
				assert.Contains(t, r.Content, "+3. Update the docs")
				assert.Contains(t, r.Content, "<edited_plan>")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			editor := &fakePlanEditor{opened: make(chan fakePlanEdit, 1)}
			p, path, results := start(t, editor)
			e, editing := edit(t, p, editor, path)
			saveAndClose(t, p, e, editing, path).choose(tt.choice, tt.text)
			tt.check(t, requireResult(t, results), path)
			assert.Error(t, e.ctx.Err(), "the tool stops watching the plan's tab")
		})
	}

	t.Run("done editing reviews the plan as saved", func(t *testing.T) {
		editor := &fakePlanEditor{opened: make(chan fakePlanEdit, 1)}
		p, path, results := start(t, editor)
		e, editing := edit(t, p, editor, path)
		require.NoError(t, os.WriteFile(path, []byte(edited), 0o644))
		editing.choose(doneValue, "")
		review := p.next(t)
		assert.Equal(t, editedLabels, review.labels())
		assert.Equal(t, edited, review.req.Body)
		assert.Error(t, e.ctx.Err(), "the tool stops watching the plan's tab")
		review.choose(approveValue, "")
		assert.Equal(t, edited, requireResult(t, results).ApprovedPlan.Body)
	})

	t.Run("an edit that changes no line offers no review", func(t *testing.T) {
		editor := &fakePlanEditor{opened: make(chan fakePlanEdit, 1)}
		p, path, results := start(t, editor)
		e, editing := edit(t, p, editor, path)
		require.NoError(t, os.WriteFile(path, []byte(plan+"\n"), 0o644))
		e.closed()
		editing.requireWithdrawn(t)
		review := p.next(t)
		assert.Equal(t, reviewLabels, review.labels())
		assert.Equal(t, "Plan ready for review", review.req.Title)
		review.choose(approveValue, "")
		assert.Equal(t, plan, requireResult(t, results).ApprovedPlan.Body)
	})

	t.Run("dismissing the edit keeps the user's edits", func(t *testing.T) {
		editor := &fakePlanEditor{opened: make(chan fakePlanEdit, 1)}
		p, path, results := start(t, editor)
		e, editing := edit(t, p, editor, path)
		require.NoError(t, os.WriteFile(path, []byte(edited), 0o644))
		e.saved()
		editing.requireWithdrawn(t)
		p.next(t).dismiss()
		r := requireResult(t, results)
		assert.False(t, r.IsError)
		assert.Nil(t, r.ApprovedPlan)
		assert.Contains(t, r.Content, "dismissed the prompt")
		assert.Contains(t, r.Content, "+3. Update the docs")
		assert.Error(t, e.ctx.Err(), "the tool stops watching the plan's tab")
	})

	t.Run("a plan the editor cannot show is reviewed again", func(t *testing.T) {
		editor := &fakePlanEditor{err: errors.New("no window")}
		p, _, results := start(t, editor)
		p.next(t).choose(editValue, "")
		review := p.next(t)
		assert.Equal(t, reviewLabels, review.labels())
		assert.Contains(t, review.req.Title, "Could not open the plan in an editor: no window")
		review.choose(approveValue, "")
		assert.Equal(t, plan, requireResult(t, results).ApprovedPlan.Body)
	})
}

func TestPlanDiff(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want string
	}{
		{
			name: "same lines",
			a:    "a\nb",
			b:    "a\nb\n",
		},
		{
			name: "change keeps three lines of context",
			a:    "1\n2\n3\n4\n5\n6\n7\n8\n9",
			b:    "1\n2\n3\n4\nfive\n6\n7\n8\n9",
			want: "--- a/plan.md\n+++ b/plan.md\n@@ -2,7 +2,7 @@\n 2\n 3\n 4\n-5\n+five\n 6\n 7\n 8",
		},
		{
			name: "addition at the end",
			a:    "a\nb",
			b:    "a\nb\nc",
			want: "--- a/plan.md\n+++ b/plan.md\n@@ -1,2 +1,3 @@\n a\n b\n+c",
		},
		{
			name: "addition to an empty plan",
			a:    "",
			b:    "a",
			want: "--- a/plan.md\n+++ b/plan.md\n@@ -0,0 +1 @@\n+a",
		},
		{
			name: "close changes share a hunk",
			a:    "1\n2\n3\n4\n5\n6\n7\n8",
			b:    "one\n2\n3\n4\n5\n6\n7\neight",
			want: "--- a/plan.md\n+++ b/plan.md\n@@ -1,8 +1,8 @@\n" +
				"-1\n+one\n 2\n 3\n 4\n 5\n 6\n 7\n-8\n+eight",
		},
		{
			name: "distant changes have hunks of their own",
			a:    "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12",
			b:    "one\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\ntwelve",
			want: "--- a/plan.md\n+++ b/plan.md\n" +
				"@@ -1,4 +1,4 @@\n-1\n+one\n 2\n 3\n 4\n" +
				"@@ -9,4 +9,4 @@\n 9\n 10\n 11\n-12\n+twelve",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, planDiff("plan.md", tt.a, tt.b))
		})
	}
}

func TestSlugify(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"Add auth middleware", "add-auth-middleware"},
		{"Fix Bug #123", "fix-bug-123"},
		{"  spaces  and--dashes  ", "spaces-and-dashes"},
		{"UPPER_CASE", "upper-case"},
		{"", "plan"},
		{"a" + string(make([]byte, 100)), "a"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := slugify(tt.input)
			assert.Equal(t, tt.want, got)
		})
	}
}
