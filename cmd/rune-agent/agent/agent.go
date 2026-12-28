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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent/audit"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
	"unstable.build/rune/cmd/rune-agent/agent/utf8validate"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/hooks"
	"unstable.build/rune/cmd/rune-agent/llm/llmarg"
	"unstable.build/rune/internal/agentenv"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/ide/idelsp/languages"
	"unstable.build/rune/internal/llm"
	"unstable.build/rune/internal/llm/turnpolicy"
)

// Config holds agent configuration.
type Config struct {
	MaxIterations      int     // 0 means unlimited (the default); negative values use the default.
	MaxToolOutputBytes int     // 0 uses DefaultMaxToolOutputBytes.
	AutoCompactRatio   float64 // 0 uses defaultAutoCompactRatio.
	SystemPrompt       string
	Attribution        Attribution
	SessionKey         string
	AgentID            string
	// Model carries the fully-resolved entry the agent loop targets.
	// Name, Provider, and ContextWindow are all consulted by the loop;
	// callers obtain a populated ModelEntry by routing through
	// llmapi.Service.GetModel before constructing the Config.
	Model     llmapi.ModelEntry
	Workspace workspaceapi.URI
	SubAgent  bool // true for sub-agent dialogues spawned by agent tool calls.

	// ProjectInstructions holds the content loaded from project
	// instruction files (e.g. AGENTS.md). When non-empty it is
	// injected as a <project-instructions> XML block prepended to
	// the user message on every turn (not persisted).
	ProjectInstructions string

	// Hooks, when non-nil, dispatches Claude-Code-style hooks at
	// well-defined points in the agent loop (SessionStart,
	// PostToolUse, Stop, PreCompact, etc.). A nil runner is a no-op.
	Hooks *hooks.Runner

	// Prompter, when non-nil, is propagated to tool executions through
	// the context so that tools (e.g. bash) can block and ask the user
	// for input. A nil prompter is allowed; tools that need user input
	// must handle this case (typically by allowing the operation or
	// returning an error).
	Prompter Prompter

	// Tools restricts the skills the agent is shown, and is propagated to
	// tool executions through the context (see WithToolPolicy) so that
	// the sub-agents its tools spawn inherit it. The registry the agent
	// is given must already be restricted by it (see Registry.WithPolicy).
	Tools toolpolicy.Policy

	// Policy is the turn policy a dialogue starts with. Nil decides as
	// turnpolicy.Default with AutoCompactRatio.
	Policy *turnpolicy.Starlark

	// Audit, when non-nil, records the turn policy's decisions.
	Audit *audit.Store

	// Documents, when non-nil, stores the result of each tool call as a
	// document before the turn policy shortens it, so that the document
	// tools can read and search it later, after compaction and reopening
	// too. Without it, outputs are only bounded by MaxToolOutputBytes.
	Documents agentenv.Store

	// Rules are the operator's rules a turn policy must satisfy, besides
	// turnpolicy.Invariants, before it loads.
	Rules []turnpolicy.Rule

	// PolicyAuthor selects who writes the turn policy. The policy tool, when
	// registered, lets the acting model write it.
	PolicyAuthor PolicyAuthor
}

// PolicyAuthor selects who writes a dialogue's turn policy.
type PolicyAuthor string

const (
	// PolicyAuthorTool lets the acting model write the policy with the
	// policy tool, when it is registered. An empty PolicyAuthor does too.
	PolicyAuthorTool PolicyAuthor = "tool"
	// PolicyAuthorSide has a separate model, the PolicyModelAlias, write
	// the policy outside the acting transcript.
	PolicyAuthorSide PolicyAuthor = "side"
	// PolicyAuthorOff leaves the policy to the operator's configuration
	// and /policy. A dialogue stored with a policy that a model wrote is
	// back on the configured one.
	PolicyAuthorOff PolicyAuthor = "off"
)

// Memory represents a single recalled memory entry.
type Memory struct {
	ID      string // e.g. "recent-iterator-bug"
	Content string // the memory knowledge text
}

// MemoryRecaller retrieves relevant memories for the current context.
// Implementations should return (nil, nil) when no memories match.
type MemoryRecaller interface {
	Recall(ctx context.Context, files []string, task string, workspaceRoot string) ([]Memory, error)
}

// NoMemory returns a MemoryRecaller that always reports no memories.
// Use it for agents that have no memory system configured.
func NoMemory() MemoryRecaller { return noMemory{} }

type noMemory struct{}

func (noMemory) Recall(_ context.Context, _ []string, _ string, _ string) ([]Memory, error) {
	return nil, nil
}

// Agent orchestrates the agentic loop: LLM → tool call → result → repeat.
type Agent struct {
	mu              sync.Mutex // protects svc, config.Model, effort, speed, and maxOutputTokens
	svc             llmapi.Service
	registry        *Registry
	skillRegistry   *skills.SkillRegistry
	store           dialoguemanager.Store
	resources       sync.Map
	config          Config
	effort          llmapi.ReasoningEffort // session-level effort override
	speed           llmapi.Speed           // session-level inference speed
	maxOutputTokens int                    // session-level max-output-token override
	memory          MemoryRecaller
	// autoDiagDisabled records language ids (keyed by string) for which
	// auto-injected check_file_errors has been observed to fail because
	// diagnostics are unavailable for that language. Once disabled,
	// auto-diagnostics is skipped for that language for the rest of the
	// session.
	autoDiagDisabled sync.Map
	// trackers maps the dialogues with a Run in progress to its
	// *turnTracker, so that LoadPolicy can stage a policy in it.
	trackers sync.Map
	// pendingPolicy maps dialogues not stored yet to the
	// *dialoguemanager.PolicyRecord LoadPolicy gave them.
	pendingPolicy sync.Map
	// pendingOverrides maps dialogues not stored yet to the
	// dialoguemanager.Overrides SetOverrides gave them.
	pendingOverrides sync.Map
}

// SwapService replaces the LLM service and model used by the agent.
// It must be called between Run invocations, not during one.
func (a *Agent) SwapService(svc llmapi.Service, model llmapi.ModelEntry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.svc = svc
	a.config.Model = model
}

// provider returns the current provider name under the mutex.
func (a *Agent) provider() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config.Model.Provider
}

// Model returns the current model name.
func (a *Agent) Model() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config.Model.Name
}

// Provider returns the current provider name.
func (a *Agent) Provider() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config.Model.Provider
}

// ModelEntry returns the full ModelEntry the agent is currently bound to.
func (a *Agent) ModelEntry() llmapi.ModelEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config.Model
}

// Hooks returns the hook runner configured for this agent. NewAgent
// guarantees a non-nil runner: a runner with no configured hooks is
// a no-op.
func (a *Agent) Hooks() *hooks.Runner {
	return a.config.Hooks
}

// Workspace returns the workspace URI the agent is bound to. Callers
// must treat this as a potentially non-local URI (e.g. ssh://) — it
// is not safe to feed straight into local filesystem APIs.
func (a *Agent) Workspace() workspaceapi.URI {
	return a.config.Workspace
}

// SetEffort sets the session-level reasoning effort, which the user chose
// explicitly. An empty string clears it, so that requests run at
// EffectiveEffort.
func (a *Agent) SetEffort(effort llmapi.ReasoningEffort) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.effort = effort
}

// Effort returns the session-level reasoning effort the user chose, or the
// empty string when they chose none.
func (a *Agent) Effort() llmapi.ReasoningEffort {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.effort
}

// EffectiveEffort returns the reasoning effort the agent's requests run at:
// the session-level effort, else the effort of the alias the model was
// resolved from, else high when the model takes it (llm.Effort). It is
// empty when the model takes no effort.
func (a *Agent) EffectiveEffort() llmapi.ReasoningEffort {
	a.mu.Lock()
	defer a.mu.Unlock()
	return llm.Effort(a.config.Model, a.effort)
}

// SetSpeed sets the session-level inference speed. It survives model
// switches; a model that lacks the speed runs at standard speed. An empty
// string means standard.
func (a *Agent) SetSpeed(speed llmapi.Speed) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.speed = speed
}

// Speed returns the current session-level inference speed.
func (a *Agent) Speed() llmapi.Speed {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.speed
}

// SetMaxOutputTokens sets the session-level max-output-token override.
// A non-positive value means use the provider/config default.
func (a *Agent) SetMaxOutputTokens(n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.maxOutputTokens = n
}

// MaxOutputTokens returns the current session-level max-output-token override.
func (a *Agent) MaxOutputTokens() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.maxOutputTokens
}

// NewAgent creates a new Agent. Panics if skillRegistry is nil.
func NewAgent(
	svc llmapi.Service,
	registry *Registry,
	skillRegistry *skills.SkillRegistry,
	store dialoguemanager.Store,
	memory MemoryRecaller,
	config Config,
) *Agent {
	if skillRegistry == nil {
		panic("agent: skill registry must not be nil")
	}
	if memory == nil {
		panic("agent: memory must not be nil")
	}
	if config.MaxIterations < 0 {
		config.MaxIterations = 0
	}
	if config.Hooks == nil {
		// Auto-initialize so call sites can dispatch hooks
		// unconditionally; the empty config produces a no-op runner.
		config.Hooks = hooks.NewRunner(hooks.Config{}, nil, nil, "")
	}
	return &Agent{
		svc:           svc,
		registry:      registry,
		skillRegistry: skillRegistry,
		store:         store,
		memory:        memory,
		config:        config,
	}
}

// AddContextResource adds an editor resource to the agent's context.
func (a *Agent) AddContextResource(
	ctx context.Context, uri workspaceapi.URI, data string,
) error {
	a.resources.Store(uri, data)
	return nil
}

// RemoveContextResource removes an editor resource from the agent's context.
func (a *Agent) RemoveContextResource(
	ctx context.Context, uri workspaceapi.URI,
) error {
	_, loaded := a.resources.LoadAndDelete(uri)
	if !loaded {
		return fmt.Errorf("resource with URI %q not found", uri.String())
	}
	return nil
}

// resourceFiles extracts file paths from the agent's context resources.
func (a *Agent) resourceFiles() []string {
	var files []string
	a.resources.Range(func(k, _ any) bool {
		if uri, ok := k.(workspaceapi.URI); ok {
			files = append(files, uri.Path())
		}
		return true
	})
	return files
}

// RunOption configures optional parameters for Agent.Run.
type RunOption func(*runOptions)

type runOptions struct {
	skillName         string
	toolCallResults   []ToolCallResult
	attachments       []llmapi.ContentPart
	displayMessage    string
	displaySet        bool
	additionalContext string
	sender            string
}

// ToolCallResult represents a pre-computed tool call result that is
// injected into the message history before the first LLM call. This
// avoids redundant tool invocations when the caller already knows
// what files the agent will read.
type ToolCallResult struct {
	ToolName  string
	Arguments string
	Content   string
}

type toolCallInfo struct {
	call    llmapi.ToolCall
	tool    Tool
	found   bool
	summary string
	// script is the call whose tool invoked this one, for a nested
	// operation; empty for the model's own calls.
	script string
}

// operations runs the tools of an agent for the tools it runs, such as a
// script, as the agent loop runs the model's calls.
type operations struct {
	agent *Agent
	// calls numbers the nested calls, whose IDs extend their parent's.
	calls atomic.Int64
}

type executedToolCall struct {
	index    int
	info     toolCallInfo
	result   ToolResult
	duration time.Duration
}

// emptyToolResultPlaceholder stands in for a tool result that produced no
// textual output. Anthropic rejects an empty tool_result text block with
// "text content blocks must be non-empty", so the replayed content must
// always carry at least this marker.
const emptyToolResultPlaceholder = "(tool produced no output)"

const checkFileErrorsToolName = "check_file_errors"

// nonEmptyToolResult guarantees a tool-role message never carries empty
// content. A tool that writes nothing to stdout/stderr (e.g. `touch`)
// otherwise yields an empty tool_result that the provider rejects mid-turn.
func nonEmptyToolResult(content string) string {
	if content == "" {
		return emptyToolResultPlaceholder
	}
	return content
}

// WithSkillName sets the skill pre-loaded via slash command.
func WithSkillName(name string) RunOption {
	return func(o *runOptions) {
		o.skillName = name
	}
}

// WithToolCallResults injects pre-computed tool call results into the
// message history. The results appear as if the agent had already
// called these tools before its first LLM turn.
func WithToolCallResults(results []ToolCallResult) RunOption {
	return func(o *runOptions) {
		o.toolCallResults = results
	}
}

// WithAttachments sends the given content parts alongside the user
// message, carrying files the user attached to the chat.
func WithAttachments(parts []llmapi.ContentPart) RunOption {
	return func(o *runOptions) {
		o.attachments = parts
	}
}

// WithDisplayMessage sets the human-readable text persisted in Message.Content.
// The message passed to Run remains the model-facing text.
func WithDisplayMessage(message string) RunOption {
	return func(o *runOptions) {
		o.displayMessage = message
		o.displaySet = true
	}
}

// WithAdditionalContext prepends transient context to the provider request
// without persisting it in the dialogue.
func WithAdditionalContext(context string) RunOption {
	return func(o *runOptions) {
		o.additionalContext = context
	}
}

// WithSender stores name as the Name of the turn's user message, marking
// it as written by someone other than the user, such as "agent:<dialogue
// id>" for another chat's agent. The model text is kept in MultiContent.
func WithSender(name string) RunOption {
	return func(o *runOptions) {
		o.sender = name
	}
}

const peerSenderPrefix = "agent:"

// PeerSender returns the sender name of a message written by the agent of
// the chat dialogueID.
func PeerSender(dialogueID string) string {
	return peerSenderPrefix + dialogueID
}

// PeerFromSender returns the chat whose agent wrote a message with the
// sender name name, and false when the agent of no chat wrote it.
func PeerFromSender(name string) (string, bool) {
	id, ok := strings.CutPrefix(name, peerSenderPrefix)
	return id, ok && id != ""
}

func prependMessageText(msg llmapi.Message, prefix string) llmapi.Message {
	if prefix == "" {
		return msg
	}
	if len(msg.MultiContent) > 0 &&
		msg.MultiContent[0].Type == llmapi.ContentPartTypeText {
		msg.MultiContent = slices.Clone(msg.MultiContent)
		msg.MultiContent[0].Text = prefix + "\n\n" + msg.MultiContent[0].Text
		return msg
	}
	msg.Content = prefix + "\n\n" + msg.Content
	return msg
}

// Run executes the agentic loop for the given dialogue and user message.
// It returns an iterator of Events that the caller consumes to drive the UI.
func (a *Agent) Run(
	ctx context.Context, dialogueID string, message string, opts ...RunOption,
) iterator.Iterator[Event] {
	var options runOptions
	for _, o := range opts {
		o(&options)
	}

	ch := make(chan Event, 16)
	it := &channelIterator{ch: ch, done: make(chan struct{})}

	go debug.CapturePanicReport(func() {

		defer close(it.done)
		defer close(ch)
		a.run(ctx, ch, dialogueID, message, options)

	})

	return it
}

type readCoverage struct {
	coverage []ReadObservation
}

func (p *readCoverage) contains(o *ReadObservation) bool {
	if o == nil || o.Path == "" || o.StartLine < 0 || o.EndLine <= o.StartLine {
		return false
	}
	var spans [][2]int
	for _, old := range p.coverage {
		if old.Path != o.Path || old.ContentHash != o.ContentHash {
			continue
		}
		start, end := max(old.StartLine, o.StartLine), min(old.EndLine, o.EndLine)
		if start < end {
			spans = append(spans, [2]int{start, end})
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	end := o.StartLine
	for _, span := range spans {
		if span[0] > end {
			return false
		}
		end = max(end, span[1])
	}
	return end == o.EndLine
}

func (p *readCoverage) record(o *ReadObservation) {
	if o == nil || o.Path == "" || o.StartLine < 0 || o.EndLine <= o.StartLine {
		return
	}
	p.coverage = slices.DeleteFunc(p.coverage, func(old ReadObservation) bool {
		return old.Path == o.Path && old.ContentHash != o.ContentHash
	})
	// Prefer allowing a reread over retaining unbounded per-turn metadata.
	if len(p.coverage) == 256 {
		copy(p.coverage, p.coverage[1:])
		p.coverage = p.coverage[:255]
	}
	p.coverage = append(p.coverage, *o)
}

// visibleSkills returns the skills the agent is shown: none without a
// skill tool, and otherwise those its tool policy allows.
func (a *Agent) visibleSkills() []skills.Skill {
	if _, ok := a.registry.Get("skill", a.provider()); !ok {
		return nil
	}
	all := a.skillRegistry.List()
	visible := all[:0]
	for _, s := range all {
		if a.config.Tools.AllowsSkill(s.Name) {
			visible = append(visible, s)
		}
	}
	return visible
}

func (a *Agent) run(
	ctx context.Context, ch chan<- Event,
	dialogueID string, userMessage string, opts runOptions,
) {
	// If a skill was pre-loaded via slash command, prepare its
	// content for system-message injection. Re-invocations via the
	// skill tool are harmless and re-deliver the body, so no
	// activation tracking is required.
	var preloadedSkillMsg string
	if opts.skillName != "" {
		if skill, ok := a.skillRegistry.Get(opts.skillName); ok {
			preloadedSkillMsg = skills.FormatSkillContent(skill)
		}
	}

	ctx = audit.WithAuditDialogueID(ctx, dialogueID)
	log := slog.With("struct", "agent.Agent", "dialogueID", dialogueID)

	maxOutput := a.config.MaxToolOutputBytes
	if maxOutput <= 0 {
		maxOutput = DefaultMaxToolOutputBytes
	}

	// Load or create dialogue
	var isNew bool
	dialogue, err := a.store.Get(ctx, dialogueID)
	if err != nil {
		if !errors.Is(err, storageapi.ErrNotFound) {
			emit(ctx, ch, Event{Type: EventError, Error: fmt.Errorf("get dialogue: %w", err)})
			return
		}
		isNew = true
		// New dialogue: seed with system prompt
		dialogue.ID = dialogueID
		dialogue.WorkspaceURI = a.config.Workspace.String()
		dialogue.Messages = []llmapi.Message{
			{Role: llmapi.RoleSystem, Content: a.config.SystemPrompt},
		}
		log.Debug("new dialogue: added system prompt", "prompt", a.config.SystemPrompt)
	} else {
		log.Debug("found dialogue in storage: re-using",
			"messages", len(dialogue.Messages), "version", dialogue.Version,
			"ID", dialogue.ID, "updated", dialogue.UpdatedAt)
	}
	hasPersistedDialogue := !isNew

	// SessionStart context describes live session state, so it belongs in
	// the provider request but not in the durable user-authored turn.
	startRes := a.config.Hooks.Run(ctx, hooks.Payload{
		SessionID:     dialogueID,
		Cwd:           a.config.Workspace,
		HookEventName: hooks.EventSessionStart,
		Source:        sessionStartSource(isNew),
		Model:         a.config.Model.Name,
	})
	requestAdditionalContext := opts.additionalContext
	if startRes.AdditionalContext != "" {
		if requestAdditionalContext != "" {
			requestAdditionalContext = startRes.AdditionalContext + "\n\n" +
				requestAdditionalContext
		} else {
			requestAdditionalContext = startRes.AdditionalContext
		}
	}

	// Gather context resources in deterministic order. sync.Map.Range
	// iterates non-deterministically; sorting by URI string ensures the
	// system prompt prefix is stable across calls, which is critical for
	// prompt caching.
	type resourceEntry struct {
		uri     string
		content string
	}
	var resources []resourceEntry
	a.resources.Range(func(k, v any) bool {
		resources = append(resources, resourceEntry{
			uri:     fmt.Sprint(k),
			content: v.(string),
		})
		return true
	})
	sort.Slice(resources, func(i, j int) bool {
		return resources[i].uri < resources[j].uri
	})
	resourceMsgs := make([]llmapi.Message, 0, len(resources))
	for _, r := range resources {
		resourceMsgs = append(resourceMsgs, llmapi.Message{
			Role: llmapi.RoleSystem,
			Content: fmt.Sprintf("The file with URI %s is "+
				"in the user's context:\n```\n%s\n```", r.uri, r.content),
		})
		log.Debug("added file to context", "uri", r.uri, "size", len(r.content))
	}

	userMsg := newUserMessage(userMessage, opts)
	displayMessage := userMsg.Content

	// Build full message list
	messages := make([]llmapi.Message, 0,
		len(dialogue.Messages)+len(resourceMsgs)+1)
	messages = append(messages, dialogue.Messages...)
	messages = normalizeMessages(messages)
	messages = append(messages, resourceMsgs...)
	messages = append(messages, userMsg)

	// Track new messages for persistence.
	// For new dialogues, include the seeded system prompt so it is persisted.
	newMessages := make([]llmapi.Message, 0, len(dialogue.Messages)+1)
	if isNew {
		newMessages = append(newMessages, dialogue.Messages...)
	}
	newMessages = append(newMessages, userMsg)

	// Inject pre-computed tool call results so the agent starts with
	// these files already "read" — avoids redundant tool invocations.
	if len(opts.toolCallResults) > 0 {
		tcMsgs := buildToolCallMessages(opts.toolCallResults)
		messages = append(messages, tcMsgs...)
		newMessages = append(newMessages, tcMsgs...)
	}

	autoCompactRatio := a.compactRatio()

	// Track usage across the entire Run invocation, plus the portion not yet
	// checkpointed to durable storage.
	var usage llmapi.DialogueUsage
	var pendingUsage llmapi.DialogueUsage
	runStart := time.Now()
	checkpointStart := runStart

	contextWindow := a.config.Model.ContextWindow

	tracker := newTurnTracker(contextWindow, turnpolicy.Default{Ratio: autoCompactRatio}, a.config.Rules)
	tracker.loadTurnState(dialogue.TurnState)
	storedPolicy := a.startingPolicy(dialogueID, dialogue.TurnState.Policy, tracker)
	a.activateStoredPolicy(ctx, ch, tracker, storedPolicy)
	a.trackers.Store(dialogueID, tracker)
	// persistTurnState stores the turn state when it changed. Policy and
	// pin changes made after the last loop boundary are stored on exit.
	persistTurnState := func(ctx context.Context) {
		if !tracker.takeDirty() {
			return
		}
		ts := tracker.turnState()
		if err := a.store.SetTurnState(ctx, dialogueID, ts); err != nil {
			log.Warn("persist turn state", "error", err)
			return
		}
		dialogue.TurnState = ts
	}
	defer func() {
		a.trackers.CompareAndDelete(dialogueID, tracker)
		a.loadStaged(ctx, ch, dialogueID, tracker)
		persistTurnState(context.WithoutCancel(ctx))
	}()
	if a.config.PolicyAuthor == PolicyAuthorSide && storedPolicy == nil {
		a.authorSide(ctx, tracker, displayMessage, messages, 0, "the conversation started")
		a.loadStaged(ctx, ch, dialogueID, tracker)
	}
	pol := a.guardedPolicy(ctx, ch, dialogueID, tracker, autoCompactRatio)
	startNote := pol.Start(tracker.state())
	// reviseNote asks the acting model to revise its policy in the next
	// request, after revise(s) fired at a loop boundary.
	var reviseNote string

	// lastAPITokensSent caches the sent token count reported by the
	// provider in its most recent response. When available it is more
	// accurate than the local tiktoken estimate (especially for
	// non-OpenAI providers), so we prefer it for context-usage checks.
	// Falls back to CountTokens on the first iteration.
	var lastAPITokensSent int

	// response and reasoningResponse accumulate streamed text for the
	// fallback assistant message when doneData is absent. Declared outside
	// the loop so their internal buffers are reused across turns rather
	// than re-grown from zero on every iteration.
	var response strings.Builder
	var reasoningResponse strings.Builder

	// Recall relevant memories for this user message. The content is
	// injected into the user message at a fixed index inside the loop
	// (see below). Memory is recalled once per Run; "every turn" means
	// every user message / Run() call.
	recallStart := time.Now()
	recall := newRecallReporter(ctx, ch, recallStart, recallShowAfter)
	recallCtx := WithRecallReports(WithDialogueID(ctx, dialogueID), recall.report)
	memories, memErr := a.memory.Recall(recallCtx, a.resourceFiles(), displayMessage,
		a.config.Workspace.Path())
	recallDuration := time.Since(recallStart)
	reported, shown, note := recall.finish()
	if memErr != nil {
		log.Warn("memory recall failed", "error", memErr)
	} else {
		log.Debug("memory recall", "count", len(memories), "duration", recallDuration)
	}
	// A recall that never got under way, such as one with no memory
	// module, keeps its failure to the log.
	failed := memErr != nil && reported
	if ctx.Err() == nil && (len(memories) > 0 || shown || failed) {
		ev := Event{Type: EventMemoryRecall, Memories: memories, MemoryDuration: recallDuration, Text: note}
		if failed {
			ev.Error = memErr
		}
		emit(ctx, ch, ev)
	}
	memoryContent := FormatMemoryContent(memories)

	// userMsgIdx is the position of the user's message in `messages`.
	// Memory and project instructions are injected at this index every
	// iteration so the prefix content is stable for prompt caching.
	// The index accounts for any pre-computed tool results appended
	// after the user message, and is updated after compaction resets
	// `messages` to a shorter slice.
	userMsgIdx := len(messages) - 1
	if len(opts.toolCallResults) > 0 {
		userMsgIdx -= len(buildToolCallMessages(opts.toolCallResults))
	}

	// Snapshot tools once before the loop. Registry.Tools iterates
	// over a map, so calling it per-iteration would produce
	// non-deterministic ordering that busts the tools cache.
	tools := a.registry.Tools(a.provider())
	env := Environment{
		Workspace: a.config.Workspace,
		Dialogue:  dialogueID,
		Documents: a.config.Documents,
		Private:   dialogue.Private || dialoguemanager.IsPrivate(a.store),
	}
	env.Operations = &operations{agent: a}

	var transient []llmapi.Message
	var reads readCoverage
	var infos []toolCallInfo
	var toolMsgs []llmapi.Message
	// overflow is the provider's rejection of the last request as larger than
	// the context window, which its tokenizer can report even when our estimate
	// fits. The next iteration compacts and retries the request, and ends the
	// turn with this error if it cannot compact.
	var overflow error
	persistPending := func() bool {
		if len(newMessages) == 0 {
			return false
		}
		pendingUsage.TotalDuration = time.Since(checkpointStart)
		if !a.persistMessages(ctx, ch, dialogueID, dialogue, newMessages, pendingUsage) {
			return false
		}
		if hasPersistedDialogue {
			dialogue.Messages = append(dialogue.Messages, newMessages...)
		} else {
			dialogue.Messages = append([]llmapi.Message(nil), newMessages...)
			hasPersistedDialogue = true
		}
		newMessages = nil
		pendingUsage = llmapi.DialogueUsage{}
		checkpointStart = time.Now()
		return true
	}
	for i := 0; a.config.MaxIterations == 0 || i < a.config.MaxIterations; {
		log.Debug("agent loop iteration",
			"iteration", i, "messages", len(messages))

		// Build request messages with transient injections.
		// These are not persisted — they reflect live state each turn.
		reqMessages := messages

		// Re-scan skill directories so out-of-band installations
		// (e.g. after request_skill) are picked up immediately.
		// The skills list is sorted by name, so content is stable
		// unless a skill is actually installed or removed.
		a.skillRegistry.Reload()

		// Clear element slots before truncating: llmapi.Message holds Content
		// strings (potentially large) plus ToolCalls slice, and a bare [:0]
		// reslice would keep them reachable until overwritten.
		clear(transient)
		transient = transient[:0]
		instructions := CommitAttributionInstructions(a.ModelEntry(), a.config.Attribution)
		if instructions != "" {
			transient = append(transient, llmapi.Message{Role: llmapi.RoleSystem, Content: instructions})
		}
		if section := skillsPromptSection(a.visibleSkills()); section != "" {
			transient = append(transient, llmapi.Message{Role: llmapi.RoleSystem, Content: section})
		}
		if preloadedSkillMsg != "" {
			transient = append(transient, llmapi.Message{Role: llmapi.RoleSystem, Content: preloadedSkillMsg})
		}
		if startNote != "" {
			transient = append(transient, llmapi.Message{Role: llmapi.RoleSystem, Content: startNote})
		}
		if line := a.policyLine(tracker); line != "" {
			transient = append(transient, llmapi.Message{Role: llmapi.RoleSystem, Content: line})
		}
		if reviseNote != "" {
			transient = append(transient, llmapi.Message{Role: llmapi.RoleSystem, Content: reviseNote})
		}
		if len(transient) > 0 {
			req := make([]llmapi.Message, 0, len(reqMessages)+len(transient))
			req = append(req, reqMessages[0])
			req = append(req, transient...)
			req = append(req, reqMessages[1:]...)
			reqMessages = req
		}

		// Inject live context into the user message. It is transient — NOT
		// persisted. userMsgIdx
		// tracks the user message position and is updated after
		// compaction; transient insertion shifts it uniformly.
		if a.config.ProjectInstructions != "" || memoryContent != "" ||
			requestAdditionalContext != "" {
			if len(reqMessages) == len(messages) {
				reqMessages = slices.Clone(reqMessages)
			}
			idx := userMsgIdx
			if len(transient) > 0 {
				idx += len(transient)
			}
			var contextParts []string
			if a.config.ProjectInstructions != "" {
				contextParts = append(contextParts, "<project-instructions>\n"+
					a.config.ProjectInstructions+"\n</project-instructions>")
			}
			if memoryContent != "" {
				contextParts = append(contextParts,
					"<memory-context>\n"+memoryContent+"\n</memory-context>")
			}
			if requestAdditionalContext != "" {
				contextParts = append(contextParts, requestAdditionalContext)
			}
			reqMessages[idx] = prependMessageText(reqMessages[idx],
				strings.Join(contextParts, "\n\n"))
		}

		// Inject transient hint when approaching the context window limit.
		// Prefer the provider-reported sent token count from the last
		// completion — it reflects the actual tokenizer. Fall back to
		// the local tiktoken estimate on the first iteration or when
		// the provider did not report usage.
		tokenCount := lastAPITokensSent
		if tokenCount == 0 {
			tokenCount, _ = a.svc.CountTokens(a.config.Model, reqMessages)
			tokenCount += estimateToolDefTokens(tools)
		}
		contextUsage := float64(tokenCount) / float64(contextWindow)
		log.Debug("context window usage",
			"tokens", tokenCount,
			"context_window", contextWindow,
			"usage_pct", int(contextUsage*100),
		)
		tracker.observeTokens(tokenCount)
		pol.Fallback.Effort = a.EffectiveEffort()

		// The first request and a just-compacted request have no assistant
		// history to shrink. This also bounds retries if a summary cannot fit.
		hasPriorAssistant := tracker.canCompact(messages)
		shouldAutoCompact := overflow != nil ||
			(contextWindow > 0 && hasPriorAssistant && pol.ShouldCompact(tracker.state()))
		if shouldAutoCompact {
			if overflow != nil {
				log.Info("auto-compacting: provider rejected the request", "error", overflow)
			} else {
				_, version := tracker.activePolicy()
				log.Info("auto-compacting: the turn policy decided",
					"usage_pct", int(contextUsage*100),
					"policy_version", version,
				)
			}
			var compactErr error
			pcRes := a.config.Hooks.Run(ctx, hooks.Payload{
				SessionID:     dialogueID,
				Cwd:           a.config.Workspace,
				HookEventName: hooks.EventPreCompact,
				Trigger:       "auto",
			})
			if pcRes.Blocked() {
				log.Warn("auto-compact blocked by PreCompact hook", "reason", pcRes.Reason)
			} else {
				tracker.startCompaction()
				emit(ctx, ch, Event{Type: EventCompacting})
				// A failed compaction must leave dialogue as persisted, since
				// persistPending appends newMessages to it.
				d := dialogue
				d.Messages = messages
				d.TurnState = tracker.turnState()
				compacted, err := a.compact(ctx, ch, pol, tracker, d,
					pol.SummaryFocus(tracker.state()), lastAPITokensSent)
				if err == nil {
					tracker.compacted(true)
					tracker.compactedTo(compacted.TurnState)
					dialogue = compacted
					hasPersistedDialogue = true
					newMessages = nil
					messages = append(dialogue.Messages[:len(dialogue.Messages):len(dialogue.Messages)], resourceMsgs...)
					userMsgIdx = len(dialogue.Messages) - 1
					lastAPITokensSent = 0
					reads = readCoverage{}
					overflow = nil
					emit(ctx, ch, Event{Type: EventDone})
					continue
				}
				compactErr = err
			}
			if overflow != nil {
				if compactErr != nil {
					overflow = fmt.Errorf("%w; %w", overflow, compactErr)
				}
				emit(ctx, ch, Event{Type: EventError, Error: overflow})
				usage.TotalDuration = time.Since(runStart)
				persistPending()
				return
			}
			if compactErr != nil {
				log.Warn("auto-compact failed, continuing without compaction", "error", compactErr)
				emit(ctx, ch, Event{Type: EventError, Error: compactErr})
			}
		}
		// Retrying a rejection is pointless when this request already tried
		// compacting or has no assistant history to compact.
		canRetryOverflow := hasPriorAssistant && !shouldAutoCompact

		req := llmapi.Request{
			Messages:        reqMessages,
			PromptCacheKey:  dialogueID,
			Tools:           tools,
			ReasoningEffort: pol.ChooseEffort(tracker.state()),
			Speed:           a.Speed(),
			MaxOutputTokens: a.MaxOutputTokens(),
			TokenCount:      lastAPITokensSent,
		}

		emit(ctx, ch, Event{Type: EventInferenceStart})
		inferenceStart := time.Now()
		log.Debug("creating completion", "messages", len(reqMessages), "tools", len(tools))
		// Layer 1 wire safety net: scrub every outgoing string of
		// invalid UTF-8 bytes so the proto-go marshaller cannot
		// reject the request.
		sanitizeRequest(&req)
		it, err := a.svc.CreateCompletion(ctx, a.config.Model, req)
		log.Debug("created completion", "error", err, "duration", time.Since(inferenceStart))
		if err != nil {
			err = fmt.Errorf("create completion: %w", err)
			if canRetryOverflow && ctx.Err() == nil && isContextWindowExceeded(err) {
				overflow = err
				continue
			}
			emit(ctx, ch, Event{Type: EventError, Error: err})
			usage.TotalDuration = time.Since(runStart)
			persistPending()
			return
		}
		emit(ctx, ch, Event{Type: EventInferenceReady})

		response.Reset()
		reasoningResponse.Reset()
		var doneData *llmapi.DoneData
		firstContent := false

		// Consume stream
	stream:
		for {
			ev, ok := it.Next(ctx)
			if !ok {
				break
			}
			switch ev.Type {
			case llmapi.EventTextDelta:
				if !firstContent {
					firstContent = true
					emit(ctx, ch, Event{Type: EventFirstContent})
				}
				emit(ctx, ch, Event{Type: EventText, Text: ev.Text})
				response.WriteString(ev.Text)
			case llmapi.EventReasoningDelta:
				if !firstContent {
					firstContent = true
					emit(ctx, ch, Event{Type: EventFirstContent})
				}
				emit(ctx, ch, Event{Type: EventReasoning, Reasoning: ev.Reasoning})
				reasoningResponse.WriteString(ev.Reasoning)
			case llmapi.EventToolCallDone:
				// Streaming hint — full tool calls come via doneData.
			case llmapi.EventStreamDone:
				doneData = ev.DoneData
			case llmapi.EventRateLimitWarning:
				emit(ctx, ch, Event{Type: EventRateLimitWarning, RateLimit: ev.RateLimit})
			case llmapi.EventStreamReset:
				response.Reset()
				reasoningResponse.Reset()
				doneData = nil
				firstContent = false
				emit(ctx, ch, Event{Type: EventDone})
				emit(ctx, ch, Event{Type: EventInferenceStart})
			case llmapi.EventStreamError:
				log.Debug("stream error during inference",
					"error", ev.Error,
					"messages_sent", len(reqMessages),
					"response_so_far_len", response.Len(),
					"reasoning_so_far_len", reasoningResponse.Len(),
					"elapsed", time.Since(inferenceStart),
				)
				err = fmt.Errorf("stream: %w", ev.Error)
				break stream
			}
		}
		inferenceDuration := time.Since(inferenceStart)

		if err == nil {
			if iterErr := it.Err(); iterErr != nil {
				err = fmt.Errorf("stream: %w", iterErr)
			}
		}
		_ = it.Close()
		log.Debug("consumed completion response", "error", err, "duration", inferenceDuration)
		if err != nil {
			if canRetryOverflow && ctx.Err() == nil && isContextWindowExceeded(err) {
				overflow = err
				continue
			}
			emit(ctx, ch, Event{Type: EventError, Error: err})
			usage.TotalDuration = time.Since(runStart)
			persistPending()
			return
		}
		i++

		// Build assistant message from doneData (source of truth).
		var assistantMsg llmapi.Message
		var finishReason llmapi.FinishReason
		var completionUsage llmapi.Usage
		if doneData != nil {
			assistantMsg = doneData.Message
			finishReason = doneData.FinishReason
			completionUsage = doneData.Usage
		} else {
			assistantMsg = llmapi.Message{
				Role:             llmapi.RoleAssistant,
				Content:          response.String(),
				ReasoningContent: reasoningResponse.String(),
			}
		}
		// Cache provider-reported sent tokens for the next iteration's
		// context-usage check. Reset to 0 after compaction so the next
		// iteration falls back to CountTokens with the new message set.
		lastAPITokensSent = completionUsage.TokensSent
		tracker.recordResponse(completionUsage)

		if assistantMessageHasReplayableContent(assistantMsg) {
			messages = append(messages, assistantMsg)
			newMessages = append(newMessages, assistantMsg)
		}

		// Emit a snapshot of cumulative usage after each completion so
		// the TUI can display token counts in the status hint.
		{
			snapshot := usage
			snapshot.Add(completionUsage, 0, inferenceDuration, 0)
			snapshot.TotalDuration = time.Since(runStart)
			emit(ctx, ch, Event{
				Type:  EventUsageUpdate,
				Usage: snapshot,
				Context: ContextSnapshot{
					TokensSent:     completionUsage.TokensSent,
					TokensReceived: completionUsage.TokensReceived,
					Window:         contextWindow,
					AutoCompactAt:  int(float64(contextWindow) * autoCompactRatio),
				},
			})
		}

		switch finishReason {
		case llmapi.FinishReasonLength:
			// Output truncated by token limit. Persist the partial
			// assistant message (including any reasoning-only content)
			// so the user can continue the conversation.
			usage.Add(completionUsage, 0, inferenceDuration, 0)
			usage.TotalDuration = time.Since(runStart)
			pendingUsage.Add(completionUsage, 0, inferenceDuration, 0)
			persistPending()
			emit(ctx, ch, Event{
				Type:         EventDone,
				FinishReason: finishReason,
				Context: ContextSnapshot{
					TokensSent:     completionUsage.TokensSent,
					TokensReceived: completionUsage.TokensReceived,
					Window:         contextWindow,
					AutoCompactAt:  int(float64(contextWindow) * autoCompactRatio),
				},
			})
			log.Debug("agent loop done: output truncated", "reason", finishReason)
			return

		case llmapi.FinishReasonStop:
			// The policy may refuse the stop first; then the Stop hook may
			// block it, i.e. instruct the agent to keep going. The hook
			// gets one continuation per Run to prevent infinite loops: the
			// second invocation passes stop_hook_active=true and any
			// further block is ignored, as is any block past the refusals
			// I3 allows.
			refused, reason := false, ""
			if s := tracker.state(); !pol.AllowStop(s) {
				refused, reason = true, pol.StopNote(s)
				tracker.refuseStop(false)
			} else {
				mayBlock := tracker.stopHookMayBlock()
				stopRes := a.config.Hooks.Run(ctx, hooks.Payload{
					SessionID:      dialogueID,
					Cwd:            a.config.Workspace,
					HookEventName:  hooks.EventStop,
					StopHookActive: tracker.stopHookActive(),
				})
				if stopRes.Blocked() && mayBlock {
					refused, reason = true, stopRes.Reason
					tracker.refuseStop(true)
				}
			}
			if refused {
				if reason == "" {
					reason = "Continue"
				}
				contMsg := llmapi.Message{Role: llmapi.RoleUser, Content: reason}
				messages = append(messages, contMsg)
				newMessages = append(newMessages, contMsg)
				usage.Add(completionUsage, 0, inferenceDuration, 0)
				pendingUsage.Add(completionUsage, 0, inferenceDuration, 0)
				emit(ctx, ch, Event{Type: EventDone, FinishReason: finishReason})
				continue
			}
			usage.Add(completionUsage, 0, inferenceDuration, 0)
			usage.TotalDuration = time.Since(runStart)
			pendingUsage.Add(completionUsage, 0, inferenceDuration, 0)
			persistPending()
			emit(ctx, ch, Event{
				Type:         EventDone,
				FinishReason: finishReason,
				Context: ContextSnapshot{
					TokensSent:     completionUsage.TokensSent,
					TokensReceived: completionUsage.TokensReceived,
					Window:         contextWindow,
					AutoCompactAt:  int(float64(contextWindow) * autoCompactRatio),
				},
			})
			log.Debug("agent loop done", "reason", finishReason)
			return

		case llmapi.FinishReasonPause:
			// Anthropic paused a long-running turn (pause_turn). The partial
			// assistant message was already appended above; re-enter the loop
			// without running tools or emitting EventDone so the next
			// CreateCompletion re-sends the conversation and the model resumes.
			usage.Add(completionUsage, 0, inferenceDuration, 0)
			pendingUsage.Add(completionUsage, 0, inferenceDuration, 0)
			persistPending()
			log.Debug("agent loop paused: resuming", "reason", finishReason)
			continue

		case llmapi.FinishReasonRefusal:
			// The model declined to continue for safety reasons. This is
			// terminal: run the Stop hook for parity but do not honor any
			// continuation, then surface a distinct refusal event so the TUI
			// can render a refusal banner rather than a generic error.
			a.config.Hooks.Run(ctx, hooks.Payload{
				SessionID:     dialogueID,
				Cwd:           a.config.Workspace,
				HookEventName: hooks.EventStop,
			})
			usage.Add(completionUsage, 0, inferenceDuration, 0)
			usage.TotalDuration = time.Since(runStart)
			pendingUsage.Add(completionUsage, 0, inferenceDuration, 0)
			persistPending()
			emit(ctx, ch, Event{
				Type:         EventRefusal,
				FinishReason: finishReason,
				Context: ContextSnapshot{
					TokensSent:     completionUsage.TokensSent,
					TokensReceived: completionUsage.TokensReceived,
					Window:         contextWindow,
					AutoCompactAt:  int(float64(contextWindow) * autoCompactRatio),
				},
			})
			log.Warn("agent loop done: model refused", "reason", finishReason)
			return

		case llmapi.FinishReasonToolCall:
			if len(assistantMsg.ToolCalls) == 0 {
				emit(ctx, ch, Event{Type: EventError,
					Error: errors.New("tool_calls finish reason but no tool calls in message")})
				usage.Add(completionUsage, 0, inferenceDuration, 0)
				usage.TotalDuration = time.Since(runStart)
				pendingUsage.Add(completionUsage, 0, inferenceDuration, 0)
				persistPending()
				log.Warn("agent loop done: no tool calls in response", "reason", finishReason)
				return
			}

			toolsStart := time.Now()
			emit(ctx, ch, Event{Type: EventToolsStart})

			// 1. Resolve summaries and emit all EventToolCall events upfront.
			// Clear element slots: toolCallInfo holds a tool.Interface and
			// argument strings that would otherwise stay reachable past [:0].
			clear(infos)
			infos = infos[:0]
			// A tool in the batch that needs deterministic order makes the
			// whole batch run sequentially in call order, so file
			// operations on the same path cannot race (RUNE-AGENT-98).
			serialize := false
			for _, call := range assistantMsg.ToolCalls {
				log.Debug("tool call",
					"name", call.Function.Name,
					"args", call.Function.Arguments,
				)
				tool, found := a.registry.Get(call.Function.Name, a.provider())
				var summary string
				if found {
					summary = tool.Summary(call.Function.Arguments)
					serialize = serialize || tool.NeedsDeterministicOrder()
				}
				infos = append(infos, toolCallInfo{call: call, tool: tool, found: found, summary: summary})
			}
			for i, info := range infos {
				ev := Event{
					Type:        EventToolCall,
					ToolCallID:  info.call.ID,
					ToolName:    info.call.Function.Name,
					ToolArgs:    info.call.Function.Arguments,
					ToolSummary: info.summary,
					ToolQueued:  serialize && i > 0,
				}
				if !ev.ToolQueued {
					ev.ToolStartTime = time.Now()
				}
				emit(ctx, ch, ev)
			}
			lastFileCheck := a.lastFileChecks(infos)

			// 2. Fan out: launch all tool executions in parallel,
			// unless the batch is serialized.
			results := make(chan executedToolCall, len(infos))
			toolConversation := messages
			if serialize {
				toolConversation = slices.Clone(messages)
			}
			var wg sync.WaitGroup
			var ordered []func()
			for i, info := range infos {
				wg.Add(1)
				run := func() {
					func(i int, info toolCallInfo) {
						defer wg.Done()
						var result ToolResult
						var dur time.Duration
						if info.found {
							toolCtx := WithCurrentModel(ctx, a.ModelEntry())
							toolCtx = WithParentToolCallID(toolCtx, info.call.ID)
							toolCtx = WithHooks(toolCtx, a.config.Hooks)
							toolCtx = WithWorkspaceURI(toolCtx, a.config.Workspace)
							toolCtx = WithDialogueID(toolCtx, dialogueID)
							toolCtx = WithConversation(toolCtx, toolConversation)
							toolCtx = WithPrompter(toolCtx, a.config.Prompter)
							toolCtx = WithToolPolicy(toolCtx, a.config.Tools)
							toolCtx = WithEnvironment(toolCtx, env)
							toolCtx = WithPolicyHost(toolCtx, tracker)
							result, dur = a.runTool(toolCtx, env, info)
						} else {
							result = a.unknownTool(info.call.Function.Name)
						}
						// Ordered edits can refer to images produced earlier in this
						// batch, before fan-in persists the hidden user message.
						if serialize && !result.IsError {
							var images []llmapi.ContentPart
							for _, part := range result.MultiContent {
								if part.Type == llmapi.ContentPartTypeImageURL {
									images = append(images, part)
								}
							}
							if len(images) > 0 {
								toolConversation = append(toolConversation, llmapi.Message{Role: llmapi.RoleUser, MultiContent: images})
							}
						}
						results <- executedToolCall{index: i, info: info, result: result, duration: dur}
					}(i, info)
				}
				if serialize {
					ordered = append(ordered, run)
				} else {
					go debug.CapturePanicReport(run)
				}
			}
			if serialize {
				// Off this goroutine so the fan-in below reports each result
				// as its tool finishes, not once the whole batch has run.
				go debug.CapturePanicReport(func() {
					for i, run := range ordered {
						if i > 0 {
							emit(ctx, ch, Event{
								Type:          EventToolRunning,
								ToolCallID:    infos[i].call.ID,
								ToolName:      infos[i].call.Function.Name,
								ToolStartTime: time.Now(),
							})
						}
						run()
					}
				})
			}
			go debug.CapturePanicReport(func() {
				wg.Wait()
				close(results)
			})

			// 3. Fan in: collect results in completion order, emit EventToolResult.
			toolMsgs = slices.Grow(toolMsgs[:0], len(infos))[:len(infos)]
			clear(toolMsgs)
			compacted := false
			// Allocated per batch: the synthetic image message below keeps this
			// slice, so reusing it would overwrite images from earlier batches.
			var imageContentParts []llmapi.ContentPart
			var diagCandidates []executedToolCall
			endTurn := false
			for tr := range results {
				result := tr.result
				outAction, outTokens := turnpolicy.OutputKeep, 0
				// A result can be shortened only once its document holds
				// all of it, and one the smallest budget cannot shorten is
				// not worth asking about.
				if result.Descriptor != nil && len(result.Content) > minShapeBytes {
					outAction, outTokens = pol.OutputAction(turnpolicy.Output{
						ID:      tr.info.call.ID,
						Tool:    tr.info.call.Function.Name,
						Tokens:  turnpolicy.EstimateTokens(result.Content),
						IsError: result.IsError,
					}, tracker.state())
				}
				shapeToolResult(&result, outAction, outTokens, maxOutput)
				// Track successful apply_patch calls with touched files for auto-diagnostics.
				if !result.IsError && len(result.TouchedFiles) == 1 &&
					tr.info.call.Function.Name == "apply_patch" {
					diagCandidates = append(diagCandidates, tr)
				}

				// Handle compact: must be the sole tool call.
				if result.Compact {
					if len(assistantMsg.ToolCalls) > 1 {
						result = ToolResult{
							Content: "Compaction must be the only tool call in a response. " +
								"Call compact by itself without other tools.",
							IsError: true,
						}
					} else {
						// PreCompact (tool): a block here turns the
						// compact tool call into an error result.
						pcRes := a.config.Hooks.Run(ctx, hooks.Payload{
							SessionID:     dialogueID,
							Cwd:           a.config.Workspace,
							HookEventName: hooks.EventPreCompact,
							Trigger:       "tool",
						})
						if pcRes.Blocked() {
							result = ToolResult{
								Content: fmt.Sprintf("Compaction blocked by hook: %s", pcRes.Reason),
								IsError: true,
							}
						} else {
							emit(ctx, ch, Event{Type: EventCompacting})

							// Strip the trailing assistant message (the compact
							// tool call itself) — its tool result hasn't been
							// appended yet, and an unpaired tool_calls message
							// would cause an API error during summarization.
							compactD := dialogue
							compactD.Messages = messages[:len(messages)-1]
							compactD.TurnState = tracker.turnState()
							compactedDialogue, compactErr := a.compact(ctx, ch, pol, tracker, compactD,
								joinNonEmpty(result.CompactInstructions, pol.SummaryFocus(tracker.state())),
								lastAPITokensSent)
							if compactErr != nil {
								emit(ctx, ch, Event{Type: EventError, Error: compactErr})
								result = ToolResult{
									Content: fmt.Sprintf("Compaction failed: %v. Continue without compacting.", compactErr),
									IsError: true,
								}
							} else {
								tracker.compacted(false)
								tracker.compactedTo(compactedDialogue.TurnState)
								dialogue = compactedDialogue
								hasPersistedDialogue = true
								newMessages = nil
								messages = append(dialogue.Messages[:len(dialogue.Messages):len(dialogue.Messages)], resourceMsgs...)
								userMsgIdx = len(dialogue.Messages) - 1
								lastAPITokensSent = 0 // force re-count with compacted messages
								compacted = true
							}
						}
					}
				}

				// Handle clear context: reset to system prompt + tool result.
				if result.ClearContext {
					if len(assistantMsg.ToolCalls) > 1 {
						result = ToolResult{
							Content: "Clear context must be the only tool call in a response. " +
								"Call exit_plan_mode by itself without other tools.",
							IsError: true,
						}
					} else {
						clearD := dialogue
						clearD.TurnState = tracker.turnState()
						clearedMsgs, clearErr := a.clearContext(ctx, ch, result.ApprovedPlan, clearD)
						if clearErr != nil {
							result = ToolResult{
								Content: fmt.Sprintf("Clear context failed: %v. Continue without clearing.", clearErr),
								IsError: true,
							}
						} else {
							tracker.compacted(false)
							tracker.compactedTo(dialoguemanager.TurnState{})
							dialogue.Messages = clearedMsgs
							dialogue.ApprovedPlan = result.ApprovedPlan
							dialogue.TurnState = dialoguemanager.TurnState{Policy: clearD.TurnState.Policy}
							dialogue.Version = 1
							hasPersistedDialogue = true
							newMessages = nil
							messages = append(clearedMsgs[:len(clearedMsgs):len(clearedMsgs)], resourceMsgs...)
							userMsgIdx = len(clearedMsgs) - 1
							lastAPITokensSent = 0 // force re-count with cleared messages
							compacted = true      // reuse flag to skip normal message append
						}
					}
				}

				if !result.IsError && tr.info.call.Function.Name == "read_file" && reads.contains(result.ReadObservation) {
					o := result.ReadObservation
					result = ToolResult{
						IsError: true,
						Content: fmt.Sprintf("You’ve already read lines %d–%d of %q, and the file is unchanged. Use the content already in context or read a section containing new lines.", o.StartLine+1, o.EndLine, o.Path),
					}
				}
				emit(ctx, ch, Event{
					Type:         EventToolResult,
					ToolCallID:   tr.info.call.ID,
					ToolName:     tr.info.call.Function.Name,
					ToolOutput:   result.Content,
					ToolSummary:  tr.info.summary,
					IsError:      result.IsError,
					ToolDuration: tr.duration,
				})
				// PostToolUse hook: may block tool output, replacing
				// the content the model sees with a structured reason.
				result = a.postToolUse(ctx, env, tr.info.call, result)
				tracker.recordStep(tr.info.call.ID, result.IsError)
				if !result.IsError && tr.info.call.Function.Name == "read_file" {
					reads.record(result.ReadObservation)
				}
				if result.EndTurn {
					endTurn = true
				}
				toolMsgs[tr.index] = llmapi.Message{
					Role:       llmapi.RoleTool,
					Content:    nonEmptyToolResult(result.Content),
					Name:       tr.info.call.Function.Name,
					ToolCallID: tr.info.call.ID,
				}
				if len(result.MultiContent) > 0 {
					imageContentParts = append(imageContentParts, result.MultiContent...)
				}
			}

			toolMsgs, assistantMsg = a.injectAutoDiagnostics(
				ctx, ch, messages, newMessages, assistantMsg, toolMsgs,
				diagCandidates, lastFileCheck, maxOutput, log)

			toolCallDuration := time.Since(toolsStart)
			usage.Add(completionUsage, len(infos), inferenceDuration, toolCallDuration)
			pendingUsage.Add(completionUsage, len(infos), inferenceDuration, toolCallDuration)
			log.Debug("executed all tools: continuing loop",
				"duration", toolCallDuration)
			if compacted {
				reads = readCoverage{}
				// Signal a turn boundary so the TUI closes the
				// current Turn and resets streaming state before
				// the next LLM iteration begins.
				emit(ctx, ch, Event{Type: EventDone})
				continue // skip normal flow, next iteration uses compacted messages
			}

			// 4. Append tool messages in original order.
			messages = append(messages, toolMsgs...)
			newMessages = append(newMessages, toolMsgs...)

			// 5. Inject a synthetic user message for image content.
			// Neither OpenAI nor Anthropic supports images in tool-role
			// messages, so we carry the image data in a user message.
			if len(imageContentParts) > 0 {
				imgMsg := llmapi.Message{
					Role:         llmapi.RoleUser,
					MultiContent: imageContentParts,
				}
				messages = append(messages, imgMsg)
				newMessages = append(newMessages, imgMsg)
			}

			if endTurn {
				usage.TotalDuration = time.Since(runStart)
				persistPending()
				emit(ctx, ch, Event{
					Type:         EventDone,
					FinishReason: llmapi.FinishReasonStop,
					Context: ContextSnapshot{
						TokensSent:     completionUsage.TokensSent,
						TokensReceived: completionUsage.TokensReceived,
						Window:         contextWindow,
						AutoCompactAt:  int(float64(contextWindow) * autoCompactRatio),
					},
				})
				log.Debug("agent loop done: a tool ended the turn")
				return
			}

			persistPending()
			// The loop boundary: a policy the batch or the side-channel
			// author staged takes effect, and the turn state the batch
			// changed is persisted.
			reviseNote = a.revise(ctx, tracker, displayMessage, messages, i, pol.Revise(tracker.state()))
			if a.loadStaged(ctx, ch, dialogueID, tracker) {
				pol = a.guardedPolicy(ctx, ch, dialogueID, tracker, autoCompactRatio)
			}
			persistTurnState(ctx)
			// Continue loop — next iteration feeds tool results to LLM

		default:
			// Unexpected finish reason, persist and finish
			emit(ctx, ch, Event{Type: EventError,
				Error: fmt.Errorf("unexpected finish reason: %s", finishReason)})
			usage.Add(completionUsage, 0, inferenceDuration, 0)
			usage.TotalDuration = time.Since(runStart)
			pendingUsage.Add(completionUsage, 0, inferenceDuration, 0)
			persistPending()
			log.Warn("agent loop done: unexpected finish reason",
				"reason", finishReason,
				"text_len", len(assistantMsg.Content),
				"reasoning_len", len(assistantMsg.ReasoningContent),
				"tool_calls", len(assistantMsg.ToolCalls),
				"tokens_sent", completionUsage.TokensSent,
				"tokens_received", completionUsage.TokensReceived)
			return
		}
	}

	// Max iterations reached
	emit(ctx, ch, Event{Type: EventError,
		Error: fmt.Errorf("max iterations (%d) reached", a.config.MaxIterations)})
	usage.TotalDuration = time.Since(runStart)
	persistPending()
	log.Warn("agent loop done: reached max iterations", "max", a.config.MaxIterations)
}

func isContextWindowExceeded(err error) bool {
	if errors.Is(err, &llmapi.ErrContextWindowExceeded{}) {
		return true
	}
	// In-band stream errors cross llmrpc as text, including rejections
	// from providers whose tokenizer disagrees with our preflight count.
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "model context window exceeded") ||
		strings.Contains(msg, "context_length_exceeded") ||
		strings.Contains(msg, "input exceeds the context window") ||
		strings.Contains(msg, "maximum context length is") ||
		strings.Contains(msg, "prompt is too long:")
}

// normalizeMessages sanitizes a message slice loaded from storage so
// it forms a valid conversation for the LLM. It fixes two classes of
// problems that arise when a previous turn was interrupted:
//
//  1. Reasoning-only assistant messages: if the model was truncated
//     before producing any text, the message has ReasoningContent but
//     empty Content. APIs reject empty text content blocks, so the
//     reasoning is moved into Content.
//
//  2. Orphaned tool calls / results: an assistant message may contain
//     tool calls whose results were never persisted (e.g. the turn was
//     interrupted before tool execution). Conversely, tool result
//     messages may lack a preceding tool call. Anthropic also requires
//     tool results to appear in the immediately-following user turn, so
//     a matching result ID later in the transcript is still invalid.
//     Orphaned or non-adjacent tool calls are stripped from the assistant
//     message and orphaned or non-adjacent tool results are removed
//     entirely.
func normalizeMessages(messages []llmapi.Message) []llmapi.Message {
	// Mark only structurally valid tool-call pairs. A tool result is valid
	// only when it appears in the consecutive RoleTool message group that
	// immediately follows the assistant message containing its tool call.
	validToolCallIDs := make(map[int]map[string]struct{})
	validToolResultIndexes := make(map[int]struct{})
	// resultNameByIndex backfills a tool result's Name from its matching tool
	// call when the result omitted it. Gemini requires function_response.name,
	// and legacy sessions (or any missed injection site) may lack it.
	resultNameByIndex := make(map[int]string)
	for i := range messages {
		if messages[i].Role != llmapi.RoleAssistant || len(messages[i].ToolCalls) == 0 {
			continue
		}

		callIDs := make(map[string]struct{}, len(messages[i].ToolCalls))
		callNames := make(map[string]string, len(messages[i].ToolCalls))
		for _, tc := range messages[i].ToolCalls {
			callIDs[tc.ID] = struct{}{}
			callNames[tc.ID] = tc.Function.Name
		}

		seenResults := make(map[string]struct{}, len(messages[i].ToolCalls))
		for j := i + 1; j < len(messages) && messages[j].Role == llmapi.RoleTool; j++ {
			id := messages[j].ToolCallID
			if id == "" {
				continue
			}
			if _, ok := callIDs[id]; !ok {
				continue
			}
			if _, ok := seenResults[id]; ok {
				continue
			}

			seenResults[id] = struct{}{}
			validToolResultIndexes[j] = struct{}{}
			if messages[j].Name == "" {
				resultNameByIndex[j] = callNames[id]
			}
			if validToolCallIDs[i] == nil {
				validToolCallIDs[i] = make(map[string]struct{}, len(messages[i].ToolCalls))
			}
			validToolCallIDs[i][id] = struct{}{}
		}
	}

	n := 0
	for i := range messages {
		msg := &messages[i]

		// Strip orphaned or non-adjacent tool calls from assistant messages.
		if len(msg.ToolCalls) > 0 {
			kept := msg.ToolCalls[:0]
			for _, tc := range msg.ToolCalls {
				if _, ok := validToolCallIDs[i][tc.ID]; ok {
					kept = append(kept, tc)
				}
			}
			// Zero any slots beyond the new length so dropped ToolCall ID and
			// Arguments strings can be GC'd before the slice header is reused.
			clear(msg.ToolCalls[len(kept):])
			msg.ToolCalls = kept
		}

		// Drop orphaned or non-adjacent tool results.
		if msg.Role == llmapi.RoleTool {
			if _, ok := validToolResultIndexes[i]; !ok {
				continue
			}
			if name := resultNameByIndex[i]; name != "" {
				msg.Name = name
			}
		}

		if msg.Role == llmapi.RoleAssistant && !assistantMessageHasReplayableContent(*msg) {
			continue
		}

		messages[n] = *msg
		n++
	}
	return messages[:n]
}

func assistantMessageHasReplayableContent(msg llmapi.Message) bool {
	return msg.Content != "" ||
		len(msg.ToolCalls) > 0 ||
		len(msg.MultiContent) > 0 ||
		slices.ContainsFunc(msg.ReasoningBlocks, func(rb llmapi.ReasoningBlock) bool {
			return rb.Signature != "" || rb.Data != ""
		})
}

// lastFileChecks returns, per cleaned absolute path, the batch index of the
// last check_file_errors call on that file. Calls whose arguments do not
// resolve to a path are not recorded. Index order equals execution order
// because a batch containing apply_patch runs serially.
func (a *Agent) lastFileChecks(infos []toolCallInfo) map[string]int {
	var lastCheck map[string]int
	for i := range infos {
		if !infos[i].found || infos[i].call.Function.Name != checkFileErrorsToolName {
			continue
		}
		var args struct {
			Path     string `json:"path"`
			FilePath string `json:"file_path"`
		}
		if err := json.Unmarshal([]byte(infos[i].call.Function.Arguments), &args); err != nil {
			continue
		}
		p := cmp.Or(args.Path, args.FilePath)
		if p == "" {
			continue
		}
		expanded, err := workspaceapi.ExpandPathWithURI(p, a.config.Workspace)
		if err != nil {
			continue
		}
		if lastCheck == nil {
			lastCheck = map[string]int{}
		}
		lastCheck[filepath.Clean(expanded)] = i
	}
	return lastCheck
}

// injectAutoDiagnostics appends a synthetic check_file_errors call for each
// candidate apply_patch, unless lastFileCheck shows the model itself checked
// the touched file later in the same batch.
func (a *Agent) injectAutoDiagnostics(
	ctx context.Context,
	ch chan<- Event,
	messages []llmapi.Message,
	newMessages []llmapi.Message,
	assistantMsg llmapi.Message,
	toolMsgs []llmapi.Message,
	diagCandidates []executedToolCall,
	lastFileCheck map[string]int,
	maxOutput int,
	log *slog.Logger,
) ([]llmapi.Message, llmapi.Message) {
	if len(diagCandidates) == 0 {
		return toolMsgs, assistantMsg
	}

	diagTool, ok := a.registry.Get(checkFileErrorsToolName, a.provider())
	if !ok {
		return toolMsgs, assistantMsg
	}

	assistantIdx := len(messages) - 1
	for _, cand := range diagCandidates {
		filePath := cand.result.TouchedFiles[0]

		if i, ok := lastFileCheck[filepath.Clean(filePath)]; ok && i > cand.index {
			log.Debug("auto-diagnostics: skipping, file checked later in the batch",
				"file", filePath)
			continue
		}

		// Resolve the language id so the disable set can be keyed by it.
		// If the language cannot be determined we skip auto-injection
		// (the LSP would fail anyway) without polluting the disable set.
		langID, err := languages.LanguageForFile(filepath.Base(filePath))
		if err != nil {
			log.Debug("auto-diagnostics: skipping, unknown language",
				"file", filePath, "error", err)
			continue
		}
		if _, disabled := a.autoDiagDisabled.Load(langID); disabled {
			log.Debug("auto-diagnostics: skipping, language disabled this session",
				"file", filePath, "language", langID)
			continue
		}

		syntheticID := "auto-diag-" + cand.info.call.ID
		diagArgs := fmt.Sprintf(`{"path":%q}`, filePath)
		diagSummary := diagTool.Summary(diagArgs)

		syntheticCall := llmapi.ToolCall{
			ID:   syntheticID,
			Type: llmapi.ToolTypeFunction,
			Function: llmapi.FunctionCall{
				Name:      checkFileErrorsToolName,
				Arguments: diagArgs,
			},
		}
		assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, syntheticCall)

		// When the assistant message carries verbatim provider items
		// (Responses API replay), the converter prefers ProviderItems
		// over ToolCalls (see openai.responsesInputFromMessages). We
		// must also append a synthetic function_call provider item so
		// that the matching function_call_output we add below has its
		// referenced call present in the next request's input array.
		// Without this, the Codex/Responses backend rejects the
		// follow-up request with "No tool call found for function call
		// output with call_id auto-diag-...".
		if len(assistantMsg.ProviderItems) > 0 {
			syntheticItem, err := json.Marshal(map[string]any{
				"type":      "function_call",
				"call_id":   syntheticID,
				"name":      checkFileErrorsToolName,
				"arguments": diagArgs,
			})
			if err == nil {
				assistantMsg.ProviderItems = append(
					assistantMsg.ProviderItems, syntheticItem)
			} else {
				log.Warn("auto-diagnostics: failed to marshal synthetic provider item",
					"error", err)
			}
		}

		emit(ctx, ch, Event{
			Type:          EventToolCall,
			ToolCallID:    syntheticID,
			ToolName:      checkFileErrorsToolName,
			ToolArgs:      diagArgs,
			ToolSummary:   diagSummary,
			ToolStartTime: time.Now(),
		})

		diagStart := time.Now()
		diagResult := diagTool.Execute(
			WithParentToolCallID(WithCurrentModel(ctx, a.ModelEntry()), syntheticID),
			diagArgs,
		)
		diagDur := time.Since(diagStart)
		if !diagResult.IsError {
			diagResult.Content = TruncateMiddle(diagResult.Content, maxOutput)
		}

		log.Debug("auto-diagnostics",
			"file", filePath,
			"error", diagResult.IsError,
			"output", len(diagResult.Content),
			"duration", diagDur,
		)

		if diagResult.IsError && isDiagnosticsUnavailable(diagResult.Content) {
			a.autoDiagDisabled.Store(langID, struct{}{})
			log.Debug("auto-diagnostics: disabling for language this session",
				"language", langID, "file", filePath)
		}

		emit(ctx, ch, Event{
			Type:         EventToolResult,
			ToolCallID:   syntheticID,
			ToolName:     checkFileErrorsToolName,
			ToolOutput:   diagResult.Content,
			ToolSummary:  diagSummary,
			IsError:      diagResult.IsError,
			ToolDuration: diagDur,
		})

		toolMsgs = append(toolMsgs, llmapi.Message{
			Role:       llmapi.RoleTool,
			Content:    diagResult.Content,
			Name:       checkFileErrorsToolName,
			ToolCallID: syntheticID,
		})
	}

	messages[assistantIdx] = assistantMsg
	newMessages[len(newMessages)-1] = assistantMsg
	return toolMsgs, assistantMsg
}

// isDiagnosticsUnavailable reports whether a check_file_errors error
// message means diagnostics cannot be served for the file's language at
// all, as opposed to a transient or generic failure: no server is
// configured, none is running, or the server does not implement
// textDocument/diagnostic (e.g. clangd, which only publishes). Only error
// text survives the gRPC boundary, so it is matched instead of sentinels;
// method-not-found is matched case-insensitively because each server
// words it differently.
func isDiagnosticsUnavailable(content string) bool {
	return strings.Contains(content, "LSP is not supported yet") ||
		strings.Contains(content, "no language server") ||
		strings.Contains(strings.ToLower(content), "method not found")
}

func (a *Agent) persistMessages(
	ctx context.Context, ch chan<- Event, dialogueID string,
	dialogue dialoguemanager.Dialogue, newMessages []llmapi.Message,
	usage llmapi.DialogueUsage,
) bool {
	if len(newMessages) == 0 {
		return false
	}
	ctx, cancel := storageContext(ctx)
	defer cancel()
	if err := a.saveMessages(ctx, dialogueID, dialogue, newMessages, usage); err != nil {
		slog.Error("agent: persist messages", "error", err, "dialogueID", dialogueID)
		emit(ctx, ch, Event{Type: EventError, Error: fmt.Errorf(
			"persist messages: %w", err)})
		return false
	}
	return true
}

// AppendTurn saves to the dialogue a turn that ran without the agent, such
// as an agent skill the user invoked.
func (a *Agent) AppendTurn(
	ctx context.Context, dialogueID, message string,
	replies []llmapi.Message, opts ...RunOption,
) error {
	var options runOptions
	for _, o := range opts {
		o(&options)
	}
	ctx, cancel := storageContext(ctx)
	defer cancel()
	var newMessages []llmapi.Message
	dialogue, err := a.store.Get(ctx, dialogueID)
	switch {
	case errors.Is(err, storageapi.ErrNotFound):
		dialogue.ID = dialogueID
		newMessages = append(newMessages, llmapi.Message{Role: llmapi.RoleSystem, Content: a.config.SystemPrompt})
	case err != nil:
		return fmt.Errorf("get dialogue: %w", err)
	}
	newMessages = append(newMessages, newUserMessage(message, options))
	if len(options.toolCallResults) > 0 {
		newMessages = append(newMessages, buildToolCallMessages(options.toolCallResults)...)
	}
	for _, m := range replies {
		if m.Role == llmapi.RoleTool && len(m.MultiContent) == 0 {
			m.Content = nonEmptyToolResult(m.Content)
		}
		newMessages = append(newMessages, m)
	}
	return a.saveMessages(ctx, dialogueID, dialogue, newMessages, llmapi.DialogueUsage{})
}

func newUserMessage(message string, opts runOptions) llmapi.Message {
	display := message
	if opts.displaySet {
		display = opts.displayMessage
	}
	msg := llmapi.Message{Role: llmapi.RoleUser, Content: display}
	msg.Name = opts.sender
	if display != message || len(opts.attachments) > 0 || opts.sender != "" {
		// Providers that support content parts read MultiContent and
		// ignore Content, so the text has to be repeated as a part.
		msg.MultiContent = append(
			[]llmapi.ContentPart{{Type: llmapi.ContentPartTypeText, Text: message}},
			opts.attachments...)
	}
	return msg
}

func storageContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx.Err() == nil {
		return ctx, func() {}
	}
	slog.Debug("agent: persisting messages with background context")
	return context.WithTimeout(context.Background(), 10*time.Second)
}

func (a *Agent) saveMessages(
	ctx context.Context, dialogueID string, dialogue dialoguemanager.Dialogue,
	newMessages []llmapi.Message, usage llmapi.DialogueUsage,
) error {
	var overrides dialoguemanager.Overrides
	if v, ok := a.pendingOverrides.Load(dialogueID); ok {
		overrides = v.(dialoguemanager.Overrides)
	}
	err := a.store.Create(ctx, dialoguemanager.Dialogue{
		ID:           dialogueID,
		AgentID:      a.config.AgentID,
		Model:        a.config.Model.Name,
		WorkspaceURI: a.config.Workspace.String(),
		Overrides:    overrides,
		SubAgent:     a.config.SubAgent,
		Messages:     newMessages,
		Usage:        usage,
	})
	if err == nil {
		a.pendingOverrides.Delete(dialogueID)
	}
	if errors.Is(err, storageapi.ErrAlreadyExists) {
		err = a.store.AppendMessages(ctx, dialogue, newMessages, usage)
	}
	return err
}

// SetOverrides stores o as the model and effort the user chose for
// dialogueID, which it reopens with. A dialogue not stored yet is stored
// with them when its first messages are. It changes neither the model nor
// the effort the agent runs at.
func (a *Agent) SetOverrides(ctx context.Context, dialogueID string, o dialoguemanager.Overrides) error {
	err := a.store.SetOverrides(ctx, dialogueID, o)
	if errors.Is(err, storageapi.ErrNotFound) {
		a.pendingOverrides.Store(dialogueID, o)
		return nil
	}
	return err
}

// SummarizeMaxOutputTokens returns the output-token budget to use for a
// compaction summary. An explicit session override is respected; otherwise
// a default higher than the Anthropic 8192 fallback is used. Either way the
// budget is clamped to the model's documented ceiling so the request is not
// rejected: the session override is validated against the chat model, which
// need not be the model that summarizes.
func SummarizeMaxOutputTokens(sessionValue int, model llmapi.ModelEntry) int {
	ceiling := llmarg.MaxOutputTokens(model)
	if sessionValue > 0 {
		if ceiling > 0 {
			return min(sessionValue, ceiling)
		}
		return sessionValue
	}
	if ceiling > 0 {
		return min(defaultSummarizeMaxTokens, ceiling)
	}
	return 0
}

// compact summarizes d with the model CompactModelAlias names at the time
// of the call, persists the compacted dialogue, and returns it. pol decides
// what the compaction does with each tool step, and instructions are added
// to the summary prompt. tokenCount is the size of the chat model's last
// request as its provider reported it, 0 when unknown.
//
// When the compact model rejects the summary request as too large, the chat
// model summarizes it. When the chat model rejects it too, pol is asked
// again with State.CompactExcess, and the harness masks tool outputs until
// the request is estimated to fit the chat model; nothing is sent when it
// cannot be. A fallback emits EventCompactFallback, adds the same note after
// the summary and is counted in State.CompactFallbacks. Other errors do not
// fall back. EventCompacted is only emitted after persistence succeeds.
func (a *Agent) compact(
	ctx context.Context, ch chan<- Event, pol turnpolicy.Policy, t *turnTracker,
	d dialoguemanager.Dialogue, instructions string, tokenCount int,
) (dialoguemanager.Dialogue, error) {
	compactModel, err := llmarg.Resolve(ctx, a.svc, CompactModelAlias)
	if err != nil {
		return dialoguemanager.Dialogue{}, fmt.Errorf("compact: %w", err)
	}
	chat := a.ModelEntry()
	_, canTalk := a.registry.Get(TalkToAgentToolName, a.provider())
	summarize := func(
		model llmapi.ModelEntry, actions map[string]turnpolicy.Action, tokenCount int, note string,
	) (dialoguemanager.Dialogue, error) {
		msgs, archivedID, err := CompactDialogue(ctx, a.svc, model, a.store, d,
			WithMaxOutputTokens(SummarizeMaxOutputTokens(a.MaxOutputTokens(), model)),
			WithCompactInstructions(instructions),
			WithStepActions(actions),
			WithMaskedOutputs(a.maskedOutput(d.ID)),
			WithTokenCount(tokenCount),
			WithCompactNote(note),
			WithRecoveryTip(canTalk))
		if err != nil {
			return dialoguemanager.Dialogue{}, err
		}
		if note != "" {
			t.compactFellBack(llmarg.Qualify(model))
			emit(ctx, ch, Event{Type: EventCompactFallback, Text: note})
		}
		emit(ctx, ch, Event{Type: EventCompacted, ArchivedDialogueID: archivedID})
		compacted := d
		compacted.Messages = msgs
		compacted.TurnState = compactedTurnState(d.TurnState, actions)
		compacted.Version = 1
		return compacted, nil
	}
	tooLarge := func(err error) bool { return ctx.Err() == nil && isContextWindowExceeded(err) }

	actions := a.stepActions(pol, t, d.ID, d.Messages, t.state())
	compacted, first := summarize(compactModel, actions, 0, "")
	if first == nil {
		return compacted, nil
	}
	errs := fmt.Errorf("compact: %w", first)
	if !tooLarge(first) {
		return dialoguemanager.Dialogue{}, errs
	}
	rejection := first
	if compactModel.Provider != chat.Provider || compactModel.Name != chat.Name {
		compacted, err = summarize(chat, actions, tokenCount, compactFallbackNote(compactModel, chat, first, 0, false))
		if err == nil {
			return compacted, nil
		}
		errs = fmt.Errorf("%w; %s: %w", errs, llmarg.Qualify(chat), err)
		if !tooLarge(err) {
			return dialoguemanager.Dialogue{}, errs
		}
		rejection = err
	}
	refit, masked, err := a.refit(pol, t, d, actions, instructions, chat.ContextWindow, rejection)
	if err != nil {
		return dialoguemanager.Dialogue{}, fmt.Errorf("%w; %w", errs, err)
	}
	// The refit's messages differ from those the chat model's provider
	// counted, and its target leaves room for that count to drift.
	compacted, err = summarize(chat, refit, 0, compactFallbackNote(compactModel, chat, first, masked, true))
	if err != nil {
		return dialoguemanager.Dialogue{}, fmt.Errorf("%w; %s with %s masked: %w",
			errs, llmarg.Qualify(chat), toolOutputs(masked), err)
	}
	return compacted, nil
}

// compactRefitPercent is the share of the window, in percent, a refitted
// summary request aims for, which leaves room for the provider counting
// more than the harness estimates.
const compactRefitPercent = 85

// refit returns the step actions of a summary request that is estimated to
// fit a window that rejected the request actions describes, and how many
// tool outputs they mask that actions did not. pol decides first, asked
// again with State.CompactExcess; when its actions do not shed the excess,
// the steps it left to the summary that I2 lets be masked are masked,
// outside the current subtask first, then the largest and the oldest
// first. The output of every masked step is saved so that it can be read
// back. It fails when the excess cannot be shed.
func (a *Agent) refit(
	pol turnpolicy.Policy, t *turnTracker, d dialoguemanager.Dialogue,
	actions map[string]turnpolicy.Action, instructions string, window int, rejection error,
) (map[string]turnpolicy.Action, int, error) {
	if a.config.Documents == nil {
		return nil, 0, errors.New("no tool output can be masked: tool outputs are not stored as documents")
	}
	s := t.state()
	summarized, _ := splitSteps(d.Messages, actions, nil)
	s.CompactExcess = compactExcess(
		estimateMessages(summaryMessages(summarized, instructions)), rejection, s.CtxTokens, window)
	refit := a.stepActions(pol, t, d.ID, d.Messages, s)

	steps := t.steps(d.Messages)
	shed := 0
	for _, b := range steps {
		if actions[b.ID] == turnpolicy.Summarize {
			shed += b.Tokens
		}
		if refit[b.ID] == turnpolicy.Summarize {
			shed -= b.Tokens
		}
	}
	candidates := slices.DeleteFunc(steps, func(b turnpolicy.Step) bool {
		return refit[b.ID] != turnpolicy.Summarize ||
			turnpolicy.ClampCompactAction(b, turnpolicy.Mask) != turnpolicy.Mask
	})
	slices.SortStableFunc(candidates, func(x, y turnpolicy.Step) int {
		if x.InCurrentSubtask != y.InCurrentSubtask {
			if y.InCurrentSubtask {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(y.Tokens, x.Tokens); c != 0 {
			return c
		}
		return cmp.Compare(y.Age, x.Age)
	})
	for _, b := range candidates {
		if shed >= s.CompactExcess {
			break
		}
		refit[b.ID] = turnpolicy.Mask
		shed += b.Tokens
	}
	switch {
	case shed >= s.CompactExcess:
	case len(candidates) == 0:
		return nil, 0, errors.New("no tool output can be masked")
	default:
		return nil, 0, fmt.Errorf("masking every tool output that may be masked "+
			"cannot shed the %d tokens the summary request must shed to fit", s.CompactExcess)
	}
	a.saveMasked(d.ID, d.Messages, refit)
	masked := 0
	for id, act := range refit {
		if act == turnpolicy.Mask && actions[id] != turnpolicy.Mask {
			masked++
		}
	}
	return refit, masked, nil
}

// compactExcess returns the estimated tokens a summary request, estimated
// at estimate tokens, must shed to take compactRefitPercent of the window
// that rejected it. The counts of a typed rejection measure how far over
// the window the request was; a rejection without them is taken to be
// at the window, or at ctxTokens when larger.
func compactExcess(estimate int, rejection error, ctxTokens, window int) int {
	count, limit := max(ctxTokens, window), window
	if cw, ok := errors.AsType[*llmapi.ErrContextWindowExceeded](rejection); ok && cw.Count > 0 && cw.Max > 0 {
		count, limit = cw.Count, cw.Max
	}
	if limit <= 0 || count < limit {
		count, limit = 1, 1
	}
	num := estimate * (100*count - compactRefitPercent*limit)
	den := 100 * count
	return (num + den - 1) / den
}

// estimateMessages is the harness's token estimate of messages.
func estimateMessages(messages []llmapi.Message) int {
	n := 0
	for _, m := range messages {
		n += turnpolicy.EstimateTokens(m.Content)
		for _, tc := range m.ToolCalls {
			n += turnpolicy.EstimateTokens(tc.Function.Arguments)
		}
	}
	return n
}

// compactFallbackNote describes a compaction whose summary request compact
// rejected with first, so that chat summarized it. refit marks a request
// refitted to chat, and masked counts the tool outputs the refit masked.
func compactFallbackNote(compact, chat llmapi.ModelEntry, first error, masked int, refit bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s could not fit this conversation (%v), so ", llmarg.Qualify(compact), first)
	if compact.Provider == chat.Provider && compact.Name == chat.Name {
		b.WriteString("it summarized it")
	} else {
		fmt.Fprintf(&b, "%s summarized it", llmarg.Qualify(chat))
	}
	switch {
	case masked > 0:
		fmt.Fprintf(&b, " with %s masked. Their documents keep them: document_read reads them back.",
			toolOutputs(masked))
	case refit:
		b.WriteString(" with fewer tool outputs.")
	default:
		b.WriteString(".")
	}
	return b.String()
}

func toolOutputs(n int) string {
	if n == 1 {
		return "1 tool output"
	}
	return strconv.Itoa(n) + " tool outputs"
}

// extractSkillContent finds tool results containing activated skill content
// and converts them to system messages for re-injection after compaction.
func extractSkillContent(messages []llmapi.Message) []llmapi.Message {
	var result []llmapi.Message
	seen := make(map[string]bool)
	for _, m := range messages {
		if m.Role != llmapi.RoleTool || !strings.Contains(m.Content, "<skill_content ") {
			continue
		}
		if seen[m.Content] {
			continue
		}
		seen[m.Content] = true
		result = append(result, llmapi.Message{
			Role:    llmapi.RoleSystem,
			Content: m.Content,
		})
	}
	return result
}

func approvedPlanMessages(plan *dialoguemanager.ApprovedPlan) []llmapi.Message {
	if plan == nil {
		return nil
	}
	return []llmapi.Message{{
		// Anchor the conversation with a user turn so subsequent
		// assistant tool_use turns are valid for providers that require
		// strict user/assistant alternation (e.g. Anthropic). System
		// messages are extracted out of the messages array by those
		// providers, so an assistant tool_use directly after the system
		// prompt would produce
		//
		//   "messages.0: tool_use ids were found without tool_result
		//   blocks immediately after"
		//
		// when the conversation resumes from compaction or after a
		// cleared exit_plan_mode turn.
		Role:    llmapi.RoleUser,
		Content: fmt.Sprintf("Plan approved. Saved to %s\n\n%s", plan.Path, plan.Body),
	}}
}

// clearContext replaces the conversation with just a system prompt and
// the approved-plan as a user-anchor message, archives the old messages,
// and overwrites the current dialogue in-place. The dialogue ID never
// changes. The plan is also persisted as out-of-band metadata so it
// survives further compactions.
func (a *Agent) clearContext(
	ctx context.Context, ch chan<- Event,
	approvedPlan *dialoguemanager.ApprovedPlan,
	d dialoguemanager.Dialogue,
) ([]llmapi.Message, error) {
	archivedID, err := NextArchivedID(ctx, a.store, d.ID)
	if err != nil {
		emit(ctx, ch, Event{Type: EventError, Error: fmt.Errorf("clear context: archive: %v", err)})
		return nil, err
	}

	clearedMsgs := append(
		[]llmapi.Message{{Role: llmapi.RoleSystem, Content: a.config.SystemPrompt}},
		approvedPlanMessages(approvedPlan)...,
	)

	if err := a.store.ArchiveAndReplace(ctx, dialoguemanager.ArchiveAndReplaceParams{
		Dialogue:           d,
		ArchivedDialogueID: archivedID,
		Messages:           clearedMsgs,
		ApprovedPlan:       approvedPlan,
		TurnState:          dialoguemanager.TurnState{Policy: d.TurnState.Policy},
	}); err != nil {
		emit(ctx, ch, Event{Type: EventError, Error: fmt.Errorf("clear context: %v", err)})
		return nil, err
	}

	emit(ctx, ch, Event{Type: EventCompacted, ArchivedDialogueID: archivedID})
	return clearedMsgs, nil
}

// stepActions asks pol, given s, what a compaction of messages does with
// each step, and saves the output of each masked step. Summarized steps are
// left out.
func (a *Agent) stepActions(
	pol turnpolicy.Policy, t *turnTracker, dialogueID string, messages []llmapi.Message, s turnpolicy.State,
) map[string]turnpolicy.Action {
	actions := make(map[string]turnpolicy.Action)
	for _, b := range t.steps(messages) {
		act := pol.CompactAction(b, s)
		if act == turnpolicy.Mask && a.config.Documents == nil {
			act = turnpolicy.Keep
		}
		if act != turnpolicy.Summarize {
			actions[b.ID] = act
		}
	}
	a.saveMasked(dialogueID, messages, actions)
	return actions
}

// saveMasked makes sure that a document holds the output of each step
// actions masks, so that it can be read back: a result that has none,
// such as a page of a document, gets one of what the conversation shows.
// A step whose output cannot be stored is kept instead.
func (a *Agent) saveMasked(dialogueID string, messages []llmapi.Message, actions map[string]turnpolicy.Action) {
	docs := a.config.Documents
	for _, m := range messages {
		if m.Role != llmapi.RoleTool || actions[m.ToolCallID] != turnpolicy.Mask {
			continue
		}
		if _, ok := resultDocument(docs, dialogueID, m); ok {
			continue
		}
		_, err := docs.Put(dialogueID, agentenv.Document{
			Kind:   agentenv.KindText,
			Text:   m.Content,
			Origin: agentenv.Origin{Tool: m.Name, CallID: m.ToolCallID, Operation: "stored when a compaction masked it"},
		})
		if err != nil {
			actions[m.ToolCallID] = turnpolicy.Keep
		}
	}
}

// maskedOutput returns what a compaction of dialogueID leaves of a tool
// result it masks: the document that holds it and how to read it.
func (a *Agent) maskedOutput(dialogueID string) func(llmapi.Message) string {
	return func(m llmapi.Message) string {
		tokens := turnpolicy.EstimateTokens(m.Content)
		if d, ok := resultDocument(a.config.Documents, dialogueID, m); ok {
			return agentenv.Masked(d, tokens)
		}
		return fmt.Sprintf("[output masked: %d tokens]", tokens)
	}
}

// storeDocument stores the result of a tool call as a document of env's
// dialogue and sets its Descriptor, unless the tool's results are not
// stored or the result holds nothing. A result without a Document of its
// own is stored as text, its Content line for line.
func (a *Agent) storeDocument(env Environment, info toolCallInfo, r *ToolResult) {
	if env.Documents == nil || !info.found || r.Descriptor != nil {
		return
	}
	kind := ResultKindOf(info.tool)
	if !kind.Indexed() {
		return
	}
	var doc agentenv.Document
	if r.Document != nil {
		doc = *r.Document
	} else if r.Content != "" || len(r.MultiContent) > 0 {
		// A tool that did not build a document, as when it fails, has
		// only text to keep, whatever its results hold otherwise.
		doc = agentenv.Document{Kind: agentenv.KindText}
		r.ContentLine = 1
	} else {
		return
	}
	if !doc.Kind.Indexed() || doc.Kind == "" {
		doc.Kind = kind
	}
	if doc.Text == "" && len(doc.Items) == 0 {
		doc.Text = r.Content
	}
	for _, p := range r.MultiContent {
		if p.Type == llmapi.ContentPartTypeImageURL && p.ImageURL != "" {
			doc.Media = append(doc.Media, imageMedia(p.ImageURL))
		}
	}
	doc.IsError = doc.IsError || r.IsError
	doc.Private = doc.Private || env.Private
	doc.Origin = callOrigin(env, info)
	d, err := env.Documents.Put(env.Dialogue, doc)
	if err != nil {
		slog.Warn("store tool result", "tool", info.call.Function.Name, "error", err)
		r.ContentLine = 0
		return
	}
	r.Descriptor = &d
}

// callOrigin is the origin of the documents of the call info names.
func callOrigin(env Environment, info toolCallInfo) agentenv.Origin {
	return agentenv.Origin{
		Tool:      info.call.Function.Name,
		Operation: info.summary,
		Arguments: info.call.Function.Arguments,
		CallID:    info.call.ID,
		Script:    info.script,
		Workspace: safeWorkspace(env.Workspace),
	}
}

// runTool runs the call info names once, in toolCtx, and returns its
// result, sanitized and stored as a document of env's dialogue, and how
// long it ran. The model's calls and the operations tools invoke run
// through it alike.
func (a *Agent) runTool(toolCtx context.Context, env Environment, info toolCallInfo) (ToolResult, time.Duration) {
	start := time.Now()
	result := info.tool.Execute(context.WithValue(toolCtx, callOriginKey, callOrigin(env, info)), info.call.Function.Arguments)
	dur := time.Since(start)
	slog.Debug("executed tool",
		"name", info.call.Function.Name, "script", info.script,
		"error", result.IsError, "output", len(result.Content), "duration", dur)
	// A stray invalid UTF-8 byte in any output, or in an error message
	// that embeds raw bytes, must never wedge the proto-go marshaller
	// downstream.
	result.Content = utf8validate.Sanitize(result.Content)
	capToolImages(&result)
	// I5: a result is stored before the policy may shape it, so that the
	// document holds all of it.
	a.storeDocument(env, info, &result)
	return result, dur
}

// unknownTool is the result of a call of a tool the agent does not have.
func (a *Agent) unknownTool(name string) ToolResult {
	slog.Warn("unknown tool", "name", name)
	msg := fmt.Sprintf("error: unknown tool %q", name)
	if repl := a.registry.ReplacementFor(name, a.provider()); repl != "" {
		msg += fmt.Sprintf("; use the %q tool instead", repl)
	}
	return ToolResult{Content: msg, IsError: true}
}

// postToolUse runs the PostToolUse hook on the result of call. A hook
// that blocks the result replaces what the model sees with its reason,
// and withholds the result's document, which the document tools would
// otherwise read.
func (a *Agent) postToolUse(ctx context.Context, env Environment, call llmapi.ToolCall, result ToolResult) ToolResult {
	hres := a.config.Hooks.Run(ctx, hooks.Payload{
		SessionID:     env.Dialogue,
		Cwd:           a.config.Workspace,
		HookEventName: hooks.EventPostToolUse,
		ToolName:      call.Function.Name,
		ToolInput:     toolInputJSON(call.Function.Arguments),
		ToolResponse:  toolResponseJSON(result.Content, result.IsError),
		ToolUseID:     call.ID,
	})
	if !hres.Blocked() {
		return result
	}
	if d := result.Descriptor; d != nil && env.Documents != nil {
		if err := env.Documents.Withhold(env.Dialogue, d.ID, "a PostToolUse hook blocked it: "+hres.Reason); err != nil {
			slog.Warn("withhold blocked tool result", "tool", call.Function.Name, "error", err)
		}
	}
	result.Content = hres.Reason
	result.IsError = true
	result.Descriptor, result.Document = nil, nil
	return result
}

// Invoke implements Operations.
func (o *operations) Invoke(ctx context.Context, name, arguments string) (ToolResult, error) {
	a := o.agent
	tool, ok := a.registry.Get(name, a.provider())
	if !ok {
		return ToolResult{}, fmt.Errorf("this agent has no tool %q", name)
	}
	if ResultKindOf(tool) == agentenv.KindControl {
		return ToolResult{}, fmt.Errorf("%s steers the conversation, so only the model calls it", name)
	}
	parent := ParentToolCallID(ctx)
	if parent == "" {
		return ToolResult{}, errors.New("operations run within a tool call")
	}
	if err := ctx.Err(); err != nil {
		return ToolResult{}, err
	}
	env := EnvironmentFromContext(ctx)
	info := toolCallInfo{
		call: llmapi.ToolCall{
			ID:       fmt.Sprintf("%s.%d", parent, o.calls.Add(1)),
			Type:     llmapi.ToolTypeFunction,
			Function: llmapi.FunctionCall{Name: name, Arguments: arguments},
		},
		tool: tool, found: true, summary: tool.Summary(arguments), script: parent,
	}
	result, _ := a.runTool(WithParentToolCallID(ctx, info.call.ID), env, info)
	return a.postToolUse(ctx, env, info.call, result), nil
}

// Available implements Operations.
func (o *operations) Available() []llmapi.Tool {
	a := o.agent
	var out []llmapi.Tool
	for _, def := range a.registry.Tools(a.provider()) {
		if t, ok := a.registry.Get(def.Function.Name, a.provider()); ok && ResultKindOf(t) != agentenv.KindControl {
			out = append(out, def)
		}
	}
	return out
}

// guardedPolicy returns the tracker's active policy behind the built-in
// invariants. A failing hook is recorded in the audit log and reported once
// per Run and hook.
func (a *Agent) guardedPolicy(
	ctx context.Context, ch chan<- Event, dialogueID string,
	t *turnTracker, ratio float64,
) turnpolicy.Guarded {
	program, version := t.activePolicy()
	reported := make(map[string]bool)
	return turnpolicy.Guarded{
		Program:  program,
		Fallback: turnpolicy.Default{Ratio: ratio, Effort: a.EffectiveEffort()},
		Observe: func(hook, result string, err error) {
			d := audit.Decision{At: time.Now(), Hook: hook, Version: version, Result: result}
			if err != nil {
				d.Fallback, d.Err = true, err.Error()
				t.noteFallback(hook, err)
				if !reported[hook] {
					reported[hook] = true
					emit(ctx, ch, Event{
						Type: EventPolicyFallback, PolicyVersion: version, PolicyHook: hook, Error: err,
					})
				}
			}
			a.config.Audit.AppendDecision(context.WithoutCancel(ctx), dialogueID, d)
		},
	}
}

// activateStoredPolicy makes the dialogue's stored policy active, or the
// configured one when the dialogue stores none. A stored record without
// source keeps the default policy. A stored policy that no longer compiles
// is reported, and the default decides in its place.
func (a *Agent) activateStoredPolicy(
	ctx context.Context, ch chan<- Event, t *turnTracker, stored *dialoguemanager.PolicyRecord,
) {
	switch {
	case stored != nil && stored.Source == "":
		t.activate(nil, stored)
	case stored != nil:
		p, err := turnpolicy.Compile("policy.star", stored.Source)
		if err != nil {
			emit(ctx, ch, Event{Type: EventPolicyFallback, PolicyVersion: stored.Version, Error: err})
			p = nil
		}
		t.activate(p, stored)
	case a.config.Policy != nil:
		t.activate(a.config.Policy, &dialoguemanager.PolicyRecord{
			Version: 1, Source: a.config.Policy.Source(), Hash: a.config.Policy.Hash(), Origin: policyOriginConfig,
		})
	}
}

// policyLine tells the acting model which turn policy is active, when it
// is not the default.
func (a *Agent) policyLine(t *turnTracker) string {
	p, version := t.activePolicy()
	if p == nil {
		return ""
	}
	line := fmt.Sprintf("Active turn policy v%d (hooks: %s).", version, strings.Join(p.Defined(), ", "))
	if _, ok := a.registry.Get(policyToolName, a.provider()); ok {
		line += " Revise it with the policy tool."
	}
	return line
}

// revise runs at the loop boundary after iteration; fired reports whether
// the policy's revise hook asked for a revision. With the tool author it
// returns a note asking the acting model to revise. With the side author it
// stages a revision written outside the transcript, also after a hook
// failure or repeated compaction, at most once every policyAuthorInterval
// iterations.
func (a *Agent) revise(
	ctx context.Context, t *turnTracker, task string, messages []llmapi.Message,
	iteration int, fired bool,
) string {
	switch a.config.PolicyAuthor {
	case PolicyAuthorSide:
		reason := t.takeAuthorReason()
		if fired {
			reason = "the policy's revise hook fired"
		}
		if reason != "" && t.mayAuthor(iteration) {
			a.authorSide(ctx, t, task, messages, iteration, reason)
		}
		return ""
	case PolicyAuthorOff:
		return ""
	}
	if !fired {
		return ""
	}
	if _, ok := a.registry.Get(policyToolName, a.provider()); !ok {
		return ""
	}
	return policyReviseNote
}

// authorSide asks the policy model for a revision of the tracker's policy
// and stages it. A failure keeps the current policy.
func (a *Agent) authorSide(
	ctx context.Context, t *turnTracker, task string, messages []llmapi.Message,
	iteration int, reason string,
) {
	t.authored(iteration)
	log := slog.With("struct", "agent.Agent", "reason", reason)
	model, err := llmarg.Resolve(ctx, a.svc, PolicyModelAlias)
	if err != nil {
		log.Warn("policy author: resolve model", "error", err)
		return
	}
	src, err := AuthorPolicy(ctx, a.svc, model, AuthorRequest{
		Task:     task,
		Current:  t.proposalBase(),
		Fallback: t.fallback,
		Rules:    t.rules,
		Digest:   t.digest(messages, reason),
	})
	if err != nil {
		log.Warn("policy author", "error", err)
		return
	}
	p, err := turnpolicy.Compile("policy.star", src)
	if err != nil {
		log.Warn("policy author", "error", err)
		return
	}
	t.stage(p, policyOriginSide)
}

// loadStaged makes a staged policy active and reports it.
func (a *Agent) loadStaged(ctx context.Context, ch chan<- Event, dialogueID string, t *turnTracker) bool {
	p, r, ok := t.takeStaged()
	if !ok {
		return false
	}
	var hooks []string
	if p != nil {
		hooks = p.Defined()
	}
	emit(ctx, ch, Event{Type: EventPolicyLoaded, PolicyVersion: r.Version, PolicyHooks: hooks})
	a.config.Audit.AppendDecision(context.WithoutCancel(ctx), dialogueID, audit.Decision{
		At: time.Now(), Hook: "load", Version: r.Version, Result: r.Origin,
	})
	return true
}

// LoadPolicy makes source the next version of dialogueID's turn policy,
// after it compiles and passes the check against the invariants and
// Config.Rules. Hooks source does not define keep their current
// definition; an empty source restores the default policy. During a Run of
// the dialogue the version applies at the next loop boundary; otherwise
// the next Run starts with it. It returns the version and the hooks it
// defines; a rejected source returns a *turnpolicy.Counterexample or the
// compile error.
func (a *Agent) LoadPolicy(ctx context.Context, dialogueID, source string) (int, []string, error) {
	if v, ok := a.trackers.Load(dialogueID); ok {
		t := v.(*turnTracker)
		if strings.TrimSpace(source) == "" {
			return t.stage(nil, policyOriginUser), nil, nil
		}
		return t.propose(source, policyOriginUser)
	}
	current, err := a.ShowPolicy(ctx, dialogueID)
	if err != nil {
		return 0, nil, err
	}
	next := dialoguemanager.PolicyRecord{Version: current.Version + 1, Origin: policyOriginUser}
	var hooks []string
	if strings.TrimSpace(source) != "" {
		var base *turnpolicy.Starlark
		if current.Source != "" {
			if base, err = turnpolicy.Compile("policy.star", current.Source); err != nil {
				base = nil
			}
		}
		merged, err := turnpolicy.Merge(base, source)
		if err != nil {
			return 0, nil, err
		}
		p, err := turnpolicy.Compile("policy.star", merged)
		if err != nil {
			return 0, nil, err
		}
		if ce := turnpolicy.Check(p, turnpolicy.Default{Ratio: a.compactRatio()}, a.config.Rules); ce != nil {
			return 0, nil, ce
		}
		next.Source, next.Hash, hooks = merged, p.Hash(), p.Defined()
	}
	d, err := a.store.Get(ctx, dialogueID)
	if errors.Is(err, storageapi.ErrNotFound) {
		a.pendingPolicy.Store(dialogueID, &next)
		return next.Version, hooks, nil
	}
	if err != nil {
		return 0, nil, err
	}
	ts := d.TurnState
	ts.Policy = &next
	if err := a.store.SetTurnState(ctx, dialogueID, ts); err != nil {
		return 0, nil, err
	}
	return next.Version, hooks, nil
}

// ShowPolicy returns the turn policy dialogueID runs with: the active one
// during a Run, else the one the next Run starts with. Version 0 is the
// default policy, whose source is empty.
func (a *Agent) ShowPolicy(ctx context.Context, dialogueID string) (dialoguemanager.PolicyRecord, error) {
	if v, ok := a.trackers.Load(dialogueID); ok {
		return v.(*turnTracker).activeRecord(), nil
	}
	if v, ok := a.pendingPolicy.Load(dialogueID); ok {
		return *v.(*dialoguemanager.PolicyRecord), nil
	}
	d, err := a.store.Get(ctx, dialogueID)
	switch {
	case err == nil && a.keepsPolicy(d.TurnState.Policy):
		return *d.TurnState.Policy, nil
	case err != nil && !errors.Is(err, storageapi.ErrNotFound):
		return dialoguemanager.PolicyRecord{}, err
	}
	if p := a.config.Policy; p != nil {
		return dialoguemanager.PolicyRecord{
			Version: 1, Source: p.Source(), Hash: p.Hash(), Origin: policyOriginConfig,
		}, nil
	}
	return dialoguemanager.PolicyRecord{}, nil
}

// startingPolicy returns the policy record a Run of dialogueID starts
// with: stored, or else one LoadPolicy kept while the dialogue was not
// stored yet, which t then persists.
func (a *Agent) startingPolicy(
	dialogueID string, stored *dialoguemanager.PolicyRecord, t *turnTracker,
) *dialoguemanager.PolicyRecord {
	if !a.keepsPolicy(stored) {
		stored = nil
	}
	v, ok := a.pendingPolicy.LoadAndDelete(dialogueID)
	if !ok || stored != nil {
		return stored
	}
	t.markDirty()
	return v.(*dialoguemanager.PolicyRecord)
}

// keepsPolicy reports whether a dialogue stored with the policy r still
// decides with it. A policy a model wrote needs an agent whose models may
// write policies.
func (a *Agent) keepsPolicy(r *dialoguemanager.PolicyRecord) bool {
	if r == nil {
		return false
	}
	if r.Origin != policyOriginTool && r.Origin != policyOriginSide {
		return true
	}
	switch a.config.PolicyAuthor {
	case PolicyAuthorSide:
		return true
	case PolicyAuthorOff:
		return false
	}
	_, ok := a.registry.Get(policyToolName, a.provider())
	return ok
}

// compactRatio returns the context usage at which the default policy
// compacts.
func (a *Agent) compactRatio() float64 {
	if a.config.AutoCompactRatio > 0 {
		return a.config.AutoCompactRatio
	}
	return turnpolicy.DefaultCompactRatio
}

// CompactSummaryPrefix is prepended to the LLM-generated summary when
// building the compacted user message for conversations without an approved
// plan. It explicitly tells the model to resume execution from the summary
// instead of drifting into re-planning. Placing the summary in a user message
// (rather than assistant) avoids assistant prefill, which some providers reject.
const CompactSummaryPrefix = "Resume from the compacted context below and continue the user's current task immediately. " +
	"Do NOT restart the task, create a new plan, or ask for approval unless the user explicitly requests that. " +
	"The summary below captures the earlier portion of the conversation and the current state of work.\n\n"

// CompactResumePrefix is used when a conversation already contains an approved
// plan. In that case we preserve the plan separately and compact only the
// current progress/state into a resume message that tells the model to keep
// implementing rather than re-plan.
const CompactResumePrefix = "Continue executing the approved plan immediately. " +
	"Do NOT create a new plan, ask for plan approval, or re-plan work that is already specified. " +
	"Keep implementing.\n\nCurrent state and progress from before compaction:\n\n"

// CompactResumeSuffix appends an explicit encouragement to continue execution.
const CompactResumeSuffix = "\n\nKeep implementing from this state."

// CompactModelAlias names the model that summarizes conversations. It is
// resolved on every compaction, so changing the alias takes effect without
// restarting a chat.
const CompactModelAlias = "compact"

// defaultSummarizeMaxTokens is the fallback output-token budget for compaction
// summaries when the session has not set an explicit max-output-token override.
// It is higher than the Anthropic client default (8192) so long summaries are
// not truncated mid-sentence on a default install.
const defaultSummarizeMaxTokens = 32768

// ArchivedID returns the base archive dialogue ID for the given dialogue.
// It strips any existing "-archived" (with optional numeric suffix) to avoid accumulation.
func ArchivedID(dialogueID string) string {
	dialogueID = strings.TrimSuffix(dialogueID, "-archived")
	dialogueID = strings.TrimSuffix(dialogueID, "-compacted")
	dialogueID = strings.TrimSuffix(dialogueID, "-cleared")
	return dialogueID + "-archived"
}

// NextArchivedID finds the next available archive ID by probing the store.
// It returns "<base>-archived" if that slot is free, otherwise
// "<base>-archived-2", "<base>-archived-3", etc.
func NextArchivedID(ctx context.Context, store dialoguemanager.Store, dialogueID string) (string, error) {
	n, err := nextArchive(ctx, store, dialogueID)
	if err != nil {
		return "", err
	}
	return archiveID(dialogueID, n), nil
}

// nextArchive returns the number, from 1, of the first archive of
// dialogueID that store does not have.
func nextArchive(ctx context.Context, store dialoguemanager.Store, dialogueID string) (int, error) {
	for n := 1; ; n++ {
		_, err := store.Get(ctx, archiveID(dialogueID, n))
		if errors.Is(err, storageapi.ErrNotFound) {
			return n, nil
		}
		if err != nil {
			return 0, err
		}
	}
}

// archiveID returns the ID of the n-th archive of dialogueID, from 1.
func archiveID(dialogueID string, n int) string {
	base := ArchivedID(dialogueID)
	if n == 1 {
		return base
	}
	return base + "-" + strconv.Itoa(n)
}

var (
	reAnalysis         = regexp.MustCompile(`(?s)<analysis>.*?</analysis>`)
	reSummary          = regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)
	reRecap            = regexp.MustCompile(`(?s)<recap>(.*?)</recap>`)
	reBlankLines       = regexp.MustCompile(`\n\n+`)
	reTrailingToolTags = regexp.MustCompile(`(?:\s*</(?:parameter|invoke)>)+\s*$`)
)

// SummarizePrompt is the prompt sent to the LLM when compacting a
// conversation. It instructs the model to produce a structured 9-section
// summary wrapped in <summary> tags, with an optional <analysis>
// scratchpad that is stripped before use, and a <recap> for the
// conversation index.
const SummarizePrompt = `Your task is to create a detailed summary of the conversation so far, paying close attention to the user's explicit requests and your previous actions.
This summary should be thorough in capturing technical details, code patterns, and architectural decisions that would be essential for continuing development work without losing context.

Before providing your final summary, wrap your analysis in <analysis> tags to organize your thoughts and ensure you've covered all necessary points. In your analysis process:
1. Chronologically analyze each message and section of the conversation. For each section thoroughly identify:
   - The user's explicit requests and intents
   - Your approach to addressing the user's requests
   - Key decisions, technical concepts and code patterns
   - Specific details like: file names, full code snippets, function signatures, file edits
   - Errors that you ran into and how you fixed them
   - Pay special attention to specific user feedback that you received, especially if the user told you to do something differently.
2. Double-check for technical accuracy and completeness, addressing each required element thoroughly.

Each tool result in the conversation ends with the id of the document that keeps it whole, such as [d12], and a masked result names its document too. The documents outlive this summary, but their ids do not unless you write them: wherever the summary mentions a result, such as a file read, a command's output, test results, search matches or an edit, cite its document id next to it, so that it can be read back with document_read.

Your summary should include the following sections:

1. Primary Request and Intent: Capture all of the user's explicit requests and intents in detail
2. Key Technical Concepts: List all important technical concepts, technologies, and frameworks discussed.
3. Files and Code Sections: Enumerate specific files and code sections examined, modified, or created. Pay special attention to the most recent messages and include full code snippets where applicable and include a summary of why this file read or edit is important.
4. Errors and fixes: List all errors that you ran into, and how you fixed them. Pay special attention to specific user feedback that you received, especially if the user told you to do something differently.
5. Problem Solving: Document problems solved and any ongoing troubleshooting efforts.
6. All user messages: List ALL user messages that are not tool results. These are critical for understanding the users' feedback and changing intent.
7. Pending Tasks: Outline any pending tasks that you have explicitly been asked to work on.
8. Current Work: Describe in detail precisely what was being worked on immediately before this summary request, paying special attention to the most recent messages from both user and assistant. Include file names and code snippets where applicable.
9. Optional Next Step: List the next step that you will take that is related to the most recent work you were doing. IMPORTANT: ensure that this step is DIRECTLY in line with the user's most recent explicit requests, and the task you were working on immediately before this summary request. If your last task was concluded, then only list next steps if they are explicitly in line with the users request. Do not start on tangential requests or really old requests that were already completed without confirming with the user first.
                       If there is a next step, include direct quotes from the most recent conversation showing exactly what task you were working on and where you left off. This should be verbatim to ensure there's no drift in task interpretation.

Please provide your output in the following format:

<analysis>
[Your thought process, checking each required element]
</analysis>

<summary>
[Your summary here, with all 9 sections]
</summary>

<recap>
[One sentence of at most 25 words that tells this conversation apart in an index of conversations: what was done and how it ended. When the conversation starts from an earlier summary, cover only what happened after it.]
</recap>

IMPORTANT: Do NOT use any tools. You MUST respond with ONLY the <summary>...</summary> and <recap>...</recap> blocks as your text output.`

// cleanSummary strips the <analysis> scratchpad from the raw LLM output
// and extracts the <summary> content, also when the closing tag is missing.
// Without a <summary> tag the text is kept as a plain-text fallback. A
// trailing run of </parameter> and </invoke> tags is always dropped.
func cleanSummary(raw string) string {
	text := reAnalysis.ReplaceAllString(raw, "")
	if m := reSummary.FindStringSubmatch(text); len(m) >= 2 {
		inner := strings.TrimSpace(m[1])
		text = reSummary.ReplaceAllLiteralString(text, "Summary:\n"+inner)
	} else if before, after, ok := strings.Cut(text, "<summary>"); ok {
		text = before + "Summary:\n" + strings.TrimSpace(after)
	}
	text = reTrailingToolTags.ReplaceAllString(text, "")
	text = reBlankLines.ReplaceAllString(text, "\n")
	return strings.TrimSpace(text)
}

// Summarize sends the given messages to the LLM and asks it to produce
// a structured summary. It returns the cleaned summary text, and a one-line
// recap of the conversation, empty when the model wrote none. When
// maxOutputTokens is greater than zero it is set on the request so the
// provider's smaller default cap does not truncate long summaries.
// Non-empty instructions are appended to SummarizePrompt as additional
// guidance; they do not replace it. A tokenCount greater than zero is the
// request's size as the provider last reported it, which the provider's
// context-window check uses instead of counting the request itself.
func Summarize(
	ctx context.Context,
	svc llmapi.Service,
	model llmapi.ModelEntry,
	messages []llmapi.Message,
	maxOutputTokens int,
	instructions string,
	tokenCount int,
) (summary, recap string, err error) {
	summaryReq := llmapi.Request{
		Messages:   summaryMessages(messages, instructions),
		TokenCount: tokenCount,
	}
	if maxOutputTokens > 0 {
		summaryReq.MaxOutputTokens = maxOutputTokens
	}

	sanitizeRequest(&summaryReq)
	it, err := svc.CreateCompletion(ctx, model, summaryReq)
	if err != nil {
		return "", "", err
	}
	defer it.Close() //nolint:errcheck

	var sb strings.Builder
	var done *llmapi.DoneData
	for {
		ev, ok := it.Next(ctx)
		if !ok {
			break
		}
		if ev.Type == llmapi.EventTextDelta {
			sb.WriteString(ev.Text)
		}
		if ev.Type == llmapi.EventStreamDone {
			done = ev.DoneData
		}
		if ev.Type == llmapi.EventStreamError {
			return "", "", ev.Error
		}
	}
	if err := it.Err(); err != nil {
		return "", "", err
	}
	if done != nil && done.FinishReason == llmapi.FinishReasonLength {
		limit := "the provider's default output limit"
		if maxOutputTokens > 0 {
			limit = fmt.Sprintf("the %d-token output budget", maxOutputTokens)
		}
		advice := "raise /max_tokens"
		if canRaise := llmarg.ValidateMaxOutputTokens(model, maxOutputTokens+1) == nil; !canRaise {
			advice = "compact with a model that allows longer output"
		}
		return "", "", fmt.Errorf("summary truncated at %s; %s", limit, advice)
	}
	text, recap := cutRecap(sb.String())
	summary = cleanSummary(text)
	if summary == "" {
		return "", "", fmt.Errorf("LLM returned an empty summary")
	}
	return summary, recap, nil
}

// summaryMessages returns the messages of the request that summarizes
// messages with the given additional instructions. The conversation index
// of an earlier summary is left out: it is carried over as it is, and the
// model would repeat it.
func summaryMessages(messages []llmapi.Message, instructions string) []llmapi.Message {
	promptText := SummarizePrompt
	if instructions != "" {
		promptText += "\n\nAdditional instructions for this summary:\n" + instructions
	}
	messages = slices.Clone(messages)
	for i, m := range messages {
		if m.Role == llmapi.RoleUser {
			_, messages[i].Content, _ = cutIndex(m.Content)
		}
	}
	return append(normalizeMessages(messages), llmapi.Message{
		Role:    llmapi.RoleUser,
		Content: promptText,
	})
}

// CompactDialogue summarizes the conversation, archives the old messages
// under a unique archived ID, and overwrites the current dialogue in-place
// with the compacted messages. The dialogue ID never changes. It returns
// both the compacted messages and the archived dialogue ID.
//
// The summary starts with an index of every conversation compacted into it,
// oldest first: the ID each was archived as and a one-line recap. The last
// one is the conversation being compacted.
//
// Manual compact callers (e.g. /compact slash command) may pass
// WithCompactHooks to fire the PreCompact hook with trigger="manual".
// A blocked hook is returned as a regular error.
func CompactDialogue(
	ctx context.Context,
	svc llmapi.Service,
	model llmapi.ModelEntry,
	store dialoguemanager.Store,
	d dialoguemanager.Dialogue,
	opts ...CompactOption,
) (compactedMsgs []llmapi.Message, archivedDialogueID string, err error) {
	copts := compactOptions{recoveryTip: true}
	for _, o := range opts {
		o(&copts)
	}

	cwd, _ := d.Workspace()
	pcRes := copts.hooks.Run(ctx, hooks.Payload{
		SessionID:     d.ID,
		Cwd:           cwd,
		HookEventName: hooks.EventPreCompact,
		Trigger:       "manual",
	})
	if pcRes.Blocked() {
		reason := pcRes.Reason
		if reason == "" {
			reason = "compaction blocked by PreCompact hook"
		}
		return nil, "", errors.New(reason)
	}

	summarized, carried := splitSteps(d.Messages, copts.stepActions, copts.maskedOutput)
	summaryText, recap, err := Summarize(ctx, svc, model, summarized,
		copts.maxOutputTokens, copts.instructions, copts.tokenCount)
	if err != nil {
		return nil, "", err
	}
	if copts.note != "" {
		summaryText += "\n\n" + copts.note
	}

	next, err := nextArchive(ctx, store, d.ID)
	if err != nil {
		return nil, "", fmt.Errorf("archive: %w", err)
	}
	archivedID := archiveID(d.ID, next)
	index, err := earlierConversations(ctx, store, d, next)
	if err != nil {
		return nil, "", fmt.Errorf("conversation index: %w", err)
	}
	if recap == "" {
		recap = fallbackRecap(d.Messages)
	}
	index = addIndexEntry(index, indexEntry{name: archivedID, recap: recap})
	// The agent of a private chat cannot talk with others.
	summaryText = formatIndex(index, copts.recoveryTip && !d.Private) + summaryText

	// Re-inject the system prompt from the original messages.
	var systemPrompt string
	if len(d.Messages) > 0 && d.Messages[0].Role == llmapi.RoleSystem {
		systemPrompt = d.Messages[0].Content
	}

	compactedMsgs = []llmapi.Message{{Role: llmapi.RoleSystem, Content: systemPrompt}}

	// Preserve approved-plan metadata and activated skills from the old dialogue.
	var preserved []llmapi.Message
	preserved = append(preserved, approvedPlanMessages(d.ApprovedPlan)...)
	preserved = append(preserved, extractSkillContent(d.Messages)...)
	if len(preserved) > 0 {
		compactedMsgs = append(compactedMsgs, preserved...)
	}

	if d.ApprovedPlan != nil {
		compactedMsgs = append(compactedMsgs, llmapi.Message{
			Role:    llmapi.RoleUser,
			Content: CompactResumePrefix + summaryText + CompactResumeSuffix,
		})
	} else {
		compactedMsgs = append(compactedMsgs, llmapi.Message{
			Role:    llmapi.RoleUser,
			Content: CompactSummaryPrefix + summaryText,
		})
	}
	if len(carried) > 0 {
		compactedMsgs = append(compactedMsgs, carried...)
		compactedMsgs = append(compactedMsgs, llmapi.Message{Role: llmapi.RoleUser, Content: CompactStepsNote})
	}

	if err := store.ArchiveAndReplace(ctx, dialoguemanager.ArchiveAndReplaceParams{
		Dialogue:           d,
		ArchivedDialogueID: archivedID,
		Messages:           compactedMsgs,
		ApprovedPlan:       d.ApprovedPlan,
		TurnState:          compactedTurnState(d.TurnState, copts.stepActions),
	}); err != nil {
		return nil, "", fmt.Errorf("persist: %w", err)
	}

	return compactedMsgs, archivedID, nil
}

// compactedTurnState returns the turn state after a compaction with the
// given step actions. Marks describe the transcript the compaction
// replaces, and a pin outlives it only with its step.
func compactedTurnState(ts dialoguemanager.TurnState, actions map[string]turnpolicy.Action) dialoguemanager.TurnState {
	ts.Marks = nil
	ts.Pins = slices.DeleteFunc(slices.Clone(ts.Pins), func(id string) bool {
		a, ok := actions[id]
		return !ok || (a != turnpolicy.Keep && a != turnpolicy.Mask)
	})
	return ts
}

// CompactStepsNote follows the steps a compaction kept after its summary.
// Being a user turn, it also closes their tool loop, so the model answers
// in a turn of its own.
const CompactStepsNote = "The tool calls above were kept from before the compaction; " +
	"a masked output names the document that keeps it, which document_read reads. Continue the task."

// splitSteps divides messages by the compaction action of each tool step,
// keyed by tool call ID. It returns the messages to summarize, which lack
// the kept, masked and dropped steps, and the kept and masked steps to carry
// after the summary, in their original order. Each carried step group is an
// assistant message that holds only its tool calls, followed by their
// results, a masked result reduced to what masked returns for it, or to a
// placeholder when masked is nil. Without actions it returns messages
// unchanged.
func splitSteps(
	messages []llmapi.Message, actions map[string]turnpolicy.Action, masked func(llmapi.Message) string,
) (summarized, carried []llmapi.Message) {
	if len(actions) == 0 {
		return messages, nil
	}
	action := func(id string) turnpolicy.Action {
		if a, ok := actions[id]; ok {
			return a
		}
		return turnpolicy.Summarize
	}
	summarized = make([]llmapi.Message, 0, len(messages))
	for _, m := range messages {
		switch {
		case m.Role == llmapi.RoleAssistant && len(m.ToolCalls) > 0:
			var kept, summarizedCalls []llmapi.ToolCall
			for _, tc := range m.ToolCalls {
				switch action(tc.ID) {
				case turnpolicy.Summarize:
					summarizedCalls = append(summarizedCalls, tc)
				case turnpolicy.Keep, turnpolicy.Mask:
					kept = append(kept, tc)
				}
			}
			if len(summarizedCalls) != len(m.ToolCalls) {
				m.ToolCalls = summarizedCalls
			}
			summarized = append(summarized, m)
			if len(kept) > 0 {
				carried = append(carried, llmapi.Message{Role: llmapi.RoleAssistant, ToolCalls: kept})
			}
		case m.Role == llmapi.RoleTool:
			switch action(m.ToolCallID) {
			case turnpolicy.Summarize:
				summarized = append(summarized, m)
			case turnpolicy.Keep:
				carried = append(carried, m)
			case turnpolicy.Mask:
				if masked != nil {
					m.Content = masked(m)
				} else {
					m.Content = fmt.Sprintf("[output masked: %d tokens]", turnpolicy.EstimateTokens(m.Content))
				}
				carried = append(carried, m)
			}
		default:
			summarized = append(summarized, m)
		}
	}
	// A carried result whose call was not carried, or the reverse, would
	// break the pairing providers require.
	return summarized, normalizeMessages(carried)
}

func emit(ctx context.Context, ch chan<- Event, ev Event) {
	select {
	case ch <- ev:
	case <-ctx.Done():
	}
}

// sessionStartSource returns the SessionStart hook source value
// ("startup" for newly-created dialogues, "resume" for existing ones).
func sessionStartSource(isNew bool) string {
	if isNew {
		return "startup"
	}
	return "resume"
}

// CompactOption configures CompactDialogue.
type CompactOption func(*compactOptions)

type compactOptions struct {
	hooks           *hooks.Runner
	maxOutputTokens int
	instructions    string
	stepActions     map[string]turnpolicy.Action
	maskedOutput    func(llmapi.Message) string
	tokenCount      int
	note            string
	recoveryTip     bool
}

// WithCompactHooks fires the PreCompact hook (manual trigger) before
// summarizing. A blocked hook turns into a returned error.
func WithCompactHooks(r *hooks.Runner) CompactOption {
	return func(o *compactOptions) { o.hooks = r }
}

// WithMaxOutputTokens sets the max-output-token budget for the summarize
// request. A value of 0 (or unset) leaves the provider fallback default
// in place. Pass the session value here so long summaries are not
// truncated mid-sentence by the provider's smaller default cap.
func WithMaxOutputTokens(n int) CompactOption {
	return func(o *compactOptions) { o.maxOutputTokens = n }
}

// WithCompactInstructions adds guidance for the summarize request on top
// of SummarizePrompt. An empty string leaves the prompt unchanged.
func WithCompactInstructions(instructions string) CompactOption {
	return func(o *compactOptions) { o.instructions = instructions }
}

// WithRecoveryTip sets whether the summary tells the agent to ask the
// agents its conversation index names for what it misses, as it does
// without this option. Pass false for an agent without talk_to_agent.
func WithRecoveryTip(tip bool) CompactOption {
	return func(o *compactOptions) { o.recoveryTip = tip }
}

// WithStepActions sets what the compaction does with each tool step, keyed
// by tool call ID. Steps without an action are summarized, as they all are
// without this option.
func WithStepActions(actions map[string]turnpolicy.Action) CompactOption {
	return func(o *compactOptions) { o.stepActions = actions }
}

// WithMaskedOutputs sets what a masked step's result becomes, given the
// result. Without it, a placeholder says only how large the result was.
func WithMaskedOutputs(f func(llmapi.Message) string) CompactOption {
	return func(o *compactOptions) { o.maskedOutput = f }
}

// WithTokenCount sets the size of the summarize request as the provider
// last reported it, so that the provider does not count the request with a
// tokenizer of its own. 0, or unset, lets the provider count it.
func WithTokenCount(n int) CompactOption {
	return func(o *compactOptions) { o.tokenCount = n }
}

// WithCompactNote adds note as a paragraph after the summary in the
// compacted transcript. An empty note adds nothing.
func WithCompactNote(note string) CompactOption {
	return func(o *compactOptions) { o.note = note }
}

// joinNonEmpty joins the non-empty parts with a blank line.
func joinNonEmpty(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), "\n\n")
}

// toolInputJSON returns the tool's raw arguments string as a
// json.RawMessage when it parses as JSON, otherwise it wraps the
// arguments in a JSON string.
func toolInputJSON(args string) []byte {
	if args == "" {
		return nil
	}
	var probe any
	if err := json.Unmarshal([]byte(args), &probe); err == nil {
		return []byte(args)
	}
	b, _ := json.Marshal(args)
	return b
}

// toolResponseJSON encodes the tool result content + error flag as a
// JSON object suitable for the PostToolUse payload.
func toolResponseJSON(content string, isErr bool) []byte {
	b, _ := json.Marshal(map[string]any{
		"content":  content,
		"is_error": isErr,
	})
	return b
}

// channelIterator adapts a channel to iterator.Iterator[Event].
type channelIterator struct {
	ch   <-chan Event
	done chan struct{}
	cur  Event
	err  error
}

func (c *channelIterator) Next(ctx context.Context) (Event, bool) {
	select {
	case ev, ok := <-c.ch:
		if !ok {
			return Event{}, false
		}
		c.cur = ev
		if ev.Type == EventError {
			c.err = ev.Error
		}
		return ev, true
	case <-ctx.Done():
		c.err = ctx.Err()
		return Event{}, false
	}
}

func (c *channelIterator) Err() error {
	return c.err
}

// Close drains any pending events and blocks until the producer goroutine
// has finished. This provides a natural join point so callers that use
// `defer it.Close()` wait for all background work (including post-cancel
// state persistence) before proceeding.
func (c *channelIterator) Close() error {
	for {
		select {
		case _, ok := <-c.ch:
			if !ok {
				<-c.done
				return nil
			}
		case <-c.done:
			// Drain any remaining buffered events so the producer can
			// finish closing without blocking on a full channel.
			for range c.ch { //nolint:revive
			}
			return nil
		}
	}
}

// sanitizeRequest scrubs every string field in req of invalid UTF-8
// bytes, replacing each with U+FFFD. Call this immediately before
// passing the request to llmapi.Service.CreateCompletion so the
// proto-go marshaller cannot reject the request for any single byte
// that slipped past upstream sanitisation.
func sanitizeRequest(req *llmapi.Request) {
	if req == nil {
		return
	}
	for i := range req.Messages {
		m := &req.Messages[i]
		m.Content = utf8validate.Sanitize(m.Content)
		m.ReasoningContent = utf8validate.Sanitize(m.ReasoningContent)
		m.ToolCallID = utf8validate.Sanitize(m.ToolCallID)
		m.Name = utf8validate.Sanitize(m.Name)
		for j := range m.MultiContent {
			cp := &m.MultiContent[j]
			cp.Text = utf8validate.Sanitize(cp.Text)
			cp.ImageURL = utf8validate.Sanitize(cp.ImageURL)
		}
		for j := range m.ToolCalls {
			tc := &m.ToolCalls[j]
			tc.ID = utf8validate.Sanitize(tc.ID)
			tc.Function.Name = utf8validate.Sanitize(tc.Function.Name)
			tc.Function.Arguments = utf8validate.Sanitize(tc.Function.Arguments)
		}
	}
	req.PromptCacheKey = utf8validate.Sanitize(req.PromptCacheKey)
	for i := range req.Tools {
		t := &req.Tools[i]
		t.Function.Name = utf8validate.Sanitize(t.Function.Name)
		t.Function.Description = utf8validate.Sanitize(t.Function.Description)
	}
}

// buildToolCallMessages converts pre-computed ToolCallResults into the
// assistant + tool message pairs that would have been produced by
// actual tool executions. The assistant message contains all tool
// calls; each result follows as a separate tool-role message.
func buildToolCallMessages(results []ToolCallResult) []llmapi.Message {
	calls := make([]llmapi.ToolCall, len(results))
	for i, r := range results {
		calls[i] = llmapi.ToolCall{
			ID:   fmt.Sprintf("precall-%d", i),
			Type: llmapi.ToolTypeFunction,
			Function: llmapi.FunctionCall{
				Name:      r.ToolName,
				Arguments: utf8validate.Sanitize(r.Arguments),
			},
		}
	}

	msgs := make([]llmapi.Message, 0, 1+len(results))
	msgs = append(msgs, llmapi.Message{
		Role:      llmapi.RoleAssistant,
		ToolCalls: calls,
	})
	for i, r := range results {
		msgs = append(msgs, llmapi.Message{
			Role:       llmapi.RoleTool,
			Content:    nonEmptyToolResult(utf8validate.Sanitize(r.Content)),
			Name:       calls[i].Function.Name,
			ToolCallID: calls[i].ID,
		})
	}
	return msgs
}

// estimateToolDefTokens approximates the token overhead of tool
// definitions without JSON serialization. It walks each tool's name,
// description, and parameter schema to estimate the JSON byte length,
// then divides by 4 (a conservative chars-per-token ratio for
// structured text). Zero allocations.
func estimateToolDefTokens(tools []llmapi.Tool) int {
	var n int
	for i := range tools {
		f := &tools[i].Function
		// JSON envelope: {"type":"...","function":{"name":"...","description":"...","parameters":...}}
		n += len(tools[i].Type) + len(f.Name) + len(f.Description) + 60
		if f.Parameters != nil {
			n += estimateJSONSize(f.Parameters)
		}
	}
	return n / 4
}

// estimateJSONSize approximates the JSON byte length of a value
// without serializing it. Handles the types that encoding/json
// produces when unmarshalling into any (map, slice, string, float64, bool, nil).
func estimateJSONSize(v any) int {
	switch v := v.(type) {
	case map[string]any:
		n := 2 // {}
		for k, val := range v {
			n += len(k) + 4 + estimateJSONSize(val) // "key":val,
		}
		return n
	case []any:
		n := 2 // []
		for _, val := range v {
			n += estimateJSONSize(val) + 1 // val,
		}
		return n
	case string:
		return len(v) + 2
	case bool:
		return 5
	case float64:
		return 10
	default:
		return 4 // null
	}
}
