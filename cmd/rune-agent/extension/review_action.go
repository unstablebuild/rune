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
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/cmd/rune-agent/llm/llmarg"
	"unstable.build/rune/internal/debug"
)

// reviewActionLabel is the diffview's button that asks the agent to
// review the open review.
const reviewActionLabel = "Ask agent"

// reviewNoteTimeout bounds how long a turn waits to hear which review
// is open.
const reviewNoteTimeout = 2 * time.Second

// reviewAction reviews in a new chat, which opens in a tab no window
// shows, the review the user asks it to.
type reviewAction struct{ h *aiEditorHandler }

var _ diffapi.Action = reviewAction{}

// registerReviewAction adds a to the diffview's toolbar until ctx ends.
// A workspace without reviews, as the home workspace is, shows none.
func registerReviewAction(ctx context.Context, svc diffapi.Service, a reviewAction) {
	go debug.CapturePanicReport(func() {
		if err := svc.RegisterAction(ctx, diffapi.ActionConfig{Label: reviewActionLabel}, a); err != nil {
			slog.Info("the diffview can't ask the agent for reviews", "error", err)
		}
	})
}

// readReviewConfig reads review_agent, the agent skill "Ask agent" runs,
// and review_model, the model it runs with. A review_model that names no
// model is reported through n and gives way to defaultModel.
func readReviewConfig(
	ctx context.Context, pconfig config.Config, svc llmapi.Service, defaultModel string,
	n browserapi.Notifications,
) (reviewAgent, reviewModel string) {
	reviewAgent, err := pconfig.GetString("review_agent")
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		_, _ = n.Notify(browserapi.LevelWarn, "review_agent: %v", err)
	}
	reviewModel = defaultModel
	model, err := pconfig.GetString("review_model")
	switch {
	case err != nil && !errors.Is(err, config.ErrNotFound):
		_, _ = n.Notify(browserapi.LevelWarn, "review_model: %v; reviews use the default model", err)
	case model != "":
		entry, err := llmarg.Resolve(ctx, svc, model)
		if err != nil {
			_, _ = n.Notify(browserapi.LevelWarn, "review_model: %v; reviews use the default model", err)
			break
		}
		reviewModel = llmarg.Qualify(entry)
	}
	return strings.TrimSpace(reviewAgent), reviewModel
}

// Run satisfies diffapi.Action.
func (a reviewAction) Run(_ context.Context, r diffapi.Review) (diffapi.Result, error) {
	h := a.h
	msg := dialoguetui.SubmitMessage{Text: reviewPrompt(r, h.cwd)}
	model := cmp.Or(h.reviewModel, h.defaultModel)
	if h.reviewAgent != "" {
		skill, ok := h.skillRegistry.Get(h.reviewAgent)
		if !ok || skill.Type != "agent" {
			return diffapi.Result{}, fmt.Errorf("review_agent: no agent skill named %s", h.reviewAgent)
		}
		msg = dialoguetui.SubmitMessage{Text: formatSkillMessage(skill, msg.Text), SkillName: skill.Name}
		// The skill's sub-agent runs with the chat's model.
		model = cmp.Or(skill.Model, model)
	}
	s, err := h.startBackgroundChat(model)
	if err != nil {
		return diffapi.Result{}, err
	}
	if err := s.submit(msg); err != nil {
		return diffapi.Result{}, err
	}
	return diffapi.Result{Message: fmt.Sprintf("The agent is reviewing %s in a new chat, %s.", r.Title, s.id)}, nil
}

// startBackgroundChat starts a new chat with model in a tab of its own
// that no window shows, so it takes neither the window nor the focus of
// the chats from the user.
func (h *aiEditorHandler) startBackgroundChat(model string) (*chatSession, error) {
	d, err := h.getDialogue(h.ctx, h.dialogueStore, textapi.Command{})
	if err != nil {
		return nil, err
	}
	s, _, err := h.sessionFor(d, model, workspaceapi.URI{})
	if err != nil {
		return nil, err
	}
	c, err := s.attachView(workspaceapi.URI{}, false)
	if err != nil {
		s.end(sessionEndTabClose)
		return nil, err
	}
	if _, err := openChatTab(h.wm, c.uri, c.id, c.content); err != nil {
		_ = c.content.Close()
		return nil, err
	}
	return s, nil
}

// reviewPrompt asks the agent to review r, in the repository of the
// workspace at cwd.
func reviewPrompt(r diffapi.Review, cwd workspaceapi.URI) string {
	git := "git"
	if r.Root.Path() != cwd.Path() {
		git = fmt.Sprintf("git -C %s", r.Root.Path())
	}
	var b strings.Builder
	if r.Head == "" {
		fmt.Fprintf(&b, "Review %s: the changes in the working tree since %s. `%s diff %s` shows them, "+
			"and `%s status` lists the new files it leaves out.\n\n", r.Title, r.Base, git, r.Base, git)
	} else {
		fmt.Fprintf(&b, "Review %s: the changes from %s to %s. `%s diff %s %s` shows them.\n\n",
			r.Title, r.Base, r.Head, git, r.Base, r.Head)
	}
	if strings.TrimSpace(r.Summary) != "" || len(r.Comments) > 0 {
		b.WriteString("The review so far, which you shouldn't repeat:\n\n")
		b.WriteString(r.Markdown(""))
		b.WriteString("\n")
	}
	b.WriteString("Post each finding with add_review_comment on the lines it is about. " +
		"Don't edit any file. When you are done, reply with a short summary of the review.")
	return b.String()
}

// reviewNote tells the agent which review the user has open in the
// diffview, so it knows what the user is looking at and which of its
// comments are the agent's. It is empty while none is.
func (h *aiEditorHandler) reviewNote(ctx context.Context) string {
	if h == nil || h.reviews == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, reviewNoteTimeout)
	defer cancel()
	r, ok, err := h.reviews.Current(ctx)
	if err != nil || !ok {
		return ""
	}
	head := cmp.Or(r.Head, "the working tree")
	comments := "no comments"
	if n := len(r.Comments); n > 0 {
		mine := 0
		for _, c := range r.Comments {
			if c.Author == agentools.ReviewAuthor {
				mine++
			}
		}
		comments = fmt.Sprintf("%d %s, %d of them yours", n, plural(n, "comment"), mine)
	}
	return fmt.Sprintf("The user has %s (%s..%s) open in diffview, with %s.", r.Title, r.Base, head, comments)
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// joinContext joins the parts of a turn's additional context that are
// not empty.
func joinContext(parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n\n")
}
