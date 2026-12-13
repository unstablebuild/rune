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

package fuzzysearch

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/docmarshal/docbson"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/handler/finder"
	fsearch "unstable.build/rune/internal/handler/search"
	"unstable.build/rune/internal/ide/keymeta"
	"unstable.build/rune/internal/localstorage"
	"unstable.build/rune/internal/workspace"
)

type stubWindow uint64

func (w stubWindow) WindowID() uint64 { return uint64(w) }

type stubOpener struct{ browserapi.ResourceOpener }

type split struct {
	orientation browserapi.Orientation
	window      browserapi.Window
	handler     browserapi.Handler
}

// splitRecorder records the splits it is asked for, which it never draws.
type splitRecorder struct {
	browserapi.WindowManager
	splits []split
}

func (r *splitRecorder) Split(
	o browserapi.Orientation, w browserapi.Window, h browserapi.Handler,
) (browserapi.Window, error) {
	r.splits = append(r.splits, split{o, w, h})
	return stubWindow(100 + len(r.splits)), nil
}

func (r *splitRecorder) closeAll(t *testing.T) {
	t.Helper()
	for _, s := range r.splits {
		_ = s.handler.Close()
	}
}

// newTestConfig returns a Config whose finders scan an empty workspace and
// split wm, with options opts.
func newTestConfig(t *testing.T, wm browserapi.WindowManager, opts config.Config) Config {
	t.Helper()
	root, err := workspaceapi.CurrentUserHostURI(t.TempDir())
	require.NoError(t, err)
	fs, err := workspace.NewFileScheme(context.Background(), config.NopConfig(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = fs.Close() })
	return Config{
		Clients: finder.Clients{
			ResourceOpener: stubOpener{},
			WindowManager:  wm,
			Interrupter:    term.NopInterrupter(),
			FileSystem:     fs,
		},
		Options: func(string) config.Config { return opts },
		Meta:    func() keymeta.Meta { return keymeta.Super },
	}
}

func TestHandlerOpensOneFinderAtATime(t *testing.T) {
	wm := &splitRecorder{}
	h := New(FileName, newTestConfig(t, wm, config.NopConfig()))
	t.Cleanup(func() { wm.closeAll(t) })
	cmd := textapi.Command{Name: FileName, Window: stubWindow(7)}

	require.NoError(t, h.HandleCommand(t.Context(), cmd))
	require.NoError(t, h.HandleCommand(t.Context(), cmd))
	require.Len(t, wm.splits, 1, "run again while its finder is open, it opens no other")
	assert.Equal(t, browserapi.OrientationBottom, wm.splits[0].orientation)
	assert.Equal(t, uint64(7), wm.splits[0].window.WindowID(),
		"the finder opens under the window the command ran from")

	require.NoError(t, wm.splits[0].handler.Close())
	require.NoError(t, h.HandleCommand(t.Context(), cmd))
	assert.Len(t, wm.splits, 2, "once its finder closed, the command opens another")
}

func TestHandlerReadsTheOptionsOfItsCommand(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: FileName, want: "file"},
		{name: TextName, want: "text"},
		{name: ASTName, args: []string{"locals.scm", "local.definition.function"}, want: "ast"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wm := &splitRecorder{}
			cfg := newTestConfig(t, wm, config.NopConfig())
			t.Cleanup(func() { wm.closeAll(t) })
			var keys []string
			cfg.Options = func(key string) config.Config {
				keys = append(keys, key)
				return config.NopConfig()
			}
			cmd := textapi.Command{Name: tt.name, Args: tt.args, Window: stubWindow(1)}
			require.NoError(t, New(tt.name, cfg).HandleCommand(t.Context(), cmd))
			assert.Equal(t, []string{tt.want}, keys)
		})
	}
}

func TestHandlerRecallsHistoryWithTheMetaOfItsKey(t *testing.T) {
	const query = "needle"
	key := func(t *testing.T, spec string) term.Event {
		k, err := term.ParseKey(spec)
		require.NoError(t, err)
		return term.Event{Type: term.EventKey, Key: k.Key, Ch: k.Ch, Mod: k.Mod}
	}
	tests := []struct {
		name   string
		meta   keymeta.Meta
		press  string
		recall bool
	}{
		{name: "super keeps meta", meta: keymeta.Super, press: "<meta-o>", recall: true},
		{name: "alt replaces meta", meta: keymeta.Alt, press: "<alt-o>", recall: true},
		{name: "alt leaves meta unbound", meta: keymeta.Alt, press: "<meta-o>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := localstorage.New(t.Context(), t.TempDir(), docbson.Marshaler())
			t.Cleanup(func() { _ = store.Close() })
			history := fsearch.NewHistory(store, fileHistoryDocumentID, 10)
			require.NoError(t, history.Load())
			require.NoError(t, history.Add(query))

			wm := &splitRecorder{}
			cfg := newTestConfig(t, wm,
				config.MapConfig(map[string]any{"history_key": "<meta-o>"}))
			t.Cleanup(func() { wm.closeAll(t) })
			cfg.Clients.Storage = store
			cfg.Meta = func() keymeta.Meta { return tt.meta }
			require.NoError(t, New(FileName, cfg).HandleCommand(t.Context(),
				textapi.Command{Name: FileName, Window: stubWindow(1)}))
			require.Len(t, wm.splits, 1)

			finder := wm.splits[0].handler
			finder.Resize(40, 4)
			finder.Handle(key(t, tt.press))
			w := term.NewStringWriter(40, 4)
			finder.Draw(w)
			require.NoError(t, w.Flush())
			queryRow := strings.SplitN(w.String(), "\n", 2)[0]
			assert.Equal(t, tt.recall, strings.Contains(queryRow, query), queryRow)
		})
	}
}

func TestNewPanicsOnAnUnknownCommand(t *testing.T) {
	assert.Panics(t, func() { New("searchnothing", Config{}) })
}
