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
	"image"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"runtime"
	rtdebug "runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	petname "github.com/dustinkirkland/golang-petname"
	"github.com/ernestrc/go-multierror"
	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/blue/logging"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/schemeapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"mvdan.cc/sh/v3/syntax"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	tcomponent "unstable.build/rune/internal/component"
	fileexplorercomp "unstable.build/rune/internal/component/fileexplorer"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/component/notifications"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/debug"
	thandler "unstable.build/rune/internal/handler"
	"unstable.build/rune/internal/handler/command"
	hmarkdown "unstable.build/rune/internal/handler/markdown"
	"unstable.build/rune/internal/ide/console/ideconsole"
	"unstable.build/rune/internal/ide/console/ideconsole/workspaceshell"
	"unstable.build/rune/internal/ide/hostenv"
	"unstable.build/rune/internal/ide/ideacp/acpcmd"
	"unstable.build/rune/internal/ide/idecmd"
	"unstable.build/rune/internal/ide/idecursor"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/idetask"
	"unstable.build/rune/internal/ide/keymeta"
	"unstable.build/rune/internal/ide/plugin"
	"unstable.build/rune/internal/ide/vctrl"
	tterm "unstable.build/rune/internal/term"
	"unstable.build/rune/internal/term/programstatus"
	"unstable.build/rune/internal/term/vte"
	"unstable.build/rune/internal/term/vte/vteclient"
	"unstable.build/rune/internal/term/vte/vteregistry"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/text/cmdenv"
	"unstable.build/rune/internal/text/exoeditor"
	"unstable.build/rune/internal/text/textrpc"
	"unstable.build/rune/internal/workspace"
	"unstable.build/rune/internal/workspace/linecol"
)

const (
	commandHistoryDocumentID = "command-history:ex-command-history"
	shellHistoryDocumentID   = "shell-history:ex-shell-history"
	reissuePadding           = 10 * time.Millisecond
	fileExplorerURI          = "memory:///fexplorer"
)

var (
	errInvalidSetCursor    = errors.New("cannot set cursor on this buffer")
	errEventStreamNotReady = errors.New("event stream not ready to publish")
	errInvalidTab          = errors.New("expected exactly one argument with the position")
)

// ErrFlushPendingQuit is returned by :q and :wq when one or more
// buffers have an outstanding async save in flight. The user can
// wait for the save to complete or force the quit via :q! / :wq.
var ErrFlushPendingQuit = errors.New(
	"save in progress; wait or use :q! / :wq")

type pluginHandler interface {
	browserapi.Floating
	OnFocusChange(bool)
	Title() string
}

type macroRecorder interface {
	IsRecording() bool
	RegisterID() string
}

// nameGenerator generates names for content the user did not name.
type nameGenerator interface {
	generateName() string
}

// petnameGenerator generates random two-word names such as "brave-otter".
// Names are not guaranteed to be unique.
type petnameGenerator struct{}

func (petnameGenerator) generateName() string {
	return petname.Generate(2, "-")
}

// ex implements a tui.Handler by wrapping an editor.Component and
// providing an ex editor type of interface.
type ex struct {
	config         text.Config
	comp           text.Component
	clip           clipboard.Register
	ed             text.Editor
	editorObserver *commandRegisterObserver
	// rawArgsCommands holds the commands whose args the prompt
	// dispatches as typed; see commandAll.rawArgs.
	rawArgsCommands map[string]bool
	parser          syntaxapi.Parser
	svc             vctrl.Service
	// gitshowSeq keeps a second :gitshow popup for the same file from
	// colliding with one the user has not closed yet.
	gitshowSeq int
	// exitedTerminalSeq keeps the editors of failed terminal tabs with
	// the same title from colliding.
	exitedTerminalSeq int
	wsExecutor        *workspaceshell.Executor
	aliasExpander     *idecmd.Expander
	// executor is a forwarding proxy: long-lived consumers (the
	// CommandSubstResolver, plugin.New, the VTE) capture this value
	// once and continue to route through whatever underlying
	// schemeapi.Executor setExecutor last installed.
	executor           *currentExecutor
	extensionsExecutor *workspaceshell.Executor
	storage            storageapi.Service
	workspaceURI       workspaceapi.URI
	closed             bool
	home               bool
	// terminals keeps the workspace's terminals, which outlive the tabs
	// that show them.
	terminals      *terminalSessions
	container      *notifications.Container
	notifications  browserapi.Notifications
	emulatorConfig vte.Config
	// newEmulatorHandler opens a terminal. Tests replace it.
	newEmulatorHandler   func([]string) (vte.View, error)
	tm                   browser.TabManager
	tabAliases           *tabNameAliaser
	statusWindows        map[string]browser.Window
	newPluginHandler     func(int, ...string) (pluginHandler, error)
	workspace            workspace.Workspace
	terminal             *asyncTerminal
	tasks                *idetask.Manager
	dispatchOnPreview    map[string]previewFunc
	filepathCompleter    command.Completer
	sequencer            thandler.Sequencer
	publishEvent         func(term.Event) bool
	cancelPartialReissue func()
	ctxPartialReissue    context.Context
	reissueEvent         term.Event
	cmd                  *command.Prompt
	syncCommandPrompt    bool
	// editorPrefix is the previous key if the editor consumed it even
	// though it starts a sequence binding. A modal editor can open a
	// pending command of its own with such a key, as Helix's g menu
	// does, and the binding completes when the editor declines the next
	// key.
	editorPrefix term.KeyComb
	// promptEditor backs both the command prompt's modal edit mode
	// and the companion shell's input line. It is a required
	// dependency (see newEx) so neither consumer has to guard nil.
	promptEditor      command.Editor
	nameGen           nameGenerator
	pluginWaitTimeout time.Duration
	// stepWaitTimeout bounds how long one alias step may hold the
	// dispatch slot after claiming its waiter. Must exceed
	// pluginWaitTimeout, the budget of the only step kind that bounds
	// itself; the rest can claim and then never report at all.
	stepWaitTimeout time.Duration
	// use floating windows functionality without having to work around focus commands
	// and how to se cmd.Window correctly.
	cmdV   handler.Virtual[*browser.Component]
	cmdWin browser.Window
	// promptMouseDown latches while a mouse button is held over the
	// prompt handling path so a drag that leaves the prompt rect and
	// releases outside is not mistaken for an outside click.
	promptMouseDown  bool
	promptShader     animation
	commandPromptCfg commandPromptConfig
	// graphics draws the images of the command prompt and of the
	// notifications. It is nil until either names one.
	graphics *tcomponent.FrameGraphics
	// acpChats is the acp command, whose chats restyleChats restyles. It
	// is nil until the workspace's extensions are built.
	acpChats *acpcmd.Handler
	// renameSubscribers hear of the files the file explorer renames or
	// moves.
	renameSubscribers []fileRenameSubscriber
	// statusBars styles the status bars of the editors e opens. It is
	// nil where they are not restyled.
	statusBars *text.StatusBarStyles
	// editorModeModal records whether the editor backing this ex runs in
	// modal mode. The cheatsheet uses it to gate modal-only key tips.
	editorModeModal bool
	// editorMode is the resolved editor mode (vim, helix, standard, emacs,
	// or exo). The cheatsheet uses it to describe the active editor; unlike
	// editorModeModal it preserves the exo distinction.
	editorMode string
	// metaKey is what <meta> means in the configured bindings, which the
	// key bindings view names in its header.
	metaKey keymeta.Meta
	// editorAutoSave records whether the editor flushes buffers
	// automatically. The cheatsheet uses it to gate the manual write row.
	editorAutoSave bool
	metaOpenURL    metaOpenURLConfig
	// sponsorsURL is where :sponsors fetches the sponsor list. Empty
	// when the IDE was given none.
	sponsorsURL      string
	fullscreenID     uint64
	exit             bool
	forceExit        bool
	height           int
	width            int
	isPromptDispatch bool
	macro            macroRecorder

	companionTerminal    vte.View
	companionTerminalWin browser.Window
	companionConsole     *ideconsole.Handler
	companionConsoleURI  workspaceapi.URI

	fileExplorerWin     browser.Window
	fileExplorerTarget  browser.Window
	fileExplorerHandler *fileExplorerHandler
	// diffview opens the reviews of the workspace. It is nil until the
	// workspace is built.
	diffview *idediff.Diffview
	// loading shows what the reviews wait for.
	loading *loadingCard
	// cursorHistory records the jumps between locations of the
	// workspace. It is nil until the workspace is built.
	cursorHistory *idecursor.History
	// reloads gathers the notices of the files a checkout reloads, while
	// a review checks one out.
	reloads         *reloadBatch
	sched           func(func()) bool
	flusher         *flusher
	pendingTabs     *pendingTabOpener
	debugCommands   bool
	commandObserver commandObserver
	consoleCfg      consoleConfig
	extReady        map[string]chan extReadyJob
	// extensions are those of the workspace, whose commands a dispatch
	// waits for while they start. Nil runs none.
	extensions *extensionStartup
	bgCtx      context.Context
	bgCancel   context.CancelFunc
	// runInFlight is set while a dispatch ends off the event loop: an
	// alias run that detached, or a command waiting for an extension to
	// register it. Later dispatches queue in runQueue behind it.
	runInFlight bool
	runQueue    []queuedDispatch
	// asyncPluginLoads tracks in-flight asyncPlugin factory goroutines.
	// Test-only synchronization point.
	asyncPluginLoads sync.WaitGroup
	// defAttr holds the live theme default attributes so the grayscale
	// command-prompt dim writer resolves a ColorDefault foreground.
	defAttr term.Attributes
	// themeFocusBg is the live theme's focus background colour, which
	// focusBackground falls back to, or term.ColorDefault for none.
	themeFocusBg term.Color
}

type commandObserver interface {
	observeCommand(typed, resolved string, args []string, err error)
}

// fileRenameSubscriber is told about files renamed or moved in the
// workspace, so it can update the references to them by path. It is
// called on the event loop and must not block.
type fileRenameSubscriber interface {
	FilesRenamed(renames []semanticapi.FileRename)
}

// previewFunc is a function used to preview commands.
// The first argument returns a component to render alongside the command
// prompt and the function is used to cancel any mutable effects.
type previewFunc = func(string, ...string) (component.Responsive, func(), bool)

func newEx(
	edFactory func(exoeditor.Reloader, schemeapi.Terminal) (text.Editor, error),
	m workspace.Workspace,
	storage storageapi.Service,
	notifications *notisManager,
	uri workspaceapi.URI,
	emulatorConfig vte.Config,
	pluginBarConfig plugin.BarConfig,
	publishEvent func(term.Event) bool,
	initialVTECapacity int,
	clip clipboard.Register,
	macro macroRecorder,
	dispatchOnPreview map[string]previewFunc,
	tm browser.TabManager,
	parser syntaxapi.Parser,
	svc vctrl.Service,
	promptEditor command.Editor,
	nameGen nameGenerator,
	commandObserver commandObserver,
	debugCommands bool,
	commandPromptCfg commandPromptConfig,
	notificationsStyle notifications.Style,
	editorModeModal bool,
	editorMode string,
	metaKey keymeta.Meta,
	editorAutoSave bool,
	consoleCfg consoleConfig,
	metaOpenURL metaOpenURLConfig,
	opts ...text.Option,
) (e *ex, err error) {
	e = new(ex)
	e.svc = svc
	e.debugCommands = debugCommands
	err = e.init(edFactory, m, storage, notifications, uri,
		emulatorConfig, pluginBarConfig, publishEvent, initialVTECapacity, clip, macro,
		dispatchOnPreview, tm, parser, promptEditor, nameGen, opts...)
	if err != nil {
		// The async terminal's worker goroutine outlives a failed
		// construction otherwise: nothing will ever call Close.
		e.stopTerminal()
		return
	}
	e.commandObserver = commandObserver
	e.commandPromptCfg = commandPromptCfg
	e.container.Restyle(notificationsStyle)
	e.editorModeModal = editorModeModal
	e.editorMode = editorMode
	e.metaKey = metaKey
	e.editorAutoSave = editorAutoSave
	e.consoleCfg = consoleCfg
	e.metaOpenURL = metaOpenURL
	return
}

// init initializes this ex with the given editor and Options. tm is required.
// It returns an error if an initial filepath was given through WithFilePath option
// and the file failed to be opened.
func (e *ex) init(
	edFactory func(exoeditor.Reloader, schemeapi.Terminal) (text.Editor, error),
	m workspace.Workspace,
	storage storageapi.Service,
	notifications *notisManager,
	uri workspaceapi.URI,
	emulatorConfig vte.Config,
	pluginBarConfig plugin.BarConfig,
	publishEvent func(term.Event) bool,
	initialVTECapacity int,
	clip clipboard.Register,
	macro macroRecorder,
	dispatchOnPreview map[string]previewFunc,
	tm browser.TabManager,
	parser syntaxapi.Parser,
	promptEditor command.Editor,
	nameGen nameGenerator,
	opts ...text.Option,
) (err error) {
	if promptEditor == nil {
		panic("ide.ex requires a prompt editor")
	}
	if nameGen == nil {
		panic("ide.ex requires a name generator")
	}
	e.promptEditor = promptEditor
	e.nameGen = nameGen
	e.extReady = make(map[string]chan extReadyJob)
	e.bgCtx, e.bgCancel = context.WithCancel(context.Background())
	err = e.doInit(m, storage, notifications, uri,
		emulatorConfig, publishEvent, clip, opts...)
	if err != nil {
		return
	}
	e.parser = parser
	if e.svc == nil {
		e.svc = vctrl.NopService()
	}
	if emulatorConfig.ScheduleNextTick == nil {
		panic("ide.ex: emulatorConfig.ScheduleNextTick must not be nil")
	}
	e.sched = emulatorConfig.ScheduleNextTick
	e.loading = newLoadingCard(e.loadingCardStyle, e, e.sched)
	e.flusher = newFlusher(&e.comp, e.notifications, e.sched)
	ed, err := edFactory(e.flusher, e.terminal)
	if err != nil {
		return err
	}
	e.ed = ed
	if e.config.CommandFallbacks == nil {
		e.config.CommandFallbacks = map[string]text.FallbackPrompter{}
	}
	e.config.CommandFallbacks["agent"] = e
	e.config.CommandFallbacks["?"] = e
	e.config.OnTabIconClick = e.closeTabFromIcon
	err = e.comp.Init(ed, m, e.config)
	if err != nil {
		return
	}
	e.editorObserver = newCommandRegisterObserver(&e.comp)
	e.pendingTabs = newPendingTabOpener(e.bgCtx, &e.comp, e.notifications,
		e.sched, extensionHandleWait)
	e.editorObserver.onResourceOpener = e.pendingTabs.reopenAsync
	e.tabAliases = newTabNameAliaser(tm, e.sched)
	tabs := failedTerminalKeeper{tabNameAliaser: e.tabAliases, keep: e.keepFailedTerminalTab}
	e.tm = tabs
	e.comp.SubscribeWindow((*windowSubscriber)(e))
	sessionsCfg := terminalSessionsConfig{
		Ctx: e.bgCtx, Publisher: e.Browser(), Notifications: e.notifications,
		Terminal: e.terminal, VTE: e.emulatorConfig, ReservoirCapacity: initialVTECapacity,
	}
	var vtes vte.Host
	if peer, ok := m.Peer(); ok {
		// The peer serving the workspace owns its terminals, which
		// outlive this process: this process shows replicas of them,
		// and keeps none warm.
		vtes = vteclient.New(peer, e.Browser(), e.notifications, e.tm, vteclient.Config{
			VTE: e.emulatorConfig, Machine: uri.Host(),
		})
		sessionsCfg.ReservoirCapacity = 0
		sessionsCfg.Durable = true
	} else {
		vtes = vteregistry.New(e.Browser(), e.Browser(), e.terminal, e.executor, e.tm,
			vteregistry.Config{VTE: e.emulatorConfig})
	}
	e.terminals = newTerminalSessions(vtes, tabs, sessionsCfg)
	// Spawns can block on transport RPCs (reservoir warm-up waits,
	// NewPty/StartCommand); they run off the event loop behind a
	// placeholder so the UI stays responsive even when the workspace
	// transport is slow or wedged.
	e.newEmulatorHandler = func(cmdAndArgs []string) (vte.View, error) {
		return e.terminals.open(cmdAndArgs), nil
	}
	pluginOpts := []plugin.Option{
		plugin.WithVTEConfig(e.emulatorConfig),
		plugin.WithFrame(e.config.Frame),
		plugin.WithFrameCharSet(e.config.FocusFrameCharSet),
		plugin.WithFrameAttr(e.config.FocusFrameAttr),
		plugin.WithBarConfig(pluginBarConfig),
		plugin.WithCommandExpander(cmdenv.NewCommandSubstResolver(
			e.executor, e.config.EnvSource)),
	}
	// "!" plugins float with a window bar that shows the command as
	// its title, so drop the command from the plugin's own bar. Task
	// windows keep it: they can be tiled, where there is no bar.
	e.newPluginHandler = func(width int, args ...string) (pluginHandler, error) {
		floatPluginOpts := pluginOpts
		if e.config.WindowManagerConfig.Frame &&
			e.config.WindowManagerConfig.WindowBar {
			floatPluginOpts = append(slices.Clip(pluginOpts),
				plugin.WithoutBarCommand())
		}
		h, err := plugin.New(e.Browser(), e.Browser(), e.executor, e.terminal,
			e.tm, args, width, floatPluginOpts...)
		if err != nil {
			// An explicit nil keeps the interface nil-comparable for
			// the caller (a typed nil *plugin.Handler would not be).
			return nil, err
		}
		return h, nil
	}
	e.dispatchOnPreview = dispatchOnPreview
	e.macro = macro
	e.filepathCompleter = command.FilePathCompleter(e.workspace)
	e.tasks = idetask.NewManager(&e.comp, tm, m, e.terminal,
		emulatorConfig.ScheduleNextTick, pluginOpts...)
	e.tasks.SetFrameAttr(e.config.FrameAttr)
	e.tasks.SetFocusFrameAttr(e.config.FocusFrameAttr)
	e.comp.SubscribeWindow(e.tasks)
	return
}

func (e *ex) subscribeCommands() error {
	var ret error
	subscribe := func(name string, man commandAll) {
		man.man.Name = name
		err := e.editorObserver.SubscribeCommand(man.man, text.FuncCommandHandler(
			func(ctx context.Context, cmd textapi.Command) error {
				return man.handler(e, ctx, cmd.Args...)
			}, func(ctx context.Context, cmd textapi.Command) (
				iterator.Iterator[string], string, error,
			) {
				if man.completer == nil {
					return iterator.FromSlice[string](nil), "", nil
				}
				return man.completer(e, ctx, cmd)
			}))
		if err != nil {
			ret = multierror.Append(ret, fmt.Errorf("subscribe command: %w", err))
		}
	}
	for name, man := range exCommands {
		subscribe(name, man)
	}
	if e.debugCommands {
		for name, man := range exDebugCommands {
			subscribe(name, man)
		}
	}
	return ret
}

func (e *ex) setExecutor(
	exe schemeapi.Executor,
	wsExec *workspaceshell.Executor,
	extExec *workspaceshell.Executor,
) {
	e.executor.set(exe)
	e.wsExecutor = wsExec
	e.extensionsExecutor = extExec
	e.terminals.resetReservoir()
}

func (e *ex) completeReadFile(
	ctx context.Context, args []string,
) (iterator.Iterator[string], string, error) {
	// `:readfile` auto-completion works the same as the `:edit` command.
	return e.filepathCompleter.Complete(ctx, args)
}

func (e *ex) completeFileURI(
	ctx context.Context, args []string,
) (iterator.Iterator[string], string, error) {
	if len(args) == 0 {
		return e.filepathCompleter.Complete(ctx, args)
	}
	prefix := command.DispatchedArg(ctx, command.UnquoteToken(args[len(args)-1]))
	scheme, _, ok := strings.Cut(prefix, "://")
	opener, registered := e.comp.ResourceOpener(scheme)
	if !ok || !registered {
		return e.filepathCompleter.Complete(ctx, args)
	}
	it, err := opener.CompleteResource(ctx, prefix)
	if err != nil {
		// the command prompt swallows a completer error and offers history instead.
		// this does the same but ensures no history is displayed.
		e.log(log.WarnLevel, "complete %s: %v", prefix, err)
		it = iterator.Empty[string]()
	}
	return withoutHistoryFallback(iterator.Map(it, command.QuoteCandidate)), "", nil
}

func (e *ex) log(level log.Level, msg string, args ...any) {
	if !log.IsLevelEnabled(level) {
		return
	}
	log.WithField(logging.KeyClass, "ide.ex").Logf(level, msg, args...)
}

func (e *ex) Interrupt(ctx context.Context) error {
	payload, _ := term.PayloadFromContext(ctx)
	ev := term.Event{Type: term.EventInterrupt, Raw: payload, Context: ctx}
	if !e.publishEvent(ev) {
		return errEventStreamNotReady
	}
	return nil
}

func (e *ex) doInit(
	m workspace.Workspace,
	storage storageapi.Service,
	n *notisManager,
	uri workspaceapi.URI,
	emulatorConfig vte.Config,
	publishEvent func(term.Event) bool,
	clip clipboard.Register,
	opts ...text.Option,
) (err error) {
	e.executor = &currentExecutor{}
	e.executor.set(m)
	e.pluginWaitTimeout = 60 * time.Second
	e.stepWaitTimeout = e.pluginWaitTimeout + 30*time.Second
	e.clip = clip
	e.workspace = m
	e.storage = storage
	notiCfg := n.cfg
	notiCfg.Graphics = e.frameGraphics
	e.container = notifications.New(&e.comp, notiCfg)
	e.notifications = n.new(uri, e.container)
	e.terminal = newAsyncTerminal(m, e.notifications)
	e.publishEvent = publishEvent
	e.workspaceURI = uri
	// A t=f, t=t or t=s graphics transmission names a file on the
	// machine the terminal's command runs on, which is this workspace.
	emulatorConfig.FileSystem = m
	if uri.Scheme() == workspace.FileScheme {
		// The command inherits this process's environment, TMPDIR
		// included; a remote machine's is unknown.
		emulatorConfig.TempDir = os.TempDir()
	}
	e.emulatorConfig = emulatorConfig

	e.config = text.DefaultConfig()

	opts = append(opts, text.WithNotifications(e.notifications),
		text.WithOnLinkClick(e.onLinkClick),
		text.WithOpenURL(e.openURL))
	for _, o := range opts {
		o(&e.config)
	}
	if e.config.ScheduleNextTick == nil {
		e.config.ScheduleNextTick = emulatorConfig.ScheduleNextTick
	}

	seqInterests := make([]thandler.Sequence, 0,
		len(e.config.CommandSequenceBindings))
	for seq := range e.config.CommandSequenceBindings {
		seqInterests = append(seqInterests, seq)
	}
	e.sequencer.Init(seqInterests, e.config.SequencerTimeout)

	e.cleanPartialReissueState()
	cmdBrowserCfg := e.config.Config
	cmdBrowserCfg.WindowManagerConfig = e.promptWindowManager(cmdBrowserCfg.WindowManagerConfig)
	if cmdBrowserCfg.WindowManagerConfig.Frame {
		wmOriginY := 2
		if cmdBrowserCfg.TabBarHeight != 0 {
			wmOriginY = cmdBrowserCfg.TabBarHeight - 1
		}
		cmdBrowserCfg.WindowManagerConfig.Frame = false
		// The prompt draws its frame itself, over what is under it.
		cmdBrowserCfg.WindowManagerConfig.FloatingOwnBorder = true
		cmdBrowserCfg.TabBarHeight = wmOriginY
	}
	e.cmdV.C = browser.NewComponent(cmdBrowserCfg)
	e.rawArgsCommands = make(map[string]bool)
	var rawArgs []string
	tables := []map[string]commandAll{exCommands}
	if e.debugCommands {
		tables = append(tables, exDebugCommands)
	}
	for _, table := range tables {
		for name, man := range table {
			if man.rawArgs {
				e.rawArgsCommands[name] = true
				rawArgs = append(rawArgs, name)
			}
		}
	}
	e.aliasExpander = idecmd.NewExpander(
		e.config.CommandAliases, e.comp.DispatchEnv(), rawArgs,
	)
	return
}

func (e *ex) Wait() {
	if e.cmd != nil {
		e.cmd.Wait()
	}
}

// Complete satisfies command.Completer for command.Handler.
func (e *ex) Complete(ctx context.Context, args []string) (
	iterator.Iterator[string], string, error,
) {
	if len(args) == 0 {
		return nil, "", errors.New("missing command")
	}
	uri, h, ok := e.handlerInFocus()
	scmd := textapi.Command{
		Name:     args[0],
		Args:     args[1:],
		Resource: h,
		URI:      uri,
		Window:   e.invokeWindow(),
	}
	if ok {
		scmd.Cursor.Content = h.CursorAtScroll()
		scmd.Cursor.Window, _, _ = h.Cursor()
	} else {
		// completing needs no location: a command left without a file
		// completes as it would with no file open
		_ = e.locateCommand(&scmd)
	}
	it, newArg, err := e.completeCommand(ctx, scmd)
	if err != nil {
		e.setError(fmt.Errorf("complete command: %v", err))
	}
	return it, newArg, err
}

// completeCommand resolves alias completers before falling through to
// the text component's command-subscriber completion. Aliases used to
// live inside text.Component; now they're owned by ide.
func (e *ex) completeCommand(
	ctx context.Context, cmd textapi.Command,
) (iterator.Iterator[string], string, error) {
	if alias, ok := e.aliasExpander.ResolveAlias(cmd.Name); ok {
		if len(alias.Completers) == 0 {
			return iterator.FromSlice[string](nil), "", nil
		}
		argv := append([]string{cmd.Name}, cmd.Args...)
		if len(alias.Completers) == 1 {
			factory := alias.Completers[0]
			if factory == nil {
				return iterator.FromSlice[string](nil), "", nil
			}
			return factory(&e.comp).Complete(ctx, argv)
		}
		completers := make([]command.Completer, 0, len(alias.Completers))
		for _, factory := range alias.Completers {
			if factory == nil {
				continue
			}
			completers = append(completers, factory(&e.comp))
		}
		return command.MultiCompleter(completers...).Complete(ctx, argv)
	}
	return e.comp.CompleteCommand(ctx, cmd)
}

// Dispatch satisfies command.Dispatcher for command.Handler.
func (e *ex) Dispatch(command string, args ...string) bool {
	e.isPromptDispatch = true
	quit, err := e.runCommand(command, args)
	if err != nil {
		e.setError(err)
	}
	e.isPromptDispatch = false
	return quit
}

// Preview satisfies command.Dispatcher for command.Handler.
func (e *ex) Preview(command string, args ...string) (component.Responsive, func(), bool) {
	if e.dispatchOnPreview == nil {
		return nil, nil, false
	}
	do, ok := e.dispatchOnPreview[command]
	if !ok {
		return nil, nil, false
	}
	return do(command, args...)
}

func (e *ex) handlerInFocus() (workspaceapi.URI, text.Handler, bool) {
	content, _ := e.invokeWindow().Content()
	t, ok := content.(*browser.Tab)
	if !ok {
		return workspaceapi.URI{}, nil, false
	}
	ret, ok := t.Handler().(text.Handler)
	if !ok {
		return t.URI(), nil, false
	}
	return t.URI(), ret, true
}

// locateCommand aims cmd at the file and the position under the cursor
// of the handler.Locator in focus, if any, and returns why it has none.
// The command keeps no Resource, since no editor holds the file.
func (e *ex) locateCommand(cmd *textapi.Command) error {
	loc, ok := e.comp.FocusLocation()
	if !ok {
		return nil
	}
	if loc.URI == (workspaceapi.URI{}) {
		cmd.URI = workspaceapi.URI{}
		if loc.Reason == "" {
			return errors.New("no file under the cursor")
		}
		return errors.New(loc.Reason)
	}
	cmd.URI = loc.URI
	cmd.Cursor.Content = loc.Position
	if t, ok := e.comp.Browser().FocusTab(); ok {
		cmd.Cursor.Window, _, _ = t.Cursor()
	}
	return nil
}

// focusTab returns the focused tab (and its URI) for use with the
// async FlushTab/ReloadTab/OverwriteTab APIs. Unlike handlerInFocus,
// it does not unwrap the tab's inner text.Handler — those APIs need
// the *browser.Tab so they can locate its FlusherCloser.
func (e *ex) focusTab() (workspaceapi.URI, browserapi.Handler, bool) {
	content, _ := e.invokeWindow().Content()
	t, ok := content.(*browser.Tab)
	if !ok {
		return workspaceapi.URI{}, nil, false
	}
	return t.URI(), t, true
}

func (e *ex) moveFocusCursor(line int) error {
	_, h, ok := e.handlerInFocus()
	if !ok {
		return errInvalidSetCursor
	}
	// silently correct invalid line numbers
	// NOTE: this won't work if we implement +/- relative
	// line go to i.e. :+1, :-20
	if line < 0 {
		line = 0
	}
	ok = h.SetCursorAtScroll(term.Coordinates{Y: line})
	if !ok {
		return errors.New("could not set cursor to position")
	}
	return nil
}

func (e *ex) tabrename(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("expected at least one argument with new tab name")
	}

	win := e.invokeWindow()
	if win == e.companionTerminalWin {
		return errors.New("cannot rename companion terminal")
	}
	content, _ := win.Content()
	t, ok := content.(*browser.Tab)
	if !ok {
		return errors.New("cannot rename non tab")
	}
	var attrs term.Attributes
	if len(args) > 1 {
		attrs.Fg = term.GetColor(args[1])
		if len(args) > 2 {
			attrs.Bg = term.GetColor(args[2])
		}
	}
	return e.Browser().SetTabName(t.URI(), args[0], attrs)
}

func (e *ex) tabprevious(_ context.Context, args ...string) error {
	b := e.comp.Browser()
	if e.invokeWindow() == e.companionTerminalWin {
		return e.toggleCompanionTerminal()
	}
	if e.fileExplorerWin != nil && e.invokeWindow() == e.fileExplorerWin {
		return nil
	}
	b.PreviousTab(e.invokeWindow())
	return nil
}

func (e *ex) tabnext(_ context.Context, args ...string) error {
	b := e.comp.Browser()
	if e.invokeWindow() == e.companionTerminalWin {
		return e.toggleCompanionTerminal()
	}
	if e.fileExplorerWin != nil && e.invokeWindow() == e.fileExplorerWin {
		return nil
	}
	b.NextTab(e.invokeWindow())
	return nil
}

func (e *ex) tabfocus(_ context.Context, args ...string) error {
	if len(args) < 1 {
		return errInvalidTab
	}
	if e.fileExplorerWin != nil && e.invokeWindow() == e.fileExplorerWin {
		return nil
	}
	idxStr := args[0]
	idx, err := strconv.Atoi(idxStr)
	if err != nil {
		return errInvalidTab
	}
	if idx == 0 {
		return errors.New("the first tab is 1")
	}
	b := e.comp.Browser()
	tabs := b.Tabs()
	if idx-1 >= 0 && idx-1 < len(tabs) {
		if win, ok := tabs[idx-1].Window(); ok {
			if win != e.invokeWindow() {
				b.SetFocus(win)
			}
			return nil
		}
	}
	b.SetContentToTab(e.invokeWindow(), idx-1)
	return nil
}

func (e *ex) tabclose(_ context.Context, args ...string) error {
	return e.closeWindowContent(e.invokeWindow())
}

// closeWindowContent closes what win shows as tabclose closes what the
// focused window shows: it hides the companion terminal and the file
// explorer, asks whether to detach or terminate a terminal running a
// program, and asks before discarding changes pending to be written.
func (e *ex) closeWindowContent(win browser.Window) error {
	b := e.comp.Browser()
	if sameWindow(win, e.companionTerminalWin) {
		return e.toggleCompanionTerminal()
	}
	if sameWindow(win, e.fileExplorerWin) {
		e.closeFileExplorerWindow()
		return nil
	}
	if av, ok := terminalViewIn(win); ok {
		e.closeTerminalViews([]*asyncVTE{av})
		return nil
	}
	content, err := win.Content()
	if err != nil {
		return fmt.Errorf("get window content: %w", err)
	}
	tab, isTab := content.(*browser.Tab)
	if !isTab && win.IsFloating() {
		// Content that is not a tab is closed once swapped out, so it lives
		// only in this window: close the window rather than fill a floating
		// window with a free tab.
		return win.Close()
	}
	if isTab && e.tabIsDirty(tab) {
		e.openCloseDirtyTabsPrompt(
			fmt.Sprintf("File '%s' has changes pending to be written. "+
				"Close and discard changes?", tab.URI().Name()),
			func() error {
				b.RemoveWindowContent(win)
				return nil
			},
		)
		return nil
	}
	// on focus dispatch to vte.Handler via Close
	b.RemoveWindowContent(win)
	return nil
}

// sameWindow reports whether a and b are the same open window. Windows
// are values handed out anew by each lookup, so they are told apart by
// id.
func sameWindow(a, b browser.Window) bool {
	return a != nil && b != nil && !b.Closed() && a.WindowID() == b.WindowID()
}

// closeTabFromIcon closes tab like tabclose closes the one in focus,
// asking first when it has changes pending to be written or shows a
// terminal running a program.
func (e *ex) closeTabFromIcon(tab *browser.Tab) {
	b := e.comp.Browser()
	if av, ok := tab.Handler().(*asyncVTE); ok {
		e.closeTerminalViews([]*asyncVTE{av})
		return
	}
	if e.tabIsDirty(tab) {
		e.openCloseDirtyTabsPrompt(
			fmt.Sprintf("File '%s' has changes pending to be written. "+
				"Close and discard changes?", tab.URI().Name()),
			func() error {
				b.RemoveTab(tab)
				return nil
			},
		)
		return
	}
	b.RemoveTab(tab)
}

func (e *ex) tabcloseall(_ context.Context, args ...string) error {
	dirty := e.dirtyTabCount(e.comp.Tabs())
	if dirty > 0 {
		e.openCloseDirtyTabsPrompt(
			fmt.Sprintf("There are %d tabs with changes pending to be written. "+
				"Close and discard changes?", dirty),
			func() error {
				e.closeTabs(e.comp.Tabs())
				return nil
			},
		)
		return nil
	}
	e.closeTabs(e.comp.Tabs())
	return nil
}

func (e *ex) tabcloseinactive(_ context.Context, args ...string) error {
	inactive := e.inactiveTabs()
	if len(inactive) == 0 {
		return errors.New("no inactive tabs left")
	}
	dirty := e.dirtyTabCount(inactive)
	if dirty > 0 {
		e.openCloseDirtyTabsPrompt(
			fmt.Sprintf("There are %d inactive tabs with changes pending to be written. "+
				"Close and discard changes?", dirty),
			func() error {
				e.closeTabs(e.inactiveTabs())
				return nil
			},
		)
		return nil
	}
	e.closeTabs(inactive)
	return nil
}

// closeTabs closes tabs as tabclose closes one: the tab of a terminal
// that may be running a program stays until the user detaches or
// terminates the terminal, and every other tab closes at once.
func (e *ex) closeTabs(tabs []*browser.Tab) {
	b := e.comp.Browser()
	var views []*asyncVTE
	for _, tab := range tabs {
		if av, ok := tab.Handler().(*asyncVTE); ok {
			views = append(views, av)
			continue
		}
		b.RemoveTab(tab)
	}
	e.closeTerminalViews(views)
}

func (e *ex) tabIsDirty(tab *browser.Tab) bool {
	dirty, ok := e.comp.IsDirty(tab.URI())
	return ok && dirty
}

func (e *ex) dirtyTabCount(tabs []*browser.Tab) int {
	var dirty int
	for _, tab := range tabs {
		if e.tabIsDirty(tab) {
			dirty++
		}
	}
	return dirty
}

func (e *ex) inactiveTabs() []*browser.Tab {
	var inactive []*browser.Tab
	for _, tab := range e.comp.Tabs() {
		if _, ok := tab.Window(); ok {
			continue
		}
		inactive = append(inactive, tab)
	}
	return inactive
}

func (e *ex) closeFocusWindow(_ context.Context, args ...string) error {
	win := e.invokeWindow()
	if win == e.companionTerminalWin {
		return e.toggleCompanionTerminal()
	}
	// on focus dispatch to vte.Handler via Close
	// closing the last tiled window is a no-op so the command is idempotent.
	if err := win.Close(); err != nil && !isNothingToCloseErr(err) {
		return err
	}
	return nil
}

func (e *ex) windowcloseall(_ context.Context, args ...string) error {
	// closing when there are no other windows is a no-op so the command is
	// idempotent.
	if err := e.comp.Browser().CloseOtherWindows(e.invokeWindow()); err != nil &&
		!isNothingToCloseErr(err) {
		return err
	}
	return nil
}

func isNothingToCloseErr(err error) bool {
	switch err.Error() {
	case "cannot close last tiled window", "no windows to close":
		return true
	default:
		return false
	}
}

func (e *ex) flushCloseIgnoreNonFlushed(_ context.Context, args ...string) error {
	if h, ok := e.fileExplorerHandlerInFocus(); ok {
		return h.forceFlush()
	}
	if e.comp.FlushContent(e.invokeWindow()) {
		return nil
	}
	// :writeforcequit! — exit immediately and let any in-flight or
	// newly-started saves complete in the background.
	e.forceExit = true
	e.exit = true
	uri, t, ok := e.focusTab()
	if !ok {
		return nil
	}
	_ = e.flusher.forceFlush(uri, t, nil)
	return nil
}

func (e *ex) flushClose(_ context.Context, args ...string) error {
	if h, ok := e.fileExplorerHandlerInFocus(); ok {
		return h.flush()
	}
	if e.comp.FlushContent(e.invokeWindow()) {
		return nil
	}
	uri, t, ok := e.focusTab()
	if !ok {
		// nothing to flush; behave like :q
		e.forceExit = false
		e.exit = true
		return nil
	}
	// :wq — start an async flush; on success, request exit.
	return e.flusher.flushAndThen(uri, t, false /* force */, func() {
		e.forceExit = false
		e.exit = true
	}, nil)
}

func (e *ex) flush(ctx context.Context, _ ...string) error {
	if h, ok := e.fileExplorerHandlerInFocus(); ok {
		return h.flush()
	}
	if e.comp.FlushContent(e.invokeWindow()) {
		return nil
	}
	uri, t, ok := e.focusTab()
	if !ok {
		return textapi.ErrInvalidSave
	}
	return e.flusher.flush(uri, t, resultWaiter(ctx))
}

func (e *ex) forceFlush(ctx context.Context, _ ...string) error {
	if h, ok := e.fileExplorerHandlerInFocus(); ok {
		return h.forceFlush()
	}
	if e.comp.FlushContent(e.invokeWindow()) {
		return nil
	}
	uri, t, ok := e.focusTab()
	if !ok {
		return textapi.ErrInvalidSave
	}
	return e.flusher.forceFlush(uri, t, resultWaiter(ctx))
}

func (e *ex) flushAll(ctx context.Context, _ ...string) error {
	return e.saveAll(ctx, e.flusher.flush)
}

func (e *ex) forceFlushAll(ctx context.Context, _ ...string) error {
	return e.saveAll(ctx, e.flusher.forceFlush)
}

// saveAll saves every tab with save. A caller that waits for the result
// gets it once every save that started has finished, joined with the
// errors of those that did not start.
func (e *ex) saveAll(
	ctx context.Context,
	save func(workspaceapi.URI, browserapi.Handler, *textrpc.Waiter) error,
) error {
	w := resultWaiter(ctx)
	var errs error
	var started []*textrpc.Waiter
	for _, t := range e.comp.Tabs() {
		var tw *textrpc.Waiter
		if w != nil {
			tw = &textrpc.Waiter{Ch: make(chan error, 1)}
		}
		if err := save(t.URI(), t, tw); err != nil {
			errs = multierror.Append(errs, err)
		} else if tw != nil {
			started = append(started, tw)
		}
	}
	if len(started) == 0 {
		return errs
	}
	w.Claimed = true
	go debug.CapturePanicReport(func() {
		for _, tw := range started {
			if err := <-tw.Ch; err != nil {
				errs = multierror.Append(errs, err)
			}
		}
		w.Ch <- errs
	})
	return nil
}

func (e *ex) forcequit(_ context.Context, args ...string) error {
	e.forceExit = true
	e.exit = true
	return nil
}
func (e *ex) quit(_ context.Context, args ...string) error {
	if e.flusher.inFlightCount() > 0 {
		return ErrFlushPendingQuit
	}
	e.forceExit = false
	e.exit = true
	return nil
}

func (e *ex) waitInflight() {
	e.waitAsyncVTELoads()
	e.comp.WaitStreamingLoads()
	e.flusher.wait()
	if e.tasks != nil {
		e.tasks.WaitInflight()
	}
}

// waitAsyncVTELoads blocks until every in-flight asyncVTE and
// asyncPlugin factory goroutine has delivered its result to the
// scheduler. Test-only synchronization point, mirroring
// text.Component.WaitStreamingLoads.
func (e *ex) waitAsyncVTELoads() {
	e.asyncPluginLoads.Wait()
	e.terminals.wait()
}

func (e *ex) dispatchCommand(cmd string, args ...string) (err error) {
	return e.dispatchCommandCtx(context.Background(), cmd, args...)
}

// dispatchCommandCtx is dispatchCommand with a caller-supplied base
// context, letting the caller thread values (e.g. a textrpc.Waiter) down
// to the leaf command handler so it can observe asynchronous completion.
func (e *ex) dispatchCommandCtx(
	ctx context.Context, cmd string, args ...string,
) (err error) {
	return e.dispatchSerialized(ctx, func(ctx context.Context) error {
		return e.dispatchResolved(ctx, cmd, args...)
	})
}

// dispatchSerialized runs dispatch unless an earlier dispatch is still in
// flight, in which case dispatch queues and the returned error is nil. A
// Waiter on ctx is claimed in that case and receives the result instead.
func (e *ex) dispatchSerialized(
	ctx context.Context, dispatch func(context.Context) error,
) error {
	if e.runInFlight {
		var w *textrpc.Waiter
		if cw, ok := textrpc.WaiterFromContext(ctx); ok {
			cw.Claimed = true
			w = cw
		}
		e.runQueue = append(e.runQueue, queuedDispatch{
			ctx: ctx, dispatch: dispatch, waiter: w,
		})
		return nil
	}
	return dispatch(ctx)
}

// drainRunQueue dispatches queued commands in arrival order until the
// queue empties or one of them takes the dispatch slot in turn. It runs
// once the dispatch in flight ended, off the keystroke that started it.
func (e *ex) drainRunQueue() {
	for !e.runInFlight && len(e.runQueue) > 0 {
		q := e.runQueue[0]
		e.runQueue = e.runQueue[1:]
		e.dispatchQueued(q)
	}
	if e.exit && e.publishEvent != nil {
		// Handle already returned for the keystroke that asked to quit,
		// so nothing would observe e.exit without a new event.
		e.publishEvent(term.Event{Type: term.EventNone})
	}
}

// dispatchQueued runs a deferred command and delivers its result to the
// waiter the caller was promised, as a notification when there is none.
func (e *ex) dispatchQueued(q queuedDispatch) {
	ctx := q.ctx
	inner := &textrpc.Waiter{Ch: make(chan error, 1)}
	if q.waiter != nil {
		// Shadowed so the handler cannot report on q.waiter directly:
		// the result must be delivered exactly once, from here.
		ctx = textrpc.ContextWithWaiter(ctx, inner)
	}
	err := q.dispatch(ctx)
	if q.waiter == nil {
		if err != nil {
			e.setError(err)
		}
		return
	}
	if err != nil || !inner.Claimed {
		q.waiter.Ch <- err
		return
	}
	go debug.CapturePanicReport(func() {
		select {
		case res := <-inner.Ch:
			q.waiter.Ch <- res
		case <-e.bgCtx.Done():
		}
	})
}

// dispatchResolved expands cmd and dispatches it, bypassing the
// serialisation dispatchCommandCtx applies. A command no handler serves
// that the extensions of the workspace may yet register waits for them.
func (e *ex) dispatchResolved(
	ctx context.Context, cmd string, args ...string,
) (err error) {
	if e.awaitsCommand(cmd) {
		e.awaitCommand(ctx, cmd, args)
		return nil
	}
	return e.dispatchNow(ctx, cmd, args...)
}

// dispatchNow expands cmd and dispatches it to whatever serves it now.
func (e *ex) dispatchNow(
	ctx context.Context, cmd string, args ...string,
) (err error) {
	scmd, ok := e.focusCommand(cmd, args)
	if !ok {
		if lerr := e.locateCommand(&scmd); lerr != nil {
			ctx = text.WithLocationError(ctx, lerr)
		}
	}
	target, isAlias := e.aliasExpander.ResolveAlias(cmd)
	if cmd == "!" || cmd == "!!" {
		ctx = cmdenv.WithCommandSubstitution(ctx)
	}
	if isAlias && idecmd.ChainFromContext(ctx) == nil {
		ctx = idecmd.WithChain(ctx, cmd, idecmd.NewChain())
	}
	var handled bool
	if isAlias {
		it, xerr := e.aliasExpander.Expand(ctx, scmd)
		if xerr != nil {
			return xerr
		}
		handled, err = e.runAlias(ctx, cmd, it)
	} else {
		handled, err = e.dispatchLeaf(ctx, cmd, scmd)
	}
	if err != nil {
		return err
	}
	if handled {
		return nil
	}
	if !ok {
		return fmt.Errorf("unknown command or command alias %q", cmd)
	}
	return fmt.Errorf("%s is aliased to an unknown command %v", cmd, target.Commands)
}

// awaitsCommand reports whether cmd is one the extensions of the
// workspace may yet register as they start: no handler or alias serves
// it, and it is not the command of an extension that is not installed,
// whose fallback offers to install it at once.
func (e *ex) awaitsCommand(cmd string) bool {
	if !e.extensions.starting() || e.comp.HasCommand(cmd) {
		return false
	}
	if _, isAlias := e.aliasExpander.ResolveAlias(cmd); isAlias {
		return false
	}
	if p, ok := commandProvider(cmd); ok {
		return e.extensions.installed(p.id)
	}
	return true
}

// awaitCommand dispatches cmd once an extension registered it, or once
// the extensions of the workspace started without registering it, when
// it fails as it would have at once. It holds the dispatch slot
// meanwhile, for the commands after it to keep their order, and reports
// on the waiter of ctx as a dispatch that queued does.
func (e *ex) awaitCommand(ctx context.Context, cmd string, args []string) {
	var w *textrpc.Waiter
	if cw, ok := textrpc.WaiterFromContext(ctx); ok {
		cw.Claimed = true
		w = cw
	}
	e.runInFlight = true
	e.afterCommand(cmd, func() {
		e.runInFlight = false
		e.dispatchQueued(queuedDispatch{ctx: ctx, waiter: w, dispatch: func(ctx context.Context) error {
			return e.dispatchNow(ctx, cmd, args...)
		}})
		e.drainRunQueue()
	})
}

// afterCommand runs f on the event loop once an extension registered
// cmd, or once the extensions of the workspace started without
// registering it. f does not run if e closes first.
func (e *ex) afterCommand(cmd string, f func()) {
	go debug.CapturePanicReport(func() {
		e.extensions.waitCommand(e.bgCtx, e.editorObserver, cmd)
		if e.bgCtx.Err() != nil {
			return
		}
		e.sched(func() {
			if !e.closed {
				f()
			}
		})
	})
}

// focusCommand returns name and args as a command aimed at the handler in
// focus. ok is false when that handler is not a text handler.
func (e *ex) focusCommand(name string, args []string) (textapi.Command, bool) {
	uri, h, ok := e.handlerInFocus()
	ret := textapi.Command{
		Name:     name,
		Args:     args,
		Resource: h,
		URI:      uri,
		Window:   e.invokeWindow(),
	}
	if ok {
		ret.Cursor.Content = h.CursorAtScroll()
		ret.Cursor.Window, _, _ = h.Cursor()
	}
	return ret, ok
}

// runAlias dispatches the steps it yields for the alias called name. A
// run that detaches owns its result from then on, so it reports handled
// and no error here.
func (e *ex) runAlias(
	ctx context.Context, name string, it iterator.Iterator[textapi.Command],
) (handled bool, err error) {
	var parent *textrpc.Waiter
	if w, ok := textrpc.WaiterFromContext(ctx); ok {
		parent = w
	}
	r := newAliasRun(e, ctx, name, it, nil, parent, false)
	r.step()
	if r.detached {
		return true, nil
	}
	return r.handled, r.err
}

// openURL opens u as the meta_open_url config says: its command opens
// http(s) URLs, or they are copied to the clipboard, and the system
// browser opens every other URL. The command queues behind a dispatch
// still in flight, like a typed one.
func (e *ex) openURL(u *url.URL) error {
	web := u.Scheme == "http" || u.Scheme == "https"
	switch {
	case web && e.metaOpenURL.clipboard:
		return e.copyURL(u)
	case web && e.metaOpenURL.command != "":
		return e.dispatchSerialized(context.Background(), func(ctx context.Context) error {
			return e.dispatchURLCommand(ctx, u)
		})
	case e.metaOpenURL.system == nil:
		return errors.New("no system browser configured")
	}
	return e.metaOpenURL.system(u)
}

// copyURL copies u to the clipboard and says so.
func (e *ex) copyURL(u *url.URL) error {
	s := u.String()
	if err := e.clip.Copy(clipboard.DefaultRegisterID, clipboard.Data{Text: s}); err != nil {
		return fmt.Errorf("copy URL to clipboard: %w", err)
	}
	_, _ = e.notifications.Notify(browserapi.LevelSuccess, "copied URL %s to clipboard", s)
	return nil
}

// dispatchURLCommand runs the meta_open_url command as a one-step alias
// with $URL bound to the shell-inert form of u. $URL expands to a single
// argument, and ! and !! bodies receive it as data in any quoting
// context.
func (e *ex) dispatchURLCommand(ctx context.Context, u *url.URL) error {
	chain := idecmd.NewChain()
	chain.Set("URL", shellInertURL(u))
	ctx = idecmd.WithChain(ctx, keyMetaOpenURL, chain)
	scmd, _ := e.focusCommand(keyMetaOpenURL, nil)
	it, err := e.aliasExpander.ExpandAlias(ctx, scmd,
		text.CommandAlias{Commands: []string{e.metaOpenURL.command}})
	if err != nil {
		return fmt.Errorf("%s: %w", keyMetaOpenURL, err)
	}
	handled, err := e.runAlias(ctx, keyMetaOpenURL, it)
	if err != nil {
		return fmt.Errorf("%s: %w", keyMetaOpenURL, err)
	}
	if !handled {
		return fmt.Errorf("%s: unknown command in %q",
			keyMetaOpenURL, e.metaOpenURL.command)
	}
	return nil
}

// shellInertURL returns u with every byte percent-encoded that a URI
// may not contain, as well as ' and $, so that the result holds no
// character a shell interprets inside quotes. The encoded characters
// mean the same to a web server, so the URL still names the same
// resource. The protection is for commands that hand $URL to a shell
// a second time, as eval, sh -c and ssh do; quoting $URL there is
// still needed, since & ; ( ) and other reserved characters stay.
func shellInertURL(u *url.URL) string {
	const keep = "-._~:/?#[]@!&()*+,;=%"
	s := u.String()
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
			strings.IndexByte(keep, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// onLinkClick is the link handler of rendered markdown: it opens http(s)
// links with openURL and leaves every other link to the markdown handler.
func (e *ex) onLinkClick(link *url.URL) bool {
	if link.Scheme != "http" && link.Scheme != "https" {
		return false
	}
	if err := e.openURL(link); err != nil {
		_, _ = e.notifications.Notify(browserapi.LevelError, "open %s: %v", link, err)
	}
	return true
}

// openFileAt opens a file in the editor and places the cursor at the
// given 1-based line and column. A line of zero opens the file and
// leaves the cursor where it is.
func (e *ex) openFileAt(uri workspaceapi.URI, line, col int) error {
	tab, err := e.editFileURI(uri, e.invokeWindow(), false)
	if err != nil {
		return err
	}
	if line <= 0 {
		return nil
	}
	ed, ok := tab.Handler().(text.Handler)
	if !ok {
		return nil
	}
	ed.SetCursorAtScroll(linecol.Coord(line, col))
	return nil
}

// dispatchLeaf expands a non-alias command's args and dispatches it.
func (e *ex) dispatchLeaf(
	ctx context.Context, cmd string, scmd textapi.Command,
) (handled bool, err error) {
	it, err := e.aliasExpander.Expand(ctx, scmd)
	if err != nil {
		return false, err
	}
	defer func() { _ = it.Close() }()
	for {
		next, ok := it.Next(ctx)
		if !ok {
			break
		}
		h, derr := e.comp.DispatchCommand(ctx, next)
		if e.commandObserver != nil {
			e.commandObserver.observeCommand(cmd, next.Name, next.Args, derr)
		}
		if derr != nil {
			return false, derr
		}
		handled = handled || h
	}
	if iterErr := it.Err(); iterErr != nil {
		return false, iterErr
	}
	return handled, nil
}

func formatStep(cmd textapi.Command) string {
	if len(cmd.Args) == 0 {
		return cmd.Name
	}
	return cmd.Name + " " + strings.Join(cmd.Args, " ")
}

func (e *ex) editFileURI(uri workspaceapi.URI, win browser.Window, readOnly bool) (
	*browser.Tab, error,
) {
	return e.comp.OpenInWindow(uri, win, readOnly)
}

func (e *ex) parseURIOrWorkspaceURI(path string) (workspaceapi.URI, error) {
	uri, err := workspaceapi.ParseURI(path)
	if err != nil {
		uri, err = e.workspace.URI(path)
		e.log(log.TraceLevel, "URI (%s): %s, %v", path, uri.String(), err)
	}
	return uri, err
}

func (e *ex) editFiles(_ context.Context, args ...string) error {
	return e.editFilesReadOnly(false, args...)
}

func (e *ex) viewFiles(_ context.Context, args ...string) error {
	return e.editFilesReadOnly(true, args...)
}

func (e *ex) editFilesReadOnly(readOnly bool, args ...string) error {
	if len(args) == 0 {
		return errors.New("expected at least one file name")
	}

	if e.invokeWindow() == e.companionTerminalWin {
		if err := e.toggleCompanionTerminal(); err != nil {
			return fmt.Errorf("toggle companion terminal: %v", err)
		}
	}

	for _, arg := range args {
		// attempt to parse URI otherwise expect local file path
		uri, err := e.parseURIOrWorkspaceURI(arg)
		if err != nil {
			return err
		}
		switch opener, ok := e.comp.ResourceOpener(uri.Scheme()); {
		case ok:
			err = e.openResourceTab(opener, uri, e.invokeWindow())
		case e.isDirectory(uri):
			err = e.openDirectory(uri)
		default:
			_, err = e.editFileURI(uri, e.invokeWindow(), readOnly)
		}
		if err != nil {
			return err
		}
	}

	return nil
}

// editFileOnCursor implements gf: it opens the file whose path is under
// the cursor, honoring a :line[:column] suffix and expanding workspace
// variables such as $RUNE_DATADIR. When there is a visual selection its
// text is used verbatim.
func (e *ex) editFileOnCursor(_ context.Context, _ ...string) error {
	current, h, ok := e.handlerInFocus()
	if !ok {
		return errors.New("no file name under cursor")
	}
	token := ""
	if sel, sok := h.Selection(); sok {
		token = strings.TrimSpace(sel)
	}
	if token == "" {
		token = text.PathAtCursor(h.CellView(), h.CursorAtScroll())
	}
	p, pos, _, _ := linecol.Cut(token)
	if p == "" {
		return errors.New("no file name under cursor")
	}
	uri, isDir, ok := e.resolvePathOnCursor(current, e.expandPathVars(p))
	if !ok {
		return fmt.Errorf("can't find file %q", token)
	}
	if isDir {
		return e.openDirectory(uri)
	}
	return e.openFileAt(uri, pos.Line, pos.Col)
}

// resolvePathOnCursor stats path as given — absolute or ~ — then
// relative to the current file's directory, then relative to the
// workspace root, in vim's gf order, and returns the first candidate
// that exists. Stat and URI go through the workspace's file system so
// remote workspaces resolve on their own host.
func (e *ex) resolvePathOnCursor(
	current workspaceapi.URI, p string,
) (uri workspaceapi.URI, isDir, ok bool) {
	var candidates []string
	if path.IsAbs(p) || strings.HasPrefix(p, "~") {
		candidates = []string{p}
	} else if dir := path.Dir(current.Path()); dir != "." && dir != "" {
		candidates = []string{path.Join(dir, p), p}
	} else {
		candidates = []string{p}
	}
	for _, c := range candidates {
		fi, err := e.workspace.Stat(c)
		if err != nil {
			continue
		}
		if uri, err = e.workspace.URI(c); err == nil {
			return uri, fi.IsDir(), true
		}
	}
	return workspaceapi.URI{}, false, false
}

// expandPathVars expands the workspace variables in p, such as
// $RUNE_DATADIR and $WORKSPACE_PATH, so they name directories on the
// workspace host. Any other $VAR is left literal: the editor's process
// environment says nothing about the host that resolves p.
func (e *ex) expandPathVars(p string) string {
	if e.config.EnvSource == nil {
		return p
	}
	return hostenv.ExpandVars(p, e.config.EnvSource)
}

var _ browser.ResourceOpener = (*ex)(nil)

// Open opens uri as a tab, as its text.Component does.
func (e *ex) Open(uri workspaceapi.URI) (browserapi.Handler, error) {
	return e.comp.Open(uri)
}

// Show shows uri as its text.Component does, except that a directory
// of this workspace opens in the file explorer.
func (e *ex) Show(uri workspaceapi.URI) error {
	if e.isDirectory(uri) {
		return e.openDirectory(uri)
	}
	return e.comp.Show(uri)
}

// Resource returns the tab of uri, as its text.Component does.
func (e *ex) Resource(uri workspaceapi.URI) (browserapi.Handler, bool) {
	return e.comp.Resource(uri)
}

// isDirectory reports whether uri is a directory of this workspace,
// which opens in the file explorer rather than in a tab.
func (e *ex) isDirectory(uri workspaceapi.URI) bool {
	if ok, err := workspace.IsWorkspaceURI(e.workspace, uri); err != nil || !ok {
		return false
	}
	fi, err := e.workspace.Stat(uri.Path())
	return err == nil && fi.IsDir()
}

// openResourceTab shows the tab of uri in win, or in the window in focus
// when win is closed, as OpenInWindow does with a file's. A tab that is
// not open yet shows a placeholder until opener answers with its content.
func (e *ex) openResourceTab(
	opener textapi.ResourceOpenHandler, uri workspaceapi.URI, win browser.Window,
) error {
	t := e.comp.PendingTabs().Open(uri, e.config.Icons.Default, uri.String())
	if e.comp.PendingTabs().Contains(uri) {
		e.pendingTabs.open(opener, uri)
	}
	if win.Closed() {
		win, _ = e.comp.Focus()
	}
	err := win.SetContent(t)
	if errors.Is(err, browserapi.ErrTabNotFree) {
		owner, _ := t.Window()
		_, err = e.comp.SetFocus(owner)
	}
	return err
}

func (e *ex) tabcopypath(_ context.Context, args ...string) error {
	absolute := len(args) > 0 && args[0] == "absolute"
	t, ok := e.comp.FocusTab()
	if !ok {
		return errors.New("not a tab")
	}
	if _, ok := t.Handler().(text.Handler); !ok {
		return errors.New("not a file")
	}

	uri := t.URI()
	path := e.copyPath(uri, absolute)

	err := e.clip.Copy(clipboard.DefaultRegisterID, clipboard.Data{Text: path})
	if err != nil {
		return fmt.Errorf("clipboard copy: %v", err)
	}

	_, _ = e.notifications.Notify(browserapi.LevelSuccess,
		"file path copied to clipboard")

	return nil
}

func (e *ex) tabcopylocation(_ context.Context, args ...string) error {
	absolute := len(args) > 0 && args[0] == "absolute"
	uri, h, ok := e.handlerInFocus()
	if !ok {
		return errors.New("not a file")
	}

	location := fmt.Sprintf("%s:%d", e.copyPath(uri, absolute), h.CursorAtScroll().Y+1)
	err := e.clip.Copy(clipboard.DefaultRegisterID, clipboard.Data{Text: location})
	if err != nil {
		return fmt.Errorf("clipboard copy: %v", err)
	}

	_, _ = e.notifications.Notify(browserapi.LevelSuccess,
		"file location copied to clipboard")

	return nil
}

func (e *ex) copyPath(uri workspaceapi.URI, absolute bool) string {
	if absolute {
		return uri.Path()
	}
	path := workspaceapi.RelPath(e.workspaceURI, uri)
	if path == "" || path == "." || path == uri.String() {
		path = uri.Path()
	}
	return path
}

func (e *ex) reloadfile(_ context.Context, args ...string) error {
	focus := e.invokeWindow()
	content, err := focus.Content()
	if err != nil {
		return fmt.Errorf("get window content: %w", err)
	}
	t, ok := content.(*browser.Tab)
	if !ok {
		return textapi.ErrInvalidReload
	}
	// :reloadfile is fire-and-forget: the reload runs on a
	// background goroutine and a reparse is scheduled back onto
	// the host event loop via treesitter.Tree.wrapReparse. Awaiting
	// the result synchronously here would deadlock that reparse
	// against the host mutex.
	return e.flusher.reloadAsync(t.URI(), t, nil)
}

func (e *ex) splitDirectionChange(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects argument 'horizontal', 'h', 'vertical', 'v'")
	}

	b := e.comp.Browser()
	switch args[0] {
	case "horizontal", "h":
		b.SetDefaultSplit(browserapi.OrientationBottom)
		_, _ = e.notifications.Notify(browserapi.LevelInfo, "changed split direction to horizontal")
	case "vertical", "v":
		b.SetDefaultSplit(browserapi.OrientationRight)
		_, _ = e.notifications.Notify(browserapi.LevelInfo, "changed split direction to vertical")
	}
	return nil
}

func (e *ex) windownewHandler(h browserapi.Handler, orientation browserapi.Orientation) {
	eb := e.comp.Browser()
	win := e.invokeWindow()
	eb.Split(orientation, win, h)
}

func (e *ex) invokeWindow() browser.Window {
	ret, _ := e.comp.Focus()
	return ret
}

func (e *ex) windowfocus(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects at least one argument")
	}

	if e.invokeWindow() == e.companionTerminalWin {
		return e.toggleCompanionTerminal()
	}

	switch args[0] {
	case "right":
		e.comp.Browser().FocusRight()
	case "down":
		e.comp.Browser().FocusDown()
	case "left":
		e.comp.Browser().FocusLeft()
	case "up":
		e.comp.Browser().FocusUp()
	case "other":
		e.comp.Browser().ShiftFocus()
	default:
		return fmt.Errorf("invalid argument %q", args[0])
	}
	return nil
}

func (e *ex) moveWindow(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects at least one argument")
	}

	if e.invokeWindow() == e.companionTerminalWin {
		return e.toggleCompanionTerminal()
	}

	var ok bool
	switch args[0] {
	case "right":
		ok = e.comp.Browser().SwapContentRight()
		if ok {
			e.comp.Browser().FocusRight()
		}
	case "down":
		ok = e.comp.Browser().SwapContentDown()
		if ok {
			e.comp.Browser().FocusDown()
		}
	case "left":
		ok = e.comp.Browser().SwapContentLeft()
		if ok {
			e.comp.Browser().FocusLeft()
		}
	case "up":
		ok = e.comp.Browser().SwapContentUp()
		if ok {
			e.comp.Browser().FocusUp()
		}
	default:
		return fmt.Errorf("invalid argument %q", args[0])
	}
	if !ok {
		return errors.New("cannot move window in this direction")
	}
	return nil
}

func (e *ex) moveTab(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects at least one argument")
	}

	var err error
	switch args[0] {
	case "right":
		err = e.comp.Browser().MoveTabRight(e.invokeWindow())
	case "left":
		err = e.comp.Browser().MoveTabLeft(e.invokeWindow())
	default:
		var idx int
		idx, err = strconv.Atoi(args[0])
		if err != nil {
			return errInvalidTab
		}
		if idx == 0 {
			return errors.New("the first tab is 1")
		}
		err = e.comp.Browser().MoveTabTo(e.invokeWindow(), idx-1)
	}
	return err
}

var defaultConvertTabIcon = ''

func (e *ex) convertTab(ctx context.Context, args ...string) error {
	var icon rune
	var name string
	if len(args) > 0 {
		name = args[0]
	}
	if name == "" {
		name = e.nameGen.generateName()
	}
	if len(args) > 1 {
		runeArgs := []rune(args[1])
		if len(runeArgs) > 0 {
			icon = runeArgs[0]
		}
	}
	if icon == 0 {
		icon = defaultConvertTabIcon
	}
	win := e.invokeWindow()
	tab, ok := e.comp.Browser().NewTabFromContent(icon, name, win)
	if !ok {
		return nil
	}

	if win == e.companionTerminalWin {
		_ = e.toggleCompanionTerminal()
		e.companionTerminal = nil // force re-open next time
		other, _ := e.comp.Focus()
		return other.SetContent(tab)
	}

	if win.IsFloating() {
		err := win.Close()
		if err == nil {
			other, _ := e.comp.Focus()
			return other.SetContent(tab)
		}
		return err
	}
	return nil
}

func (e *ex) windowresize(_ context.Context, args ...string) error {
	if (len(args) == 1 && args[0] != "reset") || len(args) == 0 {
		return errors.New("invalid arguments")
	}

	var ok bool
	switch args[0] {
	case "reset":
		ok = e.comp.Browser().ResetWindowSize()
	case "min":
		switch args[1] {
		case "height":
			ok = e.comp.Browser().SetMinWindowHeight()
		case "width":
			ok = e.comp.Browser().SetMinWindowWidth()
		default:
			return fmt.Errorf("invalid second argument %q", args[1])
		}
	case "max":
		switch args[1] {
		case "height":
			ok = e.comp.Browser().SetMaxWindowHeight()
		case "width":
			ok = e.comp.Browser().SetMaxWindowWidth()
		default:
			return fmt.Errorf("invalid second argument %q", args[1])
		}
	case "increase":
		switch args[1] {
		case "height":
			ok = e.comp.Browser().IncreaseWindowHeight()
		case "width":
			ok = e.comp.Browser().IncreaseWindowWidth()
		default:
			return fmt.Errorf("invalid second argument %q", args[1])
		}
	case "decrease":
		switch args[1] {
		case "height":
			ok = e.comp.Browser().DecreaseWindowHeight()
		case "width":
			ok = e.comp.Browser().DecreaseWindowWidth()
		default:
			return fmt.Errorf("invalid second argument %q", args[1])
		}
	default:
		return fmt.Errorf("invalid first argument %q", args[0])
	}
	if !ok {
		return errors.New("could not resize this window in this way")
	}
	return nil
}

func (e *ex) sendNotificationInfo(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects at least one argument")
	}
	_, err := e.notifications.Notify(browserapi.LevelInfo, strings.Join(args, " "))
	return err
}

func (e *ex) sendNotificationSuccess(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects at least one argument")
	}
	_, err := e.notifications.Notify(browserapi.LevelSuccess, strings.Join(args, " "))
	return err
}

func (e *ex) sendNotificationWarning(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects at least one argument")
	}
	_, err := e.notifications.Notify(browserapi.LevelWarn, strings.Join(args, " "))
	return err
}

func (e *ex) sendNotificationError(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects at least one argument")
	}
	_, err := e.notifications.Notify(browserapi.LevelError, strings.Join(args, " "))
	return err
}

func (e *ex) windowtogglemaximize(_ context.Context, args ...string) error {
	if e.fullscreenID != 0 {
		e.comp.Browser().ResetWindowSize()
		e.fullscreenID = 0
		return nil
	}
	win := e.invokeWindow()
	e.comp.Browser().SetMaxWindowHeight()
	e.comp.Browser().SetMaxWindowWidth()
	e.fullscreenID = win.WindowID()
	return nil
}

func (e *ex) closeNotifications(_ context.Context, args ...string) error {
	e.container.CloseAll()
	return nil
}

func (e *ex) pauseNotifications(_ context.Context, args ...string) error {
	e.container.PauseAll()
	return nil
}

func (e *ex) resumeNotifications(_ context.Context, args ...string) error {
	e.container.ResumeAll()
	return nil
}

func (e *ex) pasteFromClipboard(_ context.Context, args ...string) error {
	handler := e.focusHandler()
	data, err := e.clip.Paste(clipboard.DefaultRegisterID)
	if err != nil {
		return fmt.Errorf("clipboard paste: %w", err)
	}
	if len(data.Text) == 0 {
		_, _ = e.Browser().Notify(browserapi.LevelInfo, "nothing to paste")
		return nil
	}

	handler.Handle(term.Event{
		Type: term.EventPasteStart,
	})
	for _, ch := range data.Text {
		raw := []byte(string(ch))
		handler.Handle(term.Event{
			Type: term.EventKey,
			Ch:   ch,
			Raw:  raw,
		})
	}
	handler.Handle(term.Event{
		Type: term.EventPasteEnd,
	})
	return nil
}

func (e *ex) copyToClipboard(_ context.Context, args ...string) error {
	handler := e.focusHandler()
	data, ok := handler.Selection()
	if !ok {
		_, _ = e.Browser().Notify(browserapi.LevelInfo, "nothing to copy")
		return nil
	}
	err := e.clip.Copy(clipboard.DefaultRegisterID, clipboard.Data{Text: data})
	if err != nil {
		_, _ = e.Browser().Notify(browserapi.LevelError,
			"failed to copy to clipboard: %v", err)
		err = fmt.Errorf("clipboard copy: %w", err)
		return err
	}
	_, _ = e.Browser().Notify(browserapi.LevelSuccess, "copied to clipboard")
	return nil
}

func (e *ex) defaultcolors(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("command expects at least one argument 'background'")
	}

	var attrs term.Attributes
	attrs.Bg = term.GetColor(args[0])

	if len(args) == 2 {
		attrs.Fg = term.GetColor(args[1])
	}

	content, _ := e.invokeWindow().Content()
	emh, ok := content.(vte.View)
	if ok {
		emh.SetDefaultAttributes(attrs)
		return nil
	}
	t, ok := content.(*browser.Tab)
	if !ok {
		return errors.New("cannot change colors of this window")
	}
	th, ok := t.Handler().(text.Handler)
	if ok {
		th.SetDefaultAttributes(attrs)
		return nil
	}
	emh, ok = t.Handler().(vte.View)
	if ok {
		emh.SetDefaultAttributes(attrs)
		return nil
	}
	return errors.New("cannot change colors of this window")
}

func (e *ex) readfile(_ context.Context, args ...string) error {
	if len(args) != 1 {
		return errors.New("expected one file name")
	}

	// get desired uri to read
	filename := args[0]
	uri, err := e.parseURIOrWorkspaceURI(filename)
	if err != nil {
		return err
	}

	// get current editor handler to be used for content insertion
	_, handler, ok := e.handlerInFocus()
	if !ok {
		return errors.New("read file cannot get handler in focus")
	}

	// insert the file contents into the current cursor position
	err = e.comp.ReadFile(uri, handler)
	if err != nil {
		return err
	}

	return err
}

func (e *ex) executePlugin(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return e.toggleCompanionTerminal()
	}
	pluginArgs := cmdenv.BuildPluginArgv(args)
	// The plugin build blocks on transport RPCs (NewPty/StartCommand),
	// so run it behind an async placeholder and open the floating
	// window immediately. Snapshot the width here: the factory runs
	// off the event loop and must not read loop-owned state.
	width := e.width
	h := newAsyncPlugin(e, strings.Join(pluginArgs, " "), width,
		func() (pluginHandler, error) {
			return e.newPluginHandler(width, pluginArgs...)
		})
	cfg := browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
		Title:     h.Title(),
	}
	ph := &pluginAdapter{pluginHandler: h}
	// mimic same behavior as tab
	ph.OnFocusChange(false)
	if _, err := e.comp.Floating(ph, cfg); err != nil {
		_ = h.Close()
		return err
	}
	return nil
}

func (e *ex) executePluginWait(ctx context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("expected at least one argument")
	}
	start := time.Now()
	e.log(log.DebugLevel, "starting command %v", args)

	var line string
	if len(args) == 1 {
		line = args[0]
	} else {
		line = strings.Join(args, " ")
	}
	parsed, err := syntax.NewParser().Parse(strings.NewReader(line), "")
	if err != nil {
		return fmt.Errorf("parse shell line %q: %w", line, err)
	}

	notifyName := firstWord(line)
	waiter, hasWaiter := textrpc.WaiterFromContext(ctx)
	if hasWaiter {
		waiter.Claimed = true
	}

	notifID, nerr := e.notifications.Notify(browserapi.LevelInfo,
		"%s: running...", notifyName)
	if nerr == nil {
		_ = e.notifications.UpdateNotificationProgress(notifID, "", 0, 1)
	}

	go debug.CapturePanicReport(func() {
		runCtx, cancel := context.WithTimeout(ctx, e.pluginWaitTimeout)
		defer cancel()
		var stderrBuf strings.Builder
		runner := cmdenv.Runner{
			Executor:  e.executor,
			EnvSource: chainOverlayEnvSource(ctx, e.config.EnvSource),
			Dir:       e.workspaceURI.Path(),
			Stderr:    &stderrBuf,
		}
		captured, runErr := runner.Run(runCtx, line, parsed)
		if runErr == nil {
			// Must land before the waiter is released: whatever the
			// caller does next has to see the captures.
			idecmd.UpdateChainVars(ctx, captured)
		}
		e.config.ScheduleNextTick(func() {
			if nerr == nil {
				_ = e.notifications.UpdateNotificationProgress(notifID, "", 1, 1)
			}
			if runErr != nil {
				if !hasWaiter {
					// A claimed waiter takes delivery of runErr and
					// reports it, so this would be a duplicate.
					_, _ = e.notifications.Notify(browserapi.LevelError,
						fmt.Sprintf("%s: %s", notifyName, runErr))
				}
				return
			}
			_, _ = e.notifications.Notify(browserapi.LevelSuccess,
				fmt.Sprintf("%s: done in %s", notifyName,
					time.Since(start).Truncate(time.Millisecond)))
		})
		if hasWaiter {
			waiter.Ch <- runErr
		}
	})
	return nil
}

// firstWord returns the leading whitespace-delimited word of line,
// used only for surfacing a readable command name in success /
// failure notifications.
func firstWord(line string) string {
	line = strings.TrimLeft(line, " \t")
	if idx := strings.IndexAny(line, " \t"); idx >= 0 {
		return line[:idx]
	}
	return line
}

func chainOverlayEnvSource(ctx context.Context, base cmdenv.Source) cmdenv.Source {
	chain := idecmd.ChainFromContext(ctx)
	if chain == nil {
		return base
	}
	return func(name string) (string, bool) {
		if v, ok := chain.Get(name); ok {
			return v, true
		}
		if base != nil {
			return base(name)
		}
		return "", false
	}
}

func (e *ex) keydump(_ context.Context, _ ...string) error {
	h := browser.Keydump(e.clip, &e.comp)
	cfg := browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	}
	_, err := e.comp.Floating(h, cfg)
	return err
}

func (e *ex) newTask(_ context.Context, args ...string) error {
	const errExpect = "command expects at least four arguments: " +
		"name, alignment, a separator '--' and the command to run"
	if len(args) < 4 {
		return errors.New(errExpect)
	}
	sysArgs, cmdAndArgs, found := strings.Cut(strings.Join(args, " "), "--")
	if !found {
		return errors.New(errExpect)
	}

	sysArgv := strings.Split(sysArgs, " ")
	cmdAndArgv := strings.Split(cmdAndArgs, " ")

	// cleanup splitting via --
	cmdAndArgv = cmdAndArgv[1:]
	sysArgv = sysArgv[:len(sysArgv)-1]

	if len(sysArgv) < 2 || len(cmdAndArgv) == 0 {
		return errors.New(errExpect)
	}

	e.log(log.DebugLevel, "newtask called with args %+v, sysArgs: %+v, cmdAndArgv: %+v",
		args, sysArgv, cmdAndArgv)

	t := idetask.Task{
		Name: sysArgv[0],
		Cmd:  cmdAndArgv[0],
		Args: cmdAndArgv[1:],
	}
	if len(sysArgv) > 2 {
		t.Filter = sysArgv[2]
	}
	switch sysArgv[1] {
	case "right":
		t.MinimizeAlignment = component.AlignmentRight
	case "left":
		t.MinimizeAlignment = component.AlignmentLeft
	default:
		return fmt.Errorf("invalid orientation argument %q", sysArgv[1])
	}

	err := e.tasks.RunTask(t)
	if errors.Is(err, idetask.ErrTaskExists) {
		return e.openReplaceTaskPrompt(t)
	}
	return err
}

func (e *ex) newTaskTab(ctx context.Context, args ...string) error {
	const errExpect = "command expects at least three arguments: " +
		"name, alignment, a separator '--' and the command to run"
	if len(args) < 3 {
		return errors.New(errExpect)
	}
	sysArgs, cmdAndArgs, found := strings.Cut(strings.Join(args, " "), "--")
	if !found {
		return errors.New(errExpect)
	}

	sysArgv := strings.Split(sysArgs, " ")
	cmdAndArgv := strings.Split(cmdAndArgs, " ")

	// cleanup splitting via --
	cmdAndArgv = cmdAndArgv[1:]
	sysArgv = sysArgv[:len(sysArgv)-1]

	if len(sysArgv) < 1 || len(cmdAndArgv) == 0 {
		return errors.New(errExpect)
	}

	e.log(log.DebugLevel, "newtasktab called with args %+v, sysArgs: %+v, cmdAndArgv: %+v",
		args, sysArgv, cmdAndArgv)

	t := idetask.Task{
		Name: sysArgv[0],
		Cmd:  cmdAndArgv[0],
		Args: cmdAndArgv[1:],
	}
	if len(sysArgv) > 1 {
		t.Filter = sysArgv[1]
	}

	err := e.tasks.RunTask(t)
	if errors.Is(err, idetask.ErrTaskExists) {
		return e.openReplaceTaskPrompt(t)
	}
	if err != nil {
		return err
	}

	ok := e.tasks.FocusTask(args[0])
	if !ok {
		return errors.New("could not convert task to tab")
	}
	return e.convertTab(ctx, args[0])
}

func (e *ex) stopTask(_ context.Context, args ...string) error {
	if len(args) != 1 {
		return errors.New("expected one argument with the name of the task to stop")
	}

	return e.tasks.StopTask(args[0])
}

func (e *ex) focusTask(_ context.Context, args ...string) error {
	if len(args) != 1 {
		return errors.New("expected one argument with the name of the task to focus")
	}
	if !e.tasks.FocusTask(args[0]) {
		return fmt.Errorf("task %q does not exist", args[0])
	}
	return nil
}

func (e *ex) completeTasks(
	ctx context.Context, cmd textapi.Command,
) (iterator.Iterator[string], string, error) {
	if len(cmd.Args) > 1 {
		return iterator.FromSlice[string](nil), "", nil
	}
	tasks := e.tasks.ListTasks()
	names := make([]string, len(tasks))
	for i, task := range tasks {
		names[i] = task.Name
	}
	// ensure that order is deterministic
	sort.Strings(names)

	return iterator.FromSlice(names), "", nil
}

func (e *ex) toggleCompanionTerminal() error {
	// if window is open and shell didn't exit, then close. If shell exited
	// then most likely what the user really wants is to open a new one
	// and the reason why the companion terminal is not nil is because
	// it wan't cleaned up properly.
	if e.companionTerminalWin != nil && !e.companionTerminal.IsComplete() {
		e.companionTerminalWin.Close()
		e.companionTerminalWin = nil
		return nil
	}

	width := int(float64(e.width) * 0.8)
	height := int(float64(e.height) * 0.8)

	if e.companionTerminal == nil || e.companionTerminal.IsComplete() {
		// if user exits via 'exit' command, then we must close the previous
		// terminal emulator and open a new one
		if e.companionTerminal != nil && e.companionTerminal.IsComplete() {
			_ = e.companionTerminal.Close()
		}
		var err error
		e.companionTerminal, err = e.newEmulatorHandler(nil)
		if err != nil {
			return err
		}
		e.companionTerminal.OnFocusChange(false)
	}
	cfg := browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	}
	cth := companionTerminalHandler{
		vth:      e.companionTerminal,
		Floating: browser.StaticFloating(e.companionTerminal, width, height),
	}
	win, err := e.comp.Floating(cth, cfg)
	if err != nil {
		return err
	}
	e.companionTerminalWin = win
	return nil
}

// subscribeFileRenames makes s hear of the files the file explorer
// renames or moves from now on.
func (e *ex) subscribeFileRenames(s fileRenameSubscriber) {
	e.renameSubscribers = append(e.renameSubscribers, s)
}

func (e *ex) notifyFileRenames(renames []semanticapi.FileRename) {
	for _, s := range e.renameSubscribers {
		s.FilesRenamed(renames)
	}
}

func (e *ex) initFileExplorer() error {
	prev, _ := e.comp.Focus()
	if !prev.Closed() {
		e.fileExplorerTarget = prev
	}

	if e.fileExplorerHandler == nil {
		rootURI, err := e.workspace.URI(".")
		if err != nil {
			return fmt.Errorf("file explorer: resolve root: %w", err)
		}
		buf := cell.NewBuffer()
		ignore, err := vctrl.LoadGitignore(e.workspace)
		if err != nil {
			e.log(log.WarnLevel,
				"file explorer: load gitignore: %v", err)
			ignore = vctrl.NopMatcher(false)
		}
		comp, err := fileexplorercomp.New(buf, e.workspace, rootURI, fileexplorercomp.Config{
			Icons:       e.config.Icons,
			IndentWidth: e.config.Tabspaces,
			IndentAttr:  e.config.FileExplorer.IndentAttr,
			IconAttr:    e.config.FileExplorer.IconAttr,
			Ignore:      ignore,
		})
		if err != nil {
			return fmt.Errorf("file explorer: create component: %w", err)
		}
		uri, err := workspaceapi.ParseURI(fileExplorerURI)
		if err != nil {
			return fmt.Errorf("file explorer: parse uri: %w", err)
		}
		if existing, ok := e.comp.Resource(uri); ok {
			if err := e.comp.RemoveTab(existing); err != nil {
				return fmt.Errorf("file explorer: remove stale tab: %w", err)
			}
		}
		ed, err := e.ed.Edit(context.Background(), uri, buf, false, false)
		if err != nil {
			return fmt.Errorf("file explorer: open editor: %w", err)
		}
		wrapped, err := newFileExplorerHandler(
			exFileExplorerHost{ex: e}, comp, buf, ed, uri, e.fileExplorerTarget,
			fileExplorerConfig{
				FileExplorerConfig: e.config.FileExplorer,
				SaveKey:            e.fileExplorerSaveKey(),
			},
		)
		if err != nil {
			return fmt.Errorf("file explorer: wrap component: %w", err)
		}
		e.fileExplorerHandler = wrapped
		if err := e.comp.SubscribeEvents(
			fileExplorerFSEvents, wrapped.fsEventHandler(),
		); err != nil {
			return fmt.Errorf(
				"file explorer: subscribe fs events: %w", err)
		}
	} else {
		// Keep the target in sync with the latest focus.
		e.fileExplorerHandler.SetTargetWindow(e.fileExplorerTarget)
		e.fileExplorerHandler.refreshTree()
	}

	win, err := e.comp.SplitRoot(component.AlignmentLeft, e.fileExplorerHandler)
	if err != nil {
		return fmt.Errorf("file explorer: create root split window: %w", err)
	}
	e.fileExplorerWin = win
	e.fileExplorerHandler.SetWindow(win)
	e.fileExplorerHandler.syncWidth()
	_, _ = e.comp.SetFocus(prev)
	return nil
}

// fileExplorerSaveKey resolves the key label bound to `write` so the
// explorer hint names the key the user actually has. Presets bind it
// differently per editor mode; modal binds no chord at all, and an
// empty result drops the hint rather than naming the command prompt.
func (e *ex) fileExplorerSaveKey() string {
	if e.commandPromptCfg.keyBindingHint == nil {
		return ""
	}
	return e.commandPromptCfg.keyBindingHint("write")
}

func (e *ex) fexplorer(_ context.Context, args ...string) error {
	if focus, _ := e.comp.Focus(); e.fileExplorerWin != nil &&
		!e.fileExplorerWin.Closed() && focus == e.fileExplorerWin {
		// Closing the explorer with unflushed buffer edits
		// implicitly discards them. If an FS event arrived
		// while the user was editing, replay it now so the
		// next open shows the up-to-date tree.
		e.closeFileExplorerWindow()
		return nil
	}
	if err := e.openFileExplorer(); err != nil {
		return err
	}
	_, _ = e.comp.SetFocus(e.fileExplorerWin)
	return nil
}

// openFileExplorer opens the file explorer window unless it is open,
// without focusing it. Either way, the window in focus, unless that is
// the explorer, becomes the one the explorer opens files in.
func (e *ex) openFileExplorer() error {
	if e.fileExplorerWin == nil || e.fileExplorerWin.Closed() {
		e.fileExplorerWin = nil
		if err := e.initFileExplorer(); err != nil {
			return err
		}
		if e.fileExplorerWin == nil || e.fileExplorerWin.Closed() {
			return errors.New("file explorer is not available")
		}
		return nil
	}
	if focus, _ := e.comp.Focus(); focus != e.fileExplorerWin && !focus.Closed() {
		e.fileExplorerTarget = focus
		e.fileExplorerHandler.SetTargetWindow(focus)
	}
	return nil
}

// openDirectory opens the file explorer, or focuses it when it is
// already open, with dir, a directory of this workspace, expanded and
// centered.
func (e *ex) openDirectory(dir workspaceapi.URI) error {
	if err := e.openFileExplorer(); err != nil {
		return err
	}
	root, err := e.workspace.URI(".")
	if err != nil {
		return err
	}
	if path.Clean(dir.Path()) != path.Clean(root.Path()) {
		if err := e.fileExplorerHandler.reveal(dir); err != nil {
			return err
		}
	}
	_, err = e.comp.SetFocus(e.fileExplorerWin)
	return err
}

func (e *ex) closeFileExplorerWindow() {
	prev := e.fileExplorerTarget
	if e.fileExplorerWin != nil {
		_ = e.fileExplorerWin.Close()
		e.fileExplorerWin = nil
	}
	if e.fileExplorerHandler != nil {
		e.fileExplorerHandler.onWindowClosed()
	}
	if prev != nil && !prev.Closed() {
		_, _ = e.comp.SetFocus(prev)
	}
}

func (e *ex) terminalnewtab(_ context.Context, args ...string) error {
	h, err := e.newEmulatorHandler(args)
	if err != nil {
		return err
	}

	uri := h.URI()
	t, err := e.comp.Tab(uri, e.config.Icons.Terminal, h.Title(), h)
	if err != nil {
		_ = h.Close()
		return fmt.Errorf("wm.Tab: %s", err)
	}

	tab := t.(*browser.Tab)
	tab.Subscribe((*tabSubscriber)(e))

	win := e.invokeWindow()
	if err := win.SetContent(tab); err != nil {
		_ = tab.Close()
		return err
	}
	return nil
}

// keepFailedTerminalTab replaces the terminal in the tab keyed by uri
// with an editor on its output, drained of color, that shows the error
// its process failed with, and reports whether it did. A terminal
// outside a tab, or whose process exited cleanly, is left for the
// caller to drop.
func (e *ex) keepFailedTerminalTab(uri workspaceapi.URI) bool {
	b := e.comp.Browser()
	tab, ok := b.Tab(uri)
	if !ok {
		return false
	}
	av, ok := tab.Handler().(*asyncVTE)
	if !ok {
		return false
	}
	exitErr := av.ExitErr()
	if exitErr == nil {
		return false
	}
	edh, err := e.editExitedTerminal(av, exitErr)
	if err != nil {
		e.log(log.WarnLevel, "keep failed terminal tab: %v", err)
		return false
	}
	if err := tab.SetHandler(edh, nil); err != nil {
		e.log(log.WarnLevel, "close exited terminal: %v", err)
	}
	b.SetTabIconAttr(uri, exitedTerminalAttr)
	return true
}

func (e *ex) editExitedTerminal(av *asyncVTE, exitErr error) (text.Handler, error) {
	snap, err := av.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	cells := snap.Active().Cells
	grayTerminalCells(cells, e.defAttr.Fg)
	buf := cell.CellsToBuffer(cells)

	base, err := workspaceapi.ParseURI(exitedTerminalBase)
	if err != nil {
		return nil, err
	}
	name := av.Title()
	if name == "" {
		name = "terminal"
	}
	e.exitedTerminalSeq++
	uri, err := workspaceapi.ParseURI(fmt.Sprintf("%s?n=%d",
		workspaceapi.Join(base, name).String(), e.exitedTerminalSeq))
	if err != nil {
		return nil, err
	}
	edh, err := e.ed.Edit(text.WithoutAutoCenter(context.Background()),
		uri, buf, false, false)
	if err != nil {
		return nil, fmt.Errorf("open editor: %w", err)
	}
	edh.SetLocationList(textapi.LocationPriorityError, exitedTerminalLocationList,
		exitedTerminalLocations(buf.Rows(), exitErr))
	edh.Resize(av.width, av.height)
	for edh.SeekOffset() < av.SeekOffset() && edh.SeekDown() {
	}
	cursor := av.CursorAtScroll()
	// A cursor below a terminal scrolled back would scroll the editor
	// away from the rows the user was reading.
	cursor.Y = min(cursor.Y, edh.SeekOffset()+av.height-1)
	edh.SetCursorAtScroll(cursor)
	return edh, nil
}

func (e *ex) consolenewtab(_ context.Context, args ...string) error {
	if e.companionConsole != nil {
		// The console is closed along with its tab, but merely hidden
		// while its tab is out of every window.
		if _, open := e.comp.Browser().Tab(e.companionConsoleURI); !open {
			e.companionConsole = nil
		}
	}
	if e.companionConsole == nil {
		workspaceURI, err := e.workspace.URI(".")
		if err != nil {
			return fmt.Errorf("workspace uri: %w", err)
		}
		uri, err := workspaceapi.ParseURI("console:///")
		if err == nil {
			uri, err = workspaceapi.WithPath(uri, workspaceURI.Path())
			if workspaceURI.Host() != "" {
				uri, err = workspaceapi.ParseURI(
					fmt.Sprintf("console://%s%s", workspaceURI.Host(), workspaceURI.Path()),
				)
			}
		}
		if err != nil {
			return fmt.Errorf("parse console uri: %w", err)
		}
		consoleCfg := ideconsole.Config{
			Storage:           e.storage,
			HistoryDocumentID: shellHistoryDocumentID,
			MaxHistory:        e.config.ShellMaxHistory,
			Workspace:         workspaceURI,
			Executor:          e.executor,
			Modal:             e.consoleCfg.modal,
			ModalStartInsert:  e.consoleCfg.modalStartInsert,
			Prompt:            e.consoleCfg.prompt,
		}
		h, registry := ideconsole.New(
			e.emulatorConfig.ScheduleNextTick, e, e.promptEditor,
			scheduledTabStatus{tm: &e.comp, sched: e.sched}, uri,
			consoleCfg,
		)
		if e.wsExecutor != nil {
			e.wsExecutor.RegisterProcessCommand(registry)
		}

		router := text.NewREPLHandler(&e.comp)
		for _, cmd := range e.comp.REPLCommands() {
			handler := textapi.REPLHandler(router)
			if cmd.Name == extensionsREPLCommandName && e.extensionsExecutor != nil {
				cmd.Commands = append(cmd.Commands, extensionsProcessManual())
				handler = extensionsREPLWithProcess{
					underlying: router,
					proc:       e.extensionsExecutor,
				}
			}
			if e.commandObserver != nil {
				handler = observingREPLHandler{
					underlying: handler,
					observer:   e.commandObserver,
					name:       cmd.Name,
					schedule:   e.sched,
				}
			}
			if err := registry.RegisterREPLCommand(cmd, handler); err != nil {
				_ = h.Close()
				return fmt.Errorf("register repl command %q: %w", cmd.Name, err)
			}
		}

		e.companionConsole = h
		e.companionConsoleURI = uri
	}

	t, err := e.comp.Tab(e.companionConsoleURI, e.config.Icons.Shell, "console", e.companionConsole)
	if err != nil {
		return fmt.Errorf("wm.Tab: %s", err)
	}

	tab := t.(*browser.Tab)

	win, err := e.consoleWindow()
	if err != nil {
		return err
	}
	if err := win.SetContent(tab); err != nil {
		content, cerr := win.Content()
		if cerr == nil {
			if curr, ok := content.(*browser.Tab); ok && curr == tab {
				return e.submitToConsole(args)
			}
		}
		return err
	}
	if _, err := e.comp.SetFocus(win); err != nil {
		return fmt.Errorf("focus console: %w", err)
	}
	tab.Subscribe((*tabSubscriber)(e))
	return e.submitToConsole(args)
}

// submitToConsole submits args as one line, if any, to the console. It
// fails rather than panics when callbacks run while showing the console
// dropped it.
func (e *ex) submitToConsole(args []string) error {
	line := strings.TrimSpace(strings.Join(args, " "))
	if line == "" {
		return nil
	}
	if e.companionConsole == nil {
		return errors.New("console was closed before the command could run")
	}
	e.companionConsole.Submit(line)
	return nil
}

// consoleWindow returns the window the console takes over: the focused
// one, or the first tile when the focused one floats with content that
// lives only there.
func (e *ex) consoleWindow() (browser.Window, error) {
	win := e.invokeWindow()
	if !win.IsFloating() {
		return win, nil
	}
	content, err := win.Content()
	if err != nil {
		return nil, fmt.Errorf("get window content: %w", err)
	}
	if _, isTab := content.(*browser.Tab); isTab {
		return win, nil
	}
	var tile browser.Window
	e.comp.Browser().IterateWindows(func(w browser.Window) {
		if tile == nil && !w.IsFloating() && !sameWindow(w, e.fileExplorerWin) {
			tile = w
		}
	})
	if tile == nil {
		return nil, errors.New("no tiled window to open the console in")
	}
	return tile, nil
}

// scheduledTabStatus reports statuses made through the SDK from any
// goroutine as the host's own, applying them to tm on the event loop
// sched runs. A status for a uri that is no tab is dropped.
type scheduledTabStatus struct {
	tm    browser.TabManager
	sched func(func()) bool
}

var _ ideconsole.TabManager = scheduledTabStatus{}

// SetTabStatus satisfies ideconsole.TabManager.
func (s scheduledTabStatus) SetTabStatus(uri workspaceapi.URI, status browserapi.TabStatus) error {
	report, err := browser.ReportFromTabStatus(status, programstatus.HostApp)
	if err != nil {
		return err
	}
	s.sched(func() { _ = s.tm.SetTabStatus(uri, report) })
	return nil
}

func (e *ex) completeConsole(ctx context.Context, cmd textapi.Command) (
	iterator.Iterator[string], string, error,
) {
	if len(cmd.Args) <= 1 {
		var prefix string
		if len(cmd.Args) == 1 {
			prefix = cmd.Args[0]
		}
		var names []string
		for _, c := range e.comp.REPLCommands() {
			if strings.HasPrefix(c.Name, prefix) {
				names = append(names, c.Name)
			}
		}
		sort.Strings(names)
		return iterator.FromSlice(names), "", nil
	}

	router := text.NewREPLHandler(&e.comp)
	it, err := router.Complete(ctx, cmd.Args[0], cmd.Args[1:])
	if err != nil {
		return iterator.FromSlice[string](nil), "", err
	}
	return it, "", nil
}

func (e *ex) terminalnew(_ context.Context, args ...string) error {
	h, err := e.newEmulatorHandler(args)
	if err != nil {
		return err
	}

	win := e.invokeWindow()
	if err := win.SetContent(h); err != nil {
		_ = h.Close()
		return err
	}
	return nil
}

func (e *ex) terminalneworsplit(_ context.Context, args ...string) error {
	t, err := e.newEmulatorHandler(args)
	if err != nil {
		return err
	}
	win := e.invokeWindow()
	content, _ := win.Content()
	_, vok := content.(vte.View)
	_, tok := content.(*browser.Tab)
	if !vok && !tok {
		err = win.SetContent(t)
	} else {
		_, err = e.comp.Split(browserapi.OrientationDefault, win, t)
	}
	if err != nil {
		_ = t.Close()
		return err
	}
	return nil
}

func (e *ex) terminalInFocus() (vte.View, bool) {
	return terminalIn(e.invokeWindow())
}

// terminalIn returns the terminal win shows, in a tab or not.
func terminalIn(win browser.Window) (vte.View, bool) {
	content, err := win.Content()
	if err != nil {
		return nil, false
	}
	switch h := content.(type) {
	case vte.View:
		return h, true
	case *browser.Tab:
		if s, ok := h.Handler().(vte.View); ok {
			return s, true
		}
	}
	return nil, false
}

// terminalViewIn returns the view of a terminal of the workspace that
// win shows, in a tab or not.
func terminalViewIn(win browser.Window) (*asyncVTE, bool) {
	v, _ := terminalIn(win)
	av, ok := v.(*asyncVTE)
	return av, ok
}

// terminalInFocusTab returns the terminal the invoking window shows in
// a tab, which closing the window's content closes.
func (e *ex) terminalInFocusTab() (*asyncVTE, error) {
	h, ok := e.terminalInFocus()
	if !ok {
		return nil, errors.New("not a terminal")
	}
	av, ok := h.(*asyncVTE)
	if !ok {
		return nil, errors.New("not a terminal tab")
	}
	return av, nil
}

func (e *ex) completeTerminals(ctx context.Context, cmd textapi.Command) (
	iterator.Iterator[string], string, error,
) {
	if len(cmd.Args) > 1 {
		return withoutHistoryFallback(iterator.Empty[string]()), "", nil
	}
	// Past arguments name terminals that ended, or that are another
	// workspace's.
	return withoutHistoryFallback(e.terminals.candidates(ctx)), "", nil
}

// terminalattach shows a terminal of the workspace in a tab of the
// invoking window, the first detached one when args name none. A
// terminal another tab shows already gets a view of its own.
func (e *ex) terminalattach(_ context.Context, args ...string) error {
	var info vte.Info
	if len(args) == 0 {
		infos := e.terminals.list()
		if len(infos) == 0 || infos[0].Attachments != 0 {
			return errors.New("no detached terminal")
		}
		info = infos[0]
	} else {
		var err error
		if info, err = e.terminals.lookup(args); err != nil {
			return err
		}
	}
	return e.attachTerminalTab(info, e.invokeWindow())
}

// attachTerminalTab shows the terminal info describes in a new tab of
// win.
func (e *ex) attachTerminalTab(info vte.Info, win browser.Window) error {
	av := e.terminals.attach(info.ID)
	title := info.Title
	if title == "" {
		title = av.Title()
	}
	t, err := e.comp.Tab(av.URI(), e.config.Icons.Terminal, title, av)
	if err != nil {
		_ = av.Close()
		return fmt.Errorf("wm.Tab: %w", err)
	}
	tab := t.(*browser.Tab)
	tab.Subscribe((*tabSubscriber)(e))
	if err := win.SetContent(tab); err != nil {
		_ = tab.Close()
		return err
	}
	return nil
}

// terminaldetach closes the focused terminal's tab and leaves the
// terminal running.
func (e *ex) terminaldetach(_ context.Context, _ ...string) error {
	av, err := e.terminalInFocusTab()
	if err != nil {
		return err
	}
	av.closeMode = vteCloseDetach
	e.comp.Browser().RemoveWindowContent(e.invokeWindow())
	return nil
}

// terminalclose terminates a terminal of the workspace, the focused one
// when args name none, asking first when that ends a program or a view
// of it elsewhere.
func (e *ex) terminalclose(_ context.Context, args ...string) error {
	if len(args) == 0 {
		av, err := e.terminalInFocusTab()
		if err != nil {
			return err
		}
		win := e.invokeWindow()
		closeTab := func() error {
			// The window may show something else by the time it is
			// closed.
			if v, ok := terminalIn(win); !ok || v != av {
				return nil
			}
			av.closeMode = vteCloseDelete
			e.comp.Browser().RemoveWindowContent(win)
			return nil
		}
		info, ok := e.terminals.info(av.ID())
		if !ok {
			return closeTab()
		}
		e.terminals.liveness(info.ID, func(l vte.Liveness) {
			if warning := terminalCloseWarning(info, 1, l); warning != "" {
				e.openCloseDirtyTabsPrompt(warning, closeTab)
				return
			}
			_ = closeTab()
		})
		return nil
	}
	info, err := e.terminals.lookup(args)
	if err != nil {
		return err
	}
	end := func() error { return e.terminals.remove(info.ID) }
	e.terminals.liveness(info.ID, func(l vte.Liveness) {
		if warning := terminalCloseWarning(info, 0, l); warning != "" {
			e.openCloseDirtyTabsPrompt(warning, end)
			return
		}
		if err := end(); err != nil {
			_, _ = e.notifications.Notify(browserapi.LevelError, "close terminal: %v", err)
		}
	})
	return nil
}

// closeTerminalViews closes the tabs and windows that show views, views
// of terminals of the workspace. The last views of a terminal that may
// be running a program close once the user chooses to detach or to
// terminate it, and any other view closes at once.
func (e *ex) closeTerminalViews(views []*asyncVTE) {
	var ids []vte.ID
	for _, t := range e.lastViews(views) {
		ids = append(ids, t.info.ID)
	}
	if len(ids) == 0 {
		e.askTerminalsClose(views, nil)
		return
	}
	e.terminals.livenessOf(ids, func(ls map[vte.ID]vte.Liveness) {
		e.askTerminalsClose(views, ls)
	})
}

// askTerminalsClose closes views as closeTerminalViews does, where ls
// tells what their terminals run. A terminal ls does not tell of may be
// running a program.
func (e *ex) askTerminalsClose(views []*asyncVTE, ls map[vte.ID]vte.Liveness) {
	var (
		asked   []*asyncVTE
		infos   []vte.Info
		running []vte.Liveness
	)
	// Views may have closed, other views attached, or terminals ended
	// while ls was told.
	for _, t := range e.lastViews(views) {
		if l := ls[t.info.ID]; l != vte.LivenessIdle {
			asked = append(asked, t.views...)
			infos = append(infos, t.info)
			running = append(running, l)
		}
	}
	for _, av := range views {
		if !slices.Contains(asked, av) {
			e.removeView(av, vteCloseAuto)
		}
	}
	if len(asked) > 0 {
		e.openTerminalClosePrompt(terminalDetachQuestion(infos, running), asked)
	}
}

// closingTerminal is a terminal whose every view is closing.
type closingTerminal struct {
	info  vte.Info
	views []*asyncVTE
}

// lastViews returns the terminals that closing views leaves without a
// view, in the order of views.
func (e *ex) lastViews(views []*asyncVTE) []closingTerminal {
	var ret []closingTerminal
	for _, av := range views {
		info, ok := e.terminalOf(av)
		if !ok {
			continue
		}
		i := slices.IndexFunc(ret, func(t closingTerminal) bool { return t.info.ID == info.ID })
		if i < 0 {
			i = len(ret)
			ret = append(ret, closingTerminal{info: info})
		}
		ret[i].views = append(ret[i].views, av)
	}
	return slices.DeleteFunc(ret, func(t closingTerminal) bool {
		return t.info.Attachments > len(t.views)
	})
}

// terminalOf describes the terminal av shows, which is false while av
// loads, once it closed, and once the terminal is gone.
func (e *ex) terminalOf(av *asyncVTE) (vte.Info, bool) {
	if av.real == nil || av.closed {
		return vte.Info{}, false
	}
	return e.terminals.info(av.ID())
}

// removeView closes the tab or the window that shows av, which leaves
// the terminal of av as mode tells. A view nothing shows any longer is
// left as it is.
func (e *ex) removeView(av *asyncVTE, mode vteCloseMode) {
	b := e.comp.Browser()
	for _, tab := range b.Tabs() {
		if tab.Handler() == av {
			av.closeMode = mode
			b.RemoveTab(tab)
			return
		}
	}
	var win browser.Window
	b.IterateWindows(func(w browser.Window) {
		if content, err := w.Content(); err == nil && content == av {
			win = w
		}
	})
	if win == nil {
		return
	}
	av.closeMode = mode
	if !win.IsFloating() {
		b.RemoveWindowContent(win)
		return
	}
	if err := win.Close(); err != nil {
		_, _ = e.notifications.Notify(browserapi.LevelError, "close window: %v", err)
	}
}

func (e *ex) panic(_ context.Context, args ...string) error {
	panic("this could be a panic")
}

func (e *ex) crash(_ context.Context, args ...string) error {
	var recurse func(int) int
	recurse = func(n int) int { return recurse(n+1) + 1 }
	_ = recurse(0)
	return nil
}

func (e *ex) datarace(_ context.Context, _ ...string) error {
	var shared int
	done := make(chan struct{}, 2)
	go func() {
		for i := range 1_000_000 {
			shared = i
		}
		done <- struct{}{}
	}()
	go func() {
		for range 1_000_000 {
			_ = shared
		}
		done <- struct{}{}
	}()
	<-done
	<-done
	return nil
}

func (e *ex) heapdump(_ context.Context, args ...string) error {
	var (
		f   *os.File
		err error
	)
	if len(args) > 0 && args[0] != "" {
		f, err = os.Create(args[0])
	} else {
		f, err = os.CreateTemp("", "rune-heap-*.dump")
	}
	if err != nil {
		return fmt.Errorf("heapdump: create file: %w", err)
	}
	rtdebug.WriteHeapDump(f.Fd())
	if err := f.Close(); err != nil {
		return fmt.Errorf("heapdump: close %q: %w", f.Name(), err)
	}
	_, _ = e.notifications.Notify(browserapi.LevelInfo,
		"heap dump written to %s", f.Name())
	return nil
}

func (e *ex) pprof(_ context.Context, args ...string) error {
	addr := "127.0.0.1:0"
	if len(args) > 0 && args[0] != "" {
		addr = args[0]
	}
	bound, err := debug.StartPProfHTTP(addr)
	if err != nil {
		return fmt.Errorf("pprof: %w", err)
	}
	_, _ = e.notifications.Notify(browserapi.LevelInfo,
		"pprof server listening on http://%s/debug/pprof/", bound)
	return nil
}

func (e *ex) windownew(_ context.Context, args ...string) error {
	orientation := browserapi.OrientationDefault
	if len(args) != 0 {
		switch args[0] {
		case "right":
			orientation = browserapi.OrientationRight
		case "down":
			orientation = browserapi.OrientationBottom
		case "left":
			orientation = browserapi.OrientationLeft
		case "up":
			orientation = browserapi.OrientationTop
		default:
			return fmt.Errorf("invalid orientation argument %q", args[0])
		}
	}
	e.windownewHandler(nil, orientation)
	return nil
}

func (e *ex) echo(_ context.Context, args ...string) error {
	if len(args) == 0 {
		return errors.New("expected one argument with the sequence of keys")
	}
	var keys []echoKey
	for _, arg := range args {
		sub, err := parseEchoKeys(arg)
		if err != nil {
			return fmt.Errorf("invalid syntax: %v", err)
		}
		keys = append(keys, sub...)
	}
	var err error
	keys, err = e.expandEchoRegisters(keys, nil)
	if err != nil {
		return err
	}
	ok := true
	for i := 0; i < len(keys); i++ {
		keyComb := keys[i]
		if keyComb.instructWait {
			ok = ok && e.publishEvent(term.Event{
				Type: term.EventInterrupt,
				UserFunc: func() {
					e.Wait()
				},
			})
			continue
		}
		if keyComb.instructPrompt {
			if i == len(keys)-1 && e.cmd != nil {
				if err := e.closeCommandPrompt(); err != nil {
					return err
				}
				continue
			}
			e.openCommandPrompt()
			continue
		}
		ok = ok && e.publishEvent(term.Event{
			Type: term.EventKey,
			Ch:   keyComb.Ch,
			Mod:  keyComb.Mod,
			Key:  keyComb.Key,
		})
	}
	if !ok {
		return errors.New("could not publish all events to the event loop")
	}
	return nil
}

func (e *ex) expandEchoRegisters(keys []echoKey, stack []string) ([]echoKey, error) {
	ret := make([]echoKey, 0, len(keys))
	for _, key := range keys {
		if key.instructReg == "" {
			ret = append(ret, key)
			continue
		}
		if e.macro != nil && e.macro.IsRecording() && e.macro.RegisterID() == key.instructReg {
			return nil, fmt.Errorf("cannot echo register %q while it is actively being recorded", key.instructReg)
		}
		for _, seen := range stack {
			if seen == key.instructReg {
				cycle := append(append([]string{}, stack...), key.instructReg)
				return nil, fmt.Errorf("recursive register expansion detected: %s", strings.Join(cycle, " -> "))
			}
		}
		data, err := e.clip.Paste(key.instructReg)
		if err != nil {
			return nil, fmt.Errorf("expand register %q: paste register %q: %w", key.instructReg, key.instructReg, err)
		}
		regKeys, err := parseEchoKeys(data.Text)
		if err != nil {
			return nil, fmt.Errorf("expand register %q: parse register %q: %w", key.instructReg, key.instructReg, err)
		}
		expanded, err := e.expandEchoRegisters(regKeys, append(stack, key.instructReg))
		if err != nil {
			return nil, fmt.Errorf("expand register %q: %w", key.instructReg, err)
		}
		ret = append(ret, expanded...)
	}
	return ret, nil
}

func (e *ex) runCommand(cmd string, args []string) (quit bool, err error) {
	if len(args) == 0 {
		line, cerr := strconv.Atoi(cmd)
		if cerr == nil {
			err = e.moveFocusCursor(line - 1)
			return
		}
		return e.exit, e.dispatchCommand(cmd)
	}

	return e.exit, e.dispatchCommand(cmd, args...)
}

func (e *ex) setError(err error) {
	_, _ = e.notifications.Notify(browserapi.LevelError, fmt.Sprintf("%s", err))
}

func (e *ex) handleCommandEvent(ev term.Event) bool {
	if ev.KeyComb() == e.config.CommandEvent {
		e.openCommandPrompt()
		return true
	}
	return false
}

func (e *ex) onFocusChange(inFocus bool) {
	e.comp.Browser().OnFocusChange(inFocus)
	handler, _ := e.comp.Browser().Focus().Content()
	onFocusChangeHandler(handler, inFocus)
}

func (e *ex) handleEvent(ev term.Event) (
	exit, handled bool,
) {
	if ev.Type == term.EventMouse {
		e.editorPrefix = term.KeyComb{}
		_, handled = e.comp.Handle(ev)
		return
	}

	if inFocus := ev.Type == term.EventFocus; inFocus || ev.Type == term.EventUnfocus {
		e.log(log.DebugLevel, "focus event: inFocus: %t", inFocus)
		e.comp.Browser().OnFocusChange(inFocus)
		handler, _ := e.invokeWindow().Content()
		onFocusChangeHandler(handler, inFocus)
		handled = true
		return
	}

	if ev.Type != term.EventKey {
		e.log(log.DebugLevel, "delegating non-key event: %+v", ev)
		_, handled = e.comp.Handle(ev)
		return
	}

	editorPrefix := e.editorPrefix
	e.editorPrefix = term.KeyComb{}

	// If ex is configured with non character
	// command mode trigger event, then this takes
	// precedence over any other event
	if e.config.CommandEvent.Key != 0 || (ev.Ch != 0 && ev.Mod != 0) {
		handled = e.handleCommandEvent(ev)
		if handled {
			return
		}
	}

	keyComb := ev.KeyComb()

	if e.cancelPartialReissue == nil {
		// allow handler to take precedence over key bindings (i.e. vi is in
		// insert mode and some key bindings shouldn't apply)
		// but only do it when the previous event didn't match (i.e. vi `ma`
		// should bind to creating bookmark 'a', so 'a' shouldn't be
		// delegated to handler, otherwise it'll handle it and switch to insert mode.
		_, handled = e.comp.Handle(ev)
		if handled {
			if e.sequencer.IsPrefix(keyComb) {
				e.editorPrefix = keyComb
			}
			return
		}
	}

	var seq thandler.Sequence
	var match thandler.SequenceMatchResult
	switch {
	case editorPrefix != (term.KeyComb{}):
		// The editor declined keyComb after it consumed the prefix, so
		// its pending command is over. A bare keyComb that misses must
		// not start a sequence of its own either: the editor has
		// declined it once, and re-issuing it on a timeout would land
		// in the editor's reset state as a fresh command, as the second
		// g of a gg that cannot move would open Helix's g menu.
		seq = thandler.Sequence{First: editorPrefix, Last: keyComb}
		if _, ok := e.config.CommandSequenceBindings[seq]; ok {
			match = thandler.SequenceMatch
		} else if keyComb.Mod != 0 {
			seq, match = e.sequencer.Sequence(keyComb)
		}
	case e.ctxPartialReissue.Err() == nil:
		// err nil indicates that match is still valid as timer hasn't
		// expired and it was not canceled yet or simply it hasn't even
		// started and this is first event in sequence.
		seq, match = e.sequencer.Sequence(keyComb)
	}

	var cmdsAndArgs [][]string
	var ok bool
	switch match {
	case thandler.SequenceMatch:
		cmdsAndArgs, ok = e.config.CommandSequenceBindings[seq]
		if !ok {
			panic("key sequencer matched but no command configured")
		}
		if e.cancelPartialReissue != nil {
			e.cancelPartialReissue()
			e.cleanPartialReissueState()
		}
	case thandler.SequencePartialMatch:
		if e.cancelPartialReissue == nil {
			// Record the pending prefix so the next key bypasses the
			// editor-first Handle above (see the cancelPartialReissue guard)
			// and reaches the sequencer to complete the sequence.
			e.reissueEvent = ev
			if keyComb.Mod != 0 {
				// A modifier-bearing prefix (e.g. <ctrl-x>) is not ambiguous
				// with plain typed input, so there is nothing to re-issue on
				// a timeout: wait indefinitely for the second key. Use a
				// plain cancelable context with no deadline so
				// ctxPartialReissue.Err() stays nil and never re-issues.
				e.ctxPartialReissue, e.cancelPartialReissue =
					context.WithCancel(context.Background())
				return
			}
			// A bare-character prefix (e.g. vi's `d`) also has a standalone
			// meaning, so set a timer to re-issue it if the user does not
			// complete the sequence before the timer expires.
			e.ctxPartialReissue, e.cancelPartialReissue = context.WithTimeout(
				context.Background(), e.config.SequencerTimeout+reissuePadding)
			waitCtx := e.ctxPartialReissue
			reissueEvent := e.reissueEvent
			go debug.CapturePanicReport(func() {
				<-waitCtx.Done()
				if waitCtx.Err() == context.DeadlineExceeded {
					// timer expired, reissue event because
					// user didn't send a matching key combination.
					e.publishEvent(reissueEvent)
				}
			})
			return
		}
		// this is a re-issue so process normally
		_, handled = e.comp.Handle(ev)
		if handled {
			return
		}
	default:
		if e.cancelPartialReissue != nil {
			err := e.ctxPartialReissue.Err()
			e.cancelPartialReissue()
			e.cleanPartialReissueState()
			// A bare-character prefix (e.g. vi's `d`) also has a standalone
			// meaning, so when the second key does not complete a sequence
			// re-dispatch the prefix right before this event. A
			// modifier-bearing prefix (e.g. <ctrl-x>) has no standalone
			// meaning and is simply dropped.
			if err == nil && e.reissueEvent.KeyComb().Mod == 0 {
				e.log(log.TraceLevel, "no sequence match: re-dispatching previous event %q",
					e.reissueEvent.KeyComb())
				_, _ = e.comp.Handle(e.reissueEvent)
			}
			_, handled = e.comp.Handle(ev)
			if handled {
				return
			}
		}
		cmdsAndArgs, _ = e.comp.CommandKeyBinding(keyComb)
	}

	// if match is a single "" command, then this is effectively unsetting
	// a key binding.
	if len(cmdsAndArgs) == 1 && len(cmdsAndArgs[0]) == 1 && cmdsAndArgs[0][0] == "" {
		cmdsAndArgs = nil
	}

	// dispatch command or sequence of commands
	for _, cmdAndArgs := range cmdsAndArgs {
		quit, err := e.runCommand(cmdAndArgs[0], cmdAndArgs[1:])
		if err != nil {
			e.setError(err)
		}
		handled = true
		if quit {
			return quit, handled
		}
	}

	// If ex is configured with character
	// command mode trigger event (i.e. ':')
	// then we assume that the underlying editor is
	// a modal editor, and so does not handle
	// the command trigger event in its "initial" mode
	// (in vi terms, this would be normal mode).
	handled = e.handleCommandEvent(ev)
	if handled {
		return
	}
	return
}

func (e *ex) resetCommandList(cmd *command.Prompt) {
	cmd.Reset(e.commandList())
}

// commandList returns what the command prompt lists, sorted by name. An
// alias named like a command takes its place, as it does on dispatch.
func (e *ex) commandList() []command.Manual {
	// commands can be registered dynamicall via Editor.Register:
	// compile a new list every time we switch to command mode
	aliases := e.aliasExpander.Aliases()
	shadowed := make(map[string]bool, len(aliases))
	for _, a := range aliases {
		shadowed[a.Name] = true
	}
	var commands []command.Manual
	for _, c := range e.comp.Commands() {
		if shadowed[c.Name] {
			continue
		}
		c.RawArgs = e.rawArgsCommands[c.Name]
		commands = append(commands, c)
	}
	commands = append(commands, aliases...)
	sort.Slice(commands, func(i, j int) bool {
		return commands[i].Name < commands[j].Name
	})
	return commands
}

func (e *ex) openCommandPrompt() {
	e.newCommandPrompt(func(cmd *command.Prompt) {
		e.resetCommandList(cmd)
	})
}

func (e *ex) openCommandHistoryPrompt(_ context.Context, _ ...string) error {
	e.newCommandPrompt(func(cmd *command.Prompt) {
		// The entries dispatch against the manuals, which say which
		// commands take their args as typed.
		e.resetCommandList(cmd)
		cmd.ResetHistory()
	})
	return nil
}

func (e *ex) newCommandPrompt(reset func(*command.Prompt)) {
	// Retire any prompt still installed before building the replacement.
	// Closing the previous floating window runs its onClose callback while
	// e.cmd still refers to the old prompt, so that callback clears the old
	// prompt state and stops the old shader. Detaching here prevents the old
	// window and its cell/undo buffers from leaking and keeps a stale close
	// callback from clobbering the prompt we are about to install.
	if e.cmdWin != nil && !e.cmdWin.Closed() {
		_ = e.cmdWin.Close()
	}
	e.cmdWin = nil
	// A latch left set by the previous prompt must not suppress the
	// first outside click delivered to the new one.
	e.promptMouseDown = false

	commandCfg := command.DefaultConfig()
	commandCfg.NoMarkdown = false
	commandCfg.MaxHistory = e.config.CommandMaxHistory
	commandCfg.HistoryCycleKey = e.config.CommandEvent
	commandCfg.HistoryToggleKey = e.config.CommandHistoryKey
	commandCfg.MatchedTextAttr = e.config.CommandOverlay.MatchedTextAttr
	commandCfg.FocusElementAttr = e.config.CommandOverlay.FocusElementAttr
	commandCfg.ElementAttr = e.config.CommandOverlay.ElementAttr
	commandCfg.ManualAttr = e.config.CommandOverlay.ManualAttr
	commandCfg.DocumentID = commandHistoryDocumentID
	commandCfg.FrameCharSet, _ = e.promptFrameCharSets()
	commandCfg.FrameAttr = e.config.FrameAttr
	commandCfg.ShowManual = e.config.CommandOverlay.ShowManual
	commandCfg.ShowProgressHint = e.config.CommandOverlay.ShowProgressHint
	commandCfg.Sync = e.syncCommandPrompt
	commandCfg.Editor = e.promptEditor
	commandCfg.KeyBindingHint = e.commandPromptCfg.keyBindingHint
	commandCfg.KeyBindingHintAttr = e.commandPromptCfg.keyBindingHintAttr
	commandCfg.KeyBindingHintFocusAttr = e.commandPromptCfg.keyBindingHintFocusAttr
	cmd := command.NewPrompt(e.storage, e, e, e, []command.Manual{}, commandCfg)

	commandHandler := newCommandPromptHandler(cmd, e, func() error {
		err := cmd.Close()
		if cmd == e.cmd {
			e.cmd = nil
			e.stopPromptShader()
		}
		return err
	})
	reset(cmd)

	e.cmdWin = e.cmdV.C.Floating(commandHandler,
		browserapi.FloatingConfig{
			Offset:    term.Coordinates{Y: int(float64(e.height) * 0.2)},
			Alignment: component.AlignmentHorizontallyCentered,
		})
	e.cmd = cmd
	if e.commandPromptCfg.shader.enabled {
		e.startPromptShader()
	}
}

func (e *ex) handlePrompt(ev term.Event) (exit, handled bool) {
	if ev.Type == term.EventMouse {
		switch ev.Key {
		case term.MouseLeft, term.MouseMiddle, term.MouseRight:
			press := !e.promptMouseDown
			e.promptMouseDown = true
			if press && e.promptClickOutside(ev) {
				if err := e.closeCommandPrompt(); err != nil {
					e.setError(err)
				}
				return false, true
			}
		case term.MouseRelease:
			e.promptMouseDown = false
		}
		_, handled = e.cmdV.Handle(ev)
		return
	}

	// special handling of paste on prompt via key binding
	// which is the only keybinding that we want to enable while
	// prompt is active.
	if ev.Type != term.EventKey {
		_, handled = e.cmdV.Handle(ev)
		return
	}

	cmdsAndArgs, ok := e.comp.CommandKeyBinding(ev.KeyComb())
	if ok && len(cmdsAndArgs[0]) == 1 && cmdsAndArgs[0][0] == cmdClipboardPaste {
		err := e.pasteFromClipboard(context.Background())
		if err != nil {
			_, _ = e.Browser().Notify(browserapi.LevelError, "%v", err)
		}
		return
	}

	_, handled = e.cmdV.Handle(ev)
	return
}

// Handle satisfies tui.Handler.
func (e *ex) Handle(ev term.Event) (exit, handled bool) {
	exit, handled = e.container.Handle(ev)
	if handled {
		return
	}
	if e.cmd != nil {
		_, handled = e.handlePrompt(ev)
	} else {
		_, handled = e.handleEvent(ev)
		currFocus, _ := e.comp.Focus()
		if e.fullscreenID != 0 && currFocus.WindowID() != e.fullscreenID {
			_ = e.windowtogglemaximize(context.Background())
		}
	}
	return e.exit, handled
}

// Cursor satisfies tui.Handler.
func (e *ex) Cursor() (
	pos term.Coordinates, style term.CursorStyle, show bool,
) {
	pos, style, show = e.focusHandler().Cursor()
	if show && e.cmd == nil && e.loading.covers(pos) {
		show = false
	}
	return
}

// Selection satisfies tui.Handler.
func (e *ex) Selection() (string, bool) {
	return e.focusHandler().Selection()
}

// windowRows satisfies windowRows: the rows this workspace's windows
// occupy, which exclude the bars laid out around them.
func (e *ex) windowRows() (top, rows int) {
	b := e.comp.Browser()
	_, height := b.WindowManagerSize()
	return b.WindowManagerPosition().Y, height
}

// setRightInset resizes the column reserved along the right edge, both
// in the editor layout and for the notifications floating over it.
func (e *ex) setRightInset(cells int) {
	e.comp.SetRightInset(cells)
	e.container.SetRightInset(cells)
	e.Resize(e.width, e.height)
}

// Resize satisfies tui.Component
func (e *ex) Resize(width, height int) {
	e.height = height
	e.width = width
	e.tasks.SetMaxWidthHeight(width, height)
	e.terminals.resize(width, height)
	e.container.Resize(width, height)
	// if a top bar is added we don't reposition
	// command window until the next resize, but that's
	// acceptable because bars are added once
	offset := e.comp.WindowManagerPosition()
	e.cmdV.Move(offset)

	// set correct width and height for dynamically resized
	// components
	width = max(0, width-offset.X)
	height = max(0, height-offset.Y)
	e.cmdV.Resize(width, height)
	if e.promptShader != nil {
		e.promptShader.Resize(e.width, e.height)
	}
}

// Draw satisfies tui.Component
func (e *ex) Draw(w term.Writer) {
	switch {
	case e.cmd == nil:
		e.container.Draw(w)
		e.loading.draw(w, e.loadingArea())
	case e.promptShader != nil:
		e.promptShader.Draw(w)
	default:
		e.drawCmdPrompt(w)
	}
}

// setThemeColors stores the live theme colours. The default attributes go
// to the browser window manager so grayscale dimming (both the
// unfocused-window path and the command prompt) resolves a ColorDefault
// foreground against the current theme. The focus background colour
// restyles the focus window and the command prompt where the config sets
// no focus background.
func (e *ex) setThemeColors(c ThemeColors) {
	e.defAttr = c.Default
	e.comp.Browser().SetDefaultAttr(c.Default)
	if c.FocusBackground == e.themeFocusBg {
		return
	}
	e.themeFocusBg = c.FocusBackground
	e.comp.Browser().SetBackgrounds(e.config.Config.WindowManagerConfig.Background, e.focusBackground())
	e.cmdV.C.SetBackgrounds(e.promptBackground(), nil)
}

func (e *ex) drawCmdPrompt(w term.Writer) {
	// temporarily disable auto-dimming based on focus so we
	// can pass a DimWriter below and dim everything.
	prev := e.comp.SetDim(false)
	defer e.comp.SetDim(prev)
	// The prompt takes the focus background, so no window under it
	// keeps the look of the focus.
	if e.promptTakesFocusBackground() {
		prev := e.comp.SetFocusStyle(false)
		defer e.comp.SetFocusStyle(prev)
	}

	if e.config.Config.Dim {
		if e.config.Config.BW {
			e.container.Draw(tterm.BWWriter(w, e.defAttr))
		} else {
			e.container.Draw(tterm.DimWriter(w))
		}
	} else {
		e.container.Draw(w)
	}
	e.cmdV.C.DrawWindow(e.cmdWin, &component.VirtualWriter{
		Writer: w,
		Offset: e.cmdV.Position(),
		Height: e.cmdV.Height(),
		Width:  e.cmdV.Width(),
	})
}

func (e *ex) startPromptShader() {
	if e.promptShader != nil {
		_ = e.promptShader.Close()
		e.promptShader = nil
	}
	// cmdWin.Position is relative to the inner browser's window
	// manager, so reaching screen coordinates requires stacking
	// the editor's outer window-manager origin (cmdV.Position)
	// and the inner browser's wm origin.
	wmOff := e.cmdV.C.WindowManagerPosition()
	offset := e.cmdV.Position()
	offset.X += wmOff.X
	offset.Y += wmOff.Y
	_, radar := e.promptFrameCharSets()
	e.promptShader = newPromptShader(
		radar, e.config.FrameAttr, e.commandPromptCfg.separator,
		e.cmdWin, offset, drawFunc(e.drawCmdPrompt), e,
		e.commandPromptCfg.shader,
	)
	e.promptShader.Resize(e.width, e.height)
}

// stopPromptShader tears down any live promptShader. Safe to call
// when none is set.
func (e *ex) stopPromptShader() {
	if e.promptShader == nil {
		return
	}
	_ = e.promptShader.Close()
	e.promptShader = nil
}

// promptClickOutside reports whether ev lands outside the command
// prompt's screen rect. cmdWin.Position() is relative to the inner
// browser's window manager, so reaching screen coordinates requires
// stacking the editor's outer window-manager origin (cmdV.Position)
// and the inner browser's wm origin, mirroring startPromptShader.
func (e *ex) promptClickOutside(ev term.Event) bool {
	if e.cmdWin == nil || e.cmdWin.Closed() {
		return false
	}
	width, height := e.cmdWin.Width(), e.cmdWin.Height()
	if width <= 0 || height <= 0 {
		return false
	}
	pos := e.cmdWin.Position()
	wmOff := e.cmdV.C.WindowManagerPosition()
	off := e.cmdV.Position()
	pos.X += off.X + wmOff.X
	pos.Y += off.Y + wmOff.Y
	return ev.MouseX < pos.X || ev.MouseY < pos.Y ||
		ev.MouseX >= pos.X+width || ev.MouseY >= pos.Y+height
}

// closeCommandPrompt dismisses the command prompt if one is open. It is
// a no-op otherwise. Closing the floating window runs the prompt's
// onClose callback, which clears e.cmd and stops the shader; the direct
// e.cmd.Close() fallback covers the rare case where the window is
// already gone. Callers dispatching a command that opens its own prompt
// use this first so the new surface is not hidden behind the
// always-on-top command prompt overlay.
func (e *ex) closeCommandPrompt() error {
	if e.cmd == nil {
		return nil
	}
	if e.cmdWin != nil && !e.cmdWin.Closed() {
		return e.cmdWin.Close()
	}
	return e.cmd.Close()
}

// Editor returns the underlying Editor implementation.
func (e *ex) Editor() text.Editor {
	return e.editorObserver
}

// Browser returns the underlying browser.Browser implementaiton.
func (e *ex) Browser() browser.Browser {
	return &e.comp
}

// Close closes the resources associated with this browser.
func (e *ex) Close() (ret error) {
	if e.closed {
		return nil
	}
	e.closed = true
	e.bgCancel()
	e.sequencer.Reset()
	e.stopTerminal()
	if e.diffview != nil {
		// before the browser closes: the review removes its tabs
		_ = e.diffview.Close()
	}
	if err := e.comp.Close(); err != nil {
		ret = multierror.Append(ret, err)
	}
	if e.cancelPartialReissue != nil {
		e.cancelPartialReissue()
		e.cleanPartialReissueState()
	}
	// we do not call Close on terminal when window is closed
	if e.companionTerminal != nil {
		_ = e.companionTerminal.Close()
		e.companionTerminal = nil
	}
	if err := e.terminals.close(); err != nil {
		ret = multierror.Append(ret, err)
	}
	if e.companionConsole != nil {
		_ = e.companionConsole.Close()
		e.companionConsole = nil
		e.companionConsoleURI = workspaceapi.URI{}
	}
	if e.fileExplorerHandler != nil {
		if err := e.fileExplorerHandler.closeEditor(); err != nil {
			ret = multierror.Append(ret, err)
		}
		e.fileExplorerHandler = nil
	}
	if err := e.closeCommandPrompt(); err != nil {
		ret = multierror.Append(ret, err)
	}
	e.stopPromptShader()
	e.loading.close()
	if e.graphics != nil {
		if err := e.graphics.Close(); err != nil {
			ret = multierror.Append(ret, err)
		}
		e.graphics = nil
	}
	if err := e.container.Close(); err != nil {
		ret = multierror.Append(ret, err)
	}
	return ret
}

func (e *ex) cleanPartialReissueState() {
	e.cancelPartialReissue = nil
	e.ctxPartialReissue = context.Background()
}

func (e *ex) frameGraphics() *tcomponent.FrameGraphics {
	if e.graphics == nil {
		e.graphics = tcomponent.NewFrameGraphics(
			e.config.Config.WindowManagerConfig.FrameGraphicsImages, e)
	}
	return e.graphics
}

// loadingArea returns the cells of the windows, in the middle of which
// the card of what e waits for goes, or none while a prompt, which goes
// there too, waits for the user.
func (e *ex) loadingArea() image.Rectangle {
	b := e.comp.Browser()
	if b.Prompting() {
		return image.Rectangle{}
	}
	pos := b.WindowManagerPosition()
	width, height := b.WindowManagerSize()
	return image.Rect(pos.X, pos.Y, pos.X+width, pos.Y+height)
}

// loadingCardStyle draws the card of what e waits for as its prompts are.
func (e *ex) loadingCardStyle() loadingCardStyle {
	s := loadingCardStyle{
		frameAttr: e.config.FrameAttr, attr: e.config.PromptConfig.BackgroundAttr, defAttr: e.defAttr,
	}
	wm := e.config.WindowManagerConfig
	if !wm.Frame {
		return s
	}
	frame := e.config.FrameCharSet
	if wm.FloatingFrameCharSet != nil {
		frame = *wm.FloatingFrameCharSet
	}
	s.frame = &frame
	if !frame.Graphics.Empty() {
		s.graphics = e.frameGraphics()
	}
	return s
}

// setPendingTabEffect plays effect over the tabs that wait for their
// extension, as it plays over the loading card, after the same delay: none
// without a Shader or a Kage.
func (e *ex) setPendingTabEffect(effect thandler.TabEffect, reveal pendingTabRevealConfig) {
	pending := text.PendingTabEffect{Delay: loadingCardDelay}
	if effect.Shader != "" || effect.Kage != nil {
		pending.Play = func(root tui.Component) browser.ComponentCloser {
			return playEffect(effect, root, e.defAttr, e)
		}
	}
	if reveal.kage != nil {
		pending.Reveal = func(from, live tui.Component, width, height int) browser.TabReveal {
			// The pending texture is valid only until the next device draw.
			buf := cell.NewBufferWriter(gshader.ContextWithReplay(context.Background()), width, height)
			from.Draw(buf)
			kept := shader.Snapshot{Cells: buf.RawCells(), Images: buf.Images()}.Copied(e.defAttr)
			previous := gshader.Cells(&gshader.Snapshot{Cells: kept.Cells, Images: kept.Images}, term.NewImageID())
			return gshader.New(resizedElsewhere{live}, reveal.kage.shader(previous), gshader.Config{
				FPS: reveal.fps, Duration: reveal.duration, Interrupter: e, OnError: reveal.kage.onError,
			})
		}
	}
	e.comp.PendingTabs().SetEffect(pending)
}

// promptFrameCharSets returns the charset the command prompt draws its frame
// with, and the one whose runes its radar shades.
func (e *ex) promptFrameCharSets() (frame, radar component.FrameCharSet) {
	if cs := e.commandPromptCfg.frameCharSet; cs != nil {
		return *cs, *cs
	}
	return e.config.FrameCharSet, e.config.FocusFrameCharSet
}

// restyle draws e with s from the next Draw on, as browser.Component.Restyle
// does, and the command prompts it opens later, with their colours and
// animation, and its notifications, open and later, and its editor status
// bars, open and later. Its frames, prompt buttons and notifications take
// their images from the HUD's cache again, and its terminals, open and
// later, ring the bell with s's sound.
func (e *ex) restyle(s hudStyle) {
	e.config.Config = e.config.Config.Restyled(s.browser)
	e.config.CommandOverlay = s.commandOverlay
	e.commandPromptCfg.frameCharSet = s.commandPromptFrame
	e.commandPromptCfg.separator = s.commandPromptSeparator
	e.commandPromptCfg.shader = s.commandPromptShader
	e.loading.cfg = s.loadingDiffview
	e.setPendingTabEffect(s.pendingTab, s.pendingTabReveal)
	if e.emulatorConfig.BellSound != nil {
		e.emulatorConfig.BellSound.Store(new(s.bellSound))
	}
	// Reloaded first: the tab bars take their images from the graphics
	// as they are restyled.
	for _, g := range []*tcomponent.FrameGraphics{
		e.comp.Browser().FrameGraphics(), e.cmdV.C.FrameGraphics(), e.graphics,
	} {
		if g != nil {
			g.Reload()
		}
	}
	style := s.browser
	style.WindowManager.FocusBackground = e.focusBackground()
	e.comp.Browser().Restyle(style)
	cmdStyle := style
	cmdStyle.WindowManager = e.promptWindowManager(cmdStyle.WindowManager)
	e.cmdV.C.Restyle(cmdStyle)
	e.container.Restyle(s.notifications)
	if e.statusBars != nil {
		e.statusBars.Restyle(s.statusBar)
	}
}

// focusBackground returns the background of the window holding the focus
// style: the config's focus background, or else, while the theme has a
// focus background colour, the normal background in that colour, or else
// nil for the normal background. So a theme colours the focus window
// only when the config sets none of the focus background keys.
func (e *ex) focusBackground() *tcomponent.WindowBackground {
	wm := e.config.Config.WindowManagerConfig
	if wm.FocusBackground != nil || e.themeFocusBg == term.ColorDefault {
		return wm.FocusBackground
	}
	bg := wm.Background
	bg.Attr.Bg = e.themeFocusBg
	return &bg
}

// promptWindowManager returns cfg for the browser of the command prompt,
// whose window draws promptBackground.
func (e *ex) promptWindowManager(cfg thandler.WindowManagerConfig) thandler.WindowManagerConfig {
	cfg.Background = e.promptBackground()
	cfg.FocusBackground = nil
	return cfg
}

// promptBackground returns the background of the command prompt's window:
// the colours of the focus background, without its images, and no
// background without one.
func (e *ex) promptBackground() tcomponent.WindowBackground {
	var bg tcomponent.WindowBackground
	if fb := e.focusBackground(); fb != nil {
		bg.Attr = fb.Attr
	}
	return bg
}

// promptTakesFocusBackground reports whether the command prompt takes
// the colours of the focus background, as promptBackground gives them.
func (e *ex) promptTakesFocusBackground() bool {
	return e.promptBackground().Attr != (term.Attributes{})
}

// promptInside returns the colour inside the command prompt's frame:
// that of its elements, or else the focus background's it takes.
func (e *ex) promptInside() term.Color {
	if bg := e.config.CommandOverlay.ElementAttr.Bg; bg != term.ColorDefault {
		return bg
	}
	return e.promptBackground().Attr.Bg
}

// restyleChats gives e's acp chats, open and later, the status bar and
// compose box frame of the Rune Agent chat settings in cfg.
func (e *ex) restyleChats(cfg map[string]any) {
	if e.acpChats == nil {
		return
	}
	e.acpChats.Restyle(ideConfig{cfg: cfg, errors: make(map[string]error)}.agentChatConfig())
}

// stopTerminal releases the pty-resize worker. It is safe to call on a
// partially constructed ex and more than once.
func (e *ex) stopTerminal() {
	if e.terminal != nil {
		e.terminal.Close()
	}
}

func (e *ex) focusHandler() tui.Handler {
	if e.cmd != nil && !e.isPromptDispatch {
		return &e.cmdV
	}
	return e.comp.Browser()
}

type pluginAdapter struct {
	pluginHandler
}

// statusReporter is content showing a program that reports its
// statuses under a uri of its own, rather than that of the content.
type statusReporter interface {
	StatusURI() workspaceapi.URI
}

func (h *pluginAdapter) StatusURI() workspaceapi.URI {
	if r, ok := h.pluginHandler.(statusReporter); ok {
		return r.StatusURI()
	}
	return workspaceapi.URI{}
}

type workspaceExecutorAdapter struct {
	e schemeapi.Executor
}

func (a workspaceExecutorAdapter) Start(
	ctx context.Context, cmd workspaceapi.Cmd,
) (workspaceapi.Pid, error) {
	return a.e.StartCommand(ctx, cmd)
}

func (a workspaceExecutorAdapter) Signal(
	pid workspaceapi.Pid, sig syscall.Signal,
) error {
	return a.e.Signal(pid, sig)
}

func (a workspaceExecutorAdapter) LookPath(
	ctx context.Context, name, dir string,
) (string, error) {
	return a.e.LookPath(ctx, name, dir)
}

func (a workspaceExecutorAdapter) Close() error {
	return a.e.Close()
}

func (h *pluginAdapter) Close() error {
	// ephemeral handlers are closed when focus changes
	// in component. So adding the following line here
	// should handle all cases
	defer h.pluginHandler.OnFocusChange(false)

	return h.pluginHandler.Close()
}

type tabSubscriber ex

func (e *tabSubscriber) OnFocus(t *browser.Tab) {
	onFocusChangeTab(t, true)
}

func (e *tabSubscriber) OnFree(t *browser.Tab) {
	onFocusChangeTab(t, false)
}

type windowSubscriber ex

func (e *windowSubscriber) OnFocus(prev, curr thandler.Window) {
	onFocusChange(prev, false)
	onFocusChange(curr, true)
}

func onFocusChange(win thandler.Window, isInFocus bool) {
	if win == (thandler.Window{}) {
		return
	}

	onFocusChangeHandler(win.Content(), isInFocus)
}

func onFocusChangeHandler(handler tui.Handler, isInFocus bool) {
	if t, ok := handler.(*browser.Tab); ok {
		onFocusChangeTab(t, isInFocus)
		return
	}

	// if it's not a tab, it can be either an internal browser type
	// (through handler.Window, which doesn't unwrap) or directly through browser
	// which doesn unwrap the internal browser handler.
	attempts := make([]tui.Handler, 1, 2)
	attempts[0] = handler

	internal, ok := handler.(interface{ Content() browserapi.Handler })
	if ok {
		attempts = append(attempts, internal.Content())
	}
	for _, content := range attempts {
		if t, ok := content.(*pluginAdapter); ok {
			t.pluginHandler.OnFocusChange(isInFocus)
			return
		}
		if t, ok := content.(companionTerminalHandler); ok {
			t.vth.OnFocusChange(isInFocus)
			return
		}
	}
}

func onFocusChangeTab(t *browser.Tab, isInFocus bool) {
	emulator, ok := t.Handler().(vte.View)
	if !ok {
		return
	}
	emulator.OnFocusChange(isInFocus)
}

var _ component.Scrollable = companionTerminalHandler{}
var _ vte.View = companionTerminalHandler{}

func (e *ex) fileExplorerHandlerInFocus() (*fileExplorerHandler, bool) {
	if e.fileExplorerWin == nil || e.fileExplorerWin.Closed() {
		return nil, false
	}
	focus, _ := e.comp.Focus()
	if focus != e.fileExplorerWin {
		return nil, false
	}
	content, err := focus.Content()
	if err != nil {
		return nil, false
	}
	h, ok := content.(*fileExplorerHandler)
	return h, ok
}

// Aids in ensure that Close is not called when window is closed:
// session should remain open as long as this workspace is not closed.
// Also ensures that we can identify companionTerminal on window focus
// change to deliver on focus calls to underlying vte.Handler
type companionTerminalHandler struct {
	browser.Floating
	vth vte.View
}

// SeekUp satisfies component.Scrollable.
func (c companionTerminalHandler) SeekUp() bool {
	return c.vth.SeekUp()
}

// SeekDown satisfies component.Scrollable.
func (c companionTerminalHandler) SeekDown() bool {
	return c.vth.SeekDown()
}

// SeekOffset satisfies component.Scrollable.
func (c companionTerminalHandler) SeekOffset() int {
	return c.vth.SeekOffset()
}

// MaxSeekOffset satisfies component.Scrollable.
func (c companionTerminalHandler) MaxSeekOffset() int {
	return c.vth.MaxSeekOffset()
}

func (c companionTerminalHandler) ID() vte.ID {
	return c.vth.ID()
}

func (c companionTerminalHandler) OnFocusChange(inFocus bool) {
	c.vth.OnFocusChange(inFocus)
}

func (c companionTerminalHandler) SetDefaultAttributes(attr term.Attributes) {
	c.vth.SetDefaultAttributes(attr)
}

func (c companionTerminalHandler) Snapshot() (vte.Snapshot, error) {
	return c.vth.Snapshot()
}

func (c companionTerminalHandler) RestoreFromSnapshot(snapshot vte.Snapshot) error {
	return c.vth.RestoreFromSnapshot(snapshot)
}

func (c companionTerminalHandler) IsComplete() bool {
	return c.vth.IsComplete()
}

func (c companionTerminalHandler) URI() workspaceapi.URI {
	return c.vth.URI()
}

func (c companionTerminalHandler) Title() string {
	return c.vth.Title()
}

func (c companionTerminalHandler) UsedAlternateBuffer() bool {
	return c.vth.UsedAlternateBuffer()
}

func (c companionTerminalHandler) ClearPrimaryBuffer() bool {
	return c.vth.ClearPrimaryBuffer()
}

func (c companionTerminalHandler) ExitErr() error {
	return c.vth.ExitErr()
}

func (c companionTerminalHandler) CursorAtScroll() term.Coordinates {
	return c.vth.CursorAtScroll()
}

func (c companionTerminalHandler) Close() error {
	return nil
}

// openMarkdownFloating renders md as a read-only markdown view in a
// centered floating window pinned to a fixed width. It is shared by the
// cheatsheet and keybindings commands so both views line up. md has no
// file to resolve paths against, so it shows only https images.
func (e *ex) openMarkdownFloating(md, title string, width int) error {
	mdCfg := e.config.Markdown
	mdCfg.HeaderPrefix = false
	if storage := e.config.MarkdownImageStorage; storage != nil {
		mdCfg.ImagesConfig = markdown.ImagesConfig{
			Storage:     storage,
			Interrupter: browser.EventPublisherInterrupter(e.Browser()),
		}
	}
	mdComp, err := markdown.NewWithConfig(md, mdCfg)
	if err != nil {
		return fmt.Errorf("new markdown component: %w", err)
	}
	mdh := hmarkdown.New(mdComp, hmarkdown.WithOnLinkClick(e.onLinkClick))
	span := handler.NewSpan(mdh, component.SpanConfig{
		PadHorizontal:    2,
		ContentAlignment: component.AlignmentCentered,
	})

	view := markdownFloating{Floating: span, md: mdh, width: width}
	h := browser.FuncScrollableFloatingHandler(view, mdh.Close)
	_, err = e.comp.Floating(h, browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
		Title:     title,
	})
	return err
}

// markdownFloating pins a padded markdown view to a fixed width. The
// padding Span does not pass on the markdown's scroll position, which
// the window frame needs to draw a scroll bar, so it comes from md.
type markdownFloating struct {
	handler.Floating
	md    *hmarkdown.Handler
	width int
}

func (m markdownFloating) Dimensions() (int, int) {
	_, h := m.Floating.Dimensions()
	return m.width, h
}

func (m markdownFloating) SeekUp() bool       { return m.md.SeekUp() }
func (m markdownFloating) SeekDown() bool     { return m.md.SeekDown() }
func (m markdownFloating) SeekOffset() int    { return m.md.SeekOffset() }
func (m markdownFloating) MaxSeekOffset() int { return m.md.MaxSeekOffset() }

// cheatsheet renders a keys-first cheatsheet from the user's resolved key
// bindings and editor mode and opens it as a read-only markdown view in a
// centered floating window.
func (e *ex) cheatsheet(_ context.Context, _ ...string) error {
	md, err := renderCheatsheet(e.config, e.editorModeModal, e.editorMode, e.editorAutoSave)
	if err != nil {
		return err
	}
	return e.openMarkdownFloating(md, "Cheatsheet", cheatsheetWidth)
}

// keybindings renders the user's currently configured key bindings as a
// Markdown table and opens it in a centered floating window, mirroring
// the cheatsheet view.
func (e *ex) keybindings(_ context.Context, _ ...string) error {
	md, err := renderKeyBindings(
		e.config, e.comp.Commands(), e.editorMode, runtime.GOOS, e.metaKey)
	if err != nil {
		return err
	}
	return e.openMarkdownFloating(md, "Key bindings", keybindingsWidth)
}

// sponsors fetches the sponsor list off the event loop and opens it in
// a floating window once it arrives. If it cannot be fetched, the page
// still opens with the tiers and open slots, as the website does.
func (e *ex) sponsors(_ context.Context, _ ...string) error {
	if e.sponsorsURL == "" {
		return errors.New("sponsors: no sponsor list is configured")
	}
	go debug.CapturePanicReport(func() {
		resp, err := fetchSponsors(e.bgCtx, http.DefaultClient, e.sponsorsURL)
		if err != nil {
			log.WithError(err).Warn("sponsors: show page without sponsors")
		}
		md, err := renderSponsors(resp)
		if err != nil {
			log.WithError(err).Error("sponsors: render")
			return
		}
		e.sched(func() {
			if e.closed {
				return
			}
			if err := e.openMarkdownFloating(md, "Sponsors", sponsorsWidth); err != nil {
				log.WithError(err).Error("sponsors: open window")
			}
		})
	})
	return nil
}

func (e *ex) gitshow(ctx context.Context, _ ...string) error {
	_, err := e.openGitshow(ctx)
	return err
}

func (e *ex) openGitshow(ctx context.Context) (text.Handler, error) {
	uri, h, ok := e.handlerInFocus()
	if !ok {
		return nil, errors.New("gitshow: no file in focus")
	}
	rel := workspaceapi.RelPath(e.workspaceURI, uri)
	// The diff is computed against disk, so a dirty buffer would make
	// the popup and the gutter marks describe different bytes.
	if dirty, _ := e.comp.IsDirty(uri); dirty {
		return nil, fmt.Errorf(
			"gitshow: %s has unsaved changes; write it first", rel)
	}
	diff, err := e.svc.Diff(ctx, uri)
	if err != nil {
		return nil, fmt.Errorf("gitshow: diff %s: %w", rel, err)
	}
	content, err := readFile(e.workspace, uri)
	if err != nil {
		return nil, fmt.Errorf("gitshow: read %s: %w", rel, err)
	}
	hunks := vctrl.UnifiedHunks(diff, content, gitshowContextLines)
	if len(hunks) == 0 {
		// A service with nothing to report returns an empty FileDiff
		// and no error, so this is the only place it surfaces.
		return nil, fmt.Errorf("gitshow: no changes in %s", rel)
	}

	buf, anchors := vctrl.UnifiedBuffer(hunks, rel, rel)
	// The real file URI, so snippets parse as the file's language
	// rather than as a diff.
	vctrl.HighlightSnippets(ctx, buf.RawCells(),
		vctrl.UnifiedSnippets(hunks, anchors, uri), e.parser, gitshowGutter)

	diffURI, err := e.gitshowURI(rel)
	if err != nil {
		return nil, fmt.Errorf("gitshow: %w", err)
	}
	edh, err := e.ed.Edit(text.WithBars(ctx, text.BarOptions{
		DisableAuxBar:   true,
		DisableIconsBar: true,
		StatusBar: &text.StatusBarOverride{
			Workspace:  gitshowBaseURI(),
			GitService: gitshowService{Service: e.svc, file: uri, diff: diff},
		},
	}), diffURI, buf, true /* readOnly */, false)
	if err != nil {
		return nil, fmt.Errorf("gitshow: open editor: %w", err)
	}

	edh.SetLocationList(textapi.LocationPriorityInfo, gitshowLocationList,
		textapi.LocationSlice(gitshowLocations(
			hunks, anchors, gitshowLabel(ctx, e.svc, uri))))
	edh.SetCursorAtScroll(term.Coordinates{
		Y: anchors[gitshowSeek(hunks, h.CursorAtScroll().Y+1)].Row,
	})

	bhandler := browser.FuncHandler(
		gitshowKeyHandler(edh, e.editorModeModal), edh.Close)
	_, err = e.comp.Floating(
		browser.FuncFloating(bhandler, func() (int, int) {
			w, height := edh.Dimensions()
			// dimensions does not account for the row the editors
			// draw the cursor's location message over.
			return min(w, gitshowMaxWidth), height + 1
		}),
		browserapi.FloatingConfig{
			Alignment: component.AlignmentCentered,
			Title:     "git diff · " + rel,
		})
	if err != nil {
		return nil, errors.Join(
			fmt.Errorf("gitshow: open window: %w", err), edh.Close())
	}
	return edh, nil
}

func (e *ex) gitshowURI(rel string) (workspaceapi.URI, error) {
	e.gitshowSeq++
	joined := workspaceapi.Join(gitshowBaseURI(), rel+".diff")
	return workspaceapi.ParseURI(
		fmt.Sprintf("%s?n=%d", joined.String(), e.gitshowSeq))
}

// setStatusWindow records win as showing what reports a status at uri.
// It must be called on the host event loop.
func (e *ex) setStatusWindow(uri workspaceapi.URI, win browser.Window) {
	if e.statusWindows == nil {
		e.statusWindows = make(map[string]browser.Window)
	}
	maps.DeleteFunc(e.statusWindows, func(_ string, w browser.Window) bool { return w.Closed() })
	e.statusWindows[uri.String()] = win
}
