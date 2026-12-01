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

package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/unstablebuild/rune-go-sdk/term"
)

func TestConfigOnBackground(t *testing.T) {
	bg := term.NewRGBColor(0x1c, 0x1c, 0x1f)
	def := DefaultConfig()
	got := def.OnBackground(bg)

	tests := []struct {
		name     string
		def, got term.Attributes
		wantBg   term.Color
	}{
		{name: "paragraph takes the background", def: def.Paragraph, got: got.Paragraph, wantBg: bg},
		{name: "header takes the background", def: def.H2, got: got.H2, wantBg: bg},
		{name: "link takes the background", def: def.Link, got: got.Link, wantBg: bg},
		{name: "title keeps its own background", def: def.H1, got: got.H1, wantBg: term.ColorPurple},
		{name: "code keeps its own background", def: def.InlineCode, got: got.InlineCode,
			wantBg: term.ColorGray},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wantBg, tt.got.Bg)
			assert.Equal(t, tt.def.Fg, tt.got.Fg, "the foreground is kept")
			assert.Equal(t, tt.def.Attrs, tt.got.Attrs, "the attributes are kept")
		})
	}
	assert.Equal(t, term.ColorDefault, def.Paragraph.Bg, "the receiver is left alone")
}
