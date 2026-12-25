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

package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/workspace/walkdir"
)

// contextCompleter backs the chat's '#' completion band with workspace
// files followed by workspace symbols.
type contextCompleter struct {
	fs      workspaceapi.FileSystem
	parser  syntaxapi.Parser
	ignore  walkdir.Filter
	protect walkdir.Filter
}

func newContextCompleter(
	fs workspaceapi.FileSystem, parser syntaxapi.Parser,
) *contextCompleter {
	c := &contextCompleter{fs: fs, parser: parser}
	// Hidden entries are pruned at the walk source rather than after the
	// fact: descending into trees like ~/.cache floods the filesystem with
	// ReadDir calls for candidates that are never useful as attachments.
	protect := vctrl.AnyMatcher(
		vctrl.ProtectedDirMatcher(fs), vctrl.HiddenBaseMatcher())
	c.protect = protect
	// Match the IDE fuzzy finder and the agent's file-walking tools;
	// degrade to hidden/protected filtering alone on schemes without a
	// gitignore.
	c.ignore = protect
	if m, err := vctrl.LoadGitignore(fs); err != nil {
		slog.Warn("extension: load gitignore matcher", "error", err)
	} else {
		c.ignore = vctrl.AnyMatcher(m, protect)
	}
	return c
}

// Candidates merges the file and symbol sources into a single stream of
// icon-prefixed entries. Both sources are consumed here so their
// differing iterator types never reach dialoguetui.
func (c *contextCompleter) Candidates(
	ctx context.Context, query string,
) (iterator.Iterator[string], error) {
	ctx, cancel := context.WithCancel(ctx)
	out := make(chan string)
	done := make(chan struct{})
	go debug.CapturePanicReport(func() {
		defer close(done)
		defer close(out)
		var wg sync.WaitGroup
		wg.Add(2)
		go debug.CapturePanicReport(func() {
			defer wg.Done()
			c.streamFiles(ctx, out, query)
		})
		go debug.CapturePanicReport(func() {
			defer wg.Done()
			c.streamSymbols(ctx, out)
		})
		wg.Wait()
	})
	return iterator.FromFunc(func(ctx context.Context) (string, bool, error) {
		select {
		case v, ok := <-out:
			return v, ok, nil
		case <-ctx.Done():
			return "", false, ctx.Err()
		}
	}, func() error {
		cancel()
		<-done
		return nil
	}), nil
}

func (c *contextCompleter) streamFiles(
	ctx context.Context, out chan<- string, query string,
) {
	root, display, filter, err := c.fileRoot(query)
	if err != nil {
		slog.Warn("extension: resolve context completion root", "error", err)
		return
	}
	it, err := walkdir.ListFiles(
		walkdir.WithContextFilter(ctx, filter), c.fs, root)
	if err != nil {
		slog.Warn("extension: list workspace files", "error", err)
		return
	}
	defer func() { _ = it.Close() }()
	prefix := string(dialoguetui.WorkspaceFileIcon) + " "
	for {
		p, ok := it.Next(ctx)
		if !ok {
			return
		}
		select {
		case out <- prefix + display(p):
		case <-ctx.Done():
			return
		}
	}
}

func (c *contextCompleter) fileRoot(
	query string,
) (string, func(string) string, walkdir.Filter, error) {
	root := query
	if root == "" {
		root = "."
	}
	cwd, err := c.fs.URI(".")
	if err != nil {
		return "", nil, nil, err
	}
	target, err := c.fs.URI(root)
	if err != nil {
		return "", nil, nil, err
	}
	filter := c.ignore
	if !sameWorkspaceTree(cwd, target) {
		filter = c.protect
	}
	dotRelative := query == "." || strings.HasPrefix(query, "./")
	display := func(path string) string {
		if filepath.IsAbs(query) {
			if filepath.IsAbs(path) {
				return path
			}
			return filepath.Join(cwd.Path(), path)
		}
		if !filepath.IsAbs(path) {
			if dotRelative && !strings.HasPrefix(path, "."+string(filepath.Separator)) {
				return "." + string(filepath.Separator) + path
			}
			return path
		}
		rel, err := filepath.Rel(cwd.Path(), path)
		if err != nil {
			return path
		}
		if dotRelative && !strings.HasPrefix(rel, "."+string(filepath.Separator)) {
			return "." + string(filepath.Separator) + rel
		}
		return rel
	}
	if query == "~" || query == "/~" || strings.HasPrefix(query, "~/") ||
		strings.HasPrefix(query, "/~/") {
		home, err := c.fs.URI("~")
		if err != nil {
			return "", nil, nil, err
		}
		homePrefix := "~"
		if query == "/~" || strings.HasPrefix(query, "/~/") {
			homePrefix = string(filepath.Separator) + "~"
		}
		display = func(path string) string {
			absolute := path
			if !filepath.IsAbs(absolute) {
				absolute = filepath.Join(cwd.Path(), absolute)
			}
			rel, err := filepath.Rel(home.Path(), absolute)
			if err != nil || rel == ".." ||
				strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return path
			}
			return filepath.Join(homePrefix, rel)
		}
	}
	return root, display, filter, nil
}

func sameWorkspaceTree(base, target workspaceapi.URI) bool {
	if base.Scheme() != target.Scheme() || base.Host() != target.Host() ||
		base.User() != target.User() {
		return false
	}
	rel, err := filepath.Rel(base.Path(), target.Path())
	return err == nil && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (c *contextCompleter) streamSymbols(ctx context.Context, out chan<- string) {
	it, err := referencedSymbols(ctx, c.parser)
	if err != nil {
		slog.Warn("extension: list referenced symbols", "error", err)
		return
	}
	defer func() { _ = it.Close() }()
	prefix := string(dialoguetui.SymbolIcon) + " "
	for {
		s, ok := it.Next(ctx)
		if !ok {
			return
		}
		select {
		case out <- prefix + s:
		case <-ctx.Done():
			return
		}
	}
}

func referencedSymbols(
	ctx context.Context, parser syntaxapi.Parser,
) (iterator.Iterator[string], error) {
	it, err := parser.ListReferencedSymbols(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	return iterator.FromFunc(func(ctx context.Context) (string, bool, error) {
		for {
			s, ok := it.Next(ctx)
			if !ok {
				return "", false, it.Err()
			}
			if seen[s] {
				continue
			}
			seen[s] = true
			return s, true, nil
		}
	}, it.Close), nil
}

// Resolve strips the icon prefix Candidates added and builds the
// attachment the entry stands for.
func (c *contextCompleter) Resolve(
	candidate string,
) (dialoguetui.Attachment, bool) {
	icon, size := utf8.DecodeRuneInString(candidate)
	if size == 0 || len(candidate) <= size || candidate[size] != ' ' {
		return dialoguetui.Attachment{}, false
	}
	value := candidate[size+1:]
	switch icon {
	case dialoguetui.WorkspaceFileIcon:
		return dialoguetui.NewWorkspaceFileAttachment(value), true
	case dialoguetui.SymbolIcon:
		return dialoguetui.NewSymbolAttachment(value), true
	}
	return dialoguetui.Attachment{}, false
}

// symbolSections are the tools whose combined output stands in for a
// symbol attachment, in the order they are rendered. Reusing the
// registered tools inherits their match caps and hints.
var symbolSections = []struct {
	tool    string
	heading string
	// Location tools emit one result per line, which markdown would
	// otherwise reflow into a single unreadable paragraph.
	locations bool
}{
	{"find_definition", "## Definition", true},
	{"find_references", "## References", true},
	{"describe_symbol", "## Documentation", false},
}

// symbolContext expands a symbol attachment into the definition,
// reference and documentation context the agent would otherwise have to
// gather with three tool calls.
func (h *aiEditorHandler) symbolContext(ctx context.Context, symbol string) string {
	args, err := json.Marshal(map[string]string{"symbol": symbol})
	if err != nil {
		return fmt.Sprintf("could not build symbol query: %v", err)
	}
	var b strings.Builder
	for _, s := range symbolSections {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(s.heading)
		b.WriteByte('\n')
		tool, ok := h.toolRegistry.Get(s.tool, "")
		if !ok {
			fmt.Fprintf(&b, "(%s is unavailable)", s.tool)
			continue
		}
		res := tool.Execute(ctx, string(args))
		if res.IsError {
			fmt.Fprintf(&b, "(%s failed: %s)", s.tool, res.Content)
			continue
		}
		if s.locations {
			b.WriteString(locationList(res.Content))
			continue
		}
		b.WriteString(res.Content)
	}
	return b.String()
}

// locationList renders one location per markdown list item. Locations
// quote source lines, so each is wrapped in a code span to stop
// markdown from reading underscores and asterisks in identifiers as
// emphasis.
func locationList(content string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("- ")
		b.WriteString(agent.CodeSpan(line))
	}
	return b.String()
}
