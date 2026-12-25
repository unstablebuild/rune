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

package dream

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSystemPrompt(t *testing.T) {
	t.Run("contains data path", func(t *testing.T) {
		prompt := systemPrompt("/tmp/memories", nil, "", "", false)
		assert.Contains(t, prompt, "/tmp/memories")
	})

	t.Run("contains key instructions", func(t *testing.T) {
		prompt := systemPrompt("/tmp/memories", nil, "", "", false)
		assert.Contains(t, prompt, "go build")
		assert.Contains(t, prompt, "go test")
		assert.Contains(t, prompt, "ID()")
		assert.Contains(t, prompt, "Content()")
		assert.Contains(t, prompt, "Register")
		assert.Contains(t, prompt, "init()")
	})

	t.Run("keeps edits out of the files Rune owns", func(t *testing.T) {
		prompt := systemPrompt("/tmp/memories", nil, "", "", false)
		assert.Contains(t, prompt, `RegisterCategory("tag", Is[NewCategoryMemory])`)
		assert.Contains(t, prompt, "Never edit engine.go or engine_test.go")
		assert.Contains(t, refineSystemPrompt(), "adjust in recall.go")
		assert.Contains(t, refineSystemPrompt(), "Never edit engine.go or engine_test.go")
		assert.NotContains(t, refineSystemPrompt(), "main.go")
		assert.Contains(t, consolidateSystemPrompt(), "Never edit engine.go or\nengine_test.go")
	})

	t.Run("consolidation merges without changing what memories claim", func(t *testing.T) {
		prompt := consolidateSystemPrompt()
		assert.Contains(t, prompt, "Exact duplicates say the same thing")
		assert.Contains(t, prompt, "implements ConsolidatedFrom with the IDs of the memories it\n   merges")
		assert.Contains(t, prompt, "Distinct memories only look alike. Leave them unchanged.")
		assert.Contains(t, prompt, "Never change what a memory claims beyond merging")
	})

	t.Run("with remember, existing memories are checked first", func(t *testing.T) {
		prompt := systemPrompt("/tmp/memories", nil, "", "", true)
		assert.Contains(t, prompt, "Before\nwriting a memory, call remember with its gist")
		assert.Contains(t, prompt, "raise its Confidence to Confirmed")
		assert.Contains(t, prompt, "Supersedes")
		assert.Contains(t, prompt, "To consolidate 3+ episodes that teach the same lesson, find them with\n  remember.")
		assert.NotContains(t, systemPrompt("/tmp/memories", nil, "", "", false), "call remember")
	})

	t.Run("includes existing categories", func(t *testing.T) {
		cats := []string{"GoIdiomMemory", "BugFixMemory"}
		prompt := systemPrompt("/tmp/memories", cats, "", "", false)
		assert.Contains(t, prompt, "GoIdiomMemory")
		assert.Contains(t, prompt, "BugFixMemory")
		assert.Contains(t, prompt, "Existing Categories")
	})

	t.Run("omits categories section when empty", func(t *testing.T) {
		prompt := systemPrompt("/tmp/memories", nil, "", "", false)
		assert.NotContains(t, prompt, "Existing Categories")
	})

	t.Run("uses default source dialogue section", func(t *testing.T) {
		prompt := systemPrompt("/tmp/memories", nil, "", "", false)
		assert.Contains(t, prompt, "## Source Dialogue Tracking")
		assert.Contains(t, prompt, "FetchDialogue(ctx,")
	})

	t.Run("replaces source dialogue section", func(t *testing.T) {
		custom := "## Custom Source\n\nUse FetchCustom(ctx, id)."
		prompt := systemPrompt("/tmp/memories", nil, custom, "", false)
		assert.Contains(t, prompt, "## Custom Source")
		assert.NotContains(t, prompt, "## Source Dialogue Tracking")
	})

	t.Run("replaces fetch helper in examples", func(t *testing.T) {
		prompt := systemPrompt("/tmp/memories", nil, "", "FetchClaudeDialogue", false)
		assert.Contains(t, prompt, "FetchClaudeDialogue(ctx,")
		assert.NotContains(t, prompt, "FetchDialogue(ctx,")
	})

	t.Run("custom source and helper together", func(t *testing.T) {
		custom := "## Claude Source\n\nUse FetchClaudeDialogue."
		prompt := systemPrompt("/tmp/memories", nil, custom, "FetchClaudeDialogue", false)
		assert.Contains(t, prompt, "## Claude Source")
		assert.Contains(t, prompt, "FetchClaudeDialogue(ctx,")
		assert.NotContains(t, prompt, "FetchDialogue(ctx,")
	})
}
