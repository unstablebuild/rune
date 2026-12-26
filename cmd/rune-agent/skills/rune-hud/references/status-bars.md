# Editor and agent status-bar layouts

Use this reference to edit the theme's configuration without a Rune source
checkout. Dimensions below are configuration units, not measurements the user
must supply. Start with the existing layout and refine the result using
screenshots. Preserve the user's useful status information while changing its
presentation.

## Before changing a layout

1. Inventory the actual field pipelines in both normal and focused layouts,
   including fields hidden in the screenshot. Compare the user's active
   layout with the installed defaults. Keep the user's intentional omissions;
   don't accidentally lose fields when replacing a whole string. Note any
   personal overrides, especially `gauge_width`, before choosing dimensions.
2. Compare the before/after fields by **information**, not just count. Keep
   mode, path, Git and position in the editor. In Agent preserve conversation,
   model, effort, phase, speed, time, cache and context when present. Don't
   confuse output budget with context capacity or cumulative tokens. Prefer
   one labelled gauge over duplicate context readouts unless requested.
3. Check an idle row, a long task, realistic model/conversation names and
   nonzero usage at the target width and in a split. See [verification](verification.md).
   Compare the runtime drop order below before sacrificing information for art.
   A missing metric may be hidden, dropped for space or absent from the
   template. Distinguish those cases in the report.

### Recipe: a foreground-only mode label

Rune supplies black letters on the mode colour. A static `fg` alone loses to
those runtime colours. Reverse just `.Status` and set the fallback pair in
reverse order. For a uniform strip use the palette's `black` as the editor
bar background in both states if that fits the design. Don't redefine the
global black palette entry. Check NORMAL, INSERT and VISUAL for a stray patch.
These are fragments to splice into the existing layout, not replacements.

```gotemplate
{{ .Status | fg "black" | bg "#e5ca97" | reverse | bold }}  {{ .Filepath }}
```

### Recipe: painted ends and a flush context gauge

Use a continuous transparent-centre rail (optional shader), a left crest over
the first few columns and a right crest after the right-aligned fields. Match
the art's upper and lower rails to the text row; reserve only the solid part.
The following are three separate placement examples for a single-line layout:

```gotemplate
{{ .Image | src "file://$RUNE_DATADIR/etc/hud-ember-v2/rail.kage" | width "100%" | height 1 | reserve 0 | x_offset "50%" | fit "fill" | z_index 0 | alt "" }}
{{ .Image | src "file://$RUNE_DATADIR/etc/hud-ember-v2/left.png" | width 14 | height 3 | reserve 5 | x_offset 7 | fit "fill" | z_index 1 | alt "" }}
{{ .ShiftRight }}{{ .Conversation }}   {{ .CachePct }}  {{ .Elapsed }}  {{ .ContextGauge }}{{ .Image | src "file://$RUNE_DATADIR/etc/hud-ember-v2/right.png" | width 16 | height 3 | reserve 4 | x_offset -4 | fit "fill" | z_index 1 | alt "" }}
```

For an even-width right ornament ending at the bar edge, use `x_offset =
reserve - width/2`. No literal space after the gauge. Check for transparent
padding **inside** the art and a rail shader fading out the last gauge cell.
Use `overflow` only if a tip must cross the component boundary. Test long
paths: if the editor drops the last image, anchor a zero-reservation ornament
from the start at `x_offset "100%"` with the right half of the source blank
and protect the end of the label. Verify the font renders the database icon;
use `cache` if it doesn't. Round gauge width to whole columns (18 → 14 for
about 20% narrower). Report the effective width, not just the theme value.

### Configuration paths and activation

| Bar | Layout key | Other relevant keys |
|---|---|---|
| Editor | `editor.status_bar.layout` | `background_attr.bg`, `foreground_error_attr.fg` under `editor.status_bar` |
| Agent | `extensions.rune-agent.config.status_bar.layout` | `enabled`, `background_attr`, `status`, and the gauge settings below, under `extensions.rune-agent.config.status_bar` |

A screenshot applies both bars' keys to the open editors and chats and to
those opened later, and reads their images again, so you can overwrite an
image at the same path while you iterate.

Add the examples to the staged version's `config.yaml`; do not replace
unrelated keys or remove the user's useful fields.

### Layout syntax

A layout is a single-line string containing literal text and actions such as
`{{ .Status | bold }}`. It uses a restricted template syntax, **not a general
Go template**.

- Field names are case-sensitive. The complete field lists are below.
- Pipes apply the styling directives below; image directives apply only to
  `.Image`.
- `.ShiftRight` is a pivot: elements before it align left, elements after it
  align right, with the unused space between them. Use at most one pivot.
- Use each ordinary field at most once. Repeating `.Status`, for example, does
  not create independently styled copies: the occurrences share one component
  and the last occurrence's formatting. Multiple `.Image` elements are allowed.
- `if`, `else`, `range`, variables, nested field lookups, `printf`, and arbitrary
  expressions are not supported.
- There is no `.Text`, `.Space`, or `.Padding` field, nor a `prefix`, `suffix`,
  `pad`, `align`, `flex`, `format`, or `attr` directive. Use literal text and the
  spacing rules below. `width` cannot be used on text fields.
- Keep YAML layout strings quoted. Single-quoted YAML lets the pipeline's
  double quotes remain unescaped. Avoid multiline layout strings: line breaks
  are not a row-layout feature.

#### Text styling directives

These directives apply to the field and its attached literal text:

| Directive | Syntax |
|---|---|
| Foreground | `fg "silver"`, `fg "#c0c0c0"`, `fg "default"` |
| Background | `bg "navy"`, `bg "#101828"`, `bg "default"` |
| Style flags | `bold`, `italic`, `underline`, `reverse`, `blink`, `dim`, `strikethrough` |

Colours accept lowercase W3C colour names, six-digit `#RRGGBB` values and
`default`. Named colours can be remapped by Rune's active theme. Style flags
take no arguments. These directives do not tint image pixels.

Runtime status colours take precedence over layout colours. If a runtime
attribute sets either foreground or background, its colour pair replaces the
layout's pair rather than filling in only the missing side. Style flags are
combined. A missing background falls back to the bar's background. `default`
does not force a dynamically coloured field to ignore its runtime colour.

#### Literal text, padding and separators

Literals belong to an adjacent field and inherit its attributes; they are not
independently styled segments. Their placement matters:

1. Text before the first field is its prefix.
2. On the left side of `.ShiftRight`, text after a field attaches to that field
   until the first **two consecutive spaces**. Those two spaces and the
   remaining text become the next field's prefix.
3. On the right side, text through the first two-space separator stays with
   the preceding field; any remaining text prefixes the next field.
4. Trailing text attaches to the last field.
5. Put the first action immediately after `.ShiftRight`. This avoids an editor
   parser difference: the agent preserves a literal directly after the pivot,
   but the editor can attach it to the invisible pivot instead.

For example, on the left side:

```gotemplate
{{ .Status }} {{ .Model }}
```

The single space has the Status colour. In this version:

```gotemplate
{{ .Status }}  {{ .Model }}
```

The two spaces prefix Model and have Model's colour. Adding several spaces
*after* Status therefore does not necessarily extend its coloured background.
For a coloured area before Status, place padding in its prefix; see the
transparent-ornament example below.

In the agent bar, an empty value hides its attached literals too. Do not attach
a separator that must always remain visible to an optional field such as
`.Elapsed` or `.MaxTokens`.

### Editor fields

| Field | Display |
|---|---|
| `.Status` | Editor mode or status message; mode-dependent attributes are supplied by the editor. |
| `.Filepath` | Workspace-relative filepath and dirty, recovered or read-only indicator. |
| `.GitShortRef` | Git HEAD short reference; `untracked` when the reference cannot be obtained. |
| `.GitDiffAdd` | Added-line count. |
| `.GitDiffDel` | Deleted-line count. |
| `.Language` | Syntax language ID, or `unknown`; parser errors can change its foreground. |
| `.CursorLine` | One-based cursor line. |
| `.CursorColumn` | One-based cursor column. |
| `.TotalLines` | Number of buffer lines. |
| `.DiagError`, `.DiagWarn`, `.DiagInfo` | Accepted by the parser but currently not populated; do not rely on them as working diagnostic counters. |
| `.Image` | Image placement; see Image directives. |
| `.ShiftRight` | Right-alignment pivot. |

Example:

```yaml
editor:
  status_bar:
    background_attr: {bg: "#202020"}
    foreground_error_attr: {fg: red}
    layout: ' {{ .Status | bold }}  {{ .Filepath }}{{ .ShiftRight }}{{ .Language | fg "silver" }}  {{ .CursorLine }}:{{ .CursorColumn }} '
```

Only the background of `editor.status_bar.background_attr` is used; use field
pipelines for static foregrounds. Only the foreground of
`foreground_error_attr` is used, for language-parser errors. Filepath and Git
fields also have runtime attributes for dirty/read-only/error states.

The editor does not have the agent's `status.<PHASE>.attr` configuration.
Vim and Helix supply their mode colours:

- Vim: INSERT green, DELETE red, YANK/CASE fuchsia, SHIFT orange, COMMENT lime,
  VISUAL blue, V-LINE teal, V-BLOCK aqua, REPLACE yellow, SEARCH silver.
- Helix: SELECT blue, INSERT green, GOTO/JUMP fuchsia, MATCH lime, VIEW orange,
  REPLACE yellow, BRACKET aqua, SEARCH silver.
- Those coloured modes use black foreground. NORMAL uses layout defaults.

When space is tight and Filepath is present, the editor drops the Git branch,
Git statistics, Language and TotalLines in that order before further clipping.
Do not design an ornament that relies on those optional fields always existing.

### Agent fields

| Field | Display |
|---|---|
| `.Spinner` | Current phase's animation frame; the default IDLE state shows a static icon. |
| `.Status` | `IDLE` between turns; `ASKING` while waiting for an answer; otherwise the active task description or phase name. |
| `.Conversation` | Conversation name. |
| `.Elapsed` | Current turn duration, or previous turn duration when idle; hidden when no positive duration is available. |
| `.Model` | Model name. |
| `.Provider` | Provider name. |
| `.Effort` | Reasoning effort, or `default` when unset. |
| `.Speed` | Speed setting; hidden at standard speed. |
| `.MaxTokens` | Output-token budget; hidden when nonpositive. |
| `.TokensSent` | Cumulative input-token count. |
| `.TokensReceived` | Cumulative output-token count. |
| `.ContextTokens` | Current context occupancy. |
| `.ContextWindow` | Model context-window capacity. |
| `.ContextPct` | Context occupancy percentage, such as `42%`. |
| `.Cache` | Cache-hit percentage; hidden before any input tokens have been sent. |
| `.CachePct` | Cache-hit percentage, including `0%` before input. |
| `.ContextGauge` | Context gauge labelled occupancy/capacity. |
| `.CacheGauge` | Cache-hit gauge labelled `cache N%`. |
| `.Image` | Image placement; see Image directives. |
| `.ShiftRight` | Right-alignment pivot. |

Token counts are formatted as integers below 1000, otherwise rounded `k`/`m`
values. They do not include a `tokens` suffix. Durations use `Ns`, `Nm Ns` or
`Nh Nm`. Percentages already include `%`; do not add a second one.

Status is padded on the right to the longest phase name in the configured
palette. Longer task descriptions can extend it. Its colour follows the phase
even when its text is a task description.

Example:

```yaml
extensions:
  rune-agent:
    config:
      status_bar:
        enabled: true
        background_attr: {fg: silver, bg: "#202020"}
        layout: '{{ .Spinner }} {{ .Status | bold }}  {{ .Conversation }}{{ .ShiftRight }}{{ .Elapsed }}  {{ .Model }}  {{ .ContextPct }}'
```

The agent uses both `fg` and `bg` from `background_attr`; the background fills
the row. It does not automatically fill the whole row with the phase colour.

#### Agent phase colours

`status.<PHASE>.attr` colours Status and Spinner, including their ordinary
literal padding. `status.<PHASE>.animation.ch` is a sequence of spinner frames;
one rune is a still icon. `animation.attr` overrides Spinner colours only.

| Phase | Shipped foreground | Shipped background |
|---|---|---|
| `IDLE` | white | silver |
| `SENDING` | black | teal |
| `RECALLING` | white | purple |
| `REASONING` | white | navy |
| `RECEIVING` | black | fuchsia |
| `EXECUTING` | default | red |
| `COMPACTING` | default | gray |
| `ASKING` | black | yellow |
| `ERROR` | default | maroon |

All shipped phase attributes include bold. The IDLE spinner has yellow
foreground and the ERROR spinner red foreground.

`RECALLING` shows while memories are recalled, before a message is sent. A
theme that restyles `SENDING` and leaves `RECALLING` out gets `SENDING`'s look
for both; name `RECALLING` to tell them apart.

Override a phase without changing the others:

```yaml
extensions:
  rune-agent:
    config:
      status_bar:
        status:
          REASONING:
            attr: {fg: white, bg: "#244860", bold: true}
            animation:
              ch: "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"
              attr: {fg: yellow}
```

Unmentioned phases keep their defaults. Within one phase, specifying `attr`
replaces that attribute value, and specifying `animation` replaces that
animation configuration; specify all values you need within each. Omitting one
of the two retains its default. Animation colour overrides inherit unspecified
colours from the phase; animation style flags combine with the phase's flags.

Use the phase palette to change dynamic colours. `.Status | bg "red"` is a
static default, not an override of every runtime phase. Other fields and image
reservations do not inherit the phase palette.

Background glyphs such as `█▓▒░` attached to Status use the status background
as their foreground over the bar background. This creates coloured fade edges.
Ordinary spaces instead extend the solid status background.

#### Agent gauges

These keys belong under `extensions.rune-agent.config.status_bar`:

| Key | Meaning |
|---|---|
| `gauge_width` | Width of each gauge including its caps; default 18. |
| `gauge_empty_attr` | Attributes for the empty track and its label. |
| `gauge_cap_attr` | Attributes for the end caps. |
| `gauge_start_rune`, `gauge_end_rune` | First rune of each string is the cap. Empty strings omit caps, as the defaults do. |
| `context_gauge_fill_attrs` | Ordered list of attribute stops for the context gauge. Defaults to black text on green → yellow → red. |
| `cache_gauge_fill_attrs` | Ordered list of attribute stops for the cache gauge. Defaults to black text on red → yellow → green. |

Example:

```yaml
extensions:
  rune-agent:
    config:
      status_bar:
        gauge_width: 14
        gauge_empty_attr: {fg: silver, bg: "#202020"}
        gauge_cap_attr: {fg: silver}
        gauge_start_rune: "["
        gauge_end_rune: "]"
        context_gauge_fill_attrs:
          - {fg: black, bg: green}
          - {fg: black, bg: yellow}
          - {fg: white, bg: red}
        cache_gauge_fill_attrs:
          - {fg: white, bg: red}
          - {fg: black, bg: green}
        layout: '{{ .Spinner }} {{ .Status }}{{ .ShiftRight }}{{ .ContextGauge }}  {{ .CacheGauge }}'
```

Gauge pipelines style the surrounding literals, not the internally coloured
track. Use the gauge keys for the track. Preserve existing `shader`,
`shader_fps` and `shader_loop` settings when changing a layout; those configure
animation rather than layout elements.

#### Narrow agent bars

Elements are dropped in this order as width runs out: MaxTokens, Conversation,
CacheGauge, Cache/CachePct, Provider, Effort, TokensSent/TokensReceived, numeric
context fields, Model, ContextGauge, Elapsed. Status is then clipped. Spinner
and image reservations are not in that drop list. Keep reservations small and
do not assume a nearby optional field will always hold an ornament in place.

### Image directives

Only `src` is required. All image directives apply only to `.Image`.

| Directive | Argument and default | Limits / meaning |
|---|---|---|
| `src` | Quoted absolute `file:///`, `https://` or `http://` URI | No `~` or environment-variable expansion, except `$RUNE_DATADIR` in a `file://` URI. |
| `width` | Integer columns, default `2`, or quoted `"N%"` | 1–4096 cells or 1–100% of bar width. |
| `height` | Integer rows, default `1` | 1–4096. |
| `reserve` | Integer columns | Layout space consumed; defaults to numeric width, or **0 for percentage width**. Range 0–4096. |
| `x_offset` | Integer columns or quoted signed `"N%"`, default `0` | Positive moves right; negative left. ±4096 cells or ±100% of bar width. |
| `y_offset` | Integer rows, default `0` | Positive moves down; negative up. ±4096. |
| `x_pixel_offset`, `y_pixel_offset` | Integer device pixels, default `0` | Additional displacement, ±65536. Usually start with cell offsets and adjust visually. |
| `fit` | `"contain"` (default) or `"fill"` | Preserve source proportions or stretch to the image rectangle. No `cover`. |
| `z_index` | Signed 32-bit integer, default `0` | Layering described below. |
| `overflow` | No arguments; absent by default | Allow the image past the editor/chat bounds, up to the screen edge. |
| `max_cut` | Integer columns, default `1` | Hide the image when its layout element extends more than this far past the bar's end. Range 0–4096. Not an image crop percentage. |
| `alt` | Quoted string, default cross glyph `\uf00d` | Use `""` to avoid a failure marker. Newlines are permitted; other control characters are not. |
| `ttl` | Quoted duration, default `"24h"` | Nonnegative byte-cache lifetime, such as `"1h"`. Not a live-reload interval. |

#### Anchor, reservation and clipping

The anchor is the first reserved cell, after any literal prefix of the Image
element. With `reserve 0`, it is where the next element starts. The image is
centred on the anchor, then translated by its offsets. Even widths/heights
place the centre half a cell left/up of the anchor cell's centre. Percentage
widths and offsets truncate toward zero.

The reserved space and the drawn rectangle are independent:

- Increase `reserve` to push following text away; increase `width` to enlarge
  the art without necessarily moving the text.
- Use `reserve 0` for art layered behind an existing segment.
- An image taller than one row can overlap editor/chat content above the bar
  without `overflow`. Add `overflow` only to cross the component's outer bounds.
- Floating windows still cover overflowing images.
- Alt text remains clipped to the component, draws over text regardless of
  `z_index`, and follows cell offsets but not pixel offsets.

For a 6-column image starting at the next element's position, use `reserve 0`
and `x_offset 3`. Verify the result in a screenshot instead of asking for the
cell's pixel dimensions.

#### Image layering and transparency

| `z_index` | Placement |
|---|---|
| `0` or greater | Above text. |
| `-1073741824` through `-1` | Below text, above cell backgrounds. |
| Below `-1073741824` | Below backgrounds too; only cells without an explicit background reveal it. |

Higher values draw above lower values; later images win ties. Alpha holes show
the underlying layer. A transparent hole is not automatically filled with the
current status colour: the cells underneath it must belong to Status or Spinner.

### Example: status colour visible through a transparent ornament

Place an image with a transparent opening over literal padding belonging to
the existing Status field. Do not change the artwork's opaque pixels, invent
a coloured spacer field or duplicate Status.

Agent example:

```yaml
extensions:
  rune-agent:
    config:
      status_bar:
        layout: '{{ .Image | src "file:///absolute/path/ornament.png?v=2" | width 6 | height 3 | reserve 0 | x_offset 3 | z_index -1 | alt "" }}      {{ .Status | bold }}{{ .ShiftRight }}{{ .Model }}'
```

Editor example:

```yaml
editor:
  status_bar:
    layout: '{{ .Image | src "file:///absolute/path/ornament.png?v=2" | width 6 | height 3 | reserve 0 | x_offset 3 | z_index -1 | alt "" }}      {{ .Status | bold }}{{ .ShiftRight }}{{ .Filepath }}'
```

Replace the placeholder URI with the real asset path. There are **six spaces**
between the Image action and the Status action. On the left side of the pivot,
all six become Status's prefix. The image reserves no cells, so it overlaps
this coloured prefix rather than adding a separate blank segment. The status
label begins after the padding. `z_index -1` leaves text readable while showing
the ornament above the background.

The phase/mode colour fills only the status-bar row. A hole above or below that
row reveals editor/chat content, not the status colour. Align the opening with
that row or change the artwork; there is no dynamic multirow fill-rectangle
directive. For an existing design, adapt this pattern around its single Status
field and preserve its other fields rather than replacing the entire layout.

### Screenshot checks

- Verify the edit is active before interpreting a screenshot: a config that
  does not parse installs no new layout, and a notification says why.
- Inspect status text, optional fields and the transparent opening separately.
  Check whether padding belongs to the intended field before changing colours.
- Test available idle and active states: a task description can be wider than
  a phase label. Do not claim to have checked states that were not visible.
- Check narrow widths when possible. Large image reservations can displace
  text, and `max_cut` can hide an image when its element is clipped.
- A missing image may be a bad URI or clipped placement. Inspect
  notifications and the configured `log_path`.
- When the result differs from the brief, adjust the layout or asset and
  inspect another screenshot. No manual cell measurement is required.
