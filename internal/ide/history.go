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
	"fmt"
	"net/url"

	"github.com/ernestrc/go-multierror"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"unstable.build/rune/internal/browser"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/ide/idehistory"
	"unstable.build/rune/internal/ide/idestatus"
	"unstable.build/rune/internal/ide/idetask"
	"unstable.build/rune/internal/term/vte"
	"unstable.build/rune/internal/workspace"
)

// exSnapshotter satisfies idehistory.Snapshotter by reading from an
// ex's components.
type exSnapshotter struct {
	ex *ex
	// wh is the workspace the ex belongs to, when there is one. It is
	// read live rather than captured because the name changes under
	// the subscription, via workspacerename.
	wh *workspaceHandler
	// status, when set, holds the programs the workspace of wh lists.
	status *idestatus.Store
}

func (s exSnapshotter) Name() string {
	if s.wh == nil {
		return ""
	}
	return s.wh.tabname
}

// Terminals snapshots every open terminal in the ex into
// idehistory.TerminalSession records. A detached terminal comes back as
// a hidden tab: terminals end with Rune, so only their output can. The
// terminals of another machine outlive Rune: they are recorded by id,
// to attach to again, and the detached ones are left to that machine.
func (s exSnapshotter) Terminals() []idehistory.TerminalSession {
	e := s.ex
	tabs, terminals := openTerminalSessionWindowsForState(e)
	var ret []idehistory.TerminalSession
	for _, tab := range e.comp.Tabs() {
		terminal, ok := tab.Handler().(vte.View)
		if !ok {
			continue
		}
		window := tabs[tab]
		if !window.visible {
			window.tab = true
		}
		snap, err := terminal.Snapshot()
		if err != nil {
			continue
		}
		if snap.Title == "" {
			snap.Title = openTerminalSessionTitle(e, tab, terminal, "")
		}
		ret = append(ret, idehistory.TerminalSession{
			Name:     "", // auto-generated at restore time
			VTEID:    e.terminals.durableID(terminal),
			Snapshot: snap,
			Tab:      window.tab,
			Visible:  window.visible,
			Focus:    window.focus,
			WindowID: window.windowID,
		})
	}
	for _, win := range terminals {
		snap, err := win.terminal.Snapshot()
		if err != nil {
			continue
		}
		if snap.Title == "" {
			snap.Title = openTerminalSessionTitle(e, nil, win.terminal, "")
		}
		ret = append(ret, idehistory.TerminalSession{
			VTEID:    e.terminals.durableID(win.terminal),
			Snapshot: snap,
			Tab:      win.window.tab,
			Visible:  win.window.visible,
			Focus:    win.window.focus,
			WindowID: win.window.windowID,
		})
	}
	if e.terminals.durable() {
		return ret
	}
	for _, snap := range e.terminals.detachedSnapshots() {
		ret = append(ret, idehistory.TerminalSession{Snapshot: snap, Tab: true})
	}
	return ret
}

// Tasks snapshots every running task in the ex.
func (s exSnapshotter) Tasks() []idehistory.TaskSession {
	e := s.ex
	if e.tasks == nil {
		return nil
	}
	var ret []idehistory.TaskSession
	for _, info := range e.tasks.ListTasks() {
		if len(info.CmdAndArgs) == 0 {
			continue
		}
		ret = append(ret, idehistory.TaskSession{
			TaskName:                 info.Name,
			Filter:                   info.Filter,
			Cmd:                      info.CmdAndArgs[0],
			Args:                     append([]string(nil), info.CmdAndArgs[1:]...),
			MinimizeAlignment:        info.MinimizeAlignment,
			WindowID:                 info.WindowID,
			WindowMinimized:          info.WindowMinimized,
			WindowMinimizedAlignment: info.WindowMinimizedAlignment,
		})
	}
	return ret
}

// Programs lists the tabs of the workspace whose program reported a
// status, for the next session to list them again.
func (s exSnapshotter) Programs() []idehistory.Program {
	if s.status == nil || s.wh == nil {
		return nil
	}
	return s.status.Programs(s.wh.uri)
}

// Layout leaves out the windows nothing comes back into, which a
// restart would show empty. ok is false when that leaves none.
func (s exSnapshotter) Layout() (tcomponent.TileLayout, bool) {
	layout := s.ex.comp.Browser().TileLayout()
	if s.ex.diffview != nil {
		// a review can't be restored, so the layout it replaced is saved
		if saved, ok := s.ex.diffview.SavedLayout(); ok {
			layout = tileLayout(saved.Tiles)
		}
	}
	return withWindows(layout, s.restoredWindows())
}

// restoredWindows are the windows that come back as they are: the ones
// the session restores something into, those FileWindowIDs, Terminals,
// Tasks and ExtensionTabs report, and the ones that show nothing. It
// reads the terminals' windows without snapshotting them, as Layout is
// read on every editor event.
func (s exSnapshotter) restoredWindows() map[uint64]bool {
	ret := make(map[uint64]bool)
	b := s.ex.comp.Browser()
	b.IterateWindows(func(win browser.Window) {
		if b.ShowsWallpaper(win) {
			ret[win.WindowID()] = true
		}
	})
	for _, id := range s.FileWindowIDs() {
		ret[id] = true
	}
	for _, task := range s.Tasks() {
		if task.WindowID != 0 {
			ret[task.WindowID] = true
		}
	}
	tabs, terminals := openTerminalSessionWindowsForState(s.ex)
	for _, win := range tabs {
		ret[win.windowID] = true
	}
	for _, win := range terminals {
		ret[win.window.windowID] = true
	}
	for _, tab := range s.ExtensionTabs() {
		if tab.WindowID != 0 {
			ret[tab.WindowID] = true
		}
	}
	return ret
}

// tileLayout returns the tiles of n as the browser restores them.
func tileLayout(n browser.LayoutNode) tcomponent.TileLayout {
	if len(n.Children) == 0 {
		if n.Window.Window == nil {
			return tcomponent.TileLayout{}
		}
		return tcomponent.TileLayout{WindowID: n.Window.Window.WindowID()}
	}
	ret := tcomponent.TileLayout{Split: tcomponent.SplitOrientationVertical}
	if n.Split == browserapi.OrientationBottom {
		ret.Split = tcomponent.SplitOrientationHorizontal
	}
	for _, c := range n.Children {
		ret.Children = append(ret.Children, tileLayout(c))
	}
	return ret
}

// withWindows keeps the leaves of l whose window is in keep, merging a
// split left with one child into that child. ok is false when it keeps
// no leaf.
func withWindows(l tcomponent.TileLayout, keep map[uint64]bool) (tcomponent.TileLayout, bool) {
	if len(l.Children) == 0 {
		if !keep[l.WindowID] {
			return tcomponent.TileLayout{}, false
		}
		return l, true
	}
	children := make([]tcomponent.TileLayout, 0, len(l.Children))
	for _, c := range l.Children {
		if c, ok := withWindows(c, keep); ok {
			children = append(children, c)
		}
	}
	switch len(children) {
	case 0:
		return tcomponent.TileLayout{}, false
	case 1:
		children[0].Floating = l.Floating
		return children[0], true
	}
	l.Children = children
	return l, true
}

func (s exSnapshotter) FileWindowIDs() map[string]uint64 {
	ret := make(map[string]uint64)
	if s.ex.diffview != nil {
		if saved, ok := s.ex.diffview.SavedLayout(); ok {
			for _, wl := range saved.Tiles.Leaves() {
				tab, ok := wl.Content.(*browser.Tab)
				if !ok {
					continue
				}
				if _, ok := tab.Closer().(workspace.FlusherCloser); ok {
					ret[tab.URI().String()] = wl.Window.WindowID()
				}
			}
			return ret
		}
	}
	s.ex.comp.Browser().IterateWindows(func(win browser.Window) {
		content, err := win.Content()
		if err != nil {
			return
		}
		tab, ok := content.(*browser.Tab)
		if !ok {
			return
		}
		if _, ok := tab.Closer().(workspace.FlusherCloser); !ok {
			return
		}
		ret[tab.URI().String()] = win.WindowID()
	})
	return ret
}

// ExtensionTabs snapshots reopenable tabs and pending placeholders in tab order,
// including inactive tabs. Floating tabs are excluded, as are workspace files,
// which are restored as files even if an extension registered their opener.
func (s exSnapshotter) ExtensionTabs() []idehistory.ExtensionTab {
	var ret []idehistory.ExtensionTab
	b := s.ex.comp.Browser()
	for _, tab := range s.ex.comp.Tabs() {
		win, visible := tab.Window()
		if visible && win.IsFloating() {
			continue
		}
		if _, ok := tab.Closer().(workspace.FlusherCloser); ok {
			continue
		}
		uri := tab.URI()
		_, hasOpener := s.ex.comp.ResourceOpener(uri.Scheme())
		if !hasOpener && !s.ex.comp.PendingTabs().Contains(uri) {
			continue
		}
		_, icon, _ := b.TabIcon(uri)
		_, name, _ := b.TabName(uri)
		saved := idehistory.ExtensionTab{URI: uri, Icon: icon, Name: name}
		if visible {
			saved.WindowID = win.WindowID()
			saved.Focus, _ = win.Focus()
		}
		ret = append(ret, saved)
	}
	return ret
}

type openTerminalWindow struct {
	tab      bool
	visible  bool
	focus    bool
	windowID uint64
}

type openTerminalWindowTerminal struct {
	terminal vte.View
	window   openTerminalWindow
}

func openTerminalSessionWindowsForState(e *ex) (
	map[*browser.Tab]openTerminalWindow, []openTerminalWindowTerminal,
) {
	tabs := make(map[*browser.Tab]openTerminalWindow)
	var terminals []openTerminalWindowTerminal
	e.comp.Browser().IterateWindows(func(win browser.Window) {
		if win.IsFloating() {
			return
		}
		content, err := win.Content()
		if err != nil {
			return
		}
		focus, _ := win.Focus()
		window := openTerminalWindow{
			visible:  true,
			focus:    focus,
			windowID: win.WindowID(),
		}
		if tab, ok := content.(*browser.Tab); ok {
			if _, ok := tab.Handler().(vte.View); ok {
				window.tab = true
				tabs[tab] = window
			}
			return
		}
		terminal, ok := content.(vte.View)
		if !ok {
			return
		}
		terminals = append(terminals, openTerminalWindowTerminal{
			terminal: terminal,
			window:   window,
		})
	})
	return tabs, terminals
}

func openTerminalSessionTitle(
	e *ex,
	tab *browser.Tab,
	terminal vte.View,
	fallback string,
) string {
	if tab != nil {
		name, _, ok := e.comp.Browser().TabName(tab.URI())
		if ok && name != "" {
			return name
		}
	}
	if title := terminal.Title(); title != "" {
		return title
	}
	return fallback
}

// restoreOpenTerminalSessions restores the terminal sessions from state
// into the given ex, mirroring the legacy two-pass restore: first into
// any pre-existing windows mapped by WindowID, then sequentially split
// the remaining visible ones, and finally hydrate any hidden tab
// snapshots.
func restoreOpenTerminalSessions(
	e *ex, sessions []idehistory.TerminalSession,
	windows map[uint64]browser.Window,
) error {
	ret := new(multierror.Error)
	if len(sessions) == 0 {
		return nil
	}
	// auto-assign deterministic names for sessions missing one.
	for i := range sessions {
		if sessions[i].Name == "" {
			sessions[i].Name = fmt.Sprintf("__terminal-%06d", i)
		}
	}
	restored := make(map[string]bool)
	var focus browser.Window
	for _, doc := range sessions {
		if len(windows) == 0 || !doc.Visible || doc.WindowID == 0 {
			continue
		}
		win, ok := windows[doc.WindowID]
		if !ok {
			continue
		}
		content, err := newTerminalSessionContentFromState(e, doc)
		if err != nil {
			ret = multierror.Append(ret,
				fmt.Errorf("restore open terminal session %q: %w", doc.Name, err))
			continue
		}
		if err := win.SetContent(content); err != nil {
			_ = content.Close()
			ret = multierror.Append(ret,
				fmt.Errorf("restore open terminal session %q: %w", doc.Name, err))
			continue
		}
		restored[doc.Name] = true
		if doc.Focus {
			focus = win
		}
	}
	if focus != nil {
		e.comp.Browser().SetFocus(focus)
	}
	visibleDocs := make([]idehistory.TerminalSession, 0, len(sessions))
	for _, doc := range sessions {
		if restored[doc.Name] || !doc.Visible {
			continue
		}
		visibleDocs = append(visibleDocs, doc)
	}
	ret = multierror.Append(ret, restoreOpenTerminalSessionsSequential(e, visibleDocs))
	ret = multierror.Append(ret, restoreHiddenOpenTerminalSessionTabs(e, sessions))
	return ret.ErrorOrNil()
}

func restoreHiddenOpenTerminalSessionTabs(
	e *ex, sessions []idehistory.TerminalSession,
) error {
	ret := new(multierror.Error)
	for _, doc := range sessions {
		if doc.Visible || !doc.Tab {
			continue
		}
		if _, err := newTerminalSessionContentFromState(e, doc); err != nil {
			ret = multierror.Append(ret,
				fmt.Errorf("restore open terminal session %q: %w", doc.Name, err))
		}
	}
	return ret.ErrorOrNil()
}

func restoreOpenTerminalSessionsSequential(
	e *ex, sessions []idehistory.TerminalSession,
) error {
	ret := new(multierror.Error)
	var focus browser.Window
	for _, doc := range sessions {
		win, err := restoreOpenTerminalSessionSequential(e, doc, focus)
		if err != nil {
			ret = multierror.Append(ret,
				fmt.Errorf("restore open terminal session %q: %w", doc.Name, err))
			continue
		}
		if win != nil && doc.Focus {
			focus = win
		}
	}
	if focus != nil {
		e.comp.Browser().SetFocus(focus)
	}
	return ret.ErrorOrNil()
}

func restoreOpenTerminalSessionSequential(
	e *ex, doc idehistory.TerminalSession, prev browser.Window,
) (browser.Window, error) {
	content, err := newTerminalSessionContentFromState(e, doc)
	if err != nil {
		return nil, err
	}
	if !doc.Visible {
		return nil, nil
	}
	if prev == nil {
		win := e.invokeWindow()
		if err := win.SetContent(content); err != nil {
			return nil, err
		}
		return win, nil
	}
	win, err := e.comp.Split(browserapi.OrientationDefault, prev, content)
	if err != nil {
		return nil, err
	}
	return win, nil
}

func newTerminalSessionContentFromState(
	e *ex, doc idehistory.TerminalSession,
) (browserapi.Handler, error) {
	h, err := e.restoreTerminal(doc)
	if err != nil {
		return nil, err
	}
	if !doc.Tab {
		return h, nil
	}
	tab, err := newTerminalSessionTabFromState(e, doc, h)
	if err != nil {
		return nil, err
	}
	return tab, nil
}

// restoreTerminal is the terminal a session shows again: the one it
// showed, when its machine still has it, else a new one showing what
// the session saved.
func (e *ex) restoreTerminal(doc idehistory.TerminalSession) (vte.View, error) {
	if doc.VTEID != "" && e.terminals.durable() {
		return e.terminals.restore(doc.VTEID, doc.Snapshot), nil
	}
	h, err := e.newEmulatorHandler(nil)
	if err != nil {
		return nil, err
	}
	if err := h.RestoreFromSnapshot(doc.Snapshot); err != nil {
		_ = h.Close()
		return nil, fmt.Errorf("restore terminal session %q: %w", doc.Name, err)
	}
	return h, nil
}

func newTerminalSessionTabFromState(
	e *ex, doc idehistory.TerminalSession, h vte.View,
) (*browser.Tab, error) {
	uri, err := terminalSessionURI(doc.Name)
	if err != nil {
		return nil, err
	}
	title := doc.Name
	if doc.Snapshot.Title != "" {
		title = doc.Snapshot.Title
	}
	t, err := e.comp.Tab(uri, e.config.Icons.Terminal, title, h)
	if err != nil {
		_ = h.Close()
		return nil, fmt.Errorf("wm.Tab: %w", err)
	}
	// Route dynamic title updates issued under the handler's own URI
	// to this session-keyed tab.
	e.terminals.aliasTab(h.URI(), uri)
	tab := t.(*browser.Tab)
	tab.Subscribe((*tabSubscriber)(e))
	return tab, nil
}

func terminalSessionURI(name string) (workspaceapi.URI, error) {
	return workspaceapi.ParseURI("terminalsession:///" + url.PathEscape(name))
}

// restoreOpenTaskSessions restores tasks from state into the given ex.
func restoreOpenTaskSessions(e *ex, sessions []idehistory.TaskSession) error {
	if e.tasks == nil {
		return nil
	}
	ret := new(multierror.Error)
	for _, doc := range sessions {
		name := doc.TaskName
		if name == "" {
			name = doc.Name
		}
		if name == "" || doc.Cmd == "" {
			continue
		}
		task := idetask.Task{
			Name:              name,
			Filter:            doc.Filter,
			Cmd:               doc.Cmd,
			Args:              append([]string(nil), doc.Args...),
			MinimizeAlignment: doc.MinimizeAlignment,
		}
		if err := e.tasks.RunTask(task); err != nil {
			ret = multierror.Append(ret,
				fmt.Errorf("restore task %q: %w", name, err))
			continue
		}
		if win := taskWindow(e, name); win != nil {
			if doc.WindowMinimized {
				minimizeWindow(win, doc.WindowMinimizedAlignment)
			} else {
				win.Unminimize()
			}
		}
	}
	return ret.ErrorOrNil()
}

func taskWindow(e *ex, name string) browser.Window {
	var ret browser.Window
	e.comp.Browser().IterateWindows(func(win browser.Window) {
		if ret != nil {
			return
		}
		content, err := win.Content()
		if err != nil {
			return
		}
		task, ok := content.(*idetask.Task)
		if !ok {
			return
		}
		if task.Info().Name == name {
			ret = win
		}
	})
	return ret
}

// minimizeWindow snaps win to the configured alignment.
//
// This helper lives in ide/ rather than idehistory/ because it touches
// the IDE's browser.Window — idehistory is concerned only with
// persistence.
func minimizeWindow(win browser.Window, alignment component.Alignment) {
	switch alignment {
	case component.AlignmentTop:
		win.MinimizeUp(0)
	case component.AlignmentBottom:
		win.MinimizeDown(0)
	case component.AlignmentLeft:
		win.MinimizeLeft(0)
	default:
		win.MinimizeRight(0)
	}
}
