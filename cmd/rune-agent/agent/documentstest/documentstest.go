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

// Package documentstest is a conversation that exercises conversation
// documents, with what an agent that runs it must keep, so that every
// setup that builds agents, the extension's and the headless one, answers
// to the same expectations. They compare what documents hold and where
// they came from, not their IDs or how a renderer lays them out.
package documentstest

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
	"unstable.build/rune/internal/agentenv"
)

// Prompt starts the conversation.
const Prompt = "Change two to TWO in a.txt."

// Files are the workspace's files when the conversation starts, by path.
var Files = map[string]string{"a.txt": "one\ntwo\nthree\n"}

// WantFiles are the files the conversation leaves.
var WantFiles = map[string]string{"a.txt": "one\nTWO\nthree\n"}

// Responses are what the model answers, in turn: it reads a.txt, edits
// it, fails to edit a file that does not exist, shows its changes, finds
// its edit among its documents and says it is done.
func Responses() []llmtest.Response {
	call := func(id, name, args string) llmtest.Response {
		return llmtest.Response{ToolCalls: []llmapi.ToolCall{{
			ID: id, Type: llmapi.ToolTypeFunction, Function: llmapi.FunctionCall{Name: name, Arguments: args},
		}}, FinishReason: llmapi.FinishReasonToolCall}
	}
	return []llmtest.Response{
		call("c1", "read_file", `{"path":"a.txt"}`),
		call("c2", "apply_patch", `{"patch":"*** Begin Patch\n*** Update File: a.txt\n@@\n one\n-two\n+TWO\n*** End Patch"}`),
		call("c3", "apply_patch", `{"patch":"*** Begin Patch\n*** Update File: missing.txt\n@@\n-x\n+y\n*** End Patch"}`),
		call("c4", "changes", `{}`),
		call("c5", "document_search", `{"pattern":"TWO"}`),
		{Chunks: []string{"Done."}, FinishReason: llmapi.FinishReasonStop},
	}
}

// Document is what a document must be, apart from what differs between
// runs, such as its ID and time.
type Document struct {
	Call    string
	Tool    string
	Kind    agentenv.Kind
	IsError bool
	Partial bool
	Items   int
	// Source is "path:start-end" for a document read from a file.
	Source string
}

// Want are the documents the conversation keeps, in the order its calls
// made them. Its search is one too, holding a match in each edit's diff.
var Want = []Document{
	{Call: "c1", Tool: "read_file", Kind: agentenv.KindSource, Source: "a.txt:1-3"},
	{Call: "c2", Tool: "apply_patch", Kind: agentenv.KindChangeset, Items: 1},
	{Call: "c3", Tool: "apply_patch", Kind: agentenv.KindChangeset, IsError: true, Items: 1},
	{Call: "c4", Tool: "changes", Kind: agentenv.KindChangeset, Partial: true, Items: 1},
	{Call: "c5", Tool: "document_search", Kind: agentenv.KindMatches, Items: 2},
}

// WantResults are text the model must have been given for a call, by
// call: the search finds the edit by its content.
var WantResults = map[string]string{
	"c1": "two",
	"c4": "a.txt: update by agent, +1 -1",
	"c5": "+TWO",
}

// Catalog returns the documents store keeps for dialogue, as Want
// describes them.
func Catalog(store agentenv.Store, dialogue string) ([]Document, error) {
	descs, err := store.List(dialogue)
	if err != nil {
		return nil, err
	}
	out := make([]Document, 0, len(descs))
	for _, d := range descs {
		doc := Document{
			Call: d.Origin.CallID, Tool: d.Origin.Tool, Kind: d.Kind, IsError: d.IsError,
			Partial: d.Partial != "", Items: d.Items,
		}
		if s := d.Source; s != nil {
			doc.Source = fmt.Sprintf("%s:%d-%d", s.Path, s.StartLine, s.EndLine)
		}
		out = append(out, doc)
	}
	return out, nil
}

// Results returns the tool results the last of reqs gave the model, by
// call.
func Results(reqs []llmtest.Request) map[string]string {
	out := make(map[string]string)
	if len(reqs) == 0 {
		return out
	}
	for _, m := range reqs[len(reqs)-1].Request.Messages {
		if m.Role == llmapi.RoleTool {
			out[m.ToolCallID] = m.Content
		}
	}
	return out
}

// Setup writes Files into dir and returns a file system of dir and the
// workspace's URI.
func Setup(dir string) (FS, workspaceapi.URI, error) {
	for name, content := range Files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return FS{}, workspaceapi.URI{}, err
		}
	}
	uri, err := workspaceapi.ParseURI("file://" + dir)
	return FS{Root: dir}, uri, err
}

// FS is a workspace file system of the local directory Root, against
// which it resolves relative paths.
type FS struct {
	Root string
}

func (f FS) resolve(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(f.Root, path)
}

// URI implements workspaceapi.FileSystem.
func (f FS) URI(path string) (workspaceapi.URI, error) {
	return workspaceapi.ParseURI("file://" + f.resolve(path))
}

// OpenFile implements workspaceapi.FileSystem.
func (f FS) OpenFile(path string, flag int, mode os.FileMode) (workspaceapi.File, error) {
	return os.OpenFile(f.resolve(path), flag, mode)
}

// Remove implements workspaceapi.FileSystem.
func (f FS) Remove(path string) error { return os.Remove(f.resolve(path)) }

// Stat implements workspaceapi.FileSystem.
func (f FS) Stat(path string) (os.FileInfo, error) { return os.Stat(f.resolve(path)) }

// ReadDir implements workspaceapi.FileSystem.
func (f FS) ReadDir(path string) ([]os.DirEntry, error) { return os.ReadDir(f.resolve(path)) }

// MkdirAll implements workspaceapi.FileSystem.
func (f FS) MkdirAll(path string, perm os.FileMode) error { return os.MkdirAll(f.resolve(path), perm) }
