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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// recordingSubscriber keeps the editor event handler subscribed last.
type recordingSubscriber struct {
	types   []textapi.EventType
	handler textapi.EventHandler
}

func (s *recordingSubscriber) SubscribeEvents(types []textapi.EventType, h textapi.EventHandler) error {
	s.types, s.handler = types, h
	return nil
}

// splitWindowManager records the handlers shown by Split.
type splitWindowManager struct {
	recordingWindowManager
	splits []browserapi.Handler
}

func (m *splitWindowManager) Split(
	_ browserapi.Orientation, _ browserapi.Window, h browserapi.Handler,
) (browserapi.Window, error) {
	m.splits = append(m.splits, h)
	return nil, nil
}

type failingOpener struct {
	recordingOpener
	err error
}

func (o *failingOpener) Open(workspaceapi.URI) (browserapi.Handler, error) { return nil, o.err }

func TestPlanEditorEditPlan(t *testing.T) {
	const path = "/data dir/plans/20260101-000000-plan.md"
	planURI := mustURI(t, "file:///data%20dir/plans/20260101-000000-plan.md")
	otherURI := mustURI(t, "file:///work/repo/main.go")

	tests := []struct {
		name       string
		events     []textapi.Event
		done       bool
		wantSaved  int
		wantClosed int
		wantExits  []bool
	}{
		{
			name:      "a save of the plan's tab",
			events:    []textapi.Event{{Type: textapi.EventTypeFlush, URI: planURI}},
			wantSaved: 1,
			wantExits: []bool{false},
		},
		{
			name: "other tabs",
			events: []textapi.Event{
				{Type: textapi.EventTypeFlush, URI: otherURI},
				{Type: textapi.EventTypeClose, URI: otherURI},
			},
			wantExits: []bool{false, false},
		},
		{
			name: "closing the plan's tab ends the subscription",
			events: []textapi.Event{
				{Type: textapi.EventTypeFlush, URI: planURI},
				{Type: textapi.EventTypeClose, URI: planURI},
			},
			wantSaved:  1,
			wantClosed: 1,
			wantExits:  []bool{false, true},
		},
		{
			name:      "a done edit ends the subscription",
			events:    []textapi.Event{{Type: textapi.EventTypeFlush, URI: planURI}},
			done:      true,
			wantExits: []bool{true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sub := &recordingSubscriber{}
			opener := &recordingOpener{}
			wm := &splitWindowManager{}
			e := planEditor{events: sub, o: opener, wm: wm}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var saved, closed int
			require.NoError(t, e.EditPlan(ctx, path, func() { saved++ }, func() { closed++ }))

			require.Len(t, opener.openedURIs(), 1)
			assert.True(t, opener.openedURIs()[0].Equal(planURI), "opens %s", opener.openedURIs()[0])
			assert.Len(t, wm.splits, 1, "the plan shows in a window of its own")
			assert.ElementsMatch(t, []textapi.EventType{textapi.EventTypeFlush, textapi.EventTypeClose}, sub.types)

			if tt.done {
				cancel()
			}
			var exits []bool
			for _, ev := range tt.events {
				exits = append(exits, sub.handler.Handle(context.Background(), ev))
			}
			assert.Equal(t, tt.wantExits, exits)
			assert.Equal(t, tt.wantSaved, saved)
			assert.Equal(t, tt.wantClosed, closed)
		})
	}

	t.Run("a plan that cannot open", func(t *testing.T) {
		wm := &splitWindowManager{}
		e := planEditor{
			events: &recordingSubscriber{},
			o:      &failingOpener{err: errors.New("no such scheme")},
			wm:     wm,
		}
		err := e.EditPlan(context.Background(), path, func() {}, func() {})
		assert.ErrorContains(t, err, "no such scheme")
		assert.Empty(t, wm.splits)
	})
}
