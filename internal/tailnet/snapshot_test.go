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
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
)

func TestSnapshots(t *testing.T) { forEachClient(t, testSnapshots) }

func testSnapshots(t *testing.T, client fakeClient) {
	f, lc := newFakeLocalAPI(t, client, testNode(1, "laptop", alice))
	s := newSnapshots(lc)
	ctx := context.Background()
	get := func() {
		t.Helper()
		_, err := s.get(ctx)
		require.NoError(t, err)
	}

	get()
	get()
	assert.Equal(t, int32(1), f.statusReads.Load(), "read once while fresh")
	s.invalidate()
	get()
	assert.Equal(t, int32(2), f.statusReads.Load(), "read again once invalidated")
	s.ttl = 0
	get()
	assert.Equal(t, int32(3), f.statusReads.Load(), "read again once stale")

	s.ttl = time.Hour
	_, err := s.fresh(ctx)
	require.NoError(t, err)
	get()
	assert.Equal(t, int32(4), f.statusReads.Load(), "a fresh read is cached")

	f.set(func(f *fakeLocalAPI) { f.state = ipn.Stopped })
	s.invalidate()
	_, err = s.get(ctx)
	require.ErrorIs(t, err, ErrNotRunning)
	f.set(func(f *fakeLocalAPI) { f.state = ipn.Running })
	get()
	assert.Equal(t, int32(6), f.statusReads.Load(), "a failure is not cached")
	assert.Zero(t, f.netMapSubs.Load(), "the state is read without the network map")
}

func TestReadSnapshot(t *testing.T) {
	laptop := testNode(1, "laptop", alice)
	cases := []struct {
		name   string
		update func(f *fakeLocalAPI)
		// noClient is whether no Tailscale client runs at all.
		noClient   bool
		notRunning bool
		wantMsg    string
	}{
		{name: "no Tailscale client", noClient: true, notRunning: true},
		{name: "stopped", update: func(f *fakeLocalAPI) { f.state = ipn.Stopped },
			notRunning: true},
		{name: "signed out", update: func(f *fakeLocalAPI) { f.state = ipn.NeedsLogin },
			notRunning: true},
		{name: "running without this machine", update: func(f *fakeLocalAPI) { f.noSelf = true },
			notRunning: true},
		{name: "access denied", update: func(f *fakeLocalAPI) { f.statusErr = http.StatusForbidden },
			wantMsg: "read this machine's Tailscale state: Access denied: status failed"},
		{name: "a failing client", update: func(f *fakeLocalAPI) { f.statusErr = http.StatusInternalServerError },
			wantMsg: "read this machine's Tailscale state: 500 Internal Server Error: status failed"},
	}
	for _, tc := range cases {
		forEachClient(t, func(t *testing.T, client fakeClient) {
			t.Run(tc.name, func(t *testing.T) {
				f, lc := newFakeLocalAPI(t, client, laptop)
				if tc.update != nil {
					f.set(tc.update)
				}
				if tc.noClient {
					lc = &local.Client{Socket: "/nonexistent/tailscaled.sock", UseSocketOnly: true}
				}
				_, err := readSnapshot(context.Background(), lc)
				require.Error(t, err)
				if tc.notRunning {
					assert.ErrorIs(t, err, ErrNotRunning)
					return
				}
				assert.NotErrorIs(t, err, ErrNotRunning)
				assert.Equal(t, tc.wantMsg, err.Error())
			})
		})
	}

	t.Run("what the client reports", func(t *testing.T) {
		forEachClient(t, func(t *testing.T, client fakeClient) {
			desktop, server := testNode(2, "desktop", alice), testNode(3, "server", 0, "tag:server")
			_, lc := newFakeLocalAPI(t, client, laptop, server, desktop)
			snap, err := readSnapshot(context.Background(), lc)
			require.NoError(t, err)
			assert.Equal(t, client.version, snap.version())
			assert.True(t, snap.isSelfAddr(testAddr(1)))
			assert.False(t, snap.isSelfAddr(testAddr(2)))
			assert.Equal(t, "alice@example.com", snap.login(alice))
			var names []string
			for _, p := range snap.peers {
				names = append(names, label(p))
			}
			assert.Equal(t, []string{"desktop", "server"}, names, "sorted by ID")
		})
	})
}
