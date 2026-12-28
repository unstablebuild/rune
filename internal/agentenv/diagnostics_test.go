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
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseDiagnostics(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []Diagnostic
	}{
		{
			name: "go build",
			text: "# unstable.build/rune/x\nx/a.go:12:5: undefined: foo\n",
			want: []Diagnostic{{Path: "x/a.go", Line: 12, Column: 5, Severity: "error", Message: "undefined: foo", DocLine: 2}},
		},
		{
			name: "go test failure, indented",
			text: "--- FAIL: TestX (0.00s)\n    x_test.go:42: got 1, want 2\nFAIL\n",
			want: []Diagnostic{{Path: "x_test.go", Line: 42, Severity: "error", Message: "got 1, want 2", DocLine: 2}},
		},
		{
			name: "gcc severity",
			text: "main.c:3:10: warning: unused variable 'x' [-Wunused-variable]\n",
			want: []Diagnostic{{Path: "main.c", Line: 3, Column: 10, Severity: "warning",
				Message: "unused variable 'x' [-Wunused-variable]", DocLine: 1}},
		},
		{
			name: "typescript",
			text: "src/a.ts(10,5): error TS2322: Type 'string' is not assignable\n",
			want: []Diagnostic{{Path: "src/a.ts", Line: 10, Column: 5, Severity: "error",
				Message: "TS2322: Type 'string' is not assignable", DocLine: 1}},
		},
		{
			name: "rust, the location under the message",
			text: "error[E0308]: mismatched types\n  --> src/main.rs:4:18\n   |\n",
			want: []Diagnostic{{Path: "src/main.rs", Line: 4, Column: 18, Severity: "error",
				Message: "mismatched types", DocLine: 2}},
		},
		{
			name: "the last line without a line break",
			text: "ok\na.go:1:1: expected declaration",
			want: []Diagnostic{{Path: "a.go", Line: 1, Column: 1, Severity: "error", Message: "expected declaration", DocLine: 2}},
		},
		{
			name: "not diagnostics",
			text: "12:30:45 started\nhttps://example.com:8080: up\nok  \tunstable.build/rune/x\t0.01s\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ParseDiagnostics(tt.text))
		})
	}
}

func TestDiagnosticScannerAcrossWrites(t *testing.T) {
	var s DiagnosticScanner
	for _, chunk := range []string{"a.g", "o:1:2: bad\nb.go:3:", "4: worse\n"} {
		_, _ = s.Write([]byte(chunk))
	}
	assert.Equal(t, []Diagnostic{
		{Path: "a.go", Line: 1, Column: 2, Severity: "error", Message: "bad", DocLine: 1},
		{Path: "b.go", Line: 3, Column: 4, Severity: "error", Message: "worse", DocLine: 2},
	}, s.Diagnostics())
}
