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
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"unstable.build/rune/internal/debug"
)

// recordedNotifications keeps the notifications shown; NotifyOnce shows a
// message once.
type recordedNotifications struct {
	mu    sync.Mutex
	shown []string
	once  map[string]bool
}

func (n *recordedNotifications) Notify(_ browserapi.NotificationLevel, msg string, args ...any) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.shown = append(n.shown, fmt.Sprintf(msg, args...))
	return "", nil
}

func (n *recordedNotifications) NotifyOnce(level browserapi.NotificationLevel, msg string, args ...any) (string, error) {
	n.mu.Lock()
	text := fmt.Sprintf(msg, args...)
	if n.once == nil {
		n.once = map[string]bool{}
	}
	seen := n.once[text]
	n.once[text] = true
	n.mu.Unlock()
	if seen {
		return "", nil
	}
	return n.Notify(level, "%s", text)
}

func (*recordedNotifications) UpdateNotificationProgress(string, string, int64, int64) error {
	return nil
}

func (n *recordedNotifications) messages() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.shown...)
}

const backlogReminder = "Rune Agent has 7 new conversations to learn from. Run `agent retro` to review them, " +
	"or `agent dream` to only extract memories."

type reminderFixture struct {
	storage storageapi.Service
	notes   *recordedNotifications
	backlog int
	now     time.Time
	module  bool
	config  *memConfig
}

func newReminderFixture() *reminderFixture {
	return &reminderFixture{
		storage: storagestub.NewInMemoryService(),
		notes:   &recordedNotifications{},
		backlog: 7,
		now:     time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC),
		module:  true,
		config:  &memConfig{key: "unset"},
	}
}

// reminder returns a Reminder of another process sharing f's storage.
func (f *reminderFixture) reminder() *Reminder {
	fs := &stubFileSystem{statErr: map[string]error{}}
	if !f.module {
		fs.statErr["/memory/go.mod"] = os.ErrNotExist
	}
	return NewReminder(ReminderConfig{
		Storage:       f.storage,
		Notifications: f.notes,
		Config:        f.config,
		FS:            fs,
		DataPath:      "/memory",
		Backlog:       func(context.Context) (int, error) { return f.backlog, nil },
		Now:           func() time.Time { return f.now },
	})
}

func TestReminder(t *testing.T) {
	ctx := context.Background()

	t.Run("reminds once a day across processes", func(t *testing.T) {
		f := newReminderFixture()
		a, b := f.reminder(), f.reminder()

		require.NoError(t, a.check(ctx))
		require.NoError(t, b.check(ctx))
		f.now = f.now.Add(6 * time.Hour)
		require.NoError(t, a.check(ctx))
		require.NoError(t, b.check(ctx))
		assert.Equal(t, []string{backlogReminder}, f.notes.messages())

		f.now = f.now.Add(15 * time.Hour)
		require.NoError(t, b.check(ctx))
		require.NoError(t, a.check(ctx))
		assert.Equal(t, []string{backlogReminder, backlogReminder}, f.notes.messages())
	})

	t.Run("waits for five conversations", func(t *testing.T) {
		f := newReminderFixture()
		f.backlog = 4
		r := f.reminder()

		require.NoError(t, r.check(ctx))
		assert.Empty(t, f.notes.messages())

		f.backlog = 5
		require.NoError(t, r.check(ctx))
		assert.Len(t, f.notes.messages(), 1)
	})

	t.Run("can be turned off", func(t *testing.T) {
		f := newReminderFixture()
		f.config = &memConfig{key: memoryReminderEnabledKey, enabled: false}

		require.NoError(t, f.reminder().check(ctx))
		assert.Empty(t, f.notes.messages())
	})

	t.Run("without a memory module, reminds to start once", func(t *testing.T) {
		f := newReminderFixture()
		f.module = false
		r := f.reminder()

		require.NoError(t, r.check(ctx))
		f.now = f.now.Add(48 * time.Hour)
		require.NoError(t, r.check(ctx))
		assert.Equal(t, []string{"Rune Agent can learn from your past conversations. Run `agent retro` to start."},
			f.notes.messages())
	})

	t.Run("runs after its boot delay and every interval", func(t *testing.T) {
		f := newReminderFixture()
		checks := make(chan struct{}, 10)
		r := NewReminder(ReminderConfig{
			Storage:       f.storage,
			Notifications: f.notes,
			Config:        f.config,
			FS:            &stubFileSystem{statErr: map[string]error{}},
			DataPath:      "/memory",
			Backlog: func(context.Context) (int, error) {
				checks <- struct{}{}
				return 0, nil
			},
			BootDelay: time.Millisecond,
			Interval:  time.Millisecond,
		})
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go debug.CapturePanicReport(func() {
			defer close(done)
			r.Run(ctx)
		})
		<-checks
		<-checks
		cancel()
		<-done
	})
}
