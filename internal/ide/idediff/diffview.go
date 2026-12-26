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

// Package idediff opens a code review of a git diff: it swaps the
// layout of the workspace for a toolbar, a tree of the changed files and
// one or two diff panes, and puts the layout back on close.
package idediff

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/diffapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/idelsp/languages"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/text"
)

const (
	commandName = "diffview"
	// loaders bounds how many files load or highlight at once.
	loaders = 4
	// refreshDelay debounces the refresh that saving a file triggers.
	refreshDelay = 300 * time.Millisecond
	// loadPause is how many times as long as showing the files that
	// loaded took a review waits before it shows more. Showing any costs
	// time in proportion to the whole diff, on the goroutine that draws
	// and handles input.
	loadPause = 3
	// readingChanges is what a review says it does while it reads its
	// diff.
	readingChanges = "Reading the changes…"
)

// Host is the workspace a review opens in. A review calls its methods,
// and the workspace calls the handlers and the event handlers the review
// installs, on one goroutine at a time: the one Sched runs functions on.
type Host interface {
	// Browser lays out the windows of the workspace, opens its files and
	// links and notifies the user.
	Browser() Browser
	Prompter() browserapi.Prompter
	// SubscribeEvents subscribes h to the events of the tabs of the
	// workspace.
	SubscribeEvents(types []textapi.EventType, h textapi.EventHandler) error
	// Sched runs fn on the goroutine of the review, and reports false
	// when it won't.
	Sched(fn func()) bool
	// Parser highlights source; nil disables highlighting.
	Parser() syntaxapi.Parser
	Config() Config
	// Clipboard is where reviews and links are copied to.
	Clipboard() clipboard.Register
	// Edit opens buf, addressed by uri, read-only in the editor the user
	// configured. The editor is the review's own: the workspace hears of
	// none of its events.
	Edit(uri workspaceapi.URI, buf *cell.Buffer) (text.Handler, error)
	// Composer is the editor Edit opens buffers in, for the user to write
	// comments with.
	Composer() text.Editor
	// Opened reports whether the workspace has the file of uri open, in
	// a window or not.
	Opened(uri workspaceapi.URI) bool
	// Loading shows the user that msg takes a while, until done is
	// called.
	Loading(msg string) (done func())
}

// Browser is the windows of the workspace as a review lays them out:
// those of an extension, plus the layout the review takes over and gives
// back.
type Browser interface {
	browserapi.Browser
	// Layout returns what the window manager shows.
	Layout() (browser.Layout, error)
	// SetFocus moves the focus to win.
	SetFocus(win browserapi.Window) error
	// SetWindowSize sets the outer size of tiled win, frame included,
	// and makes it the size win resets to; 0 leaves a dimension as it
	// is.
	SetWindowSize(win browserapi.Window, width, height int) error
	// CloseTab closes the tab of uri if this Browser created it with Tab
	// or Open; otherwise it fails with browser.ErrNotOwner. A window
	// that showed the tab shows another.
	CloseTab(uri workspaceapi.URI) error
	// OnWindowClose has fn called with what each window showed, a tab
	// Tab returned or other content, once the window leaves the layout,
	// whoever closed it, until cancel is called. A window that shows
	// something else instead does not close. fn runs as the window
	// closes, and must leave the layout alone.
	OnWindowClose(fn func(content browserapi.Handler)) (cancel func())
}

// Editor is the part of text.Editor the diffview command subscribes to.
type Editor interface {
	SubscribeCommand(textapi.CommandManual, text.CommandHandler) error
}

// WithDiffview opens reviews in host, as New does, and installs the
// diffview command on ed. Reviews read the repository holding cwd
// through exec and fs.
func WithDiffview(
	ed Editor, host Host,
	cwd workspaceapi.URI, exec workspaceapi.Executor, fs workspaceapi.FileSystem,
) (*Diffview, error) {
	d, err := New(host, cwd, vctrl.NewGitRevisions(cwd, exec, fs))
	if err != nil {
		return nil, err
	}
	if err := ed.SubscribeCommand(manual(), d); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

// New returns a Diffview that opens the reviews Open asks for in host,
// of the repository holding cwd, read through revs. It installs no
// command. Saving a file refreshes a review of the working tree.
func New(host Host, cwd workspaceapi.URI, revs vctrl.Revisions) (*Diffview, error) {
	ctx, cancel := context.WithCancel(context.Background())
	d := &Diffview{host: host, revs: revs, cwd: cwd, ctx: ctx, cancel: cancel, primed: map[string]bool{}}
	d.base = host.Config().BaseURI
	if d.base == (workspaceapi.URI{}) {
		d.base = diffview.BaseURI()
	}
	events := []textapi.EventType{textapi.EventTypeFlush, textapi.EventTypeFocus}
	if err := host.SubscribeEvents(events, d); err != nil {
		cancel()
		return nil, err
	}
	d.unwatch = host.Browser().OnWindowClose(d.windowClosed)
	return d, nil
}

// Manual is the manual of the diffview command.
func Manual() textapi.CommandManual {
	return manual()
}

func manual() textapi.CommandManual {
	return textapi.CommandManual{
		Name:     commandName,
		Summary:  "Review a git diff with a file tree and split or unified panes",
		Synopsis: "[<range>|<pull request>] | <subcommand>",
		Commands: []textapi.CommandManual{
			{
				Name: "open",
				Summary: "Review the working tree against HEAD, a range: <rev>, <a>..<b> or <a>...<b>, " +
					"or a pull request: its address, #N or !N",
				Synopsis: "[<range>|<pull request>]",
			},
			{Name: "close", Summary: "Close the review and restore the previous layout, asking first when it has comments"},
			{Name: "view", Summary: "Show the diff split or unified", Synopsis: "split|unified|toggle"},
			{Name: "expand", Summary: "Unfold the current file, a file or all files", Synopsis: "[all|<file>]"},
			{Name: "collapse", Summary: "Fold the current file, a file or all files", Synopsis: "[all|<file>]"},
			{Name: "toggle", Summary: "Fold or unfold the current file or a file", Synopsis: "[<file>]"},
			{Name: "next", Summary: "Move to the next change, file or comment", Synopsis: "hunk|file|comment"},
			{Name: "prev", Summary: "Move to the previous change, file or comment", Synopsis: "hunk|file|comment"},
			{
				Name:     "comment",
				Summary:  "Comment on the line under the cursor or the selected lines, on the file, or delete the comment under the cursor",
				Synopsis: "[file|delete]",
			},
			{Name: "summary", Summary: "Write the summary of the review"},
			{Name: "submit", Summary: "Submit the comments and the summary of the review"},
			{Name: "host", Summary: "Open the comparison on the code host of the repository"},
			{Name: "config", Summary: "Open the display settings of the review"},
			{Name: "refresh", Summary: "Reload the changes of the review"},
			{Name: "restore", Summary: "Put back the checkout a review left behind"},
		},
	}
}

// CheckBinding returns an error unless sub, a value of
// Config.KeyBindings, starts with a subcommand of diffview.
func CheckBinding(sub string) error {
	fields := strings.Fields(sub)
	if len(fields) == 0 {
		return errors.New("empty subcommand")
	}
	for _, c := range manual().Commands {
		if c.Name == fields[0] {
			return nil
		}
	}
	return fmt.Errorf("unknown diffview subcommand %q", fields[0])
}

// Diffview opens and drives at most one review at a time.
type Diffview struct {
	host   Host
	revs   vctrl.Revisions
	cwd    workspaceapi.URI
	ctx    context.Context
	cancel context.CancelFunc
	// base is the namespace of the addresses of the tabs of reviews.
	base workspaceapi.URI

	cur        *review
	opening    bool
	refreshing bool
	refreshAt  *time.Timer
	closed     bool
	// primed holds the languages whose tools a review started.
	primed map[string]bool
	// sinks returns where a review of a GitSource goes, given where it
	// goes when nothing else takes it.
	sinks func(src *GitSource, fallback Sink) Sink
	// targets parses what the diffview command reviews, and checkouts
	// opens the reviews of what isn't checked out; nil reviews ranges
	// only, as they stand.
	targets   MultiSource
	checkouts Checkouts
	// releasing is closed once the lease of the last review closed is
	// put back.
	releasing chan struct{}
	// subs hear of the reviews, in the order Subscribe added them.
	subs   []subscriber
	lastID int
	// submitActions are the actions AddAction added to submit reviews,
	// which the prompts offer after the review's own destination, in the
	// order they were added.
	submitActions []*extraAction
	// toolbarActions are the actions AddAction added to the toolbar,
	// which shows them in the order they were added.
	toolbarActions []*extraAction
	// waiting counts the key bindings scheduled to run.
	waiting int
	// unwatch stops hearing of the windows that close.
	unwatch func()
}

type subscriber struct {
	id int
	fn func(diffapi.Event)
}

// extraAction is an action AddAction added.
type extraAction struct {
	label  string
	action diffapi.Action
	// running means the action of a button runs, so a click does nothing.
	running bool
}

// Current returns the open review with what the user has written so far;
// ok is false when no review is open. Reading it changes nothing.
func (d *Diffview) Current() (r diffapi.Review, ok bool) {
	if d.cur == nil || d.cur.closing {
		return diffapi.Review{}, false
	}
	return d.api(d.cur), true
}

func (d *Diffview) api(r *review) diffapi.Review {
	return r.Review().API(r.title, r.Root(), r.Range)
}

// Subscribe has fn hear of a review once it shows, of each change to its
// summary or comments, and of it closing, until cancel is called. fn
// runs on the UI goroutine, where cancel must run too.
func (d *Diffview) Subscribe(fn func(diffapi.Event)) (cancel func()) {
	d.lastID++
	id := d.lastID
	d.subs = append(d.subs, subscriber{id: id, fn: fn})
	return func() {
		d.subs = slices.DeleteFunc(d.subs, func(s subscriber) bool { return s.id == id })
	}
}

func (d *Diffview) publish(t diffapi.EventType, r *review) {
	if len(d.subs) == 0 {
		return
	}
	ev := diffapi.Event{Type: t, Review: d.api(r)}
	for _, s := range slices.Clone(d.subs) {
		s.fn(ev)
	}
}

// AddComments adds cs, which the user can then edit and delete as their
// own, to the open review of the repository at root whose head is head,
// and fails with diffapi.ErrNoReview when it is not open. errs is
// aligned with cs: a nil error means that comment was added. A comment is
// refused when its path is not one of the review's files, when the sink
// of the review does not take its lines, or when its body is blank. It
// runs on the UI goroutine.
func (d *Diffview) AddComments(root workspaceapi.URI, head string, cs []diffapi.Comment) (errs []error, err error) {
	r := d.cur
	if r == nil || r.closing || r.Root().String() != root.String() || r.Range.Head != head {
		return nil, diffapi.ErrNoReview
	}
	checker, _ := r.sink.(Checker)
	errs = make([]error, len(cs))
	r.Batch(func() {
		for k, c := range cs {
			errs[k] = d.addComment(r, checker, diffview.CommentOf(c))
		}
	})
	return errs, nil
}

func (d *Diffview) addComment(r *review, checker Checker, c diffview.Comment) error {
	i, ok := r.FileIndex(c.Path)
	if !ok {
		return fmt.Errorf("%s is not in the review", c.Path)
	}
	c.Path = r.Files()[i].Change.Path()
	if !c.File && (c.Start.Line < 0 || c.End.Line < 0) {
		return errors.New("the comment is on no line")
	}
	if checker != nil {
		if err := checker.Check(c.Anchor); err != nil {
			return err
		}
	}
	if r.AddCommentBy(c.Author, c.Anchor, c.Body, c.Quote) == 0 {
		return errors.New("the comment is blank")
	}
	return nil
}

// AddAction offers a, labelled cfg.Label, until remove is called: as a
// button on the toolbar of the reviews, after those added before, or,
// when cfg.Submit is set, in the prompts that submit and close reviews,
// after the review's own destination. Clicking its button runs a off the
// UI goroutine on the review as it is then, unless it is running already;
// picking it in a prompt submits the review to it. Either shows what a
// answers. It and remove run on the UI goroutine. A review the user
// submits to a after remove stays open, and a run of its button that
// remove interrupts still shows its result.
func (d *Diffview) AddAction(cfg diffapi.ActionConfig, a diffapi.Action) (remove func()) {
	e := &extraAction{label: cfg.Label, action: a}
	list := &d.toolbarActions
	if cfg.Submit {
		list = &d.submitActions
	}
	*list = append(*list, e)
	d.syncButtons()
	return func() {
		*list = slices.DeleteFunc(*list, func(o *extraAction) bool { return o == e })
		d.syncButtons()
	}
}

// syncButtons shows the buttons of the actions on the toolbar of the open
// review.
func (d *Diffview) syncButtons() {
	if r := d.cur; r != nil && r.toolbar != nil {
		r.toolbar.SetExtra(d.buttonLabels())
	}
}

func (d *Diffview) buttonLabels() []string {
	ret := make([]string, len(d.toolbarActions))
	for i, a := range d.toolbarActions {
		ret[i] = a.label
	}
	return ret
}

// runButton runs the action of the button at i of the toolbar of r.
func (d *Diffview) runButton(r *review, i int) {
	if i < 0 || i >= len(d.toolbarActions) || r.closing {
		return
	}
	a := d.toolbarActions[i]
	if a.running {
		return
	}
	a.running = true
	rev := d.api(r)
	go debug.CapturePanicReport(func() {
		res, err := a.action.Run(d.ctx, rev)
		d.host.Sched(func() {
			a.running = false
			if err != nil {
				d.notify(browserapi.LevelWarn, "%s: %v", a.label, err)
				return
			}
			d.showResult(resultOf(a.label, res), browserapi.LevelInfo)
		})
	})
}

// showResult shows res, what an action or the review's own destination
// answered, telling its message at level.
func (d *Diffview) showResult(res Result, level browserapi.NotificationLevel) {
	if res.Message != "" {
		d.notify(level, "%s", res.Message)
	}
	if res.URL != nil {
		if err := d.link(res.URL); err != nil {
			d.notify(browserapi.LevelError, "diffview: %s: %v", res.URL, err)
		}
	}
}

// resultOf is res, which the action labelled label answered, as the
// review's own destination answers. An address that doesn't parse is
// dropped: the action did what it did, so it is no reason to fail it.
func resultOf(label string, res diffapi.Result) Result {
	ret := Result{Message: res.Message}
	if res.URL == "" {
		return ret
	}
	u, err := url.Parse(res.URL)
	if err != nil {
		logrus.Debugf("diffview: %s answered with an invalid address %q: %v", label, res.URL, err)
		return ret
	}
	ret.URL = u
	return ret
}

// Checkouts opens the reviews of what the workspace hasn't checked out:
// a pull request, or a range whose head isn't HEAD. Its methods run on
// the UI goroutine, and do their work off it.
type Checkouts interface {
	// Checkout opens the review of ref, which arg names, wherever it
	// opens: here, with Diffview.Open, or in another workspace.
	Checkout(arg string, ref Ref) error
	// Restore puts back the checkout a review left behind, as when Rune
	// quit before the review closed.
	Restore() error
}

// SetCheckouts makes the diffview command review what targets parses,
// through c.
func (d *Diffview) SetCheckouts(targets MultiSource, c Checkouts) {
	d.targets, d.checkouts = targets, c
}

// Reviewing returns the key of the open review, empty when none is.
func (d *Diffview) Reviewing() string {
	if d.cur == nil || d.cur.closing {
		return ""
	}
	return d.cur.key
}

// Releasing returns a channel closed once the checkout of the last
// review closed is put back.
func (d *Diffview) Releasing() <-chan struct{} {
	if d.releasing == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return d.releasing
}

// SetSinks makes sinks choose where a review of a GitSource without a
// Sink of its own goes, given the Sink that copies it.
func (d *Diffview) SetSinks(sinks func(src *GitSource, fallback Sink) Sink) {
	d.sinks = sinks
}

// GitSource returns a source of the range spec, as NewGitSource does, of
// the repository the reviews of d read.
func (d *Diffview) GitSource(spec, id string) *GitSource {
	return NewGitSource(d.revs, d.cwd, spec, id)
}

// Root is the directory of the workspace the reviews of d read.
func (d *Diffview) Root() workspaceapi.URI {
	return d.cwd
}

// MarkdownSink returns a Sink that copies a review titled title as
// Markdown; a reason, when set, says why it is copied instead of sent.
func (d *Diffview) MarkdownSink(title, reason string) Sink {
	return MarkdownSink{Host: d.host, Title: title, Reason: reason}
}

// Close closes the open review.
func (d *Diffview) Close() error {
	if d.closed {
		return nil
	}
	d.closed = true
	d.cancel()
	d.unwatch()
	if d.refreshAt != nil {
		d.refreshAt.Stop()
	}
	if d.cur != nil {
		d.closeReview(d.cur, false)
	}
	return nil
}

// review is an open review: its session and the windows showing it.
type review struct {
	*diffview.Session
	src Source
	key string
	// target is the argument of diffview that opens the review again.
	target string
	lease  Lease
	sink   Sink
	// sinks counts the sinks the review went to, which sinks of any
	// type tell apart.
	sinks int
	// copy is the copy of the sink, once resolved.
	copy Copy
	// live means saving a file refreshes the review.
	live    bool
	onClose func()

	title string
	// snap is the layout the review replaced, with the windows it had
	// then, which the review closed.
	snap browser.Layout

	panes []*diffview.Pane
	// tabs are the handles of the tabs of panes, which the browser shows.
	tabs []browserapi.Handler
	// hidden means the window of a pane closed. Its tab stays open until
	// the panes show again or the review closes, which shows it in place
	// of the tree or the toolbar when nothing else is left, and closes
	// it: a window whose tab closes shows another.
	hidden bool
	tree   *diffview.Tree
	// treeWin, tbWin and panel are the windows of the tree, the toolbar
	// and the settings panel, nil once closed.
	treeWin browserapi.Window
	toolbar *diffview.Toolbar
	tbWin   browserapi.Window
	panel   browserapi.Window
	// composer is the window of the composer open on the review,
	// composerH the composer, and composing what it writes.
	composer  browserapi.Window
	composerH *diffview.Composer
	composing draft

	ctx    context.Context
	cancel context.CancelFunc
	sem    chan struct{}
	loads  loads
	// loading ends what the workspace shows while the file under the
	// cursor loads, nil while none does.
	loading func()
	// switching suppresses closing the review while its panes swap.
	switching bool
	closing   bool
	// asking means a prompt of the review is open, and submitting that
	// its sink is delivering it.
	asking, submitting bool
}

// uriKey tells the resources of r apart from those of another review of
// the same range: a review of a range the command opened needs none.
func (r *review) uriKey() string {
	if g, ok := r.src.(*GitSource); ok && g.id == "" {
		return ""
	}
	return r.key
}

// HandleCommand satisfies text.CommandHandler.
func (d *Diffview) HandleCommand(ctx context.Context, cmd textapi.Command) error {
	if cmd.Name != commandName {
		return nil
	}
	if len(cmd.Args) == 0 {
		return d.open("")
	}
	args := cmd.Args[1:]
	arg := strings.Join(args, " ")
	switch cmd.Args[0] {
	case "open":
		return d.open(arg)
	case "close":
		r, err := d.review()
		if err != nil {
			return err
		}
		d.requestClose(r, nil, nil)
		return nil
	case "view":
		return d.view(arg)
	case "expand":
		return d.fold(arg, false)
	case "collapse":
		return d.fold(arg, true)
	case "toggle":
		return d.toggle(arg)
	case "next":
		return d.move(arg, true)
	case "prev":
		return d.move(arg, false)
	case "comment":
		return d.comment(arg)
	case "summary":
		r, err := d.review()
		if err != nil {
			return err
		}
		return d.compose(r, draft{summary: true})
	case "submit":
		r, err := d.review()
		if err != nil {
			return err
		}
		d.submit(r)
		return nil
	case "host":
		return d.openHost()
	case "config":
		return d.config()
	case "refresh":
		return d.refresh(true)
	case "restore":
		return d.restore()
	}
	return d.open(strings.Join(cmd.Args, " "))
}

// Complete satisfies text.CommandHandler.
func (d *Diffview) Complete(
	_ context.Context, cmd textapi.Command,
) (iterator.Iterator[string], string, error) {
	if cmd.Name != commandName || len(cmd.Args) == 0 {
		return iterator.Empty[string](), "", nil
	}
	switch cmd.Args[0] {
	case "view":
		return iterator.FromSlice([]string{"split", "unified", "toggle"}), "", nil
	case "next", "prev":
		return iterator.FromSlice([]string{"hunk", "file", "comment"}), "", nil
	case "comment":
		return iterator.FromSlice([]string{"file", "delete"}), "", nil
	case "expand", "collapse", "toggle":
		ret := []string{}
		if cmd.Args[0] != "toggle" {
			ret = append(ret, "all")
		}
		if d.cur != nil {
			for _, f := range d.cur.Files() {
				ret = append(ret, f.Change.Path())
			}
		}
		return iterator.FromSlice(ret), "", nil
	}
	return iterator.Empty[string](), "", nil
}

// Handle satisfies textapi.EventHandler: saving a file refreshes a
// review of the working tree, saving a composer closes it, saving any
// other window of the review asks to submit it, and the focus moving to
// a tab closes the settings panel and brings a pane that takes it to the
// cursor of the review, which it did not follow while out of focus.
func (d *Diffview) Handle(_ context.Context, ev textapi.Event) bool {
	if d.closed {
		return true
	}
	switch {
	case d.cur == nil || d.cur.closing:
	case ev.Type == textapi.EventTypeFocus:
		d.focused(d.cur, ev.URI)
	case ev.Type == textapi.EventTypeFlush && d.flushed(d.cur, ev.URI):
	case ev.Type == textapi.EventTypeFlush && d.cur.live && d.host.Config().AutoRefresh:
		d.refreshSoon(d.cur)
	}
	return false
}

func (d *Diffview) focused(r *review, uri workspaceapi.URI) {
	if r.panel != nil {
		panel := r.panel
		r.panel = nil
		d.host.Sched(func() { _ = d.host.Browser().CloseWindow(panel) })
	}
	for _, p := range r.panes {
		if p.URI().String() == uri.String() {
			p.Follow(true)
			return
		}
	}
}

// flushed reports whether uri is of a window of r, and does what saving
// it means, once the event is handled: the workspace is still telling
// others of it.
func (d *Diffview) flushed(r *review, uri workspaceapi.URI) bool {
	is := func(f text.Flushable) bool { return f.FlushURI().String() == uri.String() }
	if c := r.composerH; c != nil && is(c) {
		d.host.Sched(func() {
			if r.composerH == c {
				d.closeComposer(r)
			}
		})
		return true
	}
	if !is(r.toolbar) && !is(r.tree) && !slices.ContainsFunc(r.panes, func(p *diffview.Pane) bool { return is(p) }) {
		return false
	}
	d.host.Sched(func() {
		if d.cur == r && !r.closing {
			d.submit(r)
		}
	})
	return true
}

func (d *Diffview) refreshSoon(r *review) {
	if d.refreshAt != nil {
		d.refreshAt.Stop()
	}
	d.refreshAt = time.AfterFunc(refreshDelay, func() {
		d.host.Sched(func() {
			if d.cur == r && !d.closed {
				_ = d.refresh(false)
			}
		})
	})
}

var errNoReview = errors.New("no diffview is open")

// SavedLayout returns the tiled windows the open review replaced, by the
// IDs they had, so the workspace can save them in place of the review's.
// ok is false when no review is open.
func (d *Diffview) SavedLayout() (layout browser.Layout, ok bool) {
	if d.cur == nil || d.cur.closing {
		return browser.Layout{}, false
	}
	return d.cur.snap, true
}

func (d *Diffview) notify(level browserapi.NotificationLevel, format string, args ...any) {
	_, _ = d.host.Browser().Notify(level, format, args...)
}

// progress shows msg as a notification that lasts until done is called.
func (d *Diffview) progress(msg string) (done func()) {
	b := d.host.Browser()
	id, err := b.Notify(browserapi.LevelInfo, "%s", msg)
	if err != nil || b.UpdateNotificationProgress(id, "", 0, 1) != nil {
		return func() {}
	}
	return func() { _ = b.UpdateNotificationProgress(id, "", 1, 1) }
}

func (d *Diffview) prompt(cfg browserapi.PromptConfig, h handler.PromptHandler) {
	if _, err := d.host.Prompter().Prompt(cfg, h); err != nil {
		d.notify(browserapi.LevelError, "diffview: %v", err)
		_ = h.OnClose()
	}
}

// link opens u, or copies it as Config.HostLink says.
func (d *Diffview) link(u *url.URL) error {
	if d.host.Config().HostLink == HostLinkCopy {
		s := u.String()
		if err := copyText(d.host, s); err != nil {
			return fmt.Errorf("copy URL to clipboard: %w", err)
		}
		d.notify(browserapi.LevelSuccess, "copied URL %s to clipboard", s)
		return nil
	}
	uri, err := workspaceapi.ParseURI(u.String())
	if err != nil {
		return err
	}
	return d.host.Browser().Show(uri)
}

func copyText(h Host, s string) error {
	return h.Clipboard().Copy(clipboard.DefaultRegisterID, clipboard.Data{Text: s})
}

func (d *Diffview) review() (*review, error) {
	if d.cur == nil {
		return nil, errNoReview
	}
	return d.cur, nil
}

var (
	// ErrReviewOpen is returned by Open while another review holds
	// comments.
	ErrReviewOpen = errors.New("finish the open review first")
	// ErrNoChanges is reported to Request.OnOpen for a source without
	// changes.
	ErrNoChanges = errors.New("no changes")
	errClosed    = errors.New("diffview is closed")
)

// open opens a review of spec, a range or a pull request. A review with
// comments or a summary asks what to do with them before it closes, and
// before anything is fetched or checked out.
func (d *Diffview) open(spec string) error {
	spec = strings.TrimSpace(spec)
	req := Request{Source: d.GitSource(spec, "")}
	next := func() error { return d.Open(req) }
	if d.checkouts != nil {
		ref, err := d.targets.Parse(spec)
		if err != nil {
			return err
		}
		next = func() error {
			// The checkout of the open review goes back before the next
			// review looks at the workspace.
			if r := d.cur; r != nil && r.lease != nil && r.target != spec {
				d.closeReview(r, true)
			}
			return d.checkouts.Checkout(spec, ref)
		}
	}
	if r := d.cur; r != nil && r.key != req.Source.Key() && r.target != spec && !r.Review().Empty() {
		d.requestClose(r, func() {
			if err := next(); err != nil {
				d.notifyErr(err)
			}
		}, func() {
			d.notify(browserapi.LevelInfo, "Finish the open review first.")
		})
		return nil
	}
	return next()
}

// notifyErr tells the user err: as it says when it's a sentence for
// them.
func (d *Diffview) notifyErr(err error) {
	var np *NotPostableError
	if errors.As(err, &np) {
		d.notify(browserapi.LevelWarn, "%s", np.Reason)
		return
	}
	d.notify(browserapi.LevelError, "diffview: %v", err)
}

// restore puts back the checkout of the open review, by closing it, or
// else the checkout a review left behind.
func (d *Diffview) restore() error {
	if r := d.cur; r != nil && r.lease != nil {
		d.requestClose(r, nil, nil)
		return nil
	}
	if d.checkouts == nil {
		return errors.New("no review left a checkout behind")
	}
	return d.checkouts.Restore()
}

// Open opens a review of req.Source in place of the layout of the
// workspace, once it read the changes; it fails with ErrReviewOpen while
// another review holds comments or a summary. Opening the source of the
// open review shows it, sending it to the sink of req, if any.
func (d *Diffview) Open(req Request) error {
	if d.closed {
		return errClosed
	}
	key := req.Source.Key()
	if r := d.cur; r != nil {
		if r.key == key {
			if req.Sink != nil {
				d.replaceSink(r, req)
			}
			d.focusPane(r)
			if req.OnOpen != nil {
				req.OnOpen(nil)
			}
			return nil
		}
		d.closeComposer(r)
		if !r.Review().Empty() {
			d.focusPane(r)
			return ErrReviewOpen
		}
		d.closeReview(r, true)
	}
	if d.opening {
		return errors.New("diffview is already opening")
	}
	d.opening = true
	done := d.host.Loading(readingChanges)
	released := d.Releasing()
	go debug.CapturePanicReport(func() {
		<-released
		c, err := req.Source.Read(d.ctx)
		d.host.Sched(func() {
			d.opening = false
			defer done()
			switch {
			case d.closed:
				err = errClosed
			case err != nil:
			case len(c.Files) == 0:
				err = fmt.Errorf("%w in %s", ErrNoChanges, c.Title)
			default:
				err = d.show(req, c)
			}
			switch {
			case req.OnOpen != nil:
				req.OnOpen(err)
			case errors.Is(err, errClosed):
			case errors.Is(err, ErrNoChanges):
				d.notify(browserapi.LevelInfo, "diffview: %v", err)
			case err != nil:
				d.notify(browserapi.LevelError, "diffview: %v", err)
			}
		})
	})
	return nil
}

// replaceSink sends r where req says, telling the request that opened r
// that it closed.
func (d *Diffview) replaceSink(r *review, req Request) {
	if r.onClose != nil {
		r.onClose()
	}
	r.sink, r.onClose = req.Sink, req.OnClose
	r.sinks++
	d.resolveCopy(r)
}

// sinkOf returns where a review of src titled title goes when its
// request names no sink.
func (d *Diffview) sinkOf(src Source, title string) Sink {
	fallback := MarkdownSink{Host: d.host, Title: title}
	if g, ok := src.(*GitSource); ok && d.sinks != nil {
		return d.sinks(g, fallback)
	}
	return fallback
}

func (d *Diffview) show(req Request, c Changes) error {
	cfg := d.host.Config()
	s := diffview.NewSession(c.Range, c.Root, c.Files, cfg.Options)
	total := 0
	for _, f := range c.Files {
		total += f.Adds + f.Dels
	}
	if cfg.CollapseThreshold > 0 && total > cfg.CollapseThreshold {
		s.SetAllCollapsed(true)
	}
	if !req.Review.Empty() {
		s.SetReview(req.Review)
	}
	sink := req.Sink
	if sink == nil {
		sink = d.sinkOf(req.Source, c.Title)
	}
	ctx, cancel := context.WithCancel(d.ctx)
	r := &review{
		Session: s, src: req.Source, key: req.Source.Key(), sink: sink, live: c.Live,
		target: req.Target, lease: req.Lease, onClose: req.OnClose, title: c.Title,
		ctx: ctx, cancel: cancel, sem: make(chan struct{}, loaders),
	}
	if err := d.newTree(r); err != nil {
		cancel()
		return err
	}
	d.newToolbar(r)
	s.OnChange = func(ch diffview.Change) { d.onChange(r, ch) }

	if err := d.layout(r); err != nil {
		r.closing = true
		cancel()
		d.syncLoading(r)
		_ = r.tree.Close()
		for _, p := range r.panes {
			_ = d.host.Browser().CloseTab(p.URI())
		}
		return err
	}
	d.cur = r
	d.syncToolbar(r)
	d.ensureLoads(r)
	d.syncLoading(r)
	d.prime(r)
	d.resolveCopy(r)
	d.publish(diffapi.EventOpen, r)
	return nil
}

// newTree gives r a new tree of its files.
func (d *Diffview) newTree(r *review) error {
	cfg := d.host.Config()
	tree, err := diffview.NewTree(
		r.Session, diffview.TreeURI(d.base, r.Root(), r.Range, r.uriKey()), cfg.Styles, cfg.Icons, d.host.Edit,
	)
	if err != nil {
		return err
	}
	r.tree = tree
	r.tree.OnOpen = func(i int) { d.reveal(r, i) }
	r.tree.OnKeys = d.runKeys
	r.tree.Modal = cfg.Modal
	if keys, ok := cfg.commentKeys(); ok && !cfg.Modal {
		// Inserting comments in an editor with modes; the others need to
		// be told the key.
		r.tree.Hint = keys + " to comment"
	}
	return nil
}

// newToolbar gives r a new toolbar.
func (d *Diffview) newToolbar(r *review) {
	cfg := d.host.Config()
	r.toolbar = diffview.NewToolbar(r.title, cfg.Styles, d.buttons)
	switch _, linked := r.src.(Linker); {
	case !linked:
		r.toolbar.SetHostLabel("")
	case cfg.HostLink == HostLinkCopy:
		r.toolbar.SetHostLabel("Copy link")
	}
	r.toolbar.URI = diffview.ToolbarURI(d.base, r.Root(), r.Range, r.uriKey())
	r.toolbar.OnClick = func(a diffview.Action) { d.act(r, a) }
	r.toolbar.SetExtra(d.buttonLabels())
	r.toolbar.OnExtra = func(i int) { d.runButton(r, i) }
}

// prime starts the tools of the languages of the files r changed, such
// as their language servers, which start when the workspace opens a file
// of their language: commands run from a pane act on files no editor
// opened. Each file is opened out of sight and closed again; one the
// workspace had open already is left open, its language running. The
// review asks first, as it may own the tab of a file it opened before,
// which closing would take from the user.
func (d *Diffview) prime(r *review) {
	b := d.host.Browser()
	started := maps.Clone(d.primed)
	for _, f := range r.Files() {
		lang, _ := languages.LanguageForFile(path.Base(f.Change.NewPath))
		if !f.Change.InWorktree || lang == "" || started[lang] {
			continue
		}
		started[lang] = true
		uri := workspaceapi.Join(r.Root(), f.Change.NewPath)
		if d.host.Opened(uri) {
			d.primed[lang] = true
			continue
		}
		if _, err := b.Open(uri); err != nil {
			logrus.Debugf("diffview: start the tools of %s: %v", lang, err)
			continue
		}
		if err := b.CloseTab(uri); err != nil && !errors.Is(err, browser.ErrNotOwner) {
			logrus.Debugf("diffview: start the tools of %s: %v", lang, err)
			continue
		}
		d.primed[lang] = true
	}
}

// windowID is a window by its ID, which a snapshot keeps once the window
// is closed.
type windowID uint64

func (w windowID) WindowID() uint64 { return uint64(w) }

// frozen returns n with its windows by their IDs now.
func frozen(n browser.LayoutNode) browser.LayoutNode {
	if len(n.Children) == 0 {
		if n.Window.Window != nil {
			n.Window.Window = windowID(n.Window.Window.WindowID())
		}
		return n
	}
	children := make([]browser.LayoutNode, len(n.Children))
	for i, c := range n.Children {
		children[i] = frozen(c)
	}
	n.Children = children
	return n
}

// tile returns the tiled window of l with the ID of win.
func tile(l browser.Layout, win browserapi.Window) (browser.WindowLayout, bool) {
	if win == nil {
		return browser.WindowLayout{}, false
	}
	for _, wl := range l.Tiles.Leaves() {
		if wl.Window.WindowID() == win.WindowID() {
			return wl, true
		}
	}
	return browser.WindowLayout{}, false
}

// shown returns the tiled window of l that shows uri.
func shown(l browser.Layout, uri workspaceapi.URI) (browser.WindowLayout, bool) {
	for _, wl := range l.Tiles.Leaves() {
		if wl.URI.String() == uri.String() && wl.Content != nil {
			return wl, true
		}
	}
	return browser.WindowLayout{}, false
}

// focusTile returns the tiled window of l in focus, or else its first.
func focusTile(l browser.Layout) (browserapi.Window, bool) {
	leaves := l.Tiles.Leaves()
	for _, wl := range leaves {
		if wl.Window.WindowID() == l.Focus {
			return wl.Window, true
		}
	}
	if len(leaves) == 0 {
		return nil, false
	}
	return leaves[0].Window, true
}

func (d *Diffview) layoutNow() browser.Layout {
	l, err := d.host.Browser().Layout()
	if err != nil {
		logrus.Debugf("diffview: layout: %v", err)
	}
	return l
}

func (d *Diffview) newPane(r *review, side diffview.Side) (browserapi.Handler, error) {
	cfg := d.host.Config()
	p, err := diffview.NewPane(
		r.Session, side, diffview.PaneURI(d.base, r.Root(), r.Range, r.uriKey(), side), cfg.Styles, cfg.Hatch, d.host.Edit,
	)
	if err != nil {
		return nil, err
	}
	p.OnClose = func() { d.onPaneClose(r, p) }
	p.OnKeys = d.runKeys
	p.OnComment = func(id int) { d.editComment(r, id) }
	p.OnInsert = func(from, to int) { d.insertComment(r, p, from, to) }
	p.Modal = cfg.Modal
	name := "diff"
	switch side {
	case diffview.SideOld:
		name = "diff (old)"
	case diffview.SideNew:
		name = "diff (new)"
	}
	tab, err := d.host.Browser().Tab(p.URI(), cfg.TabIcon, name+" · "+r.title, p)
	if err != nil {
		_ = p.Close()
		return nil, err
	}
	r.panes = append(r.panes, p)
	r.tabs = append(r.tabs, tab)
	return tab, nil
}

// layout replaces the windows of the workspace with those of r: the
// toolbar on top, and the tree and the panes under it, side by side.
// Every split puts the new window right of or below the one it splits,
// whose ID stays that of the window it was.
func (d *Diffview) layout(r *review) error {
	b := d.host.Browser()
	snap, err := b.Layout()
	if err != nil {
		return err
	}
	base, ok := focusTile(snap)
	if !ok {
		return errors.New("no window to show the review in")
	}
	for _, wl := range append(snap.Tiles.Leaves(), snap.Floating...) {
		if wl.Window.WindowID() != base.WindowID() {
			if err := b.CloseWindow(wl.Window); err != nil {
				logrus.Debugf("diffview: close window %d: %v", wl.Window.WindowID(), err)
			}
		}
	}
	snap.Tiles, snap.Floating = frozen(snap.Tiles), nil
	r.snap = snap
	return d.build(r, base)
}

// build shows r in base, the one window left: the toolbar on top, and
// the tree and the panes under it, side by side.
func (d *Diffview) build(r *review, base browserapi.Window) error {
	b := d.host.Browser()
	if err := b.SetWindowContent(base, r.toolbar); err != nil {
		return err
	}
	r.tbWin = base
	r.toolbar.OnClose = func() { d.lose(r, func() { r.tbWin = nil }) }
	treeWin, err := b.Split(browserapi.OrientationBottom, base, r.tree)
	if err != nil {
		return err
	}
	r.treeWin = treeWin
	r.tree.OnClose = func() { d.lose(r, func() { r.treeWin = nil }) }
	if err := d.showPanes(r, nil); err != nil {
		return err
	}
	cfg := d.host.Config()
	_ = b.SetWindowSize(treeWin, cfg.TreeWidth, 0)
	if wl, ok := tile(d.layoutNow(), base); ok {
		// The rows of the frame are mostly empty, and room enough for the
		// images of the buttons to reach into.
		r.toolbar.SetOverflow(wl.FrameTop, wl.FrameBottom)
		_ = b.SetWindowSize(base, 0, r.toolbar.Height()+wl.FrameTop+wl.FrameBottom)
	}
	if pw := d.paneWindow(d.layoutNow(), r, 0); pw != nil {
		_ = b.SetFocus(pw)
	}
	return nil
}

// sides returns the sides the current view of r shows, a pane each.
func sides(r *review) []diffview.Side {
	if r.Options().View == diffview.ViewSplit {
		return []diffview.Side{diffview.SideOld, diffview.SideNew}
	}
	return []diffview.Side{diffview.SideUnified}
}

// showPanes puts the panes of the current view in win, splitting it
// for the new side of a split view. A nil win splits the window of the
// tree.
func (d *Diffview) showPanes(r *review, win browserapi.Window) error {
	b := d.host.Browser()
	r.hidden = false
	var tabs []browserapi.Handler
	for _, side := range sides(r) {
		tab, err := d.newPane(r, side)
		if err != nil {
			return err
		}
		tabs = append(tabs, tab)
	}
	switch {
	case win != nil:
		if err := b.SetWindowContent(win, tabs[0]); err != nil {
			return err
		}
	case r.treeWin != nil:
		w, err := b.Split(browserapi.OrientationRight, r.treeWin, tabs[0])
		if err != nil {
			return fmt.Errorf("could not split the window of the tree: %w", err)
		}
		win = w
	default:
		return errors.New("no window to show the review in")
	}
	if len(tabs) == 1 {
		return nil
	}
	if _, err := b.Split(browserapi.OrientationRight, win, tabs[1]); err != nil {
		return fmt.Errorf("could not split the window for the new side: %w", err)
	}
	return nil
}

// paneWindow returns the window of l pane i of r shows in, or nil.
func (d *Diffview) paneWindow(l browser.Layout, r *review, i int) browserapi.Window {
	if i >= len(r.panes) {
		return nil
	}
	if wl, ok := shown(l, r.panes[i].URI()); ok {
		return wl.Window
	}
	return nil
}

// ours reports whether wl is the window of the tree or of the toolbar
// of r.
func ours(r *review, wl browser.WindowLayout) bool {
	id := wl.Window.WindowID()
	return (r.treeWin != nil && id == r.treeWin.WindowID()) || (r.tbWin != nil && id == r.tbWin.WindowID())
}

// focusedPane returns the pane in focus, or the first pane.
func (d *Diffview) focusedPane(r *review) *diffview.Pane {
	l := d.layoutNow()
	for _, wl := range l.Tiles.Leaves() {
		if wl.Window.WindowID() != l.Focus {
			continue
		}
		for _, p := range r.panes {
			if p.URI().String() == wl.URI.String() {
				return p
			}
		}
	}
	if len(r.panes) == 0 {
		return nil
	}
	return r.panes[0]
}

func (d *Diffview) focusPane(r *review) {
	b := d.host.Browser()
	l := d.layoutNow()
	for i := range r.panes {
		if w := d.paneWindow(l, r, i); w != nil {
			_ = b.SetFocus(w)
			return
		}
	}
	// the panes were navigated away from: show them again where the
	// focus is
	if len(r.tabs) == 0 {
		return
	}
	for _, wl := range l.Tiles.Leaves() {
		if wl.Window.WindowID() == l.Focus {
			_ = b.SetWindowContent(wl.Window, r.tabs[0])
		}
	}
}

// onPaneClose drops p, a pane of r the user closed, and closes r: half of
// a split view is no review.
func (d *Diffview) onPaneClose(r *review, p *diffview.Pane) {
	d.lose(r, func() {
		if i := slices.Index(r.panes, p); i >= 0 {
			r.panes = slices.Delete(r.panes, i, i+1)
			r.tabs = slices.Delete(r.tabs, i, i+1)
		}
	})
}

// windowClosed closes the review when content, what a window that closed
// showed, is the tab of one of its panes. A pane out of sight is one the
// user moved away from, to come back to, unless its window is gone.
func (d *Diffview) windowClosed(content browserapi.Handler) {
	r := d.cur
	tab, ok := content.(interface{ URI() workspaceapi.URI })
	if r == nil || r.closing || r.switching || !ok {
		return
	}
	for _, p := range r.panes {
		if p.URI().String() == tab.URI().String() {
			d.lose(r, func() { r.hidden = true })
			return
		}
	}
}

// whole reports whether every part of r is open: the toolbar, the tree
// and the panes of its view, in sight.
func whole(r *review) bool {
	return !r.hidden && r.tbWin != nil && r.treeWin != nil && len(r.panes) == len(sides(r))
}

// lose drops a part of r the user closed, with drop, and closes r, as
// what is left of a review is none: a pane, the tree or the toolbar,
// whether the user closed it or its window. The parts closed before the
// user answers what becomes of the comments ask nothing more, and keeping
// reviewing shows them all again.
func (d *Diffview) lose(r *review, drop func()) {
	was := whole(r)
	drop()
	if r.switching || r.closing || !was {
		return
	}
	d.host.Sched(func() {
		if d.cur == r && !whole(r) {
			d.requestClose(r, nil, func() { d.reshow(r) })
		}
	})
}

// reshow shows what the user closed of r again, as they kept reviewing.
// The panes show in the window in focus, else in a window that shows
// nothing of r, else in that of the pane left, else next to the tree. The
// pane left moves along, so that the sides are next to each other again.
// A tree or a toolbar closed lays the whole review out again.
func (d *Diffview) reshow(r *review) {
	if d.cur != r || r.closing || whole(r) {
		return
	}
	if r.tbWin == nil || r.treeWin == nil {
		// The prompt that kept the review is still closing, and laying it
		// out again closes every window but one.
		d.host.Sched(func() {
			if d.cur == r && !r.closing && !whole(r) {
				d.relayout(r)
			}
		})
		return
	}
	b := d.host.Browser()
	l := d.layoutNow()
	left := d.paneWindow(l, r, 0)
	var win browserapi.Window
	for _, wl := range l.Tiles.Leaves() {
		if ours(r, wl) || (left != nil && wl.Window.WindowID() == left.WindowID()) {
			continue
		}
		if win == nil || wl.Window.WindowID() == l.Focus {
			win = wl.Window
		}
	}
	r.switching = true
	defer func() { r.switching = false }()
	switch {
	case win == nil:
		win = left
	case left != nil:
		_ = b.CloseWindow(left)
	}
	// A pane opens at the address of the one it replaces, which has to
	// close first.
	for _, p := range slices.Clone(r.panes) {
		_ = b.CloseTab(p.URI())
	}
	if err := d.showPanes(r, win); err != nil {
		d.notify(browserapi.LevelError, "diffview: %v", err)
		return
	}
	if win == nil {
		// The panes split the window of the tree in half.
		_ = b.SetWindowSize(r.treeWin, d.host.Config().TreeWidth, 0)
	}
	d.focusPane(r)
}

// relayout lays r out again, as it opened, in place of what is left of
// it: a toolbar closed can't come back where it was, over the tree and
// the panes.
func (d *Diffview) relayout(r *review) {
	r.switching = true
	defer func() { r.switching = false }()
	base := d.clear(r)
	_ = r.tree.Close()
	_ = r.toolbar.Close()
	if base == nil {
		base, _ = focusTile(d.layoutNow())
	}
	err := d.newTree(r)
	if err == nil {
		d.newToolbar(r)
		err = d.build(r, base)
	}
	if err != nil {
		d.notify(browserapi.LevelError, "diffview: %v", err)
		return
	}
	d.syncToolbar(r)
}

func (d *Diffview) closeReview(r *review, restore bool) {
	if r.closing {
		return
	}
	r.closing = true
	r.cancel()
	d.syncLoading(r)
	if d.cur == r {
		d.cur = nil
	}
	d.publish(diffapi.EventClose, r)
	if r.onClose != nil {
		defer r.onClose()
	}
	if r.lease != nil && restore {
		d.release(r.lease)
	}
	b := d.host.Browser()
	d.closeComposer(r)
	if r.panel != nil {
		_ = b.CloseWindow(r.panel)
		r.panel = nil
	}
	if !restore {
		for _, p := range append([]*diffview.Pane(nil), r.panes...) {
			_ = b.CloseTab(p.URI())
		}
		// The editor of the tree holds its address until it closes, and a
		// review of the same range opens it again.
		_ = r.tree.Close()
		return
	}
	base := d.clear(r)
	_ = r.tree.Close()
	if base != nil {
		d.restoreLayout(r.snap, base)
	}
}

// clear closes the windows and the tabs of r and every other window but
// one, which it returns, nil when there is none. The one left is that of
// a pane, else one neither the tree nor the toolbar shows, which then
// shows another tab.
func (d *Diffview) clear(r *review) browserapi.Window {
	b := d.host.Browser()
	l := d.layoutNow()
	base := d.paneWindow(l, r, 0)
	if base == nil {
		for _, wl := range l.Tiles.Leaves() {
			if !ours(r, wl) && (base == nil || wl.Window.WindowID() == l.Focus) {
				base = wl.Window
			}
		}
	}
	if base == nil {
		if w, ok := focusTile(l); ok && len(r.tabs) > 0 && b.SetWindowContent(w, r.tabs[0]) == nil {
			base = w
		}
	}
	for _, wl := range append(l.Tiles.Leaves(), l.Floating...) {
		if base == nil || wl.Window.WindowID() != base.WindowID() {
			_ = b.CloseWindow(wl.Window)
		}
	}
	for _, p := range append([]*diffview.Pane(nil), r.panes...) {
		_ = b.CloseTab(p.URI())
	}
	return base
}

// restoreLayout shows snap again in base, the one tiled window left. The
// windows whose tabs are gone are left out, and a window showing no tab,
// such as the file explorer, is shown again from its URI.
func (d *Diffview) restoreLayout(snap browser.Layout, base browserapi.Window) {
	b := d.host.Browser()
	var showing workspaceapi.URI
	if wl, ok := tile(d.layoutNow(), base); ok {
		showing = wl.URI
	}
	dead := map[uint64]bool{}
	windows := map[uint64]browserapi.Window{}
	id, _, ok := head(snap.Tiles, dead, func(wl browser.WindowLayout) (browserapi.Window, error) {
		if wl.URI.String() == showing.String() {
			return base, nil
		}
		return base, b.SetWindowContent(base, wl.Content)
	})
	if ok {
		d.place(snap.Tiles, base, id, dead, windows)
	}
	for _, wl := range snap.Tiles.Leaves() {
		if wl.Content != nil || wl.URI.String() == "" {
			continue
		}
		if err := b.Show(wl.URI); err != nil {
			d.notify(browserapi.LevelWarn, "diffview: reopen %s: %v", wl.URI, err)
		}
	}
	if w, ok := windows[snap.Focus]; ok {
		_ = b.SetFocus(w)
	}
}

// head shows the first tab of the leaves of n that shows with install,
// and returns the ID its window had and the window it shows in now. The
// leaves whose tabs fail to show are marked dead.
func head(
	n browser.LayoutNode, dead map[uint64]bool,
	install func(browser.WindowLayout) (browserapi.Window, error),
) (uint64, browserapi.Window, bool) {
	for _, wl := range n.Leaves() {
		id := wl.Window.WindowID()
		if wl.Content == nil || dead[id] {
			continue
		}
		win, err := install(wl)
		if err != nil {
			dead[id] = true
			continue
		}
		return id, win, true
	}
	return 0, nil, false
}

// place lays out the leaves of n around win, which shows the leaf of n
// whose window had ID id, the first of n that showed, and records the
// window each leaf shows in now, by the ID its window had.
func (d *Diffview) place(
	n browser.LayoutNode, win browserapi.Window, id uint64,
	dead map[uint64]bool, windows map[uint64]browserapi.Window,
) {
	if len(n.Children) == 0 {
		windows[id] = win
		return
	}
	b := d.host.Browser()
	type placed struct {
		n   browser.LayoutNode
		win browserapi.Window
		id  uint64
	}
	var children []placed
	prev := win
	for _, c := range n.Children {
		if len(children) == 0 {
			// the children before the one of id have no tab to show
			if slices.ContainsFunc(c.Leaves(), func(wl browser.WindowLayout) bool {
				return wl.Window.WindowID() == id
			}) {
				children = append(children, placed{c, win, id})
			}
			continue
		}
		cid, w, ok := head(c, dead, func(wl browser.WindowLayout) (browserapi.Window, error) {
			return b.Split(n.Split, prev, wl.Content)
		})
		if !ok {
			continue
		}
		prev = w
		children = append(children, placed{c, w, cid})
	}
	for _, c := range children {
		d.place(c.n, c.win, c.id, dead, windows)
	}
}

// releaseTimeout bounds putting back the checkout of a review.
const releaseTimeout = time.Minute

// release puts back the checkout of lease, off the UI goroutine, and
// says what became of it.
func (d *Diffview) release(lease Lease) {
	ch := make(chan struct{})
	d.releasing = ch
	go debug.CapturePanicReport(func() {
		defer close(ch)
		ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
		defer cancel()
		msg, err := lease.Release(ctx)
		d.host.Sched(func() {
			switch {
			case err != nil:
				d.notify(browserapi.LevelError, "diffview: put the checkout back: %v", err)
			case msg != "":
				d.notify(browserapi.LevelInfo, "%s", msg)
			}
		})
	})
}

func (d *Diffview) onChange(r *review, ch diffview.Change) {
	if r.closing {
		return
	}
	if ch&diffview.ChangeOptions != 0 {
		d.applyView(r)
	}
	if ch&diffview.ChangeRows != 0 {
		d.ensureLoads(r)
		for _, p := range r.panes {
			p.Refresh()
		}
	}
	if ch&(diffview.ChangeRows|diffview.ChangeComments) != 0 {
		d.syncToolbar(r)
	}
	if ch&diffview.ChangeComments != 0 {
		d.publish(diffapi.EventChange, r)
	}
	if ch&(diffview.ChangeCursor|diffview.ChangeRows) != 0 {
		d.follow(r)
		d.syncLoading(r)
	}
}

// follow brings the panes and the tree to the cursor of the session. Only
// the pane in focus moves its cursor; the other pane scrolls along, so
// that its editor reports no cursor move the user did not make.
func (d *Diffview) follow(r *review) {
	focused := d.focusedPane(r)
	if focused != nil {
		focused.Follow(true)
	}
	for _, p := range r.panes {
		if p != focused {
			p.Follow(false)
		}
	}
	row, _ := r.Cursor()
	if i, ok := r.FileAt(row); ok {
		r.tree.Follow(i)
	}
}

func (d *Diffview) syncToolbar(r *review) {
	folded := len(r.Files()) > 0
	for _, f := range r.Files() {
		if !f.Collapsed {
			folded = false
			break
		}
	}
	r.toolbar.SetState(r.Options().View == diffview.ViewSplit, folded)
	r.toolbar.SetSubmit(r.copy.Button, len(r.Comments()))
}

// applyView swaps the panes when the view of r no longer matches them.
func (d *Diffview) applyView(r *review) {
	split := r.Options().View == diffview.ViewSplit
	if split == (len(r.panes) == 2) && len(r.panes) > 0 {
		return
	}
	r.switching = true
	defer func() { r.switching = false }()
	b := d.host.Browser()
	l := d.layoutNow()
	var win browserapi.Window
	for i := range r.panes {
		if w := d.paneWindow(l, r, i); w != nil {
			if win == nil {
				win = w
			} else {
				_ = b.CloseWindow(w)
			}
		}
	}
	if win == nil {
		for _, wl := range l.Tiles.Leaves() {
			if !ours(r, wl) && (win == nil || wl.Window.WindowID() == l.Focus) {
				win = wl.Window
			}
		}
	}
	old := append([]*diffview.Pane(nil), r.panes...)
	r.panes, r.tabs = nil, nil
	if err := d.showPanes(r, win); err != nil {
		d.notify(browserapi.LevelError, "diffview: %v", err)
	}
	for _, p := range old {
		_ = b.CloseTab(p.URI())
	}
	if w := d.paneWindow(d.layoutNow(), r, 0); w != nil {
		_ = b.SetFocus(w)
	}
	d.syncToolbar(r)
}

func (d *Diffview) ensureLoads(r *review) {
	for i, f := range r.Files() {
		if f.Collapsed || f.State != diffview.FilePending {
			continue
		}
		d.load(r, i, f)
	}
}

func (d *Diffview) load(r *review, i int, f *diffview.File) {
	f.State = diffview.FileLoading
	change, rng, src := f.Change, r.Range, r.src
	cfg := d.host.Config()
	go debug.CapturePanicReport(func() {
		select {
		case r.sem <- struct{}{}:
		case <-r.ctx.Done():
			return
		}
		data, err := src.Load(r.ctx, rng, change, cfg)
		<-r.sem
		r.loads.mu.Lock()
		defer r.loads.mu.Unlock()
		r.loads.files = append(r.loads.files, loadedFile{i: i, f: f, data: data, err: err})
		d.showLoadsSoon(r)
	})
}

// loadedFile is what loading file f, the ith of a review, came to.
type loadedFile struct {
	i    int
	f    *diffview.File
	data diffview.FileData
	err  error
}

// loads are the files of a review that loaded and that it hasn't shown
// yet.
type loads struct {
	mu    sync.Mutex
	files []loadedFile
	// due is set while the review is to show files.
	due bool
	// pause is how long to gather files before showing them.
	pause time.Duration
}

// showLoadsSoon has r show the files that loaded once its pause is over.
// The caller holds r.loads.mu.
func (d *Diffview) showLoadsSoon(r *review) {
	if r.loads.due || len(r.loads.files) == 0 {
		return
	}
	r.loads.due = true
	show := func() { d.host.Sched(func() { d.showLoads(r) }) }
	if r.loads.pause == 0 {
		show()
		return
	}
	time.AfterFunc(r.loads.pause, func() { debug.CapturePanicReport(show) })
}

// showLoads shows the files of r that loaded, all at once.
func (d *Diffview) showLoads(r *review) {
	r.loads.mu.Lock()
	files := r.loads.files
	r.loads.files = nil
	r.loads.mu.Unlock()
	if r.closing || r.ctx.Err() != nil {
		return
	}
	start := time.Now()
	r.Batch(func() {
		for _, l := range files {
			switch {
			case l.i >= len(r.Files()) || r.Files()[l.i] != l.f:
			case l.err != nil:
				r.SetFileState(l.i, diffview.FileFailed, l.err)
			default:
				r.SetFileData(l.i, l.data)
				d.highlight(r, l.i, l.f, l.data)
			}
		}
	})
	r.loads.mu.Lock()
	defer r.loads.mu.Unlock()
	r.loads.due, r.loads.pause = false, loadPause*time.Since(start)
	d.showLoadsSoon(r)
}

// syncLoading shows that r loads the file its cursor is on for as long as
// it does.
func (d *Diffview) syncLoading(r *review) {
	switch waiting := !r.closing && r.Waiting(); {
	case waiting && r.loading == nil:
		r.loading = d.host.Loading(readingChanges)
	case !waiting && r.loading != nil:
		r.loading()
		r.loading = nil
	}
}

func (d *Diffview) highlight(r *review, i int, f *diffview.File, data diffview.FileData) {
	parser := d.host.Parser()
	limit := d.host.Config().MaxHighlightBytes
	if parser == nil {
		return
	}
	sides := []struct {
		side  diffview.Side
		path  string
		lines []string
	}{
		{diffview.SideOld, f.Change.OldPath, data.Old},
		{diffview.SideNew, f.Change.NewPath, data.New},
	}
	for _, s := range sides {
		if s.path == "" || len(s.lines) == 0 {
			continue
		}
		content := strings.Join(s.lines, "\n")
		if limit > 0 && len(content) > limit {
			continue
		}
		uri := workspaceapi.Join(r.Root(), s.path)
		side, lines := s.side, s.lines
		go debug.CapturePanicReport(func() {
			select {
			case r.sem <- struct{}{}:
			case <-r.ctx.Done():
				return
			}
			spans := collectSyntax(r.ctx, parser, uri, content, lines)
			<-r.sem
			if spans == nil {
				return
			}
			d.host.Sched(func() {
				if r.closing || i >= len(r.Files()) || r.Files()[i] != f {
					return
				}
				r.SetSyntax(i, side, spans)
			})
		})
	}
}

func collectSyntax(
	ctx context.Context, parser syntaxapi.Parser, uri workspaceapi.URI, content string, lines []string,
) [][]diffview.Span {
	it, err := parser.Highlight(uri, content)
	if err != nil {
		return nil
	}
	defer func() { _ = it.Close() }()
	var locs []textapi.Location
	for loc, ok := it.Next(ctx); ok; loc, ok = it.Next(ctx) {
		locs = append(locs, loc)
	}
	if len(locs) == 0 {
		return nil
	}
	return diffview.SyntaxSpans(lines, locs)
}

func (d *Diffview) reveal(r *review, i int) {
	if len(r.panes) == 0 {
		return
	}
	r.SetCollapsed(i, false)
	r.Reveal(r.Header(i))
	if w := d.paneWindow(d.layoutNow(), r, 0); w != nil {
		_ = d.host.Browser().SetFocus(w)
	}
}

func (d *Diffview) act(r *review, a diffview.Action) {
	var err error
	switch a {
	case diffview.ActionHost:
		err = d.openHost()
	case diffview.ActionView:
		err = d.view("toggle")
	case diffview.ActionFold:
		all := true
		for _, f := range r.Files() {
			all = all && f.Collapsed
		}
		r.SetAllCollapsed(!all)
	case diffview.ActionConfig:
		err = d.config()
	case diffview.ActionSubmit:
		d.submit(r)
	}
	if err != nil {
		d.notify(browserapi.LevelError, "diffview: %v", err)
	}
}

func (d *Diffview) view(arg string) error {
	r, err := d.review()
	if err != nil {
		return err
	}
	o := r.Options()
	switch arg {
	case "split":
		o.View = diffview.ViewSplit
	case "unified":
		o.View = diffview.ViewUnified
	case "toggle", "":
		o.View = 1 - o.View
	default:
		return fmt.Errorf("unknown view %q: want split, unified or toggle", arg)
	}
	r.SetOptions(o)
	return nil
}

// currentFile is the file under the cursor.
func currentFile(r *review) (int, bool) {
	row, _ := r.Cursor()
	return r.FileAt(row)
}

func (d *Diffview) fileArg(r *review, arg string) (int, error) {
	if arg == "" {
		if i, ok := currentFile(r); ok {
			return i, nil
		}
		return 0, errors.New("no file under the cursor")
	}
	if i, ok := r.FileIndex(arg); ok {
		return i, nil
	}
	return 0, fmt.Errorf("%s is not in the review", arg)
}

func (d *Diffview) fold(arg string, collapsed bool) error {
	r, err := d.review()
	if err != nil {
		return err
	}
	if arg == "all" {
		r.SetAllCollapsed(collapsed)
		return nil
	}
	i, err := d.fileArg(r, arg)
	if err != nil {
		return err
	}
	r.SetCollapsed(i, collapsed)
	if collapsed {
		r.SetCursor(r.Header(i), 0)
	}
	return nil
}

func (d *Diffview) toggle(arg string) error {
	r, err := d.review()
	if err != nil {
		return err
	}
	i, err := d.fileArg(r, arg)
	if err != nil {
		return err
	}
	collapsed := !r.Files()[i].Collapsed
	r.SetCollapsed(i, collapsed)
	if collapsed {
		r.SetCursor(r.Header(i), 0)
	}
	return nil
}

func (d *Diffview) move(arg string, forward bool) error {
	r, err := d.review()
	if err != nil {
		return err
	}
	if len(r.panes) == 0 {
		return errNoReview
	}
	row, _ := r.Cursor()
	var (
		target int
		ok     bool
	)
	switch {
	case arg == "hunk" && forward:
		target, ok = r.NextHunk(row)
	case arg == "hunk":
		target, ok = r.PrevHunk(row)
	case arg == "file" && forward:
		target, ok = r.NextFile(row)
	case arg == "file":
		target, ok = r.PrevFile(row)
	case arg == "comment" && forward:
		target, ok = r.NextComment(row)
	case arg == "comment":
		target, ok = r.PrevComment(row)
	default:
		return fmt.Errorf("unknown target %q: want hunk, file or comment", arg)
	}
	if !ok {
		return nil
	}
	if arg == "file" {
		r.Reveal(target)
		return nil
	}
	r.SetCursor(target, 0)
	return nil
}

func (d *Diffview) openHost() error {
	r, err := d.review()
	if err != nil {
		return err
	}
	linker, ok := r.src.(Linker)
	if !ok {
		return errors.New("this review is not on a code host")
	}
	cfg := d.host.Config()
	rng := r.Range
	go debug.CapturePanicReport(func() {
		link, err := linker.CompareURL(d.ctx, cfg.Remote, rng)
		d.host.Sched(func() {
			if err != nil {
				d.notify(browserapi.LevelError, "diffview: %v", err)
				return
			}
			u, err := url.Parse(link)
			if err == nil {
				err = d.link(u)
			}
			if err != nil {
				d.notify(browserapi.LevelError, "diffview: %s: %v", link, err)
			}
		})
	})
	return nil
}

// buttons returns how the buttons of a review look: as Config.Buttons
// says, over the text of the review.
func (d *Diffview) buttons() diffview.ButtonStyle {
	cfg := d.host.Config()
	ret := cfg.Buttons
	ret.Background = cfg.Styles.Text
	if cfg.ButtonImages != nil {
		ret.Images = cfg.ButtonImages()
	}
	return ret
}

func (d *Diffview) config() error {
	r, err := d.review()
	if err != nil {
		return err
	}
	b := d.host.Browser()
	if r.panel != nil {
		_ = b.CloseWindow(r.panel)
		r.panel = nil
		return nil
	}
	panel := diffview.NewConfigPanel(r.Session, d.host.Config().Styles, d.buttons)
	cfg := browserapi.FloatingConfig{
		Alignment: component.AlignmentRight | component.AlignmentTop,
		Title:     "Diff settings",
	}
	if wl, ok := tile(d.layoutNow(), r.tbWin); ok {
		if x, w, ok := r.toolbar.ButtonPosition(diffview.ActionConfig); ok {
			pos := wl.Position
			right := pos.X + wl.Width
			cfg.Offset = term.Coordinates{
				X: -max(0, right-(pos.X+x+w)-1),
				Y: pos.Y + wl.Height,
			}
		}
	}
	win, err := b.Floating(panel, cfg)
	if err != nil {
		return err
	}
	r.panel = win
	panel.OnClose = func() { r.panel = nil }
	return nil
}

// draft is what a composer writes: the summary, comment id, or else a
// new comment on anchor.
type draft struct {
	summary bool
	id      int
	anchor  diffview.Anchor
}

const composerHint = "Close to save · empty to delete"

// comment comments on the lines under the cursor of the pane in focus,
// or on the rows it selects; on a comment, it edits that comment. arg
// file comments on the whole file, and delete deletes the comment under
// the cursor.
func (d *Diffview) comment(arg string) error {
	r, err := d.review()
	if err != nil {
		return err
	}
	p := d.focusedPane(r)
	if p == nil {
		return errNoReview
	}
	row := p.CursorAtScroll().Y
	switch arg {
	case "":
		from, to := row, row
		if f, t, ok := p.SelectedRows(); ok {
			from, to = f, t
			p.Unselect()
		}
		return d.commentOn(r, p, from, to)
	case "file":
		i, ok := r.FileAt(row)
		if !ok {
			return errors.New("no file under the cursor")
		}
		return d.compose(r, draft{anchor: diffview.Anchor{Path: r.Files()[i].Change.Path(), File: true}})
	case "delete":
		id, ok := r.CommentAt(row)
		if !ok {
			return errors.New("no comment under the cursor")
		}
		r.SetComment(id, "")
		return nil
	}
	return fmt.Errorf("unknown comment target %q: want file or delete", arg)
}

// commentOn comments on the rows from from to to of p, or edits the
// comment under its cursor.
func (d *Diffview) commentOn(r *review, p *diffview.Pane, from, to int) error {
	if id, ok := r.CommentAt(p.CursorAtScroll().Y); ok {
		return d.compose(r, draft{id: id})
	}
	a, err := r.AnchorAt(from, to, p.Side())
	if err != nil {
		return err
	}
	return d.compose(r, draft{anchor: a})
}

// commentKey is what to tell the user to comment with: the keys bound to
// it, or else the command.
func (d *Diffview) commentKey() string {
	if keys, ok := d.host.Config().commentKeys(); ok {
		return keys
	}
	return commandName + " comment"
}

// insertComment comments as commentOn does, for a user who entered the
// insert mode of p. The composer opens at once, so that it gets the keys
// typed next.
func (d *Diffview) insertComment(r *review, p *diffview.Pane, from, to int) {
	if err := d.commentOn(r, p, from, to); err != nil {
		d.notify(browserapi.LevelError, "diffview: %v", err)
		return
	}
	r.composerH.Insert()
}

func (d *Diffview) editComment(r *review, id int) {
	if err := d.compose(r, draft{id: id}); err != nil {
		d.notify(browserapi.LevelError, "diffview: %v", err)
	}
}

func composerTitle(a diffview.Anchor) string {
	if a.File {
		return "Comment on " + a.Path
	}
	return "Comment on " + a.Label() + " · " + a.Path
}

// compose opens a composer of dr over the pane in focus. Closing it
// saves what it holds; a composer already open on another draft closes
// first, and so saves.
func (d *Diffview) compose(r *review, dr draft) error {
	b := d.host.Browser()
	if r.composer != nil {
		if r.composing == dr {
			_ = b.SetFocus(r.composer)
			return nil
		}
		d.closeComposer(r)
	}
	title, body, name := "Review summary", r.Summary(), "summary"
	switch {
	case dr.summary:
	case dr.id != 0:
		c, ok := r.Comment(dr.id)
		if !ok {
			return errors.New("the comment is gone")
		}
		title, body, name = composerTitle(c.Anchor), c.Body, strconv.Itoa(dr.id)
	default:
		if ch, ok := r.sink.(Checker); ok {
			if err := ch.Check(dr.anchor); err != nil {
				return err
			}
		}
		title, name = composerTitle(dr.anchor), "new"
	}
	cfg := d.host.Config()
	uri := diffview.ComposerURI(d.base, r.Root(), r.Range, r.uriKey(), name)
	c := diffview.NewComposer(title, composerHint, body, uri, cfg.Styles, d.host.Composer())
	c.Modal = cfg.Modal
	pane := d.focusedPane(r)
	// the window the composer gives the focus back to as it closes
	from := d.layoutNow().Focus
	var win browserapi.Window
	c.OnClose = func(text string) {
		if r.composerH == c {
			r.composer, r.composerH = nil, nil
		}
		switch {
		case dr.summary:
			r.SetSummary(text)
		case dr.id != 0:
			r.SetComment(dr.id, text)
		default:
			r.AddComment(dr.anchor, text)
		}
		d.host.Sched(func() {
			// A composer an extension serves closes before the
			// workspace closes its window, which then would outlive it
			// once the focus moves away.
			if win != nil {
				_ = b.CloseWindow(win)
			}
			if d.cur != r || r.closing || r.composer != nil {
				return
			}
			l := d.layoutNow()
			if l.Focus != from {
				// the user moved the focus since the composer closed
				return
			}
			// The focus already on the pane is left alone: in an
			// extension, the user can move it between Layout and
			// SetFocus.
			for i, p := range r.panes {
				if w := d.paneWindow(l, r, i); p == pane && w != nil && w.WindowID() != l.Focus {
					_ = b.SetFocus(w)
				}
			}
		})
	}
	win, err := b.Floating(c, d.composerPlacement(r, pane))
	if err != nil {
		c.OnClose = nil
		_ = c.Close()
		return err
	}
	r.composer, r.composerH, r.composing = win, c, dr
	return nil
}

// composerPlacement puts a composer under the cursor of pane p, or above
// it when the composer would not fit below.
func (d *Diffview) composerPlacement(r *review, p *diffview.Pane) browserapi.FloatingConfig {
	centered := browserapi.FloatingConfig{Alignment: component.AlignmentCentered}
	if p == nil {
		return centered
	}
	l := d.layoutNow()
	win, ok := shown(l, p.URI())
	if !ok {
		return centered
	}
	cur, _, ok := p.Cursor()
	if !ok {
		return centered
	}
	pos := win.Position
	y := pos.Y + win.FrameTop + cur.Y
	height := l.Height
	// the frame of the composer takes a row above and one below
	if y+1+diffview.ComposerMaxHeight+2 <= height || y < height/2 {
		return browserapi.FloatingConfig{
			Alignment: component.AlignmentLeft | component.AlignmentTop,
			Offset:    term.Coordinates{X: pos.X, Y: y + 1},
		}
	}
	return browserapi.FloatingConfig{
		Alignment: component.AlignmentLeft | component.AlignmentBottom,
		Offset:    term.Coordinates{X: pos.X, Y: height - y},
	}
}

// refresh reads the changes of the open review again, which it shows it
// does when asked is set, as for a user that asked it to.
func (d *Diffview) refresh(asked bool) error {
	r, err := d.review()
	if err != nil {
		return err
	}
	if d.refreshing {
		return nil
	}
	d.refreshing = true
	done := func() {}
	if asked {
		done = d.host.Loading("Refreshing the review…")
	}
	src := r.src
	go debug.CapturePanicReport(func() {
		var sink Sink
		var err error
		if rf, ok := src.(Refresher); ok {
			sink, err = rf.Refresh(r.ctx)
		}
		var c Changes
		if err == nil {
			c, err = src.Read(r.ctx)
		}
		d.host.Sched(func() {
			d.refreshing = false
			defer done()
			if r.closing || d.cur != r {
				return
			}
			var np *NotPostableError
			switch {
			case errors.As(err, &np):
				d.notify(browserapi.LevelInfo, "%s", np.Reason)
				return
			case err != nil:
				d.notify(browserapi.LevelError, "diffview: refresh: %v", err)
				return
			}
			if sink != nil {
				r.sink = sink
				r.sinks++
			}
			r.live = c.Live
			r.Replace(c.Range, c.Files)
			r.tree.Refresh()
			d.resolveCopy(r)
		})
	})
	return nil
}

// keepReviewing labels the option of the prompts that keeps the review
// open.
const keepReviewing = "Keep reviewing"

func call(f func()) {
	if f != nil {
		f()
	}
}

// closeComposer closes the composer open on r, which saves what it
// holds.
func (d *Diffview) closeComposer(r *review) {
	c, w := r.composerH, r.composer
	if c == nil {
		return
	}
	_ = c.Close()
	_ = d.host.Browser().CloseWindow(w)
}

// withCopy runs fn with the copy of the sink of r on the UI goroutine,
// or gone when r closed or changed sinks meanwhile.
func (d *Diffview) withCopy(r *review, fn func(Copy), gone func()) {
	sink, gen := r.sink, r.sinks
	go debug.CapturePanicReport(func() {
		cp := sink.Copy(r.ctx).withDefaults()
		d.host.Sched(func() {
			if r.closing || d.cur != r || r.sinks != gen {
				call(gone)
				return
			}
			r.copy = cp
			d.syncToolbar(r)
			fn(cp)
		})
	})
}

// resolveCopy labels the submit button of r as its sink says.
func (d *Diffview) resolveCopy(r *review) {
	d.withCopy(r, func(Copy) {}, nil)
}

// RefreshCopy labels the submit button of the open review again, for a
// sink whose copy changed.
func (d *Diffview) RefreshCopy() {
	if r := d.cur; r != nil && !r.closing {
		d.resolveCopy(r)
	}
}

func promptMessage(cp Copy, rev diffview.Review) string {
	return fmt.Sprintf("**%s**\n\n%s. %s", cp.Title, reviewCount(rev), cp.Detail)
}

// destinations returns the options that submit a review: that of its
// own sink, then the label of each of extra.
func destinations(cp Copy, extra []*extraAction) []string {
	ret := []string{cp.Submit}
	for _, e := range extra {
		ret = append(ret, e.label)
	}
	return ret
}

// submit asks to submit the review of r to its sink or to an action that
// submits, with the summary to go with it.
func (d *Diffview) submit(r *review) {
	d.closeComposer(r)
	if r.Review().Empty() {
		d.notify(browserapi.LevelInfo, "Nothing to submit yet: add a comment with %s.", d.commentKey())
		return
	}
	if r.asking || r.submitting {
		return
	}
	r.asking = true
	d.withCopy(r, func(cp Copy) {
		rev := r.Review()
		extra := slices.Clone(d.submitActions)
		d.prompt(browserapi.PromptConfig{
			Message: promptMessage(cp, rev),
			Fields: []browserapi.Field{{
				Question: "Summary", Answer: rev.Summary, Placeholder: "Add a summary (optional)",
			}},
			Options: append(destinations(cp, extra), keepReviewing),
		}, handler.FuncAnswerHandler(func(idx int, _ string, answers []string) {
			r.asking = false
			if idx < 0 || idx > len(extra) || r.closing {
				return
			}
			if len(answers) > 0 {
				r.SetSummary(answers[0])
			}
			if r.Review().Empty() {
				d.notify(browserapi.LevelInfo, "Nothing to submit yet: add a comment with %s.", d.commentKey())
				return
			}
			d.deliver(r, chosen(extra, idx), nil, nil)
		}, func() error {
			r.asking = false
			return nil
		}))
	}, func() { r.asking = false })
}

// requestClose closes r and runs then, once the user says what becomes
// of its comments and summary, if any: submitting them closes r once
// they are delivered, discarding them closes r at once, and keeping
// reviewing, or dismissing the prompt, runs keep instead.
func (d *Diffview) requestClose(r *review, then, keep func()) {
	d.closeComposer(r)
	if r.Review().Empty() {
		d.closeReview(r, true)
		call(then)
		return
	}
	if r.asking || r.submitting {
		call(keep)
		return
	}
	r.asking = true
	d.withCopy(r, func(cp Copy) {
		answered := false
		extra := slices.Clone(d.submitActions)
		d.prompt(browserapi.PromptConfig{
			Message: promptMessage(cp, r.Review()),
			Options: append(destinations(cp, extra), cp.Discard, keepReviewing),
		}, handler.FuncPromptHandler(func(idx int, _ string) {
			answered = true
			r.asking = false
			switch {
			case idx >= 0 && idx <= len(extra):
				d.deliver(r, chosen(extra, idx), then, keep)
			case idx == len(extra)+1:
				d.closeReview(r, true)
				call(then)
			default:
				call(keep)
			}
		}, func() error {
			r.asking = false
			if !answered {
				call(keep)
			}
			return nil
		}))
	}, func() {
		r.asking = false
		call(then)
	})
}

// chosen returns the destination of option idx of destinations: nil for
// the review's own sink.
func chosen(extra []*extraAction, idx int) *extraAction {
	if idx == 0 {
		return nil
	}
	return extra[idx-1]
}

// deliver submits the review of r to to, or to its own sink when to is
// nil, then closes r and runs then. A failure, or to no longer being
// offered, keeps r open and runs keep.
func (d *Diffview) deliver(r *review, to *extraAction, then, keep func()) {
	if r.submitting {
		return
	}
	if to != nil && !slices.Contains(d.submitActions, to) {
		d.notify(browserapi.LevelError, "diffview: %s is no longer available", to.label)
		call(keep)
		return
	}
	r.submitting = true
	submit := d.submitter(r, to)
	done := d.progress("Submitting your review…")
	go debug.CapturePanicReport(func() {
		res, err := submit(d.ctx)
		d.host.Sched(func() {
			done()
			r.submitting = false
			if err != nil {
				d.notify(browserapi.LevelError, "diffview: %v", err)
				call(keep)
				return
			}
			d.closeReview(r, true)
			d.showResult(res, browserapi.LevelSuccess)
			call(then)
		})
	})
}

// submitter returns what submits the review of r, as it is now, to to,
// or to the sink of r when to is nil. It runs off the UI goroutine.
func (d *Diffview) submitter(r *review, to *extraAction) func(context.Context) (Result, error) {
	if to == nil {
		rev, sink := r.Review(), r.sink
		return func(ctx context.Context) (Result, error) { return sink.Submit(ctx, rev) }
	}
	rev, a := d.api(r), to
	return func(ctx context.Context) (Result, error) {
		res, err := a.action.Run(ctx, rev)
		if err != nil {
			return Result{}, err
		}
		return resultOf(a.label, res), nil
	}
}

// runKeys runs the subcommand Config.KeyBindings binds keys to, on the
// next tick: it can close the pane handling the keys. One that opens a
// composer runs at once instead, so that the composer gets the keys typed
// next, unless others still wait to run before it. While the editor of a
// pane is visual, only the bindings that act on a selection take keys.
func (d *Diffview) runKeys(keys []term.KeyComb, visual bool) diffview.Match {
	match := diffview.MatchNone
	for _, b := range d.host.Config().KeyBindings {
		if (visual && !b.Visual()) || len(keys) > len(b.Keys) || !sameKeys(keys, b.Keys[:len(keys)]) {
			continue
		}
		if len(keys) < len(b.Keys) {
			match = diffview.MatchPrefix
			continue
		}
		run := func() {
			cmd := textapi.Command{Name: commandName, Args: strings.Fields(b.Subcommand)}
			if err := d.HandleCommand(context.Background(), cmd); err != nil {
				d.notify(browserapi.LevelError, "diffview: %v", err)
			}
		}
		if b.composes() && d.waiting == 0 {
			run()
			return diffview.MatchFull
		}
		if d.host.Sched(func() { d.waiting--; run() }) {
			d.waiting++
		}
		return diffview.MatchFull
	}
	return match
}

func sameKeys(typed, bound []term.KeyComb) bool {
	for i := range typed {
		if !sameKey(typed[i], bound[i]) {
			return false
		}
	}
	return true
}

// sameKey compares a key typed with a key bound: a shifted character
// arrives with the shift some terminals report and others do not.
func sameKey(typed, bound term.KeyComb) bool {
	if typed == bound {
		return true
	}
	return typed.Mod == term.ModShift && bound.Mod == 0 && typed.Ch != 0 &&
		typed.Ch == bound.Ch && typed.Key == bound.Key
}
