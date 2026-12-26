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
	"errors"
	"log/slog"

	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/internal/debug"
)

const (
	// reviewSinkLabel is the option of the diffview's prompts that sends
	// a review to the agent.
	reviewSinkLabel       = "Send to agent"
	reviewAttachedMessage = "Review attached to your next message in the agent chat."
)

// errNoChatForReview fails a review sent to the agent while no chat is
// open to take it. The diffview shows it to the user, who keeps the
// review open to send once a chat is.
var errNoChatForReview = errors.New("Open an agent chat to send it the review") //nolint:staticcheck // ST1005: the user reads it as a sentence

// reviewSink is the action that sends the code reviews the user submits
// in the diffview to the agent chat focused last, as an attachment of its
// next message. A review sent while another is pending replaces it.
type reviewSink struct{ h *aiEditorHandler }

var _ diffapi.Action = reviewSink{}

// registerReviewSink offers s in the diffview's prompts until ctx ends.
// A workspace without reviews, as the home workspace is, offers none.
func registerReviewSink(ctx context.Context, svc diffapi.Service, s reviewSink) {
	go debug.CapturePanicReport(func() {
		if err := svc.RegisterAction(ctx, diffapi.ActionConfig{Label: reviewSinkLabel, Submit: true}, s); err != nil {
			slog.Info("diffview reviews can't be sent to the agent", "error", err)
		}
	})
}

// Run satisfies diffapi.Action.
func (s reviewSink) Run(_ context.Context, r diffapi.Review) (diffapi.Result, error) {
	id, _ := s.h.lastChatID.Load().(*string)
	if id == nil {
		return diffapi.Result{}, errNoChatForReview
	}
	v, _ := s.h.openChats.Load(*id)
	chat, ok := v.(*chatSession)
	if !ok {
		return diffapi.Result{}, errNoChatForReview
	}
	err := chat.attachToFocused(dialoguetui.Attachment{
		ID:      reviewAttachmentID,
		Name:    reviewAttachmentName,
		Icon:    reviewAttachmentIcon,
		Content: r.Markdown(r.Title),
	})
	if err != nil {
		return diffapi.Result{}, errNoChatForReview
	}
	return diffapi.Result{Message: reviewAttachedMessage}, nil
}
