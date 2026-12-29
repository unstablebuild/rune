# Private preview and activation

## Checking your work
Take a baseline screenshot before editing, and another after each revision.
Use the rendered result to judge proportions, spacing, legibility and seams.

Check a staged version in a private Rune instance with the `rune_gui` tool, so
the user's Rune keeps their current version until the new one is ready:

1. `["config", "include:\n  - $RUNE_DATADIR/etc/hud-<theme>-v<N>/config.yaml\n"]`
   makes the instance load that version. The instance shares the user's
   `$RUNE_DATADIR/hud` and `$RUNE_DATADIR/etc`, so the version's URIs
   resolve, but it starts from Rune's defaults otherwise: add any key outside
   the theme that a surface you check depends on, such as the editor mode.
2. `["start"]`, then `["exec", "workspaceready"]`.
3. Open what you need to see with Rune commands and keys:
   `["exec", "windownew right"]` for a second tile, `["exec", "edit <file>"]`
   for an editor, `["keys", "{prompt}"]` for the command prompt.
4. `["screenshot"]` reads the instance's config again, applies the keys listed
   below and returns the image.

Reproduce the effective **appearance** stack: same relevant include order,
font size, editor mode, palette and personal overrides. Substitute the staged
version for the prior one. Never copy secrets or launch a user's actual
projects. The private data directory doesn't share every installed package
path. Resolve missing assets or simulate only the relevant appearance keys
in private config; disclose differences. A theme working alone isn't proof
that it works over an earlier one. In particular, check inherited shader
uniforms, old image slots and `focus` overrides. Remove test-only settings
and recheck the version as it will actually be included.

### State checks before activation

For a complete theme walk this table; for a refinement use the relevant rows.
Compare before/after at normal size, then inspect tight joins enlarged. A
screenshot showing an empty pane, permission prompt or error banner instead
of the intended state doesn't count. Mark any inaccessible state unverified.

| Surface | Exercise and inspect |
|---|---|
| Frames and scrollbars | Two tiles plus a float. Use a long file, move to top, middle and end. Trace the right edge through all thumb cells in both focus states; test short and long thumbs. |
| Editor | NORMAL, INSERT, VISUAL or equivalent, long and dirty paths, Git fields and line/column. Switch focus and split. Use a disposable scratch buffer for edits. |
| Agent | Open `agent` with its installed config if available. Inspect empty and wrapped drafts, focused/unfocused, idle and working, both ends of a full and narrow row. Don't send a paid request to populate it. Use private sample literals to check fit if needed and label them as simulated. |
| Interaction | Open `{prompt}` and type a command with help, e.g. `windownew`. Check both divider joints, the tip of the glow and selected text. Reopen after changes. Use a dirty scratch tab for a standard dialog. |
| Navigation | First/last and adjacent tabs; file and workspace rows; working, selected, hover and pressed states where available. Confirm that selection isn't doubled and motion doesn't spill outside the plate. Check menu commands, order and titles. |
| Notifications | Stack short and wrapped messages, check countdown start, moving tip and end. Also inspect `notifications.progress_bar: false` privately. Ensure the lower rail and fill continue in both treatments. |
| Inbox | For theme, background or inbox changes use `console help`, then `programstatus` with actual entries. Distinguish list, selection and live preview. Check progress if available. |
| Wallpaper and motion | Narrow and wide tiles, one full window and splits. Compare multiple phases including near wrap. Trigger the real event, not just a still. See [animations](animations.md) for preview vs startup. |

`rune_gui` takes one command per call. In `keys`, send `<space>` for a space
and `<esc>` separately when leaving a prompt. To catch a short-lived toast,
use this **private preview only** config fragment, then `exec hudpreview`.
`notificationresumeall` resumes the countdown. Don't ship the alias.

```yaml
command:
  aliases:
    hudpreview:
      command:
        - notificationinfo Workspace ready.
        - notificationwarning This is a longer sample message to check wrapping and padding in a narrow window.
        - notificationpauseall
```

If the private installation lacks the Agent executable but the user has it
installed, the private config can point `extensions.rune-agent.path` at that
trusted executable's absolute path. Don't copy provider settings, approve
persistent permissions or bypass trust prompts. Check an empty chat before
assuming an account is needed. If a mock value or forced shader flag is used,
don't report it as a tested live transition, real usage or pointer action.

### Live keys

Keys that are not reloaded live take effect with `["stop"]` and `["start"]`.
The instance plays no sounds, and a surface it cannot show, such as a chat
that needs the user's account, goes in your report as not verified.

`rune_gui` is the only way to check a version. Never capture or reload the
user's Rune, and never add an unfinished version to the user's config to see
it. When you do not have `rune_gui`, or it reports an error you cannot fix
with its own commands (`["log"]` shows why the instance exited), stop: tell
the user the error and leave their config as it is.

Before each capture, Rune reads the instance's configuration again and applies
these keys to every open workspace:

- `animations`: `active_content_tab`, `active_workspace_tab`,
  `command_prompt`, `loading_diffview`, `loading_workspace`, `open_workspace`,
  `pending_tab` (including `reveal`), `screensaver` and `cursor`, every key,
  and the `.kage` files they name. Each plays its new
  setup from the next time it starts; `intro` plays only at startup;
- `browser.window_manager`: `frame_attr`, `focus_frame_attr`, `frame_charset`,
  `focus_frame_charset`, `floating_frame_charset`, `focus_floating_frame_charset`,
  `focus_window_bar_charset`, `scroll_bar_attr`, `scroll_bar_charset`,
  `focus_scroll_bar_charset`, `scroll_bar_char`, `scroll_bar_hover_char`,
  `background_attr`, `focus_background_attr`, `background_graphics`,
  `focus_background_graphics`, `window_bar`, `window_bar_charset`,
  `close_icon` and `close_icon_attr`;
- `browser.frameunion_charset`;
- `browser`: `focus_tab_attr`, `non_focus_tab_attr`, `focus_tab_icon_attr`,
  `non_focus_tab_icon_attr`, `focus_tab_highlight_attr`, `hover_tab_attr`,
  `focus_tab_highlight_char`, `tab_images`, `focus_tab_highlight_graphics` and
  `tab_sounds`;
- `browser.prompt`: `text_attr`, `highlight_attr`, `hover_attr`,
  `clicked_attr`, `background_attr` and `images`;
- `command`: `frame_charset`, `separator_charset`, `element_attr`,
  `focus_element_attr`, `matched_text_attr`, `manual_attr`, `show_manual`
  and `show_progress_hint`, from the next prompt opened;
- `editor.status_bar`: `layout`, `background_attr`, `foreground_error_attr`
  and `focus`;
- `extensions.rune-agent.config.status_bar`, every key,
  `extensions.rune-agent.config.input_box_frame_charset`, the compose box
  colours and `extensions.rune-agent.config.focus`;
- `gui`: `quick_menu`, `quick_menu_sounds`, `themes`, `default_theme`,
  `sound_volume` and `app_icon`;
- `notifications`: `attr`, `background_attr`, `frame_charset`, `padding`,
  `progress_bar` and `progress_format`;
- `program_status`, every key;
- `terminal.bell`;
- `workspace`: `wallpaper_shader`, `wallpaper_image`, `wallpaper_image_ascii`,
  `wallpaper_ascii`, `wallpaper`, `wallpaper_attr`, `wallpaper_background_attr`,
  `wallpaper_density_characters`, the `focus_` version of each of those
  wallpaper keys, `focus_tab_highlight_char`, `tab_images`,
  `focus_tab_highlight_graphics` and `tab_sounds`;
- `sounds`.

The capture cannot show `gui.app_icon`: the desktop draws the icon outside
Rune's output. Inspect the icon file itself, downscaled to 16, 32 and 256 px
(`magick icon.png -resize 16x16 icon-16.png`), then tell the user where to
look: the Dock and the Command-Tab switcher on macOS, the taskbar or window
title on Linux.

Rune also reads again every image these keys name, including a file you
overwrote at the same path. Existing prompts retain their style until reopened;
open notifications and an open program status inbox take the new style at once.
`gui.default_theme` and `gui.sound_volume` apply only when they differ from the
values Rune read last, so a theme or volume the user picked since stays. The
agent redraws its own status bar and compose box a moment after Rune reloads;
if a capture still shows the old ones, capture again.
Do not assume every configuration key is live-reloaded: the exceptions are
listed under Apply and verify. Inspect the surfaces visible in the capture;
do not claim to have verified a prompt or state that was not shown.

## Apply and verify
Capture a screenshot with `rune_gui` and inspect the result after each
revision. For the keys under Checking your work, the capture also applies the
change. Do not restart or reload the user's Rune or the agent's own
workspace: that can interrupt the conversation and running work. The
`rune_gui` instance is yours to stop and start.
For focus styles, capture with two tiles and a floating window open, so the
focused and unfocused states, and a float over the panel, show in one
screenshot. Capture once more with the command prompt open, and once with one
of Rune's standard prompts open, such as the prompt that closing a tab with
unsaved changes opens: make one in the instance with commands and keys. Crop
and enlarge (4x or more) the seam between the two tiles, a frame corner, the
compose box's corners and bottom edge, the command prompt's corners and
separator, the standard prompt's message and edges, and both ends of each
status bar, in both states. On each side of every line, sample the pixel
colour: outside must be the theme background, inside the pane colour of that
state. Behind the standard prompt's text and along the inside of its frame,
the colour must be the same as the rest of its interior. A band, halo, notch,
square corner or lighter rectangle in any crop means the work isn't done.

| Change | Takes effect |
|---|---|
| A key listed under Checking your work, or an image it names, even overwritten at the same path | The next screenshot, in every open workspace |
| Any other `browser.*`, `command.*` or `extensions.*` key | `workspacereload` in the focused workspace, or `rune_gui` `stop` and `start` |
| Any other `gui.*` key, `animations.intro` | `rune_gui` `stop` and `start`. Once included, the user's Rune needs a restart, or `:guiwindownew` for a fresh process |
| A sound file overwritten at the same path | The next time it plays |
| The wallpaper image or shader file overwritten at the same path | The next screenshot or `workspacereload` |
| Any other image overwritten at the same URI | Never: give it a new URI |

Check a change that needs a restart with `rune_gui` `stop` and `start`. Once
the user's include list selects the version, tell the user once which of its
changes need their Rune restarted. Do not ask the user for screenshots, and
do not claim to have verified what no `rune_gui` capture showed.

**Errors:**
- Config errors appear as notifications after the reload, so the screenshot
  shows them. If the configuration file does not parse, no new styles are
  installed. Correct the edit and capture again. `["log"]` shows the
  `rune_gui` instance's log.
- An invalid URI rejects its whole `graphics` table. Correct the URI instead
  of assuming the previous images will remain.
- An unreadable wallpaper image or shader file is a config error. A shader
  the GPU rejects is reported in a notification.
- An unreadable app icon shows a notification and restores the default icon.
- Other missing or unreadable images use their slot fallback; separator
  junctions try the vertical side image before the rune, as in [joins](joins.md).
  Load failures log a warning to the file named by `log_path`.

### Finish

Stop the private instance. Re-read the user's include list in case it changed.
Follow [configuration](configuration.md) for activation and rollback. Report
the effective result, not a version-by-version changelog. Explain any blocker
such as a pinned gauge width, what still requires activation and what couldn't
be observed. Give a direct preview command when useful. Never add a shortcut
just to demonstrate an effect.
