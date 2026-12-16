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

package agentshell

import (
	"context"
	"errors"
	"fmt"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
)

func (s *shell) handleTranscripts(
	ctx context.Context, args []string, pw repl.ProgressWriter,
) (iterator.Iterator[component.Responsive], error) {
	var opts dialoguemanager.BackfillOptions
	for _, arg := range args {
		if arg != "--rewrite" {
			return nil, fmt.Errorf("unknown argument: %s\nusage: transcripts [--rewrite]", arg)
		}
		opts.Rewrite = true
	}
	if pw != nil {
		opts.Progress = func(done, total int) {
			if total > 0 {
				pw.Progress(int64(done), int64(total), "conversations")
			}
		}
	}
	stats, err := dialoguemanager.BackfillTranscripts(ctx, s.store, opts)
	if errors.Is(err, dialoguemanager.ErrBackfillBusy) {
		return nil, errors.New("another Rune window is preparing transcripts; try again when it finishes")
	}
	if err != nil {
		return nil, err
	}
	return markdownOutput(fmt.Sprintf(
		"Prepared transcripts of **%d** conversations: %d written, %d unreadable, %d removed.\n",
		stats.Dialogues, stats.Written, stats.Failed, stats.Removed)), nil
}
