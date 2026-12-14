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

package idepkg

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrConfigNotEditable is returned for a user config whose
// gui.default_theme Rune cannot rewrite without changing what the rest
// of the file means: a Starlark config, or YAML that sets it in flow
// style, through an anchor, alias or merge key, or across lines. The
// user has to set it by hand.
var ErrConfigNotEditable = errors.New("gui.default_theme cannot be edited in place")

const (
	guiKey          = "gui"
	defaultThemeKey = "default_theme"
	// The trailing comments a gui.default_theme written for a package
	// carries, newest first, so that removing the package can put back
	// what it replaced: "# before <pkgID>: <old value>", or
	// "# set by <pkgID>" when there was no value.
	markerBefore = "# before "
	markerSetBy  = "# set by "
)

type themeMarker struct {
	pkg string
	// old is the YAML scalar the package's value replaced, as written.
	old      string
	inserted bool
}

// themeLine is where a YAML config sets gui.default_theme: gui is nil
// without a gui key, and key nil when gui has no default_theme.
type themeLine struct {
	gui, guiVal *yaml.Node
	key, val    *yaml.Node
}

// setDefaultThemeLine returns src, a YAML user config, with
// gui.default_theme set to name for pkgID, marked so that
// restoreDefaultThemeLine can undo it. The rest of src is kept byte for
// byte. It fails with ErrConfigNotEditable when src sets the key in a
// way only the user can change.
func setDefaultThemeLine(src []byte, pkgID, name string) ([]byte, error) {
	l, err := findThemeLine(src)
	if err != nil {
		return nil, err
	}
	value := yamlScalar(name)
	set := formatMarkers([]themeMarker{{pkg: pkgID, inserted: true}}, "")
	switch {
	case l.gui == nil:
		block := guiKey + ":\n  " + defaultThemeKey + ": " + value + " " + set + "\n"
		if len(src) > 0 && src[len(src)-1] != '\n' {
			block = "\n" + block
		}
		return append(cloneBytes(src), block...), nil
	case l.key == nil:
		indent := "  "
		if l.guiVal.Kind == yaml.MappingNode {
			indent = strings.Repeat(" ", l.guiVal.Content[0].Column-1)
		}
		at := offsetOf(src, l.gui.Line+1, 1)
		line := indent + defaultThemeKey + ": " + value + " " + set + "\n"
		if at == len(src) && len(src) > 0 && src[len(src)-1] != '\n' {
			line = "\n" + line
		}
		return insertAt(src, at, line), nil
	}
	if l.val.Tag != "!!null" && l.val.Value == name {
		return src, nil
	}
	start, end, lineEnd := valueSpan(src, l.val)
	markers, rest := parseMarkers(trailingComment(src, end, lineEnd))
	switch {
	case len(markers) == 0 || markers[0].pkg != pkgID:
		markers = append([]themeMarker{{pkg: pkgID, old: markerScalar(src[start:end], l.val)}}, markers...)
	case !markers[0].inserted && decodeScalar(markers[0].old) == name:
		// Back to what the package replaced: nothing left to undo.
		markers = markers[1:]
	}
	return replaceValue(src, start, lineEnd, withComment(value, formatMarkers(markers, rest))), nil
}

// restoreDefaultThemeLine returns src, a YAML user config, with the
// gui.default_theme that setDefaultThemeLine wrote for pkgID undone:
// the value it replaced put back, or the key it inserted removed. That
// happens only while the value is the last one written for a package
// and is one of names, the color themes of pkgID, or names is empty;
// otherwise the user or another package changed it since, and only the
// marker of pkgID is dropped. src is returned as it is when it holds
// no such marker or cannot be parsed.
func restoreDefaultThemeLine(src []byte, pkgID string, names []string) []byte {
	l, err := findThemeLine(src)
	if err != nil || l.key == nil {
		return src
	}
	start, end, lineEnd := valueSpan(src, l.val)
	markers, rest := parseMarkers(trailingComment(src, end, lineEnd))
	i := slices.IndexFunc(markers, func(m themeMarker) bool { return m.pkg == pkgID })
	if i < 0 {
		return src
	}
	m := markers[i]
	markers = slices.Delete(markers, i, i+1)
	comment := formatMarkers(markers, rest)
	owned := i == 0 && (len(names) == 0 || slices.Contains(names, l.val.Value))
	switch {
	case owned && m.inserted && comment == "":
		from := l.key
		if len(l.guiVal.Content) == 2 {
			// A gui key left with nothing under it reads as null,
			// which would replace the gui settings of every layer
			// under the user config.
			from = l.gui
		}
		return replaceAt(src, offsetOf(src, from.Line, 1), offsetOf(src, l.key.Line+1, 1), "")
	case owned && !m.inserted:
		return replaceValue(src, start, lineEnd, withComment(m.old, comment))
	}
	return replaceValue(src, start, lineEnd, withComment(string(src[start:end]), comment))
}

func findThemeLine(src []byte) (themeLine, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return themeLine{}, fmt.Errorf("parse config: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return themeLine{}, nil
	}
	root := doc.Content[0]
	if !blockMapping(root) {
		return themeLine{}, ErrConfigNotEditable
	}
	i := findMappingKey(root, guiKey)
	if i < 0 {
		if findMappingKey(root, "<<") >= 0 {
			return themeLine{}, ErrConfigNotEditable
		}
		return themeLine{}, nil
	}
	l := themeLine{gui: root.Content[i], guiVal: root.Content[i+1]}
	if l.guiVal.Kind == yaml.ScalarNode && l.guiVal.Tag == "!!null" && l.guiVal.Value == "" {
		return l, nil
	}
	if !blockMapping(l.guiVal) || len(l.guiVal.Content) == 0 {
		return themeLine{}, ErrConfigNotEditable
	}
	if j := findMappingKey(l.guiVal, defaultThemeKey); j >= 0 {
		l.key, l.val = l.guiVal.Content[j], l.guiVal.Content[j+1]
		if l.val.Kind != yaml.ScalarNode || l.val.Anchor != "" || l.val.Line != l.key.Line ||
			l.val.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
			return themeLine{}, ErrConfigNotEditable
		}
	}
	return l, nil
}

// blockMapping reports whether n is a mapping in block style that
// neither an alias shares nor a merge key fills in.
func blockMapping(n *yaml.Node) bool {
	return n.Kind == yaml.MappingNode && n.Style&yaml.FlowStyle == 0 && n.Anchor == "" &&
		findMappingKey(n, "<<") < 0
}

// valueSpan returns the offsets in src where the scalar val, on a line
// of its own key, starts and ends, and where its line ends before any
// carriage return.
func valueSpan(src []byte, val *yaml.Node) (start, end, lineEnd int) {
	start = offsetOf(src, val.Line, val.Column)
	lineEnd = len(src)
	if i := bytes.IndexByte(src[start:], '\n'); i >= 0 {
		lineEnd = start + i
	}
	if lineEnd > start && src[lineEnd-1] == '\r' {
		lineEnd--
	}
	switch {
	case val.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0:
		end = start + quotedLen(string(src[start:lineEnd]))
	default:
		end = lineEnd
		if c := commentStart(src[start:lineEnd]); c >= 0 {
			end = start + c
		}
		for end > start && (src[end-1] == ' ' || src[end-1] == '\t') {
			end--
		}
	}
	return start, end, lineEnd
}

// quotedLen returns the length of the quoted scalar s starts with, or
// of s when the quote does not close.
func quotedLen(s string) int {
	quote := s[0]
	for i := 1; i < len(s); i++ {
		switch {
		case quote == '"' && s[i] == '\\':
			i++
		case s[i] != quote:
		case quote == '\'' && i+1 < len(s) && s[i+1] == '\'':
			i++
		default:
			return i + 1
		}
	}
	return len(s)
}

// commentStart returns the offset of the comment in line, a plain
// scalar followed by what else its line holds, or -1.
func commentStart(line []byte) int {
	for i, b := range line {
		if b == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return i
		}
	}
	return -1
}

func trailingComment(src []byte, end, lineEnd int) string {
	return strings.TrimSpace(string(src[end:lineEnd]))
}

// replaceValue replaces src[start:lineEnd], a value and its comment,
// with text.
func replaceValue(src []byte, start, lineEnd int, text string) []byte {
	if start > 0 && src[start-1] == ':' {
		// The empty value of "default_theme:" starts at the colon.
		text = " " + text
	}
	return replaceAt(src, start, lineEnd, text)
}

func withComment(value, comment string) string {
	if value == "" {
		value = `""`
	}
	if comment == "" {
		return value
	}
	return value + " " + comment
}

// parseMarkers splits comment into the markers it starts with and the
// rest, the user's own comment.
func parseMarkers(comment string) ([]themeMarker, string) {
	var markers []themeMarker
	for {
		var m themeMarker
		var after string
		switch {
		case strings.HasPrefix(comment, markerSetBy):
			m.inserted = true
			m.pkg, after, _ = strings.Cut(comment[len(markerSetBy):], " ")
		case strings.HasPrefix(comment, markerBefore):
			var ok bool
			m.pkg, after, ok = strings.Cut(comment[len(markerBefore):], ": ")
			if !ok || strings.ContainsAny(m.pkg, " \t") {
				return markers, comment
			}
			m.old, after = splitScalar(after)
		default:
			return markers, comment
		}
		if m.pkg == "" || m.old == "" && !m.inserted {
			return markers, comment
		}
		markers = append(markers, m)
		comment = strings.TrimSpace(after)
	}
}

func formatMarkers(markers []themeMarker, rest string) string {
	parts := make([]string, 0, len(markers)+1)
	for _, m := range markers {
		if m.inserted {
			parts = append(parts, markerSetBy+m.pkg)
		} else {
			parts = append(parts, markerBefore+m.pkg+": "+m.old)
		}
	}
	if rest != "" {
		parts = append(parts, rest)
	}
	return strings.Join(parts, " ")
}

// splitScalar splits s after the YAML scalar it starts with, quoted or
// a run of characters other than whitespace.
func splitScalar(s string) (string, string) {
	if s == "" {
		return "", ""
	}
	n := len(s)
	if s[0] == '"' || s[0] == '\'' {
		n = quotedLen(s)
	} else if i := strings.IndexAny(s, " \t"); i >= 0 {
		n = i
	}
	return s[:n], s[n:]
}

// markerScalar returns raw, how the config spells val, as a marker can
// hold it: quoted when it is a plain scalar with whitespace in it.
func markerScalar(raw []byte, val *yaml.Node) string {
	if len(raw) == 0 {
		return `""`
	}
	if val.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) == 0 && bytes.ContainsAny(raw, " \t") {
		return strconv.Quote(val.Value)
	}
	return string(raw)
}

func yamlScalar(s string) string {
	out, err := yaml.Marshal(s)
	if err != nil {
		return strconv.Quote(s)
	}
	return strings.TrimSuffix(string(out), "\n")
}

func decodeScalar(s string) string {
	var out string
	if err := yaml.Unmarshal([]byte(s), &out); err != nil {
		return s
	}
	return out
}
