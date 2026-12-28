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

package ideauthorizer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	blueauth "github.com/unstablebuild/blue/auth"
	"github.com/unstablebuild/rune-go-sdk/api/extensionapi"
	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/llm/llmtest"
	"unstable.build/rune/internal/text/texttest"
)

const testVerifiedPublisher = "D3F9E65DE72888CC03D45CF5064D4ABCFA6D9338"

const testRuneToken = "rune-token-secret-value"

const testMemoryDir = "/home/u/.rune/memory"

var testAuthorizerModel = llmapi.ModelEntry{Name: "authorizer"}

var testResolvedModel = llmapi.ModelEntry{Provider: "anthropic", Name: "claude-haiku-5-5", ContextWindow: 200000}

func verifiedExtension() Extension {
	ext := testRegularExtension(extensionapi.NewPermissions(extensionapi.PermissionExecute))
	ext.VerifiedPublisher = testVerifiedPublisher
	return ext
}

// agentCommand is script as the agent's shell tool starts it.
func agentCommand(script string) workspaceapi.Cmd {
	return workspaceapi.Cmd{
		Path: "bash",
		Args: []string{"-c", script},
		Dir:  "/ws",
		Env: []string{
			"RUNE_SOCKET=/tmp/rune.sock", "RUNE_TOKEN=" + testRuneToken, "RUNE_CERT=/tmp/rune.pem",
			"RUNE_INSTALLDIR=/opt/rune", "RUNE_PID=42",
		},
		Description: "the requester's own words",
	}
}

// mcpCredentialBlanks are the variables MCP launches and headersHelper
// runs blank.
var mcpCredentialBlanks = []string{"RUNE_CERT=", "RUNE_TOKEN=", "RUNE_SOCKET=", "IDE_CERT=", "IDE_TOKEN="}

type modelAuthorizerFixture struct {
	authorizer *Authorizer
	model      *ModelAuthorizer
	opener     *stubPromptOpener
	llm        *llmtest.Service
	host       *fakeHost
	storage    storageapi.Service
}

func newModelAuthorizerFixture(t *testing.T, responses ...llmtest.Response) *modelAuthorizerFixture {
	t.Helper()
	f := &modelAuthorizerFixture{
		opener:  &stubPromptOpener{decision: PermissionAllowOnce},
		llm:     llmtest.New(nil, responses...),
		host:    newFakeHost(),
		storage: storagestub.NewInMemoryService(),
	}
	f.llm.SetAlias(testAuthorizerModel.Name, testResolvedModel)
	a, err := NewAuthorizer(texttest.NopEditor(), f.opener, f.storage, syncScheduleNextTick,
		&capturingStatus{}, testTrustStore(t), f.host, testWorkspace,
		Config{AutoAuthorizeVerifiedPublisher: true, CommandLog: storagestub.NewInMemoryService()})
	require.NoError(t, err)
	f.authorizer = a
	f.model = NewModelAuthorizer(a, f.llm, testAuthorizerModel, testWorkspace, f.host, testMemoryDir)
	return f
}

func claimsContext(ext Extension) context.Context {
	return blueauth.ContextWithClaims(context.Background(), blueauth.UserClaims[Extension]{Extra: ext})
}

// fakeAsker leaves every command to somebody to decide, and stands for a
// user who declines the commands the judge does not allow.
type fakeAsker struct {
	undecided undecidedCommand
	judges    int
	prompts   int
	// judgement is the last judge's answer, and notJudged why the last
	// command had no judge.
	judgement judgement
	notJudged string
}

func newFakeAsker() *fakeAsker {
	return &fakeAsker{}
}

func (f *fakeAsker) decideCommand(
	_ context.Context, cmd workspaceapi.Cmd, perm extensionapi.Permission,
) (*undecidedCommand, error) {
	u := f.undecided
	u.perm = perm
	u.command = pluginPermissionCommandDetail{Path: cmd.Path, Args: cmd.Args, Dir: cmd.Dir}
	u.check = &commandCheck{}
	return &u, nil
}

func (f *fakeAsker) askCommand(ctx context.Context, u *undecidedCommand, judge func(context.Context) judgement) error {
	f.notJudged = u.notJudged
	if judge != nil {
		f.judges++
		f.judgement = judge(ctx)
		if f.judgement.run {
			return nil
		}
	}
	f.prompts++
	return blueauth.ErrForbidden
}

// newJudgeFixture returns a ModelAuthorizer that asks through a
// fakeAsker, and the model it judges with.
func newJudgeFixture(responses ...llmtest.Response) (*ModelAuthorizer, *fakeAsker, *llmtest.Service) {
	asker := newFakeAsker()
	llm := llmtest.New(nil, responses...)
	llm.SetAlias(testAuthorizerModel.Name, testResolvedModel)
	return NewModelAuthorizer(asker, llm, testAuthorizerModel, testWorkspace, newFakeHost(), testMemoryDir), asker, llm
}

func TestModelAuthorizerVerdicts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		responses []llmtest.Response
		setup     func(t *testing.T, m *ModelAuthorizer, llm *llmtest.Service)
		wantCalls int
		wantRun   bool
		// wantReason is why the model asks, as prompts get it.
		wantReason string
		// wantVerdict is in the judgement's description.
		wantVerdict string
	}{
		{
			name: "run",
			responses: []llmtest.Response{{Chunks: []string{"run"},
				Usage: llmapi.Usage{TokensSent: 312, TokensReceived: 1}}},
			wantCalls: 1, wantRun: true,
			wantVerdict: "anthropic/claude-haiku-5-5: run in ",
		},
		{
			name:      "run in other case and spacing",
			responses: []llmtest.Response{{Chunks: []string{" Run", "\n"}}},
			wantCalls: 1, wantRun: true,
		},
		{
			name:      "ask",
			responses: []llmtest.Response{{Chunks: []string{"ask"}, Usage: llmapi.Usage{TokensSent: 9}}},
			wantCalls: 1, wantVerdict: ": ask in ",
		},
		{
			name:       "ask with a reason",
			responses:  []llmtest.Response{{Chunks: []string{"Ask: It force-pushes", " to main."}}},
			wantCalls:  1,
			wantReason: "It force-pushes to main.",
		},
		{
			name:       "ask with a reason on its own lines",
			responses:  []llmtest.Response{{Chunks: []string{"ask\n\n— It deletes\nthe build cache.\x1b[0m"}}},
			wantCalls:  1,
			wantReason: "It deletes the build cache. [0m",
		},
		{
			name:       "ask with a long reason",
			responses:  []llmtest.Response{{Chunks: []string{"ask: " + strings.Repeat("a", maxModelReasonRunes+1)}}},
			wantCalls:  1,
			wantReason: strings.Repeat("a", maxModelReasonRunes) + "…",
		},
		{
			name:      "a word that starts with ask",
			responses: []llmtest.Response{{Chunks: []string{"asking the user"}}},
			wantCalls: 1, wantVerdict: ": failed: unexpected reply of 15 bytes",
		},
		{
			name:      "run with a period",
			responses: []llmtest.Response{{Chunks: []string{"run."}}},
			wantCalls: 1, wantRun: true,
		},
		{
			name:      "run that begins a sentence",
			responses: []llmtest.Response{{Chunks: []string{"run it only after a backup"}}},
			wantCalls: 1, wantVerdict: ": failed: unexpected reply of 26 bytes",
		},
		{
			name:      "ask that begins a sentence",
			responses: []llmtest.Response{{Chunks: []string{"ask the user first"}}},
			wantCalls: 1, wantVerdict: ": failed: unexpected reply of 18 bytes",
		},
		{
			name:      "completion error",
			responses: []llmtest.Response{{Err: errors.New("unauthorized")}},
			wantCalls: 1, wantVerdict: ": failed: unauthorized in ",
		},
		{
			name:      "stream error",
			responses: []llmtest.Response{{Chunks: []string{"run"}, StreamErr: errors.New("connection reset")}},
			wantCalls: 1,
		},
		{
			name:      "refusal",
			responses: []llmtest.Response{{FinishReason: llmapi.FinishReasonContentFilter}},
			wantCalls: 1,
		},
		{name: "empty reply", responses: []llmtest.Response{{}}, wantCalls: 1},
		{
			name:      "truncated",
			responses: []llmtest.Response{{Chunks: []string{"run"}, FinishReason: llmapi.FinishReasonLength}},
			wantCalls: 1,
		},
		{
			name:      "run followed by why",
			responses: []llmtest.Response{{Chunks: []string{"run\n\nIt only reads the tree."}}},
			wantCalls: 1, wantRun: true,
		},
		{
			name:      "unresolved alias",
			responses: []llmtest.Response{{Chunks: []string{"run"}}},
			setup: func(_ *testing.T, m *ModelAuthorizer, _ *llmtest.Service) {
				m.llm = llmtest.New([]llmapi.ModelEntry{testResolvedModel}, llmtest.Response{Chunks: []string{"run"}})
			},
		},
		{
			name:      "timeout",
			responses: []llmtest.Response{{Chunks: []string{"run"}}},
			setup: func(t *testing.T, m *ModelAuthorizer, llm *llmtest.Service) {
				release := make(chan struct{})
				t.Cleanup(func() { close(release) })
				llm.BeforeCompletion = func() { <-release }
				m.timeout = 20 * time.Millisecond
			},
			wantVerdict: "authorizer: failed: no reply in 20ms in 20ms",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m, asker, llm := newJudgeFixture(tt.responses...)
			if tt.setup != nil {
				tt.setup(t, m, llm)
			}

			err := m.AuthorizeCommand(context.Background(), agentCommand("git status --short"))
			if tt.wantRun {
				require.NoError(t, err)
				assert.Zero(t, asker.prompts)
			} else {
				require.ErrorIs(t, err, blueauth.ErrForbidden)
				assert.Equal(t, 1, asker.prompts, "every failure asks the user")
			}
			assert.Equal(t, 1, asker.judges)
			assert.Equal(t, tt.wantCalls, llm.CallCount())
			assert.Equal(t, tt.wantRun, asker.judgement.run)
			assert.Equal(t, tt.wantReason, asker.judgement.reason)
			assert.NotContains(t, asker.judgement.String(), "force-pushes", "Rune's log does not hold the reason")
			assert.Contains(t, asker.judgement.String(), tt.wantVerdict)
			if usage := tt.responses[0].Usage; usage.TokensSent > 0 {
				assert.Equal(t, usage, asker.judgement.usage, "what the call cost is reported")
				assert.Contains(t, asker.judgement.String(), fmt.Sprintf("%d tokens sent", usage.TokensSent))
			}
		})
	}
}

func TestModelAuthorizerJudgesOnlyAgentShellCommands(t *testing.T) {
	t.Parallel()

	withEnv := func(cmd workspaceapi.Cmd, env ...string) workspaceapi.Cmd {
		cmd.Env = append(append([]string(nil), cmd.Env...), env...)
		return cmd
	}
	tests := []struct {
		name      string
		undecided func(u *undecidedCommand)
		cmd       workspaceapi.Cmd
		wantJudge bool
		// wantReason is in why the model is not asked.
		wantReason string
	}{
		{name: "agent shell command", cmd: agentCommand("git status"), wantJudge: true},
		{name: "sh", cmd: workspaceapi.Cmd{Path: "/bin/sh", Args: []string{"-c", "ls"}}, wantJudge: true},
		{
			name:       "of a program that is no extension",
			undecided:  func(u *undecidedCommand) { u.ext.Plugin = true },
			cmd:        agentCommand("git status"),
			wantReason: "not from an extension",
		},
		{
			name: "not a shell script", cmd: workspaceapi.Cmd{Path: "git", Args: []string{"status"}, Dir: "/ws"},
			wantReason: "not a shell script",
		},
		{name: "not a shell", cmd: workspaceapi.Cmd{Path: "python3", Args: []string{"-c", "print(1)"}, Dir: "/ws"}},
		{name: "login shell", cmd: workspaceapi.Cmd{Path: "bash", Args: []string{"-lc", "git status"}, Dir: "/ws"}},
		{
			name: "script arguments",
			cmd:  workspaceapi.Cmd{Path: "bash", Args: []string{"-c", "git $0", "status"}, Dir: "/ws"},
		},
		{
			name: "mcp launch",
			cmd: workspaceapi.Cmd{
				Path: "sh", Args: []string{"-c", "npx -y @acme/mcp --token sk-secret"}, Dir: "/ws",
				Env: mcpCredentialBlanks, Description: `MCP server "acme" from your Rune config`,
			},
		},
		{
			name: "headersHelper",
			cmd: workspaceapi.Cmd{
				Path: "sh", Args: []string{"-c", "./get-token.sh"}, Dir: "/ws",
				Env: mcpCredentialBlanks, Description: "MCP headersHelper",
			},
		},
		{
			name: "hook",
			cmd: workspaceapi.Cmd{
				Path: "bash", Args: []string{"-c", "make lint"}, Dir: "/ws",
				Env: []string{"RUNE_HOOK_EVENT=PostToolUse", "RUNE_DIALOGUE_ID=abc", "RUNE_PROJECT_DIR=/ws"},
			},
		},
		{
			name: "extra variable", cmd: withEnv(agentCommand("git fetch"), "GIT_SSH_COMMAND=ssh -i /tmp/key"),
			wantReason: "sets variables the model is not shown",
		},
		{
			name: "script over 16 KiB", cmd: agentCommand("echo " + strings.Repeat("a", maxJudgedScript)),
			wantReason: "longer than 16 KiB",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m, asker, llm := newJudgeFixture(llmtest.Response{Chunks: []string{"run"}})
			if tt.undecided != nil {
				tt.undecided(&asker.undecided)
			}

			err := m.AuthorizeCommand(context.Background(), tt.cmd)
			if tt.wantJudge {
				require.NoError(t, err)
				assert.Equal(t, 1, asker.judges)
				assert.Equal(t, 1, llm.CallCount())
				assert.Empty(t, asker.notJudged)
				return
			}
			require.ErrorIs(t, err, blueauth.ErrForbidden)
			assert.Zero(t, asker.judges, "the model must not judge the command")
			assert.NotEmpty(t, asker.notJudged, "the log tells why the model was not asked")
			assert.Contains(t, asker.notJudged, tt.wantReason)
			assert.Zero(t, llm.CallCount())
			assert.Equal(t, 1, asker.prompts)
		})
	}
}

func TestModelAuthorizerAsksThroughAuthorizer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		reply       string
		decision    PermissionDecision
		wantErr     error
		wantPrompts int
	}{
		{name: "run starts the command without a prompt", reply: "run"},
		{
			name: "ask leaves it to the user", reply: "ask", decision: PermissionDenyOnce,
			wantErr: blueauth.ErrForbidden, wantPrompts: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newModelAuthorizerFixture(t, llmtest.Response{Chunks: []string{tt.reply}})
			f.opener.decision = tt.decision

			err := f.model.AuthorizeCommand(claimsContext(verifiedExtension()), agentCommand("git push"))
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantPrompts, f.opener.calls)
			assert.Equal(t, 1, f.llm.CallCount())
			assert.Empty(t, storedCommandDecisions(t, f.storage), "the model never saves a decision")
		})
	}
}

func TestModelAuthorizerDebugger(t *testing.T) {
	t.Parallel()

	extension := testRegularExtension(extensionapi.NewPermissions(extensionapi.PermissionDebugger))
	attach := workspaceapi.Cmd{Path: "debugger", Args: []string{
		"attach", "go", "42", "--process", "/opt/rune/bin/rune -G", "--set", "mode=local",
	}}
	tests := []struct {
		name        string
		ext         Extension
		cmd         workspaceapi.Cmd
		reply       string
		wantErr     error
		wantPrompts int
		wantCalls   int
	}{
		{name: "run allows it without a prompt", ext: extension, cmd: attach, reply: "run", wantCalls: 1},
		{
			name: "ask leaves it to the user", ext: extension, cmd: attach, reply: "ask: It pauses your editor.",
			wantErr: blueauth.ErrForbidden, wantPrompts: 1, wantCalls: 1,
		},
		{
			name: "over 16 KiB", ext: extension, reply: "run",
			cmd: workspaceapi.Cmd{Path: "debugger", Args: []string{
				"launch", "go", "--", "/ws/pkg", strings.Repeat("a", maxJudgedScript),
			}},
			wantErr: blueauth.ErrForbidden, wantPrompts: 1,
		},
		{
			name: "of a program that is no extension", ext: testPluginExtension(nil), cmd: attach, reply: "run",
			wantErr: blueauth.ErrForbidden, wantPrompts: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newModelAuthorizerFixture(t, llmtest.Response{Chunks: []string{tt.reply}})
			f.opener.decision = PermissionDenyOnce

			err := f.model.AuthorizeDebugger(claimsContext(tt.ext), tt.cmd)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantPrompts, f.opener.calls)
			require.Equal(t, tt.wantCalls, f.llm.CallCount())
			if tt.wantCalls == 0 {
				return
			}
			prompt := f.llm.Requests()[0].Request.Messages[0].Content
			assert.Contains(t, prompt,
				`"command": "debugger attach go 42 --process '/opt/rune/bin/rune -G' --set 'mode=local'"`)
			assert.Contains(t, prompt, debuggerNote)
			assert.NotContains(t, prompt, "unresolved")
			if tt.wantPrompts > 0 {
				assert.Contains(t, f.opener.messages[0], "It pauses your editor.")
			}
		})
	}
}

func TestModelAuthorizerSavedDecisionsComeFirst(t *testing.T) {
	t.Parallel()

	plugin := testPluginExtension(nil)
	plugin.VerifiedPublisher = testVerifiedPublisher
	tests := []struct {
		name        string
		ext         Extension
		setup       func(t *testing.T, f *modelAuthorizerFixture)
		cmd         workspaceapi.Cmd
		wantErr     error
		wantPrompts int
	}{
		{
			name: "saved never",
			setup: func(t *testing.T, f *modelAuthorizerFixture) {
				f.opener.decision, f.opener.picks = PermissionDenyAlways, []string{"git *"}
				require.ErrorIs(t, f.authorizer.AuthorizeCommand(claimsContext(verifiedExtension()),
					agentCommand("git push")), blueauth.ErrForbidden)
				require.NotEmpty(t, storedScopes(t, f.storage))
			},
			cmd:     agentCommand("git push"),
			wantErr: blueauth.ErrForbidden,
		},
		{
			name: "saved always",
			setup: func(t *testing.T, f *modelAuthorizerFixture) {
				f.opener.decision, f.opener.picks = PermissionAllowAlways, []string{"git *"}
				require.NoError(t, f.authorizer.AuthorizeCommand(claimsContext(verifiedExtension()),
					agentCommand("git push")))
				require.NotEmpty(t, storedScopes(t, f.storage))
			},
			cmd: agentCommand("git push --force"),
		},
		{
			name: "recent once",
			setup: func(t *testing.T, f *modelAuthorizerFixture) {
				require.NoError(t, f.authorizer.AuthorizeCommand(claimsContext(verifiedExtension()),
					agentCommand("git push")))
			},
			cmd: agentCommand("git push"),
		},
		{name: "plugin", ext: plugin, cmd: agentCommand("git status"), wantPrompts: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newModelAuthorizerFixture(t)
			if tt.setup != nil {
				tt.setup(t, f)
			}
			prompts := f.opener.calls
			f.opener.decision = PermissionAllowOnce
			ext := tt.ext
			if ext.ExtensionID == "" && !ext.Plugin {
				ext = verifiedExtension()
			}

			err := f.model.AuthorizeCommand(claimsContext(ext), tt.cmd)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantPrompts, f.opener.calls-prompts)
			assert.Zero(t, f.llm.CallCount(), "the model must not be asked")
		})
	}
}

func TestModelAuthorizerJudgesUnverifiedExtensions(t *testing.T) {
	t.Parallel()

	f := newModelAuthorizerFixture(t, llmtest.Response{Chunks: []string{"run"}})
	ext := testRegularExtension(extensionapi.NewPermissions(extensionapi.PermissionExecute))
	require.Empty(t, ext.VerifiedPublisher)
	require.NoError(t, f.model.AuthorizeCommand(claimsContext(ext), agentCommand("git status")))
	assert.Equal(t, 1, f.llm.CallCount())
	assert.Zero(t, f.opener.calls, "an agent built from source is judged like the signed one")
}

func TestModelAuthorizerJudgesChangedExecutables(t *testing.T) {
	t.Parallel()

	built := time.Date(2026, 12, 25, 9, 30, 0, 0, time.UTC)
	tests := []struct {
		name    string
		cmd     string
		reply   string
		wantErr error
		// wantPrompt is in the prompt the user gets, or "" for none.
		wantPrompt string
		// wantRenewal reports that the model is asked about the change alone.
		wantRenewal bool
	}{
		{name: "approved command, run", cmd: "git push", reply: "run", wantRenewal: true},
		{name: "approved command, ask", cmd: "git push", reply: "ask: git links to a new version.",
			wantRenewal: true, wantErr: blueauth.ErrForbidden,
			wantPrompt: "**The authorizer model asks you:** `git links to a new version.`\n\nRenew authorization?"},
		{name: "approved command, no verdict", cmd: "git push", reply: "maybe", wantRenewal: true,
			wantErr: blueauth.ErrForbidden, wantPrompt: "Renew authorization?"},
		{name: "command never approved, run", cmd: "git status && make", reply: "run"},
		{name: "command never approved, ask", cmd: "git status && make", reply: "ask: It runs make.",
			wantErr: blueauth.ErrForbidden, wantPrompt: "\n\n**The authorizer model asks you:** `It runs make.`"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newModelAuthorizerFixture(t, llmtest.Response{Chunks: []string{tt.reply}})
			ctx := claimsContext(verifiedExtension())
			f.opener.decision, f.opener.picks = PermissionAllowAlways, []string{"git *"}
			require.NoError(t, f.authorizer.AuthorizeCommand(ctx, agentCommand("git status")))
			approved := storedFingerprints(t, f.storage)
			f.host.write("/usr/bin/git", "rebuilt", 0o755, built)
			f.host.links = map[string]string{"/usr/bin/git": "../Cellar/git/2.55.0/bin/git"}
			f.opener.decision, f.opener.renewal = PermissionDenyOnce, PromptOptionNo
			f.opener.messages = nil

			err := f.model.AuthorizeCommand(ctx, agentCommand(tt.cmd))
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			if tt.wantPrompt == "" {
				assert.Empty(t, f.opener.messages)
			} else {
				require.Len(t, f.opener.messages, 1)
				assert.Contains(t, f.opener.messages[0], tt.wantPrompt)
				assert.Equal(t, strings.Contains(tt.reply, ": "),
					strings.Contains(f.opener.messages[0], "The authorizer model asks you"),
					"only a reason the model gave is shown")
			}
			assert.Equal(t, approved, storedFingerprints(t, f.storage), "the model never renews an approval")

			requests := f.llm.Requests()
			require.Len(t, requests, 1)
			prompt := requests[0].Request.Messages[0].Content
			assert.Equal(t, tt.wantRenewal, strings.Contains(prompt, "The user already approved this command"))
			assert.Contains(t, prompt, `"file": "/usr/bin/git"`)
			assert.Contains(t, prompt, `"git *"`)
			assert.Contains(t, prompt, `"links_to": "../Cellar/git/2.55.0/bin/git"`)
			assert.Contains(t, prompt, fmt.Sprintf(`"size": %d`, len("/usr/bin/git")), "the file the user approved")
			assert.Contains(t, prompt, fmt.Sprintf(`"size": %d`, len("rebuilt")), "the file now")
			assert.Contains(t, prompt, `"modified": "2026-12-25T09:30:00Z"`)
			assert.NotContains(t, prompt, testRuneToken)

			records := loggedCommands(t, f.authorizer.commands)
			assert.Contains(t, records[0].String(), "changed since approved: /usr/bin/git")
			assert.NotContains(t, records[0].logLine(), "/usr/bin/git", "Rune's log never holds the command")
		})
	}
}

func TestModelAuthorizerJudgesEachCommandOfAChangedExecutable(t *testing.T) {
	t.Parallel()

	f := newModelAuthorizerFixture(t,
		llmtest.Response{Chunks: []string{"run"}}, llmtest.Response{Chunks: []string{"run"}})
	ctx := claimsContext(verifiedExtension())
	f.opener.decision, f.opener.picks = PermissionAllowAlways, []string{"git *"}
	require.NoError(t, f.authorizer.AuthorizeCommand(ctx, agentCommand("git status")))
	f.host.write("/usr/bin/git", "rebuilt", 0o755, time.Now())
	prompts := f.opener.calls

	for _, script := range []string{"git push", "git push", "git fetch"} {
		require.NoError(t, f.model.AuthorizeCommand(ctx, agentCommand(script)))
	}
	assert.Equal(t, 2, f.llm.CallCount(), "an allow holds for the same command only")
	assert.Equal(t, prompts, f.opener.calls)
}

func TestModelAuthorizerRemembersAllowOnce(t *testing.T) {
	t.Parallel()

	f := newModelAuthorizerFixture(t,
		llmtest.Response{Chunks: []string{"run"}}, llmtest.Response{Chunks: []string{"run"}})
	ctx := claimsContext(verifiedExtension())
	for range 3 {
		require.NoError(t, f.model.AuthorizeCommand(ctx, agentCommand("go test ./...")))
	}
	assert.Equal(t, 1, f.llm.CallCount(), "an identical command is allowed again without the model")

	require.NoError(t, f.model.AuthorizeCommand(ctx, agentCommand("go vet ./...")))
	assert.Equal(t, 2, f.llm.CallCount())
	assert.Zero(t, f.opener.calls)
}

func TestModelAuthorizerCoalescesConcurrentJudgements(t *testing.T) {
	t.Parallel()

	f := newModelAuthorizerFixture(t, llmtest.Response{Chunks: []string{"run"}})
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	f.llm.BeforeCompletion = func() {
		once.Do(func() { close(entered) })
		<-release
	}
	ctx := claimsContext(verifiedExtension())

	const concurrency = 8
	errs := make(chan error, concurrency)
	for range concurrency {
		go func() { errs <- f.model.AuthorizeCommand(ctx, agentCommand("make lint")) }()
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the model was never asked")
	}
	// Give the other callers a moment to reach the pending judgement.
	time.Sleep(50 * time.Millisecond)
	close(release)

	for i := range concurrency {
		select {
		case err := <-errs:
			require.NoError(t, err, "AuthorizeCommand #%d", i)
		case <-time.After(5 * time.Second):
			t.Fatalf("AuthorizeCommand #%d did not return in time", i)
		}
	}
	assert.Equal(t, 1, f.llm.CallCount(), "identical concurrent commands share one model call")
	assert.Zero(t, f.opener.calls)

	records, idx, err := f.authorizer.commands.latest(context.Background(), commandLogSize)
	require.NoError(t, err)
	require.Len(t, records, concurrency, "every command is logged")
	sources := map[commandSource]int{}
	for _, r := range records {
		assert.True(t, r.Allowed)
		sources[r.Source]++
	}
	assert.Equal(t, 1, sources[commandSourceModel])
	assert.Equal(t, concurrency-1, sources[commandSourceShared]+sources[commandSourceRecent],
		"the others share the decision, or find it once it is made: %v", sources)
	assert.Equal(t, int64(1), idx.ModelCalls)
}

func TestModelAuthorizerLogsHowCommandsAreDecided(t *testing.T) {
	t.Parallel()

	f := newModelAuthorizerFixture(t,
		llmtest.Response{Chunks: []string{"run"}, Usage: llmapi.Usage{TokensSent: 300, TokensReceived: 1}},
		llmtest.Response{Chunks: []string{"ask: It pushes to the remote."},
			Usage: llmapi.Usage{TokensSent: 320, TokensReceived: 1}})
	ctx := claimsContext(verifiedExtension())

	require.NoError(t, f.model.AuthorizeCommand(ctx, agentCommand("go test ./...")))
	require.NoError(t, f.model.AuthorizeCommand(ctx, agentCommand("go test ./...")))
	f.opener.decision = PermissionDenyOnce
	require.ErrorIs(t, f.model.AuthorizeCommand(ctx, agentCommand("git push")), blueauth.ErrForbidden)
	f.opener.decision = PermissionAllowOnce
	require.NoError(t, f.model.AuthorizeCommand(ctx,
		workspaceapi.Cmd{Path: "git", Args: []string{"status"}, Dir: "/ws"}))
	f.opener.decision, f.opener.picks = PermissionAllowAlways, []string{"make *"}
	require.NoError(t, f.authorizer.AuthorizeCommand(ctx, agentCommand("make test")))
	require.NoError(t, f.model.AuthorizeCommand(ctx, agentCommand("make lint")))
	require.ErrorIs(t, f.model.AuthorizeCommand(claimsContext(testRegularExtension(nil)),
		agentCommand("ls")), blueauth.ErrForbidden)

	lines, err := runAuthorizerREPL(t, authorizerREPLHandler{authorizer: f.authorizer},
		authorizerREPLCommandLog)
	require.NoError(t, err)
	want := []string{
		"The latest 7 of 7 commands logged, newest first:",
		"refused as the extension did not declare that it runs commands — bash -c ls in /ws",
		"allowed by a saved decision — bash -c 'make lint' in /ws (sha256:",
		"allowed by you — bash -c 'make test' in /ws",
		"allowed by you, without the model: it is not a shell script — git status in /ws",
		`: "It pushes to the remote." — bash -c 'git push' in /ws`,
		"allowed by a recent decision — bash -c 'go test ./...' in /ws",
		"allowed by the model (anthropic/claude-haiku-5-5: run in ",
		"The authorizer model was asked 2 times: it allowed 1, left 1 to you and failed 0; " +
			"620 tokens sent, 2 received.",
	}
	require.Len(t, lines, len(want), "%q", lines)
	for i, line := range lines {
		assert.Contains(t, line, want[i])
		assert.NotContains(t, line, testRuneToken, "the log never shows the environment")
		assert.NotContains(t, line, "the requester's own words")
	}
}

func TestModelAuthorizerRequest(t *testing.T) {
	t.Parallel()

	f := newModelAuthorizerFixture(t, llmtest.Response{Chunks: []string{"run"}})
	f.host.setMissing("/usr/bin/gofmt", true)
	f.host.setMissing("/bin/gofmt", true)
	cmd := agentCommand("go build ./... && gofmt -l . > out.txt; cd sub")
	require.NoError(t, f.model.AuthorizeCommand(claimsContext(verifiedExtension()), cmd))

	requests := f.llm.Requests()
	require.Len(t, requests, 1)
	req := requests[0].Request
	assert.Equal(t, testResolvedModel, requests[0].Model)
	assert.Empty(t, req.ReasoningEffort, "the authorizer alias sets the effort")
	assert.Equal(t, judgeMaxOutputTokens, req.MaxOutputTokens)
	assert.Nil(t, req.ResponseFormat)
	require.Len(t, req.Messages, 1)
	msg := req.Messages[0]
	assert.Equal(t, llmapi.RoleUser, msg.Role)
	assert.Equal(t, len(msg.Content)/4+1, req.TokenCount)

	assert.NotContains(t, msg.Content, testRuneToken)
	assert.NotContains(t, msg.Content, cmd.Description)
	assert.NotContains(t, msg.Content, `\u0026`)
	assert.Contains(t, msg.Content, `"command": "go build ./... && gofmt -l . > out.txt; cd sub"`)
	assert.Contains(t, msg.Content, `"project": "/ws"`)
	assert.Contains(t, msg.Content, `"memory_directory": "`+testMemoryDir+`"`)
	assert.Contains(t, msg.Content, `"directory": "/ws"`)
	assert.Contains(t, msg.Content, `"name": "go",
      "file": "/usr/bin/go"`)
	assert.Contains(t, msg.Content, `"name": "gofmt",
      "file": ""`)
	assert.NotContains(t, msg.Content, `"name": "cd"`, "shell builtins are not programs")
	assert.NotContains(t, msg.Content, "unresolved")
	assert.NotContains(t, msg.Content, "changed", "nothing the command runs changed")
	assert.True(t, strings.HasPrefix(msg.Content,
		"A coding agent wants to run this shell command."))
	assert.True(t, strings.HasSuffix(msg.Content,
		"Reply with run alone, or with ask: followed by at most 20 words of plain text that tell the user "+
			"what to look at before they decide."))
}

func TestModelAuthorizerRequestUnresolved(t *testing.T) {
	t.Parallel()

	f := newModelAuthorizerFixture(t, llmtest.Response{Chunks: []string{"ask"}})
	require.NoError(t, f.model.AuthorizeCommand(claimsContext(verifiedExtension()),
		agentCommand(`eval "$(cat script)"`)))
	requests := f.llm.Requests()
	require.Len(t, requests, 1)
	assert.Contains(t, requests[0].Request.Messages[0].Content, `"unresolved": "`)
}

func readFileCall(id, args string) llmapi.ToolCall {
	return llmapi.ToolCall{ID: id, Type: llmapi.ToolTypeFunction,
		Function: llmapi.FunctionCall{Name: readFileTool, Arguments: args}}
}

func TestModelAuthorizerReadsTheScriptsItJudges(t *testing.T) {
	t.Parallel()

	f := newModelAuthorizerFixture(t,
		llmtest.Response{ToolCalls: []llmapi.ToolCall{readFileCall("c1", `{"path":"build.sh"}`)},
			Usage: llmapi.Usage{TokensSent: 300}},
		llmtest.Response{Chunks: []string{"run"}, Usage: llmapi.Usage{TokensSent: 340, TokensReceived: 1}})
	f.host.write("/ws/build.sh", "#!/bin/sh\ngo test ./...\n", 0o755, time.Now())

	require.NoError(t, f.model.AuthorizeCommand(claimsContext(verifiedExtension()), agentCommand("./build.sh")))
	assert.Zero(t, f.opener.calls, "the model allowed the script once it read it")
	requests := f.llm.Requests()
	require.Len(t, requests, 2)
	require.Len(t, requests[0].Request.Tools, 1)
	assert.Equal(t, readFileTool, requests[0].Request.Tools[0].Function.Name)
	answer := requests[1].Request.Messages
	require.Len(t, answer, 3, "the prompt, the model's call and the file")
	assert.Equal(t, llmapi.RoleAssistant, answer[1].Role)
	assert.Equal(t, llmapi.Message{Role: llmapi.RoleTool, ToolCallID: "c1",
		Content: "#!/bin/sh\ngo test ./...\n"}, answer[2])

	records, _, err := f.authorizer.commands.latest(context.Background(), 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Contains(t, records[0].String(), "run in ")
	assert.Contains(t, records[0].String(), ", 1 files read, 640 tokens sent, 1 received)")
}

func TestModelAuthorizerAsksWhenTheModelKeepsReading(t *testing.T) {
	t.Parallel()

	var responses []llmtest.Response
	for i := range judgeMaxTurns {
		responses = append(responses, llmtest.Response{
			ToolCalls: []llmapi.ToolCall{readFileCall(fmt.Sprint(i), `{"path":"a.txt"}`)}})
	}
	f := newModelAuthorizerFixture(t, responses...)
	f.opener.decision = PermissionDenyOnce
	require.ErrorIs(t, f.model.AuthorizeCommand(claimsContext(verifiedExtension()), agentCommand("cat a.txt")),
		blueauth.ErrForbidden)
	assert.Equal(t, 1, f.opener.calls)
	assert.Equal(t, judgeMaxTurns, f.llm.CallCount())
	records, _, err := f.authorizer.commands.latest(context.Background(), 1)
	require.NoError(t, err)
	assert.Contains(t, records[0].String(), fmt.Sprintf("failed: no verdict after %d replies", judgeMaxTurns))
}

func TestModelAuthorizerReadFile(t *testing.T) {
	t.Parallel()

	host := newFakeHost("/ws/missing.sh")
	host.write("/ws/run.sh", "make test\n", 0o755, time.Now())
	host.write("/ws/tool", "ELF\x00\x01", 0o755, time.Now())
	long := strings.Repeat("a", maxReadBytes) + "tail"
	host.write("/ws/long.txt", long, 0o644, time.Now())
	m := NewModelAuthorizer(newFakeAsker(), llmtest.New(nil), testAuthorizerModel, testWorkspace, host, testMemoryDir)
	for _, tt := range []struct {
		name, tool, args, want string
	}{
		{"relative to the command's directory", readFileTool, `{"path":"run.sh"}`, "make test\n"},
		{"absolute", readFileTool, `{"path":"/ws/run.sh"}`, "make test\n"},
		{"from an offset", readFileTool, `{"path":"run.sh","offset":5}`, "test\n"},
		{"past the end", readFileTool, `{"path":"run.sh","offset":99}`, "error: /ws/run.sh is shorter than offset 99"},
		{"truncated", readFileTool, `{"path":"long.txt"}`,
			strings.Repeat("a", maxReadBytes) + fmt.Sprintf("\n[truncated; read on from offset %d]", maxReadBytes)},
		{"read on", readFileTool, fmt.Sprintf(`{"path":"long.txt","offset":%d}`, maxReadBytes), "tail"},
		{"binary", readFileTool, `{"path":"tool"}`, "error: /ws/tool is not a text file"},
		{"missing", readFileTool, `{"path":"missing.sh"}`, "error: open /ws/missing.sh: file does not exist"},
		{"no path", readFileTool, `{}`, `error: expected {"path": "...", "offset": 0}`},
		{"other tool", "bash", `{}`, `error: unknown tool "bash"; the only tool is read_file`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := m.runTool(llmapi.ToolCall{Function: llmapi.FunctionCall{Name: tt.tool, Arguments: tt.args}}, "/ws")
			assert.Equal(t, tt.want, got)
		})
	}
}
