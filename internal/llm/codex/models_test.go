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

package codex

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
)

func TestFlagshipModelInCatalog(t *testing.T) {
	_, ok := AvailableModels()[FlagshipModel()]
	assert.True(t, ok, "flagship %q must be in the catalog", FlagshipModel())
	assert.Equal(t, GPT6Dot3Astra, FlagshipModel())
}

func TestSmallModelInCatalog(t *testing.T) {
	_, ok := AvailableModels()[SmallModel()]
	assert.True(t, ok, "small model %q must be in the catalog", SmallModel())
	assert.Equal(t, GPT6Luna, SmallModel())
}

func TestMaxOutputTokens(t *testing.T) {
	tests := []struct {
		model string
		want  int
	}{
		{GPT6Dot1Terra, 0},
		{GPT6Dot2Astra, 0},
		{GPT6Dot2Sol, 0},
		{GPT6Dot1Sol, 0},
		{GPT5Dot6Sol, 0},
		{GPT5Dot6Terra, 0},
		{GPT5Dot6Luna, 0},
		{GPT5Dot5, 0},
		{CodexAutoReview, 0},
		{"unknown-model", 0},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			assert.Equal(t, tt.want, MaxOutputTokens(tt.model))
		})
	}
}

func TestModelEntries(t *testing.T) {
	entries := ModelEntries()
	byName := make(map[string]int, len(entries))
	foundGPT6Dot1Terra := false
	for _, e := range entries {
		byName[e.Name] = e.ContextWindow
		assert.Equal(t, LLMProvider, e.Provider)
		assert.Equal(t, OpenAICompatibleURL, e.BaseURL)
		if e.Name == GPT6Dot1Terra {
			foundGPT6Dot1Terra = true
			assert.Equal(t, LLMProvider, e.Provider)
			assert.Equal(t, OpenAICompatibleURL, e.BaseURL)
		}
	}
	// Catalog names are bare upstream slugs; the router disambiguates
	// duplicates between providers via ModelEntry.Provider.
	_, hasBareGPT56 := byName["gpt-5.6"]
	assert.False(t, hasBareGPT56)
	assert.Equal(t, 872000, byName["gpt-6-astra"])
	assert.Equal(t, 872000, byName["gpt-6.3-astra"])
	assert.Equal(t, 872000, byName["gpt-6.2-astra"])
	assert.Equal(t, 872000, byName["gpt-6.2-sol"])
	assert.Equal(t, 872000, byName["gpt-6.1-sol"])
	assert.Equal(t, 872000, byName["gpt-6-sol"])
	assert.True(t, foundGPT6Dot1Terra)
	assert.Equal(t, 872000, byName[GPT6Dot1Terra])
	assert.Equal(t, 872000, byName["gpt-6-luna"])
	assert.Equal(t, 872000, byName["gpt-5.6-sol"])
	assert.Equal(t, 872000, byName["gpt-5.6-terra"])
	assert.Equal(t, 872000, byName["gpt-5.6-luna"])
	assert.Equal(t, 272000, byName["gpt-5.5"])
	assert.Equal(t, 872000, byName["codex-auto-review"])
	for _, retired := range []string{"gpt-5.4", "gpt-5.4-mini", "gpt-5.3-codex", "gpt-5.2"} {
		_, ok := byName[retired]
		assert.False(t, ok, "upstream retired %s", retired)
	}
}

func TestUpstreamModelName(t *testing.T) {
	// On the rune side the catalog already holds upstream slugs so
	// UpstreamModelName is the identity function.
	assert.Equal(t, "gpt-5.4", UpstreamModelName("gpt-5.4"))
	assert.Equal(t, "unknown", UpstreamModelName("unknown"))
}

func TestSupportsSpeed(t *testing.T) {
	tests := []struct {
		model string
		speed llmapi.Speed
		want  bool
	}{
		{GPT6Dot3Astra, llmapi.SpeedFast, true},
		{GPT6Dot2Astra, llmapi.SpeedFast, true},
		{GPT6Dot1Terra, llmapi.SpeedFast, true},
		{GPT5Dot5, llmapi.SpeedFast, true},
		{CodexAutoReview, llmapi.SpeedFast, true},
		{"gpt-5.4-nano", llmapi.SpeedFast, false},
		{GPT6Dot3Astra, llmapi.SpeedUltrafast, true},
		{GPT6Dot2Astra, llmapi.SpeedUltrafast, true},
		{GPT6Dot2Sol, llmapi.SpeedUltrafast, true},
		{GPT6Astra, llmapi.SpeedUltrafast, true},
		{GPT6Dot1Sol, llmapi.SpeedUltrafast, true},
		{GPT6Dot1Terra, llmapi.SpeedUltrafast, false},
		{GPT5Dot5, llmapi.SpeedUltrafast, false},
		{"unknown", llmapi.SpeedStandard, true},
		{"unknown", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.model+"/"+string(tt.speed), func(t *testing.T) {
			assert.Equal(t, tt.want, SupportsSpeed(tt.model, tt.speed))
		})
	}
}
