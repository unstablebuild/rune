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
	"path"
	"slices"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/llm/llmconversation"
	"unstable.build/rune/internal/llm/llmmemory"
)

const (
	// firstPeriod is how far back the first retrospective looks.
	firstPeriod = 7 * 24 * time.Hour
	// maxTitles, maxPerCategory, maxRemoved and maxRecalled bound the
	// lists of the brief.
	maxTitles      = 10
	maxPerCategory = 15
	maxRemoved     = 15
	maxRecalled    = 10
	uncategorized  = "uncategorized"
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

// Brief writes the first message of a retrospective: what Rune Agent did
// and learned since last, or in the last seven days for the first one. It
// covers the conversations of the period, the memories added, changed and
// removed, by category, the memories recall added most often, and the
// pinned memories. A memory module without git history only leaves out
// what changed.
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

	var b strings.Builder
	fmt.Fprintf(&b, "# Retrospective, %s to %s\n\n", since.Format(dateLayout), now.Format(dateLayout))
	if err := writeConversations(ctx, &b, deps.Store, since); err != nil {
		return "", err
	}
	if err := writeChanges(ctx, &b, deps, last.LastCommit, since); err != nil {
		return "", err
	}
	if deps.Log != nil {
		if err := writeRecalled(ctx, &b, deps.Log, since, all); err != nil {
			return "", err
		}
	}
	writePinned(&b, all)
	return strings.TrimRight(b.String(), "\n") + "\n", nil
}

// writeConversations lists the conversations changed since, newest first:
// sub-agents' and archived copies are left out.
func writeConversations(ctx context.Context, b *strings.Builder, store dialoguemanager.Store, since time.Time) error {
	it, err := store.List(ctx)
	if err != nil {
		return fmt.Errorf("list conversations: %w", err)
	}
	headers, err := iterator.ToSlice(ctx, it)
	_ = it.Close()
	if err != nil {
		return fmt.Errorf("list conversations: %w", err)
	}
	headers = slices.DeleteFunc(headers, func(h dialoguemanager.DialogueHeader) bool {
		return h.SubAgent || h.UpdatedAt.Before(since) || isArchivedCopy(h.ID)
	})
	slices.SortFunc(headers, func(a, b dialoguemanager.DialogueHeader) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.ID, b.ID))
	})
	fmt.Fprintf(b, "## Conversations\n\n%d conversations since %s", len(headers), since.Format(dateLayout))
	if len(headers) == 0 {
		b.WriteString(".\n\n")
		return nil
	}
	b.WriteString(", the latest:\n\n")
	for _, h := range headers[:min(len(headers), maxTitles)] {
		title := h.ID
		if d, err := store.Get(ctx, h.ID); err == nil {
			title = cmp.Or(llmconversation.Title(llmconversation.FromLLM(d.Messages)), h.ID)
		}
		fmt.Fprintf(b, "- %s (%s)\n", title, h.ID)
	}
	b.WriteString("\n")
	return nil
}

// isArchivedCopy reports whether id is that of a copy compaction archived:
// "<id>-archived" or "<id>-archived-N".
func isArchivedCopy(id string) bool {
	i := strings.LastIndex(id, "-archived")
	if i < 0 {
		return false
	}
	rest := id[i+len("-archived"):]
	digits, ok := strings.CutPrefix(rest, "-")
	return rest == "" || ok && digits != "" && strings.Trim(digits, "0123456789") == ""
}

// writeChanges lists the memories added and changed since commit, or since
// the last commit before since when commit is empty, by category, largest
// first, and the memories removed.
func writeChanges(ctx context.Context, b *strings.Builder, deps BriefDeps, commit string, since time.Time) error {
	added, changed, removed, err := memoryChanges(ctx, deps, commit, since)
	if err != nil {
		slog.Warn("retrospective: memory changes", "error", err)
		b.WriteString("## Memories\n\nThe memory module has no history to tell what changed.\n\n")
		return nil
	}
	fmt.Fprintf(b, "## Memories\n\n%d added, %d changed and %d removed.\n\n", len(added), len(changed), len(removed))

	type entry struct {
		m   memoryFile
		new bool
	}
	byCategory := map[string][]entry{}
	for _, m := range added {
		byCategory[category(m.Memory)] = append(byCategory[category(m.Memory)], entry{m, true})
	}
	for _, m := range changed {
		byCategory[category(m.Memory)] = append(byCategory[category(m.Memory)], entry{m, false})
	}
	names := make([]string, 0, len(byCategory))
	for name := range byCategory {
		names = append(names, name)
	}
	slices.SortFunc(names, func(x, y string) int {
		return cmp.Or(cmp.Compare(len(byCategory[y]), len(byCategory[x])), cmp.Compare(x, y))
	})
	for _, name := range names {
		entries := byCategory[name]
		fmt.Fprintf(b, "### %s (%d)\n\n", name, len(entries))
		for _, e := range entries[:min(len(entries), maxPerCategory)] {
			state := "changed"
			if e.new {
				state = "new"
			}
			if e.m.Confidence != "" {
				state += ", " + e.m.Confidence
			}
			fmt.Fprintf(b, "- [%s] (%s) %s\n", e.m.ID, state, e.m.Content)
		}
		if n := len(entries) - maxPerCategory; n > 0 {
			fmt.Fprintf(b, "- +%d more\n", n)
		}
		b.WriteString("\n")
	}
	if len(removed) > 0 {
		ids := make([]string, len(removed))
		for i, m := range removed {
			ids[i] = m.ID
		}
		fmt.Fprintf(b, "### Removed\n\n%s", strings.Join(ids[:min(len(ids), maxRemoved)], ", "))
		if n := len(ids) - maxRemoved; n > 0 {
			fmt.Fprintf(b, " and %d more", n)
		}
		b.WriteString("\n\n")
	}
	return nil
}

// memoryChanges returns the memories added, changed and removed between
// commit, or the last commit before since when commit is empty, and HEAD.
func memoryChanges(
	ctx context.Context, deps BriefDeps, commit string, since time.Time,
) (added, changed, removed []memoryFile, err error) {
	base := commit
	if base == "" {
		out, err := git(ctx, deps.Exec, deps.DataPath, "rev-list", "-1", "--before="+since.Format(time.RFC3339), "HEAD")
		if err != nil {
			return nil, nil, nil, err
		}
		base = cmp.Or(strings.TrimSpace(out), emptyTree)
	}
	out, err := git(ctx, deps.Exec, deps.DataPath, "diff", "--name-status", "--no-renames", base, "HEAD")
	if err != nil {
		return nil, nil, nil, err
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
				return nil, nil, nil, err
			}
			src = []byte(show)
		} else if src, err = fs.ReadFile(dir, name); errors.Is(err, fs.ErrNotExist) {
			// Removed since HEAD: what the next commit holds is not known.
			continue
		} else if err != nil {
			return nil, nil, nil, fmt.Errorf("read memory %s: %w", name, err)
		}
		m, err := llmmemory.Parse(name, src)
		if err != nil {
			continue
		}
		switch status {
		case "A":
			added = append(added, memoryFile{name, m})
		case "M":
			changed = append(changed, memoryFile{name, m})
		case "D":
			removed = append(removed, memoryFile{name, m})
		}
	}
	return added, changed, removed, nil
}

// writeRecalled lists the memories recall added most often since.
func writeRecalled(
	ctx context.Context, b *strings.Builder, log *memory.RecallLog, since time.Time, all []memoryFile,
) error {
	entries, err := log.Since(ctx, since)
	if err != nil {
		return err
	}
	counts := map[string]int{}
	for _, e := range entries {
		for _, id := range e.Memories {
			counts[id]++
		}
	}
	if len(counts) == 0 {
		return nil
	}
	ids := make([]string, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(x, y string) int { return cmp.Or(cmp.Compare(counts[y], counts[x]), cmp.Compare(x, y)) })
	content := map[string]string{}
	for _, m := range all {
		content[m.ID] = m.Content
	}
	b.WriteString("## Most recalled\n\n")
	for _, id := range ids[:min(len(ids), maxRecalled)] {
		fmt.Fprintf(b, "- [%s] %s: %s\n", id, times(counts[id]), cmp.Or(content[id], "(no longer exists)"))
	}
	b.WriteString("\n")
	return nil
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
		fmt.Fprintf(b, "- [%s] %s\n", m.ID, m.Content)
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
