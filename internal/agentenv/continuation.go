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

package agentenv

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const continuationPrefix = "c1."

// Continuation resumes a read or a search where an earlier page ended. It
// is bound to the operation, the documents and the query that made it, so
// that it cannot continue another one.
type Continuation struct {
	Op    string   `json:"o"`
	Docs  []string `json:"d"`
	Query string   `json:"q"`
	// Doc indexes Docs; Line and Byte are positions in it.
	Doc  int   `json:"i,omitempty"`
	Line int   `json:"l,omitempty"`
	Byte int64 `json:"b,omitempty"`
}

// Encode returns c as an opaque token.
func (c Continuation) Encode() string {
	b, _ := json.Marshal(c)
	return continuationPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// ErrContinuation is the error of a continuation that is malformed or
// belongs to another operation, document or query.
var ErrContinuation = errors.New("the continuation does not belong to this request; repeat the request without it")

// DecodeContinuation parses token and checks that it continues op over
// docs with query. A nil docs accepts the documents the token names.
func DecodeContinuation(token, op string, docs []string, query string) (Continuation, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(token), continuationPrefix)
	if !ok {
		return Continuation{}, ErrContinuation
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return Continuation{}, ErrContinuation
	}
	var c Continuation
	if err := json.Unmarshal(b, &c); err != nil {
		return Continuation{}, ErrContinuation
	}
	if c.Op != op || c.Query != query || (docs != nil && !slices.Equal(c.Docs, docs)) ||
		c.Doc < 0 || c.Doc > len(c.Docs) {
		return Continuation{}, ErrContinuation
	}
	return c, nil
}

// QueryKey hashes the parameters of a query, for Continuation.Query.
func QueryKey(parts ...any) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%v\x00", p)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
