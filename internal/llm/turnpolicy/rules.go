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
	"fmt"
	"math"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// Rule is a property every policy must have: a Starlark expression that
// must be True for every state. It can read s (the State), b (a Step) and o
// (an Output), call the hooks with them, and use implies, and_, or_, not_,
// min, max, abs, the policy constants, EFFORTS and force_pct, the usage
// percentage at which I1 forces compaction. A hook a policy does not define
// answers as the default policy does.
type Rule struct {
	Name string
	Expr string
	Doc  string
}

// Invariants are the built-in rules. The harness also clamps every decision
// to them at runtime, so a policy that passed the check cannot break them
// even where the check's inputs did not reach.
var Invariants = []Rule{
	{
		Name: "I1",
		Expr: "implies(s.window > 0 and s.ctx_tokens * 100 >= s.window * force_pct and " +
			"s.compactions_this_run == 0, should_compact(s))",
		Doc: "compaction is forced once the context reaches force_pct% of the window, " +
			"unless the Run already compacted",
	},
	{
		Name: "I2",
		Expr: "implies(b.pinned or b.age < 2, compact_action(b, s) not in (MASK, DROP))",
		Doc:  "pinned steps and the two most recent steps are never masked or dropped",
	},
	{
		Name: "I3",
		Expr: "implies(s.stop_refusals >= 2, allow_stop(s))",
		Doc:  "a Run refuses at most 2 stops",
	},
	{
		Name: "I4",
		Expr: "choose_effort(s) in EFFORTS + (\"\",)",
		Doc:  "choose_effort returns a known effort; the harness caps it at the chat's effort",
	},
	{
		Name: "I5",
		Expr: "implies(output_action(o, s) != KEEP, output_tokens(o, s) >= 500)",
		Doc:  "a trimmed or previewed output keeps at least 500 tokens",
	},
	{
		Name: "I6",
		Expr: "implies(s.compactions_this_run > 0 and s.window > 0 and " +
			"s.ctx_tokens * 100 < s.window * 75 and should_compact(s), " +
			"s.ctx_tokens * 3 >= s.tokens_after_compact * 4)",
		Doc: "below 75% of the window, compacting again requires the context to have grown " +
			"to 4/3 of its size after the last compaction",
	},
}

// ForcePercent is the usage percentage at which I1 forces compaction for a
// default policy with the given ratio.
func ForcePercent(ratio float64) int {
	return int(math.Ceil(max(ForceCompactRatio, ratio) * 100))
}

// ValidateRules reports the first rule that does not parse, uses syntax a
// policy may not use, or names something undefined.
func ValidateRules(rules []Rule) error {
	for _, r := range rules {
		if _, err := compileRule(r, ruleEnv(nil, Default{}, nil)); err != nil {
			return err
		}
	}
	return nil
}

// compileRule compiles r into a function of s, b and o over env.
func compileRule(r Rule, env starlark.StringDict) (*starlark.Function, error) {
	if strings.TrimSpace(r.Name) == "" {
		return nil, fmt.Errorf("rule %q: a rule needs a name", r.Expr)
	}
	opts := &syntax.FileOptions{}
	if _, err := opts.ParseExpr("rule "+r.Name, r.Expr, 0); err != nil {
		return nil, fmt.Errorf("rule %s: %w", r.Name, err)
	}
	src := "def rule(s, b, o):\n    return (" + strings.ReplaceAll(r.Expr, "\n", " ") + ")\n"
	f, err := opts.Parse("rule "+r.Name, src, 0)
	if err != nil {
		return nil, fmt.Errorf("rule %s: %w", r.Name, err)
	}
	if err := checkSyntax(f); err != nil {
		return nil, fmt.Errorf("rule %s: %w", r.Name, err)
	}
	prog, err := starlark.FileProgram(f, env.Has)
	if err != nil {
		return nil, fmt.Errorf("rule %s: %w", r.Name, err)
	}
	if err := checkBuiltins(f); err != nil {
		return nil, fmt.Errorf("rule %s: %w", r.Name, err)
	}
	globals, err := prog.Init(newThread("rule "+r.Name), env)
	if err != nil {
		return nil, fmt.Errorf("rule %s: %w", r.Name, evalError(err))
	}
	return globals["rule"].(*starlark.Function), nil
}

// ruleEnv returns the names a rule can use. The hooks run p, deferring to
// fallback where p does not define them, and log each call they answer.
func ruleEnv(p *Starlark, fallback Default, log *[]string) starlark.StringDict {
	env := Constants()
	efforts := make(starlark.Tuple, len(Efforts))
	for i, e := range Efforts {
		efforts[i] = starlark.String(e)
	}
	env["EFFORTS"] = efforts
	env["force_pct"] = starlark.MakeInt(ForcePercent(fallback.Ratio))
	env["implies"] = starlark.NewBuiltin("implies", func(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var a, b starlark.Value
		if err := starlark.UnpackPositionalArgs(fn.Name(), args, kwargs, 2, &a, &b); err != nil {
			return nil, err
		}
		return starlark.Bool(!bool(a.Truth()) || bool(b.Truth())), nil
	})
	env["and_"] = starlark.NewBuiltin("and_", func(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var a, b starlark.Value
		if err := starlark.UnpackPositionalArgs(fn.Name(), args, kwargs, 2, &a, &b); err != nil {
			return nil, err
		}
		return starlark.Bool(a.Truth() && b.Truth()), nil
	})
	env["or_"] = starlark.NewBuiltin("or_", func(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var a, b starlark.Value
		if err := starlark.UnpackPositionalArgs(fn.Name(), args, kwargs, 2, &a, &b); err != nil {
			return nil, err
		}
		return starlark.Bool(a.Truth() || b.Truth()), nil
	})
	env["not_"] = starlark.NewBuiltin("not_", func(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var a starlark.Value
		if err := starlark.UnpackPositionalArgs(fn.Name(), args, kwargs, 1, &a); err != nil {
			return nil, err
		}
		return !a.Truth(), nil
	})
	for _, hook := range Hooks {
		env[hook] = starlark.NewBuiltin(hook, func(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			if len(kwargs) > 0 || len(args) != hookParams[hook] {
				return nil, fmt.Errorf("%s: takes %d positional argument(s)", hook, hookParams[hook])
			}
			v, err := decideRaw(p, fallback, hook, args)
			if err != nil {
				return nil, err
			}
			if log != nil {
				*log = append(*log, fmt.Sprintf("%s(%s) = %s", hook, hookArgNames(hook), v))
			}
			return v, nil
		})
	}
	return env
}

func hookArgNames(hook string) string {
	switch hook {
	case HookCompactAction:
		return "b, s"
	case HookOutputAction, HookOutputTokens:
		return "o, s"
	default:
		return "s"
	}
}

// decideRaw answers a hook as p decides it, unclamped, deferring to
// fallback where p does not define the hook or returns None.
func decideRaw(p *Starlark, fallback Default, hook string, args starlark.Tuple) (starlark.Value, error) {
	s, err := stateFromValue(args[len(args)-1])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", hook, err)
	}
	var undefined bool
	or := func(err error) error {
		if err == ErrUndefined || p == nil {
			undefined = true
			return nil
		}
		return err
	}
	switch hook {
	case HookStart, HookSummaryFocus, HookStopNote:
		var v string
		if p != nil {
			call := map[string]func(State) (string, error){
				HookStart: p.Start, HookSummaryFocus: p.SummaryFocus, HookStopNote: p.StopNote,
			}[hook]
			v, err = call(s)
		}
		if err = or(err); err != nil {
			return nil, err
		}
		if undefined {
			v = map[string]func(State) string{
				HookStart: fallback.Start, HookSummaryFocus: fallback.SummaryFocus, HookStopNote: fallback.StopNote,
			}[hook](s)
		}
		return starlark.String(v), nil
	case HookShouldCompact, HookAllowStop, HookRevise:
		var v bool
		if p != nil {
			call := map[string]func(State) (bool, error){
				HookShouldCompact: p.ShouldCompact, HookAllowStop: p.AllowStop, HookRevise: p.Revise,
			}[hook]
			v, err = call(s)
		}
		if err = or(err); err != nil {
			return nil, err
		}
		if undefined {
			v = map[string]func(State) bool{
				HookShouldCompact: fallback.ShouldCompact, HookAllowStop: fallback.AllowStop, HookRevise: fallback.Revise,
			}[hook](s)
		}
		return starlark.Bool(v), nil
	case HookChooseEffort:
		v := fallback.Effort
		if p != nil {
			v, err = p.ChooseEffort(s)
		}
		if err = or(err); err != nil {
			return nil, err
		}
		if undefined {
			v = fallback.ChooseEffort(s)
		}
		return starlark.String(v), nil
	case HookCompactAction:
		b, err := stepFromValue(args[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", hook, err)
		}
		var v Action
		if p != nil {
			v, err = p.CompactAction(b, s)
		}
		if err = or(err); err != nil {
			return nil, err
		}
		if undefined {
			v = fallback.CompactAction(b, s)
		}
		return starlark.String(v.String()), nil
	case HookOutputAction, HookOutputTokens:
		o, err := outputFromValue(args[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", hook, err)
		}
		var action OutputAction
		if p != nil {
			action, err = p.OutputAction(o, s)
		}
		if err = or(err); err != nil {
			return nil, err
		}
		tokens := 0
		if undefined {
			action, tokens = fallback.OutputAction(o, s)
		} else if action != OutputKeep {
			tokens, err = p.OutputTokens(o, s)
			if err == ErrUndefined {
				tokens, err = DefaultOutputTokens, nil
			}
			if err != nil {
				return nil, err
			}
		}
		if hook == HookOutputAction {
			return starlark.String(action.String()), nil
		}
		return starlark.MakeInt(tokens), nil
	}
	return nil, fmt.Errorf("unknown hook %q", hook)
}

func stateFromValue(v starlark.Value) (State, error) {
	var s State
	err := readFields(v, map[string]any{
		"ctx_tokens": &s.CtxTokens, "window": &s.Window,
		"tokens_after_compact": &s.TokensAfterCompact, "compactions_this_run": &s.CompactionsThisRun,
		"steps_since_compact": &s.StepsSinceCompact, "marks_since_compact": &s.MarksSinceCompact,
		"step": &s.Step, "consecutive_errors": &s.ConsecutiveErrors, "recent_errors": &s.RecentErrors,
		"stop_refusals": &s.StopRefusals, "tokens_sent": &s.TokensSent, "tokens_received": &s.TokensReceived,
		"compact_excess": &s.CompactExcess, "compact_fallbacks": &s.CompactFallbacks,
	})
	return s, err
}

func stepFromValue(v starlark.Value) (Step, error) {
	var b Step
	err := readFields(v, map[string]any{
		"id": &b.ID, "tool": &b.Tool, "age": &b.Age, "tokens": &b.Tokens,
		"is_error": &b.IsError, "pinned": &b.Pinned, "in_current_subtask": &b.InCurrentSubtask,
	})
	return b, err
}

func outputFromValue(v starlark.Value) (Output, error) {
	var o Output
	err := readFields(v, map[string]any{
		"id": &o.ID, "tool": &o.Tool, "tokens": &o.Tokens, "is_error": &o.IsError,
	})
	return o, err
}

func readFields(v starlark.Value, fields map[string]any) error {
	x, ok := v.(starlark.HasAttrs)
	if !ok {
		return fmt.Errorf("got %s, want a struct", v.Type())
	}
	for name, ptr := range fields {
		a, err := x.Attr(name)
		if err != nil || a == nil {
			return fmt.Errorf("missing field %s", name)
		}
		switch ptr := ptr.(type) {
		case *int:
			if err := starlark.AsInt(a, ptr); err != nil {
				return fmt.Errorf("field %s: %w", name, err)
			}
		case *bool:
			b, ok := a.(starlark.Bool)
			if !ok {
				return fmt.Errorf("field %s: got %s, want bool", name, a.Type())
			}
			*ptr = bool(b)
		case *string:
			s, ok := starlark.AsString(a)
			if !ok {
				return fmt.Errorf("field %s: got %s, want string", name, a.Type())
			}
			*ptr = s
		}
	}
	return nil
}
