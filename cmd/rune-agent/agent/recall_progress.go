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

package agent

import (
	"context"
	"sync"
	"time"

	"unstable.build/rune/internal/debug"
)

// recallShowAfter is how long a recall runs before its progress shows,
// so that a quick recall shows nothing until it ends.
const recallShowAfter = 300 * time.Millisecond

// RecallProgress is what a MemoryRecaller reports while it recalls.
type RecallProgress struct {
	// Stage says what recall is doing, such as "compiling memories".
	// Empty keeps the stage reported last.
	Stage string
	// Note says how recall found its memories, such as "searched by
	// meaning"; the ended recall shows the last one. Empty keeps the note
	// reported last.
	Note string
}

// WithRecallReports returns a context under which ReportRecall calls
// report, which must be safe for concurrent use.
func WithRecallReports(ctx context.Context, report func(RecallProgress)) context.Context {
	return context.WithValue(ctx, recallReporterKey, report)
}

// ReportRecall reports p for the recall that ctx belongs to. Outside of
// a recall it does nothing. It is safe for concurrent use.
func ReportRecall(ctx context.Context, p RecallProgress) {
	if report, ok := ctx.Value(recallReporterKey).(func(RecallProgress)); ok {
		report(p)
	}
}

// recallReporter emits a recall's progress as EventMemoryRecallProgress
// once the recall has run for after, and then on every report until
// finish.
type recallReporter struct {
	ctx   context.Context
	ch    chan<- Event
	start time.Time
	after time.Duration

	// emitting serializes emits; finish waits for it, so that no
	// progress follows the recall's end.
	emitting sync.Mutex

	mu       sync.Mutex
	progress RecallProgress
	reported bool
	shown    bool
	done     bool
	timer    *time.Timer
}

func newRecallReporter(ctx context.Context, ch chan<- Event, start time.Time, after time.Duration) *recallReporter {
	return &recallReporter{ctx: ctx, ch: ch, start: start, after: after}
}

func (r *recallReporter) report(p RecallProgress) {
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		return
	}
	if p.Stage != "" {
		r.progress.Stage = p.Stage
	}
	if p.Note != "" {
		r.progress.Note = p.Note
	}
	if !r.reported {
		r.reported = true
		r.timer = time.AfterFunc(max(r.after-time.Since(r.start), 0), func() {
			debug.CapturePanicReport(r.show)
		})
	}
	shown := r.shown
	r.mu.Unlock()
	if shown {
		r.flush()
	}
}

func (r *recallReporter) show() {
	r.mu.Lock()
	if r.done || r.shown {
		r.mu.Unlock()
		return
	}
	r.shown = true
	r.mu.Unlock()
	r.flush()
}

// flush emits the stage reported last.
func (r *recallReporter) flush() {
	r.emitting.Lock()
	defer r.emitting.Unlock()
	r.mu.Lock()
	done, stage := r.done, r.progress.Stage
	r.mu.Unlock()
	if done {
		return
	}

	emit(r.ctx, r.ch, Event{Type: EventMemoryRecallProgress, Text: stage, MemoryStart: r.start})
}

// finish ends the recall and returns whether it reported anything,
// whether its progress showed, and its last note.
func (r *recallReporter) finish() (reported, shown bool, note string) {
	r.mu.Lock()
	r.done = true
	if r.timer != nil {
		r.timer.Stop()
	}
	reported, shown, note = r.reported, r.shown, r.progress.Note
	r.mu.Unlock()
	r.emitting.Lock()
	defer r.emitting.Unlock()
	return reported, shown, note
}
