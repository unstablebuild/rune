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
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"gopkg.in/yaml.v3"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/ansiart"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/component/gshader/kageshader"
	"unstable.build/rune/internal/component/imagecomp"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/notifications"
	"unstable.build/rune/internal/component/template"
	"unstable.build/rune/internal/handler"
	"unstable.build/rune/internal/handler/command"
	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/handler/search"
	"unstable.build/rune/internal/ide/ideacp"
	"unstable.build/rune/internal/ide/idedebug"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/idelsp"
	"unstable.build/rune/internal/ide/idestatus"
	"unstable.build/rune/internal/ide/plugin"
	"unstable.build/rune/internal/ide/syntax"
	"unstable.build/rune/internal/llm/llmsearch"
	"unstable.build/rune/internal/sounds"
	"unstable.build/rune/internal/term/programstatus"
	"unstable.build/rune/internal/term/vte"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/standard"
)

var sampleConfig = `
extensions:
    fuzzy_search:
        path: "/path/extension_fuzzy_search"
        config:
            file:
                command: ag -g ""

log_path: "/tmp/debug.log"
log_level: "trace"
clipboard: memory
default_attr:
    bg: yellow
    fg: "#f2f2f2"

editor:
    ruler: 72
    auto_pair: true
    auto_save: true
    status_bar:
        enabled: true
        background_attr:
            bg: maroon
        layout: '█{{ .Status | bg "red" | fg "black" | bold }}█▓▒░  {{ .Filepath }}   {{ .GitShortRef }}   {{ .GitDiffAdd | fg "green" }}   {{ .GitDiffDel | fg "red" }} {{ .ShiftRight }}{{ .CursorColumn }}:{{ .CursorLine }}  {{ .TotalLines }} lines  {{ .Language | bold }}  '
    aux_bar:
        enabled: true
        icons: true
        folds: true
        lines: relative
        highlight_cursor: false
        git: all
        git_del_inline_attr:
            fg: maroon
            flags: bold
        git_add_inline_attr:
            fg: green
            flags: bold
        git_del_locations_attr:
            bg: maroon
            flags: dim
        git_add_locations_attr:
            bg: green
            flags: dim
        line_number_attr:
            fg: gray
            bg: default
        highlight_cursor_attr:
            fg: white
            bg: gray
            flags: bold
    mode: modal
    modal:
        attr:
            bg: yellow
            fg: "#f2f2f2"
        search_attr:
            bg: red
            fg: "#f0f0f0"
        message_bar:
            attr:
                bg: navy
                fg: silver
            layout: '▓▒░ {{ .Message | bg "navy" | fg "silver" | italic }} '
        debug: true
        wrap: true
    standard:
        attr:
            bg: green
            fg: "#f9f9f9"
        search_attr:
            bg: red
            fg: "#f1f1f1"
        wrap: false
    emacs:
        attr:
            bg: blue
            fg: "#f8f8f8"
        message_bar:
            attr:
                bg: teal
                fg: white
            layout: ' {{ .Message | bg "red" | fg "white" | bold }} █▓▒░'
        search_attr:
            bg: maroon
            fg: "#f7f7f7"
    virtual:
        shell: bash
        editor: vim
        attr:
            bg: red
            fg: "#f0f0f0"
        selection_attr:
            bg: green
            fg: "#f3f3f3"
    autoindent: false
    comments:
        go:
            line:
                - "//"
            block:
                - "/*"
                - "*/"
    highlights:
        function:
            fg: green
            bg: yellow

input_mode:
  - mouse
  - esc

lsp:
    icons:
        error: E
        warning: W
        information: I
        hint: H
        inline: '>'
        escape: '^'
        bounds: B
        nilcheck: '0'
        compiler: C
    diagnostics_attrs:
        error: {fg: black, bg: maroon}
        warning: {fg: black, bg: olive, flags: bold}

command:
  show_manual: false
  aliases:
    cherry: bomb
    todo:
      - e file:///tmp/todo.md
      - jenesaisquoi
    error: 1
    parcels:
      commands:
        - Somethinggreater
        - NowIcaresomemore
        - Comingback
      completer: files
    daynight:
      commands: ram
      completer:
        - a
        - B
    dtmf:
      commands: ram
      completer: '! hello'
    editmix:
      commands: e
      completer:
        - '{history}'
        - '{file}'
    static_with_hist:
      commands: m
      completer:
        - '{history}'
        - a
        - B
    bad:
      commands: x
      completer:
        - '{nope}'
  manual_attr:
    fg: black
    bg: yellow
    flags: bold
  key_bindings:
    f: searchfile
    l: searchtext
    <c-x>: closeDoors
    <c-x><c-p>: openAllDoors
    f<c-p>: openDoors small
    <c-x>9:
      - openDoors 1
      - large 2
    <c-x>p:
      - invalid A
      - smtg:
        - else
    <-x>f: invalidMapping

notifications:
    auto_close: 1s
    padding: 1
    progress_bar: false
    progress_format:
        start: "{"
        current: "-"
        current_tip: ">"
        remain: "_"
        end: "}"
    attr:
        bg: red
        fg: "#f0f0f0"
    background_attr:
        bg: red
        fg: "#f0f0f0"
    frame_charset:
        horizontalbottom: '━'
        horizontaltop: '━'
        verticalleft: '┃'
        verticalright: '┃'
        topleft: '┏'
        topright: '┓'
        bottomleft: '┗'
        bottomright: '┛'
browser:
    workspace_bar: false
    tab_name_separator: 'XX'
    tabspaces: 4
    icons:
        default: x
        terminal: '&'
        console: '8'
        .go: $
        .py: 1 # ignored
    prompt:
        width: 20
        height: 10
        text_attr:
            fg: teal
        highlight_attr:
            bg: red
            fg: "#f0f0f0"
        hover_attr:
            bg: silver
            fg: navy
        clicked_attr:
            bg: purple
            fg: white
        field_attr:
            bg: navy
        focus_field_attr:
            bg: blue
            fg: white
        placeholder_attr:
            fg: silver
            flags: italic
    window_manager:
        frame: true
        dim: false
        frame_attr:
            fg: red
        frame_charset:
            horizontalbottom: '━'
            horizontaltop: '━'
            verticalleft: '┃'
            verticalright: '┃'
            topleft: '┏'
            topright: '┓'
            bottomleft: '┗'
            bottomright: '┛'
            graphics:
                topleft: 'file:///frames/tl.png'
                horizontaltop: 'https://example.com/top.png'
        scroll_bar_attr:
            fg: "#f0f0f0"
        scroll_bar_charset:
            top_char: '▲'
            middle_char: '|'
            hover_middle_char: 'X'
            graphics:
                mode: overlay
                middle_char: 'file:///frames/bar.png'
        window_bar: true
        window_bar_charset:
            left: '▓'
            horizontal: '▒'
            right: '░'
        close_icon: 'x'
        close_icon_attr:
            fg: yellow
    frameunion_charset:
        left: '┣'
        right: '┫'
        top: '┫'
        bottom: '┫'
    message_bar_attr:
        fg: white
        bg: teal
    focus_tab_attr:
        fg: "#f0f0f0"
    non_focus_tab_attr:
        fg: white

workspace:
    auto_restore: false
    wallpaper_ascii: abc
    wallpaper_attr:
        fg: yellow
        bg: white
    wallpaper_background_attr:
        bg: white

terminal:
    plugin:
        bar_align_bottom: true
        bar_layout: ' {{ .StatusIcon | bg "gray" | fg "white" }} █▓▒░{{ .AlignCenter}}{{ .Command | fg "white" | bold }}{{ .AlignRight }}  ░▒▓█ {{ .Elapsed | fg "white" | bg "gray" }} '
        status_error_icon: "X"
        status_error_attr:
            fg: yellow
        status_success_icon: "$"
        status_success_attr:
            fg: blue
        animation: "ABC"
        bar_background_attr:
            bg: gray
    shell: sh
    max_lines: 999
    bell_trigger: "\x07"
    bell: info
    modal: true
    dynamic_tab_name: true
    initial_reservoir: 0
    clipboard:
        write: false
        read: true
    attr:
        fg: white
        bg: yellow
    selection_attr:
        fg: green
        bg: teal
    needs_attention_attr:
        fg: red
        flags:
          - blink
    status:
        enabled: true
        spinner: "abc"
        spinner_fps: 4
        icons:
            permission: "P"
            question: "Q"
            auth: "A"
            done: "D"
            error: "E"
        content_tab:
            progress: true
            idle_icon_attr:
                fg: green
            working_icon_attr:
                fg: teal
            working_done_attr:
                fg: lime
            blocked_attr:
                fg: olive
            blocked_icon_attr:
                fg: maroon
            done_attr:
                fg: navy
            done_icon_attr:
                fg: purple
            error_attr:
                fg: fuchsia
            error_icon_attr:
                fg: aqua
        workspace_tab:
            working_done_attr:
                fg: blue
            blocked_attr:
                fg: white
            error_icon_attr:
                fg: black
        notify:
          - blocked
          - error
        notify_interval: 5s
program_status:
    sounds:
        done: ""
        working: info
`

func assertDefaultConfig(t *testing.T, cfg *ideConfig) {
	assert.Len(t, cfg.extensions(), 0)
	assert.Equal(t, 4, cfg.editorTabspaces())
	assert.NotNil(t, cfg.wallpaper())
	defWmConfig := handler.DefaultWindowManagerConfig()
	defWmConfig.FocusFrameAttr = defWmConfig.FrameAttr
	defWmConfig.FocusFrameCharSet = defWmConfig.FrameCharSet
	assert.Equal(t, defWmConfig, cfg.windowManagerConfig())
	assert.Equal(t, "", cfg.logOutputPath())
	level, slogLevel := cfg.logLevel()
	assert.Equal(t, logrus.ErrorLevel, level)
	assert.Equal(t, slog.LevelError, slogLevel)
	assert.Equal(t, term.InputCurrent, cfg.inputMode())
	assert.Equal(t, component.DefaultFrameUnionCharSet(), cfg.frameUnionCharset())
	assert.True(t, cfg.frameUnion())
	assert.Equal(t, text.DefaultConfig().Icons, cfg.icons())
	assert.Equal(t, idelsp.DefaultIconSet(), cfg.lspIcons())
	assert.Equal(t, idelsp.DefaultAttrSet(), cfg.lspDiagnosticsAttrs())

	assert.Equal(t, workspaceBarKindNumbers, cfg.workspaceBarKind())

	auxBar := cfg.auxiliaryBarEnabled()
	assert.False(t, auxBar)

	folds := cfg.auxiliaryBarFolds()
	assert.False(t, folds)

	git := cfg.auxiliaryBarGit()
	assert.False(t, git)

	gitIcons := cfg.gitIconsEnabled()
	assert.False(t, gitIcons)

	iconsBar := cfg.iconsBarEnabled()
	assert.False(t, iconsBar)

	statusBar := cfg.statusBarEnabled()
	assert.True(t, statusBar)

	enabled, absolute := cfg.auxiliaryBarLines()
	assert.True(t, enabled)
	assert.True(t, absolute)

	cursor := cfg.auxiliaryBarHighlightCursor()
	assert.True(t, cursor)

	actualNotifications := cfg.notificationsConfig()
	expectedNotifications := defaultNotificationsConfig()
	setNotificationsColor(&expectedNotifications.Style)
	assert.NotNil(t, actualNotifications.Interrupter)
	actualNotifications.Interrupter = nil
	expectedNotifications.Interrupter = nil
	assert.Equal(t, expectedNotifications, actualNotifications)

	assert.Equal(t, browser.DefaultConfig().FocusTabAttr, cfg.focusTabAttr())
	assert.Equal(t, browser.DefaultConfig().NonFocusTabAttr, cfg.nonFocusTabAttr())
	assert.Equal(t, term.Attributes{}, cfg.wallpaperStyleAttr("", "wallpaper_attr"))
	assert.Equal(t, term.Attributes{}, cfg.wallpaperStyleAttr("", "wallpaper_background_attr"))
	selectAttr := term.Attributes{Attrs: term.AttrReverse}

	reservoir := cfg.initialTerminalCapacity()
	assert.Equal(t, 1, reservoir)

	barConfig := cfg.pluginBarConfig()
	expectedBarConfig := plugin.DefaultBarConfig()
	assert.Equal(t, expectedBarConfig, barConfig)

	vteConfig := cfg.terminalConfig()
	assert.NotNil(t, vteConfig.Sounds)
	assert.NotNil(t, vteConfig.ScheduleNextTick)
	vteConfig.ScheduleNextTick = nil
	vteConfig.Sounds = nil
	assert.Equal(t, sounds.Warning, *vteConfig.BellSound.Load())
	vteConfig.BellSound = nil
	assertTerminalSearchConfig(t, &vteConfig, cfg.standardResultAttr(), selectAttr)
	assert.Equal(t, vte.Config{
		Clipboard:                cfg.clipboard(),
		ClipboardAccess:          vte.ClipboardAccess{Write: true},
		SelectionAttributes:      selectAttr,
		NeedsAttentionAttributes: term.Attributes{Attrs: term.AttrBlink},
		Modal:                    true,
		ClipboardRegister:        clipboard.DefaultRegisterID,
		MaxLines:                 10_000,
		MinWidth:                 defaultMinWidth,
	}, vteConfig)
	assert.True(t, cfg.tabStatusEnabled())
	assert.Equal(t, browser.DefaultTabStatusConfig(), cfg.tabStatusConfig())
	assert.Equal(t, idestatus.DefaultNotifyConfig(), cfg.tabStatusNotifyConfig())
	assert.Equal(t, command.DefaultConfig().ShowManual, cfg.commandOverlayShowManual())
	assert.Equal(t, command.DefaultConfig().ManualAttr, cfg.commandOverlayManualAttr())
	assert.Zero(t, cfg.defaultAttr())

	assert.Equal(t, term.Attributes{Fg: term.ColorBlack, Bg: term.ColorYellow},
		cfg.standardResultAttr())
	assert.Equal(t, term.Attributes{}, cfg.standardAttr())
	assert.Equal(t, cfg.standardResultAttr(), cfg.emacsResultAttr())
	assert.Equal(t, term.Attributes{}, cfg.emacsMessageBarAttr())
	assert.Equal(t, term.Attributes{}, cfg.vimMessageBarAttr())
	assert.Equal(t, cfg.standardAttr(), cfg.emacsAttr())
	assert.Equal(t, term.Attributes{}, cfg.vimAttr())
	assert.True(t, cfg.autoRestore())
	assert.Equal(t, "  ", cfg.tabNameSeparator())
	assert.Equal(t, 90, cfg.editorRuler())
	assert.False(t, cfg.editorAutoPair())
	assert.False(t, cfg.editorAutoSave())

	expectedSyntaxConfig := syntax.DefaultConfig()
	syntaxConfig := cfg.syntaxConfig()
	assert.NotNil(t, syntaxConfig.ScheduleNextTick)
	syntaxConfig.ScheduleNextTick = nil
	expectedSyntaxConfig.ScheduleNextTick = nil
	assert.Equal(t, expectedSyntaxConfig, syntaxConfig)
	assert.Empty(t, cfg.editorComments())

	assert.Equal(t, "vim", cfg.editorMode())
	os.Setenv("SHELL", "fish")
}

func TestConfigDefault(t *testing.T) {
	ret := new(ideConfig)
	initDefaultConfig(ret, nil,
		sounds.Silent, term.ScheduleNextTick, "")
	assertDefaultConfig(t, ret)
}

func TestTabStatusConfigProgress(t *testing.T) {
	for _, key := range []string{"content_tab", "workspace_tab"} {
		for _, tc := range []struct {
			name    string
			status  map[string]any
			want    bool
			wantErr bool
		}{
			{name: "no status config"},
			{name: "missing", status: map[string]any{}},
			{name: "missing progress", status: map[string]any{key: map[string]any{}}},
			{name: "top level is ignored", status: map[string]any{"progress": true}},
			{name: "disabled", status: map[string]any{key: map[string]any{"progress": false}}},
			{name: "enabled", status: map[string]any{key: map[string]any{"progress": true}}, want: true},
			{name: "invalid", status: map[string]any{key: map[string]any{"progress": "true"}}, wantErr: true},
		} {
			t.Run(key+"/"+tc.name, func(t *testing.T) {
				cfg := ideConfig{cfg: map[string]any{}, errors: map[string]error{}}
				if tc.status != nil {
					cfg.cfg["terminal"] = map[string]any{"status": tc.status}
				}
				got := cfg.tabStatusConfig()
				style, other := got.ContentTab, got.WorkspaceTab
				if key == "workspace_tab" {
					style, other = other, style
				}
				assert.Equal(t, tc.want, style.Progress)
				assert.False(t, other.Progress, "progress is set per kind of tab")
				assert.True(t, cfg.tabStatusEnabled())
				if tc.wantErr {
					assert.Error(t, cfg.errors["terminal.status."+key+".progress"])
				} else {
					assert.Empty(t, cfg.errors)
				}
			})
		}
	}
}

func TestStatusInboxStyle(t *testing.T) {
	def := idestatus.DefaultInboxStyle()
	attrKeys := []string{
		"marker_attr", "selected_attr", "hover_attr", "workspace_attr", "workspace_highlight_attr",
		"progress_attr", "progress_done_attr", "progress_remaining_attr", "progress_remaining_selected_attr",
		"progress_label_attr", "more_below_attr", "sidebar_attr", "placeholder_attr",
	}
	invalid := map[string]any{"marker": true, "progress_bar": true, "more_below": true, "sidebar_margin": 1}
	wantInvalid := []string{
		"program_status.marker", "program_status.progress_bar", "program_status.more_below",
		"program_status.sidebar_margin",
	}
	for _, key := range attrKeys {
		invalid[key] = "gray"
		wantInvalid = append(wantInvalid, "program_status."+key)
	}
	for _, tc := range []struct {
		name    string
		cfg     map[string]any
		want    idestatus.InboxStyle
		wantErr []string
	}{
		{name: "defaults", cfg: map[string]any{}, want: def},
		{
			name: "the marker takes the color of the focused tab marker",
			cfg: map[string]any{"browser": map[string]any{
				"focus_tab_highlight_attr": map[string]any{"fg": "red", "bg": "navy"},
			}},
			want: func() idestatus.InboxStyle {
				s := def
				s.MarkerAttr = term.Attributes{Fg: term.ColorRed}
				return s
			}(),
		},
		{
			name: "the marker keeps what it does not set of the focused tab marker",
			cfg: map[string]any{
				"browser":        map[string]any{"focus_tab_highlight_attr": map[string]any{"fg": "red"}},
				"program_status": map[string]any{"marker_attr": map[string]any{"bg": "navy"}},
			},
			want: func() idestatus.InboxStyle {
				s := def
				s.MarkerAttr = term.Attributes{Fg: term.ColorRed, Bg: term.ColorNavy}
				return s
			}(),
		},
		{
			name: "configured",
			cfg: map[string]any{"program_status": map[string]any{
				"marker":                           "┃",
				"marker_attr":                      map[string]any{"fg": "purple", "bg": "red"},
				"selected_attr":                    map[string]any{"bg": "navy"},
				"hover_attr":                       map[string]any{"bg": "teal"},
				"workspace_attr":                   map[string]any{"fg": "blue"},
				"workspace_highlight_attr":         map[string]any{"fg": "black"},
				"progress_bar":                     "╢░_╟",
				"progress_attr":                    map[string]any{"bg": "maroon"},
				"progress_done_attr":               map[string]any{"fg": "lime"},
				"progress_remaining_attr":          map[string]any{"fg": "silver"},
				"progress_remaining_selected_attr": map[string]any{"fg": "white"},
				"progress_label_attr":              map[string]any{"fg": "aqua"},
				"more_below":                       "↓",
				"more_below_attr":                  map[string]any{"fg": "yellow"},
				"sidebar_attr":                     map[string]any{"fg": "white", "bg": "olive"},
				"sidebar_margin":                   map[string]any{"top": 2, "left": 3, "bottom": 1, "right": 4},
				"placeholder_attr":                 map[string]any{"fg": "fuchsia"},
			}},
			want: func() idestatus.InboxStyle {
				s := def
				s.Marker = '┃'
				s.MarkerAttr = term.Attributes{Fg: term.ColorPurple, Bg: term.ColorRed}
				s.SelectedAttr = term.Attributes{Bg: term.ColorNavy}
				s.HoverAttr = term.Attributes{Bg: term.ColorTeal}
				s.WorkspaceAttr = term.Attributes{Fg: term.ColorBlue}
				s.WorkspaceHighlightAttr = term.Attributes{Fg: term.ColorBlack}
				s.ProgressBar = component.ProgressBarCharSet{Left: '╢', Filled: '░', Empty: '_', Right: '╟'}
				s.ProgressAttr = term.Attributes{Bg: term.ColorMaroon}
				s.ProgressDoneAttr = term.Attributes{Fg: term.ColorLime}
				s.ProgressRemainingAttr = term.Attributes{Fg: term.ColorSilver}
				s.ProgressRemainingSelectedAttr = term.Attributes{Fg: term.ColorWhite}
				s.ProgressLabelAttr = term.Attributes{Fg: term.ColorAqua}
				s.MoreBelow = '↓'
				s.MoreBelowAttr = term.Attributes{Fg: term.ColorYellow}
				s.SidebarAttr = term.Attributes{Fg: term.ColorWhite, Bg: term.ColorOlive}
				s.SidebarMargin = idestatus.Margin{Top: 2, Left: 3, Bottom: 1, Right: 4}
				s.PlaceholderAttr = term.Attributes{Fg: term.ColorFuchsia}
				return s
			}(),
		},
		{
			name: "a margin keeps the default sides it leaves out",
			cfg:  map[string]any{"program_status": map[string]any{"sidebar_margin": map[string]any{"top": 5}}},
			want: func() idestatus.InboxStyle {
				s := def
				s.SidebarMargin.Top = 5
				return s
			}(),
		},
		{
			name: "invalid sides of the margin keep their defaults",
			cfg: map[string]any{"program_status": map[string]any{"sidebar_margin": map[string]any{
				"right": -1, "left": "wide", "bottom": 2,
			}}},
			want: func() idestatus.InboxStyle {
				s := def
				s.SidebarMargin.Bottom = 2
				return s
			}(),
			wantErr: []string{"program_status.sidebar_margin.left", "program_status.sidebar_margin.right"},
		},
		{
			name: "the same character all along the bar",
			cfg:  map[string]any{"program_status": map[string]any{"progress_bar": "━━━━"}},
			want: func() idestatus.InboxStyle {
				s := def
				s.ProgressBar = component.ProgressBarCharSet{Left: '━', Filled: '━', Empty: '━', Right: '━'}
				return s
			}(),
		},
		{
			name:    "invalid",
			cfg:     map[string]any{"program_status": invalid},
			want:    def,
			wantErr: wantInvalid,
		},
		{
			name:    "a progress bar short of a character",
			cfg:     map[string]any{"program_status": map[string]any{"progress_bar": "╢░╟"}},
			want:    def,
			wantErr: []string{"program_status.progress_bar"},
		},
		{
			name:    "a progress bar of wide characters",
			cfg:     map[string]any{"program_status": map[string]any{"progress_bar": "界界界界"}},
			want:    def,
			wantErr: []string{"program_status.progress_bar"},
		},
		{
			name: "images",
			cfg: map[string]any{"program_status": map[string]any{
				"images": map[string]any{
					"idle":     map[string]any{"middle": "file:///inbox/idle.png"},
					"selected": map[string]any{"left": "file:///inbox/l.png", "right": "file:///inbox/r.png"},
					"hover":    map[string]any{"middle": "file:///inbox/hover.png"},
					"outset":   map[string]any{"top": 1, "bottom": 2, "sides": 1},
				},
				"marker_graphics": map[string]any{
					"top": "file:///marker/t.png", "vertical": "file:///marker/v.png", "bottom": "file:///marker/b.png",
				},
				"progress_bar_graphics": map[string]any{
					"left": "file:///bar/l.png", "filled": "file:///bar/f.png",
					"empty": "file:///bar/e.png", "right": "file:///bar/r.png",
				},
			}},
			want: func() idestatus.InboxStyle {
				s := def
				s.Images = browser.PromptImages{
					Idle:     browser.PromptButtonImage{Middle: "file:///inbox/idle.png"},
					Selected: browser.PromptButtonImage{Left: "file:///inbox/l.png", Right: "file:///inbox/r.png"},
					Hover:    browser.PromptButtonImage{Middle: "file:///inbox/hover.png"},
					Outset:   component.ButtonOutset{Top: 1, Bottom: 2, Sides: 1},
				}
				s.MarkerGraphics = tcomponent.LineGraphics{
					Start: "file:///marker/t.png", Middle: "file:///marker/v.png", End: "file:///marker/b.png",
				}
				s.ProgressBarGraphics = idestatus.ProgressBarGraphics{
					Left: "file:///bar/l.png", Filled: "file:///bar/f.png",
					Empty: "file:///bar/e.png", Right: "file:///bar/r.png",
				}
				return s
			}(),
		},
		{
			name: "only selected item images",
			cfg: map[string]any{"program_status": map[string]any{"images": map[string]any{
				"selected": map[string]any{"middle": "file:///inbox/selected.png"},
			}}},
			want: func() idestatus.InboxStyle {
				s := def
				s.Images = browser.PromptImages{
					Selected: browser.PromptButtonImage{Middle: "file:///inbox/selected.png"},
				}
				return s
			}(),
		},
		{
			name: "invalid images draw none of their kind",
			cfg: map[string]any{"program_status": map[string]any{
				"images":                map[string]any{"idle": map[string]any{"middle": "ftp://example.com/idle.png"}},
				"marker_graphics":       map[string]any{"vertical": "ftp://example.com/v.png"},
				"progress_bar_graphics": map[string]any{"filled": "ftp://example.com/f.png"},
			}},
			want: def,
			wantErr: []string{
				"program_status.images", "program_status.marker_graphics",
				"program_status.progress_bar_graphics",
			},
		},
		{
			name: "a focus block over the style",
			cfg: map[string]any{"program_status": map[string]any{
				"selected_attr": map[string]any{"bg": "navy"},
				"sidebar_attr":  map[string]any{"bg": "olive"},
				"images": map[string]any{
					"idle":     map[string]any{"middle": "file:///inbox/idle.png"},
					"selected": map[string]any{"middle": "file:///inbox/selected.png"},
				},
				"focus": map[string]any{
					"selected_attr": map[string]any{"bg": "blue"},
					"sidebar_attr":  map[string]any{"bg": "green"},
					"images": map[string]any{
						"selected": map[string]any{"middle": "file:///inbox/focus.png"},
					},
				},
			}},
			want: func() idestatus.InboxStyle {
				s := def
				s.SelectedAttr = term.Attributes{Bg: term.ColorNavy}
				s.SidebarAttr = term.Attributes{Bg: term.ColorOlive}
				s.Images = browser.PromptImages{
					Idle:     browser.PromptButtonImage{Middle: "file:///inbox/idle.png"},
					Selected: browser.PromptButtonImage{Middle: "file:///inbox/selected.png"},
				}
				focus := s
				focus.SelectedAttr = term.Attributes{Bg: term.ColorBlue}
				focus.SidebarAttr = term.Attributes{Bg: term.ColorGreen}
				focus.Images.Selected = browser.PromptButtonImage{Middle: "file:///inbox/focus.png"}
				s.Focus = &focus
				return s
			}(),
		},
		{
			name: "an invalid focus block entry",
			cfg: map[string]any{"program_status": map[string]any{
				"focus": map[string]any{"marker": true},
			}},
			want: func() idestatus.InboxStyle {
				s := def
				focus := def
				s.Focus = &focus
				return s
			}(),
			wantErr: []string{"program_status.focus.marker"},
		},
		{
			name:    "a focus block that isn't a table",
			cfg:     map[string]any{"program_status": map[string]any{"focus": "blue"}},
			want:    def,
			wantErr: []string{"program_status.focus"},
		},
		{
			name: "shaders draw the focus without a block",
			cfg: map[string]any{"program_status": map[string]any{
				"images":          map[string]any{"shader": "file:///inbox/item.kage"},
				"marker_graphics": map[string]any{"vertical": "file:///marker/v.kage"},
			}},
			want: func() idestatus.InboxStyle {
				s := def
				s.Images = browser.PromptImages{
					Idle:     browser.PromptButtonImage{Whole: "file:///inbox/item.kage"},
					Selected: browser.PromptButtonImage{Whole: "file:///inbox/item.kage#Selected=1"},
					Hover:    browser.PromptButtonImage{Whole: "file:///inbox/item.kage#Hovered=1"},
				}
				s.MarkerGraphics = tcomponent.LineGraphics{Middle: "file:///marker/v.kage"}
				focus := s
				focus.Images = browser.PromptImages{
					Idle:     browser.PromptButtonImage{Whole: "file:///inbox/item.kage#Focused=1"},
					Selected: browser.PromptButtonImage{Whole: "file:///inbox/item.kage#Focused=1&Selected=1"},
					Hover:    browser.PromptButtonImage{Whole: "file:///inbox/item.kage#Focused=1&Hovered=1"},
				}
				focus.MarkerGraphics = tcomponent.LineGraphics{Middle: "file:///marker/v.kage#Focused=1"}
				s.Focus = &focus
				return s
			}(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ideConfig{cfg: tc.cfg, errors: map[string]error{}}
			assert.Equal(t, tc.want, cfg.statusInboxStyle())
			assert.ElementsMatch(t, tc.wantErr, slices.Collect(maps.Keys(cfg.errors)))
		})
	}
}

func TestTabStatusConfigIgnoresPluginIcons(t *testing.T) {
	m, err := decodeConfig(strings.NewReader(`
terminal:
    plugin:
        status_error_icon: "X"
        status_success_icon: "$"
`))
	require.NoError(t, err)
	var cfg ideConfig
	initConfig(&cfg, m, nil, sounds.Silent, term.ScheduleNextTick, "")
	def := browser.DefaultTabStatusConfig()
	got := cfg.tabStatusConfig()
	assert.Equal(t, def.DoneIcon, got.DoneIcon)
	assert.Equal(t, def.ErrorIcon, got.ErrorIcon)
}

// assertTerminalSearchConfig pins the terminal's scrollback search and
// clears it, so callers can compare the rest of the config as a literal.
func assertTerminalSearchConfig(t *testing.T, cfg *vte.Config, match, current term.Attributes) {
	t.Helper()
	search := cfg.Search
	cfg.Search = vte.SearchConfig{}
	assert.NotNil(t, search.Editor, "search is enabled")
	assert.Nil(t, search.WindowManager, "the terminal draws the box itself")
	assert.Equal(t, term.KeyComb{Mod: term.ModMeta, Ch: 'f'}, search.FindKey)
	assert.Zero(t, search.ReplaceKey, "terminals cannot replace")
	assert.Equal(t, match, search.MatchAttr)
	assert.Equal(t, current, search.CurrentMatchAttr)
}

func TestStandardSearchConfigDefaults(t *testing.T) {
	cfg := &ideConfig{errors: map[string]error{}}
	wm := currentWorkspaceWindowManager{}

	actual := cfg.standardSearchConfig(wm)

	assert.Equal(t, wm, actual.WindowManager)
	assert.Equal(t, term.KeyComb{Mod: term.ModMeta, Ch: 'f'}, actual.FindKey)
	assert.Equal(t, term.KeyComb{Mod: term.ModMeta, Ch: 'r'}, actual.ReplaceKey)
	assert.Equal(t, term.Attributes{}, actual.Attr)
	assert.Equal(t, actual.Attr, actual.InputAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorGray}, actual.PlaceholderAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorGray}, actual.FrameAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorSilver}, actual.FocusFrameAttr)
	assert.Equal(t, term.Attributes{Bg: term.ColorGray}, actual.ButtonAttr)
	assert.Equal(t, term.Attributes{Bg: term.ColorBlue}, actual.ButtonHoverAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorBlack, Bg: term.ColorYellow}, actual.MatchAttr)
	assert.Equal(t, actual.Attr, actual.CurrentMatchAttr)
	assert.Equal(t, actual.Attr, actual.StatusAttr)
	assert.Empty(t, cfg.errors)
}

func TestStandardConfigNamespaceResolution(t *testing.T) {
	tests := []struct {
		name       string
		editor     map[string]any
		want       term.Attributes
		wantErrors []string
	}{
		{
			name: "standard",
			editor: map[string]any{
				"standard": map[string]any{"attr": map[string]any{"fg": "green"}},
			},
			want: term.Attributes{Fg: term.ColorGreen},
		},
		{
			name: "modeless namespace ignored",
			editor: map[string]any{
				"modeless": map[string]any{"attr": map[string]any{"fg": "yellow"}},
			},
			want: term.Attributes{},
		},
		{
			name: "standard wins",
			editor: map[string]any{
				"standard": map[string]any{"attr": map[string]any{"fg": "green"}},
				"modeless": map[string]any{"attr": map[string]any{"fg": "yellow"}},
			},
			want: term.Attributes{Fg: term.ColorGreen},
		},
		{
			name: "malformed standard does not fall back",
			editor: map[string]any{
				"standard": "bad",
				"modeless": map[string]any{"attr": map[string]any{"fg": "yellow"}},
			},
			wantErrors: []string{"editor.standard"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{"editor": tt.editor}, errors: map[string]error{}}
			assert.Equal(t, tt.want, cfg.standardAttr())
			for _, path := range tt.wantErrors {
				assert.Error(t, cfg.errors[path])
			}
			assert.Len(t, cfg.errors, len(tt.wantErrors))
		})
	}
}

func TestStandardSearchConfigNestedOverrides(t *testing.T) {
	attrs := map[string]any{
		"attr":               map[string]any{"fg": "red"},
		"input_attr":         map[string]any{"fg": "green"},
		"placeholder_attr":   map[string]any{"fg": "yellow"},
		"frame_attr":         map[string]any{"fg": "blue"},
		"focus_frame_attr":   map[string]any{"fg": "purple"},
		"button_attr":        map[string]any{"fg": "teal"},
		"button_hover_attr":  map[string]any{"fg": "silver"},
		"match_attr":         map[string]any{"fg": "maroon"},
		"current_match_attr": map[string]any{"fg": "gray"},
		"status_attr":        map[string]any{"fg": "white"},
	}
	search := map[string]any{"find_key": "<c-g>", "replace_key": "<c-r>"}
	for key, value := range attrs {
		search[key] = value
	}
	cfg := &ideConfig{cfg: map[string]any{"editor": map[string]any{
		"standard": map[string]any{
			"attr":        map[string]any{"bg": "black"},
			"search_attr": map[string]any{"bg": "yellow"},
			"search":      search,
		},
	}}, errors: map[string]error{}}

	actual := cfg.standardSearchConfig(currentWorkspaceWindowManager{})

	assert.Equal(t, term.KeyComb{Mod: term.ModCtrl, Ch: 'g'}, actual.FindKey)
	assert.Equal(t, term.KeyComb{Mod: term.ModCtrl, Ch: 'r'}, actual.ReplaceKey)
	assert.Equal(t, term.Attributes{Fg: term.ColorRed}, actual.Attr)
	assert.Equal(t, term.Attributes{Fg: term.ColorGreen}, actual.InputAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorYellow}, actual.PlaceholderAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorBlue}, actual.FrameAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorPurple}, actual.FocusFrameAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorTeal}, actual.ButtonAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorSilver}, actual.ButtonHoverAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorMaroon}, actual.MatchAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorGray}, actual.CurrentMatchAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorWhite}, actual.StatusAttr)
	assert.Empty(t, cfg.errors)
}

func TestStandardSearchConfigIgnoresModelessNamespaceAndEmacsUnchanged(t *testing.T) {
	cfg := &ideConfig{cfg: map[string]any{"editor": map[string]any{
		"modeless": map[string]any{
			"attr":        map[string]any{"fg": "green"},
			"search_attr": map[string]any{"fg": "yellow"},
			"search":      map[string]any{"input_attr": map[string]any{"fg": "red"}},
		},
		"emacs": map[string]any{
			"attr":        map[string]any{"fg": "purple"},
			"message_bar": map[string]any{"attr": map[string]any{"fg": "teal"}},
			"search_attr": map[string]any{"fg": "maroon"},
		},
	}}, errors: map[string]error{}}

	actual := cfg.standardSearchConfig(currentWorkspaceWindowManager{})

	assert.Equal(t, term.Attributes{Fg: term.ColorBlack, Bg: term.ColorYellow}, actual.MatchAttr)
	assert.Equal(t, term.Attributes{}, actual.StatusAttr)
	assert.Equal(t, term.Attributes{}, actual.InputAttr)
	assert.Equal(t, term.Attributes{Fg: term.ColorMaroon}, cfg.emacsResultAttr())
	assert.Equal(t, term.Attributes{Fg: term.ColorTeal}, cfg.emacsMessageBarAttr())
	assert.Equal(t, term.Attributes{Fg: term.ColorPurple}, cfg.emacsAttr())
	assert.Empty(t, cfg.errors)
}

func TestStandardSearchConfigMalformedPaths(t *testing.T) {
	tests := []struct {
		name, path string
		search     any
	}{
		{name: "search", path: "editor.standard.search", search: "bad"},
		{name: "find key type", path: "editor.standard.search.find_key", search: map[string]any{"find_key": true}},
		{name: "find key syntax", path: "editor.standard.search.find_key", search: map[string]any{"find_key": "<not-a-key>"}},
		{name: "replace key", path: "editor.standard.search.replace_key", search: map[string]any{"replace_key": []any{}}},
		{name: "attribute", path: "editor.standard.search.button_attr", search: map[string]any{"button_attr": "bad"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{"editor": map[string]any{
				"standard": map[string]any{"search": tt.search},
			}}, errors: map[string]error{}}
			_ = cfg.standardSearchConfig(currentWorkspaceWindowManager{})
			assert.Error(t, cfg.errors[tt.path])
			assert.Len(t, cfg.errors, 1)
		})
	}
}

var _ standard.SearchWindowManager = currentWorkspaceWindowManager{}

func TestTerminalSearchConfigDefaultsToStandardFindKey(t *testing.T) {
	cfg := &ideConfig{cfg: map[string]any{"editor": map[string]any{
		"standard": map[string]any{"search": map[string]any{"find_key": "<c-g>"}},
	}}, errors: map[string]error{}}

	actual := cfg.terminalSearchConfig()

	assert.Equal(t, term.KeyComb{Mod: term.ModCtrl, Ch: 'g'}, actual.FindKey,
		"terminal.search.find_key is not set, so it follows the standard editor's")
	assert.Empty(t, cfg.errors)
}

func TestTerminalSearchConfigFindKeyOverride(t *testing.T) {
	cfg := &ideConfig{cfg: map[string]any{
		"editor":   map[string]any{"standard": map[string]any{"search": map[string]any{"find_key": "<c-g>"}}},
		"terminal": map[string]any{"search": map[string]any{"find_key": "<c-p>"}},
	}, errors: map[string]error{}}

	actual := cfg.terminalSearchConfig()

	assert.Equal(t, term.KeyComb{Mod: term.ModCtrl, Ch: 'p'}, actual.FindKey,
		"terminal.search.find_key overrides the standard editor's find_key")
	assert.Empty(t, cfg.errors)
}

func TestTerminalSearchConfigMalformedFindKey(t *testing.T) {
	tests := []struct {
		name, path string
		search     any
	}{
		{name: "search", path: "terminal.search", search: "bad"},
		{name: "find key type", path: "terminal.search.find_key", search: map[string]any{"find_key": true}},
		{name: "find key syntax", path: "terminal.search.find_key", search: map[string]any{"find_key": "<not-a-key>"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"terminal": map[string]any{"search": tt.search},
			}, errors: map[string]error{}}
			_ = cfg.terminalSearchConfig()
			assert.Error(t, cfg.errors[tt.path])
			assert.Len(t, cfg.errors, 1)
		})
	}
}

func TestUpdatesAutoInstall(t *testing.T) {
	for _, tc := range []struct {
		name    string
		updates any
		want    bool
		wantErr bool
	}{
		{"absent updates defaults false", nil, false, false},
		{"absent key defaults false", map[string]any{}, false, false},
		{"explicit true", map[string]any{"auto_install": true}, true, false},
		{"explicit false", map[string]any{"auto_install": false}, false, false},
		{"invalid type defaults false", map[string]any{"auto_install": "yes"},
			false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]any{}
			if tc.updates != nil {
				m["updates"] = tc.updates
			}
			cfg := &ideConfig{cfg: m, errors: map[string]error{}}
			assert.Equal(t, tc.want, cfg.updatesAutoInstall())
			if tc.wantErr {
				assert.Error(t, cfg.errors["updates.auto_install"])
			} else {
				assert.Empty(t, cfg.errors)
			}
		})
	}
}

func TestTelemetryEnabled(t *testing.T) {
	for _, tc := range []struct {
		name      string
		telemetry any
		want      bool
		wantErr   bool
	}{
		{"absent telemetry defaults true", nil, true, false},
		{"absent key defaults true", map[string]any{}, true, false},
		{"explicit true", map[string]any{"enabled": true}, true, false},
		{"explicit false", map[string]any{"enabled": false}, false, false},
		{"invalid type fails closed", map[string]any{"enabled": "yes"},
			false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]any{}
			if tc.telemetry != nil {
				m["telemetry"] = tc.telemetry
			}
			cfg := &ideConfig{cfg: m, errors: map[string]error{}}
			assert.Equal(t, tc.want, cfg.telemetryEnabled())
			assert.Equal(t, tc.want, TelemetryEnabled(config.MapConfig(m)))
			if tc.wantErr {
				assert.Error(t, cfg.errors["telemetry.enabled"])
			} else {
				assert.Empty(t, cfg.errors)
			}
		})
	}
}

func TestAuthorizerAutoAuthorize(t *testing.T) {
	for _, tc := range []struct {
		name           string
		authorizer     any
		wantExtensions bool
		wantMode       string
		wantErrKeys    []string
	}{
		{"absent authorizer uses defaults", nil, true, authorizerModeModel, nil},
		{"absent keys use defaults", map[string]any{}, true, authorizerModeModel, nil},
		{"extensions off", map[string]any{"auto_authorize_extensions": false}, false, authorizerModeModel, nil},
		{"mode prompt", map[string]any{"mode": "prompt"}, true, authorizerModePrompt, nil},
		{"mode model", map[string]any{"mode": "model"}, true, authorizerModeModel, nil},
		{"mode off", map[string]any{"mode": "off"}, true, authorizerModeOff, nil},
		{"unknown mode prompts", map[string]any{"mode": "auto"}, true, authorizerModePrompt,
			[]string{"authorizer.mode"}},
		{"boolean mode prompts", map[string]any{"mode": false}, true, authorizerModePrompt,
			[]string{"authorizer.mode"}},
		{"removed commands key prompts", map[string]any{"auto_authorize_commands": true}, true,
			authorizerModePrompt, []string{"authorizer.auto_authorize_commands"}},
		{"removed commands key set false prompts", map[string]any{"auto_authorize_commands": false}, true,
			authorizerModePrompt, []string{"authorizer.auto_authorize_commands"}},
		{"removed commands key beside a mode prompts", map[string]any{
			"auto_authorize_commands": true,
			"mode":                    "off",
		}, true, authorizerModePrompt, []string{"authorizer.auto_authorize_commands"}},
		{"invalid extensions fails closed", map[string]any{
			"auto_authorize_extensions": "yes",
		}, false, authorizerModeModel, []string{"authorizer.auto_authorize_extensions"}},
		{"legacy key is ignored", map[string]any{
			"auto_authorize": true,
		}, true, authorizerModeModel, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]any{}
			if tc.authorizer != nil {
				m["authorizer"] = tc.authorizer
			}
			cfg := &ideConfig{cfg: m, errors: map[string]error{}}
			assert.Equal(t, tc.wantExtensions, cfg.authorizerAutoAuthorizeExtensions())
			assert.Equal(t, tc.wantMode, cfg.authorizerMode())
			assert.Len(t, cfg.errors, len(tc.wantErrKeys))
			for _, key := range tc.wantErrKeys {
				assert.Error(t, cfg.errors[key])
			}
		})
	}
}

func TestAuthorizerModeErrorsNameTheMode(t *testing.T) {
	removed := &ideConfig{cfg: map[string]any{"authorizer": map[string]any{
		"auto_authorize_commands": true,
	}}, errors: map[string]error{}}
	assert.Equal(t, authorizerModePrompt, removed.authorizerMode())
	assert.ErrorContains(t, removed.errors["authorizer.auto_authorize_commands"], "authorizer.mode")

	unknown := &ideConfig{cfg: map[string]any{"authorizer": map[string]any{
		"mode": "auto",
	}}, errors: map[string]error{}}
	assert.Equal(t, authorizerModePrompt, unknown.authorizerMode())
	assert.ErrorContains(t, unknown.errors["authorizer.mode"], "prompt, model or off")
}

func TestAuthorizerModeDefaultIsModel(t *testing.T) {
	cfg := loadTestUserConfig(t)
	assert.Equal(t, authorizerModeModel, cfg.authorizerMode())
	assert.NotContains(t, cfg.errors, "authorizer.mode")
	assert.NotContains(t, cfg.errors, "authorizer.auto_authorize_commands",
		"the shipped defaults must not set the removed key")
}

func TestAuthorizerModeOffIsAStringInYAML(t *testing.T) {
	var m map[string]any
	require.NoError(t, yaml.Unmarshal([]byte("authorizer:\n  mode: off\n"), &m))
	cfg := &ideConfig{cfg: m, errors: map[string]error{}}
	assert.Equal(t, authorizerModeOff, cfg.authorizerMode())
	assert.Empty(t, cfg.errors)
}

func TestTerminalClipboardAccess(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal map[string]any
		want     vte.ClipboardAccess
		wantErr  string
	}{
		{
			name: "unset lets programs write but not read",
			want: vte.ClipboardAccess{Write: true},
		},
		{
			name:     "empty clipboard section keeps the defaults",
			terminal: map[string]any{"clipboard": map[string]any{}},
			want:     vte.ClipboardAccess{Write: true},
		},
		{
			name:     "read on",
			terminal: map[string]any{"clipboard": map[string]any{"read": true}},
			want:     vte.ClipboardAccess{Write: true, Read: true},
		},
		{
			name:     "write off",
			terminal: map[string]any{"clipboard": map[string]any{"write": false}},
			want:     vte.ClipboardAccess{},
		},
		{
			name:     "section is not a map",
			terminal: map[string]any{"clipboard": "yes"},
			want:     vte.ClipboardAccess{Write: true},
			wantErr:  "terminal.clipboard",
		},
		{
			name:     "read is not a bool",
			terminal: map[string]any{"clipboard": map[string]any{"read": "yes"}},
			want:     vte.ClipboardAccess{Write: true},
			wantErr:  "terminal.clipboard.read",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]any{}
			if tc.terminal != nil {
				m["terminal"] = tc.terminal
			}
			cfg := &ideConfig{cfg: m, errors: map[string]error{}}
			assert.Equal(t, tc.want, cfg.terminalClipboardAccess())
			assert.Equal(t, tc.want, cfg.terminalConfig().ClipboardAccess)
			if tc.wantErr == "" {
				assert.Empty(t, cfg.errors)
				return
			}
			assert.Error(t, cfg.errors[tc.wantErr])
		})
	}
}

func TestTerminalBellSound(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal map[string]any
		want     string
	}{
		{name: "unset plays a warning", want: sounds.Warning},
		{name: "named sound", terminal: map[string]any{"bell": "ding"}, want: "ding"},
		{name: "empty plays nothing", terminal: map[string]any{"bell": ""}, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]any{}
			if tc.terminal != nil {
				m["terminal"] = tc.terminal
			}
			cfg := &ideConfig{cfg: m, errors: map[string]error{}}
			assert.Equal(t, tc.want, *cfg.terminalConfig().BellSound.Load())
			assert.Empty(t, cfg.errors)
		})
	}
}

func TestValidateSounds(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cfg        map[string]any
		wantSounds map[string]any
		wantBell   any
		// wantStatus is what is left of program_status.sounds.
		wantStatus any
		// wantQuickMenu is what is left of gui.quick_menu_sounds.
		wantQuickMenu any
		// wantBrowserTabs and wantWorkspaceTabs are what is left of
		// browser.tab_sounds and workspace.tab_sounds.
		wantBrowserTabs   any
		wantWorkspaceTabs any
		wantErrs          []string
	}{
		{
			name:     "no sounds and a reserved bell",
			cfg:      map[string]any{"terminal": map[string]any{"bell": "info"}},
			wantBell: "info",
		},
		{
			name: "bell names a configured sound",
			cfg: map[string]any{
				"sounds":   map[string]any{"ding": "/ding.wav", "chime": "ding"},
				"terminal": map[string]any{"bell": "chime"},
			},
			wantSounds: map[string]any{"ding": "/ding.wav", "chime": "ding"},
			wantBell:   "chime",
		},
		{
			name:     "empty bell is silent",
			cfg:      map[string]any{"terminal": map[string]any{"bell": ""}},
			wantBell: "",
		},
		{
			name: "invalid entries are dropped",
			cfg: map[string]any{"sounds": map[string]any{
				"ok": "/ok.wav", "typo": "warnign", "number": 3,
			}},
			wantSounds: map[string]any{"ok": "/ok.wav"},
			wantErrs: []string{`'sounds.number' must be a file path`,
				`sound "typo": refers to unknown sound "warnign"`},
		},
		{
			name:       "sounds is not a map",
			cfg:        map[string]any{"sounds": "ding.wav"},
			wantSounds: map[string]any{},
			wantErrs:   []string{`'sounds' must map sound names`},
		},
		{
			name: "unknown bell resets to warning",
			cfg: map[string]any{
				"sounds":   map[string]any{"typo": "warnign"},
				"terminal": map[string]any{"bell": "typo"},
			},
			wantSounds: map[string]any{},
			wantBell:   sounds.Warning,
			wantErrs:   []string{`'terminal.bell' names unknown sound "typo"`},
		},
		{
			name:     "bell of the wrong type resets to warning",
			cfg:      map[string]any{"terminal": map[string]any{"bell": false}},
			wantBell: sounds.Warning,
			wantErrs: []string{`'terminal.bell' must be a sound name or "", got bool`},
		},
		{
			name: "program status sounds name states and known sounds",
			cfg: map[string]any{
				"sounds": map[string]any{"chime": "/chime.wav"},
				"program_status": map[string]any{"sounds": map[string]any{
					"done": "chime", "error": "", "working": "info",
				}},
			},
			wantSounds: map[string]any{"chime": "/chime.wav"},
			wantStatus: map[string]any{"done": "chime", "error": "", "working": "info"},
		},
		{
			name: "invalid program status sounds are dropped",
			cfg: map[string]any{"program_status": map[string]any{"sounds": map[string]any{
				"done": "chmie", "idle": "info", "blocked": 1, "error": "error",
			}}},
			wantStatus: map[string]any{"error": "error"},
			wantErrs: []string{
				`'program_status.sounds.done' names unknown sound "chmie"`,
				`'program_status.sounds.idle': unknown state`,
				`'program_status.sounds.blocked' must be a sound name or "", got int`,
			},
		},
		{
			name:       "program status sounds is not a map",
			cfg:        map[string]any{"program_status": map[string]any{"sounds": "chime"}},
			wantStatus: nil,
			wantErrs:   []string{`'program_status.sounds' must map states to sound names`},
		},
		{
			name: "quick menu sounds name events and known sounds",
			cfg: map[string]any{
				"sounds": map[string]any{"tick": "/tick.wav"},
				"gui": map[string]any{"quick_menu_sounds": map[string]any{
					"hover": "tick", "click": "",
				}},
			},
			wantSounds:    map[string]any{"tick": "/tick.wav"},
			wantQuickMenu: map[string]any{"hover": "tick", "click": ""},
		},
		{
			name: "invalid quick menu sounds are dropped",
			cfg: map[string]any{"gui": map[string]any{"quick_menu_sounds": map[string]any{
				"hover": "tikc", "click": 1, "press": "info",
			}}},
			wantQuickMenu: map[string]any{},
			wantErrs: []string{
				`'gui.quick_menu_sounds.hover' names unknown sound "tikc"`,
				`'gui.quick_menu_sounds.click' must be a sound name or "", got int`,
				`'gui.quick_menu_sounds.press': unknown event`,
			},
		},
		{
			name:          "quick menu sounds is not a map",
			cfg:           map[string]any{"gui": map[string]any{"quick_menu_sounds": "info"}},
			wantQuickMenu: nil,
			wantErrs:      []string{`'gui.quick_menu_sounds' must map hover and click`},
		},
		{
			name: "tab sounds name events and known sounds",
			cfg: map[string]any{
				"sounds":    map[string]any{"tick": "/tick.wav"},
				"browser":   map[string]any{"tab_sounds": map[string]any{"hover": "tick", "click": "info"}},
				"workspace": map[string]any{"tab_sounds": map[string]any{"click": ""}},
			},
			wantSounds:        map[string]any{"tick": "/tick.wav"},
			wantBrowserTabs:   map[string]any{"hover": "tick", "click": "info"},
			wantWorkspaceTabs: map[string]any{"click": ""},
		},
		{
			name: "invalid tab sounds are dropped",
			cfg: map[string]any{
				"browser": map[string]any{"tab_sounds": map[string]any{
					"hover": "tikc", "click": "info", "press": "info",
				}},
				"workspace": map[string]any{"tab_sounds": map[string]any{
					"hover": "info", "click": true,
				}},
			},
			wantBrowserTabs:   map[string]any{"click": "info"},
			wantWorkspaceTabs: map[string]any{"hover": "info"},
			wantErrs: []string{
				`'browser.tab_sounds.hover' names unknown sound "tikc"`,
				`'browser.tab_sounds.press': unknown event`,
				`'workspace.tab_sounds.click' must be a sound name or "", got bool`,
			},
		},
		{
			name: "tab sounds is not a map",
			cfg: map[string]any{
				"browser":   map[string]any{"tab_sounds": "info"},
				"workspace": map[string]any{"tab_sounds": []any{"info"}},
			},
			wantErrs: []string{
				`'browser.tab_sounds' must map hover and click`,
				`'workspace.tab_sounds' must map hover and click`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSounds(tc.cfg)
			if len(tc.wantErrs) == 0 {
				require.NoError(t, err)
			}
			for _, want := range tc.wantErrs {
				assert.ErrorContains(t, err, want)
			}
			if tc.wantSounds == nil {
				assert.NotContains(t, tc.cfg, "sounds")
			} else {
				assert.Equal(t, tc.wantSounds, tc.cfg["sounds"])
			}
			if terminal, ok := tc.cfg["terminal"].(map[string]any); ok {
				assert.Equal(t, tc.wantBell, terminal["bell"])
			}
			if status, ok := tc.cfg["program_status"].(map[string]any); ok {
				assert.Equal(t, tc.wantStatus, status["sounds"])
			}
			if gui, ok := tc.cfg["gui"].(map[string]any); ok {
				assert.Equal(t, tc.wantQuickMenu, gui["quick_menu_sounds"])
			}
			if b, ok := tc.cfg["browser"].(map[string]any); ok {
				assert.Equal(t, tc.wantBrowserTabs, b["tab_sounds"])
			}
			if ws, ok := tc.cfg["workspace"].(map[string]any); ok {
				assert.Equal(t, tc.wantWorkspaceTabs, ws["tab_sounds"])
			}
		})
	}
}

func TestSoundEntries(t *testing.T) {
	t.Setenv("RUNE_TEST_SOUNDS", "/home/rune/sounds")
	cfg := &ideConfig{cfg: map[string]any{"sounds": map[string]any{
		"pkg":     "$RUNE_DATADIR/lib/pkg/ding.wav",
		"env":     "$RUNE_TEST_SOUNDS/chime.ogg",
		"uri":     "file:///opt/sounds/pop.mp3",
		"alias":   "pkg",
		"silent":  "",
		"ignored": 3,
	}}, errors: map[string]error{}}
	assert.Equal(t, map[string]string{
		"pkg":    "/data/lib/pkg/ding.wav",
		"env":    "/home/rune/sounds/chime.ogg",
		"uri":    "/opt/sounds/pop.mp3",
		"alias":  "pkg",
		"silent": "",
	}, cfg.soundEntries("/data"))
}

func TestApplySounds(t *testing.T) {
	var played []sounds.Sound
	registry := sounds.NewRegistry(sounds.BackendFunc(func(s sounds.Sound) {
		played = append(played, s)
	}))
	cfg := &ideConfig{cfg: map[string]any{"sounds": map[string]any{
		"ding":         "$RUNE_DATADIR/ding.wav",
		sounds.Warning: "ding",
	}}, errors: map[string]error{}}
	cfg.applySounds(registry, "/data")
	require.Empty(t, cfg.errors)

	registry.Play(sounds.Warning)
	assert.Equal(t, []sounds.Sound{
		{Name: sounds.Warning, Path: "/data/ding.wav", BuiltIn: sounds.Warning},
	}, played)
}

func TestTerminalModalDefaultFromEditorMode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		editor map[string]any
		want   bool
	}{
		{"unset editor defaults modal", nil, true},
		{"vim", map[string]any{"mode": "vim"}, true},
		{"deprecated modal", map[string]any{"mode": "modal"}, true},
		{"modeless", map[string]any{"mode": "modeless"}, false},
		{"exo fallback vim", map[string]any{
			"mode": "exo",
			"exo":  map[string]any{"command": "vim {file}", "fallback": "vim"},
		}, true},
		{"exo fallback modal", map[string]any{
			"mode": "exo",
			"exo":  map[string]any{"command": "vim {file}", "fallback": "modal"},
		}, true},
		{"exo fallback modeless", map[string]any{
			"mode": "exo",
			"exo":  map[string]any{"command": "vim {file}", "fallback": "modeless"},
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]any{}
			if tc.editor != nil {
				m["editor"] = tc.editor
			}
			cfg := &ideConfig{cfg: m, errors: map[string]error{}}
			assert.Equal(t, tc.want, cfg.terminalModal())
		})
	}

	// An explicit terminal.modal always wins over the editor-mode default.
	cfg := &ideConfig{cfg: map[string]any{
		"editor":   map[string]any{"mode": "modeless"},
		"terminal": map[string]any{"modal": true},
	}, errors: map[string]error{}}
	assert.True(t, cfg.terminalModal())

	cfg = &ideConfig{cfg: map[string]any{
		"editor":   map[string]any{"mode": "vim"},
		"terminal": map[string]any{"modal": false},
	}, errors: map[string]error{}}
	assert.False(t, cfg.terminalModal())
}

func TestEditorModeNormalizesDeprecatedAliases(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want string
	}{
		{"modeless", editorModeStandard},
		{"standard", editorModeStandard},
		{"emacs", editorModeEmacs},
		{"vim", editorModeVim},
		{"modal", editorModeVim},
		{"helix", editorModeHelix},
		{"exo", editorModeExo},
		{"bogus", editorModeVim},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"editor": map[string]any{"mode": tc.mode},
			}, errors: map[string]error{}}
			assert.Equal(t, tc.want, cfg.editorMode())
			assert.Empty(t, cfg.errors, "a deprecated alias is not a config error")
		})
	}
}

func TestHelixIsAModalEditorMode(t *testing.T) {
	t.Parallel()

	t.Run("exo fallback accepts helix", func(t *testing.T) {
		t.Parallel()
		canonical, ok := normalizeEditorFallback("helix")
		require.True(t, ok)
		assert.Equal(t, editorFallbackHelix, canonical)

		c := ideConfig{cfg: map[string]any{
			"editor": map[string]any{
				"mode": "exo",
				"exo":  map[string]any{"fallback": "helix"},
			},
		}, errors: map[string]error{}}
		assert.Equal(t, editorFallbackHelix, c.exoFallback())
		assert.Equal(t, editorModeHelix, c.pkgEditorMode())
	})

	for _, tc := range []struct {
		mode string
		want bool
	}{
		{editorModeVim, true},
		{editorModeModal, true},
		{editorModeHelix, true},
		{editorModeStandard, false},
		{editorModeEmacs, false},
	} {
		t.Run(tc.mode+" modal gating", func(t *testing.T) {
			c := ideConfig{cfg: map[string]any{
				"editor": map[string]any{"mode": tc.mode},
			}, errors: map[string]error{}}
			assert.Equal(t, tc.want, modalEditorMode(c.pkgEditorMode()))
			assert.Equal(t, tc.want, c.consoleEditorModal())
			assert.Equal(t, tc.want, c.terminalModalDefault())
		})
	}

	t.Run("helix keeps the modal command key", func(t *testing.T) {
		t.Parallel()
		c := ideConfig{cfg: map[string]any{
			"editor": map[string]any{"mode": editorModeHelix},
		}, errors: map[string]error{}}
		assert.Equal(t, defaultModalCommandKey, c.commandKey())
	})
}

func TestDebuggerConfigsTemplates(t *testing.T) {
	t.Parallel()

	t.Run("templates parsed", func(t *testing.T) {
		t.Parallel()
		c := ideConfig{cfg: map[string]any{
			"debugger": map[string]any{
				"python": map[string]any{
					"command":    "python -m debugpy.adapter --host {host} --port {port}",
					"adapter_id": "debugpy",
					"launch": map[string]any{
						"request": "launch",
						"type":    "python",
					},
					"attach": map[string]any{
						"request": "attach",
					},
				},
			},
		}, errors: map[string]error{}}

		got := c.debuggerConfigs()
		require.Contains(t, got, "python")
		assert.Equal(t, idedebug.AdapterConfig{
			Command: []string{
				"python", "-m", "debugpy.adapter",
				"--host", "{host}", "--port", "{port}",
			},
			AdapterID: "debugpy",
			LaunchArgs: map[string]string{
				"request": "launch",
				"type":    "python",
			},
			AttachArgs: map[string]string{"request": "attach"},
		}, got["python"])
		assert.Empty(t, c.errors)
	})

	t.Run("absent templates are nil", func(t *testing.T) {
		t.Parallel()
		c := ideConfig{cfg: map[string]any{
			"debugger": map[string]any{
				"go": map[string]any{
					"command":    "dlv dap --listen={addr}",
					"adapter_id": "dlv-dap",
				},
			},
		}, errors: map[string]error{}}

		got := c.debuggerConfigs()
		require.Contains(t, got, "go")
		assert.Nil(t, got["go"].LaunchArgs)
		assert.Nil(t, got["go"].AttachArgs)
		assert.Empty(t, c.errors)
	})

	t.Run("non-string template value records error", func(t *testing.T) {
		t.Parallel()
		c := ideConfig{cfg: map[string]any{
			"debugger": map[string]any{
				"python": map[string]any{
					"command": "debugpy",
					"launch": map[string]any{
						"stopOnEntry": true,
					},
				},
			},
		}, errors: map[string]error{}}

		_ = c.debuggerConfigs()
		assert.Contains(t, c.errors, "debugger.python.launch.stopOnEntry")
	})
}

func TestDebuggerConfigsConnectCommand(t *testing.T) {
	t.Parallel()

	newConfig := func(command string) ideConfig {
		return ideConfig{cfg: map[string]any{
			"debugger": map[string]any{
				"python": map[string]any{"command": command},
			},
		}, errors: map[string]error{}}
	}

	t.Run("valid endpoint parses", func(t *testing.T) {
		t.Parallel()
		c := newConfig("connect://127.0.0.1:5678")
		got := c.debuggerConfigs()
		require.Contains(t, got, "python")
		assert.Equal(t, []string{"connect://127.0.0.1:5678"},
			got["python"].Command)
		assert.Empty(t, c.errors)
	})

	t.Run("missing port records error", func(t *testing.T) {
		t.Parallel()
		c := newConfig("connect://nohostport")
		got := c.debuggerConfigs()
		assert.NotContains(t, got, "python")
		assert.Contains(t, c.errors, "debugger.python.command")
	})

	t.Run("extra arguments record error", func(t *testing.T) {
		t.Parallel()
		c := newConfig("connect://127.0.0.1:5678 extra")
		got := c.debuggerConfigs()
		assert.NotContains(t, got, "python")
		assert.Contains(t, c.errors, "debugger.python.command")
	})
}

func TestACPConfigs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		cfg       map[string]any
		want      map[string]ideacp.AgentConfig
		wantError string
	}{
		{
			name: "absent block",
			cfg:  map[string]any{},
			want: map[string]ideacp.AgentConfig{},
		},
		{
			name: "command args and env",
			cfg: map[string]any{"acp": map[string]any{"agents": map[string]any{
				"claude": map[string]any{
					"command": "claude-agent-acp",
					"args":    []any{"--verbose"},
					"env":     map[string]any{"DEBUG": "1"},
				},
				"rune-agent": map[string]any{"command": "rune-agent"},
			}}},
			want: map[string]ideacp.AgentConfig{
				"claude": {
					Command: "claude-agent-acp",
					Args:    []string{"--verbose"},
					Env:     map[string]string{"DEBUG": "1"},
				},
				"rune-agent": {Command: "rune-agent"},
			},
		},
		{
			name: "missing command",
			cfg: map[string]any{"acp": map[string]any{"agents": map[string]any{
				"x": map[string]any{"args": []any{"a"}},
			}}},
			want:      map[string]ideacp.AgentConfig{},
			wantError: "acp.agents.x.command",
		},
		{
			name: "blank command",
			cfg: map[string]any{"acp": map[string]any{"agents": map[string]any{
				"x": map[string]any{"command": "  "},
			}}},
			want:      map[string]ideacp.AgentConfig{},
			wantError: "acp.agents.x.command",
		},
		{
			name: "non-string arg",
			cfg: map[string]any{"acp": map[string]any{"agents": map[string]any{
				"x": map[string]any{"command": "x", "args": []any{"a", 1}},
			}}},
			want:      map[string]ideacp.AgentConfig{},
			wantError: "acp.agents.x.args.1",
		},
		{
			name: "non-string env",
			cfg: map[string]any{"acp": map[string]any{"agents": map[string]any{
				"x": map[string]any{"command": "x", "env": map[string]any{"N": 1}},
			}}},
			want:      map[string]ideacp.AgentConfig{},
			wantError: "acp.agents.x.env.N",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := ideConfig{cfg: tt.cfg, errors: map[string]error{}}
			got := c.acpConfigs()
			assert.Equal(t, tt.want, got.Agents)
			if tt.wantError == "" {
				assert.Empty(t, c.errors)
				return
			}
			assert.Contains(t, c.errors, tt.wantError)
		})
	}
}

func TestHighlightTabCharEmptyDisables(t *testing.T) {
	def := browser.DefaultConfig().FocusTabHighlightChar

	// key absent → default
	cfg := &ideConfig{cfg: map[string]any{
		"browser":   map[string]any{},
		"workspace": map[string]any{},
	}, errors: map[string]error{}}
	assert.Equal(t, def, cfg.highlightTabChar(),
		"absent browser.focus_tab_highlight_char must fall back to default")
	assert.Equal(t, def, cfg.workspaceHighlightTabChar(),
		"absent workspace.focus_tab_highlight_char must fall back to default")

	// key present and empty → disabled (rune 0)
	cfg = &ideConfig{cfg: map[string]any{
		"browser":   map[string]any{"focus_tab_highlight_char": ""},
		"workspace": map[string]any{"focus_tab_highlight_char": ""},
	}, errors: map[string]error{}}
	assert.Equal(t, rune(0), cfg.highlightTabChar(),
		"empty browser.focus_tab_highlight_char must disable the highlight")
	assert.Equal(t, rune(0), cfg.workspaceHighlightTabChar(),
		"empty workspace.focus_tab_highlight_char must disable the highlight")

	// key present and non-empty → first rune
	cfg = &ideConfig{cfg: map[string]any{
		"browser":   map[string]any{"focus_tab_highlight_char": "▔"},
		"workspace": map[string]any{"focus_tab_highlight_char": "▁"},
	}, errors: map[string]error{}}
	assert.Equal(t, '▔', cfg.highlightTabChar())
	assert.Equal(t, '▁', cfg.workspaceHighlightTabChar())
}

func TestTabOverrideIcon(t *testing.T) {
	// key absent → 0
	cfg := &ideConfig{cfg: map[string]any{
		"browser": map[string]any{},
	}, errors: map[string]error{}}
	assert.Equal(t, rune(0), cfg.tabOverrideIcon(),
		"absent browser.tab_override_icon must return rune 0")

	// key empty → 0
	cfg = &ideConfig{cfg: map[string]any{
		"browser": map[string]any{"tab_override_icon": ""},
	}, errors: map[string]error{}}
	assert.Equal(t, rune(0), cfg.tabOverrideIcon(),
		"empty browser.tab_override_icon must return rune 0")

	// key present and non-empty → first rune
	cfg = &ideConfig{cfg: map[string]any{
		"browser": map[string]any{"tab_override_icon": "●"},
	}, errors: map[string]error{}}
	assert.Equal(t, '●', cfg.tabOverrideIcon())
}

func TestWorkspaceHome(t *testing.T) {
	// key absent → default "~"
	cfg := &ideConfig{cfg: map[string]any{
		"workspace": map[string]any{},
	}, errors: map[string]error{}}
	assert.Equal(t, "~", cfg.workspaceHome(),
		"absent workspace.home must default to ~")
	assert.Empty(t, cfg.errors)

	// key empty → default "~"
	cfg = &ideConfig{cfg: map[string]any{
		"workspace": map[string]any{"home": ""},
	}, errors: map[string]error{}}
	assert.Equal(t, "~", cfg.workspaceHome(),
		"empty workspace.home must default to ~")
	assert.Empty(t, cfg.errors)

	// key present and non-empty → configured path
	cfg = &ideConfig{cfg: map[string]any{
		"workspace": map[string]any{"home": "~/work"},
	}, errors: map[string]error{}}
	assert.Equal(t, "~/work", cfg.workspaceHome())

	// env vars expand at the config boundary; file APIs keep "$" literal
	t.Setenv("RUNE_TEST_WORKSPACE_HOME", "/srv/work")
	cfg = &ideConfig{cfg: map[string]any{
		"workspace": map[string]any{"home": "$RUNE_TEST_WORKSPACE_HOME/src"},
	}, errors: map[string]error{}}
	assert.Equal(t, "/srv/work/src", cfg.workspaceHome())

	// expanding to empty → default "~"
	cfg = &ideConfig{cfg: map[string]any{
		"workspace": map[string]any{"home": "$RUNE_TEST_UNSET_WORKSPACE_HOME"},
	}, errors: map[string]error{}}
	assert.Equal(t, "~", cfg.workspaceHome())
}

func TestLogOutputPathExpandsEnv(t *testing.T) {
	t.Setenv("RUNE_TEST_LOG_DIR", "/var/log/rune")
	cfg := &ideConfig{cfg: map[string]any{
		"log_path": "$RUNE_TEST_LOG_DIR/debug.log",
	}, errors: map[string]error{}}
	assert.Equal(t, "/var/log/rune/debug.log", cfg.logOutputPath())
	assert.Empty(t, cfg.errors)
}

func TestConfigDecodeError(t *testing.T) {
	f, err := os.CreateTemp("", "")
	require.NoError(t, err)
	_, err = f.WriteString("||\\n\x00{'BABY':'$$'}")
	require.NoError(t, err)

	var ret ideConfig
	// for assertDefaultConfig
	ret.cfg = map[string]any{
		"workspace": map[string]any{
			"wallpaper_ascii": "notEmpty",
		},
	}
	ret.sounds = sounds.Silent
	ret.scheduleNextTick = term.ScheduleNextTick
	err = loadFileConfig(&ret, f.Name(), "")
	assert.Error(t, err)
	assertDefaultConfig(t, &ret)
}

func TestConfigSetting(t *testing.T) {
	m, err := decodeConfig(strings.NewReader(sampleConfig))
	require.NoError(t, err)

	var cfg ideConfig
	initConfig(&cfg, m, nil,
		sounds.Silent, term.ScheduleNextTick, "")
	cfg.storage = storagestub.NewInMemoryService()
	cfg.images = imageuri.NewCache(storagestub.NewInMemoryService())

	assert.Equal(t, 4, cfg.editorTabspaces())
	assert.Equal(t, 72, cfg.editorRuler())
	assert.True(t, cfg.editorAutoPair())
	wallpaper := cfg.wallpaper().NewComponent()
	wallpaper.Resize(3, 1)
	sw := term.NewStringWriter(3, 1)
	wallpaper.Draw(sw)
	require.NoError(t, sw.Flush())
	assert.Equal(t, "abc", strings.TrimSpace(sw.String()))
	assert.Equal(t, "/tmp/debug.log", cfg.logOutputPath())
	level, slogLevel := cfg.logLevel()
	assert.Equal(t, logrus.TraceLevel, level)
	assert.Equal(t, slog.LevelDebug, slogLevel)
	assert.True(t, term.InputMouse&cfg.inputMode() != 0)
	assert.True(t, term.InputEsc&cfg.inputMode() != 0)
	assert.Equal(t, "XX", cfg.tabNameSeparator())

	frameCharSet := component.FrameCharSetHighlight()
	frameCharSet.Graphics.TopLeft = "file:///frames/tl.png"
	frameCharSet.Graphics.HorizontalTop = "https://example.com/top.png"
	expectedConfig := handler.WindowManagerConfig{
		WindowManagerConfig: tcomponent.WindowManagerConfig{
			Frame:         true,
			FrameAttr:     term.Attributes{Fg: term.ColorRed},
			FrameCharSet:  frameCharSet,
			ScrollBarAttr: term.Attributes{Fg: term.GetColor("#f0f0f0")},
			ScrollBarCharSet: component.ScrollBarCharSet{
				Top: '▲', Middle: '|',
				Graphics: component.ScrollBarCharSetGraphics{
					Middle: "file:///frames/bar.png", Overlay: true,
				},
			},
			NoMaxSize: true,
			WindowBar: true,
			WindowBarCharSet: tcomponent.WindowBarCharSet{
				Left:       '▓',
				Horizontal: '▒',
				Right:      '░',
			},
			CloseIcon:     'x',
			CloseIconAttr: term.Attributes{Fg: term.ColorYellow},
		},
		Dim: false,
		ScrollBarHoverCharSet: component.ScrollBarCharSet{
			Middle:   'X',
			Graphics: component.ScrollBarCharSetGraphics{Overlay: true},
		},
		FocusFrameAttr:    handler.DefaultWindowManagerConfig().FrameAttr,
		FocusFrameCharSet: handler.DefaultWindowManagerConfig().FrameCharSet,
	}
	wmConfig := cfg.windowManagerConfig()
	assert.Same(t, cfg.images, wmConfig.FrameGraphicsImages, "frames take their images from the HUD's cache")
	wmConfig.FrameGraphicsImages = nil
	assert.Equal(t, expectedConfig, wmConfig)
	assert.True(t, cfg.frameUnion())

	expectedIcons := text.IconSet{
		Directory:     '',
		OpenDirectory: '',
		Default:       'x',
		Terminal:      '&',
		Shell:         '8',
		Extensions:    map[string]rune{".go": '$'},
	}
	actualIcons := cfg.icons()
	assert.Equal(t, expectedIcons, actualIcons)
	assert.Equal(t, text.CommentConfig{
		"go": {
			Line:  []string{"//"},
			Block: []text.CommentBlock{{Start: "/*", End: "*/"}},
		},
	}, cfg.editorComments())
	assert.Equal(t, handler.LessMessageLayout{
		Template: " %s █▓▒░",
		Attributes: term.Attributes{
			Bg:    term.ColorRed,
			Fg:    term.ColorWhite,
			Attrs: term.AttrBold,
		},
	}, cfg.emacsMessageBarLayout())
	assert.Equal(t, handler.LessMessageLayout{
		Template: "▓▒░ %s ",
		Attributes: term.Attributes{
			Bg:    term.ColorNavy,
			Fg:    term.ColorSilver,
			Attrs: term.AttrItalic,
		},
	}, cfg.vimMessageBarLayout())
	expectedLSPIcons := idelsp.IconSet{
		idelsp.IconDiagnosticError:       "E",
		idelsp.IconDiagnosticWarning:     "W",
		idelsp.IconDiagnosticInformation: "I",
		idelsp.IconDiagnosticHint:        "H",
		idelsp.IconCompilerInline:        ">",
		idelsp.IconCompilerEscape:        "^",
		idelsp.IconCompilerBounds:        "B",
		idelsp.IconCompilerNilcheck:      "0",
		idelsp.IconCompilerDefault:       "C",
	}
	assert.Equal(t, expectedLSPIcons, cfg.lspIcons())
	expectedLSPAttrs := idelsp.DefaultAttrSet()
	expectedLSPAttrs[semanticapi.DiagnosticSeverityError] = term.Attributes{
		Fg: term.ColorBlack, Bg: term.ColorMaroon,
	}
	expectedLSPAttrs[semanticapi.DiagnosticSeverityWarning] = term.Attributes{
		Fg: term.ColorBlack, Bg: term.ColorOlive, Attrs: term.AttrBold,
	}
	assert.Equal(t, expectedLSPAttrs, cfg.lspDiagnosticsAttrs())

	assert.Equal(t, workspaceBarKindDisabled, cfg.workspaceBarKind())

	expectedCommandAliases := map[string]text.CommandAlias{
		"todo": text.CommandAlias{Name: "todo",
			Commands: []string{"e file:///tmp/todo.md", "jenesaisquoi"}},
		"cherry": text.CommandAlias{Name: "cherry", Commands: []string{"bomb"}},
		"parcels": text.CommandAlias{
			Name: "parcels",
			Commands: []string{
				"Somethinggreater",
				"NowIcaresomemore",
				"Comingback",
			},
		},
		"daynight": text.CommandAlias{
			Name:     "daynight",
			Commands: []string{"ram"},
		},
		"dtmf": text.CommandAlias{
			Name:     "dtmf",
			Commands: []string{"ram"},
		},
		"editmix": text.CommandAlias{
			Name:     "editmix",
			Commands: []string{"e"},
		},
		"static_with_hist": text.CommandAlias{
			Name:     "static_with_hist",
			Commands: []string{"m"},
		},
		"bad": text.CommandAlias{
			Name:     "bad",
			Commands: []string{"x"},
		},
	}
	actualCommandAliases := cfg.commandAliases(search.NewHistory(
		cfg.storage, commandHistoryDocumentID, cfg.commandMaxHistory()))
	parcelsAlias := actualCommandAliases["parcels"]
	require.Len(t, parcelsAlias.Completers, 1)
	assert.NotNil(t, parcelsAlias.Completers[0])
	parcelsAlias.Completers = nil
	actualCommandAliases["parcels"] = parcelsAlias

	daynight := actualCommandAliases["daynight"]
	require.Len(t, daynight.Completers, 1)
	require.NotNil(t, daynight.Completers[0])
	it, _, err := daynight.Completers[0](new(text.Component)).
		Complete(context.Background(), []string{})
	require.NoError(t, err)
	daynight.Completers = nil
	actualCommandAliases["daynight"] = daynight

	dtmf := actualCommandAliases["dtmf"]
	require.Len(t, dtmf.Completers, 1)
	assert.NotNil(t, dtmf.Completers[0])
	dtmf.Completers = nil
	actualCommandAliases["dtmf"] = dtmf

	editmix := actualCommandAliases["editmix"]
	require.Len(t, editmix.Completers, 2)
	assert.NotNil(t, editmix.Completers[0])
	assert.NotNil(t, editmix.Completers[1])
	editmix.Completers = nil
	actualCommandAliases["editmix"] = editmix

	staticWithHist := actualCommandAliases["static_with_hist"]
	require.Len(t, staticWithHist.Completers, 2)
	assert.NotNil(t, staticWithHist.Completers[0])
	// second factory exposes the static options "a" and "B"
	staticIt, _, sterr := staticWithHist.Completers[1](new(text.Component)).
		Complete(context.Background(), []string{})
	require.NoError(t, sterr)
	staticOpts, sterr := iterator.ToSlice(context.Background(), staticIt)
	require.NoError(t, sterr)
	assert.Equal(t, []string{"a", "B"}, staticOpts)
	staticWithHist.Completers = nil
	actualCommandAliases["static_with_hist"] = staticWithHist

	bad := actualCommandAliases["bad"]
	// {nope} is unknown so no factories are produced.
	assert.Empty(t, bad.Completers)
	bad.Completers = nil
	actualCommandAliases["bad"] = bad
	// the parser should record an error under
	// command.aliases.bad.completer (or command.aliases when aggregated).
	_, hasErr := cfg.errors["command.aliases"]
	assert.True(t, hasErr, "expected parser error for {nope} placeholder")

	actualOptions, err := iterator.ToSlice(context.Background(), it)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "B"}, actualOptions)

	assert.Equal(t, expectedCommandAliases, actualCommandAliases)
	assert.False(t, cfg.commandOverlayShowManual())
	assert.Equal(t, term.Attributes{Fg: term.ColorBlack, Bg: term.ColorYellow, Attrs: term.AttrBold},
		cfg.commandOverlayManualAttr())

	expectedFUCs := component.DefaultFrameUnionCharSet()
	expectedFUCs.HorizontalBottom = '━'
	expectedFUCs.HorizontalTop = '━'
	expectedFUCs.VerticalLeft = '┃'
	expectedFUCs.VerticalRight = '┃'
	expectedFUCs.TopLeft = '┏'
	expectedFUCs.TopRight = '┓'
	expectedFUCs.BottomLeft = '┗'
	expectedFUCs.BottomRight = '┛'
	expectedFUCs.Left = '┣'
	expectedFUCs.Right = '┫'
	expectedFUCs.Top = '┫'
	expectedFUCs.Bottom = '┫'
	expectedFUCs.Graphics = frameCharSet.Graphics
	assert.Equal(t, expectedFUCs, cfg.frameUnionCharset())

	statusBar := cfg.statusBarEnabled()
	assert.True(t, statusBar)

	statusBarCfg := cfg.statusBarConfig(workspaceapi.URI{}, nil, nil, nil)
	assert.NotNil(t, statusBarCfg.ScheduleNextTick)
	statusBarCfg.ScheduleNextTick = nil
	assert.Same(t, cfg.images, statusBarCfg.Images, "status bars take their images from the HUD's cache")
	statusBarCfg.Images = nil
	assert.Equal(t, text.StatusBarConfig{
		BackgroundColor: term.ColorMaroon,
		Layout: []text.StatusBarComponent{
			{
				Template: "█%s█▓▒░",
				Type:     text.StatusBarStatus,
				Attributes: term.Attributes{
					Bg:    term.ColorRed,
					Fg:    term.ColorBlack,
					Attrs: term.AttrBold,
				},
			},
			{Template: "  %s", Type: text.StatusBarFilePath},
			{Template: "   %s", Type: text.StatusBarGitShortRef},
			{
				Template:   "   %d",
				Type:       text.StatusBarGitDiffAdded,
				Attributes: term.Attributes{Fg: term.ColorGreen},
			},
			{
				Template:   "   %d ",
				Type:       text.StatusBarGitDiffDeleted,
				Attributes: term.Attributes{Fg: term.ColorRed},
			},
			{Type: text.StatusBarVoid},
			{Template: "%d:", Type: text.StatusBarCoordinatesCursorX},
			{Template: "%d  ", Type: text.StatusBarCoordinatesCursorY},
			{Template: "%d lines  ", Type: text.StatusBarTotalLines},
			{
				Template:   "%s  ",
				Type:       text.StatusBarLanguage,
				Attributes: term.Attributes{Attrs: term.AttrBold},
			},
		},
		GitService: nil,
	}, statusBarCfg)

	auxBar := cfg.auxiliaryBarEnabled()
	assert.True(t, auxBar)

	folds := cfg.auxiliaryBarFolds()
	assert.True(t, folds)

	git := cfg.auxiliaryBarGit()
	assert.True(t, git)

	gitIcons := cfg.gitIconsEnabled()
	assert.True(t, gitIcons)

	iconsBar := cfg.iconsBarEnabled()
	assert.True(t, iconsBar)

	cursor := cfg.auxiliaryBarHighlightCursor()
	assert.False(t, cursor)

	enabled, absolute := cfg.auxiliaryBarLines()
	assert.True(t, enabled)
	assert.False(t, absolute)

	noti := cfg.notificationsConfig()
	assert.Equal(t, 1, noti.Padding)
	assert.Equal(t, notifications.ProgressRunes{
		Start:      '{',
		Current:    '-',
		CurrentTip: '>',
		Remain:     '_',
		End:        '}',
	}, noti.ProgressRunes)
	assert.False(t, noti.ProgressBar)
	assert.Equal(t, 1*time.Second, noti.AutoClose)
	assert.Equal(t, component.FrameCharSetHighlight(), noti.FrameCharSet)
	assert.Equal(t, term.Attributes{Fg: term.GetColor("#f0f0f0"), Bg: term.ColorRed},
		noti.Attributes)
	assert.Equal(t, term.Attributes{Fg: term.GetColor("#f0f0f0"), Bg: term.ColorRed},
		noti.BackgroundAttributes)

	assert.Equal(t, term.Attributes{Fg: term.GetColor("#f0f0f0")}, cfg.focusTabAttr())
	assert.Equal(t, term.Attributes{Fg: term.ColorWhite}, cfg.nonFocusTabAttr())
	assert.Equal(t, term.Attributes{Fg: term.ColorYellow, Bg: term.ColorWhite},
		cfg.wallpaperStyleAttr("", "wallpaper_attr"))
	assert.Equal(t, term.Attributes{Bg: term.ColorWhite},
		cfg.wallpaperStyleAttr("", "wallpaper_background_attr"))

	reservoir := cfg.initialTerminalCapacity()
	assert.Equal(t, 0, reservoir)

	barConfig := cfg.pluginBarConfig()
	expectedBarConfig := plugin.BarConfig{
		StatusErrorIcon:       "X",
		StatusSuccessIcon:     "$",
		StatusErrorColor:      term.ColorYellow,
		StatusSuccessColor:    term.ColorBlue,
		StatusAnimationFrames: []string{"A", "B", "C"},
		BackgroundColor:       term.ColorGray,
		AlignBottom:           true,
		Layout: []plugin.BarComponent{
			{
				Type:     plugin.BarStatusIcon,
				Template: " %s █▓▒░",
				Attributes: term.Attributes{
					Fg: term.ColorWhite,
					Bg: term.ColorGray,
				},
			},
			{
				Type: plugin.BarAlignCenter,
			},
			{
				Type:     plugin.BarCommand,
				Template: "%s",
				Attributes: term.Attributes{
					Fg:    term.ColorWhite,
					Attrs: term.AttrBold,
				},
			},
			{
				Type:     plugin.BarAlignRight,
				Template: "  ",
			},
			{
				Type:     plugin.BarElapsed,
				Template: "░▒▓█ %s ",
				Attributes: term.Attributes{
					Fg: term.ColorWhite,
					Bg: term.ColorGray,
				},
			},
		},
	}
	assert.Equal(t, expectedBarConfig, barConfig)

	vteConfig := cfg.terminalConfig()
	assert.NotNil(t, vteConfig.ScheduleNextTick)
	vteConfig.ScheduleNextTick = nil
	assert.NotNil(t, vteConfig.Sounds)
	vteConfig.Sounds = nil
	assert.Equal(t, sounds.Info, *vteConfig.BellSound.Load())
	vteConfig.BellSound = nil
	assertTerminalSearchConfig(t, &vteConfig, cfg.standardResultAttr(),
		term.Attributes{Fg: term.ColorGreen, Bg: term.ColorTeal})
	expectedEmulatorConfig := vte.Config{
		CommandAndArgs:           []string{"sh"},
		Attributes:               term.Attributes{Fg: term.ColorWhite, Bg: term.ColorYellow},
		Clipboard:                cfg.clipboard(),
		ClipboardRegister:        clipboard.DefaultRegisterID,
		ClipboardAccess:          vte.ClipboardAccess{Read: true},
		SelectionAttributes:      term.Attributes{Fg: term.ColorGreen, Bg: term.ColorTeal},
		NeedsAttentionAttributes: term.Attributes{Attrs: term.AttrBlink, Fg: term.ColorRed},
		Modal:                    true,
		DynamicTabName:           true,
		MaxLines:                 999,
		Bell:                     []byte{0x07},
		MinWidth:                 defaultMinWidth,
	}
	assert.Equal(t, expectedEmulatorConfig, vteConfig)

	assert.True(t, cfg.tabStatusEnabled())
	assert.Equal(t, browser.TabStatusConfig{
		Spinner:    []rune("abc"),
		SpinnerFPS: 4,
		BlockedIcons: map[programstatus.Kind]rune{
			programstatus.KindNone:       'P',
			programstatus.KindPermission: 'P',
			programstatus.KindQuestion:   'Q',
			programstatus.KindAuth:       'A',
		},
		DoneIcon:  'D',
		ErrorIcon: 'E',
		ContentTab: browser.TabStatusStyle{
			Progress:        true,
			IdleIconAttr:    term.Attributes{Fg: term.ColorGreen},
			WorkingIconAttr: term.Attributes{Fg: term.ColorTeal},
			WorkingDoneAttr: term.Attributes{Fg: term.ColorLime},
			BlockedAttr:     term.Attributes{Fg: term.ColorOlive},
			BlockedIconAttr: term.Attributes{Fg: term.ColorMaroon},
			DoneAttr:        term.Attributes{Fg: term.ColorNavy},
			DoneIconAttr:    term.Attributes{Fg: term.ColorPurple},
			ErrorAttr:       term.Attributes{Fg: term.ColorFuchsia},
			ErrorIconAttr:   term.Attributes{Fg: term.ColorAqua},
		},
		WorkspaceTab: func() browser.TabStatusStyle {
			style := browser.DefaultTabStatusConfig().WorkspaceTab
			style.WorkingDoneAttr = term.Attributes{Fg: term.ColorBlue}
			style.BlockedAttr = term.Attributes{Fg: term.ColorWhite}
			style.ErrorIconAttr = term.Attributes{Fg: term.ColorBlack}
			return style
		}(),
	}, cfg.tabStatusConfig())
	assert.Equal(t, idestatus.NotifyConfig{
		States: map[programstatus.State]bool{
			programstatus.Blocked: true,
			programstatus.Error:   true,
		},
		Interval: 5 * time.Second,
		Messages: true,
		Sounds: map[programstatus.State]string{
			programstatus.Blocked: sounds.Warning,
			programstatus.Error:   sounds.Error,
			programstatus.Done:    "",
			programstatus.Working: sounds.Info,
		},
	}, cfg.tabStatusNotifyConfig())

	expectedPrompt := browser.PromptConfig{
		TextAttr:        term.Attributes{Fg: term.ColorTeal},
		HighlightAttr:   term.Attributes{Fg: term.GetColor("#f0f0f0"), Bg: term.ColorRed},
		HoverAttr:       term.Attributes{Fg: term.ColorNavy, Bg: term.ColorSilver},
		ClickedAttr:     term.Attributes{Fg: term.ColorWhite, Bg: term.ColorPurple},
		FieldAttr:       term.Attributes{Bg: term.ColorNavy},
		FocusFieldAttr:  term.Attributes{Fg: term.ColorWhite, Bg: term.ColorBlue},
		PlaceholderAttr: term.Attributes{Fg: term.ColorSilver, Attrs: term.AttrItalic},
		MinWidth:        browser.DefaultConfig().MinWidth,
	}
	assert.Equal(t, expectedPrompt, cfg.promptConfig())

	assert.Equal(t, term.Attributes{Bg: term.ColorRed,
		Fg: term.GetColor("#f0f0f0")}, cfg.vimResultAttr())

	assert.Equal(t, term.Attributes{Bg: term.ColorRed,
		Fg: term.GetColor("#f1f1f1")}, cfg.standardResultAttr())
	assert.Equal(t, term.Attributes{Bg: term.ColorMaroon,
		Fg: term.GetColor("#f7f7f7")}, cfg.emacsResultAttr())
	assert.Equal(t, term.Attributes{Bg: term.ColorTeal,
		Fg: term.ColorWhite}, cfg.emacsMessageBarAttr())
	assert.Equal(t, term.Attributes{Bg: term.ColorNavy,
		Fg: term.ColorSilver}, cfg.vimMessageBarAttr())

	expectedSyntaxConfig := syntax.DefaultConfig()
	expectedSyntaxConfig.Autoindent = false
	expectedSyntaxConfig.CaptureNamesAttributes["function"] = term.Attributes{
		Fg: term.ColorGreen, Bg: term.ColorYellow}
	syntaxConfig := cfg.syntaxConfig()
	assert.NotNil(t, syntaxConfig.ScheduleNextTick)
	syntaxConfig.ScheduleNextTick = nil
	expectedSyntaxConfig.ScheduleNextTick = nil
	assert.Equal(t, expectedSyntaxConfig, syntaxConfig)

	assert.Equal(t, term.Attributes{Bg: term.ColorGreen,
		Fg: term.GetColor("#f9f9f9")}, cfg.standardAttr())
	assert.Equal(t, term.Attributes{Bg: term.ColorBlue,
		Fg: term.GetColor("#f8f8f8")}, cfg.emacsAttr())
	assert.Equal(t, term.Attributes{Bg: term.ColorYellow,
		Fg: term.GetColor("#f2f2f2")}, cfg.vimAttr())

	assert.Equal(t, "vim", cfg.editorMode())
	os.Setenv("SHELL", "")

	wantMappings := map[handler.Sequence][][]string{
		{First: term.KeyComb{Ch: 'f'}}:                    {{"searchfile"}},
		{First: term.KeyComb{Ch: 'l'}}:                    {{"searchtext"}},
		{First: term.KeyComb{Ch: 'x', Mod: term.ModCtrl}}: {{"closeDoors"}},
		{
			First: term.KeyComb{Ch: 'x', Mod: term.ModCtrl},
			Last:  term.KeyComb{Ch: 'p', Mod: term.ModCtrl},
		}: {{"openAllDoors"}},
		{
			First: term.KeyComb{Ch: 'f'},
			Last:  term.KeyComb{Ch: 'p', Mod: term.ModCtrl},
		}: {{"openDoors", "small"}},
		{
			First: term.KeyComb{Ch: 'x', Mod: term.ModCtrl},
			Last:  term.KeyComb{Ch: '9'},
		}: {{"openDoors", "1"}, {"large", "2"}},
	}
	assert.Equal(t, wantMappings, cfg.commandKeyMappings())
	assert.False(t, cfg.autoRestore())

	assert.Len(t, cfg.extensions(), 1)
	extensionCfgStruct := cfg.extensions()["fuzzy_search"]
	assert.Equal(t, "fuzzy_search", extensionCfgStruct.id)
	cfg.cfg["workspace"].(map[string]any)["wallpaper_ascii"] = ""
	extensionCfgStruct.parent.cfg["workspace"].(map[string]any)["wallpaper_ascii"] = ""
	cfg.sounds = nil
	cfg.scheduleNextTick = nil
	extensionCfgStruct.parent.sounds = nil
	extensionCfgStruct.parent.scheduleNextTick = nil
	assert.Equal(t, &cfg, extensionCfgStruct.parent)

	extensionCfg, ok := extensionCfgStruct.config()
	require.True(t, ok)

	fileCfg, err := extensionCfg.GetConfig("file")
	require.NoError(t, err)
	cmd, err := fileCfg.GetString("command")
	require.NoError(t, err)
	assert.Equal(t, "ag -g \"\"", cmd)

	assert.NotZero(t, cfg.defaultAttr())
}

func TestConfigImageWallpapersWithAnEmptyRampUseTheDefaultRamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "white.png")
	white := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	white.Set(0, 0, color.White)
	f, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, png.Encode(f, white))
	require.NoError(t, f.Close())

	for _, key := range []string{"wallpaper_image", "wallpaper_image_ascii"} {
		t.Run(key, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"workspace": map[string]any{
					key:                            path,
					"wallpaper_density_characters": "",
				},
			}, errors: map[string]error{}}

			wallpaper := cfg.wallpaper()
			assert.Contains(t, cfg.errors, "workspace.wallpaper_density_characters")

			const width, height = 20, 4
			art := wallpaper.NewComponent()
			art.Resize(width, height)
			w := cell.NewBufferWriter(context.Background(), width, height)
			require.NotPanics(t, func() { art.Draw(w) })
			var drawn []rune
			for _, row := range w.RawCells() {
				for _, c := range row {
					if c.Ch != 0 && c.Ch != ' ' {
						drawn = append(drawn, c.Ch)
					}
				}
			}
			require.NotEmpty(t, drawn)
			assert.Equal(t, strings.Repeat("▓", len(drawn)), string(drawn))
		})
	}
}

func TestConfigWallpaperResolvesTheImagesThenTheTextThenTheLogo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "white.png")
	white := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	white.Set(0, 0, color.White)
	f, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, png.Encode(f, white))
	require.NoError(t, f.Close())
	largePath := filepath.Join(t.TempDir(), "large.png")
	f, err = os.Create(largePath)
	require.NoError(t, err)
	require.NoError(t, png.Encode(f, image.NewGray(image.Rect(0, 0, maxWallpaperImageSize+1, 1))))
	require.NoError(t, f.Close())

	logo := func(text string, fps int) Logo {
		return Logo{
			Wallpaper: browser.Wallpaper{NewComponent: func() browser.ComponentCloser {
				return browser.NopCloser(component.NewString(text))
			}},
			ShaderFPS: fps,
		}
	}
	logoA := logo("logo a", 1)

	cases := []struct {
		name      string
		workspace map[string]any
		logo      *Logo
		wantDrawn string
		// wantPicture are the cells of the pictures drawn, on cells of
		// 10x20 pixels.
		wantPicture []image.Rectangle
		wantFPS     int
		wantErrs    map[string]string
	}{
		{
			name:      "no wallpaper",
			workspace: map[string]any{},
		},
		{
			name:      "the logo",
			workspace: map[string]any{},
			logo:      &logoA,
			wantDrawn: "logoa",
			wantFPS:   1,
		},
		{
			name:      "the text over the logo",
			workspace: map[string]any{"wallpaper_ascii": "art"},
			logo:      &logoA,
			wantDrawn: "art",
		},
		{
			name:      "the text of the deprecated key",
			workspace: map[string]any{"wallpaper": "art"},
			logo:      &logoA,
			wantDrawn: "art",
		},
		{
			name: "the text over the text of the deprecated key",
			workspace: map[string]any{
				"wallpaper_ascii": "new", "wallpaper": "old",
			},
			logo:      &logoA,
			wantDrawn: "new",
		},
		{
			name: "the deprecated key under an empty text",
			workspace: map[string]any{
				"wallpaper_ascii": "", "wallpaper": "old",
			},
			logo:      &logoA,
			wantDrawn: "old",
		},
		{
			name: "the picture of an image over the text",
			workspace: map[string]any{
				"wallpaper_image": path, "wallpaper_ascii": "art",
			},
			logo:        &logoA,
			wantPicture: []image.Rectangle{image.Rect(8, 1, 12, 3)},
		},
		{
			name: "the picture of a section",
			workspace: map[string]any{
				"wallpaper_image": map[string]any{
					"path": path, "width": "100%", "height": 2, "fit": "fill",
				},
			},
			wantPicture: []image.Rectangle{image.Rect(0, 1, 20, 3)},
		},
		{
			name: "the picture over the ASCII art of an image",
			workspace: map[string]any{
				"wallpaper_image": path, "wallpaper_image_ascii": path,
			},
			wantPicture: []image.Rectangle{image.Rect(8, 1, 12, 3)},
		},
		{
			name: "the ASCII art of an image over the text",
			workspace: map[string]any{
				"wallpaper_image":       map[string]any{"path": ""},
				"wallpaper_image_ascii": path,
				"wallpaper_ascii":       "art",
			},
			wantDrawn: "▓",
		},
		{
			name:      "an image that is neither a path nor a section",
			workspace: map[string]any{"wallpaper_image": 42, "wallpaper_ascii": "art"},
			wantDrawn: "art",
			wantErrs: map[string]string{
				"workspace.wallpaper_image": "must be the path of an image or a section with its path",
			},
		},
		{
			name:      "an image that cannot be opened",
			workspace: map[string]any{"wallpaper_image_ascii": "/nonexistent.png", "wallpaper_ascii": "art"},
			wantDrawn: "art",
			wantErrs: map[string]string{
				"workspace.wallpaper_image_ascii": `open image "/nonexistent.png": ` +
					"open /nonexistent.png: no such file or directory",
			},
		},
		{
			name:      "a picture that cannot be opened",
			workspace: map[string]any{"wallpaper_image": "/nonexistent.png", "wallpaper_ascii": "art"},
			wantDrawn: "art",
			wantErrs: map[string]string{
				"workspace.wallpaper_image": `open image "/nonexistent.png": ` +
					"open /nonexistent.png: no such file or directory",
			},
		},
		{
			name:      "a picture too large to draw",
			workspace: map[string]any{"wallpaper_image": largePath, "wallpaper_ascii": "art"},
			wantDrawn: "art",
			wantErrs: map[string]string{
				"workspace.wallpaper_image": "image is 8193x1, larger than 8192x8192",
			},
		},
		{
			name: "empty values show the logo",
			workspace: map[string]any{
				"wallpaper_image": "", "wallpaper_image_ascii": "", "wallpaper_ascii": "",
				"wallpaper": "",
			},
			logo:      &logoA,
			wantDrawn: "logoa",
			wantFPS:   1,
		},
		{
			name: "empty values without a logo leave the window blank",
			workspace: map[string]any{
				"wallpaper_image": "", "wallpaper_image_ascii": "", "wallpaper_ascii": "",
				"wallpaper": "",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{
				cfg:    map[string]any{"workspace": tc.workspace},
				errors: map[string]error{},
				logo:   tc.logo,
			}

			const width, height = 20, 4
			wallpaper := cfg.wallpaper()
			comp := wallpaper.NewComponent()
			comp.Resize(width, height)
			ctx := cell.ContextWithPixelSize(context.Background(), cell.PixelSize{Width: 10, Height: 20})
			w := cell.NewBufferWriter(ctx, width, height)
			comp.Draw(w)
			// Collapses repeats so the cells of the image read as one.
			var drawn []rune
			for _, row := range w.RawCells() {
				for _, c := range row {
					if c.Ch != 0 && c.Ch != ' ' && (len(drawn) == 0 || drawn[len(drawn)-1] != c.Ch) {
						drawn = append(drawn, c.Ch)
					}
				}
			}
			assert.Equal(t, tc.wantDrawn, string(drawn))
			var pictures []image.Rectangle
			for _, img := range w.Images() {
				pictures = append(pictures, img.Visible())
			}
			assert.Equal(t, tc.wantPicture, pictures)
			assert.Equal(t, tc.wantFPS, cfg.intro().fps)
			errs := map[string]string{}
			for key, err := range cfg.errors {
				errs[key] = err.Error()
			}
			if tc.wantErrs == nil {
				tc.wantErrs = map[string]string{}
			}
			assert.Equal(t, tc.wantErrs, errs)
		})
	}
}

func TestConfigWallpaperScript(t *testing.T) {
	navy := map[string]any{"bg": "navy"}
	for _, tc := range []struct {
		name          string
		workspace     map[string]any
		normal, focus string
		wantErrs      []string
	}{
		{
			name:      "script",
			workspace: map[string]any{"wallpaper_script": "art"},
			normal:    "art",
		},
		{
			name:      "before the other wallpapers",
			workspace: map[string]any{"wallpaper_script": "art", "wallpaper_ascii": "text"},
			normal:    "art",
		},
		{
			name:      "blank script",
			workspace: map[string]any{"wallpaper_script": " \n", "wallpaper_ascii": "text"},
			normal:    "text",
		},
		{
			name:      "not a string",
			workspace: map[string]any{"wallpaper_script": 42, "wallpaper_ascii": "text"},
			normal:    "text",
			wantErrs:  []string{"workspace.wallpaper_script"},
		},
		{
			name:      "focus",
			workspace: map[string]any{"focus_wallpaper_script": "focus", "wallpaper_ascii": "text"},
			normal:    "text",
			focus:     "focus",
		},
		{
			name:      "focus takes the script",
			workspace: map[string]any{"wallpaper_script": "art", "focus_wallpaper_background_attr": navy},
			normal:    "art",
			focus:     "art",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The fake script prints itself.
			scripts := ansiart.NewScripts(func(_ context.Context, script string) ([]byte, error) {
				return []byte(script), nil
			}, nil, nil)
			cfg := ideConfig{
				cfg:              map[string]any{"workspace": tc.workspace},
				errors:           map[string]error{},
				wallpaperScripts: scripts,
			}
			wallpaper := cfg.wallpaper()
			assert.EventuallyWithT(t, func(c *assert.CollectT) {
				assert.Equal(c, tc.normal, drawnText(wallpaper))
				if tc.focus != "" && assert.NotNil(c, wallpaper.Focus) {
					assert.Equal(c, tc.focus, drawnText(*wallpaper.Focus))
				}
			}, 5*time.Second, time.Millisecond)
			assert.ElementsMatch(t, tc.wantErrs, slices.Collect(maps.Keys(cfg.errors)))
		})
	}
}

func TestConfigWallpaperScriptBackground(t *testing.T) {
	scripts := ansiart.NewScripts(func(context.Context, string) ([]byte, error) {
		return []byte("\x1b[41mx\x1b[0my"), nil
	}, nil, nil)
	cfg := ideConfig{
		cfg: map[string]any{"workspace": map[string]any{
			"wallpaper_script":          "art",
			"wallpaper_background_attr": map[string]any{"bg": "navy"},
		}},
		errors:           map[string]error{},
		wallpaperScripts: scripts,
	}
	wallpaper := cfg.wallpaper()
	// Drawn on the background, the art would lose its own.
	assert.Equal(t, term.Attributes{}, wallpaper.BackgroundAttr)
	comp := wallpaper.NewComponent()
	comp.Resize(2, 1)
	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		w := cell.NewBufferWriter(context.Background(), 2, 1)
		comp.Draw(w)
		row := w.RawCells()[0]
		assert.Equal(c, []rune{'x', 'y'}, []rune{row[0].Ch, row[1].Ch})
		assert.Equal(c, []term.Color{term.ColorMaroon, term.ColorNavy}, []term.Color{row[0].Bg, row[1].Bg})
	}, 5*time.Second, time.Millisecond)
}

func TestConfigWallpaperScriptReportsFailure(t *testing.T) {
	scripts := ansiart.NewScripts(func(context.Context, string) ([]byte, error) {
		return nil, errors.New("bash: exit status 127: figlett: command not found")
	}, nil, nil)
	scripts.Component("art", term.Attributes{})
	require.Eventually(t, func() bool { return scripts.Err("art") != nil }, 5*time.Second, time.Millisecond)
	cfg := ideConfig{
		cfg:              map[string]any{"workspace": map[string]any{"wallpaper_script": "art"}},
		errors:           map[string]error{},
		wallpaperScripts: scripts,
	}
	cfg.wallpaper()
	assert.EqualError(t, cfg.errors["workspace.wallpaper_script"],
		"bash: exit status 127: figlett: command not found")
}

func TestConfigWallpaperScriptWithoutScripts(t *testing.T) {
	cfg := ideConfig{
		cfg:    map[string]any{"workspace": map[string]any{"wallpaper_script": "art", "wallpaper_ascii": "text"}},
		errors: map[string]error{},
	}
	assert.Empty(t, drawnText(cfg.wallpaper()))
}

// drawnText returns the characters the component of w draws, without the
// spaces.
func drawnText(w browser.Wallpaper) string {
	comp := w.NewComponent()
	defer func() { _ = comp.Close() }()
	comp.Resize(10, 3)
	buf := cell.NewBufferWriter(context.Background(), 10, 3)
	comp.Draw(buf)
	var b strings.Builder
	for _, row := range buf.RawCells() {
		for _, c := range row {
			if c.Ch != 0 && c.Ch != ' ' {
				b.WriteRune(c.Ch)
			}
		}
	}
	return b.String()
}

func TestConfigLogoBackground(t *testing.T) {
	makeLogo := func(text string) func() browser.ComponentCloser {
		return func() browser.ComponentCloser { return browser.NopCloser(component.NewString(text)) }
	}
	solid := map[string]any{"bg": "navy"}
	for _, tc := range []struct {
		name      string
		workspace map[string]any
		noPlain   bool
		normal    string
		focus     string
	}{
		{"default", map[string]any{}, false, "glow", ""},
		{"solid", map[string]any{"wallpaper_background_attr": solid}, false, "plain", ""},
		{"no variant", map[string]any{"wallpaper_background_attr": solid}, true, "glow", ""},
		{"focus only", map[string]any{"focus_wallpaper_background_attr": solid}, false, "glow", "plain"},
		{"focus inherits", map[string]any{"wallpaper_background_attr": solid, "focus_wallpaper_attr": map[string]any{"fg": "red"}}, false, "plain", "plain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logo := Logo{Wallpaper: browser.Wallpaper{NewComponent: makeLogo("glow")}}
			if !tc.noPlain {
				logo.NewOnBackground = makeLogo("plain")
			}
			cfg := ideConfig{cfg: map[string]any{"workspace": tc.workspace}, errors: map[string]error{}, logo: &logo}
			wallpaper := cfg.wallpaper()
			require.Empty(t, cfg.errors)
			check := func(w browser.Wallpaper, want string) {
				c := w.NewComponent()
				defer c.Close()
				c.Resize(10, 1)
				out := term.NewStringWriter(10, 1)
				c.Draw(out)
				require.NoError(t, out.Flush())
				assert.Equal(t, want, strings.TrimSpace(out.String()))
			}
			check(wallpaper, tc.normal)
			if tc.focus == "" {
				assert.Nil(t, wallpaper.Focus)
			} else {
				require.NotNil(t, wallpaper.Focus)
				check(*wallpaper.Focus, tc.focus)
			}
		})
	}
}

func TestConfigWallpaperResolvesTheFocusWallpaper(t *testing.T) {
	logo := Logo{
		Wallpaper: browser.Wallpaper{NewComponent: func() browser.ComponentCloser {
			return browser.NopCloser(component.NewString("logo"))
		}},
		ShaderFPS: 1,
	}
	yellow := term.Attributes{Fg: term.ColorYellow}
	// drawn returns the text w draws and the cell of its first rune.
	drawn := func(w browser.Wallpaper) (string, term.Cell) {
		comp := w.NewComponent()
		comp.Resize(10, 1)
		sw := term.NewStringWriter(10, 1)
		comp.Draw(sw)
		require.NoError(t, sw.Flush())
		var first term.Cell
		for _, c := range sw.Cells() {
			if c.Ch != 0 && c.Ch != ' ' {
				first = c
				break
			}
		}
		return strings.TrimSpace(sw.String()), first
	}
	cases := []struct {
		name      string
		workspace map[string]any
		// wantFocus is the focus wallpaper's text, empty for none.
		wantFocus   string
		wantFocusFg term.Color
		wantFocusBg term.Color
		wantErr     string
	}{
		{
			name:      "no focus keys show the normal wallpaper",
			workspace: map[string]any{"wallpaper_ascii": "N"},
		},
		{
			name: "the focus text with the normal attributes",
			workspace: map[string]any{
				"wallpaper_ascii": "N", "focus_wallpaper_ascii": "F",
				"wallpaper_attr": map[string]any{"fg": "yellow"},
			},
			wantFocus:   "F",
			wantFocusFg: yellow.Fg,
		},
		{
			name: "a focus attribute alone restyles the normal text",
			workspace: map[string]any{
				"wallpaper_ascii":                 "N",
				"focus_wallpaper_background_attr": map[string]any{"bg": "navy"},
			},
			wantFocus:   "N",
			wantFocusBg: term.ColorNavy,
		},
		{
			name: "an empty focus text shows the logo",
			workspace: map[string]any{
				"wallpaper_ascii": "N", "focus_wallpaper_ascii": "",
			},
			wantFocus: "logo",
		},
		{
			name: "focus errors are reported under their own keys",
			workspace: map[string]any{
				"wallpaper_ascii": "N", "focus_wallpaper_image": "/nonexistent.png",
			},
			wantFocus: "logo",
			wantErr:   "workspace.focus_wallpaper_image",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{
				cfg:    map[string]any{"workspace": tc.workspace},
				errors: map[string]error{},
				logo:   &logo,
			}
			wallpaper := cfg.wallpaper()
			text, _ := drawn(wallpaper)
			assert.Equal(t, "N", text, "the normal wallpaper keeps the normal keys")
			assert.Equal(t, term.Attributes{}, wallpaper.BackgroundAttr)
			if tc.wantFocus == "" {
				assert.Nil(t, wallpaper.Focus)
			} else if assert.NotNil(t, wallpaper.Focus) {
				text, first := drawn(*wallpaper.Focus)
				assert.Equal(t, tc.wantFocus, text)
				assert.Equal(t, tc.wantFocusFg, first.Fg)
				assert.Equal(t, tc.wantFocusBg, first.Bg)
			}
			if tc.wantErr == "" {
				assert.Empty(t, cfg.errors)
			} else {
				assert.Len(t, cfg.errors, 1)
				assert.Contains(t, cfg.errors, tc.wantErr)
			}
		})
	}
}

func TestConfigWallpaperImageSection(t *testing.T) {
	const lengthErr = `must be a number of cells, such as 40, or a percentage of the ` +
		`window from 1% to 100%, such as "60%"`
	cases := []struct {
		name     string
		section  map[string]any
		want     imagecomp.Config
		wantErrs map[string]string
	}{
		{
			name:    "the defaults",
			section: map[string]any{},
			want:    defaultWallpaperImage,
		},
		{
			name:    "cells and percentages",
			section: map[string]any{"width": 40, "height": "100%", "fit": "cover"},
			want: imagecomp.Config{
				Width:  imagecomp.Length{N: 40},
				Height: imagecomp.Length{N: 100, Percent: true},
				Fit:    imagecomp.Cover,
			},
		},
		{
			name:    "cells written as a string",
			section: map[string]any{"width": "40", "height": int64(10), "fit": "fill"},
			want: imagecomp.Config{
				Width:  imagecomp.Length{N: 40},
				Height: imagecomp.Length{N: 10},
				Fit:    imagecomp.Fill,
			},
		},
		{
			name:    "invalid values keep the defaults",
			section: map[string]any{"width": "150%", "height": 0, "fit": "stretch"},
			want:    defaultWallpaperImage,
			wantErrs: map[string]string{
				"workspace.wallpaper_image.width":  lengthErr,
				"workspace.wallpaper_image.height": lengthErr,
				"workspace.wallpaper_image.fit": `unknown fit "stretch", ` +
					"expected one of: contain, cover, fill",
			},
		},
		{
			name:    "values of the wrong type keep the defaults",
			section: map[string]any{"width": true, "fit": 1},
			want:    defaultWallpaperImage,
			wantErrs: map[string]string{
				"workspace.wallpaper_image.width": lengthErr,
				"workspace.wallpaper_image.fit":   "type is invalid",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{errors: map[string]error{}}
			assert.Equal(t, tc.want, cfg.wallpaperImageConfig(config.MapConfig(tc.section), "wallpaper_image"))
			errs := map[string]string{}
			for key, err := range cfg.errors {
				errs[key] = err.Error()
			}
			if tc.wantErrs == nil {
				tc.wantErrs = map[string]string{}
			}
			assert.Equal(t, tc.wantErrs, errs)
		})
	}
}

func TestConfigDim(t *testing.T) {
	cases := []struct {
		name      string
		dim       any
		wantDim   bool
		wantBW    bool
		wantError bool
	}{
		{name: "true", dim: true, wantDim: true, wantBW: false},
		{name: "false", dim: false, wantDim: false, wantBW: false},
		{name: "b&w", dim: "b&w", wantDim: true, wantBW: true},
		{name: "bw", dim: "bw", wantDim: true, wantBW: true},
		{name: "invalid string falls back to default", dim: "nope", wantDim: true, wantBW: false, wantError: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"browser": map[string]any{
					"window_manager": map[string]any{
						"dim": tc.dim,
					},
				},
			}, errors: map[string]error{}}

			dim, bw := cfg.dim()
			assert.Equal(t, tc.wantDim, dim)
			assert.Equal(t, tc.wantBW, bw)

			wmCfg := cfg.windowManagerConfig()
			assert.Equal(t, tc.wantDim, wmCfg.Dim)
			assert.Equal(t, tc.wantBW, wmCfg.BW)

			if tc.wantError {
				assert.Contains(t, cfg.errors, "window_manager.dim")
			} else {
				assert.NotContains(t, cfg.errors, "window_manager.dim")
			}
		})
	}
}

func TestConfigWindowFrameGraphics(t *testing.T) {
	def := handler.DefaultWindowManagerConfig()
	cases := []struct {
		name      string
		key       string
		graphics  map[string]any
		want      component.FrameCharSetGraphics
		wantError string
	}{
		{
			name:     "frame charset",
			key:      "frame_charset",
			graphics: map[string]any{"topleft": "file:///frames/tl.png"},
			want:     component.FrameCharSetGraphics{TopLeft: "file:///frames/tl.png"},
		},
		{
			name:     "focus frame charset",
			key:      "focus_frame_charset",
			graphics: map[string]any{"verticalright": "https://example.com/right.png"},
			want:     component.FrameCharSetGraphics{VerticalRight: "https://example.com/right.png"},
		},
		{
			name:      "an invalid URI keeps the default",
			key:       "frame_charset",
			graphics:  map[string]any{"topleft": "ftp://example.com/tl.png"},
			wantError: `graphics.topleft: imageuri: unsupported scheme "ftp"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"browser": map[string]any{
					"window_manager": map[string]any{
						tc.key: map[string]any{"topleft": "╭", "graphics": tc.graphics},
					},
				},
			}, errors: map[string]error{}}

			wmCfg := cfg.windowManagerConfig()
			cs := wmCfg.FrameCharSet
			if tc.key == "focus_frame_charset" {
				cs = wmCfg.FocusFrameCharSet
			}
			assert.Equal(t, tc.want, cs.Graphics)
			assert.Nil(t, wmCfg.FrameGraphicsImages, "no images without ideConfig.images")
			errKey := "window_manager." + tc.key
			if tc.wantError == "" {
				assert.Equal(t, '╭', cs.TopLeft)
				assert.NotContains(t, cfg.errors, errKey)
				return
			}
			assert.Equal(t, def.FrameCharSet, cs)
			assert.ErrorContains(t, cfg.errors[errKey], tc.wantError)
		})
	}
}

func TestConfigOptionalFloatingCharsets(t *testing.T) {
	for _, key := range []string{"floating_frame_charset", "focus_floating_frame_charset", "focus_window_bar_charset"} {
		for _, tc := range []struct {
			name             string
			value            any
			present, invalid bool
		}{
			{name: "omitted"},
			{name: "empty", present: true, value: map[string]any{}},
			{name: "partial", present: true, value: map[string]any{"topleft": "X", "left": "X", "graphics": map[string]any{"mode": "overlay"}}},
			{name: "cleared", present: true, value: map[string]any{"graphics": map[string]any{"topleft": "", "left": ""}}},
			{name: "invalid table", present: true, invalid: true, value: true},
			{name: "invalid graphics", present: true, invalid: true, value: map[string]any{"graphics": true}},
			{name: "invalid URI", present: true, invalid: true, value: map[string]any{"graphics": map[string]any{"topleft": "ftp://bad/image.png", "left": "ftp://bad/image.png"}}},
			{name: "invalid mode", present: true, invalid: true, value: map[string]any{"graphics": map[string]any{"mode": "bad"}}},
		} {
			t.Run(key+"/"+tc.name, func(t *testing.T) {
				wm := map[string]any{
					"frame_charset":       map[string]any{"graphics": map[string]any{"topleft": "file:///normal.png"}},
					"focus_frame_charset": map[string]any{"graphics": map[string]any{"topleft": "file:///focus.png"}},
					"window_bar_charset":  map[string]any{"graphics": map[string]any{"left": "file:///bar.png", "outset": map[string]any{"top": 2, "sides": 1}}},
				}
				if key == "focus_floating_frame_charset" {
					wm["floating_frame_charset"] = map[string]any{"graphics": map[string]any{"topleft": "file:///floating.png"}}
				}
				if tc.present {
					wm[key] = tc.value
				}
				cfg := &ideConfig{cfg: map[string]any{"browser": map[string]any{"window_manager": wm}}, errors: map[string]error{}}
				got := cfg.windowManagerConfig()
				assert.Equal(t, "file:///normal.png", got.FrameCharSet.Graphics.TopLeft)
				assert.Equal(t, "file:///focus.png", got.FocusFrameCharSet.Graphics.TopLeft)
				assert.Equal(t, "file:///bar.png", got.WindowBarCharSet.Graphics.Left)
				var actual any
				var expected any
				switch key {
				case "floating_frame_charset", "focus_floating_frame_charset":
					p, base := got.FloatingFrameCharSet, got.FrameCharSet
					if key == "focus_floating_frame_charset" {
						p, base = got.FocusFloatingFrameCharSet, got.FocusFrameCharSet
					}
					if tc.name == "partial" {
						base.TopLeft = 'X'
						base.Graphics.Overlay = true
					}
					if tc.name == "cleared" {
						base.Graphics.TopLeft = ""
					}
					actual, expected = p, &base
				default:
					base := got.WindowBarCharSet
					if tc.name == "partial" {
						base.Left = 'X'
						base.Graphics.Overlay = true
					}
					if tc.name == "cleared" {
						base.Graphics.Left = ""
					}
					actual, expected = got.FocusWindowBarCharSet, &base
				}
				if !tc.present || tc.invalid {
					assert.Nil(t, actual)
				} else {
					assert.Equal(t, expected, actual)
				}
				if tc.invalid {
					assert.Contains(t, cfg.errors, "window_manager."+key)
				} else {
					assert.Empty(t, cfg.errors)
				}
			})
		}
	}
}

func TestConfigFocusWindowShaders(t *testing.T) {
	graphics := func(slots ...string) map[string]any {
		g := map[string]any{}
		for i := 0; i < len(slots); i += 2 {
			g[slots[i]] = slots[i+1]
		}
		return map[string]any{"graphics": g}
	}
	cases := []struct {
		name  string
		wm    map[string]any
		check func(t *testing.T, wm handler.WindowManagerConfig)
	}{
		{
			name: "pictures leave out the focus styles their tables leave out",
			wm: map[string]any{
				"frame_charset":       graphics("topleft", "file:///tl.png"),
				"window_bar_charset":  graphics("left", "file:///bar.png"),
				"background_graphics": map[string]any{"center": "file:///bg.png"},
				"scroll_bar_charset":  graphics("middle_char", "file:///bar.png"),
			},
			check: func(t *testing.T, wm handler.WindowManagerConfig) {
				assert.Equal(t, handler.DefaultWindowManagerConfig().FocusFrameCharSet, wm.FocusFrameCharSet)
				assert.Nil(t, wm.FocusWindowBarCharSet)
				assert.Nil(t, wm.FocusBackground)
				assert.Nil(t, wm.FocusScrollBarCharSet)
				assert.Nil(t, wm.FocusScrollBarHoverCharSet)
			},
		},
		{
			name: "shaders draw the focus their tables leave out",
			wm: map[string]any{
				"frame_charset": map[string]any{
					"topleft": "╭", "graphics": map[string]any{"shader": "file:///frame.kage"},
				},
				// As the defaults set it, with runes alone.
				"focus_frame_charset": map[string]any{"topleft": "┏"},
				"window_bar_charset":  graphics("left", "file:///bar.kage"),
				"background_graphics": map[string]any{"center": "file:///bg.kage#Glow=1"},
				"scroll_bar_charset":  graphics("middle_char", "file:///rail.kage"),
			},
			check: func(t *testing.T, wm handler.WindowManagerConfig) {
				assert.Equal(t, "file:///frame.kage", wm.FrameCharSet.Graphics.TopLeft, "the base is not focused")
				assert.Equal(t, '┏', wm.FocusFrameCharSet.TopLeft, "the focus frame keeps its runes")
				assert.Equal(t, "file:///frame.kage#Focused=1", wm.FocusFrameCharSet.Graphics.TopLeft)
				assert.Equal(t, "file:///frame.kage#Focused=1", wm.FocusFrameCharSet.Graphics.VerticalRight)
				assert.Nil(t, wm.FocusFloatingFrameCharSet, "a focused floating window keeps the focus frame")
				require.NotNil(t, wm.FocusWindowBarCharSet)
				assert.Equal(t, "file:///bar.kage#Focused=1", wm.FocusWindowBarCharSet.Graphics.Left)
				require.NotNil(t, wm.FocusBackground)
				assert.Equal(t, "file:///bg.kage#Focused=1&Glow=1", wm.FocusBackground.Graphics.Center)
				require.NotNil(t, wm.FocusScrollBarCharSet)
				assert.Equal(t, "file:///rail.kage#Focused=1", wm.FocusScrollBarCharSet.Graphics.Middle)
				require.NotNil(t, wm.FocusScrollBarHoverCharSet)
				assert.Equal(t, wm.ScrollBarHoverCharSet, *wm.FocusScrollBarHoverCharSet)
			},
		},
		{
			name: "a focus frame without a table takes the frame's shaders",
			wm:   map[string]any{"frame_charset": graphics("shader", "file:///frame.kage")},
			check: func(t *testing.T, wm handler.WindowManagerConfig) {
				want := handler.DefaultWindowManagerConfig().FocusFrameCharSet
				assert.Equal(t, want.TopLeft, wm.FocusFrameCharSet.TopLeft)
				assert.Equal(t, "file:///frame.kage#Focused=1", wm.FocusFrameCharSet.Graphics.TopLeft)
			},
		},
		{
			name: "an empty focus frame graphics table draws no images",
			wm: map[string]any{
				"frame_charset":       graphics("shader", "file:///frame.kage"),
				"focus_frame_charset": map[string]any{"graphics": map[string]any{}},
			},
			check: func(t *testing.T, wm handler.WindowManagerConfig) {
				assert.True(t, wm.FocusFrameCharSet.Graphics.Empty())
			},
		},
		{
			name: "focus tables tell the shaders they name and those they inherit",
			wm: map[string]any{
				"frame_charset": graphics("shader", "file:///frame.kage"),
				"focus_frame_charset": map[string]any{"graphics": map[string]any{
					"shader": "file:///focus.kage", "topleft": "file:///tl.png",
				}},
				"focus_floating_frame_charset": graphics("topleft", "file:///float.kage"),
				"window_bar_charset":           graphics("left", "file:///bar.kage"),
				"focus_window_bar_charset":     graphics("right", "file:///right.kage#Focused=0"),
				"background_graphics":          map[string]any{"center": "file:///bg.kage"},
				"focus_background_attr":        map[string]any{"bg": "red"},
				"scroll_bar_charset":           graphics("middle_char", "file:///rail.kage"),
				"focus_scroll_bar_charset":     graphics("hover_middle_char", "file:///hover.kage"),
			},
			check: func(t *testing.T, wm handler.WindowManagerConfig) {
				g := wm.FocusFrameCharSet.Graphics
				assert.Equal(t, "file:///tl.png", g.TopLeft)
				assert.Equal(t, "file:///focus.kage#Focused=1", g.TopRight)
				require.NotNil(t, wm.FocusFloatingFrameCharSet)
				g = wm.FocusFloatingFrameCharSet.Graphics
				assert.Equal(t, "file:///float.kage#Focused=1", g.TopLeft)
				assert.Equal(t, "file:///focus.kage#Focused=1", g.TopRight)
				require.NotNil(t, wm.FocusWindowBarCharSet)
				assert.Equal(t, "file:///bar.kage#Focused=1", wm.FocusWindowBarCharSet.Graphics.Left)
				assert.Equal(t, "file:///right.kage#Focused=0", wm.FocusWindowBarCharSet.Graphics.Right)
				require.NotNil(t, wm.FocusBackground)
				assert.Equal(t, "file:///bg.kage#Focused=1", wm.FocusBackground.Graphics.Center)
				assert.Equal(t, term.ColorRed, wm.FocusBackground.Attr.Bg)
				require.NotNil(t, wm.FocusScrollBarCharSet)
				assert.Equal(t, "file:///rail.kage#Focused=1", wm.FocusScrollBarCharSet.Graphics.Middle)
				require.NotNil(t, wm.FocusScrollBarHoverCharSet)
				assert.Equal(t, "file:///hover.kage#Focused=1&Hovered=1",
					wm.FocusScrollBarHoverCharSet.Graphics.Middle)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"browser": map[string]any{"window_manager": tc.wm},
			}, errors: map[string]error{}}
			before := fmt.Sprint(cfg.cfg)
			tc.check(t, cfg.windowManagerConfig())
			assert.Empty(t, cfg.errors)
			assert.Equal(t, before, fmt.Sprint(cfg.cfg), "the config is left unchanged")
		})
	}
}

func TestConfigFocusFrameShaderOverTheDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(
		"browser:\n  window_manager:\n    frame_charset:\n      graphics:\n        shader: file:///frame.kage\n"),
		0o600))
	cfg := ideConfig{errors: map[string]error{}}
	require.NoError(t, loadConfig(&cfg, path, "", nil,
		DefaultConfig{src: string(readRuneStar(t)), modal: true},
		sounds.Silent, term.ScheduleNextTick))

	wm := cfg.windowManagerConfig()
	assert.Equal(t, "file:///frame.kage", wm.FrameCharSet.Graphics.TopLeft)
	assert.Equal(t, "file:///frame.kage#Focused=1", wm.FocusFrameCharSet.Graphics.TopLeft,
		"the default focus_frame_charset sets runes alone")
	assert.Empty(t, cfg.errors)
}

func TestConfigFloatingHUDImageURIs(t *testing.T) {
	wm := map[string]any{}
	want := []string{}
	for _, key := range []string{"floating_frame_charset", "focus_floating_frame_charset", "focus_window_bar_charset"} {
		slots := []string{"topleft", "topright", "bottomleft", "bottomright", "horizontaltop", "horizontalbottom", "verticalleft", "verticalright"}
		if key == "focus_window_bar_charset" {
			slots = []string{"left", "horizontal", "right"}
		}
		g := map[string]any{}
		for _, slot := range slots {
			uri := "file:///" + key + "/" + slot + ".png"
			g[slot] = uri
			want = append(want, uri)
		}
		wm[key] = map[string]any{"graphics": g}
	}
	cfg := &ideConfig{cfg: map[string]any{"browser": map[string]any{"window_manager": wm}}, errors: map[string]error{}}
	var style hudStyle
	style.browser.WindowManager = cfg.windowManagerConfig()
	assert.ElementsMatch(t, want, style.imageURIs())
	assert.Empty(t, cfg.errors)
	clear(wm)
	style.browser.WindowManager = cfg.windowManagerConfig()
	assert.Empty(t, style.imageURIs(), "removing optional styles removes their image URIs")
}

func TestConfigWindowScrollBarCharset(t *testing.T) {
	every := map[string]any{
		"top_char": "▗", "middle_char": "▐", "bottom_char": "▝",
		"hover_top_char": "▄", "hover_middle_char": "█", "hover_bottom_char": "▀",
		"graphics": map[string]any{
			"mode":              "replace",
			"top_char":          "file:///bar/top.png",
			"middle_char":       "file:///bar/middle.png",
			"bottom_char":       "file:///bar/bottom.png",
			"hover_top_char":    "file:///bar/hover-top.png",
			"hover_middle_char": "file:///bar/hover-middle.png",
			"hover_bottom_char": "file:///bar/hover-bottom.png",
		},
	}
	cases := []struct {
		name       string
		wm         map[string]any
		want       component.ScrollBarCharSet
		wantHover  component.ScrollBarCharSet
		wantOutset int
		wantError  map[string]string
	}{
		{
			name: "unset is the frame's right edge",
			wm:   map[string]any{},
		},
		{
			name: "every key",
			wm:   map[string]any{"scroll_bar_charset": every},
			want: component.ScrollBarCharSet{
				Top: '▗', Middle: '▐', Bottom: '▝',
				Graphics: component.ScrollBarCharSetGraphics{
					Top:    "file:///bar/top.png",
					Middle: "file:///bar/middle.png",
					Bottom: "file:///bar/bottom.png",
				},
			},
			wantHover: component.ScrollBarCharSet{
				Top: '▄', Middle: '█', Bottom: '▀',
				Graphics: component.ScrollBarCharSetGraphics{
					Top:    "file:///bar/hover-top.png",
					Middle: "file:///bar/hover-middle.png",
					Bottom: "file:///bar/hover-bottom.png",
				},
			},
		},
		{
			name: "the older keys are the middle characters",
			wm: map[string]any{
				"scroll_bar_char": "|", "scroll_bar_hover_char": "X",
			},
			want:      component.ScrollBarCharSet{Middle: '|'},
			wantHover: component.ScrollBarCharSet{Middle: 'X'},
		},
		{
			name: "the older keys win over the charset",
			wm: map[string]any{
				"scroll_bar_char":    "|",
				"scroll_bar_charset": map[string]any{"middle_char": "▐", "top_char": "▗"},
			},
			want: component.ScrollBarCharSet{Top: '▗', Middle: '|'},
		},
		{
			name: "the hover graphics share the mode",
			wm: map[string]any{"scroll_bar_charset": map[string]any{
				"graphics": map[string]any{
					"mode": "overlay", "hover_middle_char": "file:///bar/hover.png",
				},
			}},
			want: component.ScrollBarCharSet{
				Graphics: component.ScrollBarCharSetGraphics{Overlay: true},
			},
			wantHover: component.ScrollBarCharSet{
				Graphics: component.ScrollBarCharSetGraphics{
					Middle: "file:///bar/hover.png", Overlay: true,
				},
			},
		},
		{
			name: "an invalid character is reported and skipped",
			wm: map[string]any{"scroll_bar_charset": map[string]any{
				"middle_char": true, "bottom_char": "▝",
			}},
			want: component.ScrollBarCharSet{Bottom: '▝'},
			wantError: map[string]string{
				"window_manager.scroll_bar_charset.middle_char": "",
			},
		},
		{
			name: "invalid graphics keep the characters",
			wm: map[string]any{"scroll_bar_charset": map[string]any{
				"middle_char": "▐",
				"graphics": map[string]any{
					"middle_char":       "file:///bar/middle.png",
					"hover_middle_char": "ftp://example.com/hover.png",
				},
			}},
			want: component.ScrollBarCharSet{Middle: '▐'},
			wantError: map[string]string{
				"window_manager.scroll_bar_charset": `graphics.hover_middle_char: imageuri: unsupported scheme "ftp"`,
			},
		},
		{
			name: "an outset stretches the images left",
			wm: map[string]any{"scroll_bar_charset": map[string]any{
				"graphics": map[string]any{
					"middle_char": "file:///bar/middle.png",
					"outset":      map[string]any{"left": 2},
				},
			}},
			want: component.ScrollBarCharSet{
				Graphics: component.ScrollBarCharSetGraphics{Middle: "file:///bar/middle.png"},
			},
			wantOutset: 2,
		},
		{
			name: "a negative outset is reported and skipped",
			wm: map[string]any{"scroll_bar_charset": map[string]any{
				"graphics": map[string]any{
					"middle_char": "file:///bar/middle.png",
					"outset":      map[string]any{"left": -1},
				},
			}},
			want: component.ScrollBarCharSet{
				Graphics: component.ScrollBarCharSetGraphics{Middle: "file:///bar/middle.png"},
			},
			wantError: map[string]string{
				"window_manager.scroll_bar_charset.graphics.outset.left": "expected 0 or more cells, got -1",
			},
		},
		{
			name: "a charset that is not a map is reported",
			wm:   map[string]any{"scroll_bar_charset": "▐"},
			wantError: map[string]string{
				"window_manager.scroll_bar_charset": "",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"browser": map[string]any{"window_manager": tc.wm},
			}, errors: map[string]error{}}

			wmCfg := cfg.windowManagerConfig()
			assert.Equal(t, tc.want, wmCfg.ScrollBarCharSet)
			assert.Equal(t, tc.wantHover, wmCfg.ScrollBarHoverCharSet)
			assert.Equal(t, tc.wantOutset, wmCfg.ScrollBarOutset)
			assert.Len(t, cfg.errors, len(tc.wantError))
			for key, msg := range tc.wantError {
				if assert.Contains(t, cfg.errors, key) {
					assert.ErrorContains(t, cfg.errors[key], msg)
				}
			}
		})
	}
}

func TestConfigFocusScrollBarCharset(t *testing.T) {
	cases := []struct {
		name      string
		wm        map[string]any
		want      *component.ScrollBarCharSet
		wantHover *component.ScrollBarCharSet
		wantError string
	}{
		{
			name: "unset keeps the normal one",
			wm: map[string]any{"scroll_bar_charset": map[string]any{
				"middle_char": "▐",
			}},
		},
		{
			name: "slots left out are the normal one's",
			wm: map[string]any{
				"scroll_bar_charset": map[string]any{
					"top_char": "▗", "middle_char": "▐", "hover_middle_char": "█",
					"graphics": map[string]any{
						"mode": "overlay", "middle_char": "file:///bar/middle.png",
					},
				},
				"focus_scroll_bar_charset": map[string]any{
					"middle_char": "┃",
					"graphics": map[string]any{
						"middle_char":       "file:///bar/focused-middle.png",
						"hover_middle_char": "file:///bar/focused-hover.png",
					},
				},
			},
			want: &component.ScrollBarCharSet{
				Top: '▗', Middle: '┃',
				Graphics: component.ScrollBarCharSetGraphics{
					Middle: "file:///bar/focused-middle.png", Overlay: true,
				},
			},
			wantHover: &component.ScrollBarCharSet{
				Middle: '█',
				Graphics: component.ScrollBarCharSetGraphics{
					Middle: "file:///bar/focused-hover.png", Overlay: true,
				},
			},
		},
		{
			name: "an empty URI clears a slot",
			wm: map[string]any{
				"scroll_bar_charset": map[string]any{"graphics": map[string]any{
					"middle_char": "file:///bar/middle.png",
				}},
				"focus_scroll_bar_charset": map[string]any{"graphics": map[string]any{
					"middle_char": "",
				}},
			},
			want:      &component.ScrollBarCharSet{},
			wantHover: &component.ScrollBarCharSet{},
		},
		{
			name: "invalid graphics are reported",
			wm: map[string]any{"focus_scroll_bar_charset": map[string]any{
				"middle_char": "┃",
				"graphics":    map[string]any{"middle_char": "ftp://example.com/x.png"},
			}},
			want:      &component.ScrollBarCharSet{Middle: '┃'},
			wantHover: &component.ScrollBarCharSet{},
			wantError: "window_manager.focus_scroll_bar_charset",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"browser": map[string]any{"window_manager": tc.wm},
			}, errors: map[string]error{}}

			wmCfg := cfg.windowManagerConfig()
			assert.Equal(t, tc.want, wmCfg.FocusScrollBarCharSet)
			assert.Equal(t, tc.wantHover, wmCfg.FocusScrollBarHoverCharSet)
			if tc.wantError == "" {
				assert.Empty(t, cfg.errors)
			} else {
				assert.Len(t, cfg.errors, 1)
				assert.Contains(t, cfg.errors, tc.wantError)
			}
		})
	}
}

func TestConfigWindowBackground(t *testing.T) {
	navy, teal := term.ColorNavy, term.ColorTeal
	cases := []struct {
		name      string
		wm        map[string]any
		want      tcomponent.WindowBackground
		wantFocus *tcomponent.WindowBackground
		wantError string
	}{
		{
			name: "unset draws no background",
			wm:   map[string]any{},
		},
		{
			name: "the colour and panel",
			wm: map[string]any{
				"background_attr": map[string]any{"bg": "navy", "fg": "teal", "attrs": "bold"},
				"background_graphics": map[string]any{
					"center": "file:///panel/center.png", "topleft": "file:///panel/tl.png",
					"fit": "tile",
				},
			},
			want: tcomponent.WindowBackground{
				Attr: term.Attributes{Fg: teal, Bg: navy},
				Graphics: tcomponent.BackgroundGraphics{
					Center: "file:///panel/center.png", TopLeft: "file:///panel/tl.png",
					Fit: term.ImageFitTile,
				},
			},
		},
		{
			name: "the focus keys inherit what they leave out",
			wm: map[string]any{
				"background_attr": map[string]any{"bg": "navy", "fg": "teal"},
				"background_graphics": map[string]any{
					"center": "file:///panel/center.png", "topleft": "file:///panel/tl.png",
					"fit": "tile",
				},
				"focus_background_attr": map[string]any{"bg": "teal"},
				"focus_background_graphics": map[string]any{
					"center": "file:///focused/center.png", "topleft": "",
				},
			},
			want: tcomponent.WindowBackground{
				Attr: term.Attributes{Fg: teal, Bg: navy},
				Graphics: tcomponent.BackgroundGraphics{
					Center: "file:///panel/center.png", TopLeft: "file:///panel/tl.png",
					Fit: term.ImageFitTile,
				},
			},
			wantFocus: &tcomponent.WindowBackground{
				Attr: term.Attributes{Fg: teal, Bg: teal},
				Graphics: tcomponent.BackgroundGraphics{
					Center: "file:///focused/center.png", Fit: term.ImageFitTile,
				},
			},
		},
		{
			name: "a focus key alone styles only the focused window",
			wm: map[string]any{
				"focus_background_attr": map[string]any{"bg": "navy"},
			},
			wantFocus: &tcomponent.WindowBackground{Attr: term.Attributes{Bg: navy}},
		},
		{
			name: "an unknown fit is reported",
			wm: map[string]any{"background_graphics": map[string]any{
				"center": "file:///panel/center.png", "fit": "contain",
			}},
			want: tcomponent.WindowBackground{
				Graphics: tcomponent.BackgroundGraphics{Center: "file:///panel/center.png"},
			},
			wantError: "window_manager.background_graphics.fit",
		},
		{
			name: "an invalid URI is reported",
			wm: map[string]any{"focus_background_graphics": map[string]any{
				"center": "ftp://example.com/x.png",
			}},
			wantFocus: &tcomponent.WindowBackground{},
			wantError: "window_manager.focus_background_graphics",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"browser": map[string]any{"window_manager": tc.wm},
			}, errors: map[string]error{}}

			wmCfg := cfg.windowManagerConfig()
			assert.Equal(t, tc.want, wmCfg.Background)
			assert.Equal(t, tc.wantFocus, wmCfg.FocusBackground)
			if tc.wantError == "" {
				assert.Empty(t, cfg.errors)
			} else {
				assert.Len(t, cfg.errors, 1)
				assert.Contains(t, cfg.errors, tc.wantError)
			}
		})
	}
}

func TestConfigWindowBarGraphics(t *testing.T) {
	def := handler.DefaultWindowManagerConfig().WindowBarCharSet
	cases := []struct {
		name      string
		charset   map[string]any
		want      tcomponent.WindowBarCharSet
		wantError map[string]string
	}{
		{
			name:    "runes alone draw no images",
			charset: map[string]any{"horizontal": "▀"},
			want:    tcomponent.WindowBarCharSet{Left: def.Left, Horizontal: '▀', Right: def.Right},
		},
		{
			name: "every slot",
			charset: map[string]any{"graphics": map[string]any{
				"mode":       "overlay",
				"left":       "file:///bar/left.png",
				"horizontal": "https://example.com/bar/middle.png",
				"right":      "file:///bar/right.png",
			}},
			want: tcomponent.WindowBarCharSet{
				Left: def.Left, Horizontal: def.Horizontal, Right: def.Right,
				Graphics: tcomponent.WindowBarGraphics{
					Left:       "file:///bar/left.png",
					Horizontal: "https://example.com/bar/middle.png",
					Right:      "file:///bar/right.png",
					Overlay:    true,
				},
			},
		},
		{
			name: "invalid graphics keep the runes",
			charset: map[string]any{
				"left":     "▛",
				"graphics": map[string]any{"left": "file:///bar/left.png", "right": "/bar/right.png"},
			},
			want: tcomponent.WindowBarCharSet{Left: '▛', Horizontal: def.Horizontal, Right: def.Right},
			wantError: map[string]string{
				"window_manager.window_bar_charset": `graphics.right: imageuri: unsupported scheme ""`,
			},
		},
		{
			name: "an outset stretches the ends",
			charset: map[string]any{"graphics": map[string]any{
				"left": "file:///bar/left.png",
				"outset": map[string]any{
					"top": 1, "bottom": 2.0, "sides": 4, "inward": 3, "horizontal_top": 1,
				},
			}},
			want: tcomponent.WindowBarCharSet{
				Left: def.Left, Horizontal: def.Horizontal, Right: def.Right,
				Graphics: tcomponent.WindowBarGraphics{
					Left: "file:///bar/left.png",
					Outset: tcomponent.WindowBarOutset{
						Top: 1, Bottom: 2, Sides: 4, Inward: 3, HorizontalTop: 1,
					},
				},
			},
		},
		{
			name: "invalid outset sides are reported and skipped",
			charset: map[string]any{"graphics": map[string]any{
				"left": "file:///bar/left.png",
				"outset": map[string]any{
					"top": -1, "bottom": "one", "sides": 2, "inward": -2, "horizontal_top": -3,
				},
			}},
			want: tcomponent.WindowBarCharSet{
				Left: def.Left, Horizontal: def.Horizontal, Right: def.Right,
				Graphics: tcomponent.WindowBarGraphics{
					Left:   "file:///bar/left.png",
					Outset: tcomponent.WindowBarOutset{Sides: 2},
				},
			},
			wantError: map[string]string{
				"window_manager.window_bar_charset.graphics.outset.top":            "expected 0 or more cells, got -1",
				"window_manager.window_bar_charset.graphics.outset.bottom":         config.ErrInvalidType.Error(),
				"window_manager.window_bar_charset.graphics.outset.inward":         "expected 0 or more cells, got -2",
				"window_manager.window_bar_charset.graphics.outset.horizontal_top": "expected 0 or more cells, got -3",
			},
		},
		{
			name: "an outset that is not a map is reported",
			charset: map[string]any{"graphics": map[string]any{
				"left": "file:///bar/left.png", "outset": 1,
			}},
			want: tcomponent.WindowBarCharSet{
				Left: def.Left, Horizontal: def.Horizontal, Right: def.Right,
				Graphics: tcomponent.WindowBarGraphics{Left: "file:///bar/left.png"},
			},
			wantError: map[string]string{
				"window_manager.window_bar_charset.graphics.outset": config.ErrInvalidType.Error(),
			},
		},
		{
			name: "a corner width widens the ends",
			charset: map[string]any{"graphics": map[string]any{
				"left": "file:///bar/left.png", "corner_width": 2,
			}},
			want: tcomponent.WindowBarCharSet{
				Left: def.Left, Horizontal: def.Horizontal, Right: def.Right,
				Graphics: tcomponent.WindowBarGraphics{Left: "file:///bar/left.png", CornerWidth: 2},
			},
		},
		{
			name: "an invalid corner width is reported and skipped",
			charset: map[string]any{"graphics": map[string]any{
				"left": "file:///bar/left.png", "corner_width": -1,
			}},
			want: tcomponent.WindowBarCharSet{
				Left: def.Left, Horizontal: def.Horizontal, Right: def.Right,
				Graphics: tcomponent.WindowBarGraphics{Left: "file:///bar/left.png"},
			},
			wantError: map[string]string{
				"window_manager.window_bar_charset.graphics.corner_width": "expected 0 or more cells, got -1",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{
				"browser": map[string]any{"window_manager": map[string]any{
					"window_bar_charset": tc.charset,
				}},
			}, errors: map[string]error{}}

			assert.Equal(t, tc.want, cfg.windowManagerConfig().WindowBarCharSet)
			assert.Len(t, cfg.errors, len(tc.wantError))
			for key, msg := range tc.wantError {
				if assert.Contains(t, cfg.errors, key) {
					assert.ErrorContains(t, cfg.errors[key], msg)
				}
			}
		})
	}
}

func TestLoadEmbededConfig(t *testing.T) {
	var cfg ideConfig
	err := loadConfig(&cfg, "nonExistent", "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.NoError(t, err)
}

func TestConfigPromptImages(t *testing.T) {
	idle := map[string]any{
		"left":   "file:///btn/left.png",
		"middle": "file:///btn/middle.png",
		"right":  "file:///btn/right.png",
	}
	idleImage := browser.PromptButtonImage{
		Left:   "file:///btn/left.png",
		Middle: "file:///btn/middle.png",
		Right:  "file:///btn/right.png",
	}
	cases := []struct {
		name      string
		images    any
		want      browser.PromptImages
		wantError map[string]string
	}{
		{name: "no images", want: browser.PromptImages{}},
		{
			name: "every state and an outset",
			images: map[string]any{
				"idle":     idle,
				"selected": map[string]any{"middle": "https://example.com/sel.png"},
				"hover":    map[string]any{"left": "file:///btn/hover.png"},
				"pressed":  map[string]any{"right": "file:///btn/pressed.png"},
				"outset":   map[string]any{"top": 1, "bottom": 2.0, "sides": 3},
			},
			want: browser.PromptImages{
				Idle:     idleImage,
				Selected: browser.PromptButtonImage{Middle: "https://example.com/sel.png"},
				Hover:    browser.PromptButtonImage{Left: "file:///btn/hover.png"},
				Pressed:  browser.PromptButtonImage{Right: "file:///btn/pressed.png"},
				Outset:   component.ButtonOutset{Top: 1, Bottom: 2, Sides: 3},
			},
		},
		{
			name:   "states left out fall back to idle",
			images: map[string]any{"idle": idle},
			want:   browser.PromptImages{Idle: idleImage},
		},
		{
			name: "other states need idle",
			images: map[string]any{
				"hover": map[string]any{"left": "file:///btn/hover.png"},
			},
			wantError: map[string]string{
				"prompt.images.idle": "expected images for idle buttons",
			},
		},
		{
			name: "an invalid URI draws no images",
			images: map[string]any{
				"idle":  idle,
				"hover": map[string]any{"left": "/btn/hover.png"},
			},
			wantError: map[string]string{
				"prompt.images": `hover.left: imageuri: unsupported scheme ""`,
			},
		},
		{
			name: "an invalid outset side is reported and skipped",
			images: map[string]any{
				"idle":   idle,
				"outset": map[string]any{"top": -1, "bottom": "one", "sides": 2},
			},
			want: browser.PromptImages{
				Idle:   idleImage,
				Outset: component.ButtonOutset{Sides: 2},
			},
			wantError: map[string]string{
				"prompt.images.outset.top":    "expected 0 or more cells, got -1",
				"prompt.images.outset.bottom": config.ErrInvalidType.Error(),
			},
		},
		{
			name:   "images that are not a map are reported",
			images: "file:///btn.png",
			wantError: map[string]string{
				"prompt.images": config.ErrInvalidType.Error(),
			},
		},
		{
			name:   "one shader draws every state, told which",
			images: map[string]any{"shader": "file:///btn.kage"},
			want: browser.PromptImages{
				Idle:     browser.PromptButtonImage{Whole: "file:///btn.kage"},
				Selected: browser.PromptButtonImage{Whole: "file:///btn.kage#Selected=1"},
				Hover:    browser.PromptButtonImage{Whole: "file:///btn.kage#Hovered=1"},
				Pressed:  browser.PromptButtonImage{Whole: "file:///btn.kage#Hovered=1&Pressed=1"},
			},
		},
		{
			name: "the uniforms of the table reach every shader, under a state's own",
			images: map[string]any{
				"shader":   "file:///btn.kage",
				"uniforms": map[string]any{"Radius": 4, "Glow": 0.5},
				"hover":    map[string]any{"uniforms": map[string]any{"Glow": 1}},
				"pressed": map[string]any{
					"shader": "file:///pressed.kage#Pressed=0", "left": "file:///btn/left.kage",
				},
			},
			want: browser.PromptImages{
				Idle:     browser.PromptButtonImage{Whole: "file:///btn.kage#Glow=0.5&Radius=4"},
				Selected: browser.PromptButtonImage{Whole: "file:///btn.kage#Glow=0.5&Radius=4&Selected=1"},
				Hover:    browser.PromptButtonImage{Whole: "file:///btn.kage#Glow=1&Hovered=1&Radius=4"},
				Pressed: browser.PromptButtonImage{
					Whole: "file:///pressed.kage#Glow=0.5&Hovered=1&Pressed=0&Radius=4",
					Left:  "file:///btn/left.kage#Glow=0.5&Hovered=1&Pressed=1&Radius=4",
				},
			},
		},
		{
			name: "a state with images of its own and no shader drops the table's",
			images: map[string]any{
				"shader": "file:///btn.kage",
				"idle":   idle,
				"hover":  map[string]any{"middle": ""},
			},
			want: browser.PromptImages{
				Idle:     idleImage,
				Selected: browser.PromptButtonImage{Whole: "file:///btn.kage#Selected=1"},
				Pressed:  browser.PromptButtonImage{Whole: "file:///btn.kage#Hovered=1&Pressed=1"},
			},
		},
		{
			name: "an empty shader clears the table's",
			images: map[string]any{
				"shader":   "file:///btn.kage",
				"selected": map[string]any{"shader": ""},
			},
			want: browser.PromptImages{
				Idle:    browser.PromptButtonImage{Whole: "file:///btn.kage"},
				Hover:   browser.PromptButtonImage{Whole: "file:///btn.kage#Hovered=1"},
				Pressed: browser.PromptButtonImage{Whole: "file:///btn.kage#Hovered=1&Pressed=1"},
			},
		},
		{
			name:   "a shader that is a picture is reported",
			images: map[string]any{"shader": "file:///btn.png"},
			wantError: map[string]string{
				"prompt.images": "images.shader: expected the URI of a .kage shader",
			},
		},
		{
			name: "a uniform that Rune sets is reported",
			images: map[string]any{
				"shader": "file:///btn.kage",
				"hover":  map[string]any{"uniforms": map[string]any{"Frame": 1}},
			},
			wantError: map[string]string{
				"prompt.images": "hover.uniforms.Frame: is set by Rune",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prompt := map[string]any{}
			if tc.images != nil {
				prompt["images"] = tc.images
			}
			cfg := &ideConfig{cfg: map[string]any{
				"browser": map[string]any{"prompt": prompt},
			}, errors: map[string]error{}}

			assert.Equal(t, tc.want, cfg.promptConfig().Images)
			assert.Len(t, cfg.errors, len(tc.wantError))
			for key, msg := range tc.wantError {
				if assert.Contains(t, cfg.errors, key) {
					assert.ErrorContains(t, cfg.errors[key], msg)
				}
			}
		})
	}
}

func TestConfigHUDStyle(t *testing.T) {
	cases := []struct {
		name     string
		cfg      map[string]any
		check    func(t *testing.T, s hudStyle)
		wantURIs []string
		// wantErr is the key of the only config error.
		wantErr string
	}{
		{
			name: "no HUD keys draw no images",
			cfg:  map[string]any{},
			check: func(t *testing.T, s hudStyle) {
				def := handler.DefaultWindowManagerConfig()
				assert.Equal(t, def.FrameCharSet, s.browser.WindowManager.FrameCharSet)
				assert.Nil(t, s.commandPromptFrame)
				assert.Equal(t, text.StatusBarStyle{}, s.statusBar)
				assert.Empty(t, s.statusBarImages())
			},
		},
		{
			name: "frames",
			cfg: map[string]any{"browser": map[string]any{
				"window_manager": map[string]any{
					"frame_attr":       map[string]any{"fg": "blue"},
					"focus_frame_attr": map[string]any{"fg": "purple"},
					"frame_charset": map[string]any{
						"topleft":  "╭",
						"graphics": map[string]any{"topleft": "file:///frame/tl.png"},
					},
					"focus_frame_charset": map[string]any{
						"graphics": map[string]any{"verticalright": "file:///focus/r.png"},
					},
				},
				"frameunion_charset": map[string]any{"top": "┬"},
			}},
			check: func(t *testing.T, s hudStyle) {
				wm := s.browser.WindowManager
				assert.Equal(t, term.ColorBlue, wm.FrameAttr.Fg)
				assert.Equal(t, term.ColorPurple, wm.FocusFrameAttr.Fg)
				assert.Equal(t, '╭', wm.FrameCharSet.TopLeft)
				assert.Equal(t, "file:///focus/r.png", wm.FocusFrameCharSet.Graphics.VerticalRight)
				union := s.browser.FrameUnionCharSet
				assert.Equal(t, wm.FrameCharSet, union.FrameCharSet)
				assert.Equal(t, '┬', union.Top)
				assert.Nil(t, wm.FrameGraphicsImages)
			},
			wantURIs: []string{"file:///focus/r.png", "file:///frame/tl.png"},
		},
		{
			name: "scroll bar",
			cfg: map[string]any{"browser": map[string]any{"window_manager": map[string]any{
				"scroll_bar_attr": map[string]any{"fg": "red"},
				"scroll_bar_charset": map[string]any{"graphics": map[string]any{
					"middle_char":       "file:///bar/middle.png",
					"hover_middle_char": "file:///bar/hover.png",
					"outset":            map[string]any{"left": 2},
				}},
			}}},
			check: func(t *testing.T, s hudStyle) {
				wm := s.browser.WindowManager
				assert.Equal(t, term.ColorRed, wm.ScrollBarAttr.Fg)
				assert.Equal(t, 2, wm.ScrollBarOutset)
			},
			wantURIs: []string{"file:///bar/hover.png", "file:///bar/middle.png"},
		},
		{
			name: "one scroll bar shader draws its hover and the focus too",
			cfg: map[string]any{"browser": map[string]any{"window_manager": map[string]any{
				"scroll_bar_charset": map[string]any{"graphics": map[string]any{
					"shader":   "file:///bar.kage",
					"uniforms": map[string]any{"Tint": "red"},
				}},
			}}},
			check: func(t *testing.T, s hudStyle) {
				wm := s.browser.WindowManager
				require.NotNil(t, wm.FocusScrollBarCharSet)
				require.NotNil(t, wm.FocusScrollBarHoverCharSet)
				assert.Equal(t, "file:///bar.kage#Focused=1&Tint=red", wm.FocusScrollBarCharSet.Graphics.Middle)
				assert.Equal(t, "file:///bar.kage#Focused=1&Hovered=1&Tint=red",
					wm.FocusScrollBarHoverCharSet.Graphics.Middle)
			},
			wantURIs: []string{
				"file:///bar.kage#Focused=1&Hovered=1&Tint=red", "file:///bar.kage#Focused=1&Tint=red",
				"file:///bar.kage#Hovered=1&Tint=red", "file:///bar.kage#Tint=red",
			},
		},
		{
			name: "window backgrounds and the focus scroll bar",
			cfg: map[string]any{"browser": map[string]any{"window_manager": map[string]any{
				"background_graphics": map[string]any{"center": "file:///panel/normal.png"},
				"focus_background_graphics": map[string]any{
					"topleft": "file:///panel/focused-tl.png",
				},
				"focus_scroll_bar_charset": map[string]any{"graphics": map[string]any{
					"middle_char":       "file:///bar/focused.png",
					"hover_middle_char": "file:///bar/focused-hover.png",
				}},
			}}},
			check: func(t *testing.T, s hudStyle) {
				wm := s.browser.WindowManager
				require.NotNil(t, wm.FocusBackground)
				assert.Equal(t, "file:///panel/normal.png", wm.FocusBackground.Graphics.Center)
			},
			wantURIs: []string{
				"file:///bar/focused-hover.png", "file:///bar/focused.png",
				"file:///panel/focused-tl.png", "file:///panel/normal.png",
			},
		},
		{
			name: "window bar",
			cfg: map[string]any{"browser": map[string]any{"window_manager": map[string]any{
				"close_icon":      "x",
				"close_icon_attr": map[string]any{"fg": "red"},
				"window_bar_charset": map[string]any{"graphics": map[string]any{
					"left": "file:///bar/left.png", "right": "file:///bar/right.png",
				}},
			}}},
			check: func(t *testing.T, s hudStyle) {
				wm := s.browser.WindowManager
				assert.Equal(t, 'x', wm.CloseIcon)
				assert.Equal(t, term.ColorRed, wm.CloseIconAttr.Fg)
			},
			wantURIs: []string{"file:///bar/left.png", "file:///bar/right.png"},
		},
		{
			name: "the command prompt falls back to the window frame",
			cfg: map[string]any{"browser": map[string]any{"window_manager": map[string]any{
				"frame_charset": map[string]any{"graphics": map[string]any{
					"horizontalbottom": "file:///frame/bottom.png",
				}},
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.Nil(t, s.commandPromptFrame)
				assert.Equal(t, "file:///frame/bottom.png", s.commandPromptSeparator.Graphics.Horizontal)
			},
			wantURIs: []string{"file:///frame/bottom.png"},
		},
		{
			name: "the command prompt frame and separator",
			cfg: map[string]any{"command": map[string]any{
				"frame_charset": map[string]any{"graphics": map[string]any{
					"topleft": "file:///prompt/tl.png",
				}},
				"separator_charset": map[string]any{"graphics": map[string]any{
					"left": "file:///prompt/sep.png",
				}},
			}},
			check: func(t *testing.T, s hudStyle) {
				require.NotNil(t, s.commandPromptFrame)
				assert.Equal(t, "file:///prompt/tl.png", s.commandPromptFrame.Graphics.TopLeft)
				assert.Equal(t, "file:///prompt/sep.png", s.commandPromptSeparator.Graphics.Left)
			},
			wantURIs: []string{"file:///prompt/sep.png", "file:///prompt/tl.png"},
		},
		{
			name: "prompt buttons",
			cfg: map[string]any{"browser": map[string]any{"prompt": map[string]any{
				"text_attr":  map[string]any{"fg": "green"},
				"hover_attr": map[string]any{"fg": "yellow"},
				"images": map[string]any{
					"idle": map[string]any{
						"left": "file:///btn/left.png", "middle": "file:///btn/middle.png",
					},
					"hover": map[string]any{"left": "file:///btn/left.png"},
				},
			}}},
			check: func(t *testing.T, s hudStyle) {
				prompt := s.browser.Prompt
				assert.Equal(t, term.ColorGreen, prompt.TextAttr.Fg)
				assert.Equal(t, term.ColorYellow, prompt.HoverAttr.Fg)
			},
			wantURIs: []string{"file:///btn/left.png", "file:///btn/middle.png"},
		},
		{
			name: "tab style",
			cfg: map[string]any{"animations": map[string]any{
				"active_content_tab": map[string]any{"shader": "blaze", "fps": 12, "loop": "500ms", "outset": 2},
			}, "browser": map[string]any{
				"focus_tab_attr":           map[string]any{"fg": "green"},
				"non_focus_tab_attr":       map[string]any{"fg": "red"},
				"focus_tab_icon_attr":      map[string]any{"fg": "yellow"},
				"non_focus_tab_icon_attr":  map[string]any{"fg": "blue"},
				"focus_tab_highlight_attr": map[string]any{"fg": "purple"},
				"focus_tab_highlight_char": "▔",
				"hover_tab_attr":           map[string]any{"fg": "white", "flags": "bold"},
				"tab_images": map[string]any{
					"focus":        map[string]any{"middle": "file:///tab/focus.png"},
					"focus_window": map[string]any{"middle": "file:///tab/window.png"},
					"non_focus":    map[string]any{"left": "file:///tab/l.png", "right": "file:///tab/r.png"},
					"hover":        map[string]any{"middle": "file:///tab/hover.png"},
					"pressed":      map[string]any{"middle": "file:///tab/pressed.png"},
					"outset":       map[string]any{"sides": 1},
				},
				"focus_tab_highlight_graphics": map[string]any{
					"mode": "overlay", "horizontal": "file:///tab/hl.png", "right": "file:///tab/r.png",
				},
				"tab_sounds": map[string]any{"hover": "tick", "click": "info"},
			}},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, browser.TabStyle{
					FocusTabAttr:          term.Attributes{Fg: term.ColorGreen},
					NonFocusTabAttr:       term.Attributes{Fg: term.ColorRed},
					FocusTabIconAttr:      term.Attributes{Fg: term.ColorYellow},
					NonFocusTabIconAttr:   term.Attributes{Fg: term.ColorBlue},
					FocusTabHighlightAttr: term.Attributes{Fg: term.ColorPurple},
					FocusTabHighlightChar: '▔',
					HoverTabAttr:          term.Attributes{Fg: term.ColorWhite, Attrs: term.AttrBold},
					Images: browser.TabImages{
						PromptImages: browser.PromptImages{
							Idle:     browser.PromptButtonImage{Left: "file:///tab/l.png", Right: "file:///tab/r.png"},
							Selected: browser.PromptButtonImage{Middle: "file:///tab/focus.png"},
							Hover:    browser.PromptButtonImage{Middle: "file:///tab/hover.png"},
							Pressed:  browser.PromptButtonImage{Middle: "file:///tab/pressed.png"},
							Outset:   component.ButtonOutset{Sides: 1},
						},
						FocusWindow: browser.PromptButtonImage{Middle: "file:///tab/window.png"},
					},
					HighlightGraphics: tcomponent.LineGraphics{
						Middle: "file:///tab/hl.png", End: "file:///tab/r.png", Overlay: true,
					},
					Sounds: handler.TabSounds{Hover: "tick", Click: "info"},
					ActiveTab: handler.TabEffect{
						Shader: "blaze", FPS: 12, Loop: 500 * time.Millisecond, Outset: 2,
					},
				}, s.browser.Tabs)
			},
			wantURIs: []string{
				"file:///tab/focus.png", "file:///tab/hl.png", "file:///tab/hover.png",
				"file:///tab/l.png", "file:///tab/pressed.png", "file:///tab/r.png",
				"file:///tab/window.png",
			},
		},
		{
			name: "only focus tab images",
			cfg: map[string]any{"browser": map[string]any{"tab_images": map[string]any{
				"focus": map[string]any{"middle": "file:///tab/focus.png"},
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, browser.TabImages{PromptImages: browser.PromptImages{
					Selected: browser.PromptButtonImage{Middle: "file:///tab/focus.png"},
				}}, s.browser.Tabs.Images)
			},
			wantURIs: []string{"file:///tab/focus.png"},
		},
		{
			name: "only focus_window tab images",
			cfg: map[string]any{"browser": map[string]any{"tab_images": map[string]any{
				"focus_window": map[string]any{"middle": "file:///tab/window.png"},
				"outset":       map[string]any{"top": 1},
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, browser.TabImages{
					PromptImages: browser.PromptImages{Outset: component.ButtonOutset{Top: 1}},
					FocusWindow:  browser.PromptButtonImage{Middle: "file:///tab/window.png"},
				}, s.browser.Tabs.Images)
			},
			wantURIs: []string{"file:///tab/window.png"},
		},
		{
			name: "one tab shader draws every tab, told its state",
			cfg: map[string]any{"browser": map[string]any{"tab_images": map[string]any{
				"shader": "file:///tab.kage",
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, browser.TabImages{
					PromptImages: browser.PromptImages{
						Idle:     browser.PromptButtonImage{Whole: "file:///tab.kage"},
						Selected: browser.PromptButtonImage{Whole: "file:///tab.kage#Selected=1"},
						Hover:    browser.PromptButtonImage{Whole: "file:///tab.kage#Hovered=1"},
						Pressed:  browser.PromptButtonImage{Whole: "file:///tab.kage#Hovered=1&Pressed=1"},
					},
					FocusWindow: browser.PromptButtonImage{Whole: "file:///tab.kage#Focused=1&Selected=1"},
				}, s.browser.Tabs.Images)
			},
			wantURIs: []string{
				"file:///tab.kage", "file:///tab.kage#Focused=1&Selected=1", "file:///tab.kage#Hovered=1",
				"file:///tab.kage#Hovered=1&Pressed=1", "file:///tab.kage#Selected=1",
			},
		},
		{
			name: "an invalid tab image draws no tab images",
			cfg: map[string]any{"browser": map[string]any{"tab_images": map[string]any{
				"focus":     map[string]any{"middle": "ftp://example.com/focus.png"},
				"non_focus": map[string]any{"middle": "file:///tab/idle.png"},
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.True(t, s.browser.Tabs.Images.Empty())
			},
			wantErr: "browser.tab_images",
		},
		{
			name: "an invalid focus_window image draws no tab images",
			cfg: map[string]any{"browser": map[string]any{"tab_images": map[string]any{
				"focus":        map[string]any{"middle": "file:///tab/focus.png"},
				"focus_window": map[string]any{"middle": "ftp://example.com/window.png"},
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.True(t, s.browser.Tabs.Images.Empty())
			},
			wantErr: "browser.tab_images",
		},
		{
			name: "an invalid tab highlight image draws no highlight images",
			cfg: map[string]any{"browser": map[string]any{"focus_tab_highlight_graphics": map[string]any{
				"horizontal": "file:///tab/hl.png", "mode": "sideways",
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.True(t, s.browser.Tabs.HighlightGraphics.Empty())
			},
			wantErr: "browser.focus_tab_highlight_graphics",
		},
		{
			name: "workspace bar style",
			cfg: map[string]any{
				"animations": map[string]any{
					"active_workspace_tab": map[string]any{"shader": "burn", "fps": 8, "loop": "2s", "outset": 3},
				},
				"browser": map[string]any{
					"focus_tab_attr":           map[string]any{"fg": "green"},
					"non_focus_tab_attr":       map[string]any{"fg": "red"},
					"focus_tab_icon_attr":      map[string]any{"fg": "yellow"},
					"non_focus_tab_icon_attr":  map[string]any{"fg": "blue"},
					"focus_tab_highlight_attr": map[string]any{"fg": "purple"},
					"focus_tab_highlight_char": "▔",
					"hover_tab_attr":           map[string]any{"fg": "white"},
					"tab_images": map[string]any{
						"focus": map[string]any{"middle": "file:///tab/focus.png"},
					},
					"tab_sounds": map[string]any{"click": "info"},
				},
				"workspace": map[string]any{
					"focus_tab_highlight_char": "",
					"tab_images": map[string]any{
						"focus":        map[string]any{"middle": "file:///ws/focus.png"},
						"focus_window": map[string]any{"middle": "file:///ws/window.png"},
						"non_focus":    map[string]any{"middle": "file:///ws/idle.png"},
						"hover":        map[string]any{"middle": "file:///ws/hover.png"},
						"outset":       map[string]any{"sides": 1},
					},
					"focus_tab_highlight_graphics": map[string]any{
						"left": "file:///ws/hl-l.png", "horizontal": "file:///ws/hl.png",
					},
					"tab_sounds": map[string]any{"hover": "tick"},
				},
			},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, workspaceBarStyle{
					focusTabAttr:        term.Attributes{Fg: term.ColorGreen},
					nonFocusTabAttr:     term.Attributes{Fg: term.ColorRed},
					focusTabIconAttr:    term.Attributes{Fg: term.ColorYellow},
					nonFocusTabIconAttr: term.Attributes{Fg: term.ColorBlue},
					highlightAttr:       term.Attributes{Fg: term.ColorPurple},
					hoverAttr:           term.Attributes{Fg: term.ColorWhite},
					images: browser.TabImages{
						PromptImages: browser.PromptImages{
							Idle:     browser.PromptButtonImage{Middle: "file:///ws/idle.png"},
							Selected: browser.PromptButtonImage{Middle: "file:///ws/focus.png"},
							Hover:    browser.PromptButtonImage{Middle: "file:///ws/hover.png"},
							Outset:   component.ButtonOutset{Sides: 1},
						},
						FocusWindow: browser.PromptButtonImage{Middle: "file:///ws/window.png"},
					},
					highlight: tcomponent.LineGraphics{
						Start: "file:///ws/hl-l.png", Middle: "file:///ws/hl.png",
					},
					sounds: handler.TabSounds{Hover: "tick"},
					activeTab: handler.TabEffect{
						Shader: "burn", FPS: 8, Loop: 2 * time.Second, Outset: 3,
					},
				}, s.workspaceBar)
				assert.Equal(t, '▔', s.browser.Tabs.FocusTabHighlightChar)
				assert.Equal(t, handler.TabSounds{Click: "info"}, s.browser.Tabs.Sounds)
			},
			wantURIs: []string{
				"file:///tab/focus.png", "file:///ws/focus.png", "file:///ws/hl-l.png",
				"file:///ws/hl.png", "file:///ws/hover.png", "file:///ws/idle.png",
				"file:///ws/window.png",
			},
		},
		{
			name: "workspace bar without workspace keys",
			cfg:  map[string]any{},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, browser.DefaultConfig().FocusTabHighlightChar,
					s.workspaceBar.highlightChar)
				assert.True(t, s.workspaceBar.images.Empty())
				assert.True(t, s.workspaceBar.highlight.Empty())
			},
		},
		{
			name: "an invalid workspace tab image draws no workspace tab images",
			cfg: map[string]any{"workspace": map[string]any{"tab_images": map[string]any{
				"focus": map[string]any{"middle": "ftp://example.com/focus.png"},
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.True(t, s.workspaceBar.images.Empty())
			},
			wantErr: "workspace.tab_images",
		},
		{
			name: "an invalid workspace highlight image draws no workspace highlight images",
			cfg: map[string]any{"workspace": map[string]any{"focus_tab_highlight_graphics": map[string]any{
				"horizontal": "file:///ws/hl.png", "mode": "sideways",
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.True(t, s.workspaceBar.highlight.Empty())
			},
			wantErr: "workspace.focus_tab_highlight_graphics",
		},
		{
			name: "status inbox",
			cfg: map[string]any{"program_status": map[string]any{
				"marker":          "┃",
				"images":          map[string]any{"idle": map[string]any{"middle": "file:///inbox/idle.png"}},
				"marker_graphics": map[string]any{"vertical": "file:///inbox/marker.png"},
				"progress_bar_graphics": map[string]any{
					"filled": "file:///inbox/filled.png", "empty": "file:///inbox/empty.png",
				},
			}},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, '┃', s.statusInbox.Marker)
				assert.Equal(t, "file:///inbox/idle.png", s.statusInbox.Images.Idle.Middle)
			},
			wantURIs: []string{
				"file:///inbox/empty.png", "file:///inbox/filled.png",
				"file:///inbox/idle.png", "file:///inbox/marker.png",
			},
		},
		{
			name: "wallpaper",
			cfg: map[string]any{"workspace": map[string]any{
				"wallpaper_ascii":           "art",
				"wallpaper_attr":            map[string]any{"fg": "yellow", "bg": "red", "flags": "bold"},
				"wallpaper_background_attr": map[string]any{"bg": "navy"},
			}},
			check: func(t *testing.T, s hudStyle) {
				wallpaper := s.browser.Wallpaper
				assert.Equal(t, term.Attributes{}, wallpaper.BackgroundAttr,
					"the text draws its own background")
				comp := wallpaper.NewComponent()
				comp.Resize(3, 1)
				w := cell.NewBufferWriter(context.Background(), 3, 1)
				comp.Draw(w)
				var drawn []rune
				for _, c := range w.RawCells()[0] {
					drawn = append(drawn, c.Ch)
					assert.Equal(t, term.Attributes{Fg: term.ColorYellow, Bg: term.ColorNavy, Attrs: term.AttrBold},
						c.Attributes(), "the text keeps its attributes on the background's colour")
				}
				assert.Equal(t, "art", string(drawn))
			},
		},
		{
			name: "status bar",
			cfg: map[string]any{"editor": map[string]any{"status_bar": map[string]any{
				"layout": `[{{ .Status }}]{{ .Image | src "file:///bar/a.png" | ttl "1h" }}` +
					`{{ .Image | src "file:///bar/b.png" }}`,
				"background_attr":       map[string]any{"bg": "navy"},
				"foreground_error_attr": map[string]any{"fg": "red"},
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, term.ColorNavy, s.statusBar.BackgroundColor)
				assert.Equal(t, term.ColorRed, s.statusBar.ErrorColor)
				require.Len(t, s.statusBar.Layout, 3)
				assert.Equal(t, "[%s]", s.statusBar.Layout[0].Template)
				images := s.statusBarImages()
				require.Len(t, images, 2)
				assert.Equal(t, "file:///bar/a.png", images[0].URI)
				assert.Equal(t, time.Hour, images[0].TTL)
				assert.Equal(t, "file:///bar/b.png", images[1].URI)
				assert.Equal(t, template.DefaultImageTTL, images[1].TTL)
				assert.Nil(t, s.statusBar.Focus)
			},
		},
		{
			name: "a status bar focus block",
			cfg: map[string]any{"editor": map[string]any{"status_bar": map[string]any{
				"layout":                `{{ .Status }}{{ .Image | src "file:///bar/a.png" }}`,
				"background_attr":       map[string]any{"bg": "navy"},
				"foreground_error_attr": map[string]any{"fg": "red"},
				"focus": map[string]any{
					"layout":          `<{{ .Status }}>{{ .Image | src "file:///bar/focus.png" }}`,
					"background_attr": map[string]any{"bg": "blue"},
				},
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, term.ColorNavy, s.statusBar.BackgroundColor)
				require.NotNil(t, s.statusBar.Focus)
				focus := s.statusBar.Focus
				assert.Equal(t, term.ColorBlue, focus.BackgroundColor)
				assert.Equal(t, term.ColorRed, focus.ErrorColor, "the focus style inherits what it leaves out")
				require.Len(t, focus.Layout, 2)
				assert.Equal(t, "<%s>", focus.Layout[0].Template)
				assert.Nil(t, focus.Focus)
				images := s.statusBarImages()
				require.Len(t, images, 2)
				assert.Equal(t, "file:///bar/a.png", images[0].URI)
				assert.Equal(t, "file:///bar/focus.png", images[1].URI)
			},
		},
		{
			name: "a status bar focus layout that does not parse",
			cfg: map[string]any{"editor": map[string]any{"status_bar": map[string]any{
				"focus": map[string]any{"layout": `{{ .Nope }}`},
			}}},
			check: func(t *testing.T, s hudStyle) {
				require.NotNil(t, s.statusBar.Focus)
				assert.Nil(t, s.statusBar.Focus.Layout)
			},
			wantErr: "editor.status_bar.focus.layout",
		},
		{
			name: "a status bar shader draws the focus without a block",
			cfg: map[string]any{"editor": map[string]any{"status_bar": map[string]any{
				"layout": `{{ .Status }}{{ .Image | src "file:///bar/a.kage#Glow=1" }}` +
					`{{ .Image | src "file:///bar/b.png" }}`,
				"background_attr": map[string]any{"bg": "navy"},
			}}},
			check: func(t *testing.T, s hudStyle) {
				require.NotNil(t, s.statusBar.Focus)
				focus := s.statusBar.Focus
				assert.Equal(t, term.ColorNavy, focus.BackgroundColor)
				assert.Nil(t, focus.Focus)
				images := s.statusBarImages()
				require.Len(t, images, 4)
				assert.Equal(t, []string{
					"file:///bar/a.kage#Glow=1", "file:///bar/b.png",
					"file:///bar/a.kage#Focused=1&Glow=1", "file:///bar/b.png",
				}, []string{images[0].URI, images[1].URI, images[2].URI, images[3].URI})
			},
		},
		{
			name: "a status bar focus block's shaders are told the focus",
			cfg: map[string]any{"editor": map[string]any{"status_bar": map[string]any{
				"layout": `{{ .Status }}{{ .Image | src "file:///bar/a.png" }}`,
				"focus": map[string]any{
					"layout": `{{ .Status }}{{ .Image | src "file:///bar/focus.kage" }}`,
				},
			}}},
			check: func(t *testing.T, s hudStyle) {
				images := s.statusBarImages()
				require.Len(t, images, 2)
				assert.Equal(t, "file:///bar/a.png", images[0].URI)
				assert.Equal(t, "file:///bar/focus.kage#Focused=1", images[1].URI)
			},
		},
		{
			name: "a status bar layout that does not parse",
			cfg: map[string]any{"editor": map[string]any{"status_bar": map[string]any{
				"layout": `{{ .Nope }}`,
			}}},
			check: func(t *testing.T, s hudStyle) {
				assert.Nil(t, s.statusBar.Layout)
			},
			wantErr: "editor.status_bar.layout",
		},
		{
			name: "the bell, the command manual and program status sounds",
			cfg: map[string]any{
				"terminal": map[string]any{"bell": "ding"},
				"command": map[string]any{
					"show_manual":  false,
					"element_attr": map[string]any{"bg": "#16202a"},
				},
				"program_status": map[string]any{"sounds": map[string]any{
					"working": "tick", "done": "",
				}},
			},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, "ding", s.bellSound)
				assert.False(t, s.commandOverlay.ShowManual)
				assert.Equal(t, term.NewRGBColor(0x16, 0x20, 0x2a), s.commandOverlay.ElementAttr.Bg)
				want := idestatus.DefaultNotifyConfig()
				want.Sounds[programstatus.Working] = "tick"
				want.Sounds[programstatus.Done] = ""
				assert.Equal(t, want, s.notifyStatus)
			},
		},
		{
			name: "a disabled program status notifies nothing",
			cfg: map[string]any{"terminal": map[string]any{
				"status": map[string]any{"enabled": false},
			}},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, sounds.Warning, s.bellSound)
				assert.Equal(t, text.DefaultCommandOverlayConfig(), s.commandOverlay)
				assert.Equal(t, idestatus.NotifyConfig{}, s.notifyStatus)
			},
		},
		{
			name: "notifications",
			cfg: map[string]any{"notifications": map[string]any{
				"progress_bar": false,
				"padding":      2,
				"attr":         map[string]any{"fg": "green"},
				"frame_charset": map[string]any{
					"topleft": "╓",
					"graphics": map[string]any{
						"topleft": "file:///noti/tl.png", "bottomright": "file:///noti/br.png",
					},
				},
				"progress_format": map[string]any{
					"start": "{",
					"graphics": map[string]any{
						"mode":   "overlay",
						"start":  "file:///noti/start.png",
						"remain": "file:///noti/tl.png",
					},
				},
				// Read once at startup, so not part of the style.
				"auto_close": "bogus",
			}},
			check: func(t *testing.T, s hudStyle) {
				n := s.notifications
				assert.False(t, n.ProgressBar)
				assert.Equal(t, 2, n.Padding)
				assert.Equal(t, term.ColorGreen, n.Attributes.Fg)
				assert.Equal(t, '╓', n.FrameCharSet.TopLeft)
				assert.Equal(t, "file:///noti/tl.png", n.FrameCharSet.Graphics.TopLeft)
				assert.Equal(t, '{', n.ProgressRunes.Start)
				assert.Equal(t, notifications.ProgressGraphics{
					Start: "file:///noti/start.png", Remain: "file:///noti/tl.png", Overlay: true,
				}, n.ProgressRunes.Graphics)
			},
			wantURIs: []string{"file:///noti/br.png", "file:///noti/start.png", "file:///noti/tl.png"},
		},
		{
			name: "the program status inbox and its focus style",
			cfg: map[string]any{"program_status": map[string]any{
				"images":          map[string]any{"idle": map[string]any{"middle": "file:///inbox/idle.png"}},
				"marker_graphics": map[string]any{"vertical": "file:///inbox/marker.png"},
				"focus": map[string]any{
					"images":                map[string]any{"selected": map[string]any{"middle": "file:///inbox/focus.png"}},
					"progress_bar_graphics": map[string]any{"filled": "file:///inbox/filled.png"},
				},
			}},
			check: func(t *testing.T, s hudStyle) {
				require.NotNil(t, s.statusInbox.Focus)
				assert.Equal(t, "file:///inbox/marker.png", s.statusInbox.Focus.MarkerGraphics.Middle)
			},
			wantURIs: []string{
				"file:///inbox/filled.png", "file:///inbox/focus.png", "file:///inbox/idle.png",
				"file:///inbox/marker.png",
			},
		},
		{
			name: "an invalid notification progress image keeps the default progress",
			cfg: map[string]any{"notifications": map[string]any{
				"progress_format": map[string]any{
					"start":    "{",
					"graphics": map[string]any{"start": "ftp://example.com/start.png"},
				},
			}},
			check: func(t *testing.T, s hudStyle) {
				assert.Equal(t, defaultNotificationsConfig().ProgressRunes, s.notifications.ProgressRunes)
			},
			wantErr: "notifications.progress_format",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ideConfig{cfg: tc.cfg, errors: map[string]error{}}

			s := cfg.hudStyle()
			if tc.wantErr == "" {
				assert.Empty(t, cfg.errors)
			} else {
				assert.Len(t, cfg.errors, 1)
				assert.Contains(t, cfg.errors, tc.wantErr)
			}
			tc.check(t, s)
			if tc.wantURIs == nil {
				assert.Empty(t, s.imageURIs())
			} else {
				assert.Equal(t, tc.wantURIs, s.imageURIs())
			}
		})
	}
}

func TestTutorialFilesDecoded(t *testing.T) {
	cfg := ideConfig{
		cfg: map[string]any{
			"tutorials": map[string]any{
				"basics":   "/etc/x.star",
				"advanced": "/etc/y.star",
			},
		},
		errors: map[string]error{},
	}
	got := cfg.tutorialFiles("/data")
	require.Equal(t, 2, len(got))
	assert.Equal(t, "/etc/x.star", got["basics"])
	assert.Equal(t, "/etc/y.star", got["advanced"])
	assert.Empty(t, cfg.errors)
}

func TestTutorialFilesExpandDataDir(t *testing.T) {
	cfg := ideConfig{
		cfg: map[string]any{
			"tutorials": map[string]any{
				"pkg":   "$RUNE_DATADIR/pkg/fuzzy_search/1/fuzzy_search.star",
				"other": "$HOME/x.star",
			},
		},
		errors: map[string]error{},
	}
	assert.Equal(t, map[string]string{
		"pkg":   "/data/pkg/fuzzy_search/1/fuzzy_search.star",
		"other": "$HOME/x.star",
	}, cfg.tutorialFiles("/data"))
}

func TestTutorialFilesMissingReturnsNil(t *testing.T) {
	cfg := ideConfig{
		cfg:    map[string]any{},
		errors: map[string]error{},
	}
	assert.Nil(t, cfg.tutorialFiles("/data"))
	assert.Empty(t, cfg.errors)
}

func TestTutorialFilesWrongRootTypeRecordsError(t *testing.T) {
	cfg := ideConfig{
		cfg: map[string]any{
			"tutorials": "not a map",
		},
		errors: map[string]error{},
	}
	assert.Nil(t, cfg.tutorialFiles("/data"))
	require.NotNil(t, cfg.errors["tutorials"])
	assert.Contains(t, cfg.errors["tutorials"].Error(), "invalid type")
}

func TestTutorialFilesEntryWrongTypeRecordsError(t *testing.T) {
	cfg := ideConfig{
		cfg: map[string]any{
			"tutorials": map[string]any{
				"good": "/etc/ok.star",
				"bad":  42,
			},
		},
		errors: map[string]error{},
	}
	got := cfg.tutorialFiles("/data")
	assert.Equal(t, map[string]string{"good": "/etc/ok.star"}, got)
	require.NotNil(t, cfg.errors["tutorials.bad"])
	assert.Contains(t, cfg.errors["tutorials.bad"].Error(),
		"expected string path")
}

func TestShellMaxHistoryFromConfig(t *testing.T) {
	f, err := os.CreateTemp("", "*.star")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	_, err = f.WriteString(`config = {
    "console": {
        "max_history": 7,
    },
}`)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	var cfg ideConfig
	err = loadConfig(&cfg, f.Name(), "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.NoError(t, err)
	assert.Equal(t, 7, cfg.consoleMaxHistory())
}

func TestShellModalStartInsertFromConfig(t *testing.T) {
	f, err := os.CreateTemp("", "*.star")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	_, err = f.WriteString(`config = {
    "console": {
        "modal_start_insert": False,
    },
}`)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	var cfg ideConfig
	err = loadConfig(&cfg, f.Name(), "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.NoError(t, err)
	assert.False(t, cfg.consoleModalStartInsert())
}

func TestShellModalStartInsertDefaultsTrue(t *testing.T) {
	f, err := os.CreateTemp("", "*.star")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	_, err = f.WriteString(`config = {
    "console": {
        "max_history": 7,
    },
}`)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	var cfg ideConfig
	err = loadConfig(&cfg, f.Name(), "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.NoError(t, err)
	assert.True(t, cfg.consoleModalStartInsert())
}

func TestConsolePromptFromConfig(t *testing.T) {
	f, err := os.CreateTemp("", "*.star")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	_, err = f.WriteString(`config = {
    "console": {
        "prompt": "rune> ",
    },
}`)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	var cfg ideConfig
	err = loadConfig(&cfg, f.Name(), "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.NoError(t, err)
	assert.Equal(t, "rune> ", cfg.consolePrompt())
	assert.Equal(t, "rune> ", cfg.consoleCfg().prompt)
}

func TestConsolePromptDefaultsEmpty(t *testing.T) {
	f, err := os.CreateTemp("", "*.star")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	_, err = f.WriteString(`config = {
    "console": {
        "max_history": 7,
    },
}`)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	var cfg ideConfig
	err = loadConfig(&cfg, f.Name(), "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.NoError(t, err)
	assert.Empty(t, cfg.consolePrompt())
}

func TestShellEditorModalFromEditorMode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		editor map[string]any
		want   bool
	}{
		{"unset editor defaults modal", nil, true},
		{"vim", map[string]any{"mode": "vim"}, true},
		{"deprecated modal", map[string]any{"mode": "modal"}, true},
		{"modeless", map[string]any{"mode": "modeless"}, false},
		{"exo fallback vim", map[string]any{
			"mode": "exo",
			"exo":  map[string]any{"command": "vim {file}", "fallback": "vim"},
		}, true},
		{"exo fallback modal", map[string]any{
			"mode": "exo",
			"exo":  map[string]any{"command": "vim {file}", "fallback": "modal"},
		}, true},
		{"exo fallback modeless", map[string]any{
			"mode": "exo",
			"exo":  map[string]any{"command": "vim {file}", "fallback": "modeless"},
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]any{}
			if tc.editor != nil {
				m["editor"] = tc.editor
			}
			cfg := &ideConfig{cfg: m, errors: map[string]error{}}
			assert.Equal(t, tc.want, cfg.consoleCfg().modal)
		})
	}
}

func TestInvalidAliases(t *testing.T) {
	f, err := os.CreateTemp("", "")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	_, err = f.WriteString(`
command:
  aliases:
    meh:
      - yay
    yay:
      - nay
    nay: meh
`)
	require.NoError(t, err)

	var cfg ideConfig
	err = loadConfig(&cfg, f.Name(), "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "alias cycle detected")
	aliases, _ := cfg.parseAliasCommands()
	assert.Empty(t, aliases)
}

func TestTabspaces(t *testing.T) {
	f, err := os.CreateTemp("", "")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	_, err = f.WriteString(`
editor:
  tabspaces: 2
`)
	require.NoError(t, err)

	var cfg ideConfig
	err = loadConfig(&cfg, f.Name(), "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.NoError(t, err)
	assert.Equal(t, 2, cfg.editorTabspaces())
}

func TestEditorMaxSizeForSyntax(t *testing.T) {
	f, err := os.CreateTemp("", "")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	_, err = f.WriteString(`
editor:
  max_size_for_syntax: 2048
`)
	require.NoError(t, err)

	var cfg ideConfig
	err = loadConfig(&cfg, f.Name(), "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.NoError(t, err)
	assert.Equal(t, 2048, cfg.editorMaxSizeForSyntax())
}

func TestEditorSwapDir(t *testing.T) {
	tsuite := []struct {
		name     string
		value    string
		want     bool
		wantErrs bool
	}{
		{name: "absent key keeps swaps in the data directory", value: "", want: true},
		{name: "enabled", value: "true", want: true},
		{name: "disabled keeps swaps next to the file", value: "false", want: false},
		{name: "malformed value", value: `"yes please"`, want: true, wantErrs: true},
	}

	for _, tcase := range tsuite {
		t.Run(tcase.name, func(t *testing.T) {
			f, err := os.CreateTemp("", "")
			require.NoError(t, err)
			defer os.Remove(f.Name())

			src := "\neditor:\n  tabspaces: 4\n"
			if tcase.value != "" {
				src += "  swap_dir: " + tcase.value + "\n"
			}
			_, err = f.WriteString(src)
			require.NoError(t, err)

			var cfg ideConfig
			err = loadConfig(&cfg, f.Name(), "", nil,
				DefaultConfig{src: "config = {}"},
				sounds.Silent, term.ScheduleNextTick)
			require.NoError(t, err)

			assert.Equal(t, tcase.want, cfg.editorSwapDir())
			if tcase.wantErrs {
				assert.Contains(t, cfg.errors, "editor.swap_dir")
			} else {
				assert.NotContains(t, cfg.errors, "editor.swap_dir")
			}
		})
	}
}

func TestEditorIndentType(t *testing.T) {
	f, err := os.CreateTemp("", "")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	_, err = f.WriteString(`
editor:
  indents:
    yaml: spaces
    go: tab
`)
	require.NoError(t, err)

	var cfg ideConfig
	err = loadConfig(&cfg, f.Name(), "", nil,
		DefaultConfig{src: "config = {}"},
		sounds.Silent, term.ScheduleNextTick)
	require.NoError(t, err)
	assert.Equal(t, text.IndentConfig{
		"yaml": text.IndentRuneSpace,
		"go":   text.IndentRuneTab,
	}, cfg.editorIndents())
}

func TestCommandKeyBindingLookup(t *testing.T) {
	t.Parallel()
	c := ideConfig{
		cfg: map[string]any{
			"command": map[string]any{
				"key_bindings": map[string]any{
					"<m-n>":      "windownew",
					"<s-m-n>":    "windownew right",
					"<c-x><c-h>": "windowfocus left",
					"<m-d>":      []any{"openDoors 1", "large 2"},
				},
			},
		},
		errors: map[string]error{},
	}
	lookup := c.commandKeyBindingLookup()

	assert.Equal(t, "<meta-n>", lookup("windownew", nil))
	assert.Equal(t, "<shift-meta-n>", lookup("windownew", []string{"right"}))
	assert.Equal(t, "<ctrl-x><ctrl-h>",
		lookup("windowfocus", []string{"left"}))
	// Multi-command sequence: every command line maps to the key.
	assert.Equal(t, "<meta-d>", lookup("openDoors", []string{"1"}))
	assert.Equal(t, "<meta-d>", lookup("large", []string{"2"}))
	// A bare-command binding may perform a different action, so an
	// args-qualified miss must not advertise it.
	assert.Empty(t, lookup("windownew", []string{"down"}))
	// Unbound command yields "".
	assert.Equal(t, "", lookup("tabclose", nil))
	assert.Empty(t, c.errors)
}

func TestCommandKeyBindingLookupPrefersPrintableAlias(t *testing.T) {
	t.Parallel()
	c := ideConfig{
		cfg: map[string]any{
			"command": map[string]any{
				"key_bindings": map[string]any{
					"<c-a-m-left>": "windowresize decrease width",
					"<c-a-m-j>":    "windowresize decrease width",
				},
			},
		},
		errors: map[string]error{},
	}

	for range 20 {
		lookup := c.commandKeyBindingLookup()
		assert.Equal(t, "<ctrl-alt-meta-j>",
			lookup("windowresize", []string{"decrease", "width"}))
	}
	assert.Empty(t, c.errors)
}

func TestCommandKeyBindingLookupPrefersSingleChord(t *testing.T) {
	t.Parallel()
	c := ideConfig{
		cfg: map[string]any{
			"command": map[string]any{
				"key_bindings": map[string]any{
					"<c-x>2": "windownew down",
					"<m-d>":  "windownew down",
					"<c-x>0": "windowclose",
					"<f9>":   "lsp diagnostics",
					"<c-x>9": "lsp diagnostics",
				},
			},
		},
		errors: map[string]error{},
	}

	for range 20 {
		lookup := c.commandKeyBindingLookup()
		assert.Equal(t, "<meta-d>", lookup("windownew", []string{"down"}))
		// A named key still beats a two-key sequence.
		assert.Equal(t, "<f9>", lookup("lsp", []string{"diagnostics"}))
		// A sequence is still returned when it is the only binding.
		assert.Equal(t, "<ctrl-x>0", lookup("windowclose", nil))
	}
	assert.Empty(t, c.errors)
}

func TestCommandKeyBindings(t *testing.T) {
	t.Parallel()
	cfg := config.MapConfig(map[string]any{
		"command": map[string]any{
			"key_bindings": map[string]any{
				"<m-q>":        "quit",
				"<m-,>":        "config",
				"<c-x><c-c>":   "quit",
				"<c-x>0":       "windowclose",
				"<c-a-m-left>": "windowresize decrease width",
				"<c-a-m-j>":    "windowresize decrease width",
				"<m-d>":        []any{"openDoors 1", "large 2"},
			},
		},
	})

	for range 20 {
		lookup := CommandKeyBindings(cfg)
		assert.Equal(t, term.KeyComb{Mod: term.ModMeta, Ch: 'q'}, lookup["quit"])
		assert.Equal(t, term.KeyComb{Mod: term.ModMeta, Ch: ','}, lookup["config"])
		// Printable chords win over named-key aliases.
		assert.Equal(t, term.KeyComb{Mod: term.ModCtrlAltMeta, Ch: 'j'},
			lookup["windowresize decrease width"])
		// Every command line of a multi-command binding maps to the key.
		assert.Equal(t, term.KeyComb{Mod: term.ModMeta, Ch: 'd'}, lookup["openDoors 1"])
		assert.Equal(t, term.KeyComb{Mod: term.ModMeta, Ch: 'd'}, lookup["large 2"])
		// A two-key sequence cannot be a menu accelerator.
		assert.NotContains(t, lookup, "windowclose")
		assert.NotContains(t, lookup, "tabclose")
	}
}

func TestCommandKeyBindingsWithoutCommandConfig(t *testing.T) {
	t.Parallel()
	assert.Empty(t, CommandKeyBindings(config.MapConfig(map[string]any{})))
}

func quickMenuSpriteEntry(title string, command, sprite any) map[string]any {
	return map[string]any{"title": title, "command": command, "sprite": sprite}
}

func TestQuickMenuButtons(t *testing.T) {
	t.Parallel()
	const (
		idle    = "file:///hud/idle.png"
		hover   = "file:///hud/hover.png"
		pressed = "https://example.com/pressed.png"
	)
	one := map[string]any{"idle": idle}
	single := QuickMenuSprite{Idle: idle, Hover: idle, Pressed: idle}
	every := map[string]any{"idle": idle, "hover": hover, "pressed": pressed}
	tests := []struct {
		name     string
		entries  any
		want     []QuickMenuButton
		wantErrs []string
	}{{
		name: "preserves order and accepts both command spellings",
		entries: []any{
			quickMenuSpriteEntry("Open Project", "workspaceopen", one),
			quickMenuSpriteEntry("New Terminal", []any{"windownew", "right"}, one),
		},
		want: []QuickMenuButton{
			{Sprite: single, Title: "Open Project", Command: []string{"workspaceopen"}},
			{Sprite: single, Title: "New Terminal",
				Command: []string{"windownew", "right"}},
		},
	}, {
		name:     "section must be a list",
		entries:  map[string]any{"plus": "workspaceopen"},
		wantErrs: []string{"gui.quick_menu"},
	}, {
		name:     "entry must be a dict",
		entries:  []any{"workspaceopen"},
		wantErrs: []string{"gui.quick_menu[0]"},
	}, {
		name:     "sprite is required",
		entries:  []any{map[string]any{"command": "help"}},
		wantErrs: []string{"gui.quick_menu[0].sprite"},
	}, {
		name:     "symbol alone cannot draw a button",
		entries:  []any{map[string]any{"symbol": "plus", "command": "help"}},
		wantErrs: []string{"gui.quick_menu[0].sprite"},
	}, {
		name:     "command is required",
		entries:  []any{map[string]any{"sprite": one}},
		wantErrs: []string{"gui.quick_menu[0].command"},
	}, {
		name:     "command must not be empty",
		entries:  []any{quickMenuSpriteEntry("Empty", "   ", one)},
		wantErrs: []string{"gui.quick_menu[0].command"},
	}, {
		name:     "command elements must be strings",
		entries:  []any{quickMenuSpriteEntry("Bad", []any{"windownew", 2}, one)},
		wantErrs: []string{"gui.quick_menu[0].command"},
	}, {
		name:     "command must not contain control characters",
		entries:  []any{quickMenuSpriteEntry("Bad", "help\x1b[2J", one)},
		wantErrs: []string{"gui.quick_menu[0].command"},
	}, {
		name:     "title must be a string",
		entries:  []any{map[string]any{"sprite": one, "command": "help", "title": 3}},
		wantErrs: []string{"gui.quick_menu[0].title"},
	}, {
		name: "title defaults to the command line",
		entries: []any{
			map[string]any{"sprite": one, "command": []any{"windownew", "right"}},
		},
		want: []QuickMenuButton{{Sprite: single, Title: "windownew right",
			Command: []string{"windownew", "right"}}},
	}, {
		name:     "unknown keys are rejected",
		entries:  []any{map[string]any{"sprite": one, "command": "help", "icon": "x"}},
		wantErrs: []string{"gui.quick_menu[0]"},
	}, {
		name: "duplicate command lines are rejected",
		entries: []any{
			quickMenuSpriteEntry("First", "help", one),
			quickMenuSpriteEntry("Second", "help", one),
		},
		want: []QuickMenuButton{
			{Sprite: single, Title: "First", Command: []string{"help"}},
		},
		wantErrs: []string{"gui.quick_menu[1]"},
	}, {
		name:    "explicit sprite states are preserved",
		entries: []any{quickMenuSpriteEntry("Help", "help", every)},
		want: []QuickMenuButton{{Title: "Help", Command: []string{"help"},
			Sprite: QuickMenuSprite{Idle: idle, Hover: hover, Pressed: pressed}}},
	}, {
		name: "a legacy symbol alongside a sprite is ignored",
		entries: []any{map[string]any{
			"symbol": "plus", "command": "help", "sprite": every,
		}},
		want: []QuickMenuButton{{Title: "help", Command: []string{"help"},
			Sprite: QuickMenuSprite{Idle: idle, Hover: hover, Pressed: pressed}}},
	}, {
		name: "hover defaults to idle and pressed to hover",
		entries: []any{
			quickMenuSpriteEntry("Idle", "help", map[string]any{"idle": idle}),
			quickMenuSpriteEntry("Hover", "config",
				map[string]any{"idle": idle, "hover": hover}),
		},
		want: []QuickMenuButton{
			{Title: "Idle", Command: []string{"help"},
				Sprite: QuickMenuSprite{Idle: idle, Hover: idle, Pressed: idle}},
			{Title: "Hover", Command: []string{"config"},
				Sprite: QuickMenuSprite{Idle: idle, Hover: hover, Pressed: hover}},
		},
	}, {
		name:     "a sprite needs an idle image",
		entries:  []any{quickMenuSpriteEntry("Help", "help", map[string]any{"hover": hover})},
		wantErrs: []string{"gui.quick_menu[0].sprite.idle"},
	}, {
		name:     "a sprite must be an image URI or a dict",
		entries:  []any{quickMenuSpriteEntry("Help", "help", 3)},
		wantErrs: []string{"gui.quick_menu[0].sprite"},
	}, {
		name:    "a picture is the sprite of every state",
		entries: []any{quickMenuSpriteEntry("Help", "help", idle)},
		want:    []QuickMenuButton{{Title: "Help", Command: []string{"help"}, Sprite: single}},
	}, {
		name:    "a shader draws every state, told which",
		entries: []any{quickMenuSpriteEntry("Help", "help", "file:///hud/btn.kage")},
		want: []QuickMenuButton{{Title: "Help", Command: []string{"help"}, Sprite: QuickMenuSprite{
			Idle:    "file:///hud/btn.kage",
			Hover:   "file:///hud/btn.kage#Hovered=1",
			Pressed: "file:///hud/btn.kage#Hovered=1&Pressed=1",
		}}},
	}, {
		name: "a sprite's shader draws the states it leaves out, with its uniforms",
		entries: []any{quickMenuSpriteEntry("Help", "help", map[string]any{
			"idle": idle, "shader": "file:///hud/btn.kage", "uniforms": map[string]any{"Glow": 1},
		})},
		want: []QuickMenuButton{{Title: "Help", Command: []string{"help"}, Sprite: QuickMenuSprite{
			Idle:    idle,
			Hover:   "file:///hud/btn.kage#Glow=1&Hovered=1",
			Pressed: "file:///hud/btn.kage#Glow=1&Hovered=1&Pressed=1",
		}}},
	}, {
		name:     "a sprite's shader must be one",
		entries:  []any{quickMenuSpriteEntry("Help", "help", map[string]any{"shader": idle})},
		wantErrs: []string{"gui.quick_menu[0].sprite.shader"},
	}, {
		name: "a sprite's uniforms must be valid",
		entries: []any{quickMenuSpriteEntry("Help", "help", map[string]any{
			"shader": "file:///hud/btn.kage", "uniforms": map[string]any{"Frame": 1},
		})},
		wantErrs: []string{"gui.quick_menu[0].sprite"},
	}, {
		name: "sprite images must be valid URIs",
		entries: []any{quickMenuSpriteEntry("Help", "help", map[string]any{
			"idle": "ftp://example.com/idle.png", "pressed": 3,
		})},
		wantErrs: []string{
			"gui.quick_menu[0].sprite.idle", "gui.quick_menu[0].sprite.pressed",
		},
	}, {
		name: "unknown sprite keys are rejected",
		entries: []any{quickMenuSpriteEntry("Help", "help",
			map[string]any{"idle": idle, "focus": hover})},
		wantErrs: []string{"gui.quick_menu[0].sprite"},
	}, {
		name: "invalid buttons do not reserve command IDs",
		entries: []any{
			quickMenuSpriteEntry("Help", "help", every),
			map[string]any{"symbol": "gear", "command": "config"},
			quickMenuSpriteEntry("Settings", "config", every),
		},
		want: []QuickMenuButton{
			{Title: "Help", Command: []string{"help"},
				Sprite: QuickMenuSprite{Idle: idle, Hover: hover, Pressed: pressed}},
			{Title: "Settings", Command: []string{"config"},
				Sprite: QuickMenuSprite{Idle: idle, Hover: hover, Pressed: pressed}},
		},
		wantErrs: []string{"gui.quick_menu[1].sprite"},
	}}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			errs := make(map[string]error)
			guiCfg := config.MapConfig(map[string]any{"quick_menu": tc.entries})
			got := parseQuickMenuButtons(guiCfg, errs)
			if tc.want == nil {
				assert.Empty(t, got)
			} else {
				assert.Equal(t, tc.want, got)
			}
			for _, key := range tc.wantErrs {
				assert.Contains(t, errs, key)
			}
			assert.Len(t, errs, len(tc.wantErrs))
		})
	}
}

func TestQuickMenuButtonsCapped(t *testing.T) {
	t.Parallel()
	entries := make([]any, 0, maxQuickMenuButtons+1)
	for i := range maxQuickMenuButtons + 1 {
		entries = append(entries,
			quickMenuSpriteEntry("Button", fmt.Sprintf("help %d", i), map[string]any{"idle": "file:///hud/help.png"}))
	}

	errs := make(map[string]error)
	got := parseQuickMenuButtons(
		config.MapConfig(map[string]any{"quick_menu": entries}), errs)
	assert.Len(t, got, maxQuickMenuButtons)
	assert.Contains(t, errs, "gui.quick_menu")
}

func TestQuickMenuButtonsMissingSection(t *testing.T) {
	t.Parallel()
	assert.Empty(t, QuickMenuButtons(config.MapConfig(map[string]any{})))
	assert.Empty(t, QuickMenuButtons(config.MapConfig(
		map[string]any{"gui": map[string]any{}})))
}

func TestQuickMenuSounds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		cfg          map[string]any
		hover, click string
	}{
		{name: "unset plays none", cfg: map[string]any{}},
		{name: "no gui section plays none", cfg: map[string]any{"gui": map[string]any{}}},
		{
			name: "both events",
			cfg: map[string]any{"gui": map[string]any{"quick_menu_sounds": map[string]any{
				"hover": "tick", "click": "info",
			}}},
			hover: "tick", click: "info",
		},
		{
			name: "an event left out plays none",
			cfg: map[string]any{"gui": map[string]any{"quick_menu_sounds": map[string]any{
				"click": "success",
			}}},
			click: "success",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hover, click := QuickMenuSounds(config.MapConfig(tc.cfg))
			assert.Equal(t, tc.hover, hover)
			assert.Equal(t, tc.click, click)
		})
	}
}

func TestValidateQuickMenuKeepsSprites(t *testing.T) {
	t.Parallel()
	sprite := map[string]any{"idle": "file:///hud/help.png"}
	cfg := map[string]any{"gui": map[string]any{"quick_menu": []any{
		quickMenuSpriteEntry("Help", "help", sprite),
		map[string]any{"symbol": "plus", "command": "workspaceopen"},
	}}}

	err := validateQuickMenu(cfg)
	assert.ErrorContains(t, err, "gui.quick_menu[1].sprite")
	assert.ErrorContains(t, err, "sprite.idle")

	want := []QuickMenuButton{{Title: "Help", Command: []string{"help"},
		Sprite: QuickMenuSprite{Idle: "file:///hud/help.png",
			Hover: "file:///hud/help.png", Pressed: "file:///hud/help.png"}}}
	assert.Equal(t, want, QuickMenuButtons(config.MapConfig(cfg)))
	assert.NoError(t, validateQuickMenu(cfg), "the neutralised tree must be valid")
}

func TestValidateQuickMenuAcceptsValidConfig(t *testing.T) {
	t.Parallel()
	cfg := map[string]any{"gui": map[string]any{"quick_menu": []any{
		quickMenuSpriteEntry("Open Project", "workspaceopen", map[string]any{"idle": "file:///hud/open.png"}),
	}}}
	assert.NoError(t, validateQuickMenu(cfg))
	assert.NoError(t, validateQuickMenu(map[string]any{}))
	assert.NoError(t, validateQuickMenu(map[string]any{"gui": map[string]any{}}))
}

func TestFileExplorerMinWidthConfig(t *testing.T) {
	t.Parallel()
	bare := ideConfig{cfg: map[string]any{}, errors: map[string]error{}}
	assert.Equal(t, 24, bare.fileExplorerMinWidth())
	assert.Empty(t, bare.errors)

	set := ideConfig{cfg: map[string]any{"editor": map[string]any{
		"file_explorer": map[string]any{"min_width": 40},
	}}, errors: map[string]error{}}
	assert.Equal(t, 40, set.fileExplorerMinWidth())
	assert.Empty(t, set.errors)
}

func TestEOFHatchConfig(t *testing.T) {
	t.Parallel()
	def := tcomponent.HatchStyle{Color: term.ColorSilver, Period: 0.5}
	tests := []struct {
		name       string
		src        string
		want       tcomponent.HatchStyle
		wantErrors []string
	}{
		{name: "defaults without a setting", src: `config = {}`, want: def},
		{
			name: "named color and fractional period",
			src:  `config = {"editor": {"eof_hatch": {"color": "gray", "period": 0.75}}}`,
			want: tcomponent.HatchStyle{Color: term.ColorGray, Period: 0.75},
		},
		{
			name: "hex color and whole period",
			src:  `config = {"editor": {"eof_hatch": {"color": "#8a8a8a", "period": 1}}}`,
			want: tcomponent.HatchStyle{Color: term.GetColor("#8a8a8a"), Period: 1},
		},
		{
			name: "one setting keeps the other's default",
			src:  `config = {"editor": {"eof_hatch": {"period": 0.25}}}`,
			want: tcomponent.HatchStyle{Color: term.ColorSilver, Period: 0.25},
		},
		{
			name:       "invalid settings keep their defaults",
			src:        `config = {"editor": {"eof_hatch": {"color": ["silver"], "period": "wide"}}}`,
			want:       def,
			wantErrors: []string{"editor.eof_hatch.color", "editor.eof_hatch.period"},
		},
		{
			name:       "a period that is not positive keeps the default",
			src:        `config = {"editor": {"eof_hatch": {"period": 0}}}`,
			want:       def,
			wantErrors: []string{"editor.eof_hatch.period"},
		},
		{
			name:       "a section that is not a dict",
			src:        `config = {"editor": {"eof_hatch": "silver"}}`,
			want:       def,
			wantErrors: []string{"editor.eof_hatch"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newAnimConfig(t, tt.src)
			assert.Equal(t, tt.want, c.eofHatch())
			var keys []string
			for k := range c.errors {
				keys = append(keys, k)
			}
			assert.ElementsMatch(t, tt.wantErrors, keys)
		})
	}
}

func TestFileExplorerReadOnlyConfigDefaults(t *testing.T) {
	t.Parallel()
	c := ideConfig{cfg: map[string]any{}, errors: map[string]error{}}

	assert.False(t, c.fileExplorerReadOnly())
	assert.Equal(t, term.KeyComb{Key: term.KeyEsc, Mod: term.ModShift},
		c.fileExplorerEditKey())
	assert.True(t, c.fileExplorerHint())
	assert.Equal(t, term.Attributes{Fg: term.ColorGray},
		c.fileExplorerHintAttr())
	assert.Empty(t, c.errors)
}

func TestFileExplorerReadOnlyConfigOverrides(t *testing.T) {
	t.Parallel()
	c := ideConfig{cfg: map[string]any{"editor": map[string]any{
		"file_explorer": map[string]any{
			"read_only": true,
			"edit_key":  "<c-e>",
			"hint":      false,
			"hint_attr": map[string]any{"fg": "blue"},
		},
	}}, errors: map[string]error{}}

	assert.True(t, c.fileExplorerReadOnly())
	assert.Equal(t, term.KeyComb{Ch: 'e', Mod: term.ModCtrl},
		c.fileExplorerEditKey())
	assert.False(t, c.fileExplorerHint())
	assert.Equal(t, term.Attributes{Fg: term.ColorBlue},
		c.fileExplorerHintAttr())
	assert.Empty(t, c.errors)
}

func TestFileExplorerEditKeyInvalid(t *testing.T) {
	t.Parallel()
	for _, spec := range []string{"<nope>", "ab"} {
		c := ideConfig{cfg: map[string]any{"editor": map[string]any{
			"file_explorer": map[string]any{"edit_key": spec},
		}}, errors: map[string]error{}}

		assert.Equal(t, term.KeyComb{Key: term.KeyEsc, Mod: term.ModShift},
			c.fileExplorerEditKey())
		assert.Contains(t, c.errors, "editor.file_explorer.edit_key")
	}
}

func TestDiffviewConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		src        string
		want       func(*idediff.Config)
		wantErrors []string
	}{
		{name: "defaults without a block", src: `config = {}`},
		{
			name: "settings",
			src: `config = {"diffview": {
    "tree_width": 40, "view": "split", "context_lines": 0, "backgrounds": False,
    "line_numbers": False, "word_wrap": True, "indicator": "signs",
    "collapse_threshold": 10, "max_file_bytes": 100, "max_highlight_bytes": 0,
    "remote": "upstream", "auto_refresh": False, "clone_dir": "~/src",
    "add_attr": {"bg": "green"}, "header_attr": {"fg": "red", "flags": "underline"},
    "comment_attr": {"bg": "navy"}, "comment_border_attr": {"fg": "aqua"},
    "comment_header_attr": {"fg": "aqua", "flags": "bold"}, "comment_outdated_attr": {"fg": "gray"},
    "comment_badge_attr": {"fg": "aqua"},
}}`,
			want: func(c *idediff.Config) {
				c.TreeWidth = 40
				c.Options.View = diffview.ViewSplit
				c.Options.ContextLines = 0
				c.Options.Backgrounds = false
				c.Options.LineNumbers = false
				c.Options.WordWrap = true
				c.Options.Indicator = diffview.IndicatorSigns
				c.CollapseThreshold = 10
				c.MaxFileBytes = 100
				c.MaxHighlightBytes = 0
				c.Remote = "upstream"
				c.CloneDir = "~/src"
				c.AutoRefresh = false
				c.Styles.AddLine = term.Attributes{Bg: term.ColorGreen}
				c.Styles.Header = term.Attributes{Fg: term.ColorRed, Attrs: term.AttrUnderline}
				c.Styles.Comment = term.Attributes{Bg: term.ColorNavy}
				c.Styles.CommentBorder = term.Attributes{Fg: term.ColorAqua}
				c.Styles.CommentHeader = term.Attributes{Fg: term.ColorAqua, Attrs: term.AttrBold}
				c.Styles.CommentOutdated = term.Attributes{Fg: term.ColorGray}
				c.Styles.CommentBadge = term.Attributes{Fg: term.ColorAqua}
			},
		},
		{
			name: "key bindings replace the defaults",
			src:  `config = {"diffview": {"key_bindings": {"n": "next hunk", "<c-q>": "close", "gh": "host", "x": ""}}}`,
			want: func(c *idediff.Config) {
				c.KeyBindings = []idediff.KeyBinding{
					{Keys: []term.KeyComb{{Ch: 'q', Mod: term.ModCtrl}}, Subcommand: "close"},
					{Keys: []term.KeyComb{{Ch: 'g'}, {Ch: 'h'}}, Subcommand: "host"},
					{Keys: []term.KeyComb{{Ch: 'n'}}, Subcommand: "next hunk"},
				}
			},
		},
		{
			name: "invalid settings keep their defaults",
			src: `config = {"diffview": {
    "tree_width": 0, "view": "sideways", "context_lines": -1, "indicator": 3,
    "word_wrap": "yes", "gap_attr": "blue", "comment_attr": 1,
    "clone_dir": 2,
}}`,
			wantErrors: []string{
				"diffview.tree_width", "diffview.view", "diffview.context_lines",
				"diffview.indicator", "diffview.word_wrap", "diffview.gap_attr",
				"diffview.comment_attr", "diffview.clone_dir",
			},
		},
		{
			name: "invalid key bindings are dropped",
			src:  `config = {"diffview": {"key_bindings": {"n": "next hunk", "m": "launch", "a b": "close", "z": 1}}}`,
			want: func(c *idediff.Config) {
				c.KeyBindings = []idediff.KeyBinding{{Keys: []term.KeyComb{{Ch: 'n'}}, Subcommand: "next hunk"}}
			},
			wantErrors: []string{
				"diffview.key_bindings.m", "diffview.key_bindings.a b", "diffview.key_bindings.z",
			},
		},
		{
			name:       "a block that is not a dict",
			src:        `config = {"diffview": "split"}`,
			wantErrors: []string{"diffview"},
		},
		{
			name: "an editor without modes",
			src:  `config = {"editor": {"mode": "emacs"}}`,
			want: func(c *idediff.Config) { c.Modal = false },
		},
		{
			name: "helix, an editor with modes",
			src:  `config = {"editor": {"mode": "helix"}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newAnimConfig(t, tt.src)
			want := idediff.DefaultConfig()
			want.Icons = diffview.Icons{
				Extensions:    c.icons().Extensions,
				Directory:     c.icons().Directory,
				OpenDirectory: c.icons().OpenDirectory,
				Default:       c.icons().Default,
			}
			want.TabIcon = '\uf4d2'
			want.Options.TabWidth = c.editorTabspaces()
			want.Hatch = c.eofHatch()
			want.Modal = true
			if tt.want != nil {
				tt.want(&want)
			}
			assert.Equal(t, want, c.diffview())
			var keys []string
			for k := range c.errors {
				keys = append(keys, k)
			}
			assert.ElementsMatch(t, tt.wantErrors, keys)
		})
	}
}

func TestRuneStarDiffviewIsTheDefault(t *testing.T) {
	raw, err := decodeDefaultConfig(DefaultConfig{src: string(readRuneStar(t)), modal: true})
	require.NoError(t, err)
	shipped := ideConfig{cfg: raw, errors: map[string]error{}}
	bare := ideConfig{cfg: map[string]any{
		"editor": raw["editor"], "browser": raw["browser"], "gui": raw["gui"],
	}, errors: map[string]error{}}
	assert.Equal(t, bare.diffview(), shipped.diffview(),
		"rune.star spells out the defaults of diffview")
	assert.Empty(t, shipped.errors)
}

func TestMetaOpenURLConfig(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		cfg           map[string]any
		wantCommand   string
		wantClipboard bool
		wantErr       bool
	}{
		{name: "unset", cfg: map[string]any{}},
		{name: "system", cfg: map[string]any{"meta_open_url": "system"}},
		{
			name:          "clipboard",
			cfg:           map[string]any{"meta_open_url": "clipboard"},
			wantClipboard: true,
		},
		{
			name:        "command",
			cfg:         map[string]any{"meta_open_url": "browser $URL"},
			wantCommand: "browser $URL",
		},
		{name: "blank", cfg: map[string]any{"meta_open_url": "  "}, wantErr: true},
		{name: "not a string", cfg: map[string]any{"meta_open_url": 1}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var opened bool
			c := ideConfig{cfg: tc.cfg, errors: map[string]error{},
				systemOpenURL: func(*url.URL) error { opened = true; return nil }}

			got := c.metaOpenURL()

			assert.Equal(t, tc.wantCommand, got.command)
			assert.Equal(t, tc.wantClipboard, got.clipboard)
			require.NotNil(t, got.system)
			require.NoError(t, got.system(&url.URL{}))
			assert.True(t, opened, "the system opener must be the IDE's")
			if tc.wantErr {
				assert.Contains(t, c.errors, "meta_open_url")
			} else {
				assert.Empty(t, c.errors)
			}
		})
	}
}

func TestSearchConfig(t *testing.T) {
	defaults := ideConfig{cfg: map[string]any{}, errors: map[string]error{}}
	assert.False(t, defaults.workspaceSearch(), "semantic indexing is off by default")
	assert.True(t, defaults.workspaceRegexSearch(), "regexp indexing remains on by default")
	assert.True(t, defaults.workspaceSymbolsSearch(), "symbols indexing is on by default")
	assert.Equal(t, llmsearch.DefaultConfig(), defaults.searchConfig())

	c := ideConfig{cfg: map[string]any{
		"search": map[string]any{
			"semantic_enabled":    true,
			"model":               "huggingface.co/acme/encoder-GGUF:Q4_K_M",
			"code_stretch":        900,
			"excluded_folders":    []any{"fixtures", "third_party/big"},
			"excluded_extensions": []any{"sql", "csv"},
			"idle_timeout":        "45s",
		},
	}, errors: map[string]error{}}

	got := c.searchConfig()
	want := llmsearch.DefaultOptions()
	want.CodeStretch = 900
	want.ExcludedFolders = []string{"fixtures", "third_party/big"}
	want.ExcludedExtensions = []string{"sql", "csv"}
	want.IdleTimeout = 45 * time.Second
	assert.Equal(t, llmsearch.Config{
		Enabled: true,
		Model:   "huggingface.co/acme/encoder-GGUF:Q4_K_M",
		Options: want,
	}, got)
	assert.True(t, c.workspaceSearch())
	assert.Empty(t, c.errors)

	empty := ideConfig{cfg: map[string]any{
		"search": map[string]any{"idle_timeout": ""},
	}, errors: map[string]error{}}
	assert.Equal(t, llmsearch.DefaultOptions().IdleTimeout, empty.searchConfig().Options.IdleTimeout,
		"an empty idle_timeout keeps the built-in default")
}

func TestWorkspaceSearchIndexingConfig(t *testing.T) {
	for _, tt := range []struct {
		name     string
		search   map[string]any
		semantic bool
		regexp   bool
		symbols  bool
	}{
		{"defaults", nil, false, true, true},
		{"regexp enabled", map[string]any{"regex_enabled": true}, false, true, true},
		{"semantic disabled", map[string]any{"regex_enabled": true, "semantic_enabled": false}, false, true, true},
		{"semantic enabled", map[string]any{"semantic_enabled": true}, true, true, true},
		{"semantic only", map[string]any{"regex_enabled": false, "semantic_enabled": true}, true, false, true},
		{"symbols disabled", map[string]any{"symbols_enabled": false}, false, true, false},
		{"all disabled", map[string]any{"regex_enabled": false, "semantic_enabled": false, "symbols_enabled": false}, false, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := ideConfig{cfg: map[string]any{}, errors: map[string]error{}}
			if tt.search != nil {
				c.cfg["search"] = tt.search
			}
			assert.Equal(t, tt.semantic, c.workspaceSearch())
			assert.Equal(t, tt.regexp, c.workspaceRegexSearch())
			assert.Equal(t, tt.symbols, c.workspaceSymbolsSearch())
			assert.Empty(t, c.errors)
		})
	}
}

func TestSearchConfigInvalidKeepsDefaults(t *testing.T) {
	tests := []struct {
		name   string
		search map[string]any
		key    string
	}{
		{"no model", map[string]any{"model": ""}, "search.model"},
		{"empty stretches", map[string]any{"code_stretch": 0}, "search.code_stretch"},
		{"negative stretches", map[string]any{"code_stretch": -5}, "search.code_stretch"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.search["semantic_enabled"] = true
			c := ideConfig{cfg: map[string]any{"search": tt.search}, errors: map[string]error{}}
			want := llmsearch.DefaultConfig()
			want.Enabled = true
			assert.Equal(t, want, c.searchConfig())
			assert.Contains(t, c.errors, tt.key)
		})
	}

	off := ideConfig{cfg: map[string]any{
		"search": map[string]any{"semantic_enabled": false, "model": ""},
	}, errors: map[string]error{}}
	assert.Empty(t, off.searchConfig().Model, "a disabled search needs no model")
	assert.Empty(t, off.errors)
}

// shadedWallpaper draws a wallpaper of 20x4 cells once on dev, and once
// where shaders cannot run, returning the render and what the fallback
// drew.
func shadedWallpaper(
	t *testing.T, w browser.Wallpaper, dev *gshadertest.Device,
) (call gshadertest.Call, comp *gshader.Component, fallback string) {
	t.Helper()
	const width, height = 20, 4
	c := w.NewComponent()
	comp, ok := c.(*gshader.Component)
	require.True(t, ok, "a %T", c)
	t.Cleanup(func() { _ = comp.Close() })
	comp.Resize(width, height)
	gw := &gshadertest.Writer{Ctx: dev.Context(context.Background())}
	comp.Draw(gw)
	require.Len(t, dev.Calls, 1)
	require.Len(t, gw.Images, 1, "the shader is placed")

	sw := term.NewStringWriter(width, height)
	comp.Draw(sw)
	require.NoError(t, sw.Flush())
	return dev.Calls[0], comp, strings.Join(strings.Fields(sw.String()), "")
}

func configErrs(errors map[string]error) map[string]string {
	errs := map[string]string{}
	for key, err := range errors {
		errs[key] = err.Error()
	}
	return errs
}

func TestConfigLSPDiagnosticsAttrs(t *testing.T) {
	def := idelsp.DefaultAttrSet()
	with := func(overrides idelsp.AttrSet) idelsp.AttrSet {
		ret := idelsp.DefaultAttrSet()
		maps.Copy(ret, overrides)
		return ret
	}
	tests := []struct {
		name     string
		cfg      map[string]any
		want     idelsp.AttrSet
		wantErrs []string
	}{
		{name: "no config", cfg: nil, want: def},
		{name: "no lsp diagnostics_attrs", cfg: map[string]any{"lsp": map[string]any{}}, want: def},
		{
			name: "all severities",
			cfg: map[string]any{"lsp": map[string]any{"diagnostics_attrs": map[string]any{
				"error":       map[string]any{"fg": "black", "bg": "red"},
				"warning":     map[string]any{"fg": "black", "bg": "yellow", "flags": "bold"},
				"information": map[string]any{"fg": "white", "bg": "navy"},
				"hint":        map[string]any{"bg": "gray"},
			}}},
			want: idelsp.AttrSet{
				semanticapi.DiagnosticSeverityError: {
					Fg: term.ColorBlack, Bg: term.ColorRed,
				},
				semanticapi.DiagnosticSeverityWarning: {
					Fg: term.ColorBlack, Bg: term.ColorYellow, Attrs: term.AttrBold,
				},
				semanticapi.DiagnosticSeverityInformation: {
					Fg: term.ColorWhite, Bg: term.ColorNavy,
				},
				semanticapi.DiagnosticSeverityHint: {Bg: term.ColorGray},
			},
		},
		{
			name: "omitted severities keep their default",
			cfg: map[string]any{"lsp": map[string]any{"diagnostics_attrs": map[string]any{
				"warning": map[string]any{"fg": "black", "bg": "yellow"},
			}}},
			want: with(idelsp.AttrSet{
				semanticapi.DiagnosticSeverityWarning: {
					Fg: term.ColorBlack, Bg: term.ColorYellow,
				},
			}),
		},
		{
			name: "an invalid entry is reported and skipped",
			cfg: map[string]any{"lsp": map[string]any{"diagnostics_attrs": map[string]any{
				"error":       "red",
				"warning":     map[string]any{"fg": "black", "bg": "yellow"},
				"information": map[string]any{"flags": "sparkle"},
			}}},
			want: with(idelsp.AttrSet{
				semanticapi.DiagnosticSeverityWarning: {
					Fg: term.ColorBlack, Bg: term.ColorYellow,
				},
			}),
			wantErrs: []string{"lsp.diagnostics_attrs.error", "lsp.diagnostics_attrs.information"},
		},
		{
			name:     "diagnostics_attrs that is not a map",
			cfg:      map[string]any{"lsp": map[string]any{"diagnostics_attrs": "red"}},
			want:     def,
			wantErrs: []string{"lsp.diagnostics_attrs"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := ideConfig{cfg: tt.cfg, errors: map[string]error{}}
			assert.Equal(t, tt.want, cfg.lspDiagnosticsAttrs())
			assert.ElementsMatch(t, tt.wantErrs, slices.Collect(maps.Keys(cfg.errors)))
		})
	}
}

func TestConfigIconsLeavesTheConfigUntouched(t *testing.T) {
	cfg := ideConfig{cfg: map[string]any{"browser": map[string]any{"icons": map[string]any{
		"default": "d", "terminal": "t", "console": "c", "directory": "D",
		"open_directory": "O", ".go": "g",
	}}}, errors: map[string]error{}}
	before := copyConfigValue(cfg.cfg)
	want := text.IconSet{
		Default: 'd', Terminal: 't', Shell: 'c', Directory: 'D', OpenDirectory: 'O',
		Extensions: map[string]rune{".go": 'g'},
	}
	assert.Equal(t, want, cfg.icons())
	assert.Equal(t, want, cfg.icons(), "a second read sees the same icons")
	assert.Equal(t, before, cfg.cfg)
	assert.Empty(t, cfg.errors)
}

func TestConfigWallpaperShader(t *testing.T) {
	still, err := filepath.Abs("testdata/wallpaper_still.kage")
	require.NoError(t, err)
	animation, err := filepath.Abs("testdata/wallpaper_animation.kage")
	require.NoError(t, err)
	bad := filepath.Join(t.TempDir(), "bad.kage")
	require.NoError(t, os.WriteFile(bad, []byte("package main\n\nfunc Fragment() {}\n"), 0o644))
	white := filepath.Join(t.TempDir(), "white.png")
	f, err := os.Create(white)
	require.NoError(t, err)
	require.NoError(t, png.Encode(f, image.NewGray(image.Rect(0, 0, 1, 1))))
	require.NoError(t, f.Close())

	logo := Logo{
		Wallpaper: browser.Wallpaper{NewComponent: func() browser.ComponentCloser {
			return browser.NopCloser(component.NewString("logo"))
		}},
		NewOnBackground: func() browser.ComponentCloser {
			return browser.NopCloser(component.NewString("plain"))
		},
		ShaderFPS: 1,
	}
	defaults := func(name string, set gshader.Uniforms) gshader.Uniforms {
		b, ok := kageshader.Lookup(name)
		require.True(t, ok, name)
		maps.Copy(b.Uniforms, set)
		return b.Uniforms
	}
	tests := []struct {
		name      string
		workspace map[string]any
		// wantShader is the file the shader runs, empty when it shows
		// another wallpaper.
		wantShader   string
		wantUniforms gshader.Uniforms
		wantTotal    float32
		wantAnimated bool
		wantFallback string
		wantErrs     map[string]string
	}{
		{
			name:         "a still from a path",
			workspace:    map[string]any{"wallpaper_shader": still, "wallpaper_ascii": "art"},
			wantShader:   "wallpaper_still.kage",
			wantUniforms: gshader.Uniforms{},
			wantTotal:    1,
			wantFallback: "art",
		},
		{
			name: "a shader fallback respects a solid logo background",
			workspace: map[string]any{
				"wallpaper_shader":          still,
				"wallpaper_background_attr": map[string]any{"bg": "navy"},
			},
			wantShader:   "wallpaper_still.kage",
			wantUniforms: gshader.Uniforms{},
			wantTotal:    1,
			wantFallback: "plain",
		},
		{
			name:         "an animation loops for 10s at 30 fps",
			workspace:    map[string]any{"wallpaper_shader": animation},
			wantShader:   "wallpaper_animation.kage",
			wantUniforms: gshader.Uniforms{},
			wantTotal:    300,
			wantAnimated: true,
			wantFallback: "logo",
		},
		{
			name: "a section",
			workspace: map[string]any{"wallpaper_shader": map[string]any{
				"shader": animation, "fps": 12, "duration": "2s",
				"uniforms": map[string]any{"Tint": "red"},
			}},
			wantShader:   "wallpaper_animation.kage",
			wantUniforms: gshader.Uniforms{"Tint": term.ColorRed},
			wantTotal:    24,
			wantAnimated: true,
			wantFallback: "logo",
		},
		{
			name: "an animation that is told not to animate",
			workspace: map[string]any{"wallpaper_shader": map[string]any{
				"shader": animation, "animate": false,
			}},
			wantShader:   "wallpaper_animation.kage",
			wantUniforms: gshader.Uniforms{},
			wantTotal:    1,
			wantFallback: "logo",
		},
		{
			name: "uniforms converted by their declared type",
			workspace: map[string]any{"wallpaper_shader": map[string]any{
				"shader": still, "seed": 7,
				"uniforms": map[string]any{
					"Tint": "#102030", "Bands": int64(4), "Stops": []any{0.25, 1},
					"Background": "default",
				},
			}},
			wantShader: "wallpaper_still.kage",
			wantUniforms: gshader.Uniforms{
				"Seed": float32(7), "Tint": term.NewHexColor(0x102030), "Bands": 4,
				"Stops": []float32{0.25, 1}, "Background": term.ColorDefault,
			},
			wantTotal:    1,
			wantFallback: "logo",
		},
		{
			name: "invalid section keys keep their defaults",
			workspace: map[string]any{"wallpaper_shader": map[string]any{
				"shader": animation, "fps": 0, "duration": "-1s", "animate": "yes", "seed": 1.5,
				"uniforms": map[string]any{
					"Tint": "mauvish", "Progress": 1, "Missing": 1, "Resolution": []any{1, 2, 3},
				},
			}},
			wantShader:   "wallpaper_animation.kage",
			wantUniforms: gshader.Uniforms{},
			wantTotal:    300,
			wantAnimated: true,
			wantFallback: "logo",
			wantErrs: map[string]string{
				"workspace.wallpaper_shader.fps":                 "must be a number of frames per second from 1 to 120",
				"workspace.wallpaper_shader.duration":            `must be a positive duration, such as "10s"`,
				"workspace.wallpaper_shader.animate":             "type is invalid",
				"workspace.wallpaper_shader.seed":                `must be a whole number or "random"`,
				"workspace.wallpaper_shader.uniforms.Tint":       `unknown colour "mauvish"`,
				"workspace.wallpaper_shader.uniforms.Progress":   "is set from the time",
				"workspace.wallpaper_shader.uniforms.Missing":    "wallpaper_animation.kage declares no uniform Missing",
				"workspace.wallpaper_shader.uniforms.Resolution": "wallpaper_animation.kage: uniform Resolution: a vec2 takes 2 values, got 3",
			},
		},
		{
			name: "a whole-number seed",
			workspace: map[string]any{"wallpaper_shader": map[string]any{
				"shader": still, "seed": "often",
			}},
			wantShader:   "wallpaper_still.kage",
			wantUniforms: gshader.Uniforms{},
			wantTotal:    1,
			wantFallback: "logo",
			wantErrs: map[string]string{
				"workspace.wallpaper_shader.seed": `must be a whole number or "random"`,
			},
		},
		{
			name:         "over a picture, which it falls back to",
			workspace:    map[string]any{"wallpaper_shader": still, "wallpaper_image": white},
			wantShader:   "wallpaper_still.kage",
			wantUniforms: gshader.Uniforms{},
			wantTotal:    1,
		},
		{
			name:         "a built-in shader by name",
			workspace:    map[string]any{"wallpaper_shader": "plasma"},
			wantShader:   "plasma.kage",
			wantUniforms: defaults("plasma", nil),
			wantTotal:    300,
			wantAnimated: true,
			wantFallback: "logo",
		},
		{
			name:         "a built-in still",
			workspace:    map[string]any{"wallpaper_shader": "gradient"},
			wantShader:   "gradient.kage",
			wantUniforms: defaults("gradient", nil),
			wantTotal:    1,
			wantFallback: "logo",
		},
		{
			name: "a built-in's uniforms over its defaults",
			workspace: map[string]any{"wallpaper_shader": map[string]any{
				"shader": "noise", "seed": 3, "uniforms": map[string]any{"To": "red", "Scale": 5},
			}},
			wantShader: "noise.kage",
			wantUniforms: defaults("noise", gshader.Uniforms{
				"Seed": float32(3), "To": term.ColorRed, "Scale": float32(5),
			}),
			wantTotal:    300,
			wantAnimated: true,
			wantFallback: "logo",
		},
		{
			name:      "an unknown built-in",
			workspace: map[string]any{"wallpaper_shader": "sparkles", "wallpaper_ascii": "art"},
			wantErrs: map[string]string{
				"workspace.wallpaper_shader": `no built-in shader "sparkles", only blaze, gradient, inferno, ` +
					`noise and plasma; a file must end in .kage`,
			},
		},
		{
			name:      "an empty shader shows the next wallpaper",
			workspace: map[string]any{"wallpaper_shader": map[string]any{"shader": ""}, "wallpaper_ascii": "art"},
		},
		{
			name:      "a missing file",
			workspace: map[string]any{"wallpaper_shader": "/nonexistent.kage", "wallpaper_ascii": "art"},
			wantErrs: map[string]string{
				"workspace.wallpaper_shader": "read shader: open /nonexistent.kage: no such file or directory",
			},
		},
		{
			name:      "a file that is not a shader",
			workspace: map[string]any{"wallpaper_shader": bad, "wallpaper_ascii": "art"},
			wantErrs: map[string]string{
				"workspace.wallpaper_shader": "bad.kage: missing the //kage:unit pixels directive",
			},
		},
		{
			name:      "neither a path nor a section",
			workspace: map[string]any{"wallpaper_shader": 42, "wallpaper_ascii": "art"},
			wantErrs: map[string]string{
				"workspace.wallpaper_shader": "must name a built-in shader or a .kage file, or be a section with its shader",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{
				cfg:    map[string]any{"workspace": tc.workspace},
				errors: map[string]error{},
				logo:   &logo,
			}
			wallpaper := cfg.wallpaper()
			wantErrs := tc.wantErrs
			if wantErrs == nil {
				wantErrs = map[string]string{}
			}
			assert.Equal(t, wantErrs, configErrs(cfg.errors))
			if tc.wantShader == "" {
				_, ok := wallpaper.NewComponent().(*gshader.Component)
				assert.False(t, ok, "shows another wallpaper")
				return
			}
			assert.Zero(t, cfg.intro().fps, "a shader replaces the logo's intro")
			call, comp, fallback := shadedWallpaper(t, wallpaper, &gshadertest.Device{})
			run, ok := call.Node.(gshader.RunNode)
			require.True(t, ok, gshadertest.Format(call.Node))
			assert.Equal(t, tc.wantShader, run.Program.Name())
			assert.Equal(t, image.Pt(20, 4), call.Size)
			assert.Equal(t, tc.wantTotal, run.Uniforms[gshader.UniformTotal])
			for _, builtin := range []string{gshader.UniformFrame, gshader.UniformTotal, gshader.UniformProgress} {
				delete(run.Uniforms, builtin)
			}
			assert.Equal(t, tc.wantUniforms, run.Uniforms)
			assert.Equal(t, tc.wantAnimated, !comp.Done())
			assert.Equal(t, tc.wantFallback, fallback, "the terminal shows the rest of the chain")
		})
	}
}

func TestConfigWallpaperShaderRandomSeed(t *testing.T) {
	still, err := filepath.Abs("testdata/wallpaper_still.kage")
	require.NoError(t, err)
	seeds := map[float32]bool{}
	for range 10 {
		cfg := &ideConfig{
			cfg: map[string]any{"workspace": map[string]any{
				"wallpaper_shader": map[string]any{"shader": still, "seed": "random"},
			}},
			errors: map[string]error{},
		}
		call, _, _ := shadedWallpaper(t, cfg.wallpaper(), &gshadertest.Device{})
		require.Empty(t, cfg.errors)
		seed, ok := gshadertest.Uniform(t, call.Node, gshader.UniformSeed).(float32)
		require.True(t, ok)
		seeds[seed] = true
	}
	assert.Greater(t, len(seeds), 1, "each load picks a seed")
}

func TestConfigWallpaperShaderImages(t *testing.T) {
	images, err := filepath.Abs("testdata/wallpaper_images.kage")
	require.NoError(t, err)
	still, err := filepath.Abs("testdata/wallpaper_still.kage")
	require.NoError(t, err)
	dir := t.TempDir()
	// wide writes a PNG of width pixels, which tell the inputs apart.
	wide := func(width int) string {
		path := filepath.Join(dir, fmt.Sprintf("%d.png", width))
		f, err := os.Create(path)
		require.NoError(t, err)
		require.NoError(t, png.Encode(f, image.NewGray(image.Rect(0, 0, width, 1))))
		require.NoError(t, f.Close())
		return path
	}
	one, two, three := wide(1), wide(2), wide(3)
	shader := func(name string, images map[string]any) map[string]any {
		return map[string]any{"shader": name, "images": images}
	}
	tests := []struct {
		name      string
		workspace map[string]any
		// wantInputs and wantFocusInputs are the widths of the images of the
		// shader's inputs, 0 for an input without pixels. wantFocusInputs
		// is nil without a focus wallpaper.
		wantInputs      []int
		wantFocusInputs []int
		wantErrs        map[string]string
	}{
		{
			name:       "the wallpaper image is imageSrc0",
			workspace:  map[string]any{"wallpaper_shader": images, "wallpaper_image": one},
			wantInputs: []int{1, 0, 0},
		},
		{
			name:       "a section of the wallpaper image",
			workspace:  map[string]any{"wallpaper_shader": images, "wallpaper_image": map[string]any{"path": two, "fit": "cover"}},
			wantInputs: []int{2, 0, 0},
		},
		{
			name:       "without a wallpaper image, no input has pixels",
			workspace:  map[string]any{"wallpaper_shader": images, "wallpaper_image_ascii": one},
			wantInputs: []int{0, 0, 0},
		},
		{
			name: "images set the other inputs",
			workspace: map[string]any{
				"wallpaper_shader": shader(images, map[string]any{"imageSrc1": two, "imageSrc2": three}),
				"wallpaper_image":  one,
			},
			wantInputs: []int{1, 2, 3},
		},
		{
			name: "an image replaces the wallpaper image",
			workspace: map[string]any{
				"wallpaper_shader": shader(images, map[string]any{"imageSrc0": three}),
				"wallpaper_image":  one,
			},
			wantInputs: []int{3, 0, 0},
		},
		{
			name: "an empty path leaves its input without pixels",
			workspace: map[string]any{
				"wallpaper_shader": shader(images, map[string]any{"imageSrc0": ""}),
				"wallpaper_image":  one,
			},
			wantInputs: []int{0, 0, 0},
		},
		{
			name:       "a shader that reads no image gets none",
			workspace:  map[string]any{"wallpaper_shader": still, "wallpaper_image": one},
			wantInputs: []int{},
		},
		{
			name: "images that cannot be read leave their inputs without pixels",
			workspace: map[string]any{
				"wallpaper_shader": shader(images, map[string]any{
					"imageSrc0": 42, "imageSrc1": "/nonexistent.png", "imageSrc3": two, "logo": two,
				}),
				"wallpaper_image": one,
			},
			wantInputs: []int{0, 0, 0},
			wantErrs: map[string]string{
				"workspace.wallpaper_shader.images.imageSrc0": "must be the path of an image",
				"workspace.wallpaper_shader.images.imageSrc1": `open image "/nonexistent.png": ` +
					"open /nonexistent.png: no such file or directory",
				"workspace.wallpaper_shader.images.imageSrc3": "wallpaper_images.kage does not read imageSrc3",
				"workspace.wallpaper_shader.images.logo":      "is not one of imageSrc0 to imageSrc3",
			},
		},
		{
			name: "images that are not a map",
			workspace: map[string]any{
				"wallpaper_shader": map[string]any{"shader": images, "images": two},
				"wallpaper_image":  one,
			},
			wantInputs: []int{1, 0, 0},
			wantErrs: map[string]string{
				"workspace.wallpaper_shader.images": "must map imageSrc0 to imageSrc3 to the paths of images",
			},
		},
		{
			name: "a focus shader reads neither the wallpaper image nor the images",
			workspace: map[string]any{
				"wallpaper_shader":       shader(images, map[string]any{"imageSrc1": two}),
				"wallpaper_image":        one,
				"focus_wallpaper_shader": images,
			},
			wantInputs:      []int{1, 2, 0},
			wantFocusInputs: []int{0, 0, 0},
		},
		{
			name: "a focus shader reads the focus wallpaper image and its own images",
			workspace: map[string]any{
				"wallpaper_shader":       images,
				"wallpaper_image":        one,
				"focus_wallpaper_shader": shader(images, map[string]any{"imageSrc2": two}),
				"focus_wallpaper_image":  three,
			},
			wantInputs:      []int{1, 0, 0},
			wantFocusInputs: []int{3, 0, 2},
		},
	}
	widths := func(t *testing.T, call gshadertest.Call) []int {
		t.Helper()
		run, ok := call.Node.(gshader.RunNode)
		require.True(t, ok, gshadertest.Format(call.Node))
		got := []int{}
		for _, in := range run.Inputs {
			r, ok := in.(gshader.ResourceNode)
			require.True(t, ok, gshadertest.Format(in))
			width := 0
			if r.Src != nil {
				width = r.Src.Bounds().Dx()
			}
			got = append(got, width)
		}
		return got
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{"workspace": tt.workspace}, errors: map[string]error{}}
			wallpaper := cfg.wallpaper()
			wantErrs := tt.wantErrs
			if wantErrs == nil {
				wantErrs = map[string]string{}
			}
			assert.Equal(t, wantErrs, configErrs(cfg.errors))
			dev := &gshadertest.Device{}
			call, _, _ := shadedWallpaper(t, wallpaper, dev)
			assert.Equal(t, tt.wantInputs, widths(t, call))
			dev.Calls = nil
			again, _, _ := shadedWallpaper(t, wallpaper, dev)
			gshadertest.AssertEqual(t, call.Node, again.Node, "windows share the images")
			if tt.wantFocusInputs == nil {
				return
			}
			require.NotNil(t, wallpaper.Focus)
			focus, _, _ := shadedWallpaper(t, *wallpaper.Focus, &gshadertest.Device{})
			assert.Equal(t, tt.wantFocusInputs, widths(t, focus))
		})
	}
}

func TestConfigWallpaperShaderSharesItsRenderingAcrossWindows(t *testing.T) {
	still, err := filepath.Abs("testdata/wallpaper_still.kage")
	require.NoError(t, err)
	cfg := &ideConfig{
		cfg:    map[string]any{"workspace": map[string]any{"wallpaper_shader": still}},
		errors: map[string]error{},
	}
	wallpaper := cfg.wallpaper()
	dev := &gshadertest.Device{}
	a, _, _ := shadedWallpaper(t, wallpaper, dev)
	dev.Calls = nil
	b, _, _ := shadedWallpaper(t, wallpaper, dev)
	assert.Equal(t, a.Key, b.Key, "windows of one wallpaper share a key")
	other, _, _ := shadedWallpaper(t, cfg.wallpaper(), &gshadertest.Device{})
	assert.NotEqual(t, a.Key, other.Key, "another load has its own")
}

func TestConfigWallpaperShaderReportsRuntimeErrorsOnce(t *testing.T) {
	still, err := filepath.Abs("testdata/wallpaper_still.kage")
	require.NoError(t, err)
	var notified []string
	cfg := &ideConfig{
		cfg:         map[string]any{"workspace": map[string]any{"wallpaper_shader": still}},
		errors:      map[string]error{},
		notifyError: func(err error) { notified = append(notified, err.Error()) },
	}
	wallpaper := cfg.wallpaper()
	dev := &gshadertest.Device{Err: fmt.Errorf("compile: boom")}
	for range 2 {
		comp := wallpaper.NewComponent()
		comp.Resize(4, 4)
		for range 2 {
			comp.Draw(&gshadertest.Writer{Ctx: dev.Context(context.Background())})
		}
	}
	assert.Equal(t, []string{"workspace.wallpaper_shader: compile: boom"}, notified,
		"once, however many windows show it")
}

func TestConfigWallpaperShaderUnderFrame(t *testing.T) {
	still, err := filepath.Abs("testdata/wallpaper_still.kage")
	require.NoError(t, err)
	tests := []struct {
		name    string
		section map[string]any
		// wantSize is the picture the shader renders in a framed tile of
		// 8x5 cells.
		wantSize image.Point
		wantErrs map[string]string
	}{
		{name: "covers the frame by default", section: map[string]any{}, wantSize: image.Pt(8, 5)},
		{name: "stops inside the frame when turned off", section: map[string]any{"under_frame": false}, wantSize: image.Pt(6, 3)},
		{
			name:     "an invalid value keeps the default",
			section:  map[string]any{"under_frame": "no"},
			wantSize: image.Pt(8, 5),
			wantErrs: map[string]string{"workspace.wallpaper_shader.under_frame": "type is invalid"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.section["shader"] = still
			cfg := &ideConfig{
				cfg:    map[string]any{"workspace": map[string]any{"wallpaper_shader": tt.section}},
				errors: map[string]error{},
			}
			comp := cfg.wallpaper().NewComponent()
			t.Cleanup(func() { _ = comp.Close() })
			wantErrs := tt.wantErrs
			if wantErrs == nil {
				wantErrs = map[string]string{}
			}
			assert.Equal(t, wantErrs, configErrs(cfg.errors))

			wm, _ := tcomponent.NewWindowManager(comp, tcomponent.WindowManagerConfig{
				Frame:               true,
				FrameGraphicsImages: imageuri.NewCache(storagestub.NewInMemoryService()),
				Interrupter:         term.NopInterrupter(),
			})
			t.Cleanup(func() { _ = wm.Close() })
			wm.Resize(8, 5)
			dev := &gshadertest.Device{}
			wm.Draw(&gshadertest.Writer{Ctx: dev.Context(context.Background())})
			require.Len(t, dev.Calls, 1)
			assert.Equal(t, tt.wantSize, dev.Calls[0].Size)
		})
	}
}

func TestConfigFocusWallpaperShader(t *testing.T) {
	still, err := filepath.Abs("testdata/wallpaper_still.kage")
	require.NoError(t, err)
	animation, err := filepath.Abs("testdata/wallpaper_animation.kage")
	require.NoError(t, err)
	focused, err := filepath.Abs("testdata/wallpaper_focused.kage")
	require.NoError(t, err)
	tests := []struct {
		name      string
		workspace map[string]any
		// wantBase is the shader the wallpaper runs, wallpaper_still.kage
		// when empty.
		wantBase string
		// wantFocus is the shader the focus wallpaper runs, empty for
		// none, and "-" for no focus wallpaper.
		wantFocus string
		// wantFocused is the Focused uniform of the wallpaper and of the
		// focus wallpaper, nil when unset.
		wantFocused [2]any
	}{
		{name: "no focus keys", workspace: map[string]any{"wallpaper_shader": still}, wantFocus: "-"},
		{
			name:      "a focus shader",
			workspace: map[string]any{"wallpaper_shader": still, "focus_wallpaper_shader": animation},
			wantFocus: "wallpaper_animation.kage",
		},
		{
			name:      "a focus section",
			workspace: map[string]any{"wallpaper_shader": still, "focus_wallpaper_shader": map[string]any{"shader": animation}},
			wantFocus: "wallpaper_animation.kage",
		},
		{
			name:      "a focus text replaces the shader",
			workspace: map[string]any{"wallpaper_shader": still, "focus_wallpaper_ascii": "F"},
		},
		{
			name:        "a shader that declares Focused draws the focus without focus keys",
			workspace:   map[string]any{"wallpaper_shader": focused},
			wantBase:    "wallpaper_focused.kage",
			wantFocus:   "wallpaper_focused.kage",
			wantFocused: [2]any{nil, float32(1)},
		},
		{
			name: "a shader's uniforms set Focused themselves",
			workspace: map[string]any{"wallpaper_shader": map[string]any{
				"shader": focused, "uniforms": map[string]any{"Focused": 0.5},
			}},
			wantBase:    "wallpaper_focused.kage",
			wantFocus:   "wallpaper_focused.kage",
			wantFocused: [2]any{float32(0.5), float32(0.5)},
		},
		{
			name:        "a focus shader is told the focus",
			workspace:   map[string]any{"wallpaper_shader": still, "focus_wallpaper_shader": focused},
			wantFocus:   "wallpaper_focused.kage",
			wantFocused: [2]any{nil, float32(1)},
		},
		{
			name: "a focus key over a shader that declares Focused",
			workspace: map[string]any{
				"wallpaper_shader": focused, "focus_wallpaper_background_attr": map[string]any{"bg": "navy"},
			},
			wantBase:    "wallpaper_focused.kage",
			wantFocus:   "wallpaper_focused.kage",
			wantFocused: [2]any{nil, float32(1)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &ideConfig{cfg: map[string]any{"workspace": tc.workspace}, errors: map[string]error{}}
			wallpaper := cfg.wallpaper()
			require.Empty(t, cfg.errors)
			call, _, _ := shadedWallpaper(t, wallpaper, &gshadertest.Device{})
			wantBase := cmp.Or(tc.wantBase, "wallpaper_still.kage")
			run := call.Node.(gshader.RunNode)
			assert.Equal(t, wantBase, run.Program.Name())
			assert.Equal(t, tc.wantFocused[0], run.Uniforms[gshader.UniformFocused])
			switch tc.wantFocus {
			case "-":
				assert.Nil(t, wallpaper.Focus)
			case "":
				require.NotNil(t, wallpaper.Focus)
				_, ok := wallpaper.Focus.NewComponent().(*gshader.Component)
				assert.False(t, ok)
			default:
				require.NotNil(t, wallpaper.Focus)
				focus, _, _ := shadedWallpaper(t, *wallpaper.Focus, &gshadertest.Device{})
				run := focus.Node.(gshader.RunNode)
				assert.Equal(t, tc.wantFocus, run.Program.Name())
				assert.Equal(t, tc.wantFocused[1], run.Uniforms[gshader.UniformFocused])
				assert.NotEqual(t, call.Key, focus.Key)
			}
		})
	}
}

func TestConfigShaderFiles(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	shader := func(key, path string) shaderFile {
		return shaderFile{key: []string{"workspace", key}, path: path}
	}
	tests := []struct {
		name       string
		workspace  map[string]any
		animations map[string]any
		want       []shaderFile
	}{
		{name: "no shader", workspace: map[string]any{}},
		{name: "a built-in", workspace: map[string]any{"wallpaper_shader": "gradient"}},
		{name: "turned off", workspace: map[string]any{"wallpaper_shader": ""}},
		{
			name:      "a path",
			workspace: map[string]any{"wallpaper_shader": "/etc/wall.kage"},
			want:      []shaderFile{shader("wallpaper_shader", "/etc/wall.kage")},
		},
		{
			name: "a section and a focus shader",
			workspace: map[string]any{
				"wallpaper_shader":       map[string]any{"shader": "~/wall.kage", "fps": 12},
				"focus_wallpaper_shader": "/etc/focus.kage",
			},
			want: []shaderFile{
				shader("wallpaper_shader", filepath.Join(home, "wall.kage")),
				shader("focus_wallpaper_shader", "/etc/focus.kage"),
			},
		},
		{
			name:      "a section without a shader",
			workspace: map[string]any{"wallpaper_shader": map[string]any{"fps": 12}},
		},
		{name: "not a shader", workspace: map[string]any{"wallpaper_shader": 42}},
		{
			name:      "the shaders over working tabs",
			workspace: map[string]any{"wallpaper_shader": "/etc/wall.kage"},
			animations: map[string]any{
				"active_content_tab":   map[string]any{"shader": "$HOME/tab.kage", "fps": 30},
				"active_workspace_tab": map[string]any{"shader": "shine"},
			},
			want: []shaderFile{
				shader("wallpaper_shader", "/etc/wall.kage"),
				{key: []string{"animations", "active_content_tab", "shader"}, path: filepath.Join(home, "tab.kage")},
			},
		},
		{
			name:       "working tabs without a shader file",
			workspace:  map[string]any{},
			animations: map[string]any{"active_content_tab": false, "active_workspace_tab": map[string]any{"shader": 42}},
		},
		{
			name:      "the other animations",
			workspace: map[string]any{},
			animations: map[string]any{
				"loading_diffview": map[string]any{"shader": "/etc/diffview.kage"},
				"pending_tab": map[string]any{
					"shader": "/etc/pending.kage",
					"reveal": map[string]any{"shader": "/etc/reveal.kage"},
				},
				"loading_workspace": map[string]any{"shader": "/etc/loading.kage"},
				"open_workspace":    map[string]any{"shader": "burn"},
				"command_prompt":    map[string]any{"shader": "/etc/prompt.kage"},
				"cursor":            map[string]any{"shader": "/etc/cursor.kage"},
				"screensaver": map[string]any{"shaders": []any{
					"rain", "/etc/tide.kage", map[string]any{"shader": "/etc/storm.kage"}, 42,
				}},
			},
			want: []shaderFile{
				{key: []string{"animations", "loading_diffview", "shader"}, path: "/etc/diffview.kage"},
				{key: []string{"animations", "pending_tab", "shader"}, path: "/etc/pending.kage"},
				{key: []string{"animations", "loading_workspace", "shader"}, path: "/etc/loading.kage"},
				{key: []string{"animations", "command_prompt", "shader"}, path: "/etc/prompt.kage"},
				{key: []string{"animations", "cursor", "shader"}, path: "/etc/cursor.kage"},
				{key: []string{"animations", "pending_tab", "reveal", "shader"}, path: "/etc/reveal.kage"},
				{key: []string{"animations", "screensaver", "shaders"}, path: "/etc/tide.kage"},
				{key: []string{"animations", "screensaver", "shaders"}, path: "/etc/storm.kage"},
			},
		},
		{
			name:       "a single screensaver shader",
			workspace:  map[string]any{},
			animations: map[string]any{"screensaver": map[string]any{"shaders": "/etc/tide.kage"}},
			want: []shaderFile{
				{key: []string{"animations", "screensaver", "shaders"}, path: "/etc/tide.kage"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := ideConfig{cfg: map[string]any{
				"workspace": tt.workspace, "animations": tt.animations,
			}, errors: map[string]error{}}
			assert.Equal(t, tt.want, cfg.shaderFiles())
			assert.Empty(t, cfg.errors, "the HUD reports them")
		})
	}
}

func TestConfigWatchedFiles(t *testing.T) {
	included := []string{"/etc/rune.yaml", "/etc/hud.yaml"}
	cfg := ideConfig{
		cfg: map[string]any{"workspace": map[string]any{
			"wallpaper_shader": "/etc/wall.kage", "focus_wallpaper_shader": "gradient",
		}},
		errors:        map[string]error{},
		includedFiles: slices.Clip(included),
	}
	assert.Equal(t, []string{"/etc/rune.yaml", "/etc/hud.yaml", "/etc/wall.kage"}, cfg.watchedFiles())
	assert.Equal(t, []string{"/etc/rune.yaml", "/etc/hud.yaml"}, cfg.includedFiles)
}

func TestTickInterrupter(t *testing.T) {
	var scheduled int
	i := tickInterrupter(func(fn func()) bool { scheduled++; fn(); return true })
	require.NoError(t, i.Interrupt(context.Background()))
	assert.Equal(t, 1, scheduled)
	require.Error(t, tickInterrupter(func(func()) bool { return false }).Interrupt(context.Background()))
	require.Error(t, tickInterrupter(nil).Interrupt(context.Background()))
}
