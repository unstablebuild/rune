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
	"errors"
	"fmt"
	"image"
	"image/color"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/component/braille"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/component/shader/glslshader"
	"unstable.build/rune/internal/component/shader/shaderloop"
	"unstable.build/rune/internal/handler/handlertest"
)

// fakeLoadingShader returns a deterministic, cheap shader factory
// usable in tests. We use Shine because it's pure CPU and avoids
// the heavier GL paths.
func fakeLoadingShader() func(term.Attributes) shader.Shader {
	return func(defaultAttr term.Attributes) shader.Shader {
		params := glslshader.DefaultShineParams()
		params.Color = term.NewRGBColor(255, 255, 255)
		return glslshader.Shine(params, defaultAttr)
	}
}

func newTestShaderRunner(loading, open loadingShaderConfig) *shaderRunner {
	r := new(shaderRunner)
	openCfg := openShaderConfig{fps: open.fps, duration: open.duration}
	if open.shader != nil {
		openCfg.shader = func(attr term.Attributes, _ shader.Snapshot) shader.Shader { return open.shader(attr) }
	}
	r.init(handler.Nop(), term.NopInterrupter(), term.Attributes{},
		nopShutdownShaderConfig(), loading, openCfg,
		component.FrameCharSetDefault())
	return r
}

func TestShaderRunnerLoadingNoOpWithoutConfig(t *testing.T) {
	r := newTestShaderRunner(loadingShaderConfig{}, loadingShaderConfig{})
	initial := r.shader

	r.startLoading()
	r.startLoading()
	assert.Same(t, initial, r.shader,
		"startLoading must not swap the shader when no loading config is set")

	r.stopLoading()
	r.stopLoading()
	assert.Same(t, initial, r.shader,
		"stopLoading must not swap the shader when no loading config is set")
}

func TestShaderRunnerStartLoadingKeepsTheLoadingShader(t *testing.T) {
	loading := loadingShaderConfig{shader: fakeLoadingShader(), fps: 30}
	open := loadingShaderConfig{shader: fakeLoadingShader(), fps: 30}
	r := newTestShaderRunner(loading, open)
	initial := r.shader

	r.startLoading()
	first := r.shader
	assert.NotSame(t, initial, first,
		"first startLoading must swap in a loading shader")

	r.startLoading()
	assert.Same(t, first, r.shader,
		"a workspace opening while another loads must not restart the loading shader")

	r.stopLoading()
	r.startLoading()
	assert.NotSame(t, first, r.shader,
		"a workspace opening after the others opened must start a loading shader")
}

func TestShaderRunnerStopLoadingOncePerLoad(t *testing.T) {
	loading := loadingShaderConfig{shader: fakeLoadingShader(), fps: 30}
	open := loadingShaderConfig{shader: fakeLoadingShader(), fps: 30}
	r := newTestShaderRunner(loading, open)

	r.stopLoading()
	assert.False(t, r.isLoading)
	initial := r.shader
	r.startLoading()
	assert.True(t, r.isLoading)
	r.stopLoading()
	assert.False(t, r.isLoading)
	opened := r.shader
	assert.NotSame(t, initial, opened, "stopLoading must swap in the open shader")

	r.stopLoading()
	assert.Same(t, opened, r.shader,
		"stopLoading with nothing loading must not restart the open shader")
}

func TestShaderRunnerCapturesTheScreenOnlyWhileLoading(t *testing.T) {
	screen := &filled{ch: 'O'}
	r := new(shaderRunner)
	r.init(handler.NopFromComponent(screen), term.NopInterrupter(), term.Attributes{},
		nopShutdownShaderConfig(),
		loadingShaderConfig{shader: fakeLoadingShader(), fps: 30},
		openShaderConfig{},
		component.FrameCharSetDefault())
	t.Cleanup(func() { _ = r.shader.Close() })
	r.Resize(4, 2)

	r.captureOpenShaderCells()
	assert.Nil(t, r.openShaderCells, "with nothing loading, no transition uses the screen")

	r.startLoading()
	r.captureOpenShaderCells()
	assert.NotNil(t, r.openShaderCells)
}

func TestShaderRunnerStopLoadingFiresOpenShader(t *testing.T) {
	loading := loadingShaderConfig{shader: fakeLoadingShader(), fps: 30}
	open := loadingShaderConfig{shader: fakeLoadingShader(), fps: 30}
	r := newTestShaderRunner(loading, open)

	r.startLoading()
	loadingComp := r.shader

	r.stopLoading()
	assert.NotSame(t, loadingComp, r.shader,
		"stopLoading must swap in the open shader")
}

func TestShaderRunnerStopLoadingFallsBackToCancelWithoutOpen(t *testing.T) {
	loading := loadingShaderConfig{shader: fakeLoadingShader(), fps: 30}
	r := newTestShaderRunner(loading, loadingShaderConfig{})

	r.startLoading()
	loadingComp := r.shader

	r.stopLoading()
	assert.NotSame(t, loadingComp, r.shader,
		"stopLoading without an open shader must cancel the active one")
}

func TestShaderRunnerStartLoadingUsesConfiguredDuration(t *testing.T) {
	const (
		fps    = 30
		dur    = 4 * time.Second
		expect = int(dur) / (int(time.Second) / fps) // shader.Component.total
	)
	loading := loadingShaderConfig{
		shader:   fakeLoadingShader(),
		fps:      fps,
		duration: dur,
	}
	r := newTestShaderRunner(loading, loadingShaderConfig{})

	r.startLoading()
	assert.Equal(t, expect, cellTotal(t, r.shader),
		"startLoading must use the configured duration")
}

func TestShaderRunnerStopLoadingUsesConfiguredOpenDuration(t *testing.T) {
	const (
		fps    = 30
		dur    = 2500 * time.Millisecond
		expect = int(dur) / (int(time.Second) / fps)
	)
	loading := loadingShaderConfig{shader: fakeLoadingShader(), fps: fps}
	open := loadingShaderConfig{
		shader:   fakeLoadingShader(),
		fps:      fps,
		duration: dur,
	}
	r := newTestShaderRunner(loading, open)

	r.startLoading()
	r.stopLoading()
	assert.Equal(t, expect, cellTotal(t, r.shader),
		"stopLoading must use the configured open-shader duration")
}

func TestBuildNamedShaderRegistersEveryListedName(t *testing.T) {
	defAttr := term.Attributes{}
	fc := component.FrameCharSetDefault()
	for _, name := range namedShaderNames() {
		sh, ok := buildNamedShader(name, defAttr, fc, shader.Snapshot{}, defaultShaderFPS)
		assert.True(t, ok,
			"buildNamedShader must register %q (listed by namedShaderNames)",
			name)
		assert.NotNil(t, sh,
			"buildNamedShader(%q) must return a non-nil Shader", name)
	}
}

func TestBuildNamedShaderPlaysTheFireAtItsPace(t *testing.T) {
	const fps = defaultShaderFPS
	frame := time.Second / fps
	attr := term.Attributes{Fg: term.ColorWhite}
	fc := component.FrameCharSetDefault()
	shade := func(s shader.Shader, frame, total int) [][]term.Cell {
		out := makeScreensaverCanvas()
		s.Shade(frame, total, out)
		return out
	}
	for _, tc := range []struct {
		name  string
		cycle time.Duration
	}{
		{"blaze", shaderloop.BlazeCycle},
		{"blazeBlue", shaderloop.BlazeCycle},
		{"inferno", shaderloop.InfernoCycle},
		{"infernoBlue", shaderloop.InfernoCycle},
	} {
		bare, ok := namedShader(tc.name, attr, fc, shader.Snapshot{})
		require.True(t, ok)
		// The fire's cycle a frame at a time, at the pace it was tuned to.
		cycle := make([][][]term.Cell, int(tc.cycle/frame))
		for k := range cycle {
			cycle[k] = shade(bare, k, len(cycle))
		}
		// at returns the frames of the cycle that look like frame of a
		// run, which neighbouring frames may when the fire barely moves.
		at := func(s shader.Shader, frame, total int) []int {
			got := shade(s, frame, total)
			var ks []int
			for k, c := range cycle {
				if assert.ObjectsAreEqual(c, got) {
					ks = append(ks, k)
				}
			}
			return ks
		}
		for _, d := range []time.Duration{time.Second, 10 * time.Second, 5 * time.Minute} {
			t.Run(fmt.Sprintf("%s/%s", tc.name, d), func(t *testing.T) {
				s, ok := buildNamedShader(tc.name, attr, fc, shader.Snapshot{}, fps)
				require.True(t, ok)
				total := int(d / frame)
				// Midway through the run, clear of its fades.
				mid := total / 2
				start := at(s, mid, total)
				require.NotEmpty(t, start, "frame %d of the run is a frame of the fire's cycle", mid)
				for _, step := range []int{1, 2, total / 4} {
					later := at(s, mid+step, total)
					assert.True(t, slices.ContainsFunc(start, func(k int) bool {
						return slices.Contains(later, (k+step)%len(cycle))
					}), "%d frames later the fire is %d frames of its cycle further", step, step)
				}
			})
		}
	}
}

func TestShaderRunnerReplaysTheIntro(t *testing.T) {
	ctx := context.Background()
	r := newTestShaderRunner(loadingShaderConfig{}, loadingShaderConfig{})
	completions := func() []string {
		it, _, err := r.Complete(ctx, textapi.Command{Name: "shaderrun"})
		require.NoError(t, err)
		names, err := iterator.ToSlice(ctx, it)
		require.NoError(t, err)
		return names
	}
	intro := textapi.Command{Name: "shaderrun", Args: []string{"intro", "5s", "60"}}

	initial := r.shader
	assert.Error(t, r.HandleCommand(ctx, intro), "without an intro")
	assert.Same(t, initial, r.shader)
	assert.NotContains(t, completions(), "intro")

	r.initShaderCfg = initShaderConfig{fps: 30, duration: 2 * time.Second}
	require.NoError(t, r.HandleCommand(ctx, intro))
	cfg := r.shader.(*wallpaperIntro).cfg
	assert.Equal(t, 30, cfg.FPS)
	assert.Equal(t, 2*time.Second, cfg.Duration, "the intro keeps its own length")
	assert.Equal(t, "intro", completions()[0])
}

func TestShaderRunnerReplaysTheWallpaperInPlace(t *testing.T) {
	r := newTestShaderRunner(loadingShaderConfig{}, loadingShaderConfig{})
	defer r.Close()
	now := time.Unix(100, 0)
	r.now = func() time.Time { return now }
	r.initShaderCfg = initShaderConfig{fps: 60, duration: time.Second}
	buf := cell.NewBufferWriter(t.Context(), 80, 24)
	var got gshader.Config
	r.Handler = handler.NopFromComponent(drawFunc(func(w term.Writer) { got = WallpaperIntroFromContext(w.Context()) }))
	r.runIntro()
	r.Draw(buf)
	start := got.Start
	require.Equal(t, now, start)
	assert.Equal(t, 60, got.FPS)
	assert.Equal(t, time.Second, got.Duration)
	assert.NotNil(t, got.Interrupter)
	now = now.Add(time.Second / 2)
	r.Draw(buf)
	assert.Equal(t, start, got.Start, "redrawing does not restart the intro")

	now = start.Add(time.Second)
	r.Draw(buf)
	assert.True(t, r.shader.Done())
	assert.Zero(t, got, "the still wallpaper has no clock")
	require.NoError(t, r.HandleCommand(t.Context(), textapi.Command{Name: "shaderrun", Args: []string{"intro"}}))
	r.Draw(buf)
	assert.False(t, r.shader.Done())
	assert.Equal(t, now, got.Start)
}

func TestNamedShadersShadeThePicturesOnScreenWithTheCells(t *testing.T) {
	const cols, rows, total = 20, 8, 100
	drawsItsPictures := map[string]bool{
		"nop": true, "grayFade": true, "burn": true, "beams": true, "binaryPath": true,
		"decrypt": true, "expand": true, "matrix": true, "middleOut": true,
		"pour": true, "print": true, "rain": true, "slide": true,
	}
	picture := func(c color.RGBA, pos term.Coordinates, width, height int) term.Image {
		src := image.NewRGBA(image.Rect(0, 0, 1, 1))
		src.SetRGBA(0, 0, c)
		return term.Image{Src: src, ID: term.NewImageID(), Pos: pos, Width: width, Height: height}
	}
	pictures := []term.Image{
		picture(color.RGBA{R: 30, G: 160, B: 220, A: 255}, term.Coordinates{X: 4, Y: 2}, 8, 4),
		// A dark wallpaper, some cells of which the fire leaves as they
		// were painted, on some frames and not others.
		picture(color.RGBA{A: 255}, term.Coordinates{}, cols, rows),
	}
	attr := term.Attributes{Fg: term.ColorWhite}
	for _, name := range namedShaderNames() {
		if drawsItsPictures[name] {
			continue
		}
		t.Run(name, func(t *testing.T) {
			sh, ok := buildNamedShader(name, attr, component.FrameCharSetDefault(), shader.Snapshot{}, defaultShaderFPS)
			require.True(t, ok)
			for _, picture := range pictures {
				// Every frame, as the shaders that fade in and out of
				// the screen do so over the first and last of them.
				for frame := range total {
					cells := make([][]term.Cell, rows)
					for y := range cells {
						cells[y] = make([]term.Cell, cols)
						for x := range cells[y] {
							cells[y][x] = term.NewCell('x', 1, attr)
						}
					}
					drawn := term.CloneCells(cells)
					got := shader.ShadeImages(sh, frame, total, cells, []term.Image{picture})
					for _, img := range got {
						r := img.Visible()
						for y := r.Min.Y; y < r.Max.Y; y++ {
							for x := r.Min.X; x < r.Max.X; x++ {
								require.Equal(t, drawn[y][x], cells[y][x],
									"frame %d: the picture is drawn over the effect at %d,%d", frame, x, y)
							}
						}
					}
				}
			}
		})
	}
}

func TestShaderRunnerOpenShaderStartsOnThePicturesOnScreen(t *testing.T) {
	const cols, rows = 40, 12
	ctx := cell.ContextWithPixelSize(context.Background(), cell.PixelSize{Width: 10, Height: 20})
	wallpaper := func(w, h int, c color.NRGBA) tui.Component {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
		}
		return braille.NewComponent(img, func() (int, int) { return 10, 20 }, braille.Blocks).
			WithPicture(func() image.Image { return img })
	}
	screen := &swappable{Component: wallpaper(10, 20, color.NRGBA{R: 255, A: 255})}
	r := new(shaderRunner)
	r.init(handler.NopFromComponent(screen), term.NopInterrupter(), term.Attributes{},
		nopShutdownShaderConfig(),
		loadingShaderConfig{
			shader: func(attr term.Attributes) shader.Shader {
				return shader.GrayFade(shader.DefaultGrayFadeParams(), attr)
			},
			fps: 1, duration: 10 * time.Second,
		},
		openShaderConfig{
			shader: func(attr term.Attributes, from shader.Snapshot) shader.Shader {
				params := shader.DefaultBurnParams()
				params.From = from
				return shader.Burn(params, attr)
			},
			fps: 1, duration: 10 * time.Second,
		},
		component.FrameCharSetDefault())
	t.Cleanup(func() { _ = r.shader.Close() })
	r.Resize(cols, rows)
	draw := func() *cell.BufferWriter {
		buf := cell.NewBufferWriter(ctx, cols, rows)
		r.Draw(buf)
		return buf
	}

	shown := draw()
	require.Len(t, shown.Images(), 1)
	r.startLoading()
	draw()
	r.captureOpenShaderCells()
	screen.swap(wallpaper(40, 10, color.NRGBA{B: 255, A: 255}))
	r.stopLoading()
	first := draw()

	for y, row := range first.RawCells() {
		for x, c := range row {
			require.NotEqual(t, braille.Block, c.Ch, "cell %d,%d shows the fallback for writers without images", x, y)
		}
	}
	require.Len(t, first.Images(), 1, "only the picture that was on screen shows")
	want, got := shown.Images()[0], first.Images()[0]
	assert.Equal(t, want.Visible(), got.Visible())
	assert.Equal(t, gshadertest.Pixels(t, want.Src).Pix, gshadertest.Pixels(t, got.Src).Pix)
}

func TestShaderRunnerOpenShaderStartsOnTheShadedWallpaperOnScreen(t *testing.T) {
	const cols, rows = 40, 12
	dev := &gshadertest.Device{CellSize: image.Pt(10, 20), Color: color.RGBA{R: 15, G: 16, B: 17, A: 255}}
	wallpaper := gshader.New(nil, gshader.Nop(), gshader.Config{Fallback: &filled{ch: 'L'}})
	t.Cleanup(func() { _ = wallpaper.Close() })
	screen := &swappable{Component: wallpaper}
	r := new(shaderRunner)
	r.init(handler.NopFromComponent(screen), term.NopInterrupter(), term.Attributes{},
		nopShutdownShaderConfig(),
		loadingShaderConfig{
			shader: func(attr term.Attributes) shader.Shader {
				return shader.GrayFade(shader.DefaultGrayFadeParams(), attr)
			},
			fps: 1, duration: 10 * time.Second,
		},
		openShaderConfig{
			shader: func(attr term.Attributes, from shader.Snapshot) shader.Shader {
				params := shader.DefaultBurnParams()
				params.From = from
				return shader.Burn(params, attr)
			},
			fps: 1, duration: 10 * time.Second,
		},
		component.FrameCharSetDefault())
	t.Cleanup(func() { _ = r.shader.Close() })
	r.Resize(cols, rows)
	// The screen's writer carries the device, which is valid only during
	// the draw.
	draw := func() *cell.BufferWriter {
		buf := cell.NewBufferWriter(dev.Context(context.Background()), cols, rows)
		r.Draw(buf)
		return buf
	}

	shown := draw()
	require.Len(t, shown.Images(), 1)
	r.startLoading()
	draw()
	r.captureOpenShaderCells()
	screen.swap(&filled{ch: 'N'})
	r.stopLoading()
	first := draw()

	for y, row := range first.RawCells() {
		for x, c := range row {
			require.NotEqual(t, 'L', c.Ch, "cell %d,%d shows the fallback for screens without shaders", x, y)
		}
	}
	require.Len(t, first.Images(), 1, "the wallpaper that was on screen shows")
	want, got := shown.Images()[0], first.Images()[0]
	assert.Equal(t, want.Visible(), got.Visible())
	assert.Equal(t, gshadertest.Pixels(t, want.Src).Pix, gshadertest.Pixels(t, got.Src).Pix)
}

func TestShaderRunnerOpenShaderRevealsThePreviousScreen(t *testing.T) {
	const cols, rows = 40, 12
	for _, name := range []string{
		"burn", "beams", "binaryPath", "decrypt", "expand", "matrix", "middleOut",
		"pour", "print", "rain", "slide",
	} {
		t.Run(name, func(t *testing.T) {
			screen := &swappable{Component: &filled{ch: 'O'}}
			r := new(shaderRunner)
			r.init(handler.NopFromComponent(screen), term.NopInterrupter(), term.Attributes{},
				nopShutdownShaderConfig(),
				loadingShaderConfig{
					shader: func(attr term.Attributes) shader.Shader {
						return shader.GrayFade(shader.DefaultGrayFadeParams(), attr)
					},
					fps: 1, duration: 10 * time.Second,
				},
				openShaderConfig{
					shader: func(attr term.Attributes, from shader.Snapshot) shader.Shader {
						s, ok := buildNamedShader(name, attr, component.FrameCharSetDefault(), from, 1)
						require.True(t, ok)
						return s
					},
					fps: 1, duration: 10 * time.Second,
				},
				component.FrameCharSetDefault())
			t.Cleanup(func() { _ = r.shader.Close() })
			r.Resize(cols, rows)
			draw := func() [][]term.Cell {
				buf := cell.NewBufferWriter(context.Background(), cols, rows)
				r.Draw(buf)
				return buf.RawCells()
			}

			r.startLoading()
			draw()
			r.captureOpenShaderCells()
			screen.swap(&filled{ch: 'N'})
			r.stopLoading()
			old := 0
			for _, row := range draw() {
				for _, c := range row {
					if c.Ch == 'O' {
						old++
					}
				}
			}
			assert.GreaterOrEqual(t, old, cols*rows*3/4, "the first frame shows the screen the workspace took over")
		})
	}
}

func TestShaderRunnerKageOpenShaderReadsTheScreenTakenOver(t *testing.T) {
	const cols, rows = 8, 3
	program := revealProgram(t)
	logo := gshader.Resource(image.NewRGBA(image.Rect(0, 0, 2, 2)), term.NewImageID(), 1)
	screen := &swappable{Component: &filled{ch: 'O'}}
	r := newKageRunner(t, screen, loadingShaderConfig{}, openShaderConfig{
		shader: burnFrom,
		kage: &kageAnimation{
			program: program, uniforms: gshader.Uniforms{"Softness": float32(0.25)},
			images: []gshader.Node{logo},
		},
		duration: time.Second,
	})
	r.Resize(cols, rows)
	dev := &gshadertest.Device{}
	draw := func() *gshadertest.Writer {
		w := &gshadertest.Writer{Ctx: dev.Context(context.Background())}
		r.Draw(w)
		return w
	}

	r.startLoading()
	draw()
	r.captureOpenShaderCells()
	screen.swap(&filled{ch: 'N'})
	r.stopLoading()
	require.IsType(t, &gshader.Component{}, r.shader)
	w := draw()

	call := dev.Calls[len(dev.Calls)-1]
	require.NotNil(t, call.Src)
	assert.Equal(t, 'N', call.Src.Cells[0][0].Ch, "imageSrc0 is the workspace")
	assert.Equal(t, 'N', w.Cells[term.Coordinates{}].Ch, "drawn under the picture")
	run, ok := call.Node.(gshader.RunNode)
	require.True(t, ok, gshadertest.Format(call.Node))
	assert.Same(t, program, run.Program)
	assert.Equal(t, float32(0.25), run.Uniforms["Softness"])
	assert.Equal(t, float32(0), run.Uniforms[gshader.UniformProgress])
	require.Len(t, run.Inputs, 3)
	assert.Equal(t, gshader.Source(), run.Inputs[0])
	taken, ok := run.Inputs[1].(gshader.CellsNode)
	require.True(t, ok, "imageSrc1 is the screen taken over:\n%s", gshadertest.Format(call.Node))
	assert.Equal(t, 'O', taken.Snapshot.Cells[0][0].Ch)
	assert.Len(t, taken.Snapshot.Cells, rows)
	assert.Equal(t, logo, run.Inputs[2], "the images follow")

	draw()
	again := dev.Calls[len(dev.Calls)-1].Node.(gshader.RunNode)
	assert.Equal(t, taken.ID, again.Inputs[1].(gshader.CellsNode).ID, "every frame reads the same kept screen")
}

func TestShaderRunnerKageOpenShaderWhereItCannotRun(t *testing.T) {
	const cols, rows = 40, 12
	tests := []struct {
		name     string
		fallback func(term.Attributes, shader.Snapshot) shader.Shader
		device   *gshadertest.Device
		// wantOld is whether the first frame shows the screen taken over,
		// as the burn does, rather than the workspace.
		wantOld bool
	}{
		{name: "without a device, the fallback plays", fallback: burnFrom, wantOld: true},
		{name: "on a device that cannot, the fallback plays", fallback: burnFrom, device: &gshadertest.Device{Unsupported: true}, wantOld: true},
		{name: "without a fallback, the workspace shows"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			screen := &swappable{Component: &filled{ch: 'O'}}
			r := newKageRunner(t, screen, loadingShaderConfig{}, openShaderConfig{
				shader:   tc.fallback,
				kage:     &kageAnimation{program: revealProgram(t)},
				duration: 10 * time.Second,
			})
			r.Resize(cols, rows)
			ctx := context.Background()
			if tc.device != nil {
				ctx = tc.device.Context(ctx)
			}
			draw := func() [][]term.Cell {
				buf := cell.NewBufferWriter(ctx, cols, rows)
				r.Draw(buf)
				return buf.RawCells()
			}

			r.startLoading()
			draw()
			r.captureOpenShaderCells()
			screen.swap(&filled{ch: 'N'})
			r.stopLoading()
			old := 0
			for _, row := range draw() {
				for _, c := range row {
					if c.Ch == 'O' {
						old++
					}
				}
			}
			if tc.wantOld {
				assert.GreaterOrEqual(t, old, cols*rows*3/4)
			} else {
				assert.Zero(t, old)
			}
			assert.False(t, r.shader.Done(), "the fallback or the program plays on")
		})
	}
}

func TestShaderRunnerKageLoadingShader(t *testing.T) {
	const cols, rows = 8, 3
	screen := &filled{ch: 'O'}
	r := newKageRunner(t, screen, loadingShaderConfig{
		shader:   func(attr term.Attributes) shader.Shader { return shader.GrayFade(shader.DefaultGrayFadeParams(), attr) },
		kage:     &kageAnimation{program: revealProgram(t)},
		run:      time.Second,
		duration: 10 * time.Second,
	}, openShaderConfig{})
	r.Resize(cols, rows)
	dev := &gshadertest.Device{Color: color.RGBA{R: 9, G: 8, B: 7, A: 255}}
	draw := func() {
		r.Draw(&gshadertest.Writer{Ctx: dev.Context(context.Background())})
	}

	r.startLoading()
	require.IsType(t, &gshader.Component{}, r.shader)
	assert.True(t, r.isLoading)
	draw()
	run := dev.Calls[len(dev.Calls)-1].Node.(gshader.RunNode)
	assert.Equal(t, float32(30), run.Uniforms[gshader.UniformTotal], "a run of a second, however long it holds")

	r.captureOpenShaderCells()
	require.Len(t, r.openShaderImages, 1, "the open shader picks up from the loading shader's picture")
	assert.Equal(t, dev.Color, gshadertest.Pixels(t, r.openShaderImages[0].Src).RGBAAt(0, 0))
}

func TestHoldShaderHoldsItsLastFrame(t *testing.T) {
	sh := holdShader{inner: gshader.FromProgram(revealProgram(t), nil), frames: 10}
	for frame, want := range map[int]float32{0: 0, 5: 0.5, 9: 0.9, 10: 1, 300: 1} {
		run := sh.Shade(frame, 300, gshader.Source()).(gshader.RunNode)
		assert.Equal(t, want, run.Uniforms[gshader.UniformProgress], "frame %d", frame)
	}
}

func TestScreensaverConfigPlaysKagePassesThroughTheTimeShader(t *testing.T) {
	assert.ElementsMatch(t, slices.Collect(maps.Keys(screensaverTimeShaders)), slices.Collect(maps.Keys(screensaverTimes)))
	const fps = 10
	total := int(shaderloop.Duration / (time.Second / fps))
	program := revealProgram(t)
	for name := range screensaverTimes {
		t.Run(name, func(t *testing.T) {
			cfg := screensaverConfig{duration: time.Second, fps: fps, timeShader: name}
			kage := cfg.playKage(gshader.FromProgram(program, nil))
			rec := new(frameRecorder)
			cell := cfg.play(rec, 0, 0, term.Attributes{})
			for _, frame := range []int{0, 5, 10, 15, 37} {
				cell.Shade(frame, total, nil)
				run := kage.Shade(frame, total, gshader.Source()).(gshader.RunNode)
				assert.Equal(t, float32(rec.frame), run.Uniforms[gshader.UniformFrame], "frame %d", frame)
			}
		})
	}
}

func TestShaderRunnerKageScreensaver(t *testing.T) {
	tests := []struct {
		name     string
		fallback string
		want     rune
	}{
		{name: "without a fallback, the screen shows", want: 'a'},
		{name: "a fallback plays where the program cannot", fallback: "matrix"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ir := newIdleRunner(t)
			ir.Handler = handler.NopFromComponent(&filled{ch: 'a'})
			ir.screensaverCfg.shaders = []animationShaderSpec{{
				kage: &kageAnimation{program: revealProgram(t)}, fallback: tc.fallback,
			}}
			ir.enableScreensaver(func(d time.Duration, fn func()) *time.Timer {
				ir.timers = append(ir.timers, d)
				ir.fire = fn
				return nil
			}, func(fn func()) bool { fn(); return true })
			ir.startScreensaver(t)
			require.IsType(t, &gshader.Component{}, ir.shader)
			buf := cell.NewBufferWriter(context.Background(), 10, 4)
			ir.Draw(buf)
			shown := 0
			for _, row := range buf.RawCells() {
				for _, c := range row {
					if c.Ch == 'a' {
						shown++
					}
				}
			}
			if tc.want != 0 {
				assert.Equal(t, 40, shown)
			} else {
				assert.Less(t, shown, 40)
			}

			ir.Handle(term.Event{Type: term.EventKey, Ch: 'x'})
			assert.Nil(t, ir.screensaver, "input stops it")
		})
	}
}

func TestShaderRunnerPreviewsWarpAndArrival(t *testing.T) {
	r := newKageRunner(t, &filled{ch: 'a'}, loadingShaderConfig{}, openShaderConfig{})
	r.Resize(4, 2)
	cmd := textapi.Command{Name: "shaderrun"}
	it, _, err := r.Complete(t.Context(), cmd)
	require.NoError(t, err)
	names, err := iterator.ToSlice(t.Context(), it)
	require.NoError(t, err)
	assert.Contains(t, names, "warp")
	cmd.Args = []string{"warp"}
	require.NoError(t, r.HandleCommand(t.Context(), cmd))
	dev := &gshadertest.Device{}
	r.Draw(&gshadertest.Writer{Ctx: dev.Context(t.Context())})
	require.Len(t, dev.Calls, 1)
	assert.Equal(t, "warp.kage", dev.Calls[0].Node.(gshader.RunNode).Program.Name())
	sh := warpPreview(4400*time.Millisecond, 60)
	last := sh.Shade(239, 264, gshader.Source())
	first := sh.Shade(240, 264, gshader.Source()).(gshader.RunNode)
	assert.Equal(t, "arrival.kage", first.Program.Name())
	assert.Equal(t, float32(0), first.Uniforms[gshader.UniformFrame])
	assert.Equal(t, []gshader.Node{gshader.Source(), last}, first.Inputs)
}

func TestShaderRunnerPreviewsWater(t *testing.T) {
	r := newKageRunner(t, &filled{ch: 'a'}, loadingShaderConfig{}, openShaderConfig{})
	r.Resize(4, 2)
	ctx := t.Context()
	cmd := textapi.Command{Name: "shaderrun"}
	it, _, err := r.Complete(ctx, cmd)
	require.NoError(t, err)
	names, err := iterator.ToSlice(ctx, it)
	require.NoError(t, err)
	assert.Contains(t, names, "water")
	for _, tc := range []struct {
		args  []string
		total float32
	}{
		{[]string{"water"}, 720},
		{[]string{"water", "2s", "10"}, 20},
	} {
		cmd.Args = tc.args
		require.NoError(t, r.HandleCommand(ctx, cmd))
		dev := &gshadertest.Device{}
		r.Draw(&gshadertest.Writer{Ctx: dev.Context(ctx)})
		require.Len(t, dev.Calls, 1)
		run := dev.Calls[0].Node.(gshader.RunNode)
		assert.Equal(t, "water.kage", run.Program.Name())
		assert.Equal(t, tc.total, run.Uniforms[gshader.UniformTotal])
		assert.Equal(t, 'a', dev.Calls[0].Src.Cells[0][0].Ch)
	}
}

func TestShaderRunnerShaderrunPlaysAKageFile(t *testing.T) {
	reveal, err := filepath.Abs("testdata/animation_reveal.kage")
	require.NoError(t, err)
	r := newKageRunner(t, &filled{ch: 'a'}, loadingShaderConfig{}, openShaderConfig{})
	var notified []error
	r.notifyError = func(err error) { notified = append(notified, err) }
	r.Resize(4, 2)
	ctx := context.Background()

	require.NoError(t, r.HandleCommand(ctx, textapi.Command{Name: "shaderrun", Args: []string{reveal, "2s", "10"}}))
	require.IsType(t, &gshader.Component{}, r.shader)
	dev := &gshadertest.Device{Err: errors.New("boom")}
	r.Draw(&gshadertest.Writer{Ctx: dev.Context(ctx)})
	run := dev.Calls[0].Node.(gshader.RunNode)
	assert.Equal(t, float32(20), run.Uniforms[gshader.UniformTotal])
	require.Len(t, notified, 1)
	assert.EqualError(t, notified[0], "shaderrun "+reveal+": boom")

	initial := r.shader
	assert.Error(t, r.HandleCommand(ctx, textapi.Command{Name: "shaderrun", Args: []string{"./missing.kage"}}))
	assert.Same(t, initial, r.shader)
}

// filled is a component every cell of which shows ch.
type filled struct {
	ch            rune
	width, height int
}

func (f *filled) Resize(width, height int) { f.width, f.height = width, height }

func (f *filled) Draw(w term.Writer) {
	for y := range f.height {
		for x := range f.width {
			w.SetCell(term.Coordinates{X: x, Y: y}, term.NewCell(f.ch, 1, term.Attributes{Fg: term.ColorWhite}))
		}
	}
}

// swappable is a component whose content can be replaced, like the
// screen when a workspace opens.
type swappable struct {
	tui.Component
	width, height int
}

func (s *swappable) Resize(width, height int) {
	s.width, s.height = width, height
	s.Component.Resize(width, height)
}

func (s *swappable) swap(c tui.Component) {
	c.Resize(s.width, s.height)
	s.Component = c
}

func TestShaderRunnerLoadingCover(t *testing.T) {
	const cols, rows = 20, 6
	defAttr := term.Attributes{Fg: term.ColorWhite, Bg: term.ColorNavy}
	// The shaders are told apart by how many frames they play.
	const loadingFrames, openFrames, introFrames = 10, 9, 8
	tests := []struct {
		name string
		// settledFirst closes the images before the cover goes up.
		settledFirst bool
		// noLoading configures no loading animation.
		noLoading bool
		// drawn draws the cover before the images settle.
		drawn    bool
		introDue bool
		// loading opens a workspace under the cover.
		loading bool
		// want is how many frames the shader playing once the cover is
		// gone plays, 0 for the one that played when it went up.
		want int
	}{
		{name: "images settled already put up no cover", settledFirst: true},
		{name: "no loading animation puts up no cover", noLoading: true},
		{name: "images that settle before the first frame reveal nothing"},
		{name: "a drawn cover reveals the screen from the cover", drawn: true, want: openFrames},
		{name: "a drawn cover ends into the intro that was due", drawn: true, introDue: true,
			want: introFrames},
		{name: "the intro plays even if the cover was not seen", introDue: true, want: introFrames},
		{name: "a drawn cover ends into the loading shader of a workspace opening", drawn: true,
			loading: true, want: loadingFrames},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loading := loadingShaderConfig{
				shader: fakeLoadingShader(), fps: 1, duration: loadingFrames * time.Second,
			}
			if tt.noLoading {
				loading = loadingShaderConfig{}
			}
			r := new(shaderRunner)
			r.init(handler.NopFromComponent(&filled{ch: 'O'}), term.NopInterrupter(), defAttr,
				nopShutdownShaderConfig(), loading,
				openShaderConfig{
					shader: func(attr term.Attributes, from shader.Snapshot) shader.Shader {
						params := shader.DefaultBurnParams()
						params.From = from
						return shader.Burn(params, attr)
					},
					fps: 1, duration: openFrames * time.Second,
				},
				component.FrameCharSetDefault())
			r.initShaderCfg = initShaderConfig{
				fps:      1,
				duration: introFrames * time.Second,
			}
			t.Cleanup(func() { _ = r.Close() })
			r.Resize(cols, rows)
			draw := func() [][]term.Cell {
				buf := cell.NewBufferWriter(context.Background(), cols, rows)
				r.Draw(buf)
				return buf.RawCells()
			}
			// screen counts the cells of frame that show the screen
			// rather than the cover.
			screen := func(frame [][]term.Cell) int {
				n := 0
				for _, row := range frame {
					for _, c := range row {
						if c.Ch == 'O' {
							n++
						}
					}
				}
				return n
			}

			images := make(chan struct{})
			if tt.settledFirst {
				close(images)
			}
			initial := r.shader
			r.waitForImages(images)
			if tt.settledFirst || tt.noLoading {
				assert.Nil(t, r.cover)
				assert.Equal(t, cols*rows, screen(draw()))
				return
			}
			require.NotNil(t, r.cover)
			assert.Equal(t, loadingFrames, cellTotal(t, r.cover.anim), "the cover plays the loading animation")
			if tt.introDue {
				r.runIntro()
				assert.Same(t, initial, r.shader, "the intro waits for the screen to show")
			}
			if tt.drawn {
				assert.Zero(t, screen(draw()), "the cover hides the screen")
			}
			if tt.loading {
				r.startLoading()
				assert.Zero(t, screen(draw()), "the cover hides the loading shader")
			}
			close(images)
			first := draw()
			assert.Nil(t, r.cover)
			assert.False(t, r.introDue)
			if tt.want == 0 {
				assert.Same(t, initial, r.shader)
				assert.Equal(t, cols*rows, screen(first))
				return
			}
			if tt.introDue {
				require.IsType(t, &wallpaperIntro{}, r.shader)
				assert.Equal(t, time.Duration(tt.want)*time.Second, r.shader.(*wallpaperIntro).cfg.Duration)
				return
			}
			assert.Equal(t, tt.want, cellTotal(t, r.shader))
			if tt.want == openFrames {
				assert.Less(t, screen(first), cols*rows/4,
					"the first frame of the reveal shows the cover")
			}
		})
	}
}

func TestShaderRunnerKageLoadingCover(t *testing.T) {
	const cols, rows = 8, 3
	r := newKageRunner(t, &filled{ch: 'O'},
		loadingShaderConfig{kage: &kageAnimation{program: revealProgram(t)}, duration: 10 * time.Second},
		openShaderConfig{kage: &kageAnimation{program: revealProgram(t)}, duration: 10 * time.Second})
	r.Resize(cols, rows)
	dev := &gshadertest.Device{Color: color.RGBA{R: 9, G: 8, B: 7, A: 255}}
	draw := func() {
		r.Draw(&gshadertest.Writer{Ctx: dev.Context(context.Background())})
	}
	initial := r.shader

	images := make(chan struct{})
	r.waitForImages(images)
	require.NotNil(t, r.cover, "a Kage loading shader covers the screen")
	require.IsType(t, &gshader.Component{}, r.cover.anim)
	draw()
	require.Len(t, dev.Calls, 1, "the cover plays the program")
	assert.Same(t, initial, r.shader)

	close(images)
	draw()
	assert.Nil(t, r.cover)
	require.IsType(t, &gshader.Component{}, r.shader, "the Kage open shader reveals the screen")
	assert.NotSame(t, initial, r.shader)
}

const testIdleTimeout = 10 * time.Minute

// idleRunner is a shaderRunner with a screensaver whose clock, timers and
// event loop the test drives.
type idleRunner struct {
	*shaderRunner
	inner  *eventRecorder
	clock  time.Time
	timers []time.Duration
	fire   func()
}

func newIdleRunner(t *testing.T, shaders ...string) *idleRunner {
	ir := &idleRunner{
		shaderRunner: new(shaderRunner),
		inner:        &eventRecorder{Handler: handler.Nop()},
		clock:        time.Unix(1_000_000, 0),
	}
	ir.init(ir.inner, term.NopInterrupter(), term.Attributes{},
		nopShutdownShaderConfig(), loadingShaderConfig{}, openShaderConfig{},
		component.FrameCharSetDefault())
	t.Cleanup(func() { _ = ir.Close() })
	ir.now = func() time.Time { return ir.clock }
	ir.screensaverCfg = screensaverConfig{
		idleTimeout: testIdleTimeout,
		duration:    time.Second,
		fps:         defaultShaderFPS,
		timeShader:  defaultScreensaverTimeShader,
	}
	for _, name := range shaders {
		ir.screensaverCfg.shaders = append(ir.screensaverCfg.shaders, animationShaderSpec{name: name})
	}
	ir.Resize(10, 4)
	ir.enableScreensaver(func(d time.Duration, fn func()) *time.Timer {
		ir.timers = append(ir.timers, d)
		ir.fire = fn
		return nil
	}, func(fn func()) bool {
		fn()
		return true
	})
	return ir
}

// settle waits for the shader playing to finish, like the intro does.
func (ir *idleRunner) settle(t *testing.T) {
	t.Helper()
	require.NoError(t, ir.shader.Close())
	require.Eventually(t, ir.shader.Done, time.Second, time.Millisecond)
}

// startScreensaver lets the idle timeout pass and fires the timer.
func (ir *idleRunner) startScreensaver(t *testing.T) {
	t.Helper()
	ir.settle(t)
	ir.clock = ir.clock.Add(testIdleTimeout)
	ir.fire()
	require.NotNil(t, ir.screensaver)
	require.Same(t, ir.screensaver, ir.shader)
}

type eventRecorder struct {
	tui.Handler
	events []term.Event
}

func (e *eventRecorder) Handle(ev term.Event) (exit, handled bool) {
	e.events = append(e.events, ev)
	return false, true
}

func TestShaderRunnerScreensaverWithoutShaders(t *testing.T) {
	ir := newIdleRunner(t)
	initial := ir.shader
	key := term.Event{Type: term.EventKey, Ch: 'a'}

	_, handled := ir.Handle(key)

	assert.True(t, handled)
	assert.Equal(t, []term.Event{key}, ir.inner.events)
	assert.Empty(t, ir.timers)
	assert.Same(t, initial, ir.shader)
}

func TestShaderRunnerScreensaverWaitsForTheIdleTimeout(t *testing.T) {
	ir := newIdleRunner(t, "nop")
	require.Equal(t, []time.Duration{testIdleTimeout}, ir.timers)
	ir.settle(t)
	initial := ir.shader

	ir.clock = ir.clock.Add(4 * time.Minute)
	ir.fire()

	assert.Same(t, initial, ir.shader)
	assert.Nil(t, ir.screensaver)
	assert.Equal(t, []time.Duration{testIdleTimeout, 6 * time.Minute}, ir.timers,
		"checks again once the rest of the timeout passed")
}

func TestShaderRunnerScreensaverStartsOnceIdle(t *testing.T) {
	ir := newIdleRunner(t, "nop", "grayFade")
	initial := ir.shader

	ir.startScreensaver(t)

	assert.NotSame(t, initial, ir.shader)
	assert.Equal(t, int(shaderloop.Duration/(time.Second/defaultShaderFPS)), cellTotal(t, ir.shader))
	assert.Len(t, ir.timers, 1, "no timer runs while the screensaver plays")
	assert.NotPanics(t, func() { ir.Draw(cell.NewBufferWriter(context.Background(), 10, 4)) })
}

func TestShaderRunnerScreensaversTakeTurns(t *testing.T) {
	ir := newIdleRunner(t, "nop", "grayFade", "burn")
	key := term.Event{Type: term.EventKey, Ch: 'a'}

	var played []int
	for range 4 {
		played = append(played, ir.screensaverNext)
		ir.startScreensaver(t)
		ir.Handle(key)
		ir.fire()
	}

	assert.Equal(t, []int{0, 1, 2, 0}, played)
}

func TestShaderRunnerSetScreensaver(t *testing.T) {
	key := term.Event{Type: term.EventKey, Ch: 'a'}
	t.Run("shaders set later arm the rest of the idle timeout", func(t *testing.T) {
		ir := newIdleRunner(t)
		require.Empty(t, ir.timers)
		ir.clock = ir.clock.Add(4 * time.Minute)
		cfg := ir.screensaverCfg
		cfg.shaders = []animationShaderSpec{{name: "nop"}}

		ir.setScreensaver(cfg)

		assert.Equal(t, []time.Duration{testIdleTimeout - 4*time.Minute}, ir.timers)
		ir.startScreensaver(t)
	})
	t.Run("without shaders, the armed timer plays nothing", func(t *testing.T) {
		ir := newIdleRunner(t, "nop", "grayFade")
		ir.screensaverNext = 1
		cfg := ir.screensaverCfg
		cfg.shaders = nil

		ir.setScreensaver(cfg)

		assert.Zero(t, ir.screensaverNext, "the next shaders play from the first")
		ir.settle(t)
		initial := ir.shader
		ir.clock = ir.clock.Add(testIdleTimeout)
		assert.NotPanics(t, ir.fire)
		assert.Same(t, initial, ir.shader)
		assert.Nil(t, ir.screensaver)
		ir.Handle(key)
		assert.Len(t, ir.timers, 1, "input arms no timer")
	})
	t.Run("input stops a screensaver turned off while it plays", func(t *testing.T) {
		ir := newIdleRunner(t, "nop")
		ir.startScreensaver(t)
		screensaver := ir.shader
		ir.setScreensaver(screensaverConfig{})

		ir.Handle(key)

		assert.Nil(t, ir.screensaver)
		assert.NotSame(t, screensaver, ir.shader)
		assert.Eventually(t, screensaver.Done, time.Second, time.Millisecond)
	})
}

func TestScreensaverConfigPlaysPassesThroughTheTimeShader(t *testing.T) {
	const fps = 10
	total := int(shaderloop.Duration / (time.Second / fps))
	// The start and middle of the first two passes of a second.
	frames := []int{0, 5, 10, 15}
	for _, tc := range []struct {
		timeShader string
		want       []float64
	}{
		{timeShader: "loop", want: []float64{0, 0.5, 0, 0.5}},
		{timeShader: "ping_pong", want: []float64{0, 1, 0, 1}},
		{timeShader: "reverse", want: []float64{1, 0.5, 1, 0.5}},
		{timeShader: "accelerate", want: []float64{0, 0.25, 0, 0.25}},
		{timeShader: "decelerate", want: []float64{0, 0.75, 0, 0.75}},
		{timeShader: "boomerang", want: []float64{0, 1, 0, 1}},
	} {
		t.Run(tc.timeShader, func(t *testing.T) {
			cfg := screensaverConfig{duration: time.Second, fps: fps, timeShader: tc.timeShader}
			rec := new(frameRecorder)
			s := cfg.play(rec, 0, 0, term.Attributes{})
			var got []float64
			for _, frame := range frames {
				s.Shade(frame, total, nil)
				require.Equal(t, total, rec.total)
				got = append(got, math.Round(100*float64(rec.frame)/float64(total))/100)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestScreensaverConfigPlaysAFireWholeCyclesAPass(t *testing.T) {
	const fps = 10
	const cycle = 4 * time.Second
	total := int(shaderloop.Duration / (time.Second / fps))
	for _, tc := range []struct {
		name     string
		duration time.Duration
		// want is how far through its cycle the fire is at each frame.
		want map[int]float64
	}{
		{
			name:     "a pass shorter than the cycle lasts the cycle",
			duration: time.Second,
			want:     map[int]float64{0: 0, 10: 0.25, 20: 0.5, 39: 0.975, 40: 0, 60: 0.5},
		},
		{
			name:     "a pass longer than the cycle plays it over and over",
			duration: 10 * time.Second,
			want:     map[int]float64{0: 0, 20: 0.5, 40: 0, 100: 0.5, 119: 0.975, 120: 0, 140: 0.5},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := screensaverConfig{duration: tc.duration, fps: fps, timeShader: "loop"}
			rec := new(frameRecorder)
			s := cfg.play(rec, cycle, 0, term.Attributes{})
			for frame, want := range tc.want {
				s.Shade(frame, total, nil)
				assert.InDelta(t, want, float64(rec.frame)/float64(rec.total), 0.001, "frame %d", frame)
			}
		})
	}
}

func TestShaderRunnerScreensaverFadesInOnlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cycle   time.Duration
		fadesIn bool
	}{
		{"blaze", shaderloop.BlazeCycle, true},
		{"inferno", shaderloop.InfernoCycle, true},
		{"flames", 0, false},
		{"shine", 0, false},
	} {
		name := tc.name
		t.Run(name, func(t *testing.T) {
			ir := newIdleRunner(t, name)
			cfg := ir.screensaverCfg
			screensaver := ir.screensaverShader(name)
			bare, ok := namedShader(name, ir.defAttr, ir.fc, shader.Snapshot{})
			require.True(t, ok)
			frames := func(d time.Duration) int { return int(d / (time.Second / time.Duration(cfg.fps))) }
			total := frames(shaderloop.Duration)
			// A pass of a fire lasts its cycle, longer than the second of cfg.
			pass := frames(max(cfg.duration, tc.cycle))
			looped := cfg.play(bare, tc.cycle, 0, ir.defAttr)
			in := makeScreensaverCanvas()
			shade := func(s shader.Shader, frame int) [][]term.Cell {
				out := term.CloneCells(in)
				s.Shade(frame, total, out)
				return out
			}

			fading := false
			for frame := range frames(cfg.duration) / 2 {
				fading = fading || !assert.ObjectsAreEqual(shade(looped, frame), shade(screensaver, frame))
			}
			assert.Equal(t, tc.fadesIn, fading, "the first pass fades in")
			// Every later pass, across its seams, is the shader itself.
			for _, frame := range []int{pass - 1, pass, pass + 1, 2*pass - 1, 2 * pass, 5 * pass, total/2 - 1, total / 2} {
				require.Equal(t, shade(looped, frame), shade(screensaver, frame), "frame %d", frame)
			}
		})
	}
}

// makeScreensaverCanvas returns a small canvas of text.
func makeScreensaverCanvas() [][]term.Cell {
	out := make([][]term.Cell, 4)
	for y := range out {
		out[y] = make([]term.Cell, 10)
		for x := range out[y] {
			out[y][x] = term.NewCell(rune('a'+x+y), 1, term.Attributes{Fg: term.ColorWhite})
		}
	}
	return out
}

// frameRecorder records the frame and total it last shaded.
type frameRecorder struct{ frame, total int }

func (r *frameRecorder) Shade(frame, total int, _ [][]term.Cell) {
	r.frame, r.total = frame, total
}

func TestShaderRunnerScreensaverWaitsForThePlayingShader(t *testing.T) {
	ir := newIdleRunner(t, "nop")
	ir.runShader(shader.Nop(), defaultShaderFPS, time.Hour)
	intro := ir.shader

	ir.clock = ir.clock.Add(testIdleTimeout)
	ir.fire()

	assert.Same(t, intro, ir.shader)
	assert.Nil(t, ir.screensaver)
	assert.Equal(t, []time.Duration{testIdleTimeout, testIdleTimeout}, ir.timers)
}

func TestShaderRunnerScreensaverEvents(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ev    term.Event
		wakes bool
	}{
		{name: "key", ev: term.Event{Type: term.EventKey, Ch: 'a'}, wakes: true},
		{name: "mouse motion", ev: term.Event{Type: term.EventMouse, MouseX: 3, MouseY: 2}, wakes: true},
		{name: "mouse click", ev: term.Event{Type: term.EventMouse, Key: term.MouseLeft}, wakes: true},
		{name: "paste start", ev: term.Event{Type: term.EventPasteStart}, wakes: true},
		{name: "paste end", ev: term.Event{Type: term.EventPasteEnd}, wakes: true},
		{name: "interrupt", ev: term.Event{Type: term.EventInterrupt}},
		{name: "focus", ev: term.Event{Type: term.EventFocus}},
		{name: "unfocus", ev: term.Event{Type: term.EventUnfocus}},
		{name: "resize", ev: term.Event{Type: term.EventResize}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ir := newIdleRunner(t, "nop")
			ir.startScreensaver(t)
			screensaver := ir.shader
			idleSince := ir.lastInput
			ir.clock = ir.clock.Add(time.Minute)

			_, handled := ir.Handle(tc.ev)

			assert.True(t, handled)
			assert.Equal(t, []term.Event{tc.ev}, ir.inner.events,
				"the event reaches the IDE whether or not it wakes the screensaver")
			if !tc.wakes {
				assert.Same(t, screensaver, ir.shader)
				assert.Equal(t, idleSince, ir.lastInput)
				assert.Len(t, ir.timers, 1)
				return
			}
			assert.NotSame(t, screensaver, ir.shader)
			assert.Nil(t, ir.screensaver)
			assert.Equal(t, ir.clock, ir.lastInput)
			assert.Equal(t, []time.Duration{testIdleTimeout, testIdleTimeout}, ir.timers)
		})
	}
}

func TestShaderRunnerScreensaverInputWhileArmed(t *testing.T) {
	ir := newIdleRunner(t, "nop")
	ir.settle(t)
	key := term.Event{Type: term.EventKey, Ch: 'a'}

	for range 3 {
		ir.clock = ir.clock.Add(time.Minute)
		ir.Handle(key)
	}
	assert.Len(t, ir.timers, 1, "input only records when it happened")

	ir.clock = ir.clock.Add(7 * time.Minute)
	ir.fire()
	assert.Nil(t, ir.screensaver)
	assert.Equal(t, []time.Duration{testIdleTimeout, 3 * time.Minute}, ir.timers)
}

func TestShaderRunnerPointerLeaves(t *testing.T) {
	t.Parallel()
	for _, size := range []term.Coordinates{{X: 100, Y: 30}, {X: 2, Y: 2}} {
		ir := newIdleRunner(t, "nop")
		ir.startScreensaver(t)
		handlertest.RunPointerLeaves(t, ir, size.X, size.Y)
	}
}

func TestShaderRunnerScreensaverAfterClose(t *testing.T) {
	ir := newIdleRunner(t, "nop")
	ir.settle(t)
	initial := ir.shader
	ir.clock = ir.clock.Add(testIdleTimeout)

	require.NoError(t, ir.Close())
	ir.fire()

	assert.Same(t, initial, ir.shader)
	assert.Nil(t, ir.screensaver)
	assert.Len(t, ir.timers, 1)
}

// cellTotal returns the frames of a, which must be a cell shader's.
func cellTotal(t *testing.T, a animation) int {
	t.Helper()
	comp, ok := a.(*shader.Component)
	require.True(t, ok, "%T is not a cell shader", a)
	return comp.Total()
}

// revealProgram returns the program of testdata/animation_reveal.kage,
// which reads the screen, the screen taken over and a picture.
func revealProgram(t *testing.T) *gshader.Program {
	t.Helper()
	program, err := shaderProgramFile("testdata/animation_reveal.kage")
	require.NoError(t, err)
	return program
}

// newKageRunner returns a runner over screen that plays the gray fade
// while loading unless loading sets a shader, and open when it ends.
func newKageRunner(t *testing.T, screen tui.Component, loading loadingShaderConfig, open openShaderConfig) *shaderRunner {
	t.Helper()
	if loading.shader == nil && loading.kage == nil {
		loading = loadingShaderConfig{
			shader: func(attr term.Attributes) shader.Shader {
				return shader.GrayFade(shader.DefaultGrayFadeParams(), attr)
			},
			fps: 1, duration: 10 * time.Second,
		}
	}
	r := new(shaderRunner)
	r.init(handler.NopFromComponent(screen), term.NopInterrupter(), term.Attributes{},
		nopShutdownShaderConfig(), loading, open, component.FrameCharSetDefault())
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// burnFrom burns away the screen from.
func burnFrom(attr term.Attributes, from shader.Snapshot) shader.Shader {
	params := shader.DefaultBurnParams()
	params.From = from
	return shader.Burn(params, attr)
}
