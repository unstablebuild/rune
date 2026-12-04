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

package ide

import (
	"context"
	"sync"
	"time"

	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/extension"
)

// extensionStartup tells which extensions a workspace runs and whether
// they are starting, for the commands they register to be waited for
// rather than found unknown. A startup lasts from the opening of the
// workspace until its extensions finished their handshake, or failed to,
// and commandWait more if any did: an extension registers its commands
// after its handshake, and nothing tells when it is done. Installing
// extensions later starts the startup again. A nil startup is that of a
// workspace that runs no extensions.
type extensionStartup struct {
	builtin     map[string]Extension
	cfg         *extension.LiveConfig
	commandWait time.Duration

	mu sync.Mutex
	// starts is how many starts of extensions are under way.
	starts int
	// started is set once one of them started an extension.
	started bool
	// gen tells a start that ended since another began.
	gen uint64
	// over is closed once the startup ended.
	over chan struct{}
}

// newExtensionStartup returns the startup of a workspace whose
// extensions are yet to start: builtin and those cfg gives a path.
func newExtensionStartup(
	builtin map[string]Extension, cfg *extension.LiveConfig, commandWait time.Duration,
) *extensionStartup {
	return &extensionStartup{
		builtin: builtin, cfg: cfg, commandWait: commandWait,
		starts: 1, over: make(chan struct{}),
	}
}

// begin starts the startup again, for extensions about to start. Each
// begin must be followed by an end.
func (s *extensionStartup) begin() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	s.gen++
	select {
	case <-s.over:
		s.over = make(chan struct{})
		s.started = false
	default:
	}
}

// end ends a start of extensions, which started some or none. The
// startup ends commandWait after the last start that started some.
func (s *extensionStartup) end(started bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts--
	s.started = s.started || started
	if s.starts > 0 {
		return
	}
	if !s.started {
		close(s.over)
		return
	}
	gen, over := s.gen, s.over
	time.AfterFunc(s.commandWait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.gen == gen && s.over == over {
			close(over)
		}
	})
}

// starting reports whether the extensions of the workspace may yet
// register commands they did not.
func (s *extensionStartup) starting() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.over:
		return false
	default:
		return true
	}
}

// waitCommand waits until cmd is registered on o, the startup ends or ctx
// does, and reports whether cmd is registered.
func (s *extensionStartup) waitCommand(
	ctx context.Context, o *commandRegisterObserver, cmd string,
) bool {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if s != nil {
		s.mu.Lock()
		over := s.over
		s.mu.Unlock()
		go debug.CapturePanicReport(func() {
			select {
			case <-over:
				cancel()
			case <-ctx.Done():
			}
		})
	} else {
		cancel()
	}
	return o.Wait(ctx, cmd) == nil
}

// installed reports whether the workspace runs the extension id: whether
// it is built in or the config of the workspace gives it a path.
func (s *extensionStartup) installed(id string) bool {
	if s == nil {
		return false
	}
	if _, ok := s.builtin[id]; ok {
		return true
	}
	cfg := ideConfig{cfg: s.cfg.Config(), errors: map[string]error{}}
	p, ok := cfg.extensions()[id]
	if !ok {
		return false
	}
	path, _ := extensionRunArgs(p)
	return path != ""
}
