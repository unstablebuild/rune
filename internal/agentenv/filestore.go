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

package agentenv

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// DefaultMaxDocumentBytes bounds the text, and separately the items,
	// of one document. A larger result keeps its head and says so.
	DefaultMaxDocumentBytes = 64 << 20
	// DefaultMaxDialogueBytes bounds what one dialogue keeps. Past it,
	// the content of its oldest documents expires.
	DefaultMaxDialogueBytes = 512 << 20
	// maxCachedCatalogs bounds the catalogs a FileStore keeps in memory.
	maxCachedCatalogs = 64
	offsetSize        = 8
)

// FileStore is a Store that keeps each dialogue's documents in a
// directory of its own: for document dN, the text in N.txt, the end of
// each of its lines as a big-endian uint64 in N.lines, its items as JSON
// lines in N.items with their ends in N.iidx, and its descriptor in
// N.json, which is written last, so that a document is visible only once
// it is whole. A text left without a descriptor, as when Rune stops while
// storing it, is recovered as a partial document. Symbol handles live in
// sN.json and blobs in blobs/<hash>.
//
// Forks link the files of the documents they inherit rather than copying
// them, so that a payload lives as long as any dialogue that reaches it.
// A FileStore is safe for concurrent use.
type FileStore struct {
	dirFor      func(dialogue string) string
	maxDoc      int64
	maxDialogue int64
	now         func() time.Time

	mu       sync.Mutex
	catalogs map[string]*catalog
	lru      []string
}

// FileStoreOption configures a FileStore.
type FileStoreOption func(*FileStore)

// WithLimits sets the most bytes one document and one dialogue keep.
// Non-positive values keep the defaults.
func WithLimits(document, dialogue int64) FileStoreOption {
	return func(s *FileStore) {
		if document > 0 {
			s.maxDoc = document
		}
		if dialogue > 0 {
			s.maxDialogue = dialogue
		}
	}
}

// WithClock sets the clock that stamps documents.
func WithClock(now func() time.Time) FileStoreOption {
	return func(s *FileStore) { s.now = now }
}

// NewFileStore returns a FileStore that keeps the documents of a dialogue
// in dirFor(dialogue), creating it when it first stores one.
func NewFileStore(dirFor func(dialogue string) string, opts ...FileStoreOption) *FileStore {
	s := &FileStore{
		dirFor:      dirFor,
		maxDoc:      DefaultMaxDocumentBytes,
		maxDialogue: DefaultMaxDialogueBytes,
		now:         time.Now,
		catalogs:    make(map[string]*catalog),
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

var _ Store = (*FileStore)(nil)

type catalog struct {
	mu      sync.Mutex
	dir     string
	docs    []Descriptor
	byID    map[string]int
	next    int
	symbols []Symbol
	nextSym int
	bytes   int64
}

func (c *catalog) path(n int, ext string) string {
	return filepath.Join(c.dir, strconv.Itoa(n)+ext)
}

func (c *catalog) symbolPath(n int) string {
	return filepath.Join(c.dir, SymbolPrefix+strconv.Itoa(n)+".json")
}

func (c *catalog) blobPath(hash string) string {
	return filepath.Join(c.dir, "blobs", hash)
}

// catalog returns the loaded catalog of dialogue. A cached catalog whose
// directory was removed behind the store's back, as by deleting its
// dialogue, is loaded again.
func (s *FileStore) catalog(dialogue string) (*catalog, error) {
	if dialogue == "" {
		return nil, errors.New("documents need a dialogue")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.catalogs[dialogue]; ok {
		c.mu.Lock()
		stale := len(c.docs)+len(c.symbols) > 0 && !exists(c.dir)
		c.mu.Unlock()
		if !stale {
			s.touch(dialogue)
			return c, nil
		}
	}
	c, err := s.load(s.dirFor(dialogue))
	if err != nil {
		return nil, err
	}
	s.catalogs[dialogue] = c
	s.touch(dialogue)
	for len(s.lru) > maxCachedCatalogs {
		delete(s.catalogs, s.lru[0])
		s.lru = s.lru[1:]
	}
	return c, nil
}

func (s *FileStore) touch(dialogue string) {
	if i := slices.Index(s.lru, dialogue); i >= 0 {
		s.lru = slices.Delete(s.lru, i, i+1)
	}
	s.lru = append(s.lru, dialogue)
}

func (s *FileStore) forget(dialogue string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.catalogs, dialogue)
	if i := slices.Index(s.lru, dialogue); i >= 0 {
		s.lru = slices.Delete(s.lru, i, i+1)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (s *FileStore) load(dir string) (*catalog, error) {
	c := &catalog{dir: dir, byID: make(map[string]int), next: 1, nextSym: 1}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read documents: %w", err)
	}
	described := make(map[int]bool)
	var texts []int
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == "next":
			c.next = max(c.next, readCounter(filepath.Join(dir, name)))
		case name == "nextsym":
			c.nextSym = max(c.nextSym, readCounter(filepath.Join(dir, name)))
		case strings.HasPrefix(name, SymbolPrefix) && strings.HasSuffix(name, ".json"):
			n, ok := ParseSymbolID(strings.TrimSuffix(name, ".json"))
			if !ok {
				continue
			}
			var sym Symbol
			if err := readJSON(filepath.Join(dir, name), &sym); err != nil {
				continue
			}
			c.symbols = append(c.symbols, sym)
			c.nextSym = max(c.nextSym, n+1)
		case strings.HasSuffix(name, ".json"):
			n, err := strconv.Atoi(strings.TrimSuffix(name, ".json"))
			if err != nil || n <= 0 {
				continue
			}
			var d Descriptor
			if err := readJSON(filepath.Join(dir, name), &d); err != nil || d.Version > DescriptorVersion {
				continue
			}
			described[n] = true
			c.docs = append(c.docs, d)
			c.next = max(c.next, n+1)
		case strings.HasSuffix(name, ".txt"):
			if n, err := strconv.Atoi(strings.TrimSuffix(name, ".txt")); err == nil && n > 0 {
				texts = append(texts, n)
			}
		}
	}
	for _, n := range texts {
		c.next = max(c.next, n+1)
		if described[n] {
			continue
		}
		if d, err := s.recover(c, n); err == nil {
			c.docs = append(c.docs, d)
		}
	}
	var adopted []*fileStream
	for i, d := range c.docs {
		if !d.Streaming {
			continue
		}
		n, _ := ParseDocumentID(d.ID)
		if v, ok := openStreams.Load(c.path(n, ".json")); ok {
			st := v.(*fileStream)
			if st.s == s {
				adopted = append(adopted, st)
			}
			c.docs[i] = st.Descriptor()
		} else if rd, err := s.recoverStream(c, n, d); err == nil {
			c.docs[i] = rd
		}
	}
	slices.SortFunc(c.docs, func(a, b Descriptor) int {
		na, _ := ParseDocumentID(a.ID)
		nb, _ := ParseDocumentID(b.ID)
		return na - nb
	})
	slices.SortFunc(c.symbols, func(a, b Symbol) int {
		na, _ := ParseSymbolID(a.ID)
		nb, _ := ParseSymbolID(b.ID)
		return na - nb
	})
	for i, d := range c.docs {
		c.byID[d.ID] = i
		if d.Readable() == nil {
			c.bytes += d.Bytes + d.ItemBytes
		}
	}
	// The streams this store writes go on growing in the catalog that
	// replaces the one they were opened in.
	for _, st := range adopted {
		st.adopt(c)
	}
	return c, nil
}

// recover describes the text of document n, which has no descriptor
// because storing it did not finish.
func (s *FileStore) recover(c *catalog, n int) (Descriptor, error) {
	b, err := os.ReadFile(c.path(n, ".txt"))
	if err != nil {
		return Descriptor{}, err
	}
	if err := writeLineIndex(c.path(n, ".lines"), b); err != nil {
		return Descriptor{}, err
	}
	created := s.now()
	if info, err := os.Stat(c.path(n, ".txt")); err == nil {
		created = info.ModTime()
	}
	sum := sha256.Sum256(b)
	d := Descriptor{
		ID:      DocumentID(n),
		Version: DescriptorVersion,
		Kind:    KindText,
		Title:   "recovered document",
		Bytes:   int64(len(b)),
		Lines:   countLines(b),
		Hash:    hex.EncodeToString(sum[:]),
		Partial: "Rune stopped before the document was stored completely",
		Created: created,
		Origin:  Origin{Time: created},
	}
	_ = os.Remove(c.path(n, ".items"))
	_ = os.Remove(c.path(n, ".iidx"))
	if err := writeJSONAtomic(c.path(n, ".json"), d); err != nil {
		return Descriptor{}, err
	}
	return d, nil
}

// recoverStream ends the stream d, document n, which no stream of this
// process writes anymore: Rune stopped while its producer wrote it. Its
// text is what was written; a process it records is lost.
func (s *FileStore) recoverStream(c *catalog, n int, d Descriptor) (Descriptor, error) {
	b, err := os.ReadFile(c.path(n, ".txt"))
	if err != nil {
		return Descriptor{}, err
	}
	if err := writeLineIndex(c.path(n, ".lines"), b); err != nil {
		return Descriptor{}, err
	}
	sum := sha256.Sum256(b)
	d.Bytes, d.Lines, d.Hash = int64(len(b)), countLines(b), hex.EncodeToString(sum[:])
	d.Streaming = false
	d.Partial = "Rune stopped while this was written: it holds what was written until then"
	if d.Process != nil && d.Process.State == ProcessRunning {
		p := *d.Process
		p.State = ProcessLost
		d.Process = &p
		d.Partial = "Rune stopped while the command ran: this is its output until then, " +
			"and whether it went on is unknown"
	}
	if err := writeJSONAtomic(c.path(n, ".json"), d); err != nil {
		return Descriptor{}, err
	}
	return d, nil
}

// openStreams holds the streams this process writes, by the path of their
// descriptor, so that a store that loads a dialogue another store of the
// process writes to does not take its streams for abandoned ones.
var openStreams sync.Map

// fileStream is a Stream of a FileStore.
type fileStream struct {
	s *FileStore
	c *catalog
	n int

	mu      sync.Mutex
	text    *os.File
	index   *os.File
	hash    hash.Hash
	size    int64
	lines   int
	partial bool
	dropped int64
	closed  bool
}

// OpenStream implements Store.
func (s *FileStore) OpenStream(dialogue string, doc Document) (Stream, error) {
	c, err := s.catalog(dialogue)
	if err != nil {
		return nil, err
	}
	if doc.Kind == "" {
		doc.Kind = KindText
	}
	if !doc.Kind.Indexed() {
		return nil, fmt.Errorf("%s results are not stored", doc.Kind)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create documents dir: %w", err)
	}
	n, text, err := c.reserve()
	if err != nil {
		return nil, err
	}
	index, err := os.OpenFile(c.path(n, ".lines"), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		_ = text.Close()
		return nil, fmt.Errorf("create document index: %w", err)
	}
	now := s.now()
	origin := doc.Origin
	if origin.Time.IsZero() {
		origin.Time = now
	}
	if len(origin.Arguments) > MaxArgumentBytes {
		origin.Arguments = cutText(origin.Arguments, MaxArgumentBytes)
	}
	sum := sha256.Sum256(nil)
	d := Descriptor{
		ID:        DocumentID(n),
		Version:   DescriptorVersion,
		Kind:      doc.Kind,
		Title:     doc.Title,
		Subject:   NormalizeSubject(doc.Subject),
		Hash:      hex.EncodeToString(sum[:]),
		Partial:   cmp.Or(doc.Partial, "it is still being written"),
		IsError:   doc.IsError,
		Origin:    origin,
		Parents:   doc.Parents,
		Spans:     doc.Spans,
		Source:    doc.Source,
		Process:   doc.Process,
		Media:     doc.Media,
		Private:   doc.Private,
		Blobs:     doc.Blobs,
		Created:   now,
		Streaming: true,
	}
	if err := writeJSONAtomic(c.path(n, ".json"), d); err != nil {
		_ = text.Close()
		_ = index.Close()
		return nil, err
	}
	c.byID[d.ID] = len(c.docs)
	c.docs = append(c.docs, d)
	st := &fileStream{s: s, c: c, n: n, text: text, index: index, hash: sha256.New()}
	openStreams.Store(c.path(n, ".json"), st)
	return st, nil
}

// Write implements Stream.
func (st *fileStream) Write(p []byte) (int, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed || len(p) == 0 {
		return len(p), nil
	}
	keep := p
	if room := st.s.maxDoc - st.size; int64(len(keep)) > room {
		keep = keep[:max(room, 0)]
		st.dropped += int64(len(p) - len(keep))
	}
	if len(keep) == 0 {
		return len(p), nil
	}
	if _, err := st.text.Write(keep); err != nil {
		st.dropped += int64(len(keep))
		return len(p), nil
	}
	var ends bytes.Buffer
	var off [offsetSize]byte
	for i, b := range keep {
		if b == '\n' {
			binary.BigEndian.PutUint64(off[:], uint64(st.size+int64(i)+1))
			ends.Write(off[:])
			st.lines++
		}
	}
	_, _ = st.index.Write(ends.Bytes())
	st.hash.Write(keep)
	st.size += int64(len(keep))
	st.partial = keep[len(keep)-1] != '\n'
	st.c.mu.Lock()
	if i, ok := st.c.byID[DocumentID(st.n)]; ok {
		d := &st.c.docs[i]
		d.Bytes, d.Lines, d.Hash = st.size, st.lineCount(), hex.EncodeToString(st.hash.Sum(nil))
		st.c.bytes += int64(len(keep))
	}
	st.c.mu.Unlock()
	return len(p), nil
}

func (st *fileStream) lineCount() int {
	if st.partial {
		return st.lines + 1
	}
	return st.lines
}

// adopt makes st write to c, a catalog loaded in place of st's own. It
// takes st's descriptor again under st.mu, so a write made since c was
// loaded is not lost when st leaves its old catalog.
func (st *fileStream) adopt(c *catalog) {
	st.mu.Lock()
	defer st.mu.Unlock()
	d := st.Descriptor()
	c.mu.Lock()
	defer c.mu.Unlock()
	i := c.byID[d.ID]
	if old := c.docs[i]; old.Readable() == nil {
		c.bytes -= old.Bytes + old.ItemBytes
	}
	if d.Readable() == nil {
		c.bytes += d.Bytes + d.ItemBytes
	}
	c.docs[i] = d
	st.c = c
}

// Descriptor implements Stream.
func (st *fileStream) Descriptor() Descriptor {
	st.c.mu.Lock()
	defer st.c.mu.Unlock()
	return st.c.docs[st.c.byID[DocumentID(st.n)]]
}

// Close implements Stream.
func (st *fileStream) Close(final Document) (Descriptor, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return st.Descriptor(), nil
	}
	st.closed = true
	defer openStreams.Delete(st.c.path(st.n, ".json"))
	errs := []error{st.text.Close(), st.index.Close()}
	var items [][]byte
	var itemBytes int64
	for _, it := range final.Items {
		b, err := encodeItem(it)
		if err != nil || itemBytes+int64(len(b))+1 > st.s.maxDoc {
			break
		}
		items = append(items, b)
		itemBytes += int64(len(b)) + 1
	}
	if len(items) > 0 {
		errs = append(errs, writeItems(st.c.path(st.n, ".items"), st.c.path(st.n, ".iidx"), items))
	}
	partial := final.Partial
	if st.dropped > 0 {
		partial = JoinReasons(partial,
			fmt.Sprintf("the store kept the first %d bytes and dropped %d", st.size, st.dropped))
	}
	st.c.mu.Lock()
	defer st.c.mu.Unlock()
	i := st.c.byID[DocumentID(st.n)]
	d := &st.c.docs[i]
	d.Streaming = false
	d.Partial = partial
	d.IsError = d.IsError || final.IsError
	if final.Process != nil {
		d.Process = final.Process
	}
	if final.Title != "" {
		d.Title = final.Title
	}
	if final.Subject != "" {
		d.Subject = NormalizeSubject(final.Subject)
	}
	if len(items) > 0 {
		d.Items, d.ItemBytes = len(items), itemBytes
		st.c.bytes += itemBytes
	}
	errs = append(errs, writeJSONAtomic(st.c.path(st.n, ".json"), *d))
	if err := errors.Join(errs...); err != nil {
		return *d, fmt.Errorf("close document %s: %w", d.ID, err)
	}
	return *d, nil
}

// Put implements Store.
func (s *FileStore) Put(dialogue string, doc Document) (Descriptor, error) {
	c, err := s.catalog(dialogue)
	if err != nil {
		return Descriptor{}, err
	}
	return s.put(c, doc)
}

func (s *FileStore) put(c *catalog, doc Document) (Descriptor, error) {
	if doc.Kind == "" {
		doc.Kind = KindText
	}
	if !doc.Kind.Indexed() {
		return Descriptor{}, fmt.Errorf("%s results are not stored", doc.Kind)
	}
	text := doc.Text
	partial := doc.Partial
	if int64(len(text)) > s.maxDoc {
		kept := cutText(text, int(s.maxDoc))
		partial = JoinReasons(partial,
			fmt.Sprintf("the store kept the first %d of %d bytes", len(kept), len(text)))
		text = kept
	}
	items := make([][]byte, 0, len(doc.Items))
	var itemBytes int64
	for i, it := range doc.Items {
		b, err := encodeItem(it)
		if err != nil {
			return Descriptor{}, fmt.Errorf("encode item %d: %w", i, err)
		}
		if itemBytes+int64(len(b))+1 > s.maxDoc {
			partial = JoinReasons(partial,
				fmt.Sprintf("the store kept the first %d of %d items", len(items), len(doc.Items)))
			break
		}
		items = append(items, b)
		itemBytes += int64(len(b)) + 1
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return Descriptor{}, fmt.Errorf("create documents dir: %w", err)
	}
	n, f, err := c.reserve()
	if err != nil {
		return Descriptor{}, err
	}
	_, werr := f.WriteString(text)
	if err := errors.Join(werr, f.Close()); err != nil {
		return Descriptor{}, fmt.Errorf("write document: %w", err)
	}
	if err := writeLineIndex(c.path(n, ".lines"), []byte(text)); err != nil {
		return Descriptor{}, err
	}
	if len(items) > 0 {
		if err := writeItems(c.path(n, ".items"), c.path(n, ".iidx"), items); err != nil {
			return Descriptor{}, err
		}
	}
	now := s.now()
	origin := doc.Origin
	if origin.Time.IsZero() {
		origin.Time = now
	}
	if len(origin.Arguments) > MaxArgumentBytes {
		origin.Arguments = cutText(origin.Arguments, MaxArgumentBytes)
	}
	sum := sha256.Sum256([]byte(text))
	d := Descriptor{
		ID:        DocumentID(n),
		Version:   DescriptorVersion,
		Kind:      doc.Kind,
		Title:     doc.Title,
		Subject:   NormalizeSubject(doc.Subject),
		Bytes:     int64(len(text)),
		Lines:     countLines([]byte(text)),
		Items:     len(items),
		ItemBytes: itemBytes,
		Hash:      hex.EncodeToString(sum[:]),
		Partial:   partial,
		IsError:   doc.IsError,
		Origin:    origin,
		Parents:   doc.Parents,
		Spans:     doc.Spans,
		Source:    doc.Source,
		Process:   doc.Process,
		Media:     doc.Media,
		Private:   doc.Private,
		Blobs:     doc.Blobs,
		Created:   now,
	}
	if err := writeJSONAtomic(c.path(n, ".json"), d); err != nil {
		return Descriptor{}, err
	}
	c.byID[d.ID] = len(c.docs)
	c.docs = append(c.docs, d)
	c.bytes += d.Bytes + d.ItemBytes
	s.evict(c)
	return d, nil
}

// reserve creates the text file of the next free document number. It
// creates it exclusively, so that two stores sharing a directory never
// take the same number.
func (c *catalog) reserve() (int, *os.File, error) {
	for range 1000 {
		n := c.next
		c.next++
		f, err := os.OpenFile(c.path(n, ".txt"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return 0, nil, fmt.Errorf("create document: %w", err)
		}
		return n, f, nil
	}
	return 0, nil, errors.New("create document: no free document number")
}

// evict expires the content of the oldest documents until the dialogue
// fits its cap. The newest document always stays.
func (s *FileStore) evict(c *catalog) {
	for i := 0; c.bytes > s.maxDialogue && i < len(c.docs)-1; i++ {
		d := &c.docs[i]
		if d.Readable() != nil || d.Streaming {
			continue
		}
		d.Expired = true
		_ = c.dropContent(d)
	}
}

// dropContent removes the content of d, which its fields say why, and
// publishes the descriptor that says so.
func (c *catalog) dropContent(d *Descriptor) error {
	n, _ := ParseDocumentID(d.ID)
	for _, ext := range []string{".txt", ".lines", ".items", ".iidx"} {
		_ = os.Remove(c.path(n, ext))
	}
	c.bytes -= d.Bytes + d.ItemBytes
	return writeJSONAtomic(c.path(n, ".json"), *d)
}

// Withhold implements Store.
func (s *FileStore) Withhold(dialogue, id, reason string) error {
	c, err := s.catalog(dialogue)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	i, ok := c.byID[strings.TrimSpace(id)]
	if !ok {
		return fmt.Errorf("document %q: %w", id, ErrNotFound)
	}
	d := &c.docs[i]
	if d.Withheld != "" {
		return nil
	}
	wasReadable := d.Readable() == nil
	d.Withheld = cmp.Or(strings.TrimSpace(reason), "withheld")
	if !wasReadable {
		n, _ := ParseDocumentID(d.ID)
		return writeJSONAtomic(c.path(n, ".json"), *d)
	}
	return c.dropContent(d)
}

func (s *FileStore) descriptor(dialogue, id string) (*catalog, Descriptor, error) {
	c, err := s.catalog(dialogue)
	if err != nil {
		return nil, Descriptor{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	i, ok := c.byID[strings.TrimSpace(id)]
	if !ok {
		return nil, Descriptor{}, fmt.Errorf("document %q: %w", id, ErrNotFound)
	}
	return c, c.docs[i], nil
}

// Get implements Store.
func (s *FileStore) Get(dialogue, id string) (Descriptor, error) {
	_, d, err := s.descriptor(dialogue, id)
	return d, err
}

// SetSubject implements Store.
func (s *FileStore) SetSubject(dialogue, id, subject string) (Descriptor, error) {
	c, err := s.catalog(dialogue)
	if err != nil {
		return Descriptor{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	i, ok := c.byID[strings.TrimSpace(id)]
	if !ok {
		return Descriptor{}, fmt.Errorf("document %q: %w", id, ErrNotFound)
	}
	d := c.docs[i]
	d.Subject = NormalizeSubject(subject)
	n, _ := ParseDocumentID(d.ID)
	if err := writeJSONAtomic(c.path(n, ".json"), d); err != nil {
		return Descriptor{}, err
	}
	c.docs[i] = d
	return d, nil
}

// List implements Store.
func (s *FileStore) List(dialogue string) ([]Descriptor, error) {
	c, err := s.catalog(dialogue)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.docs), nil
}

// ByCall implements Store.
func (s *FileStore) ByCall(dialogue, callID string) ([]Descriptor, error) {
	docs, err := s.List(dialogue)
	if err != nil {
		return nil, err
	}
	var out []Descriptor
	for _, d := range docs {
		if callID != "" && d.Origin.CallID == callID {
			out = append(out, d)
		}
	}
	return out, nil
}

// Usage returns how many documents dialogue has and the bytes of content
// it keeps.
func (s *FileStore) Usage(dialogue string) (int, int64, error) {
	c, err := s.catalog(dialogue)
	if err != nil {
		return 0, 0, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.docs), c.bytes, nil
}

// ReadLines implements Store.
func (s *FileStore) ReadLines(dialogue, id string, from, to int) ([]string, error) {
	c, d, err := s.descriptor(dialogue, id)
	if err != nil {
		return nil, err
	}
	if err := d.Readable(); err != nil {
		return nil, err
	}
	first := d.FirstLine()
	a, b := max(from-first+1, 1), min(to-first+1, d.Lines)
	if a > b {
		return nil, nil
	}
	n, _ := ParseDocumentID(d.ID)
	start, end, err := lineRange(c.path(n, ".lines"), a, b, d.Bytes)
	if err != nil {
		return nil, err
	}
	raw, err := readRange(c.path(n, ".txt"), start, end)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	return lines, nil
}

// ReadBytes implements Store.
func (s *FileStore) ReadBytes(dialogue, id string, offset int64, limit int) (string, int64, error) {
	c, d, err := s.descriptor(dialogue, id)
	if err != nil {
		return "", 0, err
	}
	if err := d.Readable(); err != nil {
		return "", d.Bytes, err
	}
	n, _ := ParseDocumentID(d.ID)
	total := d.Bytes
	start := min(max(offset, 0), total)
	end := total
	if limit > 0 && start+int64(limit) < total {
		end = start + int64(limit)
	}
	// The window reaches a few bytes past both ends, to find the
	// character boundaries nearest to them.
	winEnd := min(end+utf8.UTFMax, total)
	b, err := readRange(c.path(n, ".txt"), start, winEnd)
	if err != nil {
		return "", total, err
	}
	i := 0
	for i < len(b) && !utf8.RuneStart(b[i]) {
		i++
	}
	j := int(end - start)
	if end < total {
		for j > i && !utf8.RuneStart(b[j]) {
			j--
		}
	}
	if j < i {
		j = i
	}
	return string(b[i:j]), total, nil
}

// LineSpan implements Store.
func (s *FileStore) LineSpan(dialogue, id string, n int) (int64, int64, error) {
	c, d, err := s.descriptor(dialogue, id)
	if err != nil {
		return 0, 0, err
	}
	if err := d.Readable(); err != nil {
		return 0, 0, err
	}
	i := n - d.FirstLine() + 1
	if i < 1 || i > d.Lines {
		return 0, 0, fmt.Errorf("document %s has no line %d", d.ID, n)
	}
	num, _ := ParseDocumentID(d.ID)
	start, end, err := lineRange(c.path(num, ".lines"), i, i, d.Bytes)
	if err != nil {
		return 0, 0, err
	}
	if end > start && end <= d.Bytes {
		if b, err := readRange(c.path(num, ".txt"), end-1, end); err == nil && b[0] == '\n' {
			end--
		}
	}
	return start, end, nil
}

// ReadItems implements Store.
func (s *FileStore) ReadItems(dialogue, id string, offset, limit int) ([]json.RawMessage, error) {
	c, d, err := s.descriptor(dialogue, id)
	if err != nil {
		return nil, err
	}
	if err := d.Readable(); err != nil {
		return nil, err
	}
	offset = max(offset, 0)
	end := d.Items
	if limit > 0 {
		end = min(offset+limit, d.Items)
	}
	if offset >= end {
		return nil, nil
	}
	n, _ := ParseDocumentID(d.ID)
	start, stop, err := lineRange(c.path(n, ".iidx"), offset+1, end, d.ItemBytes)
	if err != nil {
		return nil, err
	}
	raw, err := readRange(c.path(n, ".items"), start, stop)
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, end-offset)
	for line := range bytes.SplitSeq(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n")) {
		out = append(out, json.RawMessage(line))
	}
	return out, nil
}

// PutSymbol implements Store.
func (s *FileStore) PutSymbol(dialogue string, sym Symbol) (Symbol, error) {
	c, err := s.catalog(dialogue)
	if err != nil {
		return Symbol{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, o := range c.symbols {
		if o.sameAs(sym) {
			return o, nil
		}
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return Symbol{}, fmt.Errorf("create documents dir: %w", err)
	}
	n := c.nextSym
	c.nextSym++
	sym.ID = SymbolID(n)
	if sym.Created.IsZero() {
		sym.Created = s.now()
	}
	if err := writeJSONAtomic(c.symbolPath(n), sym); err != nil {
		return Symbol{}, err
	}
	c.symbols = append(c.symbols, sym)
	return sym, nil
}

// Symbol implements Store.
func (s *FileStore) Symbol(dialogue, id string) (Symbol, error) {
	c, err := s.catalog(dialogue)
	if err != nil {
		return Symbol{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	id = strings.TrimSpace(id)
	for _, sym := range c.symbols {
		if sym.ID == id {
			return sym, nil
		}
	}
	return Symbol{}, fmt.Errorf("symbol %q: %w", id, ErrNotFound)
}

// PutBlob implements Store.
func (s *FileStore) PutBlob(dialogue string, data []byte) (string, error) {
	c, err := s.catalog(dialogue)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	c.mu.Lock()
	defer c.mu.Unlock()
	path := c.blobPath(hash)
	if exists(path) {
		return hash, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("create blobs dir: %w", err)
	}
	if err := writeFileAtomic(path, data); err != nil {
		return "", err
	}
	return hash, nil
}

// Blob implements Store.
func (s *FileStore) Blob(dialogue, hash string) ([]byte, error) {
	if _, err := hex.DecodeString(hash); err != nil || len(hash) != sha256.Size*2 {
		return nil, fmt.Errorf("blob %q: %w", hash, ErrNotFound)
	}
	c, err := s.catalog(dialogue)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(c.blobPath(hash))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("blob %q: %w", hash, ErrNotFound)
	}
	return b, err
}

// Import implements Store.
func (s *FileStore) Import(to, from, callID string, ids []string) ([]Descriptor, error) {
	if to == from {
		return nil, errors.New("a dialogue cannot import its own documents")
	}
	out := make([]Descriptor, 0, len(ids))
	for _, id := range ids {
		d, err := s.Get(from, id)
		if err != nil {
			return out, err
		}
		if d.Private {
			return out, fmt.Errorf("document %s is private to its conversation", d.ID)
		}
		if err := d.Readable(); err != nil {
			return out, err
		}
		text, _, err := s.ReadBytes(from, d.ID, 0, 0)
		if err != nil {
			return out, err
		}
		raw, err := s.ReadItems(from, d.ID, 0, 0)
		if err != nil {
			return out, err
		}
		items := make([]any, len(raw))
		for i, r := range raw {
			items[i] = r
		}
		for _, h := range d.Blobs {
			b, err := s.Blob(from, h)
			if err != nil {
				return out, err
			}
			if _, err := s.PutBlob(to, b); err != nil {
				return out, err
			}
		}
		origin := d.Origin
		origin.ImportedFrom = from + "/" + d.ID
		origin.CallID = callID
		nd, err := s.Put(to, Document{
			Kind:    d.Kind,
			Title:   d.Title,
			Subject: d.Subject,
			Text:    text,
			Items:   items,
			Partial: d.Partial,
			IsError: d.IsError,
			Origin:  origin,
			Source:  d.Source,
			Process: d.Process,
			Media:   d.Media,
			Blobs:   d.Blobs,
		})
		if err != nil {
			return out, err
		}
		out = append(out, nd)
	}
	return out, nil
}

// Fork implements Store.
func (s *FileStore) Fork(from, to string, keep func(callID string) bool) error {
	if from == to {
		return errors.New("a dialogue cannot fork into itself")
	}
	src, err := s.catalog(from)
	if err != nil {
		return err
	}
	dst, err := s.catalog(to)
	if err != nil {
		return err
	}
	src.mu.Lock()
	docs := slices.Clone(src.docs)
	symbols := slices.Clone(src.symbols)
	next, nextSym := src.next, src.nextSym
	src.mu.Unlock()

	dst.mu.Lock()
	defer func() {
		dst.mu.Unlock()
		s.forget(to)
	}()
	if err := os.MkdirAll(dst.dir, 0o700); err != nil {
		return fmt.Errorf("create documents dir: %w", err)
	}
	for _, d := range docs {
		if _, ok := dst.byID[d.ID]; ok || !keep(d.Origin.CallID) {
			continue
		}
		n, _ := ParseDocumentID(d.ID)
		if d.Streaming {
			// A stream goes on growing in its dialogue only: the copy holds
			// what it held then.
			if err := snapshotStream(src, dst, n, &d); err != nil {
				return err
			}
			if err := writeJSONAtomic(dst.path(n, ".json"), d); err != nil {
				return err
			}
			continue
		}
		for _, ext := range []string{".txt", ".lines", ".items", ".iidx"} {
			if err := linkOrCopy(src.path(n, ext), dst.path(n, ext)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		for _, h := range d.Blobs {
			if err := os.MkdirAll(filepath.Dir(dst.blobPath(h)), 0o700); err != nil {
				return err
			}
			if err := linkOrCopy(src.blobPath(h), dst.blobPath(h)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if err := writeJSONAtomic(dst.path(n, ".json"), d); err != nil {
			return err
		}
	}
	for _, sym := range symbols {
		if !keep(sym.CallID) {
			continue
		}
		n, _ := ParseSymbolID(sym.ID)
		if !exists(dst.symbolPath(n)) {
			if err := writeJSONAtomic(dst.symbolPath(n), sym); err != nil {
				return err
			}
		}
	}
	if err := writeFileAtomic(filepath.Join(dst.dir, "nextsym"), []byte(strconv.Itoa(max(nextSym, dst.nextSym)))); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dst.dir, "next"), []byte(strconv.Itoa(max(next, dst.next))))
}

func readCounter(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

// snapshotStream copies to dst what document n of src, a stream d
// describes, holds now, and makes d describe the copy: a document that
// no longer grows.
func snapshotStream(src, dst *catalog, n int, d *Descriptor) error {
	b, err := readRange(src.path(n, ".txt"), 0, d.Bytes)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(dst.path(n, ".txt"), b); err != nil {
		return err
	}
	if err := writeLineIndex(dst.path(n, ".lines"), b); err != nil {
		return err
	}
	d.Streaming = false
	d.Partial = JoinReasons(d.Partial, "this copy holds what was written when the conversation was copied")
	return nil
}

// Delete implements Store.
func (s *FileStore) Delete(dialogue string) error {
	c, err := s.catalog(dialogue)
	if err != nil {
		return err
	}
	c.mu.Lock()
	err = os.RemoveAll(c.dir)
	c.mu.Unlock()
	s.forget(dialogue)
	if err != nil {
		return fmt.Errorf("delete documents: %w", err)
	}
	return nil
}

// JoinReasons joins the reasons a document is partial.
func JoinReasons(reasons ...string) string {
	var out []string
	for _, r := range reasons {
		if r = strings.TrimSpace(r); r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return strings.Join(out, "; ")
}

// cutText returns the longest prefix of s of at most n bytes that ends at
// a line break, or at a character boundary when the first line alone is
// longer than n.
func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if i := strings.LastIndexByte(s[:n], '\n'); i >= 0 {
		return s[:i+1]
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func countLines(b []byte) int {
	n := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n
}

func encodeItem(v any) ([]byte, error) {
	if raw, ok := v.(json.RawMessage); ok {
		var buf bytes.Buffer
		if err := json.Compact(&buf, raw); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// writeLineIndex writes the end offset of each line of text to path.
func writeLineIndex(path string, text []byte) error {
	var buf bytes.Buffer
	var off [offsetSize]byte
	end := 0
	for end < len(text) {
		i := bytes.IndexByte(text[end:], '\n')
		if i < 0 {
			end = len(text)
		} else {
			end += i + 1
		}
		binary.BigEndian.PutUint64(off[:], uint64(end))
		buf.Write(off[:])
	}
	return writeFileAtomic(path, buf.Bytes())
}

func writeItems(dataPath, idxPath string, items [][]byte) error {
	var data, idx bytes.Buffer
	var off [offsetSize]byte
	for _, it := range items {
		data.Write(it)
		data.WriteByte('\n')
		binary.BigEndian.PutUint64(off[:], uint64(data.Len()))
		idx.Write(off[:])
	}
	if err := writeFileAtomic(dataPath, data.Bytes()); err != nil {
		return err
	}
	return writeFileAtomic(idxPath, idx.Bytes())
}

// lineRange returns the byte range of entries a through b, 1-based and
// inclusive, of the index at path. An entry past the index's last ends at
// total: the last line of a stream has no entry until it ends with a line
// break.
func lineRange(path string, a, b int, total int64) (int64, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, fmt.Errorf("open index: %w", err)
	}
	defer func() { _ = f.Close() }()
	read := func(i int) (int64, error) {
		if i == 0 {
			return 0, nil
		}
		var buf [offsetSize]byte
		_, err := f.ReadAt(buf[:], int64(i-1)*offsetSize)
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return 0, fmt.Errorf("read index: %w", err)
		}
		return int64(binary.BigEndian.Uint64(buf[:])), nil
	}
	start, err := read(a - 1)
	if err != nil {
		return 0, 0, err
	}
	end, err := read(b)
	if err != nil {
		return 0, 0, err
	}
	return start, end, nil
}

func readRange(path string, from, to int64) ([]byte, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrExpired
	}
	if err != nil {
		return nil, fmt.Errorf("open document: %w", err)
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, to-from)
	if _, err := f.ReadAt(buf, from); err != nil {
		return nil, fmt.Errorf("read document: %w", err)
	}
	return buf, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSONAtomic(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

func writeFileAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(path), err)
	}
	w := bufio.NewWriter(tmp)
	_, err = w.Write(b)
	if err = errors.Join(err, w.Flush(), tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return nil
}

// linkOrCopy makes dst name the content of src: a hard link where the
// file system allows one, a copy otherwise.
func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil || errors.Is(err, fs.ErrExist) {
		return nil
	} else if errors.Is(err, fs.ErrNotExist) {
		return err
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeFileAtomic(dst, b)
}
