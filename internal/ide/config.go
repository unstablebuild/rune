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
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"maps"
	"math"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	multierr "github.com/ernestrc/go-multierror"
	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/term/graphemecluster"
	yaml "gopkg.in/yaml.v3"
	"unstable.build/rune/internal/browser"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/ansiart"
	"unstable.build/rune/internal/component/asciiart"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/kageshader"
	"unstable.build/rune/internal/component/imagecomp"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/notifications"
	"unstable.build/rune/internal/component/shader/glslshader"
	"unstable.build/rune/internal/component/shader/shaderloop"
	tconfig "unstable.build/rune/internal/config"
	"unstable.build/rune/internal/handler"
	"unstable.build/rune/internal/handler/command"
	"unstable.build/rune/internal/handler/searchbox"
	"unstable.build/rune/internal/ide/hostenv"
	"unstable.build/rune/internal/ide/ideacp"
	"unstable.build/rune/internal/ide/idedebug"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/idelsp"
	"unstable.build/rune/internal/ide/idestatus"
	"unstable.build/rune/internal/ide/keymeta"
	"unstable.build/rune/internal/ide/plugin"
	"unstable.build/rune/internal/ide/starlarkconfig"
	"unstable.build/rune/internal/ide/syntax"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/llm"
	"unstable.build/rune/internal/llm/llmsearch"
	"unstable.build/rune/internal/sounds"
	"unstable.build/rune/internal/term/programstatus"
	"unstable.build/rune/internal/term/vte"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/cmdenv"
	"unstable.build/rune/internal/text/registerhistory"
	"unstable.build/rune/internal/text/registerset"
	"unstable.build/rune/internal/text/standard"
	"unstable.build/rune/internal/workspace"
)

const (
	inputEsc               = "esc"
	inputAlt               = "alt"
	inputMouse             = "mouse"
	inputCurrent           = "current"
	editorModeVim          = "vim"
	editorModeStandard     = "standard"
	editorModeEmacs        = "emacs"
	editorModeHelix        = "helix"
	editorModeModal        = "modal"    // deprecated alias for editorModeVim
	editorModeModeless     = "modeless" // deprecated alias for editorModeStandard
	editorModeExo          = "exo"
	editorFallbackVim      = "vim"
	editorFallbackStandard = "standard"
	editorFallbackEmacs    = "emacs"
	editorFallbackHelix    = "helix"
	editorFallbackModal    = "modal"    // deprecated alias for editorFallbackVim
	editorFallbackModeless = "modeless" // deprecated alias for editorFallbackStandard
	editorSectionVim       = "vim"
	editorSectionModal     = "modal" // deprecated alias for editorSectionVim
	keyCommandAliases      = "aliases"
	keyCommandKey          = "key"
	keyCommandHistoryKey   = "history_key"

	keyCommandKeyBindingHintColor = "key_binding_hint_color"

	keyCommandKeyBindingHintFocusColor = "key_binding_hint_focus_color"

	keyGUI             = "gui"
	keyQuickMenu       = "quick_menu"
	keyQuickMenuSounds = "quick_menu_sounds"
	keyQuickMenuHover  = "hover"
	keyQuickMenuClick  = "click"
	keyTabSounds       = "tab_sounds"

	keySounds       = "sounds"
	keyTerminal     = "terminal"
	keyTerminalBell = "bell"

	keyACP = "acp"

	keyProgramStatus       = "program_status"
	keyProgramStatusSounds = "sounds"

	// authorizer.mode decides the commands that no saved decision settles:
	// the user does, a model allows them or the user does, or they run.
	authorizerModePrompt = "prompt"
	authorizerModeModel  = "model"
	authorizerModeOff    = "off"

	// maxQuickMenuButtons caps the reserved column so a runaway config
	// cannot produce more buttons than the window can display.
	maxQuickMenuButtons = 24
)

// QuickMenuButton binds a sprite to a command. Title defaults to the command line.
type QuickMenuButton struct {
	Title   string
	Command []string
	Sprite  QuickMenuSprite
}

// QuickMenuSprite is the image URIs a quick menu button shows while
// idle, under the pointer and pressed. Hover defaults to Idle, and Pressed to Hover.
type QuickMenuSprite struct {
	Idle, Hover, Pressed string
}

// ID is the command line used for duplicate detection and key-binding lookup.
func (b QuickMenuButton) ID() string { return strings.Join(b.Command, " ") }

// QuickMenuButtons decodes cfg's `gui.quick_menu` list into the buttons
// of the quick menu, top to bottom. Malformed entries are
// dropped; validateQuickMenu reports them at load time.
func QuickMenuButtons(cfg config.Config) []QuickMenuButton {
	guiCfg, err := cfg.GetConfig(keyGUI)
	if err != nil {
		return nil
	}
	return parseQuickMenuButtons(guiCfg, map[string]error{})
}

// QuickMenuSounds reads `gui.quick_menu_sounds`: the names of the sounds
// the Rune-drawn quick menu plays when the pointer moves onto a button
// and when a button is clicked. "" plays none, and so does what is left
// unset or validateSounds reports.
func QuickMenuSounds(cfg config.Config) (hover, click string) {
	guiCfg, err := cfg.GetConfig(keyGUI)
	if err != nil {
		return "", ""
	}
	soundsCfg, err := guiCfg.GetConfig(keyQuickMenuSounds)
	if err != nil {
		return "", ""
	}
	hover, _ = soundsCfg.GetString(keyQuickMenuHover)
	click, _ = soundsCfg.GetString(keyQuickMenuClick)
	return hover, click
}

func parseQuickMenuButtons(
	cfg config.Config, errs map[string]error,
) []QuickMenuButton {
	entries, err := cfg.GetSlice(keyQuickMenu)
	if err != nil {
		if err != config.ErrNotFound {
			errs[keyGUI+"."+keyQuickMenu] = err
		}
		return nil
	}
	if len(entries) > maxQuickMenuButtons {
		errs[keyGUI+"."+keyQuickMenu] = fmt.Errorf(
			"at most %d buttons are supported but found %d",
			maxQuickMenuButtons, len(entries))
		entries = entries[:maxQuickMenuButtons]
	}
	ret := make([]QuickMenuButton, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for i, entry := range entries {
		path := fmt.Sprintf("%s.%s[%d]", keyGUI, keyQuickMenu, i)
		button, err := parseQuickMenuButton(entry, path, errs)
		if err != nil {
			errs[path] = err
			continue
		}
		if button == nil {
			continue
		}
		if seen[button.ID()] {
			errs[path] = fmt.Errorf("duplicate command %q", button.ID())
			continue
		}
		seen[button.ID()] = true
		ret = append(ret, *button)
	}
	return ret
}

// parseQuickMenuButton returns a nil button when a field-level error was
// already recorded under path, so the caller drops the entry without
// masking the more specific message.
func parseQuickMenuButton(
	entry any, path string, errs map[string]error,
) (*QuickMenuButton, error) {
	m, ok := entry.(map[string]any)
	if !ok {
		return nil, errors.New("expected a dict with 'command' and 'sprite' keys and an optional 'title'")
	}
	for key := range m {
		switch key {
		case "symbol", "title", "command", "sprite":
		default:
			return nil, fmt.Errorf("unknown key %q", key)
		}
	}

	raw, ok := m["sprite"]
	if !ok {
		errs[path+".sprite"] = errors.New("set sprite.idle to an image URI; symbol alone is not supported")
		return nil, nil
	}
	sprite, ok := parseQuickMenuSprite(raw, path+".sprite", errs)
	if !ok {
		return nil, nil
	}

	cmdAndArgs, err := parseQuickMenuCommand(m["command"])
	if err != nil {
		errs[path+".command"] = err
		return nil, nil
	}

	title := strings.Join(cmdAndArgs, " ")
	if raw, ok := m["title"]; ok {
		title, ok = raw.(string)
		if !ok {
			errs[path+".title"] = errors.New("must be a string")
			return nil, nil
		}
	}

	return &QuickMenuButton{
		Title: title, Command: cmdAndArgs, Sprite: sprite,
	}, nil
}

// parseQuickMenuSprite reads the sprite raw: an image URI, which is that
// of the idle state unless it names a shader, which draws every state,
// or a table with the URIs of the idle, hover and pressed states, and a
// shader that draws those it leaves out, and uniforms, as a graphics
// table has (see tconfig.GetGraphics). Every shader of a state is told
// that state. It records every error under path and reports whether
// there were none.
func parseQuickMenuSprite(
	raw any, path string, errs map[string]error,
) (QuickMenuSprite, bool) {
	if uri, isString := raw.(string); isString {
		key := "idle"
		if imageuri.IsShaderURI(imageuri.Resource(uri)) {
			key = tconfig.ShaderKey
		}
		raw = map[string]any{key: uri}
	}
	m, ok := raw.(map[string]any)
	if !ok {
		errs[path] = errors.New("expected an image URI, or a dict with 'idle', 'hover', " +
			"'pressed' and 'shader' image URIs and 'uniforms'")
		return QuickMenuSprite{}, false
	}
	var sprite QuickMenuSprite
	var shader string
	ok = true
	for _, key := range slices.Sorted(maps.Keys(m)) {
		var slot *string
		switch key {
		case "idle":
			slot = &sprite.Idle
		case "hover":
			slot = &sprite.Hover
		case "pressed":
			slot = &sprite.Pressed
		case tconfig.ShaderKey:
			slot = &shader
		case "uniforms":
			continue
		default:
			errs[path] = fmt.Errorf("unknown key %q", key)
			ok = false
			continue
		}
		uri, isString := m[key].(string)
		if !isString {
			errs[path+"."+key] = errors.New("must be an image URI")
			ok = false
			continue
		}
		if err := imageuri.ValidateURI(uri); err != nil {
			errs[path+"."+key] = err
			ok = false
			continue
		}
		if slot == &shader && !imageuri.IsShaderURI(imageuri.Resource(uri)) {
			errs[path+"."+key] = errors.New("expected the URI of a .kage shader")
			ok = false
			continue
		}
		*slot = uri
	}
	uniforms, err := tconfig.GetUniforms(config.MapConfig(m), "")
	if err != nil {
		errs[path] = errors.Join(errs[path], err)
		ok = false
	}
	if !ok {
		return QuickMenuSprite{}, false
	}
	for _, s := range []struct {
		key   string
		uri   *string
		state imageuri.State
	}{
		{"idle", &sprite.Idle, 0},
		{"hover", &sprite.Hover, imageuri.StateHovered},
		{"pressed", &sprite.Pressed, imageuri.StateHovered | imageuri.StatePressed},
	} {
		if _, set := m[s.key]; !set {
			*s.uri = shader
		}
		if *s.uri != "" {
			*s.uri = s.state.Apply(imageuri.WithUniforms(*s.uri, uniforms))
		}
	}
	if sprite.Idle == "" {
		errs[path+".idle"] = errors.New("required, unless a shader draws it")
		return QuickMenuSprite{}, false
	}
	if sprite.Hover == "" {
		sprite.Hover = sprite.Idle
	}
	if sprite.Pressed == "" {
		sprite.Pressed = sprite.Hover
	}
	return sprite, true
}

func parseQuickMenuCommand(raw any) ([]string, error) {
	var parts []string
	switch v := raw.(type) {
	case string:
		parts = strings.Fields(v)
	case []any:
		for _, ifc := range v {
			word, ok := ifc.(string)
			if !ok {
				return nil, errors.New("expected space-separated multi-word " +
					"string or []string but found unknown type")
			}
			parts = append(parts, strings.Fields(word)...)
		}
	default:
		return nil, errors.New("required, must be a space-separated " +
			"multi-word string or []string")
	}
	if len(parts) == 0 {
		return nil, errors.New("must name a command")
	}
	for _, part := range parts {
		if strings.ContainsFunc(part, unicode.IsControl) {
			return nil, errors.New("must not contain control characters")
		}
	}
	return parts, nil
}

var (
	defaultWindowManagerConfig = handler.DefaultWindowManagerConfig()
)

type extensionConfig struct {
	id     string
	parent *ideConfig
	cfg    config.Config
}

type ideConfig struct {
	// logo is shown when no workspace.wallpaper_* setting names a
	// wallpaper. Nil when the IDE was given none.
	logo *Logo

	configPath string
	// includedFiles holds the absolute path of every file the config is
	// read from, configPath first, then the files it includes in the
	// order they were read, whether or not they exist, so a watcher can
	// see them appear. Empty until the config file was read.
	includedFiles    []string
	cfg              map[string]any
	errors           map[string]error
	sounds           sounds.Player
	scheduleNextTick func(func()) bool
	cellPixelSize    func() (int, int)
	clip             clipboard.Register
	// systemOpenURL opens a URL in the system browser for the "system"
	// meta_open_url. Nil when the IDE was given none.
	systemOpenURL func(*url.URL) error
	// notifyError shows an error to the user. It is safe to call from any
	// goroutine. Nil when the IDE was given none.
	notifyError func(error)
	// storage is the IDE-wide storage service. It's owned by the IDE
	// and shared across workspaces. May be nil during validation paths
	// or in tests that don't store anything.
	storage storageapi.Service
	// images holds the images of the HUD, shared across workspaces. Nil
	// draws none, as in validation paths and tests that draw none.
	images *imageuri.Cache
	// wallpaperScripts runs the scripts of workspace.wallpaper_script and
	// keeps what they print, shared across workspaces and config reads.
	// Nil draws none, as in validation paths and tests that draw none.
	wallpaperScripts *ansiart.Scripts
	// goos overrides runtime.GOOS for the gui.meta_key options; see hostOS.
	goos string
}

func overrideConfig(ideConfig, cfg map[string]any) {
	for key, new := range cfg {
		prev, ok := ideConfig[key]
		if !ok {
			ideConfig[key] = new
			continue
		}
		prevMap, ok := prev.(map[string]any)
		if !ok {
			ideConfig[key] = new
			continue
		}
		newMap, ok := new.(map[string]any)
		if !ok {
			ideConfig[key] = new
			continue
		}
		overrideConfig(prevMap, newMap)
	}
}

func initConfig(
	c *ideConfig, cfg map[string]any, logo *Logo,
	player sounds.Player, scheduleNextTick func(func()) bool,
	configPath string,
) {
	c.cfg = cfg
	c.configPath = configPath
	c.sounds = player
	c.scheduleNextTick = scheduleNextTick
	c.logo = logo
	c.errors = make(map[string]error)
}

func initDefaultConfig(
	c *ideConfig, logo *Logo,
	player sounds.Player, scheduleNextTick func(func()) bool,
	configPath string,
) {
	cfg := make(map[string]any)
	initConfig(c, cfg, logo, player,
		scheduleNextTick, configPath)
}

func (c ideConfig) command() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	return c.getConfig(config.MapConfig(c.cfg), "command")
}

// debugger returns the `debugger` configuration block, if any.
func (c ideConfig) debugger() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	cfg, ok := c.getConfig(config.MapConfig(c.cfg), "debugger")
	return cfg, ok
}

// llmConfig returns the typed llm.Config the rune-side LLM router
// consumes. It starts from llm.DefaultConfig() and overlays any values
// found under the `models.*` block. Missing keys keep their default
// value, matching every other helper in this file. Before returning,
// it validates the result so the router never sees an invalid config
// at runtime.
func (c ideConfig) llmConfig() llm.Config {
	out := llm.DefaultConfig()
	if c.cfg == nil {
		c.recordLLMValidationError(llm.ValidateConfig(out))
		return out
	}
	models, ok := c.getConfig(config.MapConfig(c.cfg), "models")
	if !ok {
		c.recordLLMValidationError(llm.ValidateConfig(out))
		return out
	}
	overrideString(models, "reasoning_summary", &out.ReasoningSummary)
	overrideBool(models, "debug_http", &out.DebugHTTP)

	if openai, ok := c.getConfig(models, "openai"); ok {
		overrideString(openai, "api_key", &out.OpenAI.APIKey)
		overrideString(openai, "base_url", &out.OpenAI.BaseURL)
		c.reportRemovedReasoningEffort("openai", openai)
	}
	if anthropic, ok := c.getConfig(models, "anthropic"); ok {
		overrideString(anthropic, "api_key", &out.Anthropic.APIKey)
		overrideString(anthropic, "base_url", &out.Anthropic.BaseURL)
		c.reportRemovedReasoningEffort("anthropic", anthropic)
		overrideString(anthropic, "cache_control", &out.Anthropic.CacheControl)
	}
	if gemini, ok := c.getConfig(models, "gemini"); ok {
		overrideString(gemini, "api_key", &out.Gemini.APIKey)
		overrideString(gemini, "base_url", &out.Gemini.BaseURL)
		c.reportRemovedReasoningEffort("gemini", gemini)
	}
	if bedrock, ok := c.getConfig(models, "bedrock"); ok {
		overrideString(bedrock, "profile", &out.Bedrock.Profile)
		overrideString(bedrock, "base_url", &out.Bedrock.BaseURL)
		c.reportRemovedReasoningEffort("bedrock", bedrock)
		overrideString(bedrock, "cache_control", &out.Bedrock.CacheControl)
	}
	if codex, ok := c.getConfig(models, "codex"); ok {
		overrideString(codex, "base_url", &out.Codex.BaseURL)
	}
	if claude, ok := c.getConfig(models, "claude"); ok {
		overrideString(claude, "base_url", &out.Claude.BaseURL)
	}
	if custom, ok := c.getConfig(models, "custom"); ok {
		overrideString(custom, "url", &out.Custom.URL)
		overrideString(custom, "api_key", &out.Custom.APIKey)
		if m, err := custom.GetMap("available_models"); err == nil && len(m) > 0 {
			out.Custom.AvailableModels = make(map[string]int, len(m))
			for name, v := range m {
				switch n := v.(type) {
				case int:
					out.Custom.AvailableModels[name] = n
				case int64:
					out.Custom.AvailableModels[name] = int(n)
				case float64:
					out.Custom.AvailableModels[name] = int(n)
				}
			}
		}
	}
	if local, ok := c.getConfig(models, "local"); ok {
		overrideString(local, "models_cache_dir", &out.Local.ModelsCacheDir)
		overrideUint32Into(local, "batch_size", &out.Local.Service.BatchSize)
		overrideIntInto(local, "n_gpu_layers", &out.Local.Service.NGPULayers)
		overrideIntInto(local, "threads", &out.Local.Service.Threads)
		overrideBool(local, "flash_attention", &out.Local.Service.FlashAttention)
		overrideIntInto(local, "max_output_tokens", &out.Local.Service.MaxOutputTokens)
		overrideString(local, "chat_template", &out.Local.Service.ChatTemplate)
		overrideIntInto(local, "n_cache_reuse", &out.Local.Service.NCacheReuse)
		overrideString(local, "host", &out.Local.Service.Host)
		overrideString(local, "server_bin_path", &out.Local.Service.ServerBinPath)
		overrideIntInto(local, "max_servers", &out.Local.Service.MaxServers)
		if d, err := config.GetDuration(local, "idle_timeout",
			out.Local.Service.IdleTimeout); err == nil {
			out.Local.Service.IdleTimeout = d
		}
		if d, err := config.GetDuration(local, "startup_timeout",
			out.Local.Service.StartupTimeout); err == nil {
			out.Local.Service.StartupTimeout = d
		}
		if args, err := getStringSlice(local, "extra_args"); err == nil {
			out.Local.Service.ExtraArgs = args
		}

		if sampling, ok := c.getConfig(local, "sampling"); ok {
			s := &out.Local.Service.Sampling
			overrideUint32Into(sampling, "seed", &s.Seed)
			overrideFloat32Into(sampling, "temperature", &s.Temperature)
			overrideIntInto(sampling, "top_k", &s.TopK)
			overrideFloat32Into(sampling, "top_p", &s.TopP)
			overrideFloat32Into(sampling, "min_p", &s.MinP)
			overrideFloat32Into(sampling, "repeat_penalty", &s.RepeatPenalty)
			overrideIntInto(sampling, "repeat_last_n", &s.RepeatLastN)
			overrideFloat32Into(sampling, "freq_penalty", &s.FreqPenalty)
			overrideFloat32Into(sampling, "presence_penalty", &s.PresencePenalty)
			if setFloat32WithFlag(sampling, "typical_p", &s.TypicalP) {
				s.HasTypicalP = true
			}
			if setFloat32WithFlag(sampling, "top_n_sigma", &s.TopNSigma) {
				s.HasTopNSigma = true
			}
			overrideInt32Into(sampling, "mirostat", &s.Mirostat)
			if setFloat32WithFlag(sampling, "mirostat_tau", &s.MirostatTau) {
				s.HasMirostatTau = true
			}
			if setFloat32WithFlag(sampling, "mirostat_eta", &s.MirostatEta) {
				s.HasMirostatEta = true
			}
			overrideFloat32Into(sampling, "dynatemp_range", &s.DynaTempRange)
			overrideFloat32Into(sampling, "dynatemp_exponent", &s.DynaTempExponent)
			overrideFloat32Into(sampling, "xtc_probability", &s.XtcProbability)
			overrideFloat32Into(sampling, "xtc_threshold", &s.XtcThreshold)
			overrideFloat32Into(sampling, "dry_multiplier", &s.DryMultiplier)
			if setFloat32WithFlag(sampling, "dry_base", &s.DryBase) {
				s.HasDryBase = true
			}
			if setInt32WithFlag(sampling, "dry_allowed_length", &s.DryAllowedLength) {
				s.HasDryAllowedLength = true
			}
			if setInt32WithFlag(sampling, "dry_penalty_last_n", &s.DryPenaltyLastN) {
				s.HasDryPenaltyLastN = true
			}
		}
	}
	c.recordLLMValidationError(llm.ValidateConfig(out))
	return out
}

// searchConfig returns workspace code search, from llmsearch.DefaultConfig()
// overlaid with the `search` block. An empty model or a stretch under one
// character is reported and keeps its default: indexes would otherwise
// never find a model to encode with, or fail to open.
func (c ideConfig) searchConfig() llmsearch.Config {
	out := llmsearch.DefaultConfig()
	if c.cfg == nil {
		return out
	}
	search, ok := c.getConfig(config.MapConfig(c.cfg), "search")
	if !ok {
		return out
	}
	overrideBool(search, "semantic_enabled", &out.Enabled)
	if model, err := search.GetString("model"); err == nil {
		if model == "" && out.Enabled {
			c.errors["search.model"] = errors.New("must be set when search.semantic_enabled is True")
		} else {
			out.Model = model
		}
	}
	if n, err := search.GetInt("code_stretch"); err == nil {
		if n <= 0 {
			c.errors["search.code_stretch"] = fmt.Errorf("expected value > 0, got %d", n)
		} else {
			out.Options.CodeStretch = n
		}
	}
	if folders, err := getStringSlice(search, "excluded_folders"); err == nil {
		out.Options.ExcludedFolders = folders
	}
	if exts, err := getStringSlice(search, "excluded_extensions"); err == nil {
		out.Options.ExcludedExtensions = exts
	}
	if d, err := config.GetDuration(search, "idle_timeout", out.Options.IdleTimeout); err == nil {
		out.Options.IdleTimeout = d
	}
	return out
}

// recordLLMValidationError stores err under the `models` key in c.errors
// so the standard config-error reporter surfaces it like every other
// typed validation failure.
func (c ideConfig) recordLLMValidationError(err error) {
	if err == nil {
		return
	}
	c.errors["models"] = err
}

// reportRemovedReasoningEffort reports a models.<provider>.reasoning_effort
// in cfg, the provider's block, which the effort of model aliases replaced.
// It is otherwise ignored.
func (c ideConfig) reportRemovedReasoningEffort(provider string, cfg config.Config) {
	cfg.Iterate(func(key string, _ any) {
		if key == "reasoning_effort" {
			c.errors["models."+provider+".reasoning_effort"] = errors.New(
				"removed; set the effort per alias with `models alias set <name> <provider/model> <effort>`")
		}
	})
}

// overrideString sets *dst to the string value at key in cfg when the
// key resolves successfully. Missing/typed-mismatched keys leave dst
// unchanged, preserving any default the caller seeded.
func overrideString(cfg config.Config, key string, dst *string) {
	if v, err := cfg.GetString(key); err == nil {
		*dst = v
	}
}

func overrideBool(cfg config.Config, key string, dst *bool) {
	if v, err := cfg.GetBool(key); err == nil {
		*dst = v
	}
}

func overrideIntInto(cfg config.Config, key string, dst *int) {
	if v, err := cfg.GetInt(key); err == nil {
		*dst = v
	}
}

func overrideUint32Into(cfg config.Config, key string, dst *uint32) {
	if v, err := cfg.GetInt(key); err == nil && v >= 0 {
		*dst = uint32(v) // #nosec G115 -- guarded above
	}
}

func overrideInt32Into(cfg config.Config, key string, dst *int32) {
	if v, err := cfg.GetInt(key); err == nil {
		*dst = int32(v) // #nosec G115 -- starlark ints fit; out-of-range is config error
	}
}

func overrideFloat32Into(cfg config.Config, key string, dst *float32) {
	if v, err := cfg.GetFloat(key); err == nil {
		*dst = float32(v)
		return
	}
	// Starlark integers come through as int when the literal has no
	// decimal point; accept those for numeric knobs.
	if v, err := cfg.GetInt(key); err == nil {
		*dst = float32(v)
	}
}

// setFloat32WithFlag is overrideFloat32Into with an "explicitly set" flag.
// Returns true when the key was found and the destination was updated.
func setFloat32WithFlag(cfg config.Config, key string, dst *float32) bool {
	if v, err := cfg.GetFloat(key); err == nil {
		*dst = float32(v)
		return true
	}
	if v, err := cfg.GetInt(key); err == nil {
		*dst = float32(v)
		return true
	}
	return false
}

// setInt32WithFlag is overrideInt32Into with an "explicitly set" flag.
func setInt32WithFlag(cfg config.Config, key string, dst *int32) bool {
	if v, err := cfg.GetInt(key); err == nil {
		*dst = int32(v) // #nosec G115 -- range-checked in validation
		return true
	}
	return false
}

// debuggerConfigs extracts the `debugger.<langID>` adapter
// registry from the merged rune.star configuration. Each entry
// must provide a string `command` (argv template with an
// optional {addr} placeholder) and may provide a string
// `adapter_id` (defaults to the language ID).
//
// Invalid entries are recorded in c.errors and skipped.
func (c ideConfig) debuggerConfigs() map[string]idedebug.AdapterConfig {
	dbg, ok := c.debugger()
	if !ok {
		return nil
	}
	ret := make(map[string]idedebug.AdapterConfig)
	dbg.Iterate(func(langID string, _ any) {
		entry, err := dbg.GetConfig(langID)
		if err != nil {
			c.errors["debugger."+langID] = err
			return
		}
		cmdStr, err := entry.GetString("command")
		if err != nil {
			c.errors["debugger."+langID+".command"] = err
			return
		}
		argv := strings.Fields(cmdStr)
		if len(argv) == 0 {
			c.errors["debugger."+langID+".command"] = errors.New(
				"command is empty")
			return
		}
		if err := validateConnectCommand(argv); err != nil {
			c.errors["debugger."+langID+".command"] = err
			return
		}
		adapterID := langID
		if s, err := entry.GetString("adapter_id"); err == nil && s != "" {
			adapterID = s
		} else if err != nil && err != config.ErrNotFound {
			c.errors["debugger."+langID+".adapter_id"] = err
			return
		}
		launchArgs := c.debuggerArgsTemplate(entry, langID, "launch")
		attachArgs := c.debuggerArgsTemplate(entry, langID, "attach")
		ret[langID] = idedebug.AdapterConfig{
			Command:    argv,
			AdapterID:  adapterID,
			LaunchArgs: launchArgs,
			AttachArgs: attachArgs,
		}
	})
	return ret
}

// validateConnectCommand checks a `connect://host:port` adapter
// command so a malformed endpoint is reported at config load rather
// than as a dial failure when a debug session is created. Commands
// that spawn an adapter process are left alone.
func validateConnectCommand(argv []string) error {
	addr, ok := strings.CutPrefix(argv[0], "connect://")
	if !ok {
		return nil
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return fmt.Errorf("adapter connect address %q: %w", addr, err)
	}
	if len(argv) > 1 {
		return errors.New("connect:// command takes no arguments")
	}
	return nil
}

// debuggerArgsTemplate reads an optional string->string argument
// template under debugger.<langID>.<key> (e.g. "launch" or
// "attach"). A missing key yields nil so the adapter falls back to
// built-in defaults; malformed entries are recorded in c.errors.
func (c ideConfig) debuggerArgsTemplate(
	entry config.Config, langID, key string,
) map[string]string {
	m, err := entry.GetMap(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["debugger."+langID+"."+key] = err
		}
		return nil
	}
	if len(m) == 0 {
		return nil
	}
	ret := make(map[string]string, len(m))
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			c.errors["debugger."+langID+"."+key+"."+k] = errors.New(
				"value must be a string")
			continue
		}
		ret[k] = s
	}
	return ret
}

// acpConfigs reads the Agent Client Protocol agents under
// acp.agents.<name>: a required command, and optional args (a list of
// strings) and env (a map of strings). Invalid entries are recorded in
// c.errors and skipped.
func (c ideConfig) acpConfigs() ideacp.Config {
	ret := ideacp.Config{Agents: make(map[string]ideacp.AgentConfig)}
	if c.cfg == nil {
		return ret
	}
	acpCfg, ok := c.getConfig(config.MapConfig(c.cfg), keyACP)
	if !ok {
		return ret
	}
	agents, err := acpCfg.GetConfig("agents")
	if err != nil {
		if !errors.Is(err, config.ErrNotFound) {
			c.errors[keyACP+".agents"] = err
		}
		return ret
	}
	agents.Iterate(func(name string, _ any) {
		key := keyACP + ".agents." + name
		entry, err := agents.GetConfig(name)
		if err != nil {
			c.errors[key] = err
			return
		}
		command, err := entry.GetString("command")
		if errors.Is(err, config.ErrNotFound) {
			err = errors.New("command is required")
		}
		if err == nil && strings.TrimSpace(command) == "" {
			err = errors.New("command is empty")
		}
		if err != nil {
			c.errors[key+".command"] = err
			return
		}
		agent := ideacp.AgentConfig{Command: command}
		if raw, err := entry.GetSlice("args"); err == nil {
			for i, v := range raw {
				s, ok := v.(string)
				if !ok {
					c.errors[fmt.Sprintf("%s.args.%d", key, i)] = errors.New("value must be a string")
					return
				}
				agent.Args = append(agent.Args, s)
			}
		} else if !errors.Is(err, config.ErrNotFound) {
			c.errors[key+".args"] = err
			return
		}
		if raw, err := entry.GetMap("env"); err == nil {
			agent.Env = make(map[string]string, len(raw))
			for k, v := range raw {
				s, ok := v.(string)
				if !ok {
					c.errors[key+".env."+k] = errors.New("value must be a string")
					return
				}
				agent.Env[k] = s
			}
		} else if !errors.Is(err, config.ErrNotFound) {
			c.errors[key+".env"] = err
			return
		}
		ret.Agents[name] = agent
	})
	return ret
}

func (c ideConfig) commandKeyMappings() map[handler.Sequence][][]string {
	cfg, ok := c.command()
	if !ok {
		return make(map[handler.Sequence][][]string)
	}
	return parseCommandKeyMappings(cfg, c.metaKey(), c.errors)
}

// parseCommandKeyMappings parses command.key_bindings, giving <meta> the
// meaning of meta. When two spellings land on one chord only because of
// meta, an error names both and the spelling written without <meta>
// wins, or the lexically first one when both carry it. A binding to ""
// only frees a chord, so any real binding beats it silently.
func parseCommandKeyMappings(
	cfg config.Config, meta keymeta.Meta, errs map[string]error,
) map[handler.Sequence][][]string {
	ret := make(map[handler.Sequence][][]string)
	m, err := cfg.GetMap("key_bindings")
	if err != nil {
		if err != config.ErrNotFound {
			errs["key_bindings"] = err
		}
		return ret
	}

	type owner struct {
		spec    string
		written handler.Sequence
	}
	owners := make(map[handler.Sequence]owner)
	keys := slices.Sorted(maps.Keys(m))
	for _, k := range keys {
		v := m[k]
		written, err := handler.ParseSequence(k)
		if err != nil {
			written.First, err = term.ParseKey(k)
			if err != nil {
				errs["key_bindings."+k] = err
				continue
			}
		}
		seq := meta.ApplySequence(written)
		var cmds [][]string
		cmdsAndArgsSliceIfc, ok := v.([]any)
		if ok {
			var cmdsAndArgs [][]string
			for _, ifc := range cmdsAndArgsSliceIfc {
				cmdAndArgs, ok := ifc.(string)
				if !ok {
					errs["key_bindings."+k] = errors.New(
						"expected space-separated multi-word " +
							"string or []string but found unknown type")
					cmdsAndArgs = nil
					break
				}
				cmdsAndArgs = append(cmdsAndArgs,
					strings.Split(strings.Trim(cmdAndArgs, " "), " "))
			}
			if len(cmdsAndArgs) == 0 {
				continue
			}
			cmds = cmdsAndArgs
		} else {
			cmd, ok := v.(string)
			if !ok {
				errs["key_bindings."+k] = errors.New(
					"expected space-separated multi-word string or " +
						"[]string but found unknown type")
				continue
			}
			cmds = [][]string{strings.Split(strings.Trim(cmd, " "), " ")}
		}
		prev, taken := owners[seq]
		if !taken || (prev.written == seq && written == seq) {
			owners[seq] = owner{spec: k, written: written}
			ret[seq] = cmds
			continue
		}
		switch prevUnbind, unbind := isUnbindCommand(ret[seq]), isUnbindCommand(cmds); {
		case unbind:
			continue
		case prevUnbind:
			owners[seq] = owner{spec: k, written: written}
			ret[seq] = cmds
			continue
		}
		winner, loser := prev.spec, k
		if prev.written != seq && written == seq {
			winner, loser = k, prev.spec
			owners[seq] = owner{spec: k, written: written}
			ret[seq] = cmds
		}
		errs["key_bindings."+loser] = fmt.Errorf(
			"%s and %s are both %s with %s %s; %s wins",
			prev.spec, k, sequenceSpec(seq), pathGUIMetaKey, meta, winner)
	}

	return ret
}

// isUnbindCommand reports whether cmds is the binding to "" that frees a
// chord an extension claimed.
func isUnbindCommand(cmds [][]string) bool {
	return len(cmds) == 1 && len(cmds[0]) == 1 && cmds[0][0] == ""
}

// CommandKeyBindings inverts cfg's `command.key_bindings` into a map
// from full command line ("quit", "echo hello") to the single chord
// bound to it, with <meta> read as `gui.meta_key` says. Two-key sequences
// are omitted: a native menu accelerator can only be a single chord.
// Printable chords win over named-key aliases, then lexical order makes
// the choice stable.
func CommandKeyBindings(cfg config.Config) map[string]term.KeyComb {
	return commandKeyBindingsOn(cfg, "")
}

// commandKeyBindingsOn is CommandKeyBindings as resolved on goos; "" is
// the host OS.
func commandKeyBindingsOn(cfg config.Config, goos string) map[string]term.KeyComb {
	cmdCfg, err := cfg.GetConfig("command")
	if err != nil {
		return nil
	}
	mappings := parseCommandKeyMappings(cmdCfg, configMetaKey(cfg, goos), map[string]error{})

	lookup := make(map[string]term.KeyComb)
	for _, seq := range sortedCommandKeySequences(mappings) {
		if seq.Last != (term.KeyComb{}) {
			continue
		}
		for _, cmdAndArgs := range mappings[seq] {
			line := strings.Join(cmdAndArgs, " ")
			if _, ok := lookup[line]; !ok {
				lookup[line] = seq.First
			}
		}
	}
	return lookup
}

func sortedCommandKeySequences(mappings map[handler.Sequence][][]string) []handler.Sequence {
	seqs := make([]handler.Sequence, 0, len(mappings))
	for seq := range mappings {
		seqs = append(seqs, seq)
	}
	slices.SortFunc(seqs, func(a, b handler.Sequence) int {
		// A focused terminal consumes prefix chords such as C-x as PTY
		// input, so a single chord is always the more useful thing to
		// advertise when a command carries both spellings.
		aSeq, bSeq := a.Last != (term.KeyComb{}), b.Last != (term.KeyComb{})
		if aSeq != bSeq {
			if bSeq {
				return -1
			}
			return 1
		}
		if a.First.Ch != 0 && b.First.Ch == 0 {
			return -1
		}
		if a.First.Ch == 0 && b.First.Ch != 0 {
			return 1
		}
		return strings.Compare(a.String(), b.String())
	})
	return seqs
}

// commandKeyBindingLookup returns a closure that resolves a command
// name (and optional args) to the user's configured key spec, or ""
// when no binding matches. It inverts commandKeyMappings once: each
// command line in a binding maps to that binding's key, keyed by the
// joined command+args. A multi-command sequence binding maps every
// command line to the same key. Printable chords are preferred over
// named-key aliases, then lexical order makes the choice stable.
func (c ideConfig) commandKeyBindingLookup() func(string, []string) string {
	lookup := make(map[string]string)
	mappings := c.commandKeyMappings()
	for _, seq := range sortedCommandKeySequences(mappings) {
		cmds := mappings[seq]
		key := seq.First.String()
		if seq.Last != (term.KeyComb{}) {
			key += seq.Last.String()
		}
		for _, cmdAndArgs := range cmds {
			line := strings.Join(cmdAndArgs, " ")
			if _, ok := lookup[line]; !ok {
				lookup[line] = key
			}
		}
	}
	return func(cmd string, args []string) string {
		line := strings.Join(append([]string{cmd}, args...), " ")
		if key, ok := lookup[line]; ok {
			return key
		}
		return ""
	}
}

func (c ideConfig) commandKey() (ret term.KeyComb) {
	switch c.editorMode() {
	case editorModeStandard, editorModeEmacs:
		ret = defaultModelessCommandKey
	default:
		ret = defaultModalCommandKey
	}
	ret = c.metaKey().Apply(ret)
	cfg, ok := c.command()
	if !ok {
		return
	}
	cfgKey, err := cfg.GetString(keyCommandKey)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("command.%s", keyCommandKey)] = err
		}
		return
	}
	key, err := c.parseRuneKey(cfgKey)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("command.%s", keyCommandKey)] = err
		}
		return
	}
	ret = key
	return
}

func (c ideConfig) commandMaxHistory() (ret int) {
	ret = text.DefaultConfig().CommandMaxHistory
	b, ok := c.command()
	if !ok {
		return
	}
	height, err := b.GetInt("max_history")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["command.max_history"] = err
		}
		return
	}
	ret = height
	return
}

func (c ideConfig) console() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	return c.getConfig(config.MapConfig(c.cfg), "console")
}

func (c ideConfig) consoleMaxHistory() (ret int) {
	ret = text.DefaultConfig().ShellMaxHistory
	b, ok := c.console()
	if !ok {
		return
	}
	max, err := b.GetInt("max_history")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["console.max_history"] = err
		}
		return
	}
	ret = max
	return
}

func (c ideConfig) consoleModalStartInsert() bool {
	cfg, ok := c.console()
	if !ok {
		return true
	}
	enabled, err := cfg.GetBool("modal_start_insert")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["console.modal_start_insert"] = err
		}
		return true
	}
	return enabled
}

// consoleConfig bundles the resolved companion-console settings that the
// ex editor needs at console-construction time. It is passed explicitly
// to newEx rather than threaded through the SDK text.Config, which models
// the editor component, not the console prompt.
type consoleConfig struct {
	// modal reports whether the resolved editor mode is modal (vi).
	modal bool
	// modalStartInsert opens the console input in insert mode when modal.
	modalStartInsert bool
	// prompt is the input-line prefix shown in the companion console.
	// Empty falls back to the console's built-in default.
	prompt string
}

func (c ideConfig) consoleCfg() consoleConfig {
	return consoleConfig{
		modal:            c.consoleEditorModal(),
		modalStartInsert: c.consoleModalStartInsert(),
		prompt:           c.consolePrompt(),
	}
}

func (c ideConfig) consolePrompt() (ret string) {
	cfg, ok := c.console()
	if !ok {
		return
	}
	prompt, err := cfg.GetString("prompt")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["console.prompt"] = err
		}
		return
	}
	ret = prompt
	return
}

// consoleEditorModal reports whether the companion console's input line is
// backed by a modal (vi) editor. It mirrors newPromptEditor's mode
// switch: exo cannot host the in-memory prompt surface, so it follows
// its configured fallback, leaving only resolved-modal as modal here.
func (c ideConfig) consoleEditorModal() bool {
	return modalEditorMode(c.pkgEditorMode())
}

func (c ideConfig) commandHistoryKey() (ret term.KeyComb) {
	ret = c.metaKey().Apply(text.DefaultConfig().CommandHistoryKey)
	cfg, ok := c.command()
	if !ok {
		return
	}
	cfgKey, err := cfg.GetString(keyCommandHistoryKey)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("command.%s", keyCommandHistoryKey)] = err
		}
		return
	}
	key, err := c.parseRuneKey(cfgKey)
	if err != nil {
		c.errors[fmt.Sprintf("command.%s", keyCommandHistoryKey)] = err
		return
	}
	ret = key
	return
}

func (c ideConfig) animationsLoadingWorkspace() bool {
	return c.animationsBool("loading_workspace")
}

func (c ideConfig) animationsOpenWorkspace() bool {
	return c.animationsBool("open_workspace")
}

// animationsIntro reports whether the intro of the wallpaper plays at
// startup.
func (c ideConfig) animationsIntro() bool {
	return c.animationsBool("intro")
}

func (c ideConfig) animationsCommandPrompt() bool {
	return c.animationsBool("command_prompt")
}

func (c ideConfig) animationsCommandPromptColor() (term.Color, bool) {
	d, ok := c.animationsDict("command_prompt")
	if !ok {
		return 0, false
	}
	if _, ok := d["color"]; !ok {
		return 0, false
	}
	col, err := config.MapConfig(d).GetColor("color")
	if err != nil {
		c.errors["animations.command_prompt.color"] = err
		return 0, false
	}
	return col, true
}

func (c ideConfig) animationsCommandPromptAngularWidth() (float64, bool) {
	d, ok := c.animationsDict("command_prompt")
	if !ok {
		return 0, false
	}
	v, ok := d["angular_width"]
	if !ok {
		return 0, false
	}
	var f float64
	switch t := v.(type) {
	case float64:
		f = t
	case int:
		f = float64(t)
	case int64:
		f = float64(t)
	default:
		c.errors["animations.command_prompt.angular_width"] = fmt.Errorf(
			"expected number, got %T", v)
		return 0, false
	}
	if f <= 0 || f > 1 {
		c.errors["animations.command_prompt.angular_width"] = fmt.Errorf(
			"expected value in (0, 1], got %v", f)
		return 0, false
	}
	return f, true
}

func (c ideConfig) animationsCommandPromptCycles() (int, bool) {
	d, ok := c.animationsDict("command_prompt")
	if !ok {
		return 0, false
	}
	v, ok := d["cycles"]
	if !ok {
		return 0, false
	}
	var n int
	switch t := v.(type) {
	case int:
		n = t
	case int64:
		n = int(t)
	default:
		c.errors["animations.command_prompt.cycles"] = fmt.Errorf(
			"expected int, got %T", v)
		return 0, false
	}
	if n < 1 {
		c.errors["animations.command_prompt.cycles"] = fmt.Errorf(
			"expected value >= 1, got %d", n)
		return 0, false
	}
	return n, true
}

func (c ideConfig) commandPromptShaderCfg() commandPromptShaderConfig {
	out := commandPromptShaderConfig{enabled: c.animationsCommandPrompt()}
	if col, ok := c.animationsCommandPromptColor(); ok {
		out.color = col
		out.colorSet = true
	}
	if w, ok := c.animationsCommandPromptAngularWidth(); ok {
		out.angularWidth = w
	}
	if n, ok := c.animationsCommandPromptCycles(); ok {
		out.cycles = n
	}
	out.kage, out.noRadar = c.animationsCommandPromptShader()
	out.loop = c.animationsLoop("command_prompt")
	return out
}

func (c ideConfig) commandPromptSeparatorCharset(frame component.FrameCharSet) tcomponent.SeparatorCharSet {
	out := defaultCommandPromptSeparatorCharset()
	out.HorizontalLeft, out.HorizontalRight = frame.HorizontalBottom, frame.HorizontalBottom
	out.Graphics.Horizontal = frame.Graphics.HorizontalBottom
	out.Graphics.Overlay = frame.Graphics.Overlay
	cmd, ok := c.command()
	if !ok {
		return out
	}
	cfg, err := cmd.GetConfig("separator_charset")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["command.separator_charset"] = err
		}
		return out
	}
	type field struct {
		key  string
		dst  *rune
		path string
	}
	fields := []field{
		{"left", &out.Left, "command.separator_charset.left"},
		{"horizontal_left", &out.HorizontalLeft, "command.separator_charset.horizontal_left"},
		{"horizontal_right", &out.HorizontalRight, "command.separator_charset.horizontal_right"},
		{"right", &out.Right, "command.separator_charset.right"},
	}
	for _, f := range fields {
		r, err := cfg.GetRune(f.key)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors[f.path] = err
			}
			continue
		}
		*f.dst = r
	}
	g := out.Graphics
	if err := tconfig.GetGraphics(cfg, "graphics", &g.Overlay,
		tconfig.GraphicsSlot{Key: "left", URI: &g.Left},
		tconfig.GraphicsSlot{Key: "horizontal", URI: &g.Horizontal},
		tconfig.GraphicsSlot{Key: "right", URI: &g.Right},
	); err != nil {
		c.errors["command.separator_charset"] = err
		return out
	}
	c.graphicsOutset(cfg, "graphics", "command.separator_charset",
		outsetSide{&g.Outset.Top, "top"},
		outsetSide{&g.Outset.Bottom, "bottom"},
		outsetSide{&g.Outset.Inward, "inward"},
	)
	out.Graphics = g
	return out
}

// commandPromptFrameCharset returns command.frame_charset, whose missing
// slots keep those of the window frame charset, and whether it is set.
func (c ideConfig) commandPromptFrameCharset() (component.FrameCharSet, bool) {
	cmd, ok := c.command()
	if !ok {
		return component.FrameCharSet{}, false
	}
	cs, err := tconfig.GetFrameCharset(cmd, "frame_charset", c.windowFrameCharset())
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["command.frame_charset"] = err
		}
		return component.FrameCharSet{}, false
	}
	return cs, true
}

// commandPromptFrame returns command.frame_charset, nil when it is not
// set, and the separator charset, built on the window frame charset
// when command.frame_charset is not set.
func (c ideConfig) commandPromptFrame() (*component.FrameCharSet, tcomponent.SeparatorCharSet) {
	frame, hasFrame := c.commandPromptFrameCharset()
	if !hasFrame {
		frame = c.windowFrameCharset()
	}
	separator := c.commandPromptSeparatorCharset(frame)
	if !hasFrame {
		return nil, separator
	}
	return &frame, separator
}

func (c ideConfig) commandPromptCfg() commandPromptConfig {
	hintLookup := c.commandKeyBindingHintLookup()
	frame, separator := c.commandPromptFrame()
	return commandPromptConfig{
		shader:       c.commandPromptShaderCfg(),
		frameCharSet: frame,
		separator:    separator,
		keyBindingHint: func(line string) string {
			return hintLookup[line]
		},
		keyBindingHintAttr: term.Attributes{Fg: c.commandKeyBindingHintColor()},
		keyBindingHintFocusAttr: term.Attributes{
			Fg: c.commandKeyBindingHintFocusColor(),
		},
	}
}

// commandKeyBindingHintColor returns the color of the right-aligned
// key hint shown in command-prompt results. It defaults to gray and
// accepts named or hex colors under command.key_binding_hint_color.
func (c ideConfig) commandKeyBindingHintColor() term.Color {
	cfg, ok := c.command()
	if !ok {
		return term.ColorGray
	}
	col, err := cfg.GetColor(keyCommandKeyBindingHintColor)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["command."+keyCommandKeyBindingHintColor] = err
		}
		return term.ColorGray
	}
	return col
}

// commandKeyBindingHintFocusColor returns the color of the key hint on
// the focused command-prompt row. It defaults to silver and accepts
// named or hex colors under command.key_binding_hint_focus_color.
func (c ideConfig) commandKeyBindingHintFocusColor() term.Color {
	cfg, ok := c.command()
	if !ok {
		return term.ColorSilver
	}
	col, err := cfg.GetColor(keyCommandKeyBindingHintFocusColor)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["command."+keyCommandKeyBindingHintFocusColor] = err
		}
		return term.ColorSilver
	}
	return col
}

// commandKeyBindingHintLookup inverts the resolved key bindings into a
// full-command-line to long-form-key map used to annotate prompt rows.
// Direct single-command bindings are seeded first; echo-prefill
// bindings of the exact shape `echo {prompt}<cmd><space>` fill only the
// top-level command entries a direct binding did not already claim, so
// a direct binding always wins over an echo-prefill for the same line.
func (c ideConfig) commandKeyBindingHintLookup() map[string]string {
	lookup := make(map[string]string)
	mappings := c.commandKeyMappings()

	seqKey := func(seq handler.Sequence) string {
		key := seq.First.String()
		if seq.Last != (term.KeyComb{}) {
			key += seq.Last.String()
		}
		return key
	}

	for _, seq := range sortedCommandKeySequences(mappings) {
		cmds := mappings[seq]
		if len(cmds) != 1 {
			continue
		}
		line := strings.Join(cmds[0], " ")
		if _, ok := lookup[line]; !ok {
			lookup[line] = seqKey(seq)
		}
	}

	for _, seq := range sortedCommandKeySequences(mappings) {
		cmds := mappings[seq]
		if len(cmds) != 1 || len(cmds[0]) != 2 || cmds[0][0] != "echo" {
			continue
		}
		cmd, ok := echoPromptSingleCommand(cmds[0][1])
		if !ok {
			continue
		}
		if _, exists := lookup[cmd]; !exists {
			lookup[cmd] = seqKey(seq)
		}
	}

	return lookup
}

// echoPromptSingleCommand reports whether body is exactly
// `{prompt}<cmd><space>` — the prompt instruction followed by a single
// literal command word and one trailing space — and returns that word.
// Bodies that type more than one word (e.g. `{prompt}lsp<space>hover<space>`)
// or carry additional instructions are rejected so only top-level
// command prefills produce a hint.
func echoPromptSingleCommand(body string) (string, bool) {
	keys, err := parseEchoKeys(body)
	if err != nil || len(keys) < 3 {
		return "", false
	}
	if !keys[0].instructPrompt {
		return "", false
	}
	var word []rune
	for i := 1; i < len(keys); i++ {
		k := keys[i]
		if k.instructPrompt || k.instructWait || k.instructReg != "" {
			return "", false
		}
		if k.Key == term.KeySpace {
			// the trailing space must terminate a single non-empty word
			if len(word) == 0 || i != len(keys)-1 {
				return "", false
			}
			return string(word), true
		}
		if k.Key != 0 || k.Mod != 0 || k.Ch == 0 {
			return "", false
		}
		word = append(word, k.Ch)
	}
	return "", false
}

func (c ideConfig) animationsBool(key string) bool {
	if c.cfg == nil {
		return true
	}
	anims, ok := c.cfg["animations"]
	if !ok {
		return true
	}
	m, ok := anims.(map[string]any)
	if !ok {
		c.errors["animations"] = fmt.Errorf("expected dict, got %T", anims)
		return true
	}
	v, ok := m[key]
	if !ok {
		return true
	}
	return c.animationEnabled(v, "animations."+key)
}

func (c ideConfig) animationEnabled(v any, path string) bool {
	switch tp := v.(type) {
	case bool:
		return tp
	case map[string]any:
		enabled, ok := tp["enabled"]
		if !ok {
			return true
		}
		b, ok := enabled.(bool)
		if !ok {
			c.errors[path+".enabled"] = fmt.Errorf(
				"expected bool, got %T", enabled)
			return true
		}
		return b
	default:
		c.errors[path] = fmt.Errorf(
			"expected bool or dict, got %T", v)
		return true
	}
}

// animationsDict returns the dict associated with
// `animations.<key>` when the key is configured as a dict. Returns
// nil and false for missing keys or bool-form values. Type errors are
// already surfaced by animationsBool/the section guard.
func (c ideConfig) animationsDict(key string) (map[string]any, bool) {
	if c.cfg == nil {
		return nil, false
	}
	anims, ok := c.cfg["animations"]
	if !ok {
		return nil, false
	}
	m, ok := anims.(map[string]any)
	if !ok {
		return nil, false
	}
	v, ok := m[key]
	if !ok {
		return nil, false
	}
	d, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	return d, true
}

// The inputs that animations fill themselves, from imageSrc0, which their
// images cannot set.
const (
	// loadingWorkspaceInputs is the screen.
	loadingWorkspaceInputs = 1
	// openWorkspaceInputs are the workspace and the screen it takes over.
	openWorkspaceInputs = 2
	// pendingTabRevealInputs are the loaded tab and its last pending frame.
	pendingTabRevealInputs = 2
	// screensaverInputs is the screen.
	screensaverInputs = 1
	// activeTabInputs is the label of a tab.
	activeTabInputs = 1
	// commandPromptInputs is the command prompt.
	commandPromptInputs = 1
)

// animationsOpenWorkspaceShader returns the shader that
// animations.open_workspace sets, if any, which reads the workspace as
// imageSrc0 and the screen it takes over as imageSrc1.
func (c ideConfig) animationsOpenWorkspaceShader() (animationShaderSpec, bool) {
	d, ok := c.animationsDict("open_workspace")
	if !ok {
		return animationShaderSpec{}, false
	}
	return c.animationShader(config.MapConfig(d), "animations.open_workspace", openWorkspaceInputs, namedShaderNames())
}

// animationsLoadingWorkspaceShader returns the shader that
// animations.loading_workspace sets, if any, which reads the screen as
// imageSrc0.
func (c ideConfig) animationsLoadingWorkspaceShader() (animationShaderSpec, bool) {
	d, ok := c.animationsDict("loading_workspace")
	if !ok {
		return animationShaderSpec{}, false
	}
	return c.animationShader(config.MapConfig(d), "animations.loading_workspace", loadingWorkspaceInputs, namedShaderNames())
}

// ideAnimations reads the animations of the IDE as a whole:
// animations.loading_workspace, animations.open_workspace and
// animations.screensaver. The open shader plays only at the end of a
// loading one, so turning loading off turns both off.
func (c ideConfig) ideAnimations() ideAnimations {
	a := ideAnimations{
		loading:     workspaceAnimation{off: !c.animationsLoadingWorkspace()},
		open:        workspaceAnimation{off: !c.animationsOpenWorkspace()},
		screensaver: c.screensaver(),
		fc:          c.windowFrameCharset(),
	}
	if !a.loading.off {
		if spec, ok := c.animationsLoadingWorkspaceShader(); ok {
			a.loading.spec = &spec
			if run, ok := c.animationsDuration("loading_workspace"); ok {
				a.loading.duration = &run
			}
		}
	}
	if !a.open.off {
		if spec, ok := c.animationsOpenWorkspaceShader(); ok {
			a.open.spec = &spec
		}
		if dur, ok := c.animationsDuration("open_workspace"); ok {
			a.open.duration = &dur
		}
	}
	return a
}

// animationsCommandPromptShader returns the Kage program that
// animations.command_prompt sets under shader, if any, which reads the
// prompt as imageSrc0, and whether its fallback is false, for no radar.
func (c ideConfig) animationsCommandPromptShader() (*kageAnimation, bool) {
	d, ok := c.animationsDict("command_prompt")
	if !ok {
		return nil, false
	}
	spec, ok := c.animationShader(config.MapConfig(d), "animations.command_prompt", commandPromptInputs, nil)
	if !ok {
		return nil, false
	}
	return spec.kage, spec.noFallback
}

// animationShader reads the shader that the section of an animation at
// errKey sets under shader, as animationShaderNamed reads it. It reports
// false when the section sets none, or one that is invalid, which it
// records.
func (c ideConfig) animationShader(
	section config.Config, errKey string, reserved int, cells []string,
) (animationShaderSpec, bool) {
	name, err := section.GetString("shader")
	if err == config.ErrNotFound || err == nil && name == "" {
		return animationShaderSpec{}, false
	}
	if err == nil {
		var spec animationShaderSpec
		if spec, err = c.animationShaderNamed(name, section, errKey, reserved, cells); err == nil {
			return spec, true
		}
	} else if len(cells) == 0 {
		err = errors.New("expected the path of a .kage file")
	} else {
		err = errors.New("expected a cell shader by name or the path of a .kage file")
	}
	c.errors[errKey+".shader"] = err
	return animationShaderSpec{}, false
}

// animationShaderNamed returns the shader name names: one of cells, the
// cell shaders the animation takes, or a .kage file, which reads the
// images that the images of section, at errKey, set from
// imageSrc<reserved> on, the inputs before being the animation's own,
// takes the uniforms its uniforms set, and plays in the GUI alone, the
// cell shader its fallback names, or none for false, playing in its place
// elsewhere. It records the errors of those keys.
func (c ideConfig) animationShaderNamed(
	name string, section config.Config, errKey string, reserved int, cells []string,
) (animationShaderSpec, error) {
	path, isFile, err := wallpaperShaderFile(name)
	if err != nil {
		return animationShaderSpec{}, err
	}
	if !isFile {
		if len(cells) == 0 {
			return animationShaderSpec{}, fmt.Errorf("expected the path of a .kage file, got %q", name)
		}
		if !slices.Contains(cells, name) {
			return animationShaderSpec{}, fmt.Errorf(
				"unknown shader %q, expected one of %s or the path of a .kage file",
				name, strings.Join(cells, ", "))
		}
		section.Iterate(func(key string, _ any) {
			switch key {
			case "uniforms", "images", "fallback":
				c.errors[errKey+"."+key] = fmt.Errorf("only a .kage shader takes %s", key)
			}
		})
		return animationShaderSpec{name: name}, nil
	}
	program, err := shaderProgramFile(path)
	if err != nil {
		return animationShaderSpec{}, err
	}
	return c.animationKage(section, errKey, reserved, cells, program), nil
}

// animationKage resolves the inputs and fallback of an embedded or file-backed shader.
func (c ideConfig) animationKage(
	section config.Config, errKey string, reserved int, cells []string, program *gshader.Program,
) animationShaderSpec {
	uniforms := gshader.Uniforms{}
	c.shaderUniforms(section, errKey, program, uniforms)
	srcs, _ := c.shaderImages(section, errKey, program, reserved)
	spec := animationShaderSpec{kage: &kageAnimation{
		program:  program,
		uniforms: uniforms,
		images:   shaderResources(srcs[:], program, reserved),
		onError:  c.shaderErrors(errKey),
	}}
	spec.fallback, spec.noFallback = c.animationFallback(section, errKey, cells)
	return spec
}

// animationFallback returns the cell shader, one of cells, that the
// fallback of the section at errKey names, empty for the animation's own,
// and whether it is false, for none. Without cells, the animation falls
// back to its own or to none alone.
func (c ideConfig) animationFallback(section config.Config, errKey string, cells []string) (string, bool) {
	if on, err := section.GetBool("fallback"); err == nil {
		return "", !on
	}
	name, err := section.GetString("fallback")
	switch {
	case err == config.ErrNotFound:
	case len(cells) == 0:
		c.errors[errKey+".fallback"] = errors.New("expected false, for no fallback")
	case err != nil:
		c.errors[errKey+".fallback"] = errors.New("expected a cell shader by name, or false for none")
	case !slices.Contains(cells, name):
		c.errors[errKey+".fallback"] = fmt.Errorf(
			"unknown cell shader %q, expected one of %s", name, strings.Join(cells, ", "))
	default:
		return name, false
	}
	return "", false
}

// animationsDuration returns the duration that animations.<key> sets, if
// any. Accepts any Go duration string. Records a soft error on type/parse
// failure.
func (c ideConfig) animationsDuration(key string) (time.Duration, bool) {
	d, ok := c.animationsDict(key)
	if !ok {
		return 0, false
	}
	v, ok := d["duration"]
	if !ok {
		return 0, false
	}
	s, ok := v.(string)
	if !ok {
		c.errors["animations."+key+".duration"] = fmt.Errorf(
			"expected duration string, got %T", v)
		return 0, false
	}
	dur, err := time.ParseDuration(s)
	if err != nil {
		c.errors["animations."+key+".duration"] = err
		return 0, false
	}
	return dur, true
}

// screensaver returns the screensaver configured under
// animations.screensaver, which has no shaders when it is disabled.
// shaders is a list of shaders, each a cell shader by name, the path of a
// .kage file or a section with its shader as an animation takes it, or a
// single one standing for a list of one. Shaders that are invalid are
// recorded as soft errors and skipped, and an idle_timeout, duration, fps
// or time_shader that is malformed, not positive or unknown is recorded
// and falls back to its default.
func (c ideConfig) screensaver() screensaverConfig {
	ret := screensaverConfig{
		idleTimeout: defaultScreensaverIdleTimeout,
		duration:    defaultScreensaverDuration,
		fps:         defaultShaderFPS,
		timeShader:  defaultScreensaverTimeShader,
	}
	if !c.animationsBool("screensaver") {
		return ret
	}
	d, ok := c.animationsDict("screensaver")
	if !ok {
		return ret
	}
	const prefix = "animations.screensaver."
	cfg := config.MapConfig(d)
	positiveDuration := func(key string, def time.Duration) time.Duration {
		s, err := cfg.GetString(key)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors[prefix+key] = fmt.Errorf("expected duration string: %w", err)
			}
			return def
		}
		dur, err := time.ParseDuration(s)
		if err != nil {
			c.errors[prefix+key] = err
			return def
		}
		if dur <= 0 {
			c.errors[prefix+key] = fmt.Errorf("expected a positive duration, got %s", s)
			return def
		}
		return dur
	}
	ret.idleTimeout = positiveDuration("idle_timeout", ret.idleTimeout)
	ret.duration = positiveDuration("duration", ret.duration)

	if fps, err := cfg.GetInt("fps"); err != nil {
		if err != config.ErrNotFound {
			c.errors[prefix+"fps"] = err
		}
	} else if fps <= 0 {
		c.errors[prefix+"fps"] = fmt.Errorf("expected a positive integer, got %d", fps)
	} else {
		ret.fps = fps
	}

	if name, err := cfg.GetString("time_shader"); err != nil {
		if err != config.ErrNotFound {
			c.errors[prefix+"time_shader"] = err
		}
	} else if _, ok := screensaverTimeShaders[name]; !ok {
		c.errors[prefix+"time_shader"] = fmt.Errorf(
			"unknown time shader %q, expected one of %s",
			name, strings.Join(slices.Sorted(maps.Keys(screensaverTimeShaders)), ", "))
	} else {
		ret.timeShader = name
	}

	vals, err := cfg.GetSlice("shaders")
	if err == config.ErrNotFound {
		return ret
	}
	if err != nil {
		switch one := d["shaders"].(type) {
		case string, map[string]any:
			vals = []any{one}
		default:
			c.errors[prefix+"shaders"] = fmt.Errorf("expected a shader or a list of them: %w", err)
			return ret
		}
	}
	var errs error
	for i, v := range vals {
		var name string
		section := config.MapConfig(map[string]any{})
		switch v := v.(type) {
		case string:
			name = v
		case map[string]any:
			section = config.MapConfig(v)
			if name, err = section.GetString("shader"); err != nil {
				errs = multierr.Append(errs, fmt.Errorf("shaders[%d].shader: expected a shader", i))
				continue
			}
		default:
			errs = multierr.Append(errs, fmt.Errorf("shaders[%d]: expected a shader or a section, got %T", i, v))
			continue
		}
		spec, err := c.animationShaderNamed(
			name, section, fmt.Sprintf("%sshaders[%d]", prefix, i), screensaverInputs, namedShaderNames())
		if err != nil {
			errs = multierr.Append(errs, fmt.Errorf("shaders[%d]: %w", i, err))
			continue
		}
		ret.shaders = append(ret.shaders, spec)
	}
	if errs != nil {
		c.errors[prefix+"shaders"] = errs
	}
	return ret
}

const (
	// animActiveContentTab configures the effect run over the content
	// tabs an extension marks as having work in progress.
	animActiveContentTab = "active_content_tab"
	// animActiveWorkspaceTab configures the effect run over the
	// workspace tabs that own such content tabs.
	animActiveWorkspaceTab = "active_workspace_tab"
	// animLoadingDiffview configures the card shown while a review loads.
	animLoadingDiffview = "loading_diffview"
	// animPendingTab configures the effect over the content of the tabs
	// that wait for their extension to open them.
	animPendingTab = "pending_tab"
	// defaultActiveTabShader is the effect run over active tabs when
	// animations.<key>.shader is absent.
	defaultActiveTabShader = "pulse"
)

// activeTabShader is what runs over the labels of active tabs: the cell
// effect name names from shaderloop.Names, and kage, a Kage program that
// runs in its place where it can. name is empty for no effect.
type activeTabShader struct {
	name string
	kage *kageAnimation
}

// kageShader returns the shader of s's Kage program, which reads a label
// as imageSrc0, and what reports its errors, nil without one.
func (s activeTabShader) kageShader() (gshader.Shader, func(error)) {
	if s.kage == nil {
		return nil, nil
	}
	return s.kage.shader(), s.kage.onError
}

func builtinTabShader(key string, name any) (*gshader.Program, time.Duration) {
	if key == animPendingTab {
		switch name {
		case waterShaderName:
			return kageshader.WaterProgram(), waterShaderLoop
		case warpShaderName:
			return kageshader.WarpProgram(), warpShaderLoop
		}
	}
	return nil, shaderloop.DefaultLoop
}

// animationsActiveTabShader reads the looping effect of a tab or loading
// card. An unknown shader records a soft error and falls back to pulse.
func (c ideConfig) animationsActiveTabShader(key string) activeTabShader {
	if !c.animationsBool(key) {
		return activeTabShader{}
	}
	d, ok := c.animationsDict(key)
	if !ok {
		return activeTabShader{name: defaultActiveTabShader}
	}
	section, path := config.MapConfig(d), "animations."+key
	fallback := defaultActiveTabShader
	var spec animationShaderSpec
	if program, _ := builtinTabShader(key, d["shader"]); program != nil {
		spec = c.animationKage(section, path, activeTabInputs, shaderloop.Names(), program)
		fallback = "shine"
	} else {
		spec, ok = c.animationShader(section, path, activeTabInputs, shaderloop.Names())
		if !ok {
			return activeTabShader{name: defaultActiveTabShader}
		}
	}
	switch {
	case spec.kage == nil:
		return activeTabShader{name: spec.name}
	case spec.noFallback:
		return activeTabShader{kage: spec.kage}
	}
	return activeTabShader{name: cmp.Or(spec.fallback, fallback), kage: spec.kage}
}

// activeTabEffect reads the effect and timing of animations.<key>.
func (c ideConfig) activeTabEffect(key string) handler.TabEffect {
	s := c.animationsActiveTabShader(key)
	kage, onError := s.kageShader()
	return handler.TabEffect{
		Shader:  s.name,
		Kage:    kage,
		Outset:  c.animationsActiveTabOutset(key),
		OnError: onError,
		FPS:     c.animationsActiveTabFPS(key),
		Loop:    c.animationsLoop(key),
		Params:  c.animationsActiveTabParams(key),
	}
}

// defaultLoadingFrames is the ASCII animation next to what loads unless
// the config sets another.
var defaultLoadingFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// loadingDiffview reads animations.loading_diffview, the animation shown
// while a review loads: that of a working tab, played over a card with
// an ASCII animation.
func (c ideConfig) loadingDiffview() loadingCardConfig {
	return loadingCardConfig{
		enabled: c.animationsBool(animLoadingDiffview),
		frames:  c.animationFrames(animLoadingDiffview, defaultLoadingFrames),
		effect:  c.activeTabEffect(animLoadingDiffview),
	}
}

// pendingTab reads animations.pending_tab, the effect over the content of
// a tab that waits for the extension owning its URI's scheme: that of a
// working tab, with neither a Shader nor a Kage when it is disabled.
func (c ideConfig) pendingTab() handler.TabEffect {
	return c.activeTabEffect(animPendingTab)
}

type pendingTabRevealConfig struct {
	kage     *kageAnimation
	duration time.Duration
	fps      int
}

// An empty reveal shader pairs arrival with warp alone, so a theme that
// overrides only the waiting effect does not inherit an unrelated reveal.
func (c ideConfig) pendingTabReveal() pendingTabRevealConfig {
	const path = "animations.pending_tab.reveal"
	d, ok := c.animationsDict(animPendingTab)
	if !ok || !c.animationsBool(animPendingTab) {
		return pendingTabRevealConfig{}
	}
	v, set := d["reveal"]
	if set && !c.animationEnabled(v, path) {
		return pendingTabRevealConfig{}
	}
	reveal, ok := v.(map[string]any)
	if !ok {
		reveal = map[string]any{}
	}
	section := config.MapConfig(reveal)
	var spec animationShaderSpec
	switch reveal["shader"] {
	case nil, "":
		if d["shader"] != warpShaderName {
			return pendingTabRevealConfig{}
		}
		fallthrough
	case "arrival":
		spec = c.animationKage(section, path, pendingTabRevealInputs, nil, kageshader.ArrivalProgram())
	default:
		spec, ok = c.animationShader(section, path, pendingTabRevealInputs, nil)
		if !ok {
			return pendingTabRevealConfig{}
		}
	}
	return pendingTabRevealConfig{
		kage:     spec.kage,
		duration: c.positiveAnimationDuration(section, path, "duration", arrivalDuration),
		fps:      c.animationFPS(section, path, arrivalFPS),
	}
}

// animationFrames returns the frames of the ASCII animation that
// animations.<key>.frames sets, def unless it does: a string of
// characters, a frame each, or a list of frames, of a line or more each.
func (c ideConfig) animationFrames(key string, def []string) []string {
	d, ok := c.animationsDict(key)
	if !ok {
		return def
	}
	switch v := d["frames"].(type) {
	case nil:
		return def
	case string:
		return strings.Split(v, "")
	case []any:
		frames := make([]string, 0, len(v))
		for _, f := range v {
			s, ok := f.(string)
			if !ok {
				c.errors["animations."+key+".frames"] = fmt.Errorf("expected a list of strings, got %T in it", f)
				return def
			}
			frames = append(frames, s)
		}
		return frames
	default:
		c.errors["animations."+key+".frames"] = fmt.Errorf("expected a string or a list of strings, got %T", v)
		return def
	}
}

// animationsActiveTabFPS returns the cadence of the effect configured
// under animations.<key>.
func (c ideConfig) animationsActiveTabFPS(key string) int {
	d, ok := c.animationsDict(key)
	if !ok {
		return shaderloop.DefaultFPS
	}
	return c.animationFPS(config.MapConfig(d), "animations."+key, shaderloop.DefaultFPS)
}

func (c ideConfig) animationFPS(section config.Config, path string, def int) int {
	fps, err := section.GetInt("fps")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".fps"] = err
		}
		return def
	}
	if fps <= 0 {
		c.errors[path+".fps"] = fmt.Errorf(
			"expected a positive integer, got %d", fps)
		return def
	}
	return fps
}

// defaultActiveTabOutset is how many cells past a working tab its Kage
// shader reaches unless animations.<key>.outset sets another.
const defaultActiveTabOutset = 1

// animationsActiveTabOutset returns how many cells past each working tab
// the Kage shader configured under animations.<key> reaches.
func (c ideConfig) animationsActiveTabOutset(key string) int {
	d, ok := c.animationsDict(key)
	if !ok {
		return defaultActiveTabOutset
	}
	outset, err := config.MapConfig(d).GetInt("outset")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["animations."+key+".outset"] = err
		}
		return defaultActiveTabOutset
	}
	if outset < 0 {
		c.errors["animations."+key+".outset"] = fmt.Errorf(
			"expected a non-negative integer, got %d", outset)
		return defaultActiveTabOutset
	}
	return outset
}

// animationsLoop returns the configured loop or the effect's own duration.
func (c ideConfig) animationsLoop(key string) time.Duration {
	d, ok := c.animationsDict(key)
	if !ok {
		return shaderloop.DefaultLoop
	}
	_, def := builtinTabShader(key, d["shader"])
	return c.positiveAnimationDuration(config.MapConfig(d), "animations."+key, "loop", def)
}

func (c ideConfig) positiveAnimationDuration(section config.Config, path, key string, def time.Duration) time.Duration {
	s, err := section.GetString(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+"."+key] = err
		}
		return def
	}
	dur, err := time.ParseDuration(s)
	if err != nil {
		c.errors[path+"."+key] = err
		return def
	}
	if dur <= 0 {
		c.errors[path+"."+key] = fmt.Errorf(
			"expected a positive duration, got %s", s)
		return def
	}
	return dur
}

// animationsActiveTabParams returns the tuning of each effect under
// animations.<key>.<shader>, whichever shader is selected, so switching
// shaders picks up its own. Absent, None or invalid settings are left
// zero, keeping the effect's own; None lets the config spell out a knob
// whose default has no value, such as burn's random origin.
func (c ideConfig) animationsActiveTabParams(key string) shaderloop.Params {
	var ret shaderloop.Params
	d, ok := c.animationsDict(key)
	if !ok {
		return ret
	}
	tuning := func(shader string) (shaderTuning, bool) {
		path := "animations." + key + "." + shader
		m, err := config.MapConfig(d).GetMap(shader)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors[path] = err
			}
			return shaderTuning{}, false
		}
		m = maps.Clone(m)
		maps.DeleteFunc(m, func(_ string, v any) bool { return v == nil })
		return shaderTuning{errors: c.errors, cfg: config.MapConfig(m), prefix: path + "."}, true
	}
	fire := func(t shaderTuning) shaderloop.FireParams {
		return shaderloop.FireParams{
			AnimateBackground: t.bool("animate_background"),
			Color:             t.color("color"),
			SwapRedBlue:       t.bool("swap_red_blue"),
		}
	}
	if t, ok := tuning("blaze"); ok {
		ret.Blaze = fire(t)
	}
	if t, ok := tuning("burn"); ok {
		origin, fixed := t.number("origin", "a value in [0, 1]", func(v float64) bool {
			return v >= 0 && v <= 1
		})
		ret.Burn = shaderloop.BurnParams{
			AnimateBackground: t.bool("animate_background"),
			Gradient:          t.colors("gradient"),
			Duration:          t.fraction("duration"),
			Seed:              int64(t.int("seed")),
			FixedOrigin:       fixed,
			Origin:            origin,
		}
	}
	if t, ok := tuning("inferno"); ok {
		ret.Inferno = fire(t)
	}
	if t, ok := tuning("pulse"); ok {
		ret.Pulse = shaderloop.PulseParams{
			Color:     t.color("color"),
			Intensity: t.fraction("intensity"),
		}
	}
	if t, ok := tuning("shine"); ok {
		ret.Shine = shaderloop.ShineParams{
			Color:     t.color("color"),
			Intensity: t.fraction("intensity"),
			BandWidth: t.fraction("band_width"),
			Direction: t.direction("direction"),
		}
	}
	return ret
}

// shaderTuning reads the knobs of one effect. Each getter returns the
// zero value, which keeps the effect's own tuning, when the knob is
// absent or invalid, and records an invalid one under prefix+key.
type shaderTuning struct {
	errors map[string]error
	cfg    config.Config
	prefix string
}

// shineDirections names the ways the shine band can sweep.
var shineDirections = map[string]glslshader.Direction{
	"bottom_left_to_top_right": glslshader.DirectionBottomLeftToTopRight,
	"top_left_to_bottom_right": glslshader.DirectionTopLeftToBottomRight,
	"left_to_right":            glslshader.DirectionLeftToRight,
	"right_to_left":            glslshader.DirectionRightToLeft,
	"top_to_bottom":            glslshader.DirectionTopToBottom,
	"bottom_to_top":            glslshader.DirectionBottomToTop,
}

func (t shaderTuning) fail(key string, err error) {
	if err != config.ErrNotFound {
		t.errors[t.prefix+key] = err
	}
}

func (t shaderTuning) bool(key string) bool {
	v, err := t.cfg.GetBool(key)
	if err != nil {
		t.fail(key, err)
		return false
	}
	return v
}

func (t shaderTuning) int(key string) int {
	v, err := t.cfg.GetInt(key)
	if err != nil {
		t.fail(key, err)
		return 0
	}
	return v
}

func (t shaderTuning) color(key string) term.Color {
	col, err := t.cfg.GetColor(key)
	if err != nil {
		t.fail(key, err)
		return term.ColorDefault
	}
	return col
}

// colors reads a non-empty list of colours, each in any form a single
// colour takes.
func (t shaderTuning) colors(key string) []term.Color {
	vs, err := t.cfg.GetSlice(key)
	if err != nil {
		t.fail(key, err)
		return nil
	}
	if len(vs) == 0 {
		t.fail(key, errors.New("expected at least one colour"))
		return nil
	}
	ret := make([]term.Color, len(vs))
	for i, v := range vs {
		col, err := config.MapConfig(map[string]any{key: v}).GetColor(key)
		if err != nil {
			t.fail(key, fmt.Errorf("colour %d: %w", i, err))
			return nil
		}
		ret[i] = col
	}
	return ret
}

// number reads a number that valid accepts, described by want, and
// reports whether one was set.
func (t shaderTuning) number(key, want string, valid func(float64) bool) (float64, bool) {
	v, err := t.cfg.GetFloat(key)
	if err != nil {
		t.fail(key, err)
		return 0, false
	}
	if !valid(v) {
		t.fail(key, fmt.Errorf("expected %s, got %v", want, v))
		return 0, false
	}
	return v, true
}

func (t shaderTuning) fraction(key string) float64 {
	v, _ := t.number(key, "a value in (0, 1]", func(v float64) bool { return v > 0 && v <= 1 })
	return v
}

func (t shaderTuning) direction(key string) glslshader.Direction {
	s, err := t.cfg.GetString(key)
	if err != nil {
		t.fail(key, err)
		return glslshader.DirectionBottomLeftToTopRight
	}
	d, ok := shineDirections[s]
	if !ok {
		t.fail(key, fmt.Errorf("unknown direction %q, expected one of %s",
			s, strings.Join(slices.Sorted(maps.Keys(shineDirections)), ", ")))
		return glslshader.DirectionBottomLeftToTopRight
	}
	return d
}

func (c ideConfig) prompt() (config.Config, bool) {
	b, ok := c.browser()
	if !ok {
		return nil, false
	}
	return c.getConfig(b, "prompt")
}

func (c ideConfig) getCfgAttr(
	key string, def term.Attributes,
	cfgKey string,
	cfgFn func() (config.Config, bool),
) (attr term.Attributes) {
	attr = def
	cfg, ok := cfgFn()
	if !ok {
		return
	}
	cfgAttr, err := config.GetAttributes(cfg, key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[cfgKey+"."+key] = err
		}
		return
	}
	attr = cfgAttr
	return
}

func (c ideConfig) getCommandAttr(
	key string, def term.Attributes) term.Attributes {
	return c.getCfgAttr(key, def, "command", c.command)
}

func (c ideConfig) promptTextAttr() term.Attributes {
	return c.getCfgAttr(
		"text_attr", browser.DefaultConfig().TextAttr,
		"prompt", c.prompt,
	)
}

func (c ideConfig) promptHighlightAttr() term.Attributes {
	return c.getCfgAttr(
		"highlight_attr", browser.DefaultConfig().HighlightAttr,
		"prompt", c.prompt,
	)
}

func (c ideConfig) promptHoverAttr() term.Attributes {
	return c.getCfgAttr(
		"hover_attr", browser.DefaultConfig().HoverAttr,
		"prompt", c.prompt,
	)
}

func (c ideConfig) promptClickedAttr() term.Attributes {
	return c.getCfgAttr(
		"clicked_attr", browser.DefaultConfig().ClickedAttr,
		"prompt", c.prompt,
	)
}

func (c ideConfig) promptBackgroundAttr() term.Attributes {
	return c.getCfgAttr(
		"background_attr", browser.DefaultConfig().BackgroundAttr,
		"prompt", c.prompt,
	)
}

func (c ideConfig) promptFieldAttr() term.Attributes {
	return c.getCfgAttr(
		"field_attr", browser.DefaultConfig().FieldAttr,
		"prompt", c.prompt,
	)
}

func (c ideConfig) promptFocusFieldAttr() term.Attributes {
	return c.getCfgAttr(
		"focus_field_attr", browser.DefaultConfig().FocusFieldAttr,
		"prompt", c.prompt,
	)
}

func (c ideConfig) promptPlaceholderAttr() term.Attributes {
	return c.getCfgAttr(
		"placeholder_attr", browser.DefaultConfig().PlaceholderAttr,
		"prompt", c.prompt,
	)
}

func (c ideConfig) commandOverlayMatchedTextAttr() (ret term.Attributes) {
	def := text.DefaultCommandOverlayConfig().MatchedTextAttr
	return c.getCommandAttr("matched_text_attr", def)
}

func (c ideConfig) commandOverlayFocusElementAttr() (ret term.Attributes) {
	def := text.DefaultCommandOverlayConfig().FocusElementAttr
	return c.getCommandAttr("focus_element_attr", def)
}

func (c ideConfig) commandOverlayElementAttr() (ret term.Attributes) {
	def := text.DefaultCommandOverlayConfig().ElementAttr
	return c.getCommandAttr("element_attr", def)
}

func (c ideConfig) commandOverlayManualAttr() (ret term.Attributes) {
	def := text.DefaultCommandOverlayConfig().ManualAttr
	return c.getCommandAttr("manual_attr", def)
}

func (c ideConfig) commandOverlayShowManual() (ret bool) {
	ret = text.DefaultCommandOverlayConfig().ShowManual
	cfg, ok := c.command()
	if !ok {
		return
	}
	key := "show_manual"
	v, err := cfg.GetBool(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("command.%s", key)] = err
		}
		return
	}
	ret = v
	return
}

func (c ideConfig) commandOverlayShowProgressHint() (ret bool) {
	ret = text.DefaultCommandOverlayConfig().ShowProgressHint
	cfg, ok := c.command()
	if !ok {
		return
	}
	key := "show_progress_hint"
	v, err := cfg.GetBool(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("command.%s", key)] = err
		}
		return
	}
	ret = v
	return
}

// commandAliases returns the parsed command aliases together with their
// completer chains, whose `{history}` placeholders history resolves: it
// must be set for an alias that has a completer. Validation paths that
// only need cycle detection over alias names should use
// parseAliasCommands directly.
func (c ideConfig) commandAliases(
	history command.HistoryAccessor,
) map[string]text.CommandAlias {
	ret, _ := c.parseAliasCommands()

	cfg, ok := c.command()
	if !ok {
		return ret
	}
	cfgsAliases, err := cfg.GetMap(keyCommandAliases)
	if err != nil {
		// already recorded by parseAliasCommands.
		return ret
	}
	var perr error
	for k, v := range cfgsAliases {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		raw, ok := m["completer"]
		if !ok {
			continue
		}
		alias, ok := ret[k]
		if !ok {
			continue
		}
		completers, parseErr := parseAliasCompleter(k, raw, history)
		if parseErr != nil {
			perr = multierr.Append(perr, parseErr)
		}
		alias.Completers = completers
		ret[k] = alias
	}
	if perr != nil {
		c.errors[fmt.Sprintf("command.%s", keyCommandAliases)] = perr
	}
	return ret
}

// parseAliasCommands returns a map of alias name to CommandAlias with only
// the Commands field populated, plus the parsing error. Used by both
// commandAliases (which then layers completer chains on top) and the
// validator (which only needs to detect alias cycles based on Commands).
// Records any parse errors under "command.aliases" in c.errors.
func (c ideConfig) parseAliasCommands() (map[string]text.CommandAlias, error) {
	ret := make(map[string]text.CommandAlias)
	cfg, ok := c.command()
	if !ok {
		return ret, nil
	}
	cfgsAliases, err := cfg.GetMap(keyCommandAliases)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("command.%s", keyCommandAliases)] = err
		}
		return ret, err
	}
	for k, v := range cfgsAliases {
		alias := text.CommandAlias{Name: k}
		switch tp := v.(type) {
		case map[string]any:
			for kk, vv := range tp {
				if kk != "commands" && kk != "command" {
					continue
				}
				switch ttp := vv.(type) {
				case string:
					alias.Commands = []string{ttp}
				case []any:
					for _, v := range ttp {
						s, isStr := v.(string)
						if !isStr {
							err = multierr.Append(err, fmt.Errorf(
								"invalid value type for command.%s.%s",
								keyCommandAliases, k))
							continue
						}
						alias.Commands = append(alias.Commands, s)
					}
				}
			}
		case string:
			alias.Commands = []string{tp}
		case []any:
			for _, v := range tp {
				s, isStr := v.(string)
				if !isStr {
					err = multierr.Append(err, fmt.Errorf(
						"invalid value type for command.%s.%s",
						keyCommandAliases, k))
					continue
				}
				alias.Commands = append(alias.Commands, s)
			}
		}
		if len(alias.Commands) != 0 {
			ret[k] = alias
		}
	}
	if err != nil {
		c.errors[fmt.Sprintf("command.%s", keyCommandAliases)] = err
	}
	return ret, err
}

func (c ideConfig) commandOverlayConfig() text.CommandOverlayConfig {
	cfg := text.CommandOverlayConfig{
		MatchedTextAttr:  c.commandOverlayMatchedTextAttr(),
		FocusElementAttr: c.commandOverlayFocusElementAttr(),
		ElementAttr:      c.commandOverlayElementAttr(),
		ManualAttr:       c.commandOverlayManualAttr(),
		ShowManual:       c.commandOverlayShowManual(),
		ShowProgressHint: c.commandOverlayShowProgressHint(),
	}
	return cfg
}

func (c ideConfig) promptConfig() browser.PromptConfig {
	ret := browser.DefaultConfig().PromptConfig
	ret.TextAttr = c.promptTextAttr()
	ret.HighlightAttr = c.promptHighlightAttr()
	ret.HoverAttr = c.promptHoverAttr()
	ret.ClickedAttr = c.promptClickedAttr()
	ret.BackgroundAttr = c.promptBackgroundAttr()
	ret.FieldAttr = c.promptFieldAttr()
	ret.FocusFieldAttr = c.promptFocusFieldAttr()
	ret.PlaceholderAttr = c.promptPlaceholderAttr()
	ret.Images = c.promptImages()
	return ret
}

// hudStyle reads the keys of c that IDE.ApplyHUD applies to running
// workspaces. It decodes the wallpaper image.
func (c ideConfig) hudStyle() hudStyle {
	// windowManagerConfig would open a storage partition that nothing
	// here closes, and no style needs storage.
	c.storage = nil
	frame, separator := c.commandPromptFrame()
	return hudStyle{
		browser: browser.Style{
			WindowManager:     c.windowManagerConfig(),
			FrameUnionCharSet: c.frameUnionCharset(),
			Prompt:            c.promptConfig(),
			Wallpaper:         c.wallpaper(),
			Tabs:              c.browserTabStyle(),
		},
		commandPromptFrame:     frame,
		commandPromptSeparator: separator,
		commandPromptShader:    c.commandPromptShaderCfg(),
		loadingDiffview:        c.loadingDiffview(),
		pendingTab:             c.pendingTab(),
		pendingTabReveal:       c.pendingTabReveal(),
		commandOverlay:         c.commandOverlayConfig(),
		statusBar:              c.statusBarStyle(),
		bellSound:              c.terminalBellSound(),
		notifications:          c.notificationsStyle(),
		notifyStatus:           c.statusNotifyConfig(),
		workspaceBar:           c.workspaceBarStyle(),
		statusInbox:            c.statusInboxStyle(),
	}
}

// promptImages reads browser.prompt.images. Every state but idle falls
// back to another's images, so naming any without idle is an error.
func (c ideConfig) promptImages() browser.PromptImages {
	cfg, ok := c.prompt()
	if !ok {
		return browser.PromptImages{}
	}
	var ret browser.PromptImages
	if !c.buttonImages(cfg, "images", "prompt", &ret.Outset,
		buttonImageSlot{&ret.Idle, "idle", 0},
		buttonImageSlot{&ret.Selected, "selected", imageuri.StateSelected},
		buttonImageSlot{&ret.Hover, "hover", imageuri.StateHovered},
		buttonImageSlot{&ret.Pressed, "pressed", imageuri.StateHovered | imageuri.StatePressed},
	) {
		return browser.PromptImages{}
	}
	if ret.Idle.Empty() && !ret.Empty() {
		c.errors["prompt.images.idle"] = errors.New(
			"expected images for idle buttons, which the other states fall back to")
		return browser.PromptImages{}
	}
	return ret
}

// buttonImageSlot is the key of a button state whose images go to dst,
// and the state its shaders are told.
type buttonImageSlot struct {
	dst   *browser.PromptButtonImage
	key   string
	state imageuri.State
}

// buttonImages reads into each slot the shader, which covers the whole
// button, and the left, middle and right images of its key in cfg's
// table key, and the top, bottom and sides of that table's outset into
// outset, reporting errors under errKey.key. The table's own shader is
// that of every slot but one whose table names images of its own and no
// shader, and the table's uniforms are those of every shader of a slot
// that its own table does not set. It reports false when any slot
// failed, in which case the caller draws no images at all. Without the
// table it reports true and reads nothing.
func (c ideConfig) buttonImages(
	cfg config.Config, key, errKey string, outset *component.ButtonOutset,
	slots ...buttonImageSlot,
) bool {
	name := errKey + "." + key
	images, err := cfg.GetConfig(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[name] = err
			return false
		}
		return true
	}
	var shader string
	if err := tconfig.GetGraphics(cfg, key, nil,
		tconfig.GraphicsSlot{Key: tconfig.ShaderKey, URI: &shader},
	); err != nil {
		c.errors[name] = err
		return false
	}
	// GetGraphics has reported the errors of every uniforms table.
	uniforms, _ := tconfig.GetUniforms(images, name)
	var errs []error
	for _, s := range slots {
		state, stateErr := images.GetConfig(s.key)
		ownSlices := stateErr == nil && !hasAnyKey(state, tconfig.ShaderKey) &&
			hasAnyKey(state, "left", "middle", "right")
		if shader != "" && !ownSlices {
			s.dst.Whole = s.state.Apply(shader)
		}
		if err := tconfig.GetGraphics(images, s.key, nil,
			tconfig.GraphicsSlot{Key: tconfig.ShaderKey, URI: &s.dst.Whole, State: s.state},
			tconfig.GraphicsSlot{Key: "left", URI: &s.dst.Left, State: s.state},
			tconfig.GraphicsSlot{Key: "middle", URI: &s.dst.Middle, State: s.state},
			tconfig.GraphicsSlot{Key: "right", URI: &s.dst.Right, State: s.state},
		); err != nil {
			errs = append(errs, err)
			continue
		}
		inherited := maps.Clone(uniforms)
		if stateErr == nil {
			own, _ := tconfig.GetUniforms(state, name)
			maps.DeleteFunc(inherited, func(k, _ string) bool { _, ok := own[k]; return ok })
		}
		if len(inherited) == 0 {
			continue
		}
		for _, uri := range []*string{&s.dst.Whole, &s.dst.Left, &s.dst.Middle, &s.dst.Right} {
			*uri = imageuri.WithUniforms(*uri, inherited)
		}
	}
	if len(errs) > 0 {
		c.errors[name] = errors.Join(errs...)
		return false
	}
	c.graphicsOutset(cfg, key, errKey,
		outsetSide{&outset.Top, "top"},
		outsetSide{&outset.Bottom, "bottom"},
		outsetSide{&outset.Sides, "sides"},
	)
	return true
}

// hasAnyKey reports whether cfg sets any of keys.
func hasAnyKey(cfg config.Config, keys ...string) bool {
	found := false
	cfg.Iterate(func(k string, _ any) {
		found = found || slices.Contains(keys, k)
	})
	return found
}

// lineGraphics reads the graphics table key of cfg, with the start,
// middle and end images of the line under startKey, middleKey and
// endKey, reporting an error under errKey.key, which draws none of its
// images.
func (c ideConfig) lineGraphics(
	cfg config.Config, key, errKey, startKey, middleKey, endKey string,
) tcomponent.LineGraphics {
	var g tcomponent.LineGraphics
	if err := tconfig.GetGraphics(cfg, key, &g.Overlay,
		tconfig.GraphicsSlot{Key: startKey, URI: &g.Start},
		tconfig.GraphicsSlot{Key: middleKey, URI: &g.Middle},
		tconfig.GraphicsSlot{Key: endKey, URI: &g.End},
	); err != nil {
		c.errors[errKey+"."+key] = err
		return tcomponent.LineGraphics{}
	}
	return g
}

// tabImages reads the tab_images of cfg, whose errors go under errKey:
// the tab of the focus window is drawn over the focus_window images, the
// other tabs in focus and, without focus_window, that one too over the
// focus images, or the non_focus ones without them, and the rest over
// the hover and pressed ones while the pointer is on them.
func (c ideConfig) tabImages(cfg config.Config, errKey string) browser.TabImages {
	var ret browser.TabImages
	if !c.buttonImages(cfg, "tab_images", errKey, &ret.Outset,
		buttonImageSlot{&ret.Idle, "non_focus", 0},
		buttonImageSlot{&ret.Selected, "focus", imageuri.StateSelected},
		buttonImageSlot{&ret.FocusWindow, "focus_window", imageuri.StateSelected | imageuri.StateFocused},
		buttonImageSlot{&ret.Hover, "hover", imageuri.StateHovered},
		buttonImageSlot{&ret.Pressed, "pressed", imageuri.StateHovered | imageuri.StatePressed},
	) {
		return browser.TabImages{}
	}
	return ret
}

// tabSounds reads the tab_sounds of cfg: the sounds a tab bar plays when
// the pointer moves onto a tab not in focus and when a tab is clicked.
// validateSounds dropped the entries naming no known sound.
func (c ideConfig) tabSounds(cfg config.Config) handler.TabSounds {
	soundsCfg, err := cfg.GetConfig(keyTabSounds)
	if err != nil {
		return handler.TabSounds{}
	}
	var ret handler.TabSounds
	ret.Hover, _ = soundsCfg.GetString(keyQuickMenuHover)
	ret.Click, _ = soundsCfg.GetString(keyQuickMenuClick)
	return ret
}

// tabHighlightGraphics reads the focus_tab_highlight_graphics of cfg,
// whose errors go under errKey.
func (c ideConfig) tabHighlightGraphics(cfg config.Config, errKey string) tcomponent.LineGraphics {
	return c.lineGraphics(cfg, "focus_tab_highlight_graphics", errKey,
		"left", "horizontal", "right")
}

// browserTabStyle reads how the tab bar of a workspace looks, and the
// effect over its working tabs.
func (c ideConfig) browserTabStyle() browser.TabStyle {
	ret := browser.TabStyle{
		FocusTabAttr:          c.focusTabAttr(),
		NonFocusTabAttr:       c.nonFocusTabAttr(),
		FocusTabIconAttr:      c.focusTabIconAttr(),
		NonFocusTabIconAttr:   c.nonFocusTabIconAttr(),
		FocusTabHighlightAttr: c.highlightTabAttr(),
		FocusTabHighlightChar: c.highlightTabChar(),
		HoverTabAttr:          c.hoverTabAttr(),
		ActiveTab:             c.activeTabEffect(animActiveContentTab),
	}
	if cfg, ok := c.browser(); ok {
		ret.Images = c.tabImages(cfg, "browser")
		ret.HighlightGraphics = c.tabHighlightGraphics(cfg, "browser")
		ret.Sounds = c.tabSounds(cfg)
	}
	return ret
}

// workspaceBarStyle reads how the workspace bar looks: the tab colours
// of browser, with the highlight character, images and sounds of
// workspace, and the effect over its working tabs.
func (c ideConfig) workspaceBarStyle() workspaceBarStyle {
	ws := c.workspace()
	return workspaceBarStyle{
		focusTabAttr:        c.focusTabAttr(),
		nonFocusTabAttr:     c.nonFocusTabAttr(),
		focusTabIconAttr:    c.focusTabIconAttr(),
		nonFocusTabIconAttr: c.nonFocusTabIconAttr(),
		highlightAttr:       c.highlightTabAttr(),
		hoverAttr:           c.hoverTabAttr(),
		highlightChar:       c.workspaceHighlightTabChar(),
		images:              c.tabImages(ws, "workspace"),
		highlight:           c.tabHighlightGraphics(ws, "workspace"),
		sounds:              c.tabSounds(ws),
		activeTab:           c.activeTabEffect(animActiveWorkspaceTab),
	}
}

func (c ideConfig) getConfig(cfg config.Config, key string) (config.Config, bool) {
	cfg, err := cfg.GetConfig(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[key] = err
		}
		return nil, false
	}
	return cfg, true
}

func (c ideConfig) windowManager() (config.Config, bool) {
	b, ok := c.browser()
	if !ok {
		return nil, false
	}
	return c.getConfig(b, "window_manager")
}

func (c ideConfig) windowFrameAttr() (attr term.Attributes) {
	return c.windowAttr("frame_attr", defaultWindowManagerConfig.FrameAttr)
}

type workspaceBarKind uint8

const (
	workspaceBarKindDisabled workspaceBarKind = iota
	workspaceBarKindPaths
	workspaceBarKindNumbers
)

func (c ideConfig) workspaceBarKind() (ret workspaceBarKind) {
	ret = workspaceBarKindNumbers
	if c.cfg == nil {
		return
	}
	cfg, ok := c.browser()
	if !ok {
		return
	}

	if barKindBool, err := cfg.GetBool("workspace_bar"); err == nil {
		if barKindBool {
			return workspaceBarKindPaths
		} else {
			return workspaceBarKindDisabled
		}
	}

	barKindStr, err := cfg.GetString("workspace_bar")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.workspace_bar"] = err
		}
		return
	}
	switch barKindStr {
	case "false":
		return workspaceBarKindDisabled
	case "number", "numbers":
		return workspaceBarKindNumbers
	case "path", "paths":
		return workspaceBarKindPaths
	default:
		c.errors["browser.workspace_bar"] = errors.New("expected either " +
			"false, 'number' or 'path'")
		return
	}
}

func (c ideConfig) windowFocusFrameAttr() (attr term.Attributes) {
	return c.windowAttr("focus_frame_attr",
		defaultWindowManagerConfig.FrameAttr)
}

func (c ideConfig) windowAttr(key string, def term.Attributes) (
	attr term.Attributes,
) {
	attr = def
	cfg, ok := c.windowManager()
	if !ok {
		return
	}
	cfgAttr, err := config.GetAttributes(cfg, key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("window_manager.%s", key)] = err
		}
		return
	}
	attr = cfgAttr
	return
}

func (c ideConfig) getConfigAttr(
	cfgKey, key string, def term.Attributes,
) (attr term.Attributes) {
	attr = def
	if c.cfg == nil {
		return
	}
	cfg, ok := c.getConfig(config.MapConfig(c.cfg), cfgKey)
	if !ok {
		return
	}
	cfgAttr, err := config.GetAttributes(cfg, key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("%s.%s", cfgKey, key)] = err
		}
		return
	}
	attr = cfgAttr
	return
}

func (c ideConfig) defaultAttr() (attr term.Attributes) {
	const key = "default_attr"
	cfgAttr, err := config.GetAttributes(config.MapConfig(c.cfg), key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[key] = err
		}
		return
	}
	attr = cfgAttr
	return
}

func (c ideConfig) getBrowserAttr(
	key string, def term.Attributes,
) (attr term.Attributes) {
	return c.getConfigAttr("browser", key, def)
}

func (c ideConfig) lsp() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	return c.getConfig(config.MapConfig(c.cfg), "lsp")
}

func (c ideConfig) lspIcons() idelsp.IconSet {
	ret := idelsp.DefaultIconSet()
	lsp, ok := c.lsp()
	if !ok {
		return ret
	}
	icons, err := lsp.GetMap("icons")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["lsp.icons"] = err
		}
		return ret
	}

	iconKeys := []idelsp.IconKey{
		idelsp.IconDiagnosticError,
		idelsp.IconDiagnosticWarning,
		idelsp.IconDiagnosticInformation,
		idelsp.IconDiagnosticHint,
		idelsp.IconCompilerInline,
		idelsp.IconCompilerEscape,
		idelsp.IconCompilerBounds,
		idelsp.IconCompilerNilcheck,
		idelsp.IconCompilerDefault,
	}
	for _, key := range iconKeys {
		name := string(key)
		icon, ok := icons[name]
		if !ok {
			continue
		}
		iconStr, ok := icon.(string)
		if !ok {
			c.errors[fmt.Sprintf("lsp.icons.%s", name)] = errors.New("expected a string")
			continue
		}
		ret[key] = iconStr
	}
	if icon, ok := icons["info"]; ok {
		iconStr, ok := icon.(string)
		if !ok {
			c.errors["lsp.icons.info"] = errors.New("expected a string")
		} else {
			ret[idelsp.IconDiagnosticInformation] = iconStr
		}
	}
	return ret
}

// lspDiagnosticsAttrs returns the highlight of each diagnostic severity. An
// entry of lsp.diagnostics_attrs that is not an attribute map is reported and
// skipped, so the other severities still apply.
func (c ideConfig) lspDiagnosticsAttrs() idelsp.AttrSet {
	ret := idelsp.DefaultAttrSet()
	lsp, ok := c.lsp()
	if !ok {
		return ret
	}
	attrs, err := lsp.GetConfig("diagnostics_attrs")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["lsp.diagnostics_attrs"] = err
		}
		return ret
	}

	severities := []struct {
		name     string
		severity semanticapi.DiagnosticSeverity
	}{
		{"error", semanticapi.DiagnosticSeverityError},
		{"warning", semanticapi.DiagnosticSeverityWarning},
		{"information", semanticapi.DiagnosticSeverityInformation},
		{"hint", semanticapi.DiagnosticSeverityHint},
	}
	for _, s := range severities {
		attr, err := config.GetAttributes(attrs, s.name)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors["lsp.diagnostics_attrs."+s.name] = err
			}
			continue
		}
		ret[s.severity] = attr
	}
	return ret
}

func (c ideConfig) notifications() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	return c.getConfig(config.MapConfig(c.cfg), "notifications")
}

func (c ideConfig) notificationsCharset(def component.FrameCharSet) (
	cs component.FrameCharSet,
) {
	cs = def
	cfg, ok := c.notifications()
	if !ok {
		return
	}
	cfgCs, err := tconfig.GetFrameCharset(cfg, "frame_charset", cs)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("notifications.%s", "frame_charset")] = err
		}
		return
	}
	cs = cfgCs
	return
}

func (c ideConfig) notificationsPadding(def int) (ret int) {
	ret = def
	cfg, ok := c.notifications()
	if !ok {
		return
	}
	i, err := cfg.GetInt("padding")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("notifications.%s", "padding")] = err
		}
		return
	}
	ret = i
	return
}

func (c ideConfig) notificationsProgressRunes(def notifications.ProgressRunes) (
	cs notifications.ProgressRunes,
) {
	cs = def
	cfg, ok := c.notifications()
	if !ok {
		return
	}
	cfgCs, err := getProgressRunes(cfg, cs)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("notifications.%s", "progress_format")] = err
		}
		return
	}
	cs = cfgCs

	return
}

func getProgressRunes(c config.Config, def notifications.ProgressRunes) (
	notifications.ProgressRunes, error,
) {
	cfg, err := c.GetConfig("progress_format")
	if err != nil {
		return def, err
	}

	ret := def
	r, err := cfg.GetRune("current")
	if err == nil {
		ret.Current = r
	}
	r, err = cfg.GetRune("remain")
	if err == nil {
		ret.Remain = r
	}
	r, err = cfg.GetRune("current_tip")
	if err == nil {
		ret.CurrentTip = r
	}
	r, err = cfg.GetRune("end")
	if err == nil {
		ret.End = r
	}
	r, err = cfg.GetRune("start")
	if err == nil {
		ret.Start = r
	}
	if err := tconfig.GetGraphics(cfg, "graphics", &ret.Graphics.Overlay,
		tconfig.GraphicsSlot{Key: "start", URI: &ret.Graphics.Start},
		tconfig.GraphicsSlot{Key: "current", URI: &ret.Graphics.Current},
		tconfig.GraphicsSlot{Key: "current_tip", URI: &ret.Graphics.CurrentTip},
		tconfig.GraphicsSlot{Key: "remain", URI: &ret.Graphics.Remain},
		tconfig.GraphicsSlot{Key: "end", URI: &ret.Graphics.End},
	); err != nil {
		return def, err
	}
	return ret, nil
}

func (c ideConfig) notificationsBool(key string, def bool) (ret bool) {
	ret = def
	cfg, ok := c.notifications()
	if !ok {
		return
	}
	cfgFrame, err := cfg.GetBool(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("notifications.%s", key)] = err
		}
		return
	}
	ret = cfgFrame
	return
}

func (c ideConfig) notificationsDuration(key string, def time.Duration) (ret time.Duration) {
	ret = def
	cfg, ok := c.notifications()
	if !ok {
		return
	}
	cfgDur, err := config.GetDuration(cfg, key, def)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("notifications.%s", key)] = err
		}
		return
	}
	ret = cfgDur
	return
}

func (c ideConfig) notificationsConfig() notifications.Config {
	ret := defaultNotificationsConfig()
	ret.Style = c.notificationsStyle()
	ret.AutoClose = c.notificationsDuration("auto_close", ret.AutoClose)
	return ret
}

// notificationsStyle reads the keys of notifications that
// notifications.Container.Restyle applies.
func (c ideConfig) notificationsStyle() notifications.Style {
	ret := defaultNotificationsConfig().Style
	ret.Attributes = c.getConfigAttr("notifications", "attr", ret.Attributes)
	ret.BackgroundAttributes = c.getConfigAttr("notifications", "background_attr", ret.BackgroundAttributes)
	ret.FrameCharSet = c.notificationsCharset(ret.FrameCharSet)
	ret.ProgressBar = c.notificationsBool("progress_bar", ret.ProgressBar)
	ret.ProgressRunes = c.notificationsProgressRunes(ret.ProgressRunes)
	ret.Padding = c.notificationsPadding(ret.Padding)
	setNotificationsColor(&ret)
	return ret
}

func setNotificationsColor(ret *notifications.Style) {
	ret.ColorInfo.Bg = ret.BackgroundAttributes.Bg
	ret.ColorSuccess.Bg = ret.BackgroundAttributes.Bg
	ret.ColorError.Bg = ret.BackgroundAttributes.Bg
	ret.ColorWarning.Bg = ret.BackgroundAttributes.Bg
	ret.ColorInfo.Fg = term.ColorSilver
	ret.ColorSuccess.Fg = term.ColorGreen
	ret.ColorError.Fg = term.ColorRed
	ret.ColorWarning.Fg = term.ColorYellow
	ret.ColorInfo.Attrs = ret.BackgroundAttributes.Attrs | term.AttrBold
	ret.ColorSuccess.Attrs = ret.BackgroundAttributes.Attrs | term.AttrBold
	ret.ColorError.Attrs = ret.BackgroundAttributes.Attrs | term.AttrBold
	ret.ColorWarning.Attrs = ret.BackgroundAttributes.Attrs | term.AttrBold
}

func (c ideConfig) focusTabAttr() term.Attributes {
	return c.getBrowserAttr("focus_tab_attr",
		browser.DefaultConfig().FocusTabAttr)
}

func (c ideConfig) nonFocusTabAttr() term.Attributes {
	return c.getBrowserAttr("non_focus_tab_attr",
		browser.DefaultConfig().NonFocusTabAttr)
}

func (c ideConfig) focusTabIconAttr() term.Attributes {
	return c.getBrowserAttr("focus_tab_icon_attr",
		browser.DefaultConfig().FocusTabIconAttr)
}

func (c ideConfig) nonFocusTabIconAttr() term.Attributes {
	return c.getBrowserAttr("non_focus_tab_icon_attr",
		browser.DefaultConfig().NonFocusTabIconAttr)
}

func (c ideConfig) highlightTabAttr() term.Attributes {
	return c.getBrowserAttr("focus_tab_highlight_attr",
		browser.DefaultConfig().FocusTabHighlightAttr)
}

func (c ideConfig) hoverTabAttr() term.Attributes {
	return c.getBrowserAttr("hover_tab_attr",
		browser.DefaultConfig().HoverTabAttr)
}

func (c ideConfig) highlightTabChar() rune {
	def := browser.DefaultConfig().FocusTabHighlightChar
	cfg, ok := c.browser()
	if !ok {
		return def
	}
	s, err := cfg.GetString("focus_tab_highlight_char")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.focus_tab_highlight_char"] = err
		}
		return def
	}
	// An explicitly empty string means: disable the highlight (no
	// rune is painted). Use the configured default only when the key
	// is absent — handled by ErrNotFound above.
	for _, r := range s {
		return r
	}
	return 0
}

func (c ideConfig) dirtyTabAttr() term.Attributes {
	return c.getBrowserAttr("dirty_tab_attr",
		text.DefaultConfig().DirtyTabAttr)
}

func (c ideConfig) icons() (ret text.IconSet) {
	ret = text.DefaultConfig().Icons
	b, ok := c.browser()
	if !ok {
		return
	}

	m, err := b.GetMap("icons")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.icons"] = err
		}
		return
	}

	if _, ok := m["default"]; ok {
		ret.Default = c.getSpecialIcon(m, "default")
	}
	if _, ok := m["directory"]; ok {
		ret.Directory = c.getSpecialIcon(m, "directory")
	}
	if _, ok := m["open_directory"]; ok {
		ret.OpenDirectory = c.getSpecialIcon(m, "open_directory")
	}
	if _, ok := m["terminal"]; ok {
		ret.Terminal = c.getSpecialIcon(m, "terminal")
	}
	if _, ok := m["console"]; ok {
		ret.Shell = c.getSpecialIcon(m, "console")
	}

	for k, v := range m {
		switch k {
		case "default", "directory", "open_directory", "terminal", "console":
			continue
		}
		vstr, ok := v.(string)
		if !ok {
			c.errors[fmt.Sprintf("browser.icons.%s", k)] =
				errors.New("expected a map of strings")
		} else if vstr != "" {
			ret.Extensions[k] = []rune(vstr)[0]
		}
	}
	return ret
}

// tabOverrideIcon reads browser.tab_override_icon and returns the
// first rune of the configured string. A zero rune means "no override":
// tabs keep the icons supplied by their callers.
func (c ideConfig) tabOverrideIcon() rune {
	cfg, ok := c.browser()
	if !ok {
		return 0
	}
	s, err := cfg.GetString("tab_override_icon")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.tab_override_icon"] = err
		}
		return 0
	}
	for _, r := range s {
		return r
	}
	return 0
}

func (c ideConfig) getSpecialIcon(m map[string]any, key string) (ret rune) {
	iconIfc, ok := m[key]
	if !ok {
		return
	}
	iconStr, ok := iconIfc.(string)
	if !ok {
		c.errors[fmt.Sprintf("browser.icons.%s", key)] =
			errors.New("expected a string")
	} else if iconStr != "" {
		ret = []rune(iconStr)[0]
	}
	return
}

func (c ideConfig) windowFrameCharset() (cs component.FrameCharSet) {
	return c.windowCharset("frame_charset", defaultWindowManagerConfig.FrameCharSet)
}

func (c ideConfig) windowScrollBarAttr() (attr term.Attributes) {
	return c.windowAttr("scroll_bar_attr", defaultWindowManagerConfig.ScrollBarAttr)
}

// windowScrollBarCharsets reads window_manager.scroll_bar_charset. Only
// older user configurations set scroll_bar_char and scroll_bar_hover_char,
// so they replace its middle_char and hover_middle_char, which the
// defaults set. outset is the cells left of the bar that its images
// cover.
func (c ideConfig) windowScrollBarCharsets() (
	cs, hover component.ScrollBarCharSet, outset int,
) {
	cs = defaultWindowManagerConfig.ScrollBarCharSet
	hover = defaultWindowManagerConfig.ScrollBarHoverCharSet
	outset = defaultWindowManagerConfig.ScrollBarOutset
	cfg, ok := c.windowManager()
	if !ok {
		return
	}
	defer func() {
		for _, legacy := range []struct {
			key string
			dst *rune
		}{
			{"scroll_bar_char", &cs.Middle},
			{"scroll_bar_hover_char", &hover.Middle},
		} {
			if r, err := cfg.GetRune(legacy.key); err == nil {
				*legacy.dst = r
			}
		}
	}()

	sub, err := cfg.GetConfig("scroll_bar_charset")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["window_manager.scroll_bar_charset"] = err
		}
		return
	}
	if !c.scrollBarCharsets(sub, "window_manager.scroll_bar_charset", &cs, &hover) {
		return
	}
	c.graphicsOutset(sub, "graphics", "window_manager.scroll_bar_charset",
		outsetSide{&outset, "left"},
	)
	return
}

// focusScrollBarCharsets reads window_manager.focus_scroll_bar_charset
// as windowScrollBarCharsets reads scroll_bar_charset, over cs and hover,
// which keep what it leaves out. ok reports whether it is set.
func (c ideConfig) focusScrollBarCharsets(cs, hover component.ScrollBarCharSet) (
	focus, focusHover component.ScrollBarCharSet, ok bool,
) {
	cfg, ok := c.windowManager()
	if !ok {
		return cs, hover, false
	}
	sub, err := cfg.GetConfig("focus_scroll_bar_charset")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["window_manager.focus_scroll_bar_charset"] = err
		}
		return cs, hover, false
	}
	c.scrollBarCharsets(sub, "window_manager.focus_scroll_bar_charset", &cs, &hover)
	return cs, hover, true
}

// scrollBarCharsets reads the runes and graphics of the scroll bar
// charset sub into cs and hover, reporting errors under name. It reports
// whether the graphics were valid.
func (c ideConfig) scrollBarCharsets(
	sub config.Config, name string, cs, hover *component.ScrollBarCharSet,
) bool {
	for _, f := range []struct {
		key string
		dst *rune
	}{
		{"top_char", &cs.Top},
		{"middle_char", &cs.Middle},
		{"bottom_char", &cs.Bottom},
		{"hover_top_char", &hover.Top},
		{"hover_middle_char", &hover.Middle},
		{"hover_bottom_char", &hover.Bottom},
	} {
		r, err := sub.GetRune(f.key)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors[name+"."+f.key] = err
			}
			continue
		}
		*f.dst = r
	}

	g, hg := cs.Graphics, hover.Graphics
	if err := tconfig.GetGraphics(sub, "graphics", &g.Overlay,
		tconfig.GraphicsSlot{Key: "top_char", URI: &g.Top},
		tconfig.GraphicsSlot{Key: "middle_char", URI: &g.Middle},
		tconfig.GraphicsSlot{Key: "bottom_char", URI: &g.Bottom},
		tconfig.GraphicsSlot{Key: "hover_top_char", URI: &hg.Top, State: imageuri.StateHovered},
		tconfig.GraphicsSlot{Key: "hover_middle_char", URI: &hg.Middle, State: imageuri.StateHovered},
		tconfig.GraphicsSlot{Key: "hover_bottom_char", URI: &hg.Bottom, State: imageuri.StateHovered},
	); err != nil {
		c.errors[name] = err
		return false
	}
	hg.Overlay = g.Overlay
	cs.Graphics, hover.Graphics = g, hg
	return true
}

// backgroundFits are the fits of window_manager.background_graphics.
var backgroundFits = map[string]term.ImageFit{
	"fill": term.ImageFitFill,
	"tile": term.ImageFitTile,
}

// windowBackground reads window_manager's prefix+"background_attr" and
// prefix+"background_graphics" over def, which keeps what they leave
// out: an attribute's default colour, a graphics slot or fit. An empty
// URI clears a slot. Attributes other than fg and bg are ignored. ok
// reports whether either key is set.
func (c ideConfig) windowBackground(prefix string, def tcomponent.WindowBackground) (
	bg tcomponent.WindowBackground, ok bool,
) {
	bg = def
	cfg, found := c.windowManager()
	if !found {
		return bg, false
	}
	attrKey, graphicsKey := prefix+"background_attr", prefix+"background_graphics"
	switch attr, err := config.GetAttributes(cfg, attrKey); {
	case errors.Is(err, config.ErrNotFound):
	case err != nil:
		c.errors["window_manager."+attrKey] = err
	default:
		ok = true
		if attr.Fg != term.ColorDefault {
			bg.Attr.Fg = attr.Fg
		}
		if attr.Bg != term.ColorDefault {
			bg.Attr.Bg = attr.Bg
		}
	}
	bg.Attr = term.Attributes{Fg: bg.Attr.Fg, Bg: bg.Attr.Bg}

	sub, err := cfg.GetConfig(graphicsKey)
	if err != nil {
		if !errors.Is(err, config.ErrNotFound) {
			c.errors["window_manager."+graphicsKey] = err
		}
		return bg, ok
	}
	ok = true
	g := &bg.Graphics
	if err := tconfig.GetGraphics(cfg, graphicsKey, nil,
		tconfig.GraphicsSlot{Key: "topleft", URI: &g.TopLeft},
		tconfig.GraphicsSlot{Key: "topright", URI: &g.TopRight},
		tconfig.GraphicsSlot{Key: "bottomleft", URI: &g.BottomLeft},
		tconfig.GraphicsSlot{Key: "bottomright", URI: &g.BottomRight},
		tconfig.GraphicsSlot{Key: "horizontaltop", URI: &g.HorizontalTop},
		tconfig.GraphicsSlot{Key: "horizontalbottom", URI: &g.HorizontalBottom},
		tconfig.GraphicsSlot{Key: "verticalleft", URI: &g.VerticalLeft},
		tconfig.GraphicsSlot{Key: "verticalright", URI: &g.VerticalRight},
		tconfig.GraphicsSlot{Key: "center", URI: &g.Center},
	); err != nil {
		c.errors["window_manager."+graphicsKey] = err
	}
	name, err := sub.GetString("fit")
	switch {
	case errors.Is(err, config.ErrNotFound):
	case err != nil:
		c.errors["window_manager."+graphicsKey+".fit"] = err
	default:
		fit, known := backgroundFits[name]
		if !known {
			c.errors["window_manager."+graphicsKey+".fit"] = fmt.Errorf(
				`expected "fill" or "tile", got %q`, name)
			break
		}
		g.Fit = fit
	}
	return bg, ok
}

func (c ideConfig) windowNoMaxSize() (ret bool) {
	ret = true
	cfg, ok := c.windowManager()
	if !ok {
		return
	}
	val, err := cfg.GetBool("no_max_size")
	if err == nil {
		ret = val
	}
	return
}

func (c ideConfig) windowBar() bool {
	return c.windowManagerBool("window_bar", defaultWindowManagerConfig.WindowBar)
}

func (c ideConfig) windowBarCharset() (cs tcomponent.WindowBarCharSet) {
	cs, _ = c.windowBarCharsetWithDefault("window_bar_charset", defaultWindowManagerConfig.WindowBarCharSet)
	return
}

func (c ideConfig) windowBarCharsetWithDefault(key string, def tcomponent.WindowBarCharSet) (cs tcomponent.WindowBarCharSet, valid bool) {
	cs = def
	cfg, ok := c.windowManager()
	if !ok {
		return
	}
	name := "window_manager." + key
	sub, err := cfg.GetConfig(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[name] = err
		}
		return
	}
	valid = true
	fields := []struct {
		key string
		dst *rune
	}{
		{"left", &cs.Left},
		{"horizontal", &cs.Horizontal},
		{"right", &cs.Right},
	}
	for _, f := range fields {
		r, err := sub.GetRune(f.key)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors[name+"."+f.key] = err
				valid = false
			}
			continue
		}
		*f.dst = r
	}
	g := cs.Graphics
	if err := tconfig.GetGraphics(sub, "graphics", &g.Overlay,
		tconfig.GraphicsSlot{Key: "left", URI: &g.Left},
		tconfig.GraphicsSlot{Key: "horizontal", URI: &g.Horizontal},
		tconfig.GraphicsSlot{Key: "right", URI: &g.Right},
	); err != nil {
		c.errors[name] = err
		valid = false
		return
	}
	c.graphicsOutset(sub, "graphics", name,
		outsetSide{&g.Outset.Top, "top"},
		outsetSide{&g.Outset.Bottom, "bottom"},
		outsetSide{&g.Outset.Sides, "sides"},
		outsetSide{&g.Outset.Inward, "inward"},
		outsetSide{&g.Outset.HorizontalTop, "horizontal_top"},
	)
	c.cellSides(sub, "graphics", name, outsetSide{&g.CornerWidth, "corner_width"})
	cs.Graphics = g
	for errorKey := range c.errors {
		if strings.HasPrefix(errorKey, name+".graphics.outset") ||
			errorKey == name+".graphics.corner_width" {
			valid = false
		}
	}
	return
}

// outsetSide is a side of a table of cells, such as a graphics outset,
// read from key into dst.
type outsetSide struct {
	dst *int
	key string
}

// graphicsOutset reads into sides the "outset" table of cfg's table
// graphics, reporting its errors under name. Each side is a number of
// cells, 0 or more; an invalid one is left as it is.
func (c ideConfig) graphicsOutset(
	cfg config.Config, graphics, name string, sides ...outsetSide,
) {
	g, err := cfg.GetConfig(graphics)
	if err != nil {
		return
	}
	c.cellSides(g, "outset", name+"."+graphics, sides...)
}

// cellSides reads into sides the table key of cfg, reporting its errors
// under name. Each side is a number of cells, 0 or more; an invalid one
// is left as it is.
func (c ideConfig) cellSides(cfg config.Config, key, name string, sides ...outsetSide) {
	t, err := cfg.GetConfig(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[name+"."+key] = err
		}
		return
	}
	for _, s := range sides {
		n, err := t.GetInt(s.key)
		errKey := name + "." + key + "." + s.key
		switch {
		case errors.Is(err, config.ErrNotFound):
		case err != nil:
			c.errors[errKey] = err
		case n < 0:
			c.errors[errKey] = fmt.Errorf("expected 0 or more cells, got %d", n)
		default:
			*s.dst = n
		}
	}
}

// windowCloseIcon reads window_manager.close_icon and returns the
// first rune of the configured string. An empty string disables the
// close icon.
func (c ideConfig) windowCloseIcon() rune {
	cfg, ok := c.windowManager()
	if !ok {
		return defaultWindowManagerConfig.CloseIcon
	}
	s, err := cfg.GetString("close_icon")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["window_manager.close_icon"] = err
		}
		return defaultWindowManagerConfig.CloseIcon
	}
	for _, r := range s {
		return r
	}
	return 0
}

func (c ideConfig) windowCloseIconAttr() term.Attributes {
	return c.windowAttr("close_icon_attr", defaultWindowManagerConfig.CloseIconAttr)
}

func (c ideConfig) windowCharset(key string, def component.FrameCharSet) (
	cs component.FrameCharSet,
) {
	cs = def
	cfg, ok := c.windowManager()
	if !ok {
		return
	}
	cfgCs, err := tconfig.GetFrameCharset(cfg, key, cs)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("window_manager.%s", key)] = err
		}
		return
	}
	cs = cfgCs
	return
}

func (c ideConfig) optionalWindowCharset(key string, def component.FrameCharSet) *component.FrameCharSet {
	cfg, ok := c.windowManager()
	if !ok {
		return nil
	}
	cs, err := tconfig.GetFrameCharset(cfg, key, def)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["window_manager."+key] = err
		}
		return nil
	}
	return &cs
}

func (c ideConfig) windowManagerBool(key string, def bool) (frame bool) {
	frame = def
	cfg, ok := c.windowManager()
	if !ok {
		return
	}
	cfgFrame, err := cfg.GetBool(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("window_manager.%s", key)] = err
		}
		return
	}
	frame = cfgFrame
	return
}

func (c ideConfig) frame() (frame bool) {
	return c.windowManagerBool("frame", defaultWindowManagerConfig.Frame)
}

func (c ideConfig) dim() (dim, bw bool) {
	dim = defaultWindowManagerConfig.Dim
	cfg, ok := c.windowManager()
	if !ok {
		return
	}
	if b, err := cfg.GetBool("dim"); err == nil {
		return b, false
	}
	s, err := cfg.GetString("dim")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["window_manager.dim"] = err
		}
		return
	}
	switch s {
	case "b&w", "bw":
		return true, true
	default:
		c.errors["window_manager.dim"] = errors.New(
			"expected true, false, or 'b&w'")
		return
	}
}

func (c ideConfig) frameUnion() (ret bool) {
	ret = c.frame()
	cfg, ok := c.browser()
	if !ok {
		return
	}

	unionFrames, err := cfg.GetBool("union_frames")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.union_frames"] = err
		}
	} else {
		ret = unionFrames
	}
	return
}

func (c ideConfig) frameUnionCharset() (cs component.FrameUnionCharSet) {
	cs = component.DefaultFrameUnionCharSet()
	cs.FrameCharSet = c.windowFrameCharset()
	cfg, ok := c.browser()
	if !ok {
		return
	}

	cfg, err := cfg.GetConfig("frameunion_charset")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.frameunion_charset"] = err
		}
		return
	}

	left, err := cfg.GetRune("left")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.frameunion_charset.left"] = err
		}
	} else {
		cs.Left = left
	}

	right, err := cfg.GetRune("right")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.frameunion_charset.right"] = err
		}
	} else {
		cs.Right = right
	}

	top, err := cfg.GetRune("top")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.frameunion_charset.top"] = err
		}
	} else {
		cs.Top = top
	}

	bottom, err := cfg.GetRune("bottom")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.frameunion_charset.bottom"] = err
		}
	} else {
		cs.Bottom = bottom
	}

	return
}

func (c ideConfig) windowManagerConfig() handler.WindowManagerConfig {
	dim, bw := c.dim()
	scrollBar, scrollBarHover, scrollBarOutset := c.windowScrollBarCharsets()
	ret := handler.WindowManagerConfig{
		Dim:                   dim,
		BW:                    bw,
		FocusFrameAttr:        c.windowFocusFrameAttr(),
		ScrollBarHoverCharSet: scrollBarHover,
		WindowManagerConfig: tcomponent.WindowManagerConfig{
			NoMaxSize:        c.windowNoMaxSize(),
			Frame:            c.frame(),
			FrameAttr:        c.windowFrameAttr(),
			FrameCharSet:     c.windowFrameCharset(),
			ScrollBarAttr:    c.windowScrollBarAttr(),
			ScrollBarCharSet: scrollBar,
			ScrollBarOutset:  scrollBarOutset,
			WindowBar:        c.windowBar(),
			WindowBarCharSet: c.windowBarCharset(),
			CloseIcon:        c.windowCloseIcon(),
			CloseIconAttr:    c.windowCloseIconAttr(),
		},
	}
	ret.FloatingFrameCharSet = c.optionalWindowCharset("floating_frame_charset", ret.FrameCharSet)
	ret.Background, _ = c.windowBackground("", tcomponent.WindowBackground{})
	c.focusWindowManagerConfig(&ret)
	ret.FrameGraphicsImages = c.images
	return ret
}

// focusWindowManagerConfig reads into ret, which holds the styles of
// windows without the focus, those of focused windows: the focus_ tables
// of window_manager over what they inherit. Every shader of them, those
// inherited included, is told imageuri.StateFocused, and so a table left
// out whose base names a shader is that base, told so, rather than the
// table's default. focus_frame_charset, which inherits nothing and which
// the defaults set for its runes, takes the graphics of frame_charset,
// told so, when it sets none and those name a shader.
func (c ideConfig) focusWindowManagerConfig(ret *handler.WindowManagerConfig) {
	fc := c.focusedWindowManager()
	ret.FocusFrameCharSet = defaultWindowManagerConfig.FocusFrameCharSet
	if cs := fc.optionalWindowCharset("focus_frame_charset", ret.FocusFrameCharSet); cs != nil {
		ret.FocusFrameCharSet = *cs
	}
	if frame := fc.windowFrameCharset(); frame.Graphics != ret.FrameCharSet.Graphics &&
		!c.windowManagerTableHas("focus_frame_charset", "graphics") {
		ret.FocusFrameCharSet.Graphics = frame.Graphics
	}
	ret.FocusFloatingFrameCharSet = fc.optionalWindowCharset("focus_floating_frame_charset", ret.FocusFrameCharSet)

	bar := fc.windowBarCharset()
	if cs, ok := fc.windowBarCharsetWithDefault("focus_window_bar_charset", bar); ok {
		ret.FocusWindowBarCharSet = &cs
	} else if bar != ret.WindowBarCharSet {
		ret.FocusWindowBarCharSet = &bar
	}

	bg, _ := fc.windowBackground("", tcomponent.WindowBackground{})
	if focus, ok := fc.windowBackground("focus_", bg); ok {
		ret.FocusBackground = &focus
	} else if bg != ret.Background {
		ret.FocusBackground = &bg
	}

	scrollBar, scrollBarHover, _ := fc.windowScrollBarCharsets()
	if cs, hover, ok := fc.focusScrollBarCharsets(scrollBar, scrollBarHover); ok {
		ret.FocusScrollBarCharSet, ret.FocusScrollBarHoverCharSet = &cs, &hover
	} else if scrollBar != ret.ScrollBarCharSet || scrollBarHover != ret.ScrollBarHoverCharSet {
		ret.FocusScrollBarCharSet, ret.FocusScrollBarHoverCharSet = &scrollBar, &scrollBarHover
	}
}

// focusedWindowManager returns c with every shader of window_manager
// told imageuri.StateFocused (see tconfig.WithState), or c itself when
// it names none.
func (c ideConfig) focusedWindowManager() ideConfig {
	b, _ := c.cfg["browser"].(map[string]any)
	wm, ok := b["window_manager"].(map[string]any)
	if !ok {
		return c
	}
	focused, named := tconfig.WithState(config.MapConfig(wm), imageuri.StateFocused)
	if !named {
		return c
	}
	fwm := make(map[string]any, len(wm))
	focused.Iterate(func(k string, v any) { fwm[k] = v })
	fb := maps.Clone(b)
	fb["window_manager"] = fwm
	c.cfg = maps.Clone(c.cfg)
	c.cfg["browser"] = fb
	return c
}

// windowManagerTableHas reports whether the table window_manager.key sets
// sub.
func (c ideConfig) windowManagerTableHas(key, sub string) bool {
	cfg, ok := c.windowManager()
	if !ok {
		return false
	}
	table, err := cfg.GetConfig(key)
	return err == nil && hasAnyKey(table, sub)
}

func (c ideConfig) browser() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	return c.getConfig(config.MapConfig(c.cfg), "browser")
}

func (c ideConfig) editor() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	return c.getConfig(config.MapConfig(c.cfg), "editor")
}

func (c ideConfig) updates() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	return c.getConfig(config.MapConfig(c.cfg), "updates")
}

func (c ideConfig) updatesAutoInstall() bool {
	cfg, ok := c.updates()
	if !ok {
		return false
	}
	enabled, err := cfg.GetBool("auto_install")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["updates.auto_install"] = err
		}
		return false
	}
	return enabled
}

func (c ideConfig) authorizer() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	return c.getConfig(config.MapConfig(c.cfg), "authorizer")
}

func (c ideConfig) authorizerAutoAuthorizeExtensions() bool {
	return c.authorizerAutoAuthorize("auto_authorize_extensions", true)
}

// authorizerMode returns authorizer.mode, authorizerModeModel when it is
// missing. A malformed or unknown value is authorizerModePrompt, which
// asks the user, and so is any value while the removed
// auto_authorize_commands is still set: whatever it asked for, the user
// has not chosen a mode yet.
func (c ideConfig) authorizerMode() string {
	cfg, ok := c.authorizer()
	if !ok {
		return authorizerModeModel
	}
	removed := false
	cfg.Iterate(func(k string, _ any) { removed = removed || k == "auto_authorize_commands" })
	if removed {
		c.errors["authorizer.auto_authorize_commands"] = errors.New(
			"authorizer.auto_authorize_commands was removed, and Rune asks about every command until " +
				"you delete it; set authorizer.mode to model, prompt or off instead")
		return authorizerModePrompt
	}
	mode, err := cfg.GetString("mode")
	switch {
	case err == config.ErrNotFound:
		return authorizerModeModel
	case err == nil && (mode == authorizerModePrompt || mode == authorizerModeModel || mode == authorizerModeOff):
		return mode
	case err == nil:
		err = fmt.Errorf("unknown authorizer mode %q; use %s, %s or %s",
			mode, authorizerModePrompt, authorizerModeModel, authorizerModeOff)
	default:
		err = fmt.Errorf("%w; use %s, %s or %s",
			err, authorizerModePrompt, authorizerModeModel, authorizerModeOff)
	}
	c.errors["authorizer.mode"] = err
	return authorizerModePrompt
}

func (c ideConfig) authorizerAutoAuthorizeVerified() bool {
	return c.authorizerAutoAuthorize("auto_authorize_verified", true)
}

func (c ideConfig) authorizerAutoAuthorize(key string, defaultValue bool) bool {
	cfg, ok := c.authorizer()
	if !ok {
		return defaultValue
	}
	enabled, err := cfg.GetBool(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["authorizer."+key] = err
			return false
		}
		return defaultValue
	}
	return enabled
}

func (c ideConfig) telemetry() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	return c.getConfig(config.MapConfig(c.cfg), "telemetry")
}

// telemetryEnabled reports whether usage telemetry may be sent. A malformed
// value disables telemetry: the user's intent is unreadable, so the quiet
// option is the safe one.
func (c ideConfig) telemetryEnabled() bool {
	cfg, ok := c.telemetry()
	if !ok {
		return true
	}
	enabled, err := cfg.GetBool("enabled")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["telemetry.enabled"] = err
			return false
		}
		return true
	}
	return enabled
}

// vim returns the vim editor's settings. Loading folds the section's older
// editor.modal spelling into it; see foldVimSection.
func (c ideConfig) vim() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	b, ok := c.editor()
	if !ok {
		return nil, false
	}
	return c.getConfig(b, editorSectionVim)
}

func (c ideConfig) standard() (config.Config, string, bool) {
	if c.cfg == nil {
		return nil, "", false
	}
	b, ok := c.editor()
	if !ok {
		return nil, "", false
	}
	cfg, err := b.GetConfig("standard")
	if err == nil {
		return cfg, "editor.standard", true
	}
	if err != config.ErrNotFound {
		c.errors["editor.standard"] = err
		return nil, "editor.standard", false
	}
	return nil, "", false
}

func (c ideConfig) emacs() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	b, ok := c.editor()
	if !ok {
		return nil, false
	}
	return c.getConfig(b, "emacs")
}

// helix returns the `editor.helix` configuration block, if any.
func (c ideConfig) helix() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	b, ok := c.editor()
	if !ok {
		return nil, false
	}
	return c.getConfig(b, "helix")
}

// exo returns the `editor.exo` configuration block, if any.
func (c ideConfig) exo() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	b, ok := c.editor()
	if !ok {
		return nil, false
	}
	return c.getConfig(b, "exo")
}

// exoCommand returns the argv template for the external editor.
func (c ideConfig) exoCommand() string {
	cfg, ok := c.exo()
	if !ok {
		return ""
	}
	s, err := cfg.GetString("command")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.exo.command"] = err
		}
		return ""
	}
	return s
}

// exoGoto returns the Rune key sequence template used to position the
// external editor's cursor. Empty when unset or invalid.
func (c ideConfig) exoGoto() string {
	cfg, ok := c.exo()
	if !ok {
		return ""
	}
	s, err := cfg.GetString("goto")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.exo.goto"] = err
		}
		return ""
	}
	return s
}

// exoQuit returns the Rune key sequence sent to the external editor
// before the PTY is torn down. Empty when unset or invalid.
func (c ideConfig) exoQuit() string {
	cfg, ok := c.exo()
	if !ok {
		return ""
	}
	s, err := cfg.GetString("quit")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.exo.quit"] = err
		}
		return ""
	}
	return s
}

// exoFallback returns the Rune-native fallback editor used by the
// exofallback router for URIs that exo cannot serve (e.g.
// memory://). Valid values are "vim", "helix", "standard", or "emacs"
// ("modal" and "modeless" are accepted as deprecated aliases for "vim"
// and "standard"); defaults to "standard".
func (c ideConfig) exoFallback() string {
	cfg, ok := c.exo()
	if !ok {
		return editorFallbackStandard
	}
	s, err := cfg.GetString("fallback")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.exo.fallback"] = err
		}
		return editorFallbackStandard
	}
	if canonical, ok := normalizeEditorFallback(s); ok {
		return canonical
	}
	return editorFallbackStandard
}

// normalizeEditorFallback resolves a raw editor.exo.fallback value to a
// canonical fallback ("vim", "helix", "standard", or "emacs"), mapping
// the deprecated "modal" and "modeless" aliases to "vim" and "standard".
// ok is false for an unrecognised value. This is the single place the
// deprecated aliases are understood so no other file needs to know about
// them.
func normalizeEditorFallback(raw string) (canonical string, ok bool) {
	switch raw {
	case editorFallbackModal, editorFallbackVim:
		return editorFallbackVim, true
	case editorFallbackHelix:
		return editorFallbackHelix, true
	case editorFallbackModeless, editorFallbackStandard:
		return editorFallbackStandard, true
	case editorFallbackEmacs:
		return editorFallbackEmacs, true
	}
	return "", false
}

// modalEditorMode reports whether a resolved editor mode drives a modal
// grammar. The console input line, the terminal keymap and the ex
// command layer all key off this rather than off "vim" alone, so
// helix gets the same treatment as vim.
func modalEditorMode(mode string) bool {
	return mode == editorModeVim || mode == editorModeHelix
}

// exoExperimentalHighlights reports whether Rune should overlay its
// location-list attributes (syntax, diagnostics, debugger variables)
// on top of the external editor's rendered output. Defaults to true
// so users opt out rather than in; an unparseable value also yields
// the default while recording the error.
func (c ideConfig) exoExperimentalHighlights() bool {
	cfg, ok := c.exo()
	if !ok {
		return true
	}
	enabled, err := cfg.GetBool("experimental_highlights")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.exo.experimental_highlights"] = err
		}
		return true
	}
	return enabled
}

func (c ideConfig) editorMode() (ret string) {
	ret = editorModeVim
	if c.cfg == nil {
		return
	}
	e, ok := c.editor()
	if !ok {
		return
	}
	mode, err := e.GetString("mode")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.mode"] = err
		}
		return
	}
	switch mode {
	case editorModeModal, editorModeVim:
		ret = editorModeVim
	case editorModeModeless, editorModeStandard:
		ret = editorModeStandard
	case editorModeHelix, editorModeEmacs, editorModeExo:
		ret = mode
	}
	return
}

// EditorMode resolves the canonical editor mode from cfg. The deprecated
// "modal" and "modeless" modes map to "vim" and "standard", and a missing,
// unreadable or unknown editor.mode defaults to "vim".
func EditorMode(cfg config.Config) string {
	var raw map[string]any
	if editor, err := cfg.GetMap("editor"); err == nil {
		raw = map[string]any{"editor": editor}
	}
	c := ideConfig{cfg: raw, errors: map[string]error{}}
	return c.editorMode()
}

// TelemetryEnabled resolves telemetry.enabled from cfg. A missing section or
// key enables telemetry; a malformed value disables it.
func TelemetryEnabled(cfg config.Config) bool {
	var raw map[string]any
	if telemetry, err := cfg.GetMap("telemetry"); err == nil {
		raw = map[string]any{"telemetry": telemetry}
	}
	c := ideConfig{cfg: raw, errors: map[string]error{}}
	return c.telemetryEnabled()
}

// HostTerminalConfig resolves from cfg what the terminals other
// machines open on this one run: terminal.shell and terminal.max_lines,
// as this machine's own terminals are configured. Nothing of a display
// is read: those terminals are shown on the other machine.
func HostTerminalConfig(cfg config.Config) vte.Config {
	var raw map[string]any
	if terminal, err := cfg.GetMap("terminal"); err == nil {
		raw = map[string]any{"terminal": terminal}
	}
	c := ideConfig{cfg: raw, errors: map[string]error{}}
	ret := vte.DefaultConfig()
	ret.CommandAndArgs = c.terminalShell()
	ret.MaxLines = c.terminalMaxLines()
	return ret
}

// pkgEditorMode returns the editor mode exposed to package config.star
// scripts. exo substitutes the configured exo.fallback so packages get a
// concrete built-in editor mode instead of the meta value "exo".
func (c ideConfig) pkgEditorMode() string {
	mode := c.editorMode()
	if mode == editorModeExo {
		return c.exoFallback()
	}
	return mode
}

func (c ideConfig) editorRuler() (ruler int) {
	ruler = 90
	cfg, ok := c.editor()
	if !ok {
		return
	}
	value, err := cfg.GetInt("ruler")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.ruler"] = err
		}
		return
	}
	ruler = value
	return
}

func (c ideConfig) editorAutoPair() bool {
	cfg, ok := c.editor()
	if !ok {
		return false
	}
	enabled, err := cfg.GetBool("auto_pair")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.auto_pair"] = err
		}
		return false
	}
	return enabled
}

func (c ideConfig) editorAutoSave() bool {
	cfg, ok := c.editor()
	if !ok {
		return false
	}
	enabled, err := cfg.GetBool("auto_save")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.auto_save"] = err
		}
		return false
	}
	return enabled
}

func (c ideConfig) vimResultAttr() (attr term.Attributes) {
	attr = term.Attributes{Bg: term.ColorYellow, Fg: term.ColorBlack}
	cfg, ok := c.vim()
	if !ok {
		return
	}
	attr, err := config.GetAttributes(cfg, "search_attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.vim.search_attr"] = err
		}
	}
	return attr
}

func (c ideConfig) vimAttr() (attr term.Attributes) {
	cfg, ok := c.vim()
	if !ok {
		return
	}
	attr, err := config.GetAttributes(cfg, "attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.vim.attr"] = err
		}
	}
	return attr
}

func (c ideConfig) vimMessageBarLayout() handler.LessMessageLayout {
	cfg, ok := c.vim()
	if !ok {
		return handler.DefaultLessMessageLayout()
	}
	return c.messageBarLayout(cfg, "editor.vim")
}

func (c ideConfig) vimMessageBarAttr() term.Attributes {
	cfg, ok := c.vim()
	if !ok {
		return term.Attributes{}
	}
	return c.messageBarAttr(cfg, "editor.vim")
}

func (c ideConfig) helixResultAttr() (attr term.Attributes) {
	attr = term.Attributes{Bg: term.ColorYellow, Fg: term.ColorBlack}
	cfg, ok := c.helix()
	if !ok {
		return
	}
	attr, err := config.GetAttributes(cfg, "search_attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.helix.search_attr"] = err
		}
	}
	return attr
}

func (c ideConfig) helixAttr() (attr term.Attributes) {
	cfg, ok := c.helix()
	if !ok {
		return
	}
	attr, err := config.GetAttributes(cfg, "attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.helix.attr"] = err
		}
	}
	return attr
}

func (c ideConfig) helixMessageBarLayout() handler.LessMessageLayout {
	cfg, ok := c.helix()
	if !ok {
		return handler.DefaultLessMessageLayout()
	}
	return c.messageBarLayout(cfg, "editor.helix")
}

func (c ideConfig) helixMessageBarAttr() term.Attributes {
	cfg, ok := c.helix()
	if !ok {
		return term.Attributes{}
	}
	return c.messageBarAttr(cfg, "editor.helix")
}

func (c ideConfig) initialFolds() bool {
	cfg, ok := c.editor()
	if !ok {
		return false
	}
	enabled, err := cfg.GetBool("initial_folds")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.initial_folds"] = err
		}
	}
	return enabled
}

func (c ideConfig) auxiliaryBar() (config.Config, bool) {
	cfg, ok := c.editor()
	if !ok {
		return nil, false
	}
	cfg, err := cfg.GetConfig("aux_bar")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.aux_bar"] = err
		}
		return nil, false
	}
	return cfg, true
}

func (c ideConfig) statusBar() (config.Config, bool) {
	cfg, ok := c.editor()
	if !ok {
		return nil, false
	}
	cfg, err := cfg.GetConfig("status_bar")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.status_bar"] = err
		}
		return nil, false
	}
	return cfg, true
}

// fileExplorer returns the editor.file_explorer config block, if any.
// Settings nested here tune the :fexplorer UI (indent guide color,
// future knobs) without affecting the code editor itself.
func (c ideConfig) fileExplorer() (config.Config, bool) {
	cfg, ok := c.editor()
	if !ok {
		return nil, false
	}
	cfg, err := cfg.GetConfig("file_explorer")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.file_explorer"] = err
		}
		return nil, false
	}
	return cfg, true
}

// fileExplorerIndentAttr returns the attributes used to render the
// indent guide runes drawn at the start of every depth level in the
// file explorer. Defaults to a gray foreground so the guides recede
// visually behind file names.
func (c ideConfig) fileExplorerIndentAttr() term.Attributes {
	def := term.Attributes{Fg: term.ColorGray}
	cfg, ok := c.fileExplorer()
	if !ok {
		return def
	}
	attrs, err := config.GetAttributes(cfg, "indent_attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.file_explorer.indent_attr"] = err
		}
		return def
	}
	return attrs
}

// fileExplorerIconAttr returns the attributes used to render the
// per-row icon glyph (directory, default file, per-extension
// override) in the file explorer. Defaults to a gray foreground so
// the icons recede visually behind file names.
func (c ideConfig) fileExplorerIconAttr() term.Attributes {
	def := term.Attributes{Fg: term.ColorGray}
	cfg, ok := c.fileExplorer()
	if !ok {
		return def
	}
	attrs, err := config.GetAttributes(cfg, "icon_attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.file_explorer.icon_attr"] = err
		}
		return def
	}
	return attrs
}

// fileExplorerReadOnly reports whether the :fexplorer split refuses
// buffer edits and writes. Defaults to false so the oil.nvim-style
// editing flow stays on unless the user opts out.
func (c ideConfig) fileExplorerReadOnly() bool {
	cfg, ok := c.fileExplorer()
	if !ok {
		return false
	}
	enabled, err := cfg.GetBool("read_only")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.file_explorer.read_only"] = err
		}
		return false
	}
	return enabled
}

// fileExplorerEditKey returns the key that leaves the explorer's
// read-only mode. Defaults to <shift-esc>: a bare <esc> is
// load-bearing in every editor mode, so the shifted variant carries
// this instead.
func (c ideConfig) fileExplorerEditKey() term.KeyComb {
	def := term.KeyComb{Key: term.KeyEsc, Mod: term.ModShift}
	cfg, ok := c.fileExplorer()
	if !ok {
		return def
	}
	spec, err := cfg.GetString("edit_key")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.file_explorer.edit_key"] = err
		}
		return def
	}
	keys, err := term.ParseKeys(spec)
	if err != nil {
		c.errors["editor.file_explorer.edit_key"] = err
		return def
	}
	if len(keys) != 1 {
		c.errors["editor.file_explorer.edit_key"] = fmt.Errorf(
			"expected a single key combination, got %d", len(keys))
		return def
	}
	return c.metaKey().Apply(keys[0])
}

// fileExplorerMinWidth returns the width the explorer reports when
// the tree renders nothing. Dimensions are derived from the rendered
// buffer, so an empty workspace (or one whose entries are all
// ignored) would otherwise collapse the split to a two-cell sliver:
// invisible, and impossible to type the first entry into.
func (c ideConfig) fileExplorerMinWidth() int {
	const def = 24
	cfg, ok := c.fileExplorer()
	if !ok {
		return def
	}
	width, err := cfg.GetInt("min_width")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.file_explorer.min_width"] = err
		}
		return def
	}
	return width
}

// fileExplorerHint reports whether the explorer draws the bottom row
// naming the next action available in the current mode.
func (c ideConfig) fileExplorerHint() bool {
	cfg, ok := c.fileExplorer()
	if !ok {
		return true
	}
	enabled, err := cfg.GetBool("hint")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.file_explorer.hint"] = err
		}
		return true
	}
	return enabled
}

// fileExplorerHintAttr returns the attributes used to render the
// explorer's hint row. Defaults to a gray foreground only, so the row
// recedes instead of reading as another status bar.
func (c ideConfig) fileExplorerHintAttr() term.Attributes {
	def := term.Attributes{Fg: term.ColorGray}
	cfg, ok := c.fileExplorer()
	if !ok {
		return def
	}
	attrs, err := config.GetAttributes(cfg, "hint_attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.file_explorer.hint_attr"] = err
		}
		return def
	}
	return attrs
}

// diffview returns the configuration of the diffview command, as
// idediff.ParseConfig reads it, and reports its invalid settings.
func (c ideConfig) diffview() idediff.Config {
	ret, errs := idediff.ParseConfig(config.MapConfig(c.cfg))
	maps.Copy(c.errors, errs)
	return ret
}

// eofHatch returns the stripes editors draw over the rows past the end of
// a file, from editor.eof_hatch: color takes named or hex colors, and
// period is the distance between stripes in line heights. A setting left
// out or invalid keeps its default.
func (c ideConfig) eofHatch() tcomponent.HatchStyle {
	style := tcomponent.HatchStyle{
		Color: tcomponent.DefaultHatchColor, Period: tcomponent.DefaultHatchPeriod,
	}
	cfg, ok := c.editor()
	if !ok {
		return style
	}
	cfg, err := cfg.GetConfig("eof_hatch")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.eof_hatch"] = err
		}
		return style
	}
	if col, err := cfg.GetColor("color"); err == nil {
		style.Color = col
	} else if err != config.ErrNotFound {
		c.errors["editor.eof_hatch.color"] = err
	}
	period, err := cfg.GetFloat("period")
	switch {
	case err == config.ErrNotFound:
	case err != nil:
		c.errors["editor.eof_hatch.period"] = err
	case period <= 0:
		c.errors["editor.eof_hatch.period"] = fmt.Errorf("must be positive, got %v", period)
	default:
		style.Period = period
	}
	return style
}

func (c ideConfig) auxiliaryBarEnabled() bool {
	cfg, ok := c.auxiliaryBar()
	if !ok {
		return false
	}
	enabled, err := cfg.GetBool("enabled")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.aux_bar.enabled"] = err
		}
	}
	return enabled
}

func (c ideConfig) statusBarEnabled() bool {
	cfg, ok := c.statusBar()
	if !ok {
		return true
	}
	enabled, err := cfg.GetBool("enabled")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.status_bar.enabled"] = err
		}
		return true
	}
	return enabled
}

func (c ideConfig) auxiliaryBarConfig(
	pub text.EventPublisher, svc vctrl.Service,
) text.AuxBarConfig {
	auxBarLinesEnabled, auxBarLinesAbsolute := c.auxiliaryBarLines()
	return text.AuxBarConfig{
		GitEnabled:          c.auxiliaryBarGit(),
		LinesEnabled:        auxBarLinesEnabled,
		FoldsEnabled:        c.auxiliaryBarFolds(),
		AbsoluteLines:       auxBarLinesAbsolute,
		HighlightCursor:     c.auxiliaryBarHighlightCursor(),
		Service:             svc,
		Publisher:           pub,
		ScheduleNextTick:    c.scheduleNextTick,
		DelAttr:             c.auxiliaryBarAttr("git_del_inline_attr"),
		AddAttr:             c.auxiliaryBarAttr("git_add_inline_attr"),
		DelOverlayAttr:      c.auxiliaryBarAttr("git_del_locations_attr"),
		AddOverlayAttr:      c.auxiliaryBarAttr("git_add_locations_attr"),
		HighlightCursorAttr: c.auxiliaryBarAttr("highlight_cursor_attr"),
		LineNumberAttr:      c.auxiliaryBarAttr("line_number_attr"),
	}
}

func (c ideConfig) iconsBarConfig(pub text.EventPublisher) text.IconsBarConfig {
	return text.IconsBarConfig{
		ScheduleNextTick: c.scheduleNextTick,
		Publisher:        pub,
		DelAttr:          c.auxiliaryBarAttr("git_del_inline_attr"),
		AddAttr:          c.auxiliaryBarAttr("git_add_inline_attr"),
		DelOverlayAttr:   c.auxiliaryBarAttr("git_del_locations_attr"),
		AddOverlayAttr:   c.auxiliaryBarAttr("git_add_locations_attr"),
	}
}

func (c ideConfig) statusBarConfig(
	cwd workspaceapi.URI, pub text.EventPublisher, svc vctrl.Service,
	interrupter term.Interrupter,
) text.StatusBarConfig {
	style := c.statusBarStyle()
	ret := text.StatusBarConfig{
		Workspace:        cwd,
		ScheduleNextTick: c.scheduleNextTick,
		Publisher:        pub,
		Interrupter:      interrupter,
		BackgroundColor:  style.BackgroundColor,
		ErrorColor:       style.ErrorColor,
		GitService:       svc,
		Layout:           style.Layout,
		Focus:            style.Focus,
		Images:           c.images,
	}
	return ret
}

// statusBarStyle reads the keys of editor.status_bar that a HUD reload
// restyles open status bars with, and its focus block over them (see
// tconfig.FocusOverlay). The shaders of the focus layout's images are
// told imageuri.StateFocused, so a layout with one has a focus style,
// block or not.
func (c ideConfig) statusBarStyle() text.StatusBarStyle {
	cfg, ok := c.statusBar()
	if !ok {
		return text.StatusBarStyle{}
	}
	const path = "editor.status_bar"
	style := c.statusBarStyleOf(cfg, path)
	focus := style
	switch overlay, err := tconfig.FocusOverlay(cfg, "focus"); {
	case err == nil:
		focus = c.statusBarStyleOf(overlay, path+".focus")
		style.Focus = &focus
	case !errors.Is(err, config.ErrNotFound):
		c.errors[path+".focus"] = err
	}
	// The layout names its images in templates, which FocusOverlay does not
	// read.
	if layout, named := focusedStatusBarLayout(focus.Layout); named {
		focus.Layout = layout
		style.Focus = &focus
	}
	return style
}

// focusedStatusBarLayout returns a copy of layout whose images that are
// shaders are told imageuri.StateFocused, and whether there are any.
func focusedStatusBarLayout(layout []text.StatusBarComponent) ([]text.StatusBarComponent, bool) {
	var ret []text.StatusBarComponent
	for i, comp := range layout {
		if comp.Type != text.StatusBarImage || !imageuri.IsShaderURI(comp.Image.URI) {
			continue
		}
		if ret == nil {
			ret = slices.Clone(layout)
		}
		ret[i].Image.URI = imageuri.StateFocused.Apply(comp.Image.URI)
	}
	return ret, ret != nil
}

// statusBarStyleOf reads the style of the status bar section cfg at path.
func (c ideConfig) statusBarStyleOf(cfg config.Config, path string) text.StatusBarStyle {
	return text.StatusBarStyle{
		Layout:          c.statusBarLayout(cfg, path),
		BackgroundColor: c.statusBarAttr(cfg, path, "background_attr").Bg,
		ErrorColor:      c.statusBarAttr(cfg, path, "foreground_error_attr").Fg,
	}
}

// markdownImagesPartition caches the images markdown view tabs download.
const markdownImagesPartition = "markdown_images"

// frameImagesPartition caches the images that frame charsets name in
// their graphics.
const frameImagesPartition = "frame_images"

// NewImageCache returns the cache of the images of the HUD over storage,
// the storage an IDE is made with, for WithImageCache. It keeps what it
// downloads where the IDE does.
func NewImageCache(storage storageapi.Service) *imageuri.Cache {
	return imageuri.NewCache(storageapi.WithPartition(
		storageapi.WithPartition(storage, "ide"), frameImagesPartition))
}

func (c ideConfig) auxiliaryBarFolds() bool {
	cfg, ok := c.auxiliaryBar()
	if !ok {
		return false
	}
	enabled, err := cfg.GetBool("folds")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.aux_bar.folds"] = err
		}
	}
	return enabled
}

func (c ideConfig) auxiliaryBarAttr(key string) term.Attributes {
	cfg, ok := c.auxiliaryBar()
	if !ok {
		return term.Attributes{}
	}
	attrs, err := config.GetAttributes(cfg, key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("editor.aux_bar.%s", key)] = err
		}
	}
	return attrs
}

func (c ideConfig) statusBarAttr(cfg config.Config, path, key string) (ret term.Attributes) {
	attrs, err := config.GetAttributes(cfg, key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+"."+key] = err
		}
	} else {
		ret = attrs
	}
	return
}

func (c ideConfig) statusBarLayout(cfg config.Config, path string) (ret []text.StatusBarComponent) {
	ret = nil // nil delegates default config to StatusBar
	val, err := cfg.GetString("layout")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".layout"] = err
		}
		return
	}
	ret, err = text.ParseStatusBarLayout(val)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".layout"] = err
		}
		return
	}
	return
}

func (c ideConfig) auxiliaryBarGit() bool {
	cfg, ok := c.auxiliaryBar()
	if !ok {
		return false
	}
	enabled, err := cfg.GetString("git")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.aux_bar.git"] = err
		}
	}
	return enabled == "all" || enabled == "inline"
}

func (c ideConfig) gitIconsEnabled() bool {
	cfg, ok := c.auxiliaryBar()
	if !ok {
		return false
	}
	enabled, err := cfg.GetString("git")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.aux_bar.git"] = err
		}
	}
	return enabled == "all" || enabled == "bar"
}

func (c ideConfig) iconsBarEnabled() bool {
	cfg, ok := c.auxiliaryBar()
	if !ok {
		return false
	}
	enabled, err := cfg.GetBool("icons")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.aux_bar.icons"] = err
		}
	}
	return enabled
}

func (c ideConfig) auxiliaryBarHighlightCursor() (ret bool) {
	ret = true
	cfg, ok := c.auxiliaryBar()
	if !ok {
		return
	}
	enabled, err := cfg.GetBool("highlight_cursor")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.aux_bar.highlight_cursor"] = err
		}
		return
	}
	return enabled
}

func (c ideConfig) auxiliaryBarLines() (bool, bool) {
	cfg, ok := c.auxiliaryBar()
	if !ok {
		return true, true
	}
	enabled, err := cfg.GetBool("lines")
	if err == nil {
		// default is absolute
		return enabled, true
	}
	lines, err := cfg.GetString("lines")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.aux_bar.lines"] = err
		}
		// defaults is absolute and enabled
		return true, true
	}
	switch lines {
	case "disabled":
		return false, false
	case "absolute":
		return true, true
	case "relative":
		return true, false
	default:
		return true, true
	}
}

func (c ideConfig) clipboard() clipboard.Register {
	var ret clipboard.Register
	mode, err := config.MapConfig(c.cfg).GetString("clipboard")
	switch {
	case err == config.ErrNotFound || (err == nil && mode == "memory"):
		ret = clipboard.NewInMemory()
	case err == nil && mode == "system":
		ret = c.clip
	default:
		if err == nil {
			err = fmt.Errorf("unknown clipboard %q", mode)
		}
		c.errors["clipboard"] = err
		ret = clipboard.NewInMemory()
	}
	return registerhistory.NewClipboard(registerset.New(ret))
}

// metaOpenURLConfig is how a clicked URL is opened.
type metaOpenURLConfig struct {
	// command is the Rune command, in alias body syntax, that opens an
	// http(s) URL bound to $URL. Empty selects clipboard or system.
	command string
	// clipboard copies an http(s) URL to the clipboard.
	clipboard bool
	// system opens a URL in the system browser. It may be nil.
	system func(*url.URL) error
}

const keyMetaOpenURL = "meta_open_url"

func (c ideConfig) metaOpenURL() metaOpenURLConfig {
	ret := metaOpenURLConfig{system: c.systemOpenURL}
	v, err := config.MapConfig(c.cfg).GetString(keyMetaOpenURL)
	switch {
	case err == config.ErrNotFound || (err == nil && v == "system"):
	case err == nil && v == "clipboard":
		ret.clipboard = true
	case err == nil && strings.TrimSpace(v) != "":
		ret.command = v
	default:
		if err == nil {
			err = errors.New(`must be "system", "clipboard" or a command`)
		}
		c.errors[keyMetaOpenURL] = err
	}
	return ret
}

func (c ideConfig) standardResultAttr() (attr term.Attributes) {
	attr = term.Attributes{Bg: term.ColorYellow, Fg: term.ColorBlack}
	cfg, path, ok := c.standard()
	if !ok {
		return
	}
	attr, err := config.GetAttributes(cfg, "search_attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".search_attr"] = err
		}
	}
	return attr
}

func (c ideConfig) standardAttr() (attr term.Attributes) {
	cfg, path, ok := c.standard()
	if !ok {
		return
	}
	attr, err := config.GetAttributes(cfg, "attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".attr"] = err
		}
	}
	return attr
}

func (c ideConfig) standardSearchConfig(wm standard.SearchWindowManager) standard.SearchConfig {
	standardAttr := c.standardAttr()
	meta := c.metaKey()
	ret := standard.SearchConfig{
		WindowManager:    wm,
		FindKey:          meta.Apply(term.KeyComb{Mod: term.ModMeta, Ch: 'f'}),
		ReplaceKey:       meta.Apply(term.KeyComb{Mod: term.ModMeta, Ch: 'r'}),
		Attr:             standardAttr,
		InputAttr:        standardAttr,
		PlaceholderAttr:  standardAttr,
		FrameAttr:        standardAttr,
		FocusFrameAttr:   standardAttr,
		ButtonAttr:       standardAttr,
		ButtonHoverAttr:  standardAttr,
		MatchAttr:        c.standardResultAttr(),
		CurrentMatchAttr: standardAttr,
	}
	ret.PlaceholderAttr.Fg = term.ColorGray
	ret.FrameAttr.Fg = term.ColorGray
	ret.FocusFrameAttr.Fg = term.ColorSilver
	ret.ButtonAttr.Bg = term.ColorGray
	ret.ButtonHoverAttr.Bg = term.ColorBlue
	standardCfg, path, ok := c.standard()
	if !ok {
		return ret
	}
	searchCfg, err := standardCfg.GetConfig("search")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".search"] = err
		}
		return ret
	}
	for key, dst := range map[string]*term.KeyComb{
		"find_key": &ret.FindKey, "replace_key": &ret.ReplaceKey,
	} {
		configured, err := searchCfg.GetString(key)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors[path+".search."+key] = err
			}
			continue
		}
		parsed, err := c.parseRuneKey(configured)
		if err != nil {
			c.errors[path+".search."+key] = err
			continue
		}
		*dst = parsed
	}
	for key, dst := range map[string]*term.Attributes{
		"attr":               &ret.Attr,
		"input_attr":         &ret.InputAttr,
		"placeholder_attr":   &ret.PlaceholderAttr,
		"frame_attr":         &ret.FrameAttr,
		"focus_frame_attr":   &ret.FocusFrameAttr,
		"button_attr":        &ret.ButtonAttr,
		"button_hover_attr":  &ret.ButtonHoverAttr,
		"match_attr":         &ret.MatchAttr,
		"current_match_attr": &ret.CurrentMatchAttr,
		"status_attr":        &ret.StatusAttr,
	} {
		configured, err := config.GetAttributes(searchCfg, key)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors[path+".search."+key] = err
			}
			continue
		}
		*dst = configured
	}
	return ret
}

func (c ideConfig) emacsResultAttr() term.Attributes {
	attr := c.standardResultAttr()
	cfg, ok := c.emacs()
	if !ok {
		return attr
	}
	configured, err := config.GetAttributes(cfg, "search_attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.emacs.search_attr"] = err
		}
		return attr
	}
	return configured
}

func (c ideConfig) emacsMessageBarLayout() (ret handler.LessMessageLayout) {
	cfg, ok := c.emacs()
	if !ok {
		return handler.DefaultLessMessageLayout()
	}
	return c.messageBarLayout(cfg, "editor.emacs")
}

func (c ideConfig) emacsMessageBarAttr() term.Attributes {
	cfg, ok := c.emacs()
	if !ok {
		return term.Attributes{}
	}
	return c.messageBarAttr(cfg, "editor.emacs")
}

// messageBarAttr reads the base `message_bar.attr` attributes of an editor
// section, which the layout template styling composes over.
func (c ideConfig) messageBarAttr(
	editor config.Config, path string,
) (attr term.Attributes) {
	cfg, err := editor.GetConfig("message_bar")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".message_bar"] = err
		}
		return
	}
	attr, err = config.GetAttributes(cfg, "attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".message_bar.attr"] = err
		}
		return term.Attributes{}
	}
	return
}

// messageBarLayout reads the `message_bar.layout` template of an editor
// section, falling back to the plain layout when unset or invalid.
func (c ideConfig) messageBarLayout(
	editor config.Config, path string,
) handler.LessMessageLayout {
	cfg, err := editor.GetConfig("message_bar")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".message_bar"] = err
		}
		return handler.DefaultLessMessageLayout()
	}
	layout, err := cfg.GetString("layout")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[path+".message_bar.layout"] = err
		}
		return handler.DefaultLessMessageLayout()
	}
	parsed, err := handler.ParseLessMessageLayout(layout)
	if err != nil {
		c.errors[path+".message_bar.layout"] = err
		return handler.DefaultLessMessageLayout()
	}
	return parsed
}

func (c ideConfig) emacsAttr() term.Attributes {
	attr := c.standardAttr()
	cfg, ok := c.emacs()
	if !ok {
		return attr
	}
	configured, err := config.GetAttributes(cfg, "attr")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.emacs.attr"] = err
		}
		return attr
	}
	return configured
}

func (c ideConfig) syntaxConfig() (ret syntax.Config) {
	ret = syntax.DefaultConfig()
	ret.ScheduleNextTick = c.scheduleNextTick
	cfg, ok := c.editor()
	if !ok {
		return
	}
	reparse, err := cfg.GetBool("reparse_syntax_errors")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.reparse_syntax_errors"] = err
		}
	} else {
		ret.ReparseOnErrors = reparse
	}
	strictErrors, err := cfg.GetBool("strict_errors")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.reparse_strict_errors"] = err
		}
	} else {
		ret.StrictErrors = strictErrors
	}
	autoindent, err := cfg.GetBool("autoindent")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.autoindent"] = err
		}
	} else {
		ret.Autoindent = autoindent
	}
	cfgHighlights, err := cfg.GetMap("highlights")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.highlights"] = err
		}
		return
	}
	cfg = config.MapConfig(cfgHighlights)
	for key := range cfgHighlights {
		cfgAttr, err := config.GetAttributes(cfg, key)
		if err != nil {
			c.errors["editor.highlights."+key] = err
		} else {
			ret.CaptureNamesAttributes[key] = cfgAttr
		}
	}
	return
}

func (c ideConfig) editorComments() (ret text.CommentConfig) {
	ret = text.CommentConfig{}
	cfg, ok := c.editor()
	if !ok {
		return
	}
	comments, err := cfg.GetMap("comments")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.comments"] = err
		}
		return
	}
	for langID := range comments {
		langCfg, err := config.MapConfig(comments).GetConfig(langID)
		if err != nil {
			c.errors["editor.comments."+langID] = err
			continue
		}
		spec := text.CommentSpec{}
		if line, lerr := getStringSlice(langCfg, "line"); lerr != nil {
			if lerr != config.ErrNotFound {
				c.errors["editor.comments."+langID+".line"] = lerr
			}
		} else {
			spec.Line = line
		}
		if block, berr := getStringSlice(langCfg, "block"); berr != nil {
			if berr != config.ErrNotFound {
				c.errors["editor.comments."+langID+".block"] = berr
			}
		} else {
			for i := 0; i+1 < len(block); i += 2 {
				spec.Block = append(spec.Block, text.CommentBlock{Start: block[i], End: block[i+1]})
			}
		}
		ret[langID] = spec
	}
	return
}

func (c ideConfig) editorIndents() text.IndentConfig {
	ret := text.IndentConfig{}
	cfg, ok := c.editor()
	if !ok {
		return ret
	}
	entries, err := cfg.GetMap("indents")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.indents"] = err
		}
		return ret
	}
	for langID, raw := range entries {
		val, ok := raw.(string)
		if !ok {
			c.errors["editor.indents."+langID] = errors.New("expected string value")
			continue
		}
		switch val {
		case "tab", "tabs":
			ret[langID] = text.IndentRuneTab
		case "space", "spaces":
			ret[langID] = text.IndentRuneSpace
		default:
			c.errors["editor.indents."+langID] = errors.New("expected 'tab' or 'spaces'")
		}
	}
	return ret
}

func getStringSlice(cfg config.Config, key string) ([]string, error) {
	vals, err := cfg.GetSlice(key)
	if err != nil {
		return nil, err
	}
	ret := make([]string, 0, len(vals))
	var retErr error
	for _, val := range vals {
		s, ok := val.(string)
		if !ok {
			retErr = multierr.Append(retErr,
				fmt.Errorf("slice of strings expected for %q", key))
			continue
		}
		ret = append(ret, s)
	}
	if retErr != nil {
		return nil, retErr
	}
	return ret, nil
}

func (c ideConfig) editorTabspaces() (tabs int) {
	tabs = text.DefaultConfig().Tabspaces
	cfg, ok := c.editor()
	if !ok {
		return
	}
	cfgTabs, err := cfg.GetInt("tabspaces")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.tabspaces"] = err
		}
		return
	}
	tabs = cfgTabs
	return
}

func (c ideConfig) editorMaxSizeForSyntax() (size int) {
	size = text.DefaultConfig().MaxSyntaxParseSize
	cfg, ok := c.editor()
	if !ok {
		return
	}
	cfgSize, err := cfg.GetInt("max_size_for_syntax")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.max_size_for_syntax"] = err
		}
		return
	}
	size = cfgSize
	return
}

// editorSwapDir reports whether swap files are kept in the data
// directory rather than next to the file being edited.
func (c ideConfig) editorSwapDir() bool {
	cfg, ok := c.editor()
	if !ok {
		return true
	}
	enabled, err := cfg.GetBool("swap_dir")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["editor.swap_dir"] = err
		}
		return true
	}
	return enabled
}

// wallpaper returns the wallpaper of windows without a tab.
func (c ideConfig) wallpaper() browser.Wallpaper {
	wallpaper, _ := c.resolveWallpaper()
	return wallpaper
}

// intro returns the intro that animates the wallpaper of windows in,
// which only the built-in logo has.
func (c ideConfig) intro() initShaderConfig {
	_, logo := c.resolveWallpaper()
	return initShaderConfig{fps: logo.ShaderFPS, duration: logo.ShaderDuration}
}

// resolveWallpaper returns the wallpaper of windows without a tab: the shader
// of workspace.wallpaper_shader, else the art workspace.wallpaper_script
// prints, else the picture of workspace.wallpaper_image, else the ASCII art of
// workspace.wallpaper_image_ascii, else the text of workspace.wallpaper_ascii,
// else the built-in logo, which it returns too. A shader shows the rest of
// that chain where shaders cannot run, and reads the image of the picture
// as imageSrc0. An empty value turns its wallpaper
// off, as the defaults do, so the logo shows when all five are empty. Its
// Focus is the wallpaper the focus_ keys resolve to the same way, or nil
// when none is set and the shader does not declare the Focused uniform.
// The focus wallpaper takes its shader, script, picture, art or text from the
// normal keys unless a focus_ one of them is set, and each attribute and
// the density characters a focus_ key leaves out from the normal key. A
// focus_ shader reads the image of the focus_ picture alone. The shader
// of the focus wallpaper has Focused set to 1 unless its uniforms set it.
func (c ideConfig) resolveWallpaper() (browser.Wallpaper, Logo) {
	wallpaper, logo := c.resolveWallpaperKeys("", "", false)
	if c.cfg == nil {
		return wallpaper, logo
	}
	cfg := c.workspace()
	has := func(keys ...string) bool {
		return slices.ContainsFunc(keys, func(key string) bool {
			_, err := cfg.GetString("focus_" + key)
			return !errors.Is(err, config.ErrNotFound)
		})
	}
	content := []string{
		"wallpaper_shader", "wallpaper_script", "wallpaper_image", "wallpaper_image_ascii", "wallpaper_ascii",
	}
	style := []string{"wallpaper_attr", "wallpaper_background_attr", "wallpaper_density_characters"}
	if !has(content...) && !has(style...) {
		if wallpaperShaderDeclares(cfg, "wallpaper_shader", gshader.UniformFocused) {
			focus, _ := c.resolveWallpaperKeys("", "", true)
			wallpaper.Focus = &focus
		}
		return wallpaper, logo
	}
	contentPrefix := ""
	if has(content...) {
		contentPrefix = "focus_"
	}
	focus, _ := c.resolveWallpaperKeys(contentPrefix, "focus_", true)
	wallpaper.Focus = &focus
	return wallpaper, logo
}

// resolveWallpaperKeys resolves a wallpaper as resolveWallpaper does, from
// the script, picture, art and text keys named with content before them, and the
// attribute and density keys named with style before them, or without it
// when those are not set, for focused windows if focused.
func (c ideConfig) resolveWallpaperKeys(content, style string, focused bool) (browser.Wallpaper, Logo) {
	wallpaper := browser.NopWallpaper()
	background := c.wallpaperStyleAttr(style, "wallpaper_background_attr")
	var logo Logo
	var ownBackground bool
	if c.cfg != nil {
		cfg := c.workspace()
		var picture image.Image
		if w, ok := c.wallpaperScript(cfg, content, background); ok {
			wallpaper, ownBackground = w, true
		} else if w, img, ok := c.wallpaperImage(cfg, content, style); ok {
			wallpaper, picture = w, img
		} else if w, ok := c.wallpaperImageASCII(cfg, content, style); ok {
			wallpaper = w
		} else if w, ok := c.wallpaperText(cfg, content, style, background); ok {
			wallpaper, ownBackground = w, true
		} else if c.logo != nil {
			wallpaper, logo = c.logo.Wallpaper, *c.logo
			if background.Bg != term.ColorDefault && logo.NewOnBackground != nil {
				wallpaper.NewComponent = logo.NewOnBackground
			}
		}
		// The rest of the chain is what windows show where shaders cannot
		// run, such as in the terminal.
		if w, ok := c.wallpaperShader(cfg, content, wallpaper, picture, focused); ok {
			wallpaper, logo, ownBackground = w, Logo{}, false
		}
	}
	// The text draws its own background: drawn on the BackgroundAttr, its
	// characters would lose their attributes but the foreground colour.
	if !ownBackground {
		wallpaper.BackgroundAttr = background
	}
	return wallpaper, logo
}

// wallpaperScript returns the art that workspace.wallpaper_script, named
// with prefix before it, prints: a bash script whose output is drawn as a
// terminal draws it, on background. A blank script turns it off. It
// reports the last run of the script failing as an error of the key.
func (c ideConfig) wallpaperScript(
	cfg config.Config, prefix string, background term.Attributes,
) (browser.Wallpaper, bool) {
	key := prefix + "wallpaper_script"
	script, err := cfg.GetString(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace."+key] = err
		}
		return browser.Wallpaper{}, false
	}
	if strings.TrimSpace(script) == "" {
		return browser.Wallpaper{}, false
	}
	scripts := c.wallpaperScripts
	if scripts != nil {
		// A failure is also reported as it happens, but a workspace that
		// opens later, or out of focus, would not show that.
		if err := scripts.Err(script); err != nil {
			c.errors["workspace."+key] = err
		}
	}
	return browser.Wallpaper{
		NewComponent: func() browser.ComponentCloser {
			if scripts == nil {
				return browser.NopCloser(component.Nop())
			}
			return browser.NopCloser(scripts.Component(script, background))
		},
	}, true
}

// defaultWallpaperImage sizes the picture of a workspace.wallpaper_image that
// is only a path.
var defaultWallpaperImage = imagecomp.Config{
	Width:  imagecomp.Length{N: 60, Percent: true},
	Height: imagecomp.Length{N: 60, Percent: true},
	Fit:    imagecomp.Contain,
}

var wallpaperImageFits = map[string]imagecomp.Fit{
	"contain": imagecomp.Contain,
	"cover":   imagecomp.Cover,
	"fill":    imagecomp.Fill,
}

// maxWallpaperImageSize bounds each side of the image of
// workspace.wallpaper_image, as the GUI cannot draw larger pictures.
const maxWallpaperImageSize = 8192

// wallpaperImage returns the picture of workspace.wallpaper_image, named with
// prefix before it: the path of an image, or a section with the path and how
// the picture is sized, which a path alone leaves at [defaultWallpaperImage].
// Its ASCII art takes the density characters of style. It returns the image
// too.
func (c ideConfig) wallpaperImage(cfg config.Config, prefix, style string) (browser.Wallpaper, image.Image, bool) {
	key := prefix + "wallpaper_image"
	pcfg := defaultWallpaperImage
	path, err := cfg.GetString(key)
	if err == config.ErrInvalidType {
		var section config.Config
		if section, err = cfg.GetConfig(key); err != nil {
			c.errors["workspace."+key] = errors.New(
				"must be the path of an image or a section with its path")
			return browser.Wallpaper{}, nil, false
		}
		pcfg = c.wallpaperImageConfig(section, key)
		if path, err = section.GetString("path"); err != nil {
			if err != config.ErrNotFound {
				c.errors["workspace."+key+".path"] = err
			}
			return browser.Wallpaper{}, nil, false
		}
	} else if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace."+key] = err
		}
		return browser.Wallpaper{}, nil, false
	}
	if path == "" {
		return browser.Wallpaper{}, nil, false
	}
	img, err := openWallpaperImage(path)
	if err != nil {
		c.errors["workspace."+key] = err
		return browser.Wallpaper{}, nil, false
	}
	pcfg.ASCII = c.wallpaperImageASCIIConfig(cfg, style)
	// Shared by every window, so the screen keeps one copy of the pixels.
	id := term.NewImageID()
	return browser.Wallpaper{
		NewComponent: func() browser.ComponentCloser { return browser.NopCloser(imagecomp.New(img, id, pcfg)) },
	}, img, true
}

// openWallpaperImage returns the PNG at path, which may use ~ and
// environment variables, if no side of it is larger than
// maxWallpaperImageSize.
func openWallpaperImage(path string) (image.Image, error) {
	img, err := openImage(os.ExpandEnv(path))
	if err != nil {
		return nil, err
	}
	if size := img.Bounds().Size(); size.X > maxWallpaperImageSize || size.Y > maxWallpaperImageSize {
		return nil, fmt.Errorf("image is %dx%d, larger than %dx%d",
			size.X, size.Y, maxWallpaperImageSize, maxWallpaperImageSize)
	}
	return img, nil
}

// wallpaperImageConfig returns how the section of the workspace key sizes
// its picture.
func (c ideConfig) wallpaperImageConfig(section config.Config, key string) imagecomp.Config {
	pcfg := defaultWallpaperImage
	pcfg.Width = c.wallpaperImageLength(section, key, "width", pcfg.Width)
	pcfg.Height = c.wallpaperImageLength(section, key, "height", pcfg.Height)
	name, err := section.GetString("fit")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace."+key+".fit"] = err
		}
		return pcfg
	}
	fit, ok := wallpaperImageFits[name]
	if !ok {
		c.errors["workspace."+key+".fit"] = fmt.Errorf(
			"unknown fit %q, expected one of: %s", name,
			strings.Join(slices.Sorted(maps.Keys(wallpaperImageFits)), ", "))
		return pcfg
	}
	pcfg.Fit = fit
	return pcfg
}

// wallpaperImageLength returns the length key sets in section, the section
// of the workspace image key: a number of cells, or a percentage of the
// window such as "100%".
func (c ideConfig) wallpaperImageLength(
	section config.Config, image, key string, def imagecomp.Length,
) imagecomp.Length {
	errKey := "workspace." + image + "." + key
	n, err := section.GetInt(key)
	if err == config.ErrNotFound {
		return def
	}
	length := imagecomp.Length{N: n}
	if err != nil {
		var s string
		if s, err = section.GetString(key); err == nil {
			digits, isPercent := strings.CutSuffix(strings.TrimSpace(s), "%")
			length.Percent = isPercent
			length.N, err = strconv.Atoi(digits)
		}
	}
	if err != nil || length.N < 1 || (length.Percent && length.N > 100) {
		c.errors[errKey] = errors.New(
			`must be a number of cells, such as 40, or a percentage of the window ` +
				`from 1% to 100%, such as "60%"`)
		return def
	}
	return length
}

// wallpaperImageASCII returns the ASCII art of the image of
// workspace.wallpaper_image_ascii, named with prefix before it, in the
// density characters of style.
func (c ideConfig) wallpaperImageASCII(cfg config.Config, prefix, style string) (browser.Wallpaper, bool) {
	key := prefix + "wallpaper_image_ascii"
	path, err := cfg.GetString(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace."+key] = err
		}
		return browser.Wallpaper{}, false
	}
	if path == "" {
		return browser.Wallpaper{}, false
	}
	img, err := openImage(os.ExpandEnv(path))
	if err != nil {
		c.errors["workspace."+key] = err
		return browser.Wallpaper{}, false
	}
	ascii := c.wallpaperImageASCIIConfig(cfg, style)
	return browser.Wallpaper{
		NewComponent: func() browser.ComponentCloser {
			return browser.NopCloser(component.NewSpan(asciiart.NewComponent(img, ascii), component.SpanConfig{
				PadHorizontalPerc: 0.4,
				PadVerticalPerc:   0.2,
				ContentAlignment:  component.AlignmentCentered,
			}))
		},
	}, true
}

// wallpaperImageASCIIConfig returns how the image wallpapers are encoded as
// ASCII art, with the characters of workspace.wallpaper_density_characters,
// named with style before it unless that is not set.
func (c ideConfig) wallpaperImageASCIIConfig(cfg config.Config, style string) asciiart.Config {
	key := "wallpaper_density_characters"
	if _, err := cfg.GetString(style + key); !errors.Is(err, config.ErrNotFound) {
		key = style + key
	}
	densityChars, err := cfg.GetString(key)
	if err == nil && densityChars == "" {
		err = errors.New("must not be empty")
	}
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace."+key] = err
		}
		densityChars = " ▓▓▓▓"
	}
	ascii := asciiart.DefaultConfig()
	ascii.Color = true
	ascii.MaintainAspectRatio = true
	ascii.DensityCharacters = densityChars
	return ascii
}

func openImage(imagePath string) (image.Image, error) {
	// resolve image path
	imageURI, err := workspaceapi.CurrentUserHostURI(imagePath)
	if err != nil {
		return nil, fmt.Errorf("expand image %q: %w", imagePath, err)
	}
	f, err := os.Open(imageURI.Path())
	if err != nil {
		return nil, fmt.Errorf("open image %q: %w", imageURI.Path(), err)
	}
	defer f.Close()

	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("png decode: %v", err)
	}
	return img, nil
}

// wallpaperText returns the text art of wallpaper_ascii, named with prefix
// before it, else of its deprecated name wallpaper, which configs written
// before the rename still set and the defaults leave out, in the
// attributes of style, on the background of style, whose colour overrides
// the one of the text's attributes.
func (c ideConfig) wallpaperText(cfg config.Config, prefix, style string, background term.Attributes) (browser.Wallpaper, bool) {
	keys := []string{prefix + "wallpaper_ascii"}
	if prefix == "" {
		keys = append(keys, "wallpaper")
	}
	var cfgText string
	for _, key := range keys {
		text, err := cfg.GetString(key)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors["workspace."+key] = err
			}
			continue
		}
		if text != "" {
			cfgText = text
			break
		}
	}
	if cfgText == "" {
		return browser.Wallpaper{}, false
	}
	strcfg := component.StringConfig{
		Attributes:           c.wallpaperStyleAttr(style, "wallpaper_attr"),
		BackgroundAttributes: background,
		Alignment:            component.AlignmentCentered,
	}
	if strcfg.BackgroundAttributes != (term.Attributes{}) {
		strcfg.Attributes.Bg = strcfg.BackgroundAttributes.Bg
	}
	return browser.Wallpaper{
		NewComponent: func() browser.ComponentCloser {
			return browser.NopCloser(component.NewStringWithConfig(cfgText, strcfg))
		},
	}, true
}

// The defaults of workspace.wallpaper_shader.
const (
	defaultWallpaperShaderFPS      = gshader.DefaultFPS
	defaultWallpaperShaderDuration = 10 * time.Second
	maxWallpaperShaderFPS          = 120
)

// wallpaperShader returns the wallpaper of workspace.wallpaper_shader, named
// with prefix before it: a built-in shader, the path of a .kage file, or a
// section with the shader and how it runs. Where shaders cannot run, it
// shows fallback. It animates, looping, when the shader reads the time and
// animate is not false; otherwise it is a still. The shader reads picture,
// which may be nil, and the images of the section (see
// [ideConfig.wallpaperShaderInputs]). If focused, it sets the Focused
// uniform to 1 when the shader declares it and the section leaves it out.
func (c ideConfig) wallpaperShader(
	cfg config.Config, prefix string, fallback browser.Wallpaper, picture image.Image, focused bool,
) (browser.Wallpaper, bool) {
	key := prefix + "wallpaper_shader"
	errKey := "workspace." + key
	name, section, subKey, err := wallpaperShaderName(cfg, key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[errKey+subKey] = err
		}
		return browser.Wallpaper{}, false
	}
	if name == "" {
		return browser.Wallpaper{}, false
	}
	program, uniforms, err := wallpaperShaderProgram(name)
	if err != nil {
		c.errors[errKey] = err
		return browser.Wallpaper{}, false
	}
	gcfg := c.wallpaperShaderConfig(section, errKey, program, uniforms)
	if _, set := uniforms[gshader.UniformFocused]; focused && !set && program.Declares(gshader.UniformFocused) {
		uniforms[gshader.UniformFocused] = float32(1)
	}
	gcfg.Key = term.NewImageID()
	gcfg.Start = time.Now()
	gcfg.Interrupter = tickInterrupter(c.scheduleNextTick)
	gcfg.OnError = c.shaderErrors(errKey)
	sh := gshader.Generator(program, uniforms, c.wallpaperShaderInputs(section, errKey, program, picture)...)
	return browser.Wallpaper{
		NewComponent: func() browser.ComponentCloser {
			cfg := gcfg
			cfg.Fallback = fallback.NewComponent()
			return gshader.New(nil, sh, cfg)
		},
	}, true
}

// wallpaperShaderInputs returns the images program reads, as resources from
// imageSrc0 up to the last one it reads: picture, which may be nil, as
// imageSrc0, and the images the images map of the section of the workspace
// key errKey sets by input, which replace picture for imageSrc0. An input
// left without an image has no pixels.
func (c ideConfig) wallpaperShaderInputs(
	section config.Config, errKey string, program *gshader.Program, picture image.Image,
) []gshader.Node {
	srcs, set := c.shaderImages(section, errKey, program, 0)
	if !set[0] {
		srcs[0] = picture
	}
	return shaderResources(srcs[:], program, 0)
}

// shaderImages returns the images that the images map of the section at
// errKey sets by input, for the inputs program reads from imageSrc<from>
// on, and which of them it sets. An input set to "" or to an image that
// does not open has no pixels.
func (c ideConfig) shaderImages(
	section config.Config, errKey string, program *gshader.Program, from int,
) (srcs [gshader.MaxInputs]image.Image, set [gshader.MaxInputs]bool) {
	paths, err := section.GetMap("images")
	if err != nil && err != config.ErrNotFound {
		c.errors[errKey+".images"] = fmt.Errorf("must map imageSrc%d to imageSrc%d to the paths of images",
			from, gshader.MaxInputs-1)
	}
	for name, raw := range paths {
		key := errKey + ".images." + name
		i, ok := wallpaperShaderInput(name)
		if !ok || i < from {
			c.errors[key] = fmt.Errorf("is not one of imageSrc%d to imageSrc%d", from, gshader.MaxInputs-1)
			continue
		}
		if !program.Reads(i) {
			c.errors[key] = fmt.Errorf("%s does not read %s", program.Name(), name)
			continue
		}
		set[i] = true
		path, ok := raw.(string)
		if !ok {
			c.errors[key] = errors.New("must be the path of an image")
			continue
		}
		if path == "" {
			continue
		}
		var err error
		if srcs[i], err = openWallpaperImage(path); err != nil {
			c.errors[key] = err
		}
	}
	return srcs, set
}

// shaderResources returns srcs, from the input from up to the last one
// program reads, as resources. A nil image has no pixels.
func shaderResources(srcs []image.Image, program *gshader.Program, from int) []gshader.Node {
	last := -1
	for i := range srcs {
		if program.Reads(i) {
			last = i
		}
	}
	if last < from {
		return nil
	}
	inputs := make([]gshader.Node, last+1-from)
	for i := range inputs {
		// Shared by every window, so the GPU keeps one copy of the pixels.
		inputs[i] = gshader.Resource(srcs[from+i], term.NewImageID(), 1)
	}
	return inputs
}

// wallpaperShaderInput returns the input that name, such as imageSrc1,
// names.
func wallpaperShaderInput(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, "imageSrc")
	if !ok || len(rest) != 1 || rest[0] < '0' || int(rest[0]-'0') >= gshader.MaxInputs {
		return 0, false
	}
	return int(rest[0] - '0'), true
}

// wallpaperShaderName returns the shader the workspace key names, and the
// section with how it runs, empty when the key is only the name. subKey
// is where under the key err is.
func wallpaperShaderName(cfg config.Config, key string) (
	name string, section config.Config, subKey string, err error,
) {
	name, err = cfg.GetString(key)
	if err != config.ErrInvalidType {
		return name, config.MapConfig(map[string]any{}), "", err
	}
	if section, err = cfg.GetConfig(key); err != nil {
		return "", nil, "", errors.New("must name a built-in shader or a .kage file, or be a section with its shader")
	}
	name, err = section.GetString("shader")
	return name, section, ".shader", err
}

// wallpaperShaderDeclares reports whether the shader the workspace key
// names declares uniform. It leaves the errors of the key to
// [ideConfig.wallpaperShader] to report.
func wallpaperShaderDeclares(cfg config.Config, key, uniform string) bool {
	name, _, _, err := wallpaperShaderName(cfg, key)
	if err != nil || name == "" {
		return false
	}
	program, _, err := wallpaperShaderProgram(name)
	return err == nil && program.Declares(uniform)
}

// shaderFile is a .kage file the config names.
type shaderFile struct {
	// key is the path of the key naming the file.
	key  []string
	path string
}

// shaderFiles lists the .kage files workspace.wallpaper_shader,
// workspace.focus_wallpaper_shader and the animations name, which the HUD
// reads each time it loads. It leaves the errors of those keys to the HUD
// to report.
func (c ideConfig) shaderFiles() []shaderFile {
	cfg := c.workspace()
	var files []shaderFile
	for _, key := range []string{"wallpaper_shader", "focus_wallpaper_shader"} {
		name, _, _, err := wallpaperShaderName(cfg, key)
		if err != nil || name == "" {
			continue
		}
		if path, isFile, err := wallpaperShaderFile(name); err == nil && isFile {
			files = append(files, shaderFile{key: []string{"workspace", key}, path: path})
		}
	}
	add := func(key []string, name string) {
		if path, isFile, err := wallpaperShaderFile(name); err == nil && isFile {
			files = append(files, shaderFile{key: key, path: path})
		}
	}
	for _, key := range []string{
		animActiveContentTab, animActiveWorkspaceTab, animLoadingDiffview, animPendingTab,
		"loading_workspace", "open_workspace", "command_prompt", "cursor",
	} {
		d, ok := c.animationsDict(key)
		if !ok {
			continue
		}
		name, err := config.MapConfig(d).GetString("shader")
		if err != nil || name == "" {
			continue
		}
		add([]string{"animations", key, "shader"}, name)
	}
	if d, ok := c.animationsDict(animPendingTab); ok {
		reveal, _ := d["reveal"].(map[string]any)
		if name, ok := reveal["shader"].(string); ok && name != "" {
			add([]string{"animations", animPendingTab, "reveal", "shader"}, name)
		}
	}
	if d, ok := c.animationsDict("screensaver"); ok {
		shaders, ok := d["shaders"].([]any)
		if !ok {
			shaders = []any{d["shaders"]}
		}
		for _, v := range shaders {
			if section, ok := v.(map[string]any); ok {
				v = section["shader"]
			}
			if name, ok := v.(string); ok && name != "" {
				add([]string{"animations", "screensaver", "shaders"}, name)
			}
		}
	}
	return files
}

// watchedFiles lists the files whose changes on disk change what the
// config puts into effect: the config files and the shader files they
// name.
func (c ideConfig) watchedFiles() []string {
	files := slices.Clone(c.includedFiles)
	for _, f := range c.shaderFiles() {
		files = append(files, f.path)
	}
	return files
}

// readShaderSources maps the path of each of files to its contents. It
// leaves out the files it cannot read: the HUD reports why when it loads
// them.
func readShaderSources(files []shaderFile) map[string][]byte {
	sources := make(map[string][]byte, len(files))
	for _, f := range files {
		if src, err := os.ReadFile(f.path); err == nil {
			sources[f.path] = src
		}
	}
	return sources
}

// changedShaderKeys lists the keys of files whose contents differ between
// old and cur, which readShaderSources returned.
func changedShaderKeys(files []shaderFile, old, cur map[string][]byte) [][]string {
	var keys [][]string
	for _, f := range files {
		oldSrc, hadOld := old[f.path]
		curSrc, hasCur := cur[f.path]
		if hadOld != hasCur || !bytes.Equal(oldSrc, curSrc) {
			keys = append(keys, f.key)
		}
	}
	return keys
}

// wallpaperShaderFile returns the path of the .kage file name names, or
// false and the built-in shader it names: one with no dot or path
// separator once its environment variables are expanded.
func wallpaperShaderFile(name string) (string, bool, error) {
	path := os.ExpandEnv(name)
	if !strings.ContainsAny(path, `./\~`) {
		return path, false, nil
	}
	uri, err := workspaceapi.CurrentUserHostURI(path)
	if err != nil {
		return "", true, fmt.Errorf("expand shader %q: %w", name, err)
	}
	return uri.Path(), true, nil
}

// wallpaperShaderProgram returns the program of the built-in shader name,
// or of the .kage file at the path name, and the uniforms it starts with.
func wallpaperShaderProgram(name string) (*gshader.Program, gshader.Uniforms, error) {
	path, isFile, err := wallpaperShaderFile(name)
	if err != nil {
		return nil, nil, err
	}
	if !isFile {
		b, ok := kageshader.Lookup(path)
		if !ok {
			names := kageshader.Names()
			return nil, nil, fmt.Errorf("no built-in shader %q, only %s and %s; a file must end in .kage",
				path, strings.Join(names[:len(names)-1], ", "), names[len(names)-1])
		}
		return b.Program, b.Uniforms, nil
	}
	program, err := shaderProgramFile(path)
	if err != nil {
		return nil, nil, err
	}
	return program, gshader.Uniforms{}, nil
}

// shaderProgramFile returns the program of the .kage file at path.
func shaderProgramFile(path string) (*gshader.Program, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read shader: %w", err)
	}
	return gshader.NewProgram(filepath.Base(path), src)
}

// wallpaperShaderConfig returns how the section of the workspace key errKey
// runs program, and sets the uniforms it sets.
func (c ideConfig) wallpaperShaderConfig(
	section config.Config, errKey string, program *gshader.Program, uniforms gshader.Uniforms,
) gshader.Config {
	gcfg := gshader.Config{FPS: defaultWallpaperShaderFPS, Loop: true}
	if fps, err := section.GetInt("fps"); err == nil && fps > 0 && fps <= maxWallpaperShaderFPS {
		gcfg.FPS = fps
	} else if err != config.ErrNotFound {
		c.errors[errKey+".fps"] = fmt.Errorf("must be a number of frames per second from 1 to %d",
			maxWallpaperShaderFPS)
	}
	duration := defaultWallpaperShaderDuration
	if s, err := section.GetString("duration"); err != config.ErrNotFound {
		d, perr := time.ParseDuration(s)
		if err != nil || perr != nil || d <= 0 {
			c.errors[errKey+".duration"] = errors.New(`must be a positive duration, such as "10s"`)
		} else {
			duration = d
		}
	}
	animate, err := section.GetBool("animate")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[errKey+".animate"] = err
		}
		animate = true
	}
	if animate && (program.Declares(gshader.UniformFrame) || program.Declares(gshader.UniformProgress)) {
		gcfg.Duration = duration
	}
	if seed, ok := c.wallpaperShaderSeed(section, errKey); ok {
		uniforms[gshader.UniformSeed] = seed
	}
	// On by default, as the default frame characters draw their lines at
	// the outer edge of their cells.
	gcfg.Backdrop = true
	if underFrame, err := section.GetBool("under_frame"); err == nil {
		gcfg.Backdrop = underFrame
	} else if err != config.ErrNotFound {
		c.errors[errKey+".under_frame"] = err
	}
	c.shaderUniforms(section, errKey, program, uniforms)
	return gcfg
}

// wallpaperShaderSeed returns the seed of the section of the workspace key
// errKey: a whole number, or "random" for one chosen now.
func (c ideConfig) wallpaperShaderSeed(section config.Config, errKey string) (float32, bool) {
	if s, err := section.GetString("seed"); err == nil && s == "random" {
		return float32(rand.IntN(1 << 16)), true
	}
	seed, err := section.GetFloat("seed")
	if err != nil || seed != math.Trunc(seed) {
		if err != config.ErrNotFound {
			c.errors[errKey+".seed"] = errors.New(`must be a whole number or "random"`)
		}
		return 0, false
	}
	return float32(seed), true
}

// shaderUniforms sets in uniforms the values that the uniforms map of the
// section at errKey sets: numbers, lists of numbers, and colours for vec4
// uniforms, each checked against the type program declares.
func (c ideConfig) shaderUniforms(
	section config.Config, errKey string, program *gshader.Program, uniforms gshader.Uniforms,
) {
	values, err := section.GetMap("uniforms")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[errKey+".uniforms"] = errors.New("must map uniform names to values")
		}
		return
	}
	declared := program.Uniforms()
	noColors := func(term.Color) color.RGBA { return color.RGBA{} }
	for name, raw := range values {
		key := errKey + ".uniforms." + name
		typ, ok := declared[name]
		switch {
		case name == gshader.UniformFrame || name == gshader.UniformTotal || name == gshader.UniformProgress:
			c.errors[key] = errors.New("is set from the time")
			continue
		case !ok:
			c.errors[key] = fmt.Errorf("%s declares no uniform %s", program.Name(), name)
			continue
		}
		v, err := configUniform(typ, raw)
		if err == nil {
			_, err = gshader.Uniforms{name: v}.Values(program, gshader.Defaults{}, gshader.Palette{Color: noColors})
		}
		if err != nil {
			c.errors[key] = err
			continue
		}
		uniforms[name] = v
	}
}

// configUniform converts raw, a configuration value, to the value of a
// uniform of Kage type typ.
func configUniform(typ string, raw any) (any, error) {
	number := func(v any) (float64, bool) {
		f, err := config.MapConfig(map[string]any{"v": v}).GetFloat("v")
		return f, err == nil
	}
	switch v := raw.(type) {
	case string:
		if v == "default" {
			return term.ColorDefault, nil
		}
		if c := term.GetColor(v); c != term.ColorDefault {
			return c, nil
		}
		return nil, fmt.Errorf("unknown colour %q", v)
	case []any:
		floats := make([]float32, len(v))
		for i, elem := range v {
			f, ok := number(elem)
			if !ok {
				return nil, fmt.Errorf("must be a list of numbers, got a %T", elem)
			}
			floats[i] = float32(f)
		}
		return floats, nil
	}
	f, ok := number(raw)
	if !ok {
		return nil, fmt.Errorf("must be a number, a list of numbers or a colour, got a %T", raw)
	}
	if typ == "int" {
		if f != math.Trunc(f) {
			return nil, errors.New("must be a whole number")
		}
		return int(f), nil
	}
	return float32(f), nil
}

// shaderErrors returns what reports the errors of the shader of the key
// errKey as it runs: each once, to the log and the user, however many
// windows show it.
func (c ideConfig) shaderErrors(errKey string) func(error) {
	var mu sync.Mutex
	reported := map[string]bool{}
	notify := c.notifyError
	return func(err error) {
		mu.Lock()
		seen := reported[err.Error()]
		reported[err.Error()] = true
		mu.Unlock()
		if seen {
			return
		}
		err = fmt.Errorf("%s: %w", errKey, err)
		log.WithError(err).Warn("shader")
		if notify != nil {
			notify(err)
		}
	}
}

// tickInterrupter requests a draw by scheduling nothing for the next tick
// of the event loop, which draws after running what it was scheduled.
type tickInterrupter func(func()) bool

// Interrupt satisfies term.Interrupter.
func (s tickInterrupter) Interrupt(context.Context) error {
	if s == nil || !s(func() {}) {
		return errors.New("the event loop is not running")
	}
	return nil
}

func (c ideConfig) autoRestore() (ret bool) {
	ret = true
	if c.cfg == nil {
		return
	}
	cfg := c.workspace()
	cfgBool, err := cfg.GetBool("auto_restore")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace.auto_restore"] = err
		}
		return
	}
	ret = cfgBool
	return
}

func (c ideConfig) logOutputPath() string {
	if c.cfg == nil {
		return ""

	}
	path, err := config.MapConfig(c.cfg).GetString("log_path")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["log_path"] = err
		}
		return ""
	}
	return os.ExpandEnv(path)
}

func (c ideConfig) logLevel() (log.Level, slog.Level) {
	if c.cfg == nil {
		return log.ErrorLevel, slog.LevelError

	}
	levelStr, err := config.MapConfig(c.cfg).GetString("log_level")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["log_level"] = err
		}
		return log.ErrorLevel, slog.LevelError
	}

	level, err := log.ParseLevel(levelStr)
	if err != nil {
		c.errors["log_level"] = err
		return log.ErrorLevel, slog.LevelError
	}
	switch level {
	case log.InfoLevel:
		return level, slog.LevelInfo
	case log.DebugLevel:
		return level, slog.LevelDebug
	case log.TraceLevel:
		return level, slog.LevelDebug
	case log.WarnLevel:
		return level, slog.LevelWarn
	default:
		// log.ErrorLevel
		// log.PanicLevel
		// log.FatalLevel
		return level, slog.LevelError
	}
}

func (c ideConfig) inputMode() term.InputMode {
	inputModeIfc, ok := c.cfg["input_mode"]
	if !ok {
		return term.InputCurrent
	}

	inputModeSlice, ok := inputModeIfc.([]any)
	if !ok {
		inputModeStr, ok := inputModeIfc.(string)
		if !ok {
			c.errors["input_mode"] = errors.New("invalid type")
			return term.InputCurrent
		}

		inputModeSlice = []any{inputModeStr}
	}

	var ret term.InputMode
	for _, inputMode := range inputModeSlice {
		switch inputMode {
		case inputEsc:
			ret |= term.InputEsc
		case inputAlt:
			ret |= term.InputAlt
		case inputMouse:
			ret |= term.InputMouse
		case inputCurrent:
			return term.InputCurrent
		default:
			c.errors["input_mode"] = fmt.Errorf("unknown input mode: %s", inputMode)
		}
	}

	return ret
}

// agentChatConfig returns what dialoguetui.ReadConfig reads Rune Agent's
// chats from, which ACP chats share so the two look and edit alike: own
// is extensions.rune-agent.config, empty without it, and host is c as
// Rune serves it to Rune Agent.
func (c ideConfig) agentChatConfig() (own, host config.Config) {
	if c.cfg == nil {
		return config.NopConfig(), config.NopConfig()
	}
	host = config.MapConfig(c.cfg)
	if p, ok := c.extensions()["rune-agent"]; ok {
		if cfg, ok := p.config(); ok {
			return cfg, host
		}
	}
	return config.NopConfig(), host
}

func (c ideConfig) extensions() map[string]extensionConfig {
	pConfigIfc, ok := c.cfg["extensions"]
	if !ok {
		return nil
	}
	pConfigMap, ok := pConfigIfc.(map[string]any)
	if !ok {
		c.errors["extensions"] = errors.New("invalid type")
		return nil
	}

	ret := make(map[string]extensionConfig)
	for id, pConfig := range pConfigMap {
		pcfg, ok := pConfig.(map[string]any)
		if !ok {
			c.errors["extensions."+id] = errors.New("invalid type")
			continue
		}
		ret[id] = extensionConfig{
			id:     id,
			parent: &c,
			cfg:    config.MapConfig(pcfg),
		}
	}

	return ret
}

// tutorialFiles returns the tutorial source paths, which the IDE reads from
// its own host, with $RUNE_DATADIR resolved against dataDir.
func (c ideConfig) tutorialFiles(dataDir string) map[string]string {
	raw, ok := c.cfg["tutorials"]
	if !ok {
		return nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		c.errors["tutorials"] = errors.New("invalid type")
		return nil
	}
	ret := make(map[string]string, len(m))
	for name, v := range m {
		p, ok := v.(string)
		if !ok {
			c.errors["tutorials."+name] = errors.New(
				"expected string path")
			continue
		}
		ret[name] = hostenv.ExpandDataDir(p, dataDir)
	}
	return ret
}

func (c extensionConfig) path() (string, bool) {
	path, err := c.cfg.GetString("path")
	if err != nil {
		return "", false
	}
	return path, true
}

func (c extensionConfig) config() (config.Config, bool) {
	cfg, err := c.cfg.GetMap("config")
	if err != nil {
		if err != config.ErrNotFound {
			errorID := fmt.Sprintf("extension.%s.config", c.id)
			c.parent.errors[errorID] = err
		}
		return nil, false
	}
	return config.MapConfig(cfg), true
}

func (c ideConfig) workspace() config.Config {
	if c.cfg == nil {
		return config.NopConfig()
	}
	cfg, ok := c.getConfig(config.MapConfig(c.cfg), "workspace")
	if ok {
		return cfg
	}
	return config.NopConfig()
}

// workspaceHome returns the configured home workspace path with
// environment variables expanded. It defaults to "~" when unset;
// callers are responsible for expanding the "~" shortcut against the
// user's home directory.
func (c ideConfig) workspaceHome() string {
	ws := c.workspace()
	home, err := ws.GetString("home")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace.home"] = err
		}
		return "~"
	}
	home = os.ExpandEnv(home)
	if home == "" {
		return "~"
	}
	return home
}

// workspaceSearch reports whether workspaces get a semantic search index.
// Regexp indexing is controlled independently by search.regex_enabled.
func (c ideConfig) workspaceSearch() bool {
	return c.searchConfig().Enabled
}

// workspaceRegexSearch defaults to true; disabling it makes regexp search
// scan files directly without disabling semantic or symbol indexing.
func (c ideConfig) workspaceRegexSearch() bool {
	enabled := true
	if c.cfg == nil {
		return enabled
	}
	if search, ok := c.getConfig(config.MapConfig(c.cfg), "search"); ok {
		overrideBool(search, "regex_enabled", &enabled)
	}
	return enabled
}

// workspaceSymbolsSearch defaults to true; disabling it keeps no symbol
// index: lookups by name scan the workspace, and searchfunc, searchvar
// and searchtype parse files directly.
func (c ideConfig) workspaceSymbolsSearch() bool {
	enabled := true
	if c.cfg == nil {
		return enabled
	}
	if search, ok := c.getConfig(config.MapConfig(c.cfg), "search"); ok {
		overrideBool(search, "symbols_enabled", &enabled)
	}
	return enabled
}

// fuzzySearchOptions returns the search.<key> options of a fuzzy finder,
// key being "file", "text" or "ast", empty when there are none.
func (c ideConfig) fuzzySearchOptions(key string) config.Config {
	if c.cfg == nil {
		return config.NopConfig()
	}
	search, ok := c.getConfig(config.MapConfig(c.cfg), "search")
	if !ok {
		return config.NopConfig()
	}
	opts, ok := c.getConfig(search, key)
	if !ok {
		return config.NopConfig()
	}
	return opts
}

// wallpaperStyleAttr returns the workspace attributes of key named with
// style before it, or of key when that is not set.
func (c ideConfig) wallpaperStyleAttr(style, key string) term.Attributes {
	if style != "" {
		if _, err := c.workspace().GetString(style + key); !errors.Is(err, config.ErrNotFound) {
			key = style + key
		}
	}
	return c.getConfigAttr("workspace", key, term.Attributes{})
}

func (c ideConfig) workspaceNotice() (path, literal, show string) {
	ws := c.workspace()
	notice, err := ws.GetConfig("notice")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace.notice"] = err
		}
		return "", "", ""
	}
	path = workspaceNoticeString(c, notice, "path")
	literal = workspaceNoticeString(c, notice, "literal")
	show = workspaceNoticeString(c, notice, "show")
	return
}

func workspaceNoticeString(c ideConfig, cfg config.Config, key string) string {
	v, err := cfg.GetString(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace.notice."+key] = err
		}
		return ""
	}
	return v
}

func (c ideConfig) workspaceHighlightTabChar() rune {
	def := browser.DefaultConfig().FocusTabHighlightChar
	cfg, ok := c.getConfig(config.MapConfig(c.cfg), "workspace")
	if !ok {
		return def
	}
	s, err := cfg.GetString("focus_tab_highlight_char")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["workspace.focus_tab_highlight_char"] = err
		}
		return def
	}
	// An explicitly empty string means: disable the highlight (no
	// rune is painted). Use the configured default only when the key
	// is absent — handled by ErrNotFound above.
	for _, r := range s {
		return r
	}
	return 0
}

func (c ideConfig) terminalDefaultAttr() term.Attributes {
	return c.getConfigAttr("terminal", "attr", term.Attributes{})
}

func (c ideConfig) terminalSelectionAttr() term.Attributes {
	return c.getConfigAttr("terminal", "selection_attr",
		term.Attributes{Attrs: term.AttrReverse})
}

func (c ideConfig) terminalNeedsAttentionAttr() term.Attributes {
	return c.getConfigAttr("terminal", "needs_attention_attr",
		term.Attributes{Attrs: term.AttrBlink})
}

func (c ideConfig) terminalDynamicTabName() bool {
	return c.terminalBool("dynamic_tab_name")
}

func (c ideConfig) terminal() (config.Config, bool) {
	if c.cfg == nil {
		return nil, false
	}
	cfg, ok := c.getConfig(config.MapConfig(c.cfg), "terminal")
	return cfg, ok
}

func (c ideConfig) terminalShell() (ret []string) {
	cfg, ok := c.terminal()
	if !ok {
		return
	}
	str, err := cfg.GetString("shell")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.shell"] = err
		}
	}
	return strings.Split(str, " ")
}

func (c ideConfig) terminalMaxLines() (ret int) {
	ret = vte.DefaultConfig().MaxLines
	cfg, ok := c.terminal()
	if !ok {
		return
	}
	ret, err := cfg.GetInt("max_lines")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.max_lines"] = err
		}
	}
	return ret
}

func (c ideConfig) terminalBellTrigger() (ret []byte) {
	cfg, ok := c.terminal()
	if !ok {
		return
	}
	retStr, err := cfg.GetString("bell_trigger")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.bell_trigger"] = err
		}
	} else {
		ret = []byte(retStr)
	}
	return
}

// terminalBellSound reads terminal.bell, the name of the sound a
// program ringing the bell plays; "" plays none.
func (c ideConfig) terminalBellSound() string {
	ret := *vte.DefaultConfig().BellSound.Load()
	cfg, ok := c.terminal()
	if !ok {
		return ret
	}
	bell, err := cfg.GetString("bell")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.bell"] = err
		}
		return ret
	}
	return bell
}

// soundEntries reads the top-level `sounds` map. In file paths,
// $RUNE_DATADIR names dataDir, other variables come from the process
// environment, and a file:// URI is reduced to its path.
func (c ideConfig) soundEntries(dataDir string) map[string]string {
	raw, ok := c.cfg[keySounds].(map[string]any)
	if !ok {
		return nil
	}
	ret := make(map[string]string, len(raw))
	for name, v := range raw {
		value, ok := v.(string)
		if !ok {
			continue
		}
		if strings.Contains(value, "/") {
			value = os.ExpandEnv(hostenv.ExpandDataDir(value, dataDir))
			if u, err := url.Parse(value); err == nil && u.Scheme == "file" {
				value = u.Path
			}
		}
		ret[name] = value
	}
	return ret
}

// applySounds replaces the entries of r with this config's sounds.
func (c ideConfig) applySounds(r *sounds.Registry, dataDir string) {
	if err := r.Set(c.soundEntries(dataDir)); err != nil {
		c.errors[keySounds] = err
	}
}

func (c ideConfig) initialTerminalCapacity() (ret int) {
	ret = 1
	cfg, ok := c.terminal()
	if !ok {
		return
	}
	res, err := cfg.GetInt("initial_reservoir")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.initial_reservoir"] = err
		}
		return
	}
	return res
}
func (c ideConfig) terminalBool(key string) (ret bool) {
	cfg, ok := c.terminal()
	if !ok {
		return
	}
	ret, err := cfg.GetBool(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("terminal.%s", key)] = err
		}
	}
	return ret
}

func (c ideConfig) terminalModal() (ret bool) {
	cfg, ok := c.terminal()
	if !ok {
		return c.terminalModalDefault()
	}
	val, err := cfg.GetBool("modal")
	if err != nil {
		if err == config.ErrNotFound {
			return c.terminalModalDefault()
		}
		c.errors["terminal.modal"] = err
		return false
	}
	return val
}

// terminalModalDefault resolves terminal.modal when it is not set: modal
// editors default to modal terminals, modeless editors to modeless. exo
// follows its configured fallback.
func (c ideConfig) terminalModalDefault() bool {
	return modalEditorMode(c.pkgEditorMode())
}

func (c ideConfig) terminalDebug() (ret bool) {
	return c.terminalBool("debug")
}

// terminalClipboardAccess reads terminal.clipboard.write and .read.
// Programs may write the clipboard unless told otherwise, since tools
// such as tmux and vim copy through it, but reading it hands whatever
// the user last copied to any program whose output reaches a
// terminal, so that is off until the user opts in.
func (c ideConfig) terminalClipboardAccess() vte.ClipboardAccess {
	ret := vte.DefaultConfig().ClipboardAccess
	cfg, ok := c.terminal()
	if !ok {
		return ret
	}
	clip, err := cfg.GetConfig("clipboard")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.clipboard"] = err
		}
		return ret
	}
	for key, dst := range map[string]*bool{"write": &ret.Write, "read": &ret.Read} {
		v, err := clip.GetBool(key)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors["terminal.clipboard."+key] = err
			}
			continue
		}
		*dst = v
	}
	return ret
}

func (c ideConfig) tabNameSeparator() (ret string) {
	ret = "  "
	cfg, ok := c.browser()
	if !ok {
		return
	}
	sep, err := cfg.GetString("tab_name_separator")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["browser.tab_name_separator"] = err
		}
		return
	}
	ret = sep
	return
}

// this is an internal optimization, no need to expose it
const defaultMinWidth = 30

func (c ideConfig) terminalConfig() vte.Config {
	ret := vte.DefaultConfig()
	ret.Attributes = c.terminalDefaultAttr()
	ret.SelectionAttributes = c.terminalSelectionAttr()
	ret.NeedsAttentionAttributes = c.terminalNeedsAttentionAttr()
	ret.DynamicTabName = c.terminalDynamicTabName()
	ret.MaxLines = c.terminalMaxLines()
	ret.Bell = c.terminalBellTrigger()
	ret.Modal = c.terminalModal()
	ret.Debug = c.terminalDebug()
	ret.CommandAndArgs = c.terminalShell()
	ret.Clipboard = c.clipboard()
	ret.ClipboardAccess = c.terminalClipboardAccess()
	ret.ScheduleNextTick = c.scheduleNextTick
	ret.Sounds = c.sounds
	ret.BellSound.Store(new(c.terminalBellSound()))
	ret.CellPixelSize = c.cellPixelSize
	ret.MinWidth = defaultMinWidth
	ret.Search = c.terminalSearchConfig()
	return ret
}

// tabStatusConfig reads terminal.status, which styles the decorations
// drawn on tabs whose program reported a status.
func (c ideConfig) tabStatusConfig() browser.TabStatusConfig {
	ret := browser.DefaultTabStatusConfig()
	cfg, ok := c.terminalStatus()
	if !ok {
		return ret
	}
	if spinner, err := cfg.GetString("spinner"); err == nil {
		ret.Spinner = []rune(spinner)
	} else if err != config.ErrNotFound {
		c.errors["terminal.status.spinner"] = err
	}
	if fps, err := cfg.GetInt("spinner_fps"); err == nil {
		ret.SpinnerFPS = fps
	} else if err != config.ErrNotFound {
		c.errors["terminal.status.spinner_fps"] = err
	}
	if icons, ok := c.getConfig(cfg, "icons"); ok {
		type field struct {
			key string
			dst *rune
		}
		blocked := map[string]programstatus.Kind{
			"permission": programstatus.KindPermission,
			"question":   programstatus.KindQuestion,
			"auth":       programstatus.KindAuth,
		}
		for key, kind := range blocked {
			r, err := icons.GetRune(key)
			if err != nil {
				if err != config.ErrNotFound {
					c.errors["terminal.status.icons."+key] = err
				}
				continue
			}
			ret.BlockedIcons[kind] = r
		}
		ret.BlockedIcons[programstatus.KindNone] = ret.BlockedIcons[programstatus.KindPermission]
		for _, f := range []field{{"done", &ret.DoneIcon}, {"error", &ret.ErrorIcon}} {
			r, err := icons.GetRune(f.key)
			if err != nil {
				if err != config.ErrNotFound {
					c.errors["terminal.status.icons."+f.key] = err
				}
				continue
			}
			*f.dst = r
		}
	}
	ret.ContentTab = c.tabStatusStyle(cfg, "content_tab", ret.ContentTab)
	ret.WorkspaceTab = c.tabStatusStyle(cfg, "workspace_tab", ret.WorkspaceTab)
	return ret
}

// tabStatusStyle reads terminal.status.<key>, keeping def for every
// setting it leaves out.
func (c ideConfig) tabStatusStyle(
	status config.Config, key string, def browser.TabStatusStyle,
) browser.TabStatusStyle {
	ret := def
	cfg, ok := c.getConfig(status, key)
	if !ok {
		return ret
	}
	prefix := "terminal.status." + key + "."
	if progress, err := cfg.GetBool("progress"); err == nil {
		ret.Progress = progress
	} else if err != config.ErrNotFound {
		c.errors[prefix+"progress"] = err
	}
	attrs := []struct {
		key string
		dst *term.Attributes
	}{
		{"idle_icon_attr", &ret.IdleIconAttr},
		{"working_icon_attr", &ret.WorkingIconAttr},
		{"working_done_attr", &ret.WorkingDoneAttr},
		{"blocked_attr", &ret.BlockedAttr},
		{"blocked_icon_attr", &ret.BlockedIconAttr},
		{"done_attr", &ret.DoneAttr},
		{"done_icon_attr", &ret.DoneIconAttr},
		{"error_attr", &ret.ErrorAttr},
		{"error_icon_attr", &ret.ErrorIconAttr},
	}
	for _, a := range attrs {
		attr, err := config.GetAttributes(cfg, a.key)
		if err != nil {
			if err != config.ErrNotFound {
				c.errors[prefix+a.key] = err
			}
			continue
		}
		*a.dst = attr
	}
	return ret
}

func (c ideConfig) terminalStatus() (config.Config, bool) {
	cfg, ok := c.terminal()
	if !ok {
		return nil, false
	}
	return c.getConfig(cfg, "status")
}

// statusInboxStyle reads program_status, which styles the status inbox.
// Its marker takes what program_status.marker_attr leaves unset of the
// marker of the focused tab, browser.focus_tab_highlight_attr, but its
// background, which is the selection's. Its focus block, over it, styles
// the inbox while its window holds the focus.
func (c ideConfig) statusInboxStyle() idestatus.InboxStyle {
	const name = "program_status"
	var cfg config.Config
	if c.cfg != nil {
		cfg, _ = c.getConfig(config.MapConfig(c.cfg), name)
	}
	ret := c.statusInboxStyleOf(cfg, name)
	if cfg == nil {
		return ret
	}
	switch focus, err := tconfig.FocusOverlay(cfg, "focus"); {
	case err == nil:
		focused := c.statusInboxStyleOf(focus, name+".focus")
		ret.Focus = &focused
	case !errors.Is(err, config.ErrNotFound):
		c.errors[name+".focus"] = err
	}
	return ret
}

// statusInboxStyleOf reads the inbox style of cfg, a program_status
// section, which is nil when there is none, reporting errors under name.
func (c ideConfig) statusInboxStyleOf(cfg config.Config, name string) idestatus.InboxStyle {
	ret := idestatus.DefaultInboxStyle()
	ret.MarkerAttr = c.highlightTabAttr()
	ret.MarkerAttr.Bg = term.ColorDefault
	if cfg == nil {
		return ret
	}
	prefix := name + "."
	if marker, err := cfg.GetRune("marker"); err == nil {
		ret.Marker = marker
	} else if err != config.ErrNotFound {
		c.errors[prefix+"marker"] = err
	}
	if attr, err := config.GetAttributes(cfg, "marker_attr"); err == nil {
		ret.MarkerAttr = term.AttributesUnion(ret.MarkerAttr, attr)
	} else if err != config.ErrNotFound {
		c.errors[prefix+"marker_attr"] = err
	}
	if arrow, err := cfg.GetRune("more_below"); err == nil {
		ret.MoreBelow = arrow
	} else if err != config.ErrNotFound {
		c.errors[prefix+"more_below"] = err
	}
	c.cellSides(cfg, "sidebar_margin", name,
		outsetSide{&ret.SidebarMargin.Top, "top"},
		outsetSide{&ret.SidebarMargin.Left, "left"},
		outsetSide{&ret.SidebarMargin.Bottom, "bottom"},
		outsetSide{&ret.SidebarMargin.Right, "right"},
	)
	for _, a := range []struct {
		key string
		dst *term.Attributes
	}{
		{"selected_attr", &ret.SelectedAttr},
		{"hover_attr", &ret.HoverAttr},
		{"workspace_attr", &ret.WorkspaceAttr},
		{"workspace_highlight_attr", &ret.WorkspaceHighlightAttr},
		{"progress_attr", &ret.ProgressAttr},
		{"progress_done_attr", &ret.ProgressDoneAttr},
		{"progress_remaining_attr", &ret.ProgressRemainingAttr},
		{"progress_remaining_selected_attr", &ret.ProgressRemainingSelectedAttr},
		{"progress_label_attr", &ret.ProgressLabelAttr},
		{"more_below_attr", &ret.MoreBelowAttr},
		{"sidebar_attr", &ret.SidebarAttr},
		{"placeholder_attr", &ret.PlaceholderAttr},
	} {
		if attr, err := config.GetAttributes(cfg, a.key); err == nil {
			*a.dst = attr
		} else if err != config.ErrNotFound {
			c.errors[prefix+a.key] = err
		}
	}
	if bar, err := cfg.GetString("progress_bar"); err == nil {
		if chars, err := parseProgressBarCharSet(bar); err == nil {
			ret.ProgressBar = chars
		} else {
			c.errors[prefix+"progress_bar"] = err
		}
	} else if err != config.ErrNotFound {
		c.errors[prefix+"progress_bar"] = err
	}
	var images browser.PromptImages
	if c.buttonImages(cfg, "images", name, &images.Outset,
		buttonImageSlot{&images.Idle, "idle", 0},
		buttonImageSlot{&images.Selected, "selected", imageuri.StateSelected},
		buttonImageSlot{&images.Hover, "hover", imageuri.StateHovered},
	) {
		ret.Images = images
	}
	ret.MarkerGraphics = c.lineGraphics(cfg, "marker_graphics", name, "top", "vertical", "bottom")
	var bar idestatus.ProgressBarGraphics
	if err := tconfig.GetGraphics(cfg, "progress_bar_graphics", &bar.Overlay,
		tconfig.GraphicsSlot{Key: "left", URI: &bar.Left},
		tconfig.GraphicsSlot{Key: "filled", URI: &bar.Filled},
		tconfig.GraphicsSlot{Key: "empty", URI: &bar.Empty},
		tconfig.GraphicsSlot{Key: "right", URI: &bar.Right},
	); err != nil {
		c.errors[prefix+"progress_bar_graphics"] = err
	} else {
		ret.ProgressBarGraphics = bar
	}
	return ret
}

// parseProgressBarCharSet reads a progress bar from its left end, what is
// done of it, what is not, and its right end, as the console's ╢░_╟, each
// one cell wide.
func parseProgressBarCharSet(s string) (component.ProgressBarCharSet, error) {
	chars := []rune(s)
	if len(chars) != 4 {
		return component.ProgressBarCharSet{}, fmt.Errorf(
			"%q: expected 4 characters, the left end, done, not done and the right end, as in %q",
			s, "╢░_╟")
	}
	for _, r := range chars {
		if graphemecluster.StringWidth(string(r)) != 1 {
			return component.ProgressBarCharSet{}, fmt.Errorf("%q: %q is not one cell wide", s, r)
		}
	}
	return component.ProgressBarCharSet{Left: chars[0], Filled: chars[1], Empty: chars[2], Right: chars[3]}, nil
}

// tabStatusEnabled reads terminal.status.enabled; a disabled status
// leaves tabs undecorated and raises no notifications.
func (c ideConfig) tabStatusEnabled() bool {
	cfg, ok := c.terminalStatus()
	if !ok {
		return true
	}
	enabled, err := cfg.GetBool("enabled")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.status.enabled"] = err
		}
		return true
	}
	return enabled
}

// tabStatusConfigFor returns the tab status styling cfg asks for, or
// no styling at all when terminal.status is disabled.
func tabStatusConfigFor(cfg ideConfig) browser.TabStatusConfig {
	if !cfg.tabStatusEnabled() {
		return browser.TabStatusConfig{}
	}
	return cfg.tabStatusConfig()
}

// statusNotifyConfig returns what tabStatusNotifyConfig selects, or
// nothing when terminal.status is disabled.
func (c ideConfig) statusNotifyConfig() idestatus.NotifyConfig {
	if !c.tabStatusEnabled() {
		return idestatus.NotifyConfig{}
	}
	return c.tabStatusNotifyConfig()
}

// tabStatusNotifyConfig reads terminal.status.notify, the states a tab
// entering raises a notification for when it is out of sight, and
// terminal.status.notify_interval, the minimum time between two
// notifications for the same tab, and program_status.sounds, the sound
// entering each state plays.
func (c ideConfig) tabStatusNotifyConfig() idestatus.NotifyConfig {
	ret := idestatus.DefaultNotifyConfig()
	ret.Sounds = c.programStatusSounds(ret.Sounds)
	cfg, ok := c.terminalStatus()
	if !ok {
		return ret
	}
	if names, err := getStringSlice(cfg, "notify"); err == nil {
		states := make(map[programstatus.State]bool, len(names))
		for _, name := range names {
			if state, ok := statusStateNamed(name); ok {
				states[state] = true
			} else {
				c.errors["terminal.status.notify"] = fmt.Errorf(
					"unknown state %q: expected blocked, error, done or working", name)
			}
		}
		ret.States = states
	} else if err != config.ErrNotFound {
		c.errors["terminal.status.notify"] = err
	}
	if d, err := config.GetDuration(cfg, "notify_interval", ret.Interval); err == nil {
		ret.Interval = d
	} else if err != config.ErrNotFound {
		c.errors["terminal.status.notify_interval"] = err
	}
	return ret
}

// programStatusSounds reads program_status.sounds, which maps a state to
// the name of the sound a program entering it plays, or "" for none,
// over defaults. It skips what validateProgramStatusSounds reports.
func (c ideConfig) programStatusSounds(
	defaults map[programstatus.State]string,
) map[programstatus.State]string {
	ret := make(map[programstatus.State]string, len(defaults))
	maps.Copy(ret, defaults)
	status, _ := c.cfg[keyProgramStatus].(map[string]any)
	entries, _ := status[keyProgramStatusSounds].(map[string]any)
	for key, v := range entries {
		state, ok := statusStateNamed(key)
		name, isString := v.(string)
		if ok && isString {
			ret[state] = name
		}
	}
	return ret
}

// statusStateNamed returns the state called name among those a program
// entering is notified of: blocked, error, done and working.
func statusStateNamed(name string) (programstatus.State, bool) {
	switch name {
	case "blocked":
		return programstatus.Blocked, true
	case "error":
		return programstatus.Error, true
	case "done":
		return programstatus.Done, true
	case "working":
		return programstatus.Working, true
	}
	return programstatus.Idle, false
}

// terminalSearchConfig derives the terminal's scrollback search from
// the standard editor's search theme so both prompts look alike.
// terminal.search.find_key overrides the key that opens it, defaulting
// to the standard editor's find_key when not set.
func (c ideConfig) terminalSearchConfig() vte.SearchConfig {
	// the terminal draws the box as an overlay of its own, so it has no
	// window manager to hand over: only the theme is reused
	std := c.standardSearchConfig(nil)
	ret := vte.SearchConfig{
		Config: searchbox.Config{
			Editor:  standard.Editor(),
			FindKey: std.FindKey,
			// flush against the top edge, since the terminal draws the box
			// itself rather than centering it in a floating window
			PaddingTop:      0,
			Attr:            std.Attr,
			InputAttr:       std.InputAttr,
			PlaceholderAttr: std.PlaceholderAttr,
			FrameAttr:       std.FrameAttr,
			FocusFrameAttr:  std.FocusFrameAttr,
			ButtonAttr:      std.ButtonAttr,
			ButtonHoverAttr: std.ButtonHoverAttr,
		},
		MatchAttr:        std.MatchAttr,
		CurrentMatchAttr: c.terminalSelectionAttr(),
	}
	cfg, ok := c.terminal()
	if !ok {
		return ret
	}
	searchCfg, err := cfg.GetConfig("search")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.search"] = err
		}
		return ret
	}
	configured, err := searchCfg.GetString("find_key")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.search.find_key"] = err
		}
		return ret
	}
	parsed, err := c.parseRuneKey(configured)
	if err != nil {
		c.errors["terminal.search.find_key"] = err
		return ret
	}
	ret.FindKey = parsed
	return ret
}

func (c ideConfig) pluginBarBackgroundColor(def term.Color) (bg term.Color) {
	return c.pluginAttr(term.Attributes{Bg: def}, "bar_background_attr").Bg
}

func (c ideConfig) pluginStatusSuccessColor(def term.Color) (fg term.Color) {
	return c.pluginAttr(term.Attributes{Fg: def}, "status_success_attr").Fg
}

func (c ideConfig) pluginStatusErrorColor(def term.Color) (fg term.Color) {
	return c.pluginAttr(term.Attributes{Fg: def}, "status_error_attr").Fg
}

func (c ideConfig) pluginAttr(def term.Attributes, key string) (bg term.Attributes) {
	bg = def
	if c.cfg == nil {
		return
	}
	cfg, ok := c.terminal()
	if !ok {
		return
	}
	cfg, ok = c.getConfig(cfg, "plugin")
	if !ok {
		return
	}
	cfgAttr, err := config.GetAttributes(cfg, key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("terminal.plugin.%s", key)] = err
		}
		return
	}
	bg = cfgAttr
	return
}

func (c ideConfig) pluginString(def, key string) (ret string) {
	ret = def
	if c.cfg == nil {
		return
	}
	cfg, ok := c.terminal()
	if !ok {
		return
	}
	cfg, ok = c.getConfig(cfg, "plugin")
	if !ok {
		return
	}
	str, err := cfg.GetString(key)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors[fmt.Sprintf("terminal.plugin.%s", key)] = err
		}
		return
	}
	ret = str
	return
}

func (c ideConfig) pluginAnimationFrames(def []string) (ret []string) {
	ret = def
	str := c.pluginString("", "animation")
	if str == "" {
		return
	}
	ret = strings.Split(str, "")
	return
}

func (c ideConfig) pluginStatusErrorIcon(def string) (ret string) {
	ret = def
	str := c.pluginString(def, "status_error_icon")
	if str == "" {
		return
	}
	ret = str
	return
}

func (c ideConfig) pluginStatusSuccessIcon(def string) (ret string) {
	ret = def
	str := c.pluginString(def, "status_success_icon")
	if str == "" {
		return
	}
	ret = str
	return
}

func (c ideConfig) pluginBarLayout(def []plugin.BarComponent) (ret []plugin.BarComponent) {
	ret = def
	layoutStr := c.pluginString("", "bar_layout")
	if layoutStr == "" {
		return
	}
	layout, err := plugin.ParseBarLayout(layoutStr)
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.plugin.bar_layout"] = err
		}
		return
	}
	ret = layout
	return
}

func (c ideConfig) pluginAlignBottom(def bool) (ret bool) {
	ret = def
	if c.cfg == nil {
		return
	}
	cfg, ok := c.terminal()
	if !ok {
		return
	}
	cfg, ok = c.getConfig(cfg, "plugin")
	if !ok {
		return
	}
	do, err := cfg.GetBool("bar_align_bottom")
	if err != nil {
		if err != config.ErrNotFound {
			c.errors["terminal.plugin.bar_align_bottom"] = err
		}
		return
	}
	ret = do
	return
}

func (c ideConfig) pluginBarConfig() plugin.BarConfig {
	ret := plugin.DefaultBarConfig()
	ret.BackgroundColor = c.pluginBarBackgroundColor(ret.BackgroundColor)
	ret.StatusAnimationFrames = c.pluginAnimationFrames(ret.StatusAnimationFrames)
	ret.StatusErrorIcon = c.pluginStatusErrorIcon(ret.StatusErrorIcon)
	ret.StatusErrorColor = c.pluginStatusErrorColor(ret.StatusErrorColor)
	ret.StatusSuccessIcon = c.pluginStatusSuccessIcon(ret.StatusSuccessIcon)
	ret.StatusSuccessColor = c.pluginStatusSuccessColor(ret.StatusSuccessColor)
	ret.AlignBottom = c.pluginAlignBottom(ret.AlignBottom)
	ret.Layout = c.pluginBarLayout(ret.Layout)
	return ret
}

// decodeConfig decodes a rune configuration document from r as YAML.
// See decodeConfigFile for the filename-aware variant used by the runtime.
func decodeConfig(r io.Reader) (cfg map[string]any, err error) {
	return decodeConfigFile(r, "")
}

func isStarlarkConfigFilename(filename string) bool {
	return strings.HasSuffix(strings.ToLower(filename), ".star")
}

// decodeConfigFile decodes a rune configuration document from r using the
// filename extension to choose the decoder: `.star` uses Starlark, everything
// else uses YAML.
func decodeConfigFile(r io.Reader, filename string) (cfg map[string]any, err error) {
	src, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if isStarlarkConfigFilename(filename) {
		cfg, err = decodeStarlarkConfig(starlarkConfigSource{
			src:      src,
			filename: filename,
		})
		if err != nil {
			return nil, err
		}
		foldVimSection(cfg, nil)
		return cfg, nil
	}
	cfg = make(map[string]any)
	if err := yaml.NewDecoder(bytes.NewReader(src)).Decode(&cfg); err != nil {
		return nil, err
	}
	foldVimSection(cfg, nil)
	return cfg, nil
}

// foldVimSection resolves the vim editor settings of a decoded config file,
// which may spell the section editor.vim, editor.modal (its name before
// editor.mode "modal" became "vim"), or both, into identical sections under
// both names. That way the file overrides earlier files whichever spelling
// each used, and later config.star scripts may mutate either. editor.vim
// wins wherever both spellings set a key, and wholesale when it is not a
// map, so the accessors report it.
//
// base is the tree a Starlark overlay mutated in place, or nil. The overlay
// starts with base's section under both names, so only the keys it changed
// under editor.vim count; otherwise the untouched copy would revert edits
// made through editor.modal.
func foldVimSection(cfg, base map[string]any) {
	editor, ok := cfg["editor"].(map[string]any)
	if !ok {
		return
	}
	modalVal, hasModal := editor[editorSectionModal]
	vimVal, hasVim := editor[editorSectionVim]
	if !hasModal && !hasVim {
		return
	}
	modal, modalIsMap := modalVal.(map[string]any)
	vim, vimIsMap := vimVal.(map[string]any)
	var folded any
	switch {
	case hasVim && !vimIsMap:
		folded = vimVal
	case !hasVim && !modalIsMap:
		folded = modalVal
	default:
		var baseVim map[string]any
		if baseEditor, ok := base["editor"].(map[string]any); ok {
			baseVim, _ = baseEditor[editorSectionVim].(map[string]any)
		}
		merged := map[string]any{}
		overlayChangedKeys(merged, modal, nil)
		overlayChangedKeys(merged, vim, baseVim)
		folded = merged
	}
	editor[editorSectionVim] = folded
	editor[editorSectionModal] = copyConfigValue(folded)
}

// overlayChangedKeys deep-merges into dst every key of src whose value
// differs from the same key in base.
func overlayChangedKeys(dst, src, base map[string]any) {
	for key, val := range src {
		baseVal, inBase := base[key]
		if inBase && reflect.DeepEqual(val, baseVal) {
			continue
		}
		srcMap, srcOK := val.(map[string]any)
		dstMap, dstOK := dst[key].(map[string]any)
		if srcOK && dstOK {
			baseMap, _ := baseVal.(map[string]any)
			overlayChangedKeys(dstMap, srcMap, baseMap)
			continue
		}
		dst[key] = copyConfigValue(val)
	}
}

func copyConfigValue(val any) any {
	switch t := val.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, v := range t {
			out[k] = copyConfigValue(v)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, v := range t {
			out[i] = copyConfigValue(v)
		}
		return out
	default:
		return val
	}
}

// decodeOverlayConfigFile decodes an override document that may not
// include other files, a workspace config, and deep-merges it onto base,
// identically for both Starlark and YAML. A top-level rebind in Starlark
// (config = {...}) is treated as a fresh overlay, not a replacement,
// mirroring YAML semantics. A YAML include key is an error, and the
// Starlark include function is undefined.
func decodeOverlayConfigFile(
	r io.Reader, filename string, base map[string]any,
) (map[string]any, error) {
	src, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if isStarlarkConfigFilename(filename) {
		overrides, err := decodeStarlarkConfig(starlarkConfigSource{
			src:      src,
			filename: filename,
			base:     base,
		})
		if err != nil {
			if errors.Is(err, starlarkconfig.ErrMissingConfig) {
				return base, nil
			}
			return nil, err
		}
		foldVimSection(overrides, base)
		overrideConfig(base, overrides)
		return base, nil
	}
	overrides := make(map[string]any)
	if err := yaml.NewDecoder(bytes.NewReader(src)).Decode(&overrides); err != nil {
		return nil, err
	}
	if _, ok := overrides[includeKey]; ok {
		return nil, fmt.Errorf("%s is not allowed in %s", includeKey, filename)
	}
	foldVimSection(overrides, nil)
	overrideConfig(base, overrides)
	return base, nil
}

func reloadConfig(
	configFilePath, dataDir string, logo *Logo,
	defaultConfig DefaultConfig,
	player sounds.Player, scheduleNextTick func(func()) bool,
) (ret ideConfig, err error) {
	err = loadConfig(&ret, configFilePath, dataDir,
		logo, defaultConfig, player,
		scheduleNextTick)
	return
}

// maxWorkspaceConfigSize bounds the workspace config the user is asked to
// review before it applies: real ones are a few lines, and a larger file
// can't be reviewed in a prompt.
const maxWorkspaceConfigSize = 64 << 10

// loadWorkspaceConfig overlays the workspace's filename onto c once trust
// approves its exact contents. Nothing in the file is evaluated before
// that, and c is left untouched unless the whole overlay decodes and
// validates. A missing or unreadable file is not an error and is not
// offered to trust; a file over maxWorkspaceConfigSize is an error and is
// not offered either. applied is the contents overlaid onto c, nil when
// nothing was.
func loadWorkspaceConfig(
	filename string, cwd workspace.Workspace, c *ideConfig,
	trust func(contents []byte) (bool, error),
) (applied []byte, isConfigErr bool, err error) {
	f, err := cwd.OpenFile(filename, os.O_RDONLY, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("failed to open local '%s': %v", filename, err)
	}
	defer f.Close()

	contents, err := io.ReadAll(io.LimitReader(f, maxWorkspaceConfigSize+1))
	if err != nil {
		return nil, false, fmt.Errorf("read '%s': %w", filename, err)
	}
	if len(contents) > maxWorkspaceConfigSize {
		return nil, false, fmt.Errorf("'%s' is larger than %d KiB, so it is ignored",
			filename, maxWorkspaceConfigSize>>10)
	}
	trusted, err := trust(contents)
	if err != nil {
		return nil, false, fmt.Errorf("trust '%s': %w", filename, err)
	}
	if !trusted {
		return nil, false, nil
	}
	if isConfigErr, err := overlayWorkspaceConfig(contents, filename, c); err != nil {
		return nil, isConfigErr, err
	}
	return contents, false, nil
}

// overlayWorkspaceConfig overlays contents, those of the workspace config
// filename, onto c. c is left untouched unless the whole overlay decodes
// and validates; isConfigErr reports that it did not decode.
func overlayWorkspaceConfig(
	contents []byte, filename string, c *ideConfig,
) (isConfigErr bool, err error) {
	cfg, err := decodeOverlayConfigFile(bytes.NewReader(contents), filename,
		copyConfigValue(c.cfg).(map[string]any))
	if err != nil {
		return true, err
	}
	if err := validateConfig(cfg); err != nil {
		return false, fmt.Errorf("validate config: %w", err)
	}
	c.cfg = cfg
	return false, nil
}

// NOTE: it's imperative that this function populates c with sane defaults even in the event
// of an error.
//
// dataDir is the data directory $RUNE_DATADIR names in include paths and
// whose etc directory holds package configs; empty means the directory of
// configPath.
func loadConfig(
	c *ideConfig, configPath, dataDir string,
	logo *Logo,
	defaultConfig DefaultConfig,
	player sounds.Player, scheduleNextTick func(func()) bool,
) (err error) {
	initDefaultConfig(c, logo, player, scheduleNextTick,
		configPath)

	cfg, err := decodeDefaultConfig(defaultConfig)
	if err != nil {
		panic(err)
	}

	initConfig(c, cfg, logo, player,
		scheduleNextTick, configPath)

	if err := loadFileConfig(c, configPath, dataDir); err != nil {
		return err
	}

	err = validateConfig(c.cfg)
	if err != nil {
		return fmt.Errorf("validate config: %w", err)
	}
	return nil
}

func decodeDefaultConfig(d DefaultConfig) (map[string]any, error) {
	src := []byte(d.src)
	cfg, err := decodeStarlarkConfig(starlarkConfigSource{
		src:      src,
		filename: "rune.star",
		params: map[string]any{
			"mode": map[bool]string{true: editorModeVim, false: editorModeStandard}[d.modal],
			"tui":  d.tui,
		},
	})
	if err != nil {
		return nil, err
	}
	foldVimSection(cfg, nil)
	return cfg, nil
}

// loadFileConfig layers the config file at configPath and the files it
// includes onto c. A missing configPath leaves c as it is. Problems that
// do not stop the load are recorded in c.errors.
func loadFileConfig(c *ideConfig, configPath, dataDir string) (err error) {
	if dataDir == "" {
		dataDir = filepath.Dir(configPath)
	}
	loader := newIncludeLoader(dataDir, func(key string, err error) {
		c.errors[key] = err
	})
	cfg, err := loader.overlayRoot(configPath, c.cfg)
	if err != nil {
		return err
	}
	c.cfg = cfg
	c.includedFiles = loader.files
	return nil
}

func filepathCompleter(c *text.Component) command.Completer {
	return command.FilePathCompleter(c.Workspace())
}

func dirCompleter(c *text.Component) command.Completer {
	return command.DirsCompleter(c.Workspace())
}

// historyCompleter returns a factory that exposes the given accessor as
// a Completer. The accessor must be non-nil — see commandAliases for the
// invariant.
func historyCompleter(acc command.HistoryAccessor) func(*text.Component) command.Completer {
	if acc == nil {
		panic("historyCompleter: nil HistoryAccessor")
	}
	c := command.HistoryCompleter(acc)
	return func(*text.Component) command.Completer { return c }
}

func staticOptionsCompleter(options []string) func(*text.Component) command.Completer {
	return func(c *text.Component) command.Completer {
		return command.FuncCompleter(func(context.Context, []string) (
			iterator.Iterator[string], string, error,
		) {
			return iterator.FromSlice(options), "", nil
		})
	}
}

// completerPlaceholders maps the recognized {name} placeholders in an
// alias completer entry to their factory. The "history" placeholder is
// resolved against the supplied HistoryAccessor.
func completerPlaceholders(
	history command.HistoryAccessor,
) map[string]func(*text.Component) command.Completer {
	return map[string]func(*text.Component) command.Completer{
		"file":        filepathCompleter,
		"files":       filepathCompleter,
		"dir":         dirCompleter,
		"dirs":        dirCompleter,
		"directory":   dirCompleter,
		"directories": dirCompleter,
		"history":     historyCompleter(history),
	}
}

// parsePlaceholder returns the factory for `{name}` and true when v is a
// recognized placeholder, the literal placeholder name (or empty) and a
// non-nil error when v is a `{...}` value with an unknown name, or nil and
// false when v is not a placeholder.
func parsePlaceholder(
	v string,
	placeholders map[string]func(*text.Component) command.Completer,
) (func(*text.Component) command.Completer, string, bool) {
	t := strings.TrimSpace(v)
	if !strings.HasPrefix(t, "{") || !strings.HasSuffix(t, "}") {
		return nil, "", false
	}
	name := strings.TrimSpace(t[1 : len(t)-1])
	factory, ok := placeholders[strings.ToLower(name)]
	return factory, name, ok
}

// parseAliasCompleter parses an alias completer YAML value and returns the
// ordered list of factories. Single-string values continue to support the
// existing keywords ("files", "dirs", "history") as well as the new
// {name} placeholder syntax. List values may mix placeholders, external
// commands ("! cmd"), and bare strings (treated as static options). Lists
// of bare strings only continue to behave as a single static-options
// completer for backwards compatibility.
func parseAliasCompleter(
	name string, v any, history command.HistoryAccessor,
) ([]func(*text.Component) command.Completer, error) {
	placeholders := completerPlaceholders(history)
	switch ttp := v.(type) {
	case string:
		t := strings.TrimSpace(ttp)
		switch t {
		case "files":
			return []func(*text.Component) command.Completer{filepathCompleter}, nil
		case "dirs":
			return []func(*text.Component) command.Completer{dirCompleter}, nil
		case "history":
			return []func(*text.Component) command.Completer{historyCompleter(history)}, nil
		}
		if factory, ph, ok := parsePlaceholder(t, placeholders); ok {
			return []func(*text.Component) command.Completer{factory}, nil
		} else if ph != "" {
			return nil, fmt.Errorf(
				"invalid value for command.%s.%s.completer: "+
					"unknown placeholder {%s}",
				keyCommandAliases, name, ph)
		}
		if !strings.HasPrefix(t, "!") {
			return nil, fmt.Errorf(
				"invalid value for command.%s.%s.completer: "+
					"expected 'history', 'files', 'dirs', a {placeholder}, "+
					"a command starting with '!', or a list of completion options",
				keyCommandAliases, name)
		}
		return []func(*text.Component) command.Completer{
			commandCompleter(strings.TrimPrefix(t, "!")),
		}, nil
	case []any:
		strs := make([]string, 0, len(ttp))
		var typeErr error
		hasPlaceholderOrCmd := false
		for _, item := range ttp {
			s, isStr := item.(string)
			if !isStr {
				typeErr = multierr.Append(typeErr, fmt.Errorf(
					"invalid value type for option in command.%s.%s.completer: "+
						"expected string or list of strings",
					keyCommandAliases, name))
				continue
			}
			strs = append(strs, s)
			t := strings.TrimSpace(s)
			if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "!") {
				hasPlaceholderOrCmd = true
			}
		}
		if typeErr != nil {
			return nil, typeErr
		}
		if !hasPlaceholderOrCmd {
			// preserve current behavior: list of bare strings is a single
			// static-options completer.
			return []func(*text.Component) command.Completer{
				staticOptionsCompleter(strs),
			}, nil
		}
		var factories []func(*text.Component) command.Completer
		var staticBuf []string
		flushStatic := func() {
			if len(staticBuf) == 0 {
				return
			}
			opts := make([]string, len(staticBuf))
			copy(opts, staticBuf)
			factories = append(factories, staticOptionsCompleter(opts))
			staticBuf = staticBuf[:0]
		}
		var parseErr error
		for _, s := range strs {
			t := strings.TrimSpace(s)
			if factory, ph, ok := parsePlaceholder(t, placeholders); ok {
				flushStatic()
				factories = append(factories, factory)
				continue
			} else if ph != "" {
				parseErr = multierr.Append(parseErr, fmt.Errorf(
					"invalid value for command.%s.%s.completer: "+
						"unknown placeholder {%s}",
					keyCommandAliases, name, ph))
				continue
			}
			if strings.HasPrefix(t, "!") {
				flushStatic()
				factories = append(factories,
					commandCompleter(strings.TrimPrefix(t, "!")))
				continue
			}
			staticBuf = append(staticBuf, s)
		}
		flushStatic()
		if parseErr != nil {
			return nil, parseErr
		}
		return factories, nil
	default:
		return nil, fmt.Errorf(
			"invalid value type for command.%s.%s.completer",
			keyCommandAliases, name)
	}
}

func commandCompleter(cmdstr string) func(c *text.Component) command.Completer {
	return func(c *text.Component) command.Completer {
		cmdAndArgs := strings.Split(cmdstr, " ")
		return command.OutputLinesCompleter(
			c.Workspace(), cmdAndArgs, cmdenv.Lookup(c.EnvSource()))
	}
}

func defaultNotificationsConfig() notifications.Config {
	return notifications.Config{
		AutoClose:            5 * time.Second,
		ProgressBar:          true,
		Width:                50,
		Attributes:           term.Attributes{},
		BackgroundAttributes: term.Attributes{},
		FrameCharSet:         component.FrameCharSetDefault(),
		Interrupter:          term.NopInterrupter(),
	}
}
