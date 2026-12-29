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
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/hooks"
	"unstable.build/rune/cmd/rune-agent/llm/llmarg"
	"unstable.build/rune/internal/agentenv"
)

// ServiceFactory resolves an LLM service for the given model name.
// It returns the service, the fully populated ModelEntry (carrying
// the resolved Provider and ContextWindow used by the agent loop),
// and any error.
type ServiceFactory func(model string) (llmapi.Service, llmapi.ModelEntry, error)

// GoroutineSpawner is a per-session Spawner that runs
// sub-agents as goroutines. Each chat session creates its
// own GoroutineSpawner.
type GoroutineSpawner struct {
	store               dialoguemanager.Store
	serviceFactory      ServiceFactory
	config              *Cfg
	registry            *Registry
	skillRegistry       *skills.SkillRegistry
	memory              MemoryRecaller
	projectInstructions string
	sessionKey          string
	agentID             string
	workspace           workspaceapi.URI
	hookRunner          *hooks.Runner
	prompter            Prompter
	attribution         Attribution
	documents           agentenv.Store
	childTools          []Tool

	mu sync.Mutex
	// children are the sub-agents run, copies aside, in the order they
	// started.
	children []*childRun

	// GenerateDialogueID, when non-nil, replaces the default
	// petname generator for child dialogue IDs. Intended for testing.
	GenerateDialogueID func(ctx context.Context, agentID string) string
	// TrackTurn registers the parent's dependency before the child can call
	// tools. After finish wakes waiters, waitForCopies protects a temporary
	// dialogue from deletion until they have copied it.
	TrackTurn func(parent, child string) (finish func(error), waitForCopies func())
}

// childRun is a run of a sub-agent.
type childRun struct {
	id, label, prompt string
	// parent is the dialogue of the agent that started it.
	parent string
	start  time.Time
	// end is zero while it runs.
	end time.Time
}

// overlaps reports whether c and o ran at the same time at some point.
func (c *childRun) overlaps(o *childRun) bool {
	notAfter := func(t, end time.Time) bool { return end.IsZero() || !end.Before(t) }
	return notAfter(c.start, o.end) && notAfter(o.start, c.end)
}

// NewGoroutineSpawner creates a GoroutineSpawner for the
// given session. Call SetRegistry before any Run calls
// to provide the tool registry (see SetRegistry).
//
// prompter is mandatory; it is propagated to sub-agents via
// agent.Config so per-call tool decisions (e.g. the grep guard)
// can ask the user. Pass a no-op prompter when sub-agents must
// never block on input. Panics if prompter is nil.
func NewGoroutineSpawner(
	store dialoguemanager.Store, serviceFactory ServiceFactory,
	config *Cfg,
	skillRegistry *skills.SkillRegistry,
	memory MemoryRecaller,
	projectInstructions string,
	sessionKey, agentID string,
	workspace workspaceapi.URI,
	prompter Prompter,
) *GoroutineSpawner {
	if prompter == nil {
		panic("agent.NewGoroutineSpawner: prompter must not be nil")
	}
	return &GoroutineSpawner{
		store:               store,
		serviceFactory:      serviceFactory,
		config:              config,
		skillRegistry:       skillRegistry,
		memory:              memory,
		projectInstructions: projectInstructions,
		sessionKey:          sessionKey,
		agentID:             agentID,
		workspace:           workspace,
		prompter:            prompter,
	}
}

// SetRegistry sets the tool registry for sub-agents. Must be
// called before any Run calls. This is separate from
// construction because the registry may contain tools (like
// the skill tool) that reference the spawner itself.
func (s *GoroutineSpawner) SetRegistry(r *Registry) {
	s.registry = r
}

// SetHooks installs the hook runner that child sub-agents inherit.
// Must be called before any Run calls; nil is a no-op.
func (s *GoroutineSpawner) SetHooks(r *hooks.Runner) {
	s.hookRunner = r
}

// SetAttribution sets the commit attribution inherited by child agents.
func (s *GoroutineSpawner) SetAttribution(attribution Attribution) {
	s.attribution = attribution
}

// SetDocuments sets the store child agents keep the documents of their
// tool results in.
func (s *GoroutineSpawner) SetDocuments(d agentenv.Store) {
	s.documents = d
}

// SetChildTools sets tools that the sub-agents get on top of those of the
// registry, where their tool policy allows them. Must be called before
// any Run calls.
func (s *GoroutineSpawner) SetChildTools(tools ...Tool) {
	s.childTools = tools
}

// Siblings returns the parent of the sub-agent id, the dialogue of the
// agent that started it, and its peers: the other sub-agents that parent
// started whose runs overlap the run of id, in the order they started.
// It returns "" and no peers when id is not a sub-agent this spawner
// ran, as for a copy (see RunRequest.ForkOf).
func (s *GoroutineSpawner) Siblings(id string) (parent string, peers []PeerAgent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.children, func(c *childRun) bool { return c.id == id })
	if i < 0 {
		return "", nil
	}
	self := s.children[i]
	for _, c := range s.children {
		if c == self || c.parent != self.parent || !c.overlaps(self) {
			continue
		}
		peers = append(peers, PeerAgent{
			DialogueID: c.id, Label: c.label, Prompt: c.prompt, Running: c.end.IsZero(),
		})
	}
	return self.parent, peers
}

// record adds a run of the sub-agent id that started now, and returns
// the function that ends it.
func (s *GoroutineSpawner) record(ctx context.Context, id string, req RunRequest) func() {
	c := &childRun{
		id: id, label: req.Label, prompt: req.Message,
		parent: DialogueIDFromContext(ctx), start: time.Now(),
	}
	s.mu.Lock()
	s.children = append(s.children, c)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if c.end.IsZero() {
			c.end = time.Now()
		}
	}
}

// Run validates the request, creates a sub-agent, and returns
// a RunHandle whose Events iterator delivers the sub-agent's
// events. Closing the iterator cancels the sub-agent and
// optionally deletes its dialogue (Cleanup=="delete").
// No goroutines are launched inside the spawner — the caller
// decides how to consume the iterator.
func (s *GoroutineSpawner) Run(
	ctx context.Context, req RunRequest,
) (RunHandle, error) {
	agentID := cmp.Or(req.AgentID, s.agentID)
	var def Definition
	ok := false
	if req.Skill == "" {
		def, ok = s.config.Get(agentID)
	}
	skillBased := false
	if !ok {
		// Fallback: check skill registry for agent-type skill
		// (case-insensitive). This lets the LLM call the agent
		// tool with subagent_type="Plan" and have it resolve to
		// the "plan" skill transparently.
		skill, skillOK := s.skillRegistry.GetFold(cmp.Or(req.Skill, agentID))
		if !skillOK || skill.Type != "agent" {
			if req.Skill != "" {
				return RunHandle{}, fmt.Errorf("no agent skill named %q exists", req.Skill)
			}
			return RunHandle{}, fmt.Errorf("no agent or agent skill named %q exists", agentID)
		}
		def = Definition{
			ID:           skill.Name,
			Name:         skill.Description,
			SystemPrompt: skill.Body,
			Model:        skill.Model,
		}
		req.Tools = toolpolicy.Intersect(req.Tools, s.skillRegistry.AgentPolicy(skill))
		skillBased = true
		agentID = skill.Name
	}

	if !skillBased && !s.isAllowed(agentID) {
		return RunHandle{}, fmt.Errorf(
			"no agent or agent skill named %q exists",
			agentID,
		)
	}

	if req.Cleanup != "" && req.Cleanup != "delete" && req.Cleanup != "keep" {
		return RunHandle{}, fmt.Errorf(
			"invalid cleanup value %q: must be \"delete\" or \"keep\"",
			req.Cleanup,
		)
	}

	model := req.Model
	if model == "" {
		model = def.Model
	}
	if model == "" {
		model = llmarg.Qualify(CurrentModel(ctx))
	}

	svc, entry, err := s.serviceFactory(model)
	if err != nil {
		return RunHandle{}, fmt.Errorf("create service for model %q: %w", model, err)
	}
	// A sub-agent on its parent's model, which names it rather than the
	// alias it was resolved from, runs at that alias's effort too.
	if parent := CurrentModel(ctx); entry.ReasoningEffort == "" &&
		entry.Provider == parent.Provider && entry.Name == parent.Name {
		entry.ReasoningEffort = parent.ReasoningEffort
	}

	fork := req.DialogueID == "" && req.ForkOf != ""
	var original dialoguemanager.Dialogue
	var dialogueID string
	switch {
	case req.DialogueID != "":
		dialogueID = req.DialogueID
	case fork:
		original, err = s.store.Get(ctx, req.ForkOf)
		switch {
		case errors.Is(err, storageapi.ErrNotFound):
			// An agent stores its dialogue only once its first tool
			// calls end, so a live one being copied may not have yet.
			original = dialoguemanager.Dialogue{
				AgentID:      agentID,
				WorkspaceURI: s.workspace.String(),
				SubAgent:     req.ForkOf != s.sessionKey,
			}
		case err != nil:
			return RunHandle{}, fmt.Errorf("get dialogue %s: %w", req.ForkOf, err)
		}
		if req.Peer != "" {
			dialogueID, err = dialoguemanager.NextPeerCopyID(ctx, s.store, req.ForkOf, req.Peer)
		} else {
			dialogueID, err = dialoguemanager.NextForkID(ctx, s.store, req.ForkOf)
		}
		if err != nil {
			return RunHandle{}, fmt.Errorf("name the copy of %s: %w", req.ForkOf, err)
		}
	case s.GenerateDialogueID != nil:
		dialogueID = s.GenerateDialogueID(ctx, agentID)
	default:
		prefix := "sub-agent-" + agentID + "-"
		dialogueID = dialoguemanager.GenerateUniqueID(ctx, s.store, prefix)
	}
	sessionKey := dialogueID
	label := req.Label
	if label == "" {
		label = sessionKey
	}
	if len(req.Documents) > 0 && s.documents == nil {
		return RunHandle{}, errors.New("share documents: this session keeps no documents")
	}

	registry := s.registry
	if registry == nil {
		registry = NewRegistry()
	}
	// The caller's restrictions bind everything it spawns, so that a
	// restricted agent cannot escape them through an unrestricted child.
	policy := toolpolicy.Intersect(ToolPolicyFromContext(ctx), req.Tools)
	registry = registry.WithPolicy(policy)
	var extra []Tool
	for _, t := range s.childTools {
		if policy.AllowsTool(t.Definition().Function.Name) {
			extra = append(extra, t)
		}
	}
	extra = append(extra, req.ExtraTools...)
	if len(extra) > 0 {
		registry = registry.With(extra...)
	}
	prompt := req.SystemPrompt
	if prompt == "" {
		prompt = def.SystemPrompt
	}
	if prompt == "" {
		prompt = "You are a sub-agent. Complete the task."
	}
	projectInstructions := s.projectInstructions
	if req.OmitProjectInstructions {
		projectInstructions = ""
	}
	ag := NewAgent(svc, registry, s.skillRegistry, s.store, s.memory, Config{
		AutoCompactRatio:    req.AutoCompactRatio,
		SystemPrompt:        prompt,
		Attribution:         s.attribution,
		ProjectInstructions: projectInstructions,
		SessionKey:          sessionKey,
		AgentID:             agentID,
		Model:               entry,
		SubAgent:            true,
		Workspace:           s.workspace,
		Prompter:            s.prompter,
		Tools:               policy,
		Documents:           s.documents,
	})
	if req.Effort != "" {
		ag.SetEffort(req.Effort)
	}

	// Sub-agent runs inherit the caller's cancellation but have no
	// artificial deadline: a tool call may block indefinitely on user
	// input (e.g. ideauthorizer permission prompts), and a deadline
	// would cause those to fail spuriously. Cancellation still flows
	// from session teardown and from the parent agent closing the
	// returned iterator.
	runCtx, cancel := context.WithCancel(ctx)

	// If the caller supplied initial messages (e.g. a snapshot of the
	// parent dialogue), pre-create the child dialogue with the child's
	// own system prompt followed by those seed messages. Agent.Run will
	// then load this dialogue and append the current task message. The
	// dialogue's metadata mirrors what Agent.Run would write for a
	// freshly-created sub-agent dialogue (same WorkspaceURI source,
	// same SubAgent flag, same AgentID/Model), or for a copy, the
	// original's.
	if fork || (req.DialogueID == "" && len(req.InitialMessages) > 0) {
		seed := make([]llmapi.Message, 0, 1+len(req.InitialMessages))
		seed = append(seed, llmapi.Message{Role: llmapi.RoleSystem, Content: prompt})
		seed = append(seed, req.InitialMessages...)
		d := dialoguemanager.Dialogue{
			ID:           dialogueID,
			AgentID:      agentID,
			Model:        model,
			WorkspaceURI: s.workspace.String(),
			SubAgent:     true,
			Messages:     seed,
		}
		if fork {
			d.AgentID = original.AgentID
			d.WorkspaceURI = original.WorkspaceURI
			d.SubAgent = original.SubAgent
			d.ApprovedPlan = original.ApprovedPlan
			d.Overrides = original.Overrides
			d.ForkOf = req.ForkOf
			d.Peer = req.Peer
		}
		if createErr := s.store.Create(runCtx, d); createErr != nil {
			// Without its seed the copy would answer with no knowledge
			// of the original, or in a dialogue of another copy.
			if fork {
				cancel()
				return RunHandle{}, fmt.Errorf("create the copy of %s: %w", req.ForkOf, createErr)
			}
			slog.Warn("spawner: seed child dialogue",
				"error", createErr, "dialogueID", dialogueID)
		} else if fork {
			// The copy knows the original's conversation as it is now,
			// so it reads the documents of all its results as its own.
			if err := dialoguemanager.CopyDocuments(s.store, req.ForkOf, dialogueID, nil); err != nil {
				slog.Warn("spawner: copy documents", "error", err, "dialogueID", dialogueID)
			}
		}
	}
	// Shared documents come after those a copy inherits, whose IDs they
	// must not take.
	if len(req.Documents) > 0 {
		granted, err := s.documents.Import(dialogueID, req.GrantFrom, "", req.Documents)
		if err != nil {
			cancel()
			return RunHandle{}, fmt.Errorf("share documents: %w", err)
		}
		req.Message = grantNote(granted) + req.Message
	}

	var runOpts []RunOption
	if req.DisplayMessage != "" {
		runOpts = append(runOpts, WithDisplayMessage(req.DisplayMessage))
	}
	if len(req.Attachments) > 0 {
		runOpts = append(runOpts, WithAttachments(req.Attachments))
	}
	if req.AdditionalContext != "" {
		runOpts = append(runOpts, WithAdditionalContext(req.AdditionalContext))
	}
	if req.Sender != "" {
		runOpts = append(runOpts, WithSender(req.Sender))
	}
	if len(req.ToolCallResults) > 0 {
		runOpts = append(runOpts, WithToolCallResults(req.ToolCallResults))
	}
	end := func() {}
	if req.DialogueID == "" && !fork {
		end = s.record(ctx, dialogueID, req)
	}
	var waitForCopies func()
	if s.TrackTurn != nil {
		var finish func(error)
		finish, waitForCopies = s.TrackTurn(DialogueIDFromContext(ctx), dialogueID)
		recordEnd := end
		end = sync.OnceFunc(func() {
			recordEnd()
			finish(nil)
		})
	}
	inner := ag.Run(runCtx, dialogueID, req.Message, runOpts...)
	it := &spawnerIterator{
		inner:         inner,
		cancel:        cancel,
		end:           end,
		waitForCopies: waitForCopies,
		store:         s.store,
		dialogueID:    dialogueID,
		cleanup:       req.Cleanup,
		hooks:         s.hookRunner,
		workspace:     s.workspace,
	}

	return RunHandle{
		SessionKey: sessionKey,
		DialogueID: dialogueID,
		Label:      label,
		Events:     it,
	}, nil
}

// ListAgents returns the agents that this session's agent
// is permitted to spawn.
func (s *GoroutineSpawner) ListAgents() []AgentSummary {
	defs := s.config.AllowedAgents(s.agentID)
	result := make([]AgentSummary, len(defs))
	for i, d := range defs {
		result[i] = AgentSummary{ID: d.ID, Name: d.Name}
	}
	return result
}

func (s *GoroutineSpawner) isAllowed(targetID string) bool {
	requester, ok := s.config.Get(s.agentID)
	if !ok {
		return false
	}
	if requester.AllowAny {
		return true
	}
	return slices.Contains(requester.AllowSpawn, targetID)
}

// spawnerIterator wraps an event iterator and, on Close,
// cancels the sub-agent's context and optionally deletes
// its dialogue.
type spawnerIterator struct {
	inner  iterator.Iterator[Event]
	cancel context.CancelFunc
	// end ends the run's record once its events end.
	end           func()
	waitForCopies func()
	store         dialoguemanager.Store
	dialogueID    string
	cleanup       string
	hooks         *hooks.Runner
	workspace     workspaceapi.URI
}

func (s *spawnerIterator) Next(ctx context.Context) (Event, bool) {
	ev, ok := s.inner.Next(ctx)
	if !ok {
		s.end()
	}
	return ev, ok
}

func (s *spawnerIterator) Err() error {
	return s.inner.Err()
}

func (s *spawnerIterator) Close() error {
	s.cancel()
	err := s.inner.Close()
	s.end()
	// SessionEnd hook (reason=subagent): fire-and-forget once the
	// child agent loop has exited.
	s.hooks.Run(context.Background(), hooks.Payload{
		SessionID:     s.dialogueID,
		Cwd:           s.workspace,
		HookEventName: hooks.EventSessionEnd,
		Reason:        "subagent",
	})
	if s.cleanup == "delete" {
		if s.waitForCopies != nil {
			s.waitForCopies()
		}
		delCtx, delCancel := context.WithTimeout(
			context.Background(), 10*time.Second,
		)
		defer delCancel()
		if delErr := s.store.Delete(delCtx, s.dialogueID); delErr != nil {
			slog.Warn("spawner: cleanup dialogue",
				"error", delErr,
				"dialogueID", s.dialogueID)
		}
	}
	return err
}
