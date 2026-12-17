# Frames and floating windows

For a resolution-independent frame see [the shader example](shaders.md).
For transparent raster edges see [focus and alpha](focus.md); for what
replaces them at headers, separators and scrollbars see [joins](joins.md).

## Floating-only styling

Under `browser.window_manager`, optional `floating_frame_charset` inherits
missing slots from `frame_charset`; `focus_floating_frame_charset` inherits
from `focus_frame_charset`, never from the normal floating override.
`focus_window_bar_charset` inherits runes, graphics, mode and outsets from
`window_bar_charset`. Omitted keys preserve the shared legacy styles. A present
`{}` resolves inherited defaults but stays an explicit override. A graphics URI
of `""` clears that image; no empty-field merging restores it at draw time.

For a per-float shadow with tiled frames untouched, leave both shared frame
charsets alone and put shadow sprites in both floating overrides' right and
bottom graphics slots. Bake the shadow within the frame cells; frame charsets
have no outset. For normal black versus focused lavender headers, put black
`left`, `horizontal`, `right` sprites in `window_bar_charset.graphics` and
lavender versions in `focus_window_bar_charset.graphics`. Colours belong in
the sprites, not invented per-floating attribute keys. For example:

```yaml
browser:
  window_manager:
    floating_frame_charset:
      graphics: &float_shadow
        verticalright: file://$RUNE_DATADIR/etc/hud-custom-v1/shadow-right.png
        horizontalbottom: file://$RUNE_DATADIR/etc/hud-custom-v1/shadow-bottom.png
        bottomright: file://$RUNE_DATADIR/etc/hud-custom-v1/shadow-corner.png
    focus_floating_frame_charset:
      graphics: *float_shadow
    window_bar_charset:
      graphics:
        left: file://$RUNE_DATADIR/etc/hud-custom-v1/black-left.png
        horizontal: file://$RUNE_DATADIR/etc/hud-custom-v1/black-middle.png
        right: file://$RUNE_DATADIR/etc/hud-custom-v1/black-right.png
    focus_window_bar_charset:
      graphics:
        left: file://$RUNE_DATADIR/etc/hud-custom-v1/lavender-left.png
        horizontal: file://$RUNE_DATADIR/etc/hud-custom-v1/lavender-middle.png
        right: file://$RUNE_DATADIR/etc/hud-custom-v1/lavender-right.png
```

Create the assets and merge only the requested keys into the staged version's
config. A screenshot and `configreload` refresh every optional image URI, even
when overwritten at the same path. Removing an optional key restores its
shared fallback on existing floats on the next capture; removing just a slot
restores inheritance, while `""` explicitly clears it. Inspect focused and
unfocused floats, check shadows and header joins, and confirm tiled frames
remain unchanged. Do not claim a focus state was verified unless visible.

## Corners larger than a cell

A frame cell is about 7 × 17 points: 14 × 34 pixels in a screenshot at
device scale 2. A corner image covers one cell by default, so its curve can
be at most one cell wide, less how far the line sits in from the cell's
edge: a radius of about 5 points with any gap at all. So a one-cell corner
can't deliver any of these:

- rounder corners, with a radius over about one cell width;
- a wider gap between windows, or more padding, with round corners kept:
  moving the line in from the cell's edge eats into the radius;
- a corner ornament, bevel or notch larger than a cell.

Don't fake it with an elliptical bend squeezed into one cell, which reads as
bevelled rather than round, and don't trade away the gap. Make the corners
larger: `corner_width` and `corner_height`, in the charset's `graphics`
table, set how many cells each corner image covers along the top and bottom
rows and along the left and right columns. Draw each corner as one picture
that size and Rune cuts it into cells.

```yaml
browser:
  window_manager:
    frame_charset:
      graphics:
        corner_width: 2      # cells along the top and bottom rows
        corner_height: 1     # cells along the left and right columns
        topleft: file://$RUNE_DATADIR/hud/<theme>/v<N>/frame/normal/topleft.png
        topright: file://$RUNE_DATADIR/hud/<theme>/v<N>/frame/normal/topright.png
        bottomleft: file://$RUNE_DATADIR/hud/<theme>/v<N>/frame/normal/bottomleft.png
        bottomright: file://$RUNE_DATADIR/hud/<theme>/v<N>/frame/normal/bottomright.png
        # ...and the four edges, which stay one cell
```

Semantics:
- Each corner image is drawn in its corner, as it is: the top-right image's
  top-right cell goes in the frame's top-right cell. Draw the top-left
  corner and mirror it for the others (`-flop` for top-right, `-flip` for
  bottom-left, both for bottom-right).
- Only the cells on the frame's border are drawn: the corner's own cell and
  the edge cells next to it, in place of the edges' images. The rest of the
  picture lies over the window's content and is never drawn, so keep the art
  in an L along the two edges. With a cell `cw` × `ch` and the line `ix` in
  from the side and `iy` from the top, a quarter circle of radius R stays on
  the border while R ≤ ch − iy or (cw − ix − R)² + (ch − iy − R)² ≤ R². On
  a 14 × 34 pixel cell that is up to 79 pixels (39 points) with no insets
  and 64 pixels with 4 pixel insets.
- The size applies to all four corners. Set it on every charset whose
  corner images are that size: `frame_charset` and `focus_frame_charset`
  each need their own. The floating-only charsets and the command prompt
  frame inherit it from the charset they inherit their images from. Set it
  back to 1 where a charset overrides the corners with one-cell images.
- Where the corners at both ends of an edge reach a cell, in a small
  window, the nearer one draws it, the top or left one halfway between
  them. A corner without an image leaves its cells to the edges: a floating
  window's bar replaces the top corners, and a notification's progress bar
  the bottom ones, so their cells show the edges.
- For floating windows' top corners, set the same `corner_width` in
  `window_bar_charset.graphics` (and `focus_window_bar_charset` when it has
  its own images). Draw its `left` and `right` as the top corners, C cells
  wide plus any S and I outsets, with the bar's line inside the curve. The
  bar's `horizontal` image stops where each end starts, so nothing shows
  through the outside of the curve. The bar has no `corner_height`: reach
  down the sides with the `bottom` outset.

Work in the pixels of Rune's screenshots, which are at the device scale
(a `rune_gui` screenshot is at scale 2 unless its `--size` sets another).

1. **Measure the cell** in a screenshot: the width of a run of text divided
   by its characters, and the distance between two lines of text.
2. **Measure the reference**, when the user shows one (a screenshot, or the
   site in the web browser):
   - Check its scale: a one-point hairline is 2 pixels thick at scale 2. If
     it differs from Rune's, scale the measurements below by Rune's scale
     over the reference's.
   - Print the luminance of a 30 × 30 pixel crop around the corner (script
     below). Find the row of the top line and the column of the left line,
     and where each stops being straight: R is the distance from that point
     to the other line, about the same along both.
   - Confirm it is a circle: at 45° the line sits about 0.29 R in from both
     lines (R − R/√2). CSS `border-radius` is circular.
   - Note the line's thickness, and sample three colours: outside the
     curve, the line, and inside. The outside is the theme background (for
     tiled windows) and the inside the window's `background_attr.bg` or
     `focus_background_attr.bg`; see "Which colour a transparent pixel
     shows". Only the line goes in the sprites.
3. **Pick the insets** `ix` and `iy`, the line's distance from the cell's
   side and top. The gap between two windows is twice the inset, so equal
   insets give an even gap. Check R against the limit above.
4. **Generate** the corners and edges with the script below. It sizes the
   corner to N = ceil((ix + R) / cw) by M = ceil((iy + R) / ch) cells,
   checks that nothing is drawn over the window's content, mirrors the
   corner, draws the edges at the same insets and thickness, and prints the
   `graphics` table to merge into the charset. Run it again with the focused
   line colour, into another folder, for `focus_frame_charset`.
5. **Compare** in Rune's screenshot. Crop it so its lines fall on the same
   pixels as the reference's, append the two side by side, and print both
   luminance grids: each line should straighten at the same distance from
   the corner, and the 45° point should match within a pixel. Also check a
   zoomed crop where two tiled windows meet: no step where the corner meets
   the edges.

A corner picture's line runs unbroken across every cell it covers, so it
follows "One colour on each side of a line": Rune fills the side facing the
content in the window's colour, cell by cell.

```sh
# All lengths in screenshot pixels. K rasterizes larger for sharp edges.
out="$RUNE_DATADIR/hud/<theme>/v<N>/frame/normal"
cw=14 ch=34 r=22 stroke=2 ix=4 iy=4 color='#28292a' K=4
mkdir -p "$out"
CW=$((cw*K)) CH=$((ch*K)) R=$((r*K)) SW=$((stroke*K)) IX=$((ix*K)) IY=$((iy*K))
N=$(( (IX+R+CW-1)/CW )) M=$(( (IY+R+CH-1)/CH )) W=$((N*CW)) H=$((M*CH))
magick -size ${W}x${H} xc:none -fill none -stroke "$color" -strokewidth $SW \
  -draw "path 'M $IX,$H L $IX,$((IY+R)) A $R,$R 0 0,1 $((IX+R)),$IY L $W,$IY'" \
  "$out/topleft.png"
magick "$out/topleft.png" -format 'corner alpha %[fx:mean.a] (must not be 0)\n' info:
if [ $N -gt 1 ] && [ $M -gt 1 ]; then
  magick "$out/topleft.png" -crop $((W-CW))x$((H-CH))+$CW+$CH +repage \
    -format 'over the content %[fx:mean.a] (must be 0)\n' info:
fi
magick "$out/topleft.png" -flop "$out/topright.png"
magick "$out/topleft.png" -flip "$out/bottomleft.png"
magick "$out/topleft.png" -flip -flop "$out/bottomright.png"
magick -size ${CW}x${CH} xc:none -fill "$color" \
  -draw "rectangle 0,$((IY-SW/2)) $((CW-1)),$((IY+SW/2-1))" "$out/horizontaltop.png"
magick "$out/horizontaltop.png" -flip "$out/horizontalbottom.png"
magick -size ${CW}x${CH} xc:none -fill "$color" \
  -draw "rectangle $((IX-SW/2)),0 $((IX+SW/2-1)),$((CH-1))" "$out/verticalleft.png"
magick "$out/verticalleft.png" -flop "$out/verticalright.png"
printf 'graphics:\n  corner_width: %d\n  corner_height: %d\n' $N $M
for s in topleft topright bottomleft bottomright \
  horizontaltop horizontalbottom verticalleft verticalright; do
  printf '  %s: file://%s/%s.png\n' $s "$out" $s
done
```

Print the luminance around a point, here 30 × 30 pixels from 86,52:

```sh
magick shot.png -colorspace gray -crop 30x30+86+52 +repage -depth 8 gray:- |
  python3 -c 'import sys; d=sys.stdin.buffer.read()
for y in range(30): print(" ".join("%3d" % v for v in d[y*30:y*30+30]))'
```

Draw the curve with ImageMagick's `path` primitive, as the script does: its
built-in SVG renderer can return a fully transparent image.
