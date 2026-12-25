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
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/llm/llmconversation"
	"unstable.build/rune/internal/llm/llmmemory"
)

const (
	// refineMaxTurns and refineMaxRunes bound the evidence one refine run
	// reads: the newest turns are kept.
	refineMaxTurns = 30
	refineMaxRunes = 120000
	// refineReplyRunes is the most of the exchange after a turn's user
	// message that refine reads.
	refineReplyRunes = 3000
	// recallLogRetention is how long the recall log keeps an entry.
	recallLogRetention = 30 * 24 * time.Hour
)

// refinePhase improves the recall machinery from the turns recall has added
// memories to since it last ran. It runs when the recall log has such turns,
// and afterwards prunes the log of entries older than recallLogRetention.
func refinePhase() Phase {
	p := NewAgentPhase("refine", "Refine recall machinery", refineSystemPrompt(), buildRefineUserPrompt)
	run := p.Run
	p.Ready = refineReady
	p.Run = func(ctx context.Context, ch chan<- Progress, deps Deps,
		state *DreamState, stateStore *dreamStateStore) error {
		start := time.Now()
		if err := run(ctx, ch, deps, state, stateStore); err != nil {
			return err
		}
		state.RefinedAt = start
		if err := stateStore.save(ctx, *state); err != nil {
			return err
		}
		return deps.RecallLog.Prune(ctx, start.Add(-recallLogRetention))
	}
	return p
}

// refineReady reports whether recall has added memories to a turn since
// refine last ran.
func refineReady(ctx context.Context, deps Deps, state DreamState) (bool, error) {
	if deps.RecallLog == nil {
		return false, nil
	}
	entries, err := deps.RecallLog.Since(ctx, state.RefinedAt)
	if err != nil {
		return false, err
	}
	return len(entries) > 0, nil
}

// buildRefineUserPrompt shows the refine agent the newest turns recall added
// memories to since state.RefinedAt, grouped by dialogue: each turn's user
// message, the memories, and the exchange that followed. Turns of dialogues
// the store no longer holds are left out. Returns "" when no turn is left,
// so that the phase does not run its agent.
func buildRefineUserPrompt(ctx context.Context, deps Deps, state DreamState) (string, error) {
	entries, err := deps.RecallLog.Since(ctx, state.RefinedAt)
	if err != nil {
		return "", err
	}
	ids, err := dialogueIDs(ctx, deps.Store)
	if err != nil {
		return "", err
	}
	byDialogue := map[string][]int{}
	for i, e := range entries {
		byDialogue[e.DialogueID] = append(byDialogue[e.DialogueID], i)
	}

	memories := memoryLookup{fsys: agentools.DirFS(deps.FS, deps.DataPath), found: map[string]string{}}
	replies := map[int]string{}
	found := map[string]bool{}
	var groups []*refineDialogue
	group := map[string]*refineDialogue{}
	size, turns := 0, 0
	for i := len(entries) - 1; i >= 0 && turns < refineMaxTurns; i-- {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		e := entries[i]
		ok, loaded := found[e.DialogueID]
		if !loaded {
			exs, exists, err := conversationExchanges(ctx, deps.Store, ids, e.DialogueID)
			if err != nil {
				return "", err
			}
			ok = exists
			found[e.DialogueID] = ok
			matchReplies(exs, entries, byDialogue[e.DialogueID], replies)
		}
		if !ok {
			continue
		}
		turn := renderTurn(e, replies[i], &memories)
		n := utf8.RuneCountInString(turn)
		if size+n > refineMaxRunes {
			break
		}
		size += n
		turns++
		g := group[e.DialogueID]
		if g == nil {
			g = &refineDialogue{id: e.DialogueID}
			group[e.DialogueID] = g
			groups = append(groups, g)
		}
		g.turns = append(g.turns, turn)
	}
	if turns == 0 {
		return "", nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Here are the %d newest turns recall added memories to. Judge from each "+
		"exchange which memories helped, which were noise and which were missing, then "+
		"improve the recall machinery following the rules in your system prompt.\n\n", turns)
	for _, g := range groups {
		fmt.Fprintf(&b, "### Dialogue %s\n\n", g.id)
		for _, turn := range slices.Backward(g.turns) {
			b.WriteString(turn)
		}
	}
	return b.String(), nil
}

// refineDialogue holds the turns of one dialogue refine reads, newest first.
type refineDialogue struct {
	id    string
	turns []string
}

// renderTurn writes e's user message, its memories and reply, the exchange
// that followed; reply is empty when it was not found.
func renderTurn(e memory.RecallEntry, reply string, memories *memoryLookup) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#### Turn at %s\n\nUser message:\n\n%s\n\nMemories recall added:\n\n",
		e.At.UTC().Format(time.RFC3339), e.Task)
	for _, id := range e.Memories {
		fmt.Fprintf(&b, "- %s\n", memories.describe(id))
	}
	b.WriteString("\nExchange that followed:\n\n")
	if reply == "" {
		b.WriteString("(not found in the conversation)\n\n")
	} else {
		b.WriteString(reply)
		b.WriteString("\n\n")
	}
	return b.String()
}

// memoryLookup describes the memories of the memory module in fsys, each
// read once.
type memoryLookup struct {
	fsys  fs.FS
	found map[string]string
}

func (l *memoryLookup) describe(id string) string {
	if s, ok := l.found[id]; ok {
		return s
	}
	s := fmt.Sprintf("[%s] (no longer exists)", id)
	if file, m, err := llmmemory.Find(l.fsys, id); err == nil {
		s = fmt.Sprintf("[%s] (%s) %s", id, file, m.Content)
	}
	l.found[id] = s
	return s
}

// conversationExchange is an exchange of one stored copy of a conversation.
type conversationExchange struct {
	msgs []llmconversation.Message
	ex   llmconversation.Exchange
}

// dialogueIDs returns the ID of every dialogue store holds.
func dialogueIDs(ctx context.Context, store dialoguemanager.Store) ([]string, error) {
	it, err := store.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list dialogues: %w", err)
	}
	headers, err := iterator.ToSlice(ctx, it)
	_ = it.Close()
	if err != nil {
		return nil, fmt.Errorf("list dialogues: %w", err)
	}
	ids := make([]string, len(headers))
	for i, h := range headers {
		ids[i] = h.ID
	}
	return ids, nil
}

// conversationExchanges returns the exchanges of dialogue id in the order
// they happened: those of its archived copies, oldest first, then its own.
// Exchanges restating earlier history are left out. found is false when
// the store holds no copy.
func conversationExchanges(
	ctx context.Context, store dialoguemanager.Store, ids []string, id string,
) (out []conversationExchange, found bool, err error) {
	for _, copyID := range append(archivedCopies(ids, id), id) {
		d, err := store.Get(ctx, copyID)
		if errors.Is(err, storageapi.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, false, fmt.Errorf("get dialogue %s: %w", copyID, err)
		}
		found = true
		msgs := llmconversation.FromLLM(d.Messages)
		for _, ex := range llmconversation.Exchanges(msgs) {
			if !llmconversation.Context(msgs, ex) {
				out = append(out, conversationExchange{msgs: msgs, ex: ex})
			}
		}
	}
	return out, found, nil
}

// archivedCopies returns the IDs among ids of the copies compaction archived
// dialogue id to, in the order they were made: "<id>-archived", then
// "<id>-archived-2" and up.
func archivedCopies(ids []string, id string) []string {
	base := agent.ArchivedID(id)
	type numbered struct {
		id string
		n  int
	}
	var copies []numbered
	for _, other := range ids {
		rest, ok := strings.CutPrefix(other, base)
		if !ok || other == id {
			continue
		}
		n := 1
		if rest != "" {
			digits, ok := strings.CutPrefix(rest, "-")
			var err error
			if n, err = strconv.Atoi(digits); !ok || err != nil || n < 2 {
				continue
			}
		}
		copies = append(copies, numbered{other, n})
	}
	slices.SortFunc(copies, func(a, b numbered) int { return a.n - b.n })
	out := make([]string, len(copies))
	for i, c := range copies {
		out[i] = c.id
	}
	return out
}

// matchReplies sets replies[i], for each entry i of one dialogue, oldest
// first, to the rest of the first exchange after the previous entry's that
// starts with the entry's user message. The log cuts long messages, so the
// message only has to start with it.
func matchReplies(exs []conversationExchange, entries []memory.RecallEntry, idxs []int, replies map[int]string) {
	next := 0
	for _, i := range idxs {
		task := strings.TrimSpace(entries[i].Task)
		if task == "" {
			continue
		}
		for j := next; j < len(exs); j++ {
			ce := exs[j]
			if !strings.HasPrefix(strings.TrimSpace(ce.msgs[ce.ex.First-1].Text), task) {
				continue
			}
			reply := strings.TrimRight(llmconversation.Render(ce.msgs, ce.ex.First+1, ce.ex.Last), "\n")
			if reply == "" {
				reply = "(no reply)"
			}
			replies[i] = llmconversation.Cut(reply, refineReplyRunes)
			next = j + 1
			break
		}
	}
}
