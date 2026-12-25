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

package anthropic

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
)

func TestFlagshipModelInCatalog(t *testing.T) {
	_, ok := AvailableModels()[FlagshipModel()]
	assert.True(t, ok, "flagship %q must be in the catalog", FlagshipModel())
	assert.Equal(t, ClaudeOpus5Dot5, FlagshipModel())
}

func TestSmallModelInCatalog(t *testing.T) {
	_, ok := AvailableModels()[SmallModel()]
	assert.True(t, ok, "small model %q must be in the catalog", SmallModel())
	assert.Equal(t, ClaudeHaiku5Dot5, SmallModel())
}

func TestClaudeOpus5Dot6Catalog(t *testing.T) {
	assert.Equal(t, 1000000, AvailableModels()[ClaudeOpus5Dot6])
	assert.Equal(t, 128000, MaxOutputTokens(ClaudeOpus5Dot6))
	assert.True(t, SupportsAdaptiveThinking(ClaudeOpus5Dot6))
}

func TestClaudeOpus5Dot5Catalog(t *testing.T) {
	assert.Equal(t, 1000000, AvailableModels()[ClaudeOpus5Dot5])
	assert.Equal(t, 128000, MaxOutputTokens(ClaudeOpus5Dot5))
	assert.True(t, SupportsAdaptiveThinking(ClaudeOpus5Dot5))
}

func TestClaudeSonnet5Dot6Catalog(t *testing.T) {
	assert.Equal(t, 1000000, AvailableModels()[ClaudeSonnet5Dot6])
	assert.Equal(t, 128000, MaxOutputTokens(ClaudeSonnet5Dot6))
	assert.True(t, SupportsAdaptiveThinking(ClaudeSonnet5Dot6))
}

func TestClaudeOpus5Catalog(t *testing.T) {
	assert.Equal(t, 1000000, AvailableModels()[ClaudeOpus5])
	assert.Equal(t, 128000, MaxOutputTokens(ClaudeOpus5))
	assert.True(t, SupportsAdaptiveThinking(ClaudeOpus5))
}

func TestClaudeSonnet5Dot5Catalog(t *testing.T) {
	assert.Equal(t, 1000000, AvailableModels()[ClaudeSonnet5Dot5])
	assert.Equal(t, 128000, MaxOutputTokens(ClaudeSonnet5Dot5))
	assert.True(t, SupportsAdaptiveThinking(ClaudeSonnet5Dot5))
}

func TestClaudeHaiku5Dot5Catalog(t *testing.T) {
	assert.Equal(t, 1000000, AvailableModels()[ClaudeHaiku5Dot5])
	assert.Equal(t, 128000, MaxOutputTokens(ClaudeHaiku5Dot5))
	assert.True(t, SupportsAdaptiveThinking(ClaudeHaiku5Dot5))
}

func TestClaudeSonnet5Catalog(t *testing.T) {
	assert.Equal(t, 1000000, AvailableModels()[ClaudeSonnet5])
	assert.Equal(t, 128000, MaxOutputTokens(ClaudeSonnet5))
	assert.True(t, SupportsAdaptiveThinking(ClaudeSonnet5))
}

func TestClaudeFable5Dot1Catalog(t *testing.T) {
	assert.Equal(t, 1000000, AvailableModels()[ClaudeFable5Dot1])
	assert.Equal(t, 128000, MaxOutputTokens(ClaudeFable5Dot1))
	assert.True(t, SupportsAdaptiveThinking(ClaudeFable5Dot1))
}

func TestClaudeFable5Dot2Catalog(t *testing.T) {
	assert.Equal(t, 1000000, AvailableModels()[ClaudeFable5Dot2])
	assert.Equal(t, 128000, MaxOutputTokens(ClaudeFable5Dot2))
	assert.True(t, SupportsAdaptiveThinking(ClaudeFable5Dot2))
}

func TestMaxOutputTokens(t *testing.T) {
	tests := []struct {
		model string
		want  int
	}{
		{ClaudeOpus5, 128000},
		{ClaudeOpus5Dot6, 128000},
		{ClaudeOpus5Dot5, 128000},
		{ClaudeSonnet5Dot6, 128000},
		{ClaudeSonnet5Dot5, 128000},
		{ClaudeHaiku5Dot5, 128000},
		{ClaudeSonnet5, 128000},
		{ClaudeFable5Dot2, 128000},
		{ClaudeFable5Dot1, 128000},
		{ClaudeFable5, 128000},
		{ClaudeSonnet4Dot6, 128000},
		{ClaudeOpus4Dot5, 64000},
		{ClaudeHaiku4Dot5, 64000},
		{"unknown-model", 0},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			assert.Equal(t, tt.want, MaxOutputTokens(tt.model))
		})
	}
}

func TestRetiredModelsNotInCatalog(t *testing.T) {
	retired := []string{
		"claude-sonnet-4-5", "claude-opus-4-1", "claude-sonnet-4-0", "claude-opus-4-0",
		"claude-3-opus", "claude-3-sonnet", "claude-3-haiku",
	}
	avail := AvailableModels()
	for _, model := range retired {
		t.Run(model, func(t *testing.T) {
			_, ok := avail[model]
			assert.False(t, ok)
			assert.Zero(t, MaxOutputTokens(model))
		})
	}
}

func TestSupportsEffort(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		{ClaudeOpus5, true},
		{ClaudeOpus5Dot6, true},
		{ClaudeOpus5Dot5, true},
		{ClaudeSonnet5Dot6, true},
		{ClaudeSonnet5Dot5, true},
		{ClaudeHaiku5Dot5, true},
		{ClaudeSonnet5, true},
		{ClaudeOpus4Dot7, true},
		{ClaudeOpus4Dot6, true},
		{ClaudeSonnet4Dot6, true},
		{ClaudeHaiku4Dot5, true},
		{ClaudeOpus4Dot5, true},
		{"claude-3-opus", false},
		{"claude-3-haiku", false},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			assert.Equal(t, tt.want, SupportsEffort(tt.model))
		})
	}
}

func TestSupportsAdaptiveThinking(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		{ClaudeOpus5, true},
		{ClaudeOpus5Dot6, true},
		{ClaudeOpus5Dot5, true},
		{ClaudeSonnet5Dot6, true},
		{ClaudeSonnet5Dot5, true},
		{ClaudeHaiku5Dot5, true},
		{ClaudeSonnet5, true},
		{ClaudeFable5Dot2, true},
		{ClaudeFable5Dot1, true},
		{ClaudeOpus4Dot6, true},
		{ClaudeSonnet4Dot6, true},
		{ClaudeHaiku4Dot5, false},
		{ClaudeOpus4Dot5, false},
		{"claude-3-opus", false},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			assert.Equal(t, tt.want, SupportsAdaptiveThinking(tt.model))
		})
	}
}

func TestSupportsSpeed(t *testing.T) {
	tests := []struct {
		model string
		speed llmapi.Speed
		want  bool
	}{
		{ClaudeFable5Dot2, llmapi.SpeedFast, true},
		{ClaudeOpus5Dot5, llmapi.SpeedFast, true},
		{ClaudeOpus5Dot6, llmapi.SpeedFast, false},
		{ClaudeOpus5Dot6, llmapi.SpeedStandard, true},
		{ClaudeOpus5, llmapi.SpeedFast, true},
		{ClaudeSonnet5Dot5, llmapi.SpeedFast, false},
		{ClaudeSonnet5Dot6, llmapi.SpeedFast, false},
		{ClaudeOpus4Dot8, llmapi.SpeedFast, false},
		{ClaudeOpus5Dot5, llmapi.SpeedUltrafast, false},
		{ClaudeSonnet5Dot5, llmapi.SpeedStandard, true},
		{ClaudeSonnet5Dot5, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.model+"/"+string(tt.speed), func(t *testing.T) {
			assert.Equal(t, tt.want, SupportsSpeed(tt.model, tt.speed))
		})
	}
}

func TestNormalizeEffort(t *testing.T) {
	tests := []struct {
		name       string
		model      string
		effort     string
		wantEffort string
		wantWarn   bool
	}{
		// Empty effort always passes through.
		{"empty effort", ClaudeOpus4Dot6, "", "", false},

		// Claude 3 models: effort is dropped with warning.
		{"claude-3 opus with high", "claude-3-opus", "high", "", true},
		{"claude-3 haiku with medium", "claude-3-haiku", "medium", "", true},

		// Claude 4.5: low/medium/high are supported.
		{"opus-4.5 low", ClaudeOpus4Dot5, "low", "low", false},
		{"opus-4.5 medium", ClaudeOpus4Dot5, "medium", "medium", false},
		{"opus-4.5 high", ClaudeOpus4Dot5, "high", "high", false},
		{"haiku-4.5 medium", ClaudeHaiku4Dot5, "medium", "medium", false},

		// Claude 4.5: unsupported levels are dropped with warning.
		{"opus-4.5 none", ClaudeOpus4Dot5, "none", "", true},
		{"opus-4.5 minimal", ClaudeOpus4Dot5, "minimal", "", true},
		{"opus-4.5 xhigh", ClaudeOpus4Dot5, "xhigh", "", true},
		{"opus-4.5 max", ClaudeOpus4Dot5, "max", "", true},
		{"haiku-4.5 max", ClaudeHaiku4Dot5, "max", "", true},

		// Claude 4.6+: low/medium/high/xhigh/max are all supported.
		{"opus-4.6 low", ClaudeOpus4Dot6, "low", "low", false},
		{"opus-4.6 medium", ClaudeOpus4Dot6, "medium", "medium", false},
		{"opus-4.6 high", ClaudeOpus4Dot6, "high", "high", false},
		{"opus-4.6 xhigh", ClaudeOpus4Dot6, "xhigh", "xhigh", false},
		{"opus-4.6 max", ClaudeOpus4Dot6, "max", "max", false},
		{"opus-4.7 low", ClaudeOpus4Dot7, "low", "low", false},
		{"opus-4.7 medium", ClaudeOpus4Dot7, "medium", "medium", false},
		{"opus-4.7 high", ClaudeOpus4Dot7, "high", "high", false},
		{"opus-4.7 xhigh", ClaudeOpus4Dot7, "xhigh", "xhigh", false},
		{"opus-4.7 max", ClaudeOpus4Dot7, "max", "max", false},
		{"opus-4.8 low", ClaudeOpus4Dot8, "low", "low", false},
		{"opus-4.8 high", ClaudeOpus4Dot8, "high", "high", false},
		{"opus-4.8 xhigh", ClaudeOpus4Dot8, "xhigh", "xhigh", false},
		{"opus-4.8 max", ClaudeOpus4Dot8, "max", "max", false},
		{"sonnet-4.6 max", ClaudeSonnet4Dot6, "max", "max", false},
		{"sonnet-4.6 xhigh", ClaudeSonnet4Dot6, "xhigh", "xhigh", false},
		{"fable-5 low", ClaudeFable5, "low", "low", false},
		{"fable-5 high", ClaudeFable5, "high", "high", false},
		{"fable-5 xhigh", ClaudeFable5, "xhigh", "xhigh", false},
		{"fable-5 max", ClaudeFable5, "max", "max", false},
		{"fable-5.1 xhigh", ClaudeFable5Dot1, "xhigh", "xhigh", false},
		{"fable-5.1 max", ClaudeFable5Dot1, "max", "max", false},
		{"fable-5.2 low", ClaudeFable5Dot2, "low", "low", false},
		{"fable-5.2 medium", ClaudeFable5Dot2, "medium", "medium", false},
		{"fable-5.2 high", ClaudeFable5Dot2, "high", "high", false},
		{"fable-5.2 xhigh", ClaudeFable5Dot2, "xhigh", "xhigh", false},
		{"fable-5.2 max", ClaudeFable5Dot2, "max", "max", false},
		{"fable-5.2 none", ClaudeFable5Dot2, "none", "", true},
		{"opus-5 low", ClaudeOpus5, "low", "low", false},
		{"opus-5 medium", ClaudeOpus5, "medium", "medium", false},
		{"opus-5 high", ClaudeOpus5, "high", "high", false},
		{"opus-5 xhigh", ClaudeOpus5, "xhigh", "xhigh", false},
		{"opus-5 max", ClaudeOpus5, "max", "max", false},
		{"opus-5.5 low", ClaudeOpus5Dot5, "low", "low", false},
		{"opus-5.5 medium", ClaudeOpus5Dot5, "medium", "medium", false},
		{"opus-5.5 high", ClaudeOpus5Dot5, "high", "high", false},
		{"opus-5.5 xhigh", ClaudeOpus5Dot5, "xhigh", "xhigh", false},
		{"opus-5.5 max", ClaudeOpus5Dot5, "max", "max", false},
		{"opus-5.5 none", ClaudeOpus5Dot5, "none", "", true},
		{"sonnet-5 low", ClaudeSonnet5, "low", "low", false},
		{"sonnet-5 medium", ClaudeSonnet5, "medium", "medium", false},
		{"sonnet-5 high", ClaudeSonnet5, "high", "high", false},
		{"sonnet-5 xhigh", ClaudeSonnet5, "xhigh", "xhigh", false},
		{"sonnet-5 max", ClaudeSonnet5, "max", "max", false},
		{"sonnet-5.5 low", ClaudeSonnet5Dot5, "low", "low", false},
		{"sonnet-5.5 medium", ClaudeSonnet5Dot5, "medium", "medium", false},
		{"sonnet-5.5 high", ClaudeSonnet5Dot5, "high", "high", false},
		{"sonnet-5.5 xhigh", ClaudeSonnet5Dot5, "xhigh", "xhigh", false},
		{"sonnet-5.5 max", ClaudeSonnet5Dot5, "max", "max", false},
		{"sonnet-5.5 none", ClaudeSonnet5Dot5, "none", "", true},
		{"haiku-5.5 low", ClaudeHaiku5Dot5, "low", "low", false},
		{"haiku-5.5 medium", ClaudeHaiku5Dot5, "medium", "medium", false},
		{"haiku-5.5 high", ClaudeHaiku5Dot5, "high", "high", false},
		{"haiku-5.5 xhigh", ClaudeHaiku5Dot5, "xhigh", "xhigh", false},
		{"haiku-5.5 max", ClaudeHaiku5Dot5, "max", "max", false},
		{"haiku-5.5 none", ClaudeHaiku5Dot5, "none", "", true},

		// Claude 4.6: unsupported levels are dropped with warning.
		{"opus-4.6 none", ClaudeOpus4Dot6, "none", "", true},
		{"opus-4.6 minimal", ClaudeOpus4Dot6, "minimal", "", true},
		{"sonnet-4.6 none", ClaudeSonnet4Dot6, "none", "", true},
		{"sonnet-4.7 none", ClaudeOpus4Dot7, "none", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			normalized, warning := NormalizeEffort(tt.model, tt.effort)
			assert.Equal(t, tt.wantEffort, normalized)
			if tt.wantWarn {
				assert.NotEmpty(t, warning, "expected a warning")
				assert.Contains(t, warning, tt.model)
				assert.Contains(t, warning, tt.effort)
			} else {
				assert.Empty(t, warning, "expected no warning")
			}
		})
	}
}
