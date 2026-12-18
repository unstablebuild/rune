# Surface sizing and slots

See [joins](joins.md) for anchors, outsets, modes and fallbacks; [frames](frames.md)
for large corners and floating windows; [focus](focus.md) for panels and alpha.
An image slot can also use a [Kage shader](shaders.md). A frame shader paints
`InsideColor` itself, unlike a raster frame. For transitions and live pixels
see [animations](animations.md), not the image table.

Abbreviations:
- **L**: the scroll bar outset `left`.
- **T, B, S, I, H**: the window bar outsets `top`, `bottom`, `sides`, `inward`
  and `horizontal_top`. Prompt buttons use T, B and S too, from their own outset.
  Command separator junctions use only T, B and I from their own outset. File
  tabs use only S, from theirs. Program status inbox entries use T, B and S,
  from theirs.
- **C**: the window bar's `corner_width`, 1 by default.
- **R**: the rows of the tab bar, 2 in the GUI.
- **N**: the rows of a program status inbox entry, 2 to 4: the workspace name
  and the progress bar each add a row only when the entry has one.
- **Tiles →** / **tiles ↓**: one copy is drawn per cell, so the image must tile
  seamlessly in that direction.

| Surface | Key | Images | Cells (w × h) | Fit |
|---|---|---|---|---|
| Window frame | `browser.window_manager.frame_charset.graphics` | `topleft` `topright` `bottomleft` `bottomright` | `corner_width` × `corner_height`, 1 × 1 by default (see "Corners larger than a cell") | fill |
| | | `horizontaltop` `horizontalbottom` (tiles →), `verticalleft` `verticalright` (tiles ↓) | 1 × 1 | fill |
| Focused frame | `browser.window_manager.focus_frame_charset.graphics` | same 8 | same as the window frame | fill |
| Window background | `browser.window_manager.background_graphics` | `topleft` `topright` `bottomleft` `bottomright` | 1 × 1 | `fit`: fill (default) or tile |
| | | `horizontaltop` `horizontalbottom` | (w−2) × 1 | `fit` |
| | | `verticalleft` `verticalright` | 1 × (h−2) | `fit` |
| | | `center` | (w−2) × (h−2) | `fit` |
| Focused window background | `browser.window_manager.focus_background_graphics` | same 9 | same as above | `fit` |
| Floating-only frame | `browser.window_manager.floating_frame_charset.graphics` | same 8 | same as the window frame | fill |
| Focused floating-only frame | `browser.window_manager.focus_floating_frame_charset.graphics` | same 8 | same as the window frame | fill |
| Command prompt frame | `command.frame_charset.graphics` | same 8 | same as the window frame | fill |
| Command separator | `command.separator_charset.graphics` | `left`, `right` | (1+I) × (T+1+B) | fill |
| | | `horizontal` (tiles →) | 1 × 1 | fill |
| Notification frame | `notifications.frame_charset.graphics` | same 8 | same as the window frame | fill |
| Notification progress bar | `notifications.progress_format.graphics` | `start`, `current_tip`, `end` | 1 × 1 | fill |
| | | `current` `remain` (tiles →) | 1 × 1 | fill |
| Agent compose box frame | `extensions.rune-agent.config.input_box_frame_charset.graphics` | same 8 | same as the window frame | fill |
| Focused agent compose box frame | `extensions.rune-agent.config.focus.input_box_frame_charset.graphics` | same 8 | same as the window frame | fill |
| Scroll bar | `browser.window_manager.scroll_bar_charset.graphics` | `top_char`, `middle_char` (tiles ↓), `bottom_char`, and the `hover_` version of each | (1+L) × 1 | fill |
| Focused scroll bar | `browser.window_manager.focus_scroll_bar_charset.graphics` | same as the scroll bar | (1+L) × 1 | fill |
| Floating window bar | `browser.window_manager.window_bar_charset.graphics` | `left` | (S+C+I) × (T+1+B) | fill |
| | | `right` | (I+C+S) × (T+1+B) | fill |
| | | `horizontal` (tiles →) | 1 × (H+1) | fill |
| Focused floating window bar | `browser.window_manager.focus_window_bar_charset.graphics` | same 3, outsets and `corner_width` as the normal window bar | same as above | fill |
| Prompt buttons | `browser.prompt.images.<idle\|selected\|hover\|pressed>` | `left` | (S+1) × (T+1+B) | fill |
| | | `middle` (tiles →) | 1 × (T+1+B) | fill |
| | | `right` | (1+S) × (T+1+B) | fill |
| File tab | `browser.tab_images.<focus\|focus_window\|non_focus\|hover\|pressed>` | `left` | (S+1) × R | fill |
| | | `middle` (tiles →) | 1 × R | fill |
| | | `right` | (1+S) × R | fill |
| File tab highlight | `browser.focus_tab_highlight_graphics` | `left`, `right` | 1 × 1 | fill |
| | | `horizontal` (tiles →) | 1 × 1 | fill |
| Workspace tab | `workspace.tab_images.<focus\|focus_window\|non_focus\|hover\|pressed>` | `left` | (S+1) × R | fill |
| | | `middle` (tiles →) | 1 × R | fill |
| | | `right` | (1+S) × R | fill |
| Workspace tab highlight | `workspace.focus_tab_highlight_graphics` | `left`, `right` | 1 × 1 | fill |
| | | `horizontal` (tiles →) | 1 × 1 | fill |
| Inbox entry | `program_status.images.<idle\|selected\|hover>` | `left` | (S+1) × (T+N+B) | fill |
| | | `middle` (tiles →) | 1 × (T+N+B) | fill |
| | | `right` | (1+S) × (T+N+B) | fill |
| Inbox marker | `program_status.marker_graphics` | `top`, `bottom` | 1 × 1 | fill |
| | | `vertical` (tiles ↓) | 1 × 1 | fill |
| Inbox progress bar | `program_status.progress_bar_graphics` | `left`, `right` | 1 × 1 | fill |
| | | `filled`, `empty` (tiles →) | 1 × 1 | fill |
| Focused inbox | `program_status.focus.<images\|marker_graphics\|progress_bar_graphics>` | same as the inbox rows above | same | fill |
| Editor status bar | `editor.status_bar.layout` | `.Image` elements | `width` × `height` | contain, or `fit "fill"` |
| Focused editor status bar | `editor.status_bar.focus.layout` | `.Image` elements | `width` × `height` | contain, or `fit "fill"` |
| Agent status bar | `extensions.rune-agent.config.status_bar.layout` | `.Image` elements | `width` × `height` | contain, or `fit "fill"` |
| Focused agent status bar | `extensions.rune-agent.config.focus.status_bar.layout` | `.Image` elements | `width` × `height` | contain, or `fit "fill"` |
| Quick menu | `gui.quick_menu[i].sprite` | `idle` `hover` `pressed` | square, each side as wide as 4 text columns | contain |
| Wallpaper | `workspace.wallpaper_image` | a path, or `{path, width, height, fit}` | `width`/`height` in cells or `N%`, default 60% | `contain` (default), `cover` or `fill` |
| Focused wallpaper | `workspace.focus_wallpaper_image` | same as the wallpaper | same | same |
| Shader wallpaper | `workspace.wallpaper_shader`, `workspace.focus_wallpaper_shader` | a built-in (`gradient`, `inferno`) or a `.kage` path, or `{shader, uniforms, images, duration, fps, animate, seed, under_frame}` | the whole window, frame included unless `under_frame` is `false` | computed at the window's size; draws `wallpaper_image` only by reading it as `imageSrc0` |
| App icon | `gui.app_icon` | a path | none: a square image, 256 px or larger | `contain`, centered on a transparent square |

### Requirements
- Frame and scroll bar images are drawn only while
  `browser.window_manager.frame` is true.
- Window backgrounds and their panels are drawn with frames on or off.
- Command separator images require `browser.window_manager.frame` and a
  visible manual/list separator: enable `command.show_manual` and open a
  command with manual content and enough prompt space to display it.
- Window bar images are drawn only while `browser.window_manager.window_bar`
  is true.
- While `notifications.progress_bar` is true the progress bar is the
  notification's bottom row: the frame's `bottomleft`, `horizontalbottom` and
  `bottomright` images are not drawn, and `progress_format.graphics` draws there
  instead, `start` and `end` at the corners, `current` up to `current_tip`, then
  `remain`. Continue both side rails into that row and match its inside fill
  to the body. Keep one unbroken track across `current_tip`; don't use a
  detached scroll end cap there. Check both timer states. Images are not
  tinted by notification level; use `overlay` and leave
  a clear (alpha under 0x20) channel closed in by opaque or translucent pixels,
  such as the face above and a shadow below, and Rune fills it with the level
  colour. Clear pixels that reach the outer edge (the bottom, or the outer side
  of `start` and `end`) show what is under the notification, so a channel open
  to the edge stays uncoloured. Keep the exterior transparent and the shadow
  translucent rather than painting the canvas colour into them.
- Rune draws the quick menu on every GUI platform. The 17 default buttons use
  `builtin://quickmenu/...` sprites. For an art-only restyle, change the
  `sprite` on the existing entries; preserve their order, `title` (tooltip)
  and `command`. Leave untouched sprites alone. Supply a sprite URI or a
  state table with `idle` or a shared shader; `symbol` alone isn't a sprite.
- Prompt button images draw under the buttons of the prompts Rune opens through
  its standard prompt, such as the close-dirty-tabs prompt, and under the
  search box's buttons. Prompts built elsewhere keep their colours. Confirm on
  screen which prompts show them.
- File tab `focus` images are for every tab shown in a window, the tabs in
  `focus_tab_attr`, and fall back to `non_focus`. `focus_window` images are for
  the focused window's tab only and fall back to `focus`. Only non-focused
  tabs take the `hover` and `pressed` images. See [joins](joins.md).
- The workspace tab bar shows only while more than one workspace is open. Its
  `focus_window` images, falling back to `focus`, are for the workspace in
  focus. Its colours come from `browser.focus_tab_attr`,
  `browser.non_focus_tab_attr` and
  `browser.focus_tab_highlight_attr`. Every workspace shares it, so only the
  user's config and the files it includes, the theme's among them, style it,
  never a workspace's own `.rune/config.yaml`.
- The program status inbox is `:programstatus`. Every workspace shares it, so
  only the user's config and the files it includes style it. Inspect its
  images only when a capture shows it open with programs listed.
- Inbox sidebar: `program_status.sidebar_attr`, and
  `program_status.focus.sidebar_attr` while the inbox has the focus, colours
  the program list; the preview beside it keeps the window's background. The
  default is a shade of the theme's background, so set it only to restyle.
  Keep it a small step from the window background, as for the focused colour
  (see Colour continuity), and never gray, which the selected entry uses.
  Entry, marker and progress bar sprites sit on it: keep their corners
  transparent rather than painted in the canvas colour.
- Inbox margin: `program_status.sidebar_margin` (`top`, `left`, `bottom`,
  `right`, in cells) keeps the window background around the sidebar fill;
  `right` is the gap before the preview. The GUI draws the whole sidebar,
  entry sprites included, half a cell lower: at 0 the fill sits half a cell
  below the window bar and covers the top half of the frame's bottom row, and
  the frame's left column leaves about as much on the left. Cells are about
  twice as tall as wide, so add two columns for each row to keep the spacing
  even. `focus` can't change it. Entry sprites start inside it, so it shifts
  their x and y.
- Inbox entry images stand in for the backgrounds of
  `program_status.selected_attr` and `program_status.hover_attr`: an entry
  keeps their other colours, and gets the background back while its images
  don't draw.
- The app icon is the window icon on Linux, but GNOME and KDE Plasma show the
  icon of Rune's launcher instead; the user can set the `Icon=` line of
  `~/.local/share/applications/rune.desktop` (copied from
  `/usr/share/applications/` for the Debian package; with Homebrew, a link the
  user first replaces with a copy of its target, or `brew upgrade` undoes the
  edit) to the image's absolute path. On macOS it replaces the Dock and
  Command-Tab icon while Rune runs; Finder and the Dock tile of a Rune that is
  not running keep the bundled icon.
