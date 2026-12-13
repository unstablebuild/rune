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
	"image/color"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/gshader"
)

func TestUniformsEqual(t *testing.T) {
	red := term.NewRGBColor(255, 0, 0)
	tests := []struct {
		name string
		a, b gshader.Uniforms
		want bool
	}{
		{name: "nil and empty", a: nil, b: gshader.Uniforms{}, want: true},
		{name: "same scalars", a: gshader.Uniforms{"A": float32(1), "B": 2}, b: gshader.Uniforms{"A": float32(1), "B": 2}, want: true},
		{name: "different values", a: gshader.Uniforms{"A": float32(1)}, b: gshader.Uniforms{"A": float32(2)}},
		{name: "different types", a: gshader.Uniforms{"A": float32(1)}, b: gshader.Uniforms{"A": float64(1)}},
		{name: "different keys", a: gshader.Uniforms{"A": 1}, b: gshader.Uniforms{"B": 1}},
		{name: "slices by value", a: gshader.Uniforms{"A": []float32{1, 2}}, b: gshader.Uniforms{"A": []float32{1, 2}}, want: true},
		{name: "different slices", a: gshader.Uniforms{"A": []float32{1, 2}}, b: gshader.Uniforms{"A": []float32{1}}},
		{name: "arrays", a: gshader.Uniforms{"A": [2]float32{1, 2}}, b: gshader.Uniforms{"A": [2]float32{1, 2}}, want: true},
		{name: "colours", a: gshader.Uniforms{"A": red}, b: gshader.Uniforms{"A": red}, want: true},
		{name: "different colours", a: gshader.Uniforms{"A": red}, b: gshader.Uniforms{"A": term.ColorBlue}},
		{name: "cell backgrounds", a: gshader.Uniforms{"A": gshader.CellBackground(red)}, b: gshader.Uniforms{"A": gshader.CellBackground(red)}, want: true},
		{name: "cell background and colour", a: gshader.Uniforms{"A": gshader.CellBackground(red)}, b: gshader.Uniforms{"A": red}},
		{name: "cell rects", a: gshader.Uniforms{"A": gshader.CellRect(image.Rect(0, 0, 2, 1))}, b: gshader.Uniforms{"A": gshader.CellRect(image.Rect(0, 0, 2, 1))}, want: true},
		{name: "different cell rects", a: gshader.Uniforms{"A": gshader.CellRect(image.Rect(0, 0, 2, 1))}, b: gshader.Uniforms{"A": gshader.CellRect(image.Rect(1, 0, 2, 1))}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.a.Equal(tt.b))
			assert.Equal(t, tt.want, tt.b.Equal(tt.a))
		})
	}
}

func TestUniformsValues(t *testing.T) {
	p := gshader.MustProgram("t.kage", []byte(kage(
		"var Resolution vec2\nvar CellSize vec2\nvar Background vec4\nvar Foreground vec4\n"+
			"var Progress float\nvar Tint vec4\nvar Count int\nvar Stops [2]vec2\nvar Mat mat2\n"+
			"var InsideColor vec4\nvar OutsideSides int\nvar Tab vec4")))
	defaults := gshader.Defaults{
		Resolution: [2]float32{200, 100}, CellSize: [2]float32{10, 20},
		Background: color.RGBA{A: 0xff}, Foreground: color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff},
	}
	resolve := gshader.Palette{
		Color: func(c term.Color) color.RGBA {
			if c == term.ColorRed {
				return color.RGBA{R: 0xff, A: 0xff}
			}
			return color.RGBA{}
		},
		CellBackground: func(c term.Color) color.RGBA {
			if c == term.ColorRed {
				return color.RGBA{R: 0x80, A: 0x80}
			}
			return color.RGBA{}
		},
	}
	t.Run("converts values and fills built-ins", func(t *testing.T) {
		got, err := gshader.Uniforms{
			"Progress": float64(0.5), "Tint": term.ColorRed, "Count": 3,
			"Stops": []float32{1, 2, 3, 4}, "Mat": [4]float32{1, 0, 0, 1},
			"Undeclared": "ignored", "CellSize": [2]float32{1, 2},
			"InsideColor": gshader.CellBackground(term.ColorRed), "OutsideSides": 6,
			"Tab": gshader.CellRect(image.Rect(1, 0, 3, 2)),
		}.Values(p, defaults, resolve)
		require.NoError(t, err)
		assert.Equal(t, map[string]any{
			"Resolution":   []float32{200, 100},
			"CellSize":     []float32{1, 2},
			"Background":   []float32{0, 0, 0, 1},
			"Foreground":   []float32{1, 1, 1, 1},
			"Progress":     []float32{0.5},
			"Tint":         []float32{1, 0, 0, 1},
			"Count":        3,
			"Stops":        []float32{1, 2, 3, 4},
			"Mat":          []float32{1, 0, 0, 1},
			"InsideColor":  []float32{float32(0x80) / 0xff, 0, 0, float32(0x80) / 0xff},
			"OutsideSides": 6,
			// In the device's cells, not those the uniforms give CellSize.
			"Tab": []float32{10, 0, 30, 40},
		}, got)
	})
	t.Run("a palette without cell backgrounds resolves them as colours", func(t *testing.T) {
		got, err := gshader.Uniforms{"InsideColor": gshader.CellBackground(term.ColorRed)}.
			Values(p, defaults, gshader.Palette{Color: resolve.Color})
		require.NoError(t, err)
		assert.Equal(t, []float32{1, 0, 0, 1}, got["InsideColor"])
	})
	for _, tt := range []struct {
		name    string
		u       gshader.Uniforms
		wantErr string
	}{
		{name: "too few values", u: gshader.Uniforms{"Tint": [3]float32{}}, wantErr: "t.kage: uniform Tint: a vec4 takes 4 values, got 3"},
		{name: "too many values", u: gshader.Uniforms{"Progress": [2]float32{}}, wantErr: "a float takes 1 values, got 2"},
		{name: "colour for a vec2", u: gshader.Uniforms{"Resolution": term.ColorRed}, wantErr: "a vec2 cannot be set to a colour"},
		{name: "cell background for a vec2", u: gshader.Uniforms{"Resolution": gshader.CellBackground(term.ColorRed)}, wantErr: "a vec2 cannot be set to a colour"},
		{name: "cell rect for a vec2", u: gshader.Uniforms{"Resolution": gshader.CellRect(image.Rect(0, 0, 1, 1))}, wantErr: "a vec2 cannot be set to a rectangle, only a vec4 can"},
		{name: "float for an int", u: gshader.Uniforms{"Count": float32(1)}, wantErr: "a int cannot be set to a float32"},
		{name: "unsupported value", u: gshader.Uniforms{"Tint": "red"}, wantErr: "a vec4 cannot be set to a string"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.u.Values(p, defaults, resolve)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
	t.Run("unsupported declared type", func(t *testing.T) {
		p := gshader.MustProgram("t.kage", []byte(kage("var Flags ivec2")))
		_, err := gshader.Uniforms{"Flags": [2]float32{}}.Values(p, defaults, resolve)
		require.ErrorContains(t, err, "unsupported type ivec2")
	})
}

func TestParseUniform(t *testing.T) {
	tests := []struct {
		typ, text string
		want      any
		wantErr   string
	}{
		{typ: "float", text: "0.5", want: []float32{0.5}},
		{typ: "float", text: "-2", want: []float32{-2}},
		{typ: "vec2", text: "1, 2", want: []float32{1, 2}},
		{typ: "[3]float", text: "1,2,3", want: []float32{1, 2, 3}},
		{typ: "vec4", text: "0,0.5,1,1", want: []float32{0, 0.5, 1, 1}},
		{typ: "vec4", text: "red", want: term.ColorRed},
		{typ: "vec4", text: "#09090a", want: term.NewHexColor(0x09090a)},
		{typ: "vec4", text: "default", want: term.ColorDefault},
		{typ: "int", text: "3", want: 3},
		{typ: "int", text: "1.5", wantErr: "a int takes a whole number"},
		{typ: "int", text: "1,2", wantErr: "a int takes 1 values, got 2"},
		{typ: "vec2", text: "1", wantErr: "a vec2 takes 2 values, got 1"},
		{typ: "vec3", text: "red", wantErr: `a vec3 takes numbers separated by commas, got "red"`},
		{typ: "vec4", text: "reddish", wantErr: `unknown colour "reddish"`},
		{typ: "vec4", text: "1,red", wantErr: "a vec4 takes numbers separated by commas"},
		{typ: "mat2", text: "1", wantErr: "a mat2 takes 4 values, got 1"},
		{typ: "bool", text: "1", wantErr: "unsupported type bool"},
	}
	for _, tt := range tests {
		t.Run(tt.typ+" "+tt.text, func(t *testing.T) {
			got, err := gshader.ParseUniform(tt.typ, tt.text)
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSetByRune(t *testing.T) {
	for _, name := range []string{
		gshader.UniformFrame, gshader.UniformTotal, gshader.UniformProgress, gshader.UniformResolution,
		gshader.UniformCellSize, gshader.UniformInsideColor, gshader.UniformOutsideSides, gshader.UniformTab,
	} {
		assert.True(t, gshader.SetByRune(name), name)
	}
	for _, name := range []string{
		gshader.UniformBackground, gshader.UniformForeground, gshader.UniformSeed, gshader.UniformFocused,
		gshader.UniformSelected, gshader.UniformHovered, gshader.UniformPressed, "Glow",
	} {
		assert.False(t, gshader.SetByRune(name), name)
	}
}
