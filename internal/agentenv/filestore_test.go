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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestStore(t *testing.T, opts ...FileStoreOption) (*FileStore, string) {
	t.Helper()
	root := t.TempDir()
	return NewFileStore(func(d string) string { return filepath.Join(root, d) }, opts...), root
}

func TestFileStorePutAndRead(t *testing.T) {
	text := "alpha\nβeta\n\ngamma"
	tests := []struct {
		name     string
		from, to int
		want     []string
	}{
		{"all", 1, 4, []string{"alpha", "βeta", "", "gamma"}},
		{"middle", 2, 3, []string{"βeta", ""}},
		{"last without newline", 4, 4, []string{"gamma"}},
		{"clamped", -5, 99, []string{"alpha", "βeta", "", "gamma"}},
		{"past the end", 5, 9, nil},
	}
	s, _ := newTestStore(t)
	d, err := s.Put("chat", Document{Text: text, Origin: Origin{Tool: "bash", CallID: "c1"}})
	require.NoError(t, err)
	assert.Equal(t, "d1", d.ID)
	assert.Equal(t, KindText, d.Kind)
	assert.Equal(t, 4, d.Lines)
	assert.Equal(t, int64(len(text)), d.Bytes)
	assert.True(t, d.Complete())
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.ReadLines("chat", "d1", tt.from, tt.to)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFileStoreSourceNumbering(t *testing.T) {
	s, _ := newTestStore(t)
	d, err := s.Put("chat", Document{
		Kind:   KindSource,
		Text:   "l10\nl11\nl12\n",
		Source: &Source{Path: "a.go", FileLines: 40, StartLine: 10, EndLine: 12},
	})
	require.NoError(t, err)
	assert.Equal(t, 10, d.FirstLine())
	assert.Equal(t, 12, d.LastLine())
	got, err := s.ReadLines("chat", d.ID, 11, 30)
	require.NoError(t, err)
	assert.Equal(t, []string{"l11", "l12"}, got)
}

func TestFileStoreReadBytes(t *testing.T) {
	tests := []struct {
		name          string
		offset        int64
		limit         int
		want          string
		wantTotalSize int64
	}{
		{"all", 0, 0, "aé😀z", 8},
		{"start inside a character moves forward", 2, 0, "😀z", 8},
		{"end inside a character moves back", 0, 4, "aé", 8},
		{"past the end", 99, 4, "", 8},
	}
	s, _ := newTestStore(t)
	_, err := s.Put("chat", Document{Text: "aé😀z"})
	require.NoError(t, err)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, total, err := s.ReadBytes("chat", "d1", tt.offset, tt.limit)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantTotalSize, total)
		})
	}
}

func TestFileStoreItems(t *testing.T) {
	s, _ := newTestStore(t)
	d, err := s.Put("chat", Document{
		Kind:  KindMatches,
		Text:  "a.go:1:x\nb.go:2:y\nc.go:3:z\n",
		Items: []any{Match{Path: "a.go", Line: 1}, Match{Path: "b.go", Line: 2}, Match{Path: "c.go", Line: 3}},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, d.Items)
	raw, err := s.ReadItems("chat", d.ID, 1, 5)
	require.NoError(t, err)
	require.Len(t, raw, 2)
	var m Match
	require.NoError(t, json.Unmarshal(raw[1], &m))
	assert.Equal(t, Match{Path: "c.go", Line: 3}, m)
}

func TestFileStoreLineSpan(t *testing.T) {
	s, _ := newTestStore(t)
	d, err := s.Put("chat", Document{
		Kind: KindSource, Text: "ab\ncdé\nlast",
		Source: &Source{Path: "a.go", FileLines: 30, StartLine: 20, EndLine: 22},
	})
	require.NoError(t, err)
	for _, tt := range []struct {
		line       int
		start, end int64
	}{{20, 0, 2}, {21, 3, 7}, {22, 8, 12}} {
		start, end, err := s.LineSpan("chat", d.ID, tt.line)
		require.NoError(t, err)
		assert.Equal(t, [2]int64{tt.start, tt.end}, [2]int64{start, end}, "line %d", tt.line)
	}
	_, _, err = s.LineSpan("chat", d.ID, 19)
	assert.Error(t, err)
}

func TestFileStoreReopenKeepsIDs(t *testing.T) {
	root := t.TempDir()
	dirFor := func(d string) string { return filepath.Join(root, d) }
	s := NewFileStore(dirFor)
	for i := range 3 {
		_, err := s.Put("chat", Document{Text: fmt.Sprintf("out %d", i), Origin: Origin{CallID: "same"}})
		require.NoError(t, err)
	}
	reopened := NewFileStore(dirFor)
	docs, err := reopened.ByCall("chat", "same")
	require.NoError(t, err)
	require.Len(t, docs, 3)
	assert.Equal(t, []string{"d1", "d2", "d3"}, []string{docs[0].ID, docs[1].ID, docs[2].ID})
	got, _, err := reopened.ReadBytes("chat", "d2", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "out 1", got)
	d, err := reopened.Put("chat", Document{Text: "next"})
	require.NoError(t, err)
	assert.Equal(t, "d4", d.ID)
}

func TestFileStoreRecoversUnfinishedDocuments(t *testing.T) {
	s, root := newTestStore(t)
	_, err := s.Put("chat", Document{Text: "whole"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "chat", "2.txt"), []byte("half of a\nstr"), 0o600))

	reopened := NewFileStore(func(d string) string { return filepath.Join(root, d) })
	d, err := reopened.Get("chat", "d2")
	require.NoError(t, err)
	assert.False(t, d.Complete())
	assert.Equal(t, 2, d.Lines)
	got, err := reopened.ReadLines("chat", "d2", 1, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"half of a", "str"}, got)
}

func TestFileStoreCaps(t *testing.T) {
	t.Run("a document past its cap keeps its head and says so", func(t *testing.T) {
		s, _ := newTestStore(t, WithLimits(10, 0))
		d, err := s.Put("chat", Document{Text: "line one\nline two\n", Partial: "producer cap"})
		require.NoError(t, err)
		assert.Equal(t, "producer cap; the store kept the first 9 of 18 bytes", d.Partial)
		got, _, err := s.ReadBytes("chat", d.ID, 0, 0)
		require.NoError(t, err)
		assert.Equal(t, "line one\n", got)
	})
	t.Run("a dialogue past its cap expires its oldest documents", func(t *testing.T) {
		s, _ := newTestStore(t, WithLimits(0, 10))
		for _, text := range []string{"aaaaaa", "bbbbbb", "cccccc"} {
			_, err := s.Put("chat", Document{Text: text})
			require.NoError(t, err)
		}
		d1, err := s.Get("chat", "d1")
		require.NoError(t, err)
		assert.True(t, d1.Expired)
		_, err = s.ReadLines("chat", "d1", 1, 1)
		require.ErrorIs(t, err, ErrExpired)
		got, _, err := s.ReadBytes("chat", "d3", 0, 0)
		require.NoError(t, err)
		assert.Equal(t, "cccccc", got)
		n, bytes, err := s.Usage("chat")
		require.NoError(t, err)
		assert.Equal(t, 3, n)
		assert.LessOrEqual(t, bytes, int64(10))
	})
}

func TestFileStoreFork(t *testing.T) {
	s, _ := newTestStore(t)
	for _, call := range []string{"c1", "c2", "c3"} {
		_, err := s.Put("parent", Document{Text: "out of " + call, Origin: Origin{CallID: call}})
		require.NoError(t, err)
	}
	_, err := s.PutSymbol("parent", Symbol{Name: "A", Path: "a.go", Line: 1, CallID: "c1"})
	require.NoError(t, err)
	_, err = s.PutSymbol("parent", Symbol{Name: "B", Path: "a.go", Line: 9, CallID: "c3"})
	require.NoError(t, err)

	require.NoError(t, s.Fork("parent", "fork", func(call string) bool { return call != "c3" }))
	docs, err := s.List("fork")
	require.NoError(t, err)
	assert.Equal(t, []string{"d1", "d2"}, []string{docs[0].ID, docs[1].ID})
	_, err = s.Symbol("fork", "s1")
	require.NoError(t, err)
	_, err = s.Symbol("fork", "s2")
	require.ErrorIs(t, err, ErrNotFound)

	d, err := s.Put("fork", Document{Text: "fork's own"})
	require.NoError(t, err)
	assert.Equal(t, "d4", d.ID, "a fork's new IDs follow every ID of its parent")
	sym, err := s.PutSymbol("fork", Symbol{Name: "C", Path: "c.go", Line: 1})
	require.NoError(t, err)
	assert.Equal(t, "s3", sym.ID)

	require.NoError(t, s.Delete("parent"))
	got, _, err := s.ReadBytes("fork", "d2", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "out of c2", got, "an inherited payload outlives its first dialogue")
	_, err = s.Get("parent", "d1")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestFileStoreSubjects(t *testing.T) {
	s, root := newTestStore(t)
	long := strings.Repeat("x", MaxSubjectRunes+10)
	d, err := s.Put("chat", Document{Text: "PASS", Subject: "  the test run\nbefore   the fix "})
	require.NoError(t, err)
	assert.Equal(t, "the test run before the fix", d.Subject, "a subject is one line")
	cut, err := s.Put("chat", Document{Text: "x", Subject: long})
	require.NoError(t, err)
	assert.Equal(t, MaxSubjectRunes, len([]rune(cut.Subject)))

	got, err := s.SetSubject("chat", d.ID, "baseline")
	require.NoError(t, err)
	assert.Equal(t, "baseline", got.Subject)
	assert.Equal(t, d.Hash, got.Hash, "the content stays as it was stored")
	require.NoError(t, s.Fork("chat", "fork", func(string) bool { return true }))
	_, err = s.SetSubject("fork", d.ID, "")
	require.NoError(t, err)

	reopened := NewFileStore(func(d string) string { return filepath.Join(root, d) })
	kept, err := reopened.Get("chat", d.ID)
	require.NoError(t, err)
	assert.Equal(t, "baseline", kept.Subject, "a subject outlives its store, and a fork's own does not change it")
	forked, err := reopened.Get("fork", d.ID)
	require.NoError(t, err)
	assert.Empty(t, forked.Subject)
	text, _, err := reopened.ReadBytes("chat", d.ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "PASS", text)

	_, err = s.SetSubject("chat", "d9", "x")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestFileStoreWithhold(t *testing.T) {
	s, root := newTestStore(t)
	d, err := s.Put("chat", Document{Text: "token=hunter2\n", Items: []any{Match{Path: "a", Line: 1}}})
	require.NoError(t, err)
	require.NoError(t, s.Withhold("chat", d.ID, "a hook blocked it"))
	for _, read := range []func() error{
		func() error { _, err := s.ReadLines("chat", d.ID, 1, 1); return err },
		func() error { _, _, err := s.ReadBytes("chat", d.ID, 0, 0); return err },
		func() error { _, err := s.ReadItems("chat", d.ID, 0, 0); return err },
		func() error { _, err := s.Import("other", "chat", "", []string{d.ID}); return err },
	} {
		require.ErrorIs(t, read(), ErrWithheld)
	}
	res, err := Search(s, "chat", []string{d.ID}, SearchOptions{Pattern: "hunter2"}, "")
	require.NoError(t, err)
	assert.Empty(t, res.Hits)
	assert.Equal(t, []string{d.ID + ": its content was withheld"}, res.Skipped)
	_, err = os.Stat(filepath.Join(root, "chat", "1.txt"))
	assert.ErrorIs(t, err, os.ErrNotExist, "the content is gone from disk")

	reopened, err := NewFileStore(func(d string) string { return filepath.Join(root, d) }).Get("chat", d.ID)
	require.NoError(t, err)
	assert.Equal(t, "a hook blocked it", reopened.Withheld)
	_, bytes, err := s.Usage("chat")
	require.NoError(t, err)
	assert.Zero(t, bytes)
}

func TestFileStoreImport(t *testing.T) {
	s, _ := newTestStore(t)
	_, err := s.Put("parent", Document{Text: "secret", Private: true})
	require.NoError(t, err)
	shared, err := s.Put("parent", Document{
		Kind: KindMatches, Text: "a.go:1:x\n", Items: []any{Match{Path: "a.go", Line: 1}}, Subject: "where x is",
	})
	require.NoError(t, err)
	_, err = s.Put("child", Document{Text: "child's first"})
	require.NoError(t, err)

	got, err := s.Import("child", "parent", "c7", []string{shared.ID})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "d2", got[0].ID)
	assert.Equal(t, "parent/d2", got[0].Origin.ImportedFrom)
	assert.Equal(t, "c7", got[0].Origin.CallID, "the copy belongs to the call that imported it")
	assert.Equal(t, 1, got[0].Items)
	assert.Equal(t, "where x is", got[0].Subject)

	_, err = s.Import("child", "parent", "", []string{"d1"})
	require.ErrorContains(t, err, "private")
}

func TestFileStoreSymbolsAndBlobs(t *testing.T) {
	s, _ := newTestStore(t)
	a, err := s.PutSymbol("chat", Symbol{Name: "A", Path: "a.go", Line: 3, ContentHash: "h1"})
	require.NoError(t, err)
	again, err := s.PutSymbol("chat", Symbol{Name: "A", Path: "a.go", Line: 3, ContentHash: "h1"})
	require.NoError(t, err)
	assert.Equal(t, a.ID, again.ID)
	newer, err := s.PutSymbol("chat", Symbol{Name: "A", Path: "a.go", Line: 3, ContentHash: "h2"})
	require.NoError(t, err)
	assert.NotEqual(t, a.ID, newer.ID, "another file version is another handle")

	h, err := s.PutBlob("chat", []byte("content"))
	require.NoError(t, err)
	assert.Equal(t, HashOf([]byte("content")), h)
	b, err := s.Blob("chat", h)
	require.NoError(t, err)
	assert.Equal(t, "content", string(b))
	_, err = s.Blob("chat", "../../etc/passwd")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestFileStoreConcurrentPuts(t *testing.T) {
	s, root := newTestStore(t)
	other := NewFileStore(func(d string) string { return filepath.Join(root, d) })
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		store := s
		if i%2 == 1 {
			store = other
		}
		go func() {
			defer wg.Done()
			_, err := store.Put("chat", Document{Text: strings.Repeat("x", i+1)})
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	docs, err := NewFileStore(func(d string) string { return filepath.Join(root, d) }).List("chat")
	require.NoError(t, err)
	assert.Len(t, docs, 20, "stores sharing a directory never take the same number")
}

func TestFileStoreDeleteThenReuse(t *testing.T) {
	s, root := newTestStore(t)
	_, err := s.Put("chat", Document{Text: "old"})
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(filepath.Join(root, "chat")))
	d, err := s.Put("chat", Document{Text: "new"})
	require.NoError(t, err)
	assert.Equal(t, "d1", d.ID)
	docs, err := s.List("chat")
	require.NoError(t, err)
	assert.Len(t, docs, 1, "no data of the removed dialogue shows")
}

func TestFileStoreStream(t *testing.T) {
	s, root := newTestStore(t)
	st, err := s.OpenStream("chat", Document{
		Kind: KindProcess, Title: "make", Partial: "the command is still running",
		Process: &Process{Command: "make", State: ProcessRunning, Session: 7},
	})
	require.NoError(t, err)
	d := st.Descriptor()
	assert.True(t, d.Streaming)
	assert.Equal(t, "the command is still running", d.Partial)

	for _, chunk := range []string{"build", "ing a\nbuilding b\nlin", "king"} {
		n, err := st.Write([]byte(chunk))
		require.NoError(t, err)
		assert.Equal(t, len(chunk), n)
	}
	d, err = s.Get("chat", d.ID)
	require.NoError(t, err)
	assert.Equal(t, 3, d.Lines, "the line being written counts")
	got, err := s.ReadLines("chat", d.ID, 2, 3)
	require.NoError(t, err)
	assert.Equal(t, []string{"building b", "linking"}, got, "readers see what it holds so far")

	code := 2
	closed, err := st.Close(Document{
		IsError: true, Items: []any{Diagnostic{Path: "a.c", Line: 1, Severity: "error", Message: "x"}},
		Process: &Process{Command: "make", State: ProcessExited, ExitCode: &code},
	})
	require.NoError(t, err)
	assert.False(t, closed.Streaming)
	assert.Empty(t, closed.Partial)
	assert.True(t, closed.IsError)
	assert.Equal(t, 1, closed.Items)
	assert.Equal(t, HashOf([]byte("building a\nbuilding b\nlinking")), closed.Hash)
	_, _ = st.Write([]byte("after close"))

	reopened, err := NewFileStore(func(d string) string { return filepath.Join(root, d) }).Get("chat", d.ID)
	require.NoError(t, err)
	want, err := json.Marshal(closed)
	require.NoError(t, err)
	stored, err := json.Marshal(reopened)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(stored), "the closed stream is published as it ended")
}

func TestFileStoreStreamRecovery(t *testing.T) {
	t.Run("a stream Rune stopped writing is a lost process", func(t *testing.T) {
		s, root := newTestStore(t)
		st, err := s.OpenStream("chat", Document{Kind: KindProcess,
			Process: &Process{Command: "sleep 100", State: ProcessRunning, Session: 9}})
		require.NoError(t, err)
		_, _ = st.Write([]byte("tick\ntock"))
		id := st.Descriptor().ID
		openStreams.Delete(filepath.Join(root, "chat", "1.json")) // as after a restart

		d, err := NewFileStore(func(d string) string { return filepath.Join(root, d) }).Get("chat", id)
		require.NoError(t, err)
		assert.False(t, d.Streaming)
		assert.Equal(t, ProcessLost, d.Process.State)
		assert.Equal(t, 9, d.Process.Session, "the lost session stays named, to be told about")
		assert.Contains(t, d.Partial, "whether it went on is unknown")
		assert.Equal(t, 2, d.Lines)
	})
	t.Run("a stream this process writes is not taken for a lost one", func(t *testing.T) {
		s, root := newTestStore(t)
		st, err := s.OpenStream("chat", Document{Kind: KindText})
		require.NoError(t, err)
		_, _ = st.Write([]byte("one\n"))
		other := NewFileStore(func(d string) string { return filepath.Join(root, d) })
		d, err := other.Get("chat", st.Descriptor().ID)
		require.NoError(t, err)
		assert.True(t, d.Streaming)
		assert.Equal(t, 1, d.Lines)

		require.NoError(t, other.Fork("chat", "fork", func(string) bool { return true }))
		_, _ = st.Write([]byte("two\n"))
		forked, err := other.Get("fork", d.ID)
		require.NoError(t, err)
		assert.False(t, forked.Streaming, "a fork copies what the stream held")
		got, err := other.ReadLines("fork", d.ID, 1, 9)
		require.NoError(t, err)
		assert.Equal(t, []string{"one"}, got)

		s.forget("chat") // its catalog leaves the cache, and is loaded again
		_, _ = st.Write([]byte("three\n"))
		got, err = s.ReadLines("chat", d.ID, 1, 9)
		require.NoError(t, err)
		assert.Equal(t, []string{"one", "two", "three"}, got, "the stream writes to the catalog that replaced its own")
		_, used, err := s.Usage("chat")
		require.NoError(t, err)
		assert.Equal(t, int64(len("one\ntwo\nthree\n")), used, "the new catalog counts what the stream wrote before and after it")
		_, err = st.Close(Document{})
		require.NoError(t, err)
	})
	t.Run("a stream past its cap drops what does not fit and says so", func(t *testing.T) {
		s, _ := newTestStore(t, WithLimits(8, 0))
		st, err := s.OpenStream("chat", Document{})
		require.NoError(t, err)
		n, err := st.Write([]byte("0123456789"))
		require.NoError(t, err, "a full stream never fails its writer")
		assert.Equal(t, 10, n)
		d, err := st.Close(Document{})
		require.NoError(t, err)
		assert.Equal(t, int64(8), d.Bytes)
		assert.Equal(t, "the store kept the first 8 bytes and dropped 2", d.Partial)
	})
}
