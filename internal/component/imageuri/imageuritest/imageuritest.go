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

// Package imageuritest provides a real 194x179 picture, encoded in every
// format imageuri decodes, for tests that display images, and two
// translucent overlays for tests that draw images over a status bar. It
// also makes caches that hold images already, for tests that draw them.
//
// SampleWebP is lossless, so it decodes to the same pixels as SamplePNG.
// SampleJPEG and SampleGIF are lossy and quantized respectively, so they
// render slightly differently.
package imageuritest

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"image"
	"testing"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"unstable.build/rune/internal/component/imageuri"
)

// heldTTL keeps the assets NewCache and NewAssetCache hold from ever
// being read again.
const heldTTL = 1000 * time.Hour

// NewCache returns a cache over in-memory storage that holds images by
// URI, so that the components it makes for them draw them from their
// first frame without reading anything.
func NewCache(images map[string]image.Image) *imageuri.Cache {
	assets := make(map[string]imageuri.Asset, len(images))
	for uri, img := range images {
		assets[uri] = imageuri.Asset{Image: img}
	}
	return NewAssetCache(assets)
}

// NewAssetCache returns a cache over in-memory storage that holds assets,
// pictures or shader programs, by URI, as NewCache holds images.
func NewAssetCache(assets map[string]imageuri.Asset) *imageuri.Cache {
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	Install(c, assets)
	return c
}

// Install makes c hold assets by URI, in place of what it held for those
// URIs, as if a reload had read them.
func Install(c *imageuri.Cache, assets map[string]imageuri.Asset) {
	r := imageuri.Refreshed{Images: assets}
	for uri := range assets {
		r.Specs = append(r.Specs, imageuri.Spec{URI: uri, TTL: heldTTL})
	}
	c.Install(r)
}

// Cache stores data in storage as the encoded image at uri, so that
// imageuri.New serves it from storage without fetching uri.
func Cache(t testing.TB, storage storageapi.Service, uri string, data []byte) {
	t.Helper()
	// Mirrors imageuri's cache record, which imageuri's tests check.
	doc := struct {
		URI       string
		Data      []byte
		FetchedAt time.Time
		ExpiresAt time.Time
	}{URI: uri, Data: data, FetchedAt: time.Now(), ExpiresAt: time.Now().Add(1000 * time.Hour)}
	sum := sha256.Sum256([]byte(uri))
	if err := storage.Set(context.Background(), hex.EncodeToString(sum[:]), doc); err != nil {
		t.Fatalf("cache %s: %v", uri, err)
	}
}

// SamplePNG is the sample picture as a PNG.
//
//go:embed testdata/sample.png
var SamplePNG []byte

// SampleJPEG is the sample picture as a JPEG.
//
//go:embed testdata/sample.jpg
var SampleJPEG []byte

// SampleGIF is the sample picture as a GIF.
//
//go:embed testdata/sample.gif
var SampleGIF []byte

// SampleWebP is the sample picture as a lossless WebP.
//
//go:embed testdata/sample.webp
var SampleWebP []byte

// StatusBarLeftPNG is a 543x181 HUD overlay to draw over the left end of
// a status bar: an emblem in its left quarter trailing a thin band to
// its right edge. Most of its pixels are fully transparent and nearly
// all of the rest translucent.
//
//go:embed testdata/statusbar_left.png
var StatusBarLeftPNG []byte

// StatusBarRightPNG is a 543x181 HUD overlay to draw over the right end
// of a status bar, shaped like StatusBarLeftPNG.
//
//go:embed testdata/statusbar_right.png
var StatusBarRightPNG []byte
