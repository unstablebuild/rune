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

func TestParseDocumentID(t *testing.T) {
	tests := []struct {
		in   string
		want int
		ok   bool
	}{
		{"d12", 12, true},
		{" d1 ", 1, true},
		{"d0", 0, false},
		{"d012", 0, false},
		{"s3", 0, false},
		{"d", 0, false},
		{"d-1", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, ok := ParseDocumentID(tt.in)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestKindIndexed(t *testing.T) {
	for k, want := range map[Kind]bool{KindText: true, KindSource: true, KindControl: false, KindView: false} {
		assert.Equal(t, want, k.Indexed(), k)
	}
}
