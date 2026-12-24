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

package ide

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/term"
	gomock "go.uber.org/mock/gomock"
	"unstable.build/rune/internal/browser/browsertest"
	"unstable.build/rune/internal/term/animframe"
)

func TestBrowserAdapterInterrupt(t *testing.T) {
	animation := animframe.NewContext(context.Background())
	tests := []struct {
		name string
		ctx  context.Context
	}{
		{name: "an interrupt", ctx: context.Background()},
		{name: "the interrupt of an animation frame", ctx: animation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := browsertest.NewMockBrowser(gomock.NewController(t))
			var got term.Event
			b.EXPECT().PublishEvent(gomock.Any()).DoAndReturn(func(ev term.Event) error {
				got = ev
				return nil
			})

			require.NoError(t, newBrowserAdapter(b).Interrupt(tt.ctx))

			assert.Equal(t, term.EventInterrupt, got.Type)
			assert.Equal(t, tt.ctx, got.Context)
			assert.Equal(t, animframe.FromContext(tt.ctx), animframe.IsEvent(got))
		})
	}
}
