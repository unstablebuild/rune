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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"
)

// ErrNotFound is the error, wrapping fs.ErrNotExist, of a document,
// symbol or blob that a dialogue never had.
var ErrNotFound = fmt.Errorf("not found: %w", fs.ErrNotExist)

// ErrExpired is the error of reading a document whose content retention
// removed. Its descriptor is still there.
var ErrExpired = errors.New("the document's content expired: the conversation kept more than its storage cap")

// ErrWithheld is the error of reading a document whose content was
// withheld. Its descriptor is still there.
var ErrWithheld = errors.New("the document's content was withheld")

// Store keeps the documents of dialogues. Each dialogue has its own
// catalog: an ID names a document only within its dialogue, and nothing
// in one dialogue reads another's documents except through Import and
// Fork.
type Store interface {
	// Put stores doc as a new immutable document of dialogue and returns
	// its descriptor.
	Put(dialogue string, doc Document) (Descriptor, error)
	// OpenStream stores doc, without its text, as a new document of
	// dialogue that grows as the Stream is written, such as the output of
	// a running command, until it is closed. A stream left open when Rune
	// stops is recovered as a partial document, and a process stream as a
	// lost process.
	OpenStream(dialogue string, doc Document) (Stream, error)
	// Get returns the descriptor of document id.
	Get(dialogue, id string) (Descriptor, error)
	// SetSubject gives document id the subject subject, as NormalizeSubject
	// normalizes it, replacing the one it had; an empty subject removes it.
	// It changes nothing else: the content stays as it was stored.
	SetSubject(dialogue, id, subject string) (Descriptor, error)
	// Withhold removes the content of document id, for reason, so that
	// nothing reads it anymore. Its descriptor stays.
	Withhold(dialogue, id, reason string) error
	// List returns the descriptors of the dialogue's documents in the
	// order they were stored.
	List(dialogue string) ([]Descriptor, error)
	// ByCall returns the descriptors of the documents that the provider
	// call callID produced, oldest first.
	ByCall(dialogue, callID string) ([]Descriptor, error)
	// ReadLines returns the lines from through to, inclusive, of the
	// document's text, numbered as Descriptor.FirstLine numbers them.
	// The range is clamped to the lines the document has.
	ReadLines(dialogue, id string, from, to int) ([]string, error)
	// ReadBytes returns up to limit bytes of the document's text from
	// offset on, never splitting a UTF-8 character, and the text's size.
	ReadBytes(dialogue, id string, offset int64, limit int) (string, int64, error)
	// LineSpan returns the byte range of line n of the document's text,
	// numbered as ReadLines numbers it, without its line break.
	LineSpan(dialogue, id string, n int) (start, end int64, err error)
	// ReadItems returns up to limit typed rows from offset on.
	ReadItems(dialogue, id string, offset, limit int) ([]json.RawMessage, error)
	// PutSymbol stores a symbol handle, returning the one already stored
	// for the same symbol at the same file version.
	PutSymbol(dialogue string, s Symbol) (Symbol, error)
	// Symbol returns symbol handle id.
	Symbol(dialogue, id string) (Symbol, error)
	// PutBlob stores data and returns its hash.
	PutBlob(dialogue string, data []byte) (string, error)
	// Blob returns the data stored under hash.
	Blob(dialogue, hash string) ([]byte, error)
	// Import copies the documents ids of dialogue from into dialogue to,
	// under new IDs of to, recording where they came from and, as their
	// call, callID, the call of to that imports them, which may be empty.
	// Private documents are refused.
	Import(to, from, callID string, ids []string) ([]Descriptor, error)
	// Fork copies into dialogue to the documents and symbols of dialogue
	// from whose call keep accepts. Documents keep their IDs, and IDs to
	// mints later follow every ID from had, so that the two never name
	// different documents the same way.
	Fork(from, to string, keep func(callID string) bool) error
	// Delete removes every document of dialogue.
	Delete(dialogue string) error
}

// Stream is a document its producer is still writing. Write never fails:
// what does not fit the document's cap is counted and dropped, so that a
// command writing to it is never stopped by it.
type Stream interface {
	io.Writer
	// Descriptor returns the document as it stands.
	Descriptor() Descriptor
	// Close ends the document with the Partial, IsError, Process and Items
	// of final, which say how its producer ended, and with Title and
	// Subject when final sets them. It is immutable from then on, and
	// later writes are dropped.
	Close(final Document) (Descriptor, error)
}

// DocumentPrefix and SymbolPrefix start the IDs of documents and symbol
// handles.
const (
	DocumentPrefix = "d"
	SymbolPrefix   = "s"
)

// DocumentID returns the ID of the document numbered n.
func DocumentID(n int) string { return DocumentPrefix + strconv.Itoa(n) }

// SymbolID returns the ID of the symbol handle numbered n.
func SymbolID(n int) string { return SymbolPrefix + strconv.Itoa(n) }

// ParseDocumentID returns the number of document ID id.
func ParseDocumentID(id string) (int, bool) { return parseID(id, DocumentPrefix) }

// ParseSymbolID returns the number of symbol handle ID id.
func ParseSymbolID(id string) (int, bool) { return parseID(id, SymbolPrefix) }

func parseID(id, prefix string) (int, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(id), prefix)
	if !ok || rest == "" || rest[0] == '0' || len(rest) > 9 {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// MaxSubjectRunes bounds a document's subject, which every listing shows.
const MaxSubjectRunes = 120

// NormalizeSubject returns subject on one line, its spaces collapsed, cut
// to MaxSubjectRunes.
func NormalizeSubject(subject string) string {
	s := strings.Join(strings.Fields(subject), " ")
	if r := []rune(s); len(r) > MaxSubjectRunes {
		s = string(r[:MaxSubjectRunes-1]) + "…"
	}
	return s
}
