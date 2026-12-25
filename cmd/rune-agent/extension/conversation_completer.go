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
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
)

// conversationCompleter backs the '@' completion band of the chat id with
// the other chats, of every workspace, whose agents it can consult.
type conversationCompleter struct {
	h  *aiEditorHandler
	id string
}

// Candidates lists the chats that talk_to_agent accepts from the chat c.id,
// sub-agents' dialogues aside: running ones first, then those of this
// workspace, then the rest, originals before copies, each lot most
// recently updated first. The store is read on the first Next, off the
// event loop.
func (c *conversationCompleter) Candidates(
	context.Context, string,
) (iterator.Iterator[string], error) {
	return &chatCandidates{c: c}, nil
}

// chatCandidates iterates over the candidates of a conversationCompleter.
type chatCandidates struct {
	c      *conversationCompleter
	loaded bool
	ids    []string
	err    error
}

func (it *chatCandidates) Next(ctx context.Context) (string, bool) {
	if !it.loaded {
		it.loaded = true
		it.ids, it.err = it.c.chats(ctx)
	}
	if len(it.ids) == 0 {
		return "", false
	}
	id := it.ids[0]
	it.ids = it.ids[1:]
	return string(dialoguetui.ConversationIcon) + " " + id, true
}

func (it *chatCandidates) Err() error { return it.err }

func (it *chatCandidates) Close() error { return nil }

func (c *conversationCompleter) chats(ctx context.Context) ([]string, error) {
	it, err := c.h.dialogueStore.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("dialogue store list: %w", err)
	}
	all, err := iterator.ToSlice(ctx, it)
	if err != nil {
		return nil, fmt.Errorf("dialogue store list collect: %w", err)
	}
	running := make(map[string]int)
	for i, id := range c.h.runningChats() {
		running[id] = i
	}
	headers := all[:0]
	for _, d := range all {
		if d.ID != "" && !d.SubAgent && peerTargetError(d, c.id) == nil {
			headers = append(headers, d)
		}
	}
	elsewhere := func(d dialoguemanager.DialogueHeader) bool {
		ws, ok := d.Workspace()
		return !ok || !ws.Equal(c.h.cwd)
	}
	slices.SortStableFunc(headers, func(a, b dialoguemanager.DialogueHeader) int {
		ra, aRuns := running[a.ID]
		rb, bRuns := running[b.ID]
		switch {
		case aRuns && bRuns:
			return cmp.Compare(ra, rb)
		case aRuns:
			return -1
		case bRuns:
			return 1
		}
		return cmp.Or(
			compareBool(elsewhere(a), elsewhere(b)),
			compareBool(a.ForkOf != "", b.ForkOf != ""),
			b.UpdatedAt.Compare(a.UpdatedAt),
		)
	})
	ids := make([]string, len(headers))
	for i, d := range headers {
		ids[i] = d.ID
	}
	return ids, nil
}

// compareBool orders false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// Resolve strips the icon prefix Candidates added and builds the chat's
// attachment.
func (c *conversationCompleter) Resolve(candidate string) (dialoguetui.Attachment, bool) {
	id, ok := strings.CutPrefix(candidate, string(dialoguetui.ConversationIcon)+" ")
	if !ok || id == "" {
		return dialoguetui.Attachment{}, false
	}
	return dialoguetui.NewConversationAttachment(id), true
}
