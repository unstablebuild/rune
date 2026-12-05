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

// Package main is a tiny program with a deliberate off-by-one bug for
// the debugger tool's e2e tests: Sum iterates one past n, so Sum(5)
// returns 21 instead of 15.
package main

// Sum returns 1 + 2 + ... + n.
func Sum(n int) int {
	total := 0
	for i := 1; i <= n+1; i++ {
		total += i
	}
	return total
}
