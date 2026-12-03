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

package writeasync

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/retry"
	"unstable.build/rune/internal/debug"
)

type testDoc struct {
	V       string
	Version int64
}

// recordedStorage records the writes made to it, in any of its partitions,
// in the order they reach it, and holds them while held is set until release
// is closed. A write whose ctx is done fails.
type recordedStorage struct {
	storageapi.Service
	// path is the partitions nested to reach this one, each followed by /.
	path string
	*record
}

type record struct {
	mu      sync.Mutex
	writes  []string
	held    atomic.Bool
	release chan struct{}
}

func newRecordedStorage() *recordedStorage {
	return &recordedStorage{
		Service: storagestub.NewInMemoryService(),
		record:  &record{release: make(chan struct{})},
	}
}

func (s *recordedStorage) reach(ctx context.Context, op, id string) error {
	if s.held.Load() {
		<-s.release
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes = append(s.writes, op+" "+s.path+id)
	return nil
}

func (s *recordedStorage) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.writes...)
}

func (s *recordedStorage) Set(ctx context.Context, id string, doc any) error {
	if err := s.reach(ctx, "set", id); err != nil {
		return err
	}
	return s.Service.Set(ctx, id, doc)
}

func (s *recordedStorage) Update(
	ctx context.Context, id string, updates []storageapi.Update,
	preconds ...storageapi.Precondition,
) error {
	if err := s.reach(ctx, "update", id); err != nil {
		return err
	}
	return s.Service.Update(ctx, id, updates, preconds...)
}

func (s *recordedStorage) Delete(ctx context.Context, id string) error {
	if err := s.reach(ctx, "delete", id); err != nil {
		return err
	}
	return s.Service.Delete(ctx, id)
}

func (s *recordedStorage) Partition(name string) (storageapi.Service, error) {
	p, err := s.Service.Partition(name)
	if err != nil {
		return nil, err
	}
	return &recordedStorage{Service: p, path: s.path + name + "/", record: s.record}, nil
}

func (s *recordedStorage) Close() error {
	s.mu.Lock()
	s.writes = append(s.writes, "close "+s.path)
	s.mu.Unlock()
	return s.Service.Close()
}

func partition(svc storageapi.Service, name string) storageapi.Service {
	if name == "" {
		return svc
	}
	return storageapi.WithPartition(svc, name)
}

// within reports whether fn returns within a second.
func within(fn func()) bool {
	done := make(chan struct{})
	go debug.CapturePanicReport(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
		return true
	case <-time.After(time.Second):
		return false
	}
}

// waiting starts fn and reports whether it is still running a little later,
// and returns what waits for it to return.
func waiting(fn func()) (bool, func()) {
	done := make(chan struct{})
	go debug.CapturePanicReport(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
		return false, func() {}
	case <-time.After(50 * time.Millisecond):
		return true, func() { <-done }
	}
}

// waitAll waits for every write made to svc so far.
func waitAll(t *testing.T, svc storageapi.Service) {
	t.Helper()
	it, err := svc.List(context.Background(), nil)
	require.NoError(t, err)
	require.NoError(t, it.Close())
}

func get(svc storageapi.Service, id string) (*testDoc, error) {
	var doc testDoc
	if err := svc.Get(context.Background(), id, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func setV(v string) func() ([]storageapi.Update, []storageapi.Precondition) {
	return func() ([]storageapi.Update, []storageapi.Precondition) {
		return []storageapi.Update{{FieldPath: []string{"V"}, Value: v}}, nil
	}
}

func TestServiceWritesBehindTheCaller(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name      string
		partition string
		seed      *testDoc
		write     func(svc storageapi.Service) error
		want      *testDoc
	}{
		{
			name:  "a set",
			write: func(svc storageapi.Service) error { return svc.Set(ctx, "a", testDoc{V: "1"}) },
			want:  &testDoc{V: "1"},
		},
		{
			name:  "a delete",
			seed:  &testDoc{V: "0"},
			write: func(svc storageapi.Service) error { return svc.Delete(ctx, "a") },
		},
		{
			name: "an update",
			seed: &testDoc{V: "0"},
			write: func(svc storageapi.Service) error {
				return svc.Update(ctx, "a", []storageapi.Update{{FieldPath: []string{"V"}, Value: "1"}})
			},
			want: &testDoc{V: "1"},
		},
		{
			name: "a consistent update",
			seed: &testDoc{V: "0", Version: 1},
			write: func(svc storageapi.Service) error {
				var doc testDoc
				return ConsistentUpdate(ctx, svc, "a", &doc, retry.DefaultStrategy,
					func() ([]storageapi.Update, []storageapi.Precondition) {
						return []storageapi.Update{
							{FieldPath: []string{"V"}, Value: doc.V + "1"},
							{FieldPath: []string{"Version"}, Value: doc.Version + 1},
						}, []storageapi.Precondition{
							{FieldPath: []string{"Version"}, Value: doc.Version},
						}
					})
			},
			want: &testDoc{V: "01", Version: 2},
		},
		{
			name:      "a set in a partition",
			partition: "p",
			write:     func(svc storageapi.Service) error { return svc.Set(ctx, "a", testDoc{V: "1"}) },
			want:      &testDoc{V: "1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inner := newRecordedStorage()
			if tt.seed != nil {
				require.NoError(t, partition(inner, tt.partition).Set(ctx, "a", *tt.seed))
			}
			svc := New(inner)
			inner.held.Store(true)
			defer close(inner.release)

			written := partition(svc, tt.partition)
			var err error
			require.True(t, within(func() { err = tt.write(written) }),
				"the write waited for the storage")
			require.NoError(t, err)
			assert.True(t, within(func() { _, _ = get(written, "b") }),
				"a read of another document waited for the write")
			other := partition(svc, "other")
			assert.True(t, within(func() { _, _ = get(other, "a") }),
				"a read of the document of another partition waited for the write")

			var got *testDoc
			blocked, wait := waiting(func() { got, err = get(written, "a") })
			assert.True(t, blocked, "the read did not wait for the write")
			inner.held.Store(false)
			inner.release <- struct{}{}
			wait()
			if tt.want == nil {
				assert.ErrorIs(t, err, storageapi.ErrNotFound)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestServiceReportsWhatTellsTheCaller(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		op   func(svc storageapi.Service) error
		want error
	}{
		{
			name: "a create of the document being set",
			op:   func(svc storageapi.Service) error { return svc.Create(ctx, "a", testDoc{V: "2"}) },
			want: storageapi.ErrAlreadyExists,
		},
		{
			name: "an update conditioned on what is being overwritten",
			op: func(svc storageapi.Service) error {
				return svc.Update(ctx, "a",
					[]storageapi.Update{{FieldPath: []string{"V"}, Value: "2"}},
					storageapi.Precondition{FieldPath: []string{"Version"}, Value: int64(0)})
			},
			want: storageapi.ErrPreconditionFailed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inner := newRecordedStorage()
			svc := New(inner)
			inner.held.Store(true)
			require.NoError(t, svc.Set(ctx, "a", testDoc{V: "1", Version: 1}))

			var err error
			blocked, wait := waiting(func() { err = tt.op(svc) })
			assert.True(t, blocked, "it did not wait for the write before it")
			inner.held.Store(false)
			close(inner.release)
			wait()
			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func TestServiceWritesInTheOrderMade(t *testing.T) {
	ctx := context.Background()
	set := func(path, v string) func(storageapi.Service) {
		return func(svc storageapi.Service) {
			p, id := "", path
			if len(path) > 2 && path[1] == '/' {
				p, id = path[:1], path[2:]
			}
			_ = partition(svc, p).Set(ctx, id, testDoc{V: v})
		}
	}
	tests := []struct {
		name   string
		writes []func(storageapi.Service)
		want   []string
		docs   map[string]*testDoc
	}{
		{
			name:   "a set overwritten while it waits",
			writes: []func(storageapi.Service){set("a", "1"), set("a", "2")},
			want:   []string{"set blocker", "set a"},
			docs:   map[string]*testDoc{"a": {V: "2"}},
		},
		{
			name: "a set deleted while it waits",
			writes: []func(storageapi.Service){
				set("a", "1"), set("b", "1"),
				func(svc storageapi.Service) { _ = svc.Delete(ctx, "a") },
			},
			want: []string{"set blocker", "set b", "delete a"},
			docs: map[string]*testDoc{"a": nil, "b": {V: "1"}},
		},
		{
			name: "a set merged into before it is overwritten",
			writes: []func(storageapi.Service){
				set("a", "1"),
				func(svc storageapi.Service) {
					_ = ConsistentUpdate(ctx, svc, "a", &testDoc{}, retry.DefaultStrategy, setV("2"))
				},
				set("a", "3"),
			},
			want: []string{"set blocker", "set a", "update a", "set a"},
			docs: map[string]*testDoc{"a": {V: "3"}},
		},
		{
			name: "updates",
			writes: []func(storageapi.Service){
				set("a", "0"),
				func(svc storageapi.Service) {
					_ = svc.Update(ctx, "a", []storageapi.Update{{FieldPath: []string{"V"}, Value: "1"}})
				},
				func(svc storageapi.Service) {
					_ = svc.Update(ctx, "a", []storageapi.Update{{FieldPath: []string{"V"}, Value: "2"}})
				},
			},
			want: []string{"set blocker", "set a", "update a", "update a"},
			docs: map[string]*testDoc{"a": {V: "2"}},
		},
		{
			name:   "the same document in two partitions",
			writes: []func(storageapi.Service){set("p/a", "1"), set("q/a", "2")},
			want:   []string{"set blocker", "set p/a", "set q/a"},
			docs:   map[string]*testDoc{"p/a": {V: "1"}, "q/a": {V: "2"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inner := newRecordedStorage()
			svc := New(inner)
			inner.held.Store(true)
			set("blocker", "")(svc)
			for _, write := range tt.writes {
				write(svc)
			}
			inner.held.Store(false)
			close(inner.release)
			waitAll(t, svc)

			assert.Equal(t, tt.want, inner.recorded())
			for path, want := range tt.docs {
				p, id := "", path
				if len(path) > 2 && path[1] == '/' {
					p, id = path[:1], path[2:]
				}
				got, err := get(partition(svc, p), id)
				if want == nil {
					assert.ErrorIs(t, err, storageapi.ErrNotFound, path)
					continue
				}
				require.NoError(t, err, path)
				assert.Equal(t, want, got, path)
			}
		})
	}
}

func TestServiceWaitsForTheWritesToItsDocuments(t *testing.T) {
	list := func(svc storageapi.Service) error {
		it, err := svc.List(context.Background(), nil)
		if err != nil {
			return err
		}
		return it.Close()
	}
	closeIt := func(svc storageapi.Service) error { return svc.Close() }
	tests := []struct {
		name string
		// on is the partition op is called on, nested names joined by /.
		on   string
		op   func(svc storageapi.Service) error
		wait bool
		want []string
	}{
		{name: "a list", op: list, wait: true, want: []string{"set p/q/a"}},
		{name: "a close", op: closeIt, wait: true, want: []string{"set p/q/a", "close "}},
		{name: "a list of the partition", on: "p/q", op: list, wait: true, want: []string{"set p/q/a"}},
		{name: "a list of a partition nesting it", on: "p", op: list, wait: true, want: []string{"set p/q/a"}},
		{name: "a list of another partition", on: "q", op: list, want: []string{"set p/q/a"}},
		{name: "a close of another partition", on: "p/r", op: closeIt, want: []string{"close p/r/", "set p/q/a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inner := newRecordedStorage()
			svc := New(inner)
			on := svc
			if tt.on != "" {
				for _, name := range strings.Split(tt.on, "/") {
					on = partition(on, name)
				}
			}
			inner.held.Store(true)
			require.NoError(t, partition(partition(svc, "p"), "q").
				Set(context.Background(), "a", testDoc{}))

			var err error
			blocked, wait := waiting(func() { err = tt.op(on) })
			assert.Equal(t, tt.wait, blocked, "whether it waited for the write")
			inner.held.Store(false)
			close(inner.release)
			wait()
			require.NoError(t, err)
			waitAll(t, svc)
			assert.Equal(t, tt.want, inner.recorded())
		})
	}
}

func TestServiceWritesOutlastTheContextTheyWereMadeWith(t *testing.T) {
	tests := []struct {
		name string
		ctx  func() context.Context
	}{
		{
			name: "canceled",
			ctx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
		},
		{
			name: "past its deadline before the write starts",
			ctx: func() context.Context {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
				time.AfterFunc(time.Second, cancel)
				return ctx
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inner := newRecordedStorage()
			svc := New(inner)
			inner.held.Store(true)
			require.NoError(t, svc.Set(context.Background(), "blocker", testDoc{}))
			ctx := tt.ctx()
			require.NoError(t, svc.Set(ctx, "a", testDoc{V: "1"}))
			<-ctx.Done()
			inner.held.Store(false)
			close(inner.release)

			got, err := get(svc, "a")
			require.NoError(t, err)
			assert.Equal(t, &testDoc{V: "1"}, got)
		})
	}
}

func TestConsistentUpdateOfAnotherService(t *testing.T) {
	err := ConsistentUpdate(context.Background(), storagestub.NewInMemoryService(), "a",
		&testDoc{}, retry.DefaultStrategy, setV("1"))
	assert.True(t, errors.Is(err, storageapi.ErrNotFound), "got %v", err)
}
