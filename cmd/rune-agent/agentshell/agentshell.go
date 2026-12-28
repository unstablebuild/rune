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

package agentshell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/searchapi"
	"github.com/unstablebuild/rune-go-sdk/api/semanticapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/syntaxapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/audit"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/configedit"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/llm/llmarg"
	"unstable.build/rune/cmd/rune-agent/mcp"
	"unstable.build/rune/cmd/rune-agent/memory"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/debug"
	mdhandler "unstable.build/rune/internal/handler/markdown"
	"unstable.build/rune/internal/workspace/walkdir"
)

// ErrExit is a sentinel error returned by the exit command.
// Pass it to repl.WithExitError so the REPL exits on this error.
var ErrExit = errors.New("exit")

// MCPInfo provides the state of the MCP servers and the commands that
// manage them.
type MCPInfo interface {
	Servers() []*mcp.ServerInfo
	// Login signs in to a remote server through the browser. out
	// receives the URL of the sign-in page before the browser opens it,
	// and is not called when the server connects without signing in.
	// Login returns once the server is connected with the new sign-in,
	// or when ctx ends.
	Login(ctx context.Context, name string, out func(url string)) error
	// CompleteLogin finishes the sign-in under way for the server with
	// the address the browser was redirected to, for when the redirect
	// cannot reach Rune.
	CompleteLogin(name, redirectURL string) error
	// Logout forgets the server's sign-in and disconnects it.
	Logout(ctx context.Context, name string) error
	// Reconnect connects the server again. The name "all" reconnects
	// every server that failed or needs sign-in.
	Reconnect(ctx context.Context, name string) error
	// Trust asks the user again whether to trust a server the
	// workspace declares, and connects it if the user does.
	Trust(ctx context.Context, name string) error
}

// Option configures the shell.
type Option func(*shell)

// WithMCPInfo sets the MCP info provider for the mcp command.
func WithMCPInfo(info MCPInfo) Option {
	return func(s *shell) { s.mcpInfo = info }
}

// WithHistorySystemPrompt controls whether the history command includes
// system messages. When false (default), system messages are omitted.
func WithHistorySystemPrompt(show bool) Option {
	return func(s *shell) { s.historySystemPrompt = show }
}

// WithAuditStore sets the audit store for the audit command.
func WithAuditStore(store *audit.Store) Option {
	return func(s *shell) { s.auditStore = store }
}

// WithEffort wires the effort command to a getter/setter pair so that
// the agentshell can display and modify the global default reasoning
// effort that applies to all new chats.
func WithEffort(get func() llmapi.ReasoningEffort, set func(llmapi.ReasoningEffort)) Option {
	return func(s *shell) {
		s.getEffort = get
		s.setEffort = set
	}
}

// WithMaxTokens wires the max_tokens command to a getter/setter pair so the
// embedding extension can apply global config changes to live chats.
// get also supplies the summary budget for `chats compact`. set may be nil
// when the shell must not propagate changes.
func WithMaxTokens(get func() int, set func(int)) Option {
	return func(s *shell) {
		s.getMaxTokens = get
		s.setMaxTokens = set
	}
}

// WithDreamModel sets the model the `dream` command uses when no
// --model flag is given. Without this option the dream command falls
// back to the shell's default model.
func WithDreamModel(model string) Option {
	return func(s *shell) { s.dreamModel = model }
}

// WithSearcher gives the `dream` command's agents remember, which searches
// the memory module through search.
func WithSearcher(search searchapi.Searcher) Option {
	return func(s *shell) { s.search = search }
}

// WithRecallLog gives the `dream` command the memories recall added to each
// turn, from which it refines recall.
func WithRecallLog(log *memory.RecallLog) Option {
	return func(s *shell) { s.recallLog = log }
}

// CommandName is the parent REPL command exposed by the agent shell.
const CommandName = "agent"

// New returns a REPL handler backed by the agent shell.
// It panics if wm, llmSvc, skillRegistry, or fs is nil, or if
// memoryDataPath is empty.
func New(
	wm browserapi.WindowManager,
	llmSvc llmapi.Service,
	defaultModel string,
	store dialoguemanager.Store,
	registry *agent.Registry,
	agentsConfig *agent.Cfg,
	cfg configedit.Config,
	skillRegistry *skills.SkillRegistry,
	cwd workspaceapi.URI,
	fs workspaceapi.FileSystem,
	storage storageapi.Service,
	exec workspaceapi.Executor,
	lsp semanticapi.LSP,
	parser syntaxapi.Parser,
	notifications browserapi.Notifications,
	memoryDataPath string,
	opts ...Option,
) textapi.REPLHandler {
	if wm == nil {
		panic("agentshell: WindowManager must not be nil")
	}
	if llmSvc == nil {
		panic("agentshell: llmapi.Service must not be nil")
	}
	if skillRegistry == nil {
		panic("agentshell: SkillRegistry must not be nil")
	}
	if fs == nil {
		panic("agentshell: FileSystem must not be nil")
	}
	if memoryDataPath == "" {
		panic("agentshell: memoryDataPath must not be empty")
	}
	s := &shell{
		wm:             wm,
		llmSvc:         llmSvc,
		defaultModel:   defaultModel,
		store:          store,
		registry:       registry,
		agentsConfig:   agentsConfig,
		cfg:            cfg,
		skillRegistry:  skillRegistry,
		cwd:            cwd,
		fs:             fs,
		storage:        storage,
		exec:           exec,
		lsp:            lsp,
		parser:         parser,
		notifications:  notifications,
		memoryDataPath: memoryDataPath,
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

var _ textapi.REPLHandler = (*shell)(nil)

type shell struct {
	defaultModel        string
	dreamModel          string
	store               dialoguemanager.Store
	registry            *agent.Registry
	agentsConfig        *agent.Cfg
	cfg                 configedit.Config
	mcpInfo             MCPInfo
	wm                  browserapi.WindowManager
	llmSvc              llmapi.Service
	historySystemPrompt bool
	auditStore          *audit.Store
	skillRegistry       *skills.SkillRegistry
	cwd                 workspaceapi.URI
	fs                  workspaceapi.FileSystem
	storage             storageapi.Service
	exec                workspaceapi.Executor
	lsp                 semanticapi.LSP
	parser              syntaxapi.Parser
	notifications       browserapi.Notifications
	memoryDataPath      string
	search              searchapi.Searcher
	recallLog           *memory.RecallLog
	retrospective       Retrospective
	getEffort           func() llmapi.ReasoningEffort
	setEffort           func(llmapi.ReasoningEffort)
	getMaxTokens        func() int
	setMaxTokens        func(int)
}

var commandNames = []string{
	"agents",
	"chats",
	"config",
	"dream",
	"effort",
	"exit",
	"help",
	"mcp",
	"max_tokens",
	"model",
	"models",
	"retro",
	"skills",
	"system-prompt",
	"tools",
	"transcripts",
}

var commandManual = textapi.CommandManual{
	Name:     CommandName,
	Summary:  "Inspect and manage Rune Agent models, chats, tools, skills, and configuration.",
	Synopsis: "<command> [<args>]",
	Commands: []textapi.CommandManual{
		{Name: "agents", Summary: "List configured agent definitions."},
		{
			Name:     "chats",
			Summary:  "Inspect, export, compact, clear, and fork saved conversations.",
			Synopsis: "(list|show|log|export|clear|compact|fork) [<args>]",
			Commands: []textapi.CommandManual{
				{Name: "list", Summary: "List saved conversations."},
				{Name: "show", Summary: "Show message history for a conversation.", Synopsis: "<id>"},
				{Name: "log", Summary: "Show the LLM token audit log for a conversation.", Synopsis: "<id>"},
				{Name: "export", Summary: "Export a conversation or audit log to a temp file.", Synopsis: "[--audit] <id>"},
				{Name: "clear", Summary: "Clear a conversation and archive its previous contents.", Synopsis: "<id>"},
				{Name: "compact", Summary: "Compact a conversation into a summarized copy using the compact model alias by default.", Synopsis: "<id> [<model>]"},
				{Name: "fork", Summary: "Open a picker to fork a conversation at a selected message.", Synopsis: "<id>"},
			},
		},
		{Name: "config", Summary: "Show current LLM config parameters."},
		{Name: "dream", Summary: "Run memory consolidation on unprocessed dialogues.", Synopsis: "[--model <model>] [--consolidate [--dry-run]] [--debug]"},
		{Name: "effort", Summary: "Show or set default reasoning effort.", Synopsis: "[none|minimal|low|medium|high|xhigh|max]"},
		{Name: "exit", Summary: "Exit the shell."},
		{Name: "help", Summary: "Show usage for agent commands.", Synopsis: "[<command>...]"},
		{
			Name:     "mcp",
			Summary:  "Show MCP server status and sign in, trust or reconnect servers.",
			Synopsis: "[list|login|logout|reconnect|trust] [<args>]",
			Commands: []textapi.CommandManual{
				{Name: "list", Summary: "Show MCP server status and tool stats. The default."},
				{Name: "login", Summary: "Sign in to a remote MCP server through the browser. --callback finishes a sign-in whose redirect could not reach Rune.", Synopsis: "<name> [--callback <redirect-url>]"},
				{Name: "logout", Summary: "Forget the sign-in of a remote MCP server and disconnect it.", Synopsis: "<name>"},
				{Name: "reconnect", Summary: "Connect an MCP server again, or every failed one.", Synopsis: "<name>|all"},
				{Name: "trust", Summary: "Review an MCP server the workspace declares and connect it if you trust it.", Synopsis: "<name>"},
			},
		},
		{Name: "max_tokens", Summary: "Show or set the global max output tokens config value.", Synopsis: "[<tokens>]"},
		{Name: "model", Summary: "Show the default model or a conversation's assigned model.", Synopsis: "[<dialogue_id>]"},
		{Name: "models", Summary: "List available models with context window sizes."},
		{Name: "retro", Summary: "Make memories from new conversations, then review what Rune Agent learned in a chat.", Synopsis: "[--model <model>]"},
		{
			Name:     "skills",
			Summary:  "Inspect discovered skills and configured skill directories.",
			Synopsis: "(list|show|list-dirs|add-dir|remove-dir) [<args>]",
			Commands: []textapi.CommandManual{
				{Name: "list", Summary: "List discovered skills."},
				{Name: "show", Summary: "Show a skill's full instructions.", Synopsis: "<name>"},
				{Name: "list-dirs", Summary: "List configured skill directories."},
				{Name: "add-dir", Summary: "Add a skill directory to config.", Synopsis: "<dir>"},
				{Name: "remove-dir", Summary: "Remove a skill directory from config.", Synopsis: "<dir>"},
			},
		},
		{Name: "system-prompt", Summary: "Show the system prompt for an agent.", Synopsis: "[<agent>]"},
		{Name: "tools", Summary: "List registered agent tools."},
		{Name: "transcripts", Summary: "Write the searchable transcripts of past conversations that are missing or out of date. --rewrite rewrites them all.", Synopsis: "[--rewrite]"},
	},
}

// Manual returns the parent REPL command manual for the agent shell.
func Manual() textapi.CommandManual {
	return commandManual
}

func (s *shell) serviceForModel(_ string) (llmapi.Service, error) {
	if s.llmSvc == nil {
		return nil, errors.New("llm service not available")
	}
	return s.llmSvc, nil
}

func subcommandManual(path []string) (textapi.CommandManual, string, bool) {
	man := Manual()
	fullName := man.Name
	for _, name := range path {
		found := false
		for _, child := range man.Commands {
			if child.Name == name {
				man = child
				fullName += " " + child.Name
				found = true
				break
			}
		}
		if !found {
			return textapi.CommandManual{}, "", false
		}
	}
	return man, fullName, true
}

func manualOutput(man textapi.CommandManual, fullName string) iterator.Iterator[component.Responsive] {
	var b strings.Builder
	b.WriteString("## Usage\n\n`")
	b.WriteString(fullName)
	if man.Synopsis != "" {
		b.WriteByte(' ')
		b.WriteString(man.Synopsis)
	}
	b.WriteString("`\n")
	if man.Summary != "" {
		b.WriteString("\n## Description\n\n")
		b.WriteString(man.Summary)
		b.WriteByte('\n')
	}
	if len(man.Commands) > 0 {
		b.WriteString("\n## Subcommands\n\n")
		for _, child := range man.Commands {
			fmt.Fprintf(&b, "- **%s**", child.Name)
			if child.Summary != "" {
				fmt.Fprintf(&b, " — %s", child.Summary)
			}
			b.WriteByte('\n')
		}
	}
	return markdownOutput(b.String())
}

func commandListOutput(man textapi.CommandManual) iterator.Iterator[component.Responsive] {
	var b strings.Builder
	for _, child := range man.Commands {
		b.WriteString("- **")
		b.WriteString(child.Name)
		b.WriteString("**")
		if child.Synopsis != "" {
			b.WriteString(" `")
			b.WriteString(child.Synopsis)
			b.WriteByte('`')
		}
		if child.Summary != "" {
			b.WriteString(" — ")
			b.WriteString(child.Summary)
		}
		b.WriteByte('\n')
	}
	return markdownOutput(b.String())
}

func filterNames(names []string, prefix string) []string {
	var matches []string
	for _, name := range names {
		if strings.HasPrefix(name, prefix) {
			matches = append(matches, name)
		}
	}
	return matches
}

func (s *shell) completeManualPath(args []string) iterator.Iterator[string] {
	man := Manual()
	if len(args) == 0 {
		return iterator.FromSlice(commandNames)
	}
	for i, arg := range args {
		if i == len(args)-1 {
			var names []string
			for _, child := range man.Commands {
				if strings.HasPrefix(child.Name, arg) {
					names = append(names, child.Name)
				}
			}
			return iterator.FromSlice(names)
		}
		found := false
		for _, child := range man.Commands {
			if child.Name == arg {
				man = child
				found = true
				break
			}
		}
		if !found {
			return iterator.FromSlice[string](nil)
		}
	}
	return iterator.FromSlice[string](nil)
}

func (s *shell) handleCommand(
	ctx context.Context, cmd repl.Command, pw repl.ProgressWriter,
) (iterator.Iterator[component.Responsive], error) {
	switch cmd.Name {
	case "help":
		return s.Help(ctx, cmd.Args)
	case "chats":
		return s.handleChats(ctx, cmd.Args)
	case "models":
		return s.listModels(), nil
	case "model":
		return s.model(ctx, cmd.Args)
	case "tools":
		return s.listTools(), nil
	case "agents":
		return s.listAgents(), nil
	case "mcp":
		return s.handleMCP(ctx, cmd.Args)
	case "max_tokens":
		return s.handleMaxTokens(cmd.Args)
	case "system-prompt":
		return s.showSystemPrompt(cmd.Args), nil
	case "skills":
		return s.handleSkills(cmd.Args)
	case "config":
		return s.showConfig(), nil
	case "dream":
		return s.handleDream(ctx, cmd.Args, pw)
	case "retro":
		return s.handleRetro(ctx, cmd.Args, pw)
	case "transcripts":
		return s.handleTranscripts(ctx, cmd.Args, pw)
	case "effort":
		return s.handleEffort(cmd.Args)
	case "exit":
		return s.exit()
	default:
		return nil, fmt.Errorf("unknown command: %s", cmd.Name)
	}
}

// HandleCommand dispatches the given command.
func (s *shell) HandleCommand(
	ctx context.Context, cmd repl.Command, pw repl.ProgressWriter,
) (iterator.Iterator[component.Responsive], error) {
	// Re-scan skill directories so out-of-band changes are picked up,
	// mirroring the agent loop's per-turn Reload in agent.go.
	s.skillRegistry.Reload()

	if cmd.Name == CommandName {
		if len(cmd.Args) == 0 {
			return s.Help(ctx, nil)
		}
		cmd = repl.Command{Name: cmd.Args[0], Args: cmd.Args[1:]}
	}

	return s.handleCommand(ctx, cmd, pw)
}

func (s *shell) handleChats(
	ctx context.Context, args []string,
) (iterator.Iterator[component.Responsive], error) {
	if len(args) == 0 {
		return nil, errors.New("usage: chats <list|show|log|export|clear|compact|fork> [id]")
	}
	switch args[0] {
	case "list":
		return s.listConversations(ctx)
	case "show":
		if len(args) < 2 {
			return nil, errors.New("usage: chats show <id>")
		}
		return s.showHistory(ctx, args[1])
	case "log":
		if s.auditStore == nil {
			return nil, errors.New("audit log is disabled; set audit_enabled = true in config")
		}
		if len(args) < 2 {
			return nil, errors.New("usage: chats log <id>")
		}
		return s.showAudit(ctx, args[1])
	case "export":
		var audit bool
		var id string
		for _, a := range args[1:] {
			switch a {
			case "--audit":
				audit = true
			default:
				id = a
			}
		}
		if id == "" {
			return nil, errors.New("usage: chats export [--audit] <id>")
		}
		if audit {
			if s.auditStore == nil {
				return nil, errors.New("audit log is disabled; set audit_enabled = true in config")
			}
			return s.exportAudit(ctx, id)
		}
		return s.exportConversation(ctx, id)
	case "clear":
		if len(args) < 2 {
			return nil, errors.New("usage: chats clear <id>")
		}
		return s.clearConversation(ctx, args[1])
	case "compact":
		if len(args) < 2 || len(args) > 3 {
			return nil, errors.New("usage: chats compact <id> [<model>]")
		}
		var model string
		if len(args) == 3 {
			model = args[2]
		}
		return s.compactConversation(ctx, args[1], model)
	case "fork":
		if len(args) < 2 {
			return nil, errors.New("usage: chats fork <id>")
		}
		if len(args) > 2 {
			return nil, errors.New("usage: chats fork <id>")
		}
		return s.forkConversation(ctx, args[1])
	default:
		return nil, fmt.Errorf("unknown chats subcommand: %s", args[0])
	}
}

// Complete provides tab-completion candidates.
func (s *shell) Complete(
	ctx context.Context, cmd string, args []string,
) (iterator.Iterator[string], error) {
	if cmd == CommandName {
		if len(args) == 0 {
			return iterator.FromSlice[string](nil), nil
		}
		if len(args) == 1 {
			return iterator.FromSlice(filterNames(commandNames, args[0])), nil
		}
		return s.Complete(ctx, args[0], args[1:])
	}

	if len(args) == 0 {
		// Complete command name and skill names.
		var matches []string
		for _, name := range commandNames {
			if strings.HasPrefix(name, cmd) {
				matches = append(matches, name)
			}
		}
		for _, sk := range s.skillRegistry.List() {
			if strings.HasPrefix(sk.Name, cmd) {
				matches = append(matches, sk.Name)
			}
		}
		return iterator.FromSlice(matches), nil
	}

	switch cmd {
	case "help":
		return s.completeManualPath(args), nil
	case "skills":
		return s.completeSkills(ctx, args)
	case "chats":
		return s.completeChats(ctx, args)
	case "mcp":
		return s.completeMCP(args), nil
	}

	if len(args) > 1 {
		return iterator.FromSlice[string](nil), nil
	}

	switch cmd {
	case "effort":
		return iterator.FromSlice([]string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}), nil
	case "model":
		return s.completeModelAndDialogueIDs(ctx)
	case "system-prompt":
		return s.completeAgentIDs(), nil
	default:
		return iterator.FromSlice[string](nil), nil
	}
}

// Help returns manual-style help for the agent REPL command hierarchy.
func (s *shell) Help(
	_ context.Context, args []string,
) (iterator.Iterator[component.Responsive], error) {
	man, fullName, ok := subcommandManual(args)
	if !ok {
		return nil, fmt.Errorf("unknown command: %s", strings.Join(args, " "))
	}
	if len(man.Commands) > 0 {
		return commandListOutput(man), nil
	}
	return manualOutput(man, fullName), nil
}

// --- command implementations ---

func (s *shell) listModels() iterator.Iterator[component.Responsive] {
	type entry struct {
		name     string
		ctx      int
		provider string
	}
	it := s.llmSvc.Models()
	defer func() { _ = it.Close() }()
	var entries []entry
	for {
		m, ok := it.Next(context.Background())
		if !ok {
			break
		}
		entries = append(entries, entry{m.Name, m.ContextWindow, m.Provider})
	}
	slices.SortFunc(entries, func(a, b entry) int {
		return strings.Compare(a.name, b.name)
	})

	var b strings.Builder
	b.WriteString("## Models\n\n")
	for _, e := range entries {
		marker := ""
		if e.name == s.defaultModel {
			marker = " *(default)*"
		}
		fmt.Fprintf(&b, "- **%s** — %s, %d tokens%s\n", e.name, e.provider, e.ctx, marker)
	}
	return markdownOutput(b.String())
}

func (s *shell) model(
	ctx context.Context, args []string,
) (iterator.Iterator[component.Responsive], error) {
	if len(args) == 0 {
		return markdownOutput(s.defaultModel), nil
	}
	d, err := s.store.Get(ctx, args[0])
	if err != nil {
		return nil, fmt.Errorf("get session %q: %w", args[0], err)
	}
	model := d.Model
	if model == "" {
		model = "(not set)"
	}
	return markdownOutput(model), nil
}

func (s *shell) listTools() iterator.Iterator[component.Responsive] {
	tools := s.registry.AllTools()
	slices.SortFunc(tools, func(a, b llmapi.Tool) int {
		return strings.Compare(a.Function.Name, b.Function.Name)
	})
	if len(tools) == 0 {
		return markdownOutput("*(no tools registered)*")
	}
	var b strings.Builder
	b.WriteString("## Tools\n\n")
	for _, t := range tools {
		fmt.Fprintf(&b, "- **%s** — %s\n", t.Function.Name, t.Function.Description)
	}
	return markdownOutput(b.String())
}

func (s *shell) listAgents() iterator.Iterator[component.Responsive] {
	agents := s.agentsConfig.AllowedAgents("default")
	if len(agents) == 0 {
		return markdownOutput("*(no agents configured)*")
	}
	var b strings.Builder
	b.WriteString("## Agents\n\n")
	for _, a := range agents {
		fmt.Fprintf(&b, "- **%s** — %s, model: %s\n", a.ID, a.Name, a.Model)
	}
	return markdownOutput(b.String())
}

const mcpUsage = "usage: mcp [list|login <name> [--callback <redirect-url>]|logout <name>|reconnect <name|all>|trust <name>]"

func (s *shell) handleMCP(
	ctx context.Context, args []string,
) (iterator.Iterator[component.Responsive], error) {
	if len(args) == 0 || (len(args) == 1 && args[0] == "list") {
		return s.listMCPServers(), nil
	}
	if s.mcpInfo == nil {
		return nil, errors.New("no MCP servers configured")
	}
	switch args[0] {
	case "login":
		switch {
		case len(args) == 2:
			return s.mcpLogin(ctx, args[1]), nil
		case len(args) == 4 && args[2] == "--callback":
			if err := s.mcpInfo.CompleteLogin(args[1], args[3]); err != nil {
				return nil, err
			}
			return markdownOutput(fmt.Sprintf("Finishing the sign-in to **%s**.", args[1])), nil
		}
		return nil, errors.New("usage: mcp login <name> [--callback <redirect-url>]")
	case "logout":
		if len(args) != 2 {
			return nil, errors.New("usage: mcp logout <name>")
		}
		if err := s.mcpInfo.Logout(ctx, args[1]); err != nil {
			return nil, err
		}
		return markdownOutput(fmt.Sprintf("Signed out of **%s**.", args[1])), nil
	case "reconnect":
		if len(args) != 2 {
			return nil, errors.New("usage: mcp reconnect <name|all>")
		}
		if err := s.mcpInfo.Reconnect(ctx, args[1]); err != nil {
			return nil, err
		}
		if args[1] == "all" {
			return s.listMCPServers(), nil
		}
		return markdownOutput(s.mcpConnected(args[1])), nil
	case "trust":
		if len(args) != 2 {
			return nil, errors.New("usage: mcp trust <name>")
		}
		if err := s.mcpInfo.Trust(ctx, args[1]); err != nil {
			return nil, err
		}
		return markdownOutput(s.mcpConnected(args[1])), nil
	default:
		return nil, errors.New(mcpUsage)
	}
}

// mcpLogin streams a sign-in: first where to sign in, then its outcome.
// Closing the iterator abandons the sign-in.
func (s *shell) mcpLogin(ctx context.Context, name string) iterator.Iterator[component.Responsive] {
	ctx, cancel := context.WithCancel(ctx)
	urls := make(chan string, 1)
	done := make(chan error, 1)
	go debug.CapturePanicReport(func() {
		done <- s.mcpInfo.Login(ctx, name, func(u string) {
			select {
			case urls <- u:
			default:
			}
		})
	})
	var signingIn, finished bool
	signInPage := func(u string) component.Responsive {
		signingIn = true
		return markdownResponsive(fmt.Sprintf(
			"Opening your browser to sign in to **%s**… If it doesn't open, visit:\n\n<%s>\n\n"+
				"If the browser cannot reach Rune after you approve, copy the address it ends on "+
				"and run `agent mcp login %s --callback <address>`.", name, u, name))
	}
	return iterator.FromFunc(
		func(nextCtx context.Context) (component.Responsive, bool, error) {
			if finished {
				return nil, false, nil
			}
			// The sign-in page comes before the outcome, even when both
			// are ready.
			select {
			case u := <-urls:
				return signInPage(u), true, nil
			default:
			}
			select {
			case u := <-urls:
				return signInPage(u), true, nil
			case err := <-done:
				finished = true
				if err != nil {
					return nil, false, err
				}
				if signingIn {
					return markdownResponsive(fmt.Sprintf("Signed in to **%s**: %d tools available.",
						name, s.mcpToolCount(name))), true, nil
				}
				return markdownResponsive(s.mcpConnected(name)), true, nil
			case <-nextCtx.Done():
				return nil, false, nextCtx.Err()
			}
		},
		func() error {
			cancel()
			if !finished {
				finished = true
				<-done
			}
			return nil
		},
	)
}

func (s *shell) mcpConnected(name string) string {
	return fmt.Sprintf("**%s** is connected: %d tools available.", name, s.mcpToolCount(name))
}

func (s *shell) mcpToolCount(name string) int {
	for _, srv := range s.mcpInfo.Servers() {
		if srv.Name == name {
			return srv.ToolCount
		}
	}
	return 0
}

func (s *shell) listMCPServers() iterator.Iterator[component.Responsive] {
	if s.mcpInfo == nil {
		return markdownOutput("*(no MCP servers configured)*")
	}
	return markdownOutput(formatMCPServers(s.mcpInfo.Servers(), time.Now()))
}

func formatMCPServers(servers []*mcp.ServerInfo, now time.Time) string {
	if len(servers) == 0 {
		return "*(no MCP servers configured)*"
	}
	var b strings.Builder
	b.WriteString("## MCP Servers\n\n")
	for _, srv := range servers {
		var callCount, errorCount int64
		for _, name := range srv.ToolNames {
			if ts := srv.ToolStats(name); ts != nil {
				callCount += ts.CallCount()
				errorCount += ts.ErrorCount()
			}
		}

		fmt.Fprintf(&b, "### %s\n\n", srv.Name)
		fmt.Fprintf(&b, "- Status: %s\n", mcpStatus(srv))
		if srv.Transport != "" {
			fmt.Fprintf(&b, "- Transport: %s\n", srv.Transport)
		}
		if srv.URL != "" {
			fmt.Fprintf(&b, "- URL: `%s`\n", srv.URL)
		} else {
			fmt.Fprintf(&b, "- Command: `%s`\n", srv.Command)
		}
		if srv.ServerName != "" {
			server := srv.ServerName
			if srv.ServerVersion != "" {
				server += " " + srv.ServerVersion
			}
			fmt.Fprintf(&b, "- Server: %s\n", server)
		}
		if srv.ProtocolVersion != "" {
			fmt.Fprintf(&b, "- Protocol: %s\n", srv.ProtocolVersion)
		}
		fmt.Fprintf(&b, "- Tools: %d\n", srv.ToolCount)
		fmt.Fprintf(&b, "- Calls: %d, Errors: %d\n", callCount, errorCount)
		if srv.Status == mcp.StatusConnected && !srv.ConnectedAt.IsZero() {
			fmt.Fprintf(&b, "- Uptime: %s\n", formatDuration(now.Sub(srv.ConnectedAt)))
		}
		for _, w := range srv.Warnings {
			fmt.Fprintf(&b, "- Warning: %s\n", w)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func mcpStatus(srv *mcp.ServerInfo) string {
	switch srv.Status {
	case mcp.StatusError:
		if srv.Error != "" {
			return "error: " + srv.Error
		}
	case mcp.StatusNeedsAuth:
		if srv.Error != "" {
			return srv.Error
		}
		return fmt.Sprintf("needs sign-in: run `agent mcp login %s`", srv.Name)
	}
	return string(srv.Status)
}

func (s *shell) listConversations(
	ctx context.Context,
) (iterator.Iterator[component.Responsive], error) {
	it, err := s.store.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer it.Close() //nolint:errcheck

	var b strings.Builder
	b.WriteString("## Conversations\n\n")
	var count int
	for {
		d, ok := it.Next(ctx)
		if !ok {
			break
		}
		count++
		fmt.Fprintf(&b, "- **%s** — %d messages, updated %s\n",
			d.ID, d.MessageCount, d.UpdatedAt.Format("2006-01-02 15:04"))
	}
	if it.Err() != nil {
		return nil, it.Err()
	}
	if count == 0 {
		return markdownOutput("*(no conversations)*"), nil
	}
	return markdownOutput(b.String()), nil
}

func (s *shell) showHistory(
	ctx context.Context, id string,
) (iterator.Iterator[component.Responsive], error) {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get conversation %q: %w", id, err)
	}

	content := formatHistoryMarkdown(d.Messages, s.historySystemPrompt)
	if content == "" {
		return markdownOutput("*(no messages)*"), nil
	}

	cfg := mdConfig()
	md, err := markdown.NewWithConfig(content, cfg)
	if err != nil {
		return nil, fmt.Errorf("create markdown: %w", err)
	}
	mdh := mdhandler.New(md)

	floating := browserapi.FuncFloating(browserapi.FuncHandler(mdh, mdh.Close), mdh.Dimensions)
	_, err = s.wm.Floating(floating, browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	})
	if err != nil {
		return nil, fmt.Errorf("open floating window: %w", err)
	}

	return iterator.Empty[component.Responsive](), nil
}

func formatHistoryMarkdown(msgs []llmapi.Message, includeSystem bool) string {
	if len(msgs) == 0 {
		return ""
	}

	// Build an index of tool call ID → tool name from assistant messages,
	// since tool result messages don't carry the tool name.
	toolNames := make(map[string]string)
	for _, msg := range msgs {
		for _, tc := range msg.ToolCalls {
			toolNames[tc.ID] = tc.Function.Name
		}
	}

	var parts []string
	for _, msg := range msgs {
		var section strings.Builder

		switch msg.Role {
		case llmapi.RoleSystem:
			if !includeSystem {
				continue
			}
			fmt.Fprintf(&section, "> **system:** %s", msg.Content)

		case llmapi.RoleUser:
			if from, ok := agent.PeerFromSender(msg.Name); ok {
				fmt.Fprintf(&section, "# Agent %s\n\n", from)
			} else {
				section.WriteString("# User\n\n")
			}
			section.WriteString(msg.Content)

		case llmapi.RoleAssistant:
			section.WriteString("# Assistant\n\n")
			if msg.ReasoningContent != "" {
				fmt.Fprintf(&section, "> %s\n\n", msg.ReasoningContent)
			}
			if msg.Content != "" {
				section.WriteString(msg.Content)
			}
			for _, tc := range msg.ToolCalls {
				if section.Len() > 0 && section.String()[section.Len()-1] != '\n' {
					section.WriteByte('\n')
				}
				fmt.Fprintf(&section, "\n**Tool Call:** %s\n```\n%s\n```", tc.Function.Name, tc.Function.Arguments)
			}

		case llmapi.RoleTool:
			name := msg.Name
			if name == "" {
				name = toolNames[msg.ToolCallID]
			}
			if name == "" {
				name = "unknown"
			}
			fmt.Fprintf(&section, "**Tool Result** (%s):\n```\n%s\n```", name, msg.Content)
		}

		if section.Len() > 0 {
			parts = append(parts, section.String())
		}
	}

	return strings.Join(parts, "\n\n---\n\n")
}

func (s *shell) showAudit(
	ctx context.Context, id string,
) (iterator.Iterator[component.Responsive], error) {
	if s.auditStore == nil {
		return markdownOutput("*(no audit store configured)*"), nil
	}
	entries, err := s.auditStore.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get audit log %q: %w", id, err)
	}
	if len(entries) == 0 {
		return markdownOutput("*(no completions recorded)*"), nil
	}

	content := formatAuditMarkdown(entries)
	cfg := mdConfig()
	md, err := markdown.NewWithConfig(content, cfg)
	if err != nil {
		return nil, fmt.Errorf("create markdown: %w", err)
	}
	mdh := mdhandler.New(md)

	floating := browserapi.FuncFloating(browserapi.FuncHandler(mdh, mdh.Close), mdh.Dimensions)
	_, err = s.wm.Floating(floating, browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	})
	if err != nil {
		return nil, fmt.Errorf("open floating window: %w", err)
	}
	return iterator.Empty[component.Responsive](), nil
}

func formatAuditMarkdown(entries []audit.Entry) string {
	var b strings.Builder

	for i, e := range entries {
		if i > 0 {
			b.WriteString("\n\n---\n\n")
		}

		// Turn header.
		fmt.Fprintf(&b, "## Turn %d", i+1)
		if e.Model != "" {
			fmt.Fprintf(&b, " — %s", e.Model)
		}
		if e.Duration > 0 {
			fmt.Fprintf(&b, " (%s)", formatDuration(e.Duration))
		}
		b.WriteByte('\n')

		// Token stats.
		if e.Err != "" {
			fmt.Fprintf(&b, "\n> **error:** %s\n", e.Err)
		} else {
			fmt.Fprintf(&b, "\n> %d estimated input ∙ %d sent ∙ %d received",
				e.EstimatedTokens, e.Usage.TokensSent, e.Usage.TokensReceived)
			if e.Usage.TokensReasoned > 0 {
				fmt.Fprintf(&b, " ∙ %d reasoning", e.Usage.TokensReasoned)
			}
			if e.Usage.TokensCached > 0 {
				fmt.Fprintf(&b, " ∙ %d cached", e.Usage.TokensCached)
			}
			fmt.Fprintf(&b, " ∙ %s\n", e.FinishReason)
		}

		// Request messages.
		fmt.Fprintf(&b, "\n### Request (%d messages, %d tools)\n", len(e.Messages), e.Tools)

		for _, msg := range e.Messages {
			b.WriteByte('\n')
			formatAuditMessage(&b, msg)
		}

		// Response.
		if e.Response != nil {
			b.WriteString("\n### Response\n\n")
			formatAuditMessage(&b, *e.Response)
		}
	}

	return b.String()
}

func formatAuditMessage(b *strings.Builder, msg llmapi.Message) {
	switch msg.Role {
	case llmapi.RoleSystem:
		fmt.Fprintf(b, "> **system:** %s\n", msg.Content)
	case llmapi.RoleUser:
		if from, ok := agent.PeerFromSender(msg.Name); ok {
			fmt.Fprintf(b, "**agent %s:** %s\n", from, msg.Content)
		} else {
			fmt.Fprintf(b, "**user:** %s\n", msg.Content)
		}
	case llmapi.RoleAssistant:
		if msg.ReasoningContent != "" {
			fmt.Fprintf(b, "> *reasoning:* %s\n\n", msg.ReasoningContent)
		}
		if msg.Content != "" {
			fmt.Fprintf(b, "**assistant:** %s\n", msg.Content)
		}
		for _, tc := range msg.ToolCalls {
			fmt.Fprintf(b, "\n**tool call** %s (`%s`):\n```\n%s\n```\n",
				tc.ID, tc.Function.Name, tc.Function.Arguments)
		}
	case llmapi.RoleTool:
		name := msg.Name
		if name == "" {
			name = msg.ToolCallID
		}
		fmt.Fprintf(b, "**tool result** (%s):\n```\n%s\n```\n", name, msg.Content)
	}
}

func (s *shell) exportConversation(
	ctx context.Context, id string,
) (iterator.Iterator[component.Responsive], error) {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get conversation %q: %w", id, err)
	}
	if len(d.Messages) == 0 {
		return markdownOutput("*(no messages)*"), nil
	}

	f, err := os.CreateTemp("", fmt.Sprintf("conversation-%s-*.md", id))
	if err != nil {
		return nil, fmt.Errorf("create temp file: %w", err)
	}
	defer func() { _ = f.Close() }()

	var count int
	for _, msg := range d.Messages {
		switch msg.Role {
		case llmapi.RoleUser:
			if count > 0 {
				_, _ = fmt.Fprintln(f)
			}
			if from, ok := agent.PeerFromSender(msg.Name); ok {
				_, _ = fmt.Fprintln(f, "## Agent", from)
			} else {
				_, _ = fmt.Fprintln(f, "## User")
			}
			_, _ = fmt.Fprintln(f)
			_, _ = fmt.Fprintln(f, msg.Content)
			count++
		case llmapi.RoleAssistant:
			if msg.Content == "" {
				continue
			}
			if count > 0 {
				_, _ = fmt.Fprintln(f)
			}
			_, _ = fmt.Fprintln(f, "## Assistant")
			_, _ = fmt.Fprintln(f)
			_, _ = fmt.Fprintln(f, msg.Content)
			count++
		}
	}

	if count == 0 {
		_ = os.Remove(f.Name())
		return markdownOutput("*(no messages)*"), nil
	}

	return markdownOutput(fmt.Sprintf(
		"Exported conversation to `%s`", f.Name(),
	)), nil
}

// auditExportEntry is the per-line JSONL structure for audit export.
// It embeds AuditEntry and adds the dialogue ID and turn number for
// easier correlation when debugging.
type auditExportEntry struct {
	DialogueID string `json:"DialogueID"`
	Turn       int    `json:"Turn"`
	audit.Entry
}

func (s *shell) exportAudit(
	ctx context.Context, id string,
) (iterator.Iterator[component.Responsive], error) {
	entries, err := s.auditStore.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get audit log %q: %w", id, err)
	}
	if len(entries) == 0 {
		return markdownOutput("*(no completions recorded)*"), nil
	}

	f, err := os.CreateTemp("", fmt.Sprintf("audit-%s-*.jsonl", id))
	if err != nil {
		return nil, fmt.Errorf("create temp file: %w", err)
	}
	defer func() { _ = f.Close() }()

	enc := json.NewEncoder(f)
	for i, e := range entries {
		if err := enc.Encode(auditExportEntry{
			DialogueID: id,
			Turn:       i + 1,
			Entry:      e,
		}); err != nil {
			return nil, fmt.Errorf("write entry %d: %w", i+1, err)
		}
	}

	return markdownOutput(fmt.Sprintf(
		"Exported %d audit entries to `%s`", len(entries), f.Name(),
	)), nil
}

func (s *shell) compactConversation(
	ctx context.Context, id, modelArg string,
) (iterator.Iterator[component.Responsive], error) {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get conversation %q: %w", id, err)
	}

	if modelArg == "" {
		modelArg = agent.CompactModelAlias
	}
	svc, err := s.serviceForModel(modelArg)
	if err != nil {
		return nil, fmt.Errorf("create llm service: %w", err)
	}

	model, err := llmarg.Resolve(ctx, svc, modelArg)
	if err != nil {
		return nil, err
	}
	var sessionMaxTokens int
	if s.getMaxTokens != nil {
		sessionMaxTokens = s.getMaxTokens()
	}
	_, _, err = agent.CompactDialogue(ctx, svc, model, s.store, d,
		agent.WithMaxOutputTokens(agent.SummarizeMaxOutputTokens(sessionMaxTokens, model)),
	)
	if err != nil {
		return nil, fmt.Errorf("compact conversation %q: %w", id, err)
	}
	return iterator.Empty[component.Responsive](), nil
}

func (s *shell) clearConversation(
	ctx context.Context, id string,
) (iterator.Iterator[component.Responsive], error) {
	d, err := s.store.Get(ctx, id)
	if errors.Is(err, storageapi.ErrNotFound) {
		return iterator.Empty[component.Responsive](), nil
	}
	if err != nil {
		return nil, fmt.Errorf("get conversation %q: %w", id, err)
	}
	archivedID, err := agent.NextArchivedID(ctx, s.store, id)
	if err != nil {
		return nil, fmt.Errorf("archive conversation %q: %w", id, err)
	}
	// Keep the system prompt so the conversation remains usable.
	var clearedMsgs []llmapi.Message
	if len(d.Messages) > 0 && d.Messages[0].Role == llmapi.RoleSystem {
		clearedMsgs = []llmapi.Message{d.Messages[0]}
	}
	if err := s.store.ArchiveAndReplace(ctx, dialoguemanager.ArchiveAndReplaceParams{
		Dialogue:           d,
		ArchivedDialogueID: archivedID,
		Messages:           clearedMsgs,
	}); err != nil {
		return nil, fmt.Errorf("clear conversation %q: %w", id, err)
	}
	return markdownOutput(fmt.Sprintf("Cleared **%s** (archived as **%s**)", id, archivedID)), nil
}

func (s *shell) showSystemPrompt(args []string) iterator.Iterator[component.Responsive] {
	agentID := "default"
	if len(args) > 0 {
		agentID = args[0]
	}
	def, ok := s.agentsConfig.Get(agentID)
	if !ok {
		return markdownOutput(fmt.Sprintf("Agent **%s** not found", agentID))
	}
	return markdownOutput(def.SystemPrompt)
}

func (s *shell) showConfig() iterator.Iterator[component.Responsive] {
	keys := []string{
		"base_url", "default_model",
		"temperature", "top_p", "frequency_penalty",
		"presence_penalty", "max_tokens", "max_completion_tokens",
	}
	var b strings.Builder
	b.WriteString("## Configuration\n\n")

	// Show per-provider API keys (masked).
	ctx := context.Background()
	for _, provider := range []string{"openai", "anthropic", "gemini"} {
		val := ""
		if pcfg, err := s.cfg.GetConfig(provider).Resolve(ctx); err == nil {
			if key, err := pcfg.GetString("api_key").Resolve(ctx); err == nil {
				val = key
			}
		}
		if val != "" {
			if len(val) > 4 {
				val = strings.Repeat("*", len(val)-4) + val[len(val)-4:]
			} else {
				val = "****"
			}
		}
		fmt.Fprintf(&b, "- **%s.api_key**: %s\n", provider, val)
	}

	for _, k := range keys {
		val := configValue(s.cfg, k)
		fmt.Fprintf(&b, "- **%s**: %s\n", k, val)
	}
	return markdownOutput(b.String())
}

func (s *shell) handleMaxTokens(args []string) (iterator.Iterator[component.Responsive], error) {
	if len(args) == 0 {
		if s.getMaxTokens != nil {
			if n := s.getMaxTokens(); n > 0 {
				return markdownOutput(fmt.Sprintf("Global **max_tokens**: %d", n)), nil
			}
		}
		return markdownOutput(fmt.Sprintf("Global **max_tokens**: %s", configValue(s.cfg, "max_tokens"))), nil
	}
	if len(args) > 1 {
		return nil, errors.New("usage: max_tokens [positive-integer]")
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("invalid max_tokens value %q: must be a positive integer", args[0])
	}
	if err := setMaxTokens(context.Background(), s.cfg, n); err != nil {
		return nil, fmt.Errorf("set max_tokens: %w", err)
	}
	if s.setMaxTokens != nil {
		s.setMaxTokens(n)
	}
	return markdownOutput(fmt.Sprintf("Set global **max_tokens** to **%d**.", n)), nil
}

// validEffortLevels lists the allowed reasoning effort values.
var validEffortLevels = []llmapi.ReasoningEffort{
	llmapi.ReasoningEffortNone,
	llmapi.ReasoningEffortMinimal,
	llmapi.ReasoningEffortLow,
	llmapi.ReasoningEffortMedium,
	llmapi.ReasoningEffortHigh,
	llmapi.ReasoningEffortXHigh,
	llmapi.ReasoningEffortMax,
	llmapi.ReasoningEffortUltra,
}

func (s *shell) handleEffort(args []string) (iterator.Iterator[component.Responsive], error) {
	if s.getEffort == nil {
		return nil, errors.New("effort command not available")
	}
	if len(args) == 0 {
		current := s.getEffort()
		if current == "" {
			return markdownOutput("Current effort level: **model alias's**: each chat runs at the " +
				"effort of its model's alias, which `models alias set` sets, else high"), nil
		}
		return markdownOutput(fmt.Sprintf("Current effort level: **%s**", current)), nil
	}

	level := llmapi.ReasoningEffort(args[0])
	valid := false
	for _, v := range validEffortLevels {
		if level == v {
			valid = true
			break
		}
	}
	if !valid {
		return nil, fmt.Errorf(
			"invalid effort level %q: must be none, minimal, low, medium, high, xhigh, max, or ultra",
			args[0])
	}

	s.setEffort(level)
	return markdownOutput(fmt.Sprintf("Set effort level to **%s**.", level)), nil
}

func (s *shell) handleSkills(args []string) (iterator.Iterator[component.Responsive], error) {
	if len(args) == 0 {
		return nil, errors.New("usage: skills <list|show|list-dirs|add-dir|remove-dir> [args]")
	}
	switch args[0] {
	case "list":
		return s.listSkills(), nil
	case "show":
		if len(args) < 2 {
			return nil, errors.New("usage: skills show <name>")
		}
		return s.showSkill(args[1])
	case "list-dirs":
		return s.listSkillDirs(), nil
	case "add-dir":
		if len(args) < 2 {
			return nil, errors.New("usage: skills add-dir <directory>")
		}
		return s.addSkillDir(args[1])
	case "remove-dir":
		if len(args) < 2 {
			return nil, errors.New("usage: skills remove-dir <directory>")
		}
		return s.removeSkillDir(args[1])
	default:
		return nil, fmt.Errorf("unknown skills subcommand: %s", args[0])
	}
}

func (s *shell) listSkills() iterator.Iterator[component.Responsive] {
	all := s.skillRegistry.List()
	if len(all) == 0 {
		return markdownOutput("*(no skills discovered)*")
	}
	var b strings.Builder
	b.WriteString("## Skills\n\n")
	for _, sk := range all {
		desc := sk.Description
		if len(desc) > 42 {
			desc = desc[:39] + "..."
		}
		fmt.Fprintf(&b, "- **%s** — %s\n", sk.Name, desc)
	}
	return markdownOutput(b.String())
}

func (s *shell) showSkill(name string) (iterator.Iterator[component.Responsive], error) {
	skill, ok := s.skillRegistry.Get(name)
	if !ok {
		all := s.skillRegistry.List()
		names := make([]string, len(all))
		for i, sk := range all {
			names[i] = sk.Name
		}
		return nil, fmt.Errorf("skill %q not found. Available: %s", name, strings.Join(names, ", "))
	}

	cfg := mdConfig()
	md, err := markdown.NewWithConfig(skill.Body, cfg)
	if err != nil {
		return nil, fmt.Errorf("create markdown: %w", err)
	}
	mdh := mdhandler.New(md)

	floating := browserapi.FuncFloating(browserapi.FuncHandler(mdh, mdh.Close), mdh.Dimensions)
	_, err = s.wm.Floating(floating, browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	})
	if err != nil {
		return nil, fmt.Errorf("open floating window: %w", err)
	}

	return iterator.FromSlice[component.Responsive](nil), nil
}

func (s *shell) listSkillDirs() iterator.Iterator[component.Responsive] {
	dirs := s.skillRegistry.Dirs()
	if len(dirs) == 0 {
		return markdownOutput("*(no skill directories configured)*")
	}
	var b strings.Builder
	b.WriteString("## Skill Directories\n\n")
	for _, d := range dirs {
		fmt.Fprintf(&b, "- `%s`\n", d)
	}
	return markdownOutput(b.String())
}

func (s *shell) addSkillDir(dir string) (iterator.Iterator[component.Responsive], error) {
	if err := addSkillDir(context.Background(), s.cfg, dir); err != nil {
		if errors.Is(err, configedit.ErrAlreadyPresent) {
			return nil, fmt.Errorf("directory %q is already in the skills config", dir)
		}
		return nil, fmt.Errorf("update config: %w", err)
	}
	added, err := s.skillRegistry.AddDir(dir)
	if err != nil {
		return markdownOutput(fmt.Sprintf("Added directory `%s` to config *(registry: %v)*", dir, err)), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Added directory `%s` to config\n", dir)
	if len(added) > 0 {
		fmt.Fprintf(&b, "\nDiscovered %d skill(s):\n\n", len(added))
		for _, sk := range added {
			fmt.Fprintf(&b, "- **%s** — %s\n", sk.Name, sk.Description)
		}
	}
	return markdownOutput(b.String()), nil
}

func (s *shell) removeSkillDir(dir string) (iterator.Iterator[component.Responsive], error) {
	if err := removeSkillDir(context.Background(), s.cfg, dir); err != nil {
		if errors.Is(err, configedit.ErrNotPresent) {
			return nil, fmt.Errorf("directory %q is not in the skills config", dir)
		}
		return nil, fmt.Errorf("update config: %w", err)
	}
	s.skillRegistry.RemoveDir(dir) //nolint:errcheck
	return markdownOutput(fmt.Sprintf("Removed directory `%s` from config", dir)), nil
}

func (s *shell) exit() (iterator.Iterator[component.Responsive], error) {
	return nil, ErrExit
}

// --- tab completion helpers ---

func (s *shell) completeChats(ctx context.Context, args []string) (iterator.Iterator[string], error) {
	if len(args) == 1 {
		subcmds := []string{"clear", "compact", "export", "fork", "list", "log", "show"}
		prefix := args[0]
		var matches []string
		for _, sc := range subcmds {
			if strings.HasPrefix(sc, prefix) {
				matches = append(matches, sc)
			}
		}
		return iterator.FromSlice(matches), nil
	}
	if len(args) == 2 {
		switch args[0] {
		case "show", "log", "export", "clear", "compact":
			return s.completeDialogueIDs(ctx)
		case "fork":
			return s.completeDialogueIDs(ctx)
		}
	}
	if len(args) == 3 && args[0] == "compact" {
		return s.completeModels(), nil
	}
	return iterator.FromSlice[string](nil), nil
}

func (s *shell) completeModels() iterator.Iterator[string] {
	return iterator.Map(s.llmSvc.Models(), func(e llmapi.ModelEntry) string {
		return e.Provider + "/" + e.Name
	})
}

func (s *shell) completeDialogueIDs(ctx context.Context) (iterator.Iterator[string], error) {
	it, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	filtered := iterator.Filter(it, func(d dialoguemanager.DialogueHeader) bool {
		return d.ID != ""
	})
	return iterator.Map(filtered, func(d dialoguemanager.DialogueHeader) string {
		return d.ID
	}), nil
}

func (s *shell) completeModelAndDialogueIDs(ctx context.Context) (iterator.Iterator[string], error) {
	modelNames := iterator.Map(s.llmSvc.Models(), func(e llmapi.ModelEntry) string {
		return e.Name
	})
	dialogueIDs, err := s.completeDialogueIDs(ctx)
	if err != nil {
		return modelNames, nil
	}
	return iterator.Aggregate(modelNames, dialogueIDs), nil
}

func (s *shell) completeAgentIDs() iterator.Iterator[string] {
	agents := s.agentsConfig.AllowedAgents("default")
	ids := make([]string, len(agents))
	for i, a := range agents {
		ids[i] = a.ID
	}
	return iterator.FromSlice(ids)
}

// --- skills tab completion ---

var mcpSubcommands = []string{"list", "login", "logout", "reconnect", "trust"}

func (s *shell) completeMCP(args []string) iterator.Iterator[string] {
	switch len(args) {
	case 1:
		return iterator.FromSlice(filterNames(mcpSubcommands, args[0]))
	case 2:
		if args[0] == "list" || !slices.Contains(mcpSubcommands, args[0]) || s.mcpInfo == nil {
			break
		}
		var names []string
		if args[0] == "reconnect" {
			names = append(names, "all")
		}
		for _, srv := range s.mcpInfo.Servers() {
			names = append(names, srv.Name)
		}
		return iterator.FromSlice(filterNames(names, args[1]))
	case 3:
		if args[0] == "login" {
			return iterator.FromSlice(filterNames([]string{"--callback"}, args[2]))
		}
	}
	return iterator.FromSlice[string](nil)
}

func (s *shell) completeSkills(ctx context.Context, args []string) (iterator.Iterator[string], error) {
	if len(args) == 1 {
		subcmds := []string{"add-dir", "list", "list-dirs", "remove-dir", "show"}
		prefix := args[0]
		var matches []string
		for _, sc := range subcmds {
			if strings.HasPrefix(sc, prefix) {
				matches = append(matches, sc)
			}
		}
		return iterator.FromSlice(matches), nil
	}
	if len(args) == 2 {
		switch args[0] {
		case "show":
			return s.completeSkillNames(args[1]), nil
		case "add-dir":
			return s.completeDirs(ctx, args[1])
		case "remove-dir":
			return s.completeSkillDirs(args[1]), nil
		}
	}
	return iterator.FromSlice[string](nil), nil
}

func (s *shell) completeSkillNames(prefix string) iterator.Iterator[string] {
	all := s.skillRegistry.List()
	var matches []string
	for _, sk := range all {
		if strings.HasPrefix(sk.Name, prefix) {
			matches = append(matches, sk.Name)
		}
	}
	return iterator.FromSlice(matches)
}

func (s *shell) completeSkillDirs(prefix string) iterator.Iterator[string] {
	dirs := s.skillRegistry.Dirs()
	var matches []string
	for _, d := range dirs {
		if strings.HasPrefix(d, prefix) {
			matches = append(matches, d)
		}
	}
	return iterator.FromSlice(matches)
}

func (s *shell) completeDirs(ctx context.Context, prefix string) (iterator.Iterator[string], error) {
	root := prefix
	if root == "" {
		root = "."
	}
	return walkdir.ListDirs(ctx, s.fs, root)
}

// --- helpers ---

// --- fork conversation ---

const (
	forkPreviewHeight   = 15
	forkMaxListHeight   = 15
	forkSeparatorHeight = 1
	forkMinWidth        = 80
	forkSpanHPad        = 2
	forkSpanVPad        = 0
)

// forkCandidate describes a selectable message for the fork picker.
type forkCandidate struct {
	messageIndex int
	label        string
	preview      string
}

type forkPickerHandler struct {
	list        *component.FocusList
	candidates  []forkCandidate
	preview     *markdown.Component
	span        *component.Span
	innerW      int
	innerH      int
	previewH    int
	listH       int
	maxEntryW   int
	closeWindow func() error
	onSelect    func(forkCandidate) error
}

type forkPickerInner struct {
	h *forkPickerHandler
}

func (i *forkPickerInner) Dimensions() (int, int) {
	return forkPickerDimensions(len(i.h.candidates), i.h.maxEntryW, forkMinWidth)
}

func (i *forkPickerInner) Resize(w, h int) {
	i.h.innerW = w
	i.h.innerH = h
	i.h.previewH = forkPreviewHeight
	if i.h.previewH > h-1-forkSeparatorHeight {
		i.h.previewH = h - 1 - forkSeparatorHeight
	}
	if i.h.previewH < 0 {
		i.h.previewH = 0
	}
	i.h.listH = h - i.h.previewH - forkSeparatorHeight
	if i.h.listH < 1 {
		i.h.listH = 1
	}
	i.h.preview.Resize(w, i.h.previewH)
	i.h.list.Resize(w, i.h.listH)
}

func (i *forkPickerInner) Draw(w term.Writer) {
	i.h.preview.Draw(w)
	i.h.drawSeparator(w)
	vw := &component.VirtualWriter{
		Writer: w,
		Offset: term.Coordinates{Y: i.h.previewH + forkSeparatorHeight},
		Width:  i.h.innerW,
		Height: i.h.listH,
	}
	i.h.list.Draw(vw)
}

func newForkPickerHandler(
	candidates []forkCandidate,
	onSelect func(forkCandidate) error,
	closeWindow func() error,
) *forkPickerHandler {
	list := &component.FocusList{}
	list.InitWithAttr(
		term.Attributes{Fg: term.ColorDefault},
		term.Attributes{Fg: term.ColorRed, Attrs: term.AttrBold},
	)
	maxEntryW := 0
	for _, c := range candidates {
		list.PushBack(component.NewResponsiveString(c.label, component.StringResponsiveConfig{
			NoSplitWords: true,
			StringConfig: component.StringConfig{},
		}))
		if w := utf8.RuneCountInString(c.label); w > maxEntryW {
			maxEntryW = w
		}
	}
	if len(candidates) == 0 {
		empty := "(no user or assistant messages to fork from)"
		list.PushBack(component.NewResponsiveString(empty, component.StringResponsiveConfig{
			NoSplitWords: true,
			StringConfig: component.StringConfig{},
		}))
		maxEntryW = max(maxEntryW, utf8.RuneCountInString(empty))
	}
	preview := forkPreviewComponent(candidates, 0)
	h := &forkPickerHandler{
		list:        list,
		candidates:  candidates,
		preview:     preview,
		maxEntryW:   maxEntryW,
		closeWindow: closeWindow,
		onSelect:    onSelect,
	}
	h.span = component.NewSpan(&forkPickerInner{h: h}, component.SpanConfig{
		PadHorizontal:    forkSpanHPad,
		PadVertical:      forkSpanVPad,
		ContentAlignment: component.AlignmentCentered,
	})
	return h
}

func (h *forkPickerHandler) Handle(ev term.Event) (exit, handled bool) {
	if ev.Type != term.EventKey {
		return false, false
	}
	switch ev.Key {
	case term.KeyEsc:
		return true, true
	case term.KeyEnter:
		if len(h.candidates) == 0 {
			return true, true
		}
		if h.onSelect != nil {
			if err := h.onSelect(h.candidates[h.list.FocusOffset()]); err != nil {
				return true, true
			}
		}
		return true, true
	case term.KeyArrowUp:
		h.list.FocusUp()
		h.updatePreview()
		return false, true
	case term.KeyArrowDown:
		h.list.FocusDown()
		h.updatePreview()
		return false, true
	}
	if ev.Mod == term.ModCtrl {
		switch ev.Ch {
		case 'k', 'p':
			h.list.FocusUp()
			h.updatePreview()
			return false, true
		case 'j', 'n':
			h.list.FocusDown()
			h.updatePreview()
			return false, true
		}
	}
	return false, false
}

func (h *forkPickerHandler) Draw(w term.Writer) {
	h.span.Draw(w)
}

func (h *forkPickerHandler) Resize(w, hgt int) {
	h.span.Resize(w, hgt)
}

func (h *forkPickerHandler) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	return term.Coordinates{}, term.CursorStyleDefault, false
}

func (h *forkPickerHandler) Selection() (string, bool) {
	idx := h.list.FocusOffset()
	if idx >= len(h.candidates) {
		return "", false
	}
	return h.candidates[idx].label, true
}

func (h *forkPickerHandler) Close() error {
	if h.closeWindow != nil {
		return h.closeWindow()
	}
	return nil
}

func (h *forkPickerHandler) Dimensions() (int, int) {
	return h.span.Dimensions()
}

func (h *forkPickerHandler) updatePreview() {
	h.preview = forkPreviewComponent(h.candidates, h.list.FocusOffset())
	if h.innerW > 0 || h.innerH > 0 {
		h.preview.Resize(h.innerW, h.previewH)
	}
}

func (h *forkPickerHandler) drawSeparator(w term.Writer) {
	ch := component.FrameCharSetDefault().HorizontalTop
	attr := term.Attributes{Fg: term.ColorGray}
	y := h.previewH
	for x := range h.innerW {
		w.SetCell(term.Coordinates{X: x, Y: y}, term.NewCell(ch, 1, attr))
	}
}

func forkPreviewMarkdown(msg llmapi.Message) string {
	preview := strings.TrimSpace(msg.Content)
	if preview != "" {
		return preview
	}
	if len(msg.ToolCalls) > 0 {
		var b strings.Builder
		for i, tc := range msg.ToolCalls {
			if i > 0 {
				b.WriteString("\n\n")
			}
			fmt.Fprintf(&b, "**Tool Call:** %s\n```\n%s\n```", tc.Function.Name, tc.Function.Arguments)
		}
		return b.String()
	}
	return "*(empty)*"
}

func forkPreviewComponent(candidates []forkCandidate, focus int) *markdown.Component {
	content := "*(no message selected)*"
	if focus >= 0 && focus < len(candidates) {
		content = candidates[focus].preview
	}
	md, err := markdown.NewWithConfig(content, mdConfig())
	if err != nil {
		md, _ = markdown.NewWithConfig("*(preview unavailable)*", mdConfig())
	}
	return md
}

func forkPickerDimensions(count, entryWidth, minWidth int) (int, int) {
	width := max(minWidth, max(entryWidth, forkMinWidth))
	listHeight := count
	if listHeight == 0 {
		listHeight = 1
	}
	listHeight = min(listHeight, forkMaxListHeight)
	return width, forkPreviewHeight + forkSeparatorHeight + listHeight
}

// forkCandidates returns the user/assistant messages from msgs as labelled
// candidates for the fork picker.
func forkCandidates(messages []llmapi.Message) []forkCandidate {
	candidates := make([]forkCandidate, 0, len(messages))
	for i, msg := range messages {
		switch msg.Role {
		case llmapi.RoleUser:
			icon := ""
			if _, ok := agent.PeerFromSender(msg.Name); ok {
				icon = "󰚩"
			}
			candidates = append(candidates, forkCandidate{
				messageIndex: i,
				label:        fmt.Sprintf("%s %s", icon, truncatePreview(messagePreview(msg), 80)),
				preview:      forkPreviewMarkdown(msg),
			})
		case llmapi.RoleAssistant:
			if strings.TrimSpace(msg.Content) == "" {
				continue
			}
			candidates = append(candidates, forkCandidate{
				messageIndex: i,
				label:        fmt.Sprintf("󰚩 %s", truncatePreview(messagePreview(msg), 80)),
				preview:      forkPreviewMarkdown(msg),
			})
		}
	}
	return candidates
}

// messagePreview returns a single-line preview of a message's content.
func messagePreview(msg llmapi.Message) string {
	preview := strings.TrimSpace(msg.Content)
	if preview == "" && len(msg.ToolCalls) > 0 {
		preview = fmt.Sprintf("(%s tool call)", msg.ToolCalls[0].Function.Name)
	}
	if preview == "" {
		preview = "(empty)"
	}
	preview = strings.ReplaceAll(preview, "\n", " ")
	preview = strings.ReplaceAll(preview, "\t", " ")
	return strings.Join(strings.Fields(preview), " ")
}

// truncatePreview truncates s to max runes, appending "…" if needed.
func truncatePreview(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return s[:max-1] + "…"
}

// notify sends a notification if the notifications service is available.
func (s *shell) notify(level browserapi.NotificationLevel, msg string, args ...any) {
	if s.notifications == nil {
		return
	}
	_, _ = s.notifications.Notify(level, msg, args...)
}

// forkConversation opens an interactive floating picker showing the
// user/assistant messages of the dialogue. The user can select one
// with Up/Down and press Enter to fork the conversation at that point.
func (s *shell) forkConversation(
	ctx context.Context, id string,
) (iterator.Iterator[component.Responsive], error) {
	d, err := s.store.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get conversation %q: %w", id, err)
	}

	candidates := forkCandidates(d.Messages)

	var win browserapi.Window
	picker := newForkPickerHandler(candidates, func(candidate forkCandidate) error {
		forkedID, err := s.forkDialogue(context.Background(), d, candidate.messageIndex)
		if err != nil {
			s.notify(browserapi.LevelError, "Fork conversation %s: %v", id, err)
			return err
		}
		s.notify(browserapi.LevelSuccess, "Cloned conversation at the selected message. Open %s to resume it.", forkedID)
		return nil
	}, func() error {
		return s.wm.CloseWindow(win)
	})

	win, err = s.wm.Floating(picker, browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	})
	if err != nil {
		return nil, fmt.Errorf("open floating window: %w", err)
	}

	return iterator.Empty[component.Responsive](), nil
}

// forkDialogue creates a new dialogue that is a copy of the given dialogue
// up to and including the message at messageIndex, plus any trailing tool
// result messages.
func (s *shell) forkDialogue(ctx context.Context, d dialoguemanager.Dialogue, messageIndex int) (string, error) {
	if messageIndex < 0 || messageIndex >= len(d.Messages) {
		return "", fmt.Errorf("message index %d out of range [0, %d)", messageIndex, len(d.Messages))
	}

	end := messageIndex + 1
	for end < len(d.Messages) && d.Messages[end].Role == llmapi.RoleTool {
		end++
	}

	newID, err := dialoguemanager.NextForkID(ctx, s.store, d.ID)
	if err != nil {
		return "", fmt.Errorf("next fork ID for %q: %w", d.ID, err)
	}
	forked := dialoguemanager.Dialogue{
		ID:           newID,
		AgentID:      d.AgentID,
		Model:        d.Model,
		WorkspaceURI: d.WorkspaceURI,
		Overrides:    d.Overrides,
		SubAgent:     d.SubAgent,
		Private:      d.Private,
		Messages:     slices.Clone(d.Messages[:end]),
	}
	if err := s.store.Create(ctx, forked); err != nil {
		return "", fmt.Errorf("create forked dialogue: %w", err)
	}
	if err := dialoguemanager.CopyDocuments(s.store, d.ID, newID, d.Messages[end:]); err != nil {
		slog.Warn("fork documents", "dialogue", d.ID, "fork", newID, "error", err)
	}
	return newID, nil
}

// mdConfig returns a markdown.Config with HeaderPrefix disabled.
func mdConfig() markdown.Config {
	cfg := markdown.DefaultConfig()
	cfg.HeaderPrefix = false
	return cfg
}

func markdownOutput(content string) iterator.Iterator[component.Responsive] {
	return iterator.FromSlice([]component.Responsive{markdownResponsive(content)})
}

func markdownResponsive(content string) component.Responsive {
	cfg := mdConfig()
	md, err := markdown.NewWithConfig(content, cfg)
	if err != nil {
		return component.NewResponsiveString(content, component.StringResponsiveConfig{})
	}
	return md
}

func configValue(cfg configedit.Getter, key string) string {
	ctx := context.Background()
	if v, err := cfg.GetString(key).Resolve(ctx); err == nil {
		return v
	}
	if v, err := cfg.GetFloat(key).Resolve(ctx); err == nil {
		return fmt.Sprintf("%g", v)
	}
	if v, err := cfg.GetInt(key).Resolve(ctx); err == nil {
		return fmt.Sprintf("%d", v)
	}
	return ""
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh%dm", h, m)
}
