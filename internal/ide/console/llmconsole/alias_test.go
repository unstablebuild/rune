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

package llmconsole

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/llm"
	"unstable.build/rune/internal/llm/gemini"
	"unstable.build/rune/internal/llm/llmrouter"
	"unstable.build/rune/internal/llm/llmsearch"
	"unstable.build/rune/internal/llm/openai"
)

func TestAliasSetAndList(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))

	_, err := h.HandleCommand(ctx,
		repl.Command{Name: "alias", Args: []string{"set", "default", "openai/" + openai.GPT5Dot5}}, nil)
	require.NoError(t, err)

	stored, err := h.router.Aliases(ctx)
	require.NoError(t, err)
	assert.Equal(t, openai.GPT5Dot5, stored["default"].Name)
	assert.Equal(t, "openai", stored["default"].Provider)
}

func TestAliasBareSetForm(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))

	_, err := h.HandleCommand(ctx,
		repl.Command{Name: "alias", Args: []string{"default", "openai/" + openai.GPT5Dot5}}, nil)
	require.NoError(t, err)

	stored, err := h.router.Aliases(ctx)
	require.NoError(t, err)
	assert.Equal(t, openai.GPT5Dot5, stored["default"].Name)
	assert.Equal(t, "openai", stored["default"].Provider)
}

func TestAliasSetEffort(t *testing.T) {
	gpt := "openai/" + openai.GPT5Dot5
	for _, tt := range []struct {
		name    string
		args    []string
		want    llmapi.ReasoningEffort
		wantErr string
	}{
		{
			name: "set",
			args: []string{"set", "query", gpt, "low"},
			want: llmapi.ReasoningEffortLow,
		},
		{
			name: "bare form",
			args: []string{"query", gpt, "medium"},
			want: llmapi.ReasoningEffortMedium,
		},
		{
			name: "without an effort",
			args: []string{"set", "query", gpt},
		},
		{
			name:    "an effort the model does not take",
			args:    []string{"set", "query", gpt, "turbo"},
			wantErr: `does not take effort "turbo"; use one of`,
		},
		{
			name:    "too many arguments",
			args:    []string{"set", "query", gpt, "low", "extra"},
			wantErr: "usage: models alias set <name> <provider/name> [effort]",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			h := newAliasHandler(newRouterForTest(t))
			require.NoError(t, h.router.SetAlias(ctx, "query", gpt, llmapi.ReasoningEffortXHigh))

			_, err := h.HandleCommand(ctx, repl.Command{Name: "alias", Args: tt.args}, nil)
			stored, storedErr := h.router.Aliases(ctx)
			require.NoError(t, storedErr)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Equal(t, llmapi.ReasoningEffortXHigh, stored["query"].ReasoningEffort,
					"a rejected set leaves the alias as it was")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, stored["query"].ReasoningEffort)
		})
	}
}

func TestAliasListShowsEffort(t *testing.T) {
	ctx := context.Background()
	gpt := "openai/" + openai.GPT5Dot5
	h := newAliasHandler(newRouterForTest(t))
	require.NoError(t, h.router.SetAlias(ctx, llmapi.DefaultModel, gpt, llmapi.ReasoningEffortLow))
	require.NoError(t, h.router.SetAlias(ctx, "fast", gpt, ""))
	require.NoError(t, h.router.SetAlias(ctx, llmrouter.SearchAlias, gpt, ""))
	stored, err := h.router.Aliases(ctx)
	require.NoError(t, err)

	for _, tt := range []struct {
		name string
		want string
	}{
		{llmapi.DefaultModel, "- **default** → `openai/gpt-5.5`, effort **low**\n"},
		{"fast", "- **fast** → `openai/gpt-5.5`, effort **high** *(default)*\n"},
		{"query", "- **query** → `openai/gpt-5.5` *(auto)*, effort **low** *(from default)*\n"},
		{
			llmrouter.AuthorizerAlias,
			"- **authorizer** → `openai/" + openai.SmallModel() + "` *(auto)*, effort **low** *(default)*\n",
		},
		{llmrouter.SearchAlias, "- **search** → `openai/gpt-5.5`\n"},
	} {
		entry, ok := stored[tt.name]
		assert.Equal(t, tt.want, h.formatAlias(ctx, tt.name, entry, ok), tt.name)
	}
}

func TestAliasCompleteEfforts(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))
	pro := "openai/" + openai.GPT5Dot5Pro
	for _, tt := range []struct {
		name string
		args []string
		want []string
	}{
		{"set", []string{"set", "query", pro, ""}, []string{"medium", "high", "xhigh"}},
		{"prefix", []string{"set", "query", pro, "x"}, []string{"xhigh"}},
		{"bare form", []string{"query", pro, ""}, []string{"medium", "high", "xhigh"}},
		{"search takes none", []string{"set", llmrouter.SearchAlias, pro, ""}, nil},
		{"unknown model", []string{"set", "query", "openai/nope", ""}, nil},
	} {
		it, err := h.Complete(ctx, "alias", tt.args)
		require.NoError(t, err, tt.name)
		got, err := iterator.ToSlice(ctx, it)
		require.NoError(t, err, tt.name)
		if tt.want == nil {
			assert.Empty(t, got, tt.name)
		} else {
			assert.Equal(t, tt.want, got, tt.name)
		}
	}
}

func TestAliasSetRejectsUnknownTarget(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))
	_, err := h.HandleCommand(ctx,
		repl.Command{Name: "alias", Args: []string{"set", "default", "openai/nope"}}, nil)
	require.Error(t, err)
}

func TestAliasRemove(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))
	require.NoError(t, h.router.SetAlias(ctx, "default", "openai/"+openai.GPT5Dot5, ""))

	_, err := h.HandleCommand(ctx,
		repl.Command{Name: "alias", Args: []string{"remove", "default"}}, nil)
	require.NoError(t, err)

	stored, err := h.router.Aliases(ctx)
	require.NoError(t, err)
	assert.NotContains(t, stored, "default")
}

func TestAliasRemoveUnsetErrors(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))
	_, err := h.HandleCommand(ctx,
		repl.Command{Name: "alias", Args: []string{"remove", "default"}}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not set")
}

func TestAliasListShowsReservedNames(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))
	it, err := h.HandleCommand(ctx, repl.Command{Name: "alias", Args: nil}, nil)
	require.NoError(t, err)
	v, ok := it.Next(ctx)
	require.True(t, ok)
	require.NotNil(t, v)
}

func TestAliasCompleteTopLevel(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))
	it, err := h.Complete(ctx, "alias", nil)
	require.NoError(t, err)
	names, err := iterator.ToSlice(ctx, it)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"list", "set", "remove"}, names)
}

func TestAliasCompleteNames(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))
	require.NoError(t, h.router.SetAlias(ctx, "fast", "openai/"+openai.GPT5Dot5, ""))

	it, err := h.Complete(ctx, "alias", []string{"remove", ""})
	require.NoError(t, err)
	names, err := iterator.ToSlice(ctx, it)
	require.NoError(t, err)
	assert.Contains(t, names, "default")
	assert.Contains(t, names, "query")
	assert.Contains(t, names, "compact")
	assert.Contains(t, names, "dream")
	assert.Contains(t, names, "policy")
	assert.Contains(t, names, "authorizer")
	assert.Contains(t, names, "fast")
}

func TestAliasListAuthorizerUnsetForGeminiDefault(t *testing.T) {
	ctx := context.Background()
	cfg := llm.DefaultConfig()
	// Keep the Bedrock listing that precedes Gemini's off the network.
	cfg.Bedrock.BaseURL = "http://127.0.0.1:1"
	reg := newRegistryForTest(t)
	search := llmsearch.New(llmsearch.DefaultConfig(), llmsearch.NewFakeEmbedderFactory(), reg, nopCloser{})
	router := llmrouter.New(cfg, reg, storagestub.NewInMemoryService(), fakeLocalBackend{}, search)
	t.Cleanup(func() { _ = router.Close() })
	h := newAliasHandler(router)
	require.NoError(t, router.SetAlias(ctx, llmapi.DefaultModel, "gemini/"+gemini.FlagshipModel(), ""))

	assert.Equal(t, "- **authorizer** → *(unset)*\n",
		h.formatAlias(ctx, llmrouter.AuthorizerAlias, llmapi.ModelEntry{}, false))
}

func TestAliasCompleteSetModelTargets(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))

	it, err := h.Complete(ctx, "alias", []string{"set", "default", ""})
	require.NoError(t, err)
	names, err := iterator.ToSlice(ctx, it)
	require.NoError(t, err)
	assert.Contains(t, names, "openai/"+openai.GPT5Dot5)
	for _, n := range names {
		assert.Contains(t, n, "/", "target completions must be provider/model qualified")
	}
}

func TestAliasCompleteSetModelTargetsFiltersByPrefix(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))

	it, err := h.Complete(ctx, "alias", []string{"set", "default", "openai/"})
	require.NoError(t, err)
	names, err := iterator.ToSlice(ctx, it)
	require.NoError(t, err)
	require.NotEmpty(t, names)
	for _, n := range names {
		assert.True(t, strings.HasPrefix(n, "openai/"), "got %q", n)
	}
}

func TestAliasCompleteBareFormModelTargets(t *testing.T) {
	ctx := context.Background()
	h := newAliasHandler(newRouterForTest(t))

	it, err := h.Complete(ctx, "alias", []string{"default", ""})
	require.NoError(t, err)
	names, err := iterator.ToSlice(ctx, it)
	require.NoError(t, err)
	assert.Contains(t, names, "openai/"+openai.GPT5Dot5)
}

func TestAliasDispatchThroughParentHandler(t *testing.T) {
	ctx := context.Background()
	h := newHandlerForTest(t)

	_, err := h.HandleCommand(ctx,
		repl.Command{Name: "models", Args: []string{"alias", "set", "default", "openai/" + openai.GPT5Dot5}}, nil)
	require.NoError(t, err)

	it, err := h.Complete(ctx, "models", []string{""})
	require.NoError(t, err)
	names, err := iterator.ToSlice(ctx, it)
	require.NoError(t, err)
	assert.Contains(t, names, "alias")
}
