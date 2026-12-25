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
	"errors"
	"fmt"
	"io"
)

// A Format reads one kind of document for the semantic index: which files are
// documents and how each is cut into the passages that are embedded, matched
// by words and pointed at by results.
type Format interface {
	// Name identifies the format: searchapi.Directory.Format, and the Kind of
	// its results. Code is "code".
	Name() string
	// Fingerprint changes whenever the way documents are cut changes, so that
	// indexes cut the old way are rebuilt.
	Fingerprint() string
	// Noun names the documents in counts: ("file", "files").
	Noun() (one, many string)
	// Skip returns why the file name is not a document, or "". open is only
	// called when the name alone cannot tell.
	Skip(name string, open func() (io.ReadCloser, error)) string
	// Limit is the most bytes of the file name that are read; bigger files
	// are skipped as too big.
	Limit(name string) int64
	// Read cuts the document data at rel into passages. title is the default
	// title, which a format may replace. An error wrapping ErrNotDocument
	// skips the file; any other error fails it.
	Read(rel string, data []byte, title string) (Document, error)
	// QueryTask is the embedding model's task for queries: "code retrieval".
	QueryTask() string
	// Ask reports whether the first search of a directory in this format asks
	// the user before indexing it. Formats that don't ask are small: they are
	// indexed by words at once, and by meaning when the embedding model is
	// already downloaded and llama-server installed.
	Ask() bool
}

// Document is a file read by a Format.
type Document struct {
	// Title is how the model reads where the passages come from.
	Title string
	// Unit is what passage locations count, and the Segment of results:
	// "lines", "cells", "memory".
	Unit string
	// Count is how many Units the document has, and Lines how many lines,
	// when it is text.
	Count, Lines int
	Passages     []Passage
}

// Passage is a stretch of a Document.
type Passage struct {
	Text string
	// First and Last locate the passage in Units, from 1.
	First, Last int
	// Excerpt is the passage in one line for result lists; empty picks one
	// from Text.
	Excerpt string
}

// ErrNotDocument is wrapped by Format.Read errors for files that are skipped
// rather than failed.
var ErrNotDocument = errors.New("llmsearch: not a document")

// definitionFinder is implemented by formats whose results point at where a
// looked-up name is defined.
type definitionFinder interface {
	findsDefinitions()
}

func findsDefinitions(f Format) bool {
	_, ok := f.(definitionFinder)
	return ok
}

// noun is "n files" in f's words.
func noun(f Format, n int) string {
	one, many := f.Noun()
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// CodeFormat reads a workspace's code and its docs, as code search always
// has.
func CodeFormat(opts Options) Format { return codeFormat{opts: opts} }

type codeFormat struct{ opts Options }

func (codeFormat) Name() string           { return kindCode }
func (f codeFormat) Fingerprint() string  { return f.opts.fingerprint() }
func (codeFormat) Noun() (string, string) { return "file", "files" }
func (codeFormat) QueryTask() string      { return "code retrieval" }
func (codeFormat) Ask() bool              { return true }
func (codeFormat) findsDefinitions()      {}

func (f codeFormat) Skip(name string, open func() (io.ReadCloser, error)) string {
	return classifyCode(name, 0, open, f.opts)
}

func (f codeFormat) Limit(name string) int64 {
	if extension(name) == "ipynb" {
		return f.opts.MaxNotebookBytes
	}
	return f.opts.MaxCodeBytes
}

func (f codeFormat) Read(rel string, data []byte, title string) (Document, error) {
	code, err := readCode(data, rel, title, f.opts)
	if err != nil {
		return Document{}, err
	}
	doc := Document{Title: code.title, Unit: segmentLines, Count: code.lines, Lines: code.lines}
	if code.cells > 0 {
		doc.Unit, doc.Count = segmentCells, code.cells
	}
	doc.Passages = make([]Passage, len(code.pieces))
	for i, pc := range code.pieces {
		doc.Passages[i] = Passage{Text: pc.text, First: pc.first, Last: pc.last}
	}
	return doc, nil
}
