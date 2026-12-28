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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/cmd/rune-agent/agent"
)

// --- mock Parser ---

type stubParser struct {
	searchNodeFn func(syntaxapi.NodeCaptureName) (iterator.Iterator[syntaxapi.Result], error)
	queryNodeFn  func(workspaceapi.URI, syntaxapi.NodeCaptureName) (iterator.Iterator[syntaxapi.Result], error)
	searchFn     func(string, []string, ...string) (iterator.Iterator[syntaxapi.Result], error)
	queryFn      func(workspaceapi.URI, string, []string) (iterator.Iterator[syntaxapi.Result], error)
}

func (s *stubParser) SearchNode(n syntaxapi.NodeCaptureName, _ ...string) (iterator.Iterator[syntaxapi.Result], error) {
	if s.searchNodeFn != nil {
		return s.searchNodeFn(n)
	}
	return iterator.FromSlice[syntaxapi.Result](nil), nil
}

func (s *stubParser) QueryNode(uri workspaceapi.URI, n syntaxapi.NodeCaptureName) (iterator.Iterator[syntaxapi.Result], error) {
	if s.queryNodeFn != nil {
		return s.queryNodeFn(uri, n)
	}
	return iterator.FromSlice[syntaxapi.Result](nil), nil
}

func (s *stubParser) Search(query string, captures []string, languages ...string) (iterator.Iterator[syntaxapi.Result], error) {
	if s.searchFn != nil {
		return s.searchFn(query, captures, languages...)
	}
	return iterator.FromSlice[syntaxapi.Result](nil), nil
}

func (s *stubParser) Query(uri workspaceapi.URI, query string, captures []string) (iterator.Iterator[syntaxapi.Result], error) {
	if s.queryFn != nil {
		return s.queryFn(uri, query, captures)
	}
	return iterator.FromSlice[syntaxapi.Result](nil), nil
}

func (s *stubParser) Highlight(workspaceapi.URI, string) (iterator.Iterator[textapi.Location], error) {
	return iterator.FromSlice[textapi.Location](nil), nil
}

func (s *stubParser) ResolveSymbol(context.Context, string, syntaxapi.Progress) (
	iterator.Iterator[syntaxapi.Match], error,
) {
	return iterator.FromSlice[syntaxapi.Match](nil), nil
}

func (s *stubParser) ListReferencedSymbols(context.Context) (iterator.Iterator[string], error) {
	return iterator.Empty[string](), nil
}

var _ syntaxapi.Parser = (*stubParser)(nil)

// --- helpers ---

func syntaxResult(path string, line, col int, text string) syntaxapi.Result {
	return syntaxapi.Result{
		File: func() workspaceapi.URI {
			u, _ := workspaceapi.ParseURI("file://" + path)
			return u
		}(),
		Text: text,
		From: term.Coordinates{X: col, Y: line},
	}
}

// --- tests ---

func TestSyntaxTools(t *testing.T) {
	parser := &stubParser{}
	tools := SyntaxTools(parser, localFS{}, dirURI("/workspace"), NewFileTracker())
	require.Len(t, tools, 4)

	expectedNames := map[string]bool{
		"list_symbols":      false,
		"list_file_symbols": false,
		"query_ast":         false,
		"query_file_ast":    false,
	}
	for _, tool := range tools {
		def := tool.Definition()
		assert.Equal(t, llmapi.ToolTypeFunction, def.Type)
		name := def.Function.Name
		_, ok := expectedNames[name]
		assert.True(t, ok, "unexpected tool name: %s", name)
		assert.NotEmpty(t, def.Function.Description)
		assert.NotNil(t, def.Function.Parameters)
		expectedNames[name] = true
	}
	for name, found := range expectedNames {
		assert.True(t, found, "tool %q not returned by SyntaxTools", name)
	}
}

func TestParseNodeTypes(t *testing.T) {
	tests := []struct {
		input   string
		want    syntaxapi.NodeCaptureName
		wantErr bool
	}{
		{"func", syntaxapi.NodeCaptureDefinitionFunc, false},
		{"method", syntaxapi.NodeCaptureDefinitionMethod, false},
		{"type", syntaxapi.NodeCaptureDefinitionType, false},
		{"var", syntaxapi.NodeCaptureDefinitionVar, false},
		{"scope", syntaxapi.NodeCaptureScope, false},
		{"namespace", syntaxapi.NodeCaptureDefinitionNamespace, false},
		{"reference", syntaxapi.NodeCaptureReference, false},
		{"func|method", syntaxapi.NodeCaptureDefinitionFunc | syntaxapi.NodeCaptureDefinitionMethod, false},
		{"func|type|var", syntaxapi.NodeCaptureDefinitionFunc | syntaxapi.NodeCaptureDefinitionType | syntaxapi.NodeCaptureDefinitionVar, false},
		{"FUNC", syntaxapi.NodeCaptureDefinitionFunc, false}, // case insensitive
		{"bogus", 0, true},
		{"func|bogus", 0, true},
		{"", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := parseNodeTypes(tt.input)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestListSymbols(t *testing.T) {
	root := "/workspace"

	t.Run("happy path", func(t *testing.T) {
		parser := &stubParser{
			searchNodeFn: func(n syntaxapi.NodeCaptureName) (iterator.Iterator[syntaxapi.Result], error) {
				assert.Equal(t, syntaxapi.NodeCaptureDefinitionFunc, n)
				return iterator.FromSlice([]syntaxapi.Result{
					syntaxResult("/workspace/main.go", 4, 0, "func main()"),
					syntaxResult("/workspace/handler.go", 19, 5, "func Handle()"),
				}), nil
			},
		}
		tool := &listSymbolsTool{parser: parser, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"node_types":"func"}`)

		assert.False(t, result.IsError)
		assert.Contains(t, result.Content, "main.go:5:func main()")
		assert.Contains(t, result.Content, "handler.go:20:func Handle()")
	})

	t.Run("no results", func(t *testing.T) {
		parser := &stubParser{
			searchNodeFn: func(n syntaxapi.NodeCaptureName) (iterator.Iterator[syntaxapi.Result], error) {
				return iterator.FromSlice[syntaxapi.Result](nil), nil
			},
		}
		tool := &listSymbolsTool{parser: parser, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"node_types":"func"}`)

		assert.False(t, result.IsError)
		assert.Contains(t, result.Content, "no results found")
	})

	t.Run("invalid node type", func(t *testing.T) {
		tool := &listSymbolsTool{parser: &stubParser{}, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"node_types":"invalid"}`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "unknown node type")
	})

	t.Run("parser error", func(t *testing.T) {
		parser := &stubParser{
			searchNodeFn: func(n syntaxapi.NodeCaptureName) (iterator.Iterator[syntaxapi.Result], error) {
				return nil, fmt.Errorf("parser offline")
			},
		}
		tool := &listSymbolsTool{parser: parser, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"node_types":"func"}`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "parser offline")
	})

	t.Run("a search that fails is no empty result", func(t *testing.T) {
		parser := &stubParser{
			searchNodeFn: func(syntaxapi.NodeCaptureName) (iterator.Iterator[syntaxapi.Result], error) {
				return iterator.Error[syntaxapi.Result](fmt.Errorf("no grammar for this language")), nil
			},
		}
		tool := &listSymbolsTool{parser: parser, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"node_types":"func"}`)

		assert.True(t, result.IsError, result.Content)
		assert.Contains(t, result.Content, "no grammar for this language")
		assert.NotContains(t, result.Content, "no results found")
	})

	t.Run("a search that fails part way keeps its results and says so", func(t *testing.T) {
		parser := &stubParser{
			searchNodeFn: func(syntaxapi.NodeCaptureName) (iterator.Iterator[syntaxapi.Result], error) {
				return iterator.Aggregate(
					iterator.FromSlice([]syntaxapi.Result{syntaxResult("/workspace/main.go", 4, 0, "func main()")}),
					iterator.Error[syntaxapi.Result](fmt.Errorf("index went away")),
				), nil
			},
		}
		tool := &listSymbolsTool{parser: parser, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"node_types":"func"}`)

		assert.False(t, result.IsError, result.Content)
		assert.Contains(t, result.Content, "main.go:5:func main()")
		assert.Contains(t, result.Content, "index went away")
		require.NotNil(t, result.Document)
		assert.Contains(t, result.Document.Partial, "index went away")
	})

	t.Run("invalid JSON", func(t *testing.T) {
		tool := &listSymbolsTool{parser: &stubParser{}, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `bad`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "invalid arguments")
	})

	t.Run("summary", func(t *testing.T) {
		tool := &listSymbolsTool{parser: &stubParser{}, cwd: dirURI(root)}
		assert.Equal(t, "func|method", tool.Summary(`{"node_types":"func|method"}`))
		assert.Equal(t, "", tool.Summary(`bad`))
	})
}

func TestListFileSymbols(t *testing.T) {
	root := "/workspace"

	t.Run("happy path", func(t *testing.T) {
		parser := &stubParser{
			queryNodeFn: func(uri workspaceapi.URI, n syntaxapi.NodeCaptureName) (iterator.Iterator[syntaxapi.Result], error) {
				assert.Equal(t, syntaxapi.NodeCaptureDefinitionFunc|syntaxapi.NodeCaptureDefinitionMethod, n)
				return iterator.FromSlice([]syntaxapi.Result{
					syntaxResult("/workspace/handler.go", 9, 0, "func Handle()"),
				}), nil
			},
		}
		tool := &listFileSymbolsTool{parser: parser, fs: localFS{}, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"file_path":"handler.go","node_types":"func|method"}`)

		assert.False(t, result.IsError)
		assert.Contains(t, result.Content, "handler.go:10:func Handle()")
	})

	t.Run("summary", func(t *testing.T) {
		tool := &listFileSymbolsTool{parser: &stubParser{}, fs: localFS{}, cwd: dirURI(root)}
		assert.Equal(t, "handler.go func", tool.Summary(`{"file_path":"handler.go","node_types":"func"}`))
	})
}

func TestQueryAST(t *testing.T) {
	root := "/workspace"

	t.Run("happy path", func(t *testing.T) {
		parser := &stubParser{
			searchFn: func(query string, captures []string, languages ...string) (iterator.Iterator[syntaxapi.Result], error) {
				assert.Equal(t, "(call_expression)", query)
				assert.Equal(t, []string{"call"}, captures)
				return iterator.FromSlice([]syntaxapi.Result{
					syntaxResult("/workspace/main.go", 9, 1, "fmt.Println()"),
				}), nil
			},
		}
		tool := &queryASTTool{parser: parser, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"query":"(call_expression)","captures":["call"]}`)

		assert.False(t, result.IsError)
		assert.Contains(t, result.Content, "main.go:10:fmt.Println()")
	})

	t.Run("no captures parameter", func(t *testing.T) {
		parser := &stubParser{
			searchFn: func(query string, captures []string, languages ...string) (iterator.Iterator[syntaxapi.Result], error) {
				assert.Nil(t, captures)
				return iterator.FromSlice[syntaxapi.Result](nil), nil
			},
		}
		tool := &queryASTTool{parser: parser, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"query":"(function_declaration)"}`)

		assert.False(t, result.IsError)
		assert.Contains(t, result.Content, "no results found")
	})

	t.Run("parser error", func(t *testing.T) {
		parser := &stubParser{
			searchFn: func(query string, captures []string, languages ...string) (iterator.Iterator[syntaxapi.Result], error) {
				return nil, fmt.Errorf("invalid query syntax")
			},
		}
		tool := &queryASTTool{parser: parser, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"query":"(bad"}`)

		assert.True(t, result.IsError)
		assert.Contains(t, result.Content, "invalid query syntax")
	})

	t.Run("summary truncation", func(t *testing.T) {
		tool := &queryASTTool{parser: &stubParser{}, cwd: dirURI(root)}
		short := `{"query":"(fn)"}`
		assert.Equal(t, "(fn)", tool.Summary(short))

		longQuery := `{"query":"` + string(make([]byte, 100)) + `"}`
		summary := tool.Summary(longQuery)
		assert.LessOrEqual(t, len(summary), 63)
	})
}

func TestQueryFileAST(t *testing.T) {
	root := "/workspace"

	t.Run("happy path", func(t *testing.T) {
		parser := &stubParser{
			queryFn: func(uri workspaceapi.URI, query string, captures []string) (iterator.Iterator[syntaxapi.Result], error) {
				assert.Equal(t, "(call_expression)", query)
				return iterator.FromSlice([]syntaxapi.Result{
					syntaxResult("/workspace/main.go", 2, 0, "os.Exit(1)"),
				}), nil
			},
		}
		tool := &queryFileASTTool{parser: parser, fs: localFS{}, cwd: dirURI(root)}
		result := tool.Execute(context.Background(), `{"file_path":"main.go","query":"(call_expression)"}`)

		assert.False(t, result.IsError)
		assert.Contains(t, result.Content, "main.go:3:os.Exit(1)")
	})

	t.Run("summary", func(t *testing.T) {
		tool := &queryFileASTTool{parser: &stubParser{}, fs: localFS{}, cwd: dirURI(root)}
		assert.Equal(t, "main.go", tool.Summary(`{"file_path":"main.go","query":"(fn)"}`))
	})
}

func TestCollectResults(t *testing.T) {
	t.Run("respects limit", func(t *testing.T) {
		items := make([]syntaxapi.Result, 10)
		for i := range items {
			items[i] = syntaxapi.Result{Text: fmt.Sprintf("item%d", i)}
		}
		it := iterator.FromSlice(items)
		results, truncated, err := collectResults(context.Background(), it, 3)

		require.NoError(t, err)
		assert.Len(t, results, 3)
		assert.True(t, truncated)
	})

	t.Run("under limit", func(t *testing.T) {
		items := []syntaxapi.Result{{Text: "a"}, {Text: "b"}}
		it := iterator.FromSlice(items)
		results, truncated, err := collectResults(context.Background(), it, 100)

		require.NoError(t, err)
		assert.Len(t, results, 2)
		assert.False(t, truncated)
	})

	t.Run("empty", func(t *testing.T) {
		it := iterator.FromSlice[syntaxapi.Result](nil)
		results, truncated, err := collectResults(context.Background(), it, 100)

		require.NoError(t, err)
		assert.Empty(t, results)
		assert.False(t, truncated)
	})

	t.Run("failed", func(t *testing.T) {
		results, truncated, err := collectResults(context.Background(),
			iterator.Error[syntaxapi.Result](fmt.Errorf("boom")), 100)

		require.ErrorContains(t, err, "boom")
		assert.Empty(t, results)
		assert.False(t, truncated)
	})
}

func TestSyntaxToolSummaries(t *testing.T) {
	parser := &stubParser{}
	fs := localFS{}
	root := "/workspace"

	tests := []struct {
		name     string
		tool     agent.Tool
		args     string
		expected string
	}{
		{"list_symbols", &listSymbolsTool{parser: parser, cwd: dirURI(root)}, `{"node_types":"func"}`, "func"},
		{"list_symbols invalid", &listSymbolsTool{parser: parser, cwd: dirURI(root)}, `bad`, ""},
		{"list_file_symbols", &listFileSymbolsTool{parser: parser, fs: fs, cwd: dirURI(root)}, `{"file_path":"a.go","node_types":"type"}`, "a.go type"},
		{"query_ast", &queryASTTool{parser: parser, cwd: dirURI(root)}, `{"query":"(fn)"}`, "(fn)"},
		{"query_file_ast", &queryFileASTTool{parser: parser, fs: fs, cwd: dirURI(root)}, `{"file_path":"a.go","query":"(fn)"}`, "a.go"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, tt.tool.Summary(tt.args))
		})
	}
}
