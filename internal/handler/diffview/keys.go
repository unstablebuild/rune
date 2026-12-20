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

package diffview

import (
	"context"

	"github.com/unstablebuild/rune-go-sdk/term"
)

// Match is how the keys typed in a pane or in the tree match the key
// bindings of a review.
type Match uint8

const (
	// MatchNone means no binding starts with the keys.
	MatchNone Match = iota
	// MatchPrefix means a binding starts with the keys and waits for
	// more.
	MatchPrefix
	// MatchFull means the keys ran a binding.
	MatchFull
)

// keyBuffer holds the keys typed toward a binding and hands the editor,
// in the order they were typed, the keys no binding takes.
type keyBuffer struct {
	pending []term.KeyComb
}

// keyState is how ready the editor of a pane or of the tree is for the
// keys of a binding.
type keyState uint8

const (
	// keysBusy means the editor is partway through a command of its
	// own, or typing text: every key goes to it.
	keysBusy keyState = iota
	// keysReady means the editor is ready for a command.
	keysReady
	// keysVisual means the editor of a pane is selecting rows, which only
	// the bindings that act on a selection take.
	keysVisual
)

// handle feeds ev to match along with the keys pending before it, while
// state reports that the editor is ready for a command or selecting.
// When no binding starts with them, the first pending key goes to
// forward and the rest are matched again, so a key that only looked like
// the start of a binding still reaches the editor; when that key leaves
// the editor partway through a command of its own, such as z or f, the
// rest go to forward as they are, since they belong to that command.
func (b *keyBuffer) handle(
	ev term.Event,
	match func(keys []term.KeyComb, visual bool) Match,
	forward func(term.Event) (exit, handled bool),
	state func() keyState,
) (exit, handled bool) {
	if match == nil || (len(b.pending) == 0 && state() == keysBusy) {
		return forward(ev)
	}
	b.pending = append(b.pending, ev.KeyComb())
	for {
		switch match(b.pending, state() == keysVisual) {
		case MatchFull:
			b.pending = nil
			return false, true
		case MatchPrefix:
			return false, true
		}
		if len(b.pending) == 1 {
			b.pending = nil
			return forward(ev)
		}
		first := b.pending[0]
		b.pending = b.pending[1:]
		_, _ = forward(keyEvent(first))
		if state() == keysBusy {
			rest := b.pending[:len(b.pending)-1]
			b.pending = nil
			for _, k := range rest {
				_, _ = forward(keyEvent(k))
			}
			return forward(ev)
		}
	}
}

func keyEvent(k term.KeyComb) term.Event {
	return term.Event{Type: term.EventKey, Key: k.Key, Ch: k.Ch, Mod: k.Mod}
}

// readOnly refuses every edit made through the editor of a buffer. The
// rows of a pane or of the tree load below it, with ReloadContents.
type readOnly struct{}

func (readOnly) Edit(
	_ context.Context, start, _ term.Coordinates, _ string,
) (from, to term.Coordinates, old string) {
	return start, start, ""
}
