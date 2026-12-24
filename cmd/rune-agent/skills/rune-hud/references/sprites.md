# Sprite production

For generated art see Painted art below. Use [surfaces](surfaces.md) for
sizes, [joins](joins.md) for anchors and fallbacks and [focus](focus.md) for
which colour transparent pixels reveal. For shader slots see [shaders](shaders.md).

## Raster images
1. **Use absolute URIs**, except for the wallpaper and the app icon. Image
   values are `file:///absolute/path.png` or `https://...`, with no `~` and no
   `$VARS`, except `$RUNE_DATADIR` in a `file://` URI, as in
   `file://$RUNE_DATADIR/etc/hud-<theme>-v1/frame/normal/topleft.png`.
   `workspace.wallpaper_image`, the `images` of `workspace.wallpaper_shader`
   and `gui.app_icon` are the exceptions: they take a plain path, which may
   use `~` and environment variables.
2. **Overwrite an image in place only if a key in verification.md names
   it.** Rune caches images by URI for 24 hours by default, but
   screenshots read those images again, so you can overwrite them while you
   iterate on a staged version. Once the user's config selects a version,
   leave it alone: make the next change in a new `etc/hud-<theme>-v<N>/`
   directory and keep the previous one for rollback.
   - The wallpaper, the shader's images and the app icon are not cached:
     overwrite them only while staged; never break rollback.
3. **Formats:** PNG with alpha is preferred. JPEG, GIF and WebP also load, except
   for the wallpaper and the shader's images, which must be PNGs. Each side is
   at most 8192 px.
4. **Images are drawn as they are.** Attrs, dimming, b&w and the theme do not
   tint them, so bake the colours in.
   - Images handed to a shader are the exception: the shader can
     recolour them from uniforms, so one white figure on transparent pixels
     serves both states, tinted per state.
   - A theme is two matched states, normal and focused. Each has one
     background, a colour and optionally a panel image, and every sprite set
     of that state is painted against it: frames, scroll bar, status bars,
     inbox and compose box. Ship a normal and a focused set of each sprite
     whose surroundings differ between the states. When a theme gains a
     focus background, run the audit in "Adding a focus background to a
     theme" first.
   - Raster frame sprites are lines on transparent pixels. Window frames, floating
     frames, the command prompt frame, the compose box frame and
     notification frames all work the same way: Rune paints the transparent
     pixels on the content's side of the line in the content's colour, and
     the ones on the other side show what is under the frame. Never paint
     either side in: a baked side is right in one state only. See "One
     colour on each side of a line".
   - Every other image's transparent pixels show the background of the cell
     it's drawn in, and a cell has exactly one background. "Which colour a
     transparent pixel shows" lists it for each surface.
   - On a floating window's bar, transparent pixels show whatever is under
     the window, including its text: make bar sprites opaque inside the bar
     and transparent only outside it, such as beyond a rounded end.
     The close icon and title over bar sprites keep that background too, so
     `close_icon_attr`'s background only applies to a bar drawn with
     characters; pick the icon and title colours to read over the sprites.
5. **The terminal UI ignores images** and draws the characters. The GUI also
   falls back when images are unavailable, except separator junctions try the
   frame's vertical side image first (see Fallbacks). Keep characters sensible.
6. **Use screenshots to size and position the art.** Configuration dimensions
   are in text cells; source images are scaled by Rune. Reuse existing asset
   dimensions when suitable, or start with a high-resolution raster matching
   the target's approximate proportions. Do not block on exact pixel metrics.
   - `fill` stretches to the configured rectangle; `contain` preserves the
     source aspect ratio and can leave empty space.
   - Apply a first version, inspect the screenshot, then adjust source
     proportions, dimensions, offsets or outsets. Repeat until it fits.
   - Judge pixel art in the rendered screenshot as well. Recheck it after font
     or display settings change.

## Painted art
Figures (creatures, skulls, statues, scenes) are high-fidelity painted raster
art from an image-generation model. Never build them from SVG primitives or
procedural shapes. Draw vectors only for geometric parts: frames, rails,
bevels, buttons, the scroll bar and icons.

**Get the art:**
1. Use the best state-of-the-art image model you can reach, in this order:
   - an image-generation tool or skill in your tool list;
   - an MCP server that provides one;
   - a hosted API the user has a key for in the environment, such as OpenAI's
     image models, Google's Gemini or Imagen, or FLUX. Ask before spending the
     user's credits.

   With an OpenAI model and API key, or a Codex model with a Codex login,
   Rune offers `imagegen` for generation and editing. Account access and usage
   limits are enforced by the provider. Use it when it
   appears in your tool list; copy generated files into your sources directory
   and keep the originals.
2. If none is available, stop and say so. Offer your prompts so the user can
   generate the art, or ask for art they own. Never fall back to drawing
   figures yourself.
3. Keep each source and its prompt in `hud/<theme>/sources/`.

**Prompt for integration, not just the subject:**
- The style from the user's brief, plus the manifest's palette, accent and
  light direction.
- "Isolated on a flat `<background>` background", or a transparent background
  if the model supports one. No text, border, frame, vignette or drop shadow,
  and the whole subject in frame with a margin.
- The target rectangle's aspect ratio, at 2× its final device size or more.
- Generate candidates as needed, choose the best match to the brief and verify
  it in Rune. Do not require the user to pick a candidate before proceeding
  unless they requested alternatives.

**Post-process:**
- Status-bar ornaments: remove the background to alpha (the model's
  transparent output, a background-removal tool, or
  `-fuzz 3% -transparent "<background>"` when it's truly flat). Crop to the
  target's aspect, then downscale:
  `magick in.png -filter Lanczos -resize WxH! -unsharp 0x0.6+0.6+0 out.png`.
  Start with `height 3` and `alt ""`. Add `overflow` only when the image must
  cross the editor or chat component's outer bounds.
- Wallpaper: remove the background to alpha too, so the window's background
  shows around the figure. Don't paint a backdrop behind it or fade its edges.
- A picture a shader draws: also leave out the glow, shadow, grain or colour
  the shader adds, and resize it to the size it shows at (see "Images in a
  shader"). Textures must tile seamlessly.
