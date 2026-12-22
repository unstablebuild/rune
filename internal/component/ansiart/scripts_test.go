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
	}, func(func()) bool {
		ready <- struct{}{}
		return true
	})
	for range 3 {
		s.Component("a", term.Attributes{})
		s.Component("b", term.Attributes{})
	}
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
	}, func(func()) bool {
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

func TestScriptsDrawNothingWhenScriptFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(context.Context) ([]byte, error)
	}{
		{
			name: "error",
			run: func(context.Context) ([]byte, error) {
				return []byte("art"), errors.New("exit status 1")
			},
		},
		{
			name: "no art",
			run: func(context.Context) ([]byte, error) {
				return []byte(" \n\x1b[31m\n"), nil
			},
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
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			var scheduled atomic.Bool
			s := NewScripts(func(ctx context.Context, _ string) ([]byte, error) {
				defer close(done)
				return tc.run(ctx)
			}, func(func()) bool {
				scheduled.Store(true)
				return true
			})
			s.timeout = 10 * time.Millisecond
			c := s.Component("art", term.Attributes{Bg: term.ColorNavy})
			<-done
			assert.Never(t, scheduled.Load, 50*time.Millisecond, time.Millisecond)
			cells := draw(c, 2, 1)
			assert.Equal(t, []string{"  "}, text(cells))
			assert.Equal(t, term.ColorNavy, cells[0][0].Bg)
		})
	}
}

func TestScriptsWithoutSchedule(t *testing.T) {
	s := NewScripts(func(context.Context, string) ([]byte, error) {
		return []byte("x"), nil
	}, nil)
	c := s.Component("art", term.Attributes{})
	require.Eventually(t, func() bool {
		w, _ := c.Dimensions()
		return w == 1
	}, 5*time.Second, time.Millisecond)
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
