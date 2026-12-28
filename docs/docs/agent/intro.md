---
sidebar_position: 1
sidebar_label: Intro
---

# Rune Agent

Rune Agent is the AI coding assistant built into Rune. It lives in the
same workspace as your code, so it can read and edit files, search and
navigate the codebase, run commands, and carry a conversation, all
without leaving the editor.

The agent is distributed as the `rune-agent` package. Install it from
Rune's [console](../learn/console.md) with `pkg install rune-agent` (or run
`console pkg install rune-agent` from the command prompt).

This page introduces what the agent is and what it can do. More detailed
guides will follow in this section.

## Two ways to ask

The agent has two entry points, both [command prompt](../learn/command-prompt.md)
commands, depending on how much you need from it:

- **Quick question (`?`)**: a one-off question about the code you are
  looking at, answered in a floating window. See below.
- **Chat (`agent`)**: `agent` opens a conversation tab. This is the full
  experience: a back-and-forth dialogue where the agent can use tools,
  edit files, run code, and work through a task with you. You can pass a
  saved conversation ID to resume it, and an optional model to use for the
  session. Without an explicit model, chat uses the `default` alias (see
  [Models](#models)).

Type either at the command prompt. When the editor is in modal mode, the
chat input is itself a
[vim editor](../learn/vim-editor.md), so you get the same motions and
text objects you use everywhere else while composing messages.

### Quick questions with `?`

`? <message>` asks a one-off question and shows the answer in a floating
window, without opening a conversation tab. It is meant to be fast: each
`?` is its own throwaway session with no saved history.

What the model sees with `?`:

- **The files you have open.** The full contents of every open and focused
  file are put in context, along with their paths, so you can ask about
  the code in front of you without copying anything in.
- **Your project instructions.** Any `AGENTS.md` guidance for the
  workspace is applied, so answers respect your conventions.
- **The workspace root**, for orientation.

It does **not** receive your cursor position, your selection, or your
conversation history. So phrase the question to say what you mean ("what
does the retry loop in this file do?") rather than relying on where the
cursor is.

`?` can still use tools when it needs to, so it can read another file or
check a reference to answer well. But it is tuned to answer quickly and
avoid wandering the codebase. That makes it a good fit for:

- "What does this file (or function) do?"
- "Why might this be failing?"
- "How do I use this API / write this in Go?"
- Quick explanations and one-line fixes you want to read, not apply.

Reach for a full **chat** instead when you want the agent to make changes
across the project, work through a multi-step task, or keep context over a
back-and-forth.

By default `?` uses the same model as chat. If you prefer a faster or
cheaper model for quick questions, point the `query` alias at one (see
[Models](#models)); whenever that alias is set, `?` uses it instead.

## Skills

Skills are focused capability bundles the agent loads on demand, and
sub-agents let it spawn scoped, parallel workers such as `explore` and
`plan`. See [Skills](./skills.md) for how they are discovered, managed,
and authored, and [Sub-agents](./sub-agents.md) for building your own
sub-agents with a restricted set of tools.

## Debugging

When a debug adapter is configured, the agent can run a program or a test
under the [debugger](../learn/debugger.md) to see what it does at runtime:
it stops at a line, reads variables and the call stack, and steps through
the code, once you approve starting the program. See
[Debugging with Rune Agent](../learn/debugger.md#debugging-with-rune-agent).

## Documents

Every result the agent gets from a tool is kept as a document of the chat:
a file it read, a command's output, search matches, a diff it made. The
id at the end of a result, such as `[d12]`, names its document, so the
agent never needs to run a command again to see more of what it printed.
A result too long for the conversation reaches the agent shortened, with
the lines it left out and the document that keeps them. After a
compaction, the results it masks keep their ids too, and the summary cites
the ids of the results it mentions. Documents are kept across compactions.

The agent reads documents with `document_read`, searches them with
`document_search`, lists their sections, such as the files and hunks of a
diff, with `document_sections`, and compares two of them, such as two test
runs, with `document_diff`. A document holds a result as it was: a file
read an hour ago reads as it did then, and the agent reads the file again
to see it now.

A command's document also records how it ended (its exit code, a signal,
or a cancellation) and the compiler, linter and test diagnostics its
output reports, as rows `document_sections` lists next to the lines they
came from. A command that runs in the background writes its output to one
document as it goes, which every check on it names, and `stop_session`
stops it. If Rune stops while a command runs, its document keeps the
output until then and marks the command lost: the agent is told so when it
asks for the session, and the command is never started again for it.

`document_list` finds documents again. Each line shows the document's
subject, what it holds, when its call ran and the call that made it, for
example:

```
d14 · "Run the agent tests" · process "go test ./agent/..." exit 1 · 212 lines · error · Dec 28 14:32:05 · by bash
```

The subject is the agent's own words: the description it gives a command
or a sub-agent's task, or one it gives a document later with
`document_label`, such as "test run before the fix".

When the agent finds a definition, it shows it whole with a handle such as
`@s7`, which it can pass to `find_references`, `find_implementations` and
`describe_symbol` instead of the name. A handle names that very symbol, as
long as its file has not changed; once it has, the agent says so and looks
the name up again. When it searches symbols by name, it gets where each is,
what holds it and its signature, not its body.

The agent also keeps track of the files it changes. `changes` shows what
its edits did, and, apart from them, changes it did not make, such as yours
or a command's, in the files it edited or recorded with `checkpoint`, even
when you edit a file between two of its edits. Where a language server
outlines a file, a change names the functions and types it touched.
`revert_changes` undoes its own changes: it shows a preview first, skips
any hunk that changed since, and never undoes a change it did not make.
`apply_changes` makes the changes of a changeset the same way, such as
those it undid before. Neither resets, stashes or checks out anything.
They write files on disk: if you have unsaved edits to one in the editor,
Rune asks whether to keep yours or the new file.

A sub-agent gets copies of the documents the agent gives it, and nothing
else of the chat; the records of what it changed come back with its reply.

Documents live with their chat. A fork keeps those made before the
message it forks at, the ones a compaction's summary names too; an
archived conversation keeps all of its chat's, and deleting a chat
deletes them. A [private chat](#private-chats) shares none. Each chat
keeps up to 512 MB of documents; past that, the oldest lose their content,
and the agent is told so when it asks for one.

## Memory

Rune Agent remembers what it learns across conversations: your
preferences, your project's conventions, the decisions behind your designs,
and the bugs you fixed and how. It makes memories from your past
conversations, adds the relevant ones to each message you send, and looks
further back on its own when a task calls for it. Memories are files in a
Go module on your machine, which you can read, edit and revert.

### Making memories

Run `agent dream` to have Rune Agent read the conversations it hasn't read
yet and keep what is worth remembering as memories. It reads each exchange
once, even when a conversation is forked, compacted or continued later, so
running it again only costs what is new. Conversations that changed in the
last ten minutes wait for the next run, and sub-agents' conversations are
left out, since their results are in the conversation that started them.
Before it writes a memory, Rune Agent looks for one that already covers the
lesson and strengthens or corrects that one instead.

Memories made before that may repeat each other, so the first `agent dream`
that can search your memories also merges duplicates. It goes one category
at a time, largest first, and commits each category on its own, so
`git revert` in the `memory` folder undoes one category's merges. An
interrupted pass picks up where it stopped on the next run. To preview what
it would merge, run `agent dream --consolidate --dry-run`, which lists the
groups of similar memories in each category without changing anything.

When at least five conversations are waiting, Rune Agent reminds you once a
day, even with several workspaces open. To stop the reminders, set
`memory_reminder_enabled: false` in the
[agent configuration](./config.md#behavior).

### Retrospectives

Run `agent retro` to review what Rune Agent learned. It first makes memories
from your new conversations, as `agent dream` does, then opens a chat that
starts with a summary of the period since your last retrospective: the
conversations you had, how many memories were added, changed and removed,
preferences it inferred that you never confirmed, the memories recalled most
often, and the ones always included. The first retrospective covers the
memories of the last seven days, and goes back to the oldest conversation
they came from. When you never ran `agent dream` before, that can be months.

Rune Agent then asks you, one question at a time, what went well, what
didn't, and what it should remember, and turns your answers into memories.
It then asks at most five questions about how you want it to work, such as
whether something you once asked for applies everywhere. Each says where it
got the idea, so you don't need to know what is in its memory. If you skip a
question or aren't sure, nothing changes.

Rune Agent applies what you tell it: it corrects or deletes wrong memories,
limits others to the workspaces, languages or paths they apply to, always
includes the ones you choose, and marks which memories replace others. It
only changes the memories you discuss. When you're done, it checks the
memory module and commits your changes, so `git log` in the `memory` folder
shows each retrospective.

### Recall

When you send a message, Rune Agent adds the memories most relevant to it,
up to ten, to what it reads. It finds them by the files you are working on,
the errors you see and what your message says, and, when
[local search](./local-models.md) is set up, by what the memories say. The
chat shows which memories it recalled. To stop recalling memories, set
`memory_recall_enabled: false` in the
[agent configuration](./config.md#behavior).

A recall that takes a moment shows at the top of the turn while it runs,
with what it is doing:

| Stage | What Rune Agent is doing |
| --- | --- |
| searching memories | Searching what your memories say. Memories still being indexed are searched as far as they are indexed. |
| compiling memories | Building the memory module, which happens after memories change and can take a while once you have thousands. |
| ranking memories | Picking the memories most relevant to your message. |

Once it ends, the row says whether the search went by meaning or by words
only, how many memories were still left to index, `nothing relevant` when no
memory fits, or why recall failed, such as `timed out compiling memories`. The
status bar reads `RECALLING` meanwhile.

Rune Agent also learns how well recall works. It keeps a log of which
memories it added to each message, for 30 days. When there are new
entries, `agent dream` reads the newest 30 messages alongside the replies
that followed them. It then makes recall bring up the memories you used
more often, and the ones you ignored or steered away from less often.

### Looking back

Rune Agent can also look back on its own when a task calls for it:

| Tool | What it searches |
| --- | --- |
| `remember` | Your memories, by meaning and words, optionally within one category such as user preferences or bug fixes. |
| `remember_deeply` | Your past conversations, by meaning and words, when the memories don't hold the answer. |
| `search_conversations` | Your past conversations, line by line with a regular expression, for exact names, errors, paths and code. |
| `recall_conversation` | The conversation a memory came from. |

The current conversation is left out of every search. The first time
Rune Agent searches your conversations by meaning, Rune asks whether to
index them; answer **Words only** to search them without a local model.
Searching your memories never asks.

### Searching memories and conversations

You can search the same memories and conversations yourself from the
command prompt:

| Command | What it finds |
| --- | --- |
| `searchmemories <query>` | Rune Agent's memories, by what they say. |
| `searchconversations <query>` | Your past conversations, by what was said in them. |

Both search by meaning and by words, and list the results in a floating
picker whose preview shows each one in its file. Picking one opens the
memory's file, or the conversation's transcript at the matching exchange.
Each conversation is listed by its title, and an exchange that a fork or an
archived copy repeats is listed once.

To search line by line with a regular expression instead, add `-e`, as in
`searchconversations -e 'ErrNoIndex|FailedPrecondition'`. `-i` ignores case
and `-F` searches for the text as written; both imply `-e`. `-n` sets how many
results to list, and `--meaning=false` searches by words alone.

The first search of your conversations by meaning asks whether to index them,
as Rune Agent's own searches do.

### The memory module

Rune Agent keeps memories as a small Go module in the `memory` folder of
Rune's data directory, with one file per memory and a git history of every
change. Rune owns `engine.go`, which decides which memories a conversation
recalls, and updates it with each release. Your module owns
`categories.go`, which sorts memories into categories such as bug fixes or
design decisions, and `recall.go`, which fine-tunes recall. Rune Agent
refines both as it learns, and upgrades never overwrite them.

Before an upgrade changes the module, Rune Agent commits it as it is, and
it commits the upgrade on its own, so `git log` in the `memory` folder
shows what each upgrade changed and `git revert` undoes it.

### Conversation transcripts

Rune Agent keeps a readable Markdown transcript of every conversation in
the `transcripts` folder of Rune's data directory, next to the saved
sessions. Transcripts include each message, the tools the agent called and
their output, shortened to a few thousand characters per result. They are
what Rune Agent reads when it looks back at past conversations, and you can
open them like any other file.

Transcripts are kept up to date as you chat. The first time Rune Agent
starts after an upgrade, it prepares transcripts of your existing
conversations in the background, and shows its progress when there are
many. Run `agent transcripts` to prepare any that are missing right away, or
`agent transcripts --rewrite` to write them all again.

Transcripts hold the same content as your conversations, are only readable
by you, and are deleted along with their conversation.

### Private chats

Run `agent --private` from the command prompt to start a chat without memory
recall, history search or `talk_to_agent`. Other chats can't search it or
consult it with `@`. Rune Agent writes no Markdown transcript and skips the
chat in `agent dream` and `agent retro`. Its sub-agents, forks and archived
copies are private too.

A private chat stays private when you reopen it. It is saved like your other
chats, so you can still open it with `agent <id>` and see it in
`agent chats list`. A chat that wasn't private from the start can't become
private, since Rune Agent may have learned from it already.

## The `agent` console command

Alongside `?` and `agent`, Rune Agent registers an `agent` command in
Rune's [console](../learn/console.md) for inspecting and managing models,
conversations, skills, tools, and configuration. Run `agent help` to see
everything it offers. The most useful subcommands:

| Command | What it does |
| --- | --- |
| `agent models` | List available models with their context window sizes. |
| `agent model [<id>]` | Show the default model, or a conversation's model. |
| `agent effort [<level>]` | Show or set the default reasoning effort. |
| `agent max_tokens [<n>]` | Show or set the max output tokens. |
| `agent chats list` | List saved conversations. |
| `agent chats show <id>` | Show a conversation's history. |
| `agent chats export [--audit] <id>` | Export a conversation or its audit log. |
| `agent chats compact <id>` | Compact a conversation into a summarized copy. |
| `agent chats fork <id>` | Fork a conversation at a chosen message. |
| `agent chats clear <id>` | Clear a conversation (its contents are archived). |
| `agent transcripts [--rewrite]` | Prepare the transcripts of past conversations that are missing or out of date. |
| `agent dream [--model <id>]` | Make memories from the conversations Rune Agent has not read yet. |
| `agent dream --consolidate [--dry-run]` | Merge duplicate memories again, or with `--dry-run`, only list the ones it would merge. |
| `agent retro [--model <id>]` | Make memories from new conversations, then review what Rune Agent learned with it in a chat. |
| `agent skills ...` | Inspect and manage skills (see above). |
| `agent tools` | List the tools the agent can use. |
| `agent mcp ...` | Show MCP server status, and sign in to, trust or reconnect servers (see [MCP servers](./mcp.md#commands)). |
| `agent config` | Show the current configuration. |

## Focused chat commands

When you are focused on an open chat tab, use the Rune
[command prompt](../learn/command-prompt.md)'s chat commands to act on that
conversation:

| Command | What it does |
| --- | --- |
| `chatmodel [<model>]` | Show or switch the focused chat's model. |
| `chateffort [<level>]` | Show or set the focused chat's reasoning effort. |
| `chatspeed [<speed>]` | Show or set the focused chat's inference speed: `standard`, `fast`, or `ultrafast`. |
| `chatmaxtokens [<n>]` | Show or set the focused chat's max output tokens. |
| `chatskill <skill> [args]` | Load a skill into the focused chat. |
| `chatpolicy [show\|load <name>\|off\|reflect [<name>]]` | Show, load or reset the focused chat's [turn policy](./config.md#turn-policies), or write a workspace policy from your latest chats. |
| `chatclear` | Clear the focused chat and archive its previous contents. |
| `chatcompact` | Compact the focused chat into a summarized copy. |
| `chatfork` | Fork the focused chat at a selected message. |
| `chatexport [--audit]` | Export the focused chat or its audit log. |
| `chatlog` | Show the focused chat's LLM token audit log. |
| `chataddsymbol [<symbol>]` | Attach a named symbol, or the symbol under the editor cursor, to the last focused chat. |
| `chatattach <id>` | Open another tab that shows a running chat, such as one whose tab closed while it worked. |
| `chatclose [<id>]` | End a running chat, the focused one without an id, in every tab that shows it. |

These are command-prompt commands, not `agent` console command subcommands and not
chat-message slash commands. They are useful when you want completion, history,
or key bindings from Rune's normal command surface while operating on the chat
you are currently viewing.

## Attaching workspace context

Type `#` at a word boundary in the chat composer to search workspace files and
symbols. Keep typing to fuzzy-search the list, then press `<enter>` or `<tab>` to
attach the selected result. The typed `#query` is replaced with the result's
readable name, styled by `inline_attachment_attr`, so the message keeps a clear
inline reference to what was attached.
File discovery starts at the workspace. As the query becomes a path, Rune
reevaluates where to search, so relative directories, absolute paths, and home
paths such as `#~/Desktop/` list files from that location. Symbol results remain
in the same fuzzy list.

File attachments give the agent the file's contents. Symbol attachments include
the symbol's definition, references, and documentation. Attachments stay with
the conversation after you send the message. Click a sent file attachment to
open it in an editor tab, or click a sent symbol attachment to open its rendered
context. Before sending, click the `ˣ` on an attachment to remove it.

Type `@` at a word boundary to list other agents instead: first the agents
of the other chats, of this workspace and others, then the models of your
providers, whose new agents the agent can invite. Accepting one inserts it as
`@<id>` or `@<provider>/<model>` and lets the agent talk with a copy of that
chat's agent, or with a new agent running that model. See
[Working with other agents](./sub-agents.md#working-with-other-agents).

Use `chataddsymbol` when the code you want is already under the editor cursor.
The command resolves that exact file position, which distinguishes local
variables and other same-named symbols, then attaches a snapshot of its
definition, references, and documentation to the last chat that had focus. You
can open the command prompt from the editor without switching back to the chat.
In a [review](../learn/diffview.md), it resolves the line of the file under the
cursor of the diff.

Pass a name when there is no useful cursor position:

```
chataddsymbol pkg.Symbol
```

The optional symbol argument supports completion from symbols referenced in the
workspace. Named attachments use the same name-based lookup as symbols selected
through `#`.

## Reviewing changes

A long session can touch a lot of files, and reading the transcript back one
`apply_patch` call at a time is a poor way to judge the result. Review the
changes in the [diff view](../learn/diffview.md) instead: `diffview` shows
everything uncommitted in your working tree, and you comment on the lines and
files you want the agent to revisit. See
[Commenting](../learn/diffview.md#commenting).

When you are done, submit the review or close it, and choose **Send to agent**
in the prompt. The review is attached to the composer of the chat you focused
last and travels with your next message, so you can add instructions before
you send it. The agent reads each comment with the lines it quotes. Sending
another review replaces the attachment, and clicking the attachment drops it.

Keep that chat open in a tab while you review. Once it closes, sending fails
and the review stays open with your comments: focus another chat and send
again.

The agent can review too. Ask it in a chat to review a diff, a branch or a
pull request, or click **Ask agent** on the diffview's toolbar, which asks
it in a new chat that opens in a tab of its own and leaves your windows
alone; its tab shows how the review is going. The agent posts each finding
with its `add_review_comment` tool, on the lines it is about, and keeps its
reply to a summary. Its comments appear in the review labelled **Agent**:
edit, delete or submit them as you do yours. A submitted review reads as
yours, wherever it goes.

The agent comments on the review you have open, or on the one it was asked
about. When that review isn't open, it holds the comments until you open
it, for as long as the agent runs. `review_agent` and `review_model` choose
the agent skill and the model **Ask agent** uses; see
[Configuration](./config.md#behavior).

## Models

The agent works with configurable model providers, including OpenAI,
Codex, Anthropic, Claude, Gemini, and local models. You can switch the
focused conversation's model, reasoning effort, or inference speed with the
`chatmodel`, `chateffort`, and `chatspeed`
[command prompt](../learn/command-prompt.md) commands.

A chat keeps the model and effort you choose for it with `chatmodel` and
`chateffort`, `/model` and `/effort` inside the chat, or
`agent <id> <model>`, and reopens with them. What you have not chosen
follows the `default` alias as it is when the chat opens; `/model default`
puts a chat back on it.

### Model aliases

Which model the agent uses for each kind of work is controlled by named
**aliases**:

- `default`: the model new chats use when you do not pass one.
- `query`: the model `?` uses for quick questions.
- `compact`: the model used to compact (summarize) long conversations.
- `dream`: the model used for memory consolidation.
- `policy`: the model that writes [turn policies](./config.md#turn-policies)
  outside the conversation.
- `authorizer`: the model that lets safe shell commands run without asking
  you, in the default [`authorizer.mode: model`](./config.md#too-many-permission-prompts).
- `search`: the local embedding model
  [workspace search](./local-models.md#workspace-search) encodes queries
  with.

An alias is just a name that resolves to a real model, and it works
anywhere a model is accepted. You manage aliases with the `models alias`
command from the [Rune console](../learn/console.md):

| Command | What it does |
| --- | --- |
| `models alias` | List the aliases, the models they resolve to and their reasoning efforts. |
| `models alias set <name> <provider/model> [<effort>]` | Point an alias at a model, optionally at a reasoning effort. |
| `models alias remove <name>` | Clear an alias. |

For example, to make chat use Codex's flagship model and route quick
questions, compaction, and memory consolidation to smaller, cheaper
models, with quick questions at low effort:

```
models alias set default codex/gpt-6.3-astra
models alias set query codex/gpt-6-luna low
models alias set compact codex/gpt-6-luna
models alias set dream codex/gpt-6-luna
```

The `models alias <name> <provider/model> [<effort>]` shorthand (without
`set`) does the same thing. Run `models` to see every available
`provider/model` name.

Requests through an alias run at its effort unless the chat chooses one with
`/effort` or `chateffort`. An alias without an effort runs at `high`, or
`low` for `authorizer`, when its model takes it. `models alias set` rejects
an effort the model does not take, and tab completion offers the ones it
does. A change applies from the next chat or `?` query, without a restart.
See [reasoning effort](./providers.md#reasoning-effort).

#### When an alias is unset

`default` is the one alias to set if you only set one. Any other alias
that you leave unset (`query`, `compact`, `dream`, `policy`) falls back to
`default`, model and effort, so setting `default` alone gives every kind of
work a sensible model. Set the others only when you want them to differ.

`default` itself, when unset, resolves to the **flagship model of the
provider you most recently signed in to**. So once you authenticate a
provider (see [Providers](./providers.md)), every alias works out of the
box, and signing in to a newer provider moves them over automatically.

`search` is the exception: it never falls back to `default`, because
searching needs an embedding model. Unset, it resolves to the
`search.model` setting.

`authorizer` never falls back to `default` either, because judging a
command takes a small, fast model. Unset, it resolves to the small model of
the provider `default` uses, at low effort:

| Provider of `default` | `authorizer` |
| --- | --- |
| `anthropic`, `claude` | `claude-haiku-5-5` |
| `openai`, `codex` | `gpt-6-luna` |
| `bedrock` | `claude-haiku-5-5`, in the geography of `default` or of your key, such as `eu.anthropic.claude-haiku-5-5` |
| any other | none: set it with `models alias set authorizer <provider/model>` |

Without an `authorizer` model, Rune asks you about every command.

Set an alias explicitly whenever you want to pin a specific model
instead.

## Connecting external tools (MCP)

Rune Agent is an MCP (Model Context Protocol) client. Declare MCP servers
in your project's `.mcp.json` or in your Rune config, and the agent
connects to them and adds their tools to every chat. Local servers run as
a command on the workspace host; remote servers are reached over HTTP,
with a browser sign-in when they need one. See
[MCP servers](./mcp.md) for the configuration, trust prompts, sign-in,
and the `agent mcp` commands.

## Project instructions

The agent reads `AGENTS.md` files from your project, walking up from the
workspace root, and folds those instructions into how it works. Use them
to teach it your conventions, so its output matches your project without
repeating yourself each session.

For the full list of `extensions.rune-agent.config` settings, including
hooks and appearance, see [Configuration](./config.md).
