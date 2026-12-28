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

package llmrouter

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"unstable.build/rune/internal/llm"
	"unstable.build/rune/internal/llm/anthropic"
	"unstable.build/rune/internal/llm/bedrock"
	"unstable.build/rune/internal/llm/claude"
	"unstable.build/rune/internal/llm/codex"
	"unstable.build/rune/internal/llm/gemini"
	"unstable.build/rune/internal/llm/openai"
)

func TestRouter_GetModel_ResolvesAlias(t *testing.T) {
	r := newTestRouter(t)
	ctx := context.Background()
	require.NoError(t, r.SetAlias(ctx, "default", "openai/"+openai.GPT5Dot5, ""))

	got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: "default"})
	require.NoError(t, err)
	assert.Equal(t, ProviderOpenAI, got.Provider)
	assert.Equal(t, openai.GPT5Dot5, got.Name)
}

func TestRouter_SetAlias_RejectsUnknownTarget(t *testing.T) {
	r := newTestRouter(t)
	ctx := context.Background()
	err := r.SetAlias(ctx, "default", "openai/does-not-exist", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not an available model")

	err = r.SetAlias(ctx, "default", "bare-name", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "provider/name form")
}

func TestRouter_RemoveAlias(t *testing.T) {
	r := newTestRouter(t)
	ctx := context.Background()
	require.NoError(t, r.SetAlias(ctx, "default", "openai/"+openai.GPT5Dot5, ""))
	require.NoError(t, r.RemoveAlias(ctx, "default"))
	require.ErrorIs(t, r.RemoveAlias(ctx, "default"), ErrAliasNotFound)
}

func TestRouter_Alias_UnsetReservedFallsBackToFlagship(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	// The key document's server-managed UpdatedAt advances on every add,
	// so the most-recently authenticated provider wins. A short sleep
	// guarantees the millisecond-resolution timestamps differ.
	require.NoError(t, r.store.add(ctx, ProviderAnthropic, "k", "key-a", ""))
	time.Sleep(2 * time.Millisecond)
	require.NoError(t, r.store.add(ctx, ProviderGemini, "k", "key-g", ""))

	for _, name := range []string{llmapi.DefaultModel, "query"} {
		got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: name})
		require.NoError(t, err, name)
		assert.Equal(t, ProviderGemini, got.Provider, name)
		assert.Equal(t, gemini.FlagshipModel(), got.Name, name)
	}

	// Re-authenticate anthropic so it becomes the most recent; the
	// fallback flips.
	time.Sleep(2 * time.Millisecond)
	require.NoError(t, r.store.add(ctx, ProviderAnthropic, "k2", "key-a2", ""))
	got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: llmapi.DefaultModel})
	require.NoError(t, err)
	assert.Equal(t, ProviderAnthropic, got.Provider)
	assert.Equal(t, anthropic.FlagshipModel(), got.Name)
}

func TestRouter_Alias_NoAuthFallsBackToFirstModel(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)

	// With no authenticated provider the reserved alias falls back to a
	// catalog model. The concrete model is not asserted because Models()
	// draws from map-ordered provider catalogs; only that resolution
	// succeeds and yields a provider-qualified entry.
	got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: llmapi.DefaultModel})
	require.NoError(t, err)
	assert.NotEmpty(t, got.Provider)
	assert.NotEmpty(t, got.Name)
}

func TestRouter_Alias_UnknownBareNameStillUnresolved(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	_, err := r.GetModel(ctx, llmapi.ModelEntry{Name: "gpt-5.5"})
	assert.ErrorIs(t, err, llmapi.ErrModelNotFound)
}

func TestRouter_Alias_UnsetReservedDefersToDefault(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	require.NoError(t, r.SetAlias(ctx, llmapi.DefaultModel, "openai/"+openai.GPT5Dot5, ""))

	for _, name := range []string{"query", "compact", "dream", "policy"} {
		got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: name})
		require.NoError(t, err, name)
		assert.Equal(t, ProviderOpenAI, got.Provider, name)
		assert.Equal(t, openai.GPT5Dot5, got.Name, name)
	}
}

func TestRouter_Alias_SetReservedOverridesDefault(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	require.NoError(t, r.SetAlias(ctx, llmapi.DefaultModel, "openai/"+openai.GPT5Dot5, ""))
	require.NoError(t, r.SetAlias(ctx, "compact", "anthropic/"+anthropic.ClaudeOpus4Dot8, ""))

	got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: "compact"})
	require.NoError(t, err)
	assert.Equal(t, ProviderAnthropic, got.Provider)
	assert.Equal(t, anthropic.ClaudeOpus4Dot8, got.Name)
}

func TestRouter_Alias_ExplicitProviderBypassesAlias(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	require.NoError(t, r.SetAlias(ctx, "default", "openai/"+openai.GPT5Dot5, ""))

	// "default" is not a real provider, so a qualified lookup fails
	// rather than resolving the alias.
	_, err := r.GetModel(ctx, llmapi.ModelEntry{Provider: ProviderAnthropic, Name: "default"})
	assert.ErrorIs(t, err, llmapi.ErrModelNotFound)
}

func TestRouterAlias_SearchDefaultsToEmbeddingModel(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	require.NoError(t, r.SetAlias(ctx, llmapi.DefaultModel, "openai/"+openai.GPT5Dot5, ""))

	_, err := r.GetModel(ctx, llmapi.ModelEntry{Name: SearchAlias})
	require.ErrorIs(t, err, llmapi.ErrModelNotFound, "an unset search alias never defers to default")
	assert.Contains(t, err.Error(), "models local download ggml-org/embeddinggemma-2-GGUF:Q8_0")

	seedLocalModel(t, r.LocalRegistry(), searchModel)
	got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: SearchAlias})
	require.NoError(t, err)
	assert.Equal(t, ProviderLocal, got.Provider)
	assert.Equal(t, searchModel, got.Name)
	assert.NotEmpty(t, got.BaseURL, "the canonical local entry points at the weights")

	require.NoError(t, r.SetAlias(ctx, SearchAlias, "openai/"+openai.GPT5Dot5, ""))
	got, err = r.GetModel(ctx, llmapi.ModelEntry{Name: SearchAlias})
	require.NoError(t, err)
	assert.Equal(t, ProviderOpenAI, got.Provider, "a set search alias wins")
}

// newAuthorizerTestRouter is newTestRouter with Bedrock pinned at a closed
// loopback endpoint, so that a stored Bedrock key never reaches AWS.
func newAuthorizerTestRouter(t *testing.T) *Router {
	t.Helper()
	cfg := llm.DefaultConfig()
	cfg.Gemini.APIKey = "test-key"
	cfg.Gemini.BaseURL = "http://127.0.0.1:1"
	cfg.Bedrock.BaseURL = "http://127.0.0.1:1"
	return newRouter(t, cfg, storagestub.NewInMemoryService(), &fakeLocalService{})
}

func TestRouterAlias_AuthorizerSetWins(t *testing.T) {
	ctx := context.Background()
	r := newAuthorizerTestRouter(t)
	require.NoError(t, r.SetAlias(ctx, llmapi.DefaultModel, "openai/"+openai.GPT5Dot5, ""))
	require.NoError(t, r.SetAlias(ctx, AuthorizerAlias, "anthropic/"+anthropic.ClaudeOpus4Dot8, ""))

	got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: AuthorizerAlias})
	require.NoError(t, err)
	assert.Equal(t, ProviderAnthropic, got.Provider)
	assert.Equal(t, anthropic.ClaudeOpus4Dot8, got.Name)
}

func TestRouterAlias_AuthorizerSmallModelOfDefault(t *testing.T) {
	tests := []struct {
		name     string
		setup    func(t *testing.T, r *Router)
		provider string
		model    string
	}{
		{
			name:     "stored openai default",
			setup:    storeDefault(ProviderOpenAI, openai.GPT5Dot5),
			provider: ProviderOpenAI,
			model:    openai.SmallModel(),
		},
		{
			name:     "stored anthropic default",
			setup:    storeDefault(ProviderAnthropic, anthropic.ClaudeOpus4Dot8),
			provider: ProviderAnthropic,
			model:    anthropic.SmallModel(),
		},
		{
			name:     "stored codex default",
			setup:    storeDefault(ProviderCodex, codex.FlagshipModel()),
			provider: ProviderCodex,
			model:    codex.SmallModel(),
		},
		{
			name:     "stored claude default",
			setup:    storeDefault(ProviderClaude, claude.FlagshipModel()),
			provider: ProviderClaude,
			model:    claude.SmallModel(),
		},
		{
			name:     "stored bedrock default",
			setup:    storeDefault(ProviderBedrock, bedrock.FlagshipModel()),
			provider: ProviderBedrock,
			model:    bedrock.SmallModel(),
		},
		{
			name: "stored european bedrock default with a us key",
			setup: func(t *testing.T, r *Router) {
				require.NoError(t, r.store.add(context.Background(), ProviderBedrock, "k", "key", "us-east-1"))
				storeDefault(ProviderBedrock, "eu.anthropic.claude-opus-5-5")(t, r)
			},
			provider: ProviderBedrock,
			model:    "eu.anthropic.claude-haiku-5-5",
		},
		{
			name:     "openai sign-in",
			setup:    addKey(ProviderOpenAI, ""),
			provider: ProviderOpenAI,
			model:    openai.SmallModel(),
		},
		{
			name:     "anthropic sign-in",
			setup:    addKey(ProviderAnthropic, ""),
			provider: ProviderAnthropic,
			model:    anthropic.SmallModel(),
		},
		{
			name: "codex sign-in",
			setup: func(t *testing.T, r *Router) {
				require.NoError(t, codex.SaveCredential(context.Background(), r.storage,
					codex.Credential{AccessToken: "token", LastRefresh: time.Now()}))
			},
			provider: ProviderCodex,
			model:    codex.SmallModel(),
		},
		{
			name: "claude sign-in",
			setup: func(t *testing.T, r *Router) {
				require.NoError(t, claude.SaveCredential(context.Background(), r.storage,
					claude.Credential{AccessToken: "token", LastRefresh: time.Now()}))
			},
			provider: ProviderClaude,
			model:    claude.SmallModel(),
		},
		{
			name:     "bedrock sign-in",
			setup:    addKey(ProviderBedrock, "us-east-1"),
			provider: ProviderBedrock,
			model:    bedrock.SmallModel(),
		},
		{
			name:     "european bedrock sign-in",
			setup:    addKey(ProviderBedrock, "eu-west-1"),
			provider: ProviderBedrock,
			model:    "eu.anthropic.claude-haiku-5-5",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r := newAuthorizerTestRouter(t)
			tt.setup(t, r)

			got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: AuthorizerAlias})
			require.NoError(t, err)
			assert.Equal(t, tt.provider, got.Provider)
			assert.Equal(t, tt.model, got.Name)
			assert.Positive(t, got.ContextWindow)
		})
	}
}

func TestRouterAlias_AuthorizerHasNoDefaultForOtherProviders(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, r *Router)
	}{
		{"stored gemini default", storeDefault(ProviderGemini, gemini.FlagshipModel())},
		{"gemini sign-in", addKey(ProviderGemini, "")},
		{"stored custom default", storeDefault(ProviderCustom, "my-model")},
		{"stored ollama default", storeDefault(ProviderOllama, "llama3")},
		{"stored llamacpp default", storeDefault(ProviderLocal, searchModel)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r := newAuthorizerTestRouter(t)
			tt.setup(t, r)

			_, err := r.GetModel(ctx, llmapi.ModelEntry{Name: AuthorizerAlias})
			require.ErrorIs(t, err, llmapi.ErrModelNotFound)
			assert.Contains(t, err.Error(), "models alias set authorizer <provider/model>")

			_, err = r.CreateCompletion(ctx, llmapi.ModelEntry{Name: AuthorizerAlias}, llmapi.Request{})
			require.ErrorIs(t, err, llmapi.ErrModelNotFound, "never falls back to default")
		})
	}
}

func TestRouterAlias_Effort(t *testing.T) {
	gpt := "openai/" + openai.GPT5Dot5
	tests := []struct {
		name  string
		setup func(t *testing.T, r *Router)
		alias string
		want  llmapi.ReasoningEffort
	}{
		{
			name:  "set with an effort",
			setup: setAlias(llmapi.DefaultModel, gpt, llmapi.ReasoningEffortLow),
			alias: llmapi.DefaultModel,
			want:  llmapi.ReasoningEffortLow,
		},
		{
			name:  "set without an effort runs at high",
			setup: setAlias(llmapi.DefaultModel, gpt, ""),
			alias: llmapi.DefaultModel,
			want:  llmapi.ReasoningEffortHigh,
		},
		{
			name:  "unset default runs at high",
			setup: addKey(ProviderOpenAI, ""),
			alias: llmapi.DefaultModel,
			want:  llmapi.ReasoningEffortHigh,
		},
		{
			name:  "unset reserved alias inherits the effort of default",
			setup: setAlias(llmapi.DefaultModel, gpt, llmapi.ReasoningEffortLow),
			alias: "query",
			want:  llmapi.ReasoningEffortLow,
		},
		{
			name: "set reserved alias overrides default",
			setup: func(t *testing.T, r *Router) {
				setAlias(llmapi.DefaultModel, gpt, llmapi.ReasoningEffortLow)(t, r)
				setAlias("query", gpt, llmapi.ReasoningEffortMedium)(t, r)
			},
			alias: "query",
			want:  llmapi.ReasoningEffortMedium,
		},
		{
			name: "set reserved alias without an effort does not inherit",
			setup: func(t *testing.T, r *Router) {
				setAlias(llmapi.DefaultModel, gpt, llmapi.ReasoningEffortLow)(t, r)
				setAlias("query", gpt, "")(t, r)
			},
			alias: "query",
			want:  llmapi.ReasoningEffortHigh,
		},
		{
			name:  "unset authorizer runs at low",
			setup: setAlias(llmapi.DefaultModel, gpt, llmapi.ReasoningEffortXHigh),
			alias: AuthorizerAlias,
			want:  llmapi.ReasoningEffortLow,
		},
		{
			name:  "set authorizer without an effort runs at low",
			setup: setAlias(AuthorizerAlias, gpt, ""),
			alias: AuthorizerAlias,
			want:  llmapi.ReasoningEffortLow,
		},
		{
			name:  "set authorizer with an effort",
			setup: setAlias(AuthorizerAlias, gpt, llmapi.ReasoningEffortMedium),
			alias: AuthorizerAlias,
			want:  llmapi.ReasoningEffortMedium,
		},
		{
			name:  "set search has no effort",
			setup: setAlias(SearchAlias, gpt, ""),
			alias: SearchAlias,
		},
		{
			name:  "unset search has no effort",
			setup: func(t *testing.T, r *Router) { seedLocalModel(t, r.LocalRegistry(), searchModel) },
			alias: SearchAlias,
		},
		{
			name:  "a model without effort has none",
			setup: storeDefault(ProviderCustom, "my-model"),
			alias: llmapi.DefaultModel,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newAuthorizerTestRouter(t)
			tt.setup(t, r)
			got, err := r.GetModel(context.Background(), llmapi.ModelEntry{Name: tt.alias})
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.ReasoningEffort)
		})
	}
}

func TestRouter_SetAlias_RejectsEffortTheModelDoesNotTake(t *testing.T) {
	ctx := context.Background()
	r := newTestRouter(t)
	r.customCatalog = []llmapi.ModelEntry{{Provider: ProviderCustom, Name: "my-model", ContextWindow: 4096}}
	require.NoError(t, r.SetAlias(ctx, llmapi.DefaultModel, "openai/"+openai.GPT5Dot5, llmapi.ReasoningEffortLow))

	err := r.SetAlias(ctx, llmapi.DefaultModel, "anthropic/"+anthropic.ClaudeOpus4Dot8, llmapi.ReasoningEffortUltra)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `does not take effort "ultra"; use one of low, medium, high`)

	err = r.SetAlias(ctx, llmapi.DefaultModel, "custom/my-model", llmapi.ReasoningEffortHigh)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "custom/my-model takes no reasoning effort")

	err = r.SetAlias(ctx, SearchAlias, "openai/"+openai.GPT5Dot5, llmapi.ReasoningEffortHigh)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `alias "search" takes no reasoning effort`)

	got, err := r.GetModel(ctx, llmapi.ModelEntry{Name: llmapi.DefaultModel})
	require.NoError(t, err)
	assert.Equal(t, openai.GPT5Dot5, got.Name, "a rejected effort leaves the alias as it was")
	assert.Equal(t, llmapi.ReasoningEffortLow, got.ReasoningEffort)
	aliases, err := r.Aliases(ctx)
	require.NoError(t, err)
	assert.NotContains(t, aliases, SearchAlias)
}

func setAlias(name, target string, effort llmapi.ReasoningEffort) func(t *testing.T, r *Router) {
	return func(t *testing.T, r *Router) {
		t.Helper()
		require.NoError(t, r.SetAlias(context.Background(), name, target, effort))
	}
}

func storeDefault(provider, name string) func(t *testing.T, r *Router) {
	return func(t *testing.T, r *Router) {
		t.Helper()
		require.NoError(t, r.aliasStore.set(context.Background(), llmapi.DefaultModel,
			llmapi.ModelEntry{Provider: provider, Name: name, ContextWindow: 1000}))
	}
}

func addKey(provider, region string) func(t *testing.T, r *Router) {
	return func(t *testing.T, r *Router) {
		t.Helper()
		require.NoError(t, r.store.add(context.Background(), provider, "k", "key", region))
	}
}
