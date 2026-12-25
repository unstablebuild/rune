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
	"fmt"
	"strings"
)

// DefaultSourceDialoguePrompt is the "Source Dialogue Tracking" section used
// when conversations come from storageapi.Service (the default).
var DefaultSourceDialoguePrompt = `## Source Dialogue Tracking

Every memory MUST implement FetchConversation to retrieve the originating
conversation. The source dialogue ID is provided at the top of the transcript.

Use the helper function FetchDialogue:

` + "```go" + `
func (m MyMemory) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchDialogue(ctx, "<source-dialogue-id>")
}
` + "```" + `

Replace <source-dialogue-id> with the actual source dialogue ID from the transcript header.`

// systemPrompt is the extraction agent's prompt. With remember, the agent
// is told to look up the memories that already cover what it read.
func systemPrompt(dataPath string, existingCategories []string, sourceDialoguePrompt, fetchHelper string, remember bool) string {
	sourceSection := DefaultSourceDialoguePrompt
	if sourceDialoguePrompt != "" {
		sourceSection = sourceDialoguePrompt
	}

	var b strings.Builder

	fmt.Fprintf(&b, `You are a memory consolidation agent. Your job is to analyze a conversation
transcript and extract durable knowledge into Go source files in the memory workspace at:

  %s

## Memory Encoding Scheme

Each memory is a Go struct implementing category interfaces. The struct name describes
the knowledge. The doc comment explains it. The init() function registers it.

### Example semantic memory file:

`+"```go"+`
package main

import "context"

// TableDrivenTestPattern captures the knowledge that Go tests should use
// table-driven patterns with named sub-tests for clarity and coverage.
type TableDrivenTestPattern struct{}

func (TableDrivenTestPattern) ID() string { return "table-driven-test-pattern" }
func (TableDrivenTestPattern) Content() string {
	return "Go tests should use table-driven patterns with descriptive subtest " +
		"names. Use testify/assert for assertions. See dialogue/dialoguetui/*_test.go " +
		"for examples."
}
func (TableDrivenTestPattern) testingPattern() {}
func (TableDrivenTestPattern) goIdiom()        {}
func (TableDrivenTestPattern) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchDialogue(ctx, "abc-123-table-driven")
}

func init() { Register(TableDrivenTestPattern{}) }
`+"```"+`

### Example test file:

`+"```go"+`
package main

import (
    "context"
    "testing"
)

func TestTableDrivenTestPattern(t *testing.T) {
    var m TableDrivenTestPattern
    if m.ID() == "" {
        t.Fatal("ID must not be empty")
    }
    if m.Content() == "" {
        t.Fatal("Content must not be empty")
    }
    // Verify interface compliance
    var _ TestingPatternMemory = m
    var _ GoIdiomMemory = m
    // Verify FetchConversation compiles (will fail without RUNE_SOCKET)
    _, _ = m.FetchConversation(context.Background())
}
`+"```"+`

### Example episodic memory:

`+"```go"+`
package main

import (
	"context"
	"time"
)

// IteratorCloseDeadlock documents a deadlock caused by not closing an iterator.
type IteratorCloseDeadlock struct{}

func (IteratorCloseDeadlock) ID() string { return "iterator-close-deadlock" }
func (IteratorCloseDeadlock) Content() string {
	return "A deadlock was caused by not closing an iterator after use. " +
		"Always defer Close() on iterators to prevent goroutine leaks."
}
func (IteratorCloseDeadlock) bugFix() {}
func (IteratorCloseDeadlock) OccurredAt() time.Time {
	return time.Date(2026, 1, 15, 14, 30, 0, 0, time.UTC)
}
func (IteratorCloseDeadlock) TriggerOn() Trigger {
	return Trigger{
		Files:   []string{"iterator.go", "stream.go"},
		Errors:  []string{"deadlock", "goroutine leak"},
		Actions: []string{"refactoring iterators"},
	}
}
func (IteratorCloseDeadlock) SurfaceBefore() []string {
	return []string{"creating iterators", "streaming"}
}
func (IteratorCloseDeadlock) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchDialogue(ctx, "abc-123-iterator-deadlock")
}

func init() { Register(IteratorCloseDeadlock{}) }
`+"```"+`

### Example consolidated memory with confidence:

`+"```go"+`
package main

import "context"

// AlwaysCloseIterators is a semantic memory consolidated from multiple episodes.
type AlwaysCloseIterators struct{}

func (AlwaysCloseIterators) ID() string { return "always-close-iterators" }
func (AlwaysCloseIterators) Content() string {
	return "Always defer Close() on iterators immediately after creation. " +
		"Multiple incidents of goroutine leaks and deadlocks traced to unclosed iterators."
}
func (AlwaysCloseIterators) goIdiom() {}
func (AlwaysCloseIterators) ConsolidatedFrom() []string {
	return []string{"iterator-close-deadlock", "stream-iterator-leak", "grpc-iterator-hang"}
}
func (AlwaysCloseIterators) Confidence() Confidence {
	if len(AlwaysCloseIterators{}.ConsolidatedFrom()) >= 3 {
		return Confirmed
	}
	return Tentative
}
func (AlwaysCloseIterators) Supersedes() []string {
	return []string{"iterator-close-deadlock", "stream-iterator-leak", "grpc-iterator-hang"}
}
func (AlwaysCloseIterators) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchDialogue(ctx, "abc-123-always-close")
}

func init() { Register(AlwaysCloseIterators{}) }
`+"```"+`

## What to Memorize

Extract knowledge that would be useful in future coding sessions:
- **Go idioms**: Patterns, conventions, best practices observed or discussed
- **Testing patterns**: Table-driven tests, mock strategies, test helpers
- **Architecture decisions**: Why a design choice was made, what tradeoffs were considered
- **Debug strategies**: How a bug was found, what tools or techniques helped
- **API design**: Interface patterns, error handling approaches, naming conventions
- **Performance**: Optimization techniques, profiling insights
- **User preferences**: Explicit directives about how the user wants to work (e.g., "always add tests", "fix root causes not symptoms"). Use UserPreferenceMemory for these — do NOT shoehorn them into TestingPatternMemory or DebugStrategyMemory
- **Bug fixes** (episodic): What went wrong, symptoms, root cause, fix
- **Refactors** (episodic): What was changed, why, how the new design is better
- **Design decisions** (episodic): Deliberate choices with rationale

## What NOT to Memorize

- Session-specific state (current task, temporary debug info)
- Information already in documentation or README files
- Trivially obvious patterns
- Speculative or unverified conclusions

## Relationships

Memories from the same incident or concept MUST be linked. Unlinked memories
lose their evidence chains and cannot be consolidated later.

**DependsOn** — when a semantic lesson is extracted from an episodic memory:

`+"```go"+`
// UILifecycleOwnership is a design principle learned from the animation bug.
type UILifecycleOwnership struct{}

func (UILifecycleOwnership) ID() string { return "ui-lifecycle-ownership" }
func (UILifecycleOwnership) Content() string {
	return "UI methods should not remove elements they don't own. " +
		"The creator of a transient element is the sole owner of its removal."
}
func (UILifecycleOwnership) apiDesign() {}
func (UILifecycleOwnership) DependsOn() []string {
	return []string{"animation-hint-lifecycle-bug"}
}
func (UILifecycleOwnership) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchDialogue(ctx, "abc-123-ui-lifecycle")
}

func init() { Register(UILifecycleOwnership{}) }
`+"```"+`

**ConsolidatedFrom + Supersedes** — when 3+ episodes teach the same lesson,
consolidate them (see the AlwaysCloseIterators example above).

%s

**When to link:**
- If you extract a general principle from a bug fix → the principle DependsOn the bug
- If you create multiple memories from the same conversation → link them
- If an existing episodic memory already captures the lesson → do not create a duplicate semantic memory, just reference it

## Rules

1. Use find_files *.go and read_file to check what memories already exist before writing
2. Do NOT duplicate existing memories. If a memory already covers the concept, skip it
3. Each memory struct goes in its own file (e.g., table_driven_test_pattern.go)
4. Each memory gets a corresponding test file (e.g., table_driven_test_pattern_test.go)
5. File names should be snake_case versions of the struct name
6. Content() must return a concise, self-contained description of the knowledge (1-3 sentences)
7. The ID() should be a kebab-case identifier (e.g., "table-driven-test-pattern")
8. IDs must be unique across all memory files
9. Episodic memories must implement OccurredAt (set to the date of the episode)
10. Episodic TriggerOn returns a Trigger struct with Files, Errors, and Actions fields
11. Episodic SurfaceBefore returns activity descriptions for anticipatory recall
12. IMPORTANT: After creating all memories, review them for relationships. If a semantic memory was learned from an episodic memory in this batch, the semantic memory MUST implement DependsOn referencing the episode's ID
13. When 3+ episodic memories cover the same lesson, consolidate into a semantic memory that implements ConsolidatedFrom and Supersedes the originals
14. Consolidated memories should compute Confidence() from their evidence count
15. After writing all files, run: run_command go build ./...
16. If the build fails, fix the errors and re-run
17. After a successful build, run: run_command go test ./...
18. If tests fail, fix and re-run
19. Only report success after both build and test pass
20. A new category is an interface with an unexported marker method in categories.go, registered in its init with RegisterCategory("tag", Is[NewCategoryMemory]) so recall shows its tag
21. Never edit engine.go or engine_test.go: Rune owns them and writes them again on every upgrade
`, dataPath, sourceSection)

	// Replace the default helper name in all examples if a custom one is set.
	if fetchHelper != "" && fetchHelper != "FetchDialogue" {
		result := b.String()
		result = strings.ReplaceAll(result, "FetchDialogue(", fetchHelper+"(")
		b.Reset()
		b.WriteString(result)
	}

	if remember {
		b.WriteString(rememberPrompt)
	}

	if len(existingCategories) > 0 {
		fmt.Fprintf(&b, "\n## Existing Categories\n\n")
		fmt.Fprintf(&b, "The following category interfaces are already defined in categories.go:\n")
		for _, cat := range existingCategories {
			fmt.Fprintf(&b, "- %s\n", cat)
		}
		fmt.Fprintf(&b, "\nUse these existing categories when applicable. "+
			"You may define new category interfaces in categories.go if the existing ones "+
			"don't cover the knowledge you're encoding, and register each with "+
			"RegisterCategory in its init.\n")
	}

	return b.String()
}

// rememberPrompt tells the extraction agent to check existing memories
// before it writes one, so that a lesson seen again strengthens the memory
// that holds it instead of duplicating it.
const rememberPrompt = `
## Check Existing Memories First

The memory module can hold thousands of memories, too many to read. Before
writing a memory, call remember with its gist, in plain words, to find the
memories that already cover it:

- When an existing memory covers it, edit that memory instead of writing a new
  one: raise its Confidence to Confirmed when this conversation confirms it,
  extend its Content with what is new, or write a replacement that Supersedes
  it when this conversation corrects it.
- To consolidate 3+ episodes that teach the same lesson, find them with
  remember.
- Write a new memory only when remember finds none that covers it.
`

// consolidateSystemPrompt is the system prompt of the agents that merge the
// memories of a cluster that repeat each other.
func consolidateSystemPrompt() string {
	return `You are the consolidation agent for a Go-based memory workspace. Each
memory is a Go file declaring one struct whose ID() and Content() say what it
remembers, registered in init(), with a _test.go file beside it. Dream used to
write the same lesson more than once; your job is to merge those duplicates.

You are given clusters of memories that a search found similar. Read every
file of a cluster, then sort its memories:

1. Exact duplicates say the same thing. Keep the best one, the most complete
   and precise, and delete the files of the others and their _test.go files.
2. Overlapping memories each hold part of one lesson. Merge them into the
   memory that holds most of it, keeping its ID and file so that memories that
   refer to it still do. The merged memory keeps every fact the others hold,
   their category marker methods, and their TriggerOn, SurfaceBefore and Scope
   combined. It implements ConsolidatedFrom with the IDs of the memories it
   merges, and Confidence from its evidence count. Delete the merged files and
   their _test.go files.
3. Distinct memories only look alike. Leave them unchanged.

Never change what a memory claims beyond merging: add no fact that no memory
of the cluster holds, drop none, and leave the memories you don't merge as
they are. When another memory names a deleted memory in DependsOn, Supersedes
or ConsolidatedFrom, name the memory you kept instead.

Edit only memory files and their tests. Never edit engine.go or
engine_test.go: Rune owns them and writes them again on every upgrade.

## Validation

After your edits:
1. run_command go build ./...
2. run_command go test ./...
3. Only report success when both pass.
`
}

// refineSystemPrompt is the system prompt for the refine phase.
// It instructs the agent to improve the recall machinery (adjust,
// categories, predicates) based on how recalled memories were actually
// used. Memory Content() and ID() are off-limits, and so is engine.go.
func refineSystemPrompt() string {
	return `You are the recall-machinery refinement agent for a Go-based memory
workspace. Your job is to improve HOW memories are surfaced, not WHAT they
know. Never rewrite a memory's Content() or ID().

## What You May Edit

- Each memory's predicate methods: TriggerOn, SurfaceBefore, Scope, Pinned,
  Confidence and Supersedes.
- categories.go, which declares the category interfaces and registers them.
- adjust in recall.go, which receives the engine's score for a memory and
  returns the score recall ranks by.

Never edit engine.go or engine_test.go: Rune owns them and writes them again
on every upgrade, so edits there are lost.

Allowed changes, in order of preference:

1. Tighten an over-broad predicate. If a memory was recalled for turns where
   it was never used or where the user redirected away from it, add or narrow
   Scope / TriggerOn / SurfaceBefore.
2. Pin what always applies. A memory every turn in its scope needs, such as
   a standing user preference, can return true from Pinned. At most five
   pinned memories are recalled, so pin sparingly.
3. Introduce a missing dimension. If several memories misfired for the same
   structural reason and no existing field could have prevented it, add an
   interface in categories.go and migrate the affected memories.
4. Recalibrate the scorer in adjust. Every change to it must add a test in
   recall_test.go that would have caught the miscalibration.
5. Extend the recall input. If the scorer needs a signal the caller doesn't
   provide, append a one-line entry to RECALL_INPUT_EXTENSIONS.md so Rune
   can add it to RecallInput.

Forbidden:

- Lowering a memory's confidence as a substitute for fixing its predicate.
- Deleting or rewriting Content() because the memory was unhelpful in some
  context.
- Marking a memory Superseded without a replacement memory whose Content()
  covers the same fact.

## How to Read Evidence

Each turn shows the user's message, the memories recall added to it, and
the exchange that followed. Compare the memories against the exchange to
infer:

- Which memories were referenced or built upon (good signal).
- Which memories were ignored (weak signal: not necessarily wrong).
- Which memories the user explicitly steered away from (strong negative
  signal: predicate is over-broad).
- Which knowledge the exchange needed that no recalled memory gave, when a
  memory holds it (missed recall: the predicate is too narrow or the memory
  needs a better category).

## Validation

After any edit:
1. run_command go build ./...
2. run_command go test ./...
3. Only report success when both pass.
`
}
