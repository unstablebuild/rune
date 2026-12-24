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

package ide

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"

	"unstable.build/rune/internal/extension"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/texttest"
)

func TestExtensionStartupStarting(t *testing.T) {
	const commandWait = 20 * time.Millisecond
	tests := []struct {
		name string
		// act runs on the startup of a workspace whose extensions are
		// yet to start.
		act          func(s *extensionStartup)
		wantStarting bool
		// wantEnds is whether the startup ends commandWait later.
		wantEnds bool
	}{
		{
			name:         "lasts until the extensions of the workspace started",
			wantStarting: true,
		},
		{
			name: "ends at once when no extension started",
			act:  func(s *extensionStartup) { s.end(false) },
		},
		{
			name:         "lasts a while once extensions started, for them to register their commands",
			act:          func(s *extensionStartup) { s.end(true) },
			wantStarting: true,
			wantEnds:     true,
		},
		{
			name:         "starts again with the extensions installed later",
			act:          func(s *extensionStartup) { s.end(false); s.begin() },
			wantStarting: true,
		},
		{
			name:         "lasts while extensions are still starting",
			act:          func(s *extensionStartup) { s.begin(); s.end(true) },
			wantStarting: true,
		},
		{
			name:         "ends a while after the last extensions started",
			act:          func(s *extensionStartup) { s.begin(); s.end(true); s.end(false) },
			wantStarting: true,
			wantEnds:     true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newExtensionStartup(nil, extension.NewLiveConfig(nil), commandWait)
			if tt.act != nil {
				tt.act(s)
			}
			assert.Equal(t, tt.wantStarting, s.starting())
			if tt.wantEnds {
				assert.Eventually(t, func() bool { return !s.starting() }, time.Second, time.Millisecond)
				return
			}
			assert.Never(t, func() bool { return s.starting() != tt.wantStarting },
				5*commandWait, time.Millisecond)
		})
	}

	t.Run("a workspace without extensions never starts them", func(t *testing.T) {
		var s *extensionStartup
		assert.False(t, s.starting())
		s.begin()
		s.end(true)
		assert.False(t, s.starting())
	})
}

func TestExtensionStartupWaitCommand(t *testing.T) {
	const commandWait = 20 * time.Millisecond
	tests := []struct {
		name string
		// act runs on the startup while the wait is under way, with
		// register registering the command waited for.
		act      func(s *extensionStartup, register func(), cancel context.CancelFunc)
		want     bool
		ctxEnded bool
	}{
		{
			name: "returns once an extension registered the command",
			act:  func(_ *extensionStartup, register func(), _ context.CancelFunc) { register() },
			want: true,
		},
		{
			name: "returns once the extensions started without registering it",
			act:  func(s *extensionStartup, _ func(), _ context.CancelFunc) { s.end(true) },
		},
		{
			name: "returns once its context ends",
			act:  func(_ *extensionStartup, _ func(), cancel context.CancelFunc) { cancel() },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newExtensionStartup(nil, extension.NewLiveConfig(nil), commandWait)
			o := newCommandRegisterObserver(texttest.NopEditor())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			register := func() {
				require.NoError(t, o.SubscribeCommand(textapi.CommandManual{Name: "extcmd"},
					text.FuncCommandHandler(func(context.Context, textapi.Command) error { return nil }, nil)))
			}
			got := make(chan bool, 1)
			go func() { got <- s.waitCommand(ctx, o, "extcmd") }()
			select {
			case <-got:
				t.Fatal("the wait returned before anything happened")
			case <-time.After(5 * commandWait):
			}
			tt.act(s, register, cancel)
			select {
			case g := <-got:
				assert.Equal(t, tt.want, g)
			case <-time.After(5 * time.Second):
				t.Fatal("the wait did not return")
			}
		})
	}

	t.Run("returns at once for a command registered already", func(t *testing.T) {
		s := newExtensionStartup(nil, extension.NewLiveConfig(nil), time.Hour)
		o := newCommandRegisterObserver(texttest.NopEditor())
		require.NoError(t, o.SubscribeCommand(textapi.CommandManual{Name: "extcmd"},
			text.FuncCommandHandler(func(context.Context, textapi.Command) error { return nil }, nil)))
		assert.True(t, s.waitCommand(context.Background(), o, "extcmd"))
	})
}

func TestExtensionStartupInstalled(t *testing.T) {
	tests := []struct {
		name    string
		builtin map[string]Extension
		cfg     map[string]any
		// later is the config the workspace is given after it opened.
		later map[string]any
		want  bool
	}{
		{
			name:    "a built-in extension",
			builtin: map[string]Extension{"rune-agent": {ID: "rune-agent", CmdAndArgs: "rune-agent"}},
			want:    true,
		},
		{
			name: "an extension the config gives a path",
			cfg:  map[string]any{"extensions": map[string]any{"rune-agent": map[string]any{"path": "rune-agent"}}},
			want: true,
		},
		{
			name: "an extension the config only configures",
			cfg: map[string]any{"extensions": map[string]any{
				"rune-agent": map[string]any{"config": map[string]any{"model": "x"}},
			}},
		},
		{
			name: "an extension the config does not name",
			cfg:  map[string]any{"extensions": map[string]any{"other": map[string]any{"path": "other"}}},
		},
		{
			name:  "an extension installed after the workspace opened",
			later: map[string]any{"extensions": map[string]any{"rune-agent": map[string]any{"path": "rune-agent"}}},
			want:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := extension.NewLiveConfig(tt.cfg)
			s := newExtensionStartup(tt.builtin, cfg, time.Hour)
			if tt.later != nil {
				cfg.Set(tt.later)
			}
			assert.Equal(t, tt.want, s.installed("rune-agent"))
		})
	}

	t.Run("a workspace without extensions installs none", func(t *testing.T) {
		var s *extensionStartup
		assert.False(t, s.installed("rune-agent"))
	})
}
