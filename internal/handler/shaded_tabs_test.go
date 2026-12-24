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

package handler

import (
	"context"
	"image"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"go.uber.org/goleak"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/component/imageuri/imageuritest"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/component/shader/shaderloop"
	"unstable.build/rune/internal/handler/handlertest"
	"unstable.build/rune/internal/term/animframe"
)

func newTestShadedTabs(cfg ShadedTabsConfig) *ShadedTabs {
	tabs := NewTabs()
	tabs.SetBorder(false)
	tabs.Add('A', "alpha")
	tabs.Add('B', "beta")
	tabs.SetFocus(0)
	s := NewShadedTabs(tabs, cfg)
	s.Resize(20, 1)
	return s
}

func drawShadedTabs(s *ShadedTabs) []term.Cell {
	w := term.NewStringWriter(20, 1)
	s.Draw(w)
	return w.Cells()
}

// tabKage is a Kage that draws the tabs as they are.
var tabKage = gshader.MustProgram("tab.kage", []byte(`//kage:unit pixels

package main

var Total float

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	return imageSrc0At(srcPos)
}
`))

func TestShadedTabsRunsOnlyWhileActive(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	s := newTestShadedTabs(ShadedTabsConfig{
		TabEffect:   TabEffect{Shader: "pulse"},
		Interrupter: term.NopInterrupter(),
		Active:      func() []int { return []int{1} },
	})
	plain := drawShadedTabs(s)

	require.True(t, s.SetRunning(true))
	assert.True(t, s.Running())
	assert.False(t, s.SetRunning(true),
		"starting a running effect must not report a transition")
	_ = drawShadedTabs(s)

	require.True(t, s.SetRunning(false))
	assert.False(t, s.Running())
	assert.False(t, s.SetRunning(false),
		"stopping a stopped effect must not report a transition")
	assert.Equal(t, plain, drawShadedTabs(s))
}

func TestShadedTabsLeavesIconsAlone(t *testing.T) {
	// glsl effects keep a worker pool that is reused across frames and
	// only reaped once the shader is garbage collected.
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent(), goleak.IgnoreAnyFunction(
		"unstable.build/rune/internal/component/shader/glslshader.(*glslHelper).initWorkers.func1"))
	s := newTestShadedTabs(ShadedTabsConfig{
		TabEffect:   TabEffect{Shader: "inferno", FPS: 100},
		Interrupter: term.NopInterrupter(),
		Active:      func() []int { return []int{1} },
	})
	plain := drawShadedTabs(s)
	// beta's icon sits at 9 and its name at [11, 15).
	require.Equal(t, 'B', plain[9].Ch)
	require.Equal(t, 'b', plain[11].Ch)

	require.True(t, s.SetRunning(true))
	defer s.SetRunning(false)
	// Early frames may not change a cell yet, so keep drawing until the
	// name is visibly painted; no frame may touch anything else.
	painted := false
	for deadline := time.Now().Add(5 * time.Second); !painted && time.Now().Before(deadline); {
		for x, c := range drawShadedTabs(s) {
			if x >= 11 && x < 15 {
				painted = painted || c != plain[x]
				continue
			}
			require.Equal(t, plain[x], c, "cell %d", x)
		}
		time.Sleep(5 * time.Millisecond)
	}
	require.True(t, painted, "the effect never painted the active tab's name")
}

func TestShadedTabsColor(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	s := newTestShadedTabs(ShadedTabsConfig{
		TabEffect: TabEffect{
			Shader: "pulse",
			FPS:    100,
			Params: shaderloop.Params{
				Pulse: shaderloop.PulseParams{Color: term.NewRGBColor(0, 255, 0)},
			},
		},
		DefAttr:     term.Attributes{Fg: term.NewRGBColor(0, 0, 0)},
		Interrupter: term.NopInterrupter(),
		Active:      func() []int { return []int{1} },
	})
	plain := drawShadedTabs(s)
	require.True(t, s.SetRunning(true))
	defer s.SetRunning(false)
	painted := false
	for deadline := time.Now().Add(5 * time.Second); !painted && time.Now().Before(deadline); {
		cells := drawShadedTabs(s)
		// beta's name sits at [11, 15).
		for x := 11; x < 15; x++ {
			if cells[x].Fg == plain[x].Fg {
				continue
			}
			painted = true
			r, g, b := cells[x].Fg.RGB()
			assert.Truef(t, r == 0 && g > 0 && b == 0,
				"cell %d blends toward green: rgb(%d, %d, %d)", x, r, g, b)
		}
		time.Sleep(5 * time.Millisecond)
	}
	require.True(t, painted, "the effect never painted the active tab's name")
}

func TestShadedTabsSetDefAttr(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	s := newTestShadedTabs(ShadedTabsConfig{
		TabEffect: TabEffect{
			Shader: "pulse",
			FPS:    100,
			Params: shaderloop.Params{
				Pulse: shaderloop.PulseParams{Color: term.NewRGBColor(0, 255, 0)},
			},
		},
		DefAttr:     term.Attributes{Fg: term.NewRGBColor(255, 0, 0)},
		Interrupter: term.NopInterrupter(),
		Active:      func() []int { return []int{1} },
	})
	s.SetDefAttr(term.Attributes{Fg: term.NewRGBColor(0, 0, 0)})
	plain := drawShadedTabs(s)
	require.True(t, s.SetRunning(true))
	defer s.SetRunning(false)
	painted := false
	for deadline := time.Now().Add(5 * time.Second); !painted && time.Now().Before(deadline); {
		cells := drawShadedTabs(s)
		// beta's name sits at [11, 15).
		for x := 11; x < 15; x++ {
			if cells[x].Fg == plain[x].Fg {
				continue
			}
			painted = true
			r, _, _ := cells[x].Fg.RGB()
			assert.Zero(t, r, "cell %d blends from the attributes set last", x)
		}
		time.Sleep(5 * time.Millisecond)
	}
	require.True(t, painted, "the effect never painted the active tab's name")
}

func TestShadedTabsDrawsImagesWhileRunning(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	const uri = "file:///tab.png"
	g := tcomponent.NewFrameGraphics(imageuritest.NewCache(map[string]image.Image{uri: image.NewRGBA(image.Rect(0, 0, 1, 1))}), term.NopInterrupter())
	defer func() { assert.NoError(t, g.Close()) }()
	img := g.Image(uri)
	s := newTestShadedTabs(ShadedTabsConfig{
		TabEffect:   TabEffect{Shader: "pulse"},
		Interrupter: term.NopInterrupter(),
		Active:      func() []int { return []int{1} },
	})
	s.SetGraphics(g, &tcomponent.TabImages{ButtonImages: component.ButtonImages{
		Idle: component.ButtonImage{Left: img, Middle: img, Right: img},
	}}, tcomponent.LineGraphics{})
	draw := func() []term.Image {
		w := &imageRecorder{StringWriter: term.NewStringWriter(20, 1)}
		s.Draw(w)
		return w.images
	}
	plain := draw()
	require.NotEmpty(t, plain)

	require.True(t, s.SetRunning(true))
	defer s.SetRunning(false)
	assert.Len(t, draw(), len(plain), "every tab image draws under the effect")
}

func TestShadedTabsSetEffect(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	s := newTestShadedTabs(ShadedTabsConfig{
		TabEffect:   TabEffect{Shader: "pulse"},
		Interrupter: term.NopInterrupter(),
		Active:      func() []int { return []int{1} },
	})
	require.True(t, s.SetRunning(true))
	require.IsType(t, &shader.Component{}, s.shader)

	s.SetEffect(TabEffect{Kage: gshader.FromProgram(tabKage, nil), Outset: 2})
	assert.False(t, s.Running(), "the effect it ran stops")
	assert.Equal(t, 'A', drawShadedTabs(s)[2].Ch, "the bar keeps room for the outset at its ends")
	require.True(t, s.SetRunning(true))
	assert.IsType(t, &gshader.Component{}, s.shader, "it starts the effect set last")

	s.SetEffect(TabEffect{})
	assert.False(t, s.Running())
	assert.Equal(t, 'A', drawShadedTabs(s)[0].Ch, "without Kage the bar keeps no room")
	assert.False(t, s.SetRunning(true), "there is no effect to start")
}

// imageRecorder records the images drawn on it.
type imageRecorder struct {
	*term.StringWriter
	images []term.Image
}

func (w *imageRecorder) DrawImage(img term.Image) bool {
	w.images = append(w.images, img)
	return true
}

func TestShadedTabsWithoutShaderDrawsTabs(t *testing.T) {
	active := func() []int { return []int{0} }
	for _, tc := range []struct {
		name string
		cfg  ShadedTabsConfig
	}{
		{"empty name", ShadedTabsConfig{
			Interrupter: term.NopInterrupter(), Active: active}},
		{"unknown name", ShadedTabsConfig{
			TabEffect: TabEffect{Shader: "radarFrame"}, Interrupter: term.NopInterrupter(), Active: active}},
		{"no interrupter", ShadedTabsConfig{TabEffect: TabEffect{Shader: "pulse"}, Active: active}},
		{"no active callback", ShadedTabsConfig{
			TabEffect: TabEffect{Shader: "pulse"}, Interrupter: term.NopInterrupter()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestShadedTabs(tc.cfg)
			assert.False(t, s.SetRunning(true))
			assert.False(t, s.Running())
			assert.Equal(t, 'A', drawShadedTabs(s)[0].Ch)
		})
	}
}

func TestShadedTabsHonoursConfiguredFPS(t *testing.T) {
	for _, tc := range []struct {
		name string
		fps  int
		want int
	}{
		{name: "configured", fps: 12, want: 12},
		{name: "unset falls back", fps: 0, want: shaderloop.DefaultFPS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestShadedTabs(ShadedTabsConfig{
				TabEffect:   TabEffect{Shader: "pulse", FPS: tc.fps},
				Interrupter: term.NopInterrupter(),
				Active:      func() []int { return nil },
			})
			require.True(t, s.SetRunning(true))
			require.IsType(t, &shader.Component{}, s.shader)
			assert.Equal(t,
				int(shaderloop.Duration/(time.Second/time.Duration(tc.want))),
				s.shader.(*shader.Component).Total())
			require.True(t, s.SetRunning(false))
		})
	}
}

func TestShadedTabsInterruptsForAnimationFrames(t *testing.T) {
	tests := []struct {
		name   string
		effect TabEffect
	}{
		{name: "the effect", effect: TabEffect{Shader: "pulse", FPS: 100}},
		{
			name: "the effect that plays where Kage cannot run",
			effect: TabEffect{
				Shader: "pulse", FPS: 100, Kage: gshader.FromProgram(tabKage, nil),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frames := make(chan bool, 1)
			s := newTestShadedTabs(ShadedTabsConfig{
				TabEffect: tt.effect,
				Interrupter: term.FuncInterrupter(func(ctx context.Context) error {
					select {
					case frames <- animframe.FromContext(ctx):
					default:
					}
					return nil
				}),
				Active: func() []int { return []int{1} },
			})
			require.True(t, s.SetRunning(true))
			defer s.SetRunning(false)
			_ = drawShadedTabs(s)

			select {
			case frame := <-frames:
				assert.True(t, frame, "the effect asks for a draw that shows nothing new but its next frame")
			case <-time.After(5 * time.Second):
				t.Fatal("the effect never interrupted")
			}
		})
	}
}

func TestShadedTabsKage(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	newKage := func(effect string) *ShadedTabs {
		return newTestShadedTabs(ShadedTabsConfig{
			TabEffect: TabEffect{
				Shader: effect,
				Kage:   gshader.FromProgram(tabKage, nil),
				FPS:    10,
				Loop:   2 * time.Second,
				Params: shaderloop.Params{
					Pulse: shaderloop.PulseParams{Color: term.NewRGBColor(0, 255, 0), Intensity: 1},
				},
			},
			DefAttr:     term.Attributes{Fg: term.NewRGBColor(0, 0, 0)},
			Interrupter: term.NopInterrupter(),
			Active:      func() []int { return []int{1} },
		})
	}

	t.Run("runs over each active tab a loop at a time", func(t *testing.T) {
		s := newKage("pulse")
		require.True(t, s.SetRunning(true))
		defer s.SetRunning(false)
		dev := &gshadertest.Device{}
		w := &gshadertest.Writer{Ctx: dev.Context(context.Background())}
		s.Draw(w)

		require.Len(t, dev.Calls, 1)
		var crops []image.Rectangle
		var run gshader.RunNode
		gshader.Walk(dev.Calls[0].Node, func(n gshader.Node) {
			switch n := n.(type) {
			case gshader.CropNode:
				crops = append(crops, n.Rect)
			case gshader.RunNode:
				run = n
			}
		})
		// beta sits at [9, 15), its icon included.
		assert.Equal(t, []image.Rectangle{image.Rect(9, 0, 15, 1)}, crops)
		assert.Equal(t, gshader.CellRect(image.Rect(0, 0, 6, 1)), run.Uniforms[gshader.UniformTab])
		assert.Equal(t, float32(20), run.Uniforms[gshader.UniformTotal], "a run lasts the loop")
		require.Len(t, w.Images, 1)
		assert.Equal(t, 'b', w.Cells[term.Coordinates{X: 11}].Ch, "the labels draw under the picture")
	})

	t.Run("plays the effect where it cannot run", func(t *testing.T) {
		s := newKage("pulse")
		plain := drawShadedTabs(s)
		require.True(t, s.SetRunning(true))
		defer s.SetRunning(false)
		painted := false
		for deadline := time.Now().Add(5 * time.Second); !painted && time.Now().Before(deadline); {
			cells := drawShadedTabs(s)
			for x := 11; x < 15; x++ {
				painted = painted || cells[x].Fg != plain[x].Fg
			}
			time.Sleep(5 * time.Millisecond)
		}
		require.True(t, painted, "the effect never painted the active tab's name")
	})

	t.Run("without an effect leaves the labels as they are where it cannot run", func(t *testing.T) {
		s := newKage("")
		plain := drawShadedTabs(s)
		require.True(t, s.SetRunning(true))
		defer s.SetRunning(false)
		assert.Equal(t, plain, drawShadedTabs(s))
	})
}

func TestShadedTabsActiveRects(t *testing.T) {
	active := []int{1}
	s := newTestShadedTabs(ShadedTabsConfig{
		Active: func() []int { return active },
	})
	_ = drawShadedTabs(s)

	assert.Equal(t, []shader.Rect{
		{Offset: term.Coordinates{X: 11}, Width: 4, Height: 1},
	}, s.activeRects())

	active = []int{0, 1, 7}
	assert.Equal(t, []shader.Rect{
		{Offset: term.Coordinates{X: 2}, Width: 5, Height: 1},
		{Offset: term.Coordinates{X: 11}, Width: 4, Height: 1},
	}, s.activeRects(), "indices outside the layout are skipped")

	s.Remove(0)
	_ = drawShadedTabs(s)
	active = []int{0}
	assert.Equal(t, []shader.Rect{
		{Offset: term.Coordinates{X: 2}, Width: 4, Height: 1},
	}, s.activeRects(), "geometry follows the layout")
}

func TestShadedTabsActiveRegions(t *testing.T) {
	// alpha sits at [0, 7) and beta at [9, 15), past two cells between,
	// in a bar that keeps no room at its ends.
	alpha, beta := image.Rect(0, 0, 7, 1), image.Rect(9, 0, 15, 1)
	// at moves a tab as the room the bar keeps at its ends does.
	at := func(r image.Rectangle, x int) image.Rectangle { return r.Add(image.Pt(x, 0)) }
	tests := []struct {
		name   string
		active []int
		outset int
		want   []gshader.Region
	}{
		{name: "the tab alone", active: []int{1}, want: []gshader.Region{{Rect: beta, Tab: beta}}},
		{
			name: "and the cells around it, which the bar keeps room for", active: []int{0, 1}, outset: 1,
			want: []gshader.Region{
				{Rect: image.Rect(0, 0, 9, 1), Tab: at(alpha, 1)},
				{Rect: image.Rect(9, 0, 17, 1), Tab: at(beta, 1)},
			},
		},
		{
			name: "up to half way to the next active tab", active: []int{1, 0}, outset: 2,
			want: []gshader.Region{
				{Rect: image.Rect(0, 0, 10, 1), Tab: at(alpha, 2)},
				{Rect: image.Rect(10, 0, 19, 1), Tab: at(beta, 2)},
			},
		},
		{
			// beta shrinks to fit the room kept at both ends.
			name: "at the right end of the bar", active: []int{1}, outset: 3,
			want: []gshader.Region{{Rect: image.Rect(9, 0, 20, 1), Tab: image.Rect(12, 0, 17, 1)}},
		},
		{name: "indices outside the layout are skipped", active: []int{7, 1}, want: []gshader.Region{{Rect: beta, Tab: beta}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestShadedTabs(ShadedTabsConfig{
				TabEffect: TabEffect{Kage: gshader.FromProgram(tabKage, nil), Outset: tt.outset},
				Active:    func() []int { return tt.active },
			})
			_ = drawShadedTabs(s)
			assert.Equal(t, tt.want, s.activeRegions())
		})
	}
}

func TestShadedTabsActiveRectsSkipProgress(t *testing.T) {
	active := []int{0, 1}
	s := newTestShadedTabs(ShadedTabsConfig{
		Active: func() []int { return active },
	})
	s.SetTabProgress(0, 40, term.Attributes{Fg: term.ColorGreen})
	s.SetTabProgress(1, 100, term.Attributes{Fg: term.ColorGreen})
	_ = drawShadedTabs(s)

	assert.Equal(t, []shader.Rect{
		{Offset: term.Coordinates{X: 4}, Width: 3, Height: 1},
	}, s.activeRects(), "the effect runs over the unfinished part only")

	s.ResetTabProgress(0)
	s.ResetTabProgress(1)
	_ = drawShadedTabs(s)
	assert.Equal(t, []shader.Rect{
		{Offset: term.Coordinates{X: 2}, Width: 5, Height: 1},
		{Offset: term.Coordinates{X: 11}, Width: 4, Height: 1},
	}, s.activeRects())
}

func TestShadedTabsPointerLeaves(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	for _, size := range [][2]int{{60, 15}, {60, 1}, {1, 1}} {
		var clicks, iconClicks int
		s := NewShadedTabs(newPointerTabs(&clicks, &iconClicks), ShadedTabsConfig{
			TabEffect:   TabEffect{Shader: "pulse"},
			Interrupter: term.NopInterrupter(),
			Active:      func() []int { return []int{1, 3, 11} },
		})
		handlertest.RunPointerLeaves(t, s, size[0], size[1])
		require.True(t, s.SetRunning(true))
		handlertest.RunPointerLeaves(t, s, size[0], size[1])
		require.True(t, s.SetRunning(false))
	}
}
