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

package config_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/component"
	"unstable.build/rune/internal/component/imageuri"
	tconfig "unstable.build/rune/internal/config"
)

func TestGetFrameCharset(t *testing.T) {
	def := component.FrameCharSetDefault()
	def.Graphics = component.FrameCharSetGraphics{
		TopLeft:  "file:///def/tl.png",
		TopRight: "file:///def/tr.png",
	}
	allGraphics := component.FrameCharSetGraphics{
		TopLeft:          "file:///img/tl.png",
		TopRight:         "file:///img/tr.png",
		BottomLeft:       "file:///img/bl.png",
		BottomRight:      "file:///img/br.png",
		HorizontalTop:    "https://example.com/top.png",
		HorizontalBottom: "https://example.com/bottom.png",
		VerticalLeft:     "http://example.com/left.png",
		VerticalRight:    "http://example.com/right.png",
	}
	withRunes := func(cs component.FrameCharSet) component.FrameCharSet {
		cs.TopLeft, cs.HorizontalTop = '╭', '═'
		return cs
	}
	withGraphics := func(g component.FrameCharSetGraphics) component.FrameCharSet {
		cs := def
		cs.Graphics = g
		return cs
	}

	tests := []struct {
		name    string
		cfg     map[string]any
		want    component.FrameCharSet
		wantErr []string
	}{
		{
			name: "runes only keep the default graphics",
			cfg:  map[string]any{"topleft": "╭", "horizontaltop": "═"},
			want: withRunes(def),
		},
		{
			name: "every graphics slot",
			cfg: map[string]any{"graphics": map[string]any{
				"topleft":          "file:///img/tl.png",
				"topright":         "file:///img/tr.png",
				"bottomleft":       "file:///img/bl.png",
				"bottomright":      "file:///img/br.png",
				"horizontaltop":    "https://example.com/top.png",
				"horizontalbottom": "https://example.com/bottom.png",
				"verticalleft":     "http://example.com/left.png",
				"verticalright":    "http://example.com/right.png",
			}},
			want: withGraphics(allGraphics),
		},
		{
			name: "some slots keep the rest from the default",
			cfg: map[string]any{
				"topleft": "╭", "horizontaltop": "═",
				"graphics": map[string]any{
					"topleft":       "file:///img/tl.png",
					"verticalright": "file:///img/right.png",
				},
			},
			want: func() component.FrameCharSet {
				cs := withRunes(def)
				cs.Graphics.TopLeft = "file:///img/tl.png"
				cs.Graphics.VerticalRight = "file:///img/right.png"
				return cs
			}(),
		},
		{
			name: "an empty string clears a slot",
			cfg:  map[string]any{"graphics": map[string]any{"topright": ""}},
			want: withGraphics(component.FrameCharSetGraphics{TopLeft: "file:///def/tl.png"}),
		},
		{
			name: "an unsupported scheme fails",
			cfg: map[string]any{
				"topleft": "╭",
				"graphics": map[string]any{
					"topleft":     "ftp://example.com/tl.png",
					"topright":    "file:///img/tr.png",
					"bottomright": "/no/scheme.png",
				},
			},
			want: def,
			wantErr: []string{
				`graphics.topleft: imageuri: unsupported scheme "ftp"`,
				`graphics.bottomright: imageuri: unsupported scheme ""`,
			},
		},
		{
			name:    "a slot that is not a string fails",
			cfg:     map[string]any{"graphics": map[string]any{"verticalleft": 1}},
			want:    def,
			wantErr: []string{"graphics.verticalleft: " + config.ErrInvalidType.Error()},
		},
		{
			name:    "graphics that is not a map fails",
			cfg:     map[string]any{"graphics": "file:///img/tl.png"},
			want:    def,
			wantErr: []string{"graphics: " + config.ErrInvalidType.Error()},
		},
		{
			name: "overlay mode",
			cfg:  map[string]any{"graphics": map[string]any{"mode": "overlay"}},
			want: func() component.FrameCharSet {
				cs := def
				cs.Graphics.Overlay = true
				return cs
			}(),
		},
		{
			name: "replace mode",
			cfg:  map[string]any{"graphics": map[string]any{"mode": "replace"}},
			want: def,
		},
		{
			name: "an unknown mode fails with the slots",
			cfg: map[string]any{"graphics": map[string]any{
				"mode":    "underlay",
				"topleft": "ftp://example.com/tl.png",
			}},
			want: def,
			wantErr: []string{
				`graphics.mode: expected "replace" or "overlay", got "underlay"`,
				`graphics.topleft: imageuri: unsupported scheme "ftp"`,
			},
		},
		{
			name:    "a mode that is not a string fails",
			cfg:     map[string]any{"graphics": map[string]any{"mode": true}},
			want:    def,
			wantErr: []string{"graphics.mode: " + config.ErrInvalidType.Error()},
		},
		{
			name: "corner size",
			cfg: map[string]any{"graphics": map[string]any{
				"corner_width": 3, "corner_height": int64(2),
			}},
			want: func() component.FrameCharSet {
				cs := def
				cs.Graphics.CornerWidth, cs.Graphics.CornerHeight = 3, 2
				return cs
			}(),
		},
		{
			name: "an invalid corner size fails with the slots",
			cfg: map[string]any{"graphics": map[string]any{
				"topleft":       "ftp://example.com/tl.png",
				"corner_width":  -1,
				"corner_height": "2",
			}},
			want: def,
			wantErr: []string{
				`graphics.topleft: imageuri: unsupported scheme "ftp"`,
				"graphics.corner_width: expected 0 or more cells, got -1",
				"graphics.corner_height: " + config.ErrInvalidType.Error(),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := config.MapConfig(map[string]any{"frame_charset": tt.cfg})
			got, err := tconfig.GetFrameCharset(c, "frame_charset", def)
			if len(tt.wantErr) == 0 {
				require.NoError(t, err)
			}
			for _, want := range tt.wantErr {
				assert.ErrorContains(t, err, want)
			}
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("a missing mode keeps the default's", func(t *testing.T) {
		overlay := def
		overlay.Graphics.Overlay = true
		c := config.MapConfig(map[string]any{"frame_charset": map[string]any{
			"graphics": map[string]any{"topleft": "file:///img/tl.png"},
		}})
		got, err := tconfig.GetFrameCharset(c, "frame_charset", overlay)
		require.NoError(t, err)
		assert.True(t, got.Graphics.Overlay)
		assert.Equal(t, "file:///img/tl.png", got.Graphics.TopLeft)
	})

	t.Run("a missing corner size keeps the default's", func(t *testing.T) {
		wide := def
		wide.Graphics.CornerWidth, wide.Graphics.CornerHeight = 3, 2
		c := config.MapConfig(map[string]any{"frame_charset": map[string]any{
			"graphics": map[string]any{"corner_height": 0},
		}})
		got, err := tconfig.GetFrameCharset(c, "frame_charset", wide)
		require.NoError(t, err)
		assert.Equal(t, 3, got.Graphics.CornerWidth)
		assert.Equal(t, 0, got.Graphics.CornerHeight)
	})

	t.Run("a missing key returns ErrNotFound", func(t *testing.T) {
		got, err := tconfig.GetFrameCharset(config.MapConfig(map[string]any{}), "frame_charset", def)
		assert.ErrorIs(t, err, config.ErrNotFound)
		assert.Equal(t, def, got)
	})
}

func TestGetGraphics(t *testing.T) {
	type slots struct {
		Overlay  bool
		Up, Down string
	}
	def := slots{Up: "file:///def/up.png", Down: "file:///def/down.png"}

	shaders := slots{Up: "file:///def/up.kage#Glow=0", Down: "file:///def/down.kage"}

	tests := []struct {
		name string
		cfg  map[string]any
		// def overrides what the slots hold before.
		def     *slots
		noMode  bool
		want    slots
		wantErr []string
	}{
		{
			name: "a shader fills the slots the table leaves out, with their states",
			cfg: map[string]any{"art": map[string]any{
				"shader": "file:///t/s.kage",
				"up":     "file:///img/up.png",
			}},
			want: slots{Up: "file:///img/up.png", Down: "file:///t/s.kage#Hovered=1"},
		},
		{
			name: "uniforms reach every shader of the table, those kept included",
			cfg: map[string]any{"art": map[string]any{
				"uniforms": map[string]any{"Glow": 1, "Tint": "#09090a", "Offset": []any{1, 2.5}},
			}},
			def: &shaders,
			want: slots{
				Up:   "file:///def/up.kage#Glow=1&Offset=1%2C2.5&Tint=%2309090a",
				Down: "file:///def/down.kage#Glow=1&Hovered=1&Offset=1%2C2.5&Tint=%2309090a",
			},
		},
		{
			name: "a state its fragment sets keeps its value",
			cfg:  map[string]any{"art": map[string]any{"down": "file:///t/d.kage#Hovered=0"}},
			want: slots{Up: def.Up, Down: "file:///t/d.kage#Hovered=0"},
		},
		{
			name: "uniforms and states leave pictures alone",
			cfg:  map[string]any{"art": map[string]any{"uniforms": map[string]any{"Glow": 1}}},
			want: def,
		},
		{
			name: "an empty shader fills no slot",
			cfg:  map[string]any{"art": map[string]any{"shader": ""}},
			want: def,
		},
		{
			name:    "a shader that is a picture fails",
			cfg:     map[string]any{"art": map[string]any{"shader": "file:///t/s.png"}},
			want:    def,
			wantErr: []string{"art.shader: expected the URI of a .kage shader"},
		},
		{
			name: "invalid uniforms fail",
			cfg: map[string]any{"art": map[string]any{
				"shader": "file:///t/s.kage",
				"uniforms": map[string]any{
					"glow": 1, "Frame": 1, "Tint": "reddish", "Offset": []any{1, "a"}, "Flag": true,
				},
			}},
			want: def,
			wantErr: []string{
				"art.uniforms.glow: expected the name of a uniform",
				"art.uniforms.Frame: is set by Rune",
				`art.uniforms.Tint: unknown colour "reddish"`,
				"art.uniforms.Offset: expected a list of numbers, got a string",
				"art.uniforms.Flag: expected a number, a list of numbers or a colour, got a bool",
			},
		},
		{
			name:    "uniforms that are not a table fail",
			cfg:     map[string]any{"art": map[string]any{"uniforms": 1}},
			want:    def,
			wantErr: []string{"art.uniforms: "},
		},
		{
			name: "a missing table keeps every slot",
			cfg:  map[string]any{},
			want: def,
		},
		{
			name: "the slots it names change",
			cfg: map[string]any{"art": map[string]any{
				"mode": "overlay",
				"up":   "https://example.com/up.png",
			}},
			want: slots{Overlay: true, Up: "https://example.com/up.png", Down: def.Down},
		},
		{
			name: "an empty string clears a slot",
			cfg:  map[string]any{"art": map[string]any{"down": ""}},
			want: slots{Up: def.Up},
		},
		{
			name: "keys that are not slots are ignored",
			cfg:  map[string]any{"art": map[string]any{"outset": map[string]any{"left": 1}}},
			want: def,
		},
		{
			name: "an invalid entry changes nothing",
			cfg: map[string]any{"art": map[string]any{
				"mode": "blend",
				"up":   "file:///img/up.png",
				"down": "ftp://example.com/down.png",
			}},
			want: def,
			wantErr: []string{
				`art.mode: expected "replace" or "overlay", got "blend"`,
				`art.down: imageuri: unsupported scheme "ftp"`,
			},
		},
		{
			name:    "a table that is not a map fails",
			cfg:     map[string]any{"art": true},
			want:    def,
			wantErr: []string{"art: " + config.ErrInvalidType.Error()},
		},
		{
			name: "graphics without a mode ignore it",
			cfg: map[string]any{"art": map[string]any{
				"mode": "blend",
				"up":   "file:///img/up.png",
			}},
			noMode: true,
			want:   slots{Up: "file:///img/up.png", Down: def.Down},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := def
			if tt.def != nil {
				got = *tt.def
			}
			overlay := &got.Overlay
			if tt.noMode {
				overlay = nil
			}
			err := tconfig.GetGraphics(config.MapConfig(tt.cfg), "art", overlay,
				tconfig.GraphicsSlot{Key: "up", URI: &got.Up},
				tconfig.GraphicsSlot{Key: "down", URI: &got.Down, State: imageuri.StateHovered},
			)
			if len(tt.wantErr) == 0 {
				require.NoError(t, err)
			}
			for _, want := range tt.wantErr {
				assert.ErrorContains(t, err, want)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestGetGraphicsWithAShaderSlot(t *testing.T) {
	tests := []struct {
		name      string
		art       map[string]any
		wantWhole string
		wantUp    string
	}{
		{
			name:      "the slot takes the shader alone",
			art:       map[string]any{"shader": "file:///t/s.kage", "uniforms": map[string]any{"Glow": 0.5}},
			wantWhole: "file:///t/s.kage#Glow=0.5&Pressed=1", wantUp: "file:///def/up.png",
		},
		{
			name:      "without a shader it keeps its value",
			art:       map[string]any{"up": "file:///t/up.kage"},
			wantWhole: "file:///def/whole.kage#Pressed=1", wantUp: "file:///t/up.kage#Pressed=1",
		},
		{
			name:   "an empty shader clears it",
			art:    map[string]any{"shader": ""},
			wantUp: "file:///def/up.png",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			whole, up := "file:///def/whole.kage", "file:///def/up.png"
			err := tconfig.GetGraphics(config.MapConfig(map[string]any{"art": tt.art}), "art", nil,
				tconfig.GraphicsSlot{Key: tconfig.ShaderKey, URI: &whole, State: imageuri.StatePressed},
				tconfig.GraphicsSlot{Key: "up", URI: &up, State: imageuri.StatePressed},
			)
			require.NoError(t, err)
			assert.Equal(t, tt.wantWhole, whole)
			assert.Equal(t, tt.wantUp, up)
		})
	}
}

func TestGetUniforms(t *testing.T) {
	tests := []struct {
		name     string
		uniforms any
		errKey   string
		want     map[string]string
		wantErrs []string
	}{
		{name: "without a table"},
		{
			name: "numbers, lists of numbers and colours",
			uniforms: map[string]any{
				"Glow": 0.1, "Count": 3, "Lift": -2.5, "Tint": "red", "Back": "default", "Pair": []any{0, 1e3},
			},
			errKey: "x",
			want: map[string]string{
				"Glow": "0.1", "Count": "3", "Lift": "-2.5", "Tint": "red", "Back": "default", "Pair": "0,1000",
			},
		},
		{
			name:     "a table that is not one",
			uniforms: "Glow=1",
			errKey:   "x",
			wantErrs: []string{"x.uniforms: " + config.ErrInvalidType.Error()},
		},
		{
			name: "every bad uniform",
			uniforms: map[string]any{
				"Frame": 1, "glow": 1, "Tint": "reddish", "Pair": []any{1, "two"}, "Map": map[string]any{},
			},
			errKey: "x",
			wantErrs: []string{
				"x.uniforms.Frame: is set by Rune",
				"x.uniforms.glow: expected the name of a uniform",
				`x.uniforms.Tint: unknown colour "reddish"`,
				"x.uniforms.Pair: expected a list of numbers, got a string",
				"x.uniforms.Map: expected a number, a list of numbers or a colour",
			},
		},
		{
			name:     "errors without a key",
			uniforms: map[string]any{"Frame": 1},
			wantErrs: []string{"uniforms.Frame: is set by Rune"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := map[string]any{}
			if tt.uniforms != nil {
				m["uniforms"] = tt.uniforms
			}
			got, err := tconfig.GetUniforms(config.MapConfig(m), tt.errKey)
			for _, want := range tt.wantErrs {
				assert.ErrorContains(t, err, want)
			}
			if tt.wantErrs == nil {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFocusOverlay(t *testing.T) {
	section := func(shaders bool) map[string]any {
		graphics := map[string]any{"topleft": "file:///tl.png", "topright": "file:///tr.png"}
		if shaders {
			graphics = map[string]any{
				"shader": "file:///frame.kage", "topleft": "file:///tl.kage#Glow=1", "topright": "file:///tr.png",
			}
		}
		return map[string]any{
			"layout":          "a b",
			"background_attr": map[string]any{"fg": "red", "bg": "blue"},
			"graphics":        graphics,
			"images":          []any{"one", "two"},
		}
	}
	tests := []struct {
		name    string
		shaders bool
		focus   any
		want    map[string]any
		wantErr error
	}{
		{name: "without a focus table", wantErr: config.ErrNotFound},
		{name: "with a focus value that isn't a table", focus: "x", wantErr: config.ErrInvalidType},
		{
			name: "with a focus value that isn't a table, over shaders", shaders: true, focus: "x",
			wantErr: config.ErrInvalidType,
		},
		{
			name:  "inheriting what the table leaves out",
			focus: map[string]any{},
			want: map[string]any{
				"layout":          "a b",
				"background_attr": map[string]any{"fg": "red", "bg": "blue"},
				"graphics":        map[string]any{"topleft": "file:///tl.png", "topright": "file:///tr.png"},
				"images":          []any{"one", "two"},
			},
		},
		{
			name: "merging tables key by key and replacing other values",
			focus: map[string]any{
				"layout":          "c",
				"background_attr": map[string]any{"bg": "navy"},
				"graphics":        map[string]any{"topleft": ""},
				"images":          []any{"three"},
				"sidebar_attr":    map[string]any{"bg": "white"},
			},
			want: map[string]any{
				"layout":          "c",
				"background_attr": map[string]any{"fg": "red", "bg": "navy"},
				"graphics":        map[string]any{"topleft": "", "topright": "file:///tr.png"},
				"images":          []any{"three"},
				"sidebar_attr":    map[string]any{"bg": "white"},
			},
		},
		{
			name:    "without a focus table, telling the section's shaders",
			shaders: true,
			want: map[string]any{
				"layout":          "a b",
				"background_attr": map[string]any{"fg": "red", "bg": "blue"},
				"graphics": map[string]any{
					"shader":   "file:///frame.kage#Focused=1",
					"topleft":  "file:///tl.kage#Focused=1&Glow=1",
					"topright": "file:///tr.png",
				},
				"images": []any{"one", "two"},
			},
		},
		{
			name:    "telling the shaders the table names and those it inherits",
			shaders: true,
			focus: map[string]any{"graphics": map[string]any{
				"topright": "file:///tr.kage", "bottomleft": "file:///bl.kage#Focused=0",
			}},
			want: map[string]any{
				"layout":          "a b",
				"background_attr": map[string]any{"fg": "red", "bg": "blue"},
				"graphics": map[string]any{
					"shader":     "file:///frame.kage#Focused=1",
					"topleft":    "file:///tl.kage#Focused=1&Glow=1",
					"topright":   "file:///tr.kage#Focused=1",
					"bottomleft": "file:///bl.kage#Focused=0",
				},
				"images": []any{"one", "two"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := section(tt.shaders)
			if tt.focus != nil {
				m["focus"] = tt.focus
			}
			got, err := tconfig.FocusOverlay(config.MapConfig(m), "focus")
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			gotMap := make(map[string]any)
			got.Iterate(func(k string, v any) { gotMap[k] = v })
			assert.Equal(t, tt.want, gotMap)
			want := section(tt.shaders)
			if tt.focus != nil {
				want["focus"] = tt.focus
			}
			assert.Equal(t, want, m, "the section must be left unchanged")
		})
	}
}

func TestWithState(t *testing.T) {
	tests := []struct {
		name      string
		cfg       map[string]any
		want      map[string]any
		wantNamed bool
	}{
		{name: "empty", cfg: map[string]any{}, want: map[string]any{}},
		{
			name: "no shaders",
			cfg:  map[string]any{"a": "file:///a.png", "b": 1, "c": []any{"x.kage"}},
			want: map[string]any{"a": "file:///a.png", "b": 1, "c": []any{"x.kage"}},
		},
		{
			name: "shaders at any depth, and only valid image URIs",
			cfg: map[string]any{
				"a": "file:///a.kage",
				"b": map[string]any{"c": []any{"https://example.com/c.kage#Glow=1", map[string]any{
					"d": "file:///d.kage",
				}}},
				"e": "/etc/e.kage",
				"f": "ftp://example.com/f.kage",
			},
			want: map[string]any{
				"a": "file:///a.kage#Hovered=1",
				"b": map[string]any{"c": []any{"https://example.com/c.kage#Glow=1&Hovered=1", map[string]any{
					"d": "file:///d.kage#Hovered=1",
				}}},
				"e": "/etc/e.kage",
				"f": "ftp://example.com/f.kage",
			},
			wantNamed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := fmt.Sprint(tt.cfg)
			got, named := tconfig.WithState(config.MapConfig(tt.cfg), imageuri.StateHovered)
			assert.Equal(t, tt.wantNamed, named)
			gotMap := make(map[string]any)
			got.Iterate(func(k string, v any) { gotMap[k] = v })
			assert.Equal(t, tt.want, gotMap)
			assert.Equal(t, before, fmt.Sprint(tt.cfg), "the config must be left unchanged")
		})
	}
}
