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

package dream

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/configedit"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/ide/vctrl/gitenv"
	"unstable.build/rune/internal/llm/llmconversation"
)

// ProgressType describes the kind of progress being reported.
type ProgressType int

const (
	// ProgressBootstrap reports initialization of the memory workspace.
	ProgressBootstrap ProgressType = iota + 1 // Initializing memory workspace
	// ProgressAnalyzing reports analysis of a conversation.
	ProgressAnalyzing // Analyzing a conversation
	// ProgressWriting reports writing memory files.
	ProgressWriting // Writing memory files
	// ProgressVerifying reports verification steps such as go build/test.
	ProgressVerifying // Running go build/test
	// ProgressFixing reports automated fix attempts.
	ProgressFixing // Re-running agent to fix failed tests
	// ProgressMigrating reports migration after schema upgrades.
	ProgressMigrating // Fixing compilation after schema upgrade
	// ProgressToolCall reports an agent tool invocation.
	ProgressToolCall // Agent invoked a tool
	// ProgressToolResult reports completion of an agent tool.
	ProgressToolResult // Tool finished executing
	// ProgressError reports a non-fatal error while processing a dialogue.
	ProgressError // Non-fatal error processing a dialogue
	// ProgressPhaseStart reports the start of a post-dream phase.
	ProgressPhaseStart // Starting a post-dream phase
	// ProgressPhaseFinish reports successful completion of a phase.
	ProgressPhaseFinish // Phase completed successfully
	// ProgressDone reports completion of all dialogue processing.
	ProgressDone // Finished all dialogues
	// ProgressNote reports what a phase found, or why it did nothing.
	ProgressNote // A finding or the reason a phase did nothing
)

// Progress reports forward movement of the dream process.
type Progress struct {
	Type       ProgressType
	DialogueID string
	Message    string
	Progress   int    // current item index (0-based)
	Total      int    // total items to process
	Units      string // e.g., "dialogues"
	ToolName   string // for ProgressToolCall/ProgressToolResult
	IsError    bool   // for ProgressToolResult: was it a tool error?
	// Duration is set on ProgressToolResult and reports how long the
	// tool took to execute. Zero when the tool did not report a
	// duration.
	Duration time.Duration
}

// Deps holds all dependencies for the Dream function.
type Deps struct {
	LLM            llmapi.Service
	Store          dialoguemanager.Store // conversation source
	Storage        storageapi.Service    // dream state persistence
	FS             workspaceapi.FileSystem
	Exec           workspaceapi.Executor
	LSP            semanticapi.LSP          // for querying memory workspace categories
	Parser         syntaxapi.Parser         // for structural queries
	Notifications  browserapi.Notifications // for skill registry warnings
	DataPath       string                   // memory workspace root
	Model          llmapi.ModelEntry        // resolved LLM model entry (passed to agent config)
	MaxFixAttempts int                      // 0 uses defaultMaxFixAttempts
	// Search, when set, gives the dream agents remember, so that they find
	// the memories that already cover what they read.
	Search searchapi.Searcher
	// RecallLog holds the memories recall added to each turn, from which
	// refine learns; without it refine never runs.
	RecallLog *memory.RecallLog
	// Consolidate runs consolidation even when it has finished, starting
	// over.
	Consolidate bool
	// DryRun only reports what consolidation would merge: no other phase
	// runs, and no agent.
	DryRun bool

	// SourceDialoguePrompt, if set, replaces the default "Source Dialogue
	// Tracking" section in the system prompt. Use this to describe the
	// conversation source and which helper function to call in
	// FetchConversation implementations.
	SourceDialoguePrompt string

	// FetchHelper is the name of the helper function that FetchConversation
	// implementations should call (e.g. "FetchDialogue", "FetchClaudeDialogue").
	// When set, all examples in the system prompt use this name instead of
	// "FetchDialogue". Defaults to "FetchDialogue" when empty.
	FetchHelper string
}

const (
	dreamMaxIterations    = 50
	defaultMaxFixAttempts = 3
)

// Phase represents a processing phase in the dream pipeline.
type Phase struct {
	Name        string
	Description string
	// Ready reports whether the phase has work; a nil Ready always has.
	Ready func(ctx context.Context, deps Deps, state DreamState) (bool, error)
	Run   func(ctx context.Context, ch chan<- Progress, deps Deps,
		state *DreamState, stateStore *dreamStateStore) error
}

// phases holds the registered pipeline phases in execution order.
var phases = []Phase{
	{
		Name:        "extract",
		Description: "Extract memories from conversations",
		Run:         runExtractPhase,
	},
	consolidatePhase(),
	refinePhase(),
}

// NewAgentPhase creates a Phase that runs a single agent with the given
// system prompt and user prompt. If userPrompt returns "", the phase is
// skipped. After the agent runs, the phase verifies and retries on failure.
func NewAgentPhase(name, description, systemPrompt string,
	userPrompt func(ctx context.Context, deps Deps, state DreamState) (string, error)) Phase {
	return Phase{
		Name:        name,
		Description: description,
		Run: func(ctx context.Context, ch chan<- Progress, deps Deps,
			state *DreamState, stateStore *dreamStateStore) error {
			msg, err := userPrompt(ctx, deps, *state)
			if err != nil {
				return fmt.Errorf("user prompt: %w", err)
			}
			if msg == "" {
				return nil
			}
			return runAgentPhase(ctx, ch, deps, name, systemPrompt, msg)
		},
	}
}

// runAgentPhase runs an agent of phase name on msg, then verifies the
// module, running the agent again to fix it up to deps.MaxFixAttempts times.
func runAgentPhase(ctx context.Context, ch chan<- Progress, deps Deps, name, systemPrompt, msg string) error {
	cwd, err := deps.FS.URI(deps.DataPath)
	if err != nil {
		return fmt.Errorf("resolve cwd URI: %w", err)
	}
	registry := agent.NewRegistry(dreamTools(deps, cwd)...)
	skillRegistry := skills.NewRegistry(deps.FS, cwd, nil, deps.Notifications)
	store := newEphemeralStore()

	ag := agent.NewAgent(deps.LLM, registry, skillRegistry, store, agent.NoMemory(), agent.Config{
		MaxIterations: dreamMaxIterations,
		SystemPrompt:  systemPrompt,
		Model:         deps.Model,
	})

	dialogueID := uuid.New().String()

	if err := runAgent(ctx, ch, ag, dialogueID, "", msg); err != nil {
		return fmt.Errorf("agent: %w", err)
	}

	maxFix := deps.MaxFixAttempts
	if maxFix == 0 {
		maxFix = defaultMaxFixAttempts
	}

	for attempt := range maxFix {
		verifyErr := Verify(ctx, deps.Exec, deps.DataPath)
		if verifyErr == nil {
			return nil
		}

		slog.Warn("phase verify failed, running agent to fix",
			"struct", "dream", "phase", name,
			"attempt", attempt+1, "maxAttempts", maxFix,
			"error", verifyErr)

		fixPrompt := fmt.Sprintf("`go test ./...` failed.\n"+
			"Fix the code so the tests pass.\n\n"+
			"```\n%s\n```", verifyErr)
		if err := runAgent(ctx, ch, ag, dialogueID, "", fixPrompt); err != nil {
			return fmt.Errorf("fix agent (attempt %d/%d): %w", attempt+1, maxFix, err)
		}
	}

	if err := Verify(ctx, deps.Exec, deps.DataPath); err != nil {
		return fmt.Errorf("verify after %d fix attempts: %w", maxFix, err)
	}
	return nil
}

// Dream processes unprocessed dialogues, but for the private ones, and
// extracts durable memories.
// It returns an iterator that yields Progress events. Errors terminate
// the iterator: Next returns false and Err returns the error.
// Per-dialogue agent failures are non-fatal: the dialogue is skipped
// and retried on the next Dream call.
func Dream(ctx context.Context, deps Deps) (iterator.Iterator[Progress], error) {
	if err := validateDeps(deps); err != nil {
		return nil, err
	}

	deps.Store = dialoguemanager.SharedStore(deps.Store)
	ch := make(chan Progress, 1)
	runCtx, cancel := context.WithCancel(ctx)
	it := &progressIterator{
		ch:     ch,
		cancel: cancel,
		done:   make(chan struct{}),
	}

	go debug.CapturePanicReport(func() {

		defer close(it.done)
		defer close(ch)
		it.runErr = runDream(runCtx, ch, deps)

	})

	return it, nil
}

func validateDeps(deps Deps) error {
	switch {
	case deps.LLM == nil:
		panic("dream: LLM is required")
	case deps.Store == nil:
		panic("dream: Store is required")
	case deps.Storage == nil:
		panic("dream: Storage is required")
	case deps.FS == nil:
		panic("dream: FS is required")
	case deps.Exec == nil:
		panic("dream: Exec is required")
	case deps.LSP == nil:
		panic("dream: LSP is required")
	case deps.DataPath == "":
		panic("dream: DataPath is required")
	}
	return nil
}

func runDream(ctx context.Context, ch chan<- Progress, deps Deps) error {
	// Bootstrap.
	emit(ctx, ch, Progress{Type: ProgressBootstrap, Message: "initializing memory workspace"})
	// Git is required for the validation phase's worktree fork but the
	// pipeline degrades gracefully without it.
	hasGit := gitAvailable()
	bsResult, err := bootstrap(deps.FS, deps.DataPath, func() error {
		if !hasGit {
			return nil
		}
		// An upgrade rewrites files the user or dream may have edited
		// since the last commit; keep them in history first.
		if err := ensureGitRepo(ctx, deps.FS, deps.Exec, deps.DataPath); err != nil {
			return fmt.Errorf("ensure git repo: %w", err)
		}
		return gitCommitAll(ctx, deps.Exec, deps.DataPath,
			fmt.Sprintf("memory module before upgrade to v%d", templateVersion))
	})
	if err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	switch bsResult.Action {
	case actionCreated:
		emit(ctx, ch, Progress{Type: ProgressBootstrap, Message: "bootstrapped memory module"})
	case actionUpgraded:
		emit(ctx, ch, Progress{Type: ProgressBootstrap, Message: "upgraded memory module"})
	}

	// Run go mod tidy after fresh bootstrap or upgrade.
	if bsResult.Action == actionCreated || bsResult.Action == actionUpgraded {
		emit(ctx, ch, Progress{Type: ProgressBootstrap,
			Message: "upgrading memory module dependencies"})
		if err := goModTidy(ctx, deps.Exec, deps.DataPath); err != nil {
			return fmt.Errorf("go mod tidy: %w", err)
		}
		emit(ctx, ch, Progress{Type: ProgressBootstrap,
			Message: "upgraded memory module dependencies"})
	}

	// If upgraded, fix existing memories for the new template version.
	if bsResult.Action == actionUpgraded {
		if err := fixUpgradeCompat(ctx, ch, deps, bsResult.FromVersion); err != nil {
			return fmt.Errorf("fix upgrade: %w", err)
		}
	}

	// Ensure memory workspace is a git repository when git is available.
	if hasGit {
		if err := ensureGitRepo(ctx, deps.FS, deps.Exec, deps.DataPath); err != nil {
			return fmt.Errorf("ensure git repo: %w", err)
		}

		// If bootstrap created or upgraded, commit clean state.
		if bsResult.Action == actionCreated || bsResult.Action == actionUpgraded {
			if err := gitCommitAll(ctx, deps.Exec, deps.DataPath, "bootstrap/upgrade memory module"); err != nil {
				return fmt.Errorf("git commit bootstrap: %w", err)
			}
		}
	}

	// Load dream state.
	stateStore := newDreamState(deps.Storage)
	state, err := stateStore.load(ctx)
	if err != nil {
		return fmt.Errorf("load state: %w", err)
	}

	// Run pipeline phases.
	for _, phase := range phases {
		if err := ctx.Err(); err != nil {
			return err
		}
		if deps.DryRun && phase.Name != consolidatePhaseName {
			continue
		}
		if phase.Ready != nil {
			ready, err := phase.Ready(ctx, deps, state)
			if err != nil {
				return fmt.Errorf("phase %s: %w", phase.Name, err)
			}
			if !ready {
				continue
			}
		}

		emit(ctx, ch, Progress{
			Type:    ProgressPhaseStart,
			Message: fmt.Sprintf("Starting phase: %s", phase.Description),
		})

		if err := phase.Run(ctx, ch, deps, &state, stateStore); err != nil {
			return fmt.Errorf("phase %s: %w", phase.Name, err)
		}

		emit(ctx, ch, Progress{
			Type:    ProgressPhaseFinish,
			Message: fmt.Sprintf("Completed phase: %s", phase.Description),
		})
	}

	// Commit all phase changes in a single commit. When the validation
	// phase is implemented, this commit only happens after validation
	// succeeds — keeping the git history clean.
	if hasGit {
		if err := gitCommitAll(ctx, deps.Exec, deps.DataPath, "dream: update memories"); err != nil {
			return fmt.Errorf("git commit: %w", err)
		}
	}

	emit(ctx, ch, Progress{
		Type:    ProgressDone,
		Message: "Dream complete",
	})
	return nil
}

const (
	// activeDialogueAge is how recently a dialogue may have changed and still
	// wait for the next dream, since the user may still be adding to it.
	activeDialogueAge = 10 * time.Minute
	// chunkLimit is the most runes of new exchanges one extraction run reads.
	chunkLimit = 60000
	// contextExchanges is how many earlier exchanges precede a chunk, so the
	// agent knows what the new ones follow.
	contextExchanges = 2
)

// runExtractPhase implements Phase 1: process dialogues into memories. Each
// exchange is processed once, whichever dialogue it is in: those a fork, an
// archived copy or a grown dialogue repeats have fingerprints already seen.
func runExtractPhase(ctx context.Context, ch chan<- Progress, deps Deps,
	state *DreamState, stateStore *dreamStateStore) error {
	log := slog.With("struct", "dream")

	exchanges, err := newExchangeStore(deps.Storage)
	if err != nil {
		return err
	}
	records, err := exchanges.records(ctx)
	if err != nil {
		return err
	}
	if err := seedExchanges(ctx, ch, deps, state, stateStore, exchanges, records); err != nil {
		return fmt.Errorf("record processed conversations: %w", err)
	}
	seen := fingerprintSet{}
	for _, r := range records {
		seen.addRecord(r)
	}

	// Discover existing categories via LSP.
	existingCategories := discoverCategories(ctx, deps.LSP)
	log.Debug("discovered categories", "count", len(existingCategories))

	// Pre-collect new/updated dialogue headers so callers (and the
	// REPL ProgressWriter) know the total work up front. Without this
	// total, percentage-style progress bars cannot render meaningful
	// numbers for the new-dialogue branch.
	newHeaders, err := collectNewHeaders(ctx, deps.Store, records, time.Now())
	if err != nil {
		return fmt.Errorf("list dialogues: %w", err)
	}
	newTotal := len(newHeaders)

	for idx, h := range newHeaders {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d, err := deps.Store.Get(ctx, h.ID)
		if err != nil {
			log.Warn("get dialogue failed, skipping",
				"dialogueID", h.ID, "error", err)
			continue
		}
		emit(ctx, ch, Progress{
			Type:       ProgressAnalyzing,
			DialogueID: d.ID,
			Message:    fmt.Sprintf("conversation %q", d.ID),
			Progress:   idx,
			Total:      newTotal,
			Units:      "conversations",
		})
		err = dreamDialogue(ctx, ch, deps, d, existingCategories, idx, newTotal,
			records[d.ID], seen, exchanges)
		if err != nil {
			log.Warn("dream dialogue failed, skipping",
				"dialogueID", d.ID, "error", err)
			emit(ctx, ch, Progress{
				Type:       ProgressError,
				DialogueID: d.ID,
				Message:    fmt.Sprintf("failed: %s", err),
				Progress:   idx,
				Total:      newTotal,
				Units:      "conversations",
			})
		}
	}

	return nil
}

// seedExchanges records the exchanges of every dialogue the state from
// before exchange records says was dreamed at its current version, then
// drops that state. Dialogues that changed since are left to be processed
// as new.
func seedExchanges(ctx context.Context, ch chan<- Progress, deps Deps, state *DreamState,
	stateStore *dreamStateStore, exchanges *exchangeStore, records map[string]dialogueRecord) error {
	dreamed, err := stateStore.loadLegacyDreamed(ctx)
	if err != nil || len(dreamed) == 0 {
		return err
	}
	emit(ctx, ch, Progress{Type: ProgressBootstrap, Message: "recording processed conversations"})
	it, err := deps.Store.List(ctx)
	if err != nil {
		return err
	}
	headers, err := iterator.ToSlice(ctx, it)
	_ = it.Close()
	if err != nil {
		return err
	}
	for _, h := range headers {
		v, ok := dreamed[h.ID]
		if _, done := records[h.ID]; done || !ok || v != h.Version {
			continue
		}
		d, err := deps.Store.Get(ctx, h.ID)
		if err != nil {
			slog.Warn("dream: read dreamed dialogue", "dialogueID", h.ID, "error", err)
			continue
		}
		msgs := llmconversation.FromLLM(d.Messages)
		var fps []uint64
		for _, ex := range llmconversation.Exchanges(msgs) {
			fps = append(fps, llmconversation.Fingerprint(msgs, ex))
		}
		r := dialogueRecord{ID: d.ID, Version: d.Version, Exchanges: encodeFingerprints(fps)}
		if err := exchanges.save(ctx, r); err != nil {
			return err
		}
		records[d.ID] = r
	}
	return stateStore.save(ctx, *state)
}

// Backlog counts the conversations dream has yet to read, as the next dream
// finds them: private and sub-agents' conversations and those changed in the
// last ten minutes are left out. It reads the conversations' headers only.
func Backlog(ctx context.Context, store dialoguemanager.Store, storage storageapi.Service) (int, error) {
	exchanges, err := newExchangeStore(storage)
	if err != nil {
		return 0, err
	}
	records, err := exchanges.records(ctx)
	if err != nil {
		return 0, err
	}
	dreamed, err := newDreamState(storage).loadLegacyDreamed(ctx)
	if err != nil {
		return 0, err
	}
	headers, err := collectNewHeaders(ctx, dialoguemanager.SharedStore(store), records, time.Now())
	if err != nil {
		return 0, fmt.Errorf("list dialogues: %w", err)
	}
	n := 0
	for _, h := range headers {
		if _, recorded := records[h.ID]; !recorded {
			if v, ok := dreamed[h.ID]; ok && v == h.Version {
				continue
			}
		}
		n++
	}
	return n, nil
}

// collectNewHeaders enumerates dialogue headers via store.List and returns
// those with exchanges dream has not processed: their Version differs from
// the one their record was completed at. Sub-agent dialogues, whose result
// already is in their parent's, and dialogues changed in the last
// activeDialogueAge are left out. The full slice is buffered in memory so
// callers know the total up front; the dialogue store is expected to
// contain at most thousands of headers.
func collectNewHeaders(
	ctx context.Context, store dialoguemanager.Store, records map[string]dialogueRecord, now time.Time,
) ([]dialoguemanager.DialogueHeader, error) {
	it, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = it.Close() }()
	filtered := iterator.Filter(it, func(h dialoguemanager.DialogueHeader) bool {
		if h.SubAgent || now.Sub(h.UpdatedAt) < activeDialogueAge {
			return false
		}
		r, ok := records[h.ID]
		return !ok || r.Version != h.Version
	})
	return iterator.ToSlice(ctx, filtered)
}

// dreamDialogue extracts memories from the exchanges of d that no dialogue
// has had processed, in chunks of at most chunkLimit runes, and records each
// chunk's exchanges once it verifies, so that a failure resumes after the
// last verified chunk. Exchanges that restate history, such as compaction
// summaries, are recorded without being processed.
func dreamDialogue(
	ctx context.Context, ch chan<- Progress, deps Deps,
	d dialoguemanager.Dialogue, existingCategories []string,
	index, total int, rec dialogueRecord, seen fingerprintSet, exchanges *exchangeStore,
) error {
	msgs := llmconversation.FromLLM(d.Messages)
	exs := llmconversation.Exchanges(msgs)
	done := fingerprintSet{}
	done.addRecord(rec)
	var fresh []int
	fps := make([]uint64, len(exs))
	for i, ex := range exs {
		fps[i] = llmconversation.Fingerprint(msgs, ex)
		if seen[fps[i]] || done[fps[i]] || llmconversation.Context(msgs, ex) {
			done[fps[i]] = true
			continue
		}
		if !slices.ContainsFunc(fresh, func(j int) bool { return fps[j] == fps[i] }) {
			fresh = append(fresh, i)
		}
	}
	record := func(version int64) error {
		recorded := make([]uint64, 0, len(done))
		for fp := range done {
			recorded = append(recorded, fp)
		}
		slices.Sort(recorded)
		return exchanges.save(ctx, dialogueRecord{ID: d.ID, Version: version, Exchanges: encodeFingerprints(recorded)})
	}
	if len(fresh) == 0 {
		return record(d.Version)
	}

	chunks := chunkExchanges(msgs, exs, fresh)
	for ci, chunk := range chunks {
		msg := chunkMessage(d.ID, msgs, exs, chunk)
		if err := extractChunk(ctx, ch, deps, d.ID, existingCategories, msg, index, total); err != nil {
			return err
		}
		for _, i := range chunk {
			done[fps[i]] = true
			seen[fps[i]] = true
		}
		version := rec.Version
		if ci == len(chunks)-1 {
			version = d.Version
		}
		if err := record(version); err != nil {
			return err
		}
	}
	return nil
}

// chunkExchanges groups the exchanges fresh indexes, in order, into chunks
// of at most chunkLimit runes of rendered text. An exchange longer than
// that is a chunk of its own, cut when rendered.
func chunkExchanges(msgs []llmconversation.Message, exs []llmconversation.Exchange, fresh []int) [][]int {
	var chunks [][]int
	size := 0
	for _, i := range fresh {
		n := min(utf8.RuneCountInString(renderExchange(msgs, exs[i])), chunkLimit)
		if len(chunks) == 0 || size+n > chunkLimit {
			chunks = append(chunks, nil)
			size = 0
		}
		chunks[len(chunks)-1] = append(chunks[len(chunks)-1], i)
		size += n
	}
	return chunks
}

// chunkMessage is the extraction agent's message for one chunk, preceded by
// the exchanges that come right before it in the dialogue.
func chunkMessage(id string, msgs []llmconversation.Message, exs []llmconversation.Exchange, chunk []int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Source dialogue ID: %s\n\n", id)
	var before []string
	for i := chunk[0] - 1; i >= 0 && len(before) < contextExchanges; i-- {
		if !llmconversation.Context(msgs, exs[i]) {
			before = append([]string{llmconversation.Cut(renderExchange(msgs, exs[i]), llmconversation.OutputLimit)}, before...)
		}
	}
	if len(before) > 0 {
		b.WriteString("Already processed, context only:\n\n")
		b.WriteString(strings.Join(before, "\n"))
		b.WriteString("\n")
	}
	b.WriteString("Analyze these exchanges of the conversation and extract durable memories:\n\n")
	parts := make([]string, len(chunk))
	for k, i := range chunk {
		parts[k] = llmconversation.Cut(renderExchange(msgs, exs[i]), chunkLimit)
	}
	b.WriteString(strings.Join(parts, "\n"))
	return b.String()
}

func renderExchange(msgs []llmconversation.Message, ex llmconversation.Exchange) string {
	return llmconversation.Render(msgs, ex.First, ex.Last)
}

// dreamTools are the tools every dream agent gets: the default tools over
// the memory module, and remember when deps can search it.
func dreamTools(deps Deps, cwd workspaceapi.URI) []agent.Tool {
	tools, _ := agentools.DefaultTools(deps.FS, deps.Exec, cwd, deps.LSP, agentools.NoIndex(), agentools.Config{}, configedit.NopConfig())
	if deps.Search != nil {
		tools = append(tools, agentools.NewRemember(deps.Search, deps.FS, deps.DataPath))
	}
	return tools
}

// extractChunk runs the extraction agent on msg, then verifies the module,
// running the agent again to fix it up to deps.MaxFixAttempts times.
func extractChunk(
	ctx context.Context, ch chan<- Progress, deps Deps, sourceID string,
	existingCategories []string, msg string, index, total int,
) error {
	prompt := systemPrompt(deps.DataPath, existingCategories, deps.SourceDialoguePrompt, deps.FetchHelper, deps.Search != nil)

	cwd, err := deps.FS.URI(deps.DataPath)
	if err != nil {
		return fmt.Errorf("resolve cwd URI: %w", err)
	}
	registry := agent.NewRegistry(dreamTools(deps, cwd)...)
	skillRegistry := skills.NewRegistry(deps.FS, cwd, nil, deps.Notifications)
	store := newEphemeralStore()

	ag := agent.NewAgent(deps.LLM, registry, skillRegistry, store, agent.NoMemory(), agent.Config{
		MaxIterations: dreamMaxIterations,
		SystemPrompt:  prompt,
		Model:         deps.Model,
	})

	dialogueID := uuid.New().String()

	emit(ctx, ch, Progress{
		Type:       ProgressWriting,
		DialogueID: sourceID,
		Message:    "extracting memories",
		Progress:   index,
		Total:      total,
		Units:      "conversations",
	})

	preReads := preReadWorkspaceFiles(deps.FS, deps.DataPath)

	err = runAgent(ctx, ch, ag, dialogueID, sourceID, msg, agent.WithToolCallResults(preReads))
	if err != nil {
		return fmt.Errorf("agent: %w", err)
	}

	maxFix := deps.MaxFixAttempts
	if maxFix == 0 {
		maxFix = defaultMaxFixAttempts
	}

	for attempt := range maxFix {
		if err := ctx.Err(); err != nil {
			return err
		}
		emit(ctx, ch, Progress{
			Type:       ProgressVerifying,
			DialogueID: sourceID,
			Message:    "verifying memories",
			Progress:   index,
			Total:      total,
			Units:      "conversations",
		})

		verifyErr := Verify(ctx, deps.Exec, deps.DataPath)
		if verifyErr == nil {
			return nil
		}

		slog.Warn("verification failed, running agent to fix",
			"struct", "dream", "dialogueID", sourceID,
			"attempt", attempt+1, "maxAttempts", maxFix,
			"error", verifyErr)

		emit(ctx, ch, Progress{
			Type:       ProgressFixing,
			DialogueID: sourceID,
			Message:    fmt.Sprintf("fixing tests (attempt %d/%d)", attempt+1, maxFix),
			Progress:   index,
			Total:      total,
			Units:      "conversations",
		})

		fixPrompt := fmt.Sprintf("`go test ./...` failed in the memory workspace.\n"+
			"Fix the code so the tests pass.\n\n"+
			"```\n%s\n```", verifyErr)
		if err := runAgent(ctx, ch, ag, dialogueID, sourceID, fixPrompt); err != nil {
			return fmt.Errorf("fix agent (attempt %d/%d): %w", attempt+1, maxFix, err)
		}
	}

	// Final verify after last fix attempt.
	emit(ctx, ch, Progress{
		Type:       ProgressVerifying,
		DialogueID: sourceID,
		Message:    "final verification",
		Progress:   index,
		Total:      total,
		Units:      "conversations",
	})
	if err := Verify(ctx, deps.Exec, deps.DataPath); err != nil {
		return fmt.Errorf("verify after %d fix attempts: %w", maxFix, err)
	}
	return nil
}

// runAgent executes one agent turn, forwarding tool call and result
// events as Progress so the caller can display them.
func runAgent(
	ctx context.Context, ch chan<- Progress,
	ag *agent.Agent, dialogueID, sourceDialogueID string,
	message string, opts ...agent.RunOption,
) error {
	it := ag.Run(ctx, dialogueID, message, opts...)

	var agentErr error
	for {
		ev, ok := it.Next(ctx)
		if !ok {
			break
		}
		switch ev.Type {
		case agent.EventToolCall:
			emit(ctx, ch, Progress{
				Type:       ProgressToolCall,
				DialogueID: sourceDialogueID,
				ToolName:   ev.ToolName,
				Message:    ev.ToolSummary,
			})
		case agent.EventToolResult:
			emit(ctx, ch, Progress{
				Type:       ProgressToolResult,
				DialogueID: sourceDialogueID,
				ToolName:   ev.ToolName,
				Message:    ev.ToolSummary,
				IsError:    ev.IsError,
				Duration:   ev.ToolDuration,
			})
		case agent.EventError:
			agentErr = ev.Error
		}
	}
	if err := it.Err(); err != nil && agentErr == nil {
		agentErr = err
	}
	_ = it.Close()
	return agentErr
}

const goModTidyTimeout = 120 * time.Second

// goModTidy runs `go mod tidy` in the memory workspace to resolve dependencies.
func goModTidy(ctx context.Context, exec workspaceapi.Executor, dataPath string) error {
	ctx, cancel := context.WithTimeout(ctx, goModTidyTimeout)
	defer cancel()

	var buf bytes.Buffer
	watcher := workspaceapi.ChanProcessWatcher(make(chan error, 1))

	_, err := exec.Start(ctx, workspaceapi.Cmd{
		Path:    "go",
		Args:    []string{"mod", "tidy"},
		Dir:     dataPath,
		Env:     os.Environ(),
		Stdout:  &buf,
		Stderr:  &buf,
		Watcher: watcher,
	})
	if err != nil {
		return fmt.Errorf("start go mod tidy: %w", err)
	}

	select {
	case procErr := <-watcher.WatchProcess():
		if procErr != nil {
			return fmt.Errorf("go mod tidy failed:\n%s\n%w", buf.String(), procErr)
		}
	case <-ctx.Done():
		return ctx.Err()
	}

	return nil
}

const gitTimeout = 30 * time.Second

// gitAvailable reports whether the git binary is on the PATH.
func gitAvailable() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

// ensureGitRepo initialises a git repository in dataPath if one does not
// already exist. This is required for the validation phase's git worktree fork.
func ensureGitRepo(ctx context.Context, fs workspaceapi.FileSystem,
	exec workspaceapi.Executor, dataPath string) error {

	_, err := fs.Stat(filepath.Join(dataPath, ".git"))
	if err == nil {
		return nil // already a git repo
	}

	if err := runGitCmd(ctx, exec, dataPath, "init"); err != nil {
		return fmt.Errorf("git init: %w", err)
	}
	if err := runGitCmd(ctx, exec, dataPath, "add", "."); err != nil {
		return fmt.Errorf("git add: %w", err)
	}
	if err := runGitCmd(ctx, exec, dataPath,
		"-c", "user.name=rune-agent", "-c", "user.email=rune-agent@localhost",
		"-c", "commit.gpgsign=false",
		"commit", "-m", "initialize memory module"); err != nil {
		return fmt.Errorf("git commit: %w", err)
	}
	return nil
}

// gitCommitAll stages all changes and commits them. Returns nil if there
// are no changes to commit.
func gitCommitAll(ctx context.Context, exec workspaceapi.Executor,
	dataPath, message string) error {

	if err := runGitCmd(ctx, exec, dataPath, "add", "."); err != nil {
		return fmt.Errorf("git add: %w", err)
	}
	err := runGitCmd(ctx, exec, dataPath,
		"-c", "user.name=rune-agent", "-c", "user.email=rune-agent@localhost",
		"-c", "commit.gpgsign=false",
		"commit", "-m", message)
	// git exits non-zero when there is nothing to commit; this is expected
	// and not an error for our use case.
	if err != nil && strings.Contains(err.Error(), "nothing to commit") {
		return nil
	}
	return err
}

// runGitCmd runs a git command in the given directory and waits for it to finish.
func runGitCmd(ctx context.Context, exec workspaceapi.Executor,
	dataPath string, args ...string) error {

	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	var buf bytes.Buffer
	watcher := workspaceapi.ChanProcessWatcher(make(chan error, 1))

	_, err := exec.Start(ctx, workspaceapi.Cmd{
		Path:    "git",
		Args:    args,
		Dir:     dataPath,
		Env:     gitenv.Environ(),
		Stdout:  &buf,
		Stderr:  &buf,
		Watcher: watcher,
	})
	if err != nil {
		return fmt.Errorf("start git %s: %w", args[0], err)
	}

	select {
	case procErr := <-watcher.WatchProcess():
		if procErr != nil {
			return fmt.Errorf("git %s failed:\n%s\n%w", args[0], buf.String(), procErr)
		}
	case <-ctx.Done():
		return ctx.Err()
	}

	return nil
}

// fixUpgradeCompat runs versioned migration agents to fix compilation errors
// introduced by template upgrades between fromVersion and templateVersion.
func fixUpgradeCompat(ctx context.Context, ch chan<- Progress, deps Deps, fromVersion int) error {
	if fromVersion < 1 {
		fromVersion = 1
	}

	emit(ctx, ch, Progress{Type: ProgressMigrating,
		Message: "verifying memory module upgrade"})
	buildErr := Verify(ctx, deps.Exec, deps.DataPath)
	if buildErr == nil {
		emit(ctx, ch, Progress{Type: ProgressMigrating,
			Message: "verified memory module upgrade"})
		return nil
	}

	for v := fromVersion + 1; v <= templateVersion; v++ {
		m := migrations[v]

		emit(ctx, ch, Progress{
			Type:    ProgressMigrating,
			Message: fmt.Sprintf("migrating v%d\u2192v%d: %s", m.From, m.To, m.Description),
		})

		cwd, err := deps.FS.URI(deps.DataPath)
		if err != nil {
			return fmt.Errorf("resolve cwd URI: %w", err)
		}
		reg := agent.NewRegistry(dreamTools(deps, cwd)...)
		skillReg := skills.NewRegistry(deps.FS, cwd, nil, deps.Notifications)
		store := newEphemeralStore()

		ag := agent.NewAgent(deps.LLM, reg, skillReg, store, agent.NoMemory(), agent.Config{
			MaxIterations: dreamMaxIterations,
			SystemPrompt:  m.FixPrompt,
			Model:         deps.Model,
		})

		dialogueID := uuid.New().String()
		msg := fmt.Sprintf("`go test ./...` failed after template upgrade.\n"+
			"Fix all memory files so they compile and tests pass.\n\n"+
			"```\n%s\n```", buildErr)

		if err := runAgent(ctx, ch, ag, dialogueID, "", msg); err != nil {
			return fmt.Errorf("fix agent v%d\u2192v%d: %w", m.From, m.To, err)
		}

		buildErr = Verify(ctx, deps.Exec, deps.DataPath)
		if buildErr != nil {
			return fmt.Errorf("verify after migration v%d\u2192v%d: %w", m.From, m.To, buildErr)
		}
	}

	return nil
}

const verifyTimeout = 120 * time.Second

// Verify runs `go test ./...` in the memory module at dataPath, so that
// the module builds and its tests pass. Its error holds the test output.
func Verify(ctx context.Context, exec workspaceapi.Executor, dataPath string) error {
	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()

	var buf bytes.Buffer
	watcher := workspaceapi.ChanProcessWatcher(make(chan error, 1))

	_, err := exec.Start(ctx, workspaceapi.Cmd{
		Path:    "go",
		Args:    []string{"test", "./..."},
		Dir:     dataPath,
		Env:     os.Environ(),
		Stdout:  &buf,
		Stderr:  &buf,
		Watcher: watcher,
	})
	if err != nil {
		return fmt.Errorf("start go test: %w", err)
	}

	select {
	case procErr := <-watcher.WatchProcess():
		if procErr != nil {
			return fmt.Errorf("go test failed:\n%s\n%w", buf.String(), procErr)
		}
	case <-ctx.Done():
		return ctx.Err()
	}

	return nil
}

// discoverCategories queries the LSP for interface symbols in the
// memory workspace. Returns nil if LSP is unavailable.
func discoverCategories(ctx context.Context, lsp semanticapi.LSP) []string {
	if lsp == nil {
		return nil
	}

	symbols, err := lsp.WorkspaceSymbol(ctx, semanticapi.WorkspaceSymbolParams{
		Query: "Memory",
	})
	if err != nil {
		slog.Debug("failed to discover categories via LSP", "error", err)
		return nil
	}

	var categories []string
	for _, sym := range symbols {
		if sym.Kind == semanticapi.SymbolKindInterface {
			categories = append(categories, sym.Name)
		}
	}
	return categories
}

// workspaceFiles are the files every dream agent reads at the start.
// Pre-reading them avoids redundant read_file tool calls.
var workspaceFiles = []string{
	"categories.go",
	"conversation.go",
	"engine.go",
}

// preReadWorkspaceFiles reads the standard workspace files from disk
// and returns them as ToolCallResult entries for read_file.
func preReadWorkspaceFiles(fs workspaceapi.FileSystem, dataPath string) []agent.ToolCallResult {
	var results []agent.ToolCallResult
	for _, name := range workspaceFiles {
		path := filepath.Join(dataPath, name)
		f, err := fs.OpenFile(path, os.O_RDONLY, 0)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			continue
		}
		results = append(results, agent.ToolCallResult{
			ToolName:  "read_file",
			Arguments: fmt.Sprintf(`{"path":%q}`, name),
			Content:   string(data),
		})
	}
	return results
}

func emit(ctx context.Context, ch chan<- Progress, p Progress) {
	select {
	case ch <- p:
	case <-ctx.Done():
	}
}

// progressIterator adapts a channel to iterator.Iterator[Progress].
// The runErr field is set by the producer goroutine before closing ch.
type progressIterator struct {
	ch     <-chan Progress
	runErr error // set by goroutine before close(ch)
	mu     sync.Mutex
	err    error
	// cancel cancels the producer's derived context. Calling Close
	// invokes it; subsequent calls are no-ops thanks to sync.Once.
	cancel     context.CancelFunc
	cancelOnce sync.Once
	// done is closed by the producer goroutine when it exits.
	done chan struct{}
}

func (p *progressIterator) Next(ctx context.Context) (Progress, bool) {
	select {
	case ev, ok := <-p.ch:
		if !ok {
			p.mu.Lock()
			if p.runErr != nil {
				p.err = p.runErr
			}
			p.mu.Unlock()
			return Progress{}, false
		}
		return ev, true
	case <-ctx.Done():
		p.mu.Lock()
		p.err = ctx.Err()
		p.mu.Unlock()
		return Progress{}, false
	}
}

func (p *progressIterator) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *progressIterator) Close() error {
	if p.cancel != nil {
		p.cancelOnce.Do(p.cancel)
	}
	if p.done != nil {
		// Wait for the producer goroutine to fully exit so callers can
		// rely on Close meaning "producer stopped". Use a generous
		// safety deadline to avoid hanging the REPL if the producer is
		// stuck in a system call that ignores ctx cancellation.
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
		}
	}
	// Surface the producer's terminal error (typically ctx.Canceled
	// after Close) so callers querying Err() after Close see it even if
	// they never drained the channel to completion via Next.
	p.mu.Lock()
	if p.err == nil && p.runErr != nil {
		p.err = p.runErr
	}
	p.mu.Unlock()
	return nil
}
