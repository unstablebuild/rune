//go:build e2e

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

package runetest

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// allowAll lets every machine of the tailnet reach every other, which
// is the policy a tailnet starts with.
const allowAll = `"acls": [{"action": "accept", "src": ["*"], "dst": ["*:*"]}]`

// tailscaleVersions are the clients each tailscale:// suite runs Rune
// next to: the newest that hands out the network map, and the newest.
var tailscaleVersions = []TailscaleVersion{TailscaleLegacy, TailscaleModern}

// forEachTailscale runs test once for each of tailscaleVersions, in
// parallel, each on a tailnet of its own.
func forEachTailscale(t *testing.T, test func(t *testing.T, version TailscaleVersion)) {
	t.Parallel()
	for _, version := range tailscaleVersions {
		t.Run(string(version), func(t *testing.T) {
			t.Parallel()
			test(t, version)
		})
	}
}

// policyUnreadable is how a tagged machine whose Tailscale client is
// version refuses a caller when only the tailnet's SSH policy could let
// it in: clients from 1.104 on do not hand out the policy.
func policyUnreadable(version TailscaleVersion) string {
	return "This machine's Tailscale client (" + string(version) +
		") does not let Rune read the tailnet's SSH policy"
}

// bySSHPolicy is how a tagged machine running version refuses a caller
// when its SSH policy says reason.
func bySSHPolicy(version TailscaleVersion, reason string) func(OpenResult) bool {
	if !version.ServesNetMap() {
		return refused(policyUnreadable(version))
	}
	return refused(reason)
}

// workspaceFile writes a file into a workspace directory on m and
// returns the tailscale:// URI of the directory as seen from peer.
func workspaceFile(t *testing.T, m *DockerMachine, peer, content string) string {
	t.Helper()
	path := m.WriteFile(t, "work/hello.txt", content)
	return "tailscale://" + peer + filepath.Dir(path)
}

// awaitOpen opens uri from m until what it came to satisfies want: a
// change of the tailnet's policy takes a moment to reach the machines.
func awaitOpen(
	t *testing.T, m *DockerMachine, uri string, want func(OpenResult) bool,
) OpenResult {
	t.Helper()
	return awaitOpenWithin(t, m, uri, want, tailnetTimeout)
}

func awaitOpenWithin(
	t *testing.T, m *DockerMachine, uri string, want func(OpenResult) bool,
	timeout time.Duration,
) OpenResult {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := m.Open(t, uri, "hello.txt")
		if want(got) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("opening %s from %s never came to what was expected: %+v",
				uri, m.Hostname, got)
		}
		time.Sleep(2 * time.Second)
	}
}

func opened(content string) func(OpenResult) bool {
	return func(r OpenResult) bool { return r.Code == "" && r.Output == content }
}

func refused(message string) func(OpenResult) bool {
	return func(r OpenResult) bool {
		return r.Code == "PermissionDenied" && strings.Contains(r.Message, message)
	}
}

// netMapSubscriptions counts the requests in reqs asking the Tailscale
// client for the whole network map, and those it turned down.
func netMapSubscriptions(reqs []LocalAPIRequest) (asked, refused int) {
	for _, r := range reqs {
		if r.AsksForNetMap() {
			asked++
			if r.Status == 400 {
				refused++
			}
		}
	}
	return asked, refused
}

// terminalTick prints a tick every 200ms, for two minutes.
const terminalTick = "sh -c 'i=0; while [ $i -lt 600 ]; do i=$((i+1)); echo tick $i; sleep 0.2; done'"

// awaitTerminal lists the terminals of uri from m until what it lists
// of id satisfies want, and returns it. A nil want waits for id to be
// gone.
func awaitTerminal(
	t *testing.T, m *DockerMachine, uri, id string, want func(Terminal) bool,
) Terminal {
	t.Helper()
	deadline := time.Now().Add(tailnetTimeout)
	for {
		var found *Terminal
		for _, tm := range m.ListTerminals(t, uri) {
			if tm.ID == id {
				found = &tm
			}
		}
		switch {
		case want == nil && found == nil:
			return Terminal{}
		case want != nil && found != nil && want(*found):
			return *found
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal %s of %s never came to what was expected on %s: %+v",
				id, uri, m.Hostname, found)
		}
		time.Sleep(time.Second)
	}
}

func detachedAnd(liveness string) func(Terminal) bool {
	return func(tm Terminal) bool { return tm.Attachments == 0 && tm.Liveness == liveness }
}

// testTerminals opens terminals in the workspace uri from laptop, whose
// peer owns them: they outlive the tabs that opened them and the
// connection, and the peer reports what they run.
func testTerminals(t *testing.T, laptop *DockerMachine, uri string) {
	var id string
	t.Run("a terminal outlives the tab that opened it", func(t *testing.T) {
		var screen string
		id, screen = laptop.CreateTerminal(t, uri, TerminalOptions{Cmd: terminalTick, Wait: "tick 3"})
		assert.GreaterOrEqual(t, lastTick(screen), 3, "the program's output reached the tab:\n%s", screen)
		awaitTerminal(t, laptop, uri, id, detachedAnd("running"))
	})

	t.Run("it survives its machine leaving the tailnet", func(t *testing.T) {
		if id == "" {
			t.Skip("no terminal")
		}
		laptop.Reconnect(t)
		screen := laptop.AttachTerminal(t, uri, id, TerminalOptions{Wait: "tick 10"})
		assert.GreaterOrEqual(t, lastTick(screen), 10, "the program kept running:\n%s", screen)
		awaitTerminal(t, laptop, uri, id, detachedAnd("running"))
	})

	t.Run("ending it ends the program on the peer", func(t *testing.T) {
		if id == "" {
			t.Skip("no terminal")
		}
		laptop.DeleteTerminal(t, uri, id)
		awaitTerminal(t, laptop, uri, id, nil)
	})

	t.Run("a detached shell reports its job done", func(t *testing.T) {
		id, _ := laptop.CreateTerminal(t, uri, TerminalOptions{
			Line: "sleep 20; echo slept", Wait: "sleep 20",
		})
		awaitTerminal(t, laptop, uri, id, detachedAnd("running"))
		awaitTerminal(t, laptop, uri, id, detachedAnd("idle"))
		screen := laptop.AttachTerminal(t, uri, id, TerminalOptions{})
		assert.Contains(t, screen, "slept", "the output waited in the terminal")
		laptop.DeleteTerminal(t, uri, id)
	})
}

// TestTailscaleVersions checks the pinned clients are on the side of
// 1.104 the suites take them for: whether a client hands out the
// network map decides what they expect.
func TestTailscaleVersions(t *testing.T) {
	t.Parallel()
	tailnet := StartDockerTailnet(t, `{
  `+allowAll+`
}`)
	key := tailnet.Control.NewAccount(t, "alice").UserKey(t)
	for _, version := range []TailscaleVersion{
		TailscaleOldest, TailscaleLegacy, TailscaleFirstModern, TailscaleModern,
	} {
		t.Run(string(version), func(t *testing.T) {
			t.Parallel()
			m := tailnet.Join(t, "v"+strings.ReplaceAll(string(version), ".", "-"), key, version)
			code, text := m.BusProbe(t)
			if version.ServesNetMap() {
				assert.Equal(t, 200, code, text)
				assert.Equal(t, "netmap", text)
				return
			}
			assert.Equal(t, 400, code, text)
			assert.Equal(t, "the NotifyInitialNetMap IPN bus subscription bit is no longer "+
				"supported; seed from NotifyInitialStatus instead", text)
		})
	}
}

// TestTailscaleUsersMachines runs Rune next to the real Tailscale
// client on machines owned by users, as the desktop app does. On
// clients from 1.104 on, opening a workspace used to fail with "this
// machine is not connected to Tailscale" (#250).
func TestTailscaleUsersMachines(t *testing.T) {
	forEachTailscale(t, func(t *testing.T, version TailscaleVersion) {
		tailnet := StartDockerTailnet(t, `{
  "tagOwners": {"tag:ci": ["alice@"]},
  `+allowAll+`
}`)
		alice := tailnet.Control.NewAccount(t, "alice")
		bob := tailnet.Control.NewAccount(t, "bob")
		laptop := tailnet.Join(t, "laptop", alice.UserKey(t), version)
		desktop := tailnet.Join(t, "desktop", alice.UserKey(t), version)
		bobs := tailnet.Join(t, "bobs-laptop", bob.UserKey(t), version)
		ci := tailnet.Join(t, "ci", alice.TagKey(t, "tag:ci"), version)
		desktop.Serve(t)
		bobs.Serve(t)
		uri := workspaceFile(t, desktop, "desktop", "served by desktop\n")

		t.Run("the user's other machine opens a workspace", func(t *testing.T) {
			awaitOpen(t, laptop, uri, opened("served by desktop\n"))
		})

		t.Run("completion offers the machines that would let the user in", func(t *testing.T) {
			// Bob's laptop serves too, but would never let alice in.
			assert.Equal(t, []string{"desktop"}, laptop.Peers(t))
		})

		t.Run("opening, completing and serving read no network map", func(t *testing.T) {
			for _, cmd := range []string{"open", "peers"} {
				reqs := laptop.LocalAPIRequests(cmd)
				require.NotEmpty(t, reqs, "%s made no request", cmd)
				asked, _ := netMapSubscriptions(reqs)
				assert.Zero(t, asked, "%s asked for the network map: %+v", cmd, reqs)
			}
			asked, _ := netMapSubscriptions(desktop.LocalAPIRequests("serve"))
			assert.Zero(t, asked, "serving its owner's machines needs no SSH policy")
		})

		t.Run("another user's machine is refused", func(t *testing.T) {
			got := bobs.Open(t, uri, "hello.txt")
			assert.True(t, refused("belongs to bob")(got), "%+v", got)
		})

		t.Run("a tagged machine is refused", func(t *testing.T) {
			got := ci.Open(t, uri, "hello.txt")
			assert.True(t, refused("is a tagged machine")(got), "%+v", got)
		})

		t.Run("the machine's own address is refused", func(t *testing.T) {
			self := strings.Replace(uri, "//desktop/", "//"+desktop.Addr.String()+"/", 1)
			got := desktop.Open(t, self, "hello.txt")
			assert.True(t, refused("own tailnet address")(got), "%+v", got)
		})

		t.Run("keeps serving across a reconnect", func(t *testing.T) {
			desktop.Reconnect(t)
			awaitOpen(t, laptop, uri, opened("served by desktop\n"))
		})

		t.Run("a machine whose Tailscale is stopped is not connected", func(t *testing.T) {
			laptop.Down(t)
			got := laptop.Open(t, uri, "hello.txt")
			assert.Contains(t, got.Message, "this machine is not connected to Tailscale", "%+v", got)
			laptop.Up(t)
			awaitOpen(t, laptop, uri, opened("served by desktop\n"))
		})

		t.Run("a name the tailnet does not know", func(t *testing.T) {
			got := laptop.Open(t, "tailscale://nope/home", "hello.txt")
			require.NotEmpty(t, got.Code, "%+v", got)
			assert.Contains(t, got.Message, "not found")
		})

		t.Run("terminals", func(t *testing.T) { testTerminals(t, laptop, uri) })
	})
}

// TestTailscaleTaggedServer runs Rune next to the real Tailscale client
// on a tagged machine, which only the tailnet's policy lets anyone
// into, and changes the policy under it. Only clients before 1.104 hand
// out the SSH policy, so only there do SSH rules let anyone in.
func TestTailscaleTaggedServer(t *testing.T) {
	forEachTailscale(t, func(t *testing.T, version TailscaleVersion) {
		const tagOwners = `"tagOwners": {"tag:server": ["alice@"]}`
		tailnet := StartDockerTailnet(t, `{
  `+tagOwners+`,
  `+allowAll+`
}`)
		alice := tailnet.Control.NewAccount(t, "alice")
		bob := tailnet.Control.NewAccount(t, "bob")
		server := tailnet.Join(t, "server", alice.TagKey(t, "tag:server"), version)
		laptop := tailnet.Join(t, "laptop", alice.UserKey(t), version)
		bobs := tailnet.Join(t, "bobs-laptop", bob.UserKey(t), version)
		server.Serve(t)
		uri := workspaceFile(t, server, "server", "served by server\n")

		t.Run("without a rule no one gets in", func(t *testing.T) {
			awaitOpen(t, laptop, uri, bySSHPolicy(version, "may not open workspaces here"))
		})

		t.Run("an SSH accept rule lets its users in as the user Rune runs as", func(t *testing.T) {
			tailnet.Control.SetPolicy(t, `{
  `+tagOwners+`,
  `+allowAll+`,
  "ssh": [{"action": "accept", "src": ["alice@"], "dst": ["tag:server"], "users": ["`+runeUser+`"]}]
}`)
			if version.ServesNetMap() {
				awaitOpen(t, laptop, uri, opened("served by server\n"))
			} else {
				// Give the rule the time to reach the server, had it any
				// effect.
				time.Sleep(5 * time.Second)
				got := laptop.Open(t, uri, "hello.txt")
				assert.True(t, refused(policyUnreadable(version))(got), "%+v", got)
			}
			got := bobs.Open(t, uri, "hello.txt")
			assert.True(t, bySSHPolicy(version, "may not open workspaces here")(got), "%+v", got)
		})

		t.Run("an SSH check rule lets no one in", func(t *testing.T) {
			tailnet.Control.SetPolicy(t, `{
  `+tagOwners+`,
  `+allowAll+`,
  "ssh": [{"action": "check", "src": ["alice@"], "dst": ["tag:server"], "users": ["`+runeUser+`"]}]
}`)
			awaitOpen(t, laptop, uri, bySSHPolicy(version, "is a check rule"))
		})

		t.Run("a grant of the workspace capability lets its machines in", func(t *testing.T) {
			tailnet.Control.SetPolicy(t, `{
  `+tagOwners+`,
  "grants": [
    {"src": ["*"], "dst": ["*"], "ip": ["*"]},
    {"src": ["alice@"], "dst": ["tag:server"], "app": {"rune.build/cap/workspace": [{}]}}
  ],
  "ssh": [{"action": "check", "src": ["alice@"], "dst": ["tag:server"], "users": ["`+runeUser+`"]}]
}`)
			awaitOpen(t, laptop, uri, opened("served by server\n"))
			got := bobs.Open(t, uri, "hello.txt")
			assert.True(t, bySSHPolicy(version, "may not open workspaces here")(got), "%+v", got)
		})

		t.Run("the SSH policy is asked of a client that refuses it once", func(t *testing.T) {
			asked, refusedSubs := netMapSubscriptions(server.LocalAPIRequests("serve"))
			if version.ServesNetMap() {
				assert.NotZero(t, asked)
				assert.Zero(t, refusedSubs)
			} else {
				assert.Equal(t, 1, refusedSubs)
			}
		})
	})
}

// TestTailscaleMixedVersions runs machines on both sides of 1.104 on
// one tailnet: whether an SSH rule lets a caller in depends on the
// client of the machine it opens a workspace on, not on its own.
func TestTailscaleMixedVersions(t *testing.T) {
	t.Parallel()
	const tagOwners = `"tagOwners": {"tag:server": ["alice@"]}`
	const sshRule = `"ssh": [{"action": "accept", "src": ["alice@"], "dst": ["tag:server"], ` +
		`"users": ["` + runeUser + `"]}]`
	tailnet := StartDockerTailnet(t, `{
  `+tagOwners+`,
  `+allowAll+`,
  `+sshRule+`
}`)
	alice := tailnet.Control.NewAccount(t, "alice")
	legacyServer := tailnet.Join(t, "legacy-server", alice.TagKey(t, "tag:server"), TailscaleLegacy)
	modernServer := tailnet.Join(t, "modern-server", alice.TagKey(t, "tag:server"), TailscaleFirstModern)
	legacyLaptop := tailnet.Join(t, "legacy-laptop", alice.UserKey(t), TailscaleLegacy)
	modernLaptop := tailnet.Join(t, "modern-laptop", alice.UserKey(t), TailscaleFirstModern)
	for _, m := range []*DockerMachine{legacyServer, modernServer, legacyLaptop, modernLaptop} {
		m.Serve(t)
	}
	legacyServerURI := workspaceFile(t, legacyServer, "legacy-server", "served by legacy-server\n")
	modernServerURI := workspaceFile(t, modernServer, "modern-server", "served by modern-server\n")

	t.Run("an SSH rule lets a newer client into an older one", func(t *testing.T) {
		awaitOpen(t, modernLaptop, legacyServerURI, opened("served by legacy-server\n"))
	})

	t.Run("an SSH rule lets no one into a newer client", func(t *testing.T) {
		awaitOpen(t, legacyLaptop, modernServerURI, refused(policyUnreadable(TailscaleFirstModern)))
	})

	t.Run("a user's machines open each other's workspaces", func(t *testing.T) {
		awaitOpen(t, legacyLaptop,
			workspaceFile(t, modernLaptop, "modern-laptop", "served by modern-laptop\n"),
			opened("served by modern-laptop\n"))
		awaitOpen(t, modernLaptop,
			workspaceFile(t, legacyLaptop, "legacy-laptop", "served by legacy-laptop\n"),
			opened("served by legacy-laptop\n"))
	})

	t.Run("a grant lets an older client into a newer one", func(t *testing.T) {
		tailnet.Control.SetPolicy(t, `{
  `+tagOwners+`,
  "grants": [
    {"src": ["*"], "dst": ["*"], "ip": ["*"]},
    {"src": ["alice@"], "dst": ["tag:server"], "app": {"rune.build/cap/workspace": [{}]}}
  ],
  `+sshRule+`
}`)
		awaitOpen(t, legacyLaptop, modernServerURI, opened("served by modern-server\n"))
	})
}

// TestTailscaleClientUpgrade updates the Tailscale client of a tagged
// machine under a running Rune, from a version that hands out the SSH
// policy to one that does not, as an automatic update does.
func TestTailscaleClientUpgrade(t *testing.T) {
	t.Parallel()
	const tagOwners = `"tagOwners": {"tag:server": ["alice@"]}`
	const sshRule = `"ssh": [{"action": "accept", "src": ["alice@"], "dst": ["tag:server"], ` +
		`"users": ["` + runeUser + `"]}]`
	tailnet := StartDockerTailnet(t, `{
  `+tagOwners+`,
  `+allowAll+`,
  `+sshRule+`
}`)
	alice := tailnet.Control.NewAccount(t, "alice")
	server := tailnet.Join(t, "server", alice.TagKey(t, "tag:server"), TailscaleLegacy)
	laptop := tailnet.Join(t, "laptop", alice.UserKey(t), TailscaleFirstModern)
	server.Serve(t)
	uri := workspaceFile(t, server, "server", "served by server\n")
	awaitOpen(t, laptop, uri, opened("served by server\n"))

	upgraded := len(server.LocalAPIRequests("serve"))
	server.UpgradeTailscale(t, TailscaleFirstModern)

	t.Run("the SSH rule stops letting anyone in", func(t *testing.T) {
		// The decision about the laptop was made at most decisionTTL
		// (10s) ago, and is made again from what the updated client
		// says.
		awaitOpenWithin(t, laptop, uri, refused(policyUnreadable(TailscaleFirstModern)), 30*time.Second)
		for range 3 {
			got := laptop.Open(t, uri, "hello.txt")
			assert.True(t, refused(policyUnreadable(TailscaleFirstModern))(got),
				"a policy read before the update let the laptop in: %+v", got)
		}
	})

	t.Run("the updated client is asked for the SSH policy once", func(t *testing.T) {
		_, refusedSubs := netMapSubscriptions(server.LocalAPIRequests("serve")[upgraded:])
		assert.Equal(t, 1, refusedSubs)
	})

	t.Run("a grant lets the laptop in again", func(t *testing.T) {
		tailnet.Control.SetPolicy(t, `{
  `+tagOwners+`,
  "grants": [
    {"src": ["*"], "dst": ["*"], "ip": ["*"]},
    {"src": ["alice@"], "dst": ["tag:server"], "app": {"rune.build/cap/workspace": [{}]}}
  ],
  `+sshRule+`
}`)
		awaitOpen(t, laptop, uri, opened("served by server\n"))
	})
}

// TestTailscaleOldest runs Rune next to the oldest Tailscale client it
// supports.
func TestTailscaleOldest(t *testing.T) {
	t.Parallel()
	const tagOwners = `"tagOwners": {"tag:server": ["alice@"]}`
	tailnet := StartDockerTailnet(t, `{
  `+tagOwners+`,
  `+allowAll+`,
  "ssh": [{"action": "accept", "src": ["alice@"], "dst": ["tag:server"], "users": ["`+runeUser+`"]}]
}`)
	alice := tailnet.Control.NewAccount(t, "alice")
	laptop := tailnet.Join(t, "laptop", alice.UserKey(t), TailscaleOldest)
	desktop := tailnet.Join(t, "desktop", alice.UserKey(t), TailscaleOldest)
	server := tailnet.Join(t, "server", alice.TagKey(t, "tag:server"), TailscaleOldest)
	desktop.Serve(t)
	server.Serve(t)

	t.Run("the user's other machine opens a workspace", func(t *testing.T) {
		uri := workspaceFile(t, desktop, "desktop", "served by desktop\n")
		awaitOpen(t, laptop, uri, opened("served by desktop\n"))
	})

	t.Run("an SSH accept rule lets its users into a tagged machine", func(t *testing.T) {
		uri := workspaceFile(t, server, "server", "served by server\n")
		awaitOpen(t, laptop, uri, opened("served by server\n"))
	})

	t.Run("completion offers both", func(t *testing.T) {
		assert.Equal(t, []string{"desktop", "server"}, laptop.Peers(t))
	})
}

// TestTailscaleHeadless runs Rune as `rune --headless --control-url`
// does, on a machine without a Tailscale client: Rune joins the tailnet
// as a machine of its own, signed in by URL.
func TestTailscaleHeadless(t *testing.T) {
	t.Parallel()
	tailnet := StartDockerTailnet(t, `{
  `+allowAll+`
}`)
	alice := tailnet.Control.NewAccount(t, "alice")
	bob := tailnet.Control.NewAccount(t, "bob")
	builder := tailnet.JoinHeadless(t, "builder", alice)
	// The built-in node links Tailscale 1.102, which a 1.106 client does
	// not reach on the harness's tailnet.
	laptop := tailnet.Join(t, "laptop", alice.UserKey(t), TailscaleLegacy)
	bobs := tailnet.Join(t, "bobs-laptop", bob.UserKey(t), TailscaleLegacy)
	uri := workspaceFile(t, builder, "builder", "served by builder\n")

	t.Run("the user who signed it in opens a workspace", func(t *testing.T) {
		awaitOpen(t, laptop, uri, opened("served by builder\n"))
	})

	t.Run("completion offers it", func(t *testing.T) {
		assert.Contains(t, laptop.Peers(t), "builder")
	})

	t.Run("another user is refused", func(t *testing.T) {
		got := bobs.Open(t, uri, "hello.txt")
		assert.True(t, refused("belongs to bob")(got), "%+v", got)
	})

	t.Run("terminals", func(t *testing.T) { testTerminals(t, laptop, uri) })
}
