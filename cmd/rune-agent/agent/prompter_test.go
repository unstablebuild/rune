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

package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCodeSpan(t *testing.T) {
	for _, tt := range []struct{ name, in, want string }{
		{"plain", "a.go", "`a.go`"},
		{"markup", "*a* <b> &lt;", "`*a* <b> &lt;`"},
		{"backticks", "a `b` c", "``a `b` c``"},
		{"backticks inside", "a``b", "```a``b```"},
		{"a backtick at the start", "`a", "`` `a ``"},
		{"line endings", "a\nb\r\nc\rd", "`a b c d`"},
		{"blank lines", "a\n\n<!--", "`a  <!--`"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, CodeSpan(tt.in))
		})
	}
}

func TestCommandLine(t *testing.T) {
	for _, tt := range []struct {
		name  string
		words []string
		want  string
	}{
		{"none", nil, ""},
		{"plain", []string{"go", "test", "./..."}, "go test ./..."},
		{"an empty word", []string{"a", "", "b"}, "a '' b"},
		{"spaces", []string{"sh", "-c", "rm -rf ~"}, "sh -c 'rm -rf ~'"},
		{"line endings", []string{"a\n\nb\r"}, `$'a\n\nb\r'`},
		{"characters that cannot be seen", []string{"a\u200b\u202e\x1b"}, `$'a\u200b\u202e\x1b'`},
		{"a null, which no shell takes", []string{"a\x00b"}, `"a\x00b"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, CommandLine(tt.words))
		})
	}
}

func TestEscapeMarkdown(t *testing.T) {
	for _, tt := range []struct{ name, in, want string }{
		{"empty", "", ""},
		{"plain", "Sign in 漢字", "Sign in 漢字"},
		{"markup", "*a* <!-- [b](c) `d` &lt; \\", "\\*a\\* \\<\\!\\-\\- \\[b\\]\\(c\\) \\`d\\` \\&lt\\; \\\\"},
		{"lines", "a\nb\r\nc\n\n\nd\n", "a\n\nb\n\nc\n\nd"},
		{"indented lines", "    a\n\n\tb  \n   \n", "a\n\nb"},
		{"blocks", "# a\n- b\n1. c\n> d\n---", "\\# a\n\n\\- b\n\n1\\. c\n\n\\> d\n\n\\-\\-\\-"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, EscapeMarkdown(tt.in))
		})
	}
}
