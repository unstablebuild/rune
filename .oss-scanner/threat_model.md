# Threat model

Rune is a GPU-accelerated IDE and terminal multiplexer with an integrated AI
coding agent (Rune Agent). It runs as a desktop app (`rune --gui`), in a
terminal (`rune --tui`) or as a headless node (`rune --headless`), and opens
workspaces on the local disk, over SSH, or on another machine of the same
account over Rune's private network. Everything Rune runs on behalf of the
user runs with the user's OS privileges; Rune's job is to make sure nothing
runs, or leaves the machine, without the user deciding so.

## Where untrusted input enters

Treat all of the following as attacker-controlled:

- **Repository contents**: any file in an opened workspace, including source
  files, `AGENTS.md`, `.mcp.json`, `.rune/config.yaml` (YAML or Starlark) and
  `.rune/policies/*.star`, before the user trusts them.
  Opening a repository must not run code or change Rune's behaviour until the
  user accepts the workspace trust prompt (`internal/ide/workspace_trust.go`,
  `loadWorkspaceConfig` in `internal/ide/config.go`; Rune Agent's own gates in
  `cmd/rune-agent/extension/mcp_trust.go` and `policy_trust.go`).
- **Terminal output**: bytes written to a Rune terminal by any program,
  including output relayed from remote hosts. The emulator is
  `internal/term/vte` (`vteparser`, `vtescanner`, `vtescreen`); it answers
  queries back into the pty and handles OSC 0/2, 8, 22, 50, 52, 133 and 7501.
  By default OSC 52 may write the clipboard but not read it.
- **Model output and tool results seen by Rune Agent**: content from the
  repository, web pages (`web_browser`, `web_search`), MCP servers and command
  output can contain prompt injection. Tool calls go through
  `cmd/rune-agent/agent/agentools`, which must wrap untrusted content, honour
  `agent/toolpolicy`, and run every command through the host's command
  authorizer (`internal/ide/ideauthorizer`).
- **Language servers, debug adapters and Tree-sitter grammars**: LSP/DAP
  messages (`internal/ide/idelsp`, `internal/ide/idedebug`) and the markdown,
  images and URIs they carry (`internal/component/markdown`,
  `internal/component/imageuri`).
- **Network peers**: machines on Rune's private network (`internal/runenet`,
  `internal/tailnet`), which must belong to the same account (or hold an
  explicit grant) before they can reach a workspace; SSH servers
  (`internal/workspace/workspacessh`, host keys in `host_key.go`); OAuth
  loopback callbacks (`internal/llm/claude`, `internal/llm/codex`,
  `cmd/rune-agent/mcp`).
- **Packages and updates**: extension packages, Rune Agent and language
  toolchains downloaded by `internal/ide/idepkg` (signatures in `pkgtrust`)
  and self-updates from `internal/ide/ideupgrade`.
- **Extensions and plugins**: extension processes and `runectl` connect to the
  workspace over a local gRPC socket (`internal/extension/extensionv2`) with a
  per-launch token. An extension may only use the capabilities it declared and
  the user granted (`internal/ide/ideauthorizer/permissions.go`).
- **Other local users** on the same machine: sockets, temporary files and the
  data directory must not let them reach a user's workspace or credentials.

## Components that matter most / least

Most important:

1. `internal/ide/ideauthorizer`: command approval prompts, the scopes an
   approval covers, binding approvals to the SHA-256 of the executables a
   command runs, and extension permission grants.
2. `cmd/rune-agent/agent/agentools`, `cmd/rune-agent/agent/toolpolicy`,
   `cmd/rune-agent/mcp`, `cmd/rune-agent/hooks`, `cmd/rune-agent/extension`:
   anything that lets injected content run commands, write files or reach the
   network beyond what the user's configuration allows.
3. `internal/term/vte`: memory safety is provided by Go, so look for logic
   bugs: replies that inject input into the shell, clipboard access beyond the
   configuration, links that launch handlers, and panics or unbounded memory
   on crafted output.
4. Workspace trust: `internal/ide/workspace_trust.go`, `internal/ide/config.go`,
   `internal/ide/starlarkconfig`, and anything that reads `.rune/` before the
   user trusts it.
5. `internal/runenet`, `internal/tailnet`: peer authorization for remote
   workspaces, files, commands and terminals.
6. `internal/extension`: socket permissions, token scope and expiry, and the
   config (including API keys) exposed to extensions.
7. `internal/ide/idepkg`, `internal/ide/ideupgrade`: signature and checksum
   checks, archive extraction (path traversal, symlinks), downgrade.
8. `internal/workspace/workspacessh`: host key verification.

Least important, or out of scope:

- `docs/`, `dist/`, `deploy/`, `scripts/`, every `testdata/` directory and
  every test-only package (`*test`, `*/test/cmd/*`).
- `cmd/xsandbox` (a harness that impersonates the host to test extensions; it
  is not a security sandbox), `cmd/sshshop`, `cmd/walkbench`,
  `cmd/buildstamp`, `cmd/extension_chaos`, `cmd/extension_color_palette`.
- Commands only compiled into debug builds (`internal/debug.DebugBuild`), and
  the pprof server.
- Vulnerabilities in third-party modules, unless Rune's use of them is the
  bug.

## How to exercise it

- The image has every binary in `/src/bin` and warm build caches. Run tests
  with `go test -vet=off ./<package>/...`; prefix `xvfb-run -a` for packages
  that open a display. `make test` runs the whole hermetic suite with `-race`.
  Tests tagged `e2e` need Docker, real language servers or the network and do
  not run offline.
- The tests in `internal/term/vte/vteparser` and `internal/term/vte` (with the
  harness in `vtetest`) show how to feed crafted output to the emulator.
- `internal/ide/ideauthorizer/ideauthorizertest` builds command authorizers
  the way the IDE does, with a prompter that picks a set answer and records
  each prompt; agent tools have table tests in
  `cmd/rune-agent/agent/agentools`.
- Fuzz targets: `make fuzz-list`, then `go test -run '^$' -fuzz '^FuzzX$'`.
- `bin/rune --tui -d /tmp/runedata` starts the TUI with a throwaway data
  directory. Signing in needs the network, so prefer tests over the binary.

## How we rate severity

- **Critical**: code execution, file access or credential theft by a remote
  party with no user interaction, e.g. a network peer from another account
  reaching a workspace, or a crafted package or update installed without a
  valid signature.
- **High**: code execution, a write outside the user's intent, or credential
  exfiltration triggered by content the user only opens or views: an untrusted
  repository before it is trusted, terminal output, an LSP/DAP message, a web
  page or MCP result that makes Rune Agent run a command without the approval
  prompt. Also: a prompt that misrepresents what will run, an approval that
  covers more than the user picked, an extension using a capability it was not
  granted, or another local user reaching the extension socket.
- **Medium**: reading the clipboard or local files contrary to the
  configuration, launching a URL handler without user action, leaking API keys
  to an extension without the config permission, or a crash that recurs every
  time Rune starts.
- **Low**: a crash, hang or memory blow-up from untrusted input that a restart
  clears, and hardening issues with no demonstrated impact.

## Anything to leave alone

- Actions the user approved in a prompt that accurately described them, and
  what trusted workspace config, granted extensions, or the
  `authorizer.auto_authorize_commands` setting allow by design.
- Prompt injection that only makes Rune Agent do something the user's
  configuration already allows without a prompt. Report it only when it gets
  past a prompt, a trust gate, a tool policy or the untrusted-content markers.
- An attacker who already runs code as the same OS user, or has the user's
  unlocked machine.
- Missing hardening in debug builds and test helpers.
