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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckCounterexamples(t *testing.T) {
	for _, tc := range []struct {
		name, src, rule string
		wantInputs      []string
		wantGot         string
	}{
		{
			name:       "a stop policy that refuses forever",
			src:        "def allow_stop(s):\n    return s.recent_errors > 5\n",
			rule:       "I3",
			wantInputs: []string{"s.recent_errors=0", "s.stop_refusals=2"},
			wantGot:    "allow_stop(s) = False",
		},
		{
			name:    "a compact_action that masks pinned steps",
			src:     "def compact_action(b, s):\n    return MASK if b.tokens > 1000 else SUMMARIZE\n",
			rule:    "I2",
			wantGot: `compact_action(b, s) = "MASK"`,
		},
		{
			name:    "a policy that compacts again and again",
			src:     "def should_compact(s):\n    return s.ctx_tokens * 100 >= s.window * 40\n",
			rule:    "I6",
			wantGot: "should_compact(s) = True",
		},
		{
			name:    "a policy that defers compaction past 95%",
			src:     "def should_compact(s):\n    return s.marks_since_compact > 0\n",
			rule:    "I1",
			wantGot: "should_compact(s) = False",
		},
		{
			name:    "a budget below the minimum",
			src:     "def output_action(o, s):\n    return TRIM\ndef output_tokens(o, s):\n    return 100\n",
			rule:    "I5",
			wantGot: "output_tokens(o, s) = 100",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Check(mustCompile(t, tc.src), Default{}, nil)
			require.NotNil(t, c)
			assert.Equal(t, tc.rule, c.Rule)
			for _, in := range tc.wantInputs {
				assert.Contains(t, c.Inputs, in)
			}
			assert.Contains(t, c.Got, tc.wantGot)
			assert.Contains(t, c.Error(), "rule "+tc.rule+" fails")
		})
	}
}

func TestCheckHookError(t *testing.T) {
	c := Check(mustCompile(t, "def allow_stop(s):\n    return 100 // s.recent_errors > 1\n"), Default{}, nil)
	require.NotNil(t, c)
	assert.Equal(t, "I3", c.Rule)
	require.Error(t, c.Err)
	assert.Contains(t, c.Err.Error(), "division by zero")
}

func TestCheckAcceptsGoodPolicy(t *testing.T) {
	good := mustCompile(t, `
def over(s, pct):
    return s.window > 0 and s.ctx_tokens * 100 >= s.window * pct

def grown(s):
    return s.compactions_this_run == 0 or s.ctx_tokens * 3 >= s.tokens_after_compact * 4

def should_compact(s):
    return over(s, 95) or (over(s, 70) and s.marks_since_compact > 0 and grown(s))

def compact_action(b, s):
    if b.pinned or b.age < 2 or b.in_current_subtask:
        return KEEP
    if b.tokens > 2000 and not b.is_error:
        return MASK
    return SUMMARIZE

def output_action(o, s):
    return TRIM if o.tokens > 4000 else KEEP

def output_tokens(o, s):
    return max(500, min(o.tokens // 4, 2000))

def allow_stop(s):
    return s.recent_errors == 0 or s.stop_refusals >= 2

def stop_note(s):
    return "Fix the failing step before you stop."
`)
	start := time.Now()
	assert.Nil(t, Check(good, Default{}, nil))
	assert.Less(t, time.Since(start), 20*time.Second)
}

func TestCheckOperatorRules(t *testing.T) {
	noMask := []Rule{{Name: "no-mask", Expr: "compact_action(b, s) != MASK", Doc: "never mask"}}
	masker := mustCompile(t, "def compact_action(b, s):\n    return MASK if b.age > 3 and not b.pinned else SUMMARIZE\n")
	c := Check(masker, Default{}, noMask)
	require.NotNil(t, c)
	assert.Equal(t, "no-mask", c.Rule)
	assert.Contains(t, c.Inputs, "b.age=4")

	refitMasker := mustCompile(t, "def compact_action(b, s):\n"+
		"    return MASK if s.compact_excess > 0 and b.age > 3 and not b.pinned else SUMMARIZE\n")
	c = Check(refitMasker, Default{}, noMask)
	require.NotNil(t, c, "a policy that masks only to refit is checked with an excess")
	assert.Equal(t, "no-mask", c.Rule)
	assert.Contains(t, c.Inputs, "s.compact_excess=1")

	assert.Nil(t, Check(nil, Default{}, noMask), "the default never masks")
	early := []Rule{{Name: "early", Expr: "implies(s.window > 0 and s.ctx_tokens * 100 >= s.window * 60, should_compact(s))"}}
	c = Check(nil, Default{}, early)
	require.NotNil(t, c, "the default compacts at 85%")
	assert.Equal(t, "early", c.Rule)
}

func TestValidateRules(t *testing.T) {
	require.NoError(t, ValidateRules([]Rule{{Name: "ok", Expr: "implies(s.step > 3, not_(revise(s)))"}}))
	for _, tc := range []struct {
		name    string
		rule    Rule
		wantErr string
	}{
		{"undefined name", Rule{Name: "x", Expr: "s.step > limit"}, "undefined: limit"},
		{"comprehension", Rule{Name: "x", Expr: "[1 for _ in [1]]"}, "comprehensions"},
		{"statement", Rule{Name: "x", Expr: "x = 1"}, "rule x"},
		{"no name", Rule{Expr: "True"}, "needs a name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateRules([]Rule{tc.rule})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestCheckDefaultPassesInvariants(t *testing.T) {
	for _, ratio := range []float64{0, 0.5, 0.85, 0.98} {
		assert.Nil(t, Check(nil, Default{Ratio: ratio}, nil), "ratio %v", ratio)
	}
}

func TestMerge(t *testing.T) {
	base := mustCompile(t, `
LIMIT = 70

def over(s):
    return s.ctx_tokens * 100 >= s.window * LIMIT

def should_compact(s):
    return over(s)

def allow_stop(s):
    return True
`)
	merged, err := Merge(base, "def allow_stop(s):\n    return s.recent_errors == 0\n")
	require.NoError(t, err)
	p := mustCompile(t, merged)
	assert.Equal(t, []string{HookShouldCompact, HookAllowStop}, p.Defined())
	stop, err := p.AllowStop(State{RecentErrors: 1})
	require.NoError(t, err)
	assert.False(t, stop, "the new definition wins")
	compact, err := p.ShouldCompact(State{CtxTokens: 70, Window: 100})
	require.NoError(t, err)
	assert.True(t, compact, "the old hook is kept with its helpers")

	same, err := Merge(base, "def should_compact(s):\n    return False\ndef allow_stop(s):\n    return True\n")
	require.NoError(t, err)
	assert.NotContains(t, same, "Kept from", "nothing to keep")

	shadow, err := Merge(base, "LIMIT = 90\ndef allow_stop(s):\n    return True\n")
	require.NoError(t, err)
	p = mustCompile(t, shadow)
	compact, err = p.ShouldCompact(State{CtxTokens: 80, Window: 100})
	require.NoError(t, err)
	assert.False(t, compact, "the new source's definitions win")
}
