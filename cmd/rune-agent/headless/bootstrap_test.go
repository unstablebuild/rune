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

package headless

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/agentools"
	"unstable.build/rune/cmd/rune-agent/agent/documentstest"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
)

// emptyFS is a file system without files.
type emptyFS struct {
	workspaceapi.FileSystem
}

func (emptyFS) URI(path string) (workspaceapi.URI, error) {
	return workspaceapi.ParseURI("file:///work/" + path)
}
func (emptyFS) Stat(string) (os.FileInfo, error)      { return nil, os.ErrNotExist }
func (emptyFS) ReadDir(string) ([]os.DirEntry, error) { return nil, os.ErrNotExist }
func (emptyFS) OpenFile(string, int, os.FileMode) (workspaceapi.File, error) {
	return nil, os.ErrNotExist
}

func TestHostAgentWritesNoTurnPolicy(t *testing.T) {
	cwd, err := workspaceapi.ParseURI("file:///work")
	require.NoError(t, err)
	model := llmapi.ModelEntry{Provider: "test", Name: "test-model", ContextWindow: 1000}
	svc := llmtest.New([]llmapi.ModelEntry{model}, llmtest.Response{Chunks: []string{"done"}})
	built := Host{FS: emptyFS{}, Search: agentools.NoIndex(), LLM: svc}.NewAgent(AgentConfig{
		Cwd:       cwd,
		Store:     dialoguemanager.NewStore(storagestub.NewInMemoryService(), t.TempDir()),
		Model:     model,
		Documents: dialoguemanager.NewOutputStore(t.TempDir()),
	})
	for _, name := range []string{"pin", "document_read", "document_search"} {
		_, ok := built.Registry.Get(name, model.Provider)
		assert.True(t, ok, "the other turn tools stay: %s", name)
	}
	_, ok := built.Registry.Get("read_output", model.Provider)
	assert.False(t, ok, "documents replace read_output")
	_, ok = built.Registry.Get("policy", model.Provider)
	assert.False(t, ok)
}

func TestHostAgentOffersOnlyTheServicesItHas(t *testing.T) {
	cwd, err := workspaceapi.ParseURI("file:///work")
	require.NoError(t, err)
	model := llmapi.ModelEntry{Provider: "test", Name: "test-model", ContextWindow: 1000}
	built := Host{FS: emptyFS{}, Search: agentools.NoIndex(), LLM: llmtest.New([]llmapi.ModelEntry{model})}.NewAgent(AgentConfig{
		Cwd:   cwd,
		Store: dialoguemanager.NewStore(storagestub.NewInMemoryService(), t.TempDir()),
		Model: model,
	})
	for _, name := range []string{"find_definition", "check_file_errors", "list_symbols", "query_ast"} {
		_, ok := built.Registry.Get(name, model.Provider)
		assert.False(t, ok, "%s needs a service the host does not have", name)
	}
	_, ok := built.Registry.Get("read_file", model.Provider)
	assert.True(t, ok)
}

func TestHostAgentKeepsTheDocumentsOfItsChat(t *testing.T) {
	dir, outputs := t.TempDir(), t.TempDir()
	fs, cwd, err := documentstest.Setup(dir)
	require.NoError(t, err)
	model := llmapi.ModelEntry{Provider: "test", Name: "test-model", ContextWindow: 100_000}
	svc := llmtest.New([]llmapi.ModelEntry{model}, documentstest.Responses()...)
	built := Host{FS: fs, Search: agentools.NoIndex(), LLM: svc}.NewAgent(AgentConfig{
		Cwd:       cwd,
		Store:     dialoguemanager.NewStore(storagestub.NewInMemoryService(), t.TempDir()),
		Model:     model,
		Documents: dialoguemanager.NewOutputStore(outputs),
	})
	it := built.Agent.Run(t.Context(), "chat", documentstest.Prompt)
	for {
		ev, ok := it.Next(t.Context())
		if !ok {
			break
		}
		require.NotEqual(t, agent.EventError, ev.Type, "%v", ev.Error)
	}

	results := documentstest.Results(svc.Requests())
	for call, want := range documentstest.WantResults {
		assert.Contains(t, results[call], want, call)
	}
	for name, want := range documentstest.WantFiles {
		got, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		assert.Equal(t, want, string(got), name)
	}
	// A new store of the same directory, as a restart makes, keeps them.
	reopened := dialoguemanager.NewOutputStore(outputs)
	got, err := documentstest.Catalog(reopened, "chat")
	require.NoError(t, err)
	assert.Equal(t, documentstest.Want, got)
	other, err := documentstest.Catalog(reopened, "other")
	require.NoError(t, err)
	assert.Empty(t, other, "another chat sees none of them")
}
