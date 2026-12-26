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

package llmconversation

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
)

func decodeFile(t *testing.T, name string) []Message {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	require.NoError(t, err)
	defer f.Close()
	msgs, err := Decode(f)
	require.NoError(t, err)
	return msgs
}

func TestDecode(t *testing.T) {
	tests := []struct {
		file string
		want []Message
	}{
		{
			file: "session.json",
			want: []Message{
				{Role: "user", Text: "Fix the scrollbar flicker"},
				{Role: "assistant", Tools: []string{"→ read_file internal/ui/scroll.go"}},
				{Role: "tool", Tool: "read_file", Output: "package ui\n\nfunc scroll() {}"},
				{Role: "assistant", Text: "The flicker comes from redrawing twice.\nSee scroll.go."},
				{Role: "user"},
				{Role: "assistant", Text: "Nice screenshot."},
				{Role: "user", Text: "Now add a test"},
				{Role: "assistant", Text: "Added TestScroll."},
			},
		},
		{
			file: "legacy.json",
			want: []Message{
				{Role: "user", Text: "Where is the config read?"},
				{Role: "assistant", Tools: []string{"→ search_content cmd LoadConfig"}},
				{Role: "tool", Tool: "search_content", Output: "cmd/rune/config.go:12"},
				{Role: "assistant", Text: "In cmd/rune/config.go."},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.file, func(t *testing.T) {
			assert.Equal(t, tc.want, decodeFile(t, tc.file))
		})
	}
}

func TestDecodeMatchesFromLLM(t *testing.T) {
	data, err := os.ReadFile("testdata/session.json")
	require.NoError(t, err)
	var msgs []llmapi.Message
	require.NoError(t, json.Unmarshal(data, &msgs))
	assert.Equal(t, decodeFile(t, "session.json"), FromLLM(msgs))
}

func TestDecodeErrors(t *testing.T) {
	for name, in := range map[string]string{
		"not an array":      `{"Role": "user"}`,
		"malformed element": `[{"Role": "user", "Content": "a"}, {"Role": 3}]`,
		"truncated":         `[{"Role": "user", "Content": "a"}`,
		"empty":             ``,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Decode(strings.NewReader(in))
			assert.Error(t, err)
		})
	}
}

func TestToolLines(t *testing.T) {
	long := strings.Repeat("x", 200)
	tests := []struct {
		name, args, want string
	}{
		{"no arguments", ``, "→ list"},
		{"bad JSON", `{`, "→ list"},
		{"keys in order", `{"query":"q","path":"p","command":"c"}`, "→ list p q"},
		{"non-strings skipped", `{"path":3,"pattern":"a.*b"}`, "→ list a.*b"},
		{"blank skipped", `{"path":"  ","url":"https://x"}`, "→ list https://x"},
		{"newlines folded", `{"command":"go test\n  ./..."}`, "→ list go test ./..."},
		{"long cut", `{"path":"` + long + `"}`, "→ list " + strings.Repeat("x", 119) + "…"},
		{"command only", `{"cmd":"git status","shell":null,"tty":false,"workdir":"/w"}`, "→ list git status"},
		{"list of strings", `{"command":["exec","edit main.go"]}`, "→ list exec edit main.go"},
		{"list of others", `{"command":[1,2],"path":[]}`, "→ list"},
		{"unknown keys as written", `{"taskId":"7","n":3,"status":"done","note":"x"}`, "→ list 7 done"},
		{"known key wins", `{"description":"d","path":"p"}`, "→ list p"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, toolLine("list", tc.args))
		})
	}
}

func TestAttachmentsDoNotRepeatTheMessage(t *testing.T) {
	const header = `Rune attachment v1: {"id":"attachment-1","name":"a.png"}`
	tests := []struct {
		name, content string
		parts         []string
		want          string
	}{
		{"same text", "look at this", []string{"look at this", header}, "look at this\n" + header},
		{
			"placeholders for names", "why does scroll.go flicker in ui.go?",
			[]string{"why does <attachment-1> flicker in <attachment-2>?", header},
			"why does scroll.go flicker in ui.go?\n" + header,
		},
		{"only an attachment", "a.png", []string{"<attachment-1>", header}, "a.png\n" + header},
		{"another text", "/review", []string{"Review the changes.", header}, "/review\nReview the changes.\n" + header},
		{"text around it differs", "see a.go", []string{"see <attachment-1> now"}, "see a.go\nsee <attachment-1> now"},
		{"no content", "", []string{"look", "<attachment-1>"}, "look\n<attachment-1>"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := llmapi.Message{Role: llmapi.RoleUser, Content: tc.content}
			for _, p := range tc.parts {
				m.MultiContent = append(m.MultiContent, llmapi.ContentPart{Type: llmapi.ContentPartTypeText, Text: p})
			}
			assert.Equal(t, tc.want, FromLLM([]llmapi.Message{m})[0].Text)
		})
	}
}

func TestCommandOutputIsWrittenAsLines(t *testing.T) {
	tests := []struct {
		name, content, want string
	}{
		{
			"exited", `{"exit_code":1,"output":"a \"b\"\n\tc \u003cd\u003e\n","wall_time_seconds":0.5}`,
			`{"exit_code":1,"wall_time_seconds":0.5}` + "\na \"b\"\n\tc <d>",
		},
		{
			"still running", `{"session_id":3,"output":"one\r\ntwo","wall_time_seconds":2}`,
			`{"session_id":3,"wall_time_seconds":2}` + "\none\ntwo",
		},
		{"no output", `{"output":"","wall_time_seconds":2}`, `{"wall_time_seconds":2}`},
		{
			"shortened inside an escape",
			`{"exit_code":0,"output":"one\ntwo\` + "\n…[bytes 9-90 omitted]…\n" + `nthree\nfour","wall_time_seconds":1}` +
				"\n[shortened from 99 tokens]",
			`{"exit_code":0,"wall_time_seconds":1}` + "\none\ntwo\\\n…[bytes 9-90 omitted]…\nnthree\nfour\n[shortened from 99 tokens]",
		},
		{
			"control characters stay escaped", `{"exit_code":0,"output":"\u001b[1mx\u0000","wall_time_seconds":1}`,
			`{"exit_code":0,"wall_time_seconds":1}` + "\n" + `\u001b[1mx\u0000`,
		},
		{"cut short", `{"exit_code":0,"output":"one\ntwo`, `{"exit_code":0,"output":"one\ntwo`},
		{"other JSON", `{"task":{"output":"a\nb"}}`, `{"task":{"output":"a\nb"}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msgs := FromLLM([]llmapi.Message{{Role: llmapi.RoleTool, Name: "exec_command", Content: tc.content}})
			assert.Equal(t, tc.want, msgs[0].Output)
		})
	}
}

func TestCut(t *testing.T) {
	assert.Equal(t, "short", Cut("short", 8))
	got := Cut(strings.Repeat("a", 6)+strings.Repeat("é", 6)+strings.Repeat("z", 6), 8)
	assert.Equal(t, "aaaaaa\n… 10 runes left out …\nzz", got)

	msgs := FromLLM([]llmapi.Message{
		{Role: llmapi.RoleTool, Content: strings.Repeat("o", OutputLimit+500)},
	})
	assert.Contains(t, msgs[0].Output, "… 500 runes left out …")
}

func TestExchanges(t *testing.T) {
	tests := []struct {
		name string
		msgs []Message
		want []Exchange
	}{
		{"none", nil, nil},
		{
			name: "user messages without text continue the exchange",
			msgs: decodeFile(t, "session.json"),
			want: []Exchange{{1, 6}, {7, 8}},
		},
		{
			name: "messages before the first user message belong to none",
			msgs: []Message{{Role: "system", Text: "be nice"}, {Role: "user", Text: "hi"}, {Role: "assistant", Text: "hello"}},
			want: []Exchange{{2, 3}},
		},
		{
			name: "a trailing user message is its own exchange",
			msgs: []Message{{Role: "user", Text: "a"}, {Role: "user", Text: "b"}},
			want: []Exchange{{1, 1}, {2, 2}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Exchanges(tc.msgs))
		})
	}
}

func TestRender(t *testing.T) {
	msgs := decodeFile(t, "session.json")
	first := "user: Fix the scrollbar flicker\n" +
		"\nassistant:\n  → read_file internal/ui/scroll.go\n" +
		"\nassistant: The flicker comes from redrawing twice.\nSee scroll.go.\n" +
		"\nassistant: Nice screenshot.\n"
	tests := []struct {
		name        string
		first, last int
		want        string
	}{
		{"first exchange", 1, 6, first},
		{"clamped", -3, 100, first + "\nuser: Now add a test\n\nassistant: Added TestScroll.\n"},
		{"past the end", 20, 30, ""},
		{"reversed", 5, 2, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Render(msgs, tc.first, tc.last))
		})
	}
}

func TestFingerprint(t *testing.T) {
	session := decodeFile(t, "session.json")
	fork := decodeFile(t, "fork.json")
	archived := decodeFile(t, "archived.json")
	fp := func(msgs []Message) []uint64 {
		var out []uint64
		for _, ex := range Exchanges(msgs) {
			out = append(out, Fingerprint(msgs, ex))
		}
		return out
	}
	s, f, a := fp(session), fp(fork), fp(archived)
	require.Len(t, s, 2)
	require.Len(t, f, 2)
	require.Len(t, a, 3)
	assert.Equal(t, s[0], f[0], "a fork shares its parent's exchanges")
	assert.NotEqual(t, s[1], f[1], "what follows the fork point is new")
	assert.Equal(t, s[1], a[2], "an archived copy shares the exchanges it kept")
	assert.NotEqual(t, s[0], s[1])
	assert.Equal(t, Fingerprint(nil, Exchange{}), Fingerprint(session, Exchange{First: 40, Last: 41}))
}

func TestContext(t *testing.T) {
	archived := decodeFile(t, "archived.json")
	var got []bool
	for _, ex := range Exchanges(archived) {
		got = append(got, Context(archived, ex))
	}
	assert.Equal(t, []bool{true, true, false}, got)
	resume := []Message{{Role: "user", Text: CompactResumePrefix + "state"}}
	assert.True(t, Context(resume, Exchange{1, 1}))
	assert.False(t, Context(resume, Exchange{2, 2}))
}
