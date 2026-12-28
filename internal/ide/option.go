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
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/document"
	"github.com/unstablebuild/blue/release"
	"github.com/unstablebuild/blue/release/docrelease"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/extensionapi"
	"github.com/unstablebuild/rune-go-sdk/api/schemeapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	yaml "gopkg.in/yaml.v3"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/extension"
	"unstable.build/rune/internal/extension/extensionv2"
	"unstable.build/rune/internal/handler/command"
	"unstable.build/rune/internal/ide/ideauthorizer"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/sounds"
	"unstable.build/rune/internal/text"
)

// Option is a configuration option for an IDE.
type Option func(*options)

// Extension represents a built-in extension executable.
type Extension struct {
	// ID should be a unique representation of the logical
	// extension.
	ID string

	// CmdAndArgs is the path to the executable.
	CmdAndArgs string

	// Config is the configuration for the extension.
	Config config.Config
}

// WithLocker returns an option that sets locker
// as the event loop locker to synchronize access
// to resources against extension goroutines.
//
// The default is nop locker, so no synchronization.
func WithLocker(locker sync.Locker) Option {
	return func(opts *options) {
		opts.locker = locker
	}
}

// WithDispatchOnPreview determines a list of commands
// that should be dispatched as user is scrolling down the list of completions.
func WithDispatchOnPreview(cmd string, fn previewFunc) Option {
	return func(opts *options) {
		if opts.dispatchOnPreview == nil {
			opts.dispatchOnPreview = make(map[string]previewFunc)
		}
		opts.dispatchOnPreview[cmd] = fn
	}
}

// WithPublishEvent sets the EventPublisher of the IDE.
// The given EventPublisher must be safe for concurrent use.
func WithPublishEvent(p EventPublisher) Option {
	return func(opts *options) {
		opts.publishEvent = p
	}
}

// WithReleaseManager sets the release.Manager of the IDE.
func WithReleaseManager(m release.Manager) Option {
	return func(opts *options) {
		opts.releaseManager = m
	}
}

// WithConfigChangeHook installs a hook invoked, off the event loop, when
// the user config was reloaded and differs from the one in effect: after
// a package wrote its config and when a config file changes on disk. The
// hook applies what the IDE cannot to the running process and reports the
// paths it made live. It runs before the IDE starts the extensions the
// change added.
func WithConfigChangeHook(
	hook func(ConfigChange) (ConfigChangeResult, error),
) Option {
	return func(opts *options) {
		opts.configChangeHook = hook
	}
}

// WithColorThemePreview installs how the IDE shows the color theme
// name, one of gui.themes, while the user considers it. preview returns
// what shows again the one shown before, which may be called any number
// of times, or reports false, showing nothing, for a color theme it
// does not have. Both run on the event loop. Without it, a package
// install that adds color themes does not offer them.
func WithColorThemePreview(preview func(name string) (restore func(), ok bool)) Option {
	return func(opts *options) {
		opts.colorThemePreview = preview
	}
}

// WithExtensionsRunner sets the Extensions facility of this IDE.
// The default is no extension runner.
func WithExtensionsRunner(p ExtensionsRunner) Option {
	return func(opts *options) {
		opts.extensionRunner = p
	}
}

// WithWatchedFilesChangeHook installs a hook invoked with the number of
// changed files each time the agent-facing LSP receives a
// workspace/didChangeWatchedFiles notification. Filesystem watcher events
// do not travel this path and are therefore not reported.
func WithWatchedFilesChangeHook(hook func(int)) Option {
	return func(opts *options) {
		opts.watchedFilesChangeHook = hook
	}
}

// WithWindowTitleHook installs a hook invoked with the title for the OS
// window that shows the IDE, each time the IDE lays its workspaces out: the
// name of the focused workspace, or "" while none is focused. Most calls
// repeat the title of the call before. The hook runs with the locker of
// WithLocker held, on the event loop or off it.
func WithWindowTitleHook(hook func(title string)) Option {
	return func(opts *options) {
		opts.windowTitleHook = hook
	}
}

// WithCommandDispatchHook installs a hook invoked once for every editor
// command that is dispatched, whether it came from the command prompt or a
// key binding. Aliases report each expanded step.
func WithCommandDispatchHook(hook func()) Option {
	return func(opts *options) {
		opts.commandDispatchHook = hook
	}
}

// WithExtension adds Extension to the IDE's built-in extensions.
func WithExtension(p Extension) Option {
	return func(opts *options) {
		if _, ok := opts.extensions[p.ID]; ok {
			panic("built-in extension with same ID already registered")
		}
		opts.extensions[p.ID] = p
	}
}

// WithScheme registers a custom workspace scheme on the IDE's
// workspace.Manager. The given fn is invoked to construct the scheme
// when a workspace with a URI of the given scheme is opened.
//
// Registering a scheme name that is already in use causes IDE
// initialization to fail with an error.
func WithScheme(scheme string, fn schemeapi.SchemeFunc) Option {
	return func(opts *options) {
		if opts.schemes == nil {
			opts.schemes = make(map[string]schemeapi.SchemeFunc)
		}
		opts.schemes[scheme] = fn
	}
}

// WithShellRCDir makes terminal shells in file workspaces load the dotfiles
// in dir, as installed by workspace.InstallShellRC. The dotfiles bind the
// keys that terminal modal mode sends to the shell; without this option,
// shells load only the user's own dotfiles.
func WithShellRCDir(dir string) Option {
	return func(opts *options) {
		opts.shellRCDir = dir
	}
}

// WithHostDataDir sets the Rune data directory of this host, which
// $RUNE_DATADIR names in the commands file workspaces start. Without this
// option it is the process's RUNE_DATADIR.
func WithHostDataDir(dir string) Option {
	return func(opts *options) {
		opts.hostDataDir = dir
	}
}

// WithGit sets the git that reviews read and check out repositories
// with. Without this option the IDE runs no git for them, and diffview
// fails with vctrl.ErrNoGit.
func WithGit(git vctrl.Git) Option {
	return func(opts *options) {
		opts.git = git
	}
}

// WithDataDir sets the data directory the config loader resolves
// $RUNE_DATADIR in include paths with, and whose etc directory holds the
// configs of installed packages. Without this option, Config uses the
// directory of the config file; New always uses its dataDir argument.
func WithDataDir(dir string) Option {
	return func(opts *options) {
		opts.dataDir = dir
	}
}

// WithConfigFilename defines the base filename of the IDE configuration
// to be expected in a workspace's directory.
func WithConfigFilename(filename string) Option {
	return func(opts *options) {
		opts.workspaceConfig = filename
	}
}

// WithTrustedWorkspaceConfig applies a workspace configuration whose
// contents are exactly contents without asking the user to trust it, for
// configs Rune itself ships. Any other contents, even in the same
// workspace, still ask.
func WithTrustedWorkspaceConfig(contents []byte) Option {
	return func(opts *options) {
		if opts.trustedWorkspaceConfigs == nil {
			opts.trustedWorkspaceConfigs = make(map[string]struct{})
		}
		opts.trustedWorkspaceConfigs[workspaceConfigFingerprint(contents)] = struct{}{}
	}
}

// WithWorkspaceOpenCompleter makes c the sole `workspaceopen`
// completer for arguments starting with "<scheme>://": history and
// local directories would offer workspaces the scheme can no longer
// reach. Registering the same scheme twice keeps the last completer.
func WithWorkspaceOpenCompleter(scheme string, c command.Completer) Option {
	return func(opts *options) {
		if opts.workspaceOpenCompleters == nil {
			opts.workspaceOpenCompleters = make(map[string]command.Completer)
		}
		opts.workspaceOpenCompleters[scheme] = c
	}
}

// Logo is the built-in wallpaper of windows without a tab, together with
// the intro that animates it in at startup.
type Logo struct {
	Wallpaper browser.Wallpaper
	// NewOnBackground draws the logo without its glow when the wallpaper
	// background color is explicit. Nil keeps Wallpaper.NewComponent.
	NewOnBackground func() browser.ComponentCloser
	// A positive ShaderDuration enables the wallpaper's intro. Its playback
	// settings are available through WallpaperIntroFromContext during a run.
	ShaderFPS      int
	ShaderDuration time.Duration
}

// WithLogo sets the built-in logo windows without a tab show, with its
// intro, when no workspace.wallpaper_* setting names a wallpaper. A
// wallpaper the user configures replaces the logo, and has no intro.
// Without a logo such windows are blank.
func WithLogo(logo Logo) Option {
	return func(opts *options) {
		opts.logo = &logo
	}
}

// WithDefaultConfigYAML sets the default baseline config from one or more
// YAML documents. Subsequent documents override the earlier ones via the
// usual deep-merge semantics.
func WithDefaultConfigYAML(base string, overrides ...string) Option {
	return func(opts *options) {
		if len(overrides) == 0 {
			opts.defaultConfig = base
			return
		}
		// NOTE: once we add the ability to choose between modal or standard config,
		// this should be a compile-time operation
		ret := make(map[string]any)
		for _, cfg := range append([]string{base}, overrides...) {
			d := yaml.NewDecoder(strings.NewReader(cfg))
			mcfg := make(map[string]any)
			err := d.Decode(mcfg)
			if err != nil {
				panic(fmt.Sprintf("error decoding default config: %v", err))
			}
			overrideConfig(ret, mcfg)
		}
		var buf strings.Builder
		d := yaml.NewEncoder(&buf)
		err := d.Encode(ret)
		if err != nil {
			panic("error decoding default config")
		}
		opts.defaultConfig = buf.String()
	}
}

// WithDefaultConfigStarlark sets the default baseline config as a Starlark
// source. The script must bind a top-level `config` dict. The loader exposes
// two predeclared globals to the script:
//   - mode: "vim" when modal is true, otherwise "standard"
//   - tui: the given tui boolean
func WithDefaultConfigStarlark(src string, modal bool, tui bool) Option {
	return func(opts *options) {
		opts.defaultConfig = src
		opts.defaultConfigModeModal = modal
		opts.defaultConfigTUI = tui
	}
}

// DefaultConfig is the baseline config the loader overlays user and package
// configs onto. It is a required input to Config so every caller decodes
// against the same tree the running IDE uses; loading a user overlay against
// a different (for example empty) baseline would make subscript overrides
// such as `config["terminal"]["initial_reservoir"] = 2` fail with
// `key "terminal" not in dict`.
type DefaultConfig struct {
	src   string
	modal bool
	tui   bool
}

// StarlarkDefaultConfig builds a DefaultConfig from a Starlark source. The
// script must bind a top-level `config` dict and receives the predeclared
// `mode` and `tui` globals, matching WithDefaultConfigStarlark.
func StarlarkDefaultConfig(src string, modal bool, tui bool) DefaultConfig {
	return DefaultConfig{src: src, modal: modal, tui: tui}
}

// option returns the Option that installs this default into the loader.
func (d DefaultConfig) option() Option {
	return WithDefaultConfigStarlark(d.src, d.modal, d.tui)
}

// WithSoundBackend sets where the IDE plays its sounds, such as a
// terminal ringing the bell, once it has resolved their names from the
// `sounds` config. The default rings the host terminal's bell for every
// sound.
func WithSoundBackend(o sounds.Backend) Option {
	return func(opts *options) {
		opts.soundOutput = o
	}
}

// WithScheduleNextTick sets how the IDE runs a function on the event loop.
// scheduleFn returns true only if the function will run exactly once.
func WithScheduleNextTick(scheduleFn func(func()) bool) Option {
	return func(opts *options) {
		opts.scheduleFn = scheduleFn
	}
}

// WithCellPixelSize sets how terminals learn the cell size in pixels,
// which enables the kitty graphics protocol. Without it, or while it
// reports zero, terminals behave as a cells-only display and clients
// fall back to text.
func WithCellPixelSize(cellPixelSize func() (width, height int)) Option {
	return func(opts *options) {
		opts.cellPixelSize = cellPixelSize
	}
}

// WithClipboard sets the clipboard that every workspace, terminal and editor
// shares when the clipboard config is "system", so a copy anywhere is what a
// paste anywhere sees. Without it, they share an in-memory clipboard.
func WithClipboard(clip clipboard.Register) Option {
	return func(opts *options) {
		opts.clip = clip
	}
}

// WithSystemURLOpener sets how a clicked URL opens in the system browser,
// which is how every URL opens when the meta_open_url config is "system"
// and how URLs other than http(s) always open. It is called on the event
// loop, which it holds until it returns. Without it such URLs fail to
// open.
func WithSystemURLOpener(open func(*url.URL) error) Option {
	return func(opts *options) {
		opts.systemOpenURL = open
	}
}

// WithSponsorsURL sets the URL of the sponsor list the sponsors command
// shows. Without it the command fails.
func WithSponsorsURL(u string) Option {
	return func(opts *options) {
		opts.sponsorsURL = u
	}
}

// WithShutdownShader configures the IDE to close with the
// given Shader animation upon "quit" or "writequit".
func WithShutdownShader(
	shaderFn func(term.Attributes) shader.Shader,
	fps int, duration time.Duration,
) Option {
	return func(opts *options) {
		opts.shutdownShaderFn = shaderFn
		opts.shutdownShaderFPS = fps
		opts.shutdownShaderDuration = duration
	}
}

// WithLoadingShader configures the IDE to play the given Shader
// animation while a workspace is being loaded by addWorkspace.
//
// duration is the lifetime of the underlying [shader.Component]; it is
// decoupled from the visual length of the effect itself (e.g.
// [shader.GrayFadeParams.FadeFrames]) so callers can pick a "fade then
// hold" budget that outlives the animation. If the load completes
// before duration elapses, the loading shader is replaced by the
// shader configured via [WithOpenShader] (if any). If the load takes
// longer, the shader self-finishes and the UI is drawn normally while
// loading continues in the background. Passing duration <= 0 uses an
// internal default.
func WithLoadingShader(
	shaderFn func(term.Attributes) shader.Shader,
	fps int,
	duration time.Duration,
) Option {
	return func(opts *options) {
		opts.loadingShaderFn = shaderFn
		opts.loadingShaderFPS = fps
		opts.loadingShaderDuration = duration
	}
}

// WithOpenShader configures the IDE to play the given Shader
// animation when a workspace finishes loading. Has no effect if no
// loading shader is configured via [WithLoadingShader]. shaderFn is
// given the screen the workspace takes over, desaturated as far as a
// [shader.GrayFade] loading shader got, for a reveal to start from; it
// has no cells when there was nothing on screen to take.
//
// duration is the lifetime of the underlying [shader.Component]; the
// open shader runs for this long after the loading shader finishes.
// Passing duration <= 0 uses an internal default.
func WithOpenShader(
	shaderFn func(term.Attributes, shader.Snapshot) shader.Shader,
	fps int,
	duration time.Duration,
) Option {
	return func(opts *options) {
		opts.openShaderFn = shaderFn
		opts.openShaderFPS = fps
		opts.openShaderDuration = duration
	}
}

// WithOpenKageShader configures the IDE to play program, a Kage program,
// in place of the [WithOpenShader] shader where Kage programs run, which
// still plays elsewhere. It plays at the fps and for the duration that
// WithOpenShader sets, reading the workspace as imageSrc0 and the screen
// it takes over as imageSrc1. A shader that animations.open_workspace
// sets replaces it.
func WithOpenKageShader(program *gshader.Program) Option {
	return func(opts *options) {
		opts.openKageProgram = program
	}
}

// WithTabBarOffset configures the IDE to render
// with a tab bar x offset in cells to accomodate
// perhaps another UI element.
func WithTabBarOffset(offset int) Option {
	return func(opts *options) {
		opts.tabBarOffset = offset
	}
}

// WithRightInset configures the IDE to reserve a column of the given
// width in cells to the right of the window manager, to accomodate
// perhaps another UI element floating over it. The tab bar keeps the
// full width.
func WithRightInset(cells int) Option {
	return func(opts *options) {
		opts.rightInset = cells
	}
}

// WithTabBarHeight defines the height of the tab bar.
func WithTabBarHeight(height int) Option {
	return func(opts *options) {
		opts.tabBarHeight = height
	}
}

// WithWorkspacesBarFrame defines whether the IDE renders
// the bottom workspaces bar with frame or not.
func WithWorkspacesBarFrame(frame bool) Option {
	return func(opts *options) {
		opts.workspacesBarFrame = frame
	}
}

// WithWorkspacesBarHeight defines the height of the
// workspaces bar.
func WithWorkspacesBarHeight(height int) Option {
	return func(opts *options) {
		opts.workspacesBarHeight = height
	}
}

// WithWorkspacesBarOffset defines the x offset in cells
// of the rendered workspaces bar.
func WithWorkspacesBarOffset(xoffset int) Option {
	return func(opts *options) {
		opts.workspacesBarOffset = xoffset
	}
}

// WithWorkspacesIcon defines the icon to use as the first workspace.
// Subsequent workspaces use subsequent icons.
func WithWorkspacesIcon(icon rune) Option {
	return func(opts *options) {
		opts.workspacesIcon = icon
	}
}

// WithTabsClickCallback sets a callback to be called every time the top tabs bar
// is clicked.
func WithTabsClickCallback(fn func(int) bool) Option {
	return func(opts *options) {
		opts.tabsClickCallback = fn
	}
}

// WithDebugCommands toggles registration of debug-only ex commands.
// When enabled, the IDE registers commands that intentionally crash
// the process (`panic`, `crash`) for use during development. The
// default is false; production builds must leave this off.
func WithDebugCommands(enabled bool) Option {
	return func(opts *options) {
		opts.debugCommands = enabled
	}
}

// WithStreamingOpen enables opening files asynchronously.
func WithStreamingOpen(enabled bool) Option {
	return func(opts *options) {
		opts.streamingOpen = enabled
	}
}

// WithStarlarkTutorial registers an embedded Starlark tutorial under
// the given name. The src is parsed at IDE startup and the tutorial
// becomes invokable via `:tutorial start <name>`. If the same name is also
// present in the user's config, the config entry wins.
func WithStarlarkTutorial(name, src string) Option {
	return func(opts *options) {
		if opts.starlarkTutorials == nil {
			opts.starlarkTutorials = make(map[string]string)
		}
		opts.starlarkTutorials[name] = src
	}
}

// TutorialPlaylistItem identifies a tutorial and its playlist prompt copy.
type TutorialPlaylistItem struct {
	Name        string
	Description string
}

// WithTutorialPlaylist configures the ordered tutorial playlist presented
// after a tutorial finishes successfully.
func WithTutorialPlaylist(items ...TutorialPlaylistItem) Option {
	items = append([]TutorialPlaylistItem(nil), items...)
	return func(opts *options) {
		opts.tutorialPlaylist = append([]TutorialPlaylistItem(nil), items...)
	}
}

// WithStartingTutorial schedules the named tutorial to run
// automatically once the IDE becomes ready. The name must match a
// tutorial registered via WithStarlarkTutorial or the user config;
// if it is empty or unknown, no tutorial is started. Intended for
// first-run onboarding after bootstrap.
func WithStartingTutorial(name string) Option {
	return func(opts *options) {
		opts.startingTutorial = name
	}
}

// WithoutSessionReopen disables the one-shot startup prompt offering to
// reopen the previous session's workspaces. Instances spawned as
// additional OS windows share the storage of the instance that spawned
// them, so reopening its workspaces would duplicate them.
func WithoutSessionReopen() Option {
	return func(opts *options) {
		opts.disableSessionReopen = true
	}
}

// WithImageCache makes the IDE take the images of its HUD from images,
// which NewImageCache makes, so that images it holds already draw from
// the IDE's first frame. Without it the IDE makes its own.
func WithImageCache(images *imageuri.Cache) Option {
	return func(opts *options) {
		opts.images = images
	}
}

// WithStartupCover plays the loading-workspace animation of
// WithLoadingShader in place of the screen until the images of the HUD
// load, for 2s at most, unless they load before the first frame or no
// loading-workspace animation plays, as without WithLoadingShader or with
// animations.loading_workspace off. It ends with the intro, if it is due,
// or else reveals the screen with the open-workspace animation, as a
// workspace that loaded does.
func WithStartupCover() Option {
	return func(opts *options) {
		opts.startupCover = true
	}
}

type options struct {
	publishEvent         EventPublisher
	extensionRunner      ExtensionsRunner
	releaseManager       release.Manager
	tabBarOffset         int
	rightInset           int
	tabsClickCallback    func(int) bool
	tabBarHeight         int
	workspacesBarFrame   bool
	workspacesBarHeight  int
	workspacesIcon       rune
	workspacesBarOffset  int
	locker               sync.Locker
	dispatchOnPreview    map[string]previewFunc
	extensions           map[string]Extension
	schemes              map[string]schemeapi.SchemeFunc
	shellRCDir           string
	hostDataDir          string
	git                  vctrl.Git
	dataDir              string
	workspaceConfig      string
	logo                 *Logo
	defaultConfig        string
	soundOutput          sounds.Backend
	scheduleFn           func(func()) bool
	cellPixelSize        func() (int, int)
	clip                 clipboard.Register
	systemOpenURL        func(*url.URL) error
	sponsorsURL          string
	afterFunc            func(time.Duration, func()) *time.Timer
	debugCommands        bool
	streamingOpen        bool
	disableSessionReopen bool
	images               *imageuri.Cache
	startupCover         bool

	workspaceOpenCompleters map[string]command.Completer
	// trustedWorkspaceConfigs holds the workspaceConfigFingerprint of
	// every workspace config applied without asking.
	trustedWorkspaceConfigs map[string]struct{}

	defaultConfigModeModal bool
	defaultConfigTUI       bool

	shutdownShaderFn       func(term.Attributes) shader.Shader
	shutdownShaderDuration time.Duration
	shutdownShaderFPS      int
	loadingShaderFn        func(term.Attributes) shader.Shader
	loadingShaderFPS       int
	loadingShaderDuration  time.Duration
	openShaderFn           func(term.Attributes, shader.Snapshot) shader.Shader
	openShaderFPS          int
	openShaderDuration     time.Duration
	openKageProgram        *gshader.Program
	starlarkTutorials      map[string]string
	tutorialPlaylist       []TutorialPlaylistItem
	startingTutorial       string

	configChangeHook func(ConfigChange) (ConfigChangeResult, error)

	colorThemePreview func(name string) (restore func(), ok bool)

	watchedFilesChangeHook func(int)

	windowTitleHook func(string)

	commandDispatchHook func()

	nagPrompt NagPromptConfig
}

func (o options) nextTutorialPlaylistItem(name string) (TutorialPlaylistItem, bool) {
	for idx, item := range o.tutorialPlaylist {
		if item.Name != name || idx+1 == len(o.tutorialPlaylist) {
			continue
		}
		return o.tutorialPlaylist[idx+1], true
	}
	return TutorialPlaylistItem{}, false
}

func defaultOptions() options {
	return options{
		publishEvent:       tui.PublishEvent,
		extensionRunner:    nopExtensions{},
		locker:             new(sync.Mutex),
		extensions:         make(map[string]Extension),
		workspaceConfig:    ".iderc",
		defaultConfig:      "config = {}",
		soundOutput:        terminalSounds,
		scheduleFn:         term.ScheduleNextTick,
		afterFunc:          time.AfterFunc,
		workspacesBarFrame: true,
		workspacesIcon:     '1',
		releaseManager:     docrelease.NewManager(document.NewInMemoryService()),
		clip:               clipboard.NewInMemory(),
	}
}

type nopExtensions struct {
}

func (n nopExtensions) WorkspaceExtensionsRunner(
	uri workspaceapi.URI,
	res map[extensionapi.Permission]extension.ResourceRegistrar,
	authorizer extensionv2.ServerAuthorizer,
	trust extensionv2.TrustVerifier,
	dataDir, installDir string, notifications browser.Notifications,
	exec, extExec schemeapi.Executor,
	grantor extension.Grantor,
	editor text.Editor,
	promptOpener ideauthorizer.PromptOpener, storage storageapi.Service,
	scheduleNextTick func(func()) bool) (extension.Runner, error) {
	return nopExtensionsRunner{}, nil
}

type nopExtensionsRunner struct {
}

func (n nopExtensionsRunner) Run(extensionID, path string, config config.Config) error {
	log.Warnf("attempting to run extension %q but no "+
		"extensions facility has been configured", extensionID)
	return nil
}

func (n nopExtensionsRunner) Close() error {
	return nil
}

func (n nopExtensionsRunner) WaitReady(ctx context.Context, id string) error {
	return nil
}

func (n nopExtensionsRunner) SignalReload() int { return 0 }

// terminalSounds rings the host terminal's bell, which is the only
// sound a terminal can make. It publishes the bell rather than ringing
// it directly because Play may be called off the event loop.
var terminalSounds = sounds.BackendFunc(func(sounds.Sound) {
	term.PublishBell()
})
