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

package ansiart

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/ide/procattr"
)

// Timeout bounds how long [Scripts] lets a script run.
const Timeout = 5 * time.Second

// maxOutput bounds what [RunBash] keeps of what a script prints.
const maxOutput = 1 << 20

// maxStderr bounds what [RunBash] reports of what a script prints to
// stderr.
const maxStderr = 1 << 10

// Runner runs script and returns what it printed. It stops when ctx is
// done.
type Runner func(ctx context.Context, script string) ([]byte, error)

// Scripts runs the scripts whose art its components draw, each once
// however many components draw it, and keeps the art they printed. Its
// methods may be called from any goroutine.
type Scripts struct {
	run      Runner
	schedule func(func()) bool
	timeout  time.Duration

	mu sync.Mutex
	// arts holds the art of every script started, nil until it is
	// ready and when it failed.
	arts map[string][][]term.Cell
}

// NewScripts returns Scripts that run scripts with run, each for at most
// [Timeout], and call schedule, which may be nil, once the art of one is
// ready, so the components showing it are drawn again.
func NewScripts(run Runner, schedule func(func()) bool) *Scripts {
	return &Scripts{
		run:      run,
		schedule: schedule,
		timeout:  Timeout,
		arts:     make(map[string][][]term.Cell),
	}
}

// Component returns a component that draws the art script prints,
// centred in its area, on background. The art keeps the background
// colours script gives it, and takes the colour of background where it
// gives none. The first call for script starts it. Until it ends, and
// when it fails, the component draws background alone; a failure is
// logged.
func (s *Scripts) Component(script string, background term.Attributes) component.Floating {
	s.start(script)
	return &artComponent{scripts: s, script: script, background: background}
}

func (s *Scripts) start(script string) {
	s.mu.Lock()
	_, started := s.arts[script]
	if !started {
		s.arts[script] = nil
	}
	s.mu.Unlock()
	if started {
		return
	}
	go debug.CapturePanicReport(func() {
		art, err := s.render(script)
		if err != nil {
			log.Errorf("draw the ANSI art of a script: %v", err)
			return
		}
		s.mu.Lock()
		s.arts[script] = art
		s.mu.Unlock()
		if s.schedule != nil {
			s.schedule(func() {})
		}
	})
}

func (s *Scripts) render(script string) ([][]term.Cell, error) {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	out, err := s.run(ctx, script)
	if err != nil {
		return nil, err
	}
	art, err := Render(out)
	if err == nil && art == nil {
		err = errors.New("the script printed no art")
	}
	return art, err
}

func (s *Scripts) art(script string) [][]term.Cell {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.arts[script]
}

// RunBash is a [Runner] that runs script with bash -c on this machine,
// with no input. It fails when bash does not start or exits with an
// error, and then reports the start of what script printed to stderr. It
// also fails when script prints more than 1 MiB. When ctx is
// done, it kills script and the processes script started.
func RunBash(ctx context.Context, script string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "bash", "-c", script)
	cmd.SysProcAttr = procattr.HideConsole(procattr.NewGroup())
	cmd.Cancel = func() error { return procattr.KillGroup(cmd.Process) }
	// A process the script left running may hold its output open.
	cmd.WaitDelay = time.Second
	stdout := &limitedBuffer{limit: maxOutput}
	stderr := &limitedBuffer{limit: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
		if msg := bytes.TrimSpace(stderr.Bytes()); len(msg) > 0 {
			return nil, fmt.Errorf("bash: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("bash: %w", err)
	}
	if stdout.full {
		return nil, fmt.Errorf("bash: the script printed more than 1 MiB")
	}
	return stdout.Bytes(), nil
}

// limitedBuffer keeps the first limit bytes written to it, and drops the
// rest so the writer is never blocked. It has no ReadFrom, which io.Copy
// would call in place of Write.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
	full  bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.limit - b.buf.Len(); n > room {
		p, b.full = p[:max(0, room)], true
	}
	_, _ = b.buf.Write(p)
	return n, nil
}

func (b *limitedBuffer) Bytes() []byte {
	return b.buf.Bytes()
}
