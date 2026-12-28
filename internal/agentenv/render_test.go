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
	"time"

	"github.com/stretchr/testify/assert"
)

func TestSummary(t *testing.T) {
	one := 1
	ran := time.Date(2026, 12, 28, 14, 32, 5, 0, time.Local)
	tests := []struct {
		name string
		d    Descriptor
		want string
	}{
		{
			name: "part of a file",
			d: Descriptor{ID: "d12", Kind: KindSource, Lines: 7,
				Source: &Source{Path: "agent/agent.go", FileLines: 3407, StartLine: 232, EndLine: 238}},
			want: "d12 · source agent/agent.go L232–238 of 3407 lines",
		},
		{
			name: "a whole file",
			d: Descriptor{ID: "d1", Kind: KindSource, Lines: 3,
				Source: &Source{Path: "a.go", FileLines: 3, StartLine: 1, EndLine: 3}},
			want: "d1 · source a.go whole file of 3 lines",
		},
		{
			name: "a failed command",
			d: Descriptor{ID: "d3", Kind: KindProcess, Lines: 20, IsError: true,
				Process: &Process{Command: "go test ./...", State: ProcessExited, ExitCode: &one}},
			want: `d3 · process "go test ./..." exit 1 · 20 lines · error`,
		},
		{
			name: "a command's diagnostics",
			d: Descriptor{ID: "d7", Kind: KindProcess, Lines: 20, Items: 3, IsError: true,
				Process: &Process{Command: "go build", State: ProcessExited, ExitCode: &one}},
			want: `d7 · process "go build" exit 1 · 20 lines · 3 diagnostics · error`,
		},
		{
			name: "a lost command",
			d: Descriptor{ID: "d8", Kind: KindProcess, Lines: 2,
				Process: &Process{Command: "sleep 100", State: ProcessLost, Session: 9}},
			want: `d8 · process "sleep 100" lost · 2 lines`,
		},
		{
			name: "items, partial and expired",
			d: Descriptor{ID: "d4", Kind: KindMatches, Title: "SetEffort in agent/", Items: 14,
				Partial: "the search stopped at 14 matches", Expired: true},
			want: "d4 · matches SetEffort in agent/ · 14 items · partial: the search stopped at 14 matches · expired",
		},
		{
			name: "plain text names its tool",
			d:    Descriptor{ID: "d5", Kind: KindText, Lines: 1, Origin: Origin{Tool: "web_search"}},
			want: "d5 · text web_search · 1 line",
		},
		{
			name: "the agent's subject first and the time last",
			d: Descriptor{ID: "d6", Kind: KindProcess, Lines: 2, Subject: `the "baseline" run`,
				Process: &Process{Command: "go test", State: ProcessExited, ExitCode: new(int)},
				Origin:  Origin{Time: ran}},
			want: `d6 · "the \"baseline\" run" · process "go test" exit 0 · 2 lines · Dec 28 14:32:05`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Summary(tt.d))
		})
	}
}

func TestResultID(t *testing.T) {
	d := Descriptor{ID: "d7", Kind: KindText, Lines: 3}
	tests := []struct {
		name    string
		content string
		want    string
		ok      bool
	}{
		{"trailer", "output\n" + Trailer(d), "d7", true},
		{"shortened footer", "head\n" + ShortenedFooter(d, 900, 100), "d7", true},
		{"masked", Masked(d, 900), "d7", true},
		{"a bracket in the output itself", "[d3x] nope", "", false},
		{"no id", "plain output", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ResultID(tt.content)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}
