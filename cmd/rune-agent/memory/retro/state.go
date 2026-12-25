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

// Package retro runs Rune Agent's retrospective: a chat in which the user
// reviews what Rune Agent learned since the last one and corrects it.
package retro

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
)

const stateID = "retro-state"

// State is when the last retrospective finished, and the memory module's
// commit then. The zero State is that of no retrospective yet.
type State struct {
	LastAt     time.Time
	LastCommit string
}

// LoadState returns the State kept in storage.
func LoadState(ctx context.Context, storage storageapi.Service) (State, error) {
	var s State
	err := storage.Get(ctx, stateID, &s)
	if errors.Is(err, storageapi.ErrNotFound) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("load retrospective state: %w", err)
	}
	return s, nil
}

func saveState(ctx context.Context, storage storageapi.Service, s State) error {
	if err := storage.Set(ctx, stateID, &s); err != nil {
		return fmt.Errorf("save retrospective state: %w", err)
	}
	return nil
}
