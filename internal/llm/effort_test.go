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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/internal/llm/anthropic"
	"unstable.build/rune/internal/llm/openai"
)

func TestSupportedEfforts(t *testing.T) {
	assert.Equal(t,
		[]llmapi.ReasoningEffort{llmapi.ReasoningEffortMedium, llmapi.ReasoningEffortHigh, llmapi.ReasoningEffortXHigh},
		SupportedEfforts(llmapi.ModelEntry{Provider: openai.LLMProvider, Name: openai.GPT5Dot5Pro}))
	assert.Equal(t,
		SupportedEfforts(llmapi.ModelEntry{Provider: anthropic.LLMProvider, Name: anthropic.ClaudeOpus4Dot8}),
		SupportedEfforts(llmapi.ModelEntry{Provider: "claude", Name: anthropic.ClaudeOpus4Dot8}),
		"the claude provider takes the efforts of the Anthropic API")
	assert.Empty(t, SupportedEfforts(llmapi.ModelEntry{Provider: "custom", Name: "my-model"}))
	assert.Empty(t, SupportedEfforts(llmapi.ModelEntry{Provider: "unknown", Name: openai.GPT5Dot5}))
}

func TestEffort(t *testing.T) {
	gpt := llmapi.ModelEntry{Provider: openai.LLMProvider, Name: openai.GPT5Dot5}
	aliased := gpt
	aliased.ReasoningEffort = llmapi.ReasoningEffortLow
	custom := llmapi.ModelEntry{Provider: "custom", Name: "my-model"}

	assert.Equal(t, llmapi.ReasoningEffortMedium, Effort(aliased, llmapi.ReasoningEffortMedium), "explicit wins")
	assert.Equal(t, llmapi.ReasoningEffortLow, Effort(aliased, ""), "then the alias's")
	assert.Equal(t, llmapi.ReasoningEffortHigh, Effort(gpt, ""), "then high")
	assert.Empty(t, Effort(custom, ""), "a model that takes no effort leaves it to the provider")
}
