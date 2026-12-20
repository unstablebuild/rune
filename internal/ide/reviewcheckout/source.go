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

package reviewcheckout

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
)

// SourceConfig configures a Source.
type SourceConfig struct {
	// Git returns the source of the range spec of the repository of the
	// workspace, as diffview reads it.
	Git func(spec string) *idediff.GitSource
	// Target is the pull request, and Opening how Run opened its review.
	Target  Target
	Opening Opening
	// Checkout is the repository of the workspace.
	Checkout vctrl.Checkout
	// Provider is the code host of the pull request, and Fallback where
	// a review goes that it doesn't take.
	Provider idediff.PullProvider
	Fallback idediff.Sink
}

// Source is the review of a pull request checked out in a workspace: the
// changes from where they part from the base. A refresh fetches the
// commits pushed since, and checks them out when the checkout is as the
// review left it.
type Source struct {
	cfg SourceConfig

	mu  sync.Mutex
	t   Target
	git *idediff.GitSource
}

var (
	_ idediff.Source    = (*Source)(nil)
	_ idediff.Linker    = (*Source)(nil)
	_ idediff.Refresher = (*Source)(nil)
)

// NewSource returns the source of the review cfg opened.
func NewSource(cfg SourceConfig) *Source {
	s := &Source{cfg: cfg, t: cfg.Target}
	s.git = s.gitSource(cfg.Opening.Range)
	return s
}

func (s *Source) gitSource(spec string) *idediff.GitSource {
	g := s.cfg.Git(spec)
	g.Title = Title(*s.t.Pull)
	return g
}

// Title is the title of the review of p, as
// "#12 «Fix argv quoting» · acme/widget".
func Title(p idediff.Pull) string {
	return p.Label() + " · " + p.Slug
}

// Sink returns where the review goes.
func (s *Source) Sink() idediff.Sink {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Provider.Sink(*s.t.Pull, s.cfg.Fallback)
}

func (s *Source) current() *idediff.GitSource {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.git
}

// Key satisfies idediff.Source.
func (s *Source) Key() string {
	return s.cfg.Target.Key
}

// Read satisfies idediff.Source.
func (s *Source) Read(ctx context.Context) (idediff.Changes, error) {
	return s.current().Read(ctx)
}

// Load satisfies idediff.Source.
func (s *Source) Load(
	ctx context.Context, r vctrl.Range, f vctrl.FileChange, cfg idediff.Config,
) (diffview.FileData, error) {
	return s.current().Load(ctx, r, f, cfg)
}

// CompareURL satisfies idediff.Linker: the page of the pull request.
func (s *Source) CompareURL(context.Context, string, vctrl.Range) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.t.Pull.URL == nil {
		return "", errors.New("the pull request has no address")
	}
	return s.t.Pull.URL.String(), nil
}

// Refresh satisfies idediff.Refresher.
func (s *Source) Refresh(ctx context.Context) (idediff.Sink, error) {
	s.mu.Lock()
	t := s.t
	s.mu.Unlock()
	pull, err := s.cfg.Provider.Resolve(ctx, t.Pull.PullRef)
	if err != nil {
		return nil, err
	}
	if pull.Head == t.Head {
		return nil, nil
	}
	co := s.cfg.Checkout
	st, err := co.State(ctx)
	if err != nil {
		return nil, err
	}
	if st.Head != t.Head || st.Dirty() {
		return nil, idediff.NotPostable("%s has new commits: refresh once your changes are committed or stashed.", t.Label())
	}
	next := t
	next.Pull, next.Head = &pull, pull.Head
	if _, err := fetchPull(ctx, co, next, s.cfg.Opening.Sources, st.Shallow); err != nil {
		return nil, err
	}
	if lease := s.cfg.Opening.Lease; lease != nil {
		err = lease.move(ctx, next.Head)
	} else {
		err = co.Detach(ctx, next.Head)
	}
	if err != nil {
		return nil, fmt.Errorf("check out %s: %w", next.Label(), err)
	}
	mb, err := mergeBase(ctx, co, next)
	if err != nil {
		return nil, fmt.Errorf("find where %s starts: %w", next.Label(), err)
	}
	s.mu.Lock()
	s.t = next
	s.git = s.gitSource(mb + ".." + next.Head)
	s.mu.Unlock()
	return s.cfg.Provider.Sink(pull, s.cfg.Fallback), nil
}
