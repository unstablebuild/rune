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

package extension

import (
	"context"
	"fmt"
	"net/url"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// planEditor shows plans in editor tabs, as agentools.PlanEditor. Plans
// are files of the extension's data directory, which is on the IDE host,
// so they open as local files even in a remote workspace.
type planEditor struct {
	events interface {
		SubscribeEvents([]textapi.EventType, textapi.EventHandler) error
	}
	o  browserapi.ResourceOpener
	wm browserapi.WindowManager
}

func (e planEditor) EditPlan(ctx context.Context, path string, saved, closed func()) error {
	uri, err := workspaceapi.ParseURI((&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		return err
	}
	// A subscription of its own keeps the plan's events from waiting
	// behind, or being dropped with, the cursor events of every tab. It
	// ends at the first event after ctx is done.
	err = e.events.SubscribeEvents(
		[]textapi.EventType{textapi.EventTypeFlush, textapi.EventTypeClose},
		textapi.FuncEventHandler(func(_ context.Context, ev textapi.Event) bool {
			if ctx.Err() != nil {
				return true
			}
			if !ev.URI.Equal(uri) {
				return false
			}
			if ev.Type == textapi.EventTypeClose {
				closed()
				return true
			}
			saved()
			return false
		}))
	if err != nil {
		return fmt.Errorf("watch %s: %w", path, err)
	}
	tab, err := e.o.Open(uri)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	win, err := e.wm.Focus()
	if err != nil {
		return fmt.Errorf("show %s: %w", path, err)
	}
	// Splitting keeps the chat, which shows the plan as last saved, in
	// sight; a tab already shown gets its window focused instead.
	if _, err := e.wm.Split(browserapi.OrientationDefault, win, tab); err != nil {
		return fmt.Errorf("show %s: %w", path, err)
	}
	return nil
}
