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

package ansiart

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
)

func TestRunBashPrintsArt(t *testing.T) {
	out, err := RunBash(context.Background(), `printf '\e[31m██\e[0m\n  ab\n'`)
	require.NoError(t, err)
	art, err := Render(out)
	require.NoError(t, err)
	assert.Equal(t, []string{"██  ", "  ab"}, text(art))
	assert.Equal(t, term.ColorMaroon, art[0][0].Fg)
}

func TestRunBashFails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		script string
		want   string
	}{
		{name: "exit status", script: "echo oops >&2; exit 3", want: "bash: exit status 3: oops"},
		{name: "too much output", script: "head -c 70000 /dev/zero", want: "bash: the script printed more than 64 KiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := RunBash(context.Background(), tc.script)
			assert.EqualError(t, err, tc.want)
		})
	}
}

func TestRunBashLooksLikeATerminal(t *testing.T) {
	t.Setenv("TERM", "dumb")
	t.Setenv("COLORTERM", "")
	out, err := RunBash(context.Background(), `printf '%s %s %s %s' "$TERM" "$COLORTERM" "$COLUMNS" "$LINES"`)
	require.NoError(t, err)
	assert.Equal(t, "xterm-256color truecolor 256 256", string(out))

	out, err = RunBash(context.Background(), "tput setaf 1; printf x")
	require.NoError(t, err)
	art, err := Render(out)
	require.NoError(t, err)
	require.Equal(t, []string{"x"}, text(art))
	assert.Equal(t, term.ColorMaroon, art[0][0].Fg)
}

func TestRunBashWithoutBash(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := RunBash(context.Background(), "printf x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "executable file not found")
}

func TestRunBashStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := RunBash(ctx, "sleep 30 & sleep 30")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)
}
