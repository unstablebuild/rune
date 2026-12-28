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

package agentools

import (
	"log/slog"

	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/configedit"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/workspace/walkdir"
)

// Config holds optional configuration for the default tool set.
type Config struct {
	// MaxLineBytes is the per-line truncation limit for read_file output.
	// 0 uses agent.DefaultMaxLineBytes.
	MaxLineBytes int
}

// DefaultTools returns all available tools pre-configured with the
// workspace working directory and the shared FileTracker that should
// be passed to LSPTools and SyntaxTools. lsp, which may be nil for a
// host without language servers, hears of the files apply_patch writes.
//
// cfg is mandatory: the bash tool reads force_builtin_tools from it to
// decide whether to reject bare grep invocations. Tests that have no
// workspace configuration should pass configedit.NopConfig().
//
// searcher is mandatory too: search_content searches through it when
// it can. Pass NoIndex() for a workspace without an index.
func DefaultTools(
	fs workspaceapi.FileSystem,
	exec workspaceapi.Executor,
	cwd workspaceapi.URI,
	lsp semanticapi.LSP,
	searcher searchapi.Searcher,
	toolsCfg Config,
	cfg configedit.Getter,
) ([]agent.Tool, *FileTracker) {
	if cfg == nil {
		panic("agentools.DefaultTools: cfg must not be nil; pass configedit.NopConfig() in tests")
	}
	if searcher == nil {
		panic("agentools.DefaultTools: searcher must not be nil; pass NoIndex() when there is no index")
	}
	tracker := NewFileTracker()
	// Match the IDE fuzzy finder: skip .gitignore'd and swap files in the
	// agent's file-walking tools. Degrade to no filter on schemes without a
	// gitignore (e.g. in-memory docs:///).
	var ignore walkdir.Filter
	if m, err := vctrl.LoadGitignore(fs); err != nil {
		slog.Warn("agentools: load gitignore matcher", "error", err)
	} else {
		ignore = m
	}
	return []agent.Tool{
		newReadFile(fs, cwd, tracker, toolsCfg.MaxLineBytes),
		newApplyPatch(fs, cwd, tracker, lsp),
		newSearch(fs, cwd, tracker, ignore, searcher),
		newFindFiles(fs, cwd, tracker, ignore),
		newBash(exec, cwd, cfg),
		newCompact(),
	}, tracker
}

// SessionTools returns session management tools for a
// parent agent session. The agents slice is embedded in
// the agent tool's description. skillRegistry adds
// agent-type skills to the description. childEvents
// receives sub-agent events for TUI rendering. Sub-agents
// do NOT receive these tools.
func SessionTools(
	spawner agent.Spawner, agents []agent.AgentSummary,
	childEvents chan<- agent.ChildEvent,
	skillRegistry *skills.SkillRegistry,
) []agent.Tool {
	return []agent.Tool{
		NewAgentTool(spawner, agents, childEvents, skillRegistry),
	}
}

// MemoryTools returns remember, which searches the memory module in
// memoryPath, and recall_conversation, which reads the conversation a
// memory came from. Both fail gracefully until the module exists.
func MemoryTools(
	fs workspaceapi.FileSystem, searcher searchapi.Searcher, store dialoguemanager.Store,
	memoryPath, transcriptsDir string,
) []agent.Tool {
	return []agent.Tool{
		NewRemember(searcher, fs, memoryPath),
		NewRecallConversation(fs, dialoguemanager.SharedStore(store), memoryPath, transcriptsDir),
	}
}

// TurnTools returns the tools that work with the agent loop's turn
// mechanisms: the document tools read the documents agent.Config.Documents
// keeps, pin and mark_subtask feed the turn policy, and policy lets the
// acting model write it. The policy tool is left out for
// agent.PolicyAuthorSide and agent.PolicyAuthorOff.
func TurnTools(author agent.PolicyAuthor) []agent.Tool {
	tools := []agent.Tool{newPin(), newMarkSubtask()}
	tools = append(tools, DocumentTools()...)
	if author != agent.PolicyAuthorSide && author != agent.PolicyAuthorOff {
		tools = append(tools, newPolicy())
	}
	return tools
}

// HistoryTools names the tools that read what earlier work left: the ones
// MemoryTools and ConversationTools return.
var HistoryTools = []string{
	"remember", "recall_conversation", "list_conversations", "remember_deeply", "search_conversations",
}

// ConversationTools returns list_conversations, remember_deeply and
// search_conversations, over the transcripts the store writes in
// transcriptsDir. Always registered; tools fail gracefully if the store is
// empty. Private conversations are left out.
func ConversationTools(
	store dialoguemanager.Store, fs workspaceapi.FileSystem, searcher searchapi.Searcher, transcriptsDir string,
) []agent.Tool {
	store = dialoguemanager.SharedStore(store)
	return []agent.Tool{
		&listConversationsTool{store: store, transcriptsDir: transcriptsDir},
		&rememberDeeplyTool{searcher: searcher, store: store, fs: fs, transcriptsDir: transcriptsDir},
		&searchConversationsTool{searcher: searcher, store: store, fs: fs, transcriptsDir: transcriptsDir},
	}
}
