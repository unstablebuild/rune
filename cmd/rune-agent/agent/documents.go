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
	"fmt"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/llmapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/agentenv"
)

// resultDocument returns the document that holds the tool result m: the
// one its last line names, which may be one another call stored, as the
// output of a command each poll of it names, or else the last one its
// call stored.
func resultDocument(docs agentenv.Store, dialogueID string, m llmapi.Message) (agentenv.Descriptor, bool) {
	if docs == nil {
		return agentenv.Descriptor{}, false
	}
	if id, ok := agentenv.ResultID(m.Content); ok {
		if d, err := docs.Get(dialogueID, id); err == nil {
			return d, true
		}
	}
	ds, err := docs.ByCall(dialogueID, m.ToolCallID)
	if err != nil || len(ds) == 0 {
		return agentenv.Descriptor{}, false
	}
	return ds[len(ds)-1], true
}

// imageMedia describes the image of a data URI without keeping it.
func imageMedia(uri string) agentenv.Media {
	mime := "image"
	if rest, ok := strings.CutPrefix(uri, "data:"); ok {
		if i := strings.IndexAny(rest, ";,"); i > 0 {
			mime = rest[:i]
		}
	}
	return agentenv.Media{MIME: mime, Bytes: int64(len(uri)), Hash: agentenv.HashOf([]byte(uri))}
}

// safeWorkspace names a workspace without the credentials its URI may
// carry.
func safeWorkspace(u workspaceapi.URI) string {
	if u.Scheme() == "" || u.Scheme() == "file" {
		return u.Path()
	}
	return u.Scheme() + "://" + u.Host() + u.Path()
}

// grantNote tells a sub-agent which documents it was given, ahead of its
// task.
func grantNote(granted []agentenv.Descriptor) string {
	var b strings.Builder
	b.WriteString("Documents shared with you by the agent that started you, which the document tools read:\n")
	for _, d := range granted {
		fmt.Fprintf(&b, "- %s\n", agentenv.Summary(d))
	}
	b.WriteString("\n")
	return b.String()
}

// LinkResults gives the dialogue env runs in copies of the documents of
// the dialogue child, a sub-agent's, that record changes it made to
// files, so that the changes of the dialogue cover them, as results of
// the call callID that ran the sub-agent. The copies are records: nothing
// is applied again. It returns the copies.
func LinkResults(env Environment, child, callID string) []agentenv.Descriptor {
	if env.Documents == nil || child == "" || child == env.Dialogue {
		return nil
	}
	docs, err := env.Documents.List(child)
	if err != nil {
		return nil
	}
	var ids []string
	for _, d := range docs {
		if d.Kind == agentenv.KindChangeset && d.Readable() == nil && !d.Private && d.Origin.Tool == "apply_patch" {
			ids = append(ids, d.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	linked, _ := env.Documents.Import(env.Dialogue, child, callID, ids)
	return linked
}
