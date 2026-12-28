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
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/schemeapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler"

	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/ide/hostenv"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/reviewcheckout"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/github"
	"unstable.build/rune/internal/ide/vctrl/gitlab"
	"unstable.build/rune/internal/ide/vctrl/hostcli"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
	"unstable.build/rune/internal/term/programstatus"
	"unstable.build/rune/internal/workspace"
)

// pullProviders are the code hosts whose pull requests reviews go to,
// reached through run.
func pullProviders(run hostcli.Runner) []idediff.PullProvider {
	return []idediff.PullProvider{github.New(run), gitlab.New(run)}
}

// providerOf returns the provider of kind, nil when none is.
func providerOf(providers []idediff.PullProvider, kind vctrlcmd.Provider) idediff.PullProvider {
	for _, p := range providers {
		if p.Kind() == kind {
			return p
		}
	}
	return nil
}

// reviewSinks returns where a review of a GitSource goes: on the pull
// request of its changes on the code host of the remote remote names,
// once found, else to fallback. refresh runs when a pull request a copy
// stopped waiting for is found.
func reviewSinks(
	providers []idediff.PullProvider, remote string, refresh func(),
) func(src *idediff.GitSource, fallback idediff.Sink) idediff.Sink {
	return func(src *idediff.GitSource, fallback idediff.Sink) idediff.Sink {
		return &idediff.ResolvingSink{
			Source: src, Fallback: fallback, Wait: 5 * time.Second, Resolved: refresh,
			Resolve: func(ctx context.Context, r vctrl.Range) (idediff.PullProvider, idediff.Pull, error) {
				raw, err := src.Revisions().RemoteURL(ctx, src.Dir(), remote)
				if err != nil || raw == "" {
					return nil, idediff.Pull{}, nil
				}
				rem, err := vctrlcmd.ParseRemote(raw)
				if err != nil {
					return nil, idediff.Pull{}, nil
				}
				p := providerOf(providers, rem.Provider)
				if p == nil {
					return nil, idediff.Pull{}, nil
				}
				repo := idediff.Repo{Revs: src.Revisions(), Dir: src.Dir(), RemoteName: remote, Remote: rem}
				pull, err := p.FindPull(ctx, repo, r)
				return p, pull, err
			},
		}
	}
}

const (
	// reviewSlotTimeout bounds how long the git of a workspace has to say
	// where it stands, and reviewFocusTimeout that of the workspace the
	// review was asked in.
	reviewSlotTimeout  = 2 * time.Second
	reviewFocusTimeout = 15 * time.Second
	// reviewUITimeout bounds a wait for the UI goroutine.
	reviewUITimeout = 10 * time.Second
	// reviewKnownClones bounds the recent workspaces looked into for a
	// clone of a pull request.
	reviewKnownClones = 16
)

var errRuneClosing = errors.New("rune is closing")

// reviewCheckouts opens the reviews of what the workspaces haven't
// checked out, wherever the reviews open.
type reviewCheckouts struct {
	h *workspaceManagerHandler

	mu sync.Mutex
	// inFlight are the targets being opened, by workspace.
	inFlight map[string]bool
	// trusted are the authors, lowercase, whose forks the user agreed to
	// check out this session.
	trusted map[string]bool
	// worktrees are the targets, by key, of the workspaces, by URI, made
	// to review them.
	worktrees map[string]string
}

func newReviewCheckouts(h *workspaceManagerHandler) *reviewCheckouts {
	return &reviewCheckouts{
		h: h, inFlight: map[string]bool{}, trusted: map[string]bool{}, worktrees: map[string]string{},
	}
}

// onUI runs fn on the UI goroutine and returns what it returns.
func onUI[T any](h *workspaceManagerHandler, fn func() T) (T, error) {
	ch := make(chan T, 1)
	var zero T
	if !h.scheduleNextTick(func() { ch <- fn() }) {
		return zero, errRuneClosing
	}
	select {
	case v := <-ch:
		return v, nil
	case <-time.After(reviewUITimeout):
		return zero, errors.New("rune didn't answer in time")
	}
}

// onUIErr runs fn on the UI goroutine and returns its error.
func onUIErr(h *workspaceManagerHandler, fn func() error) error {
	err, uerr := onUI(h, fn)
	return errors.Join(err, uerr)
}

// hostRunner reaches the code host CLIs from dir through exec.
func (m *reviewCheckouts) hostRunner(exec workspaceapi.Executor, dir string) hostcli.Runner {
	if m.h.hostRunner != nil {
		return m.h.hostRunner
	}
	return hostcli.ExecRunner(exec, dir)
}

// lazyRunner is hostRunner looked up on each call, as tests set the
// runner once the workspaces they start with are built.
func (m *reviewCheckouts) lazyRunner(exec workspaceapi.Executor, dir string) hostcli.Runner {
	return func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
		return m.hostRunner(exec, dir)(ctx, name, args, stdin)
	}
}

// cloneDir is where the clones of pull requests go, on this machine.
func (m *reviewCheckouts) cloneDir(cfg idediff.Config) string {
	dir := hostenv.ExpandDataDir(cfg.CloneDir, m.h.homeInstallDir)
	if rest, ok := strings.CutPrefix(dir, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, rest)
		}
	}
	if dir == "" {
		return filepath.Join(m.h.homeInstallDir, "repos")
	}
	return filepath.Clean(dir)
}

// forWorkspace returns the checkouts of the reviews of d, the diffview of
// the workspace of e at uri, reached through exec and fs.
func (m *reviewCheckouts) forWorkspace(
	e *ex, d *idediff.Diffview, uri workspaceapi.URI, exec workspaceapi.Executor, fs workspaceapi.FileSystem,
	revs vctrl.Revisions, targets idediff.MultiSource, cfg idediff.Config,
) *workspaceCheckouts {
	return &workspaceCheckouts{m: m, e: e, d: d, uri: uri, exec: exec, fs: fs, revs: revs, targets: targets, cfg: cfg}
}

// subscribeEmpty installs the diffview command in e, the workspace of
// the empty slots, where it reviews pull requests in a clone.
func (m *reviewCheckouts) subscribeEmpty(e *ex, cfg idediff.Config) error {
	scheme, err := localScheme(m.h.homeInstallDir)
	if err != nil {
		return err
	}
	exec := workspaceExecutorAdapter{e: scheme}
	w := &workspaceCheckouts{
		m: m, e: e, exec: exec, fs: scheme, cfg: cfg,
		targets: idediff.MultiSource{Providers: pullProviders(m.lazyRunner(exec, m.h.homeInstallDir))},
	}
	return e.Editor().SubscribeCommand(idediff.Manual(), emptyDiffview{w: w})
}

// begin marks the review of arg in the workspace at uri as opening,
// false when it already is.
func (m *reviewCheckouts) begin(uri workspaceapi.URI, arg string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := uri.String() + " " + arg
	if m.inFlight[key] {
		return false
	}
	m.inFlight[key] = true
	return true
}

func (m *reviewCheckouts) end(uri workspaceapi.URI, arg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.inFlight, uri.String()+" "+arg)
}

func (m *reviewCheckouts) worktreeOf(uri workspaceapi.URI) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.worktrees[uri.String()]
}

// checkLeftover tells the user, once the workspace of e installed, of a
// checkout a review left behind in it.
func (m *reviewCheckouts) checkLeftover(e *ex, uri workspaceapi.URI) {
	co := m.h.git.Checkout(uri, workspaceExecutorAdapter{e: e.executor}, e.workspace)
	go debug.CapturePanicReport(func() {
		ctx, cancel := context.WithTimeout(context.Background(), reviewFocusTimeout)
		defer cancel()
		lease, ok, err := reviewcheckout.Leftover(ctx, co, e.workspace)
		if err != nil || !ok {
			return
		}
		m.h.scheduleNextTick(func() {
			_, _ = e.notifications.Notify(browserapi.LevelWarn, "%s: run diffview restore to put it back.", lease.Notice())
		})
	})
}

// workspaceCheckouts is the idediff.Checkouts of the reviews of the
// workspace of e. Its d is nil in the workspace of the empty slots.
type workspaceCheckouts struct {
	m       *reviewCheckouts
	e       *ex
	d       *idediff.Diffview
	uri     workspaceapi.URI
	exec    workspaceapi.Executor
	fs      workspaceapi.FileSystem
	revs    vctrl.Revisions
	targets idediff.MultiSource
	cfg     idediff.Config
}

var _ idediff.Checkouts = (*workspaceCheckouts)(nil)

// errNoRepository is the error of a review the workspace of the empty
// slots can't open.
var errNoRepository = idediff.NotPostable("Open a repository, or paste a pull request's address.")

// Checkout satisfies idediff.Checkouts.
func (w *workspaceCheckouts) Checkout(arg string, ref idediff.Ref) error {
	if ref.Pull == nil && ref.Range == "" && w.d != nil {
		return w.d.Open(idediff.Request{Source: w.d.GitSource("", "")})
	}
	if !w.m.begin(w.uri, arg) {
		return idediff.NotPostable("The review of %s is already opening.", arg)
	}
	released := closedChan
	if w.d != nil {
		released = w.d.Releasing()
	}
	l := w.e.loading.start(fmt.Sprintf("Looking up %s…", arg))
	go debug.CapturePanicReport(func() {
		<-released
		err := w.run(context.Background(), l, arg, ref)
		w.m.end(w.uri, arg)
		w.m.h.scheduleNextTick(func() {
			l.done()
			if err != nil {
				w.notifyErr(err)
			}
		})
	})
	return nil
}

var closedChan = func() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

func (w *workspaceCheckouts) notifyErr(err error) {
	var np *idediff.NotPostableError
	if errors.As(err, &np) {
		_, _ = w.e.notifications.Notify(browserapi.LevelWarn, "%s", np.Reason)
		return
	}
	_, _ = w.e.notifications.Notify(browserapi.LevelError, "diffview: %v", err)
}

// run looks ref up and opens its review, off the UI goroutine, with l
// showing what it does.
func (w *workspaceCheckouts) run(ctx context.Context, l *loading, arg string, ref idediff.Ref) error {
	env := &checkoutEnv{w: w, loading: l}
	defer env.close()
	if ref.Pull == nil {
		if w.d == nil {
			return errNoRepository
		}
		rng, err := w.revs.ParseRange(ctx, ref.Range)
		if err != nil {
			return err
		}
		if rng.WorkingTree() || rng.HeadCheckedOut {
			return onUIErr(w.m.h, func() error {
				return w.d.Open(idediff.Request{Source: w.d.GitSource(ref.Range, ""), Target: arg})
			})
		}
		root, err := w.revs.RepoRoot(ctx)
		if err != nil {
			return err
		}
		env.rangeTitle = fmt.Sprintf("%s → %s · %s", rng.BaseName, rng.HeadName, path.Base(root))
		env.t = reviewcheckout.Target{Arg: arg, Key: "git:" + ref.Range, Range: ref.Range, Base: rng.Base, Head: rng.Head}
		return reviewcheckout.Run(ctx, env, env.t)
	}
	if w.d == nil && ref.Pull.Host == "" {
		return errNoRepository
	}
	pref, provider, err := w.targets.Locate(ctx, *ref.Pull)
	if err != nil {
		return err
	}
	pull, err := provider.Resolve(ctx, pref)
	if err != nil {
		return err
	}
	if pull.Fork != "" {
		env.viewer, _ = provider.Viewer(ctx, pull.Host)
	}
	env.provider = provider
	env.t = reviewcheckout.Target{
		Arg: arg, Key: pull.Key(), Head: pull.Head, Pull: &pull, Pasted: pref,
		HeadRef: provider.HeadRef(pull.PullRef), HostName: provider.Name(),
	}
	return reviewcheckout.Run(ctx, env, env.t)
}

// Restore satisfies idediff.Checkouts.
func (w *workspaceCheckouts) Restore() error {
	if w.d == nil {
		return errNoRepository
	}
	co := w.m.h.git.Checkout(w.uri, w.exec, w.fs)
	go debug.CapturePanicReport(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		msg := "No review left this checkout behind."
		lease, ok, err := reviewcheckout.Leftover(ctx, co, w.fs)
		if err == nil && ok {
			msg, err = lease.Restore(ctx)
		}
		w.m.h.scheduleNextTick(func() {
			if err != nil {
				w.notifyErr(err)
				return
			}
			_, _ = w.e.notifications.Notify(browserapi.LevelInfo, "%s", msg)
		})
	})
	return nil
}

// checkoutEnv is the reviewcheckout.Env of a review asked for in the
// workspace of w.
type checkoutEnv struct {
	w *workspaceCheckouts
	// loading shows what the review waits for.
	loading  *loading
	t        reviewcheckout.Target
	provider idediff.PullProvider
	viewer   string
	// rangeTitle is the title of the review of a range.
	rangeTitle string
	closers    []func() error
}

var _ reviewcheckout.Env = (*checkoutEnv)(nil)

func (c *checkoutEnv) close() {
	for _, f := range c.closers {
		_ = f()
	}
}

// runArg is the argument of the diffview that opens the review in
// another workspace: one that names the same commits there.
func (c *checkoutEnv) runArg() string {
	if c.t.Pull == nil {
		return c.t.Base + ".." + c.t.Head
	}
	if c.t.Pull.URL != nil {
		return c.t.Pull.URL.String()
	}
	return c.t.Arg
}

// slotView is a slot as the UI goroutine sees it.
type slotView struct {
	slots      []reviewcheckout.Slot
	checkouts  []vctrl.Checkout
	focused    int
	installDir string
}

// isAgentChat reports whether a status reported at uri is an agent
// chat's.
func isAgentChat(uri workspaceapi.URI) bool {
	switch uri.Scheme() {
	case "acp", "rune-agent":
		return true
	}
	return false
}

func (c *checkoutEnv) view() slotView {
	h := c.w.m.h
	v := slotView{
		slots: make([]reviewcheckout.Slot, workspaceSlots), checkouts: make([]vctrl.Checkout, workspaceSlots),
		focused: -1,
	}
	agents := map[string]int{}
	if h.status != nil {
		for _, it := range h.status.Items() {
			if st := it.Status.State; (st == programstatus.Working || st == programstatus.Blocked) && isAgentChat(it.URI) {
				agents[it.WS.String()]++
			}
		}
	}
	for i, wh := range h.workspaces {
		if wh == nil {
			continue
		}
		s := reviewcheckout.Slot{
			URI: wh.uri, Name: h.workspaceTitle(wh), Agents: agents[wh.uri.String()], WorktreeOf: c.w.m.worktreeOf(wh.uri),
			Unsaved: wh.ex.dirtyTabCount(wh.ex.comp.Tabs()),
		}
		if wh.ex.diffview != nil {
			s.Reviewing = wh.ex.diffview.Reviewing()
		}
		v.slots[i] = s
		v.checkouts[i] = h.git.Checkout(wh.uri, workspaceExecutorAdapter{e: wh.ex.executor}, wh.ex.workspace)
		if wh.ex == c.w.e {
			v.focused, v.installDir = i, wh.installDir
		}
	}
	for _, p := range h.pending {
		if p.slot >= 0 && p.slot < workspaceSlots && v.slots[p.slot].Empty() {
			v.slots[p.slot] = reviewcheckout.Slot{URI: p.uri, Name: p.uri.Name()}
		}
	}
	if v.focused < 0 {
		v.focused, v.installDir = h.focus, h.homeInstallDir
	}
	return v
}

// World satisfies reviewcheckout.Env.
func (c *checkoutEnv) World(ctx context.Context, t reviewcheckout.Target) (reviewcheckout.World, error) {
	v, err := onUI(c.w.m.h, c.view)
	if err != nil {
		return reviewcheckout.World{}, err
	}
	var wg sync.WaitGroup
	for i, co := range v.checkouts {
		if co == nil {
			continue
		}
		timeout := reviewSlotTimeout
		if i == v.focused {
			timeout = reviewFocusTimeout
		}
		wg.Add(1)
		go debug.CapturePanicReport(func() {
			defer wg.Done()
			v.slots[i].Git = gitOf(ctx, co, timeout)
		})
	}
	wg.Wait()
	home, _ := os.UserHomeDir()
	w := reviewcheckout.World{
		Slots: v.slots, Focused: v.focused, CloneDir: c.w.m.cloneDir(c.w.cfg), InstallDir: v.installDir,
		Home: home, Viewer: c.viewer, Trusted: c.trusted(),
	}
	if t.Pull != nil {
		w.Known = c.known(ctx, w)
	}
	return w, nil
}

func (c *checkoutEnv) trusted() map[string]bool {
	m := c.w.m
	m.mu.Lock()
	defer m.mu.Unlock()
	ret := make(map[string]bool, len(m.trusted))
	for k, v := range m.trusted {
		ret[k] = v
	}
	return ret
}

// gitOf reads where the repository of co stands, nil when it isn't a
// repository or doesn't say within timeout.
func gitOf(ctx context.Context, co vctrl.Checkout, timeout time.Duration) *reviewcheckout.Git {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	st, err := co.State(ctx)
	if err != nil {
		return nil
	}
	remotes, err := co.Remotes(ctx)
	if err != nil {
		return nil
	}
	return &reviewcheckout.Git{State: st, Remotes: remotes}
}

// known lists the clones on this machine no slot has open that may hold
// the pull request: the one in the clone directory, and the workspaces
// opened lately.
func (c *checkoutEnv) known(ctx context.Context, w reviewcheckout.World) []reviewcheckout.Known {
	open := map[string]bool{}
	for _, s := range w.Slots {
		if !s.Empty() && s.URI.Scheme() == "file" {
			open[s.URI.Path()] = true
		}
	}
	cands := []string{path.Join(w.CloneDir, strings.ToLower(c.t.Pull.Host), c.t.Pull.Slug)}
	if st := c.w.m.h.state; st != nil {
		if uris, err := st.ListWorkspaceURIs(ctx); err == nil {
			for _, u := range uris {
				if u.Scheme() == "file" && len(cands) < reviewKnownClones {
					cands = append(cands, u.Path())
				}
			}
		}
	}
	var ret []reviewcheckout.Known
	seen := map[string]bool{}
	for _, dir := range cands {
		if open[dir] || seen[dir] {
			continue
		}
		seen[dir] = true
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			continue
		}
		co, closer, err := c.w.m.localCheckout(dir)
		if err != nil {
			continue
		}
		if g := gitOf(ctx, co, reviewSlotTimeout); g != nil {
			ret = append(ret, reviewcheckout.Known{Dir: dir, Remotes: g.Remotes})
		}
		_ = closer()
	}
	return ret
}

// localScheme returns the file scheme of dir on this machine.
func localScheme(dir string) (schemeapi.Scheme, error) {
	uri, err := workspaceapi.ParseURI("file://" + dir)
	if err != nil {
		return nil, err
	}
	return workspace.NewFileScheme(context.Background(), config.NopConfig(), uri)
}

// localCheckout returns the checkout of the repository at dir on this
// machine, and what closes it.
func (m *reviewCheckouts) localCheckout(dir string) (vctrl.Checkout, func() error, error) {
	scheme, err := localScheme(dir)
	if err != nil {
		return nil, nil, err
	}
	uri, _ := workspaceapi.ParseURI("file://" + dir)
	return m.h.git.Checkout(uri, workspaceExecutorAdapter{e: scheme}, scheme), scheme.Close, nil
}

// Checkout satisfies reviewcheckout.Env.
func (c *checkoutEnv) Checkout() (vctrl.Checkout, workspaceapi.FileSystem) {
	return c.w.m.h.git.Checkout(c.w.uri, c.w.exec, c.w.fs), c.w.fs
}

// Ask satisfies reviewcheckout.Env.
func (c *checkoutEnv) Ask(ctx context.Context, p reviewcheckout.Prompt) (int, error) {
	answer := make(chan int, 1)
	labels := make([]string, len(p.Options))
	for i, o := range p.Options {
		labels[i] = o.Label
	}
	var once sync.Once
	var msg string
	send := func(i int) {
		once.Do(func() {
			c.loading.setMessage(msg)
			answer <- i
		})
	}
	if _, err := onUI(c.w.m.h, func() struct{} {
		// It is the user the review waits for.
		msg = c.loading.msg
		c.loading.setMessage("")
		c.w.e.comp.Browser().Prompt(browserapi.PromptConfig{Message: p.Message, Options: labels},
			handler.FuncPromptHandler(func(i int, _ string) { send(i) }, func() error { send(-1); return nil }))
		return struct{}{}
	}); err != nil {
		return -1, err
	}
	select {
	case i := <-answer:
		return i, nil
	case <-ctx.Done():
		return -1, ctx.Err()
	}
}

// Switch satisfies reviewcheckout.Env.
func (c *checkoutEnv) Switch(slot int, run bool) error {
	return onUIErr(c.w.m.h, func() error {
		h := c.w.m.h
		wh := h.workspaces[slot]
		if wh == nil {
			return fmt.Errorf("workspace slot %d closed", slot+1)
		}
		h.switchToWorkspace(slot)
		if !run {
			return nil
		}
		return wh.ex.dispatchCommand(commandDiffview, c.runArg())
	})
}

// commandDiffview is the name of the diffview command.
const commandDiffview = "diffview"

// Open satisfies reviewcheckout.Env.
func (c *checkoutEnv) Open(slot int, uri workspaceapi.URI) error {
	m := c.w.m
	m.mu.Lock()
	m.worktrees[uri.String()] = c.t.Key
	m.mu.Unlock()
	return onUIErr(m.h, func() error {
		h := m.h
		if i, ok := h.findInstalledSlot(uri); ok {
			h.switchToWorkspace(i)
			return h.workspaces[i].ex.dispatchCommand(commandDiffview, c.runArg())
		}
		if err := h.addWorkspace(uri, true, false, slot); err != nil {
			return err
		}
		p, ok := h.pending[uri.String()]
		if !ok {
			return fmt.Errorf("open %s: the workspace didn't open", uri.Path())
		}
		p.onReady = append(p.onReady, readyJob{cmd: []string{commandDiffview, c.runArg()}})
		return nil
	})
}

// Clone satisfies reviewcheckout.Env: on this machine, whatever host the
// workspace is on.
func (c *checkoutEnv) Clone(ctx context.Context, t reviewcheckout.Target, dir string) (vctrl.Checkout, error) {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	scheme, err := localScheme(parent)
	if err != nil {
		return nil, err
	}
	c.closers = append(c.closers, scheme.Close)
	exec := workspaceExecutorAdapter{e: scheme}
	p := providerOf(pullProviders(c.w.m.hostRunner(exec, parent)), t.Pull.Provider)
	if p == nil {
		return nil, idediff.NotPostable("Rune reviews pull requests on GitHub and GitLab.")
	}
	if err := p.Clone(ctx, *t.Pull, dir); err != nil {
		return nil, err
	}
	uri, err := workspaceapi.ParseURI("file://" + dir)
	if err != nil {
		return nil, err
	}
	return c.w.m.h.git.Checkout(uri, exec, scheme), nil
}

// Trust satisfies reviewcheckout.Env.
func (c *checkoutEnv) Trust(author string) {
	m := c.w.m
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trusted[strings.ToLower(author)] = true
}

// Quiet satisfies reviewcheckout.Env.
func (c *checkoutEnv) Quiet(label string) func() {
	e := c.w.e
	_, _ = onUI(c.w.m.h, func() struct{} {
		e.batchReloads(label)
		return struct{}{}
	})
	return func() { c.w.m.h.scheduleNextTick(e.endReloads) }
}

// Review satisfies reviewcheckout.Env.
func (c *checkoutEnv) Review(o reviewcheckout.Opening) error {
	co, _ := c.Checkout()
	return onUIErr(c.w.m.h, func() error {
		d := c.w.d
		req := idediff.Request{Target: c.t.Arg}
		if o.Lease != nil {
			req.Lease = o.Lease
			req.OnOpen = func(err error) {
				if err != nil {
					c.w.notifyErr(err)
					c.release(o.Lease)
				}
			}
		}
		if c.t.Pull != nil {
			src := reviewcheckout.NewSource(reviewcheckout.SourceConfig{
				Git:      func(spec string) *idediff.GitSource { return d.GitSource(spec, c.t.Key) },
				Target:   c.t,
				Opening:  o,
				Checkout: co,
				Provider: c.provider,
				Fallback: d.MarkdownSink(reviewcheckout.Title(*c.t.Pull), ""),
			})
			req.Source, req.Sink = src, src.Sink()
		} else {
			g := d.GitSource(o.Range, c.t.Key)
			g.Title = c.rangeTitle
			req.Source = g
		}
		err := d.Open(req)
		if err != nil && o.Lease != nil {
			c.release(o.Lease)
		}
		return err
	})
}

// release puts back the checkout of a review that didn't open.
func (c *checkoutEnv) release(lease *reviewcheckout.Lease) {
	w := c.w
	go debug.CapturePanicReport(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		msg, err := lease.Release(ctx)
		w.m.h.scheduleNextTick(func() {
			if err != nil {
				w.notifyErr(err)
				return
			}
			_, _ = w.e.notifications.Notify(browserapi.LevelInfo, "%s", msg)
		})
	})
}

// Progress satisfies reviewcheckout.Env.
func (c *checkoutEnv) Progress(msg string) {
	c.w.m.h.scheduleNextTick(func() { c.loading.setMessage(msg) })
}

// Notify satisfies reviewcheckout.Env.
func (c *checkoutEnv) Notify(msg string) {
	e := c.w.e
	c.w.m.h.scheduleNextTick(func() {
		_, _ = e.notifications.Notify(browserapi.LevelInfo, "%s", msg)
	})
}

// emptyDiffview is the diffview command of the workspace of the empty
// slots, where it reviews pull requests in a clone.
type emptyDiffview struct {
	w *workspaceCheckouts
}

// HandleCommand satisfies text.CommandHandler.
func (e emptyDiffview) HandleCommand(_ context.Context, cmd textapi.Command) error {
	if cmd.Name != commandDiffview {
		return nil
	}
	args := cmd.Args
	if len(args) > 0 && args[0] == "open" {
		args = args[1:]
	}
	arg := strings.Join(args, " ")
	ref, err := e.w.targets.Parse(arg)
	if err != nil {
		return err
	}
	if ref.Pull == nil {
		return errNoRepository
	}
	return e.w.Checkout(arg, ref)
}

// Complete satisfies text.CommandHandler.
func (emptyDiffview) Complete(context.Context, textapi.Command) (iterator.Iterator[string], string, error) {
	return iterator.Empty[string](), "", nil
}
