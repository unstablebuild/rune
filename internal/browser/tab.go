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

package browser

import (
	"errors"
	"io"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/term/programstatus"
)

var _ component.Scrollable = (*Tab)(nil)

// TabReveal draws the tab's live content until Done. The tab owns the
// animation, but the animation must not close the tab's handler.
type TabReveal interface {
	ComponentCloser
	Done() bool
}

// Tab is a structure that represents a tab in a Browser.Component.
// It satisfies browser.Handler interface so it can be used
// with browser.Browser API. See browser.Component.NewTab for more details.
//
// If the underlying browser.Handler of a Tab satisfies component.Scrollable,
// then Tab satisfies it too; otherwise all the component.Scrollable methods
// are no-op.
type Tab struct {
	parent      *Component
	uri         workspaceapi.URI
	closer      io.Closer
	handler     browserapi.Handler
	reveal      TabReveal
	free        bool
	win         Window
	subscribers []TabSubscriber
	prev        *Tab
	// status is what the program behind the tab reported. See
	// Component.SetTabStatus.
	status programstatus.Summary
	// records holds the reports status rolls up.
	records *programstatus.Store
	// attr is the name attribute set by callers. The status attribute
	// is layered over it before it reaches the tab bar.
	attr term.Attributes
	// iconAttr is layered over the focus-dependent icon attributes.
	// See Component.SetTabIconAttr.
	iconAttr term.Attributes
	// width and height are what the tab was last resized to.
	width, height int
}

// Resize satisfies tui.Component
func (b *Tab) Resize(width, height int) {
	if b.width != width || b.height != height {
		b.stopReveal()
	}
	b.width, b.height = width, height
	b.handler.Resize(width, height)
}

// ContentSize returns the dimensions the tab was last resized to: those
// of its window while it is bound to one, or zero when it never was.
func (b *Tab) ContentSize() (width, height int) {
	return b.width, b.height
}

// Reveal plays a over the current handler without changing its identity or
// taking input away from it. Passing nil ends the animation immediately.
func (b *Tab) Reveal(a TabReveal) {
	b.stopReveal()
	if a != nil {
		a.Resize(b.width, b.height)
		b.reveal = a
	}
}

func (b *Tab) stopReveal() {
	if b.reveal != nil {
		_ = b.reveal.Close()
		b.reveal = nil
	}
}

// Draw satisfies tui.Component
func (b *Tab) Draw(w term.Writer) {
	if a := b.reveal; a != nil {
		a.Draw(w)
		if a.Done() {
			b.stopReveal()
		}
		return
	}
	b.handler.Draw(w)
}

// Handle satisfies tui.Handler. A key event acknowledges the tab's
// status, as the user is attending to it.
func (b *Tab) Handle(ev term.Event) (exit, handled bool) {
	if ev.Type == term.EventKey || ev.Type == term.EventMouse {
		b.stopReveal()
	}
	if ev.Type == term.EventKey {
		b.AckStatus()
	}
	innerExit, handled := b.handler.Handle(ev)
	if innerExit {
		b.parent.RemoveTab(b)
	}
	return false, handled
}

// Cursor satisfies tui.Handler.
func (b *Tab) Cursor() (pos term.Coordinates, style term.CursorStyle, show bool) {
	return b.handler.Cursor()
}

// Selection satisfies tui.Handler.
func (b *Tab) Selection() (string, bool) {
	return b.handler.Selection()
}

// Close satisfies browser.Handler.
func (b *Tab) Close() error {
	b.stopReveal()
	err1 := b.handler.Close()
	if b.closer != nil {
		err2 := b.closer.Close()
		b.closer = nil
		return err2
	}
	return err1
}

// URI returns the identifier of this tab.
func (b *Tab) URI() workspaceapi.URI {
	return b.uri
}

// working reports whether the program behind this tab is working.
func (b *Tab) working() bool {
	return b.status.State == programstatus.Working
}

// AckStatus drops the done, error and idle statuses of this tab, as the
// user has seen it.
func (b *Tab) AckStatus() {
	if b.records.Ack() {
		b.parent.refreshTabStatus(b)
	}
}

// SetAttrs sets this tab's name and tab name attributes.
func (b *Tab) SetAttrs(name string, attrs term.Attributes) {
	b.parent.SetTabAttrs(b.uri, attrs)
}

// ResetAttrs resets this tab's name and tab name attributes.
func (b *Tab) ResetAttrs() {
	b.parent.ResetTabNameAndAttrs(b.uri)
}

// Window returns this tab's Window and true or nil and false
// if this tab is not currently active on any window.
func (b *Tab) Window() (Window, bool) {
	return b.win, !b.free
}

// Handler returns the Handler responsible for drawing
// the contents of this tab.
func (b *Tab) Handler() browserapi.Handler {
	return b.handler
}

// Closer returns the closer passed to browser.Component.NewTab,
// which is used when tab is closed via
func (b *Tab) Closer() io.Closer {
	return b.closer
}

// SetHandler atomically replaces this tab's handler and closer.
// Both the previous handler and the previous closer (if non-nil)
// have Close called on them so the caller cannot leak the resources
// they owned. The tab's URI, window association, name and
// attributes are preserved.
func (b *Tab) SetHandler(newHandler browserapi.Handler, newCloser io.Closer) error {
	b.stopReveal()
	oldHandler := b.handler
	oldCloser := b.closer
	b.handler = newHandler
	b.closer = newCloser
	var ret error
	if oldHandler != nil {
		ret = oldHandler.Close()
	}
	if oldCloser != nil {
		if err := oldCloser.Close(); err != nil {
			ret = errors.Join(ret, err)
		}
	}
	return ret
}

// TabSubscriber is a subscriber of tab focus or free operations.
type TabSubscriber interface {
	OnFocus(*Tab)
	OnFree(*Tab)
}

// Subscribe subscribes sub to OnFocus and OnFree operations.
func (b *Tab) Subscribe(sub TabSubscriber) {
	b.subscribers = append(b.subscribers, sub)
	if b.free {
		sub.OnFree(b)
	} else {
		sub.OnFocus(b)
	}
}

// SeekUp satisfies component.Scrollable.
func (b *Tab) SeekUp() bool {
	scrollable, ok := b.handler.(component.Scrollable)
	if !ok {
		return false
	}
	return scrollable.SeekUp()
}

// SeekDown satisfies component.Scrollable.
func (b *Tab) SeekDown() bool {
	scrollable, ok := b.handler.(component.Scrollable)
	if !ok {
		return false
	}
	return scrollable.SeekDown()
}

// SeekOffset satisfies component.Scrollable.
func (b *Tab) SeekOffset() int {
	scrollable, ok := b.handler.(component.Scrollable)
	if !ok {
		return 0
	}
	return min(scrollable.SeekOffset(), scrollable.MaxSeekOffset())
}

// MaxSeekOffset satisfies component.Scrollable.
func (b *Tab) MaxSeekOffset() int {
	scrollable, ok := b.handler.(component.Scrollable)
	if !ok {
		return 0
	}
	return scrollable.MaxSeekOffset()
}

// newTab allocates storage for a new tab and initializes it.
func newTab(
	c *Component, uri workspaceapi.URI, h browserapi.Handler, f io.Closer,
) *Tab {
	ret := new(Tab)
	ret.init(c, uri, h, f)
	return ret
}

// Init initializes this tab with id, h as the Handler, and f as the
// io.Closer handle.
func (b *Tab) init(
	c *Component, uri workspaceapi.URI, h browserapi.Handler, f io.Closer,
) {
	b.parent = c
	b.uri = uri
	b.closer = f
	b.handler = h
	b.free = true
	b.records = programstatus.New()
}

func (b *Tab) callOnFocus() {
	b.AckStatus()
	for _, sub := range b.subscribers {
		sub.OnFocus(b)
	}
}

// if prev is nil, then it means that we don't want
// to record it.
func (b *Tab) setWindow(prev *Tab, win Window) {
	b.free = false
	b.win = win
	if prev != nil {
		b.prev = prev
	}
}

func (b *Tab) setFree() {
	b.stopReveal()
	b.free = true
	b.win = nil
	for _, sub := range b.subscribers {
		sub.OnFree(b)
	}
}
