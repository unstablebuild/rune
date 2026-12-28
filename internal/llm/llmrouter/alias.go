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
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/internal/llm"
	"unstable.build/rune/internal/llm/anthropic"
	"unstable.build/rune/internal/llm/bedrock"
	"unstable.build/rune/internal/llm/claude"
	"unstable.build/rune/internal/llm/codex"
	"unstable.build/rune/internal/llm/gemini"
	"unstable.build/rune/internal/llm/openai"
)

// SearchAlias is the alias of the model that answers Search. Unset, it
// is the configured local embedding model.
const SearchAlias = "search"

// AuthorizerAlias is the alias of the model that decides whether an
// agent's command may run without asking the user. Unset, it is the small
// model of the provider behind `default`, and an error wrapping
// llmapi.ErrModelNotFound for providers without one. It never falls back
// to `default` itself.
const AuthorizerAlias = "authorizer"

// reservedAliasNames are the alias names the router recognizes even when
// unset. An unset reserved alias other than `default`, `search` and
// `authorizer` resolves to whatever `default` resolves to; `default`
// itself falls back to the latest authenticated provider's flagship model.
var reservedAliasNames = []string{
	llmapi.DefaultModel,
	"query",
	"compact",
	"dream",
	"policy",
	SearchAlias,
	AuthorizerAlias,
}

var reservedAliases = func() map[string]bool {
	m := make(map[string]bool, len(reservedAliasNames))
	for _, name := range reservedAliasNames {
		m[name] = true
	}
	return m
}()

// ReservedAliasNames returns the alias names the router resolves even
// when unset. The first element is always llmapi.DefaultModel.
func ReservedAliasNames() []string {
	return slices.Clone(reservedAliasNames)
}

func (r *Router) resolveAlias(
	ctx context.Context, model llmapi.ModelEntry,
) (llmapi.ModelEntry, bool, error) {
	if model.Provider != "" || model.Name == "" {
		return llmapi.ModelEntry{}, false, nil
	}
	entry, ok, err := r.aliasStore.get(ctx, model.Name)
	if err != nil {
		return llmapi.ModelEntry{}, false, err
	}
	if ok {
		return withAliasEffort(entry, model.Name), true, nil
	}
	if !reservedAliases[model.Name] {
		return llmapi.ModelEntry{}, false, nil
	}
	if model.Name == SearchAlias {
		// Searching needs an embedding model, which `default` never is.
		entry, err := r.search.EmbeddingModel(ctx)
		if err != nil {
			return llmapi.ModelEntry{}, false, err
		}
		return entry, true, nil
	}
	if model.Name == AuthorizerAlias {
		entry, err := r.authorizerModel(ctx)
		if err != nil {
			return llmapi.ModelEntry{}, false, err
		}
		return withAliasEffort(entry, AuthorizerAlias), true, nil
	}
	// An unset reserved alias other than `default` defers to `default`,
	// which is the single knob users set, effort included; only `default`
	// itself falls back to the latest authenticated provider's flagship.
	if model.Name != llmapi.DefaultModel {
		return r.resolveAlias(ctx, llmapi.ModelEntry{Name: llmapi.DefaultModel})
	}
	if entry, found := r.latestAuthenticatedFlagship(ctx); found {
		return withAliasEffort(entry, llmapi.DefaultModel), true, nil
	}
	return llmapi.ModelEntry{}, false, nil
}

// AliasDefaultEffort is the effort the requests of alias run at when its
// model takes one and the alias sets none: low for AuthorizerAlias, whose
// answers are short and hold up a command, none for SearchAlias, which
// embeds, and high for every other alias.
func AliasDefaultEffort(alias string) llmapi.ReasoningEffort {
	switch alias {
	case SearchAlias:
		return ""
	case AuthorizerAlias:
		return llmapi.ReasoningEffortLow
	default:
		return llmapi.ReasoningEffortHigh
	}
}

// withAliasEffort gives entry, which alias resolved to, the alias's default
// effort when it sets none and its model takes that effort.
func withAliasEffort(entry llmapi.ModelEntry, alias string) llmapi.ModelEntry {
	if entry.ReasoningEffort != "" {
		return entry
	}
	if effort := AliasDefaultEffort(alias); llm.SupportsEffort(entry, effort) {
		entry.ReasoningEffort = effort
	}
	return entry
}

// authorizerModel resolves an unset AuthorizerAlias. The provider is taken
// from `default` before any catalog lookup, because with a Bedrock key
// outside the US the flagship that an unset `default` names is not found.
func (r *Router) authorizerModel(ctx context.Context) (llmapi.ModelEntry, error) {
	provider, defaultName, err := r.defaultProvider(ctx)
	if err != nil {
		return llmapi.ModelEntry{}, err
	}
	var small string
	switch provider {
	case ProviderOpenAI:
		small = openai.SmallModel()
	case ProviderCodex:
		small = codex.SmallModel()
	case ProviderAnthropic:
		small = anthropic.SmallModel()
	case ProviderClaude:
		small = claude.SmallModel()
	case ProviderBedrock:
		return r.bedrockSmallModel(ctx, defaultName), nil
	default:
		return llmapi.ModelEntry{}, fmt.Errorf(
			"%w: provider %q has no model for alias %q; run `models alias set %s <provider/model> [effort]`",
			llmapi.ErrModelNotFound, provider, AuthorizerAlias, AuthorizerAlias)
	}
	entry, err := r.GetModel(ctx, llmapi.ModelEntry{Provider: provider, Name: small})
	if err != nil {
		return llmapi.ModelEntry{}, fmt.Errorf("llmrouter: alias %q: %s/%s: %w", AuthorizerAlias, provider, small, err)
	}
	return entry, nil
}

// defaultProvider returns the provider of the stored `default`, and the
// model it names, or else the provider `default` falls back to.
func (r *Router) defaultProvider(ctx context.Context) (provider, model string, err error) {
	entry, ok, err := r.aliasStore.get(ctx, llmapi.DefaultModel)
	if err != nil {
		return "", "", err
	}
	if ok {
		return entry.Provider, entry.Name, nil
	}
	if provider, ok := r.latestAuthenticatedProvider(ctx); ok {
		return provider, "", nil
	}
	if entry, ok := r.firstModel(ctx); ok {
		return entry.Provider, "", nil
	}
	return "", "", fmt.Errorf(
		"%w: no provider for alias %q; run `models alias set %s <provider/model> [effort]`",
		llmapi.ErrModelNotFound, AuthorizerAlias, AuthorizerAlias)
}

// bedrockSmallModel builds the entry without a catalog lookup: the static
// catalog only names US profiles, and a cancelled live listing would be
// cached as a failure.
func (r *Router) bedrockSmallModel(ctx context.Context, defaultName string) llmapi.ModelEntry {
	_, region, err := r.store.activeWithRegion(ctx, ProviderBedrock)
	if err != nil {
		region = ""
	}
	return llmapi.ModelEntry{
		Name:          bedrock.SmallModelFor(defaultName, region),
		Provider:      ProviderBedrock,
		ContextWindow: bedrock.AvailableModels()[bedrock.SmallModel()],
	}
}

func flagshipFor(provider string) (string, bool) {
	switch provider {
	case ProviderOpenAI:
		return openai.FlagshipModel(), true
	case ProviderAnthropic:
		return anthropic.FlagshipModel(), true
	case ProviderGemini:
		return gemini.FlagshipModel(), true
	case ProviderBedrock:
		return bedrock.FlagshipModel(), true
	case ProviderCodex:
		return codex.FlagshipModel(), true
	case ProviderClaude:
		return claude.FlagshipModel(), true
	default:
		return "", false
	}
}

func (r *Router) latestAuthenticatedFlagship(ctx context.Context) (llmapi.ModelEntry, bool) {
	if provider, ok := r.latestAuthenticatedProvider(ctx); ok {
		if name, ok := flagshipFor(provider); ok {
			if entry, err := r.GetModel(ctx, llmapi.ModelEntry{Provider: provider, Name: name}); err == nil {
				return entry, true
			}
		}
	}
	return r.firstModel(ctx)
}

// latestAuthenticatedProvider returns the hosted provider the user signed
// in to most recently.
func (r *Router) latestAuthenticatedProvider(ctx context.Context) (string, bool) {
	type candidate struct {
		provider string
		authAt   time.Time
	}
	order := []string{
		ProviderOpenAI,
		ProviderAnthropic,
		ProviderGemini,
		ProviderBedrock,
		ProviderCodex,
		ProviderClaude,
	}
	var best *candidate
	consider := func(provider string, at time.Time, ok bool) {
		if !ok {
			return
		}
		if best == nil || at.After(best.authAt) {
			best = &candidate{provider: provider, authAt: at}
		}
	}
	for _, provider := range order {
		switch provider {
		case ProviderOpenAI, ProviderAnthropic, ProviderGemini, ProviderBedrock:
			at, ok, err := r.store.activeUpdatedAt(ctx, provider)
			if err != nil {
				continue
			}
			consider(provider, at, ok)
		case ProviderCodex:
			if st, err := codex.Status(ctx, r.storage); err == nil && st.Authenticated {
				consider(provider, st.LastRefresh, true)
			}
		case ProviderClaude:
			if st, err := claude.Status(ctx, r.storage); err == nil && st.Authenticated {
				consider(provider, st.LastRefresh, true)
			}
		}
	}
	if best == nil {
		return "", false
	}
	return best.provider, true
}

func (r *Router) firstModel(ctx context.Context) (llmapi.ModelEntry, bool) {
	it := r.Models()
	defer func() { _ = it.Close() }()
	entry, ok := it.Next(ctx)
	return entry, ok
}

// SetAlias resolves target and stores the canonical entry as name's
// resolution, with the reasoning effort its requests run at when they set
// none. target must be a `provider/name` string. An empty effort leaves it
// to AliasDefaultEffort; one the model does not take is an error, and the
// alias is left as it was.
func (r *Router) SetAlias(ctx context.Context, name, target string, effort llmapi.ReasoningEffort) error {
	provider, modelName, ok := strings.Cut(target, "/")
	if !ok || provider == "" || modelName == "" {
		return fmt.Errorf("llmrouter: alias target %q must be in provider/name form", target)
	}
	entry, err := r.GetModel(ctx, llmapi.ModelEntry{Provider: provider, Name: modelName})
	if err != nil {
		if errors.Is(err, llmapi.ErrModelNotFound) {
			return fmt.Errorf("llmrouter: alias target %q is not an available model", target)
		}
		return err
	}
	if effort != "" {
		if err := checkAliasEffort(name, entry, effort); err != nil {
			return err
		}
	}
	entry.ReasoningEffort = effort
	return r.aliasStore.set(ctx, name, entry)
}

func checkAliasEffort(name string, entry llmapi.ModelEntry, effort llmapi.ReasoningEffort) error {
	if name == SearchAlias {
		return fmt.Errorf("llmrouter: alias %q takes no reasoning effort", name)
	}
	supported := llm.SupportedEfforts(entry)
	if slices.Contains(supported, effort) {
		return nil
	}
	target := entry.Provider + "/" + entry.Name
	if len(supported) == 0 {
		return fmt.Errorf("llmrouter: %s takes no reasoning effort", target)
	}
	levels := make([]string, len(supported))
	for i, e := range supported {
		levels[i] = string(e)
	}
	return fmt.Errorf("llmrouter: %s does not take effort %q; use one of %s",
		target, effort, strings.Join(levels, ", "))
}

// RemoveAlias deletes a named alias. It returns ErrAliasNotFound when
// the alias is not set.
func (r *Router) RemoveAlias(ctx context.Context, name string) error {
	return r.aliasStore.remove(ctx, name)
}

// Aliases returns a copy of every stored alias mapping to its resolved
// model entry.
func (r *Router) Aliases(ctx context.Context) (map[string]llmapi.ModelEntry, error) {
	return r.aliasStore.all(ctx)
}
