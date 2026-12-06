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

// Package fuzzysearch implements the searchfile, searchtext and searchast
// commands: fuzzy finders over the names of the workspace's files, their
// lines and the syntax nodes a tree-sitter query captures in them, each
// opened in a split under the window it is run from.
package fuzzysearch

import (
	"context"
	"sync"

	blueiterator "github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/pkgapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"unstable.build/rune/internal/handler/finder"
	"unstable.build/rune/internal/ide/keymeta"
)

// Names of the commands.
const (
	FileName = "searchfile"
	TextName = "searchtext"
	ASTName  = "searchast"
)

// PartitionName is the storage partition the finders keep their search
// history in: the one the fuzzy_search extension kept it in before Rune
// built its commands in, so that history carries over.
const PartitionName = "fuzzy_search"

// Config is what the commands work with. Every field is required.
type Config struct {
	// Clients are the finders'. Storage keeps their search history.
	Clients finder.Clients
	// Packages and Parser serve searchast, which runs the query files
	// that language packages ship.
	Packages pkgapi.Manager
	Parser   syntaxapi.Parser
	// Options returns the options of a command's finder when the command
	// runs, which key names: "file", "text" or "ast". It never returns
	// nil.
	Options func(key string) config.Config
	// Meta returns what <meta> stands for in the finders' key options.
	Meta func() keymeta.Meta
}

type newFinder func(
	ctx context.Context, cmd textapi.Command, cfg Config,
	invokeWindow browserapi.Window, opts config.Config,
) (finder.RedispatchHandler, error)

// command is what tells the commands apart.
type command struct {
	manual textapi.CommandManual
	// key names the command's options.
	key string
	new newFinder
}

var commands = []command{
	{manual: cmdSearchFile, key: "file", new: newFileHandler},
	{manual: cmdSearchText, key: "text", new: newLineHandler},
	{manual: cmdSearchSyntax, key: "ast", new: newSyntaxHandler},
}

// Manuals returns the manuals of the commands.
func Manuals() []textapi.CommandManual {
	out := make([]textapi.CommandManual, 0, len(commands))
	for _, c := range commands {
		out = append(out, c.manual)
	}
	return out
}

// Handler implements one of the commands as a text.CommandHandler. Run
// again while its finder is open, the command recalls the last search
// instead of opening another finder.
type Handler struct {
	cmd command
	cfg Config

	mu      sync.Mutex
	handler finder.RedispatchHandler
	window  browserapi.Window
}

// New returns the handler of the command name, one of FileName, TextName
// and ASTName. It panics on any other name.
func New(name string, cfg Config) *Handler {
	for _, c := range commands {
		if c.manual.Name == name {
			return &Handler{cmd: c, cfg: cfg}
		}
	}
	panic("fuzzysearch: unknown command " + name)
}

// HandleCommand opens the finder in a split under cmd.Window.
func (h *Handler) HandleCommand(ctx context.Context, cmd textapi.Command) error {
	h.mu.Lock()
	if h.window != nil {
		handler := h.handler
		h.mu.Unlock()
		return handler.Redispatch(ctx, cmd)
	}
	h.mu.Unlock()

	handler, err := h.cmd.new(ctx, cmd, h.cfg, cmd.Window, h.cfg.Options(h.cmd.key))
	if err != nil {
		return err
	}
	cleaningHandler := browserapi.FuncHandler(handler, func() error {
		h.mu.Lock()
		h.window = nil
		h.handler = nil
		h.mu.Unlock()
		return handler.Close()
	})
	win, err := h.cfg.Clients.WindowManager.Split(browserapi.OrientationBottom, cmd.Window, cleaningHandler)
	if err != nil {
		return err
	}

	h.mu.Lock()
	h.handler = handler
	h.window = win
	h.mu.Unlock()
	return nil
}

// Complete offers nothing.
func (h *Handler) Complete(context.Context, textapi.Command) (
	blueiterator.Iterator[string], string, error,
) {
	return blueiterator.FromSlice[string](nil), "", nil
}
