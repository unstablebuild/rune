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

package imageuri_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/component/comptest"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/internal/component/asciiart"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/imageuri/imageuritest"
)

// Images of distinct sizes, so that a test tells them apart by Size.
var (
	wide = image.Pt(2, 1)
	tall = image.Pt(1, 2)
)

// cacheServer serves the PNG set for each path, counting requests. While
// gate is set, the requests that arrive wait until it is closed, and
// serve what was set when they arrived.
type cacheServer struct {
	*httptest.Server
	requests atomic.Int32
	arrived  chan struct{}

	mu     sync.Mutex
	bodies map[string][]byte
	gate   chan struct{}
}

func newCacheServer(t *testing.T) *cacheServer {
	s := &cacheServer{arrived: make(chan struct{}, 16), bodies: make(map[string][]byte)}
	s.Server = httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			s.requests.Add(1)
			s.mu.Lock()
			body, gate := s.bodies[r.URL.Path], s.gate
			s.mu.Unlock()
			select {
			case s.arrived <- struct{}{}:
			default:
			}
			if gate != nil {
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
			}
			if body == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
		}))
	t.Cleanup(s.Close)
	return s
}

func (s *cacheServer) serve(t *testing.T, path string, size image.Point) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies[path] = pngOf(t, size)
	return s.URL + path
}

// hold makes the requests that arrive from now on wait, until the
// returned func or the end of the test releases them.
func (s *cacheServer) hold(t *testing.T) (release func()) {
	gate := make(chan struct{})
	release = sync.OnceFunc(func() { close(gate) })
	// Registered after the server's Close, so it runs first.
	t.Cleanup(release)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate = gate
	return release
}

// unhold lets the requests that arrive from now on through at once.
func (s *cacheServer) unhold() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate = nil
}

func pngOf(t *testing.T, size image.Point) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rectangle{Max: size})))
	return buf.Bytes()
}

func newCacheComponent(
	t *testing.T, c *imageuri.Cache, uri string, ttl time.Duration, irq term.Interrupter,
) *imageuri.Component {
	t.Helper()
	comp, err := c.New(uri, ttl, irq, imageuri.Style{HideLoading: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = comp.Close() })
	return comp
}

// heldSize returns the size of the image a component made now for uri
// draws from its first frame: zero when the cache holds none.
func heldSize(t *testing.T, c *imageuri.Cache, uri string, ttl time.Duration) image.Point {
	t.Helper()
	comp := newCacheComponent(t, c, uri, ttl, nil)
	if comp.Loaded().IsZero() {
		return image.Point{}
	}
	return comp.Loaded().Image.Bounds().Size()
}

func awaitSize(t *testing.T, comp *imageuri.Component) image.Point {
	t.Helper()
	var size image.Point
	require.Eventually(t, func() bool {
		var settled bool
		size, settled = comp.Size()
		return settled
	}, testTimeout, time.Millisecond)
	return size
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

func TestCacheDrawsHeldImagesOnTheirFirstFrame(t *testing.T) {
	sample, err := png.Decode(bytes.NewReader(imageuritest.SamplePNG))
	require.NoError(t, err)
	srv := newCacheServer(t)
	srv.mu.Lock()
	srv.bodies["/sample.png"] = imageuritest.SamplePNG
	srv.mu.Unlock()
	remote := srv.URL + "/sample.png"

	tests := []struct {
		name  string
		uri   string
		cache func(t *testing.T) *imageuri.Cache
		// wantScreen is empty to skip comparing what is drawn.
		wantScreen   string
		wantRequests int32
	}{
		{
			name: "installed",
			uri:  "https://example.invalid/sample.png",
			cache: func(*testing.T) *imageuri.Cache {
				return imageuritest.NewCache(map[string]image.Image{
					"https://example.invalid/sample.png": sample,
				})
			},
			wantScreen: samplePNG40x10,
		},
		{
			name: "prefetched",
			uri:  remote,
			cache: func(t *testing.T) *imageuri.Cache {
				c := imageuri.NewCache(storagestub.NewInMemoryService())
				c.Prefetch(t.Context(), []imageuri.Spec{{URI: remote, TTL: time.Hour}})
				return c
			},
			wantScreen:   samplePNG40x10,
			wantRequests: 1,
		},
		{
			name: "bundled",
			uri:  "builtin://quickmenu/idle/agent.png",
			cache: func(t *testing.T) *imageuri.Cache {
				c := imageuri.NewCache(storagestub.NewInMemoryService())
				c.Prefetch(t.Context(), []imageuri.Spec{{URI: "builtin://quickmenu/idle/agent.png"}})
				return c
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := srv.requests.Load()
			c := tt.cache(t)
			irq := make(interrupts, 1)
			comp, err := c.New(tt.uri, time.Hour, irq, viewerStyle)
			require.NoError(t, err)
			defer comp.Close() //nolint:errcheck

			size, settled := comp.Size()
			assert.True(t, settled)
			assert.NotEqual(t, image.Point{}, size)
			if tt.wantScreen != "" {
				w := asciiart.NewStringWriter(40, 10, asciiart.DefaultConfig())
				comptest.TestComponent(t, comp, w, []comptest.TestCase{
					{Action: func() { comp.Resize(40, 10) }, Expected: tt.wantScreen},
				})
			}
			assert.Empty(t, irq, "nothing loads, so nothing interrupts")
			assert.Equal(t, tt.wantRequests, srv.requests.Load()-before)
		})
	}
}

func TestCacheRendersHeldShadersOnTheirFirstFrame(t *testing.T) {
	src := []byte(kage(""))
	path := filepath.Join(t.TempDir(), "glow.kage")
	require.NoError(t, os.WriteFile(path, src, 0o600))
	uri := fileURI(path)
	specs := []imageuri.Spec{{URI: uri, TTL: time.Hour}}
	tests := []struct {
		name  string
		cache func(t *testing.T) *imageuri.Cache
	}{
		{
			name: "installed",
			cache: func(*testing.T) *imageuri.Cache {
				return imageuritest.NewAssetCache(map[string]imageuri.Asset{
					uri: {Program: gshader.MustProgram("glow.kage", src)},
				})
			},
		},
		{
			name: "prefetched",
			cache: func(t *testing.T) *imageuri.Cache {
				c := imageuri.NewCache(storagestub.NewInMemoryService())
				c.Prefetch(t.Context(), specs)
				return c
			},
		},
		{
			name: "refreshed",
			cache: func(t *testing.T) *imageuri.Cache {
				c := imageuri.NewCache(storagestub.NewInMemoryService())
				c.Install(c.Refresh(t.Context(), specs, nil))
				return c
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.cache(t)
			irq := make(interrupts, 1)
			comp, err := c.New(uri, time.Hour, irq, shaderStyle)
			require.NoError(t, err)
			defer comp.Close() //nolint:errcheck

			loaded := comp.Loaded()
			require.NotNil(t, loaded.Program)
			assert.Equal(t, src, loaded.Program.Source())
			_, settled := comp.Size()
			assert.True(t, settled)

			dev := &gshadertest.Device{}
			w := &gshadertest.Writer{Ctx: dev.Context(t.Context())}
			comp.Resize(4, 2)
			comp.Draw(w)
			assert.Len(t, dev.Calls, 1, "the shader renders on its first frame")
			assert.Len(t, w.Images, 1)
			assert.Empty(t, irq, "nothing loads, so nothing interrupts")
		})
	}
}

func TestCacheSharesOneLoad(t *testing.T) {
	srv := newCacheServer(t)
	uri := srv.serve(t, "/img.png", wide)
	release := srv.hold(t)
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	specs := []imageuri.Spec{{URI: uri, TTL: time.Hour}}

	var prefetches sync.WaitGroup
	for range 2 {
		prefetches.Go(func() { c.Prefetch(context.Background(), specs) })
	}
	irq := make(interrupts, 1)
	a := newCacheComponent(t, c, uri, time.Hour, irq)
	b := newCacheComponent(t, c, uri, time.Hour, make(interrupts, 1))
	assert.True(t, a.Loaded().IsZero(), "the image is still loading")
	a.Start()
	b.Start()
	receive(t, srv.arrived, "the request")
	require.NoError(t, b.Close())

	release()
	prefetches.Wait()
	receive(t, irq, "the image to land")
	assert.Equal(t, wide, awaitSize(t, a), "closing b leaves the load to the others")
	_, settled := b.Size()
	assert.False(t, settled, "b was closed before the load landed")
	assert.Equal(t, int32(1), srv.requests.Load())
	assert.Equal(t, wide, heldSize(t, c, uri, time.Hour))
}

func TestCachePrefetchReturnsWhenItsContextEnds(t *testing.T) {
	srv := newCacheServer(t)
	uri := srv.serve(t, "/img.png", wide)
	release := srv.hold(t)
	c := imageuri.NewCache(storagestub.NewInMemoryService())

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	c.Prefetch(ctx, []imageuri.Spec{{URI: uri, TTL: time.Hour}})
	assert.Error(t, ctx.Err())

	comp := newCacheComponent(t, c, uri, time.Hour, nil)
	assert.True(t, comp.Loaded().IsZero(), "the load is still in flight")
	comp.Start()
	release()
	assert.Equal(t, wide, awaitSize(t, comp))
	assert.Equal(t, int32(1), srv.requests.Load(), "the component joined the prefetch's load")
}

func TestCacheForgetsFailedLoads(t *testing.T) {
	srv := newCacheServer(t)
	uri := srv.URL + "/img.png"
	c := imageuri.NewCache(storagestub.NewInMemoryService())

	c.Prefetch(t.Context(), []imageuri.Spec{{URI: uri, TTL: time.Hour}})
	assert.Equal(t, image.Point{}, heldSize(t, c, uri, time.Hour))

	srv.serve(t, "/img.png", wide)
	comp := newCacheComponent(t, c, uri, time.Hour, nil)
	comp.Start()
	assert.Equal(t, wide, awaitSize(t, comp))
	assert.Equal(t, int32(2), srv.requests.Load())
}

func TestCacheReadsExpiredImagesAgain(t *testing.T) {
	srv := newCacheServer(t)
	uri := srv.serve(t, "/img.png", wide)
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	c.Prefetch(t.Context(), []imageuri.Spec{{URI: uri}})

	srv.serve(t, "/img.png", tall)
	assert.Equal(t, wide, heldSize(t, c, uri, 0), "an expired image still draws at once")
	assert.Eventually(t, func() bool {
		return heldSize(t, c, uri, 0) == tall
	}, testTimeout, time.Millisecond)
}

func TestCacheRefreshAndInstall(t *testing.T) {
	dir := t.TempDir()
	kept := filepath.Join(dir, "kept.png")
	gone := filepath.Join(dir, "gone.png")
	for _, path := range []string{kept, gone} {
		require.NoError(t, os.WriteFile(path, pngOf(t, wide), 0o600))
	}
	keptURI, goneURI := fileURI(kept), fileURI(gone)
	specs := []imageuri.Spec{{URI: keptURI, TTL: time.Hour}, {URI: goneURI, TTL: time.Hour}}
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	c.Prefetch(t.Context(), specs)

	require.NoError(t, os.WriteFile(kept, pngOf(t, tall), 0o600))
	require.NoError(t, os.Remove(gone))
	var reads [][2]int
	r := c.Refresh(t.Context(), specs, func(read, total int) {
		reads = append(reads, [2]int{read, total})
	})
	assert.Equal(t, [][2]int{{0, 2}, {1, 2}, {2, 2}}, reads)
	assert.Equal(t, specs, r.Specs)
	require.Contains(t, r.Images, keptURI)
	assert.Equal(t, tall, r.Images[keptURI].Image.Bounds().Size())
	assert.NotContains(t, r.Images, goneURI)
	assert.Equal(t, wide, heldSize(t, c, keptURI, time.Hour), "Refresh leaves the cache as it is")
	assert.Equal(t, wide, heldSize(t, c, goneURI, time.Hour), "Refresh leaves the cache as it is")

	c.Install(r)
	assert.Equal(t, tall, heldSize(t, c, keptURI, time.Hour))
	assert.Equal(t, image.Point{}, heldSize(t, c, goneURI, time.Hour))
}

func TestCacheRefreshReadsShadersOverwrittenInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "open.kage")
	uri := fileURI(path)
	specs := []imageuri.Spec{{URI: uri, TTL: time.Hour}}
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	write := func(src string) []byte {
		require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
		return []byte(src)
	}
	source := func() []byte {
		t.Helper()
		program := newCacheComponent(t, c, uri, time.Hour, nil).Loaded().Program
		require.NotNil(t, program)
		return program.Source()
	}

	still := write(kage(""))
	c.Prefetch(t.Context(), specs)
	assert.Equal(t, still, source())
	animated := write(kage("var Progress float"))
	c.Install(c.Refresh(t.Context(), specs, nil))
	assert.Equal(t, animated, source(), "a shader overwritten in place")

	write("package main\n")
	r := c.Refresh(t.Context(), specs, nil)
	assert.Empty(t, r.Images, "a shader that does not compile")
	c.Install(r)
	assert.True(t, newCacheComponent(t, c, uri, time.Hour, nil).Loaded().IsZero(),
		"nor is it held")
}

func TestCacheSharesOneFileAcrossFragments(t *testing.T) {
	srv := newCacheServer(t)
	srv.mu.Lock()
	srv.bodies["/t.kage"] = []byte(kage("var Glow float"))
	srv.mu.Unlock()
	uri := srv.URL + "/t.kage"
	specs := []imageuri.Spec{
		{URI: uri + "#Glow=1", TTL: time.Hour},
		{URI: uri + "#Hovered=1", TTL: time.Hour},
	}
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	program := func(uri string) *gshader.Program {
		t.Helper()
		comp := newCacheComponent(t, c, uri, time.Hour, nil)
		require.NoError(t, comp.Err())
		return comp.Loaded().Program
	}

	c.Prefetch(t.Context(), specs)
	assert.Equal(t, int32(1), srv.requests.Load(), "the file is read once")
	prefetched := program(uri + "#Glow=2")
	require.NotNil(t, prefetched, "a URI that was not prefetched draws at once")
	assert.Same(t, prefetched, program(uri))

	var reads [][2]int
	r := c.Refresh(t.Context(), specs, func(read, total int) {
		reads = append(reads, [2]int{read, total})
	})
	assert.Equal(t, [][2]int{{0, 1}, {1, 1}}, reads, "and read again once")
	assert.Equal(t, int32(2), srv.requests.Load())
	require.Len(t, r.Images, 2)
	assert.Same(t, r.Images[specs[0].URI].Program, r.Images[specs[1].URI].Program)
	c.Install(r)
	assert.Same(t, r.Images[specs[0].URI].Program, program(uri+"#Glow=3"))
}

func TestCacheInstallWinsOverLoadsInFlight(t *testing.T) {
	srv := newCacheServer(t)
	uri := srv.serve(t, "/img.png", wide)
	release := srv.hold(t)
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	stale := newCacheComponent(t, c, uri, time.Hour, nil)
	stale.Start()
	receive(t, srv.arrived, "the request")

	srv.unhold()
	srv.serve(t, "/img.png", tall)
	c.Install(c.Refresh(t.Context(), []imageuri.Spec{{URI: uri, TTL: time.Hour}}, nil))
	release()
	assert.Equal(t, wide, awaitSize(t, stale), "the load in flight still lands for its components")
	assert.Equal(t, tall, heldSize(t, c, uri, time.Hour))
}

// refreshLate refreshes specs in c with reads that the server holds past
// Refresh's context, installs what it read, and returns what releases
// the reads.
func refreshLate(t *testing.T, srv *cacheServer, c *imageuri.Cache, specs []imageuri.Spec) (release func()) {
	t.Helper()
	release = srv.hold(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	var reads [][2]int
	r := c.Refresh(ctx, specs, func(read, total int) {
		reads = append(reads, [2]int{read, total})
	})
	assert.Equal(t, [][2]int{{0, len(specs)}}, reads, "Refresh returns once its context ends")
	assert.Empty(t, r.Images)
	c.Install(r)
	return release
}

func TestCacheInstallKeepsHeldImagesUntilLateReadsLand(t *testing.T) {
	tests := []struct {
		name string
		// gone serves nothing for the late read, which then fails.
		gone bool
		want image.Point
	}{
		{name: "the read lands", want: tall},
		{name: "the read fails", gone: true, want: wide},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newCacheServer(t)
			uri := srv.serve(t, "/img.png", wide)
			specs := []imageuri.Spec{{URI: uri, TTL: time.Hour}}
			c := imageuri.NewCache(storagestub.NewInMemoryService())
			c.Prefetch(t.Context(), specs)
			if tt.gone {
				srv.mu.Lock()
				delete(srv.bodies, "/img.png")
				srv.mu.Unlock()
			} else {
				srv.serve(t, "/img.png", tall)
			}

			release := refreshLate(t, srv, c, specs)
			irq := make(interrupts, 1)
			comp := newCacheComponent(t, c, uri, time.Hour, irq)
			require.False(t, comp.Loaded().IsZero(), "the held image draws from the first frame")
			assert.Equal(t, wide, comp.Loaded().Image.Bounds().Size())

			release()
			if tt.gone {
				require.Eventually(t, func() bool {
					return heldSize(t, c, uri, time.Hour) == image.Point{}
				}, testTimeout, time.Millisecond, "a failed read is forgotten, so the next use reads again")
				assert.Empty(t, irq, "nothing changes on screen")
			} else {
				receive(t, irq, "the read to land")
				assert.Equal(t, tall, heldSize(t, c, uri, time.Hour))
			}
			assert.Equal(t, tt.want, comp.Loaded().Image.Bounds().Size())
			assert.Equal(t, int32(2), srv.requests.Load())
		})
	}
}

func TestCacheComponentsJoinLateReads(t *testing.T) {
	srv := newCacheServer(t)
	uri := srv.serve(t, "/img.png", wide)
	c := imageuri.NewCache(storagestub.NewInMemoryService())

	release := refreshLate(t, srv, c, []imageuri.Spec{{URI: uri, TTL: time.Hour}})
	comp := newCacheComponent(t, c, uri, time.Hour, nil)
	assert.True(t, comp.Loaded().IsZero(), "nothing was held before")
	comp.Start()
	release()
	assert.Equal(t, wide, awaitSize(t, comp))
	assert.Equal(t, int32(1), srv.requests.Load(), "the component joined the late read")
}

func TestCacheSwapsLateShadersIntoTheirComponents(t *testing.T) {
	srv := newCacheServer(t)
	set := func(src string) []byte {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		srv.bodies["/t.kage"] = []byte(src)
		return []byte(src)
	}
	still := set(kage(""))
	uri := srv.URL + "/t.kage"
	specs := []imageuri.Spec{{URI: uri, TTL: time.Hour}}
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	c.Prefetch(t.Context(), specs)
	glowing := set(kage("var Glow float"))

	release := refreshLate(t, srv, c, specs)
	irq := make(interrupts, 1)
	comp, err := c.New(uri+"#Glow=1", time.Hour, irq, shaderStyle)
	require.NoError(t, err)
	defer comp.Close() //nolint:errcheck
	dev := &gshadertest.Device{}
	w := &gshadertest.Writer{Ctx: dev.Context(t.Context())}
	ran := func() []byte {
		t.Helper()
		require.NotEmpty(t, dev.Calls)
		run, ok := dev.Calls[len(dev.Calls)-1].Node.(gshader.RunNode)
		require.True(t, ok)
		return run.Program.Source()
	}
	comp.Resize(4, 2)
	comp.Draw(w)
	assert.Equal(t, still, ran(), "the held shader renders on the first frame")

	release()
	receive(t, irq, "the shader to land")
	comp.Draw(w)
	assert.Equal(t, glowing, ran(), "the shader that landed renders in its place")
	assert.Equal(t, []float32{1}, gshadertest.Uniform(t, dev.Calls[len(dev.Calls)-1].Node, "Glow"),
		"with the uniforms of the fragment")
}

func TestCacheNew(t *testing.T) {
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	tests := []struct {
		name    string
		uri     string
		ttl     time.Duration
		wantErr string
	}{
		{name: "file", uri: "file:///tmp/a.png", ttl: time.Hour},
		{name: "bundled sprite", uri: "builtin://quickmenu/idle/agent.png"},
		{name: "negative ttl", uri: "file:///tmp/a.png", ttl: -time.Second, wantErr: "negative ttl"},
		{name: "unsupported scheme", uri: "ftp://example.com/a.png", wantErr: `unsupported scheme "ftp"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp, err := c.New(tt.uri, tt.ttl, nil, viewerStyle)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Nil(t, comp)
				return
			}
			require.NoError(t, err)
			require.NoError(t, comp.Close())
		})
	}
}

func TestCacheKeysByExpandedURI(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("RUNE_DATADIR", dataDir)
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "img.png"), pngOf(t, wide), 0o600))
	c := imageuri.NewCache(storagestub.NewInMemoryService())
	c.Prefetch(t.Context(), []imageuri.Spec{{URI: "file://$RUNE_DATADIR/img.png", TTL: time.Hour}})

	uris := []string{"file://${RUNE_DATADIR}/img.png", fileURI(filepath.Join(dataDir, "img.png"))}
	for _, uri := range uris {
		assert.Equal(t, wide, heldSize(t, c, uri, time.Hour), uri)
	}
}
