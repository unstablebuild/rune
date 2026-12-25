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

package dream

import (
	"context"
	"fmt"
	"strconv"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
)

const dialoguesPartition = "dream-dialogues"

// dialogueRecord is what dream has processed of one dialogue: the
// llmconversation fingerprints of its exchanges, and the dialogue's Version
// once every exchange of that version is processed. Fingerprints are kept
// as hexadecimal strings so that no storage encoding rounds them.
type dialogueRecord struct {
	ID        string
	Version   int64
	Exchanges []string
}

// exchangeStore keeps a dialogueRecord per dialogue in the partition
// "dream-dialogues" of the dream storage.
type exchangeStore struct {
	db storageapi.Service
}

func newExchangeStore(storage storageapi.Service) (*exchangeStore, error) {
	db, err := storage.Partition(dialoguesPartition)
	if err != nil {
		return nil, fmt.Errorf("dream dialogues partition: %w", err)
	}
	return &exchangeStore{db: db}, nil
}

// records returns every record, by dialogue ID.
func (s *exchangeStore) records(ctx context.Context) (map[string]dialogueRecord, error) {
	it, err := s.db.List(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list dream dialogues: %w", err)
	}
	defer func() { _ = it.Close() }()
	out := make(map[string]dialogueRecord)
	for it.HasNext() {
		var r dialogueRecord
		if err := it.NextTo(&r); err != nil {
			return nil, fmt.Errorf("read dream dialogue: %w", err)
		}
		out[r.ID] = r
	}
	return out, nil
}

func (s *exchangeStore) save(ctx context.Context, r dialogueRecord) error {
	if err := s.db.Set(ctx, r.ID, r); err != nil {
		return fmt.Errorf("save dream dialogue %s: %w", r.ID, err)
	}
	return nil
}

// fingerprintSet is the exchanges dream has processed, across dialogues.
type fingerprintSet map[uint64]bool

func (s fingerprintSet) addRecord(r dialogueRecord) {
	for _, h := range r.Exchanges {
		if fp, err := strconv.ParseUint(h, 16, 64); err == nil {
			s[fp] = true
		}
	}
}

func encodeFingerprints(fps []uint64) []string {
	out := make([]string, len(fps))
	for i, fp := range fps {
		out[i] = strconv.FormatUint(fp, 16)
	}
	return out
}
