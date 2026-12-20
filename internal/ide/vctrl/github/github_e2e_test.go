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

//go:build e2e

package github_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/handler/diffview"
	"unstable.build/rune/internal/ide/idediff"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/github"
	"unstable.build/rune/internal/ide/vctrl/hostcli"
	"unstable.build/rune/internal/workspace"
)

// TestGitHubPullRequestE2E reviews an open pull request of the scratch
// repository RUNE_E2E_GITHUB_REPO, as owner/repo, with the gh the user
// signed in to: it resolves, clones and fetches the pull request, then
// posts a review of one comment on it. RUNE_E2E_GITHUB_PULL picks the
// pull request; the most recent open one is reviewed otherwise.
func TestGitHubPullRequestE2E(t *testing.T) {
	repo := os.Getenv("RUNE_E2E_GITHUB_REPO")
	if repo == "" {
		t.Skip("RUNE_E2E_GITHUB_REPO names no scratch repository")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("gh is not installed")
	}
	if out, err := exec.Command("gh", "auth", "status").CombinedOutput(); err != nil {
		t.Skipf("gh is signed out: %s", out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	number := pullNumber(t, repo)

	ex := hostExecutor{}
	p := github.New(hostcli.ExecRunner(ex, t.TempDir()))
	ref, ok := p.ParsePull(fmt.Sprintf("https://github.com/%s/pull/%d/files", repo, number))
	require.True(t, ok)
	pull, err := p.Resolve(ctx, ref)
	require.NoError(t, err)
	assert.Equal(t, number, pull.Number)
	assert.True(t, strings.EqualFold(repo, pull.Slug), "the slug GitHub gives %s", pull.Slug)
	require.NotEmpty(t, pull.Head)
	require.NotEmpty(t, pull.CloneURLs)

	dir := filepath.Join(t.TempDir(), "clone")
	require.NoError(t, p.Clone(ctx, pull, dir))
	uri, err := workspaceapi.ParseURI("file://" + dir)
	require.NoError(t, err)
	fs, err := workspace.NewFileScheme(ctx, config.NopConfig(), uri)
	require.NoError(t, err)
	co := vctrl.NewGitCheckout(uri, ex, fs)
	require.NoError(t, co.Fetch(ctx, "origin", "+"+p.HeadRef(pull.PullRef)+":refs/rune/reviews/e2e/head"))
	require.True(t, co.HasCommit(ctx, pull.Head), "the head of #%d is fetched", number)
	require.NoError(t, co.Detach(ctx, pull.Head))
	st, err := co.State(ctx)
	require.NoError(t, err)
	assert.Equal(t, pull.Head, st.Head)

	path, line := firstNewLine(t, repo, number)
	sink := p.Sink(pull, noFallback{t})
	cp := sink.Copy(ctx)
	require.False(t, cp.Fallback, "the review posts to GitHub: %+v", cp)
	at := diffview.Position{Side: diffview.SideNew, Line: line}
	anchor := diffview.Anchor{Path: path, Start: at, End: at}
	require.NoError(t, sink.(idediff.Checker).Check(anchor))
	res, err := sink.Submit(ctx, diffview.Review{
		Summary:  "Rune e2e review.",
		Comments: []diffview.Comment{{Anchor: anchor, Body: "Rune e2e comment."}},
	})
	require.NoError(t, err)
	require.NotNil(t, res.URL)
	assert.Contains(t, res.URL.String(), fmt.Sprintf("/pull/%d", number))
}

// pullNumber returns the pull request of repo to review.
func pullNumber(t *testing.T, repo string) int {
	t.Helper()
	if s := os.Getenv("RUNE_E2E_GITHUB_PULL"); s != "" {
		n, err := strconv.Atoi(s)
		require.NoError(t, err)
		return n
	}
	out, err := exec.Command("gh", "pr", "list", "--repo", repo, "--state", "open",
		"--json", "number", "--limit", "1").Output()
	require.NoError(t, err)
	var pulls []struct{ Number int }
	require.NoError(t, json.Unmarshal(out, &pulls))
	if len(pulls) == 0 {
		t.Skipf("%s has no open pull request", repo)
	}
	return pulls[0].Number
}

var hunkHeader = regexp.MustCompile(`(?m)^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// firstNewLine returns the first line of the new side that the diff of
// pull request number of repo shows, 0-based.
func firstNewLine(t *testing.T, repo string, number int) (string, int) {
	t.Helper()
	out, err := exec.Command("gh", "api", fmt.Sprintf("repos/%s/pulls/%d/files", repo, number)).Output()
	require.NoError(t, err)
	var files []struct{ Filename, Status, Patch string }
	require.NoError(t, json.Unmarshal(out, &files))
	for _, f := range files {
		if f.Status == "removed" {
			continue
		}
		if m := hunkHeader.FindStringSubmatch(f.Patch); m != nil {
			n, err := strconv.Atoi(m[1])
			require.NoError(t, err)
			return f.Filename, max(n-1, 0)
		}
	}
	t.Skipf("#%d of %s changes no lines to comment on", number, repo)
	return "", 0
}

// hostExecutor runs commands on this machine with the environment of the
// test, so gh and git find the accounts the user signed in to.
type hostExecutor struct{}

func (hostExecutor) Start(ctx context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	c := exec.CommandContext(ctx, cmd.Path, cmd.Args...)
	c.Dir, c.Stdin, c.Stdout, c.Stderr = cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr
	c.Env = append(os.Environ(), cmd.Env...)
	if err := c.Start(); err != nil {
		return 0, err
	}
	go debug.CapturePanicReport(func() { cmd.Watcher.WatchProcess() <- c.Wait() })
	return workspaceapi.Pid(c.Process.Pid), nil
}

func (hostExecutor) Signal(workspaceapi.Pid, syscall.Signal) error { return nil }

func (hostExecutor) Close() error { return nil }

func (hostExecutor) LookPath(_ context.Context, name, _ string) (string, error) {
	return exec.LookPath(name)
}

// noFallback fails the test when a review falls back from GitHub.
type noFallback struct{ t *testing.T }

func (f noFallback) Copy(context.Context) idediff.Copy {
	return idediff.Copy{Title: "Copy your review?", Submit: "Copy review", Fallback: true}
}

func (f noFallback) Submit(context.Context, diffview.Review) (idediff.Result, error) {
	f.t.Error("the review fell back from GitHub")
	return idediff.Result{}, nil
}
