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
	"fmt"
	"image"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/component/shader/glslshader"
	"unstable.build/rune/internal/component/shader/shaderloop"
	"unstable.build/rune/internal/ide/idepkg/pkgtrust"
)

func newAnimConfig(t *testing.T, src string) ideConfig {
	t.Helper()
	cfg, err := decodeStarlark(src, nil, nil)
	require.NoError(t, err)
	return ideConfig{
		cfg:    cfg,
		errors: make(map[string]error),
	}
}

func TestAnimationsDefaultsEnabled(t *testing.T) {
	c := newAnimConfig(t, `config = {}`)
	assert.True(t, c.animationsLoadingWorkspace())
	assert.True(t, c.animationsOpenWorkspace())
	assert.True(t, c.animationsIntro())
	assert.Empty(t, c.errors)
}

func TestAnimationsEmptySection(t *testing.T) {
	c := newAnimConfig(t, `config = {"animations": {}}`)
	assert.True(t, c.animationsLoadingWorkspace())
	assert.True(t, c.animationsOpenWorkspace())
	assert.Empty(t, c.errors)
}

func TestAnimationsExplicitFalseDisables(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "loading_workspace": False,
        "open_workspace":    False,
        "intro":             False,
    },
}
`)
	assert.False(t, c.animationsLoadingWorkspace())
	assert.False(t, c.animationsOpenWorkspace())
	assert.False(t, c.animationsIntro())
	assert.Empty(t, c.errors)
}

func TestAnimationsExplicitTrue(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "loading_workspace": True,
        "open_workspace":    True,
    },
}
`)
	assert.True(t, c.animationsLoadingWorkspace())
	assert.True(t, c.animationsOpenWorkspace())
	assert.Empty(t, c.errors)
}

func TestAnimationsLoadingIndependentOfOpen(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "loading_workspace": False,
    },
}
`)
	assert.False(t, c.animationsLoadingWorkspace())
	assert.True(t, c.animationsOpenWorkspace())
}

func TestAnimationsCommandPromptDefaultsEnabled(t *testing.T) {
	c := newAnimConfig(t, `config = {"animations": {}}`)
	assert.True(t, c.animationsCommandPrompt())
	assert.Empty(t, c.errors)
}

func TestAnimationsCommandPromptExplicitFalseDisables(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": False,
    },
}
`)
	assert.False(t, c.animationsCommandPrompt())
	assert.True(t, c.animationsLoadingWorkspace())
	assert.True(t, c.animationsOpenWorkspace())
	assert.Empty(t, c.errors)
}

func TestAnimationsCommandPromptWrongType(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": "yes",
    },
}
`)
	assert.True(t, c.animationsCommandPrompt(),
		"wrong type must fall back to enabled")
	require.Contains(t, c.errors, "animations.command_prompt")
}

func TestAnimationsCommandPromptDictColorNamed(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "color": "red",
        },
    },
}
`)
	col, ok := c.animationsCommandPromptColor()
	assert.True(t, ok)
	assert.Equal(t, term.ColorRed, col)
	assert.Empty(t, c.errors)
}

func TestAnimationsCommandPromptDictColorHexString(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "color": "#ff8800",
        },
    },
}
`)
	col, ok := c.animationsCommandPromptColor()
	assert.True(t, ok)
	assert.Equal(t, term.GetColor("#ff8800"), col)
	assert.Empty(t, c.errors)
}

func TestAnimationsCommandPromptDictColorHexInt(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "color": 0xff8800,
        },
    },
}
`)
	col, ok := c.animationsCommandPromptColor()
	assert.True(t, ok)
	assert.Equal(t, term.NewHexColor(0xff8800), col)
	assert.Empty(t, c.errors)
}

func TestAnimationsCommandPromptDictColorWrongType(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "color": True,
        },
    },
}
`)
	_, ok := c.animationsCommandPromptColor()
	assert.False(t, ok)
	require.Contains(t, c.errors, "animations.command_prompt.color")
}

func TestAnimationsCommandPromptDictAngularWidthFloat(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "angular_width": 0.2,
        },
    },
}
`)
	w, ok := c.animationsCommandPromptAngularWidth()
	assert.True(t, ok)
	assert.InDelta(t, 0.2, w, 1e-9)
	assert.Empty(t, c.errors)
}

func TestAnimationsCommandPromptDictAngularWidthOutOfRange(t *testing.T) {
	for _, src := range []string{
		`config = {"animations": {"command_prompt": {"angular_width": 0}}}`,
		`config = {"animations": {"command_prompt": {"angular_width": 1.5}}}`,
	} {
		c := newAnimConfig(t, src)
		_, ok := c.animationsCommandPromptAngularWidth()
		assert.False(t, ok, src)
		require.Contains(t, c.errors,
			"animations.command_prompt.angular_width", src)
	}
}

func TestAnimationsCommandPromptDictAngularWidthWrongType(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "angular_width": "wide",
        },
    },
}
`)
	_, ok := c.animationsCommandPromptAngularWidth()
	assert.False(t, ok)
	require.Contains(t, c.errors, "animations.command_prompt.angular_width")
}

func TestAnimationsCommandPromptDictCyclesInt(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "cycles": 3,
        },
    },
}
`)
	n, ok := c.animationsCommandPromptCycles()
	assert.True(t, ok)
	assert.Equal(t, 3, n)
	assert.Empty(t, c.errors)
}

func TestAnimationsCommandPromptDictCyclesBelowOne(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "cycles": 0,
        },
    },
}
`)
	_, ok := c.animationsCommandPromptCycles()
	assert.False(t, ok)
	require.Contains(t, c.errors, "animations.command_prompt.cycles")
}

func TestAnimationsCommandPromptDictCyclesWrongType(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "cycles": "many",
        },
    },
}
`)
	_, ok := c.animationsCommandPromptCycles()
	assert.False(t, ok)
	require.Contains(t, c.errors, "animations.command_prompt.cycles")
}

func TestAnimationsCommandPromptDictEnabledStillRespected(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "enabled": False,
            "color":   "red",
        },
    },
}
`)
	assert.False(t, c.animationsCommandPrompt())
	col, ok := c.animationsCommandPromptColor()
	assert.True(t, ok)
	assert.Equal(t, term.ColorRed, col)
	assert.Empty(t, c.errors)
}

func TestAnimationsCommandPromptBoolFormUnchanged(t *testing.T) {
	for _, src := range []string{
		`config = {"animations": {"command_prompt": True}}`,
		`config = {"animations": {"command_prompt": False}}`,
		`config = {"animations": {}}`,
	} {
		c := newAnimConfig(t, src)
		_, ok := c.animationsCommandPromptColor()
		assert.False(t, ok, src)
		_, ok = c.animationsCommandPromptAngularWidth()
		assert.False(t, ok, src)
		_, ok = c.animationsCommandPromptCycles()
		assert.False(t, ok, src)
		assert.Empty(t, c.errors, src)
	}
}

func TestAnimationsCommandPromptShaderCfgComposesDefaults(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "command_prompt": {
            "enabled":       True,
            "color":         "red",
            "angular_width": 0.2,
            "cycles":        2,
        },
    },
}
`)
	got := c.commandPromptShaderCfg()
	assert.True(t, got.enabled)
	assert.True(t, got.colorSet)
	assert.Equal(t, term.ColorRed, got.color)
	assert.InDelta(t, 0.2, got.angularWidth, 1e-9)
	assert.Equal(t, 2, got.cycles)
	assert.Empty(t, c.errors)
}

func TestAnimationsWrongType(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "loading_workspace": "yes",
    },
}
`)
	assert.True(t, c.animationsLoadingWorkspace(),
		"wrong type must fall back to enabled")
	require.Contains(t, c.errors, "animations.loading_workspace")
}

func TestAnimationsSectionWrongType(t *testing.T) {
	c := newAnimConfig(t, `config = {"animations": "off"}`)
	assert.True(t, c.animationsLoadingWorkspace())
	assert.True(t, c.animationsOpenWorkspace())
	require.Contains(t, c.errors, "animations")
}

func TestAnimationsOpenWorkspaceDictEnabledFalse(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "open_workspace": {
            "enabled": False,
        },
    },
}
`)
	assert.False(t, c.animationsOpenWorkspace())
	assert.Empty(t, c.errors)
}

func TestAnimationsOpenWorkspaceDictEnabledMissingDefaultsTrue(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "open_workspace": {
            "shader": "burn",
        },
    },
}
`)
	assert.True(t, c.animationsOpenWorkspace())
	assert.Empty(t, c.errors)
}

func TestAnimationsOpenWorkspaceShaderAndDuration(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "open_workspace": {
            "shader":   "burn",
            "duration": "1500ms",
        },
    },
}
`)
	spec, ok := c.animationsOpenWorkspaceShader()
	assert.True(t, ok)
	assert.Equal(t, animationShaderSpec{name: "burn"}, spec)

	dur, ok := c.animationsDuration("open_workspace")
	assert.True(t, ok)
	assert.Equal(t, 1500*time.Millisecond, dur)
	assert.Empty(t, c.errors)
}

func TestAnimationsOpenWorkspaceShaderTakesTheReveals(t *testing.T) {
	for _, name := range []string{
		"burn", "beams", "binaryPath", "decrypt", "expand", "matrix", "middleOut",
		"pour", "print", "rain", "slide",
	} {
		t.Run(name, func(t *testing.T) {
			c := newAnimConfig(t, fmt.Sprintf(`
config = {
    "animations": {
        "open_workspace": {"shader": %q},
    },
}
`, name))
			got, ok := c.animationsOpenWorkspaceShader()
			assert.True(t, ok)
			assert.Equal(t, animationShaderSpec{name: name}, got)
			assert.Empty(t, c.errors)
		})
	}
}

func TestAnimationsOpenWorkspaceShaderUnknown(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "open_workspace": {
            "shader": "definitelyNotAShader",
        },
    },
}
`)
	_, ok := c.animationsOpenWorkspaceShader()
	assert.False(t, ok)
	require.Contains(t, c.errors, "animations.open_workspace.shader")
}

func TestAnimationsOpenWorkspaceShaderWrongType(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "open_workspace": {
            "shader": 42,
        },
    },
}
`)
	_, ok := c.animationsOpenWorkspaceShader()
	assert.False(t, ok)
	require.Contains(t, c.errors, "animations.open_workspace.shader")
}

func TestAnimationsOpenWorkspaceDurationInvalid(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "open_workspace": {
            "duration": "not-a-duration",
        },
    },
}
`)
	_, ok := c.animationsDuration("open_workspace")
	assert.False(t, ok)
	require.Contains(t, c.errors, "animations.open_workspace.duration")
}

func TestAnimationsOpenWorkspaceDurationWrongType(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "open_workspace": {
            "duration": 1500,
        },
    },
}
`)
	_, ok := c.animationsDuration("open_workspace")
	assert.False(t, ok)
	require.Contains(t, c.errors, "animations.open_workspace.duration")
}

func TestAnimationsOpenWorkspaceDictEnabledWrongType(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "open_workspace": {
            "enabled": "yes",
        },
    },
}
`)
	assert.True(t, c.animationsOpenWorkspace())
	require.Contains(t, c.errors, "animations.open_workspace.enabled")
}

func TestAnimationsActiveTab(t *testing.T) {
	for _, tc := range []struct {
		name   string
		src    string
		shader string
		fps    int
		loop   time.Duration
		params shaderloop.Params
		errors []string
	}{{
		name:   "absent",
		src:    `config = {"animations": {}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
	}, {
		name: "configured",
		src: `config = {"animations": {"KEY": {
    "enabled": True, "shader": "shine", "fps": 12, "loop": "2s",
    "shine": {"color": "green", "intensity": 0.8, "band_width": 0.4},
}}}`,
		shader: "shine",
		fps:    12,
		loop:   2 * time.Second,
		params: shaderloop.Params{Shine: shaderloop.ShineParams{
			Color: term.ColorGreen, Intensity: 0.8, BandWidth: 0.4,
		}},
	}, {
		name: "every shader keeps its own tuning",
		src: `config = {"animations": {"KEY": {
    "shader": "pulse",
    "pulse": {"color": "red", "intensity": 0.5},
    "shine": {"color": "green"},
}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		params: shaderloop.Params{
			Pulse: shaderloop.PulseParams{Color: term.ColorRed, Intensity: 0.5},
			Shine: shaderloop.ShineParams{Color: term.ColorGreen},
		},
	}, {
		name: "every shader's knobs",
		src: `config = {"animations": {"KEY": {
    "blaze":   {"animate_background": True, "color": "green", "swap_red_blue": True},
    "burn":    {
        "animate_background": True, "gradient": ["white", "green", 0x003300],
        "duration": 0.3, "seed": 7, "origin": 0,
    },
    "inferno": {"color": "#0000ff", "swap_red_blue": True},
    "shine":   {"direction": "left_to_right"},
}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		params: shaderloop.Params{
			Blaze: shaderloop.FireParams{
				AnimateBackground: true, Color: term.ColorGreen, SwapRedBlue: true,
			},
			Burn: shaderloop.BurnParams{
				AnimateBackground: true,
				Gradient: []term.Color{
					term.ColorWhite, term.ColorGreen, term.NewHexColor(0x003300),
				},
				Duration: 0.3, Seed: 7, FixedOrigin: true, Origin: 0,
			},
			Inferno: shaderloop.FireParams{
				Color: term.NewRGBColor(0, 0, 255), SwapRedBlue: true,
			},
			Shine: shaderloop.ShineParams{Direction: glslshader.DirectionLeftToRight},
		},
	}, {
		name:   "integer fractions",
		src:    `config = {"animations": {"KEY": {"shine": {"intensity": 1, "band_width": 1}}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		params: shaderloop.Params{Shine: shaderloop.ShineParams{Intensity: 1, BandWidth: 1}},
	}, {
		name: "tuning outside a shader's key is ignored",
		src: `config = {"animations": {"KEY": {
    "shader": "shine", "color": "green", "intensity": 0.8, "band_width": 0.4,
}}}`,
		shader: "shine",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
	}, {
		name:   "enabled missing defaults true",
		src:    `config = {"animations": {"KEY": {"fps": 12}}}`,
		shader: "pulse",
		fps:    12,
		loop:   shaderloop.DefaultLoop,
	}, {
		name:   "empty shader keeps the default",
		src:    `config = {"animations": {"KEY": {"shader": ""}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
	}, {
		name:   "dict disabled",
		src:    `config = {"animations": {"KEY": {"enabled": False, "shader": "shine"}}}`,
		shader: "",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
	}, {
		name:   "bool disabled",
		src:    `config = {"animations": {"KEY": False}}`,
		shader: "",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
	}, {
		name:   "unknown shader falls back and warns",
		src:    `config = {"animations": {"KEY": {"shader": "bogus"}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		errors: []string{"animations.KEY.shader"},
	}, {
		name: "invalid cadence falls back and warns",
		src: `config = {"animations": {"KEY": {
    "fps": 0, "loop": "soon",
}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		errors: []string{"animations.KEY.fps", "animations.KEY.loop"},
	}, {
		name: "fractions out of range fall back and warn",
		src: `config = {"animations": {"KEY": {
    "pulse": {"intensity": 0},
    "shine": {"intensity": 1.5, "band_width": -0.1},
}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		errors: []string{
			"animations.KEY.pulse.intensity",
			"animations.KEY.shine.intensity", "animations.KEY.shine.band_width",
		},
	}, {
		name: "invalid knobs fall back and warn",
		src: `config = {"animations": {"KEY": {
    "blaze":   {"animate_background": "yes", "color": ["red"], "swap_red_blue": 1},
    "burn":    {"gradient": [], "duration": 2, "seed": "lucky", "origin": 1.5},
    "inferno": {"color": True, "swap_red_blue": "yes"},
    "shine":   {"direction": "sideways"},
}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		params: shaderloop.Params{
			Shine: shaderloop.ShineParams{Direction: glslshader.DirectionBottomLeftToTopRight},
		},
		errors: []string{
			"animations.KEY.blaze.animate_background", "animations.KEY.blaze.color",
			"animations.KEY.blaze.swap_red_blue",
			"animations.KEY.burn.gradient", "animations.KEY.burn.duration",
			"animations.KEY.burn.seed", "animations.KEY.burn.origin",
			"animations.KEY.inferno.color", "animations.KEY.inferno.swap_red_blue",
			"animations.KEY.shine.direction",
		},
	}, {
		name: "invalid gradient colours fall back and warn",
		src: `config = {"animations": {"KEY": {
    "burn": {"gradient": ["green", ["red"]]},
}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		errors: []string{"animations.KEY.burn.gradient"},
	}, {
		name: "None keeps the default",
		src: `config = {"animations": {"KEY": {
    "burn":  {"origin": None, "seed": 7},
    "shine": {"color": None, "direction": None},
}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		params: shaderloop.Params{Burn: shaderloop.BurnParams{Seed: 7}},
	}, {
		name: "wrong types fall back and warn",
		src: `config = {"animations": {"KEY": {
    "enabled": "yes", "shader": 42, "fps": "fast", "loop": 1200,
    "pulse": "red",
    "shine": {"color": ["green"], "intensity": "bright", "band_width": "wide"},
}}}`,
		shader: "pulse",
		fps:    shaderloop.DefaultFPS,
		loop:   shaderloop.DefaultLoop,
		errors: []string{
			"animations.KEY.enabled", "animations.KEY.shader",
			"animations.KEY.fps", "animations.KEY.loop", "animations.KEY.pulse",
			"animations.KEY.shine.color", "animations.KEY.shine.intensity",
			"animations.KEY.shine.band_width",
		},
	}} {
		for _, key := range []string{animActiveContentTab, animActiveWorkspaceTab} {
			t.Run(key+"/"+tc.name, func(t *testing.T) {
				c := newAnimConfig(t, strings.ReplaceAll(tc.src, "KEY", key))
				assert.Equal(t, activeTabShader{name: tc.shader}, c.animationsActiveTabShader(key))
				assert.Equal(t, tc.fps, c.animationsActiveTabFPS(key))
				assert.Equal(t, tc.loop, c.animationsLoop(key))
				assert.Equal(t, tc.params, c.animationsActiveTabParams(key))
				want := make([]string, len(tc.errors))
				for i, e := range tc.errors {
					want[i] = strings.ReplaceAll(e, "KEY", key)
				}
				var got []string
				for k := range c.errors {
					got = append(got, k)
				}
				assert.ElementsMatch(t, want, got)
			})
		}
	}
}

func TestAnimationsActiveTabIndependent(t *testing.T) {
	c := newAnimConfig(t, `
config = {
    "animations": {
        "active_content_tab":   False,
        "active_workspace_tab": {"shader": "shine", "fps": 12, "loop": "2s"},
    },
}
`)
	assert.Zero(t, c.animationsActiveTabShader(animActiveContentTab))
	assert.Equal(t, activeTabShader{name: "shine"}, c.animationsActiveTabShader(animActiveWorkspaceTab))
	assert.Equal(t, shaderloop.DefaultFPS, c.animationsActiveTabFPS(animActiveContentTab))
	assert.Equal(t, 12, c.animationsActiveTabFPS(animActiveWorkspaceTab))
	assert.Equal(t, shaderloop.DefaultLoop, c.animationsLoop(animActiveContentTab))
	assert.Equal(t, 2*time.Second, c.animationsLoop(animActiveWorkspaceTab))
	assert.Empty(t, c.errors)
}

func TestAnimationsActiveTabOutset(t *testing.T) {
	for _, tc := range []struct {
		name   string
		src    string
		want   int
		errors []string
	}{
		{name: "unset", src: `config = {}`, want: 1},
		{name: "enabled", src: `config = {"animations": {"KEY": True}}`, want: 1},
		{name: "set", src: `config = {"animations": {"KEY": {"outset": 3}}}`, want: 3},
		{name: "none past the tab", src: `config = {"animations": {"KEY": {"outset": 0}}}`, want: 0},
		{
			name: "negative falls back and warns", src: `config = {"animations": {"KEY": {"outset": -1}}}`,
			want: 1, errors: []string{"animations.KEY.outset"},
		},
		{
			name: "wrong type falls back and warns", src: `config = {"animations": {"KEY": {"outset": "wide"}}}`,
			want: 1, errors: []string{"animations.KEY.outset"},
		},
	} {
		for _, key := range []string{animActiveContentTab, animActiveWorkspaceTab} {
			t.Run(key+"/"+tc.name, func(t *testing.T) {
				c := newAnimConfig(t, strings.ReplaceAll(tc.src, "KEY", key))
				assert.Equal(t, tc.want, c.animationsActiveTabOutset(key))
				want := make([]string, len(tc.errors))
				for i, e := range tc.errors {
					want[i] = strings.ReplaceAll(e, "KEY", key)
				}
				assert.ElementsMatch(t, want, slices.Collect(maps.Keys(c.errors)))
			})
		}
	}
}

func TestAnimationsLoadingDiffview(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		enabled bool
		frames  []string
		shader  string
		fps     int
		errors  []string
	}{
		{
			name: "on by default", src: `config = {}`,
			enabled: true, frames: defaultLoadingFrames, shader: "pulse", fps: shaderloop.DefaultFPS,
		},
		{
			name: "off", src: `config = {"animations": {"loading_diffview": False}}`,
			frames: defaultLoadingFrames, fps: shaderloop.DefaultFPS,
		},
		{
			name:    "a string of frames",
			src:     `config = {"animations": {"loading_diffview": {"frames": "|/-", "shader": "shine", "fps": 8}}}`,
			enabled: true, frames: []string{"|", "/", "-"}, shader: "shine", fps: 8,
		},
		{
			name:    "a list of frames",
			src:     `config = {"animations": {"loading_diffview": {"frames": ["o\n|", "O\n|"]}}}`,
			enabled: true, frames: []string{"o\n|", "O\n|"}, shader: "pulse", fps: shaderloop.DefaultFPS,
		},
		{
			name:    "no frames",
			src:     `config = {"animations": {"loading_diffview": {"frames": ""}}}`,
			enabled: true, frames: []string{}, shader: "pulse", fps: shaderloop.DefaultFPS,
		},
		{
			name:    "frames of the wrong type",
			src:     `config = {"animations": {"loading_diffview": {"frames": 3}}}`,
			enabled: true, frames: defaultLoadingFrames, shader: "pulse", fps: shaderloop.DefaultFPS,
			errors: []string{"animations.loading_diffview.frames"},
		},
		{
			name:    "a list with a frame of the wrong type",
			src:     `config = {"animations": {"loading_diffview": {"frames": ["o", 3]}}}`,
			enabled: true, frames: defaultLoadingFrames, shader: "pulse", fps: shaderloop.DefaultFPS,
			errors: []string{"animations.loading_diffview.frames"},
		},
		{
			name:    "an unknown shader",
			src:     `config = {"animations": {"loading_diffview": {"shader": "nope"}}}`,
			enabled: true, frames: defaultLoadingFrames, shader: "pulse", fps: shaderloop.DefaultFPS,
			errors: []string{"animations.loading_diffview.shader"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newAnimConfig(t, tt.src)
			got := c.loadingDiffview()
			assert.Equal(t, tt.enabled, got.enabled)
			assert.Equal(t, tt.frames, got.frames)
			assert.Equal(t, tt.shader, got.effect.Shader)
			assert.Equal(t, tt.fps, got.effect.FPS)
			assert.ElementsMatch(t, tt.errors, slices.Collect(maps.Keys(c.errors)))
		})
	}
	t.Run("a Kage shader", func(t *testing.T) {
		c := newAnimConfig(t, `config = {"animations": {"loading_diffview": {
			"shader": "testdata/animation_reveal.kage", "fallback": "blaze",
		}}}`)
		got := c.loadingDiffview()
		assert.NotNil(t, got.effect.Kage)
		assert.Equal(t, "blaze", got.effect.Shader, "where it cannot run")
		assert.Empty(t, c.errors)
	})
}

func TestAnimationsPendingTab(t *testing.T) {
	tests := []struct {
		name   string
		src    string
		shader string
		kage   bool
		fps    int
		loop   time.Duration
		errors []string
	}{
		{
			name: "on by default", src: `config = {}`,
			shader: "pulse", fps: shaderloop.DefaultFPS, loop: shaderloop.DefaultLoop,
		},
		{
			name: "off", src: `config = {"animations": {"pending_tab": False}}`,
			fps: shaderloop.DefaultFPS, loop: shaderloop.DefaultLoop,
		},
		{
			name: "disabled", src: `config = {"animations": {"pending_tab": {"enabled": False, "shader": "shine"}}}`,
			fps: shaderloop.DefaultFPS, loop: shaderloop.DefaultLoop,
		},
		{
			name:   "a cell effect",
			src:    `config = {"animations": {"pending_tab": {"shader": "shine", "fps": 8, "loop": "2s"}}}`,
			shader: "shine", fps: 8, loop: 2 * time.Second,
		},
		{
			name: "warp", src: `config = {"animations": {"pending_tab": {"shader": "warp"}}}`,
			shader: "shine", kage: true, fps: 30, loop: 4 * time.Second,
		},
		{
			name: "water", src: `config = {"animations": {"pending_tab": {"shader": "water"}}}`,
			shader: "shine", kage: true, fps: shaderloop.DefaultFPS, loop: waterShaderLoop,
		},
		{
			name: "water with a custom loop and no fallback",
			src:  `config = {"animations": {"pending_tab": {"shader": "water", "loop": "15s", "fallback": False}}}`,
			kage: true, fps: shaderloop.DefaultFPS, loop: 15 * time.Second,
		},
		{
			name: "a Kage shader",
			src: `config = {"animations": {"pending_tab": {
				"shader": "testdata/animation_reveal.kage", "fallback": "blaze",
			}}}`,
			shader: "blaze", kage: true, fps: shaderloop.DefaultFPS, loop: shaderloop.DefaultLoop,
		},
		{
			name: "a Kage shader without a fallback",
			src: `config = {"animations": {"pending_tab": {
				"shader": "testdata/animation_reveal.kage", "fallback": False,
			}}}`,
			kage: true, fps: shaderloop.DefaultFPS, loop: shaderloop.DefaultLoop,
		},
		{
			name:   "an unknown shader",
			src:    `config = {"animations": {"pending_tab": {"shader": "nope"}}}`,
			shader: "pulse", fps: shaderloop.DefaultFPS, loop: shaderloop.DefaultLoop,
			errors: []string{"animations.pending_tab.shader"},
		},
		{
			name:   "a bad fps",
			src:    `config = {"animations": {"pending_tab": {"shader": "shine", "fps": 0}}}`,
			shader: "shine", fps: shaderloop.DefaultFPS, loop: shaderloop.DefaultLoop,
			errors: []string{"animations.pending_tab.fps"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newAnimConfig(t, tt.src)
			got := c.pendingTab()
			assert.Equal(t, tt.shader, got.Shader)
			assert.Equal(t, tt.kage, got.Kage != nil)
			assert.Equal(t, tt.fps, got.FPS)
			assert.Equal(t, tt.loop, got.Loop)
			assert.ElementsMatch(t, tt.errors, slices.Collect(maps.Keys(c.errors)))
		})
	}
	for _, name := range []string{"water", "warp"} {
		t.Run(name+" reads only the pending window", func(t *testing.T) {
			c := newAnimConfig(t, fmt.Sprintf(`config = {"animations": {"pending_tab": {
				"shader": %q, "fallback": "pulse",
			}}}`, name))
			got := c.pendingTab()
			require.Empty(t, c.errors)
			assert.Equal(t, "pulse", got.Shader)
			require.NotNil(t, got.Kage)
			run := got.Kage.Shade(0, 240, gshader.Source()).(gshader.RunNode)
			assert.Equal(t, name+".kage", run.Program.Name())
			assert.Equal(t, []gshader.Node{gshader.Source()}, run.Inputs)
			assert.Empty(t, c.shaderFiles(), "the built-in shader needs no external file")
		})
	}
	t.Run("the settings of each shader", func(t *testing.T) {
		c := newAnimConfig(t, `config = {"animations": {"pending_tab": {
			"shader": "shine", "shine": {"intensity": 0.6, "direction": "left_to_right"},
		}}}`)
		got := c.pendingTab()
		assert.InDelta(t, 0.6, got.Params.Shine.Intensity, 1e-9)
		assert.Equal(t, glslshader.DirectionLeftToRight, got.Params.Shine.Direction)
		assert.Empty(t, c.errors)
	})
}

func TestAnimationsPendingTabReveal(t *testing.T) {
	const path = "animations.pending_tab.reveal"
	for _, tt := range []struct {
		name, pending string
		duration      time.Duration
		fps           int
		errors        []string
	}{
		{name: "off", pending: `False`},
		{name: "disabled parent", pending: `{"enabled": False, "shader": "warp", "reveal": {"shader": "arrival"}}`},
		{name: "instant", pending: `{"shader": "warp", "reveal": False}`},
		{name: "disabled reveal", pending: `{"shader": "warp", "reveal": {"enabled": False}}`},
		{name: "water", pending: `{"shader": "water"}`},
		{name: "cell effect", pending: `{"shader": "shine", "reveal": {"shader": ""}}`},
		{name: "custom effect", pending: `{"shader": "testdata/animation_reveal.kage"}`},
		{
			name: "warp", pending: `{"shader": "warp"}`,
			duration: 400 * time.Millisecond, fps: 60,
		},
		{
			name: "explicit arrival", pending: `{"shader": "water", "reveal": {
				"shader": "arrival", "duration": "1s", "fps": 24,
			}}`,
			duration: time.Second, fps: 24,
		},
		{
			name: "invalid timing", pending: `{"shader": "warp", "reveal": {"duration": "0s", "fps": -1}}`,
			duration: 400 * time.Millisecond, fps: 60, errors: []string{path + ".duration", path + ".fps"},
		},
		{
			name: "no cell reveal", pending: `{"shader": "warp", "reveal": {"shader": "shine"}}`,
			errors: []string{path + ".shader"},
		},
		{
			name: "invalid section", pending: `{"shader": "warp", "reveal": 42}`,
			duration: 400 * time.Millisecond, fps: 60, errors: []string{path},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newAnimConfig(t, fmt.Sprintf(`config = {"animations": {"pending_tab": %s}}`, tt.pending))
			got := c.pendingTabReveal()
			assert.ElementsMatch(t, tt.errors, slices.Collect(maps.Keys(c.errors)))
			if tt.duration == 0 {
				assert.Nil(t, got.kage)
				return
			}
			require.NotNil(t, got.kage)
			assert.Equal(t, "arrival.kage", got.kage.program.Name())
			assert.Equal(t, tt.duration, got.duration)
			assert.Equal(t, tt.fps, got.fps)
		})
	}
}

func TestAnimationsScreensaver(t *testing.T) {
	defaults := screensaverConfig{
		idleTimeout: defaultScreensaverIdleTimeout,
		duration:    defaultScreensaverDuration,
		fps:         defaultShaderFPS,
		timeShader:  "loop",
	}
	withShaders := func(cfg screensaverConfig, shaders ...string) screensaverConfig {
		for _, name := range shaders {
			cfg.shaders = append(cfg.shaders, animationShaderSpec{name: name})
		}
		return cfg
	}
	for _, tc := range []struct {
		name   string
		src    string
		want   screensaverConfig
		errors []string
	}{{
		name: "absent",
		src:  `config = {}`,
		want: defaults,
	}, {
		name: "no shaders",
		src:  `config = {"animations": {"screensaver": {"idle_timeout": "1m"}}}`,
		want: screensaverConfig{
			idleTimeout: time.Minute, duration: defaultScreensaverDuration,
			fps: defaultShaderFPS, timeShader: "loop",
		},
	}, {
		name: "configured",
		src: `config = {"animations": {"screensaver": {
    "enabled": True, "idle_timeout": "5m", "shaders": ["matrix", "rain"],
    "duration": "30s", "fps": 12, "time_shader": "ping_pong",
}}}`,
		want: screensaverConfig{
			shaders:     []animationShaderSpec{{name: "matrix"}, {name: "rain"}},
			idleTimeout: 5 * time.Minute, duration: 30 * time.Second, fps: 12,
			timeShader: "ping_pong",
		},
	}, {
		name: "disabled",
		src:  `config = {"animations": {"screensaver": False}}`,
		want: defaults,
	}, {
		name: "disabled in its dict",
		src:  `config = {"animations": {"screensaver": {"enabled": False, "shaders": ["matrix"]}}}`,
		want: defaults,
	}, {
		name:   "unknown shaders are skipped",
		src:    `config = {"animations": {"screensaver": {"shaders": ["matrix", "nope", "rain"]}}}`,
		want:   withShaders(defaults, "matrix", "rain"),
		errors: []string{"animations.screensaver.shaders"},
	}, {
		name:   "shaders that are not strings are skipped",
		src:    `config = {"animations": {"screensaver": {"shaders": [1, "rain"]}}}`,
		want:   withShaders(defaults, "rain"),
		errors: []string{"animations.screensaver.shaders"},
	}, {
		name: "a single shader need not be in a list",
		src:  `config = {"animations": {"screensaver": {"shaders": "rain"}}}`,
		want: withShaders(defaults, "rain"),
	}, {
		name:   "an unknown single shader is skipped",
		src:    `config = {"animations": {"screensaver": {"shaders": "nope"}}}`,
		want:   defaults,
		errors: []string{"animations.screensaver.shaders"},
	}, {
		name:   "shaders that are neither a list nor a string",
		src:    `config = {"animations": {"screensaver": {"shaders": 1}}}`,
		want:   defaults,
		errors: []string{"animations.screensaver.shaders"},
	}, {
		name:   "unknown time shader",
		src:    `config = {"animations": {"screensaver": {"shaders": ["rain"], "time_shader": "sine"}}}`,
		want:   withShaders(defaults, "rain"),
		errors: []string{"animations.screensaver.time_shader"},
	}, {
		name: "malformed values fall back to their defaults",
		src: `config = {"animations": {"screensaver": {
    "shaders": ["rain"], "idle_timeout": "soon", "duration": 3, "fps": "fast", "time_shader": 1,
}}}`,
		want: withShaders(defaults, "rain"),
		errors: []string{
			"animations.screensaver.idle_timeout", "animations.screensaver.duration",
			"animations.screensaver.fps", "animations.screensaver.time_shader",
		},
	}, {
		name: "zero values fall back to their defaults",
		src: `config = {"animations": {"screensaver": {
    "shaders": ["rain"], "idle_timeout": "0s", "duration": "0s", "fps": 0,
}}}`,
		want: withShaders(defaults, "rain"),
		errors: []string{
			"animations.screensaver.idle_timeout", "animations.screensaver.duration",
			"animations.screensaver.fps",
		},
	}, {
		name: "negative values fall back to their defaults",
		src: `config = {"animations": {"screensaver": {
    "shaders": ["rain"], "idle_timeout": "-1m", "duration": "-1s", "fps": -1,
}}}`,
		want: withShaders(defaults, "rain"),
		errors: []string{
			"animations.screensaver.idle_timeout", "animations.screensaver.duration",
			"animations.screensaver.fps",
		},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			c := newAnimConfig(t, tc.src)
			assert.Equal(t, tc.want, c.screensaver())
			var got []string
			for k := range c.errors {
				got = append(got, k)
			}
			assert.ElementsMatch(t, tc.errors, got)
		})
	}
}

func TestAnimationsKageShaders(t *testing.T) {
	reveal, err := filepath.Abs("testdata/animation_reveal.kage")
	require.NoError(t, err)
	dir := t.TempDir()
	picture := filepath.Join(dir, "picture.png")
	f, err := os.Create(picture)
	require.NoError(t, err)
	require.NoError(t, png.Encode(f, image.NewGray(image.Rect(0, 0, 3, 1))))
	require.NoError(t, f.Close())
	bad := filepath.Join(dir, "bad.kage")
	require.NoError(t, os.WriteFile(bad, []byte("package main\n\nfunc Fragment() {}\n"), 0o644))

	// kage is what a spec plays: its program, uniforms, the widths of the
	// images of its inputs, 0 for one without pixels, and its fallback.
	type kage struct {
		program    string
		uniforms   gshader.Uniforms
		images     []int
		fallback   string
		noFallback bool
	}
	describe := func(spec animationShaderSpec) any {
		if spec.kage == nil {
			return spec
		}
		out := kage{
			program: spec.kage.program.Name(), uniforms: spec.kage.uniforms,
			fallback: spec.fallback, noFallback: spec.noFallback,
		}
		for _, n := range spec.kage.images {
			width := 0
			if src := n.(gshader.ResourceNode).Src; src != nil {
				width = src.Bounds().Dx()
			}
			out.images = append(out.images, width)
		}
		require.NotNil(t, spec.kage.onError)
		return out
	}
	revealed := func(k kage) kage {
		k.program = "animation_reveal.kage"
		if k.uniforms == nil {
			k.uniforms = gshader.Uniforms{}
		}
		return k
	}
	section := func(fields string) string {
		return fmt.Sprintf(`{"shader": %q, %s}`, reveal, fields)
	}
	tests := []struct {
		name string
		// key is the animation, and value its section in Starlark.
		key, value string
		// want describes the spec read, nil for none.
		want     any
		wantErrs []string
	}{
		{
			name: "a .kage file reads the images after those of the animation",
			key:  "open_workspace",
			value: section(fmt.Sprintf(`"uniforms": {"Softness": 0.25, "Edge": "red"}, "images": {"imageSrc2": %q}`,
				picture)),
			want: revealed(kage{
				uniforms: gshader.Uniforms{"Softness": float32(0.25), "Edge": term.ColorRed},
				images:   []int{3},
			}),
		},
		{
			name:     "the open animation fills imageSrc1",
			key:      "open_workspace",
			value:    section(fmt.Sprintf(`"images": {"imageSrc1": %q}`, picture)),
			want:     revealed(kage{images: []int{0}}),
			wantErrs: []string{"animations.open_workspace.images.imageSrc1"},
		},
		{
			name:  "the loading animation fills imageSrc0 alone",
			key:   "loading_workspace",
			value: section(fmt.Sprintf(`"images": {"imageSrc1": %q}`, picture)),
			want:  revealed(kage{images: []int{3, 0}}),
		},
		{
			name:  "a fallback by name",
			key:   "open_workspace",
			value: section(`"fallback": "matrix"`),
			want:  revealed(kage{images: []int{0}, fallback: "matrix"}),
		},
		{
			name:  "no fallback",
			key:   "open_workspace",
			value: section(`"fallback": False`),
			want:  revealed(kage{images: []int{0}, noFallback: true}),
		},
		{
			name:  "true is the animation's own fallback",
			key:   "open_workspace",
			value: section(`"fallback": True`),
			want:  revealed(kage{images: []int{0}}),
		},
		{
			name:     "an unknown fallback is the animation's own",
			key:      "open_workspace",
			value:    section(`"fallback": "nope"`),
			want:     revealed(kage{images: []int{0}}),
			wantErrs: []string{"animations.open_workspace.fallback"},
		},
		{
			name:     "a fallback that is not a name",
			key:      "open_workspace",
			value:    section(`"fallback": 3`),
			want:     revealed(kage{images: []int{0}}),
			wantErrs: []string{"animations.open_workspace.fallback"},
		},
		{
			name:     "uniforms that are set from the time or not declared are left out",
			key:      "open_workspace",
			value:    section(`"uniforms": {"Progress": 1, "Nope": 1}`),
			want:     revealed(kage{images: []int{0}}),
			wantErrs: []string{"animations.open_workspace.uniforms.Progress", "animations.open_workspace.uniforms.Nope"},
		},
		{
			name:  "a cell shader takes none of what a .kage file does",
			key:   "open_workspace",
			value: `{"shader": "burn", "uniforms": {"A": 1}, "images": {}, "fallback": "rain"}`,
			want:  animationShaderSpec{name: "burn"},
			wantErrs: []string{
				"animations.open_workspace.uniforms", "animations.open_workspace.images",
				"animations.open_workspace.fallback",
			},
		},
		{
			name:     "a file that does not exist",
			key:      "open_workspace",
			value:    fmt.Sprintf(`{"shader": %q}`, filepath.Join(dir, "missing.kage")),
			wantErrs: []string{"animations.open_workspace.shader"},
		},
		{
			name:     "a file that is not a shader",
			key:      "loading_workspace",
			value:    fmt.Sprintf(`{"shader": %q}`, bad),
			wantErrs: []string{"animations.loading_workspace.shader"},
		},
		{
			name:     "a shader that is not a string",
			key:      "loading_workspace",
			value:    `{"shader": 3}`,
			wantErrs: []string{"animations.loading_workspace.shader"},
		},
		{
			name:  "a cell shader for the loading animation",
			key:   "loading_workspace",
			value: `{"shader": "matrix"}`,
			want:  animationShaderSpec{name: "matrix"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newAnimConfig(t, fmt.Sprintf(`config = {"animations": {%q: %s}}`, tc.key, tc.value))
			read := c.animationsOpenWorkspaceShader
			if tc.key == "loading_workspace" {
				read = c.animationsLoadingWorkspaceShader
			}
			spec, ok := read()
			assert.Equal(t, tc.want != nil, ok)
			if ok {
				assert.Equal(t, tc.want, describe(spec))
			}
			assert.ElementsMatch(t, tc.wantErrs, slices.Collect(maps.Keys(c.errors)))
		})
	}

	t.Run("a pending tab reveal reserves both frames", func(t *testing.T) {
		c := newAnimConfig(t, fmt.Sprintf(`config = {"animations": {"pending_tab": {
			"shader": "water", "reveal": {
				"shader": %q, "uniforms": {"Softness": 0.25},
				"images": {"imageSrc1": %q, "imageSrc2": %q},
			},
		}}}`, reveal, picture, picture))
		got := c.pendingTabReveal()
		assert.Equal(t, revealed(kage{
			uniforms: gshader.Uniforms{"Softness": float32(0.25)}, images: []int{3},
		}), describe(animationShaderSpec{kage: got.kage}))
		assert.ElementsMatch(t, []string{"animations.pending_tab.reveal.images.imageSrc1"}, slices.Collect(maps.Keys(c.errors)))
	})

	t.Run("the screensaver takes them by path or in sections", func(t *testing.T) {
		c := newAnimConfig(t, fmt.Sprintf(`config = {"animations": {"screensaver": {"shaders": [
    "rain", %q, {"shader": %q, "fallback": "matrix", "uniforms": {"Softness": 0.5, "Nope": 1}},
    {"fallback": "rain"},
]}}}`, reveal, reveal))
		got := c.screensaver().shaders
		require.Len(t, got, 3)
		assert.Equal(t, animationShaderSpec{name: "rain"}, describe(got[0]))
		assert.Equal(t, revealed(kage{images: []int{0, 0}}), describe(got[1]))
		assert.Equal(t, revealed(kage{
			uniforms: gshader.Uniforms{"Softness": float32(0.5)}, images: []int{0, 0}, fallback: "matrix",
		}), describe(got[2]))
		assert.ElementsMatch(t, []string{
			"animations.screensaver.shaders[2].uniforms.Nope", "animations.screensaver.shaders",
		}, slices.Collect(maps.Keys(c.errors)))
	})
}

func TestAnimationsKageShadersOverTabsAndThePrompt(t *testing.T) {
	reveal, err := filepath.Abs("testdata/animation_reveal.kage")
	require.NoError(t, err)
	// runs is what an animation runs: the cell effect of a tab bar, the
	// program of its Kage shader, and whether the prompt drops its radar.
	type runs struct {
		effect  string
		program string
		noRadar bool
	}
	const program = "animation_reveal.kage"
	section := func(fields string) string {
		return fmt.Sprintf(`{"shader": %q%s}`, reveal, fields)
	}
	tests := []struct {
		name string
		// key is the animation, and value its section in Starlark.
		key, value string
		want       runs
		wantErrs   []string
	}{
		{
			name:  "a tab program falls back to the default effect",
			key:   animActiveContentTab,
			value: section(""),
			want:  runs{effect: defaultActiveTabShader, program: program},
		},
		{
			name:  "a tab program falls back to the effect it names",
			key:   animActiveWorkspaceTab,
			value: section(`, "fallback": "shine"`),
			want:  runs{effect: "shine", program: program},
		},
		{
			name:  "a tab program without a fallback",
			key:   animActiveContentTab,
			value: section(`, "fallback": False`),
			want:  runs{program: program},
		},
		{
			name:     "a tab program falls back to tab effects alone",
			key:      animActiveContentTab,
			value:    section(`, "fallback": "matrix"`),
			want:     runs{effect: defaultActiveTabShader, program: program},
			wantErrs: []string{"animations.active_content_tab.fallback"},
		},
		{
			name:     "tabs take tab effects alone",
			key:      animActiveContentTab,
			value:    `{"shader": "matrix"}`,
			want:     runs{effect: defaultActiveTabShader},
			wantErrs: []string{"animations.active_content_tab.shader"},
		},
		{
			name:  "a prompt program sweeps the radar where it cannot run",
			key:   "command_prompt",
			value: section(fmt.Sprintf(`, "images": {"imageSrc1": %q}`, reveal)),
			want:  runs{program: program},
			// A .kage file is not a PNG, which shows it went to imageSrc1.
			wantErrs: []string{"animations.command_prompt.images.imageSrc1"},
		},
		{
			name:  "a prompt program without the radar",
			key:   "command_prompt",
			value: section(`, "fallback": False`),
			want:  runs{program: program, noRadar: true},
		},
		{
			name:     "the prompt falls back to the radar or to nothing",
			key:      "command_prompt",
			value:    section(`, "fallback": "rain"`),
			want:     runs{program: program},
			wantErrs: []string{"animations.command_prompt.fallback"},
		},
		{
			name:     "the prompt takes a program alone",
			key:      "command_prompt",
			value:    `{"shader": "radarFrame"}`,
			wantErrs: []string{"animations.command_prompt.shader"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newAnimConfig(t, fmt.Sprintf(`config = {"animations": {%q: %s}}`, tc.key, tc.value))
			var got runs
			if tc.key == "command_prompt" {
				cfg := c.commandPromptShaderCfg()
				got.noRadar = cfg.noRadar
				if cfg.kage != nil {
					got.program = cfg.kage.program.Name()
				}
			} else {
				s := c.animationsActiveTabShader(tc.key)
				got.effect = s.name
				if s.kage != nil {
					got.program = s.kage.program.Name()
				}
			}
			assert.Equal(t, tc.want, got)
			assert.ElementsMatch(t, tc.wantErrs, slices.Collect(maps.Keys(c.errors)))
		})
	}

	t.Run("the prompt's loop", func(t *testing.T) {
		c := newAnimConfig(t, `config = {"animations": {"command_prompt": {"loop": "3s"}}}`)
		assert.Equal(t, 3*time.Second, c.commandPromptShaderCfg().loop)
		assert.Empty(t, c.errors)
	})
}

func TestIDEOpenShaderConfigOverrideAppliesToRoot(t *testing.T) {
	configFile, _ := makeTestFiles(t)
	require.NoError(t, os.WriteFile(configFile.Name(), []byte(""), 0666))

	starlarkSrc := `
config = {
    "animations": {
        "open_workspace": {
            "enabled":  True,
            "shader":   "shine",
            "duration": "1s",
        },
    },
}
`
	dir := t.TempDir()

	sentinelCalled := false
	sentinel := func(term.Attributes, shader.Snapshot) shader.Shader {
		sentinelCalled = true
		return shader.Nop()
	}

	i := new(IDE)
	require.NoError(t, i.init(".", configFile.Name(), dir, pkgtrust.NewStore(), newTestStorage(t, dir),
		WithPublishEvent(nopPublishEvent),
		WithExtensionsRunner(FuncExtensionsRunner(testRunnerFn)),
		WithLocker(new(sync.Mutex)),
		WithDefaultConfigStarlark(starlarkSrc, true, true),
		WithOpenShader(sentinel, 60, 200*time.Millisecond),
	))
	t.Cleanup(func() { _ = i.closeResources() })

	require.NotNil(t, i.root.openShaderCfg.shader,
		"open shader must be configured")

	_ = i.root.openShaderCfg.shader(term.Attributes{}, shader.Snapshot{})
	assert.False(t, sentinelCalled,
		"rune.star override must replace the WithOpenShader factory; "+
			"the sentinel from WithOpenShader was invoked instead")

	assert.Equal(t, time.Second, i.root.openShaderCfg.duration,
		"open shader duration override must be applied")
}

func TestIDEKageAnimationsKeepTheBuiltInsAsFallbacks(t *testing.T) {
	reveal, err := filepath.Abs("testdata/animation_reveal.kage")
	require.NoError(t, err)
	builtIn := func(called *int) func(term.Attributes) shader.Shader {
		return func(term.Attributes) shader.Shader { *called++; return shader.Nop() }
	}
	tests := []struct {
		name                     string
		animations               string
		wantLoadingKage          bool
		wantRun                  time.Duration
		wantOpenKage             bool
		wantLoading, wantOpening int
		wantNoOpen               bool
	}{
		{
			name: "the built-ins play where the programs cannot",
			animations: fmt.Sprintf(`{"loading_workspace": {"shader": %q, "duration": "3s"}, "open_workspace": {"shader": %q}}`,
				reveal, reveal),
			wantLoadingKage: true, wantRun: 3 * time.Second, wantOpenKage: true,
			wantLoading: 1, wantOpening: 1,
		},
		{
			name:            "a loading program runs for a second by default",
			animations:      fmt.Sprintf(`{"loading_workspace": {"shader": %q}}`, reveal),
			wantLoadingKage: true, wantRun: defaultLoadingShaderRun,
			wantLoading: 1, wantOpening: 1,
		},
		{
			name: "fallbacks replace them",
			animations: fmt.Sprintf(`{"loading_workspace": {"shader": %q, "fallback": False}, "open_workspace": {"shader": %q, "fallback": "rain"}}`,
				reveal, reveal),
			wantLoadingKage: true, wantRun: defaultLoadingShaderRun, wantOpenKage: true,
		},
		{
			name:       "a disabled animation stays off whatever its shader",
			animations: fmt.Sprintf(`{"open_workspace": {"enabled": False, "shader": %q}}`, reveal),
			wantNoOpen: true, wantLoading: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			configFile, _ := makeTestFiles(t)
			require.NoError(t, os.WriteFile(configFile.Name(), []byte(""), 0666))
			dir := t.TempDir()
			var loading, opening int
			open := builtIn(&opening)
			i := new(IDE)
			require.NoError(t, i.init(".", configFile.Name(), dir, pkgtrust.NewStore(), newTestStorage(t, dir),
				WithPublishEvent(nopPublishEvent),
				WithExtensionsRunner(FuncExtensionsRunner(testRunnerFn)),
				WithLocker(new(sync.Mutex)),
				WithDefaultConfigStarlark(fmt.Sprintf(`config = {"animations": %s}`, tc.animations), true, true),
				WithLoadingShader(builtIn(&loading), 30, time.Minute),
				WithOpenShader(func(attr term.Attributes, _ shader.Snapshot) shader.Shader { return open(attr) },
					30, time.Second),
			))
			t.Cleanup(func() { _ = i.closeResources() })
			assert.Empty(t, i.ideConfig.errors)

			loadingCfg, openCfg := i.root.loadingShaderCfg, i.root.openShaderCfg
			assert.Equal(t, tc.wantLoadingKage, loadingCfg.kage != nil)
			assert.Equal(t, tc.wantRun, loadingCfg.run)
			assert.Equal(t, tc.wantOpenKage, openCfg.kage != nil)
			if loadingCfg.shader != nil {
				loadingCfg.shader(term.Attributes{})
			}
			if tc.wantNoOpen {
				assert.Nil(t, openCfg.shader)
				assert.Nil(t, openCfg.kage)
			} else if openCfg.shader != nil {
				openCfg.shader(term.Attributes{}, shader.Snapshot{})
			}
			assert.Equal(t, tc.wantLoading, loading, "the built-in loading shader")
			assert.Equal(t, tc.wantOpening, opening, "the built-in open shader")
		})
	}
}

func TestIDEOpenKageShaderPlaysUntilTheConfigSetsAnother(t *testing.T) {
	reveal, err := filepath.Abs("testdata/animation_reveal.kage")
	require.NoError(t, err)
	builtIn := revealProgram(t)
	tests := []struct {
		name string
		open string
		// wantKage is the program that plays where Kage programs run:
		// "built-in", "configured" or "" for none.
		wantKage string
		// wantFallback is whether WithOpenShader's shader plays elsewhere.
		wantFallback bool
		wantNoOpen   bool
	}{
		{
			name:     "it plays over the built-in cell shader by default",
			open:     `{"enabled": True}`,
			wantKage: "built-in", wantFallback: true,
		},
		{
			name:     "an empty shader keeps it",
			open:     `{"shader": ""}`,
			wantKage: "built-in", wantFallback: true,
		},
		{
			name: "a cell shader plays everywhere in its place",
			open: `{"shader": "rain"}`,
		},
		{
			name:     "a Kage shader plays in its place",
			open:     fmt.Sprintf(`{"shader": %q}`, reveal),
			wantKage: "configured", wantFallback: true,
		},
		{
			name:       "it stays off with the animation",
			open:       `False`,
			wantNoOpen: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			configFile, _ := makeTestFiles(t)
			require.NoError(t, os.WriteFile(configFile.Name(), []byte(""), 0666))
			dir := t.TempDir()
			opening := 0
			i := new(IDE)
			require.NoError(t, i.init(".", configFile.Name(), dir, pkgtrust.NewStore(), newTestStorage(t, dir),
				WithPublishEvent(nopPublishEvent),
				WithExtensionsRunner(FuncExtensionsRunner(testRunnerFn)),
				WithLocker(new(sync.Mutex)),
				WithDefaultConfigStarlark(fmt.Sprintf(`config = {"animations": {"open_workspace": %s}}`, tc.open), true, true),
				WithOpenShader(func(term.Attributes, shader.Snapshot) shader.Shader { opening++; return shader.Nop() },
					30, time.Second),
				WithOpenKageShader(builtIn),
			))
			t.Cleanup(func() { _ = i.closeResources() })
			assert.Empty(t, i.ideConfig.errors)

			openCfg := i.root.openShaderCfg
			if tc.wantNoOpen {
				assert.False(t, openCfg.plays())
				return
			}
			switch tc.wantKage {
			case "built-in":
				require.NotNil(t, openCfg.kage)
				assert.Same(t, builtIn, openCfg.kage.program)
				assert.NotNil(t, openCfg.kage.onError, "the errors of the built-in are reported")
			case "configured":
				require.NotNil(t, openCfg.kage)
				assert.NotSame(t, builtIn, openCfg.kage.program)
			default:
				assert.Nil(t, openCfg.kage)
			}
			require.NotNil(t, openCfg.shader)
			openCfg.shader(term.Attributes{}, shader.Snapshot{})
			assert.Equal(t, tc.wantFallback, opening == 1, "the WithOpenShader shader plays where Kage cannot")
		})
	}
}

func TestIDEOpenShaderConfigRevealsTheScreenTakenOver(t *testing.T) {
	configFile, _ := makeTestFiles(t)
	require.NoError(t, os.WriteFile(configFile.Name(), []byte(""), 0666))
	starlarkSrc := `
config = {
    "animations": {
        "open_workspace": {"shader": "rain"},
    },
}
`
	dir := t.TempDir()
	i := new(IDE)
	require.NoError(t, i.init(".", configFile.Name(), dir, pkgtrust.NewStore(), newTestStorage(t, dir),
		WithPublishEvent(nopPublishEvent),
		WithExtensionsRunner(FuncExtensionsRunner(testRunnerFn)),
		WithLocker(new(sync.Mutex)),
		WithDefaultConfigStarlark(starlarkSrc, true, true),
		WithOpenShader(func(term.Attributes, shader.Snapshot) shader.Shader { return shader.Nop() }, 60, time.Second),
	))
	t.Cleanup(func() { _ = i.closeResources() })

	cells := func(ch rune) [][]term.Cell {
		out := make([][]term.Cell, 4)
		for y := range out {
			out[y] = make([]term.Cell, 10)
			for x := range out[y] {
				out[y][x] = term.NewCell(ch, 1, term.Attributes{Fg: term.ColorWhite})
			}
		}
		return out
	}
	open := i.root.openShaderCfg.shader(term.Attributes{}, shader.Snapshot{Cells: cells('O')})
	first := cells('N')
	open.Shade(0, 30, first)
	old := 0
	for _, row := range first {
		for _, c := range row {
			if c.Ch == 'O' {
				old++
			}
		}
	}
	assert.GreaterOrEqual(t, old, 30, "the rain starts from the screen it takes over")
}

func TestIDEScreensaverConfigArmsTheIdleTimer(t *testing.T) {
	configFile, _ := makeTestFiles(t)
	require.NoError(t, os.WriteFile(configFile.Name(), []byte(""), 0666))
	starlarkSrc := `
config = {
    "animations": {
        "screensaver": {"shaders": ["rain"], "idle_timeout": "3m"},
    },
}
`
	dir := t.TempDir()
	i := new(IDE)
	require.NoError(t, i.init(".", configFile.Name(), dir, pkgtrust.NewStore(), newTestStorage(t, dir),
		WithPublishEvent(nopPublishEvent),
		WithExtensionsRunner(FuncExtensionsRunner(testRunnerFn)),
		WithLocker(new(sync.Mutex)),
		WithDefaultConfigStarlark(starlarkSrc, true, true),
		WithScheduleNextTick(func(func()) bool { return true }),
	))
	t.Cleanup(func() { _ = i.closeResources() })
	var armed []time.Duration
	i.options.afterFunc = func(d time.Duration, _ func()) *time.Timer {
		armed = append(armed, d)
		return nil
	}

	i.Ready()

	assert.Equal(t, []animationShaderSpec{{name: "rain"}}, i.root.screensaverCfg.shaders)
	assert.Contains(t, armed, 3*time.Minute)
}
