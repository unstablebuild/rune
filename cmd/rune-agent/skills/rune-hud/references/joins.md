# Anchors, joins and fallbacks

See [surface dimensions](surfaces.md) for slot names and abbreviations. Use
[shader images](shaders.md) for the corresponding Kage contracts.

## Where the anchor cell sits in each image
Line up rails and seams across slices at these positions.

**Window frames:**
- Edges are one cell thick.
- Keep the line at the cell's outer edge, where the default `▔ ▁ ▏ ▕`
  characters sit, so content keeps its spacing.
- Corners must meet both edges at the far side of the cells they cover:
  the corner's cell, or with `corner_width` and `corner_height`, the last
  cell along each edge.

**Window background panel:**
- The panel covers the whole window, frame cells included. Corners are one
  cell, edges one cell thick, and `center` covers the interior; a window
  narrower or shorter than 2 cells shows only `center`.
- Corners share the frame corner's shape: make them transparent where the
  frame corner is transparent, such as beyond a rounded curve, so the panel
  doesn't square the corner off.
- With `fit: tile` the edges and `center` repeat once per cell and must tile
  seamlessly; with `fit: fill` they stretch, so keep them flat along the
  edge.
- The panel is drawn as it is: keep its fill exactly the focused `bg`.

**Scroll bar:**
- The bar's own cell is the image's rightmost column.
- The thumb **replaces the right frame cells**. Transparent pixels there
  don't restore the missing rail. When the rail should look continuous,
  reproduce the frame's vertical profile in every thumb slot, including
  both caps, the single-cell middle and hover variants. Match its inset,
  width, shading and focus brightness. Only the thumb brightens on hover.
  Draw the rail from the **right edge** regardless of the left outset, not
  from the thumb centre. For a shader, composite `thumb + rail*(1-thumb.a)`
  with premultiplied colours. If the same file also draws a divider or
  progress indicator, enable the rail with a scrollbar-only uniform, not
  just a vertical-orientation test. See [shader images](shaders.md).
- `top_char` and `bottom_char` are used only when the thumb spans 2 cells or
  more.
- The pointer grabs the bar from its outset cells too.

**Command separator:**
- In `left`, the anchor is column 0, row T; in `right`, column I, row T.
  The vertical rail runs along the outer edge and connects above and below.
- Join inward at the same pixel Y within the anchor row as the chosen
  `horizontalbottom` tile's rail, not necessarily the cell centre. Author the
  complete three-way junction: a successful image replaces the side sprite
  at its anchor, rather than drawing over that sprite.
- `horizontal` repeats once per interior cell, including the one-cell
  horizontal padding. It is always 1×1, regardless of junction outsets.
- Ends draw last. Their top/bottom/inward outsets are clipped to prompt bounds,
  not resized at edges. They reserve no layout space and expand no pointer hit
  area; they can cover content. Keep ornaments small and unused pixels clear.

**Window bar:**
- In `left`, the bar's first cell is at column S, row T.
- In `right`, the bar's last cell is at column I+C−1, row T.
- In `horizontal`, the bar is the last row.
- The close icon and title are drawn over the bar row.
- Each end covers C cells of the bar in place of `horizontal`, and its
  inward outset reaches over `horizontal` past them. The title stays out
  of those C cells. The close icon doesn't: it stays in the bar's second cell.
- The end images are drawn last. Their outsets cover window content and are
  clipped to the window area. They don't change what the pointer can grab.
- Because they draw last, the `left` image covers the close icon when C is
  above 1 or I above 0. Keep C at 1 and I at 0, or leave the icon's cell
  transparent. Colour the icon from the palette with `close_icon_attr`, and
  check it in a capture with a floating window open.

**Agent compose box frame:**
- Use `extensions.rune-agent.config.input_box_frame_charset.graphics` for
  a dedicated quieter inset, not a window frame shrunk to one text row.
  Match `input_box_attr.bg`, `input_box_placeholder_attr.bg` and
  `input_background_color`; let `input_box_frame_attr.bg` follow the pane.
  Keep ornaments below the writing line and clear of the status bar.
- Centre each rail in its cell: halfway across the cell's width at the sides,
  halfway down its height at the top and bottom. Turn the corners on those
  same centre lines. The text then has equal padding inside the box and out.
  Unlike window frames, don't put the rail on the cell's outer edge.

**Prompt buttons:**
- In `left`, the label's first cell is at column S, row T.
- In `middle`, the label is row T.
- In `right`, the label's last cell is at column 0, row T.
- A label one cell wide is covered by both `left` and `right`.
- The images go under the label's text. The label keeps the foreground of
  `browser.prompt.{text,highlight,hover,clicked}_attr` by state, and its
  background is dropped. Keep row T calm so the label stays readable, and tune
  those attrs' `fg` if it isn't.
- In the search box, the label keeps the foreground of
  `editor.standard.search.button_attr` or `button_hover_attr`, over the
  background of the search box's `attr`.
- Prompts reserve room for the outsets, so a larger T+B makes prompts taller.
  The search box reserves room only for S, and cuts T and B off at its edges.
- Buttons are max(1, 2S) cells apart. With S ≥ 1, neighbouring buttons' outset
  columns touch with no gap, so keep the art off the outer edge of the outset.

**File tabs:**
- In `left`, the name's first cell is at column S; in `right`, its last cell is
  at column 0.
- Rune draws the name on row 1 lifted half a cell, so it sits in the middle of
  the R rows. Keep that band calm so the name stays readable.
- Tabs are as many cells apart as `browser.tab_name_separator` is wide; keep 2S
  within that, or neighbouring outsets overlap.
- The bar leaves S blank cells before the first tab and at least S after the
  last, so every tab's outset shows.
- The highlight covers row 0 of the focused window's tab only, cell by cell,
  over the tab images and under the name's lifted half. A highlight one cell
  wide uses `left`.
- A tab activates when the button is released over it, as a quick menu button
  does. `hover` and `pressed` apply only to tabs not in focus: a tab in focus
  keeps `focus` or `focus_window` under the pointer. Draw the states on the
  same canvas, so nothing jumps between them.
- `browser.hover_tab_attr` is layered over the name and icon of the tab under
  the pointer, under any colour the tab has of its own, such as
  `dirty_tab_attr`. Its `bg` fills the blanks of the name too.

**Workspace tabs:**
- The same as file tabs, upside down: Rune draws the name on row 0 lowered half
  a cell, and the highlight covers the last row, under the workspace in focus.
- Tabs are as many cells apart as `browser.tab_name_separator` is wide.
- The bar takes `browser.hover_tab_attr`, but its own `workspace.tab_images`
  and `workspace.tab_sounds`.

**Program status inbox:**
- An entry spans from its marker column to the right edge of the selection.
  In `left`, the marker column is at column S, row T; in `right`, the entry's
  last cell is at column 0, row T. The entry's N rows follow row T.
- N changes from entry to entry, so the images stretch vertically. Keep the
  corner radius small, so the corners still look right when stretched from 2
  to 4 rows, and check entries of different heights.
- The entry's text is drawn over the images; keep the band under it calm.
- Entries are 1 row apart, and the list has 1 cell of padding above and on its
  left: keep T+B and S within 1, or neighbouring outsets overlap.
- The marker covers the selected entry's marker column, row by row, over the
  entry images. A marker one cell tall uses `top`.
- Progress bar images cover the bar's cells, one per cell, over the entry
  images; the percentage label stays as text to the bar's right.

**Status bar `.Image`:**
- The image is `width` × `height` cells, centred on its anchor: the first
  reserved cell.
- The anchor is at column ⌊w/2⌋, row ⌊h/2⌋ of the image, before `x_offset`,
  `y_offset` and the pixel offsets move it.
- An image can extend above the bar into editor or chat content without
  `overflow`. `overflow` permits drawing outside that component's bounds.

**Quick menu:**
- Rune fits each image inside a square without cropping it; the artwork
  within that square need not be square.
- If supplying hover or pressed art, use the same canvas dimensions and
  alignment as idle so the icon doesn't jump when the pointer moves onto it.
- Put any padding inside the art.

## Outset keys
```yaml
browser:
  window_manager:
    scroll_bar_charset: {graphics: {outset: {left: 1}}}
    window_bar_charset: {graphics: {outset: {top: 4, bottom: 2, sides: 1, inward: 3, horizontal_top: 1}}}
  prompt:
    images: {outset: {top: 1, bottom: 1, sides: 1}}
  tab_images: {outset: {sides: 1}}
workspace:
  tab_images: {outset: {sides: 1}}
command:
  separator_charset: {graphics: {outset: {top: 1, bottom: 1, inward: 1}}}
program_status:
  images: {outset: {top: 1, bottom: 1, sides: 1}}
```
Outsets are whole cells, 0 or more. Separator outsets default to zero and
have no `sides` or `horizontal_top` field.

## `mode`
Every `graphics` table takes a `mode`:
- `replace` (the default) hides the character under each image.
- `overlay` keeps it, showing through the image's transparent pixels in its own
  colour, which dimming and the command prompt's focus shader still change.
  Leave the character's path through the image transparent to let them show;
  see Channel glyphs.
- For the window bar, `replace` sits the icon and title on the frame's
  background, and `overlay` keeps the bar's colours behind them.
- A separator's omitted mode inherits the effective command frame mode rather
  than independently defaulting to `replace`. A successful junction image in
  `replace` hides its glyph; `overlay` keeps the separator glyph, not the side
  sprite.
- For the file and workspace tab highlights, `replace` hides
  `focus_tab_highlight_char`, so the tab image shows through the highlight's
  transparent pixels; `overlay` draws the character over both. The highlight
  images draw even when `focus_tab_highlight_char` is `""`.
- For the inbox marker and progress bar, `replace` hides
  `program_status.marker` and `program_status.progress_bar`, so the entry
  images show through their transparent pixels; `overlay` keeps the characters
  in their colours.

`browser.prompt.images`, the `tab_images` tables and `program_status.images`
take no `mode`.

## Fallbacks
- **Tabs:** `focus_window` falls back to `focus`, and `focus` to `non_focus`,
  not to `hover`. `pressed` falls back to `hover`, and `hover` to `non_focus`.
- **Scroll bar:** a missing `top_char` or `bottom_char` uses the middle image,
  and a missing `hover_` image uses the plain one.
- **Command prompt frame:** slots `command.frame_charset.graphics` leaves out
  keep the normal window frame's images, forming the effective command frame.
- **Agent compose box frame:** slots `input_box_frame_charset` leaves out keep
  the default `┌─┐│└┘` runes and draw no image; they don't inherit the window
  frame. `input_box_frame_attr` colours the runes, which `overlay` images show.
- **Command separator:** omitted `graphics.horizontal` inherits that effective
  frame's `graphics.horizontalbottom`. Explicit `horizontal: ""` clears only
  the image, keeping the glyph rule. Missing, cleared, loading or failed
  junction images use the corresponding vertical side image if available,
  otherwise the separator rune; terminal rendering always uses runes. An
  unavailable horizontal image uses the frame's `horizontalbottom` rune, with
  `horizontal_left`/`horizontal_right` near the ends. Ends never inherit corners.
- **Quick menu:** `hover` defaults to `idle`, and `pressed` to `hover`. At most
  24 buttons.
- **Prompt buttons:** `idle` is required whenever any other state is set.
  `selected` (the button the keyboard is on) and `pressed` fall back to `hover`,
  and `hover` to `idle`.
- **Prompt buttons, tabs and inbox entries:** a missing `left` or `right`
  leaves its cells without an image; it doesn't fall back to `middle`.
- **File and workspace tab highlights:** a missing `left` or `right` uses
  `horizontal`.
- **Inbox entries:** `selected` falls back to `hover`, and `hover` to `idle`.
  No state is required: with only `selected`, the other entries keep their
  colours.
- **Inbox marker:** a missing `top` or `bottom` uses `vertical`.
- **Inbox progress bar:** a missing `left` or `right` uses the `filled` or
  `empty` image of the cell it stands in.

## Minimal command separator config
These absolute URIs are placeholders, not existing assets. Replace them with
newly written asset paths and add these keys to the theme's config:

```yaml
browser:
  window_manager:
    frame: true
command:
  show_manual: true
  separator_charset:
    graphics:
      left: file:///absolute/path/hud/theme/v1/separator/left.png
      right: file:///absolute/path/hud/theme/v1/separator/right.png
      outset: {top: 1, bottom: 1, inward: 1}
```

Omitting `horizontal` reuses the effective frame's bottom image (if configured);
omitting `mode` inherits its mode. Set `horizontal` to a new absolute URI only
when a distinct middle tile is needed.

## Keys that look like they take images but don't
Never write images to these:
- `.Image` in `terminal.plugin.bar_layout` or `editor.<mode>.message_bar.layout`:
  a config error.
- `browser.frameunion_charset` and `browser.window_manager.close_icon`:
  characters only.

## Channel glyphs
Rune's GUI font draws `\U00100008`–`\U00100011` itself, as a channel for
`overlay` frame images to frame. Set them as a frame charset's characters, use
`mode: overlay`, and leave the channel transparent in the art: the glyph then
shows through in the frame's colour, dims with the window, and carries the
command prompt's focus shader glow inside the images.
- `\U00100008`–`\U0010000F` are, in order, `topleft`, `topright`,
  `bottomleft`, `bottomright`, `horizontaltop`, `horizontalbottom`,
  `verticalleft` and `verticalright`. Corners turn from one groove into the
  other.
- Draw the rail flush with the cell's outer edge, half the cell's width thick
  at a side and a quarter of its height at the top or bottom. Leave its groove
  transparent: from 1/8 to 3/8 of the cell's width in from a side edge, or
  from 1/16 to 3/16 of its height in from the top or bottom edge.
- `\U00100010` and `\U00100011` branch the left and right channels into a
  bottom one. Set them as `command.separator_charset` `left` and `right`, with
  `\U0010000D` as the command frame's `horizontalbottom`, which the separator
  inherits, to run the channel along the separator too.
