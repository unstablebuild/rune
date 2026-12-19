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
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
)

func TestCompileRejects(t *testing.T) {
	for _, tc := range []struct {
		name, src, wantErr string
	}{
		{"for loop", "def should_compact(s):\n    for i in [1]:\n        pass\n    return True\n", "for loops"},
		{"while loop", "def should_compact(s):\n    while True:\n        pass\n", "while"},
		{"comprehension", "def should_compact(s):\n    return len([x for x in [1]]) > 0\n", "comprehensions"},
		{"lambda", "f = lambda s: True\ndef should_compact(s):\n    return f(s)\n", "lambdas"},
		{"load", "load('x.star', 'y')\ndef should_compact(s):\n    return True\n", "load"},
		{"top-level if", "if True:\n    X = 1\ndef should_compact(s):\n    return True\n", "not within a function"},
		{"other builtin", "def start(s):\n    return str(s.step)\n", `built-in "str"`},
		{"wrong arity", "def compact_action(s):\n    return KEEP\n", "must take 2 parameter(s)"},
		{"not a function", "should_compact = True\n", "must be a function"},
		{"no hooks", "def helper(s):\n    return True\n", "defines none of the hooks"},
		{"syntax error", "def should_compact(s)\n    return True\n", "got newline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Compile("p.star", tc.src)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestStarlarkHooks(t *testing.T) {
	p, err := Compile("p.star", `
LIMIT = 70

def over(s, pct):
    return s.ctx_tokens * 100 >= s.window * pct

def start(s):
    return "step %d, excess %d, fallbacks %d" % (s.step, s.compact_excess, s.compact_fallbacks)

def should_compact(s):
    return over(s, LIMIT) and s.marks_since_compact > 0

def compact_action(b, s):
    if b.in_current_subtask:
        return KEEP
    if b.tokens > 1000:
        return MASK
    return SUMMARIZE

def choose_effort(s):
    return LOW if s.consecutive_errors == 0 else HIGH

def output_action(o, s):
    return TRIM if o.tokens > 2000 else KEEP

def output_tokens(o, s):
    return max(500, min(o.tokens // 4, 3000))

def allow_stop(s):
    return s.recent_errors == 0

def stop_note(s):
    return None
`)
	require.NoError(t, err)
	assert.Equal(t, []string{
		HookStart, HookShouldCompact, HookCompactAction, HookChooseEffort,
		HookOutputAction, HookOutputTokens, HookAllowStop, HookStopNote,
	}, p.Defined())

	s := State{CtxTokens: 700, Window: 1000, MarksSinceCompact: 1, Step: 3, CompactExcess: 120, CompactFallbacks: 1}
	start, err := p.Start(s)
	require.NoError(t, err)
	assert.Equal(t, "step 3, excess 120, fallbacks 1", start)

	compact, err := p.ShouldCompact(s)
	require.NoError(t, err)
	assert.True(t, compact)
	compact, err = p.ShouldCompact(State{CtxTokens: 699, Window: 1000, MarksSinceCompact: 1})
	require.NoError(t, err)
	assert.False(t, compact)

	action, err := p.CompactAction(Step{Tokens: 5000}, s)
	require.NoError(t, err)
	assert.Equal(t, Mask, action)
	action, err = p.CompactAction(Step{Tokens: 5000, InCurrentSubtask: true}, s)
	require.NoError(t, err)
	assert.Equal(t, Keep, action)

	effort, err := p.ChooseEffort(State{ConsecutiveErrors: 2})
	require.NoError(t, err)
	assert.Equal(t, llmapi.ReasoningEffortHigh, effort)

	out, err := p.OutputAction(Output{Tokens: 4000}, s)
	require.NoError(t, err)
	assert.Equal(t, OutputTrim, out)
	tokens, err := p.OutputTokens(Output{Tokens: 40000}, s)
	require.NoError(t, err)
	assert.Equal(t, 3000, tokens)

	_, err = p.StopNote(s)
	assert.ErrorIs(t, err, ErrUndefined, "None defers to the default")
	_, err = p.SummaryFocus(s)
	assert.ErrorIs(t, err, ErrUndefined)
}

func TestStarlarkHookErrors(t *testing.T) {
	for _, tc := range []struct {
		name, src, wantErr string
		call               func(*Starlark) error
	}{
		{
			"wrong return type",
			"def should_compact(s):\n    return 1\n",
			"must return True or False, got int",
			func(p *Starlark) error { _, err := p.ShouldCompact(State{}); return err },
		},
		{
			"unknown action",
			"def compact_action(b, s):\n    return 'SHRED'\n",
			`must return one of SUMMARIZE, KEEP, MASK, DROP, got "SHRED"`,
			func(p *Starlark) error { _, err := p.CompactAction(Step{}, State{}); return err },
		},
		{
			"unknown field",
			"def allow_stop(s):\n    return s.budget > 0\n",
			"no .budget attribute",
			func(p *Starlark) error { _, err := p.AllowStop(State{}); return err },
		},
		{
			"recursion",
			"def f(n):\n    return f(n - 1) if n > 0 else True\ndef allow_stop(s):\n    return f(3)\n",
			"called recursively",
			func(p *Starlark) error { _, err := p.AllowStop(State{}); return err },
		},
		{
			"step limit",
			stepHog,
			"too many steps",
			func(p *Starlark) error { _, err := p.AllowStop(State{}); return err },
		},
		{
			"frozen state",
			"def allow_stop(s):\n    s.step = 1\n    return True\n",
			"can't assign",
			func(p *Starlark) error { _, err := p.AllowStop(State{}); return err },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Compile("p.star", tc.src)
			require.NoError(t, err)
			err = tc.call(p)
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrUndefined)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// stepHog builds a call tree without loops or recursion whose evaluation
// needs far more than MaxSteps steps.
const stepHog = `
def f0(x):
    return x + 1
def f1(x):
    return f0(f0(f0(f0(f0(f0(f0(f0(f0(f0(x))))))))))
def f2(x):
    return f1(f1(f1(f1(f1(f1(f1(f1(f1(f1(x))))))))))
def f3(x):
    return f2(f2(f2(f2(f2(f2(f2(f2(f2(f2(x))))))))))
def f4(x):
    return f3(f3(f3(f3(f3(f3(f3(f3(f3(f3(x))))))))))
def allow_stop(s):
    return f4(0) > 0
`
