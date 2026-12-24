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
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sergi/go-diff/diffmatchpatch"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/debug"
)

// ExitPlanTool implements the exit_plan_mode tool that persists the
// plan to the given directory and prompts the user for approval.
type ExitPlanTool struct {
	plansDir string
	prompter agent.Prompter
	editor   PlanEditor

	// GeneratePlanPath, when non-nil, replaces the default path generation
	// (directory + timestamped filename). It receives the plan title and must
	// return the full file path. Intended for testing.
	GeneratePlanPath func(title string) string
}

// PlanEditor lets the user edit a plan file in an editor tab.
type PlanEditor interface {
	// EditPlan shows the plan file at path in a focused editor tab and
	// returns once it is shown. Until ctx is done, saved is called each
	// time the user saves the tab and closed once the user closes it,
	// after which neither is called again. Both may be called from any
	// goroutine and must not block.
	EditPlan(ctx context.Context, path string, saved, closed func()) error
}

type exitPlanArgs struct {
	Title string `json:"title"`
	Plan  string `json:"plan"`
}

const (
	approveValue  = "approve"
	feedbackValue = "feedback"
	editValue     = "edit"
	reviewValue   = "review"
	doneValue     = "done"
)

// planDiffContext is the number of unchanged lines a plan diff shows
// around each change.
const planDiffContext = 3

var errEditDismissed = errors.New("plan edit dismissed")

// NewExitPlan creates an exit_plan_mode tool that persists the
// plan to the given directory and prompts the user for approval. A nil
// editor leaves out the option to edit the plan.
func NewExitPlan(plansDir string, prompter agent.Prompter, editor PlanEditor) *ExitPlanTool {
	return &ExitPlanTool{plansDir: plansDir, prompter: prompter, editor: editor}
}

// Definition returns the LLM tool definition for exit_plan_mode.
func (t *ExitPlanTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "exit_plan_mode",
			Description: `Use this tool when you have finished writing your plan and are ready
for user approval. This tool saves the plan to disk and presents it
to the user for review.

How this tool works:
- Pass the plan title and full markdown content.
- The tool saves the plan to disk and asks the user to approve it,
  give feedback, or edit it themselves.
- If the user approves, the tool returns success with the approved
  plan, which may include the user's own edits. Output the plan as
  your final response so the parent agent can execute it.
- If the user gives feedback, the tool returns their feedback.
  You MUST refine the plan based on the feedback and call this tool
  again. Do NOT respond with text — always call exit_plan_mode.
- If the user edits the plan and sends it for review, the tool returns
  a unified diff of their edits and the full edited plan. Review the
  edits and call this tool again with the edited plan.

When to use:
- ONLY when the task requires planning implementation steps for
  writing code. Do NOT use for pure research or exploration tasks.

Before using:
- Ensure your plan is complete and unambiguous.
- If you have unresolved questions about requirements or approach,
  use ask_user_question first (in earlier phases).
- Once your plan is finalized, use THIS tool to request approval.

Important: Do NOT use ask_user_question to ask "Is this plan okay?"
or "Should I proceed?" — that is exactly what THIS tool does.`,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"title": map[string]any{
						"type":        "string",
						"description": "Short title for the plan (used as filename).",
					},
					"plan": map[string]any{
						"type":        "string",
						"description": "The full plan content in markdown.",
					},
				},
				"required":             []string{"title", "plan"},
				"additionalProperties": false,
			},
		},
	}
}

// Summary returns a short human-readable summary of the tool arguments.
func (t *ExitPlanTool) Summary(arguments string) string {
	var args exitPlanArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	title := args.Title
	if len(title) > 60 {
		title = title[:60] + "..."
	}
	return title
}

// NeedsDeterministicOrder reports that exit_plan writes the plan file
// to disk and so must run sequentially within a batch.
func (t *ExitPlanTool) NeedsDeterministicOrder() bool { return true }

// Execute persists the plan and asks the user to approve or revise it.
func (t *ExitPlanTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args exitPlanArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return agent.ToolResult{
			Content: fmt.Sprintf("invalid arguments: %v", err),
			IsError: true,
		}
	}
	if args.Title == "" || args.Plan == "" {
		return agent.ToolResult{
			Content: "invalid arguments: title and plan are required",
			IsError: true,
		}
	}

	return t.execute(ctx, args.Title, args.Plan)
}

// execute persists the plan and prompts the user for approval.
func (t *ExitPlanTool) execute(ctx context.Context, title, plan string) agent.ToolResult {
	path, err := t.writePlan(title, plan)
	if err != nil {
		return agent.ToolResult{
			Content: fmt.Sprintf("save plan: %v", err),
			IsError: true,
		}
	}

	edited, notice := plan, ""
	for {
		resp, err := t.prompter.Prompt(ctx, t.reviewPrompt(plan, edited, notice))
		if err != nil {
			return dismissedResult(path, plan, edited)
		}
		notice = ""
		var choice string
		if len(resp.Values) > 0 {
			choice = resp.Values[0]
		}
		switch choice {
		case approveValue:
			return agent.ToolResult{
				Content: fmt.Sprintf("Plan approved. Saved to %s\n\n%s", path, edited),
				ApprovedPlan: &dialoguemanager.ApprovedPlan{
					Path: path,
					Body: edited,
				},
				ClearContext: true,
			}
		case reviewValue:
			return agent.ToolResult{Content: fmt.Sprintf(
				"The user edited your plan and asks you to review their edits "+
					"before they approve it. The edited plan is saved to %s. Below "+
					"are the unified diff from your plan to theirs and the full "+
					"edited plan.\n\n%s\n\n"+
					"Treat the edits as the user's intent. Check them against the "+
					"codebase and the rest of the plan, then call exit_plan_mode "+
					"again with the edited plan, revised only where an edit is "+
					"incomplete, inconsistent or conflicts with the code. If you "+
					"revise or push back on an edit, explain why in one or two "+
					"sentences before calling the tool.",
				path, planEdits(path, plan, edited))}
		case editValue:
			edited, err = t.edit(ctx, path, plan, edited)
			if errors.Is(err, errEditDismissed) {
				return dismissedResult(path, plan, edited)
			}
			if err != nil {
				notice = fmt.Sprintf("Could not open the plan in an editor: %v", err)
			}
			continue
		}

		feedback := resp.TextInput
		if feedback == "" {
			feedback = "User wants to give feedback on the plan."
		}
		content := fmt.Sprintf("Plan saved to %s. User feedback: %s", path, feedback)
		if edited != plan {
			content += "\n\nThe user also edited the plan; revise their edited plan, " +
				"not yours.\n\n" + planEdits(path, plan, edited)
		}
		return agent.ToolResult{
			Content: content + "\n\nPlease revise the plan and call exit_plan_mode again.",
		}
	}
}

// reviewPrompt asks the user to approve edited, the plan as the user
// last saved it, which is plan when they made no edits. notice, if not
// empty, tells the user why they are asked again.
func (t *ExitPlanTool) reviewPrompt(plan, edited, notice string) agent.PromptRequest {
	title := "Plan ready for review"
	approve := "Accept the plan and start implementing"
	if edited != plan {
		title = fmt.Sprintf("Edited plan ready for review (%s)", changeSummary(plan, edited))
		approve = "Accept your edited plan and start implementing"
	}
	if notice != "" {
		title += ". " + notice
	}
	options := []agent.PromptOption{{
		Label:       "Approve",
		Description: approve,
		Value:       approveValue,
	}}
	if edited != plan {
		options = append(options, agent.PromptOption{
			Label:       "Send review",
			Description: "Send your edits to the agent to review before you approve",
			Value:       reviewValue,
		})
	}
	options = append(options, agent.PromptOption{
		Label:         "Give feedback",
		Description:   "Suggest changes to the plan",
		Value:         feedbackValue,
		RequiresInput: true,
	})
	if t.editor != nil {
		options = append(options, agent.PromptOption{
			Label:       "Edit plan",
			Description: "Edit the plan in an editor tab, and close the tab when you're done",
			Value:       editValue,
		})
	}
	return agent.PromptRequest{
		Title:   title,
		Header:  "Plan",
		Body:    edited,
		Kind:    agent.PromptKindPermission,
		Options: options,
	}
}

// edit lets the user edit the plan at path in an editor tab while the
// chat shows it as last saved, and returns it as last saved once the
// user closes the tab or says they are done. edited is the plan the
// file holds. It fails with errEditDismissed when the user dismisses
// the edit, and with the editor's error when the plan cannot be shown.
func (t *ExitPlanTool) edit(ctx context.Context, path, plan, edited string) (string, error) {
	editCtx, stop := context.WithCancel(ctx)
	defer stop()
	saved := make(chan struct{}, 1)
	closed := make(chan struct{}, 1)
	signal := func(ch chan struct{}) func() {
		return func() {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	if err := t.editor.EditPlan(editCtx, path, signal(saved), signal(closed)); err != nil {
		return edited, err
	}
	for {
		// The chat shows a save by asking again with the plan saved, as
		// prompts cannot change once asked.
		promptCtx, cancelPrompt := context.WithCancel(ctx)
		answered := make(chan error, 1)
		req := editingPrompt(path, plan, edited)
		go debug.CapturePanicReport(func() {
			_, err := t.prompter.Prompt(promptCtx, req)
			answered <- err
		})
		select {
		case <-saved:
			cancelPrompt()
			<-answered
			edited = readPlan(path, plan, edited)
		case <-closed:
			cancelPrompt()
			<-answered
			return readPlan(path, plan, edited), nil
		case err := <-answered:
			cancelPrompt()
			if err != nil {
				return edited, errEditDismissed
			}
			return readPlan(path, plan, edited), nil
		}
	}
}

// editingPrompt shows edited, the plan as the user last saved it at
// path, while they edit it.
func editingPrompt(path, plan, edited string) agent.PromptRequest {
	changes := "no changes yet"
	if edited != plan {
		changes = changeSummary(plan, edited) + " since the agent's version"
	}
	return agent.PromptRequest{
		Title: fmt.Sprintf("Editing %s (%s). Save to update the plan here, and "+
			"close its tab when you're done.", filepath.Base(path), changes),
		Header: "Plan",
		Body:   edited,
		Kind:   agent.PromptKindQuestion,
		Options: []agent.PromptOption{{
			Label:       "Done editing",
			Description: "Review the plan as last saved",
			Value:       doneValue,
		}},
	}
}

// dismissedResult tells the agent the user dismissed the plan, carrying
// the user's edits, if any, so that they are not lost.
func dismissedResult(path, plan, edited string) agent.ToolResult {
	content := "The user dismissed the prompt without making a selection. This is not an error — the user may have dismissed it accidentally. Please call exit_plan_mode again with the same plan to re-prompt the user."
	if edited != plan {
		content = "The user dismissed the prompt without making a selection after " +
			"editing the plan, which is saved to " + path + ". This is not an error. " +
			"Please call exit_plan_mode again with the edited plan to re-prompt the " +
			"user.\n\n" + planEdits(path, plan, edited)
	}
	return agent.ToolResult{Content: content}
}

// readPlan returns the plan saved at path, or plan when the saved plan
// differs from it only in surrounding whitespace, such as the final
// newline an editor adds. It returns last when path cannot be read.
func readPlan(path, plan, last string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		slog.Warn("read edited plan", "path", path, "error", err)
		return last
	}
	if strings.TrimSpace(string(data)) == strings.TrimSpace(plan) {
		return plan
	}
	return string(data)
}

// planEdits shows the agent the user's edits to plan, saved at path:
// the diff a model reads them best from, and the edited plan in full,
// which it would otherwise have to rebuild from the diff.
func planEdits(path, plan, edited string) string {
	return fmt.Sprintf("<plan_diff>\n%s\n</plan_diff>\n\n<edited_plan>\n%s\n</edited_plan>",
		planDiff(filepath.Base(path), plan, edited), strings.TrimRight(edited, "\n"))
}

// planLine is a line of a plan diff: op is ' ' for a line both plans
// have, '-' for a removed line and '+' for an added one.
type planLine struct {
	op   byte
	text string
}

func diffPlanLines(a, b string) []planLine {
	dmp := diffmatchpatch.New()
	ca, cb, lines := dmp.DiffLinesToChars(withFinalNewline(a), withFinalNewline(b))
	diffs := dmp.DiffCharsToLines(dmp.DiffMain(ca, cb, false), lines)
	var out []planLine
	for _, d := range diffs {
		op := byte(' ')
		switch d.Type {
		case diffmatchpatch.DiffDelete:
			op = '-'
		case diffmatchpatch.DiffInsert:
			op = '+'
		}
		for _, l := range strings.SplitAfter(d.Text, "\n") {
			if l != "" {
				out = append(out, planLine{op: op, text: strings.TrimSuffix(l, "\n")})
			}
		}
	}
	return out
}

func withFinalNewline(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

// changeSummary counts the lines added to and removed from plan a to
// get plan b, as "+added -removed".
func changeSummary(a, b string) string {
	var added, removed int
	for _, l := range diffPlanLines(a, b) {
		switch l.op {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	return fmt.Sprintf("+%d -%d", added, removed)
}

// planDiff returns the unified diff from plan a to plan b, both named
// name, or "" when they have the same lines.
func planDiff(name, a, b string) string {
	lines := diffPlanLines(a, b)
	n := len(lines)
	// oldAt and newAt number each line in a and b, counting from 1.
	oldAt, newAt := make([]int, n), make([]int, n)
	for i, o, w := 0, 1, 1; i < n; i++ {
		oldAt[i], newAt[i] = o, w
		if lines[i].op != '+' {
			o++
		}
		if lines[i].op != '-' {
			w++
		}
	}
	var out strings.Builder
	for i := 0; i < n; {
		for i < n && lines[i].op == ' ' {
			i++
		}
		if i == n {
			break
		}
		start, end := max(0, i-planDiffContext), i
		// Changes closer than twice the context share a hunk.
		for {
			for end < n && lines[end].op != ' ' {
				end++
			}
			next := end
			for next < n && lines[next].op == ' ' {
				next++
			}
			if next == n || next-end > 2*planDiffContext {
				end = min(n, end+planDiffContext)
				break
			}
			end = next
		}
		if out.Len() == 0 {
			fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", name, name)
		}
		var oldN, newN int
		for _, l := range lines[start:end] {
			if l.op != '+' {
				oldN++
			}
			if l.op != '-' {
				newN++
			}
		}
		fmt.Fprintf(&out, "@@ -%s +%s @@\n", hunkRange(oldAt[start], oldN), hunkRange(newAt[start], newN))
		for _, l := range lines[start:end] {
			out.WriteByte(l.op)
			out.WriteString(l.text)
			out.WriteByte('\n')
		}
		i = end
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// hunkRange formats the range of count lines from start in a hunk
// header, where an empty range names the line before it.
func hunkRange(start, count int) string {
	switch count {
	case 0:
		return fmt.Sprintf("%d,0", start-1)
	case 1:
		return strconv.Itoa(start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}

func (t *ExitPlanTool) writePlan(title, plan string) (string, error) {
	var path string
	if t.GeneratePlanPath != nil {
		path = t.GeneratePlanPath(title)
	} else {
		slug := slugify(title)
		ts := time.Now().Format("20060102-150405")
		path = filepath.Join(t.plansDir, ts+"-"+slug+".md")
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create plans directory: %w", err)
	}

	if err := os.WriteFile(path, []byte(plan), 0o644); err != nil {
		return "", fmt.Errorf("write plan file: %w", err)
	}
	return path, nil
}

var nonAlphanumeric = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	s = strings.ToLower(s)
	s = nonAlphanumeric.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 50 {
		s = s[:50]
		s = strings.TrimRight(s, "-")
	}
	if s == "" {
		s = "plan"
	}
	return s
}
