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

package shader

import "github.com/unstablebuild/rune-go-sdk/term"

// Lazy is a Component that starts the first time it is drawn, so that it
// plays from when it first shows, and costs nothing while it stands in
// for an animation that may never need it, such as the fallback of a
// pixel shader.
type Lazy struct {
	newComponent  func() *Component
	comp          *Component
	width, height int
	closed        bool
}

// NewLazy returns a Lazy that plays the Component newComponent returns.
func NewLazy(newComponent func() *Component) *Lazy {
	return &Lazy{newComponent: newComponent}
}

// Resize satisfies tui.Component.
func (l *Lazy) Resize(width, height int) {
	l.width, l.height = width, height
	if l.comp != nil {
		l.comp.Resize(width, height)
	}
}

// Draw satisfies tui.Component. It starts the Component unless l is
// closed, which draws nothing.
func (l *Lazy) Draw(w term.Writer) {
	if l.comp == nil && !l.closed {
		l.comp = l.newComponent()
		l.comp.Resize(l.width, l.height)
	}
	if l.comp != nil {
		l.comp.Draw(w)
	}
}

// Done reports whether the Component started and played out.
func (l *Lazy) Done() bool {
	return l.comp != nil && l.comp.Done()
}

// Close closes the Component if it started, and keeps it from starting
// otherwise.
func (l *Lazy) Close() error {
	l.closed = true
	if l.comp == nil {
		return nil
	}
	return l.comp.Close()
}
