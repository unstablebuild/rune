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

package dialoguetui

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"gopkg.in/yaml.v3"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/template"
)

// agentYAMLPath is the config Rune Agent ships with.
const agentYAMLPath = "../../config.yaml"

func TestReadConfig(t *testing.T) {
	tests := []struct {
		name      string
		own, host map[string]any
		check     func(t *testing.T, got ComponentConfig)
	}{
		{
			name: "nothing configured",
			check: func(t *testing.T, got ComponentConfig) {
				def := DefaultComponentConfig()
				assert.Equal(t, term.ColorDefault, got.BackgroundColor)
				assert.Equal(t, term.ColorGray, got.SendMessageStringConfig.Bg)
				assert.Equal(t, def.SendMessageIcon, got.SendMessageIcon)
				assert.Equal(t, def.MessagesRowConfig, got.MessagesRowConfig)
				assert.Equal(t, DefaultPinnedMessageMaxRows, got.PinnedMessageMaxRows)
				assert.Equal(t, component.FrameCharSetDefault(), got.InputBox.FrameCharSet)
				assert.Equal(t, DefaultStatusBarConfig(), got.StatusBar)
				require.NotNil(t, got.Editor, "editor.mode defaults to vim")
				assert.True(t, got.EditorModal)
				assert.True(t, got.ModalStartInsert)
				assert.Nil(t, got.Focus)
			},
		},
		{
			name: "every key",
			own: map[string]any{
				"background_attr":               map[string]any{"bg": "navy"},
				"user_msg_background_attr":      map[string]any{"bg": "teal"},
				"user_msg_attr":                 map[string]any{"fg": "yellow"},
				"assistant_msg_attr":            map[string]any{"fg": "lime"},
				"pinned_user_msg_max_lines":     4,
				"transcript_horizontal_padding": 10,
				"user_msg_icon":                 ">",
				"input_box_attr":                map[string]any{"fg": "white", "bg": "red"},
				"input_box_placeholder_attr":    map[string]any{"fg": "olive"},
				"input_box_frame_attr":          map[string]any{"fg": "aqua"},
				"input_box_frame_charset":       map[string]any{"topleft": "╔"},
				"completion_matched_text_attr":  map[string]any{"fg": "red"},
				"completion_focus_element_attr": map[string]any{"fg": "green"},
				"completion_element_attr":       map[string]any{"fg": "blue"},
				"completion_radar_color":        "fuchsia",
				"inline_attachment_attr":        map[string]any{"fg": "maroon"},
				"status_bar":                    map[string]any{"enabled": false},
				"editor_modal_start_insert":     false,
			},
			host: map[string]any{"editor": map[string]any{"mode": "standard"}},
			check: func(t *testing.T, got ComponentConfig) {
				assert.Equal(t, term.ColorNavy, got.BackgroundColor)
				assert.Equal(t, term.ColorNavy, got.ToolCallStringConfig.Bg)
				assert.Equal(t, term.ColorNavy, got.SelectionConfig.TitleStringConfig.Bg)
				assert.Equal(t, term.ColorTeal, got.SendMessageStringConfig.BackgroundAttributes.Bg)
				assert.Equal(t, term.Attributes{Fg: term.ColorYellow}, got.SendMessageStringConfig.Attributes)
				assert.Equal(t, term.Attributes{Fg: term.ColorLime}, got.ReceiveMessageStringConfig.Attributes)
				assert.Equal(t, 4, got.PinnedMessageMaxRows)
				assert.Equal(t, 10, got.MessagesRowConfig.PadHorizontal)
				assert.EqualValues(t, '>', got.SendMessageIcon)
				assert.Equal(t, term.Attributes{Fg: term.ColorWhite, Bg: term.ColorRed}, got.InputBox.ContentAttr)
				assert.Equal(t, term.ColorRed, got.InputBackgroundColor)
				assert.Equal(t, term.Attributes{Fg: term.ColorOlive}, got.InputBox.PlaceholderConfig.Attributes)
				assert.Equal(t, term.Attributes{Fg: term.ColorAqua}, got.InputBox.FrameAttr)
				assert.EqualValues(t, '╔', got.InputBox.FrameCharSet.TopLeft)
				assert.Equal(t, term.Attributes{Fg: term.ColorRed}, got.CompletionMatchedTextAttr)
				assert.Equal(t, term.Attributes{Fg: term.ColorGreen}, got.CompletionFocusElementAttr)
				assert.Equal(t, term.Attributes{Fg: term.ColorBlue}, got.CompletionElementAttr)
				assert.Equal(t, term.ColorFuchsia, got.CompletionRadarColor)
				assert.Equal(t, term.Attributes{Fg: term.ColorMaroon}, got.InlineAttachmentAttr)
				assert.False(t, got.StatusBar.Enabled)
				require.NotNil(t, got.Editor)
				assert.False(t, got.EditorModal)
				assert.False(t, got.ModalStartInsert)
			},
		},
		{
			name: "an input background over the input box's",
			own: map[string]any{
				"input_box_attr":         map[string]any{"bg": "red"},
				"input_background_color": "blue",
			},
			check: func(t *testing.T, got ComponentConfig) {
				assert.Equal(t, term.ColorBlue, got.InputBackgroundColor)
			},
		},
		{
			name: "a focus block over the chat's look",
			own: map[string]any{
				"background_attr":         map[string]any{"bg": "navy"},
				"input_box_frame_attr":    map[string]any{"fg": "aqua"},
				"input_box_frame_charset": map[string]any{"topleft": "╔"},
				"status_bar":              map[string]any{"layout": "{{ .Model }}"},
				"focus": map[string]any{
					"background_attr":         map[string]any{"bg": "blue"},
					"input_box_attr":          map[string]any{"bg": "red"},
					"input_box_frame_charset": map[string]any{"topright": "╗"},
					"status_bar":              map[string]any{"enabled": false},
				},
			},
			check: func(t *testing.T, got ComponentConfig) {
				assert.Equal(t, term.ColorNavy, got.BackgroundColor)
				assert.True(t, got.StatusBar.Enabled)
				require.NotNil(t, got.Focus)
				f := got.Focus
				assert.Equal(t, term.ColorBlue, f.BackgroundColor)
				assert.Equal(t, term.Attributes{Fg: term.ColorAqua}, f.FrameAttr, "the focus block inherits what it leaves out")
				assert.Equal(t, term.Attributes{Bg: term.ColorRed}, f.ContentAttr)
				assert.Equal(t, term.ColorRed, f.InputBackgroundColor)
				assert.EqualValues(t, '╔', f.FrameCharSet.TopLeft)
				assert.EqualValues(t, '╗', f.FrameCharSet.TopRight)
				require.NotNil(t, f.StatusBar)
				assert.False(t, f.StatusBar.Enabled)
				assert.Equal(t, got.StatusBar.Layout, f.StatusBar.Layout, "the focus bar inherits the layout")
			},
		},
		{
			name: "a focus block without a status bar keeps the chat's",
			own: map[string]any{
				"status_bar": map[string]any{"layout": "{{ .Model }}"},
				"focus":      map[string]any{"background_attr": map[string]any{"bg": "blue"}},
			},
			check: func(t *testing.T, got ComponentConfig) {
				require.NotNil(t, got.Focus)
				assert.Nil(t, got.Focus.StatusBar)
				assert.Equal(t, term.Attributes{Bg: term.ColorBlue}, got.Focus.FrameAttr,
					"the frame takes the focus background as the chat's takes its own")
			},
		},
		{
			name: "a focus value that isn't a table",
			own:  map[string]any{"focus": "blue"},
			check: func(t *testing.T, got ComponentConfig) {
				assert.Nil(t, got.Focus)
			},
		},
		{
			name: "shaders draw the focus without a block",
			own: map[string]any{
				"input_box_frame_charset": map[string]any{
					"graphics": map[string]any{"shader": "file:///frame.kage"},
				},
				"status_bar": map[string]any{"layout": "{{ .Model }}"},
			},
			check: func(t *testing.T, got ComponentConfig) {
				assert.Equal(t, "file:///frame.kage", got.InputBox.FrameCharSet.Graphics.TopLeft)
				require.NotNil(t, got.Focus)
				assert.Equal(t, "file:///frame.kage#Focused=1", got.Focus.FrameCharSet.Graphics.TopLeft)
				assert.Nil(t, got.Focus.StatusBar, "a bar without shaders is the chat's")
			},
		},
		{
			name: "a status bar shader draws the focus without a block",
			own: map[string]any{"status_bar": map[string]any{
				"layout": `{{ .Model }}{{ .Image | src "file:///bar.kage" }}`,
			}},
			check: func(t *testing.T, got ComponentConfig) {
				require.Len(t, got.StatusBar.Layout, 2)
				assert.Equal(t, "file:///bar.kage", got.StatusBar.Layout[1].Image.URI)
				require.NotNil(t, got.Focus)
				assert.Equal(t, got.InputBox.FrameCharSet, got.Focus.FrameCharSet)
				require.NotNil(t, got.Focus.StatusBar)
				require.Len(t, got.Focus.StatusBar.Layout, 2)
				assert.Equal(t, "file:///bar.kage#Focused=1", got.Focus.StatusBar.Layout[1].Image.URI)
				assert.Equal(t, got.StatusBar.DurationPrecision, got.Focus.StatusBar.DurationPrecision)
			},
		},
		{
			name: "a focus block without a status bar tells the chat's bar shaders",
			own: map[string]any{
				"status_bar": map[string]any{"layout": `{{ .Image | src "file:///bar.kage" }}`},
				"focus":      map[string]any{"background_attr": map[string]any{"bg": "blue"}},
			},
			check: func(t *testing.T, got ComponentConfig) {
				require.NotNil(t, got.Focus)
				assert.Equal(t, term.ColorBlue, got.Focus.BackgroundColor)
				require.NotNil(t, got.Focus.StatusBar)
				require.Len(t, got.Focus.StatusBar.Layout, 1)
				assert.Equal(t, "file:///bar.kage#Focused=1", got.Focus.StatusBar.Layout[0].Image.URI)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clip := clipboard.NewInMemory()
			own, host := config.NopConfig(), config.NopConfig()
			if tt.own != nil {
				own = config.MapConfig(tt.own)
			}
			if tt.host != nil {
				host = config.MapConfig(tt.host)
			}
			got := ReadConfig(own, host, clip, nopNotifications{})
			assert.Equal(t, clip, got.Clipboard)
			tt.check(t, got)
		})
	}
}

func TestReadStyle(t *testing.T) {
	const corner = "file:///corner.png"
	own := config.MapConfig(map[string]any{
		"status_bar": map[string]any{"layout": "{{ .Model }}"},
		"input_box_frame_charset": map[string]any{
			"topleft": "╓", "graphics": map[string]any{"topleft": corner},
		},
		"user_msg_icon": "",
	})
	images := imageuri.NewCache(storagestub.NewInMemoryService())
	cfg := DefaultComponentConfig()
	cfg.DurationPrecision = time.Second
	cfg.StatusBar.Images = images
	cfg.InputBox.Images = images

	got := ReadStyle(cfg, own, config.NopConfig(), nopNotifications{})

	assert.Equal(t, []StatusBarComponent{{Type: StatusBarModel, Template: "%s"}}, got.StatusBar.Layout)
	assert.True(t, got.StatusBar.Enabled)
	assert.Same(t, images, got.StatusBar.Images)
	assert.Equal(t, time.Second, got.StatusBar.DurationPrecision)
	assert.EqualValues(t, '╓', got.InputBox.FrameCharSet.TopLeft)
	assert.Same(t, images, got.InputBox.Images)
	assert.Equal(t, cfg.SendMessageIcon, got.SendMessageIcon, "only the bar and the frame change")
	assert.Nil(t, got.Focus)

	focused := config.MapConfig(map[string]any{
		"status_bar": map[string]any{"layout": "{{ .Model }}"},
		"focus": map[string]any{
			"status_bar":              map[string]any{"layout": `{{ .Image | src "` + corner + `" }}`},
			"input_box_frame_charset": map[string]any{"graphics": map[string]any{"topright": corner, "topleft": ""}},
		},
	})
	got = ReadStyle(cfg, focused, config.NopConfig(), nopNotifications{})
	require.NotNil(t, got.Focus)
	require.NotNil(t, got.Focus.StatusBar)
	assert.Equal(t, time.Second, got.Focus.StatusBar.DurationPrecision)
	assert.Equal(t, corner, got.Focus.FrameCharSet.Graphics.TopRight)
}

func TestStyleImages(t *testing.T) {
	const (
		corner = "file:///corner.png"
		edge   = "file:///edge.png"
		logo   = "file:///logo.png"
		focus  = "file:///focus.png"
	)
	day := imageuri.Spec{URI: corner, TTL: template.DefaultImageTTL}
	tests := []struct {
		name string
		own  map[string]any
		want []imageuri.Spec
	}{
		{name: "nothing configured", own: map[string]any{}},
		{
			name: "the compose box frame",
			own: map[string]any{"input_box_frame_charset": map[string]any{
				"graphics": map[string]any{"topleft": corner, "horizontaltop": edge},
			}},
			want: []imageuri.Spec{day, {URI: edge, TTL: template.DefaultImageTTL}},
		},
		{
			name: "the status bar with the TTL it names",
			own: map[string]any{"status_bar": map[string]any{
				"layout": `{{ .Model }}{{ .Image | src "` + logo + `" | ttl "1m" }}`,
			}},
			want: []imageuri.Spec{{URI: logo, TTL: time.Minute}},
		},
		{
			name: "a disabled status bar names none",
			own: map[string]any{"status_bar": map[string]any{
				"enabled": false,
				"layout":  `{{ .Image | src "` + logo + `" }}`,
			}},
		},
		{
			name: "the focus style's frame and status bar",
			own: map[string]any{"focus": map[string]any{
				"status_bar":              map[string]any{"layout": `{{ .Image | src "` + focus + `" }}`},
				"input_box_frame_charset": map[string]any{"graphics": map[string]any{"topleft": corner}},
			}},
			want: []imageuri.Spec{{URI: focus, TTL: template.DefaultImageTTL}, day},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, StyleImages(config.MapConfig(tt.own), config.NopConfig()))
		})
	}
}

func TestReadStyleInputBoxColors(t *testing.T) {
	tests := []struct {
		name        string
		own         map[string]any
		wantFrame   term.Attributes
		wantContent term.Attributes
		wantBg      term.Color
	}{
		{
			name: "every key",
			own: map[string]any{
				"input_box_frame_attr":   map[string]any{"fg": "aqua"},
				"input_box_attr":         map[string]any{"fg": "white", "bg": "red"},
				"input_background_color": "blue",
			},
			wantFrame:   term.Attributes{Fg: term.ColorAqua},
			wantContent: term.Attributes{Fg: term.ColorWhite, Bg: term.ColorRed},
			wantBg:      term.ColorBlue,
		},
		{
			name:        "the input box's background",
			own:         map[string]any{"input_box_attr": map[string]any{"bg": "red"}},
			wantContent: term.Attributes{Bg: term.ColorRed},
			wantBg:      term.ColorRed,
		},
		{
			name:        "over the background",
			own:         map[string]any{"background_attr": map[string]any{"bg": "navy"}},
			wantFrame:   term.Attributes{Bg: term.ColorNavy},
			wantContent: term.Attributes{Bg: term.ColorNavy},
		},
		{name: "nothing configured", own: map[string]any{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultComponentConfig()
			cfg.InputBox.FrameAttr = term.Attributes{Fg: term.ColorLime, Bg: term.ColorGray}
			cfg.InputBox.ContentAttr = term.Attributes{Fg: term.ColorLime}
			cfg.InputBackgroundColor = term.ColorGray
			got := ReadStyle(cfg, config.MapConfig(tt.own), config.NopConfig(), nopNotifications{})
			assert.Equal(t, tt.wantFrame, got.InputBox.FrameAttr)
			assert.Equal(t, tt.wantContent, got.InputBox.ContentAttr)
			assert.Equal(t, tt.wantBg, got.InputBackgroundColor)

			read := ReadConfig(config.MapConfig(tt.own), config.NopConfig(), clipboard.NewInMemory(), nopNotifications{})
			assert.Equal(t, read.InputBox.FrameAttr, got.InputBox.FrameAttr, "as a chat opened with own")
			assert.Equal(t, read.InputBox.ContentAttr, got.InputBox.ContentAttr, "as a chat opened with own")
			assert.Equal(t, read.InputBackgroundColor, got.InputBackgroundColor, "as a chat opened with own")
		})
	}
}

func TestReadStyleSendMessageColors(t *testing.T) {
	tests := []struct {
		name string
		own  map[string]any
		want component.StringConfig
	}{
		{
			name: "every key",
			own: map[string]any{
				"user_msg_background_attr": map[string]any{"bg": "teal"},
				"user_msg_attr":            map[string]any{"fg": "yellow"},
			},
			want: component.StringConfig{
				Alignment:            component.AlignmentLeft,
				Attributes:           term.Attributes{Fg: term.ColorYellow},
				BackgroundAttributes: term.Attributes{Bg: term.ColorTeal},
			},
		},
		{
			name: "the background",
			own:  map[string]any{"user_msg_background_attr": map[string]any{"bg": "teal"}},
			want: component.StringConfig{
				Alignment:            component.AlignmentLeft,
				Attributes:           term.Attributes{Bg: term.ColorTeal},
				BackgroundAttributes: term.Attributes{Bg: term.ColorTeal},
			},
		},
		{
			name: "nothing configured",
			own:  map[string]any{},
			want: component.StringConfig{
				Alignment:            component.AlignmentLeft,
				Attributes:           term.Attributes{Bg: term.ColorGray},
				BackgroundAttributes: term.Attributes{Bg: term.ColorGray},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultComponentConfig()
			cfg.SendMessageStringConfig.Attributes = term.Attributes{Fg: term.ColorLime, Bg: term.ColorNavy}
			cfg.SendMessageStringConfig.BackgroundAttributes = term.Attributes{Bg: term.ColorNavy}
			got := ReadStyle(cfg, config.MapConfig(tt.own), config.NopConfig(), nopNotifications{})
			assert.Equal(t, tt.want, got.SendMessageStringConfig)

			read := ReadConfig(config.MapConfig(tt.own), config.NopConfig(), clipboard.NewInMemory(), nopNotifications{})
			assert.Equal(t, read.SendMessageStringConfig, got.SendMessageStringConfig, "as a chat opened with own")
		})
	}
}

func TestResolveInputBackgroundColor(t *testing.T) {
	tests := []struct {
		name string
		cfg  map[string]any
		def  term.Color
		want term.Color
	}{
		{
			name: "no input_box_attr keeps the default",
			cfg:  map[string]any{},
			def:  term.ColorDefault,
			want: term.ColorDefault,
		},
		{
			name: "input_box_attr without bg keeps the default",
			cfg:  map[string]any{"input_box_attr": map[string]any{"fg": "default"}},
			def:  term.ColorDefault,
			want: term.ColorDefault,
		},
		{
			name: "input_box_attr bg default keeps the default",
			cfg: map[string]any{
				"input_box_attr": map[string]any{"fg": "default", "bg": "default"},
			},
			def:  term.ColorDefault,
			want: term.ColorDefault,
		},
		{
			name: "explicit bg overrides the default",
			cfg: map[string]any{
				"input_box_attr": map[string]any{"bg": "red"},
			},
			def:  term.ColorDefault,
			want: term.ColorRed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveInputBackgroundColor(tc.def, config.MapConfig(tc.cfg))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDefaultComponentInputBackgroundIsDefault(t *testing.T) {
	assert.Equal(t, term.ColorDefault, DefaultComponentConfig().InputBackgroundColor,
		"compose input must default to the terminal default background")
}

func TestResolveUserMsgIcon(t *testing.T) {
	const def = '→'
	tests := []struct {
		name string
		cfg  map[string]any
		want rune
	}{
		{name: "unset keeps the default", cfg: map[string]any{}, want: def},
		{name: "a character replaces it", cfg: map[string]any{"user_msg_icon": "\uf054"}, want: '\uf054'},
		{name: "empty hides it", cfg: map[string]any{"user_msg_icon": ""}, want: 0},
		{name: "several characters keep the default", cfg: map[string]any{"user_msg_icon": ">>"}, want: def},
		{name: "a non-string keeps the default", cfg: map[string]any{"user_msg_icon": true}, want: def},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, resolveUserMsgIcon(def, config.MapConfig(tc.cfg)))
		})
	}
}

func TestShippedAgentConfigUserMsgIconMatchesDefault(t *testing.T) {
	raw, err := os.ReadFile(agentYAMLPath)
	require.NoError(t, err)
	var doc struct {
		Extensions struct {
			RuneAgent struct {
				Config map[string]any `yaml:"config"`
			} `yaml:"rune-agent"`
		} `yaml:"extensions"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	pconfig := config.MapConfig(doc.Extensions.RuneAgent.Config)

	_, err = pconfig.GetString("user_msg_icon")
	require.NoError(t, err, "user_msg_icon missing from %s", agentYAMLPath)
	assert.Equal(t, DefaultSendMessageIcon, DefaultComponentConfig().SendMessageIcon)
	assert.Equal(t, DefaultComponentConfig().SendMessageIcon, resolveUserMsgIcon(0, pconfig),
		"user_msg_icon in %s", agentYAMLPath)
}

func TestResolveTranscriptHorizontalPadding(t *testing.T) {
	tests := []struct {
		name string
		cfg  map[string]any
		want int
	}{
		{name: "unset keeps 90 columns", cfg: map[string]any{}, want: -90},
		{name: "a negative value is the width", cfg: map[string]any{"transcript_horizontal_padding": -120}, want: -120},
		{name: "a positive value is the padding", cfg: map[string]any{"transcript_horizontal_padding": 20}, want: 20},
		{name: "zero fills the tab", cfg: map[string]any{"transcript_horizontal_padding": 0}, want: 0},
		{name: "a non-integer keeps 90 columns", cfg: map[string]any{"transcript_horizontal_padding": "wide"}, want: -90},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, resolveTranscriptHorizontalPadding(config.MapConfig(tc.cfg)))
		})
	}
}

func TestTranscriptHorizontalPaddingLaysOutTheTranscript(t *testing.T) {
	const width, height = 100, 10
	tests := []struct {
		name    string
		padding int
		// wantX is the column the transcript starts at.
		wantX int
	}{
		{name: "a width centers the transcript", padding: -90, wantX: 5},
		{name: "a narrower width centers the transcript", padding: -80, wantX: 10},
		{name: "a width wider than the tab fills it", padding: -120},
		{name: "a padding splits evenly", padding: 20, wantX: 10},
		{name: "no padding fills the tab", padding: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultComponentConfig()
			cfg.MessagesRowConfig.PadHorizontal = tc.padding
			comp := NewComponent(cfg)
			t.Cleanup(func() { assert.NoError(t, comp.Close()) })
			comp.Resize(width, height)
			comp.AddWarningMessage("x")
			w := term.NewStringWriter(width, height)
			comp.Draw(w)
			require.NoError(t, w.Flush())
			x := -1
			for i, c := range w.Cells() {
				if c.Ch == 'x' {
					x = i % width
					break
				}
			}
			require.GreaterOrEqual(t, x, 0, "the message is drawn")
			assert.Equal(t, tc.wantX, x)
		})
	}
}

func TestShippedAgentConfigTranscriptAndInputBoxFrameMatchDefaults(t *testing.T) {
	raw, err := os.ReadFile(agentYAMLPath)
	require.NoError(t, err)
	var doc struct {
		Extensions struct {
			RuneAgent struct {
				Config map[string]any `yaml:"config"`
			} `yaml:"rune-agent"`
		} `yaml:"extensions"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	pconfig := config.MapConfig(doc.Extensions.RuneAgent.Config)

	_, err = pconfig.GetInt("transcript_horizontal_padding")
	require.NoError(t, err, "transcript_horizontal_padding missing from %s", agentYAMLPath)
	assert.Equal(t, DefaultComponentConfig().MessagesRowConfig.PadHorizontal,
		resolveTranscriptHorizontalPadding(pconfig), "transcript_horizontal_padding in %s", agentYAMLPath)

	_, err = pconfig.GetConfig("input_box_frame_charset")
	require.NoError(t, err, "input_box_frame_charset missing from %s", agentYAMLPath)
	assert.Equal(t, component.FrameCharSetDefault(), inputBoxFrameCharSet(pconfig),
		"input_box_frame_charset in %s", agentYAMLPath)
}
