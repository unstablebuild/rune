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

// Package gshader runs GPU shaders, written in Kage, over components, or
// over nothing, as generators.
//
// A [Shader] describes a frame as a tree of [Node]s rather than drawing it:
// the writer context of a Draw carries a [Device], which only the GUI
// provides, that evaluates the tree on the GPU and returns its pixels as an
// ordinary picture. Where there is no device, such as in the terminal or in
// an extension process, [Component] draws a fallback component instead.
package gshader

import (
	"fmt"
	"image"
	"slices"

	"github.com/unstablebuild/rune-go-sdk/term"
)

// Shader describes the picture for frame of total made from src, the
// rendering of what is being shaded (transparent for a generator). Shade
// must return Equal trees for equal arguments, and must derive time from
// frame and total alone so time shaders can remap it.
type Shader interface {
	Shade(frame, total int, src Node) Node
}

// Node is a texture, described rather than drawn. Rectangles are in cells,
// relative to the top-left corner of the node they apply to, which for a
// node the size of the shaded area is the shaded area's.
//
// Each node has a size, worked out from the leaves up from the shaded area
// A (see [Size]):
//   - SourceNode, SolidNode, PictureNode and CellsNode are A. A
//     PictureNode is drawn into A with its Fit, and a CellsNode scaled to
//     it.
//   - RunNode is the size of its first input other than a ResourceNode, or
//     A when it has none. Inputs of another size are scaled to it, but for
//     ResourceNodes, which its program reads at their own size.
//   - CropNode is the size of its Rect.
//   - PlaceNode is the size of Under, with Over scaled into Rect.
//
// A root of another size than A is scaled to A.
type Node interface{ isNode() }

// SourceNode stands for the rendering of what is being shaded.
type SourceNode struct{}

// SolidNode is a single colour, which the device resolves, so palette
// colours and ColorDefault, the background, follow the theme.
type SolidNode struct{ Color term.Color }

// PictureNode is a picture. ID identifies its pixels to the device, which
// uploads them again only when Version changes.
type PictureNode struct {
	Src     image.Image
	ID      term.ImageID
	Version uint64
	Fit     term.ImageFit
}

// ResourceNode is a picture that a RunNode's program reads at its own
// size, laying it out as it chooses: imageSrcNSize is the picture's size in
// pixels, and imageSrcNAt takes a position in the picture's pixels, from
// its top-left corner, and is transparent outside it. A ResourceNode
// without pixels is a single transparent pixel. It is only valid as an
// input of a RunNode. ID identifies its pixels to the device, which
// uploads them again only when Version changes.
type ResourceNode struct {
	Src     image.Image
	ID      term.ImageID
	Version uint64
}

// CellsNode is the rendering of Snapshot, as SourceNode is of what is
// being shaded, for a screen kept past the Draw that showed it. ID
// identifies the rendering to the device, which renders it once per ID.
// The pictures of Snapshot must keep their pixels for as long as the node
// is rendered, so they cannot be the renderings of a device.
type CellsNode struct {
	Snapshot *Snapshot
	ID       term.ImageID
}

// RunNode is the output of Program run with Uniforms over Inputs, which it
// reads as imageSrc0 to imageSrc3.
type RunNode struct {
	Program  *Program
	Uniforms Uniforms
	Inputs   []Node
}

// CropNode is the part of Node inside Rect.
type CropNode struct {
	Node Node
	Rect image.Rectangle
}

// PlaceNode is Under with Over scaled into Rect, where Over replaces
// Under's pixels, transparent ones included.
type PlaceNode struct {
	Over, Under Node
	Rect        image.Rectangle
}

func (SourceNode) isNode()   {}
func (SolidNode) isNode()    {}
func (PictureNode) isNode()  {}
func (ResourceNode) isNode() {}
func (CellsNode) isNode()    {}
func (RunNode) isNode()      {}
func (CropNode) isNode()     {}
func (PlaceNode) isNode()    {}

// MaxInputs is how many inputs a RunNode reads at most.
const MaxInputs = 4

// Source returns a SourceNode.
func Source() Node { return SourceNode{} }

// Solid returns a SolidNode of c.
func Solid(c term.Color) Node { return SolidNode{Color: c} }

// Picture returns a PictureNode.
func Picture(src image.Image, id term.ImageID, version uint64, fit term.ImageFit) Node {
	return PictureNode{Src: src, ID: id, Version: version, Fit: fit}
}

// Resource returns a ResourceNode.
func Resource(src image.Image, id term.ImageID, version uint64) Node {
	return ResourceNode{Src: src, ID: id, Version: version}
}

// Cells returns a CellsNode of s, which id identifies.
func Cells(s *Snapshot, id term.ImageID) Node { return CellsNode{Snapshot: s, ID: id} }

// Run returns a RunNode of p with u over inputs. It panics with more than
// MaxInputs inputs.
func Run(p *Program, u Uniforms, inputs ...Node) Node {
	if len(inputs) > MaxInputs {
		panic(fmt.Sprintf("gshader: %s runs over %d inputs, more than %d",
			p.Name(), len(inputs), MaxInputs))
	}
	return RunNode{Program: p, Uniforms: u, Inputs: inputs}
}

// Crop returns a CropNode of n inside r.
func Crop(n Node, r image.Rectangle) Node { return CropNode{Node: n, Rect: r} }

// Place returns a PlaceNode of over scaled into r of under.
func Place(over, under Node, r image.Rectangle) Node {
	return PlaceNode{Over: over, Under: under, Rect: r}
}

// Size returns the size in cells of n over a shaded area of area cells.
func Size(n Node, area image.Point) image.Point {
	switch n := n.(type) {
	case RunNode:
		for _, in := range n.Inputs {
			if _, ok := in.(ResourceNode); !ok {
				return Size(in, area)
			}
		}
		return area
	case CropNode:
		return n.Rect.Size()
	case PlaceNode:
		return Size(n.Under, area)
	default:
		return area
	}
}

// Equal reports whether a and b describe the same texture: Programs are
// compared by pointer, Pictures by ID, Version and Fit, Cells by ID, and
// Uniforms by value.
func Equal(a, b Node) bool {
	switch a := a.(type) {
	case nil:
		return b == nil
	case SourceNode:
		_, ok := b.(SourceNode)
		return ok
	case SolidNode:
		b, ok := b.(SolidNode)
		return ok && a.Color == b.Color
	case PictureNode:
		b, ok := b.(PictureNode)
		return ok && a.ID == b.ID && a.Version == b.Version && a.Fit == b.Fit
	case ResourceNode:
		b, ok := b.(ResourceNode)
		return ok && a.ID == b.ID && a.Version == b.Version
	case CellsNode:
		b, ok := b.(CellsNode)
		return ok && a.ID == b.ID
	case RunNode:
		b, ok := b.(RunNode)
		return ok && a.Program == b.Program && a.Uniforms.Equal(b.Uniforms) &&
			slices.EqualFunc(a.Inputs, b.Inputs, Equal)
	case CropNode:
		b, ok := b.(CropNode)
		return ok && a.Rect == b.Rect && Equal(a.Node, b.Node)
	case PlaceNode:
		b, ok := b.(PlaceNode)
		return ok && a.Rect == b.Rect && Equal(a.Over, b.Over) && Equal(a.Under, b.Under)
	default:
		return false
	}
}

// Walk calls fn for n and every node under it, parents first.
func Walk(n Node, fn func(Node)) {
	if n == nil {
		return
	}
	fn(n)
	switch n := n.(type) {
	case RunNode:
		for _, in := range n.Inputs {
			Walk(in, fn)
		}
	case CropNode:
		Walk(n.Node, fn)
	case PlaceNode:
		Walk(n.Over, fn)
		Walk(n.Under, fn)
	}
}

type nopShader struct{}

// Nop returns a Shader that returns what it shades.
func Nop() Shader { return nopShader{} }

func (nopShader) Shade(_, _ int, src Node) Node { return src }

type programShader struct {
	p      *Program
	u      Uniforms
	inputs []Node
}

// FromProgram returns a Shader that runs p over what it shades, which p
// reads as imageSrc0, with the uniforms of u and, set over them, Frame,
// Total and Progress. A generator need not read imageSrc0.
func FromProgram(p *Program, u Uniforms) Shader {
	return programShader{p: p, u: u}
}

// FromProgramOver returns a Shader that runs p as FromProgram does, and
// over inputs as well, which p reads as imageSrc1 on. It panics with
// more than MaxInputs-1 inputs.
func FromProgramOver(p *Program, u Uniforms, inputs ...Node) Shader {
	Run(p, nil, append([]Node{Source()}, inputs...)...)
	return programShader{p: p, u: u, inputs: inputs}
}

func (s programShader) Shade(frame, total int, src Node) Node {
	if len(s.inputs) == 0 {
		return Run(s.p, s.uniforms(frame, total), src)
	}
	return Run(s.p, s.uniforms(frame, total), append([]Node{src}, s.inputs...)...)
}

// uniforms returns s's uniforms with the time of frame of total set over
// them.
func (s programShader) uniforms(frame, total int) Uniforms {
	u := make(Uniforms, len(s.u)+3)
	for k, v := range s.u {
		u[k] = v
	}
	u[UniformFrame] = float32(frame)
	u[UniformTotal] = float32(total)
	u[UniformProgress] = Progress(frame, total)
	return u
}

type generatorShader struct {
	programShader
	inputs []Node
}

// Generator returns a Shader that runs p as FromProgram does, but over
// inputs, which p reads as imageSrc0 on, instead of over what it shades.
// It panics with more than MaxInputs inputs.
func Generator(p *Program, u Uniforms, inputs ...Node) Shader {
	Run(p, nil, inputs...)
	return generatorShader{programShader: programShader{p: p, u: u}, inputs: inputs}
}

func (s generatorShader) Shade(frame, total int, _ Node) Node {
	return Run(s.p, s.uniforms(frame, total), s.inputs...)
}

// Progress returns frame / total, or 0 when total is not positive.
func Progress(frame, total int) float32 {
	if total <= 0 {
		return 0
	}
	return float32(frame) / float32(total)
}
