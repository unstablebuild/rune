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

package agentools

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"unstable.build/rune/cmd/rune-agent/configedit"
)

// grepProgramNames lists the search programs we want to intercept.
// They are matched after stripping the directory part (so
// /usr/bin/grep matches) and after stripping a leading backslash (so
// `\grep` matches — that idiom bypasses shell aliases). Includes:
//   - grep family: grep, egrep, fgrep, rgrep, plus compression
//     wrappers (zgrep, zegrep, zfgrep, bzgrep, bzegrep, bzfgrep,
//     xzgrep, xzegrep, xzfgrep, lzgrep, lzegrep, lzfgrep) and
//     PCRE/PCRE2/ugrep variants.
//   - alternative searchers: rg (ripgrep), ripgrep, ag (the silver
//     searcher), ack, ack-grep.
var grepProgramNames = map[string]bool{
	// grep family.
	"grep": true, "egrep": true, "fgrep": true, "rgrep": true,
	"zgrep": true, "zegrep": true, "zfgrep": true,
	"bzgrep": true, "bzegrep": true, "bzfgrep": true,
	"xzgrep": true, "xzegrep": true, "xzfgrep": true,
	"lzgrep": true, "lzegrep": true, "lzfgrep": true,
	"pcregrep": true, "pcre2grep": true, "ugrep": true,
	// alternative searchers.
	"rg": true, "ripgrep": true,
	"ag": true, "ack": true, "ack-grep": true,
}

// grepWrapperPrograms run the command their later words name, so a
// grep program anywhere among those words searches as it would alone:
//
//	sudo grep foo
//	timeout 5 grep foo
//	env LC_ALL=C grep foo
//
// git, hg, jj, fossil, find, xargs and parallel run grep too, but what
// it reads depends on their own arguments; searchScan.call handles them.
var grepWrapperPrograms = map[string]bool{
	"env":     true,
	"time":    true,
	"command": true,
	"exec":    true,
	"sudo":    true,
	"doas":    true,
	"nohup":   true,
	"nice":    true,
	"ionice":  true,
	"watch":   true,
	"timeout": true,
	"stdbuf":  true,
}

// searchesWorkspace reports whether script, started in dir, searches
// files of the workspace at root with grep, rg, ag, ack or a variant:
// with a file or directory operand in the workspace, recursively in a
// working directory in it, as git grep of a work tree in it, or on the
// files that find -exec, xargs or parallel pass it there.
//
// Only the first stage of a pipeline counts: in a later stage grep
// filters what the stage before it prints, so `go test ./... | grep
// FAIL` and `find . | xargs grep foo` do not. Neither do grep of
// standard input, grep of files outside the workspace such as a log in
// /tmp, and git grep of a revision or of the index, which the search
// tools cannot read.
//
// Nor does a search that extracts or counts matches, with -o, -c or a
// later wc in its pipeline: the search tools only return whole lines or
// file names, up to a limit.
//
// The scan follows literal cd commands. A target the script computes,
// such as "$f", is not known to be in the workspace, and the body of
// `bash -c "..."` or eval is not parsed.
func searchesWorkspace(root, dir, script string) bool {
	script = strings.TrimSpace(script)
	if script == "" {
		return false
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(script), "")
	if err != nil || file == nil {
		return false
	}
	s := &searchScan{root: root, dir: dir}
	return s.stmts(file.Stmts)
}

// searchScan walks a script for a search of the workspace at root.
type searchScan struct {
	root string
	// dir is the directory the next command runs in, or "" when it
	// depends on what the script computes.
	dir string
	// stdin is set while the command reads a redirected standard input.
	stdin bool
	// counted is set while wc reads what the command prints.
	counted bool
}

// subshell returns a scan of commands that run in a subshell, whose cd
// does not reach the commands after it.
func (s *searchScan) subshell() *searchScan {
	sub := *s
	return &sub
}

func (s *searchScan) stmts(stmts []*syntax.Stmt) bool {
	for _, st := range stmts {
		if s.stmt(st) {
			return true
		}
	}
	return false
}

func (s *searchScan) stmt(st *syntax.Stmt) bool {
	if st == nil {
		return false
	}
	stdin := s.stdin
	for _, r := range st.Redirs {
		// `< $(grep ...)` runs a search to name the file.
		if s.word(r.Word) || s.word(r.Hdoc) {
			return true
		}
		switch r.Op {
		case syntax.RdrIn, syntax.RdrInOut, syntax.DplIn, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
			stdin = true
		}
	}
	prev := s.stdin
	s.stdin = stdin
	found := s.command(st.Cmd)
	s.stdin = prev
	return found
}

func (s *searchScan) command(cmd syntax.Command) bool {
	switch c := cmd.(type) {
	case *syntax.CallExpr:
		return s.call(c)
	case *syntax.BinaryCmd:
		if c.Op == syntax.Pipe || c.Op == syntax.PipeAll {
			// `a | b | c` parses as ((a | b) | c), so descending
			// into X reaches the first stage. Later stages filter
			// the output of the one before them.
			first := s.subshell()
			first.counted = s.counted || runsWC(c.Y)
			return first.stmt(c.X)
		}
		return s.stmt(c.X) || s.stmt(c.Y)
	case *syntax.Subshell:
		return s.subshell().stmts(c.Stmts)
	case *syntax.Block:
		return s.stmts(c.Stmts)
	case *syntax.IfClause:
		if s.stmts(c.Cond) || s.stmts(c.Then) {
			return true
		}
		// c.Else is a typed-nil *IfClause when there is no
		// elif/else branch, which `case nil` would not match once
		// wrapped in the syntax.Command interface.
		if c.Else == nil {
			return false
		}
		return s.command(c.Else)
	case *syntax.WhileClause:
		return s.stmts(c.Cond) || s.stmts(c.Do)
	case *syntax.ForClause:
		return s.stmts(c.Do)
	case *syntax.CaseClause:
		for _, item := range c.Items {
			if s.stmts(item.Stmts) {
				return true
			}
		}
		return false
	case *syntax.FuncDecl:
		return s.subshell().stmt(c.Body)
	case *syntax.TimeClause:
		return s.stmt(c.Stmt)
	case *syntax.CoprocClause:
		return s.subshell().stmt(c.Stmt)
	default:
		return false
	}
}

// call checks a simple command. A program that is neither a search nor
// a wrapper of one ends the check, so `echo grep foo` prints.
func (s *searchScan) call(c *syntax.CallExpr) bool {
	if c == nil {
		return false
	}
	for _, a := range c.Assigns {
		if s.word(a.Value) {
			return true
		}
	}
	for _, w := range c.Args {
		if s.word(w) {
			return true
		}
	}
	if len(c.Args) == 0 {
		return false
	}
	args := shellWords(c.Args)
	if name, _ := programName(args[0]); name == "cd" || name == "pushd" {
		s.dir = s.cd(args[1:])
		return false
	}
	if s.counted {
		return false
	}
	wrapped, fromStdin := false, false
	for i, a := range args {
		name, ok := programName(a)
		switch {
		case !ok:
		case grepProgramNames[name]:
			if fromStdin {
				// xargs and parallel pass grep the files their
				// input names, relative to the working directory.
				return !grepSyntaxOf(name).summarizes(args[i+1:]) && s.inside(".")
			}
			return s.grep(name, args[i+1:])
		case name == "git":
			return s.gitGrep(args[i+1:])
		case name == "hg" || name == "jj" || name == "fossil":
			return s.vcsGrep(args[i+1:])
		case name == "find":
			return s.findGrep(args[i+1:])
		case name == "xargs" || name == "parallel":
			fromStdin = true
			wrapped = true
			continue
		case grepWrapperPrograms[name]:
			wrapped = true
			continue
		}
		// The words of a wrapper, such as the 5 of `timeout 5`, come
		// before the program it runs.
		if !wrapped {
			return false
		}
	}
	return false
}

// runsWC reports whether st is a wc command.
func runsWC(st *syntax.Stmt) bool {
	call, ok := st.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		return false
	}
	name, _ := programName(shellWords(call.Args[:1])[0])
	return name == "wc"
}

// cd returns the directory that cd with args changes to.
func (s *searchScan) cd(args []shellWord) string {
	for len(args) > 0 && args[0].literal && strings.HasPrefix(args[0].value, "-") && args[0].value != "-" {
		args = args[1:]
	}
	if len(args) == 0 || !args[len(args)-1].literal {
		return ""
	}
	return resolveFrom(s.dir, args[len(args)-1].value)
}

// resolveFrom returns path made absolute against dir, or "" when path
// names standard input, lies under the home directory, or is relative
// to an unknown dir.
func resolveFrom(dir, path string) string {
	switch {
	case path == "" || path == "-" || strings.HasPrefix(path, "~"):
		return ""
	case filepath.IsAbs(path):
		return filepath.Clean(path)
	case dir == "":
		return ""
	}
	return filepath.Join(dir, path)
}

// inside reports whether path, resolved against the directory the
// command runs in, is known to lie in the workspace.
func (s *searchScan) inside(path string) bool {
	abs := resolveFrom(s.dir, path)
	return abs != "" && within(s.root, abs)
}

// grep reports whether args, the words after a grep-like program,
// search files in the workspace.
func (s *searchScan) grep(prog string, args []shellWord) bool {
	syn := grepSyntaxOf(prog)
	if syn.summarizes(args) {
		return false
	}
	pattern, recursive, operands, options := false, false, 0, true
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		if options && a.literal && len(a.value) > 1 && a.value[0] == '-' {
			if a.value == "--" {
				options = false
				continue
			}
			opt := syn.option(a.value)
			if opt.help {
				return false
			}
			if opt.takesValue && !opt.attached && len(args) > 0 {
				opt.value = args[0].value
				args = args[1:]
			}
			pattern = pattern || opt.pattern
			recursive = recursive || opt.recursive || opt.directories && opt.value == "recurse"
			continue
		}
		if !pattern {
			pattern = true
			continue
		}
		operands++
		if a.literal && s.inside(a.value) {
			return true
		}
	}
	if !pattern || operands > 0 {
		return false
	}
	// Without operands grep reads standard input unless asked to
	// recurse; rg and ag recurse unless standard input is redirected.
	return (recursive || syn.recursive && !s.stdin) && s.inside(".")
}

// grepSyntax describes how a grep-like program reads its options, to
// tell its pattern and option values from the files it searches.
type grepSyntax struct {
	// recursive programs search the working directory when they get
	// no operand and no redirected standard input.
	recursive bool
	// shortValues are the short options that take a value: of them,
	// shortPatterns give the pattern and shortDirectories the action
	// on directories, where "recurse" asks for recursion.
	shortValues, shortPatterns, shortDirectories string
	// shortRecursive are the short options that ask for recursion.
	shortRecursive string
	// longValues are the long options that take a value.
	longValues map[string]bool
}

var (
	grepSyntaxGNU = grepSyntax{
		shortValues: "efmABCdD", shortPatterns: "ef", shortDirectories: "d", shortRecursive: "rR",
		longValues: map[string]bool{
			"--regexp": true, "--file": true, "--max-count": true,
			"--after-context": true, "--before-context": true, "--context": true,
			"--include": true, "--exclude": true, "--exclude-dir": true,
			"--exclude-from": true, "--directories": true, "--devices": true,
			"--label": true, "--binary-files": true,
		},
	}
	grepSyntaxRipgrep = grepSyntax{
		recursive:   true,
		shortValues: "efmABCgtTjMErd", shortPatterns: "ef",
		longValues: map[string]bool{
			"--regexp": true, "--file": true, "--max-count": true,
			"--after-context": true, "--before-context": true, "--context": true,
			"--glob": true, "--iglob": true, "--type": true, "--type-not": true,
			"--type-add": true, "--type-clear": true, "--max-depth": true,
			"--max-columns": true, "--max-filesize": true, "--replace": true,
			"--threads": true, "--encoding": true, "--ignore-file": true,
			"--pre": true, "--pre-glob": true, "--sort": true, "--sortr": true,
			"--color": true, "--colors": true, "--engine": true,
			"--path-separator": true, "--context-separator": true,
		},
	}
	grepSyntaxAg = grepSyntax{
		recursive:   true,
		shortValues: "ABCGgm", shortPatterns: "g",
		longValues: map[string]bool{
			"--after": true, "--before": true, "--context": true,
			"--max-count": true, "--ignore": true, "--ignore-dir": true,
			"--file-search-regex": true, "--depth": true, "--pager": true,
		},
	}
	grepSyntaxGit = grepSyntax{
		shortValues: "efABCm", shortPatterns: "ef",
		longValues: map[string]bool{
			"--max-count": true, "--max-depth": true, "--threads": true,
			"--after-context": true, "--before-context": true, "--context": true,
		},
	}
)

func grepSyntaxOf(prog string) grepSyntax {
	switch prog {
	case "rg", "ripgrep":
		return grepSyntaxRipgrep
	case "ag", "ack", "ack-grep":
		return grepSyntaxAg
	case "rgrep":
		syn := grepSyntaxGNU
		syn.recursive = true
		return syn
	}
	return grepSyntaxGNU
}

// grepOption is what one option word says about a search.
type grepOption struct {
	// takesValue options read their value from the next word unless
	// attached is set, when value holds it already.
	takesValue, attached bool
	value                string
	// pattern options give the pattern, so the first operand is a
	// file; recursive ones ask for recursion, and directories ones
	// for it when their value is "recurse".
	pattern, recursive, directories bool
	// summary options print the matched text or a count of matches
	// instead of the matching lines.
	summary bool
	// help options print help or a version instead of searching.
	help bool
}

// summarizes reports whether args, the words after a grep-like program,
// ask for the matched text or for a count of matches.
func (syn grepSyntax) summarizes(args []shellWord) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.literal || len(a.value) < 2 || a.value[0] != '-' {
			continue
		}
		if a.value == "--" {
			return false
		}
		opt := syn.option(a.value)
		if opt.summary {
			return true
		}
		if opt.takesValue && !opt.attached {
			i++
		}
	}
	return false
}

func (syn grepSyntax) option(word string) grepOption {
	if strings.HasPrefix(word, "--") {
		name, value, attached := strings.Cut(word, "=")
		switch name {
		case "--help", "--version", "--type-list", "--pcre2-version":
			return grepOption{help: true}
		case "--files":
			// rg --files lists the files it would search.
			return grepOption{pattern: true}
		case "--recursive", "--dereference-recursive":
			return grepOption{recursive: true}
		case "--only-matching", "--count", "--count-matches":
			return grepOption{summary: true}
		}
		return grepOption{
			takesValue:  syn.longValues[name],
			attached:    attached,
			value:       value,
			pattern:     name == "--regexp" || name == "--file",
			directories: name == "--directories",
		}
	}
	var opt grepOption
	for i, c := range word[1:] {
		switch {
		case c == 'V':
			return grepOption{help: true}
		case c == 'o' || c == 'c':
			opt.summary = true
		case strings.ContainsRune(syn.shortRecursive, c):
			opt.recursive = true
		case strings.ContainsRune(syn.shortValues, c):
			// The rest of the word, as in -A3 or -efoo, is the value.
			opt.takesValue = true
			opt.pattern = opt.pattern || strings.ContainsRune(syn.shortPatterns, c)
			opt.directories = strings.ContainsRune(syn.shortDirectories, c)
			opt.value = word[1+i+1:]
			opt.attached = opt.value != ""
			return opt
		}
	}
	return opt
}

// gitGrep reports whether args, the words after git, run git grep on
// the files of a work tree in the workspace.
func (s *searchScan) gitGrep(args []shellWord) bool {
	scan := s.subshell()
	for len(args) > 0 && args[0].literal && strings.HasPrefix(args[0].value, "-") {
		switch args[0].value {
		case "-C":
			if len(args) < 2 || !args[1].literal {
				return false
			}
			scan.dir = resolveFrom(scan.dir, args[1].value)
			args = args[2:]
			continue
		case "-c", "--git-dir", "--work-tree", "--namespace", "--config-env":
			args = args[min(2, len(args)):]
			continue
		}
		args = args[1:]
	}
	if len(args) == 0 || !args[0].literal || args[0].value != "grep" {
		return false
	}
	if grepSyntaxGit.summarizes(args[1:]) {
		return false
	}
	// trees holds the words between the pattern and --, which name
	// revisions when -- follows them and otherwise may name paths.
	var trees []shellWord
	pattern, dashdash := false, false
	for args = args[1:]; len(args) > 0 && !dashdash; args = args[1:] {
		a := args[0]
		switch {
		case a.literal && a.value == "--":
			dashdash = true
		case a.literal && len(a.value) > 1 && a.value[0] == '-':
			if a.value == "--cached" {
				return false
			}
			opt := grepSyntaxGit.option(a.value)
			if opt.help {
				return false
			}
			if opt.takesValue && !opt.attached && len(args) > 1 {
				args = args[1:]
			}
			pattern = pattern || opt.pattern
		case !pattern:
			pattern = true
		default:
			trees = append(trees, a)
		}
	}
	if !pattern || dashdash && len(trees) > 0 {
		return false
	}
	for _, t := range trees {
		if !t.literal || looksLikeRevision(t.value) {
			return false
		}
	}
	return scan.inside(".")
}

var commitHash = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// looksLikeRevision reports whether a git grep word that no -- follows
// names a revision rather than a path: a commit hash, a symbolic ref
// such as HEAD, or a word in revision syntax such as HEAD~1, main^,
// v1.0:dir, @{u} or refs/heads/main.
func looksLikeRevision(word string) bool {
	switch word {
	case "HEAD", "FETCH_HEAD", "ORIG_HEAD", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD":
		return true
	}
	return strings.ContainsAny(word, "~^:@") || strings.HasPrefix(word, "refs/") || commitHash.MatchString(word)
}

// vcsGrep reports whether args, the words after hg, jj or fossil, run
// its grep, which searches the work tree, in the workspace.
func (s *searchScan) vcsGrep(args []shellWord) bool {
	for _, a := range args {
		if !a.literal || !strings.HasPrefix(a.value, "-") {
			return a.literal && a.value == "grep" && s.inside(".")
		}
	}
	return false
}

// findGrep reports whether args, the words after find, run grep on the
// files under a starting point in the workspace. Any grep word in the
// expression counts, although `-name grep` searches for files named
// grep: that does not come up in practice, while missing `find -exec
// grep` would.
func (s *searchScan) findGrep(args []shellWord) bool {
	i := 0
	for i < len(args) && args[i].literal {
		v := args[i].value
		if v == "-D" {
			i += 2
			continue
		}
		if v != "-H" && v != "-L" && v != "-P" && !strings.HasPrefix(v, "-O") {
			break
		}
		i++
	}
	i = min(i, len(args))
	var starts []shellWord
	for ; i < len(args); i++ {
		v := args[i].value
		if args[i].literal && (strings.HasPrefix(v, "-") || v == "(" || v == `\(` || v == "!" || v == `\!`) {
			break
		}
		starts = append(starts, args[i])
	}
	grep := false
	for ; i < len(args); i++ {
		name, ok := programName(args[i])
		if !ok || !grepProgramNames[name] {
			continue
		}
		// The words after the ; or + that ends -exec belong to find,
		// whose -o is an operator.
		command := args[i+1:]
		if end := slices.IndexFunc(command, endsExec); end >= 0 {
			command = command[:end]
		}
		if !grepSyntaxOf(name).summarizes(command) {
			grep = true
			break
		}
		i += len(command)
	}
	if !grep {
		return false
	}
	if len(starts) == 0 {
		return s.inside(".")
	}
	for _, st := range starts {
		if st.literal && s.inside(st.value) {
			return true
		}
	}
	return false
}

// endsExec reports whether word ends the command of a find -exec.
func endsExec(word shellWord) bool {
	return word.literal && (word.value == ";" || word.value == `\;` || word.value == "+")
}

// shellWord is a word of a command: its value when literal is set, or
// a word the script computes, whose value is unknown.
type shellWord struct {
	value   string
	literal bool
}

func shellWords(words []*syntax.Word) []shellWord {
	out := make([]shellWord, len(words))
	for i, w := range words {
		out[i].value, out[i].literal = literalWord(w)
	}
	return out
}

// programName returns the name of the program that word runs, without
// its directory or a leading backslash.
func programName(word shellWord) (string, bool) {
	name := strings.TrimSpace(word.value)
	if !word.literal || name == "" || strings.ContainsAny(name, " \t\r\n") {
		return "", false
	}
	return filepath.Base(stripLeadingBackslash(name)), true
}

// stripLeadingBackslash removes a single leading backslash from a
// command name. In an unquoted shell context `\grep` is the same as
// `grep` (the backslash suppresses alias expansion). The parser
// preserves the raw source so we normalize here.
func stripLeadingBackslash(s string) string {
	if len(s) > 1 && s[0] == '\\' {
		return s[1:]
	}
	return s
}

// literalProgramName extracts the literal value of a command-name word.
// Returns ("", false) if the word contains expansions or substitutions
// that we cannot statically resolve.
func literalProgramName(word *syntax.Word) (string, bool) {
	name, ok := literalWord(word)
	name = strings.TrimSpace(name)
	if !ok || name == "" || strings.ContainsAny(name, " \t\r\n") {
		return "", false
	}
	return name, true
}

// literalWord returns the value of a word made of literals and quotes
// only, and false for a word with expansions or substitutions.
func literalWord(word *syntax.Word) (string, bool) {
	if word == nil || len(word.Parts) == 0 {
		return "", false
	}
	var b strings.Builder
	for _, part := range word.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, inner := range p.Parts {
				lit, ok := inner.(*syntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(lit.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// word reports whether a command or process substitution in w searches
// the workspace.
func (s *searchScan) word(w *syntax.Word) bool {
	return w != nil && s.parts(w.Parts)
}

func (s *searchScan) parts(parts []syntax.WordPart) bool {
	// What a substitution prints becomes words of the command, which wc
	// does not read.
	sub := s.subshell()
	sub.counted = false
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.CmdSubst:
			if sub.subshell().stmts(p.Stmts) {
				return true
			}
		case *syntax.ProcSubst:
			if sub.subshell().stmts(p.Stmts) {
				return true
			}
		case *syntax.DblQuoted:
			if s.parts(p.Parts) {
				return true
			}
		}
	}
	return false
}

// forceBuiltinToolsKey is the configedit key consulted by the bash/
// exec_command grep guard. Only an explicit false allows bare grep
// invocations; absent means true.
const forceBuiltinToolsKey = "force_builtin_tools"

// builtinToolsErrorMessage returns the canonical message returned to
// the model when a grep invocation is rejected. The exact tool names
// depend on the provider's tool set (e.g. search_content vs
// grep_files).
func builtinToolsErrorMessage(provider string) string {
	searchTool := "search_content"
	symbolSearchTool := "search_symbols"
	outlineTool := "outline_file"
	switch provider {
	case "openai", "codex":
		searchTool = "grep_files"
	case "gemini":
		// Gemini sees Antigravity-native tool names (see package geminitools).
		searchTool = "grep_search"
		symbolSearchTool = "codebase_search"
		outlineTool = "view_file_outline"
	}
	return "Do not use grep to search the workspace. Nothing in this " +
		"command ran: run the rest of it again without the search. grep " +
		"may still filter the output of a command, extract (-o) or count " +
		"(-c, | wc -l) matches, read files outside the workspace, and " +
		"search a revision with git grep.\n" +
		"Prefer Rune's semantic tools, which understand code structure:\n" +
		"  • `find_definition` (takes a symbol name) — locate where a " +
		"function/type/var is defined.\n" +
		"  • `find_references` (takes a symbol name) — list every use " +
		"site of a symbol across the workspace.\n" +
		"  • `find_implementations` (takes an interface name) — list " +
		"all concrete types that satisfy an interface.\n" +
		"  • `describe_symbol` (takes a symbol name) — show the type " +
		"signature and doc comment for a symbol without reading the file.\n" +
		"  • `" + symbolSearchTool + "` (takes a fuzzy query) — find a symbol " +
		"by partial or approximate name when the exact name is unknown.\n" +
		"  • `" + outlineTool + "` (takes a file path) — inspect a file's " +
		"top-level structure instead of reading the whole file with " +
		"`read_file`.\n" +
		"Name symbols with as much dotted qualification as you know — " +
		"the full import path is never required:\n" +
		"  1. Container known: go: <package>.<Symbol>; python: " +
		"<module>.<symbol> or any longer trailing part of the module " +
		"path; methods: <Type>.<method> or <module>.<Class>.<method>.\n" +
		"  2. Container unknown: pass the bare symbol name; lookups " +
		"fall back to a fuzzy workspace-wide search.\n" +
		"  3. Name unknown: start with `" + symbolSearchTool + "` and a " +
		"partial name, then navigate with a name from its results.\n" +
		"Only when you are searching for a non-symbol string (a comment, " +
		"error message, or literal value) use the `" + searchTool +
		"` tool."
}

// grepGuard decides whether a bare grep invocation is rejected in
// favor of the builtin search tools. forceBuiltinTools is resolved per
// call so config changes apply without rebuilding the tool.
type grepGuard struct {
	forceBuiltinTools configedit.Bool
}

// newGrepGuard returns a grepGuard wired to cfg. Panics if cfg is nil.
func newGrepGuard(cfg configedit.Getter) grepGuard {
	if cfg == nil {
		panic("agentools: grepGuard cfg must not be nil")
	}
	return grepGuard{
		forceBuiltinTools: cfg.GetBool(forceBuiltinToolsKey),
	}
}

// rejectGrep reports whether a bare grep invocation must be rejected.
// It rejects unless force_builtin_tools resolves to false: a missing
// key or an unreadable value rejects too.
func (g grepGuard) rejectGrep(ctx context.Context) bool {
	v, err := g.forceBuiltinTools.Resolve(ctx)
	if err == nil {
		return v
	}
	if !errors.Is(err, configedit.ErrNotFound) {
		slog.Warn("get force_builtin_tools from config", "error", err)
	}
	return true
}
