# Kage shader images

Choose the contract before writing the fragment. All three are theme assets;
none require editing Rune. The same `.kage` file is **not** interchangeable
between surfaces just because it compiles.

| Surface | Config value | Coordinates and inputs |
|---|---|---|
| GUI sprite, image slot, control, frame, `.Image` | `file://$RUNE_DATADIR/etc/hud-ember-v2/button.kage` | `dstPos.xy` in that rectangle, not the whole window. No live screen texture. |
| Empty window | `workspace.wallpaper_shader.shader`, plain path | `dstPos.xy` in the window. PNG inputs, not editor pixels. See [wallpaper](wallpaper.md). |
| Transition, working tab, prompt, cursor, idle effect | `animations.*`, plain path | Read the underlying pixels at `srcPos`. See [animations](animations.md) for individual contracts. |

Use `//kage:unit pixels`, `package main` and the `Fragment` signature below.
Declare only uniforms you need. Return **premultiplied** colours: for straight
RGB and coverage `a`, return `vec4(rgb*a, a)`. Composite premultiplied layers
with `front + back*(1-front.a)`. Use `CellSize` for geometry, device pixels for
antialiasing. Guard narrow rectangles, zero lengths and degenerate corners.

## Slot and control settings

- A `.kage` URI can replace a raster image in an individual slot. The `shader`
  beside slots fills missing slots. A quick-menu `sprite` may be a shader URI.
- In `browser.prompt.images`, `browser.tab_images`, `workspace.tab_images` and
  `program_status.images`, `shader` covers the **whole** plate, label and
  outset. Slices draw above it. A state specifying slices but no shader drops
  the shared shader for that state. Don't leave conflicting old slots in place.
- `uniforms` next to the slots applies across the table. Per-state settings
  override shared settings. Use a number for float/int, a list for a vector,
  matrix or array, a theme colour or hex string for `vec4`.
- For a slot or status image, use URI fragments, e.g.
  `file://$RUNE_DATADIR/etc/hud-ember-v2/rail.kage#End=-1&Tint=%23a6d6f1`.
  Separate vector components with commas. Escape literal `&` and `#` in
  values as `%26` and `%23`. Don't set the same uniform in both places;
  prefer one source of settings. Image slots can ignore unused table values;
  wallpaper and animation validation can reject stale inherited uniforms.
- `Resolution vec2` includes outsets and the entire multi-cell corner before
  slicing. `CellSize vec2`, `Background vec4`, `Foreground vec4`, `Progress`,
  `Frame`, `Total` (floats) are supplied by Rune. Declaring `Progress` or
  `Frame` animates the image over 10 seconds at 30 fps. Copies of the same
  shader play in step. Don't animate a static rail or put an across-window
  sweep into a tile that repeats once per cell.
- State uniforms are floats, 0 or 1. `Focused` tracks the focused window and
  `focus_window` tab. `Selected` marks a selected button/entry and both focus
  tab states. `Hovered` includes pressed buttons/tabs/menu items, hovered
  entries and scroll hover slots. `Pressed` is the down state. A shader can
  serve both focus states unless an explicit override replaces it. Don't set
  engine uniforms in YAML; you can temporarily force state flags in the
  private preview, then remove the override and recheck.

### Example: an illuminated tab with clipped chamfers

```yaml
browser:
  focus_tab_highlight_char: ''
  tab_images:
    outset: {sides: 2}
    shader: file://$RUNE_DATADIR/etc/hud-ember-v2/tab.kage
    uniforms: {Tint: '#a6d6f1'}
```

```go
//kage:unit pixels
package main

var Resolution vec2
var CellSize vec2
var Tint vec4
var Selected float
var Hovered float
var Pressed float
var Progress float

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
    u := CellSize.y/34
    // Keep these four insets and the corner cut in sync with a working-tab effect.
    q := min(dstPos.xy, Resolution-dstPos.xy)/u - vec2(12, 6)
    d := min(min(q.x,q.y), (q.x+q.y-6)*0.7071)
    if d < -1/u { return vec4(0) }
    a := smoothstep(-0.7,0.7,d*u)
    rim := 1-smoothstep(0,2.4,abs(d-1.2))
    x := dstPos.x/Resolution.x
    shine := 0.5+0.5*cos(6.2831853*(x-Progress))
    face := vec3(0.08,0.11,0.15)+Tint.rgb*(0.10*Selected+0.06*Hovered)
    face += Tint.rgb*rim*(0.23+0.38*Selected*shine)
    return vec4(face*(1-0.22*Pressed),1)*a
}
```

Keep text and icon cell backgrounds at `default` over a plate. Check the
first and last tab, adjacent tabs and the workspace row separately. Clear
inherited highlight images too. See [joins](joins.md) for slot alignment.

## Frame slots are special

The engine can infer the inside of a **PNG** line. A **shader** must paint it.
`OutsideSides int` is the sum of top 1, right 2, bottom 4 and left 8; a
corner has two bits. It is zero outside frame slots. `InsideColor vec4` is
already premultiplied. Rune can draw twice, setting it transparent on the
line pass so overlapping text survives. Declare it even over a wallpaper:
Rune uses a second opaque-inside rendering to mask the area outside the line.
Don't bake an opaque canvas into either side. Use dedicated geometry for
the centred composer and for replacement rows such as the notification timer.

```yaml
browser:
  window_manager:
    frame_charset:
      graphics:
        corner_width: 3
        corner_height: 1
        shader: file://$RUNE_DATADIR/etc/hud-ember-v2/frame.kage
```

```go
//kage:unit pixels
package main

var Resolution vec2
var CellSize vec2
var OutsideSides int
var InsideColor vec4
var Focused float

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
    if OutsideSides == 0 { return vec4(0) }
    q := vec2(100000)
    if OutsideSides%2 == 1 { q.y = dstPos.y }
    if OutsideSides/2%2 == 1 { q.x = Resolution.x-dstPos.x }
    if OutsideSides/4%2 == 1 { q.y = Resolution.y-dstPos.y }
    if OutsideSides/8%2 == 1 { q.x = dstPos.x }
    u := CellSize.y/34
    q -= 4*u
    r := 14*u
    d := min(q.x,q.y)
    if max(q.x,q.y) < r { d = r-length(q-r) }
    outer := smoothstep(-0.6,0.6,d)
    inner := smoothstep(-0.6,0.6,d-max(1,1.5*u))
    line := mix(vec4(0.25,0.32,0.39,1), vec4(0.63,0.73,0.82,1), Focused)
    return InsideColor*inner + line*(outer-inner)
}
```

For a visible scroll thumb reproduce the straight right-edge profile above
in its slots; `OutsideSides` won't identify it for you. For painted status
ornaments combine transparent PNGs with a separate shader `.Image` rail,
not an assumed texture input. Verify the actual widget in private Rune; a
full-screen shader preview does not exercise image slots or focus flags.
