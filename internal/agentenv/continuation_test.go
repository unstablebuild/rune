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
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestContinuation(t *testing.T) {
	c := Continuation{Op: "read", Docs: []string{"d1"}, Query: "q", Line: 40}
	tok := c.Encode()
	got, err := DecodeContinuation(tok, "read", []string{"d1"}, "q")
	assert.NoError(t, err)
	assert.Equal(t, 40, got.Line)
	for name, check := range map[string]func() error{
		"another op":    func() error { _, err := DecodeContinuation(tok, "search", []string{"d1"}, "q"); return err },
		"another doc":   func() error { _, err := DecodeContinuation(tok, "read", []string{"d2"}, "q"); return err },
		"another query": func() error { _, err := DecodeContinuation(tok, "read", []string{"d1"}, "r"); return err },
		"garbage":       func() error { _, err := DecodeContinuation("c1.???", "read", nil, "q"); return err },
	} {
		assert.ErrorIs(t, check(), ErrContinuation, name)
	}
}
