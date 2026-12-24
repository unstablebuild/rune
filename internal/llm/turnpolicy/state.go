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

// Package turnpolicy decides when and how Rune Agent's turn mechanisms run:
// compaction, tool output shaping, reasoning effort and stopping. The agent
// loop owns the mechanisms and asks a Policy at each decision point. Default
// reproduces the fixed heuristics the loop used before policies existed; an
// agent-authored Starlark policy runs behind Guarded, which falls back to
// Default when a hook fails and clamps every result to the built-in
// invariants.
package turnpolicy

import (
	"fmt"
	"slices"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
)

// State is the read-only turn state the harness computes before each
// decision. Token counts are estimates; counters reset at the start of
// every Run unless noted.
type State struct {
	CtxTokens int // tokens the next request is expected to send
	Window    int // the model's context window, 0 when unknown
	// TokensAfterCompact is CtxTokens right after the last automatic
	// compaction this Run, 0 before one.
	TokensAfterCompact int
	// CompactionsThisRun counts the automatic compactions this Run, those
	// should_compact or a provider overflow started, including failed ones.
	// The compact tool's do not count.
	CompactionsThisRun int
	StepsSinceCompact  int // tool results recorded since the last compaction of any kind this Run
	MarksSinceCompact  int // subtask marks since the last compaction
	Step               int // completed model requests this Run
	ConsecutiveErrors  int // trailing tool results that were errors
	RecentErrors       int // errors among the last RecentWindow tool results
	StopRefusals       int // stops refused this Run, by the policy or the Stop hook
	TokensSent         int // tokens sent this Run, as the provider reported them
	TokensReceived     int // tokens received this Run, as the provider reported them
	// CompactExcess is the estimated tokens a compaction's summary request
	// must shed to fit the model that writes it. It is nonzero only while
	// compact_action is asked again to refit a rejected summary request.
	CompactExcess int
	// CompactFallbacks counts the compactions this Run whose summary the
	// compact model could not fit, so that the chat model wrote it.
	CompactFallbacks int
}

// RecentWindow is the number of trailing tool results State.RecentErrors
// counts over.
const RecentWindow = 10

// Step describes one tool call and its result in the transcript being
// compacted.
type Step struct {
	ID               string // the tool call ID
	Tool             string
	Age              int // steps after this one; the most recent step is 0
	Tokens           int // estimated tokens of the result
	IsError          bool
	Pinned           bool
	InCurrentSubtask bool // after the most recent subtask mark, or no mark exists
}

// Output describes a tool result before it enters the conversation.
type Output struct {
	ID      string // the tool call ID
	Tool    string
	Tokens  int // estimated tokens of the full result
	IsError bool
}

// EstimateTokens is the harness's token estimate for text: four bytes per
// token.
func EstimateTokens(s string) int { return len(s) / 4 }

// Action is what compaction does with a step.
type Action int

const (
	// Summarize folds the step into the compaction summary.
	Summarize Action = iota
	// Keep carries the step after the summary verbatim.
	Keep
	// Mask carries the step after the summary with its output replaced by a
	// placeholder that names the call to read back with read_output.
	Mask
	// Drop removes the step from the summary and the compacted transcript.
	Drop
)

var actionNames = [...]string{Summarize: "SUMMARIZE", Keep: "KEEP", Mask: "MASK", Drop: "DROP"}

func (a Action) String() string {
	if a >= 0 && int(a) < len(actionNames) {
		return actionNames[a]
	}
	return fmt.Sprintf("Action(%d)", int(a))
}

// OutputAction is how a tool result is shaped before it enters the
// conversation.
type OutputAction int

const (
	// OutputKeep leaves the result as the tool returned it, bounded only by
	// the hard output cap.
	OutputKeep OutputAction = iota
	// OutputTrim keeps the head and tail of the result within the policy's
	// token budget.
	OutputTrim
	// OutputPreview keeps only the head of the result within the policy's
	// token budget.
	OutputPreview
)

var outputActionNames = [...]string{OutputKeep: "KEEP", OutputTrim: "TRIM", OutputPreview: "PREVIEW"}

func (a OutputAction) String() string {
	if a >= 0 && int(a) < len(outputActionNames) {
		return outputActionNames[a]
	}
	return fmt.Sprintf("OutputAction(%d)", int(a))
}

// Efforts lists the reasoning efforts a policy may choose, from lowest to
// highest.
var Efforts = []llmapi.ReasoningEffort{
	llmapi.ReasoningEffortNone,
	llmapi.ReasoningEffortMinimal,
	llmapi.ReasoningEffortLow,
	llmapi.ReasoningEffortMedium,
	llmapi.ReasoningEffortHigh,
	llmapi.ReasoningEffortXHigh,
	llmapi.ReasoningEffortMax,
	llmapi.ReasoningEffortUltra,
}

// EffortRank orders reasoning efforts: a higher rank asks for more
// reasoning. The empty effort, which leaves the provider default in place,
// ranks as medium. An unknown effort ranks -1.
func EffortRank(e llmapi.ReasoningEffort) int {
	if e == "" {
		e = llmapi.ReasoningEffortMedium
	}
	return slices.Index(Efforts, e)
}
