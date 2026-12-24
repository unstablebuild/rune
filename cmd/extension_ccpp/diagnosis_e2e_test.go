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

//go:build e2e

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/extension/langext/langexttest"
)

// staleFixtures holds one project per stale-database scenario. The
// compile_commands.json a fixture carries stands for one generated
// before its build or sources changed.
const staleFixtures = "testdata/stale"

// newStaleEnv brings the extension up on the stale-database fixture
// named fixture with settings, answering every prompt with keys, and
// skips unless the tools it runs are installed; bearTool is the pinned
// Bear the ccpp package ships. A fixture's database was generated from
// its build files, so every other file is made older than it.
func newStaleEnv(
	t *testing.T, fixture string, keys []term.Event, settings map[string]any, tools ...string,
) (*e2eEnv, *fakePrompter) {
	t.Helper()
	inst := &langexttest.Installer{}
	for _, tool := range tools {
		if tool == bearTool {
			inst.Files = append(inst.Files, findPinnedBear(t))
			continue
		}
		requireTools(t, tool)
	}
	prompter := &fakePrompter{events: keys}
	env := newE2EEnvOn(t, filepath.Join(staleFixtures, fixture), settings, prompter, inst)
	past := time.Now().Add(-time.Hour)
	require.NoError(t, filepath.WalkDir(env.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == compileCommandsName {
			return err
		}
		return os.Chtimes(path, past, past)
	}))
	return env, prompter
}

// waitPrompt blocks until Rune asked n questions and returns the last.
func waitPrompt(t *testing.T, env *e2eEnv, prompter *fakePrompter, n int) string {
	t.Helper()
	require.Eventually(t, func() bool { return len(prompter.asked()) >= n }, e2eWait, e2eTick,
		"Rune asked %d questions, not %d; notifications: %v", len(prompter.asked()), n, env.notify.notifMessages())
	asked := prompter.asked()
	require.Len(t, asked, n)
	return asked[n-1]
}

// waitNotice blocks until Rune notified a message containing substr.
func waitNotice(t *testing.T, env *e2eEnv, substr string) {
	t.Helper()
	require.Eventually(t, func() bool { return env.notify.hasMessage(substr) }, e2eWait, e2eTick,
		"no notification contains %q; got %v", substr, env.notify.notifMessages())
}

// saveChecked saves file and blocks until the extension read its
// diagnostics for the save.
func saveChecked(t *testing.T, env *e2eEnv, file string) {
	t.Helper()
	reads := env.readsOf(file)
	before := reads()
	env.save(t, file)
	require.Eventually(t, func() bool { return reads() > before }, e2eWait, e2eTick,
		"the save of %s was never checked", file)
}

// requireQuiet requires that, for a while, Rune asks no more than
// prompts questions and notifies no more than notices messages.
func requireQuiet(t *testing.T, env *e2eEnv, prompter *fakePrompter, prompts, notices int) {
	t.Helper()
	quiet := assert.Never(t, func() bool {
		return len(prompter.asked()) > prompts || len(env.notify.notifMessages()) > notices
	}, time.Second, e2eTick)
	if !quiet {
		t.Logf("prompts: %v\nnotifications: %v", prompter.asked(), env.notify.notifMessages())
	}
}

func hasCode(prefix string) func(semanticapi.Diagnostic) bool {
	return func(d semanticapi.Diagnostic) bool { return strings.HasPrefix(d.Code, prefix) }
}

func TestE2E_CcppStaleDatabaseRegeneratedOnYes(t *testing.T) {
	tests := []struct {
		name     string
		settings map[string]any
	}{
		{name: "found by clangd"},
		{name: "pinned at the project root", settings: map[string]any{"compile_commands_dir": "."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, prompter := newStaleEnv(t, "include", key('y'), tt.settings, "make", bearTool)
			env.open(t, "src/main.c")

			asked := waitPrompt(t, env, prompter, 1)
			assert.Contains(t, asked,
				"The compile_commands.json of the Make project at the workspace root looks out of date.")
			assert.Contains(t, asked, "clangd cannot find `answer.h` in `src/main.c`, although the project has it.")
			assert.Contains(t, asked, "The flags it lists for the file miss the header's directory.")
			assert.Contains(t, asked, "Rune runs `make -nBw | bear parse-sh` in the project")
			t.Logf("clangd's diagnostic codes for src/main.c: %v", env.cb.codesFor(env.uris["src/main.c"]))

			waitNotice(t, env, "Wrote `compile_commands.json` with 1 compile command. clangd restarted.")
			env.waitClean(t, "src/main.c")
			assert.Contains(t, entryArgs(t, readEntries(t, filepath.Join(env.dir, compileCommandsName))[0]),
				"-I../include")

			notices := len(env.notify.notifMessages())
			saveChecked(t, env, "src/main.c")
			requireQuiet(t, env, prompter, 1, notices)
		})
	}
}

func TestE2E_CcppStaleDatabaseLeftAloneOnNo(t *testing.T) {
	for name, keys := range map[string][]term.Event{
		"no":      key('n'),
		"dismiss": {{Type: term.EventKey, Key: term.KeyEsc}},
	} {
		t.Run(name, func(t *testing.T) {
			env, prompter := newStaleEnv(t, "include", keys, nil, "make", bearTool)
			env.open(t, "src/main.c")
			waitPrompt(t, env, prompter, 1)

			// Another version of the database, as another tool writes
			// one, is not offered for either.
			db := filepath.Join(env.dir, compileCommandsName)
			now := time.Now()
			require.NoError(t, os.Chtimes(db, now, now))
			saveChecked(t, env, "src/main.c")
			requireQuiet(t, env, prompter, 1, 0)
			assert.NotContains(t, entryArgs(t, readEntries(t, db)[0]), "-I../include")
			assert.Len(t, env.servers(), 1, "clangd never restarted")
		})
	}
}

func TestE2E_CcppStaleDatabaseRegeneratedWithoutAskingWhenAuto(t *testing.T) {
	env, prompter := newStaleEnv(t, "include", nil, nil, "make", bearTool)
	_, err := runCcpp(t, env.repl, "compdb", "auto", "on")
	require.NoError(t, err)
	env.open(t, "src/main.c")

	waitNotice(t, env, "Wrote `compile_commands.json` with 1 compile command. clangd restarted.")
	env.waitClean(t, "src/main.c")
	assert.Empty(t, prompter.asked())
}

func TestE2E_CcppStaleDatabaseOlderThanTheBuild(t *testing.T) {
	env, prompter := newStaleEnv(t, "define", key('y'), nil, "make", bearTool)
	env.open(t, "main.c")

	// The build gains a define, and the code starts using it.
	makefile := "CFLAGS = -DANSWER=42\n\n" +
		"app: main.o lib.o\n\t$(CC) -o $@ main.o lib.o\n\n" +
		"main.o: main.c\n\t$(CC) $(CFLAGS) -c main.c -o main.o\n\n" +
		"lib.o: lib.c\n\t$(CC) -c lib.c -o lib.o\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.dir, "Makefile"), []byte(makefile), 0o644))
	env.edit(t, "main.c", "int lib(void);\n\nint main(void) { return lib() + ANSWER - 42; }\n")
	env.waitDiagnostic(t, "main.c", hasCode("undeclared_var_use"))
	env.save(t, "main.c")

	asked := waitPrompt(t, env, prompter, 1)
	assert.Contains(t, asked, "clangd reports unknown symbols in `main.c`.")
	assert.Contains(t, asked, "`Makefile` changed after the database was written.")
	assert.NotContains(t, asked, "cannot find")
	env.waitClean(t, "main.c")
	assert.Contains(t, entryArgs(t, readEntries(t, filepath.Join(env.dir, compileCommandsName))[0]), "-DANSWER=42")
}

func TestE2E_CcppStaleDatabaseMissingAFile(t *testing.T) {
	env, prompter := newStaleEnv(t, "unlisted", key('y'), nil, "make", bearTool)
	env.open(t, "tool/tool.c")

	asked := waitPrompt(t, env, prompter, 1)
	assert.Contains(t, asked, "clangd cannot find `tool.h` in `tool/tool.c`, although the project has it.")
	assert.Contains(t, asked, "clangd reports unknown symbols in `tool/tool.c`.")
	assert.Contains(t, asked, "The database does not list `tool/tool.c`, so clangd borrows another file's flags.")
	assert.NotContains(t, asked, "add it to the build first", "the Makefile already builds it")
	env.waitClean(t, "tool/tool.c")
	assert.Len(t, readEntries(t, filepath.Join(env.dir, compileCommandsName)), 2)
}

func TestE2E_CcppStaleCMakeDatabaseAfterTheBuildGainsAnIncludeDirectory(t *testing.T) {
	env, prompter := newStaleEnv(t, "cmake", key('y'), nil, "cmake")
	env.open(t, "src/main.c")
	assert.Contains(t, waitPrompt(t, env, prompter, 1), "has no compile_commands.json")
	waitNotice(t, env, "Wrote `build/compile_commands.json` with 1 compile command")

	// The build gains an include directory, and the code starts using it.
	cmakeLists := filepath.Join(env.dir, "CMakeLists.txt")
	data, err := os.ReadFile(cmakeLists)
	require.NoError(t, err)
	data = append(data, []byte("target_include_directories(app PRIVATE extra)\n")...)
	require.NoError(t, os.WriteFile(cmakeLists, data, 0o644))
	reads := env.readsOf("src/main.c")
	before := reads()
	env.edit(t, "src/main.c", "#include \"extra.h\"\n\nint main(void) { return EXTRA_ANSWER; }\n")
	env.waitDiagnostic(t, "src/main.c", hasCode("pp_file_not_found"))
	requireQuiet(t, env, prompter, 1, len(env.notify.notifMessages()))
	assert.Equal(t, before, reads(), "typing is never checked")

	env.save(t, "src/main.c")
	asked := waitPrompt(t, env, prompter, 2)
	assert.Contains(t, asked,
		"The compile_commands.json of the CMake project at the workspace root looks out of date.")
	assert.Contains(t, asked, "clangd cannot find `extra.h` in `src/main.c`, although the project has it.")
	assert.Contains(t, asked, "`CMakeLists.txt` changed after the database was written.")
	assert.Contains(t, asked, "Rune runs `cmake -S . -B build -DCMAKE_EXPORT_COMPILE_COMMANDS=ON` in the project")
	env.waitClean(t, "src/main.c")
}

func TestE2E_CcppStaleCMakeFileOutsideTheBuild(t *testing.T) {
	env, prompter := newStaleEnv(t, "cmake", key('n'), nil, "cmake")
	out, err := runCcpp(t, env.repl, "compdb", "generate")
	require.NoError(t, err)
	assert.Contains(t, out, "Wrote build/compile_commands.json with 1 compile command")
	notices := len(env.notify.notifMessages())
	env.open(t, "tools/gen.c")

	asked := waitPrompt(t, env, prompter, 1)
	assert.Contains(t, asked, "clangd cannot find `gen.h` in `tools/gen.c`, although the project has it.")
	assert.Contains(t, asked, "The database does not list `tools/gen.c`")
	assert.Contains(t, asked, "If the file is new, add it to the build first: the database lists only "+
		"the files the CMake build compiles.")

	// No leaves the project alone, whatever version of its database
	// clangd reads next.
	db := filepath.Join(env.dir, "build", compileCommandsName)
	now := time.Now()
	require.NoError(t, os.Chtimes(db, now, now))
	saveChecked(t, env, "tools/gen.c")
	requireQuiet(t, env, prompter, 1, notices)
	assert.Len(t, readEntries(t, db), 1)
}

func TestE2E_CcppStaleHeaderTheBuildGenerates(t *testing.T) {
	env, prompter := newStaleEnv(t, "generated", key('y'), nil)
	env.open(t, "main.c")

	waitNotice(t, env, "clangd cannot find `version.h`, which is nowhere in the project at the workspace "+
		"root: its build generates it, or a dependency that provides it is not installed. Build the "+
		"project; regenerating compile_commands.json will not find it.")
	requireQuiet(t, env, prompter, 0, 1)
}

func TestE2E_CcppStaleSystemHeaderOfACrossCompiler(t *testing.T) {
	env, prompter := newStaleEnv(t, "crosscompiler", key('y'), nil)
	env.open(t, "main.c")

	waitNotice(t, env, "clangd cannot find the system header `<board_sdk.h>`.")
	waitNotice(t, env, "set `extensions.ccpp.config.args: [\"--query-driver=arm-none-eabi-gcc\"]` "+
		"and run `ccpp restart`.")
	requireQuiet(t, env, prompter, 0, 1)
}

func TestE2E_CcppStaleDatabasePinnedElsewhere(t *testing.T) {
	tests := []struct {
		name     string
		settings map[string]any
		pin      bool
		how      string
	}{
		{name: "with ccpp compdb use", pin: true, how: "(set with `ccpp compdb use`)"},
		{name: "with compile_commands_dir", settings: map[string]any{"compile_commands_dir": "out"},
			how: "(extensions.ccpp.config.compile_commands_dir)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, prompter := newStaleEnv(t, "include", key('y'), tt.settings, "make", bearTool)
			out := filepath.Join(env.dir, "out")
			require.NoError(t, os.MkdirAll(out, 0o755))
			require.NoError(t, os.Rename(filepath.Join(env.dir, compileCommandsName), filepath.Join(out, compileCommandsName)))
			if tt.pin {
				msg, err := runCcpp(t, env.repl, "compdb", "use", "out")
				require.NoError(t, err)
				assert.Contains(t, msg, "Using out/compile_commands.json.")
			}
			env.open(t, "src/main.c")

			waitNotice(t, env, "clangd reads `out/compile_commands.json` "+tt.how+", but regenerating the "+
				"project would write `compile_commands.json`, so Rune leaves it alone.")
			requireQuiet(t, env, prompter, 0, 1)
			assert.NoFileExists(t, filepath.Join(env.dir, compileCommandsName))
		})
	}
}

func TestE2E_CcppStaleBazelDatabase(t *testing.T) {
	env, prompter := newStaleEnv(t, "bazel", key('y'), nil)
	env.open(t, "src/main.c")

	waitNotice(t, env, "The compile_commands.json clangd compiles `src/main.c` with looks out of date. "+
		"Bazel does not write one.")
	waitNotice(t, env, "bazel run @hedron_compile_commands//:refresh_all")
	requireQuiet(t, env, prompter, 0, 1)
}

func TestE2E_CcppStaleHeaderStillMissingAfterRegenerating(t *testing.T) {
	env, prompter := newStaleEnv(t, "missingdir", key('y'), nil, "make", bearTool)
	env.open(t, "src/main.c")
	waitPrompt(t, env, prompter, 1)
	waitNotice(t, env, "Wrote `compile_commands.json` with 1 compile command. clangd restarted.")
	// Errors right after regenerating may come from before clangd
	// restarted, so they are only judged once it caught up.
	time.Sleep(regenSettle + time.Second)

	const notice = "clangd still cannot find `answer.h` after Rune regenerated compile_commands.json for " +
		"the project at the workspace root, so its compile flags are not the problem"
	saveChecked(t, env, "src/main.c")
	waitNotice(t, env, notice)
	notices := len(env.notify.notifMessages())

	saveChecked(t, env, "src/main.c")
	requireQuiet(t, env, prompter, 1, notices)
}

func TestE2E_CcppStaleDatabaseOfferedOncePerVersion(t *testing.T) {
	env, prompter := newStaleEnv(t, "broken", key('y'), nil, "make", bearTool)
	env.open(t, "main.c")
	assert.Contains(t, waitPrompt(t, env, prompter, 1), "clangd cannot find `answer.h` in `main.c`")
	waitNotice(t, env, "Generating compile_commands.json for . failed")
	notices := len(env.notify.notifMessages())

	saveChecked(t, env, "main.c")
	requireQuiet(t, env, prompter, 1, notices)
}

func TestE2E_CcppStaleCodeErrorsAskNothing(t *testing.T) {
	env, prompter := newStaleEnv(t, "codeerror", key('y'), nil)
	env.open(t, "main.c", "include/answer.h")
	env.waitDiagnostic(t, "main.c", hasCode("undeclared_var_use"))
	env.waitDiagnostic(t, "include/answer.h", hasCode("unknown_typename"))
	t.Logf("clangd's diagnostic codes for main.c: %v", env.cb.codesFor(env.uris["main.c"]))

	saveChecked(t, env, "main.c")
	saveChecked(t, env, "include/answer.h")
	requireQuiet(t, env, prompter, 0, 0)
}

func TestE2E_CcppStaleFlagsFileLeftAlone(t *testing.T) {
	env, prompter := newStaleEnv(t, "flagsfile", key('y'), nil)
	env.open(t, "main.c")
	env.waitDiagnostic(t, "main.c", hasCode("pp_file_not_found"))

	saveChecked(t, env, "main.c")
	requireQuiet(t, env, prompter, 0, 0)
}

func TestE2E_CcppStaleWatchReadsOpensAndSavesNotEdits(t *testing.T) {
	env, prompter := newStaleEnv(t, "define", nil, nil)
	// lib.c brings clangd up, so every check of main.c finds it running.
	env.open(t, "lib.c", "main.c")
	reads := env.readsOf("main.c")

	// clangd reports nothing for the clean file, which a check cannot
	// tell from a file it has not analyzed yet, so an open is read again
	// after each retry, and no more.
	opened := 1 + len(diagnosisRetries)
	require.Eventually(t, func() bool { return reads() == opened }, e2eWait, e2eTick)
	assert.Never(t, func() bool { return reads() > opened }, time.Second, e2eTick)

	for range 3 {
		env.save(t, "main.c")
	}
	require.Eventually(t, func() bool { return reads() == opened+1 }, e2eWait, e2eTick)
	assert.Never(t, func() bool { return reads() > opened+1 }, diagnosisRetries[0]+time.Second,
		e2eTick, "saves in a row are read once, and a save is not read again")

	// Typing right after the file reopens cancels the retries of its open:
	// an edited buffer is only read once it is saved.
	saved := opened + 1
	env.open(t, "main.c")
	require.Eventually(t, func() bool { return reads() == saved+1 }, e2eWait, e2eTick)
	env.edit(t, "main.c", "int lib(void);\n\nint main(void) { return lib() + 1; }\n")
	assert.Never(t, func() bool { return reads() > saved+1 },
		diagnosisRetries[len(diagnosisRetries)-1]+time.Second, e2eTick, "typing is never read")
	saveChecked(t, env, "main.c")
	assert.Empty(t, prompter.asked())
}
