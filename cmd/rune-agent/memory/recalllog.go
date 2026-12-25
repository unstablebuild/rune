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

package memory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
)

const (
	recallLogPartition = "memory-recall-log"
	maxRecallTaskRunes = 2000
)

// A RecallEntry is the memories injected for one user message.
type RecallEntry struct {
	DialogueID string
	At         time.Time
	Task       string   // the user message, cut to 2,000 runes
	Memories   []string // IDs, in injection order
}

// RecallLog keeps RecallEntries in the partition "memory-recall-log" of the
// agent's storage, keyed by time and dialogue.
type RecallLog struct {
	db storageapi.Service
}

// recallDoc is a RecallEntry as stored: Key lets Prune delete what List
// returns.
type recallDoc struct {
	Key        string
	DialogueID string
	At         int64 // Unix nanoseconds
	Task       string
	Memories   []string
}

// NewRecallLog returns the recall log kept in db.
func NewRecallLog(db storageapi.Service) (*RecallLog, error) {
	part, err := db.Partition(recallLogPartition)
	if err != nil {
		return nil, fmt.Errorf("recall log partition: %w", err)
	}
	return &RecallLog{db: part}, nil
}

// Append records e, cutting its Task to 2,000 runes.
func (l *RecallLog) Append(ctx context.Context, e RecallEntry) error {
	if task := []rune(e.Task); len(task) > maxRecallTaskRunes {
		e.Task = string(task[:maxRecallTaskRunes])
	}
	doc := recallDoc{
		Key:        fmt.Sprintf("%019d-%s", e.At.UnixNano(), e.DialogueID),
		DialogueID: e.DialogueID,
		At:         e.At.UnixNano(),
		Task:       e.Task,
		Memories:   e.Memories,
	}
	if err := l.db.Set(ctx, doc.Key, doc); err != nil {
		return fmt.Errorf("append recall: %w", err)
	}
	return nil
}

// Since returns the entries at or after t, oldest first.
func (l *RecallLog) Since(ctx context.Context, t time.Time) ([]RecallEntry, error) {
	docs, err := l.list(ctx)
	if err != nil {
		return nil, err
	}
	var out []RecallEntry
	for _, d := range docs {
		if d.At >= t.UnixNano() {
			out = append(out, RecallEntry{
				DialogueID: d.DialogueID,
				At:         time.Unix(0, d.At),
				Task:       d.Task,
				Memories:   d.Memories,
			})
		}
	}
	return out, nil
}

// Prune deletes entries before t.
func (l *RecallLog) Prune(ctx context.Context, t time.Time) error {
	docs, err := l.list(ctx)
	if err != nil {
		return err
	}
	for _, d := range docs {
		if d.At >= t.UnixNano() {
			break
		}
		if err := l.db.Delete(ctx, d.Key); err != nil {
			return fmt.Errorf("prune recall %s: %w", d.Key, err)
		}
	}
	return nil
}

// list returns every stored entry, oldest first.
func (l *RecallLog) list(ctx context.Context) ([]recallDoc, error) {
	it, err := l.db.List(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list recalls: %w", err)
	}
	defer func() { _ = it.Close() }()
	var docs []recallDoc
	for it.HasNext() {
		var d recallDoc
		if err := it.NextTo(&d); err != nil {
			return nil, fmt.Errorf("read recall: %w", err)
		}
		docs = append(docs, d)
	}
	slices.SortFunc(docs, func(a, b recallDoc) int { return cmp.Compare(a.At, b.At) })
	return docs, nil
}
