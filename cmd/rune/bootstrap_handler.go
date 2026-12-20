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

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/release"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/component"
	sdkhandler "github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"gopkg.in/yaml.v3"
	"unstable.build/rune/cmd/rune/ide/apiclient"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/handler/quickmenu"
	"unstable.build/rune/internal/ide"
	"unstable.build/rune/internal/ide/hostenv"
	"unstable.build/rune/internal/ide/idepkg/pkgtrust"
	"unstable.build/rune/internal/ide/ideupgrade"
	"unstable.build/rune/internal/ide/keymeta"
	"unstable.build/rune/internal/sounds"
	"unstable.build/rune/internal/term/gui"
	"unstable.build/rune/internal/term/gui/appmenu"
	"unstable.build/rune/internal/term/gui/openpanel"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/textrpc"
	"unstable.build/rune/internal/workspace"
)

const (
	cmdConfigReload = "configreload"
	cmdScreenshot   = "screenshot"
)

type bootstrapPrompter interface {
	Prompt(message string, options []string, bindings []term.KeyComb, h sdkhandler.PromptHandler) browser.Window
}

type bootstrapHandler struct {
	inner   tui.Handler
	dataDir string
	storage storageapi.Service
	// images holds the images of the HUD, shared by the quick menu and by
	// every IDE.
	images            *imageuri.Cache
	configPath        string
	workspace         string
	shellRCDir        string
	host              *hostenv.Host
	filenames         []string
	launchCmd         []string
	runner            ide.ExtensionsRunner
	trust             *pkgtrust.Store
	mu                *sync.Mutex
	publishEvent      func(term.Event) bool
	cellPixelSize     func() (int, int)
	openBrowser       func(*url.URL) error
	notifications     browserapi.Notifications
	clip              clipboard.Register
	soundOutput       *gui.Sounds
	installBackupDir  string
	preIDE            *ide.IDE
	realIDE           *ide.IDE
	g                 *gui.GUI
	transparentWindow bool
	initialTheme      ide.ThemeColors
	client            *apiclient.Client
	upgradeMgr        *ideupgrade.Manager
	upgradeCancel     context.CancelFunc
	network           *network
	rootCfg           config.Config
	lastTabsClick     time.Time
	clickCount        int
	lastResizeW       int
	lastResizeH       int
	chosenEditor      string
	chosenMeta        keymeta.Meta
	chosenAltModifier gui.AltModifier
	chosenCapsLockEsc bool
	telemetryEnabled  bool
	prompter          bootstrapPrompter
	// goos overrides runtime.GOOS for the OS-specific prompts; tests set it.
	goos          string
	closingPreIDE bool
	recent        *recentWorkspaces
	// quickMenu is the configured quick menu. It is read before ide.New,
	// which takes the grid column it reserves, and again by every HUD
	// reload.
	quickMenu []ide.QuickMenuButton
	// quickMenuSounds are the sounds quickMenuBar plays.
	quickMenuSounds quickmenu.Sounds
	// quickMenuBar is nil when no buttons are configured.
	quickMenuBar *quickmenu.Bar
	// quickMenuOff is set while the user has toggled the bar off with
	// the quickmenu command.
	quickMenuOff bool
	// soundVolume and defaultTheme are the gui.sound_volume and
	// gui.default_theme last read from the config. A HUD reload applies
	// them only when they change, so it keeps a volume or theme the user
	// picked since.
	soundVolume  float64
	defaultTheme string
	// cursorEffect and cursorEffectDuration are the animations.cursor
	// shader and duration handed the GUI last, which a HUD reload hands
	// it again only when they change, so that a jump playing plays on.
	cursorEffect         []byte
	cursorEffectDuration time.Duration
	// afterFunc runs f after d, off the event loop.
	afterFunc func(d time.Duration, f func())
	// windowTitle is the title setWindowTitle handed the GUI last.
	windowTitle string
}

func newBootstrapHandler(
	dataDir, configPath, workspace, shellRCDir string,
	host *hostenv.Host,
	filenames, launchCmd []string,
	runner ide.ExtensionsRunner,
	mu *sync.Mutex,
	publishEvent func(term.Event) bool,
	cellPixelSize func() (int, int),
	openBrowser func(*url.URL) error,
	clip clipboard.Register,
	soundOutput *gui.Sounds,
	installBackupDir string,
	rootCfg config.Config,
	trust *pkgtrust.Store,
) (*bootstrapHandler, error) {
	bh := &bootstrapHandler{
		dataDir:          dataDir,
		storage:          newRuneStorage(dataDir),
		configPath:       configPath,
		workspace:        workspace,
		shellRCDir:       shellRCDir,
		host:             host,
		filenames:        filenames,
		launchCmd:        launchCmd,
		runner:           runner,
		trust:            trust,
		mu:               mu,
		publishEvent:     publishEvent,
		cellPixelSize:    cellPixelSize,
		openBrowser:      openBrowser,
		clip:             clip,
		soundOutput:      soundOutput,
		installBackupDir: installBackupDir,
		afterFunc: func(d time.Duration, f func()) {
			time.AfterFunc(d, func() { debug.CapturePanicReport(f) })
		},
	}
	bh.notifications = bootstrapNotifications{b: bh}
	bh.recent = newRecentWorkspaces(bh.storage)
	bh.images = ide.NewImageCache(bh.storage)
	bh.quickMenu, bh.quickMenuSounds = readQuickMenu(configPath)
	bh.quickMenuBar = newQuickMenuBar(bh.quickMenu, bh.quickMenuSounds, bh.images,
		publishEvent, sounds.PlayerFunc(bh.playSound), bh.activateQuickMenuButton)
	bh.rootCfg = rootCfg

	if isBootstrapped(dataDir) {
		client, releaseManager := newAPIClient(bh.storage, installBackupDir, rootCfg)
		bh.network = newNetwork(rootCfg, dataDir, shellRCDir, newNetworkGate(client))
		bh.network.start()
		realIDE, err := bh.buildConfiguredIDE(client, releaseManager, false)
		if err != nil {
			_ = client.Close()
			return nil, fmt.Errorf("build configured ide: %w", err)
		}
		bh.client = client
		bh.realIDE = realIDE
		bh.inner = realIDE.Ready()
		return bh, nil
	}

	preIDE, err := bh.buildPreIDE()
	if err != nil {
		return nil, fmt.Errorf("new pre-config ide: %w", err)
	}
	bh.preIDE = preIDE
	bh.prompter = preIDE
	bh.inner = preIDE.Ready()
	bh.openBootstrapFlow()
	return bh, nil
}

func isBootstrapped(dataDir string) bool {
	if _, err := os.Stat(filepath.Join(dataDir, configFilename)); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(dataDir, configStarFilename)); err == nil {
		return true
	}
	return false
}

func (b *bootstrapHandler) buildPreIDE() (*ide.IDE, error) {
	opts := []ide.Option{
		ide.WithExtensionsRunner(b.runner),
		ide.WithLocker(b.mu),
		ide.WithDefaultConfigStarlark(defaultStarlarkConfig, true, false),
		ide.WithTabBarOffset(13),
		ide.WithRightInset(b.quickMenuCells()),
		ide.WithTabBarHeight(2),
		ide.WithWorkspacesBarHeight(2),
		ide.WithWorkspacesBarOffset(2),
		ide.WithWorkspacesIcon('1'),
		ide.WithWorkspacesBarFrame(false),
		ide.WithStreamingOpen(true),
		ide.WithSoundBackend(b.soundOutput),
		ide.WithPublishEvent(b.publishEvent),
		ide.WithScheduleNextTick(b.scheduleNextTick),
		ide.WithCellPixelSize(b.cellPixelSize),
		ide.WithShellRCDir(b.shellRCDir),
		ide.WithHostDataDir(b.dataDir),
		ide.WithTabsClickCallback(b.handleTabsClick),
		ide.WithClipboard(b.clip),
		ide.WithSystemURLOpener(b.openBrowser),
		ide.WithImageCache(b.images),
		sponsorsOption(),
	}
	preIDE, err := ide.New("", b.configPath, b.dataDir, b.trust, b.storage, opts...)
	if err != nil {
		return nil, err
	}
	b.applyInitialThemeColors(preIDE)
	return preIDE, nil
}

func (b *bootstrapHandler) buildConfiguredIDE(
	client *apiclient.Client, releaseManager release.Manager,
	startingTutorial bool,
) (*ide.IDE, error) {
	opts := []ide.Option{
		ide.WithExtensionsRunner(b.runner),
		ide.WithLogo(makeRuneLogo(b.wallpaperTheme, b.cellPixelSize)),
		ide.WithShutdownShader(shutdownShader, shutdownShaderFPS, shutdownShaderDuration),
		ide.WithLoadingShader(loadingShader, loadingShaderFPS, loadingShaderDuration),
		ide.WithOpenShader(openShader, openShaderFPS, openShaderDuration),
		ide.WithOpenKageShader(openKageShader),
		ide.WithStreamingOpen(true),
		ide.WithLocker(b.mu),
		ide.WithConfigFilename(workspaceConfigFilename),
		ide.WithClipboard(b.clip),
		ide.WithSystemURLOpener(b.openBrowser),
		ide.WithTabBarOffset(13),
		ide.WithRightInset(b.quickMenuCells()),
		ide.WithTabBarHeight(2),
		ide.WithWorkspacesBarHeight(2),
		ide.WithWorkspacesBarOffset(2),
		ide.WithWorkspacesIcon('1'),
		ide.WithWorkspacesBarFrame(false),
		ide.WithDefaultConfigStarlark(defaultStarlarkConfig, true, false),
		ide.WithSoundBackend(b.soundOutput),
		ide.WithPublishEvent(b.publishEvent),
		ide.WithScheduleNextTick(b.scheduleNextTick),
		ide.WithCellPixelSize(b.cellPixelSize),
		ide.WithShellRCDir(b.shellRCDir),
		ide.WithHostDataDir(b.dataDir),
		ide.WithScheme(workspace.DocsScheme, newDocsSchemeFunc(b.configPath)),
		ide.WithTrustedWorkspaceConfig(docsConfigYAML),
		ide.WithTabsClickCallback(b.handleTabsClick),
		ide.WithWindowTitleHook(b.setWindowTitle),
		ide.WithConfigChangeHook(b.configChangeHook),
		ide.WithDispatchOnPreview(cmdThemeColors, b.previewTheme),
		ide.WithColorThemePreview(b.previewColorTheme),
		ide.WithImageCache(b.images),
		ide.WithStartupCover(),
	}
	opts = append(opts, embeddedTutorialOptions()...)
	if startingTutorial {
		opts = append(opts, ide.WithStartingTutorial("basics"))
	}
	if debug.DebugBuild == "true" {
		opts = append(opts, ide.WithDebugCommands(true))
	}
	if *flagNoSessionReopen {
		opts = append(opts, ide.WithoutSessionReopen())
	}
	opts = append(opts,
		ide.WithReleaseManager(releaseManager),
		nagPromptOption(client),
		sponsorsOption(),
		ide.WithWatchedFilesChangeHook(client.RecordWatchedFilesChange),
		ide.WithCommandDispatchHook(client.RecordCommand),
	)
	opts = append(opts, b.network.completerOptions()...)
	realIDE, err := ide.New(b.workspace, b.configPath, b.dataDir,
		b.trust, b.storage, opts...)
	if err != nil {
		return nil, err
	}
	b.applyInitialThemeColors(realIDE)
	return realIDE, nil
}

func (b *bootstrapHandler) attachGUI(g *gui.GUI, transparentWindow bool) {
	b.g = g
	b.transparentWindow = transparentWindow
}

// setupPreIDE registers the GUI command family on the pre-config IDE
// that is active during first-run bootstrap, so that commands such as
// guifontsize resolve instead of failing with "unknown command". The
// configured IDE gets them separately via setupConfiguredIDE after the
// swap. Must run after attachGUI so b.g is set.
func (b *bootstrapHandler) setupPreIDE() error {
	return errors.Join(
		subscribeGUICommands(b.g, b.soundOutput, b.preIDE, b.transparentWindow, b.launchCmd),
		b.subscribeQuickMenuCommand(b.preIDE),
		b.subscribeScreenshotCommand(b.preIDE),
	)
}

// wallpaperTheme reports the live GUI theme name for the themed wallpaper.
// It returns "" before the GUI is attached, which selects the default logo.
func (b *bootstrapHandler) wallpaperTheme() string {
	if b.g == nil {
		return ""
	}
	return b.g.Theme()
}

// previewTheme shows the theme the guithemecolors command cmd names while
// the command prompt previews it, and returns the func that restores the
// theme shown before. It previews nothing, returning false, without a
// GUI or for a theme the GUI doesn't have.
func (b *bootstrapHandler) previewTheme(cmd string, args ...string) (component.Responsive, func(), bool) {
	if cmd != cmdThemeColors || b.g == nil || len(args) == 0 {
		return nil, nil, false
	}
	prev := b.g.Theme()
	theme, err := b.g.SetTheme(args[0])
	if err != nil {
		return nil, nil, false
	}
	// The window manager draws the theme's focus background, so the
	// preview hands the theme's colours over as guithemecolors does.
	if b.realIDE != nil {
		b.realIDE.SetThemeColors(themeColors(theme))
	}
	return nil, func() {
		theme, err := b.g.SetTheme(prev)
		if err == nil && b.realIDE != nil {
			b.realIDE.SetThemeColors(themeColors(theme))
		}
	}, true
}

// previewColorTheme shows the color theme name as a guithemecolors
// preview does, and returns the func that shows the one shown before.
func (b *bootstrapHandler) previewColorTheme(name string) (func(), bool) {
	_, restore, ok := b.previewTheme(cmdThemeColors, name)
	return restore, ok
}

// applyInitialThemeColors must run before Ready(): Ready() captures
// defAttr to materialize the init shader, so a later
// SetThemeColors would not propagate into the running shader
// (RUNE-203). Seeding both the pre-bootstrap and configured IDEs
// with the same attrs also avoids a color jump across performSwap.
//
// The IDE is already running async workspace builds by the time it is
// returned, and those read the state the setter writes, so the seed
// takes the event loop lock like a loop iteration would.
func (b *bootstrapHandler) applyInitialThemeColors(i *ide.IDE) {
	b.initialTheme = resolveInitialThemeColors(i.Browser(), i.Config())
	b.mu.Lock()
	defer b.mu.Unlock()
	i.SetThemeColors(b.initialTheme)
}

func (b *bootstrapHandler) browser() browser.Browser {
	if b.realIDE != nil {
		return b.realIDE.Browser()
	}
	return b.preIDE.Browser()
}

// currentIDE is the IDE the bootstrap handler is currently delegating
// to, which is the pre-config one until the wizard swaps it out.
func (b *bootstrapHandler) currentIDE() *ide.IDE {
	if b.realIDE != nil {
		return b.realIDE
	}
	return b.preIDE
}

// dragObserver routes host file drags to the focused browser, so the
// window under the cursor previews the drop and receives the dropped
// paths regardless of which window holds the focus.
func (b *bootstrapHandler) dragObserver(ev gui.DragEvent) {
	target := b.browser()
	switch ev.Kind {
	case gui.DragHover:
		target.DragHover(ev.Pos)
	case gui.DragLeave:
		target.DragCancel()
	case gui.DragDrop:
		target.DragDrop(ev.Pos, ev.Paths)
	}
}

func (b *bootstrapHandler) linkObserver(link gui.Link) {
	if err := b.openLink(link); err != nil {
		b.notifyError("open link", err)
	}
}

func (b *bootstrapHandler) openLink(link gui.Link) error {
	if link.URL == nil {
		return b.currentIDE().OpenWorkspacePathAt(link.Path, link.Line, link.Col)
	}
	uri, err := workspaceapi.ParseURI(link.URL.String())
	if err != nil {
		return err
	}
	if uri.Scheme() != "file" {
		return b.currentIDE().Show(uri)
	}
	return b.currentIDE().OpenAt(uri, link.Line, link.Col)
}

// notifyError surfaces a bootstrap-flow failure to the user. The
// bootstrap UI has no log pane, so log-only reporting is invisible.
func (b *bootstrapHandler) notifyError(context string, err error) {
	log.Errorf("bootstrap %s: %v", context, err)
	_, nerr := b.notifications.Notify(browserapi.LevelError, "%s: %v", context, err)
	if nerr != nil {
		log.Warnf("bootstrap %s: notify: %v", context, nerr)
	}
}

func (b *bootstrapHandler) alreadyBootstrapped() bool {
	return b.realIDE != nil
}

func (b *bootstrapHandler) config() config.Config {
	if b.realIDE != nil {
		return b.realIDE.Config()
	}
	return b.preIDE.Config()
}

// applyGUIEnv applies the gui.env of the config file to this process, so
// the commands and extensions started from now on see it.
func (b *bootstrapHandler) applyGUIEnv() error {
	rootCfg, err := rootConfig(b.configPath)
	if err != nil {
		return fmt.Errorf("reload config for gui.env: %w", err)
	}
	guiCfg, ok, err := getGUIConfig(rootCfg)
	if err != nil {
		return fmt.Errorf("load gui config: %w", err)
	}
	if !ok {
		return nil
	}
	env, err := getGUIEnvVars(guiCfg)
	if err != nil {
		return fmt.Errorf("decode gui.env: %w", err)
	}
	if err := b.host.Apply(env); err != nil {
		return fmt.Errorf("apply gui.env: %w", err)
	}
	return nil
}

// applyGUIThemes makes the themes of guiCfg the ones the GUI offers,
// repainting with the active one when guiCfg redefines it. It must run
// on the event loop.
func (b *bootstrapHandler) applyGUIThemes(guiCfg config.Config) {
	themes := getGUIColorThemes(b.browser(), guiCfg)
	if theme, reapplied := b.g.SetColorThemes(themes); reapplied {
		b.currentIDE().SetThemeColors(themeColors(theme))
	}
}

// configChangeHook applies to this process what the IDE cannot of a
// config change: the gui.env, which the extensions the IDE starts next
// inherit, and the HUD, whose install also restyles the GUI and tells
// the running extensions to fetch their config again. The HUD is left
// alone once the IDE is closed or the event loop stops accepting ticks.
// It must not run on the event loop.
func (b *bootstrapHandler) configChangeHook(change ide.ConfigChange) (
	ide.ConfigChangeResult, error,
) {
	var result ide.ConfigChangeResult
	var err error
	if change.TouchesPath("gui", "env") {
		if err = b.applyGUIEnv(); err == nil {
			result.LivePaths = append(result.LivePaths, []string{"gui", "env"})
		}
	}
	// The swap to the configured IDE and Close assign it off the locker,
	// so only the event loop reads it safely.
	current := make(chan *ide.IDE, 1)
	if !b.scheduleNextTick(func() { current <- b.currentIDE() }) {
		return result, err
	}
	i := <-current
	if i == nil {
		return result, err
	}
	hud, assets, loadErr := b.loadHUD(i, change.Progress)
	if b.scheduleNextTick(func() { b.installHUD(i, hud, assets, loadErr) }) && loadErr == nil {
		result.LivePaths = append(result.LivePaths, ide.HUDLivePaths...)
	}
	return result, err
}

func (b *bootstrapHandler) setupConfiguredIDE(
	i *ide.IDE, client *apiclient.Client,
) error {
	b.mu.Lock()
	i.SetThemeColors(b.initialTheme)
	b.mu.Unlock()

	b.client = client
	scheduleCrashReportCheck(i, client, b.dataDir, b.scheduleNextTick)

	var errs []error
	// Startup and the end of first-run setup both land here, so the GUI's
	// input settings always come from the config this IDE was built from.
	guiCfg, ok, err := getGUIConfig(i.Config())
	if err != nil {
		errs = append(errs, err)
	}
	if !ok {
		guiCfg = config.NopConfig()
	}
	b.g.SetKeyMapping(getGUIKeyMapping(i.Browser(), guiCfg))
	b.g.SetAltModifier(getGUIAltModifier(i.Browser(), guiCfg))
	b.applyCursorEffect(i.Browser(), i.Config())

	if err := subscribeCommands(b.g, b.soundOutput, client, i,
		b.transparentWindow, b.configPath, b.launchCmd); err != nil {
		errs = append(errs, fmt.Errorf("subscribe to GUI commands: %w", err))
	}
	if err := b.subscribeQuickMenuCommand(i); err != nil {
		errs = append(errs, fmt.Errorf("subscribe quick menu command: %w", err))
	}
	if err := b.subscribeConfigReloadCommand(i); err != nil {
		errs = append(errs, fmt.Errorf("subscribe config reload command: %w", err))
	}
	if err := b.subscribeScreenshotCommand(i); err != nil {
		errs = append(errs, fmt.Errorf("subscribe screenshot command: %w", err))
	}

	if client.TelemetryEnabled() {
		err := i.SubscribeEvents(apiclient.TelemetryEvents(), client)
		if err != nil {
			errs = append(errs, fmt.Errorf("subscribe telemetry events: %w", err))
		}
	}

	openFiles(i, b.filenames)

	upgradeCtx, upgradeCancel := context.WithCancel(context.Background())
	b.upgradeCancel = upgradeCancel
	b.upgradeMgr = scheduleUpgradeCheck(upgradeCtx, i,
		apiclient.DefaultDownloadsHost, b.scheduleNextTick)
	if err := registerUpgradeCommand(i, b.upgradeMgr); err != nil {
		errs = append(errs, fmt.Errorf("register upgrade command: %w", err))
	}
	if err := b.network.register(i, b.scheduleNextTick); err != nil {
		errs = append(errs, fmt.Errorf("register network: %w", err))
	}
	return errors.Join(errs...)
}

func (b *bootstrapHandler) scheduleNextTick(fn func()) bool {
	return b.publishEvent(term.Event{Type: term.EventInterrupt, UserFunc: fn})
}

// defaultWindowTitle titles the OS window while no workspace is focused.
const defaultWindowTitle = "Rune"

// setWindowTitle titles the OS window after workspace, the name of the
// focused workspace, or defaultWindowTitle when it is empty, so that the
// desktop tells several Rune windows apart. The IDE reports the name with
// the UI lock held but not always on the event loop, where the GUI wants
// its title set, so a title that changed is handed over on a later tick.
func (b *bootstrapHandler) setWindowTitle(workspace string) {
	title := workspace
	if title == "" {
		title = defaultWindowTitle
	}
	if b.g == nil || title == b.windowTitle {
		return
	}
	if b.scheduleNextTick(func() { b.g.SetWindowTitle(title) }) {
		b.windowTitle = title
	}
}

// hudLoadTimeout leaves the screenshot time to land within the 5s that
// runectl waits for it. Images still being read then keep showing what
// they showed, and change once read.
const hudLoadTimeout = 3 * time.Second

// extensionReloadSettle is how long a screenshot waits for the extensions
// told to fetch their config again to redraw with it. One that takes
// longer shows its new config in the next screenshot.
const extensionReloadSettle = 300 * time.Millisecond

// errScreenshotNotQueued is reported when the event loop did not accept
// a screenshot request, off the event loop.
var errScreenshotNotQueued = errors.New("could not queue screenshot request")

// takeScreenshot takes a screenshot on a later tick, after reloading the
// HUD of the config file like SIGUSR2 when reload is set, and reports it
// to done, as screenshot does. It may run on or off the event loop.
func (b *bootstrapHandler) takeScreenshot(reload bool, done func(path string, err error)) {
	ok := b.scheduleNextTick(func() {
		if !reload {
			b.screenshot(done)
			return
		}
		// The swap to the configured IDE assigns it off the locker, so
		// only the event loop reads it safely.
		i := b.currentIDE()
		go debug.CapturePanicReport(func() {
			b.reloadHUDAndScreenshot(i, done)
		})
	})
	if !ok {
		done("", errScreenshotNotQueued)
	}
}

// reloadHUDAndScreenshot takes a screenshot that shows i with the HUD of
// the config file, or with an error notification when the config does not
// load, and with the extensions that fetched their config again redrawn,
// and reports it to done, as screenshot does. i is left as it is if it is
// no longer the current IDE. It must not run on the event loop.
func (b *bootstrapHandler) reloadHUDAndScreenshot(i *ide.IDE, done func(path string, err error)) {
	hud, assets, err := b.loadHUD(i, nil)
	ok := b.scheduleNextTick(func() {
		b.queueScreenshot(b.installHUD(i, hud, assets, err), done)
	})
	if !ok {
		done("", errScreenshotNotQueued)
	}
}

// loadHUD reads the HUD of the config file for i and the files its gui
// section names, for installHUD to install, reporting the images it read
// to progress, which may be nil. It must not run on the event loop.
func (b *bootstrapHandler) loadHUD(
	i *ide.IDE, progress ide.Progress,
) (*ide.HUD, guiAssets, error) {
	ctx, cancel := context.WithTimeout(context.Background(), hudLoadTimeout)
	defer cancel()
	hud, err := i.LoadHUD(ctx, progress)
	if err != nil {
		log.Errorf("reload the HUD: %v", err)
		return nil, guiAssets{}, err
	}
	return hud, readGUIAssets(hud.Config()), nil
}

// installHUD installs in i what loadHUD returned, or notifies loadErr. i
// is left as it is if it is no longer the current IDE. It returns how
// many extension processes were told to fetch their config again. It must
// run on the event loop.
func (b *bootstrapHandler) installHUD(
	i *ide.IDE, hud *ide.HUD, assets guiAssets, loadErr error,
) int {
	if loadErr != nil {
		_, err := b.notifications.Notify(browserapi.LevelError,
			"Could not reload the HUD: %v", loadErr)
		if err != nil {
			log.Warnf("notify HUD reload: %v", err)
		}
		return 0
	}
	if b.currentIDE() != i {
		return 0
	}
	return b.applyHUD(i, hud, assets)
}

// subscribeConfigReloadCommand registers on i the command that applies
// the config file as saving it does, even when it did not change.
func (b *bootstrapHandler) subscribeConfigReloadCommand(i *ide.IDE) error {
	man := textapi.CommandManual{
		Name: cmdConfigReload,
		Summary: "Reads the config file and the files it includes again and applies " +
			"what changed that the running Rune can, as saving the config does: the " +
			"appearance of every open workspace, `gui.env`, sounds, agents, and new " +
			"extensions and tutorials. It reads again every image the config names, " +
			"even when nothing changed, and a notification shows how many it read " +
			"until it is done. Another then lists the changes in effect and those " +
			"that take workspacereload or a restart.",
	}
	handler := func(context.Context, textapi.Command) error {
		go debug.CapturePanicReport(i.ReloadConfig)
		return nil
	}
	return i.SubscribeCommand(man, text.FuncCommandHandler(handler, nil))
}

// subscribeScreenshotCommand registers on i the command that takes a
// screenshot, after reloading the HUD of the config file with --reload.
func (b *bootstrapHandler) subscribeScreenshotCommand(i *ide.IDE) error {
	man := textapi.CommandManual{
		Name: cmdScreenshot,
		Summary: fmt.Sprintf("Takes a screenshot and saves it to %s. With --reload, it "+
			"first reads the config file again and applies its appearance keys, "+
			"reading again every image they name. A caller that waits on the "+
			"command, such as an alias, waits for the screenshot.",
			filepath.Join(b.dataDir, "screenshots")),
		Synopsis: "[--reload]",
	}
	handler := func(ctx context.Context, cmd textapi.Command) error {
		switch {
		case len(cmd.Args) == 0:
			path, err := b.g.Screenshot()
			if err != nil {
				return err
			}
			b.notifyScreenshot(path, nil)
			return nil
		case len(cmd.Args) > 1 || cmd.Args[0] != "--reload":
			return fmt.Errorf("unexpected arguments %q: expected [--reload]", cmd.Args)
		}
		w, _ := textrpc.WaiterFromContext(ctx)
		if w != nil {
			w.Claimed = true
		}
		b.takeScreenshot(true, func(path string, err error) {
			b.notifyScreenshot(path, err)
			if w != nil {
				w.Ch <- err
			}
		})
		return nil
	}
	return i.SubscribeCommand(man, text.FuncCommandHandler(handler, nil))
}

// queueScreenshot queues a screenshot, after extensionReloadSettle when
// signalled extensions are fetching their config again, and reports it to
// done, as screenshot does.
func (b *bootstrapHandler) queueScreenshot(signalled int, done func(path string, err error)) {
	queue := func() {
		// A screenshot shows the last frame drawn, which this tick's
		// changes reach only after it ends.
		if !b.scheduleNextTick(func() { b.screenshot(done) }) {
			done("", errScreenshotNotQueued)
		}
	}
	if signalled == 0 {
		queue()
		return
	}
	b.afterFunc(extensionReloadSettle, queue)
}

// guiAssets are the files a HUD reload reads for applyGUIConfig, off the
// event loop because reading them is slow.
type guiAssets struct {
	// appIcon is the icon of gui.app_icon, nil for the default one, and
	// appIconErr why its image did not load.
	appIcon    *gui.AppIcon
	appIconErr error
}

// readGUIAssets reads the files the gui section of cfg names.
func readGUIAssets(cfg config.Config) guiAssets {
	var assets guiAssets
	// applyGUIConfig reports a gui that is not a section.
	if guiCfg, ok, err := getGUIConfig(cfg); err == nil && ok {
		assets.appIcon, assets.appIconErr = loadGUIAppIcon(guiCfg)
	}
	return assets
}

// applyHUD installs hud in i and, unless i has a HUD whose load started
// later already, applies the app-wide settings of the config hud was
// read from, with the assets read from it already. It returns how many
// extension processes were told to fetch their config again. It must run
// on the event loop.
func (b *bootstrapHandler) applyHUD(i *ide.IDE, hud *ide.HUD, assets guiAssets) int {
	applied, signalled := i.ApplyHUD(hud)
	if applied {
		b.applyGUIConfig(hud.Config(), assets)
	}
	return signalled
}

// applyGUIConfig applies the quick menu, sound volume, app icon, cursor
// effect and color themes of cfg, with the assets read from it already.
// The volume, cursor effect and default theme are applied only when they
// differ from the ones read last. It must run on the event loop.
func (b *bootstrapHandler) applyGUIConfig(cfg config.Config, assets guiAssets) {
	menu, menuSounds := quickMenuConfig(cfg)
	b.setQuickMenu(menu, menuSounds)

	guiCfg, ok, err := getGUIConfig(cfg)
	if err != nil {
		log.Warnf("reload the GUI config: %v", err)
	}
	if !ok {
		guiCfg = config.NopConfig()
	}
	browser := b.browser()
	if volume := getGUISoundVolume(browser, guiCfg); volume != b.soundVolume {
		b.soundVolume = volume
		if b.soundOutput != nil {
			b.soundOutput.SetVolume(volume)
		}
	}
	if b.g == nil {
		return
	}
	notifyGUIAppIconErr(browser, assets.appIconErr)
	b.g.SetAppIcon(assets.appIcon)
	b.applyCursorEffect(browser, cfg)
	b.applyGUIThemes(guiCfg)
	name := getGUIDefaultColorTheme(browser, guiCfg)
	if name == b.defaultTheme {
		return
	}
	b.defaultTheme = name
	theme, err := b.g.SetTheme(name)
	if err != nil {
		_, _ = browser.Notify(browserapi.LevelError,
			"Could not apply 'gui.default_theme': %v", err)
		return
	}
	b.currentIDE().SetThemeColors(themeColors(theme))
}

// applyCursorEffect hands the GUI the cursor effect of animations.cursor
// in cfg, unless it is the one handed it last. It must run on the event
// loop, with a GUI.
func (b *bootstrapHandler) applyCursorEffect(browser browser.Browser, cfg config.Config) {
	src, duration := getCursorEffect(browser, cfg)
	if bytes.Equal(src, b.cursorEffect) && duration == b.cursorEffectDuration {
		return
	}
	b.cursorEffect, b.cursorEffectDuration = src, duration
	if err := b.g.SetCursorEffect(src, duration); err != nil {
		_, _ = browser.Notify(browserapi.LevelError,
			"Could not compile 'animations.cursor.shader': %v", err)
	}
}

// screenshot captures the last frame the GUI drew and reports its path, or
// why it was not taken, to done. done runs exactly once: on the event
// loop, or off it with errScreenshotNotQueued when a caller could not
// queue the request. screenshot must run on the event loop.
func (b *bootstrapHandler) screenshot(done func(path string, err error)) {
	done(b.g.Screenshot())
}

// notifyScreenshot shows where a screenshot was saved, and only logs why
// one was not taken, since that may be reported off the event loop.
func (b *bootstrapHandler) notifyScreenshot(path string, err error) {
	if err != nil {
		log.Errorf("take screenshot: %v", err)
		return
	}
	_, err = b.notifications.Notify(browserapi.LevelInfo,
		"Screenshot saved to %s", path)
	if err != nil {
		log.Warnf("notify screenshot: %v", err)
	}
}

// handleTabsClick maximizes the GUI window on a double-click of the
// tabs bar. Installed on both buildPreIDE and buildConfiguredIDE so
// the affordance is available during the bootstrap UI as well as the
// configured IDE.
func (b *bootstrapHandler) handleTabsClick(_ int) bool {
	if b.clickCount == 0 || time.Since(b.lastTabsClick) < doubleClickTimeout {
		b.clickCount++
	} else {
		b.clickCount = 1
	}
	b.lastTabsClick = time.Now()
	if b.clickCount == 2 && b.g != nil {
		b.g.MaximizeWindow()
		return true
	}
	return false
}

func (b *bootstrapHandler) Resize(w, h int) {
	b.lastResizeW = w
	b.lastResizeH = h
	b.inner.Resize(w, h)
	if b.quickMenuBar != nil {
		b.quickMenuBar.Resize(w, h)
	}
}

func (b *bootstrapHandler) Draw(w term.Writer) {
	b.inner.Draw(w)
	// Drawn after the IDE, which takes its loading cover down as it draws
	// once the images it waits for are in.
	if i := b.currentIDE(); i != nil && i.LoadingImages() {
		return
	}
	if bar := b.visibleQuickMenuBar(); bar != nil {
		bar.Draw(w)
	}
}

func (b *bootstrapHandler) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	return b.inner.Cursor()
}

func (b *bootstrapHandler) Selection() (string, bool) {
	return b.inner.Selection()
}

func (b *bootstrapHandler) Handle(ev term.Event) (exit, handled bool) {
	if b.realIDE == nil {
		if b.adjustBootstrapFontSize(ev) {
			return false, true
		}
		if isBootstrapQuitEvent(ev) {
			return true, true
		}
		if shouldSwallowBootstrapEvent(ev) {
			return false, true
		}
	}
	if bar := b.visibleQuickMenuBar(); bar != nil && ev.Type == term.EventMouse {
		return b.handleQuickMenuMouse(bar, ev)
	}
	return b.inner.Handle(ev)
}

func (b *bootstrapHandler) performSwap() error {
	if err := b.writePresetConfig(); err != nil {
		return fmt.Errorf("write bootstrap preset: %w", err)
	}

	b.configPath = filepath.Join(b.dataDir, configFilename)

	b.mu.Unlock()
	defer b.mu.Lock()

	rootCfg := config.MapConfig(map[string]any{
		"editor":    map[string]any{"mode": b.chosenEditor},
		"telemetry": map[string]any{"enabled": b.telemetryEnabled},
	})
	client, releaseManager := newAPIClient(b.storage, b.installBackupDir, rootCfg)
	// The network gates on the account, so it exists only from the
	// moment the API client that vouches for it does.
	b.network = newNetwork(b.rootCfg, b.dataDir, b.shellRCDir, newNetworkGate(client))
	b.network.start()
	realIDE, err := b.buildConfiguredIDE(client, releaseManager, true)
	if err != nil {
		_ = client.Close()
		return fmt.Errorf("build configured ide: %w", err)
	}
	b.realIDE = realIDE
	setupErr := b.setupConfiguredIDE(realIDE, client)
	b.inner = realIDE.Ready()
	if b.lastResizeW > 0 && b.lastResizeH > 0 {
		b.inner.Resize(b.lastResizeW, b.lastResizeH)
	}

	var closeErr error
	if b.preIDE != nil {
		b.closingPreIDE = true
		if cerr := b.preIDE.Close(); cerr != nil {
			closeErr = fmt.Errorf("close pre-config ide: %w", cerr)
		}
		b.preIDE = nil
	}
	b.publishAppMenuInstall()
	return errors.Join(setupErr, closeErr)
}

// installAppMenu replaces the application menu bar. It must run on the
// main thread, so callers publish it as an EventInterrupt rather than
// calling it directly. Without a window there is no menu bar to replace.
func (b *bootstrapHandler) installAppMenu() {
	if !b.hasWindow() {
		return
	}
	appmenu.Install(
		appMenus(appMenuKeyBindings(b.config()), b.mergedRecentWorkspaces(),
			b.appMenuModels(), b.appMenuTutorials(), appMenuQuickMenu{
				available: b.quickMenuAvailable(),
				visible:   b.quickMenuVisible(),
			}),
		b.activateAppMenuCommand)
}

func (b *bootstrapHandler) appMenuModels() []string {
	if b.realIDE == nil {
		return nil
	}
	it := b.realIDE.Models()
	defer func() { _ = it.Close() }()
	var models []string
	for {
		model, ok := it.Next(context.Background())
		if !ok {
			break
		}
		models = append(models, model.Provider+"/"+model.Name)
	}
	slices.Sort(models)
	return slices.Compact(models)
}

// hasWindow reports whether there is a GUI window for native platform UI
// such as the application menu bar.
func (b *bootstrapHandler) hasWindow() bool {
	return b.g != nil && !b.g.Offscreen()
}

func (b *bootstrapHandler) appMenuTutorials() []string {
	if b.realIDE == nil {
		return nil
	}
	return b.realIDE.TutorialNames()
}

// mergedRecentWorkspaces combines the projects opened through the app
// menu with those opened from the command prompt into one recency-
// ordered, de-duplicated, disambiguated list for the Open Recent menu.
// Menu opens lead because they are the most recent user action taken
// through the menu itself.
func (b *bootstrapHandler) mergedRecentWorkspaces() []recentEntry {
	paths := b.recent.paths()
	if b.realIDE != nil {
		paths = append(paths, b.realIDE.RecentWorkspaceOpens()...)
	}
	entries := recentLabels(paths)
	if len(entries) > recentMenuLimit {
		entries = entries[:recentMenuLimit]
	}
	return entries
}

// publishAppMenuInstall schedules a menu (re)install on the main
// thread. Bindings change when the bootstrap wizard writes the chosen
// editor preset, so the menu is rebuilt after the IDE swap.
func (b *bootstrapHandler) publishAppMenuInstall() {
	b.publishEvent(term.Event{Type: term.EventInterrupt, UserFunc: b.installAppMenu})
}

func (b *bootstrapHandler) activateQuickMenuButton(id string) {
	for _, button := range b.quickMenu {
		if button.ID() != id {
			continue
		}
		b.activateAppMenuCommand(appmenu.Command{
			Title:   button.Title,
			Command: button.Command[0],
			Args:    button.Command[1:],
			Key:     appMenuKeyBindings(b.config())[id],
		})
		return
	}
}

func (b *bootstrapHandler) activateAppMenuCommand(cmd appmenu.Command) {
	// An Open Recent item is a panel-table command carrying an explicit
	// path, so it must dispatch straight to the IDE instead of opening
	// the panel to ask for one.
	if _, ok := appMenuPanelCommands[cmd.Command]; ok && len(cmd.Args) > 0 {
		b.activateRecentCommand(cmd)
		return
	}
	// The panel table otherwise takes precedence over chord replay: a
	// menu click must open the native panel even when the command is
	// bound. Without a native panel, which cannot tell its absence from
	// a cancel, the command prompt collects the path instead.
	if opts, ok := appMenuPanelCommands[cmd.Command]; ok {
		if openPanelAvailable() {
			b.activateOpenPanel(cmd, opts)
			return
		}
		cmd = appmenu.Command{
			Title:   cmd.Title,
			Command: "echo",
			Args:    []string{"{prompt}" + cmd.Command + "<space>"},
		}
	}
	// Replaying the chord runs the command through the full handler
	// chain, so authorization, macros, tutorials and the confirm-exit
	// prompt behave exactly as they do for a real keypress.
	if cmd.Key != (term.KeyComb{}) {
		b.publishEvent(term.Event{
			Type: term.EventKey,
			Mod:  cmd.Key.Mod,
			Key:  cmd.Key.Key,
			Ch:   cmd.Key.Ch,
		})
		return
	}
	b.publishEvent(term.Event{Type: term.EventInterrupt, UserFunc: func() {
		if b.realIDE == nil {
			// The wizard is still writing the configuration this
			// command would act on.
			_, _ = b.notifications.Notify(browserapi.LevelWarn,
				"%s is not available during setup", cmd.Title)
			return
		}
		_ = b.dispatchAppMenuCommand(cmd, cmd.Args...)
	}})
}

// activateRecentCommand dispatches an Open Recent item — a workspaceopen
// with a fixed path — on the main thread, recording the open so the
// menu stays ordered by recency.
func (b *bootstrapHandler) activateRecentCommand(cmd appmenu.Command) {
	b.publishEvent(term.Event{Type: term.EventInterrupt, UserFunc: func() {
		if b.realIDE == nil {
			_, _ = b.notifications.Notify(browserapi.LevelWarn,
				"%s is not available during setup", cmd.Title)
			return
		}
		if err := b.dispatchAppMenuCommand(cmd, cmd.Args...); err != nil {
			return
		}
		b.recordRecentOpen(cmd.Command, cmd.Args...)
	}})
}

// activateOpenPanel collects cmd's path argument through the native
// open panel and dispatches the command once per selected path. It
// runs on the main thread — the menu callback — which is also where
// the panel must be shown.
func (b *bootstrapHandler) activateOpenPanel(cmd appmenu.Command, opts openpanel.Options) {
	if b.realIDE == nil {
		// The wizard is still writing the configuration this
		// command would act on.
		b.publishEvent(term.Event{Type: term.EventInterrupt, UserFunc: func() {
			_, _ = b.notifications.Notify(browserapi.LevelWarn,
				"%s is not available during setup", cmd.Title)
		}})
		return
	}
	showOpenPanel(opts, func(paths []string) {
		if len(paths) == 0 {
			return
		}
		b.publishEvent(term.Event{Type: term.EventInterrupt, UserFunc: func() {
			for _, path := range paths {
				if err := b.dispatchAppMenuCommand(cmd, path); err != nil {
					continue
				}
				b.recordRecentOpen(cmd.Command, path)
			}
		}})
	})
}

// dispatchAppMenuCommand closes the command prompt, then runs cmd with
// the given args against the IDE, reporting any error as a notification.
// Menu-driven commands often open their own prompt or picker, so the
// always-on-top command prompt must be dismissed first or the new
// surface renders behind it. Runs on the main thread.
func (b *bootstrapHandler) dispatchAppMenuCommand(cmd appmenu.Command, args ...string) error {
	_ = b.realIDE.CloseCommandPrompt()
	if err := b.realIDE.DispatchCommand(cmd.Command, args...); err != nil {
		_, _ = b.notifications.Notify(browserapi.LevelError,
			"%s: %v", cmd.Title, err)
		return err
	}
	return nil
}

// recordRecentOpen remembers a successful project open so the Open
// Recent menu reflects it, and republishes the menu. Only workspaceopen
// feeds the recent list; other panel commands (edit, view) open files,
// not projects.
func (b *bootstrapHandler) recordRecentOpen(command string, args ...string) {
	if command != cmdWorkspaceOpen || len(args) == 0 {
		return
	}
	b.recent.record(args[0])
	b.publishAppMenuInstall()
}

func (b *bootstrapHandler) writePresetConfig() error {
	body, err := renderPreset(b.chosenEditor, b.chosenMeta, b.telemetryEnabled,
		b.chosenAltModifier, b.chosenCapsLockEsc)
	if err != nil {
		return fmt.Errorf("render preset: %w", err)
	}
	path := filepath.Join(b.dataDir, configFilename)
	body += presetIncludes(path)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		return fmt.Errorf("write preset config %q: %w", path, err)
	}
	return nil
}

// presetIncludes renders the include list of the config at path, so a
// preset written over it keeps the package configs it included; "" when
// it has none or does not parse.
func presetIncludes(path string) string {
	src, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var cfg struct {
		Include []string `yaml:"include"`
	}
	if err := yaml.Unmarshal(src, &cfg); err != nil || len(cfg.Include) == 0 {
		return ""
	}
	rule := "# " + strings.Repeat("-", 75) + "\n"
	return "\n" + rule +
		"# Included configuration files\n#\n" +
		"# Installed packages keep their settings in the files listed here. Later\n" +
		"# files and the settings of this file override earlier ones.\n" +
		rule + "include:\n  - " + strings.Join(cfg.Include, "\n  - ") + "\n"
}

func (b *bootstrapHandler) Close() error {
	b.closingPreIDE = true
	var errs []error
	if b.network != nil {
		if err := b.network.Close(); err != nil {
			errs = append(errs, err)
		}
		b.network = nil
	}
	if b.upgradeMgr != nil {
		if err := b.upgradeMgr.Close(); err != nil {
			errs = append(errs, err)
		}
		b.upgradeMgr = nil
	}
	if b.upgradeCancel != nil {
		b.upgradeCancel()
		b.upgradeCancel = nil
	}
	if b.client != nil {
		if err := b.client.Close(); err != nil {
			errs = append(errs, err)
		}
		b.client = nil
	}
	if b.realIDE != nil {
		if err := b.realIDE.Close(); err != nil {
			errs = append(errs, err)
		}
		b.realIDE = nil
	}
	if b.preIDE != nil {
		if err := b.preIDE.Close(); err != nil {
			errs = append(errs, err)
		}
		b.preIDE = nil
	}
	if b.quickMenuBar != nil {
		if err := b.quickMenuBar.Close(); err != nil {
			errs = append(errs, err)
		}
		b.quickMenuBar = nil
	}
	if b.storage != nil {
		if err := b.storage.Close(); err != nil {
			errs = append(errs, err)
		}
		b.storage = nil
	}
	return errors.Join(errs...)
}

const (
	editorVim      = "vim"
	editorHelix    = "helix"
	editorStandard = "standard"
	editorEmacs    = "emacs"
	// editorModeless is the deprecated alias for editorStandard, kept so
	// existing configs and callers keep working.
	editorModeless = "modeless"
)

// Editor option labels double as map keys in optionToChoice; they must
// stay byte-identical between the prompt and the callback.
const (
	optVimYes   = "    vim    "
	optHelix    = "   helix   "
	optStandard = "   standard   "
	optEmacs    = "   emacs   "
)

var (
	bootstrapVimKeys = []term.KeyComb{
		{Ch: 's'}, {Ch: 'e'}, {Ch: 'v'}, {Ch: 'h'},
	}

	bootstrapWelcomeKeys = []term.KeyComb{
		{Ch: 'g'},
	}
)

const (
	optWelcomeGo = "   Let's go   "
)

const (
	optTelemetryYes = "   yes   "
	optTelemetryNo  = "   no thanks   "
)

var (
	bootstrapTelemetryKeys = []term.KeyComb{
		{Ch: 'y'}, {Ch: 'n'},
	}
	bootstrapCapsLockKeys = []term.KeyComb{
		{Ch: 'y'}, {Ch: 'n'},
	}
	bootstrapAltModifierKeys = []term.KeyComb{
		{Ch: 'r'}, {Ch: 'l'}, {Ch: 'n'},
	}
)

const (
	optCapsLockYes = "   yes   "
	optCapsLockNo  = "   no   "
)

const (
	optAltLeft  = "   left \u2325   "
	optAltRight = "   right \u2325   "
	optAltNone  = "   neither   "
)

func (b *bootstrapHandler) openBootstrapFlow() {
	b.openWelcomePrompt()
}

func (b *bootstrapHandler) prompt(
	message string,
	options []string,
	bindings []term.KeyComb,
	h sdkhandler.PromptHandler,
) browser.Window {
	return b.prompter.Prompt(message, options, bindings, h)
}

func (b *bootstrapHandler) openWelcomePrompt() {
	msg := "## Welcome to Rune\n\n" +
		"Glad you're here. Let's get everything set up.\n\n" +
		"Learning a new editor is hard, and it can feel daunting at first. We've all been there. " +
		"These first steps are designed to make that process easier, and we promise that once Rune starts to click, " +
		"the payoff will be huge.\n\n"
	// macOS always puts <meta> on Command, so the font-size keys can teach
	// it from the first screen. Linux users pick their <meta> key later.
	if b.hostOS() == "darwin" {
		msg += "When you see `<meta>` in a Rune shortcut, press the Command (\u2318) key. " +
			"For example, `<meta-=>` means hold \u2318 and press `=`. Some other apps " +
			"use Option (\u2325) as Meta, but in Rune `<meta>` is always \u2318.\n\n" +
			"If this text is too small, press `<meta-=>` to make the font bigger; " +
			"if it's too big, press `<meta-->` to make it smaller."
	} else {
		msg += "If this text is too small, press the Windows or Super key and `=` to make the font bigger; " +
			"if it's too big, press the Windows or Super key and `-` to make it smaller."
	}
	guard := b.promptGuard()
	b.prompt(
		msg,
		[]string{optWelcomeGo},
		bootstrapWelcomeKeys,
		sdkhandler.FuncPromptHandler(
			guard.onSelect(func(_ int, _ string) {
				b.openVimPrompt()
			}),
			guard.onClose(b.openWelcomePrompt),
		),
	)
}

func (b *bootstrapHandler) openVimPrompt() {
	msg := "## Choose your key bindings\n" +
		"Rune ships with four built-in editors, so pick the one that feels like home.\n\n" +
		"Know vim? Pick **vim** and you get it **everywhere**, not just in editor " +
		"buffers: the terminal, input boxes, and the file explorer.\n\n" +
		"Used to VS Code, Cursor, Sublime or a plain text editor? Pick **standard** and Rune uses " +
		"those familiar, standard key bindings everywhere instead.\n\n" +
		"Prefer Emacs? Pick **emacs** for an Emacs-style keymap everywhere.\n\n" +
		"Coming from Helix? Pick **helix** for its selection-first grammar, " +
		"where a motion picks the target and the operator acts on it.\n\n" +
		"**Which key bindings do you want?**"
	guard := b.promptGuard()
	b.prompt(
		msg,
		[]string{optStandard, optEmacs, optVimYes, optHelix},
		bootstrapVimKeys,
		sdkhandler.FuncPromptHandler(
			guard.onSelect(func(_ int, option string) {
				b.chosenEditor = optionToChoice(option)
				b.chosenMeta = keymeta.Super
				switch b.chosenEditor {
				case editorVim, editorHelix:
					b.openCapsLockPrompt()
				default:
					b.openPromptAfterEditorSetup()
				}
			}),
			guard.onClose(b.openVimPrompt),
		),
	)
}

// openPromptAfterEditorSetup opens the prompt that follows the editor's own
// questions: the meta key prompt when the host offers more than one meaning
// of <meta>, else the Option key prompt on macOS, else the telemetry prompt.
func (b *bootstrapHandler) openPromptAfterEditorSetup() {
	if len(b.metaOptions()) > 1 {
		b.openMetaPrompt()
		return
	}
	if b.hostOS() == "darwin" {
		b.openAltModifierPrompt()
		return
	}
	b.openTelemetryPrompt()
}

func (b *bootstrapHandler) openCapsLockPrompt() {
	name := "Vim"
	if b.chosenEditor == editorHelix {
		name = "Helix"
	}
	msg := "## Use Caps Lock as Escape?\n\n" +
		name + " sends you back to normal mode with the `<esc>` key, so you will press it " +
		"constantly. Caps Lock sits on the home row, and many " + name + " users " +
		"turn it into a second Escape key.\n\n" +
		"This applies inside Rune only and leaves your system settings alone. " +
		"You can change it any time with `gui.key_mapping` in your config.\n\n" +
		"**Already mapped Caps Lock to Escape in your system settings?** Press Caps Lock " +
		"now to check: if this prompt closes, Rune sees it as `<esc>` and you're " +
		"good to go. If nothing happens and you don't already use Caps Lock as " +
		"another key, such as Ctrl, pick **yes**.\n\n" +
		"**Should Caps Lock act as the Escape key?**"
	guard := b.promptGuard()
	b.prompt(
		msg,
		[]string{optCapsLockYes, optCapsLockNo},
		bootstrapCapsLockKeys,
		sdkhandler.FuncPromptHandler(
			guard.onSelect(func(_ int, option string) {
				b.chosenCapsLockEsc = option == optCapsLockYes
				b.openPromptAfterEditorSetup()
			}),
			// Esc closes the prompt, which is how a working system mapping
			// answers it, so dismissing moves on and leaves Caps Lock alone.
			guard.onClose(b.openPromptAfterEditorSetup),
		),
	)
}

// hostOS is the OS the OS-specific prompts are asked for.
func (b *bootstrapHandler) hostOS() string {
	if b.goos != "" {
		return b.goos
	}
	return runtime.GOOS
}

// metaOptions returns the meanings of <meta> the chosen editor is offered
// on this OS.
func (b *bootstrapHandler) metaOptions() []keymeta.Meta {
	mode := b.chosenEditor
	if mode == editorModeless {
		mode = editorStandard
	}
	return keymeta.Options(b.hostOS(), mode)
}

// metaOptionLabel returns the padded prompt label for m. Its first letter
// is the option's key.
func metaOptionLabel(m keymeta.Meta) string {
	return "   " + strings.ToLower(m.Name()) + "   "
}

// metaPromptMessage explains the <meta> choices offered to editor on goos.
// It names the desktop that competes for the keys: on Windows the Windows
// key chords, elsewhere the Super chords of Linux desktops.
func metaPromptMessage(goos, editor string) string {
	msg := "## Choose your `<meta>` key\n\n" +
		"Rune keeps its own commands, such as windows, tabs, workspaces and " +
		"pickers, on one `<meta>` layer. Your editor and terminal keep their " +
		"own keys, and they still get every key first.\n\n"
	switch {
	case goos == "windows" && editor == editorEmacs:
		msg += "Emacs already uses Alt as its Meta. Windows reserves many " +
			"Windows key chords, alone or with Alt or Ctrl, such as `L`, `D` " +
			"or the arrows. Pick **alt+super** or **ctrl+super**, whichever " +
			"clashes least with the Windows shortcuts you use.\n\n"
	case goos == "windows":
		msg += "Windows reserves most Windows key chords, such as the digits, " +
			"`L`, `D` or the arrows, so **alt** is the default: Rune then " +
			"takes the Alt chords your editor leaves free.\n\n"
	case editor == editorEmacs:
		msg += "Emacs already uses Alt as its Meta. Many Linux desktops grab " +
			"Super with the digits, `L` or the arrows, so if yours does, pick " +
			"**ctrl+super** or **alt+super** to move Rune out of their way.\n\n"
	default:
		msg += "Many Linux desktops grab Super with the digits, `L` or the " +
			"arrows. If yours does, pick **alt**: Rune then takes the Alt " +
			"chords your editor leaves free.\n\n"
	}
	return msg + "You can change this later with `gui.meta_key` in your config.\n\n" +
		"**Which key should `<meta>` be?**"
}

func (b *bootstrapHandler) openMetaPrompt() {
	metas := b.metaOptions()
	labels := make([]string, len(metas))
	keys := make([]term.KeyComb, len(metas))
	for i, m := range metas {
		labels[i] = metaOptionLabel(m)
		keys[i] = term.KeyComb{Ch: rune(strings.TrimSpace(labels[i])[0])}
	}
	guard := b.promptGuard()
	b.prompt(
		metaPromptMessage(b.hostOS(), b.chosenEditor),
		labels,
		keys,
		sdkhandler.FuncPromptHandler(
			guard.onSelect(func(_ int, option string) {
				for _, m := range metas {
					if metaOptionLabel(m) == option {
						b.chosenMeta = m
					}
				}
				b.openTelemetryPrompt()
			}),
			guard.onClose(b.openMetaPrompt),
		),
	)
}

func (b *bootstrapHandler) openAltModifierPrompt() {
	msg := "## Choose your Alt/Option (\u2325) key\n\n" +
		"Many keyboard layouts type characters such as `|`, `@` or `{` with " +
		"\u2325 held. Rune can reserve one \u2325 key for typing those " +
		"characters while the other keeps triggering Alt shortcuts. Pick " +
		"**neither** to keep both as shortcuts. You can change this any time " +
		"with `gui.alt_modifier` in your config.\n\n" +
		"**Which \u2325 key should type layout characters?**"
	guard := b.promptGuard()
	b.prompt(
		msg,
		[]string{optAltRight, optAltLeft, optAltNone},
		bootstrapAltModifierKeys,
		sdkhandler.FuncPromptHandler(
			guard.onSelect(func(_ int, option string) {
				switch option {
				case optAltLeft:
					b.chosenAltModifier = gui.AltModifierLeft
				case optAltRight:
					b.chosenAltModifier = gui.AltModifierRight
				default:
					b.chosenAltModifier = gui.AltModifierNone
				}
				b.openTelemetryPrompt()
			}),
			guard.onClose(b.openAltModifierPrompt),
		),
	)
}

func (b *bootstrapHandler) openTelemetryPrompt() {
	msg := "## Help us pick what to build next\n\n" +
		"Rune reports a small amount of anonymous usage data. The most useful " +
		"signal is which languages people actually edit, and it is how we decide " +
		"which language support to build next.\n\n" +
		"We never send file names, paths, file contents, terminal output, or " +
		"anything you type.\n\n" +
		"You can change this any time in your config. A complete report " +
		"and sample payloads are on the Telemetry page in the docs."
	guard := b.promptGuard()
	b.prompt(
		msg,
		[]string{optTelemetryYes, optTelemetryNo},
		bootstrapTelemetryKeys,
		sdkhandler.FuncPromptHandler(
			guard.onSelect(func(_ int, option string) {
				b.telemetryEnabled = telemetryOptionToChoice(option)
				b.scheduleNextTick(func() {
					if err := b.performSwap(); err != nil {
						b.notifyError("finish bootstrap", err)
					}
				})
			}),
			guard.onClose(b.openTelemetryPrompt),
		),
	)
}

// guardedPromptChain runs a bootstrap prompt's dismissal callback,
// usually one that re-opens it, when the prompt was closed without a
// user selection (Esc, mouse dismissal, …). The SDK invokes OnSelect
// synchronously before OnClose, so "advanced" reliably distinguishes
// the two paths.
type guardedPromptChain struct {
	advanced bool
	closing  func() bool
}

func (g *guardedPromptChain) onSelect(next func(int, string)) func(int, string) {
	return func(idx int, option string) {
		g.advanced = true
		next(idx, option)
	}
}

func (g *guardedPromptChain) onClose(dismissed func()) func() error {
	return func() error {
		if !g.advanced && !g.closing() {
			dismissed()
		}
		return nil
	}
}

// promptGuard builds the chain guard for a bootstrap prompt. The
// closing check stops the reopen-on-dismiss chain while the preIDE
// is being torn down (shutdown or swap to the configured IDE), where
// every window close fires OnClose and reopening would resurrect
// prompt windows mid-Close forever.
func (b *bootstrapHandler) promptGuard() *guardedPromptChain {
	return &guardedPromptChain{closing: func() bool { return b.closingPreIDE }}
}

// bootstrapFontSizeDelta reports the font-size adjustment ev requests,
// mirroring the editor presets' <m-=> / <m--> guifontsize bindings.
// Those presets are only written at the end of bootstrap, so the
// bindings the welcome prompt tells the user to press do not exist yet
// and the chords have to be recognized here. The shifted forms count
// too because the prompt copy says "+" and "-".
func bootstrapFontSizeDelta(ev term.Event) int {
	if ev.Type != term.EventKey || ev.Mod&term.ModMeta == 0 {
		return 0
	}
	switch ev.Ch {
	case '=', '+':
		return 1
	case '-', '_':
		return -1
	}
	return 0
}

func (b *bootstrapHandler) adjustBootstrapFontSize(ev term.Event) bool {
	delta := bootstrapFontSizeDelta(ev)
	if delta == 0 || b.g == nil {
		return false
	}
	var err error
	if delta > 0 {
		err = b.g.IncreaseFontSize()
	} else {
		err = b.g.DecreaseFontSize()
	}
	if err != nil {
		b.notifyError("adjust font size", err)
	}
	return true
}

// isBootstrapQuitEvent reports whether ev is the quit chord bound by
// every shipped editor preset. During bootstrap nothing is open and
// nothing is unsaved, so it exits without a confirmation prompt.
func isBootstrapQuitEvent(ev term.Event) bool {
	return ev.Type == term.EventKey && ev.Ch == 'q' && ev.Mod&term.ModMeta != 0
}

// shouldSwallowBootstrapEvent must NOT swallow Esc: the SDK prompt
// relies on Esc to exit, and guardedPromptChain.onClose re-opens
// the prompt right after.
func shouldSwallowBootstrapEvent(ev term.Event) bool {
	if ev.Type != term.EventKey {
		return false
	}
	// preIDE only loads embedded defaults — no user config exists
	// yet — so ':' is hardcoded as the command-prompt activation key.
	if ev.Mod == 0 && ev.Ch == ':' {
		return true
	}
	// Close keybindings from the editor presets. Closing the
	// pre-config IDE's only window would break the wizard:
	//   <m-w> windowclose, <a-w> tabclose, <c-w> tabclose
	//   <m-s-w> / <s-m-w> windowclose (standard overrides)
	if ev.Ch == 'w' && ev.Mod != 0 {
		switch {
		case ev.Mod&term.ModMeta != 0,
			ev.Mod&term.ModAlt != 0,
			ev.Mod&term.ModCtrl != 0:
			return true
		}
	}
	return false
}

func optionToChoice(option string) string {
	switch option {
	case optStandard:
		return editorStandard
	case optEmacs:
		return editorEmacs
	case optHelix:
		return editorHelix
	}
	return editorVim
}

func telemetryOptionToChoice(option string) bool {
	return option == optTelemetryYes
}
