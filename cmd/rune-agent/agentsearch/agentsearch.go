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

// Package agentsearch implements the searchconversations and
// searchmemories commands: searches of Rune Agent's past conversations and
// of its memories, by meaning or by regular expression, picked from a
// floating list whose preview shows each result in its file.
package agentsearch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/spf13/pflag"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/handler/finder"
	"unstable.build/rune/internal/handler/locationsearch"
)

// The names of the commands.
const (
	ConversationsName = "searchconversations"
	MemoriesName      = "searchmemories"
)

const synopsis = "[-e [-i] [-F]] [-n <limit>] [--meaning=false] [--prefix-last] [--] <query...>"

// defaultMeaningLimit and defaultRegexpLimit are how many results a search
// without a limit lists.
const (
	defaultMeaningLimit = 20
	defaultRegexpLimit  = 1000
)

// Manuals returns the manuals of the commands.
func Manuals() []textapi.CommandManual {
	const flags = "`-e` searches by regular expression instead, `-i` ignores case and `-F` " +
		"searches for the text as written, both by regular expression. `-n` sets how many " +
		"results to list, `--meaning=false` searches by words alone and `--prefix-last` also " +
		"matches the last word as a prefix."
	return []textapi.CommandManual{{
		Name: ConversationsName,
		Summary: "Search your past conversations with Rune Agent by meaning and pick one from a " +
			"floating list, whose preview shows it in the conversation's transcript. The first " +
			"search by meaning asks whether to index your conversations. " + flags,
		Synopsis: synopsis,
	}, {
		Name: MemoriesName,
		Summary: "Search Rune Agent's memories by meaning and pick one from a floating list, " +
			"whose preview shows its file. " + flags,
		Synopsis: synopsis,
	}}
}

// Config is what the commands work with. Every field is required.
type Config struct {
	Searcher searchapi.Searcher
	// TranscriptsDir and MemoryDir are the absolute paths of the
	// directories the commands search.
	TranscriptsDir, MemoryDir string
	// Clients are the picker's. Its FileSystem reads both directories by
	// absolute path.
	Clients finder.Clients
	Parser  syntaxapi.Parser
}

// Handler implements both commands.
type Handler struct {
	cfg Config
}

// New returns the commands' handler.
func New(cfg Config) *Handler {
	return &Handler{cfg: cfg}
}

// HandleCommand runs the search cmd asks for. It returns once it has read
// the arguments: the search, and the picker that shows what it found,
// finish in the background. A search by meaning of conversations that are
// not indexed yet first asks the user whether to index them.
func (h *Handler) HandleCommand(_ context.Context, cmd textapi.Command) error {
	c, ok := h.corpus(cmd.Name)
	if !ok {
		return fmt.Errorf("agentsearch: unknown command %q", cmd.Name)
	}
	q, err := parseArgs(cmd.Name, cmd.Args)
	if err != nil {
		return err
	}
	if fi, err := h.cfg.Clients.FileSystem.Stat(c.dir.Path); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s: there are no %s yet", cmd.Name, c.many)
	}
	if q.regexp {
		r := newResults(q.regex.Pattern)
		return h.open("REGEXP", r, h.regexpSource(c, r, q.regex))
	}
	go debug.CapturePanicReport(func() {
		r := newResults(q.semantic.Query)
		entries, err := h.searchMeaning(context.Background(), c, r, q.semantic)
		if err == nil {
			err = h.open("SEMANTIC", r, func(context.Context) (iterator.Iterator[string], error) {
				return iterator.FromSlice(entries), nil
			})
		}
		if err != nil {
			h.notifyError(c, err)
		}
	})
	return nil
}

// flagNames are the flags Complete offers.
var flagNames = []string{
	"--regexp", "--ignore-case", "--fixed-strings", "--limit", "--meaning=false", "--prefix-last",
}

// Complete returns the flags that complete the last of args.
func Complete(args []string) []string {
	n := len(args)
	if n == 0 || !strings.HasPrefix(args[n-1], "-") {
		return nil
	}
	var names []string
	for _, f := range flagNames {
		if strings.HasPrefix(f, args[n-1]) {
			names = append(names, f)
		}
	}
	return names
}

// query is a search the arguments of a command ask for: by regular
// expression or by meaning.
type query struct {
	regexp   bool
	regex    searchapi.RegexpRequest
	semantic searchapi.SemanticRequest
}

// parseArgs reads the flags of command name; the rest of args, joined by
// spaces, are what to search for. -i and -F search by regular expression
// without -e.
func parseArgs(name string, args []string) (query, error) {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	byRegexp := fs.BoolP("regexp", "e", false, "search by regular expression")
	ignoreCase := fs.BoolP("ignore-case", "i", false, "ignore case")
	fixed := fs.BoolP("fixed-strings", "F", false, "search for the text as written")
	limit := fs.IntP("limit", "n", 0, "list at most this many results")
	meaning := fs.Bool("meaning", true, "search by meaning, not only by words")
	prefixLast := fs.Bool("prefix-last", false, "match the last word as a prefix too")
	usage := fmt.Errorf("usage: %s %s", name, synopsis)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return query{}, usage
		}
		return query{}, fmt.Errorf("%s: %w", name, err)
	}
	if *limit < 0 {
		return query{}, fmt.Errorf("%s: --limit must not be negative", name)
	}
	text := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if text == "" {
		return query{}, usage
	}
	if !*byRegexp && !*ignoreCase && !*fixed {
		return query{semantic: searchapi.SemanticRequest{
			Query: text, Meaning: *meaning, PrefixLast: *prefixLast, Limit: cmp.Or(*limit, defaultMeaningLimit),
		}}, nil
	}
	if fs.Changed("meaning") || *prefixLast {
		return query{}, fmt.Errorf("%s: --meaning and --prefix-last do not apply to a regular expression", name)
	}
	pattern := text
	if *fixed {
		pattern = regexp.QuoteMeta(text)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return query{}, fmt.Errorf("%s: %w", name, err)
	}
	return query{regexp: true, regex: searchapi.RegexpRequest{
		Pattern: pattern, IgnoreCase: *ignoreCase, Limit: cmp.Or(*limit, defaultRegexpLimit),
	}}, nil
}

// corpus is the directory a command searches.
func (h *Handler) corpus(command string) (corpus, bool) {
	switch command {
	case ConversationsName:
		return corpus{
			command: command, dir: dialoguemanager.TranscriptsSearchDirectory(h.cfg.TranscriptsDir),
			include: []string{"*.md"}, one: "conversation", many: "conversations", conversations: true,
		}, true
	case MemoriesName:
		return corpus{
			command: command, dir: memory.Directory(h.cfg.MemoryDir),
			include: []string{"*.go"}, one: "memory", many: "memories",
		}, true
	}
	return corpus{}, false
}

// searchMeaning searches c by meaning and records what it found in r. It
// returns the entries of the results, best first, without the exchanges of
// conversations that an earlier result already holds, such as a fork's or
// an archived copy's.
func (h *Handler) searchMeaning(
	ctx context.Context, c corpus, r *results, req searchapi.SemanticRequest,
) ([]string, error) {
	limit := req.Limit
	if c.conversations {
		req.Limit *= 2
	}
	it, st, err := h.cfg.Searcher.SearchDirectory(ctx, c.dir, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = it.Close() }()
	seen := map[uint64]bool{}
	var entries []string
	for len(entries) < limit {
		hit, ok := it.Next(ctx)
		if !ok {
			break
		}
		path := filepath.Join(c.dir.Path, filepath.FromSlash(hit.Path))
		data, err := h.readFile(path)
		if err != nil {
			continue
		}
		doc, ok := c.read(path, data)
		if !ok {
			continue
		}
		gist, res, fp := c.meaningResult(doc, hit)
		if fp != 0 && seen[fp] {
			continue
		}
		seen[fp] = true
		entries = append(entries, r.add(entryText(doc.name, gist), res))
	}
	if err := it.Err(); err != nil {
		return nil, err
	}
	r.finish(meaningStatus(req.Query, len(entries), st.Message), false)
	return entries, nil
}

// meaningStatus describes a search by meaning that found n results.
func meaningStatus(q string, n int, note string) string {
	status := fmt.Sprintf("Nothing matches “%s”", q)
	if n > 0 {
		status = fmt.Sprintf("%d %s for “%s”", n, plural(n, "match", "matches"), q)
	}
	if note != "" {
		status += " · " + note
	}
	return status
}

// regexpSource lists the lines of c that match req as they are found,
// recording them in r. Lines of files that hold no conversation or memory
// are left out. Closing the picker cancels ctx.
func (h *Handler) regexpSource(
	c corpus, r *results, req searchapi.RegexpRequest,
) func(context.Context) (iterator.Iterator[string], error) {
	req.Include = c.include
	return func(ctx context.Context) (iterator.Iterator[string], error) {
		// The picker draws the status of the search, which its end would
		// otherwise not redraw.
		interrupt := func() { _ = h.cfg.Clients.Interrupter.Interrupt(context.Background()) }
		it, err := h.cfg.Searcher.RegexpSearchDirectory(ctx, c.dir, req)
		if err != nil {
			if ctx.Err() == nil {
				r.finish("Search failed: "+err.Error(), true)
			}
			interrupt()
			return iterator.FromSlice[string](nil), nil
		}
		docs := map[string]*document{}
		matches := 0
		return iterator.FromFunc(func(ctx context.Context) (string, bool, error) {
			for {
				m, ok := it.Next(ctx)
				if !ok {
					break
				}
				doc := h.regexpDocument(c, docs, m.Path)
				if doc == nil {
					continue
				}
				matches++
				r.setStatus(fmt.Sprintf("%d %s in %d %s…",
					matches, plural(matches, "match", "matches"), len(docs), c.noun(len(docs))))
				return r.add(entryText(doc.name, shown(m.Text)), c.regexpResult(doc, m)), true, nil
			}
			switch err := it.Err(); {
			case ctx.Err() != nil:
			case err != nil:
				r.finish("Search failed: "+err.Error(), true)
			default:
				r.finish(regexpStatus(c, req.Pattern, matches, countDocs(docs)), false)
			}
			interrupt()
			return "", false, nil
		}, it.Close), nil
	}
}

// regexpDocument returns the document of the file at rel in c, reading it
// the first time; nil when it holds no conversation or memory.
func (h *Handler) regexpDocument(c corpus, docs map[string]*document, rel string) *document {
	if doc, ok := docs[rel]; ok {
		return doc
	}
	path := filepath.Join(c.dir.Path, filepath.FromSlash(rel))
	var doc *document
	if data, err := h.readFile(path); err == nil {
		if d, ok := c.read(path, data); ok {
			// A regexp result needs only where messages are.
			d.lines = nil
			doc = &d
		}
	}
	docs[rel] = doc
	return doc
}

func countDocs(docs map[string]*document) int {
	n := 0
	for _, d := range docs {
		if d != nil {
			n++
		}
	}
	return n
}

// regexpStatus describes a finished search by regular expression.
func regexpStatus(c corpus, pattern string, matches, docs int) string {
	if matches == 0 {
		return fmt.Sprintf("Nothing matches /%s/", pattern)
	}
	return fmt.Sprintf("%d %s in %d %s for /%s/",
		matches, plural(matches, "match", "matches"), docs, c.noun(docs), pattern)
}

func (h *Handler) readFile(path string) ([]byte, error) {
	f, err := h.cfg.Clients.FileSystem.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

// open floats the picker of the entries source lists, which r describes.
// Rune calls an extension's handlers one at a time, so the picker's
// updates take the same lock as its calls.
func (h *Handler) open(
	label string, r *results, source func(context.Context) (iterator.Iterator[string], error),
) error {
	win, err := h.cfg.Clients.WindowManager.Focus()
	if err != nil {
		return err
	}
	cfg := locationsearch.DefaultConfig()
	cfg.Source = source
	cfg.Annotate = r.annotate
	cfg.Locate = r.locate
	cfg.Label = label
	var mu sync.Mutex
	schedule := func(fn func()) bool {
		go debug.CapturePanicReport(func() {
			mu.Lock()
			fn()
			mu.Unlock()
			_ = h.cfg.Clients.Interrupter.Interrupt(context.Background())
		})
		return true
	}
	picker, err := locationsearch.New(context.Background(), h.cfg.Clients, win, cfg,
		h.cfg.Parser, schedule, "", nil)
	if err != nil {
		return err
	}
	floating := browserapi.FuncFloating(browserapi.SyncHandler(&mu, picker), func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return picker.Dimensions()
	})
	if _, err := h.cfg.Clients.WindowManager.Floating(floating, browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	}); err != nil {
		_ = picker.Close()
		return err
	}
	return nil
}

// notifyError tells the user why a search by meaning of c found nothing.
func (h *Handler) notifyError(c corpus, err error) {
	if errors.Is(err, searchapi.ErrNoIndex) {
		_, _ = h.cfg.Clients.Notifications.Notify(browserapi.LevelInfo,
			"Your %s are not indexed by meaning. Search them by regular expression with `%s -e`.",
			c.many, c.command)
		return
	}
	_, _ = h.cfg.Clients.Notifications.Notify(browserapi.LevelError, "%s: %v", c.command, err)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
