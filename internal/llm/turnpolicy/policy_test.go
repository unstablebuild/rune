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

package turnpolicy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
)

func TestDefaultShouldCompact(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ratio float64
		s     State
		want  bool
	}{
		{"below the default ratio", 0, State{CtxTokens: 849, Window: 1000}, false},
		{"at the default ratio", 0, State{CtxTokens: 850, Window: 1000}, true},
		{"configured ratio", 0.5, State{CtxTokens: 500, Window: 1000}, true},
		{"below the configured ratio", 0.5, State{CtxTokens: 499, Window: 1000}, false},
		{"once per run", 0, State{CtxTokens: 990, Window: 1000, CompactionsThisRun: 1}, false},
		{"unknown window", 0, State{CtxTokens: 990}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Default{Ratio: tc.ratio}.ShouldCompact(tc.s))
		})
	}
}

func TestDefaultDecisions(t *testing.T) {
	d := Default{Effort: llmapi.ReasoningEffortHigh}
	s := State{CtxTokens: 100, Window: 1000, StopRefusals: 5}
	assert.Empty(t, d.Start(s))
	assert.Empty(t, d.SummaryFocus(s))
	assert.Empty(t, d.StopNote(s))
	assert.Equal(t, llmapi.ReasoningEffortHigh, d.ChooseEffort(s))
	assert.True(t, d.AllowStop(s))
	assert.False(t, d.Revise(s))
	action, tokens := d.OutputAction(Output{Tokens: DefaultOutputTokens}, s)
	assert.Equal(t, OutputKeep, action)
	assert.Zero(t, tokens)
	action, tokens = d.OutputAction(Output{Tokens: DefaultOutputTokens + 1}, s)
	assert.Equal(t, OutputTrim, action)
	assert.Equal(t, DefaultOutputTokens, tokens)
	assert.Equal(t, Summarize, d.CompactAction(Step{Age: 0}, s))
	assert.Equal(t, Keep, d.CompactAction(Step{Age: 9, Pinned: true}, s))
}

func TestEffortRank(t *testing.T) {
	assert.Less(t, EffortRank(llmapi.ReasoningEffortNone), EffortRank(llmapi.ReasoningEffortLow))
	assert.Less(t, EffortRank(llmapi.ReasoningEffortMax), EffortRank(llmapi.ReasoningEffortUltra))
	assert.Equal(t, EffortRank(llmapi.ReasoningEffortMedium), EffortRank(""))
	assert.Equal(t, -1, EffortRank("extreme"))
}
