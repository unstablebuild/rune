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

package dream

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateV5KeepsListedCategories(t *testing.T) {
	dir := copyFixture(t, "v4")
	assertGoCommand(t, dir, "mod", "tidy")
	before := goOutput(t, dir, "run", ".", "-list-categories")
	require.Contains(t, before, "python-idiom")
	require.Contains(t, before, "git-workflow")

	_, err := bootstrap(newOSFileSystem(), dir, nil)
	require.NoError(t, err)
	assertGoCommand(t, dir, "mod", "tidy")

	assert.Equal(t, before, goOutput(t, dir, "run", ".", "-list-categories"))
	assertGoCommand(t, dir, "test", "./...")
}

func goOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err, "go %v", args)
	return string(out)
}
