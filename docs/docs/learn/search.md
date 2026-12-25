---
sidebar_position: 4
---

# Search

Rune gives you several ways to find code, each suited to a different
question. This guide covers the structural search built on tree-sitter
(jump to a definition in the current file, or across the workspace) and
the fuzzy finders for files and symbols. It also points you at the two
neighboring tools: semantic symbol search for Tier 1 languages, and
the location picker for turning any command's output into a jump list.

At a glance:

| You want to | Command | Preset keybinding |
| --- | --- | --- |
| [Jump to a function in the current file](#jump-within-the-current-file) | `jumptoast` | <KeyBinding command={'echo {prompt}jumptoast<space>locals.scm<space>local.definition.method' + String.fromCharCode(124) + 'local.definition.function<space>'} /> |
| [Jump to a variable in the current file](#jump-within-the-current-file) | `jumptoast` | <KeyBinding command="echo {prompt}jumptoast<space>locals.scm<space>local.definition.var<space>" /> |
| [Jump to a type in the current file](#jump-within-the-current-file) | `jumptoast` | <KeyBinding command="echo {prompt}jumptoast<space>locals.scm<space>local.definition.type<space>" /> |
| [Search the workspace with a regular expression](#regular-expressions) | `searchregex <pattern>` | (define your own) |
| [Search with natural language](#search-with-natural-language) | `searchsemantic <query>` | (define your own) |
| [Search your past conversations with Rune Agent](../agent/intro.md#searching-memories-and-conversations) | `searchconversations <query>` | (define your own) |
| [Search Rune Agent's memories](../agent/intro.md#searching-memories-and-conversations) | `searchmemories <query>` | (define your own) |
| [Search an arbitrary symbol's definition](#search-indexed-symbols) | `lsp definition <symbol>` | <KeyBinding command="echo {prompt}lsp<space>definition<space>" /> |
| [Search an arbitrary symbol's documentation](#search-indexed-symbols) | `lsp hover <symbol>` | <KeyBinding command="echo {prompt}lsp<space>hover<space>" /> |
| [Search an arbitrary symbol's references](#search-indexed-symbols) | `lsp references <symbol>` | <KeyBinding command="echo {prompt}lsp<space>references<space>" /> |
| [Fuzzy Search a function definition anywhere in the workspace](#fuzzy-search-across-the-workspace) | `searchfunc` | <KeyBinding command="searchfunc" /> |
| [Fuzzy Search a variable definition anywhere in the workspace](#fuzzy-search-across-the-workspace) | `searchvar` | <KeyBinding command="searchvar" /> |
| [Fuzzy Search a type definition anywhere in the workspace](#fuzzy-search-across-the-workspace) | `searchtype` | <KeyBinding command="searchtype" /> |
| [Fuzzy Search a file by name](#fuzzy-search-files) | `searchfile` | <KeyBinding command="searchfile" /> |
| [Fuzzy Search file contents across the workspace](#fuzzy-search-text) | `searchtext` | <KeyBinding command="searchtext" /> |

## Structural search and navigation

Every [language package](../languages/supported.md) ships a tree-sitter
grammar and query files, so Rune has a real parse tree for the file
instead of plain text. Two commands query that tree using tree-sitter
patterns:

- **`jumptoast`** jumps the cursor to a node in the **current file**.
  Its syntax is `jumptoast <query> <captures> <name>`, where `<query>`
  is a query file (such as `locals.scm`), `<captures>` is one or more
  capture names joined by `|`, and `<name>` selects the matching line.
- **`searchast`** runs the same kind of query across **every file in the
  workspace** and presents the matches in a fuzzy picker. Its syntax is
  `searchast <query> <captures>`.

The editor presets wire the common forms to keys. The tables below follow the
preset selected at the top of the page.

### Jump within the current file

The `jumptoast` bindings prefill the prompt with the command and leave
it open, so you can fuzzy search the functions, variables, or types in
the file and jump to the one you pick:

| Key | Jumps to |
| --- | --- |
| <KeyBinding command={'echo {prompt}jumptoast<space>locals.scm<space>local.definition.method' + String.fromCharCode(124) + 'local.definition.function<space>'} /> | a function or method |
| <KeyBinding command="echo {prompt}jumptoast<space>locals.scm<space>local.definition.var<space>" /> | a variable |
| <KeyBinding command="echo {prompt}jumptoast<space>locals.scm<space>local.definition.type<space>" /> | a type |

### Fuzzy search across the workspace

To search the definitions of every file, use these built-in commands. Type
them in the command prompt, and bind them yourself when the selected preset
leaves them unbound:

| Key | Command | Searches for |
| --- | --- | --- |
| <KeyBinding command="searchfunc" /> | `searchfunc` | functions and methods |
| <KeyBinding command="searchvar" /> | `searchvar` | variables |
| <KeyBinding command="searchtype" /> | `searchtype` | types |

They open a fuzzy picker over every matching definition in the
workspace; selecting a result jumps you straight to it. The preview
above the list shows the focused definition in its file. The status bar
counts the definitions and their files and says how long the search
took; on its right it says what the focused definition is, its language,
and which of its file's definitions it is.

The definitions are what each language's `locals.scm` captures as
`local.definition.function`/`.method`, `local.definition.var`, and
`local.definition.type`, in every file whose language package is installed.
They are kept in the workspace's
[symbol index](../languages/symbol-index.md), so the picker fills at once
even in large repositories. Rune builds the index in the background when
you open the workspace and updates it as files change. Until it is built,
the status bar says `still indexing` and how many files are left. With
`search.symbols_enabled` off, the commands parse every file instead. The
index covers the same files as [`searchregex`](#regular-expressions).

Flags narrow the search:

| Flag | Does |
| --- | --- |
| `-l <lang>`, `--lang <lang>` | searches only files of this language, such as `go`; repeat it for several |
| `-r <dir>`, `--root <dir>` | searches only in this folder; repeat it for several |
| `-n <limit>`, `--limit <limit>` | lists at most this many definitions |

To see what the index holds or rebuild it, see
[Manage the search indexes](#manage-the-search-indexes).

A language package supplies the query files these commands read, so
structural search lights up for any installed language. See
[Supported Languages](../languages/supported.md) for the full list and
how packages install.

## Fuzzy searching

The file finder (`searchfile`) and symbol finder are floating surfaces:
they appear on top of your windows, take focus while open, and get out
of the way when you are done, without disturbing the windows underneath.
Type to fuzzy-filter, move through the matches, and press `<enter>` to
open the selection in the window you were last working in.

The fuzzy match is deterministic, so the shortest sequence that singles
out a name always ranks it first. Spend a few seconds finding that
sequence once and it becomes reflex, the same way the
[command prompt's fuzzy finder](./command-prompt.md#build-muscle-memory-with-the-fuzzy-finder)
works for commands.

### Fuzzy search files

`searchfile` (<KeyBinding command="searchfile" />) opens the file finder: type to fuzzy-filter
files by name across the workspace and press `<enter>` to open the match.

### Fuzzy search text

`searchtext` (<KeyBinding command="searchtext" />) searches file contents across the workspace and
presents the matches in a fuzzy picker, jumping you to the line you pick.

### Fuzzy finder settings

`search.file` configures the `searchfile` finder, `search.text` the
`searchtext` finder and `search.ast` the `searchast` finder:

| Key | Does |
| --- | --- |
| `command` | Lists the candidates with a program instead of the built-in scan, such as `rg -l ""` for files. An argument to the command overrides it for one search. |
| `history_key` | Recalls your previous searches while the finder is open. |
| `history` | How many searches the finder remembers. |
| `algo` | `fuzzy`, `contains` or `equal`. |
| `case_sensitive` | Whether the match tells upper and lower case apart. |
| `element_attr`, `focus_element_attr`, `matched_text_attr`, `count_attr` | The colors of the results, the selected result, the matched letters and the match count. |

```yaml tab
search:
  text:
    command: rg --color never -n --no-heading --max-columns 500 ""
    history_key: "<meta-r>"
```

```python tab
config["search"]["text"]["command"] = 'rg --color never -n --no-heading --max-columns 500 ""'
config["search"]["text"]["history_key"] = "<meta-r>"
```

## Regular expressions

`searchregex` searches every file of the workspace for a regular
expression and floats the matching lines in a picker, one per line, the
way `grep` lists them:

```
searchregex 'func\s+New\w*\('
```

The preview above the list shows the focused line in its file with its
matches emphasized. The status bar at the bottom counts the matching
lines and their files, says how long the search took and how it was
asked for, and says when it stopped at the limit or when the index was
not ready and it read every file. On its right it says which of its
file's matches the focused line is, and where. A red `ERROR` label
replaces `REGEXP` when the search failed. Type to narrow the results
down and press `<enter>` to jump to the match.

Flags go anywhere in the pattern:

| Flag | Does |
| --- | --- |
| `-i`, `--ignore-case` | ignores case |
| `-F`, `--fixed-strings` | searches for the pattern as plain text |
| `-r <dir>`, `--root <dir>` | searches only in this folder; repeat it for several |
| `-n <limit>`, `--limit <limit>` | lists at most this many lines (5000 by default) |
| `--` | ends the flags, so the rest is the pattern even if it starts with `-` |

Patterns use the RE2 regular expression syntax. `^` and `$` match at the
start and end of every line, and a match never spans lines. The command
prompt reads a backslash outside quotes as an escape and joins the words
of a pattern with single spaces, so single-quote a pattern that has
backslashes or runs of spaces.

`searchregex` skips binary files and files larger than 64 MB, and like
the rest of workspace search it leaves out what git ignores, hidden
folders, and the folders in `search.excluded_folders`. As in ripgrep,
that only applies below a root: `searchregex -r .github runs-on` searches
the hidden `.github` folder because `-r` names it.

Rune keeps a trigram index of each workspace, so a search reads only the
files that may match and answers in milliseconds even in large
repositories. Rune builds the index in the background when you open the
workspace and keeps it up to date as files change. Until the index is
ready, or with `search.regex_enabled` off, `searchregex` reads every file. See
[Workspace search](../agent/local-models.md#workspace-search) for the
`search` settings.

The same index answers the agent's `search_content` tool, and
[`runectl search regexp`](../develop/runectl.md) from a Rune terminal:

```
runectl search regexp -g '*.go' 'func\s+New\w*\('
```

## Search with natural language

Semantic indexing is off by default. Enable `search.semantic_enabled`
(`true` in YAML, `True` in Starlark) and restart Rune before using
`searchsemantic`. Regexp and symbol indexing are unaffected by the semantic
setting, and semantic indexing does not require regexp indexing.

:::warning
This is currently an experimental feature. The indexing process
is taxing on the host's resources because it's not optimized yet.
:::

`searchsemantic` finds code by describing what it does, so you do not
have to guess the words it uses:

```
searchsemantic where is the retry backoff computed
```

| Flag | Does |
| --- | --- |
| `-r <dir>`, `--root <dir>` | searches only in this folder; repeat it for several |
| `-n <limit>`, `--limit <limit>` | lists at most this many results (20 by default) |
| `--meaning=false` | searches by words alone |
| `--prefix-last` | also matches the last word as a prefix |
| `--` | ends the flags, so the rest is the query even if it starts with `-` |

### Semantic-search requirements

Only **searching by meaning** needs an embedding model and `llama-server`.
Text, regex, filename, structural and language-server symbol searches do
not need them. Neither does `searchsemantic --meaning=false`, which
searches by words alone.

By default, Rune uses [EmbeddingGemma 2](https://huggingface.co/google/embeddinggemma-2)
through `ggml-org/embeddinggemma-2-GGUF:Q8_0`. It loads only the 270M-parameter
text model, not the full 740M-parameter model's vision and audio encoders.
Embedding runs on the machine running Rune, including for SSH workspaces.

- **Setup:** when the server or model is missing, `searchsemantic` offers
  to install the `llama-server` package and download the model. It also
  offers to upgrade an installed server that is too old. Say yes, and
  Rune tells you when the command is ready. Once installed, embedding
  needs no API key or network connection.
- **CPU or GPU:** a dedicated GPU is not required. The packaged server
  supports macOS 13.3+ on Apple Silicon or Intel, with Metal acceleration,
  and Linux on x86-64 or arm64 with glibc 2.35+. See
  [Server requirements](../agent/local-models.md#server-requirements)
  for platform details and custom builds.
- **Disk:** the current [Q8_0 download](https://huggingface.co/ggml-org/embeddinggemma-2-GGUF)
  is about **865 MB**: 310 MB of text weights plus a 555 MB media projector.
  Rune downloads both, but does not load the projector for code search.
  Allow extra space for the server package and workspace indexes.
- **Memory:** model-file size is not a RAM requirement. Inference buffers,
  indexing and the editor need additional memory; a local chat model uses
  a separate server and adds its own footprint. Google does not specify a
  fixed minimum RAM or VRAM, and Rune has no measured minimum for this
  workload. The embedding server starts on demand and stops after being
  idle.

:::caution[Inference precision]
Google requires **BF16 or FP32 activations**, not FP16, which can produce
invalid or silently degraded embeddings. `Q8_0` describes weight
quantization, not activation precision. Rune relies on llama.cpp's
backend kernels, some of which use FP16 intermediates, so it does not
currently guarantee BF16/FP32-only inference across backends. See the
[model card's precision guidance](https://huggingface.co/google/embeddinggemma-2#4-numerical-precision).
:::

See [Workspace search](../agent/local-models.md#workspace-search) for what
is indexed and how to configure it.

## Manage the search indexes

The command prompt searches; the [console](./console.md) manages the
indexes those searches read. The `search` console command works on the
indexes of the workspace the console runs in:

| Index | Searched by |
| --- | --- |
| `semantic` | `searchsemantic` |
| `symbols` | `searchfunc`, `searchvar`, `searchtype`, and lookups of a symbol by name |
| `regex` | `searchregex` |

```
search symbols status    # what the index holds and what it left out
search regex reindex     # rebuild the index from scratch
search semantic remove   # delete the index
```

`remove` deletes the index from disk. Until the workspace opens again,
`searchregex` reads every file, the symbol commands parse the files they
search, lookups by name scan the workspace, and `searchsemantic` has no
index to search. The index is built
again the next time the workspace opens; to keep it off, turn off its
`search.regex_enabled`, `search.symbols_enabled` or
`search.semantic_enabled` setting.

### Index a directory outside the workspace

`search directory` builds a search index of a folder you don't open as a
workspace, such as a folder of notes or of reference code. You can search it
by meaning, by words, or both, and it doesn't depend on
`search.semantic_enabled`:

```
search directory index ~/notes            # index by meaning and by words
search directory index --words ~/notes    # index by words only
search directory list                     # every directory, its state and size
search directory status ~/notes           # what the index holds
search directory reindex ~/notes          # rebuild it from scratch
search directory remove ~/notes           # delete it
```

- **Progress:** `index` and `reindex` show their progress in the console. If
  the `llama-server` package or the embedding model is missing, `index`
  installs and downloads it first. Ctrl-C stops the build, and the documents
  indexed so far stay searchable.
- **Words only:** `--words` skips the install, the download and the
  embedding. To add meaning search later, run `index` again without it.
- **Formats:** `--format` sets how the folder is read. `code`, the default,
  reads it as a workspace's code and docs. `rune-conversations` and
  `rune-memories` read the agent's conversation transcripts and memory files.
  The other actions take the format from the index.
- **Keeping up:** the index rereads the folder every five minutes, and when a
  search finds it more than a minute old. A changed file is reindexed once it
  has been left alone for five minutes, so a file that is still being written
  is read once; memory files are reindexed at once. Only the passages that
  changed are embedded again.
- **Notifications:** directory indexes don't post notifications. `list` and
  `status` show their state.

The agent and extensions can search folders outside the workspace too. The
first time one searches a folder that isn't indexed, Rune asks before indexing
it and says how many documents it holds and what meaning search still needs:

| Answer | What happens |
| --- | --- |
| **By meaning** (`y`) | Runs `search directory index` in the console, and the search waits for it. |
| **Words only** (`w`) | Runs it with `--words`. |
| **Not now** (`n`, Esc) | The search finds nothing. Rune asks again after a restart. |
| **Never** (`v`) | Rune never asks again. `search directory index` or `remove` undoes it. |

An index whose build was stopped, or that was built with another embedding
model, gets a prompt to finish or rebuild it. After **Not now**, searches use
what is already indexed. The agent's memory files are small, so they are indexed
without asking: by words at once, and by meaning once the embedding model is
downloaded. A search of them never waits for the indexing: it answers from what
is indexed so far and says how many memories are left.

Searching such a folder by regular expression needs no prompt. Rune keeps a
trigram index of it, as it does for a workspace, and checks the folder for
changed files before a search when it last looked more than ten seconds ago.

## Search Indexed Symbols

For [Tier 1 languages](../languages/supported.md#tier-1-languages)
such as [Go](../languages/go.md), Rune adds language-server symbol
search on top of the structural tools. Rune's
[symbol index](../languages/symbol-index.md) first locates a qualified name,
then Rune queries the language server from that source position. This lets you
jump to a definition, list references, or find implementations of a symbol
**by name**. See
[Query any symbol by name](../languages/intelligence.md#query-any-symbol-by-name)
for the commands and bindings.
