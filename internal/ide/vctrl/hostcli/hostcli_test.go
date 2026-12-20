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

package hostcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/handler/diffview"
)

func TestToolErrorMessage(t *testing.T) {
	tests := []struct {
		name string
		err  *ToolError
		want string
	}{
		{
			name: "a GitHub error",
			err: &ToolError{Name: "gh", Stdout: `{"message":"Validation Failed","errors":["line must be part of the diff"]}`,
				Stderr: "gh: Validation Failed (HTTP 422)"},
			want: "Validation Failed: line must be part of the diff",
		},
		{
			name: "errors as objects",
			err:  &ToolError{Name: "gh", Stdout: `{"message":"Validation Failed","errors":[{"message":"bad side"}]}`},
			want: "Validation Failed: bad side",
		},
		{
			name: "a GitLab error",
			err:  &ToolError{Name: "glab", Stdout: `{"message":{"note":["can't be blank"]}}`},
			want: `{"note":["can't be blank"]}`,
		},
		{name: "a GitLab OAuth error", err: &ToolError{Name: "glab", Stdout: `{"error":"insufficient_scope"}`}, want: "insufficient_scope"},
		{name: "standard error", err: &ToolError{Name: "gh", Stderr: "gh: Not Found\n (HTTP 404)\n"}, want: "gh: Not Found (HTTP 404)"},
		{name: "nothing said", err: &ToolError{Name: "gh", Err: errors.New("exit status 1")}, want: "gh: exit status 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.err.Error())
		})
	}
}

func TestToolErrorUnauthenticated(t *testing.T) {
	tests := []struct {
		name string
		err  *ToolError
		want bool
	}{
		{name: "gh signed out", err: &ToolError{Name: "gh", Stderr: "To get started with GitHub CLI, please run:  gh auth login"}, want: true},
		{name: "glab signed out", err: &ToolError{Name: "glab", Stderr: "glab: 401 Unauthorized"}, want: true},
		{name: "an HTTP 401", err: &ToolError{Name: "gh", Stderr: "gh: Bad credentials (HTTP 401)"}, want: true},
		{name: "another tool's login", err: &ToolError{Name: "glab", Stderr: "run gh auth login"}},
		{name: "not found", err: &ToolError{Name: "gh", Stderr: "gh: Not Found (HTTP 404)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.err.Unauthenticated())
		})
	}
}

// fakeExecutor runs every command by printing out to its standard
// output and exiting with exit.
type fakeExecutor struct {
	missing  bool
	startErr error
	out      string
	stderr   string
	exit     error
	cmd      workspaceapi.Cmd
	stdin    string
}

func (e *fakeExecutor) Start(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	if e.startErr != nil {
		return 0, e.startErr
	}
	e.cmd = cmd
	if cmd.Stdin != nil {
		b, _ := io.ReadAll(cmd.Stdin)
		e.stdin = string(b)
	}
	_, _ = io.WriteString(cmd.Stdout, e.out)
	_, _ = io.WriteString(cmd.Stderr, e.stderr)
	cmd.Watcher.WatchProcess() <- e.exit
	return 0, nil
}

func (e *fakeExecutor) Signal(workspaceapi.Pid, syscall.Signal) error { return nil }

func (e *fakeExecutor) Close() error { return nil }

func (e *fakeExecutor) LookPath(_ context.Context, name, _ string) (string, error) {
	if e.missing {
		return "", fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return "/usr/bin/" + name, nil
}

func TestExecRunner(t *testing.T) {
	t.Run("runs the tool in the directory without prompts", func(t *testing.T) {
		e := &fakeExecutor{out: `{"ok":true}`}
		out, err := ExecRunner(e, "/repo")(context.Background(), "gh", []string{"api", "x"}, []byte("in"))
		require.NoError(t, err)
		assert.Equal(t, `{"ok":true}`, string(out))
		assert.Equal(t, "gh", e.cmd.Path)
		assert.Equal(t, "/repo", e.cmd.Dir)
		assert.Equal(t, []string{"api", "x"}, e.cmd.Args)
		assert.Contains(t, e.cmd.Env, "GIT_TERMINAL_PROMPT=0")
		assert.Equal(t, "in", e.stdin)
	})
	t.Run("a missing tool", func(t *testing.T) {
		_, err := ExecRunner(&fakeExecutor{missing: true}, "/repo")(context.Background(), "gh", nil, nil)
		var te *ToolError
		require.ErrorAs(t, err, &te)
		assert.True(t, te.Missing)
	})
	t.Run("a tool that doesn't start", func(t *testing.T) {
		e := &fakeExecutor{startErr: errors.New(`exec: "gh": executable file not found in $PATH`)}
		_, err := ExecRunner(e, "/repo")(context.Background(), "gh", nil, nil)
		var te *ToolError
		require.ErrorAs(t, err, &te)
		assert.True(t, te.Missing)
	})
	t.Run("a failing tool", func(t *testing.T) {
		e := &fakeExecutor{out: `{"message":"Not Found"}`, stderr: "To get started with GitHub CLI, please run:  gh auth login",
			exit: errors.New("exit status 4")}
		_, err := ExecRunner(e, "/repo")(context.Background(), "gh", nil, nil)
		var te *ToolError
		require.ErrorAs(t, err, &te)
		assert.False(t, te.Missing)
		assert.True(t, te.Unauthenticated())
		assert.Equal(t, "Not Found", te.Error())
	})
}

func TestDecodeAll(t *testing.T) {
	tests := []struct {
		name    string
		out     string
		want    []int
		wantErr bool
	}{
		{name: "nothing", out: ""},
		{name: "one page", out: `[1,2]`, want: []int{1, 2}},
		{name: "pages", out: "[1,2]\n[3][]\n[4]", want: []int{1, 2, 3, 4}},
		{name: "a broken page", out: `[1][x`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DecodeAll[int]([]byte(tt.out))
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSplit(t *testing.T) {
	line := diffview.Comment{Anchor: diffview.Anchor{Path: "a.go",
		Start: diffview.Position{Side: diffview.SideNew, Line: 1}, End: diffview.Position{Side: diffview.SideNew, Line: 1}},
		Body: "inline", Quote: []string{"+x"}}
	far := line
	far.Body = "far"
	file := diffview.Comment{Anchor: diffview.Anchor{Path: "a.go", File: true}, Body: "file"}
	outdated := line
	outdated.Body, outdated.Outdated = "outdated", true
	rev := diffview.Review{Summary: "Close.", Comments: []diffview.Comment{line, far, file, outdated}}

	on, body := Split(rev, func(c diffview.Comment) bool { return c.Body != "far" })
	assert.Equal(t, []diffview.Comment{line}, on)
	assert.Equal(t, strings.TrimSpace(diffview.Review{
		Summary: "Close.", Comments: []diffview.Comment{far, file, outdated},
	}.Markdown("")), body)

	_, body = Split(diffview.Review{Comments: []diffview.Comment{line}}, func(diffview.Comment) bool { return true })
	assert.Empty(t, body)
}

func TestSameCommit(t *testing.T) {
	a := strings.Repeat("a", 40)
	assert.True(t, SameCommit(a, a))
	assert.True(t, SameCommit(a, "aaaaaaa"))
	assert.True(t, SameCommit("aaaaaaa", a))
	assert.False(t, SameCommit(a, strings.Repeat("b", 40)))
	assert.False(t, SameCommit(a, ""))
	assert.False(t, SameCommit("", ""))
}

func newPos(n int) diffview.Position { return diffview.Position{Side: diffview.SideNew, Line: n} }

func oldPos(n int) diffview.Position { return diffview.Position{Side: diffview.SideOld, Line: n} }

func TestDiffIndexLines(t *testing.T) {
	var d DiffIndex
	d.Add("a.go", "a.go", "a.go", "@@ -10,4 +10,4 @@ func f() {\n ctx\n-old\n+new\n ctx2\n\\ No newline at end of file\n"+
		"@@ -30,2 +30,3 @@\n x\n+y\n z\n")
	d.Add("new.go", "", "new.go", "@@ -0,0 +1,2 @@\n+a\n+b")
	d.Add("gone.go", "gone.go", "", "@@ -1,2 +0,0 @@\n-x\n-y\n")
	d.Add("one.go", "one.go", "one.go", "@@ -1 +1 @@\n-x\n\\ No newline at end of file\n+y\n\\ No newline at end of file")
	d.Add("moved.go", "old.go", "moved.go", "")
	d.Add("broken.go", "broken.go", "broken.go", "not a patch\n+x")

	line := func(kind byte, old, cur int) Line { return Line{Kind: kind, Old: old, New: cur} }
	tests := []struct {
		name      string
		a         diffview.Anchor
		wantStart Line
		wantEnd   Line
		wantOK    bool
	}{
		{name: "an added line", a: diffview.Anchor{Path: "a.go", Start: newPos(10), End: newPos(10)},
			wantStart: line('+', 12, 11), wantEnd: line('+', 12, 11), wantOK: true},
		{name: "a removed line", a: diffview.Anchor{Path: "a.go", Start: oldPos(10), End: oldPos(10)},
			wantStart: line('-', 11, 11), wantEnd: line('-', 11, 11), wantOK: true},
		{name: "context on the new side after no newline", a: diffview.Anchor{Path: "a.go", Start: newPos(11), End: newPos(11)},
			wantStart: line(' ', 12, 12), wantEnd: line(' ', 12, 12), wantOK: true},
		{name: "context on the old side", a: diffview.Anchor{Path: "a.go", Start: oldPos(9), End: oldPos(9)},
			wantStart: line(' ', 10, 10), wantEnd: line(' ', 10, 10), wantOK: true},
		{name: "across the sides of a hunk", a: diffview.Anchor{Path: "a.go", Start: oldPos(10), End: newPos(10)},
			wantStart: line('-', 11, 11), wantEnd: line('+', 12, 11), wantOK: true},
		{name: "the second hunk", a: diffview.Anchor{Path: "a.go", Start: newPos(30), End: newPos(31)},
			wantStart: line('+', 31, 31), wantEnd: line(' ', 31, 32), wantOK: true},
		{name: "a range across hunks", a: diffview.Anchor{Path: "a.go", Start: newPos(10), End: newPos(30)}},
		{name: "a line outside the hunks", a: diffview.Anchor{Path: "a.go", Start: newPos(20), End: newPos(20)}},
		{name: "an added file", a: diffview.Anchor{Path: "new.go", Start: newPos(0), End: newPos(1)},
			wantStart: line('+', 0, 1), wantEnd: line('+', 0, 2), wantOK: true},
		{name: "a deleted file", a: diffview.Anchor{Path: "gone.go", Start: oldPos(1), End: oldPos(1)},
			wantStart: line('-', 2, 0), wantEnd: line('-', 2, 0), wantOK: true},
		{name: "no newline on both sides", a: diffview.Anchor{Path: "one.go", Start: oldPos(0), End: newPos(0)},
			wantStart: line('-', 1, 1), wantEnd: line('+', 2, 1), wantOK: true},
		{name: "a rename without changes", a: diffview.Anchor{Path: "moved.go", Start: newPos(0), End: newPos(0)}},
		{name: "a patch that doesn't parse", a: diffview.Anchor{Path: "broken.go", Start: newPos(0), End: newPos(0)}},
		{name: "a file comment", a: diffview.Anchor{Path: "a.go", File: true}},
		{name: "a file the diff doesn't change", a: diffview.Anchor{Path: "z.go", Start: newPos(0), End: newPos(0)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, ok := d.Lines(tt.a)
			assert.Equal(t, tt.wantOK, ok)
			if ok {
				assert.Equal(t, tt.wantStart, start)
				assert.Equal(t, tt.wantEnd, end)
			}
		})
	}
	assert.Equal(t, &Patch{OldPath: "old.go", NewPath: "moved.go"}, d.File("moved.go"))
	assert.Nil(t, d.File("z.go"))
}
