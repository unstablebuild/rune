# Configuration, versions and rollback

Trace only relevant settings through the include chain, then the user's
own overrides. Don't copy credentials, provider settings, unrelated paths
or the entire user config into a preview, report or distributable package.
Before editing note which file wins for each requested change. For example,
`gui.default_theme`, a pinned `animations.cursor.shader` or an explicit
`extensions.rune-agent.config.status_bar.gauge_width` can defeat the theme.
Explain blockers early. Verify with the override in place. If useful preview
the theme default separately, but never claim the default is active.

If the user requested a portable Rune theme package, keep its overlay and
assets in the designated theme project. Use `$RUNE_DATADIR/lib/$RUNE_PKG_ID/`
for package assets (prefix with `file://` for image slots). For a local
preview stage a copy with versioned `etc` paths, not package placeholders or
personal absolute paths. Don't edit an installed package's managed overlay.
For package-only requests do not activate it in the user's configuration.

## Local installation

- **Data directory:** read `$RUNE_DATADIR` yourself with
  `printf '%s\n' "$RUNE_DATADIR"`, including when it names a development
  installation. Do not dump the full environment, which can contain credentials.
- **Config:** the user's config is `$RUNE_DATADIR/config.yaml`, or
  `config.star` if the YAML file is absent, unless the user supplied another
  path. Read it, and the files it includes, to learn the current theme and
  which keys the user sets, but put every theme key in the staged version's
  `config.yaml`, never in the user's config. Do not create a new default
  config over an unidentified installation. Ask only if these checks leave a
  genuine ambiguity or access blocker, not as a routine first step.
- **Versions:** each version of a theme is a directory,
  `$RUNE_DATADIR/etc/hud-<theme>-v<N>/`, holding its `config.yaml` and its
  sprites. `$RUNE_DATADIR/hud/<theme>/` keeps what the versions share: the
  manifest, sources and unchanged shared assets. Give changed shared assets
  a new path; a rollback must restore the old art and sounds too. Copy assets
  from elsewhere (such as `~/Downloads`) into these directories before
  referencing it.
- **Manifest:** keep `hud/<theme>/manifest.yaml` up to date:

  ```yaml
  theme: ember
  version: 3              # the v<N> the user's include list selects
  background: "#0c1015"
  focus_background: "#131b24"
  accent: "#a6d6f1"       # interaction accent
  light: top-left         # where every surface is lit from
  art_direction:
    style: cinematic high fantasy
    medium: realistic painted scenes and engraved icons
    mood: quiet, weathered
    materials: [blued steel, chased silver]
    ornament: engraved ends, plain reading surfaces
    motion: slow reflections, no motion behind type
    avoid: [glossy buttons, heavy bloom]
  outsets:
    scroll_bar: {left: 1}
    window_bar: {top: 0, bottom: 0, sides: 0, inward: 0, horizontal_top: 0}
    separator: {top: 1, bottom: 1, inward: 1}
    prompt: {top: 1, bottom: 1, sides: 1}
  ```

- **Editing the config:**
  - Start a version by copying the current one to
    `etc/hud-<theme>-v<N+1>/` and pointing the URIs in its `config.yaml` at
    the new directory, then make every change there. A new version always has
    new URIs, so no cached image hides a change.
  - The user's config selects a version with one include entry, added only
    once the version is checked. In a YAML config, append
    `$RUNE_DATADIR/etc/hud-<theme>-v<N>/config.yaml` as the last item of the
    top-level `include:` list, creating the list if it is missing. In a
    Starlark config, add
    `include("$RUNE_DATADIR/etc/hud-<theme>-v<N>/config.yaml")` after the
    file's last `include()` call, or at its top if it has none. Included files
    apply in order, so the last one overrides the theme keys of those before
    it.
  - If the list already includes an earlier version of the theme, remove
    that entry and append the new one last, so the list holds one version of
    the theme. Putting the earlier entry back rolls the theme back.
  - The user's own settings override everything they include, so a theme key
    the user set stays in effect. Do not remove it: name it in your report.
  - A theme made before versions lived under `etc` is included from
    `$RUNE_DATADIR/hud/<theme>/config.yaml`, with sprites in
    `hud/<theme>/v<N>/`. Stage its next version under `etc` as above and
    replace the old entry with the new one, last in the list; keep the old
    files for rollback.
  - Patch only the keys you change, as text. Never round-trip a config file
    through a YAML library: it drops comments.
  - Rune reads the config again when an included file changes, so once the
    user's config includes the version, a save is enough to apply its live
    keys there. That is why the included version stays as it is and the next
    change goes in a new one.

Layout of a theme:
```
hud/<theme>/
  manifest.yaml
  wallpaper.png
  wallpaper.kage
  textures/<name>.png                    (more images for the shader)
  sources/<name>.png, <name>.prompt.txt
  sounds/<cue>.wav
etc/hud-<theme>-v<N>/
  config.yaml
  icon.png
  frame/{normal,focused,prompt}/<slot>.png
  panel/{normal,focused}/<slot>.png      (the 8 frame slots and center)
  scroll/{top,middle,bottom,hover-top,hover-middle,hover-bottom}.png
  scroll/focused-{top,middle,bottom,hover-top,hover-middle,hover-bottom}.png
  window-bar/{left,middle,right}.png
  separator/{left,horizontal,right}.png
  status/{normal,focused}/<name>.png
  inbox/{normal,focused}/<name>.png
  quickmenu/{idle,hover,pressed}/<button>.png
  button/{idle,selected,hover,pressed}/{left,middle,right}.png
```
Use lowercase kebab-case file names, with no spaces, `?`, `#` or `%`: they
would need percent-encoding in a `file://` URI.
