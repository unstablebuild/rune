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

package tailnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/views"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/runenet"
	"unstable.build/rune/internal/tailnet/tailnettest"
)

// fakeClient is the version of the Tailscale client a fakeLocalAPI
// stands in for.
type fakeClient struct {
	name    string
	version string
	// servesNetMap is whether it hands out the whole network map on its
	// notification bus, as clients before 1.104 do.
	servesNetMap bool
}

var (
	legacyClient = fakeClient{name: "1.102", version: "1.102.5-t5fb2a81b0", servesNetMap: true}
	modernClient = fakeClient{name: "1.106", version: "1.106.6-tbd219a182"}
	// oldClient also sends the whole map on every change, whatever it
	// was asked for, as clients before 1.100 do.
	oldClient = fakeClient{name: "1.98", version: "1.98.0-t1a2b3c4d5", servesNetMap: true}
)

// forEachClient runs test against a legacy and a modern Tailscale
// client.
func forEachClient(t *testing.T, test func(t *testing.T, client fakeClient)) {
	for _, client := range []fakeClient{legacyClient, modernClient} {
		t.Run(client.name, func(t *testing.T) { test(t, client) })
	}
}

// fakeLocalAPI serves the slice of a Tailscale client's LocalAPI this
// package reads, from a tailnet the test sets. Its notification bus
// stays open, and carries what the test pushes.
type fakeLocalAPI struct {
	requests atomic.Int32
	// statusReads counts the reads of the tailnet's state.
	statusReads atomic.Int32
	// netMapSubs counts the subscriptions asking for the whole network
	// map, and rejectedSubs those the client turned down.
	netMapSubs   atomic.Int32
	rejectedSubs atomic.Int32

	mu     sync.Mutex
	client fakeClient
	state  ipn.State
	// noSelf is whether the client knows nothing of this machine yet.
	noSelf bool
	// statusErr and busErr, when non-zero, are the HTTP status reading
	// the state, and subscribing to the bus, fail with.
	statusErr int
	busErr    int
	self      *tailcfg.Node
	peers     []*tailcfg.Node
	users     map[tailcfg.UserID]tailcfg.UserProfile
	ssh       *tailcfg.SSHPolicy
	caps      map[tailcfg.NodeID]tailcfg.PeerCapMap
	watchers  map[chan busMessage]struct{}
}

// busMessage is a message of the notification bus. NetMap is the whole
// network map, as clients before 1.104 send it.
type busMessage struct {
	ipn.Notify
	NetMap *fakeNetMap `json:",omitempty"`
}

// fakeNetMap is the part of a network map this package reads.
type fakeNetMap struct {
	SelfNode  *tailcfg.Node
	Peers     []*tailcfg.Node
	SSHPolicy *tailcfg.SSHPolicy
}

func newFakeLocalAPI(
	t *testing.T, client fakeClient, self *tailcfg.Node, peers ...*tailcfg.Node,
) (*fakeLocalAPI, *local.Client) {
	t.Helper()
	f := &fakeLocalAPI{
		client: client,
		state:  ipn.Running,
		self:   self,
		peers:  peers,
		users: map[tailcfg.UserID]tailcfg.UserProfile{
			alice:  {ID: alice, LoginName: "alice@example.com"},
			bob:    {ID: bob, LoginName: "bob@example.com"},
			tagged: {ID: tagged, LoginName: "tagged-devices"},
		},
		watchers: make(map[chan busMessage]struct{}),
	}
	server := httptest.NewServer(f)
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	lc := &local.Client{
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", server.Listener.Addr().String())
		},
		OmitAuth: true,
	}
	return f, lc
}

func (f *fakeLocalAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	f.mu.Lock()
	w.Header().Set("Tailscale-Version", f.client.version)
	f.mu.Unlock()
	if r.URL.Path == "/localapi/v0/watch-ipn-bus" {
		f.watch(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/localapi/v0/status":
		f.statusReads.Add(1)
		if f.statusErr != 0 {
			http.Error(w, "status failed", f.statusErr)
			return
		}
		_ = json.NewEncoder(w).Encode(f.statusLocked(r.FormValue("peers") != "false"))
	case "/localapi/v0/whois":
		addr, err := netip.ParseAddrPort(r.FormValue("addr"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, n := range append([]*tailcfg.Node{f.self}, f.peers...) {
			for _, p := range n.Addresses {
				if p.Addr() != addr.Addr() {
					continue
				}
				profile := f.users[n.User]
				_ = json.NewEncoder(w).Encode(apitype.WhoIsResponse{
					Node: n, UserProfile: &profile, CapMap: f.caps[n.ID],
				})
				return
			}
		}
		http.Error(w, "not found", http.StatusNotFound)
	default:
		http.Error(w, "unexpected "+r.URL.Path, http.StatusNotImplemented)
	}
}

// statusLocked is the client's state as /localapi/v0/status reports it.
func (f *fakeLocalAPI) statusLocked(withPeers bool) *ipnstate.Status {
	st := &ipnstate.Status{
		Version:      f.client.version,
		BackendState: f.state.String(),
		User:         f.users,
	}
	if f.noSelf {
		return st
	}
	st.Self = peerStatus(f.self)
	st.TailscaleIPs = st.Self.TailscaleIPs
	if !withPeers {
		return st
	}
	st.Peer = make(map[key.NodePublic]*ipnstate.PeerStatus, len(f.peers))
	for _, n := range f.peers {
		var k key.NodePublic
		if err := k.UnmarshalText(fmt.Appendf(nil, "nodekey:%064x", n.ID)); err != nil {
			panic(err)
		}
		st.Peer[k] = peerStatus(n)
	}
	return st
}

func peerStatus(n *tailcfg.Node) *ipnstate.PeerStatus {
	p := &ipnstate.PeerStatus{
		ID:       n.StableID,
		HostName: n.Hostinfo.Hostname(),
		DNSName:  n.Name,
		OS:       n.Hostinfo.OS(),
		UserID:   n.User,
		Online:   n.Online != nil && *n.Online,
	}
	for _, prefix := range n.Addresses {
		p.TailscaleIPs = append(p.TailscaleIPs, prefix.Addr())
	}
	if len(n.Tags) > 0 {
		tags := views.SliceOf(n.Tags)
		p.Tags = &tags
	}
	return p
}

// rejectMask turns a subscription down as clients from 1.104 on do.
func rejectMask(mask ipn.NotifyWatchOpt) error {
	switch {
	case mask&(1<<8) != 0:
		return errors.New("the NotifyRateLimit IPN bus subscription bit is no longer supported")
	case mask&(1<<3) != 0:
		return errors.New("the NotifyInitialNetMap IPN bus subscription bit is no longer " +
			"supported; seed from NotifyInitialStatus instead")
	}
	return nil
}

// watch serves the notification bus: the current state, and the map
// when asked for it and the client hands it out, then whatever the
// test pushes, until the client restarts.
func (f *fakeLocalAPI) watch(w http.ResponseWriter, r *http.Request) {
	mask, err := strconv.ParseUint(r.FormValue("mask"), 10, 64)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	wantsNetMap := mask&(1<<3) != 0
	if wantsNetMap {
		f.netMapSubs.Add(1)
	}
	pushed := make(chan busMessage, 16)
	f.mu.Lock()
	if f.busErr != 0 {
		f.mu.Unlock()
		http.Error(w, "bus failed", f.busErr)
		return
	}
	if !f.client.servesNetMap {
		if err := rejectMask(ipn.NotifyWatchOpt(mask)); err != nil {
			f.mu.Unlock()
			f.rejectedSubs.Add(1)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	state := f.state
	initial := busMessage{Notify: ipn.Notify{Version: f.client.version, State: &state}}
	if wantsNetMap && state == ipn.Running {
		initial.NetMap = f.netMapLocked()
	}
	f.watchers[pushed] = struct{}{}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.watchers, pushed)
		f.mu.Unlock()
	}()
	enc := json.NewEncoder(w)
	for n := initial; ; {
		if err := enc.Encode(n); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		var ok bool
		select {
		case <-r.Context().Done():
			return
		case n, ok = <-pushed:
			if !ok {
				return
			}
		}
	}
}

func (f *fakeLocalAPI) netMapLocked() *fakeNetMap {
	return &fakeNetMap{SelfNode: f.self, Peers: f.peers, SSHPolicy: f.ssh}
}

// push sends n to every open notification bus.
func (f *fakeLocalAPI) push(n ipn.Notify) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for w := range f.watchers {
		w <- busMessage{Notify: n}
	}
}

// pushNetMap sends the whole network map to every open notification
// bus, as clients before 1.100 announce every change.
func (f *fakeLocalAPI) pushNetMap() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for w := range f.watchers {
		w <- busMessage{NetMap: f.netMapLocked()}
	}
}

// watching is how many notification buses are open.
func (f *fakeLocalAPI) watching() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.watchers)
}

// restartAs restarts the Tailscale client as client: its notification
// buses end, as they do when the client is upgraded.
func (f *fakeLocalAPI) restartAs(client fakeClient) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.client = client
	for w := range f.watchers {
		close(w)
		delete(f.watchers, w)
	}
}

func (f *fakeLocalAPI) set(update func(f *fakeLocalAPI)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	update(f)
}

const (
	alice  tailcfg.UserID = 1
	bob    tailcfg.UserID = 2
	tagged tailcfg.UserID = 3
)

// testNode is machine id of the tailnet, named name, owned by user, and
// online. Tagged machines belong to the tagged pseudo-user.
func testNode(id int, name string, user tailcfg.UserID, tags ...string) *tailcfg.Node {
	if len(tags) > 0 {
		user = tagged
	}
	online := true
	return &tailcfg.Node{
		ID:           tailcfg.NodeID(id),
		StableID:     tailcfg.StableNodeID(fmt.Sprintf("node%d", id)),
		Name:         name + ".tailnet.ts.net.",
		ComputedName: name,
		User:         user,
		Tags:         tags,
		Addresses:    []netip.Prefix{netip.PrefixFrom(testAddr(id), 32)},
		Online:       &online,
		Hostinfo:     (&tailcfg.Hostinfo{Hostname: name, OS: "linux"}).View(),
	}
}

func testAddr(id int) netip.Addr {
	return netip.AddrFrom4([4]byte{100, 64, 0, byte(id)})
}

// stubDialer stands in for the tailnet: machines in serving accept a
// connection on the workspace port, those in silent never answer, and
// every other address refuses it.
type stubDialer struct {
	mu      sync.Mutex
	serving map[netip.Addr]bool
	silent  map[netip.Addr]bool
	dialed  []string
}

func (d *stubDialer) dial(ctx context.Context, _, address string) (net.Conn, error) {
	d.mu.Lock()
	d.dialed = append(d.dialed, address)
	addr, err := netip.ParseAddrPort(address)
	if err != nil {
		d.mu.Unlock()
		return nil, err
	}
	silent, serving := d.silent[addr.Addr()], d.serving[addr.Addr()]
	d.mu.Unlock()
	if silent {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if !serving {
		return nil, errors.New("connection refused")
	}
	client, server := net.Pipe()
	_ = server.Close()
	return client, nil
}

func (d *stubDialer) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.dialed...)
}

// set changes which machines serve and which never answer.
func (d *stubDialer) set(serving, silent map[netip.Addr]bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.serving, d.silent = serving, silent
}

func (d *stubDialer) dialedTo(addr string) int {
	n := 0
	for _, c := range d.calls() {
		if c == addr {
			n++
		}
	}
	return n
}

func workspaceAddr(id int) string {
	return netip.AddrPortFrom(testAddr(id), runenet.DefaultPort).String()
}

// newTestClient is a Client of lc reaching the tailnet through dialer,
// closed when the test ends.
func newTestClient(t *testing.T, lc *local.Client, dialer *stubDialer) *Client {
	t.Helper()
	c := New(Config{LocalClient: lc, Dial: dialer.dial})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func peerNames(peers []runenet.Peer) []string {
	var ret []string
	for _, p := range peers {
		ret = append(ret, p.Hostname)
	}
	return ret
}

func TestClientPeers(t *testing.T) {
	forEachClient(t, testClientPeers)

	t.Run("follows a client that sends the whole map on each change", func(t *testing.T) {
		laptop, desktop, studio := testNode(1, "laptop", alice), testNode(2, "desktop", alice),
			testNode(4, "studio", alice)
		f, lc := newFakeLocalAPI(t, oldClient, laptop, desktop)
		dialer := &stubDialer{serving: map[netip.Addr]bool{testAddr(2): true, testAddr(4): true}}
		c := newTestClient(t, lc, dialer)
		c.snaps.ttl = time.Hour
		got, err := c.Peers(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"desktop"}, peerNames(got))

		f.set(func(f *fakeLocalAPI) { f.peers = append(f.peers, studio) })
		require.Eventually(t, func() bool { return f.watching() > 0 },
			5*time.Second, 10*time.Millisecond)
		f.pushNetMap()
		require.Eventually(t, func() bool {
			got, err := c.Peers(context.Background())
			return err == nil && slices.Equal([]string{"desktop", "studio"}, peerNames(got))
		}, 5*time.Second, 10*time.Millisecond)
	})
}

func testClientPeers(t *testing.T, client fakeClient) {
	// Rune's own node is a machine like any other: what the Tailscale
	// client reports of machines does not tell it apart.
	headless := testNode(6, "headless", 0, "tag:server")
	asleep := testNode(7, "asleep", alice)
	asleep.Online = nil
	nameless := testNode(8, "", alice)
	nameless.Name = ""
	nameless.Hostinfo = (&tailcfg.Hostinfo{Hostname: "nameless"}).View()
	noAddress := testNode(9, "no-address", alice)
	noAddress.Addresses = nil
	peers := []*tailcfg.Node{
		testNode(2, "desktop", alice),
		testNode(3, "phone", alice),
		testNode(4, "bobs-laptop", bob),
		testNode(5, "server", 0, "tag:server"),
		headless, asleep, nameless, noAddress,
	}
	serving := map[netip.Addr]bool{
		testAddr(2): true, testAddr(4): true, testAddr(5): true,
		testAddr(6): true, testAddr(7): true, testAddr(8): true, testAddr(9): true,
	}

	cases := []struct {
		name       string
		self       *tailcfg.Node
		want       []string
		wantProbed []string
	}{
		{
			name: "a user's machine",
			self: testNode(1, "laptop", alice),
			// Bob's laptop would refuse alice, so it is not asked.
			want: []string{"desktop", "headless", "nameless", "server"},
			wantProbed: []string{workspaceAddr(2), workspaceAddr(3), workspaceAddr(5),
				workspaceAddr(6), workspaceAddr(8)},
		},
		{
			name: "a tagged machine",
			self: testNode(1, "ci", 0, "tag:ci"),
			// A user's machines never let a tagged one in.
			want:       []string{"headless", "server"},
			wantProbed: []string{workspaceAddr(5), workspaceAddr(6)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, lc := newFakeLocalAPI(t, client, tc.self, peers...)
			dialer := &stubDialer{serving: serving}
			c := newTestClient(t, lc, dialer)

			got, err := c.Peers(context.Background())
			require.NoError(t, err)
			for _, p := range got {
				assert.True(t, p.Online)
			}
			assert.Equal(t, tc.want, peerNames(got))
			assert.ElementsMatch(t, tc.wantProbed, dialer.calls())
			assert.Zero(t, f.netMapSubs.Load(), "listing machines reads no network map")

			// The answers are remembered.
			again, err := c.Peers(context.Background())
			require.NoError(t, err)
			assert.Equal(t, got, again)
			assert.Len(t, dialer.calls(), len(tc.wantProbed))
		})
	}

	laptop := testNode(1, "laptop", alice)
	desktop := testNode(2, "desktop", alice)
	phone := testNode(3, "phone", alice)
	silentDesktop := func() *stubDialer {
		return &stubDialer{
			serving: map[netip.Addr]bool{testAddr(3): true},
			silent:  map[netip.Addr]bool{testAddr(2): true},
		}
	}
	answered := func(c *Client, p *tailcfg.Node, want probeAnswer) func() bool {
		return func() bool { return c.answer(p.StableID) == want }
	}

	t.Run("a machine that does not answer does not hold up the list", func(t *testing.T) {
		_, lc := newFakeLocalAPI(t, client, laptop, desktop, phone)
		dialer := silentDesktop()
		c := newTestClient(t, lc, dialer)
		c.probeTimeout = time.Second
		c.listWait = 200 * time.Millisecond

		start := time.Now()
		got, err := c.Peers(context.Background())
		require.NoError(t, err)
		assert.Equal(t, []string{"phone"}, peerNames(got))
		assert.Less(t, time.Since(start), c.probeTimeout)

		// Once it failed to answer in time, it is not waited for at all.
		require.Eventually(t, answered(c, desktop, probeSilent), 5*time.Second, 10*time.Millisecond)
		c.listWait = time.Hour
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		got, err = c.Peers(ctx)
		require.NoError(t, err)
		assert.Equal(t, []string{"phone"}, peerNames(got))
		assert.Equal(t, 1, dialer.dialedTo(workspaceAddr(2)), "asked again too soon")
	})

	t.Run("a machine that did not answer is asked again later", func(t *testing.T) {
		_, lc := newFakeLocalAPI(t, client, laptop, desktop, phone)
		dialer := silentDesktop()
		c := newTestClient(t, lc, dialer)
		c.probeTimeout = 100 * time.Millisecond
		c.silentTTL = 0
		_, err := c.Peers(context.Background())
		require.NoError(t, err)
		require.Eventually(t, answered(c, desktop, probeSilent), 5*time.Second, 10*time.Millisecond)

		dialer.set(map[netip.Addr]bool{testAddr(2): true, testAddr(3): true}, nil)
		require.Eventually(t, func() bool {
			got, err := c.Peers(context.Background())
			return err == nil && slices.Equal([]string{"desktop", "phone"}, peerNames(got))
		}, 5*time.Second, 10*time.Millisecond)
	})

	t.Run("a machine known to serve is asked again without waiting", func(t *testing.T) {
		_, lc := newFakeLocalAPI(t, client, laptop, desktop)
		dialer := &stubDialer{serving: map[netip.Addr]bool{testAddr(2): true}}
		c := newTestClient(t, lc, dialer)
		c.probeTTL = 0
		c.probeTimeout = 200 * time.Millisecond
		got, err := c.Peers(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"desktop"}, peerNames(got))

		// It stopped serving: listed once more while it is asked, then
		// left out.
		dialer.set(nil, map[netip.Addr]bool{testAddr(2): true})
		c.listWait = time.Hour
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		got, err = c.Peers(ctx)
		require.NoError(t, err)
		assert.Equal(t, []string{"desktop"}, peerNames(got))
		dialer.set(nil, nil)
		require.Eventually(t, func() bool {
			got, err := c.Peers(ctx)
			return err == nil && len(got) == 0
		}, 5*time.Second, 10*time.Millisecond)
	})

	t.Run("a machine is asked once however many list it at once", func(t *testing.T) {
		var nodes []*tailcfg.Node
		up := make(map[netip.Addr]bool)
		for id := 2; id < 18; id++ {
			nodes = append(nodes, testNode(id, fmt.Sprintf("desktop%d", id), alice))
			up[testAddr(id)] = id%2 == 0
		}
		// A listing that finds a machine unknown can lose the race to the
		// probe another one started; each round gives it a fresh chance.
		for range 20 {
			_, lc := newFakeLocalAPI(t, client, laptop, nodes...)
			dialer := &stubDialer{serving: up}
			c := newTestClient(t, lc, dialer)
			c.listWait = time.Hour
			var wg sync.WaitGroup
			for range 64 {
				wg.Add(1)
				go debug.CapturePanicReport(func() {
					defer wg.Done()
					_, err := c.Peers(context.Background())
					assert.NoError(t, err)
				})
			}
			wg.Wait()
			for _, n := range nodes {
				require.Equal(t, 1, dialer.dialedTo(workspaceAddr(int(n.ID))),
					"asked %s again", n.Name)
			}
		}
	})

	t.Run("machines are probed before they are listed", func(t *testing.T) {
		f, lc := newFakeLocalAPI(t, client, laptop, desktop, phone)
		dialer := &stubDialer{}
		c := New(Config{
			LocalClient: lc,
			Dial:        dialer.dial,
			Listen: func(ctx context.Context, _, _ string) (net.Listener, error) {
				var lc net.ListenConfig
				return lc.Listen(ctx, "tcp", "127.0.0.1:0")
			},
		})
		t.Cleanup(func() { _ = c.Close() })
		c.prewarmInterval = 10 * time.Millisecond
		lis := c.Listen()
		t.Cleanup(func() { _ = lis.Close() })
		probed := func(ids ...int) func() bool {
			return func() bool {
				for _, id := range ids {
					if dialer.dialedTo(workspaceAddr(id)) == 0 {
						return false
					}
				}
				return true
			}
		}
		require.Eventually(t, probed(2, 3), 5*time.Second, 10*time.Millisecond)

		studio := testNode(4, "studio", alice)
		f.set(func(f *fakeLocalAPI) { f.peers = append(f.peers, studio) })
		f.push(ipn.Notify{PeersChanged: []*tailcfg.Node{studio}})
		require.Eventually(t, probed(4), 5*time.Second, 10*time.Millisecond)
		assert.Equal(t, 1, dialer.dialedTo(workspaceAddr(2)), "probed again")
	})

	t.Run("follows the tailnet", func(t *testing.T) {
		f, lc := newFakeLocalAPI(t, client, laptop, desktop)
		dialer := &stubDialer{serving: map[netip.Addr]bool{testAddr(2): true, testAddr(4): true}}
		c := newTestClient(t, lc, dialer)
		c.snaps.ttl = time.Hour
		got, err := c.Peers(context.Background())
		require.NoError(t, err)
		require.Equal(t, []string{"desktop"}, peerNames(got))

		studio := testNode(4, "studio", alice)
		f.set(func(f *fakeLocalAPI) { f.peers = append(f.peers, studio) })
		f.push(ipn.Notify{PeersChanged: []*tailcfg.Node{studio}})
		require.Eventually(t, func() bool {
			got, err := c.Peers(context.Background())
			return err == nil && slices.Equal([]string{"desktop", "studio"}, peerNames(got))
		}, 5*time.Second, 10*time.Millisecond)
	})

	t.Run("describes each machine", func(t *testing.T) {
		_, lc := newFakeLocalAPI(t, client, testNode(1, "laptop", alice), testNode(2, "desktop", alice))
		c := newTestClient(t, lc, &stubDialer{serving: serving})
		got, err := c.Peers(context.Background())
		require.NoError(t, err)
		assert.Equal(t, []runenet.Peer{{
			Hostname: "desktop",
			DNSName:  "desktop.tailnet.ts.net",
			Addrs:    []netip.Addr{testAddr(2)},
			OS:       "linux",
			Online:   true,
		}}, got)
	})

	t.Run("fails while Tailscale is not connected", func(t *testing.T) {
		f, lc := newFakeLocalAPI(t, client, testNode(1, "laptop", alice), peers...)
		f.set(func(f *fakeLocalAPI) { f.state = ipn.NeedsLogin })
		_, err := newTestClient(t, lc, &stubDialer{}).Peers(context.Background())
		assert.ErrorIs(t, err, ErrNotRunning)
	})

	t.Run("fails without a Tailscale client", func(t *testing.T) {
		lc := &local.Client{Socket: "/nonexistent/tailscaled.sock", UseSocketOnly: true}
		_, err := newTestClient(t, lc, &stubDialer{}).Peers(context.Background())
		assert.ErrorIs(t, err, ErrNotRunning)
	})
}

func TestClientDial(t *testing.T) { forEachClient(t, testClientDial) }

func testClientDial(t *testing.T, client fakeClient) {
	cases := []struct {
		name    string
		peer    string
		state   ipn.State
		want    string
		wantErr error
	}{
		{name: "by label", peer: "desktop", want: workspaceAddr(2)},
		{name: "by name", peer: "desktop.tailnet.ts.net", want: workspaceAddr(2)},
		{name: "by fully qualified name", peer: "desktop.tailnet.ts.net.", want: workspaceAddr(2)},
		{name: "names are case insensitive", peer: "Desktop", want: workspaceAddr(2)},
		{name: "by address", peer: testAddr(9).String(), want: workspaceAddr(9)},
		{name: "a machine the tailnet does not know", peer: "nope",
			wantErr: runenet.ErrPeerNotFound},
		{name: "while Tailscale is not connected", peer: "desktop",
			state: ipn.Stopped, wantErr: ErrNotRunning},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, lc := newFakeLocalAPI(t, client, testNode(1, "laptop", alice),
				testNode(2, "desktop", alice), testNode(3, "phone", alice))
			if tc.state != ipn.NoState {
				f.set(func(f *fakeLocalAPI) { f.state = tc.state })
			}
			dialer := &stubDialer{serving: map[netip.Addr]bool{
				testAddr(2): true, testAddr(9): true,
			}}
			c := newTestClient(t, lc, dialer)

			conn, err := c.Dial(context.Background(), tc.peer)
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				assert.Empty(t, dialer.calls())
				return
			}
			require.NoError(t, err)
			_ = conn.Close()
			assert.Equal(t, []string{tc.want}, dialer.calls())
		})
	}

	t.Run("a machine that joined after the map was read", func(t *testing.T) {
		f, lc := newFakeLocalAPI(t, client, testNode(1, "laptop", alice), testNode(2, "desktop", alice))
		dialer := &stubDialer{serving: map[netip.Addr]bool{testAddr(2): true, testAddr(4): true}}
		c := newTestClient(t, lc, dialer)
		c.snaps.ttl = time.Hour
		conn, err := c.Dial(context.Background(), "desktop")
		require.NoError(t, err)
		_ = conn.Close()

		f.set(func(f *fakeLocalAPI) { f.peers = append(f.peers, testNode(4, "studio", alice)) })
		conn, err = c.Dial(context.Background(), "studio")
		require.NoError(t, err)
		_ = conn.Close()
		assert.Equal(t, int32(2), f.statusReads.Load())

		conn, err = c.Dial(context.Background(), "desktop")
		require.NoError(t, err)
		_ = conn.Close()
		assert.Equal(t, int32(2), f.statusReads.Load(), "a fresh map is reused")
	})

	t.Run("an attachment goes to the attachment port", func(t *testing.T) {
		_, lc := newFakeLocalAPI(t, client, testNode(1, "laptop", alice), testNode(2, "desktop", alice))
		dialer := &stubDialer{serving: map[netip.Addr]bool{testAddr(2): true}}
		c := newTestClient(t, lc, dialer)
		conn, err := c.DialAttachment(context.Background(), "desktop")
		require.NoError(t, err)
		_ = conn.Close()
		want := netip.AddrPortFrom(testAddr(2),
			uint16(runenet.AttachmentPort(runenet.DefaultPort))).String()
		assert.Equal(t, []string{want}, dialer.calls())
	})
}

// tailnetClient is a Client on m, reaching the tailnet as the
// operating system's network does on a machine running Tailscale.
func tailnetClient(m *tailnettest.Machine) *Client {
	return New(Config{LocalClient: m.LocalClient, Listen: m.Listen, Dial: m.Dial})
}

// serving reports whether something listens on the workspace port of
// addr, one of m's own addresses: tsnet refuses a second listener on
// an address.
func serving(m *tailnettest.Machine, addr netip.Addr) bool {
	lis, err := m.Server.Listen("tcp", netip.AddrPortFrom(addr, runenet.DefaultPort).String())
	if err != nil {
		return true
	}
	_ = lis.Close()
	return false
}

func TestClientListen(t *testing.T) {
	tn := tailnettest.Start(t)
	server := tn.Join(t, "server")
	caller := tn.Join(t, "caller")
	addrs := server.Addrs(t)
	require.Len(t, addrs, 2, "an IPv4 and an IPv6 address")
	callerAddrs := caller.Addrs(t)

	lis := tailnetClient(server).Listen()
	t.Cleanup(func() { _ = lis.Close() })
	accepted := make(chan net.Conn)
	go debug.CapturePanicReport(func() {
		for {
			conn, err := lis.Accept()
			if err != nil {
				close(accepted)
				return
			}
			accepted <- conn
		}
	})

	reach := func(addr netip.Addr) {
		t.Helper()
		var conn net.Conn
		var err error
		require.Eventually(t, func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			conn, err = caller.Dial(ctx, "tcp",
				netip.AddrPortFrom(addr, runenet.DefaultPort).String())
			return err == nil
		}, tailnettest.Timeout, 100*time.Millisecond, "dial %s: %v", addr, err)
		defer conn.Close()
		select {
		case got := <-accepted:
			remote, err := netip.ParseAddrPort(got.RemoteAddr().String())
			require.NoError(t, err)
			assert.Contains(t, callerAddrs, remote.Addr())
			_ = got.Close()
		case <-time.After(tailnettest.Timeout):
			t.Fatalf("the listener never accepted the connection to %s", addr)
		}
	}
	for _, addr := range addrs {
		reach(addr)
	}

	t.Run("lets go of the addresses while Tailscale is stopped", func(t *testing.T) {
		server.SetWantRunning(t, false)
		for _, addr := range addrs {
			require.Eventually(t, func() bool { return !serving(server, addr) },
				tailnettest.Timeout, 100*time.Millisecond, "still bound to %s", addr)
		}
		server.SetWantRunning(t, true)
		reach(addrs[0])
	})

	t.Run("close", func(t *testing.T) {
		require.NoError(t, lis.Close())
		_, ok := <-accepted
		assert.False(t, ok, "Accept returns once closed")
		for _, addr := range addrs {
			assert.False(t, serving(server, addr), "still bound to %s", addr)
		}
		assert.Equal(t, runenet.DefaultPort, lis.Addr().(*net.TCPAddr).Port)
	})

	t.Run("attachments", func(t *testing.T) {
		lis := tailnetClient(server).ListenAttachments()
		t.Cleanup(func() { _ = lis.Close() })
		port := uint16(runenet.AttachmentPort(runenet.DefaultPort))
		assert.Equal(t, int(port), lis.Addr().(*net.TCPAddr).Port)
		accepted := make(chan net.Conn, 1)
		go debug.CapturePanicReport(func() {
			conn, err := lis.Accept()
			if err == nil {
				accepted <- conn
			}
		})
		var conn net.Conn
		var err error
		require.Eventually(t, func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			conn, err = caller.Dial(ctx, "tcp", netip.AddrPortFrom(addrs[0], port).String())
			return err == nil
		}, tailnettest.Timeout, 100*time.Millisecond, "dial %s: %v", addrs[0], err)
		defer conn.Close()
		select {
		case got := <-accepted:
			_ = got.Close()
		case <-time.After(tailnettest.Timeout):
			t.Fatal("the attachment listener never accepted the connection")
		}
	})
}
