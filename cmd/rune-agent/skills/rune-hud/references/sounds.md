# Sounds
- **Registry:** `sounds:` maps a name to a file path, another name, or `""` to
  silence it.
  - Paths may use `$RUNE_DATADIR`, `$HOME` and `file://`.
  - Name your own sounds `hud-<theme>-<cue>`. A name can't contain `/`.
- **Reserved names:** `error`, `warning`, `info` and `success`. Mapping one of
  them overrides its built-in tone everywhere Rune plays it.
- **Installed pack:** check `sounds:` for `uisfx-<pack>-<cue>` entries before
  generating anything.
  - Packs: arcade, cinematic, dreamy, glass, mechanical, minimal, organic,
    rubber, scifi, soft, studio and zen.
  - The 78 cues include hover, press, release, select, open, close, error,
    warning, success, blocked, expand, collapse, toggle-on and toggle-off.
  - Reference a cue by name (`click: uisfx-glass-press`). Write new files only
    for sounds the pack doesn't have.
- **Hooks:**
  - `terminal.bell`;
  - `program_status.sounds` with `blocked`, `error`, `done` and `working`;
  - `gui.quick_menu_sounds` with `hover` and `click` for both built-in and
    custom buttons on every GUI platform.
  - `browser.tab_sounds` and `workspace.tab_sounds` with `hover`, when the
    pointer moves onto a tab not in focus, and `click`, when a tab is clicked.
  - Only if the user requests command wiring: make it a `command.aliases` entry whose steps end with
    `guisound <name>`, then bind the alias, or use it as a quick menu `command`.
- **No hooks** exist for prompt buttons, window bars, the scroll bar or status
  bars. Don't invent keys for them.
- **Files:**
  - WAV, MP3 or Ogg Vorbis, decoded to 48 kHz stereo.
  - Only the first 10 s plays.
  - Suggested lengths: hover 20 to 60 ms, click 40 to 120 ms, status cues 150
    to 600 ms.
  - Start with no leading silence, peak at -3 dBFS, and keep hover quieter than
    click.
- **Volume:** `gui.sound_volume`, from 0 to 1. The user can audition a sound
  with `guisound <name>`.

```yaml
sounds:
  hud-ember-hover: $RUNE_DATADIR/hud/ember/sounds/hover.wav
  hud-ember-click: $RUNE_DATADIR/hud/ember/sounds/click.wav
  warning: uisfx-glass-warning
terminal: {bell: uisfx-glass-blocked}
program_status: {sounds: {blocked: warning, error: error, done: success}}
gui: {quick_menu_sounds: {hover: hud-ember-hover, click: hud-ember-click}}
browser: {tab_sounds: {hover: hud-ember-hover, click: hud-ember-click}}
workspace: {tab_sounds: {hover: hud-ember-hover, click: hud-ember-click}}
```
