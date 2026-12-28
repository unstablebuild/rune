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

package fakegit

// PullFixture is a repository on a code host with the commits and pull
// requests of testgit.PullFixture:
//   - main is at Main, a commit after Base;
//   - refs/pull/12/head, and refs/merge-requests/7/head, are at Head, a
//     commit off Base that changes alpha.txt and adds feature.txt;
//   - refs/pull/13/head is at Collide, a commit off Main that adds
//     collide.txt;
//   - refs/pull/14/head is at ForkHead, a commit off Main that is also
//     the branch topic of the fork.
type PullFixture struct {
	*Git
	// URL is the address of the repository, and ForkURL of its fork.
	// Nothing listens at either.
	URL, ForkURL                        string
	Base, Main, Head, Collide, ForkHead string
}

// NewPullFixture returns a PullFixture in a Git of its own.
func NewPullFixture() *PullFixture {
	f := &PullFixture{
		Git: New(), URL: "http://127.0.0.1/acme/widget.git", ForkURL: "http://127.0.0.1/mallory/widget.git",
	}
	f.Base = f.Commit("", map[string]string{"README.md": "# widget\n", "alpha.txt": "a1\na2\na3\n"})
	f.Main = f.Commit(f.Base, map[string]string{"beta.txt": "b1\n"})
	f.Head = f.Commit(f.Base, map[string]string{"alpha.txt": "a1\nA2\na3\n", "feature.txt": "f1\n"})
	f.Collide = f.Commit(f.Main, map[string]string{"collide.txt": "from the pull request\n"})
	f.ForkHead = f.Commit(f.Main, map[string]string{"fork.txt": "from the fork\n"})
	for ref, commit := range map[string]string{
		"refs/heads/main": f.Main, "refs/pull/12/head": f.Head, "refs/merge-requests/7/head": f.Head,
		"refs/pull/13/head": f.Collide, "refs/pull/14/head": f.ForkHead,
	} {
		f.Serve(f.URL, ref, commit)
	}
	f.Serve(f.ForkURL, "refs/heads/main", f.Main)
	f.Serve(f.ForkURL, "refs/heads/topic", f.ForkHead)
	return f
}
