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

	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"unstable.build/rune/internal/browser"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/term/vte"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/texttest"
	"unstable.build/rune/internal/workspace"
)

func TestSnapshotterLayoutLeavesOutWindowsThatWontComeBack(t *testing.T) {
	// Each case lays windows out and returns the layout a restart
	// should restore, ok false for the default single window.
	cases := []struct {
		name  string
		build func(t *testing.T, e *ex) (tcomponent.TileLayout, bool)
	}{
		{
			name: "a tab that won't come back next to a file",
			build: func(t *testing.T, e *ex) (tcomponent.TileLayout, bool) {
				file := editInFocus(t, e, "a.txt")
				require.NoError(t, e.windownew(context.Background(), "right"))
				showUnrestorable(t, e, "chat:///1")
				return tcomponent.TileLayout{WindowID: file}, true
			},
		},
		{
			name: "a window left empty stays",
			build: func(t *testing.T, e *ex) (tcomponent.TileLayout, bool) {
				empty := e.invokeWindow().WindowID()
				require.NoError(t, e.windownew(context.Background(), "right"))
				showUnrestorable(t, e, "chat:///1")
				return tcomponent.TileLayout{WindowID: empty}, true
			},
		},
		{
			name: "only windows that won't come back",
			build: func(t *testing.T, e *ex) (tcomponent.TileLayout, bool) {
				showUnrestorable(t, e, "chat:///1")
				return tcomponent.TileLayout{}, false
			},
		},
		{
			name: "nested splits collapse into what comes back",
			build: func(t *testing.T, e *ex) (tcomponent.TileLayout, bool) {
				file := editInFocus(t, e, "a.txt")
				require.NoError(t, e.windownew(context.Background(), "right"))
				require.NoError(t, e.terminalnew(context.Background(), "sh"))
				terminal := e.invokeWindow().WindowID()
				require.NoError(t, e.windownew(context.Background(), "down"))
				showUnrestorable(t, e, "chat:///1")
				require.NoError(t, e.windownew(context.Background(), "down"))
				empty := e.invokeWindow().WindowID()
				return tcomponent.TileLayout{
					Split: tcomponent.SplitOrientationVertical,
					Children: []tcomponent.TileLayout{
						{WindowID: file},
						{Split: tcomponent.SplitOrientationHorizontal, Children: []tcomponent.TileLayout{
							{WindowID: terminal}, {WindowID: empty},
						}},
					},
				}, true
			},
		},
		{
			name: "the file explorer",
			build: func(t *testing.T, e *ex) (tcomponent.TileLayout, bool) {
				file := editInFocus(t, e, "a.txt")
				require.NoError(t, e.openFileExplorer())
				return tcomponent.TileLayout{WindowID: file}, true
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, err := workspaceapi.ParseURI("memory:///")
			require.NoError(t, err)
			scheme, err := workspace.NewMemoryScheme(context.Background(), config.NopConfig(), root)
			require.NoError(t, err)
			b := newExForTestingWithWorkspace(t,
				workspace.NewSchemeWorkspace(root, scheme, inlineSchedule),
				texttest.NopEditor(), vte.DefaultConfig(), nopPublishEvent,
				clipboard.NewInMemory(), text.WithCommandKey(testCommandKey),
				text.WithCommandOverlayConfig(testCommandOverlayConfig()))
			defer b.Close()
			b.Resize(60, 20)

			want, wantOK := tc.build(t, b.ex)
			got, ok := exSnapshotter{ex: b.ex}.Layout()
			require.Equal(t, wantOK, ok)
			require.Empty(t, got.Floating)
			got.Floating = nil
			require.Equal(t, want, got)
		})
	}
}

// editInFocus opens name in the window in focus and returns that window.
func editInFocus(t *testing.T, e *ex, name string) uint64 {
	t.Helper()
	uri, err := e.workspace.URI(name)
	require.NoError(t, err)
	win := e.invokeWindow()
	_, err = e.editFileURI(uri, win, false)
	require.NoError(t, err)
	return win.WindowID()
}

// showUnrestorable shows, in the window in focus, a tab no opener
// reopens.
func showUnrestorable(t *testing.T, e *ex, uri string) {
	t.Helper()
	u, err := workspaceapi.ParseURI(uri)
	require.NoError(t, err)
	tab, err := e.comp.Tab(u, 'c', "chat", browser.NopHandler(handler.Nop()))
	require.NoError(t, err)
	require.NoError(t, e.invokeWindow().SetContent(tab))
}
