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

package dream

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// v4Tags are the categories of testdata/v4: the template's, plus
// python-idiom and git-workflow, which dream added.
var v4Tags = []categoryTag{
	{"GoIdiomMemory", "go-idiom"},
	{"PythonIdiomMemory", "python-idiom"},
	{"TestingPatternMemory", "testing-pattern"},
	{"ArchitectureMemory", "architecture"},
	{"DebugStrategyMemory", "debug-strategy"},
	{"APIDesignMemory", "api-design"},
	{"PerformanceMemory", "performance"},
	{"UserPreferenceMemory", "user-preference"},
	{"EpisodicMemory", "episodic"},
	{"BugFixMemory", "bug-fix"},
	{"RefactorMemory", "refactor"},
	{"DesignDecisionMemory", "design-decision"},
	{"GitWorkflowMemory", "git-workflow"},
}

func TestMigrateV5(t *testing.T) {
	t.Run("keeps the categories dream added, in their order", func(t *testing.T) {
		dir := copyFixture(t, "v4")

		require.NoError(t, migrateV5(newOSFileSystem(), dir))

		src := readTestFile(t, dir, "categories.go")
		assert.Equal(t, v4Tags, registrations(t, src))
		names, err := declaredNames(src)
		require.NoError(t, err)
		for _, kept := range []string{"GoIdiomMemory", "PythonIdiomMemory", "GitWorkflowMemory", "DesignDecisionMemory"} {
			assert.True(t, names[kept], "expected %s in categories.go", kept)
		}
		for _, moved := range []string{"Memory", "Dialogue", "Trigger", "EpisodicMemory", "Confidence", "Tentative", "Scope", "Supersedes"} {
			assert.False(t, names[moved], "expected %s to move to engine.go", moved)
		}
		assert.NotContains(t, string(src), "import", "context and time were only used by the contract types")
		assert.NoFileExists(t, filepath.Join(dir, "main.go"))
		assert.NoFileExists(t, filepath.Join(dir, "main_test.go"))
	})

	t.Run("an interface without a tag gets one from its marker method", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "categories.go", `package main

type GoIdiomMemory interface {
	Memory
	goIdiom()
}

// HTTPClientMemory captures HTTP client usage.
type HTTPClientMemory interface {
	Memory
	httpAPIClient()
}

// Ranked is not a category: its method is exported.
type Ranked interface {
	Rank() int
}
`)
		writeTestFile(t, dir, "main.go", `package main

func categories(m Memory) []string {
	var cats []string
	if _, ok := m.(GoIdiomMemory); ok {
		cats = append(cats, "go-idiom")
	}
	return cats
}
`)

		require.NoError(t, migrateV5(newOSFileSystem(), dir))

		src := readTestFile(t, dir, "categories.go")
		assert.Equal(t, []categoryTag{
			{"GoIdiomMemory", "go-idiom"},
			{"HTTPClientMemory", "http-api-client"},
		}, registrations(t, src))
		assert.Contains(t, string(src), "// HTTPClientMemory captures HTTP client usage.")
		assert.Contains(t, string(src), "type Ranked interface")
	})

	t.Run("keeps other declarations and the imports they use", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "categories.go", `package main

import (
	"strings"
	"time"
)

type Trigger struct {
	Since time.Time
}

// Severity grades how much a mistake cost.
type Severity int

const (
	Low Severity = iota
	High
)

func severityOf(s string) Severity {
	if strings.Contains(s, "!") {
		return High
	}
	return Low
}
`)

		require.NoError(t, migrateV5(newOSFileSystem(), dir))

		src := string(readTestFile(t, dir, "categories.go"))
		assert.Contains(t, src, "// Severity grades how much a mistake cost.\ntype Severity int")
		assert.Contains(t, src, "Low Severity = iota")
		assert.Contains(t, src, "func severityOf(s string) Severity")
		assert.Contains(t, src, `import (
	"strings"
)`)
		assert.NotContains(t, src, "type Trigger")
		assert.NotContains(t, src, `"time"`)
	})

	t.Run("an unparsable main.go leaves the tags to the marker methods", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "categories.go", "package main\n\ntype BugFixMemory interface {\n\tMemory\n\tbugFix()\n}\n")
		writeTestFile(t, dir, "main.go", "package main\n\nfunc categories(")

		require.NoError(t, migrateV5(newOSFileSystem(), dir))

		assert.Equal(t, []categoryTag{{"BugFixMemory", "bug-fix"}}, registrations(t, readTestFile(t, dir, "categories.go")))
	})

	t.Run("without categories.go only the engine files go", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "main.go", "package main\n")
		writeTestFile(t, dir, "main_test.go", "package main\n")

		require.NoError(t, migrateV5(newOSFileSystem(), dir))

		assert.NoFileExists(t, filepath.Join(dir, "categories.go"))
		assert.NoFileExists(t, filepath.Join(dir, "main.go"))
		assert.NoFileExists(t, filepath.Join(dir, "main_test.go"))
	})

	t.Run("an unparsable categories.go stops the upgrade", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "categories.go", "package main\n\ntype X interface {")
		writeTestFile(t, dir, "main.go", "package main\n")

		assert.Error(t, migrateV5(newOSFileSystem(), dir))
		assert.FileExists(t, filepath.Join(dir, "main.go"))
	})
}

func TestTemplateCategoriesMatchV4(t *testing.T) {
	src, err := templateFS.ReadFile("template/categories.go.tmpl")
	require.NoError(t, err)

	var want []categoryTag
	for _, tag := range v4Tags {
		if tag.Tag != "python-idiom" && tag.Tag != "git-workflow" {
			want = append(want, tag)
		}
	}
	assert.Equal(t, want, registrations(t, src))
}

// copyFixture copies testdata/<name>, whose files carry a .tmpl suffix
// like the templates, into a new directory.
func copyFixture(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	entries, err := os.ReadDir(filepath.Join("testdata", name))
	require.NoError(t, err)
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join("testdata", name, e.Name()))
		require.NoError(t, err)
		writeTestFile(t, dir, strings.TrimSuffix(e.Name(), ".tmpl"), string(data))
	}
	return dir
}

func writeTestFile(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
}

func readTestFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	require.NoError(t, err)
	return data
}

// registrations returns the RegisterCategory calls in src, in order.
func registrations(t *testing.T, src []byte) []categoryTag {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "", src, 0)
	require.NoError(t, err, string(src))
	var out []categoryTag
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if fn, ok := call.Fun.(*ast.Ident); !ok || fn.Name != "RegisterCategory" {
			return true
		}
		require.Len(t, call.Args, 2)
		tag, err := strconv.Unquote(call.Args[0].(*ast.BasicLit).Value)
		require.NoError(t, err)
		iface := call.Args[1].(*ast.IndexExpr).Index.(*ast.Ident).Name
		out = append(out, categoryTag{Interface: iface, Tag: tag})
		return true
	})
	return out
}
