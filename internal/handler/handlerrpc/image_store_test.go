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

package handlerrpc

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/handler/handlerrpc"
	"github.com/unstablebuild/rune-go-sdk/term"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/imageuri/imageuritest"
	"unstable.build/rune/internal/handler/handlerrpc/handlerrpctest"
)

func newTestImageStore(t *testing.T, maxBytes uint64, stream bool) *imageStore {
	t.Helper()
	st := &imageStore{
		cfg: GraphicsConfig{
			ArenaRoot:    t.TempDir(),
			StreamPixels: stream,
			MaxBytes:     maxBytes,
		},
		enabled: true,
		log:     func(log.Level, string, ...any) {},
	}
	require.NotNil(t, st.graphics(pixelSize{width: 8, height: 16}))
	require.Equal(t, stream, st.root == nil)
	t.Cleanup(st.close)
	return st
}

func (st *imageStore) apply(resp *handlerrpc.DrawStreamResponse) {
	jobs := st.plan(resp)
	readUploads(jobs)
	st.commit(resp, jobs)
}

func (st *imageStore) drawnIDs(t *testing.T, pix []byte) []uint64 {
	t.Helper()
	w := new(handlerrpctest.ImageRecorder)
	st.beginDraw()
	st.draw(w, []*handlerrpc.ImagePlacement{
		{Id: 1, Version: 1, Width: 1, Height: 1},
		{Id: 2, Version: 1, Width: 1, Height: 1},
	})
	var drawn []uint64
	for _, img := range w.Images {
		assert.Equal(t, pix, img.Pix)
		for id, held := range st.images {
			if held.id == img.ID {
				drawn = append(drawn, id)
			}
		}
	}
	return drawn
}

func TestImageStoreChecksUploads(t *testing.T) {
	const w, h = 2, 2
	pix := handlerrpctest.Gradient(w, h, 1).Pix
	valid := &handlerrpc.ImageUpload{Id: 2, Version: 1, Seq: 2, File: "2-0", Width: w, Height: h}

	tests := []struct {
		name     string
		maxBytes uint64
		prepare  func(t *testing.T, dir string) *handlerrpc.ImageUpload
		// drawn defaults to image 2 alone.
		drawn []uint64
	}{
		{
			name: "a regular file",
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				upload(t, dir, "1-1", pix)
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "1-1", Width: w, Height: h}
			},
			drawn: []uint64{1, 2},
		},
		{
			name: "a name outside the protocol",
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				upload(t, dir, "1-2", pix)
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "1-2", Width: w, Height: h}
			},
		},
		{
			name: "a path out of the arena",
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				upload(t, filepath.Dir(dir), "1-0", pix)
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "../1-0", Width: w, Height: h}
			},
		},
		{
			name: "a symlink",
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				upload(t, dir, "9-0", pix)
				require.NoError(t, os.Symlink(filepath.Join(dir, "9-0"), filepath.Join(dir, "1-0")))
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "1-0", Width: w, Height: h}
			},
		},
		{
			name: "a directory",
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				require.NoError(t, os.Mkdir(filepath.Join(dir, "1-0"), 0o700))
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "1-0", Width: w, Height: h}
			},
		},
		{
			name: "a missing file",
			prepare: func(*testing.T, string) *handlerrpc.ImageUpload {
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "1-0", Width: w, Height: h}
			},
		},
		{
			name: "a file shorter than its pixels",
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				upload(t, dir, "1-0", pix[:len(pix)-1])
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "1-0", Width: w, Height: h}
			},
		},
		{
			name: "no pixels",
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				upload(t, dir, "1-0", pix)
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "1-0", Width: 0, Height: h}
			},
		},
		{
			name:     "more pixels than the budget",
			maxBytes: 4*w*h + 1,
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				upload(t, dir, "1-0", handlerrpctest.Gradient(w+1, h, 1).Pix)
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "1-0", Width: w + 1, Height: h}
			},
		},
		{
			name:     "more pixels than the budget leaves with the pixels kept",
			maxBytes: 4*w*h + 4*w*h - 1,
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				upload(t, dir, "1-0", pix)
				return &handlerrpc.ImageUpload{Id: 1, Version: 1, Seq: 1, File: "1-0", Width: w, Height: h}
			},
			drawn: []uint64{1},
		},
		{
			name: "a size whose bytes overflow",
			prepare: func(t *testing.T, dir string) *handlerrpc.ImageUpload {
				upload(t, dir, "1-0", pix)
				return &handlerrpc.ImageUpload{
					Id: 1, Version: 1, Seq: 1, File: "1-0", Width: 1<<31 - 1, Height: 1<<31 - 1,
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newTestImageStore(t, tt.maxBytes, false)
			up := tt.prepare(t, st.dir)
			upload(t, st.dir, valid.GetFile(), pix)
			st.apply(&handlerrpc.DrawStreamResponse{
				Uploads: []*handlerrpc.ImageUpload{up, valid},
			})

			want := tt.drawn
			if want == nil {
				want = []uint64{2}
			}
			assert.Equal(t, want, st.drawnIDs(t, pix),
				"an upload that fails its checks must drop only its own image")
			assert.EqualValues(t, 2, st.ack, "every upload must be acked")
		})
	}
}

func TestImageStoreChecksStreamedUploads(t *testing.T) {
	const w, h = 2, 2
	pix := handlerrpctest.Gradient(w, h, 1).Pix
	part := func(from, to int) *handlerrpc.ImageUpload {
		return &handlerrpc.ImageUpload{
			Id: 1, Version: 1, Seq: 1, Width: w, Height: h,
			Offset: uint64(from), Data: pix[from:to],
		}
	}
	valid := &handlerrpc.ImageUpload{Id: 2, Version: 1, Seq: 2, Width: w, Height: h, Data: pix}

	tests := []struct {
		name     string
		maxBytes uint64
		records  []*handlerrpc.ImageUpload
		// drawn defaults to image 2 alone.
		drawn []uint64
	}{
		{
			name:    "one record",
			records: []*handlerrpc.ImageUpload{part(0, len(pix))},
			drawn:   []uint64{1, 2},
		},
		{
			name:    "records in offset order",
			records: []*handlerrpc.ImageUpload{part(0, 5), part(5, 9), part(9, len(pix))},
			drawn:   []uint64{1, 2},
		},
		{
			name:    "a gap between records",
			records: []*handlerrpc.ImageUpload{part(0, 5), part(6, len(pix))},
		},
		{
			name:    "overlapping records",
			records: []*handlerrpc.ImageUpload{part(0, 6), part(5, len(pix))},
		},
		{
			name:    "fewer bytes than its pixels",
			records: []*handlerrpc.ImageUpload{part(0, len(pix)-1)},
		},
		{
			name: "more bytes than its pixels",
			records: []*handlerrpc.ImageUpload{part(0, len(pix)), {
				Id: 1, Version: 1, Seq: 1, Width: w, Height: h,
				Offset: uint64(len(pix)), Data: []byte{0},
			}},
		},
		{
			name: "records that disagree on the version",
			records: []*handlerrpc.ImageUpload{part(0, 5), {
				Id: 1, Version: 2, Seq: 1, Width: w, Height: h,
				Offset: 5, Data: pix[5:],
			}},
		},
		{
			name: "a file instead of data",
			records: []*handlerrpc.ImageUpload{{
				Id: 1, Version: 1, Seq: 1, Width: w, Height: h, File: "1-0",
			}},
		},
		{
			name:     "more pixels than the budget",
			maxBytes: 4*w*h + 1,
			records: []*handlerrpc.ImageUpload{{
				Id: 1, Version: 1, Seq: 1, Width: w + 1, Height: h,
				Data: handlerrpctest.Gradient(w+1, h, 1).Pix,
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newTestImageStore(t, tt.maxBytes, true)
			st.apply(&handlerrpc.DrawStreamResponse{
				Uploads: append(tt.records, valid),
			})
			want := tt.drawn
			if want == nil {
				want = []uint64{2}
			}
			assert.Equal(t, want, st.drawnIDs(t, pix),
				"an upload that fails its checks must drop only its own image")
			assert.EqualValues(t, 2, st.ack, "every upload must be acked")
		})
	}
}

func TestImageStoreBuffers(t *testing.T) {
	st := newTestImageStore(t, 0, false)
	place := []*handlerrpc.ImagePlacement{{Id: 1, Width: 1, Height: 1}}
	var seq uint64
	send := func(version uint64, size int) {
		seq++
		file := []string{"1-0", "1-1"}[seq%2]
		upload(t, st.dir, file, handlerrpctest.Gradient(size, size, version).Pix)
		st.apply(&handlerrpc.DrawStreamResponse{Uploads: []*handlerrpc.ImageUpload{{
			Id: 1, Version: version, Seq: seq, File: file,
			Width: int32(size), Height: int32(size),
		}}})
	}
	drawn := func(version uint64) *image.RGBA {
		t.Helper()
		place[0].Version = version
		w := new(handlerrpctest.ImageRecorder)
		st.beginDraw()
		st.draw(w, place)
		require.Len(t, w.Images, 1)
		return w.Images[0].Src.(*image.RGBA)
	}

	send(1, 2)
	b1 := drawn(1)
	send(2, 2)
	send(3, 2)
	assert.Equal(t, handlerrpctest.Gradient(2, 2, 1).Pix, b1.Pix,
		"uploads must never overwrite the buffer handed out in the last draw")
	b3 := drawn(3)
	assert.NotSame(t, b1, b3)
	assert.Equal(t, handlerrpctest.Gradient(2, 2, 3).Pix, b3.Pix)

	send(4, 2)
	b4 := drawn(4)
	assert.NotSame(t, b3, b4)
	send(5, 2)
	b5 := drawn(5)
	assert.Same(t, b3, b5, "a buffer no writer reads must be reused")
	assert.Equal(t, handlerrpctest.Gradient(2, 2, 5).Pix, b5.Pix)

	send(6, 1)
	b6 := drawn(6)
	assert.Equal(t, image.Rect(0, 0, 1, 1), b6.Rect)
	assert.Equal(t, &b4.Pix[0], &b6.Pix[0], "a smaller version must reuse the spare buffer")
	assert.EqualValues(t, 4*2*2+4*1*1, st.bytes)

	st.apply(&handlerrpc.DrawStreamResponse{Released: []uint64{1}})
	assert.Empty(t, st.images)
	assert.Zero(t, st.bytes)
}

func TestImageStoreDrawsFills(t *testing.T) {
	st := newTestImageStore(t, 0, false)
	upload(t, st.dir, "1-0", handlerrpctest.Gradient(2, 2, 1).Pix)
	st.apply(&handlerrpc.DrawStreamResponse{Uploads: []*handlerrpc.ImageUpload{{
		Id: 1, Version: 1, Seq: 1, File: "1-0", Width: 2, Height: 2,
	}}})
	w := new(handlerrpctest.ImageRecorder)
	st.beginDraw()
	st.draw(w, []*handlerrpc.ImagePlacement{
		{Fill: true, FillColor: uint32(term.ColorNavy), Width: 3, Height: 1},
		{Id: 1, Version: 1, Fill: true, FillColor: uint32(term.ColorTeal), Width: 1, Height: 1},
		{Id: 9, Version: 1, Fill: true, Width: 1, Height: 1},
	})
	require.Len(t, w.Images, 2, "a mask that was never uploaded is not drawn")
	solid := w.Images[0].Image
	assert.True(t, solid.Fill)
	assert.Nil(t, solid.Src)
	assert.Equal(t, term.ColorNavy, solid.FillColor)
	assert.Equal(t, 3, solid.Width)
	masked := w.Images[1].Image
	assert.True(t, masked.Fill)
	assert.Equal(t, term.ColorTeal, masked.FillColor)
	assert.Equal(t, handlerrpctest.Gradient(2, 2, 1).Pix, w.Images[1].Pix)
}

func TestImageStoreDrawsShaderImages(t *testing.T) {
	const uri = "file:///frame.kage#Glow=1"
	program := gshader.MustProgram("frame.kage", []byte("//kage:unit pixels\n\npackage main\n\n"+
		"var InsideColor vec4\nvar OutsideSides int\nvar Glow float\n\n"+
		"func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {\n\treturn InsideColor\n}\n"))
	navy, teal := term.ColorNavy, term.ColorTeal
	// placed is where the extension placed the shader image: one cell of
	// a corner two cells wide, laid out in cells of 8x16 pixels.
	placed := term.Image{
		Crop: image.Rect(8, 0, 16, 16), Pos: term.Coordinates{X: 3, Y: 1}, Width: 1, Height: 1,
		Clip: image.Rect(0, 0, 6, 4), VerticalRenderOffset: true,
	}
	shader := func(uri string, layer term.ImageLayer, uniforms map[string]any) *handlerrpc.ImagePlacement {
		img := placed
		img.Layer = layer
		img.Src = &term.ShaderImage{URI: uri, Uniforms: uniforms, Canvas: image.Pt(2, 1), Size: image.Pt(16, 16)}
		return handlerrpc.NewImagePlacement(img)
	}
	sides := map[string]any{gshader.UniformOutsideSides: 1}
	inside := map[string]any{gshader.UniformOutsideSides: 1, gshader.UniformInsideColor: navy}
	tests := []struct {
		name      string
		noShaders bool
		placement *handlerrpc.ImagePlacement
		// cell is the host's cell size in pixels, 8x16 when zero.
		cell image.Point
		// answers are those of the host's writer.
		answers gshader.Uniforms
		// wantLayers are the layers of the pictures placed, in order.
		wantLayers []term.ImageLayer
		wantCrop   image.Rectangle
		// wantInside is the InsideColor the full picture renders with.
		wantInside any
	}{
		{
			name: "where the extension placed it", placement: shader(uri, term.ImageLayerAboveText, sides),
			wantLayers: []term.ImageLayer{term.ImageLayerAboveText}, wantCrop: placed.Crop,
		},
		{
			name: "cut from the host's pixels", placement: shader(uri, term.ImageLayerAboveText, sides),
			cell:       image.Pt(16, 32),
			wantLayers: []term.ImageLayer{term.ImageLayerAboveText}, wantCrop: image.Rect(16, 0, 32, 32),
		},
		{
			name: "the inside of its line under the text", placement: shader(uri, term.ImageLayerAboveText, inside),
			wantLayers: []term.ImageLayer{term.ImageLayerBelowText, term.ImageLayerAboveText},
			wantCrop:   placed.Crop, wantInside: navy,
		},
		{
			name: "all of it under the text", placement: shader(uri, term.ImageLayerBelowText, inside),
			wantLayers: []term.ImageLayer{term.ImageLayerBelowText, term.ImageLayerBelowText},
			wantCrop:   placed.Crop, wantInside: navy,
		},
		{
			name: "with none of the answers of the host's own window", placement: shader(uri, term.ImageLayerAboveText, sides),
			answers:    gshader.Uniforms{gshader.UniformInsideColor: teal},
			wantLayers: []term.ImageLayer{term.ImageLayerAboveText}, wantCrop: placed.Crop,
		},
		{name: "not a URL", placement: shader("https://example.com/frame.kage", term.ImageLayerAboveText, sides)},
		{name: "not a shader", placement: shader("file:///frame.png", term.ImageLayerAboveText, sides)},
		{name: "by a host that draws none", noShaders: true, placement: shader(uri, term.ImageLayerAboveText, sides)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := tcomponent.NewFrameGraphics(imageuritest.NewAssetCache(map[string]imageuri.Asset{
				uri: {Program: program}, "https://example.com/frame.kage": {Program: program},
			}), term.NopInterrupter())
			t.Cleanup(func() { assert.NoError(t, g.Close()) })
			st := &imageStore{enabled: true, log: func(log.Level, string, ...any) {}}
			if !tt.noShaders {
				st.cfg.Shaders = g.Image
			}
			assert.Equal(t, !tt.noShaders, st.graphics(pixelSize{width: 8, height: 16}).GetShaders(),
				"advertises the shaders it draws")
			cell := tt.cell
			if cell == (image.Point{}) {
				cell = image.Pt(8, 16)
			}
			dev := &gshadertest.Device{CellSize: cell}
			ctx := dev.Context(context.Background())
			if tt.answers != nil {
				ctx = imageuri.ContextWithAnswers(ctx, imageuri.Answers{Uniforms: tt.answers})
			}
			w := &handlerrpctest.ImageRecorder{Ctx: ctx}
			st.beginDraw()
			st.draw(w, []*handlerrpc.ImagePlacement{tt.placement, {Fill: true, Width: 1, Height: 1}})

			require.Len(t, w.Images, len(tt.wantLayers)+1, "the placements after it are drawn")
			assert.Zero(t, w.Cells)
			if len(tt.wantLayers) == 0 {
				assert.Empty(t, dev.Calls)
				return
			}
			for i, layer := range tt.wantLayers {
				img := w.Images[i].Image
				assert.True(t, gshader.IsRendering(img.Src), "picture %d is a rendering", i)
				want := placed
				want.Src, want.ID, want.Version = img.Src, img.ID, img.Version
				want.Crop, want.Layer = tt.wantCrop, layer
				assert.Equal(t, want, img, "picture %d", i)
			}
			full := dev.Calls[0].Node
			if len(tt.wantLayers) > 1 {
				run, ok := full.(gshader.RunNode)
				require.True(t, ok)
				full = run.Inputs[0]
			}
			assert.Equal(t, image.Pt(2, 1), dev.Calls[0].Size, "over its canvas")
			assert.Equal(t, 1, gshadertest.Uniform(t, full, gshader.UniformOutsideSides))
			assert.Equal(t, []float32{1}, gshadertest.Uniform(t, full, "Glow"), "with its URI's uniforms")
			assert.Equal(t, tt.wantInside, gshadertest.Uniform(t, full, gshader.UniformInsideColor))
		})
	}
}

func TestImageStoreDrawsEachShaderImageWithItsUniforms(t *testing.T) {
	const uri = "file:///frame.kage"
	program := gshader.MustProgram("frame.kage", []byte("//kage:unit pixels\n\npackage main\n\n"+
		"var OutsideSides int\n\n"+
		"func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {\n\treturn vec4(1)\n}\n"))
	shader := func(uri string, sides int) *handlerrpc.ImagePlacement {
		return handlerrpc.NewImagePlacement(term.Image{
			Src: &term.ShaderImage{
				URI: uri, Size: image.Pt(8, 16), Uniforms: map[string]any{gshader.UniformOutsideSides: sides},
			},
			Width: 1, Height: 1, Layer: term.ImageLayerAboveText,
		})
	}
	var many []*handlerrpc.ImagePlacement
	var manySides []any
	for i := range 2 * (maxHostShaders + 1) {
		sides := i % (maxHostShaders + 1)
		many, manySides = append(many, shader(uri, sides)), append(manySides, sides)
	}
	tests := []struct {
		name string
		// draws are the placements of each draw, which is on a writer and
		// a device of its own.
		draws [][]*handlerrpc.ImagePlacement
		// want are the OutsideSides the device of each draw renders with,
		// in order.
		want [][]any
	}{
		{
			name:  "among images alike",
			draws: [][]*handlerrpc.ImagePlacement{{shader(uri, 1), shader(uri, 1), shader(uri, 1)}},
			want:  [][]any{{1, 1, 1}},
		},
		{
			name:  "among images that differ",
			draws: [][]*handlerrpc.ImagePlacement{{shader(uri, 1), shader(uri, 2), shader(uri, 1), shader(uri, 2)}},
			want:  [][]any{{1, 2, 1, 2}},
		},
		{
			name: "among images the host does not draw",
			draws: [][]*handlerrpc.ImagePlacement{{
				shader("file:///frame.png", 1), shader(uri, 1),
				shader("https://example.com/frame.kage", 2), shader(uri, 2), shader("file:///frame.png", 1),
			}},
			want: [][]any{{1, 2}},
		},
		{
			name:  "among more images than it remembers",
			draws: [][]*handlerrpc.ImagePlacement{many},
			want:  [][]any{manySides},
		},
		{
			name: "on the writer of each draw",
			draws: [][]*handlerrpc.ImagePlacement{
				{shader(uri, 1), shader(uri, 2)}, {shader(uri, 1), shader(uri, 2)},
			},
			want: [][]any{{1, 2}, {1, 2}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := tcomponent.NewFrameGraphics(imageuritest.NewAssetCache(map[string]imageuri.Asset{
				uri: {Program: program},
			}), term.NopInterrupter())
			t.Cleanup(func() { assert.NoError(t, g.Close()) })
			st := &imageStore{
				cfg: GraphicsConfig{Shaders: g.Image}, enabled: true, log: func(log.Level, string, ...any) {},
			}
			for i, placements := range tt.draws {
				dev := &gshadertest.Device{CellSize: image.Pt(8, 16)}
				w := &handlerrpctest.ImageRecorder{Ctx: dev.Context(context.Background())}
				st.beginDraw()
				st.draw(w, placements)

				var got []any
				for _, call := range dev.Calls {
					got = append(got, gshadertest.Uniform(t, call.Node, gshader.UniformOutsideSides))
				}
				assert.Equal(t, tt.want[i], got, "draw %d", i)
				assert.Len(t, w.Images, len(tt.want[i]), "draw %d places each", i)
			}
		})
	}
}

func TestImageStoreParsesAShaderURIOnce(t *testing.T) {
	const uri = "file://$RUNE_DATADIR/lib/frame.kage"
	type drawKey struct{}
	const draws = 10
	// AllocsPerRun runs once more, to warm up: that draw parses the URI.
	parents := make([]context.Context, draws+1)
	for i := range parents {
		parents[i] = context.WithValue(context.Background(), drawKey{}, i)
	}
	st := &imageStore{enabled: true, log: func(log.Level, string, ...any) {}}
	draw := 0
	allocs := testing.AllocsPerRun(draws, func() {
		_, drawn := st.shaderContext(parents[draw], uri, image.Pt(2, 1), nil)
		assert.True(t, drawn)
		draw++
	})
	assert.LessOrEqual(t, allocs, 4.0, "a draw only makes the context of the image")

	for i := range 2 * maxHostShaders {
		other := fmt.Sprintf("file://$RUNE_DATADIR/lib/%d.png", i)
		_, drawn := st.shaderContext(parents[0], other, image.Pt(2, 1), nil)
		assert.False(t, drawn, "%s is no shader", other)
	}
	assert.LessOrEqual(t, len(st.drawnURIs), maxHostShaders, "it remembers no more URIs than shader images")
	_, drawn := st.shaderContext(parents[1], uri, image.Pt(2, 1), nil)
	assert.True(t, drawn, "a URI it forgot is parsed again")
}

func BenchmarkImageStoreDrawShaders(b *testing.B) {
	program := gshader.MustProgram("pane.kage", []byte("//kage:unit pixels\n\npackage main\n\n"+
		"var InsideColor vec4\nvar OutsideSides int\n\n"+
		"func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {\n\treturn InsideColor\n}\n"))
	// frame is the frame an extension draws around width x height cells
	// with one shader that paints the inside of its line: an image in each
	// cell of the line, a side at a time and then the corners, which is
	// the order a FrameGraphics draws a border in.
	frame := func(uri string, width, height int) []*handlerrpc.ImagePlacement {
		var placements []*handlerrpc.ImagePlacement
		place := func(x, y int, sides tcomponent.Sides) {
			placements = append(placements, handlerrpc.NewImagePlacement(term.Image{
				Src: &term.ShaderImage{URI: uri, Size: image.Pt(8, 16), Uniforms: map[string]any{
					gshader.UniformOutsideSides: int(sides), gshader.UniformInsideColor: term.ColorNavy,
				}},
				Pos: term.Coordinates{X: x, Y: y}, Width: 1, Height: 1, Layer: term.ImageLayerAboveText,
			}))
		}
		right, bottom := width-1, height-1
		for x := 1; x < right; x++ {
			place(x, 0, tcomponent.SideTop)
		}
		for x := 1; x < right; x++ {
			place(x, bottom, tcomponent.SideBottom)
		}
		for y := 1; y < bottom; y++ {
			place(0, y, tcomponent.SideLeft)
		}
		for y := 1; y < bottom; y++ {
			place(right, y, tcomponent.SideRight)
		}
		place(0, 0, tcomponent.SideTop|tcomponent.SideLeft)
		place(right, 0, tcomponent.SideTop|tcomponent.SideRight)
		place(0, bottom, tcomponent.SideBottom|tcomponent.SideLeft)
		place(right, bottom, tcomponent.SideBottom|tcomponent.SideRight)
		return placements
	}
	tests := []struct{ name, uri string }{
		// datadir is as the config of a package names its shaders, which
		// extensions send as written.
		{name: "datadir", uri: "file://$RUNE_DATADIR/lib/example.com/theme/assets/frame/pane.kage"},
		{name: "absolute", uri: "file:///usr/share/theme/assets/frame/pane.kage"},
	}
	for _, tt := range tests {
		b.Run(tt.name, func(b *testing.B) {
			g := tcomponent.NewFrameGraphics(imageuritest.NewAssetCache(map[string]imageuri.Asset{
				tt.uri: {Program: program},
			}), term.NopInterrupter())
			b.Cleanup(func() { assert.NoError(b, g.Close()) })
			st := &imageStore{
				cfg: GraphicsConfig{Shaders: g.Image}, enabled: true, log: func(log.Level, string, ...any) {},
			}
			placements := frame(tt.uri, 64, 26)
			dev := &gshadertest.Device{CellSize: image.Pt(8, 16)}
			w := new(handlerrpctest.ImageRecorder)
			b.ReportAllocs()
			for b.Loop() {
				// Every frame is drawn in a context of its own.
				w.Ctx, w.Images, dev.Calls = dev.Context(context.Background()), w.Images[:0], dev.Calls[:0]
				st.beginDraw()
				st.draw(w, placements)
			}
			require.Len(b, w.Images, 2*len(placements), "the inside and the line of each")
		})
	}
}
