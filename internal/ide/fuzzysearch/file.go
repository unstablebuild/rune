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

package fuzzysearch

import (
	"context"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	tconfig "unstable.build/rune/internal/config"
	"unstable.build/rune/internal/handler/finder"
	"unstable.build/rune/internal/workspace/walkdir"
)

const fileHistoryDocumentID = "extension-fuzzy-file-history"

var (
	fileDefaultHistoryKey = term.KeyComb{Ch: 'p', Mod: term.ModCtrl}
	cmdSearchFile         = textapi.CommandManual{
		Name: FileName,
		Summary: "Opens a new window to perform a fuzzy search for files in the workspace. " +
			"Results are sorted by match score in descending order. " +
			"Arrow keys and <ctrl-k>/<ctrl-j> scroll up and down and <enter> opens up the selected file in a new tab. " +
			"By default, a built-in implementation is used to scan for files in the workspace, but " +
			"for very large workspaces, a program like ripgrep or the silver searcher " +
			"can be used by setting search.file.command " +
			"or passing an argument (i.e. searchfile rg -l \"\"). To scroll back to previous searches, " +
			"press search.file.history_key. Ctrl-c can be used to cancel a scan in progress.",
		Synopsis: "[<command>]",
	}
)

func workspaceListFiles(cwd workspaceapi.FileSystem, ctx context.Context) (
	iterator.Iterator[string], error,
) {
	return walkdir.ListFiles(ctx, cwd, ".")
}

func fileResource(workspace workspaceapi.FileSystem, file string) (
	workspaceapi.URI, term.Coordinates, bool,
) {
	uri, err := workspace.URI(file)
	return uri, term.Coordinates{}, err == nil
}

func newFileHandler(
	ctx context.Context, cmd textapi.Command, cfg Config,
	invokeWindow browserapi.Window, c config.Config,
) (finder.RedispatchHandler, error) {
	cmdStr, err := c.GetString("command")
	if err != nil {
		if err != config.ErrNotFound {
			log.Printf("failed to load 'command' config: %v", err)
		}
	}
	historyKey, err := tconfig.GetKey(c, "history_key")
	if err != nil {
		if err != config.ErrNotFound {
			log.Printf("failed to load 'history_key' config: %v", err)
		}
		historyKey = fileDefaultHistoryKey
	}
	if len(cmd.Args) != 0 {
		cmdStr = strings.Join(cmd.Args, " ")
	}
	return finder.New(context.Background(), cfg.Clients, invokeWindow, c,
		cfg.Meta().Apply(historyKey), fileHistoryDocumentID, cmdStr,
		workspaceListFiles, fileResource)
}
