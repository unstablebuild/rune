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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/cmd/rune-agent/agent"
)

const policyTrustPartition = "policy-trust"

const distrustPolicyOpt = "  Don't use  "

// policyTrust asks the user before a chat starts with a turn policy a
// workspace ships. A policy adds guidance to the agent's instructions and
// decides what survives compaction, so a cloned repository would otherwise
// steer the agent. Trust holds for the exact bytes of the file.
type policyTrust struct {
	storage  storageapi.Service
	prompter browserapi.Prompter

	mu sync.Mutex
	// session maps a policy file to the hash trusted until Rune exits.
	session map[string]string
}

func newPolicyTrust(storage storageapi.Service, prompter browserapi.Prompter) *policyTrust {
	return &policyTrust{
		storage:  storageapi.WithPartition(storage, policyTrustPartition),
		prompter: prompter,
		session:  make(map[string]string),
	}
}

type policyTrustDoc struct {
	Hash string
}

// Allow reports whether a chat of the workspace at root may use f. Policy
// files outside the workspace are always allowed. Workspace files need the
// user's trust, asked once per content: any change asks again. Without a
// prompter, untrusted files are not allowed.
func (t *policyTrust) Allow(ctx context.Context, root workspaceapi.URI, f policyFile) (bool, error) {
	if !f.workspace {
		return true, nil
	}
	id, hash := policyTrustID(root, f.path), policyTrustHash(f.source)

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.session[id] == hash {
		return true, nil
	}
	var doc policyTrustDoc
	if err := t.storage.Get(ctx, id, &doc); err == nil && doc.Hash == hash {
		return true, nil
	} else if err != nil && !errors.Is(err, storageapi.ErrNotFound) {
		slog.Warn("policy: read trust", "path", f.path, "error", err)
	}
	if t.prompter == nil {
		return false, nil
	}

	answer, err := t.ask(ctx, f)
	if err != nil {
		return false, err
	}
	switch answer {
	case trustOpt:
		t.session[id] = hash
		if err := t.storage.Set(ctx, id, policyTrustDoc{Hash: hash}); err != nil {
			slog.Warn("policy: save trust", "path", f.path, "error", err)
		}
		return true, nil
	case trustOnceOpt:
		t.session[id] = hash
		return true, nil
	default:
		return false, nil
	}
}

// Trust records the user's trust in f without asking, for a policy Rune
// wrote at the user's request.
func (t *policyTrust) Trust(ctx context.Context, root workspaceapi.URI, f policyFile) error {
	id, hash := policyTrustID(root, f.path), policyTrustHash(f.source)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.session[id] = hash
	return t.storage.Set(ctx, id, policyTrustDoc{Hash: hash})
}

func (t *policyTrust) ask(ctx context.Context, f policyFile) (string, error) {
	options := []string{trustOpt, trustOnceOpt, distrustPolicyOpt}
	ch := make(chan string, 1)
	answer := func(option string) {
		select {
		case ch <- option:
		default:
		}
	}
	_, err := t.prompter.Prompt(browserapi.PromptConfig{
		Message:  policyTrustMessage(f),
		Options:  options,
		Bindings: []term.KeyComb{{Ch: 't'}, {Ch: 'o'}, {Ch: 'n'}},
	}, handler.FuncPromptHandler(
		func(idx int, _ string) { answer(options[idx]) },
		func() error {
			answer("")
			return nil
		}))
	if err != nil {
		return "", fmt.Errorf("ask to trust turn policy %q: %w", f.path, err)
	}
	select {
	case a := <-ch:
		return a, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func policyTrustMessage(f policyFile) string {
	fence := "```"
	for strings.Contains(f.source, fence) {
		fence += "`"
	}
	return fmt.Sprintf("This workspace asks Rune Agent to start its chats with the turn policy %s:\n\n"+
		"%spython\n%s\n%s\n\n"+
		"A turn policy adds guidance to the agent's instructions and decides when the chat is "+
		"compacted, what survives compaction, how tool outputs are shortened, the reasoning "+
		"effort and whether the agent may stop. Only trust policies you recognize. Rune asks "+
		"again if the file changes.",
		agent.CodeSpan(f.path), fence, strings.TrimRight(f.source, "\n"), fence)
}

// policyTrustID identifies the policy file at path of the workspace at
// root.
func policyTrustID(root workspaceapi.URI, path string) string {
	sum := sha256.Sum256([]byte(root.String() + "\x00" + path))
	return hex.EncodeToString(sum[:])
}

func policyTrustHash(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
}
