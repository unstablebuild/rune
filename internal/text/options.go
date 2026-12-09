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

package text

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/clipboard"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/browser"
	"unstable.build/rune/internal/cell"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/component/shader/shaderloop"
	"unstable.build/rune/internal/handler"
	"unstable.build/rune/internal/handler/command"
	"unstable.build/rune/internal/ide/idelsp/languages"
	"unstable.build/rune/internal/ide/syntax"
	"unstable.build/rune/internal/sounds"
	"unstable.build/rune/internal/term/programstatus"
	"unstable.build/rune/internal/text/cmdenv"
)

// CommandOverlayConfig holds configuration for the
// command's interface.
type CommandOverlayConfig struct {
	MatchedTextAttr  term.Attributes
	FocusElementAttr term.Attributes
	ElementAttr      term.Attributes
	ManualAttr       term.Attributes
	ShowManual       bool
	ShowProgressHint bool
}

// OpenRouter abstracts rerouting file opens to another editor/browser context.
// It is consulted when an open fails with workspaceapi.ErrFileAlreadyOpen,
// before the recovery prompt is shown.
type OpenRouter interface {
	RouteOpen(uri workspaceapi.URI, readOnly bool) (browserapi.Handler, bool, error)
}

type nopOpenRouter struct{}

func (nopOpenRouter) RouteOpen(
	workspaceapi.URI, bool,
) (browserapi.Handler, bool, error) {
	return nil, false, nil
}

// Config holds configuration for an editor.Component.
type Config struct {
	Tabspaces               int
	CommandEvent            term.KeyComb
	CommandMaxHistory       int
	ShellMaxHistory         int
	CommandHistoryKey       term.KeyComb
	CommandKeyBindings      map[term.KeyComb][][]string
	CommandSequenceBindings map[handler.Sequence][][]string
	CommandAliases          map[string]CommandAlias
	SequencerTimeout        time.Duration
	DirtyTabAttr            term.Attributes
	Icons                   IconSet
	Syntax                  syntax.Config
	// MaxSyntaxParseSize caps the buffer size (in cells, as
	// reported by cell.Buffer.Size) above which a file's tab
	// installs no syntax tree.
	MaxSyntaxParseSize int
	// SyntaxTree installs the syntax tree of every file tab whose buffer
	// is within MaxSyntaxParseSize. When nil, file tabs get no syntax
	// tree, and with it no highlights, folds, syntax indents or syntax
	// commands. It is injected rather than linked so that editors which
	// never parse files build without the parser's cgo dependencies.
	SyntaxTree syntax.NewTreeFunc
	// SyntaxParse parses the syntax tree of a StreamingOpen file tab on
	// its load worker, so the tab installs a tree that is already parsed
	// instead of one SyntaxTree parses on the event loop. When nil,
	// streamed tabs install their tree through SyntaxTree.
	SyntaxParse syntax.ParseTreeFunc
	// SwapDirectory reports the directory holding file's swap entry,
	// named after the full path of the file it backs. It is asked per
	// file because one editor opens files on many hosts, and a
	// directory only exists on the host it was resolved against. A nil
	// resolver, or an empty result, keeps the swap next to its file.
	SwapDirectory func(file workspaceapi.URI) string
	PkgManager    syntax.PkgManager
	Markdown      markdown.Config
	// MarkdownImageStorage, when set, shows the images of markdown view
	// tabs, and caches the https images they download in it. It is used
	// as-is: the caller owns its partitioning and lifetime. When nil,
	// markdown view tabs show alt text in place of images.
	MarkdownImageStorage storageapi.Service
	Clipboard            clipboard.Register
	OpenRouter           OpenRouter
	Comments             CommentConfig
	// OnLinkClick handles a link clicked in a markdown tab or in the
	// message of a prompt, and reports whether it did. Links it
	// declines in a markdown tab, or every link there when it is nil,
	// only scroll to the in-document anchors they name; the links of
	// prompts are plain text when it is nil.
	OnLinkClick func(*url.URL) bool
	// OpenURL opens the URIs Show does not open in a tab.
	OpenURL func(*url.URL) error
	// StreamingOpen enables the async streaming file-open path.
	// When true, OpenFileTab returns a lightweight read-only
	// streaming handler immediately and runs workspace.Load on a
	// background goroutine, swapping in the real editor handler
	// when the load completes. When false (the default), opens use
	// the synchronous workspace.Load path. See
	// text/streamload for the streaming handler implementation.
	StreamingOpen bool
	// ScheduleNextTick is used by async flush completion to run
	// UI-mutating callbacks (notably the EventTypeFlush dispatch and
	// the dirty-attribute reset) on the event-loop goroutine instead
	// of on the awaiter goroutine that delivered the result. When
	// nil at NewComponent time, NewComponent panics — embedders must
	// wire it. Production: ide.ex.init forwards
	// emulatorConfig.ScheduleNextTick. Tests must install their own
	// scheduler (a queueing or lock-serialising one for fixtures that
	// also drive UI mutations from another goroutine).
	ScheduleNextTick func(func()) bool
	// FileExplorer tunes the :fexplorer tree without affecting the
	// code editor itself.
	FileExplorer FileExplorerConfig
	// EnvSource resolves command-time variables referenced by alias
	// bodies and by dispatched argv. The text component additionally
	// overlays a fixed set of editor-state variables on top of this
	// source before falling through to it and finally to os.Getenv:
	//   $1..$9          alias positional args
	//   $FILE           focused tab's local path
	//   $FILE_URI       focused tab's URI string
	//   $FILE_DIR       directory portion of $FILE
	//   $FILE_BASENAME  basename of $FILE
	//   $FILE_STEM      $FILE_BASENAME without extension
	//   $FILE_EXT       extension of $FILE (no leading dot)
	//   $FILE_REL       $FILE relative to $WORKSPACE_URI
	//   $LINE / $COLUMN 1-based cursor position
	//   $SELECTION      current selection
	//   $WORD           identifier at the cursor
	//   $LANG           language ID for $FILE
	// EnvSource itself is expected to supply at least $WORKSPACE,
	// $WORKSPACE_URI and $WORKSPACE_PATH for every
	// workspace scheme — commands dispatched through an alias run
	// inside the workspace's own filesystem, so these names must
	// resolve whether the workspace is local, remote, or in-memory
	// (see ide/workspace_handler.go). A nil source behaves like one
	// that returns ok=false for every name, so non-editor $VAR
	// references fall back to the process environment.
	EnvSource cmdenv.Source

	EventPublisher func(term.Event) bool

	CommandOverlay CommandOverlayConfig
	// CommandFallbacks maps a command name to a FallbackPrompter invoked
	// when the command is dispatched but no handler is registered for it.
	CommandFallbacks map[string]FallbackPrompter
	browser.Config
}

// CommentBlock configures one block comment delimiter pair.
type CommentBlock struct {
	Start string
	End   string
}

// CommentSpec configures language-specific comment delimiters.
// Line lists line-comment prefixes and Block lists block comment delimiter
// pairs. The first configured token(s) are used for insertion while all
// configured tokens are considered for removal.
type CommentSpec struct {
	Line  []string
	Block []CommentBlock
}

// CommentConfig maps language IDs to their comment delimiters.
type CommentConfig map[string]CommentSpec

const (
	// IndentRuneTab is a tab rune used for indenting.
	IndentRuneTab rune = '\t'
	// IndentRuneSpace is a space rune used for indenting.
	IndentRuneSpace rune = ' '
)

// IndentConfig maps language IDs to the indent material used by editors.
// Supported values are IndentRuneTab and IndentRuneSpace.
type IndentConfig map[string]rune

// ForLanguage returns the indent rune for a language ID.
func (c IndentConfig) ForLanguage(lang string) (rune, bool) {
	if c == nil {
		return 0, false
	}
	r, ok := c[lang]
	return r, ok
}

// IndentConfigForURI returns the indent rune, the number of spaces per
// indent level, and whether the configuration could be resolved for the
// given URI.
//
// Resolution order:
//  1. If the language cannot be determined from the URI, return
//     (0, defaultTabspaces, false).
//  2. If the buffer's existing indentation is conclusive (only tabs or
//     only spaces found at the start of indented lines), prefer the
//     detected rune and, for space-indented buffers, the smallest
//     detected leading-space run as the indent width.
//  3. Otherwise fall back to the configured indent rune for the language
//     and defaultTabspaces for the width.
//  4. If no configuration is present either, return
//     (0, defaultTabspaces, false).
//
// The returned width is always defaultTabspaces for tab-indented material
// and when detection does not yield a conclusive space width.
func IndentConfigForURI(
	uri workspaceapi.URI, buf *cell.Buffer, indents IndentConfig, defaultTabspaces int,
) (rune, int, bool) {
	lang, err := languages.LanguageForFile(filepath.Base(uri.Path()))
	if err != nil {
		return 0, defaultTabspaces, false
	}
	if r, n, ok := detectIndentConfig(buf); ok {
		if r == IndentRuneSpace && n > 0 {
			return r, n, true
		}
		return r, defaultTabspaces, true
	}
	if r, ok := indents.ForLanguage(lang); ok {
		return r, defaultTabspaces, true
	}
	return 0, defaultTabspaces, false
}

// detectIndentScanLimit is the maximum number of non-empty rows inspected
// by detectIndentConfig before giving up.
const detectIndentScanLimit = 500

// detectIndentConfig inspects the leading runes of the given buffer's rows
// and reports whether the file is consistently indented with tabs or
// spaces. For space-indented buffers it also returns the smallest observed
// leading-space run (a reasonable proxy for one indent level). It returns
// (0, 0, false) when the buffer is nil, empty, or uses a mix of both styles
// (inconclusive).
//
// A row counts as tab-indented when its first cell is '\t'. A row counts
// as space-indented when its first two cells are both ' ' (single leading
// spaces are ignored to avoid false positives on non-indent content such
// as Markdown paragraphs). All other rows are ignored.
func detectIndentConfig(buf *cell.Buffer) (rune, int, bool) {
	if buf == nil {
		return 0, 0, false
	}
	rows := buf.RawCells()
	tabs, spaces, scanned, minSpaces := 0, 0, 0, 0
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		scanned++
		if scanned > detectIndentScanLimit {
			break
		}
		switch row[0].Ch {
		case IndentRuneTab:
			tabs++
		case IndentRuneSpace:
			n := 0
			for n < len(row) && row[n].Ch == IndentRuneSpace {
				n++
			}
			if n >= 2 {
				spaces++
				if minSpaces == 0 || n < minSpaces {
					minSpaces = n
				}
			}
		}
	}
	switch {
	case tabs > 0 && spaces == 0:
		return IndentRuneTab, 0, true
	case spaces > 0 && tabs == 0:
		return IndentRuneSpace, minSpaces, true
	}
	return 0, 0, false
}

// ForLanguage returns the comment spec for a language ID.
func (c CommentConfig) ForLanguage(lang string) (CommentSpec, bool) {
	if c == nil {
		return CommentSpec{}, false
	}
	spec, ok := c[lang]
	return spec, ok
}

// CommentSpecForURI returns the comment spec for the given URI if its language
// can be determined and a spec is configured.
func CommentSpecForURI(uri workspaceapi.URI, comments CommentConfig) (CommentSpec, bool) {
	lang, err := languages.LanguageForFile(filepath.Base(uri.Path()))
	if err != nil {
		return CommentSpec{}, false
	}
	return comments.ForLanguage(lang)
}

// HasLine reports whether a line-comment prefix is configured.
func (c CommentSpec) HasLine() bool {
	return len(c.Line) != 0 && c.Line[0] != ""
}

// HasBlock reports whether at least one block comment pair is configured.
func (c CommentSpec) HasBlock() bool {
	return len(c.Block) != 0 && c.Block[0].Start != "" && c.Block[0].End != ""
}

// IconSet is used to render icons next to file names in tabs.
type IconSet struct {
	Extensions map[string]rune
	Directory  rune
	// OpenDirectory is used by the file explorer for directories that
	// are currently expanded; collapsed directories use Directory.
	OpenDirectory rune
	Default       rune
	Terminal      rune
	Shell         rune
}

// CommandAlias is a command to command alias, along with completion configuration.
type CommandAlias struct {
	Name     string
	Commands []string
	// Completers is the ordered list of completer factories that produce
	// suggestions for this alias. When the alias is matched, results from
	// each completer are concatenated in list order with duplicates filtered
	// out, so that earlier completers take priority over later ones. An empty
	// or nil slice falls back to the prompt's implicit history-based fallback.
	Completers []func(*Component) command.Completer
}

// FileExplorerConfig tunes the :fexplorer tree. Every field is
// user-overridable through the editor.file_explorer config block.
type FileExplorerConfig struct {
	// IndentAttr selects the attributes applied to the indent guide
	// rune drawn at the start of every depth level.
	IndentAttr term.Attributes
	// IconAttr selects the attributes applied to the per-row icon
	// glyph (directory, default file, or per-extension override)
	// drawn after the indent guides.
	IconAttr term.Attributes
	// ReadOnly disables every filesystem-mutating edit: buffer edits
	// are refused before they land, leaving navigation and
	// expand/collapse intact.
	ReadOnly bool
	// EditKey leaves read-only mode for the rest of the visit.
	EditKey term.KeyComb
	// MinWidth is the width the explorer falls back to when the tree
	// renders nothing, so an empty or fully ignored workspace does
	// not collapse the split into an unusable sliver.
	MinWidth int
	// Hint draws a single row at the bottom of the explorer naming
	// the next action available in the current mode.
	Hint bool
	// HintAttr selects the attributes applied to that hint row.
	HintAttr term.Attributes
}

// DefaultFileExplorerConfig returns the default FileExplorerConfig.
// The same values ship as the editor.file_explorer defaults in
// rune.star.
func DefaultFileExplorerConfig() FileExplorerConfig {
	return FileExplorerConfig{
		IndentAttr: term.Attributes{Fg: term.ColorGray},
		IconAttr:   term.Attributes{Fg: term.ColorGray},
		EditKey:    term.KeyComb{Key: term.KeyEsc, Mod: term.ModShift},
		MinWidth:   24,
		Hint:       true,
		HintAttr:   term.Attributes{Fg: term.ColorGray},
	}
}

// DefaultCommandOverlayConfig returns the default Config's CommandOverlayConfig.
func DefaultCommandOverlayConfig() (cfg CommandOverlayConfig) {
	// NOTE: cannot use handler/command config: dependency cycle
	cfg.MatchedTextAttr = term.Attributes{Fg: term.ColorRed}
	cfg.FocusElementAttr = term.Attributes{Fg: term.ColorRed, Attrs: term.AttrBold | term.AttrUnderline}
	cfg.ElementAttr = term.Attributes{}
	cfg.ManualAttr = term.Attributes{}
	cfg.ShowManual = true
	cfg.ShowProgressHint = true
	return
}

// DefaultConfig returns the default Config.
func DefaultConfig() Config {
	cfg := Config{
		Tabspaces:               4,
		CommandEvent:            term.KeyComb{Ch: ':'},
		CommandMaxHistory:       2000,
		ShellMaxHistory:         2000,
		CommandHistoryKey:       term.KeyComb{Mod: term.ModMeta, Ch: 'r'},
		Config:                  browser.DefaultConfig(),
		DirtyTabAttr:            term.Attributes{Attrs: term.AttrBold},
		CommandKeyBindings:      make(map[term.KeyComb][][]string),
		CommandSequenceBindings: make(map[handler.Sequence][][]string),
		CommandAliases:          make(map[string]CommandAlias),
		SequencerTimeout:        400 * time.Millisecond,
		CommandOverlay:          DefaultCommandOverlayConfig(),
		EventPublisher:          func(term.Event) bool { return false },
		Syntax:                  syntax.DefaultConfig(),
		// 1 MiB caps the parse pipeline at a value generous
		// enough for typical source files but small enough to
		// keep log files and other large blobs from freezing
		// the editor inside tree_sitter.Parser.ParseWithOptions.
		// rune.star ships the same value via
		// editor.max_size_for_syntax; user configs and tests can
		// override the field through text.WithMaxSyntaxParseSize.
		MaxSyntaxParseSize: 1 * 1024 * 1024,
		PkgManager:         nopPkgManager{},
		Markdown:           markdown.DefaultConfig(),
		Clipboard:          clipboard.NewInMemory(),
		OpenRouter:         nopOpenRouter{},
		Comments:           CommentConfig{},
		FileExplorer:       DefaultFileExplorerConfig(),
		Icons: IconSet{
			Extensions:    map[string]rune{},
			Directory:     '',
			OpenDirectory: '',
			Default:       'o',
			Terminal:      '$',
			Shell:         '',
		},
	}
	return cfg
}

// Option represents a configuration option for Component.
type Option func(*Config)

// WithTabspaces sets the number of spaces used to render a tab.
func WithTabspaces(tabspaces int) Option {
	return func(cfg *Config) {
		cfg.Tabspaces = tabspaces
	}
}

// WithSyntaxConfig returns an Option that sets syntax configuration.
func WithSyntaxConfig(config syntax.Config) Option {
	return func(cfg *Config) {
		cfg.Syntax = config
	}
}

// WithMaxSyntaxParseSize returns an Option that caps the buffer size
// above which a freshly loaded tab will skip syntax-tree
// installation entirely. See Config.MaxSyntaxParseSize. Zero
// disables the guard.
func WithMaxSyntaxParseSize(size int) Option {
	return func(cfg *Config) {
		cfg.MaxSyntaxParseSize = size
	}
}

// WithSyntaxTree returns an Option that sets the function installing the
// syntax tree of each file tab. See Config.SyntaxTree.
func WithSyntaxTree(fn syntax.NewTreeFunc) Option {
	return func(cfg *Config) {
		cfg.SyntaxTree = fn
	}
}

// WithSyntaxParse returns an Option that sets the function parsing the
// syntax tree of streamed file tabs. See Config.SyntaxParse.
func WithSyntaxParse(fn syntax.ParseTreeFunc) Option {
	return func(cfg *Config) {
		cfg.SyntaxParse = fn
	}
}

// WithSwapDirectory returns an Option that sets the resolver for the
// directory holding swap entries. See Config.SwapDirectory.
func WithSwapDirectory(resolve func(file workspaceapi.URI) string) Option {
	return func(cfg *Config) {
		cfg.SwapDirectory = resolve
	}
}

// WithMarkdownConfig returns an Option that sets markdown configuration.
func WithMarkdownConfig(markdown markdown.Config) Option {
	return func(cfg *Config) {
		cfg.Markdown = markdown
	}
}

// WithMarkdownImageStorage sets Config.MarkdownImageStorage.
func WithMarkdownImageStorage(storage storageapi.Service) Option {
	return func(cfg *Config) {
		cfg.MarkdownImageStorage = storage
	}
}

// WithClipboard returns an Option that sets the clipboard.
func WithClipboard(clip clipboard.Register) Option {
	return func(cfg *Config) {
		cfg.Clipboard = clip
	}
}

// WithComments returns an Option that sets language-specific comment config.
func WithComments(comments CommentConfig) Option {
	return func(cfg *Config) {
		cfg.Comments = maps.Clone(comments)
	}
}

// WithCommandFallbacks returns an Option that sets the command fallback map
// consulted when a dispatched command has no registered handler.
func WithCommandFallbacks(f map[string]FallbackPrompter) Option {
	return func(cfg *Config) {
		cfg.CommandFallbacks = f
	}
}

// WithPackageManager returns an Option that sets the package manager
// for the syntax tree parser.
func WithPackageManager(pkg syntax.PkgManager) Option {
	return func(cfg *Config) {
		cfg.PkgManager = pkg
	}
}

// WithCommandKey returns an Option that defines what key triggers the editor's
// command mode.
func WithCommandKey(event term.KeyComb) Option {
	return func(cfg *Config) {
		cfg.CommandEvent = event
	}
}

// WithCommandHistoryKey returns an Option that defines what key toggles
// the command prompt between the command list and the command history.
func WithCommandHistoryKey(event term.KeyComb) Option {
	return func(cfg *Config) {
		cfg.CommandHistoryKey = event
	}
}

// WithTabBarOffset defines the x offset for
// rendering the tab bar.
func WithTabBarOffset(offset int) Option {
	return func(cfg *Config) {
		cfg.TabBarOffset = offset
	}
}

// WithRightInset reserves a column of the given width in cells to the
// right of the window manager.
func WithRightInset(cells int) Option {
	return func(cfg *Config) {
		cfg.RightInset = cells
	}
}

// WithTabBarHeight defines the height of the tab bar.
func WithTabBarHeight(height int) Option {
	return func(cfg *Config) {
		cfg.TabBarHeight = height
	}
}

// WithTabNameSeparator defines an alternate separator
// of tab names. By default it's two spaces.
func WithTabNameSeparator(sep string) Option {
	return func(cfg *Config) {
		cfg.TabNameSeparator = sep
	}
}

// WithWallpaper sets the starting buffer default text wallpaper.
func WithWallpaper(wallpaper browser.Wallpaper) Option {
	return func(cfg *Config) {
		cfg.Wallpaper = wallpaper
	}
}

// WithDropTarget styles the veil drawn over the window under the cursor
// while files are dragged over the browser, the messages centered in it,
// and how those messages are styled. Labels are keyed by the target
// tab's URI scheme; the empty key is the fallback.
func WithDropTarget(
	attr, labelAttr term.Attributes, labels map[string]string,
) Option {
	return func(cfg *Config) {
		cfg.Config.DropTargetAttr = attr
		cfg.Config.DropTargetLabelAttr = labelAttr
		cfg.Config.DropTargetLabels = labels
	}
}

// WithFrameUnion defines whether the frames should be unioned or not.
// By default is true if the configuration given to WithWindowManagerConfig
// sets Frame to true.
func WithFrameUnion(frameUnion bool) Option {
	return func(cfg *Config) {
		cfg.Config.FrameUnion = frameUnion
	}
}

// WithTabsClickCallback sets a callback to be called every time the top tabs bar
// is clicked.
func WithTabsClickCallback(fn func(int) bool) Option {
	return func(cfg *Config) {
		cfg.Config.OnTabsClick = fn
	}
}

// WithFrameUnionCharSet configures the characters used to draw the frame union
// between the browser tabs and the window manager.
func WithFrameUnionCharSet(cs component.FrameUnionCharSet) Option {
	return func(cfg *Config) {
		cfg.FrameUnionCharSet = cs
	}
}

// WithWindowManagerConfig returns an Option that defines
// the underlying's WindowManager initialization configuration.
// See handler.WindowManagerConfig for more info. If this option is not passed
// DefaultWindowManagerConfig is utilized.
func WithWindowManagerConfig(config handler.WindowManagerConfig) Option {
	return func(cfg *Config) {
		cfg.WindowManagerConfig = config
	}
}

// WithNotifications returns an Option that configures
// a Component's notifications.
func WithNotifications(n browser.Notifications) Option {
	return func(cfg *Config) {
		cfg.Notifications = n
	}
}

// WithFocusTabAttr returns an Option that configures the attributes of a
// Components's tab in focus.
func WithFocusTabAttr(attr, iconAttr term.Attributes) Option {
	return func(cfg *Config) {
		cfg.FocusTabAttr = attr
		cfg.FocusTabIconAttr = iconAttr
	}
}

// WithNonFocusTabAttr returns an Option that configures the attributes of a
// Components's tabs that are not in focus.
func WithNonFocusTabAttr(attr, iconAttr term.Attributes) Option {
	return func(cfg *Config) {
		cfg.NonFocusTabAttr = attr
		cfg.NonFocusTabIconAttr = iconAttr
	}
}

// WithFocusTabHighlightAttr returns an Option that configures the attributes
// of the highlight rune drawn on top of the focused tab.
func WithFocusTabHighlightAttr(attr term.Attributes) Option {
	return func(cfg *Config) {
		cfg.FocusTabHighlightAttr = attr
	}
}

// WithFocusTabHighlightChar returns an Option that configures the rune drawn
// on top of the focused tab.
func WithFocusTabHighlightChar(r rune) Option {
	return func(cfg *Config) {
		cfg.FocusTabHighlightChar = r
	}
}

// WithTabImages returns an Option that names the images drawn under the
// tabs, as browser.Config.TabImages does.
func WithTabImages(images browser.TabImages) Option {
	return func(cfg *Config) {
		cfg.TabImages = images
	}
}

// WithFocusTabHighlightGraphics returns an Option that names the images
// drawn over the highlight on top of the focused tab, as
// browser.Config.FocusTabHighlightGraphics does.
func WithFocusTabHighlightGraphics(g tcomponent.LineGraphics) Option {
	return func(cfg *Config) {
		cfg.FocusTabHighlightGraphics = g
	}
}

// WithHoverTabAttr returns an Option that configures the attributes of
// the tab under the pointer, as browser.Config.HoverTabAttr does.
func WithHoverTabAttr(attr term.Attributes) Option {
	return func(cfg *Config) {
		cfg.HoverTabAttr = attr
	}
}

// WithTabSounds returns an Option that names the sounds the tabs play
// through player, as browser.Config.TabSounds does.
func WithTabSounds(names handler.TabSounds, player sounds.Player) Option {
	return func(cfg *Config) {
		cfg.TabSounds = names
		cfg.SoundPlayer = player
	}
}

// WithTabOverrideIcon returns an Option that forces every tab icon
// rendered by the browser to r. A zero rune disables the override and
// keeps the per-source icons supplied by callers of NewTab.
func WithTabOverrideIcon(r rune) Option {
	return func(cfg *Config) {
		cfg.Config.TabOverrideIcon = r
	}
}

// WithCommandKeyBinding maps key to issue cmd.
func WithCommandKeyBinding(key term.KeyComb, cmdAndArgs [][]string) Option {
	return func(cfg *Config) {
		sum := term.KeyComb{Mod: key.Mod, Ch: key.Ch, Key: key.Key}
		cfg.CommandKeyBindings[sum] = cmdAndArgs
	}
}

// WithCommandMaxHistory sets the max command history to store for searching back through it.
func WithCommandMaxHistory(max int) Option {
	return func(cfg *Config) {
		cfg.CommandMaxHistory = max
	}
}

// WithShellMaxHistory sets the max history to retain for the companion shell.
func WithShellMaxHistory(max int) Option {
	return func(cfg *Config) {
		cfg.ShellMaxHistory = max
	}
}

// WithCommandSequenceBinding configures an editor to trigger
// cmd when key sequence is pressed.
func WithCommandSequenceBinding(sequence handler.Sequence, cmdsAndArgs [][]string) Option {
	return func(cfg *Config) {
		seq := handler.Sequence{
			First: term.KeyComb{
				Mod: sequence.First.Mod,
				Ch:  sequence.First.Ch,
				Key: sequence.First.Key,
			},
			Last: term.KeyComb{
				Mod: sequence.Last.Mod,
				Ch:  sequence.Last.Ch,
				Key: sequence.Last.Key,
			},
		}
		cfg.CommandSequenceBindings[seq] = cmdsAndArgs
	}
}

// WithSequencerTimeout configures the time span during which two key events
// can be considered as a sequence.
func WithSequencerTimeout(t time.Duration) Option {
	return func(cfg *Config) {
		cfg.SequencerTimeout = t
	}
}

// WithDirtyTabAttr defines the attributes to use to indicate that
// the buffer in a tab has been modified but not flushed the changes to disk yet.
func WithDirtyTabAttr(attr term.Attributes) Option {
	return func(cfg *Config) {
		cfg.DirtyTabAttr = attr
	}
}

// WithActiveTabShader defines the continuous effect run over the labels
// of tabs whose program reported working via SetTabStatus, and its
// cadence, colour and strength. An empty name disables it; zero fps,
// loop or params keep the catalog defaults.
func WithActiveTabShader(
	name string, fps int, loop time.Duration, params shaderloop.Params,
) Option {
	return func(cfg *Config) {
		cfg.ActiveTabShader = name
		cfg.ActiveTabShaderFPS = fps
		cfg.ActiveTabShaderLoop = loop
		cfg.ActiveTabShaderParams = params
	}
}

// WithActiveTabKage runs sh over working tabs, and outset cells around
// them, in place of the effect WithActiveTabShader names, which plays
// instead where sh cannot run, and reports the errors of sh to onError as
// it runs.
func WithActiveTabKage(sh gshader.Shader, outset int, onError func(error)) Option {
	return func(cfg *Config) {
		cfg.ActiveTabKage = sh
		cfg.ActiveTabKageOutset = outset
		cfg.ActiveTabKageOnError = onError
	}
}

// WithTabStatusConfig styles the tab decorations that reflect the
// status a tab's program reported via SetTabStatus.
func WithTabStatusConfig(c browser.TabStatusConfig) Option {
	return func(cfg *Config) {
		cfg.TabStatus = c
	}
}

// WithOnTabStatus registers fn to be called on the host event loop
// whenever a tab's status changes, with the status the tab had before
// and the one it has now. A tab removed with a status reports a change
// to idle.
func WithOnTabStatus(
	fn func(uri workspaceapi.URI, prev, status programstatus.Summary),
) Option {
	return func(cfg *Config) {
		cfg.OnTabStatus = fn
	}
}

// WithOnTabRemoved registers fn to be called on the host event loop
// once a tab is removed, before WithOnTabStatus reports the loss of its
// status, if it had one.
func WithOnTabRemoved(fn func(uri workspaceapi.URI)) Option {
	return func(cfg *Config) {
		cfg.OnTabRemoved = fn
	}
}

// WithOnContentSeen registers fn to be called on the host event loop
// each time the user comes to see the focus window, with what it shows,
// as browser.Config.OnContentSeen describes.
func WithOnContentSeen(fn func(content browserapi.Handler)) Option {
	return func(cfg *Config) {
		cfg.OnContentSeen = fn
	}
}

// WithCommandOverlayConfig defines the command overlay interface properties.
func WithCommandOverlayConfig(c CommandOverlayConfig) Option {
	return func(cfg *Config) {
		cfg.CommandOverlay = c
	}
}

// Deprecated: this should not be used other than in tests.
func WithFloatingNoMaxSize(val bool) Option { //nolint:revive
	return func(cfg *Config) {
		cfg.NoMaxSize = val
	}
}

// WithCommandAliases defines command aliases.
func WithCommandAliases(aliases map[string]CommandAlias) Option {
	return func(cfg *Config) {
		cfg.CommandAliases = aliases
	}
}

// WithPromptConfig sets the Components's prompt properties.
func WithPromptConfig(c browser.PromptConfig) Option {
	return func(cfg *Config) {
		cfg.Config.PromptConfig = c
	}
}

// WithIconSet sets the Components's file icons.
func WithIconSet(icons IconSet) Option {
	return func(cfg *Config) {
		cfg.Icons = icons
	}
}

// WithFileExplorer sets the :fexplorer tree configuration.
func WithFileExplorer(explorer FileExplorerConfig) Option {
	return func(cfg *Config) {
		cfg.FileExplorer = explorer
	}
}

// WithEventPublisher sets the Component's event publisher
// The given function must be safe for concurrent use.
func WithEventPublisher(f func(term.Event) bool) Option {
	return func(cfg *Config) {
		cfg.EventPublisher = f
	}
}

// WithOpenRouter sets the Component's open router.
func WithOpenRouter(r OpenRouter) Option {
	return func(cfg *Config) {
		cfg.OpenRouter = r
	}
}

// WithOnLinkClick sets Config.OnLinkClick.
func WithOnLinkClick(fn func(*url.URL) bool) Option {
	return func(cfg *Config) {
		cfg.OnLinkClick = fn
	}
}

// WithOpenURL sets Config.OpenURL.
func WithOpenURL(fn func(*url.URL) error) Option {
	return func(cfg *Config) {
		cfg.OpenURL = fn
	}
}

// WithEnvSource installs an EnvSource consulted during command
// dispatch when expanding $VAR / ${VAR} references in alias bodies
// and dispatched argv. Unknown names fall back to os.Getenv. Passing
// a nil source disables Rune-side overrides entirely.
func WithEnvSource(env cmdenv.Source) Option {
	return func(cfg *Config) {
		cfg.EnvSource = env
	}
}

// WithStreamingOpen enables the async streaming file-open path. When
// set, OpenFileTab returns a lightweight read-only streaming handler
// immediately and runs the workspace.Load on a background goroutine,
// swapping in the real editor handler when the load completes. The
// default is false (synchronous open) so existing test fixtures and
// integrations continue to behave as before.
func WithStreamingOpen(on bool) Option {
	return func(cfg *Config) {
		cfg.StreamingOpen = on
	}
}

// ValidateCommandAliases validates that the given command aliases configuration
// doesn't contain any self-referencing aliases.
func ValidateCommandAliases(aliases map[string]CommandAlias) error {
	for alias := range aliases {
		if isErr := exploreAlias(aliases, alias, make(map[string]struct{})); isErr {
			return fmt.Errorf("alias cycle detected: '%s'", alias)
		}
	}
	return nil
}

func exploreAlias(
	aliases map[string]CommandAlias, exploringAlias string,
	origins map[string]struct{},
) bool {
	origins[exploringAlias] = struct{}{}
	for _, target := range aliases[exploringAlias].Commands {
		if _, seenInPath := origins[target]; seenInPath {
			return true
		}
		if _, isAlias := aliases[target]; !isAlias {
			continue
		}
		copyOrigins := make(map[string]struct{}, len(origins)+1)
		maps.Copy(copyOrigins, origins)
		if isErr := exploreAlias(aliases, target, copyOrigins); isErr {
			return true
		}
	}
	return false
}

type nopPkgManager struct {
}

func (t nopPkgManager) LibDir(ctx context.Context, id string) (
	iterator.Iterator[string], error,
) {
	return nil, storageapi.ErrNotFound
}
