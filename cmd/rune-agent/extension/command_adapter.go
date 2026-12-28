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

package extension

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/audit"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/agentshell"
	"unstable.build/rune/cmd/rune-agent/configedit"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/cmd/rune-agent/llm/llmarg"
	"unstable.build/rune/internal/component/markdown"
	mdhandler "unstable.build/rune/internal/handler/markdown"
)

// commandAdapter wraps a repl.CommandHandler into a dialoguetui.CommandHandler
// with session-aware overrides for commands like /clear, /history, and /model.
type commandAdapter struct {
	handler    repl.CommandHandler
	dialogueID string
	resetFn    func() // visual reset of every view
	wm         browserapi.WindowManager
	store      dialoguemanager.Store
	// compactFn replaces the messages every view shows after a
	// successful compact.
	compactFn func(msgs []llmapi.Message)
	// holdFn makes the chat busy for the length of a compact and
	// returns what ends that. It is nil for a chat that runs no turns.
	holdFn func() (release func(), err error)

	// Model switching support. When agent is non-nil, the /model command
	// can switch the backing LLM service mid-conversation.
	agent        *agent.Agent
	llmSvc       llmapi.Service
	config       configedit.Config
	ctx          context.Context
	storage      storageapi.Service
	currentModel string
	defaultModel string
	// overrides are the model and effort the chat is set to, which it
	// reopens with.
	overrides    dialoguemanager.Overrides
	auditStore   *audit.Store
	modelToolsFn func(llmapi.Service, llmapi.ModelEntry)

	// Skill resolution. When a /name command matches a skill, the
	// formatted skill content is returned as UserMessage.
	skillRegistry *skills.SkillRegistry

	// cwd is the workspace whose chats /policy reflects on.
	cwd workspaceapi.URI
	// policies backs /policy. It is nil for a chat without turn
	// policies.
	policies *policies
	// statusBarFn mutates the status bar state every view of the chat
	// shows. It is nil for sessions without a status bar.
	statusBarFn func(func(*dialoguetui.StatusBarState))
}

// commandAdapterDeps groups the values commandAdapter borrows from its
// owning aiEditorHandler. Keeping them in a struct lets handleChat thread
// a single argument to newCommandAdapter instead of a long parameter list.
type commandAdapterDeps struct {
	handler       repl.CommandHandler
	dialogueID    string
	wm            browserapi.WindowManager
	store         dialoguemanager.Store
	llmSvc        llmapi.Service
	config        configedit.Config
	ctx           context.Context
	storage       storageapi.Service
	currentModel  string
	defaultModel  string
	skillRegistry *skills.SkillRegistry
	auditStore    *audit.Store
	cwd           workspaceapi.URI
	policies      *policies

	// session is the chat the commands act on, whose views the
	// closures below change.
	session *chatSession
}

// newCommandAdapter builds the commandAdapter and the closures that
// change the views of deps.session.
func newCommandAdapter(deps commandAdapterDeps) *commandAdapter {
	return &commandAdapter{
		handler:       deps.handler,
		dialogueID:    deps.dialogueID,
		wm:            deps.wm,
		store:         deps.store,
		llmSvc:        deps.llmSvc,
		config:        deps.config,
		ctx:           deps.ctx,
		storage:       deps.storage,
		currentModel:  deps.currentModel,
		defaultModel:  deps.defaultModel,
		skillRegistry: deps.skillRegistry,
		auditStore:    deps.auditStore,
		cwd:           deps.cwd,
		policies:      deps.policies,
		resetFn:       func() { deps.session.replace(nil) },
		statusBarFn:   deps.session.setStatusBarState,
		compactFn:     deps.session.replace,
		holdFn:        deps.session.hold,
	}
}

func (a *commandAdapter) HandleCommand(
	ctx context.Context, name string, args []string,
) (dialoguetui.CommandResult, error) {
	// Check if the command matches a skill before dispatching as a shell command.
	if skill, ok := a.skillRegistry.Get(name); ok {
		return dialoguetui.CommandResult{
			UserMessage: formatSkillMessage(skill, strings.Join(args, " ")),
			SkillName:   skill.Name,
		}, nil
	}

	switch name {
	case "clear":
		if err := rejectPositionalID(name, args); err != nil {
			return dialoguetui.CommandResult{}, err
		}
		return a.handleClear(ctx)
	case "history":
		if err := rejectPositionalID(name, args); err != nil {
			return dialoguetui.CommandResult{}, err
		}
		name = "chats"
		args = []string{"show", a.dialogueID}
	case "compact":
		if len(args) > 1 {
			return dialoguetui.CommandResult{}, errors.New("usage: /compact [<model>]")
		}
		return a.handleCompact(ctx, args)
	case "export":
		if err := rejectPositionalID(name, args); err != nil {
			return dialoguetui.CommandResult{}, err
		}
		name = "chats"
		args = append([]string{"export"}, args...)
		args = append(args, a.dialogueID)
	case "log":
		if err := rejectPositionalID(name, args); err != nil {
			return dialoguetui.CommandResult{}, err
		}
		name = "chats"
		args = []string{"log", a.dialogueID}
	case "model":
		return a.handleModel(ctx, args)
	case "effort":
		return a.handleEffort(ctx, args)
	case "policy":
		return a.handlePolicy(ctx, args)
	case "speed":
		return a.handleSpeed(args)
	case "max_tokens":
		return a.handleMaxTokens(args)
	case "fork":
		if err := rejectPositionalID(name, args); err != nil {
			return dialoguetui.CommandResult{}, err
		}
		name = "chats"
		args = []string{"fork", a.dialogueID}
	}
	it, err := a.handler.HandleCommand(
		ctx, repl.Command{Name: name, Args: args}, repl.NopProgressWriter(),
	)
	if errors.Is(err, agentshell.ErrExit) {
		return dialoguetui.CommandResult{Exit: true}, nil
	}
	if err != nil {
		return dialoguetui.CommandResult{}, err
	}

	items, drainErr := iterator.ToSlice(ctx, it)
	_ = it.Close()
	if drainErr != nil {
		return dialoguetui.CommandResult{}, drainErr
	}
	if len(items) == 0 {
		return dialoguetui.CommandResult{}, nil
	}

	a.openCommandFloating(items)
	return dialoguetui.CommandResult{}, nil
}

// rejectPositionalID returns an error if args contains a non-flag
// positional argument. Chat commands act on the open chat only, so a
// dialogue id is no longer accepted.
func rejectPositionalID(name string, args []string) error {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "--") {
			return fmt.Errorf("/%s does not take a dialogue id; it acts on the open chat", name)
		}
	}
	return nil
}

// formatSkillMessage formats the user-visible portion of a slash-command
// invocation. The full skill body is injected as a system message by
// Agent.run via WithSkillName; this function only emits the
// command envelope and any user-supplied arguments.
//
// A <command-hint> envelope is appended so the model is told, inline
// in the user turn, to invoke the skill tool. Without this cue the
// model frequently fails to notice the system-message skill body and
// either ignores the command or falls back to request_skill.
// Agent skills get no hint: the message goes to the sub-agent running
// the skill, whose system prompt the skill already is.
func formatSkillMessage(skill skills.Skill, args string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<command-message>%s</command-message>\n", skill.Name)
	fmt.Fprintf(&b, "<command-name>/%s</command-name>", skill.Name)
	if args != "" {
		b.WriteString("\n")
		b.WriteString(args)
	}
	if skill.Type != "agent" {
		fmt.Fprintf(
			&b,
			"\n<command-hint>Call the skill tool with name=%q to load and run this skill.</command-hint>",
			skill.Name,
		)
	}
	return b.String()
}

// handleModel shows the current model or switches to a new one, which
// the chat reopens with.
func (a *commandAdapter) handleModel(
	ctx context.Context, args []string,
) (dialoguetui.CommandResult, error) {
	if len(args) == 0 {
		md, err := markdown.New(a.resolvedModelLabel(ctx))
		if err != nil {
			return dialoguetui.CommandResult{}, err
		}
		return dialoguetui.CommandResult{
			Display: iterator.FromSlice([]component.Responsive{md}),
		}, nil
	}
	arg := args[0]
	entry, err := llmarg.Resolve(ctx, a.llmSvc, arg)
	if err != nil {
		return dialoguetui.CommandResult{}, err
	}
	overrides := a.overrides
	overrides.Model = overrideModel(arg, a.defaultModel, entry)
	if err := a.agent.SetOverrides(ctx, a.dialogueID, overrides); err != nil {
		return dialoguetui.CommandResult{}, fmt.Errorf("save the chat's model: %w", err)
	}
	a.overrides = overrides
	svc := a.llmSvc
	if a.auditStore != nil {
		svc = audit.NewService(svc, a.auditStore, entry)
	}
	if a.modelToolsFn != nil {
		a.modelToolsFn(svc, entry)
	}
	a.agent.SwapService(svc, entry)
	a.syncStatusBarModel()
	qualified := entry.Provider + "/" + entry.Name
	a.currentModel = qualified
	md, err := markdown.New(fmt.Sprintf("Switched to model **%s**", qualified))
	if err != nil {
		return dialoguetui.CommandResult{}, err
	}
	return dialoguetui.CommandResult{
		Display: iterator.FromSlice([]component.Responsive{md}),
	}, nil
}

// overrideModel returns what a chat stores as the model arg it was set
// to, which resolved to entry: nothing for defaultModel, which a chat set
// to no model follows too; an alias as is, so that the chat follows it;
// and a bare model name with its provider, so that it does not become
// ambiguous once another provider offers the name.
func overrideModel(arg, defaultModel string, entry llmapi.ModelEntry) string {
	switch arg {
	case defaultModel:
		return ""
	case entry.Name:
		return llmarg.Qualify(entry)
	}
	return arg
}

// resolvedModelLabel returns the qualified provider/model the session
// currently uses. currentModel may be a router alias (e.g. "default"),
// so it is resolved through the service rather than displayed verbatim.
func (a *commandAdapter) resolvedModelLabel(ctx context.Context) string {
	if entry, err := llmarg.Resolve(ctx, a.llmSvc, a.currentModel); err == nil {
		return entry.Provider + "/" + entry.Name
	}
	return a.currentModel
}

// syncStatusBarModel republishes the agent's model, effort and token
// budgets to the chat status bar. Call it after anything that rebinds
// the session to a different model or changes those budgets.
func (a *commandAdapter) syncStatusBarModel() {
	if a.agent == nil || a.statusBarFn == nil {
		return
	}
	entry := a.agent.ModelEntry()
	// Name the level requests run at, the model alias's when the chat
	// sets none, rather than leaving the bar reading "default".
	effort := string(a.agent.EffectiveEffort())
	// Only show a speed the request is billed at, so a model switch to one
	// without that speed clears it from the bar.
	var speed string
	if s := a.agent.Speed(); llmarg.SupportsSpeed(entry, s) {
		speed = string(s)
	}
	maxTokens := a.agent.MaxOutputTokens()
	a.statusBarFn(func(s *dialoguetui.StatusBarState) {
		s.Model = entry.Name
		s.Provider = entry.Provider
		s.Effort = effort
		s.Speed = speed
		s.MaxTokens = maxTokens
		if entry.ContextWindow > 0 {
			s.ContextWindow = entry.ContextWindow
		}
	})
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

// handleEffort shows the current effort level or sets a new one, which
// the chat reopens with.
func (a *commandAdapter) handleEffort(ctx context.Context, args []string) (dialoguetui.CommandResult, error) {
	if len(args) == 0 {
		md, err := markdown.New(effortLabel(a.agent.Effort(), a.agent.EffectiveEffort()))
		if err != nil {
			return dialoguetui.CommandResult{}, err
		}
		return dialoguetui.CommandResult{
			Display: iterator.FromSlice([]component.Responsive{md}),
		}, nil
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
		return dialoguetui.CommandResult{}, fmt.Errorf(
			"invalid effort level %q: must be none, minimal, low, medium, high, xhigh, max, or ultra",
			args[0])
	}

	overrides := a.overrides
	overrides.Effort = level
	if err := a.agent.SetOverrides(ctx, a.dialogueID, overrides); err != nil {
		return dialoguetui.CommandResult{}, fmt.Errorf("save the chat's effort: %w", err)
	}
	a.overrides = overrides
	a.agent.SetEffort(level)
	a.syncStatusBarModel()
	md, err := markdown.New(fmt.Sprintf("Set effort level to **%s**.", level))
	if err != nil {
		return dialoguetui.CommandResult{}, err
	}
	return dialoguetui.CommandResult{
		Display: iterator.FromSlice([]component.Responsive{md}),
	}, nil
}

// effortLabel describes the effort a chat runs at: the one it chose, else
// effective, which its model's alias decides, else the provider's default
// for a model that takes none.
func effortLabel(chosen, effective llmapi.ReasoningEffort) string {
	switch {
	case chosen != "":
		return fmt.Sprintf("Current effort level: **%s**", chosen)
	case effective != "":
		return fmt.Sprintf("Current effort level: **%s**, the model alias's", effective)
	default:
		return "Current effort level: **model default**"
	}
}

const policyUsage = "usage: /policy [show | load <name|path> | off | reflect [<name>]]"

// handlePolicy shows the chat's turn policy, loads one from a file,
// restores the default, or writes a workspace policy from the workspace's
// latest chats.
func (a *commandAdapter) handlePolicy(ctx context.Context, args []string) (dialoguetui.CommandResult, error) {
	if a.agent == nil || a.policies == nil {
		return dialoguetui.CommandResult{}, errors.New("this chat has no turn policy")
	}
	sub := "show"
	if len(args) > 0 {
		sub = args[0]
	}
	var text string
	switch {
	case sub == "show" && len(args) <= 1:
		r, err := a.agent.ShowPolicy(ctx, a.dialogueID)
		if err != nil {
			return dialoguetui.CommandResult{}, err
		}
		text = describePolicy(r)
	case sub == "load" && len(args) == 2:
		f, err := a.policies.find(args[1])
		if err != nil {
			return dialoguetui.CommandResult{}, err
		}
		version, hooks, err := a.agent.LoadPolicy(ctx, a.dialogueID, f.source)
		if err != nil {
			return dialoguetui.CommandResult{}, fmt.Errorf("%s rejected: %w", f.path, err)
		}
		text = fmt.Sprintf("Loaded %s as turn policy v%d (hooks: %s). It applies from the next request.",
			agent.CodeSpan(f.path), version, strings.Join(hooks, ", "))
	case sub == "off" && len(args) == 1:
		version, _, err := a.agent.LoadPolicy(ctx, a.dialogueID, "")
		if err != nil {
			return dialoguetui.CommandResult{}, err
		}
		text = fmt.Sprintf("Turn policy v%d: the default policy. It applies from the next request.", version)
	case sub == "reflect" && len(args) <= 2:
		name := "reflected"
		if len(args) == 2 {
			name = args[1]
		}
		if name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
			return dialoguetui.CommandResult{}, fmt.Errorf("invalid policy name %q", name)
		}
		var err error
		if text, err = a.reflectPolicy(ctx, name); err != nil {
			return dialoguetui.CommandResult{}, err
		}
	default:
		return dialoguetui.CommandResult{}, errors.New(policyUsage)
	}
	md, err := markdown.New(text)
	if err != nil {
		return dialoguetui.CommandResult{}, err
	}
	return dialoguetui.CommandResult{Display: iterator.FromSlice([]component.Responsive{md})}, nil
}

// reflectPolicy has the policy model write the turn policy name for this
// workspace from its latest chats, and saves it trusted.
func (a *commandAdapter) reflectPolicy(ctx context.Context, name string) (string, error) {
	tasks, digest, err := reflectionBrief(ctx, a.store, a.auditStore, a.cwd, reflectDialogues)
	if err != nil {
		return "", err
	}
	model, err := llmarg.Resolve(ctx, a.llmSvc, agent.PolicyModelAlias)
	if err != nil {
		return "", err
	}
	source, err := agent.AuthorPolicy(ctx, a.llmSvc, model, agent.AuthorRequest{
		Task:     "Write the turn policy this workspace's chats should start with. Their latest tasks:\n" + tasks,
		Current:  a.policies.starting(),
		Fallback: a.policies.fallback(),
		Rules:    a.policies.cfg.rules,
		Digest:   "Latest chats, newest first:\n" + digest,
	})
	if err != nil {
		return "", err
	}
	f, err := a.policies.write(ctx, name, source)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Wrote %s. Load it into this chat with `/policy load %s`, or start every chat "+
		"with it by setting `policy.file: %s` in the rune-agent config.", agent.CodeSpan(f.path), name, name), nil
}

// validSpeeds lists the allowed inference speed values.
var validSpeeds = []llmapi.Speed{
	llmapi.SpeedStandard,
	llmapi.SpeedFast,
	llmapi.SpeedUltrafast,
}

// handleSpeed shows the current inference speed or sets a new one.
func (a *commandAdapter) handleSpeed(args []string) (dialoguetui.CommandResult, error) {
	var text string
	if len(args) == 0 {
		current := a.agent.Speed()
		if current == "" {
			current = llmapi.SpeedStandard
		}
		text = fmt.Sprintf("Current speed: **%s**", current)
	} else {
		speed := llmapi.Speed(args[0])
		if !slices.Contains(validSpeeds, speed) {
			return dialoguetui.CommandResult{}, fmt.Errorf(
				"invalid speed %q: must be standard, fast, or ultrafast", args[0])
		}
		stored := speed
		if stored == llmapi.SpeedStandard {
			stored = ""
		}
		a.agent.SetSpeed(stored)
		a.syncStatusBarModel()

		text = fmt.Sprintf("Set speed to **%s**.", speed)
		if entry := a.agent.ModelEntry(); !llmarg.SupportsSpeed(entry, speed) {
			text += fmt.Sprintf(" %s/%s has no %s mode, so its requests run at standard speed.",
				entry.Provider, entry.Name, speed)
		}
	}
	md, err := markdown.New(text)
	if err != nil {
		return dialoguetui.CommandResult{}, err
	}
	return dialoguetui.CommandResult{
		Display: iterator.FromSlice([]component.Responsive{md}),
	}, nil
}

// handleMaxTokens shows or sets the per-session max-output-token override.
func (a *commandAdapter) handleMaxTokens(args []string) (dialoguetui.CommandResult, error) {
	if len(args) == 0 {
		current := a.agent.MaxOutputTokens()
		text := "Current max output tokens: provider/config default"
		if current > 0 {
			text = fmt.Sprintf("Current max output tokens: **%d**", current)
		}
		md, err := markdown.New(text)
		if err != nil {
			return dialoguetui.CommandResult{}, err
		}
		return dialoguetui.CommandResult{
			Display: iterator.FromSlice([]component.Responsive{md}),
		}, nil
	}

	n, err := strconv.Atoi(args[0])
	if err != nil || n <= 0 {
		return dialoguetui.CommandResult{}, fmt.Errorf(
			"invalid max_tokens value %q: must be a positive integer", args[0])
	}

	if err := llmarg.ValidateMaxOutputTokens(a.agent.ModelEntry(), n); err != nil {
		return dialoguetui.CommandResult{}, err
	}

	a.agent.SetMaxOutputTokens(n)
	a.syncStatusBarModel()
	md, err := markdown.New(fmt.Sprintf("Set max output tokens to **%d**.", n))
	if err != nil {
		return dialoguetui.CommandResult{}, err
	}
	return dialoguetui.CommandResult{
		Display: iterator.FromSlice([]component.Responsive{md}),
	}, nil
}

// handleClear resets the UI, runs the archive+clear via the shell, and
// returns the confirmation message inline instead of in a floating window.
func (a *commandAdapter) handleClear(ctx context.Context) (dialoguetui.CommandResult, error) {
	if a.resetFn != nil {
		a.resetFn()
	}
	it, err := a.handler.HandleCommand(ctx, repl.Command{
		Name: "chats", Args: []string{"clear", a.dialogueID},
	}, repl.NopProgressWriter())
	if err != nil {
		return dialoguetui.CommandResult{}, err
	}
	items, drainErr := iterator.ToSlice(ctx, it)
	_ = it.Close()
	if drainErr != nil {
		return dialoguetui.CommandResult{}, drainErr
	}
	if len(items) == 0 {
		return dialoguetui.CommandResult{}, nil
	}
	return dialoguetui.CommandResult{
		Display: iterator.FromSlice(items),
	}, nil
}

// handleCompact returns a lazy iterator that blocks during the LLM
// summarisation call so AddCommand's animation plays. After the iterator
// is fully drained, its Close method (which runs AFTER AddCommand removes
// the animation node) resets the component and replays the compacted
// messages. This ordering avoids the panic from Remove-after-Reset.
func (a *commandAdapter) handleCompact(
	_ context.Context, args []string,
) (dialoguetui.CommandResult, error) {
	var model string
	if len(args) > 0 {
		model = args[0]
	}
	return dialoguetui.CommandResult{
		Phase: phaseCompacting,
		Display: &compactIterator{
			handler:    a.handler,
			store:      a.store,
			dialogueID: a.dialogueID,
			model:      model,
			compactFn:  a.compactFn,
			hold:       a.holdFn,
		},
	}, nil
}

const (
	// The strip inserts a space after the icon; the icon itself occupies
	// two columns in the SDK's width table.
	reviewAttachmentIcon = '\uf4d2'
	// reviewAttachmentID is the attachment of the code review the user
	// sent the chat, which one sent later replaces.
	reviewAttachmentID   = "review"
	reviewAttachmentName = "code review"
	// reviewHeading introduces the review to the model.
	reviewHeading = "Code review from the user:"
)

func (a *commandAdapter) openCommandFloating(items []component.Responsive) {
	// When the single item is a markdown component, use the markdown handler
	// which provides rich navigation (vi keys, search, mouse selection).
	if len(items) == 1 {
		if md, ok := items[0].(*markdown.Component); ok {
			a.openMarkdownFloating(md)
			return
		}
	}

	list := component.NewResponsiveList()
	for _, item := range items {
		list.PushBack(item)
	}

	listHandler := handler.NopFromComponent(list)
	scrollHandler := handler.Wrap(listHandler, func(ev term.Event) (exit, handled bool) {
		if ev.Type != term.EventKey {
			return
		}
		switch ev.Key {
		case term.KeyEsc:
			return true, true
		case term.KeyArrowUp:
			list.SeekUp()
			return false, true
		case term.KeyArrowDown:
			list.SeekDown()
			return false, true
		}
		if ev.Mod == term.ModCtrl {
			switch ev.Ch {
			case 'k', 'p':
				list.SeekUp()
				return false, true
			case 'j', 'n':
				list.SeekDown()
				return false, true
			}
		}
		return
	})

	floating := browserapi.FuncFloating(browserapi.NopHandler(scrollHandler), func() (int, int) {
		h := list.Height(floatingWidth)
		return floatingWidth, min(h, floatingHeight)
	})
	_, err := a.wm.Floating(floating, browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	})
	if err != nil {
		slog.Error("command floating window", "error", err)
	}
}

func (a *commandAdapter) openMarkdownFloating(md *markdown.Component) {
	mdh := mdhandler.New(md)
	floating := browserapi.FuncFloating(browserapi.FuncHandler(mdh, mdh.Close), mdh.Dimensions)
	_, err := a.wm.Floating(floating, browserapi.FloatingConfig{
		Alignment: component.AlignmentCentered,
	})
	if err != nil {
		slog.Error("command floating window", "error", err)
	}
}

func (a *commandAdapter) Complete(
	ctx context.Context, name string, args []string,
) (iterator.Iterator[string], error) {
	if name == "compact" && len(args) > 1 {
		return iterator.FromSlice[string](nil), nil
	}
	if (name == "model" || name == "compact") && a.llmSvc != nil {
		// Qualified to disambiguate name collisions across providers
		// (e.g. openai/gpt-5.5 vs codex/gpt-5.5).
		return iterator.Map(a.llmSvc.Models(), func(e llmapi.ModelEntry) string {
			return e.Provider + "/" + e.Name
		}), nil
	}
	if name == "effort" {
		levels := make([]string, len(validEffortLevels))
		for i, l := range validEffortLevels {
			levels[i] = string(l)
		}
		return iterator.FromSlice(levels), nil
	}
	if name == "policy" {
		switch {
		case len(args) <= 1:
			return iterator.FromSlice([]string{"show", "load", "off", "reflect"}), nil
		case len(args) == 2 && args[0] == "load":
			return iterator.FromSlice(a.policies.names()), nil
		}
		return iterator.FromSlice[string](nil), nil
	}
	if name == "speed" {
		speeds := make([]string, len(validSpeeds))
		for i, s := range validSpeeds {
			speeds[i] = string(s)
		}
		return iterator.FromSlice(speeds), nil
	}
	return a.handler.Complete(ctx, name, args)
}
