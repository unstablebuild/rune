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
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/retry"
	"unstable.build/rune/cmd/rune-agent/configedit"
)

const (
	memoryReminderEnabledKey = "memory_reminder_enabled"
	reminderDocID            = "memory-reminder"
	// reminderBacklog is how many conversations dream has yet to read make
	// a reminder worth it.
	reminderBacklog = 5
	// reminderQuiet is how long after a reminder the next waits, so that
	// there is at most one a day whatever the time of the checks.
	reminderQuiet = 20 * time.Hour
	// reminderBootDelay and reminderInterval are when a Reminder checks:
	// after it starts, then again and again.
	reminderBootDelay = 10 * time.Minute
	reminderInterval  = 6 * time.Hour
)

var reminderRetry = retry.CombinedStrategy(
	retry.ExponentialStrategy(10*time.Millisecond, 500*time.Millisecond),
	retry.LimitStrategy(10),
)

// ReminderConfig is what a Reminder needs. Now, BootDelay and Interval
// have defaults.
type ReminderConfig struct {
	// Storage records the last reminder for every process sharing it.
	Storage       storageapi.Service
	Notifications browserapi.Notifications
	// Config answers memory_reminder_enabled, which is true when unset.
	Config configedit.Getter
	// FS and DataPath locate the memory module.
	FS       workspaceapi.FileSystem
	DataPath string
	// Backlog counts the conversations dream has yet to read.
	Backlog func(context.Context) (int, error)

	Now                 func() time.Time
	BootDelay, Interval time.Duration
}

// reminderDoc is the last reminder, in Unix nanoseconds.
type reminderDoc struct {
	LastAt int64
}

// A Reminder tells the user when Rune Agent has conversations to learn
// from, at most once a day across the processes sharing its storage.
type Reminder struct {
	cfg     ReminderConfig
	enabled configedit.Bool
}

// NewReminder returns a Reminder configured by cfg.
func NewReminder(cfg ReminderConfig) *Reminder {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.BootDelay == 0 {
		cfg.BootDelay = reminderBootDelay
	}
	if cfg.Interval == 0 {
		cfg.Interval = reminderInterval
	}
	return &Reminder{cfg: cfg, enabled: cfg.Config.GetBool(memoryReminderEnabledKey)}
}

// Run checks BootDelay after it starts, then every Interval, until ctx is
// done.
func (r *Reminder) Run(ctx context.Context) {
	t := time.NewTimer(r.cfg.BootDelay)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := r.check(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("memory reminder", "error", err)
		}
		t.Reset(r.cfg.Interval)
	}
}

// check reminds the user when reminders are enabled and dream has at least
// reminderBacklog conversations to read. Before the memory module exists,
// it shows a reminder to start once, ever.
func (r *Reminder) check(ctx context.Context) error {
	enabled, err := r.enabled.Resolve(ctx)
	switch {
	case errors.Is(err, configedit.ErrNotFound):
		enabled = true
	case err != nil:
		return fmt.Errorf("get %s from config: %w", memoryReminderEnabledKey, err)
	}
	if !enabled {
		return nil
	}
	n, err := r.cfg.Backlog(ctx)
	if err != nil {
		return fmt.Errorf("count conversations to learn from: %w", err)
	}
	if n < reminderBacklog {
		return nil
	}
	if !Available(r.cfg.FS, r.cfg.DataPath) {
		_, err := r.cfg.Notifications.NotifyOnce(browserapi.LevelInfo,
			"Rune Agent can learn from your past conversations. Run `agent retro` to start.")
		return err
	}
	claimed, err := r.claim(ctx)
	if err != nil || !claimed {
		return err
	}
	_, err = r.cfg.Notifications.Notify(browserapi.LevelInfo,
		"Rune Agent has %d new conversations to learn from. Run `agent retro` to review them, "+
			"or `agent dream` to only extract memories.", n)
	return err
}

// claim records a reminder now, unless the last was less than
// reminderQuiet ago, and reports whether it did.
func (r *Reminder) claim(ctx context.Context) (bool, error) {
	now := r.cfg.Now().UnixNano()
	err := r.cfg.Storage.Create(ctx, reminderDocID, &reminderDoc{LastAt: now})
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, storageapi.ErrAlreadyExists) {
		return false, fmt.Errorf("claim memory reminder: %w", err)
	}
	var last reminderDoc
	claimed := false
	err = storageapi.ConsistentUpdate(ctx, r.cfg.Storage, reminderDocID, &last, reminderRetry,
		func() ([]storageapi.Update, []storageapi.Precondition) {
			claimed = now-last.LastAt >= int64(reminderQuiet)
			if !claimed {
				return nil, nil
			}
			return []storageapi.Update{{FieldPath: []string{"LastAt"}, Value: now}},
				[]storageapi.Precondition{{FieldPath: []string{"LastAt"}, Value: last.LastAt}}
		})
	if err != nil {
		return false, fmt.Errorf("claim memory reminder: %w", err)
	}
	return claimed, nil
}
