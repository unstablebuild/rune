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

// Package agentenv holds the conversation documents of an agent: the
// immutable results of the operations it runs in its workspace, their
// descriptors, the handles that name them and the bounded readers over
// them. It knows nothing of the agent loop, the UI or the transport that
// carries tool calls, so that every way of calling an operation, direct
// tools or a script, records and reads the same documents.
package agentenv

import (
	"fmt"
	"time"
)

// DescriptorVersion is the version of the Descriptor encoding this package
// writes. A store reads older versions and refuses newer ones.
const DescriptorVersion = 1

// Kind names what a document holds and how its text reads.
type Kind string

const (
	// KindText is an output with no more structure than its text.
	KindText Kind = "text"
	// KindSource holds lines of a file as they read at one version: its
	// line N is line Source.StartLine+N-1 of the file.
	KindSource Kind = "source"
	// KindProcess holds what a command wrote, and Process how it ended.
	KindProcess Kind = "process"
	// KindMatches holds search matches, one Match item per match.
	KindMatches Kind = "matches"
	// KindLocations holds symbol locations, one Location item each.
	KindLocations Kind = "locations"
	// KindSymbols holds symbol summaries, one SymbolInfo item each.
	KindSymbols Kind = "symbols"
	// KindDiagnostics holds compiler and linter findings, one Diagnostic
	// item each.
	KindDiagnostics Kind = "diagnostics"
	// KindFiles holds paths, one FileEntry item each.
	KindFiles Kind = "files"
	// KindChangeset holds a unified diff as text and one FileChange item
	// per file it changes.
	KindChangeset Kind = "changeset"
	// KindCheckpoint records the content of paths at one time, one
	// CheckpointFile item per path, so that later changes to them can be
	// told apart.
	KindCheckpoint Kind = "checkpoint"
	// KindDiff is a comparison of two documents.
	KindDiff Kind = "diff"
	// KindReply is what another agent answered.
	KindReply Kind = "reply"

	// KindControl marks an operation whose results only acknowledge it,
	// such as compact: they get no document.
	KindControl Kind = "control"
	// KindView marks an operation that reads documents already stored,
	// such as document_read: its pages get no document of their own, so
	// that reading a page again does not add one more.
	KindView Kind = "view"
)

// Indexed reports whether results of kind k are stored as documents.
func (k Kind) Indexed() bool { return k != KindControl && k != KindView }

// Document is the structured result of an operation, as a tool builds it.
// The store fills in what the producer cannot know, such as the time, and
// turns it into an immutable document named by a Descriptor.
type Document struct {
	Kind Kind
	// Title describes the document in one line, such as the path and
	// range of a read.
	Title string
	// Subject is what the document is about in the agent's own words,
	// such as the description it gave a command, so that it can tell the
	// document apart later. Empty means it gave none.
	Subject string
	// Text is the document's stable text, before any presentation cut it
	// for the model: full lines, untruncated output.
	Text string
	// Items are the typed rows of the document, such as Match or
	// Location values, encoded as JSON.
	Items []any
	// Partial says why the document does not hold the whole result, such
	// as a producer's cap or a cancelled command. Empty means complete.
	Partial string
	IsError bool
	Origin  Origin
	// Parents name the documents this one was derived from.
	Parents []string
	// Spans are the ranges of other documents this one cites.
	Spans   []Span
	Source  *Source
	Process *Process
	Media   []Media
	// Private keeps the document out of anything shared beyond its
	// dialogue, such as grants to other agents.
	Private bool
	// Blobs are the hashes of blobs the document refers to, such as the
	// file contents a changeset records, which must live as long as it.
	Blobs []string
}

// Descriptor names a stored document and describes it without its
// content.
type Descriptor struct {
	// ID names the document within its dialogue, such as "d12". It is
	// neither a provider's call ID nor a content hash.
	ID      string `json:"id"`
	Version int    `json:"version"`
	Kind    Kind   `json:"kind"`
	Title   string `json:"title,omitempty"`
	// Subject is the only part of a descriptor that changes: the agent may
	// give a document another subject later. See Document.Subject.
	Subject string `json:"subject,omitempty"`
	// Bytes and Lines measure Text as stored; Items counts its typed
	// rows.
	Bytes int64 `json:"bytes"`
	Lines int   `json:"lines"`
	Items int   `json:"items,omitempty"`
	// ItemBytes is the size of the encoded items.
	ItemBytes int64 `json:"item_bytes,omitempty"`
	// Hash is the SHA-256 of the stored text, in hex.
	Hash string `json:"hash"`
	// Partial says why the document does not hold the whole result.
	Partial string    `json:"partial,omitempty"`
	IsError bool      `json:"error,omitempty"`
	Origin  Origin    `json:"origin"`
	Parents []string  `json:"parents,omitempty"`
	Spans   []Span    `json:"spans,omitempty"`
	Source  *Source   `json:"source,omitempty"`
	Process *Process  `json:"process,omitempty"`
	Media   []Media   `json:"media,omitempty"`
	Private bool      `json:"private,omitempty"`
	Blobs   []string  `json:"blobs,omitempty"`
	Created time.Time `json:"created"`
	// Expired reports that retention removed the content: the descriptor
	// stays so that the ID still says what it named.
	Expired bool `json:"expired,omitempty"`
	// Withheld says why the content was removed so that no one reads it,
	// such as a hook that blocked the result. The descriptor stays.
	Withheld string `json:"withheld,omitempty"`
	// Streaming reports that the producer still writes the document, as a
	// running command writes its output: readers see what it holds so far,
	// and it is immutable once the producer closes it.
	Streaming bool `json:"streaming,omitempty"`
}

// Complete reports whether the document holds the whole result.
func (d Descriptor) Complete() bool { return d.Partial == "" }

// Readable returns nil when the document's content can be read, and else
// an error that wraps ErrExpired or ErrWithheld.
func (d Descriptor) Readable() error {
	switch {
	case d.Withheld != "":
		return fmt.Errorf("document %s: %w: %s", d.ID, ErrWithheld, d.Withheld)
	case d.Expired:
		return fmt.Errorf("document %s: %w", d.ID, ErrExpired)
	}
	return nil
}

// FirstLine is the number that line 1 of the document's text carries: the
// file line a source document starts at, and 1 for any other.
func (d Descriptor) FirstLine() int {
	if d.Source != nil && d.Source.StartLine > 0 {
		return d.Source.StartLine
	}
	return 1
}

// LastLine is the number of the last line of the document's text, as
// FirstLine counts. It is FirstLine-1 for an empty document.
func (d Descriptor) LastLine() int { return d.FirstLine() + d.Lines - 1 }

// Origin records the operation instance that produced a document.
type Origin struct {
	// Tool is the operation's name.
	Tool string `json:"tool"`
	// Operation describes the instance, as the tool summarizes its
	// arguments.
	Operation string `json:"operation,omitempty"`
	// Arguments are the instance's arguments, cut to MaxArgumentBytes.
	Arguments string `json:"arguments,omitempty"`
	// CallID is the provider's ID of the tool call. Providers may repeat
	// one, so it does not name a document.
	CallID string `json:"call_id,omitempty"`
	// Script names the script that made the call, for nested operations.
	Script    string    `json:"script,omitempty"`
	Time      time.Time `json:"time"`
	Workspace string    `json:"workspace,omitempty"`
	// ImportedFrom is "<dialogue>/<id>" for a document another agent
	// shared.
	ImportedFrom string `json:"imported_from,omitempty"`
}

// MaxArgumentBytes bounds Origin.Arguments.
const MaxArgumentBytes = 4096

// Span is a range of lines of a document, 1-based and inclusive, in the
// numbering of its FirstLine.
type Span struct {
	Doc   string `json:"doc"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// Source describes the file version a source document read.
type Source struct {
	Path string `json:"path"`
	// ContentHash is the SHA-256 of the whole file as read, in hex.
	ContentHash string `json:"content_hash"`
	// FileLines and FileBytes measure the whole file.
	FileLines int   `json:"file_lines"`
	FileBytes int64 `json:"file_bytes"`
	// RequestedStart and RequestedEnd are the lines asked for, 1-based
	// and inclusive; zero leaves that end open.
	RequestedStart int `json:"requested_start,omitempty"`
	RequestedEnd   int `json:"requested_end,omitempty"`
	// StartLine and EndLine are the lines the document holds, 1-based and
	// inclusive. EndLine is StartLine-1 when it holds none.
	StartLine int `json:"start_line"`
	EndLine   int `json:"end_line"`
}

// Full reports whether the document holds the whole file.
func (s Source) Full() bool { return s.StartLine <= 1 && s.EndLine >= s.FileLines }

// ProcessState is how a command stood when its document was taken.
type ProcessState string

const (
	// ProcessExited is a command that ended on its own, with ExitCode.
	ProcessExited ProcessState = "exited"
	// ProcessRunning is a command still running: the document is a
	// snapshot of its output so far.
	ProcessRunning ProcessState = "running"
	// ProcessCancelled is a command stopped because its call was
	// cancelled.
	ProcessCancelled ProcessState = "cancelled"
	// ProcessSignaled is a command killed by Signal.
	ProcessSignaled ProcessState = "signaled"
	// ProcessFailed is a command that could not start or whose end is
	// unknown, with Error.
	ProcessFailed ProcessState = "failed"
	// ProcessLost is a session whose process is gone, such as one of an
	// earlier Rune run.
	ProcessLost ProcessState = "lost"
)

// Process describes the command whose output a process document holds.
type Process struct {
	Command string       `json:"command"`
	Dir     string       `json:"dir,omitempty"`
	State   ProcessState `json:"state"`
	// ExitCode is set once the command exited.
	ExitCode *int   `json:"exit_code,omitempty"`
	Signal   string `json:"signal,omitempty"`
	Error    string `json:"error,omitempty"`
	// Session is the live handle of a command that may still run. A
	// document never grants control of it.
	Session int `json:"session,omitempty"`
	// DurationMS is how long the command ran until the document was
	// taken.
	DurationMS int64 `json:"duration_ms"`
	// TruncatedBytes is how much output the producer dropped before the
	// store saw it; zero when it kept everything.
	TruncatedBytes int64 `json:"truncated_bytes,omitempty"`
	// PTY reports that stdout and stderr were one terminal.
	PTY bool `json:"pty,omitempty"`
	// Combined reports that stdout and stderr were captured together.
	Combined bool `json:"combined,omitempty"`
}

// Media refers to an image or other binary a result showed, which the
// store keeps only as a reference.
type Media struct {
	Name  string `json:"name,omitempty"`
	MIME  string `json:"mime"`
	Bytes int64  `json:"bytes"`
	Hash  string `json:"hash,omitempty"`
}

// Match is an item of a KindMatches document.
type Match struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Column int    `json:"column,omitempty"`
	Text   string `json:"text"`
	// Doc and DocLine locate a match in a stored document, for searches
	// of documents.
	Doc     string `json:"doc,omitempty"`
	DocLine int    `json:"doc_line,omitempty"`
}

// Location is an item of a KindLocations document.
type Location struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	EndLine int    `json:"end_line,omitempty"`
	Column  int    `json:"column,omitempty"`
	// Text is the location's line.
	Text string `json:"text,omitempty"`
	// Enclosing is the function or type around the location, when known.
	Enclosing string `json:"enclosing,omitempty"`
	// Declaration marks the symbol's own declaration among references.
	Declaration bool `json:"declaration,omitempty"`
}

// SymbolInfo is an item of a KindSymbols document.
type SymbolInfo struct {
	Handle    string `json:"handle,omitempty"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Container string `json:"container,omitempty"`
	Signature string `json:"signature,omitempty"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	EndLine   int    `json:"end_line,omitempty"`
}

// Diagnostic is an item of a KindDiagnostics document.
type Diagnostic struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Column   int    `json:"column,omitempty"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Source   string `json:"source,omitempty"`
	// DocLine is the line of a process document the diagnostic was read
	// from, which keeps the output it came with.
	DocLine int `json:"doc_line,omitempty"`
}

// FileEntry is an item of a KindFiles document.
type FileEntry struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir,omitempty"`
	Size int64  `json:"size,omitempty"`
}
