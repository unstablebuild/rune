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
	"testing"

	"github.com/stretchr/testify/assert"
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
