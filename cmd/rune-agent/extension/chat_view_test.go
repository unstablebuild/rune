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
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
)

func TestChatViewSendDropsWhatComesOnceClosed(t *testing.T) {
	warning := dialoguetui.MessageEvent{Type: dialoguetui.MessageEventWarning, Text: "injected"}

	t.Run("after", func(t *testing.T) {
		h := &aiEditorHandler{p: term.NopInterrupter()}
		s, c := openBareChat(t, h, "rolling-fox")
		v := s.shownIn()[0]
		require.NoError(t, c.content.Close())
		assert.False(t, v.send(warning))
	})

	t.Run("while closing", func(t *testing.T) {
		h := &aiEditorHandler{p: term.NopInterrupter()}
		s, c := openBareChat(t, h, "rolling-fox")
		v := s.shownIn()[0]
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 100 {
					if !v.send(warning) {
						return
					}
				}
			})
		}
		require.NoError(t, c.content.Close())
		wg.Wait()
	})
}

func TestChatViewCtrlCGoesBackFromPromptInputWithoutCancelingTheTurn(t *testing.T) {
	svc := llmtest.New(sessionTestModels,
		llmtest.Response{
			ToolCalls: []llmapi.ToolCall{{
				ID: "call-1", Type: llmapi.ToolTypeFunction,
				Function: llmapi.FunctionCall{
					Name:      "exit_plan_mode",
					Arguments: mustJSON(t, map[string]any{"title": "Fix", "plan": "Fix it"}),
				},
			}},
			FinishReason: llmapi.FinishReasonToolCall,
		},
		llmtest.Response{Chunks: []string{"Implementing."}},
	)
	h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
	h.plansDir = t.TempDir()
	const width, height = 60, 24
	c := openChat(t, h, sessionTestID, width, height)
	typeInto(t, c, "plan it<enter>")
	awaitScreen(t, c, width, height, "Plan ready for review", "> Approve")

	typeInto(t, c, "<down><enter>wip")
	awaitScreen(t, c, width, height, "Plan: Give feedback", "wip")
	typeInto(t, c, "<c-c>")
	screen := awaitScreen(t, c, width, height, "Plan ready for review", "> Give feedback")
	assert.NotContains(t, screen, "wip", "the typed answer waits for the option to be picked again")

	typeInto(t, c, "<up><enter>")
	awaitScreen(t, c, width, height, "Implementing.")
	requests := svc.Requests()
	require.Len(t, requests, 2, "the turn went on after Ctrl-C")
	_, dismissed := findToolResult(requests[1].Request.Messages, "call-1")
	assert.False(t, dismissed, "approval clears the context instead of answering the call")
	assert.True(t, slices.ContainsFunc(requests[1].Request.Messages, func(m llmapi.Message) bool {
		return strings.HasPrefix(m.Content, "Plan approved")
	}), "the plan was approved")
}
