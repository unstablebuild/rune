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

package gshader

import (
	"fmt"
	"image"
	"image/color"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/term"
)

// Uniforms are the values of a program's uniforms by name. A value is a
// float32, float64, int, [2]float32, [3]float32, [4]float32, []float32,
// term.Color or CellBackground, which the device resolves to a
// premultiplied vec4 so that palette colours follow the theme, or
// CellRect. Values for names the program does not declare are ignored.
type Uniforms map[string]any

// CellBackground is the colour of a uniform that the device resolves as
// the window paints the background of a cell in it: translucent with the
// window, where a term.Color other than term.ColorDefault is opaque.
type CellBackground term.Color

// CellRect is a rectangle in cells of a vec4 uniform, which the device
// resolves to its corners in pixels, at its own cell size: min x, min y,
// max x and max y.
type CellRect image.Rectangle

// The built-in uniforms. FromProgram sets Frame, Total and Progress. The
// device sets the others a program declares and its Uniforms leave unset:
// Resolution, the size in pixels of the node being run, CellSize, the size
// of a cell in pixels, and Background and Foreground, the theme's default
// colours, premultiplied. Seed is a convention for generators, which the
// configuration sets. InsideColor and OutsideSides are what the parent of
// a shader image tells it about where it is drawn: the colour Rune fills
// inside a frame's line, and the sides of the window a frame's slot faces,
// combined as the bits 1 for top, 2 for right, 4 for bottom and 8 for
// left. Focused, Selected, Hovered and Pressed are the state of what a
// shader image is drawn for, 1 in that state and 0 otherwise, which the
// configuration sets on the image of each state. Tab is where the tab
// that a run of Regions is for lies in the node being run, as a CellRect.
const (
	UniformFrame        = "Frame"
	UniformTotal        = "Total"
	UniformProgress     = "Progress"
	UniformResolution   = "Resolution"
	UniformCellSize     = "CellSize"
	UniformBackground   = "Background"
	UniformForeground   = "Foreground"
	UniformSeed         = "Seed"
	UniformInsideColor  = "InsideColor"
	UniformOutsideSides = "OutsideSides"
	UniformFocused      = "Focused"
	UniformSelected     = "Selected"
	UniformHovered      = "Hovered"
	UniformPressed      = "Pressed"
	UniformTab          = "Tab"
)

// builtinUniformTypes are the Kage types the built-in uniforms must be
// declared with.
var builtinUniformTypes = map[string]string{
	UniformFrame:        "float",
	UniformTotal:        "float",
	UniformProgress:     "float",
	UniformResolution:   "vec2",
	UniformCellSize:     "vec2",
	UniformBackground:   "vec4",
	UniformForeground:   "vec4",
	UniformSeed:         "float",
	UniformInsideColor:  "vec4",
	UniformOutsideSides: "int",
	UniformFocused:      "float",
	UniformSelected:     "float",
	UniformHovered:      "float",
	UniformPressed:      "float",
	UniformTab:          "vec4",
}

// BuiltinUniformType returns the Kage type the built-in uniform name must
// be declared with, reporting false when name is not built in.
func BuiltinUniformType(name string) (string, bool) {
	typ, ok := builtinUniformTypes[name]
	return typ, ok
}

// SetByRune reports whether Rune always sets the built-in uniform name
// itself, from the time or from where a shader image is drawn, so that a
// value given for it has no effect.
func SetByRune(name string) bool {
	switch name {
	case UniformFrame, UniformTotal, UniformProgress, UniformResolution,
		UniformCellSize, UniformInsideColor, UniformOutsideSides, UniformTab:
		return true
	}
	return false
}

// ParseUniform returns the value of a uniform of Kage type typ that text
// writes: a number, numbers separated by commas for the components of a
// vector or array, or, for a vec4, a colour such as red, #09090a or
// default, which follows the theme as a term.Color does. The value has
// the number of components typ takes.
func ParseUniform(typ, text string) (any, error) {
	n, isInt, ok := kageComponents(typ)
	if !ok {
		return nil, fmt.Errorf("unsupported type %s", typ)
	}
	parts := strings.Split(text, ",")
	floats := make([]float32, 0, len(parts))
	for _, part := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(part), 32)
		if err != nil {
			floats = nil
			break
		}
		floats = append(floats, float32(f))
	}
	switch {
	case floats == nil && typ == "vec4" && len(parts) == 1:
		if text == "default" {
			return term.ColorDefault, nil
		}
		if c := term.GetColor(text); c != term.ColorDefault {
			return c, nil
		}
		return nil, fmt.Errorf("unknown colour %q", text)
	case floats == nil:
		return nil, fmt.Errorf("a %s takes numbers separated by commas, got %q", typ, text)
	case len(floats) != n:
		return nil, fmt.Errorf("a %s takes %d values, got %d", typ, n, len(floats))
	case isInt:
		if floats[0] != float32(int(floats[0])) {
			return nil, fmt.Errorf("a %s takes a whole number, got %q", typ, text)
		}
		return int(floats[0]), nil
	}
	return floats, nil
}

// Defaults are the values a device gives the built-in uniforms that a
// program declares and its Uniforms leave unset.
type Defaults struct {
	Resolution, CellSize   [2]float32
	Background, Foreground color.RGBA
}

// Palette resolves the colours of uniforms to premultiplied colours.
type Palette struct {
	// Color resolves a term.Color.
	Color func(term.Color) color.RGBA
	// CellBackground resolves a CellBackground. Nil resolves it as Color
	// does.
	CellBackground func(term.Color) color.RGBA
}

// Equal reports whether u and v hold the same values.
func (u Uniforms) Equal(v Uniforms) bool {
	return maps.EqualFunc(u, v, uniformValueEqual)
}

func uniformValueEqual(a, b any) bool {
	switch a := a.(type) {
	case []float32:
		b, ok := b.([]float32)
		return ok && slices.Equal(a, b)
	case float32, float64, int, [2]float32, [3]float32, [4]float32, term.Color, CellBackground, CellRect:
		return a == b
	default:
		return false
	}
}

// Values returns the values of u for the uniforms p declares, in the form
// ebiten takes them: a []float32 for float types and an int for int, with
// the built-in uniforms u leaves unset taken from d, and colours resolved
// by palette. It returns an error, rather than letting ebiten panic, when a
// value has the wrong type or number of components.
func (u Uniforms) Values(p *Program, d Defaults, palette Palette) (map[string]any, error) {
	out := make(map[string]any, len(p.uniforms))
	for name, typ := range p.uniforms {
		v, ok := u[name]
		if !ok {
			if v, ok = d.value(name); !ok {
				continue
			}
		}
		value, err := uniformValue(typ, v, d.CellSize, palette)
		if err != nil {
			return nil, fmt.Errorf("%s: uniform %s: %w", p.Name(), name, err)
		}
		out[name] = value
	}
	return out, nil
}

func (d Defaults) value(name string) (any, bool) {
	switch name {
	case UniformResolution:
		return d.Resolution, true
	case UniformCellSize:
		return d.CellSize, true
	case UniformBackground:
		return premultiplied(d.Background), true
	case UniformForeground:
		return premultiplied(d.Foreground), true
	default:
		return nil, false
	}
}

func premultiplied(c color.RGBA) [4]float32 {
	return [4]float32{
		float32(c.R) / 0xff, float32(c.G) / 0xff, float32(c.B) / 0xff, float32(c.A) / 0xff,
	}
}

// uniformValue converts v for a uniform of Kage type typ, on cells of
// cell pixels.
func uniformValue(typ string, v any, cell [2]float32, palette Palette) (any, error) {
	n, isInt, ok := kageComponents(typ)
	if !ok {
		return nil, fmt.Errorf("unsupported type %s", typ)
	}
	if isInt {
		i, ok := v.(int)
		if !ok || n != 1 {
			return nil, fmt.Errorf("a %s cannot be set to a %T", typ, v)
		}
		return i, nil
	}
	var floats []float32
	switch v := v.(type) {
	case float32:
		floats = []float32{v}
	case float64:
		floats = []float32{float32(v)}
	case int:
		floats = []float32{float32(v)}
	case [2]float32:
		floats = v[:]
	case [3]float32:
		floats = v[:]
	case [4]float32:
		floats = v[:]
	case []float32:
		floats = slices.Clone(v)
	case term.Color:
		if typ != "vec4" {
			return nil, fmt.Errorf("a %s cannot be set to a colour, only a vec4 can", typ)
		}
		c := premultiplied(palette.Color(v))
		floats = c[:]
	case CellBackground:
		if typ != "vec4" {
			return nil, fmt.Errorf("a %s cannot be set to a colour, only a vec4 can", typ)
		}
		resolve := palette.CellBackground
		if resolve == nil {
			resolve = palette.Color
		}
		c := premultiplied(resolve(term.Color(v)))
		floats = c[:]
	case CellRect:
		if typ != "vec4" {
			return nil, fmt.Errorf("a %s cannot be set to a rectangle, only a vec4 can", typ)
		}
		floats = []float32{
			float32(v.Min.X) * cell[0], float32(v.Min.Y) * cell[1],
			float32(v.Max.X) * cell[0], float32(v.Max.Y) * cell[1],
		}
	default:
		return nil, fmt.Errorf("a %s cannot be set to a %T", typ, v)
	}
	if len(floats) != n {
		return nil, fmt.Errorf("a %s takes %d values, got %d", typ, n, len(floats))
	}
	return floats, nil
}

// kageComponents returns how many values a uniform of Kage type typ holds
// and whether they are integers, reporting false for types Rune cannot
// set.
func kageComponents(typ string) (n int, isInt, ok bool) {
	if rest, found := strings.CutPrefix(typ, "["); found {
		length, elem, found := strings.Cut(rest, "]")
		count, err := strconv.Atoi(length)
		if !found || err != nil || count < 1 {
			return 0, false, false
		}
		n, isInt, ok := kageComponents(elem)
		return count * n, isInt, ok && !isInt
	}
	switch typ {
	case "float":
		return 1, false, true
	case "vec2":
		return 2, false, true
	case "vec3":
		return 3, false, true
	case "vec4", "mat2":
		return 4, false, true
	case "mat3":
		return 9, false, true
	case "mat4":
		return 16, false, true
	case "int":
		return 1, true, true
	default:
		return 0, false, false
	}
}
