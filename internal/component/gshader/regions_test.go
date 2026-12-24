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
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
)

func TestRegions(t *testing.T) {
	p := gshader.MustProgram("inner", []byte(kage("")))
	inner := gshader.FromProgram(p, nil)
	// withTab is inner told where its tab is, in cells of what it runs over.
	withTab := func(tab image.Rectangle) gshader.Shader {
		return gshader.FromProgram(p, gshader.Uniforms{gshader.UniformTab: gshader.CellRect(tab)})
	}
	src := gshader.Source()
	r1, r2 := image.Rect(0, 0, 4, 2), image.Rect(4, 2, 8, 4)
	shade := func(r image.Rectangle, under gshader.Node) gshader.Node {
		return gshader.Place(withTab(image.Rectangle{Max: r.Size()}).Shade(3, 10, gshader.Crop(src, r)), under, r)
	}
	wide := image.Rect(2, 0, 10, 3)
	tests := []struct {
		name    string
		regions []gshader.Region
		want    gshader.Node
	}{
		{name: "none", want: src},
		{name: "one, which is all tab", regions: []gshader.Region{{Rect: r1}}, want: shade(r1, src)},
		{
			name:    "each from what it shades, over the ones before",
			regions: []gshader.Region{{Rect: r1}, {Rect: r2}},
			want:    shade(r2, shade(r1, src)),
		},
		{name: "empty ones are skipped", regions: []gshader.Region{{}, {Rect: r1}, {}}, want: shade(r1, src)},
		{
			name:    "told where its tab is inside it",
			regions: []gshader.Region{{Rect: wide, Tab: image.Rect(3, 0, 9, 3)}},
			want: gshader.Place(withTab(image.Rect(1, 0, 7, 3)).Shade(3, 10, gshader.Crop(src, wide)),
				src, wide),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh := gshader.Regions(inner, func() []gshader.Region { return tt.regions })
			gshadertest.AssertEqual(t, tt.want, sh.Shade(3, 10, src))
		})
	}
}

func TestRegionsSetTheTabOverTheUniformsOfTheRun(t *testing.T) {
	p := gshader.MustProgram("inner", []byte(kage("")))
	u := gshader.Uniforms{"Glow": float32(1), gshader.UniformTab: gshader.CellRect(image.Rect(0, 0, 9, 9))}
	r := image.Rect(1, 0, 3, 2)
	got := gshader.Regions(gshader.FromProgram(p, u), func() []gshader.Region { return []gshader.Region{{Rect: r}} }).
		Shade(0, 1, gshader.Source())
	gshadertest.AssertEqual(t, gshader.Place(gshader.FromProgram(p, gshader.Uniforms{
		"Glow": float32(1), gshader.UniformTab: gshader.CellRect(image.Rect(0, 0, 2, 2)),
	}).Shade(0, 1, gshader.Crop(gshader.Source(), r)), gshader.Source(), r), got)
	assert.Equal(t, gshader.CellRect(image.Rect(0, 0, 9, 9)), u[gshader.UniformTab], "the shader's uniforms are left alone")
}

func TestRegionsFollowTheLayout(t *testing.T) {
	p := gshader.MustProgram("inner", []byte(kage("")))
	inner := gshader.FromProgram(p, nil)
	tab := gshader.FromProgram(p, gshader.Uniforms{gshader.UniformTab: gshader.CellRect(image.Rect(0, 0, 4, 2))})
	src := gshader.Source()
	r := image.Rect(0, 0, 4, 2)
	sh := gshader.Regions(inner, func() []gshader.Region { return []gshader.Region{{Rect: r}} })
	first := sh.Shade(3, 10, src)
	r = r.Add(image.Pt(1, 1))
	gshadertest.AssertEqual(t, gshader.Place(tab.Shade(3, 10, gshader.Crop(src, r)), src, r),
		sh.Shade(3, 10, src))
	gshadertest.AssertEqual(t, gshader.Virtual(tab, image.Rect(0, 0, 4, 2)).Shade(3, 10, src), first)
}
