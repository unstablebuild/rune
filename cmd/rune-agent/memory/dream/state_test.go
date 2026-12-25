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
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
)

func TestDreamState(t *testing.T) {
	t.Run("load returns empty state when not found", func(t *testing.T) {
		storage := &mockStorage{}
		store := newDreamState(storage)

		state, err := store.load(context.Background())
		require.NoError(t, err)
		assert.Equal(t, DreamState{}, state)
	})

	t.Run("the state from before exchange records is read once", func(t *testing.T) {
		storage := &mockStorage{data: make(map[string]any)}
		store := newDreamState(storage)
		ctx := context.Background()
		storage.data[dreamStateID] = &legacyDreamState{Dreamed: map[string]int64{"d1": 1, "d2": 3}}

		dreamed, err := store.loadLegacyDreamed(ctx)
		require.NoError(t, err)
		assert.Equal(t, map[string]int64{"d1": 1, "d2": 3}, dreamed)

		require.NoError(t, store.save(ctx, DreamState{RefinedAt: time.Unix(10, 0)}))
		dreamed, err = store.loadLegacyDreamed(ctx)
		require.NoError(t, err)
		assert.Empty(t, dreamed)
	})

	t.Run("no state has nothing from before exchange records", func(t *testing.T) {
		dreamed, err := newDreamState(&mockStorage{}).loadLegacyDreamed(context.Background())
		require.NoError(t, err)
		assert.Empty(t, dreamed)
	})

	t.Run("load propagates backend error", func(t *testing.T) {
		storage := &mockStorage{getErr: errors.New("db down")}
		store := newDreamState(storage)

		_, err := store.load(context.Background())
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "db down")
	})

	t.Run("save propagates backend error", func(t *testing.T) {
		storage := &mockStorage{setErr: errors.New("write fail")}
		store := newDreamState(storage)

		err := store.save(context.Background(), DreamState{})
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "write fail")
	})

	t.Run("RefinedAt round-trips through save and load", func(t *testing.T) {
		storage := &mockStorage{data: make(map[string]any)}
		store := newDreamState(storage)
		ctx := context.Background()

		at := time.Date(2026, 3, 4, 5, 6, 7, 8, time.UTC)
		require.NoError(t, store.save(ctx, DreamState{RefinedAt: at}))

		loaded, err := store.load(ctx)
		require.NoError(t, err)
		assert.True(t, at.Equal(loaded.RefinedAt))
	})
}

// mockStorage implements storageapi.Service for testing.
type mockStorage struct {
	data      map[string]any
	getErr    error
	setErr    error
	createErr error
	parts     map[string]*mockStorage
}

func (m *mockStorage) Create(_ context.Context, id string, doc any) error {
	if m.createErr != nil {
		return m.createErr
	}
	if m.data == nil {
		m.data = make(map[string]any)
	}
	if _, ok := m.data[id]; ok {
		return storageapi.ErrAlreadyExists
	}
	m.data[id] = doc
	return nil
}

func (m *mockStorage) Set(_ context.Context, id string, doc any) error {
	if m.setErr != nil {
		return m.setErr
	}
	if m.data == nil {
		m.data = make(map[string]any)
	}
	m.data[id] = doc
	return nil
}

func (m *mockStorage) Update(_ context.Context, _ string, _ []storageapi.Update, _ ...storageapi.Precondition) error {
	return nil
}

func (m *mockStorage) Get(_ context.Context, id string, doc any) error {
	if m.getErr != nil {
		return m.getErr
	}
	if m.data == nil {
		return storageapi.ErrNotFound
	}
	v, ok := m.data[id]
	if !ok {
		return storageapi.ErrNotFound
	}
	return copyDoc(v, doc)
}

// copyDoc decodes src into dst the way a storage backend would, so that a
// document read back into another type keeps only the fields both share.
func copyDoc(src, dst any) error {
	data, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func (m *mockStorage) Delete(_ context.Context, id string) error {
	if m.data != nil {
		delete(m.data, id)
	}
	return nil
}

func (m *mockStorage) List(_ context.Context, _ []storageapi.Filter) (storageapi.Iterator, error) {
	docs := make([]any, 0, len(m.data))
	for _, id := range slices.Sorted(maps.Keys(m.data)) {
		docs = append(docs, m.data[id])
	}
	return &mockDocIterator{docs: docs}, nil
}

type mockDocIterator struct {
	docs []any
}

func (it *mockDocIterator) HasNext() bool { return len(it.docs) > 0 }

func (it *mockDocIterator) NextTo(doc any) error {
	next := it.docs[0]
	it.docs = it.docs[1:]
	return copyDoc(next, doc)
}

func (it *mockDocIterator) Close() error { return nil }

func (m *mockStorage) Partition(name string) (storageapi.Service, error) {
	if m.parts == nil {
		m.parts = make(map[string]*mockStorage)
	}
	if part, ok := m.parts[name]; ok {
		return part, nil
	}
	part := &mockStorage{
		data:      make(map[string]any),
		getErr:    m.getErr,
		setErr:    m.setErr,
		createErr: m.createErr,
	}
	m.parts[name] = part
	return part, nil
}

func (m *mockStorage) Close() error { return nil }
