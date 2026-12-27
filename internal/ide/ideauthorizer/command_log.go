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

package ideauthorizer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/retry"
	"unstable.build/rune/internal/debug"
)

const (
	// commandLogSize bounds the commands a commandLog keeps: past it, each
	// command recorded drops the oldest.
	commandLogSize = 100_000

	// commandLogQueued bounds the writes a commandLog waits to make when
	// storage is slower than the commands it records.
	commandLogQueued = 1024

	commandLogIndexID   = "index"
	commandRecordPrefix = "command:"
)

// commandLogRetry outlasts the writers of other workspaces and Rune
// processes; those of one log take turns.
var commandLogRetry = retry.CombinedStrategy(
	retry.ExponentialStrategy(5*time.Millisecond, 250*time.Millisecond),
	retry.LimitStrategy(10),
)

// commandSource is what decided whether a command may run.
type commandSource string

const (
	// commandSourceSaved is an Always or a Never the user saved.
	commandSourceSaved commandSource = "saved"
	// commandSourceRecent is a Once of the user or the model, which holds
	// for the same command for a while.
	commandSourceRecent commandSource = "recent"
	// commandSourceModeOff is authorizer.mode off.
	commandSourceModeOff commandSource = "mode-off"
	// commandSourceModel is the authorizer model, which allows commands
	// once.
	commandSourceModel commandSource = "model"
	// commandSourceUser is the user, in a prompt.
	commandSourceUser commandSource = "user"
	// commandSourceShared is the decision of an identical command that
	// was being decided at the same time.
	commandSourceShared commandSource = "shared"
	// commandSourcePermissions is the extension not declaring that it
	// runs commands.
	commandSourcePermissions commandSource = "permissions"
	// commandSourceNobody is the lack of a prompt to ask the user in.
	commandSourceNobody commandSource = "nobody"
	// commandSourceCancelled is the requester giving up before anybody
	// decided.
	commandSourceCancelled commandSource = "cancelled"
	// commandSourceError is a failure to check the command.
	commandSourceError commandSource = "error"
)

// commandRecord is how one command was decided.
type commandRecord struct {
	Time      time.Time
	Workspace string
	Requester string
	// Command previews the command, never with its environment.
	Command string
	// Fingerprint identifies the whole command, environment included,
	// where the command itself must not be shown, as in Rune's log.
	Fingerprint string
	Allowed     bool
	Source      commandSource
	// Judgement is the authorizer model's answer, when it was asked, even
	// when the user decided after it.
	Judgement *loggedJudgement
	// Note tells why the model was not asked, or what failed.
	Note string
	// Changed are the executables of the command whose contents changed
	// since the user approved commands that run them.
	Changed []string
}

func newCommandRecord(
	ext Extension, identity pluginPermissionIdentity, command pluginPermissionCommandDetail,
	allowed bool, source commandSource,
) commandRecord {
	requester := "program " + identity.Path
	if !ext.Plugin && ext.ExtensionName != "" {
		requester = "extension " + ext.ExtensionName
	}
	return commandRecord{
		Time:        time.Now(),
		Requester:   requester,
		Command:     commandPreview(command),
		Fingerprint: commandFingerprint(command),
		Allowed:     allowed,
		Source:      source,
	}
}

func commandFingerprint(command pluginPermissionCommandDetail) string {
	h := sha256.New()
	for _, part := range append(append([]string{command.Path, command.Dir}, command.Args...), command.Env...) {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:8]
}

// String describes how r was decided, in one line.
func (r commandRecord) String() string {
	changed := ""
	if len(r.Changed) > 0 {
		changed = ", changed since approved: " + strings.Join(r.Changed, " ")
	}
	reason := ""
	if r.Judgement != nil && r.Judgement.Reason != "" {
		reason = fmt.Sprintf(": %q", r.Judgement.Reason)
	}
	return fmt.Sprintf("%s %s%s — %s (sha256:%s)%s, for %s, workspace %s", r.Time.Local().Format(time.DateTime),
		r.decision(), reason, r.Command, r.Fingerprint, changed, r.Requester, r.Workspace)
}

// logLine describes r for Rune's log, which must not hold the command.
func (r commandRecord) logLine() string {
	return fmt.Sprintf("authorizer: command sha256:%s %s, for %s, workspace %s",
		r.Fingerprint, r.decision(), r.Requester, r.Workspace)
}

// decision tells who decided r and how, such as "allowed by the model (...)".
func (r commandRecord) decision() string {
	outcome := "refused"
	if r.Allowed {
		outcome = "allowed"
	}
	how := map[commandSource]string{
		commandSourceSaved:       "by a saved decision",
		commandSourceRecent:      "by a recent decision",
		commandSourceModeOff:     "by authorizer.mode off",
		commandSourceModel:       "by the model",
		commandSourceUser:        "by you",
		commandSourceShared:      "as an identical command at the same time",
		commandSourcePermissions: "as the extension did not declare that it runs commands",
		commandSourceNobody:      "as no prompt could open",
		commandSourceCancelled:   "as it was cancelled before a decision",
		commandSourceError:       "as checking it failed",
	}[r.Source]
	line := outcome + " " + how
	switch {
	case r.Judgement != nil && r.Source == commandSourceModel:
		line += " (" + r.Judgement.String() + ")"
	case r.Judgement != nil:
		line += ", after the model (" + r.Judgement.String() + ")"
	case r.Note != "" && r.Source == commandSourceUser:
		line += ", without the model: " + r.Note
	case r.Note != "":
		line += ": " + r.Note
	}
	return line
}

// loggedJudgement is a judgement as the log keeps it.
type loggedJudgement struct {
	Model string
	Run   bool
	// Reason tells why the model asked, in its words. Rune's log does not
	// show it, since it may quote the command.
	Reason string
	// Failure tells why the call failed, and is empty when it did not.
	Failure  string
	Duration time.Duration
	// Reads counts the files the model read.
	Reads          int
	TokensSent     int
	TokensReceived int
}

// String describes j without the command it judged.
func (j loggedJudgement) String() string {
	verdict := "ask"
	switch {
	case j.Failure != "":
		verdict = "failed: " + j.Failure
	case j.Run:
		verdict = "run"
	}
	read := ""
	if j.Reads > 0 {
		read = fmt.Sprintf(", %d files read", j.Reads)
	}
	return fmt.Sprintf("%s: %s in %s%s, %d tokens sent, %d received", j.Model, verdict,
		j.Duration.Round(10*time.Millisecond), read, j.TokensSent, j.TokensReceived)
}

// commandLogIndex orders the records of a log and adds up its model calls.
type commandLogIndex struct {
	// Next is the sequence number of the next record. The records kept
	// are the N before it.
	Next int64
	N    int64
	// The model calls since the log began, including those whose command
	// the requester stopped waiting for.
	ModelCalls     int64
	ModelAllowed   int64
	ModelFailed    int64
	TokensSent     int64
	TokensReceived int64
	Version        int64
}

// commandLog records how the commands of a workspace are decided, in
// storage that the logs of every workspace and Rune process may share,
// and keeps the latest commandLogSize. Writing to storage takes longer
// than deciding most commands, so records are written in the background,
// in order. Recording is best effort: a record that cannot be written is
// logged and dropped, and never changes whether a command runs. A log
// without storage records nothing.
type commandLog struct {
	storage   storageapi.Service
	workspace string
	size      int64
	maxQueued int

	mu       sync.Mutex
	queue    []func(context.Context) error
	draining bool
	// idle is closed once the queue has drained.
	idle chan struct{}
	// indexed is only read and written by the goroutine that drains.
	indexed bool
}

func newCommandLog(storage storageapi.Service, workspace workspaceapi.URI) *commandLog {
	return &commandLog{
		storage: storage, workspace: workspace.String(), size: commandLogSize, maxQueued: commandLogQueued,
	}
}

func commandRecordID(seq int64) string {
	return fmt.Sprintf("%s%019d", commandRecordPrefix, seq)
}

// add records r as a command of the log's workspace.
func (l *commandLog) add(r commandRecord) {
	if l == nil || l.storage == nil {
		return
	}
	r.Workspace = l.workspace
	// Rune's log tells who decided even when storage cannot.
	log.Info(r.logLine())
	l.enqueue(func(ctx context.Context) error { return l.append(ctx, r) })
}

// addJudgement counts a call to the authorizer model.
func (l *commandLog) addJudgement(j judgement) {
	if l == nil || l.storage == nil {
		return
	}
	l.enqueue(func(ctx context.Context) error {
		err := l.updateIndex(ctx, func(idx *commandLogIndex) []storageapi.Update {
			updates := []storageapi.Update{
				{FieldPath: []string{"ModelCalls"}, Value: idx.ModelCalls + 1},
				{FieldPath: []string{"TokensSent"}, Value: idx.TokensSent + int64(j.usage.TokensSent)},
				{FieldPath: []string{"TokensReceived"}, Value: idx.TokensReceived + int64(j.usage.TokensReceived)},
			}
			switch {
			case j.err != nil:
				updates = append(updates, storageapi.Update{FieldPath: []string{"ModelFailed"}, Value: idx.ModelFailed + 1})
			case j.run:
				updates = append(updates, storageapi.Update{FieldPath: []string{"ModelAllowed"}, Value: idx.ModelAllowed + 1})
			}
			return updates
		})
		if err != nil {
			return fmt.Errorf("count a model call: %w", err)
		}
		return nil
	})
}

func (l *commandLog) enqueue(write func(context.Context) error) {
	l.mu.Lock()
	if len(l.queue) >= l.maxQueued {
		l.mu.Unlock()
		log.Warnf("authorizer command log: %d writes are waiting for storage; dropping a record", l.maxQueued)
		return
	}
	l.queue = append(l.queue, write)
	start := !l.draining
	if start {
		l.draining, l.idle = true, make(chan struct{})
	}
	l.mu.Unlock()
	if start {
		go debug.CapturePanicReport(l.drain)
	}
}

func (l *commandLog) drain() {
	for {
		l.mu.Lock()
		if len(l.queue) == 0 {
			l.queue, l.draining = nil, false
			close(l.idle)
			l.mu.Unlock()
			return
		}
		write := l.queue[0]
		l.queue = l.queue[1:]
		l.mu.Unlock()
		if err := write(context.Background()); err != nil {
			log.Warnf("authorizer command log: %v", err)
		}
	}
}

// flush waits until the records added so far are written, or dropped.
func (l *commandLog) flush(ctx context.Context) error {
	l.mu.Lock()
	if !l.draining {
		l.mu.Unlock()
		return nil
	}
	idle := l.idle
	l.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *commandLog) append(ctx context.Context, r commandRecord) error {
	var seq, evict int64
	err := l.updateIndex(ctx, func(idx *commandLogIndex) []storageapi.Update {
		seq, evict = idx.Next, -1
		n := idx.N + 1
		if n > l.size {
			evict, n = idx.Next-idx.N, idx.N
		}
		return []storageapi.Update{
			{FieldPath: []string{"Next"}, Value: seq + 1},
			{FieldPath: []string{"N"}, Value: n},
		}
	})
	if err != nil {
		return err
	}
	if err := l.storage.Set(ctx, commandRecordID(seq), &r); err != nil {
		return fmt.Errorf("record command %d: %w", seq, err)
	}
	if evict < 0 {
		return nil
	}
	if err := l.storage.Delete(ctx, commandRecordID(evict)); err != nil {
		return fmt.Errorf("drop command %d: %w", evict, err)
	}
	return nil
}

// updateIndex applies the updates fn returns for the index, on every try
// against the index as it is stored. Only the goroutine that drains calls
// it.
func (l *commandLog) updateIndex(
	ctx context.Context, fn func(*commandLogIndex) []storageapi.Update,
) error {
	if !l.indexed {
		err := l.storage.Create(ctx, commandLogIndexID, &commandLogIndex{Version: 1})
		if err != nil && !errors.Is(err, storageapi.ErrAlreadyExists) {
			return fmt.Errorf("create the index: %w", err)
		}
		l.indexed = true
	}
	var idx commandLogIndex
	err := storageapi.ConsistentUpdate(ctx, l.storage, commandLogIndexID, &idx, commandLogRetry,
		func() ([]storageapi.Update, []storageapi.Precondition) {
			version := idx.Version
			updates := append(fn(&idx), storageapi.Update{FieldPath: []string{"Version"}, Value: version + 1})
			return updates, []storageapi.Precondition{{FieldPath: []string{"Version"}, Value: version}}
		})
	if err != nil {
		// The next write creates the index again.
		l.indexed = l.indexed && !errors.Is(err, storageapi.ErrNotFound)
		return fmt.Errorf("update the index: %w", err)
	}
	return nil
}

// latest returns up to limit of the records kept, newest first, and the
// index, once the records l was given are written. A record that another
// log has not written yet, or that its writer stopped before writing, is
// left out.
func (l *commandLog) latest(ctx context.Context, limit int) ([]commandRecord, commandLogIndex, error) {
	var idx commandLogIndex
	if l == nil || l.storage == nil {
		return nil, idx, nil
	}
	if err := l.flush(ctx); err != nil {
		return nil, idx, err
	}
	if err := l.storage.Get(ctx, commandLogIndexID, &idx); err != nil {
		if errors.Is(err, storageapi.ErrNotFound) {
			return nil, idx, nil
		}
		return nil, idx, fmt.Errorf("read the index: %w", err)
	}
	var records []commandRecord
	for seq := idx.Next - 1; seq >= idx.Next-idx.N && len(records) < limit; seq-- {
		var r commandRecord
		if err := l.storage.Get(ctx, commandRecordID(seq), &r); err != nil {
			if errors.Is(err, storageapi.ErrNotFound) {
				continue
			}
			return nil, idx, fmt.Errorf("read command %d: %w", seq, err)
		}
		records = append(records, r)
	}
	return records, idx, nil
}
