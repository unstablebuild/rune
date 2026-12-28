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

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/llm"
	"unstable.build/rune/internal/llm/llamacpp"
	"unstable.build/rune/internal/llm/llmrouter"
	"unstable.build/rune/internal/llm/llmsearch"
	"unstable.build/rune/internal/llm/openai"
)

// TestRunEffortReachesProvider runs a chat through the router to an OpenAI
// API, which is sent the chat's effort, else its model alias's.
func TestRunEffortReachesProvider(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		assert.NoError(t, json.NewDecoder(req.Body).Decode(&body))
		mu.Lock()
		sent = append(sent, body.Reasoning.Effort)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []string{
			`{"type":"response.output_text.delta","delta":"ok","content_index":0,"item_id":"item_0","output_index":0,"sequence_number":1}`,
			`{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", ev)
		}
	}))
	t.Cleanup(server.Close)
	ctx := t.Context()
	router := newEffortTestRouter(t, server.URL)
	require.NoError(t, router.SetAlias(ctx, llmapi.DefaultModel, "openai/"+openai.GPT5Dot5, llmapi.ReasoningEffortLow))
	model, err := router.GetModel(ctx, llmapi.ModelEntry{Name: llmapi.DefaultModel})
	require.NoError(t, err)
	ag := NewAgent(router, NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{Model: model})

	turn := func(want string) {
		t.Helper()
		events := collectEvents(t, ag.Run(ctx, "d", "hi"))
		for _, ev := range events {
			require.NotEqual(t, EventError, ev.Type, "%v", ev.Error)
		}
		mu.Lock()
		defer mu.Unlock()
		require.NotEmpty(t, sent)
		assert.Equal(t, want, sent[len(sent)-1])
	}
	turn("low")
	assert.Equal(t, llmapi.ReasoningEffortLow, ag.EffectiveEffort())
	ag.SetEffort(llmapi.ReasoningEffortMedium)
	turn("medium")
	assert.Equal(t, llmapi.ReasoningEffortMedium, ag.EffectiveEffort())
	ag.SetEffort("")
	turn("low")
}

func TestChooseEffortIsCappedAtTheAliasEffort(t *testing.T) {
	svc := &mockService{responses: []mockResponse{stopResponse("done")}}
	model := llmapi.ModelEntry{
		Provider: openai.LLMProvider, Name: openai.GPT5Dot5, ContextWindow: 400_000,
		ReasoningEffort: llmapi.ReasoningEffortLow,
	}
	ag := NewAgent(svc, NewRegistry(), noSkills(), newMockStore(), NoMemory(), Config{
		Model:  model,
		Policy: mustTurnPolicy(t, "def choose_effort(s):\n    return \"xhigh\"\n"),
	})

	collectEvents(t, ag.Run(t.Context(), "d", "go"))
	require.Len(t, svc.requests, 1)
	assert.Equal(t, llmapi.ReasoningEffortLow, svc.requests[0].ReasoningEffort,
		"a policy never asks for more than the effort the chat runs at")
}

func newEffortTestRouter(t *testing.T, openaiURL string) *llmrouter.Router {
	t.Helper()
	cfg := llm.DefaultConfig()
	cfg.OpenAI.BaseURL = openaiURL
	cfg.OpenAI.APIKey = "token"
	cfg.Gemini.APIKey = "token"
	cfg.Gemini.BaseURL = "http://127.0.0.1:1"
	reg, err := llamacpp.NewRegistry(t.TempDir())
	require.NoError(t, err)
	search := llmsearch.New(llmsearch.DefaultConfig(), llmsearch.NewFakeEmbedderFactory(), reg, nopSearchCloser{})
	router := llmrouter.New(cfg, reg, storagestub.NewInMemoryService(), noLocalService{}, search)
	t.Cleanup(func() { _ = router.Close() })
	return router
}

type nopSearchCloser struct{}

func (nopSearchCloser) Close() error { return nil }

// noLocalService stands in for the local backend, which these tests do not
// reach.
type noLocalService struct{}

func (noLocalService) CanGenerateImages(context.Context, llmapi.ModelEntry) (bool, error) {
	return false, nil
}

func (noLocalService) GenerateImage(context.Context, llmapi.ModelEntry, llmapi.ImageRequest) (llmapi.Image, error) {
	return llmapi.Image{}, llmapi.ErrImageGenerationUnsupported
}

func (noLocalService) CreateCompletion(
	context.Context, llmapi.ModelEntry, llmapi.Request,
) (iterator.Iterator[llmapi.Event], error) {
	return nil, llmapi.ErrModelNotFound
}

func (noLocalService) CountTokens(llmapi.ModelEntry, []llmapi.Message) (int, error) { return 0, nil }

func (noLocalService) Models() iterator.Iterator[llmapi.ModelEntry] {
	return iterator.FromSlice[llmapi.ModelEntry](nil)
}

func (noLocalService) GetModel(context.Context, llmapi.ModelEntry) (llmapi.ModelEntry, error) {
	return llmapi.ModelEntry{}, llmapi.ErrModelNotFound
}
