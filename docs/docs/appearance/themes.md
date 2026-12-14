---
sidebar_position: 1
sidebar_label: Themes
---

export const Swatch = ({hex}) => (
  <span style={{
    display: 'inline-block',
    width: '0.9em',
    height: '0.9em',
    backgroundColor: hex,
    border: '1px solid var(--ifm-color-emphasis-300)',
    borderRadius: '2px',
    verticalAlign: 'middle',
  }} title={hex} />
);

# Themes

A theme controls the colors Rune draws with: the editor, the UI, and
syntax highlighting. Rune ships a set of themes out of the box, and you
can add your own entirely from configuration.

## How themes work

Rune renders everything through a small **named color palette** (the
standard terminal color names like `red`, `green`, `blue`, and so on). A
theme is simply a set of overrides for those names: it remaps each name to
the value you want. Because the whole interface references colors by name,
remapping the palette re-themes everything at once, even your terminal's
colors!

Themes live under the `gui` section of your config:

- `gui.themes` is a catalog of named themes.
- `gui.default_theme` picks which one is active at startup.

The default configuration ships sixteen themes and starts on `romero`.

A theme decides what each color name looks like; it does not decide which
parts of your code use which name. For per-capture control over code
colors, see [Syntax Highlighting](./syntax-highlighting.md).

## Switching themes

Change the active theme at any time with the `guithemecolors` command:

```
guithemecolors carmack
```

Run `guithemecolors` with no argument to return to the default. To preview the
named colors live, use the `colorPalette` command.

## What a theme overrides

A theme entry maps color names to values. Each value can be a hex string
(`"#ff2400"`) or another known color name (`"darkorange"`).

Four keys are special:

| Key | Sets |
| --- | --- |
| `foreground` | the default text color |
| `background` | the default background color |
| `cursor` | the cursor color |
| `focus_background` | the background of the window in focus, while more than one is open |

`focus_background` marks the window in focus, and colors the command
prompt, as `browser.window_manager.focus_background_attr` does (see
[Focus styles](./styling.md#focus-styles)). It applies only while your config
sets neither `focus_background_attr` nor `focus_background_graphics`, so a
focus style of your own always wins. Set `focus_background_attr: {}` to keep
the theme's off. A theme without it, or with `default`, leaves the window in
focus on the theme's `background`. The light built-in themes, `pike` and
`ritchie`, set it a shade brighter than their `background`, so the window in
focus looks highlighted rather than recolored. The terminal UI ignores it, as
it ignores the rest of the theme.

Every other key remaps one of the named palette colors. These are
essentially the 8 regular ANSI colors plus the 8 bold (bright) ones, 16 in
total:

| Regular | Default | Bold | Default |
| --- | --- | --- | --- |
| `black` | <Swatch hex="#000000" /> | `gray` | <Swatch hex="#808080" /> |
| `maroon` | <Swatch hex="#800000" /> | `red` | <Swatch hex="#ff0000" /> |
| `green` | <Swatch hex="#008000" /> | `lime` | <Swatch hex="#00ff00" /> |
| `olive` | <Swatch hex="#808000" /> | `yellow` | <Swatch hex="#ffff00" /> |
| `navy` | <Swatch hex="#000080" /> | `blue` | <Swatch hex="#0000ff" /> |
| `purple` | <Swatch hex="#800080" /> | `fuchsia` | <Swatch hex="#ff00ff" /> |
| `teal` | <Swatch hex="#008080" /> | `aqua` | <Swatch hex="#00ffff" /> |
| `silver` | <Swatch hex="#c0c0c0" /> | `white` | <Swatch hex="#ffffff" /> |

## Creating a theme

Add a new entry under `gui.themes` and point `gui.default_theme` at it:

```yaml tab
gui:
  default_theme: mytheme
  themes:
    mytheme:
      foreground: "#e0e0e0"
      background: "#101010"
      cursor: "#ff8800"
      black: "#101010"
      white: "#e0e0e0"
      red: "#cc3333"
      green: "#33aa55"
      yellow: "#d6a23a"
      blue: "#3a78d6"
      fuchsia: "#c06fd0"
      aqua: "#3ac6c6"
      gray: "#202020"
      silver: "#888888"
      maroon: "#8a2a2a"
      olive: "#9a8030"
      navy: "#2a3a6a"
      purple: "#6a3a9a"
      lime: "#5fd06f"
      teal: "#3a9a9a"
```

You do not have to set every color. Any name you leave out keeps its
current value, so a theme can be as small as a couple of overrides.

Rune applies the themes in your config when you save it, and repaints if you
edited the active theme. Then activate one with `guithemecolors mytheme`, or set
`default_theme` to it. A changed `default_theme` switches to its theme at
once; otherwise the theme you picked with `guithemecolors` stays.

## Share your theme

To share a theme, publish it as a [Rune package](../develop/packages.md)
in a public GitHub repository. A theme-only package needs just two files at
the repository root:

```text
.
├── config.yaml
└── README.md
```

Put your theme under `gui.themes` in `config.yaml`, using the same color
names and values as in [Creating a theme](#creating-a-theme). For example:

```yaml title="config.yaml"
gui:
  themes:
    mytheme:
      foreground: "#e0e0e0"
      background: "#101010"
      cursor: "#ff8800"
      blue: "#3a78d6"
```

For a repository you can copy, see the
[Redmond 95 theme](https://github.com/ernestrc/rune-theme-redmond95), which
ships the `redmond95` palette as a package.

Use `README.md` to show a screenshot, describe the palette, and tell
readers how to install and activate it. You do not need an extension or a
build step for a theme package. Add the `rune` and `theme` **GitHub repository
topics** so we can automatically include your theme in the packages section
of the Rune website. After pushing the repository, others can install it from
the [Rune console](../learn/console.md):

```
pkg install github.com/ernestrc/rune-theme-redmond95
```

Installing adds the package's color themes to `gui.themes`, with no restart,
and asks whether to use one:

- Moving between the buttons with ←/→, or hovering over one, shows that color
  theme right away.
- **Enter**, or a click, sets the color theme as `gui.default_theme` in your
  config, so Rune starts with it.
- **Keep** keeps the color theme you had.
- **Esc** goes back to the color theme shown before, without changing your
  config.

When the package sets its own `gui.default_theme`, its button comes first. A
package with more than 10 color themes offers the first 10, and a button that
opens your config; try the others with `guithemecolors`.

Rune changes only the `default_theme` line, keeps your comments, and notes
the value it replaced at the end of the line:

```yaml
gui:
  default_theme: redmond95 # before github.com/ernestrc/rune-theme-redmond95: romero
```

Removing the package with `pkg remove` puts that value back, unless you
changed it since. If your config is a Starlark file, or sets `gui` in a way
Rune can't edit in place (flow style `{…}`, anchors or merge keys), Rune keeps
the color theme for the session and tells you the line to add yourself.

A theme package can also ship the images of a HUD: window frames, tabs,
prompt buttons, status bar ornaments and the rest. Commit the images to the
repository and name them in `config.yaml` with URIs such as
`file://$RUNE_DATADIR/lib/$RUNE_PKG_ID/frame/topleft.png`. Rune fills in the
package's name when it installs it, and its data directory when it loads the
image. Like any other key, an image setting is merged only where the user's
config doesn't set it already.
See [Packages](../develop/packages.md) for installation and versioning details.
