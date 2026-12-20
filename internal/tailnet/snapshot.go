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
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/blue/logging"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/netmap"
)

// ErrNotRunning is returned when the machine's Tailscale client is not
// connected to a tailnet, or cannot be reached at all.
var ErrNotRunning = errors.New("this machine is not connected to Tailscale")

// snapshotAttempts bounds how often reading the Tailscale client's state
// is tried. On macOS the first connection to the client can fail while
// it is being discovered, and succeed right after.
const snapshotAttempts = 3

const snapshotRetryDelay = 200 * time.Millisecond

// snapshotTTL bounds how stale a cached network map may get. The
// Tailscale client announces most changes on its notification bus,
// which drops the cached map right away; this bounds the rest, such as
// a new SSH policy, and clients too old to announce changes of peers.
const snapshotTTL = 5 * time.Second

// snapshot is the Tailscale client's view of the tailnet at one moment.
type snapshot struct {
	nm *netmap.NetworkMap
	// noSSHPolicy is whether the Tailscale client withholds the
	// tailnet's SSH policy, rather than the tailnet having none.
	noSSHPolicy bool
}

// snapshots caches the Tailscale client's network map, which listing
// machines, dialing one and authorizing a caller all read, and which
// grows with the tailnet.
type snapshots struct {
	lc  *local.Client
	ttl time.Duration
	// noNetMap is set once the Tailscale client refused to hand out its
	// network map, so it is read from the client's status from then on.
	noNetMap atomic.Bool

	mu     sync.Mutex
	cached bool
	snap   snapshot
	at     time.Time
	// gen counts invalidations, so a read that was under way when the
	// map changed is not cached.
	gen uint64
}

func newSnapshots(lc *local.Client) *snapshots {
	return &snapshots{lc: lc, ttl: snapshotTTL}
}

// get is the network map as read less than ttl ago, and not invalidated
// since, or as read now; see readSnapshot.
func (s *snapshots) get(ctx context.Context) (snapshot, error) {
	s.mu.Lock()
	if s.cached && time.Since(s.at) < s.ttl {
		snap := s.snap
		s.mu.Unlock()
		return snap, nil
	}
	s.mu.Unlock()
	return s.fresh(ctx)
}

// fresh is the network map as read now; see readSnapshot.
func (s *snapshots) fresh(ctx context.Context) (snapshot, error) {
	s.mu.Lock()
	gen := s.gen
	s.mu.Unlock()
	snap, err := s.read(ctx)
	if err != nil {
		return snapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen == gen {
		s.cached, s.snap, s.at = true, snap, time.Now()
	}
	return snap, nil
}

// invalidate makes the next get read the network map again.
func (s *snapshots) invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	s.cached = false
}

// read reads the Tailscale client's network map. It fails with
// ErrNotRunning unless the client is connected to a tailnet.
//
// The map comes from the client's notification bus, which every
// version of the client hands to unprivileged local processes, rather
// than from a dedicated endpoint that older clients lack. Tailscale
// 1.104 and later no longer send it there, so on those the map is
// rebuilt from the client's status, which lacks the tailnet's SSH
// policy and which machines run Rune's own node.
func (s *snapshots) read(ctx context.Context) (snapshot, error) {
	var err error
	for attempt := range snapshotAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return snapshot{}, ctx.Err()
			case <-time.After(snapshotRetryDelay):
			}
		}
		var snap snapshot
		var running bool
		snap, running, err = s.readOnce(ctx)
		if err == nil && !running {
			return snapshot{}, ErrNotRunning
		}
		if err == nil {
			return snap, nil
		}
	}
	if ctx.Err() != nil {
		return snapshot{}, ctx.Err()
	}
	return snapshot{}, fmt.Errorf("%w: %v", ErrNotRunning, err)
}

func (s *snapshots) readOnce(ctx context.Context) (snap snapshot, running bool, err error) {
	if !s.noNetMap.Load() {
		snap, running, err = readNetMap(ctx, s.lc)
		if !rejectsNetMap(err) {
			return snap, running, err
		}
		if !s.noNetMap.Swap(true) {
			log.WithField(logging.KeyClass, "tailnet").Infof(
				"the Tailscale client no longer hands out its network map (%v): "+
					"reading its status instead, without the tailnet's SSH policy", err)
		}
	}
	return readStatus(ctx, s.lc)
}

// rejectsNetMap reports whether err is the Tailscale client turning
// down the request for its network map, as 1.104 and later do. The
// LocalAPI client keeps only the status line of the response, and a
// client that cannot be reached fails otherwise.
func rejectsNetMap(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), strconv.Itoa(http.StatusBadRequest)+" ")
}

func readNetMap(
	ctx context.Context, lc *local.Client,
) (snap snapshot, running bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState|ipn.NotifyInitialNetMap)
	if err != nil {
		return snapshot{}, false, err
	}
	defer w.Close()
	n, err := w.Next()
	if err != nil {
		return snapshot{}, false, err
	}
	if n.ErrMessage != nil {
		return snapshot{}, false, errors.New(*n.ErrMessage)
	}
	running = n.State != nil && *n.State == ipn.Running
	if !running || n.NetMap == nil || !n.NetMap.SelfNode.Valid() {
		return snapshot{}, false, nil
	}
	return snapshot{nm: n.NetMap}, true, nil
}

// readStatus rebuilds the parts of the network map Rune reads from the
// Tailscale client's status.
func readStatus(
	ctx context.Context, lc *local.Client,
) (snap snapshot, running bool, err error) {
	st, err := lc.Status(ctx)
	if err != nil {
		return snapshot{}, false, err
	}
	if st.BackendState != ipn.Running.String() || st.Self == nil {
		return snapshot{}, false, nil
	}
	nm := &netmap.NetworkMap{
		SelfNode:     nodeOf(st.Self).View(),
		UserProfiles: make(map[tailcfg.UserID]tailcfg.UserProfileView, len(st.User)),
	}
	for _, p := range st.Peer {
		nm.Peers = append(nm.Peers, nodeOf(p).View())
	}
	slices.SortFunc(nm.Peers, func(a, b tailcfg.NodeView) int {
		return cmp.Compare(a.ID(), b.ID())
	})
	for id, u := range st.User {
		nm.UserProfiles[id] = u.View()
	}
	return snapshot{nm: nm, noSSHPolicy: true}, true, nil
}

func nodeOf(p *ipnstate.PeerStatus) *tailcfg.Node {
	online := p.Online
	n := &tailcfg.Node{
		ID:       p.NodeID,
		StableID: p.ID,
		Name:     p.DNSName,
		User:     p.UserID,
		Online:   &online,
		Hostinfo: (&tailcfg.Hostinfo{Hostname: p.HostName, OS: p.OS}).View(),
	}
	if p.Tags != nil {
		n.Tags = p.Tags.AsSlice()
	}
	for _, addr := range p.TailscaleIPs {
		n.Addresses = append(n.Addresses, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return n
}

func (s snapshot) self() tailcfg.NodeView {
	return s.nm.SelfNode
}

// isSelfAddr reports whether addr is one of this machine's own tailnet
// addresses.
func (s snapshot) isSelfAddr(addr netip.Addr) bool {
	for _, p := range s.self().Addresses().All() {
		if p.Addr() == addr {
			return true
		}
	}
	return false
}

func (s snapshot) login(id tailcfg.UserID) string {
	if p, ok := s.nm.UserProfiles[id]; ok {
		return p.LoginName()
	}
	return ""
}
