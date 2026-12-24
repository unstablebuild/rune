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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
)

func mustCompile(t *testing.T, src string) *Starlark {
	t.Helper()
	p, err := Compile("p.star", src)
	require.NoError(t, err)
	return p
}

func TestGuardedClampsShouldCompact(t *testing.T) {
	never := mustCompile(t, "def should_compact(s):\n    return False\n")
	always := mustCompile(t, "def should_compact(s):\n    return True\n")
	for _, tc := range []struct {
		name  string
		p     *Starlark
		ratio float64
		s     State
		want  bool
	}{
		{"I1 forces at 95%", never, 0, State{CtxTokens: 950, Window: 1000}, true},
		{"I1 below 95%", never, 0, State{CtxTokens: 949, Window: 1000}, false},
		{"I1 at a higher configured ratio", never, 0.98, State{CtxTokens: 970, Window: 1000}, false},
		{"I1 once per run", never, 0, State{CtxTokens: 990, Window: 1000, CompactionsThisRun: 1}, false},
		{"I6 blocks thrashing", always, 0, State{CtxTokens: 500, Window: 1000, TokensAfterCompact: 400, CompactionsThisRun: 1}, false},
		{"I6 allows growth to 4/3", always, 0, State{CtxTokens: 534, Window: 1000, TokensAfterCompact: 400, CompactionsThisRun: 1}, true},
		{"I6 only below 75%", always, 0, State{CtxTokens: 750, Window: 1000, TokensAfterCompact: 700, CompactionsThisRun: 1}, true},
		{"I6 before a compaction", always, 0, State{CtxTokens: 100, Window: 1000}, true},
		{"unknown window", always, 0, State{CtxTokens: 100}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := Guarded{Program: tc.p, Fallback: Default{Ratio: tc.ratio}}
			assert.Equal(t, tc.want, g.ShouldCompact(tc.s))
		})
	}
}

func TestGuardedClampsCompactAction(t *testing.T) {
	drop := mustCompile(t, "def compact_action(b, s):\n    return DROP\n")
	for _, tc := range []struct {
		name string
		b    Step
		want Action
	}{
		{"I2 keeps pinned", Step{Age: 5, Pinned: true}, Keep},
		{"I2 keeps the latest step", Step{Age: 0}, Keep},
		{"I2 keeps the second latest step", Step{Age: 1}, Keep},
		{"older steps drop", Step{Age: 2}, Drop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Guarded{Program: drop}.CompactAction(tc.b, State{}))
		})
	}
}

func TestGuardedClampsEffortStopAndOutput(t *testing.T) {
	p := mustCompile(t, `
def choose_effort(s):
    return ULTRA if s.step > 0 else LOW
def allow_stop(s):
    return False
def output_action(o, s):
    return PREVIEW if o.tokens > 100 else TRIM
def output_tokens(o, s):
    return 10 if o.tokens > 100 else None
`)
	g := Guarded{Program: p, Fallback: Default{Effort: llmapi.ReasoningEffortHigh}}

	assert.Equal(t, llmapi.ReasoningEffortLow, g.ChooseEffort(State{}))
	assert.Equal(t, llmapi.ReasoningEffortHigh, g.ChooseEffort(State{Step: 1}), "I4")
	g.Fallback.Effort = ""
	assert.Equal(t, llmapi.ReasoningEffort(""), g.ChooseEffort(State{Step: 1}), "I4 with the provider default")

	assert.False(t, g.AllowStop(State{StopRefusals: 1}))
	assert.True(t, g.AllowStop(State{StopRefusals: 2}), "I3")

	action, tokens := g.OutputAction(Output{Tokens: 1000}, State{})
	assert.Equal(t, OutputPreview, action)
	assert.Equal(t, MinOutputTokens, tokens, "I5")
	action, tokens = g.OutputAction(Output{Tokens: 50}, State{})
	assert.Equal(t, OutputTrim, action)
	assert.Equal(t, DefaultOutputTokens, tokens, "output_tokens deferred")
}

func TestGuardedFallsBack(t *testing.T) {
	p := mustCompile(t, `
def should_compact(s):
    return s.ctx_tokens * 2 // s.window > 0
def start(s):
    return 7
def summary_focus(s):
    return "x" * 10000
def output_action(o, s):
    return TRIM
def output_tokens(o, s):
    return "many"
`)
	type fallback struct{ hook, result, err string }
	var got []fallback
	g := Guarded{
		Program:  p,
		Fallback: Default{Ratio: 0.5},
		Observe: func(hook, result string, err error) {
			if err != nil {
				got = append(got, fallback{hook, result, err.Error()})
			}
		},
	}

	assert.True(t, g.ShouldCompact(State{CtxTokens: 600, Window: 1000}))
	assert.False(t, g.ShouldCompact(State{CtxTokens: 400}), "division by zero falls back to Default")
	assert.Empty(t, g.Start(State{}))
	assert.Len(t, g.SummaryFocus(State{}), MaxGuidanceBytes)
	action, tokens := g.OutputAction(Output{}, State{})
	assert.Equal(t, OutputKeep, action)
	assert.Zero(t, tokens)
	assert.False(t, g.Revise(State{}), "undefined hooks defer silently")

	require.Len(t, got, 3)
	assert.Equal(t, HookShouldCompact, got[0].hook)
	assert.Equal(t, "false", got[0].result)
	assert.Contains(t, got[0].err, "division by zero")
	assert.Equal(t, HookStart, got[1].hook)
	assert.Contains(t, got[1].err, "must return a string")
	assert.Equal(t, HookOutputAction, got[2].hook)
	assert.True(t, strings.Contains(got[2].err, "must return an int"))
}

func TestGuardedWithoutProgramIsDefault(t *testing.T) {
	d := Default{Ratio: 0.85, Effort: llmapi.ReasoningEffortMedium}
	g := Guarded{Fallback: d}
	for _, s := range []State{
		{CtxTokens: 849, Window: 1000},
		{CtxTokens: 850, Window: 1000},
		{CtxTokens: 990, Window: 1000, CompactionsThisRun: 1},
		{CtxTokens: 990, Window: 1000, CompactionsThisRun: 1, TokensAfterCompact: 100},
		{StopRefusals: 3},
	} {
		assert.Equal(t, d.ShouldCompact(s), g.ShouldCompact(s), "%+v", s)
		assert.Equal(t, d.AllowStop(s), g.AllowStop(s))
		assert.Equal(t, d.ChooseEffort(s), g.ChooseEffort(s))
		for _, b := range []Step{{Age: 0}, {Age: 4}, {Age: 4, Pinned: true}} {
			assert.Equal(t, d.CompactAction(b, s), g.CompactAction(b, s))
		}
	}
}
