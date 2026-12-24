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
	"errors"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// ptyWriteQueue polls a unix tty descriptor for writability, which a Windows
// pty master does not have, so newPtyWriteQueue always reports false and the
// caller writes to the master directly.
type ptyWriteQueue struct{}

func newPtyWriteQueue(context.Context, workspaceapi.File) (*ptyWriteQueue, bool) { return nil, false }

func (q *ptyWriteQueue) Write([]byte) (int, error) { return 0, errors.ErrUnsupported }
