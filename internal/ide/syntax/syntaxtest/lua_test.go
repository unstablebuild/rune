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

package syntaxtest

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/handler/handlertest"
	"unstable.build/rune/internal/ide/syntax"
	"unstable.build/rune/internal/ide/syntax/treesitter"
	"unstable.build/rune/internal/text"
)

func TestLuaTreeStateIntegration(t *testing.T) {
	t.Run("ready tree reports a fully initialized lua state", func(t *testing.T) {
		tree, cleanup := newLuaTree(t, luaFileContent)
		defer cleanup()
		defer func() { require.NoError(t, tree.Close()) }()

		it := tree.State()
		defer it.Close()
		actual, ok := it.Next(context.Background())
		require.True(t, ok)
		assert.Equal(t, syntax.State{
			LangID:     "lua",
			Folds:      true,
			Indents:    true,
			Highlights: true,
			Progress:   1,
		}, actual)
	})

	t.Run("incomplete code reports a parser error", func(t *testing.T) {
		tree, cleanup := newLuaTree(t, luaIncompleteContent)
		defer cleanup()
		defer func() { require.NoError(t, tree.Close()) }()

		it := tree.State()
		defer it.Close()
		actual, ok := it.Next(context.Background())
		require.True(t, ok)
		assert.Equal(t, "lua", actual.LangID)
		assert.True(t, actual.Highlights)
		assert.NotEmpty(t, actual.ParserError)
	})
}

func TestLuaTreeQueryIntegration(t *testing.T) {
	cases := []struct {
		name    string
		content string
		capture string
		want    []treesitter.Match
	}{
		{
			content: luaFileContent,
			capture: "local.definition.function",
			want: []treesitter.Match{
				{LineString: "function M.add(a, b)", Line: 4},
				{LineString: "local function helper(items)", Line: 14},
			},
		},
		{
			content: luaFileContent,
			capture: "local.definition.method",
			want: []treesitter.Match{
				{LineString: "function M:greet(name)", Line: 8},
			},
		},
		{
			content: luaFileContent,
			capture: "local.definition.var",
			want: []treesitter.Match{
				{LineString: "local M = {}", Line: 0},
				{LineString: "  local total = 0", Line: 15},
				{LineString: "  for _, v in ipairs(items) do", Line: 16},
				{LineString: "  for _, v in ipairs(items) do", Line: 16},
				{LineString: "    total = total + v", Line: 17},
				{LineString: "local config = {", Line: 22},
			},
		},
		{
			content: luaFileContent,
			capture: "local.definition.parameter",
			want: []treesitter.Match{
				{LineString: "function M.add(a, b)", Line: 4},
				{LineString: "function M.add(a, b)", Line: 4},
				{LineString: "function M:greet(name)", Line: 8},
				{LineString: "local function helper(items)", Line: 14},
			},
		},
		{
			name:    "declarations before a syntax error still resolve",
			content: luaIncompleteContent,
			capture: "local.definition.function",
			want: []treesitter.Match{
				{LineString: "local function stable()", Line: 0},
			},
		},
	}
	for _, c := range cases {
		name := c.name
		if name == "" {
			name = c.capture
		}
		t.Run(name, func(t *testing.T) {
			tree, cleanup := newLuaTree(t, c.content)
			defer cleanup()
			defer func() { require.NoError(t, tree.Close()) }()

			it, err := tree.Query("locals.scm", c.capture)
			require.NoError(t, err)
			matches, err := iterator.ToSlice(context.Background(), it)
			require.NoError(t, err)
			for i := range c.want {
				c.want[i].CaptureName = c.capture
			}
			assert.Equal(t, c.want, matches)
		})
	}

	t.Run("references cover the uses of a local", func(t *testing.T) {
		tree, cleanup := newLuaTree(t, luaFileContent)
		defer cleanup()
		defer func() { require.NoError(t, tree.Close()) }()

		it, err := tree.Query("locals.scm", "local.reference")
		require.NoError(t, err)
		matches, err := iterator.ToSlice(context.Background(), it)
		require.NoError(t, err)
		lines := map[int]bool{}
		for _, m := range matches {
			lines[m.Line] = true
		}
		for _, line := range []int{5, 10, 17, 19, 27} {
			assert.True(t, lines[line], "line %d references a local", line)
		}
	})
}

func TestLuaTreeFoldsIntegration(t *testing.T) {
	tree, cleanup := newLuaTree(t, luaFileContent)
	defer cleanup()
	defer func() { require.NoError(t, tree.Close()) }()

	it, ok := tree.Folds()
	require.True(t, ok)
	folds, err := iterator.ToSlice(context.Background(), it)
	require.NoError(t, err)
	rows := map[[2]int]bool{}
	for _, f := range folds {
		rows[[2]int{f.Start.Y, f.End.Y}] = true
	}
	for _, want := range []struct {
		what       string
		start, end int
	}{
		{"function M.add", 4, 6},
		{"method M:greet", 8, 12},
		{"if statement", 9, 11},
		{"local function helper", 14, 20},
		{"for statement", 16, 18},
		{"table constructor", 22, 25},
	} {
		assert.True(t, rows[[2]int{want.start, want.end}],
			"%s folds rows %d-%d; got %v", want.what, want.start, want.end, folds)
	}
}

func TestLuaTreeHighlightsIntegration(t *testing.T) {
	var wg sync.WaitGroup
	ready := func(context.Context) error { wg.Done(); return nil }
	const width, height = 40, 15
	mu, comp, cleanup := newTestCase(t, newInstalledLuaPkgManager(t), width, height, ready)
	defer cleanup()
	w := newWriter(width, height)

	wg.Add(1)
	mu.Lock()
	newEditFileName(t, mu, comp, luaHighlightContent, "highlight.lua")
	mu.Unlock()
	wg.Wait()

	handlertest.TestHandler(t, comp.Browser(), []handlertest.SingleTestCase{
		{Event: term.Event{Ch: 'g', Type: term.EventKey}, Expected: luaHighlightFrame},
	}, w)
}

func TestLuaTreeIndentsIntegration(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		input    string
		expected string
	}{
		{name: "enter after function indents", content: luaIndentFunctionContent, input: "ggo", expected: luaIndentFunctionFrame},
		{name: "enter in a table indents", content: luaIndentTableContent, input: "ggo", expected: luaIndentTableFrame},
		{name: "reindent dedents end", content: luaIndentEndContent, input: "ggjjV=", expected: luaIndentEndFrame},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var wg sync.WaitGroup
			ready := func(context.Context) error { wg.Done(); return nil }
			const width, height = 30, 15
			mu, comp, cleanup := newTestCase(t, newInstalledLuaPkgManager(t), width, height, ready)
			defer cleanup()
			w := newWriter(width, height)

			wg.Add(1)
			mu.Lock()
			newEditFileName(t, mu, comp, c.content, "indent.lua")
			mu.Unlock()
			wg.Wait()

			handlertest.TestHandlerSequenceWriter(t, w, comp.Browser(), width, height,
				[]handlertest.SequenceTestCase{{InputSequence: c.input, Expected: c.expected}})
		})
	}
}

func TestLuaInjectionsIntegration(t *testing.T) {
	rng := func(sx, sy, ex, ey int) term.Range {
		return term.Range{Start: term.Coordinates{X: sx, Y: sy}, End: term.Coordinates{X: ex, Y: ey}}
	}
	cases := []struct {
		name    string
		content string
		want    []treesitter.Injection
	}{
		{
			name:    "luadoc starts after the third dash",
			content: "---@param x number\nlocal function f(x) end",
			want:    []treesitter.Injection{{Language: "luadoc", Range: rng(3, 0, 18, 0)}},
		},
		{
			name:    "luadoc class annotation",
			content: "--- @class Point",
			want:    []treesitter.Injection{{Language: "luadoc", Range: rng(3, 0, 16, 0)}},
		},
		{
			name:    "plain comment is comment",
			content: "-- TODO: tidy",
			want:    []treesitter.Injection{{Language: "comment", Range: rng(2, 0, 13, 0)}},
		},
		{
			name:    "ffi.cdef is c",
			content: "ffi.cdef[[int printf(const char *fmt, ...);]]",
			want:    []treesitter.Injection{{Language: "c", Range: rng(10, 0, 43, 0)}},
		},
		{
			name:    "string.match pattern is luap",
			content: `local n = string.match(s, "%d+")`,
			want:    []treesitter.Injection{{Language: "luap", Range: rng(27, 0, 30, 0)}},
		},
		{
			name:    "method gsub pattern is luap",
			content: `local t = s:gsub("%s+", "")`,
			want:    []treesitter.Injection{{Language: "luap", Range: rng(18, 0, 21, 0)}},
		},
		{
			name:    "other string arguments are not injected",
			content: `print("%d+")`,
			want:    []treesitter.Injection{},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree := newLuaHostTree(t, c.content)
			got, ok := tree.Injections()
			require.True(t, ok)
			assert.Equal(t, c.want, got)
		})
	}
}

func newInstalledLuaPkgManager(t *testing.T) *mockPkgManager {
	return newInstalledPkgManagerWithFiles(t,
		"lua/tree-sitter.so",
		"lua/highlights.scm",
		"lua/indents.scm",
		"lua/folds.scm",
		"lua/locals.scm",
		"lua/injections.scm",
	)
}

func newLuaTree(t *testing.T, content string) (*treesitter.Tree, func()) {
	var wg sync.WaitGroup
	ready := func(context.Context) error { wg.Done(); return nil }
	const width, height = 30, 15
	mu, comp, cleanup := newTestCase(t, newInstalledLuaPkgManager(t), width, height, ready)

	wg.Add(1)
	mu.Lock()
	_, h := newEditFileName(t, mu, comp, content, strconv.Itoa(int(i.Add(1)))+".lua")
	mu.Unlock()
	wg.Wait()

	cref, ok := h.(*text.StatusBar)
	require.True(t, ok)
	tree, ok := cref.Buffer().View().(*treesitter.Tree)
	require.True(t, ok)
	return tree, cleanup
}

// newLuaHostTree parses content with the lua package alone, so the
// injected languages are only reported, not loaded.
func newLuaHostTree(t *testing.T, content string) *treesitter.Tree {
	t.Helper()
	buf := cell.NewBuffer()
	_, err := buf.ReadFrom(strings.NewReader(content))
	require.NoError(t, err)
	uri, err := workspaceapi.ParseURI("memory:///host.lua")
	require.NoError(t, err)
	var mu sync.Mutex
	tree := treesitter.New(context.Background(), &recordingNotifications{}, term.NopInterrupter(),
		newInstalledLuaPkgManager(t), syntax.FuncLocationSetter(func(textapi.LocationList) {}), uri, buf,
		nopFlusherCloser{}, nil, serializedSyntaxConfig(&mu)).(*treesitter.Tree)
	t.Cleanup(func() { require.NoError(t, tree.Close()) })
	it := tree.State()
	defer it.Close()
	_, ok := it.Next(context.Background())
	require.True(t, ok)
	return tree
}

const luaFileContent = `local M = {}

---Adds two numbers.
---@param a number
function M.add(a, b)
  return a + b
end

function M:greet(name)
  if name then
    return "hi " .. name
  end
end

local function helper(items)
  local total = 0
  for _, v in ipairs(items) do
    total = total + v
  end
  return total
end

local config = {
  name = "demo",
  pattern = ("a.b"):match("%a+"),
}

return M
`

const luaIncompleteContent = `local function stable()
  return 1
end

local function broken(
`

const luaHighlightContent = `local M = {}

-- greet says hello
function M.greet(name)
  if name == nil then
    return "hi"
  end
  return "hi " .. name
end

return M
`

// The conditional keywords and nil carry captures the test config gives
// no attribute, so only the function keywords, returns, strings and the
// comment stand out.
const luaHighlightFrame = `┌###############───────────────────────┐
│# #############                       │
├──────────────────────────────────────┤
│###################                   │
│######## M.greet(name)                │
│  if name == nil then                 │
│    ###### ####                       │
│  end                                 │
│  ###### ##### .. name                │
│###                                   │
│                                      │
│###### M                              │
│                                      │
│                                NORMAL│
└──────────────────────────────────────┘`

const luaIndentFunctionContent = `function f()
end
`

const luaIndentFunctionFrame = `┌#############───────────────┐
│# ###########               │
├────────────────────────────┤
│######## f()                │
│    ▐                       │
│###                         │
│                            │
│                            │
│                            │
│                            │
│                            │
│                            │
│                            │
│                     #######│
└────────────────────────────┘`

const luaIndentTableContent = `local t = {
}
`

const luaIndentTableFrame = `┌#############───────────────┐
│# ###########               │
├────────────────────────────┤
│##### t = {                 │
│    ▐                       │
│}                           │
│                            │
│                            │
│                            │
│                            │
│                            │
│                            │
│                            │
│                     #######│
└────────────────────────────┘`

// luaIndentEndContent is tab indented, like StyLua formats Lua.
const luaIndentEndContent = "function f()\n\treturn 1\n\tend\n"

const luaIndentEndFrame = `┌#############───────────────┐
│# ###########               │
├────────────────────────────┤
│######## f()                │
│    ###### #                │
│###                         │
│                            │
│                            │
│                            │
│                            │
│                            │
│                            │
│                            │
│                      NORMAL│
└────────────────────────────┘`
