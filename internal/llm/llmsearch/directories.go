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
	"io"
	"path/filepath"
	"slices"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/llm/llamacpp"
)

const (
	// DirectoriesPartition is the storage partition the directories and
	// their indexes are kept in, apart from the workspaces' PartitionName
	// so that reclaiming a workspace never drops a directory's index.
	DirectoriesPartition = "llmsearch-directories"

	registryPartition = "registry"
	// searchRescanAge is how old a directory's last scan may be before a
	// search has it scanned again.
	searchRescanAge = time.Minute
)

// ErrDirectoryBusy is returned for a directory that is being indexed.
var ErrDirectoryBusy = errors.New("llmsearch: the directory is being indexed")

// DirectoriesConfig configures Directories.
type DirectoriesConfig struct {
	// Storage holds the registry of directories and their indexes.
	Storage storageapi.Service
	// FS opens a filesystem rooted at an absolute directory path. One that
	// is an io.Closer is closed with the directory's index.
	FS func(dir string) (workspaceapi.FileSystem, error)
	// Formats are the formats directories can be read as.
	Formats  []Format
	Notify   browserapi.Notifications
	Schedule func(func()) bool
	// Rescan is how often every open index scans its directory again; 0
	// never does.
	Rescan time.Duration
	// Quiet is the IndexConfig.Quiet of the formats that ask.
	Quiet time.Duration
	// Delay is the IndexConfig.Delay of the indexes OpenDirectories opens,
	// so that they need not read storage and scan as Rune starts. A search
	// has an index read at once.
	Delay time.Duration
}

// DirectoryState is where a directory is on its way to being searched.
type DirectoryState struct {
	// Declined is set when the user chose never to index the directory.
	Declined bool
	// Postponed is set for this session when the user put indexing off, or
	// a build was interrupted.
	Postponed bool
	// Open is set when an index exists and can answer.
	Open bool
	// NeedsBuild is set for an open index whose first build did not finish
	// or that leaves work for a build (Status.Waiting).
	NeedsBuild bool
	// Building is set while a request or a build is in flight.
	Building bool
	// Words is set for a directory the user chose to search by words only.
	Words bool
}

// DirectoryInfo describes a known directory.
type DirectoryInfo struct {
	Directory searchapi.Directory
	State     DirectoryState
	Status    Status
}

// registryDoc is a directory as the registry keeps it.
type registryDoc struct {
	Path, Format, Title string
	// Enabled is set once the directory is to be indexed.
	Enabled bool
	// Declined is the user's Never.
	Declined bool
	// Words is the user's choice of words only.
	Words bool
	// Built is set once a build finished.
	Built bool
}

// directory is a known directory and, once enabled, its index.
type directory struct {
	reg       registryDoc
	format    Format
	idx       *Index
	fs        workspaceapi.FileSystem
	requested bool
	building  bool
	postponed bool
}

// Directories are the search indexes of directories outside any
// workspace, such as the agent's conversations and memories. Each
// directory is keyed by its cleaned path and format.
type Directories struct {
	svc      *Service
	cfg      DirectoriesConfig
	base     storageapi.Service
	registry storageapi.Service
	ctx      context.Context
	cancel   context.CancelFunc
	ticking  chan struct{}

	mu      sync.Mutex
	dirs    map[string]*directory
	updated chan struct{}
	closed  bool
}

// OpenDirectories opens the registry of directories in cfg.Storage and the
// index of every enabled one, and rescans them every cfg.Rescan.
// Directories open whether workspace search is enabled or not.
func (s *Service) OpenDirectories(cfg DirectoriesConfig) (*Directories, error) {
	if cfg.Storage == nil || cfg.FS == nil || cfg.Notify == nil || cfg.Schedule == nil || len(cfg.Formats) == 0 {
		return nil, errors.New("llmsearch: directories need storage, a filesystem, notifications, a scheduler and formats")
	}
	base, err := cfg.Storage.Partition(DirectoriesPartition)
	if err != nil {
		return nil, fmt.Errorf("llmsearch: partition storage: %w", err)
	}
	registry, err := base.Partition(registryPartition)
	if err != nil {
		return nil, fmt.Errorf("llmsearch: partition storage: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &Directories{
		svc: s, cfg: cfg, base: base, registry: registry, ctx: ctx, cancel: cancel,
		ticking: make(chan struct{}), dirs: map[string]*directory{}, updated: make(chan struct{}),
	}
	var docs []registryDoc
	if err := list(ctx, registry, func(doc registryDoc) error {
		docs = append(docs, doc)
		return nil
	}); err != nil {
		cancel()
		return nil, fmt.Errorf("llmsearch: read the directories: %w", err)
	}
	for _, doc := range docs {
		f, ok := d.Format(doc.Format)
		if !ok {
			log.Warnf("llmsearch: directory %s has unknown format %q", doc.Path, doc.Format)
			continue
		}
		dir := &directory{reg: doc, format: f}
		d.dirs[directoryKey(doc.Path, doc.Format)] = dir
		if doc.Enabled {
			if err := d.openLocked(dir, cfg.Delay); err != nil {
				log.Errorf("llmsearch: open the index of %s: %v", doc.Path, err)
			}
		}
	}
	go debug.CapturePanicReport(d.tick)
	if !s.addDirectories(d) {
		_ = d.Close()
		return nil, errClosed
	}
	return d, nil
}

func directoryKey(path, format string) string { return format + ":" + filepath.Clean(path) }

// tick rescans every open index every cfg.Rescan.
func (d *Directories) tick() {
	defer close(d.ticking)
	if d.cfg.Rescan <= 0 {
		return
	}
	t := time.NewTicker(d.cfg.Rescan)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-d.ctx.Done():
			return
		}
		d.mu.Lock()
		for _, dir := range d.dirs {
			if dir.idx != nil {
				dir.idx.Rescan()
			}
		}
		d.mu.Unlock()
	}
}

// Format returns the format called name; "" is code.
func (d *Directories) Format(name string) (Format, bool) {
	name = cmp.Or(name, kindCode)
	for _, f := range d.cfg.Formats {
		if f.Name() == name {
			return f, true
		}
	}
	return nil, false
}

// FormatNames are the names of the formats directories can be read as.
func (d *Directories) FormatNames() []string {
	names := make([]string, len(d.cfg.Formats))
	for i, f := range d.cfg.Formats {
		names[i] = f.Name()
	}
	return names
}

// lookupLocked returns dir's entry, adding it when create is set. Callers
// hold mu.
func (d *Directories) lookupLocked(dir searchapi.Directory, create bool) (*directory, error) {
	if d.closed {
		return nil, errClosed
	}
	f, ok := d.Format(dir.Format)
	if !ok {
		return nil, fmt.Errorf("llmsearch: unknown directory format %q", dir.Format)
	}
	if !filepath.IsAbs(dir.Path) {
		return nil, fmt.Errorf("llmsearch: directory %q is not absolute", dir.Path)
	}
	key := directoryKey(dir.Path, f.Name())
	e, ok := d.dirs[key]
	if !ok && create {
		e = &directory{reg: registryDoc{Path: filepath.Clean(dir.Path), Format: f.Name()}, format: f}
		d.dirs[key] = e
	}
	if e != nil && dir.Title != "" {
		e.reg.Title = dir.Title
	}
	return e, nil
}

func (d *Directories) wakeLocked() {
	close(d.updated)
	d.updated = make(chan struct{})
}

// State is where dir is on its way to being searched.
func (d *Directories) State(dir searchapi.Directory) DirectoryState {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, err := d.lookupLocked(dir, false)
	if err != nil || e == nil {
		return DirectoryState{}
	}
	return e.stateLocked()
}

func (e *directory) stateLocked() DirectoryState {
	st := DirectoryState{
		Declined: e.reg.Declined, Postponed: e.postponed, Open: e.idx != nil,
		Building: e.requested || e.building, Words: e.reg.Words,
	}
	if e.idx != nil && e.format.Ask() {
		st.NeedsBuild = !e.reg.Built || e.idx.Status().Waiting != ""
	}
	return st
}

// Preview counts the documents the format would index, for the prompt.
func (d *Directories) Preview(ctx context.Context, dir searchapi.Directory) (int, error) {
	d.mu.Lock()
	_, err := d.lookupLocked(dir, false)
	d.mu.Unlock()
	if err != nil {
		return 0, err
	}
	f, _ := d.Format(dir.Format)
	fsys, err := d.cfg.FS(filepath.Clean(dir.Path))
	if err != nil {
		return 0, err
	}
	if c, ok := fsys.(io.Closer); ok {
		defer func() { _ = c.Close() }()
	}
	cands, _, err := crawl(ctx, fsys, []string{"."}, d.svc.cfg.Options, f)
	return len(cands), err
}

// Request marks dir requested: first is false when a request or a build is
// already in flight. The request ends with Index or Decline.
func (d *Directories) Request(dir searchapi.Directory) (first bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, err := d.lookupLocked(dir, true)
	if err != nil || e.requested || e.building {
		return false
	}
	e.requested = true
	d.wakeLocked()
	return true
}

// Decline ends a request: forever saves the user's Never, otherwise dir is
// postponed for the session.
func (d *Directories) Decline(ctx context.Context, dir searchapi.Directory, forever bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, err := d.lookupLocked(dir, true)
	if err != nil {
		return err
	}
	e.requested = false
	d.wakeLocked()
	if !forever {
		e.postponed = true
		return nil
	}
	e.reg.Declined = true
	return d.saveLocked(ctx, e)
}

func (d *Directories) saveLocked(ctx context.Context, e *directory) error {
	if err := d.registry.Set(ctx, directoryKey(e.reg.Path, e.reg.Format), e.reg); err != nil {
		return fmt.Errorf("llmsearch: save directory %s: %w", e.reg.Path, err)
	}
	return nil
}

// Wait blocks while dir is requested or being built.
func (d *Directories) Wait(ctx context.Context, dir searchapi.Directory) error {
	for {
		d.mu.Lock()
		e, err := d.lookupLocked(dir, false)
		if err != nil || e == nil || (!e.requested && !e.building) {
			d.mu.Unlock()
			return err
		}
		updated := d.updated
		d.mu.Unlock()
		select {
		case <-updated:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// begin marks dir building, failing with ErrDirectoryBusy when it already
// is.
func (d *Directories) begin(dir searchapi.Directory) (*directory, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, err := d.lookupLocked(dir, true)
	if err != nil {
		return nil, err
	}
	if e.building {
		return nil, ErrDirectoryBusy
	}
	e.building = true
	d.wakeLocked()
	return e, nil
}

// end ends dir's request and build; an interrupted one postpones dir.
func (d *Directories) end(ctx context.Context, e *directory) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e.requested, e.building = false, false
	if ctx.Err() != nil {
		e.postponed = true
	}
	d.wakeLocked()
}

// Index is the only way a directory is built: prepare (install and
// download what meaning search needs), turn dir on, and Build its index
// with pw. words skips prepare and indexes by words only; without it, a
// directory searched by words gains meaning. It always ends the request,
// clears a saved Never, and postpones dir when ctx is cancelled.
func (d *Directories) Index(
	ctx context.Context, dir searchapi.Directory, words bool, pw repl.ProgressWriter,
	prepare func(context.Context, repl.ProgressWriter) error,
) error {
	e, err := d.begin(dir)
	if err != nil {
		return err
	}
	defer d.end(ctx, e)
	if !words {
		if err := prepare(ctx, pw); err != nil {
			return err
		}
	}
	idx, err := d.enable(ctx, e, words)
	if err != nil {
		return err
	}
	if err := idx.Build(ctx, pw); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	e.reg.Built = true
	return d.saveLocked(ctx, e)
}

// enable saves e enabled, searched by words only when words is set, and
// opens its index for that, reopening one opened otherwise.
func (d *Directories) enable(ctx context.Context, e *directory, words bool) (*Index, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.enableLocked(ctx, e, words)
}

// enableLocked is enable for callers that hold mu.
func (d *Directories) enableLocked(ctx context.Context, e *directory, words bool) (*Index, error) {
	if d.closed {
		return nil, errClosed
	}
	e.reg.Enabled, e.reg.Declined, e.reg.Words, e.postponed = true, false, words, false
	if err := d.saveLocked(ctx, e); err != nil {
		return nil, err
	}
	if e.idx != nil && e.idx.cfg.WordsOnly != words {
		d.closeIndexLocked(e)
	}
	if e.idx == nil {
		if err := d.openLocked(e, 0); err != nil {
			return nil, err
		}
	}
	e.idx.hurry()
	return e.idx, nil
}

// openLocked opens e's index, which reads storage after delay. Callers
// hold mu.
func (d *Directories) openLocked(e *directory, delay time.Duration) error {
	root, err := workspaceapi.CurrentUserHostURI(e.reg.Path)
	if err != nil {
		return err
	}
	fsys, err := d.cfg.FS(e.reg.Path)
	if err != nil {
		return err
	}
	cfg := IndexConfig{
		Root: root, FS: fsys, DB: storageapi.WithPartition(d.base, directoryKey(e.reg.Path, e.reg.Format)),
		Notify: d.cfg.Notify, Schedule: d.cfg.Schedule, Options: d.svc.cfg.Options, Format: e.format,
		Manual: e.format.Ask(), Silent: true, WordsOnly: e.reg.Words, Delay: delay,
	}
	if e.format.Ask() {
		cfg.Quiet = d.cfg.Quiet
	}
	e.idx, e.fs = newIndex(d.svc, cfg), fsys
	go debug.CapturePanicReport(e.idx.run)
	return nil
}

// closeIndexLocked closes e's index and filesystem. Callers hold mu.
func (d *Directories) closeIndexLocked(e *directory) {
	if e.idx == nil {
		return
	}
	_ = e.idx.Close()
	if c, ok := e.fs.(io.Closer); ok {
		_ = c.Close()
	}
	e.idx, e.fs = nil, nil
}

// Enable turns on a directory whose format does not ask and returns at
// once. Its index then reads the directory in the background, by words at
// once and by meaning once the embedding model is downloaded, and answers
// searches from what it has read so far. That indexing is no build: State
// does not report it as Building, and Wait does not wait for it. Enable
// does nothing for a directory that is on already, and opens the index of
// one that Index has yet to turn on, which Index then goes on to build.
func (d *Directories) Enable(ctx context.Context, dir searchapi.Directory) error {
	if f, ok := d.Format(dir.Format); ok && f.Ask() {
		return fmt.Errorf("llmsearch: the %s format asks before it is indexed", f.Name())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	e, err := d.lookupLocked(dir, true)
	if err != nil {
		return err
	}
	if e.idx != nil {
		return nil
	}
	_, err = d.enableLocked(ctx, e, false)
	return err
}

// Reindex empties dir's index and builds it again with pw, after prepare
// unless dir is searched by words only.
func (d *Directories) Reindex(
	ctx context.Context, dir searchapi.Directory, pw repl.ProgressWriter,
	prepare func(context.Context, repl.ProgressWriter) error,
) error {
	e, err := d.begin(dir)
	if err != nil {
		return err
	}
	defer d.end(ctx, e)
	d.mu.Lock()
	idx, words := e.idx, e.reg.Words
	d.mu.Unlock()
	if idx == nil {
		return fmt.Errorf("%w: %s", ErrNoIndex, dir.Path)
	}
	if !words {
		if err := prepare(ctx, pw); err != nil {
			return err
		}
	}
	return idx.build(ctx, pw, true)
}

// Search answers req from dir's index, scanning the directory again first
// in the background when its last scan is old. req.Model must be a
// resolved local model, as for Service.Search. It returns
// searchapi.ErrUnsupported for a model that is not local, and ErrNoIndex
// when dir has no open index.
func (d *Directories) Search(
	ctx context.Context, dir searchapi.Directory, req searchapi.SemanticRequest,
) (iterator.Iterator[searchapi.SemanticResult], searchapi.SemanticStatus, error) {
	if req.Model.Provider != llamacpp.LLMProvider {
		return nil, searchapi.SemanticStatus{}, searchapi.ErrUnsupported
	}
	idx, ok := d.index(dir)
	if !ok {
		return nil, searchapi.SemanticStatus{}, fmt.Errorf("%w: %s", ErrNoIndex, dir.Path)
	}
	if last := idx.LastScan(); !last.IsZero() && time.Since(last) > searchRescanAge {
		idx.Rescan()
	}
	hits, st, err := idx.search(ctx, req)
	if err != nil {
		return nil, searchapi.SemanticStatus{}, err
	}
	return iterator.FromSlice(hits), st, nil
}

func (d *Directories) index(dir searchapi.Directory) (*Index, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, err := d.lookupLocked(dir, false)
	if err != nil || e == nil || e.idx == nil {
		return nil, false
	}
	return e.idx, true
}

// Status describes dir's index, if it is open.
func (d *Directories) Status(dir searchapi.Directory) (Status, bool) {
	idx, ok := d.index(dir)
	if !ok {
		return Status{}, false
	}
	return idx.Status(), true
}

// Remove drops dir's index and forgets dir, with the user's Never.
func (d *Directories) Remove(ctx context.Context, dir searchapi.Directory) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, err := d.lookupLocked(dir, false)
	if err != nil {
		return err
	}
	if e == nil {
		return fmt.Errorf("%w: %s", ErrNoIndex, dir.Path)
	}
	if e.building {
		return ErrDirectoryBusy
	}
	key := directoryKey(e.reg.Path, e.reg.Format)
	d.closeIndexLocked(e)
	db, err := d.base.Partition(key)
	if err != nil {
		return fmt.Errorf("llmsearch: partition %q: %w", key, err)
	}
	err = dropIndex(ctx, db)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := d.registry.Delete(ctx, key); err != nil {
		return fmt.Errorf("llmsearch: forget directory %s: %w", e.reg.Path, err)
	}
	delete(d.dirs, key)
	d.wakeLocked()
	return nil
}

// List describes every known directory, by path.
func (d *Directories) List() []DirectoryInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]DirectoryInfo, 0, len(d.dirs))
	for _, e := range d.dirs {
		info := DirectoryInfo{
			Directory: searchapi.Directory{Path: e.reg.Path, Format: e.reg.Format, Title: e.reg.Title},
			State:     e.stateLocked(),
		}
		if e.idx != nil {
			info.Status = e.idx.Status()
		}
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b DirectoryInfo) int {
		return cmp.Or(cmp.Compare(a.Directory.Path, b.Directory.Path), cmp.Compare(a.Directory.Format, b.Directory.Format))
	})
	return out
}

// Close closes every index. It is safe to call more than once.
func (d *Directories) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.cancel()
	for _, e := range d.dirs {
		d.closeIndexLocked(e)
	}
	d.wakeLocked()
	d.mu.Unlock()
	<-d.ticking
	d.svc.removeDirectories(d)
	return errors.Join(d.registry.Close(), d.base.Close())
}
