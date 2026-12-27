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
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/llm/llmconversation"
	"unstable.build/rune/internal/llm/llmmemory"
)

// BriefPrefix starts every brief.
const BriefPrefix = "# Retrospective, "

const (
	// firstPeriod is how far back the first retrospective looks for changed
	// memories.
	firstPeriod = 7 * 24 * time.Hour
	// maxTitles, maxPreferences, maxRemoved and maxRecalled bound the
	// lists of the brief, and maxContent the runes of each memory in them.
	maxContent     = 160
	maxTitles      = 10
	maxPreferences = 5
	maxRemoved     = 15
	maxRecalled    = 10
	uncategorized  = "uncategorized"
	userPreference = "user-preference"
	certain        = "certain"
	dateLayout     = "2006-01-02"
)

// BriefDeps is what Brief reads.
type BriefDeps struct {
	FS    workspaceapi.FileSystem
	Exec  workspaceapi.Executor
	Store dialoguemanager.Store
	// Log, when set, adds the memories recall added most often.
	Log      *memory.RecallLog
	DataPath string
	// Now defaults to time.Now.
	Now func() time.Time
}

// memoryFile is a memory and the file declaring it.
type memoryFile struct {
	file string
	llmmemory.Memory
}

// Brief writes the first message of a retrospective, in markdown: what Rune
// Agent did and learned since last. The first one covers the memories of the
// last seven days and goes back to the oldest conversation they came from,
// which can be months old when no dream had read it before. It covers the
// non-private conversations of the period, how many memories were added, changed and
// removed, and the few worth the user's time: preferences the user never
// confirmed, the memories recall added most often, and the pinned ones.
// Memories are shortened to one line, and those another memory replaces are
// left out, as recall does. A memory module without git history only leaves
// out what changed.
func Brief(ctx context.Context, deps BriefDeps, last State) (string, error) {
	now := time.Now()
	if deps.Now != nil {
		now = deps.Now()
	}
	since := last.LastAt
	if since.IsZero() {
		since = now.Add(-firstPeriod)
	}
	all, err := readMemories(agentools.DirFS(deps.FS, deps.DataPath))
	if err != nil {
		return "", err
	}

	shared := dialoguemanager.SharedStore(deps.Store)
	headers, err := conversations(ctx, shared)
	if err != nil {
		return "", err
	}
	changes, changesErr := memoryChanges(ctx, deps, last.LastCommit, since)
	if last.LastAt.IsZero() {
		since = learnedSince(since, changes.added, headers)
	}
	since = since.In(now.Location())

	var b strings.Builder
	fmt.Fprintf(&b, "%s%s to %s\n\n", BriefPrefix, since.Format(dateLayout), now.Format(dateLayout))
	recalls, err := recallsSince(ctx, deps.Log, since)
	if err != nil {
		return "", err
	}
	replaced := map[string]bool{}
	for _, m := range all {
		for _, id := range m.Supersedes {
			replaced[id] = true
		}
	}
	maps.DeleteFunc(recalls.counts, func(id string, _ int) bool { return replaced[id] })
	writeConversations(ctx, &b, shared, headers, since)
	writeChanges(&b, changes, changesErr)
	writePreferences(&b, changes, replaced, recalls, headers)
	writeRecalled(&b, recalls, since, all)
	writePinned(&b, all)
	return strings.TrimRight(b.String(), "\n") + "\n", nil
}

func conversations(ctx context.Context, store dialoguemanager.Store) ([]dialoguemanager.DialogueHeader, error) {
	it, err := store.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	headers, err := iterator.ToSlice(ctx, it)
	_ = it.Close()
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	return headers, nil
}

// learnedSince returns when the oldest of the conversations the memories
// added came from was last updated, or since when that is earlier or none of
// them is stored.
func learnedSince(since time.Time, added []memoryFile, headers []dialoguemanager.DialogueHeader) time.Time {
	sources := make(map[string]bool, len(added))
	for _, m := range added {
		sources[m.Source] = true
	}
	for _, h := range headers {
		if sources[h.ID] && !h.UpdatedAt.IsZero() && h.UpdatedAt.Before(since) {
			since = h.UpdatedAt
		}
	}
	return since
}

// writeConversations lists the conversations of headers changed since,
// newest first: sub-agents' and archived copies are left out.
func writeConversations(
	ctx context.Context, b *strings.Builder, store dialoguemanager.Store,
	headers []dialoguemanager.DialogueHeader, since time.Time,
) {
	headers = slices.DeleteFunc(headers, func(h dialoguemanager.DialogueHeader) bool {
		_, archived := copyOf(h.ID, "-archived")
		return h.SubAgent || h.UpdatedAt.Before(since) || archived
	})
	slices.SortFunc(headers, func(a, b dialoguemanager.DialogueHeader) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.ID, b.ID))
	})
	fmt.Fprintf(b, "## Conversations\n\n%d conversations since %s", len(headers), since.Format(dateLayout))
	if len(headers) == 0 {
		b.WriteString(".\n\n")
		return
	}
	b.WriteString(", the latest:\n\n")
	for _, h := range headers[:min(len(headers), maxTitles)] {
		fmt.Fprintf(b, "- %s (%s)\n", conversationTitle(ctx, store, h.ID), h.ID)
	}
	b.WriteString("\n")
}

// conversationTitle is what the user first asked in the conversation id. A
// compacted conversation starts with a summary or a plan instead: the first
// copy it archived has the question, or its parent's when it was forked
// after that. Without either, it is what the user asked next, or id.
func conversationTitle(ctx context.Context, store dialoguemanager.Store, id string) string {
	title := ""
	for next, seen := id, map[string]bool{}; next != "" && !seen[next]; {
		seen[next] = true
		d, err := store.Get(ctx, next)
		if err != nil {
			break
		}
		own, whole := titleOf(d)
		title = cmp.Or(title, own)
		if whole {
			return cmp.Or(own, id)
		}
		if first, err := store.Get(ctx, agent.ArchivedID(next)); err == nil {
			if t, whole := titleOf(first); whole && t != "" {
				return t
			}
		}
		parent, _ := copyOf(next, "-fork")
		next = cmp.Or(d.ForkOf, parent)
	}
	return cmp.Or(title, id)
}

// titleOf returns d's title and whether d still has its first question,
// which compacting it replaces.
func titleOf(d dialoguemanager.Dialogue) (title string, whole bool) {
	msgs := llmconversation.FromLLM(d.Messages)
	ex := llmconversation.Exchanges(msgs)
	return llmconversation.Title(msgs), len(ex) == 0 || !llmconversation.Context(msgs, ex[0])
}

// copyOf returns the ID that the copy id is named after, "<id><suffix>" or
// "<id><suffix>-N", and whether id is named like one.
func copyOf(id, suffix string) (string, bool) {
	i := strings.LastIndex(id, suffix)
	if i < 0 {
		return "", false
	}
	rest := id[i+len(suffix):]
	digits, ok := strings.CutPrefix(rest, "-")
	if rest != "" && (!ok || digits == "" || strings.Trim(digits, "0123456789") != "") {
		return "", false
	}
	return id[:i], true
}

// changedMemories are the memories that changed between two commits.
type changedMemories struct{ added, changed, removed []memoryFile }

// writeChanges counts the memories c added and changed, by category, largest
// first, and lists those it removed, or says that err left them unknown.
func writeChanges(b *strings.Builder, c changedMemories, err error) {
	if err != nil {
		slog.Warn("retrospective: memory changes", "error", err)
		b.WriteString("## Memories\n\nThe memory module has no history to tell what changed.\n\n")
		return
	}
	fmt.Fprintf(b, "## Memories\n\n%d added, %d changed and %d removed.",
		len(c.added), len(c.changed), len(c.removed))

	counts := map[string]int{}
	for _, m := range slices.Concat(c.added, c.changed) {
		counts[category(m.Memory)]++
	}
	if len(counts) > 0 {
		names := slices.SortedFunc(maps.Keys(counts), func(x, y string) int {
			return cmp.Or(cmp.Compare(counts[y], counts[x]), cmp.Compare(x, y))
		})
		for i, name := range names {
			names[i] = fmt.Sprintf("%d %s", counts[name], name)
		}
		fmt.Fprintf(b, " Added or changed: %s.", strings.Join(names, ", "))
	}
	b.WriteString("\n\n")
	if len(c.removed) > 0 {
		ids := make([]string, len(c.removed))
		for i, m := range c.removed {
			ids[i] = m.ID
		}
		fmt.Fprintf(b, "### Removed\n\n%s", strings.Join(ids[:min(len(ids), maxRemoved)], ", "))
		if n := len(ids) - maxRemoved; n > 0 {
			fmt.Fprintf(b, " and %d more", n)
		}
		b.WriteString("\n\n")
	}
}

// writePreferences lists the user's preferences c added and changed that the
// user never confirmed: those recalled most, then those learned from the
// conversations of headers updated last. Pinned and replaced ones are left
// out.
func writePreferences(
	b *strings.Builder, c changedMemories, replaced map[string]bool,
	r recalls, headers []dialoguemanager.DialogueHeader,
) {
	prefs := slices.DeleteFunc(slices.Concat(c.added, c.changed), func(m memoryFile) bool {
		return !slices.Contains(m.Categories, userPreference) || m.Confidence == certain || m.Pinned || replaced[m.ID]
	})
	if len(prefs) == 0 {
		return
	}
	updated := make(map[string]time.Time, len(headers))
	for _, h := range headers {
		updated[h.ID] = h.UpdatedAt
	}
	slices.SortFunc(prefs, func(x, y memoryFile) int {
		return cmp.Or(
			cmp.Compare(r.counts[y.ID], r.counts[x.ID]),
			updated[y.Source].Compare(updated[x.Source]),
			cmp.Compare(x.ID, y.ID),
		)
	})
	b.WriteString("## Unconfirmed preferences\n\n")
	for _, m := range prefs[:min(len(prefs), maxPreferences)] {
		fmt.Fprintf(b, "- [%s] %s\n", m.ID, shorten(m.Content))
	}
	b.WriteString("\n")
}

// memoryChanges returns the memories added, changed and removed between
// commit, or the last commit before since when commit is empty, and HEAD.
func memoryChanges(
	ctx context.Context, deps BriefDeps, commit string, since time.Time,
) (changedMemories, error) {
	var c changedMemories
	base := commit
	if base == "" {
		out, err := git(ctx, deps.Exec, deps.DataPath, "rev-list", "-1", "--before="+since.Format(time.RFC3339), "HEAD")
		if err != nil {
			return changedMemories{}, err
		}
		base = cmp.Or(strings.TrimSpace(out), emptyTree)
	}
	out, err := git(ctx, deps.Exec, deps.DataPath, "diff", "--name-status", "--no-renames", base, "HEAD")
	if err != nil {
		return changedMemories{}, err
	}
	dir := agentools.DirFS(deps.FS, deps.DataPath)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		status, name, ok := strings.Cut(line, "\t")
		if !ok || strings.Contains(name, "/") || path.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		var src []byte
		if status == "D" {
			show, err := git(ctx, deps.Exec, deps.DataPath, "show", base+":"+name)
			if err != nil {
				return changedMemories{}, err
			}
			src = []byte(show)
		} else if src, err = fs.ReadFile(dir, name); errors.Is(err, fs.ErrNotExist) {
			// Removed since HEAD: what the next commit holds is not known.
			continue
		} else if err != nil {
			return changedMemories{}, fmt.Errorf("read memory %s: %w", name, err)
		}
		m, err := llmmemory.Parse(name, src)
		if err != nil {
			continue
		}
		switch status {
		case "A":
			c.added = append(c.added, memoryFile{name, m})
		case "M":
			c.changed = append(c.changed, memoryFile{name, m})
		case "D":
			c.removed = append(c.removed, memoryFile{name, m})
		}
	}
	return c, nil
}

// recalls is how often recall added each memory, by ID, and when it was
// first logged to: dream drops old entries.
type recalls struct {
	counts map[string]int
	logged time.Time
}

// recallsSince counts the recalls of log, which may be nil, since.
func recallsSince(ctx context.Context, log *memory.RecallLog, since time.Time) (recalls, error) {
	r := recalls{counts: map[string]int{}, logged: since}
	if log == nil {
		return r, nil
	}
	entries, err := log.Since(ctx, time.Unix(0, 0))
	if err != nil {
		return recalls{}, err
	}
	if len(entries) > 0 && entries[0].At.After(since) {
		r.logged = entries[0].At.In(since.Location())
	}
	for _, e := range entries {
		if e.At.Before(since) {
			continue
		}
		for _, id := range e.Memories {
			r.counts[id]++
		}
	}
	return r, nil
}

// writeRecalled lists the memories recall added most often since, and says
// from when they were logged if that is later.
func writeRecalled(b *strings.Builder, r recalls, since time.Time, all []memoryFile) {
	counts := r.counts
	if len(counts) == 0 {
		return
	}
	ids := make([]string, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(x, y string) int { return cmp.Or(cmp.Compare(counts[y], counts[x]), cmp.Compare(x, y)) })
	content := map[string]string{}
	for _, m := range all {
		content[m.ID] = shorten(m.Content)
	}
	b.WriteString("## Most recalled\n\n")
	if from := r.logged.Format(dateLayout); from != since.Format(dateLayout) {
		fmt.Fprintf(b, "Logged since %s.\n\n", from)
	}
	for _, id := range ids[:min(len(ids), maxRecalled)] {
		fmt.Fprintf(b, "- [%s] %s: %s\n", id, times(counts[id]), cmp.Or(content[id], "(no longer exists)"))
	}
	b.WriteString("\n")
}

// shorten returns content on one line, cut between words to maxContent runes.
func shorten(content string) string {
	content = strings.Join(strings.Fields(content), " ")
	r := []rune(content)
	if len(r) <= maxContent {
		return content
	}
	cut := string(r[:maxContent])
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		cut = cut[:i]
	}
	return cut + "…"
}

func times(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

// writePinned lists the memories recall always adds.
func writePinned(b *strings.Builder, all []memoryFile) {
	var pinned []memoryFile
	for _, m := range all {
		if m.Pinned {
			pinned = append(pinned, m)
		}
	}
	if len(pinned) == 0 {
		return
	}
	b.WriteString("## Pinned\n\n")
	for _, m := range pinned {
		fmt.Fprintf(b, "- [%s] %s\n", m.ID, shorten(m.Content))
	}
	b.WriteString("\n")
}

func category(m llmmemory.Memory) string {
	if len(m.Categories) == 0 {
		return uncategorized
	}
	return m.Categories[0]
}

// readMemories parses every memory file in the root of fsys, by file name.
func readMemories(fsys fs.FS) ([]memoryFile, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read memories: %w", err)
	}
	var out []memoryFile
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || path.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("read memory %s: %w", name, err)
		}
		if m, err := llmmemory.Parse(name, src); err == nil {
			out = append(out, memoryFile{name, m})
		}
	}
	return out, nil
}
