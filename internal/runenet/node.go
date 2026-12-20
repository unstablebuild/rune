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

// Package runenet embeds a userspace WireGuard node in the Rune
// process so a user's machines form a private mesh. It needs no daemon
// and no root: peers reach each other directly, authenticated by their
// WireGuard identity, and the mesh exposes standard net.Listener and
// net.Conn so the existing workspace RPC plumbing runs over it
// unchanged.
package runenet

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/logging"
	"tailscale.com/client/local"
	"tailscale.com/hostinfo"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"unstable.build/rune/auth"
	"unstable.build/rune/internal/debug"
)

// ErrNotStarted is returned by every method that needs a live mesh
// node while the node is not running.
var ErrNotStarted = errors.New("network node is not running")

// ErrPeerNotFound is returned when a rune:// URI names a machine that
// is not in the tailnet.
var ErrPeerNotFound = errors.New("peer not found in network")

// ErrNotAuthenticated is returned when joining the mesh needs a Rune
// account and none is signed in.
var ErrNotAuthenticated = errors.New(
	"the network links the machines of one Rune account; run the " +
		"`login` command to sign in")

// ErrSubscriptionRequired is returned when the signed-in account holds
// no plan that includes the network.
var ErrSubscriptionRequired = errors.New(
	"this account's plan does not include the network; upgrade to join it")

// ErrMachineLimit is returned when the account already has as many
// machines on the network as its plan allows.
var ErrMachineLimit = errors.New(
	"the free Rune plan includes 2 machines on the network; remove one " +
		"with `network remove <machine>` or upgrade for more")

// ErrMachineRemoved is returned when this machine is no longer one of
// the account's: it was removed from the network from somewhere else.
var ErrMachineRemoved = errors.New(
	"this machine has been removed from the network")

// watchRetryDelay is how long the backend-state watcher waits before
// re-subscribing after the notification stream ends.
const watchRetryDelay = 2 * time.Second

// Backend states [Status.State] reports.
const (
	StateNotRunning = "NotRunning"
	StateRunning    = "Running"
)

// App is what a Rune node reports to the coordination server as the
// application it runs, which is how the other machines of a tailnet
// tell a Rune node from the tailnet's other devices.
const App = "rune"

// Peer is one other machine in the mesh.
type Peer struct {
	// Hostname is the short name used in rune://<hostname> URIs.
	Hostname string
	// DNSName is the peer's fully qualified mesh name.
	DNSName string
	// Addrs are the peer's mesh IP addresses.
	Addrs []netip.Addr
	// OS is the peer's operating system, as it reported it.
	OS string
	// Online is whether the peer is currently reachable.
	Online bool
}

// PingResult is how one ping reached a peer; see [Node.Ping].
type PingResult struct {
	// Peer is the name of the machine that answered, and Addr its mesh
	// address.
	Peer string
	Addr netip.Addr
	// Latency is the ping's round trip.
	Latency time.Duration
	// Endpoint is the address the ping reached the peer at directly.
	Endpoint string
	// DERPRegion names the relay region that carried the ping when the
	// machines could not reach each other directly.
	DERPRegion string
	// PeerRelay is the peer relay that carried the ping, if one did.
	PeerRelay string
}

// Direct reports whether the ping went straight to the peer, without a
// relay in between.
func (r PingResult) Direct() bool {
	return r.Endpoint != "" && r.DERPRegion == "" && r.PeerRelay == ""
}

// Status summarizes the local node's membership in the mesh.
type Status struct {
	Hostname string
	Addrs    []netip.Addr
	// ControlURL is the coordination server in use. Empty means the
	// Tailscale default.
	ControlURL string
	// State is the backend state: NotRunning, NeedsLogin, Starting,
	// Running, ...
	State string
	// AuthURL is set while the node waits for an interactive login.
	AuthURL string
	// LoginName identifies the account this node belongs to.
	// On the user's own coordination server it is the login of the
	// user who signed this machine in, and empty for a tagged one.
	LoginName string
	// LastError is the most recent failure to bring the node up or
	// join the mesh. It is empty once the node has joined.
	LastError string
	// MachineID is the durable id the coordination server knows this
	// machine by, and the id the account's machine list reports. It
	// is empty until the node has registered.
	MachineID string
}

// Node is the local machine's membership in the mesh.
type Node struct {
	cfg Config
	srv *tsnet.Server

	ctx       context.Context
	cancelCtx func()

	mu         sync.Mutex
	lc         *local.Client
	closed     bool
	started    bool
	loginName  string
	controlURL string
	lastErr    error
	login      chan struct{}
	joinSem    chan struct{}
	// authURL is the sign-in URL the backend is waiting on, and
	// reportedAuthURL the last one passed to Config.OnAuthURL.
	authURL         string
	reportedAuthURL string
}

// New builds a Node from cfg. The node stays offline until Start runs.
func New(cfg Config) *Node {
	logger := log.WithField(logging.KeyClass, "runenet")
	// Process-wide, but every node in this process is a Rune node.
	hostinfo.SetApp(App)
	userLogf := logger.Infof
	if cfg.CustomControl {
		// tsnet repeats its own sign-in advice every few seconds, and
		// it names TS_AUTHKEY, which Rune never reads; Rune reports the
		// URL itself through Config.OnAuthURL.
		userLogf = logger.Debugf
	}
	return &Node{
		cfg:        cfg,
		controlURL: cfg.ControlURL,
		joinSem:    make(chan struct{}, 1),
		srv: &tsnet.Server{
			Dir:        filepath.Join(cfg.Dir, identityDir(cfg)),
			Hostname:   cfg.Hostname,
			AuthKey:    cfg.AuthKey,
			ControlURL: cfg.ControlURL,
			UserLogf:   userLogf,
			Logf:       logger.Tracef,
		},
	}
}

// identityDir is the directory under Config.Dir the node keeps its
// identity in. Each of the user's own coordination servers gets one of
// its own, so pointing --control-url elsewhere never presents one
// tailnet's machine key to another, nor to Rune's network.
func identityDir(cfg Config) string {
	if !cfg.CustomControl {
		return "runenet"
	}
	sum := sha256.Sum256([]byte(cfg.ControlURL))
	return "runenet-" + hex.EncodeToString(sum[:])[:12]
}

// envCredentials are the variables tsnet reads credentials from when
// none is set on the server.
var envCredentials = []string{
	"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CLIENT_SECRET", "TS_CLIENT_ID",
	"TS_ID_TOKEN", "TS_AUDIENCE",
}

// dropEnvCredentials removes envCredentials from the process
// environment. A node on the user's own server signs in by URL, or with
// the key named for Rune in EnvTailnetAuthKey: a key left in the
// environment for another program would otherwise join this machine as
// whoever minted it, unnoticed.
func dropEnvCredentials() {
	for _, name := range envCredentials {
		if _, ok := os.LookupEnv(name); !ok {
			continue
		}
		_ = os.Unsetenv(name)
		log.WithField(logging.KeyClass, "runenet").Warnf(
			"ignoring %s: Rune signs in by URL, or with the auth key in %s",
			name, EnvTailnetAuthKey)
	}
}

// Start brings the node online. It returns as soon as the backend is
// running locally; joining the mesh (which may need an interactive
// login) continues in the background, so callers that must observe a
// joined node call [Node.Up] or poll [Node.Status] instead of blocking
// here. Every failure, including the background join's, is recorded
// and reported by [Node.Status].
//
// ctx bounds the credentials round-trip only; the join itself outlives
// it.
func (n *Node) Start(ctx context.Context) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return ErrNotStarted
	}
	if n.lc != nil {
		return nil
	}
	if n.cfg.Credentials != nil {
		controlURL, authKey, err := n.cfg.Credentials(ctx)
		if err != nil {
			n.lastErr = err
			return err
		}
		n.srv.ControlURL = controlURL
		n.srv.AuthKey = authKey
		n.controlURL = controlURL
	}
	// The join outlives whatever call started the node, so its context
	// is the node's own lifetime and nothing else.
	n.ctx, n.cancelCtx = context.WithCancel(context.Background())
	if n.cfg.CustomControl {
		dropEnvCredentials()
	}
	if err := n.srv.Start(); err != nil {
		n.cancelCtx()
		n.lastErr = fmt.Errorf("start network node: %w", err)
		return n.lastErr
	}
	n.started = true
	lc, err := n.srv.LocalClient()
	if err != nil {
		n.cancelCtx()
		_ = n.srv.Close()
		n.lastErr = fmt.Errorf("network node client: %w", err)
		return n.lastErr
	}
	n.lc = lc

	upCtx := n.ctx
	login := make(chan struct{})
	// tsnet only starts a login of its own for a node without a key.
	// One that has a key may still read NeedsLogin until its first
	// netmap arrives, and taking that for a login in progress would
	// leave an expiry right after start with nobody to log back in.
	if st, err := lc.StatusWithoutPeers(ctx); err == nil &&
		st.BackendState == ipn.NeedsLogin.String() && !st.HaveNodeKey {
		n.login = login
	}
	go debug.CapturePanicReport(func() {
		defer close(login)
		_, err := n.srv.Up(upCtx)
		n.recordJoin(err)
		if err != nil {
			log.WithField(logging.KeyClass, "runenet").
				Warnf("could not join network: %v", err)
		}
	})
	if n.cfg.OnNeedsLogin != nil || n.cfg.CustomControl {
		go debug.CapturePanicReport(func() { n.watchBackendState(upCtx) })
	}
	return nil
}

// watchBackendState follows the backend's state over the IPN bus so
// this machine learns it was logged out as it happens rather than the
// next time someone asks. The coordination server expires a removed
// machine's key while its stream is still open, and that expiry
// arrives here as a move into NeedsLogin. Sign-in URLs arrive here
// too.
func (n *Node) watchBackendState(ctx context.Context) {
	state := ipn.NoState
	for ctx.Err() == nil {
		state = n.readBackendState(ctx, state)
		select {
		case <-ctx.Done():
		case <-time.After(watchRetryDelay):
		}
	}
}

// readBackendState consumes one subscription to the notification bus,
// returning the last state it saw so a re-subscription does not report
// a state the previous one already did.
func (n *Node) readBackendState(ctx context.Context, prev ipn.State) ipn.State {
	lc, err := n.client()
	if err != nil {
		return prev
	}
	watcher, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
	if err != nil {
		return prev
	}
	defer watcher.Close()
	for {
		notify, err := watcher.Next()
		if err != nil {
			return prev
		}
		if notify.BrowseToURL != nil && *notify.BrowseToURL != "" {
			n.noteAuthURL(*notify.BrowseToURL)
		}
		if notify.State == nil {
			continue
		}
		next := *notify.State
		if next != ipn.NeedsLogin {
			n.clearAuthURL()
		}
		if enteredNeedsLogin(prev, next) {
			if n.cfg.OnNeedsLogin != nil {
				n.cfg.OnNeedsLogin()
			}
			if n.cfg.CustomControl {
				go debug.CapturePanicReport(func() { n.relogin(ctx) })
			}
		}
		prev = next
	}
}

func (n *Node) noteAuthURL(url string) {
	n.mu.Lock()
	n.authURL = url
	report := url != n.reportedAuthURL
	n.reportedAuthURL = url
	n.mu.Unlock()
	if report && n.cfg.OnAuthURL != nil {
		n.cfg.OnAuthURL(url)
	}
}

// clearAuthURL forgets the pending sign-in URL once the backend has
// left NeedsLogin: the URL was used, or abandoned for a new login.
func (n *Node) clearAuthURL() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.authURL = ""
}

// PendingAuthURL is the sign-in URL this machine is waiting for someone
// to open, or empty when it is waiting for none. It performs no I/O.
func (n *Node) PendingAuthURL() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.authURL
}

// relogin asks the user's coordination server for a new sign-in URL
// once it stops accepting this machine's node key. Nobody would ask
// for one otherwise: the backend waits in NeedsLogin without fetching
// a URL until a login is started. It returns without waiting for the
// sign-in, so a concurrent `network up` is not held up by a human.
//
// The backend is asked again once the join lock is held: a join that
// held it meanwhile may have signed the machine in, and signing in
// again would hand its peers a node key they do not know yet.
func (n *Node) relogin(ctx context.Context) {
	unlock, err := n.lockJoin(ctx)
	if err != nil {
		return
	}
	defer unlock()
	if err := n.reauthenticate(ctx); err != nil {
		n.recordJoin(err)
		log.WithField(logging.KeyClass, "runenet").
			Warnf("could not sign in to the network again: %v", err)
	}
}

// enteredNeedsLogin reports whether the backend just moved into
// NeedsLogin. Only the transition counts: the bus repeats the current
// state whenever the watch is re-established, and a machine that stays
// logged out would otherwise be told about it over and over.
func enteredNeedsLogin(prev, next ipn.State) bool {
	return next == ipn.NeedsLogin && prev != ipn.NeedsLogin
}

// recordJoin stores the outcome of a join attempt for Status to
// report; success clears earlier failures. Attempts cut short by Close
// are discarded: "context canceled" explains nothing about the mesh.
func (n *Node) recordJoin(err error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	n.lastErr = err
}

// Up joins the mesh, starting the node first if needed, and blocks
// until this machine is a member or ctx ends. Unlike the background
// join that Start kicks off, it returns the join failure to the
// caller; the failure is also recorded for [Node.Status]. Concurrent
// calls share one re-registration.
func (n *Node) Up(ctx context.Context) error {
	if err := n.Start(ctx); err != nil {
		return err
	}
	unlock, err := n.lockJoin(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := n.setWantRunning(ctx, true); err != nil {
		return err
	}
	if err := n.reauthenticate(ctx); err != nil {
		n.recordJoin(err)
		return err
	}
	return n.awaitJoin(ctx)
}

func (n *Node) awaitJoin(ctx context.Context) error {
	_, err := n.srv.Up(ctx)
	n.recordJoin(err)
	if err != nil {
		return fmt.Errorf("join network: %w", err)
	}
	return nil
}

func (n *Node) lockJoin(ctx context.Context) (unlock func(), err error) {
	select {
	case n.joinSem <- struct{}{}:
		return func() { <-n.joinSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// reauthenticate re-registers this machine when the coordination
// server has stopped accepting its node key. Node keys expire on
// purpose: re-registering goes back through the account server, which
// is what re-checks the account and how many machines its plan
// covers. Without this the machine would sit waiting for a browser
// login that the mesh never asks a Rune user for. On the user's own
// server it starts the sign-in by URL instead, unless one is pending.
func (n *Node) reauthenticate(ctx context.Context) error {
	if !n.reregisters() {
		return nil
	}
	lc, err := n.client()
	if err != nil {
		return err
	}
	if n.loggingIn() || n.PendingAuthURL() != "" {
		return nil
	}
	st, err := lc.Status(ctx)
	if err != nil {
		return fmt.Errorf("network status: %w", err)
	}
	if !needsReauth(st) {
		return nil
	}
	return n.reregister(ctx, lc)
}

// reregisters reports whether this node has a way to register again:
// credentials from the account, or a sign-in on the user's own server.
// Without either it keeps whatever it was started with.
func (n *Node) reregisters() bool {
	return n.cfg.CustomControl || n.cfg.Credentials != nil
}

// credentials is what the node registers with. A node on the user's
// own server signs in again by URL: its key, if it had one, only
// created it. ok is false when the node has no source to register
// again with.
func (n *Node) credentials(
	ctx context.Context,
) (controlURL, authKey string, ok bool, err error) {
	switch {
	case n.cfg.CustomControl:
		return n.cfg.ControlURL, "", true, nil
	case n.cfg.Credentials != nil:
		controlURL, authKey, err = n.cfg.Credentials(ctx)
		return controlURL, authKey, true, err
	default:
		return "", "", false, nil
	}
}

// loggingIn reports whether the login Start began is still going. It
// looks like NeedsLogin from outside, but it already carries fresh
// credentials.
func (n *Node) loggingIn() bool {
	n.mu.Lock()
	login := n.login
	n.mu.Unlock()
	if login == nil {
		return false
	}
	select {
	case <-login:
		return false
	default:
		return true
	}
}

// reregister logs the backend in again with fresh credentials, the way
// tsnet does at boot. A logged-out backend has lost the preferences
// that pointed it at the coordination server, and one without a node
// key, or without a key to present, does not start logging in by
// itself.
func (n *Node) reregister(ctx context.Context, lc *local.Client) error {
	st, err := lc.StatusWithoutPeers(ctx)
	if err != nil {
		return fmt.Errorf("network status: %w", err)
	}
	controlURL, authKey, ok, err := n.credentials(ctx)
	if err != nil || !ok {
		return err
	}
	n.mu.Lock()
	n.controlURL = controlURL
	n.mu.Unlock()
	prefs := ipn.NewPrefs()
	prefs.ControlURL = controlURL
	prefs.Hostname = n.srv.Hostname
	prefs.WantRunning = true
	err = lc.Start(ctx, ipn.Options{UpdatePrefs: prefs, AuthKey: authKey})
	if err != nil {
		return fmt.Errorf("re-register machine: %w", err)
	}
	if st.HaveNodeKey && authKey != "" {
		return nil
	}
	if err := lc.StartLoginInteractive(ctx); err != nil {
		return fmt.Errorf("re-register machine: %w", err)
	}
	return nil
}

// Rejoin re-registers this machine even when the backend still
// believes it is a member, and blocks until it has joined. A machine
// removed while it was asleep wakes up holding a netmap the
// coordination server has already forgotten, so waiting to be told it
// is logged out would leave it stranded.
func (n *Node) Rejoin(ctx context.Context) error {
	if !n.reregisters() {
		return nil
	}
	lc, err := n.client()
	if err != nil {
		return err
	}
	unlock, err := n.lockJoin(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := n.reregister(ctx, lc); err != nil {
		n.recordJoin(err)
		return err
	}
	return n.awaitJoin(ctx)
}

// needsReauth reports whether the backend is waiting to be logged in,
// which is the shape an expired node key takes locally.
func needsReauth(st *ipnstate.Status) bool {
	return st != nil && st.BackendState == ipn.NeedsLogin.String()
}

// Down leaves the mesh but keeps this machine's identity, so a later
// Up rejoins without a new sign-in.
func (n *Node) Down(ctx context.Context) error {
	return n.setWantRunning(ctx, false)
}

func (n *Node) setWantRunning(ctx context.Context, running bool) error {
	lc, err := n.client()
	if err != nil {
		return err
	}
	_, err = lc.EditPrefs(ctx, &ipn.MaskedPrefs{
		Prefs:          ipn.Prefs{WantRunning: running},
		WantRunningSet: true,
	})
	if err != nil {
		return fmt.Errorf("set network state: %w", err)
	}
	return nil
}

// Close takes the node offline and releases its mesh resources.
func (n *Node) Close() error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	n.closed = true
	cancel := n.cancelCtx
	started := n.started
	n.lc = nil
	n.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	// tsnet panics when closing a server it never started, which is
	// the shape of a node that never got past the entitlement check.
	if !started {
		return nil
	}
	return n.srv.Close()
}

// client returns the local mesh control client, or ErrNotStarted.
func (n *Node) client() (*local.Client, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.lc == nil {
		return nil, ErrNotStarted
	}
	return n.lc, nil
}

// LocalClient is the node's Tailscale client API, for reading its
// tailnet state. It fails with ErrNotStarted until Start has run.
func (n *Node) LocalClient() (*local.Client, error) {
	return n.client()
}

// Listen accepts mesh connections on the configured port.
func (n *Node) Listen() (net.Listener, error) {
	return n.ListenPort(n.cfg.Port)
}

// AttachmentPort is the mesh port terminal attachments are served on,
// given the workspace port. An attachment is a raw byte stream between
// a client's emulator and a pty rather than a request and a response,
// so it gets a listener of its own beside the RPC one: a flooding
// terminal must not delay the file and command RPCs.
func AttachmentPort(port int) int {
	return port + 1
}

// ListenAttachments accepts terminal attachment connections from mesh
// peers; see [AttachmentPort].
func (n *Node) ListenAttachments() (net.Listener, error) {
	return n.ListenPort(AttachmentPort(n.cfg.Port))
}

// ListenPort accepts mesh connections on port. Like [Node.Listen], the
// listener is only reachable from the mesh.
func (n *Node) ListenPort(port int) (net.Listener, error) {
	if _, err := n.client(); err != nil {
		return nil, err
	}
	return n.srv.Listen("tcp", fmt.Sprintf(":%d", port))
}

// Dial opens a connection to host's workspace port. host is either a
// peer name as reported by [Node.Peers] or a mesh IP address.
func (n *Node) Dial(ctx context.Context, host string) (net.Conn, error) {
	return n.DialPort(ctx, host, n.cfg.Port)
}

// DialAttachment opens a connection to host's terminal attachment port;
// see [AttachmentPort].
func (n *Node) DialAttachment(ctx context.Context, host string) (net.Conn, error) {
	return n.DialPort(ctx, host, AttachmentPort(n.cfg.Port))
}

// DialPort opens a connection to port on host, which is named as for
// [Node.Dial].
func (n *Node) DialPort(ctx context.Context, host string, port int) (net.Conn, error) {
	if _, err := n.client(); err != nil {
		return nil, err
	}
	addr, err := n.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	return n.srv.Dial(ctx, "tcp",
		net.JoinHostPort(addr.String(), fmt.Sprint(port)))
}

// resolve maps a peer name to a mesh address. Names are resolved
// against the netmap rather than DNS so dialing does not depend on the
// host's resolver configuration.
func (n *Node) resolve(ctx context.Context, host string) (netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr, nil
	}
	peers, err := n.Peers(ctx)
	if err != nil {
		return netip.Addr{}, err
	}
	for _, p := range peers {
		if !strings.EqualFold(p.Hostname, host) &&
			!strings.EqualFold(trimDNSName(p.DNSName), host) {
			continue
		}
		if len(p.Addrs) == 0 {
			return netip.Addr{}, fmt.Errorf("peer %q has no address", host)
		}
		return p.Addrs[0], nil
	}
	return netip.Addr{}, fmt.Errorf("%q: %w", host, ErrPeerNotFound)
}

// Peers lists the other machines in the mesh, sorted by name.
func (n *Node) Peers(ctx context.Context) ([]Peer, error) {
	st, err := n.status(ctx)
	if err != nil {
		return nil, err
	}
	ret := make([]Peer, 0, len(st.Peer))
	for _, p := range st.Peer {
		ret = append(ret, Peer{
			Hostname: peerName(p),
			DNSName:  strings.TrimSuffix(p.DNSName, "."),
			Addrs:    p.TailscaleIPs,
			OS:       p.OS,
			Online:   p.Online,
		})
	}
	sort.Slice(ret, func(i, j int) bool {
		return ret[i].Hostname < ret[j].Hostname
	})
	return ret, nil
}

// Ping sends one ping to host, named as for [Node.Dial], over the mesh's
// own discovery protocol, as `tailscale ping` does. Each ping is also a
// chance for the two machines to find a direct path while their
// traffic is relayed. It fails with ctx's error when no reply comes
// first.
func (n *Node) Ping(ctx context.Context, host string) (PingResult, error) {
	lc, err := n.client()
	if err != nil {
		return PingResult{}, err
	}
	addr, err := n.resolve(ctx, host)
	if err != nil {
		return PingResult{}, err
	}
	pr, err := lc.Ping(ctx, addr, tailcfg.PingDisco)
	if err != nil {
		if ctx.Err() != nil {
			return PingResult{}, ctx.Err()
		}
		return PingResult{}, fmt.Errorf("ping %s: %w", host, err)
	}
	if pr.Err != "" {
		return PingResult{}, fmt.Errorf("ping %s: %s", host, pr.Err)
	}
	ret := PingResult{
		Peer:      cmp.Or(trimDNSName(pr.NodeName), host),
		Addr:      addr,
		Latency:   time.Duration(pr.LatencySeconds * float64(time.Second)),
		Endpoint:  pr.Endpoint,
		PeerRelay: pr.PeerRelay,
	}
	if pr.DERPRegionID != 0 {
		ret.DERPRegion = cmp.Or(pr.DERPRegionCode, strconv.FormatInt(int64(pr.DERPRegionID), 10))
	}
	return ret, nil
}

// Status reports the local node's membership in the mesh. It is
// best-effort by design — the console's `network status` calls it to
// find out why the network is down, so a node that never came up
// reports state NotRunning and the recorded failure instead of an
// error.
func (n *Node) Status(ctx context.Context) (Status, error) {
	n.mu.Lock()
	lc := n.lc
	controlURL := n.controlURL
	lastErr := n.lastErr
	n.mu.Unlock()

	ret := Status{
		Hostname:   n.cfg.Hostname,
		ControlURL: controlURL,
	}
	if lastErr != nil {
		ret.LastError = lastErr.Error()
	}
	if lc == nil {
		ret.State = StateNotRunning
		return ret, nil
	}
	st, err := lc.Status(ctx)
	if err != nil {
		return Status{}, fmt.Errorf("network status: %w", err)
	}
	ret.Addrs = st.TailscaleIPs
	ret.State = st.BackendState
	ret.AuthURL = st.AuthURL
	if n.cfg.CustomControl {
		ret.LoginName = selfOwner(st)
	} else {
		ret.LoginName = selfLoginName(st)
	}
	ret.MachineID = selfMachineID(st)
	return ret, nil
}

func (n *Node) status(ctx context.Context) (*ipnstate.Status, error) {
	lc, err := n.client()
	if err != nil {
		return nil, err
	}
	st, err := lc.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("network status: %w", err)
	}
	return st, nil
}

// selfLoginName is the account the local node belongs to. It is empty
// until the node has logged in.
func selfLoginName(st *ipnstate.Status) string {
	if st.Self == nil {
		return ""
	}
	var tags []string
	if st.Self.Tags != nil {
		tags = st.Self.Tags.AsSlice()
	}
	return accountOf(st.User[st.Self.UserID].LoginName, tags)
}

// selfOwner is the user who signed the local node in to the user's own
// coordination server. A tagged node is owned by its tags, not by a
// user, so it has none.
func selfOwner(st *ipnstate.Status) string {
	if st.Self == nil || (st.Self.Tags != nil && st.Self.Tags.Len() > 0) {
		return ""
	}
	return st.User[st.Self.UserID].LoginName
}

// accountOf is the account a machine reported as owned by login and
// carrying tags belongs to. The coordination server files every tagged
// machine under one placeholder owner, so a serve-only machine's
// account is the one its serve tag names. A tagged machine without a
// serve tag keeps the placeholder, which no account's login matches.
func accountOf(login string, tags []string) string {
	for _, tag := range tags {
		if name, ok := strings.CutPrefix(tag, auth.ServeTagPrefix); ok && name != "" {
			return name
		}
	}
	return login
}

// selfMachineID is the id the coordination server knows the local node
// by. It is stable across renames and reconnects, which is what makes
// it the only safe way to ask whether this machine is still one of the
// account's.
func selfMachineID(st *ipnstate.Status) string {
	if st == nil || st.Self == nil {
		return ""
	}
	return string(st.Self.ID)
}

// peerName prefers the mesh DNS label over HostInfo's hostname: the
// former is what the coordination server made unique across the
// tailnet, and therefore what rune:// URIs must use.
func peerName(p *ipnstate.PeerStatus) string {
	if name := trimDNSName(p.DNSName); name != "" {
		return name
	}
	return p.HostName
}

// trimDNSName reduces "host.tailnet.ts.net." to "host".
func trimDNSName(dnsName string) string {
	name, _, _ := strings.Cut(strings.TrimSuffix(dnsName, "."), ".")
	return name
}
