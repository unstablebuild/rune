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

package text

import (
	"context"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
)

// FileLocation is the line of a file a cursor is on.
type FileLocation struct {
	// URI is that of the file; zero when the cursor is on no line of a
	// file.
	URI workspaceapi.URI
	// Position is the line and the rune column of the cursor in the
	// file, from zero.
	Position term.Coordinates
	// Reason says why there is no file, for a tab that shows lines of
	// files, such as a diff on the line of a removed file.
	Reason string
}

// Locator is a tab that is no editor but whose cursor is on lines of
// files, as a diff's is. The commands run while it has the focus, such
// as those of the language servers, act on the line Location reports
// rather than on the tab, and the cursor history goes back to that
// line.
type Locator interface {
	tui.Handler
	Location() FileLocation
}

// Flushable is the content of a window that is no file but that the user
// can save, as a comment being written is. Saving it writes nothing: it
// dispatches an EventTypeFlush of FlushURI without a Resource, for its
// owner to act on.
type Flushable interface {
	tui.Handler
	FlushURI() workspaceapi.URI
}

type locationErrorKey struct{}

// WithLocationError returns ctx carrying err, the reason the
// Locator a command is aimed at has no file location, so a command that
// needs one can report it instead of a generic error.
func WithLocationError(ctx context.Context, err error) context.Context {
	return context.WithValue(ctx, locationErrorKey{}, err)
}

// LocationError returns the error WithLocationError put in ctx, or nil.
func LocationError(ctx context.Context) error {
	err, _ := ctx.Value(locationErrorKey{}).(error)
	return err
}
