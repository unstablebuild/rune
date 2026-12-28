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

package dialoguemanager

import (
	"context"
	"fmt"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
)

// PrivateStore returns s with every dialogue created in it private. Whatever
// runs on it, such as an agent and the sub-agents it spawns, leaves nothing for
// later work to learn from.
func PrivateStore(s Store) Store {
	return privateStore{Store: s}
}

type privateStore struct {
	Store
}

// IsPrivate reports whether s makes every dialogue created in it private,
// as PrivateStore does, so that a dialogue not created yet is known to be.
func IsPrivate(s Store) bool {
	for {
		switch w := s.(type) {
		case privateStore:
			return true
		case sharedStore:
			s = w.Store
		default:
			return false
		}
	}
}

func (s privateStore) Create(ctx context.Context, d Dialogue) error {
	d.Private = true
	return s.Store.Create(ctx, d)
}

// SharedStore returns s without its private dialogues: they are not listed,
// and getting one fails as if it were not there. Read history through it for
// anything but showing it to the user.
func SharedStore(s Store) Store {
	return sharedStore{Store: s}
}

type sharedStore struct {
	Store
}

func (s sharedStore) Get(ctx context.Context, id string) (Dialogue, error) {
	d, err := s.Store.Get(ctx, id)
	if err == nil && d.Private {
		return Dialogue{}, fmt.Errorf("dialogue %q: %w", id, storageapi.ErrNotFound)
	}
	return d, err
}

func (s sharedStore) List(ctx context.Context) (iterator.Iterator[DialogueHeader], error) {
	it, err := s.Store.List(ctx)
	if err != nil {
		return nil, err
	}
	headers, err := iterator.ToSlice(ctx, it)
	if err != nil {
		return nil, fmt.Errorf("list dialogues: %w", err)
	}
	shared := make([]DialogueHeader, 0, len(headers))
	for _, h := range headers {
		if !h.Private {
			shared = append(shared, h)
		}
	}
	return iterator.FromSlice(shared), nil
}
