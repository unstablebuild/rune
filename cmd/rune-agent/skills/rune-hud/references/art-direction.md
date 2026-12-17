# Art direction

## Decide what the theme should feel like

Start with the user's words, examples, current work surfaces and the last
approved iteration. Separate what to borrow from a reference (proportions,
how a rail meets a crest, the lighting) from what not to carry over (the
subject, colour, density). Treat a correction as a direction for the whole
family, not just a request to recolour one sprite.

Before generating a batch of assets, describe one concrete visual direction:
medium and realism, mood, palette, materials, light source, where the eye
lands, how much ornament survives at actual size, and what moves when.
Name one or two things to avoid. Record those decisions and subsequent user
feedback under `art_direction` in the [manifest](configuration.md).

For example, “fantasy” could mean a luminous storybook, spare woodcut or
cinematic realism. A weathered court might use tarnished silver, one cold
glint, sculptural icons without plates, and drifting light over distant
architecture. A playful painted world might use warm enamel and rounded
silhouettes. Neither is the default. If the choice would change the entire
commission and the brief gives no signal, ask **one** discriminating question
or show a small representative study before producing an expensive set. If
the user delegates taste, choose and proceed; don't require approval per item.

Judge a working editor first. A beautiful empty window doesn't compensate
for noisy navigation, unreadable labels or a tiring animation. Check a frame,
one control and a populated status row together before scaling up. Reserve
the largest gestures for empty space, transitions and idle states. Keep the
cursor, code and chat text visually stable during work.

## Complete-theme checklist

For a complete theme make an internal list of **design / retain / not
applicable** for each family. Track what was actually checked. Retaining a
good default is a design decision. Don't treat this as permission to expand
a narrow request or change behaviour. For refinements check only the target,
its neighbours and other consumers of shared assets.

| Family | Consider together |
|---|---|
| Foundation | Normal and focused canvases, foreground, cursor, selection, syntax contrast, diff and diagnostic colours. Preserve language settings. |
| Structure | Tiled and floating frames, headers, close icons, unions, thumb and exposed rails. |
| Navigation | File and workspace tabs, quick menu, hover, pressed, selected and working states. |
| Input | Prompt and separator, completion rows, dialog buttons, search and Agent composer. Give the composer its own quieter geometry. |
| Editor | Mode changes, path and dirty marker, Git, language, diagnostics where supported, line and column. |
| Agent | Chat surfaces, phase, model and effort, conversation, elapsed time, token budget, context and cache. See [status bars](status-bars.md). |
| Feedback | Notifications and countdown, program list, selection, progress, divider and preview. Consider the composer and notifications as siblings. |
| Atmosphere | Empty-pane wallpaper and focus variant at different aspect ratios; painted figures and shader effects. |
| Motion | Workspace loading and reveal, prompt, working tabs, jumps and idle screensaver. For a motion-rich brief explicitly account for each. See [animations](animations.md). |
| Optional | App icon and sounds only on request. |

## Design rules

1. **Start from one reference surface.** For a new theme, establish the window
   frame or frameless panel and verify it in a screenshot. For a targeted request, start
   with that surface and match the existing theme. Reuse its rail thickness,
   material, light direction and palette; record them in the manifest.
2. **One interaction accent by default.** Use it for focus and selection.
   Hover brightens, pressed darkens or insets. Keep semantic colours for
   modes, diagnostics, diffs and warnings distinct and legible.
3. **One continuous surface.** The theme background is the canvas (see
   Colour continuity). Any fill meant to read as background is transparent or
   exactly that colour, never a near-black of your own.
   The focused window's background is the canvas of the focused state.
4. **Ornament budget by surface:**
   - Reserve figures for wallpaper, idle scenes and status-bar end ornaments.
     Use [painted art](sprites.md). For expressive bars consider paired
     endcaps and a shared shader rail rather than repeated text glyphs.
   - Window frames, the command prompt frame and the window bar: rails and
     corners only. Corners may carry a small geometric motif; edges stay plain
     and tileable.
   - Command separator ends: true three-way T-junctions, never repurposed
     corners. A small triangular ornament is appropriate; preserve the rails
     above, below and inward, matching the frame's palette and lighting.
     The middle may reuse the frame's bottom-edge tile.
   - Prompt buttons: a border or bevel and a flat fill, nothing figurative. One
     prompt shows several buttons, so anything on a button multiplies.
   - Scroll bar: a plain thumb in the frame's material.
   - Quick menu: one legible icon per action, consistent weight and lighting.
     Freestanding icons can be quieter than a stack of repeated plates.
   - App icon: one bold emblem on the theme's background, readable at 16 px,
     with no text.
5. **Minimum size.** A figure needs about 3 rows to read.
   Below that, use a silhouette or a simple icon, or leave it out. Judge at
   true device size, never enlarged.
6. **Outsets hug the structure.** Window bar end outsets draw over window
   content: use them only for the bar's own rails and caps, keep T, B and I at
   0 or 1 unless the user asks for more, and leave every other outset pixel
   transparent.
7. **Joins.** Where surfaces meet, rails continue on the same pixel row or
   column, at the same thickness and colour: window bar ends over the frame's
   side edges (the edge's line sits at the left edge of column S in `left` and
   the right edge of column I in `right`), the scroll bar against the frame,
   and button ends against their middles. A few pixels off looks broken.
8. **Tiling.** Edge and middle slices repeat once per cell. Keep them flat
   along the tiling direction. Test by repeating the slice 12×, then inspect
   the joins in Rune's screenshot.
9. **Balanced padding.** Centre a tab, inbox entry or button plate on its
   label, with the same visible padding above, below, left and right. A dark
   base or shadow counts against the bottom padding. Judge it in a zoomed crop
   of the live screenshot, not in the source art. If a plate gets clipped, fix
   the clipping without shrinking the padding.
10. **Related, not identical.** Match materials and lighting across families.
    Match padding, rim and depth within a family. A writing surface needs
    less ornament than a window; a toolbar icon need not be a miniature
    dialog button. Record the approved proportions in the manifest.
11. **One selection cue.** When the focused or selected image already sets a
    tab or entry apart, don't add a highlight or marker on top of it. For file
    and workspace tabs, set `focus_tab_highlight_char: ""` and remove
    `focus_tab_highlight_graphics` (its images draw even when the character is
    empty). For the inbox, set `program_status.marker: " "` and remove
    `marker_graphics`. Add a cue only when the user asks for one.

## Colour continuity
Match background fills to the active theme. Transparent image pixels reveal
whatever is underneath: usually the theme background, but also status colours,
text or other images. Use that intentionally for status-bar ornaments.
- Read `gui.default_theme`, then its `background`: from `gui.themes.<name>` in
  the user's config or a file it includes when it's defined there, otherwise
  from the built-in list below. Read its `focus_background` too, the focused
  canvas while `focus_background_attr` and `focus_background_graphics` are
  unset. Record both in the manifest.
- Built-in backgrounds: furman `#202020`, romero `#000000`, carmack `#080808`,
  reynolds `#121212`, brevik `#080808`, thompson `#0f1114`, pike `#ffffea`,
  hopper `#000000`, kernighan `#0c0c0c`, wozniak `#120F1D`, auge `#270d06`,
  ritchie `#f8f8f8`, kelleher `#000000`, sanfilippo `#000000`, frost
  `#000000`, mullen `#0d0d1b`.
- Built-in focus backgrounds: pike `#fffff3`, ritchie `#ffffff`. The other
  built-in themes set none, so their focused window keeps the theme
  background unless the config sets one.
- A pixel painted in a canvas colour is right only where that canvas is
  behind it in every state it's drawn in. A sprite shared by both states
  can't bake either canvas into a pixel the pane shows around.
- If the art can't be matched, the alternative is a custom theme whose
  `background` is the art's colour (`gui.themes.<name>`, then
  `gui.default_theme`). Ask first: it changes every window.
