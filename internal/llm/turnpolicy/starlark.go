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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

// MaxSteps bounds the Starlark computation steps of a single hook call.
const MaxSteps = 10000

// ErrUndefined reports that a policy does not define a hook, or that the
// hook returned None to defer to the default.
var ErrUndefined = errors.New("hook not defined")

// hookParams is the number of parameters each hook takes.
var hookParams = map[string]int{
	HookStart:         1,
	HookShouldCompact: 1,
	HookCompactAction: 2,
	HookSummaryFocus:  1,
	HookChooseEffort:  1,
	HookOutputAction:  2,
	HookOutputTokens:  2,
	HookAllowStop:     1,
	HookStopNote:      1,
	HookRevise:        1,
}

// allowedUniversal are the only Starlark built-ins a policy may use.
var allowedUniversal = map[string]bool{
	"None": true, "True": true, "False": true,
	"min": true, "max": true, "abs": true,
}

// Constants returns the predeclared constants a policy and an operator rule
// can name.
func Constants() starlark.StringDict {
	d := starlark.StringDict{
		"KEEP":      starlark.String(Keep.String()),
		"MASK":      starlark.String(Mask.String()),
		"SUMMARIZE": starlark.String(Summarize.String()),
		"DROP":      starlark.String(Drop.String()),
		"TRIM":      starlark.String(OutputTrim.String()),
		"PREVIEW":   starlark.String(OutputPreview.String()),
	}
	for _, e := range Efforts {
		d[strings.ToUpper(string(e))] = starlark.String(e)
	}
	return d
}

var constants = func() starlark.StringDict {
	d := Constants()
	d.Freeze()
	return d
}()

// Starlark is a compiled policy. Its hooks are pure, loop-free Starlark
// functions; a hook it does not define, or that returns None, reports
// ErrUndefined so that the caller can defer to the default. Starlark is safe
// for concurrent use.
type Starlark struct {
	name   string
	source string
	hooks  map[string]*starlark.Function
}

// Compile parses and loads a policy. It rejects for and while loops,
// comprehensions, lambdas, load statements, top-level control flow,
// built-ins other than min, max and abs, hooks with the wrong number of
// parameters, and a source that defines no hook. Recursion fails when the
// hook runs.
func Compile(name, src string) (*Starlark, error) {
	opts := &syntax.FileOptions{}
	f, err := opts.Parse(name, src, 0)
	if err != nil {
		return nil, err
	}
	if err := checkSyntax(f); err != nil {
		return nil, err
	}
	prog, err := starlark.FileProgram(f, constants.Has)
	if err != nil {
		return nil, err
	}
	if err := checkBuiltins(f); err != nil {
		return nil, err
	}
	globals, err := prog.Init(newThread(name), constants)
	if err != nil {
		return nil, evalError(err)
	}
	globals.Freeze()

	p := &Starlark{name: name, source: src, hooks: make(map[string]*starlark.Function)}
	for _, hook := range Hooks {
		v, ok := globals[hook]
		if !ok {
			continue
		}
		fn, ok := v.(*starlark.Function)
		if !ok {
			return nil, fmt.Errorf("%s: %s must be a function, got %s", name, hook, v.Type())
		}
		if fn.NumParams() != hookParams[hook] || fn.HasVarargs() || fn.HasKwargs() {
			return nil, fmt.Errorf("%s: %s must take %d parameter(s), got %d",
				name, hook, hookParams[hook], fn.NumParams())
		}
		p.hooks[hook] = fn
	}
	if len(p.hooks) == 0 {
		return nil, fmt.Errorf("%s: defines none of the hooks %s", name, strings.Join(Hooks, ", "))
	}
	return p, nil
}

func checkSyntax(f *syntax.File) error {
	var err error
	reject := func(n syntax.Node, what string) {
		if err == nil {
			start, _ := n.Span()
			err = fmt.Errorf("%s: %s are not allowed in a policy", start, what)
		}
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n.(type) {
		case *syntax.ForStmt:
			reject(n, "for loops")
		case *syntax.WhileStmt:
			reject(n, "while loops")
		case *syntax.Comprehension:
			reject(n, "comprehensions")
		case *syntax.LambdaExpr:
			reject(n, "lambdas")
		case *syntax.LoadStmt:
			reject(n, "load statements")
		}
		return err == nil
	})
	return err
}

// checkBuiltins runs after resolution, which binds every identifier.
func checkBuiltins(f *syntax.File) error {
	var err error
	syntax.Walk(f, func(n syntax.Node) bool {
		id, ok := n.(*syntax.Ident)
		if !ok || err != nil {
			return err == nil
		}
		if b, ok := id.Binding.(*resolve.Binding); ok && b.Scope == resolve.Universal && !allowedUniversal[id.Name] {
			err = fmt.Errorf("%s: built-in %q is not available in a policy; use min, max and abs",
				id.NamePos, id.Name)
		}
		return err == nil
	})
	return err
}

func newThread(name string) *starlark.Thread {
	t := &starlark.Thread{
		Name:  name,
		Print: func(*starlark.Thread, string) {},
		Load: func(*starlark.Thread, string) (starlark.StringDict, error) {
			return nil, errors.New("load() is not allowed in a policy")
		},
	}
	t.SetMaxExecutionSteps(MaxSteps)
	return t
}

func evalError(err error) error {
	if evalErr, ok := errors.AsType[*starlark.EvalError](err); ok {
		return errors.New(evalErr.Backtrace())
	}
	return err
}

// Name returns the name the policy was compiled with.
func (p *Starlark) Name() string { return p.name }

// Source returns the policy source.
func (p *Starlark) Source() string { return p.source }

// Hash returns the hex SHA-256 of the policy source.
func (p *Starlark) Hash() string { return Hash(p.source) }

// Hash returns the hex SHA-256 of src.
func Hash(src string) string {
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:])
}

// Defines reports whether the policy defines hook.
func (p *Starlark) Defines(hook string) bool {
	_, ok := p.hooks[hook]
	return ok
}

// Defined returns the hooks the policy defines, in the order of Hooks.
func (p *Starlark) Defined() []string {
	var names []string
	for _, h := range Hooks {
		if p.Defines(h) {
			names = append(names, h)
		}
	}
	return names
}

func (p *Starlark) call(hook string, args ...starlark.Value) (starlark.Value, error) {
	fn, ok := p.hooks[hook]
	if !ok {
		return nil, ErrUndefined
	}
	v, err := starlark.Call(newThread(p.name+":"+hook), fn, args, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", hook, evalError(err))
	}
	if v == starlark.None {
		return nil, ErrUndefined
	}
	return v, nil
}

func (p *Starlark) callString(hook string, args ...starlark.Value) (string, error) {
	v, err := p.call(hook, args...)
	if err != nil {
		return "", err
	}
	s, ok := starlark.AsString(v)
	if !ok {
		return "", fmt.Errorf("%s: must return a string, got %s", hook, v.Type())
	}
	return s, nil
}

func (p *Starlark) callBool(hook string, args ...starlark.Value) (bool, error) {
	v, err := p.call(hook, args...)
	if err != nil {
		return false, err
	}
	b, ok := v.(starlark.Bool)
	if !ok {
		return false, fmt.Errorf("%s: must return True or False, got %s", hook, v.Type())
	}
	return bool(b), nil
}

func (p *Starlark) callEnum(hook string, allowed []string, args ...starlark.Value) (int, error) {
	s, err := p.callString(hook, args...)
	if err != nil {
		return 0, err
	}
	i := slices.Index(allowed, s)
	if i < 0 {
		return 0, fmt.Errorf("%s: must return one of %s, got %q", hook, strings.Join(allowed, ", "), s)
	}
	return i, nil
}

// Start runs the start hook.
func (p *Starlark) Start(s State) (string, error) {
	return p.callString(HookStart, StateValue(s))
}

// ShouldCompact runs the should_compact hook.
func (p *Starlark) ShouldCompact(s State) (bool, error) {
	return p.callBool(HookShouldCompact, StateValue(s))
}

// CompactAction runs the compact_action hook.
func (p *Starlark) CompactAction(b Step, s State) (Action, error) {
	i, err := p.callEnum(HookCompactAction, actionNames[:], StepValue(b), StateValue(s))
	return Action(i), err
}

// SummaryFocus runs the summary_focus hook.
func (p *Starlark) SummaryFocus(s State) (string, error) {
	return p.callString(HookSummaryFocus, StateValue(s))
}

// ChooseEffort runs the choose_effort hook.
func (p *Starlark) ChooseEffort(s State) (llmapi.ReasoningEffort, error) {
	names := make([]string, len(Efforts))
	for i, e := range Efforts {
		names[i] = string(e)
	}
	i, err := p.callEnum(HookChooseEffort, names, StateValue(s))
	if err != nil {
		return "", err
	}
	return Efforts[i], nil
}

// OutputAction runs the output_action hook.
func (p *Starlark) OutputAction(o Output, s State) (OutputAction, error) {
	i, err := p.callEnum(HookOutputAction, outputActionNames[:], OutputValue(o), StateValue(s))
	return OutputAction(i), err
}

// OutputTokens runs the output_tokens hook.
func (p *Starlark) OutputTokens(o Output, s State) (int, error) {
	v, err := p.call(HookOutputTokens, OutputValue(o), StateValue(s))
	if err != nil {
		return 0, err
	}
	n, ok := v.(starlark.Int)
	if !ok {
		return 0, fmt.Errorf("%s: must return an int, got %s", HookOutputTokens, v.Type())
	}
	i, ok := n.Int64()
	if !ok || i > 1<<31 || i < -1<<31 {
		return 0, fmt.Errorf("%s: %s is out of range", HookOutputTokens, n)
	}
	return int(i), nil
}

// AllowStop runs the allow_stop hook.
func (p *Starlark) AllowStop(s State) (bool, error) {
	return p.callBool(HookAllowStop, StateValue(s))
}

// StopNote runs the stop_note hook.
func (p *Starlark) StopNote(s State) (string, error) {
	return p.callString(HookStopNote, StateValue(s))
}

// Revise runs the revise hook.
func (p *Starlark) Revise(s State) (bool, error) {
	return p.callBool(HookRevise, StateValue(s))
}

// StateValue returns s as the frozen struct a hook receives.
func StateValue(s State) starlark.Value {
	return frozenStruct(starlark.StringDict{
		"ctx_tokens":           starlark.MakeInt(s.CtxTokens),
		"window":               starlark.MakeInt(s.Window),
		"tokens_after_compact": starlark.MakeInt(s.TokensAfterCompact),
		"compactions_this_run": starlark.MakeInt(s.CompactionsThisRun),
		"steps_since_compact":  starlark.MakeInt(s.StepsSinceCompact),
		"marks_since_compact":  starlark.MakeInt(s.MarksSinceCompact),
		"step":                 starlark.MakeInt(s.Step),
		"consecutive_errors":   starlark.MakeInt(s.ConsecutiveErrors),
		"recent_errors":        starlark.MakeInt(s.RecentErrors),
		"stop_refusals":        starlark.MakeInt(s.StopRefusals),
		"tokens_sent":          starlark.MakeInt(s.TokensSent),
		"tokens_received":      starlark.MakeInt(s.TokensReceived),
		"compact_excess":       starlark.MakeInt(s.CompactExcess),
		"compact_fallbacks":    starlark.MakeInt(s.CompactFallbacks),
	})
}

// StepValue returns b as the frozen struct a hook receives.
func StepValue(b Step) starlark.Value {
	return frozenStruct(starlark.StringDict{
		"id":                 starlark.String(b.ID),
		"tool":               starlark.String(b.Tool),
		"age":                starlark.MakeInt(b.Age),
		"tokens":             starlark.MakeInt(b.Tokens),
		"is_error":           starlark.Bool(b.IsError),
		"pinned":             starlark.Bool(b.Pinned),
		"in_current_subtask": starlark.Bool(b.InCurrentSubtask),
	})
}

// OutputValue returns o as the frozen struct a hook receives.
func OutputValue(o Output) starlark.Value {
	return frozenStruct(starlark.StringDict{
		"id":       starlark.String(o.ID),
		"tool":     starlark.String(o.Tool),
		"tokens":   starlark.MakeInt(o.Tokens),
		"is_error": starlark.Bool(o.IsError),
	})
}

func frozenStruct(d starlark.StringDict) starlark.Value {
	v := starlarkstruct.FromStringDict(starlarkstruct.Default, d)
	v.Freeze()
	return v
}

// Merge returns the source of a policy that takes the hooks src defines and
// keeps the ones only base defines, with the top-level definitions they
// use that src does not redefine. A nil base returns src.
func Merge(base *Starlark, src string) (string, error) {
	if base == nil {
		return src, nil
	}
	opts := &syntax.FileOptions{}
	next, err := opts.Parse("policy.star", src, 0)
	if err != nil {
		return "", err
	}
	prev, err := opts.Parse("policy.star", base.source, 0)
	if err != nil {
		return "", err
	}
	redefined := make(map[string]bool)
	for _, stmt := range next.Stmts {
		for _, name := range boundNames(stmt) {
			redefined[name] = true
		}
	}
	byName := make(map[string]syntax.Stmt)
	for _, stmt := range prev.Stmts {
		for _, name := range boundNames(stmt) {
			byName[name] = stmt
		}
	}
	carried := make(map[syntax.Stmt]bool)
	var pending []string
	for _, hook := range base.Defined() {
		if !redefined[hook] {
			pending = append(pending, hook)
		}
	}
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		stmt, ok := byName[name]
		if !ok || redefined[name] || carried[stmt] {
			continue
		}
		carried[stmt] = true
		syntax.Walk(stmt, func(n syntax.Node) bool {
			if id, ok := n.(*syntax.Ident); ok {
				pending = append(pending, id.Name)
			}
			return true
		})
	}
	if len(carried) == 0 {
		return src, nil
	}
	lines := strings.Split(base.source, "\n")
	var b strings.Builder
	b.WriteString(strings.TrimRight(src, "\n"))
	b.WriteString("\n\n# Kept from the previous version.\n")
	for _, stmt := range prev.Stmts {
		if !carried[stmt] {
			continue
		}
		start, end := stmt.Span()
		b.WriteString("\n")
		b.WriteString(strings.Join(lines[start.Line-1:end.Line], "\n"))
		b.WriteString("\n")
	}
	return b.String(), nil
}

// boundNames returns the top-level names a statement binds.
func boundNames(stmt syntax.Stmt) []string {
	switch stmt := stmt.(type) {
	case *syntax.DefStmt:
		return []string{stmt.Name.Name}
	case *syntax.AssignStmt:
		var names []string
		syntax.Walk(stmt.LHS, func(n syntax.Node) bool {
			if id, ok := n.(*syntax.Ident); ok {
				names = append(names, id.Name)
			}
			return true
		})
		return names
	}
	return nil
}
