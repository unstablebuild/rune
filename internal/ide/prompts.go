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
	"os"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/ide/defsearch"
	"unstable.build/rune/internal/ide/fuzzysearch"
	"unstable.build/rune/internal/ide/idehistory"
	"unstable.build/rune/internal/ide/idetask"
	"unstable.build/rune/internal/ide/regexsearch"
	"unstable.build/rune/internal/ide/semanticsearch"
	"unstable.build/rune/internal/workspace"
)

const (
	yesOpt       = "    Yes    "
	noOpt        = "    No    "
	cancelOpt    = "    Cancel    "
	detachOpt    = "    Detach    "
	terminateOpt = "    Terminate    "
)

var yesNoKeyCombs = []term.KeyComb{{Ch: 'y'}, {Ch: 'n'}}

// noYesKeyCombs keeps the same option letters for prompts that list the
// safe option first: bindings select options by position.
var noYesKeyCombs = []term.KeyComb{{Ch: 'n'}, {Ch: 'y'}}

var cancelDetachTerminateKeyCombs = []term.KeyComb{{Ch: 'c'}, {Ch: 'd'}, {Ch: 't'}}

func (h *workspaceManagerHandler) openRestorePrompt(
	ex *ex,
	workspaceURI workspaceapi.URI,
	state idehistory.State,
) {
	promptHandler := newOpenRestorePromptHandler(
		h, ex, workspaceURI, state, yesOpt, noOpt,
	).(*openRestorePromptHandler)
	promptWindow := ex.comp.Prompt(
		"Do you want to **restore** the previous session?",
		[]string{yesOpt, noOpt},
		yesNoKeyCombs,
		promptHandler,
	)
	promptHandler.promptWindow = promptWindow
}

func newOpenRestorePromptHandler(
	wm *workspaceManagerHandler,
	ex *ex,
	workspaceURI workspaceapi.URI,
	state idehistory.State,
	restoreCwdOption, noRestoreOption string,
) handler.PromptHandler {
	return &openRestorePromptHandler{
		wm:               wm,
		ex:               ex,
		workspaceURI:     workspaceURI,
		state:            state,
		restoreCwdOption: restoreCwdOption,
		noRestoreOption:  noRestoreOption,
	}
}

type openRestorePromptHandler struct {
	wm               *workspaceManagerHandler
	ex               *ex
	workspaceURI     workspaceapi.URI
	promptWindow     browser.Window
	state            idehistory.State
	restoreCwdOption string
	noRestoreOption  string
}

func (h *openRestorePromptHandler) OnSelect(idx int, option string) {
	// close so if invokeWindow is Closed (called from another prompt)
	// Focus() does not return the Prompt window
	if h.promptWindow != nil {
		_ = h.promptWindow.Close()
	}

	var err error

	switch option {
	case h.restoreCwdOption:
		err = h.wm.restorePreviousSession(h.ex, h.workspaceURI, h.state)
	case h.noRestoreOption:
		err = h.wm.state.ClearWorkspaceState(
			context.Background(), h.workspaceURI)
	}

	if err != nil {
		_, _ = h.wm.empty.Browser().Notify(browserapi.LevelError, "%s", err.Error())
	}
}

func (h *openRestorePromptHandler) OnClose() error {
	return nil
}

func (h *workspaceManagerHandler) openReopenSessionPrompt(
	ex *ex, targets []idehistory.SessionWorkspace, focused workspaceapi.URI,
) {
	promptHandler := &reopenSessionPromptHandler{wm: h, targets: targets, focused: focused}
	promptHandler.promptWindow = ex.comp.Prompt(
		h.reopenSessionPromptMessage(targets),
		[]string{yesOpt, noOpt},
		yesNoKeyCombs,
		promptHandler,
	)
}

func (h *workspaceManagerHandler) reopenSessionPromptMessage(
	targets []idehistory.SessionWorkspace,
) string {
	var msg strings.Builder
	msg.WriteString("Do you want to **open** the following workspaces " +
		"from your last session?\n")
	for _, w := range targets {
		msg.WriteString("\n- " + h.workspaceDisplayPath(w.URI))
	}
	return msg.String()
}

type reopenSessionPromptHandler struct {
	wm           *workspaceManagerHandler
	promptWindow browser.Window
	targets      []idehistory.SessionWorkspace
	// focused is the workspace focused in the previous session, which
	// may be open already.
	focused workspaceapi.URI
}

func (h *reopenSessionPromptHandler) OnSelect(idx int, option string) {
	if h.promptWindow != nil {
		_ = h.promptWindow.Close()
	}
	if option == yesOpt {
		h.wm.reopenSessionWorkspaces(h.targets, h.focused)
		return
	}
	// Overwrite the declined snapshot with what is actually open, so the
	// offer is not repeated on the next start.
	h.wm.persistLastSession()
}

func (h *reopenSessionPromptHandler) OnClose() error {
	return nil
}

func (h *workspaceManagerHandler) openConfirmExitPrompt(
	ex *ex, hasDirtyFilesOpen bool, runningTerminals int,
) {

	promptText := "Are you sure you want to **exit**?"

	switch {
	case runningTerminals == 1:
		promptText = "A detached terminal is running a program, " +
			"which exiting ends. " + promptText
	case runningTerminals > 1:
		promptText = fmt.Sprintf("%d detached terminals are running programs, "+
			"which exiting ends. ", runningTerminals) + promptText
	}
	if hasDirtyFilesOpen {
		promptText = "There are open files with changes pending to be written. " +
			promptText
	}

	promptHandler := &openConfirmExitPromptHandler{wm: h}
	promptWindow := ex.comp.Prompt(
		promptText,
		[]string{yesOpt, noOpt},
		yesNoKeyCombs,
		promptHandler,
	)
	promptHandler.promptWindow = promptWindow
}

func (h *workspaceManagerHandler) openCreateWorkspacePrompt(ex *ex, uri workspaceapi.URI) {
	promptText := fmt.Sprintf(
		"workspace with URI %s does not exist. Do you want to **create** it?",
		uri.String())

	promptHandler := &createWorkspaceHandler{ex: ex, uri: uri, wm: h}
	ex.comp.Prompt(
		promptText,
		[]string{yesOpt, noOpt},
		yesNoKeyCombs,
		promptHandler,
	)
}

type openConfirmExitPromptHandler struct {
	wm           *workspaceManagerHandler
	promptWindow browser.Window
}

func (h *openConfirmExitPromptHandler) OnSelect(
	idx int, option string,
) {
	switch option {
	case yesOpt:
		h.wm.confirmedForceExit = true
		h.wm.events.globalPublisher()(term.Event{Type: term.EventNone})
	case noOpt:
		h.wm.shaderRunner.cancel()
		h.wm.confirmedForceExit = false
		h.promptWindow.Close()
	}
}

func (h *openConfirmExitPromptHandler) OnClose() error {
	h.wm.exitPromptOpen = false
	h.wm.shaderRunner.cancel()
	return nil
}

type createWorkspaceHandler struct {
	ex  *ex
	wm  *workspaceManagerHandler
	uri workspaceapi.URI
}

func (h *createWorkspaceHandler) OnSelect(
	idx int, option string,
) {
	switch option {
	case yesOpt:
		path := h.uri.Path()
		// NOTE: if we just use the default workspace, we might
		// be using the wrong scheme (or on the wrong host). Recursively,
		// attempt to create a workspace on some parent directory of path,
		// and then proceed to MkdirAll from that root.
		parent, parentURI, err := h.createParentWorkspace(h.uri)
		if err != nil {
			_, _ = h.ex.Browser().Notify(browserapi.LevelError,
				"create parent workspace: %v", err.Error())
			log.Errorf("create parent to mkdirall of %s: %v", path, err)
			return
		}
		err = parent.MkdirAll(path, 0755)
		if w, last := h.wm.workspace.ReleaseWorkspace(parentURI); last {
			if closeErr := w.Close(); closeErr != nil {
				log.Warnf("close parent workspace %s: %v", parentURI, closeErr)
			}
		}
		if err != nil {
			_, _ = h.ex.Browser().Notify(browserapi.LevelError, "mkdirall: %v", err)
			log.Errorf("mkdirall %s: %v", path, err)
			return
		}

		log.Tracef("mkdirall %s: ok", path)

		err = h.wm.addWorkspace(h.uri, true, true, -1)
		if err != nil {
			_, _ = h.ex.Browser().Notify(browserapi.LevelError, "%s", err.Error())
			log.Errorf("add workspace %s: %v", h.uri, err)
			return
		}
		log.Tracef("add workspace %s: ok", h.uri)
	case noOpt:
	}
}

func (h *createWorkspaceHandler) OnClose() error {
	return nil
}

func (h *createWorkspaceHandler) createParentWorkspace(
	uri workspaceapi.URI,
) (workspace.Workspace, workspaceapi.URI, error) {
	parent := workspaceapi.Dir(uri)
	if parent.Equal(uri) {
		return nil, workspaceapi.URI{}, errors.New("reached root dir")
	}

	cwd, err := h.wm.workspace.AcquireWorkspace(context.Background(), uri)
	if err != nil && errors.Is(err, os.ErrNotExist) {
		return h.createParentWorkspace(parent)
	}
	return cwd, uri, err
}

const (
	overwrite = "   Discard external changes   "
	discard   = "   Discard your changes   "
)

var (
	overwriteDiscardKeyComb = []term.KeyComb{{Ch: 'o'}, {Ch: 'd'}}
)

func (ex *ex) openFileChangedPrompt(
	file workspaceapi.URI, h browserapi.Handler, op string, reload bool,
) {
	promptHandler := &fileChangedPrompt{
		uri:    file,
		ex:     ex,
		h:      h,
		op:     op,
		reload: reload,
	}
	_ = ex.comp.Prompt(
		fmt.Sprintf("You have unflushed changes on file '%s', "+
			"and file was just %s disk. What do you want to do "+
			"with your changes?", file.Name(), op),
		[]string{overwrite, discard},
		overwriteDiscardKeyComb,
		promptHandler,
	)
}

func (ex *ex) openSurePrompt(
	file workspaceapi.URI, h browserapi.Handler, op string, reload bool,
) {
	promptHandler := &areYouSurePrompt{
		uri:    file,
		ex:     ex,
		h:      h,
		op:     op,
		reload: reload,
	}
	_ = ex.comp.Prompt(
		fmt.Sprintf("Are you sure you want to **discard** your changes to %s?", file.Name()),
		[]string{yesOpt, noOpt},
		yesNoKeyCombs,
		promptHandler,
	)
}

func (ex *ex) openCloseDirtyTabsPrompt(message string, close func() error) {
	promptHandler := &closeDirtyTabsPrompt{ex: ex, close: close}
	promptWindow := ex.comp.Prompt(
		message,
		[]string{noOpt, yesOpt},
		noYesKeyCombs,
		promptHandler,
	)
	promptHandler.promptWindow = promptWindow
}

type closeDirtyTabsPrompt struct {
	ex           *ex
	close        func() error
	promptWindow browser.Window
}

func (h *closeDirtyTabsPrompt) OnSelect(idx int, option string) {
	switch option {
	case yesOpt:
		if h.promptWindow != nil {
			_ = h.promptWindow.Close()
		}
		if err := h.close(); err != nil {
			_, _ = h.ex.comp.Notify(browserapi.LevelError, "failed to close tab: %v", err)
		}
	case noOpt:
		if h.promptWindow != nil {
			_ = h.promptWindow.Close()
		}
	}
}

func (h *closeDirtyTabsPrompt) OnClose() error {
	return nil
}

// openTerminalClosePrompt asks message, and closes the tabs and windows
// that show views by then, detaching or terminating their terminals as
// the user chooses. Cancelling closes nothing.
func (ex *ex) openTerminalClosePrompt(message string, views []*asyncVTE) {
	promptHandler := &terminalClosePrompt{ex: ex, views: views}
	promptHandler.promptWindow = ex.comp.Prompt(
		message,
		[]string{cancelOpt, detachOpt, terminateOpt},
		cancelDetachTerminateKeyCombs,
		promptHandler,
	)
}

type terminalClosePrompt struct {
	ex           *ex
	views        []*asyncVTE
	promptWindow browser.Window
}

func (h *terminalClosePrompt) OnSelect(_ int, option string) {
	if h.promptWindow != nil {
		_ = h.promptWindow.Close()
	}
	var mode vteCloseMode
	switch option {
	case detachOpt:
		mode = vteCloseDetach
	case terminateOpt:
		mode = vteCloseDelete
	default:
		return
	}
	for _, av := range h.views {
		h.ex.removeView(av, mode)
	}
}

func (h *terminalClosePrompt) OnClose() error {
	return nil
}

type fileChangedPrompt struct {
	ex     *ex
	uri    workspaceapi.URI
	h      browserapi.Handler
	reload bool
	op     string

	selected bool
}

func (h *fileChangedPrompt) OnSelect(
	idx int, option string,
) {
	switch option {
	case overwrite:
		h.overwrite()
	case discard:
		h.discard()
	}
}

func (h *fileChangedPrompt) OnClose() error {
	if h.selected || h.ex.closed {
		return nil
	}
	h.ex.openSurePrompt(h.uri, h.h, h.op, h.reload)
	return nil
}

func (h *fileChangedPrompt) discard() {
	h.selected = true
	h.ex.openSurePrompt(h.uri, h.h, h.op, h.reload)
}

func (h *fileChangedPrompt) overwrite() {
	h.selected = true
	if err := h.ex.flusher.overwrite(h.uri, h.h); err != nil {
		_, _ = h.ex.comp.Notify(browserapi.LevelError,
			"failed to overwrite tab: %v", err)
	}
}

type areYouSurePrompt struct {
	ex     *ex
	h      browserapi.Handler
	reload bool
	uri    workspaceapi.URI
	op     string

	selected bool
}

func (h *areYouSurePrompt) OnSelect(
	idx int, option string,
) {
	switch option {
	case yesOpt:
		h.discard()
	case noOpt:
		h.reopen()
	}
}

func (h *areYouSurePrompt) OnClose() error {
	if h.selected || h.ex.closed {
		return nil
	}
	h.ex.openFileChangedPrompt(h.uri, h.h, h.op, h.reload)
	return nil
}

func (h *areYouSurePrompt) reopen() {
	h.selected = true
	h.ex.openFileChangedPrompt(h.uri, h.h, h.op, h.reload)
}

func (h *areYouSurePrompt) discard() {
	h.selected = true
	if h.reload {
		if err := h.ex.flusher.reloadAsync(h.uri, h.h, nil); err != nil {
			_, _ = h.ex.comp.Notify(browserapi.LevelError,
				"failed to reload tab: %v", err)
		}
	} else {
		if err := h.ex.comp.RemoveTab(h.h); err != nil {
			_, _ = h.ex.comp.Notify(browserapi.LevelError, "failed to remove tab: %v", err)
		}
	}
}

type replaceTaskHandler struct {
	ex *ex
	t  idetask.Task
}

func (h *replaceTaskHandler) OnSelect(
	idx int, option string,
) {
	switch option {
	case yesOpt:
		if err := h.ex.tasks.ReplaceTask(h.t); err != nil {
			_, _ = h.ex.comp.Notify(browserapi.LevelError, "replace task: %v", err)
			return
		}
	case noOpt:
	}
}

func (h *replaceTaskHandler) OnClose() error {
	return nil
}

func (e *ex) openReplaceTaskPrompt(t idetask.Task) error {
	promptText := fmt.Sprintf(
		"A task with the name %q already exists. Do you want to **replace** it?", t.Name)

	promptHandler := &replaceTaskHandler{ex: e, t: t}
	e.comp.Prompt(
		promptText,
		[]string{yesOpt, noOpt},
		yesNoKeyCombs,
		promptHandler,
	)
	return nil
}

// ShowFallbackPrompt satisfies text.FallbackPrompter. It is invoked when a
// command was dispatched but no handler is registered for it: it offers
// to install the extension that provides it, unless it is installed, as
// it then failed to register it.
func (e *ex) ShowFallbackPrompt(_ context.Context, command string, _ ...string) {
	// The home/empty workspace deliberately starts no extensions, so the
	// commands they provide are never registered there. Tell the user to
	// open a workspace instead of offering to install the extension.
	if e.home {
		_, _ = e.comp.Notify(browserapi.LevelInfo,
			"You are not on a workspace. Open a workspace first to use %q.",
			command)
		return
	}
	p, ok := commandProvider(command)
	if !ok {
		return
	}
	if e.extensions.installed(p.id) {
		_, _ = e.notifications.Notify(browserapi.LevelError,
			"%q needs the %s extension, which is installed but not running: "+
				"see `extensions status` in the console.", command, p.id)
		return
	}
	e.openInstallExtensionPrompt(p.pkg, fmt.Sprintf(
		"This command requires the **%s** extension. Do you want to install it now?", p.pkg))
}

// extensionPackage is an extension and the package that installs it.
type extensionPackage struct {
	id, pkg string
}

// commandProvider returns the extension that provides cmd, for the
// commands whose fallback offers to install it.
func commandProvider(cmd string) (extensionPackage, bool) {
	switch cmd {
	case "agent", "?":
		return extensionPackage{id: "rune-agent", pkg: "rune-agent"}, true
	}
	return extensionPackage{}, false
}

// markHome flags this ex as the home/empty workspace and routes every
// rune-agent command, and the workspace searches, through the fallback
// prompt. The home workspace starts no extensions and has no search index,
// so without these entries those commands would surface a raw "unknown
// command" error instead of the "open a workspace" message.
func (e *ex) markHome() {
	e.home = true
	for _, cmd := range []string{
		"chateffort", "chatspeed", "chatmaxtokens", "chatskill", "chatmodel",
		"chatclear", "chatcompact", "chatfork", "chatexport", "chatlog",
		"searchconversations", "searchmemories",
		semanticsearch.Name, regexsearch.Name,
		defsearch.FuncName, defsearch.VarName, defsearch.TypeName,
		fuzzysearch.FileName, fuzzysearch.TextName, fuzzysearch.ASTName,
	} {
		e.config.CommandFallbacks[cmd] = e
	}
}

func (e *ex) openInstallExtensionPrompt(pkg, message string) {
	h := &installExtensionPrompt{ex: e, pkg: pkg}
	h.promptWindow = e.comp.Prompt(
		message,
		[]string{yesOpt, noOpt},
		yesNoKeyCombs,
		h,
	)
}

type installExtensionPrompt struct {
	ex           *ex
	pkg          string
	promptWindow browser.Window
}

func (h *installExtensionPrompt) OnSelect(_ int, option string) {
	if h.promptWindow != nil {
		_ = h.promptWindow.Close()
	}
	if option == yesOpt {
		if err := h.ex.consolenewtab(context.Background(),
			"pkg", "install", h.pkg); err != nil {
			_, _ = h.ex.comp.Notify(browserapi.LevelError,
				"failed to open console: %v", err)
		}
	}
}

func (h *installExtensionPrompt) OnClose() error { return nil }
