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
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

// ErrNotRunning is returned when the machine's Tailscale client is not
// connected to a tailnet, or cannot be reached at all.
var ErrNotRunning = errors.New("this machine is not connected to Tailscale")

// snapshotAttempts bounds how often reading the Tailscale client's state
// is tried. On macOS the first connection to the client can fail while
// it is being discovered, and succeed right after.
const snapshotAttempts = 3

const snapshotRetryDelay = 200 * time.Millisecond

// snapshotTTL bounds how stale a cached state of the tailnet may get.
// The Tailscale client announces most changes on its notification bus,
// which drops the cached state right away; this bounds the rest, such
// as a new SSH policy, and clients too old to announce changes of
// peers.
const snapshotTTL = 5 * time.Second

// notifyInitialNetMap asks the notification bus for the whole network
// map first. Clients from 1.104 on turn a subscription with it down,
// and the client library no longer names it.
const notifyInitialNetMap ipn.NotifyWatchOpt = 1 << 3

// sshPolicyOpts subscribes to the network map, the only place the
// Tailscale client hands out the tailnet's SSH policy. Older clients
// only hand the bus to an unprivileged process that asks for no private
// keys, which later ones always leave out.
const sshPolicyOpts = ipn.NotifyInitialState | notifyInitialNetMap | ipn.NotifyNoPrivateKeys

// snapshot is the Tailscale client's view of the tailnet at one moment.
type snapshot struct {
	st *ipnstate.Status
	// peers are the tailnet's other machines, sorted by ID.
	peers []*ipnstate.PeerStatus
	// id tells the reads of a [snapshots] apart, so what is read along
	// with one is not taken for another's.
	id uint64
}

// sshPolicyUnreadableError is the Tailscale client refusing to hand out
// the tailnet's SSH policy, as clients from 1.104 on do.
type sshPolicyUnreadableError struct {
	// version is the client's, as it reports it.
	version string
}

func (e *sshPolicyUnreadableError) Error() string {
	return fmt.Sprintf("the Tailscale client (%s) does not hand out the tailnet's SSH policy",
		shortVersion(e.version))
}

// snapshots caches the Tailscale client's state, which listing
// machines, dialing one and authorizing a caller all read, and which
// grows with the tailnet, and the SSH policy read along with it.
type snapshots struct {
	lc  *local.Client
	ttl time.Duration

	mu     sync.Mutex
	cached bool
	snap   snapshot
	at     time.Time
	// gen counts invalidations, so a read that was under way when the
	// state changed is not cached.
	gen   uint64
	reads uint64

	// policy is the SSH policy read along with the snapshot policyOf.
	policy   *tailcfg.SSHPolicy
	policyOf uint64
	// unreadable is the version of the Tailscale client known to refuse
	// to hand out the SSH policy, and unreadableAsOf the last snapshot
	// read by then: one that old is not asked about again either.
	unreadable     string
	unreadableAsOf uint64
	// reading is closed once the read of the SSH policy under way ends.
	reading chan struct{}
}

func newSnapshots(lc *local.Client) *snapshots {
	return &snapshots{lc: lc, ttl: snapshotTTL}
}

// get is the state as read less than ttl ago, and not invalidated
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

// fresh is the state as read now; see readSnapshot.
func (s *snapshots) fresh(ctx context.Context) (snapshot, error) {
	s.mu.Lock()
	gen := s.gen
	s.mu.Unlock()
	snap, err := readSnapshot(ctx, s.lc)
	if err != nil {
		return snapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	snap.id = s.reads
	if s.gen == gen {
		s.cached, s.snap, s.at = true, snap, time.Now()
	}
	return snap, nil
}

// invalidate makes the next get read the state again.
func (s *snapshots) invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	s.cached = false
}

// sshPolicy is the tailnet's SSH policy as the Tailscale client hands
// it out along with snap, read at most once for it. Nil means the
// policy lets no one in. It fails with a *sshPolicyUnreadableError when
// the client refuses to hand it out, and asks the client again only
// once a newer snap reports another version.
func (s *snapshots) sshPolicy(ctx context.Context, snap snapshot) (*tailcfg.SSHPolicy, error) {
	for {
		s.mu.Lock()
		if s.unreadable != "" &&
			(s.unreadable == snap.version() || snap.id <= s.unreadableAsOf) {
			s.mu.Unlock()
			return nil, &sshPolicyUnreadableError{version: s.unreadable}
		}
		if snap.id != 0 && s.policyOf == snap.id {
			pol := s.policy
			s.mu.Unlock()
			return pol, nil
		}
		// One read at a time: a client that refuses is asked once.
		if wait := s.reading; wait != nil {
			s.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		s.reading = done
		s.mu.Unlock()

		pol, err := readSSHPolicy(ctx, s.lc)
		s.mu.Lock()
		s.reading = nil
		close(done)
		var unreadable *sshPolicyUnreadableError
		switch {
		case errors.As(err, &unreadable):
			if unreadable.version == "" {
				unreadable.version = snap.version()
			}
			s.unreadable, s.unreadableAsOf = unreadable.version, s.reads
		case err == nil:
			s.unreadable = ""
			s.policy, s.policyOf = pol, snap.id
		}
		s.mu.Unlock()
		return pol, err
	}
}

// readSSHPolicy reads the tailnet's SSH policy off the network map the
// Tailscale client sends first when asked for it; see sshPolicyOpts.
func readSSHPolicy(ctx context.Context, lc *local.Client) (*tailcfg.SSHPolicy, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b, err := watchBus(ctx, lc, sshPolicyOpts)
	var refused *busRefusedError
	if errors.As(err, &refused) && refused.status == http.StatusBadRequest {
		return nil, &sshPolicyUnreadableError{version: refused.version}
	}
	if err != nil {
		return nil, err
	}
	defer b.close()
	var n struct {
		ErrMessage *string
		NetMap     *struct{ SSHPolicy *tailcfg.SSHPolicy }
	}
	if err := b.next(&n); err != nil {
		return nil, err
	}
	switch {
	case n.ErrMessage != nil:
		return nil, errors.New(*n.ErrMessage)
	case n.NetMap == nil:
		return nil, errors.New("the Tailscale client sent no network map")
	}
	return n.NetMap.SSHPolicy, nil
}

// readSnapshot reads the Tailscale client's state. It fails with
// ErrNotRunning unless the client is connected to a tailnet.
//
// The state is the client's status, which every version of the client
// hands to unprivileged local processes.
func readSnapshot(ctx context.Context, lc *local.Client) (snapshot, error) {
	var err error
	for attempt := range snapshotAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return snapshot{}, ctx.Err()
			case <-time.After(snapshotRetryDelay):
			}
		}
		var st *ipnstate.Status
		if st, err = lc.Status(ctx); err == nil {
			return newSnapshot(st)
		}
	}
	if ctx.Err() != nil {
		return snapshot{}, ctx.Err()
	}
	if op := (*net.OpError)(nil); errors.As(err, &op) && op.Op == "dial" {
		return snapshot{}, fmt.Errorf("%w: %v", ErrNotRunning, err)
	}
	return snapshot{}, fmt.Errorf("read this machine's Tailscale state: %w", err)
}

func newSnapshot(st *ipnstate.Status) (snapshot, error) {
	if st.BackendState != ipn.Running.String() || st.Self == nil {
		return snapshot{}, ErrNotRunning
	}
	peers := make([]*ipnstate.PeerStatus, 0, len(st.Peer))
	for _, p := range st.Peer {
		peers = append(peers, p)
	}
	slices.SortFunc(peers, func(a, b *ipnstate.PeerStatus) int { return cmp.Compare(a.ID, b.ID) })
	return snapshot{st: st, peers: peers}, nil
}

func (s snapshot) self() *ipnstate.PeerStatus {
	return s.st.Self
}

// version is the Tailscale client's, as it reports it.
func (s snapshot) version() string {
	return s.st.Version
}

// isSelfAddr reports whether addr is one of this machine's own tailnet
// addresses.
func (s snapshot) isSelfAddr(addr netip.Addr) bool {
	return slices.Contains(s.self().TailscaleIPs, addr)
}

func (s snapshot) login(id tailcfg.UserID) string {
	return s.st.User[id].LoginName
}

// isTagged reports whether p is a tagged machine.
func isTagged(p *ipnstate.PeerStatus) bool {
	return p.Tags != nil && p.Tags.Len() > 0
}

// shortVersion is the release a Tailscale client's long version names.
func shortVersion(long string) string {
	v, _, _ := strings.Cut(long, "-")
	return v
}
