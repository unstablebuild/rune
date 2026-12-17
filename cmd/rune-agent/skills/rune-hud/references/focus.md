# Focus styles

For the canvas palette see [art direction](art-direction.md). The alpha rules
below describe raster frames. For a shader frame use [InsideColor](shaders.md)
instead of relying on raster flood fill.

The focused window can stand out by its background rather than its frame: a
background colour, optionally a panel image, and focused sprites. It applies
only with more than one window, and only window focus counts: a single window,
or Rune out of focus, shows the normal style.

## Frameless focus: remove the frame lines, mark focus with the background

Use this technique when the user asks for it outright:

- "Remove the window lines and use the background to show what's in focus."
- "No borders", "borderless windows", "get rid of the frames".
- "Highlight the active pane", "make the focused window stand out" without
  asking for a frame colour.

For a cleaner, quieter or more modern look, try this in preview when the
request concerns the whole window system. Compare it with thinner lines.
Use the brief and reference, not a single adjective, to choose. If you drop
the lines, mention that focus is shown by the background.

Don't use it, unless asked, when the user wants frames, or a framed, retro or
pixel-art theme, or when the theme's frame sprites are its identity. Style
the frames' focus with `focus_frame_attr` and `focus_frame_charset` instead.

To apply it, do all of the following:

1. **Blank the frames; don't turn them off.** Keep
   `browser.window_manager.frame: true` and set `frame_charset` and
   `focus_frame_charset` to a space in all eight slots. The frame stays as one
   cell of padding around each window, which takes the window's background,
   and keeps the scroll bar, which draws in its right edge, and edge dragging.
   `frame: false` loses all three and puts neighbouring windows' text side by
   side. Use it only when the user asks for no padding.
2. **Drop the frame images.** Spaces don't hide `graphics`, and slots left
   out inherit. Remove the `graphics` tables from both charsets, or set their
   slots to `""`. Do the same for `floating_frame_charset` and
   `focus_floating_frame_charset` unless the user wants to keep float shadows.
3. **Keep the padding transparent.** Set the `bg` of `frame_attr` and
   `focus_frame_attr` to `default`, or leave it out. An explicit `bg` paints a
   ring of that colour instead of the window's background.
4. **Set the background attrs.** `focus_background_attr.bg` fills every cell
   of the focused window drawn in the default background: the padding, the
   text area and the empty space. `background_attr.bg` does the same for every
   window, a single window included; left out, every window keeps the theme
   background until one takes the focus style. Both work in the terminal UI
   too.
   - **Check the theme first.** When the active theme has a
     `focus_background` (see Colour continuity), it already colours the
     focused window: leave `focus_background_attr` unset, so the colour
     follows the theme when the user switches with `guithemecolors`. Set
     `focus_background_attr` only to override it; the theme's is then
     ignored, and `{}` turns it off. When the theme has none and is defined
     in the user's config (`gui.themes.<name>`), add `focus_background` to
     the theme instead of `focus_background_attr`, for the same reason. Use
     `focus_background_attr` for built-in themes without one, and when the
     terminal UI must show the focus too: it ignores the theme's.
   - Derive the focused colour from the theme background (see Colour
     continuity). It must look like the theme background highlighted, not
     a different colour: a small step brighter, on dark and light themes
     alike. Never darker: the focused pane is the lit one. On a dark theme,
     mix it about 6-8% toward white: furman `#202020` becomes `#2e2e2e`. On a
     light theme, raise each channel by up to about 10 toward 255, leaving
     channels already at 255, as the built-in light themes do: ritchie
     `#f8f8f8` becomes `#ffffff`, pike `#ffffea` becomes `#fffff3`. Don't jump
     a tinted background straight to white (pike to `#ffffff`): that drops
     its tint and reads as another colour. A background already at `#ffffff`
     has no room: give every window a slightly darker `background_attr` and
     set `focus_background_attr` to the theme background. A tint of the
     accent is fine only when the user asks for colour.
   - The step must read at a glance in a screenshot, yet stay small: syntax
     and terminal colours are tuned for the theme background and lose
     contrast on a far-off one. If the focused tile doesn't stand out, raise
     the step a little rather than adding an outline back.
5. **Let content follow.** Cells with a background of their own keep it.
   Leave `terminal.default_attr.bg` and `workspace.wallpaper_background_attr.bg`
   at `default`, and leave the agent's `background_attr.bg` at `default` or
   give it a focused value in `extensions.rune-agent.config.focus`. Status bars
   keep their own background unless the user wants them to follow too: then
   set it in `editor.status_bar.focus` and the agent's `focus.status_bar`.
6. **Turn off union frames.** Set `browser.union_frames: false`, or its
   junction glyphs draw lines where the tab bar meets the blank frames.
7. **Verify with two windows.** Split, so two tiles show: the focused one's
   colour fills its padding and text area, and the other stays on the normal
   background. A single-window screenshot can't show the focus style.

For the furman theme (`#202020`):

```yaml
browser:
  union_frames: false
  window_manager:
    frame: true
    frame_attr: {fg: gray, bg: default}
    focus_frame_attr: {fg: silver, bg: default}
    frame_charset: &blank {topleft: " ", topright: " ", bottomleft: " ", bottomright: " ",
                           horizontaltop: " ", horizontalbottom: " ", verticalleft: " ", verticalright: " "}
    focus_frame_charset: *blank
    focus_background_attr: {bg: "#2e2e2e"}    # the focus cue: 6-8% lighter
    # background_attr: {bg: "#1a1a1a"}        # optional: every window, even a single one
editor:
  status_bar:
    focus: {background_attr: {bg: "#3a3a3a"}} # optional: focused bar follows
extensions:
  rune-agent:
    config:
      focus: {background_attr: {bg: "#2e2e2e"}} # only if background_attr.bg is set
```

## Panels, sprites and inheritance

- `focus_` keys inherit like the floating ones: an absent key keeps the
  normal style, a present key takes the slots it leaves out from the normal
  key, and `""` clears an image slot.
- `background_attr.bg` fills the cells drawn in the default background, and
  `fg` replaces the default foreground, for light panels. Cells with a
  background of their own keep it: selections, the cursor line, status bar
  backgrounds, `terminal.default_attr`, and the agent's `background_attr`.
- The panel goes under every cell background and character. Where a slice
  doesn't draw (the terminal UI, loading, failed) the colour shows instead.
- Leave `focus_frame_attr.bg` unset so the frame takes the focused colour and
  panel. That's all blank frames need. Over frame sprites, Rune paints the
  focused colour inside each line and leaves the theme background outside
  it: see "One colour on each side of a line".
- `editor.status_bar.focus`, `program_status.focus` and
  `extensions.rune-agent.config.focus` are laid over their section key by
  key. Put only the keys that change in them: the focused layout and
  background, the focused inbox images, or the focused compose box frame,
  colours, `background_attr` and `status_bar`.
- The tab bar's joins to the frames cut the panel. Set
  `browser.union_frames: false` for themes with a panel.

A panel on top of the borderless setup, with a focused scroll bar sprite:

```yaml
browser:
  window_manager:
    focus_background_graphics:
      fit: fill
      center: file://$RUNE_DATADIR/etc/hud-custom-v1/panel/focused/center.png
      topleft: file://$RUNE_DATADIR/etc/hud-custom-v1/panel/focused/topleft.png
      # ...the other corners and edges
    focus_scroll_bar_charset:
      graphics: {middle_char: 'file://$RUNE_DATADIR/etc/hud-custom-v1/scroll/focused-middle.png'}
```

## Adding a focus background to a theme

A theme's sprites and colours were painted for one canvas. A focus background
adds a second, and whatever assumed the first shows on it: dark bands around
the compose box, a halo and square corners outside the frame line, a status
bar that disappears, gray text that fades. Reusing the existing sprites
unchanged causes all of these, so never report the reuse as a saving.
A GUI theme with a `focus_background`, such as pike or ritchie, adds that
second canvas by itself: run this audit when a HUD is used with one, too.

Before the first screenshot, audit the theme and fix every finding:

1. **Record both canvases** in the manifest: the normal one (the theme
   background, or `background_attr.bg`) and the focused one
   (`focus_background_attr.bg`, or else the theme's `focus_background`).
2. **Find pixels painted in the normal canvas colour.** Check every sprite
   drawn inside or on the edge of a window: tiled frames, the compose box
   frame, status bar and inbox images, the scroll bar. Count each PNG's
   pixels by colour and alpha with a short script. Opaque pixels in exactly
   the normal canvas colour are masks painted for the unfocused pane. On the
   focused pane they show as bands, notches or rectangles.
3. **Find frame sprites with a painted side.** Frame, prompt, compose box and
   notification sprites must be lines on transparent pixels: Rune paints
   each side for the state it's drawn in. Opaque fills on either side of the
   line, such as an inside fill or an outside painted in the canvas colour,
   are right in one state only. Also find lines with gaps: Rune can't tell
   the sides of a broken line apart, and its cell takes one colour.
4. **Find explicit backgrounds in the normal canvas colour** on surfaces
   inside windows: `scroll_bar_attr`, the agent's `background_attr`,
   `input_box_attr`, `input_box_frame_attr`, `terminal.default_attr`,
   `workspace.wallpaper_background_attr`, `browser.prompt.background_attr`
   and the `program_status` attrs. Set them to `default` so they follow the
   pane, or give the focused value in the section's `focus` block. Prompts
   such as the close-dirty-tabs prompt are floating windows with no `focus`
   block, so theirs must be `default`. Tabs, the command prompt and
   notifications sit outside windows and keep theirs.
5. **Find backgrounds already in the focused colour.** A status bar, compose
   fill or rail sprite in that colour merges into the focused pane and stands
   out on the others. Pick another focused colour, or give those surfaces a
   focused shade in their `focus` block.
6. **Check secondary text.** Gray accents and placeholders were picked for
   the normal canvas, and `dim` text is drawn translucent, so it takes on the
   background under it. On the focused colour, keep secondary text at 3:1
   contrast or more and body text at 4.5:1 or more. Set brighter focused
   colours, or make the step smaller.

Then fix the outlines: drop them ("Frameless focus"), or keep them as line
sprites ("One colour on each side of a line").

## Which colour a transparent pixel shows

| Surface | Inside the line | Elsewhere |
| --- | --- | --- |
| Tiled frame | The window's colour in its state: the focused canvas (`focus_background_attr.bg`, else the theme's `focus_background`) or `background_attr.bg`. | The frame's `bg`; at `default`, the theme background. A panel slice drawn on the cell shows on both sides. |
| Floating frame, prompts included | The window's colour in its state: the focused canvas or `background_attr.bg`, else the theme background. Never the content's own background, so content with one of its own shows a strip of the window's colour along the line. | Whatever is under the window. A panel slice drawn on the cell shows on both sides. |
| Window bar | No inside. | Whatever is under the window. |
| Command prompt frame | `command.element_attr.bg`, else the focused canvas, else the theme background. | Whatever is under the prompt. |
| Compose box frame | `input_background_color`, when set. | `input_box_frame_attr.bg`, else the agent's `background_attr.bg`, else the pane. |
| Notification frame | `notifications.background_attr.bg`, else `notifications.attr.bg`. | Whatever is under the notification. |
| Status bar images | No inside. | The bar's `background_attr.bg`; at `default`, the pane. |
| Scroll bar | No inside. | `scroll_bar_attr.bg`; at `default`, the pane. |

## One colour on each side of a line

A frame sprite draws its line through the middle of a cell, which has one
background. Rune gives each side its own colour (table above): it finds the
side of the line that faces the content, from the transparent pixels the line
encloses, and paints them in the content's colour under the sprite. The
other side keeps the cell's background, which shows what is under the frame.
One set of sprites then works in both states, over any pane and under any
floating window. For that, every frame sprite (window frames, floating
frames, the command prompt, its separator junctions, the compose box and
notifications):

- Draws its line with transparent pixels on both sides. Paint neither side:
  no inside fill, no exterior in a canvas colour.
- Runs the line unbroken across its cell: an edge from one end to the
  other, a corner from one side to the adjacent one. Through a gap, both
  sides connect and the cell takes one colour on both. Pixels under about
  50% alpha count as transparent, so antialias freely.
- Keeps ornaments on the line or outside it. Transparent pixels a closed
  ornament encloses show the outside colour. A corner sprite also needs its
  innermost pixel, in the corner that faces the content, transparent.

The inside colour applies to images at one cell only: outsets and
multi-cell junctions keep the cell's background on both sides. A panel slice
that draws on a frame cell replaces the inside colour there.

Status bar rails aren't frames, and Rune paints no inside for them:

- **Status bar rails.** A rail's rounded ends sit on the bar's
  `background_attr.bg`. To use one rail in both states, set that `bg` to
  `default` and drop `bg` from the `status` attrs: the ends then show the
  pane, and the opaque rail colours the bar. The terminal UI then draws the
  bar without a fill. Otherwise, ship a focused rail with its ends painted in
  the focused colour, in `focus.status_bar.layout`.
