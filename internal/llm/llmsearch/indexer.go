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

package llmsearch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/debug"
)

// Options are the indexing settings. CodeStretch changes what vectors are
// made of, so it is part of the index's fingerprint: an index never mixes
// settings.
type Options struct {
	// CodeStretch is the most characters a stretch of code holds (whole
	// lines; a longer line is a stretch of its own).
	CodeStretch int
	// MaxCodeBytes and MaxNotebookBytes bound the files read: bigger ones
	// were written by a program.
	MaxCodeBytes     int64
	MaxNotebookBytes int64
	// ExcludedFolders are workspace-relative folders never read.
	ExcludedFolders []string
	// ExcludedExtensions are file extensions never read ("sql", ".csv").
	ExcludedExtensions []string
	// IdleTimeout is how long the vectors stay in memory after the last
	// search.
	IdleTimeout time.Duration
}

// DefaultOptions returns DigUp's code index settings.
func DefaultOptions() Options {
	return Options{
		CodeStretch:      1800,
		MaxCodeBytes:     1 << 20,
		MaxNotebookBytes: 20 << 20,
		IdleTimeout:      2 * time.Minute,
	}
}

func (o Options) fingerprint() string { return fmt.Sprintf("code1 lines%d", o.CodeStretch) }

const (
	// flushFiles files settled, or flushAfter since the first of them, are
	// stored in one round: a store commit costs about the same whether it
	// holds one file or thirty, and a synced one is mostly its fsyncs.
	flushFiles = 32
	flushAfter = time.Second
)

// embedderError is a failure of the embedder itself, not of one file: the
// run stops and the files stay pending.
type embedderError struct{ err error }

func (e *embedderError) Error() string { return "llmsearch: embedder: " + e.err.Error() }
func (e *embedderError) Unwrap() error { return e.err }

// indexer keeps a workspace's index in step with its files: sync finds
// what changed, run reads and embeds what is pending.
type indexer struct {
	st *store
	fs workspaceapi.FileSystem
	// title is the workspace folder's name, the start of every file's
	// title for the model.
	title  string
	opts   Options
	format Format
	cat    *catalog
	// quiet is how long after a change a known file is left as indexed;
	// now is the clock it is measured with, time.Now when nil.
	quiet time.Duration
	now   func() time.Time
	// stale are the segments of each requeued file that the catalog has
	// dropped but the store keeps until the file is read again, so that
	// passages that did not change keep their vectors.
	stale map[uint32][]uint32
}

// load fills the catalog from the store, deleting the segments no file
// owns.
func (x *indexer) load(ctx context.Context) error {
	files, err := x.st.listFiles(ctx)
	if err != nil {
		return fmt.Errorf("llmsearch: list files: %w", err)
	}
	owner := map[uint32]uint32{}
	for _, f := range files {
		for _, id := range f.Segments {
			owner[id] = f.ID
		}
	}
	var orphans []uint32
	x.cat.mu.Lock()
	defer x.cat.mu.Unlock()
	err = x.st.streamSegments(ctx, func(d segmentDoc) error {
		if d.File == 0 || owner[d.ID] != d.File {
			orphans = append(orphans, d.ID)
			return nil
		}
		x.cat.segs[d.ID] = segInfo{file: d.File, kind: d.Kind, loc: d.Loc, hasVec: d.HasVec}
		x.cat.kw.load(d.ID, d.File, d.Name, d.Body)
		return nil
	})
	if err != nil {
		return fmt.Errorf("llmsearch: load segments: %w", err)
	}
	x.cat.kw.sortPostings()
	for _, f := range files {
		x.cat.putFileLocked(f)
	}
	if len(orphans) > 0 {
		if err := x.st.deleteVectors(ctx, orphans); err != nil {
			return err
		}
		if err := x.st.deleteSegments(ctx, orphans); err != nil {
			return err
		}
	}
	return nil
}

// adopt makes embed's vectors (none when nil) the index's: an index made
// with anything else is reset first. It reports whether it was.
func (x *indexer) adopt(ctx context.Context, embed Embedder) (reset bool, _ error) {
	source, fingerprint := vectorSource(embed), x.fingerprint(embed)
	m := x.st.meta()
	if m.Fingerprint == fingerprint {
		return false, nil
	}
	if m.Fingerprint != "" {
		if err := x.resetAll(ctx); err != nil {
			return false, err
		}
		reset = true
	}
	return reset, x.st.updateMeta(ctx, func(m *metaDoc) {
		m.Fingerprint, m.VectorSource = fingerprint, source
	})
}

func vectorSource(embed Embedder) string {
	if embed == nil {
		return ""
	}
	return embed.Info().VectorSource()
}

// fingerprint is what an index built with embed (no vectors when nil) is
// marked with.
func (x *indexer) fingerprint(embed Embedder) string {
	return vectorSource(embed) + " | " + x.format.Fingerprint()
}

// rebuildReason says why adopting embed would rebuild the index.
func (x *indexer) rebuildReason(embed Embedder) string {
	m := x.st.meta()
	source := vectorSource(embed)
	switch {
	case m.VectorSource == source:
		return "the index was built by an older version"
	case source == "":
		return "the index has vectors and is to be searched by words only"
	case m.VectorSource == "":
		return "the index has no vectors yet"
	}
	return fmt.Sprintf("the index was built with %s, not %s", m.VectorSource, source)
}

// resetAll queues every file again: every segment but the name rows goes,
// with every vector, and the fingerprint is forgotten last, so that an
// interrupted reset is done again.
func (x *indexer) resetAll(ctx context.Context) error {
	x.cat.mu.Lock()
	defer x.cat.mu.Unlock()
	var drop, vectors []uint32
	for _, ids := range x.stale {
		drop, vectors = append(drop, ids...), append(vectors, ids...)
	}
	x.stale = nil
	var files []fileDoc
	dropped := map[uint32][]uint32{}
	for _, f := range x.cat.files {
		names, others, vecs := x.cat.splitLocked(f)
		drop, vectors = append(drop, others...), append(vectors, vecs...)
		dropped[f.ID] = others
		nf := *f
		nf.State, nf.Detail, nf.Lines, nf.Cells, nf.Segments = statePending, "", 0, 0, names
		files = append(files, nf)
	}
	if err := x.st.deleteVectors(ctx, vectors); err != nil {
		return err
	}
	if err := x.st.deleteSegments(ctx, drop); err != nil {
		return err
	}
	if err := x.st.putFiles(ctx, files); err != nil {
		return err
	}
	for _, f := range files {
		x.cat.dropSegmentsLocked(f.ID, dropped[f.ID])
		x.cat.putFileLocked(f)
	}
	if x.cat.vec != nil {
		x.cat.vec = &vectorMatrix{}
	}
	return x.st.updateMeta(ctx, func(m *metaDoc) { m.Fingerprint, m.VectorSource = "", "" })
}

// syncSummary is what sync found.
type syncSummary struct {
	added, changed, unchanged, moved, removed int
	// deferred counts changed files left as indexed for the quiet period.
	deferred int
	// queued are the files added or changed, to index first.
	queued []uint32
	report crawlReport
	// complete is false when a walk did not finish: no file was removed.
	complete bool
}

// syncOps are the storage writes a sync found necessary, made together
// once it has looked at every file, and the catalog changes that follow
// them.
type syncOps struct {
	vecDel, segDel, fileDel []uint32
	segPut                  []segmentDoc
	filePut                 []fileDoc
	// dropped are the segments each file loses.
	dropped map[uint32][]uint32
}

// sync crawls roots (workspace-relative files or folders, "." for all)
// and reconciles the index with them: new files are queued, changed ones
// queued again, moved ones (same inode, size and time at a new path) only
// re-pathed, and the ones gone removed. The store is written once it has
// looked at every file, so a burst of changes costs one round of writes.
func (x *indexer) sync(ctx context.Context, roots []string) (syncSummary, error) {
	cands, report, walkErr := crawl(ctx, x.fs, roots, x.opts, x.format)
	if err := ctx.Err(); err != nil {
		return syncSummary{}, err
	}
	if walkErr != nil {
		log.Warnf("llmsearch: crawl %v: %v", roots, walkErr)
	}
	sum := syncSummary{report: report, complete: walkErr == nil}
	under := func(p string) bool {
		for _, root := range roots {
			if root = path.Clean(root); root == "." || p == root || strings.HasPrefix(p, root+"/") {
				return true
			}
		}
		return false
	}
	seen := make(map[string]bool, len(cands))
	for _, c := range cands {
		seen[c.path] = true
	}
	files := x.cat.snapshot()
	byPath := make(map[string]fileDoc, len(files))
	byInode := map[[2]int64]fileDoc{}
	for _, f := range files {
		byPath[f.Path] = f
		if f.Inode != 0 {
			byInode[[2]int64{f.Inode, f.Device}] = f
		}
	}
	gone := func(p string) bool {
		if under(p) {
			return !seen[p]
		}
		_, err := x.fs.Stat(p)
		return errors.Is(err, fs.ErrNotExist)
	}

	ops := syncOps{dropped: map[uint32][]uint32{}}
	movedFrom := map[string]bool{}
	var inserts []candidate
	now := time.Now
	if x.now != nil {
		now = x.now
	}
	for _, c := range cands {
		if f, ok := byPath[c.path]; ok {
			if f.Size == c.size && f.ModTime == c.modTime {
				sum.unchanged++
				continue
			}
			if x.quiet > 0 && now().Sub(time.Unix(0, c.modTime)) < x.quiet {
				sum.deferred++
				continue
			}
			x.requeue(&ops, f, c)
			sum.changed++
			sum.queued = append(sum.queued, f.ID)
			continue
		}
		f, ok := byInode[[2]int64{int64(c.inode), int64(c.device)}]
		if ok && c.inode != 0 && !seen[f.Path] && !movedFrom[f.Path] &&
			f.Size == c.size && f.ModTime == c.modTime && gone(f.Path) {
			x.move(&ops, f, c.path)
			movedFrom[f.Path] = true
			sum.moved++
			continue
		}
		inserts = append(inserts, c)
	}
	if sum.complete {
		var removed []uint32
		for _, f := range files {
			if under(f.Path) && !seen[f.Path] && !movedFrom[f.Path] {
				removed = append(removed, f.ID)
			}
		}
		x.remove(&ops, removed)
		sum.removed = len(removed)
	}
	ids, err := x.insert(ctx, &ops, inserts)
	if err != nil {
		return sum, err
	}
	sum.added = len(ids)
	sum.queued = append(sum.queued, ids...)
	return sum, x.applySync(ctx, &ops)
}

// nameRow is a file's row for keyword search by its name and folders.
func nameRow(id, file uint32, rel string) segmentDoc {
	dir, base := path.Split(rel)
	folders := strings.Join(strings.FieldsFunc(dir, func(r rune) bool { return r == '/' }), " ")
	return segmentDoc{ID: id, File: file, Kind: segmentName, Name: Normalize(base), Body: Normalize(folders)}
}

// insert stages files as pending, each with its name row, and returns
// their IDs.
func (x *indexer) insert(ctx context.Context, ops *syncOps, cands []candidate) ([]uint32, error) {
	if len(cands) == 0 {
		return nil, nil
	}
	fileIDs, err := x.st.allocFileIDs(ctx, len(cands))
	if err != nil {
		return nil, err
	}
	segIDs, err := x.st.allocSegmentIDs(ctx, len(cands))
	if err != nil {
		return nil, err
	}
	for i, c := range cands {
		ops.segPut = append(ops.segPut, nameRow(segIDs[i], fileIDs[i], c.path))
		ops.filePut = append(ops.filePut, fileDoc{
			ID: fileIDs[i], Path: c.path, Kind: x.format.Name(), Size: c.size, ModTime: c.modTime,
			Inode: int64(c.inode), Device: int64(c.device), State: statePending, Segments: []uint32{segIDs[i]},
		})
	}
	return fileIDs, nil
}

// requeue stages the drop of what was read from a file that changed from
// the catalog, and the file as pending again. The store keeps the dropped
// segments until the file is read again.
func (x *indexer) requeue(ops *syncOps, f fileDoc, c candidate) {
	x.cat.mu.Lock()
	names, others, _ := x.cat.splitLocked(&f)
	x.cat.mu.Unlock()
	ops.dropped[f.ID] = others
	if x.stale == nil {
		x.stale = map[uint32][]uint32{}
	}
	x.stale[f.ID] = append(x.stale[f.ID], others...)
	f.Size, f.ModTime, f.Inode, f.Device = c.size, c.modTime, int64(c.inode), int64(c.device)
	f.State, f.Detail, f.Lines, f.Cells, f.Segments = statePending, "", 0, 0, names
	ops.filePut = append(ops.filePut, f)
}

// move stages the re-pathing of a file that was moved: nothing is read
// again.
func (x *indexer) move(ops *syncOps, f fileDoc, to string) {
	x.cat.mu.Lock()
	names, _, _ := x.cat.splitLocked(&f)
	x.cat.mu.Unlock()
	for _, id := range names {
		ops.segPut = append(ops.segPut, nameRow(id, f.ID, to))
	}
	f.Path = to
	ops.filePut = append(ops.filePut, f)
}

// remove stages the deletion of files with everything read from them.
func (x *indexer) remove(ops *syncOps, ids []uint32) {
	x.cat.mu.Lock()
	defer x.cat.mu.Unlock()
	for _, id := range ids {
		names, others, vectors := x.cat.splitLocked(x.cat.files[id])
		ops.segDel = append(append(ops.segDel, names...), others...)
		ops.vecDel = append(ops.vecDel, vectors...)
		ops.segDel = append(ops.segDel, x.stale[id]...)
		ops.vecDel = append(ops.vecDel, x.stale[id]...)
		delete(x.stale, id)
	}
	ops.fileDel = append(ops.fileDel, ids...)
}

// applySync writes ops to the store, each kind of write in one round, and
// then makes the catalog match. The store never ends up pointing at what
// it does not hold: deletions of what files own come before the files,
// and additions before them too.
func (x *indexer) applySync(ctx context.Context, ops *syncOps) error {
	if err := x.st.deleteVectors(ctx, ops.vecDel); err != nil {
		return err
	}
	if err := x.st.deleteSegments(ctx, ops.segDel); err != nil {
		return err
	}
	if err := x.st.putSegments(ctx, ops.segPut); err != nil {
		return err
	}
	if err := x.st.putFiles(ctx, ops.filePut); err != nil {
		return err
	}
	if err := x.st.deleteFiles(ctx, ops.fileDel); err != nil {
		return err
	}
	x.cat.mu.Lock()
	defer x.cat.mu.Unlock()
	for file, ids := range ops.dropped {
		x.cat.dropSegmentsLocked(file, ids)
	}
	for _, d := range ops.segPut {
		x.cat.addSegmentLocked(d)
	}
	for _, f := range ops.filePut {
		x.cat.putFileLocked(f)
	}
	for _, id := range ops.fileDel {
		x.cat.dropFileLocked(id)
	}
	return nil
}

// pending lists the files waiting to be read (only those in only, when it
// is not nil), newest first.
func (x *indexer) pending(only []uint32) []fileDoc {
	var want map[uint32]bool
	if only != nil {
		want = make(map[uint32]bool, len(only))
		for _, id := range only {
			want[id] = true
		}
	}
	var out []fileDoc
	for _, f := range x.cat.snapshot() {
		if f.State == statePending && (want == nil || want[f.ID]) {
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b fileDoc) int { return cmp.Compare(b.ModTime, a.ModTime) })
	return out
}

// runEvent reports one file run settled.
type runEvent struct {
	done, total int
	path        string
	state, note string
}

// prepared is a pending file read and cut, ready to embed.
type prepared struct {
	file fileDoc
	doc  Document
	err  error
}

// settled is a file embedded and ready to store: its new segments, their
// vectors, and the file as it will be once they are.
type settled struct {
	file    fileDoc
	segs    []segmentDoc
	vectors []vectorDoc
	event   runEvent
}

// writeWindow gathers settled files until they are stored together.
type writeWindow struct {
	items []settled
	since time.Time
}

func (w *writeWindow) add(s settled) {
	if len(w.items) == 0 {
		w.since = time.Now()
	}
	w.items = append(w.items, s)
}

func (w *writeWindow) full() bool {
	return len(w.items) >= flushFiles || (len(w.items) > 0 && time.Since(w.since) >= flushAfter)
}

// run reads, embeds and stores the pending files (only those in only, when
// it is not nil), newest first, calling onEvent with done 0 before the
// first file and then as each one settles. While one file is embedded the
// next is read, and the files are stored flushFiles at a time, each
// reported once it is. With a nil embed every stretch gets keyword search
// only. A problem with one file is recorded on it; an embedder that fails
// stops the run with an *embedderError, and the files not done stay
// pending.
func (x *indexer) run(ctx context.Context, embed Embedder, only []uint32, onEvent func(runEvent)) error {
	queue := x.pending(only)
	if len(queue) == 0 {
		return nil
	}
	pctx, cancel := context.WithCancel(ctx)
	jobs := make(chan prepared, 1)
	go debug.CapturePanicReport(func() {
		defer close(jobs)
		for _, f := range queue {
			select {
			case jobs <- x.prepare(f):
			case <-pctx.Done():
				return
			}
		}
	})
	defer func() {
		cancel()
		for range jobs {
		}
	}()
	done := 0
	onEvent(runEvent{total: len(queue)})
	var w writeWindow
	for p := range jobs {
		s, err := x.settle(ctx, embed, p)
		if err != nil {
			// What was embedded before the embedder failed or the run was
			// cancelled is kept.
			if _, ok := errors.AsType[*embedderError](err); ok || ctx.Err() != nil {
				if ferr := x.flush(context.WithoutCancel(ctx), &w, onEvent); ferr != nil {
					return ferr
				}
			}
			return err
		}
		done++
		s.event.done, s.event.total, s.event.path = done, len(queue), p.file.Path
		w.add(s)
		if w.full() {
			if err := x.flush(ctx, &w, onEvent); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		if ferr := x.flush(context.WithoutCancel(ctx), &w, onEvent); ferr != nil {
			return ferr
		}
		return err
	}
	return x.flush(ctx, &w, onEvent)
}

// prepare reads a file and cuts it into passages.
func (x *indexer) prepare(f fileDoc) prepared {
	limit := x.format.Limit(path.Base(f.Path))
	file, err := x.fs.OpenFile(f.Path, os.O_RDONLY, 0)
	if err != nil {
		return prepared{file: f, err: err}
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return prepared{file: f, err: err}
	}
	if int64(len(data)) > limit {
		return prepared{file: f, err: leftOut(skipTooBig)}
	}
	doc, err := x.format.Read(f.Path, data, x.title+"/"+f.Path)
	return prepared{file: f, doc: doc, err: err}
}

// settle embeds a prepared file's worded passages and builds what is
// stored for it; a file that cannot be read settles as failed or skipped.
func (x *indexer) settle(ctx context.Context, embed Embedder, p prepared) (settled, error) {
	if p.err != nil {
		state := stateFailed
		if errors.Is(p.err, ErrNotDocument) {
			state = stateSkipped
		}
		return finish(p.file, state, p.err.Error()), nil
	}
	pieces := p.doc.Passages
	if len(pieces) == 0 {
		return finish(p.file, stateSkipped, "no "+x.format.Name()), nil
	}
	// Stretches that are mostly numbers and symbols (a table of
	// constants) get keyword search only. A passage the file had before,
	// under the same title, keeps its vector.
	vecs := make([][]byte, len(pieces))
	hashes := make([]int64, len(pieces))
	for i, pc := range pieces {
		hashes[i] = passageHash(p.doc.Title, pc.Text)
	}
	worded := 0
	if embed != nil {
		reuse, err := x.staleVectors(ctx, p.file.ID)
		if err != nil {
			return settled{}, err
		}
		var which []int
		var prompts []string
		for i, pc := range pieces {
			if !HasWords(pc.Text) {
				continue
			}
			worded++
			if v, ok := reuse[hashes[i]]; ok {
				vecs[i] = v
				continue
			}
			which = append(which, i)
			prompts = append(prompts, documentPrompt(p.doc.Title, pc.Text))
		}
		if len(prompts) > 0 {
			out, err := embed.EmbedTexts(ctx, prompts)
			if err != nil {
				if ctx.Err() != nil {
					return settled{}, ctx.Err()
				}
				return settled{}, &embedderError{err}
			}
			for j, i := range which {
				vecs[i] = halfBytes(out[j])
			}
		}
	}
	ids, err := x.st.allocSegmentIDs(ctx, len(pieces))
	if err != nil {
		return settled{}, err
	}
	s := settled{file: p.file, segs: make([]segmentDoc, len(pieces))}
	for i, pc := range pieces {
		body := Normalize(pc.Text)
		excerpt := pc.Excerpt
		if excerpt == "" {
			excerpt = summary(pc.Text)
		}
		s.segs[i] = segmentDoc{
			ID: ids[i], File: p.file.ID, Kind: p.doc.Unit, Loc: pc.First, LocEnd: pc.Last,
			Excerpt: excerpt, Body: body, Hash: hashes[i],
		}
		if body != pc.Text {
			s.segs[i].Original = pc.Text
		}
		if vecs[i] != nil {
			s.segs[i].HasVec = true
			s.vectors = append(s.vectors, vectorDoc{ID: ids[i], Vec: vecs[i]})
		}
	}
	s.file.State, s.file.Detail, s.file.Lines, s.file.Cells = stateDone, "", p.doc.Lines, 0
	note := fmt.Sprintf("%d stretches", len(pieces))
	switch p.doc.Unit {
	case segmentLines:
		note += fmt.Sprintf(", %d lines", p.doc.Count)
	case segmentCells:
		s.file.Cells = p.doc.Count
		note += fmt.Sprintf(", %d cells", p.doc.Count)
	}
	if embed != nil && worded < len(pieces) {
		note += fmt.Sprintf(", %d for keywords only", len(pieces)-worded)
	}
	s.event.state, s.event.note = stateDone, note
	return s, nil
}

// finish settles a file that has nothing to store but its state.
func finish(f fileDoc, state, detail string) settled {
	f.State, f.Detail = state, detail
	return settled{file: f, event: runEvent{state: state, note: detail}}
}

// passageHash identifies what a passage's vector is made of.
func passageHash(title, text string) int64 {
	h := fnv.New64a()
	_, _ = io.WriteString(h, documentPrompt(title, text))
	return int64(h.Sum64())
}

// staleVectors returns the vectors of the stale segments of file, by the
// hash of what they were made of. A segment or vector the store no longer
// holds is embedded again.
func (x *indexer) staleVectors(ctx context.Context, file uint32) (map[int64][]byte, error) {
	out := map[int64][]byte{}
	for _, id := range x.stale[file] {
		d, found, err := x.st.segment(ctx, id)
		if err != nil {
			return nil, err
		}
		if !found || !d.HasVec || d.Hash == 0 {
			continue
		}
		vec, found, err := x.st.vector(ctx, id)
		if err != nil {
			return nil, err
		}
		if found && len(vec) == 2*dims {
			out[d.Hash] = vec
		}
	}
	return out, nil
}

// flush stores the window's files — the vectors, then the segments, then
// the files as done — and reports them once they are.
func (x *indexer) flush(ctx context.Context, w *writeWindow, onEvent func(runEvent)) error {
	if len(w.items) == 0 {
		return nil
	}
	if err := x.store(ctx, w.items); err != nil {
		return err
	}
	for _, s := range w.items {
		onEvent(s.event)
	}
	w.items = nil
	return nil
}

// store writes settled files and puts them in the catalog, under the one
// lock, so that loading the vectors never finds ones it would take for
// orphans.
func (x *indexer) store(ctx context.Context, items []settled) error {
	var vectors []vectorDoc
	var segs []segmentDoc
	files := make([]fileDoc, len(items))
	x.cat.mu.Lock()
	defer x.cat.mu.Unlock()
	for i := range items {
		s := &items[i]
		if len(s.segs) > 0 {
			names, _, _ := x.cat.splitLocked(&s.file)
			for _, d := range s.segs {
				names = append(names, d.ID)
			}
			s.file.Segments = names
		}
		vectors = append(vectors, s.vectors...)
		segs = append(segs, s.segs...)
		files[i] = s.file
	}
	if err := x.st.putVectors(ctx, vectors); err != nil {
		return err
	}
	if err := x.st.putSegments(ctx, segs); err != nil {
		return err
	}
	if err := x.st.putFiles(ctx, files); err != nil {
		return err
	}
	// The stale segments go once the files no longer point at them; a
	// crash before leaves orphans, which load deletes.
	var stale []uint32
	for _, s := range items {
		stale = append(stale, x.stale[s.file.ID]...)
	}
	if len(stale) > 0 {
		if err := x.st.deleteVectors(ctx, stale); err != nil {
			return err
		}
		if err := x.st.deleteSegments(ctx, stale); err != nil {
			return err
		}
		for _, s := range items {
			delete(x.stale, s.file.ID)
		}
	}
	for _, s := range items {
		for _, d := range s.segs {
			x.cat.addSegmentLocked(d)
		}
		if x.cat.vec != nil {
			for _, v := range s.vectors {
				if err := x.cat.vec.add(v.ID, s.file.ID, v.Vec); err != nil {
					return err
				}
			}
		}
		x.cat.putFileLocked(s.file)
	}
	return nil
}
