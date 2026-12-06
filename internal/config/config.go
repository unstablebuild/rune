// Copyright (C) 2017-2026 The Rune Authors
// SPDX-License-Identifier: GPL-3.0-or-later
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or (at
// your option) any later version.
//
// This program is distributed in the hope that it will be useful, but
// WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU
// General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

package config

import (
	"errors"
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/imageuri"
)

// GetFrameCharset is a helper which extracts and parses a component.FrameCharSet.
// Slots missing from the config keep their value in def, including the
// image URIs of the "graphics" table, where an empty string clears the
// slot, its "mode", "replace" or "overlay", and its "corner_width" and
// "corner_height", in cells, 0 or more. If any graphics entry is invalid,
// it returns def and every error.
func GetFrameCharset(c config.Config, key string, def component.FrameCharSet) (
	component.FrameCharSet, error,
) {
	cfg, err := c.GetConfig(key)
	if err != nil {
		return def, err
	}

	cs := def
	r, err := cfg.GetRune("topleft")
	if err == nil {
		cs.TopLeft = r
	}
	r, err = cfg.GetRune("topright")
	if err == nil {
		cs.TopRight = r
	}
	r, err = cfg.GetRune("bottomleft")
	if err == nil {
		cs.BottomLeft = r
	}
	r, err = cfg.GetRune("bottomright")
	if err == nil {
		cs.BottomRight = r
	}
	r, err = cfg.GetRune("horizontaltop")
	if err == nil {
		cs.HorizontalTop = r
	}
	r, err = cfg.GetRune("horizontalbottom")
	if err == nil {
		cs.HorizontalBottom = r
	}
	r, err = cfg.GetRune("verticalleft")
	if err == nil {
		cs.VerticalLeft = r
	}
	r, err = cfg.GetRune("verticalright")
	if err == nil {
		cs.VerticalRight = r
	}

	g := def.Graphics
	err = GetGraphics(cfg, "graphics", &g.Overlay,
		GraphicsSlot{Key: "topleft", URI: &g.TopLeft},
		GraphicsSlot{Key: "topright", URI: &g.TopRight},
		GraphicsSlot{Key: "bottomleft", URI: &g.BottomLeft},
		GraphicsSlot{Key: "bottomright", URI: &g.BottomRight},
		GraphicsSlot{Key: "horizontaltop", URI: &g.HorizontalTop},
		GraphicsSlot{Key: "horizontalbottom", URI: &g.HorizontalBottom},
		GraphicsSlot{Key: "verticalleft", URI: &g.VerticalLeft},
		GraphicsSlot{Key: "verticalright", URI: &g.VerticalRight},
	)
	if gcfg, gerr := cfg.GetConfig("graphics"); gerr == nil {
		err = errors.Join(err,
			getCornerSize(gcfg, "corner_width", &g.CornerWidth),
			getCornerSize(gcfg, "corner_height", &g.CornerHeight))
	}
	if err != nil {
		return def, err
	}
	cs.Graphics = g
	return cs, nil
}

// getCornerSize reads into n the cells at key of the graphics table
// gcfg, leaving n as it is when key is missing.
func getCornerSize(gcfg config.Config, key string, n *int) error {
	v, err := gcfg.GetInt(key)
	switch {
	case errors.Is(err, config.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("graphics.%s: %w", key, err)
	case v < 0:
		return fmt.Errorf("graphics.%s: expected 0 or more cells, got %d", key, v)
	}
	*n = v
	return nil
}

// ShaderKey is the key of a graphics table that names the shader of
// every slot the table leaves out, unless a GraphicsSlot reads it.
const ShaderKey = "shader"

// GraphicsSlot is an image URI that GetGraphics reads from Key. A shader
// in it is told State. A slot whose Key is ShaderKey reads the table's
// shader, which then fills no other slot.
type GraphicsSlot struct {
	Key   string
	URI   *string
	State imageuri.State
}

// GetGraphics reads the graphics table at key: the URI of each slot from
// its Key, where an empty string clears the slot, and into overlay its
// "mode", "replace" or "overlay", unless overlay is nil. What the table
// leaves out keeps its value, but for the shader its ShaderKey names,
// which fills every slot it leaves out. Every shader of the table, those
// kept included, takes the uniforms its "uniforms" table sets (see
// GetUniforms) and the state of its slot (see imageuri.State.Apply).
// Nothing changes when key is missing. If any entry is invalid, nothing
// changes and it returns every error.
func GetGraphics(
	c config.Config, key string, overlay *bool, slots ...GraphicsSlot,
) error {
	gcfg, err := c.GetConfig(key)
	if errors.Is(err, config.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}

	var errs []error
	var mode bool
	if overlay != nil {
		mode = *overlay
		switch m, err := gcfg.GetString("mode"); {
		case errors.Is(err, config.ErrNotFound):
		case err != nil:
			errs = append(errs, fmt.Errorf("%s.mode: %w", key, err))
		case m == "replace" || m == "overlay":
			mode = m == "overlay"
		default:
			errs = append(errs, fmt.Errorf(
				`%s.mode: expected "replace" or "overlay", got %q`, key, m))
		}
	}
	uris := make([]string, len(slots))
	shader, hasShader, err := getShader(gcfg, key)
	if err != nil {
		errs = append(errs, err)
	}
	fill := shader
	if slices.ContainsFunc(slots, func(s GraphicsSlot) bool { return s.Key == ShaderKey }) {
		fill = ""
	}
	uniforms, err := GetUniforms(gcfg, key)
	if err != nil {
		errs = append(errs, err)
	}
	for i, slot := range slots {
		uris[i] = *slot.URI
		if slot.Key == ShaderKey {
			if hasShader {
				uris[i] = shader
			}
			continue
		}
		uri, err := gcfg.GetString(slot.Key)
		if errors.Is(err, config.ErrNotFound) {
			if fill != "" {
				uris[i] = fill
			}
			continue
		}
		if err == nil && uri != "" {
			err = imageuri.ValidateURI(uri)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s.%s: %w", key, slot.Key, err))
			continue
		}
		uris[i] = uri
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if overlay != nil {
		*overlay = mode
	}
	for i, slot := range slots {
		uri := uris[i]
		if uri != "" {
			uri = slot.State.Apply(imageuri.WithUniforms(uri, uniforms))
		}
		*slot.URI = uri
	}
	return nil
}

// getShader returns the URI of the shader the graphics table gcfg at key
// names, which is empty when it names none, and whether it sets its
// ShaderKey.
func getShader(gcfg config.Config, key string) (string, bool, error) {
	uri, err := gcfg.GetString(ShaderKey)
	switch {
	case errors.Is(err, config.ErrNotFound):
		return "", false, nil
	case err == nil && uri != "":
		if err = imageuri.ValidateURI(uri); err == nil && !imageuri.IsShaderURI(imageuri.Resource(uri)) {
			err = errors.New("expected the URI of a .kage shader")
		}
	}
	if err != nil {
		return "", false, fmt.Errorf("%s.%s: %w", key, ShaderKey, err)
	}
	return uri, true, nil
}

// GetUniforms reads the "uniforms" table of c, which sets uniforms of
// shaders by name: a number, a list of numbers or a colour, written as
// imageuri.WithUniforms takes them. A uniform that Rune sets itself (see
// gshader.SetByRune) is an error, as is a name Kage could not declare as
// a uniform. It returns nil when c has no such table, and reports errors
// under errKey, or under "uniforms" when errKey is empty.
func GetUniforms(c config.Config, errKey string) (map[string]string, error) {
	prefix := "uniforms"
	if errKey != "" {
		prefix = errKey + "." + prefix
	}
	raw, err := c.GetMap("uniforms")
	if errors.Is(err, config.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", prefix, err)
	}
	var errs []error
	texts := make(map[string]string, len(raw))
	for _, name := range slices.Sorted(maps.Keys(raw)) {
		text, err := uniformText(name, raw[name])
		if err != nil {
			errs = append(errs, fmt.Errorf("%s.%s: %w", prefix, name, err))
			continue
		}
		texts[name] = text
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return texts, nil
}

// uniformText returns the text of the value raw of the uniform name.
func uniformText(name string, raw any) (string, error) {
	switch {
	case !token.IsIdentifier(name) || !token.IsExported(name):
		return "", errors.New("expected the name of a uniform, which starts with a capital letter")
	case gshader.SetByRune(name):
		return "", errors.New("is set by Rune")
	}
	number := func(v any) (string, bool) {
		f, err := config.MapConfig(map[string]any{"v": v}).GetFloat("v")
		if _, isString := v.(string); err != nil || isString {
			return "", false
		}
		return strconv.FormatFloat(f, 'g', -1, 32), true
	}
	switch v := raw.(type) {
	case string:
		if v != "default" && term.GetColor(v) == term.ColorDefault {
			return "", fmt.Errorf("unknown colour %q", v)
		}
		return v, nil
	case []any:
		texts := make([]string, len(v))
		for i, elem := range v {
			text, ok := number(elem)
			if !ok {
				return "", fmt.Errorf("expected a list of numbers, got a %T", elem)
			}
			texts[i] = text
		}
		return strings.Join(texts, ","), nil
	}
	if text, ok := number(raw); ok {
		return text, nil
	}
	return "", fmt.Errorf("expected a number, a list of numbers or a colour, got a %T", raw)
}

// GetKey is a helper which extracts and parses a term.KeyComb as a string
// from a Config.
func GetKey(c config.Config, key string) (term.KeyComb, error) {
	s, err := c.GetString(key)
	if err != nil {
		return term.KeyComb{}, err
	}
	return term.ParseKey(s)
}

// FocusOverlay returns c with the table at key deep-merged over it and key
// itself left out, so that a section's parser reads its focused style from
// it: what the table leaves out is inherited from c, and a value it sets,
// even "", replaces c's. Tables merge key by key, while any other value,
// a list included, replaces c's whole. Every shader of the result, those
// inherited included, is told imageuri.StateFocused (see WithState). When
// c has no table at key, it returns c with its shaders told so, unless it
// names none, for which it returns config.ErrNotFound: a section whose
// shaders draw the focus needs no table. c is left unchanged.
func FocusOverlay(c config.Config, key string) (config.Config, error) {
	focus, err := c.GetMap(key)
	if errors.Is(err, config.ErrNotFound) {
		if focused, named := WithState(c, imageuri.StateFocused); named {
			return focused, nil
		}
	}
	if err != nil {
		return nil, err
	}
	merged := make(map[string]any)
	c.Iterate(func(k string, v any) {
		if k != key {
			merged[k] = v
		}
	})
	focused, _ := WithState(config.MapConfig(mergeOver(merged, focus)), imageuri.StateFocused)
	return focused, nil
}

// WithState returns c with state told to every shader it names: each
// string in it, at any depth, that is a valid image URI naming a shader
// becomes what state.Apply returns for it. It reports whether c names
// any. c is left unchanged.
func WithState(c config.Config, state imageuri.State) (config.Config, bool) {
	named := false
	var with func(v any) any
	with = func(v any) any {
		switch v := v.(type) {
		case string:
			if imageuri.IsShaderURI(v) && imageuri.ValidateURI(v) == nil {
				named = true
				return state.Apply(v)
			}
		case map[string]any:
			out := make(map[string]any, len(v))
			for k, elem := range v {
				out[k] = with(elem)
			}
			return out
		case []any:
			out := make([]any, len(v))
			for i, elem := range v {
				out[i] = with(elem)
			}
			return out
		}
		return v
	}
	out := make(map[string]any)
	c.Iterate(func(k string, v any) { out[k] = with(v) })
	return config.MapConfig(out), named
}

// mergeOver merges src over dst, which it modifies, copying every table of
// dst it merges into so that the tables dst shares stay unchanged.
func mergeOver(dst, src map[string]any) map[string]any {
	for k, v := range src {
		vmap, ok := v.(map[string]any)
		prev, prevOK := dst[k].(map[string]any)
		if !ok || !prevOK {
			dst[k] = v
			continue
		}
		cp := make(map[string]any, len(prev))
		maps.Copy(cp, prev)
		dst[k] = mergeOver(cp, vmap)
	}
	return dst
}
