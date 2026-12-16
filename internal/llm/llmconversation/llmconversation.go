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

// Package llmconversation reads stored agent conversations back: it reduces
// their messages to the text worth searching and reading, and finds the
// exchanges a conversation is made of. Rune and Rune Agent share it so that
// both read conversations the same way.
package llmconversation

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
)

// OutputLimit is the most runes of a tool result that are kept: the first
// three quarters and the last quarter, joined by a marker saying how many
// were left out.
const OutputLimit = 4000

// argLimit is the most runes of a tool call argument shown in its tool line.
const argLimit = 120

// The prefixes of user messages that restate earlier history. They are
// copies of Rune Agent's, which a test there keeps equal.
const (
	CompactSummaryPrefix = "Resume from the compacted context below and continue the user's current task immediately. " +
		"Do NOT restart the task, create a new plan, or ask for approval unless the user explicitly requests that. " +
		"The summary below captures the earlier portion of the conversation and the current state of work.\n\n"
	CompactResumePrefix = "Continue executing the approved plan immediately. " +
		"Do NOT create a new plan, ask for plan approval, or re-plan work that is already specified. " +
		"Keep implementing.\n\nCurrent state and progress from before compaction:\n\n"
	PlanApprovedPrefix = "Plan approved. Saved to "
)

// toolArgKeys are the tool call arguments worth showing, in the order they
// are shown.
var toolArgKeys = []string{"path", "file_path", "pattern", "query", "symbol", "command", "url"}

// Message is a stored message reduced to what is worth reading back.
type Message struct {
	Role string
	// Text is the message's own text (Content plus text parts); empty for
	// tool results.
	Text string
	// Tools are the message's tool calls, one line each: "→ read_file a/b.go".
	Tools []string
	// Tool and Output are a tool result's tool name and content, cut to
	// OutputLimit runes with a marker; empty for other messages. Only
	// transcripts write Output; Render leaves it out.
	Tool, Output string
}

// stored is the part of a stored llmapi.Message worth decoding. Fields it
// leaves out, such as reasoning and provider items, are skipped without
// being kept.
type stored struct {
	Role         string
	Content      string
	MultiContent []storedPart
	ToolCalls    []storedCall
	ToolCallID   string
	Name         string
	// Metadata and OtherContent are where older sessions kept tool calls and
	// parts.
	Metadata *struct {
		ToolCalls []storedCall
	}
	OtherContent []storedPart
}

type storedPart struct {
	Type llmapi.ContentPartType
	Text string
}

type storedCall struct {
	ID       string
	Function struct {
		Name      string
		Arguments string
	}
}

// Decode reads a JSON array of llmapi.Message. Message i of the array is
// out[i], so positions match the file. Reasoning, provider items and images
// are dropped, and tool results cut to OutputLimit, without being kept in
// memory.
func Decode(r io.Reader) ([]Message, error) {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("llmconversation: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return nil, errors.New("llmconversation: not a JSON array of messages")
	}
	var out []Message
	names := map[string]string{}
	for dec.More() {
		var m stored
		if err := dec.Decode(&m); err != nil {
			return nil, fmt.Errorf("llmconversation: message %d: %w", len(out)+1, err)
		}
		calls := m.ToolCalls
		if len(calls) == 0 && m.Metadata != nil {
			calls = m.Metadata.ToolCalls
		}
		parts := m.MultiContent
		if len(parts) == 0 {
			parts = m.OtherContent
		}
		out = append(out, reduce(m.Role, m.Content, parts, calls, m.ToolCallID, m.Name, names))
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("llmconversation: %w", err)
	}
	return out, nil
}

// FromLLM reduces messages already decoded, as dialoguemanager.Store.Get
// returns them, the same way Decode does.
func FromLLM(msgs []llmapi.Message) []Message {
	out := make([]Message, len(msgs))
	names := map[string]string{}
	for i, m := range msgs {
		parts := make([]storedPart, len(m.MultiContent))
		for j, p := range m.MultiContent {
			parts[j] = storedPart{Type: p.Type, Text: p.Text}
		}
		calls := make([]storedCall, len(m.ToolCalls))
		for j, c := range m.ToolCalls {
			calls[j].ID = c.ID
			calls[j].Function.Name = c.Function.Name
			calls[j].Function.Arguments = c.Function.Arguments
		}
		out[i] = reduce(string(m.Role), m.Content, parts, calls, m.ToolCallID, m.Name, names)
	}
	return out
}

// reduce builds a Message, recording the names of the tools called in names
// so that the results that follow can be attributed to them.
func reduce(
	role, content string, parts []storedPart, calls []storedCall, callID, name string, names map[string]string,
) Message {
	out := Message{Role: role}
	if role == string(llmapi.RoleTool) {
		out.Tool = names[callID]
		if out.Tool == "" {
			out.Tool = name
		}
		out.Output = Cut(joinText(content, parts), OutputLimit)
		return out
	}
	out.Text = joinText(content, parts)
	for _, c := range calls {
		names[c.ID] = c.Function.Name
		out.Tools = append(out.Tools, toolLine(c.Function.Name, c.Function.Arguments))
	}
	return out
}

func joinText(content string, parts []storedPart) string {
	texts := make([]string, 0, len(parts)+1)
	if strings.TrimSpace(content) != "" {
		texts = append(texts, content)
	}
	for _, p := range parts {
		if p.Type == llmapi.ContentPartTypeText && strings.TrimSpace(p.Text) != "" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// toolLine is "→ name arg arg", with at most two arguments worth showing.
func toolLine(name, arguments string) string {
	line := "→ " + name
	var args map[string]any
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return line
	}
	shown := 0
	for _, k := range toolArgKeys {
		s, ok := args[k].(string)
		if !ok || strings.TrimSpace(s) == "" {
			continue
		}
		line += " " + clip(strings.Join(strings.Fields(s), " "), argLimit)
		if shown++; shown == 2 {
			break
		}
	}
	return line
}

// clip cuts s to at most n runes, ending with "…" when it was cut.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// Cut keeps the first three quarters and the last quarter of the limit
// runes of s, joined by a line saying how many runes were left out; s
// unchanged when it fits.
func Cut(s string, limit int) string {
	n := utf8.RuneCountInString(s)
	if n <= limit {
		return s
	}
	r := []rune(s)
	head, tail := limit*3/4, limit/4
	return fmt.Sprintf("%s\n… %d runes left out …\n%s", string(r[:head]), n-head-tail, string(r[n-tail:]))
}

// An Exchange is a user message with text and what answers it, up to the next
// user message with text. First and Last are 1-based positions.
type Exchange struct{ First, Last int }

// Exchanges returns the exchanges of msgs in order. Messages before the first
// user message with text belong to none.
func Exchanges(msgs []Message) []Exchange {
	var out []Exchange
	for i, m := range msgs {
		if !opens(m) {
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].Last = i
		}
		out = append(out, Exchange{First: i + 1})
	}
	if len(out) > 0 {
		out[len(out)-1].Last = len(msgs)
	}
	return out
}

func opens(m Message) bool {
	return m.Role == string(llmapi.RoleUser) && strings.TrimSpace(m.Text) != ""
}

// Render writes msgs[first-1:last] as "user: …", "assistant: …" and tool
// lines, clamped to the messages that exist. Tool results are left out.
func Render(msgs []Message, first, last int) string {
	first, last = max(first, 1), min(last, len(msgs))
	if first > last {
		return ""
	}
	var b strings.Builder
	for _, m := range msgs[first-1 : last] {
		if m.Role == string(llmapi.RoleTool) || (m.Text == "" && len(m.Tools) == 0) {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		if m.Text != "" {
			fmt.Fprintf(&b, "%s: %s\n", m.Role, m.Text)
		} else {
			fmt.Fprintf(&b, "%s:\n", m.Role)
		}
		for _, t := range m.Tools {
			fmt.Fprintf(&b, "  %s\n", t)
		}
	}
	return b.String()
}

// Fingerprint identifies an exchange by its text: the user message and the
// first assistant text that answers it. The same exchange in a fork, an
// archived copy or a grown conversation has the same fingerprint.
func Fingerprint(msgs []Message, ex Exchange) uint64 {
	h := fnv.New64a()
	if ex.First < 1 || ex.First > len(msgs) {
		return h.Sum64()
	}
	_, _ = io.WriteString(h, msgs[ex.First-1].Text)
	_, _ = h.Write([]byte{0})
	for _, m := range msgs[ex.First:max(ex.First, min(ex.Last, len(msgs)))] {
		if m.Role == string(llmapi.RoleAssistant) && m.Text != "" {
			_, _ = io.WriteString(h, m.Text)
			break
		}
	}
	return h.Sum64()
}

// Context reports whether an exchange restates earlier history rather than
// adding to it: its user message is a compaction summary or the anchor of an
// approved plan.
func Context(msgs []Message, ex Exchange) bool {
	if ex.First < 1 || ex.First > len(msgs) {
		return false
	}
	text := msgs[ex.First-1].Text
	return strings.HasPrefix(text, CompactSummaryPrefix) ||
		strings.HasPrefix(text, CompactResumePrefix) ||
		strings.HasPrefix(text, PlanApprovedPrefix)
}
