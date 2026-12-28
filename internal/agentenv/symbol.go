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

package agentenv

import (
	"fmt"
	"time"
)

// Symbol is a handle on a symbol as one operation resolved it: where it
// was in which version of its file. A later operation that takes the
// handle checks that version before it trusts the location.
type Symbol struct {
	// ID names the handle within its dialogue, such as "s7".
	ID string `json:"id"`
	// Name is the symbol's qualified name, such as "Agent.SetEffort".
	Name      string `json:"name"`
	Kind      string `json:"kind,omitempty"`
	Signature string `json:"signature,omitempty"`
	Path      string `json:"path"`
	// Line and EndLine span the symbol's declaration, 1-based and
	// inclusive; Column is 1-based.
	Line    int `json:"line"`
	EndLine int `json:"end_line,omitempty"`
	Column  int `json:"column,omitempty"`
	// ContentHash is the SHA-256, in hex, of the file when the symbol was
	// resolved.
	ContentHash string    `json:"content_hash,omitempty"`
	Workspace   string    `json:"workspace,omitempty"`
	Doc         string    `json:"doc,omitempty"`
	CallID      string    `json:"call_id,omitempty"`
	Created     time.Time `json:"created"`
}

// Location returns "path:line" or "path:line–end".
func (s Symbol) Location() string {
	if s.EndLine > s.Line {
		return fmt.Sprintf("%s:%d–%d", s.Path, s.Line, s.EndLine)
	}
	return fmt.Sprintf("%s:%d", s.Path, s.Line)
}

func (s Symbol) sameAs(o Symbol) bool {
	return s.Name == o.Name && s.Path == o.Path && s.Line == o.Line &&
		s.Column == o.Column && s.ContentHash == o.ContentHash && s.Workspace == o.Workspace
}
