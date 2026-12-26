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
	"sync"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/ide/diffrpc"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/text"
)

// diffviewHost is the workspace of e, where its reviews open: its windows
// through b, which opens directories in the file explorer, and editors
// of ed, which tells the workspace of none of its events.
type diffviewHost struct {
	e   *ex
	b   diffviewBrowser
	ed  text.Editor
	cfg idediff.Config
}

var _ idediff.Host = diffviewHost{}

func newDiffviewHost(e *ex, ed text.Editor, cfg idediff.Config) diffviewHost {
	cfg.ButtonImages = e.comp.Browser().ButtonImages
	b := diffviewBrowser{browserAdapter: newBrowserAdapter(newExtensionBrowser(e)), comp: &e.comp, owned: new(browser.Owned)}
	return diffviewHost{e: e, b: b, ed: ed, cfg: cfg}
}

func (h diffviewHost) Browser() idediff.Browser {
	return h.b
}

func (h diffviewHost) Prompter() browserapi.Prompter {
	return h.b
}

func (h diffviewHost) SubscribeEvents(types []textapi.EventType, sub textapi.EventHandler) error {
	return h.e.comp.SubscribeEvents(types, sub)
}

func (h diffviewHost) Sched(fn func()) bool {
	return h.e.sched(fn)
}

func (h diffviewHost) Parser() syntaxapi.Parser {
	return h.e.parser
}

func (h diffviewHost) Config() idediff.Config {
	return h.cfg
}

func (h diffviewHost) Clipboard() clipboard.Register {
	return h.e.clip
}

// Edit opens buf without centering the cursor it moves, so the panes of
// a split view scroll alike.
func (h diffviewHost) Edit(uri workspaceapi.URI, buf *cell.Buffer) (text.Handler, error) {
	return h.ed.Edit(text.WithoutAutoCenter(context.Background()), uri, buf, true, false)
}

func (h diffviewHost) Composer() text.Editor {
	return h.ed
}

func (h diffviewHost) Opened(uri workspaceapi.URI) bool {
	_, ok := h.e.comp.Resource(uri)
	return ok
}

func (h diffviewHost) Loading(msg string) (done func()) {
	return h.e.loading.start(msg).done
}

// diffviewBrowser is the windows of the workspace of comp as its reviews
// lay them out: an extension's, plus the layout a review takes over and
// gives back. Its CloseTab closes the tabs it created only, so that a
// review that opens a file the user opened meanwhile leaves it open.
type diffviewBrowser struct {
	browserAdapter
	comp  *text.Component
	owned *browser.Owned
}

var _ idediff.Browser = diffviewBrowser{}

func (b diffviewBrowser) Tab(
	uri workspaceapi.URI, icon rune, name string, h browserapi.Handler,
) (browserapi.Handler, error) {
	return b.owned.Tab(b.comp, uri, icon, name, h)
}

func (b diffviewBrowser) Open(uri workspaceapi.URI) (browserapi.Handler, error) {
	return b.owned.Open(b.comp, uri)
}

func (b diffviewBrowser) CloseTab(uri workspaceapi.URI) error {
	return b.owned.CloseTab(b.comp, uri)
}

func (b diffviewBrowser) OnWindowClose(fn func(browserapi.Handler)) func() {
	return b.comp.Browser().SubscribeWindowClose(fn)
}

func (b diffviewBrowser) Split(
	o browserapi.Orientation, w browserapi.Window, h browserapi.Handler,
) (browserapi.Window, error) {
	h, err := b.live(h)
	if err != nil {
		return nil, err
	}
	return b.browserAdapter.Split(o, w, h)
}

func (b diffviewBrowser) SetWindowContent(w browserapi.Window, h browserapi.Handler) error {
	h, err := b.live(h)
	if err != nil {
		return err
	}
	return b.browserAdapter.SetWindowContent(w, h)
}

// live returns the tab h is now. A review puts back the tabs of the
// layout it covered, which the user may have closed, or closed and
// opened again, meanwhile.
func (b diffviewBrowser) live(h browserapi.Handler) (browserapi.Handler, error) {
	t, ok := h.(*browser.Tab)
	if !ok {
		return h, nil
	}
	live, ok := b.comp.Resource(t.URI())
	if !ok {
		return nil, fmt.Errorf("tab %s is closed", t.URI())
	}
	return live, nil
}

func (b diffviewBrowser) Layout() (browser.Layout, error) {
	return b.comp.Browser().Layout(), nil
}

func (b diffviewBrowser) SetFocus(w browserapi.Window) error {
	bw, ok := b.comp.Window(w.WindowID())
	if !ok {
		return fmt.Errorf("window %d not found", w.WindowID())
	}
	_, err := b.comp.SetFocus(bw)
	return err
}

func (b diffviewBrowser) SetWindowSize(w browserapi.Window, width, height int) error {
	bw, ok := b.comp.Window(w.WindowID())
	if !ok {
		return fmt.Errorf("window %d not found", w.WindowID())
	}
	if !b.comp.Browser().SetWindowSize(bw, width, height) {
		return fmt.Errorf("cannot size window %d to %dx%d", w.WindowID(), width, height)
	}
	return nil
}

var errWorkspaceClosed = errors.New("the workspace closed")

// diffviewReviews is d as extensions read it: from any goroutine, each
// call running on the UI goroutine, which sched runs functions on.
type diffviewReviews struct {
	d     *idediff.Diffview
	sched func(func()) bool
}

var _ diffrpc.Reviews = diffviewReviews{}

// run runs fn on the UI goroutine and waits for it. Once ctx ends first,
// it returns ctx.Err() and fn does not run.
func (r diffviewReviews) run(ctx context.Context, fn func()) error {
	var (
		mu        sync.Mutex
		abandoned bool
	)
	done := make(chan struct{})
	if !r.sched(func() {
		mu.Lock()
		defer mu.Unlock()
		if abandoned {
			return
		}
		fn()
		close(done)
	}) {
		return errWorkspaceClosed
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
	}
	mu.Lock()
	defer mu.Unlock()
	select {
	case <-done:
		return nil
	default:
		abandoned = true
		return ctx.Err()
	}
}

// untilDone runs cancel on the UI goroutine once ctx ends.
func (r diffviewReviews) untilDone(ctx context.Context, cancel func()) {
	go debug.CapturePanicReport(func() {
		<-ctx.Done()
		// A workspace that closed has no reviews left to cancel.
		_ = r.sched(cancel)
	})
}

func (r diffviewReviews) Current(ctx context.Context) (rev diffapi.Review, ok bool, err error) {
	err = r.run(ctx, func() { rev, ok = r.d.Current() })
	return rev, ok, err
}

func (r diffviewReviews) Subscribe(ctx context.Context, fn func(diffapi.Event)) error {
	var cancel func()
	if err := r.run(ctx, func() { cancel = r.d.Subscribe(fn) }); err != nil {
		return err
	}
	r.untilDone(ctx, cancel)
	return nil
}

func (r diffviewReviews) AddComments(
	ctx context.Context, root workspaceapi.URI, head string, cs []diffapi.Comment,
) (errs []error, err error) {
	if runErr := r.run(ctx, func() { errs, err = r.d.AddComments(root, head, cs) }); runErr != nil {
		return nil, runErr
	}
	return errs, err
}

func (r diffviewReviews) AddAction(ctx context.Context, cfg diffapi.ActionConfig, a diffapi.Action) error {
	var remove func()
	if err := r.run(ctx, func() { remove = r.d.AddAction(cfg, a) }); err != nil {
		return err
	}
	r.untilDone(ctx, remove)
	return nil
}
