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
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// MaxDiagnostics bounds the diagnostics a scanner keeps of one output.
const MaxDiagnostics = 500

var (
	// path:line[:column]: message, as compilers, vet, linters and Go
	// tests print them, indented or not.
	colonDiagnostic = regexp.MustCompile(`^\s*((?:[A-Za-z]:)?[^\s:()"']+\.[A-Za-z0-9]+):(\d+)(?::(\d+))?:\s*(.+)$`)
	// path(line,column): message, as TypeScript and MSBuild print them.
	parenDiagnostic = regexp.MustCompile(`^\s*([^\s:()"']+\.[A-Za-z0-9]+)\((\d+),(\d+)\):\s*(.+)$`)
	// --> path:line:column, under the message, as Rust prints them.
	arrowLocation = regexp.MustCompile(`^\s*--> ([^\s:]+\.[A-Za-z0-9]+):(\d+):(\d+)\s*$`)
	severityWord  = regexp.MustCompile(`(?i)^(fatal error|error|warning|note|info|hint)(\[[^\]]*\])?\s*:?\s*`)
)

// DiagnosticScanner reads the diagnostics compilers, linters and tests
// print, such as "a.go:12:5: undefined: x", from output written to it.
// The output stays as it is; the diagnostics are rows read from it, which
// know the line they came from. It is safe for concurrent use.
type DiagnosticScanner struct {
	mu      sync.Mutex
	pending []byte
	line    int
	prev    string
	found   []Diagnostic
}

// Write implements io.Writer. It never fails.
func (s *DiagnosticScanner) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = append(s.pending, p...)
	for {
		i := bytes.IndexByte(s.pending, '\n')
		if i < 0 {
			break
		}
		s.scan(string(s.pending[:i]))
		s.pending = s.pending[i+1:]
	}
	return len(p), nil
}

// Diagnostics returns what the output written so far reports, the line
// being written included.
func (s *DiagnosticScanner) Diagnostics() []Diagnostic {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]Diagnostic(nil), s.found...)
	if len(s.pending) > 0 && len(out) < MaxDiagnostics {
		if d, ok := parseDiagnostic(string(s.pending), s.prev); ok {
			d.DocLine = s.line + 1
			out = append(out, d)
		}
	}
	return out
}

func (s *DiagnosticScanner) scan(line string) {
	s.line++
	line = strings.TrimSuffix(line, "\r")
	if len(s.found) < MaxDiagnostics {
		if d, ok := parseDiagnostic(line, s.prev); ok {
			d.DocLine = s.line
			s.found = append(s.found, d)
		}
	}
	if strings.TrimSpace(line) != "" {
		s.prev = line
	}
}

// ParseDiagnostics returns the diagnostics text reports.
func ParseDiagnostics(text string) []Diagnostic {
	var s DiagnosticScanner
	_, _ = s.Write([]byte(text))
	return s.Diagnostics()
}

// parseDiagnostic reads a diagnostic from line, prev being the line before
// it, which holds the message of a location on a line of its own.
func parseDiagnostic(line, prev string) (Diagnostic, bool) {
	if m := arrowLocation.FindStringSubmatch(line); m != nil {
		sev := severityWord.FindStringSubmatch(strings.TrimSpace(prev))
		if sev == nil {
			return Diagnostic{}, false
		}
		d := diagnosticAt(m[1], m[2], m[3])
		d.Severity = strings.ToLower(sev[1])
		d.Message = strings.TrimSpace(strings.TrimSpace(prev)[len(sev[0]):])
		return d, d.Message != ""
	}
	m := colonDiagnostic.FindStringSubmatch(line)
	if m == nil {
		m = parenDiagnostic.FindStringSubmatch(line)
	}
	if m == nil {
		return Diagnostic{}, false
	}
	d := diagnosticAt(m[1], m[2], m[3])
	d.Severity, d.Message = "error", strings.TrimSpace(m[4])
	if sev := severityWord.FindStringSubmatch(d.Message); sev != nil {
		d.Severity = strings.ToLower(strings.TrimPrefix(sev[1], "fatal "))
		d.Message = strings.TrimSpace(d.Message[len(sev[0]):])
	}
	return d, d.Message != ""
}

func diagnosticAt(path, line, column string) Diagnostic {
	d := Diagnostic{Path: path}
	d.Line, _ = strconv.Atoi(line)
	d.Column, _ = strconv.Atoi(column)
	return d
}
