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

package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

const diagnosisMainC = `#include "util.h"
#include <sys_only.h>
#include "generated.h"
#include "secret.h"
#include "config.h"
int main(void) { return undeclared; }
`

// diagnosisFS is a Make project at /ws whose src/main.c includes a
// header of include/, one generated into build/ and one only a hidden
// directory has.
func diagnosisFS() *fakeFS {
	return newFakeFS().
		addFile("/ws/Makefile").
		addContent("/ws/src/main.c", []byte(diagnosisMainC)).
		addReadDir("/ws",
			fakeDirEntry{name: "src", dir: true}, fakeDirEntry{name: "include", dir: true},
			fakeDirEntry{name: "build", dir: true}, fakeDirEntry{name: ".git", dir: true},
			fakeDirEntry{name: "Makefile"}).
		addReadDir("/ws/src", fakeDirEntry{name: "main.c"}).
		addReadDir("/ws/include", fakeDirEntry{name: "util.h"}).
		addReadDir("/ws/build", fakeDirEntry{name: "gen", dir: true}).
		addReadDir("/ws/build/gen", fakeDirEntry{name: "config.h"}).
		addReadDir("/ws/.git", fakeDirEntry{name: "secret.h"})
}

func clangErr(code, msg string, line uint32) semanticapi.Diagnostic {
	return semanticapi.Diagnostic{
		Range:    semanticapi.Range{Start: semanticapi.Position{Line: line}, End: semanticapi.Position{Line: line}},
		Severity: semanticapi.DiagnosticSeverityError,
		Source:   "clang",
		Code:     code,
		Message:  msg,
	}
}

func TestDiagnose(t *testing.T) {
	listed := []compdbEntry{{Directory: "/ws/src", File: "main.c", Arguments: []string{"cc", "-c", "main.c"}}}
	other := []compdbEntry{{Directory: "/ws/src", File: "other.c", Command: "/usr/bin/gcc -c other.c"}}
	notFound := func(header string, line uint32) semanticapi.Diagnostic {
		return clangErr("pp_file_not_found", "'"+header+"' file not found", line)
	}
	undeclared := clangErr("undeclared_var_use", "use of undeclared identifier 'undeclared'", 5)

	tests := []struct {
		name       string
		file       string
		entries    []compdbEntry
		buildNewer bool
		diags      []semanticapi.Diagnostic
		want       []compdbFinding
	}{
		{
			name: "a header in the source tree of a listed file", entries: listed,
			diags: []semanticapi.Diagnostic{notFound("util.h", 0)},
			want:  []compdbFinding{{kind: findingStale, header: "util.h"}},
		},
		{
			name: "a header in the source tree of an unlisted file", entries: other,
			diags: []semanticapi.Diagnostic{notFound("util.h", 0)},
			want:  []compdbFinding{{kind: findingUnlisted, header: "util.h"}},
		},
		{
			name: "a header the build generated under build/", entries: listed,
			diags: []semanticapi.Diagnostic{notFound("config.h", 4)},
			want:  []compdbFinding{{kind: findingStale, header: "config.h"}},
		},
		{
			name: "an error in an included file names the header too", entries: listed,
			diags: []semanticapi.Diagnostic{clangErr("pp_file_not_found", "In included file: 'util.h' file not found", 0)},
			want:  []compdbFinding{{kind: findingStale, header: "util.h"}},
		},
		{
			name: "a missing angle header", entries: listed,
			diags: []semanticapi.Diagnostic{notFound("sys_only.h", 1)},
			want:  []compdbFinding{{kind: findingSystemHeader, header: "sys_only.h", compiler: "cc"}},
		},
		{
			name: "a missing angle header takes the compiler from a command line", entries: other,
			diags: []semanticapi.Diagnostic{notFound("sys_only.h", 1)},
			want:  []compdbFinding{{kind: findingSystemHeader, header: "sys_only.h", compiler: "/usr/bin/gcc"}},
		},
		{
			name: "a missing quoted header", entries: listed,
			diags: []semanticapi.Diagnostic{notFound("generated.h", 2)},
			want:  []compdbFinding{{kind: findingNeedsBuild, header: "generated.h"}},
		},
		{
			name: "a header only a hidden directory has", entries: listed,
			diags: []semanticapi.Diagnostic{notFound("secret.h", 3)},
			want:  []compdbFinding{{kind: findingNeedsBuild, header: "secret.h"}},
		},
		{
			name: "an unknown symbol in a listed file is a code error", entries: listed,
			diags: []semanticapi.Diagnostic{undeclared},
		},
		{
			name: "an unknown symbol in an unlisted file", entries: other,
			diags: []semanticapi.Diagnostic{undeclared, clangErr("unknown_typename", "unknown type name 'x_t'", 5)},
			want:  []compdbFinding{{kind: findingUnlisted}},
		},
		{
			name: "an unknown symbol in a listed file the build changed since", entries: listed, buildNewer: true,
			diags: []semanticapi.Diagnostic{clangErr("-Wimplicit-function-declaration", "call to undeclared function 'f'", 5)},
			want:  []compdbFinding{{kind: findingStale}},
		},
		{
			name: "a header borrows a source's flags", file: "/ws/include/util.h", entries: listed,
			diags: []semanticapi.Diagnostic{clangErr("unknown_typename_suggest", "unknown type name 'Fooo'", 0)},
		},
		{
			name: "clang-tidy and warnings say nothing about flags", entries: other,
			diags: []semanticapi.Diagnostic{
				{Severity: semanticapi.DiagnosticSeverityError, Source: "clang-tidy", Code: "undeclared_var_use"},
				{Severity: semanticapi.DiagnosticSeverityWarning, Source: "clang", Code: "pp_file_not_found",
					Message: "'util.h' file not found"},
			},
		},
		{
			name: "repeats collapse", entries: listed,
			diags: []semanticapi.Diagnostic{notFound("util.h", 0), notFound("util.h", 0)},
			want:  []compdbFinding{{kind: findingStale, header: "util.h"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := tt.file
			if file == "" {
				file = "/ws/src/main.c"
			}
			got := diagnose(diagnosisFS(), "/ws", tt.entries, tt.buildNewer, file, tt.diags)
			assert.Equal(t, tt.want, got)
		})
	}
}

// diagLSP answers Diagnostic with the items of the nth call, the last
// ones once they run out, and counts the calls.
type diagLSP struct {
	captureLSP
	diagMu  sync.Mutex
	answers [][]semanticapi.Diagnostic
	calls   int
}

func (l *diagLSP) Diagnostic(
	_ context.Context, _ semanticapi.DocumentDiagnosticParams,
) (semanticapi.DocumentDiagnosticReport, error) {
	l.diagMu.Lock()
	defer l.diagMu.Unlock()
	l.calls++
	report := semanticapi.DocumentDiagnosticReport{Kind: "full"}
	if len(l.answers) > 0 {
		report.Items = l.answers[min(l.calls, len(l.answers))-1]
	}
	return report, nil
}

func (l *diagLSP) callCount() int {
	l.diagMu.Lock()
	defer l.diagMu.Unlock()
	return l.calls
}

// newTestWatch is a watch over the diagnosis project, whose database
// lists main.c without util.h's directory, in front of a running clangd
// whose diagnostics answer each read in turn.
func newTestWatch(t *testing.T, answers ...[]semanticapi.Diagnostic) (*diagnosisWatch, *diagLSP, *testOffer) {
	t.Helper()
	fs := diagnosisFS().addContent("/ws/compile_commands.json",
		[]byte(`[{"directory":"/ws/src","file":"main.c","arguments":["cc","-c","main.c"]}]`))
	o := newTestOffer(t, fs, nil, key('n'))
	lsp := &diagLSP{answers: answers}
	state := &serverState{}
	state.running(clangdOptions{})
	w := &diagnosisWatch{
		baseCtx: context.Background(), lsp: lsp, fs: fs, notify: o.notify, compdb: o.compdb,
		state: state, offer: o.compdbOffer, wsDir: "/ws",
		delay: 10 * time.Millisecond, retries: []time.Duration{10 * time.Millisecond, 10 * time.Millisecond},
		pending: map[string]*pendingDiagnosis{},
	}
	return w, lsp, o
}

func fileEvent(t *testing.T, typ textapi.EventType, path string) textapi.Event {
	t.Helper()
	uri, err := workspaceapi.ParseURI("file://" + path)
	require.NoError(t, err)
	return textapi.Event{Type: typ, URI: uri}
}

var utilNotFound = []semanticapi.Diagnostic{clangErr("pp_file_not_found", "'util.h' file not found", 0)}

func TestDiagnosisWatchOffersOnOpen(t *testing.T) {
	w, _, o := newTestWatch(t, utilNotFound)
	assert.False(t, w.Handle(context.Background(), fileEvent(t, textapi.EventTypeOpen, "/ws/src/main.c")))
	require.Eventually(t, func() bool { return len(o.prompter.asked()) == 1 }, 5*time.Second, 5*time.Millisecond)
	asked := o.prompter.asked()[0]
	assert.Contains(t, asked, "The compile_commands.json of the Make project at the workspace root looks out of date.")
	assert.Contains(t, asked, "clangd cannot find `util.h` in `src/main.c`")
	assert.Contains(t, asked, "The flags it lists for the file miss the header's directory.")
}

func TestDiagnosisWatchRetriesAnOpenUntilClangdReports(t *testing.T) {
	w, lsp, o := newTestWatch(t, nil, nil, utilNotFound)
	w.Handle(context.Background(), fileEvent(t, textapi.EventTypeOpen, "/ws/src/main.c"))
	require.Eventually(t, func() bool { return len(o.prompter.asked()) == 1 }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, 3, lsp.callCount())
}

func TestDiagnosisWatchReadsASaveOnce(t *testing.T) {
	w, lsp, _ := newTestWatch(t)
	for range 3 {
		w.Handle(context.Background(), fileEvent(t, textapi.EventTypeFlush, "/ws/src/main.c"))
	}
	require.Eventually(t, func() bool { return lsp.callCount() == 1 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, lsp.callCount(), "saves in a row coalesce and a clean save is not retried")
}

func TestDiagnosisWatchEditCancelsAScheduledCheck(t *testing.T) {
	tests := []struct {
		name  string
		event textapi.EventType
		// reads is how many reads happen before the edit.
		reads int
	}{
		{name: "an open's retries", event: textapi.EventTypeOpen, reads: 1},
		{name: "a save not read yet", event: textapi.EventTypeFlush},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// clangd reports nothing at first, then the errors of the
			// half-typed buffer.
			w, lsp, o := newTestWatch(t, nil, utilNotFound)
			w.delay = 50 * time.Millisecond
			w.retries = []time.Duration{200 * time.Millisecond}
			w.Handle(context.Background(), fileEvent(t, tt.event, "/ws/src/main.c"))
			require.Eventually(t, func() bool { return lsp.callCount() == tt.reads }, 5*time.Second, 5*time.Millisecond)

			w.Handle(context.Background(), fileEvent(t, textapi.EventTypeEdit, "/ws/src/main.c"))
			time.Sleep(400 * time.Millisecond)
			assert.Equal(t, tt.reads, lsp.callCount(), "an edited buffer is never read")
			assert.Empty(t, o.prompter.asked())
		})
	}
}

func TestDiagnosisWatchIgnores(t *testing.T) {
	tests := []struct {
		name  string
		event textapi.EventType
		path  string
		setup func(w *diagnosisWatch)
	}{
		{name: "edits", event: textapi.EventTypeEdit, path: "/ws/src/main.c"},
		{name: "focus", event: textapi.EventTypeFocus, path: "/ws/src/main.c"},
		{name: "other languages", event: textapi.EventTypeOpen, path: "/ws/README.md"},
		{name: "files outside the workspace", event: textapi.EventTypeOpen, path: "/elsewhere/main.c"},
		{name: "a clangd that is not running", event: textapi.EventTypeFlush, path: "/ws/src/main.c",
			setup: func(w *diagnosisWatch) { w.state.starting() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, lsp, o := newTestWatch(t, utilNotFound)
			if tt.setup != nil {
				tt.setup(w)
			}
			assert.False(t, w.Handle(context.Background(), fileEvent(t, tt.event, tt.path)))
			time.Sleep(50 * time.Millisecond)
			assert.Zero(t, lsp.callCount())
			assert.Empty(t, o.prompter.asked())
		})
	}
}

func TestDiagnosisWatchLeavesFlagsFilesAndMissingDatabasesAlone(t *testing.T) {
	for name, prepare := range map[string]func(fs *fakeFS){
		"no database": func(*fakeFS) {},
		"a flags file": func(fs *fakeFS) {
			fs.addFile("/ws/compile_flags.txt")
		},
	} {
		t.Run(name, func(t *testing.T) {
			fs := diagnosisFS()
			prepare(fs)
			o := newTestOffer(t, fs, nil, key('n'))
			w, _, _ := newTestWatch(t, utilNotFound)
			w.fs, w.offer, w.compdb = fs, o.compdbOffer, o.compdb
			assert.True(t, w.check(context.Background(), "/ws/src/main.c", "file:///ws/src/main.c"))
			assert.Empty(t, o.prompter.asked())
			assert.Empty(t, o.notify.notifMessages())
		})
	}
}
