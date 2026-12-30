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
	"os"
	"os/exec"
	"strconv"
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

// maxStderr bounds what [RunBash] reports of what a script prints to
// stderr.
const maxStderr = 1 << 10

// Runner runs script and returns what it printed. It stops when ctx is
// done.
type Runner func(ctx context.Context, script string) ([]byte, error)

// Scripts runs the scripts whose art its components draw and keeps the
// art they printed: a script runs once however many components draw it,
// and again only after Refresh. Its methods may be called from any
// goroutine.
type Scripts struct {
	run      Runner
	report   func(error)
	schedule func(func()) bool
	timeout  time.Duration

	mu   sync.Mutex
	runs map[string]*scriptRun
}

// scriptRun is the state of a script Scripts started.
type scriptRun struct {
	// art is what the script printed the last time it succeeded, nil
	// before then.
	art [][]term.Cell
	// err is why the last run failed, nil when it succeeded.
	err            error
	running, stale bool
}

// NewScripts returns Scripts that run scripts with run, each for at most
// [Timeout]. It calls report, which may be nil, with why a script failed,
// and schedule, which may be nil, once the art of a script is ready, so
// the components showing it are drawn again.
func NewScripts(run Runner, report func(error), schedule func(func()) bool) *Scripts {
	return &Scripts{
		run:      run,
		report:   report,
		schedule: schedule,
		timeout:  Timeout,
		runs:     make(map[string]*scriptRun),
	}
}

// Component returns a component that draws the art script prints,
// centred in its area, on background. The art keeps the background
// colours script gives it, and takes the colour of background where it
// gives none. The first call for script starts it, and so does the first
// call after Refresh. Until script first succeeds the component draws
// background alone; after that it draws the last art script printed.
func (s *Scripts) Component(script string, background term.Attributes) component.Floating {
	s.start(script)
	return &artComponent{scripts: s, script: script, background: background}
}

// Refresh makes the next call to Component for each script run it again.
// Components keep drawing the art the script printed before until the new
// run succeeds.
func (s *Scripts) Refresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		r.stale = true
	}
}

func (s *Scripts) start(script string) {
	s.mu.Lock()
	r, started := s.runs[script]
	if !started {
		r = new(scriptRun)
		s.runs[script] = r
	}
	if r.running || (started && !r.stale) {
		s.mu.Unlock()
		return
	}
	r.running, r.stale = true, false
	s.mu.Unlock()
	go debug.CapturePanicReport(func() {
		art, err := s.render(script)
		s.mu.Lock()
		r.running, r.err = false, err
		if err == nil {
			r.art = art
		}
		s.mu.Unlock()
		if err != nil {
			log.Errorf("draw the ANSI art of a script: %v", err)
			if s.report != nil {
				s.report(err)
			}
			return
		}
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

// Err returns why the last run of script failed, or nil when it
// succeeded, has not ended yet, or is to run again after Refresh.
func (s *Scripts) Err(script string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.runs[script]; ok && !r.stale {
		return r.err
	}
	return nil
}

func (s *Scripts) art(script string) [][]term.Cell {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.runs[script]; ok {
		return r.art
	}
	return nil
}

// RunBash is a [Runner] that runs script with bash -c on this machine,
// with no input. It fails when bash does not start or exits with an
// error, and then reports the start of what script printed to stderr. It
// also fails when script prints more than [MaxOutput] bytes. When ctx is
// done, it kills script and the processes script started. Its stdout is a
// pipe, but its environment is that of a terminal of [MaxSize] cells on
// each side, as the output is drawn by a terminal emulator.
func RunBash(ctx context.Context, script string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "bash", "-c", script)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor",
		"COLUMNS="+strconv.Itoa(MaxSize), "LINES="+strconv.Itoa(MaxSize))
	cmd.SysProcAttr = procattr.HideConsole(procattr.NewGroup())
	cmd.Cancel = func() error { return procattr.KillGroup(cmd.Process) }
	// A process the script left running may hold its output open.
	cmd.WaitDelay = time.Second
	stdout := &limitedBuffer{limit: MaxOutput}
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
		return nil, fmt.Errorf("bash: the script printed more than %d KiB", MaxOutput>>10)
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
