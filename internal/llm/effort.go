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

package llm

import (
	"slices"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/internal/llm/anthropic"
	"unstable.build/rune/internal/llm/bedrock"
	"unstable.build/rune/internal/llm/claude"
	"unstable.build/rune/internal/llm/codex"
	"unstable.build/rune/internal/llm/gemini"
	"unstable.build/rune/internal/llm/llamaserver"
	"unstable.build/rune/internal/llm/ollama"
	"unstable.build/rune/internal/llm/openai"
)

// EffortLevels lists every reasoning effort some provider accepts, lowest
// first.
var EffortLevels = []llmapi.ReasoningEffort{
	llmapi.ReasoningEffortNone,
	llmapi.ReasoningEffortMinimal,
	llmapi.ReasoningEffortLow,
	llmapi.ReasoningEffortMedium,
	llmapi.ReasoningEffortHigh,
	llmapi.ReasoningEffortXHigh,
	llmapi.ReasoningEffortMax,
	llmapi.ReasoningEffortUltra,
}

// customProvider is the provider of a user-configured OpenAI-compatible
// endpoint.
const customProvider = "custom"

// SupportedEfforts returns the efforts model accepts, lowest first. It is
// empty for a model that takes no reasoning effort.
func SupportedEfforts(model llmapi.ModelEntry) []llmapi.ReasoningEffort {
	normalize := effortNormalizer(model.Provider)
	if normalize == nil {
		return nil
	}
	var out []llmapi.ReasoningEffort
	for _, effort := range EffortLevels {
		if got, warning := normalize(model.Name, string(effort)); got == string(effort) && warning == "" {
			out = append(out, effort)
		}
	}
	return out
}

// SupportsEffort reports whether model accepts effort.
func SupportsEffort(model llmapi.ModelEntry, effort llmapi.ReasoningEffort) bool {
	return effort != "" && slices.Contains(SupportedEfforts(model), effort)
}

// Effort returns the effort a request to model runs at: explicit, else the
// effort of the alias model was resolved from, else high. It is empty when
// none is set and model cannot take high, so the provider decides.
func Effort(model llmapi.ModelEntry, explicit llmapi.ReasoningEffort) llmapi.ReasoningEffort {
	if explicit != "" {
		return explicit
	}
	if model.ReasoningEffort != "" {
		return model.ReasoningEffort
	}
	if SupportsEffort(model, llmapi.ReasoningEffortHigh) {
		return llmapi.ReasoningEffortHigh
	}
	return ""
}

// effortNormalizer returns the function the provider's client checks a
// requested effort with, or nil for a provider that takes none.
func effortNormalizer(provider string) func(model, effort string) (string, string) {
	switch provider {
	case anthropic.LLMProvider, claude.LLMProvider:
		return anthropic.NormalizeEffort
	case gemini.LLMProvider:
		return gemini.NormalizeEffort
	case bedrock.LLMProvider:
		return bedrock.NormalizeEffort
	case openai.LLMProvider, codex.LLMProvider, ollama.LLMProvider, llamaserver.LLMProvider, customProvider:
		// These are served by the OpenAI-compatible client.
		return openai.NormalizeEffort
	default:
		return nil
	}
}
