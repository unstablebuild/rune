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

package ide

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/ide/semanticsetup"
	"unstable.build/rune/internal/llm/llmsearch"
)

// The options of the directory prompt.
const (
	dirMeaningOpt = "   By meaning   "
	dirWordsOpt   = "   Words only   "
	dirNotNowOpt  = "   Not now   "
	dirNeverOpt   = "   Never   "
)

// directoryGate answers searches of directories outside the workspaces.
// A directory whose format asks is indexed only once the user agrees: the
// first search of it prompts, and the agreed build runs in the console,
// which shows its progress. Searches wait for the user's answer and the
// build. A directory whose format does not ask is searched at once, from
// what its index has read so far.
type directoryGate struct {
	dirs *llmsearch.Directories
	// setup is what meaning search is set up with now.
	setup func() semanticsetup.Setup
	// resolve resolves the model of a request, as workspace searches do.
	resolve  func(context.Context, searchapi.SemanticRequest) (searchapi.SemanticRequest, error)
	schedule func(func()) bool
	// prompt and console run on the event loop: console runs a line in the
	// focused workspace's console.
	prompt  func(msg string, opts []string, keys []term.KeyComb, h handler.PromptHandler)
	console func(line string) error
	notify  browserapi.Notifications
}

// SearchDirectory answers req from dir's index. It returns
// searchapi.ErrUnsupported for a path that is not an absolute directory or
// a format the directories do not read, and searchapi.ErrNoIndex when the
// user did not have dir indexed. It returns ctx.Err() when ctx ends
// first, leaving a build to go on.
func (g *directoryGate) SearchDirectory(
	ctx context.Context, dir searchapi.Directory, req searchapi.SemanticRequest,
) (iterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error) {
	none := searchapi.SemanticStatus{}
	f, err := g.validate(&dir)
	if err != nil {
		return nil, none, err
	}
	if req, err = g.resolve(ctx, req); err != nil {
		return nil, none, err
	}
	if !f.Ask() {
		if err := g.dirs.Enable(ctx, dir); err != nil {
			return nil, none, err
		}
		return g.search(ctx, dir, req)
	}
	st := g.dirs.State(dir)
	switch {
	case st.Open && !st.NeedsBuild && !st.Building:
		return g.search(ctx, dir, req)
	case st.Declined || st.Postponed:
		return g.search(ctx, dir, req)
	}
	if g.dirs.Request(dir) {
		g.ask(ctx, dir, f, st)
	}
	if err := g.dirs.Wait(ctx, dir); err != nil {
		return nil, none, err
	}
	return g.search(ctx, dir, req)
}

// validate cleans dir and returns its format.
func (g *directoryGate) validate(dir *searchapi.Directory) (llmsearch.Format, error) {
	if !filepath.IsAbs(dir.Path) {
		return nil, fmt.Errorf("directory %q is not absolute: %w", dir.Path, searchapi.ErrUnsupported)
	}
	if fi, err := os.Stat(dir.Path); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("%q is not a directory: %w", dir.Path, searchapi.ErrUnsupported)
	}
	f, ok := g.dirs.Format(dir.Format)
	if !ok {
		return nil, fmt.Errorf("unknown directory format %q: %w", dir.Format, searchapi.ErrUnsupported)
	}
	dir.Path, dir.Format = filepath.Clean(dir.Path), f.Name()
	return f, nil
}

func (g *directoryGate) search(
	ctx context.Context, dir searchapi.Directory, req searchapi.SemanticRequest,
) (iterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error) {
	it, st, err := g.dirs.Search(ctx, dir, req)
	if errors.Is(err, llmsearch.ErrNoIndex) {
		return nil, st, fmt.Errorf("%s is not indexed: %w", dir.Path, searchapi.ErrNoIndex)
	}
	return it, st, err
}

// ask prompts the user whether to index dir, which was in state st, and
// ends the request however they answer.
func (g *directoryGate) ask(ctx context.Context, dir searchapi.Directory, f llmsearch.Format, st llmsearch.DirectoryState) {
	msg, opts, keys := g.question(ctx, dir, f, st)
	var claimed atomic.Bool
	decline := func(forever bool) {
		if err := g.dirs.Decline(context.Background(), dir, forever); err != nil {
			_, _ = g.notify.Notify(browserapi.LevelError, "%v", err)
		}
	}
	index := func(words bool) {
		line := g.indexLine(dir, words)
		if err := g.console(line); err != nil {
			decline(false)
			_, _ = g.notify.Notify(browserapi.LevelError, "Could not index %s: %v", dir.Path, err)
		}
	}
	scheduled := g.schedule(func() {
		g.prompt(msg, opts, keys, handler.FuncPromptHandler(func(_ int, opt string) {
			if !claimed.CompareAndSwap(false, true) {
				return
			}
			switch opt {
			case dirMeaningOpt:
				index(st.Words)
			case dirWordsOpt:
				index(true)
			case dirNeverOpt:
				decline(true)
			default:
				decline(false)
			}
		}, func() error {
			if claimed.CompareAndSwap(false, true) {
				decline(false)
			}
			return nil
		}))
	})
	if !scheduled {
		decline(false)
	}
}

// question is the prompt for dir in state st, its options and their keys.
func (g *directoryGate) question(
	ctx context.Context, dir searchapi.Directory, f llmsearch.Format, st llmsearch.DirectoryState,
) (string, []string, []term.KeyComb) {
	title := dir.Title
	if title == "" {
		title = filepath.Base(dir.Path)
	}
	if st.Open {
		opts := []string{dirMeaningOpt, dirNotNowOpt, dirNeverOpt}
		keys := []term.KeyComb{{Ch: 'y'}, {Ch: 'n'}, {Ch: 'v'}}
		status, _ := g.dirs.Status(dir)
		if status.Rebuild {
			return fmt.Sprintf("Rebuild the index of **%s** for the new embedding model?", title), opts, keys
		}
		return fmt.Sprintf("Finish indexing **%s**? %s left.", title,
			countNoun(f, status.Files["pending"], "is", "are")), opts, keys
	}
	n, err := g.dirs.Preview(ctx, dir)
	if err != nil {
		slog.Warn("preview a directory to index", "path", dir.Path, "error", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Make **%s** searchable? Rune will index %s in `%s`.", title, countNoun(f, n, "", ""), dir.Path)
	setup := g.setup()
	if need, err := setup.Needs(ctx); err == nil && need.Any() {
		fmt.Fprintf(&b, " By meaning also needs %s; words only needs nothing more.",
			strings.Join(setup.Steps(need), " and "))
	}
	b.WriteString(" Progress is shown in the console.")
	return b.String(), []string{dirMeaningOpt, dirWordsOpt, dirNotNowOpt, dirNeverOpt},
		[]term.KeyComb{{Ch: 'y'}, {Ch: 'w'}, {Ch: 'n'}, {Ch: 'v'}}
}

// countNoun is "n documents" in f's words, followed by the verb for one or
// many when they are set.
func countNoun(f llmsearch.Format, n int, one, many string) string {
	singular, plural := f.Noun()
	noun, verb := plural, many
	if n == 1 {
		noun, verb = singular, one
	}
	return strings.TrimSpace(strconv.Itoa(n) + " " + noun + " " + verb)
}

// indexLine is the console line that indexes dir.
func (g *directoryGate) indexLine(dir searchapi.Directory, words bool) string {
	line := "search directory index --format " + dir.Format
	if words {
		line += " --words"
	}
	return line + " " + dir.Path
}
