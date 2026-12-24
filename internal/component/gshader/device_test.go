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

package gshader_test

import (
	"image"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
)

func TestIsRendering(t *testing.T) {
	dev := &gshadertest.Device{}
	f, err := dev.Render(1, image.Pt(1, 1), nil, gshader.Source())
	require.NoError(t, err)
	tests := []struct {
		name string
		img  image.Image
		want bool
	}{
		{name: "a device's rendering", img: f.Src, want: true},
		{name: "a picture", img: image.NewRGBA(image.Rect(0, 0, 1, 1))},
		{name: "nothing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, gshader.IsRendering(tt.img))
		})
	}
}
