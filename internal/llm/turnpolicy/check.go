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
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// MaxCheckCases bounds the inputs Check evaluates per rule. Beyond it, Check
// samples the inputs with a fixed seed, so a check is repeatable.
const MaxCheckCases = 20_000

// largeValue stands for a large count in generated inputs.
const largeValue = 1_000_000

// Counterexample is an input on which a policy breaks a rule.
type Counterexample struct {
	Rule   string
	Doc    string
	Inputs []string // the input fields the rule and the policy read, as name=value
	Got    []string // the hook calls the rule made, as call = result
	Err    error    // set when a hook failed instead
}

// Error describes the counterexample, so that it can be returned as an
// error to the policy's author.
func (c *Counterexample) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "rule %s fails: %s\n", c.Rule, c.Doc)
	if len(c.Inputs) > 0 {
		fmt.Fprintf(&b, "inputs: %s\n", strings.Join(c.Inputs, ", "))
	}
	if c.Err != nil {
		fmt.Fprintf(&b, "error: %v\n", c.Err)
	}
	if len(c.Got) > 0 {
		fmt.Fprintf(&b, "got: %s\n", strings.Join(c.Got, ", "))
	}
	return strings.TrimRight(b.String(), "\n")
}

// Check tests p, deferring to fallback where p does not define a hook,
// against the Invariants and rules, and returns the first input on which
// one is False or a hook fails. A nil p checks fallback alone. The inputs
// are generated, not proved: every combination, up to MaxCheckCases, of
// boundary values of the fields the rule and the hooks it calls read,
// including each integer literal in the policy and the rule and one off it,
// and each literal percentage of the window.
func Check(p *Starlark, fallback Default, rules []Rule) *Counterexample {
	var policy *syntax.File
	if p != nil {
		f, err := (&syntax.FileOptions{}).Parse(p.name, p.source, 0)
		if err != nil {
			return &Counterexample{Rule: "compile", Doc: "the policy must parse", Err: err}
		}
		policy = f
	}
	for _, r := range append(slices.Clone(Invariants), rules...) {
		if c := checkRule(p, policy, fallback, r); c != nil {
			return c
		}
	}
	return nil
}

func checkRule(p *Starlark, policy *syntax.File, fallback Default, r Rule) *Counterexample {
	var log []string
	fn, err := compileRule(r, ruleEnv(p, fallback, &log))
	if err != nil {
		return &Counterexample{Rule: r.Name, Doc: r.Doc, Err: err}
	}
	ruleFile, _ := (&syntax.FileOptions{}).ParseExpr("rule", r.Expr, 0)
	fields, ints, strs := ruleInputs(p, policy, ruleFile)
	pcts := []int{ForcePercent(fallback.Ratio), int(AntiThrashRatio * 100)}
	if fallback.Ratio > 0 {
		pcts = append(pcts, int(fallback.Ratio*100))
	} else {
		pcts = append(pcts, int(DefaultCompactRatio*100))
	}
	cases := newCaseSpace(fields, ints, strs, pcts)
	return cases.each(func(c checkCase) *Counterexample {
		log = log[:0]
		v, err := starlark.Call(newThread("rule "+r.Name), fn,
			starlark.Tuple{StateValue(c.s), StepValue(c.b), OutputValue(c.o)}, nil)
		switch {
		case err != nil:
			return &Counterexample{Rule: r.Name, Doc: r.Doc, Inputs: c.describe(fields),
				Got: slices.Clone(log), Err: evalError(err)}
		case v != starlark.True:
			return &Counterexample{Rule: r.Name, Doc: r.Doc, Inputs: c.describe(fields),
				Got: slices.Clone(log)}
		}
		return nil
	})
}

// defaultFields are the fields Default's hooks read.
var defaultFields = map[string][]string{
	HookShouldCompact: {"s.ctx_tokens", "s.window", "s.compactions_this_run"},
	HookCompactAction: {"b.pinned"},
}

// ruleInputs returns the input fields the rule and the hooks it calls read,
// and the integer and string literals of the rule and the policy.
func ruleInputs(p *Starlark, policy *syntax.File, rule syntax.Expr) (fields []string, ints []int, strs []string) {
	attrs := make(map[string]bool)
	collect := func(n syntax.Node, called *[]string) {
		syntax.Walk(n, func(n syntax.Node) bool {
			switch n := n.(type) {
			case *syntax.DotExpr:
				attrs[n.Name.Name] = true
			case *syntax.CallExpr:
				if id, ok := n.Fn.(*syntax.Ident); ok && called != nil {
					*called = append(*called, id.Name)
				}
			case *syntax.Literal:
				switch v := n.Value.(type) {
				case int64:
					ints = append(ints, int(v))
				case string:
					strs = append(strs, v)
				}
			}
			return true
		})
	}
	var called []string
	collect(rule, &called)
	defs := make(map[string]*syntax.DefStmt)
	if policy != nil {
		for _, stmt := range policy.Stmts {
			if def, ok := stmt.(*syntax.DefStmt); ok {
				defs[def.Name.Name] = def
			} else {
				collect(stmt, nil)
			}
		}
	}
	seen := make(map[string]bool)
	for len(called) > 0 {
		name := called[0]
		called = called[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		if def, ok := defs[name]; ok && (p == nil || !slices.Contains(Hooks, name) || p.Defines(name)) {
			collect(def, &called)
			continue
		}
		for _, f := range defaultFields[name] {
			attrs[f[2:]] = true
		}
	}
	for _, f := range inputFields {
		if attrs[f[2:]] {
			fields = append(fields, f)
		}
	}
	return fields, ints, strs
}

// inputFields are the generated fields in the order Check varies them;
// s.window precedes the fields generated relative to it.
var inputFields = []string{
	"s.window", "s.ctx_tokens", "s.tokens_after_compact", "s.compactions_this_run",
	"s.compact_excess", "s.compact_fallbacks", "s.steps_since_compact", "s.marks_since_compact",
	"s.step", "s.consecutive_errors", "s.recent_errors", "s.stop_refusals", "s.tokens_sent",
	"s.tokens_received",
	"b.age", "b.tokens", "b.is_error", "b.pinned", "b.in_current_subtask", "b.tool",
	"o.tokens", "o.is_error", "o.tool",
}

type checkCase struct {
	s State
	b Step
	o Output
}

func (c checkCase) value(field string) any {
	m := map[string]any{
		"s.window": c.s.Window, "s.ctx_tokens": c.s.CtxTokens,
		"s.tokens_after_compact": c.s.TokensAfterCompact, "s.compactions_this_run": c.s.CompactionsThisRun,
		"s.compact_excess": c.s.CompactExcess, "s.compact_fallbacks": c.s.CompactFallbacks,
		"s.steps_since_compact": c.s.StepsSinceCompact, "s.marks_since_compact": c.s.MarksSinceCompact,
		"s.step": c.s.Step, "s.consecutive_errors": c.s.ConsecutiveErrors, "s.recent_errors": c.s.RecentErrors,
		"s.stop_refusals": c.s.StopRefusals, "s.tokens_sent": c.s.TokensSent, "s.tokens_received": c.s.TokensReceived,
		"b.age": c.b.Age, "b.tokens": c.b.Tokens, "b.is_error": c.b.IsError, "b.pinned": c.b.Pinned,
		"b.in_current_subtask": c.b.InCurrentSubtask, "b.tool": strconv.Quote(c.b.Tool),
		"o.tokens": c.o.Tokens, "o.is_error": c.o.IsError, "o.tool": strconv.Quote(c.o.Tool),
	}
	return m[field]
}

func (c checkCase) describe(fields []string) []string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = fmt.Sprintf("%s=%v", f, c.value(f))
	}
	return out
}

func (c *checkCase) set(field string, v any) {
	switch field {
	case "s.window":
		c.s.Window = v.(int)
	case "s.ctx_tokens":
		c.s.CtxTokens = v.(int)
	case "s.tokens_after_compact":
		c.s.TokensAfterCompact = v.(int)
	case "s.compactions_this_run":
		c.s.CompactionsThisRun = v.(int)
	case "s.compact_excess":
		c.s.CompactExcess = v.(int)
	case "s.compact_fallbacks":
		c.s.CompactFallbacks = v.(int)
	case "s.steps_since_compact":
		c.s.StepsSinceCompact = v.(int)
	case "s.marks_since_compact":
		c.s.MarksSinceCompact = v.(int)
	case "s.step":
		c.s.Step = v.(int)
	case "s.consecutive_errors":
		c.s.ConsecutiveErrors = v.(int)
	case "s.recent_errors":
		c.s.RecentErrors = v.(int)
	case "s.stop_refusals":
		c.s.StopRefusals = v.(int)
	case "s.tokens_sent":
		c.s.TokensSent = v.(int)
	case "s.tokens_received":
		c.s.TokensReceived = v.(int)
	case "b.age":
		c.b.Age = v.(int)
	case "b.tokens":
		c.b.Tokens = v.(int)
	case "b.is_error":
		c.b.IsError = v.(bool)
	case "b.pinned":
		c.b.Pinned = v.(bool)
	case "b.in_current_subtask":
		c.b.InCurrentSubtask = v.(bool)
	case "b.tool":
		c.b.Tool = v.(string)
	case "o.tokens":
		c.o.Tokens = v.(int)
	case "o.is_error":
		c.o.IsError = v.(bool)
	case "o.tool":
		c.o.Tool = v.(string)
	}
}

// tokenFields hold token counts; the others hold small counts.
var tokenFields = map[string]bool{
	"s.ctx_tokens": true, "s.tokens_after_compact": true, "s.tokens_sent": true,
	"s.tokens_received": true, "s.compact_excess": true, "b.tokens": true, "o.tokens": true,
}

// caseSpace generates the inputs of a rule check.
type caseSpace struct {
	fields []string
	counts []int    // values of small-count fields
	tokens []int    // values of token fields, besides those relative to other fields
	pcts   []int    // percentages of the window that s.ctx_tokens takes
	tools  []string // values of tool fields
}

func newCaseSpace(fields []string, ints []int, strs []string, pcts []int) caseSpace {
	near := func(base []int, lits []int) []int {
		vals := slices.Clone(base)
		for _, c := range lits {
			vals = append(vals, c-1, c, c+1)
		}
		vals = slices.DeleteFunc(vals, func(v int) bool { return v < 0 })
		slices.Sort(vals)
		return slices.Compact(vals)
	}
	var small []int
	for _, c := range ints {
		if c <= 100 {
			small = append(small, c)
		}
		if c > 0 && c <= 100 {
			pcts = append(pcts, c)
		}
	}
	slices.Sort(pcts)
	tools := append([]string{"bash"}, strs...)
	slices.Sort(tools)
	return caseSpace{
		fields: fields,
		counts: near([]int{0, 1, 2, 3, largeValue}, small),
		tokens: near([]int{0, 1, largeValue}, ints),
		pcts:   slices.Compact(pcts),
		tools:  slices.Compact(tools),
	}
}

// values returns the values field takes in c, given the fields before it.
func (cs caseSpace) values(field string, c checkCase) []any {
	ints := func(vals []int) []any {
		slices.Sort(vals)
		vals = slices.Compact(slices.DeleteFunc(vals, func(v int) bool { return v < 0 }))
		out := make([]any, len(vals))
		for i, v := range vals {
			out[i] = v
		}
		return out
	}
	switch {
	case field == "s.window":
		return []any{0, 1000, 200_000}
	case field == "s.ctx_tokens":
		w := c.s.Window
		vals := append(slices.Clone(cs.tokens), w, w+1)
		for _, pct := range cs.pcts {
			at := w * pct / 100
			vals = append(vals, at-1, at, at+1)
		}
		return ints(vals)
	case field == "s.tokens_after_compact":
		ctx := c.s.CtxTokens
		return ints(append(slices.Clone(cs.tokens), ctx/2, ctx*3/4-1, ctx*3/4, ctx*3/4+1, ctx))
	case tokenFields[field]:
		return ints(slices.Clone(cs.tokens))
	case field == "b.tool" || field == "o.tool":
		out := make([]any, len(cs.tools))
		for i, t := range cs.tools {
			out[i] = t
		}
		return out
	case field == "b.is_error" || field == "b.pinned" || field == "b.in_current_subtask" || field == "o.is_error":
		return []any{false, true}
	default:
		return ints(slices.Clone(cs.counts))
	}
}

// each calls fn on every case, or on MaxCheckCases sampled ones when there
// are more, and returns the first counterexample fn returns.
func (cs caseSpace) each(fn func(checkCase) *Counterexample) *Counterexample {
	base := checkCase{s: State{Window: 200_000}, b: Step{ID: "call_1", Tool: "bash"}, o: Output{ID: "call_1", Tool: "bash"}}
	if cs.count(0, base, 0) <= MaxCheckCases {
		return cs.enumerate(0, base, fn)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for range MaxCheckCases {
		c := base
		for _, f := range cs.fields {
			vals := cs.values(f, c)
			c.set(f, vals[rng.IntN(len(vals))])
		}
		if ce := fn(c); ce != nil {
			return ce
		}
	}
	return nil
}

// count returns the number of cases from field i on, stopping once it
// exceeds MaxCheckCases.
func (cs caseSpace) count(i int, c checkCase, acc int) int {
	if i == len(cs.fields) {
		return acc + 1
	}
	for _, v := range cs.values(cs.fields[i], c) {
		next := c
		next.set(cs.fields[i], v)
		acc = cs.count(i+1, next, acc)
		if acc > MaxCheckCases {
			return acc
		}
	}
	return acc
}

func (cs caseSpace) enumerate(i int, c checkCase, fn func(checkCase) *Counterexample) *Counterexample {
	if i == len(cs.fields) {
		return fn(c)
	}
	for _, v := range cs.values(cs.fields[i], c) {
		next := c
		next.set(cs.fields[i], v)
		if ce := cs.enumerate(i+1, next, fn); ce != nil {
			return ce
		}
	}
	return nil
}
