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
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/agentenv"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/ide/vctrl/gitenv"
)

// ReviewAuthor is the author of the comments add_review_comment posts,
// as the diffview labels them.
const ReviewAuthor = "Agent"

const reviewCommentDescription = "Posts a review comment in the user's diffview, on lines of a file or on " +
	"the whole file. The user sees it labelled Agent, can edit or delete it, and submits it with their own. " +
	"When the user asks you to review code, a diff or a PR, post each finding with this tool on the lines " +
	"it is about, and keep your reply to a summary. It posts to the review the user has open; base and head " +
	"pick another one, which defaults to the working tree against HEAD, and a comment on a review that is " +
	"not open is held until the user opens it."

// ReviewService is the part of the diffview add_review_comment uses.
type ReviewService interface {
	Current(ctx context.Context) (diffapi.Review, bool, error)
	Subscribe(ctx context.Context, h diffapi.EventHandler) error
	AddComments(ctx context.Context, root workspaceapi.URI, head string, cs []diffapi.Comment) ([]error, error)
}

// ReviewRepo reads the git repository of the workspace.
type ReviewRepo interface {
	// Root returns the root of the repository.
	Root(ctx context.Context) (workspaceapi.URI, error)
	// Commit returns the commit rev names.
	Commit(ctx context.Context, rev string) (string, error)
	// Read returns the file at p, relative to root, as rev has it, or
	// as the working tree does when rev is empty.
	Read(ctx context.Context, root workspaceapi.URI, rev, p string) (string, error)
}

// ReviewComment is the add_review_comment tool. It holds the comments
// on a review that is not open until the user opens it, for as long as
// the context it was made with lives.
type ReviewComment struct {
	ctx  context.Context
	svc  ReviewService
	repo ReviewRepo

	mu         sync.Mutex
	subscribed bool
	held       map[reviewKey][]heldComment
}

// reviewKey names a review as the diffview tells them apart.
type reviewKey struct{ root, head string }

type heldComment struct {
	req reviewCommentRequest
	// at is the comment as it was located when it was held, which it
	// falls back to when it can't be located again.
	at diffapi.Comment
}

// reviewCommentRequest is a comment as the agent asked for it.
type reviewCommentRequest struct {
	path string
	side diffapi.Side
	// line and end are one-based; line is 0 for the whole file.
	line, end int
	code      string
	body      string
}

// reviewTarget is the review a comment goes to.
type reviewTarget struct {
	root       workspaceapi.URI
	base, head string
	title      string
	// open means the user has it open.
	open bool
}

type reviewCommentArgs struct {
	Path    string  `json:"path"`
	Side    string  `json:"side"`
	Line    int     `json:"line"`
	EndLine int     `json:"end_line"`
	Code    *string `json:"code"`
	Body    string  `json:"body"`
	Base    string  `json:"base"`
	Head    string  `json:"head"`
}

// NewReviewComment returns the add_review_comment tool, which posts
// through svc the comments it checks against repo. It holds comments
// until ctx ends.
func NewReviewComment(ctx context.Context, svc ReviewService, repo ReviewRepo) *ReviewComment {
	return &ReviewComment{ctx: ctx, svc: svc, repo: repo, held: map[reviewKey][]heldComment{}}
}

// NeedsDeterministicOrder satisfies agent.Tool.
func (t *ReviewComment) NeedsDeterministicOrder() bool { return false }

// ResultKind implements agent.ResultKinder.
func (t *ReviewComment) ResultKind() agentenv.Kind { return agentenv.KindControl }

// Definition satisfies agent.Tool.
func (t *ReviewComment) Definition() llmapi.Tool {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	num := func(desc string) map[string]any { return map[string]any{"type": "number", "description": desc} }
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name:        "add_review_comment",
			Description: reviewCommentDescription,
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": str("The file's path relative to the root of the repository."),
					"side": map[string]any{
						"type": "string", "enum": []string{"new", "old"},
						"description": "new (the default) for lines of the changed file, old for lines the change removed.",
					},
					"line":     num("The 1-based line on side the comment is on. Leave it out to comment on the whole file."),
					"end_line": num("The last line of a comment on several lines, inclusive."),
					"code":     str("The exact text of line, which checks that line is the one you mean. Required with line."),
					"body":     str("The comment, as Markdown."),
					"base":     str("The revision the changes are made on. Only used when no review of them is open."),
					"head":     str("The revision with the changes; empty for the working tree. Only used when no review of them is open."),
				},
				"required":             []string{"path", "body"},
				"additionalProperties": false,
			},
		},
	}
}

// Summary satisfies agent.Tool.
func (t *ReviewComment) Summary(arguments string) string {
	var args reviewCommentArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return ""
	}
	if args.Line > 0 {
		return fmt.Sprintf("%s:%d", args.Path, args.Line)
	}
	return args.Path
}

// Execute satisfies agent.Tool.
func (t *ReviewComment) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args reviewCommentArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return reviewError("invalid arguments: %v", err)
	}
	req, err := args.request()
	if err != nil {
		return reviewError("%v", err)
	}
	tgt, err := t.target(ctx, args)
	if err != nil {
		return reviewError("%v", err)
	}
	c, note, err := t.locate(ctx, tgt, req)
	if err != nil {
		return reviewError("%v", err)
	}
	if tgt.open {
		errs, err := t.svc.AddComments(ctx, tgt.root, tgt.head, []diffapi.Comment{c})
		switch {
		case err == nil && len(errs) > 0 && errs[0] != nil:
			return reviewError("the review refused the comment: %v", errs[0])
		case err == nil:
			return agent.ToolResult{Content: fmt.Sprintf("Added to %s: %s, %s.%s", tgt.title, c.Path, c.Label(), note)}
		case !errors.Is(err, diffapi.ErrNoReview):
			return reviewError("add the comment: %v", err)
		}
	}
	n, err := t.hold(tgt, heldComment{req: req, at: c})
	if err != nil {
		return reviewError("%v", err)
	}
	return agent.ToolResult{Content: fmt.Sprintf("No review of %s is open; %d %s held until the user opens it.%s",
		tgt.title, n, pluralize(n, "comment"), note)}
}

func reviewError(format string, args ...any) agent.ToolResult {
	return agent.ToolResult{Content: "error: " + fmt.Sprintf(format, args...), IsError: true}
}

func pluralize(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func (a reviewCommentArgs) request() (reviewCommentRequest, error) {
	p := path.Clean(strings.TrimSpace(a.Path))
	switch {
	case a.Path == "":
		return reviewCommentRequest{}, errors.New("path is required")
	case path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../"):
		return reviewCommentRequest{}, fmt.Errorf("path %q must be relative to the root of the repository", a.Path)
	case strings.TrimSpace(a.Body) == "":
		return reviewCommentRequest{}, errors.New("body is required")
	case a.Line < 0:
		return reviewCommentRequest{}, errors.New("line must be 1 or greater")
	case a.Line == 0 && (a.EndLine != 0 || a.Code != nil):
		return reviewCommentRequest{}, errors.New("end_line and code go with line")
	case a.Line > 0 && a.Code == nil:
		return reviewCommentRequest{}, errors.New("code is required with line: pass the exact text of the line")
	case a.EndLine != 0 && a.EndLine < a.Line:
		return reviewCommentRequest{}, errors.New("end_line must not come before line")
	}
	req := reviewCommentRequest{path: p, side: diffapi.SideNew, line: a.Line, end: cmp.Or(a.EndLine, a.Line), body: a.Body}
	if a.Code != nil {
		req.code = *a.Code
	}
	switch a.Side {
	case "", "new":
	case "old":
		req.side = diffapi.SideOld
	default:
		return reviewCommentRequest{}, fmt.Errorf("side %q must be new or old", a.Side)
	}
	return req, nil
}

// target returns the review the comment goes to: the open one, unless
// base or head name another.
func (t *ReviewComment) target(ctx context.Context, args reviewCommentArgs) (reviewTarget, error) {
	r, open, err := t.svc.Current(ctx)
	if err != nil {
		return reviewTarget{}, fmt.Errorf("read the review open in the diffview: %w", err)
	}
	if open && t.sameRev(ctx, args.Base, r.Base) && t.sameRev(ctx, args.Head, r.Head) {
		return reviewTarget{root: r.Root, base: r.Base, head: r.Head, title: r.Title, open: true}, nil
	}
	root, err := t.repo.Root(ctx)
	if err != nil {
		return reviewTarget{}, fmt.Errorf("find the repository: %w", err)
	}
	tgt := reviewTarget{root: root, base: cmp.Or(args.Base, "HEAD")}
	if args.Head != "" {
		if tgt.head, err = t.repo.Commit(ctx, args.Head); err != nil {
			return reviewTarget{}, fmt.Errorf("head: %w", err)
		}
	}
	tgt.title = tgt.base + "..." + cmp.Or(args.Head, "working tree")
	return tgt, nil
}

// sameRev reports whether name, as the agent gave it, is commit, the
// side of a review; an empty name is any.
func (t *ReviewComment) sameRev(ctx context.Context, name, commit string) bool {
	if name == "" || name == commit {
		return true
	}
	if commit == "" {
		return false
	}
	c, err := t.repo.Commit(ctx, name)
	return err == nil && c == commit
}

// locate returns req as a comment of tgt: on the lines it names when
// they read as req.code, or else on the nearest ones that do, which note
// then tells the agent of.
func (t *ReviewComment) locate(
	ctx context.Context, tgt reviewTarget, req reviewCommentRequest,
) (c diffapi.Comment, note string, err error) {
	c = diffapi.Comment{Path: req.path, Author: ReviewAuthor, Body: req.body}
	if req.line == 0 {
		c.File = true
		return c, "", nil
	}
	rev := tgt.head
	if req.side == diffapi.SideOld {
		rev = tgt.base
	}
	text, err := t.repo.Read(ctx, tgt.root, rev, req.path)
	if err != nil {
		return diffapi.Comment{}, "", fmt.Errorf("read %s: %w", req.path, err)
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	want := req.line - 1
	at, ok := nearestLine(lines, want, req.code)
	switch {
	case !ok && want < len(lines):
		return diffapi.Comment{}, "", fmt.Errorf("line %d of %s reads %q, not %q, and no line does",
			req.line, req.path, lines[want], req.code)
	case !ok:
		return diffapi.Comment{}, "", fmt.Errorf("%s has %d lines, and none reads %q", req.path, len(lines), req.code)
	case at != want:
		note = fmt.Sprintf(" Line %d does not read %q, so the comment is on line %d, which does.", req.line, req.code, at+1)
	}
	end := min(req.end-1+at-want, len(lines)-1)
	c.Start = diffapi.Position{Side: req.side, Line: at}
	c.End = diffapi.Position{Side: req.side, Line: end}
	return c, note, nil
}

// nearestLine returns the line nearest want that reads as code, but for
// the spaces around them.
func nearestLine(lines []string, want int, code string) (int, bool) {
	code = strings.TrimSpace(code)
	for d := 0; want-d >= 0 || want+d < len(lines); d++ {
		for _, i := range []int{want - d, want + d} {
			if i >= 0 && i < len(lines) && strings.TrimSpace(lines[i]) == code {
				return i, true
			}
		}
	}
	return 0, false
}

// hold keeps c until the review of tgt opens, and returns the comments
// held for it.
func (t *ReviewComment) hold(tgt reviewTarget, c heldComment) (int, error) {
	if err := t.subscribe(); err != nil {
		return 0, fmt.Errorf("no review of %s is open, and the diffview can't say when one opens: %w", tgt.title, err)
	}
	key := reviewKey{root: tgt.root.String(), head: tgt.head}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.held[key] = append(t.held[key], c)
	return len(t.held[key]), nil
}

// subscribe has the tool hear of the reviews that open, once, for as
// long as the tool lives rather than the turn that holds a comment.
func (t *ReviewComment) subscribe() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.subscribed {
		return nil
	}
	if err := t.svc.Subscribe(t.ctx, reviewEvents(t.opened)); err != nil {
		return err
	}
	t.subscribed = true
	return nil
}

type reviewEvents func(diffapi.Review)

func (f reviewEvents) Handle(_ context.Context, ev diffapi.Event) {
	if ev.Type == diffapi.EventOpen {
		f(ev.Review)
	}
}

// opened adds the comments held for r, located again in it. It adds them
// in the background, so that the events that follow are not held up and
// the subscription does not fall behind.
func (t *ReviewComment) opened(r diffapi.Review) {
	key := reviewKey{root: r.Root.String(), head: r.Head}
	t.mu.Lock()
	held := t.held[key]
	delete(t.held, key)
	t.mu.Unlock()
	if len(held) == 0 {
		return
	}
	go debug.CapturePanicReport(func() { t.add(r, held) })
}

// add adds held to r.
func (t *ReviewComment) add(r diffapi.Review, held []heldComment) {
	tgt := reviewTarget{root: r.Root, base: r.Base, head: r.Head, title: r.Title, open: true}
	cs := make([]diffapi.Comment, len(held))
	for i, h := range held {
		c, _, err := t.locate(t.ctx, tgt, h.req)
		if err != nil {
			c = h.at
		}
		cs[i] = c
	}
	errs, err := t.svc.AddComments(t.ctx, r.Root, r.Head, cs)
	if err != nil {
		slog.Warn("add the review comments held", "review", r.Title, "error", err)
		return
	}
	for i, err := range errs {
		if err != nil {
			slog.Warn("the review refused a comment held", "review", r.Title, "path", cs[i].Path, "error", err)
		}
	}
}

// gitReviewRepo is a ReviewRepo that runs git.
type gitReviewRepo struct {
	exec workspaceapi.Executor
	fs   workspaceapi.FileSystem
	cwd  workspaceapi.URI
}

// NewGitReviewRepo returns the ReviewRepo of the repository holding cwd,
// which it reads by running git through exec and from fs.
func NewGitReviewRepo(exec workspaceapi.Executor, fs workspaceapi.FileSystem, cwd workspaceapi.URI) ReviewRepo {
	return gitReviewRepo{exec: exec, fs: fs, cwd: cwd}
}

func (g gitReviewRepo) Root(ctx context.Context) (workspaceapi.URI, error) {
	out, err := g.git(ctx, g.cwd.Path(), "rev-parse", "--show-toplevel")
	if err != nil {
		return workspaceapi.URI{}, err
	}
	return g.fs.URI(strings.TrimSpace(out))
}

func (g gitReviewRepo) Commit(ctx context.Context, rev string) (string, error) {
	out, err := g.git(ctx, g.cwd.Path(), "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (g gitReviewRepo) Read(ctx context.Context, root workspaceapi.URI, rev, p string) (string, error) {
	if rev == "" {
		data, err := readFile(g.fs, path.Join(root.Path(), p))
		return string(data), err
	}
	return g.git(ctx, root.Path(), "show", rev+":"+p)
}

func (g gitReviewRepo) git(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	watcher := workspaceapi.ChanProcessWatcher(make(chan error, 1))
	if _, err := g.exec.Start(ctx, workspaceapi.Cmd{
		Path: "git", Args: args, Dir: dir, Env: gitenv.Environ(),
		Stdout: &stdout, Stderr: &stderr, Watcher: watcher,
		Description: "Read the lines a review comment is on",
	}); err != nil {
		return "", err
	}
	select {
	case err := <-watcher.WatchProcess():
		if err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return "", fmt.Errorf("git %s: %s", args[0], msg)
			}
			return "", fmt.Errorf("git %s: %w", args[0], err)
		}
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return stdout.String(), nil
}
