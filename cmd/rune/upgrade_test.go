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

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"unstable.build/rune/internal/ide/console/upgradeconsole"
)

func TestRegisterUpgradeCommandWithoutManager(t *testing.T) {
	require.NoError(t, registerUpgradeCommand(nil, nil))
}

func TestAutoCheckUpgrades(t *testing.T) {
	tests := []struct {
		name       string
		enabled    bool
		osPackaged string
		automated  bool
		want       bool
	}{
		{name: "interactive", enabled: true, want: true},
		{name: "disabled", enabled: false},
		{name: "os packaged", enabled: true, osPackaged: "true"},
		{name: "automated", enabled: true, automated: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultUpgradeConfig()
			cfg.autoCheckEnabled = tt.enabled
			assert.Equal(t, tt.want, autoCheckUpgrades(cfg, tt.osPackaged, tt.automated))
		})
	}
}

func TestAutomatedSession(t *testing.T) {
	tests := []struct {
		name      string
		exec      []string
		offscreen bool
		want      bool
	}{
		{name: "interactive"},
		{name: "exec", exec: []string{"-"}, want: true},
		{name: "offscreen exec", exec: []string{"-"}, offscreen: true, want: true},
		{name: "offscreen", offscreen: true, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exec, offscreen := *flagExec, *flagOffscreen
			t.Cleanup(func() { *flagExec, *flagOffscreen = exec, offscreen })
			*flagExec, *flagOffscreen = tt.exec, tt.offscreen
			assert.Equal(t, tt.want, automatedSession())
		})
	}
}

func TestUpgradeAliasTargetsConsoleCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.star")
	require.NoError(t, os.WriteFile(path, nil, 0o644))

	cfg, err := rootConfig(path)
	require.NoError(t, err)
	command, err := cfg.GetConfig("command")
	require.NoError(t, err)
	aliases, err := command.GetConfig("aliases")
	require.NoError(t, err)
	got, err := aliases.GetString(upgradeconsole.CommandName)
	require.NoError(t, err)
	require.Equal(t, "console "+upgradeconsole.CommandName, got)
}
