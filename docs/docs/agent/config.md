---
sidebar_position: 2
---

# Configuration

Rune Agent is installed as the `rune-agent` package, so its settings live
under `extensions.rune-agent.config` in your Rune config. Rune manages the
extension's entry and `path` for you; you normally only tweak the nested
`config` block. Every key is optional and falls back to a sensible
default.

```yaml
extensions:
  rune-agent:
    config:
      agents_file: AGENTS.md
      attribution:
        commit: 'Co-Authored-By: Rune Agent ({{provider}}/{{model}}) <agent@rune.build>'
      skills:
        - .rune/skills
        - ~/.rune/skills
        - .agents/skills
        - ~/.agents/skills
      editor_modal_start_insert: true
```

## Behavior

| Key | Type | Default | What it does |
| --- | --- | --- | --- |
| `agents_file` | string | `AGENTS.md` | Name of the [project instructions](./intro.md#project-instructions) file to discover. The agent walks up from the workspace root looking for files with this name and injects their contents into the system prompt. Set it empty to disable discovery. |
| `attribution.commit` | string | `Co-Authored-By: Rune Agent ({{provider}}/{{model}}) <agent@rune.build>` | Attribution text Rune Agent is instructed to append to commits it creates. `{{provider}}` and `{{model}}` expand to the resolved model. Set it to an empty string to disable commit attribution. |
| `skills` | list | the four directories below | Ordered list of [skill directories](./skills.md#skill-directories) to search. Overrides the default set when present. |
| `mcpServers` | map | none | [MCP servers](./mcp.md) to connect in every workspace, in the same format as `.mcp.json`. A workspace server with the same name takes precedence. |
| `max_line_bytes` | integer | `500` | Truncation limit, in bytes, for a single line of `read_file` output. |
| `max_tool_output_bytes` | integer | `40000` | Most bytes of a single tool's output the agent sees in the conversation. A longer output reaches it shortened, and the whole of it stays readable as the output's [document](./intro.md#documents). |
| `auto_compact_ratio` | float | `0.85` | Fraction of the context window that triggers proactive compaction. If the provider rejects a request as too large before that threshold, the agent also compacts any prior conversation and retries the turn. |
| `pinned_user_msg_max_lines` | integer | `2` | How many lines of your last message stay pinned over the top of the chat once it scrolls out of sight. Longer messages are cut short with an ellipsis, and clicking the pin scrolls back to the message. Set it to `0` to disable the pin. |
| `editor_modal_start_insert` | boolean | `true` | When the modal (vi-style) composer opens, start in insert mode so the first keystroke types instead of requiring `i`. Set to `false` to open in normal mode. Only affects the modal composer. |
| `audit_enabled` | boolean | `false` | Record a per-request LLM token audit log you can review with `chatlog` or `agent chats export --audit`. |
| `memory_recall_enabled` | boolean | `true` | Add the memories relevant to each message you send, up to ten, to what Rune Agent reads. Memories are matched by the files you work on, the errors you see, and what your message says. Set it to `false` to stop recalling memories. See [Memory](./intro.md#memory). |
| `memory_reminder_enabled` | boolean | `true` | Remind you, at most once a day, when Rune Agent has at least five new conversations to learn from. Set it to `false` to stop the reminders. See [Making memories](./intro.md#making-memories). |
| `force_builtin_tools` | boolean | `true` | Reject shell commands that search workspace files with `grep`, `rg`, `git grep` and the like, so the agent uses its built-in search tools instead. Filtering command output, extracting or counting matches (`grep -o`, `grep -c`, `grep` piped to `wc`), reading files outside the workspace and `git grep` of a revision still run. Set to `false` to let the agent run all of them. |
| `policies` | list | `.rune/policies`, `~/.rune/policies` | Ordered list of directories holding [turn policies](#turn-policies), one `<name>.star` file each. The first directory holding a name wins. |
| `policy.author` | string | `off` | Who writes a chat's [turn policy](#turn-policies): `off` (only you), `tool` (the agent, with its `policy` tool) or `side` (the `policy` model, outside the conversation). With `off`, a chat drops a policy that a model wrote for it earlier. |
| `policy.file` | string | unset | The turn policy every chat starts with: a name from `policies`, or a path. Left unset, chats start with the default policy. |
| `policy.rules` | map | none | Properties every turn policy must have before it loads. See [Rules](#rules). |
| `web_search.provider` | string | unset | Gives the agent a `web_search` tool that sends its search queries to a search API instead of opening a search engine in headless Chrome. The only provider is `keenable` ([Keenable](https://docs.keenable.ai)), which needs no account; set `KEENABLE_API_KEY` in Rune's environment for higher rate limits. Left unset, the agent has no `web_search` tool. `web_browser` is not affected. |
| `review_agent` | string | unset | The [agent skill](./skills.md#sub-agents-and-planning) (`type: agent`) that the diffview's **Ask agent** button runs to [review changes](./intro.md#reviewing-changes). Left unset, the default agent reviews them. The name is looked up when you click the button, which fails if no agent skill has it. |
| `review_model` | string | the `default` alias | The model **Ask agent** reviews with, as `provider/name`, a bare name or an alias. It is checked when the agent starts: a model that isn't available is reported and the `default` alias is used instead. An agent skill's own `model` wins over it. |

## Too many permission prompts?

Rune asks before Rune Agent runs workspace commands or uses other protected
workspace APIs. By default, a model approves the agent's safe commands, so
that Rune only asks you about the others. To be asked about every command
instead:

```yaml
authorizer:
  mode: prompt
```

`authorizer` is a top-level Rune setting, not part of
`extensions.rune-agent.config`, and `workspacereload` puts a change into
effect. `authorizer.mode` decides the commands that no saved decision covers:

| Mode | Commands no saved decision covers |
| --- | --- |
| `model` (default) | The `authorizer` model decides whether a command runs once without asking you. Rune asks you about the others. |
| `prompt` | Rune asks you. |
| `off` | They run without asking, when they come from a [verified publisher](../develop/extensions.md#verified-publishers). |

`off` replaces `authorizer.auto_authorize_commands: true`, which Rune no
longer reads. While your config still sets `auto_authorize_commands`, Rune
reports it and asks you about every command, whatever `mode` says; delete it
and set `mode` to put a mode into effect.

In every mode, saved decisions come first: a command you chose **Never** for
is refused, and one an **Always** covers runs, without asking the model.
`model` covers every extension, including a Rune Agent you built yourself.
`off` only covers extensions from a verified publisher, and only while
`authorizer.auto_authorize_verified` is on, which it is by default. Plugins
ask before they run a command in every mode.

In `model` mode:

- The model can only let a command run once. It never refuses a command and
  never saves a decision. When it does not answer `run`, fails, or takes
  longer than 15 seconds, Rune asks you.
- When the model leaves a command to you, the prompt says why in its own
  words, after **The authorizer model asks you:**, such as what the command
  would delete or where it sends your code. The model may have read files
  written to mislead it, so take this as its opinion, not Rune's.
- No list of commands is allowed or forbidden: the model decides. It is told
  to be mindful of destructive changes, of what leaves this machine and of
  credentials, and that the memories in `$RUNE_DATADIR/memory` are the
  agent's own to add, merge and delete, as its dreams do.
- Only the agent's own shell commands, and the programs it starts or attaches
  to with the [debugger](../learn/debugger.md#debugging-with-rune-agent), go
  to the model. MCP servers, their `headersHelper` and hooks still ask.
- When a file that approved commands run changes, the model decides whether
  the change looks legitimate, such as a rebuild or an upgrade, instead of
  Rune asking you to renew the approval at once. It sees where the file is
  and links to, the commands you approved, and the size and date of both
  versions, and it can read scripts but not compiled programs. It never
  renews the approval, so it judges the next command that runs the file too,
  until you renew it.
- Commands are sent to the provider of the `authorizer` model, by default the
  small model of your `default` provider (see [Model aliases](./intro.md#model-aliases)).
  The model sees the command, the directory it runs in and the programs it
  runs, and can read files on the workspace host with a `read_file` tool, so
  that it can tell what a script such as `./build.sh` does. What it reads is
  sent to the provider too, and the commands log how many files it read. It
  does not see the conversation. A provider without a small model, such as a local one,
  has no `authorizer` model until you set one, and Rune asks you instead.
- The mode reduces prompts; it is not a security boundary. Set `prompt` if
  no command may run without you seeing it first, or if your commands must
  not leave this machine.

To see who decided each command, run `authorizer log` in the
[console](../learn/console.md), or `authorizer log <count>` for more than
the latest 100. It lists the commands of every workspace, newest first, with
the workspace and what let each run or refused it: a saved decision, a recent
one, `authorizer.mode: off`, the model or you. For the commands the model
judged, it also shows the model, its answer and why it asked you, how long it
took and the tokens it spent; for those it did not, it shows why. It names
the files that changed since you approved them, and ends with the totals of
all the model calls.

Rune keeps the log in its storage on this machine, across restarts, and
drops the oldest commands past the latest 100,000. Each entry holds the
command's first 60 characters and its directory, never its environment. A
command decided as Rune quits may be left out.

Rune's own log also gets a line for every decision, such as `authorizer:
command sha256:1f3a9c0e refused by you, after the model (…: ask in 640ms, …)`.
It never holds the command, nor why the model asked, which may quote it: the
`sha256` fingerprint is also shown by `authorizer log`, and ties the two
together.

Choosing **Always** in a command prompt lets you pick which
commands the approval covers, such as `git commit *`. Approvals are bound to
the files the commands run, so when one of those files changes, the model or
you decide whether they still hold. See [Command approvals](../develop/extensions.md#command-approvals).

Rune separately grants non-command extension and plugin permissions
automatically by default. Set `authorizer.auto_authorize_extensions` to `false`
if you want Rune to prompt for those permissions too.

Models are configured host-side rather than in this block. Point the
`default`, `query`, `compact`, `dream`, `policy`, and `authorizer` aliases at real models with the
`models alias` command (see [Model aliases](./intro.md#model-aliases)), which
also sets the [reasoning effort](./providers.md#reasoning-effort) each one runs
at, and set the output token budget with `agent max_tokens`.

## Turn policies

A turn policy decides how a chat manages its own turns: when it compacts,
which tool calls survive a compaction verbatim, how large tool outputs are
shortened before the agent reads them, which reasoning effort each request
uses, and whether the agent may stop. Rune Agent does the work; the policy
only decides. Without one, chats compact once at `auto_compact_ratio` and
shorten tool outputs over about 1000 tokens.

Policies are small [Starlark](https://github.com/bazelbuild/starlark)
functions, without loops, that read the state of the turn. Keep them in a
policies directory and load one:

```python
def should_compact(s):
    # Compact early once a subtask is done.
    return s.ctx_tokens * 100 >= s.window * 70 and s.marks_since_compact > 0

def output_action(o, s):
    return TRIM if o.tokens > 6000 else KEEP
```

Set `policy.author` to `tool` to let the agent write and revise its own with
its `policy` tool, which also gives it the reference for every hook.

Shortening loses nothing: every tool output is also kept whole as a
[document](intro.md#documents) of the chat. A shortened output ends with a
note that names its document, and the agent reads the rest with
`document_read`. It can also `pin` a tool call that a compaction must keep,
and `mark_subtask` to tell finished work apart.

### Commands

| Command | What it does |
| --- | --- |
| `chatpolicy` or `chatpolicy show` | Show the focused chat's policy, its version and who wrote it. |
| `chatpolicy load <name>` | Load a policy from `policies`, or a path, into the focused chat. Hooks it does not define keep their current definition. |
| `chatpolicy off` | Return the focused chat to the default policy. |
| `chatpolicy reflect [<name>]` | Have the `policy` model study your latest chats in this workspace and write `.rune/policies/<name>.star` (`reflected` by default). |

Inside a chat, `/policy` takes the same arguments. A policy applies from the
chat's next request, and the chat keeps it across restarts.

### Guarantees

Every policy is checked before it loads, and Rune Agent enforces the same
guarantees while it runs, whatever the policy returns:

- A turn whose context reaches 95% of the window compacts, unless it
  already did.
- Pinned tool calls and the two most recent ones survive compaction. Your
  task, an approved plan and loaded skills always do.
- The agent is sent back to work at most twice per turn after it tries to
  stop.
- A policy can lower the reasoning effort but never raise it above the
  chat's, the one chosen with `/effort`, else its model alias's.
- A shortened output keeps at least 500 tokens, and the full output stays
  readable.
- Below 75% of the window, a chat compacts again only after its context
  grew by a third.

A policy that breaks one is rejected with an example input it fails on, so
the agent can fix it. If a policy fails while running, the default policy
decides in its place and the chat shows a warning.

### Rules

`policy.rules` adds properties of your own. Each rule is a Starlark
expression over `s` (the turn), `b` (a tool call in a compaction) and `o` (a
tool output) that may call the policy's hooks and use `implies`, `and_`,
`or_` and `not_`:

```yaml
policy:
  rules:
    keep-failures:
      expr: implies(b.is_error and b.age < 10, compact_action(b, s) != DROP)
      doc: recent failed tool calls are never dropped
```

A rule that the default policy itself breaks is ignored with a warning.

### Workspace policies

A policy file inside the workspace, such as `.rune/policies/long-task.star`
named by `policy.file`, can steer the agent like project instructions can.
Rune asks before chats start with it, and asks again whenever the file
changes. Policies that `chatpolicy reflect` writes are trusted, since you
asked for them.

## Hooks

`hooks` wires shell commands or HTTP requests to fire at defined points in
the agent loop, letting you run scripts, post to a service, inject extra
context, or block an action. The configuration mirrors
[Claude Code's hook format](./claude-code.md#notify-rune-when-claude-is-done),
so the same block works in either tool.

### Events

A hook is registered against an **event**. These are the events Rune
Agent fires:

| Event | When it fires | Matched against |
| --- | --- | --- |
| `SessionStart` | A conversation starts. | the source (e.g. `startup`, `resume`) |
| `SessionEnd` | A conversation ends. | the end reason |
| `UserPromptSubmit` | You submit a prompt, before the model sees it. | (matches all) |
| `PostToolUse` | A tool call finishes. | the tool name (e.g. `read_file`, `bash`) |
| `Stop` | The agent finishes a turn. | (matches all) |
| `SubagentStop` | A spawned [sub-agent](./skills.md#sub-agents-and-planning) finishes. | (matches all) |
| `PreCompact` | Before a conversation is compacted. | the trigger (`auto` or `manual`) |
| `Notification` | The agent posts a notification. | the level (`error`, `warn`, `info`, `success`) |

### Shape

`hooks` maps each event name to a list of **groups**. A group pairs a
`matcher` with one or more hooks. The matcher decides which of that
event's occurrences the group applies to:

- `*` or omitted matches every occurrence.
- A plain name (or `|`-separated list like `read_file|bash`) matches those
  exact values.
- Anything else is treated as an [RE2](https://github.com/google/re2/wiki/Syntax)
  regular expression.

Each hook is either a `command` (a shell command) or an `http` request:

| Field | Applies to | Purpose |
| --- | --- | --- |
| `type` | both | `command` or `http`. Required. |
| `command` | `command` | The shell command to run. Required for `command`. |
| `shell` | `command` | Shell used to run `command`. Defaults to `bash`. |
| `url` | `http` | URL to `POST` the payload to. Required for `http`. |
| `headers` | `http` | Map of request headers. |
| `allowed_env_vars` | `http` | Env-var names allowed for `${VAR}` interpolation in header values. |
| `timeout` | both | Per-hook timeout, e.g. `10s` or a number of seconds. Defaults to `60s`. |

Every hook receives the event payload as JSON: command hooks read it on
stdin, HTTP hooks get it as the request body. The payload carries the
session ID, workspace path, event name, and event-specific fields such as
`tool_name`, `tool_input`, and `tool_response` for `PostToolUse`, or
`prompt` for `UserPromptSubmit`. Command hooks also get `RUNE_HOOK_EVENT`,
`RUNE_DIALOGUE_ID`, and `RUNE_PROJECT_DIR` in their environment.

### Reacting to the result

A hook can stay silent (exit `0`, empty output) or steer the agent:

- **Inject context.** For `UserPromptSubmit` and `SessionStart`, a
  command hook's plain-text stdout is added to the model's context. Any
  hook can also return JSON with
  `hookSpecificOutput.additionalContext` to do the same.
- **Block an action.** A command hook that exits with code `2` blocks the
  action, and its stderr becomes the reason shown to the agent.
  Equivalently, return JSON with `"decision": "block"` and a `"reason"`.
  A `PostToolUse` hook that blocks a result also withholds its document,
  so the agent cannot read the result back later.
- Any other non-zero exit is logged as a non-blocking warning, so a
  failing hook never wedges the agent.

### Examples

Give every new conversation the current git branch and working-tree
status. On `SessionStart`, a command hook's stdout is folded into the
model's context, so the agent starts already knowing where the repo
stands:

```yaml tab
extensions:
  rune-agent:
    config:
      hooks:
        SessionStart:
          - hooks:
              - type: command
                command: git status --short --branch
```

```python tab
"extensions": {
    "rune-agent": {
        "config": {
            "hooks": {
                "SessionStart": [
                    {"hooks": [
                        {"type": "command",
                         "command": "git status --short --branch"},
                    ]},
                ],
            },
        },
    },
},
```

Run a formatter after every file write, matching only the `apply_patch`
tool:

```yaml tab
extensions:
  rune-agent:
    config:
      hooks:
        PostToolUse:
          - matcher: apply_patch
            hooks:
              - type: command
                command: make fmt
                timeout: 30s
```

```python tab
"extensions": {
    "rune-agent": {
        "config": {
            "hooks": {
                "PostToolUse": [
                    {"matcher": "apply_patch",
                     "hooks": [
                        {"type": "command", "command": "make fmt",
                         "timeout": "30s"},
                     ]},
                ],
            },
        },
    },
},
```

Add project context to every prompt, and block edits to a protected file.
The `UserPromptSubmit` hook prints text that is folded into the model's
context; the `PostToolUse` hook exits `2` to reject the tool call:

```yaml tab
extensions:
  rune-agent:
    config:
      hooks:
        UserPromptSubmit:
          - hooks:
              - type: command
                command: echo "Current sprint goal: ship the auth rewrite."
        PostToolUse:
          - matcher: apply_patch
            hooks:
              - type: command
                command: |
                  path=$(jq -r '.tool_input.path // empty')
                  case "$path" in
                    *config/secrets.yaml)
                      echo "Refusing to edit secrets.yaml" >&2
                      exit 2 ;;
                  esac
```

```python tab
"extensions": {
    "rune-agent": {
        "config": {
            "hooks": {
                "UserPromptSubmit": [
                    {"hooks": [
                        {"type": "command",
                         "command": 'echo "Current sprint goal: ship the auth rewrite."'},
                    ]},
                ],
                "PostToolUse": [
                    {"matcher": "apply_patch",
                     "hooks": [
                        {"type": "command", "command": '\n'.join([
                            'path=$(jq -r \'.tool_input.path // empty\')',
                            'case "$path" in',
                            '  *config/secrets.yaml)',
                            '    echo "Refusing to edit secrets.yaml" >&2',
                            '    exit 2 ;;',
                            'esac',
                        ])},
                     ]},
                ],
            },
        },
    },
},
```

Notify an external service over HTTP, interpolating a token from the
environment into a header:

```yaml tab
extensions:
  rune-agent:
    config:
      hooks:
        Stop:
          - hooks:
              - type: http
                url: https://hooks.internal/agent-done
                headers:
                  Authorization: "Bearer ${AGENT_HOOK_TOKEN}"
                allowed_env_vars:
                  - AGENT_HOOK_TOKEN
```

```python tab
"extensions": {
    "rune-agent": {
        "config": {
            "hooks": {
                "Stop": [
                    {"hooks": [
                        {"type": "http",
                         "url": "https://hooks.internal/agent-done",
                         "headers": {"Authorization": "Bearer ${AGENT_HOOK_TOKEN}"},
                         "allowed_env_vars": ["AGENT_HOOK_TOKEN"]},
                    ]},
                ],
            },
        },
    },
},
```

## Appearance

These keys style the chat tab and its composer, and the chats of
[ACP agents](../learn/acp.md) too. Each attribute value takes
an optional `fg` (foreground color), `bg` (background color), and `flags`
(such as `dim`, `italic`, or `bold`).

| Key | What it styles |
| --- | --- |
| `background_attr` | The chat tab background. |
| `user_msg_attr` | Your messages in the transcript. |
| `user_msg_background_attr` | The background behind your messages. |
| `user_msg_icon` | The character marking each of your messages, left of its first line. Defaults to a Nerd Font right arrow; set it to an empty string to hide it. |
| `assistant_msg_attr` | The agent's messages in the transcript. |
| `transcript_horizontal_padding` | The columns left beside the transcript, split evenly on either side. A negative value sets the transcript's width instead: the default, `-90`, keeps it 90 columns wide and centered, and it fills a narrower tab. `0` fills the tab. A change applies after `workspacereload`. |
| `input_box_attr` | The composer's text content. |
| `input_box_placeholder_attr` | The composer's placeholder text. |
| `input_box_frame_attr` | The composer's border. |
| `input_box_frame_charset` | The character set used to draw the composer's border. Slots it leaves out keep the default border's. Its `graphics` table names images the GUI draws over the border, as window frame charsets do, and saving the config applies it to open chats. |
| `input_background_color` | The composer's background color. |
| `focus` | The chat's style while its window is in focus and more than one window is open. It takes `status_bar`, `input_box_frame_charset`, `input_box_frame_attr`, `input_box_attr`, `input_background_color` and `background_attr`, laid over the keys above. See [Focus styles](../appearance/styling.md#focus-styles). |
| `completion_matched_text_attr` | The matched substring in `#` and `@` completion results. |
| `completion_focus_element_attr` | The selected row in the `#` and `@` completion list. |
| `completion_element_attr` | Unselected rows in the `#` and `@` completion list. |
| `completion_radar_color` | The radar sweep drawn over the composer while `#` and `@` candidates load. |
| `inline_attachment_attr` | A file, symbol, chat or model name inserted into the composer from `#` and `@` completion. |

The `completion_*_attr` keys default to the command prompt's styling so both
search overlays look the same. `completion_radar_color` defaults to a neutral
gray instead, so the sweep reads the same under every theme.

Accepting a `#` or `@` completion keeps the attachment chip above the composer and
also inserts its readable name into the sentence. `inline_attachment_attr`
styles that name while it remains linked to the attachment. Rune maps the
link to an internal, turn-local attachment reference when sending the message;
that internal reference is not durable across conversation compaction.

```yaml
extensions:
  rune-agent:
    config:
      background_attr:
        bg: default
      user_msg_attr:
        fg: default
        bg: default
        flags: dim
      user_msg_background_attr:
        bg: gray
      assistant_msg_attr:
        fg: default
        bg: default
        flags: italic
      input_box_placeholder_attr:
        fg: red
        bg: default
      completion_matched_text_attr:
        fg: blue
        bg: default
        flags: bold
      completion_focus_element_attr:
        fg: purple
        bg: default
      completion_element_attr:
        fg: default
        bg: default
        flags: dim
      completion_radar_color: dimgray
      inline_attachment_attr:
        fg: aqua
        bg: default
        flags: underline
```

## Status bar

Every chat reserves its bottom row for a status bar. It stays put while you
scroll, and it stays visible between turns: idle blanks the spinner and reads
`READY`, while the model, effort, context and cache remain. Reopening
a conversation fills the context gauge from its history, so the bar reflects
how much of the window is already in use before you send anything.

| Key | Type | Default | What it does |
| --- | --- | --- | --- |
| `status_bar.enabled` | boolean | `true` | Whether the chat reserves its bottom row for the bar. |
| `status_bar.layout` | string | see below | Template describing what the bar shows and where. |
| `status_bar.background_attr` | attribute | `bg: gray, fg: silver` | The bar's base attributes, matching the editor's status bar. `bg` fills the whole row, including the gaps between elements. `fg` is the foreground inherited by every layout component that does not name one of its own, so a theme can restyle the row from a single key. |
| `status_bar.status` | map | see below | How the `Spinner` and `Status` elements dress per turn state. The keys are the text `Status` draws: `IDLE`, `SENDING`, `RECALLING`, `REASONING`, `RECEIVING`, `EXECUTING`, `COMPACTING`, `ASKING`, and `ERROR`. Each takes an `attr` colouring both elements and an `animation` of `ch`, the spinner frames one character per frame, and `attr`, which overrides the status colours for the spinner alone so the icon can carry a colour of its own. Naming one status, or one of its keys, leaves the rest on their built-in values, except that `RECALLING` looks like `SENDING` when you restyle `SENDING` and do not name `RECALLING`. `ASKING` is reported while the agent waits on an answer, and is the one status that outranks a running task's description. |
| `status_bar.gauge_empty_attr` | attribute | `fg: silver, bg: gray` | Styles the gauge's track. It sits flush with the bar, and its foreground doubles as the label color over the unfilled part. |
| `status_bar.context_gauge_fill_attrs` | list of attribute | green, yellow, red on black | The stops the context gauge's fill ramps through, left edge to right. |
| `status_bar.cache_gauge_fill_attrs` | list of attribute | red, yellow, green on black | The same for the cache gauge, listed backwards because a full cache is good news where a full context window is not. |
| `status_bar.gauge_start_rune` / `status_bar.gauge_end_rune` | string | `""` / `""` | Brackets around a gauge. Each takes one cell out of `gauge_width` rather than widening the field, and an empty string drops that bracket and gives its cell back to the track. Blank by default: the ramp already marks where the track starts and ends. |
| `status_bar.gauge_cap_attr` | attribute | `fg: green` | Styles the brackets. They sit on the bar rather than on the track, so leaving `bg` out inherits `background_attr`'s. |
| `status_bar.gauge_width` | integer | `18` | Cell width of each gauge. |
| `status_bar.shader` | string | none | Effect drawn over the bar while a turn runs. `blaze`, `burn`, `inferno` and `shine` recolor only the text, leaving background colors and glyphs such as the `█▓▒░` fade as the layout drew them. `pulse` gently brightens the whole bar. Leave it unset or empty to keep the bar still. |
| `status_bar.shader_fps` | integer | `30` | Cadence the effect is redrawn at. Lower it to spend less time animating the bar. |
| `status_bar.shader_loop` | duration | `1200ms` | How long one visual loop of the effect lasts, written as a Go duration such as `2s` or `1200ms`. For `pulse` it is the length of one pulse. The flames of `blaze` and `inferno` take a few dozen loops to come round, so a shorter loop makes the fire faster. Lowering `shader_fps` makes any effect choppier, not slower. |

### Layout

The layout is a template of elements written as `{{ .Name }}`. Everything
outside an element is literal text drawn as-is, so separators, padding, and
powerline glyphs all belong in the layout string. `{{ .ShiftRight }}` is the
alignment pivot: elements before it hug the left edge, elements after it hug
the right.

| Element | What it shows |
| --- | --- |
| `Spinner` | Activity spinner. Blank while the agent is idle. Takes its colors and its animation from `status`. |
| `Status` | What the turn is doing, or the running task's description when the agent is working through a plan. Reads `IDLE` between turns. Takes its colors from `status`, keyed by the turn's state rather than by the text shown, so a task description keeps the state's color. |
| `Conversation` | The name of the open chat, matching its tab label. |
| `Elapsed` | Time spent in the current turn. |
| `Model` | The model answering the conversation. |
| `Provider` | The provider serving that model. |
| `Effort` | The reasoning effort in use. When the conversation sets none, this names the effort of its model's alias, `high` unless the alias sets one, and reads `default` only for models that take no effort. |
| `Speed` | The inference speed the conversation is billed at, `fast` or `ultrafast`. Hidden at standard speed and on models that do not support the chosen speed, so it only appears while the conversation pays for speed. |
| `MaxTokens` | The per-response output token budget. |
| `TokensSent` / `TokensReceived` | Input and output tokens for the turn. |
| `ContextTokens` / `ContextWindow` | Context occupancy and the model's total window. |
| `ContextPct` / `CachePct` | Context occupancy and prompt cache hit rate as percentages. |
| `Cache` | The prompt cache hit rate, as `87%`. Drops out until the conversation has sent something to report a rate on. |
| `ContextGauge` | Fixed-width context gauge: the numbers centered on top, bracketed by `gauge_start_rune` and `gauge_end_rune`, with a color boundary marking how full the window is. |
| `CacheGauge` | The same gauge for the prompt cache hit rate. |
| `Image` | A picture drawn over the bar. See [Images](#images). |

A gauge marks its fill with color rather than with a texture, so the numbers
stay readable on both sides of the boundary.

The fill ramps through the stops in `_fill_attrs`, spread evenly across the
whole field rather than across the part the fill reaches — a cell keeps its
color as the gauge grows, so how far along the ramp the boundary sits is
itself a reading. Cells landing between two stops blend them, which is what
keeps every cell of a wide gauge a slightly different color; name more stops
to keep the blend closer to colors the theme defines. Reversing a gauge is a
matter of listing its stops backwards; there is no direction setting.

Any element accepts pipe operators to style it: `bg`, `fg`, `bold`, `italic`,
`underline`, `reverse`, and `dim`. `bg` and `fg` take a hex value or a W3C
color name. For `Spinner` and `Status`, `status` wins over `bg` and `fg`
written in the layout, which then only apply to a state the palette does not
cover.

Shade characters such as `█▓▒░` are drawn inverted against the bar background,
so placing them next to an element with its own `bg` fades that element out
into the row, and reversing them to `░▒▓█` fades it back in. The default
layout uses the first: the spinner and the status share a block that fades out
to the right. Give every element in such a block the same `bg`, or the ones without it
leave unpainted gaps. An element with nothing to show takes the literals
around it down with it, so a pill never fades into an empty name. Separate two
elements with a double space to start a new run; a single
space belongs to the element on its left.

The two gauges are fixed-width fields that already centre their label, so they
need less padding around them than the text elements do.

### Images

`{{ .Image | src "file:///path/to/logo.png" }}` draws a picture over the bar.
The element takes up `reserve` cells in the row, and the picture is centered
on the first of them, or on the next element's first cell when it reserves
none. The bar is the chat's last row, so a picture taller than one row
extends over the conversation above it, and whatever falls outside the chat
is cut off unless the picture overflows. Images do not drop out of a narrow
row with the other elements. When even that is not enough and the end of the
row is cut off, the elements there are pushed out of it, and a picture is
hidden once its element is pushed out by more than `max_cut` cells, as there is
no room left to show it where it belongs. With `rune --tui`, which cannot draw
pictures, the `alt` text is drawn instead.

| Directive | Default | What it does |
| --- | --- | --- |
| `src` | required | The `file://`, `http://` or `https://` URI of the picture, or the `file://` URI of a [shader](../appearance/styling.md#shader-images), whose path ends in `.kage`. |
| `width` | `2` | Cells wide, or a percentage of the bar such as `"100%"`. |
| `height` | `1` | Rows tall. |
| `reserve` | the width | Cells the element takes up in the row: the width in cells, or `0` for a percentage. |
| `x_offset` | `0` | Cells to move the picture right, negative for left, or a percentage of the bar such as `"50%"`. |
| `y_offset` | `0` | Rows to move the picture down, negative for up. |
| `x_pixel_offset` / `y_pixel_offset` | `0` | Device pixels to move the picture further right and down, negative for left and up, to align it with the text around it. |
| `fit` | `contain` | `contain` keeps the picture's proportions, `fill` stretches it over its cells. |
| `z_index` | `0` | Stacking, as in the kitty graphics protocol: `0` or more draws over the text, negative under it, and under `-1073741824` under the backgrounds too. Where pictures overlap, the higher one is on top, and the later one in the layout on ties. |
| `overflow` | off | Lets the picture extend past the chat, over the windows, frames and bars around it. Floating windows still cover it. |
| `max_cut` | `1` | Cells the element may be pushed out of a row too narrow for it before the picture is hidden. `0` hides it as soon as the row cuts the element. |
| `alt` | a cross | Drawn over the picture's cells when it cannot be shown. `""` draws nothing. Pixel offsets do not move it. |
| `ttl` | `24h` | How long a downloaded picture is reused before it is fetched again. |

Sizes, cell offsets and `max_cut` are at most 4096 cells, and pixel offsets at
most 65536 pixels, offsets in either direction. The `alt` text takes no control
characters except newlines, which break it into lines. Control characters in
the literals around the picture, such as tabs, are drawn as spaces.

A badge after the model, nudged 3 pixels up:

```yaml
layout: ' {{ .Spinner }} {{ .Status | bold }} █▓▒░  {{ .Model | fg "white" }}  {{ .Image | src "file:///path/to/logo.png" | y_pixel_offset -3 }}{{ .ShiftRight }}{{ .ContextGauge }} '
```

### Narrow terminals

When the row cannot fit everything, elements drop out in a fixed order rather
than the status text being cut short: the output budget first, then the
conversation name, the cache gauge, the cache percentage, the provider, the
effort, the speed, the token counts, the context numbers, the model, the
context gauge, and finally the elapsed time. The spinner and the status text
are never dropped; the status text clips to whatever room is left.

```yaml
extensions:
  rune-agent:
    config:
      status_bar:
        enabled: true
        layout: ' {{ .Spinner }} {{ .Status | bold }} █▓▒░  {{ .Model | fg "white" }}  {{ .Effort }}  󱐋 {{ .Speed }}{{ .ShiftRight }}󰗂 {{ .Cache }}  {{ .Elapsed }}  {{ .Conversation | bold | fg "white" }}  {{ .ContextGauge }} '
        shader: pulse
        background_attr:
          bg: gray
          fg: silver
        status:
          IDLE:
            attr:
              fg: white
              bg: silver
              flags: bold
            animation:
              ch: ""
              attr:
                fg: yellow
          SENDING:
            attr:
              fg: black
              bg: teal
              flags: bold
            animation:
              ch: "⡘⡌⠆⢃⢡⠰"
              attr:
                fg: default
          RECALLING:
            attr:
              fg: white
              bg: purple
              flags: bold
            animation:
              ch: "⠀⠁⠃⠇⡇⣇⣧⣷⣿⣶⣤⣀"
              attr:
                fg: default
          REASONING:
            attr:
              fg: white
              bg: navy
              flags: bold
            animation:
              ch: "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"
              attr:
                fg: default
          RECEIVING:
            attr:
              fg: black
              bg: magenta
              flags: bold
            animation:
              ch: "⢡⢃⠆⡌⡘⠰"
              attr:
                fg: default
          EXECUTING:
            attr:
              bg: red
              flags: bold
            animation:
              ch: "⢀⢀⣀⢄⢂⢀⣀⣠⣤⣦⣧⣶⣦⣧⣦⣤⣴⣼⣴⣶⣧⣦⣤⣴⣼⣴⣶⣧⣦⣤⣴⣼⣴⣶⣧⣦⣤⣄⣀⣀⡠⡠⠔⠊⠁⠁  "
              attr:
                fg: default
          COMPACTING:
            attr:
              bg: gray
              flags: bold
            animation:
              ch: "⣉⠶⠶⠒⠒⠒⠶⠶⣉"
              attr:
                fg: default
          ASKING:
            attr:
              fg: black
              bg: yellow
              flags: bold
            animation:
              ch: "⠁⠂⠄⡀⢀⠠⠐⠈"
              attr:
                fg: default
          ERROR:
            attr:
              bg: maroon
              flags: bold
            animation:
              ch: ""
              attr:
                fg: red
        gauge_empty_attr:
          fg: silver
          bg: gray
        gauge_start_rune: ""
        gauge_end_rune: ""
        gauge_cap_attr:
          fg: green
        context_gauge_fill_attrs:
          - fg: black
            bg: green
          - fg: black
            bg: yellow
          - fg: black
            bg: red
        cache_gauge_fill_attrs:
          - fg: black
            bg: red
          - fg: black
            bg: yellow
          - fg: black
            bg: green
        gauge_width: 18
```
