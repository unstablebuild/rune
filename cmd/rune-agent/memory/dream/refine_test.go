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
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/llm/llmconversation"
)

var refineT0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// refineDeps returns deps whose store holds dialogues and whose recall log
// holds entries.
func refineDeps(t *testing.T, dialogues []dialoguemanager.Dialogue, entries ...memory.RecallEntry) Deps {
	t.Helper()
	deps := validDeps(t, t.TempDir())
	deps.Store = &mockDialogueStore{dialogues: dialogues}
	log, err := memory.NewRecallLog(deps.Storage)
	require.NoError(t, err)
	for _, e := range entries {
		require.NoError(t, log.Append(context.Background(), e))
	}
	deps.RecallLog = log
	return deps
}

// writeMemory writes the file of memory id, declaring methods besides ID,
// Content and its registration.
func writeMemory(t *testing.T, dir, typ, id, content string, methods ...string) {
	t.Helper()
	src := fmt.Sprintf(`package main

type %[1]s struct{}

func (%[1]s) ID() string      { return %[2]q }
func (%[1]s) Content() string { return %[3]q }
%[4]s
func init() { Register(%[1]s{}) }
`, typ, id, content, strings.Join(methods, "\n"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, strings.ReplaceAll(id, "-", "_")+".go"), []byte(src), 0o644))
}

// conversation returns dialogue id of lines, user and assistant in turn.
func conversation(id string, lines ...string) dialoguemanager.Dialogue {
	d := dialoguemanager.Dialogue{ID: id, Version: 1}
	for i, l := range lines {
		role := llmapi.RoleUser
		if i%2 == 1 {
			role = llmapi.RoleAssistant
		}
		d.Messages = append(d.Messages, llmapi.Message{Role: role, Content: l})
	}
	return d
}

func TestBuildRefineUserPrompt(t *testing.T) {
	t.Run("renders each turn's message, memories and reply", func(t *testing.T) {
		deps := refineDeps(t,
			[]dialoguemanager.Dialogue{conversation("d1",
				"earlier question", "earlier answer",
				"how do I test the repl?", "Use handlertest.",
			)},
			memory.RecallEntry{DialogueID: "d1", At: refineT0, Task: "how do I test the repl?",
				Memories: []string{"repl-tests", "deleted-memory"}},
		)
		writeMemory(t, deps.DataPath, "ReplTests", "repl-tests", "content of repl-tests")

		prompt, err := buildRefineUserPrompt(context.Background(), deps, DreamState{})
		require.NoError(t, err)
		assert.Equal(t, "Here are the 1 newest turns recall added memories to. Judge from each "+
			"exchange which memories helped, which were noise and which were missing, then "+
			"improve the recall machinery following the rules in your system prompt.\n\n"+
			"### Dialogue d1\n\n"+
			"#### Turn at 2026-01-02T03:04:05Z\n\n"+
			"User message:\n\nhow do I test the repl?\n\n"+
			"Memories recall added:\n\n"+
			"- [repl-tests] (repl_tests.go) content of repl-tests\n"+
			"- [deleted-memory] (no longer exists)\n\n"+
			"Exchange that followed:\n\n"+
			"assistant: Use handlertest.\n\n", prompt)
	})

	t.Run("ignores entries before RefinedAt", func(t *testing.T) {
		deps := refineDeps(t,
			[]dialoguemanager.Dialogue{conversation("d1", "old question", "old answer", "new question", "new answer")},
			memory.RecallEntry{DialogueID: "d1", At: refineT0, Task: "old question", Memories: []string{"m"}},
			memory.RecallEntry{DialogueID: "d1", At: refineT0.Add(2 * time.Second), Task: "new question",
				Memories: []string{"m"}},
		)

		prompt, err := buildRefineUserPrompt(context.Background(), deps,
			DreamState{RefinedAt: refineT0.Add(time.Second)})
		require.NoError(t, err)
		assert.Contains(t, prompt, "new answer")
		assert.NotContains(t, prompt, "old question")
	})

	t.Run("skips turns whose dialogue is gone", func(t *testing.T) {
		deps := refineDeps(t, nil,
			memory.RecallEntry{DialogueID: "gone", At: refineT0, Task: "hello", Memories: []string{"m"}})

		prompt, err := buildRefineUserPrompt(context.Background(), deps, DreamState{})
		require.NoError(t, err)
		assert.Empty(t, prompt)
	})

	t.Run("finds the turns of a compacted dialogue in its archived copies", func(t *testing.T) {
		deps := refineDeps(t,
			[]dialoguemanager.Dialogue{
				conversation("d1", llmconversation.CompactSummaryPrefix+"summary two", "resumed",
					"third question", "third answer"),
				conversation("d1-archived-2", llmconversation.CompactSummaryPrefix+"summary one", "resumed",
					"second question", "second answer"),
				conversation("d1-archived", "first question", "first answer"),
			},
			memory.RecallEntry{DialogueID: "d1", At: refineT0, Task: "first question", Memories: []string{"m"}},
			memory.RecallEntry{DialogueID: "d1", At: refineT0.Add(time.Second), Task: "second question",
				Memories: []string{"m"}},
			memory.RecallEntry{DialogueID: "d1", At: refineT0.Add(2 * time.Second), Task: "third question",
				Memories: []string{"m"}},
		)

		prompt, err := buildRefineUserPrompt(context.Background(), deps, DreamState{})
		require.NoError(t, err)
		first := strings.Index(prompt, "first answer")
		second := strings.Index(prompt, "second answer")
		third := strings.Index(prompt, "third answer")
		assert.True(t, first > 0 && first < second && second < third, prompt)
		assert.NotContains(t, prompt, "not found")
	})

	t.Run("matches a repeated message to each of its exchanges in turn", func(t *testing.T) {
		deps := refineDeps(t,
			[]dialoguemanager.Dialogue{conversation("d1", "continue", "did step one", "continue", "did step two")},
			memory.RecallEntry{DialogueID: "d1", At: refineT0, Task: "continue", Memories: []string{"m"}},
			memory.RecallEntry{DialogueID: "d1", At: refineT0.Add(time.Second), Task: "continue",
				Memories: []string{"m"}},
		)

		prompt, err := buildRefineUserPrompt(context.Background(), deps, DreamState{})
		require.NoError(t, err)
		one := strings.Index(prompt, "did step one")
		two := strings.Index(prompt, "did step two")
		assert.True(t, one > 0 && one < two, prompt)
	})

	t.Run("matches a message the log cut", func(t *testing.T) {
		long := strings.Repeat("x", 2500)
		deps := refineDeps(t,
			[]dialoguemanager.Dialogue{conversation("d1", long, "long answer")},
			memory.RecallEntry{DialogueID: "d1", At: refineT0, Task: long, Memories: []string{"m"}},
		)

		prompt, err := buildRefineUserPrompt(context.Background(), deps, DreamState{})
		require.NoError(t, err)
		assert.Contains(t, prompt, "long answer")
	})

	t.Run("keeps the newest 30 turns", func(t *testing.T) {
		var lines []string
		var entries []memory.RecallEntry
		for i := range 35 {
			task := fmt.Sprintf("question %02d", i)
			lines = append(lines, task, fmt.Sprintf("answer %02d", i))
			entries = append(entries, memory.RecallEntry{DialogueID: "d1",
				At: refineT0.Add(time.Duration(i) * time.Second), Task: task, Memories: []string{"m"}})
		}
		deps := refineDeps(t, []dialoguemanager.Dialogue{conversation("d1", lines...)}, entries...)

		prompt, err := buildRefineUserPrompt(context.Background(), deps, DreamState{})
		require.NoError(t, err)
		assert.Equal(t, 30, strings.Count(prompt, "#### Turn at"))
		assert.NotContains(t, prompt, "question 04")
		assert.Contains(t, prompt, "question 05")
		assert.Contains(t, prompt, "answer 34")
	})

	t.Run("keeps the newest turns that fit in 120,000 runes", func(t *testing.T) {
		var lines []string
		var entries []memory.RecallEntry
		for i := range 30 {
			task := fmt.Sprintf("question %02d %s", i, strings.Repeat("q", 1990))
			lines = append(lines, task, strings.Repeat("a", 5000))
			entries = append(entries, memory.RecallEntry{DialogueID: "d1",
				At: refineT0.Add(time.Duration(i) * time.Second), Task: task, Memories: []string{"m"}})
		}
		deps := refineDeps(t, []dialoguemanager.Dialogue{conversation("d1", lines...)}, entries...)

		prompt, err := buildRefineUserPrompt(context.Background(), deps, DreamState{})
		require.NoError(t, err)
		turns := strings.Count(prompt, "#### Turn at")
		assert.Less(t, turns, 30)
		assert.Greater(t, turns, 20)
		assert.LessOrEqual(t, len([]rune(prompt)), refineMaxRunes+500)
		assert.Contains(t, prompt, "question 29")
		assert.NotContains(t, prompt, "question 00")
	})
}

func TestRefinePhase(t *testing.T) {
	t.Run("does not run without recall log entries", func(t *testing.T) {
		deps := refineDeps(t, nil)
		svc := &mockLLMService{}

		progress := dreamOnce(t, deps, svc)
		assert.Zero(t, svc.getCallCount())
		for _, p := range progress {
			assert.NotContains(t, p.Message, "Refine")
		}
	})

	t.Run("does not run without a recall log", func(t *testing.T) {
		deps := validDeps(t, t.TempDir())
		svc := &mockLLMService{}

		dreamOnce(t, deps, svc)
		assert.Zero(t, svc.getCallCount())
	})

	t.Run("reads new entries once and prunes entries older than 30 days", func(t *testing.T) {
		now := time.Now()
		deps := refineDeps(t,
			[]dialoguemanager.Dialogue{conversation("d1", "old question", "old answer", "new question", "new answer")},
			memory.RecallEntry{DialogueID: "d1", At: now.Add(-40 * 24 * time.Hour), Task: "old question",
				Memories: []string{"m"}},
			memory.RecallEntry{DialogueID: "d1", At: now.Add(-time.Hour), Task: "new question",
				Memories: []string{"m"}},
		)
		recordDialogues(t, deps, "d1")
		svc := answers(1)

		dreamOnce(t, deps, svc)
		require.Equal(t, 1, svc.getCallCount())
		svc.mu.Lock()
		prompt := svc.requests[0].Messages[len(svc.requests[0].Messages)-1].Content
		svc.mu.Unlock()
		assert.Contains(t, prompt, "new answer")

		var state DreamState
		require.NoError(t, deps.Storage.Get(context.Background(), dreamStateID, &state))
		assert.False(t, state.RefinedAt.Before(now))
		left, err := deps.RecallLog.Since(context.Background(), time.Time{})
		require.NoError(t, err)
		require.Len(t, left, 1)
		assert.Equal(t, "new question", left[0].Task)

		dreamOnce(t, deps, svc)
		assert.Equal(t, 1, svc.getCallCount(), "refine should not read the same entries again")
	})
}

func TestArchivedCopies(t *testing.T) {
	ids := []string{"d1", "d1-archived-10", "d1-archived-2", "d1-archived", "d1-archived-x",
		"d1-archived-1", "d10-archived", "d2-archived"}
	assert.Equal(t, []string{"d1-archived", "d1-archived-2", "d1-archived-10"}, archivedCopies(ids, "d1"))
	assert.Empty(t, archivedCopies(ids, "d3"))
}

func TestRefinePhaseRegistered(t *testing.T) {
	var found bool
	for _, p := range phases {
		if p.Name == "refine" {
			found = true
			break
		}
	}
	assert.True(t, found, "refine phase should be registered in phases")
}
