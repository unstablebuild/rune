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

package shader

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/cell"
)

func TestLazyStartsWhenDrawn(t *testing.T) {
	made := 0
	newLazy := func() *Lazy {
		return NewLazy(func() *Component {
			made++
			return New(component.NewString("abc"), Nop(), term.NopInterrupter(), 10, time.Hour)
		})
	}
	l := newLazy()
	l.Resize(3, 1)
	assert.False(t, l.Done())
	assert.Zero(t, made, "nothing plays before it shows")

	w := cell.NewBufferWriter(context.Background(), 3, 1)
	l.Draw(w)
	l.Draw(w)
	assert.Equal(t, 1, made)
	assert.Equal(t, 'a', w.RawCells()[0][0].Ch, "it draws as the Component does")
	assert.False(t, l.Done())
	require.NoError(t, l.Close())
	require.Eventually(t, l.Done, time.Second, time.Millisecond)

	closed := newLazy()
	require.NoError(t, closed.Close())
	closed.Draw(cell.NewBufferWriter(context.Background(), 3, 1))
	assert.Equal(t, 1, made, "a closed Lazy never starts")
}
