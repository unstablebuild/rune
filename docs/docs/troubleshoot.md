---
sidebar_position: 4
---

# Troubleshoot

## A key binding is not firing

Before assuming the binding itself is misconfigured, take a step back and check
whether the keystroke is even reaching Rune. On macOS in particular, several useful
combinations are claimed by the operating system before any application sees them.
`<ctrl-space>`, for example, is bound by default to "Select the previous input source"
and never makes it through to Rune, even though Rune binds it by default.

### Disable the conflicting shortcut

#### 1. Disable the conflicting macOS shortcut

For `<ctrl-space>` specifically:

1. Open **System Settings → Keyboard → Keyboard Shortcuts…**
2. Select **Input Sources** in the left pane.
3. Uncheck **Select the previous input source** (and **Select next source in Input menu** if you also use `<ctrl-option-space>`).
4. Close the dialog.

The same procedure applies to any other combination that the OS is intercepting:
look under **Keyboard Shortcuts**, **Mission Control**, **Spotlight**, and
**Accessibility** for shortcuts that overlap with the binding you are trying to use.

On Linux, key events are dispatched by your desktop environment, window manager,
or compositor before they reach Rune. Consult the documentation for whichever
component governs input on your system and remove or remap the conflicting shortcut:

- **GNOME:** **Settings → Keyboard → View and Customize Shortcuts**.
- **KDE Plasma:** **System Settings → Shortcuts**, and **System Settings → Window Management → Window Behavior** for window-level bindings.
- **Xfce:** **Settings → Keyboard → Application Shortcuts** and **Window Manager → Keyboard**.
- **Tiling window managers** (i3, Sway, Hyprland, dwm, …): check the relevant config file (for example `~/.config/i3/config`, `~/.config/sway/config`, or `~/.config/hypr/hyprland.conf`) for a `bindsym`/`bind` line that claims the combination, and either remove it or rebind it.
- **Input method frameworks** (IBus, Fcitx, ibus-anthy, …) also intercept keys such as `<ctrl-space>` for input-source switching. Disable the trigger in the framework's settings if you do not need it.

#### 2. Confirm the keystroke reaches Rune with the `keydump` command

Once the OS-level shortcut is disabled, run the `keydump` command inside Rune to see exactly
which key events Rune receives. Press the binding you want to verify. Each keystroke that reaches Rune is printed
as it is decoded. If nothing appears, the event is still being swallowed before it
reaches Rune; revisit step 1 and check for window manager shortcuts that may
also be claiming the combination.

If an Option (⌥) binding prints a character such as `˙` or `¬` instead of
`<alt-h>` or `<alt-l>`, see
[An Alt binding types a character on macOS](#an-alt-binding-types-a-character-on-macos).

## An Alt binding types a character on macOS

On macOS, `gui.alt_modifier` reserves one Option (⌥) key for typing the
characters your keyboard layout places on it, such as `@`, `|` or `{` on many
European layouts. While you hold the reserved key, a chord that types a
character inserts that character instead of triggering an Alt binding. Chords
that type nothing, such as ⌥ with an arrow key, still trigger their bindings.
Rune's first-run setup asks which ⌥ key should type characters and saves your
answer to this setting.

To confirm, run the `keydump` command and press the binding. If you see the
layout character instead of the Alt chord, for example `˙` instead of
`<alt-h>` and `¬` instead of `<alt-l>` on a US layout, the ⌥ key you are
holding is the reserved one.

The setting names the key that types characters, not the key that acts as
Alt: `alt_modifier: left` leaves only the right ⌥ key for Alt bindings. Set it
to the ⌥ key you do not use for shortcuts, or to `none` so both keys trigger
Alt bindings:

```yaml tab
gui:
  alt_modifier: none
```

```python tab
config["gui"]["alt_modifier"] = "none"
```

On a keyboard with a single ⌥ key, choose between Alt bindings (`none`) and
typing layout characters with that key (`left`).

## My remapped key is not honored in Rune

If you remapped a key at the OS level (a common example is making **CapsLock**
act as **Escape**) and Rune still does not respond to it, the keystroke is
usually reaching Rune under its *original* identity rather than the remapped
one.

Confirm this with the `keydump` command: press the key and look at what Rune
reports.

- If `keydump` shows the **remapped** key (for example, you press CapsLock and
  it prints `<esc>`), the remap is reaching Rune and any remaining problem is
  with the binding itself, not the remap.
- If `keydump` shows the **original** key (you press CapsLock and it prints
  `CapsLock`, or nothing at all), Rune is reading the physical key and never
  sees the OS-level substitution.

In the second case, do the remap inside Rune instead, with
[`gui.key_mapping`](./learn/key-mapping.md). It runs after Rune reads the
physical key, so it is not affected by whether the OS substitution reaches the
application:

```yaml tab
gui:
  key_mapping:
    "<capslock>": "<esc>"
```

```python tab
config["gui"]["key_mapping"] = {"<capslock>": "<esc>"}
```

Keys such as CapsLock, NumLock, ScrollLock, and Menu do nothing on their own in
Rune; `gui.key_mapping` is the only way to give them an effect. See
[Key remapping](./learn/key-mapping.md) for the full reference.

## A binding does not fire from my programmable keyboard

With home-row mods or other tap-hold keys on a QMK, ZMK or Oryx keyboard, the
firmware decides whether a press is a tap or a modifier before Rune sees it.
You do not need to remap anything in Rune. Check what Rune receives with
the `keydump` command, then follow
[Programmable keyboards and home-row mods](./learn/key-mapping.md#programmable-keyboards-and-home-row-mods).

## Rune will not start on a machine without a display

Rune links its GPU renderer at build time, but it loads the X11 and OpenGL
client libraries only when it actually opens a window. A machine with no
graphical libraries installed at all can still run Rune as a network node
with no editor, see Network:

```bash
rune --headless
```

`rune --gui`, which is also what a plain `rune` starts, is the one mode
that does need a display. Without one, Rune exits with `no display
available` followed by the reason, and suggests `--tui` or `--headless`
instead. `The DISPLAY environment variable is missing` means the session
has no X server at all, as over SSH without X11 forwarding. `Failed to
open display` means the X server that `DISPLAY` names is not running or
not reachable. `X11: Failed to load libX11` means the X11 client
libraries are missing: install your distribution's Mesa and X11 client
library packages.

Scripting Rune with [`--exec`](./develop/runectl.md#automating-rune-with---exec)
also runs it in GUI mode, so it needs a display too, unless you add
`--offscreen` to run it without a window. On Linux, `--offscreen` needs
Mesa's EGL: if Rune exits with `offscreen mode needs libEGL` or `needs
Mesa's EGL`, install your distribution's Mesa EGL package, such as
`libegl-mesa0` on Debian and Ubuntu.

## The command prompt will not open iwth an external editor

When `editor.mode` is `exo`, Rune embeds a guest editor (such as `vim` or
`nvim`) and forwards your keystrokes to it. If the command prompt never opens,
the most likely cause is that the guest editor is swallowing the key
before Rune can act on it.

The classic case is leaving `command.key` at `:`. Inside `vim`, `:` enters the
editor's own command-line mode, so Rune never sees it and the Rune command
prompt does not open. `vim`, `nvim`, Helix, and Kakoune all bind `:` this way,
so a bare `:` is never a suitable command-prompt key when one of them is your
guest editor. There is no safe activation key that works across every guest
editor, so in `exo` mode you must pick one your guest editor will not capture.

The exo presets default `command.key` to `<shift-meta-p>` for exactly this
reason. If you have overridden it, choose a combination that carries a `meta`,
`ctrl`, or `alt` modifier, which guest editors rarely bind:

```yaml tab
command:
  key: "<shift-meta-p>"
```

```python tab
"command": {
    "key": "<shift-meta-p>",
},
```

`<ctrl-space>` is another common choice, but note that the OS often claims it
(see [A key binding is not firing](#a-key-binding-is-not-firing) above). If the
new key still does nothing, confirm it actually reaches Rune with the `keydump`
command; the guest editor or the OS may be claiming it.

## gopls keeps asking to run govulncheck

gopls prompts when a `go.mod` or `go.work` is created or saved with changed
require/exclude/replace directives. Answering **Always** or **Never** writes
your choice to `gopls/vulncheck/settings.json` under your user config
directory, and gopls stops asking after that.

If you answered **Never** and want the prompt back, delete that file:

- macOS: `~/Library/Application Support/gopls/vulncheck/settings.json`
- Linux: `$XDG_CONFIG_HOME/gopls/vulncheck/settings.json`, which defaults to
  `~/.config/gopls/vulncheck/settings.json`
- Overridable with `GOPLS_CONFIG_DIR`

The file is written on the machine gopls runs on, so over an SSH workspace it
is on the remote host, not your local machine.

To turn the prompt off from Rune config instead, set `vulncheck` to `"Imports"`
or `"Off"` as an initialization option (see
[Vulnerability checks](./languages/go.md#vulnerability-checks)).

## Inspect any process Rune starts

Rune tracks every process it starts. This includes language servers, debug
adapters, extensions, build tools, and other workspace helpers. The process
registry records how they were launched, their parent-child relationships,
their lifecycle, and their standard output and standard error destinations.

Use the console to find a process and inspect its output:

1. Run `process status` and note the process's PID. Use `process tree` when you
   need to identify a child from the command that launched it. Use
   `process audit` instead if the process has already exited.
2. Run `process info <pid>` to inspect its command, arguments, working
   directory, parent process, and lifecycle.
3. Run `process stdio <pid>`.

The report identifies the destination of each stream, followed by up to the
last 32 KiB of captured output. A stream connected directly to a file, socket,
or pseudoterminal is identified by that destination rather than duplicated
into the capture. For example, a language server's stdout normally appears as
`file+net lsp`; this is the socket Rune uses for LSP messages, not a log file.
Server logs appear under the captured stderr destination.

`process stdio` remains available after a process exits, so startup failures
can be inspected post-mortem. If a tee capture reaches its 4 MiB limit, the
report says that capture stopped. Rune removes the current session's capture
directory during a clean shutdown. Files left by a crash remain in the
operating system's temporary directory until its normal cleanup runs. In an SSH
workspace, these commands inspect processes on the remote workspace host.

This provides one troubleshooting path for tools that otherwise expose logs in
different ways. Use it for a language server that fails during initialization,
a debug adapter that exits before connecting, an extension helper that reports
an error, or a build tool whose output was launched in the background.

### Language-server logging

When code intelligence stops working, start with `lsp status` in the console.
It shows whether each language server is running, failed to start, or was
stopped, and its last error. A server that could not be started at all, for
example because its configured path does not exist on the workspace host,
fails with an error such as `no such file or directory` and has no PID. `lsp
info <server>` shows the whole error and the command the server runs with. See
[Managing language servers](./learn/console.md#managing-language-servers-with-lsp).

Go, Python, Rust, and Zig language servers log to standard error, where Rune
captures their output. Their language guides describe how to increase or reduce
verbosity while keeping the same `process stdio` inspection workflow:

- [Go logging](./languages/go.md#language-server-logs)
- [Python logging](./languages/python.md#language-server-logs)
- [Rust logging](./languages/rust.md#language-server-logs)
- [Zig logging](./languages/zig.md#language-server-logs)
