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

import "github.com/unstablebuild/rune-go-sdk/api/llmapi"

// Hook names, as a Starlark policy defines them.
const (
	HookStart         = "start"
	HookShouldCompact = "should_compact"
	HookCompactAction = "compact_action"
	HookSummaryFocus  = "summary_focus"
	HookChooseEffort  = "choose_effort"
	HookOutputAction  = "output_action"
	HookOutputTokens  = "output_tokens"
	HookAllowStop     = "allow_stop"
	HookStopNote      = "stop_note"
	HookRevise        = "revise"
)

// Hooks lists every hook name in the order the documentation presents them.
var Hooks = []string{
	HookStart, HookShouldCompact, HookCompactAction, HookSummaryFocus,
	HookChooseEffort, HookOutputAction, HookOutputTokens, HookAllowStop,
	HookStopNote, HookRevise,
}

// Policy decides when and how the turn mechanisms run. Implementations must
// be pure: the same inputs give the same decision.
type Policy interface {
	// Start returns guidance for the acting model, sent with every request
	// of the Run. Empty adds nothing.
	Start(s State) string
	// ShouldCompact reports whether to compact before the next request.
	ShouldCompact(s State) bool
	// CompactAction decides what a compaction does with step b.
	CompactAction(b Step, s State) Action
	// SummaryFocus returns guidance appended to the compaction instructions.
	SummaryFocus(s State) string
	// ChooseEffort returns the reasoning effort for the next request.
	ChooseEffort(s State) llmapi.ReasoningEffort
	// OutputAction decides how to shape tool result o, and the token budget
	// for OutputTrim and OutputPreview.
	OutputAction(o Output, s State) (OutputAction, int)
	// AllowStop reports whether the model may end its turn.
	AllowStop(s State) bool
	// StopNote returns the message that continues a refused stop. Empty
	// sends "Continue".
	StopNote(s State) string
	// Revise reports whether the policy should be revised.
	Revise(s State) bool
}

// DefaultCompactRatio is the context usage above which Default compacts
// when no ratio is configured.
const DefaultCompactRatio = 0.85

// Default is the built-in policy: it compacts once per Run when context
// usage reaches Ratio, summarizes every step except pinned ones, uses the
// chat's effort, trims outputs over DefaultOutputTokens to that budget,
// always allows a stop and never asks for revision. Trimming is cheap to
// undo: the full output is saved, and the agent reads the rest on demand.
type Default struct {
	Ratio  float64                // context usage that triggers compaction; <= 0 uses DefaultCompactRatio
	Effort llmapi.ReasoningEffort // the chat's effort
}

var _ Policy = Default{}

// Start implements Policy.
func (Default) Start(State) string { return "" }

// ShouldCompact implements Policy.
func (d Default) ShouldCompact(s State) bool {
	ratio := d.Ratio
	if ratio <= 0 {
		ratio = DefaultCompactRatio
	}
	return s.Window > 0 &&
		float64(s.CtxTokens)/float64(s.Window) >= ratio &&
		s.CompactionsThisRun == 0
}

// CompactAction implements Policy.
func (Default) CompactAction(b Step, _ State) Action {
	if b.Pinned {
		return Keep
	}
	return Summarize
}

// SummaryFocus implements Policy.
func (Default) SummaryFocus(State) string { return "" }

// ChooseEffort implements Policy.
func (d Default) ChooseEffort(State) llmapi.ReasoningEffort { return d.Effort }

// OutputAction implements Policy.
func (Default) OutputAction(o Output, _ State) (OutputAction, int) {
	if o.Tokens > DefaultOutputTokens {
		return OutputTrim, DefaultOutputTokens
	}
	return OutputKeep, 0
}

// AllowStop implements Policy.
func (Default) AllowStop(State) bool { return true }

// StopNote implements Policy.
func (Default) StopNote(State) string { return "" }

// Revise implements Policy.
func (Default) Revise(State) bool { return false }
