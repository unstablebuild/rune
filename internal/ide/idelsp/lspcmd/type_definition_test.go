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

package lspcmd

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/handler/locationpicker"
)

var _ textapi.CommandHandler = (*typeDefinitionHandler)(nil)

func TestTypeDefinitionHandler(t *testing.T) {
	rootURI, err := workspaceapi.ParseURI("file:///project")
	require.NoError(t, err)

	tests := []struct {
		name          string
		result        semanticapi.LocationResult
		noFile        bool
		wantErr       bool
		wantNotifyErr bool
		wantFloat     bool
		wantNavigate  bool
		wantEntries   int
	}{
		{
			name: "single type definition navigates directly",
			result: semanticapi.LocationResult{
				Location: &semanticapi.Location{
					URI: "file:///project/a.go",
					Range: semanticapi.Range{
						Start: semanticapi.Position{Line: 15, Character: 0},
						End:   semanticapi.Position{Line: 15, Character: 5},
					},
				},
			},
			wantNavigate: true,
		},
		{
			name: "multiple type definitions",
			result: semanticapi.LocationResult{
				Locations: []semanticapi.Location{
					{URI: "file:///project/a.go", Range: semanticapi.Range{Start: semanticapi.Position{Line: 10}}},
					{URI: "file:///project/b.go", Range: semanticapi.Range{Start: semanticapi.Position{Line: 20}}},
				},
			},
			wantFloat:   true,
			wantEntries: 2,
		},
		{name: "no type definitions", wantNotifyErr: true},
		{name: "no file", noFile: true, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lsp := &mockLSP{
				typeDefinitionFn: func(_ context.Context, _ semanticapi.TypeDefinitionParams) (semanticapi.LocationResult, error) {
					return tt.result, nil
				},
			}
			done := make(chan struct{}, 1)
			signal := func() {
				select {
				case done <- struct{}{}:
				default:
				}
			}
			var navigated bool
			editor := &mockEditor{
				editorFn: func(u workspaceapi.URI) (textapi.Handler, error) {
					return &mockHandler{uri: u}, nil
				},
				setCursorFn: func(_ textapi.Handler, _ term.Coordinates) error {
					navigated = true
					signal()
					return nil
				},
			}
			var fh browserapi.Floating
			wm := &mockWindowManager{
				floatingFn: func(h browserapi.Floating, _ browserapi.FloatingConfig) (browserapi.Window, error) {
					fh = h
					signal()
					return nil, nil
				},
			}
			notify := &recordingNotifications{}
			h := TypeDefinitionHandler(
				lsp, editor, wm, &mockResourceOpener{}, notify, &mockFileSystem{},
				rootURI, syncTick, nil, DefaultTypeDefinitionConfig(), nil,
			)

			uri, _ := workspaceapi.ParseURI("file:///project/a.go")
			cmd := textapi.Command{Name: "type-definition", URI: uri}
			if tt.noFile {
				cmd.URI = workspaceapi.URI{}
			} else {
				cmd.Resource = &mockHandler{uri: uri}
			}
			cmd.Cursor.Content = term.Coordinates{X: 5, Y: 50}

			err := h.HandleCommand(context.Background(), cmd)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if tt.wantNotifyErr {
				require.Eventually(t, func() bool {
					notifies, _ := notify.snapshot()
					for _, n := range notifies {
						if n.level == browserapi.LevelError {
							return true
						}
					}
					return false
				}, 5*time.Second, 5*time.Millisecond,
					"empty results must surface an error notification")
				assert.Nil(t, fh)
				assert.False(t, navigated)
				return
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for the async LSP result")
			}
			assert.Equal(t, tt.wantFloat, fh != nil)
			assert.Equal(t, tt.wantNavigate, navigated)
			if tt.wantEntries > 0 {
				lh := fh.(*locationpicker.Picker)
				assert.Equal(t, tt.wantEntries, len(lh.Entries()))
			}
		})
	}
}
