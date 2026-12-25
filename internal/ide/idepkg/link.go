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

package idepkg

import (
	"fmt"
	"os"
)

const (
	// tmpLinkSuffix names a link being created to replace another.
	tmpLinkSuffix = ".tmp"
	// oldLinkSuffix names a link moved aside while it is being replaced.
	oldLinkSuffix = ".old"
)

// swapDirLink points link at target, an absolute directory path,
// replacing whatever link already names. The new link is made at
// aside<tmpLinkSuffix> and, where the platform needs it, the old one is
// moved to aside<oldLinkSuffix>; aside must be on the volume of link and
// outside the tree of links it belongs to, so that no name staged at it
// can be another link.
// When it fails, link is left as it was. A crash midway leaves those
// staged links behind for Reconcile.
func swapDirLink(target, link, aside string) error {
	tmpLink := aside + tmpLinkSuffix
	_ = os.Remove(tmpLink)
	if err := createDirLink(target, tmpLink); err != nil {
		return fmt.Errorf("link lib dir: %w", err)
	}
	if err := replaceDirLink(tmpLink, link, aside+oldLinkSuffix); err != nil {
		_ = os.Remove(tmpLink)
		return fmt.Errorf("replace lib link: %w", err)
	}
	return nil
}
