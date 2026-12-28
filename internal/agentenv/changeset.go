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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// The operations of a FileChange.
const (
	ChangeAdd    = "add"
	ChangeUpdate = "update"
	ChangeDelete = "delete"
	ChangeMove   = "move"
)

// The attributions of a FileChange.
const (
	// ByAgent is a change an operation of the agent made and recorded.
	ByAgent = "agent"
	// Unattributed is a change found by comparing a file with what the
	// agent last recorded of it: a shell command, an editor or the user
	// may have made it.
	Unattributed = "unattributed"
)

// FileChange is an item of a KindChangeset document: what happened to
// one file.
type FileChange struct {
	Path string `json:"path"`
	Op   string `json:"op"`
	// MoveTo is the new path of a move.
	MoveTo string `json:"move_to,omitempty"`
	// Before and After are the hashes of the blobs holding the file
	// before and after the change. Before is empty for an add and After
	// for a delete.
	Before      string `json:"before,omitempty"`
	After       string `json:"after,omitempty"`
	Hunks       []Hunk `json:"hunks,omitempty"`
	Added       int    `json:"added"`
	Removed     int    `json:"removed"`
	Attribution string `json:"attribution"`
	// Symbols names the symbols that hold the lines the change added, as
	// a language server outlined the file's new version. It is empty
	// when none did, and never covers what the change only removed.
	Symbols []string `json:"symbols,omitempty"`
	// Error says why the change did not happen, for an operation that
	// made only some of its changes.
	Error string `json:"error,omitempty"`
}

// Target is the path the file has after the change.
func (c FileChange) Target() string {
	if c.MoveTo != "" {
		return c.MoveTo
	}
	return c.Path
}

// HashOf returns the hash PutBlob gives data.
func HashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// NewFileChange describes the change of path from before to after; a nil
// before is an add and a nil after a delete. It stores both versions as
// blobs of dialogue.
func NewFileChange(
	s Store, dialogue, path, moveTo string, before, after []byte, attribution string,
) (FileChange, error) {
	c := FileChange{Path: path, MoveTo: moveTo, Attribution: attribution}
	switch {
	case before == nil:
		c.Op = ChangeAdd
	case after == nil:
		c.Op = ChangeDelete
	case moveTo != "" && moveTo != path:
		c.Op = ChangeMove
	default:
		c.Op = ChangeUpdate
		c.MoveTo = ""
	}
	var err error
	if before != nil {
		if c.Before, err = s.PutBlob(dialogue, before); err != nil {
			return FileChange{}, err
		}
	}
	if after != nil {
		if c.After, err = s.PutBlob(dialogue, after); err != nil {
			return FileChange{}, err
		}
	}
	c.Hunks = LineDiff(SplitLines(string(before)), SplitLines(string(after)), DefaultContext)
	c.Added, c.Removed = Stats(c.Hunks)
	return c, nil
}

// ChangesetDocument returns the document of changes: their unified diff
// as text and each change as an item.
func ChangesetDocument(title string, changes []FileChange) Document {
	doc := Document{Kind: KindChangeset, Title: title}
	var b strings.Builder
	for _, c := range changes {
		doc.Items = append(doc.Items, c)
		for _, h := range []string{c.Before, c.After} {
			if h != "" && !slices.Contains(doc.Blobs, h) {
				doc.Blobs = append(doc.Blobs, h)
			}
		}
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n", c.Path, c.Target())
		fmt.Fprintf(&b, "# %s by %s, +%d -%d", c.Op, c.Attribution, c.Added, c.Removed)
		if len(c.Symbols) > 0 {
			fmt.Fprintf(&b, " in %s", strings.Join(c.Symbols, ", "))
		}
		if c.Error != "" {
			fmt.Fprintf(&b, "; not made: %s", c.Error)
		}
		b.WriteByte('\n')
		oldName, newName := "a/"+c.Path, "b/"+c.Target()
		switch c.Op {
		case ChangeAdd:
			oldName = "/dev/null"
		case ChangeDelete:
			newName = "/dev/null"
		}
		b.WriteString(Unified(oldName, newName, c.Hunks))
	}
	doc.Text = b.String()
	return doc
}

// Changes decodes the FileChange items of a changeset document.
func Changes(s Store, dialogue, id string) ([]FileChange, error) {
	d, err := s.Get(dialogue, id)
	if err != nil {
		return nil, err
	}
	if d.Kind != KindChangeset {
		return nil, fmt.Errorf("%s is a %s document, not a changeset", d.ID, d.Kind)
	}
	raw, err := s.ReadItems(dialogue, d.ID, 0, 0)
	if err != nil {
		return nil, err
	}
	out := make([]FileChange, 0, len(raw))
	for _, r := range raw {
		var c FileChange
		if err := json.Unmarshal(r, &c); err != nil {
			return nil, fmt.Errorf("decode change of %s: %w", d.ID, err)
		}
		out = append(out, c)
	}
	return out, nil
}

// CheckpointFile is an item of a KindCheckpoint document.
type CheckpointFile struct {
	Path string `json:"path"`
	// Blob holds the file's content; it is empty when the file did not
	// exist.
	Blob    string `json:"blob,omitempty"`
	Missing bool   `json:"missing,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
}

// Net is what a sequence of changes did to one file overall: the first
// version the agent saw and the last one it left. A file someone changed
// between two of the changes has a Net for each run of changes, so that
// no Net holds what they did.
type Net struct {
	// Path is where the file is now, after any moves.
	Path string
	// Origin is where the file was before the first change.
	Origin string
	// Before and After are blob hashes; empty means the file did not
	// exist.
	Before, After string
	// Docs are the changesets that touched the file, oldest first.
	Docs []string
	// Interrupted is set when the file was changed by nobody's recorded
	// change before this Net's first: from Prior, the version the Net
	// before it left, to Before.
	Interrupted bool
	Prior       string
	// Superseded is set when a later Net carries on with the file, so
	// that After is not what the changes left last.
	Superseded bool
}

// Compose folds the changes of changesets, given oldest first with the
// documents that hold them, into the net change to each file, oldest
// first. Changes that did not happen are left out.
func Compose(sets [][]FileChange, docs []string) []Net {
	var nets []*Net
	byPath := make(map[string]*Net)
	for i, set := range sets {
		for _, c := range set {
			if c.Error != "" {
				continue
			}
			n := byPath[c.Path]
			if n != nil && n.After != c.Before {
				n.Superseded = true
				n = &Net{Path: c.Path, Origin: c.Path, Before: c.Before, Interrupted: true, Prior: n.After}
				nets = append(nets, n)
			}
			if n == nil {
				n = &Net{Path: c.Path, Origin: c.Path, Before: c.Before}
				nets = append(nets, n)
			}
			delete(byPath, c.Path)
			n.Path, n.After = c.Target(), c.After
			if !slices.Contains(n.Docs, docs[i]) {
				n.Docs = append(n.Docs, docs[i])
			}
			byPath[n.Path] = n
		}
	}
	out := make([]Net, 0, len(nets))
	for _, n := range nets {
		out = append(out, *n)
	}
	return out
}
