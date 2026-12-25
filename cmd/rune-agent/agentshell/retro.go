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
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/memory/dream"
	"unstable.build/rune/cmd/rune-agent/memory/dream/dreamcomponent"
	"unstable.build/rune/cmd/rune-agent/memory/retro"
)

// Retrospective opens the retrospective chat, whose first message is brief,
// with model, or the default chat model when model is empty.
type Retrospective func(ctx context.Context, brief, model string) error

// WithRetrospective lets `agent retro` open its chat through open.
func WithRetrospective(open Retrospective) Option {
	return func(s *shell) { s.retrospective = open }
}

const retroUsage = "usage: retro [--model MODEL]"

// parseRetroArgs returns the model the retro command's args name, or "".
func parseRetroArgs(args []string) (string, error) {
	model := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--model":
			if i+1 >= len(args) {
				return "", fmt.Errorf("--model requires a value")
			}
			i++
			model = args[i]
		default:
			return "", fmt.Errorf("unknown argument: %s\n%s", args[i], retroUsage)
		}
	}
	return model, nil
}

// handleRetro dreams, streaming its rows as `dream` does, then opens the
// retrospective chat with a brief of what was learned. A dream that fails
// opens no chat; failures on single conversations don't stop it.
func (s *shell) handleRetro(
	ctx context.Context, args []string, pw repl.ProgressWriter,
) (iterator.Iterator[component.Responsive], error) {
	if s.retrospective == nil {
		return nil, errors.New("retro is not available here")
	}
	model, err := parseRetroArgs(args)
	if err != nil {
		return nil, err
	}
	rows, err := s.dreamRows(ctx, dreamArgs{model: cmp.Or(model, s.dreamModelName())}, pw)
	if err != nil {
		return nil, err
	}
	opened := false
	return iterator.FromFunc(
		func(ctx context.Context) (component.Responsive, bool, error) {
			if opened {
				return nil, false, nil
			}
			if row, ok := rows.Next(ctx); ok {
				return row, true, nil
			}
			if err := rows.Err(); err != nil {
				return nil, false, err
			}
			opened = true
			if err := s.openRetrospective(ctx, model); err != nil {
				return nil, false, err
			}
			return dreamcomponent.New(dream.Progress{
				Type:    dream.ProgressNote,
				Message: "opened the retrospective",
			}), true, nil
		},
		rows.Close,
	), nil
}

func (s *shell) openRetrospective(ctx context.Context, model string) error {
	last, err := retro.LoadState(ctx, s.storage)
	if err != nil {
		return err
	}
	brief, err := retro.Brief(ctx, retro.BriefDeps{
		FS:       s.fs,
		Exec:     s.exec,
		Store:    s.store,
		Log:      s.recallLog,
		DataPath: s.memoryDataPath,
	}, last)
	if err != nil {
		return fmt.Errorf("retrospective brief: %w", err)
	}
	return s.retrospective(ctx, brief, model)
}
