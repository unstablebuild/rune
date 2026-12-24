---
sidebar_position: 1
sidebar_label: Supported
---

# Supported Languages

Rune groups language support into [tiers](#support-tiers). Each tier builds on the one below it,
so every supported capability remains available as a language moves up.

## Support tiers

| Tier | Capabilities |
| --- | --- |
| **Tier 1** | All Tier 2 features, plus [LSP](./intelligence.md) and full ecosystem workflows. |
| **Tier 2** | All Tier 3 features, plus the [symbol indexer](./symbol-index.md). |
| **Tier 3** | Syntax highlighting and structural queries. |

## Tier 1 languages

| Language | Status |
| --- | --- |
| [Go](./go.md) | Supported |
| [Python](./python.md) | Supported |
| [Rust](./rust.md) | Beta |
| [Zig](./zig.md) | Beta |
| [TypeScript and JavaScript](./typescript.md) | Beta |
| [C and C++](./ccpp.md) | Beta |
| [Lua](./lua.md) | Beta |

Beta means the language is complete enough for daily work and shipped
by default, while its commands and defaults may still change between
releases.

Code intelligence works the same way across [Tier 1](#support-tiers) languages. See the [Code
Intelligence](./intelligence.md) guide for the cross-language `lsp`
command: go to definition, find references, diagnostics, hover, rename,
and formatting.

Working in a repository with several projects side by side? See the
[Monorepos](./monorepo.md) guide for how Rune discovers each project and
keeps search fast at scale.

## Tier 2 languages

| Language | Notes |
| --- | --- |
| Svelte | The [symbol index](./symbol-index.md) reads each component's `<script>` block and markup expressions as TypeScript or JavaScript, so `Counter.increment` finds the function declared in `Counter.svelte`. Highlighting, folding and indentation inside `<script>` and `<style>` blocks come from the embedded language's grammar. |

Tier 2 languages have no language server. Go to definition, find
references, workspace and document symbols, by-name navigation, command
completion and Rune Agent's symbol tools are answered from syntax and the
index; hover, rename, diagnostics and formatting need a Tier 1 language
server.

## Tier 3 language packages

Rune offers Tier 3 support for over 300 additional languages through
downloadable language packages. Each package bundles a Tree-sitter grammar and
a set of query files, giving Rune a real parse tree for the file instead of
plain text. That parse tree powers [syntax
highlighting](../appearance/syntax-highlighting.md), code folding,
indentation, and (most usefully) [structural search and navigation](../learn/search.md).
Packages whose grammar marks embedded languages, such as `html`, `vue`,
`astro` and `markdown`, highlight, fold and indent those regions with the
embedded language's package: a Markdown code block with the language named
after its opening backticks, and its paragraphs, headings and table cells
with `markdown_inline`.

| | | | |
| --- | --- | --- | --- |
| `ada` | `git_config` | `mdx` | `slim` |
| `agda` | `git_rebase` | `menhir` | `slint` |
| `angular` | `gitattributes` | `mermaid` | `smali` |
| `apex` | `gitcommit` | `meson` | `smithy` |
| `arduino` | `gitignore` | `mlir` | `snakemake` |
| `asm` | `gleam` | `nasm` | `snl` |
| `astro` | `glimmer` | `nginx` | `solidity` |
| `authzed` | `glimmer_javascript` | `nickel` | `soql` |
| `awk` | `glimmer_typescript` | `nim` | `sosl` |
| `bash` | `glsl` | `nim_format_string` | `sourcepawn` |
| `bass` | `gn` | `ninja` | `sparql` |
| `beancount` | `gnuplot` | `nix` | `sproto` |
| `bibtex` | `go` | `nqc` | `sql` |
| `bicep` | `goctl` | `nu` | `squirrel` |
| `bitbake` | `godot_resource` | `objc` | `ssh_config` |
| `blade` | `gomod` | `objdump` | `starlark` |
| `bp` | `gosum` | `ocaml` | `strace` |
| `bpftrace` | `gotmpl` | `ocaml_interface` | `styled` |
| `brightscript` | `gowork` | `ocamllex` | `superhtml` |
| `c` | `gpg` | `odin` | `surface` |
| `c_sharp` | `graphql` | `pascal` | `svelte` |
| `c3` | `gren` | `passwd` | `sway` |
| `caddy` | `groovy` | `pem` | `swift` |
| `cairo` | `groq` | `perl` | `sxhkdrc` |
| `capnp` | `gstlaunch` | `php` | `systemtap` |
| `chatito` | `hack` | `php_only` | `systemverilog` |
| `circom` | `hare` | `phpdoc` | `t32` |
| `clojure` | `haskell` | `pioasm` | `tablegen` |
| `cmake` | `haskell_persistent` | `pkl` | `tact` |
| `comment` | `hcl` | `po` | `tcl` |
| `commonlisp` | `heex` | `pod` | `teal` |
| `cooklang` | `helm` | `poe_filter` | `templ` |
| `corn` | `hjson` | `pony` | `tera` |
| `cpon` | `hlsl` | `powershell` | `terraform` |
| `cpp` | `hocon` | `printf` | `textproto` |
| `css` | `hoon` | `prisma` | `thrift` |
| `csv` | `html` | `problog` | `tiger` |
| `cuda` | `htmldjango` | `prolog` | `tlaplus` |
| `cue` | `http` | `promql` | `todotxt` |
| `cylc` | `hurl` | `properties` | `toml` |
| `d` | `hyprlang` | `proto` | `tsv` |
| `dart` | `idl` | `prql` | `turtle` |
| `desktop` | `idris` | `psv` | `twig` |
| `devicetree` | `ini` | `pug` | `typescript` |
| `dhall` | `inko` | `puppet` | `typespec` |
| `diff` | `ispc` | `purescript` | `typoscript` |
| `disassembly` | `janet_simple` | `pymanifest` | `typst` |
| `djot` | `java` | `python` | `udev` |
| `dockerfile` | `javadoc` | `ql` | `ungrammar` |
| `dot` | `jinja` | `qmldir` | `unison` |
| `doxygen` | `jinja_inline` | `qmljs` | `usd` |
| `dtd` | `jq` | `query` | `uxntal` |
| `earthfile` | `jsdoc` | `r` | `v` |
| `ebnf` | `json` | `racket` | `vala` |
| `editorconfig` | `json5` | `rasi` | `vento` |
| `eds` | `jsonnet` | `razor` | `vhdl` |
| `eex` | `julia` | `rbs` | `vhs` |
| `elixir` | `just` | `re2c` | `vim` |
| `elm` | `kcl` | `readline` | `vimdoc` |
| `elsa` | `kconfig` | `regex` | `vrl` |
| `elvish` | `kdl` | `rego` | `vue` |
| `embedded_template` | `kos` | `requirements` | `wgsl` |
| `enforce` | `kotlin` | `rescript` | `wgsl_bevy` |
| `erlang` | `koto` | `rifleconf` | `wing` |
| `facility` | `kusto` | `rnoweb` | `wit` |
| `faust` | `lalrpop` | `robot` | `wxml` |
| `fennel` | `latex` | `robots_txt` | `xcompose` |
| `fidl` | `ledger` | `roc` | `xml` |
| `firrtl` | `linkerscript` | `ron` | `xresources` |
| `fish` | `liquid` | `rst` | `yaml` |
| `forth` | `llvm` | `ruby` | `yang` |
| `fortran` | `luadoc` | `runescript` | `yuck` |
| `fsh` | `luap` | `rust` | `zig` |
| `fsharp` | `luau` | `scala` | `ziggy` |
| `func` | `m68k` | `scfg` | `ziggy_schema` |
| `gap` | `make` | `scheme` | `zsh` |
| `gaptst` | `markdown` | `scss` |  |
| `gdscript` | `markdown_inline` | `sflog` |  |
| `gdshader` | `matlab` | `slang` |  |

### Installing a language package

You do not install these ahead of time. When you open a file in a
language whose package is not yet installed, Rune offers to download and
install it, so the right grammar is always ready when you open the
matching file type. The same applies to a language embedded in the file,
such as the TypeScript of a Svelte component's `<script lang="ts">` block or
the CSS of an HTML `<style>` block. This is governed by the `updates.auto_install`
setting, which is `False` by default: Rune prompts before installing.
During first-run onboarding, Rune installs packages without prompting
regardless of this setting.

To install packages silently without being asked, set `auto_install` to
`True`:

```yaml tab
updates:
  auto_install: true
```

```python tab
config["updates"]["auto_install"] = True
```

With auto-install turned off (the default), opening a file in a language whose package
is not yet installed makes Rune prompt you:

| Option | Effect |
| --- | --- |
| **Yes** | Install the package for this file. |
| **Yes, Always** | Install now, and auto-install future languages on open without asking again. |
| **No** | Skip it this time. |

**Yes** and **No** apply only to the current file. **Yes, Always**
persists your choice: it installs this package and auto-installs future
languages on open without asking again.
