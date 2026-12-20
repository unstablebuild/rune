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

// Package hostclitest scripts the command line tools of code hosts, and
// fakes the repository their reviews are of, for tests.
package hostclitest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"

	"unstable.build/rune/internal/ide/vctrl"
	"unstable.build/rune/internal/ide/vctrl/hostcli"
)

// Answer is what a Script answers a command line starting with Line.
type Answer struct {
	// Line starts the command lines answered, as "gh api --hostname
	// github.com repos/".
	Line string
	// Out is printed on standard output, and Stderr on standard error.
	Out, Stderr string
	// Exit, when not zero, fails the tool with that exit status.
	Exit int
	// Missing fails the tool as not installed.
	Missing bool
	// Err, when set, is the error the tool fails with.
	Err error
	// Do, when set, runs with the arguments before the answer is given,
	// as to clone a repository; an error it returns fails the tool.
	Do func(args []string) error
}

// Call is a command line a Script ran.
type Call struct {
	Line  string
	Stdin string
}

// Script answers the command lines of code host tools from its answers,
// the first whose Line starts the command line winning. A command line
// no answer starts fails the test.
type Script struct {
	t testing.TB

	mu      sync.Mutex
	answers []Answer
	calls   []Call
}

// New returns a Script of answers.
func New(t testing.TB, answers ...Answer) *Script {
	return &Script{t: t, answers: answers}
}

// Add adds answers, which take precedence over those the script has.
func (s *Script) Add(answers ...Answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers = append(append([]Answer(nil), answers...), s.answers...)
}

// Run satisfies hostcli.Runner.
func (s *Script) Run(_ context.Context, name string, args []string, stdin []byte) ([]byte, error) {
	line := name + " " + strings.Join(args, " ")
	s.mu.Lock()
	s.calls = append(s.calls, Call{Line: line, Stdin: string(stdin)})
	var a *Answer
	for i := range s.answers {
		if strings.HasPrefix(line, s.answers[i].Line) {
			a = &s.answers[i]
			break
		}
	}
	s.mu.Unlock()
	if a == nil {
		s.t.Errorf("hostclitest: unscripted command %s", line)
		return nil, &hostcli.ToolError{Name: name, Err: fmt.Errorf("unscripted command %s", line)}
	}
	if a.Do != nil {
		if err := a.Do(args); err != nil {
			return nil, &hostcli.ToolError{Name: name, Stderr: err.Error(), Err: err}
		}
	}
	switch {
	case a.Err != nil:
		return nil, a.Err
	case a.Missing:
		return nil, &hostcli.ToolError{Name: name, Missing: true, Err: fmt.Errorf("%s: not found", name)}
	case a.Exit != 0:
		return nil, &hostcli.ToolError{
			Name: name, Stdout: a.Out, Stderr: a.Stderr, Err: fmt.Errorf("exit status %d", a.Exit),
		}
	}
	return []byte(a.Out), nil
}

// Lines returns the command lines run, in order.
func (s *Script) Lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ret := []string{}
	for _, c := range s.calls {
		ret = append(ret, c.Line)
	}
	return ret
}

// Calls returns the command lines run, in order, with their input.
func (s *Script) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

// Revs is a repository at Head on the branch Ref, which ParseRange
// reads from Ranges. Methods it doesn't fake panic.
type Revs struct {
	vctrl.Revisions

	mu   sync.Mutex
	Ref  string
	Head string
	// Dirty are the changes of the working tree.
	Dirty []vctrl.FileChange
	// Bases are the merge bases of "a b".
	Bases  map[string]string
	Remote string
	Ranges map[string]vctrl.Range
}

// ShortRef satisfies vctrl.Revisions.
func (r *Revs) ShortRef(context.Context, workspaceapi.URI) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Ref, nil
}

// RemoteURL satisfies vctrl.Revisions.
func (r *Revs) RemoteURL(context.Context, workspaceapi.URI, string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Remote, nil
}

// RepoRoot satisfies vctrl.Revisions.
func (r *Revs) RepoRoot(context.Context) (string, error) {
	return "/repo", nil
}

// ParseRange satisfies vctrl.Revisions.
func (r *Revs) ParseRange(_ context.Context, spec string) (vctrl.Range, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if spec == "" {
		return vctrl.Range{Base: r.Head, BaseName: "HEAD"}, nil
	}
	if rng, ok := r.Ranges[spec]; ok {
		return rng, nil
	}
	return vctrl.Range{}, fmt.Errorf("bad range %q", spec)
}

// SetRange makes ParseRange read spec as rng.
func (r *Revs) SetRange(spec string, rng vctrl.Range) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Ranges[spec] = rng
}

// ChangedFiles satisfies vctrl.Revisions.
func (r *Revs) ChangedFiles(_ context.Context, rng vctrl.Range) ([]vctrl.FileChange, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rng.WorkingTree() && rng.BaseName == "HEAD" {
		return r.Dirty, nil
	}
	return []vctrl.FileChange{{OldPath: "a.go", NewPath: "a.go"}}, nil
}

// MergeBase satisfies vctrl.Revisions.
func (r *Revs) MergeBase(_ context.Context, a, b string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if mb, ok := r.Bases[a+" "+b]; ok {
		return mb, nil
	}
	return "", fmt.Errorf("no merge base of %s and %s", a, b)
}
