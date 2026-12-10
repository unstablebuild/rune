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
	"context"
	"errors"
	"image"
	"time"

	"github.com/unstablebuild/rune-go-sdk/term"
)

// ErrUnsupported is returned by a Device for what it cannot evaluate.
var ErrUnsupported = errors.New("gshader: unsupported by device")

// Device evaluates node trees. It is valid only during the Draw whose writer
// context carries it, on that goroutine.
type Device interface {
	// Render evaluates n over size cells and returns its pixels. src is what
	// Source stands for; nil is transparent. The same key and size with an
	// Equal tree, the same src and an unchanged theme do no GPU work and
	// return the same Version. Frame.Src is valid until the next Render of
	// key, the term.Image.Src contract, and is a Rendering.
	Render(key term.ImageID, size image.Point, src *Snapshot, n Node) (Frame, error)
}

// Rendering is a picture a Device rendered, as Frame.Src is.
type Rendering interface {
	image.Image
	// ShaderRendering marks the picture as a Device's. It does nothing.
	ShaderRendering()
}

// IsRendering reports whether img is a Rendering, or a term.ShaderImage
// that a host renders. Reading the pixels of one may copy them back from
// the GPU, those of the other are not there to read, and a frame need not
// read them to paint inside the line of a shader image, which paints it
// itself.
func IsRendering(img image.Image) bool {
	switch img.(type) {
	case Rendering, *term.ShaderImage:
		return true
	}
	return false
}

// Animator is a Device that plays the animations of generators by itself,
// so that their frames cost no Draw of everything else on the screen.
type Animator interface {
	Device
	// Animate renders the frame of a at now over size cells, as Render
	// does over no src, and then renders the frames that follow into the
	// same Frame.Src as they come due, with no Draw. It plays until a
	// Draw goes by without an Animate of key at size, and asks for a Draw
	// once a run that does not loop is over.
	Animate(key term.ImageID, size image.Point, a Animation, now time.Time) (Frame, error)
}

// Snapshot is the rendering of a component, which a SourceNode stands for:
// its cells and the placements drawn over them.
type Snapshot struct {
	Cells  [][]term.Cell
	Images []term.Image
}

// crop returns the part of s inside r, which is inside s's cells, as
// seen from r's corner.
func (s *Snapshot) crop(r image.Rectangle) *Snapshot {
	cells := make([][]term.Cell, 0, r.Dy())
	for _, row := range s.Cells[r.Min.Y:r.Max.Y] {
		cells = append(cells, row[r.Min.X:r.Max.X])
	}
	var images []term.Image
	for _, img := range s.Images {
		if img, ok := img.Clipped(r); ok {
			images = append(images, img.Translated(term.Coordinates{X: -r.Min.X, Y: -r.Min.Y}))
		}
	}
	return &Snapshot{Cells: cells, Images: images}
}

// Frame is the result of a Render, to be drawn as a term.Image with the
// same Src, ID and Version.
type Frame struct {
	Src     image.Image
	ID      term.ImageID
	Version uint64
}

type deviceKey struct{}

// ContextWithDevice returns ctx carrying d.
func ContextWithDevice(ctx context.Context, d Device) context.Context {
	return context.WithValue(ctx, deviceKey{}, d)
}

// DeviceFromContext returns the Device ctx carries, reporting false when it
// carries none.
func DeviceFromContext(ctx context.Context) (Device, bool) {
	if ctx == nil {
		return nil, false
	}
	d, ok := ctx.Value(deviceKey{}).(Device)
	return d, ok && d != nil
}
