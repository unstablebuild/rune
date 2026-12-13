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

package imageuri

import (
	"crypto/sha256"
	"fmt"
	"image"
	"net/url"
	"path"
	"runtime"
	"strings"
	"sync"
	"weak"

	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/ide/hostenv"
)

// shaderExt is the extension of the path of a URI that names a Kage
// shader, in any case.
const shaderExt = ".kage"

// Asset is what an image URI names: a raster picture, or the program of a
// Kage shader for a URI that IsShaderURI reports. At most one of its
// fields is set, and the zero Asset names nothing.
type Asset struct {
	Image   image.Image
	Program *gshader.Program
}

// IsZero reports whether a names nothing.
func (a Asset) IsZero() bool { return a.Image == nil && a.Program == nil }

// IsShaderURI reports whether uri names a Kage shader rather than a
// picture: whether its path ends in .kage, in any case, whatever its
// query and fragment, and whether or not $RUNE_DATADIR is expanded in
// it. It reports false for a URI that does not parse.
func IsShaderURI(uri string) bool {
	// A placeholder stands for the data directory, which only needs to
	// make the URI parse.
	u, err := url.Parse(hostenv.ExpandDataDir(uri, "/datadir"))
	return err == nil && isShaderPath(u.Path)
}

func isShaderPath(p string) bool {
	return strings.EqualFold(path.Ext(p), shaderExt)
}

// Resource returns uri without its fragment, which is what Rune fetches
// and caches for it: URIs that differ only in the uniforms their
// fragment sets name one file.
func Resource(uri string) string {
	res, _, _ := strings.Cut(uri, "#")
	return res
}

// WithUniforms returns the shader URI uri with values, the texts of
// uniforms by name as gshader.ParseUniform reads them, in its fragment
// in place of those the fragment sets already. A shader image takes the
// uniforms its fragment sets, other than those gshader.SetByRune
// reports, as name=text pairs separated by &, with & and # in a text
// written %26 and %23. uri is returned unchanged when it does not name
// a shader or its fragment does not parse.
func WithUniforms(uri string, values map[string]string) string {
	return editUniforms(uri, func(v url.Values) {
		for name, text := range values {
			v.Set(name, text)
		}
	})
}

// State is a set of states of what a shader image is drawn for, each
// told to the shader by a built-in uniform.
type State uint8

const (
	// StateFocused is gshader.UniformFocused.
	StateFocused State = 1 << iota
	// StateSelected is gshader.UniformSelected.
	StateSelected
	// StateHovered is gshader.UniformHovered.
	StateHovered
	// StatePressed is gshader.UniformPressed.
	StatePressed
)

var stateUniforms = [...]string{
	gshader.UniformFocused, gshader.UniformSelected, gshader.UniformHovered, gshader.UniformPressed,
}

// Apply returns the shader URI uri with the uniform of each state in s
// set to 1 in its fragment, unless the fragment sets it already, so that
// a theme can still set it. uri is returned unchanged as WithUniforms
// returns it.
func (s State) Apply(uri string) string {
	if s == 0 {
		return uri
	}
	return editUniforms(uri, func(v url.Values) {
		for i, name := range stateUniforms {
			if s&(1<<i) != 0 && !v.Has(name) {
				v.Set(name, "1")
			}
		}
	})
}

// editUniforms returns the shader URI uri with its fragment, parsed as
// uniforms, edited by edit and written back sorted by name, so that
// equal uniforms make equal URIs.
func editUniforms(uri string, edit func(url.Values)) string {
	res, fragment, _ := strings.Cut(uri, "#")
	if !IsShaderURI(res) {
		return uri
	}
	v, err := url.ParseQuery(fragment)
	if err != nil {
		return uri
	}
	edit(v)
	if len(v) == 0 {
		return res
	}
	return res + "#" + v.Encode()
}

// fragmentUniforms returns the uniforms that fragment, the escaped
// fragment of the URI of p, sets among those p declares, ignoring the
// others.
func fragmentUniforms(p *gshader.Program, fragment string) (gshader.Uniforms, error) {
	if fragment == "" {
		return nil, nil
	}
	values, err := url.ParseQuery(fragment)
	if err != nil {
		return nil, fmt.Errorf("uniforms of the fragment: %w", err)
	}
	var out gshader.Uniforms
	declared := p.Uniforms()
	for name, texts := range values {
		if gshader.SetByRune(name) {
			return nil, fmt.Errorf("uniform %s is set by Rune", name)
		}
		typ, ok := declared[name]
		if !ok {
			continue
		}
		v, err := gshader.ParseUniform(typ, texts[len(texts)-1])
		if err != nil {
			return nil, fmt.Errorf("uniform %s: %w", name, err)
		}
		if out == nil {
			out = make(gshader.Uniforms, len(values))
		}
		out[name] = v
	}
	return out, nil
}

// programs holds every program decoded from a source that is still in
// use, so that the URIs of one file, which differ only in the uniforms
// their fragments set, share a program that the GPU compiles once.
var programs = struct {
	sync.Mutex
	m map[programKey]weak.Pointer[gshader.Program]
}{m: make(map[programKey]weak.Pointer[gshader.Program])}

type programKey struct {
	name string
	sum  [sha256.Size]byte
}

// sharedProgram returns the program of src named name, the one that is
// already in use when there is one.
func sharedProgram(name string, src []byte) (*gshader.Program, error) {
	key := programKey{name: name, sum: sha256.Sum256(src)}
	programs.Lock()
	p := programs.m[key].Value()
	programs.Unlock()
	if p != nil {
		return p, nil
	}
	p, err := gshader.NewProgram(name, src)
	if err != nil {
		return nil, err
	}
	programs.Lock()
	defer programs.Unlock()
	if shared := programs.m[key].Value(); shared != nil {
		return shared, nil
	}
	wp := weak.Make(p)
	programs.m[key] = wp
	runtime.AddCleanup(p, func(key programKey) {
		programs.Lock()
		defer programs.Unlock()
		if programs.m[key] == wp {
			delete(programs.m, key)
		}
	}, key)
	return p, nil
}

// decodeAsset returns the asset that data, read from u, encodes: the
// program of a Kage shader, checked as far as it can be without a GPU,
// when u's path names one, and a picture otherwise.
func decodeAsset(u *url.URL, data []byte) (Asset, error) {
	if isShaderPath(u.Path) {
		p, err := sharedProgram(path.Base(u.Path), data)
		if err != nil {
			return Asset{}, err
		}
		return Asset{Program: p}, nil
	}
	img, err := decode(data)
	if err != nil {
		return Asset{}, err
	}
	return Asset{Image: img}, nil
}
