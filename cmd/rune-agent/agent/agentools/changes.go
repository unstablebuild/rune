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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/internal/agentenv"
)

const (
	// checkpointMaxFiles and checkpointMaxBytes bound what one checkpoint
	// records.
	checkpointMaxFiles = 2000
	checkpointMaxBytes = 64 << 20
	// changeMaxShift is how far a hunk may have moved and still apply.
	changeMaxShift = 200
	// maxChangedSymbols bounds the symbols changes names for one file.
	maxChangedSymbols = 20

	revertPreviewTitle = "revert preview of "
	revertedTitle      = "reverted "
	applyPreviewTitle  = "apply preview of "
	appliedTitle       = "applied "
)

// ChangeTools returns checkpoint, changes, revert_changes and
// apply_changes, which record files, show what changed in them, undo the
// agent's own changes and make those of a changeset, over the files of
// fs. tracker is the one the file tools share, so that a file they write
// must be read again before it is edited. lsp, which may be nil, names
// the symbols changes touch and hears of the files the others write.
func ChangeTools(
	fs workspaceapi.FileSystem, cwd workspaceapi.URI, lsp semanticapi.LSP, tracker *FileTracker,
) []agent.Tool {
	return []agent.Tool{
		&checkpointTool{fs: fs, cwd: cwd},
		&changesTool{fs: fs, cwd: cwd, lsp: lsp},
		&changesetTool{fs: fs, cwd: cwd, lsp: lsp, tracker: tracker, undo: true},
		&changesetTool{fs: fs, cwd: cwd, lsp: lsp, tracker: tracker},
	}
}

// agentEdit reports whether d records changes the agent made to files.
func agentEdit(d agentenv.Descriptor) bool {
	if d.Kind != agentenv.KindChangeset || d.Readable() != nil {
		return false
	}
	switch d.Origin.Tool {
	case "apply_patch", "format_file":
		return true
	case "revert_changes":
		return strings.HasPrefix(d.Title, revertedTitle)
	case "apply_changes":
		return strings.HasPrefix(d.Title, appliedTitle)
	}
	return false
}

// readOptional reads path, reporting whether it exists.
func readOptional(wfs workspaceapi.FileSystem, path string) ([]byte, bool, error) {
	data, err := readFile(wfs, path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func blobOrNil(env agent.Environment, hash string) ([]byte, error) {
	if hash == "" {
		return nil, nil
	}
	return env.Documents.Blob(env.Dialogue, hash)
}

// --- checkpoint ---

type checkpointTool struct {
	fs  workspaceapi.FileSystem
	cwd workspaceapi.URI
}

type checkpointArgs struct {
	Paths []string `json:"paths"`
}

func (t *checkpointTool) NeedsDeterministicOrder() bool { return true }

// ResultKind implements agent.ResultKinder.
func (t *checkpointTool) ResultKind() agentenv.Kind { return agentenv.KindCheckpoint }

func (t *checkpointTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "checkpoint",
			Description: "Record the content of files and directories now, as a checkpoint document, " +
				"so that changes can later tell what changed in them since, whoever changed them: " +
				"edits, commands, an editor or the user. It records content only; it does not commit, " +
				"stash or otherwise touch the files.",
			Parameters: objectSchema(map[string]any{
				"paths": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Files and directories to record, relative to the workspace or absolute.",
				},
			}),
		},
	}
}

func (t *checkpointTool) Summary(arguments string) string {
	var args checkpointArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	return strings.Join(args.Paths, ", ")
}

func (t *checkpointTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args checkpointArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return docError("invalid arguments: %v", err)
	}
	if len(args.Paths) == 0 {
		return docError("paths must name at least one file or directory")
	}
	env, errRes := documents(ctx)
	if errRes != nil {
		return *errRes
	}
	var files []agentenv.CheckpointFile
	var partial []string
	var total int64
	seen := make(map[string]bool)
	add := func(abs string) bool {
		rel := docPath(t.cwd, abs)
		if seen[rel] {
			return true
		}
		if len(files) == checkpointMaxFiles {
			partial = append(partial, fmt.Sprintf("only the first %d files were recorded", checkpointMaxFiles))
			return false
		}
		seen[rel] = true
		data, ok, err := readOptional(t.fs, abs)
		switch {
		case err != nil:
			partial = append(partial, fmt.Sprintf("%s could not be read: %v", rel, err))
		case !ok:
			files = append(files, agentenv.CheckpointFile{Path: rel, Missing: true})
		case total+int64(len(data)) > checkpointMaxBytes:
			partial = append(partial, fmt.Sprintf("%s was left out: the checkpoint holds at most %d MB",
				rel, checkpointMaxBytes>>20))
		default:
			h, err := env.Documents.PutBlob(env.Dialogue, data)
			if err != nil {
				partial = append(partial, fmt.Sprintf("%s could not be stored: %v", rel, err))
				return true
			}
			total += int64(len(data))
			files = append(files, agentenv.CheckpointFile{Path: rel, Blob: h, Bytes: int64(len(data))})
		}
		return true
	}
	for _, p := range args.Paths {
		abs := resolvePath(t.cwd, p)
		info, err := t.fs.Stat(abs)
		if err != nil || !info.IsDir() {
			if !add(abs) {
				break
			}
			continue
		}
		if !t.walk(abs, add) {
			break
		}
	}
	missing := 0
	doc := &agentenv.Document{Kind: agentenv.KindCheckpoint, Title: strings.Join(args.Paths, ", ")}
	var b strings.Builder
	for _, f := range files {
		doc.Items = append(doc.Items, f)
		if f.Blob != "" {
			doc.Blobs = append(doc.Blobs, f.Blob)
		}
		if f.Missing {
			missing++
			fmt.Fprintf(&b, "%s (does not exist)\n", f.Path)
		} else {
			fmt.Fprintf(&b, "%s (%d bytes)\n", f.Path, f.Bytes)
		}
	}
	doc.Partial = agentenv.JoinReasons(partial...)
	if doc.Partial != "" {
		fmt.Fprintf(&b, "[partial: %s]\n", doc.Partial)
	}
	head := fmt.Sprintf("Recorded %s, %d of them missing. changes(since=<this document's id>) "+
		"shows what changed in them since.\n", plural(len(files), "file"), missing)
	doc.Text = head + b.String()
	return agent.ToolResult{Content: doc.Text, Document: doc, ContentLine: 1}
}

// walk calls add for the files under dir, skipping the directories
// searches skip, until add returns false.
func (t *checkpointTool) walk(dir string, add func(string) bool) bool {
	entries, err := t.fs.ReadDir(dir)
	if err != nil {
		return true
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if skipDirs[e.Name()] {
				continue
			}
			if !t.walk(p, add) {
				return false
			}
			continue
		}
		if !add(p) {
			return false
		}
	}
	return true
}

// --- changes ---

type changesTool struct {
	fs  workspaceapi.FileSystem
	cwd workspaceapi.URI
	lsp semanticapi.LSP
}

type changesArgs struct {
	Since *string  `json:"since"`
	Paths []string `json:"paths"`
}

func (t *changesTool) NeedsDeterministicOrder() bool { return true }

// ResultKind implements agent.ResultKinder.
func (t *changesTool) ResultKind() agentenv.Kind { return agentenv.KindChangeset }

func (t *changesTool) Definition() llmapi.Tool {
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name: "changes",
			Description: "Show what changed in files: the changes this conversation's edits made " +
				"(apply_patch, format_file, revert_changes, apply_changes), each file from before its " +
				"first edit to after its last, and, apart from them, changes nobody recorded, found by " +
				"comparing a file with what the edits left or with a checkpoint: a command, an editor " +
				"or the user may have made those. Only the files the edits touched and those of the " +
				"checkpoint are compared. Where a language server outlines a file, a change names the " +
				"symbols holding the lines it added. The result is a changeset document, which " +
				"revert_changes and apply_changes take.",
			Parameters: objectSchema(map[string]any{
				"since": nullableString("A checkpoint document's id: show the changes since it, " +
					"in its files too. Defaults to every edit of this conversation."),
				"paths": map[string]any{
					"type":        []string{"array", "null"},
					"items":       map[string]any{"type": "string"},
					"description": "Only these files. Defaults to all.",
				},
			}),
		},
	}
}

func (t *changesTool) Summary(arguments string) string {
	var args changesArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	return strings.TrimSpace(deref(args.Since) + " " + strings.Join(args.Paths, ", "))
}

func (t *changesTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args changesArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return docError("invalid arguments: %v", err)
	}
	env, errRes := documents(ctx)
	if errRes != nil {
		return *errRes
	}
	all, err := env.Documents.List(env.Dialogue)
	if err != nil {
		return docError("%v", err)
	}
	since := 0
	var checkpoint []agentenv.CheckpointFile
	if id := strings.TrimSpace(deref(args.Since)); id != "" {
		d, err := env.Documents.Get(env.Dialogue, id)
		if err != nil {
			return describeError(env, id, err)
		}
		if d.Kind != agentenv.KindCheckpoint {
			return docError("%s is a %s document, not a checkpoint", d.ID, d.Kind)
		}
		since, _ = agentenv.ParseDocumentID(d.ID)
		raw, err := env.Documents.ReadItems(env.Dialogue, d.ID, 0, 0)
		if err != nil {
			return describeError(env, d.ID, err)
		}
		for _, r := range raw {
			var f agentenv.CheckpointFile
			if json.Unmarshal(r, &f) == nil {
				checkpoint = append(checkpoint, f)
			}
		}
	}
	want := func(path string) bool {
		if len(args.Paths) == 0 {
			return true
		}
		return slices.ContainsFunc(args.Paths, func(p string) bool { return docPath(t.cwd, p) == path })
	}

	var sets [][]agentenv.FileChange
	var setIDs []string
	for _, d := range all {
		if n, _ := agentenv.ParseDocumentID(d.ID); n <= since || !agentEdit(d) {
			continue
		}
		cs, err := agentenv.Changes(env.Documents, env.Dialogue, d.ID)
		if err != nil {
			continue
		}
		sets = append(sets, cs)
		setIDs = append(setIDs, d.ID)
	}
	var changes []agentenv.FileChange
	covered := make(map[string]bool)
	recorded := make(map[string]agentenv.CheckpointFile, len(checkpoint))
	for _, f := range checkpoint {
		recorded[f.Path] = f
	}
	var unreadable []string
	for _, net := range agentenv.Compose(sets, setIDs) {
		covered[net.Origin], covered[net.Path] = true, true
		if !want(net.Path) && !want(net.Origin) {
			continue
		}
		// What the file was before someone changed it to what the edits
		// first found: what earlier edits left, or the checkpoint has.
		prior, interrupted := net.Prior, net.Interrupted
		if f, ok := recorded[net.Origin]; ok && !interrupted {
			prior, interrupted = f.Blob, f.Blob != net.Before
		}
		before, err1 := blobOrNil(env, net.Before)
		after, err2 := blobOrNil(env, net.After)
		priorData, err3 := blobOrNil(env, prior)
		if err := errors.Join(err1, err2, err3); err != nil {
			unreadable = append(unreadable, fmt.Sprintf("%s: %v", net.Path, err))
			continue
		}
		if interrupted {
			if c, ok := unrecorded(env, net.Origin, priorData, prior != "", before, net.Before != ""); ok {
				changes = append(changes, c)
			}
		}
		moveTo := ""
		if net.Path != net.Origin {
			moveTo = net.Path
		}
		if net.Before != net.After || moveTo != "" {
			c, err := agentenv.NewFileChange(env.Documents, env.Dialogue, net.Origin, moveTo, before, after, agentenv.ByAgent)
			if err == nil {
				changes = append(changes, c)
			}
		}
		if !net.Superseded {
			if c, ok := t.drift(env, net.Path, after, net.After != ""); ok {
				changes = append(changes, c)
			}
		}
	}
	for _, f := range checkpoint {
		if covered[f.Path] || !want(f.Path) {
			continue
		}
		data, err := blobOrNil(env, f.Blob)
		if err != nil {
			unreadable = append(unreadable, fmt.Sprintf("%s: %v", f.Path, err))
			continue
		}
		if c, ok := t.drift(env, f.Path, data, !f.Missing); ok {
			changes = append(changes, c)
		}
	}

	scope := "the files this conversation's edits touched"
	if since > 0 {
		scope = fmt.Sprintf("the files edited since %s and the %s it recorded",
			agentenv.DocumentID(since), plural(len(checkpoint), "file"))
	}
	if t.lsp != nil {
		o := newOutlines(t.lsp)
		for i := range changes {
			changes[i].Symbols = t.changedSymbols(ctx, o, changes[i])
		}
	}
	doc := agentenv.ChangesetDocument("changes in "+scope, changes)
	doc.Partial = agentenv.JoinReasons(
		"only "+scope+" were compared; a command may have changed others",
		strings.Join(unreadable, "; "))
	var head strings.Builder
	if len(changes) == 0 {
		fmt.Fprintf(&head, "No changes in %s.\n", scope)
	}
	for _, c := range changes {
		fmt.Fprintf(&head, "%s: %s by %s, +%d -%d", c.Target(), c.Op, c.Attribution, c.Added, c.Removed)
		if len(c.Symbols) > 0 {
			fmt.Fprintf(&head, " in %s", strings.Join(c.Symbols, ", "))
		}
		head.WriteByte('\n')
	}
	fmt.Fprintf(&head, "[compared %s; a command may have changed others]\n", scope)
	for _, u := range unreadable {
		fmt.Fprintf(&head, "[not compared: %s]\n", u)
	}
	doc.Text = head.String() + doc.Text
	return agent.ToolResult{Content: doc.Text, Document: &doc, ContentLine: 1}
}

// changedSymbols names the symbols of c's file that hold the lines c
// added, as o outlines the file. It names none unless the file is as c
// left it, since the outline would place the lines elsewhere.
func (t *changesTool) changedSymbols(ctx context.Context, o *outlines, c agentenv.FileChange) []string {
	if c.After == "" {
		return nil
	}
	path := resolvePath(t.cwd, c.Target())
	cur, err := readFile(t.fs, path)
	if err != nil || agentenv.HashOf(cur) != c.After {
		return nil
	}
	uri, err := t.fs.URI(path)
	if err != nil {
		return nil
	}
	var names []string
	for _, h := range c.Hunks {
		line := h.NewStart
		for _, l := range h.Lines {
			if l[0] == '-' {
				continue
			}
			if l[0] == '+' {
				name, ok := o.enclosingLine(ctx, uri.String(), uint32(max(line-1, 0)))
				if ok && !slices.Contains(names, name) {
					if len(names) == maxChangedSymbols {
						return append(names, "…")
					}
					names = append(names, name)
				}
			}
			line++
		}
	}
	return names
}

// drift is the change nobody recorded from recorded, the content path
// had last as the agent knows it, to what it has now. existed says
// whether path existed then.
func (t *changesTool) drift(env agent.Environment, path string, recorded []byte, existed bool) (agentenv.FileChange, bool) {
	cur, exists, err := readOptional(t.fs, resolvePath(t.cwd, path))
	if err != nil {
		return agentenv.FileChange{}, false
	}
	return unrecorded(env, path, recorded, existed, cur, exists)
}

// unrecorded is the change nobody recorded of path from one version to
// another, where existed and exists say whether the file existed in each.
// There is none when they are the same.
func unrecorded(env agent.Environment, path string, from []byte, existed bool, to []byte, exists bool) (agentenv.FileChange, bool) {
	if exists == existed && (!exists || agentenv.HashOf(to) == agentenv.HashOf(from)) {
		return agentenv.FileChange{}, false
	}
	var before, after []byte
	if existed {
		before = from
		if before == nil {
			before = []byte{}
		}
	}
	if exists {
		after = to
		if after == nil {
			after = []byte{}
		}
	}
	c, err := agentenv.NewFileChange(env.Documents, env.Dialogue, path, "", before, after, agentenv.Unattributed)
	return c, err == nil
}

// --- revert_changes and apply_changes ---

// changesetTool previews, then makes, the changes of a changeset
// document: revert_changes, which undoes the agent's own, when undo is
// set, and apply_changes otherwise.
type changesetTool struct {
	fs      workspaceapi.FileSystem
	cwd     workspaceapi.URI
	lsp     semanticapi.LSP
	tracker *FileTracker
	undo    bool
}

type changesetArgs struct {
	Changes *string  `json:"changes"`
	Paths   []string `json:"paths"`
	Hunks   []int    `json:"hunks"`
	Apply   *string  `json:"apply"`
}

func (t *changesetTool) name() string {
	if t.undo {
		return "revert_changes"
	}
	return "apply_changes"
}

// titles returns how the titles of the tool's previews and of its
// records of what it made start.
func (t *changesetTool) titles() (preview, made string) {
	if t.undo {
		return revertPreviewTitle, revertedTitle
	}
	return applyPreviewTitle, appliedTitle
}

func (t *changesetTool) NeedsDeterministicOrder() bool { return true }

// ResultKind implements agent.ResultKinder.
func (t *changesetTool) ResultKind() agentenv.Kind { return agentenv.KindChangeset }

func (t *changesetTool) Definition() llmapi.Tool {
	description := "Undo the agent's own changes of a changeset document, as changes or " +
		"apply_patch made it, in two steps. First pass changes (and optionally paths, and hunks " +
		"to undo only those of one file, numbered from 1 in the order the file's diff shows " +
		"them): the result previews the files as the revert would leave them, without touching " +
		"them. A hunk changed since, by anyone, is not undone and is reported as a conflict. " +
		"Then pass apply with the preview's document id to make it: a file that changed since " +
		"the preview is left alone. Changes nobody recorded are never undone."
	verb := "undo"
	if !t.undo {
		description = "Make the changes of a changeset document to the files, such as changes " +
			"revert_changes undid or a changeset another agent shared, in two steps. First pass " +
			"changes (and optionally paths, and hunks to make only those of one file, numbered from " +
			"1 in the order the file's diff shows them): the result previews the files as the " +
			"changes would leave them, without touching them. A hunk whose lines changed since, or " +
			"that is made already, does not apply and is reported as a conflict. Then pass apply " +
			"with the preview's document id to make it: a file that changed since the preview is " +
			"left alone."
		verb = "make"
	}
	return llmapi.Tool{
		Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionDefinition{
			Name:        t.name(),
			Description: description,
			Parameters: objectSchema(map[string]any{
				"changes": nullableString("The changeset document to " + verb + ", such as d12."),
				"paths": map[string]any{
					"type":        []string{"array", "null"},
					"items":       map[string]any{"type": "string"},
					"description": "Only " + verb + " the changes of these files. Defaults to all.",
				},
				"hunks": map[string]any{
					"type":        []string{"array", "null"},
					"items":       map[string]any{"type": "integer"},
					"description": "Only " + verb + " these hunks, numbered from 1, of the one file paths names.",
				},
				"apply": nullableString("The id of a preview this tool returned, to make what it shows."),
			}),
		},
	}
}

func (t *changesetTool) Summary(arguments string) string {
	var args changesetArgs
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	if a := deref(args.Apply); a != "" {
		return "apply " + a
	}
	return strings.TrimSpace(deref(args.Changes) + " " + strings.Join(args.Paths, ", "))
}

func (t *changesetTool) Execute(ctx context.Context, arguments string) agent.ToolResult {
	var args changesetArgs
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return docError("invalid arguments: %v", err)
	}
	env, errRes := documents(ctx)
	if errRes != nil {
		return *errRes
	}
	if id := strings.TrimSpace(deref(args.Apply)); id != "" {
		return t.makePreview(ctx, env, id)
	}
	id := strings.TrimSpace(deref(args.Changes))
	if id == "" {
		return docError("pass changes to preview what %s would do, or apply to make a preview", t.name())
	}
	if len(args.Hunks) > 0 && len(args.Paths) != 1 {
		return docError("hunks select hunks of one file: name it in paths")
	}
	source, err := agentenv.Changes(env.Documents, env.Dialogue, id)
	if err != nil {
		return describeError(env, id, err)
	}
	want := func(c agentenv.FileChange) bool {
		if len(args.Paths) == 0 {
			return true
		}
		return slices.ContainsFunc(args.Paths, func(p string) bool {
			p = docPath(t.cwd, p)
			return p == c.Path || p == c.Target()
		})
	}
	var preview []agentenv.FileChange
	var notes []string
	if t.undo {
		// Newest first, so that undoing the older of two changes to a
		// file starts from what undoing the newer leaves.
		slices.Reverse(source)
	}
	files := &plannedFiles{fs: t.fs, cwd: t.cwd, files: make(map[string]plannedFile)}
	for _, c := range source {
		if !want(c) {
			continue
		}
		if t.undo && c.Attribution != agentenv.ByAgent {
			notes = append(notes, fmt.Sprintf("%s: not the agent's change, so it is not undone", c.Target()))
			continue
		}
		if c.Error != "" {
			continue
		}
		planner := t.planApply
		if t.undo {
			planner = t.planUndo
		}
		p, note := planner(env, files, c, args.Hunks)
		if p != nil {
			if err := files.plan(env, *p); err != nil {
				p, note = nil, fmt.Sprintf("%s: %v", c.Target(), err)
			}
		}
		if note != "" {
			notes = append(notes, note)
		}
		if p != nil {
			preview = append(preview, *p)
		}
	}
	verb, doing := "made", "making"
	if t.undo {
		verb, doing = "undone", "undoing"
	}
	if len(preview) == 0 {
		msg := "nothing of " + id + " can be " + verb
		if len(notes) > 0 {
			msg += ": " + strings.Join(notes, "; ")
		}
		return docError("%s", msg)
	}
	previewTitle, _ := t.titles()
	doc := agentenv.ChangesetDocument(previewTitle+id, preview)
	doc.Partial = strings.Join(notes, "; ")
	var head strings.Builder
	fmt.Fprintf(&head, "Preview of %s %s; nothing was changed yet. "+
		"Call %s with apply set to this document's id to make it.\n", doing, id, t.name())
	for _, c := range preview {
		fmt.Fprintf(&head, "%s: %s, +%d -%d\n", c.Target(), c.Op, c.Added, c.Removed)
	}
	for _, n := range notes {
		fmt.Fprintf(&head, "[%s]\n", n)
	}
	doc.Text = head.String() + doc.Text
	return agent.ToolResult{Content: doc.Text, Document: &doc, ContentLine: 1}
}

// plannedFiles reads files as the changes planned so far would leave
// them, so that the later of two changes to a file plans from what the
// earlier makes.
type plannedFiles struct {
	fs    workspaceapi.FileSystem
	cwd   workspaceapi.URI
	files map[string]plannedFile
}

type plannedFile struct {
	data   []byte
	exists bool
}

// read returns the content of path and whether it exists.
func (p *plannedFiles) read(path string) ([]byte, bool, error) {
	if f, ok := p.files[path]; ok {
		return f.data, f.exists, nil
	}
	return readOptional(p.fs, resolvePath(p.cwd, path))
}

// plan records the planned change c.
func (p *plannedFiles) plan(env agent.Environment, c agentenv.FileChange) error {
	after, err := blobOrNil(env, c.After)
	if err != nil {
		return err
	}
	if c.Op == agentenv.ChangeDelete || c.Op == agentenv.ChangeMove {
		p.files[c.Path] = plannedFile{}
	}
	if c.Op != agentenv.ChangeDelete {
		p.files[c.Target()] = plannedFile{data: after, exists: true}
	}
	return nil
}

// planUndo is the change that undoes c, the agent's change, given the
// files as they will be: undone whole while its file is as the agent
// left it, and hunk by hunk otherwise, skipping those changed since. It
// returns nil when nothing of c can be undone, and a note of what was
// left.
func (t *changesetTool) planUndo(
	env agent.Environment, files *plannedFiles, c agentenv.FileChange, only []int,
) (*agentenv.FileChange, string) {
	target := c.Target()
	cur, exists, err := files.read(target)
	if err != nil {
		return nil, fmt.Sprintf("%s: %v", target, err)
	}
	unchanged := exists == (c.After != "") && (!exists || agentenv.HashOf(cur) == c.After)
	before, err := blobOrNil(env, c.Before)
	if err != nil {
		return nil, fmt.Sprintf("%s: the content before the change is gone: %v", target, err)
	}
	switch c.Op {
	case agentenv.ChangeAdd:
		if !unchanged {
			return nil, target + ": changed since the agent added it, so it is not removed"
		}
		return t.change(env, target, "", cur, nil, "")
	case agentenv.ChangeDelete:
		if _, still, _ := files.read(c.Path); still {
			return nil, c.Path + ": exists again, so it is not restored"
		}
		return t.change(env, c.Path, "", nil, before, "")
	case agentenv.ChangeMove:
		if _, back, _ := files.read(c.Path); !unchanged || back {
			return nil, target + ": changed since the agent moved it, so it is not moved back"
		}
		return t.change(env, target, c.Path, cur, before, "")
	}
	if !exists {
		return nil, target + ": no longer exists"
	}
	if unchanged && len(only) == 0 {
		return t.change(env, target, "", cur, before, "")
	}
	var inverse []agentenv.Hunk
	for _, h := range selectHunks(c.Hunks, only) {
		inverse = append(inverse, h.Invert())
	}
	return t.patch(env, target, cur, inverse, "changed since the agent made them and stay as they are")
}

// planApply is the change that makes c given the files as they will be:
// made whole while its file is as c found it, and hunk by hunk
// otherwise, skipping those whose lines changed since. It returns nil
// when nothing of c can be made, and a note of what was left.
func (t *changesetTool) planApply(
	env agent.Environment, files *plannedFiles, c agentenv.FileChange, only []int,
) (*agentenv.FileChange, string) {
	cur, exists, err := files.read(c.Path)
	if err != nil {
		return nil, fmt.Sprintf("%s: %v", c.Path, err)
	}
	unchanged := exists == (c.Before != "") && (!exists || agentenv.HashOf(cur) == c.Before)
	after, err := blobOrNil(env, c.After)
	if err != nil {
		return nil, fmt.Sprintf("%s: the content after the change is gone: %v", c.Target(), err)
	}
	switch c.Op {
	case agentenv.ChangeAdd:
		if exists {
			return nil, c.Path + ": exists already, so it is not added"
		}
		return t.change(env, c.Path, "", nil, after, "")
	case agentenv.ChangeDelete:
		if !unchanged {
			return nil, c.Path + ": changed since, or is gone already, so it is not deleted"
		}
		return t.change(env, c.Path, "", cur, nil, "")
	case agentenv.ChangeMove:
		if _, taken, _ := files.read(c.MoveTo); !unchanged || taken {
			return nil, fmt.Sprintf("%s: changed since, or %s exists, so it is not moved", c.Path, c.MoveTo)
		}
		return t.change(env, c.Path, c.MoveTo, cur, after, "")
	}
	if !exists {
		return nil, c.Path + ": does not exist"
	}
	if unchanged && len(only) == 0 {
		return t.change(env, c.Path, "", cur, after, "")
	}
	return t.patch(env, c.Path, cur, selectHunks(c.Hunks, only),
		"do not apply: their lines changed, or the file has them already")
}

// selectHunks returns the hunks numbered, from 1, in only, or all of them
// when only is empty.
func selectHunks(hunks []agentenv.Hunk, only []int) []agentenv.Hunk {
	var out []agentenv.Hunk
	for i, h := range hunks {
		if len(only) == 0 || slices.Contains(only, i+1) {
			out = append(out, h)
		}
	}
	return out
}

// patch is the change of path from cur that hunks make where their old
// lines still are. Those that do not apply are left out, with a note
// that names them and says why, as conflict does; it is nil when none
// applies.
func (t *changesetTool) patch(
	env agent.Environment, path string, cur []byte, hunks []agentenv.Hunk, conflict string,
) (*agentenv.FileChange, string) {
	if len(hunks) == 0 {
		return nil, path + ": no such hunks"
	}
	out, _, conflicts := agentenv.ApplyHunks(agentenv.SplitLines(string(cur)), hunks, changeMaxShift)
	text := strings.Join(out, "\n")
	if len(out) > 0 && (strings.HasSuffix(string(cur), "\n") || len(cur) == 0) {
		text += "\n"
	}
	note := ""
	if len(conflicts) > 0 {
		nums := make([]string, len(conflicts))
		for i, k := range conflicts {
			nums[i] = hunks[k].Header()
		}
		note = fmt.Sprintf("%s: %s %s", path, strings.Join(nums, ", "), conflict)
	}
	if len(conflicts) == len(hunks) {
		return nil, note
	}
	return t.change(env, path, "", cur, []byte(text), note)
}

// change is the planned change of path from one version to another,
// with the note to report beside it.
func (t *changesetTool) change(
	env agent.Environment, path, moveTo string, from, to []byte, note string,
) (*agentenv.FileChange, string) {
	fc, err := agentenv.NewFileChange(env.Documents, env.Dialogue, path, moveTo, from, to, agentenv.ByAgent)
	if err != nil {
		return nil, fmt.Sprintf("%s: %v", path, err)
	}
	return &fc, note
}

// makePreview makes what preview previews, file by file, leaving alone
// any file that changed since the preview. Unsaved editor buffers are
// beyond the workspace's file system; Rune asks before it reloads a
// modified buffer whose file changed, so their edits are not lost.
func (t *changesetTool) makePreview(ctx context.Context, env agent.Environment, preview string) agent.ToolResult {
	d, err := env.Documents.Get(env.Dialogue, preview)
	if err != nil {
		return describeError(env, preview, err)
	}
	previewTitle, madeTitle := t.titles()
	if d.Origin.Tool != t.name() || !strings.HasPrefix(d.Title, previewTitle) {
		return docError("%s is not a preview of %s", d.ID, t.name())
	}
	planned, err := agentenv.Changes(env.Documents, env.Dialogue, d.ID)
	if err != nil {
		return describeError(env, d.ID, err)
	}
	var made []agentenv.FileChange
	var lines []string
	var staleIDs []string
	for _, c := range planned {
		src := resolvePath(t.cwd, c.Path)
		cur, exists, err := readOptional(t.fs, src)
		if err == nil && (exists != (c.Before != "") || (exists && agentenv.HashOf(cur) != c.Before)) {
			err = errors.New("changed since the preview, so it was left alone")
		}
		if err == nil {
			err = t.write(env, c)
		}
		for _, p := range []string{src, resolvePath(t.cwd, c.Target())} {
			staleIDs = append(staleIDs, t.tracker.StaleReads(p)...)
			staleIDs = append(staleIDs, t.tracker.ConsumeDiscoveries(p)...)
			t.tracker.Forget(p)
		}
		verb := strings.TrimSpace(madeTitle)
		if err != nil {
			c.Error = err.Error()
			lines = append(lines, fmt.Sprintf("%s: not %s: %v", c.Target(), verb, err))
		} else {
			lines = append(lines, fmt.Sprintf("%s: %s (%s, +%d -%d)", c.Target(), verb, c.Op, c.Added, c.Removed))
		}
		made = append(made, c)
	}
	t.notify(ctx, made)
	doc := agentenv.ChangesetDocument(madeTitle+"as "+d.ID+" previewed", made)
	doc.Text = strings.Join(lines, "\n") + "\n" + doc.Text
	failed := slices.ContainsFunc(made, func(c agentenv.FileChange) bool { return c.Error != "" })
	return agent.ToolResult{
		Content: doc.Text, Document: &doc, ContentLine: 1, IsError: failed, DropToolResultIDs: staleIDs,
	}
}

// write makes the planned change c to the files.
func (t *changesetTool) write(env agent.Environment, c agentenv.FileChange) error {
	after, err := blobOrNil(env, c.After)
	if err != nil {
		return err
	}
	src := resolvePath(t.cwd, c.Path)
	switch c.Op {
	case agentenv.ChangeDelete:
		return t.fs.Remove(src)
	case agentenv.ChangeMove:
		dst := resolvePath(t.cwd, c.MoveTo)
		if err := t.fs.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := writeFile(t.fs, dst, after, 0o644); err != nil {
			return err
		}
		return t.fs.Remove(src)
	}
	if err := t.fs.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		return err
	}
	return writeFile(t.fs, src, after, 0o644)
}

// notify tells the language server of the files the made changes wrote,
// as apply_patch does, so that what it reports next is of them.
func (t *changesetTool) notify(ctx context.Context, made []agentenv.FileChange) {
	if t.lsp == nil {
		return
	}
	var events []semanticapi.FileEvent
	event := func(path string, typ semanticapi.FileChangeType) {
		if uri, err := fileURI(t.fs, t.cwd, path); err == nil {
			events = append(events, semanticapi.FileEvent{URI: uri.String(), Type: typ})
		}
	}
	for _, c := range made {
		if c.Error != "" {
			continue
		}
		switch c.Op {
		case agentenv.ChangeAdd:
			event(c.Path, semanticapi.FileChangeTypeCreated)
		case agentenv.ChangeDelete:
			event(c.Path, semanticapi.FileChangeTypeDeleted)
		case agentenv.ChangeMove:
			event(c.Path, semanticapi.FileChangeTypeDeleted)
			event(c.MoveTo, semanticapi.FileChangeTypeCreated)
		default:
			event(c.Path, semanticapi.FileChangeTypeChanged)
		}
	}
	if len(events) == 0 {
		return
	}
	err := t.lsp.DidChangeWatchedFiles(ctx, semanticapi.DidChangeWatchedFilesParams{Changes: events})
	if err != nil {
		slog.Warn(t.name()+": notify file changes", "error", err)
	}
}
