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

// Package idediff opens a code review of a git diff: it swaps the
// layout of the workspace for a toolbar, a tree of the changed files and
// one or two diff panes, and puts the layout back on close.
package idediff

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"runtime"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/browser"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/extension/extutil"
	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/keymeta"
	"unstable.build/rune/internal/text"
)

// Config configures reviews.
type Config struct {
	Options diffview.Options
	Styles  diffview.Styles
	Icons   diffview.Icons
	TabIcon rune
	// TreeWidth is the width of the tree of changed files.
	TreeWidth int
	// CollapseThreshold is the number of changed lines above which every
	// file starts folded.
	CollapseThreshold int
	// MaxFileBytes is the size above which a file shows a notice
	// instead of its diff.
	MaxFileBytes int
	// MaxHighlightBytes is the size above which a file is not syntax
	// highlighted.
	MaxHighlightBytes int
	// Remote names the git remote the code host button opens.
	Remote string
	// CloneDir is where the repositories of pull requests that no
	// workspace holds are cloned, as host/owner/repo under it. It may
	// start with $RUNE_DATADIR or ~/, which name the local data and home
	// directories.
	CloneDir string
	// AutoRefresh refreshes a review of the working tree when a file is
	// saved.
	AutoRefresh bool
	// Hatch draws the rows a side of a split view has no line on, as
	// editors draw the rows past the end of a file.
	Hatch tcomponent.HatchStyle
	// KeyBindings bind keys pressed in a pane or in the tree to
	// subcommands of diffview. They take the keys before the editor does.
	KeyBindings []KeyBinding
	// HostLink is what the code host button does with the address of the
	// comparison on the code host.
	HostLink HostLink
	// Modal is whether the editor of the panes and the tree has modes, as
	// vi and Helix do: KeyBindings then only take a key while the editor
	// is ready for a command, so the keys its own commands wait for, such
	// as the o of zo, reach it.
	Modal bool
	// Buttons are the attributes of the buttons of the toolbar and the
	// settings panel, as those of the options of prompts; their
	// Background is Styles.Text.
	Buttons diffview.ButtonStyle
	// ButtonImages, when set, returns the images drawn under the
	// buttons, nil for none.
	ButtonImages func() *component.ButtonImages
	// BaseURI is the namespace of the addresses of the panes, the trees
	// and the composers of reviews; zero is diffview.BaseURI.
	BaseURI workspaceapi.URI
}

// HostLink is what the code host button does with the address of the
// comparison on the code host.
type HostLink uint8

const (
	// HostLinkCopy copies it to the clipboard.
	HostLinkCopy HostLink = iota
	// HostLinkOpen opens it as Host.OpenURL opens links.
	HostLinkOpen
)

// KeyBinding binds a sequence of keys to a subcommand of diffview, such
// as "next hunk".
type KeyBinding struct {
	Keys       []term.KeyComb
	Subcommand string
}

// Visual reports whether the binding takes its keys while the editor of
// a pane, which has modes, selects rows: only commenting acts on a
// selection, and every other key keeps its meaning to the editor, such
// as the o that moves to the other end of the selection.
func (b KeyBinding) Visual() bool {
	return strings.Join(strings.Fields(b.Subcommand), " ") == "comment"
}

// composes reports whether the binding opens a composer.
func (b KeyBinding) composes() bool {
	switch strings.Join(strings.Fields(b.Subcommand), " ") {
	case "comment", "comment file", "summary":
		return true
	}
	return false
}

// commentKeys returns the keys bound to commenting, as the user reads
// them, or false when none are.
func (c Config) commentKeys() (string, bool) {
	for _, b := range c.KeyBindings {
		if !b.Visual() {
			continue
		}
		var keys strings.Builder
		for _, k := range b.Keys {
			keys.WriteString(k.String())
		}
		return keys.String(), true
	}
	return "", false
}

// Keys parses a sequence of keys of a KeyBinding, such as "]c".
func Keys(spec string) ([]term.KeyComb, error) {
	keys, err := term.ParseKeys(spec)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, errors.New("no keys")
	}
	return keys, nil
}

func mustKeys(spec string) []term.KeyComb {
	keys, err := Keys(spec)
	if err != nil {
		panic(fmt.Sprintf("idediff: bad default key binding %q: %v", spec, err))
	}
	return keys
}

// DefaultConfig is the Config a review uses when the configuration says
// nothing.
func DefaultConfig() Config {
	prompt := browser.DefaultConfig().PromptConfig
	return Config{
		Buttons:           diffview.ButtonStyle{Idle: prompt.TextAttr, Selected: prompt.HighlightAttr, Pressed: prompt.ClickedAttr},
		Options:           diffview.DefaultOptions(),
		Styles:            diffview.DefaultStyles(),
		TreeWidth:         32,
		CollapseThreshold: 5000,
		MaxFileBytes:      2 << 20,
		MaxHighlightBytes: 512 << 10,
		Remote:            "origin",
		CloneDir:          "$RUNE_DATADIR/repos",
		AutoRefresh:       true,
		// Keys that edit in every editor, which a read-only review has
		// no use for, so motions keep their meaning.
		KeyBindings: []KeyBinding{
			{Keys: mustKeys("C"), Subcommand: "comment file"},
			{Keys: mustKeys("[c"), Subcommand: "prev hunk"},
			{Keys: mustKeys("[f"), Subcommand: "prev file"},
			{Keys: mustKeys("[m"), Subcommand: "prev comment"},
			{Keys: mustKeys("]c"), Subcommand: "next hunk"},
			{Keys: mustKeys("]f"), Subcommand: "next file"},
			{Keys: mustKeys("]m"), Subcommand: "next comment"},
			{Keys: mustKeys("c"), Subcommand: "comment"},
			{Keys: mustKeys("o"), Subcommand: "toggle"},
			{Keys: mustKeys("q"), Subcommand: "close"},
			{Keys: mustKeys("s"), Subcommand: "view toggle"},
			// The fold keys of vi, a file being a fold.
			{Keys: mustKeys("zC"), Subcommand: "collapse all"},
			{Keys: mustKeys("zM"), Subcommand: "collapse all"},
			{Keys: mustKeys("zO"), Subcommand: "expand all"},
			{Keys: mustKeys("zR"), Subcommand: "expand all"},
			{Keys: mustKeys("za"), Subcommand: "toggle"},
			{Keys: mustKeys("zc"), Subcommand: "collapse"},
			{Keys: mustKeys("zo"), Subcommand: "expand"},
		},
	}
}

// ParseConfig reads the configuration of reviews from root, the whole
// configuration of Rune: its diffview section, and the icons, tab width,
// stripes past the end of a file, editor mode, meta key and prompt
// buttons the rest of the workspace is drawn with. A setting left out or
// invalid keeps its default. errs holds the invalid settings of the
// diffview section by their path, such as diffview.tree_width; whoever
// reads the other settings for the workspace reports theirs.
//
// The backgrounds of changed lines that are colors of the theme, as the
// defaults are, are blended with the theme's background: see
// lineTint. Those set as hex values are used as they are.
func ParseConfig(root config.Config) (Config, map[string]error) {
	ret, errs := parseConfig(root)
	ret.Styles.AddLine.Bg = tintLine(root, ret.Styles.AddLine.Bg)
	ret.Styles.DelLine.Bg = tintLine(root, ret.Styles.DelLine.Bg)
	return ret, errs
}

// lineTint is how much of its color the background of a changed line
// keeps, the rest being the theme's background. A theme's green and red
// are meant for text, and at full strength under the syntax colors of
// the line they leave it hard to read.
const lineTint = 0.4

// tintLine returns c, a background of changed lines, blended with the
// background of the theme of root when c is one of its colors.
func tintLine(root config.Config, c term.Color) term.Color {
	if !c.Valid() || c.IsRGB() {
		return c
	}
	bg, err := extutil.GetThemeBackground(root)
	if err != nil || bg == term.ColorDefault {
		return c
	}
	fg, err := extutil.GetColorRGB(root, c)
	if err != nil || !fg.IsRGB() {
		return c
	}
	br, bgg, bb := bg.RGB()
	fr, fgg, fb := fg.RGB()
	mix := func(b, f int32) int32 {
		return b + int32(math.Round(float64(f-b)*lineTint))
	}
	return term.NewRGBColor(mix(br, fr), mix(bgg, fgg), mix(bb, fb))
}

func parseConfig(root config.Config) (ret Config, errs map[string]error) {
	ret = DefaultConfig()
	errs = map[string]error{}
	ret.TabIcon = '\uf4d2'
	ret.Icons = parseIcons(root)
	ret.Options.TabWidth = text.DefaultConfig().Tabspaces
	if editor, ok := section(root, "editor"); ok {
		if tabs, err := editor.GetInt("tabspaces"); err == nil {
			ret.Options.TabWidth = tabs
		}
	}
	ret.Hatch = parseHatch(root)
	mode, err := extutil.BuiltinEditorMode(root)
	if err != nil {
		mode = "vim"
	}
	ret.Modal = mode == "vim" || mode == "helix"
	if prompt, ok := section(root, "browser", "prompt"); ok {
		for key, dst := range map[string]*term.Attributes{
			"text_attr":      &ret.Buttons.Idle,
			"highlight_attr": &ret.Buttons.Selected,
			"clicked_attr":   &ret.Buttons.Pressed,
		} {
			if attrs, err := config.GetAttributes(prompt, key); err == nil {
				*dst = attrs
			}
		}
	}
	cfg, err := root.GetConfig("diffview")
	if err != nil {
		if err != config.ErrNotFound {
			errs["diffview"] = err
		}
		return ret, errs
	}
	fail := func(key string, err error) {
		if err != config.ErrNotFound {
			errs["diffview."+key] = err
		}
	}
	count := func(key string, least int, dst *int) {
		v, err := cfg.GetInt(key)
		switch {
		case err != nil:
			fail(key, err)
		case v < least:
			fail(key, fmt.Errorf("must be at least %d, got %d", least, v))
		default:
			*dst = v
		}
	}
	flag := func(key string, dst *bool) {
		v, err := cfg.GetBool(key)
		if err != nil {
			fail(key, err)
			return
		}
		*dst = v
	}
	choice := func(key string, choices ...string) (int, bool) {
		v, err := cfg.GetString(key)
		if err != nil {
			fail(key, err)
			return 0, false
		}
		if i := slices.Index(choices, v); i >= 0 {
			return i, true
		}
		fail(key, fmt.Errorf("must be one of %s, got %q", strings.Join(choices, ", "), v))
		return 0, false
	}
	count("tree_width", 1, &ret.TreeWidth)
	count("context_lines", 0, &ret.Options.ContextLines)
	count("collapse_threshold", 0, &ret.CollapseThreshold)
	count("max_file_bytes", 0, &ret.MaxFileBytes)
	count("max_highlight_bytes", 0, &ret.MaxHighlightBytes)
	flag("backgrounds", &ret.Options.Backgrounds)
	flag("line_numbers", &ret.Options.LineNumbers)
	flag("word_wrap", &ret.Options.WordWrap)
	flag("auto_refresh", &ret.AutoRefresh)
	if i, ok := choice("view", "unified", "split"); ok {
		ret.Options.View = diffview.View(i)
	}
	if i, ok := choice("indicator", "bars", "signs", "none"); ok {
		ret.Options.Indicator = diffview.Indicator(i)
	}
	if remote, err := cfg.GetString("remote"); err != nil {
		fail("remote", err)
	} else if remote != "" {
		ret.Remote = remote
	}
	if dir, err := cfg.GetString("clone_dir"); err != nil {
		fail("clone_dir", err)
	} else if dir != "" {
		ret.CloneDir = dir
	}
	if i, ok := choice("host_link", "copy", "open"); ok {
		ret.HostLink = HostLink(i)
	}
	for key, dst := range map[string]*term.Attributes{
		"text_attr":             &ret.Styles.Text,
		"header_attr":           &ret.Styles.Header,
		"gap_attr":              &ret.Styles.Gap,
		"notice_attr":           &ret.Styles.Notice,
		"number_attr":           &ret.Styles.Number,
		"add_attr":              &ret.Styles.AddLine,
		"del_attr":              &ret.Styles.DelLine,
		"add_emphasis_attr":     &ret.Styles.AddEmphasis,
		"del_emphasis_attr":     &ret.Styles.DelEmphasis,
		"add_marker_attr":       &ret.Styles.AddMarker,
		"del_marker_attr":       &ret.Styles.DelMarker,
		"added_attr":            &ret.Styles.Added,
		"deleted_attr":          &ret.Styles.Deleted,
		"modified_attr":         &ret.Styles.Modified,
		"renamed_attr":          &ret.Styles.Renamed,
		"muted_attr":            &ret.Styles.Muted,
		"comment_attr":          &ret.Styles.Comment,
		"comment_border_attr":   &ret.Styles.CommentBorder,
		"comment_header_attr":   &ret.Styles.CommentHeader,
		"comment_outdated_attr": &ret.Styles.CommentOutdated,
		"comment_badge_attr":    &ret.Styles.CommentBadge,
	} {
		attrs, err := config.GetAttributes(cfg, key)
		if err != nil {
			fail(key, err)
			continue
		}
		*dst = attrs
	}
	parseKeyBindings(cfg, metaKey(root, mode), &ret, errs)
	return ret, errs
}

// parseKeyBindings replaces the key bindings of ret with those of
// key_bindings in cfg, when it is set, dropping the invalid ones.
func parseKeyBindings(cfg config.Config, meta keymeta.Meta, ret *Config, errs map[string]error) {
	m, err := cfg.GetMap("key_bindings")
	if err != nil {
		if err != config.ErrNotFound {
			errs["diffview.key_bindings"] = err
		}
		return
	}
	ret.KeyBindings = make([]KeyBinding, 0, len(m))
	for _, spec := range slices.Sorted(maps.Keys(m)) {
		v := m[spec]
		errKey := "diffview.key_bindings." + spec
		sub, ok := v.(string)
		if !ok {
			errs[errKey] = fmt.Errorf("expected a subcommand, got %T", v)
			continue
		}
		if sub == "" {
			continue
		}
		if err := CheckBinding(sub); err != nil {
			errs[errKey] = err
			continue
		}
		keys, err := Keys(spec)
		if err != nil {
			errs[errKey] = err
			continue
		}
		for i := range keys {
			keys[i] = meta.Apply(keys[i])
		}
		ret.KeyBindings = append(ret.KeyBindings, KeyBinding{Keys: keys, Subcommand: sub})
	}
}

// section returns the table at path under root.
func section(root config.Config, path ...string) (config.Config, bool) {
	cfg := root
	for _, key := range path {
		next, err := cfg.GetConfig(key)
		if err != nil {
			return nil, false
		}
		cfg = next
	}
	return cfg, true
}

// parseIcons reads the icons of files from browser.icons, as the
// workspace draws them.
func parseIcons(root config.Config) diffview.Icons {
	def := text.DefaultConfig().Icons
	ret := diffview.Icons{
		Extensions: maps.Clone(def.Extensions), Directory: def.Directory,
		OpenDirectory: def.OpenDirectory, Default: def.Default,
	}
	b, ok := section(root, "browser")
	if !ok {
		return ret
	}
	m, err := b.GetMap("icons")
	if err != nil {
		return ret
	}
	if ret.Extensions == nil {
		ret.Extensions = map[string]rune{}
	}
	for k, v := range m {
		s, ok := v.(string)
		if !ok || s == "" {
			continue
		}
		icon := []rune(s)[0]
		switch k {
		case "default":
			ret.Default = icon
		case "directory":
			ret.Directory = icon
		case "open_directory":
			ret.OpenDirectory = icon
		case "terminal", "console":
		default:
			ret.Extensions[k] = icon
		}
	}
	return ret
}

// parseHatch reads the stripes editors draw past the end of a file from
// editor.eof_hatch.
func parseHatch(root config.Config) tcomponent.HatchStyle {
	ret := tcomponent.HatchStyle{Color: tcomponent.DefaultHatchColor, Period: tcomponent.DefaultHatchPeriod}
	cfg, ok := section(root, "editor", "eof_hatch")
	if !ok {
		return ret
	}
	if col, err := cfg.GetColor("color"); err == nil {
		ret.Color = col
	}
	if period, err := cfg.GetFloat("period"); err == nil && period > 0 {
		ret.Period = period
	}
	return ret
}

// metaKey reads gui.meta_key, what <meta> stands for in key bindings
// under the editor of mode. A value the workspace refuses reads as
// Super, as it does there.
func metaKey(root config.Config, mode string) keymeta.Meta {
	gui, ok := section(root, "gui")
	if !ok {
		return keymeta.Super
	}
	spec, err := gui.GetString("meta_key")
	if err != nil {
		return keymeta.Super
	}
	m, err := keymeta.Parse(spec)
	if err != nil || !slices.Contains(keymeta.Options(runtime.GOOS, mode), m) {
		return keymeta.Super
	}
	return m
}
