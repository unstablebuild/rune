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

package builtins

import "embed"

// Explore contains the embedded builtin explore skill definition.
//
//go:embed explore/SKILL.md
var Explore []byte

// Plan contains the embedded builtin plan skill definition.
//
//go:embed plan/SKILL.md
var Plan []byte

// RuneHUD makes the HUD skill available without a filesystem installation.
//
//go:embed rune-hud/SKILL.md
var RuneHUD []byte

// References contains only the read-only companions of built-in skills.
// Skill bodies stay separate so they still load through the skill tool.
//
//go:embed rune-hud/references/*.md
var References embed.FS
