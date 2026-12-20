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

// Package hostcli runs the command line tools of code hosts, such as gh
// and glab, which hold the user's credentials, and reads what they
// answer.
package hostcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"

	"github.com/sourcegraph/go-diff/diff"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/handler/diffview"
)

// Runner runs the command line tool name of a code host with args,
// feeding it stdin when set, and returns what it printed. A tool that
// fails returns a *ToolError.
type Runner func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error)

// ExecRunner returns a Runner that runs tools through exec in dir. The
// tools never prompt: one that needs an answer fails instead.
func ExecRunner(exec workspaceapi.Executor, dir string) Runner {
	return func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
		if _, err := exec.LookPath(ctx, name, dir); errors.Is(err, fs.ErrNotExist) {
			return nil, &ToolError{Name: name, Missing: true, Err: err}
		}
		var stdout, stderr bytes.Buffer
		ch := make(chan error, 1)
		cmd := workspaceapi.Cmd{
			Path: name, Dir: dir, Args: args,
			Env:    []string{"GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1", "GLAB_NO_PROMPT=1"},
			Stdout: &stdout, Stderr: &stderr,
			Watcher: workspaceapi.ChanProcessWatcher(ch),
		}
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		if _, err := exec.Start(ctx, cmd); err != nil {
			return nil, &ToolError{Name: name, Missing: missing(err), Err: err}
		}
		if err := <-ch; err != nil {
			return nil, &ToolError{Name: name, Stdout: stdout.String(), Stderr: stderr.String(), Err: err}
		}
		return stdout.Bytes(), nil
	}
}

func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) ||
		strings.Contains(err.Error(), "executable file not found")
}

// ToolError is a command line tool of a code host that failed.
type ToolError struct {
	Name string
	// Missing means the tool isn't installed.
	Missing        bool
	Stdout, Stderr string
	Err            error
}

func (e *ToolError) Error() string {
	if msg := e.Message(); msg != "" {
		return msg
	}
	return fmt.Sprintf("%s: %v", e.Name, e.Err)
}

func (e *ToolError) Unwrap() error {
	return e.Err
}

// Message is what the tool said went wrong: the message of the error
// the API of the host answered with, else what the tool printed on
// standard error.
func (e *ToolError) Message() string {
	if msg := apiMessage(e.Stdout); msg != "" {
		return msg
	}
	return strings.Join(strings.Fields(e.Stderr), " ")
}

// Unauthenticated reports whether the tool failed for not being signed
// in to the host.
func (e *ToolError) Unauthenticated() bool {
	return strings.Contains(e.Stderr, e.Name+" auth login") ||
		strings.Contains(e.Stderr, "HTTP 401") || strings.Contains(e.Stderr, "401 Unauthorized")
}

// apiMessage is the message of the JSON error body, as GitHub and GitLab
// answer with: empty when body is none.
func apiMessage(body string) string {
	var v struct {
		Message any    `json:"message"`
		Error   string `json:"error"`
		Errors  []any  `json:"errors"`
	}
	if json.Unmarshal([]byte(body), &v) != nil {
		return ""
	}
	var parts []string
	if m := jsonText(v.Message); m != "" {
		parts = append(parts, m)
	} else if v.Error != "" {
		parts = append(parts, v.Error)
	}
	for _, e := range v.Errors {
		if m := jsonText(e); m != "" {
			parts = append(parts, m)
		}
	}
	return strings.Join(parts, ": ")
}

// jsonText is v as text: a string as is, the message of an object that
// has one, and anything else as JSON.
func jsonText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case map[string]any:
		if m, ok := v["message"].(string); ok {
			return m
		}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// DecodeAll decodes the JSON arrays of a paginated answer, which the
// tools print one after the other.
func DecodeAll[T any](out []byte) ([]T, error) {
	var ret []T
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var page []T
		if err := dec.Decode(&page); err != nil {
			return nil, err
		}
		ret = append(ret, page...)
	}
	return ret, nil
}

// SameCommit reports whether a and b name one commit, either possibly
// abbreviated.
func SameCommit(a, b string) bool {
	return a != "" && b != "" && (strings.HasPrefix(a, b) || strings.HasPrefix(b, a))
}

// Split splits the comments of rev into those inline says go on their
// lines, and the body of the review: the summary and the rest. File
// comments and outdated comments always go in the body.
func Split(rev diffview.Review, inline func(diffview.Comment) bool) ([]diffview.Comment, string) {
	var on, off []diffview.Comment
	for _, c := range rev.Comments {
		if !c.File && !c.Outdated && inline(c) {
			on = append(on, c)
		} else {
			off = append(off, c)
		}
	}
	body := diffview.Review{Summary: rev.Summary, Comments: off}.Markdown("")
	return on, strings.TrimSpace(body)
}

// DiffIndex is which lines the diff of a pull request shows, as its host
// lists the patches of its files: hosts take comments only on those.
type DiffIndex struct {
	files map[string]*Patch
}

// Patch is the diff of a file as a code host shows it.
type Patch struct {
	// OldPath and NewPath name the file on the sides of the diff; one is
	// empty for a file only the other side has.
	OldPath, NewPath string
	hunks            [][]Line
}

// Line is a line of a Patch. Old and New number it on both sides from
// one, as GitLab does: a line one side lacks takes, on that side, the
// number of the next line there.
type Line struct {
	// Kind is ' ' for a line both sides hold, '-' for a removed line and
	// '+' for an added one.
	Kind     byte
	Old, New int
}

// Add indexes the patch of the file key names, the hunks of a unified
// diff of oldPath to newPath without the headers of the file. A patch
// that doesn't parse shows no line.
func (d *DiffIndex) Add(key, oldPath, newPath, patch string) {
	if d.files == nil {
		d.files = map[string]*Patch{}
	}
	p := &Patch{OldPath: oldPath, NewPath: newPath}
	d.files[key] = p
	hunks, err := diff.ParseHunks([]byte(patch))
	if err != nil {
		return
	}
	for _, h := range hunks {
		old, cur := int(h.OrigStartLine), int(h.NewStartLine)
		var lines []Line
		for _, l := range strings.Split(string(h.Body), "\n") {
			if l == "" {
				continue
			}
			switch l[0] {
			case ' ':
				lines = append(lines, Line{Kind: ' ', Old: old, New: cur})
				old++
				cur++
			case '-':
				lines = append(lines, Line{Kind: '-', Old: old, New: cur})
				old++
			case '+':
				lines = append(lines, Line{Kind: '+', Old: old, New: cur})
				cur++
			}
		}
		p.hunks = append(p.hunks, lines)
	}
}

// File returns the patch of the file path names, nil when the diff
// doesn't change it.
func (d *DiffIndex) File(path string) *Patch {
	return d.files[path]
}

// Lines returns the first and the last line of a in the diff, false
// unless the diff shows both in one hunk. A comment on a file has no
// lines.
func (d *DiffIndex) Lines(a diffview.Anchor) (start, end Line, ok bool) {
	p := d.files[a.Path]
	if p == nil || a.File {
		return Line{}, Line{}, false
	}
	hs, start, ok := p.find(a.Start)
	if !ok {
		return Line{}, Line{}, false
	}
	he, end, ok := p.find(a.End)
	return start, end, ok && hs == he
}

// find returns the hunk and the line of p that pos, zero-based, names.
func (p *Patch) find(pos diffview.Position) (int, Line, bool) {
	n := pos.Line + 1
	for i, h := range p.hunks {
		for _, l := range h {
			if pos.Side == diffview.SideOld && l.Kind != '+' && l.Old == n ||
				pos.Side != diffview.SideOld && l.Kind != '-' && l.New == n {
				return i, l, true
			}
		}
	}
	return 0, Line{}, false
}
