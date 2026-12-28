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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	sdkiterator "github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/taskstore"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
	"unstable.build/rune/cmd/rune-agent/configedit"
	builtins "unstable.build/rune/cmd/rune-agent/skills"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/workspace/walkdir"
)

// localFS implements workspaceapi.FileSystem using local OS calls for testing.
// When root is set, relative paths are resolved against it; otherwise they are
// resolved against the process working directory (via filepath.Abs).
type localFS struct {
	root string
}

func (f localFS) resolve(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if f.root != "" {
		return filepath.Join(f.root, path)
	}
	abs, _ := filepath.Abs(path)
	return abs
}

func (f localFS) URI(path string) (workspaceapi.URI, error) {
	return workspaceapi.ParseURI("file://" + f.resolve(path))
}

func (f localFS) OpenFile(path string, flag int, mode os.FileMode) (workspaceapi.File, error) {
	return os.OpenFile(f.resolve(path), flag, mode)
}

func (f localFS) Remove(path string) error {
	return os.Remove(f.resolve(path))
}

func (f localFS) Stat(path string) (os.FileInfo, error) {
	return os.Stat(f.resolve(path))
}

func (f localFS) ReadDir(name string) ([]os.DirEntry, error) {
	return os.ReadDir(f.resolve(name))
}

func (f localFS) MkdirAll(path string, perm os.FileMode) error {
	return os.MkdirAll(f.resolve(path), perm)
}

// localExec implements workspaceapi.Executor using os/exec for testing.
type localExec struct{}

func (localExec) Start(ctx context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	c := exec.CommandContext(ctx, cmd.Path, cmd.Args...)
	c.Dir = cmd.Dir
	c.Stdin = cmd.Stdin
	c.Stdout = cmd.Stdout
	c.Stderr = cmd.Stderr
	c.Env = append(os.Environ(), cmd.Env...)

	if err := c.Start(); err != nil {
		return 0, err
	}

	pid := workspaceapi.Pid(c.Process.Pid)

	// Send result to watcher when process exits.
	go func() {
		err := c.Wait()
		if cmd.Watcher != nil {
			cmd.Watcher.WatchProcess() <- err
		}
	}()

	return pid, nil
}

func (localExec) Signal(pid workspaceapi.Pid, sig syscall.Signal) error {
	proc, err := os.FindProcess(int(pid))
	if err != nil {
		return err
	}
	return proc.Signal(sig)
}

func (localExec) Close() error { return nil }

// recordingExec captures the Cmd passed to Start for inspection in tests.
type recordingExec struct {
	startFn func(context.Context, workspaceapi.Cmd) (workspaceapi.Pid, error)
}

func (r *recordingExec) Start(ctx context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
	return r.startFn(ctx, cmd)
}

func (r *recordingExec) Signal(_ workspaceapi.Pid, _ syscall.Signal) error { return nil }
func (r *recordingExec) Close() error                                      { return nil }

func dirURI(dir string) workspaceapi.URI {
	u, _ := workspaceapi.ParseURI("file://" + dir)
	return u
}

func TestDefaultTools(t *testing.T) {
	tools, tracker := DefaultTools(localFS{}, localExec{}, dirURI("/workspace"), nil, NoIndex(), Config{}, configedit.NopConfig())
	require.Len(t, tools, 6)
	require.NotNil(t, tracker)

	expectedNames := map[string]bool{
		"read_file":      false,
		"apply_patch":    false,
		"search_content": false,
		"find_files":     false,
		"bash":           false,
		"compact":        false,
	}
	for _, tool := range tools {
		def := tool.Definition()
		assert.Equal(t, llmapi.ToolTypeFunction, def.Type)
		name := def.Function.Name
		_, ok := expectedNames[name]
		assert.True(t, ok, "unexpected tool name: %s", name)
		expectedNames[name] = true
	}
	for name, found := range expectedNames {
		assert.True(t, found, "tool %q not returned by DefaultTools", name)
	}
}

func TestSessionTools(t *testing.T) {
	spawner := &mockSpawner{}
	tools := SessionTools(spawner, nil, nil, nil)
	require.Len(t, tools, 1)

	def := tools[0].Definition()
	assert.Equal(t, llmapi.ToolTypeFunction, def.Type)
	assert.Equal(t, "agent", def.Function.Name)
}

// textTools are the built-in tools whose results are text by design, with
// no structure to keep beyond it.
var textTools = map[string]bool{
	"ask_user_question": true, "debugger": true, "describe_symbol": true, "exit_plan_mode": true,
	"list_conversations": true, "list_peers": true, "policy": true, "recall_conversation": true,
	"remember": true, "remember_deeply": true, "request_user_input": true, "rune_gui": true,
	"search_conversations": true, "skill": true, "TaskGet": true, "TaskList": true,
	"web_browser": true, "web_search": true, "generate_image": true,
}

func TestEveryToolDeclaresItsResults(t *testing.T) {
	fs, cwd := localFS{}, dirURI("/workspace")
	tools, tracker := DefaultTools(fs, localExec{}, cwd, nil, NoIndex(), Config{}, configedit.NopConfig())
	tools = append(tools, LSPTools(nil, fs, nil, cwd, tracker)...)
	tools = append(tools, SyntaxTools(nil, fs, cwd, tracker)...)
	tools = append(tools, ChangeTools(fs, cwd, nil, tracker)...)
	tools = append(tools, TurnTools(agent.PolicyAuthorTool)...)
	tools = append(tools, SessionTools(&mockSpawner{}, nil, nil, nil)...)
	tools = append(tools, NewTaskTools(taskstore.New(), nil)...)
	mgr := NewSessionManager(t.Context(), localExec{}, nil)
	t.Cleanup(func() { _ = mgr.Close() })
	tools = append(tools, NewExecCommand(mgr, cwd, configedit.NopConfig()), NewWriteStdin(mgr),
		NewStopSession(mgr), NewListDir(fs, cwd), NewGrepFiles(fs, cwd, tracker, NoIndex()))
	for _, tool := range tools {
		name := tool.Definition().Function.Name
		t.Run(name, func(t *testing.T) {
			_, declared := tool.(agent.ResultKinder)
			assert.True(t, declared || textTools[name],
				"%s neither declares what its results hold nor is listed as a text tool", name)
		})
	}
}

func TestDefinitions(t *testing.T) {
	dir := t.TempDir()
	fs := localFS{}
	ex := localExec{}
	tests := []struct {
		name     string
		tool     agent.Tool
		wantName string
	}{
		{"read_file", newReadFile(fs, dirURI(dir), NewFileTracker(), 0), "read_file"},
		{"apply_patch", newApplyPatch(fs, dirURI(dir), NewFileTracker(), &stubLSP{}), "apply_patch"},
		{"search_content", newSearch(fs, dirURI(dir), NewFileTracker(), nil, NoIndex()), "search_content"},
		{"find_files", newFindFiles(fs, dirURI(dir), NewFileTracker(), nil), "find_files"},
		{"list_dir", NewListDir(fs, dirURI(dir)), "list_dir"},
		{"bash", newBash(ex, dirURI(dir), configedit.NopConfig()), "bash"},
		{"compact", newCompact(), "compact"},
		{"exec_command", NewExecCommand(NewSessionManager(context.Background(), ex, nil), dirURI(dir), configedit.NopConfig()), "exec_command"},
		{"write_stdin", NewWriteStdin(NewSessionManager(context.Background(), ex, nil)), "write_stdin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			def := tt.tool.Definition()
			assert.Equal(t, llmapi.ToolTypeFunction, def.Type)
			assert.Equal(t, tt.wantName, def.Function.Name)
			assert.NotEmpty(t, def.Function.Description)
			assert.NotNil(t, def.Function.Parameters)
		})
	}
}

func TestToolDescriptionsCrossReferenceSemanticSkills(t *testing.T) {
	dir := t.TempDir()
	fs := localFS{}

	tests := []struct {
		name     string
		tool     agent.Tool
		contains []string
	}{
		{
			"read_file mentions outline_file and describe_symbol tools",
			newReadFile(fs, dirURI(dir), NewFileTracker(), 0),
			[]string{"outline_file tool", "describe_symbol tool"},
		},
		{
			"search_content mentions search_symbols and find_definition tools",
			newSearch(fs, dirURI(dir), NewFileTracker(), nil, NoIndex()),
			[]string{"search_symbols", "find_definition"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desc := tt.tool.Definition().Function.Description
			for _, want := range tt.contains {
				assert.Contains(t, desc, want)
			}
		})
	}
}

func TestSummary(t *testing.T) {
	dir := t.TempDir()
	fs := localFS{}
	ex := localExec{}
	spawner := &mockSpawner{}

	tests := []struct {
		name     string
		tool     agent.Tool
		args     string
		expected string
	}{
		// read_file
		{"read_file path only", newReadFile(fs, dirURI(dir), NewFileTracker(), 0), `{"path":"src/main.go"}`, "src/main.go"},
		{"read_file with offset and limit", newReadFile(fs, dirURI(dir), NewFileTracker(), 0), `{"path":"src/main.go","offset":10,"limit":20}`, "src/main.go:10-29"},
		{"read_file with offset no limit", newReadFile(fs, dirURI(dir), NewFileTracker(), 0), `{"path":"src/main.go","offset":10}`, "src/main.go:10-"},
		{"read_file invalid json", newReadFile(fs, dirURI(dir), NewFileTracker(), 0), `bad`, ""},
		// apply_patch
		{"apply_patch single file", newApplyPatch(fs, dirURI(dir), NewFileTracker(), &stubLSP{}), `{"patch":"*** Begin Patch\n*** Update File: main.go\n@@ \n-old\n+new\n*** End Patch"}`, "main.go"},
		{"apply_patch multi file", newApplyPatch(fs, dirURI(dir), NewFileTracker(), &stubLSP{}), `{"patch":"*** Begin Patch\n*** Add File: a.go\n+pkg\n*** Delete File: b.go\n*** End Patch"}`, "a.go, b.go"},
		{"apply_patch invalid json", newApplyPatch(fs, dirURI(dir), NewFileTracker(), &stubLSP{}), `bad`, ""},
		// search_content
		{"search pattern only", newSearch(fs, dirURI(dir), NewFileTracker(), nil, NoIndex()), `{"pattern":"TODO"}`, `"TODO"`},
		{"search with path", newSearch(fs, dirURI(dir), NewFileTracker(), nil, NoIndex()), `{"pattern":"TODO","path":"src"}`, `"TODO" in src`},
		{"search invalid json", newSearch(fs, dirURI(dir), NewFileTracker(), nil, NoIndex()), `bad`, ""},
		// find_files
		{"find pattern only", newFindFiles(fs, dirURI(dir), NewFileTracker(), nil), `{"pattern":"*.go"}`, `"*.go"`},
		{"find with path", newFindFiles(fs, dirURI(dir), NewFileTracker(), nil), `{"pattern":"*.go","path":"lib"}`, `"*.go" in lib`},
		{"find invalid json", newFindFiles(fs, dirURI(dir), NewFileTracker(), nil), `bad`, ""},
		// bash — Summary always returns the command (not description).
		{"bash with description returns command", newBash(ex, dirURI(dir), configedit.NopConfig()), `{"command":"go test ./...","description":"Run all tests"}`, "go test ./..."},
		{"bash empty description returns command", newBash(ex, dirURI(dir), configedit.NopConfig()), `{"command":"go test ./...","description":""}`, "go test ./..."},
		{"bash no description returns command", newBash(ex, dirURI(dir), configedit.NopConfig()), `{"command":"go test ./..."}`, "go test ./..."},
		{"bash invalid json", newBash(ex, dirURI(dir), configedit.NopConfig()), `bad`, ""},
		// agent
		{"agent with description", NewAgentTool(spawner, nil, nil, nil), `{"description":"search code","prompt":"find tests"}`, "search code"},
		{"agent without description short prompt", NewAgentTool(spawner, nil, nil, nil), `{"prompt":"short task"}`, "short task"},
		{"agent without description long prompt", NewAgentTool(spawner, nil, nil, nil), `{"prompt":"` + strings.Repeat("a", 80) + `"}`, strings.Repeat("a", 60) + "..."},
		{"agent invalid json", NewAgentTool(spawner, nil, nil, nil), `bad`, ""},
		// list_dir
		// The workspace root is synthetic: summaryPath collapses the
		// "../" chain, so a t.TempDir() root would make the expected
		// output depend on how deep the host's temp dir sits.
		{"list_dir", NewListDir(fs, dirURI("/ws/root/dir")), `{"dir_path":"/tmp/project"}`, ".../tmp/project"},
		{"list_dir invalid json", NewListDir(fs, dirURI(dir)), `bad`, ""},
		// exec_command
		{"exec_command", NewExecCommand(NewSessionManager(context.Background(), ex, nil), dirURI(dir), configedit.NopConfig()), `{"cmd":"echo hello"}`, "echo hello"},
		{"exec_command invalid json", NewExecCommand(NewSessionManager(context.Background(), ex, nil), dirURI(dir), configedit.NopConfig()), `bad`, ""},
		// write_stdin
		{"write_stdin with chars", NewWriteStdin(NewSessionManager(context.Background(), ex, nil)), `{"session_id":1000,"chars":"hello\n"}`, "session 1000: hello\n"},
		{"write_stdin poll", NewWriteStdin(NewSessionManager(context.Background(), ex, nil)), `{"session_id":1000,"chars":""}`, "poll session 1000"},
		{"write_stdin invalid json", NewWriteStdin(NewSessionManager(context.Background(), ex, nil)), `bad`, ""},
		// request_skill
		{"request_skill", NewRequestSkill(&mockPrompter{}), `{"skill":"web_search","description":"Search the web"}`, "web_search"},
		{"request_skill invalid json", NewRequestSkill(&mockPrompter{}), `bad`, ""},
		// web_search
		{"web_search", NewWebSearch(nil), `{"query":"go generics"}`, `"go generics"`},
		{"web_search with site", NewWebSearch(nil), `{"query":"WithTimeout","site":"pkg.go.dev"}`, `"WithTimeout" on pkg.go.dev`},
		{"web_search invalid json", NewWebSearch(nil), `bad`, ""},
		// compact
		{"compact", newCompact(), `{}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, tt.tool.Summary(tt.args))
		})
	}
}

func TestResolvePath(t *testing.T) {
	tests := []struct {
		name     string
		root     string
		path     string
		wantPath string
	}{
		{
			name:     "relative path is joined with root",
			root:     "/workspace",
			path:     "src/main.go",
			wantPath: "/workspace/src/main.go",
		},
		{
			name:     "absolute path is returned as-is",
			root:     "/workspace",
			path:     "/tmp/file.txt",
			wantPath: "/tmp/file.txt",
		},
		{
			name:     "dot path resolves to root",
			root:     "/workspace",
			path:     ".",
			wantPath: "/workspace",
		},
		{
			name:     "absolute path with spaces is returned as-is",
			root:     "/workspace",
			path:     "/tmp/file with spaces.txt",
			wantPath: "/tmp/file with spaces.txt",
		},
		{
			name:     "relative path with spaces is joined with root",
			root:     "/workspace root",
			path:     "sub dir/file with spaces.txt",
			wantPath: "/workspace root/sub dir/file with spaces.txt",
		},
		{
			name:     "dollar in name is literal",
			root:     "/workspace",
			path:     "routes/$RUNE_TEST_UNSET_VAR/index.tsx",
			wantPath: "/workspace/routes/$RUNE_TEST_UNSET_VAR/index.tsx",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolvePath(dirURI(tt.root), tt.path)
			assert.Equal(t, tt.wantPath, got)
		})
	}
}

func TestReadFile_builtinReferences(t *testing.T) {
	tool := newReadFile(localFS{}, dirURI(t.TempDir()), NewFileTracker(), 0)
	links := regexp.MustCompile(`\]\((references/[^)]+)\)`).FindAllStringSubmatch(string(builtins.RuneHUD), -1)
	require.NotEmpty(t, links)
	for _, link := range links {
		args := fmt.Sprintf(`{"path":"<builtin>/rune-hud/%s","limit":1}`, link[1])
		result := tool.Execute(t.Context(), args)
		require.False(t, result.IsError, "%s: %s", link[1], result.Content)
		assert.Regexp(t, `^L1: # [^\n]+\n$`, result.Content, link[1])
		assert.Nil(t, result.ReadObservation, "embedded references are not workspace files")
	}

	for _, path := range []string{
		"<builtin>/rune-hud/SKILL.md",
		"<builtin>/rune-hud/references/missing.md",
		"<builtin>/rune-hud/references/../references/shaders.md",
	} {
		r := tool.Execute(t.Context(), fmt.Sprintf(`{"path":%q}`, path))
		assert.True(t, r.IsError, path)
	}
	policy, err := toolpolicy.Parse(nil, []string{"skill(rune-hud)"})
	require.NoError(t, err)
	restricted := tool.(agent.PolicyTool).WithPolicy(policy)
	assert.True(t, restricted.Execute(t.Context(), `{"path":"<builtin>/rune-hud/references/shaders.md"}`).IsError)
}

func TestReadFile_readObservation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hello.txt")
	data := []byte("first\nsecond\nthird\n")
	require.NoError(t, os.WriteFile(path, data, 0o644))
	tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
	tests := []struct {
		name, path    string
		offset, limit int
		start, end    int
		content       string
	}{
		{"relative", "hello.txt", 0, 0, 0, 3, "L1: first\nL2: second\nL3: third\n"},
		{"absolute", path, 2, 1, 1, 2, "L2: second\n"},
		{"dot alias", "./hello.txt", 2, 1, 1, 2, "L2: second\n"},
		{"parent alias", "sub/../hello.txt", 2, 1, 1, 2, "L2: second\n"},
		{"limit clamped", "hello.txt", 3, 99, 2, 3, "L3: third\n"},
		{"offset clamped", "hello.txt", 99, 1, 3, 3, ""},
		{"negative offset", "hello.txt", -1, 1, 0, 1, "L1: first\n"},
		{"unlimited", "hello.txt", 3, -1, 2, 3, "L3: third\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tool.Execute(context.Background(), fmt.Sprintf(`{"path":%q,"offset":%d,"limit":%d}`, tt.path, tt.offset, tt.limit))
			require.False(t, result.IsError, result.Content)
			assert.Equal(t, tt.content, result.Content)
			require.NotNil(t, result.ReadObservation)
			assert.Equal(t, &agent.ReadObservation{
				Path: path, ContentHash: sha256.Sum256(data), StartLine: tt.start, EndLine: tt.end,
			}, result.ReadObservation)
		})
	}
	for _, tt := range []struct {
		content, want string
		lines         int
	}{
		// An empty file reads as one empty line, as an editor shows it.
		{"", "L1: \n", 1},
		{"single", "L1: single\n", 1},
		{"single\n", "L1: single\n", 1},
		{"single\n\n", "L1: single\nL2: \n", 2},
		{"a\r\nb\r\n", "L1: a\r\nL2: b\r\n", 2},
	} {
		t.Run(fmt.Sprintf("content %q", tt.content), func(t *testing.T) {
			require.NoError(t, os.WriteFile(path, []byte(tt.content), 0o644))
			result := tool.Execute(context.Background(), `{"path":"hello.txt"}`)
			require.False(t, result.IsError, result.Content)
			assert.Equal(t, tt.want, result.Content, "the line break that ends a file starts no line")
			require.NotNil(t, result.ReadObservation)
			assert.Equal(t, 0, result.ReadObservation.StartLine)
			assert.Equal(t, tt.lines, result.ReadObservation.EndLine)
			assert.Equal(t, sha256.Sum256([]byte(tt.content)), result.ReadObservation.ContentHash)
			require.NotNil(t, result.Document)
			assert.Equal(t, tt.lines, result.Document.Source.FileLines, "the result and its document count the same lines")
		})
	}
}

func TestReadFile_readObservationMutation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hello.txt")
	tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
	var previous *agent.ReadObservation
	for _, content := range []string{"first\nsecond\nthird", "changed\nsecond\nthird", "changed\nsecond\nlast"} {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		result := tool.Execute(context.Background(), `{"path":"hello.txt","offset":2,"limit":1}`)
		require.False(t, result.IsError, result.Content)
		assert.Equal(t, "L2: second\n", result.Content)
		require.NotNil(t, result.ReadObservation)
		assert.Equal(t, sha256.Sum256([]byte(content)), result.ReadObservation.ContentHash)
		if previous != nil {
			assert.NotEqual(t, previous.ContentHash, result.ReadObservation.ContentHash)
		}
		previous = result.ReadObservation
	}
}

func TestReadFile_noReadObservation(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "binary.dat"), []byte{0, 1, 2, 0}, 0o644))
	var imageData bytes.Buffer
	require.NoError(t, png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "image.png"), imageData.Bytes(), 0o644))
	tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
	for _, tt := range []struct {
		name, args string
		isError    bool
	}{
		{"invalid arguments", `not json`, true},
		{"missing file", `{"path":"missing.txt"}`, true},
		{"binary", `{"path":"binary.dat"}`, false},
		{"image", `{"path":"image.png"}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := tool.Execute(context.Background(), tt.args)
			assert.Equal(t, tt.isError, result.IsError, result.Content)
			assert.Nil(t, result.ReadObservation)
		})
	}
}

func TestReadFile(t *testing.T) {
	tests := []struct {
		name     string
		args     string
		setup    func(t *testing.T, dir string)
		assertFn func(t *testing.T, result agent.ToolResult)
	}{
		{
			name: "happy path reads full file with line numbers",
			args: `{"path": "hello.txt"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "L1: hello world")
				assert.Contains(t, result.Content, "L2: second line")
				assert.Contains(t, result.Content, "L3: third line")
			},
		},
		{
			name: "file not found returns error",
			args: `{"path": "nonexistent.txt"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "error:")
			},
		},
		{
			name: "offset and limit select line range",
			args: `{"path": "hello.txt", "offset": 2, "limit": 1}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "L2: second line")
				assert.NotContains(t, result.Content, "L1: hello world")
				assert.NotContains(t, result.Content, "L3: third line")
			},
		},
		{
			name: "offset beyond file length returns empty content",
			args: `{"path": "hello.txt", "offset": 999}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Empty(t, strings.TrimSpace(result.Content))
			},
		},
		{
			name: "invalid JSON returns error",
			args: `not json`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "invalid arguments")
			},
		},
		{
			name: "absolute path reads file directly",
			args: "", // set in setup
			setup: func(t *testing.T, dir string) {
				// create file and set args with absolute path
				absPath := filepath.Join(dir, "abs_test.txt")
				require.NoError(t, os.WriteFile(absPath, []byte("absolute content"), 0o644))
				t.Setenv("ABS_PATH", absPath)
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "absolute content")
			},
		},
		{
			name: "absolute path with spaces reads file directly",
			args: "", // set in setup
			setup: func(t *testing.T, dir string) {
				absPath := filepath.Join(dir, "file with spaces.txt")
				require.NoError(t, os.WriteFile(absPath, []byte("content with spaces path"), 0o644))
				t.Setenv("ABS_PATH_WITH_SPACES", absPath)
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "content with spaces path")
			},
		},
		{
			name: "relative path with spaces reads file",
			args: `{"path": "sub dir/file with spaces.txt"}`,
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub dir"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "sub dir", "file with spaces.txt"), []byte("spaced relative path"), 0o644))
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "spaced relative path")
			},
		},
		{
			name: "nested file via relative path",
			args: `{"path": "sub/nested.go"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "package sub")
				assert.Contains(t, result.Content, "func Foo()")
			},
		},
		{
			name: "empty file returns empty content",
			args: `{"path": "empty.txt"}`,
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "empty.txt"), []byte(""), 0o644))
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupWorkspace(t)
			tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)

			if tt.setup != nil {
				tt.setup(t, dir)
			}

			args := tt.args
			// Special case for absolute path test
			if tt.name == "absolute path reads file directly" {
				absPath := os.Getenv("ABS_PATH")
				args = `{"path": "` + absPath + `"}`
			}
			if tt.name == "absolute path with spaces reads file directly" {
				absPath := os.Getenv("ABS_PATH_WITH_SPACES")
				args = `{"path": "` + absPath + `"}`
			}

			result := tool.Execute(context.Background(), args)
			tt.assertFn(t, result)
		})
	}
}

func TestImageMediaType(t *testing.T) {
	tests := []struct {
		path     string
		wantMIME string
		wantOK   bool
	}{
		{"photo.png", "image/png", true},
		{"photo.jpg", "image/jpeg", true},
		{"photo.jpeg", "image/jpeg", true},
		{"anim.gif", "image/gif", true},
		{"photo.webp", "image/webp", true},
		{"icon.svg", "", false},
		{"readme.txt", "", false},
		{"PHOTO.PNG", "image/png", true}, // case-insensitive via strings.ToLower
		{"noext", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			mime, ok := imageMediaType(tt.path)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.wantMIME, mime)
		})
	}
}

func TestReadFile_image(t *testing.T) {
	// Create a minimal valid PNG (1x1 pixel).
	makePNG := func(t *testing.T) []byte {
		t.Helper()
		img := image.NewRGBA(image.Rect(0, 0, 1, 1))
		img.Set(0, 0, color.RGBA{R: 255, A: 255})
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, img))
		return buf.Bytes()
	}

	t.Run("image returns MultiContent", func(t *testing.T) {
		dir := t.TempDir()
		pngData := makePNG(t)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "test.png"), pngData, 0o644))

		tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
		result := tool.Execute(context.Background(), `{"path":"test.png"}`)

		assert.False(t, result.IsError)
		assert.Contains(t, result.Content, "Read image file: test.png")
		assert.Contains(t, result.Content, "image/png")
		require.Len(t, result.MultiContent, 2)
		assert.Equal(t, llmapi.ContentPartTypeText, result.MultiContent[0].Type)
		assert.Equal(t, llmapi.ContentPartTypeImageURL, result.MultiContent[1].Type)
		assert.True(t, strings.HasPrefix(result.MultiContent[1].ImageURL, "data:image/png;base64,"))
	})

	t.Run("image too large", func(t *testing.T) {
		dir := t.TempDir()
		// Write a file with a .png extension that exceeds maxImageBytes.
		bigData := make([]byte, maxImageBytes+1)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "big.png"), bigData, 0o644))

		tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
		result := tool.Execute(context.Background(), `{"path":"big.png"}`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "too large")
	})

	t.Run("dimensions too large are downscaled", func(t *testing.T) {
		dir := t.TempDir()
		img := image.NewRGBA(image.Rect(0, 0, 3024, 1964))
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, img))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "retina.png"), buf.Bytes(), 0o644))

		tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
		result := tool.Execute(context.Background(), `{"path":"retina.png"}`)

		require.False(t, result.IsError, result.Content)
		require.Len(t, result.MultiContent, 2)
		cfg, format := decodeDataURIConfig(t, result.MultiContent[1].ImageURL)
		assert.Equal(t, "png", format)
		assert.Equal(t, 2000, cfg.Width)
		assert.Equal(t, 1299, cfg.Height)
	})

	t.Run("within dimension limit", func(t *testing.T) {
		dir := t.TempDir()
		img := image.NewRGBA(image.Rect(0, 0, 2000, 2000))
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, img))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "cap.png"), buf.Bytes(), 0o644))

		tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
		result := tool.Execute(context.Background(), `{"path":"cap.png"}`)

		assert.False(t, result.IsError)
		require.Len(t, result.MultiContent, 2)
		assert.Equal(t, llmapi.ContentPartTypeImageURL, result.MultiContent[1].Type)
	})

	t.Run("image ignores offset and limit", func(t *testing.T) {
		dir := t.TempDir()
		pngData := makePNG(t)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "test.png"), pngData, 0o644))

		tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
		result := tool.Execute(context.Background(), `{"path":"test.png","offset":5,"limit":10}`)

		assert.False(t, result.IsError)
		require.Len(t, result.MultiContent, 2)
		// Full image is returned despite offset/limit.
		assert.True(t, strings.HasPrefix(result.MultiContent[1].ImageURL, "data:image/png;base64,"))
	})

	t.Run("text file unaffected", func(t *testing.T) {
		dir := setupWorkspace(t)
		tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
		result := tool.Execute(context.Background(), `{"path":"hello.txt"}`)

		assert.False(t, result.IsError)
		assert.Nil(t, result.MultiContent)
		assert.Contains(t, result.Content, "L1: hello world")
	})
}

func decodeDataURIConfig(t *testing.T, uri string) (image.Config, string) {
	t.Helper()
	_, b64, ok := strings.Cut(uri, ";base64,")
	require.True(t, ok, "not a base64 data URI: %.40s", uri)
	data, err := base64.StdEncoding.DecodeString(b64)
	require.NoError(t, err)
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	require.NoError(t, err)
	return cfg, format
}

// pngHeader returns a PNG signature and IHDR chunk declaring w x h, which
// is all image.DecodeConfig needs to report dimensions.
func pngHeader(w, h uint32) []byte {
	var ihdr bytes.Buffer
	ihdr.WriteString("IHDR")
	_ = binary.Write(&ihdr, binary.BigEndian, w)
	_ = binary.Write(&ihdr, binary.BigEndian, h)
	ihdr.Write([]byte{8, 6, 0, 0, 0})
	var out bytes.Buffer
	out.WriteString("\x89PNG\r\n\x1a\n")
	_ = binary.Write(&out, binary.BigEndian, uint32(ihdr.Len()-4))
	out.Write(ihdr.Bytes())
	_ = binary.Write(&out, binary.BigEndian, crc32.ChecksumIEEE(ihdr.Bytes()))
	return out.Bytes()
}

func TestEncodeImageDataURI(t *testing.T) {
	encode := func(t *testing.T, format string, w, h int) []byte {
		t.Helper()
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		var buf bytes.Buffer
		switch format {
		case "png":
			require.NoError(t, png.Encode(&buf, img))
		case "jpeg":
			require.NoError(t, jpeg.Encode(&buf, img, nil))
		case "gif":
			require.NoError(t, gif.Encode(&buf, img, nil))
		}
		return buf.Bytes()
	}

	tests := []struct {
		name       string
		path       string
		mime       string
		data       func(t *testing.T) []byte
		wantMIME   string
		wantFormat string
		wantW      int
		wantH      int
		wantErr    string
	}{
		{
			name:       "retina png screenshot",
			path:       "shot.png",
			mime:       "image/png",
			data:       func(t *testing.T) []byte { return encode(t, "png", 3024, 1510) },
			wantMIME:   "image/png",
			wantFormat: "png",
			wantW:      2000,
			wantH:      999,
		},
		{
			name:       "tall png",
			path:       "tall.png",
			mime:       "image/png",
			data:       func(t *testing.T) []byte { return encode(t, "png", 1000, 3000) },
			wantMIME:   "image/png",
			wantFormat: "png",
			wantW:      667,
			wantH:      2000,
		},
		{
			name:       "wide jpeg stays jpeg",
			path:       "wide.jpg",
			mime:       "image/jpeg",
			data:       func(t *testing.T) []byte { return encode(t, "jpeg", 4000, 500) },
			wantMIME:   "image/jpeg",
			wantFormat: "jpeg",
			wantW:      2000,
			wantH:      250,
		},
		{
			name:       "gif is re-encoded as png",
			path:       "anim.gif",
			mime:       "image/gif",
			data:       func(t *testing.T) []byte { return encode(t, "gif", 2500, 100) },
			wantMIME:   "image/png",
			wantFormat: "png",
			wantW:      2000,
			wantH:      80,
		},
		{
			name:       "at limit is untouched",
			path:       "cap.png",
			mime:       "image/png",
			data:       func(t *testing.T) []byte { return encode(t, "png", 2000, 2000) },
			wantMIME:   "image/png",
			wantFormat: "png",
			wantW:      2000,
			wantH:      2000,
		},
		{
			name:    "too many pixels to decode",
			path:    "bomb.png",
			mime:    "image/png",
			data:    func(*testing.T) []byte { return pngHeader(100_000, 100_000) },
			wantErr: "100000x100000",
		},
		{
			name:    "too many bytes",
			path:    "big.png",
			mime:    "image/png",
			data:    func(*testing.T) []byte { return make([]byte, maxImageBytes+1) },
			wantErr: "too large",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := tt.data(t)
			uri, err := EncodeImageDataURI(tt.path, data, tt.mime)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(uri, "data:"+tt.wantMIME+";base64,"), "%.40s", uri)
			cfg, format := decodeDataURIConfig(t, uri)
			assert.Equal(t, tt.wantFormat, format)
			assert.Equal(t, tt.wantW, cfg.Width)
			assert.Equal(t, tt.wantH, cfg.Height)
		})
	}
}

func TestReadFile_imagePathWithSpaces(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "Screenshot 2026-03-25 at 6.55.08 AM.png")

	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	require.NoError(t, png.Encode(&buf, img))
	require.NoError(t, os.WriteFile(imgPath, buf.Bytes(), 0o644))

	tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
	result := tool.Execute(context.Background(), `{"path": "`+imgPath+`"}`)

	assert.False(t, result.IsError)
	assert.Equal(t, fmt.Sprintf("Read image file: Screenshot 2026-03-25 at 6.55.08 AM.png (%d bytes, image/png)", buf.Len()), result.Content)
	require.Len(t, result.MultiContent, 2)
	assert.Equal(t, llmapi.ContentPartTypeText, result.MultiContent[0].Type)
	assert.Equal(t, llmapi.ContentPartTypeImageURL, result.MultiContent[1].Type)
	assert.Contains(t, result.MultiContent[1].ImageURL, "data:image/png;base64,")
}

func TestReadFile_lineTruncation(t *testing.T) {
	dir := t.TempDir()

	// Write a file with a very long line.
	longLine := strings.Repeat("x", 800)
	content := "short line\n" + longLine + "\nlast line\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "long.txt"), []byte(content), 0o644))

	t.Run("default limit truncates long lines", func(t *testing.T) {
		tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
		result := tool.Execute(context.Background(), `{"path":"long.txt"}`)
		require.False(t, result.IsError)
		// Short lines should be intact.
		assert.Contains(t, result.Content, "L1: short line")
		assert.Contains(t, result.Content, "L3: last line")
		// Long line should be truncated with marker.
		assert.Contains(t, result.Content, "[truncated line]")
		assert.NotContains(t, result.Content, longLine)
	})

	t.Run("custom limit truncates at configured size", func(t *testing.T) {
		tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 50)
		result := tool.Execute(context.Background(), `{"path":"long.txt"}`)
		require.False(t, result.IsError)
		// The long line (line 2) should be truncated.
		assert.Contains(t, result.Content, "[truncated line]")
		// Extract line 2 content (after "L2: " prefix).
		for _, line := range strings.Split(result.Content, "\n") {
			after, ok := strings.CutPrefix(line, "L2: ")
			if ok {
				assert.LessOrEqual(t, len(after), 50)
				break
			}
		}
	})

	t.Run("lines within limit are not truncated", func(t *testing.T) {
		tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 1000)
		result := tool.Execute(context.Background(), `{"path":"long.txt"}`)
		require.False(t, result.IsError)
		// All lines fit within 1000 bytes, so no truncation.
		assert.Contains(t, result.Content, longLine)
		assert.NotContains(t, result.Content, "[truncated line]")
	})
}

func TestReadFile_binaryFileReturnsStub(t *testing.T) {
	dir := t.TempDir()
	// ELF-ish blob with a NUL in the first 8 KiB.
	data := []byte("\x7fELF\x02\x01\x01\x00binary\x00\x00payload")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.out"), data, 0o644))

	tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
	result := tool.Execute(context.Background(), `{"path":"a.out"}`)

	require.False(t, result.IsError)
	// Header carries identity (name, size, sha256).
	header := regexp.MustCompile(`^<binary file: a\.out, \d+ bytes, sha256=[0-9a-f]{64}`)
	assert.Regexp(t, header, result.Content)
	// Body steers the model toward bash-based inspection rather than
	// looping on the same read_file path.
	assert.Contains(t, result.Content, "use bash")
	assert.Contains(t, result.Content, "xxd")
}

func TestReadFile_textWithStrayBytesSanitised(t *testing.T) {
	dir := t.TempDir()
	// One latin-1 byte (0xff) inside an otherwise ASCII log line.
	data := []byte("normal line\nbad byte here: \xff oops\nmore text\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "latin1.log"), data, 0o644))

	tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
	result := tool.Execute(context.Background(), `{"path":"latin1.log"}`)

	require.False(t, result.IsError)
	assert.True(t, utf8.ValidString(result.Content),
		"sanitised content must be valid UTF-8")
	assert.Contains(t, result.Content, "\ufffd",
		"invalid byte must be replaced with U+FFFD")
	assert.Contains(t, result.Content, "(1 invalid UTF-8 byte replaced with U+FFFD)")
}

func TestReadFile_validUTF8PassesThroughVerbatim(t *testing.T) {
	dir := t.TempDir()
	data := []byte("héllo · 世界\nL2 ascii\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "utf8.txt"), data, 0o644))

	tool := newReadFile(localFS{}, dirURI(dir), NewFileTracker(), 0)
	result := tool.Execute(context.Background(), `{"path":"utf8.txt"}`)

	require.False(t, result.IsError)
	assert.Contains(t, result.Content, "héllo · 世界")
	assert.NotContains(t, result.Content, "invalid UTF-8")
	assert.NotContains(t, result.Content, "\ufffd")
}

func TestSearch(t *testing.T) {
	tests := []struct {
		name      string
		args      string
		setup     func(t *testing.T, dir string)
		assertFn  func(t *testing.T, result agent.ToolResult)
		useIgnore bool
	}{
		{
			name: "regex match returns file:line:content",
			args: `{"pattern": "hello"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "hello.txt:1:hello world")
			},
		},
		{
			name: "directory scoping restricts search",
			args: `{"pattern": "Foo", "path": "sub"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "nested.go")
			},
		},
		{
			name: "glob filter restricts to matching files",
			args: `{"pattern": ".*", "include": "*.go"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "nested.go")
				assert.NotContains(t, result.Content, "hello.txt")
			},
		},
		{
			name: "no matches returns no matches message",
			args: `{"pattern": "zzzznotfound"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "no matches found")
			},
		},
		{
			name: "invalid regex returns error",
			args: `{"pattern": "[invalid"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "invalid regex")
			},
		},
		{
			name: "invalid JSON returns error",
			args: `{broken`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "invalid arguments")
			},
		},
		{
			name: "skips .git directory",
			args: `{"pattern": "gitfile"}`,
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "config"),
					[]byte("gitfile content"), 0o644))
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.Contains(t, result.Content, "no matches found")
			},
		},
		{
			name:      "skips editor swap files when ignore filter is set",
			args:      `{"pattern": "swapcontent"}`,
			useIgnore: true,
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".hello.txt.rswp"),
					[]byte("swapcontent"), 0o644))
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.Contains(t, result.Content, "no matches found")
			},
		},
		{
			name:      "skips gitignored files when ignore filter is set",
			args:      `{"pattern": "secretcontent"}`,
			useIgnore: true,
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"),
					[]byte("ignored.txt\n"), 0o644))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "ignored.txt"),
					[]byte("secretcontent"), 0o644))
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.Contains(t, result.Content, "no matches found")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupWorkspace(t)
			if tt.setup != nil {
				tt.setup(t, dir)
			}
			var filter walkdir.Filter
			if tt.useIgnore {
				m, err := vctrl.LoadGitignore(localFS{root: dir})
				require.NoError(t, err)
				filter = m
			}
			tool := newSearch(localFS{root: dir}, dirURI(dir), NewFileTracker(), filter, NoIndex())

			result := tool.Execute(context.Background(), tt.args)
			tt.assertFn(t, result)
		})
	}
}

// fakeSearcher answers RegexpSearch with results, failing the call with
// err or the iterator with iterErr, and records what it was asked.
type fakeSearcher struct {
	results []searchapi.RegexpResult
	err     error
	iterErr error

	reqs   []searchapi.RegexpRequest
	served int
	closed bool
}

func (f *fakeSearcher) RegexpSearch(_ context.Context, req searchapi.RegexpRequest) (sdkiterator.Iterator[searchapi.RegexpResult], error) {
	f.reqs = append(f.reqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return &fakeResults{f: f}, nil
}

func (f *fakeSearcher) SemanticSearch(context.Context, searchapi.SemanticRequest) (sdkiterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error) {
	return nil, searchapi.SemanticStatus{}, searchapi.ErrUnsupported
}

func (f *fakeSearcher) SearchDirectory(context.Context, searchapi.Directory, searchapi.SemanticRequest) (sdkiterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error) {
	return nil, searchapi.SemanticStatus{}, searchapi.ErrUnsupported
}

func (f *fakeSearcher) RegexpSearchDirectory(context.Context, searchapi.Directory, searchapi.RegexpRequest) (sdkiterator.Iterator[searchapi.RegexpResult], error) {
	return nil, searchapi.ErrUnsupported
}

type fakeResults struct{ f *fakeSearcher }

func (r *fakeResults) Next(context.Context) (searchapi.RegexpResult, bool) {
	if r.f.served >= len(r.f.results) {
		return searchapi.RegexpResult{}, false
	}
	r.f.served++
	return r.f.results[r.f.served-1], true
}

func (r *fakeResults) Err() error {
	if r.f.served < len(r.f.results) {
		return nil
	}
	return r.f.iterErr
}

func (r *fakeResults) Close() error {
	r.f.closed = true
	return nil
}

func TestSearch_index(t *testing.T) {
	many := make([]searchapi.RegexpResult, 250)
	for i := range many {
		many[i] = searchapi.RegexpResult{Path: "hello.txt", Line: i + 1, Text: "hello"}
	}

	tests := []struct {
		name     string
		args     string
		searcher fakeSearcher
		// wantRoots is relative to the workspace, or nil when the index
		// must not be asked.
		wantRoots   []string
		wantInclude []string
		wantError   bool
		want        []string
		notWant     []string
		wantServed  int
	}{
		{
			name:      "empty path searches the workspace",
			args:      `{"pattern":"hello","path":null,"include":null}`,
			searcher:  fakeSearcher{results: []searchapi.RegexpResult{{Path: "hello.txt", Line: 1, Text: "hello world"}}},
			wantRoots: []string{"."},
			want:      []string{"hello.txt:1:hello world"},
		},
		{
			name:      "relative path",
			args:      `{"pattern":"Foo","path":"sub","include":null}`,
			searcher:  fakeSearcher{results: []searchapi.RegexpResult{{Path: "sub/nested.go", Line: 3, Text: "func Foo() {}"}}},
			wantRoots: []string{"sub"},
			want:      []string{filepath.Join("sub", "nested.go") + ":3:func Foo() {}"},
		},
		{
			name:      "absolute path inside the workspace",
			args:      `{"pattern":"Foo","path":"$DIR/sub/nested.go","include":null}`,
			searcher:  fakeSearcher{results: []searchapi.RegexpResult{{Path: "sub/nested.go", Line: 3, Text: "func Foo() {}"}}},
			wantRoots: []string{"sub/nested.go"},
			want:      []string{filepath.Join("sub", "nested.go") + ":3:func Foo() {}"},
		},
		{
			name:        "include is forwarded",
			args:        `{"pattern":"Foo","path":null,"include":"*.go"}`,
			searcher:    fakeSearcher{results: []searchapi.RegexpResult{{Path: "sub/nested.go", Line: 3, Text: "func Foo() {}"}}},
			wantRoots:   []string{"."},
			wantInclude: []string{"*.go"},
			want:        []string{"nested.go:3:func Foo() {}"},
		},
		{
			name: "skip dirs are dropped",
			args: `{"pattern":"needle","path":null,"include":null}`,
			searcher: fakeSearcher{results: []searchapi.RegexpResult{
				{Path: "vendor/lib.go", Line: 1, Text: "needle"},
				{Path: "web/node_modules/pkg/index.js", Line: 1, Text: "needle"},
				{Path: ".git/config", Line: 1, Text: "needle"},
				{Path: "kept.go", Line: 2, Text: "needle"},
			}},
			wantRoots: []string{"."},
			want:      []string{"kept.go:2:needle"},
			notWant:   []string{"vendor", "node_modules", ".git"},
		},
		{
			name:       "stops at the result cap",
			args:       `{"pattern":"hello","path":null,"include":null}`,
			searcher:   fakeSearcher{results: many},
			wantRoots:  []string{"."},
			want:       []string{"hello.txt:200:hello", "(results truncated at 200 matches)"},
			notWant:    []string{"hello.txt:201:hello"},
			wantServed: maxSearchResults,
		},
		{
			name:     "path outside the workspace walks without the index",
			args:     `{"pattern":"elsewhere","path":"$OUT","include":null}`,
			searcher: fakeSearcher{results: []searchapi.RegexpResult{{Path: "wrong.txt", Line: 1, Text: "elsewhere"}}},
			want:     []string{"outside.txt:1:elsewhere"},
			notWant:  []string{"wrong.txt"},
		},
		{
			name:      "unsupported call walks",
			args:      `{"pattern":"hello","path":null,"include":null}`,
			searcher:  fakeSearcher{err: fmt.Errorf("no index: %w", searchapi.ErrUnsupported)},
			wantRoots: []string{"."},
			want:      []string{"hello.txt:1:hello world"},
		},
		{
			name:      "unsupported stream walks",
			args:      `{"pattern":"hello","path":null,"include":null}`,
			searcher:  fakeSearcher{iterErr: searchapi.ErrUnsupported},
			wantRoots: []string{"."},
			want:      []string{"hello.txt:1:hello world"},
		},
		{
			name:      "index error is surfaced",
			args:      `{"pattern":"hello","path":null,"include":null}`,
			searcher:  fakeSearcher{err: errors.New("index is broken")},
			wantRoots: []string{"."},
			wantError: true,
			want:      []string{"index is broken"},
		},
		{
			name: "index error after results is a warning",
			args: `{"pattern":"hello","path":null,"include":null}`,
			searcher: fakeSearcher{
				results: []searchapi.RegexpResult{{Path: "hello.txt", Line: 1, Text: "hello world"}},
				iterErr: errors.New("stream broke"),
			},
			wantRoots: []string{"."},
			want:      []string{"hello.txt:1:hello world", "warning", "stream broke"},
		},
		{
			name:      "no index results",
			args:      `{"pattern":"hello","path":null,"include":null}`,
			searcher:  fakeSearcher{},
			wantRoots: []string{"."},
			want:      []string{"no matches found"},
		},
		{
			name:      "existing path without matches",
			args:      `{"pattern":"hello","path":"sub","include":null}`,
			searcher:  fakeSearcher{},
			wantRoots: []string{"sub"},
			want:      []string{"no matches found"},
		},
		{
			name:      "missing relative path is an error",
			args:      `{"pattern":"hello","path":"does/not/exist","include":null}`,
			searcher:  fakeSearcher{},
			wantError: true,
			want:      []string{"path does not exist: does/not/exist", "relative to $DIR"},
			notWant:   []string{"no matches found"},
		},
		{
			name:      "missing absolute path is an error",
			args:      `{"pattern":"hello","path":"$DIR/does/not/exist","include":null}`,
			searcher:  fakeSearcher{},
			wantError: true,
			want:      []string{"path does not exist: does/not/exist"},
			notWant:   []string{"no matches found", "relative to"},
		},
		{
			name:      "missing path outside the workspace is an error",
			args:      `{"pattern":"hello","path":"$OUT/missing","include":null}`,
			searcher:  fakeSearcher{},
			wantError: true,
			want:      []string{"path does not exist: $OUT/missing"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupWorkspace(t)
			out := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(out, "outside.txt"), []byte("elsewhere\n"), 0o644))
			vars := strings.NewReplacer("$DIR", dir, "$OUT", out)
			args := vars.Replace(tt.args)

			searcher := tt.searcher
			tracker := NewFileTracker()
			tool := newSearch(localFS{root: dir}, dirURI(dir), tracker, nil, &searcher)
			ctx := agent.WithParentToolCallID(t.Context(), "search_1")
			result := tool.Execute(ctx, args)

			assert.Equal(t, tt.wantError, result.IsError, result.Content)
			for _, want := range tt.want {
				assert.Contains(t, result.Content, vars.Replace(want))
			}
			for _, notWant := range tt.notWant {
				assert.NotContains(t, result.Content, notWant)
			}
			if tt.wantRoots == nil {
				assert.Empty(t, searcher.reqs)
				return
			}
			wantRoots := make([]string, len(tt.wantRoots))
			for i, root := range tt.wantRoots {
				wantRoots[i] = filepath.Join(dir, root)
			}
			require.Len(t, searcher.reqs, 1)
			assert.Equal(t, searchapi.RegexpRequest{
				Pattern: searcher.reqs[0].Pattern,
				Roots:   wantRoots,
				Include: tt.wantInclude,
			}, searcher.reqs[0])
			if tt.searcher.err == nil {
				assert.True(t, searcher.closed)
			}
			if tt.wantServed > 0 {
				assert.Equal(t, tt.wantServed, searcher.served)
			}
		})
	}
}

func TestSearch_indexTracksDiscovery(t *testing.T) {
	dir := setupWorkspace(t)
	tracker := NewFileTracker()
	searcher := &fakeSearcher{results: []searchapi.RegexpResult{{Path: "sub/nested.go", Line: 3, Text: "func Foo() {}"}}}
	tool := newSearch(localFS{root: dir}, dirURI(dir), tracker, nil, searcher)

	result := tool.Execute(agent.WithParentToolCallID(t.Context(), "search_1"), `{"pattern":"Foo"}`)

	require.False(t, result.IsError, result.Content)
	assert.Equal(t, []string{"search_1"}, tracker.ConsumeDiscoveries(filepath.Join(dir, "sub", "nested.go")))
}

func TestSearchTools_nilSearcherPanics(t *testing.T) {
	tests := []struct {
		name string
		fn   func()
	}{
		{"DefaultTools", func() {
			DefaultTools(localFS{}, localExec{}, dirURI("/workspace"), nil, nil, Config{}, configedit.NopConfig())
		}},
		{"search_content", func() { newSearch(localFS{}, dirURI("/workspace"), NewFileTracker(), nil, nil) }},
		{"grep_files", func() { NewGrepFiles(localFS{}, dirURI("/workspace"), NewFileTracker(), nil) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Panics(t, tt.fn)
		})
	}
}

func TestFindFiles(t *testing.T) {
	tests := []struct {
		name      string
		args      string
		setup     func(t *testing.T, dir string)
		assertFn  func(t *testing.T, result agent.ToolResult)
		useIgnore bool
	}{
		{
			name: "regex pattern matches files",
			args: `{"pattern": "\\.go$", "recursive": true}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "nested.go")
			},
		},
		{
			name: "non-recursive search only checks given directory",
			args: `{"pattern": ".*", "recursive": false}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "hello.txt")
				assert.NotContains(t, result.Content, "nested.go")
			},
		},
		{
			name: "non-recursive search checks files directly in scoped directory",
			args: `{"pattern": ".*", "path": "sub", "recursive": false}`,
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub", "deep"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "deep", "deeper.go"), nil, 0o644))
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "sub/nested.go")
				assert.NotContains(t, result.Content, "deeper.go")
			},
		},
		{
			name: "no matches returns message",
			args: `{"pattern": "\\.xyz$"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "no files found")
			},
		},
		{
			name: "missing path returns error",
			args: `{"pattern": ".*", "path": "does/not/exist"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "path does not exist: does/not/exist")
			},
		},
		{
			name: "missing path returns error without recursion",
			args: `{"pattern": ".*", "path": "does/not/exist", "recursive": false}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "path does not exist: does/not/exist")
			},
		},
		{
			name: "invalid JSON returns error",
			args: `invalid`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "invalid arguments")
			},
		},
		{
			name: "invalid regex returns error",
			args: `{"pattern": "[invalid"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "invalid regex")
			},
		},
		{
			name: "path parameter scopes search",
			args: `{"pattern": "\\.go$", "path": "sub"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "nested.go")
			},
		},
		{
			name: "wildcard matches all files",
			args: `{"pattern": ".*"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "hello.txt")
				assert.Contains(t, result.Content, "nested.go")
			},
		},
		{
			name: "partial match on directory component",
			args: `{"pattern": "nested"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "nested.go")
			},
		},
		{
			name: "skips .git directory",
			args: `{"pattern": ".*"}`,
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "HEAD"),
					[]byte("ref: refs/heads/main"), 0o644))
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.NotContains(t, result.Content, ".git")
				assert.NotContains(t, result.Content, "HEAD")
			},
		},
		{
			name:      "skips editor swap files when ignore filter is set",
			args:      `{"pattern": ".*"}`,
			useIgnore: true,
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".hello.txt.rswp"),
					[]byte("swap"), 0o644))
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.NotContains(t, result.Content, ".rswp")
			},
		},
		{
			name:      "skips gitignored files when ignore filter is set",
			args:      `{"pattern": ".*"}`,
			useIgnore: true,
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"),
					[]byte("ignored.txt\n"), 0o644))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "ignored.txt"),
					[]byte("secret"), 0o644))
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.NotContains(t, result.Content, "ignored.txt")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupWorkspace(t)
			if tt.setup != nil {
				tt.setup(t, dir)
			}
			var filter walkdir.Filter
			if tt.useIgnore {
				m, err := vctrl.LoadGitignore(localFS{root: dir})
				require.NoError(t, err)
				filter = m
			}
			tool := newFindFiles(localFS{root: dir}, dirURI(dir), NewFileTracker(), filter)

			result := tool.Execute(context.Background(), tt.args)
			tt.assertFn(t, result)
		})
	}
}

func TestFindFilesDefinitionDescribesRecursiveScope(t *testing.T) {
	tool := newFindFiles(localFS{}, dirURI("/workspace"), NewFileTracker(), nil)
	parameters, ok := tool.Definition().Function.Parameters.(map[string]any)
	require.True(t, ok)
	properties, ok := parameters["properties"].(map[string]any)
	require.True(t, ok)
	recursive, ok := properties["recursive"].(map[string]any)
	require.True(t, ok)

	assert.Equal(t, "boolean", recursive["type"])
	description, ok := recursive["description"].(string)
	require.True(t, ok)
	assert.Contains(t, description, "only files directly inside path")
	assert.Contains(t, description, "files in child directories are excluded")
	assert.Contains(t, description, "every descendant subdirectory under path, at any depth")
	assert.Contains(t, parameters["required"], "recursive")
	assert.NotContains(t, tool.Definition().Function.Description, "editor swap files")
}

func TestBash_args_do_not_include_program_name(t *testing.T) {
	var recorded workspaceapi.Cmd
	rec := &recordingExec{startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
		recorded = cmd
		if cmd.Watcher != nil {
			cmd.Watcher.WatchProcess() <- nil
		}
		return 1, nil
	}}
	tool := newBash(rec, dirURI("/workspace"), configedit.NopConfig())
	tool.Execute(context.Background(), `{"command": "ls -R .", "description": "List files recursively"}`)

	assert.Equal(t, "bash", recorded.Path)
	// Args must NOT include the program name — the executor prepends it.
	assert.Equal(t, []string{"-c", "ls -R ."}, recorded.Args,
		"Args must not include the program name; the executor adds it from Path")
}

func TestShellTools_send_only_the_rune_env(t *testing.T) {
	remote, err := workspaceapi.ParseURI("ssh://devbox/workspace")
	require.NoError(t, err)
	tools := []struct {
		name string
		run  func(t *testing.T, exec workspaceapi.Executor, cwd workspaceapi.URI)
	}{
		{
			name: "bash",
			run: func(_ *testing.T, exec workspaceapi.Executor, cwd workspaceapi.URI) {
				newBash(exec, cwd, configedit.NopConfig()).
					Execute(context.Background(), `{"command": "true", "description": "noop"}`)
			},
		},
		{
			name: "exec_command",
			run: func(t *testing.T, exec workspaceapi.Executor, cwd workspaceapi.URI) {
				mgr := NewSessionManager(context.Background(), exec, nil)
				t.Cleanup(func() { _ = mgr.Close() })
				NewExecCommand(mgr, cwd, configedit.NopConfig()).
					Execute(context.Background(), `{"cmd": "true"}`)
			},
		},
	}
	all := map[string]string{
		"RUNE_SOCKET":     "unix:///tmp/rune.sock",
		"RUNE_TOKEN":      "tok",
		"RUNE_CERT":       "cert",
		"RUNE_INSTALLDIR": "/install",
		"RUNE_PID":        "1234",
	}
	envs := []struct {
		name string
		cwd  workspaceapi.URI
		set  map[string]string
		want []string
	}{
		{
			name: "local",
			cwd:  dirURI("/workspace"),
			set:  all,
			want: []string{
				"RUNE_SOCKET=unix:///tmp/rune.sock",
				"RUNE_TOKEN=tok",
				"RUNE_CERT=cert",
				"RUNE_INSTALLDIR=/install",
				"RUNE_PID=1234",
			},
		},
		{
			name: "local with insecure auth",
			cwd:  dirURI("/workspace"),
			set: map[string]string{
				"RUNE_SOCKET":     "unix:///tmp/rune.sock",
				"RUNE_CERT":       "cert",
				"RUNE_INSTALLDIR": "/install",
				"RUNE_PID":        "1234",
			},
			want: []string{
				"RUNE_SOCKET=unix:///tmp/rune.sock",
				"RUNE_CERT=cert",
				"RUNE_INSTALLDIR=/install",
				"RUNE_PID=1234",
			},
		},
		{
			name: "remote clears the pid of this machine",
			cwd:  remote,
			set:  all,
			want: []string{
				"RUNE_SOCKET=unix:///tmp/rune.sock",
				"RUNE_TOKEN=tok",
				"RUNE_CERT=cert",
				"RUNE_INSTALLDIR=/install",
				"RUNE_PID=",
			},
		},
		{
			name: "local outside rune",
			cwd:  dirURI("/workspace"),
		},
		{
			name: "remote outside rune",
			cwd:  remote,
			want: []string{"RUNE_PID="},
		},
	}
	for _, tool := range tools {
		for _, env := range envs {
			t.Run(tool.name+"/"+env.name, func(t *testing.T) {
				t.Setenv("PATH", "/stale")
				t.Setenv("RUNE_DATADIR", "/extension-datadir")
				for k := range all {
					t.Setenv(k, "")
					if v, ok := env.set[k]; ok {
						t.Setenv(k, v)
					} else {
						require.NoError(t, os.Unsetenv(k))
					}
				}

				recorded := make(chan workspaceapi.Cmd, 1)
				rec := &recordingExec{startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
					recorded <- cmd
					cmd.Watcher.WatchProcess() <- nil
					return 1, nil
				}}
				tool.run(t, rec, env.cwd)

				assert.Equal(t, env.want, (<-recorded).Env)
			})
		}
	}
}

func TestBash_tells_the_executor_its_description(t *testing.T) {
	var recorded workspaceapi.Cmd
	rec := &recordingExec{startFn: func(_ context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
		recorded = cmd
		if cmd.Watcher != nil {
			cmd.Watcher.WatchProcess() <- nil
		}
		return 1, nil
	}}
	tool := newBash(rec, dirURI("/workspace"), configedit.NopConfig())
	tool.Execute(context.Background(), `{"command": "rm -f a", "description": "Remove a"}`)

	assert.Equal(t, "Remove a", recorded.Description)
}

func TestBash(t *testing.T) {
	tests := []struct {
		name     string
		args     string
		ctx      func() context.Context
		assertFn func(t *testing.T, result agent.ToolResult)
	}{
		{
			name: "success returns stdout",
			args: `{"command": "echo hello", "description": "Print hello"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "hello")
			},
		},
		{
			name: "captures stderr",
			args: `{"command": "echo stderr >&2", "description": "Print to stderr"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "stderr")
			},
		},
		{
			name: "nonzero exit returns error",
			args: `{"command": "exit 1", "description": "Exit with error"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "error:")
			},
		},
		{
			name: "cancelled context returns error",
			args: `{"command": "sleep 10", "description": "Sleep"}`,
			ctx: func() context.Context {
				ctx, cancel := context.WithTimeout(context.Background(), 0)
				_ = cancel
				return ctx
			},
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
			},
		},
		{
			name: "invalid JSON returns error",
			args: `garbage`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "invalid arguments")
			},
		},
		{
			name: "working_dir parameter changes directory",
			args: `{"command": "pwd", "description": "Print working dir", "working_dir": "sub"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "sub")
			},
		},
		{
			name: "command not found returns error",
			args: `{"command": "nonexistent_command_xyz_123", "description": "Run missing command"}`,
			assertFn: func(t *testing.T, result agent.ToolResult) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "error:")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupWorkspace(t)
			tool := newBash(localExec{}, dirURI(dir), configedit.NopConfig())

			ctx := context.Background()
			if tt.ctx != nil {
				ctx = tt.ctx()
			}

			result := tool.Execute(ctx, tt.args)
			tt.assertFn(t, result)
		})
	}
}

func TestBash_execute_uses_caller_context_without_adding_deadline(t *testing.T) {
	var capturedCtx context.Context
	rec := &recordingExec{startFn: func(ctx context.Context, cmd workspaceapi.Cmd) (workspaceapi.Pid, error) {
		capturedCtx = ctx
		if cmd.Watcher != nil {
			cmd.Watcher.WatchProcess() <- nil
		}
		return 1, nil
	}}
	tool := newBash(rec, dirURI("/workspace"), configedit.NopConfig())
	tool.Execute(context.Background(), `{"command": "echo hi", "description": "test"}`)

	_, ok := capturedCtx.Deadline()
	assert.False(t, ok, "bash should not add its own deadline")
}

func TestBash_definition_does_not_expose_timeout_parameter(t *testing.T) {
	tool := newBash(localExec{}, dirURI("/workspace"), configedit.NopConfig())
	def := tool.Definition()
	params, ok := def.Function.Parameters.(map[string]any)
	require.True(t, ok)
	props, ok := params["properties"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, props, "timeout")
}

func TestBash_truncation_snaps_to_rune_boundary(t *testing.T) {
	dir := setupWorkspace(t)
	// Build a payload that places a multi-byte rune across the
	// 100 KiB truncation boundary, then trails a sentinel that must be
	// cut. printf 'a%.0s' is portable across bash/macOS.
	const cap = 100 * 1024
	script := fmt.Sprintf(
		`printf 'a%%.0s' {1..%d}; printf '\xe2\x86\x92'; printf 'TAILSENTINEL'`,
		cap-1,
	)
	tool := newBash(localExec{}, dirURI(dir), configedit.NopConfig())
	args := fmt.Sprintf(`{"command": %q, "description": "boundary"}`, script)

	result := tool.Execute(context.Background(), args)

	require.False(t, result.IsError, "expected success, got: %s", result.Content)
	require.True(t, utf8.ValidString(result.Content),
		"bash output must be valid UTF-8 after truncation; bytes=%d", len(result.Content))
	assert.Contains(t, result.Content, "(output truncated at",
		"expected truncation notice")
	// The trailing sentinel lives past the cap and must be dropped.
	assert.NotContains(t, result.Content, "TAILSENTINEL")
}

func TestApplyPatch(t *testing.T) {
	tests := []struct {
		name     string
		args     string
		setup    func(t *testing.T, dir string)
		assertFn func(t *testing.T, result agent.ToolResult, dir string)
	}{
		{
			name: "create new file via patch",
			args: `{"patch": "*** Begin Patch\n*** Add File: created.txt\n+hello world\n*** End Patch"}`,
			assertFn: func(t *testing.T, result agent.ToolResult, dir string) {
				assert.False(t, result.IsError)
				assert.Contains(t, result.Content, "1/1")

				data, err := os.ReadFile(filepath.Join(dir, "created.txt"))
				require.NoError(t, err)
				assert.Equal(t, "hello world", string(data))
			},
		},
		{
			name: "delete file via patch",
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "doomed.txt"), []byte("bye"), 0o644))
			},
			args: `{"patch": "*** Begin Patch\n*** Delete File: doomed.txt\n*** End Patch"}`,
			assertFn: func(t *testing.T, result agent.ToolResult, dir string) {
				assert.False(t, result.IsError)
				_, err := os.Stat(filepath.Join(dir, "doomed.txt"))
				assert.True(t, os.IsNotExist(err))
			},
		},
		{
			name: "update file via patch",
			args: `{"patch": "*** Begin Patch\n*** Update File: hello.txt\n@@\n hello world\n-second line\n+SECOND LINE\n*** End Patch"}`,
			assertFn: func(t *testing.T, result agent.ToolResult, dir string) {
				assert.False(t, result.IsError)

				data, err := os.ReadFile(filepath.Join(dir, "hello.txt"))
				require.NoError(t, err)
				assert.Contains(t, string(data), "SECOND LINE")
				assert.NotContains(t, string(data), "second line")
			},
		},
		{
			name: "parse error returns error",
			args: `{"patch": "not a valid patch"}`,
			assertFn: func(t *testing.T, result agent.ToolResult, dir string) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "parse patch")
			},
		},
		{
			name: "invalid JSON returns error",
			args: `bad json`,
			assertFn: func(t *testing.T, result agent.ToolResult, dir string) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "invalid arguments")
			},
		},
		{
			name: "hunk mismatch returns error",
			args: `{"patch": "*** Begin Patch\n*** Update File: hello.txt\n@@\n nonexistent context\n-nope\n+yep\n*** End Patch"}`,
			assertFn: func(t *testing.T, result agent.ToolResult, dir string) {
				assert.True(t, result.IsError)
				assert.Contains(t, result.Content, "errors")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupWorkspace(t)
			tool := newApplyPatch(localFS{}, dirURI(dir), NewFileTracker(), &stubLSP{})

			if tt.setup != nil {
				tt.setup(t, dir)
			}

			result := tool.Execute(context.Background(), tt.args)
			tt.assertFn(t, result, dir)
		})
	}
}

func TestFileTracker(t *testing.T) {
	t.Run("verify returns nil when no hash recorded", func(t *testing.T) {
		ft := NewFileTracker()
		err := ft.Verify("/some/path", []byte("content"))
		assert.NoError(t, err)
	})

	t.Run("verify returns nil when content matches", func(t *testing.T) {
		ft := NewFileTracker()
		data := []byte("hello world")
		ft.Record("/some/path", data)
		assert.NoError(t, ft.Verify("/some/path", data))
	})

	t.Run("verify returns error when content changed", func(t *testing.T) {
		ft := NewFileTracker()
		ft.Record("/some/path", []byte("original"))
		err := ft.Verify("/some/path", []byte("modified"))
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "has changed since it was last read")
	})

	t.Run("forget removes tracking", func(t *testing.T) {
		ft := NewFileTracker()
		ft.Record("/some/path", []byte("content"))
		ft.Forget("/some/path")
		assert.NoError(t, ft.Verify("/some/path", []byte("different")))
	})

	t.Run("record updates existing hash", func(t *testing.T) {
		ft := NewFileTracker()
		ft.Record("/some/path", []byte("v1"))
		ft.Record("/some/path", []byte("v2"))
		assert.NoError(t, ft.Verify("/some/path", []byte("v2")))
		assert.Error(t, ft.Verify("/some/path", []byte("v1")))
	})
}

func TestApplyPatch_stale_file(t *testing.T) {
	dir := setupWorkspace(t)
	tracker := NewFileTracker()
	readTool := newReadFile(localFS{}, dirURI(dir), tracker, 0)
	patchTool := newApplyPatch(localFS{}, dirURI(dir), tracker, &stubLSP{})

	// Read the file (records hash).
	result := readTool.Execute(context.Background(), `{"path": "hello.txt"}`)
	require.False(t, result.IsError)

	// Modify the file externally.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hello.txt"),
		[]byte("externally modified\n"), 0o644))

	// Patch should fail: file has changed.
	result = patchTool.Execute(context.Background(),
		`{"patch": "*** Begin Patch\n*** Update File: hello.txt\n@@\n hello world\n-second line\n+SECOND LINE\n*** End Patch"}`)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content, "has changed since it was last read")
}

func TestApplyPatch_touchedFiles(t *testing.T) {
	tests := []struct {
		name         string
		args         string
		setup        func(t *testing.T, dir string)
		wantTouched  int
		wantError    bool
		wantContains string // substring expected in first TouchedFiles entry
	}{
		{
			name:         "single add populates touched files",
			args:         `{"patch": "*** Begin Patch\n*** Add File: new.txt\n+content\n*** End Patch"}`,
			wantTouched:  1,
			wantContains: "new.txt",
		},
		{
			name:         "single update populates touched files",
			args:         `{"patch": "*** Begin Patch\n*** Update File: hello.txt\n@@\n hello world\n-second line\n+SECOND LINE\n*** End Patch"}`,
			wantTouched:  1,
			wantContains: "hello.txt",
		},
		{
			name: "delete-only yields no touched files",
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "doomed.txt"), []byte("bye"), 0o644))
			},
			args:        `{"patch": "*** Begin Patch\n*** Delete File: doomed.txt\n*** End Patch"}`,
			wantTouched: 0,
		},
		{
			name:        "multi-file patch populates multiple touched files",
			args:        `{"patch": "*** Begin Patch\n*** Add File: a.txt\n+a\n*** Add File: b.txt\n+b\n*** End Patch"}`,
			wantTouched: 2,
		},
		{
			name: "mixed add and delete only counts non-delete",
			setup: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "old.txt"), []byte("old"), 0o644))
			},
			args:         `{"patch": "*** Begin Patch\n*** Delete File: old.txt\n*** Add File: new2.txt\n+new\n*** End Patch"}`,
			wantTouched:  1,
			wantContains: "new2.txt",
		},
		{
			name:        "error result has no touched files",
			args:        `{"patch": "not a valid patch"}`,
			wantError:   true,
			wantTouched: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := setupWorkspace(t)
			tool := newApplyPatch(localFS{}, dirURI(dir), NewFileTracker(), &stubLSP{})

			if tt.setup != nil {
				tt.setup(t, dir)
			}

			result := tool.Execute(context.Background(), tt.args)

			if tt.wantError {
				assert.True(t, result.IsError)
				assert.Empty(t, result.TouchedFiles)
				return
			}

			assert.False(t, result.IsError)
			assert.Len(t, result.TouchedFiles, tt.wantTouched)
			if tt.wantContains != "" && len(result.TouchedFiles) > 0 {
				assert.Contains(t, result.TouchedFiles[0], tt.wantContains)
			}
		})
	}
}

func TestApplyPatch_forgets_hash_after_apply(t *testing.T) {
	dir := setupWorkspace(t)
	tracker := NewFileTracker()
	readTool := newReadFile(localFS{}, dirURI(dir), tracker, 0)
	patchTool := newApplyPatch(localFS{}, dirURI(dir), tracker, &stubLSP{})

	// Read and patch.
	result := readTool.Execute(context.Background(), `{"path": "hello.txt"}`)
	require.False(t, result.IsError)

	result = patchTool.Execute(context.Background(),
		`{"patch": "*** Begin Patch\n*** Update File: hello.txt\n@@\n hello world\n-second line\n+SECOND LINE\n*** End Patch"}`)
	require.False(t, result.IsError)

	// Hash was forgotten, so a second patch without re-reading
	// should proceed (no hash to verify against).
	result = patchTool.Execute(context.Background(),
		`{"patch": "*** Begin Patch\n*** Update File: hello.txt\n@@\n hello world\n-SECOND LINE\n+final line\n*** End Patch"}`)
	assert.False(t, result.IsError)
}

func setupWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(dir, "hello.txt"),
		[]byte("hello world\nsecond line\nthird line\n"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "nested.go"),
		[]byte("package sub\n\nfunc Foo() {}\n"), 0o644))

	return dir
}

// blockingFS blocks the first OpenFile of blockFile until release is
// closed, so tests can cancel a search while it is in flight.
type blockingFS struct {
	localFS
	blockFile string
	opened    chan struct{}
	release   chan struct{}
	once      sync.Once
}

func (f *blockingFS) OpenFile(path string, flag int, mode os.FileMode) (workspaceapi.File, error) {
	if filepath.Base(path) == f.blockFile {
		f.once.Do(func() { close(f.opened) })
		<-f.release
	}
	return f.localFS.OpenFile(path, flag, mode)
}

func TestSearchTools_explicitFilePath(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "target.txt"),
		[]byte("needle in target\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sibling.txt"),
		[]byte("needle in sibling\n"), 0o644))

	tests := []struct {
		name string
		tool agent.Tool
		args string
	}{
		{
			"search_content",
			newSearch(localFS{root: dir}, dirURI(dir), NewFileTracker(), nil, NoIndex()),
			`{"pattern":"needle","path":"target.txt","include":null}`,
		},
		{
			"find_files",
			newFindFiles(localFS{root: dir}, dirURI(dir), NewFileTracker(), nil),
			`{"pattern":".*","path":"target.txt"}`,
		},
		{
			"grep_files",
			NewGrepFiles(localFS{root: dir}, dirURI(dir), NewFileTracker(), NoIndex()),
			`{"pattern":"needle","path":"target.txt"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.tool.Execute(t.Context(), tt.args)
			require.False(t, result.IsError, result.Content)
			assert.Contains(t, result.Content, "target.txt")
			assert.NotContains(t, result.Content, "sibling.txt")
		})
	}
}

func TestSearchContent_skipsBinaryFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bin.dat"),
		[]byte("needle in binary\n\x00\x00\x01\x02"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "text.txt"),
		[]byte("needle in text\n"), 0o644))

	tool := newSearch(localFS{root: dir}, dirURI(dir), NewFileTracker(), nil, NoIndex())
	result := tool.Execute(t.Context(), `{"pattern":"needle","path":"","include":null}`)

	require.False(t, result.IsError, result.Content)
	assert.Contains(t, result.Content, "text.txt")
	assert.NotContains(t, result.Content, "bin.dat")
}

func TestSearchTools_canceledContext(t *testing.T) {
	dir := setupWorkspace(t)
	tests := []struct {
		name string
		tool agent.Tool
		args string
	}{
		{
			"search_content",
			newSearch(localFS{root: dir}, dirURI(dir), NewFileTracker(), nil, NoIndex()),
			`{"pattern":"hello","path":"","include":null}`,
		},
		{
			"find_files",
			newFindFiles(localFS{root: dir}, dirURI(dir), NewFileTracker(), nil),
			`{"pattern":".*","path":""}`,
		},
		{
			"grep_files",
			NewGrepFiles(localFS{root: dir}, dirURI(dir), NewFileTracker(), NoIndex()),
			`{"pattern":"hello"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			result := tt.tool.Execute(ctx, tt.args)
			assert.True(t, result.IsError, result.Content)
		})
	}
}

func TestSearchContent_cancelDuringSearch(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "match.txt"),
		[]byte("needle here\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "block.txt"),
		[]byte("needle here\n"), 0o644))

	fs := &blockingFS{
		localFS:   localFS{root: dir},
		blockFile: "block.txt",
		opened:    make(chan struct{}),
		release:   make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-fs.opened
		cancel()
		close(fs.release)
	}()

	tool := newSearch(fs, dirURI(dir), NewFileTracker(), nil, NoIndex())
	result := tool.Execute(ctx, `{"pattern":"needle","path":"","include":null}`)

	assert.True(t, result.IsError, result.Content)
	assert.NotContains(t, result.Content, "match.txt")
}

func TestDefaultTools_wiresApplyPatchLSP(t *testing.T) {
	lsp := &stubLSP{}
	tools, _ := DefaultTools(localFS{}, localExec{}, dirURI("/workspace"), lsp, NoIndex(), Config{}, configedit.NopConfig())

	// Verify the apply_patch tool got the lsp reference.
	var found bool
	for _, tool := range tools {
		if ap, ok := tool.(*applyPatchTool); ok {
			assert.Equal(t, lsp, ap.lsp)
			found = true
		}
	}
	assert.True(t, found, "apply_patch tool not found in DefaultTools")
}

func TestApplyPatch_notifiesLSP(t *testing.T) {
	dir := setupWorkspace(t)

	var received []semanticapi.FileEvent
	lsp := &stubLSP{
		didChangeWatchedFilesFn: func(p semanticapi.DidChangeWatchedFilesParams) error {
			received = append(received, p.Changes...)
			return nil
		},
	}

	tool := newApplyPatch(localFS{}, dirURI(dir), NewFileTracker(), lsp)

	// Successful patch should notify LSP.
	result := tool.Execute(context.Background(),
		`{"patch": "*** Begin Patch\n*** Update File: hello.txt\n@@\n hello world\n-second line\n+SECOND LINE\n*** End Patch"}`)
	require.False(t, result.IsError, result.Content)

	require.Len(t, received, 1)
	assert.Equal(t, semanticapi.FileChangeTypeChanged, received[0].Type)
	assert.Contains(t, received[0].URI, "hello.txt")
}

func TestApplyPatch_withoutLSP(t *testing.T) {
	dir := setupWorkspace(t)
	tool := newApplyPatch(localFS{}, dirURI(dir), NewFileTracker(), nil)

	result := tool.Execute(context.Background(),
		`{"patch": "*** Begin Patch\n*** Update File: hello.txt\n@@\n hello world\n-second line\n+SECOND LINE\n*** End Patch"}`)
	require.False(t, result.IsError, result.Content)
	data, err := os.ReadFile(filepath.Join(dir, "hello.txt"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "SECOND LINE", "a host without a language server still applies patches")
}

func TestApplyPatch_notifiesLSP_addAndDelete(t *testing.T) {
	dir := setupWorkspace(t)

	var received []semanticapi.FileEvent
	lsp := &stubLSP{
		didChangeWatchedFilesFn: func(p semanticapi.DidChangeWatchedFilesParams) error {
			received = append(received, p.Changes...)
			return nil
		},
	}

	tool := newApplyPatch(localFS{}, dirURI(dir), NewFileTracker(), lsp)

	result := tool.Execute(context.Background(),
		`{"patch": "*** Begin Patch\n*** Add File: new.go\n+package main\n*** Delete File: hello.txt\n*** End Patch"}`)
	require.False(t, result.IsError, result.Content)

	require.Len(t, received, 2)

	// Find add and delete events.
	var addEvent, deleteEvent semanticapi.FileEvent
	for _, e := range received {
		switch e.Type {
		case semanticapi.FileChangeTypeCreated:
			addEvent = e
		case semanticapi.FileChangeTypeDeleted:
			deleteEvent = e
		}
	}
	assert.Contains(t, addEvent.URI, "new.go")
	assert.Contains(t, deleteEvent.URI, "hello.txt")
}

func (localExec) LookPath(context.Context, string, string) (string, error) {
	return "", errors.ErrUnsupported
}

func (*recordingExec) LookPath(context.Context, string, string) (string, error) {
	return "", errors.ErrUnsupported
}

func TestTurnTools(t *testing.T) {
	names := func(author agent.PolicyAuthor) []string {
		var got []string
		for _, tool := range TurnTools(author) {
			got = append(got, tool.Definition().Function.Name)
		}
		return got
	}
	base := []string{
		"pin", "mark_subtask",
		"document_list", "document_read", "document_search", "document_sections", "document_diff", "document_label",
	}
	assert.Equal(t, append(slices.Clone(base), "policy"), names(agent.PolicyAuthorTool))
	assert.Equal(t, append(slices.Clone(base), "policy"), names(""))
	assert.Equal(t, base, names(agent.PolicyAuthorSide))
	assert.Equal(t, base, names(agent.PolicyAuthorOff))
}
