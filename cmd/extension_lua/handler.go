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

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/repl"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/extension/langext"
	"unstable.build/rune/internal/ide/idelsp/lspcmd"
)

// luaCommandName names both the console and the command-prompt command,
// which live in separate registries.
const luaCommandName = "lua"

const (
	runtimeKey = "Lua.runtime.version"
	globalsKey = "Lua.diagnostics.globals"
)

// luaFileScanDepth and maxLuaFiles bound the scans for Lua files, so a
// deep tree cannot stall the console.
const (
	luaFileScanDepth = 8
	maxLuaFiles      = 1000
)

var luaSubcommandNames = []string{
	"addon", "check", "config", "ffi", "fmt", "globals", "help", "host", "library",
	"lint", "restart", "rocks", "run", "runtime", "status", "syntax-tree", "test", "version",
}

var luaManual = textapi.CommandManual{
	Name:     luaCommandName,
	Summary:  "Set up Lua projects for the program they run in, and check, format, lint, test and run them.",
	Synopsis: "<command> [<args>]",
	Commands: []textapi.CommandManual{
		{Name: "status", Summary: "Show the project's language server, Lua version, libraries, globals, hosts and tools."},
		{Name: "runtime", Summary: "Show or set the Lua version the project targets.",
			Synopsis: "[5.1|5.2|5.3|5.4|5.5|luajit]"},
		{Name: "globals", Summary: "List, add or remove the globals the host program defines.",
			Synopsis: "[add|remove <name>...]"},
		{Name: "library", Summary: "List, add or remove directories of type stubs.",
			Synopsis: "[add|remove <dir>...]"},
		{Name: "host", Summary: "List the host programs the language server knows, or apply one's API and settings.",
			Synopsis: "[<name>]"},
		{Name: "addon", Summary: "List, install or remove host libraries from the LLS-Addons collection.",
			Synopsis: "list | install <name> | remove <name>"},
		{Name: "config", Summary: "Show the project's .luarc.json, or get or set a Lua.* setting.",
			Synopsis: "[<key> [<json value>]]"},
		{Name: "ffi", Summary: "Generate type stubs from the ffi.cdef declarations of a LuaJIT project.",
			Synopsis: "reload"},
		{Name: "syntax-tree", Summary: "Show the language server's syntax tree of a file.", Synopsis: "[<file>]"},
		{Name: "check", Summary: "Report the language server's warnings and errors for a directory or file.",
			Synopsis: "[<path>]"},
		{Name: "fmt", Summary: "Format the project with StyLua.", Synopsis: "[<args>]"},
		{Name: "lint", Summary: "Lint the project with selene.", Synopsis: "[<args>]"},
		{Name: "test", Summary: "Run the project's tests with busted.", Synopsis: "[<args>]"},
		{Name: "run", Summary: "Run a file with an interpreter for the project's Lua version.",
			Synopsis: "<file> [<args>]"},
		{Name: "rocks", Summary: "Run LuaRocks in the project.", Synopsis: "<args>"},
		{Name: "restart", Summary: "Restart the Lua language servers."},
		{Name: "version", Summary: "Show the versions of the language server, StyLua, selene and lua-debug."},
	},
}

// luaScopeNote says which project a subcommand works on, which the
// synopses cannot.
const luaScopeNote = "A subcommand works on the project of the focused Lua file: the nearest " +
	"directory above it with a `.luarc.json` or another Lua project file, else the workspace root. " +
	"Paths are relative to the workspace root."

var errNoServer = errors.New("no lua-language-server found; install the lua package, add it to PATH, " +
	"or set extensions.lua.config.lsp_path")

// luaHandler runs the `lua` console command.
type luaHandler struct {
	exec    workspaceapi.Executor
	fs      workspaceapi.FileSystem
	ws      workspace
	cwd     string
	focus   *focusTracker
	luals   lualsClient
	addons  addonStore
	debug   string
	state   string
	server  func(ctx context.Context) string
	tool    func(ctx context.Context, name string) string
	nvim    func(ctx context.Context) bool
	restart func(ctx context.Context) error
}

var _ textapi.REPLHandler = (*luaHandler)(nil)

// luaHandlerConfig groups the dependencies of the console handler.
// server and tool resolve executables lazily, so one installed after the
// workspace opened is still found; nvim reports whether Neovim is on the
// workspace host.
type luaHandlerConfig struct {
	exec    workspaceapi.Executor
	ws      workspace
	focus   *focusTracker
	luals   lualsClient
	dataDir string
	server  func(ctx context.Context) string
	tool    func(ctx context.Context, name string) string
	nvim    func(ctx context.Context) bool
	restart func(ctx context.Context) error
}

// newLuaHandler builds the `lua` console command. cfg.focus must be the
// tracker subscribed to the editor's focus events.
func newLuaHandler(cfg luaHandlerConfig) (textapi.CommandManual, textapi.REPLHandler) {
	if cfg.focus == nil {
		panic("newLuaHandler: a focus tracker is required")
	}
	h := &luaHandler{
		exec:    cfg.exec,
		fs:      cfg.ws.fs,
		ws:      cfg.ws,
		cwd:     cfg.ws.root.Dir,
		focus:   cfg.focus,
		luals:   cfg.luals,
		debug:   luaDebugDir(cfg.dataDir),
		state:   lualsStateDir(cfg.dataDir),
		server:  cfg.server,
		tool:    cfg.tool,
		nvim:    cfg.nvim,
		restart: cfg.restart,
	}
	h.addons = addonStore{fs: h.fs, stateDir: h.state, git: h.git}
	return luaManual, h
}

func (h *luaHandler) HandleCommand(
	ctx context.Context, cmd repl.Command, _ repl.ProgressWriter,
) (iterator.Iterator[component.Responsive], error) {
	if len(cmd.Args) == 0 {
		return markdownOutput(usageMarkdown(luaManual)), nil
	}
	sub, args := cmd.Args[0], cmd.Args[1:]
	switch sub {
	case "help":
		return h.Help(ctx, args)
	case "status":
		return h.status(ctx)
	case "runtime":
		return h.runtime(ctx, args)
	case "globals":
		return h.listSetting(ctx, globalsKey, "globals", args)
	case "library":
		return h.listSetting(ctx, libraryKey, "library", args)
	case "host":
		return h.host(ctx, args)
	case "addon":
		return h.addon(ctx, args)
	case "config":
		return h.config(ctx, args)
	case "ffi":
		return h.ffi(ctx, args)
	case "syntax-tree":
		return h.syntaxTree(ctx, args)
	case "check":
		return h.check(ctx, args)
	case "fmt":
		return h.runTool(ctx, "stylua", "StyLua", args)
	case "lint":
		return h.runTool(ctx, "selene", "selene", args)
	case "test":
		return h.test(ctx, args)
	case "run":
		return h.runFile(ctx, args)
	case "rocks":
		return h.rocks(ctx, args)
	case "restart":
		if err := h.restart(ctx); err != nil {
			return nil, err
		}
		return markdownOutput("Restarted the Lua language servers."), nil
	case "version":
		return h.version(ctx)
	}
	return nil, fmt.Errorf("unknown command: %s", sub)
}

// scope returns the project root of the Lua file focused last, else the
// workspace root.
func (h *luaHandler) scope() langext.Root {
	if uri, ok := h.focus.lastFile(); ok {
		return h.ws.projectRoot(uri)
	}
	return h.ws.root
}

func (h *luaHandler) status(ctx context.Context) (iterator.Iterator[component.Responsive], error) {
	root := h.scope()
	server := h.server(ctx)
	var b strings.Builder
	fmt.Fprintf(&b, "### Lua project `%s`\n\n", h.rel(root.Dir))
	if server == "" {
		b.WriteString("- **Language server:** not found\n")
	} else {
		fmt.Fprintf(&b, "- **Language server:** `%s` %s\n", server, h.versionOf(ctx, server, "--version"))
	}
	if runtime, err := h.runtimeOf(ctx, root); err != nil {
		fmt.Fprintf(&b, "- **Settings:** %v\n", err)
	} else {
		fmt.Fprintf(&b, "- **Runtime:** %s\n", runtime)
		library, _ := h.luals.getList(ctx, root, libraryKey)
		globals, _ := h.luals.getList(ctx, root, globalsKey)
		fmt.Fprintf(&b, "- **Libraries:** %s\n", codeList(library))
		fmt.Fprintf(&b, "- **Globals:** %s\n", codeList(globals))
		fmt.Fprintf(&b, "- **Hosts:** %s\n", codeList(appliedHosts(h.hosts(ctx, server), library)))
	}
	for _, t := range []struct{ name, label string }{{"stylua", "StyLua"}, {"selene", "selene"}} {
		fmt.Fprintf(&b, "- **%s:** %s\n", t.label, pathOrMissing(h.tool(ctx, t.name)))
	}
	debugger := ""
	if h.debug != "" && isFile(h.fs, filepath.Join(h.debug, "bin", "lua-debug")) {
		debugger = h.debug
	}
	fmt.Fprintf(&b, "- **lua-debug:** %s\n", pathOrMissing(debugger))
	return markdownOutput(b.String()), nil
}

func (h *luaHandler) runtime(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	root := h.scope()
	switch len(args) {
	case 0:
		runtime, err := h.runtimeOf(ctx, root)
		if err != nil {
			return nil, err
		}
		return markdownOutput(fmt.Sprintf("`%s` targets %s.", h.rel(root.Dir), runtime)), nil
	case 1:
		setting, ok := runtimeSetting(args[0])
		if !ok {
			return nil, fmt.Errorf("unknown Lua version %q; use one of %s", args[0], strings.Join(runtimeArgs(), ", "))
		}
		if err := h.luals.setConfig(ctx, root, configChange{Key: runtimeKey, Action: "set", Value: setting}); err != nil {
			return nil, err
		}
		return markdownOutput(fmt.Sprintf("`%s` now targets %s.", h.rel(root.Dir), setting)), nil
	}
	return nil, fmt.Errorf("usage: %s runtime [%s]", luaCommandName, strings.Join(runtimeArgs(), "|"))
}

// runtimeOf returns root's Lua.runtime.version.
func (h *luaHandler) runtimeOf(ctx context.Context, root langext.Root) (string, error) {
	raw, err := h.luals.getConfig(ctx, root, runtimeKey)
	if err != nil {
		return "", err
	}
	var runtime string
	if err := json.Unmarshal(raw, &runtime); err != nil || runtime == "" {
		return defaultRuntime, nil
	}
	return runtime, nil
}

// listSetting lists, or edits, a list setting such as the globals or
// the library.
func (h *luaHandler) listSetting(
	ctx context.Context, key, sub string, args []string,
) (iterator.Iterator[component.Responsive], error) {
	root := h.scope()
	if len(args) == 0 {
		list, err := h.luals.getList(ctx, root, key)
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return markdownOutput(fmt.Sprintf("`%s` of `%s` is empty.", key, h.rel(root.Dir))), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "### `%s` of `%s`\n\n", key, h.rel(root.Dir))
		for _, v := range list {
			fmt.Fprintf(&b, "- `%s`\n", v)
		}
		return markdownOutput(b.String()), nil
	}
	values := args[1:]
	if len(values) == 0 || (args[0] != "add" && args[0] != "remove") {
		return nil, fmt.Errorf("usage: %s %s [add|remove <value>...]", luaCommandName, sub)
	}
	if key == libraryKey {
		for i, v := range values {
			values[i] = libraryEntry(v)
		}
	}
	if args[0] == "add" {
		changes := make([]configChange, len(values))
		for i, v := range values {
			changes[i] = configChange{Key: key, Action: "add", Value: v}
		}
		if err := h.luals.setConfig(ctx, root, changes...); err != nil {
			return nil, err
		}
		return markdownOutput(fmt.Sprintf("Added %s to `%s` of `%s`.", codeList(values), key, h.rel(root.Dir))), nil
	}
	removed, err := h.luals.removeFromList(ctx, root, key, values)
	if err != nil {
		return nil, err
	}
	if len(removed) == 0 {
		return markdownOutput(fmt.Sprintf("`%s` of `%s` has none of %s.", key, h.rel(root.Dir), codeList(values))), nil
	}
	return markdownOutput(fmt.Sprintf("Removed %s from `%s` of `%s`.", codeList(removed), key, h.rel(root.Dir))), nil
}

// libraryEntry is the Lua.workspace.library value for a directory
// argument. A relative directory stays relative, which LuaLS resolves
// against the project root, so .luarc.json stays portable.
func libraryEntry(dir string) string {
	if strings.Contains(dir, "${") || filepath.IsAbs(dir) {
		return dir
	}
	return filepath.ToSlash(filepath.Clean(dir))
}

// hosts lists every host that can be applied: LuaLS's built-in
// libraries, the installed addons and, with nvim on the workspace host,
// Neovim.
func (h *luaHandler) hosts(ctx context.Context, server string) []luaHost {
	hosts := builtinHosts(h.fs, server)
	hosts = append(hosts, addonHosts(h.fs, h.addons.installDir())...)
	if h.nvim(ctx) {
		hosts = append(hosts, nvimHost())
	}
	sortHosts(hosts)
	return hosts
}

func (h *luaHandler) host(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	if len(args) > 1 {
		return nil, fmt.Errorf("usage: %s host [<name>]", luaCommandName)
	}
	root := h.scope()
	hosts := h.hosts(ctx, h.server(ctx))
	if len(args) == 0 {
		if len(hosts) == 0 {
			return markdownOutput("No host libraries found. Install the lua package, or install one with " +
				"`" + luaCommandName + " addon install <name>`."), nil
		}
		library, _ := h.luals.getList(ctx, root, libraryKey)
		applied := appliedHosts(hosts, library)
		var b strings.Builder
		b.WriteString("### Hosts\n\n")
		for _, host := range hosts {
			fmt.Fprintf(&b, "- `%s`", host.name)
			if host.title != "" && host.title != host.name {
				fmt.Fprintf(&b, " %s", host.title)
			}
			if slices.Contains(applied, host.name) {
				b.WriteString(" (applied)")
			}
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "\n`%s host <name>` applies one to `%s`.\n", luaCommandName, h.rel(root.Dir))
		return markdownOutput(b.String()), nil
	}
	host, ok := findHost(hosts, args[0])
	if !ok {
		return nil, fmt.Errorf("unknown host %q; `%s host` lists them", args[0], luaCommandName)
	}
	if err := h.luals.setConfig(ctx, root, host.changes...); err != nil {
		return nil, err
	}
	return markdownOutput(fmt.Sprintf("Applied `%s` to `%s`.", host.name, h.rel(root.Dir))), nil
}

func (h *luaHandler) addon(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	usage := fmt.Errorf("usage: %s addon list | install <name> | remove <name>", luaCommandName)
	if len(args) == 0 || (args[0] == "list") != (len(args) == 1) {
		return nil, usage
	}
	if h.state == "" {
		return nil, errors.New("addons need Rune's data directory on the workspace host, which is unknown")
	}
	root := h.scope()
	switch args[0] {
	case "list":
		if err := h.addons.sync(ctx); err != nil {
			return nil, err
		}
		addons, err := h.addons.list()
		if err != nil {
			return nil, err
		}
		installed := h.addons.installed()
		var b strings.Builder
		b.WriteString("### LLS-Addons\n\n")
		for _, a := range addons {
			fmt.Fprintf(&b, "- `%s`", a.name)
			if a.title != "" && a.title != a.name {
				fmt.Fprintf(&b, " %s", a.title)
			}
			if slices.Contains(installed, a.name) {
				b.WriteString(" (installed)")
			}
			if a.description != "" {
				fmt.Fprintf(&b, "\n  %s", a.description)
			}
			b.WriteByte('\n')
		}
		return markdownOutput(b.String()), nil
	case "install":
		if err := h.addons.sync(ctx); err != nil {
			return nil, err
		}
		host, err := h.addons.install(ctx, args[1])
		if err != nil {
			return nil, err
		}
		if err := h.luals.setConfig(ctx, root, host.changes...); err != nil {
			return nil, fmt.Errorf("installed addon %s, but could not apply it: %w", host.name, err)
		}
		return markdownOutput(fmt.Sprintf("Installed addon `%s` and applied it to `%s`.", host.name, h.rel(root.Dir))), nil
	case "remove":
		library, err := h.addons.remove(args[1])
		if err != nil {
			return nil, err
		}
		if _, err := h.luals.removeFromList(ctx, root, libraryKey, []string{library}); err != nil {
			return nil, fmt.Errorf("removed addon %s, but could not drop it from %s: %w", args[1], libraryKey, err)
		}
		return markdownOutput(fmt.Sprintf("Removed addon `%s`.", args[1])), nil
	}
	return nil, usage
}

func (h *luaHandler) config(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	root := h.scope()
	if len(args) == 0 {
		for _, name := range []string{".luarc.jsonc", ".luarc.json"} {
			p := filepath.Join(root.Dir, name)
			data, err := readFile(h.fs, p)
			if err != nil {
				continue
			}
			return markdownOutput(fmt.Sprintf("`%s`:\n\n```json\n%s\n```", h.rel(p),
				strings.TrimRight(string(data), "\n"))), nil
		}
		return markdownOutput(fmt.Sprintf("`%s` has no `.luarc.json`.", h.rel(root.Dir))), nil
	}
	key := args[0]
	if !strings.HasPrefix(key, "Lua.") {
		key = "Lua." + key
	}
	if len(args) == 1 {
		raw, err := h.luals.getConfig(ctx, root, key)
		if err != nil {
			return nil, err
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, fmt.Errorf("decode %s: %w", key, err)
		}
		pretty, _ := json.MarshalIndent(v, "", "  ")
		return markdownOutput(fmt.Sprintf("`%s`:\n\n```json\n%s\n```", key, pretty)), nil
	}
	text := strings.Join(args[1:], " ")
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		value = text
	}
	if err := h.luals.setConfig(ctx, root, configChange{Key: key, Action: "set", Value: value}); err != nil {
		return nil, err
	}
	return markdownOutput(fmt.Sprintf("Set `%s` of `%s`.", key, h.rel(root.Dir))), nil
}

func (h *luaHandler) ffi(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	if len(args) != 1 || args[0] != "reload" {
		return nil, fmt.Errorf("usage: %s ffi reload", luaCommandName)
	}
	root := h.scope()
	runtime, err := h.runtimeOf(ctx, root)
	if err != nil {
		return nil, err
	}
	if runtime != "LuaJIT" {
		return markdownOutput(fmt.Sprintf("FFI stubs are generated only for LuaJIT projects, and `%s` targets %s. "+
			"Run `%s runtime luajit` first.", h.rel(root.Dir), runtime, luaCommandName)), nil
	}
	if _, err := h.luals.command(ctx, root, "lua.reloadFFIMeta"); err != nil {
		return nil, err
	}
	return markdownOutput(fmt.Sprintf("Generated FFI stubs for `%s`.", h.rel(root.Dir))), nil
}

func (h *luaHandler) syntaxTree(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	if len(args) > 1 {
		return nil, fmt.Errorf("usage: %s syntax-tree [<file>]", luaCommandName)
	}
	var uri workspaceapi.URI
	if len(args) == 1 {
		p, err := h.resolvePath(args[0])
		if err != nil {
			return nil, err
		}
		if uri, err = h.fs.URI(p); err != nil {
			return nil, err
		}
	} else {
		var ok bool
		if uri, ok = h.focus.lastFile(); !ok {
			return nil, fmt.Errorf("no Lua file focused; usage: %s syntax-tree <file>", luaCommandName)
		}
	}
	tree, err := h.luals.psiView(ctx, h.ws.projectRoot(uri), lspcmd.URIToLSP(uri))
	if err != nil {
		return nil, err
	}
	if tree == nil {
		return nil, fmt.Errorf("the Lua language server has not loaded %s", h.rel(uri.Path()))
	}
	var b strings.Builder
	writeTree(&b, *tree, 0)
	return markdownOutput(fmt.Sprintf("`%s`:\n\n```\n%s```", h.rel(uri.Path()), b.String())), nil
}

func writeTree(b *strings.Builder, n psiNode, depth int) {
	fmt.Fprintf(b, "%s%s\n", strings.Repeat("  ", depth), n.Name)
	for _, c := range n.Children {
		writeTree(b, c, depth+1)
	}
}

// checkDiagnostic is one finding in lua-language-server --check's JSON
// report.
type checkDiagnostic struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Severity int    `json:"severity"`
	Range    struct {
		Start struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"start"`
	} `json:"range"`
}

var severityNames = map[int]string{1: "Error", 2: "Warning", 3: "Information", 4: "Hint"}

func (h *luaHandler) check(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	if len(args) > 1 {
		return nil, fmt.Errorf("usage: %s check [<path>]", luaCommandName)
	}
	root := h.scope()
	target := root.Dir
	if len(args) == 1 {
		var err error
		if target, err = h.resolvePath(args[0]); err != nil {
			return nil, err
		}
	}
	server := h.server(ctx)
	if server == "" {
		return nil, errNoServer
	}
	dir := h.state
	if dir == "" {
		dir = "/tmp"
	} else if err := h.fs.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	report := filepath.Join(dir, fmt.Sprintf("check-%d.json", time.Now().UnixNano()))
	defer func() { _ = h.fs.Remove(report) }()
	// The server exits non-zero when it finds problems; the report says
	// whether it ran.
	out, runErr := h.run(ctx, h.cwd, h.lualsEnv(), server, "--check="+target, "--check_format=json",
		"--check_out_path="+report, "--checklevel=Warning")
	data, err := readFile(h.fs, report)
	if err != nil {
		if runErr != nil {
			return nil, runErr
		}
		return nil, fmt.Errorf("lua-language-server --check wrote no report:\n%s", out)
	}
	var files map[string][]checkDiagnostic
	if json.Unmarshal(data, &files) != nil || len(files) == 0 {
		return markdownOutput(fmt.Sprintf("No problems in `%s`.", h.rel(target))), nil
	}
	uris := make([]string, 0, len(files))
	for uri := range files {
		uris = append(uris, uri)
	}
	slices.Sort(uris)
	var b strings.Builder
	fmt.Fprintf(&b, "### Problems in `%s`\n\n", h.rel(target))
	for _, uri := range uris {
		path := strings.TrimPrefix(uri, "file://")
		if u, err := workspaceapi.ParseURI(uri); err == nil {
			path = u.Path()
		}
		for _, d := range files[uri] {
			fmt.Fprintf(&b, "- `%s:%d:%d` **%s** `%s`: %s\n", h.display(path), d.Range.Start.Line+1,
				d.Range.Start.Character+1, severityNames[d.Severity], d.Code, d.Message)
		}
	}
	return markdownOutput(b.String()), nil
}

// lualsEnv redirects the generated meta and logs of a LuaLS run, as the
// language server's own initialize params do.
func (h *luaHandler) lualsEnv() []string {
	if h.state == "" {
		return nil
	}
	return []string{
		"RUNE_LUALS_METAPATH=" + filepath.Join(h.state, "meta"),
		"RUNE_LUALS_LOGPATH=" + filepath.Join(h.state, "log"),
	}
}

// runTool runs StyLua or selene at the project root, on the whole project
// unless args say otherwise.
func (h *luaHandler) runTool(
	ctx context.Context, name, label string, args []string,
) (iterator.Iterator[component.Responsive], error) {
	bin := h.tool(ctx, name)
	if bin == "" {
		return nil, fmt.Errorf("%s is not installed; install the lua package or add %s to PATH", label, name)
	}
	if len(args) == 0 {
		args = []string{"."}
	}
	root := h.scope()
	out, err := h.run(ctx, root.Dir, nil, bin, args...)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return markdownOutput(fmt.Sprintf("%s found nothing to report in `%s`.", label, h.rel(root.Dir))), nil
	}
	return h.codeOutputIn(root.Dir, out), nil
}

func (h *luaHandler) test(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	root := h.scope()
	bin := filepath.Join(root.Dir, "lua_modules", "bin", "busted")
	if !isFile(h.fs, bin) {
		var err error
		if bin, err = lookPath(ctx, h.exec, "busted"); err != nil {
			return nil, fmt.Errorf("busted is not installed; run `%s rocks install busted`", luaCommandName)
		}
	}
	out, err := h.run(ctx, root.Dir, nil, bin, args...)
	if err != nil {
		return nil, err
	}
	return h.codeOutputIn(root.Dir, out), nil
}

func (h *luaHandler) runFile(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("usage: %s run <file> [<args>]", luaCommandName)
	}
	file, err := h.resolvePath(args[0])
	if err != nil {
		return nil, err
	}
	uri, err := h.fs.URI(file)
	if err != nil {
		return nil, err
	}
	root := h.ws.projectRoot(uri)
	runtime, err := h.runtimeOf(ctx, root)
	if err != nil {
		runtime = defaultRuntime
	}
	interp, err := findInterpreter(ctx, h.exec, h.fs, runtime, h.debug)
	if err != nil {
		return nil, err
	}
	out, err := h.run(ctx, root.Dir, nil, interp, append([]string{file}, args[1:]...)...)
	if err != nil {
		return nil, err
	}
	return h.codeOutputIn(root.Dir, out), nil
}

func (h *luaHandler) rocks(ctx context.Context, args []string) (iterator.Iterator[component.Responsive], error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("usage: %s rocks <args>", luaCommandName)
	}
	bin, err := lookPath(ctx, h.exec, "luarocks")
	if err != nil {
		return nil, errors.New("LuaRocks is not installed on the workspace host")
	}
	root := h.scope()
	out, err := h.run(ctx, root.Dir, nil, bin, args...)
	if err != nil {
		return nil, err
	}
	return h.codeOutputIn(root.Dir, out), nil
}

func (h *luaHandler) version(ctx context.Context) (iterator.Iterator[component.Responsive], error) {
	var b strings.Builder
	server := h.server(ctx)
	if server == "" {
		b.WriteString("- **Language server:** not found\n")
	} else {
		fmt.Fprintf(&b, "- **Language server:** %s (`%s`)\n", h.versionOf(ctx, server, "--version"), server)
	}
	for _, t := range []struct{ name, label string }{{"stylua", "StyLua"}, {"selene", "selene"}} {
		bin := h.tool(ctx, t.name)
		if bin == "" {
			fmt.Fprintf(&b, "- **%s:** not found\n", t.label)
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(h.versionOf(ctx, bin, "--version"), t.name))
		fmt.Fprintf(&b, "- **%s:** %s (`%s`)\n", t.label, v, bin)
	}
	if v := h.debuggerVersion(); v != "" {
		fmt.Fprintf(&b, "- **lua-debug:** %s (`%s`)\n", v, h.debug)
	} else {
		b.WriteString("- **lua-debug:** not installed\n")
	}
	return markdownOutput(b.String()), nil
}

// versionOf returns the trimmed output of bin's version flag, or
// "unknown".
func (h *luaHandler) versionOf(ctx context.Context, bin, flag string) string {
	ctx, cancel := context.WithTimeout(ctx, toolResolutionTimeout)
	defer cancel()
	out, err := commandOutput(ctx, h.exec, bin, flag)
	if err != nil || strings.TrimSpace(out) == "" {
		return "unknown"
	}
	return strings.TrimSpace(out)
}

// debuggerVersion reads the version of the installed lua-debug from its
// package.json.
func (h *luaHandler) debuggerVersion() string {
	if h.debug == "" {
		return ""
	}
	data, err := readFile(h.fs, filepath.Join(h.debug, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(data, &pkg)
	return pkg.Version
}

// git runs git in dir.
func (h *luaHandler) git(ctx context.Context, dir string, args ...string) (string, error) {
	bin, err := lookPath(ctx, h.exec, "git")
	if err != nil {
		return "", errors.New("addons need git on the workspace host")
	}
	return h.run(ctx, dir, nil, bin, args...)
}

// run runs bin in dir and returns its stdout and stderr as one
// transcript, which an error repeats.
func (h *luaHandler) run(ctx context.Context, dir string, env []string, bin string, args ...string) (string, error) {
	label := strings.Join(append([]string{filepath.Base(bin)}, args...), " ")
	if dir != h.cwd {
		label = fmt.Sprintf("%s (in %s)", label, h.display(dir))
	}
	var out lockedBuffer
	ch := make(chan error, 1)
	cmd := workspaceapi.Cmd{
		Path:    bin,
		Args:    args,
		Dir:     dir,
		Env:     env,
		Stdout:  &out,
		Stderr:  &out,
		Watcher: workspaceapi.ChanProcessWatcher(ch),
	}
	if _, err := h.exec.Start(ctx, cmd); err != nil {
		return "", fmt.Errorf("start %s: %w", label, err)
	}
	var runErr error
	select {
	case runErr = <-ch:
	case <-ctx.Done():
		runErr = ctx.Err()
	}
	text := strings.TrimRight(out.String(), "\n")
	if runErr != nil {
		return text, fmt.Errorf("%s: %w\n%s", label, runErr, text)
	}
	return text, nil
}

// resolvePath resolves a path argument against the workspace root, which
// it must stay within.
func (h *luaHandler) resolvePath(p string) (string, error) {
	abs := filepath.Clean(p)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(h.cwd, p)
	}
	if !insideDir(h.cwd, abs) {
		return "", fmt.Errorf("%s is outside the workspace", p)
	}
	return abs, nil
}

// rel names path relative to the workspace root, "." for the root.
func (h *luaHandler) rel(path string) string {
	rel, err := filepath.Rel(h.cwd, path)
	if err != nil {
		return path
	}
	return rel
}

// display names path relative to the workspace root when it is inside
// it, absolutely otherwise.
func (h *luaHandler) display(path string) string {
	if insideDir(h.cwd, path) {
		return h.rel(path)
	}
	return path
}

// codeOutputIn renders the output of a command run in dir, naming the
// project unless it is the workspace root.
func (h *luaHandler) codeOutputIn(dir, out string) iterator.Iterator[component.Responsive] {
	if dir == h.cwd {
		return codeOutput(out)
	}
	return markdownOutput(fmt.Sprintf("In `%s`:\n\n```\n%s\n```", h.rel(dir), out))
}

// Complete offers the subcommands, then their arguments.
func (h *luaHandler) Complete(
	ctx context.Context, _ string, args []string,
) (iterator.Iterator[string], error) {
	if len(args) <= 1 {
		filter := ""
		if len(args) == 1 {
			filter = args[0]
		}
		return iterator.FromSlice(filterNames(luaSubcommandNames, filter)), nil
	}
	sub, rest := args[0], args[1:]
	prefix := rest[len(rest)-1]
	var names []string
	switch {
	case len(rest) == 1 && sub == "runtime":
		names = runtimeArgs()
	case len(rest) == 1 && (sub == "globals" || sub == "library"):
		names = []string{"add", "remove"}
	case len(rest) == 1 && sub == "addon":
		names = []string{"install", "list", "remove"}
	case len(rest) == 2 && sub == "addon" && rest[0] == "install":
		if addons, err := h.addons.list(); err == nil {
			for _, a := range addons {
				names = append(names, a.name)
			}
		}
	case len(rest) == 2 && sub == "addon" && rest[0] == "remove":
		names = h.addons.installed()
	case len(rest) == 1 && sub == "host":
		for _, host := range h.hosts(ctx, h.server(ctx)) {
			names = append(names, host.name)
		}
	case len(rest) == 1 && sub == "ffi":
		names = []string{"reload"}
	case len(rest) == 1 && sub == "help":
		names = luaSubcommandNames
	case len(rest) == 1 && (sub == "run" || sub == "syntax-tree" || sub == "check"):
		names = luaFiles(h.fs, h.cwd)
	}
	return iterator.FromSlice(filterNames(names, prefix)), nil
}

// Help renders the manual for the command tree, descending into
// subcommands named in args.
func (h *luaHandler) Help(
	_ context.Context, args []string,
) (iterator.Iterator[component.Responsive], error) {
	man := luaManual
	for _, a := range args {
		sub, ok := findSubcommand(man, a)
		if !ok {
			break
		}
		man = sub
	}
	return markdownOutput(usageMarkdown(man)), nil
}

// luaFiles lists the .lua files at or below dir, relative to it, skipping
// hidden directories and installed rocks.
func luaFiles(fs workspaceapi.FileSystem, dir string) []string {
	var files []string
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		entries, err := fs.ReadDir(filepath.Join(dir, rel))
		if err != nil {
			return
		}
		for _, e := range entries {
			if len(files) >= maxLuaFiles {
				return
			}
			name := e.Name()
			child := filepath.Join(rel, name)
			switch {
			case e.IsDir():
				if depth < luaFileScanDepth && !strings.HasPrefix(name, ".") &&
					name != "lua_modules" && name != "node_modules" {
					walk(child, depth+1)
				}
			case filepath.Ext(name) == ".lua":
				files = append(files, child)
			}
		}
	}
	walk("", 0)
	slices.Sort(files)
	return files
}

func isFile(fs workspaceapi.FileSystem, path string) bool {
	info, err := fs.Stat(path)
	return err == nil && !info.IsDir()
}

func pathOrMissing(path string) string {
	if path == "" {
		return "not found"
	}
	return "`" + path + "`"
}

func codeList(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "`" + v + "`"
	}
	return strings.Join(quoted, ", ")
}

func codeOutput(text string) iterator.Iterator[component.Responsive] {
	return markdownOutput(fmt.Sprintf("```\n%s\n```", text))
}

// markdownOutput falls back to a plain responsive string when the
// markdown parser rejects the content.
func markdownOutput(content string) iterator.Iterator[component.Responsive] {
	md, err := markdown.New(content)
	if err != nil {
		r := component.NewResponsiveString(content, component.StringResponsiveConfig{})
		return iterator.FromSlice([]component.Responsive{r})
	}
	return iterator.FromSlice([]component.Responsive{md})
}

func filterNames(names []string, prefix string) []string {
	if prefix == "" {
		return names
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if strings.HasPrefix(n, prefix) {
			out = append(out, n)
		}
	}
	return out
}

func findSubcommand(man textapi.CommandManual, name string) (textapi.CommandManual, bool) {
	for _, c := range man.Commands {
		if c.Name == name {
			return c, true
		}
	}
	return textapi.CommandManual{}, false
}

func usageMarkdown(man textapi.CommandManual) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## `%s`\n\n", man.Name)
	if man.Summary != "" {
		fmt.Fprintf(&b, "%s\n\n", man.Summary)
	}
	if man.Synopsis != "" {
		fmt.Fprintf(&b, "**Usage:** `%s %s`\n\n", man.Name, man.Synopsis)
	}
	if len(man.Commands) > 0 {
		b.WriteString("### Subcommands\n\n")
		for _, c := range man.Commands {
			invocation := c.Name
			if c.Synopsis != "" {
				invocation = fmt.Sprintf("%s %s", c.Name, c.Synopsis)
			}
			fmt.Fprintf(&b, "- `%s`\n  %s\n", invocation, c.Summary)
		}
		b.WriteByte('\n')
	}
	b.WriteString(luaScopeNote)
	b.WriteByte('\n')
	return b.String()
}
