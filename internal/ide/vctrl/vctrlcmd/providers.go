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
	"errors"
	"fmt"
	"net/url"
	"strings"
)

var _ providerResolver = stringsContainsResolver{}

type providerResolver interface {
	resolveByRemoteDomain(domainName string) (weblinkBuilder, error)
}

type weblinkBuilder interface {
	buildWeblink(parts remoteURLParts) (string, error)
	// buildCompareLink builds the page that compares revision base with
	// revision head.
	buildCompareLink(parts remoteURLParts, base, head string) (string, error)
}

type stringsContainsResolver struct{}

func (stringsContainsResolver) resolveByRemoteDomain(domainName string) (weblinkBuilder, error) {
	switch providerOf(domainName) {
	case ProviderGitHub:
		return github{}, nil
	case ProviderGitLab:
		return gitlab{}, nil
	case ProviderBitbucket:
		return bitbucket{}, nil
	case ProviderGitea:
		return gitea{}, nil
	}
	return nil, errors.New("unknown resolver")
}

// Provider is the code host a remote is on.
type Provider int

// The code hosts Rune tells apart.
const (
	ProviderUnknown Provider = iota
	ProviderGitHub
	ProviderGitLab
	ProviderBitbucket
	ProviderGitea
)

// providerOf guesses the code host of a domain from its name.
func providerOf(domain string) Provider {
	switch {
	case strings.Contains(domain, "github"):
		return ProviderGitHub
	case strings.Contains(domain, "gitlab"):
		return ProviderGitLab
	case strings.Contains(domain, "bitbucket"):
		return ProviderBitbucket
	case strings.Contains(domain, "unstable.build"):
		return ProviderGitea
	}
	return ProviderUnknown
}

// Remote is the repository a git remote URL points at.
type Remote struct {
	// Provider is guessed from Host; ProviderUnknown when its name
	// doesn't tell.
	Provider Provider
	// Host is the domain of the code host, as "github.com".
	Host        string
	Owner, Repo string
}

// Slug names the repository on its host, as "owner/repo".
func (r Remote) Slug() string {
	return r.Owner + "/" + r.Repo
}

// ParseRemote parses a git remote URL of the forms
// https://host/owner/repo.git, ssh://user@host:port/owner/repo.git and
// user@host:owner/repo.git; the .git suffix is optional. An owner of
// nested groups, as GitLab has, keeps its slashes. A local path is not
// a remote.
func ParseRemote(remoteURL string) (Remote, error) {
	raw := strings.TrimSpace(remoteURL)
	var host, p string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return Remote{}, fmt.Errorf("parse remote url: %w", err)
		}
		switch u.Scheme {
		case "https", "http", "ssh", "git", "git+ssh":
		default:
			return Remote{}, fmt.Errorf("parse remote url: not a remote: %s", remoteURL)
		}
		host, p = u.Hostname(), u.Path
	} else {
		colon := strings.Index(raw, ":")
		if colon <= 0 || strings.Contains(raw[:colon], "/") {
			return Remote{}, fmt.Errorf("parse remote url: not a remote: %s", remoteURL)
		}
		host, p = raw[:colon], raw[colon+1:]
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	i := strings.LastIndex(p, "/")
	if host == "" || i <= 0 || i == len(p)-1 {
		return Remote{}, fmt.Errorf("parse remote url: no owner and repository: %s", remoteURL)
	}
	host = strings.ToLower(host)
	return Remote{Provider: providerOf(host), Host: host, Owner: p[:i], Repo: p[i+1:]}, nil
}

// github implements weblinkBuilder by generating GitHub links
type github struct{}

func (github) buildWeblink(parts remoteURLParts) (string, error) {
	partsMap := parts.ToMap()
	weblink, err := expand("https://{domain}/{owner}/{repo}/blob/{commit}/{file}#L{line}", partsMap)
	if err != nil {
		return "", fmt.Errorf("expand: %w", err)
	}
	return weblink, nil
}

func (github) buildCompareLink(parts remoteURLParts, base, head string) (string, error) {
	return expandCompare("https://{domain}/{owner}/{repo}/compare/{base}...{head}", parts, base, head)
}

// bitbucket implements weblinkBuilder by generating Bitbucket links
type bitbucket struct{}

func (bitbucket) buildWeblink(parts remoteURLParts) (string, error) {
	partsMap := parts.ToMap()
	weblink, err := expand("https://{domain}/{owner}/{repo}/src/{commit}/source/{file}#lines-{line}", partsMap)
	if err != nil {
		return "", fmt.Errorf("expand: %w", err)
	}
	return weblink, nil
}

func (bitbucket) buildCompareLink(parts remoteURLParts, base, head string) (string, error) {
	return expandCompare("https://{domain}/{owner}/{repo}/branches/compare/{head}%0D{base}#diff",
		parts, base, head)
}

// gitlab implements weblinkBuilder by generating GitLab links
type gitlab struct{}

func (gitlab) buildWeblink(parts remoteURLParts) (string, error) {
	partsMap := parts.ToMap()
	weblink, err := expand("https://{domain}/{owner}/{repo}/-/blob/{commit}/{file}#L{line}", partsMap)
	if err != nil {
		return "", fmt.Errorf("expand: %w", err)
	}
	return weblink, nil
}

func (gitlab) buildCompareLink(parts remoteURLParts, base, head string) (string, error) {
	return expandCompare("https://{domain}/{owner}/{repo}/-/compare/{base}...{head}", parts, base, head)
}

// gitlab implements weblinkBuilder by generating Gitea links
type gitea struct{}

func (gitea) buildWeblink(parts remoteURLParts) (string, error) {
	partsMap := parts.ToMap()
	weblink, err := expand("https://{domain}/{owner}/{repo}/src/commit/{commit}/{file}#L{line}", partsMap)
	if err != nil {
		return "", fmt.Errorf("expand: %w", err)
	}
	return weblink, nil
}

func (gitea) buildCompareLink(parts remoteURLParts, base, head string) (string, error) {
	return expandCompare("https://{domain}/{owner}/{repo}/compare/{base}...{head}", parts, base, head)
}

func expandCompare(template string, parts remoteURLParts, base, head string) (string, error) {
	m := parts.ToMap()
	m["base"] = url.PathEscape(base)
	m["head"] = url.PathEscape(head)
	// a branch name keeps its slashes, which code hosts expect verbatim
	m["base"] = strings.ReplaceAll(m["base"], "%2F", "/")
	m["head"] = strings.ReplaceAll(m["head"], "%2F", "/")
	link, err := expand(template, m)
	if err != nil {
		return "", fmt.Errorf("expand: %w", err)
	}
	return link, nil
}

// CompareURL returns the page of the code host behind the git remote URL
// remote that compares revision base with revision head.
func CompareURL(remote, base, head string) (string, error) {
	parts, err := parseRemoteURL(remote)
	if err != nil {
		return "", fmt.Errorf("git parse remote url: %w", err)
	}
	provider, err := stringsContainsResolver{}.resolveByRemoteDomain(parts.domain)
	if err != nil {
		return "", fmt.Errorf("could not guess provider: %s", parts.domain)
	}
	return provider.buildCompareLink(parts, base, head)
}
