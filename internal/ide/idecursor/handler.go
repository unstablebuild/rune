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

package idecursor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/retry"
	"unstable.build/rune/internal/handler/locationpicker"
	"unstable.build/rune/internal/localstorage/writeasync"
	"unstable.build/rune/internal/text"
	"unstable.build/rune/internal/workspace"
)

var retryStrategy = retry.DefaultStrategy

// WithHistory installs persisted cursor history on the given editor.
// The events of the editor record the jumps between the file locations
// the user goes to, except those History.Quiet runs. An editor's cursor is
// on its own file; locate tells the line of a file the cursor of another
// tab is on, such as a diff's, which is recorded as the tab takes and
// loses the focus. A tab opened out of sight records nothing.
func WithHistory(
	ed text.Editor,
	storage storageapi.Service,
	opener browserapi.ResourceOpener,
	wm browserapi.WindowManager,
	locate func(tab workspaceapi.URI) (text.FileLocation, bool),
	fs workspaceapi.FileSystem,
	parser syntaxapi.Parser,
	workspaceManager workspace.WorkspaceManager,
	workspaceURI workspaceapi.URI,
	scheduleNextTick func(func()) bool,
	skip ...workspaceapi.URI,
) (*History, error) {
	h := &handler{
		editor:           ed,
		store:            storage,
		opener:           opener,
		wm:               wm,
		locate:           locate,
		fs:               fs,
		parser:           parser,
		workspaceManager: workspaceManager,
		workspaceURI:     workspaceURI,
		scheduleNextTick: scheduleNextTick,
		docID:            documentID(workspaceURI),
		doc:              newHistoryDocument(workspaceURI),
		skip:             skip,
	}
	if err := h.load(context.Background()); err != nil {
		return nil, err
	}
	evs := []textapi.EventType{textapi.EventTypeFocus, textapi.EventTypeUnfocus, textapi.EventTypeCursor}
	if err := ed.SubscribeEvents(evs, h); err != nil {
		return nil, err
	}
	if err := ed.SubscribeCommand(manual(), h); err != nil {
		_, _ = ed.UnsubscribeEvents(h)
		return nil, err
	}
	return &History{h: h}, nil
}

// History is the cursor history WithHistory installs.
type History struct{ h *handler }

// Quiet runs fn, which must run on the goroutine the editor dispatches
// its events on, recording none of the locations its events report:
// what fn opens is not where the user went.
func (h *History) Quiet(fn func()) {
	prev := h.h.suppress
	h.h.suppress = true
	defer func() { h.h.suppress = prev }()
	fn()
}

// Close satisfies io.Closer.
func (h *History) Close() error {
	return nil
}

type handler struct {
	editor           text.Editor
	store            storageapi.Service
	opener           browserapi.ResourceOpener
	wm               browserapi.WindowManager
	locate           func(workspaceapi.URI) (text.FileLocation, bool)
	fs               workspaceapi.FileSystem
	parser           syntaxapi.Parser
	workspaceManager workspace.WorkspaceManager
	workspaceURI     workspaceapi.URI
	scheduleNextTick func(func()) bool

	docID      string
	doc        historyDocument
	suppress   bool
	lastCursor location
	hasLast    bool
	// lastWasFocus is whether lastCursor is where a tab gained the focus,
	// which the cursor event that moves it, as a jump into the file does,
	// replaces.
	lastWasFocus bool
	// skip lists pseudo-buffer namespaces whose events are ignored,
	// matched by path prefix.
	skip []workspaceapi.URI
}

func manual() textapi.CommandManual {
	return textapi.CommandManual{
		Name:     commandName,
		Summary:  "Navigate persisted cursor history across resources",
		Synopsis: "(prev|next|jump) [<location>]",
		Commands: []textapi.CommandManual{
			{Name: "prev", Summary: "Jump to the previous cursor history entry", Synopsis: "[<location>]"},
			{Name: "next", Summary: "Jump to the next cursor history entry", Synopsis: "[<location>]"},
			{Name: "jump", Summary: "Open a picker for cursor history entries", Synopsis: "[<location>]"},
		},
	}
}

func (h *handler) Handle(ctx context.Context, ev textapi.Event) bool {
	if h.suppress {
		return false
	}
	file, focus, ok := h.located(ev)
	if !ok {
		return false
	}
	// Pseudo-resources such as the file explorer are not navigable
	// text locations. Recording them would let a later prev/next
	// navigation re-open the pseudo-URI, re-registering per-file
	// commands and re-locking the swap file.
	for _, s := range h.skip {
		if workspace.URIUnderPrefix(file.URI, s) {
			return false
		}
	}
	next := location{
		URI:       file.URI.String(),
		Cursor:    file.Position,
		Timestamp: time.Now(),
	}
	if ev.Type == textapi.EventTypeCursor {
		next.WindowCursor = ev.Start
	}
	if !h.hasLast {
		h.lastCursor = next
		h.hasLast = true
		h.lastWasFocus = focus
		return false
	}
	if focus && h.lastCursor.URI == next.URI {
		if sameLocation(h.lastCursor, next) {
			h.lastWasFocus = true
		}
		return false
	}
	if !focus && h.lastWasFocus && h.lastCursor.URI == next.URI {
		h.amendLastFocus(ctx, next)
		return false
	}
	if !shouldRecord(h.lastCursor, next) {
		h.lastCursor = next
		h.lastWasFocus = focus
		return false
	}
	from := h.lastCursor
	h.lastCursor = next
	h.lastWasFocus = focus
	if !h.doc.recordJump(from, next) {
		return false
	}
	err := h.persistState(ctx)
	if err != nil {
		logrus.Errorf("could not persist state: %v", err)
	}
	return false
}

// located returns the line of a file ev puts the cursor on, and whether
// that is where a tab took the focus. ok is false for an event that puts
// it on none, as an editor losing the focus or a tab on no file does.
func (h *handler) located(ev textapi.Event) (file text.FileLocation, focus, ok bool) {
	focus = ev.Type == textapi.EventTypeFocus
	switch {
	case ev.Resource != nil && (focus || ev.Type == textapi.EventTypeCursor):
		file = text.FileLocation{URI: ev.URI, Position: ev.From}
	case ev.Resource == nil && (focus || ev.Type == textapi.EventTypeUnfocus):
		// The cursor of a tab that is no editor moves without events, so
		// where it went is known as the tab loses the focus.
		if file, ok = h.locate(ev.URI); !ok {
			return file, focus, false
		}
	default:
		return file, focus, false
	}
	return file, focus, file.URI != (workspaceapi.URI{})
}

func (h *handler) amendLastFocus(ctx context.Context, loc location) {
	amended := false
	if current, ok := h.doc.current(); ok && sameLocation(current, h.lastCursor) {
		h.doc.Entries[h.doc.Index] = loc
		amended = true
	}
	h.lastCursor = loc
	h.lastWasFocus = false
	if !amended {
		return
	}
	if err := h.persistState(ctx); err != nil {
		logrus.Errorf("could not persist state: %v", err)
	}
}

func (h *handler) HandleCommand(ctx context.Context, cmd textapi.Command) error {
	if cmd.Name != commandName {
		return fmt.Errorf("extraneous command")
	}
	if len(cmd.Args) == 0 {
		return fmt.Errorf("missing cursorhistory subcommand")
	}
	sub := cmd.Args[0]
	if len(cmd.Args) > 1 {
		idx := h.indexForDisplay(cmd.Args[1], sub)
		if idx < 0 {
			return fmt.Errorf("cursor history entry not found")
		}
		_, err := h.jumpToIndex(ctx, idx)
		return err
	}
	switch sub {
	case "prev":
		loc, err := h.doc.prev()
		if err != nil {
			return err
		}
		return h.navigate(ctx, loc)
	case "next":
		loc, err := h.doc.next()
		if err != nil {
			return err
		}
		return h.navigate(ctx, loc)
	case "jump":
		entries := h.pickerEntries(h.displayOrder(sub))
		picker := locationpicker.New(entries, h.fs, h.scheduleNextTick, h.parser, locationpicker.DefaultConfig(), nil)
		picker.SetOnSelect(func(idx int) {
			_, _ = h.jumpToIndex(context.Background(), h.displayOrder(sub)[idx])
		})
		_, err := h.wm.Floating(picker, browserapi.FloatingConfig{Alignment: component.AlignmentCentered})
		return err
	default:
		return fmt.Errorf("unknown cursorhistory subcommand %q", sub)
	}
}

func (h *handler) Complete(ctx context.Context, cmd textapi.Command) (
	iterator.Iterator[string], string, error,
) {
	if cmd.Name != commandName {
		return iterator.Empty[string](), "", nil
	}
	// Top-level: return empty so the framework auto-appends subcommands
	// from the CommandManual.Commands entries.
	if len(cmd.Args) == 0 {
		return iterator.Empty[string](), "", nil
	}
	sub := cmd.Args[0]
	switch sub {
	case "prev", "next", "jump":
		return iterator.FromSlice(h.completionDisplays(sub)), "", nil
	default:
		return iterator.Empty[string](), "", nil
	}
}

func (h *handler) load(ctx context.Context) error {
	err := h.store.Get(ctx, h.docID, &h.doc)
	if err == nil {
		return nil
	}
	if !errors.Is(err, storageapi.ErrNotFound) {
		return err
	}
	// firstmover.Service retries transient transport errors. A
	// retried Create can race with the original (now-succeeded)
	// Create, in which case the second attempt sees
	// ErrAlreadyExists. The doc is ours either way, so treat
	// ErrAlreadyExists as success and re-read the persisted
	// state so h.doc reflects what is on disk.
	if err := h.store.Create(ctx, h.docID, &h.doc); err != nil {
		if !errors.Is(err, storageapi.ErrAlreadyExists) {
			return err
		}
		return h.store.Get(ctx, h.docID, &h.doc)
	}
	return nil
}

// persistState and persistIndex update a document of their own: the store
// may write behind the caller, while the event loop changes h.doc.
func (h *handler) persistState(ctx context.Context) error {
	entries := append([]location(nil), h.doc.Entries...)
	index := h.doc.Index
	var doc historyDocument
	return writeasync.ConsistentUpdate(ctx, h.store, h.docID, &doc, retryStrategy,
		func() ([]storageapi.Update, []storageapi.Precondition) {
			return []storageapi.Update{
				{FieldPath: []string{"Entries"}, Value: entries},
				{FieldPath: []string{"Index"}, Value: index},
				{FieldPath: []string{"Version"}, Value: doc.Version + 1},
			}, []storageapi.Precondition{{FieldPath: []string{"Version"}, Value: doc.Version}}
		})
}

func (h *handler) persistIndex(ctx context.Context) error {
	index := h.doc.Index
	var doc historyDocument
	return writeasync.ConsistentUpdate(ctx, h.store, h.docID, &doc, retryStrategy,
		func() ([]storageapi.Update, []storageapi.Precondition) {
			return []storageapi.Update{
				{FieldPath: []string{"Index"}, Value: index},
				{FieldPath: []string{"Version"}, Value: doc.Version + 1},
			}, []storageapi.Precondition{{FieldPath: []string{"Version"}, Value: doc.Version}}
		})
}

func (h *handler) navigate(ctx context.Context, loc location) error {
	h.suppress = true
	defer func() { h.suppress = false }()
	uri, err := workspaceapi.ParseURI(loc.URI)
	if err != nil {
		return err
	}
	handler, err := h.opener.Open(uri)
	if err != nil {
		return err
	}
	win, err := h.wm.Focus()
	if err != nil {
		return err
	}
	if err := h.wm.SetWindowContent(win, handler); err != nil && !errors.Is(err, browserapi.ErrTabNotFree) {
		return err
	}
	eh, err := h.editor.Editor(uri)
	if err != nil {
		return err
	}
	if ok := eh.SetCursorAtScroll(loc.Cursor); !ok && eh.CursorAtScroll() != loc.Cursor {
		return fmt.Errorf("could not set cursor at (%d, %d)", loc.Cursor.X, loc.Cursor.Y)
	}
	_ = h.persistIndex(ctx)
	h.lastCursor = loc
	h.hasLast = true
	return nil
}

func (h *handler) jumpToIndex(ctx context.Context, idx int) (location, error) {
	loc, err := h.doc.jump(idx)
	if err != nil {
		return location{}, err
	}
	return loc, h.navigate(ctx, loc)
}

func (h *handler) displayOrder(sub string) []int {
	if len(h.doc.Entries) == 0 {
		return nil
	}
	ret := make([]int, 0, len(h.doc.Entries))
	switch sub {
	case "prev":
		for i := h.doc.Index - 1; i >= 0; i-- {
			ret = append(ret, i)
		}
		for i := len(h.doc.Entries) - 1; i > h.doc.Index; i-- {
			ret = append(ret, i)
		}
	case "next":
		for i := h.doc.Index + 1; i < len(h.doc.Entries); i++ {
			ret = append(ret, i)
		}
		for i := 0; i < h.doc.Index; i++ {
			ret = append(ret, i)
		}
	default:
		for i := len(h.doc.Entries) - 1; i >= 0; i-- {
			ret = append(ret, i)
		}
	}
	return ret
}

func (h *handler) displayFor(loc location) string {
	uri, err := workspaceapi.ParseURI(loc.URI)
	if err != nil {
		return fmt.Sprintf("%s:%d:%d", loc.URI, loc.Cursor.Y+1, loc.Cursor.X+1)
	}
	path := workspaceapi.RelPath(h.workspaceURI, uri)
	if path == "" || path == "." || path == uri.String() {
		path = uri.Path()
	}
	return fmt.Sprintf("%s:%d:%d", path, loc.Cursor.Y+1, loc.Cursor.X+1)
}

func (h *handler) indexForDisplay(display, sub string) int {
	for _, idx := range h.displayOrder(sub) {
		if h.displayFor(h.doc.Entries[idx]) == display {
			return idx
		}
	}
	return -1
}

func (h *handler) completionDisplays(sub string) []string {
	order := h.displayOrder(sub)
	ret := make([]string, 0, len(order))
	for _, idx := range order {
		ret = append(ret, h.displayFor(h.doc.Entries[idx]))
	}
	return ret
}

func (h *handler) pickerEntries(order []int) []locationpicker.Entry {
	ret := make([]locationpicker.Entry, 0, len(order))
	for _, idx := range order {
		loc := h.doc.Entries[idx]
		uri, err := workspaceapi.ParseURI(loc.URI)
		if err != nil {
			continue
		}
		ret = append(ret, locationpicker.Entry{
			URI: uri,
			Range: semanticapi.Range{
				Start: semanticapi.Position{Line: uint32(loc.Cursor.Y), Character: uint32(loc.Cursor.X)},
				End:   semanticapi.Position{Line: uint32(loc.Cursor.Y), Character: uint32(loc.Cursor.X + 1)},
			},
			Display: h.displayFor(loc),
		})
	}
	return ret
}
