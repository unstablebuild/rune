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

package imageuri_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/component/imageuri"
)

func TestIsShaderURI(t *testing.T) {
	tests := []struct {
		uri  string
		want bool
	}{
		{uri: "file:///themes/corner.kage", want: true},
		{uri: "file:///themes/corner.KAGE", want: true},
		{uri: "https://example.com/corner.Kage?v=2", want: true},
		{uri: "https://example.com/corner.kage#top", want: true},
		{uri: "file:///themes/corner.k%61ge", want: true},
		{uri: "file://${RUNE_DATADIR}/lib/corner.kage", want: true},
		{uri: "file://$RUNE_DATADIR/lib/corner.kage#Glow=1", want: true},
		{uri: "file:///themes/corner.png"},
		{uri: "file:///themes/corner.kage.png"},
		{uri: "https://example.com/corner.png?name=a.kage"},
		{uri: "https://example.com/corner.png#a.kage"},
		{uri: "https://corner.kage"},
		{uri: "http://[::1"},
	}
	for _, tt := range tests {
		t.Run(tt.uri, func(t *testing.T) {
			assert.Equal(t, tt.want, imageuri.IsShaderURI(tt.uri))
		})
	}
}

func TestAssetIsZero(t *testing.T) {
	assert.True(t, imageuri.Asset{}.IsZero())
}

func TestResource(t *testing.T) {
	tests := []struct{ uri, want string }{
		{uri: "file:///themes/tab.kage", want: "file:///themes/tab.kage"},
		{uri: "file:///themes/tab.kage#Hovered=1&Glow=0.5", want: "file:///themes/tab.kage"},
		{uri: "https://example.com/tab.kage?v=2#Hovered=1", want: "https://example.com/tab.kage?v=2"},
		{uri: "file://$RUNE_DATADIR/lib/tab.kage#Pressed=1", want: "file://$RUNE_DATADIR/lib/tab.kage"},
		{uri: "file:///themes/tab.png#x", want: "file:///themes/tab.png"},
	}
	for _, tt := range tests {
		t.Run(tt.uri, func(t *testing.T) {
			assert.Equal(t, tt.want, imageuri.Resource(tt.uri))
		})
	}
}

func TestWithUniforms(t *testing.T) {
	tests := []struct {
		name   string
		uri    string
		values map[string]string
		want   string
	}{
		{
			name: "sets uniforms sorted by name", uri: "file:///t/tab.kage",
			values: map[string]string{"Radius": "6", "Glow": "0.5"},
			want:   "file:///t/tab.kage#Glow=0.5&Radius=6",
		},
		{
			name: "replaces those the fragment sets and keeps the rest", uri: "file:///t/tab.kage#Radius=2&Hovered=1",
			values: map[string]string{"Radius": "6"},
			want:   "file:///t/tab.kage#Hovered=1&Radius=6",
		},
		{
			name: "escapes colours and lists", uri: "file:///t/tab.kage",
			values: map[string]string{"Tint": "#09090a", "Offset": "1,2"},
			want:   "file:///t/tab.kage#Offset=1%2C2&Tint=%2309090a",
		},
		{
			name: "keeps the variables of the data directory", uri: "file://${RUNE_DATADIR}/lib/tab.kage",
			values: map[string]string{"Glow": "1"},
			want:   "file://${RUNE_DATADIR}/lib/tab.kage#Glow=1",
		},
		{name: "leaves a picture alone", uri: "file:///t/tab.png", values: map[string]string{"Glow": "1"}, want: "file:///t/tab.png"},
		{name: "no values", uri: "file:///t/tab.kage", want: "file:///t/tab.kage"},
		{
			name: "leaves a fragment that is not uniforms alone", uri: "file:///t/tab.kage#a;b",
			values: map[string]string{"Glow": "1"}, want: "file:///t/tab.kage#a;b",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, imageuri.WithUniforms(tt.uri, tt.values))
		})
	}
}

func TestStateApply(t *testing.T) {
	tests := []struct {
		name  string
		state imageuri.State
		uri   string
		want  string
	}{
		{name: "no state", uri: "file:///t/tab.kage#Glow=1", want: "file:///t/tab.kage#Glow=1"},
		{name: "one state", state: imageuri.StateHovered, uri: "file:///t/tab.kage", want: "file:///t/tab.kage#Hovered=1"},
		{
			name: "every state", state: imageuri.StateFocused | imageuri.StateSelected | imageuri.StateHovered | imageuri.StatePressed,
			uri:  "file:///t/tab.kage",
			want: "file:///t/tab.kage#Focused=1&Hovered=1&Pressed=1&Selected=1",
		},
		{
			name: "the fragment's value wins", state: imageuri.StateHovered | imageuri.StatePressed,
			uri: "file:///t/tab.kage#Hovered=0", want: "file:///t/tab.kage#Hovered=0&Pressed=1",
		},
		{name: "leaves a picture alone", state: imageuri.StateFocused, uri: "file:///t/frame.png", want: "file:///t/frame.png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.state.Apply(tt.uri))
		})
	}
}

func TestURIsOfOneShaderShareItsProgram(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "tab.kage")
	require.NoError(t, os.WriteFile(file, []byte(kage("var Hovered float")), 0o600))
	uri := "file://" + filepath.ToSlash(file)
	storage := storagestub.NewInMemoryService()

	load := func(uri string) imageuri.Asset {
		t.Helper()
		c, err := imageuri.New(uri, time.Hour, storage, term.NopInterrupter(), imageuri.Style{})
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, c.Close()) })
		c.Start()
		require.Eventually(t, func() bool {
			_, settled := c.Size()
			return settled
		}, 10*time.Second, time.Millisecond)
		return c.Loaded()
	}
	hovered := uri + "#Hovered=1"
	refreshed := imageuri.NewCache(storage).
		Refresh(t.Context(), []imageuri.Spec{{URI: hovered, TTL: time.Hour}}, nil).Images[hovered]
	require.NotNil(t, refreshed.Program)
	// What is cached is all that is left to load.
	require.NoError(t, os.Remove(file))
	idle := load(uri)
	pressed := load(uri + "#Pressed=1")
	assert.Same(t, refreshed.Program, idle.Program)
	assert.Same(t, refreshed.Program, pressed.Program)
}
