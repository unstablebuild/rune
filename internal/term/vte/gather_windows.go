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

package vte

import (
	"context"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// ptyGather drains a unix tty descriptor, which a Windows pty master does not
// have, so newPtyGather always reports false and the caller reads the master
// directly.
type ptyGather struct {
	ready chan []byte
	err   error
}

func newPtyGather(context.Context, workspaceapi.File) (*ptyGather, bool) { return nil, false }

func (g *ptyGather) release([]byte) {}
