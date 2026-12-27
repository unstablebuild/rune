---
sidebar_position: 1
---

# Go SDK

The [Go SDK](https://github.com/unstablebuild/rune-go-sdk) covers Rune's
complete extension API. Install it into your module:

```bash
go get github.com/unstablebuild/rune-go-sdk
```

Requires Go 1.25 or newer.

## A basic extension

The example below is the wiring half of the SDK's
[`examples/snippets`](https://github.com/unstablebuild/rune-go-sdk/tree/main/examples/snippets),
a complete extension that adds a `snippets` command for storing and reusing
text. `main` does only metadata and wiring; the logic lives in a handler
typed against SDK interfaces so it stays testable.

```go
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/api/extensionapi"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
)

func main() {
	meta := extensionapi.Metadata{
		DeveloperID:      "rune-sdk-examples",
		DeveloperKey:     "1234",
		DeveloperEmail:   "your@email.com",
		ExtensionID:      "snippets",
		ExtensionName:    "Snippets",
		ExtensionVersion: "0.1.0",
		Permissions: extensionapi.NewPermissions(
			extensionapi.PermissionStorage,
			extensionapi.PermissionEditor,
			extensionapi.PermissionCommands,
			extensionapi.PermissionFileSystem,
			extensionapi.PermissionBrowserResourceOpener,
			extensionapi.PermissionBrowserWindowManager,
			extensionapi.PermissionNotifications,
		),
	}

	if err := extensionapi.ServeWorkspaceExtension(
		extensionapi.FuncWorkspaceExtension(run), meta,
	); err != nil {
		slog.Error("snippets exited", "error", err)
		os.Exit(1)
	}
}

// run wires capabilities, subscribes to editor events, and registers the
// command, then returns. ServeWorkspaceExtension owns the lifetime.
func run(ctx context.Context, ws *extensionapi.Workspace, cfg config.Config) error {
	s := newSnippets(
		ws.Storage(ctx),        // persist snippets across sessions
		ws.Editor(ctx),         // insert bodies at the cursor
		ws.FileSystem(ctx),     // back scratch buffers with real files
		ws.ResourceOpener(ctx), // open those buffers in a tab
		ws.WindowManager(ctx),  // focus the tab that was opened
		ws.Notifications(ctx),  // report success/failure to the user
	)

	events := []textapi.EventType{
		textapi.EventTypeSelection,
		textapi.EventTypeFlush,
		textapi.EventTypeClose,
	}
	if err := ws.Editor(ctx).SubscribeEvents(events, s); err != nil {
		return fmt.Errorf("subscribe events: %w", err)
	}

	manual := textapi.CommandManual{
		Name:     "snippets",
		Summary:  "Insert, edit, copy, or delete reusable text snippets.",
		Synopsis: "[insert|edit|copy|delete] <name>",
	}
	if err := ws.RegisterCommand(manual, s); err != nil {
		return fmt.Errorf("register command: %w", err)
	}
	return nil
}
```

`ServeWorkspaceExtension` writes the metadata to Rune, reads back the
connection config, and serves until shutdown. Each `Workspace` accessor
returns a typed client into the host:

| Package | Capability | Accessor |
| --- | --- | --- |
| `extensionapi` | Handshake, `Workspace`, command registration | (none) |
| `textapi` | Editor and text operations, editor events, commands | `Editor`, `RegisterCommand` |
| `storageapi` | Document storage and persistence | `Storage` |
| `browserapi` | Windows, tabs, opening files and links, notifications | `WindowManager`, `ResourceOpener`, `Notifications` |
| `workspaceapi` | URI resolution, file operations, watchers, command execution | `FileSystem`, `Executor` |
| `semanticapi` | Language-server operations (definition, references, rename, diagnostics, and more) | `LSP` |
| `llmapi` | LLM access (models, token counting, messages) | `LLM` |
| `debugapi` | Debug-adapter control | `Debugger` |
| `syntaxapi` | Tree-sitter structural search and queries | `Parser` |
| `diffapi` | The open code review, its events, comments and toolbar buttons, and destinations for submitted reviews | `Diff` |
| `config` | Merged host configuration | `Config` |

Every accessor is gated on the matching permission declared in `Metadata`.

## Restore tabs across sessions

When a workspace is reloaded or reopened, Rune restores the window layout and
the files in it, but it cannot recreate the content of a tab your extension
created with `WindowManager.Tab`. It shows a placeholder tab with the same
URI, icon and name where the tab was, and asks your extension to open it
again once you register a resource opener for the scheme of those tab URIs:

```go
if err := ws.RegisterResourceOpener("snippets", s); err != nil {
	return fmt.Errorf("register resource opener: %w", err)
}
```

`s` implements `textapi.ResourceOpenHandler`, whose `OpenResource`
receives the tab URI and returns its content, a `browserapi.Handler`, the way
`WindowManager.Tab` would have been given it. Rune shows the content in the
placeholder's place, wherever the user keeps the tab by then, and closes it
once the tab is closed; do not create the tab or install it into a window
yourself. The URI remains the tab's identity, e.g. for
`WindowManager.SetTabStatus`. A returned error is shown on the
placeholder, which the user can close, and a later registration, e.g. after
a restart, is asked again. Only tabs that were shown in a tiled window are
restored.

A resource opener is not a command: it never appears in the command prompt.
If your extension restarts and registers the scheme again, the new
registration replaces the old one. Rune versions that predate resource
openers fail the registration with a `codes.Unimplemented` status.

## Read, comment on and receive code reviews

`Workspace.Diff` gives you the reviews the user writes in
[`diffview`](../../learn/diffview.md). Only the user opens, closes and
submits them; your extension reads them, comments on them, adds buttons
to their toolbar or adds places a review can go. Declare
`extensionapi.PermissionDiff` to use it.

`Current` returns the open review with the summary and comments written so
far, or `ok` false when no review is open. Reading changes nothing, so
call it as often as you like. `Subscribe` hands an `EventHandler` an
`EventOpen` when a review opens, an `EventChange` when its summary or
comments change, and an `EventClose` when it closes, until its context
ends. Each event carries the review as it stands.

`AddComments` adds comments to the open review whose `Root` and `Head`
are the ones you name, and fails with `diffapi.ErrNoReview` when no such
review is open. Set each comment's `Author` to the name the review labels
it with, as *Agent · line 41*; the user edits, deletes and submits it like
their own, and `Markdown` leaves `Author` out, so a submitted review reads
as the user's. The errors it returns line up with the comments, a nil one
meaning that comment was added. It refuses a comment on a file the review
doesn't show, on lines its destination doesn't take, as GitHub takes only
lines near a change, or with a blank `Body`. A comment without a `Quote`
is given one from the review's lines, and one whose `Quote` no longer
matches them moves or turns outdated, as the user's comments do:

```go
errs, err := ws.Diff(ctx).AddComments(ctx, r.Root, r.Head, []diffapi.Comment{{
	Path:   "main.go",
	Author: "Linter",
	Start:  diffapi.Position{Side: diffapi.SideNew, Line: 40},
	End:    diffapi.Position{Side: diffapi.SideNew, Line: 40},
	Body:   "This error is dropped.",
}})
```

`RegisterAction` offers your action to the user until its context ends or
your extension disconnects. By default it is a button on the review's
toolbar. Clicking it calls your action's `Run` with the review as it
stands, and the review stays open; a second click while `Run` is at work
does nothing. Once `Run` returns, Rune shows `Message` and opens `URL` the
way the user opens links, as it does a posted pull request review. An error
is shown as a warning instead:

```go
type lintAction struct{ diff diffapi.Service }

func (a lintAction) Run(ctx context.Context, r diffapi.Review) (diffapi.Result, error) {
	cs, err := lint(ctx, r)
	if err != nil {
		return diffapi.Result{}, err
	}
	if _, err := a.diff.AddComments(ctx, r.Root, r.Head, cs); err != nil {
		return diffapi.Result{}, err
	}
	return diffapi.Result{Message: fmt.Sprintf("%d findings.", len(cs))}, nil
}

err := svc.RegisterAction(ctx, diffapi.ActionConfig{Label: "Lint"}, lintAction{diff: svc})
```

With `Submit` set, the action is a destination of the review instead: the
prompts that submit and close a review offer your label after the
review's own destination, and `Run` gets the review with the summary the
user wrote in the prompt. Rune closes the review once `Run` succeeds. An
error keeps the review open with its comments, so the user can try again,
and so does your extension disconnecting while a review is on its way.
`Review.Markdown` renders the review the way **Copy review** does:

```go
type ticketAction struct{}

func (ticketAction) Run(ctx context.Context, r diffapi.Review) (diffapi.Result, error) {
	url, err := fileTicket(ctx, r.Title, r.Markdown(r.Title))
	if err != nil {
		return diffapi.Result{}, err
	}
	return diffapi.Result{Message: "Ticket filed.", URL: url}, nil
}

err := svc.RegisterAction(ctx, diffapi.ActionConfig{Label: "File a ticket", Submit: true}, ticketAction{})
```

## Reloading configuration

The `config.Config` passed to `run` is your extension's block as it was
when the process started. `Workspace.Config` fetches the configuration from
Rune on every call instead, so it reflects the file as Rune last read it:
the shared settings plus your own block under `extensions.<id>.config`.
Other extensions' blocks are left out.

On macOS and Linux, Rune sends each running extension process `SIGUSR2`
whenever it reads its config file again: when the user saves the file or
one it includes, when a package is installed or updated, and before a
[`runectl screenshot`](../runectl.md#screenshots). Install a handler to
apply the change; the SDK installs none, and Go ignores the signal by
default. The handler must tolerate repeats, since a change that does not
concern your extension signals it all the same:

```go
reload := make(chan os.Signal, 1)
signal.Notify(reload, syscall.SIGUSR2)
go func() {
	defer signal.Stop(reload)
	for {
		select {
		case <-ctx.Done():
			return
		case <-reload:
			own, err := ws.Config(ctx).GetConfig("extensions")
			if err == nil {
				own, err = own.GetConfig("snippets")
			}
			if err == nil {
				own, err = own.GetConfig("config")
			}
			if err != nil {
				slog.Warn("reload config", "error", err)
				continue
			}
			s.apply(own)
		}
	}
}()
```

`ctx` stays live until the extension shuts down, so the goroutine may
outlive `run`. A block that no longer exists returns `config.ErrNotFound`,
which you may want to treat as the defaults. Rune captures a screenshot
300 ms after signalling, so redraw promptly; a slower redraw shows up in
the next capture.

## Run and debug it

Build your binary, then start it in a workspace from the
[console](../../learn/console.md):

```
extensions start snippets /path/to/snippets --config '{"key":"value"}'
```

To skip the build step during development, point `extensions start` at the
main package directory instead. The directory must contain `go.mod` and
`go.sum`; Rune builds it with the [`go` package's](../../languages/go.md)
toolchain, as `go -C <package-directory> build`, into a file of its own for
that run and starts the binary (see
[source and package extensions](../extensions.md#source-and-package-extensions)).
The build's output goes to the extension's log, and a build that fails ends
the run.

```
extensions start snippets /path/to/snippets-package
```

Use `extensions logs snippets` to read what the process wrote to stderr
(write diagnostics with `slog`), and `extensions restart snippets`
to pick up a rebuild. The full lifecycle and the permission prompts are
covered in [the development loop](./index.md#the-development-loop).

## Test it

Keep `main` thin and put the logic in a handler typed against SDK
interfaces, as in the example above, so it can be exercised against fakes in
table-driven tests. For extensions that serve UIs, the SDK ships dedicated
harnesses: `comptest` for components and `handlertest` for handlers. The
[`examples/snippets`](https://github.com/unstablebuild/rune-go-sdk/tree/main/examples/snippets)
extension shows the layout and the patterns worth copying.

## Package it

A Go extension is distributed from a **public git repository**: no archive
to build and no per-platform binaries, because Rune compiles it from source
on the user's machine. Put the module at the repo root next to a
`config.yaml` that requires the `go` package and points `path` at the
main package directory:

```yaml title="config.yaml"
requirements:
  - go
extensions:
  snippets:
    path: '$RUNE_DATADIR/lib/$RUNE_PKG_ID'
    config:
      # defaults surfaced in the user's config, editable like any other setting
```

Commit both `go.mod` and `go.sum`: Rune runs the module in read-only module
mode, so the checked-out `go.sum` must already pin every dependency. Push it
to any host Rune can clone over HTTPS (GitHub, GitLab, Bitbucket, or a
self-hosted server) and users install it by its `<host>/<owner>/<repo>` ID:

```
pkg install github.com/<owner>/<repo>
```

Rune clones the repo, installs the `go` package (which provides the
toolchain) first because the overlay requires it, and runs the module as
`go -C <package-directory> run .` (see
[source and package extensions](../extensions.md#source-and-package-extensions)).
Tag a commit to give users a pinnable version. See the
[packages guide](../packages.md#distributing-from-a-git-repository) for the full format
and how versions work.
