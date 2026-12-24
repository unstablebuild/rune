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

// Package writeasync wraps a storageapi.Service so that its writes are made
// behind the caller, for callers that cannot wait for a storage that another
// process may lead, such as the event loop.
package writeasync

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	logd "github.com/ernestrc/logd-go/logging"
	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/retry"
	"unstable.build/rune/internal/debug"
)

// New returns svc with its Set, Delete and Update without preconditions made
// behind the caller, as is ConsistentUpdate when given it: they return nil at
// once and run later, one at a time, in the order they were made, and what
// svc refuses is logged. The doc and updates given to a write must not change
// after it returns. A write runs without the cancelation of its ctx, and with
// as long as the deadline of its ctx had left, counted from when it starts. A
// Set or Delete drops the Set or Delete of the same document still waiting
// to run, as it would overwrite it.
//
// Get waits for the writes made before it to the document it reads, and List
// and Close for those made before them to the documents of the service they
// are called on, those of its partitions included. Create and Update with
// preconditions, whose result tells the caller something, wait for the
// writes made before them to their document and report what svc returns.
// The partitions of the returned service share its writes. Closing it closes
// svc.
func New(svc storageapi.Service) storageapi.Service {
	return &service{svc: svc, writes: new(queue)}
}

// ConsistentUpdate is storageapi.ConsistentUpdate, made behind the caller
// when svc was returned by New: it then returns nil at once, and doc and
// callback are used after it returns, so the caller must leave doc to it.
// The retries of a write made behind the caller see the writes made before
// it.
func ConsistentUpdate(
	ctx context.Context, svc storageapi.Service, ID string, doc any,
	retryStrategy retry.Strategy,
	callback func() ([]storageapi.Update, []storageapi.Precondition),
) error {
	if s, ok := svc.(consistentUpdater); ok {
		return s.consistentUpdate(ctx, ID, doc, retryStrategy, callback)
	}
	return storageapi.ConsistentUpdate(ctx, svc, ID, doc, retryStrategy, callback)
}

// consistentUpdater is a storageapi.Service that makes ConsistentUpdate
// itself.
type consistentUpdater interface {
	consistentUpdate(
		ctx context.Context, ID string, doc any, retryStrategy retry.Strategy,
		callback func() ([]storageapi.Update, []storageapi.Precondition),
	) error
}

type service struct {
	svc    storageapi.Service
	writes *queue
	// partition names the partition of the service New wrapped that svc
	// is, nested names joined by NUL.
	partition string
}

func (s *service) Create(ctx context.Context, ID string, doc any) error {
	s.writes.wait(s.document(ID).is)
	return s.svc.Create(ctx, ID, doc)
}

func (s *service) Set(ctx context.Context, ID string, doc any) error {
	s.write(ctx, ID, true, "set", func(ctx context.Context) error {
		return s.svc.Set(ctx, ID, doc)
	})
	return nil
}

func (s *service) Update(
	ctx context.Context, ID string, updates []storageapi.Update,
	preconds ...storageapi.Precondition,
) error {
	if len(preconds) > 0 {
		s.writes.wait(s.document(ID).is)
		return s.svc.Update(ctx, ID, updates, preconds...)
	}
	s.write(ctx, ID, false, "update", func(ctx context.Context) error {
		return s.svc.Update(ctx, ID, updates)
	})
	return nil
}

func (s *service) Get(ctx context.Context, ID string, doc any) error {
	s.writes.wait(s.document(ID).is)
	return s.svc.Get(ctx, ID, doc)
}

func (s *service) Delete(ctx context.Context, ID string) error {
	s.write(ctx, ID, true, "delete", func(ctx context.Context) error {
		return s.svc.Delete(ctx, ID)
	})
	return nil
}

func (s *service) List(
	ctx context.Context, filters []storageapi.Filter,
) (storageapi.Iterator, error) {
	s.writes.wait(s.contains)
	return s.svc.List(ctx, filters)
}

func (s *service) Partition(name string) (storageapi.Service, error) {
	svc, err := s.svc.Partition(name)
	if err != nil {
		return nil, err
	}
	return &service{svc: svc, writes: s.writes, partition: s.partition + "\x00" + name}, nil
}

func (s *service) Close() error {
	s.writes.wait(s.contains)
	return s.svc.Close()
}

func (s *service) consistentUpdate(
	ctx context.Context, ID string, doc any, retryStrategy retry.Strategy,
	callback func() ([]storageapi.Update, []storageapi.Precondition),
) error {
	s.write(ctx, ID, false, "update", func(ctx context.Context) error {
		return storageapi.ConsistentUpdate(ctx, s.svc, ID, doc, retryStrategy, callback)
	})
	return nil
}

// write makes what fn writes to ID behind the caller. A replaceable write
// overwrites the document.
func (s *service) write(
	ctx context.Context, ID string, replaceable bool, op string,
	fn func(context.Context) error,
) {
	start := detach(ctx)
	s.writes.add(&write{doc: s.document(ID), replaceable: replaceable, run: func() {
		ctx, cancel := start()
		defer cancel()
		if err := fn(ctx); err != nil {
			log.WithField(logd.KeyClass, "writeasync").Warnf("%s %q: %v", op, ID, err)
		}
	}})
}

func (s *service) document(ID string) document {
	return document{partition: s.partition, id: ID}
}

// contains reports whether d is in the partition of s, or nested in it.
func (s *service) contains(d document) bool {
	return d.partition == s.partition || strings.HasPrefix(d.partition, s.partition+"\x00")
}

// detach returns the context a write made behind the caller starts with:
// the values of ctx, without its cancelation and with as long as its
// deadline has left.
func detach(ctx context.Context) func() (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	ctx = context.WithoutCancel(ctx)
	if !ok {
		return func() (context.Context, context.CancelFunc) { return ctx, func() {} }
	}
	timeout := time.Until(deadline)
	return func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, timeout)
	}
}

type document struct {
	partition string
	id        string
}

func (d document) is(other document) bool { return d == other }

// queue runs the writes given to it one at a time, in the order given, on a
// goroutine of its own while it has any to run.
type queue struct {
	mu      sync.Mutex
	waiting []*write
	// running is the write being run, nil while none is.
	running *write
	// active is set while the goroutine running the writes is.
	active bool
}

type write struct {
	doc         document
	replaceable bool
	run         func()
	// done is closed once run returned, or once the run of the write that
	// replaced this one did, as they share it.
	done chan struct{}
}

func (q *queue) add(w *write) {
	q.mu.Lock()
	defer q.mu.Unlock()
	w.done = make(chan struct{})
	if w.replaceable {
		if i := q.lastWaiting(w.doc.is); i >= 0 && q.waiting[i].replaceable {
			w.done = q.waiting[i].done
			q.waiting = slices.Delete(q.waiting, i, i+1)
		}
	}
	q.waiting = append(q.waiting, w)
	if q.active {
		return
	}
	q.active = true
	go debug.CapturePanicReport(q.run)
}

func (q *queue) run() {
	for {
		q.mu.Lock()
		if len(q.waiting) == 0 {
			q.active = false
			q.mu.Unlock()
			return
		}
		w := q.waiting[0]
		q.waiting = q.waiting[1:]
		q.running = w
		q.mu.Unlock()

		w.run()

		q.mu.Lock()
		q.running = nil
		q.mu.Unlock()
		close(w.done)
	}
}

// wait blocks until the writes to the documents match picks are done: as
// writes run in order, it waits for the last of them only.
func (q *queue) wait(match func(document) bool) {
	q.mu.Lock()
	var done chan struct{}
	if i := q.lastWaiting(match); i >= 0 {
		done = q.waiting[i].done
	} else if q.running != nil && match(q.running.doc) {
		done = q.running.done
	}
	q.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (q *queue) lastWaiting(match func(document) bool) int {
	for i := len(q.waiting) - 1; i >= 0; i-- {
		if match(q.waiting[i].doc) {
			return i
		}
	}
	return -1
}
