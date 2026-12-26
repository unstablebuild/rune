# Diff view

`diffview` turns your workspace into a code review. It sets your windows
aside and lays out a full review in their place: a toolbar across the
top, a tree of the changed files with their totals on the left, and the
diff on the right, unified in one pane or split into old and new side by
side. It reads the changes straight from git, so a branch looks the way
its pull request will, before you push it. Paste the address of a pull
request and Rune checks it out and reviews it, then puts your checkout
back when you're done.

```
┌──────────────────────────────────────────────────────────────────────────┐
│ main → working tree    Copy review · 1   Copy link   Split   Settings    │
├──────────────┬───────────────────────────────────────────────────────────┤
│ ▾ internal/… │ ▾ M internal/text/cmdenv/argv.go                  -1 +15  │
│     argv.go  │   ⋯ 30 unmodified lines                                   │
│     argv_t…  │ 31  // wrapped in `sh -c …`                               │
│              │▌34  // Args are shell text …                              │
│              │▌40    line := strings.Join(args…                          │
│              │    ┃ You · line 40                                        │
│──────────────│    ┃ Quote each argument before joining.                  │
│ Files      2 │▌54    line := strings.Join(parts…                         │
│ Additions 84 │                                                           │
│ Deletions 16 │                                                           │
│ Comments   1 │                                                           │
└──────────────┴───────────────────────────────────────────────────────────┘
```

Comment on lines and files as you read, then post the review to the pull
request on GitHub or GitLab, or copy it anywhere as Markdown. Close the
review, or any of its windows, and your windows come back exactly as you
left them.

## Opening a review

Run `diffview` from the command prompt, optionally with the changes to
review:

| Command | Reviews |
| --- | --- |
| `diffview` | Your uncommitted changes: the working tree against `HEAD` |
| `diffview main` | Everything your branch adds to `main`, uncommitted changes included, the way a pull request into `main` shows it |
| `diffview v1.2..v1.3` | The difference between two revisions |
| `diffview main...feature` | What `feature` adds since it branched off `main` |
| `diffview https://github.com/acme/widget/pull/12` | Pull request 12 of `acme/widget` on GitHub ([reviewing pull requests](#reviewing-pull-requests)) |
| `diffview https://gitlab.com/acme/widget/-/merge_requests/7` | Merge request 7 of `acme/widget` on GitLab |
| `diffview #12`, `diffview !7` | Pull request 12, or merge request 7, of the repository your `origin` remote points to |

Any revision git understands works: branches, tags, commit hashes and
expressions such as `HEAD~3`. An empty side of `..` or `...` stands for
`HEAD`. New files that git does not track yet show up as added files.

Paste a pull request's address as your browser shows it: Rune ignores
what follows the number, such as `/files`, `/diffs` or `#discussion_r1`.
GitHub Enterprise and self-hosted GitLab work too. Pasting the address
of a repository, a comparison or a commit tells you what to run
instead, such as `diffview main...feature` or `diffview <commit>`.

When the newer side of a range isn't checked out, as in
`diffview v1.2..v1.3`, Rune checks it out for the review the way it
does a pull request, so you can jump to its code.

Reviews work the same in [remote workspaces](./ssh.md): git runs on the
machine that holds the repository.

While Rune looks up a pull request, fetches it or reads a large diff, a small
card in the middle of the window says what it's waiting for, and you can go on
working. Set its
[animation](../appearance/animations.md#while-a-review-loads) under
`animations.loading_diffview`.

Running `diffview` again with the same changes brings the open review
back into focus. Running it with different changes replaces the review.

## Reviewing pull requests

Rune reviews a pull request in a checkout of its latest commit, so
[jumping to code](#jumping-to-code), language servers and your aliases
see the code you're reviewing. It finds that checkout, or makes one, and
puts things back when the review closes.

### Where the review opens

Rune looks up the pull request first, then reviews it in the first
place that fits:

1. A workspace that is already reviewing it, or whose checkout is at
   its latest commit, such as a `pr-12` worktree from an earlier review.
   Rune switches to it.
2. An empty workspace slot, when you run `diffview` from one. Rune opens
   the repository there, cloning it first if it has to.
3. The current workspace, when one of its remotes points to the
   repository or to a fork of it. Rune checks out the pull request
   there.
4. Another open workspace of the repository. Rune switches to it and
   checks out the pull request there.
5. A clone of the repository that you opened before, or one in
   `diffview.clone_dir`. Rune asks first: *#12 is in acme/widget, and
   this workspace holds ernestrc/rune. Open #12 in ~/src/widget?*
6. Anywhere else, Rune asks to open the pull request in a new workspace,
   and clones the repository into `diffview.clone_dir`.

A new workspace opens in the next free slot. When all 9 slots are
taken, Rune asks you to close one first.

Rune checks out pull requests without touching your branches: the
checkout is detached at the pull request's commit, its commits are
fetched into refs of their own, and no branch or remote is created. A
pull request from a fork is fetched from the repository it was opened
on, so no remote is added for the fork either. Merged, closed and draft
pull requests can be reviewed too, and the review's title says which
they are.

### When your workspace is busy

Rune doesn't check out a pull request over work in progress. When the
workspace has uncommitted changes, unsaved files, an agent chat at work,
or untracked files the checkout would overwrite, it asks first:

```
Review #12 «Fix argv quoting» here? widget has uncommitted changes.

  Review in a new workspace    Stash and review here    Cancel
```

- **Review in a new workspace** checks out the pull request in a new
  [worktree](./worktrees.md) of your repository, in the place
  `worktreenew` puts worktrees, named `pr-12` (`mr-7` for a GitLab merge
  request, `review-<commit>` for a range). Your workspace stays as it
  is.
- **Stash and review here** stashes your changes as *rune: before
  reviewing #12* and checks out the pull request in your workspace.

While a rebase, merge, cherry-pick, revert or bisect is in progress,
only a new workspace is offered.

### Putting your checkout back

Closing the review checks out the branch or commit you were on again,
restores the changes it stashed, and deletes the refs it fetched.

When you edited or committed in the checkout during the review, Rune
leaves it as it is and tells you, so nothing you did is lost. Your
earlier changes stay in their stash. Run `diffview restore` once you've
committed or stashed your work to put your branch back. Rune also keeps
the stash when restoring it would conflict, or when your branch is now
checked out in another worktree.

If Rune quits during a review, the workspace reminds you the next time
it opens: *This checkout is still at #12 from an unfinished review: run
diffview restore to put it back.*

### New commits

`diffview refresh` fetches the pull request again. When it has new
commits and you haven't touched the checkout, Rune moves the checkout to
them and keeps your comments, marking those whose lines changed as
outdated. Otherwise it asks you to commit or stash your changes first.

### Safety

A pull request is code someone else wrote, so Rune checks it out with
care:

- Before checking out a pull request from someone else's fork, Rune
  asks, since language servers that build a project, such as
  rust-analyzer, run its code. It asks once per author while Rune runs.
- Git hooks don't run when Rune checks out, stashes or restores.
- A [workspace's `.rune/config.yaml`](../config.md#where-the-config-lives)
  that the pull request adds or changes isn't applied to the open
  workspace. When the workspace opens again, Rune asks whether to trust
  the new config.
- Fetches never prompt for a password. When your code host needs
  credentials for git, Rune says how to set them up, such as *Run gh
  auth setup-git to fetch acme/widget.*
- Rune updates the submodules you already initialized. When the pull
  request changes submodules, it tells you to run
  `git submodule update --init`. Without git-lfs installed, files stored
  in Git LFS show as pointers.

## Reading the diff

Each changed file starts with a header naming the file, its status and
how many lines it adds and deletes. Changed lines are tinted green or
red, with the words that changed within a line highlighted more
strongly, and keep the syntax colors of their language. Unchanged code
between changes folds into a row reading *N unmodified lines*.

The diff panes are read-only editors in your
[editor mode](../config.md#editor-modes), so you move through a diff the
way you move through code. With [Vim keys](./vim-editor.md), `gg`, `G`,
`w`, `}`, `<ctrl-d>`, counts such as `5j` and `/` search all work as
usual, and [Emacs](./emacs-editor.md) and
[Standard](./standard-editor.md) keys work the same way. The mouse wheel
scrolls and a click places the cursor.

| Action | Keys and mouse |
| --- | --- |
| Collapse or expand a file | `<enter>` or a click on its header |
| Show folded lines | `<enter>` or a click on *N unmodified lines* |

In the split view both panes scroll and move together, and deletions
line up against the additions that replace them. Where one side has no
line facing the other, it shows the same hatch the editor draws after
the last line of a file.

The tree lists the changed files by directory, colored by status:
added, deleted, modified or renamed. Directories that hold a single
directory share one row, so deep paths stay readable. Click a file, or
move to it and press `<enter>`, to jump to it in the diff. As you move
through the diff, the tree follows the file under the cursor. Its footer
totals the files, additions and deletions of the review.

## Review keys

A few keys move through the review from a diff pane or the tree:

| Key | Does |
| --- | --- |
| `]c` / `[c` | Next / previous change |
| `]f` / `[f` | Next / previous file |
| `]m` / `[m` | Next / previous comment |
| `c` | Comment on the line under the cursor or the selected lines ([commenting](#commenting)) |
| `C` | Comment on the file under the cursor |
| `o` | Collapse or expand the file under the cursor |
| `s` | Switch between split and unified |
| `q` | Close the review |

Each file is a fold, so the fold keys of Vim work on files too:

| Key | Does |
| --- | --- |
| `zo` / `zc` / `za` | Expand / collapse / toggle the file under the cursor |
| `zO` or `zR` | Expand every file |
| `zC` or `zM` | Collapse every file |

These keys would edit text in a regular editor, which a review has no
use for, so every motion and command keeps its meaning. With Vim or
Helix keys, a review key only counts as one when you start a command
with it: the `o` of `fo` still finds the next `o`, and the `q` of `"q`
still names a register. Every other key runs your usual key bindings, so
the commands you already use, such as language commands, keep their
keys. Choose your own review keys under `diffview.key_bindings`
([configuration](#configuration)).

## Commenting

Comments turn a review into feedback you can send. Each one belongs to
the lines it talks about, or to a whole file, and shows in the diff
right under them.

How you start a comment on a line depends on your editor mode:

- With Vim or Helix keys, enter insert mode, as with `i`. The review keys
  keep their meaning, so `o` collapses the file. `c` works too.
- In the [standard](./standard-editor.md) and [Emacs](./emacs-editor.md)
  editors, press `c`. The last row of the tree shows the key, or the one
  you bound to `comment` instead.

A small editor opens under the line, titled with what you comment on,
such as *Comment on lines 40–41 · internal/foo.go*. It is a regular
editor in your editor mode. Save it as you save a file, with `write` or
the key you bound to it, and it closes with the comment in place.
`<ctrl-w>` does the same, and so does `<esc>` in the standard and Emacs
editors. Commenting on a file header comments on the whole file, as `C`
does anywhere in the file.

To comment on several lines, select them first: with Vim keys, press `V`,
move to the last line and press `c`. While you select with Vim keys, `c`
is the only review key, so every other key keeps its meaning and `o` still
jumps to the other end of the selection. In the standard and Emacs
editors, select with `<shift>` and the arrows, or in Emacs set the mark
with `<ctrl-space>` and move, then press `c`. In the unified view a
comment may start on a deleted line and end on the added line that
replaces it, but it can't span two files.

| To | Do |
| --- | --- |
| Edit a comment | Move onto it and press `<enter>` or `c`, or click it |
| Delete a comment | Empty its text and close the editor, or run `diffview comment delete` on it |
| Write a summary of the whole review | Run `diffview summary`, or fill it in when you submit |

The tree shows how many comments each file has, and its footer totals
them.

When the lines of a comment change, for example when you save a file
during a review of your working tree, the comment stays and moves under
the header of its file, marked *Outdated*, so nothing you wrote is lost.
A comment on a file that no longer has changes stays on the file the
same way.

Comments live as long as the review. Closing a review that has comments
asks what to do with them first, but closing the workspace with a review
open discards them.

### Comments from agents

Extensions can comment on the review you have open. Rune Agent does when
you [ask it for a review](../agent/intro.md#reviewing-changes), in a chat
or with **Ask agent**. Their comments show under the lines they are about
like yours, labelled with who wrote them, as *Agent · line 41*. Edit or
delete them as you do yours. Submitting the review sends them with yours,
as yours: neither the Markdown nor a posted review names who wrote them.
The submit prompt counts them apart, as *5 comments on 2 files, 3 from
Agent*.

A comment on lines that changed since the agent read them moves or turns
outdated, as yours do. A comment on a review you don't have open is held
by the agent until you open that review.

## Submitting a review

When you're done, save the review as you save a file: `write` in a diff
pane, the tree or the toolbar submits it, as do the first button of the
toolbar, which counts your comments, and `diffview submit`. Rune asks
first, saying where your comments and summary go and letting you write
or edit the summary.

Where a review goes depends on what it reviews:

| Review | Goes to | Button |
| --- | --- | --- |
| A pull request you opened by its address or number | That pull request, as one review | **Post to GitHub**, **Post to GitLab** |
| A branch with an open pull request on GitHub | The pull request, as one review | **Post to GitHub** |
| A branch with an open merge request on GitLab | The merge request, as one review | **Post to GitLab** |
| Anything else | The clipboard, as Markdown | **Copy review** |

Extensions can add destinations of their own, which the prompt offers
after the review's: Rune Agent adds **Send to agent**, which
[attaches the review to your chat](../agent/intro.md#reviewing-changes).
The button keeps the label of the review's own destination.

Closing a review that has comments asks whether to submit them, to any
of the destinations, discard them or keep reviewing. You close it with
`q` or `diffview close`, or by closing any part of it: a diff pane on
either side of a split one, the tree or the toolbar, or any of their
windows. Keeping reviewing brings back what you closed. Opening another
file in the window of a diff pane, as jumping to a definition does,
leaves the review open to come back to.
When a submission fails, the review stays open with all of your
comments, so you can try again.

The Markdown groups the comments by file, each under the lines it quotes:

````markdown
Looks good overall.

### internal/text/cmdenv/argv.go

**Line 40** (new)
```diff
+  line := strings.Join(args, " ")
```
Quote each argument before joining.
````

### Posting to GitHub and GitLab

Rune posts through the [GitHub CLI](https://cli.github.com) (`gh`) or the
[GitLab CLI](https://gitlab.com/gitlab-org/cli) (`glab`), as the account
you signed in to them with, so Rune stores no tokens of its own. Install
the CLI of your code host and sign in once with `gh auth login` or
`glab auth login`. In a [remote workspace](./ssh.md), install and sign in
on the machine that holds the repository.

A review is posted on the open pull request whose changes it shows, on
the remote `diffview.remote` names:

- The review ends at the commit the pull request is at, so push your
  branch first.
- The review starts where the pull request does. For a pull request of
  `feature` into `main`, review `main...feature`, or run `diffview main`
  on `feature`.
- A review of your working tree posts when you have no uncommitted
  changes, because it then shows the commit `HEAD` is at.

A comment goes on its lines when the diff of the pull request shows
them, which code hosts limit to lines within 3 lines of a change. Once
Rune has found the pull request, it tells you when you start a comment
it can't place. Comments on whole files, outdated comments and comments
on lines the pull request doesn't show go in the body of the review,
with the lines they quote. GitHub receives a single review, posted all
at once. GitLab receives a draft per comment, published together, and
the drafts are deleted again if one of them fails.

When no pull request matches, the CLI is missing or signed out, or the
code host is slow to answer, the prompt says why and offers to copy the
review as Markdown instead. Reviews of repositories on Bitbucket, Gitea
or other hosts are copied as Markdown. Once a review is posted, Rune
copies its address, or opens it when `host_link` is `open`.

## The toolbar

The toolbar shows what the review compares and holds a button for each
of its most used actions:

| Button | Does |
| --- | --- |
| **Post to GitHub · 3**, **Copy review** | Submits the review ([submitting](#submitting-a-review)) |
| **Copy link** / **Open** | Copies the address of the same comparison on your code host, or opens it |
| **Split** / **Unified** | Switches the layout of the diff |
| **Collapse all** / **Expand all** | Collapses every file, or expands them all |
| **Settings** | Opens the display settings |

The submit button counts your comments and stands out once there are
some.

Extensions can add buttons of their own, left of the submit button, which
are the first to go when the toolbar is too narrow for every button.
Rune Agent adds **Ask agent**, which asks the agent to review the open
review in a new chat ([comments from agents](#comments-from-agents)).
Clicking a button again while its extension is still at work does nothing.

The display settings switch line backgrounds, line numbers and word
wrap, and choose how changed lines are marked in the gutter: a colored
bar, a `±` sign, or nothing. Changes apply as you make them. Click a
choice, or move between settings with `j`, `k` or `<tab>`, between
choices with `h` and `l`, cycle with `<enter>` or `<space>`, and close
the panel with `<esc>` or `q`.

The toolbar and the settings panel use the same buttons as Rune's
prompts, so a theme that styles prompt buttons, with colors or with
images, styles these too.

## Jumping to code

Language commands run from a diff pane act on the real file and line
under the cursor, so you can follow code while you review it. Place the
cursor on a symbol and press <KeyBinding command="lsp definition" /> to
jump to its definition, or run `lsp hover` or `lsp references`. The jump
opens in the window of the diff, and the review stays in its tab bar.
Press <KeyBinding command="cursorhistory prev" /> to come back to the
review, at the line you left.

[Command variables](./aliases.md) such as `$FILE`, `$FILE_REL`, `$LINE`
and `$COLUMN` resolve to that file and line too, so your aliases work on
the code under the cursor:

```
! git log -L $LINE,$LINE:$FILE
```

Opening a review starts the language servers for the languages of its
changed files, so they are ready by the time you jump. A command you run
while a server is still starting waits for it instead of failing.

Language intelligence only knows the files on disk, so:

- A deleted line has no place to jump to. Commands report *deleted line:
  not in the working tree*.
- In a review that ends at a commit, a file you changed since that
  commit no longer matches it on disk, so commands on that file report
  *head revision isn't checked out*.

## Opening it on your code host

**Copy link**, or `diffview host`, copies the address of the comparison
on GitHub, GitLab, Bitbucket or Gitea, wherever the `origin` remote
points, ready to paste into your browser or a message. Set
`diffview.host_link` to `open` to open it instead, the way Rune opens
every link ([`meta_open_url`](../config.md#links)); the button then
reads **Open**. A review of your working tree compares against your
current branch, so push it first to see the same changes there. Set
`diffview.remote` to use another remote.

## Staying up to date

A review of your working tree reloads when you save a file, keeping your
place in the diff and your comments. Reload any review by hand with
`diffview refresh`.

Large reviews stay fast: files load in the background, every file starts
collapsed when the review changes more than `collapse_threshold` lines
and loads when you expand it, and very large files show a notice instead
of their diff.

## Commands

Every action is a `diffview` subcommand, so you can bind any of them to
a key:

| Command | Does |
| --- | --- |
| `diffview [<range>\|<pull request>]`, `diffview open [<range>\|<pull request>]` | Opens a review |
| `diffview close` | Closes the review and restores your windows, asking first when it has comments |
| `diffview restore` | Puts back a checkout a review left at a pull request |
| `diffview view split\|unified\|toggle` | Sets the layout |
| `diffview expand [all\|<file>]` | Expands the file under the cursor, a file or every file |
| `diffview collapse [all\|<file>]` | Collapses the file under the cursor, a file or every file |
| `diffview toggle [<file>]` | Collapses or expands the file under the cursor or a file |
| `diffview next hunk\|file\|comment` | Moves to the next change, file or comment |
| `diffview prev hunk\|file\|comment` | Moves to the previous change, file or comment |
| `diffview comment` | Comments on the line under the cursor or the selected lines, or edits the comment under the cursor |
| `diffview comment file` | Comments on the file under the cursor |
| `diffview comment delete` | Deletes the comment under the cursor |
| `diffview summary` | Writes the summary of the review |
| `diffview submit` | Submits the review where it goes |
| `diffview host` | Copies or opens the comparison on your code host, as `host_link` says |
| `diffview config` | Opens the display settings |
| `diffview refresh` | Reloads the review, fetching a pull request's new commits |

## Configuration

The `diffview` block sets how reviews open and look. These are the
defaults:

```yaml tab
diffview:
  tree_width: 32
  view: unified            # or split
  context_lines: 3
  backgrounds: true
  line_numbers: true
  word_wrap: false
  indicator: bars          # bars, signs or none
  collapse_threshold: 5000 # changed lines
  max_file_bytes: 2097152
  max_highlight_bytes: 524288
  remote: origin           # the remote of #12 and !7
  clone_dir: $RUNE_DATADIR/repos
  host_link: copy          # or open
  auto_refresh: true
  key_bindings:
    "]c": next hunk
    "[c": prev hunk
    "]f": next file
    "[f": prev file
    "]m": next comment
    "[m": prev comment
    c: comment
    C: comment file
    o: toggle
    s: view toggle
    q: close
    zo: expand
    zc: collapse
    za: toggle
    zO: expand all
    zR: expand all
    zC: collapse all
    zM: collapse all
```

```python tab
"diffview": {
    "tree_width":          32,
    "view":                "unified",
    "context_lines":       3,
    "backgrounds":         True,
    "line_numbers":        True,
    "word_wrap":           False,
    "indicator":           "bars",
    "collapse_threshold":  5000,
    "max_file_bytes":      2097152,
    "max_highlight_bytes": 524288,
    "remote":              "origin",
    "clone_dir":           "$RUNE_DATADIR/repos",
    "host_link":           "copy",
    "auto_refresh":        True,
    "key_bindings": {
        "]c": "next hunk",
        "[c": "prev hunk",
        "]f": "next file",
        "[f": "prev file",
        "]m": "next comment",
        "[m": "prev comment",
        "c":  "comment",
        "C":  "comment file",
        "o":  "toggle",
        "s":  "view toggle",
        "q":  "close",
        "zo": "expand",
        "zc": "collapse",
        "za": "toggle",
        "zO": "expand all",
        "zR": "expand all",
        "zC": "collapse all",
        "zM": "collapse all",
    },
},
```

Setting `key_bindings` replaces the default review keys, so list every
key you want. A key is a single key or a sequence such as `]c`, in the
[key syntax](./key-syntax.md). A key bound to `""` is left to your usual
key bindings.

Colors are attributes like everywhere else in Rune. They default to the
named colors (`green`, `maroon`, `lime`, `silver`, `navy` and so on), so
the review follows your color theme, in the terminal and in the GUI, and
a theme can restyle it by setting these keys:

| Setting | Colors |
| --- | --- |
| `add_attr`, `del_attr` | Background of added and deleted lines |
| `add_emphasis_attr`, `del_emphasis_attr` | The changed words within a line |
| `add_marker_attr`, `del_marker_attr` | Gutter marker and line number of changed lines |
| `added_attr`, `deleted_attr`, `modified_attr`, `renamed_attr` | File names, by status |
| `header_attr` | File headers |
| `gap_attr` | *N unmodified lines* rows |
| `number_attr` | Line numbers of unchanged lines |
| `notice_attr` | Notices such as *Binary file not shown.* |
| `muted_attr` | Secondary text, such as the labels of the totals |
| `comment_attr` | The rows of a comment |
| `comment_border_attr` | The bar left of a comment |
| `comment_header_attr` | The first row of a comment, such as *You · line 41* |
| `comment_outdated_attr` | The label of an outdated comment |
| `comment_badge_attr` | The comment counts of the tree |
| `text_attr` | Everything else |

A theme's green and red are made for text, so the background of a
changed line keeps 40% of a named color and takes the rest from your
theme's background: darker on a dark theme, lighter on a light one, with
the code on it still readable. Set `add_attr` or `del_attr` to a hex
color, such as `{"bg": "#203a20"}`, to use it exactly as it is.

The rest follows the settings it shares with the editor and the prompts:

- The line under the cursor and the selection look as they do in the
  editor.
- The hatch facing an added or deleted line in the split view is the
  editor's end-of-file hatch.
- The buttons of the toolbar and the settings panel look like the
  buttons of the prompts, including their images when your theme sets
  them.
