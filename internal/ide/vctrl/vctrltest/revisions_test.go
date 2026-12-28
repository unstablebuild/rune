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

package vctrltest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/testgit"
	"unstable.build/rune/internal/workspace"
)

func setupGitRevisions(t *testing.T, dir string) vctrl.Revisions {
	t.Helper()
	cwd, err := workspaceapi.ParseURI("file://" + dir)
	require.NoError(t, err)
	scheme, err := workspace.NewFileScheme(context.Background(), config.NopConfig(), cwd)
	require.NoError(t, err)
	return vctrl.NewGitRevisions(cwd, &gitTestExecutor{schemeExecutor: scheme}, scheme)
}

func revParse(t *testing.T, repo, rev string) string {
	t.Helper()
	return strings.TrimSpace(string(testgit.Run(t, repo, "rev-parse", rev)))
}

// newBranchedRepo forks "feature" off main, commits on both, and checks
// feature out, so main...feature and main..feature differ.
func newBranchedRepo(t *testing.T) string {
	t.Helper()
	repo := newTestRepo(t, false)
	testgit.Run(t, repo, "checkout", "-q", "-b", "feature")
	writeFile(t, repo, "alpha.txt", "a1\na2\nF3\na4\na5\n")
	testgit.Run(t, repo, "commit", "-q", "-am", "feature")
	testgit.Run(t, repo, "checkout", "-q", "main")
	writeFile(t, repo, "beta.txt", "b1\nM2\n")
	testgit.Run(t, repo, "commit", "-q", "-am", "main")
	testgit.Run(t, repo, "checkout", "-q", "feature")
	return repo
}

func TestGitRevisionsParseRange(t *testing.T) {
	repo := newBranchedRepo(t)
	main := revParse(t, repo, "main")
	feature := revParse(t, repo, "feature")
	base := revParse(t, repo, "main~1")

	tests := []struct {
		spec    string
		want    vctrl.Range
		wantErr string
	}{
		{spec: "", want: vctrl.Range{Base: "HEAD", BaseName: "HEAD"}},
		{spec: "main", want: vctrl.Range{Base: base, BaseName: "main"}},
		{spec: "main..feature", want: vctrl.Range{
			Base: main, Head: feature, BaseName: "main", HeadName: "feature",
			HeadCheckedOut: true,
		}},
		{spec: "feature..main", want: vctrl.Range{
			Base: feature, Head: main, BaseName: "feature", HeadName: "main",
		}},
		{spec: "main...feature", want: vctrl.Range{
			Base: base, Head: feature, BaseName: "main", HeadName: "feature",
			HeadCheckedOut: true,
		}},
		{spec: "main...", want: vctrl.Range{
			Base: base, Head: feature, BaseName: "main", HeadName: "HEAD",
			HeadCheckedOut: true,
		}},
		{spec: "nope", wantErr: `unknown revision "nope"`},
		{spec: "--output=x", wantErr: `invalid revision "--output=x"`},
		{spec: "main..-p", wantErr: `invalid revision "-p"`},
	}
	revs := setupGitRevisions(t, repo)
	for _, tc := range tests {
		t.Run(tc.spec, func(t *testing.T) {
			got, err := revs.ParseRange(context.Background(), tc.spec)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGitRevisionsChangedFiles(t *testing.T) {
	tests := []struct {
		name  string
		spec  string
		setup func(t *testing.T, repo string)
		want  []vctrl.FileChange
	}{
		{
			name:  "clean working tree",
			setup: func(*testing.T, string) {},
		},
		{
			name: "working tree changes of every kind",
			setup: func(t *testing.T, repo string) {
				writeFile(t, repo, "alpha.txt", "a1\na2\nA3\na4\na5\nA6\n")
				require.NoError(t, os.Remove(filepath.Join(repo, "beta.txt")))
				testgit.Run(t, repo, "mv", "dir/gamma.txt", "dir/delta.txt")
				writeFile(t, repo, "note.txt", "u1\nu2\n")
				require.NoError(t, os.WriteFile(
					filepath.Join(repo, "blob.bin"), []byte{0x1, 0x0, 0x2}, 0o644))
				require.NoError(t, os.Chmod(filepath.Join(repo, "café.txt"), 0o755))
			},
			want: []vctrl.FileChange{
				{OldPath: "alpha.txt", NewPath: "alpha.txt", Status: vctrl.ChangeModified,
					Adds: 2, Dels: 1, InWorktree: true},
				{OldPath: "beta.txt", Status: vctrl.ChangeDeleted, Dels: 2},
				{NewPath: "blob.bin", Status: vctrl.ChangeUntracked, Binary: true,
					InWorktree: true},
				{OldPath: "dir/gamma.txt", NewPath: "dir/delta.txt",
					Status: vctrl.ChangeRenamed, InWorktree: true},
				{NewPath: "note.txt", Status: vctrl.ChangeUntracked, Adds: 2,
					InWorktree: true},
			},
		},
		{
			name: "a commit range is not the working tree",
			spec: "main...feature",
			setup: func(t *testing.T, repo string) {
				testgit.Run(t, repo, "checkout", "-q", "-b", "feature")
				writeFile(t, repo, "alpha.txt", "a1\na2\nF3\na4\na5\n")
				writeFile(t, repo, "new.txt", "n1\n")
				testgit.Run(t, repo, "add", "-A")
				testgit.Run(t, repo, "commit", "-q", "-m", "feature")
				testgit.Run(t, repo, "checkout", "-q", "main")
			},
			want: []vctrl.FileChange{
				{OldPath: "alpha.txt", NewPath: "alpha.txt", Status: vctrl.ChangeModified,
					Adds: 1, Dels: 1},
				{NewPath: "new.txt", Status: vctrl.ChangeAdded, Adds: 1},
			},
		},
		{
			name: "checked out head maps clean files to the working tree",
			spec: "main~1..HEAD",
			setup: func(t *testing.T, repo string) {
				writeFile(t, repo, "alpha.txt", "a1\na2\nC3\na4\na5\n")
				writeFile(t, repo, "beta.txt", "b1\nC2\n")
				testgit.Run(t, repo, "commit", "-q", "-am", "next")
				writeFile(t, repo, "beta.txt", "b1\nD2\n")
			},
			want: []vctrl.FileChange{
				{OldPath: "alpha.txt", NewPath: "alpha.txt", Status: vctrl.ChangeModified,
					Adds: 1, Dels: 1, InWorktree: true},
				{OldPath: "beta.txt", NewPath: "beta.txt", Status: vctrl.ChangeModified,
					Adds: 1, Dels: 1},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := newTestRepo(t, false)
			tc.setup(t, repo)
			revs := setupGitRevisions(t, repo)
			r, err := revs.ParseRange(context.Background(), tc.spec)
			require.NoError(t, err)
			got, err := revs.ChangedFiles(context.Background(), r)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGitRevisionsRangeDiffAndFileAt(t *testing.T) {
	repo := newBranchedRepo(t)
	writeFile(t, repo, "note.txt", "u1\nu2\n")
	revs := setupGitRevisions(t, repo)
	ctx := context.Background()

	r, err := revs.ParseRange(ctx, "main...feature")
	require.NoError(t, err)
	files, err := revs.ChangedFiles(ctx, r)
	require.NoError(t, err)
	require.Len(t, files, 1)

	d, err := revs.RangeDiff(ctx, r, files[0])
	require.NoError(t, err)
	assert.Equal(t, vctrl.FileDiff{
		OrigName: "alpha.txt", NewName: "alpha.txt",
		Hunks: []vctrl.Hunk{{
			OrigStartLine: 3, OrigLines: 1, NewStartLine: 3, NewLines: 1,
			Section: "a2", Body: "-a3\n+F3\n",
		}},
	}, d)

	old, err := revs.FileAt(ctx, r.Base, "alpha.txt")
	require.NoError(t, err)
	assert.Equal(t, "a1\na2\na3\na4\na5\n", string(old))
	cur, err := revs.FileAt(ctx, "", "note.txt")
	require.NoError(t, err)
	assert.Equal(t, "u1\nu2\n", string(cur))

	wt, err := revs.ParseRange(ctx, "")
	require.NoError(t, err)
	d, err = revs.RangeDiff(ctx, wt, vctrl.FileChange{
		NewPath: "note.txt", Status: vctrl.ChangeUntracked,
	})
	require.NoError(t, err)
	assert.Equal(t, vctrl.FileDiff{
		OrigName: "/dev/null", NewName: "note.txt",
		Hunks: []vctrl.Hunk{{NewStartLine: 1, NewLines: 2, Body: "+u1\n+u2\n"}},
	}, d)

	_, err = revs.FileAt(ctx, "-p", "alpha.txt")
	require.Error(t, err)
}

func TestGitRevisionsUnbornRepository(t *testing.T) {
	repo := newTestRepo(t, true)
	writeFile(t, repo, "staged.txt", "s1\n")
	testgit.Run(t, repo, "add", "staged.txt")
	revs := setupGitRevisions(t, repo)

	r, err := revs.ParseRange(context.Background(), "")
	require.NoError(t, err)
	got, err := revs.ChangedFiles(context.Background(), r)
	require.NoError(t, err)
	assert.Equal(t, []vctrl.FileChange{
		{NewPath: "staged.txt", Status: vctrl.ChangeAdded, Adds: 1, InWorktree: true},
	}, got)
}
