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

//go:build windows

package procattr

import (
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/sys/windows"
)

func TestTaskkillArgs(t *testing.T) {
	for _, tc := range []struct {
		name string
		pid  int
		want []string
	}{
		{"multi-digit pid", 1234, []string{"/T", "/F", "/PID", "1234"}},
		{"single-digit pid", 4, []string{"/T", "/F", "/PID", "4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, taskkillArgs(tc.pid))
		})
	}
}

func TestLeadsGroup(t *testing.T) {
	for _, tc := range []struct {
		name string
		attr *syscall.SysProcAttr
		want bool
	}{
		{"nil", nil, false},
		{"no group", &syscall.SysProcAttr{}, false},
		{"NewGroup", NewGroup(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, LeadsGroup(tc.attr))
		})
	}
}

func TestNewSessionIsNil(t *testing.T) {
	assert.Nil(t, NewSession(true, true))
}

func TestControlsTerminal(t *testing.T) {
	assert.False(t, ControlsTerminal(NewSession(true, true)))
	assert.False(t, ControlsTerminal(NewGroup()))
}

func TestHideConsole(t *testing.T) {
	for _, tc := range []struct {
		name string
		attr *syscall.SysProcAttr
		want uint32
	}{
		{"nil", nil, windows.CREATE_NO_WINDOW},
		{"no flags", &syscall.SysProcAttr{}, windows.CREATE_NO_WINDOW},
		{"NewGroup", NewGroup(), syscall.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var before uint32
			if tc.attr != nil {
				before = tc.attr.CreationFlags
			}
			got := HideConsole(tc.attr)
			assert.Equal(t, tc.want, got.CreationFlags)
			if tc.attr != nil {
				assert.Equal(t, before, tc.attr.CreationFlags, "attr must not be modified")
			}
		})
	}
}
