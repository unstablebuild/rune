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

package imageuri

import "image"

// MaxShaderChildren is how many renderings of its shader a Component
// keeps.
const MaxShaderChildren = maxShaderChildren

// Err returns why c shows no image, nil while it loads or shows one.
func (c *Component) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Canvases returns the canvases of the renderings c keeps.
func (c *Component) Canvases() []image.Point {
	c.mu.Lock()
	defer c.mu.Unlock()
	canvases := make([]image.Point, len(c.children))
	for i, child := range c.children {
		canvases[i] = child.canvas
	}
	return canvases
}

// Swap shows asset in place of what c shows, as a load that lands late
// does.
func (c *Component) Swap(asset Asset) {
	c.swap(asset)
}
