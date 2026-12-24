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

package shaderdevice

import (
	"context"
	"image"
	"image/color"
	"testing"
	"time"

	ebiten "github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/benchdraw"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/cell"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/imageuri/imageuritest"
)

const generatorSrc = `//kage:unit pixels

package main

var Progress float
var Resolution vec2
var Tint vec4

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	return Tint * Progress * dstPos.x / Resolution.x
}
`

const blendSrc = `//kage:unit pixels

package main

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	return imageSrc0At(srcPos) + imageSrc1At(srcPos)
}
`

var (
	px      = cell.PixelSize{Width: 10, Height: 20}
	black   = Theme{Background: color.RGBA{A: 0xff}, Foreground: color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}}
	white   = Theme{Background: color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, Foreground: color.RGBA{A: 0xff}}
	area    = image.Pt(8, 4)
	gen     = gshader.MustProgram("generator.kage", []byte(generatorSrc))
	blend   = gshader.MustProgram("blend.kage", []byte(blendSrc))
	tintRed = gshader.Uniforms{"Tint": term.ColorRed, "Progress": float32(1)}
	// drawTime is when the draws of frame end.
	drawTime = time.Unix(100, 0)
)

// frame runs fn between a Begin and End of d, in a benchdraw frame.
func frame(t testing.TB, d *Device, px cell.PixelSize, theme Theme, fn func()) {
	t.Helper()
	frameAt(t, d, px, theme, drawTime, fn)
}

// frameAt is frame for a draw that ends at now.
func frameAt(t testing.TB, d *Device, px cell.PixelSize, theme Theme, now time.Time, fn func()) {
	t.Helper()
	benchdraw.BeginFrame(t)
	defer benchdraw.EndFrame(t)
	d.Begin(px, theme)
	defer d.End(now)
	fn()
}

func newDevice(t *testing.T) *Device {
	d := New(nil)
	t.Cleanup(d.Close)
	return d
}

func render(t *testing.T, d *Device, key term.ImageID, size image.Point, n gshader.Node) gshader.Frame {
	t.Helper()
	f, err := d.Render(key, size, nil, n)
	require.NoError(t, err)
	return f
}

func TestDeviceReusesEqualTrees(t *testing.T) {
	d := newDevice(t)
	key := term.NewImageID()
	var first gshader.Frame
	frame(t, d, px, black, func() {
		first = render(t, d, key, area, gshader.Run(gen, tintRed))
		assert.Equal(t, image.Rect(0, 0, 80, 80), first.Src.Bounds())
		assert.Equal(t, uint64(1), first.Version)
		again := render(t, d, key, area, gshader.Run(gen, gshader.Uniforms{"Tint": term.ColorRed, "Progress": float32(1)}))
		assert.Equal(t, first, again, "an Equal tree returns the same frame")
	})
	assert.Equal(t, stats{compiles: 1, renders: 1, passes: 1}, d.stats)

	frame(t, d, px, black, func() {
		assert.Equal(t, first, render(t, d, key, area, gshader.Run(gen, tintRed)),
			"and does no GPU work in later draws")
		next := render(t, d, key, area, gshader.Run(gen, gshader.Uniforms{"Tint": term.ColorBlue}))
		assert.Equal(t, first.ID, next.ID, "the same target")
		assert.Equal(t, uint64(2), next.Version, "a new version")
	})
	assert.Equal(t, stats{compiles: 1, renders: 2, passes: 2}, d.stats, "one compile per program")
}

func TestDeviceRerenders(t *testing.T) {
	tree := gshader.Run(gen, tintRed)
	tests := []struct {
		name      string
		px        cell.PixelSize
		theme     Theme
		size      image.Point
		key       bool
		invalid   bool
		want      int
		wantNewID bool
	}{
		{name: "nothing changed", px: px, theme: black, size: area, want: 1},
		{name: "the theme changed", px: px, theme: white, size: area, want: 2},
		{name: "invalidated", px: px, theme: black, size: area, invalid: true, want: 2},
		{name: "the pixel size changed", px: cell.PixelSize{Width: 8, Height: 16}, theme: black, size: area, want: 2, wantNewID: true},
		{name: "the size changed", px: px, theme: black, size: image.Pt(9, 4), want: 2, wantNewID: true},
		{name: "another key", px: px, theme: black, size: area, key: true, want: 2, wantNewID: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDevice(t)
			key := term.NewImageID()
			var first gshader.Frame
			frame(t, d, px, black, func() { first = render(t, d, key, area, tree) })
			if tt.invalid {
				d.Invalidate()
			}
			if tt.key {
				key = term.NewImageID()
			}
			var second gshader.Frame
			frame(t, d, tt.px, tt.theme, func() { second = render(t, d, key, tt.size, tree) })
			assert.Equal(t, tt.want, d.stats.renders)
			assert.Equal(t, tt.wantNewID, first.ID != second.ID)
		})
	}
}

func TestDeviceEndFreesWhatADrawDidNotUse(t *testing.T) {
	d := newDevice(t)
	kept, dropped := term.NewImageID(), term.NewImageID()
	other := gshader.MustProgram("other.kage", []byte(blendSrc))
	pic := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var keptFrame, droppedFrame gshader.Frame
	frame(t, d, px, black, func() {
		keptFrame = render(t, d, kept, area, gshader.Run(gen, tintRed))
		droppedFrame = render(t, d, dropped, area, gshader.Run(other, nil, gshader.Picture(pic, 1, 1, term.ImageFitFill)))
	})
	require.Len(t, d.targets, 2)
	require.Len(t, d.programs, 2)
	require.Len(t, d.pictures, 1)

	frame(t, d, px, black, func() { render(t, d, kept, area, gshader.Run(gen, tintRed)) })
	assert.Len(t, d.targets, 1)
	assert.Len(t, d.programs, 1, "a cached rendering keeps its program")
	assert.Contains(t, d.programs, gen)
	assert.Empty(t, d.pictures)
	_, ok := Texture(keptFrame.Src)
	assert.True(t, ok)
	_, ok = Texture(droppedFrame.Src)
	assert.False(t, ok, "a freed rendering has no texture")
	assert.Equal(t, color.RGBA{}, droppedFrame.Src.At(0, 0), "and reads as transparent")

	frameAt(t, d, px, black, drawTime.Add(scratchIdle), func() {})
	assert.Empty(t, d.targets)
	assert.Empty(t, d.programs)
	assert.Empty(t, d.scratch, "idle scratch textures are freed")
}

func TestDeviceKeepsScratchTexturesBetweenRenders(t *testing.T) {
	tree := func(tint term.Color) gshader.Node {
		return gshader.Run(blend, nil,
			gshader.Run(gen, gshader.Uniforms{"Tint": tint, "Progress": float32(1)}), gshader.Source())
	}
	const frameEvery = 30 * time.Millisecond
	steps := []struct {
		name        string
		at          time.Duration
		tint        term.Color
		wantAllocs  int
		wantScratch int
	}{
		{name: "a render allocates one per input", tint: term.ColorRed, wantAllocs: 2, wantScratch: 2},
		{name: "a draw that reuses the rendering keeps them", at: frameEvery, tint: term.ColorRed, wantAllocs: 2, wantScratch: 2},
		{name: "for the next render", at: 2 * frameEvery, tint: term.ColorBlue, wantAllocs: 2, wantScratch: 2},
		{name: "and while they are not idle", at: 2*frameEvery + scratchIdle - 1, tint: term.ColorBlue, wantAllocs: 2, wantScratch: 2},
		{name: "idle ones are freed", at: 2*frameEvery + scratchIdle, tint: term.ColorBlue, wantAllocs: 2},
		{name: "and allocated again", at: 2 * scratchIdle, tint: term.ColorGreen, wantAllocs: 4, wantScratch: 2},
	}
	d := newDevice(t)
	key := term.NewImageID()
	for _, s := range steps {
		frameAt(t, d, px, black, drawTime.Add(s.at), func() { render(t, d, key, area, tree(s.tint)) })
		assert.Equal(t, s.wantAllocs, d.stats.allocs, "%s: allocs", s.name)
		assert.Len(t, d.scratch[image.Pt(80, 80)], s.wantScratch, "%s: scratch", s.name)
	}
}

func TestDeviceErrors(t *testing.T) {
	bad := gshader.MustProgram("bad.kage", []byte("//kage:unit pixels\n\npackage main\n\n"+
		"func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {\n\treturn undefined\n}\n"))
	tests := []struct {
		name    string
		size    image.Point
		src     *gshader.Snapshot
		tree    gshader.Node
		wantErr string
		wantIs  error
	}{
		{name: "a uniform of the wrong type", size: area, tree: gshader.Run(gen, gshader.Uniforms{"Tint": float32(1)}),
			wantErr: "generator.kage: uniform Tint: a vec4 takes 4 values, got 1"},
		{name: "a uniform deep down", size: area, tree: gshader.Run(blend, nil, gshader.Source(), gshader.Run(gen, gshader.Uniforms{"Resolution": term.ColorRed})),
			wantErr: "a vec2 cannot be set to a colour"},
		{name: "a compile error", size: area, tree: gshader.Run(bad, nil), wantErr: "bad.kage: "},
		{name: "an empty area", size: image.Pt(0, 4), tree: gshader.Source(), wantErr: "cannot render 0x80 pixels"},
		{name: "a huge area", size: image.Pt(2000, 1), tree: gshader.Source(), wantErr: "20000x20 pixels is larger than 16384x16384"},
		{name: "an empty crop", size: area, tree: gshader.Crop(gshader.Source(), image.Rect(2, 2, 2, 3)), wantErr: "cannot render 0x20 pixels"},
		{name: "a source with nothing to render it", size: area, src: &gshader.Snapshot{}, tree: gshader.Source(), wantIs: gshader.ErrUnsupported},
		{
			name: "a resource outside a run", size: area,
			tree:    gshader.Crop(gshader.Resource(image.NewRGBA(image.Rect(0, 0, 2, 2)), 1, 1), image.Rect(0, 0, 1, 1)),
			wantErr: "a resource is only an input of a run",
		},
		{
			name: "a huge resource", size: area,
			tree:    gshader.Run(blend, nil, gshader.Resource(image.NewRGBA(image.Rect(0, 0, 16385, 1)), 1, 1)),
			wantErr: "16385x1 pixels is larger than 16384x16384",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDevice(t)
			frame(t, d, px, black, func() {
				var err error
				require.NotPanics(t, func() { _, err = d.Render(1, tt.size, tt.src, tt.tree) })
				if tt.wantIs != nil {
					require.ErrorIs(t, err, tt.wantIs)
				} else {
					require.ErrorContains(t, err, tt.wantErr)
				}
			})
		})
	}
}

func TestDeviceCachesCompileErrors(t *testing.T) {
	bad := gshader.MustProgram("bad.kage", []byte("//kage:unit pixels\n\npackage main\n\n"+
		"func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {\n\treturn 1\n}\n"))
	d := newDevice(t)
	for range 3 {
		frame(t, d, px, black, func() {
			_, err := d.Render(1, area, nil, gshader.Run(bad, nil))
			require.ErrorContains(t, err, "bad.kage")
		})
	}
	assert.Equal(t, 1, d.stats.compiles)
}

func TestDeviceRendersSnapshots(t *testing.T) {
	cells := func(ch rune) [][]term.Cell {
		return [][]term.Cell{{{Ch: ch}, {Ch: 'b'}}, {{Ch: 'c'}, {Ch: 'd'}}}
	}
	pic := image.NewRGBA(image.Rect(0, 0, 1, 1))
	placed := func(version uint64, src image.Image) []term.Image {
		return []term.Image{{Src: src, ID: 7, Version: version, Width: 1, Height: 1}}
	}
	filter := gshader.Run(blend, nil, gshader.Source(), gshader.Source())
	type step struct {
		src         *gshader.Snapshot
		tree        gshader.Node
		wantSources int
		wantRenders int
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{
			name:  "rendered once for every source a tree reads",
			steps: []step{{src: &gshader.Snapshot{Cells: cells('a')}, tree: filter, wantSources: 1, wantRenders: 1}},
		},
		{
			name:  "not rendered for a tree that does not read it",
			steps: []step{{src: &gshader.Snapshot{Cells: cells('a')}, tree: gshader.Run(gen, tintRed), wantRenders: 1}},
		},
		{
			name: "not rendered for a program that does not read the input it is",
			steps: []step{
				{src: &gshader.Snapshot{Cells: cells('a')}, tree: gshader.Run(gen, tintRed, gshader.Source()), wantRenders: 1},
				{src: &gshader.Snapshot{Cells: cells('z')}, tree: gshader.Run(gen, tintRed, gshader.Source()), wantRenders: 1},
			},
		},
		{
			name: "equal cells and pictures reuse the rendering",
			steps: []step{
				{src: &gshader.Snapshot{Cells: cells('a'), Images: placed(1, pic)}, tree: filter, wantSources: 1, wantRenders: 1},
				{src: &gshader.Snapshot{Cells: cells('a'), Images: placed(1, image.NewRGBA(pic.Rect))}, tree: filter, wantSources: 1, wantRenders: 1},
			},
		},
		{
			name: "changed cells render again",
			steps: []step{
				{src: &gshader.Snapshot{Cells: cells('a')}, tree: filter, wantSources: 1, wantRenders: 1},
				{src: &gshader.Snapshot{Cells: cells('z')}, tree: filter, wantSources: 2, wantRenders: 2},
			},
		},
		{
			name: "a changed picture renders again",
			steps: []step{
				{src: &gshader.Snapshot{Cells: cells('a'), Images: placed(1, pic)}, tree: filter, wantSources: 1, wantRenders: 1},
				{src: &gshader.Snapshot{Cells: cells('a'), Images: placed(2, pic)}, tree: filter, wantSources: 2, wantRenders: 2},
			},
		},
		{
			name: "losing the snapshot renders again",
			steps: []step{
				{src: &gshader.Snapshot{Cells: cells('a')}, tree: filter, wantSources: 1, wantRenders: 1},
				{tree: filter, wantSources: 1, wantRenders: 2},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := New(func(dst *ebiten.Image, _ [][]term.Cell, _ []term.Image) {
				assert.Equal(t, image.Rect(0, 0, 20, 40), dst.Bounds(), "the size of the cells")
			})
			t.Cleanup(d.Close)
			for i, s := range tt.steps {
				frame(t, d, px, black, func() {
					_, err := d.Render(1, image.Pt(2, 2), s.src, s.tree)
					require.NoError(t, err)
				})
				assert.Equal(t, s.wantSources, d.stats.sources, "step %d: sources", i)
				assert.Equal(t, s.wantRenders, d.stats.renders, "step %d: renders", i)
			}
		})
	}
}

func TestDeviceKeepsACopyOfTheSnapshot(t *testing.T) {
	d := New(func(*ebiten.Image, [][]term.Cell, []term.Image) {})
	t.Cleanup(d.Close)
	filter := gshader.Run(blend, nil, gshader.Source(), gshader.Source())
	cells := [][]term.Cell{{{Ch: 'a'}}}
	frame(t, d, px, black, func() {
		render := func() {
			_, err := d.Render(1, image.Pt(1, 1), &gshader.Snapshot{Cells: cells}, filter)
			require.NoError(t, err)
		}
		render()
		cells[0][0].Ch = 'b'
		render()
	})
	assert.Equal(t, 2, d.stats.sources, "a writer reusing its cells changes them under the device")
}

func TestDeviceRendersKeptCellsOncePerID(t *testing.T) {
	type rendering struct {
		ch     rune
		bounds image.Rectangle
	}
	var rendered []rendering
	d := New(func(dst *ebiten.Image, cells [][]term.Cell, _ []term.Image) {
		rendered = append(rendered, rendering{cells[0][0].Ch, dst.Bounds()})
	})
	t.Cleanup(d.Close)
	kept := &gshader.Snapshot{Cells: [][]term.Cell{{{Ch: 'k'}, {Ch: 'k'}, {Ch: 'k'}}}}
	id := term.NewImageID()
	tree := func(progress float32) gshader.Node {
		return gshader.Run(blend, gshader.Uniforms{"Progress": progress}, gshader.Source(), gshader.Cells(kept, id))
	}
	live := &gshader.Snapshot{Cells: [][]term.Cell{{{Ch: 'l'}, {Ch: 'l'}}, {{Ch: 'l'}, {Ch: 'l'}}}}
	frame(t, d, px, black, func() {
		_, err := d.Render(1, image.Pt(2, 2), live, tree(0))
		require.NoError(t, err)
		_, err = d.Render(1, image.Pt(2, 2), live, tree(0.5))
		require.NoError(t, err)
	})
	source, keptCells := rendering{'l', image.Rect(0, 0, 20, 40)}, rendering{'k', image.Rect(0, 0, 30, 20)}
	assert.Equal(t, []rendering{source, keptCells, source}, rendered,
		"the source at the size of the area every render, the kept cells at their own once")
	frame(t, d, px, black, func() {
		_, err := d.Render(1, image.Pt(2, 2), live, tree(1))
		require.NoError(t, err)
	})
	assert.Equal(t, []rendering{source, keptCells, source, source}, rendered, "nor again in later draws")
	require.Len(t, d.kept, 1)

	d.Invalidate()
	frame(t, d, px, black, func() {
		_, err := d.Render(1, image.Pt(2, 2), live, tree(1))
		require.NoError(t, err)
	})
	assert.Equal(t, []rendering{source, keptCells, source, source, source, keptCells}, rendered,
		"until the theme changes")

	frame(t, d, px, black, func() {})
	assert.Empty(t, d.kept, "a draw that does not use them frees them")
}

func TestDeviceRenderOutsideADraw(t *testing.T) {
	d := newDevice(t)
	_, err := d.Render(1, area, nil, gshader.Source())
	require.ErrorIs(t, err, errOutsideDraw)
	frame(t, d, px, black, func() {})
	_, err = d.Render(1, area, nil, gshader.Source())
	require.ErrorIs(t, err, errOutsideDraw, "nor after End")
}

func TestDeviceEvaluatesEveryNode(t *testing.T) {
	pic := image.NewRGBA(image.Rect(0, 0, 3, 5))
	logo := image.NewRGBA(image.Rect(0, 0, 400, 7))
	small := image.Rect(1, 1, 4, 3)
	tests := []struct {
		name       string
		tree       gshader.Node
		wantPasses int
	}{
		{name: "a transparent source", tree: gshader.Source()},
		{name: "a solid", tree: gshader.Solid(term.ColorRed)},
		{name: "a filled picture", tree: gshader.Picture(pic, 1, 1, term.ImageFitFill)},
		{name: "a contained picture", tree: gshader.Picture(pic, 1, 1, term.ImageFitContain)},
		{name: "a tiled picture", tree: gshader.Picture(pic, 1, 1, term.ImageFitTile)},
		{name: "a picture without pixels", tree: gshader.Picture(nil, 1, 1, term.ImageFitFill)},
		{name: "a crop scaled to the area", tree: gshader.Crop(gshader.Solid(term.ColorRed), small)},
		{name: "a crop partly outside", tree: gshader.Crop(gshader.Source(), image.Rect(6, 2, 10, 6))},
		{name: "a place", tree: gshader.Place(gshader.Solid(term.ColorRed), gshader.Source(), small)},
		{name: "a place outside", tree: gshader.Place(gshader.Solid(term.ColorRed), gshader.Source(), image.Rect(20, 20, 30, 30))},
		{
			name:       "inputs of another size are scaled to the first",
			tree:       gshader.Run(blend, nil, gshader.Crop(gshader.Source(), small), gshader.Source()),
			wantPasses: 1,
		},
		{
			name:       "nested runs",
			tree:       gshader.Run(blend, nil, gshader.Run(gen, tintRed), gshader.Run(gen, tintRed, gshader.Crop(gshader.Source(), small))),
			wantPasses: 3,
		},
		{
			name:       "resources of other sizes than the run and each other",
			tree:       gshader.Run(blend, nil, gshader.Resource(pic, 1, 1), gshader.Resource(logo, 2, 1)),
			wantPasses: 1,
		},
		{
			name:       "a resource without pixels",
			tree:       gshader.Run(blend, nil, gshader.Resource(nil, 1, 1), gshader.Resource(pic, 2, 1)),
			wantPasses: 1,
		},
		{
			name:       "a resource beside an input scaled to the run",
			tree:       gshader.Run(blend, nil, gshader.Run(gen, tintRed, gshader.Crop(gshader.Source(), small)), gshader.Resource(logo, 1, 1)),
			wantPasses: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDevice(t)
			frame(t, d, px, black, func() {
				var f gshader.Frame
				require.NotPanics(t, func() { f = render(t, d, 1, area, tt.tree) })
				assert.Equal(t, image.Rect(0, 0, 80, 80), f.Src.Bounds(), "a root of another size is scaled to the area")
			})
			assert.Equal(t, tt.wantPasses, d.stats.passes)
		})
	}
}

// shaderFunc is a gshader.Shader of the frames a function makes.
type shaderFunc func(frame, total int) gshader.Node

func (f shaderFunc) Shade(frame, total int, _ gshader.Node) gshader.Node { return f(frame, total) }

// advance runs d.Advance at now in a benchdraw frame, outside a draw of d.
func advance(t *testing.T, d *Device, now time.Time) (changed, stopped bool, next time.Time) {
	t.Helper()
	benchdraw.BeginFrame(t)
	defer benchdraw.EndFrame(t)
	return d.Advance(now)
}

func TestDeviceAnimatePlaysBetweenDraws(t *testing.T) {
	d := newDevice(t)
	key := term.NewImageID()
	start := time.Unix(100, 0)
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	var shaded []int
	anim := gshader.Animation{
		Shader: shaderFunc(func(frame, total int) gshader.Node {
			shaded = append(shaded, frame)
			return gshader.Run(gen, gshader.Uniforms{"Progress": gshader.Progress(frame, total)})
		}),
		Start: start, FPS: 10, Total: 10, Loop: true,
	}
	animate := func(now time.Time) (f gshader.Frame) {
		frame(t, d, px, black, func() {
			var err error
			f, err = d.Animate(key, area, anim, now)
			require.NoError(t, err)
		})
		return f
	}

	require.False(t, d.Playing())
	first := animate(at(0))
	assert.Equal(t, uint64(1), first.Version)
	assert.True(t, d.Playing())
	target := d.targets[targetKey{key: key, size: image.Pt(80, 80)}]

	changed, stopped, next := advance(t, d, at(50))
	assert.False(t, changed, "a frame that is not due yet")
	assert.False(t, stopped)
	assert.Equal(t, at(100), next)
	assert.Equal(t, []int{0}, shaded, "is not asked for")

	changed, _, next = advance(t, d, at(120))
	assert.True(t, changed, "a frame that is due")
	assert.Equal(t, at(200), next)
	assert.Equal(t, []int{0, 1}, shaded)
	assert.Equal(t, first, gshader.Frame{Src: target.out, ID: target.id, Version: 1}, "is rendered into the same picture")
	assert.Equal(t, uint64(2), target.version)
	assert.Equal(t, 2, d.stats.renders)

	again := animate(at(130))
	assert.Equal(t, uint64(2), again.Version, "a draw at the frame it plays renders nothing")
	assert.Equal(t, 2, d.stats.renders)
	changed, _, _ = advance(t, d, at(1010))
	assert.True(t, changed, "and it keeps playing, around the loop")
	assert.Equal(t, 0, shaded[len(shaded)-1])

	frame(t, d, px, black, func() { render(t, d, key, area, gshader.Run(gen, tintRed)) })
	assert.False(t, d.Playing(), "a draw that renders it stops it")
	renders := d.stats.renders
	changed, stopped, next = advance(t, d, at(2000))
	assert.Equal(t, []any{false, false, time.Time{}}, []any{changed, stopped, next})
	assert.Equal(t, renders, d.stats.renders)
}

func TestDeviceAnimateStops(t *testing.T) {
	start := time.Unix(100, 0)
	progress := func(frame, total int) gshader.Node {
		return gshader.Run(gen, gshader.Uniforms{"Progress": gshader.Progress(frame, total)})
	}
	tests := []struct {
		name string
		loop bool
		sh   shaderFunc
		// between runs after the draw that animates, before Advance.
		between     func(t *testing.T, d *Device)
		wantChanged bool
		wantStopped bool
		wantPlaying bool
		wantErr     string
	}{
		{name: "playing", loop: true, sh: progress, wantChanged: true, wantPlaying: true},
		{name: "a run that is over asks for a draw", sh: progress, wantStopped: true},
		{
			name: "a draw that does not place it", loop: true, sh: progress,
			between: func(t *testing.T, d *Device) { frame(t, d, px, black, func() {}) },
		},
		{
			// The draw that follows renders it for the new theme.
			name: "a theme that changed waits for a draw", loop: true, sh: progress,
			between:     func(_ *testing.T, d *Device) { d.Invalidate() },
			wantPlaying: true,
		},
		{
			name: "a frame that fails asks for a draw, which gets the error", loop: true,
			sh: func(frame, total int) gshader.Node {
				if frame == 0 {
					return progress(frame, total)
				}
				return gshader.Run(gen, gshader.Uniforms{"Tint": float32(1)})
			},
			wantStopped: true,
			wantErr:     "generator.kage: uniform Tint",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDevice(t)
			anim := gshader.Animation{Shader: tt.sh, Start: start, FPS: 10, Total: 10, Loop: tt.loop}
			frame(t, d, px, black, func() {
				_, err := d.Animate(1, area, anim, start)
				require.NoError(t, err)
			})
			if tt.between != nil {
				tt.between(t, d)
			}
			later := start.Add(1500 * time.Millisecond)
			changed, stopped, _ := advance(t, d, later)
			assert.Equal(t, tt.wantChanged, changed, "changed")
			assert.Equal(t, tt.wantStopped, stopped, "stopped")
			assert.Equal(t, tt.wantPlaying, d.Playing(), "playing")
			if tt.wantErr != "" {
				frame(t, d, px, black, func() {
					_, err := d.Animate(1, area, anim, later)
					require.ErrorContains(t, err, tt.wantErr)
				})
			}
		})
	}
}

func TestDeviceSkipsInputsAProgramDoesNotRead(t *testing.T) {
	pic := image.NewRGBA(image.Rect(0, 0, 3, 5))
	small := image.Rect(1, 1, 4, 3)
	tests := []struct {
		name        string
		tree        gshader.Node
		wantPasses  int
		wantUploads int
		wantScratch int
	}{
		{name: "the source of a generator", tree: gshader.Run(gen, tintRed, gshader.Source()), wantPasses: 1},
		{name: "a run", tree: gshader.Run(gen, tintRed, gshader.Run(gen, tintRed)), wantPasses: 1},
		{name: "a picture", tree: gshader.Run(gen, tintRed, gshader.Picture(pic, 1, 1, term.ImageFitFill)), wantPasses: 1},
		{name: "a resource", tree: gshader.Run(gen, tintRed, gshader.Resource(pic, 1, 1)), wantPasses: 1},
		{
			name:       "an input that only gives the run its size",
			tree:       gshader.Run(gen, tintRed, gshader.Crop(gshader.Source(), small)),
			wantPasses: 1,
			// The run is the size of the crop, and is scaled to the area.
			wantScratch: 1,
		},
		{
			name:        "an input it reads is still evaluated",
			tree:        gshader.Run(blend, nil, gshader.Run(gen, tintRed), gshader.Picture(pic, 1, 1, term.ImageFitFill)),
			wantPasses:  2,
			wantUploads: 1,
			wantScratch: 2,
		},
		{
			name:        "a resource it reads is uploaded, and never scaled",
			tree:        gshader.Run(blend, nil, gshader.Run(gen, tintRed), gshader.Resource(pic, 1, 1)),
			wantPasses:  2,
			wantUploads: 1,
			wantScratch: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDevice(t)
			scratch := 0
			frame(t, d, px, black, func() {
				render(t, d, 1, area, tt.tree)
				for _, free := range d.scratch {
					scratch += len(free)
				}
			})
			assert.Equal(t, tt.wantPasses, d.stats.passes, "passes")
			assert.Equal(t, tt.wantUploads, d.stats.uploads, "uploads")
			assert.Equal(t, tt.wantScratch, scratch, "textures inputs were evaluated into")
		})
	}
}

func TestDeviceUploadsPicturesOnce(t *testing.T) {
	d := newDevice(t)
	pic := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	id := term.NewImageID()
	frame(t, d, px, black, func() {
		render(t, d, 1, area, gshader.Picture(pic, id, 1, term.ImageFitFill))
		render(t, d, 2, area, gshader.Picture(pic, id, 1, term.ImageFitContain))
	})
	assert.Equal(t, 1, d.stats.uploads)
	frame(t, d, px, black, func() {
		render(t, d, 1, area, gshader.Picture(pic, id, 2, term.ImageFitFill))
	})
	assert.Equal(t, 2, d.stats.uploads, "a new version is uploaded")

	var gpu gshader.Frame
	frame(t, d, px, black, func() {
		gpu = render(t, d, 3, area, gshader.Solid(term.ColorRed))
		render(t, d, 4, area, gshader.Picture(gpu.Src, gpu.ID, gpu.Version, term.ImageFitFill))
	})
	assert.Equal(t, 2, d.stats.uploads, "a rendering is drawn from the GPU")

	frame(t, d, px, black, func() {
		render(t, d, 5, area, gshader.Picture(pic, id, 3, term.ImageFitFill))
		render(t, d, 6, area, gshader.Run(blend, nil, gshader.Resource(pic, id, 3)))
	})
	assert.Equal(t, 3, d.stats.uploads, "a resource shares the pixels of the picture of its id")
	renders := d.stats.renders
	frame(t, d, px, black, func() {
		render(t, d, 6, area, gshader.Run(blend, nil, gshader.Resource(pic, id, 3)))
	})
	assert.Equal(t, renders, d.stats.renders, "the rendering is reused")
	assert.Contains(t, d.pictures, id, "a rendering that is reused keeps its resources")
}

func TestDeviceAnimatesAShaderFrameOncePerTick(t *testing.T) {
	const edge, width, height = "file:///edge.kage", 202, 6
	program := gshader.MustProgram("edge.kage", []byte(`//kage:unit pixels

package main

var Progress float
var InsideColor vec4

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	return InsideColor * Progress
}
`))
	cfg := tcomponent.DefaultWindowManagerConfig()
	cfg.WindowBar = false
	// A window Rune paints inside its frame's lines would read the
	// picture of each line.
	cfg.Background = tcomponent.WindowBackground{Attr: term.Attributes{Bg: term.ColorNavy}}
	cfg.FrameCharSet.Graphics = component.FrameCharSetGraphics{HorizontalTop: edge}
	cfg.FrameGraphicsImages = imageuritest.NewAssetCache(map[string]imageuri.Asset{edge: {Program: program}})
	cfg.Interrupter = term.NopInterrupter()
	wm, _ := tcomponent.NewWindowManager(&component.TestComponent{Ch: 'x'}, cfg)
	t.Cleanup(func() { assert.NoError(t, wm.Close()) })
	wm.Resize(width, height)

	d := newDevice(t)
	w := &placements{
		Writer: term.NewStringWriter(width, height),
		ctx:    cell.ContextWithPixelSize(gshader.ContextWithDevice(context.Background(), d), px),
	}
	frame(t, d, px, black, func() { wm.Draw(w) })
	// The window's colour goes under the text, and the line over it.
	require.Len(t, w.images, 2*(width-2), "the edge covers every cell between the corners")
	assert.Len(t, d.targets, 2, "one rendering of each for every cell of the edge")
	// Past every frame the draw went through, which follows the clock.
	ticks := time.Now().Add(time.Second)
	renders := d.stats.renders
	for i := 1; i <= 5; i++ {
		changed, _, _ := advance(t, d, ticks.Add(time.Duration(i)*time.Second/gshader.DefaultFPS))
		assert.True(t, changed, "tick %d", i)
		assert.Equal(t, renders+2*i, d.stats.renders, "tick %d renders each once", i)
	}
	for _, img := range w.images {
		require.IsType(t, &Image{}, img.Src)
		assert.Zero(t, img.Src.(*Image).reads, "nothing reads the rendering back from the GPU")
	}
}

// placements records the pictures placed on it, in the context ctx.
type placements struct {
	term.Writer
	ctx    context.Context
	images []term.Image
}

func (w *placements) Context() context.Context { return w.ctx }

func (w *placements) DrawImage(img term.Image) bool {
	w.images = append(w.images, img)
	return true
}

func TestDeviceDefaults(t *testing.T) {
	d := newDevice(t)
	d.Begin(px, black)
	d.End(drawTime)
	assert.Equal(t, gshader.Defaults{
		Resolution: [2]float32{80, 60}, CellSize: [2]float32{10, 20},
		Background: black.Background, Foreground: black.Foreground,
	}, d.defaults(image.Pt(80, 60)))
}

func TestDeviceResolve(t *testing.T) {
	d := newDevice(t)
	d.Begin(px, black)
	d.End(drawTime)
	assert.Equal(t, black.Background, d.resolve(term.ColorDefault))
	assert.Equal(t, color.RGBA{R: 0x12, G: 0x34, B: 0x56, A: 0xff}, d.resolve(term.NewHexColor(0x123456)))

	themed := black
	themed.Resolve = func(term.Color) color.RGBA { return color.RGBA{G: 1} }
	d.Begin(px, themed)
	d.End(drawTime)
	assert.Equal(t, color.RGBA{G: 1}, d.resolve(term.ColorRed))
}

func TestContainRect(t *testing.T) {
	tests := []struct {
		name      string
		src, area image.Rectangle
		want      image.Rectangle
	}{
		{name: "same aspect", src: image.Rect(0, 0, 10, 10), area: image.Rect(0, 0, 100, 100), want: image.Rect(0, 0, 100, 100)},
		{name: "wide", src: image.Rect(0, 0, 20, 10), area: image.Rect(0, 0, 100, 100), want: image.Rect(0, 25, 100, 75)},
		{name: "tall", src: image.Rect(0, 0, 10, 20), area: image.Rect(10, 0, 110, 100), want: image.Rect(35, 0, 85, 100)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, containRect(tt.src, tt.area))
		})
	}
}

func TestCompile(t *testing.T) {
	require.NoError(t, Compile([]byte(generatorSrc)))
	require.Error(t, Compile([]byte("//kage:unit pixels\n\npackage main\n\nfunc Fragment() {}")))
}
