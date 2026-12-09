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
	"errors"
	"strconv"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
)

// Built-in invariant parameters. See Guarded.
const (
	// ForceCompactRatio is the context usage at which I1 forces the first
	// compaction of a Run.
	ForceCompactRatio = 0.95
	// AntiThrashRatio is the context usage below which I6 applies.
	AntiThrashRatio = 0.75
	// MaxStopRefusals is the number of stops I3 lets a Run refuse.
	MaxStopRefusals = 2
	// MinOutputTokens is the smallest output budget I5 allows.
	MinOutputTokens = 500
	// DefaultOutputTokens is the output budget when a policy trims or
	// previews without defining output_tokens, and the size above which
	// Default trims an output.
	DefaultOutputTokens = 1000
	// MaxGuidanceBytes bounds the text start, summary_focus and stop_note
	// return.
	MaxGuidanceBytes = 4000
)

// Guarded runs a compiled policy behind the built-in invariants. A hook the
// program does not define, or that returns None, defers to Fallback. A hook
// that fails, returns the wrong type or exceeds MaxSteps also defers to
// Fallback and is reported to Observe. Every result is then clamped:
//
//   - I1: compaction is forced once usage reaches ForceCompactRatio, or the
//     fallback's ratio if higher, unless the Run already compacted.
//   - I2: pinned steps and the two most recent steps are never masked or
//     dropped; they are kept.
//   - I3: a Run refuses at most MaxStopRefusals stops.
//   - I4: the effort is never higher than the fallback's, the chat's effort.
//   - I5: an output budget is at least MinOutputTokens.
//   - I6: below AntiThrashRatio, a compaction requires the context to have
//     grown to 4/3 of its size after the last compaction.
//
// Default satisfies every invariant, so a Guarded without a program decides
// exactly as Fallback does. A zero Fallback is Default{}.
type Guarded struct {
	Program  *Starlark // nil defers every hook to Fallback
	Fallback Default
	// Observe, when non-nil, is called after every hook the program
	// defines, with the clamped result. err is non-nil when the hook failed
	// and Fallback decided.
	Observe func(hook, result string, err error)
}

var _ Policy = Guarded{}

func (g Guarded) observe(hook string, result string, err error) {
	if g.Observe != nil {
		g.Observe(hook, result, err)
	}
}

// decide runs a hook through the program and reports whether the program
// decided. A failure is observed with the fallback's result by the caller.
func decide[T any](g Guarded, run func(*Starlark) (T, error)) (T, bool, error) {
	var zero T
	if g.Program == nil {
		return zero, false, nil
	}
	v, err := run(g.Program)
	if errors.Is(err, ErrUndefined) {
		return zero, false, nil
	}
	if err != nil {
		return zero, false, err
	}
	return v, true, nil
}

// Start implements Policy.
func (g Guarded) Start(s State) string {
	v, ok, err := decide(g, func(p *Starlark) (string, error) { return p.Start(s) })
	if !ok {
		v = g.Fallback.Start(s)
	}
	v = clampGuidance(v)
	g.report(HookStart, ok, err, v)
	return v
}

// ShouldCompact implements Policy.
func (g Guarded) ShouldCompact(s State) bool {
	v, ok, err := decide(g, func(p *Starlark) (bool, error) { return p.ShouldCompact(s) })
	if !ok {
		v = g.Fallback.ShouldCompact(s)
	}
	v = ClampShouldCompact(s, v, g.Fallback.Ratio)
	g.report(HookShouldCompact, ok, err, strconv.FormatBool(v))
	return v
}

// CompactAction implements Policy.
func (g Guarded) CompactAction(b Step, s State) Action {
	v, ok, err := decide(g, func(p *Starlark) (Action, error) { return p.CompactAction(b, s) })
	if !ok {
		v = g.Fallback.CompactAction(b, s)
	}
	v = ClampCompactAction(b, v)
	g.report(HookCompactAction, ok, err, b.ID+"="+v.String())
	return v
}

// SummaryFocus implements Policy.
func (g Guarded) SummaryFocus(s State) string {
	v, ok, err := decide(g, func(p *Starlark) (string, error) { return p.SummaryFocus(s) })
	if !ok {
		v = g.Fallback.SummaryFocus(s)
	}
	v = clampGuidance(v)
	g.report(HookSummaryFocus, ok, err, v)
	return v
}

// ChooseEffort implements Policy.
func (g Guarded) ChooseEffort(s State) llmapi.ReasoningEffort {
	v, ok, err := decide(g, func(p *Starlark) (llmapi.ReasoningEffort, error) { return p.ChooseEffort(s) })
	if !ok {
		v = g.Fallback.ChooseEffort(s)
	}
	v = ClampEffort(v, g.Fallback.Effort)
	g.report(HookChooseEffort, ok, err, string(v))
	return v
}

// OutputAction implements Policy.
func (g Guarded) OutputAction(o Output, s State) (OutputAction, int) {
	action, ok, err := decide(g, func(p *Starlark) (OutputAction, error) { return p.OutputAction(o, s) })
	tokens := 0
	if ok && action != OutputKeep {
		var tokErr error
		tokens, _, tokErr = decide(g, func(p *Starlark) (int, error) { return p.OutputTokens(o, s) })
		if tokErr != nil {
			ok, err = false, tokErr
		} else if tokens == 0 {
			tokens = DefaultOutputTokens
		}
	}
	if !ok {
		action, tokens = g.Fallback.OutputAction(o, s)
	}
	action, tokens = ClampOutput(action, tokens)
	g.report(HookOutputAction, ok, err, o.ID+"="+action.String()+":"+strconv.Itoa(tokens))
	return action, tokens
}

// AllowStop implements Policy.
func (g Guarded) AllowStop(s State) bool {
	v, ok, err := decide(g, func(p *Starlark) (bool, error) { return p.AllowStop(s) })
	if !ok {
		v = g.Fallback.AllowStop(s)
	}
	v = ClampAllowStop(s, v)
	g.report(HookAllowStop, ok, err, strconv.FormatBool(v))
	return v
}

// StopNote implements Policy.
func (g Guarded) StopNote(s State) string {
	v, ok, err := decide(g, func(p *Starlark) (string, error) { return p.StopNote(s) })
	if !ok {
		v = g.Fallback.StopNote(s)
	}
	v = clampGuidance(v)
	g.report(HookStopNote, ok, err, v)
	return v
}

// Revise implements Policy.
func (g Guarded) Revise(s State) bool {
	v, ok, err := decide(g, func(p *Starlark) (bool, error) { return p.Revise(s) })
	if !ok {
		v = g.Fallback.Revise(s)
	}
	g.report(HookRevise, ok, err, strconv.FormatBool(v))
	return v
}

func (g Guarded) report(hook string, decided bool, err error, result string) {
	if decided || err != nil {
		g.observe(hook, result, err)
	}
}

// ClampShouldCompact applies I1 and I6 to a compaction decision. ratio is
// the configured compaction ratio; I1 forces compaction at the higher of it
// and ForceCompactRatio.
func ClampShouldCompact(s State, want bool, ratio float64) bool {
	if s.Window <= 0 {
		return want
	}
	usage := float64(s.CtxTokens) / float64(s.Window)
	if want && usage < AntiThrashRatio && s.CompactionsThisRun > 0 &&
		s.CtxTokens*3 < s.TokensAfterCompact*4 {
		want = false
	}
	if usage >= max(ForceCompactRatio, ratio) && s.CompactionsThisRun == 0 {
		want = true
	}
	return want
}

// ClampCompactAction applies I2 to a compaction action.
func ClampCompactAction(b Step, a Action) Action {
	if (b.Pinned || b.Age < 2) && (a == Mask || a == Drop) {
		return Keep
	}
	if a < Summarize || a > Drop {
		return Summarize
	}
	return a
}

// ClampEffort applies I4: the effort is never higher than the chat's.
func ClampEffort(e, chat llmapi.ReasoningEffort) llmapi.ReasoningEffort {
	rank := EffortRank(e)
	if rank < 0 || rank > EffortRank(chat) {
		return chat
	}
	return e
}

// ClampOutput applies I5 to an output decision.
func ClampOutput(a OutputAction, tokens int) (OutputAction, int) {
	switch a {
	case OutputTrim, OutputPreview:
		return a, max(tokens, MinOutputTokens)
	default:
		return OutputKeep, 0
	}
}

// ClampAllowStop applies I3 to a stop decision.
func ClampAllowStop(s State, allow bool) bool {
	return allow || s.StopRefusals >= MaxStopRefusals
}

func clampGuidance(s string) string {
	if len(s) <= MaxGuidanceBytes {
		return s
	}
	cut := MaxGuidanceBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
