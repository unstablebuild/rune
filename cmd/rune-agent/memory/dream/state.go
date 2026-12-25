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

package dream

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
)

const dreamStateID = "dream-state"

// DreamState tracks when the dream phases ran. Which exchanges dream has
// processed is kept per dialogue by exchangeStore.
//
//nolint:revive // Preserved imported API name for compatibility and clarity.
type DreamState struct {
	// RefinedAt is when refine last started; the recall log entries since
	// are the evidence it has not read.
	RefinedAt time.Time
	// Consolidated is set once consolidation has gone through every
	// category; until then, ConsolidatedCategories are those it has.
	Consolidated           bool
	ConsolidatedCategories []string
}

// legacyDreamState is the dream state before exchanges were recorded, when
// Dreamed mapped each dreamed dialogue's ID to the version dreamed.
type legacyDreamState struct {
	Dreamed map[string]int64
}

type dreamStateStore struct {
	backend storageapi.Service
}

func newDreamState(backend storageapi.Service) *dreamStateStore {
	return &dreamStateStore{backend: backend}
}

func (s *dreamStateStore) load(ctx context.Context) (DreamState, error) {
	var state DreamState
	err := s.backend.Get(ctx, dreamStateID, &state)
	if errors.Is(err, storageapi.ErrNotFound) {
		return DreamState{}, nil
	}
	if err != nil {
		return DreamState{}, fmt.Errorf("load dream state: %w", err)
	}
	return state, nil
}

func (s *dreamStateStore) save(ctx context.Context, state DreamState) error {
	err := s.backend.Set(ctx, dreamStateID, &state)
	if err != nil {
		return fmt.Errorf("save dream state: %w", err)
	}
	return nil
}

// loadLegacyDreamed returns the Dreamed map a state saved before exchanges
// were recorded still holds; nil once a save has dropped it.
func (s *dreamStateStore) loadLegacyDreamed(ctx context.Context) (map[string]int64, error) {
	var legacy legacyDreamState
	err := s.backend.Get(ctx, dreamStateID, &legacy)
	if errors.Is(err, storageapi.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load dream state: %w", err)
	}
	return legacy.Dreamed, nil
}
