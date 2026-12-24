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

package ide

import (
	"context"
	"image"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/term/animframe"
)

type recordingShader struct {
	gotRows, gotCols int
	mark             rune
}

func (s *recordingShader) Shade(_, _ int, cells [][]term.Cell) {
	s.gotRows = len(cells)
	for _, row := range cells {
		if len(row) > s.gotCols {
			s.gotCols = len(row)
		}
		for x := range row {
			row[x].Ch = s.mark
		}
	}
}

func newCells(rows, cols int, fill rune) [][]term.Cell {
	cells := make([][]term.Cell, rows)
	for y := range cells {
		cells[y] = make([]term.Cell, cols)
		for x := range cells[y] {
			cells[y][x].Ch = fill
		}
	}
	return cells
}

// fakeWindow is a minimal browser.Window used to drive
// dynamicVirtualShader in tests. Only Position/Width/Height/Closed
// are consulted by the shader; the remainder are zero stubs.
type fakeWindow struct {
	pos    term.Coordinates
	w, h   int
	closed bool
}

func (f *fakeWindow) Position() term.Coordinates               { return f.pos }
func (f *fakeWindow) Width() int                               { return f.w }
func (f *fakeWindow) Height() int                              { return f.h }
func (f *fakeWindow) Closed() bool                             { return f.closed }
func (f *fakeWindow) Content() (browserapi.Handler, error)     { return nil, nil }
func (f *fakeWindow) SetContent(browserapi.Handler) error      { return nil }
func (f *fakeWindow) Close() error                             { return nil }
func (f *fakeWindow) WindowID() uint64                         { return 1 }
func (f *fakeWindow) Focus() (bool, error)                     { return false, nil }
func (f *fakeWindow) IsFloating() bool                         { return true }
func (f *fakeWindow) IsMinimized() (component.Alignment, bool) { return 0, false }
func (f *fakeWindow) MinimizeUp(int) bool                      { return false }
func (f *fakeWindow) MinimizeDown(int) bool                    { return false }
func (f *fakeWindow) MinimizeLeft(int) bool                    { return false }
func (f *fakeWindow) MinimizeRight(int) bool                   { return false }
func (f *fakeWindow) Unminimize() bool                         { return false }
func (f *fakeWindow) SetFrameAttr(term.Attributes) (term.Attributes, bool) {
	return term.Attributes{}, false
}

var _ browser.Window = (*fakeWindow)(nil)

func TestDynamicVirtualTranslatesByOffset(t *testing.T) {
	t.Parallel()

	win := &fakeWindow{pos: term.Coordinates{X: 1, Y: 1}, w: 2, h: 2}
	rec := &recordingShader{mark: '#'}
	sh := dynamicVirtual(rec, win, term.Coordinates{X: 1, Y: 1})

	cells := newCells(5, 5, '.')
	sh.Shade(0, 1, cells)
	assert.Equal(t, 2, rec.gotRows)
	assert.Equal(t, 2, rec.gotCols)
	// pos(1,1) + offset(1,1) = (2,2), 2x2 region.
	for y := 2; y < 4; y++ {
		for x := 2; x < 4; x++ {
			assert.Equal(t, '#', cells[y][x].Ch,
				"cell (%d,%d) should be marked", x, y)
		}
	}
	assert.Equal(t, '.', cells[1][1].Ch, "outside region should be untouched")
	assert.Equal(t, '.', cells[4][4].Ch, "outside region should be untouched")
}

func TestDynamicVirtualClosedWindowIsNoOp(t *testing.T) {
	t.Parallel()
	win := &fakeWindow{pos: term.Coordinates{}, w: 2, h: 2, closed: true}
	rec := &recordingShader{mark: '#'}
	sh := dynamicVirtual(rec, win, term.Coordinates{})
	cells := newCells(2, 2, '.')
	sh.Shade(0, 1, cells)
	assert.Equal(t, 0, rec.gotRows)
	for y := range cells {
		for x := range cells[y] {
			assert.Equal(t, '.', cells[y][x].Ch)
		}
	}
}

func TestDynamicVirtualZeroDimsIsNoOp(t *testing.T) {
	t.Parallel()
	win := &fakeWindow{}
	rec := &recordingShader{mark: '#'}
	sh := dynamicVirtual(rec, win, term.Coordinates{})
	cells := newCells(2, 2, '.')
	sh.Shade(0, 1, cells)
	assert.Equal(t, 0, rec.gotRows)
	for y := range cells {
		for x := range cells[y] {
			assert.Equal(t, '.', cells[y][x].Ch)
		}
	}
}

func TestDynamicVirtualClampsToMatrix(t *testing.T) {
	t.Parallel()
	win := &fakeWindow{pos: term.Coordinates{X: 1, Y: 1}, w: 10, h: 10}
	rec := &recordingShader{mark: '#'}
	sh := dynamicVirtual(rec, win, term.Coordinates{})
	cells := newCells(2, 2, '.')
	sh.Shade(0, 1, cells)
	assert.Equal(t, 1, rec.gotRows)
	assert.Equal(t, 1, rec.gotCols)
	assert.Equal(t, '#', cells[1][1].Ch)
	assert.Equal(t, '.', cells[0][0].Ch)
	assert.Equal(t, '.', cells[0][1].Ch)
	assert.Equal(t, '.', cells[1][0].Ch)
}

func TestPromptShaderShadesFrameRunesUnderImages(t *testing.T) {
	t.Parallel()
	attr := term.Attributes{Fg: term.NewRGBColor(10, 20, 30)}
	opaque := image.NewRGBA(image.Rect(0, 0, 2, 4))
	for i := range opaque.Pix {
		opaque.Pix[i] = 0xff
	}
	id := term.NewImageID()
	rows := []string{"┌─┐", "│ │", "└─┘"}
	root := drawFunc(func(w term.Writer) {
		for y, row := range rows {
			for x, ch := range []rune(row) {
				pos := term.Coordinates{X: x, Y: y}
				w.SetCell(pos, term.NewCell(ch, 1, attr))
				if ch != ' ' {
					w.DrawImage(term.Image{
						Src: opaque, ID: id, Pos: pos, Width: 1, Height: 1,
						Fit: term.ImageFitFill, Layer: term.ImageLayerAboveText,
					})
				}
			}
		}
	})
	// The window sits away from the screen's origin so that a placement
	// left in the view's coordinates would show.
	win := &fakeWindow{pos: term.Coordinates{X: 1, Y: 1}, w: 3, h: 3}
	shifted := drawFunc(func(w term.Writer) {
		root.Draw(&component.VirtualWriter{
			Writer: w, Offset: win.pos, Width: 3, Height: 3,
		})
	})
	sh := newPromptShader(component.FrameCharSetDefault(), attr,
		defaultCommandPromptSeparatorCharset(), win,
		term.Coordinates{}, shifted, term.NopInterrupter(),
		commandPromptShaderConfig{enabled: true})
	t.Cleanup(func() { _ = sh.Close() })
	sh.Resize(5, 5)

	w := newCoveringImageWriter(5, 5)
	sh.Draw(w)

	want := map[term.Coordinates]bool{}
	for y, row := range rows {
		for x, ch := range []rune(row) {
			if ch != ' ' {
				want[term.Coordinates{X: x + 1, Y: y + 1}] = true
			}
		}
	}
	assert.Equal(t, want, w.images, "the images pass through where they were drawn")
	var glowing int
	for pos := range want {
		c := w.Cells()[pos.Y*5+pos.X]
		require.NotEqual(t, ' ', c.Ch, "the rune under the image at %v", pos)
		if c.Fg != attr.Fg {
			glowing++
		}
	}
	assert.Positive(t, glowing, "the sweep colors the runes under the images")
}

func TestPromptShaderKage(t *testing.T) {
	attr := term.Attributes{Fg: term.NewRGBColor(10, 20, 30)}
	rows := []string{"┌─┐", "│ │", "└─┘"}
	// The prompt's window manager sits one cell right of the screen's
	// corner, and the prompt one cell into it.
	win := &fakeWindow{pos: term.Coordinates{X: 1, Y: 1}, w: 3, h: 3}
	offset := term.Coordinates{X: 1}
	at := func(x, y int) term.Coordinates { return term.Coordinates{X: x + 2, Y: y + 1} }
	root := drawFunc(func(w term.Writer) {
		for y, row := range rows {
			for x, ch := range []rune(row) {
				w.SetCell(at(x, y), term.NewCell(ch, 1, attr))
			}
		}
	})
	kage := &kageAnimation{program: revealProgram(t), uniforms: gshader.Uniforms{}, onError: func(error) {}}
	tests := []struct {
		name    string
		noRadar bool
		device  bool
		// wantSweep is whether the radar colors the prompt's frame.
		wantSweep bool
	}{
		{name: "runs over the prompt alone a loop at a time", device: true},
		{name: "sweeps the radar where it cannot run", wantSweep: true},
		{name: "leaves the prompt as it is without the radar", noRadar: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh := newPromptShader(component.FrameCharSetDefault(), attr,
				defaultCommandPromptSeparatorCharset(), win, offset, root, term.NopInterrupter(),
				commandPromptShaderConfig{enabled: true, kage: kage, noRadar: tt.noRadar, loop: 2 * time.Second})
			t.Cleanup(func() { _ = sh.Close() })
			sh.Resize(6, 5)
			if tt.device {
				dev := &gshadertest.Device{}
				w := &gshadertest.Writer{Ctx: dev.Context(context.Background())}
				sh.Draw(w)
				require.Len(t, dev.Calls, 1)
				assert.Equal(t, image.Pt(3, 3), dev.Calls[0].Size, "the prompt is all the program sees")
				assert.Equal(t, '┌', dev.Calls[0].Src.Cells[0][0].Ch)
				run, ok := dev.Calls[0].Node.(gshader.RunNode)
				require.True(t, ok)
				assert.Equal(t, float32(60), run.Uniforms[gshader.UniformTotal], "a run lasts the loop")
				require.Len(t, w.Images, 1)
				assert.Equal(t, at(0, 0), w.Images[0].Pos)
				return
			}
			w := term.NewStringWriter(6, 5)
			sh.Draw(w)
			swept := false
			for y, row := range rows {
				for x := range []rune(row) {
					pos := at(x, y)
					swept = swept || w.Cells()[pos.Y*6+pos.X].Fg != attr.Fg
				}
			}
			assert.Equal(t, tt.wantSweep, swept)
		})
	}
}

func TestPromptShaderShadesSeparatorRunes(t *testing.T) {
	t.Parallel()
	attr := term.Attributes{Fg: term.NewRGBColor(10, 20, 30)}
	rows := []string{"┌─┐", "├─┤", "└─┘"}
	root := drawFunc(func(w term.Writer) {
		for y, row := range rows {
			for x, ch := range []rune(row) {
				w.SetCell(term.Coordinates{X: x, Y: y}, term.NewCell(ch, 1, attr))
			}
		}
	})
	win := &fakeWindow{w: 3, h: 3}
	sh := newPromptShader(component.FrameCharSetDefault(), attr,
		defaultCommandPromptSeparatorCharset(), win,
		term.Coordinates{}, root, term.NopInterrupter(),
		commandPromptShaderConfig{enabled: true})
	t.Cleanup(func() { _ = sh.Close() })
	sh.Resize(3, 3)

	w := newCoveringImageWriter(3, 3)
	sh.Draw(w)

	// The sweep starts pointing right, at the separator's right end.
	c := w.Cells()[1*3+2]
	require.Equal(t, '┤', c.Ch)
	assert.NotEqual(t, attr.Fg, c.Fg, "the sweep colors the separator's junction")
}

func TestPromptShaderInterruptsForAnimationFrames(t *testing.T) {
	kage := &kageAnimation{program: revealProgram(t), uniforms: gshader.Uniforms{}, onError: func(error) {}}
	tests := []struct {
		name string
		cfg  commandPromptShaderConfig
	}{
		{name: "the radar", cfg: commandPromptShaderConfig{enabled: true}},
		{
			name: "the radar that sweeps where Kage cannot run",
			cfg:  commandPromptShaderConfig{enabled: true, kage: kage},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frames := make(chan bool, 1)
			interrupter := term.FuncInterrupter(func(ctx context.Context) error {
				select {
				case frames <- animframe.FromContext(ctx):
				default:
				}
				return nil
			})
			sh := newPromptShader(component.FrameCharSetDefault(), term.Attributes{},
				defaultCommandPromptSeparatorCharset(), &fakeWindow{w: 3, h: 3},
				term.Coordinates{}, drawFunc(func(term.Writer) {}), interrupter, tt.cfg)
			t.Cleanup(func() { _ = sh.Close() })
			sh.Resize(3, 3)
			sh.Draw(term.NewStringWriter(3, 3))

			select {
			case frame := <-frames:
				assert.True(t, frame, "the radar asks for a draw that shows nothing new but its next frame")
			case <-time.After(5 * time.Second):
				t.Fatal("the radar never interrupted")
			}
		})
	}
}
