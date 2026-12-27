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
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
)

func TestCompactDialogueIndexKeepsEveryConversation(t *testing.T) {
	const compactions = 100
	for _, tc := range []struct {
		name   string
		plan   *dialoguemanager.ApprovedPlan
		prefix string
	}{
		{name: "without a plan", prefix: CompactSummaryPrefix},
		{name: "with an approved plan", prefix: CompactResumePrefix,
			plan: &dialoguemanager.ApprovedPlan{Path: "/plan.md", Body: "Do X"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := dialoguemanager.NewStore(storagestub.NewInMemoryService(), t.TempDir())
			require.NoError(t, store.Create(t.Context(), dialoguemanager.Dialogue{
				ID: "owl", ApprovedPlan: tc.plan, Messages: []llmapi.Message{{Role: llmapi.RoleSystem, Content: "sys"}},
			}))
			var want []indexEntry
			var wantIndex strings.Builder
			for i := 1; i <= compactions; i++ {
				// Every tenth recap is over the limit, and must be cut only once.
				recap := fmt.Sprintf("Fixed bug %d; tests pass.", i)
				if i%10 == 0 {
					recap += strings.Repeat(" And so on.", 40)
				}
				svc := &mockService{responses: []mockResponse{stopResponse(
					fmt.Sprintf("<summary>\nState %d.\n</summary>\n<recap>\n%s\n</recap>", i, recap))}}
				d, err := store.Get(t.Context(), "owl")
				require.NoError(t, err)
				d.Messages = append(d.Messages,
					llmapi.Message{Role: llmapi.RoleUser, Content: fmt.Sprintf("fix bug %d", i)},
					llmapi.Message{Role: llmapi.RoleAssistant, Content: "fixed"})

				msgs, archivedID, err := CompactDialogue(t.Context(), svc, llmapi.ModelEntry{}, store, d)
				require.NoError(t, err)
				want = append(want, indexEntry{name: archivedID, recap: clipRecap(recap)})
				fmt.Fprintf(&wantIndex, "- `%s`: %s\n", archivedID, clipRecap(recap))
				require.Equal(t, tc.prefix+"Conversation index, oldest first:\n"+wantIndex.String()+
					"\n"+recoveryTip+"\n\n"+fmt.Sprintf("Summary:\nState %d.", i),
					strings.TrimSuffix(msgs[len(msgs)-1].Content, CompactResumeSuffix))
				for _, m := range svc.requests[0].Messages[:len(svc.requests[0].Messages)-1] {
					require.NotContains(t, m.Content, "owl-archived", "the summarizer is not sent the index")
					require.NotContains(t, m.Content, recoveryTip)
				}
			}

			d, err := store.Get(t.Context(), "owl")
			require.NoError(t, err)
			got, ok := messagesIndex(d.Messages)
			require.True(t, ok)
			require.Len(t, got, compactions)
			assert.Equal(t, want, got)
			assert.Equal(t, "owl-archived", got[0].name)
			assert.Equal(t, "owl-archived-100", got[compactions-1].name)
			seen := make(map[string]bool)
			for _, e := range got {
				assert.False(t, seen[e.name], "%s is listed twice", e.name)
				seen[e.name] = true
				assert.NotEmpty(t, e.recap)
				assert.LessOrEqual(t, utf8.RuneCountInString(e.recap), maxRecapRunes)
				_, err := store.Get(t.Context(), e.name)
				assert.NoError(t, err, "an index name is the ID of a stored dialogue")
			}
		})
	}
}

func TestCompactDialogueRecoveryTip(t *testing.T) {
	t.Parallel()
	const tip = "If this summary is missing a detail, use the index to identify the relevant earlier agent, " +
		"then ask it a specific question with the existing talk_to_agent tool. It can wake the agent if it's inactive."
	for _, tc := range []struct {
		name    string
		private bool
		opts    []CompactOption
		want    bool
	}{
		{name: "by default", want: true},
		{name: "an agent that can talk with others", opts: []CompactOption{WithRecoveryTip(true)}, want: true},
		{name: "an agent that cannot", opts: []CompactOption{WithRecoveryTip(false)}},
		{name: "a private chat", private: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := &mockService{responses: []mockResponse{stopResponse("summary")}}
			msgs, _, err := CompactDialogue(t.Context(), svc, llmapi.ModelEntry{}, newMockStore(), dialoguemanager.Dialogue{
				ID: "d", Private: tc.private, Messages: []llmapi.Message{
					{Role: llmapi.RoleSystem, Content: "sys"}, {Role: llmapi.RoleUser, Content: "hi"},
				},
			}, tc.opts...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, strings.Contains(msgs[1].Content, "- `d-archived`: The user asked: hi\n\n"+tip+"\n\n"))
			assert.Equal(t, tc.want, strings.Contains(msgs[1].Content, TalkToAgentToolName))
		})
	}
}

func TestEarlierConversations(t *testing.T) {
	t.Parallel()
	user := func(content string) llmapi.Message { return llmapi.Message{Role: llmapi.RoleUser, Content: content} }
	unindexed := user(CompactSummaryPrefix + "Summary:\nold")
	for _, tc := range []struct {
		name     string
		messages []llmapi.Message
		archives [][]llmapi.Message // of the dialogue "d", in order
		want     []indexEntry
	}{
		{name: "a first conversation", messages: []llmapi.Message{user("hi")}},
		{
			name: "the index of the summary is carried over, also from the chat a fork copied",
			messages: []llmapi.Message{user(CompactSummaryPrefix +
				formatIndex([]indexEntry{{"owl-archived", "Did A."}, {"d-archived", "Did B: `x`: y."}}, true) + "Summary:\nnew")},
			archives: [][]llmapi.Message{{user("not read")}},
			want:     []indexEntry{{"owl-archived", "Did A."}, {"d-archived", "Did B: `x`: y."}},
		},
		{
			name:     "summaries from before there was an index are followed back",
			messages: []llmapi.Message{unindexed},
			archives: [][]llmapi.Message{{user("add a flag")}, {unindexed}, {unindexed, user("now test it\nplease")}},
			want: []indexEntry{
				{"d-archived", "The user asked: add a flag"},
				{"d-archived-2", "Continued earlier work; no recap was written."},
				{"d-archived-3", "The user asked: now test it"},
			},
		},
		{
			name:     "up to one that has an index",
			messages: []llmapi.Message{unindexed},
			archives: [][]llmapi.Message{
				{user("not read")},
				{user(CompactSummaryPrefix + formatIndex([]indexEntry{{"d-archived", "Did A."}}, false) + "Summary:\nold"), user("ship it")},
			},
			want: []indexEntry{{"d-archived", "Did A."}, {"d-archived-2", "The user asked: ship it"}},
		},
		{
			name:     "a cleared conversation starts afresh",
			messages: []llmapi.Message{user("something else")},
			archives: [][]llmapi.Message{{user("add a flag")}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := newMockStore()
			for i, msgs := range tc.archives {
				id := archiveID("d", i+1)
				require.NoError(t, store.Create(t.Context(), dialoguemanager.Dialogue{ID: id, Messages: msgs}))
			}
			d := dialoguemanager.Dialogue{ID: "d", Messages: tc.messages}
			got, err := earlierConversations(t.Context(), store, d, len(tc.archives)+1)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestAddIndexEntry(t *testing.T) {
	t.Parallel()
	entries := []indexEntry{{"d-archived", "Did A."}, {"d-archived-2", "Did B."}}
	assert.Equal(t, []indexEntry{{"d-archived-2", "Did B."}, {"d-archived", "Did C."}},
		addIndexEntry(entries, indexEntry{"d-archived", "Did C."}), "a name taken over is listed once, as the newest")
	assert.Equal(t, []indexEntry{{"d-archived", "Did A."}, {"d-archived-2", "Did B."}}, entries)
}

func TestCutIndex(t *testing.T) {
	t.Parallel()
	entries := []indexEntry{{"d-archived", "Did A."}, {"d-archived-2", "Did B."}}
	for _, tc := range []struct {
		name        string
		content     string
		wantEntries []indexEntry
		wantRest    string
		wantSummary bool
	}{
		{"an index and tip", CompactSummaryPrefix + formatIndex(entries, true) + "- `x`: y", entries, CompactSummaryPrefix + "- `x`: y", true},
		{"an index alone", CompactResumePrefix + formatIndex(entries, false) + "state", entries, CompactResumePrefix + "state", true},
		{"a summary without an index", CompactSummaryPrefix + "state", nil, CompactSummaryPrefix + "state", true},
		{"a user message", formatIndex(entries, true), nil, formatIndex(entries, true), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, rest, summary := cutIndex(tc.content)
			assert.Equal(t, tc.wantEntries, got)
			assert.Equal(t, tc.wantRest, rest)
			assert.Equal(t, tc.wantSummary, summary)
		})
	}
}

func TestCutRecap(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, raw, wantRest, wantRecap string
	}{
		{"after the summary", "<summary>S</summary>\n<recap>\nDid A,\n  then B.\n</recap>", "<summary>S</summary>\n", "Did A, then B."},
		{"a draft in the analysis is not it", "<analysis><recap>draft</recap></analysis><summary>S</summary><recap>Did A.</recap>",
			"<summary>S</summary>", "Did A."},
		{"none", "<summary>S</summary>", "<summary>S</summary>", ""},
		{"over the limit", "<recap>" + strings.Repeat("é", maxRecapRunes+1) + "</recap>", "",
			strings.Repeat("é", maxRecapRunes-1) + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rest, recap := cutRecap(tc.raw)
			assert.Equal(t, tc.wantRest, rest)
			assert.Equal(t, tc.wantRecap, recap)
			assert.Equal(t, recap, clipRecap(recap), "a recap is cut only once")
		})
	}
}
