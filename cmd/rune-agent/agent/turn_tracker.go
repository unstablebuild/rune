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

package agent

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/llm/turnpolicy"
)

// The turn tools, as agentools names them.
const (
	readOutputToolName = "read_output"
	pinToolName        = "pin"
	// markSubtaskTool is the tool whose calls delimit subtasks.
	markSubtaskTool = "mark_subtask"
)

// turnTracker computes the turn state a policy decides on and holds the
// dialogue's turn policy state. run owns it; the policy tools reach it from
// the tool goroutine through PolicyHost, so it is guarded.
type turnTracker struct {
	mu     sync.Mutex
	window int

	ctxTokens          int
	tokensAfterCompact int
	// awaitingCount is set by an automatic compaction so that the next
	// token count becomes tokensAfterCompact.
	awaitingCount bool
	// justCompacted is set by a compaction and cleared by the next model
	// response: until then there is nothing new to compact.
	justCompacted bool
	// compactions counts the automatic compactions started this Run,
	// including failed ones, so that a failure is not retried every request.
	compactions       int
	compactFallbacks  int // compactions this Run the compact model could not fit
	stepsSinceCompact int
	step              int

	recent            []bool // error flags of the last RecentWindow tool results
	consecutiveErrors int
	errored           map[string]bool // tool call IDs whose result was an error this Run

	stopRefusals    int
	stopHookBlocked bool // the Stop hook continued a stop this Run

	tokensSent     int
	tokensReceived int

	policy *turnpolicy.Starlark // nil decides as the default
	// record is the active policy's version and source; nil is the
	// default policy before any version.
	record *dialoguemanager.PolicyRecord
	// staged is the policy Propose accepted, which applies at the loop
	// boundary after the current tool batch.
	staged       *turnpolicy.Starlark
	stagedRecord *dialoguemanager.PolicyRecord
	// fallback and rules check a proposed policy.
	fallback turnpolicy.Default
	rules    []turnpolicy.Rule

	pins  []string
	marks []string
	// dirty reports turn state changes not yet persisted.
	dirty bool

	// authorReason is why the side-channel author should run at the next
	// loop boundary, empty when it should not.
	authorReason string
	// authoredAt is the iteration of the last side-channel authoring, or
	// -policyAuthorInterval before one.
	authoredAt int
	fallbacks  []string // hook failures this Run, as "hook: error"
}

func newTurnTracker(window int, fallback turnpolicy.Default, rules []turnpolicy.Rule) *turnTracker {
	return &turnTracker{
		window:     window,
		errored:    make(map[string]bool),
		fallback:   fallback,
		rules:      rules,
		authoredAt: -policyAuthorInterval,
	}
}

var _ PolicyHost = (*turnTracker)(nil)

// activate makes p, described by r, the active policy. A nil p with a
// non-nil r is the default policy at that version.
func (t *turnTracker) activate(p *turnpolicy.Starlark, r *dialoguemanager.PolicyRecord) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.policy, t.record = p, r
}

// activePolicy returns the active policy and its version.
func (t *turnTracker) activePolicy() (*turnpolicy.Starlark, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.policy, t.versionLocked()
}

func (t *turnTracker) versionLocked() int {
	if t.record == nil {
		return 0
	}
	return t.record.Version
}

// loadTurnState takes the pins and marks of a stored turn state.
func (t *turnTracker) loadTurnState(ts dialoguemanager.TurnState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pins = slices.Clone(ts.Pins)
	t.marks = slices.Clone(ts.Marks)
}

// turnState returns the turn state to persist. A configured starting
// policy is not persisted, so that a dialogue follows the configuration
// until a version of its own replaces it.
func (t *turnTracker) turnState() dialoguemanager.TurnState {
	t.mu.Lock()
	defer t.mu.Unlock()
	ts := dialoguemanager.TurnState{Pins: slices.Clone(t.pins), Marks: slices.Clone(t.marks)}
	if t.record != nil && t.record.Origin != policyOriginConfig {
		r := *t.record
		ts.Policy = &r
	}
	return ts
}

// takeDirty reports whether the turn state changed since the last call.
func (t *turnTracker) takeDirty() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	dirty := t.dirty
	t.dirty = false
	return dirty
}

// Pin implements PolicyHost.
func (t *turnTracker) Pin(id string) error {
	if id == "" {
		return errors.New("no tool call to pin")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !slices.Contains(t.pins, id) {
		t.pins = append(t.pins, id)
		t.dirty = true
	}
	return nil
}

// Mark implements PolicyHost.
func (t *turnTracker) Mark(note string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.marks = append(t.marks, note)
	t.dirty = true
	return nil
}

// Policy origins, as PolicyRecord.Origin records them.
const (
	policyOriginTool   = "tool"
	policyOriginSide   = "side"
	policyOriginUser   = "user"
	policyOriginConfig = "config"
)

// Propose implements PolicyHost.
func (t *turnTracker) Propose(source string) (int, []string, error) {
	return t.propose(source, policyOriginTool)
}

func (t *turnTracker) propose(source, origin string) (int, []string, error) {
	merged, err := turnpolicy.Merge(t.proposalBase(), source)
	if err != nil {
		return 0, nil, err
	}
	p, err := turnpolicy.Compile("policy.star", merged)
	if err != nil {
		return 0, nil, err
	}
	if ce := turnpolicy.Check(p, t.fallback, t.rules); ce != nil {
		return 0, nil, ce
	}
	return t.stage(p, origin), p.Defined(), nil
}

// proposalBase returns the policy a proposal revises: the staged one, else
// the active one.
func (t *turnTracker) proposalBase() *turnpolicy.Starlark {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stagedRecord != nil {
		return t.staged
	}
	return t.policy
}

// stage stages p, which passed the check, as the next version and returns
// that version. A nil p stages the default policy.
func (t *turnTracker) stage(p *turnpolicy.Starlark, origin string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	version := t.versionLocked()
	if t.stagedRecord != nil {
		version = t.stagedRecord.Version
	}
	t.staged = p
	t.stagedRecord = &dialoguemanager.PolicyRecord{Version: version + 1, Origin: origin}
	if p != nil {
		t.stagedRecord.Source, t.stagedRecord.Hash = p.Source(), p.Hash()
	}
	return version + 1
}

// Show implements PolicyHost.
func (t *turnTracker) Show() (int, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.record == nil {
		return 0, ""
	}
	return t.record.Version, t.record.Source
}

// activeRecord returns the active policy's record; version 0 is the
// default policy before any version.
func (t *turnTracker) activeRecord() dialoguemanager.PolicyRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.record == nil {
		return dialoguemanager.PolicyRecord{}
	}
	return *t.record
}

// takeStaged makes a staged policy the active one, reporting it. A nil
// policy is the default.
func (t *turnTracker) takeStaged() (*turnpolicy.Starlark, *dialoguemanager.PolicyRecord, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stagedRecord == nil {
		return nil, nil, false
	}
	t.policy, t.record = t.staged, t.stagedRecord
	t.staged, t.stagedRecord = nil, nil
	t.dirty = true
	return t.policy, t.record, true
}

// markDirty records a turn state change to persist.
func (t *turnTracker) markDirty() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.dirty = true
}

// steps returns the tool steps of messages, oldest first, as compaction
// decides on them.
func (t *turnTracker) steps(messages []llmapi.Message) []turnpolicy.Step {
	results := make(map[string]string)
	for _, m := range messages {
		if m.Role == llmapi.RoleTool {
			results[m.ToolCallID] = m.Content
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var steps []turnpolicy.Step
	lastMark := -1
	for _, m := range messages {
		if m.Role != llmapi.RoleAssistant {
			continue
		}
		for _, tc := range m.ToolCalls {
			content, ok := results[tc.ID]
			if !ok {
				continue
			}
			if tc.Function.Name == markSubtaskTool {
				lastMark = len(steps)
			}
			steps = append(steps, turnpolicy.Step{
				ID:      tc.ID,
				Tool:    tc.Function.Name,
				Tokens:  turnpolicy.EstimateTokens(content),
				IsError: t.errored[tc.ID],
				Pinned:  slices.Contains(t.pins, tc.ID),
			})
		}
	}
	for i := range steps {
		steps[i].Age = len(steps) - 1 - i
		steps[i].InCurrentSubtask = i > lastMark
	}
	return steps
}

// compactedTo takes the turn state a compaction persisted.
func (t *turnTracker) compactedTo(ts dialoguemanager.TurnState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pins = slices.Clone(ts.Pins)
	t.marks = nil
}

// policyToolName is the tool the acting model writes its policy with.
const policyToolName = "policy"

// policyReviseNote asks the acting model to revise its policy.
const policyReviseNote = "Your turn policy's revise hook asked for a revision. Review the policy " +
	"with the policy tool (action show) and load a revision if it no longer fits the task."

// policyAuthorInterval is the fewest iterations between two side-channel
// authorings in a Run.
const policyAuthorInterval = 5

// noteFallback records a hook failure, which the side-channel author
// revises.
func (t *turnTracker) noteFallback(hook string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fallbacks = append(t.fallbacks, hook+": "+err.Error())
	t.authorReason = "the " + hook + " hook failed"
}

// compactFellBack records a compaction whose summary the compact model
// could not fit, so that the model to, named as provider/name, wrote it.
// The side-channel author revises after one.
func (t *turnTracker) compactFellBack(to string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.compactFallbacks++
	t.authorReason = "compaction fell back to " + to
}

func (t *turnTracker) takeAuthorReason() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	reason := t.authorReason
	t.authorReason = ""
	return reason
}

func (t *turnTracker) mayAuthor(iteration int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return iteration-t.authoredAt >= policyAuthorInterval
}

func (t *turnTracker) authored(iteration int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.authoredAt = iteration
}

// digest describes the Run so far for the policy author.
func (t *turnTracker) digest(messages []llmapi.Message, reason string) string {
	s := t.state()
	var b strings.Builder
	fmt.Fprintf(&b, "Why now: %s.\n", reason)
	fmt.Fprintf(&b, "Requests this turn: %d.", s.Step)
	if s.Window > 0 {
		fmt.Fprintf(&b, " Context: %d%% of a %d-token window.", s.CtxTokens*100/s.Window, s.Window)
	}
	fmt.Fprintf(&b, " Automatic compactions this turn: %d", s.CompactionsThisRun)
	if s.TokensAfterCompact > 0 && s.Window > 0 {
		fmt.Fprintf(&b, " (context after the last: %d%%)", s.TokensAfterCompact*100/s.Window)
	}
	if s.CompactFallbacks > 0 {
		fmt.Fprintf(&b, ". Compaction fallbacks this turn: %d", s.CompactFallbacks)
	}
	fmt.Fprintf(&b, ".\nTool results since the last compaction: %d; subtask marks: %d; "+
		"consecutive errors: %d; errors in the last %d results: %d; refused stops: %d.\n",
		s.StepsSinceCompact, s.MarksSinceCompact, s.ConsecutiveErrors,
		turnpolicy.RecentWindow, s.RecentErrors, s.StopRefusals)

	counts := make(map[string]int)
	var tokens int
	for _, step := range t.steps(messages) {
		counts[step.Tool]++
		tokens += step.Tokens
	}
	if len(counts) > 0 {
		names := make([]string, 0, len(counts))
		for name := range counts {
			names = append(names, name)
		}
		slices.SortFunc(names, func(x, y string) int { return counts[y] - counts[x] })
		parts := make([]string, len(names))
		for i, name := range names {
			parts[i] = fmt.Sprintf("%s x%d", name, counts[name])
		}
		fmt.Fprintf(&b, "Tool results in the transcript (%d tokens): %s.\n", tokens, strings.Join(parts, ", "))
	}

	t.mu.Lock()
	fallbacks := slices.Clone(t.fallbacks)
	t.mu.Unlock()
	if len(fallbacks) > 0 {
		b.WriteString("Hook failures, decided by the default instead:\n")
		for _, f := range fallbacks {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}
	return b.String()
}

func (t *turnTracker) state() turnpolicy.State {
	t.mu.Lock()
	defer t.mu.Unlock()
	recentErrors := 0
	for _, e := range t.recent {
		if e {
			recentErrors++
		}
	}
	return turnpolicy.State{
		CtxTokens:          t.ctxTokens,
		Window:             t.window,
		TokensAfterCompact: t.tokensAfterCompact,
		CompactionsThisRun: t.compactions,
		StepsSinceCompact:  t.stepsSinceCompact,
		MarksSinceCompact:  len(t.marks),
		Step:               t.step,
		ConsecutiveErrors:  t.consecutiveErrors,
		RecentErrors:       recentErrors,
		StopRefusals:       t.stopRefusals,
		TokensSent:         t.tokensSent,
		TokensReceived:     t.tokensReceived,
		CompactFallbacks:   t.compactFallbacks,
	}
}

// observeTokens records the token count of the next request.
func (t *turnTracker) observeTokens(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ctxTokens = n
	if t.awaitingCount {
		t.awaitingCount = false
		t.tokensAfterCompact = n
	}
}

// canCompact reports whether the transcript has a model response that a
// compaction could shrink.
func (t *turnTracker) canCompact(messages []llmapi.Message) bool {
	t.mu.Lock()
	justCompacted := t.justCompacted
	t.mu.Unlock()
	if justCompacted {
		return false
	}
	for _, m := range messages {
		if m.Role == llmapi.RoleAssistant {
			return true
		}
	}
	return false
}

// startCompaction records an automatic compaction: one should_compact or a
// provider overflow started.
func (t *turnTracker) startCompaction() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.compactions++
	if t.compactions > 1 {
		t.authorReason = fmt.Sprintf("the turn compacted automatically %d times", t.compactions)
	}
}

// compacted records a compaction, or a cleared context, that replaced the
// transcript. auto marks an automatic compaction.
func (t *turnTracker) compacted(auto bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stepsSinceCompact = 0
	t.awaitingCount = auto
	t.justCompacted = true
}

// recordResponse records a completed model request.
func (t *turnTracker) recordResponse(u llmapi.Usage) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.step++
	t.tokensSent += u.TokensSent
	t.tokensReceived += u.TokensReceived
	t.justCompacted = false
}

// recordStep records a tool result as it enters the conversation.
func (t *turnTracker) recordStep(id string, isError bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stepsSinceCompact++
	if isError {
		t.consecutiveErrors++
		t.errored[id] = true
	} else {
		t.consecutiveErrors = 0
	}
	if len(t.recent) == turnpolicy.RecentWindow {
		t.recent = append(t.recent[:0], t.recent[1:]...)
	}
	t.recent = append(t.recent, isError)
}

// refuseStop records a refused stop. byHook marks a refusal by the Stop
// hook, which may refuse once per Run.
func (t *turnTracker) refuseStop(byHook bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopRefusals++
	if byHook {
		t.stopHookBlocked = true
	}
}

// stopHookMayBlock reports whether a Stop hook block is honored: once per
// Run, and only within the refusals I3 allows.
func (t *turnTracker) stopHookMayBlock() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.stopHookBlocked && t.stopRefusals < turnpolicy.MaxStopRefusals
}

func (t *turnTracker) stopHookActive() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopHookBlocked
}
