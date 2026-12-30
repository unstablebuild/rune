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
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ernestrc/go-multierror"
	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/blue/release"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/pkgapi"
	"github.com/unstablebuild/rune-go-sdk/api/schemeapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/docmarshal/docbson"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/component"
	handlerapi "github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/codesearch"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/ansiart"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/component/notifications"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/extension"
	"unstable.build/rune/internal/extension/extensionv2"
	"unstable.build/rune/internal/handler"
	"unstable.build/rune/internal/handler/command"
	"unstable.build/rune/internal/handler/finder"
	thandlerrpc "unstable.build/rune/internal/handler/handlerrpc"
	handlermarkdown "unstable.build/rune/internal/handler/markdown"
	"unstable.build/rune/internal/handler/search"
	"unstable.build/rune/internal/ide/console/ideconsole/debugshell"
	"unstable.build/rune/internal/ide/console/ideconsole/workspaceshell"
	"unstable.build/rune/internal/ide/console/llmconsole"
	"unstable.build/rune/internal/ide/console/lspconsole"
	"unstable.build/rune/internal/ide/console/pkgconsole"
	"unstable.build/rune/internal/ide/console/searchconsole"
	"unstable.build/rune/internal/ide/defsearch"
	"unstable.build/rune/internal/ide/fuzzysearch"
	"unstable.build/rune/internal/ide/hostenv"
	"unstable.build/rune/internal/ide/ideacp"
	"unstable.build/rune/internal/ide/ideacp/acpcmd"
	"unstable.build/rune/internal/ide/ideauthorizer"
	"unstable.build/rune/internal/ide/idecursor"
	"unstable.build/rune/internal/ide/idedebug"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/idehistory"
	"unstable.build/rune/internal/ide/idelsp"
	"unstable.build/rune/internal/ide/idelsp/lspcmd"
	"unstable.build/rune/internal/ide/idemacro"
	"unstable.build/rune/internal/ide/idenotice"
	"unstable.build/rune/internal/ide/idepkg"
	"unstable.build/rune/internal/ide/idepkg/pkgrpc"
	"unstable.build/rune/internal/ide/idepkg/pkgtrust"
	"unstable.build/rune/internal/ide/idescavenger"
	"unstable.build/rune/internal/ide/idestatus"
	"unstable.build/rune/internal/ide/idetask"
	"unstable.build/rune/internal/ide/keymeta"
	"unstable.build/rune/internal/ide/regexsearch"
	"unstable.build/rune/internal/ide/semanticsearch"
	"unstable.build/rune/internal/ide/semanticsetup"
	"unstable.build/rune/internal/ide/syntax/multitree"
	"unstable.build/rune/internal/ide/syntax/symboldb"
	"unstable.build/rune/internal/ide/syntax/treesitter"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/gogit"
	"unstable.build/rune/internal/ide/vctrl/hostcli"
	"unstable.build/rune/internal/llm/llamacpp"
	"unstable.build/rune/internal/llm/llamaserver"
	"unstable.build/rune/internal/llm/llmrouter"
	"unstable.build/rune/internal/llm/llmsearch"
	"unstable.build/rune/internal/localstorage"
	"unstable.build/rune/internal/localstorage/writeasync"
	"unstable.build/rune/internal/term/programstatus"
	"unstable.build/rune/internal/term/vte"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/emacs"
	"unstable.build/rune/internal/text/exoeditor"
	"unstable.build/rune/internal/text/exofallback"
	"unstable.build/rune/internal/text/helix"
	"unstable.build/rune/internal/text/standard"
	"unstable.build/rune/internal/text/textrpc"
	"unstable.build/rune/internal/text/vi"
	"unstable.build/rune/internal/workspace"
	tworkspacerpc "unstable.build/rune/internal/workspace/workspacerpc"
)

const (
	cmdSwitchToWorkspace = "workspacefocus"
	cmdMoveWorkspace     = "workspacemove"
	cmdNextWorkspace     = "workspacenext"
	cmdPreviousWorkspace = "workspaceprevious"
	cmdCloseWorkspace    = "workspaceclose"
	cmdReloadWorkspace   = "workspacereload"
	cmdAddWorkspace      = "workspaceopen"
	cmdRenameWorkspace   = "workspacerename"
	cmdWorkspaceReady    = "workspaceready"
	cmdExtensionReady    = "extensionready"
	cmdMacroRecord       = "record"
	workspaceSlots       = 9
)

var (
	defaultModalCommandKey    = term.KeyComb{Ch: ':'}
	defaultModelessCommandKey = term.KeyComb{Key: term.KeySpace, Mod: term.ModCtrl}
)

var _ text.EventPublisher = (*workspaceManagerHandler)(nil)

type workspaceManagerHandler struct {
	mu         sync.Locker
	pkgmanager *localPkgManager
	// gitRemoteURL, when non-nil, overrides how git package IDs map to
	// git remote URLs. Production leaves it nil (clone from the host in
	// the id); tests point it at a local fixture git server.
	gitRemoteURL func(pkgID string) string
	// hostRunner, when non-nil, runs the command line tools of code
	// hosts, such as gh, in place of the workspace's executor. Tests
	// script it.
	hostRunner hostcli.Runner
	// git opens the repositories of reviews. init leaves reviews without
	// git when it is nil.
	git vctrl.Git
	// reviews opens the reviews of what the workspaces haven't checked
	// out.
	reviews *reviewCheckouts
	// localExecutor runs the llama-servers of local models on this
	// machine. The IDE owns it, as the servers outlive every workspace:
	// a workspace's executor is closed with the workspace.
	localExecutor      *extensionsExecutor
	exitPromptOpen     bool
	scheduleNextTick   func(func()) bool
	confirmedForceExit bool
	notifications      *notisManager
	storage            storageapi.Service
	ideStorage         storageapi.Service
	// commandLogStorage keeps how the commands of every workspace were
	// authorized, for authorizer log.
	commandLogStorage storageapi.Service
	// directories are the search indexes of directories outside the
	// workspaces, and dirGate answers every workspace's searches of them;
	// both are nil when they could not open.
	directories *llmsearch.Directories
	dirGate     *directoryGate
	// regexDirs are the trigram indexes of the directories searched by
	// regexp.
	regexDirs *regexDirectories
	// asyncStorage is ideStorage writing behind the caller, for what the
	// event loop stores and only reads back through it.
	asyncStorage storageapi.Service
	// indexesOpened is set once a workspace opened its indexes.
	indexesOpened     atomic.Bool
	workspace         workspace.WorkspaceManager
	clip              clipboard.Register
	macro             *idemacro.Recorder
	macroPlayer       *idemacro.Player
	events            *eventRouter
	tabsClickCallback func(int) bool
	extensionRunner   ExtensionsRunner
	sponsorsURL       string
	trust             *pkgtrust.Store
	sixDir            string
	extensionsStorage storageapi.Service
	configPath        string
	llmRouter         *llmrouter.Router
	// authorizerLLM calls the model of authorizer.mode model. Nil calls
	// it through llmRouter.
	authorizerLLM           llmapi.Service
	frameCharSet            component.FrameCharSet
	tabBarOffset            int
	rightInset              int
	tabBarHeight            int
	builtinExtensions       map[string]Extension
	workspaceConfigFilename string
	workspaceBarKind        workspaceBarKind
	userHome                string
	state                   *idehistory.Store
	scavenger               *idescavenger.Cleaner
	workspacesBarHeight     int
	workspacesIcon          rune
	externalCommands        map[string]externalCommand
	externalREPLCommands    map[string]externalREPLCommand
	externalEvents          []externalEvents
	initialVTECapacity      int
	dispatchOnPreview       map[string]previewFunc
	debugCommands           bool
	frame                   bool
	streamingOpen           bool
	reloadConfig            func() (ideConfig, error)
	startupWorkspace        bool
	lastSession             idehistory.Session
	reopenPending           bool
	sessionReopenDisabled   bool
	// wallpaperScripts is the one every config read shares; workspacereload
	// runs its scripts again.
	wallpaperScripts *ansiart.Scripts
	// extensionStartDelay is how long an installed workspace waits before
	// it starts its extensions; nil starts them at once.
	extensionStartDelay     func() time.Duration
	configChangeHook        func(ConfigChange) (ConfigChangeResult, error)
	colorThemePreview       func(name string) (restore func(), ok bool)
	configChange            configChangeState
	configWatcher           *configWatcher
	watchedFilesChangeHook  func(int)
	windowTitleHook         func(string)
	tutorialsInstalled      func(names []string) ([]string, error)
	onboardingActive        func() bool
	commandObserver         *commandObserverRegistry
	commandHistory          command.HistoryAccessor
	workspaceOpenCompleters map[string]command.Completer
	trustedWorkspaceConfigs map[string]struct{}
	workspaceTrust          *workspaceTrust

	union        handlerapi.FrameUnion
	bar          handler.Tabs
	shadedBar    *handler.ShadedTabs
	barIdxToSlot []int
	// barFocusAttr and friends are the bar's own focus-dependent
	// attributes, which the status and notification decorations are
	// layered over.
	barFocusAttr        term.Attributes
	barNonFocusAttr     term.Attributes
	barFocusIconAttr    term.Attributes
	barNonFocusIconAttr term.Attributes
	barHighlightAttr    term.Attributes
	// graphics holds the images of the bar, which it takes from images.
	// Nil until the bar is styled.
	graphics *tcomponent.FrameGraphics
	// images holds the images of the HUD, which loadHUD reads again and
	// applyHUD installs.
	images *imageuri.Cache
	// hud is the latest HUD applyHUD installed, nil before the first.
	// hudLoads counts the HUD loads started, which builds compare with
	// hud.load to tell whether they read the config before it.
	hud            *HUD
	hudLoads       atomic.Uint64
	status         *idestatus.Store
	focusProxy     handler.Proxy
	width, height  int
	workspaces     [workspaceSlots]*workspaceHandler
	workspaceCount int
	focus          int
	// unfocused is set while the host terminal reports that Rune lost
	// focus, when the user sees none of the workspaces.
	unfocused           bool
	theme               ThemeColors
	homeURI             workspaceapi.URI
	homeWorkspace       workspace.Workspace
	empty               *ex
	homeRunner          extension.Runner
	homeInstallDir      string
	homeLSPManager      *idelsp.Manager
	homeDAPManager      *idedebug.Manager
	homeACPManager      *ideacp.Manager
	openPrevFiles       []idehistory.File
	openPrevFilesEx     *ex
	openPrevWindows     map[uint64]browser.Window
	shaderRunner        *shaderRunner
	pending             map[string]*pendingWorkspace
	lastReservedPending *pendingWorkspace
	pendingWG           sync.WaitGroup
	closing             map[string]chan struct{}
	closeWG             sync.WaitGroup

	extReadyWait   time.Duration
	extCommandWait time.Duration
	extHandleWait  time.Duration
	// workspaceImagesTimeout bounds how long a workspace build waits for
	// the HUD images of its config, counted from the start of the build.
	workspaceImagesTimeout time.Duration
}

type openFileTarget struct {
	workspaceIdx int
	workspace    *workspaceHandler
	tab          *browser.Tab
}

const (
	pendingBuildActive uint32 = iota
	pendingBuildReturned
	pendingBuildCancelClosing
)

type pendingWorkspace struct {
	uri               workspaceapi.URI
	slot              int
	cancelCtx         func()
	canceled          atomic.Bool
	buildPhase        atomic.Uint32
	onReady           []readyJob
	background        bool
	cwd               workspace.Workspace
	teardownBegin     sync.Once
	teardownStart     sync.Once
	teardownFinish    sync.Once
	detachedWorkspace workspace.Workspace
	buildReleased     chan struct{}
	closeGate         chan struct{}
	ownsCloseGate     bool
}

// readyJob is a command workspaceready queued until a pending workspace
// opens. An empty cmd runs nothing. A non-nil waiter is already claimed
// and must receive exactly one result.
type readyJob struct {
	cmd    []string
	waiter *textrpc.Waiter
}

// failReady reports err to the waiters of the commands still queued on p,
// which will not open.
func (p *pendingWorkspace) failReady(err error) {
	for _, job := range p.onReady {
		if job.waiter != nil {
			job.waiter.Ch <- err
		}
	}
	p.onReady = nil
}

// takesFocus reports whether p takes focus when it opens: unless it was
// put in the background, it opens into the slot in sight, or a command
// workspaceready queued on it expects it in focus.
func (p *pendingWorkspace) takesFocus(focus int) bool {
	return !p.background || p.slot == focus ||
		slices.ContainsFunc(p.onReady, func(job readyJob) bool { return len(job.cmd) > 0 })
}

// resultWaitKey marks a dispatch whose caller waits for the result of
// commands that finish after they return: workspaceready and
// extensionready running their command, and the saves of write and
// writeall. Alias steps and extensions attach a waiter to every dispatch
// too, but a claimed waiter holds their dispatch slot, so these commands
// claim one only when asked to.
type resultWaitKey struct{}

func withResultWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, resultWaitKey{}, true)
}

// resultWaiter returns the waiter of ctx if its dispatch was marked with
// withResultWait, nil otherwise.
func resultWaiter(ctx context.Context) *textrpc.Waiter {
	if ctx.Value(resultWaitKey{}) == nil {
		return nil
	}
	w, _ := textrpc.WaiterFromContext(ctx)
	return w
}

// readyDispatchCtx is the context of a command workspaceready dispatches:
// it reports on w, if not nil, and passes the resultWait mark on.
func readyDispatchCtx(w *textrpc.Waiter) context.Context {
	if w == nil {
		return context.Background()
	}
	return withResultWait(textrpc.ContextWithWaiter(context.Background(), w))
}

type visibleWorkspaceManager struct {
	parent  *workspaceManagerHandler
	manager workspace.WorkspaceManager
}

func (m visibleWorkspaceManager) AcquireWorkspace(
	ctx context.Context, uri workspaceapi.URI,
) (workspace.Workspace, error) {
	return m.manager.AcquireWorkspace(ctx, uri)
}

func (m visibleWorkspaceManager) Workspace(
	file workspaceapi.URI,
) (workspace.Workspace, bool, error) {
	target, ok := m.parent.workspaceForFile(file)
	if !ok || target == nil || target.workspace == nil || target.workspace.ex == nil {
		return nil, false, nil
	}
	return target.workspace.ex.workspace, true, nil
}

func (m visibleWorkspaceManager) RegisterScheme(
	scheme string, fn schemeapi.SchemeFunc,
) error {
	return m.manager.RegisterScheme(scheme, fn)
}

func (m visibleWorkspaceManager) UnregisterScheme(scheme string) error {
	return m.manager.UnregisterScheme(scheme)
}

func (m visibleWorkspaceManager) ReleaseWorkspace(
	uri workspaceapi.URI,
) (workspace.Workspace, bool) {
	return m.manager.ReleaseWorkspace(uri)
}

func (h *workspaceManagerHandler) newEditor(
	reloader exoeditor.Reloader,
	cwd workspaceapi.URI, ws workspace.Workspace, tm browser.TabManager,
	terminal schemeapi.Terminal, cfg ideConfig, svc vctrl.Service,
	statusBars *text.StatusBarStyles,
) (text.Editor, error) {
	switch cfg.editorMode() {
	case editorModeVim:
		return h.newBuiltinModalEditor(cwd, cfg, svc, statusBars, h), nil
	case editorModeHelix:
		return h.newBuiltinHelixEditor(cwd, cfg, svc, statusBars, h), nil
	case editorModeStandard:
		return h.newBuiltinStandardEditor(cwd, cfg, svc, statusBars, h), nil
	case editorModeEmacs:
		return h.newBuiltinEmacsEditor(cwd, cfg, svc, statusBars, h), nil
	case editorModeExo:
		return h.newExoFallbackEditor(
			reloader, cwd, ws, tm, terminal, cfg, svc, statusBars), nil
	default:
		panic("invalid editor mode")
	}
}

// newReviewEditor returns the built-in editor the user configured, the
// fallback under exo, for the panes of reviews. It registers no commands
// with the workspace, whose editor registers them for every file.
func (h *workspaceManagerHandler) newReviewEditor(
	cwd workspaceapi.URI, cfg ideConfig, svc vctrl.Service,
	statusBars *text.StatusBarStyles,
) text.Editor {
	switch cfg.pkgEditorMode() {
	case editorModeHelix:
		return h.newBuiltinHelixEditor(cwd, cfg, svc, statusBars, nil)
	case editorModeStandard:
		return h.newBuiltinStandardEditor(cwd, cfg, svc, statusBars, nil)
	case editorModeEmacs:
		return h.newBuiltinEmacsEditor(cwd, cfg, svc, statusBars, nil)
	}
	return h.newBuiltinModalEditor(cwd, cfg, svc, statusBars, nil)
}

func (h *workspaceManagerHandler) newBuiltinModalEditor(
	cwd workspaceapi.URI, cfg ideConfig, svc vctrl.Service,
	statusBars *text.StatusBarStyles, registry text.WorkspaceCommandRegistry,
) text.Editor {
	auxBarConfig := cfg.auxiliaryBarConfig(h, svc)
	iconsBarConfig := cfg.iconsBarConfig(h)
	statusBarConfig := cfg.statusBarConfig(cwd, h, svc, h.events.newInterrupter(cwd))
	statusBarConfig.Styles = statusBars
	viOpts := append([]vi.Option{},
		vi.WithResAttr(cfg.vimResultAttr()),
		vi.WithBarAttr(cfg.vimMessageBarAttr()),
		vi.WithMessageBarLayout(cfg.vimMessageBarLayout()),
		vi.WithTabspaces(cfg.editorTabspaces()),
		vi.WithIndents(cfg.editorIndents()),
		vi.WithRuler(cfg.editorRuler()),
		vi.WithAutoPair(cfg.editorAutoPair()),
		vi.WithComments(cfg.editorComments()),
		vi.WithScheduleNextTick(cfg.scheduleNextTick),
		vi.WithAttr(cfg.vimAttr()),
		vi.WithAuxiliaryBar(cfg.auxiliaryBarEnabled(), auxBarConfig),
		vi.WithHatch(cfg.eofHatch()),
		vi.WithIconsBar(cfg.iconsBarEnabled(), iconsBarConfig),
		vi.WithGitIcons(cfg.gitIconsEnabled()),
		vi.WithStatusBarConfig(cfg.statusBarEnabled(), statusBarConfig),
		vi.WithHideInitialFolds(cfg.initialFolds()),
		vi.WithClipboard(h.clip),
		vi.WithMacroRecorder(h.macro),
		vi.WithMacroPlayer(h.macroPlayer),
		vi.WithWorkspaceCommandRegistry(cwd, registry),
		vi.WithAutoCenter(true),
		vi.WithWindowManager(currentWorkspaceWindowManager{root: h}),
		vi.WithNotifications(h.notifications.current()),
	)
	return vi.Editor(viOpts...)
}

func (h *workspaceManagerHandler) newBuiltinHelixEditor(
	cwd workspaceapi.URI, cfg ideConfig, svc vctrl.Service,
	statusBars *text.StatusBarStyles, registry text.WorkspaceCommandRegistry,
) text.Editor {
	auxBarConfig := cfg.auxiliaryBarConfig(h, svc)
	iconsBarConfig := cfg.iconsBarConfig(h)
	statusBarConfig := cfg.statusBarConfig(cwd, h, svc, h.events.newInterrupter(cwd))
	statusBarConfig.Styles = statusBars
	return helix.Editor(
		helix.WithResAttr(cfg.helixResultAttr()),
		helix.WithBarAttr(cfg.helixMessageBarAttr()),
		helix.WithMessageBarLayout(cfg.helixMessageBarLayout()),
		helix.WithTabspaces(cfg.editorTabspaces()),
		helix.WithIndents(cfg.editorIndents()),
		helix.WithRuler(cfg.editorRuler()),
		helix.WithAutoPair(cfg.editorAutoPair()),
		helix.WithComments(cfg.editorComments()),
		helix.WithScheduleNextTick(cfg.scheduleNextTick),
		helix.WithAttr(cfg.helixAttr()),
		helix.WithAuxiliaryBar(cfg.auxiliaryBarEnabled(), auxBarConfig),
		helix.WithHatch(cfg.eofHatch()),
		helix.WithIconsBar(cfg.iconsBarEnabled(), iconsBarConfig),
		helix.WithGitIcons(cfg.gitIconsEnabled()),
		helix.WithStatusBarConfig(cfg.statusBarEnabled(), statusBarConfig),
		helix.WithHideInitialFolds(cfg.initialFolds()),
		helix.WithClipboard(h.clip),
		helix.WithMacroRecorder(h.macro),
		helix.WithMacroPlayer(h.macroPlayer),
		helix.WithWorkspaceCommandRegistry(cwd, registry),
		helix.WithAutoCenter(true),
		// See newBuiltinModalEditor for why we route notifications.
		helix.WithNotifications(h.notifications.current()),
	)
}

func (h *workspaceManagerHandler) newBuiltinStandardEditor(
	cwd workspaceapi.URI, cfg ideConfig, svc vctrl.Service,
	statusBars *text.StatusBarStyles, registry text.WorkspaceCommandRegistry,
) text.Editor {
	auxBarConfig := cfg.auxiliaryBarConfig(h, svc)
	iconsBarConfig := cfg.iconsBarConfig(h)
	statusBarConfig := cfg.statusBarConfig(cwd, h, svc, h.events.newInterrupter(cwd))
	statusBarConfig.Styles = statusBars
	wm := currentWorkspaceWindowManager{root: h}
	searchConfig := cfg.standardSearchConfig(wm)
	searchConfig.ButtonImages = wm.ButtonImages
	return standard.Editor(
		standard.WithCommandBar(true),
		standard.WithSearchConfig(searchConfig),
		standard.WithTabspaces(cfg.editorTabspaces()),
		standard.WithIndents(cfg.editorIndents()),
		standard.WithRuler(cfg.editorRuler()),
		standard.WithAutoPair(cfg.editorAutoPair()),
		standard.WithComments(cfg.editorComments()),
		standard.WithScheduleNextTick(cfg.scheduleNextTick),
		standard.WithAttr(cfg.standardAttr()),
		standard.WithAuxiliaryBar(cfg.auxiliaryBarEnabled(), auxBarConfig),
		standard.WithHatch(cfg.eofHatch()),
		standard.WithIconsBar(cfg.iconsBarEnabled(), iconsBarConfig),
		standard.WithGitIcons(cfg.gitIconsEnabled()),
		standard.WithHideInitialFolds(cfg.initialFolds()),
		standard.WithClipboard(h.clip),
		standard.WithMacroRecorder(h.macro),
		standard.WithMacroPlayer(h.macroPlayer),
		standard.WithStatusBarConfig(cfg.statusBarEnabled(), statusBarConfig),
		standard.WithWorkspaceCommandRegistry(cwd, registry),
		standard.WithAutoCenter(true),
		// See newBuiltinModalEditor for why we route notifications.
		standard.WithNotifications(h.notifications.current()),
	)
}

func (h *workspaceManagerHandler) newBuiltinEmacsEditor(
	cwd workspaceapi.URI, cfg ideConfig, svc vctrl.Service,
	statusBars *text.StatusBarStyles, registry text.WorkspaceCommandRegistry,
) text.Editor {
	auxBarConfig := cfg.auxiliaryBarConfig(h, svc)
	iconsBarConfig := cfg.iconsBarConfig(h)
	statusBarConfig := cfg.statusBarConfig(cwd, h, svc, h.events.newInterrupter(cwd))
	statusBarConfig.Styles = statusBars
	return emacs.Editor(
		emacs.WithCommandBar(true),
		emacs.WithResAttr(cfg.emacsResultAttr()),
		emacs.WithBarAttr(cfg.emacsMessageBarAttr()),
		emacs.WithMessageBarLayout(cfg.emacsMessageBarLayout()),
		emacs.WithTabspaces(cfg.editorTabspaces()),
		emacs.WithIndents(cfg.editorIndents()),
		emacs.WithRuler(cfg.editorRuler()),
		emacs.WithAutoPair(cfg.editorAutoPair()),
		emacs.WithComments(cfg.editorComments()),
		emacs.WithScheduleNextTick(cfg.scheduleNextTick),
		emacs.WithAttr(cfg.emacsAttr()),
		emacs.WithAuxiliaryBar(cfg.auxiliaryBarEnabled(), auxBarConfig),
		emacs.WithHatch(cfg.eofHatch()),
		emacs.WithIconsBar(cfg.iconsBarEnabled(), iconsBarConfig),
		emacs.WithGitIcons(cfg.gitIconsEnabled()),
		emacs.WithHideInitialFolds(cfg.initialFolds()),
		emacs.WithClipboard(h.clip),
		emacs.WithMacroRecorder(h.macro),
		emacs.WithMacroPlayer(h.macroPlayer),
		emacs.WithStatusBarConfig(cfg.statusBarEnabled(), statusBarConfig),
		emacs.WithWorkspaceCommandRegistry(cwd, registry),
		emacs.WithAutoCenter(true),
		// See newBuiltinModalEditor for why we route notifications.
		emacs.WithNotifications(h.notifications.current()),
	)
}

func (h *workspaceManagerHandler) newExoFallbackEditor(
	reloader exoeditor.Reloader,
	cwd workspaceapi.URI, ws workspace.Workspace,
	tm browser.TabManager, terminal schemeapi.Terminal,
	cfg ideConfig, svc vctrl.Service, statusBars *text.StatusBarStyles,
) text.Editor {
	var fallback text.Editor
	switch cfg.exoFallback() {
	case editorFallbackHelix:
		fallback = h.newBuiltinHelixEditor(cwd, cfg, svc, statusBars, h)
	case editorFallbackStandard:
		fallback = h.newBuiltinStandardEditor(cwd, cfg, svc, statusBars, h)
	case editorFallbackEmacs:
		fallback = h.newBuiltinEmacsEditor(cwd, cfg, svc, statusBars, h)
	default:
		fallback = h.newBuiltinModalEditor(cwd, cfg, svc, statusBars, h)
	}
	return exofallback.New(
		cfg.exoCommand(),
		cfg.exoGoto(),
		cfg.exoQuit(),
		cfg.scheduleNextTick,
		ws,
		cwd,
		h.notifications.current(),
		exoeditor.PublisherFunc(h.events.newPublisher(cwd)),
		terminal,
		ws, // executor
		tm,
		cfg.terminalConfig(),
		reloader,
		fallback,
		h.envSource,
		cfg.exoExperimentalHighlights(),
		h,
		svc,
		h.clip,
	)
}

func (h *workspaceManagerHandler) newPromptEditor(
	cfg ideConfig,
) command.Editor {
	switch cfg.pkgEditorMode() {
	case editorModeStandard:
		return standardPromptEditor{
			tabspaces:        cfg.editorTabspaces(),
			indents:          cfg.editorIndents(),
			scheduleNextTick: cfg.scheduleNextTick,
			clipboard:        h.clip,
			autoPair:         cfg.editorAutoPair(),
			goos:             cfg.hostOS(),
		}
	case editorModeEmacs:
		return emacsPromptEditor{
			tabspaces:        cfg.editorTabspaces(),
			indents:          cfg.editorIndents(),
			scheduleNextTick: cfg.scheduleNextTick,
			clipboard:        h.clip,
			autoPair:         cfg.editorAutoPair(),
		}
	case editorModeVim:
		return viPromptEditor{
			tabspaces:        cfg.editorTabspaces(),
			indents:          cfg.editorIndents(),
			scheduleNextTick: cfg.scheduleNextTick,
			clipboard:        h.clip,
			autoPair:         cfg.editorAutoPair(),
		}
	case editorModeHelix:
		return helixPromptEditor{
			tabspaces:        cfg.editorTabspaces(),
			indents:          cfg.editorIndents(),
			scheduleNextTick: cfg.scheduleNextTick,
			clipboard:        h.clip,
			autoPair:         cfg.editorAutoPair(),
		}
	default:
		panic("invalid editor mode")
	}
}

type standardPromptEditor struct {
	tabspaces        int
	indents          text.IndentConfig
	scheduleNextTick func(func()) bool
	clipboard        clipboard.Register
	autoPair         bool
	// goos picks the keymap, as the buffer editor's default does.
	goos string
}

func (m standardPromptEditor) Edit(buf *cell.Buffer) command.EditHandler {
	uri := workspaceapi.RandomURI("memory")
	opts := []standard.Option{
		standard.WithCommandBar(false),
		standard.WithTabspaces(m.tabspaces),
		standard.WithIndents(m.indents),
		standard.WithScheduleNextTick(m.scheduleNextTick),
		standard.WithClipboard(m.clipboard),
		standard.WithAutoPair(m.autoPair),
		standard.WithWrap(false),
	}
	keymap := standard.KeymapLinux
	if m.goos == "darwin" {
		keymap = standard.KeymapMacOS
	}
	return standard.NewHandler(buf, uri, text.IndentRuneTab, m.tabspaces,
		append(opts, standard.WithKeymap(keymap))...)
}

type emacsPromptEditor struct {
	tabspaces        int
	indents          text.IndentConfig
	scheduleNextTick func(func()) bool
	clipboard        clipboard.Register
	autoPair         bool
}

func (m emacsPromptEditor) Edit(buf *cell.Buffer) command.EditHandler {
	uri := workspaceapi.RandomURI("memory")
	return emacs.NewHandler(buf, uri, text.IndentRuneTab, m.tabspaces,
		emacs.WithCommandBar(false),
		emacs.WithTabspaces(m.tabspaces),
		emacs.WithIndents(m.indents),
		emacs.WithScheduleNextTick(m.scheduleNextTick),
		emacs.WithClipboard(m.clipboard),
		emacs.WithAutoPair(m.autoPair),
		emacs.WithWrap(false),
	)
}

type viPromptEditor struct {
	tabspaces        int
	indents          text.IndentConfig
	scheduleNextTick func(func()) bool
	clipboard        clipboard.Register
	autoPair         bool
}

func (v viPromptEditor) Edit(buf *cell.Buffer) command.EditHandler {
	uri := workspaceapi.RandomURI("memory")
	return vi.NewWithIndent(buf, uri, text.IndentRuneTab, v.tabspaces,
		vi.WithTabspaces(v.tabspaces),
		vi.WithIndents(v.indents),
		vi.WithScheduleNextTick(v.scheduleNextTick),
		vi.WithClipboard(v.clipboard),
		vi.WithAutoPair(v.autoPair),
		vi.WithWrap(false),
	)
}

type helixPromptEditor struct {
	tabspaces        int
	indents          text.IndentConfig
	scheduleNextTick func(func()) bool
	clipboard        clipboard.Register
	autoPair         bool
}

func (p helixPromptEditor) Edit(buf *cell.Buffer) command.EditHandler {
	uri := workspaceapi.RandomURI("memory")
	return helix.NewWithIndent(buf, uri, text.IndentRuneTab, p.tabspaces,
		helix.WithTabspaces(p.tabspaces),
		helix.WithIndents(p.indents),
		helix.WithScheduleNextTick(p.scheduleNextTick),
		helix.WithClipboard(p.clipboard),
		helix.WithAutoPair(p.autoPair),
		helix.WithWrap(false),
	)
}

func (h *workspaceManagerHandler) init(
	cwd *workspaceapi.URI, homeDirUri workspaceapi.URI,
	manager workspace.WorkspaceManager,
	notiConfig notifications.Config,
	cfg ideConfig, storage storageapi.Service, sixDir string,
	publishEvent func(term.Event) bool,
	extensionRunner ExtensionsRunner, trust *pkgtrust.Store, locker sync.Locker,
	builtinExtensions map[string]Extension,
	reloadConfig func() (ideConfig, error), workspaceConfigFilename string,
	tabBarOffset, rightInset, tabBarHeight int, workspacesIcon rune,
	workspacesBarHeight, workspacesBarOffset int, workspacesBarFrame bool,
	tabsClickCallback func(int) bool,
	releaseManager release.Manager,
	shaderRunner *shaderRunner,
	initialVTECapacity int,
	dispatchOnPreview map[string]previewFunc,
	debugCommands bool,
	streamingOpen bool,
	commandObserver *commandObserverRegistry,
) (err error) {
	ctx := context.Background()

	if h.tutorialsInstalled == nil {
		panic("workspaceManagerHandler.init: tutorialsInstalled is required")
	}
	h.storage = storage
	h.ideStorage = storageapi.WithPartition(h.storage, "ide")
	h.commandLogStorage = storageapi.WithPartition(h.storage, "authorizer-commands")
	h.asyncStorage = writeasync.New(storageapi.WithPartition(h.storage, "ide"))
	h.workspaceTrust = newWorkspaceTrust(
		storageapi.WithPartition(h.ideStorage, workspaceTrustPartition),
		h.trustedWorkspaceConfigs, h.promptWorkspaceTrust)
	h.commandHistory = search.NewHistory(
		h.asyncStorage, commandHistoryDocumentID, cfg.commandMaxHistory())
	cfg.storage = h.ideStorage
	if cfg.images == nil {
		cfg.images = NewImageCache(storage)
	}
	h.images = cfg.images
	h.events = newEventRouter(publishEvent)
	h.frameCharSet = cfg.windowFrameCharset()
	notiConfig.Interrupter = h.events.globalInterrupter()
	notiConfig.RightInset = rightInset
	h.notifications = newWorkspaceNotifications(h.ideStorage, notiConfig, h)
	h.shaderRunner = shaderRunner
	h.mu = locker
	h.externalCommands = make(map[string]externalCommand)
	h.externalREPLCommands = make(map[string]externalREPLCommand)
	h.frame = cfg.frame()
	h.scheduleNextTick = cfg.scheduleNextTick
	h.configPath = cfg.configPath
	h.reloadConfig = reloadConfig
	h.wallpaperScripts = cfg.wallpaperScripts
	h.workspaceConfigFilename = workspaceConfigFilename
	h.tabsClickCallback = tabsClickCallback
	h.workspace = manager
	h.clip = cfg.clipboard()
	h.macro = idemacro.New(h.clip, h.notifications.current(), cfg.commandKey())
	h.macroPlayer = idemacro.NewPlayer(h.clip, h.macro, h.events.globalPublisher())
	h.sixDir = sixDir
	// One extensions storage per process: every workspace's extension
	// runner serves this same service. See extension.StorageResources.
	h.extensionsStorage = localstorage.New(
		ctx, filepath.Join(sixDir, "extensions"), docbson.Marshaler())
	h.extensionRunner = extensionRunner
	h.trust = trust
	h.builtinExtensions = builtinExtensions
	h.initialVTECapacity = initialVTECapacity
	h.dispatchOnPreview = dispatchOnPreview
	if h.dispatchOnPreview == nil {
		h.dispatchOnPreview = make(map[string]previewFunc)
	}

	h.workspacesIcon = workspacesIcon
	h.tabBarOffset = tabBarOffset
	h.rightInset = rightInset
	h.tabBarHeight = tabBarHeight
	h.debugCommands = debugCommands
	h.streamingOpen = streamingOpen
	h.commandObserver = commandObserver
	h.pending = make(map[string]*pendingWorkspace)
	if h.git == nil {
		h.git = vctrl.NoGit{}
	}
	h.reviews = newReviewCheckouts(h)
	h.closing = make(map[string]chan struct{})
	h.extReadyWait = extensionReadyWait
	h.extCommandWait = extensionCommandWait
	h.extHandleWait = extensionHandleWait
	h.workspaceImagesTimeout = workspaceImagesTimeout
	h.status = idestatus.New(statusWorkspaces{h}, tabStatusConfigFor(cfg),
		cfg.statusNotifyConfig(), cfg.sounds, cfg.statusInboxStyle(), h.frameGraphics(),
		h.scheduleNextTick, h.events.globalInterrupter())

	// Files and workspaces under the home directory share this manager
	// entry; the reference held here for the IDE's lifetime keeps their
	// release from closing the home scheme. Manager.Close still tears it
	// down at shutdown.
	homeWorkspace, err := h.workspace.AcquireWorkspace(ctx, homeDirUri)
	if err != nil {
		return fmt.Errorf("add home workspace: %v", err)
	}

	h.homeURI = homeDirUri
	h.homeWorkspace = homeWorkspace
	h.configWatcher = newConfigWatcher(homeWorkspace, func() {
		h.configChanged(configChangeRequest{source: "file saved"})
	})
	h.configWatcher.set(cfg.watchedFiles())
	h.setReleaseManager(releaseManager)
	// Construct the llama-server pools, search service and router here,
	// after setReleaseManager has installed h.pkgmanager and
	// h.notifications is set. Each pool takes stable, non-nil IDE-scoped
	// handles; the "server not installed" state lives inside the locator,
	// never in a nil dependency. Chat and embedding models run in separate
	// pools so a search never evicts the chat model.
	llmCfg := cfg.llmConfig()
	searchCfg := cfg.searchConfig()
	cacheDir := llmCfg.Local.ModelsCacheDir
	if cacheDir == "" {
		cacheDir = filepath.Join(sixDir, "models")
	}
	registry, err := llamacpp.NewRegistry(cacheDir)
	if err != nil {
		return fmt.Errorf("init local model registry: %w", err)
	}
	h.localExecutor, err = newExtensionsExecutor()
	if err != nil {
		return fmt.Errorf("init local models executor: %w", err)
	}
	localBackend := llamaserver.New(
		llmCfg.Local.Service,
		h.localExecutor,
		h.localServerLocator(llmCfg.Local.Service),
		h.notifications.current(),
	)
	embedBackend := llamaserver.New(
		llmCfg.Local.EmbeddingService(searchCfg.Options.IdleTimeout),
		h.localExecutor,
		h.localServerLocator(llmCfg.Local.Service),
		h.notifications.current(),
	)
	searchSvc := llmsearch.New(searchCfg,
		llmsearch.NewLlamaEmbedderFactory(embedBackend), registry, embedBackend)
	h.llmRouter = llmrouter.New(llmCfg, registry, h.storage, localBackend, searchSvc)
	// The router closes the directories with the search service.
	h.directories, err = searchSvc.OpenDirectories(llmsearch.DirectoriesConfig{
		Storage: h.ideStorage,
		FS:      openDirectoryFS,
		Formats: []llmsearch.Format{
			llmsearch.CodeFormat(searchCfg.Options), llmsearch.ConversationFormat(), llmsearch.MemoriesFormat(),
		},
		Notify:   h.notifications.current(),
		Schedule: h.scheduleNextTick,
		Rescan:   directoryRescan,
		Quiet:    directoryQuiet,
		Delay:    laterIndexDelay,
	})
	if err != nil {
		log.Errorf("open the search indexes of directories: %v", err)
	} else {
		h.dirGate = h.newDirectoryGate(llmCfg.Local.Service.ServerBinPath)
	}
	h.regexDirs = newRegexDirectories(h.codesearchDir(), h.scheduleNextTick, openDirectoryFS)
	h.events.setFocus(h.homeURI)

	// don't install a fs watcher for the home workspace,
	// to prevent unecessary resource consumption
	homeParser := treesitter.NewParser(h.homeWorkspace, h.pkgmanager.libDir, h.homeURI).
		WithCaptureNamesAttributes(cfg.syntaxConfig().CaptureNamesAttributes)
	globalOpts := h.textOpts(cfg, homeParser, h.homeURI, h.homeWorkspace)
	tm := new(workspaceTabManager)
	tm.parent = h
	homeStatusBars := text.NewStatusBarStyles(cfg.statusBarStyle())
	h.empty, err = newEx(
		func(
			reloader exoeditor.Reloader, terminal schemeapi.Terminal,
		) (text.Editor, error) {
			return h.newEditor(reloader, homeDirUri, h.homeWorkspace,
				tm, terminal, cfg, vctrl.NopService(), homeStatusBars)
		},
		homeWorkspace, h.asyncStorage, h.notifications, h.homeURI,
		cfg.terminalConfig(), cfg.pluginBarConfig(),
		h.events.newPublisher(h.homeURI), 0 /* vte capacity */, h.clip, h.macro,
		h.dispatchOnPreview, tm, homeParser,
		vctrl.NopService(),
		h.newPromptEditor(cfg), petnameGenerator{}, h.commandObserver, h.debugCommands,
		cfg.commandPromptCfg(),
		cfg.notificationsStyle(),
		modalEditorMode(cfg.pkgEditorMode()),
		cfg.editorMode(),
		cfg.metaKey(),
		cfg.editorAutoSave(),
		cfg.consoleCfg(),
		cfg.metaOpenURL(),
		globalOpts...)
	if err != nil {
		return fmt.Errorf("new ex: %w", err)
	}
	h.empty.sponsorsURL = h.sponsorsURL
	h.empty.loading.cfg = cfg.loadingDiffview()
	h.empty.setPendingTabEffect(cfg.pendingTab(), cfg.pendingTabReveal())
	h.empty.statusBars = homeStatusBars
	tm.tm = h.empty.Browser()
	if err = h.subscribeAllCommands(h.empty); err != nil {
		return err
	}
	if err = h.subscribeAllEvents(cfg, h.empty); err != nil {
		return err
	}
	if err = h.reviews.subscribeEmpty(h.empty, cfg.diffview()); err != nil {
		return fmt.Errorf("install diffview: %w", err)
	}
	h.empty.markHome()

	wsExec := workspaceshell.NewExecutor(h.homeWorkspace)
	trackedCwd := &trackedWorkspace{Workspace: h.homeWorkspace, exec: wsExec}
	extExec, err := newExtensionsExecutor()
	if err != nil {
		_, _ = h.notifications.current().Notify(browserapi.LevelError,
			"Error building extensions executor: %v", err)
		log.Errorf("build home workspace extensions executor: %v", err)
		return nil
	}
	h.homeInstallDir = installDataDir(trackedCwd, homeDirUri, h.sixDir)
	runner, lspManager, dapManager, acpManager, _, _, err := h.buildExtensions(
		cfg, homeDirUri, trackedCwd, h.empty, extExec, homeParser, false,
		h.homeInstallDir, noRegexpSearch{}, searchconsole.Config{}, extension.NewLiveConfig(cfg.cfg))
	if err != nil {
		_, _ = h.notifications.current().Notify(browserapi.LevelError,
			"Error building channel for extensions and plugins: %v", err)
		log.Errorf("build home workspace extensions: %v", err)
	} else {
		exec, isExecutor := runner.(schemeapi.Executor)
		if isExecutor {
			h.empty.setExecutor(exec, wsExec, extExec.shell)
		}
		h.homeRunner = runner
		h.homeLSPManager = lspManager
		h.homeDAPManager = dapManager
		h.homeACPManager = acpManager
		// Deliberately do not start extensions on the home/empty workspace:
		// rune-agent (and other user extensions) recursively walk the entire
		// workspace root for .gitignore files at startup, which is ruinously
		// expensive when the root is the user's home directory. Extensions
		// start when a real workspace is opened instead.
	}

	h.bar.Init()
	h.bar.OnClick = h.onBarTabClick
	h.bar.Player = cfg.sounds
	h.bar.SetBorder(cfg.frame())
	h.bar.SetBottomHighlight(true)
	h.styleWorkspaceBar(cfg.workspaceBarStyle(), cfg.windowFrameAttr(), cfg.windowFrameCharset())

	h.union.Init(&h.focusProxy)
	h.union.Frame = cfg.frame()
	h.styleWorkspaceUnion(cfg.windowFrameAttr(), cfg.frameUnionCharset())
	h.workspaceBarKind = cfg.workspaceBarKind()
	h.state = idehistory.New(h.asyncStorage)
	h.initScavenger(ctx)

	// Read the previous session before any workspace install can
	// overwrite the document with the current one.
	if !h.sessionReopenDisabled {
		lastSession, loadErr := h.state.LoadLastSession(ctx)
		if loadErr != nil {
			log.Warnf("load last session: %v", loadErr)
		}
		h.lastSession = lastSession
		h.reopenPending = len(h.lastSession.Workspaces) > 0
	}

	// best effort
	user, err := user.Current()
	if err == nil {
		h.userHome = user.HomeDir
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if cwd == nil {
		h.focusProxy.Target = h.focusHandler()
		h.initTabs(cfg, workspacesBarHeight,
			workspacesBarOffset, workspacesBarFrame)
		return nil
	}

	h.startupWorkspace = true
	err = h.addWorkspace(*cwd, true, !cfg.autoRestore(), -1)
	if err != nil {
		return fmt.Errorf("add default workspace: %w", err)
	}

	h.focusProxy.Target = h.focusHandler()
	h.initTabs(cfg, workspacesBarHeight,
		workspacesBarOffset, workspacesBarFrame)
	return nil
}

// runningDetachedTerminals tells then, on the event loop, how many
// terminals of every workspace no tab shows and run a program, which
// exiting ends.
func (h *workspaceManagerHandler) runningDetachedTerminals(then func(int)) {
	exes := []*ex{h.empty}
	for _, hm := range h.workspaces {
		if hm != nil {
			exes = append(exes, hm.ex)
		}
	}
	left, n := len(exes), 0
	for _, e := range exes {
		e.terminals.runningDetached(func(running int) {
			n += running
			if left--; left == 0 {
				then(n)
			}
		})
	}
}

func (h *workspaceManagerHandler) focusHandler() tui.Handler {
	if handler := h.workspaces[h.focus]; handler != nil {
		return handler
	}

	return h.empty
}

// localServerLocator finds llama-server at models.local.server_bin_path
// when it is set, and through the package manager otherwise.
func (h *workspaceManagerHandler) localServerLocator(cfg llamaserver.Config) llamaserver.BinaryLocator {
	if cfg.ServerBinPath != "" {
		return llamaserver.NewFixedLocator(cfg.ServerBinPath)
	}
	return llamaserver.NewPkgLocator(h.pkgmanager)
}

// initScavenger sets up the reclamation of storage left behind by
// workspaces that have since been removed from disk, and kicks off one
// pass. Failures are not fatal: they only leave storage unreclaimed.
func (h *workspaceManagerHandler) initScavenger(ctx context.Context) {
	cleaner, err := idescavenger.New(idescavenger.Config{
		Storage:        h.ideStorage,
		OpenWorkspaces: h.openWorkspaceURIs,
		// workspaces opened before the scavenger existed are only known
		// to the session history
		Seed: h.state.ListWorkspaceURIs,
	})
	if err != nil {
		log.Errorf("new workspace scavenger: %v", err)
		return
	}
	cleaner.AddWorkspaceHook(symboldb.CleanupWorkspaceHook(h.ideStorage))
	cleaner.AddWorkspaceHook(llmsearch.CleanupWorkspaceHook(h.ideStorage))
	cleaner.AddWorkspaceHook(codesearch.CleanupWorkspaceHook(h.codesearchDir()))
	// A cleanup that fails is tried again, so it must not write behind.
	cleaner.AddWorkspaceHook(idehistory.New(h.ideStorage).ClearWorkspaceState)
	h.scavenger = cleaner
	cleaner.Start(ctx)
}

// openWorkspaceURIs answers from the event loop, which owns the
// installed and in-flight workspace tables.
func (h *workspaceManagerHandler) openWorkspaceURIs(
	ctx context.Context,
) ([]workspaceapi.URI, error) {
	result := make(chan []workspaceapi.URI, 1)
	if !h.scheduleNextTick(func() {
		uris := make([]workspaceapi.URI, 0,
			h.workspaceCount+len(h.pending)+1)
		for _, w := range h.workspaces {
			if w == nil {
				continue
			}
			uris = append(uris, w.uri)
		}
		for _, p := range h.pending {
			uris = append(uris, p.uri)
		}
		result <- append(uris, h.homeURI)
	}) {
		return nil, errors.New("event loop is not accepting work")
	}
	select {
	case uris := <-result:
		return uris, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (h *workspaceManagerHandler) focusURI() workspaceapi.URI {
	if handler := h.workspaces[h.focus]; handler != nil {
		return handler.uri
	}
	return h.homeURI
}

// notificationsForURIHash returns the pinned notifications of the
// installed workspace whose URI hashes to hash, or nil when none match.
// Callers run on the event loop (which already holds the host lock), so
// this reads h.workspaces/h.empty without re-acquiring h.mu, mirroring
// focusHandler/focusURI.
func (h *workspaceManagerHandler) notificationsForURIHash(
	hash string,
) browserapi.Notifications {
	for _, wh := range h.workspaces {
		if wh == nil || wh.ex == nil || wh.ex.notifications == nil {
			continue
		}
		if uriHash(wh.uri) == hash {
			return wh.ex.notifications
		}
	}
	if h.empty != nil && h.empty.notifications != nil &&
		uriHash(h.homeURI) == hash {
		return h.empty.notifications
	}
	return nil
}

func (h *workspaceManagerHandler) focusRunner() extension.Runner {
	if handler := h.workspaces[h.focus]; handler != nil {
		runner, _ := handler.Extensions.Load().(extension.Runner)
		return runner
	}
	return h.homeRunner
}

func (h *workspaceManagerHandler) envSource(name string) (string, bool) {
	uri := h.focusURI()
	if uri == (workspaceapi.URI{}) {
		return "", false
	}
	switch name {
	case "WORKSPACE":
		return workspaceBasename(uri), true
	case "WORKSPACE_URI":
		return uri.String(), true
	case "WORKSPACE_PATH":
		return uri.Path(), true
	case hostenv.DataDirVar:
		dir := h.homeInstallDir
		if handler := h.workspaces[h.focus]; handler != nil {
			dir = handler.installDir
		}
		return dir, dir != ""
	}
	return "", false
}

func (h *workspaceManagerHandler) addWorkspaceNotification(
	uri workspaceapi.URI, level browserapi.NotificationLevel, attr term.Attributes,
) {
	// Notifications arrive on background goroutines (e.g. VTE run
	// workers), so the bar update must be marshaled onto the event
	// loop to avoid racing Draw/Resize.
	h.scheduleNextTick(func() {
		for _, w := range h.workspaces {
			if w == nil || w.uri.String() != uri.String() {
				continue
			}
			w.notifs.add(level, attr)
			h.decorateWorkspaceBar()
			break
		}
	})
}

func (h *workspaceManagerHandler) focusBrowser() browser.Browser {
	if handler := h.workspaces[h.focus]; handler != nil {
		return handler.Browser()
	}
	return h.empty.Browser()
}

func (h *workspaceManagerHandler) setThemeColors(c ThemeColors) {
	h.theme = c
	h.status.SetDefaultAttributes(c.Default)
	for _, w := range h.workspaces {
		if w == nil || w.ex == nil {
			continue
		}
		w.ex.setThemeColors(c)
	}
	if h.empty != nil {
		h.empty.setThemeColors(c)
	}
}

func (h *workspaceManagerHandler) workspaceForFile(file workspaceapi.URI) (*openFileTarget, bool) {
	for i, wh := range h.workspaces {
		if wh == nil {
			continue
		}
		is, err := workspace.IsWorkspaceURI(wh.workspace, file)
		if err != nil || !is {
			continue
		}
		return &openFileTarget{workspaceIdx: i, workspace: wh}, true
	}
	return nil, false
}

func (h *workspaceManagerHandler) openFileTarget(file workspaceapi.URI) (*openFileTarget, bool) {
	for i, wh := range h.workspaces {
		if wh == nil {
			continue
		}
		caseSensitive := wh.workspace.PathCaseSensitive()
		for _, tab := range wh.ex.comp.Tabs() {
			if tab.URI().Equal(file) || workspace.SameDocument(tab.URI(), file, caseSensitive) {
				return &openFileTarget{workspaceIdx: i, workspace: wh, tab: tab}, true
			}
		}
	}
	return h.workspaceForFile(file)
}

func (h *workspaceManagerHandler) focusOpenFileTarget(
	target *openFileTarget, file workspaceapi.URI, readOnly bool,
) (*browser.Tab, error) {
	if target == nil || target.workspace == nil {
		return nil, errors.New("workspace target not found")
	}
	h.switchToWorkspace(target.workspaceIdx)
	if target.tab != nil {
		if win, ok := target.tab.Window(); ok {
			_, err := target.workspace.ex.comp.SetFocus(win)
			return target.tab, err
		}
		win := target.workspace.ex.invokeWindow()
		if win.Closed() {
			win, _ = target.workspace.ex.comp.Focus()
		}
		if err := win.SetContent(target.tab); err != nil && err != browserapi.ErrTabNotFree {
			return nil, err
		}
		return target.tab, nil
	}
	return target.workspace.ex.editFileURI(file, target.workspace.ex.invokeWindow(), readOnly)
}

func (h *workspaceManagerHandler) RouteOpen(
	file workspaceapi.URI, readOnly bool,
) (browserapi.Handler, bool, error) {
	target, ok := h.openFileTarget(file)
	if !ok || target == nil || target.workspace == nil {
		return nil, false, nil
	}
	if target.tab == nil {
		focus := h.focusHandler()
		if focus == target.workspace {
			return nil, false, nil
		}
	}
	tab, err := h.focusOpenFileTarget(target, file, readOnly)
	return tab, true, err
}

func (h *workspaceManagerHandler) focusEx() *ex {
	if handler := h.workspaces[h.focus]; handler != nil {
		return handler.ex
	}
	return h.empty
}

// loading reports whether a workspace, focused or not, is still loading a
// file it opened.
func (h *workspaceManagerHandler) loading() bool {
	if h.empty.comp.Loading() {
		return true
	}
	for _, w := range h.workspaces {
		if w != nil && w.ex.comp.Loading() {
			return true
		}
	}
	return false
}

// prompting reports whether a workspace, focused or not, shows a prompt
// that waits for an answer.
func (h *workspaceManagerHandler) prompting() bool {
	if h.empty.comp.Prompting() {
		return true
	}
	for _, w := range h.workspaces {
		if w != nil && w.ex.comp.Prompting() {
			return true
		}
	}
	return false
}

// focusLSPManager returns the LSP manager of the focused workspace, or
// the home slot's manager when no workspace is focused. It may return
// nil (e.g. the empty slot); callers must nil-check.
func (h *workspaceManagerHandler) focusLSPManager() *idelsp.Manager {
	if handler := h.workspaces[h.focus]; handler != nil {
		return handler.lspManager
	}
	return h.homeLSPManager
}

func (h *workspaceManagerHandler) drawBar() bool {
	return (h.workspaceCount > 1 || h.focusHandler() == h.empty) &&
		h.workspaceBarKind != workspaceBarKindDisabled
}

func (h *workspaceManagerHandler) barSize() int {
	if h.workspacesBarHeight != 0 {
		return h.workspacesBarHeight
	}
	ret := 1
	if h.frame {
		ret += 2
	}
	return ret
}

func (h *workspaceManagerHandler) makeWorkspaceTabName(
	i int, w *workspaceHandler,
) string {
	if w != nil && w.tabname != "" {
		return w.tabname
	}
	switch h.workspaceBarKind {
	case workspaceBarKindDisabled:
		return ""
	case workspaceBarKindNumbers:
		return strconv.Itoa(i + 1)
	case workspaceBarKindPaths:
	}
	if w == nil {
		return strconv.Itoa(i + 1)
	}
	return h.workspaceTabPath(w.uri)
}

// windowTitle names the focused workspace for the OS window that shows it:
// the name workspacerename gave it, or else the last element of its path,
// as the taskbars and window switchers that show the title cut it short.
// A root has no last element and is named in full. The title is empty
// while no workspace is focused.
func (h *workspaceManagerHandler) windowTitle() string {
	w := h.workspaces[h.focus]
	if w == nil {
		return ""
	}
	return h.workspaceTitle(w)
}

// workspaceTitle names w in a sentence or a title: the name
// workspacerename gave it, or else the last element of its path.
func (h *workspaceManagerHandler) workspaceTitle(w *workspaceHandler) string {
	if w.tabname != "" {
		return w.tabname
	}
	if name := path.Base(w.uri.Path()); name != "/" && name != "." {
		return name
	}
	return h.workspaceDisplayPath(w.uri)
}

// workspaceTabPath renders uri for the workspace bar. A remote workspace
// keeps its scheme, host and folder, but drops the user and elides the
// directories above the folder when there are two or more, as remote paths
// seldom fit the bar: ssh://me@box/home/me/src/api reads ssh://box/.../api.
func (h *workspaceManagerHandler) workspaceTabPath(
	uri workspaceapi.URI,
) string {
	switch uri.Scheme() {
	case workspace.SSHScheme, workspace.RuneScheme, workspace.TailscaleScheme:
	default:
		return h.workspaceDisplayPath(uri)
	}
	dir, folder := path.Split(path.Clean("/" + uri.Path()))
	if strings.Count(dir, "/") > 2 {
		dir = "/.../"
	}
	return uri.Scheme() + "://" + uri.Host() + dir + folder
}

// workspaceDisplayPath renders uri for humans, shortening the user's
// home directory to ~.
func (h *workspaceManagerHandler) workspaceDisplayPath(
	uri workspaceapi.URI,
) string {
	if uri.Scheme() == workspace.FileScheme && h.userHome != "" {
		return strings.ReplaceAll(uri.Path(), h.userHome, "~")
	}
	return uri.String()
}

func (h *workspaceManagerHandler) Resize(width, height int) {
	h.width, h.height = width, height
	h.bar.RemoveAll()
	h.barIdxToSlot = h.barIdxToSlot[:0]

	drawBar := h.drawBar()
	if drawBar {
		height = max(0, height-h.barSize())
	}
	var barFocusIdx int
	for i, w := range h.workspaces {
		if w != nil {
			name := h.makeWorkspaceTabName(i, w)
			idx := h.bar.Add(rune(int(h.workspacesIcon)+i), name)
			h.barIdxToSlot = append(h.barIdxToSlot, i)
			if i == h.focus {
				barFocusIdx = idx
				if !drawBar {
					w.Resize(width, height)
				}
			}
		} else if i == h.focus {
			idx := h.bar.Add(0, h.makeWorkspaceTabName(i, w))
			h.barIdxToSlot = append(h.barIdxToSlot, i)
			barFocusIdx = idx
		}
	}
	h.bar.SetFocus(barFocusIdx)
	h.bar.SetHighlight(barFocusIdx)
	h.decorateWorkspaceBar()
	// Every change of the focused workspace or of its name lays the bar
	// out again, so the title is reported here rather than at each of them.
	if h.windowTitleHook != nil {
		h.windowTitleHook(h.windowTitle())
	}
	h.empty.Resize(width, height)
	// bar needs to be drawn last so frame union characters
	// are drawn last
	if drawBar {
		h.union.Resize(h.width, h.height)
	}
	h.refreshWorkspaceActivity()
	if h.openPrevFiles != nil && h.width != 0 && h.height != 0 {
		err := h.openPrevSessionFiles(h.openPrevFilesEx, h.openPrevFiles, h.openPrevWindows)
		if err != nil {
			// do not notify during a call to Resize
			log.Errorf("restore prev session: %v", err)
		}
		h.openPrevFiles = nil
		h.openPrevFilesEx = nil
		h.openPrevWindows = nil
	}

}

// setRightInset resizes the column reserved along the right edge across
// every live workspace, and keeps it as the default for workspaces
// opened later.
func (h *workspaceManagerHandler) setRightInset(cells int) {
	if cells < 0 {
		cells = 0
	}
	if cells == h.rightInset {
		return
	}
	h.rightInset = cells
	if h.empty != nil {
		h.empty.setRightInset(cells)
	}
	for _, w := range h.workspaces {
		if w == nil || w.ex == nil {
			continue
		}
		w.setRightInset(cells)
	}
	h.Resize(h.width, h.height)
}

// windowRows satisfies windowRows: the rows the focused workspace's
// windows occupy, which exclude both the bar this handler lays out
// around them and the bars the workspace lays out around its own.
func (h *workspaceManagerHandler) windowRows() (top, rows int) {
	if h.drawBar() {
		top = h.union.MainPosition().Y
	}
	exTop, exRows := h.focusEx().windowRows()
	return top + exTop, exRows
}

func (h *workspaceManagerHandler) Draw(w term.Writer) {
	target := h.focusHandler()
	h.focusProxy.Target = target
	if h.drawBar() {
		h.union.Draw(w)
	} else {
		target.Draw(w)
	}
}

func (h *workspaceManagerHandler) switchToWorkspace(i int) bool {
	if i < 0 || i >= workspaceSlots {
		return false
	}
	// clear attention attributes and propagate focus status
	if i != h.focus {
		if w := h.workspaces[h.focus]; w != nil {
			w.ex.container.PauseAll()
			w.ex.onFocusChange(false)
		} else {
			h.empty.container.PauseAll()
			h.empty.onFocusChange(false)
		}
		if w := h.workspaces[i]; w != nil {
			w.bellAttr = term.Attributes{}
			w.notifs = pendingNotifications{}
			w.ex.onFocusChange(true)
			w.ex.container.ResumeAll()
		} else {
			h.empty.onFocusChange(true)
			h.empty.container.ResumeAll()
		}
	}
	h.focus = i
	h.events.setFocus(h.focusURI())
	h.focusProxy.Target = h.focusHandler()
	// resize for bottom workspace bar to disappear
	h.Resize(h.width, h.height)
	return true
}

func (h *workspaceManagerHandler) onBarTabClick(barIdx int) bool {
	if barIdx < 0 || barIdx >= len(h.barIdxToSlot) {
		return false
	}
	return h.switchToWorkspace(h.barIdxToSlot[barIdx])
}

func (h *workspaceManagerHandler) Handle(ev term.Event) (exit, handled bool) {
	h.macro.BeginEvent(ev)
	defer h.macro.EndEvent()
	if ev.Type == term.EventFocus || ev.Type == term.EventUnfocus {
		h.unfocused = ev.Type == term.EventUnfocus
	}
	focus := h.focusHandler()
	if ev.Type == term.EventMouse && h.drawBar() {
		// The union must see every motion, not only the bar's, to tell
		// the workspace or the bar that the pointer left it for the other.
		h.focusProxy.Target = focus
		exit, handled = h.union.Handle(ev)
		if ev.MouseY >= h.height-h.barSize() {
			return false, handled
		}
	} else {
		exit, handled = focus.Handle(ev)
	}
	if !exit {
		return h.confirmedForceExit, handled || h.confirmedForceExit
	}

	exHandler := h.exHandler(focus)
	if exHandler.forceExit || h.confirmedForceExit || (exHandler.exit && h.exitPromptOpen) {
		return true, true
	}

	if !h.exitPromptOpen {
		hasDirtyFilesOpen := h.state.DirtyFilesOpen()
		h.exitPromptOpen = true
		h.runningDetachedTerminals(func(n int) {
			h.openConfirmExitPrompt(exHandler, hasDirtyFilesOpen, n)
		})
		h.shaderRunner.runShutdownShader()
	}

	exHandler.forceExit = false
	exHandler.exit = false

	return false, true

}

func (h *workspaceManagerHandler) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	return h.focusHandler().Cursor()
}

func (h *workspaceManagerHandler) Selection() (string, bool) {
	return h.focusHandler().Selection()
}

// initExtensions starts the extensions of cfg on manager and waits for
// their handshakes, each for extReadyWait at most. It reports whether
// any of them completed its handshake.
func (h *workspaceManagerHandler) initExtensions(
	ctx context.Context, manager extension.Runner, cfg ideConfig,
) bool {
	var (
		wg    sync.WaitGroup
		ready atomic.Bool
	)
	userExtensions := cfg.extensions()

	wg.Add(len(h.builtinExtensions))

	for id, p := range h.builtinExtensions {
		pconfig := p.Config
		if pconfig == nil {
			pconfig = config.MapConfig(make(map[string]any))
		}
		cmdAndArgs := p.CmdAndArgs
		id := id
		go debug.CapturePanicReport(func() {
			defer wg.Done()
			err := manager.Run(id, cmdAndArgs, pconfig)
			if err != nil {
				log.Errorf("failed to run built-in extension with id %q: %v", id, err)
				return
			}
			if h.extensionReady(ctx, manager, id) {
				ready.Store(true)
			}
		})
	}

	for id, p := range userExtensions {
		path, pconfig := extensionRunArgs(p)
		if path == "" {
			continue
		}
		wg.Add(1)
		go debug.CapturePanicReport(func() {
			defer wg.Done()
			if err := startUserExtension(manager, id, path, pconfig); err != nil {
				log.Errorf("failed to run extension with id %q: %v", id, err)
				return
			}
			if h.extensionReady(ctx, manager, id) {
				ready.Store(true)
			}
		})
	}

	wg.Wait()
	return ready.Load()
}

// startWorkspaceExtensions starts the extensions of cfg on the runner of
// the workspace of ex after extensionStartDelay, unless ctx ends first,
// and ends the startup of ex once they started. A workspace that has
// none to start ends it at once, so its commands never wait.
func (h *workspaceManagerHandler) startWorkspaceExtensions(
	ctx context.Context, ex *ex, runner extension.Runner, cfg ideConfig,
) {
	if !h.runsExtensions(cfg) {
		ex.extensions.end(false)
		return
	}
	var delay time.Duration
	if h.extensionStartDelay != nil {
		delay = h.extensionStartDelay()
	}
	go debug.CapturePanicReport(func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			ex.extensions.end(false)
			return
		}
		ex.extensions.end(h.initExtensions(ctx, runner, cfg))
	})
}

// runsExtensions reports whether a workspace whose config is cfg starts
// any extension.
func (h *workspaceManagerHandler) runsExtensions(cfg ideConfig) bool {
	if len(h.builtinExtensions) > 0 {
		return true
	}
	for _, p := range cfg.extensions() {
		if path, _ := extensionRunArgs(p); path != "" {
			return true
		}
	}
	return false
}

// extensionReady waits for the extension id on runner to complete its
// handshake, for extReadyWait at most, and reports whether it did.
func (h *workspaceManagerHandler) extensionReady(
	ctx context.Context, runner extension.Runner, id string,
) bool {
	ctx, cancel := context.WithTimeout(ctx, h.extReadyWait)
	defer cancel()
	return runner.WaitReady(ctx, id) == nil
}

// retiredExtensions are the extensions whose commands Rune now provides
// itself. A user may still have their packages installed, so their
// entries keep a path; started, they would fail to register commands
// that are already registered.
var retiredExtensions = map[string]bool{"fuzzy_search": true}

// extensionRunArgs returns an empty path for an entry that only configures
// an extension, which the package that installs it gives a path, and for
// a retired extension.
func extensionRunArgs(p extensionConfig) (string, config.Config) {
	if retiredExtensions[p.id] {
		return "", config.MapConfig(make(map[string]any))
	}
	path, _ := p.path()
	pconfig, ok := p.config()
	if !ok {
		pconfig = config.MapConfig(make(map[string]any))
	}
	return path, pconfig
}

func startUserExtension(
	manager extension.Runner, id, path string, pconfig config.Config,
) error {
	if err := manager.Run(id, path, pconfig); err != nil &&
		!errors.Is(err, extensionv2.ErrExtensionAlreadyRunning) {
		return err
	}
	return nil
}

// startInstalledExtensions starts, on every open workspace, the
// extensions of ids that cfg gives a path, and returns the ids it did.
// The commands of a workspace wait for them until they complete their
// handshake, which it does not wait for.
func (h *workspaceManagerHandler) startInstalledExtensions(cfg ideConfig, ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	userExtensions := cfg.extensions()

	type startArgs struct {
		id      string
		path    string
		pconfig config.Config
	}
	var toStart []startArgs
	for _, id := range ids {
		if p, ok := userExtensions[id]; ok {
			path, pconfig := extensionRunArgs(p)
			if path == "" {
				continue
			}
			toStart = append(toStart, startArgs{id: id, path: path, pconfig: pconfig})
		}
	}
	if len(toStart) == 0 {
		return nil
	}

	type workspaceRun struct {
		runner  extension.Runner
		startup *extensionStartup
	}
	h.mu.Lock()
	// The home/empty workspace intentionally runs no extensions (see the
	// home-runner setup in init), so a package install must not start them
	// there either.
	runs := make([]workspaceRun, 0, h.workspaceCount)
	for _, hm := range h.workspaces {
		if hm == nil {
			continue
		}
		if runner, ok := hm.Extensions.Load().(extension.Runner); ok && runner != nil {
			run := workspaceRun{runner: runner}
			if hm.ex != nil {
				run.startup = hm.ex.extensions
			}
			run.startup.begin()
			runs = append(runs, run)
		}
	}
	h.mu.Unlock()

	var wg sync.WaitGroup
	for _, run := range runs {
		var (
			readyWG sync.WaitGroup
			ready   atomic.Bool
		)
		for _, a := range toStart {
			wg.Add(1)
			readyWG.Add(1)
			go debug.CapturePanicReport(func() {
				defer wg.Done()
				if err := startUserExtension(run.runner, a.id, a.path, a.pconfig); err != nil {
					log.Errorf("failed to start installed extension with id %q: %v",
						a.id, err)
					readyWG.Done()
					return
				}
				go debug.CapturePanicReport(func() {
					defer readyWG.Done()
					if h.extensionReady(context.Background(), run.runner, a.id) {
						ready.Store(true)
					}
				})
			})
		}
		go debug.CapturePanicReport(func() {
			readyWG.Wait()
			run.startup.end(ready.Load())
		})
	}
	wg.Wait()
	started := make([]string, 0, len(toStart))
	for _, a := range toStart {
		started = append(started, a.id)
	}
	return started
}

// configChangeState serialises configChanged: one run at a time, and a
// call made during a run makes it run once more when it is done.
type configChangeState struct {
	mu      sync.Mutex
	running bool
	// rerun is what the calls that arrived during a run ask for, zero for
	// none.
	rerun configChangeRequest
	// lastApplied is the config tree the process runs with.
	lastApplied map[string]any
	// lastShaders is the source of each shader file lastApplied names, by
	// path, as readShaderSources reads them.
	lastShaders map[string][]byte
}

// configChangeRequest asks configChanged to apply the user config.
type configChangeRequest struct {
	// source says what changed the config, for the notice. It is never
	// empty.
	source string
	// force applies the config even when it did not change, which reads
	// the images it names again, and notifies what that did either way.
	force bool
	// pkgs are the packages whose install or removal wrote the config,
	// sorted.
	pkgs []string
}

// merge returns the request that asks for what r and then next do: the
// source of next, forced when either is, for the packages of both.
func (r configChangeRequest) merge(next configChangeRequest) configChangeRequest {
	next.force = next.force || r.force
	next.pkgs = slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(r.pkgs), next.pkgs...))))
	return next
}

// packageInstalled has the symbol index of every open workspace scan
// again, so the files of a language whose grammar the package installed
// or changed are parsed with it. It may run on any goroutine.
func (h *workspaceManagerHandler) packageInstalled() {
	h.scheduleNextTick(func() {
		for _, wh := range h.workspaces {
			if wh != nil && wh.symbolIndex != nil {
				wh.symbolIndex.Rescan()
			}
		}
	})
}

// configChanged reads the user config again and puts what differs from
// the one in effect into effect, as far as the running process can,
// then tells the user what did and did not take, as req asks. It must
// not run on the event loop; it may run on any goroutine, and concurrent
// calls coalesce into one run that asks for what they all do.
func (h *workspaceManagerHandler) configChanged(req configChangeRequest) {
	s := &h.configChange
	s.mu.Lock()
	if s.running {
		s.rerun = s.rerun.merge(req)
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	for {
		h.runConfigChange(req)
		s.mu.Lock()
		req, s.rerun = s.rerun, configChangeRequest{}
		if req.source == "" {
			s.running = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
	}
}

func (h *workspaceManagerHandler) runConfigChange(req configChangeRequest) {
	change, result, err := h.applyConfigChange(req)
	notifyConfigChange(h.notifications.current(), req, change, result, err)
	if err == nil {
		// Scheduled after the change hook scheduled installing the HUD,
		// which gives the GUI the added color themes to preview.
		offerColorThemes(h, req.pkgs, change)
	}
}

// applyConfigChange reads the config again and applies what differs from
// the one in effect, or all it applies of a change when req is forced.
// It returns the change it applied, zero when the config did not load or
// did not change and req is not forced, and what it made live. While it
// applies a change, a notification shows how far it got.
func (h *workspaceManagerHandler) applyConfigChange(req configChangeRequest) (
	ConfigChange, ConfigChangeResult, error,
) {
	cfg, err := h.reloadConfig()
	if err != nil {
		// The previous set of files stays watched, so the fix is seen.
		return ConfigChange{}, ConfigChangeResult{}, err
	}
	if h.configWatcher != nil {
		h.configWatcher.set(cfg.watchedFiles())
	}
	shaderFiles := cfg.shaderFiles()
	shaders := readShaderSources(shaderFiles)
	s := &h.configChange
	s.mu.Lock()
	change := ConfigChange{Old: s.lastApplied, New: cfg.cfg, Source: req.source,
		Files: changedShaderKeys(shaderFiles, s.lastShaders, shaders)}
	s.mu.Unlock()
	if !req.force && len(change.Files) == 0 && reflect.DeepEqual(change.Old, change.New) {
		return ConfigChange{}, ConfigChangeResult{}, nil
	}
	// Reading the images the config names again takes a while, with
	// nothing to show for it until the change is applied. It is closed
	// after what the hook scheduled, which installs the HUD.
	progress := newConfigProgress(h.notifications.current(), h.scheduleNextTick)
	defer progress.done()
	change.Progress = progress

	var result ConfigChangeResult
	var errs error
	// The host applies gui.env first so the extensions started below
	// inherit the environment the change gave them.
	if h.configChangeHook != nil {
		result, err = h.configChangeHook(change)
		errs = errors.Join(errs, err)
	}
	for _, id := range h.startInstalledExtensions(cfg, change.AddedExtensionIDs()) {
		result.LivePaths = append(result.LivePaths, []string{"extensions", id})
	}
	// Running extensions fetch their config again when the HUD is
	// reloaded, and the others read it when they start.
	for _, id := range change.UnchangedExtensionPaths() {
		result.LivePaths = append(result.LivePaths, []string{"extensions", id})
	}
	if names := change.AddedTutorialNames(); len(names) > 0 {
		registered, err := h.tutorialsInstalled(names)
		for _, name := range registered {
			result.LivePaths = append(result.LivePaths, []string{"tutorials", name})
		}
		errs = errors.Join(errs, err)
	}
	if change.TouchesPath(keySounds) {
		// The reload applied them to the shared registry.
		result.LivePaths = append(result.LivePaths, []string{keySounds})
	}
	if change.TouchesPath(keyACP) {
		h.reloadACPConfigs(cfg)
		result.LivePaths = append(result.LivePaths, []string{keyACP})
	}

	s.mu.Lock()
	s.lastApplied = cfg.cfg
	s.lastShaders = shaders
	s.mu.Unlock()
	return change, result, errs
}

// notifyConfigChange tells the user what applying the config as req
// asks did, as applyConfigChange returned it: err, and which of the paths
// change touched are in effect and which take workspacereload or a
// restart. A forced req is notified even when nothing changed.
func notifyConfigChange(
	notifications browserapi.Notifications, req configChangeRequest,
	change ConfigChange, result ConfigChangeResult, err error,
) {
	prefix := fmt.Sprintf("Config changed (%s)", req.source)
	if req.force {
		prefix = "Config reloaded"
	}
	loaded := change.New != nil
	switch {
	case err == nil:
	case loaded:
		_, _ = notifications.Notify(browserapi.LevelError, "%s: %v", prefix, err)
	case req.force:
		_, _ = notifications.Notify(browserapi.LevelError, "Could not reload the config: %v", err)
	default:
		_, _ = notifications.Notify(browserapi.LevelError, "%s: load config: %v", prefix, err)
	}
	if !loaded {
		return
	}
	level, msg, ok := change.summarize(result.LivePaths).notice(prefix)
	if !ok && req.force {
		level, msg, ok = browserapi.LevelSuccess, prefix+". No changes since it was last "+
			"applied; the images it names were read again.", true
	}
	if ok {
		_, _ = notifications.Notify(level, "%s", msg)
	}
}

// reloadACPConfigs applies the agents of cfg, with each workspace's own
// config overlaid, to the next agent starts of every workspace.
func (h *workspaceManagerHandler) reloadACPConfigs(cfg ideConfig) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.homeACPManager != nil {
		h.homeACPManager.SetConfig(expandACPDataDir(cfg.acpConfigs(), h.homeInstallDir))
	}
	for _, w := range h.workspaces {
		if w == nil {
			continue
		}
		wcfg := cfg
		if w.configOverlay != nil {
			wcfg.errors = make(map[string]error)
			if _, err := overlayWorkspaceConfig(w.configOverlay, h.workspaceConfigFilename, &wcfg); err != nil {
				log.Warnf("reload the agents of workspace %s: %v", w.uri.String(), err)
				continue
			}
		}
		w.reloadACPConfig(wcfg.cfg)
	}
}

func (h *workspaceManagerHandler) textOpts(
	cfg ideConfig, parser syntaxapi.Parser, uri workspaceapi.URI,
	ws workspace.Workspace,
) []text.Option {
	markdownConfig := markdown.DefaultConfig()
	markdownConfig.Parser = parser
	markdownConfig.ScheduleNextTick = cfg.scheduleNextTick
	promptConfig := cfg.promptConfig()
	promptConfig.Parser = parser
	promptConfig.ScheduleNextTick = cfg.scheduleNextTick
	tabs := cfg.browserTabStyle()
	ret := []text.Option{
		text.WithTabspaces(cfg.editorTabspaces()),
		text.WithComments(cfg.editorComments()),
		text.WithWindowManagerConfig(cfg.windowManagerConfig()),
		text.WithFrameUnionCharSet(cfg.frameUnionCharset()),
		text.WithFrameUnion(cfg.frameUnion()),
		text.WithTabsClickCallback(h.tabsClickCallback),
		text.WithCommandKey(cfg.commandKey()),
		text.WithCommandMaxHistory(cfg.commandMaxHistory()),
		text.WithShellMaxHistory(cfg.consoleMaxHistory()),
		text.WithCommandHistoryKey(cfg.commandHistoryKey()),
		text.WithFocusTabAttr(tabs.FocusTabAttr, tabs.FocusTabIconAttr),
		text.WithNonFocusTabAttr(tabs.NonFocusTabAttr, tabs.NonFocusTabIconAttr),
		text.WithFocusTabHighlightAttr(tabs.FocusTabHighlightAttr),
		text.WithFocusTabHighlightChar(tabs.FocusTabHighlightChar),
		text.WithTabImages(tabs.Images),
		text.WithFocusTabHighlightGraphics(tabs.HighlightGraphics),
		text.WithHoverTabAttr(tabs.HoverTabAttr),
		text.WithTabSounds(tabs.Sounds, cfg.sounds),
		text.WithWallpaper(cfg.wallpaper()),
		text.WithDropTarget(
			term.Attributes{Bg: term.ColorGray, Fg: term.ColorBlack},
			term.Attributes{Fg: term.ColorBlue},
			map[string]string{
				"":           "Drop files here",
				"rune-agent": "Drop files here to add to chat",
			}),
		text.WithDirtyTabAttr(cfg.dirtyTabAttr()),
		text.WithActiveTab(tabs.ActiveTab),
		text.WithOnTabStatus(func(
			tab workspaceapi.URI, _, status programstatus.Summary,
		) {
			h.status.TabStatusChanged(uri, tab, status)
		}),
		text.WithOnTabRemoved(func(tab workspaceapi.URI) {
			h.status.TabRemoved(uri, tab)
		}),
		text.WithOnContentSeen(func(content browserapi.Handler) {
			if seen, ok := statusURIOf(content); ok && !h.unfocused {
				h.status.Ack(uri, seen)
			}
		}),
		text.WithTabStatusConfig(tabStatusConfigFor(cfg)),
		text.WithIconSet(cfg.icons()),
		text.WithTabOverrideIcon(cfg.tabOverrideIcon()),
		text.WithCommandOverlayConfig(cfg.commandOverlayConfig()),
		text.WithCommandAliases(cfg.commandAliases(h.commandHistory)),
		text.WithPromptConfig(promptConfig),
		text.WithEventPublisher(h.events.newPublisher(uri)),
		text.WithTabBarOffset(h.tabBarOffset),
		text.WithRightInset(h.rightInset),
		text.WithTabBarHeight(h.tabBarHeight),
		text.WithTabNameSeparator(cfg.tabNameSeparator()),
		text.WithPackageManager(h.pkgmanager.libDir),
		text.WithSyntaxConfig(cfg.syntaxConfig()),
		text.WithMaxSyntaxParseSize(cfg.editorMaxSizeForSyntax()),
		text.WithSyntaxTree(multitree.New),
		text.WithSyntaxParse(multitree.Parse),
		text.WithSwapDirectory(h.swapDirectory(cfg, ws, uri)),
		text.WithMarkdownConfig(markdownConfig),
		text.WithMarkdownImageStorage(
			storageapi.WithPartition(cfg.storage, markdownImagesPartition)),
		text.WithClipboard(h.clip),
		text.WithOpenRouter(h),
		text.WithFileExplorer(text.FileExplorerConfig{
			IndentAttr: cfg.fileExplorerIndentAttr(),
			IconAttr:   cfg.fileExplorerIconAttr(),
			ReadOnly:   cfg.fileExplorerReadOnly(),
			EditKey:    cfg.fileExplorerEditKey(),
			MinWidth:   cfg.fileExplorerMinWidth(),
			Hint:       cfg.fileExplorerHint(),
			HintAttr:   cfg.fileExplorerHintAttr(),
		}),
		text.WithEnvSource(h.envSource),
		text.WithStreamingOpen(h.streamingOpen),
	}
	return append(ret, commandBindingOpts(cfg)...)
}

// commandBindingOpts binds cfg's command key bindings, then the bindings
// the configured editor brings with its own grammar, which win on the
// same keys.
func commandBindingOpts(cfg ideConfig) []text.Option {
	var ret []text.Option
	add := func(bindings map[handler.Sequence][][]string) {
		for seq, cmd := range bindings {
			if seq.Last != (term.KeyComb{}) {
				ret = append(ret, text.WithCommandSequenceBinding(seq, cmd))
			} else {
				ret = append(ret, text.WithCommandKeyBinding(seq.First, cmd))
			}
		}
	}
	add(cfg.commandKeyMappings())
	switch cfg.editorMode() {
	case editorModeVim:
		add(vi.KeyBindings())
	case editorModeHelix:
		add(helix.KeyBindings())
	}
	return ret
}

func (h *workspaceManagerHandler) addWorkspace(
	uri workspaceapi.URI, shouldRestore, promptRecommended bool, slot int,
) error {
	if i, ok := h.findInstalledSlot(uri); ok {
		h.backgroundPending()
		h.switchToWorkspace(i)
		return nil
	}
	if h.isPending(uri) {
		_, _ = h.notifications.current().Notify(browserapi.LevelWarn,
			"workspace %q is already loading", uri.String())
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ok := h.closing[uri.String()]
	if !ok {
		pending, err := h.reservePendingSlot(uri, slot, cancel)
		if err != nil {
			cancel()
			return err
		}
		cwd, err := h.createWorkspaceScheme(uri)
		if err != nil {
			delete(h.pending, uri.String())
			if h.lastReservedPending == pending {
				h.lastReservedPending = nil
			}
			cancel()
			return err
		}
		pending.cwd = cwd
		h.shaderRunner.startLoading()
		h.pendingWG.Add(1)
		h.launchBuild(pending, uri, cwd, ctx, cancel, shouldRestore, promptRecommended)
		return nil
	}
	pending, err := h.reservePendingSlot(uri, slot, cancel)
	if err != nil {
		cancel()
		return err
	}
	h.shaderRunner.startLoading()
	h.pendingWG.Add(1)
	go debug.CapturePanicReport(func() {
		<-done
		if pending.canceled.Load() {
			h.abortPendingBuild(pending, nil, cancel)
			return
		}
		scheduled := h.scheduleNextTick(func() {
			if pending.canceled.Load() || h.pending[uri.String()] != pending {
				h.settleLoading()
				cancel()
				h.pendingWG.Done()
				return
			}
			cwd, err := h.createWorkspaceScheme(uri)
			if err != nil {
				delete(h.pending, uri.String())
				if h.lastReservedPending == pending {
					h.lastReservedPending = nil
				}
				pending.failReady(fmt.Errorf("load workspace %s: %w", uri.String(), err))
				h.settleLoading()
				cancel()
				log.Errorf("load workspace %s: %v", uri.String(), err)
				_, _ = h.notifications.current().Notify(browserapi.LevelError,
					"Failed to load workspace %s: %v", uri.String(), err)
				h.pendingWG.Done()
				return
			}
			pending.cwd = cwd
			h.launchBuild(pending, uri, cwd, ctx, cancel,
				shouldRestore, promptRecommended)
		})
		if !scheduled {
			h.abortPendingBuild(pending, nil, cancel)
		}
	})
	return nil
}

// backgroundPending keeps the workspaces still loading from taking focus
// when they open, for the workspace asked for last to have it.
func (h *workspaceManagerHandler) backgroundPending() {
	for _, p := range h.pending {
		p.background = true
	}
}

// settleLoading ends the loading transition once no workspace is left
// loading.
func (h *workspaceManagerHandler) settleLoading() {
	if len(h.pending) == 0 {
		h.shaderRunner.stopLoading()
	}
}

// launchBuild runs the async workspace build for an already-reserved
// pending slot. Callers must have incremented pendingWG; every exit
// path below (install, abort) decrements it.
func (h *workspaceManagerHandler) launchBuild(
	pending *pendingWorkspace, uri workspaceapi.URI,
	cwd workspace.Workspace, ctx context.Context, cancel context.CancelFunc,
	shouldRestore, promptRecommended bool,
) {
	go debug.CapturePanicReport(func() {
		built, buildErr := h.buildWorkspaceAsync(ctx, uri, cwd, pending)
		pending.buildPhase.CompareAndSwap(pendingBuildActive, pendingBuildReturned)
		if pending.canceled.Load() {
			h.abortPendingBuild(pending, built, cancel)
			return
		}
		if buildErr == nil {
			// Terminal snapshots run to megabytes: decoding them on the
			// event loop stalls the frame that installs the workspace.
			built.state, built.stateErr = h.state.LoadWorkspaceState(ctx, uri)
			if built.notice != nil {
				// Showing the notice reads the workspace and the storage,
				// either of which may be a network away.
				built.notice.Preload(ctx)
			}
			// The loading animation plays until the workspace can draw
			// its HUD complete.
			<-built.imagesLoaded
		}
		scheduled := h.scheduleNextTick(func() {
			defer h.pendingWG.Done()
			h.installPendingWorkspace(pending, uri, ctx, cancel,
				cwd, built, buildErr, shouldRestore, promptRecommended)
		})
		if !scheduled {
			h.abortPendingBuild(pending, built, cancel)
		}
	})
}

func (h *workspaceManagerHandler) abortPendingBuild(
	pending *pendingWorkspace, built *builtWorkspace, cancel context.CancelFunc,
) {
	h.mu.Lock()
	h.beginPendingWorkspaceTeardown(pending)
	h.settleLoading()
	h.mu.Unlock()
	if built != nil {
		h.discardBuiltWorkspace(built)
	}
	h.finishPendingWorkspaceTeardown(pending)
	cancel()
	h.pendingWG.Done()
}

// beginPendingWorkspaceTeardown transfers manager and close-gate ownership
// while the event-loop lock prevents a same-URI successor from being created.
func (h *workspaceManagerHandler) beginPendingWorkspaceTeardown(pending *pendingWorkspace) {
	pending.teardownBegin.Do(func() {
		pending.failReady(fmt.Errorf("workspace %s did not open", pending.uri.String()))
		key := pending.uri.String()
		if h.pending[key] != pending {
			return
		}
		delete(h.pending, key)
		if h.lastReservedPending == pending {
			h.lastReservedPending = nil
		}
		if pending.cwd == nil {
			return
		}

		detached, ok := h.workspace.ReleaseWorkspace(pending.uri)
		if !ok {
			return
		}
		pending.detachedWorkspace = detached
		pending.closeGate = h.closing[key]
		if pending.closeGate == nil {
			pending.closeGate = make(chan struct{})
			pending.ownsCloseGate = true
			h.closing[key] = pending.closeGate
		}
		pending.buildReleased = make(chan struct{})
		h.closeWG.Add(1)
	})
}

func (h *workspaceManagerHandler) abortPendingWorkspaceBuild(pending *pendingWorkspace) {
	// Only an active Phase B needs Close as an interrupt. Once Phase B
	// returns, normal cleanup keeps built-resource disposal ahead of Close.
	if pending.buildPhase.CompareAndSwap(
		pendingBuildActive, pendingBuildCancelClosing,
	) {
		h.startPendingWorkspaceTeardown(pending)
	}
}

func (h *workspaceManagerHandler) startPendingWorkspaceTeardown(pending *pendingWorkspace) {
	if pending.detachedWorkspace == nil {
		return
	}
	pending.teardownStart.Do(func() {
		go debug.CapturePanicReport(func() {
			defer h.closeWG.Done()
			if err := pending.detachedWorkspace.Close(); err != nil {
				log.Errorf("close failed pending workspace %s: %v", pending.uri.String(), err)
			}
			// Same-URI recreation must wait for both the aborting close and
			// Phase B cleanup, regardless of which side finishes first.
			<-pending.buildReleased
			if !pending.ownsCloseGate {
				return
			}
			h.mu.Lock()
			if h.closing[pending.uri.String()] == pending.closeGate {
				delete(h.closing, pending.uri.String())
			}
			h.mu.Unlock()
			close(pending.closeGate)
		})
	})
}

func (h *workspaceManagerHandler) finishPendingWorkspaceTeardown(pending *pendingWorkspace) {
	pending.teardownFinish.Do(func() {
		if pending.detachedWorkspace == nil {
			return
		}
		h.startPendingWorkspaceTeardown(pending)
		close(pending.buildReleased)
	})
}

func (h *workspaceManagerHandler) findInstalledSlot(uri workspaceapi.URI) (int, bool) {
	for i, w := range h.workspaces {
		if w == nil {
			continue
		}
		if w.uri.Equal(uri) {
			return i, true
		}
	}
	return -1, false
}

func (h *workspaceManagerHandler) isPending(uri workspaceapi.URI) bool {
	_, ok := h.pending[uri.String()]
	return ok
}

func (h *workspaceManagerHandler) createWorkspaceScheme(uri workspaceapi.URI) (
	workspace.Workspace, error,
) {
	cwd, err := h.workspace.AcquireWorkspace(context.Background(), uri)
	if err != nil {
		return nil, fmt.Errorf("create new workspace for %q: %w", uri, err)
	}
	return cwd, nil
}

func (h *workspaceManagerHandler) reservePendingSlot(
	uri workspaceapi.URI, slot int, cancel context.CancelFunc,
) (*pendingWorkspace, error) {
	if slot == -1 {
		var ok bool
		slot, ok = h.nextAvailableWorkspace()
		if !ok {
			return nil, fmt.Errorf("no available workspaces")
		}
	}
	if slot < 0 || slot >= len(h.workspaces) {
		return nil, fmt.Errorf("invalid workspace slot %d", slot)
	}
	if h.workspaces[slot] != nil {
		return nil, fmt.Errorf("workspace slot %d is occupied", slot)
	}
	h.backgroundPending()
	pending := &pendingWorkspace{
		uri:       uri,
		slot:      slot,
		cancelCtx: cancel,
	}
	h.pending[uri.String()] = pending
	h.lastReservedPending = pending
	return pending, nil
}

type builtWorkspace struct {
	cfg       ideConfig
	configErr error
	// state is the session persisted for the workspace, as read once
	// the build returned.
	state    idehistory.State
	stateErr error
	// hudLoads is the count of HUD loads started when the build read
	// its config.
	hudLoads uint64
	// imagesLoaded is closed once the HUD images of cfg have settled, or
	// workspaceImagesTimeout passed since the build started.
	imagesLoaded        <-chan struct{}
	wh                  *workspaceHandler
	ex                  *ex
	runner              extension.Runner
	cursorHistoryCloser io.Closer
	symbolDBCloser      io.Closer
	searchIndexCloser   io.Closer
	regexIndex          *codesearch.Index
	notice              *idenotice.Crier
	lspManager          *idelsp.Manager
	dapManager          *idedebug.Manager
	acpManager          *ideacp.Manager
	hostPackages        *pkgManager
	promptStorage       storageapi.Service
}

// buildWorkspaceAsync builds the workspace uri off the event loop. ctx ends
// when the pending workspace is closed, which abandons a workspace config
// trust prompt that is still waiting on the user.
func (h *workspaceManagerHandler) buildWorkspaceAsync(
	ctx context.Context, uri workspaceapi.URI, cwd workspace.Workspace,
	pending *pendingWorkspace,
) (*builtWorkspace, error) {
	hudLoads := h.hudLoads.Load()
	cfg, configErr := h.reloadConfig()
	cfg.storage = h.ideStorage
	cfg.images = h.images
	cfg.scheduleNextTick = h.scheduleNextTick
	isUserConfig := h.isUserConfig(uri, h.workspaceConfigFilename)
	configOverlay, _, wConfigErr := loadWorkspaceConfig(
		h.workspaceConfigFilename, cwd, &cfg,
		func(contents []byte) (bool, error) {
			if isUserConfig {
				return true, nil
			}
			return h.workspaceTrust.trusted(ctx, uri, h.workspaceConfigFilename, contents)
		},
	)
	if wConfigErr != nil {
		configErr = multierror.Append(configErr,
			fmt.Errorf("workspace config: %w", wConfigErr))
	}
	if isUserConfig {
		// A HUD reload reads it as the user config already; overlaying
		// what it held here would undo the edits made to it since.
		configOverlay = nil
	}
	// Loaded alongside the rest of the build, which then waits for them.
	imagesLoaded := prefetchImages(ctx, h.images, cfg.hudImages(cfg.hudStyle()),
		h.workspaceImagesTimeout)

	// tracked from the build phase rather than the event loop: this is
	// storage I/O, and the workspace owns storage from here on
	if h.scavenger != nil {
		if err := h.scavenger.RegisterNewWorkspace(
			context.Background(), uri,
		); err != nil {
			log.Errorf("track workspace %q for scavenging: %v",
				uri.String(), err)
		}
	}

	parser := treesitter.NewParser(cwd, h.pkgmanager.libDir, uri).
		WithCaptureNamesAttributes(cfg.syntaxConfig().CaptureNamesAttributes)
	indexDelay := h.indexDelays()
	symbolIndex, indexedSymbols := h.openSymbolIndex(cfg, uri, cwd, parser, indexDelay())
	symbolDBCloser := io.Closer(symbolIndex)
	var wsParser syntaxapi.Parser = parser
	if indexedSymbols {
		wsParser = symbolIndex
	}
	textOpts := h.textOpts(cfg, wsParser, uri, cwd)
	vctrlService, err := gogit.NewService(uri, cwd)
	if err != nil {
		h.empty.log(log.ErrorLevel, "new git service for workspace %q: %v",
			uri.Path(), err)
		vctrlService = vctrl.NopService()
	} else {
		vctrlService = vctrl.SyncService(vctrlService, new(sync.Mutex))
	}

	visibleManager := visibleWorkspaceManager{parent: h, manager: h.workspace}
	multicwd := workspace.Multi(context.Background(), visibleManager, cwd, uri)
	tm := new(workspaceTabManager)
	tm.parent = h
	statusBars := text.NewStatusBarStyles(cfg.statusBarStyle())
	ex, err := newEx(
		func(
			reloader exoeditor.Reloader, terminal schemeapi.Terminal,
		) (text.Editor, error) {
			return h.newEditor(reloader, uri, multicwd, tm, terminal,
				cfg, vctrlService, statusBars)
		},
		multicwd, h.asyncStorage, h.notifications, uri,
		cfg.terminalConfig(), cfg.pluginBarConfig(), h.events.newPublisher(uri),
		h.initialVTECapacity, h.clip, h.macro, h.dispatchOnPreview,
		tm, wsParser,
		vctrlService,
		h.newPromptEditor(cfg), petnameGenerator{}, h.commandObserver, h.debugCommands,
		cfg.commandPromptCfg(),
		cfg.notificationsStyle(),
		modalEditorMode(cfg.pkgEditorMode()),
		cfg.editorMode(),
		cfg.metaKey(),
		cfg.editorAutoSave(),
		cfg.consoleCfg(),
		cfg.metaOpenURL(),
		textOpts...)
	if err != nil {
		_ = symbolDBCloser.Close()
		return nil, fmt.Errorf("new ex: %w", err)
	}
	ex.sponsorsURL = h.sponsorsURL
	ex.loading.cfg = cfg.loadingDiffview()
	ex.setPendingTabEffect(cfg.pendingTab(), cfg.pendingTabReveal())
	ex.statusBars = statusBars
	if indexedSymbols {
		if serr := ex.comp.SubscribeEvents(
			symboldb.EditorEvents(), symbolIndex,
		); serr != nil {
			log.Errorf("subscribe symbol index events for %s: %v",
				uri.String(), serr)
		}
	}
	apibrowser := newBrowserAdapter(ex.Browser())
	fexURI, _ := workspaceapi.ParseURI(fileExplorerURI)
	diffviewCfg := cfg.diffview()
	diffviewExec := workspaceExecutorAdapter{e: ex.executor}
	// The editors of reviews are their own, so that the workspace sees
	// the panes as the files they show rather than as buffers.
	reviewEditor := h.newReviewEditor(uri, cfg, vctrlService, statusBars)
	revs := h.git.Revisions(uri, diffviewExec, ex.workspace)
	ex.diffview, err = idediff.WithDiffview(
		ex.Editor(), newDiffviewHost(ex, reviewEditor, diffviewCfg), uri, revs,
	)
	if err != nil {
		_ = symbolDBCloser.Close()
		return nil, fmt.Errorf("install diffview: %w", err)
	}
	hostRun := h.reviews.lazyRunner(diffviewExec, uri.Path())
	reviews := ex.diffview
	providers := pullProviders(hostRun)
	reviews.SetSinks(reviewSinks(providers, diffviewCfg.Remote,
		func() { h.scheduleNextTick(reviews.RefreshCopy) }))
	targets := idediff.MultiSource{
		Providers: providers, RemoteName: diffviewCfg.Remote,
		RemoteURL: func(ctx context.Context, name string) (string, error) {
			return revs.RemoteURL(ctx, uri, name)
		},
	}
	reviews.SetCheckouts(targets,
		h.reviews.forWorkspace(ex, reviews, uri, diffviewExec, ex.workspace, revs, targets, diffviewCfg))
	cursorHistoryCloser, err := idecursor.WithHistory(
		ex.Editor(), h.asyncStorage, apibrowser,
		apibrowser, ex.comp.TabLocation, ex.workspace,
		wsParser, visibleManager, uri,
		h.scheduleNextTick, fexURI, gitshowBaseURI(),
	)
	if err != nil {
		_ = symbolDBCloser.Close()
		return nil, fmt.Errorf("install cursor history: %w", err)
	}
	ex.cursorHistory = cursorHistoryCloser
	tm.tm = ex.Browser()
	searchIndexCloser := h.openSearchIndex(cfg, ex, uri, cwd, indexDelay())
	regexIndex := h.openRegexIndex(cfg, ex, uri, cwd, indexDelay())
	h.subscribeSearchRegex(ex, uri, regexIndex, wsParser, apibrowser)
	h.subscribeSearchDefs(ex, uri, symbolIndex, wsParser, apibrowser)

	wh := &workspaceHandler{
		vctrlService:        vctrlService,
		cursorHistoryCloser: cursorHistoryCloser,
		symbolDBCloser:      symbolDBCloser,
		symbolIndex:         symbolIndex,
		searchIndexCloser:   searchIndexCloser,
		regexIndex:          regexIndex,
		cancelCtx:           pending.cancelCtx,
		uri:                 uri,
		ex:                  ex,
		cwd:                 cwd,
		installDir:          installDataDir(cwd, uri, h.sixDir),
		configOverlay:       configOverlay,
		extensionConfig:     extension.NewLiveConfig(cfg.cfg),
	}
	tm.workspace = wh

	wsExec := workspaceshell.NewExecutor(cwd)
	trackedCwd := &trackedWorkspace{Workspace: cwd, exec: wsExec}
	extExec, err := newExtensionsExecutor()
	if err != nil {
		_ = cursorHistoryCloser.Close()
		_ = symbolDBCloser.Close()
		if searchIndexCloser != nil {
			_ = searchIndexCloser.Close()
		}
		_ = regexIndex.Close()
		_, _ = h.notifications.current().Notify(browserapi.LevelError,
			"Error building extensions executor: %v", err)
		log.Errorf("build extensions executor for workspace %s: %v",
			uri.String(), err)
		return nil, fmt.Errorf("new extensions executor: %w", err)
	}
	runner, lspManager, dapManager, acpManager, hostPkgs, promptStorage, err := h.buildExtensions(
		cfg, uri, trackedCwd, ex, extExec, wsParser, indexedSymbols, wh.installDir, regexIndex,
		consoleIndexes(cfg, regexIndex, symbolIndex, indexedSymbols), wh.extensionConfig)
	if err != nil {
		_, _ = h.notifications.current().Notify(browserapi.LevelError,
			"Error building channel for extensions and plugins: %v", err)
		log.Errorf("build extensions for workspace %s: %v",
			uri.String(), err)
	} else {
		exec, isExecutor := runner.(schemeapi.Executor)
		if isExecutor {
			ex.setExecutor(exec, wsExec, extExec.shell)
		}
		ex.extensions = newExtensionStartup(h.builtinExtensions, wh.extensionConfig, h.extCommandWait)
		wh.Extensions.Store(runner)
		wh.lspManager = lspManager
		wh.dapManager = dapManager
		wh.acpManager = acpManager
		wh.hostPackages = hostPkgs
		wh.promptStorage = promptStorage
	}

	built := &builtWorkspace{
		cfg:                 cfg,
		configErr:           configErr,
		hudLoads:            hudLoads,
		imagesLoaded:        imagesLoaded,
		wh:                  wh,
		ex:                  ex,
		runner:              runner,
		cursorHistoryCloser: cursorHistoryCloser,
		symbolDBCloser:      symbolDBCloser,
		searchIndexCloser:   searchIndexCloser,
		regexIndex:          regexIndex,
		lspManager:          lspManager,
		dapManager:          dapManager,
		acpManager:          acpManager,
		hostPackages:        hostPkgs,
		promptStorage:       promptStorage,
	}
	if noticeCfg, ok := newNoticeConfig(cfg, h.asyncStorage, uri); ok {
		built.notice = idenotice.New(
			cwd, apibrowser, wsParser, h.scheduleNextTick,
			ex.onLinkClick, noticeCfg)
	}
	return built, nil
}

// openSearchIndex opens the code search index of the workspace uri and
// feeds it the workspace's editor events; it reads its storage after
// delay. It returns nil when search is disabled or the index cannot
// open: the workspace then works without search.
func (h *workspaceManagerHandler) openSearchIndex(
	cfg ideConfig, ex *ex, uri workspaceapi.URI, cwd workspace.Workspace, delay time.Duration,
) io.Closer {
	if !cfg.workspaceSearch() {
		return nil
	}
	idx, err := h.llmRouter.SearchService().OpenIndex(llmsearch.IndexConfig{
		Root: uri,
		FS:   cwd,
		DB: storageapi.WithPartition(
			storageapi.WithPartition(h.ideStorage, llmsearch.PartitionName), uri.String()),
		Notify:   h.notifications.current(),
		Schedule: h.scheduleNextTick,
		Options:  cfg.searchConfig().Options,
		Delay:    delay,
	})
	if err != nil {
		h.empty.log(log.ErrorLevel, "search index for workspace %q: %v", uri.Path(), err)
		return nil
	}
	if err := ex.comp.SubscribeEvents(llmsearch.EditorEvents(), idx); err != nil {
		log.Errorf("subscribe search index events for %s: %v", uri.String(), err)
	}
	return idx
}

// codesearchDir is where the trigram indexes of the workspaces persist.
func (h *workspaceManagerHandler) codesearchDir() string {
	return filepath.Join(h.sixDir, "codesearch")
}

const (
	// directoryRescan is how often directory indexes look for changes no
	// editor event reports, such as conversations the agent writes.
	directoryRescan = 5 * time.Minute
	// directoryQuiet is how long a directory document is left as indexed
	// after a change, so that a conversation in progress is read once it
	// settles.
	directoryQuiet = 5 * time.Minute
)

// newDirectoryGate returns the gate of h.directories, setting meaning
// search up with the llama-server at serverBinPath when it is set.
func (h *workspaceManagerHandler) newDirectoryGate(serverBinPath string) *directoryGate {
	return &directoryGate{
		dirs:     h.directories,
		setup:    func() semanticsetup.Setup { return h.semanticSetup(serverBinPath) },
		resolve:  h.llmRouter.ResolveSearchModel,
		schedule: h.scheduleNextTick,
		prompt: func(msg string, opts []string, keys []term.KeyComb, ph handlerapi.PromptHandler) {
			h.focusEx().comp.Prompt(msg, opts, keys, ph)
		},
		console: func(line string) error { return h.focusEx().consolenewtab(context.Background(), line) },
		notify:  h.notifications.current(),
	}
}

// openDirectoryFS opens a local filesystem rooted at dir, for a directory
// index.
func openDirectoryFS(dir string) (workspaceapi.FileSystem, error) {
	uri, err := workspaceapi.CurrentUserHostURI(dir)
	if err != nil {
		return nil, err
	}
	return workspace.NewFileScheme(context.Background(), config.NopConfig(), uri)
}

// semanticSetup sets up meaning search, with the llama-server at
// serverBinPath when it is set. llama-server runs locally whatever the
// workspace host: see the locator the router was built with.
func (h *workspaceManagerHandler) semanticSetup(serverBinPath string) semanticsetup.Setup {
	return semanticsetup.Setup{
		Server: llamaServerPackage{
			pkgs: h.pkgmanager.pkgManager,
			path: serverBinPath,
		},
		Models: h.llmRouter.LocalRegistry(),
		Search: h.llmRouter.SearchService(),
	}
}

// openRegexIndex opens the trigram index searchregex searches the
// workspace uri with, and feeds it the workspace's editor events; it
// reads or builds the index after delay. With search.regex_enabled off
// it keeps no index: every search reads every file.
func (h *workspaceManagerHandler) openRegexIndex(
	cfg ideConfig, ex *ex, uri workspaceapi.URI, cwd workspace.Workspace, delay time.Duration,
) *codesearch.Index {
	searchCfg := cfg.searchConfig()
	icfg := codesearch.Config{
		Root: uri, FS: cwd, ExcludedFolders: searchCfg.Options.ExcludedFolders,
		Notify: h.notifications.current(), Schedule: h.scheduleNextTick,
		Delay: delay,
	}
	if !cfg.workspaceRegexSearch() {
		return codesearch.Open(icfg)
	}
	icfg.File = codesearch.IndexFile(h.codesearchDir(), uri)
	idx := codesearch.Open(icfg)
	if err := ex.comp.SubscribeEvents(codesearch.EditorEvents(), idx); err != nil {
		log.Errorf("subscribe regex index events for %s: %v", uri.String(), err)
	}
	return idx
}

// subscribeSearchRegex registers the searchregex command of the workspace
// uri, which searches idx.
func (h *workspaceManagerHandler) subscribeSearchRegex(
	ex *ex, uri workspaceapi.URI, idx *codesearch.Index, parser syntaxapi.Parser,
	apibrowser browserapi.Browser,
) {
	handler := regexsearch.New(regexsearch.Config{
		Root:     uri,
		Searcher: idx,
		Clients: finder.Clients{
			ResourceOpener: apibrowser,
			WindowManager:  apibrowser,
			Interrupter:    apibrowser,
			Notifications:  h.notifications.new(uri, ex.container),
			Editor:         newEditorAdapter(ex.Editor()),
			FileSystem:     ex.workspace,
		},
		Parser:           parser,
		ScheduleNextTick: h.scheduleNextTick,
	})
	if err := ex.editorObserver.SubscribeCommand(regexsearch.Manual(), handler); err != nil {
		log.Errorf("subscribe %s command: %v", regexsearch.Name, err)
	}
}

// openSymbolIndex opens the symbol index of the workspace uri over
// backing, which reads its database and scans after delay, and reports
// whether it keeps one: with search.symbols_enabled off, or when its
// database cannot open, it keeps none, lookups go to backing and
// searchfunc, searchvar and searchtype parse the files they cover.
func (h *workspaceManagerHandler) openSymbolIndex(
	cfg ideConfig, uri workspaceapi.URI, cwd workspace.Workspace, backing treesitter.Parser,
	delay time.Duration,
) (*symboldb.Parser, bool) {
	scfg := symboldb.Config{
		Root: uri, FS: cwd, Backing: backing,
		// A scan of the workspace must not offer to install the package
		// of every language it meets.
		Indexer:         treesitter.NewParser(cwd, installedPackages{h.pkgmanager.pkg}, uri),
		ExcludedFolders: cfg.searchConfig().Options.ExcludedFolders,
	}
	if cfg.workspaceSymbolsSearch() {
		scfg.DB = storageapi.WithPartition(
			storageapi.WithPartition(h.ideStorage, symboldb.PartitionName), uri.String())
		notify, schedule := h.notifications.current(), h.scheduleNextTick
		scfg.Progress = func() symboldb.Progress { return symboldb.NotifyProgress(notify, schedule) }
		scfg.Delay = delay
		idx, err := symboldb.New(scfg)
		if err == nil {
			return idx, true
		}
		h.empty.log(log.ErrorLevel, "symbol index for workspace %q: %v", uri.Path(), err)
		scfg.DB, scfg.Progress = nil, nil
	}
	// Without a database New does not fail.
	idx, _ := symboldb.New(scfg)
	return idx, false
}

const (
	firstIndexDelay = 5 * time.Second
	laterIndexDelay = 30 * time.Second
	indexJitter     = 30 * time.Second
)

// indexDelays returns how long each index of the workspace opened next
// waits before it reads what it persisted and scans the workspace. That
// competes with the opening of workspaces for the CPU: the indexes of
// the first workspace wait only for its opening, and those of the
// workspaces after it spread over half a minute so that opening many at
// once does not have as many indexes read at once.
func (h *workspaceManagerHandler) indexDelays() func() time.Duration {
	if h.indexesOpened.CompareAndSwap(false, true) {
		return func() time.Duration { return firstIndexDelay }
	}
	return func() time.Duration { return laterIndexDelay + rand.N(indexJitter) }
}

// randomExtensionStartDelay is how long a workspace waits once installed
// before it starts its extensions, language servers among them: starting
// them competes with the opening of workspaces for the CPU. Workspaces
// opened together start theirs at random over a second.
func randomExtensionStartDelay() time.Duration {
	return time.Second + rand.N(time.Second)
}

// subscribeSearchDefs registers the searchfunc, searchvar and searchtype
// commands of the workspace uri, which search idx.
func (h *workspaceManagerHandler) subscribeSearchDefs(
	ex *ex, uri workspaceapi.URI, idx *symboldb.Parser, parser syntaxapi.Parser,
	apibrowser browserapi.Browser,
) {
	cfg := defsearch.Config{
		Root:     uri,
		Searcher: idx,
		Clients: finder.Clients{
			ResourceOpener: apibrowser,
			WindowManager:  apibrowser,
			Interrupter:    apibrowser,
			Notifications:  h.notifications.new(uri, ex.container),
			Editor:         newEditorAdapter(ex.Editor()),
			FileSystem:     ex.workspace,
		},
		Parser:           parser,
		ScheduleNextTick: h.scheduleNextTick,
	}
	for _, man := range defsearch.Manuals() {
		if err := ex.editorObserver.SubscribeCommand(man, defsearch.New(man.Name, cfg)); err != nil {
			log.Errorf("subscribe %s command: %v", man.Name, err)
		}
	}
}

// subscribeFuzzySearch registers the searchfile, searchtext and searchast
// commands of ex. Their finders read their options from cfg as they open,
// so a config reload applies to the next one.
func (h *workspaceManagerHandler) subscribeFuzzySearch(
	ex *ex, apibrowser browserapi.Browser, apieditor textapi.Editor,
	notifications browserapi.Notifications, pkgs pkgapi.Manager,
	parser syntaxapi.Parser, cfg *extension.LiveConfig,
) {
	ignore, err := vctrl.LoadGitignore(ex.workspace)
	if err != nil {
		ex.log(log.WarnLevel, "fuzzy search: load gitignore: %v", err)
		ignore = vctrl.NopMatcher(false)
	}
	live := func() ideConfig { return ideConfig{cfg: cfg.Config(), errors: map[string]error{}} }
	fcfg := fuzzysearch.Config{
		Clients: finder.Clients{
			Storage:        storageapi.WithPartition(h.extensionsStorage, fuzzysearch.PartitionName),
			ResourceOpener: apibrowser,
			WindowManager:  apibrowser,
			Interrupter:    apibrowser,
			Notifications:  notifications,
			Editor:         apieditor,
			FileSystem:     ex.workspace,
			Executor:       workspaceExecutorAdapter{e: ex.executor},
			IgnoreMatcher:  ignore,
		},
		Packages: pkgs,
		Parser:   parser,
		Options:  func(key string) config.Config { return live().fuzzySearchOptions(key) },
		Meta:     func() keymeta.Meta { return live().metaKey() },
	}
	for _, man := range fuzzysearch.Manuals() {
		if err := ex.editorObserver.SubscribeCommand(man, fuzzysearch.New(man.Name, fcfg)); err != nil {
			log.Errorf("subscribe %s command: %v", man.Name, err)
		}
	}
}

// isUserConfig reports whether filename in the workspace uri is the user's
// own config file, as when the workspace is the home directory: it already
// applied as the user config, so it needs no trust.
func (h *workspaceManagerHandler) isUserConfig(uri workspaceapi.URI, filename string) bool {
	if h.configPath == "" || uri.Scheme() != workspace.FileScheme {
		return false
	}
	configPath, err := workspaceapi.ExpandPath(h.configPath, user.Current, os.Getwd)
	if err != nil {
		return false
	}
	return filepath.Clean(configPath) == filepath.Join(uri.Path(), filename)
}

// promptWorkspaceTrust is the workspaceTrustPrompt of workspace builds. It
// asks in the workspace in focus and, when ctx ends first, takes the prompt
// down so that reopening the workspace can ask again.
func (h *workspaceManagerHandler) promptWorkspaceTrust(
	ctx context.Context, message string, options []string,
) (int, error) {
	completion := newPromptChoiceCompletion()
	// win is only touched on the event loop.
	var win browser.Window
	scheduled := h.scheduleNextTick(func() {
		win = h.focusEx().comp.Prompt(message, options, nil, handlerapi.FuncPromptHandler(
			func(i int, _ string) {
				completion.selectIndex(i)
			},
			func() error {
				completion.dismiss()
				return nil
			},
		))
	})
	if !scheduled {
		return -1, errors.New("show workspace config trust prompt: event loop is not running")
	}
	answer, err := completion.wait(ctx)
	if ctx.Err() != nil {
		h.scheduleNextTick(func() {
			if win != nil {
				_ = win.Close()
			}
		})
	}
	return answer, err
}

func (h *workspaceManagerHandler) installPendingWorkspace(
	pending *pendingWorkspace,
	uri workspaceapi.URI,
	ctx context.Context,
	cancel context.CancelFunc,
	cwd workspace.Workspace,
	built *builtWorkspace,
	buildErr error,
	shouldRestore, promptRecommended bool,
) {
	// Taking focus ends the loading transition whatever else loads. Short
	// of that, the last workspace to load ends it, revealing the screen
	// as it is.
	var focused bool
	defer func() {
		if !focused && len(h.pending) > 0 {
			return
		}
		if !focused {
			h.shaderRunner.captureOpenShaderCells()
		}
		h.shaderRunner.stopLoading()
	}()
	// One-shot: only the first install of the session consumes the
	// previous session's snapshot.
	defer h.maybeReopenLastSession()

	if pending.canceled.Load() {
		h.beginPendingWorkspaceTeardown(pending)
		h.discardBuiltWorkspace(built)
		h.finishPendingWorkspaceTeardown(pending)
		cancel()
		return
	}

	if buildErr != nil {
		h.beginPendingWorkspaceTeardown(pending)
		log.Errorf("load workspace %s: %v", uri.String(), buildErr)
		_, _ = h.notifications.current().Notify(browserapi.LevelError,
			"Failed to load workspace %s: %v", uri.String(), buildErr)
		h.discardBuiltWorkspace(built)
		h.finishPendingWorkspaceTeardown(pending)
		cancel()
		return
	}

	if err := h.subscribeAllCommands(built.ex); err != nil {
		h.beginPendingWorkspaceTeardown(pending)
		h.discardBuiltWorkspace(built)
		h.finishPendingWorkspaceTeardown(pending)
		cancel()
		_, _ = h.notifications.current().Notify(browserapi.LevelError,
			"subscribe workspace commands: %v", err)
		return
	}
	if err := h.subscribeAllEvents(built.cfg, built.ex); err != nil {
		h.beginPendingWorkspaceTeardown(pending)
		h.discardBuiltWorkspace(built)
		h.finishPendingWorkspaceTeardown(pending)
		cancel()
		_, _ = h.notifications.current().Notify(browserapi.LevelError,
			"subscribe workspace events: %v", err)
		return
	}
	if h.pending[uri.String()] == pending {
		delete(h.pending, uri.String())
	}
	if h.lastReservedPending == pending {
		h.lastReservedPending = nil
	}

	ex := built.ex
	wh := built.wh
	ex.setThemeColors(h.theme)
	if h.hud != nil && h.hud.load > built.hudLoads && wh.configOverlay == nil {
		// The build read the config before the installed HUD's load did.
		ex.restyle(h.hud.base)
		// Its extensions have not started yet, so they need not be told.
		wh.extensionConfig.Set(h.hud.cfg)
	}
	go debug.CapturePanicReport(func() {
		start := time.Now()
		// to preserve the order of events we don't want to spawn
		// multiple workers so make the buffer sufficiently large
		// so we don't block the fs subsystem, even in large
		// monorepos with large git operations
		ch := make(chan schemeapi.EventInfo, 8192)
		watchPath := filepath.Join(uri.Path(), "...")
		watchID, err := cwd.Watch(watchPath, ch,
			schemeapi.Create, schemeapi.Write,
			schemeapi.Remove, schemeapi.Rename)
		if err != nil {
			ex.log(log.WarnLevel, "oob file monitoring: create FS event watcher: %v", err)
			return
		}
		defer cwd.StopWatch(watchID) //nolint:errcheck

		ex.log(log.InfoLevel, "created FS event watcher in %s", time.Since(start))

		ignores, err := vctrl.LoadGitignore(cwd)
		if err != nil {
			ex.log(log.ErrorLevel, "load excludes for filesystem event matching: %v", err)
			ignores = vctrl.NopMatcher(false)
		}

		dispatchFilesystemEvents(ctx, ex, h.mu, ch, ignores)
	})

	if built.runner != nil {
		h.startWorkspaceExtensions(ctx, ex, built.runner, built.cfg)
	}

	focused = pending.takesFocus(h.focus)
	if focused {
		// Capture the current root before switching slots so the open
		// shader can burn away the previous screen. Capturing inside the
		// shader would be too late: by its first Draw, the newly opened
		// workspace is already focused.
		h.shaderRunner.captureOpenShaderCells()
	}
	h.workspaces[pending.slot] = wh
	h.workspaceCount++
	if focused {
		h.switchToWorkspace(pending.slot)
	} else {
		h.Resize(h.width, h.height)
		// At the size it shows at once in focus, for the session it
		// restores to lay out as it would in focus.
		fx := h.focusEx()
		wh.Resize(fx.width, fx.height)
	}
	h.persistLastSession()

	if built.notice != nil {
		notice := built.notice
		h.scheduleNextTick(func() {
			if err := notice.Show(ctx); err != nil {
				ex.log(log.WarnLevel, "show workspace notice: %v", err)
			}
		})
	}

	// Drain any commands enqueued via `workspaceready` while this
	// pending build was in flight. They run against the freshly
	// focused ex, in the same event-loop turn, so semantics match
	// "the new workspace just opened and then ran these commands".
	for _, job := range pending.onReady {
		h.runReadyJob(ex, job)
	}
	pending.onReady = nil
	if ex.diffview != nil && (uri.Scheme() == "file" || uri.Scheme() == "ssh") {
		h.reviews.checkLeftover(ex, uri)
	}

	h.logNonFatalErrs(wh.Browser(), built.configErr, built.cfg.errors)

	if built.stateErr != nil {
		_, _ = h.notifications.current().Notify(browserapi.LevelError,
			"load workspace state for %s: %v", uri.String(), built.stateErr)
		return
	}
	state := built.state
	fexplorerURI, _ := workspaceapi.ParseURI(fileExplorerURI)
	wh.historyCloser = h.state.SubscribeEvents(
		ctx, uri, &ex.comp, exSnapshotter{ex: ex, wh: wh, status: h.status},
		fexplorerURI, gitshowBaseURI())
	// The name identifies the workspace rather than its contents, so it
	// comes back whether or not the session itself is restored.
	if state.Name != "" {
		wh.tabname = state.Name
		h.Resize(h.width, h.height)
	}
	if !shouldRestore {
		if err := h.state.ClearWorkspaceState(ctx, uri); err != nil {
			_, _ = h.notifications.current().Notify(browserapi.LevelError,
				"clear workspace state for %s: %v", uri.String(), err)
		}
		return
	}
	if state.IsEmpty() {
		return
	}
	if promptRecommended && !built.cfg.autoRestore() {
		h.openRestorePrompt(ex, uri, state)
		return
	}
	if err := h.restorePreviousSession(ex, uri, state); err != nil {
		_, _ = h.notifications.current().Notify(browserapi.LevelError,
			"restore previous session: %v", err)
	}
}

// discardBuiltWorkspace tears down a Phase B build whose install was
// canceled (via closeWorkspace before Phase C ran).
func (h *workspaceManagerHandler) discardBuiltWorkspace(built *builtWorkspace) {
	if built == nil {
		return
	}
	if built.cursorHistoryCloser != nil {
		_ = built.cursorHistoryCloser.Close()
	}
	if built.symbolDBCloser != nil {
		_ = built.symbolDBCloser.Close()
	}
	if built.searchIndexCloser != nil {
		_ = built.searchIndexCloser.Close()
	}
	if built.regexIndex != nil {
		_ = built.regexIndex.Close()
	}
	if built.runner != nil {
		if c, ok := built.runner.(io.Closer); ok {
			_ = c.Close()
		}
	}
	if built.acpManager != nil {
		_ = built.acpManager.Close()
	}
	if built.lspManager != nil {
		_ = built.lspManager.Close()
	}
	if built.dapManager != nil {
		_ = built.dapManager.Close()
	}
	if built.hostPackages != nil {
		_ = built.hostPackages.Close()
	}
	if built.promptStorage != nil {
		_ = built.promptStorage.Close()
	}
	if built.ex != nil {
		_ = built.ex.Close()
	}
}

func lspConfig(cfg ideConfig) config.Config {
	ret := make(map[string]any)
	lspAny, ok := cfg.cfg["lsp"]
	if !ok {
		return config.MapConfig(ret)
	}
	lsp, ok := lspAny.(map[string]any)
	if !ok {
		return config.MapConfig(ret)
	}
	lspCfg := make(map[string]any)
	maps.Copy(lspCfg, lsp)
	ret["lsp"] = lspCfg
	return config.MapConfig(ret)
}

// buildExtensions wires the extensions, language servers and debuggers of
// the workspace at uri. installDir is the Rune data directory of the
// workspace's host, as resolved by installDataDir. regexp answers the
// regexp searches of the workspace's searcher.
func (h *workspaceManagerHandler) buildExtensions(
	cfg ideConfig, uri workspaceapi.URI,
	cwd workspace.Workspace, ex *ex, extExecutor *extensionsExecutor,
	parser syntaxapi.Parser, indexedSymbols bool, installDir string,
	regexp regexpSearcher, indexes searchconsole.Config, extensionConfig *extension.LiveConfig,
) (
	_ extension.Runner, _ *idelsp.Manager, _ *idedebug.Manager,
	_ *ideacp.Manager, _ *pkgManager, _ storageapi.Service, retErr error,
) {
	notifications := h.notifications.new(uri, ex.container)
	ed := ex.Editor()
	promptOpener := &ex.comp
	promptStorage := storageapi.WithPartition(h.storage, "extension-permissions")
	defer func() {
		if retErr != nil {
			_ = promptStorage.Close()
		}
	}()
	// Language servers and debuggers run on the workspace host, so the
	// packages they need are installed there.
	var pkgs idelsp.PkgManager = h.pkgmanager.libDir
	pkgshellCfg := pkgconsole.Config{Manager: h.pkgmanager.pkg}
	hostPkgs := h.hostPackageManager(cfg, uri, cwd, notifications)
	if hostPkgs != nil {
		pkgs = newSharedLibDir(installedPackages{hostPkgs.pm}, hostPkgs, false)
		pkgshellCfg = pkgconsole.Config{Manager: hostPkgs.pm, Host: hostPkgs.host}
		defer func() {
			if retErr != nil {
				_ = hostPkgs.Close()
			}
		}()
	}
	authorizerMode := cfg.authorizerMode()
	cmdAuthorizer, err := ideauthorizer.NewAuthorizer(
		ed, promptOpener, promptStorage, cfg.scheduleNextTick, ex.tm,
		h.trust, cwd, uri, ideauthorizer.Config{
			AutoAuthorizeExtensions:        cfg.authorizerAutoAuthorizeExtensions(),
			AutoAuthorizeCommands:          authorizerMode == authorizerModeOff,
			AutoAuthorizeVerifiedPublisher: cfg.authorizerAutoAuthorizeVerified(),
			OnPromptWindow:                 ex.setStatusWindow,
			WorkspaceConfigs:               h.workspaceTrust,
			Notifications:                  notifications,
			DataDir:                        installDir,
			CommandLog:                     h.commandLogStorage,
		})
	if err != nil {
		return nil, nil, nil, nil, nil, nil, fmt.Errorf("new command authorizer: %w", err)
	}
	var startCommandAuthorizer tworkspacerpc.CommandAuthorizer = cmdAuthorizer
	authorizeDebugger := cmdAuthorizer.AuthorizeDebugger
	if authorizerMode == authorizerModeModel {
		var models llmapi.Service = h.llmRouter
		if h.authorizerLLM != nil {
			models = h.authorizerLLM
		}
		// Rune Agent keeps its memory under the data directory of the host.
		memoryDir := ""
		if installDir != "" {
			memoryDir = path.Join(installDir, "memory")
		}
		modelAuthorizer := ideauthorizer.NewModelAuthorizer(cmdAuthorizer, models,
			llmapi.ModelEntry{Name: llmrouter.AuthorizerAlias}, uri, cwd, memoryDir)
		startCommandAuthorizer = modelAuthorizer
		authorizeDebugger = modelAuthorizer.AuthorizeDebugger
	}
	graphics := thandlerrpc.GraphicsConfig{
		// The HUD's, so that a HUD reload reloads them too.
		Shaders: h.frameGraphics().Image,
	}
	res := extension.BrowserResources(newExtensionBrowser(ex), h.events.newPublisher(uri), graphics)
	res = extension.MergeResourceMap(res,
		extension.EditorResources(ex.Browser(), ed, h.events.newPublisher(uri), graphics))
	res = extension.MergeResourceMap(res,
		extension.WorkspaceResources(cwd, startCommandAuthorizer))
	res = extension.MergeResourceMap(res,
		extension.StorageResources(h.extensionsStorage))
	res = extension.MergeResourceMap(res,
		extension.ConfigResources(extensionConfig))
	res = extension.MergeResourceMap(res,
		extension.SyntaxResources(parser))
	apibrowser := newBrowserAdapter(ex.Browser())
	apieditor := newEditorAdapter(ed)

	lspCallbackCfg := idelsp.CallbackHandlerConfig{
		Config:           lspConfig(cfg),
		ScheduleNextTick: cfg.scheduleNextTick,
		Icons:            cfg.lspIcons(),
		Attrs:            cfg.lspDiagnosticsAttrs(),
	}
	// Resolve the workspace root once, expanding ~ on the workspace host so
	// the LSP/DAP managers agree with the RootURI the language extensions
	// report (see workspaceRootURI).
	rootURI, err := workspaceRootURI(cwd, uri)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, fmt.Errorf("resolve workspace root: %w", err)
	}
	searcher := newWorkspaceSearcher(uri, rootURI.Path(), regexp, h.llmRouter,
		directorySearch{gate: h.dirGate, regex: h.regexDirs})
	callbacks := idelsp.NewCallbackHandler(notifications, apibrowser, ex.Browser(),
		apieditor, cwd, rootURI.String(), lspCallbackCfg)
	lspConfig := idelsp.Config{
		NoInitializeServer: true,
		Callback:           callbacks,
		MaxRetries:         5,
		WorkDoneProgress:   true,
		ScheduleNextTick:   cfg.scheduleNextTick,
		Parser:             parser,
		IndexedSymbols:     indexedSymbols,
	}
	lsp := idelsp.New(rootURI, cwd,
		cwd, pkgs, notifications,
		ex.Browser(), lspConfig)
	var lspifc semanticapi.LSP = lsp
	if h.watchedFilesChangeHook != nil {
		lspifc = watchedFilesTelemetryLSP{
			LSP:      lsp,
			onChange: h.watchedFilesChangeHook,
		}
	}
	dapCfg := idedebug.Config{
		MaxRetries: 5,
		// Adapters run on the workspace host and their launch arguments
		// go straight to them, so no command executor expands
		// $RUNE_DATADIR in them on the way.
		Adapters: expandAdapterDataDir(cfg.debuggerConfigs(), installDir),
	}
	dap := idedebug.New(rootURI, cwd, pkgs, dapCfg)
	// Agents start through the executor `!` plugin commands use, which the
	// extension runner backs once built, so they can call back into Rune
	// under plugin claims.
	acp := ideacp.New(rootURI, ex.executor, expandACPDataDir(cfg.acpConfigs(), installDir))
	defer func() {
		if retErr == nil {
			return
		}
		if err := lsp.Close(); err != nil {
			log.Warnf("close lsp manager after build error: %v", err)
		}
		if err := dap.Close(); err != nil {
			log.Warnf("close dap manager after build error: %v", err)
		}
		_ = acp.Close()
	}()
	err = ex.comp.SubscribeEvents(idelsp.EditorEvents(), lsp)
	if err != nil {
		log.Errorf("subscribe LSP manager: %v", err)
	}
	ex.subscribeFileRenames(lsp)
	// Register the top-level "debugger" REPL command and its
	// command-prompt handler. debugshell.Handler owns the active
	// debug session lifecycle (initialize, launch, attach,
	// terminate) and forwards DAP events back to the REPL.
	dbgHandler := debugshell.New(dap, &ex.comp, apieditor, parser, ex.workspace, debugshell.Config{
		WorkspaceURI: uri,
		Icons: debugshell.Icons{
			Breakpoint: "",
			Stopped:    "",
		},
		Debugger:         dapCfg,
		ScheduleNextTick: cfg.scheduleNextTick,
	}).WithNotify(func(level browserapi.NotificationLevel, msg string, args ...any) {
		// DAP message-reader goroutines invoke this off the event
		// loop; hop through scheduleNextTick so notis.inFocus reads
		// workspaceManagerHandler.focus on the goroutine that mutates
		// it.
		cfg.scheduleNextTick(func() {
			_, _ = notifications.Notify(level, msg, args...)
		})
	})
	dbgMan := debugshell.Manual()
	if err := ex.editorObserver.RegisterREPLCommand(dbgMan, dbgHandler); err != nil {
		log.Errorf("register debugger repl command: %v", err)
	}
	if err := ex.editorObserver.SubscribeCommand(dbgMan,
		debugshell.NewPromptHandler(dbgHandler).
			WithOpenShell(ex.consolenewtab)); err != nil {
		log.Errorf("subscribe debugger command prompt: %v", err)
	}
	cmdcfg := lspCommandsConfig(uri, cfg, h.events.newInterrupter(uri),
		parser, callbacks, ex.onLinkClick)
	apiHandler, err := lspcmd.AllHandler(
		lsp, apieditor, apibrowser, apibrowser, apibrowser, apibrowser,
		ex.workspace, parser, cmdcfg)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, fmt.Errorf("new lsp command handler: %v", err)
	}
	handler := text.FuncCommandHandler(apiHandler.HandleCommand,
		func(ctx context.Context, cmd textapi.Command) (iterator.Iterator[string], string, error) {
			ret, err := apiHandler.Complete(ctx, cmd.Name, cmd.Args)
			return ret, "", err
		})
	err = ex.editorObserver.SubscribeCommand(lspcmd.Manual(), handler)
	if err != nil {
		log.Errorf("subscribe LSP manager: %v", err)
	}
	res = extension.MergeResourceMap(res, extension.SemanticResources(lspifc))
	res = extension.MergeResourceMap(res, extension.DebugResources(dap, cwd,
		tworkspacerpc.CommandAuthorizerFunc(authorizeDebugger)))
	res = extension.MergeResourceMap(res, extension.ACPResources(acp))
	own, host := cfg.agentChatConfig()
	chat := dialoguetui.ReadConfig(own, host, h.clip, notifications)
	chat.StatusBar.Images = h.images
	chat.InputBox.Images = h.images
	ex.acpChats = acpcmd.New(acp, acpcmd.Config{
		WindowManager: apibrowser,
		Interrupter:   apibrowser,
		Notifications: notifications,
		FileSystem:    ex.workspace,
		Root:          rootURI,
		Parser:        parser,
		OnLinkClick:   ex.onLinkClick,
		Chat:          chat,
		Status:        ex.tm,
	})
	if err := ex.editorObserver.SubscribeCommand(acpcmd.Manual(), ex.acpChats); err != nil {
		log.Errorf("subscribe %s command: %v", acpcmd.Name, err)
	}
	res = extension.MergeResourceMap(res, extension.LLMResources(h.llmRouter))
	res = extension.MergeResourceMap(res, extension.SearchResources(searcher))
	res = extension.MergeResourceMap(res,
		extension.PackagesResources(extensionPackages{pkgs: pkgs}))
	if ex.diffview != nil {
		res = extension.MergeResourceMap(res,
			extension.DiffResources(diffviewReviews{d: ex.diffview, sched: ex.sched}))
	}

	// Register the top-level `models` REPL command. The llmconsole
	// reads the local llama.cpp registry directly off the router.
	llmHandler := llmconsole.New(llmconsole.Config{
		Service:          h.llmRouter,
		LocalRegistry:    h.llmRouter.LocalRegistry(),
		Storage:          h.storage,
		Router:           h.llmRouter,
		Notifications:    notifications,
		ScheduleNextTick: cfg.scheduleNextTick,
		Prompter:         apibrowser,
	})
	if err := ex.editorObserver.RegisterREPLCommand(llmconsole.Manual(), llmHandler); err != nil {
		log.Errorf("register llm repl command: %v", err)
	}
	if err := ex.editorObserver.RegisterREPLCommand(searchconsole.Manual(), searchconsole.New(searchconsole.Config{
		Search:      h.llmRouter.SearchService(),
		Root:        uri,
		Regex:       indexes.Regex,
		Symbols:     indexes.Symbols,
		Directories: h.directories,
		Setup:       h.semanticSetup(cfg.llmConfig().Local.Service.ServerBinPath),
	})); err != nil {
		log.Errorf("register search repl command: %v", err)
	}
	// The home workspace has no search index; markHome tells the user to
	// open a workspace instead.
	if !ex.home {
		searchHandler := semanticsearch.New(semanticsearch.Config{
			Root:     uri,
			Searcher: searcher,
			Search:   h.llmRouter.SearchService(),
			Setup:    h.semanticSetup(cfg.llmConfig().Local.Service.ServerBinPath),
			Clients: finder.Clients{
				ResourceOpener: apibrowser,
				WindowManager:  apibrowser,
				Interrupter:    apibrowser,
				Notifications:  notifications,
				Editor:         apieditor,
				FileSystem:     ex.workspace,
			},
			Parser:           parser,
			Prompt:           &ex.comp,
			ScheduleNextTick: cfg.scheduleNextTick,
		})
		if err := ex.editorObserver.SubscribeCommand(semanticsearch.Manual(), searchHandler); err != nil {
			log.Errorf("subscribe %s command: %v", semanticsearch.Name, err)
		}
		h.subscribeFuzzySearch(ex, apibrowser, apieditor, notifications,
			extensionPackages{pkgs: pkgs}, parser, extensionConfig)
	}

	// Register the top-level `pkg` REPL command for package management.
	pkgHandler := pkgconsole.New(pkgshellCfg)
	if err := ex.editorObserver.RegisterREPLCommand(pkgconsole.Manual(), pkgHandler); err != nil {
		log.Errorf("register pkg repl command: %v", err)
	}

	if err := ex.editorObserver.RegisterREPLCommand(
		lspconsole.Manual(), lspconsole.New(lsp)); err != nil {
		log.Errorf("register lsp repl command: %v", err)
	}

	dataDir := h.sixDir
	if err := os.MkdirAll(dataDir, 0777); err != nil {
		return nil, nil, nil, nil, nil, nil, fmt.Errorf("mkdir %s: %v", dataDir, err)
	}
	browser := ex.Browser()
	grantor := newExtensionPromptGrantor(promptOpener, promptStorage,
		cfg.scheduleNextTick, h.trust)
	runner, err := h.extensionRunner.WorkspaceExtensionsRunner(uri, res, cmdAuthorizer,
		h.pkgmanager.pkg, dataDir, installDir, browser, cwd, extExecutor, grantor,
		ed, promptOpener, promptStorage, cfg.scheduleNextTick)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, fmt.Errorf("new workspace extensions runner: %v", err)
	}
	return runner, lsp, dap, acp, hostPkgs, promptStorage, nil
}

// hostPackageManager is the package manager of the machine a workspace
// on another machine is on, or nil for a workspace on this one.
func (h *workspaceManagerHandler) hostPackageManager(
	cfg ideConfig, uri workspaceapi.URI, cwd workspace.Workspace,
	n browserapi.Notifications,
) *pkgManager {
	host, ok := cwd.(workspace.PackageHost)
	if !ok {
		return nil
	}
	cc, ok := host.HostConn()
	if !ok {
		return nil
	}
	name := packageHostName(uri)
	ui := hostPackageUI{Notifications: n, host: name, local: h.pkgmanager.pkg}
	return newPkgManager(pkgrpc.NewClient(cc, ui), name, h.pkgmanager.pkg, n,
		storageapi.WithPartition(h.ideStorage, idepkg.StoragePartition),
		h, cfg.scheduleNextTick, h, cfg.updatesAutoInstall())
}

// hostPackageUI asks the user here about the changes the packages they
// install on host make to their config there.
type hostPackageUI struct {
	browserapi.Notifications
	host  string
	local *idepkg.Manager
}

func (u hostPackageUI) PromptConfig(p idepkg.ConfigPrompt, answer func(approved bool)) {
	p.Message = fmt.Sprintf("On **%s**:\n\n%s", u.host, p.Message)
	u.local.PromptConfig(p, answer)
}

// packageHostName names the machine uri is on to the user.
func packageHostName(uri workspaceapi.URI) string {
	if host, _, err := net.SplitHostPort(uri.Host()); err == nil {
		return host
	}
	return uri.Host()
}

// swapDirectory resolves where a file the editor for ws opens keeps
// its swap, per file rather than once per editor: a directory path
// only names a directory on the host it was resolved against, and an
// editor rooted in a remote workspace still opens local files.
//
// A file on any other host would need a data directory this editor
// never resolved, so it keeps its swap next to itself. The resolver
// stays a pure function of the file URI because the recovery prompts
// have to derive the same swap entry the open did.
func (h *workspaceManagerHandler) swapDirectory(
	cfg ideConfig, ws workspace.Workspace, uri workspaceapi.URI,
) func(workspaceapi.URI) string {
	if !cfg.editorSwapDir() {
		return nil
	}
	local := filepath.Join(h.sixDir, workspace.SwapDirName)
	host := path.Join(installDataDir(ws, uri, h.sixDir), workspace.SwapDirName)
	return func(file workspaceapi.URI) string {
		switch {
		case file.Scheme() == workspace.FileScheme:
			return local
		case file.Scheme() == uri.Scheme() &&
			file.User() == uri.User() && file.Host() == uri.Host():
			return host
		default:
			return ""
		}
	}
}

// expandAdapterDataDir returns adapters with $RUNE_DATADIR in their
// commands and launch and attach arguments expanded to installDir.
func expandAdapterDataDir(
	adapters map[string]idedebug.AdapterConfig, installDir string,
) map[string]idedebug.AdapterConfig {
	expandArgs := func(args map[string]string) map[string]string {
		if args == nil {
			return nil
		}
		out := make(map[string]string, len(args))
		for k, v := range args {
			out[k] = hostenv.ExpandDataDir(v, installDir)
		}
		return out
	}
	for id, a := range adapters {
		command := make([]string, len(a.Command))
		for i, arg := range a.Command {
			command[i] = hostenv.ExpandDataDir(arg, installDir)
		}
		a.Command = command
		a.LaunchArgs = expandArgs(a.LaunchArgs)
		a.AttachArgs = expandArgs(a.AttachArgs)
		adapters[id] = a
	}
	return adapters
}

// expandACPDataDir returns cfg with $RUNE_DATADIR in its agents'
// commands, arguments and environment expanded to installDir.
func expandACPDataDir(cfg ideacp.Config, installDir string) ideacp.Config {
	agents := make(map[string]ideacp.AgentConfig, len(cfg.Agents))
	for name, a := range cfg.Agents {
		a.Command = hostenv.ExpandDataDir(a.Command, installDir)
		if a.Args != nil {
			args := make([]string, len(a.Args))
			for i, arg := range a.Args {
				args[i] = hostenv.ExpandDataDir(arg, installDir)
			}
			a.Args = args
		}
		if a.Env != nil {
			env := make(map[string]string, len(a.Env))
			for k, v := range a.Env {
				env[k] = hostenv.ExpandDataDir(v, installDir)
			}
			a.Env = env
		}
		agents[name] = a
	}
	cfg.Agents = agents
	return cfg
}

func installDataDir(ws workspace.Workspace, uri workspaceapi.URI, localDataDir string) string {
	if uri.Scheme() == workspace.FileScheme {
		return localDataDir
	}
	root, err := ws.InstallDataDir(context.Background())
	switch {
	case err == nil && root != "":
		return root
	case err != nil && !errors.Is(err, errors.ErrUnsupported):
		log.Warnf("resolve install root advertised by workspace host %s: %v; "+
			"falling back to ~/%s", uri.Host(), err, filepath.Base(localDataDir))
	}
	base := filepath.Base(localDataDir)
	remote, err := ws.URI("~/" + base)
	if err != nil {
		log.Warnf("resolve install root ~/%s on workspace host: %v; "+
			"falling back to local data dir %s", base, err, localDataDir)
		return localDataDir
	}
	return remote.Path()
}

func workspaceRootURI(cwd workspace.Workspace, raw workspaceapi.URI) (workspaceapi.URI, error) {
	if cwd == nil {
		panic("workspaceRootURI: cwd workspace is required")
	}
	resolved, err := cwd.URI(".")
	if err != nil {
		return workspaceapi.URI{}, fmt.Errorf("resolve workspace root on host for %s: %w", raw, err)
	}
	return resolved, nil
}

func (h *workspaceManagerHandler) addOrCreateWorkspace(
	uri workspaceapi.URI,
) error {
	err := h.addWorkspace(uri, true, true, -1)
	if err != nil && errors.Is(err, os.ErrNotExist) {
		h.openCreateWorkspacePrompt(h.exHandler(h.focusHandler()), uri)
		return nil
	}
	return err
}

func (h *workspaceManagerHandler) openPrevSessionFiles(
	ex *ex, files []idehistory.File, windows map[uint64]browser.Window,
) (err error) {
	invokeWindow := ex.invokeWindow()
	for _, f := range files {
		if f.URI.String() == fileExplorerURI {
			continue
		}
		uri := f.URI
		win := invokeWindow
		if f.WindowID != 0 {
			if mappedWin, ok := windows[f.WindowID]; ok {
				win = mappedWin
			}
		}
		t, ferr := ex.editFileURI(uri, win, false)
		if ferr != nil {
			err = multierror.Append(err, ferr)
			continue
		}
		ed, ok := t.Handler().(text.Handler)
		if !ok {
			continue
		}
		ed.SetCursorAtScroll(f.Cursor)
	}
	return err
}

// restorePreviousSession restores state into ex, the ex of the workspace
// at uri.
func (h *workspaceManagerHandler) restorePreviousSession(
	ex *ex, uri workspaceapi.URI, state idehistory.State,
) error {
	ret := new(multierror.Error)
	layout := state.Layout
	layout.Floating = nil
	restoreTerminals := len(state.Terminals) > 0
	restoreExtensions := len(state.Extensions) > 0
	windows := h.restoreWorkspaceWindows(ex, state.Files, restoreTerminals,
		restoreExtensions, layout, state.HasLayout)
	if restoreTerminals {
		ret = multierror.Append(ret,
			restoreOpenTerminalSessions(ex, state.Terminals, windows))
	}
	if restoreExtensions {
		ret = multierror.Append(ret,
			h.restoreExtensionTabs(ex, state.Extensions, windows))
	}
	if len(state.Tasks) > 0 {
		ret = multierror.Append(ret,
			restoreOpenTaskSessions(ex, state.Tasks))
	}
	switch {
	case len(state.Files) == 0:
	case h.width == 0 || h.height == 0:
		// if restoreSession is called on an size 0,0 handler
		// then cursor is not properly set.
		h.openPrevFiles = state.Files
		h.openPrevWindows = windows
		h.openPrevFilesEx = ex
	default:
		ret = multierror.Append(ret, h.openPrevSessionFiles(ex, state.Files, windows))
	}
	// Last, for the tabs the programs report from to be back.
	h.status.Restore(uri, state.Programs)
	return ret.ErrorOrNil()
}

func (h *workspaceManagerHandler) restoreWorkspaceWindows(
	ex *ex,
	files []idehistory.File,
	restoreTerminals bool,
	restoreExtensions bool,
	layout tcomponent.TileLayout,
	hasLayout bool,
) map[uint64]browser.Window {
	if !hasLayout {
		return nil
	}
	if len(files) == 0 && !restoreTerminals && !restoreExtensions {
		return nil
	}
	return ex.comp.Browser().RestoreTileLayout(layout, func(windowID uint64) browserapi.Handler {
		return nil
	})
}

// restoreExtensionTabs reopens each tab as a placeholder, in the window
// its WindowID maps to when that window was restored and in the tab bar
// otherwise. The extension owning the tab's scheme replaces the
// placeholder once it registers its resource opener (see
// pendingTabOpener), or right away if it already has.
func (h *workspaceManagerHandler) restoreExtensionTabs(
	ex *ex, tabs []idehistory.ExtensionTab, windows map[uint64]browser.Window,
) error {
	ret := new(multierror.Error)
	schemes := make(map[string]struct{})
	for _, tab := range tabs {
		schemes[tab.URI.Scheme()] = struct{}{}
		t := ex.comp.PendingTabs().Open(tab.URI, tab.Icon, tab.Name)
		win, ok := windows[tab.WindowID]
		if !ok {
			continue
		}
		if err := win.SetContent(t); err != nil &&
			!errors.Is(err, browserapi.ErrTabNotFree) {
			ret = multierror.Append(ret,
				fmt.Errorf("restore extension tab %s: %w", tab.URI, err))
			continue
		}
		if tab.Focus {
			ex.comp.Browser().SetFocus(win)
		}
	}
	for scheme := range schemes {
		if _, ok := ex.comp.ResourceOpener(scheme); ok {
			ex.pendingTabs.reopenAsync(scheme)
		}
	}
	return ret.ErrorOrNil()
}

func (h *workspaceManagerHandler) nextAvailableWorkspace() (idx int, ok bool) {
	for i := h.focus; i >= 0 && i < len(h.workspaces); i++ {
		if h.slotIsFree(i) {
			return i, true
		}
	}
	for i := 0; i < h.focus && i < len(h.workspaces); i++ {
		if h.slotIsFree(i) {
			return i, true
		}
	}
	return 0, false
}

// slotIsFree reports whether slot i has neither an installed
// workspaceHandler nor an in-flight pending build reserving it.
func (h *workspaceManagerHandler) slotIsFree(i int) bool {
	if h.workspaces[i] != nil {
		return false
	}
	for _, p := range h.pending {
		if p.slot == i {
			return false
		}
	}
	return true
}

// pendingForFocus returns the pending build (if any) reserving the
// currently focused slot.
func (h *workspaceManagerHandler) pendingForFocus() (*pendingWorkspace, bool) {
	for _, p := range h.pending {
		if p.slot == h.focus {
			return p, true
		}
	}
	return nil, false
}

func (h *workspaceManagerHandler) logNonFatalErrs(
	browser browser.Browser,
	configErr error,
	configErrs map[string]error,
) {
	all := configErr
	for key, err := range configErrs {
		err = fmt.Errorf("load %q: %v", key, err)
		all = multierror.Append(all, err)
	}
	if all != nil {
		log.Warn(all)
		_, _ = browser.Notify(browserapi.LevelError, "Config decode error: %v", all)
	}
}

// styleWorkspaceBar styles the workspace bar with s, and its frame with
// frameAttr and cs, and starts over the effect over its working tabs. The
// images of s come from frameGraphics as it is now, so a Reload of it
// must come first.
func (h *workspaceManagerHandler) styleWorkspaceBar(
	s workspaceBarStyle, frameAttr term.Attributes, cs component.FrameCharSet,
) {
	offset := func(attr term.Attributes) term.Attributes {
		attr.Attrs |= term.AttrVerticalRenderOffset
		return attr
	}
	h.barFocusAttr = offset(s.focusTabAttr)
	h.barNonFocusAttr = offset(s.nonFocusTabAttr)
	h.barFocusIconAttr = offset(s.focusTabIconAttr)
	h.barNonFocusIconAttr = offset(s.nonFocusTabIconAttr)
	h.barHighlightAttr = s.highlightAttr
	frameAttr = offset(frameAttr)
	h.bar.SetAttr(h.barFocusAttr, h.barNonFocusAttr,
		h.barFocusIconAttr, h.barNonFocusIconAttr,
		h.barHighlightAttr, frameAttr, term.Attributes{Bg: frameAttr.Bg})
	h.bar.SetFrameCharSet(cs)
	h.bar.SetFocusFrameChar(s.highlightChar)
	h.bar.SetHoverAttr(s.hoverAttr)
	g := h.frameGraphics()
	h.bar.SetGraphics(g, s.images.Images(g), s.highlight)
	h.bar.Sounds = s.sounds
	if h.shadedBar != nil {
		h.shadedBar.SetDefAttr(s.nonFocusTabAttr)
		h.shadedBar.SetEffect(s.activeTab)
		h.refreshWorkspaceActivity()
	}
}

func (h *workspaceManagerHandler) frameGraphics() *tcomponent.FrameGraphics {
	if h.graphics == nil {
		h.graphics = tcomponent.NewFrameGraphics(h.images, h.events.globalInterrupter())
	}
	return h.graphics
}

func (h *workspaceManagerHandler) styleWorkspaceUnion(
	frameAttr term.Attributes, cs component.FrameUnionCharSet,
) {
	h.union.Attributes = frameAttr
	h.union.Right = cs.Right
	h.union.Left = cs.Left
	h.union.Top = cs.Top
	h.union.Bottom = cs.Bottom
}

// loadHUD reads the config file and the images its HUD names, dropping
// their cached copies. A workspace whose own config overlaid the user's
// gets that overlay layered on the config read. It fails when the config
// does not load. It reports the images it read to progress, which may be
// nil. It must not run on the event loop: it takes the IDE locker.
func (h *workspaceManagerHandler) loadHUD(ctx context.Context, progress Progress) (*HUD, error) {
	load := h.hudLoads.Add(1)
	cfg, err := h.reloadConfig()
	if err != nil {
		return nil, err
	}
	overlays := make(map[string][]byte)
	h.mu.Lock()
	for _, w := range h.workspaces {
		if w != nil && w.configOverlay != nil {
			overlays[w.uri.String()] = w.configOverlay
		}
	}
	h.mu.Unlock()

	hud := &HUD{
		load:          load,
		base:          cfg.hudStyle(),
		animations:    cfg.ideAnimations(),
		workspaces:    make(map[string]hudStyle, len(overlays)),
		skip:          make(map[string]struct{}),
		configErrs:    cfg.errors,
		cfg:           cfg.cfg,
		workspaceCfgs: make(map[string]map[string]any, len(overlays)),
	}
	// applyHUD hands the agents to every workspace, so their errors are
	// reported with the HUD's.
	_ = cfg.acpConfigs()
	specs := cfg.hudImages(hud.base)
	for uri, contents := range overlays {
		wcfg := cfg
		// The workspace reported the errors of its own config when it
		// opened.
		wcfg.errors = make(map[string]error)
		if _, err := overlayWorkspaceConfig(contents, h.workspaceConfigFilename, &wcfg); err != nil {
			log.Warnf("reload the HUD of workspace %s: %v", uri, err)
			hud.skip[uri] = struct{}{}
			continue
		}
		style := wcfg.hudStyle()
		hud.workspaces[uri] = style
		hud.workspaceCfgs[uri] = wcfg.cfg
		specs = append(specs, wcfg.hudImages(style)...)
	}
	specs = uniqueImages(specs)
	report := func(read, total int) {
		if progress != nil {
			progress.Report(int64(read), int64(total), fmt.Sprintf("%d of %d images read", read, total))
		}
	}
	hud.images = h.images.Refresh(ctx, specs, report)
	return hud, nil
}

// applyHUD installs hud in every workspace, and in those still loading
// once they open, unless a HUD whose load started later is installed
// already, and reports whether it did. Extensions of the workspaces it
// installs hud in fetch hud's config from then on; it returns how many
// extension processes it told so. It must run on the event loop.
func (h *workspaceManagerHandler) applyHUD(hud *HUD) (applied bool, signalled int) {
	if h.hud != nil && hud.load < h.hud.load {
		return false, 0
	}
	h.hud = hud
	h.images.Install(hud.images)
	h.logNonFatalErrs(h.focusBrowser(), nil, hud.configErrs)
	h.status.SetNotifyConfig(hud.base.notifyStatus)
	wm := hud.base.browser.WindowManager
	h.frameGraphics().Reload()
	h.styleWorkspaceBar(hud.base.workspaceBar, wm.FrameAttr, wm.FrameCharSet)
	h.decorateWorkspaceBar()
	h.status.SetStyle(hud.base.statusInbox)
	h.styleWorkspaceUnion(wm.FrameAttr, hud.base.browser.FrameUnionCharSet)
	h.shaderRunner.setAnimations(hud.animations)
	h.empty.restyle(hud.base)
	h.empty.restyleChats(hud.cfg)
	for _, w := range h.workspaces {
		if w == nil || w.ex == nil {
			continue
		}
		uri := w.uri.String()
		if _, ok := hud.skip[uri]; ok {
			continue
		}
		style, ok := hud.workspaces[uri]
		cfg := hud.workspaceCfgs[uri]
		if !ok {
			if w.configOverlay != nil {
				// It opened after hud read the overlays, so hud knows
				// nothing of its own config.
				continue
			}
			style, cfg = hud.base, hud.cfg
		}
		w.ex.restyle(style)
		w.ex.restyleChats(cfg)
		signalled += w.reloadExtensionConfig(cfg)
		w.reloadACPConfig(cfg)
	}
	if h.homeACPManager != nil {
		h.homeACPManager.SetConfig(expandACPDataDir(
			ideConfig{cfg: hud.cfg, errors: make(map[string]error)}.acpConfigs(),
			h.homeInstallDir))
	}
	return true, signalled
}

func (h *workspaceManagerHandler) commandReloadWorkspace(args ...string) error {
	if h.wallpaperScripts != nil {
		// A script may draw something else now, such as a file it reads
		// that was edited.
		h.wallpaperScripts.Refresh()
	}
	i := h.focus
	workspaceURI, _, err := h.closeWorkspace()
	if err != nil {
		return err
	}
	return h.addWorkspace(workspaceURI, true, false, i)
}

func (h *workspaceManagerHandler) commandAddWorkspace(args ...string) error {
	if len(args) == 0 {
		return errors.New("expected at least one argument with the workspace path")
	}
	// Directory completion candidates carry a trailing separator so that
	// accepting one descends instead of terminating the argument; the
	// user can dispatch straight from that state.
	path := command.TrimPartialCandidateSuffix(args[0])

	if uri, err := workspaceapi.ParseURI(path); err == nil {
		return h.addOrCreateWorkspace(uri)
	}

	uri, err := h.homeWorkspace.URI(path)
	if err != nil {
		return err
	}
	return h.addOrCreateWorkspace(uri)
}

func (h *workspaceManagerHandler) commandRenameWorkspace(args ...string) error {
	if h.focusHandler() == h.empty {
		return fmt.Errorf("there's no workspace to rename. " +
			"First you must open one via `workspaceopen`")
	}
	if len(args) == 0 {
		return fmt.Errorf("expected one argument with the new name")
	}
	name := args[0]
	handler := h.workspaces[h.focus]
	handler.tabname = name
	h.status.Refresh()
	h.Resize(h.width, h.height)
	if err := h.state.PersistWorkspaceState(
		context.Background(), handler.uri); err != nil {
		log.Warnf("persist workspace name %s: %v", handler.uri.String(), err)
	}
	return nil
}

func (h *workspaceManagerHandler) commandWorkspaceReady(ctx context.Context, args ...string) error {
	w := resultWaiter(ctx)
	if h.lastReservedPending != nil {
		if w != nil {
			w.Claimed = true
		}
		job := readyJob{cmd: append([]string(nil), args...), waiter: w}
		h.lastReservedPending.onReady = append(h.lastReservedPending.onReady, job)
		return nil
	}
	if len(args) == 0 {
		return nil
	}
	ex := h.exHandler(h.focusHandler())
	return ex.dispatchCommandCtx(readyDispatchCtx(w), args[0], args[1:]...)
}

// runReadyJob dispatches a command workspaceready queued on ex and reports
// its result on the job's waiter, or as a notification when it has none.
func (h *workspaceManagerHandler) runReadyJob(ex *ex, job readyJob) {
	if len(job.cmd) == 0 {
		if job.waiter != nil {
			job.waiter.Ch <- nil
		}
		return
	}
	if job.waiter == nil {
		if err := ex.dispatchCommand(job.cmd[0], job.cmd[1:]...); err != nil {
			_, _ = h.notifications.current().Notify(browserapi.LevelError,
				"workspaceready %s: %v", job.cmd[0], err)
		}
		return
	}
	// job.waiter is claimed already, so a nested one tells whether the
	// command finishes later.
	nested := &textrpc.Waiter{Ch: make(chan error, 1)}
	err := ex.dispatchCommandCtx(readyDispatchCtx(nested), job.cmd[0], job.cmd[1:]...)
	if err != nil || !nested.Claimed {
		job.waiter.Ch <- err
		return
	}
	go debug.CapturePanicReport(func() {
		select {
		case err := <-nested.Ch:
			job.waiter.Ch <- err
		case <-ex.bgCtx.Done():
			job.waiter.Ch <- fmt.Errorf("workspace closed before %s finished", job.cmd[0])
		}
	})
}

func (h *workspaceManagerHandler) commandExtensionReady(ctx context.Context, args ...string) error {
	if len(args) == 0 {
		return fmt.Errorf("expected extension id")
	}
	if h.lastReservedPending != nil {
		return h.commandWorkspaceReady(ctx, append([]string{cmdExtensionReady}, args...)...)
	}
	runner := h.focusRunner()
	if runner == nil {
		return fmt.Errorf("no extension runner on the focused workspace")
	}
	id := args[0]
	job := extReadyJob{waiter: resultWaiter(ctx)}
	if len(args) > 1 {
		job.cmd = args[1]
		job.args = append([]string(nil), args[2:]...)
	}
	ex := h.exHandler(h.focusHandler())
	ch, ok := ex.extReady[id]
	if !ok {
		ch = make(chan extReadyJob, extReadyQueueLimit)
		ex.extReady[id] = ch
		h.startExtReadyWorker(ex.bgCtx, ex, id, runner, ch)
	} else if len(ch) == extReadyQueueLimit {
		return fmt.Errorf(
			"too many extensionready commands queued for %q (max %d)",
			id, extReadyQueueLimit)
	}
	if job.waiter != nil {
		job.waiter.Claimed = true
	}
	ch <- job
	return nil
}

// extReadyQueueLimit bounds the per-id extensionready follow-up queue.
const extReadyQueueLimit = 20

// extReadyJob is a queued extensionready follow-up command; the id and
// runner are fixed per worker, so only the command and args vary. An
// empty cmd runs nothing. A non-nil waiter is already claimed and must
// receive exactly one result.
type extReadyJob struct {
	cmd    string
	args   []string
	waiter *textrpc.Waiter
}

// report delivers the result of j to its waiter, or notifies an error
// when it has none.
func (h *workspaceManagerHandler) reportExtReadyJob(id string, j extReadyJob, err error) {
	if j.waiter != nil {
		j.waiter.Ch <- err
		return
	}
	if err != nil {
		_, _ = h.notifications.current().Notify(
			browserapi.LevelError, "extensionready %s: %v", id, err)
	}
}

// failExtReadyJobs reports err to the waiters of the jobs still queued
// on ch, which will not run.
func failExtReadyJobs(ch chan extReadyJob, err error) {
	for {
		select {
		case j := <-ch:
			if j.waiter != nil {
				j.waiter.Ch <- err
			}
		default:
			return
		}
	}
}

// startExtReadyWorker drains ch for one extension id, dispatching queued
// commands in submission order once the extension is ready. ctx cancel
// (ex.Close) stops the worker mid-backlog.
func (h *workspaceManagerHandler) startExtReadyWorker(
	ctx context.Context, ex *ex, id string,
	runner extension.Runner, ch chan extReadyJob,
) {
	readyErr := make(chan error, 1)

	go debug.CapturePanicReport(func() {
		readyCtx, cancel := context.WithTimeout(ctx, h.extReadyWait)
		defer cancel()
		err := runner.WaitReady(readyCtx, id)
		// A cancelled parent ctx is ex.Close, handled by the worker; only
		// a genuine deadline becomes a user-facing error.
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			err = fmt.Errorf("extension %q not ready within %s", id, h.extReadyWait)
		}
		readyErr <- err
	})

	go debug.CapturePanicReport(func() {
		closed := fmt.Errorf("workspace closed before extension %q was ready", id)
		var err error
		select {
		case err = <-readyErr:
		case <-ctx.Done():
			failExtReadyJobs(ch, closed)
			return
		}
		for {
			var job extReadyJob
			select {
			case job = <-ch:
			case <-ctx.Done():
				failExtReadyJobs(ch, closed)
				return
			}
			jobErr := err
			if jobErr == nil && job.cmd != "" {
				jobErr = h.waitCommandRegistered(ctx, ex, job.cmd)
			}
			if ctx.Err() == nil {
				jobErr = h.runExtReadyJob(ctx, ex, id, job, jobErr)
			}
			// runExtReadyJob gives up without a result when ctx ends.
			if ctx.Err() != nil {
				if job.waiter != nil {
					job.waiter.Ch <- closed
				}
				failExtReadyJobs(ch, closed)
				return
			}
			h.reportExtReadyJob(id, job, jobErr)
		}
	})
}

// runExtReadyJob dispatches a single follow-up command and blocks until
// it completes, so the next job cannot overtake it. The dispatch carries
// a textrpc.Waiter: an out-of-process extension command claims it and
// reports completion on the channel after HandleCommand returns, so the
// wait (bounded by extensionHandleWait) preserves ordering across the RPC
// boundary. An in-process command leaves the waiter unclaimed and is
// already done when dispatch returns. A non-nil jobErr from the
// readiness/registration wait short-circuits dispatch.
func (h *workspaceManagerHandler) runExtReadyJob(
	ctx context.Context, ex *ex, _ string, job extReadyJob, jobErr error,
) error {
	if jobErr != nil || job.cmd == "" {
		return jobErr
	}

	type dispatched struct {
		err     error
		claimed bool
	}
	waiterCh := make(chan error, 1)
	doneCh := make(chan dispatched, 1)
	scheduled := h.scheduleNextTick(func() {
		w := &textrpc.Waiter{Ch: waiterCh}
		err := ex.dispatchCommandCtx(
			textrpc.ContextWithWaiter(ctx, w), job.cmd, job.args...)
		doneCh <- dispatched{err: err, claimed: w.Claimed}
	})
	if !scheduled {
		return fmt.Errorf("could not schedule")
	}

	var d dispatched
	select {
	case d = <-doneCh:
	case <-ctx.Done():
		return nil
	}
	// An unclaimed waiter (in-process command) or a dispatch error (the
	// extension command never reached the wire) means no completion will
	// arrive on the channel; the dispatch result is final.
	if !d.claimed || d.err != nil {
		return d.err
	}

	waitCtx, cancel := context.WithTimeout(ctx, h.extHandleWait)
	defer cancel()
	select {
	case err := <-waiterCh:
		return err
	case <-waitCtx.Done():
		return waitCtx.Err()
	}
}

// extensionCommandWait bounds how long extensionready blocks for the
// follow-up command to be registered after the extension's protocol
// handshake completes. Registration is published asynchronously over
// the extension's editor RPC, so the command may not exist the instant
// WaitReady returns.
const extensionCommandWait = 10 * time.Second

// extensionReadyWait bounds the wait for an extension to become ready,
// so a never-ready extension surfaces an error instead of parking its
// follow-up commands until the workspace is torn down.
const extensionReadyWait = 30 * time.Second

// workspaceImagesTimeout is the default of
// workspaceManagerHandler.workspaceImagesTimeout.
const workspaceImagesTimeout = 2 * time.Second

// extensionHandleWait bounds how long an extensionready follow-up waits
// for an out-of-process extension command to finish handling, so a wedged
// extension surfaces an error and the queue keeps draining instead of
// blocking the next follow-up forever.
const extensionHandleWait = 30 * time.Second

// waitCommandRegistered blocks until cmd is registered on ex, the
// timeout elapses, or ctx is cancelled. Registrations are observed
// directly through ex's editor (see commandRegisterObserver), so the
// wait is signalled the moment the command is registered rather than
// polling the registry.
func (h *workspaceManagerHandler) waitCommandRegistered(
	ctx context.Context, ex *ex, cmd string,
) error {
	waitCtx, cancel := context.WithTimeout(ctx, h.extCommandWait)
	defer cancel()
	if err := ex.editorObserver.Wait(waitCtx, cmd); err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("command %q was not registered within %s",
				cmd, h.extCommandWait)
		}
		return err
	}
	return nil
}

func (h *workspaceManagerHandler) closeWorkspace() (
	workspaceapi.URI, []workspaceapi.URI, error,
) {
	if pending, ok := h.pendingForFocus(); ok {
		uri := pending.uri
		pending.canceled.Store(true)
		pending.cancelCtx()
		h.beginPendingWorkspaceTeardown(pending)
		h.abortPendingWorkspaceBuild(pending)
		if err := h.state.ClearWorkspaceState(
			context.Background(), uri); err != nil {
			log.Warnf("clear workspace state %s: %v", uri.String(), err)
		}
		return uri, nil, nil
	}
	if h.focusHandler() == h.empty {
		return workspaceapi.URI{}, nil, errors.New("workspace tab is empty")
	}

	focus := h.focus
	hm := h.workspaces[focus]
	uri := hm.uri
	tabs := hm.ex.comp.Tabs()
	var files []workspaceapi.URI
	for _, tab := range tabs {
		// only reload with tabs that were created by workspace
		_, ok := tab.Closer().(workspace.FlusherCloser)
		uri := tab.URI()
		if ok && uri != (workspaceapi.URI{}) && uri.Scheme() != "" {
			files = append(files, uri)
		}
	}

	h.persistWorkspaceStateOnClose(hm)
	// ex.Close is UI-owned and idempotent: closing it here establishes
	// e.closed before the background goroutine re-enters it via
	// workspaceHandler.Close, keeping all UI teardown on the loop.
	if err := hm.ex.Close(); err != nil {
		log.Error(err)
	}
	h.status.DropWorkspace(uri)
	// Detach the raw workspace so the background managerWorkspace.Close
	// cannot write the manager maps off-loop. While other holders share
	// the entry nothing is detached, and cwd must not be closed.
	hm.cwd, _ = h.workspace.ReleaseWorkspace(hm.uri)
	done := make(chan struct{})
	h.closing[uri.String()] = done
	h.closeWG.Add(1)
	go debug.CapturePanicReport(func() {
		defer h.closeWG.Done()
		if err := hm.closeAndRemove(); err != nil {
			log.Error(err)
		} else {
			log.Debugf("Closed all workspace resources successfully")
		}
		h.mu.Lock()
		delete(h.closing, uri.String())
		h.mu.Unlock()
		close(done)
	})

	h.workspaces[focus] = nil
	h.workspaceCount--
	h.persistLastSession()

	for i := h.focus; i >= 0; i-- {
		if h.workspaces[i] != nil {
			h.switchToWorkspace(i)
			return uri, files, nil
		}
	}

	// for resize of current workspace with empty
	h.switchToWorkspace(h.focus)

	return uri, files, nil
}

func (h *workspaceManagerHandler) commandCloseWorkspace(args ...string) error {
	_, _, err := h.closeWorkspace()
	return err
}

func (h *workspaceManagerHandler) commandSwitchToWorkspace(args ...string) error {
	if len(args) == 0 {
		return errors.New("invalid arguments. " +
			"Expecting 1 argument with workspace number")
	}
	n, err := strconv.Atoi(args[0])
	if err != nil {
		return fmt.Errorf("invalid workspace: %s", err)
	}
	n-- // UI does not use 0-based indexing
	if n < 0 || n >= len(h.workspaces) {
		return fmt.Errorf("invalid workspace: there's only %d workspaces",
			len(h.workspaces))
	}
	h.switchToWorkspace(n)
	return nil
}

func (h *workspaceManagerHandler) commandNextWorkspace(...string) error {
	h.cycleWorkspace(1)
	return nil
}

func (h *workspaceManagerHandler) commandPreviousWorkspace(...string) error {
	h.cycleWorkspace(-1)
	return nil
}

// cycleWorkspace skips empty slots so that next and previous only visit
// workspaces that are open, the way the workspace bar lists them.
func (h *workspaceManagerHandler) cycleWorkspace(step int) {
	for i := 1; i < workspaceSlots; i++ {
		slot := ((h.focus+step*i)%workspaceSlots + workspaceSlots) % workspaceSlots
		if h.workspaces[slot] != nil {
			h.switchToWorkspace(slot)
			return
		}
	}
}

func (h *workspaceManagerHandler) moveWorkspace(args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects at least one argument")
	}

	var err error
	var next int
	curr := h.focus
	switch args[0] {
	case "right":
		if curr+1 == workspaceSlots {
			return errors.New("workspace is already at the last slot")
		}
		next = curr + 1
	case "left":
		if curr == 0 {
			return errors.New("workspace is already at the first slot")
		}
		next = curr - 1
	default:
		next, err = strconv.Atoi(args[0])
		if err != nil {
			return errInvalidTab
		}
		// next is 1-indexed
		if next == 0 {
			return errors.New("the first worskpace slot is 1")
		}
		if next > len(h.workspaces) {
			return fmt.Errorf("the last worskpace slot is %d", len(h.workspaces))
		}
		next--
	}
	temp := h.workspaces[curr]
	h.workspaces[curr] = h.workspaces[next]
	h.workspaces[next] = temp
	h.focus = next
	h.status.Refresh()
	h.events.setFocus(h.focusURI())
	h.persistLastSession()
	h.Resize(h.width, h.height)
	return err
}

func (h *workspaceManagerHandler) Close() (ret error) {
	for _, p := range h.pending {
		p.canceled.Store(true)
		p.cancelCtx()
		h.beginPendingWorkspaceTeardown(p)
		h.abortPendingWorkspaceBuild(p)
	}
	h.mu.Unlock()
	h.pendingWG.Wait()
	// Background workspace closes must finish before the shared
	// resources below (llmRouter, home LSP/DAP) are torn down. Pending
	// cancellation above guarantees gated reopen waiters exit via their
	// canceled path once these complete, so this cannot deadlock.
	h.closeWG.Wait()
	h.mu.Lock()
	for _, hm := range h.workspaces {
		if hm == nil {
			continue
		}
		h.persistWorkspaceStateOnClose(hm)
		if err := hm.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if err := h.empty.Close(); err != nil {
		ret = multierror.Append(ret, err)
	}
	if err := h.asyncStorage.Close(); err != nil {
		ret = multierror.Append(ret, err)
	}
	if h.graphics != nil {
		if err := h.graphics.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
		h.graphics = nil
	}
	if h.homeACPManager != nil {
		if err := h.homeACPManager.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if h.homeRunner != nil {
		if err := h.homeRunner.(io.Closer).Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if h.homeLSPManager != nil {
		if err := h.homeLSPManager.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if h.homeDAPManager != nil {
		if err := h.homeDAPManager.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if h.configWatcher != nil {
		h.configWatcher.close()
	}
	if h.pkgmanager != nil {
		if err := h.pkgmanager.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if h.scavenger != nil {
		if err := h.scavenger.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if h.llmRouter != nil {
		if err := h.llmRouter.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if h.regexDirs != nil {
		if err := h.regexDirs.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if h.localExecutor != nil {
		if err := h.localExecutor.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if h.commandLogStorage != nil {
		if err := h.commandLogStorage.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	// Closed last: every workspace extension runner served this shared
	// service and must release its partition handles first.
	if h.extensionsStorage != nil {
		if err := h.extensionsStorage.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if merr, ok := ret.(*multierror.Error); ok {
		return merr.ErrorOrNil()
	}
	return ret
}

type workspaceHandler struct {
	*ex
	tabname string
	// bellAttr is the attribute a bell rang while the workspace was out
	// of focus set on its bar tab; notifs are the notifications it
	// received meanwhile. Both are cleared when the workspace is
	// focused.
	bellAttr            term.Attributes
	notifs              pendingNotifications
	vctrlService        vctrl.Service
	cursorHistoryCloser io.Closer
	symbolDBCloser      io.Closer
	symbolIndex         *symboldb.Parser
	searchIndexCloser   io.Closer
	regexIndex          *codesearch.Index
	cancelCtx           func()
	uri                 workspaceapi.URI
	Extensions          atomic.Value
	cwd                 workspace.Workspace
	closeOnce           sync.Once
	closeErr            error
	historyCloser       io.Closer
	lspManager          *idelsp.Manager
	dapManager          *idedebug.Manager
	acpManager          *ideacp.Manager
	hostPackages        *pkgManager
	promptStorage       storageapi.Service
	// installDir is the Rune data directory of the workspace's host.
	installDir string
	// configOverlay is the workspace config the workspace overlaid onto
	// the user's, nil when it overlaid none.
	configOverlay []byte
	// extensionConfig is what the workspace's extensions fetch as config.
	extensionConfig *extension.LiveConfig
}

// reloadExtensionConfig serves cfg to the workspace's extensions and tells
// their running processes, returning how many it told.
func (hm *workspaceHandler) reloadExtensionConfig(cfg map[string]any) int {
	hm.extensionConfig.Set(cfg)
	runner, ok := hm.Extensions.Load().(extension.Runner)
	if !ok {
		return 0
	}
	return runner.SignalReload()
}

// reloadACPConfig applies the agents of cfg to the workspace's next agent
// starts.
func (hm *workspaceHandler) reloadACPConfig(cfg map[string]any) {
	if hm.acpManager == nil {
		return
	}
	c := ideConfig{cfg: cfg, errors: make(map[string]error)}
	hm.acpManager.SetConfig(expandACPDataDir(c.acpConfigs(), hm.installDir))
}

func (hm *workspaceHandler) Close() error {
	hm.closeOnce.Do(func() {
		var ret error
		// Agents get their stdin closed before the executor they run on
		// goes away.
		if hm.acpManager != nil {
			if err := hm.acpManager.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if err := hm.ex.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
		if runner := hm.Extensions.Load(); runner != nil {
			if err := runner.(io.Closer).Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if closer, ok := hm.vctrlService.(io.Closer); ok {
			if err := closer.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if hm.cursorHistoryCloser != nil {
			if err := hm.cursorHistoryCloser.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if hm.symbolDBCloser != nil {
			if err := hm.symbolDBCloser.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if hm.searchIndexCloser != nil {
			if err := hm.searchIndexCloser.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if hm.regexIndex != nil {
			if err := hm.regexIndex.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if hm.lspManager != nil {
			if err := hm.lspManager.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if hm.dapManager != nil {
			if err := hm.dapManager.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if hm.hostPackages != nil {
			if err := hm.hostPackages.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		if hm.promptStorage != nil {
			if err := hm.promptStorage.Close(); err != nil {
				ret = multierror.Append(ret, err)
			}
		}
		// cancel at the end, so fs event processing is not
		// vacated before everything else is still potentially
		// sending events (i.e. mem scheme)
		hm.cancelCtx()
		hm.closeErr = ret
	})
	return hm.closeErr
}

func (hm *workspaceHandler) closeAndRemove() (ret error) {
	if err := hm.Close(); err != nil {
		ret = multierror.Append(ret, err)
	}
	if hm.cwd != nil {
		if err := hm.cwd.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
		hm.cwd = nil
	}
	return ret
}

func (h *workspaceManagerHandler) initTabs(
	cfg ideConfig, workspacesBarHeight, workspacesBarOffset int,
	workspacesBarFrame bool,
) {
	h.workspacesBarHeight = workspacesBarHeight
	h.bar.SetBorder(workspacesBarFrame)
	h.bar.SetNameSeparator(cfg.tabNameSeparator())
	h.shadedBar = handler.NewShadedTabs(&h.bar, handler.ShadedTabsConfig{
		TabEffect:   cfg.activeTabEffect(animActiveWorkspaceTab),
		DefAttr:     cfg.nonFocusTabAttr(),
		Interrupter: h.events.globalInterrupter(),
		Active:      h.activeWorkspaceBarIndices,
	})
	var bar tui.Handler = h.shadedBar
	if workspacesBarOffset != 0 {
		v := new(handlerapi.Virtual[*handler.ShadedTabs])
		v.C = h.shadedBar
		v.Move(term.Coordinates{X: workspacesBarOffset})
		bar = v
	}
	h.union.UnionBottomFrame(bar, h.barSize(), workspacesBarFrame)
	h.union.CaptureDrags(bar)
	h.refreshWorkspaceActivity()
}

// workspaceShaded reports whether the workspace in slot runs the bar's
// active-tab effect: only while its status roll-up is working. A
// blocked, failed or finished tab takes precedence, as the effect
// would wash out or repaint its colour, hiding that the workspace
// needs the user rather than just being busy.
func (h *workspaceManagerHandler) workspaceShaded(slot int) bool {
	sum, _ := h.workspaceStatus(slot)
	return sum.State == programstatus.Working
}

// workspaceStatus returns the status roll-up of the workspace in slot
// and the uri it was reported at, or an empty idle status when the
// slot holds no workspace.
func (h *workspaceManagerHandler) workspaceStatus(slot int) (
	programstatus.Summary, workspaceapi.URI,
) {
	w := h.workspaces[slot]
	if w == nil {
		return programstatus.Summary{Progress: -1}, workspaceapi.URI{}
	}
	return h.status.Rollup(w.uri)
}

const cmdProgramStatus = "programstatus"

// commandProgramStatus opens the status inbox over the focused workspace:
// a floating list of every reported status across workspaces, where
// selecting a row focuses its workspace and tab. It takes no arguments.
func (h *workspaceManagerHandler) commandProgramStatus(args ...string) error {
	if len(args) != 0 {
		return errors.New("expected no arguments")
	}
	b := h.focusEx().comp.Browser()
	v := h.status.View(func() int {
		w, _ := b.WindowManagerSize()
		return w * statusMinWidthPercent / 100
	})
	// Pinned to the top, the window grows and shrinks downwards as the
	// preview changes size instead of jumping up and down.
	_, err := h.focusEx().Browser().Floating(v, browserapi.FloatingConfig{
		Alignment: component.AlignmentTop | component.AlignmentHorizontallyCentered,
	})
	if err != nil {
		_ = v.Close()
	}
	return err
}

// statusMinWidthPercent is the least share of the window manager's
// width the status inbox takes.
const statusMinWidthPercent = 60

// focusStatusEntry switches to the workspace at ws and shows the tab at
// uri in the focused window, or focuses the window already showing it.
// For what is no tab, it focuses the task or the window showing it,
// shows the hidden companion terminal, attaches a detached terminal in
// a new tab, or opens it again in a tab when an extension opens uri. It
// fails when the workspace or the tab is gone.
func (h *workspaceManagerHandler) focusStatusEntry(ws, uri workspaceapi.URI) error {
	slot, _, ok := statusWorkspaces{h}.Workspace(ws)
	if !ok {
		return errors.New("workspace is gone")
	}
	if !h.switchToWorkspace(slot) {
		return fmt.Errorf("switch to workspace %d", slot+1)
	}
	b := h.workspaces[slot].ex.comp.Browser()
	tab, ok := b.Tab(uri)
	if !ok {
		if _, ok := h.status.Status(ws, uri); ok {
			return focusStatusSource(h.workspaces[slot].ex, uri)
		}
		return errors.New("tab is gone")
	}
	if win, ok := tab.Window(); ok {
		b.SetFocus(win)
		return nil
	}
	// Not by URI.Equal, which takes the views of a resource that differ
	// in their query for one.
	if !b.SetContentToTab(b.Focus(), slices.Index(b.Tabs(), tab)) {
		return errors.New("show tab")
	}
	return nil
}

// decorateWorkspaceBar repaints every bar tab from its workspace's
// status roll-up, bell and pending notifications. It must be called on
// the host event loop whenever any of these change.
func (h *workspaceManagerHandler) decorateWorkspaceBar() {
	for idx, slot := range h.barIdxToSlot {
		w := h.workspaces[slot]
		if w == nil {
			continue
		}
		sum, _ := h.workspaceStatus(slot)
		style := h.status.Config().WorkspaceTab
		nameAttr, iconAttr := style.BarAttrs(sum)
		if nameAttr == (term.Attributes{}) {
			nameAttr = w.bellAttr
		}
		if nameAttr != (term.Attributes{}) {
			h.bar.SetTabAttr(idx, nameAttr)
		} else {
			h.bar.ResetTabAttr(idx)
		}
		base := h.barNonFocusIconAttr
		if slot == h.focus {
			base = h.barFocusIconAttr
		}
		if iconAttr != (term.Attributes{}) {
			h.bar.SetIconAttr(idx, term.AttributesUnion(base, iconAttr))
		} else {
			h.bar.ResetIconAttr(idx)
		}
		if style.Progress && sum.State == programstatus.Working && sum.Progress >= 0 {
			h.bar.SetTabProgress(idx, sum.Progress, style.WorkingDoneAttr)
		} else {
			h.bar.ResetTabProgress(idx)
		}
		if w.notifs.count > 0 {
			base := h.barNonFocusAttr
			if slot == h.focus {
				base = h.barFocusAttr
			}
			h.bar.SetTabBadge(idx, superscript(w.notifs.count),
				term.AttributesUnion(base, w.notifs.attr))
		} else {
			h.bar.ResetTabBadge(idx)
		}
	}
}

// superscript renders the decimal digits of n as superscript
// characters. A negative n renders as its absolute value.
func superscript(n int) string {
	const digits = "⁰¹²³⁴⁵⁶⁷⁸⁹"
	runes := []rune(digits)
	if n < 0 {
		n = -n
	}
	var out []rune
	for {
		out = append([]rune{runes[n%10]}, out...)
		n /= 10
		if n == 0 {
			break
		}
	}
	return string(out)
}

// pendingNotifications counts the notifications a workspace received
// while out of focus, keeping the attribute of the highest level among
// them.
type pendingNotifications struct {
	count int
	level browserapi.NotificationLevel
	attr  term.Attributes
}

func (p *pendingNotifications) add(level browserapi.NotificationLevel, attr term.Attributes) {
	if p.count == 0 || notificationLevelRank(level) > notificationLevelRank(p.level) {
		p.level = level
		p.attr = attr
	}
	p.count++
}

func notificationLevelRank(level browserapi.NotificationLevel) int {
	switch level {
	case browserapi.LevelError:
		return 3
	case browserapi.LevelWarn:
		return 2
	case browserapi.LevelInfo:
		return 1
	}
	return 0
}

// statusWorkspaces gives an idestatus.Store the workspaces of h.
type statusWorkspaces struct{ h *workspaceManagerHandler }

var _ idestatus.WorkspaceStatus = statusWorkspaces{}

func (s statusWorkspaces) Workspace(ws workspaceapi.URI) (int, string, bool) {
	for slot, w := range s.h.workspaces {
		if w != nil && w.uri.Equal(ws) {
			return slot, s.h.makeWorkspaceTabName(slot, w), true
		}
	}
	return 0, "", false
}

func (s statusWorkspaces) TabName(ws, uri workspaceapi.URI) (string, bool) {
	e := s.h.exForWorkspace(ws)
	if e == nil {
		return "", false
	}
	name, _, ok := e.comp.Browser().TabName(uri)
	return name, ok
}

// Preview previews in a view of its own a terminal, attached or not, an
// ACP chat, or a chat of an extension in statusPreviewSchemes, tab or
// not. What is shown nowhere else, a minimized task's program or the
// hidden companion terminal, is lent to the inbox. Anything else is
// borrowed from the tab or the window that shows it.
func (s statusWorkspaces) Preview(ws, uri workspaceapi.URI) (idestatus.Preview, bool) {
	e := s.h.exForWorkspace(ws)
	if e == nil {
		return idestatus.Preview{}, false
	}
	b := e.comp.Browser()
	if tab, ok := b.Tab(uri); ok {
		if p, ok := statusOwnPreview(e, uri, tab.Handler()); ok {
			return p, true
		}
		w, h := tab.ContentSize()
		return idestatus.Preview{Content: tab, Width: w, Height: h}, true
	}
	if t, ok := statusTaskOf(e, uri); ok {
		if win, ok := t.Shown(); ok {
			return statusWindowPreview(e, win)
		}
		// Minimized, the task draws its bar alone: preview its program.
		return statusLentPreview(t.Program()), true
	}
	if win, ok := statusWindowOf(e, uri); ok {
		return statusWindowPreview(e, win)
	}
	if v, ok := hiddenCompanionTerminal(e, uri); ok {
		return statusLentPreview(v), true
	}
	if info, ok := e.terminals.detached(uri); ok {
		return statusTerminalPreview(e, info), true
	}
	return statusOwnPreview(e, uri, nil)
}

// statusPreviewSchemes are the schemes of the extension resources whose
// opener honors text.PreviewQuery.
var statusPreviewSchemes = map[string]bool{"rune-agent": true}

// statusOwnPreview previews in a view of its own what reports at uri in
// e, shown in content unless it is nil, when it is a terminal, an ACP
// chat or a resource of statusPreviewSchemes.
func statusOwnPreview(e *ex, uri workspaceapi.URI, content browserapi.Handler) (idestatus.Preview, bool) {
	if v, ok := content.(vte.View); ok {
		if info, ok := e.terminals.info(v.ID()); ok {
			return statusTerminalPreview(e, info), true
		}
	}
	if e.acpChats != nil {
		if open, ok := e.acpChats.Preview(uri); ok {
			return idestatus.Preview{Open: open}, true
		}
	}
	opener, ok := e.comp.ResourceOpener(uri.Scheme())
	// A tab still waiting for its extension shows what it waits for.
	if !ok || !statusPreviewSchemes[uri.Scheme()] || e.comp.PendingTabs().Contains(uri) {
		return idestatus.Preview{}, false
	}
	u, err := url.Parse(uri.String())
	if err != nil {
		return idestatus.Preview{}, false
	}
	q := u.Query()
	q.Set(text.PreviewQuery, "")
	u.RawQuery = q.Encode()
	preview, err := workspaceapi.ParseURI(u.String())
	if err != nil {
		return idestatus.Preview{}, false
	}
	return idestatus.Preview{Open: func(width, height int) (tui.Component, func()) {
		p := openStatusResourcePreview(e, opener, preview, width, height)
		return p, p.close
	}}, true
}

// statusTerminalPreview previews the terminal info describes in a view
// of its own. The sole view of a detached terminal sizes it; any other
// view asks for room for the grid, and shows its bottom-left corner when
// given less.
func statusTerminalPreview(e *ex, info vte.Info) idestatus.Preview {
	p := idestatus.Preview{Open: func(width, height int) (tui.Component, func()) {
		v, err := e.terminals.previewOf(info.ID)
		if err != nil {
			return nil, nil
		}
		v.Resize(width, height)
		return v, func() { _ = v.Close() }
	}}
	if info.Attachments > 0 {
		p.Width, p.Height = info.Width, info.Height
	}
	return p
}

// statusLentPreview previews content, shown nowhere, by lending it to
// the inbox, which sizes it until it shows somewhere again.
func statusLentPreview(content tui.Component) idestatus.Preview {
	return idestatus.Preview{Open: func(width, height int) (tui.Component, func()) {
		content.Resize(width, height)
		return content, nil
	}}
}

// statusResourcePreview is the preview an extension opens of a resource
// for the status inbox. It shows nothing until the extension answers,
// and why the extension failed if it does.
type statusResourcePreview struct {
	width, height int
	cancel        context.CancelFunc
	h             browserapi.Handler
	failed        *component.String
	closed        bool
}

// openStatusResourcePreview asks opener for uri off the event loop.
func openStatusResourcePreview(
	e *ex, opener textapi.ResourceOpenHandler, uri workspaceapi.URI, width, height int,
) *statusResourcePreview {
	ctx, cancel := context.WithTimeout(e.bgCtx, extensionHandleWait)
	p := &statusResourcePreview{width: width, height: height, cancel: cancel}
	go debug.CapturePanicReport(func() {
		defer cancel()
		h, err := opener.OpenResource(ctx, uri)
		if err == nil && h == nil {
			err = errors.New("the extension returned no content")
		}
		if !e.sched(func() { p.opened(h, err) }) && h != nil {
			_ = h.Close()
		}
	})
	return p
}

func (p *statusResourcePreview) opened(h browserapi.Handler, err error) {
	switch {
	case p.closed:
		if h != nil {
			_ = h.Close()
		}
	case err != nil:
		failed := component.NewStringWithConfig(fmt.Sprintf("preview unavailable: %v", err),
			component.StringConfig{Alignment: component.AlignmentCentered})
		failed.Resize(p.width, p.height)
		p.failed = &failed
	default:
		h.Resize(p.width, p.height)
		p.h = h
	}
}

func (p *statusResourcePreview) Resize(width, height int) {
	p.width, p.height = width, height
	switch {
	case p.h != nil:
		p.h.Resize(width, height)
	case p.failed != nil:
		p.failed.Resize(width, height)
	}
}

func (p *statusResourcePreview) Draw(w term.Writer) {
	switch {
	case p.h != nil:
		p.h.Draw(w)
	case p.failed != nil:
		p.failed.Draw(w)
	}
}

func (p *statusResourcePreview) close() {
	p.closed = true
	p.cancel()
	if p.h != nil {
		_ = p.h.Close()
		p.h = nil
	}
}

// focusStatusSource brings in sight what reported a status at uri in
// e outside of a tab, if it can still be found.
func focusStatusSource(e *ex, uri workspaceapi.URI) error {
	if t, ok := statusTaskOf(e, uri); ok {
		if !e.tasks.FocusTask(t.Name) {
			return fmt.Errorf("focus task %q", t.Name)
		}
		return nil
	}
	if win, ok := statusWindowOf(e, uri); ok {
		e.comp.Browser().SetFocus(win)
		return nil
	}
	if _, ok := hiddenCompanionTerminal(e, uri); ok {
		// Closed some other way than toggling, the window would be taken
		// for open and closed again.
		e.companionTerminalWin = nil
		return e.toggleCompanionTerminal()
	}
	if info, ok := e.terminals.detached(uri); ok {
		return e.attachTerminalTab(info, e.invokeWindow())
	}
	if e.acpChats != nil {
		if ok, err := e.acpChats.ShowStatus(uri); ok {
			return err
		}
	}
	if opener, ok := e.comp.ResourceOpener(uri.Scheme()); ok {
		// Such as an extension's program that goes on working once its
		// tab closed.
		return e.openResourceTab(opener, uri, e.invokeWindow())
	}
	return nil
}

// statusTaskOf returns the task of e whose current run reports its
// statuses under uri.
func statusTaskOf(e *ex, uri workspaceapi.URI) (*idetask.Task, bool) {
	if e.tasks == nil {
		return nil, false
	}
	return e.tasks.StatusTask(uri)
}

// hiddenCompanionTerminal returns the companion terminal of e when it
// reports its statuses under uri while its window is closed.
func hiddenCompanionTerminal(e *ex, uri workspaceapi.URI) (vte.View, bool) {
	v := e.companionTerminal
	if v == nil || (e.companionTerminalWin != nil && !e.companionTerminalWin.Closed()) ||
		!v.URI().Equal(uri) {
		return nil, false
	}
	return v, true
}

// statusWindowPreview previews the content of win, in a view of its own
// when it is a terminal.
func statusWindowPreview(e *ex, win browser.Window) (idestatus.Preview, bool) {
	if win == nil || win.Closed() {
		return idestatus.Preview{}, false
	}
	content, err := win.Content()
	if err != nil {
		return idestatus.Preview{}, false
	}
	if v, ok := content.(vte.View); ok {
		if info, ok := e.terminals.info(v.ID()); ok {
			return statusTerminalPreview(e, info), true
		}
	}
	w, h := e.comp.Browser().ContentSize(win)
	return idestatus.Preview{Content: content, Width: w, Height: h}, true
}

// statusWindowOf returns the window of e showing what reported a status
// at uri outside of a tab: a terminal in a split, the companion
// terminal, a floating "!" command, or a window set with
// setStatusWindow, such as a prompt.
func statusWindowOf(e *ex, uri workspaceapi.URI) (browser.Window, bool) {
	b := e.comp.Browser()
	if win, ok := e.statusWindows[uri.String()]; ok && b.Owns(win) {
		return win, true
	}
	var ret browser.Window
	b.IterateWindows(func(win browser.Window) {
		if ret != nil {
			return
		}
		content, err := win.Content()
		if err != nil {
			return
		}
		if shown, ok := statusURIOf(content); ok && shown.Equal(uri) {
			ret = win
		}
	})
	return ret, ret != nil
}

// statusURIOf returns the uri the program content shows reports its
// statuses under: its own for a program that names one, that of the
// current run for a task, or else the uri of content. It returns false
// when content has no uri, or a task has not run yet.
func statusURIOf(content browserapi.Handler) (workspaceapi.URI, bool) {
	switch c := content.(type) {
	case statusReporter:
		return c.StatusURI(), true
	case interface {
		StatusURI() (workspaceapi.URI, bool)
	}:
		return c.StatusURI()
	case interface{ URI() workspaceapi.URI }:
		return c.URI(), true
	}
	return workspaceapi.URI{}, false
}

func (s statusWorkspaces) TabIcon(ws, uri workspaceapi.URI) (rune, bool) {
	e := s.h.exForWorkspace(ws)
	if e == nil {
		return 0, false
	}
	_, icon, ok := e.comp.Browser().TabIcon(uri)
	return icon, ok
}

func (s statusWorkspaces) InSight(ws, uri workspaceapi.URI) bool {
	e := s.h.exForWorkspace(ws)
	if e == nil || s.h.focusEx() != e {
		return false
	}
	if _, ok := e.comp.Browser().Tab(uri); !ok {
		return true
	}
	focused, ok := e.comp.FocusTab()
	return ok && focused.URI().Equal(uri)
}

func (s statusWorkspaces) Seen(ws, uri workspaceapi.URI) bool {
	e := s.h.exForWorkspace(ws)
	if s.h.unfocused || e == nil || s.h.focusEx() != e {
		return false
	}
	b := e.comp.Browser()
	if tab, ok := b.FocusTab(); ok && tab.URI().Equal(uri) {
		return true
	}
	// Such as a prompt, whose content tells nothing of the uri.
	if win, ok := e.statusWindows[uri.String()]; ok && b.Owns(win) {
		focused, _ := win.Focus()
		return focused
	}
	seen, ok := statusURIOf(b.FocusHandler())
	return ok && seen.Equal(uri)
}

func (s statusWorkspaces) Notify(ws workspaceapi.URI, level browserapi.NotificationLevel, msg string) string {
	e := s.h.exForWorkspace(ws)
	if e == nil {
		return ""
	}
	id, _ := e.notifications.Notify(level, "%s", msg)
	return id
}

func (s statusWorkspaces) UpdateNotification(
	ws workspaceapi.URI, id, msg string, progress, total int64,
) bool {
	e := s.h.exForWorkspace(ws)
	return e != nil && e.notifications.UpdateNotificationProgress(id, msg, progress, total) == nil
}

func (s statusWorkspaces) Changed(workspaceapi.URI) {
	s.h.refreshWorkspaceActivity()
	s.h.decorateWorkspaceBar()
}

func (s statusWorkspaces) Show(ws, uri workspaceapi.URI) {
	if err := s.h.focusStatusEntry(ws, uri); err != nil {
		_, _ = s.h.focusEx().notifications.Notify(browserapi.LevelError, "%s: %v", cmdProgramStatus, err)
	}
}

func (s statusWorkspaces) Close(ws, uri workspaceapi.URI) {
	if err := s.h.closeStatusSource(ws, uri); err != nil {
		_, _ = s.h.focusEx().notifications.Notify(browserapi.LevelError, "%s: close: %v", cmdProgramStatus, err)
	}
}

// closeStatusSource closes what reported at uri in the workspace at ws
// the way the user closes it by hand: a tab as its close icon does, a
// task as taskstop does, the companion terminal by hiding it, a
// detached terminal as terminalclose does, a window of a tile as
// tabclose does, and any other floating window, such as a "!" command
// or a prompt, by closing it. A tab or a window that shows a terminal
// ends it as endStatusTerminal does.
func (h *workspaceManagerHandler) closeStatusSource(ws, uri workspaceapi.URI) error {
	e := h.exForWorkspace(ws)
	if e == nil {
		return errors.New("workspace is gone")
	}
	b := e.comp.Browser()
	if tab, ok := b.Tab(uri); ok {
		if av, ok := tab.Handler().(*asyncVTE); ok {
			h.endStatusTerminal(e, ws, uri, av)
			return nil
		}
		if !e.tabIsDirty(tab) {
			b.RemoveTab(tab)
			return nil
		}
		// Asked over the inbox, as the tab's workspace may be out of sight.
		statusWorkspaces{h}.Confirm(fmt.Sprintf("File '%s' has changes pending to be written. "+
			"Close and discard changes?", tab.URI().Name()), func() { b.RemoveTab(tab) })
		return nil
	}
	if t, ok := statusTaskOf(e, uri); ok {
		return e.tasks.StopTask(t.Name)
	}
	if _, ok := hiddenCompanionTerminal(e, uri); ok {
		return nil
	}
	if info, ok := e.terminals.detached(uri); ok {
		closeTerminal := func() {
			if err := e.terminals.remove(info.ID); err != nil {
				_, _ = e.notifications.Notify(browserapi.LevelError, "close terminal: %v", err)
			}
		}
		// The inbox already asked before closing what reads working or
		// blocked.
		sum, _ := h.status.Status(ws, uri)
		if sum.State == programstatus.Working || sum.State == programstatus.Blocked {
			closeTerminal()
			return nil
		}
		e.terminals.liveness(info.ID, func(l vte.Liveness) {
			if warning := terminalCloseWarning(info, 0, l); warning != "" {
				statusWorkspaces{h}.Confirm(warning, closeTerminal)
				return
			}
			closeTerminal()
		})
		return nil
	}
	if e.acpChats != nil {
		if ok, err := e.acpChats.CloseStatus(uri); ok {
			return err
		}
	}
	win, ok := statusWindowOf(e, uri)
	if !ok {
		return errors.New("it is shown nowhere to close")
	}
	if av, ok := terminalViewIn(win); ok && !sameWindow(win, e.companionTerminalWin) {
		h.endStatusTerminal(e, ws, uri, av)
		return nil
	}
	if win.IsFloating() && !sameWindow(win, e.companionTerminalWin) {
		// Removing the content of a floating window would show a free tab
		// in it instead of closing it.
		return win.Close()
	}
	return e.closeWindowContent(win)
}

// endStatusTerminal closes the tab or window that shows av, the view of
// a terminal that reported at uri in the workspace at ws, and ends the
// terminal unless another view shows it: detached, it would only be
// listed again. Ending a program asks first, unless the inbox asked
// already.
func (h *workspaceManagerHandler) endStatusTerminal(e *ex, ws, uri workspaceapi.URI, av *asyncVTE) {
	info, ok := e.terminalOf(av)
	if !ok || info.Attachments > 1 {
		e.removeView(av, vteCloseAuto)
		return
	}
	// The inbox already asked before closing what reads working or
	// blocked.
	if sum, _ := h.status.Status(ws, uri); sum.State == programstatus.Working ||
		sum.State == programstatus.Blocked {
		e.removeView(av, vteCloseDelete)
		return
	}
	e.terminals.liveness(info.ID, func(l vte.Liveness) {
		warning := terminalCloseWarning(info, 1, l)
		if warning == "" {
			e.removeView(av, vteCloseDelete)
			return
		}
		statusWorkspaces{h}.Confirm(warning, func() { e.removeView(av, vteCloseDelete) })
	})
}

func (s statusWorkspaces) Confirm(message string, yes func()) {
	s.h.focusEx().comp.Prompt(message, []string{yesOpt, noOpt}, yesNoKeyCombs,
		handlerapi.FuncPromptHandler(func(i int, _ string) {
			if i == 0 {
				// The prompt is still dispatching the answer.
				s.h.scheduleNextTick(yes)
			}
		}, func() error { return nil }))
}

// exForWorkspace returns the ex of the workspace at uri, the home ex
// for the home uri, or nil.
func (h *workspaceManagerHandler) exForWorkspace(uri workspaceapi.URI) *ex {
	for _, w := range h.workspaces {
		if w != nil && w.ex != nil && w.uri.Equal(uri) {
			return w.ex
		}
	}
	if h.empty != nil && h.homeURI.Equal(uri) {
		return h.empty
	}
	return nil
}

// activeWorkspaceBarIndices returns the workspace bar indices of the
// workspaces with at least one active tab, whether or not they are in
// focus. Workspaces with a pending notification are excluded.
func (h *workspaceManagerHandler) activeWorkspaceBarIndices() []int {
	var ret []int
	for idx, slot := range h.barIdxToSlot {
		if h.workspaceShaded(slot) {
			ret = append(ret, idx)
		}
	}
	return ret
}

// refreshWorkspaceActivity runs the workspace bar's active-tab effect
// while the bar is shown and any workspace without a pending
// notification has an active tab. It must be called on the host event
// loop whenever any of these can change.
func (h *workspaceManagerHandler) refreshWorkspaceActivity() {
	if h.shadedBar == nil {
		// initTabs has not run yet; it refreshes once the bar exists.
		return
	}
	anyActive := false
	for slot := range h.workspaces {
		if h.workspaceShaded(slot) {
			anyActive = true
			break
		}
	}
	h.shadedBar.SetRunning(anyActive && h.drawBar())
}

func (h *workspaceManagerHandler) subscribeAllCommands(ex *ex) error {
	err := ex.subscribeCommands()
	if err != nil {
		return fmt.Errorf("subscribe ex commands: %w", err)
	}
	err = h.subscribeActiveWorkspaceCommands(ex)
	if err != nil {
		return fmt.Errorf("subscribe workspace commands: %w", err)
	}
	err = h.subscribeAllExternalCommands(ex)
	if err != nil {
		return fmt.Errorf("subscribe external commands: %w", err)
	}
	err = h.subscribeAllExternalREPLCommands(ex)
	if err != nil {
		return fmt.Errorf("subscribe external repl commands: %w", err)
	}
	err = ex.editorObserver.SubscribeCommand(textapi.CommandManual{
		Name: cmdMacroRecord,
		Summary: "Toggle recording all user key events into the given clipboard register. " +
			"Run `record a` to start capturing keys into register `a`, then run `record a` " +
			"again to stop recording and save the key sequence. Recorded macros share the " +
			"same register namespace as editor copy/paste, so different register IDs can hold " +
			"different macros (`record a`, `record b`, `record +`, etc.). Replay a recorded " +
			"macro by pairing this command with echo's register instruction: " +
			"`echo {register}a` reads register `a`, parses the recorded keys, and sends them " +
			"back through the IDE event loop. Echo sequences can also combine literal keys, " +
			"instructions, and registers, for example `echo i{register}a<esc>{register}b`.",
		Synopsis: "[<register>]",
	}, h.macro)
	if err != nil {
		return fmt.Errorf("subscribe macro commands: %w", err)
	}
	return nil
}

type commandAllWorkspace struct {
	man     textapi.CommandManual
	handler func(*workspaceManagerHandler, context.Context, ...string) error
}

// withoutCtx adapts a workspace command that has no use for its dispatch
// context.
func withoutCtx(
	f func(*workspaceManagerHandler, ...string) error,
) func(*workspaceManagerHandler, context.Context, ...string) error {
	return func(h *workspaceManagerHandler, _ context.Context, args ...string) error {
		return f(h, args...)
	}
}

func (h *workspaceManagerHandler) subscribeActiveWorkspaceCommands(ex *ex) (ret error) {
	workspaceActiveCommands := map[string]commandAllWorkspace{
		cmdAddWorkspace: {
			handler: withoutCtx((*workspaceManagerHandler).commandAddWorkspace),
			man: textapi.CommandManual{
				Summary: "Opens the workspace at the given URI in the current " +
					"workspace slot if it's empty, or in the next available slot if it's not. " +
					"If no scheme is present in the URI, file:// is assumed.",
				Synopsis: "[<scheme>:][//[<userinfo>@]<host>][/]<workspacepath>",
			},
		},
		cmdRenameWorkspace: {
			handler: withoutCtx((*workspaceManagerHandler).commandRenameWorkspace),
			man: textapi.CommandManual{
				Summary: "Renames the workspace tab. The tab is displayed at the " +
					"bottom of the screen when multiple workspaces are open.",
				Synopsis: "<name>",
			},
		},
		cmdCloseWorkspace: {
			handler: withoutCtx((*workspaceManagerHandler).commandCloseWorkspace),
			man: textapi.CommandManual{
				Summary: "Closes the current active workspace and switches focus " +
					"to the previous workspace.",
			},
		},
		cmdReloadWorkspace: {
			handler: withoutCtx((*workspaceManagerHandler).commandReloadWorkspace),
			man: textapi.CommandManual{
				Summary: "Reloads the current active workspace, along with all extensions.",
			},
		},
		cmdSwitchToWorkspace: {
			handler: withoutCtx((*workspaceManagerHandler).commandSwitchToWorkspace),
			man: textapi.CommandManual{
				Summary:  "Switches the current active workspace to the workspace at the given position.",
				Synopsis: "(1|2|3|4|5|6|7|8|9)",
			},
		},
		cmdNextWorkspace: {
			handler: withoutCtx((*workspaceManagerHandler).commandNextWorkspace),
			man: textapi.CommandManual{
				Summary: "Switches the current active workspace to the next open " +
					"workspace. Wraps around to the first open workspace.",
			},
		},
		cmdPreviousWorkspace: {
			handler: withoutCtx((*workspaceManagerHandler).commandPreviousWorkspace),
			man: textapi.CommandManual{
				Summary: "Switches the current active workspace to the previous open " +
					"workspace. Wraps around to the last open workspace.",
			},
		},
		cmdMoveWorkspace: {
			man: textapi.CommandManual{
				Summary: "Moves the workspace tab in focus in the given direction " +
					"within the tabs list, or to an absolute position if a number is passed.",
				Synopsis: "(right|left|1|2|3|4|5|6|7|8|9)",
			},
			handler: withoutCtx((*workspaceManagerHandler).moveWorkspace),
		},
		cmdWorkspaceReady: {
			handler: (*workspaceManagerHandler).commandWorkspaceReady,
			man: textapi.CommandManual{
				Summary: "Runs another workspace command once the most recently " +
					"issued `workspaceopen` has finished loading. If no workspace is " +
					"currently being loaded, the command is dispatched immediately " +
					"against the focused workspace. Without a command, it only " +
					"waits for the workspace, for callers that wait on commands, " +
					"such as rune --exec.",
				Synopsis: "[<command>] [<args>...]",
			},
		},
		cmdExtensionReady: {
			handler: (*workspaceManagerHandler).commandExtensionReady,
			man: textapi.CommandManual{
				Summary: "Runs another command once the extension with the given " +
					"id has finished initializing on the workspace. If a " +
					"workspaceopen is currently pending, the wait starts after " +
					"that workspace finishes installing. Without a command, it " +
					"only waits for the extension, for callers that wait on " +
					"commands, such as rune --exec.",
				Synopsis: "<extension-id> [<command>] [<args>...]",
			},
		},
		cmdProgramStatus: {
			handler: withoutCtx((*workspaceManagerHandler).commandProgramStatus),
			man: textapi.CommandManual{
				Summary: "Opens the status inbox: a floating list of every tab " +
					"whose program reported a status (OSC 7501) across all " +
					"workspaces, most pressing first: blocked on you, failed, " +
					"finished, then working. Selecting a row focuses its " +
					"workspace and tab.",
			},
		},
	}
	return h.subscribeInternalCommands(ex, workspaceActiveCommands)
}

func (h *workspaceManagerHandler) subscribeInternalCommands(
	ex *ex,
	commands map[string]commandAllWorkspace,
) (ret error) {
	for cmd, man := range commands {
		man.man.Name = cmd
		err := ex.editorObserver.SubscribeCommand(man.man, text.FuncCommandHandler(
			func(ctx context.Context, cmd textapi.Command) error {
				return man.handler(h, ctx, cmd.Args...)
			}, func(ctx context.Context, cmd textapi.Command) (
				iterator.Iterator[string], string, error,
			) {
				return h.completeCommand(ctx, cmd)
			}))
		if err != nil {
			ret = multierror.Append(ret, fmt.Errorf("subscribe command '%s': %w", cmd, err))
		}
	}
	return ret
}

// withoutHistoryFallback yields a single blank candidate when it ends
// without yielding anything, because the command prompt fills an empty
// completion with past arguments, and past scheme URIs may name
// workspaces or resources that are unreachable or never existed. A
// listing error is logged and treated as empty so it cannot trigger the
// fallback either.
func withoutHistoryFallback(it iterator.Iterator[string]) iterator.Iterator[string] {
	var yielded, done bool
	return iterator.FromFunc(func(ctx context.Context) (string, bool, error) {
		if done {
			return "", false, nil
		}
		v, ok := it.Next(ctx)
		if ok {
			yielded = true
			return v, true, nil
		}
		done = true
		if err := it.Err(); err != nil {
			if errors.Is(err, context.Canceled) {
				return "", false, err
			}
			log.Warnf("complete URIs: %v", err)
		}
		if yielded {
			return "", false, nil
		}
		return "", true, nil
	}, it.Close)
}

func (h *workspaceManagerHandler) completeCommand(
	ctx context.Context, cmd textapi.Command,
) (iterator.Iterator[string], string, error) {
	switch cmd.Name {
	case cmdAddWorkspace:
		// History first so re-opening a previously opened workspace is a
		// single pick; directory completion follows. DirsCompleter only
		// inspects the trailing token, so passing the command name as
		// args[0] (required by HistoryCompleter to strip the prefix) is
		// safe for both.
		//
		// History stores workspace paths canonically, without the partial
		// marker, so its entries are marked here: every workspaceopen
		// argument is a directory, and picking one must not stop the user
		// from descending further.
		argv := append([]string{cmd.Name}, cmd.Args...)
		if len(cmd.Args) > 0 {
			last := cmd.Args[len(cmd.Args)-1]
			if scheme, _, ok := strings.Cut(last, "://"); ok {
				if c, ok := h.workspaceOpenCompleters[scheme]; ok {
					it, newLast, err := c.Complete(ctx, argv)
					if err != nil {
						log.Warnf("complete %s workspaces: %v", scheme, err)
						return withoutHistoryFallback(iterator.Empty[string]()), "", nil
					}
					return withoutHistoryFallback(it), newLast, nil
				}
			}
		}
		return command.MultiCompleter(
			command.PartialCompleter(command.HistoryCompleter(h.commandHistory)),
			command.NonRecursiveDirsCompleter(h.empty.workspace),
		).Complete(ctx, argv)
	case cmdMoveWorkspace:
		if len(cmd.Args) <= 1 {
			options := []string{"left", "right", "1", "2",
				"3", "4", "5", "6", "7", "8", "9"}
			return iterator.FromSlice(options), "", nil
		}
		return iterator.FromSlice[string](nil), "", nil
	case cmdSwitchToWorkspace:
		var tabNames []string
		if len(cmd.Args) <= 1 {
			for i, h := range h.workspaces {
				if h == nil {
					tabNames = append(tabNames, strconv.Itoa(i+1))
					continue
				}
				pretty := strconv.Itoa(i + 1)
				name := h.uri.String()
				pretty += " " + name
				tabNames = append(tabNames, pretty)
			}
		}
		return iterator.FromSlice(tabNames), "", nil
	default:
		return iterator.FromSlice[string](nil), "", nil
	}
}

func (h *workspaceManagerHandler) subscribeAllExternalCommands(ex *ex) (ret error) {
	var cmds []externalCommand
	for _, cmd := range h.externalCommands {
		cmds = append(cmds, cmd)
	}
	return h.subscribeExternalCommands(ex, cmds...)
}

func (h *workspaceManagerHandler) subscribeExternalCommands(
	ex *ex, commands ...externalCommand,
) (ret error) {
	for _, cmd := range commands {
		err := ex.Editor().SubscribeCommand(cmd.cmd, cmd.handler)
		if err != nil {
			ret = multierror.Append(ret,
				fmt.Errorf("subscribe command '%s': %v", cmd.cmd.Name, err))
		}
	}
	return ret
}

type externalCommand struct {
	cmd     textapi.CommandManual
	handler text.CommandHandler
}

func (h *workspaceManagerHandler) subscribeAllExternalREPLCommands(ex *ex) (ret error) {
	var cmds []externalREPLCommand
	for _, cmd := range h.externalREPLCommands {
		cmds = append(cmds, cmd)
	}
	return h.subscribeExternalREPLCommands(ex, cmds...)
}

func (h *workspaceManagerHandler) subscribeExternalREPLCommands(
	ex *ex, commands ...externalREPLCommand,
) (ret error) {
	for _, cmd := range commands {
		err := ex.Editor().RegisterREPLCommand(cmd.cmd, cmd.handler)
		if err != nil {
			ret = multierror.Append(ret,
				fmt.Errorf("register repl command '%s': %v", cmd.cmd.Name, err))
		}
	}
	return ret
}

type externalREPLCommand struct {
	cmd     textapi.CommandManual
	handler textapi.REPLHandler
}

func (h *workspaceManagerHandler) registerREPLCommand(
	cmd textapi.CommandManual, handler textapi.REPLHandler,
) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, ok := h.externalREPLCommands[cmd.Name]; ok {
		return fmt.Errorf("repl command '%s' already registered", cmd.Name)
	}

	extCmd := externalREPLCommand{cmd: cmd, handler: handler}

	ret := h.subscribeExternalREPLCommands(h.empty, extCmd)
	for _, w := range h.workspaces {
		if w == nil {
			continue
		}
		if err := h.subscribeExternalREPLCommands(w.ex, extCmd); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if ret != nil {
		return ret
	}

	h.externalREPLCommands[cmd.Name] = extCmd
	return nil
}

func (h *workspaceManagerHandler) SubscribeCommandForWorkspace(
	uri workspaceapi.URI, cmd textapi.CommandManual, handler text.CommandHandler,
) error {
	extCmd := externalCommand{cmd: cmd, handler: handler}
	if uri.String() == h.homeURI.String() {
		return h.subscribeExternalCommands(h.empty, extCmd)
	}
	for _, w := range h.workspaces {
		if w == nil || w.uri.String() != uri.String() {
			continue
		}
		return h.subscribeExternalCommands(w.ex, extCmd)
	}
	return errors.New("workspace with given uri not found")
}

func (h *workspaceManagerHandler) UnsubscribeCommandForWorkspace(
	uri workspaceapi.URI, name string,
) error {
	if uri.String() == h.homeURI.String() {
		return h.empty.comp.UnsubscribeCommand(name)
	}
	for _, w := range h.workspaces {
		if w == nil || w.uri.String() != uri.String() {
			continue
		}
		return w.ex.comp.UnsubscribeCommand(name)
	}
	return errors.New("command is not registered")
}

func (h *workspaceManagerHandler) subscribeCommand(
	cmd textapi.CommandManual, handler text.CommandHandler,
) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if _, ok := h.externalCommands[cmd.Name]; ok {
		return fmt.Errorf("command '%s' already registered", cmd.Name)
	}

	extCmd := externalCommand{cmd: cmd, handler: handler}

	// subscribe in current workspaces
	ret := h.subscribeExternalCommands(h.empty, extCmd)
	for _, w := range h.workspaces {
		if w == nil {
			continue
		}
		if err := h.subscribeExternalCommands(w.ex, extCmd); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if ret != nil {
		return ret
	}

	// store for future workspaces
	h.externalCommands[cmd.Name] = extCmd
	return nil
}

type externalEvents struct {
	events  []textapi.EventType
	handler text.EventHandler
}

func (h *workspaceManagerHandler) subscribeExternalEvents(
	ex *ex, evs ...externalEvents,
) (ret error) {
	for _, cmd := range evs {
		err := ex.comp.SubscribeEvents(cmd.events, cmd.handler)
		if err != nil {
			ret = multierror.Append(ret, fmt.Errorf("subscribe events: %w", err))
		}
	}
	return ret
}

func (h *workspaceManagerHandler) subscribeAllEvents(
	cfg ideConfig, ex *ex,
) error {
	if err := h.subscribeExternalEvents(ex, h.externalEvents...); err != nil {
		return err
	}
	if cfg.editorAutoSave() && !ex.ed.IsExternal() {
		saver := autoSaverFactory(&ex.comp, ex.notifications,
			cfg.scheduleNextTick, defaultAutoSaveDelay)
		if err := ex.comp.SubscribeEvents(autoSaveEvents, saver); err != nil {
			return fmt.Errorf("subscribe autoSaver: %w", err)
		}
	}
	return nil
}

func (h *workspaceManagerHandler) SubscribeEvents(
	events []textapi.EventType, handler text.EventHandler,
) error {
	extEvt := externalEvents{events: events, handler: handler}

	// subscribe in current workspaces
	ret := h.subscribeExternalEvents(h.empty, extEvt)
	for _, w := range h.workspaces {
		if w == nil {
			continue
		}
		if err := h.subscribeExternalEvents(w.ex, extEvt); err != nil {
			ret = multierror.Append(ret, err)
		}
	}
	if ret != nil {
		return ret
	}

	// store for future workspaces
	h.externalEvents = append(h.externalEvents, extEvt)
	return nil
}

func (h *workspaceManagerHandler) UnsubscribeEvents(
	handler text.EventHandler,
) (ok bool, ret error) {
	ok, err := h.empty.comp.UnsubscribeEvents(handler)
	if err != nil {
		ret = multierror.Append(ret, err)
	}
	for _, w := range h.workspaces {
		if w == nil {
			continue
		}
		if exOk, err := w.ex.comp.UnsubscribeEvents(handler); err != nil {
			ret = multierror.Append(ret, err)
		} else if !exOk {
			ok = false
		}
	}

	// remove for future workspaces
	for i, extEvt := range h.externalEvents {
		if extEvt.handler == handler {
			h.externalEvents[i] = h.externalEvents[len(h.externalEvents)-1]
			h.externalEvents = h.externalEvents[:len(h.externalEvents)-1]
			return
		}
	}
	ok = false
	return
}

func (h *workspaceManagerHandler) exHandler(focus tui.Handler) *ex {
	if ex, ok := focus.(*ex); ok {
		return ex
	}
	if wh, ok := focus.(*workspaceHandler); ok {
		return wh.ex
	}

	panic("unknown focus handler")

}

func (h *workspaceManagerHandler) persistWorkspaceStateOnClose(hm *workspaceHandler) {
	if err := h.state.StoreWorkspaceStateForClose(
		context.Background(), hm.uri,
		exSnapshotter{ex: hm.ex, wh: hm, status: h.status}); err != nil {
		log.Warnf("persist workspace state %s: %v", hm.uri.String(), err)
	}
	if hm.historyCloser != nil {
		_ = hm.historyCloser.Close()
		hm.historyCloser = nil
	}
}

func (h *workspaceManagerHandler) Interrupt(ctx context.Context) error {
	return h.events.globalInterrupter().Interrupt(ctx)
}

// persistLastSession records the currently installed workspaces so the
// next run can offer to reopen them. It captures the session on the event
// loop, so that it does not race with the installs and closes that mutate
// h.workspaces, and asyncStorage stores it behind the loop.
func (h *workspaceManagerHandler) persistLastSession() {
	session := idehistory.Session{FocusSlot: h.focus, SavedAt: time.Now()}
	for i, w := range h.workspaces {
		if w == nil {
			continue
		}
		session.Workspaces = append(session.Workspaces,
			idehistory.SessionWorkspace{URI: w.uri, Slot: i})
	}
	if err := h.state.StoreLastSession(context.Background(), session); err != nil {
		log.Warnf("persist last session: %v", err)
	}
}

// lastSessionReopenTargets returns the previous session's workspaces
// that are neither installed nor already loading.
func (h *workspaceManagerHandler) lastSessionReopenTargets() []idehistory.SessionWorkspace {
	var targets []idehistory.SessionWorkspace
	for _, w := range h.lastSession.Workspaces {
		if _, ok := h.findInstalledSlot(w.URI); ok {
			continue
		}
		if h.isPending(w.URI) {
			continue
		}
		targets = append(targets, w)
	}
	return targets
}

// maybeReopenLastSession offers to reopen the workspaces left open by
// the previous session. It is a one-shot startup action. Reopening
// other workspaces is always an explicit choice: unlike per-workspace
// state restore, it is deliberately not covered by
// workspace.auto_restore.
func (h *workspaceManagerHandler) maybeReopenLastSession() {
	if !h.reopenPending {
		return
	}
	h.reopenPending = false
	targets := h.lastSessionReopenTargets()
	var focused workspaceapi.URI
	for _, w := range h.lastSession.Workspaces {
		if w.Slot == h.lastSession.FocusSlot {
			focused = w.URI
		}
	}
	h.lastSession = idehistory.Session{}
	if len(targets) == 0 {
		return
	}
	h.openReopenSessionPrompt(h.focusEx(), targets, focused)
}

// reopenSessionWorkspaces opens targets, and focuses the workspace focused
// in the previous session, focused, whether it is among them or open.
func (h *workspaceManagerHandler) reopenSessionWorkspaces(
	targets []idehistory.SessionWorkspace, focused workspaceapi.URI,
) {
	// The workspace opened last takes focus.
	last := slices.IndexFunc(targets, func(w idehistory.SessionWorkspace) bool {
		return w.URI.Equal(focused)
	})
	if last >= 0 {
		targets = append(slices.Delete(slices.Clone(targets), last, last+1), targets[last])
	}
	for _, w := range targets {
		slot := w.Slot
		if slot < 0 || slot >= len(h.workspaces) || !h.slotIsFree(slot) {
			slot = -1
		}
		if err := h.addWorkspace(w.URI, true, false, slot); err != nil {
			_, _ = h.notifications.current().Notify(browserapi.LevelError,
				"Failed to reopen workspace %s: %v", w.URI.String(), err)
		}
	}
	if i, ok := h.findInstalledSlot(focused); ok {
		h.backgroundPending()
		h.switchToWorkspace(i)
	}
}

func (h *workspaceManagerHandler) waitInflight() {
	h.mu.Lock()
	exes := make([]*ex, 0, len(h.workspaces))
	for _, w := range h.workspaces {
		if w == nil || w.ex == nil {
			continue
		}
		exes = append(exes, w.ex)
	}
	if h.empty != nil {
		exes = append(exes, h.empty)
	}
	h.mu.Unlock()
	for _, e := range exes {
		e.waitInflight()
	}
	h.waitAliasRuns(exes)
}

// waitAliasRuns is TEST ONLY and blocks until no ex in exes has a
// command dispatch in flight or queued, or a bound elapses. Callers must
// not hold h.mu.
func (h *workspaceManagerHandler) waitAliasRuns(exes []*ex) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		busy := false
		for _, e := range exes {
			if e.runInFlight || len(e.runQueue) > 0 {
				busy = true
				break
			}
		}
		h.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

// waitClosing is TEST ONLY and blocks until every background workspace teardown spawned
// by closeWorkspace has completed
func (h *workspaceManagerHandler) waitClosing() {
	h.closeWG.Wait()
}

func (h *workspaceManagerHandler) setReleaseManager(releaseManager release.Manager) {
	notifications := h.notifications.current()
	if h.pkgmanager == nil {
		h.pkgmanager = new(localPkgManager)
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := h.pkgmanager.pkg.Reconcile(ctx); err != nil {
				_, _ = notifications.Notify(browserapi.LevelError,
					"package manager: clean up: %v", err)
			}
		}()
	} else {
		h.pkgmanager.Close()
	}
	wm := currentWorkspaceWindowManager{root: h}
	editorMode := ""
	autoInstall := false
	if cfg, err := h.reloadConfig(); err == nil {
		editorMode = cfg.pkgEditorMode()
		autoInstall = cfg.updatesAutoInstall()
	}
	h.pkgmanager.init(notifications, releaseManager, wm,
		h.ideStorage, h.homeWorkspace, h.sixDir, h.configPath, h.frameCharSet,
		h, h, h.scheduleNextTick,
		editorMode, autoInstall, h.gitRemoteURL,
		h.trust)
}

func (h *workspaceManagerHandler) openURI(file workspaceapi.URI, focus bool) error {
	ex := h.exHandler(h.focusHandler())
	var err error
	switch {
	case focus && ex.isDirectory(file):
		err = ex.openDirectory(file)
	case focus:
		_, err = ex.editFileURI(file, ex.invokeWindow(), false)
	default:
		_, err = ex.comp.Open(file)
	}
	if err != nil {
		return err
	}
	return err
}

func (h *workspaceManagerHandler) openURIAt(uri workspaceapi.URI, line, col int) error {
	ex := h.exHandler(h.focusHandler())
	// A file:// link that names no file is reported, the way a bare path
	// is, rather than opening an empty buffer the user did not ask for.
	if uri.Scheme() == workspace.FileScheme {
		if _, err := ex.workspace.Stat(uri.Path()); err != nil {
			return fmt.Errorf("open %s: %w", uri.Path(), err)
		}
	}
	return ex.openFileAt(uri, line, col)
}

func (h *workspaceManagerHandler) openWorkspacePathAt(path string, line, col int) error {
	ex := h.exHandler(h.focusHandler())
	expanded := ex.expandPathVars(path)
	uri, err := ex.workspace.URI(expanded)
	if err != nil {
		return err
	}
	if _, err := ex.workspace.Stat(expanded); err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	return ex.openFileAt(uri, line, col)
}

func (h *workspaceManagerHandler) openFile(file string, focus bool) error {
	ex := h.exHandler(h.focusHandler())
	uri, err := ex.workspace.URI(file)
	if err != nil {
		return err
	}
	return h.openURI(uri, focus)
}

type workspaceTabManager struct {
	workspace *workspaceHandler
	parent    *workspaceManagerHandler
	tm        browser.TabManager
}

func (f *workspaceTabManager) Tab(uri workspaceapi.URI, icon rune, name string, h browserapi.Handler) (
	browserapi.Handler, error,
) {
	if f.tm == nil {
		return nil, errors.New("tab manager is not initialized")
	}
	if uri == (workspaceapi.URI{}) {
		panic("nil uri")
	}
	return f.tm.Tab(uri, icon, name, h)
}

func (f *workspaceTabManager) SetTabName(
	uri workspaceapi.URI, name string, attr term.Attributes,
) error {
	if f.tm == nil {
		return errors.New("tab manager is not initialized")
	}
	f.parent.scheduleNextTick(func() {
		_ = f.tm.SetTabName(uri, name, attr)
		f.parent.status.Refresh()
		if attr == (term.Attributes{}) {
			log.Debugf("SetTabName called on workspace tab manager %p: "+
				"empty attributes", f)
			return
		}
		// home workspace: can't set workspace tab attributes
		if f.workspace == nil {
			log.Debugf("SetTabName called on workspace tab manager %p: "+
				"home workspace", f)
			return
		}
		// set workspace tab attr as well if workspace not in focus
		if f.parent.focusHandler() != f.workspace {
			log.Debugf("SetTabName called on workspace tab manager %p: "+
				"setting bell attrs", f)
			f.workspace.bellAttr = attr
			f.parent.decorateWorkspaceBar()
			return
		}
		log.Debugf("SetTabName called on workspace tab manager %p: "+
			"workspace in focus", f)
	})
	return nil
}

func (f *workspaceTabManager) OnTabExit(uri workspaceapi.URI) bool {
	return f.tm != nil && f.tm.OnTabExit(uri)
}

// SetTabStatus satisfies browser.TabManager. It may be called from any
// goroutine: the report is applied on the next tick. A report for a
// uri that is no tab is kept for the workspace instead.
func (f *workspaceTabManager) SetTabStatus(
	uri workspaceapi.URI, report programstatus.Report,
) error {
	if f.tm == nil {
		return errors.New("tab manager is not initialized")
	}
	f.parent.scheduleNextTick(func() {
		if ws, ok := f.statusWorkspace(); ok {
			if err := f.parent.status.SetTabStatus(ws, f.tm, uri, report); err != nil {
				log.Warnf("set tab status %s: %v", uri, err)
			}
		}
	})
	return nil
}

// EndTabStatus satisfies browser.TabManager. Like SetTabStatus, it may
// be called from any goroutine and covers uris that are no tab.
func (f *workspaceTabManager) EndTabStatus(uri workspaceapi.URI) error {
	if f.tm == nil {
		return errors.New("tab manager is not initialized")
	}
	f.parent.scheduleNextTick(func() {
		if ws, ok := f.statusWorkspace(); ok {
			if err := f.parent.status.EndTabStatus(ws, f.tm, uri); err != nil {
				log.Warnf("end tab status %s: %v", uri, err)
			}
		}
	})
	return nil
}

// statusWorkspace rejects queued reports from a workspace that has
// closed, including one replaced by a new workspace at the same URI.
func (f *workspaceTabManager) statusWorkspace() (workspaceapi.URI, bool) {
	if f.workspace != nil {
		for _, w := range f.parent.workspaces {
			if w == f.workspace {
				return w.uri, true
			}
		}
		return workspaceapi.URI{}, false
	}
	return f.parent.homeURI, f.parent.empty != nil && !f.parent.empty.closed
}

// extensionBrowser is the browser.Browser extensions get. Its program
// status reports go through tm, which keeps those for a uri that is no
// tab for the status inbox: an extension's program can go on working
// once its tab closes, and the inbox opens it again. Like tm's, its
// SetTabStatus and EndTabStatus may be called from any goroutine. Its
// resources are opened by opener, the workspace's ex, whose Show opens
// a directory of the workspace in the file explorer.
type extensionBrowser struct {
	browser.Browser
	opener browser.ResourceOpener
	tm     browser.TabManager
}

func newExtensionBrowser(ex *ex) extensionBrowser {
	// The tab manager ex was created with, under its terminal aliases.
	return extensionBrowser{Browser: ex.Browser(), opener: ex, tm: ex.tabAliases.TabManager}
}

func (b extensionBrowser) SetTabStatus(uri workspaceapi.URI, report programstatus.Report) error {
	return b.tm.SetTabStatus(uri, report)
}

func (b extensionBrowser) EndTabStatus(uri workspaceapi.URI) error {
	return b.tm.EndTabStatus(uri)
}

func (b extensionBrowser) Open(uri workspaceapi.URI) (browserapi.Handler, error) {
	return b.opener.Open(uri)
}

func (b extensionBrowser) Show(uri workspaceapi.URI) error {
	return b.opener.Show(uri)
}

func (b extensionBrowser) Resource(uri workspaceapi.URI) (browserapi.Handler, bool) {
	return b.opener.Resource(uri)
}

func lspCommandsConfig(
	uri workspaceapi.URI, cfg ideConfig,
	interrupter term.Interrupter, parser syntaxapi.Parser,
	diagnosticsSource lspcmd.DiagnosticsSource,
	onLinkClick func(*url.URL) bool,
) lspcmd.Config {
	cmdcfg := lspcmd.DefaultConfig()
	cmdcfg.RootURI = uri
	cmdcfg.Parser = parser
	cmdcfg.ScheduleNextTick = cfg.scheduleNextTick
	cmdcfg.DiagnosticsSource = diagnosticsSource
	cmdcfg.Highlight.Delay = 50 * time.Millisecond
	cmdcfg.Highlight.WriteAttr = term.Attributes{Attrs: term.AttrBold | term.AttrUnderline}
	cmdcfg.Highlight.ReadAttr = term.Attributes{Attrs: term.AttrUnderline}
	cmdcfg.SignatureHelp.TriggerCharacters = []string{"(", ","}
	cmdcfg.SignatureHelp.AutoTrigger = true
	cmdcfg.Interrupter = interrupter
	cmdcfg.Hover.MarkdownConfig = markdown.DefaultConfig()
	cmdcfg.Hover.MarkdownConfig.Parser = parser
	cmdcfg.Hover.MarkdownConfig.ScheduleNextTick = cfg.scheduleNextTick
	cmdcfg.Hover.MarkdownHandlerOptions = []handlermarkdown.Option{
		handlermarkdown.WithOnLinkClick(onLinkClick),
	}
	return cmdcfg
}

// consoleIndexes returns the indexes of a workspace that the search
// console manages: those the workspace keeps.
func consoleIndexes(
	cfg ideConfig, regex *codesearch.Index, symbols *symboldb.Parser, indexedSymbols bool,
) searchconsole.Config {
	var out searchconsole.Config
	if cfg.workspaceRegexSearch() {
		out.Regex = regex
	}
	if indexedSymbols {
		out.Symbols = symbols
	}
	return out
}
