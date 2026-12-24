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

package llmmemory

import (
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const semantic = `package main

import "context"

// TableDrivenTestPattern captures the knowledge that Go tests should use
// table-driven patterns with named sub-tests for clarity and coverage.
type TableDrivenTestPattern struct{}

func (TableDrivenTestPattern) ID() string { return "table-driven-test-pattern" }
func (TableDrivenTestPattern) Content() string {
	return "Go tests should use table-driven patterns with descriptive subtest " +
		"names. Use testify/assert for assertions."
}
func (TableDrivenTestPattern) testingPattern() {}
func (TableDrivenTestPattern) goIdiom()        {}
func (TableDrivenTestPattern) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchDialogue(ctx, "abc-123-table-driven")
}

func init() { Register(TableDrivenTestPattern{}) }
`

const episodic = `package main

import (
	"context"
	"time"
)

type IteratorCloseDeadlock struct{}

func (IteratorCloseDeadlock) ID() string {
	return "iterator-close-deadlock"
}
func (IteratorCloseDeadlock) Content() string {
	return "A deadlock was caused by not closing an iterator after use."
}
func (IteratorCloseDeadlock) bugFix() {}
func (IteratorCloseDeadlock) OccurredAt() time.Time {
	return time.Date(2026, 1, 15, 14, 30, 0, 0, time.UTC)
}
func (IteratorCloseDeadlock) TriggerOn() Trigger {
	return Trigger{Files: []string{"iterator.go"}}
}
func (IteratorCloseDeadlock) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchDialogue(ctx, "abc-123-iterator-deadlock")
}

func init() { Register(IteratorCloseDeadlock{}) }
`

const consolidated = `package main

import (
	"context"
	"time"
)

type AlwaysCloseIterators struct{}

func (AlwaysCloseIterators) ID() string      { return "always-close-iterators" }
func (AlwaysCloseIterators) Content() string { return ("Always defer Close() on iterators.") }
func (AlwaysCloseIterators) goIdiom()        {}
func (AlwaysCloseIterators) ConsolidatedFrom() []string {
	return []string{"iterator-close-deadlock", "stream-iterator-leak"}
}
func (AlwaysCloseIterators) Confidence() Confidence {
	if len(AlwaysCloseIterators{}.ConsolidatedFrom()) >= 3 {
		return Confirmed
	}
	return Tentative
}
func (AlwaysCloseIterators) Supersedes() []string {
	return []string{"iterator-close-deadlock", "stream-iterator-leak"}
}
func (AlwaysCloseIterators) OccurredAt() time.Time {
	return time.Date(2026, time.March, 2, 0, 0, 0, 0, time.UTC)
}
func (AlwaysCloseIterators) FetchConversation(ctx context.Context) (Dialogue, error) {
	id := "not-a-literal"
	return FetchDialogue(ctx, id)
}

func init() { Register(AlwaysCloseIterators{}) }
`

const pinned = `package main

import "context"

type CommitStyle struct{}

func (*CommitStyle) ID() string               { return "commit-style" }
func (*CommitStyle) Content() string          { return "Commit subjects start with an allowed verb." }
func (*CommitStyle) userPreference()          {}
func (*CommitStyle) Pinned() bool             { return true }
func (*CommitStyle) Confidence() Confidence   { return Certain }
func (*CommitStyle) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchClaudeDialogue(ctx, "claude-session-1")
}

func init() { Register(&CommitStyle{}) }
`

const pinnedValue = `package main

type CommitStyle struct{}

func (CommitStyle) ID() string             { return "commit-style" }
func (CommitStyle) Content() string        { return "Commit subjects start with an allowed verb." }
func (CommitStyle) Pinned() bool           { return true }
func (CommitStyle) Confidence() Confidence { return Certain }
func (CommitStyle) FetchConversation(ctx context.Context) (Dialogue, error) {
	return FetchClaudeDialogue(ctx, "claude-session-1")
}

func init() { Register(CommitStyle{}) }
`

const engine = `package main

var registry []Memory

func Register(m Memory) { registry = append(registry, m) }

func main() {}
`

const two = `package main

type A struct{}

func (A) ID() string      { return "a" }
func (A) Content() string { return "a" }

type B struct{}

func (B) ID() string      { return "b" }
func (B) Content() string { return "b" }

func init() {
	Register(A{})
	Register(B{})
}
`

const computed = `package main

import "fmt"

type C struct{}

func (C) ID() string      { return "c" }
func (C) Content() string { return fmt.Sprintf("%d", 3) }

func init() { Register(C{}) }
`

func TestParse(t *testing.T) {
	tests := []struct {
		name, file, src string
		want            Memory
		wantErr         error
	}{
		{
			name: "semantic", file: "table_driven_test_pattern.go", src: semantic,
			want: Memory{
				Type: "TableDrivenTestPattern", ID: "table-driven-test-pattern",
				Content: "Go tests should use table-driven patterns with descriptive subtest " +
					"names. Use testify/assert for assertions.",
				Categories: []string{"testing-pattern", "go-idiom"},
				Source:     "abc-123-table-driven",
			},
		},
		{
			name: "episodic", file: "iterator_close_deadlock.go", src: episodic,
			want: Memory{
				Type: "IteratorCloseDeadlock", ID: "iterator-close-deadlock",
				Content:    "A deadlock was caused by not closing an iterator after use.",
				Categories: []string{"bug-fix"},
				Source:     "abc-123-iterator-deadlock",
				TriggerOn:  Trigger{Files: []string{"iterator.go"}},
				OccurredAt: time.Date(2026, 1, 15, 14, 30, 0, 0, time.UTC),
			},
		},
		{
			name: "consolidated with computed confidence and source", file: "always_close_iterators.go", src: consolidated,
			want: Memory{
				Type: "AlwaysCloseIterators", ID: "always-close-iterators",
				Content:          "Always defer Close() on iterators.",
				Categories:       []string{"go-idiom"},
				Supersedes:       []string{"iterator-close-deadlock", "stream-iterator-leak"},
				ConsolidatedFrom: []string{"iterator-close-deadlock", "stream-iterator-leak"},
				OccurredAt:       time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC),
			},
		},
		{
			name: "pinned and certain, pointer receivers, Claude source", file: "commit_style.go", src: pinned,
			want: Memory{
				Type: "CommitStyle", ID: "commit-style", Content: "Commit subjects start with an allowed verb.",
				Categories: []string{"user-preference"}, Source: "claude-session-1", ClaudeSource: true,
				Confidence: "certain", Pinned: true,
			},
		},
		{name: "a test file", file: "commit_style_test.go", src: pinned, wantErr: ErrNotMemory},
		{name: "not Go", file: "go.mod", src: "module memory", wantErr: ErrNotMemory},
		{name: "the engine", file: "main.go", src: engine, wantErr: ErrNotMemory},
		{name: "two registrations", file: "two.go", src: two, wantErr: ErrNotMemory},
		{name: "computed content", file: "c.go", src: computed, wantErr: ErrNotMemory},
		{name: "syntax error", file: "bad.go", src: "package main\nfunc (", wantErr: ErrNotMemory},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.file, []byte(tc.src))
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParseMetadata(t *testing.T) {
	const base = `package main
type M struct{}
func (*M) ID() string { return "m" }
func (*M) Content() string { return "text" }
func (*M) bugFix() {}
func init() { Register(&M{}) }
`
	for _, tc := range []struct {
		name, methods string
		want          Memory
	}{
		{
			name: "static",
			methods: `func (*M) Scope() Scope { return (Scope{
	Languages: []string{"go", "py" + "thon"}, PathGlobs: []string{"src/*"},
	Workspaces: []string{"/work"}, Repos: []string{"repo"},
}) }
func (*M) TriggerOn() Trigger { return Trigger{Errors: []string{"EOF"}, Actions: []string{"read"}} }
func (*M) SurfaceBefore() []string { return []string{"open" + " file"} }
func (*M) DependsOn() []string { return []string{"a", "b"} }`,
			want: Memory{
				Scope:         Scope{Workspaces: []string{"/work"}, Repos: []string{"repo"}, Languages: []string{"go", "python"}, PathGlobs: []string{"src/*"}},
				TriggerOn:     Trigger{Errors: []string{"EOF"}, Actions: []string{"read"}},
				SurfaceBefore: []string{"open file"}, DependsOn: []string{"a", "b"},
			},
		},
		{
			name: "nil and empty",
			methods: `func (*M) Scope() Scope { return Scope{Languages: nil, Repos: []string{}} }
func (*M) TriggerOn() Trigger { return Trigger{} }
func (*M) SurfaceBefore() []string { return nil }
func (*M) DependsOn() []string { return []string{} }`,
		},
		{
			name: "dynamic",
			methods: `func (*M) Scope() Scope { s := Scope{}; return s }
func (*M) TriggerOn() Trigger { return triggers() }
func (*M) DependsOn() []string { return ids }`,
			want: Memory{ScopeUnknown: true},
		},
		{
			name: "partial literals do not leak prefixes",
			methods: `func (*M) Scope() Scope { return Scope{Repos: []string{"r"}, Languages: []string{"go", lang()}} }
func (*M) TriggerOn() Trigger { return Trigger{Files: []string{"a"}, Errors: errors()} }
func (*M) SurfaceBefore() []string { return []string{"build", activity} }
func (*M) ConsolidatedFrom() []string { return []string{"a", id()} }
func (*M) DependsOn() []string { return []string{"b"} }`,
			want: Memory{ScopeUnknown: true, DependsOn: []string{"b"}},
		},
		{
			name: "positional",
			methods: `func (*M) Scope() Scope { return Scope{nil, nil, []string{"go"}, nil} }
func (*M) TriggerOn() Trigger { return Trigger{nil, nil, []string{"build"}} }`,
			want: Memory{Scope: Scope{Languages: []string{"go"}}, TriggerOn: Trigger{Actions: []string{"build"}}},
		},
		{name: "mixed fields", methods: `func (*M) Scope() Scope { return Scope{Workspaces: nil, nil, nil, nil} }`, want: Memory{ScopeUnknown: true}},
		{name: "unknown constraint", methods: `func (*M) Scope() Scope { return Scope{Other: nil} }`, want: Memory{ScopeUnknown: true}},
		{name: "empty scope", methods: `func (*M) Scope() Scope { return Scope{} }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse("m.go", []byte(base+tc.methods))
			require.NoError(t, err)
			want := tc.want
			want.Type, want.ID, want.Content = "M", "m", "text"
			want.Categories = []string{"bug-fix"}
			assert.Equal(t, want, got)
		})
	}
}

func TestTagAndFile(t *testing.T) {
	assert.Equal(t, "testing-pattern", Tag("testingPattern"))
	assert.Equal(t, "bug-fix", Tag("bugFix"))
	assert.Equal(t, "architecture", Tag("architecture"))
	assert.Equal(t, "api-design", Tag("apiDesign"))
	assert.Equal(t, "http-api-client", Tag("httpAPIClient"))
	assert.Equal(t, "oauth2-flow", Tag("oauth2Flow"))
	assert.Equal(t, "commit_style.go", File("commit-style"))
}

func TestFind(t *testing.T) {
	fsys := fstest.MapFS{
		"table_driven_test_pattern.go": {Data: []byte(semantic)},
		"renamed.go":                   {Data: []byte(episodic)},
		"commit_style.go":              {Data: []byte(consolidated)},
		"main.go":                      {Data: []byte(engine)},
		"misnamed.go":                  {Data: []byte(pinnedValue)},
	}
	tests := []struct {
		id, wantFile string
	}{
		{"table-driven-test-pattern", "table_driven_test_pattern.go"},
		{"iterator-close-deadlock", "renamed.go"},
		{"commit-style", "misnamed.go"},
	}
	for _, tc := range tests {
		t.Run(tc.id, func(t *testing.T) {
			file, m, err := Find(fsys, tc.id)
			require.NoError(t, err)
			assert.Equal(t, tc.wantFile, file)
			assert.Equal(t, tc.id, m.ID)
		})
	}
	_, _, err := Find(fsys, "missing")
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
