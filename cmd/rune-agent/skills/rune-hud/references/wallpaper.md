# Wallpaper

The wallpaper fills every window with nothing open: an empty tile, or the
whole workspace before any file is opened. Editors, terminals and chats draw
over the window background instead, so the wallpaper never shows behind them.
To act on **live** content during idle time see [screensavers](animations.md).
For an original scene, separate the [painted](sprites.md) foreground,
landscape and sky. Let Kage arrange, light and move each layer independently.
Preserve aspect ratios. Reframe the focal points for narrow splits; don't
stretch faces, clip key details or animate rigid objects with a global warp.

Design it for the look the user describes, with the simplest of these that
gets there:

| The look | Use |
|---|---|
| A plain colour | `browser.window_manager.background_attr` and `focus_background_attr`. No wallpaper key. |
| A figure, logo or emblem on that colour | `workspace.wallpaper_image`: a PNG with a transparent background and `fit: contain`. Its transparent pixels show the window's background, so there is nothing to match and no edge to fade. |
| Anything that covers the whole window: a gradient, a grid, dots, lines, noise, a texture, a vignette or a glow, or anything animated | `workspace.wallpaper_shader`: a shader the GPU runs for every pixel of the window. |
| A figure, logo or photo with an effect or motion: a shimmer, glow, ripple, tint, duotone or glitch | `workspace.wallpaper_image` for the picture, and a `workspace.wallpaper_shader` that reads it and draws it with the effect. See "Images in a shader". |
| A figure over a gradient, grid or texture | The same: one shader draws the background and the figure over it. |

Never use a whole-window PNG for any of the looks in the last row. Windows
come in every shape: `cover` crops the picture, `fill` stretches it, its edges
would have to fade into the background, and it cannot move. A shader is
computed at each window's size, so a gradient spans the window, a grid keeps
its spacing at any size and an animation loops.

A shader draws the whole window, so while `wallpaper_shader` is set,
`wallpaper_image` shows only where the shader draws it. Rune hands the image
to the shader, and a shader that doesn't read it hides it. When the brief
wants a figure over a gradient, write one shader that draws both.

### Shader wallpapers
A shader is a theme asset like a sprite: a text file you write,
`hud/<theme>/wallpaper.kage`, in
[Kage](https://ebitengine.org/en/documents/shader.html), which is Go syntax
with GLSL types and functions. Name it in the theme's config, once per state:

```yaml
workspace:
  wallpaper_shader:
    shader: $RUNE_DATADIR/hud/<theme>/wallpaper.kage
    uniforms: {Top: "#0f1011", Bottom: "#171922"}
  focus_wallpaper_shader:
    shader: $RUNE_DATADIR/hud/<theme>/wallpaper.kage
    uniforms: {Top: "#191a1b", Bottom: "#21232c"}
```

- `shader`: a `.kage` path, which may use `~` and environment variables, or
  the name of a built-in.
- `uniforms`: values for the shader's own uniforms: a colour such as
  `"#171922"` or `"blue"` for a `vec4`, a number for a `float`, a list of
  numbers for any other vector.
- `duration`: one loop of an animation, `10s` by default. `fps`: 30 by
  default, 120 at most. `animate: false` freezes an animation on its first
  frame. `seed`: a whole number, or `random` for a new one at every load.
- `under_frame`: `true` by default, so the shader reaches the frame's line.
  Set it to `false` when `frame_charset` draws its lines through the middle
  of the cell, such as `│` and `─`, or the shader shows past them.
- `focus_wallpaper_shader` is the focused window's: the same file with the
  focused state's colours.

Rune ships these built-in shaders, which `shader` takes by name:

| Name | Draws | Uniforms |
|---|---|---|
| `gradient` | a still gradient | `From`, `To`; `Angle` in degrees clockwise from left-to-right, 90 (the default) for top to bottom |
| `inferno` | fire | `Speed`, `Hue`, `SwapRedBlue`, `Strength` |

```yaml
workspace:
  wallpaper_shader:
    shader: gradient
    uniforms: {From: "#0f1011", To: "#171922"}
```

**Writing one:**
- The file starts with `//kage:unit pixels` and `package main`, and declares
  `func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4`. It returns the
  colour of the pixel at `dstPos.xy`, in device pixels from the window's
  top-left corner, premultiplied by its alpha: alpha 1 for an opaque
  wallpaper.
- Rune sets these uniforms when the shader declares them: `Resolution vec2`,
  the window in pixels; `CellSize vec2`, a cell in pixels; `Background vec4`
  and `Foreground vec4`, the theme's; `Progress float`, from 0 to just under
  1 over each loop; `Frame float` and `Total float`; `Seed float`.
- Every other exported `var` is a uniform of your own, set from `uniforms`.
  One the config leaves out is zero, transparent black for a colour, so set
  them all.
- Take the colours from uniforms rather than writing them in the shader, so
  one file serves both states and the colours change in config.
- Size patterns in `CellSize`, never in fixed pixel counts, so they keep
  their size across font sizes and Retina displays.

**Example: a light gradient**, from `Top` to `Bottom` as the config above sets
them. A dark gradient spans few colour levels and shows bands, so it adds
noise smaller than one level:

```go
//kage:unit pixels

package main

var Resolution vec2
var Top vec4
var Bottom vec4

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	c := mix(Top, Bottom, dstPos.y/Resolution.y)
	p3 := fract(vec3(dstPos.x, dstPos.y, dstPos.x) * 0.1031)
	p3 += dot(p3, p3.yzx+33.33)
	dither := fract((p3.x+p3.y)*p3.z) - 0.5
	return vec4(c.rgb+dither/255, c.a)
}
```

**Example: a grid that fades out**, with square tiles three rows tall and
lines one pixel wide, fading into the base colour two thirds of the way down:

```go
//kage:unit pixels

package main

var Resolution vec2
var CellSize vec2
var Base vec4
var Line vec4

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	p := mod(dstPos.xy, vec2(CellSize.y*3))
	// 1 on the first pixel column and row of each tile.
	line := 1 - step(1, p.x)*step(1, p.y)
	fade := 1 - smoothstep(0, 0.7, dstPos.y/Resolution.y)
	return mix(Base, Line, line*fade)
}
```

```yaml
workspace:
  wallpaper_shader:
    shader: $RUNE_DATADIR/hud/<theme>/wallpaper.kage
    uniforms: {Base: "#0f1011", Line: "#26272b"}
  focus_wallpaper_shader:
    shader: $RUNE_DATADIR/hud/<theme>/wallpaper.kage
    uniforms: {Base: "#191a1b", Line: "#303136"}
```

**Example: an animation**, a soft glow that circles the window once a loop:

```go
//kage:unit pixels

package main

var Resolution vec2
var Progress float
var Base vec4
var Glow vec4

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	t := 6.2831853 * Progress
	center := Resolution * (0.5 + 0.3*vec2(cos(t), sin(t)))
	d := length(dstPos.xy-center) / length(Resolution)
	return mix(Base, Glow, 1-smoothstep(0, 0.5, d))
}
```

```yaml
workspace:
  wallpaper_shader:
    shader: $RUNE_DATADIR/hud/<theme>/wallpaper.kage
    duration: 30s
    uniforms: {Base: "#0f1011", Glow: "#1d2033"}
  focus_wallpaper_shader:
    shader: $RUNE_DATADIR/hud/<theme>/wallpaper.kage
    duration: 30s
    uniforms: {Base: "#191a1b", Glow: "#272b45"}
```

Animate with care:
- Declaring `Progress` or `Frame` makes the shader an animation. Without
  them it's a still, drawn once and free afterwards.
- It loops every `duration`, so make the last frame meet the first: move in
  whole turns, with `sin` and `cos` of `6.2831853*Progress` times a whole
  number.
- It plays in every empty window all day: keep the motion slow, with a
  `duration` of 20 to 60 seconds, the contrast low and the maths light.

**Checking it:**
- `rune_gui`'s `["screenshot"]` reads the config and the `.kage` file again,
  so edit and capture.
- A file that isn't a shader is a config error, shown in a notification. A
  shader the GPU rejects is reported once in a notification, and the window
  shows the wallpaper it would show without the shader meanwhile: when a
  capture shows that wallpaper instead, read the notification.
- Capture empty windows in both states, focused and not: the wallpaper shows
  nowhere else. `["exec", "windownew right"]` adds a second empty tile, so the
  capture shows one of each.
- Crop the frame's corners and bottom edge at 4× or more: the shader reaches
  the frame's line and stops there.
- Capture an animation twice, a few seconds apart, and compare. Zoom into a
  crop of a gradient and look for bands.

### Images in a shader
A shader can draw pictures: a logo that shimmers, a photo in duotone, a
figure that ripples or glows, a figure over a gradient. Kage cannot open
files, so Rune hands the shader up to four images, `imageSrc0` to
`imageSrc3`:

```yaml
workspace:
  wallpaper_image: $RUNE_DATADIR/hud/<theme>/wallpaper.png
  wallpaper_shader:
    shader: $RUNE_DATADIR/hud/<theme>/wallpaper.kage
    duration: 30s
    images:
      imageSrc1: $RUNE_DATADIR/hud/<theme>/textures/paper.png
    uniforms: {Scale: 0.5, Grain: 0.15, Ink: "#d34728", Top: "#0f1011", Bottom: "#171922"}
  focus_wallpaper_image: $RUNE_DATADIR/hud/<theme>/wallpaper.png
  focus_wallpaper_shader:
    shader: $RUNE_DATADIR/hud/<theme>/wallpaper.kage
    duration: 30s
    images:
      imageSrc1: $RUNE_DATADIR/hud/<theme>/textures/paper.png
    uniforms: {Scale: 0.5, Grain: 0.15, Ink: "#e8603e", Top: "#191a1b", Bottom: "#21232c"}
```

- `imageSrc0` is the picture of `wallpaper_image`. `images` sets
  `imageSrc1` to `imageSrc3`, and can replace `imageSrc0`; `""` leaves an
  input without an image.
- The focused state inherits nothing: `focus_wallpaper_shader` reads
  `focus_wallpaper_image` as `imageSrc0`, and its own `images` alone. Decide
  which images each state needs, which may differ, and set them in both
  sections, as you set `uniforms` in both.
- Paths are plain, like `wallpaper_image`'s. Rune reads the images at each
  load, so overwrite them in place while you iterate.
- An input other than `imageSrc0` to `imageSrc3`, an image that doesn't load
  and an image given to an input the shader doesn't read are config errors.

**What the shader sees:**
- Each image as it is, at its own size. `imageSrc0Size()` is its size in
  pixels, and `imageSrc0At(p)` its premultiplied colour at `p`, a position
  in the image's own pixels from its top-left corner, transparent outside
  the image. Map `dstPos.xy` to `p`; don't use `srcPos` for images.
- An input without an image is one transparent pixel: the maths never
  divides by zero, and nothing shows.
- The shader lays the images out. The `width`, `height` and `fit` of
  `wallpaper_image` don't apply to it: put the layout in uniforms, such as
  `Scale`, and set them in config.
- `imageSrc0At` reads the nearest pixel, so a scaled image stair-steps
  unless the shader blends the four nearest, as `at0` below does. Kage
  cannot pass an image to a function, so write one such function per input
  you scale: `at1` reads `imageSrc1At`.
- Composite premultiplied colours: `figure + base*(1-figure.a)`. To recolour
  a figure, use its alpha alone: `Ink*shape`.

**Make every image close to the size it shows at.** The shader reads at most
the four pixels nearest a point, so it cannot average a large image down:
shrunk to less than half its size, an image turns grainy and flickers once it
moves, and enlarged past twice its size, it blurs. Measure the size it shows
at on a `rune_gui` screenshot, which is in device pixels, twice the logical
ones on a high-density display: a figure in half of a window 1600 px wide
wants to be about 800 px wide. Resize the source to that before the shader
sees it, `magick in.png -filter Lanczos -resize 800x out.png`, rather than
scaling it down in the shader. Tile textures at their own size.

**Example: a figure over a grained gradient**, in `Ink`, centred in `Scale`
of the window, with a band of light passing over it once a loop. `imageSrc1`
is a seamless paper texture:

```go
//kage:unit pixels

package main

var Resolution vec2
var Progress float
var Scale float
var Grain float
var Ink vec4
var Top vec4
var Bottom vec4

// at0 returns imageSrc0 at p, in its pixels, blending the four nearest.
func at0(p vec2) vec4 {
	p -= 0.5
	f := fract(p)
	p = floor(p) + 0.5
	top := mix(imageSrc0At(p), imageSrc0At(p+vec2(1, 0)), f.x)
	bottom := mix(imageSrc0At(p+vec2(0, 1)), imageSrc0At(p+vec2(1, 1)), f.x)
	return mix(top, bottom, f.y)
}

// contain maps a window pixel to the pixel of an image of size centred in
// the window, as large as fits in Scale of it. Use max for cover.
func contain(p, size vec2) vec2 {
	scale := min(Resolution.x*Scale/size.x, Resolution.y*Scale/size.y)
	return (p-Resolution/2)/scale + size/2
}

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	paper := imageSrc1At(mod(dstPos.xy, imageSrc1Size()))
	base := mix(Top, Bottom, dstPos.y/Resolution.y)
	base = vec4(base.rgb*(1-Grain*(1-paper.r)), base.a)
	shape := at0(contain(dstPos.xy, imageSrc0Size())).a
	band := 1 - smoothstep(0, 0.08, abs(dstPos.x/Resolution.x-(Progress*1.4-0.2)))
	figure := mix(Ink, vec4(1), band*0.4) * shape
	return figure + base*(1-figure.a)
}
```

The band starts and ends off the window, so the loop is seamless.

**Checking it**, besides the checks above:
- A capture without the figure: the shader doesn't read `imageSrc0`, which is
  no error, or the image didn't load, which a notification reports.
- Crop the figure's edges at 4× or more. Stair-steps mean it's read without
  blending; a dark or light fringe means colour maths that ignores the
  alpha.
- Compare the figure's crisp edges with the source at 1×: grain or blur
  means it's far from the size it shows at, so resize the source.
- Capture the focused state too: it reads only its own images.
