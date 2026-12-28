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

package agent

import (
	"context"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/cmd/rune-agent/agent/toolpolicy"
	"unstable.build/rune/cmd/rune-agent/hooks"
	"unstable.build/rune/internal/agentenv"
)

type contextKey int

const (
	parentToolCallIDKey contextKey = iota
	currentModelKey
	hooksRunnerKey
	workspaceURIKey
	dialogueIDKey
	prompterKey
	conversationKey
	toolPolicyKey
	environmentKey
	callOriginKey
	policyHostKey
	recallReporterKey
)

// WithParentToolCallID returns a context carrying the parent tool call ID.
func WithParentToolCallID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, parentToolCallIDKey, id)
}

// ParentToolCallID extracts the parent tool call ID from the context.
func ParentToolCallID(ctx context.Context) string {
	v, _ := ctx.Value(parentToolCallIDKey).(string)
	return v
}

// WithCurrentModel returns a context carrying the current model entry.
func WithCurrentModel(ctx context.Context, model llmapi.ModelEntry) context.Context {
	return context.WithValue(ctx, currentModelKey, model)
}

// CurrentModel extracts the current model entry from the context.
func CurrentModel(ctx context.Context) llmapi.ModelEntry {
	v, _ := ctx.Value(currentModelKey).(llmapi.ModelEntry)
	return v
}

// WithHooks returns a context carrying the agent's hook runner.
func WithHooks(ctx context.Context, r *hooks.Runner) context.Context {
	return context.WithValue(ctx, hooksRunnerKey, r)
}

// HooksFromContext extracts the hook runner from the context.
func HooksFromContext(ctx context.Context) *hooks.Runner {
	v, _ := ctx.Value(hooksRunnerKey).(*hooks.Runner)
	return v
}

// WithWorkspaceURI returns a context carrying the agent's workspace
// URI. The URI is intentionally not collapsed to a string so callers
// see that it may be non-local (e.g. ssh://) and is unsafe to feed
// straight into local filesystem APIs.
func WithWorkspaceURI(ctx context.Context, uri workspaceapi.URI) context.Context {
	return context.WithValue(ctx, workspaceURIKey, uri)
}

// WorkspaceURIFromContext extracts the workspace URI from the
// context. Returns the zero URI when none was attached.
func WorkspaceURIFromContext(ctx context.Context) workspaceapi.URI {
	v, _ := ctx.Value(workspaceURIKey).(workspaceapi.URI)
	return v
}

// WithDialogueID returns a context carrying the parent dialogue ID.
func WithDialogueID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, dialogueIDKey, id)
}

// DialogueIDFromContext extracts the dialogue ID from the context.
func DialogueIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(dialogueIDKey).(string)
	return v
}

// WithConversation carries the live conversation, including unpersisted messages.
// The messages and their nested content must be treated as read-only by callers.
func WithConversation(ctx context.Context, messages []llmapi.Message) context.Context {
	return context.WithValue(ctx, conversationKey, messages)
}

// Conversation returns the read-only conversation, or nil when none was attached.
func Conversation(ctx context.Context) []llmapi.Message {
	v, _ := ctx.Value(conversationKey).([]llmapi.Message)
	return v
}

// WithPrompter returns a context carrying the agent's prompter so that
// tools (e.g. bash) can block and ask the user a question while the
// agent loop is running. A nil prompter is allowed; tools should treat
// it as "no prompter available".
func WithPrompter(ctx context.Context, p Prompter) context.Context {
	return context.WithValue(ctx, prompterKey, p)
}

// PrompterFromContext extracts the prompter from the context. Returns
// nil when none was attached.
func PrompterFromContext(ctx context.Context) Prompter {
	v, _ := ctx.Value(prompterKey).(Prompter)
	return v
}

// WithToolPolicy returns a context carrying the tool policy of the agent
// whose tools run with it, which the sub-agents they spawn inherit.
func WithToolPolicy(ctx context.Context, p toolpolicy.Policy) context.Context {
	return context.WithValue(ctx, toolPolicyKey, p)
}

// ToolPolicyFromContext extracts the tool policy from the context. Returns
// the zero Policy, which allows everything, when none was attached.
func ToolPolicyFromContext(ctx context.Context) toolpolicy.Policy {
	v, _ := ctx.Value(toolPolicyKey).(toolpolicy.Policy)
	return v
}

// Environment is what the operations of one dialogue run in: its one
// workspace, the store of its documents, and the dialogue that owns the
// documents they produce and the processes they start.
type Environment struct {
	Workspace workspaceapi.URI
	Dialogue  string
	// Documents is nil when the dialogue keeps no documents.
	Documents agentenv.Store
	// Private keeps the dialogue's documents to itself.
	Private bool
	// Operations runs the agent's tools for a tool, such as a script, that
	// runs operations of its own. Nil outside the agent loop.
	Operations Operations
}

// Operations runs the tools an agent may call on behalf of one of its tool
// calls, through the same policy, context, hooks and documents as the
// model's own calls, so that a script calling read_file gets what the
// model would, and its results are documents of the dialogue too.
type Operations interface {
	// Invoke runs the tool name with arguments once, as a nested call of
	// the tool call ctx carries, and returns its result, whose Descriptor
	// names the document that keeps it, and whose Document holds its
	// typed rows. It fails for a tool the agent may not call, and for one
	// whose results only steer the conversation, such as compact.
	Invoke(ctx context.Context, name, arguments string) (ToolResult, error)
	// Available returns the definitions of the tools Invoke runs.
	Available() []llmapi.Tool
}

// WithEnvironment returns a context carrying the environment of the
// dialogue whose operation it runs.
func WithEnvironment(ctx context.Context, env Environment) context.Context {
	return context.WithValue(ctx, environmentKey, env)
}

// EnvironmentFromContext extracts the environment from the context. The
// zero Environment, with no documents, means none was attached.
func EnvironmentFromContext(ctx context.Context) Environment {
	v, _ := ctx.Value(environmentKey).(Environment)
	return v
}

// CallOriginFromContext returns the origin that the documents of the tool
// call ctx runs record, for a tool that stores a document of its own, such
// as a stream of a command's output, rather than returning one.
func CallOriginFromContext(ctx context.Context) agentenv.Origin {
	v, _ := ctx.Value(callOriginKey).(agentenv.Origin)
	return v
}

// PolicyHost is the agent loop's turn policy state, as the policy tools
// change it. Changes apply at the loop boundary after the current tool
// batch.
type PolicyHost interface {
	// Pin marks the tool call id so that compaction keeps its step.
	Pin(id string) error
	// Mark records the start of a subtask described by note.
	Mark(note string) error
	// Propose compiles and checks source and stages it as the next
	// version of the turn policy. Hooks source does not define keep their
	// current definition. It returns the staged version and the hooks it
	// defines; an error describes why source was rejected.
	Propose(source string) (version int, hooks []string, err error)
	// Show returns the active turn policy version and source. Version 0
	// is the default policy, which has no source.
	Show() (version int, source string)
}

// WithPolicyHost returns a context carrying the agent loop's policy host.
func WithPolicyHost(ctx context.Context, h PolicyHost) context.Context {
	return context.WithValue(ctx, policyHostKey, h)
}

// PolicyHostFromContext extracts the policy host from the context. Returns
// nil when none was attached.
func PolicyHostFromContext(ctx context.Context) PolicyHost {
	v, _ := ctx.Value(policyHostKey).(PolicyHost)
	return v
}
