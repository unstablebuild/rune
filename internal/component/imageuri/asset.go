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
	"image"
	"net/url"
	"path"
	"strings"

	"unstable.build/rune/internal/component/gshader"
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
// query and fragment. It reports false for a URI that does not parse.
func IsShaderURI(uri string) bool {
	u, err := url.Parse(uri)
	return err == nil && isShaderPath(u.Path)
}

func isShaderPath(p string) bool {
	return strings.EqualFold(path.Ext(p), shaderExt)
}

// decodeAsset returns the asset that data, read from u, encodes: the
// program of a Kage shader, checked as far as it can be without a GPU,
// when u's path names one, and a picture otherwise.
func decodeAsset(u *url.URL, data []byte) (Asset, error) {
	if isShaderPath(u.Path) {
		p, err := gshader.NewProgram(path.Base(u.Path), data)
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
