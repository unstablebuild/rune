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
	"context"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// PromptOption describes a single selectable choice.
type PromptOption struct {
	Label       string
	Description string
	Value       string
	// RequiresInput indicates that selecting this option should
	// open a text input box so the user can type a response.
	RequiresInput bool
}

// PromptKind says what a prompt waits for.
type PromptKind uint8

const (
	// PromptKindQuestion waits for the user to answer a question.
	PromptKindQuestion PromptKind = iota
	// PromptKindPermission waits for the user to approve something.
	PromptKindPermission
)

// PromptRequest describes a prompt to show to the user.
type PromptRequest struct {
	Title  string
	Header string // short chip label (max 12 chars)
	// Body is optional markdown shown before the options. Text in it that
	// is not Rune's own must go through CodeSpan or EscapeMarkdown, or it
	// can hide what the user is asked to approve.
	Body        string
	Options     []PromptOption
	MultiSelect bool
	// Kind says what the prompt waits for, so a host can tell an
	// approval from a question where the chat is not in sight.
	Kind PromptKind
}

// PromptResponse holds the user's selection(s).
type PromptResponse struct {
	Values    []string // selected option Value(s)
	TextInput string   // text typed by the user (when a RequiresInput option was selected)
}

// Prompter allows tools to block and wait for user input.
type Prompter interface {
	Prompt(ctx context.Context, req PromptRequest) (PromptResponse, error)
}

var lineEndings = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

// CodeSpan returns markdown that shows s as code. Line endings show as
// blanks, since a blank line would end the span and leave the rest of s to
// be read as markup.
func CodeSpan(s string) string {
	s = lineEndings.Replace(s)
	// CommonMark lets a span hold backticks when a longer run delimits it.
	longest, run := 0, 0
	for _, r := range s {
		if r != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

// CommandLine returns words as one line of shell, so that those holding
// spaces, quotes or characters that cannot be seen read as the separate
// words they are.
func CommandLine(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		q, err := syntax.Quote(w, syntax.LangBash)
		if err != nil {
			q = strconv.Quote(w)
		}
		quoted[i] = q
	}
	return strings.Join(quoted, " ")
}

// EscapeMarkdown returns markdown that shows s as it is, each of its lines
// as a paragraph.
func EscapeMarkdown(s string) string {
	var b strings.Builder
	for line := range strings.FieldsFuncSeq(s, func(r rune) bool { return r == '\n' || r == '\r' }) {
		// Indented text would be a code block, where a backslash is not
		// an escape.
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		for _, r := range line {
			if r < 0x80 && strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", r) {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}
