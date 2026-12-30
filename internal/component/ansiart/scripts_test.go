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

package ansiart

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
)

func TestScriptsRunsEachScriptOnce(t *testing.T) {
	var mu sync.Mutex
	runs := make(map[string]int)
	ready := make(chan struct{}, 2)
	s := NewScripts(func(_ context.Context, script string) ([]byte, error) {
		mu.Lock()
		runs[script]++
		mu.Unlock()
		return []byte(script), nil
	}, nil, func(func()) bool {
		ready <- struct{}{}
		return true
	})
	// As windows of many workspaces opening at once.
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			s.Component("a", term.Attributes{})
			s.Component("b", term.Attributes{})
		})
	}
	wg.Wait()
	<-ready
	<-ready
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, map[string]int{"a": 1, "b": 1}, runs)
}

func TestScriptsDrawsArtOnceReady(t *testing.T) {
	release := make(chan struct{})
	ready := make(chan struct{})
	s := NewScripts(func(context.Context, string) ([]byte, error) {
		<-release
		return []byte("ab\ncd"), nil
	}, nil, func(func()) bool {
		close(ready)
		return true
	})
	c := s.Component("art", term.Attributes{})
	w, h := c.Dimensions()
	assert.Equal(t, []int{0, 0}, []int{w, h})
	assert.Equal(t, []string{"    ", "    "}, text(draw(c, 4, 2)))

	close(release)
	<-ready
	w, h = c.Dimensions()
	assert.Equal(t, []int{2, 2}, []int{w, h})
	assert.Equal(t, []string{" ab ", " cd "}, text(draw(c, 4, 2)))
}

func TestScriptsReportFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(context.Context) ([]byte, error)
		want string
	}{
		{
			name: "error",
			run: func(context.Context) ([]byte, error) {
				return []byte("art"), errors.New("bash: exit status 1: oops")
			},
			want: "bash: exit status 1: oops",
		},
		{
			name: "no art",
			run: func(context.Context) ([]byte, error) {
				return []byte(" \n\x1b[31m\n"), nil
			},
			want: "the script printed no art",
		},
		{
			name: "too long",
			run: func(context.Context) ([]byte, error) {
				return bytes.Repeat([]byte("x"), MaxOutput+1), nil
			},
			want: "the output is longer than 64 KiB",
		},
		{
			name: "timeout",
			run: func(ctx context.Context) ([]byte, error) {
				if _, ok := ctx.Deadline(); !ok {
					return []byte("no deadline"), nil
				}
				<-ctx.Done()
				return nil, ctx.Err()
			},
			want: context.DeadlineExceeded.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reported := make(chan error, 1)
			var scheduled atomic.Bool
			s := NewScripts(func(ctx context.Context, _ string) ([]byte, error) {
				return tc.run(ctx)
			}, func(err error) {
				reported <- err
			}, func(func()) bool {
				scheduled.Store(true)
				return true
			})
			s.timeout = 10 * time.Millisecond
			c := s.Component("art", term.Attributes{Bg: term.ColorNavy})
			select {
			case err := <-reported:
				assert.EqualError(t, err, tc.want)
			case <-time.After(5 * time.Second):
				t.Fatal("the failure was not reported")
			}
			assert.False(t, scheduled.Load())
			cells := draw(c, 2, 1)
			assert.Equal(t, []string{"  "}, text(cells))
			assert.Equal(t, term.ColorNavy, cells[0][0].Bg)
			// A failed script is not run again for the next window.
			s.Component("art", term.Attributes{})
			assert.Never(t, func() bool { return len(reported) > 0 }, 50*time.Millisecond, time.Millisecond)
		})
	}
}

func TestScriptsRefresh(t *testing.T) {
	outs := make(chan string, 3)
	errs := make(chan error, 3)
	runs := make(chan struct{}, 3)
	ready := make(chan struct{}, 3)
	reported := make(chan error, 3)
	s := NewScripts(func(context.Context, string) ([]byte, error) {
		runs <- struct{}{}
		return []byte(<-outs), <-errs
	}, func(err error) {
		reported <- err
	}, func(func()) bool {
		ready <- struct{}{}
		return true
	})
	outs <- "a"
	errs <- nil
	c := s.Component("art", term.Attributes{})
	<-runs
	<-ready
	assert.Equal(t, []string{"a"}, text(draw(c, 1, 1)))

	s.Component("art", term.Attributes{})
	assert.Len(t, runs, 0, "a script runs again only after Refresh")

	s.Refresh()
	c = s.Component("art", term.Attributes{})
	<-runs
	assert.Equal(t, []string{"a"}, text(draw(c, 1, 1)), "the last art shows while the script runs again")
	outs <- "b"
	errs <- nil
	<-ready
	assert.Equal(t, []string{"b"}, text(draw(c, 1, 1)))

	s.Refresh()
	c = s.Component("art", term.Attributes{})
	<-runs
	outs <- ""
	errs <- errors.New("exit status 1")
	assert.EqualError(t, <-reported, "exit status 1")
	assert.Equal(t, []string{"b"}, text(draw(c, 1, 1)), "a failed run keeps the last art")
	assert.EqualError(t, s.Err("art"), "exit status 1")

	s.Refresh()
	assert.NoError(t, s.Err("art"), "a script to run again has no failure yet")
	s.Component("art", term.Attributes{})
	<-runs
	outs <- "c"
	errs <- nil
	<-ready
	assert.NoError(t, s.Err("art"))
}

func TestScriptsWithoutReportOrSchedule(t *testing.T) {
	s := NewScripts(func(context.Context, string) ([]byte, error) {
		return []byte("x"), nil
	}, nil, nil)
	c := s.Component("art", term.Attributes{})
	require.Eventually(t, func() bool {
		w, _ := c.Dimensions()
		return w == 1
	}, 5*time.Second, time.Millisecond)
	s = NewScripts(func(context.Context, string) ([]byte, error) {
		return nil, errors.New("exit status 1")
	}, nil, nil)
	s.Component("art", term.Attributes{})
}

func TestLimitedBuffer(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want string
		full bool
	}{
		{name: "under the limit", data: "abc", want: "abc"},
		{name: "at the limit", data: "abcd", want: "abcd"},
		{name: "over the limit", data: "abcdef", want: "abcd", full: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &limitedBuffer{limit: 4}
			n, err := io.Copy(b, bytes.NewReader([]byte(tc.data)))
			require.NoError(t, err)
			assert.Equal(t, int64(len(tc.data)), n)
			assert.Equal(t, tc.want, string(b.Bytes()))
			assert.Equal(t, tc.full, b.full)
		})
	}
}
