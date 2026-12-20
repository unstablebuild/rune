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
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/vctrlcmd"
)

func TestSourceRefresh(t *testing.T) {
	ctx := context.Background()
	open := func(t *testing.T) (*leaseRepo, *Source, *fakePulls, string) {
		t.Helper()
		r := newLeaseRepo(t)
		env := newFakeEnv(t, r.dir)
		tgt := fixturePull(r.f)
		tgt.Pull.URL = &url.URL{Scheme: "https", Host: "github.com", Path: "/acme/widget/pull/12"}
		require.NoError(t, Run(ctx, env, tgt))
		pulls := &fakePulls{pull: *tgt.Pull}
		uri, err := workspaceapi.ParseURI("file://" + r.dir)
		require.NoError(t, err)
		revs := vctrl.NewGitRevisions(uri, testExecutor(t), r.fs)
		src := NewSource(SourceConfig{
			Git:      func(spec string) *idediff.GitSource { return idediff.NewGitSource(revs, uri, spec, tgt.Key) },
			Target:   tgt,
			Opening:  Opening{Range: r.f.Base + ".." + r.f.Head, Lease: env.lease, Sources: env.sources},
			Checkout: r.co,
			Provider: pulls,
		})
		// The author pushes a commit on top of the head.
		r.git(t, "checkout", "-q", "--detach", r.f.Head)
		r.write(t, "feature.txt", "f2\n")
		r.git(t, "commit", "-q", "-am", "f2")
		pushed := r.git(t, "rev-parse", "HEAD")
		r.git(t, "push", "-q", r.f.Bare, "HEAD:refs/pull/12/head")
		r.git(t, "checkout", "-q", "--detach", r.f.Head)
		pulls.pull.Head = pushed
		return r, src, pulls, pushed
	}

	t.Run("an untouched checkout moves on", func(t *testing.T) {
		r, src, _, pushed := open(t)
		c, err := src.Read(ctx)
		require.NoError(t, err)
		assert.Equal(t, "#12 «Fix argv quoting» · acme/widget", c.Title)
		u, err := src.CompareURL(ctx, "origin", c.Range)
		require.NoError(t, err)
		assert.Equal(t, "https://github.com/acme/widget/pull/12", u)

		sink, err := src.Refresh(ctx)
		require.NoError(t, err)
		assert.Equal(t, pushed, sink.(*fakePullSink).pull.Head)
		assert.Equal(t, pushed, r.state(t).Head)
		c, err = src.Read(ctx)
		require.NoError(t, err)
		assert.Equal(t, pushed, c.Range.Head)
		assert.Equal(t, r.f.Base, c.Range.Base)

		msg, err := src.cfg.Opening.Lease.Release(ctx)
		require.NoError(t, err)
		assert.Equal(t, "Back on main.", msg, "the lease follows the head")
	})
	t.Run("a changed checkout stays", func(t *testing.T) {
		r, src, _, _ := open(t)
		r.write(t, "alpha.txt", "edited\n")
		_, err := src.Refresh(ctx)
		var np *idediff.NotPostableError
		require.ErrorAs(t, err, &np)
		assert.Equal(t, "#12 has new commits: refresh once your changes are committed or stashed.", np.Reason)
		assert.Equal(t, r.f.Head, r.state(t).Head)
	})
	t.Run("no new commits", func(t *testing.T) {
		r, src, pulls, _ := open(t)
		pulls.pull.Head = r.f.Head
		sink, err := src.Refresh(ctx)
		require.NoError(t, err)
		assert.Nil(t, sink)
		assert.Equal(t, r.f.Head, r.state(t).Head)
	})
}

// fakePulls is a code host that knows one pull request.
type fakePulls struct {
	idediff.PullProvider
	pull idediff.Pull
}

func (p *fakePulls) Kind() vctrlcmd.Provider { return vctrlcmd.ProviderGitHub }

func (p *fakePulls) Resolve(context.Context, idediff.PullRef) (idediff.Pull, error) {
	return p.pull, nil
}

func (p *fakePulls) Sink(pull idediff.Pull, _ idediff.Sink) idediff.Sink {
	return &fakePullSink{pull: pull}
}

type fakePullSink struct {
	pull idediff.Pull
}

func (s *fakePullSink) Copy(context.Context) idediff.Copy { return idediff.Copy{} }

func (s *fakePullSink) Submit(context.Context, diffview.Review) (idediff.Result, error) {
	return idediff.Result{}, nil
}
