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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeFrameClock is the time of a framePacer, whose timer fires as the
// time passes.
type fakeFrameClock struct {
	now   time.Time
	at    time.Time // when the armed timer fires
	fire  func()    // nil when none is armed
	armed int       // how many timers were
	wakes int
}

// installFakeFrameClock has p tell the time by a new clock and returns the clock.
func installFakeFrameClock(p *framePacer) *fakeFrameClock {
	c := &fakeFrameClock{now: time.Unix(1, 0)}
	p.now = func() time.Time { return c.now }
	p.wake = func() { c.wakes++ }
	p.after = func(d time.Duration, f func()) (stop func() bool) {
		c.at, c.fire = c.now.Add(d), f
		c.armed++
		return func() bool {
			pending := c.fire != nil
			c.fire = nil
			return pending
		}
	}
	return c
}

func (c *fakeFrameClock) advance(d time.Duration) {
	c.now = c.now.Add(d)
	if f := c.fire; f != nil && !c.now.Before(c.at) {
		c.fire = nil
		f()
	}
}

const testFrame = 10 * time.Millisecond

func newTestFramePacer(t *testing.T) (*framePacer, *fakeFrameClock) {
	t.Helper()
	p := newFramePacer(testFrame)
	return p, installFakeFrameClock(p)
}

func TestFramePacerTake(t *testing.T) {
	p, clock := newTestFramePacer(t)
	assert.True(t, p.take(), "the first frame waits for none")

	clock.advance(testFrame - 1)
	assert.False(t, p.due())
	assert.False(t, p.take())

	clock.advance(1)
	assert.True(t, p.due())
	assert.True(t, p.due(), "asking must not take the slot")
	assert.True(t, p.take())
	assert.False(t, p.take())

	clock.advance(time.Hour)
	assert.True(t, p.take())
	assert.False(t, p.take(), "a quiet spell must not save up frames")
}

func TestFramePacerRequest(t *testing.T) {
	t.Run("wakes at once when a frame is due", func(t *testing.T) {
		p, clock := newTestFramePacer(t)
		p.request()
		p.request()
		assert.Equal(t, 2, clock.wakes)
		assert.Zero(t, clock.armed)
	})

	t.Run("wakes once when the next frame is due, however often asked", func(t *testing.T) {
		p, clock := newTestFramePacer(t)
		require.True(t, p.take())
		clock.advance(testFrame / 2)
		for range 50 {
			p.request()
		}
		assert.Zero(t, clock.wakes)
		assert.Equal(t, 1, clock.armed)

		clock.advance(testFrame/2 - 1)
		assert.Zero(t, clock.wakes)
		clock.advance(1)
		assert.Equal(t, 1, clock.wakes)
		assert.True(t, p.due())
	})

	t.Run("arms again after the timer fired", func(t *testing.T) {
		p, clock := newTestFramePacer(t)
		for frame := range 3 {
			require.True(t, p.take())
			p.request()
			clock.advance(testFrame)
			assert.Equal(t, frame+1, clock.wakes)
		}
	})

	t.Run("wakes no later than asked when a frame took the slot meanwhile", func(t *testing.T) {
		p, clock := newTestFramePacer(t)
		require.True(t, p.take())
		p.request()
		p.free()
		require.True(t, p.take())
		clock.advance(testFrame)
		assert.Equal(t, 1, clock.wakes)
	})
}

func TestFramePacerFree(t *testing.T) {
	p, clock := newTestFramePacer(t)
	require.True(t, p.take())
	p.free()
	assert.True(t, p.take())
	assert.False(t, p.take(), "only the frame that was asked for is free")
	clock.advance(testFrame)
	assert.True(t, p.take())
}

func TestFramePacerStop(t *testing.T) {
	p, clock := newTestFramePacer(t)
	require.True(t, p.take())
	p.request()
	p.stop()
	clock.advance(testFrame)
	assert.Zero(t, clock.wakes, "the timer must not outlive the loop")
	p.request()
	assert.Zero(t, clock.wakes)
	assert.Equal(t, 1, clock.armed)
}

func TestFramePacerWakesFromItsTimer(t *testing.T) {
	woken := make(chan struct{}, 1)
	p := newFramePacer(time.Millisecond)
	p.wake = func() { woken <- struct{}{} }
	defer p.stop()
	require.True(t, p.take())
	p.request()
	select {
	case <-woken:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop was never woken")
	}
}
