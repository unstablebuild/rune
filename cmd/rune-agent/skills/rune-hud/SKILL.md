---
name: rune-hud
description: >
  Update Rune's configuration and assets to create or refine themes:
  frames, focus, scrollbars, tabs,
  prompts, editor and Agent status bars, composer, notifications, inbox,
  quick menu, wallpaper, icons, sprites, Kage shaders, transitions, cursor,
  screensavers and sounds. Stage configuration and artwork and check them
  in a private Rune instance. Not for Rune source development.
---

# Rune HUD images and sounds

For questions or previews, explain or demonstrate without installing anything.
For edits, own the loop below. Never ask for measurements, diagnostics or
screenshots you can obtain yourself.

## Choose the scope

- **Refinement:** fix the named surface and its joins. Keep other artwork,
  information, behaviour and settings.
- **Complete theme:** read art-direction first. Set the visual direction before
  spending on art. Audit every family in its checklist; deliberately design or
  retain each, not decorate everything.

Don't add aliases, bindings, sounds or app icons unless requested.

## Load on demand

Use `read_file` on the paths below, prefixed with the skill directory, e.g.
`<builtin>/rune-hud/references/shaders.md`. Built-ins need no checkout.
Read configuration and verification for edits; otherwise load only relevant
sections. Use offset/limit, or document_read on the document a shortened
result names, for the rest of it.

- [Files, versions and overrides](references/configuration.md)
- [Art direction and theme checklist](references/art-direction.md)
- [Painted art, sprites and URIs](references/sprites.md)
- [Surface keys and dimensions](references/surfaces.md)
- [Frames, corners and floats](references/frames.md)
- [Panels, focus and transparency](references/focus.md)
- [Scrollbars, joins, outsets and fallbacks](references/joins.md)
- [Editor and Agent layouts](references/status-bars.md)
- [Kage image slots and controls](references/shaders.md)
- [Wallpaper and layered art](references/wallpaper.md)
- [Transitions, tabs, cursor and screensavers](references/animations.md)
- [Sounds](references/sounds.md)
- [Private preview, state checks and activation](references/verification.md)

## Edit and verify

1. Work only on theme configuration and assets. Even in Rune's repo, don't
   search, read or change Rune source, build, install toolchains or run tests
   for an appearance request. Explain unsupported effects; don't invent keys.
2. Discover `$RUNE_DATADIR`, active includes, personal overrides, manifest and
   assets. Record rollback and inventory affected status fields and menu actions.
   Capture a baseline with `rune_gui`. Never capture, reload or restart the
   user's Rune. If private preview is unavailable or broken, stop before activation.
3. Stage a new version with fresh URIs. Iterate one surface at a time. Use
   painted art for figures; use shaders for scalable geometry, light and motion.
4. After each revision, inspect `rune_gui` `["screenshot"]` and fix errors,
   clipping, lost fields, animation spill and broken rails. Test the effective
   config, not just the overlay. Recheck affected states before activation.
5. After verification, update the manifest. For local installs, remove any
   prior version's include and append the new one last. That is the only user
   config edit. Report version, changes, overrides, unchecked states, activation
   and rollback. Ask for feedback on the result, not a series of approvals.
