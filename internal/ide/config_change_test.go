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
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"gopkg.in/yaml.v3"

	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/component/ansiart"
	"unstable.build/rune/internal/ide/idepkg/idepkgtest"
)

func TestConfigProgress(t *testing.T) {
	t.Parallel()
	syncTick := func(fn func()) bool { fn(); return true }
	for _, tt := range []struct {
		name string
		run  func(Progress)
		want []capturedUpdate
	}{
		{
			name: "work reported moves the bar between reading and applying the config",
			run: func(p Progress) {
				p.Report(0, 2, "starting")
				p.Report(1, 2, "halfway")
				p.Report(2, 2, "finished")
			},
			want: []capturedUpdate{
				{progress: 0, total: 1, ok: true},
				{msg: "Reloading the config: starting", progress: 1, total: 4, ok: true},
				{msg: "Reloading the config: halfway", progress: 2, total: 4, ok: true},
				{msg: "Reloading the config: finished", progress: 3, total: 4, ok: true},
				{progress: 1, total: 1, ok: true},
			},
		},
		{
			name: "work without a total only closes",
			run:  func(p Progress) { p.Report(0, 0, "nothing to do") },
			want: []capturedUpdate{
				{progress: 0, total: 1, ok: true},
				{progress: 1, total: 1, ok: true},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			n := idepkgtest.NewNotifications(t)
			rec := &recordingNotifications{inner: n}
			p := newConfigProgress(rec, syncTick)
			tt.run(p)
			assert.Len(t, n.Active(), 1, "it stays open until done")
			p.done()
			assert.Equal(t, []capturedNote{{browserapi.LevelInfo, "Reloading the config"}},
				rec.snapshot())
			assert.Equal(t, tt.want, rec.updatesSnapshot())
			assert.Empty(t, n.Active())
		})
	}
}

func TestConfigChange(t *testing.T) {
	t.Parallel()
	parse := func(t *testing.T, src string) map[string]any {
		t.Helper()
		var m map[string]any
		if err := yaml.Unmarshal([]byte(src), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	const old = `
editor:
  mode: vim
  tabspaces: 4
gui:
  env:
    GOROOT: /usr/local/go
  default_theme: romero
extensions:
  rune-agent:
    path: rune-agent-bin
    config: {status_bar: {enabled: true}}
  styled:
    config: {theme: dark}
  gone:
    path: gone-bin
tutorials:
  intro: intro.star
sounds:
  ding: ding.wav
`
	const cur = `
editor:
  mode: emacs
  tabspaces: 4
gui:
  env:
    GOROOT: /opt/go
    PATH: /opt/go/bin:$PATH
  default_theme: romero
extensions:
  rune-agent:
    path: rune-agent-bin
    config: {status_bar: {enabled: false}}
  styled:
    path: styled-bin
    config: {theme: dark}
  new:
    path: new-bin
  configured:
    config: {a: 1}
tutorials:
  intro: intro.star
  advanced: advanced.star
sounds:
  ding: ding.wav
acp:
  claude: {command: claude}
`
	change := ConfigChange{Old: parse(t, old), New: parse(t, cur), Source: "test"}

	t.Run("TouchesPath", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			path []string
			want bool
		}{
			{[]string{"editor"}, true},
			{[]string{"editor", "mode"}, true},
			{[]string{"editor", "tabspaces"}, false},
			{[]string{"gui"}, true},
			{[]string{"gui", "env"}, true},
			{[]string{"gui", "default_theme"}, false},
			{[]string{"gui", "themes"}, false},
			{[]string{"acp"}, true},
			{[]string{"sounds"}, false},
			{[]string{"missing", "deep"}, false},
		} {
			assert.Equal(t, tt.want, change.TouchesPath(tt.path...), "%v", tt.path)
		}
	})

	t.Run("AddedExtensionIDs", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"new", "styled"}, change.AddedExtensionIDs(),
			"the extensions the change gives a path, not the one only configured")
	})

	t.Run("UnchangedExtensionPaths", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"rune-agent"}, change.UnchangedExtensionPaths())
	})

	t.Run("AddedTutorialNames", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"advanced"}, change.AddedTutorialNames())
	})

	t.Run("AddedColorThemes", func(t *testing.T) {
		t.Parallel()
		themes := ConfigChange{
			Old: parse(t, "gui:\n  themes:\n    romero: {}\n"),
			New: parse(t, "gui:\n  themes:\n    romero: {background: '#000000'}\n    sentry: {}\n    linear: {}\n"),
		}
		assert.Equal(t, []string{"linear", "sentry"}, themes.AddedColorThemes(),
			"a color theme redefined is not added")
		assert.Empty(t, change.AddedColorThemes())
		assert.Equal(t, []string{"romero"}, ConfigChange{New: themes.Old}.AddedColorThemes())
	})

	t.Run("ChangedPaths", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, [][]string{
			{"acp", "claude", "command"},
			{"editor", "mode"},
			{"extensions", "configured", "config", "a"},
			{"extensions", "gone", "path"},
			{"extensions", "new", "path"},
			{"extensions", "rune-agent", "config", "status_bar", "enabled"},
			{"extensions", "styled", "path"},
			{"gui", "env", "GOROOT"},
			{"gui", "env", "PATH"},
			{"tutorials", "advanced"},
		}, change.ChangedPaths())
	})

	t.Run("summarize", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, configChangeSummary{
			inEffect: []string{"acp.claude", "extensions.new", "extensions.styled", "gui.env"},
			workspaceReload: []string{"editor.mode", "extensions.configured", "extensions.gone",
				"extensions.rune-agent"},
			restart: []string{"tutorials.advanced"},
		}, change.summarize([][]string{
			{"gui", "env"}, {"extensions", "new"}, {"extensions", "styled"}, {"acp"},
		}))
	})

	t.Run("authorizer takes workspacereload", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			name, old, cur string
			want           []string
		}{
			{
				name: "the mode",
				old:  "authorizer:\n  mode: prompt\n",
				cur:  "authorizer:\n  mode: model\n",
				want: []string{"authorizer.mode"},
			},
			{
				name: "the removed key",
				old:  "authorizer:\n  auto_authorize_commands: true\n  mode: prompt\n",
				cur:  "authorizer:\n  mode: off\n",
				want: []string{"authorizer.auto_authorize_commands", "authorizer.mode"},
			},
		} {
			change := ConfigChange{Old: parse(t, tt.old), New: parse(t, tt.cur)}
			assert.Equal(t, configChangeSummary{workspaceReload: tt.want}, change.summarize(nil), tt.name)
		}
	})

	t.Run("a nil tree is empty", func(t *testing.T) {
		t.Parallel()
		fromNothing := ConfigChange{New: parse(t, cur)}
		assert.True(t, fromNothing.TouchesPath("editor", "mode"))
		assert.Equal(t, []string{"new", "rune-agent", "styled"}, fromNothing.AddedExtensionIDs())
		assert.Empty(t, fromNothing.UnchangedExtensionPaths())
		assert.Equal(t, []string{"advanced", "intro"}, fromNothing.AddedTutorialNames())
		assert.Contains(t, fromNothing.ChangedPaths(), []string{"sounds", "ding"})
		assert.Empty(t, ConfigChange{}.ChangedPaths())
	})

	t.Run("a file that changed under the same key", func(t *testing.T) {
		t.Parallel()
		same := parse(t, old)
		change := ConfigChange{Old: same, New: same,
			Files: [][]string{{"workspace", "wallpaper_shader"}}}
		assert.True(t, change.TouchesPath("workspace"))
		assert.True(t, change.TouchesPath("workspace", "wallpaper_shader"))
		assert.False(t, change.TouchesPath("workspace", "wallpaper_ascii"))
		assert.False(t, change.TouchesPath("editor"))
		assert.Equal(t, [][]string{{"workspace", "wallpaper_shader"}}, change.ChangedPaths())
		assert.Equal(t, configChangeSummary{inEffect: []string{"workspace.wallpaper_shader"}},
			change.summarize([][]string{{"workspace"}}))
	})

	t.Run("a file that changed under a key that changed", func(t *testing.T) {
		t.Parallel()
		files := [][]string{{"workspace", "wallpaper_shader"}}
		for _, tt := range []struct {
			name, old, cur string
			want           [][]string
		}{
			{
				name: "the key",
				old:  "workspace:\n  wallpaper_shader: a.kage\n",
				cur:  "workspace:\n  wallpaper_shader: b.kage\n",
				want: [][]string{{"workspace", "wallpaper_shader"}},
			},
			{
				name: "a key of its section",
				old:  "workspace:\n  wallpaper_shader: {shader: a.kage, fps: 30}\n",
				cur:  "workspace:\n  wallpaper_shader: {shader: a.kage, fps: 60}\n",
				want: [][]string{{"workspace", "wallpaper_shader", "fps"}},
			},
			{
				name: "the table holding it",
				old:  "workspace: none\n",
				cur:  "workspace:\n  wallpaper_shader: a.kage\n",
				want: [][]string{{"workspace"}},
			},
		} {
			change := ConfigChange{Old: parseYAMLMap(t, tt.old), New: parseYAMLMap(t, tt.cur), Files: files}
			assert.Equal(t, tt.want, change.ChangedPaths(), tt.name)
		}
	})
}

func TestConfigChangeSummarizeHUDReload(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		old, cur string
		want     configChangeSummary
	}{
		{
			name: "a table with keys in two groups names them",
			old:  "browser:\n  window_manager:\n    frame_attr: {fg: red}\n    dim: true\n",
			cur:  "browser:\n  window_manager:\n    frame_attr: {fg: blue}\n    dim: false\n",
			want: configChangeSummary{
				inEffect:        []string{"browser.window_manager.frame_attr"},
				workspaceReload: []string{"browser.window_manager.dim"},
			},
		},
		{
			name: "a table with keys in one group is named",
			old:  "browser:\n  window_manager:\n    frame_attr: {fg: red}\n",
			cur: "browser:\n  window_manager:\n    frame_attr: {fg: blue}\n" +
				"    focus_frame_charset: {topleft: x}\n",
			want: configChangeSummary{inEffect: []string{"browser.window_manager"}},
		},
		{
			name: "keys whose names differ from their section",
			old:  "editor:\n  status_bar:\n    layout: a\n",
			cur: "editor:\n  status_bar:\n    layout: b\ngui:\n  sound_volume: 0.5\n" +
				"command:\n  frame_charset: {topleft: x}\n",
			want: configChangeSummary{
				inEffect: []string{"command.frame_charset", "editor.status_bar", "gui.sound_volume"},
			},
		},
		{
			name: "keys a workspace reads when it opens",
			old:  "editor:\n  mode: vim\nbrowser:\n  window_manager:\n    dim: true\n",
			cur:  "editor:\n  mode: emacs\nbrowser:\n  window_manager:\n    dim: false\n",
			want: configChangeSummary{
				workspaceReload: []string{"browser.window_manager", "editor.mode"},
			},
		},
		{
			name: "keys only a restart reads",
			old:  "workspace:\n  home: ~\nnotifications:\n  auto_close: 5s\n",
			cur:  "workspace:\n  home: ~/src\nnotifications:\n  auto_close: 9s\nbogus: 1\n",
			want: configChangeSummary{
				restart: []string{"bogus", "notifications.auto_close", "workspace.home"},
			},
		},
		{
			name: "a mixed table deeper than two keys",
			old:  "terminal:\n  status:\n    enabled: true\n    notify: [blocked]\n",
			cur:  "terminal:\n  status:\n    enabled: false\n    notify: [done]\n",
			want: configChangeSummary{
				inEffect:        []string{"terminal.status.notify"},
				workspaceReload: []string{"terminal.status.enabled"},
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			change := ConfigChange{Old: parseYAMLMap(t, tt.old), New: parseYAMLMap(t, tt.cur)}
			assert.Equal(t, tt.want, change.summarize(HUDLivePaths))
		})
	}
}

func parseYAMLMap(t *testing.T, src string) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(src), &m))
	return m
}

func TestHUDLivePathsAreRestyled(t *testing.T) {
	t.Parallel()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	picture := filepath.Join(t.TempDir(), "picture.png")
	require.NoError(t, os.WriteFile(picture, buf.Bytes(), 0o644))
	const uri = "file:///nonexistent/sample.png"
	attr := map[string]any{"fg": "#010203", "bg": "#040506"}
	charset := map[string]any{"topleft": "X"}
	// focusWallpaper gives the focused window a wallpaper of its own, for
	// the samples of the keys that change it to change only what they style.
	focusWallpaper := map[string]any{
		"workspace.focus_wallpaper_background_attr": map[string]any{"bg": "#070809"},
	}

	// samples holds, by HUDLivePaths entry, a value that styles the HUD
	// differently from the default config with base. The gui keys and
	// animations.cursor are applied by the host, which tests them.
	type sample struct {
		value any
		// base holds, by dotted path, keys set with and without value,
		// for a key that styles only what they draw.
		base map[string]any
	}
	samples := map[string]sample{
		"animations.active_content_tab":                       {value: false},
		"animations.active_workspace_tab":                     {value: false},
		"animations.command_prompt":                           {value: false},
		"animations.loading_diffview":                         {value: map[string]any{"frames": "|/-"}},
		"animations.loading_workspace":                        {value: map[string]any{"shader": "rain"}},
		"animations.open_workspace":                           {value: map[string]any{"shader": "burn"}},
		"animations.pending_tab":                              {value: false},
		"animations.screensaver":                              {value: false},
		"browser.focus_tab_attr":                              {value: attr},
		"browser.focus_tab_highlight_attr":                    {value: attr},
		"browser.focus_tab_highlight_char":                    {value: "X"},
		"browser.focus_tab_highlight_graphics":                {value: map[string]any{"horizontal": uri}},
		"browser.focus_tab_icon_attr":                         {value: attr},
		"browser.frameunion_charset":                          {value: map[string]any{"top": "X"}},
		"browser.hover_tab_attr":                              {value: attr},
		"browser.non_focus_tab_attr":                          {value: attr},
		"browser.non_focus_tab_icon_attr":                     {value: attr},
		"browser.prompt.background_attr":                      {value: attr},
		"browser.prompt.clicked_attr":                         {value: attr},
		"browser.prompt.field_attr":                           {value: attr},
		"browser.prompt.focus_field_attr":                     {value: attr},
		"browser.prompt.highlight_attr":                       {value: attr},
		"browser.prompt.hover_attr":                           {value: attr},
		"browser.prompt.images":                               {value: map[string]any{"idle": map[string]any{"middle": uri}}},
		"browser.prompt.placeholder_attr":                     {value: attr},
		"browser.prompt.text_attr":                            {value: attr},
		"browser.tab_images":                                  {value: map[string]any{"focus": map[string]any{"middle": uri}}},
		"browser.tab_sounds":                                  {value: map[string]any{"hover": "info"}},
		"browser.window_manager.background_attr":              {value: attr},
		"browser.window_manager.background_graphics":          {value: map[string]any{"center": uri}},
		"browser.window_manager.close_icon":                   {value: "X"},
		"browser.window_manager.close_icon_attr":              {value: attr},
		"browser.window_manager.floating_frame_charset":       {value: charset},
		"browser.window_manager.focus_background_attr":        {value: attr},
		"browser.window_manager.focus_background_graphics":    {value: map[string]any{"center": uri}},
		"browser.window_manager.focus_floating_frame_charset": {value: charset},
		"browser.window_manager.focus_frame_attr":             {value: attr},
		"browser.window_manager.focus_frame_charset":          {value: charset},
		"browser.window_manager.focus_scroll_bar_charset":     {value: map[string]any{"middle_char": "X"}},
		"browser.window_manager.focus_window_bar_charset":     {value: map[string]any{"left": "X"}},
		"browser.window_manager.frame_attr":                   {value: attr},
		"browser.window_manager.frame_charset":                {value: charset},
		"browser.window_manager.scroll_bar_attr":              {value: attr},
		"browser.window_manager.scroll_bar_char":              {value: "X"},
		"browser.window_manager.scroll_bar_charset":           {value: map[string]any{"middle_char": "X"}},
		"browser.window_manager.scroll_bar_hover_char":        {value: "X"},
		"browser.window_manager.window_bar":                   {value: false},
		"browser.window_manager.window_bar_charset":           {value: map[string]any{"left": "X"}},
		"command.element_attr":                                {value: attr},
		"command.focus_element_attr":                          {value: attr},
		"command.frame_charset":                               {value: charset},
		"command.manual_attr":                                 {value: attr},
		"command.matched_text_attr":                           {value: attr},
		"command.separator_charset":                           {value: map[string]any{"left": "X"}},
		"command.show_manual":                                 {value: false},
		"command.show_progress_hint":                          {value: false},
		"editor.status_bar.background_attr":                   {value: attr},
		"editor.status_bar.focus":                             {value: map[string]any{"background_attr": attr}},
		"editor.status_bar.foreground_error_attr":             {value: attr},
		"editor.status_bar.layout":                            {value: "X"},
		"notifications.attr":                                  {value: attr},
		"notifications.background_attr":                       {value: attr},
		"notifications.frame_charset":                         {value: charset},
		"notifications.padding":                               {value: 7},
		"notifications.progress_bar":                          {value: false},
		"notifications.progress_format":                       {value: map[string]any{"start": "X"}},
		"program_status":                                      {value: map[string]any{"marker": "X"}},
		"terminal.bell":                                       {value: "info"},
		"terminal.status.notify":                              {value: []any{"working"}},
		"terminal.status.notify_interval":                     {value: "17s"},
		"workspace.focus_tab_highlight_char":                  {value: "X"},
		"workspace.focus_tab_highlight_graphics":              {value: map[string]any{"horizontal": uri}},
		"workspace.focus_wallpaper_ascii":                     {value: "X", base: focusWallpaper},
		"workspace.focus_wallpaper_attr": {value: attr,
			base: map[string]any{"workspace.focus_wallpaper_ascii": "X"}},
		"workspace.focus_wallpaper_background_attr": {value: attr, base: map[string]any{
			"workspace.focus_wallpaper_density_characters": " X",
		}},
		"workspace.focus_wallpaper_density_characters": {value: " X",
			base: map[string]any{"workspace.focus_wallpaper_image_ascii": picture}},
		"workspace.focus_wallpaper_image":       {value: picture, base: focusWallpaper},
		"workspace.focus_wallpaper_image_ascii": {value: picture, base: focusWallpaper},
		"workspace.focus_wallpaper_script":      {value: "echo X", base: focusWallpaper},
		"workspace.focus_wallpaper_shader":      {value: "plasma", base: focusWallpaper},
		"workspace.tab_images":                  {value: map[string]any{"focus": map[string]any{"middle": uri}}},
		"workspace.tab_sounds":                  {value: map[string]any{"hover": "info"}},
		"workspace.wallpaper":                   {value: "X"},
		"workspace.wallpaper_ascii":             {value: "X"},
		"workspace.wallpaper_attr": {value: attr,
			base: map[string]any{"workspace.wallpaper_ascii": "X"}},
		"workspace.wallpaper_background_attr": {value: attr},
		"workspace.wallpaper_density_characters": {value: " X",
			base: map[string]any{"workspace.wallpaper_image_ascii": picture}},
		"workspace.wallpaper_image":       {value: picture},
		"workspace.wallpaper_image_ascii": {value: picture},
		"workspace.wallpaper_script":      {value: "echo X"},
		"workspace.wallpaper_shader":      {value: "plasma"},
	}

	defaults, err := decodeStarlarkConfig(starlarkConfigSource{
		src:      readRuneStar(t),
		filename: "rune.star",
		params:   map[string]any{"mode": "modal", "tui": false},
	})
	require.NoError(t, err)
	scripts := ansiart.NewScripts(func(context.Context, string) ([]byte, error) {
		return []byte("art"), nil
	}, nil, nil)
	style := func(t *testing.T, cfg map[string]any) drawnHUDStyle {
		c := ideConfig{cfg: cfg, errors: map[string]error{}, wallpaperScripts: scripts}
		s := drawHUDStyle(c.hudStyle())
		s.animations = c.ideAnimations()
		require.Empty(t, c.errors)
		return s
	}
	require.Equal(t, style(t, defaults), style(t, defaults),
		"the default style must compare equal to itself")

	for _, path := range HUDLivePaths {
		name := strings.Join(path, ".")
		if path[0] == "gui" || name == "animations.cursor" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sample, ok := samples[name]
			require.True(t, ok, "add a sample value for %s", name)
			base := defaults
			for key, value := range sample.base {
				base = withConfigAt(base, strings.Split(key, "."), value)
			}
			assert.NotEqual(t, style(t, base), style(t, withConfigAt(base, path, sample.value)),
				"a HUD reload must apply %s", name)
		})
	}
}

// drawnHUDStyle is what a hudStyle applies: of its browser style, what
// Restyled copies, and its wallpapers drawn, as the funcs that make them
// never compare equal, with the IDE's animations of the same config.
type drawnHUDStyle struct {
	hudStyle
	browser                   browser.Config
	wallpaper, focusWallpaper string
	animations                ideAnimations
}

func drawHUDStyle(s hudStyle) drawnHUDStyle {
	d := drawnHUDStyle{
		browser:   browser.Config{}.Restyled(s.browser),
		wallpaper: drawWallpaper(s.browser.Wallpaper),
	}
	if focus := s.browser.Wallpaper.Focus; focus != nil {
		d.focusWallpaper = drawWallpaper(*focus)
	}
	d.browser.Wallpaper = browser.Wallpaper{}
	d.hudStyle = s
	d.hudStyle.browser = browser.Style{}
	d.pendingTab.OnError = nil // The reporting closure is not part of the appearance.
	if kage := d.pendingTabReveal.kage; kage != nil {
		appearance := *kage
		appearance.onError = nil
		d.pendingTabReveal.kage = &appearance
	}
	return d
}

// drawWallpaper describes the component w makes, its background and the
// cells it draws.
func drawWallpaper(w browser.Wallpaper) string {
	comp := w.NewComponent()
	defer func() { _ = comp.Close() }()
	comp.Resize(8, 4)
	buf := cell.NewBufferWriter(context.Background(), 8, 4)
	comp.Draw(buf)
	// browser.NopCloser hides the component it wraps.
	var inner any = comp
	if v := reflect.ValueOf(comp); v.Kind() == reflect.Struct && v.NumField() == 1 &&
		v.Type().Field(0).Anonymous && v.Field(0).CanInterface() {
		inner = v.Field(0).Interface()
	}
	return fmt.Sprintf("%T %v %v", inner, w.BackgroundAttr, buf.RawCells())
}

// withConfigAt returns a copy of cfg with value at path, sharing with
// cfg the tables off path.
func withConfigAt(cfg map[string]any, path []string, value any) map[string]any {
	ret := maps.Clone(cfg)
	if ret == nil {
		ret = make(map[string]any)
	}
	if len(path) == 1 {
		ret[path[0]] = value
		return ret
	}
	sub, _ := ret[path[0]].(map[string]any)
	ret[path[0]] = withConfigAt(sub, slices.Clip(path[1:]), value)
	return ret
}
