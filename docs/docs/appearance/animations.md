---
sidebar_position: 4
---

# Animations

Rune plays short animations when it starts, while a workspace opens, while a
review loads, while a tab waits for its extension, over the command prompt,
over tabs whose program is working, while you are away, and when the cursor
jumps. They come in three kinds:

- **Cell shaders** animate the characters and colors of the cells on screen.
  They are built into Rune, and play in the GUI and when Rune runs in a
  terminal.
- **[Kage shaders](#kage-shaders)** draw over the pixels of the window. You
  write or install them as `.kage` files, and give the path of one wherever a
  workspace loads or opens, a review loads, a tab waits for its extension,
  over the command prompt or working tabs, or in the screensaver, in place of
  a cell shader's name. They play in the GUI,
  and a cell shader plays in their place in a terminal.
- **The cursor effect** is a shader that draws over the pixels of the window
  when the cursor jumps. It plays in the GUI only, and you can install more
  cursor shaders or write your own.

Animations are set under `animations` in your [config](../config.md). They
change as soon as you save the config, or the `.kage` file of their shader:
each plays its new setup the next time it starts, such as the next workspace
you open or the next command prompt. One that is playing finishes as it was.
The intro plays only when Rune starts.

## Cell shaders

Run `shaderrun <name> [<duration>] [<fps>]` to play any of them over the
screen, such as `shaderrun thunderstorm 10s`. They play for 1s at 30 frames per
second unless you say otherwise. Give the path of a `.kage` file in place of
`<name>` to play a [Kage shader](#kage-shaders), such as
`shaderrun ~/.rune/reveal.kage 2s`. Click a shader's name below to watch it play
over two editor windows, or see them all side by side in
[Make Rune Yours](./styling.md#cell-shaders).

### Reveals

These uncover the screen they play over with what is under it, which is why
they suit [opening a workspace](#when-a-workspace-opens).

| Shader | What it does |
| --- | --- |
| [`beams`](https://assets.rune.build/images/docs-rune/styling/shader-beams.webp) | Beams of light sweep along the rows and columns, uncovering the text dimmed, then a diagonal wipe brings back its colors. |
| [`binaryPath`](https://assets.rune.build/images/docs-rune/styling/shader-binaryPath.webp) | The binary code of each character snakes in from outside the screen and collapses into the character. |
| [`burn`](https://assets.rune.build/images/docs-rune/styling/shader-burn.webp) | Sets the screen alight character by character, the fire spreading from a random cell. |
| [`decrypt`](https://assets.rune.build/images/docs-rune/styling/shader-decrypt.webp) | Types the text out as ciphertext, then decrypts it character by character. |
| [`expand`](https://assets.rune.build/images/docs-rune/styling/shader-expand.webp) | Bursts the text out of the center of the screen, each character traveling to its place. |
| [`matrix`](https://assets.rune.build/images/docs-rune/styling/shader-matrix.webp) | Rains streaks of symbols down the columns until they fill the screen, then resolves it cell by cell into the text. |
| [`middleOut`](https://assets.rune.build/images/docs-rune/styling/shader-middleOut.webp) | Spreads the text along the middle row, then moves each character up or down to its place. |
| [`pour`](https://assets.rune.build/images/docs-rune/styling/shader-pour.webp) | Pours the text in from one edge, line by line. |
| [`print`](https://assets.rune.build/images/docs-rune/styling/shader-print.webp) | Prints the text row by row like a line printer, scrolling up as it goes. |
| [`rain`](https://assets.rune.build/images/docs-rune/styling/shader-rain.webp) | Rains the characters down from the top, row by row. |
| [`slide`](https://assets.rune.build/images/docs-rune/styling/shader-slide.webp) | Slides each line in from an edge, one character after another. |

### Fire

| Shader | What it does |
| --- | --- |
| [`blaze`](https://assets.rune.build/images/docs-rune/styling/shader-blaze.webp) | A fire that loops seamlessly. |
| [`blazeBlue`](https://assets.rune.build/images/docs-rune/styling/shader-blazeBlue.webp) | `blaze` with blue flames. |
| [`embers`](https://assets.rune.build/images/docs-rune/styling/shader-embers.webp) | Embers burn in ring-like blobs and turn to ash under glittering sparks. |
| [`flames`](https://assets.rune.build/images/docs-rune/styling/shader-flames.webp) | Flames cross the screen from bottom to top. |
| [`incendium`](https://assets.rune.build/images/docs-rune/styling/shader-incendium.webp) | `flames` and `embers` together, the rising sparks dragging characters along. |
| [`inferno`](https://assets.rune.build/images/docs-rune/styling/shader-inferno.webp) | Another fire that loops seamlessly. |
| [`infernoBlue`](https://assets.rune.build/images/docs-rune/styling/shader-infernoBlue.webp) | `inferno` with blue flames. |

### Over the text

| Shader | What it does |
| --- | --- |
| [`bomb`](https://assets.rune.build/images/docs-rune/styling/shader-bomb.webp) | A ring expands from the center, pushing the characters under it outward like a magnifying glass. |
| [`crumble`](https://assets.rune.build/images/docs-rune/styling/shader-crumble.webp) | The characters crumble to dust and fall, are swept up, then drop back into place. |
| [`rings`](https://assets.rune.build/images/docs-rune/styling/shader-rings.webp) | Gathers the characters into concentric rings that spin, scatter and condense, then sends them home. |
| [`spotlights`](https://assets.rune.build/images/docs-rune/styling/shader-spotlights.webp) | Dims the screen and sweeps spotlights over it. |
| [`thunderstorm`](https://assets.rune.build/images/docs-rune/styling/shader-thunderstorm.webp) | Darkens the screen and lets a storm loose over it, with lightning that lights up the text. |
| [`unstable`](https://assets.rune.build/images/docs-rune/styling/shader-unstable.webp) | Shuffles the characters, which rumble and heat up until they blow apart, then reassemble. |
| [`vhsTape`](https://assets.rune.build/images/docs-rune/styling/shader-vhsTape.webp) | Plays the screen back like a worn tape, with tearing, glitches and snow. |

### Color and frames

| Shader | What it does |
| --- | --- |
| [`grayFade`](https://assets.rune.build/images/docs-rune/styling/shader-grayFade.webp) | Fades the colors of the screen to gray. |
| [`pulse`](https://assets.rune.build/images/docs-rune/styling/shader-pulse.webp) | Pulses every cell toward a color and back. |
| [`shine`](https://assets.rune.build/images/docs-rune/styling/shader-shine.webp) | Sweeps a band of light diagonally across the screen. |
| [`shineFrame`](https://assets.rune.build/images/docs-rune/styling/shader-shineFrame.webp) | `shine`, over the frames of windows only. |
| [`radarFrame`](https://assets.rune.build/images/docs-rune/styling/shader-radarFrame.webp) | A radar sweep circles the frames of windows. |
| `nop` | Draws nothing. |

With the built-in logo as your [wallpaper](./wallpaper.md), `shaderrun intro`
also plays its intro.

## Where Rune plays them

Each animation below is on by default. Set it to `false` to turn it off, or, for
those that take settings, set `enabled: false` in its section.

### When Rune starts

`animations.intro` plays the intro of the built-in logo. See
[The intro](./wallpaper.md#the-intro).

### When a workspace opens

- `animations.loading_workspace` fades the screen to gray while a workspace
  loads. Turning it off also turns off `open_workspace`, which takes over from
  it.
  - `shader`: a cell shader, by name, or the path of a
    [Kage shader](#kage-shaders), to play in place of the fade.
  - `duration`: how long `shader` plays, such as `"500ms"`. Defaults to `"1s"`.
    It then holds its last frame until the workspace has loaded.
- `animations.open_workspace` reveals the workspace once it has loaded. By
  default, the GUI sends a shockwave from the center of the screen the
  workspace takes over, leaving the workspace behind it, and a terminal sweeps
  a quick `burn` over that screen.
  - `shader`: any cell shader, by name, or the path of a
    [Kage shader](#kage-shaders). The [reveals](#reveals) uncover the
    workspace from the screen it takes over, and so can a Kage shader, which
    reads both.
  - `duration`: how long it plays, such as `"1500ms"`.

```yaml tab
animations:
  open_workspace:
    shader: matrix
    duration: 1500ms
```

```python tab
config["animations"]["open_workspace"]["shader"] = "matrix"
config["animations"]["open_workspace"]["duration"] = "1500ms"
```

### While a review loads

`animations.loading_diffview` plays over a small card in the middle of the
window while [`diffview`](../learn/diffview.md) looks up, fetches or checks out
a pull request, reads a large diff, or refreshes a review because you asked it
to. The card says what it's waiting for. It shows up only when that takes more
than a moment, takes neither the focus nor any keys, so you can go on working,
and steps aside while Rune asks you something.

- `frames`: the ASCII animation next to the message: a string of characters,
  a frame each, or a list of frames. Frames of several lines go above the
  message. An empty string shows the message alone.
- `shader`: one of `blaze`, `burn`, `inferno`, `pulse` or `shine`, or the path
  of a [Kage shader](#kage-shaders), to play over the card, frame and all, a
  loop at a time. `pulse` plays in its place in a terminal, unless `fallback`
  names another of them, or is `false`.
- `fps`: how many frames of either it plays per second.
- `loop`: how long one loop of the shader lasts, such as `"1600ms"`.

The shaders take the same settings as they do
[over working tabs](#over-working-tabs), under a key named after each.

```yaml tab
animations:
  loading_diffview:
    frames: ["[=   ]", "[ =  ]", "[  = ]", "[   =]", "[  = ]", "[ =  ]"]
    fps: 8
    shader: pulse
```

```python tab
config["animations"]["loading_diffview"]["frames"] = [
    "[=   ]", "[ =  ]", "[  = ]", "[   =]", "[  = ]", "[ =  ]",
]
config["animations"]["loading_diffview"]["fps"] = 8
config["animations"]["loading_diffview"]["shader"] = "pulse"
```

### While a tab waits for its extension

`animations.pending_tab` plays while Rune waits for an extension to open a
tab, for example when it restores a chat before Rune Agent starts. The message
appears immediately. The animation starts after 200 ms and stops when the tab
opens or shows an error. Set `pending_tab` to `false` to keep just the message.

In the GUI, `warp` sends stars streaming past the message in a 4-second loop
at 30 fps. When the tab opens, `arrival` turns the streaks into points of light
that resolve into the new text over 400 ms at 60 fps. Run `shaderrun warp`
to preview both phases over the whole workspace.

You can use the tab right away. Typing or using the mouse ends the reveal.
Rune skips it if the waiting animation never played, so a tab that opens
within 200 ms gets neither effect.

Set `reveal: false` to keep the stars but switch straight to the tab. Like
`pending_tab`, `reveal` also accepts `enabled: false`. An empty or omitted
`reveal.shader` pairs `arrival` with `warp` only. If you choose a different
waiting effect, set `reveal.shader` to `arrival` or a [Kage shader](#kage-shaders)
path to opt in. Set `duration` and `fps` inside `reveal` to change its timing
independently of the loop.

For example, to show the message under clear water and then play `arrival`:

```yaml tab
animations:
  pending_tab:
    shader: water
    loop: 24s
    fps: 30
    reveal:
      shader: arrival
      duration: 400ms
      fps: 60
```

```python tab
pending = config["animations"]["pending_tab"]
pending["shader"] = "water"
pending["loop"] = "24s"
pending["fps"] = 30
pending["reveal"] = {"shader": "arrival", "duration": "400ms", "fps": 60}
```

Run `shaderrun water` to preview one 24-second loop over the whole screen.
A terminal plays `shine` over the text at 15 fps in a 1600 ms loop, without a reveal.
You can also set `shader` to any of the [working tab effects](#over-working-tabs)
(`blaze`, `burn`, `inferno`, `pulse` or `shine`) or the path of a
[Kage shader](#kage-shaders). `warp` and `water` fall back to `shine` where they
cannot run, and a custom shader to `pulse`. Set `fallback` to another cell
effect or `false` for none.

### Over the command prompt

`animations.command_prompt` sends a radar sweep round the frame of the command
prompt while it is open. Here is
[a yellow sweep that goes round twice](https://assets.rune.build/images/docs-rune/styling/anim-prompt.webp),
from the settings below with `color: yellow`.

- `color`: the color the sweep lights the frame in.
- `angular_width`: more than 0 and up to 1: how much of a full turn the sweep
  covers.
- `cycles`: how many turns it makes a loop, 1 or more.
- `loop`: how long a loop lasts, such as `"2s"`. Defaults to `"1200ms"`.
- `shader`: the path of a [Kage shader](#kage-shaders) to play over the
  prompt in place of the sweep, a loop at a time. The sweep plays in its
  place in a terminal, unless `fallback` is `false`.

```yaml tab
animations:
  command_prompt:
    color: blue
    angular_width: 0.5
    cycles: 2
```

```python tab
config["animations"]["command_prompt"]["color"] = "blue"
config["animations"]["command_prompt"]["angular_width"] = 0.5
config["animations"]["command_prompt"]["cycles"] = 2
```

### Over working tabs

`animations.active_content_tab` plays over content tabs whose program reports
it is [working](../learn/terminal/program-status.md), and
`animations.active_workspace_tab` over the workspace tabs that own one. Both
take the same keys:

- `enabled`: set to `false` to turn the effect off.
- `shader`: one of `blaze`, `burn`, `inferno`, `pulse` or `shine`, or the
  path of a [Kage shader](#kage-shaders) to play over each working tab, a
  loop at a time. The effects play over the tab's label, and a Kage shader
  over the whole tab, its icon and every row of the bar included. `pulse`
  plays in its place in a terminal, unless `fallback` names another of
  them, or is `false`.
- `outset`: how many cells past each side of a working tab a Kage shader
  plays, so that a glow can spill over the tabs next to it and the bar's
  frame. Defaults to `1`. The bar keeps that many cells free before its
  first tab and after its last, so the tabs at its ends have room too. It
  stays within the bar, and two working tabs close together split the
  cells between them.
- `fps`: how many times per second the effect redraws.
- `loop`: how long one loop of the effect lasts, such as `"2400ms"`. The
  flames of `blaze` and `inferno` take a few dozen loops to come round, so a
  shorter loop makes the fire faster.

Settings that only apply to one shader go under a key named after it, and are
only used while that shader is selected, or is the `fallback` of a Kage
shader. All of them are optional:

| Shader | Setting | Effect |
| --- | --- | --- |
| `pulse`, `shine` | `color` | The colour the label is blended toward. Defaults to white. |
| `pulse`, `shine` | `intensity` | 0 to 1: how far the label is blended at the peak, where 1 reaches `color`. Subtle by default, so the label keeps its status colour. |
| `shine` | `band_width` | 0 to 1: how much of the label the band covers. Narrower reads as a glint, wider as a wash. |
| `shine` | `direction` | The way the band sweeps: `bottom_left_to_top_right` (default), `top_left_to_bottom_right`, `left_to_right`, `right_to_left`, `top_to_bottom` or `bottom_to_top`. |
| `blaze`, `inferno` | `color` | Turns the flames' red to this colour's hue, keeping their shading. Defaults to red; a grey also keeps them red. |
| `blaze`, `inferno` | `swap_red_blue` | Blue flames rather than red, which do not read as an error. Applied after `color`. |
| `burn` | `gradient` | The list of colours a character goes through as it burns. |
| `burn` | `duration` | 0 to 1: the part of a loop each character burns for. Shorter makes a narrower wave. |
| `burn` | `seed` | Picks another burn order. |
| `burn` | `origin` | 0 to 1: where across the label the wave starts, 0 being its left edge. `None` (the default) starts it at a random character. |
| `blaze`, `burn`, `inferno` | `animate_background` | `true` animates the cell background rather than only colouring the text: blaze and inferno set it on fire, and burn burns the label glyph by glyph. |

```yaml tab
animations:
  active_workspace_tab:
    shader: shine
    shine:
      color: green
      intensity: 0.8
      band_width: 0.4
```

```python tab
config["animations"]["active_workspace_tab"]["shine"] = {
    "color":      "green",
    "intensity":  0.8,
    "band_width": 0.4,
}
```

See them on a working tab: a yellow
[`shine`](https://assets.rune.build/images/docs-rune/styling/anim-tab-shine.webp),
and a [`blaze`](https://assets.rune.build/images/docs-rune/styling/anim-tab-blaze.webp)
with `fps: 20` and `loop: 300ms`.

### Screensaver

`animations.screensaver` plays a shader once Rune has had no input for a while.
Each time it starts, it plays the next of the shaders you list, starting over
after the last one. The shader plays a pass at a time, over and over, until
input stops it. Each shader decides what it draws, including whether your
workspace still shows through.

- `shaders`: the shaders to play: [cell shaders](#cell-shaders) by name, such
  as `matrix`, `rain` or `inferno`, the paths of
  [Kage shaders](#kage-shaders), or sections with the `shader`, `uniforms`,
  `images` and `fallback` of a Kage shader. A single one, such as
  `shaders: inferno`, plays just that one. An empty list means there is no
  screensaver.
- `idle_timeout`: how long Rune waits without input before it starts, such as
  `"10m"` (the default).
- `duration`: how long one pass lasts. Defaults to `"1m"`. The fires, `blaze`
  and `inferno`, keep their own pace, so a pass of one lasts as many whole
  cycles of the fire as it takes to cover `duration`: about 31s each for
  `blaze` and 100s for `inferno`.
- `time_shader`: how a pass plays the shader's animation:
  - `loop` (the default): from start to end.
  - `ping_pong`: to the end and back.
  - `reverse`: from end to start.
  - `accelerate`: starting slow and speeding up.
  - `decelerate`: starting fast and slowing down.
  - `boomerang`: to the end and back, slowing down at the end.
- `fps`: how many times per second it redraws. Defaults to 30.
- `enabled`: set to `false` to turn it off without removing your shaders.

Any key, mouse movement, click or paste stops it. That input is not swallowed:
it still reaches the editor, so the key that wakes Rune up is typed as usual.

```yaml tab
animations:
  screensaver:
    shaders: [matrix, rain, inferno]
    idle_timeout: 5m
    duration: 30s
    time_shader: ping_pong
```

```python tab
config["animations"]["screensaver"]["shaders"] = ["matrix", "rain", "inferno"]
config["animations"]["screensaver"]["idle_timeout"] = "5m"
config["animations"]["screensaver"]["duration"] = "30s"
config["animations"]["screensaver"]["time_shader"] = "ping_pong"
```

## Kage shaders

A Kage shader is a `.kage` file written in
[Kage](https://ebitengine.org/en/documents/shader.html), the Go-like shading
language of Ebitengine, which draws Rune's window. Give its path as the
`shader` of `loading_workspace`, `open_workspace`, `loading_diffview`,
`pending_tab`, `pending_tab.reveal`, `command_prompt`, `active_content_tab` or
`active_workspace_tab`, or as one of
the screensaver's `shaders`. `$VARS` and `~` in the path are expanded. The section that sets it
can also set:

| Key | Value |
| --- | --- |
| `uniforms` | Values for the uniforms the shader declares: a number for a `float` or an `int`, a list of numbers for a vector, a matrix or an array, and a color, such as `"blue"` or `"#D34728"`, for a `vec4`. Colors follow the theme. |
| `images` | The paths of PNGs for the inputs that the animation leaves to you, which the shader reads at their own size, as a [wallpaper shader](./wallpaper.md#use-images-in-a-shader) reads its images. |
| `fallback` | The cell shader to play in a terminal or when the shader fails, by name, or `false` for none. Loading and opening a workspace fall back to their default animations, the command prompt to its radar sweep and the screensaver to none. Tabs and the review card take the [working tab effects](#over-working-tabs), defaulting to `pulse` for a file and `shine` for `warp` and `water`. The pending tab's reveal is GUI only, with no fallback. |

```yaml tab
animations:
  open_workspace:
    shader: ~/.rune/reveal.kage
    duration: 600ms
    uniforms:
      Edge: "#7aa2f7"
    fallback: rain
  active_workspace_tab:
    shader: ~/.rune/glow.kage
    loop: 2s
    fallback: shine
  screensaver:
    shaders:
      - matrix
      - ~/.rune/aurora.kage
```

```python tab
config["animations"]["open_workspace"] = {
    "shader": "~/.rune/reveal.kage",
    "duration": "600ms",
    "uniforms": {"Edge": "#7aa2f7"},
    "fallback": "rain",
}
config["animations"]["active_workspace_tab"] = {
    "shader": "~/.rune/glow.kage",
    "loop": "2s",
    "fallback": "shine",
}
config["animations"]["screensaver"]["shaders"] = ["matrix", "~/.rune/aurora.kage"]
```

The shader draws every pixel of what it plays over while it plays: the
window, each working tab and the cells its `outset` adds, or the command
prompt or the card of a review that loads, frame and all. It reads what it plays over from the inputs below,
at `srcPos`. The inputs that follow them are the `images` you set:

| Animation | `imageSrc0` | `imageSrc1` | `images` |
| --- | --- | --- | --- |
| `loading_workspace` | The screen, as it changes. | | From `imageSrc1`. |
| `open_workspace` | The workspace that opened, as it changes. | The screen it takes over, as loading left it. | From `imageSrc2`. |
| `loading_diffview` | The card, as its `frames` play. | | From `imageSrc1`. |
| `pending_tab` | The window of the tab, with what it waits for. | | From `imageSrc1`. |
| `pending_tab.reveal` | The loaded tab, as it changes. | The last visible frame of the waiting tab. | From `imageSrc2`. |
| `command_prompt` | The command prompt, as it changes. | | From `imageSrc1`. |
| `active_content_tab`, `active_workspace_tab` | The tab and the cells around it, as they change. | | From `imageSrc1`. |
| Screensaver | The screen, as it changes. | | From `imageSrc1`. |

Declare `//kage:unit pixels` so that positions are in window pixels, and
return colors premultiplied by their alpha. Rune sets these uniforms, which
you declare only if you use them:

| Uniform | Type | Value |
| --- | --- | --- |
| `Progress` | `float` | How far the animation is, from 0 at its start. It reaches 1 when a loading shader holds its last frame, and just under 1 on the last frame of the others. Over the command prompt, tabs and the card of a review that loads, it runs from 0 again every `loop`. |
| `Frame` | `float` | The frame of the animation, from 0. |
| `Total` | `float` | The number of frames the animation lasts, or a loop of it over the command prompt, tabs and the card of a review that loads. |
| `Resolution` | `vec2` | The size in pixels of what the shader plays over. |
| `CellSize` | `vec2` | The size of a cell in pixels. |
| `Background` | `vec4` | The theme's background color, as the window paints it. |
| `Foreground` | `vec4` | The theme's foreground color. |
| `Tab` | `vec4` | Over a working tab, where the tab lies in what the shader plays over, in pixels from its top-left corner: the tab's left, top, right and bottom edges. The cells its `outset` adds lie around it. |

For `open_workspace` and `pending_tab.reveal`, start on `imageSrc1` and end
on `imageSrc0` so the reveal doesn't jump. A screensaver plays a pass of
`duration` at a time through its `time_shader`, which sets `Progress`, so a
pass that ends where it starts loops seamlessly, as does a loop over the
command prompt or tabs. This shader dissolves the screen a workspace takes
over into the workspace, block by block, lighting the edge of each block as
it turns:

```go
//kage:unit pixels

package main

var Progress float
var Edge vec4

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	n := fract(sin(dot(floor(dstPos.xy/4), vec2(12.9898, 78.233))) * 43758.5453)
	reveal := smoothstep(n-0.1, n, Progress*1.1)
	glow := Edge * (reveal * (1 - reveal) * 4)
	return mix(imageSrc1At(srcPos), imageSrc0At(srcPos), reveal) + glow
}
```

A shader that cannot be read, or that declares one of these uniforms with
another type, shows the error when Rune starts or you save the config, and the
animation plays as if it had no `shader`. One that fails to compile shows the
error when it first plays, and its `fallback` plays in its place. Rune reads
the shader again each time you save it. To try your changes right away, play
it with `shaderrun`.

## Cursor effect

`animations.cursor` plays a shader over the window for a moment every time the
cursor jumps, such as to another window or another part of the file. It's off
by default, unlike the other animations, and plays in the GUI only. The
built-in shader is
[a flame that trails the cursor](https://assets.rune.build/images/docs-rune/styling/cursor-fire-trail.webp)
from where it jumped. Typing plays nothing. Set it to `true` to play the
flame, or set these keys:

- `enabled`: set to `true` to turn it on, or `false` to turn it off without
  removing your other settings.
- `shader`: the path of a cursor shader. `$VARS` in it are expanded. When it's
  empty, which is the default, Rune plays the built-in flame.
- `duration`: how long the shader plays after each jump, such as `"250ms"`
  (the default).

```yaml tab
animations:
  cursor:
    enabled: true
    shader: $HOME/.config/rune/cursor.kage
    duration: 400ms
```

```python tab
config["animations"]["cursor"]["enabled"] = True
config["animations"]["cursor"]["shader"] = "$HOME/.config/rune/cursor.kage"
config["animations"]["cursor"]["duration"] = "400ms"
```

### More cursor shaders

The [cursor pack](https://github.com/unstablebuild/rune-cursor-pack) bundles
more cursor shaders, such as
[a bolt of lightning](https://assets.rune.build/images/docs-rune/styling/cursor-lightning.webp)
that strikes the cursor,
[fire](https://assets.rune.build/images/docs-rune/styling/cursor-fire.webp) and
[a smear](https://assets.rune.build/images/docs-rune/styling/cursor-smear.webp).
To install it, run this in the
[console](../learn/console.md):

```text
pkg install github.com/unstablebuild/rune-cursor-pack
```

The install turns the effect on with the lightning color shader, unless your
config already sets `animations.cursor`: Rune keeps the values you set. The
pack's README lists the path of each shader to set as `shader`, and
[Make Rune Yours](./styling.md#cursor-effect) shows a preview of each.

### Write your own

Cursor shaders are written in
[Kage](https://ebitengine.org/en/documents/shader.html), the Go-like shading
language of Ebitengine, which draws Rune's window. While it plays, the shader
draws every pixel of the window, which it reads with `imageSrc0At`: the window
as Rune drew it, without the cursor, which stays on top. The color it returns
replaces the pixel, so return `imageSrc0At(srcPos)` to leave a pixel unchanged,
or read another pixel to bend the text. Colors are premultiplied by their
alpha, so a color `c` goes over the window as `c + window*(1-c.a)`. Declare
`//kage:unit pixels` so that positions are in window pixels. Rune sets these
uniforms, which you declare only if you use them:

| Uniform | Type | Value |
| --- | --- | --- |
| `Time` | `float` | Seconds since the cursor jumped. |
| `Duration` | `float` | `duration`, in seconds. |
| `Cursor` | `vec4` | Where the cursor is: x, y, width and height in pixels. |
| `PreviousCursor` | `vec4` | Where the cursor jumped from. |
| `CursorColor` | `vec4` | The cursor color of the theme, premultiplied. |

Each shader decides how far the cursor must move to play it, with two
constants, measured in cells:

| Constant | Default | The shader plays when the cursor moves |
| --- | --- | --- |
| `MinJumpRows` | `2` | at least this many rows up or down. |
| `MinJumpColumns` | `9` | at least this many columns along the same row. |

With the defaults, typing, `Enter` and lines that wrap as you type play
nothing, and so do moves to the line above or below. While the shader plays,
it redraws the whole window up to 120 times a second, so each move that plays
it has a cost. A shader that sets both constants to `1` plays on every
keystroke, and pays that cost on every frame while you type. Smaller moves
keep a shader that is already playing going: `Cursor` follows them, while
`Time` and `PreviousCursor` stay those of the jump.

A shader that fails to compile, that declares one of the uniforms with another
type, or that sets one of the constants to anything but a whole number of at
least 1, turns the effect off and shows the error. Rune reads the shader when
you save it, or the config, so your changes play from the next jump. This
shader sends a ripple through the text around the cursor on every keystroke,
tinted with the cursor
color:

```go
//kage:unit pixels

package main

const MinJumpRows = 1
const MinJumpColumns = 1

var Time float
var Duration float
var Cursor vec4
var CursorColor vec4

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	center := Cursor.xy + Cursor.zw/2
	offset := dstPos.xy - center
	if length(offset) < 1 {
		return imageSrc0At(srcPos)
	}
	p := Time / Duration
	wave := exp(-abs(length(offset)-p*Cursor.w*6)/4) * (1 - p)
	window := imageSrc0At(srcPos - normalize(offset)*wave*6)
	tint := CursorColor * wave * 0.3
	return tint + window*(1-tint.a)
}
```

The shaders of the [cursor pack](https://github.com/unstablebuild/rune-cursor-pack)
are fuller examples.
