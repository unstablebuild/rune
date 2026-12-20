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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// tabsBrowser opens a tab of its own for every uri.
type tabsBrowser struct {
	tabs map[string]browserapi.Handler
}

func (b *tabsBrowser) Tab(
	uri workspaceapi.URI, _ rune, _ string, h browserapi.Handler,
) (browserapi.Handler, error) {
	if t, ok := b.tabs[uri.String()]; ok {
		return t, nil
	}
	t := &nopHandler{}
	b.tabs[uri.String()] = t
	return t, nil
}

func (b *tabsBrowser) Open(uri workspaceapi.URI) (browserapi.Handler, error) {
	return b.Tab(uri, 0, "", nil)
}

func (b *tabsBrowser) Resource(uri workspaceapi.URI) (browserapi.Handler, bool) {
	t, ok := b.tabs[uri.String()]
	return t, ok
}

func (b *tabsBrowser) CloseTab(uri workspaceapi.URI) error {
	if _, ok := b.tabs[uri.String()]; !ok {
		return errors.New("no tab")
	}
	delete(b.tabs, uri.String())
	return nil
}

func TestOwnedCloseTab(t *testing.T) {
	uri, err := workspaceapi.ParseURI("file:///a.go")
	require.NoError(t, err)
	suite := []struct {
		name  string
		nil   bool
		setup func(o *Owned, b *tabsBrowser)
		want  error
		// open is whether the tab is open after CloseTab.
		open bool
	}{
		{
			name: "a tab it created",
			setup: func(o *Owned, b *tabsBrowser) {
				_, _ = o.Tab(b, uri, 0, "", nil)
			},
		},
		{
			name: "a tab Open created",
			setup: func(o *Owned, b *tabsBrowser) {
				_, _ = o.Open(b, uri)
			},
		},
		{
			name: "a tab that was open before",
			setup: func(o *Owned, b *tabsBrowser) {
				_, _ = b.Open(uri)
				_, _ = o.Open(b, uri)
			},
			want: ErrNotOwner,
			open: true,
		},
		{
			name: "a tab closed and opened again by another",
			setup: func(o *Owned, b *tabsBrowser) {
				_, _ = o.Tab(b, uri, 0, "", nil)
				_ = b.CloseTab(uri)
				_, _ = b.Open(uri)
			},
			want: ErrNotOwner,
			open: true,
		},
		{
			name:  "a tab it never created",
			setup: func(*Owned, *tabsBrowser) {},
			want:  ErrNotOwner,
		},
		{
			name: "a nil Owned",
			nil:  true,
			setup: func(o *Owned, b *tabsBrowser) {
				_, _ = o.Tab(b, uri, 0, "", nil)
			},
			want: ErrNotOwner,
			open: true,
		},
	}
	for _, tt := range suite {
		t.Run(tt.name, func(t *testing.T) {
			b := &tabsBrowser{tabs: make(map[string]browserapi.Handler)}
			o := new(Owned)
			if tt.nil {
				o = nil
			}
			tt.setup(o, b)
			assert.ErrorIs(t, o.CloseTab(b, uri), tt.want)
			_, open := b.Resource(uri)
			assert.Equal(t, tt.open, open)
		})
	}
}
