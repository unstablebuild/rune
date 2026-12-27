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
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/llm/llmconversation"
)

// indexHeading opens the conversation index of a compaction summary.
const indexHeading = "Conversation index, oldest first:"

// recoveryTip follows the conversation index in the summary of an agent
// that can talk with the agents it names.
const recoveryTip = "If this summary is missing a detail, use the index to identify the relevant " +
	"earlier agent, then ask it a specific question with the existing " + TalkToAgentToolName +
	" tool. It can wake the agent if it's inactive."

// maxRecapRunes bounds a recap. The index keeps every conversation of a
// compaction history, so its size is bounded per entry.
const maxRecapRunes = 200

// indexEntry is a conversation that a compaction archived.
type indexEntry struct {
	name  string // the ID of the archived dialogue
	recap string // what happened in it, on one line
}

// addIndexEntry returns entries with e last. An entry of the same name is
// replaced: its conversation was deleted, and e took over the name.
func addIndexEntry(entries []indexEntry, e indexEntry) []indexEntry {
	entries = slices.DeleteFunc(slices.Clone(entries), func(old indexEntry) bool { return old.name == e.name })
	return append(entries, e)
}

// formatIndex returns what goes before the text of a compaction summary:
// the conversation index and, with tip, how to ask the agents it names.
func formatIndex(entries []indexEntry, tip bool) string {
	var b strings.Builder
	b.WriteString(indexHeading + "\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "- `%s`: %s\n", e.name, e.recap)
	}
	if tip {
		b.WriteString("\n" + recoveryTip + "\n")
	}
	b.WriteString("\n")
	return b.String()
}

// cutIndex splits the content of a compaction summary message into the
// entries of its index and the content without what formatIndex wrote.
// summary is false, and rest is content, for any other message.
func cutIndex(content string) (entries []indexEntry, rest string, summary bool) {
	prefix := CompactSummaryPrefix
	body, ok := strings.CutPrefix(content, prefix)
	if !ok {
		prefix = CompactResumePrefix
		if body, ok = strings.CutPrefix(content, prefix); !ok {
			return nil, content, false
		}
	}
	body, ok = strings.CutPrefix(body, indexHeading+"\n")
	if !ok {
		return nil, content, true
	}
	for {
		line, after, _ := strings.Cut(body, "\n")
		e, ok := parseIndexEntry(line)
		if !ok {
			break
		}
		entries = append(entries, e)
		body = after
	}
	body = strings.TrimPrefix(strings.TrimLeft(body, "\n"), recoveryTip)
	return entries, prefix + strings.TrimLeft(body, "\n"), true
}

func parseIndexEntry(line string) (indexEntry, bool) {
	line, ok := strings.CutPrefix(line, "- `")
	if !ok {
		return indexEntry{}, false
	}
	name, recap, ok := strings.Cut(line, "`: ")
	return indexEntry{name: name, recap: recap}, ok
}

// messagesIndex returns the index of the compaction summary messages start
// from, and whether they start from one.
func messagesIndex(messages []llmapi.Message) (entries []indexEntry, summary bool) {
	for _, m := range messages {
		if m.Role != llmapi.RoleUser {
			continue
		}
		if entries, _, ok := cutIndex(m.Content); ok {
			return entries, true
		}
	}
	return nil, false
}

// earlierConversations returns the conversations that were compacted, one
// into the next, into the one d holds, which is to be archived as its
// next-th archive. The summary d starts from names them. One written
// before summaries had an index does not, so the archives it came from are
// read back until one has an index or starts from no summary.
func earlierConversations(
	ctx context.Context, store dialoguemanager.Store, d dialoguemanager.Dialogue, next int,
) ([]indexEntry, error) {
	var unindexed []indexEntry
	messages := d.Messages
	for {
		entries, summary := messagesIndex(messages)
		if len(entries) > 0 || !summary || next <= 1 {
			for _, e := range slices.Backward(unindexed) {
				entries = addIndexEntry(entries, e)
			}
			return entries, nil
		}
		next--
		name := archiveID(d.ID, next)
		archived, err := store.Get(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("get %s: %w", name, err)
		}
		unindexed = append(unindexed, indexEntry{name: name, recap: fallbackRecap(archived.Messages)})
		messages = archived.Messages
	}
}

// cutRecap splits the recap SummarizePrompt asks for from raw, the model's
// output. It is empty when the model wrote none.
func cutRecap(raw string) (rest, recap string) {
	rest = reAnalysis.ReplaceAllString(raw, "")
	if m := reRecap.FindStringSubmatch(rest); m != nil {
		recap = clipRecap(m[1])
	}
	return reRecap.ReplaceAllString(rest, ""), recap
}

// fallbackRecap is the recap of a conversation whose summary came without
// one.
func fallbackRecap(messages []llmapi.Message) string {
	if title := llmconversation.Title(llmconversation.FromLLM(messages)); title != "" {
		return clipRecap("The user asked: " + title)
	}
	return "Continued earlier work; no recap was written."
}

// clipRecap returns s on one line of at most maxRecapRunes.
func clipRecap(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxRecapRunes {
		return strings.TrimRight(string(r[:maxRecapRunes-1]), " ") + "…"
	}
	return s
}
