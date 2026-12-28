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

package agentools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/agentenv"
)

// keep stores the document of r as the agent loop does for tool.
func keep(t *testing.T, store *dialoguemanager.OutputStore, tool string, r agent.ToolResult) agentenv.Descriptor {
	t.Helper()
	require.NotNil(t, r.Document, r.Content)
	doc := *r.Document
	if doc.Text == "" {
		doc.Text = r.Content
	}
	doc.Origin.Tool = tool
	doc.IsError = doc.IsError || r.IsError
	return putDoc(t, store, doc)
}

func writeTestFile(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
}

func readTestFile(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	require.NoError(t, err)
	return string(b)
}

type changeFixture struct {
	dir     string
	ctx     context.Context
	store   *dialoguemanager.OutputStore
	patch   agent.Tool
	changes agent.Tool
	revert  agent.Tool
	check   agent.Tool
}

func newChangeFixture(t *testing.T) changeFixture {
	t.Helper()
	dir := t.TempDir()
	ctx, store := docsEnv(t)
	fs, cwd, tracker := localFS{root: dir}, dirURI(dir), NewFileTracker()
	lsp := &stubLSP{didChangeWatchedFilesFn: func(semanticapi.DidChangeWatchedFilesParams) error { return nil }}
	tools := ChangeTools(fs, cwd, tracker)
	return changeFixture{
		dir: dir, ctx: ctx, store: store, patch: newApplyPatch(fs, cwd, tracker, lsp),
		check: tools[0], changes: tools[1], revert: tools[2],
	}
}

func TestApplyPatchRecordsChangeset(t *testing.T) {
	f := newChangeFixture(t)
	writeTestFile(t, f.dir, "a.txt", "one\ntwo\n")
	writeTestFile(t, f.dir, "gone.txt", "bye\n")
	r := run(t, f.ctx, f.patch, map[string]any{"patch": "*** Begin Patch\n" +
		"*** Update File: a.txt\n@@\n one\n-two\n+TWO\n" +
		"*** Add File: new.txt\n+fresh\n" +
		"*** Delete File: gone.txt\n" +
		"*** Update File: missing.txt\n@@\n-x\n+y\n" +
		"*** End Patch"})
	require.True(t, r.IsError, "one operation fails")
	d := keep(t, f.store, "apply_patch", r)
	changes, err := agentenv.Changes(f.store, "chat", d.ID)
	require.NoError(t, err)
	require.Len(t, changes, 4)
	byPath := make(map[string]agentenv.FileChange)
	for _, c := range changes {
		byPath[c.Path] = c
	}
	assert.Equal(t, agentenv.ChangeUpdate, byPath["a.txt"].Op)
	assert.Equal(t, 1, byPath["a.txt"].Added)
	assert.Equal(t, agentenv.ChangeAdd, byPath["new.txt"].Op)
	assert.Equal(t, agentenv.ChangeDelete, byPath["gone.txt"].Op)
	assert.NotEmpty(t, byPath["missing.txt"].Error, "the failed operation says it did not happen")
	before, err := f.store.Blob("chat", byPath["gone.txt"].Before)
	require.NoError(t, err)
	assert.Equal(t, "bye\n", string(before), "the deleted file's content is kept")
}

func TestChangesAndRevert(t *testing.T) {
	f := newChangeFixture(t)
	lines := "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n"
	writeTestFile(t, f.dir, "a.txt", lines)
	r := run(t, f.ctx, f.patch, map[string]any{"patch": "*** Begin Patch\n" +
		"*** Update File: a.txt\n@@\n 1\n-2\n+two\n 3\n@@\n 10\n-11\n+eleven\n 12\n" +
		"*** Add File: c.txt\n+new\n" +
		"*** End Patch"})
	require.False(t, r.IsError, r.Content)
	keep(t, f.store, "apply_patch", r)
	// Someone else edits the first line the agent changed.
	writeTestFile(t, f.dir, "a.txt", strings.Replace(readTestFile(t, f.dir, "a.txt"), "two", "two!", 1))

	r = run(t, f.ctx, f.changes, map[string]any{})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "a.txt: update by agent, +2 -2\n")
	assert.Contains(t, r.Content, "a.txt: update by unattributed, +1 -1\n")
	assert.Contains(t, r.Content, "c.txt: add by agent, +1 -0\n")
	assert.Contains(t, r.Content, "a command may have changed others")
	changes := keep(t, f.store, "changes", r)

	r = run(t, f.ctx, f.revert, map[string]any{"changes": changes.ID})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "nothing was changed yet")
	assert.Contains(t, r.Content, "a.txt: not the agent's change, so it is not undone")
	assert.Contains(t, r.Content, "changed since the agent made them and stay as they are")
	assert.Equal(t, "1\ntwo!\n3\n4\n5\n6\n7\n8\n9\n10\neleven\n12\n", readTestFile(t, f.dir, "a.txt"),
		"a preview changes nothing")
	preview := keep(t, f.store, "revert_changes", r)

	r = run(t, f.ctx, f.revert, map[string]any{"apply": preview.ID})
	require.False(t, r.IsError, r.Content)
	assert.Equal(t, "1\ntwo!\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", readTestFile(t, f.dir, "a.txt"),
		"only the agent's unchanged hunk is undone")
	_, err := os.Stat(filepath.Join(f.dir, "c.txt"))
	assert.ErrorIs(t, err, os.ErrNotExist, "the file the agent added is removed")
	keep(t, f.store, "revert_changes", r)

	r = run(t, f.ctx, f.revert, map[string]any{"apply": preview.ID})
	assert.True(t, r.IsError, "a preview applies once: the files changed since")
	assert.Contains(t, r.Content, "changed since the preview")

	r = run(t, f.ctx, f.changes, map[string]any{})
	assert.NotContains(t, r.Content, "c.txt", "the revert's own record cancels the add")
}

func TestChangesSinceCheckpoint(t *testing.T) {
	f := newChangeFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.dir, "sub"), 0o755))
	writeTestFile(t, f.dir, "sub/x.txt", "x\n")
	r := run(t, f.ctx, f.check, map[string]any{"paths": []string{"sub", "absent.txt"}})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "Recorded 2 files, 1 of them missing.")
	cp := keep(t, f.store, "checkpoint", r)

	writeTestFile(t, f.dir, "sub/x.txt", "x changed\n")
	writeTestFile(t, f.dir, "absent.txt", "now here\n")
	r = run(t, f.ctx, f.changes, map[string]any{"since": cp.ID})
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "sub/x.txt: update by unattributed, +1 -1\n")
	assert.Contains(t, r.Content, "absent.txt: add by unattributed, +1 -0\n")

	r = run(t, f.ctx, f.revert, map[string]any{"changes": keep(t, f.store, "changes", r).ID})
	assert.True(t, r.IsError, "changes nobody recorded are never undone")
}
