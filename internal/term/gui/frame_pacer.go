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

package gui

import (
	"sync"
	"time"

	ebiten "github.com/hajimehoshi/ebiten/v2"
	"unstable.build/rune/internal/debug"
)

// framePacer spaces the frames of the GUI at least an interval apart, from
// the start of one to the start of the next. It is safe for concurrent use.
type framePacer struct {
	interval time.Duration
	now      func() time.Time
	// wake runs the loop once more.
	wake func()
	// after calls f on another goroutine once d has passed, unless stop is
	// called before.
	after func(d time.Duration, f func()) (stop func() bool)

	mu        sync.Mutex
	next      time.Time   // when the next frame may start
	stopTimer func() bool // nil when no timer is armed
	stopped   bool
}

func newFramePacer(interval time.Duration) *framePacer {
	return &framePacer{
		interval: interval,
		now:      time.Now,
		wake:     ebiten.ScheduleFrame,
		after: func(d time.Duration, f func()) (stop func() bool) {
			return time.AfterFunc(d, func() { debug.CapturePanicReport(f) }).Stop
		},
	}
}

// due reports whether a frame may start now.
func (p *framePacer) due() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.now().Before(p.next)
}

// take starts a frame, and reports false if it is too early for one.
func (p *framePacer) take() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if now.Before(p.next) {
		return false
	}
	p.next = now.Add(p.interval)
	return true
}

// free lets the next frame start at once.
func (p *framePacer) free() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next = time.Time{}
}

// request wakes the loop as soon as a frame may start. The loop must
// request again if it finds that another frame started meanwhile.
func (p *framePacer) request() {
	p.mu.Lock()
	if p.stopped || p.stopTimer != nil {
		p.mu.Unlock()
		return
	}
	if wait := p.next.Sub(p.now()); wait > 0 {
		p.stopTimer = p.after(wait, p.fire)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	p.wake()
}

func (p *framePacer) fire() {
	p.mu.Lock()
	p.stopTimer = nil
	stopped := p.stopped
	p.mu.Unlock()
	if !stopped {
		p.wake()
	}
}

// stop has every request from now on, and the one the timer is armed for,
// wake nothing.
func (p *framePacer) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopped = true
	if p.stopTimer != nil {
		p.stopTimer()
	}
}
