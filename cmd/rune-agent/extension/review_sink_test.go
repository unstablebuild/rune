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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

func TestReviewSinkSubmit(t *testing.T) {
	root, err := workspaceapi.ParseURI("file:///repo")
	require.NoError(t, err)
	review := func(summary string) diffapi.Review {
		return diffapi.Review{
			Title: "main → working tree · repo", Root: root, Base: "abc123", Summary: summary,
			Comments: []diffapi.Comment{{
				Path: "a.go", File: true, Body: "Split it.",
				Start: diffapi.Position{Side: diffapi.SideNew}, End: diffapi.Position{Side: diffapi.SideNew},
			}},
		}
	}
	markdown := func(summary string) string {
		return "## main → working tree · repo\n\n" + summary + "\n\n### a.go\n\nSplit it.\n"
	}
	tests := []struct {
		name string
		// open opens the chats of h, the last one focused.
		open    func(t *testing.T, h *aiEditorHandler)
		send    []diffapi.Review
		want    []string
		wantErr error
	}{
		{
			name:    "no chat open",
			open:    func(*testing.T, *aiEditorHandler) {},
			send:    []diffapi.Review{review("Mostly good.")},
			wantErr: errNoChatForReview,
		},
		{
			name: "a chat just opened",
			open: func(t *testing.T, h *aiEditorHandler) {
				openTestChat(t, h, "rolling-fox")
			},
			send: []diffapi.Review{review("Mostly good.")},
			want: []string{markdown("Mostly good.")},
		},
		{
			name: "a chat focused",
			open: func(t *testing.T, h *aiEditorHandler) {
				openTestChat(t, h, "rolling-fox")
				h.recordFocusedChat("rolling-fox")
			},
			send: []diffapi.Review{review("Mostly good.")},
			want: []string{markdown("Mostly good.")},
		},
		{
			name: "a later review replaces the pending one",
			open: func(t *testing.T, h *aiEditorHandler) {
				openTestChat(t, h, "rolling-fox")
				h.recordFocusedChat("rolling-fox")
			},
			send: []diffapi.Review{review("Mostly good."), review("Ship it.")},
			want: []string{markdown("Ship it.")},
		},
		{
			name: "the chat focused last of two",
			open: func(t *testing.T, h *aiEditorHandler) {
				openTestChat(t, h, "rolling-fox")
				openTestChat(t, h, "quiet-owl")
				h.recordFocusedChat("quiet-owl")
			},
			send: []diffapi.Review{review("Mostly good.")},
			want: []string{markdown("Mostly good.")},
		},
		{
			name: "a chat focused after another opened",
			open: func(t *testing.T, h *aiEditorHandler) {
				openTestChat(t, h, "rolling-fox")
				openTestChat(t, h, "quiet-owl")
				h.recordFocusedChat("rolling-fox")
			},
			send: []diffapi.Review{review("Mostly good.")},
			want: []string{markdown("Mostly good.")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _ := newChatTestHandler(t, nil, nil)
			tt.open(t, h)
			sink := reviewSink{h: h}
			for _, r := range tt.send {
				res, err := sink.Submit(context.Background(), r)
				if tt.wantErr != nil {
					require.ErrorIs(t, err, tt.wantErr)
					continue
				}
				require.NoError(t, err)
				assert.Equal(t, diffapi.Result{Message: reviewAttachedMessage}, res)
			}
			if tt.want == nil {
				return
			}
			id, _ := h.lastChatID.Load().(*string)
			require.NotNil(t, id)
			s, _ := h.openChats.Load(*id)
			v := s.(*chatSession).shownIn()[0]
			v.mu.Lock()
			defer v.mu.Unlock()
			var got []string
			for _, a := range v.comp.Attachments() {
				assert.Equal(t, reviewAttachmentID, a.ID)
				assert.Equal(t, reviewAttachmentName, a.Name)
				got = append(got, a.Content)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReviewSinkWithAChatShownNowhere(t *testing.T) {
	h, _ := newChatTestHandler(t, nil, nil)
	v := openTestChat(t, h, "rolling-fox")
	h.recordFocusedChat("rolling-fox")
	v.s.detach(v)
	_, err := reviewSink{h: h}.Submit(context.Background(), diffapi.Review{Summary: "LGTM"})
	assert.ErrorIs(t, err, errNoChatForReview)
}
