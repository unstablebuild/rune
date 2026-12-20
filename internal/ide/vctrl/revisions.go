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

package vctrl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// Range names the two sides of a diff between revisions of a repository.
type Range struct {
	// Base is the commit the diff starts from, or the empty tree in a
	// repository without commits.
	Base string
	// Head is the commit the diff ends at. Empty means the working tree:
	// staged and unstaged changes and untracked files alike.
	Head string
	// BaseName and HeadName label the sides as the user named them.
	// HeadName is empty for the working tree.
	BaseName, HeadName string
	// HeadCheckedOut reports whether Head is the commit HEAD points to.
	HeadCheckedOut bool
}

// WorkingTree reports whether the new side of r is the working tree.
func (r Range) WorkingTree() bool {
	return r.Head == ""
}

// ChangeStatus classifies how a file changed between the sides of a Range.
type ChangeStatus int

const (
	// ChangeModified is a file whose content changed in place.
	ChangeModified ChangeStatus = iota
	// ChangeAdded is a file only the new side has.
	ChangeAdded
	// ChangeDeleted is a file only the old side has.
	ChangeDeleted
	// ChangeRenamed is a file that moved, possibly with edits.
	ChangeRenamed
	// ChangeCopied is a new file git detected as a copy of another.
	ChangeCopied
	// ChangeTypeChanged is a path whose type changed, e.g. a file
	// replaced by a symlink.
	ChangeTypeChanged
	// ChangeUntracked is a working tree file git does not track yet.
	ChangeUntracked
)

// FileChange is one file that differs between the sides of a Range.
type FileChange struct {
	// OldPath and NewPath are repository relative. A side the file does
	// not exist on is empty.
	OldPath, NewPath string
	Status           ChangeStatus
	Adds, Dels       int
	Binary           bool
	// InWorktree reports whether the new side of the file is the copy in
	// the working tree, so a position in it is a position on disk.
	InWorktree bool
}

// Path is the path that names the file: the new one, unless the file
// was deleted.
func (f FileChange) Path() string {
	if f.NewPath != "" {
		return f.NewPath
	}
	return f.OldPath
}

// Revisions reads the history of a repository to diff any two of its
// revisions, or a revision and the working tree.
type Revisions interface {
	Service

	// RepoRoot returns the absolute path of the repository top level.
	RepoRoot(ctx context.Context) (string, error)

	// ParseRange resolves spec the way a pull request review reads it:
	//   - "" diffs HEAD against the working tree;
	//   - "<rev>" diffs the merge base of rev and HEAD against the
	//     working tree;
	//   - "<a>..<b>" diffs a against b;
	//   - "<a>...<b>" diffs the merge base of a and b against b.
	// An empty side of ".." or "..." means HEAD.
	ParseRange(ctx context.Context, spec string) (Range, error)

	// MergeBase returns the best common ancestor of commits a and b.
	MergeBase(ctx context.Context, a, b string) (string, error)

	// ChangedFiles lists the files that differ across r, sorted by path.
	// Changes to a file's mode alone are left out.
	ChangedFiles(ctx context.Context, r Range) ([]FileChange, error)

	// RangeDiff returns the hunks of f across r with no context lines,
	// numbered as ParseGitDiff documents. Binary files have no hunks.
	RangeDiff(ctx context.Context, r Range, f FileChange) (FileDiff, error)

	// FileAt returns the content of the repository relative path at rev,
	// or in the working tree when rev is empty.
	FileAt(ctx context.Context, rev, path string) ([]byte, error)
}

// NewGitRevisions returns Revisions powered by the git CLI, run through
// exec in the repository holding cwd.
func NewGitRevisions(
	cwd workspaceapi.URI, exec workspaceapi.Executor, fs workspaceapi.FileSystem,
) Revisions {
	return &gitRevisions{cmdGitService: &cmdGitService{exec: exec, cwd: cwd, fs: fs}}
}

type gitRevisions struct {
	*cmdGitService

	mu   sync.Mutex
	root string
}

// maxUntrackedBytes bounds how much of an untracked file is read to
// count its lines; a larger one is reported as binary.
const maxUntrackedBytes = 8 << 20

func (g *gitRevisions) RepoRoot(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.root != "" {
		return g.root, nil
	}
	root, err := g.repoPath(ctx, g.cwd.Path())
	if err != nil {
		return "", err
	}
	g.root = root
	return root, nil
}

func (g *gitRevisions) ParseRange(ctx context.Context, spec string) (Range, error) {
	root, err := g.RepoRoot(ctx)
	if err != nil {
		return Range{}, err
	}
	spec = strings.TrimSpace(spec)
	if spec == "" {
		base, err := g.diffBase(ctx, root)
		if err != nil {
			return Range{}, err
		}
		return Range{Base: base, BaseName: "HEAD"}, nil
	}

	if a, b, ok := strings.Cut(spec, "..."); ok {
		a, b = orHEAD(a), orHEAD(b)
		from, err := g.resolve(ctx, root, a)
		if err != nil {
			return Range{}, err
		}
		to, err := g.resolve(ctx, root, b)
		if err != nil {
			return Range{}, err
		}
		base, err := g.MergeBase(ctx, from, to)
		if err != nil {
			return Range{}, err
		}
		return g.withCheckout(ctx, root,
			Range{Base: base, Head: to, BaseName: a, HeadName: b})
	}

	if a, b, ok := strings.Cut(spec, ".."); ok {
		a, b = orHEAD(a), orHEAD(b)
		from, err := g.resolve(ctx, root, a)
		if err != nil {
			return Range{}, err
		}
		to, err := g.resolve(ctx, root, b)
		if err != nil {
			return Range{}, err
		}
		return g.withCheckout(ctx, root,
			Range{Base: from, Head: to, BaseName: a, HeadName: b})
	}

	rev, err := g.resolve(ctx, root, spec)
	if err != nil {
		return Range{}, err
	}
	head, err := g.resolve(ctx, root, "HEAD")
	if err != nil {
		return Range{}, err
	}
	base, err := g.MergeBase(ctx, rev, head)
	if err != nil {
		return Range{}, err
	}
	return Range{Base: base, BaseName: spec}, nil
}

func orHEAD(rev string) string {
	if rev = strings.TrimSpace(rev); rev == "" {
		return "HEAD"
	}
	return rev
}

func (g *gitRevisions) withCheckout(
	ctx context.Context, root string, r Range,
) (Range, error) {
	head, err := g.resolve(ctx, root, "HEAD")
	if err != nil {
		return Range{}, err
	}
	r.HeadCheckedOut = head == r.Head
	return r, nil
}

// resolve turns rev into the full name of the commit it points to.
func (g *gitRevisions) resolve(ctx context.Context, root, rev string) (string, error) {
	if err := checkRev(rev); err != nil {
		return "", err
	}
	out, err := g.git(ctx, root,
		[]string{"rev-parse", "--verify", "--quiet", rev + "^{commit}"})
	if err != nil || out == "" {
		return "", fmt.Errorf("unknown revision %q", rev)
	}
	return out, nil
}

// checkRev keeps a revision from reaching git as an option.
func checkRev(rev string) error {
	if rev == "" || strings.HasPrefix(rev, "-") {
		return fmt.Errorf("invalid revision %q", rev)
	}
	return nil
}

func (g *gitRevisions) MergeBase(ctx context.Context, a, b string) (string, error) {
	if err := errors.Join(checkRev(a), checkRev(b)); err != nil {
		return "", err
	}
	root, err := g.RepoRoot(ctx)
	if err != nil {
		return "", err
	}
	out, err := g.git(ctx, root, []string{"merge-base", a, b})
	if err != nil || out == "" {
		return "", fmt.Errorf("no merge base between %q and %q", a, b)
	}
	return out, nil
}

// diffArgs are the arguments that select the two sides of r.
func diffArgs(r Range) []string {
	if r.Head == "" {
		return []string{r.Base}
	}
	return []string{r.Base, r.Head}
}

func (g *gitRevisions) ChangedFiles(ctx context.Context, r Range) ([]FileChange, error) {
	root, err := g.RepoRoot(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkRange(r); err != nil {
		return nil, err
	}

	common := []string{
		"-c", "core.quotePath=false", "diff", "-z", "--find-renames",
		"--no-ext-diff", "--no-color",
	}
	raw, err := g.gitOutput(ctx, root,
		append(append(append([]string{}, common...), "--raw"), diffArgs(r)...))
	if err != nil {
		return nil, fmt.Errorf("git diff --raw: %w", err)
	}
	numstat, err := g.gitOutput(ctx, root,
		append(append(append([]string{}, common...), "--numstat"), diffArgs(r)...))
	if err != nil {
		return nil, fmt.Errorf("git diff --numstat: %w", err)
	}

	changes, err := parseRawDiff(raw)
	if err != nil {
		return nil, err
	}
	stats := parseNumstat(numstat)

	var dirty map[string]bool
	if r.Head != "" && r.HeadCheckedOut {
		if dirty, err = g.dirtyPaths(ctx, root); err != nil {
			return nil, err
		}
	}

	var ret []FileChange
	for _, c := range changes {
		st, ok := stats[c.Path()]
		if ok {
			c.Adds, c.Dels, c.Binary = st.adds, st.dels, st.binary
		}
		if c.Status == ChangeModified && !c.Binary && c.Adds == 0 && c.Dels == 0 {
			// A permission bit has no content to review.
			continue
		}
		c.InWorktree = c.NewPath != "" &&
			(r.Head == "" || (r.HeadCheckedOut && !dirty[c.NewPath]))
		ret = append(ret, c)
	}

	if r.Head == "" {
		untracked, err := g.untrackedChanges(ctx, root)
		if err != nil {
			return nil, err
		}
		ret = append(ret, untracked...)
	}
	sort.SliceStable(ret, func(i, j int) bool { return ret[i].Path() < ret[j].Path() })
	return ret, nil
}

func checkRange(r Range) error {
	if err := checkRev(r.Base); err != nil {
		return err
	}
	if r.Head != "" {
		return checkRev(r.Head)
	}
	return nil
}

// parseRawDiff reads "git diff --raw -z": a ":<modes> <shas> <status>"
// record followed by one path, or by two for renames and copies.
func parseRawDiff(out string) ([]FileChange, error) {
	fields := strings.Split(out, "\x00")
	var ret []FileChange
	for i := 0; i < len(fields); i++ {
		meta := fields[i]
		if meta == "" {
			continue
		}
		if !strings.HasPrefix(meta, ":") {
			return nil, fmt.Errorf("unexpected raw diff record %q", meta)
		}
		parts := strings.Fields(meta)
		if len(parts) < 5 || i+1 >= len(fields) {
			return nil, fmt.Errorf("short raw diff record %q", meta)
		}
		var c FileChange
		path := fields[i+1]
		i++
		switch status := parts[4]; status[0] {
		case 'A':
			c = FileChange{NewPath: path, Status: ChangeAdded}
		case 'D':
			c = FileChange{OldPath: path, Status: ChangeDeleted}
		case 'T':
			c = FileChange{OldPath: path, NewPath: path, Status: ChangeTypeChanged}
		case 'R', 'C':
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("rename record %q without a new path", meta)
			}
			c = FileChange{OldPath: path, NewPath: fields[i+1], Status: ChangeRenamed}
			if status[0] == 'C' {
				c.Status = ChangeCopied
			}
			i++
		default:
			c = FileChange{OldPath: path, NewPath: path, Status: ChangeModified}
		}
		ret = append(ret, c)
	}
	return ret, nil
}

type numstat struct {
	adds, dels int
	binary     bool
}

// parseNumstat reads "git diff --numstat -z" keyed by the path that
// names each file: "<adds>\t<dels>\t<path>" or, for a rename,
// "<adds>\t<dels>\t" followed by the old and the new path.
func parseNumstat(out string) map[string]numstat {
	fields := strings.Split(out, "\x00")
	ret := make(map[string]numstat)
	for i := 0; i < len(fields); i++ {
		parts := strings.SplitN(fields[i], "\t", 3)
		if len(parts) != 3 {
			continue
		}
		var st numstat
		if parts[0] == "-" && parts[1] == "-" {
			st.binary = true
		} else {
			st.adds, _ = strconv.Atoi(parts[0])
			st.dels, _ = strconv.Atoi(parts[1])
		}
		path := parts[2]
		if path == "" && i+2 < len(fields) {
			path = fields[i+2]
			i += 2
		}
		ret[path] = st
	}
	return ret
}

// dirtyPaths are the paths whose working tree copy differs from HEAD.
func (g *gitRevisions) dirtyPaths(ctx context.Context, root string) (map[string]bool, error) {
	out, err := g.gitOutput(ctx, root, []string{
		"-c", "core.quotePath=false", "diff", "--name-only", "-z", "--no-ext-diff", "HEAD",
	})
	if err != nil {
		return nil, fmt.Errorf("git diff --name-only: %w", err)
	}
	ret := make(map[string]bool)
	for p := range strings.SplitSeq(out, "\x00") {
		if p != "" {
			ret[p] = true
		}
	}
	return ret, nil
}

func (g *gitRevisions) untrackedChanges(ctx context.Context, root string) ([]FileChange, error) {
	out, err := g.gitOutput(ctx, root,
		[]string{"ls-files", "--others", "--exclude-standard", "-z"})
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	var ret []FileChange
	for rel := range strings.SplitSeq(out, "\x00") {
		if rel == "" {
			continue
		}
		c := FileChange{NewPath: rel, Status: ChangeUntracked, InWorktree: true}
		abs := filepath.Join(root, rel)
		if info, err := g.fs.Stat(abs); err != nil || info.Size() > maxUntrackedBytes {
			c.Binary = true
		} else if content, err := g.readFile(abs); err != nil || isBinary(content) {
			c.Binary = true
		} else {
			c.Adds = len(splitUnifiedLines(string(content)))
		}
		ret = append(ret, c)
	}
	return ret, nil
}

func isBinary(content []byte) bool {
	return !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0
}

func (g *gitRevisions) RangeDiff(ctx context.Context, r Range, f FileChange) (FileDiff, error) {
	root, err := g.RepoRoot(ctx)
	if err != nil {
		return FileDiff{}, err
	}
	if err := checkRange(r); err != nil {
		return FileDiff{}, err
	}
	if f.Binary {
		return FileDiff{OrigName: orDevNull(f.OldPath), NewName: orDevNull(f.NewPath)}, nil
	}
	if f.Status == ChangeUntracked {
		return g.untrackedDiff(root, f.NewPath)
	}

	args := append([]string{
		"-c", "core.quotePath=false", "diff", "-U0", "--no-ext-diff", "--no-color",
		"--find-renames",
	}, diffArgs(r)...)
	args = append(args, "--")
	if f.OldPath != "" {
		args = append(args, f.OldPath)
	}
	if f.NewPath != "" && f.NewPath != f.OldPath {
		args = append(args, f.NewPath)
	}
	out, err := g.gitOutput(ctx, root, args)
	if err != nil {
		return FileDiff{}, fmt.Errorf("git diff: %w", err)
	}
	diffs, err := ParseGitDiff(out)
	if err != nil {
		return FileDiff{}, err
	}
	for _, d := range diffs {
		if d.NewName == orDevNull(f.NewPath) || d.OrigName == orDevNull(f.OldPath) {
			return d, nil
		}
	}
	return FileDiff{OrigName: orDevNull(f.OldPath), NewName: orDevNull(f.NewPath)}, nil
}

func orDevNull(p string) string {
	if p == "" {
		return devNull
	}
	return p
}

func (g *gitRevisions) untrackedDiff(root, rel string) (FileDiff, error) {
	content, err := g.readFile(filepath.Join(root, rel))
	if err != nil {
		return FileDiff{}, err
	}
	ret := FileDiff{OrigName: devNull, NewName: rel}
	lines := splitUnifiedLines(string(content))
	if len(lines) == 0 {
		return ret, nil
	}
	var body strings.Builder
	for _, line := range lines {
		body.WriteString("+")
		body.WriteString(line)
		body.WriteString("\n")
	}
	ret.Hunks = []Hunk{{NewStartLine: 1, NewLines: int32(len(lines)), Body: body.String()}}
	return ret, nil
}

func (g *gitRevisions) FileAt(ctx context.Context, rev, path string) ([]byte, error) {
	root, err := g.RepoRoot(ctx)
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, errors.New("empty path")
	}
	if rev == "" {
		return g.readFile(filepath.Join(root, path))
	}
	if err := checkRev(rev); err != nil {
		return nil, err
	}
	out, err := g.gitOutput(ctx, root, []string{"cat-file", "blob", rev + ":" + path})
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %w", err)
	}
	return []byte(out), nil
}
