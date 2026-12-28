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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
	"unstable.build/rune/internal/llm/openai"
)

var (
	effortTestGPT = llmapi.ModelEntry{Provider: openai.LLMProvider, Name: openai.GPT5Dot5, ContextWindow: 400_000}
	effortTestPro = llmapi.ModelEntry{Provider: openai.LLMProvider, Name: openai.GPT5Dot5Pro, ContextWindow: 400_000}
)

func withEffort(entry llmapi.ModelEntry, effort llmapi.ReasoningEffort) llmapi.ModelEntry {
	entry.ReasoningEffort = effort
	return entry
}

func newQueryTestHandler(t *testing.T, svc *llmtest.Service) (*aiEditorHandler, *previewWindowManager) {
	t.Helper()
	skillReg := skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
	store := newMemDialogueStore()
	wm := &previewWindowManager{open: make(map[uint64]browserapi.Floating)}
	return &aiEditorHandler{
		ctx:               t.Context(),
		p:                 term.NopInterrupter(),
		wm:                wm,
		n:                 stubNotifications{},
		llmSvc:            svc,
		dialogueStore:     store,
		skillRegistry:     skillReg,
		agentsConfig:      &agent.Cfg{},
		queryDefaultModel: queryModelAlias,
		queryAgent: agent.NewAgent(svc, agent.NewRegistry(), skillReg, store,
			agent.NoMemory(), agent.Config{SystemPrompt: "test", Model: effortTestGPT}),
	}, wm
}

// TestQueryFollowsTheQueryAlias changes the query alias between queries,
// which run at its model and effort without a restart.
func TestQueryFollowsTheQueryAlias(t *testing.T) {
	done := llmtest.Response{Chunks: []string{"done"}, FinishReason: llmapi.FinishReasonStop}
	svc := llmtest.New([]llmapi.ModelEntry{effortTestGPT, effortTestPro}, done, done)
	svc.SetAlias(queryModelAlias, withEffort(effortTestGPT, llmapi.ReasoningEffortLow))
	h, wm := newQueryTestHandler(t, svc)

	query := func(id uint64, want llmapi.ModelEntry) {
		t.Helper()
		require.NoError(t, h.handleQuery(textapi.Command{Args: []string{"hello"}}))
		require.Eventually(t, func() bool { return svc.CallCount() == int(id) }, 5*time.Second, 10*time.Millisecond)
		req := svc.Requests()[id-1]
		assert.Equal(t, want, req.Model)
		assert.Equal(t, want.ReasoningEffort, req.Request.ReasoningEffort)
		require.NoError(t, wm.open[id].Close())
		require.Eventually(t, func() bool {
			h.queryMu.Lock()
			defer h.queryMu.Unlock()
			return h.openQueries == 0
		}, 5*time.Second, 10*time.Millisecond, "a closed query is no longer open")
	}
	query(1, withEffort(effortTestGPT, llmapi.ReasoningEffortLow))
	svc.SetAlias(queryModelAlias, withEffort(effortTestPro, llmapi.ReasoningEffortXHigh))
	query(2, withEffort(effortTestPro, llmapi.ReasoningEffortXHigh))
}

func TestStartQueryRebindsOnlyWhenNoQueryIsOpen(t *testing.T) {
	svc := llmtest.New([]llmapi.ModelEntry{effortTestGPT, effortTestPro})
	svc.SetAlias(queryModelAlias, withEffort(effortTestGPT, llmapi.ReasoningEffortLow))
	h, _ := newQueryTestHandler(t, svc)
	ctx := t.Context()

	first := h.startQuery(ctx)
	assert.Equal(t, withEffort(effortTestGPT, llmapi.ReasoningEffortLow), h.queryAgent.ModelEntry())

	svc.SetAlias(queryModelAlias, effortTestPro)
	second := h.startQuery(ctx)
	assert.Equal(t, withEffort(effortTestGPT, llmapi.ReasoningEffortLow), h.queryAgent.ModelEntry(),
		"the open query shares the agent, which may not change model while it runs")
	second()
	assert.Equal(t, withEffort(effortTestGPT, llmapi.ReasoningEffortLow), h.queryAgent.ModelEntry())
	first()

	h.startQuery(ctx)()
	assert.Equal(t, effortTestPro, h.queryAgent.ModelEntry())

	h.queryDefaultModel = "missing"
	h.startQuery(ctx)()
	assert.Equal(t, effortTestPro, h.queryAgent.ModelEntry(), "a query alias that does not resolve keeps the model")
}

// TestReopenedChatRunsAtTheDefaultAliasEffort reopens a dialogue, which
// stores the name of the model it ran on.
func TestReopenedChatRunsAtTheDefaultAliasEffort(t *testing.T) {
	for _, tt := range []struct {
		name   string
		alias  llmapi.ModelEntry
		stored llmapi.ModelEntry
		want   llmapi.ReasoningEffort
	}{
		{
			name:   "the alias still targets the model",
			alias:  withEffort(effortTestGPT, llmapi.ReasoningEffortLow),
			stored: effortTestGPT,
			want:   llmapi.ReasoningEffortLow,
		},
		{
			name:   "the alias moved to another model",
			alias:  withEffort(effortTestPro, llmapi.ReasoningEffortMedium),
			stored: effortTestGPT,
			want:   llmapi.ReasoningEffortHigh,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := llmtest.New([]llmapi.ModelEntry{effortTestGPT, effortTestPro})
			svc.SetAlias(llmapi.DefaultModel, tt.alias)
			h, _ := newChatTestHandler(t, svc, newMemDialogueStore())
			h.defaultModel = llmapi.DefaultModel
			require.NoError(t, h.dialogueStore.Create(t.Context(), dialoguemanager.Dialogue{
				ID: "stored", Model: tt.stored.Name,
				Messages: []llmapi.Message{{Role: llmapi.RoleUser, Content: "hi"}},
			}))

			uri, err := getModelUri("stored", tt.stored.Name)
			require.NoError(t, err)
			content, err := h.OpenResource(t.Context(), uri)
			require.NoError(t, err)
			s, ok := h.runningChat("stored")
			require.True(t, ok)
			assert.Equal(t, tt.stored.Name, s.agent.ModelEntry().Name)
			assert.Equal(t, tt.want, s.agent.EffectiveEffort())
			require.NoError(t, content.Close())
			awaitClosed(t, s)
		})
	}
}
