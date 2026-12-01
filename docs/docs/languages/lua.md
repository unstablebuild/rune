---
sidebar_position: 10
sidebar_label: Lua (beta)
title: Lua
---

# Lua <span className="badge badge--secondary" style={{fontSize: '0.5em', verticalAlign: 'middle'}}>Beta</span>

Rune ships [Tier 1](./supported.md#support-tiers) Lua support for Lua
5.1 through 5.5 and LuaJIT. Code intelligence comes from
[LuaLS](https://luals.github.io), the Lua language server. Formatting
comes from [StyLua](https://github.com/JohnnyMorganz/StyLua), linting
from [selene](https://github.com/Kampfkarren/selene), and debugging
from [lua-debug](https://github.com/actboy168/lua-debug).

Most Lua code runs inside a host program, such as Neovim, LÖVE,
OpenResty, Defold or a game engine, which decides the Lua version and
defines globals and modules of its own. So besides the usual editing
features, the `lua` console command teaches the language server about
your host: which Lua it runs, which globals it defines, and where the
type stubs for its API live.

## Setup

There is no setup. The `lua` package bundles the language server,
StyLua, selene, and lua-debug with its interpreters, so you need no Lua
installed. Rune picks the language server in this order:

1. The `lsp_path` setting, when you set one.
2. The language server from the `lua` package.
3. A `lua-language-server` on the workspace host's PATH.

To use a language server of your own, point Rune at it in
`config.yaml`:

```yaml tab
extensions:
  lua:
    config:
      lsp_path: "/path/to/lua-language-server"
```

StyLua and selene are found the same way: from the package, else from
PATH.

## How Rune finds your project

A Lua project starts at the folder that holds one of these files:
`.luarc.json`, `.luarc.jsonc`, `.emmyrc.json`, `stylua.toml`,
`.stylua.toml`, `selene.toml`, `.luacheckrc`, `lux.toml`, `.busted`, or
`game.project`.

- **Workspace root.** The language server starts right away when the
  workspace you open has one of those files.
- **Nested projects.** Opening a file starts a server at the nearest
  folder above it that has one. Each project gets its own server, which
  reads that project's `.luarc.json`. A Neovim plugin and a LÖVE game in
  the same repository can therefore target different Lua versions and
  hosts.
- **Loose scripts.** A file with no marker in any folder between it and
  the workspace root is served from the workspace root.

Working across several projects in one repository? See the
[Monorepos](./monorepo.md) guide.

## Settings

The language server reads its settings from the `.luarc.json` (or
`.luarc.jsonc`) at the project root. The `lua` console commands below
edit that file for you, so the settings live with the project and
anyone who opens it gets the same diagnostics. Open it with
[`lua open-luarc`](#the-lua-command-prompt-command), which creates
one when the project has none. See
[the LuaLS settings reference](https://luals.github.io/wiki/settings/)
for every key.

For settings that apply to every project, such as inlay hints, add them
to your Rune configuration under `lsp.servers.Lua`. A project's
`.luarc.json` takes precedence over them.

```yaml tab
lsp:
  servers:
    Lua:
      hint:
        enable: true
```

The language server keeps the files it generates, such as its logs and
the stubs of the Lua standard library, in Rune's data folder, so they
never land in your project or its `.luarc.json`.

## Teaching the server about your host

Four kinds of settings describe a host program to the language server:

- **The Lua version.** `lua runtime luajit` makes the project target
  LuaJIT; `lua runtime` alone shows the current one. Without a setting,
  the server assumes Lua 5.4.
- **Globals.** `lua globals add love` stops the server from reporting
  `love` as an undefined global. Code actions offer the same fix: put
  the cursor on the diagnostic and run `lsp quickfix`.
- **Type stubs.** `lua library add ./types` makes the server read the
  annotated stubs in a folder. Relative folders stay relative in
  `.luarc.json`, so the file works on every machine.
- **Hosts.** `lua host` lists the host APIs the server knows, and
  `lua host love2d` applies one: its stubs, its Lua version, and the
  settings its dialect needs. The language server ships stubs for LÖVE,
  LÖVR, OpenResty, Defold, Cocos, skynet, busted, luassert, luv,
  LuaFileSystem and more.

### Neovim

When `nvim` is on the workspace host's PATH, `lua host nvim` sets up a
Neovim plugin or configuration: it targets LuaJIT, defines the `vim`
global, and reads Neovim's API from the runtime of the `nvim` you have
installed, so completions and hovers match your Neovim version. Rune
locates that runtime when the language server starts; after installing
Neovim, run `lua restart`.

### Addons

The community maintains stubs for many more hosts and libraries in the
[LLS-Addons](https://github.com/LuaLS/LLS-Addons) collection.
`lua addon list` shows them, `lua addon install <name>` installs one and
applies it to the project, and `lua addon remove <name>` removes it.
Installed addons also appear in `lua host`. Addons are downloaded with
`git`, which must be on the workspace host.

## Code intelligence: the `lsp` command

The cross-language `lsp` command works for Lua the same way it works
everywhere: hover, definition, references, implementation, completion,
signature help, rename, formatting, diagnostics, and code actions with
`lsp list` and `lsp quickfix`. See
[the `lsp` command](./intelligence.md#code-intelligence-the-lsp-command)
for the full table.

When you rename or move a module in the
[file explorer](../learn/file-explorer.md), the language server offers
to rewrite the `require` calls that load it.

## The `lua` command prompt command

The command prompt's `lua` command edits the file you are in. Open the
[command prompt](../learn/command-prompt.md) and enter
`lua <subcommand>`.

| Command | What it does |
| --- | --- |
| `lua require [<module>]` | Add a `require` for another module of the project. Without a module, pick one from a list. When the module can be required by more than one name, Rune asks which to use. |
| `lua open-luarc` | Open the `.luarc.json` that configures the current file, creating one at the project root when there is none. |
| `lua debug-snippet` | Insert, above the cursor line, the two lines that make a host program wait for the debugger. See [Attaching to a host program](#attaching-to-a-host-program). |

## The console `lua` command

The `lua` [Rune console](../learn/console.md) command sets up the
project and runs its tools. Open the console and run it as
`lua <subcommand>`, or submit a one-off from the command prompt with
`console lua <subcommand>`.

| Command | What it does |
| --- | --- |
| `lua status` | Show the project's language server, Lua version, libraries, globals, applied hosts, and tools. |
| `lua runtime [5.1\|5.2\|5.3\|5.4\|5.5\|luajit]` | Show or set the Lua version the project targets. |
| `lua globals [add\|remove <name>...]` | List, add, or remove the globals the host defines. |
| `lua library [add\|remove <dir>...]` | List, add, or remove folders of type stubs. |
| `lua host [<name>]` | List the hosts the language server knows, or apply one. |
| `lua addon list \| install <name> \| remove <name>` | List, install, or remove addons from LLS-Addons. |
| `lua config [<key> [<value>]]` | Show the project's `.luarc.json`, or get or set one setting, such as `lua config hint.enable true`. |
| `lua ffi reload` | Generate type stubs from the `ffi.cdef` declarations of a LuaJIT project. |
| `lua syntax-tree [<file>]` | Show the language server's syntax tree of a file. |
| `lua check [<path>]` | Report the language server's warnings and errors for every file in a folder, or for one file, including files you have not opened. |
| `lua fmt [<args>]` | Format the project with StyLua. |
| `lua lint [<args>]` | Lint the project with selene. |
| `lua test [<args>]` | Run the project's tests with busted. |
| `lua run <file> [<args>]` | Run a file with an interpreter for the project's Lua version. |
| `lua rocks <args>` | Run LuaRocks in the project. |
| `lua restart` | Restart the Lua language servers. |
| `lua version` | Show the versions of the language server, StyLua, selene, and lua-debug. |
| `lua help [<subcommand>]` | Show the command's usage, or one subcommand's details. |

A subcommand works on the project of the Lua file you last focused.
With no file focused, it works at the workspace root. Paths are
relative to the workspace root, and `<tab>` completes subcommands,
hosts, addons, and files.

`lua run` uses an interpreter on the workspace host's PATH when one
reports the project's Lua version, such as `lua5.1` for Lua 5.1 or
`luajit` for LuaJIT. Otherwise it uses the matching interpreter bundled
with lua-debug. `lua test` runs the busted that LuaRocks installed into
the project's `lua_modules`, else the one on PATH.

Their output appears when the command exits, so run long-lived
programs from a terminal instead.

## Formatting and linting

`lsp format` formats with StyLua, which reads the project's
`stylua.toml` or `.stylua.toml`. Without StyLua, the language server's
own formatter takes over. `lua fmt` formats every file of the project
at once, and accepts StyLua's arguments, such as `lua fmt --check .`.

The language server reports problems as you type. For a second opinion,
`lua lint` runs selene with the project's `selene.toml`.

## Debugging

The `lua` package ships lua-debug, which debugs Lua 5.1 through 5.5 and
LuaJIT. See the [Debugger](../learn/debugger.md) guide for breakpoints,
stepping, and inspecting variables.

### Launching a script

To debug a script, launch it with lua-debug's own interpreter:

```
debugger initialize lua
debugger launch main.lua
# set breakpoints
debugger configured
```

The script runs under Lua 5.4. To launch it under another version, set
`luaVersion` to `lua51`, `lua52`, `lua53`, `lua55`, or `luajit`:

```yaml tab
debugger:
  lua:
    launch:
      luaVersion: luajit
```

### Attaching to a host program

Code that runs inside a host program is debugged by attaching to the
host. Open a file the host loads early, put the cursor where debugging
should start, and run `lua debug-snippet` from the command prompt. It
inserts two lines that load lua-debug and make the program wait,
listening on `127.0.0.1:4278`. Start the host program, then attach from
the console:

```
debugger initialize lua
debugger attach main.lua
# set breakpoints
debugger configured
```

The program continues once the debugger is attached. The host must run
on the workspace host and embed one of the Lua versions lua-debug
supports. Remove the two lines when you are done.

## Symbol index

The [symbol index](./symbol-index.md) resolves qualified names in Lua
without a running language server. A module is named the way `require`
loads it: `pkg/strings.lua` and `pkg/strings/init.lua` are both
`pkg.strings`. A leading `lua/` folder is left out, as Neovim plugins
expect, so `lua/myplugin/config.lua` is `myplugin.config`.

The index resolves:

- references through a local bound to a `require`, such as
  `local strings = require("pkg.strings")` followed by
  `strings.pad(s)`;
- functions defined as `function M.f()` and methods defined as
  `function M:m()`;
- names an `init.lua` re-exports by returning them in a table.

Requires with computed module names, modules found through a custom
`package.path`, and globals are left to the language server, which
resolves them precisely.