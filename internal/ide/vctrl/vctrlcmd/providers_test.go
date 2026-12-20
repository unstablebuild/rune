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

package vctrlcmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDomainNameProviderResolver(t *testing.T) {
	tsuite := []struct {
		name      string
		domain    string
		mustError bool
		expect    weblinkBuilder
	}{
		{
			name:      "unknown",
			domain:    "an.example.com",
			mustError: true,
		},
		{
			name:   "unstable build gitea",
			domain: "git.unstable.build",
			expect: gitea{},
		},
		{
			name:   "github.com",
			domain: "github.com",
			expect: github{},
		},
		{
			name:   "gitlab.com",
			domain: "gitlab.com",
			expect: gitlab{},
		},
		{
			name:   "self-hosted gitlab",
			domain: "gitlab.gnome.org",
			expect: gitlab{},
		},
		{
			name:   "bitbucket.org",
			domain: "bitbucket.org",
			expect: bitbucket{},
		},
	}

	for _, tcase := range tsuite {
		t.Run(tcase.name, func(t *testing.T) {
			resolver := stringsContainsResolver{}
			result, err := resolver.resolveByRemoteDomain(tcase.domain)
			if tcase.mustError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, tcase.expect, result)
		})
	}
}

func TestCompareURL(t *testing.T) {
	tests := []struct {
		name    string
		remote  string
		base    string
		head    string
		want    string
		wantErr bool
	}{
		{
			name:   "github over ssh",
			remote: "git@github.com:unstablebuild/rune.git",
			base:   "main", head: "feature/diffview",
			want: "https://github.com/unstablebuild/rune/compare/main...feature/diffview",
		},
		{
			name:   "gitlab over https",
			remote: "https://gitlab.com/gnachman/iterm2.git",
			base:   "v1.0", head: "master",
			want: "https://gitlab.com/gnachman/iterm2/-/compare/v1.0...master",
		},
		{
			name:   "bitbucket names head first",
			remote: "git@bitbucket.org:ftrack/ftrack-connect.git",
			base:   "main", head: "topic",
			want: "https://bitbucket.org/ftrack/ftrack-connect/branches/compare/topic%0Dmain#diff",
		},
		{
			name:   "gitea",
			remote: "git@git.unstable.build:unstablebuild/rune.git",
			base:   "0a1b2c", head: "main",
			want: "https://git.unstable.build/unstablebuild/rune/compare/0a1b2c...main",
		},
		{
			name:   "revisions are escaped",
			remote: "git@github.com:o/r.git",
			base:   "a#b", head: "c?d",
			want: "https://github.com/o/r/compare/a%23b...c%3Fd",
		},
		{name: "unknown host", remote: "git@example.com:o/r.git", base: "a", head: "b", wantErr: true},
		{name: "not a remote", remote: "/tmp/repo", base: "a", head: "b", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CompareURL(tc.remote, tc.base, tc.head)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseRemote(t *testing.T) {
	tests := []struct {
		name    string
		remote  string
		want    Remote
		wantErr bool
	}{
		{
			name:   "github over ssh",
			remote: "git@github.com:unstablebuild/rune.git",
			want:   Remote{Provider: ProviderGitHub, Host: "github.com", Owner: "unstablebuild", Repo: "rune"},
		},
		{
			name:   "github enterprise over https",
			remote: "https://github.example.com/acme/api",
			want:   Remote{Provider: ProviderGitHub, Host: "github.example.com", Owner: "acme", Repo: "api"},
		},
		{
			name:   "gitlab",
			remote: "https://gitlab.com/gnachman/iterm2.git",
			want:   Remote{Provider: ProviderGitLab, Host: "gitlab.com", Owner: "gnachman", Repo: "iterm2"},
		},
		{
			name:   "an unknown host",
			remote: "git@example.com:o/r.git",
			want:   Remote{Provider: ProviderUnknown, Host: "example.com", Owner: "o", Repo: "r"},
		},
		{
			name:   "nested groups",
			remote: "git@gitlab.com:a/b/c.git",
			want:   Remote{Provider: ProviderGitLab, Host: "gitlab.com", Owner: "a/b", Repo: "c"},
		},
		{
			name:   "ssh with a port",
			remote: "ssh://git@GitHub.com:22/acme/widget.js.git",
			want:   Remote{Provider: ProviderGitHub, Host: "github.com", Owner: "acme", Repo: "widget.js"},
		},
		{
			name:   "http with a trailing slash",
			remote: "http://gitlab.example.com/g/p/",
			want:   Remote{Provider: ProviderGitLab, Host: "gitlab.example.com", Owner: "g", Repo: "p"},
		},
		{name: "not a remote", remote: "/tmp/repo", wantErr: true},
		{name: "a file URL", remote: "file:///tmp/repo.git", wantErr: true},
		{name: "no owner", remote: "https://github.com/rune", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseRemote(tc.remote)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.want.Owner+"/"+tc.want.Repo, got.Slug())
		})
	}
}

func TestBuildWeblink(t *testing.T) {
	tsuite := []struct {
		name      string
		provider  weblinkBuilder
		parts     remoteURLParts
		mustError bool
		expect    string
	}{
		{
			name:     "unstable build gitea",
			provider: gitea{},
			parts: remoteURLParts{
				domain: "git.unstable.build",
				owner:  "unstablebuild",
				repo:   "gitproj6",
				commit: "5367f818c4e7092a224ae0f32da1b7bab8843cc0",
				file:   "recipes/guasacaca.md",
				line:   33,
			},
			expect: "https://git.unstable.build/unstablebuild/gitproj6" +
				"/src/commit/5367f818c4e7092a224ae0f32da1b7bab8843cc0/recipes/guasacaca.md#L33",
		},
		{
			name:     "github.com",
			provider: github{},
			parts: remoteURLParts{
				domain: "github.com",
				owner:  "avelino",
				repo:   "awesome-go",
				commit: "dcc5e1896883e22fa6b19039d6a67ba72fd07c6c",
				file:   "pkg/slug/generator_test.go",
				line:   12,
			},
			expect: "https://github.com/avelino/awesome-go" +
				"/blob/dcc5e1896883e22fa6b19039d6a67ba72fd07c6c/pkg/slug/generator_test.go#L12",
		},
		{
			name:     "gitlab.com",
			provider: gitlab{},
			parts: remoteURLParts{
				domain: "gitlab.com",
				owner:  "gnachman",
				repo:   "iterm2",
				commit: "d74c190a7faac3bbaab647f5f8a4551ea6c92471",
				file:   "api/library/python/iterm2/gen_profile.py",
				line:   6,
			},
			expect: "https://gitlab.com/gnachman/iterm2" +
				"/-/blob/d74c190a7faac3bbaab647f5f8a4551ea6c92471/api/library/python/iterm2/gen_profile.py#L6",
		},
		{
			name:     "self-hosted gitlab",
			provider: gitlab{},
			parts: remoteURLParts{
				domain: "gitlab.gnome.org",
				owner:  "GNOME",
				repo:   "gnome-shell",
				commit: "e997a0a7249b449828ae375d727dd23e7f5af54d",
				file:   "src/main.c",
				line:   89,
			},
			expect: "https://gitlab.gnome.org/GNOME/gnome-shell" +
				"/-/blob/e997a0a7249b449828ae375d727dd23e7f5af54d/src/main.c#L89",
		},
		{
			name:     "bitbucket.org",
			provider: bitbucket{},
			parts: remoteURLParts{
				domain: "bitbucket.org",
				owner:  "ftrack",
				repo:   "ftrack-connect",
				commit: "202c5acd169096b6cbbbdc9218dcd2f6fc4def91",
				file:   "ftrack_connect/usage.py",
				line:   12,
			},
			expect: "https://bitbucket.org/ftrack/ftrack-connect" +
				"/src/202c5acd169096b6cbbbdc9218dcd2f6fc4def91/source/ftrack_connect/usage.py#lines-12",
		},
	}

	for _, tcase := range tsuite {
		t.Run(tcase.name, func(t *testing.T) {

			result, err := tcase.provider.buildWeblink(tcase.parts)

			if tcase.mustError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, tcase.expect, result)
		})
	}
}
