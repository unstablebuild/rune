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
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"

	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/llm/anthropic"
	"unstable.build/rune/internal/llm/codex"
	"unstable.build/rune/internal/llm/gemini"
	"unstable.build/rune/internal/llm/llmconversation"
)

// floatingWindowManager records the floating windows commands open.
type floatingWindowManager struct {
	recordingWindowManager
	floatings []browserapi.Floating
	closes    int
}

func (m *floatingWindowManager) Floating(
	f browserapi.Floating, _ browserapi.FloatingConfig,
) (browserapi.Window, error) {
	m.floatings = append(m.floatings, f)
	return nil, nil
}

func (m *floatingWindowManager) CloseWindow(browserapi.Window) error {
	m.closes++
	return nil
}

func TestCommandFloatingCloseLeavesItsWindow(t *testing.T) {
	md, err := markdown.New("# hello")
	require.NoError(t, err)
	for _, tc := range []struct {
		name  string
		items []component.Responsive
	}{
		{"markdown", []component.Responsive{md}},
		{"list", []component.Responsive{component.NewResponsiveString("a", component.StringResponsiveConfig{}), md}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wm := &floatingWindowManager{}
			a := &commandAdapter{wm: wm}
			a.openCommandFloating(tc.items)
			require.Len(t, wm.floatings, 1)

			require.NoError(t, wm.floatings[0].Close())

			assert.Zero(t, wm.closes,
				"the window may already show other content when the output is released")
		})
	}
}

// newMaxTokensAdapter builds a commandAdapter whose agent is bound to a
// concrete model so handleMaxTokens can validate against its documented
// output ceiling.
func newMaxTokensAdapter(t *testing.T, model llmapi.ModelEntry) *commandAdapter {
	t.Helper()
	svc := llmtest.New([]llmapi.ModelEntry{model})
	registry := agent.NewRegistry()
	skillReg := skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
	store := newMemDialogueStore()
	ag := agent.NewAgent(svc, registry, skillReg, store, agent.NoMemory(), agent.Config{
		SystemPrompt: "test",
		Model:        model,
	})
	return &commandAdapter{agent: ag}
}

func TestCommandAdapterMaxTokensValidatesAgainstModel(t *testing.T) {
	model := llmapi.ModelEntry{
		Provider: anthropic.LLMProvider, Name: anthropic.ClaudeFable5, ContextWindow: 1_000_000,
	}

	a := newMaxTokensAdapter(t, model)
	_, err := a.handleMaxTokens([]string{"200000"})
	require.Error(t, err)
	assert.Equal(t,
		"claude-fable-5 supports at most 128000 max output tokens; 200000 is too large",
		err.Error())
	assert.Equal(t, 0, a.agent.MaxOutputTokens(), "rejected value must not be applied")

	_, err = a.handleMaxTokens([]string{"64000"})
	require.NoError(t, err)
	assert.Equal(t, 64000, a.agent.MaxOutputTokens())
}

func TestCommandAdapterMaxTokensRejectsCodex(t *testing.T) {
	model := llmapi.ModelEntry{
		Provider: codex.LLMProvider, Name: codex.GPT5Dot6Sol, ContextWindow: 872_000,
	}

	a := newMaxTokensAdapter(t, model)
	_, err := a.handleMaxTokens([]string{"4096"})
	require.EqualError(t, err,
		"codex/gpt-5.6-sol does not support custom max output token limits")
	assert.Equal(t, 0, a.agent.MaxOutputTokens(), "rejected value must not be applied")
}

func TestCommandAdapterMaxTokensValidatesCurrentGeminiFlashModels(t *testing.T) {
	for _, name := range []string{gemini.Gemini_3_6_Flash, gemini.Gemini_3_5_FlashLite} {
		t.Run(name, func(t *testing.T) {
			model := llmapi.ModelEntry{
				Provider: gemini.LLMProvider, Name: name, ContextWindow: 1_048_576,
			}

			a := newMaxTokensAdapter(t, model)
			_, err := a.handleMaxTokens([]string{"65537"})
			require.EqualError(t, err,
				name+" supports at most 65536 max output tokens; 65537 is too large")
			assert.Equal(t, 0, a.agent.MaxOutputTokens(), "rejected value must not be applied")

			_, err = a.handleMaxTokens([]string{"65536"})
			require.NoError(t, err)
			assert.Equal(t, 65536, a.agent.MaxOutputTokens())
		})
	}
}

func TestCommandAdapterEffortReportsTheAliasEffort(t *testing.T) {
	model := llmapi.ModelEntry{
		Provider: anthropic.LLMProvider, Name: anthropic.ClaudeFable5, ContextWindow: 1_000_000,
		ReasoningEffort: llmapi.ReasoningEffortMedium,
	}
	a := newMaxTokensAdapter(t, model)
	require.Empty(t, a.agent.Effort(), "fresh agent must not carry an injected effort")

	res, err := a.handleEffort(t.Context(), nil)
	require.NoError(t, err)
	assert.Contains(t, renderDisplay(t, res.Display), "Current effort level: medium, the model alias's")

	_, err = a.handleEffort(t.Context(), []string{"low"})
	require.NoError(t, err)
	assert.Equal(t, llmapi.ReasoningEffortLow, a.agent.Effort())
	res, err = a.handleEffort(t.Context(), nil)
	require.NoError(t, err)
	assert.Contains(t, renderDisplay(t, res.Display), "Current effort level: low")
	assert.NotContains(t, renderDisplay(t, res.Display), "alias")

	a.agent.SwapService(a.llmSvc, llmapi.ModelEntry{Provider: "custom", Name: "my-model"})
	a.agent.SetEffort("")
	res, err = a.handleEffort(t.Context(), nil)
	require.NoError(t, err)
	assert.Contains(t, renderDisplay(t, res.Display), "model default", "a model that takes no effort")
}

func TestCommandAdapterStoresWhatTheChatIsSetTo(t *testing.T) {
	model := llmapi.ModelEntry{Provider: "openai", Name: "model"}
	other := llmapi.ModelEntry{Provider: "openai", Name: "other"}
	svc := llmtest.New([]llmapi.ModelEntry{model, other})
	svc.SetAlias(llmapi.DefaultModel, model)
	svc.SetAlias("fast", other)
	store := newMemDialogueStore()
	require.NoError(t, store.Create(t.Context(), dialoguemanager.Dialogue{ID: "chat"}))
	skillReg := skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
	a := &commandAdapter{
		dialogueID:    "chat",
		llmSvc:        svc,
		defaultModel:  llmapi.DefaultModel,
		skillRegistry: skillReg,
		agent: agent.NewAgent(svc, agent.NewRegistry(), skillReg, store, agent.NoMemory(),
			agent.Config{SystemPrompt: "test", Model: model}),
	}

	for _, step := range []struct {
		command, arg string
		want         dialoguemanager.Overrides
	}{
		{"model", "openai/other", dialoguemanager.Overrides{Model: "openai/other"}},
		{"effort", "low", dialoguemanager.Overrides{Model: "openai/other", Effort: llmapi.ReasoningEffortLow}},
		{"model", "fast", dialoguemanager.Overrides{Model: "fast", Effort: llmapi.ReasoningEffortLow}},
		{"model", "other", dialoguemanager.Overrides{Model: "openai/other", Effort: llmapi.ReasoningEffortLow}},
		{"model", llmapi.DefaultModel, dialoguemanager.Overrides{Effort: llmapi.ReasoningEffortLow}},
	} {
		_, err := a.HandleCommand(t.Context(), step.command, []string{step.arg})
		require.NoError(t, err, "/%s %s", step.command, step.arg)
		d, err := store.Get(t.Context(), "chat")
		require.NoError(t, err)
		assert.Equal(t, step.want, d.Overrides, "/%s %s", step.command, step.arg)
	}
}

func TestCommandAdapterSpeed(t *testing.T) {
	opus := llmapi.ModelEntry{Provider: anthropic.LLMProvider, Name: anthropic.ClaudeOpus5Dot5}
	sonnet := llmapi.ModelEntry{Provider: anthropic.LLMProvider, Name: anthropic.ClaudeSonnet5Dot5}
	tests := []struct {
		name      string
		model     llmapi.ModelEntry
		initial   llmapi.Speed
		args      []string
		wantSpeed llmapi.Speed
		wantText  string
		wantErr   string
	}{
		{
			name: "show unset reads standard", model: opus,
			wantText: "Current speed: standard",
		},
		{
			name: "show set speed", model: opus, initial: llmapi.SpeedFast,
			wantSpeed: llmapi.SpeedFast, wantText: "Current speed: fast",
		},
		{
			name: "set fast on a supported model", model: opus, args: []string{"fast"},
			wantSpeed: llmapi.SpeedFast, wantText: "Set speed to fast.",
		},
		{
			name: "set fast on an unsupported model", model: sonnet, args: []string{"fast"},
			wantSpeed: llmapi.SpeedFast,
			wantText: "Set speed to fast. anthropic/claude-sonnet-5-5 has no fast mode, " +
				"so its requests run at standard speed.",
		},
		{
			name: "standard clears the speed", model: opus, initial: llmapi.SpeedFast,
			args: []string{"standard"}, wantText: "Set speed to standard.",
		},
		{
			name: "invalid speed", model: opus, initial: llmapi.SpeedFast, args: []string{"warp"},
			wantSpeed: llmapi.SpeedFast,
			wantErr:   `invalid speed "warp": must be standard, fast, or ultrafast`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newMaxTokensAdapter(t, tt.model)
			a.agent.SetSpeed(tt.initial)

			res, err := a.handleSpeed(tt.args)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				got := strings.Join(strings.Fields(renderDisplay(t, res.Display)), " ")
				assert.Equal(t, tt.wantText, got)
			}
			assert.Equal(t, tt.wantSpeed, a.agent.Speed())
		})
	}
}

func TestCommandAdapterSpeedCompleter(t *testing.T) {
	ctx := context.Background()
	it, err := (&commandAdapter{}).Complete(ctx, "speed", nil)
	require.NoError(t, err)
	got, err := iterator.ToSlice(ctx, it)
	require.NoError(t, err)
	assert.Equal(t, []string{"standard", "fast", "ultrafast"}, got)
}

func renderDisplay(t *testing.T, it iterator.Iterator[component.Responsive]) string {
	t.Helper()
	w := term.NewStringWriter(60, 4)
	for {
		comp, ok := it.Next(t.Context())
		if !ok {
			break
		}
		comp.Resize(60, comp.Height(60))
		comp.Draw(w)
	}
	require.NoError(t, w.Flush())
	return w.String()
}

// captureCommandHandler records the last repl.Command it received and
// yields no output components.
type captureCommandHandler struct {
	last repl.Command
}

func (c *captureCommandHandler) HandleCommand(
	_ context.Context, cmd repl.Command, _ repl.ProgressWriter,
) (iterator.Iterator[component.Responsive], error) {
	c.last = cmd
	return iterator.FromSlice[component.Responsive](nil), nil
}

func (c *captureCommandHandler) Complete(
	_ context.Context, _ string, _ []string,
) (iterator.Iterator[string], error) {
	return iterator.FromSlice[string](nil), nil
}

func newCaptureAdapter(h repl.CommandHandler) *commandAdapter {
	return &commandAdapter{
		handler:       h,
		dialogueID:    "rolling-fox",
		skillRegistry: skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil),
	}
}

func TestCommandAdapterScopesToOpenChat(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantName string
		wantArgs []string
	}{
		{"history", nil, "chats", []string{"show", "rolling-fox"}},
		{"log", nil, "chats", []string{"log", "rolling-fox"}},
		{"fork", nil, "chats", []string{"fork", "rolling-fox"}},
		{"export", nil, "chats", []string{"export", "rolling-fox"}},
		{"export", []string{"--audit"}, "chats", []string{"export", "--audit", "rolling-fox"}},
	}
	for _, tc := range tests {
		t.Run(tc.name+strings.Join(tc.args, ""), func(t *testing.T) {
			h := &captureCommandHandler{}
			a := newCaptureAdapter(h)
			_, err := a.HandleCommand(context.Background(), tc.name, tc.args)
			require.NoError(t, err)
			assert.Equal(t, tc.wantName, h.last.Name)
			assert.Equal(t, tc.wantArgs, h.last.Args)
		})
	}
}

func TestCommandAdapterCompactScopesToOpenChat(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		wantArgs []string
	}{
		{"default", nil, []string{"compact", "rolling-fox"}},
		{"model", []string{"openai/gpt-5.5"}, []string{"compact", "rolling-fox", "openai/gpt-5.5"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &captureCommandHandler{}
			a := newCaptureAdapter(h)
			res, err := a.HandleCommand(context.Background(), "compact", tc.args)
			require.NoError(t, err)
			require.NotNil(t, res.Display)
			_, _ = res.Display.Next(context.Background())
			assert.Equal(t, "chats", h.last.Name)
			assert.Equal(t, tc.wantArgs, h.last.Args)
		})
	}

	a := newCaptureAdapter(&captureCommandHandler{})
	_, err := a.HandleCommand(context.Background(), "compact", []string{"openai/gpt-5", "codex/gpt-5"})
	require.Error(t, err)
}

func TestCommandAdapterRejectsPositionalID(t *testing.T) {
	for _, name := range []string{
		"clear", "history", "export", "log", "fork",
	} {
		t.Run(name, func(t *testing.T) {
			h := &captureCommandHandler{}
			a := newCaptureAdapter(h)
			_, err := a.HandleCommand(context.Background(), name, []string{"other-chat"})
			require.Error(t, err)
		})
	}
}

func TestCommandAdapterModelRefreshesTools(t *testing.T) {
	model := llmapi.ModelEntry{Provider: "openai", Name: "supported"}
	target := llmapi.ModelEntry{Provider: "openai", Name: "unsupported"}
	a := newMaxTokensAdapter(t, model)
	svc := llmtest.New([]llmapi.ModelEntry{model, target})
	a.llmSvc = svc
	called := false
	a.modelToolsFn = func(got llmapi.Service, entry llmapi.ModelEntry) {
		called = true
		assert.Same(t, svc, got)
		assert.Equal(t, target, entry)
	}
	_, err := a.handleModel(t.Context(), []string{"openai/unsupported"})
	require.NoError(t, err)
	require.True(t, called)
	assert.Equal(t, target, a.agent.ModelEntry())
}

func TestCommandAdapterModelArgumentCompleters(t *testing.T) {
	svc := llmtest.New([]llmapi.ModelEntry{
		{Provider: "openai", Name: "gpt-5.5"},
		{Provider: "codex", Name: "gpt-5.5"},
		{Provider: "openai", Name: "gpt-4o"},
	})
	a := &commandAdapter{llmSvc: svc}
	ctx := context.Background()
	for _, name := range []string{"model", "compact"} {
		t.Run(name, func(t *testing.T) {
			it, err := a.Complete(ctx, name, nil)
			require.NoError(t, err)
			got, err := iterator.ToSlice(ctx, it)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"openai/gpt-5.5",
				"codex/gpt-5.5",
				"openai/gpt-4o",
			}, got)
		})
	}
}

// aliasResolvingService resolves the bare name "default" to a
// fully-qualified entry, mirroring how the host router exposes alias
// resolution through GetModel with an empty Provider.
type aliasResolvingService struct {
	*llmtest.Service
	target llmapi.ModelEntry
}

func (s *aliasResolvingService) GetModel(
	_ context.Context, model llmapi.ModelEntry,
) (llmapi.ModelEntry, error) {
	if model.Provider == "" && model.Name == "default" {
		return s.target, nil
	}
	return s.Service.GetModel(context.Background(), model)
}

func TestCommandAdapterModelResolvesAliasLabel(t *testing.T) {
	target := llmapi.ModelEntry{Provider: "openai", Name: "gpt-5.5"}
	svc := &aliasResolvingService{
		Service: llmtest.New([]llmapi.ModelEntry{target}),
		target:  target,
	}
	a := &commandAdapter{llmSvc: svc, currentModel: "default"}

	assert.Equal(t, "openai/gpt-5.5", a.resolvedModelLabel(context.Background()))
}

func TestFormatSkillMessageSkillToolHint(t *testing.T) {
	tests := []struct {
		name     string
		skill    skills.Skill
		wantHint bool
	}{
		{name: "instruction skill", skill: skills.Skill{Name: "perplexity-search"}, wantHint: true},
		{name: "agent skill", skill: skills.Skill{Name: "perplexity-search", Type: "agent"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg := formatSkillMessage(tc.skill, "pico go to line")

			assert.True(t, strings.HasPrefix(msg, "<command-message>perplexity-search</command-message>\n"+
				"<command-name>/perplexity-search</command-name>\npico go to line"), msg)
			if !tc.wantHint {
				assert.NotContains(t, msg, "<command-hint>", "a sub-agent has no skill tool to call for itself")
				return
			}
			// The hint must mention the skill tool by name so the model
			// knows what action to take.
			hintStart := strings.Index(msg, "<command-hint>")
			hintEnd := strings.Index(msg, "</command-hint>")
			require.GreaterOrEqual(t, hintStart, 0)
			require.Greater(t, hintEnd, hintStart)
			hint := msg[hintStart+len("<command-hint>") : hintEnd]
			assert.Contains(t, hint, "skill")
			assert.Contains(t, hint, `"perplexity-search"`)
		})
	}
}

func TestParseStoredCommandMessageRoundTripsWithHint(t *testing.T) {
	tests := []struct {
		name     string
		skill    skills.Skill
		args     string
		expected string
	}{
		{
			name:     "no args",
			skill:    skills.Skill{Name: "clear"},
			args:     "",
			expected: "/clear",
		},
		{
			name:     "single-line args",
			skill:    skills.Skill{Name: "perplexity-search"},
			args:     "pico go to line",
			expected: "/perplexity-search pico go to line",
		},
		{
			name:     "multi-line args",
			skill:    skills.Skill{Name: "issue-create"},
			args:     "line one\nline two",
			expected: "/issue-create\nline one\nline two",
		},
		{
			name:     "agent skill without args",
			skill:    skills.Skill{Name: "plan", Type: "agent"},
			expected: "/plan",
		},
		{
			name:     "agent skill with args",
			skill:    skills.Skill{Name: "sourcegraph-search", Type: "agent"},
			args:     "where is the output format defined?",
			expected: "/sourcegraph-search where is the output format defined?",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg := formatSkillMessage(tc.skill, tc.args)
			got, ok := llmconversation.CommandLine(msg)
			require.True(t, ok, "parse should succeed for %q", msg)
			assert.Equal(t, tc.expected, got)
		})
	}
}

func TestHandlerModelCompleter(t *testing.T) {
	svc := llmtest.New([]llmapi.ModelEntry{
		{Provider: "openai", Name: "gpt-5.5"},
		{Provider: "codex", Name: "gpt-5.5"},
		{Provider: "openai", Name: "gpt-4o"},
	})
	h := &aiEditorHandler{llmSvc: svc}
	ctx := context.Background()
	it, err := h.completeWithModelsIterator(ctx)
	require.NoError(t, err)
	got, err := iterator.ToSlice(ctx, it)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"openai/gpt-5.5",
		"codex/gpt-5.5",
		"openai/gpt-4o",
	}, got)
}

func TestCommandAdapterPolicy(t *testing.T) {
	ctx := t.Context()
	low := "def choose_effort(s):\n    return LOW\n"
	p, _, user := newTestPolicies(t, nil)
	writeFile(t, filepath.Join(user, "low.star"), low)
	writeFile(t, filepath.Join(user, "refuse.star"), "def allow_stop(s):\n    return False\n")
	store := newMemDialogueStore()
	require.NoError(t, store.Create(ctx, dialoguemanager.Dialogue{ID: "d"}))
	skillReg := skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil)
	ag := agent.NewAgent(llmtest.New(nil), agent.NewRegistry(), skillReg, store, agent.NoMemory(),
		agent.Config{SystemPrompt: "test"})
	a := &commandAdapter{agent: ag, dialogueID: "d", policies: p, skillRegistry: skillReg, store: store}

	for _, step := range []struct {
		args        []string
		wantText    string
		wantErr     string
		wantVersion int
		wantSource  string
	}{
		{args: nil, wantText: "The default turn policy is active."},
		{args: []string{"load", "low"}, wantText: "as turn policy v1 (hooks: choose_effort)", wantVersion: 1, wantSource: low},
		{args: []string{"load", "refuse"}, wantErr: "rule I3 fails", wantVersion: 1, wantSource: low},
		{args: []string{"load", "missing"}, wantErr: `no policy "missing"`, wantVersion: 1, wantSource: low},
		{args: []string{"off"}, wantText: "Turn policy v2: the default policy.", wantVersion: 2},
		{args: []string{"bogus"}, wantErr: policyUsage, wantVersion: 2},
		{args: []string{"load"}, wantErr: policyUsage, wantVersion: 2},
		{args: []string{"reflect", "../x"}, wantErr: `invalid policy name "../x"`, wantVersion: 2},
	} {
		t.Run(strings.Join(step.args, " "), func(t *testing.T) {
			res, err := a.HandleCommand(ctx, "policy", step.args)
			if step.wantErr != "" {
				require.ErrorContains(t, err, step.wantErr)
			} else {
				require.NoError(t, err)
				w := term.NewStringWriter(200, 10)
				for comp, ok := res.Display.Next(ctx); ok; comp, ok = res.Display.Next(ctx) {
					comp.Resize(200, comp.Height(200))
					comp.Draw(w)
				}
				require.NoError(t, w.Flush())
				assert.Contains(t, strings.Join(strings.Fields(w.String()), " "), step.wantText)
			}
			r, err := ag.ShowPolicy(ctx, "d")
			require.NoError(t, err)
			assert.Equal(t, step.wantVersion, r.Version)
			assert.Equal(t, step.wantSource, r.Source)
		})
	}

	complete := func(args ...string) []string {
		it, err := a.Complete(ctx, "policy", args)
		require.NoError(t, err)
		got, err := iterator.ToSlice(ctx, it)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, []string{"show", "load", "off", "reflect"}, complete(""))
	assert.Equal(t, []string{"low", "refuse"}, complete("load", ""))
	assert.Empty(t, complete("off", ""))
}

func TestCommandAdapterPolicyReflect(t *testing.T) {
	ctx := t.Context()
	p, ws, _ := newTestPolicies(t, &answeringPrompter{})
	store := newDiskDialogueStore(t)
	require.NoError(t, store.Create(ctx, dialoguemanager.Dialogue{
		ID: "earlier", WorkspaceURI: p.cwd.String(),
		Messages: []llmapi.Message{{Role: llmapi.RoleUser, Content: "Port the parser to the new API"}},
	}))
	source := "def output_action(o, s):\n    return TRIM if o.tokens > 8000 else KEEP\n"
	args, err := json.Marshal(map[string]string{"source": source})
	require.NoError(t, err)
	svc := llmtest.New(nil, llmtest.Response{ToolCalls: []llmapi.ToolCall{{
		ID: "a1", Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionCall{Name: "submit_policy", Arguments: string(args)},
	}}})
	a := &commandAdapter{llmSvc: svc, store: store, cwd: p.cwd, policies: p,
		agent: agent.NewAgent(svc, agent.NewRegistry(), skills.NewRegistry(nopFileSystem{}, dirURI(""), nil, nil),
			store, agent.NoMemory(), agent.Config{})}

	text, err := a.reflectPolicy(ctx, "workspace")
	require.NoError(t, err)
	assert.Contains(t, text, "/policy load workspace")

	written, err := os.ReadFile(filepath.Join(ws, ".rune/policies/workspace.star"))
	require.NoError(t, err)
	assert.Equal(t, source, string(written))
	reqs := svc.Requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, agent.PolicyModelAlias, reqs[0].Model.Name)
	assert.Contains(t, reqs[0].Request.Messages[1].Content, "- Port the parser to the new API")
	assert.Contains(t, reqs[0].Request.Messages[1].Content, "- earlier: 1 messages")

	f, err := p.find("workspace")
	require.NoError(t, err)
	ok, err := p.trust.Allow(ctx, p.cwd, f)
	require.NoError(t, err)
	assert.True(t, ok, "the reflected policy is trusted")
}
