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

package retro

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSystemPrompt(t *testing.T) {
	prompt := SystemPrompt("retro-2026-05-08")
	assert.Contains(t, prompt, `FetchDialogue(ctx, "retro-2026-05-08")`)
	assert.Contains(t, prompt, "Ask one question at a time")
	assert.Contains(t, prompt, `"What went well?", "What didn't?"`)
	assert.Contains(t, prompt, "never call the period a week")
	assert.Contains(t, prompt, "never ask which memories are wrong")
	assert.Contains(t, prompt, "at most five questions")
	assert.Contains(t, prompt, "Only a clear answer is a signal")
	assert.NotContains(t, prompt, "categories one at a time")
	assert.Contains(t, prompt, "Never edit memories the user didn't discuss.")
	assert.Contains(t, prompt, "call finish_retrospective")
	assert.Contains(t, prompt, "Never edit engine.go or engine_test.go")
}
