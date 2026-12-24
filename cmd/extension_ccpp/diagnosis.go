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
	"bufio"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/debug"
)

// findingKind is what a clangd error says about the compilation
// database it compiled a file with.
type findingKind int

const (
	// findingStale: the database lists the file, but not the flags it
	// now builds with.
	findingStale findingKind = iota + 1
	// findingUnlisted: the database does not list the file, so clangd
	// borrows another file's flags.
	findingUnlisted
	// findingNeedsBuild: a quoted header is nowhere in the project, so
	// the build generates it or a dependency is missing; regenerating
	// cannot help.
	findingNeedsBuild
	// findingSystemHeader: an angle-bracket header is nowhere in the
	// project, so clangd misses the compiler's system include paths.
	findingSystemHeader
)

// compdbFinding is one sign that the compilation database of a file is
// wrong.
type compdbFinding struct {
	kind findingKind
	// header is the header clangd did not find, "" for unknown symbols.
	header string
	// compiler is the compiler the database runs for the file, "" when
	// it lists none, for findingSystemHeader.
	compiler string
}

// key identifies the problem a finding about file reports, so the same
// problem is recognized after the database is regenerated.
func (f compdbFinding) key(file string) string {
	if f.header != "" {
		return "header:" + f.header
	}
	return "file:" + file
}

var fileNotFound = regexp.MustCompile(`'([^']+)' file not found`)

// unknownSymbolCodes are clangd's codes for errors a file compiled
// without its include paths or defines reports, besides the missing
// header that usually comes first.
var unknownSymbolCodes = []string{
	"undeclared_var_use",
	"undeclared_var_use_suggest",
	"unknown_typename",
	"unknown_typename_suggest",
	"-Wimplicit-function-declaration",
}

// headerSearchLimit caps the directory entries a header search visits,
// so a huge tree cannot stall the check.
const headerSearchLimit = 20000

// diagnose returns what clangd's errors in file, diags, say about the
// compilation database entries clangd compiled it with; buildNewer
// tells whether a build file changed after the database was written.
// Only clang's own errors count: warnings and clang-tidy say nothing
// about compile flags. An unknown symbol in a listed file is taken for
// a code error unless the build changed since.
func diagnose(
	fs workspaceapi.FileSystem, project string, entries []compdbEntry, buildNewer bool,
	file string, diags []semanticapi.Diagnostic,
) []compdbFinding {
	entry, listed := entryFor(entries, file)
	// clangd compiles a header with the flags of a source that shares its
	// name or includes it, so a database never lists a header itself.
	if isHeader(file) && len(entries) > 0 {
		listed = true
	}
	var lines []string
	lineAt := func(n uint32) string {
		if lines == nil {
			lines = readLines(fs, file)
		}
		if int(n) < len(lines) {
			return lines[n]
		}
		return ""
	}
	var out []compdbFinding
	add := func(f compdbFinding) {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	for _, d := range diags {
		if d.Severity != semanticapi.DiagnosticSeverityError || d.Source != "clang" {
			continue
		}
		switch {
		case d.Code == "pp_file_not_found":
			m := fileNotFound.FindStringSubmatch(d.Message)
			if m == nil {
				continue
			}
			header := m[1]
			found := headerInProject(fs, project, header)
			switch {
			case found && listed:
				add(compdbFinding{kind: findingStale, header: header})
			case found:
				add(compdbFinding{kind: findingUnlisted, header: header})
			case strings.Contains(lineAt(d.Range.Start.Line), "<"+header+">"):
				add(compdbFinding{kind: findingSystemHeader, header: header, compiler: entry.compiler()})
			default:
				add(compdbFinding{kind: findingNeedsBuild, header: header})
			}
		case slices.Contains(unknownSymbolCodes, d.Code):
			switch {
			case !listed:
				add(compdbFinding{kind: findingUnlisted})
			case buildNewer:
				add(compdbFinding{kind: findingStale})
			}
		}
	}
	return out
}

// entryFor returns the entry that compiles file and true, or else the
// first entry, whose compiler clangd borrows, and false.
func entryFor(entries []compdbEntry, file string) (compdbEntry, bool) {
	for _, e := range entries {
		if e.covers(file) {
			return e, true
		}
	}
	if len(entries) > 0 {
		return entries[0], false
	}
	return compdbEntry{}, false
}

func isHeader(file string) bool {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".h", ".hh", ".hpp", ".hxx", ".h++", ".inl", ".ipp", ".tpp":
		return true
	}
	return false
}

func readLines(fs workspaceapi.FileSystem, file string) []string {
	f, err := fs.OpenFile(file, os.O_RDONLY, 0)
	if err != nil {
		return []string{}
	}
	defer f.Close()
	lines := []string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines
}

// headerInProject reports whether a file at or below project ends with
// the path header names, as an include directory would resolve it. Hidden
// directories are skipped and the search gives up after
// headerSearchLimit entries.
func headerInProject(fs workspaceapi.FileSystem, project, header string) bool {
	want := filepath.Clean(header)
	for strings.HasPrefix(want, ".."+string(filepath.Separator)) {
		want = want[3:]
	}
	if want == "." || want == ".." || filepath.IsAbs(want) {
		return false
	}
	suffix := string(filepath.Separator) + want
	queue := []string{project}
	visited := 0
	for len(queue) > 0 && visited < headerSearchLimit {
		dir := queue[0]
		queue = queue[1:]
		entries, err := fs.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			visited++
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			if e.IsDir() {
				queue = append(queue, p)
			} else if strings.HasSuffix(p, suffix) {
				return true
			}
		}
	}
	return false
}

// staleReport is what a diagnosis of file found wrong with the
// compilation database clangd compiles it with.
type staleReport struct {
	project string
	file    string
	src     compdbSource
	// dbTime is the database's modification time, which tells its
	// versions apart.
	dbTime time.Time
	// newerBuildFile is a build file changed after the database was
	// written, "" when none was.
	newerBuildFile string
	findings       []compdbFinding
}

// diagnosisDelay is how long after a file opens or is saved its
// diagnostics are read: the editor's didOpen reaches clangd after the
// open event, and saves in a row coalesce.
const diagnosisDelay = time.Second

// diagnosisRetries are the waits before reading the diagnostics of a
// file that just opened again while it has none: the host does not
// await clangd's first analysis of a file, and clangd may still be
// starting.
var diagnosisRetries = []time.Duration{2 * time.Second, 4 * time.Second}

// diagnosisWatch reads clangd's diagnostics for each C or C++ file of
// the workspace once it opens or is saved, and hands the signs of a
// stale database to the offer. An edited buffer is never judged, so a
// half-typed #include is not taken for a stale database: an edit
// cancels the file's scheduled check, until the next save.
type diagnosisWatch struct {
	// baseCtx outlives the per-event context, which the editor cancels
	// as soon as Handle returns.
	baseCtx context.Context
	lsp     semanticapi.LSP
	fs      workspaceapi.FileSystem
	cfg     config.Config
	notify  browserapi.Notifications
	compdb  *compdbSetting
	state   *serverState
	offer   *compdbOffer
	wsDir   string
	delay   time.Duration
	retries []time.Duration

	mu      sync.Mutex
	pending map[string]*pendingDiagnosis
}

// pendingDiagnosis is a file's scheduled check.
type pendingDiagnosis struct {
	timer  *time.Timer
	opened bool
	cancel context.CancelFunc
}

func (p *pendingDiagnosis) stop() {
	p.timer.Stop()
	p.cancel()
}

var _ textapi.EventHandler = (*diagnosisWatch)(nil)

func (w *diagnosisWatch) Handle(_ context.Context, ev textapi.Event) bool {
	switch ev.Type {
	case textapi.EventTypeOpen, textapi.EventTypeFlush, textapi.EventTypeEdit:
	default:
		return false
	}
	if !isCcppFile(ev.URI) || !insideDir(w.wsDir, ev.URI.Path()) {
		return false
	}
	file, uri := ev.URI.Path(), ev.URI.String()
	opened := ev.Type == textapi.EventTypeOpen
	w.mu.Lock()
	defer w.mu.Unlock()
	if p, ok := w.pending[file]; ok {
		p.stop()
		delete(w.pending, file)
		opened = opened || p.opened
	}
	if ev.Type == textapi.EventTypeEdit {
		return false
	}
	ctx, cancel := context.WithCancel(w.baseCtx)
	p := &pendingDiagnosis{opened: opened, cancel: cancel}
	p.timer = time.AfterFunc(w.delay, func() {
		debug.CapturePanicReport(func() {
			w.run(ctx, file, uri, opened)
			w.mu.Lock()
			if w.pending[file] == p {
				delete(w.pending, file)
			}
			w.mu.Unlock()
			cancel()
		})
	})
	w.pending[file] = p
	return false
}

// run checks file, again after each retry while a file that just opened
// has no diagnostics yet, until ctx ends.
func (w *diagnosisWatch) run(ctx context.Context, file, uri string, opened bool) {
	waits := []time.Duration{0}
	if opened {
		waits = append(waits, w.retries...)
	}
	for _, wait := range waits {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		if w.check(ctx, file, uri) {
			return
		}
	}
}

// check reads clangd's diagnostics for file and judges them, reporting
// false when clangd is not running or has reported none. Diagnostics
// read after ctx ended, by an edit, are of a buffer not saved yet and
// are dropped.
func (w *diagnosisWatch) check(ctx context.Context, file, uri string) bool {
	if phase, _, _ := w.state.snapshot(); phase != "running" || ctx.Err() != nil {
		return false
	}
	report, err := w.lsp.Diagnostic(ctx, semanticapi.DocumentDiagnosticParams{
		TextDocument: semanticapi.TextDocumentIdentifier{URI: uri},
	})
	if ctx.Err() != nil {
		return true
	}
	if err != nil {
		slog.Debug("ccpp: read diagnostics", "file", file, "error", err)
		return false
	}
	if len(report.Items) == 0 {
		return false
	}
	// The question and the generation it starts outlive the next edit.
	w.judge(w.baseCtx, file, report.Items)
	return true
}

// judge diagnoses file's diagnostics against the compilation database
// clangd compiles it with. A missing database is the open offer's
// concern, and a compile_flags.txt is written by hand.
func (w *diagnosisWatch) judge(ctx context.Context, file string, diags []semanticapi.Diagnostic) {
	override, _, err := w.compdb.get(ctx)
	if err != nil {
		slog.Warn("ccpp: read compilation database override", "error", err)
		return
	}
	configured, _ := readCompileCommandsDir(w.cfg, w.notify)
	if configured != "" && !filepath.IsAbs(configured) {
		configured = filepath.Join(w.wsDir, configured)
	}
	src := compdbInEffect(w.fs, override, configured, file)
	if src.Kind == "none" || src.Kind == "compile_flags.txt" {
		return
	}
	db := filepath.Join(src.Path, compileCommandsName)
	info, err := w.fs.Stat(db)
	if err != nil || info == nil {
		return
	}
	entries, err := readCompdb(w.fs, db)
	if err != nil {
		slog.Debug("ccpp: read compilation database", "path", db, "error", err)
		return
	}
	project := projectDirOf(w.fs, w.wsDir, file)
	newer := ""
	if buildFile, mod := newestBuildFile(w.fs, project, file); mod.After(info.ModTime()) {
		newer = buildFile
	}
	findings := diagnose(w.fs, project, entries, newer != "", file, diags)
	if len(findings) == 0 {
		return
	}
	w.offer.considerStale(ctx, staleReport{
		project:        project,
		file:           file,
		src:            src,
		dbTime:         info.ModTime(),
		newerBuildFile: newer,
		findings:       findings,
	})
}
