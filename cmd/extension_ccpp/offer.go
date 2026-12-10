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
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/debug"
)

const (
	generateYesOpt    = "  Yes  "
	generateAlwaysOpt = "  Always  "
	generateNoOpt     = "  No  "
)

// regenSettle is how long after Rune regenerates a database it ignores
// clangd's errors, which may predate the restarted clangd's analysis.
const regenSettle = 10 * time.Second

// compdbOffer offers to generate the compilation database of a project
// when one of its C or C++ files opens without one. Generating runs the
// project's build scripts, so it never happens without consent: Yes
// generates once, Always also stops the asking for the workspace, and No
// or a dismissal leaves the project alone for the session.
//
// It also offers to regenerate a database clangd's errors show stale
// (see considerStale), with the same consent.
type compdbOffer struct {
	// baseCtx outlives the per-event context, which the editor cancels
	// as soon as Handle returns.
	baseCtx  context.Context
	fs       workspaceapi.FileSystem
	cfg      config.Config
	notify   browserapi.Notifications
	prompter browserapi.Prompter
	compdb   *compdbSetting
	gen      *compdbGenerator
	wsDir    string
	// regenSettle is how long after a regeneration clangd's errors are
	// ignored, since they may predate the restarted clangd's analysis.
	regenSettle time.Duration

	mu sync.Mutex
	// considered holds the projects already offered, or found not to
	// need an offer, this session.
	considered map[string]bool
	// staleOffered holds, per project, the modification time of the
	// database last offered for regeneration, so each version of a
	// database is asked about once.
	staleOffered map[string]time.Time
	// declined holds the projects whose regeneration the user declined
	// this session.
	declined map[string]bool
	// regenerated holds, per project, the last regeneration Rune ran.
	regenerated map[string]regeneration
	// settled holds, by project and finding key, the problems that
	// regenerating did not fix, which are not offered for again.
	settled map[string]bool
	// promptMu asks one question at a time when files of several
	// projects open at once.
	promptMu sync.Mutex
}

// regeneration is a regeneration of a stale database Rune ran.
type regeneration struct {
	// keys identify the findings it was run for.
	keys []string
	at   time.Time
}

var _ textapi.EventHandler = (*compdbOffer)(nil)

func (o *compdbOffer) Handle(_ context.Context, ev textapi.Event) bool {
	if ev.Type != textapi.EventTypeOpen || !isCcppFile(ev.URI) || !insideDir(o.wsDir, ev.URI.Path()) {
		return false
	}
	file := ev.URI.Path()
	go debug.CapturePanicReport(func() { o.consider(o.baseCtx, file) })
	return false
}

// consider offers to generate the database of file's project, or
// generates it right away when the user chose Always.
func (o *compdbOffer) consider(ctx context.Context, file string) {
	project := projectDirOf(o.fs, o.wsDir, file)
	if !o.claim(project) {
		return
	}
	plan, ok := o.planFor(ctx, project, file)
	if !ok {
		return
	}
	label := wsRel(o.wsDir, project)
	auto, err := o.compdb.autoGenerate(ctx)
	if err != nil {
		slog.Warn("ccpp: read compile_commands.json generation preference", "error", err)
	}
	if !auto {
		switch o.ask(ctx, generatePromptMessage(label, plan)) {
		case generateYesOpt:
		case generateAlwaysOpt:
			if err := o.compdb.setAutoGenerate(ctx, true); err != nil {
				_, _ = o.notify.Notify(browserapi.LevelWarn,
					"Could not remember to always generate %s: %v", compileCommandsName, err)
			}
		default:
			return
		}
	}
	o.generateAndReport(ctx, project, plan, label)
}

// generateAndReport generates the database of the project at dir, named
// label for the user, with plan and notifies the outcome, reporting
// whether a database was written.
func (o *compdbOffer) generateAndReport(ctx context.Context, project string, plan compdbPlan, label string) bool {
	res, err := o.gen.generate(ctx, project, plan, label)
	if err != nil {
		_, _ = o.notify.Notify(browserapi.LevelError,
			"Generating %s for %s failed: %v\n\nRun `ccpp compdb generate` to try again.",
			compileCommandsName, label, err)
		return false
	}
	level := browserapi.LevelInfo
	if res.entries == 0 {
		level = browserapi.LevelWarn
	}
	_, _ = o.notify.Notify(level, "%s", res.summary(func(p string) string { return wsRel(o.wsDir, p) }))
	return true
}

// claim reports whether project is considered for the first time this
// session.
func (o *compdbOffer) claim(project string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.considered[project] {
		return false
	}
	o.considered[project] = true
	return true
}

// planFor returns how to generate the database of project when file
// has none clangd would use, and false when there is nothing to offer:
// a database is in effect, the project already has one clangd does not
// find on its own (`ccpp compdb use` is the remedy), or Rune cannot
// generate one for its build system.
func (o *compdbOffer) planFor(ctx context.Context, project, file string) (compdbPlan, bool) {
	override, _, err := o.compdb.get(ctx)
	if err != nil {
		slog.Warn("ccpp: read compilation database override", "error", err)
		return compdbPlan{}, false
	}
	configured, _ := readCompileCommandsDir(o.cfg, o.notify)
	if compdbInEffect(o.fs, override, configured, file).Kind != "none" {
		return compdbPlan{}, false
	}
	if len(compdbCandidates(o.fs, project)) > 0 {
		return compdbPlan{}, false
	}
	return planCompdb(o.fs, project, projectMarkers(o.fs, project))
}

// ask asks message, a question whether to generate a database, and
// blocks until the user answers. A dismissal, a failed prompt or ctx
// ending answer "".
func (o *compdbOffer) ask(ctx context.Context, message string) string {
	o.promptMu.Lock()
	defer o.promptMu.Unlock()

	options := []string{generateYesOpt, generateAlwaysOpt, generateNoOpt}
	// Selecting an option and the dismissal that follows both answer, so
	// only the first is kept.
	ch := make(chan string, 1)
	answer := func(option string) {
		select {
		case ch <- option:
		default:
		}
	}
	_, err := o.prompter.Prompt(browserapi.PromptConfig{
		Message:  message,
		Options:  options,
		Bindings: []term.KeyComb{{Ch: 'y'}, {Ch: 'a'}, {Ch: 'n'}},
	}, handler.FuncPromptHandler(
		func(idx int, _ string) { answer(options[idx]) },
		func() error {
			answer("")
			return nil
		}))
	if err != nil {
		slog.Warn("ccpp: compile_commands.json prompt failed", "error", err)
		return ""
	}
	select {
	case a := <-ch:
		return a
	case <-ctx.Done():
		return ""
	}
}

func generatePromptMessage(label string, plan compdbPlan) string {
	return fmt.Sprintf("The %s project at %s has no %s, so clangd guesses each file's compile "+
		"flags and may not resolve its includes and macros.\n\n"+
		"Generate one now? Rune runs `%s` in the project, which runs its build scripts.\n\n"+
		"Always generates one without asking for every project of this workspace "+
		"(`ccpp compdb auto off` asks again); `ccpp compdb generate` generates one any time.",
		systemName(plan.system), projectWhere(label), compileCommandsName, plan)
}

// projectWhere names the project at label, relative to the workspace
// root, for a sentence.
func projectWhere(label string) string {
	if label == "." {
		return "the workspace root"
	}
	return "`" + label + "`"
}

// considerStale offers to regenerate the database clangd compiles a
// file with when its errors show the database stale, and explains the
// errors regenerating cannot fix. It asks once per version of a
// project's database, never again for a project the user declined this
// session, and stops offering for a problem that a regeneration it ran
// did not fix.
func (o *compdbOffer) considerStale(ctx context.Context, r staleReport) {
	label := wsRel(o.wsDir, r.project)
	var regen []compdbFinding
	for _, f := range r.findings {
		switch f.kind {
		case findingNeedsBuild:
			_, _ = o.notify.NotifyOnce(browserapi.LevelInfo,
				"clangd cannot find `%s`, which is nowhere in the project at %s: its build generates it, "+
					"or a dependency that provides it is not installed. Build the project; regenerating "+
					"%s will not find it.", f.header, projectWhere(label), compileCommandsName)
		case findingSystemHeader:
			_, _ = o.notify.NotifyOnce(browserapi.LevelWarn, "%s", systemHeaderMessage(f))
		default:
			regen = append(regen, f)
		}
	}
	if len(regen) == 0 {
		return
	}
	markers := projectMarkers(o.fs, r.project)
	plan, ok := planCompdb(o.fs, r.project, markers)
	if !ok {
		_, _ = o.notify.NotifyOnce(browserapi.LevelInfo, "The %s clangd compiles `%s` with looks out of date. %s",
			compileCommandsName, wsRel(o.wsDir, r.file), compdbHowTo(markers))
		return
	}
	if r.src.Kind == "override" || r.src.Kind == "config" {
		if out := filepath.Dir(filepath.Join(r.project, plan.output)); out != filepath.Clean(r.src.Path) {
			how := "set with `ccpp compdb use`"
			if r.src.Kind == "config" {
				how = "extensions.ccpp.config.compile_commands_dir"
			}
			_, _ = o.notify.NotifyOnce(browserapi.LevelInfo,
				"The %s clangd compiles `%s` with looks out of date. clangd reads `%s` (%s), but "+
					"regenerating the project would write `%s`, so Rune leaves it alone. Update `%s`, or "+
					"point clangd at the regenerated one; `ccpp status` shows the database in effect.",
				compileCommandsName, wsRel(o.wsDir, r.file),
				wsRel(o.wsDir, filepath.Join(r.src.Path, compileCommandsName)), how,
				wsRel(o.wsDir, filepath.Join(r.project, plan.output)),
				wsRel(o.wsDir, filepath.Join(r.src.Path, compileCommandsName)))
			return
		}
	}
	offer, persisted := o.claimStale(r, regen)
	for _, f := range persisted {
		_, _ = o.notify.NotifyOnce(browserapi.LevelInfo, "%s", persistedMessage(label, plan, f, wsRel(o.wsDir, r.file)))
	}
	if len(offer) == 0 {
		return
	}
	auto, err := o.compdb.autoGenerate(ctx)
	if err != nil {
		slog.Warn("ccpp: read compile_commands.json generation preference", "error", err)
	}
	if !auto {
		msg := stalePromptMessage(label, plan, r, offer, func(p string) string { return wsRel(o.wsDir, p) })
		switch o.ask(ctx, msg) {
		case generateYesOpt:
		case generateAlwaysOpt:
			if err := o.compdb.setAutoGenerate(ctx, true); err != nil {
				_, _ = o.notify.Notify(browserapi.LevelWarn,
					"Could not remember to always generate %s: %v", compileCommandsName, err)
			}
		default:
			o.mu.Lock()
			o.declined[r.project] = true
			o.mu.Unlock()
			return
		}
	}
	if !o.generateAndReport(ctx, r.project, plan, label) {
		return
	}
	keys := make([]string, 0, len(offer))
	for _, f := range offer {
		keys = append(keys, f.key(r.file))
	}
	o.mu.Lock()
	o.regenerated[r.project] = regeneration{keys: keys, at: time.Now()}
	o.mu.Unlock()
}

// claimStale splits findings, which would have r's database
// regenerated, into those to offer regenerating for and those a
// regeneration Rune ran already failed to fix, which are settled for the
// session. It offers nothing when this version of the database was
// offered already, the user declined regenerating the project, or Rune
// regenerated it too recently for clangd to have caught up.
func (o *compdbOffer) claimStale(r staleReport, findings []compdbFinding) (offer, persisted []compdbFinding) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.declined[r.project] {
		return nil, nil
	}
	if t, ok := o.staleOffered[r.project]; ok && t.Equal(r.dbTime) {
		return nil, nil
	}
	last, regenerated := o.regenerated[r.project]
	if regenerated && time.Since(last.at) < o.regenSettle {
		return nil, nil
	}
	for _, f := range findings {
		key := r.project + "\x00" + f.key(r.file)
		switch {
		case o.settled[key]:
		case regenerated && slices.Contains(last.keys, f.key(r.file)):
			o.settled[key] = true
			persisted = append(persisted, f)
		default:
			offer = append(offer, f)
		}
	}
	if len(offer) > 0 {
		o.staleOffered[r.project] = r.dbTime
	}
	return offer, persisted
}

func stalePromptMessage(
	label string, plan compdbPlan, r staleReport, findings []compdbFinding, rel func(string) string,
) string {
	file := rel(r.file)
	var headers []string
	unlisted, symbols := false, false
	for _, f := range findings {
		if f.header != "" {
			headers = append(headers, "`"+f.header+"`")
		} else {
			symbols = true
		}
		unlisted = unlisted || f.kind == findingUnlisted
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The %s of the %s project at %s looks out of date.",
		compileCommandsName, systemName(plan.system), projectWhere(label))
	if len(headers) > 0 {
		fmt.Fprintf(&b, " clangd cannot find %s in `%s`, although the project has it.",
			strings.Join(headers, ", "), file)
	}
	if symbols {
		fmt.Fprintf(&b, " clangd reports unknown symbols in `%s`.", file)
	}
	switch {
	case unlisted:
		fmt.Fprintf(&b, " The database does not list `%s`, so clangd borrows another file's flags.", file)
		if plan.system == systemCMake || plan.system == systemMeson {
			fmt.Fprintf(&b, " If the file is new, add it to the build first: the database lists only "+
				"the files the %s build compiles.", systemName(plan.system))
		}
	case r.newerBuildFile != "":
		fmt.Fprintf(&b, " `%s` changed after the database was written.", rel(r.newerBuildFile))
	default:
		b.WriteString(" The flags it lists for the file miss the header's directory.")
	}
	fmt.Fprintf(&b, "\n\nRegenerate it now? Rune runs `%s` in the project, which runs its build scripts.\n\n"+
		"Always regenerates it without asking for every project of this workspace "+
		"(`ccpp compdb auto off` asks again).", plan)
	return b.String()
}

// systemHeaderMessage explains a missing system header: clangd queries
// the include paths of the compilers it trusts only.
func systemHeaderMessage(f compdbFinding) string {
	driver := "<compiler>"
	if f.compiler != "" {
		driver = f.compiler
	}
	return fmt.Sprintf("clangd cannot find the system header `<%s>`. When the project builds with a cross "+
		"or custom compiler, let clangd ask it for its include paths: set "+
		"`extensions.ccpp.config.args: [\"--query-driver=%s\"]` and run `ccpp restart`.", f.header, driver)
}

// persistedMessage explains a finding about file that regenerating the
// database did not fix.
func persistedMessage(label string, plan compdbPlan, f compdbFinding, file string) string {
	if f.header != "" {
		return fmt.Sprintf("clangd still cannot find `%s` after Rune regenerated %s for the project at %s, "+
			"so its compile flags are not the problem: check the `#include` spelling, or that the build "+
			"adds the header's directory to the include path.", f.header, compileCommandsName, projectWhere(label))
	}
	return fmt.Sprintf("`%s` still has unknown symbols after Rune regenerated %s for the project at %s. "+
		"If the database does not list it, the %s build does not compile it: add it to the build so "+
		"clangd gets its flags.", file, compileCommandsName, projectWhere(label), systemName(plan.system))
}
