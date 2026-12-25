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

// Package searchconsole exposes the `search` REPL command, which manages
// the search indexes of a workspace (what each holds, rebuilding it and
// deleting it) and of directories outside it. The command prompt's search
// commands and the agent query them.
package searchconsole

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/codesearch"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/ide/semanticsetup"
	"unstable.build/rune/internal/ide/syntax/symboldb"
	"unstable.build/rune/internal/llm/llmsearch"
)

// CommandName is the top-level REPL command exposed by this console.
const CommandName = "search"

// The indexes the console manages.
const (
	semanticIndex = "semantic"
	symbolsIndex  = "symbols"
	regexIndex    = "regex"
	directoryKind = "directory"
)

// The actions the console takes on an index.
const (
	actionReindex = "reindex"
	actionStatus  = "status"
	actionRemove  = "remove"
	actionList    = "list"
	actionIndex   = "index"
)

// The flags of the directory actions.
const (
	flagFormat = "--format"
	flagWords  = "--words"
)

// actionManuals returns the actions of index, whose status shows what.
func actionManuals(index, what string) []textapi.CommandManual {
	return []textapi.CommandManual{
		{Name: actionReindex, Summary: "Rebuild the " + index + " index of this workspace from scratch."},
		{Name: actionStatus, Summary: "Show " + what + "."},
		{
			Name: actionRemove,
			Summary: "Delete the " + index + " index of this workspace. It is built again the next " +
				"time the workspace opens, unless `search." + index + "_enabled` is off.",
		},
	}
}

// workspaceManual is the manual of the command without the directory
// group.
var workspaceManual = textapi.CommandManual{
	Name: CommandName,
	Summary: "Manage this workspace's search indexes: see what one holds, rebuild it or delete it. " +
		"The command prompt searches with them.",
	Synopsis: "(semantic|symbols|regex) (reindex|status|remove)",
	Commands: []textapi.CommandManual{
		{
			Name: semanticIndex,
			Summary: "The index `searchsemantic` ranks code with, by meaning and by words. Meaning " +
				"search needs llama-server and the local embedding model, which `searchsemantic` " +
				"offers to install.",
			Synopsis: "(reindex|status|remove)",
			Commands: actionManuals(semanticIndex,
				"the files indexed by state, the vectors and the model they were made with, and what the scan left out"),
		},
		{
			Name: symbolsIndex,
			Summary: "The symbol index, read with each language's grammar: the functions, " +
				"methods, variables and types `searchfunc`, `searchvar` and `searchtype` list, " +
				"and the qualified names `lsp` commands and the agent look up.",
			Synopsis: "(reindex|status|remove)",
			Commands: actionManuals(symbolsIndex,
				"the files and symbols indexed, the grammars they were read with, and the files without symbols"),
		},
		{
			Name:     regexIndex,
			Summary:  "The trigram index `searchregex` narrows down the files it reads with.",
			Synopsis: "(reindex|status|remove)",
			Commands: actionManuals(regexIndex,
				"the files indexed and how many changed since the index was built"),
		},
	},
}

// directoryManual is the manual of the directory group.
var directoryManual = textapi.CommandManual{
	Name: directoryKind,
	Summary: "Search indexes of directories outside the workspace, such as the agent's " +
		"conversations and memories, which the agent searches by meaning. A directory is " +
		"indexed once you agree to it; `index` does it by hand, and the index then keeps " +
		"up with the directory.",
	Synopsis: "(list|index|status|reindex|remove) [--format <format>] [--words] [<path>]",
	Commands: []textapi.CommandManual{
		{Name: actionList, Summary: "List the directories known, their state and what their indexes hold."},
		{
			Name: actionIndex,
			Summary: "Index the directory at <path>, read as `--format` (code unless set), and show " +
				"the progress. Meaning search first installs llama-server and downloads the " +
				"embedding model if they are missing; `--words` indexes by words only, and running " +
				"`index` again without it adds meaning. Ctrl-C stops it and keeps what was indexed.",
			Synopsis: "[--format <format>] [--words] <path>",
		},
		{Name: actionStatus, Summary: "Show what the index of <path> holds.", Synopsis: "[--format <format>] <path>"},
		{
			Name: actionReindex, Summary: "Rebuild the index of <path> from scratch, and show the progress.",
			Synopsis: "[--format <format>] <path>",
		},
		{
			Name:     actionRemove,
			Summary:  "Delete the index of <path> and forget the directory, including a choice never to index it.",
			Synopsis: "[--format <format>] <path>",
		},
	},
}

// commandManual is the manual of the command.
var commandManual = func() textapi.CommandManual {
	man := workspaceManual
	man.Summary = "Manage the search indexes of this workspace and of directories outside it: see " +
		"what one holds, build it, rebuild it or delete it. The command prompt and the agent search with them."
	man.Synopsis += " | directory " + directoryManual.Synopsis
	man.Commands = append(slices.Clone(man.Commands), directoryManual)
	return man
}()

const workspaceExamples = "```\n" +
	"search symbols status     # files, symbols, grammars and files without symbols\n" +
	"search semantic reindex   # rebuild the semantic index from scratch\n" +
	"search regex remove       # delete the regex index of this workspace\n" +
	"```\n"

const examples = "```\n" +
	"search symbols status     # files, symbols, grammars and files without symbols\n" +
	"search semantic reindex   # rebuild the semantic index from scratch\n" +
	"search regex remove       # delete the regex index of this workspace\n" +
	"search directory index ~/notes     # index a folder of code and docs by meaning\n" +
	"search directory index --words ~/notes   # index it by words only\n" +
	"search directory list     # the directories known and their state\n" +
	"```\n"

// Manual returns the REPL command manual.
func Manual() textapi.CommandManual { return commandManual }

var (
	errNoSemanticIndex = errors.New("this workspace has no semantic index: " +
		"search.semantic_enabled is off, the index was removed, or it failed to open")
	errNoSymbolsIndex = errors.New("this workspace has no symbols index: search.symbols_enabled is off")
	errNoRegexIndex   = errors.New("this workspace has no regex index: search.regex_enabled is off")
)

// removedError says index was removed and when it comes back.
func removedError(index string) error {
	return fmt.Errorf("the %s index of this workspace was removed: it is built again when the workspace opens", index)
}

// Config configures a Handler. Every field but Regex, Symbols,
// Directories and Setup is required.
type Config struct {
	// Search holds the semantic indexes of the workspaces; the console
	// manages Root's.
	Search *llmsearch.Service
	// Root is the workspace the console runs in.
	Root workspaceapi.URI
	// Regex is Root's regex index; nil when Root keeps none.
	Regex RegexIndex
	// Symbols is Root's symbols index; nil when Root keeps none.
	Symbols SymbolsIndex
	// Directories are the indexes of directories outside the workspace;
	// nil leaves the directory group out.
	Directories *llmsearch.Directories
	// Setup sets up meaning search before a directory is indexed by
	// meaning.
	Setup semanticsetup.Setup
}

// RegexIndex is the trigram index of a workspace; *codesearch.Index is
// one.
type RegexIndex interface {
	Status() codesearch.Status
	Reindex() error
	Remove() error
}

// SymbolsIndex is the symbols index of a workspace; *symboldb.Parser is
// one.
type SymbolsIndex interface {
	Status() symboldb.Status
	Reindex(ctx context.Context, prog symboldb.Progress) error
	Remove(ctx context.Context) error
}

// Handler is the dispatcher for the `search` command.
type Handler struct {
	search  *llmsearch.Service
	root    workspaceapi.URI
	regex   RegexIndex
	symbols SymbolsIndex
	dirs    *llmsearch.Directories
	setup   semanticsetup.Setup
	man     textapi.CommandManual
}

var _ textapi.REPLHandler = (*Handler)(nil)

// New returns a Handler configured with cfg. It panics if a required
// field is missing.
func New(cfg Config) *Handler {
	if cfg.Search == nil || cfg.Root.String() == "" {
		panic("searchconsole: Config needs a search service and a root")
	}
	man := workspaceManual
	if cfg.Directories != nil {
		man = commandManual
	}
	return &Handler{
		search: cfg.Search, root: cfg.Root, regex: cfg.Regex, symbols: cfg.Symbols,
		dirs: cfg.Directories, setup: cfg.Setup, man: man,
	}
}

// HandleCommand satisfies repl.CommandHandler.
func (h *Handler) HandleCommand(
	ctx context.Context, cmd repl.Command, pw repl.ProgressWriter,
) (iterator.Iterator[component.Responsive], error) {
	args := cmd.Args
	if len(args) == 0 || args[0] == "help" {
		return h.Help(ctx, nil)
	}
	index, ok := findSubcommand(h.man, args[0])
	if !ok {
		if h.dirs != nil {
			return nil, fmt.Errorf("unknown index %q: want semantic, symbols, regex or directory", args[0])
		}
		return nil, fmt.Errorf("unknown index %q: want semantic, symbols or regex", args[0])
	}
	if len(args) == 1 {
		return h.Help(ctx, args)
	}
	if index.Name == directoryKind {
		return h.directory(ctx, args[1:], pw)
	}
	if _, ok := findSubcommand(index, args[1]); !ok || len(args) > 2 {
		return nil, fmt.Errorf("usage: %s %s %s", CommandName, index.Name, index.Synopsis)
	}
	switch index.Name {
	case semanticIndex:
		return h.semantic(ctx, args[1])
	case symbolsIndex:
		return h.symbolsAction(ctx, args[1], pw)
	default:
		return h.regexAction(args[1])
	}
}

// Complete satisfies repl.CommandHandler.
func (h *Handler) Complete(
	_ context.Context, _ string, args []string,
) (iterator.Iterator[string], error) {
	if len(args) > 2 && args[0] == directoryKind && h.dirs != nil {
		return h.completeDirectory(args[1], args[2:]), nil
	}
	man := h.man
	for _, arg := range args[:max(len(args)-1, 0)] {
		sub, ok := findSubcommand(man, arg)
		if !ok {
			return iterator.Empty[string](), nil
		}
		man = sub
	}
	var prefix string
	if len(args) > 0 {
		prefix = args[len(args)-1]
	}
	var names []string
	for _, c := range man.Commands {
		if strings.HasPrefix(c.Name, prefix) {
			names = append(names, c.Name)
		}
	}
	return iterator.FromSlice(names), nil
}

// Help satisfies textapi.REPLHandler. It renders the manual of the index
// or action args name, and the whole command's otherwise.
func (h *Handler) Help(
	_ context.Context, args []string,
) (iterator.Iterator[component.Responsive], error) {
	man, path := h.man, CommandName
	for _, arg := range args {
		sub, ok := findSubcommand(man, arg)
		if !ok {
			break
		}
		man, path = sub, path+" "+sub.Name
	}
	man.Name = path
	out := usageMarkdown(man)
	if path == CommandName {
		if h.dirs != nil {
			out += "\n### Examples\n\n" + examples
		} else {
			out += "\n### Examples\n\n" + workspaceExamples
		}
	}
	return markdownOutput(out), nil
}

func findSubcommand(man textapi.CommandManual, name string) (textapi.CommandManual, bool) {
	for _, c := range man.Commands {
		if c.Name == name {
			return c, true
		}
	}
	return textapi.CommandManual{}, false
}

func (h *Handler) semantic(ctx context.Context, action string) (iterator.Iterator[component.Responsive], error) {
	idx, ok := h.search.Index(h.root)
	if !ok {
		return nil, errNoSemanticIndex
	}
	switch action {
	case actionReindex:
		if err := idx.Reindex(); err != nil {
			return nil, fmt.Errorf("search semantic reindex: %w", err)
		}
		return markdownOutput("Rebuilding the semantic index of this workspace"), nil
	case actionRemove:
		if err := idx.Remove(ctx); err != nil {
			return nil, fmt.Errorf("search semantic remove: %w", err)
		}
		return markdownOutput(removedMarkdown(semanticIndex,
			"`searchsemantic` has no index to search")), nil
	}
	var b strings.Builder
	writeSemanticStatus(&b, "Semantic Index", "Files", "Stretches of code", idx.Status())
	return markdownOutput(b.String()), nil
}

func (h *Handler) symbolsAction(
	ctx context.Context, action string, pw repl.ProgressWriter,
) (iterator.Iterator[component.Responsive], error) {
	if h.symbols == nil {
		return nil, errNoSymbolsIndex
	}
	st := h.symbols.Status()
	if action == actionStatus {
		var b strings.Builder
		writeSymbolsStatus(&b, st)
		return markdownOutput(b.String()), nil
	}
	if st.Removed {
		return nil, removedError(symbolsIndex)
	}
	if action == actionRemove {
		if err := h.symbols.Remove(ctx); err != nil {
			return nil, fmt.Errorf("search symbols remove: %w", err)
		}
		return markdownOutput(removedMarkdown(symbolsIndex,
			"`searchfunc`, `searchvar` and `searchtype` parse the files they search, "+
				"and lookups by name scan the workspace")), nil
	}
	if pw == nil {
		pw = repl.NopProgressWriter()
	}
	err := h.symbols.Reindex(ctx, symboldb.REPLProgress(pw))
	if errors.Is(err, symboldb.ErrRemoved) {
		return nil, removedError(symbolsIndex)
	}
	if err != nil {
		return nil, fmt.Errorf("search symbols reindex: %w", err)
	}
	st = h.symbols.Status()
	return markdownOutput(fmt.Sprintf("Rebuilt the symbols index: %d %s in %d %s",
		st.Records, plural(st.Records, "symbol", "symbols"), st.Files, plural(st.Files, "file", "files"))), nil
}

func (h *Handler) regexAction(action string) (iterator.Iterator[component.Responsive], error) {
	if h.regex == nil {
		return nil, errNoRegexIndex
	}
	st := h.regex.Status()
	if action == actionStatus {
		var b strings.Builder
		writeRegexStatus(&b, st)
		return markdownOutput(b.String()), nil
	}
	if st.Removed {
		return nil, removedError(regexIndex)
	}
	if action == actionRemove {
		if err := h.regex.Remove(); err != nil {
			return nil, fmt.Errorf("search regex remove: %w", err)
		}
		return markdownOutput(removedMarkdown(regexIndex, "`searchregex` reads every file")), nil
	}
	err := h.regex.Reindex()
	if errors.Is(err, codesearch.ErrRemoved) {
		return nil, removedError(regexIndex)
	}
	if err != nil {
		return nil, fmt.Errorf("search regex reindex: %w", err)
	}
	return markdownOutput("Rebuilding the regex index of this workspace"), nil
}

// directoryArgs are the arguments of a directory action.
type directoryArgs struct {
	format string
	words  bool
	path   string
}

// parseDirectoryArgs reads the flags of action; the rest of args, joined
// with single spaces since the REPL splits a path with spaces, is the
// path.
func parseDirectoryArgs(action string, args []string) (directoryArgs, error) {
	var out directoryArgs
	var rest []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case len(rest) > 0:
			rest = append(rest, arg)
		case arg == flagWords && action == actionIndex:
			out.words = true
		case arg == flagFormat:
			if i+1 == len(args) {
				return out, fmt.Errorf("%s needs a format", flagFormat)
			}
			i++
			out.format = args[i]
		case strings.HasPrefix(arg, flagFormat+"="):
			out.format = strings.TrimPrefix(arg, flagFormat+"=")
		case strings.HasPrefix(arg, "--"):
			return out, fmt.Errorf("unknown flag %s", arg)
		default:
			rest = append(rest, arg)
		}
	}
	if len(rest) == 0 {
		return out, errors.New("missing <path>")
	}
	path := strings.Join(rest, " ")
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return out, err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) {
		return out, fmt.Errorf("%s is not an absolute path", path)
	}
	if fi, err := os.Stat(path); err != nil {
		return out, err
	} else if !fi.IsDir() {
		return out, fmt.Errorf("%s is not a directory", path)
	}
	out.path = filepath.Clean(path)
	return out, nil
}

func (h *Handler) directory(
	ctx context.Context, args []string, pw repl.ProgressWriter,
) (iterator.Iterator[component.Responsive], error) {
	action, ok := findSubcommand(directoryManual, args[0])
	if !ok {
		return nil, fmt.Errorf("usage: %s %s %s", CommandName, directoryKind, directoryManual.Synopsis)
	}
	if pw == nil {
		pw = repl.NopProgressWriter()
	}
	if action.Name == actionList {
		if len(args) > 1 {
			return nil, fmt.Errorf("usage: %s %s %s", CommandName, directoryKind, actionList)
		}
		return markdownOutput(h.listDirectories()), nil
	}
	da, err := parseDirectoryArgs(action.Name, args[1:])
	if err != nil {
		return nil, fmt.Errorf("%s %s %s: %w (usage: %s %s %s %s)", CommandName, directoryKind, action.Name, err,
			CommandName, directoryKind, action.Name, action.Synopsis)
	}
	dir, err := h.resolveDirectory(action.Name, da)
	if err != nil {
		return nil, err
	}
	f, _ := h.dirs.Format(dir.Format)
	prepare := func(ctx context.Context, pw repl.ProgressWriter) error {
		need, err := h.setup.Needs(ctx)
		if err != nil {
			return err
		}
		return h.setup.Run(ctx, need, pw)
	}
	switch action.Name {
	case actionIndex:
		if err := h.dirs.Index(ctx, dir, da.words, pw, prepare); err != nil {
			return nil, fmt.Errorf("search directory index %s: %w", dir.Path, err)
		}
		return markdownOutput(h.directorySummary("Built", dir, f)), nil
	case actionReindex:
		if err := h.dirs.Reindex(ctx, dir, pw, prepare); err != nil {
			return nil, fmt.Errorf("search directory reindex %s: %w", dir.Path, err)
		}
		return markdownOutput(h.directorySummary("Rebuilt", dir, f)), nil
	case actionRemove:
		if err := h.dirs.Remove(ctx, dir); err != nil {
			return nil, fmt.Errorf("search directory remove %s: %w", dir.Path, err)
		}
		return markdownOutput(fmt.Sprintf("Removed the index of `%s`. Searching it asks to index it again.",
			dir.Path)), nil
	}
	st, ok := h.dirs.Status(dir)
	if !ok {
		return nil, fmt.Errorf("`%s` has no open index: run `search directory index %s`", dir.Path, dir.Path)
	}
	_, many := f.Noun()
	var b strings.Builder
	writeSemanticStatus(&b, "Index of "+dir.Path, capitalize(many), "Passages", st)
	return markdownOutput(b.String()), nil
}

// resolveDirectory is the directory da names. Actions on a known directory
// take its format from the registry when da does not set one.
func (h *Handler) resolveDirectory(action string, da directoryArgs) (searchapi.Directory, error) {
	dir := searchapi.Directory{Path: da.path, Format: da.format}
	if dir.Format != "" {
		if _, ok := h.dirs.Format(dir.Format); !ok {
			return dir, fmt.Errorf("unknown format %q: want %s", dir.Format, strings.Join(h.dirs.FormatNames(), ", "))
		}
		return dir, nil
	}
	if action == actionIndex {
		dir.Format = llmsearch.CodeFormat(llmsearch.DefaultOptions()).Name()
		return dir, nil
	}
	var formats []string
	for _, info := range h.dirs.List() {
		if info.Directory.Path == da.path {
			formats = append(formats, info.Directory.Format)
		}
	}
	switch len(formats) {
	case 0:
		return dir, fmt.Errorf("`%s` has no index: run `search directory index %s`", da.path, da.path)
	case 1:
		dir.Format = formats[0]
		return dir, nil
	}
	return dir, fmt.Errorf("`%s` is indexed as %s: pick one with %s", da.path, strings.Join(formats, " and "), flagFormat)
}

// directorySummary says what dir's index holds after done.
func (h *Handler) directorySummary(done string, dir searchapi.Directory, f llmsearch.Format) string {
	st, _ := h.dirs.Status(dir)
	_, many := f.Noun()
	var b strings.Builder
	fmt.Fprintf(&b, "%s the index of `%s`, read as %s.\n\n", done, dir.Path, dir.Format)
	fmt.Fprintf(&b, "- **%s:** %d indexed, %d skipped, %d failed\n",
		capitalize(many), st.Files["done"], st.Files["skipped"], st.Files["failed"])
	fmt.Fprintf(&b, "- **Passages:** %d\n", st.Segments)
	if st.Vectors == 0 {
		b.WriteString("- **Vectors:** none, searched by words only\n")
	} else {
		fmt.Fprintf(&b, "- **Vectors:** %d\n", st.Vectors)
	}
	return b.String()
}

// listDirectories is the table of the known directories.
func (h *Handler) listDirectories() string {
	list := h.dirs.List()
	if len(list) == 0 {
		return "No directory is indexed. Run `search directory index <path>` to index one."
	}
	var b strings.Builder
	b.WriteString("| Directory | Path | Format | State | By | Documents | Pending |\n")
	b.WriteString("|---|---|---|---|---|---|---|\n")
	for _, info := range list {
		by := "meaning"
		if info.State.Words {
			by = "words"
		}
		title := info.Directory.Title
		if title == "" {
			title = filepath.Base(info.Directory.Path)
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s | %s | %s | %d | %d |\n", title, info.Directory.Path,
			info.Directory.Format, directoryState(info.State), by,
			info.Status.Files["done"], info.Status.Files["pending"])
	}
	return b.String()
}

func directoryState(st llmsearch.DirectoryState) string {
	switch {
	case st.Building:
		return "indexing"
	case st.Declined:
		return "never indexed"
	case st.Postponed:
		return "postponed"
	case st.NeedsBuild:
		return "needs a build"
	case st.Open:
		return "indexed"
	}
	return "not indexed"
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// completeDirectory offers the directory actions' flags and format names
// after action; args are the ones after it.
func (h *Handler) completeDirectory(action string, args []string) iterator.Iterator[string] {
	prefix := args[len(args)-1]
	var names []string
	switch {
	case len(args) > 1 && args[len(args)-2] == flagFormat:
		names = h.dirs.FormatNames()
	case strings.HasPrefix(prefix, "-") && action != actionList:
		names = []string{flagFormat}
		if action == actionIndex {
			names = append(names, flagWords)
		}
	}
	var out []string
	for _, n := range names {
		if strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	}
	return iterator.FromSlice(out)
}

// removedMarkdown says index was removed, what searches do meanwhile, and
// how to keep it off.
func removedMarkdown(index, meanwhile string) string {
	return fmt.Sprintf("Removed the %s index of this workspace. Until the workspace opens again, %s. "+
		"To keep it from being built again, turn off `search.%s_enabled`.", index, meanwhile, index)
}

// writeSemanticStatus writes st under heading, counting documents and
// passages in their words.
func writeSemanticStatus(b *strings.Builder, heading, documents, passages string, st llmsearch.Status) {
	fmt.Fprintf(b, "## %s\n\n", heading)
	if !st.Loaded {
		b.WriteString("- **Index:** loading\n")
		return
	}
	fmt.Fprintf(b, "- **%s:** %d indexed, %d pending, %d skipped, %d failed\n",
		documents, st.Files["done"], st.Files["pending"], st.Files["skipped"], st.Files["failed"])
	fmt.Fprintf(b, "- **%s:** %d\n", passages, st.Segments)
	if st.VectorSource == "" {
		fmt.Fprintf(b, "- **Vectors:** none, keyword search only\n")
	} else {
		fmt.Fprintf(b, "- **Vectors:** %d, made with `%s`\n", st.Vectors, st.VectorSource)
	}
	if st.Fingerprint != "" {
		fmt.Fprintf(b, "- **Fingerprint:** `%s`\n", st.Fingerprint)
	}
	encoder := st.Encoder
	if encoder == "" {
		encoder = "not used yet"
	}
	fmt.Fprintf(b, "- **Query encoder:** %s\n", encoder)
	if !st.Scanned {
		b.WriteString("- **Scan:** in progress\n")
	}
	if st.Stalled != "" {
		fmt.Fprintf(b, "- **Stalled:** %s\n", st.Stalled)
	}
	if st.Waiting != "" {
		fmt.Fprintf(b, "- **Waiting for a build:** %s\n", st.Waiting)
	}
	writeCounts(b, "Files left out", st.Skipped)
	writeCounts(b, "Folders left out", st.SkippedFolders)
}

func writeSymbolsStatus(b *strings.Builder, st symboldb.Status) {
	b.WriteString("## Symbols Index\n\n")
	switch {
	case st.Removed:
		b.WriteString("- **Index:** removed: `searchfunc`, `searchvar` and `searchtype` parse the files " +
			"they search, and lookups by name scan the workspace, until the workspace opens again\n")
		return
	case !st.Loaded:
		b.WriteString("- **Index:** loading\n")
		return
	}
	fmt.Fprintf(b, "- **Files:** %d, %d pending\n", st.Files, st.Pending)
	fmt.Fprintf(b, "- **Symbols:** %d\n", st.Records)
	if !st.Scanned {
		b.WriteString("- **Scan:** in progress\n")
	}
	if st.Err != "" {
		fmt.Fprintf(b, "- **Error:** %s\n", st.Err)
	}
	writeCounts(b, "Files without symbols", st.Skipped)
	langs := slices.Sorted(maps.Keys(st.Grammars))
	var installed, missing []string
	for _, lang := range langs {
		if fp := st.Grammars[lang]; fp != "" {
			installed = append(installed, fmt.Sprintf("- %s: `%s`", lang, fp))
		} else {
			missing = append(missing, lang)
		}
	}
	if len(installed) > 0 {
		fmt.Fprintf(b, "\n### Grammars\n\n%s\n", strings.Join(installed, "\n"))
	}
	if len(missing) > 0 {
		fmt.Fprintf(b, "\n**No grammar installed:** %s\n", strings.Join(missing, ", "))
	}
}

func writeRegexStatus(b *strings.Builder, st codesearch.Status) {
	b.WriteString("## Regex Index\n\n")
	switch {
	case st.Removed:
		b.WriteString("- **Index:** removed: `searchregex` reads every file until the workspace opens again\n")
		return
	case st.Ready:
		fmt.Fprintf(b, "- **Files:** %d indexed, %d changed since the index was built\n", st.Files, st.Changed)
	case !st.Building && st.Err == "":
		b.WriteString("- **Index:** loading\n")
	}
	if st.Building {
		b.WriteString("- **Build:** in progress\n")
	}
	if st.Err != "" {
		fmt.Fprintf(b, "- **Error:** %s\n", st.Err)
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func writeCounts(b *strings.Builder, title string, counts map[string]int) {
	if len(counts) == 0 {
		return
	}
	fmt.Fprintf(b, "\n### %s\n\n", title)
	for _, reason := range slices.Sorted(maps.Keys(counts)) {
		fmt.Fprintf(b, "- %s: %d\n", reason, counts[reason])
	}
}

func usageMarkdown(man textapi.CommandManual) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## `%s`\n\n", man.Name)
	if man.Summary != "" {
		fmt.Fprintf(&b, "%s\n\n", man.Summary)
	}
	if man.Synopsis != "" {
		fmt.Fprintf(&b, "**Usage:** `%s %s`\n\n", man.Name, man.Synopsis)
	}
	if len(man.Commands) > 0 {
		b.WriteString("### Subcommands\n\n")
		for _, c := range man.Commands {
			invocation := c.Name
			if c.Synopsis != "" {
				invocation = c.Name + " " + c.Synopsis
			}
			fmt.Fprintf(&b, "- `%s`\n  %s\n", invocation, c.Summary)
		}
	}
	return b.String()
}

func markdownOutput(content string) iterator.Iterator[component.Responsive] {
	md, err := markdown.New(content)
	if err != nil {
		r := component.NewResponsiveString(content, component.StringResponsiveConfig{})
		return iterator.FromSlice([]component.Responsive{r})
	}
	return iterator.FromSlice([]component.Responsive{md})
}
