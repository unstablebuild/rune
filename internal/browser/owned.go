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

package browser

import (
	"errors"
	"sync"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// ErrNotOwner is returned by Owned.CloseTab for a tab the client did not
// create.
var ErrNotOwner = errors.New("tab not created by the caller")

// Owned is the tabs a client of a Browser created, for CloseTab to close
// those and no others. A tab is owned by identity: one the user closed
// and opened again is no longer the client's. A nil Owned owns nothing.
// It is safe for concurrent use; its methods take no lock of the
// Browser.
type Owned struct {
	mu   sync.Mutex
	tabs map[string]browserapi.Handler
}

// OwnedBrowser is what Owned creates and closes tabs with.
type OwnedBrowser interface {
	Tab(uri workspaceapi.URI, icon rune, name string, h browserapi.Handler) (browserapi.Handler, error)
	Open(uri workspaceapi.URI) (browserapi.Handler, error)
	Resource(uri workspaceapi.URI) (browserapi.Handler, bool)
	CloseTab(uri workspaceapi.URI) error
}

// Tab creates a tab as WindowManager.Tab does, and owns it unless it
// was open already.
func (o *Owned) Tab(
	b OwnedBrowser, uri workspaceapi.URI, icon rune, name string, h browserapi.Handler,
) (browserapi.Handler, error) {
	if o == nil {
		return b.Tab(uri, icon, name, h)
	}
	_, existed := b.Resource(uri)
	t, err := b.Tab(uri, icon, name, h)
	if err == nil && !existed {
		o.add(uri, t)
	}
	return t, err
}

// Open opens uri as ResourceOpener.Open does, and owns its tab unless it
// was open already.
func (o *Owned) Open(b OwnedBrowser, uri workspaceapi.URI) (browserapi.Handler, error) {
	if o == nil {
		return b.Open(uri)
	}
	_, existed := b.Resource(uri)
	h, err := b.Open(uri)
	if err == nil && !existed {
		o.add(uri, h)
	}
	return h, err
}

// CloseTab closes the tab of uri if o owns it, or else fails with
// ErrNotOwner.
func (o *Owned) CloseTab(b OwnedBrowser, uri workspaceapi.URI) error {
	if o == nil {
		return ErrNotOwner
	}
	live, ok := b.Resource(uri)
	o.mu.Lock()
	owned, mine := o.tabs[uri.String()]
	if mine && (!ok || owned != live) {
		delete(o.tabs, uri.String())
		mine = false
	}
	o.mu.Unlock()
	if !mine {
		return ErrNotOwner
	}
	if err := b.CloseTab(uri); err != nil {
		return err
	}
	o.mu.Lock()
	delete(o.tabs, uri.String())
	o.mu.Unlock()
	return nil
}

func (o *Owned) add(uri workspaceapi.URI, h browserapi.Handler) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.tabs == nil {
		o.tabs = make(map[string]browserapi.Handler)
	}
	o.tabs[uri.String()] = h
}
