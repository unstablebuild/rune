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

package dialoguemanager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/llm/llmconversation"
)

const (
	backfillLeaseID = "transcripts-backfill"
	// backfillHeartbeat is how often the process backfilling renews its
	// lease, and backfillLeaseTTL how long another process waits without a
	// renewal before taking it over.
	backfillHeartbeat = 30 * time.Second
	backfillLeaseTTL  = 2 * time.Minute
	// staleTempAge is how old a leftover temporary transcript must be before
	// the backfill removes it, so that it never removes one being written.
	staleTempAge = time.Minute
)

// ErrBackfillBusy is reported by BackfillTranscripts when another process
// is already backfilling the same store.
var ErrBackfillBusy = errors.New("another Rune Agent is preparing transcripts")

// BackfillOptions tunes BackfillTranscripts.
type BackfillOptions struct {
	// Rewrite rewrites every transcript, even fresh ones.
	Rewrite bool
	// Progress, when set, is called with the number of transcripts written
	// out of those pending: once with done 0 before any is written, then
	// after each.
	Progress func(done, total int)
}

// BackfillStats counts what a backfill did.
type BackfillStats struct {
	// Dialogues is how many dialogues the store holds; Written how many
	// transcripts were written, Failed how many sessions could not be read,
	// and Removed how many transcripts of deleted dialogues were removed.
	Dialogues, Written, Failed, Removed int
}

type backfillLease struct {
	Owner       string
	HeartbeatAt time.Time
	// Generation changes with every claim, so that two processes taking
	// over a stale lease at once cannot both win.
	Generation int64
}

// BackfillTranscripts writes the transcript of every stored dialogue whose
// transcript is missing, older than its session file, or written by an
// older TranscriptVersion, and deletes transcripts whose dialogue is gone or
// private.
// It is idempotent and resumable: an interrupted run leaves only whole
// transcripts. Only one process backfills a store at a time; the others get
// ErrBackfillBusy.
func BackfillTranscripts(ctx context.Context, s Store, opts BackfillOptions) (BackfillStats, error) {
	st, ok := s.(store)
	if !ok || st.messagesDir == "" {
		return BackfillStats{}, errors.New("backfill transcripts: the store keeps no transcripts")
	}
	owner := newLeaseOwner()
	if err := st.claimBackfill(ctx, owner); err != nil {
		return BackfillStats{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	renewed := make(chan struct{})
	go debug.CapturePanicReport(func() {
		defer close(renewed)
		st.renewBackfill(ctx, owner)
	})
	defer func() {
		cancel()
		<-renewed
		st.releaseBackfill(context.WithoutCancel(ctx), owner)
	}()
	return st.backfill(ctx, opts)
}

func newLeaseOwner() string {
	host, _ := os.Hostname()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s/%d/%s", host, os.Getpid(), hex.EncodeToString(b))
}

func (s store) claimBackfill(ctx context.Context, owner string) error {
	lease := backfillLease{Owner: owner, HeartbeatAt: time.Now()}
	err := s.backend.Create(ctx, backfillLeaseID, &lease)
	if err == nil {
		return nil
	}
	if !errors.Is(err, storageapi.ErrAlreadyExists) {
		return fmt.Errorf("backfill transcripts: claim: %w", err)
	}
	var current backfillLease
	claimed := false
	err = storageapi.ConsistentUpdate(ctx, s.backend, backfillLeaseID, &current, retryStrategy,
		func() ([]storageapi.Update, []storageapi.Precondition) {
			claimed = false
			if time.Since(current.HeartbeatAt) < backfillLeaseTTL {
				return nil, nil
			}
			claimed = true
			return []storageapi.Update{
				{FieldPath: []string{"Owner"}, Value: owner},
				{FieldPath: []string{"HeartbeatAt"}, Value: time.Now()},
				{FieldPath: []string{"Generation"}, Value: current.Generation + 1},
			}, []storageapi.Precondition{
				{FieldPath: []string{"Generation"}, Value: current.Generation},
			}
		})
	if err != nil {
		return fmt.Errorf("backfill transcripts: claim: %w", err)
	}
	if !claimed {
		return ErrBackfillBusy
	}
	return nil
}

func (s store) renewBackfill(ctx context.Context, owner string) {
	t := time.NewTicker(backfillHeartbeat)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			err := s.backend.Update(ctx, backfillLeaseID,
				[]storageapi.Update{{FieldPath: []string{"HeartbeatAt"}, Value: time.Now()}},
				storageapi.Precondition{FieldPath: []string{"Owner"}, Value: owner})
			if err != nil && ctx.Err() == nil {
				slog.Warn("renew transcripts backfill lease", "error", err)
			}
		}
	}
}

// releaseBackfill lets the next process claim the lease at once.
func (s store) releaseBackfill(ctx context.Context, owner string) {
	err := s.backend.Update(ctx, backfillLeaseID,
		[]storageapi.Update{{FieldPath: []string{"HeartbeatAt"}, Value: time.Time{}}},
		storageapi.Precondition{FieldPath: []string{"Owner"}, Value: owner})
	if err != nil && !errors.Is(err, storageapi.ErrPreconditionFailed) {
		slog.Warn("release transcripts backfill lease", "error", err)
	}
}

func (s store) backfill(ctx context.Context, opts BackfillOptions) (BackfillStats, error) {
	var stats BackfillStats
	it, err := s.List(ctx)
	if err != nil {
		return stats, fmt.Errorf("backfill transcripts: list dialogues: %w", err)
	}
	headers, err := iterator.ToSlice(ctx, it)
	if err != nil {
		return stats, fmt.Errorf("backfill transcripts: list dialogues: %w", err)
	}
	stats.Dialogues = len(headers)
	known := make(map[string]bool, len(headers))
	var pending []DialogueHeader
	for _, h := range headers {
		if h.Private {
			continue
		}
		known[h.ID] = true
		if opts.Rewrite || s.transcriptStale(h) {
			pending = append(pending, h)
		}
	}
	if opts.Progress != nil {
		opts.Progress(0, len(pending))
	}
	for i, h := range pending {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		if err := s.backfillOne(ctx, h); err != nil {
			if ctx.Err() != nil {
				return stats, ctx.Err()
			}
			slog.Warn("backfill transcript", "dialogue", h.ID, "error", err)
			stats.Failed++
		} else {
			stats.Written++
		}
		if opts.Progress != nil {
			opts.Progress(i+1, len(pending))
		}
	}
	stats.Removed = s.removeOrphanTranscripts(known)
	return stats, nil
}

// transcriptStale reports whether h's transcript is missing, older than its
// session file, or written by an older TranscriptVersion.
func (s store) transcriptStale(h DialogueHeader) bool {
	t, err := os.Stat(s.transcriptPath(h.ID))
	if err != nil {
		return true
	}
	if m, err := os.Stat(s.messagesPathForID(h.ID)); err == nil && t.ModTime().Before(m.ModTime()) {
		return true
	}
	f, err := os.Open(s.transcriptPath(h.ID))
	if err != nil {
		return true
	}
	defer func() { _ = f.Close() }()
	th, err := llmconversation.ReadTranscriptHeader(f)
	return err != nil || th.Version != llmconversation.TranscriptVersion
}

// backfillOne writes h's transcript from its session, again if the session
// changed while it was read, so that a live write is never overwritten by
// an older backfill.
func (s store) backfillOne(ctx context.Context, h DialogueHeader) error {
	for range 3 {
		path, before, msgs, err := s.sessionMessages(ctx, h.ID)
		if err != nil {
			return err
		}
		if err := s.writeTranscript(h, msgs); err != nil {
			return err
		}
		if path == "" {
			return nil
		}
		after, err := os.Stat(path)
		if err != nil || after.ModTime().Equal(before) {
			return nil
		}
		if h, err = s.header(ctx, h.ID); err != nil {
			return err
		}
	}
	return nil
}

// sessionMessages reads a dialogue's messages one at a time from its
// session file, or from storage for dialogues stored before session files.
func (s store) sessionMessages(ctx context.Context, id string) (
	path string, modTime time.Time, msgs []llmconversation.Message, err error,
) {
	path = s.messagesPathForID(id)
	if _, err := os.Stat(path); err != nil {
		d, err := s.getStoredDialogue(ctx, id)
		if err != nil {
			return "", time.Time{}, nil, err
		}
		if d.MessagesPath == "" {
			return "", time.Time{}, llmconversation.FromLLM(d.Messages), nil
		}
		path = d.MessagesPath
	}
	f, err := os.Open(path)
	if err != nil {
		return "", time.Time{}, nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", time.Time{}, nil, err
	}
	msgs, err = llmconversation.Decode(f)
	return path, info.ModTime(), msgs, err
}

func (s store) header(ctx context.Context, id string) (DialogueHeader, error) {
	d, err := s.getStoredDialogue(ctx, id)
	if err != nil {
		return DialogueHeader{}, err
	}
	return d.Header(), nil
}

// removeOrphanTranscripts removes the transcripts of dialogues not in known
// and old temporary files of interrupted writes.
func (s store) removeOrphanTranscripts(known map[string]bool) int {
	dir := TranscriptsDir(s.messagesDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		name := e.Name()
		if strings.Contains(name, ".md.tmp-") {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > staleTempAge {
				_ = os.Remove(filepath.Join(dir, name))
			}
			continue
		}
		id, ok := DialogueIDFromTranscriptName(name)
		if !ok || known[id] {
			continue
		}
		if os.Remove(filepath.Join(dir, name)) == nil {
			removed++
		}
	}
	return removed
}
