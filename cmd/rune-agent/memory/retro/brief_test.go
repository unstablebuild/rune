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

package retro

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/llm/llmconversation"
)

type osFS struct{}

func (osFS) URI(path string) (workspaceapi.URI, error) { return workspaceapi.CurrentUserHostURI(path) }
func (osFS) OpenFile(path string, flag int, mode os.FileMode) (workspaceapi.File, error) {
	return os.OpenFile(path, flag, mode)
}
func (osFS) Remove(path string) error                     { return os.Remove(path) }
func (osFS) Stat(path string) (os.FileInfo, error)        { return os.Stat(path) }
func (osFS) ReadDir(name string) ([]os.DirEntry, error)   { return os.ReadDir(name) }
func (osFS) MkdirAll(path string, perm os.FileMode) error { return os.MkdirAll(path, perm) }

// scriptedExec runs no process: a command line it has outputs for writes
// the next one to stdout, and one it has an error for fails with it.
type scriptedExec struct {
	mu    sync.Mutex
	out   map[string][]string
	fail  map[string]error
	calls []string
}

func (e *scriptedExec) Start(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	line := strings.Join(append([]string{cmd.Path}, cmd.Args...), " ")
	e.mu.Lock()
	e.calls = append(e.calls, line)
	if outs := e.out[line]; len(outs) > 0 {
		_, _ = cmd.Stdout.Write([]byte(outs[0]))
		if len(outs) > 1 {
			e.out[line] = outs[1:]
		}
	}
	err := e.fail[line]
	e.mu.Unlock()
	go debug.CapturePanicReport(func() { cmd.Watcher.WatchProcess() <- err })
	return 0, nil
}

func (*scriptedExec) Signal(workspaceapi.Pid, syscall.Signal) error { return nil }
func (*scriptedExec) Close() error                                  { return nil }
func (*scriptedExec) LookPath(_ context.Context, name, _ string) (string, error) {
	return name, nil
}

func (e *scriptedExec) ran(prefix string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, c := range e.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// listStore is a dialoguemanager.Store of fixed dialogues.
type listStore struct {
	dialogues []dialoguemanager.Dialogue
}

func (s *listStore) Health(context.Context) error                           { return nil }
func (s *listStore) Create(context.Context, dialoguemanager.Dialogue) error { return nil }
func (s *listStore) Get(_ context.Context, id string) (dialoguemanager.Dialogue, error) {
	for _, d := range s.dialogues {
		if d.ID == id {
			return d, nil
		}
	}
	return dialoguemanager.Dialogue{}, storageapi.ErrNotFound
}
func (s *listStore) Delete(context.Context, string) error { return nil }
func (s *listStore) AppendMessages(
	context.Context, dialoguemanager.Dialogue, []llmapi.Message, llmapi.DialogueUsage,
) error {
	return nil
}
func (s *listStore) ArchiveAndReplace(context.Context, dialoguemanager.ArchiveAndReplaceParams) error {
	return nil
}
func (s *listStore) List(context.Context) (iterator.Iterator[dialoguemanager.DialogueHeader], error) {
	headers := make([]dialoguemanager.DialogueHeader, len(s.dialogues))
	for i, d := range s.dialogues {
		headers[i] = d.Header()
	}
	return iterator.FromSlice(headers), nil
}
func (s *listStore) SetTurnState(context.Context, string, dialoguemanager.TurnState) error {
	return nil
}
func (s *listStore) SetOverrides(context.Context, string, dialoguemanager.Overrides) error {
	return nil
}

var briefNow = time.Date(2026, 5, 8, 12, 0, 0, 0, time.UTC)

func memorySource(typ, id, content string, methods ...string) string {
	return fmt.Sprintf(`package main

type %[1]s struct{}

func (%[1]s) ID() string      { return %[2]q }
func (%[1]s) Content() string { return %[3]q }
%[4]s
func init() { Register(%[1]s{}) }
`, typ, id, content, strings.Join(methods, "\n"))
}

func writeMemory(t *testing.T, dir, typ, id, content string, methods ...string) {
	t.Helper()
	name := strings.ReplaceAll(id, "-", "_") + ".go"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(memorySource(typ, id, content, methods...)), 0o644))
}

func chat(id string, updated time.Time, first string) dialoguemanager.Dialogue {
	return dialoguemanager.Dialogue{ID: id, UpdatedAt: updated, Messages: []llmapi.Message{
		{Role: llmapi.RoleUser, Content: first},
		{Role: llmapi.RoleAssistant, Content: "ok"},
	}}
}

func recallLog(t *testing.T, entries ...memory.RecallEntry) *memory.RecallLog {
	t.Helper()
	log, err := memory.NewRecallLog(storagestub.NewInMemoryService())
	require.NoError(t, err)
	for _, e := range entries {
		require.NoError(t, log.Append(context.Background(), e))
	}
	return log
}

func TestBrief(t *testing.T) {
	ctx := context.Background()
	weekAgo := briefNow.Add(-firstPeriod).Format(time.RFC3339)

	t.Run("covers the conversations, memory changes, recall and pins of the first week", func(t *testing.T) {
		dir := t.TempDir()
		writeMemory(t, dir, "BugA", "bug-a", "close iterators", "func (BugA) bugFix() {}")
		writeMemory(t, dir, "BugB", "bug-b", "lock the map", "func (BugB) bugFix() {}",
			"func (BugB) Confidence() Confidence { return Certain }")
		writeMemory(t, dir, "IdiomA", "idiom-a", "use table tests", "func (IdiomA) goIdiom() {}")
		writeMemory(t, dir, "CommitStyle", "commit-style", "subjects start with a verb",
			"func (CommitStyle) userPreference() {}", "func (CommitStyle) Pinned() bool { return true }")
		exec := &scriptedExec{out: map[string][]string{
			"git rev-list -1 --before=" + weekAgo + " HEAD": {"base1\n"},
			"git diff --name-status --no-renames base1 HEAD": {
				"A\tbug_a.go\nM\tbug_b.go\nA\tidiom_a.go\nD\told_tip.go\nM\tengine.go\nA\tbug_a_test.go\n"},
			"git show base1:old_tip.go": {memorySource("OldTip", "old-tip", "an old tip", "func (OldTip) goIdiom() {}")},
		}}
		store := &listStore{dialogues: []dialoguemanager.Dialogue{
			chat("week-old", briefNow.Add(-8*24*time.Hour), "too old"),
			chat("yesterday", briefNow.Add(-24*time.Hour), "write the docs"),
			chat("today", briefNow.Add(-time.Hour), "fix the flaky test\nit fails on CI"),
			chat("today-archived", briefNow.Add(-2*time.Hour), "fix the flaky test"),
			{ID: "sub", SubAgent: true, UpdatedAt: briefNow.Add(-time.Hour)},
			{ID: "secret", Private: true, UpdatedAt: briefNow.Add(-time.Hour)},
		}}
		log := recallLog(t,
			memory.RecallEntry{DialogueID: "old", At: briefNow.Add(-10 * 24 * time.Hour), Memories: []string{"idiom-a"}},
			memory.RecallEntry{DialogueID: "today", At: briefNow.Add(-time.Hour), Memories: []string{"bug-a", "commit-style"}},
			memory.RecallEntry{DialogueID: "today", At: briefNow.Add(-time.Minute), Memories: []string{"bug-a", "gone"}},
		)

		brief, err := Brief(ctx, BriefDeps{
			FS: osFS{}, Exec: exec, Store: store, Log: log, DataPath: dir,
			Now: func() time.Time { return briefNow },
		}, State{})
		require.NoError(t, err)
		assert.Equal(t, `# Retrospective, 2026-05-01 to 2026-05-08

## Conversations

2 conversations since 2026-05-01, the latest:

- fix the flaky test (today)
- write the docs (yesterday)

## Memories

2 added, 1 changed and 1 removed. Added or changed: 2 bug-fix, 1 go-idiom.

### Removed

old-tip

## Most recalled

- [bug-a] 2 times: close iterators
- [commit-style] once: subjects start with a verb
- [gone] once: (no longer exists)

## Pinned

- [commit-style] subjects start with a verb
`, brief)
	})

	t.Run("a later retrospective covers what followed the last", func(t *testing.T) {
		dir := t.TempDir()
		writeMemory(t, dir, "BugA", "bug-a", "close iterators", "func (BugA) bugFix() {}")
		exec := &scriptedExec{out: map[string][]string{
			"git diff --name-status --no-renames last1 HEAD": {"M\tbug_a.go\n"},
		}}
		store := &listStore{dialogues: []dialoguemanager.Dialogue{
			chat("yesterday", briefNow.Add(-24*time.Hour), "write the docs"),
			chat("today", briefNow.Add(-time.Hour), "fix the flaky test"),
		}}

		brief, err := Brief(ctx, BriefDeps{
			FS: osFS{}, Exec: exec, Store: store, DataPath: dir,
			Now: func() time.Time { return briefNow },
		}, State{LastAt: briefNow.Add(-2 * time.Hour), LastCommit: "last1"})
		require.NoError(t, err)
		assert.Contains(t, brief, "# Retrospective, 2026-05-08 to 2026-05-08")
		assert.Contains(t, brief, "1 conversations since 2026-05-08, the latest:\n\n- fix the flaky test (today)\n\n")
		assert.Contains(t, brief, "0 added, 1 changed and 0 removed.")
		assert.Empty(t, exec.ran("git rev-list"))
	})

	t.Run("the first retrospective goes back to the oldest conversation it learned from", func(t *testing.T) {
		learnedFrom := func(typ, id string) string {
			return fmt.Sprintf("func (%s) FetchConversation(ctx context.Context) (Conversation, error) {\n"+
				"\treturn FetchDialogue(ctx, %q)\n}", typ, id)
		}
		day := func(month time.Month, d int) time.Time { return time.Date(2026, month, d, 9, 0, 0, 0, time.UTC) }
		store := &listStore{dialogues: []dialoguemanager.Dialogue{
			chat("january", day(time.January, 5), "nothing learned"),
			chat("february-archived", day(time.February, 3), "an archived copy"),
			chat("march", day(time.March, 9), "fix the iterator"),
			chat("april", day(time.April, 2), "write the docs"),
			chat("today", briefNow.Add(-time.Hour), "fix the flaky test"),
		}}
		tests := []struct {
			name  string
			last  State
			from  map[string]string // the conversation each new memory came from
			since string
			count int
		}{
			{
				name: "months of conversations", from: map[string]string{"bug-a": "april", "bug-b": "march", "bug-c": "gone"},
				since: "2026-03-09", count: 3,
			},
			{
				name: "an archived copy", from: map[string]string{"bug-a": "february-archived"},
				since: "2026-02-03", count: 3,
			},
			{name: "conversations of the last days", from: map[string]string{"bug-a": "today"}, since: "2026-05-01", count: 1},
			{
				name: "a later retrospective", last: State{LastAt: day(time.April, 1), LastCommit: "last1"},
				from: map[string]string{"bug-a": "march"}, since: "2026-04-01", count: 2,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				dir := t.TempDir()
				var status strings.Builder
				for id, conversation := range tt.from {
					typ := "Bug" + strings.ToUpper(id[len(id)-1:])
					writeMemory(t, dir, typ, id, "content", learnedFrom(typ, conversation))
					fmt.Fprintf(&status, "A\t%s.go\n", strings.ReplaceAll(id, "-", "_"))
				}
				exec := &scriptedExec{out: map[string][]string{
					"git rev-list -1 --before=" + weekAgo + " HEAD":  {"base1\n"},
					"git diff --name-status --no-renames base1 HEAD": {status.String()},
					"git diff --name-status --no-renames last1 HEAD": {status.String()},
				}}

				brief, err := Brief(ctx, BriefDeps{
					FS: osFS{}, Exec: exec, Store: store, DataPath: dir,
					Now: func() time.Time { return briefNow },
				}, tt.last)
				require.NoError(t, err)
				assert.Contains(t, brief, "# Retrospective, "+tt.since+" to 2026-05-08\n")
				assert.Contains(t, brief, fmt.Sprintf("%d conversations since %s", tt.count, tt.since))
			})
		}
	})

	t.Run("says when recall was only logged for part of the period", func(t *testing.T) {
		log := recallLog(t, memory.RecallEntry{DialogueID: "d", At: briefNow.Add(-24 * time.Hour), Memories: []string{"gone"}})

		brief, err := Brief(ctx, BriefDeps{
			FS: osFS{}, Exec: &scriptedExec{}, Store: &listStore{}, Log: log, DataPath: t.TempDir(),
			Now: func() time.Time { return briefNow },
		}, State{LastAt: briefNow.Add(-60 * 24 * time.Hour), LastCommit: "last1"})
		require.NoError(t, err)
		assert.Contains(t, brief, "## Most recalled\n\nLogged since 2026-05-07.\n\n- [gone] once: (no longer exists)\n")
	})

	t.Run("titles compacted conversations by what the user first asked", func(t *testing.T) {
		const summary = llmconversation.CompactSummaryPrefix + "what happened"
		fork := chat("fork", briefNow.Add(-3*time.Hour), summary)
		fork.ForkOf = "compacted"
		orphan := chat("orphan", briefNow.Add(-4*time.Hour), summary)
		orphan.Messages = append(orphan.Messages, llmapi.Message{Role: llmapi.RoleUser, Content: "add a test"})
		store := &listStore{dialogues: []dialoguemanager.Dialogue{
			chat("compacted", briefNow.Add(-time.Hour), summary),
			chat("compacted-archived", briefNow.Add(-5*time.Hour), "fix the iterator leak"),
			chat("compacted-archived-2", briefNow.Add(-2*time.Hour), summary),
			chat("planned", briefNow.Add(-2*time.Hour), llmconversation.PlanApprovedPrefix+"/plan.md"),
			chat("planned-archived", briefNow.Add(-6*time.Hour), "write the docs"),
			fork,
			chat("compacted-fork-2", briefNow.Add(-3*time.Hour-time.Minute), summary),
			orphan,
			chat("bare", briefNow.Add(-5*time.Hour), summary),
		}}

		brief, err := Brief(ctx, BriefDeps{
			FS: osFS{}, Exec: &scriptedExec{}, Store: store, DataPath: t.TempDir(),
			Now: func() time.Time { return briefNow },
		}, State{LastAt: briefNow.Add(-24 * time.Hour), LastCommit: "last1"})
		require.NoError(t, err)
		assert.Contains(t, brief, `, the latest:

- fix the iterator leak (compacted)
- write the docs (planned)
- fix the iterator leak (fork)
- fix the iterator leak (compacted-fork-2)
- add a test (orphan)
- bare (bare)

`)
	})

	t.Run("lists the preferences only the user can confirm, those that matter most first", func(t *testing.T) {
		dir := t.TempDir()
		from := func(typ, id string) string {
			return fmt.Sprintf("func (%s) FetchConversation() (Conversation, error) { return FetchDialogue(ctx, %q) }", typ, id)
		}
		writeMemory(t, dir, "Alpha", "alpha", "oldest", "func (Alpha) userPreference() {}", from("Alpha", "old"))
		writeMemory(t, dir, "Beta", "beta", "newest", "func (Beta) userPreference() {}", from("Beta", "new"))
		writeMemory(t, dir, "Gamma", "gamma", "recalled",
			"func (Gamma) goIdiom() {}", "func (Gamma) userPreference() {}", from("Gamma", "old"))
		writeMemory(t, dir, "Delta", "delta", "unknown source", "func (Delta) userPreference() {}")
		writeMemory(t, dir, "Known", "known", "confirmed by the user", "func (Known) userPreference() {}",
			"func (Known) Confidence() Confidence { return Certain }")
		writeMemory(t, dir, "Always", "always", "always included", "func (Always) userPreference() {}",
			"func (Always) Pinned() bool { return true }")
		writeMemory(t, dir, "Former", "former", "no longer true", "func (Former) userPreference() {}")
		writeMemory(t, dir, "Bug", "bug", "not a preference", "func (Bug) bugFix() {}",
			`func (Bug) Supersedes() []string { return []string{"former"} }`)
		exec := &scriptedExec{out: map[string][]string{
			"git diff --name-status --no-renames last1 HEAD": {"A\talpha.go\nA\talways.go\nA\tbeta.go\nA\tbug.go\n" +
				"M\tdelta.go\nM\tformer.go\nM\tgamma.go\nA\tknown.go\n"},
		}}
		log := recallLog(t,
			memory.RecallEntry{DialogueID: "new", At: briefNow.Add(-time.Hour), Memories: []string{"gamma", "former"}})

		brief, err := Brief(ctx, BriefDeps{
			FS: osFS{}, Exec: exec, Log: log, DataPath: dir,
			Store: &listStore{dialogues: []dialoguemanager.Dialogue{
				chat("old", briefNow.Add(-20*time.Hour), "a"), chat("new", briefNow.Add(-time.Hour), "b"),
			}},
			Now: func() time.Time { return briefNow },
		}, State{LastAt: briefNow.Add(-24 * time.Hour), LastCommit: "last1"})
		require.NoError(t, err)
		assert.Contains(t, brief, `## Unconfirmed preferences

- [gamma] recalled
- [beta] newest
- [alpha] oldest
- [delta] unknown source

## Most recalled

Logged since 2026-05-08.

- [gamma] once: recalled

`)
	})

	t.Run("shortens memories to one line", func(t *testing.T) {
		dir := t.TempDir()
		long := "Close iterators.\n\n" + strings.Repeat("word ", 200)
		writeMemory(t, dir, "Long", "long", long, "func (Long) bugFix() {}", "func (Long) Pinned() bool { return true }")
		writeMemory(t, dir, "Wish", "wish", long, "func (Wish) userPreference() {}")
		exec := &scriptedExec{out: map[string][]string{
			"git diff --name-status --no-renames last1 HEAD": {"A\tlong.go\nA\twish.go\n"},
		}}
		log := recallLog(t, memory.RecallEntry{DialogueID: "d", At: briefNow.Add(-time.Hour), Memories: []string{"long"}})

		brief, err := Brief(ctx, BriefDeps{
			FS: osFS{}, Exec: exec, Store: &listStore{}, Log: log, DataPath: dir,
			Now: func() time.Time { return briefNow },
		}, State{LastAt: briefNow.Add(-24 * time.Hour), LastCommit: "last1"})
		require.NoError(t, err)
		short := "Close iterators. " + strings.TrimSpace(strings.Repeat("word ", 28)) + "…\n"
		assert.Contains(t, brief, "- [wish] "+short)
		assert.Contains(t, brief, "- [long] once: "+short)
		assert.Contains(t, brief, "## Pinned\n\n- [long] "+short)
	})

	t.Run("caps the lists", func(t *testing.T) {
		dir := t.TempDir()
		var status strings.Builder
		var dialogues []dialoguemanager.Dialogue
		for i := range 17 {
			id := fmt.Sprintf("wish-%02d", i)
			writeMemory(t, dir, fmt.Sprintf("Wish%02d", i), id, "wish "+id, fmt.Sprintf("func (Wish%02d) userPreference() {}", i))
			fmt.Fprintf(&status, "A\twish_%02d.go\n", i)
			dialogues = append(dialogues, chat(fmt.Sprintf("chat-%02d", i), briefNow.Add(-time.Duration(i)*time.Hour), "question"))
		}
		exec := &scriptedExec{out: map[string][]string{
			"git diff --name-status --no-renames last1 HEAD": {status.String()},
		}}

		brief, err := Brief(ctx, BriefDeps{
			FS: osFS{}, Exec: exec, Store: &listStore{dialogues: dialogues}, DataPath: dir,
			Now: func() time.Time { return briefNow },
		}, State{LastAt: briefNow.Add(-24 * time.Hour), LastCommit: "last1"})
		require.NoError(t, err)
		assert.Equal(t, 10, strings.Count(brief, "- question (chat-"))
		assert.Contains(t, brief, "Added or changed: 17 user-preference.")
		assert.Contains(t, brief, "- [wish-04] wish wish-04\n")
		assert.NotContains(t, brief, "wish-05")
	})

	t.Run("a module without history leaves out what changed", func(t *testing.T) {
		exec := &scriptedExec{fail: map[string]error{
			"git rev-list -1 --before=" + weekAgo + " HEAD": errors.New("exit status 128"),
		}}

		brief, err := Brief(ctx, BriefDeps{
			FS: osFS{}, Exec: exec, Store: &listStore{}, DataPath: t.TempDir(),
			Now: func() time.Time { return briefNow },
		}, State{})
		require.NoError(t, err)
		assert.Equal(t, `# Retrospective, 2026-05-01 to 2026-05-08

## Conversations

0 conversations since 2026-05-01.

## Memories

The memory module has no history to tell what changed.
`, brief)
	})
}

func TestCopyOf(t *testing.T) {
	for id, want := range map[string]string{
		"d1-archived": "d1", "d1-archived-2": "d1", "d1-fork-archived": "d1-fork",
		"d1": "", "d1-archived-x": "", "d1-archived-": "", "archived-notes": "",
	} {
		got, ok := copyOf(id, "-archived")
		assert.Equal(t, want, got, id)
		assert.Equal(t, want != "", ok, id)
	}
}
