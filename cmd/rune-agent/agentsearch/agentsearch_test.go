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

package agentsearch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/handler/finder"
	"unstable.build/rune/internal/llm/llmconversation"
)

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    string
		want    query
		wantErr string
	}{{
		name: "by meaning",
		args: "scrollbar flicker",
		want: query{semantic: searchapi.SemanticRequest{Query: "scrollbar flicker", Meaning: true, Limit: 20}},
	}, {
		name: "by words, as typed",
		args: "-n 5 --meaning=false --prefix-last scroll fli",
		want: query{semantic: searchapi.SemanticRequest{Query: "scroll fli", PrefixLast: true, Limit: 5}},
	}, {
		name: "by regular expression",
		args: "-e retry.*backoff",
		want: query{regexp: true, regex: searchapi.RegexpRequest{Pattern: "retry.*backoff", Limit: 1000}},
	}, {
		name: "ignoring case searches by regular expression",
		args: "-i --limit 3 Flicker",
		want: query{regexp: true, regex: searchapi.RegexpRequest{Pattern: "Flicker", IgnoreCase: true, Limit: 3}},
	}, {
		name: "text as written searches by regular expression",
		args: "-F a.b(c",
		want: query{regexp: true, regex: searchapi.RegexpRequest{Pattern: `a\.b\(c`, Limit: 1000}},
	}, {
		name:    "an invalid regular expression",
		args:    "-e (",
		wantErr: "searchconversations: error parsing regexp: missing closing ): `(`",
	}, {
		name:    "meaning flags with a regular expression",
		args:    "-e --prefix-last x",
		wantErr: "searchconversations: --meaning and --prefix-last do not apply to a regular expression",
	}, {
		name:    "a negative limit",
		args:    "-n -1 x",
		wantErr: "searchconversations: --limit must not be negative",
	}, {
		name:    "nothing to search for",
		args:    "-e",
		wantErr: "usage: searchconversations " + synopsis,
	}, {
		name:    "an unknown flag",
		args:    "--bogus x",
		wantErr: "searchconversations: unknown flag: --bogus",
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs(ConversationsName, strings.Fields(tt.args))
			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestComplete(t *testing.T) {
	assert.Equal(t, []string{"--regexp"}, Complete([]string{"--re"}))
	assert.Equal(t, []string{"--meaning=false"}, Complete([]string{"x", "--m"}))
	assert.Empty(t, Complete([]string{"flicker"}))
	assert.Empty(t, Complete(nil))
}

func TestSearchMeaning(t *testing.T) {
	f := newFixture(t)
	chat := f.transcript("chat", scrollbarChat)
	archived := f.transcript("chat-archived", scrollbarChat)
	other := f.transcript("other", []llmconversation.Message{
		{Role: "user", Text: "Store plan approvals out of band"},
		{Role: "assistant", Text: "Done."},
	})
	exchange := func(path string, loc, end int) searchapi.SemanticResult {
		return searchapi.SemanticResult{Path: filepath.Base(path), Segment: "lines", Loc: loc, LocEnd: end}
	}
	f.search.semantic = []searchapi.SemanticResult{
		exchange(chat, 9, 22),
		exchange(archived, 9, 22),
		{Path: "gone.md", Segment: "lines", Loc: 1, LocEnd: 1},
		exchange(chat, 24, 28),
		exchange(other, 9, 13),
	}
	f.search.status = searchapi.SemanticStatus{Indexing: true, Message: "12 files left to index"}
	c, _ := f.h.corpus(ConversationsName)

	r := newResults("flicker")
	entries, err := f.h.searchMeaning(context.Background(), c, r,
		searchapi.SemanticRequest{Query: "flicker", Meaning: true, Limit: 20})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"Fix the scrollbar flicker",
		"Fix the scrollbar flicker · Now add a test",
		"Store plan approvals out of band",
	}, entries, "an archived copy of an exchange already listed, and files that are gone, are left out")
	assert.Equal(t, chat+":9", r.locate(entries[0]))
	assert.Equal(t, "3 matches for “flicker” · 12 files left to index", r.annotate("").Status)
	dirs, _ := f.search.asked()
	assert.Equal(t, []searchapi.Directory{dialoguemanager.TranscriptsSearchDirectory(f.transcripts)}, dirs)
	assert.Equal(t, 40, f.search.semReqs[0].Limit, "copies of exchanges are asked for room")

	entries, err = f.h.searchMeaning(context.Background(), c, newResults("flicker"),
		searchapi.SemanticRequest{Query: "flicker", Meaning: true, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"Fix the scrollbar flicker"}, entries)

	f.search.err = fmt.Errorf("declined: %w", searchapi.ErrNoIndex)
	_, err = f.h.searchMeaning(context.Background(), c, newResults("x"), searchapi.SemanticRequest{Query: "x"})
	assert.ErrorIs(t, err, searchapi.ErrNoIndex)
}

func TestRegexpSource(t *testing.T) {
	f := newFixture(t)
	chat := f.transcript("chat", scrollbarChat)
	writeFile(t, f.transcripts, "notes.md", "flicker\n")
	f.memory("commit_style.go", commitStyleMemory)
	f.memory("engine.go", "package main\n\n// Subjects\nfunc main() {}\n")

	tests := []struct {
		name        string
		command     string
		matches     []searchapi.RegexpResult
		err         error
		wantEntries []string
		wantLocated map[string]string
		wantStatus  string
		wantFailed  bool
	}{{
		name:    "conversations",
		command: ConversationsName,
		matches: []searchapi.RegexpResult{
			{Path: filepath.Base(chat), Line: 10, Text: "Fix the scrollbar flicker", Spans: [][2]int{{18, 25}}},
			{Path: filepath.Base(chat), Line: 21, Text: "The flicker comes from redrawing twice.", Spans: [][2]int{{4, 11}}},
			{Path: "notes.md", Line: 1, Text: "flicker", Spans: [][2]int{{0, 7}}},
		},
		wantEntries: []string{
			"Fix the scrollbar flicker",
			"Fix the scrollbar flicker · The flicker comes from redrawing twice.",
		},
		wantLocated: map[string]string{
			"Fix the scrollbar flicker": chat + ":10:19",
			"Fix the scrollbar flicker · The flicker comes from redrawing twice.": chat + ":21:5",
		},
		wantStatus: "2 matches in 1 conversation for /flicker/",
	}, {
		name:    "memories",
		command: MemoriesName,
		matches: []searchapi.RegexpResult{
			{Path: "commit_style.go", Line: 9, Text: `	return "Subjects start with an allowed verb."`, Spans: [][2]int{{9, 17}}},
			{Path: "engine.go", Line: 3, Text: "// Subjects", Spans: [][2]int{{3, 11}}},
		},
		wantEntries: []string{`commit-style · return "Subjects start with an allowed verb."`},
		wantStatus:  "1 match in 1 memory for /flicker/",
	}, {
		name:        "a failed search",
		command:     MemoriesName,
		err:         errors.New("boom"),
		wantEntries: []string{},
		wantStatus:  "Search failed: boom",
		wantFailed:  true,
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f.search.regexp, f.search.err = tt.matches, tt.err
			c, _ := f.h.corpus(tt.command)
			r := newResults("flicker")

			it, err := f.h.regexpSource(c, r, searchapi.RegexpRequest{Pattern: "flicker"})(context.Background())
			require.NoError(t, err)
			entries, err := iterator.ToSlice(context.Background(), it)
			require.NoError(t, err)

			assert.Equal(t, tt.wantEntries, entries)
			for entry, want := range tt.wantLocated {
				assert.Equal(t, want, r.locate(entry))
			}
			assert.Equal(t, tt.wantStatus, r.annotate("").Status)
			assert.Equal(t, tt.wantFailed, r.annotate("").Error)
			_, regexReqs := f.search.asked()
			assert.Equal(t, c.include, regexReqs[len(regexReqs)-1].Include)
		})
	}
}

func TestHandleCommand(t *testing.T) {
	t.Run("by meaning floats the results", func(t *testing.T) {
		f := newFixture(t)
		chat := f.transcript("chat", scrollbarChat)
		f.search.semantic = []searchapi.SemanticResult{{Path: filepath.Base(chat), Segment: "lines", Loc: 9, LocEnd: 22}}

		require.NoError(t, f.h.HandleCommand(context.Background(),
			textapi.Command{Name: ConversationsName, Args: []string{"flicker"}}))

		picker := f.wm.wait(t)
		assert.Equal(t, "Fix the scrollbar flicker", selection(t, picker))
		w := term.NewStringWriter(90, 40)
		picker.Resize(90, 40)
		picker.Draw(w)
		require.NoError(t, w.Flush())
		assert.Contains(t, w.String(), "The flicker comes from redrawing twice.", "the preview shows the transcript")
		assert.Contains(t, w.String(), "SEMANTIC")
	})
	t.Run("by regular expression floats the results at once", func(t *testing.T) {
		f := newFixture(t)
		f.memory("commit_style.go", commitStyleMemory)
		f.search.regexp = []searchapi.RegexpResult{{Path: "commit_style.go", Line: 9, Text: "Subjects", Spans: [][2]int{{0, 8}}}}

		require.NoError(t, f.h.HandleCommand(context.Background(),
			textapi.Command{Name: MemoriesName, Args: []string{"-e", "Subj"}}))

		assert.Equal(t, "commit-style · Subjects", selection(t, f.wm.wait(t)))
		dirs, _ := f.search.asked()
		assert.Equal(t, []searchapi.Directory{memory.Directory(f.memories)}, dirs)
	})
	t.Run("conversations not indexed by meaning point at -e", func(t *testing.T) {
		f := newFixture(t)
		f.search.err = fmt.Errorf("declined: %w", searchapi.ErrNoIndex)

		require.NoError(t, f.h.HandleCommand(context.Background(),
			textapi.Command{Name: ConversationsName, Args: []string{"flicker"}}))

		select {
		case msg := <-f.notes.msgs:
			assert.Equal(t, "Your conversations are not indexed by meaning. "+
				"Search them by regular expression with `searchconversations -e`.", msg)
		case <-time.After(5 * time.Second):
			t.Fatal("the user was not told")
		}
		assert.Zero(t, f.wm.count(), "no picker floats")
	})
	t.Run("errors", func(t *testing.T) {
		f := newFixture(t)
		require.NoError(t, os.Remove(f.memories))
		for _, tt := range []struct {
			cmd     textapi.Command
			wantErr string
		}{
			{textapi.Command{Name: MemoriesName, Args: []string{"x"}}, "searchmemories: there are no memories yet"},
			{textapi.Command{Name: ConversationsName}, "usage: searchconversations " + synopsis},
			{textapi.Command{Name: "searchelse", Args: []string{"x"}}, `agentsearch: unknown command "searchelse"`},
		} {
			assert.EqualError(t, f.h.HandleCommand(context.Background(), tt.cmd), tt.wantErr)
		}
		assert.Zero(t, f.wm.count())
	})
}

// selection waits for the picker to list its entries and returns the
// focused one.
func selection(t *testing.T, picker browserapi.Floating) string {
	t.Helper()
	var sel string
	require.Eventually(t, func() bool {
		s, ok := picker.Selection()
		sel = s
		return ok
	}, 5*time.Second, 5*time.Millisecond)
	return sel
}

var updated = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

// scrollbarChat is a conversation whose transcript has these sections:
// lines 9-10 the user, 12-13 an assistant tool call, 15-18 its read_file
// output, 20-22 the answer, then 24-25 a second user message and 27-28
// its answer.
var scrollbarChat = []llmconversation.Message{
	{Role: "user", Text: "Fix the scrollbar flicker"},
	{Role: "assistant", Tools: []string{"→ read_file internal/ui/scroll.go"}},
	{Role: "tool", Tool: "read_file", Output: "package ui\n\nfunc scroll() {}"},
	{Role: "assistant", Text: "The flicker comes from redrawing twice.\nSee scroll.go."},
	{Role: "user", Text: "Now add a test"},
	{Role: "assistant", Text: "Added TestScroll."},
}

const commitStyleMemory = `package main

import "context"

type CommitStyle struct{}

func (CommitStyle) ID() string { return "commit-style" }
func (CommitStyle) Content() string {
	return "Subjects start with an allowed verb.\nBodies wrap at ninety columns."
}
func (CommitStyle) userPreference() {}
func (CommitStyle) gitWorkflow()    {}
func (CommitStyle) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchDialogue(ctx, "brave-otter")
}

func init() { Register(CommitStyle{}) }
`

// fixture is a handler over temporary transcript and memory directories,
// with fakes for what it calls.
type fixture struct {
	t                     *testing.T
	h                     *Handler
	transcripts, memories string
	search                *fakeSearcher
	wm                    *fakeWindowManager
	notes                 *fakeNotifications
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		t:           t,
		transcripts: filepath.Join(t.TempDir(), "transcripts"),
		memories:    filepath.Join(t.TempDir(), "memory"),
		search:      &fakeSearcher{},
		wm:          &fakeWindowManager{floated: make(chan browserapi.Floating, 4)},
		notes:       &fakeNotifications{msgs: make(chan string, 4)},
	}
	require.NoError(t, os.Mkdir(f.transcripts, 0o700))
	require.NoError(t, os.Mkdir(f.memories, 0o700))
	f.h = New(Config{
		Searcher: f.search, TranscriptsDir: f.transcripts, MemoryDir: f.memories,
		Clients: finder.Clients{
			ResourceOpener: stubOpener{}, WindowManager: f.wm, Interrupter: term.NopInterrupter(),
			Notifications: f.notes, FileSystem: localFS{},
		},
	})
	t.Cleanup(func() {
		for range f.wm.count() {
			_ = (<-f.wm.floated).Close()
		}
	})
	return f
}

func (f *fixture) transcript(id string, msgs []llmconversation.Message) string {
	return writeTranscript(f.t, f.transcripts, id, msgs)
}

func (f *fixture) memory(name, content string) {
	writeFile(f.t, f.memories, name, content)
}

func writeTranscript(t *testing.T, dir, id string, msgs []llmconversation.Message) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, llmconversation.WriteTranscript(&b, llmconversation.TranscriptHeader{
		ID: id, Workspace: "file:///repo", Updated: updated,
	}, msgs))
	return writeFile(t, dir, dialoguemanager.TranscriptName(id), b.String())
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func readString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

// localFS reads the local filesystem by absolute path.
type localFS struct{ workspaceapi.FileSystem }

func (localFS) URI(path string) (workspaceapi.URI, error) {
	return workspaceapi.ParseURI("file://" + path)
}

func (localFS) OpenFile(path string, flag int, mode os.FileMode) (workspaceapi.File, error) {
	return os.OpenFile(path, flag, mode)
}

func (localFS) Stat(path string) (os.FileInfo, error) { return os.Stat(path) }

// fakeSearcher answers directory searches with canned results and records
// what it was asked.
type fakeSearcher struct {
	searchapi.Searcher
	semantic []searchapi.SemanticResult
	status   searchapi.SemanticStatus
	regexp   []searchapi.RegexpResult
	err      error

	mu        sync.Mutex
	dirs      []searchapi.Directory
	semReqs   []searchapi.SemanticRequest
	regexReqs []searchapi.RegexpRequest
}

func (f *fakeSearcher) SearchDirectory(_ context.Context, dir searchapi.Directory, req searchapi.SemanticRequest) (
	iterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error,
) {
	f.mu.Lock()
	f.dirs, f.semReqs = append(f.dirs, dir), append(f.semReqs, req)
	f.mu.Unlock()
	if f.err != nil {
		return nil, searchapi.SemanticStatus{}, f.err
	}
	return iterator.FromSlice(f.semantic), f.status, nil
}

func (f *fakeSearcher) RegexpSearchDirectory(_ context.Context, dir searchapi.Directory, req searchapi.RegexpRequest) (
	iterator.Iterator[searchapi.RegexpResult], error,
) {
	f.mu.Lock()
	f.dirs, f.regexReqs = append(f.dirs, dir), append(f.regexReqs, req)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return iterator.FromSlice(f.regexp), nil
}

// asked returns the directories searched and the regexp requests.
func (f *fakeSearcher) asked() ([]searchapi.Directory, []searchapi.RegexpRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dirs, f.regexReqs
}

// fakeWindowManager hands out the pickers it is asked to float.
type fakeWindowManager struct {
	browserapi.WindowManager
	mu      sync.Mutex
	n       int
	floated chan browserapi.Floating
}

type stubWindow uint64

func (w stubWindow) WindowID() uint64 { return uint64(w) }

func (*fakeWindowManager) Focus() (browserapi.Window, error) { return stubWindow(1), nil }

func (wm *fakeWindowManager) Floating(f browserapi.Floating, _ browserapi.FloatingConfig) (browserapi.Window, error) {
	wm.mu.Lock()
	wm.n++
	wm.mu.Unlock()
	wm.floated <- f
	return stubWindow(2), nil
}

func (wm *fakeWindowManager) count() int {
	wm.mu.Lock()
	defer wm.mu.Unlock()
	return wm.n
}

// wait returns the next picker floated, and leaves it to be closed when
// the test ends.
func (wm *fakeWindowManager) wait(t *testing.T) browserapi.Floating {
	t.Helper()
	select {
	case f := <-wm.floated:
		wm.floated <- f
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("no picker floated")
		return nil
	}
}

// stubOpener is a browserapi.ResourceOpener that opens nothing.
type stubOpener struct{ browserapi.ResourceOpener }

// fakeNotifications records the notifications it shows.
type fakeNotifications struct {
	browserapi.Notifications
	msgs chan string
}

func (n *fakeNotifications) Notify(_ browserapi.NotificationLevel, format string, args ...any) (string, error) {
	n.msgs <- fmt.Sprintf(format, args...)
	return "", nil
}
