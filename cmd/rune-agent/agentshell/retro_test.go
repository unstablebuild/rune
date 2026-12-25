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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"

	"unstable.build/rune/cmd/rune-agent/agent"
	"unstable.build/rune/cmd/rune-agent/agent/skills"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguemanager"
)

// unlistableStore fails to list its dialogues, which fails a dream.
type unlistableStore struct{ emptyDialogueStore }

func (unlistableStore) List(context.Context) (iterator.Iterator[dialoguemanager.DialogueHeader], error) {
	return nil, errors.New("store down")
}

type openedRetrospective struct {
	brief, model string
}

func retroShell(t *testing.T, store dialoguemanager.Store, opened *[]openedRetrospective) *shell {
	t.Helper()
	fs := osFS{}
	cwd := dirURI(t.TempDir())
	return New(
		stubWindowManager{},
		&stopOnlyLLMService{},
		"test-model",
		store,
		agent.NewRegistry(),
		&agent.Cfg{},
		nil,
		skills.NewRegistry(fs, cwd, nil, nil),
		cwd,
		fs,
		storagestub.NewInMemoryService(),
		mockExec{},
		noopLSP{},
		nil,
		noopNotifications{},
		newMemoryWorkspaceDir(t),
		WithRetrospective(func(_ context.Context, brief, model string) error {
			*opened = append(*opened, openedRetrospective{brief, model})
			return nil
		}),
	).(*shell)
}

func runRetro(t *testing.T, sh *shell, args ...string) (int, error) {
	t.Helper()
	ctx := t.Context()
	it, err := sh.HandleCommand(ctx, repl.Command{Name: CommandName, Args: append([]string{"retro"}, args...)},
		noopProgressWriter{})
	require.NoError(t, err)
	rows := 0
	for {
		if _, ok := it.Next(ctx); !ok {
			break
		}
		rows++
	}
	return rows, it.Err()
}

func TestAgentShell_Retro(t *testing.T) {
	t.Parallel()

	t.Run("dreams, then opens the chat with the brief", func(t *testing.T) {
		t.Parallel()
		var opened []openedRetrospective
		rows, err := runRetro(t, retroShell(t, &emptyDialogueStore{}, &opened), "--model", "other-model")
		require.NoError(t, err)
		assert.Greater(t, rows, 1, "the dream's rows come before the chat opens")
		require.Len(t, opened, 1)
		assert.Contains(t, opened[0].brief, "# Retrospective, ")
		assert.Contains(t, opened[0].brief, "0 conversations since")
		assert.Equal(t, "other-model", opened[0].model)
	})

	t.Run("a failed dream opens no chat", func(t *testing.T) {
		t.Parallel()
		var opened []openedRetrospective
		_, err := runRetro(t, retroShell(t, unlistableStore{}, &opened))
		require.ErrorContains(t, err, "store down")
		assert.Empty(t, opened)
	})
}

func TestParseRetroArgs(t *testing.T) {
	t.Parallel()
	model, err := parseRetroArgs([]string{"--model", "openai/gpt-5"})
	require.NoError(t, err)
	assert.Equal(t, "openai/gpt-5", model)

	model, err = parseRetroArgs(nil)
	require.NoError(t, err)
	assert.Empty(t, model)

	_, err = parseRetroArgs([]string{"--dry-run"})
	require.ErrorContains(t, err, "unknown argument: --dry-run")
}
