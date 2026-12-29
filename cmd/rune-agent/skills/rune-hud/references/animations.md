# Transitions, idle effects and motion

These are theme assets. Use them when the brief calls for motion, not as a
side effect of a static restyle. Preserve personal settings (especially a
cursor shader or disabled screensaver). Avoid motion behind reading text,
flashes and long delays on frequent actions. Use one focal effect at a time.
Pick a quiet resting state and leave unrelated input and commands alone.

## Pick the right surface

Use plain `.kage` paths, **not** image URIs. World coordinates for drawing
come from `dstPos.xy`; sample the live image at `imageSrc0At(srcPos)`.
For displacement `delta` in pixels sample `srcPos+delta`, not `dstPos.xy`.
You replace the pixel, so returning transparent black does **not** mean
leave it alone. Return the original pixel outside the effect. Preserve its
alpha; see [shaders](shaders.md) for premultiplication and image-slot states.

| `animations` key | Source and timing | Design check |
|---|---|---|
| `loading_workspace` | Live image 0, `duration`, then holds `Progress=1` | End on a calm hold. Disabling loading also disables opening. |
| `open_workspace` | New workspace 0, previous screen as loading left it 1, `duration` | Start at 1's image, finish exactly on 0's image. No last-frame jump. |
| `loading_diffview` | Live card 0, frame included, `loop`, `fps`, `frames` (ASCII, one or more lines) | Keep the message legible. Run `diffview` on a slow or huge diff; it shows after a moment. Off in `rune_gui` unless you turn it on. |
| `pending_tab` | Live window content 0, `loop`, `fps`. GUI: `warp` (4 s, 30 fps). Terminal: `shine`. | Keep the message legible. Starts after 200 ms waiting for an extension. Off in `rune_gui` by default. `water` is also available; use `loop: 24s` to match `shaderrun water`. |
| `pending_tab.reveal` | Live loaded tab 0, last visible waiting frame 1, `duration` (400 ms), `fps` (60). | GUI only, after the waiting animation played. Empty shader selects `arrival` for `warp` only. Set `shader: arrival` or a `.kage` path to opt in with other effects, or `reveal: false` to skip. |
| `command_prompt` | Live prompt 0, frame included, `loop` | Keep help, results and typing legible. Clip to the actual frame. |
| `active_content_tab`, `active_workspace_tab` | Working tab and neighbouring cells 0, `loop`, `fps`, `outset` | Trigger a working program, not just a selected tab. Test both rows. |
| `screensaver` | Live GUI 0, `shaders`, `duration`, `idle_timeout`, `fps`, `time_shader` | Different from empty-window wallpaper. Leave the user in control of their idle policy. |
| `cursor` | GUI without cursor 0; `duration`, `enabled`, `shader` | Jump only. The real cursor stays on top. Different uniforms below. |

Except for the cursor, declare only what you use: `Resolution`, `CellSize`
(`vec2` pixels), `Foreground`, `Background` (`vec4`), `Frame`, `Total`,
`Progress` (`float`, progress normally 0 to just below 1). Additional PNGs
go under `images` from `imageSrc1` through `imageSrc3`, starting at 2 for
`open_workspace` and `pending_tab.reveal`. Sample extra images in their own pixels as in
[wallpaper](wallpaper.md). Put custom values under `uniforms`. Check the
merged config for values and image slots inherited from earlier shaders.

```yaml
animations:
  loading_workspace: {enabled: true, duration: 300ms, shader: grayFade}
  open_workspace:
    enabled: true
    duration: 650ms
    shader: $RUNE_DATADIR/etc/hud-ember-v2/reveal.kage
  command_prompt:
    enabled: true
    shader: $RUNE_DATADIR/etc/hud-ember-v2/glint.kage
    loop: 5s
  active_content_tab:
    enabled: true
    shader: $RUNE_DATADIR/etc/hud-ember-v2/glint.kage
    loop: 2400ms
    fps: 30
    outset: 2
    fallback: shine
```

These are independent examples, not defaults to install. A reveal can be as
simple as `mix(imageSrc1At(srcPos), imageSrc0At(srcPos), smoothstep(0,1,Progress))`.
For a moving boundary, move it completely off both sides before the endpoints.
Use a supported terminal fallback or `false`. The prompt falls back to its
radar sweep; tabs, `loading_diffview` and `pending_tab` support `blaze`, `burn`, `inferno`,
`pulse` and `shine`.

### Working tab and prompt glint

`Tab vec4` is the plate's left, top, right, bottom within the animation in
pixels. `Resolution` includes the animation's extra cells. Don't expand
`Tab` by the image padding again. Adjacent working tabs can share the
available outset. Use matching plate and effect insets and corner math,
not a square halo outside a clipped rim. For the example in [shaders](shaders.md):

```go
//kage:unit pixels
package main

var Tab vec4
var Resolution vec2
var CellSize vec2
var Progress float

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
    base := imageSrc0At(srcPos)
    u := CellSize.y/34
    lo, hi := vec2(4*u), Resolution-4*u
    if Tab.z > Tab.x {
        lo = Tab.xy+vec2(12,6)*u
        hi = Tab.zw-vec2(12,6)*u
    }
    q := min(dstPos.xy-lo,hi-dstPos.xy)/u
    // Stay on the straight rails, clear of the mitres on either widget.
    if q.y < 0 || q.y > 5 || q.x < 14 { return base }
    x := (dstPos.x-lo.x)/max(1,hi.x-lo.x)
    centre := 0.5+0.38*sin(6.2831853*Progress)
    beam := 1-smoothstep(0,0.16,abs(x-centre))
    rim := exp(-abs(q.y-1.2))*smoothstep(14,22,q.x)
    rgb := base.rgb+vec3(0.44,0.68,0.81)*beam*rim
    return vec4(min(vec3(base.a),rgb),base.a)
}
```

### Cursor jumps

Use `Time` and `Duration` in seconds (`float`), `PreviousCursor` and `Cursor`
(`vec4`, x/y/width/height in pixels), `CursorColor` (premultiplied `vec4`).
Fade to the untouched image by `Time/max(Duration,0.001) = 1`. Guard zero
distance. Keep `MinJumpRows` and `MinJumpColumns` at their defaults (2 and 9)
unless requested. A cursor effect can redraw the entire GUI up to 120 fps;
avoid doing that on every keystroke. Keep it short, around 250 ms.

## Example: content-reactive screensaver

An idle effect can borrow the workspace rather than cover it. Here a small
glass lens bends the live glyphs; the brightest strokes catch light. Use a
gentle glint on blank panes too. This is decorative, **not** a privacy screen.

```yaml
animations:
  screensaver:
    enabled: true
    idle_timeout: 10m
    duration: 48s
    time_shader: loop
    fps: 24
    shaders:
      - shader: $RUNE_DATADIR/etc/hud-ember-v2/lens.kage
        fallback: false
```

```go
//kage:unit pixels
package main

var Resolution vec2
var Progress float

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
    base := imageSrc0At(srcPos)
    t := 6.2831853*Progress
    centre := Resolution*(0.5+vec2(0.27*sin(t),0.19*sin(2*t)))
    radius := max(1,min(Resolution.x,Resolution.y)*0.18)
    v := dstPos.xy-centre
    d := length(v)/radius
    if d >= 1 { return base }
    bend := 1-d*d
    ink := imageSrc0At(srcPos-v*(0.24*bend*bend))
    glint := (1-smoothstep(0,0.08,abs(d-0.92)))*(0.23+0.42*ink.g)
    return vec4(min(vec3(ink.a),ink.rgb+glint*vec3(0.54,0.81,1)),ink.a)
}
```

Use bilinear sampling for finer moving text (adapt `at0` in wallpaper.md to
`srcPos`). Use whole turns and closed paths so the last frame meets the first.
Keep expensive sampling local; test dense text, empty space and split panes.
Avoid a loop of full-screen flashes. Multiple entries rotate between idle
sessions. An empty `shaders` list plays nothing.

## Preview is not activation

- For a self-contained shader, `rune_gui` `['exec', 'shaderrun /absolute/path/lens.kage 48s 24']`
  loads the file directly. Give the user `:shaderrun` with their actual final
  path, duration and fps, **not** an alias or the private instance's path.
  No restart for this preview. A baseline example is `:shaderrun thunderstorm 10s`.
- A preview doesn't prove the hook fires, or supply custom images, uniforms,
  cursor jumps or tab bounds. Test the actual hook. For idle, override only
  `animations.screensaver.idle_timeout` to `2s` in **private** config, take a
  screenshot to apply it and pause input. Capture twice and check wake with a
  harmless key (the input also reaches Rune). Remove test overrides.
- A changed `animations.*` setup, or a `.kage` file it names, applies on the
  next screenshot, from the next time the animation starts: open a workspace,
  open the prompt, jump the cursor or wait out the idle timeout to see it.
  One already playing finishes as it was. Only `animations.intro` needs the
  private instance stopped and started. Never restart the user's session.
  Distinguish parse errors, reported on load, from GPU errors on first play
  and check that you didn't just see the fallback.
