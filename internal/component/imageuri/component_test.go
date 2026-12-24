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
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/component/comptest"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"go.uber.org/goleak"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/asciiart"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/gshadertest"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/imageuri/imageuritest"
)

// The sample picture contained in a 40x10 area. WebP is lossless, so it
// renders exactly like PNG.
const (
	samplePNG40x10 = `
        @@@@@@@@@@@@@@@@@@@@@@@@        
        @@@@#bbb##ccc#7cc;#@@@@@        
        @@@@@cb$@ccc#@;;;#@@@@@@        
        @@@@#cccb#;;;$#;;;@@@@@@        
        @@@@#cc;#;;;;#::::@@@@@@        
        @@@@@1;;;@3:::@::#@@@@@@        
        @@@@#;;:##:::#3+++#@@@@@        
        @@@@@@@@@@@@@@@@@@@@@@@@        
        @#6@#@@#+:#c@#@#@a=#=##@        
        @@@@@@@@@@@@@@@@@@@@@@@@        `
	sampleJPEG40x10 = `
        @@@@@@@@@@@@@@@@@@@@@@@@        
        @@@@#bbb#@ccc#8cc;#@@@@@        
        @@@@#ccW#ccc##;;c##@@@@@        
        @@@@#cccb#;;;$#;;:#@@@@@        
        @@@@W;c;#;;;;#;;::#@@@@@        
        @@@@#2;;;#3::;#+:##@@@@@        
        @@@@#;;:##:::#3+++#@@@@@        
        @@@@@@@@@@@@@@@@@@@@@@@@        
        @#6#####+:#;##@##b+#+##@        
        @@@@@@@@@@@@@@@@@@@@@@@@        `
	sampleGIF40x10 = `
        @@@@@@@@@@@@@@@@@@@@@@@@        
        @@@@#bbb@@ccc@7ccc@@@@@@        
        @@@@@cc$@ccc#@cc;@@@@@@@        
        @@@@@cccb@cc;$@;;;@@@@@@        
        @@@@@ccc@;;;;@::::@@@@@@        
        @@@@@2;;;@4:::@+:@@@@@@@        
        @@@@#;;:@@:::@3+++@@@@@@        
        @@@@@@@@@@@@@@@@@@@@@@@@        
        @@6@@@@@+:@;@#@@@a=@=@#@        
        @@@@@@@@@@@@@@@@@@@@@@@@        `
)

// samplePNG24x6 is the sample picture contained in a 24x6 area of a
// 40x10 writer.
const samplePNG24x6 = `
     @@@@@@@@@@@@@@                     
     @@@b#cc#;;#@@@                     
     @@@c;2;;:::@@@                     
     @@@;;#::#:0@@@                     
     @@@@@@@@@@@@@@                     
     #@@#@#####@##@                     
                                        
                                        
                                        
                                        `

// samplePNGFill40x10 is the sample picture stretched over a 40x10 area.
const samplePNGFill40x10 = `
@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@
@@@@@@@#bbbbbb@@cccccc##cccccc#@@@@@@@@@
@@@@@@@@#bbc$@@cccccb#@a;;;;;#@@@@@@@@@@
@@@@@@@#;ccccc#@c;;;;;$@#;;;;;@@@@@@@@@@
@@@@@@@#;cc;;#@b;;;;;1##:::::;@@@@@@@@@@
@@@@@@@@#;:;;;:@#3+::::@@#::+@@@@@@@@@@@
@@@@@@@#;;;::;@@::::::#@:+++++#@@@@@@@@@
@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@
@##@:#@##@@:##W+9##=@##=@@=@@=+###+#W#@@
@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@`

const problemArt32x16 = `
                                
                                
          ___                   
         /___/\_                
        _\   \/_/\__            
      __\       \/_/\           
      \   __    __ \ \          
     __\  \_\   \_\ \ \   __    
    /_/\\   __   __  \ \_/_/\   
    \_\/_\__\/\__\/\__\/_\_\/   
       \_\/_/\       /_\_\/     
          \_\/       \_\/       
                                
                                
Uh, Houston, we've had a problem
                                `

// samples are the fixture files every source serves, with the frame each
// one renders in a 40x10 area.
var samples = []struct {
	path, golden string
}{
	{"sample.png", samplePNG40x10},
	{"sample.jpg", sampleJPEG40x10},
	{"sample.gif", sampleGIF40x10},
	{"sample.webp", samplePNG40x10},
}

func TestComponentDraw(t *testing.T) {
	defer goleak.VerifyNone(t)

	type testCase struct {
		name string
		// source is "http" for the test server, "file" for a file URI or
		// "fs" for NewFromFileSystem over a local directory. All serve
		// the samples and page.html; http also serves pending.png, which
		// never responds.
		source, path  string
		width, height int
		// images reports whether the writer can draw images, which it
		// encodes as ASCII art.
		images bool
		// style defaults to viewerStyle.
		style *imageuri.Style
		// under is drawn beneath the component, as a parent overlaying
		// the component on its own content would.
		under string
		steps []step
		// wantFetches counts http requests and file system opens.
		wantFetches int32
	}
	tests := []testCase{
		{
			name:   "draws and fetches nothing until sized",
			source: "http", path: "sample.png",
			width: 7, height: 3,
			steps: []step{
				{expected: `
       
       
       `},
				{do: resize(7, 0), expected: `
       
       
       `},
				{do: resize(0, 3), expected: `
       
       
       `},
			},
			wantFetches: 0,
		},
		{
			name:   "draws and opens nothing until sized",
			source: "fs", path: "sample.png",
			width: 7, height: 3,
			steps: []step{
				{expected: `
       
       
       `},
				{do: resize(7, 0), expected: `
       
       
       `},
			},
			wantFetches: 0,
		},
		{
			name:   "animates centered while the request is in flight",
			source: "http", path: "pending.png",
			width: 7, height: 3,
			steps: []step{
				{do: resize(7, 3), expected: `
       
   ⠃   
       `},
				{do: awaitRequest, expected: `
       
   ⠅   
       `},
				{do: resize(5, 1), expected: `
  ⠆    
       
       `},
			},
			wantFetches: 1,
		},
		{
			name:   "animates over the content around the animation",
			source: "http", path: "pending.png",
			width: 7, height: 1,
			under: "abcdefg",
			steps: []step{
				{do: resize(7, 1), expected: `
abc⠃efg`},
				{do: awaitRequest, expected: `
abc⠅efg`},
			},
			wantFetches: 1,
		},
		{
			name:   "draws nothing while loading when HideLoading",
			source: "http", path: "pending.png",
			width: 7, height: 1,
			style: &imageuri.Style{HideLoading: true},
			under: "abcdefg",
			steps: []step{
				{do: resize(7, 1), expected: `
abcdefg`},
				{do: awaitRequest, expected: `
abcdefg`},
				{expected: `
abcdefg`},
			},
			wantFetches: 1,
		},
		{
			name:   "re-encodes the image when resized",
			source: "http", path: "sample.png",
			width: 40, height: 10, images: true,
			steps: []step{
				{do: seq(resize(40, 10), settle), expected: samplePNG40x10},
				{do: resize(24, 6), expected: samplePNG24x6},
				{do: resize(40, 10), expected: samplePNG40x10},
			},
			wantFetches: 1,
		},
		{
			name:   "draws the problem art when the writer cannot draw images",
			source: "http", path: "sample.png",
			width: 32, height: 16,
			steps: []step{
				{do: seq(resize(32, 16), settle), expected: problemArt32x16},
				{expected: problemArt32x16},
			},
			wantFetches: 1,
		},
		{
			name:   "draws the problem art when the file is missing",
			source: "file", path: "missing.png",
			width: 32, height: 16, images: true,
			steps: []step{
				{do: seq(resize(32, 16), settle), expected: problemArt32x16},
			},
		},
		{
			name:   "draws the problem art when the server responds with an error",
			source: "http", path: "missing.png",
			width: 32, height: 16, images: true,
			steps: []step{
				{do: seq(resize(32, 16), settle), expected: problemArt32x16},
				{expected: problemArt32x16},
			},
			wantFetches: 1,
		},
		{
			name:   "draws the problem art when the response is not an image",
			source: "http", path: "page.html",
			width: 32, height: 16, images: true,
			steps: []step{
				{do: seq(resize(32, 16), settle), expected: problemArt32x16},
			},
			wantFetches: 1,
		},
		{
			name:   "draws the problem art when the file system cannot open the file",
			source: "fs", path: "missing.png",
			width: 32, height: 16, images: true,
			steps: []step{
				{do: seq(resize(32, 16), settle), expected: problemArt32x16},
				{expected: problemArt32x16},
			},
			wantFetches: 1,
		},
		{
			name:   "draws the problem art when the opened file is not an image",
			source: "fs", path: "page.html",
			width: 32, height: 16, images: true,
			steps: []step{
				{do: seq(resize(32, 16), settle), expected: problemArt32x16},
			},
			wantFetches: 1,
		},
		{
			name:   "draws the caller's problem art",
			source: "http", path: "missing.png",
			width: 5, height: 3, images: true,
			style: &imageuri.Style{ProblemArt: "✗"},
			steps: []step{
				{do: seq(resize(5, 3), settle), expected: `
     
  ✗  
     `},
			},
			wantFetches: 1,
		},
		{
			name:   "draws the problem art over the content around it",
			source: "http", path: "missing.png",
			width: 5, height: 1, images: true,
			style: &imageuri.Style{ProblemArt: "✗"},
			under: "abcde",
			steps: []step{
				{do: seq(resize(5, 1), settle), expected: `
ab✗de`},
			},
			wantFetches: 1,
		},
		{
			name:   "draws nothing for an empty problem art",
			source: "fs", path: "missing.png",
			width: 5, height: 1,
			style: &imageuri.Style{},
			under: "abcde",
			steps: []step{
				{do: seq(resize(5, 1), settle), expected: `
abcde`},
			},
			wantFetches: 1,
		},
		{
			name:   "draws nothing for an empty problem art when the writer cannot draw images",
			source: "fs", path: "sample.png",
			width: 1, height: 1,
			style: &imageuri.Style{},
			under: "a",
			steps: []step{
				{do: seq(resize(1, 1), settle), expected: `
a`},
			},
			wantFetches: 1,
		},
		{
			name:   "stretches the image to fill its cells",
			source: "fs", path: "sample.png",
			width: 40, height: 10, images: true,
			style: &imageuri.Style{Fit: term.ImageFitFill},
			steps: []step{
				{do: seq(resize(40, 10), settle), expected: samplePNGFill40x10},
			},
			wantFetches: 1,
		},
	}
	for _, source := range []string{"http", "file", "fs"} {
		for _, s := range samples {
			var fetches int32
			if source != "file" {
				fetches = 1
			}
			tests = append(tests, testCase{
				name:   fmt.Sprintf("places %s from %s", s.path, source),
				source: source, path: s.path,
				width: 40, height: 10, images: true,
				steps: []step{
					{do: seq(resize(40, 10), settle), expected: s.golden},
					{expected: s.golden},
				},
				wantFetches: fetches,
			})
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			style := viewerStyle
			if tt.style != nil {
				style = *tt.style
			}
			f := newFixture(t, tt.source, tt.path, tt.width, tt.height, tt.images, style)
			var c tui.Component = f.c
			if tt.under != "" {
				under := component.NewString(tt.under)
				under.Resize(tt.width, tt.height)
				c = overlay{under: under, c: f.c}
			}
			cases := make([]comptest.TestCase, len(tt.steps))
			for i, s := range tt.steps {
				cases[i] = comptest.TestCase{Expected: s.expected, Action: func() {
					if s.do != nil {
						s.do(f)
					}
				}}
			}
			comptest.TestComponent(t, c, f.w, cases)
			assert.Equal(t, tt.wantFetches, f.fetches.Load())
			assert.Equal(t, f.opened.Load(), f.closes.Load(),
				"every opened file is closed")
		})
	}
}

// blank40x10 and cross40x10 are a 40x10 writer before anything is
// drawn and with a "✗" problem art drawn centered.
const (
	blank40x10 = `
                                        
                                        
                                        
                                        
                                        
                                        
                                        
                                        
                                        
                                        `
	cross40x10 = `
                                        
                                        
                                        
                                        
                   ✗                    
                                        
                                        
                                        
                                        
                                        `
)

func TestComponentStart(t *testing.T) {
	defer goleak.VerifyNone(t)

	type testCase struct {
		name         string
		source, path string
		// closeFirst closes the component before Start.
		closeFirst  bool
		wantSize    image.Point
		wantSettled bool
		// wantScreen is the first frame drawn once Start has settled.
		wantScreen  string
		wantFetches int32
	}
	var tests []testCase
	for _, source := range []string{"http", "fs"} {
		tests = append(tests,
			testCase{
				name:   "loads once without drawing from " + source,
				source: source, path: "sample.png",
				wantSize: image.Pt(194, 179), wantSettled: true,
				wantScreen:  samplePNG40x10,
				wantFetches: 1,
			},
			testCase{
				name:   "settles with no size when not an image from " + source,
				source: source, path: "page.html",
				wantSettled: true,
				wantScreen:  cross40x10,
				wantFetches: 1,
			},
			testCase{
				name:   "loads nothing after Close from " + source,
				source: source, path: "sample.png",
				closeFirst: true,
				wantScreen: blank40x10,
			},
		)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, tt.source, tt.path, 40, 10, true,
				imageuri.Style{Fit: term.ImageFitContain, ProblemArt: "✗"})
			size, settled := f.c.Size()
			assert.Equal(t, image.Point{}, size)
			assert.False(t, settled)

			if tt.closeFirst {
				require.NoError(t, f.c.Close())
			}
			f.c.Start()
			f.c.Start()
			if !tt.closeFirst {
				awaitSettled(f)
			}
			size, settled = f.c.Size()
			assert.Equal(t, tt.wantSize, size)
			assert.Equal(t, tt.wantSettled, settled)

			comptest.TestComponent(t, f.c, f.w, []comptest.TestCase{
				{Action: func() { f.c.Resize(40, 10) }, Expected: tt.wantScreen},
			})
			assert.Equal(t, tt.wantFetches, f.fetches.Load())
			assert.Equal(t, f.opened.Load(), f.closes.Load(),
				"every opened file is closed")
		})
	}
}

func TestComponentsShareTheCache(t *testing.T) {
	defer goleak.VerifyNone(t)

	tests := []struct {
		name string
		ttl  time.Duration
		// failAfterFirst makes the server respond 500 once the first
		// component has its image.
		failAfterFirst bool
		wantFetches    int32
	}{
		{name: "reuses fresh bytes without fetching", ttl: time.Hour, failAfterFirst: true, wantFetches: 1},
		{name: "refetches expired bytes", ttl: 0, wantFetches: 2},
		{name: "serves expired bytes when the refetch fails", ttl: 0, failAfterFirst: true, wantFetches: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var fetches atomic.Int32
			var failing atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, _ *http.Request) {
					fetches.Add(1)
					if failing.Load() {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					_, _ = w.Write(imageuritest.SamplePNG)
				}))
			defer srv.Close()

			storage := storagestub.NewInMemoryService()
			for i := range 2 {
				if i == 1 && tt.failAfterFirst {
					failing.Store(true)
				}
				f := newCachedFixture(t, srv.URL+"/sample.png", tt.ttl, storage)
				comptest.TestComponent(t, f.c, f.w, []comptest.TestCase{
					{Action: func() { settle(f) }, Expected: samplePNG40x10},
				})
			}
			assert.Equal(t, tt.wantFetches, fetches.Load())
		})
	}
}

func TestCloseCancelsTheRequest(t *testing.T) {
	defer goleak.VerifyNone(t)

	arrived, cancelled := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(
		func(_ http.ResponseWriter, r *http.Request) {
			close(arrived)
			<-r.Context().Done()
			close(cancelled)
		}))
	defer srv.Close()

	c, err := imageuri.New(srv.URL+"/image.png", time.Hour,
		storagestub.NewInMemoryService(), make(interrupts, 1), viewerStyle)
	require.NoError(t, err)
	c.Resize(3, 1)
	c.Draw(term.NewStringWriter(3, 1))
	receive(t, arrived, "the request")

	require.NoError(t, c.Close())
	receive(t, cancelled, "the request to be cancelled")
}

func TestNew(t *testing.T) {
	tests := []struct {
		name          string
		uri           string
		ttl           time.Duration
		noStorage     bool
		noInterrupter bool
		wantErr       string
	}{
		{name: "file", uri: "file:///tmp/a.png", ttl: time.Hour},
		{name: "bundled sprite", uri: "builtin://quickmenu/idle/agent.png"},
		{name: "unknown bundled sprite", uri: "builtin://quickmenu/idle/missing.png", wantErr: "unknown bundled image"},
		{name: "bundled directory", uri: "builtin://quickmenu/idle", wantErr: "unknown bundled image"},
		{name: "bundled traversal", uri: "builtin://quickmenu/idle/../hover/agent.png", wantErr: "unknown bundled image"},
		{name: "unknown collection", uri: "builtin://elsewhere/idle/agent.png", wantErr: "invalid bundled image URI"},
		{name: "http with zero ttl", uri: "http://example.com/a.png"},
		{name: "upper-case https", uri: "HTTPS://example.com/a.png", ttl: time.Minute},
		{name: "negative ttl", uri: "file:///tmp/a.png", ttl: -time.Second, wantErr: "negative ttl"},
		{name: "unparsable", uri: "http://[::1", wantErr: "imageuri:"},
		{name: "unsupported scheme", uri: "ftp://example.com/a.png", wantErr: `unsupported scheme "ftp"`},
		{name: "no scheme", uri: "/tmp/a.png", wantErr: `unsupported scheme ""`},
		{name: "http without host", uri: "http:///a.png", wantErr: "no host"},
		{name: "file without path", uri: "file:a.png", wantErr: "no path"},
		{name: "nil storage", uri: "file:///tmp/a.png", noStorage: true, wantErr: "nil storage"},
		{name: "nil interrupter", uri: "file:///tmp/a.png", noInterrupter: true, wantErr: "nil interrupter"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var storage storageapi.Service = storagestub.NewInMemoryService()
			if tt.noStorage {
				storage = nil
			}
			var irq term.Interrupter = make(interrupts, 1)
			if tt.noInterrupter {
				irq = nil
			}
			c, err := imageuri.New(tt.uri, tt.ttl, storage, irq, viewerStyle)
			uriErr := imageuri.ValidateURI(tt.uri)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Nil(t, c)
				if tt.ttl >= 0 && !tt.noStorage && !tt.noInterrupter {
					assert.ErrorContains(t, uriErr, tt.wantErr,
						"ValidateURI rejects what New rejects for the URI")
				}
				return
			}
			require.NoError(t, err)
			assert.NoError(t, uriErr)
			require.NoError(t, c.Close())
		})
	}
}

const testTimeout = 5 * time.Second

// viewerStyle is how the file viewer places images.
var viewerStyle = imageuri.Style{
	Fit: term.ImageFitContain, ProblemArt: tcomponent.ProblemArt,
}

var spinnerFrames, _ = component.ProgressAnimationFrames()

type step struct {
	do       func(*fixture)
	expected string
}

type fixture struct {
	t       *testing.T
	c       *imageuri.Component
	w       comptest.StringerWriter
	irq     interrupts
	fetches atomic.Int32
	opened  atomic.Int32
	closes  atomic.Int32
	arrived chan struct{}
}

func newFixture(
	t *testing.T, source, path string, width, height int, images bool,
	style imageuri.Style,
) *fixture {
	f := &fixture{t: t, irq: make(interrupts, 1), arrived: make(chan struct{}, 1)}

	dir := t.TempDir()
	for name, data := range map[string][]byte{
		"sample.png":  imageuritest.SamplePNG,
		"sample.jpg":  imageuritest.SampleJPEG,
		"sample.gif":  imageuritest.SampleGIF,
		"sample.webp": imageuritest.SampleWebP,
		"page.html":   []byte("<html><body>not an image</body></html>"),
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0o600))
	}

	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.Dir(dir)))
	mux.HandleFunc("/pending.png", func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	srv := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			f.fetches.Add(1)
			select {
			case f.arrived <- struct{}{}:
			default:
			}
			mux.ServeHTTP(w, r)
		}))
	t.Cleanup(srv.Close)

	switch source {
	case "fs":
		f.c = imageuri.NewFromFileSystem(dirFS{f: f, dir: dir}, path, f.irq, style)
	default:
		uri := srv.URL + "/" + path
		if source == "file" {
			uri = (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(dir, path))}).String()
		}
		c, err := imageuri.New(uri, time.Hour, storagestub.NewInMemoryService(), f.irq, style)
		require.NoError(t, err)
		f.c = c
	}
	// Registered after srv.Close so it runs first and releases pending
	// requests the server would otherwise wait for.
	t.Cleanup(func() { assert.NoError(t, f.c.Close()) })

	f.w = term.NewStringWriter(width, height)
	if images {
		f.w = asciiart.NewStringWriter(width, height, asciiart.DefaultConfig())
	}
	return f
}

// newCachedFixture places the image at uri, cached in storage for ttl,
// over a 40x10 ASCII art writer.
func newCachedFixture(
	t *testing.T, uri string, ttl time.Duration, storage storageapi.Service,
) *fixture {
	f := &fixture{t: t, irq: make(interrupts, 1)}
	c, err := imageuri.New(uri, ttl, storage, f.irq, viewerStyle)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, c.Close()) })
	f.c = c
	f.c.Resize(40, 10)
	f.w = asciiart.NewStringWriter(40, 10, asciiart.DefaultConfig())
	return f
}

func resize(width, height int) func(*fixture) {
	return func(f *fixture) { f.c.Resize(width, height) }
}

func seq(actions ...func(*fixture)) func(*fixture) {
	return func(f *fixture) {
		for _, a := range actions {
			a(f)
		}
	}
}

func awaitRequest(f *fixture) {
	receive(f.t, f.arrived, "the request")
}

// awaitSettled waits on interrupts until the component's load settles.
func awaitSettled(f *fixture) {
	timeout := time.After(testTimeout)
	for {
		if _, settled := f.c.Size(); settled {
			return
		}
		select {
		case <-f.irq:
		case <-timeout:
			f.t.Error("timed out waiting for the image to settle")
			return
		}
	}
}

// settle redraws on every interrupt, as the host event loop does, until
// the component stops drawing the loading animation.
func settle(f *fixture) {
	timeout := time.After(testTimeout)
	for {
		f.c.Draw(f.w)
		_ = f.w.Flush()
		screen := f.w.String()
		_ = f.w.Clear(term.Attributes{})
		if !slices.Contains(spinnerFrames, strings.TrimSpace(screen)) {
			return
		}
		select {
		case <-f.irq:
		case <-timeout:
			f.t.Error("timed out waiting for the image to load")
			return
		}
	}
}

// receive uses Error rather than FailNow because comptest runs actions
// in subtests of the test that owns t.
func receive[T any](t *testing.T, ch <-chan T, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(testTimeout):
		t.Errorf("timed out waiting for %s", what)
	}
}

// interrupts is a term.Interrupter that coalesces pending interrupts
// like the host event loop.
type interrupts chan struct{}

func (i interrupts) Interrupt(context.Context) error {
	select {
	case i <- struct{}{}:
	default:
	}
	return nil
}

// overlay draws c over under. Only c is resized.
type overlay struct {
	under component.String
	c     *imageuri.Component
}

func (o overlay) Resize(width, height int) { o.c.Resize(width, height) }

func (o overlay) Draw(w term.Writer) {
	o.under.Draw(w)
	o.c.Draw(w)
}

// dirFS is an imageuri.FileSystem over dir that counts opens and closes
// in its fixture. It refuses to open files for writing.
type dirFS struct {
	f   *fixture
	dir string
}

func (fs dirFS) OpenFile(
	path string, flag int, mode os.FileMode,
) (workspaceapi.File, error) {
	fs.f.fetches.Add(1)
	if flag != os.O_RDONLY {
		return nil, fmt.Errorf("open %s: flag %#x is not read-only", path, flag)
	}
	file, err := os.OpenFile(filepath.Join(fs.dir, path), flag, mode)
	if err != nil {
		return nil, err
	}
	fs.f.opened.Add(1)
	return countingFile{File: file, closes: &fs.f.closes}, nil
}

type countingFile struct {
	workspaceapi.File
	closes *atomic.Int32
}

func (c countingFile) Close() error {
	c.closes.Add(1)
	return c.File.Close()
}

func TestNewServesImageuritestCache(t *testing.T) {
	storage := storagestub.NewInMemoryService()
	const uri = "https://example.invalid/sample.png"
	imageuritest.Cache(t, storage, uri, imageuritest.SamplePNG)
	c, err := imageuri.New(uri, time.Hour, storage, term.NopInterrupter(), imageuri.Style{})
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	c.Start()
	require.Eventually(t, func() bool {
		_, settled := c.Size()
		return settled
	}, 10*time.Second, time.Millisecond)
	size, _ := c.Size()
	assert.Equal(t, image.Pt(194, 179), size)
}

// kage returns the source of a shader that declares decls.
func kage(decls string) string {
	return "//kage:unit pixels\n\npackage main\n\n" + decls +
		"\n\nfunc Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {\n\treturn vec4(0)\n}\n"
}

// shaderStyle is how the quick menu places its images.
var shaderStyle = imageuri.Style{
	Fit: term.ImageFitContain, Layer: term.ImageLayerAboveText, ProblemArt: "✗",
}

// newShader returns a component that shows a shader that declares decls,
// width by height cells.
func newShader(t *testing.T, decls string, irq term.Interrupter, width, height int) *imageuri.Component {
	t.Helper()
	return newShaderAt(t, "file:///t.kage", decls, irq, width, height)
}

// newShaderAt is newShader for the shader at uri.
func newShaderAt(t *testing.T, uri, decls string, irq term.Interrupter, width, height int) *imageuri.Component {
	t.Helper()
	program := gshader.MustProgram("t.kage", []byte(kage(decls)))
	c, err := imageuritest.NewAssetCache(map[string]imageuri.Asset{uri: {Program: program}}).
		New(uri, time.Hour, irq, shaderStyle)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, c.Close()) })
	c.Resize(width, height)
	return c
}

func TestComponentDrawsShader(t *testing.T) {
	defer goleak.VerifyNone(t)

	navy, teal := term.ColorNavy, term.ColorTeal
	type draw struct {
		answers *imageuri.Answers
		// with are the answers it is drawn with, apart from those of the
		// writer's context.
		with *imageuri.Answers
		// wantSize is the size in cells the shader renders over, and
		// wantKey the rendering it renders into, numbered in the order
		// they first render.
		wantSize image.Point
		wantKey  int
		// wantUniforms are uniforms the rendering is given, and nil
		// values those it is not.
		wantUniforms gshader.Uniforms
		// wantPlaced is the size in cells the picture is placed over,
		// with wantFit.
		wantPlaced image.Point
		wantFit    term.ImageFit
	}
	tests := []struct {
		name          string
		fragment      string
		decls         string
		width, height int
		draws         []draw
	}{
		{
			name: "renders over its own cells", width: 4, height: 2,
			draws: []draw{{wantSize: image.Pt(4, 2), wantPlaced: image.Pt(4, 2), wantFit: term.ImageFitFill}},
		},
		{
			name: "renders over the canvas it is given and fits it in its cells", width: 1, height: 1,
			draws: []draw{{
				answers:  &imageuri.Answers{Canvas: image.Pt(2, 3)},
				wantSize: image.Pt(2, 3), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitContain,
			}},
		},
		{
			name: "a canvas without a side renders over its own cells", width: 3, height: 1,
			draws: []draw{{
				answers:  &imageuri.Answers{Canvas: image.Pt(2, 0)},
				wantSize: image.Pt(3, 1), wantPlaced: image.Pt(3, 1), wantFit: term.ImageFitFill,
			}},
		},
		{
			name: "takes the answers it declares as uniforms", decls: "var Tint vec4\nvar OutsideSides int",
			width: 1, height: 1,
			draws: []draw{{
				answers: &imageuri.Answers{Uniforms: gshader.Uniforms{
					"Tint": navy, gshader.UniformOutsideSides: 6, "Other": 1,
				}},
				wantSize: image.Pt(1, 1),
				wantUniforms: gshader.Uniforms{
					"Tint": navy, gshader.UniformOutsideSides: 6, "Other": nil,
				},
				wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
			}},
		},
		{
			name: "answers it does not declare share a rendering", decls: "var OutsideSides int",
			width: 1, height: 1,
			draws: []draw{
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformInsideColor: navy, gshader.UniformOutsideSides: 1}},
					wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
					wantUniforms: gshader.Uniforms{gshader.UniformOutsideSides: 1, gshader.UniformInsideColor: nil},
				},
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformInsideColor: teal, gshader.UniformOutsideSides: 1}},
					wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
				},
				{wantSize: image.Pt(1, 1), wantKey: 1, wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill},
			},
		},
		{
			name: "answers it declares render apart", decls: "var OutsideSides int",
			width: 1, height: 1,
			draws: []draw{
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 1}},
					wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
				},
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 2}},
					wantSize: image.Pt(1, 1), wantKey: 1, wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
				},
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 1}},
					wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
				},
			},
		},
		{
			name: "canvases render apart", width: 1, height: 1,
			draws: []draw{
				{
					answers:  &imageuri.Answers{Canvas: image.Pt(2, 2)},
					wantSize: image.Pt(2, 2), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitContain,
				},
				{wantSize: image.Pt(1, 1), wantKey: 1, wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill},
				{
					answers:  &imageuri.Answers{Canvas: image.Pt(2, 2)},
					wantSize: image.Pt(2, 2), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitContain,
				},
			},
		},
		{
			name:     "takes the uniforms its fragment sets that it declares",
			fragment: "Glow=0.5&Hovered=1&Tint=red&Shade=%2309090a&Offset=1,2&Count=3&Other=4",
			decls: "var Glow float\nvar Hovered float\nvar Tint vec4\nvar Shade vec4\n" +
				"var Offset vec2\nvar Count int",
			width: 1, height: 1,
			draws: []draw{{
				wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
				wantUniforms: gshader.Uniforms{
					"Glow": []float32{0.5}, gshader.UniformHovered: []float32{1}, "Tint": term.ColorRed,
					"Shade": term.NewHexColor(0x09090a), "Offset": []float32{1, 2}, "Count": 3, "Other": nil,
				},
			}},
		},
		{
			name: "takes the answers over the uniforms of its fragment", fragment: "Glow=1",
			decls: "var Glow float\nvar OutsideSides int", width: 1, height: 1,
			draws: []draw{
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 2, "Glow": 0.25}},
					wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
					wantUniforms: gshader.Uniforms{gshader.UniformOutsideSides: 2, "Glow": 0.25},
				},
				{
					wantSize: image.Pt(1, 1), wantKey: 1, wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
					wantUniforms: gshader.Uniforms{"Glow": []float32{1}, gshader.UniformOutsideSides: nil},
				},
			},
		},
		{
			name:  "takes the answers it is drawn with over those of the context",
			decls: "var Tint vec4\nvar OutsideSides int", width: 1, height: 1,
			draws: []draw{
				{
					answers: &imageuri.Answers{
						Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 1},
					},
					with: &imageuri.Answers{
						Canvas: image.Pt(3, 1), Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 4},
					},
					wantSize: image.Pt(3, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitContain,
					wantUniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 4},
				},
				{
					answers:  &imageuri.Answers{Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{"Tint": navy}},
					with:     &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 4}},
					wantSize: image.Pt(2, 2), wantKey: 1, wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitContain,
					wantUniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 4},
				},
				{
					with:     &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 4}},
					wantSize: image.Pt(1, 1), wantKey: 2, wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
					wantUniforms: gshader.Uniforms{"Tint": nil, gshader.UniformOutsideSides: 4},
				},
				{
					answers: &imageuri.Answers{
						Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 1},
					},
					wantSize: image.Pt(2, 2), wantKey: 3, wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitContain,
					wantUniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 1},
				},
			},
		},
		{
			name:  "the same answers share a rendering however they are given",
			decls: "var Tint vec4\nvar OutsideSides int", width: 1, height: 1,
			draws: []draw{
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{"Tint": navy}},
					with:     &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 2}},
					wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
					wantUniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 2},
				},
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{"Tint": navy}},
					with:     &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 2}},
					wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
					wantUniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 2},
				},
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 2}},
					wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
					wantUniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 2},
				},
				{
					with:     &imageuri.Answers{Uniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 2}},
					wantSize: image.Pt(1, 1), wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
					wantUniforms: gshader.Uniforms{"Tint": navy, gshader.UniformOutsideSides: 2},
				},
				{
					answers:  &imageuri.Answers{Uniforms: gshader.Uniforms{"Tint": teal}},
					with:     &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 2}},
					wantSize: image.Pt(1, 1), wantKey: 1, wantPlaced: image.Pt(1, 1), wantFit: term.ImageFitFill,
					wantUniforms: gshader.Uniforms{"Tint": teal, gshader.UniformOutsideSides: 2},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uri := "file:///t.kage"
			if tt.fragment != "" {
				uri += "#" + tt.fragment
			}
			c := newShaderAt(t, uri, tt.decls, term.NopInterrupter(), tt.width, tt.height)
			dev := &gshadertest.Device{CellSize: image.Pt(2, 4)}
			type rendering struct {
				key  term.ImageID
				size image.Point
			}
			keys := map[rendering]int{}
			for i, d := range tt.draws {
				ctx := dev.Context(context.Background())
				if d.answers != nil {
					ctx = imageuri.ContextWithAnswers(ctx, *d.answers)
				}
				w := &gshadertest.Writer{Ctx: ctx}
				if d.with != nil {
					c.DrawWith(w, d.with)
				} else {
					c.Draw(w)
				}

				require.Len(t, dev.Calls, i+1, "draw %d renders once", i)
				call := dev.Calls[i]
				assert.Equal(t, d.wantSize, call.Size, "draw %d", i)
				r := rendering{key: call.Key, size: call.Size}
				key, ok := keys[r]
				if !ok {
					key = len(keys)
					keys[r] = key
				}
				assert.Equal(t, d.wantKey, key, "draw %d renders into rendering %d", i, d.wantKey)
				for name, want := range d.wantUniforms {
					assert.Equal(t, want, gshadertest.Uniform(t, call.Node, name), "draw %d: uniform %s", i, name)
				}
				require.Len(t, w.Images, 1, "draw %d", i)
				img := w.Images[0]
				assert.True(t, gshader.IsRendering(img.Src), "draw %d places the rendering", i)
				assert.Equal(t, d.wantPlaced, image.Pt(img.Width, img.Height), "draw %d", i)
				assert.Equal(t, d.wantFit, img.Fit, "draw %d", i)
				assert.Equal(t, term.ImageLayerAboveText, img.Layer, "draw %d", i)
				assert.Equal(t, term.Coordinates{}, img.Pos, "draw %d", i)
				assert.Empty(t, w.Cells, "draw %d writes no cells", i)
			}
		})
	}
}

func TestComponentDrawsShaderAgainWithoutAllocating(t *testing.T) {
	defer goleak.VerifyNone(t)

	inside := imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformInsideColor: term.ColorNavy}}
	slots := []*imageuri.Answers{
		{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 1}},
		{Canvas: image.Pt(2, 1), Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 9}},
	}
	tests := []struct {
		name string
		// context is set when the context of each frame carries answers,
		// the same merged anew, and with when the image is drawn with the
		// answers of each of two slots in turn.
		context, with bool
	}{
		{name: "in the context of each frame"},
		{name: "through the same answers each frame", context: true},
		{name: "with the answers of each slot in turn", with: true},
		{name: "with the answers of each slot through those of each frame", context: true, with: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newShader(t, "var InsideColor vec4\nvar OutsideSides int", term.NopInterrupter(), 1, 1)
			dev := &gshadertest.Device{}
			var frames [16]context.Context
			for i := range frames {
				frames[i] = dev.Context(context.Background())
				if tt.context {
					frames[i] = imageuri.ContextWithAnswers(frames[i], inside)
				}
			}
			w := &gshadertest.Writer{}
			frame := 0
			draw := func() {
				w.Ctx = frames[frame%len(frames)]
				frame++
				w.Images, dev.Calls = w.Images[:0], dev.Calls[:0]
				if !tt.with {
					c.Draw(w)
					return
				}
				for _, slot := range slots {
					c.DrawWith(w, slot)
				}
			}
			draw()
			require.NotEmpty(t, w.Images)
			assert.Zero(t, testing.AllocsPerRun(len(frames)-2, draw))
		})
	}
}

func TestComponentDrawsTheInsideOfALineUnderTheText(t *testing.T) {
	defer goleak.VerifyNone(t)

	navy := term.ColorNavy
	const decls = "var InsideColor vec4\nvar OutsideSides int"
	opaque := [4]float32{1, 1, 1, 1}
	tests := []struct {
		name  string
		decls string
		layer term.ImageLayer
		// inside is the InsideColor answered, none when nil.
		inside any
		// backdrop is set when a picture is answered under the shader.
		backdrop bool
		// want are the uniforms of the rendering over the text, or of the
		// only one, and wantUnder those of the full picture whose inside
		// goes under the text, nil when none does, and wantOutside those
		// of the full picture the default fills the outside of under the
		// text, nil when it does not.
		want, wantUnder, wantOutside gshader.Uniforms
	}{
		{
			name: "a colour goes under the text and the line over it", decls: decls, inside: navy,
			want:      gshader.Uniforms{gshader.UniformOutsideSides: 1},
			wantUnder: gshader.Uniforms{gshader.UniformOutsideSides: 1, gshader.UniformInsideColor: navy},
		},
		{
			name: "where Rune paints nothing all of it goes over the text", decls: decls, inside: [4]float32{},
			want: gshader.Uniforms{gshader.UniformOutsideSides: 1, gshader.UniformInsideColor: [4]float32{}},
		},
		{
			name: "without an answer", decls: decls,
			want: gshader.Uniforms{gshader.UniformOutsideSides: 1},
		},
		{
			name: "a shader that does not declare it", decls: "var OutsideSides int", inside: navy,
			want: gshader.Uniforms{gshader.UniformOutsideSides: 1},
		},
		{
			name: "an image under the text already", decls: decls, layer: term.ImageLayerBelowText, inside: navy,
			want: gshader.Uniforms{gshader.UniformOutsideSides: 1, gshader.UniformInsideColor: navy},
		},
		{
			name: "over a picture the default goes outside the line under the text", decls: decls,
			inside: [4]float32{}, backdrop: true,
			want:        gshader.Uniforms{gshader.UniformOutsideSides: 1},
			wantOutside: gshader.Uniforms{gshader.UniformOutsideSides: 1, gshader.UniformInsideColor: opaque},
		},
		{
			name: "over a picture no colour goes inside the line", decls: decls, inside: navy, backdrop: true,
			want:        gshader.Uniforms{gshader.UniformOutsideSides: 1},
			wantOutside: gshader.Uniforms{gshader.UniformOutsideSides: 1, gshader.UniformInsideColor: opaque},
		},
		{
			name: "over a picture a shader that does not declare it", decls: "var OutsideSides int", backdrop: true,
			want: gshader.Uniforms{gshader.UniformOutsideSides: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const uri = "file:///t.kage"
			program := gshader.MustProgram("t.kage", []byte(kage(tt.decls)))
			c, err := imageuritest.NewAssetCache(map[string]imageuri.Asset{uri: {Program: program}}).
				New(uri, time.Hour, term.NopInterrupter(), imageuri.Style{Fit: term.ImageFitFill, Layer: tt.layer})
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, c.Close()) })
			c.Resize(2, 1)
			answers := gshader.Uniforms{gshader.UniformOutsideSides: 1}
			if tt.inside != nil {
				answers[gshader.UniformInsideColor] = tt.inside
			}
			dev := &gshadertest.Device{}
			w := &gshadertest.Writer{Ctx: imageuri.ContextWithAnswers(
				dev.Context(context.Background()), imageuri.Answers{Uniforms: answers, Backdrop: tt.backdrop})}
			c.Draw(w)

			shade := func(u gshader.Uniforms) gshader.Shader { return gshader.Generator(program, u) }
			wantNodes := []gshader.Node{shade(tt.want).Shade(0, 1, gshader.Source())}
			wantLayers := []term.ImageLayer{tt.layer}
			wantFills := []bool{false}
			if tt.wantUnder != nil {
				under := gshader.Under(shade(tt.wantUnder), shade(tt.want)).Shade(0, 1, gshader.Source())
				wantNodes = append([]gshader.Node{under}, wantNodes...)
				wantLayers = append([]term.ImageLayer{term.ImageLayerBelowText}, wantLayers...)
				wantFills = append([]bool{false}, wantFills...)
			}
			if tt.wantOutside != nil {
				outside := gshader.Outside(shade(tt.wantOutside), shade(tt.want)).Shade(0, 1, gshader.Source())
				wantNodes = append([]gshader.Node{outside}, wantNodes...)
				wantLayers = append([]term.ImageLayer{term.ImageLayerBelowText}, wantLayers...)
				wantFills = append([]bool{true}, wantFills...)
			}
			require.Len(t, dev.Calls, len(wantNodes))
			require.Len(t, w.Images, len(wantNodes))
			for i, want := range wantNodes {
				gshadertest.AssertEqual(t, want, dev.Calls[i].Node, "rendering %d", i)
				img := w.Images[i]
				assert.True(t, gshader.IsRendering(img.Src), "image %d places a rendering", i)
				assert.Equal(t, wantLayers[i], img.Layer, "image %d", i)
				assert.Equal(t, image.Pt(2, 1), image.Pt(img.Width, img.Height), "image %d", i)
				assert.Equal(t, wantFills[i], img.Fill, "image %d is a fill", i)
				assert.Equal(t, term.ColorDefault, img.FillColor, "image %d", i)
			}
			if len(wantNodes) == 2 {
				assert.NotEqual(t, dev.Calls[0].Key, dev.Calls[1].Key, "each part renders apart")
			}

			first := w.Images
			w.Reset()
			c.Draw(w)
			require.Len(t, w.Images, len(first))
			for i, img := range w.Images {
				assert.Equal(t, [2]any{first[i].ID, first[i].Version}, [2]any{img.ID, img.Version},
					"image %d is rendered once", i)
			}
		})
	}
}

func TestComponentDrawsShaderImagesForAHost(t *testing.T) {
	defer goleak.VerifyNone(t)

	const missing = "file://$RUNE_DATADIR/missing.kage#Glow=1"
	navy := term.ColorNavy
	frame := imageuri.Answers{
		Canvas:   image.Pt(2, 2),
		Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 1, gshader.UniformInsideColor: navy},
	}
	tests := []struct {
		name    string
		uri     string
		answers *imageuri.Answers
		// with are the answers it is drawn with, none when nil.
		with   *imageuri.Answers
		device bool
		reject bool
		// want is the image placed, without its Src, and wantSrc the
		// shader it names, nil for a picture or a rendering.
		want    term.Image
		wantSrc *term.ShaderImage
		// wantArt is set when it draws its alt text instead.
		wantArt bool
	}{
		{
			name: "over its own cells, a file it need not read", uri: missing,
			want:    term.Image{Width: 2, Height: 1, Fit: term.ImageFitFill, Layer: term.ImageLayerAboveText},
			wantSrc: &term.ShaderImage{URI: missing, Canvas: image.Pt(2, 1), Size: image.Pt(16, 16)},
		},
		{
			name: "over the canvas and with the uniforms it is answered", uri: missing, answers: &frame,
			want: term.Image{Width: 2, Height: 1, Fit: term.ImageFitContain, Layer: term.ImageLayerAboveText},
			wantSrc: &term.ShaderImage{
				URI: missing, Canvas: image.Pt(2, 2), Size: image.Pt(16, 32), Uniforms: frame.Uniforms,
			},
		},
		{
			name: "over the canvas and with the uniforms it is drawn with", uri: missing, with: &frame,
			want: term.Image{Width: 2, Height: 1, Fit: term.ImageFitContain, Layer: term.ImageLayerAboveText},
			wantSrc: &term.ShaderImage{
				URI: missing, Canvas: image.Pt(2, 2), Size: image.Pt(16, 32), Uniforms: frame.Uniforms,
			},
		},
		{
			name: "with what it is drawn with over what it is answered", uri: missing,
			answers: &imageuri.Answers{
				Canvas:   image.Pt(3, 3),
				Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 2, gshader.UniformInsideColor: navy},
			},
			with: &imageuri.Answers{Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 1}},
			want: term.Image{Width: 2, Height: 1, Fit: term.ImageFitContain, Layer: term.ImageLayerAboveText},
			wantSrc: &term.ShaderImage{
				URI: missing, Canvas: image.Pt(2, 2), Size: image.Pt(16, 32), Uniforms: frame.Uniforms,
			},
		},
		{
			name: "with what it is answered where it is drawn with no canvas", uri: missing,
			answers: &imageuri.Answers{Canvas: image.Pt(2, 2), Uniforms: gshader.Uniforms{gshader.UniformInsideColor: navy}},
			with:    &imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 1}},
			want:    term.Image{Width: 2, Height: 1, Fit: term.ImageFitContain, Layer: term.ImageLayerAboveText},
			wantSrc: &term.ShaderImage{
				URI: missing, Canvas: image.Pt(2, 2), Size: image.Pt(16, 32), Uniforms: frame.Uniforms,
			},
		},
		{name: "the alt text where the writer draws none", uri: missing, reject: true, wantArt: true},
		{
			name: "with a device in place of a host", uri: "file:///t.kage", device: true,
			want: term.Image{Width: 2, Height: 1, Fit: term.ImageFitFill, Layer: term.ImageLayerAboveText},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c *imageuri.Component
			if tt.device {
				c = newShaderAt(t, tt.uri, "", term.NopInterrupter(), 2, 1)
			} else {
				var err error
				c, err = imageuri.New(tt.uri, time.Hour, storagestub.NewInMemoryService(), term.NopInterrupter(), shaderStyle)
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, c.Close()) })
				c.Resize(2, 1)
			}
			ctx := term.ContextWithShaderImages(term.ContextWithCellPixelSize(context.Background(), 8, 16))
			dev := &gshadertest.Device{CellSize: image.Pt(8, 16)}
			if tt.device {
				ctx = dev.Context(ctx)
			}
			if tt.answers != nil {
				ctx = imageuri.ContextWithAnswers(ctx, *tt.answers)
			}
			w := &gshadertest.Writer{Ctx: ctx, RejectImages: tt.reject}
			c.DrawWith(w, tt.with)

			if tt.wantArt {
				assert.Empty(t, w.Images)
				assert.NotEmpty(t, w.Cells, "the alt text")
				return
			}
			assert.Empty(t, w.Cells)
			require.Len(t, w.Images, 1)
			img := w.Images[0]
			if tt.wantSrc == nil {
				assert.True(t, gshader.IsRendering(img.Src), "a rendering")
				assert.Len(t, dev.Calls, 1)
				img.Src, img.ID, img.Version = nil, 0, 0
				assert.Equal(t, tt.want, img)
				return
			}
			assert.Equal(t, tt.wantSrc, img.Src)
			img.Src = nil
			assert.Equal(t, tt.want, img)
		})
	}
}

func TestComponentDrawsShaderImagesForAHostWithoutMergingAgain(t *testing.T) {
	defer goleak.VerifyNone(t)

	const uri = "file://$RUNE_DATADIR/missing.kage"
	inside := imageuri.Answers{Uniforms: gshader.Uniforms{gshader.UniformInsideColor: term.ColorNavy}}
	slot := &imageuri.Answers{Canvas: image.Pt(2, 1), Uniforms: gshader.Uniforms{gshader.UniformOutsideSides: 9}}
	tests := []struct {
		name string
		// context is set when the context of each frame carries answers,
		// the same merged anew, and with when each cell is drawn with
		// the answers of its slot.
		context, with bool
		want          map[string]any
	}{
		{name: "in the context of each frame"},
		{name: "through the same answers each frame", context: true, want: map[string]any(inside.Uniforms)},
		{name: "with the answers of its slot", with: true, want: map[string]any(slot.Uniforms)},
		{
			name: "with the answers of its slot through those of each frame", context: true, with: true,
			want: map[string]any{gshader.UniformInsideColor: term.ColorNavy, gshader.UniformOutsideSides: 9},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := imageuri.New(uri, time.Hour, storagestub.NewInMemoryService(), term.NopInterrupter(), shaderStyle)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, c.Close()) })
			c.Resize(1, 1)
			var frames [16]context.Context
			for i := range frames {
				frames[i] = term.ContextWithShaderImages(term.ContextWithCellPixelSize(context.Background(), 8, 16))
				if tt.context {
					frames[i] = imageuri.ContextWithAnswers(frames[i], inside)
				}
			}
			// A side of a frame draws its image over each of its cells.
			const cells = 8
			w := &gshadertest.Writer{}
			frame := 0
			draw := func() {
				w.Ctx = frames[frame%len(frames)]
				frame++
				w.Images = w.Images[:0]
				for range cells {
					if tt.with {
						c.DrawWith(w, slot)
					} else {
						c.Draw(w)
					}
				}
			}
			draw()
			require.Len(t, w.Images, cells)
			for _, img := range w.Images {
				assert.Equal(t, tt.want, img.Src.(*term.ShaderImage).Uniforms)
			}
			// Each cell names its shader to the host, and no more.
			assert.LessOrEqual(t, testing.AllocsPerRun(len(frames)-2, draw), float64(cells))
		})
	}
}

func TestComponentDrawsShaderOnceAtATime(t *testing.T) {
	defer goleak.VerifyNone(t)

	c := newShader(t, "", term.NopInterrupter(), 1, 1)
	dev := &gshadertest.Device{}
	ctx := imageuri.ContextWithAnswers(dev.Context(context.Background()), imageuri.Answers{Canvas: image.Pt(2, 2)})
	w := &gshadertest.Writer{Ctx: ctx}
	for range 200 {
		c.Draw(w)
	}
	require.Len(t, w.Images, 200)
	for _, img := range w.Images {
		assert.Equal(t, w.Images[0].ID, img.ID, "every placement shows one rendering")
		assert.Equal(t, w.Images[0].Version, img.Version, "which is rendered once")
	}
}

func TestComponentRendersTheShaderSwappedIn(t *testing.T) {
	defer goleak.VerifyNone(t)

	tests := []struct {
		name string
		// next returns the asset that lands in place of shown.
		next func(shown imageuri.Asset) imageuri.Asset
	}{
		{
			name: "the shader it shows already",
			next: func(shown imageuri.Asset) imageuri.Asset { return shown },
		},
		{
			name: "another shader",
			next: func(imageuri.Asset) imageuri.Asset {
				return imageuri.Asset{Program: gshader.MustProgram("t.kage", []byte(kage("var Glow float")))}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newShader(t, "", term.NopInterrupter(), 1, 1)
			dev := &gshadertest.Device{}
			w := &gshadertest.Writer{Ctx: dev.Context(context.Background())}
			c.Draw(w)
			require.Len(t, c.Canvases(), 1)

			next := tt.next(c.Loaded())
			c.Swap(next)
			require.Empty(t, c.Canvases(), "the swap closes the renderings of the shader shown before")
			w.Images, dev.Calls = w.Images[:0], dev.Calls[:0]
			c.Draw(w)
			assert.Len(t, c.Canvases(), 1, "it renders anew rather than draw a rendering that is closed")
			require.Len(t, w.Images, 1)
			assert.True(t, gshader.IsRendering(w.Images[0].Src))
			require.NotEmpty(t, dev.Calls)
			run, ok := dev.Calls[len(dev.Calls)-1].Node.(gshader.RunNode)
			require.True(t, ok)
			assert.Same(t, next.Program, run.Program)
		})
	}
}

func TestComponentShaderFallsBack(t *testing.T) {
	defer goleak.VerifyNone(t)

	tests := []struct {
		name string
		// draw draws c as the case does, with dev for the device.
		draw func(c *imageuri.Component, dev *gshadertest.Device) *gshadertest.Writer
		// wantImages is how many pictures the last draw places.
		wantImages int
		wantArt    bool
	}{
		{
			name: "without a device",
			draw: func(c *imageuri.Component, _ *gshadertest.Device) *gshadertest.Writer {
				w := &gshadertest.Writer{}
				c.Draw(w)
				return w
			},
			wantArt: true,
		},
		{
			name: "when the device fails",
			draw: func(c *imageuri.Component, dev *gshadertest.Device) *gshadertest.Writer {
				dev.Err = errors.New("compile: boom")
				w := &gshadertest.Writer{Ctx: dev.Context(context.Background())}
				c.Draw(w)
				c.Draw(w)
				return w
			},
			wantArt: true,
		},
		{
			name: "when the writer draws no pictures",
			draw: func(c *imageuri.Component, dev *gshadertest.Device) *gshadertest.Writer {
				w := &gshadertest.Writer{Ctx: dev.Context(context.Background()), RejectImages: true}
				c.Draw(w)
				return w
			},
			wantArt: true,
		},
		{
			name: "a replay places the last picture again",
			draw: func(c *imageuri.Component, dev *gshadertest.Device) *gshadertest.Writer {
				c.Draw(&gshadertest.Writer{Ctx: dev.Context(context.Background())})
				w := &gshadertest.Writer{Ctx: gshader.ContextWithReplay(context.Background())}
				c.Draw(w)
				return w
			},
			wantImages: 1,
		},
		{
			name: "a replay with nothing drawn yet",
			draw: func(c *imageuri.Component, _ *gshadertest.Device) *gshadertest.Writer {
				w := &gshadertest.Writer{Ctx: gshader.ContextWithReplay(context.Background())}
				c.Draw(w)
				return w
			},
			wantArt: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newShader(t, "", term.NopInterrupter(), 3, 1)
			dev := &gshadertest.Device{}
			w := tt.draw(c, dev)
			assert.Len(t, w.Images, tt.wantImages)
			if tt.wantArt {
				assert.Equal(t, map[term.Coordinates]rune{{X: 1, Y: 0}: '✗'}, runes(w), "the problem art is drawn in place of the picture")
			} else {
				assert.Empty(t, w.Cells)
			}
		})
	}
}

func TestComponentRejectsTheUniformsOfABadFragment(t *testing.T) {
	defer goleak.VerifyNone(t)

	tests := []struct {
		name     string
		fragment string
		wantErr  string
	}{
		{name: "a value of the wrong type", fragment: "Glow=red", wantErr: "t.kage: uniform Glow"},
		{name: "too many values", fragment: "Glow=1,2", wantErr: "takes 1 values, got 2"},
		{name: "a fraction for an int", fragment: "Count=1.5", wantErr: "whole number"},
		{name: "an unknown colour", fragment: "Tint=reddish", wantErr: `unknown colour "reddish"`},
		{name: "a uniform Rune sets", fragment: "OutsideSides=1", wantErr: "uniform OutsideSides is set by Rune"},
		{name: "not uniforms", fragment: "a;b", wantErr: "uniforms of the fragment"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newShaderAt(t, "file:///t.kage#"+tt.fragment,
				"var Glow float\nvar Count int\nvar Tint vec4\nvar OutsideSides int", term.NopInterrupter(), 3, 1)
			dev := &gshadertest.Device{}
			w := &gshadertest.Writer{Ctx: dev.Context(context.Background())}
			c.Draw(w)
			assert.ErrorContains(t, c.Err(), tt.wantErr)
			assert.Empty(t, dev.Calls)
			assert.Empty(t, w.Images)
			assert.Equal(t, map[term.Coordinates]rune{{X: 1, Y: 0}: '✗'}, runes(w), "the problem art is drawn in place of the picture")
		})
	}
}

func TestComponentAnimatesShader(t *testing.T) {
	defer goleak.VerifyNone(t)

	tests := []struct {
		name  string
		decls string
		// closeFirst closes the component before its first draw.
		closeFirst bool
		wantTotal  float32
		wantFrames bool
	}{
		{name: "a shader that declares no time is a still", wantTotal: 1},
		{name: "one that declares Progress loops 10 seconds", decls: "var Progress float", wantTotal: 300, wantFrames: true},
		{name: "one that declares Frame loops 10 seconds", decls: "var Frame float", wantTotal: 300, wantFrames: true},
		{name: "a closed one does not animate", decls: "var Progress float", closeFirst: true, wantTotal: 300},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			irq := make(interrupts, 1)
			c := newShader(t, tt.decls, irq, 1, 1)
			if tt.closeFirst {
				require.NoError(t, c.Close())
			}
			dev := &gshadertest.Device{}
			c.Draw(&gshadertest.Writer{Ctx: dev.Context(context.Background())})
			require.Len(t, dev.Calls, 1)
			assert.Equal(t, tt.wantTotal, gshadertest.Uniform(t, dev.Calls[0].Node, gshader.UniformTotal))

			select {
			case <-irq:
				assert.True(t, tt.wantFrames, "requested a frame")
			case <-time.After(200 * time.Millisecond):
				assert.False(t, tt.wantFrames, "requested no frame")
			}
		})
	}
}

func TestComponentEvictsShaderRenderings(t *testing.T) {
	defer goleak.VerifyNone(t)

	c := newShader(t, "", term.NopInterrupter(), 1, 1)
	dev := &gshadertest.Device{}
	draw := func(canvas int) {
		ctx := imageuri.ContextWithAnswers(dev.Context(context.Background()),
			imageuri.Answers{Canvas: image.Pt(canvas, 1)})
		c.Draw(&gshadertest.Writer{Ctx: ctx})
	}
	kept := func(canvas int) bool { return slices.Contains(c.Canvases(), image.Pt(canvas, 1)) }
	for canvas := 1; canvas <= imageuri.MaxShaderChildren; canvas++ {
		draw(canvas)
	}
	draw(1)
	assert.Len(t, c.Canvases(), imageuri.MaxShaderChildren, "kept while there is room")
	draw(imageuri.MaxShaderChildren + 1)
	assert.Len(t, c.Canvases(), imageuri.MaxShaderChildren)
	assert.False(t, kept(2), "the one drawn least recently is dropped")
	assert.True(t, kept(1), "the one drawn most recently is kept")
	assert.True(t, kept(imageuri.MaxShaderChildren+1))
}

func TestComponentsShareRenderings(t *testing.T) {
	defer goleak.VerifyNone(t)

	program := gshader.MustProgram("t.kage", []byte(kage("var Glow float")))
	newImage := func(uri string) *imageuri.Component {
		c, err := imageuritest.NewAssetCache(map[string]imageuri.Asset{uri: {Program: program}}).
			New(uri, time.Hour, nil, shaderStyle)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, c.Close()) })
		c.Resize(1, 1)
		return c
	}
	dev := &gshadertest.Device{}
	key := func(c *imageuri.Component) term.ImageID {
		c.Draw(&gshadertest.Writer{Ctx: dev.Context(context.Background())})
		return dev.Calls[len(dev.Calls)-1].Key
	}
	plain := key(newImage("file:///t.kage"))
	assert.Equal(t, plain, key(newImage("file:///t.kage#Hovered=1")),
		"a uniform the shader does not declare renders the same picture")
	glow := key(newImage("file:///t.kage#Glow=1"))
	assert.NotEqual(t, plain, glow)
	assert.Equal(t, glow, key(newImage("file:///t.kage#Glow=1&Pressed=1")))
	other := gshader.MustProgram("t.kage", []byte(kage("var Glow float")))
	c, err := imageuritest.NewAssetCache(map[string]imageuri.Asset{"file:///t.kage": {Program: other}}).
		New("file:///t.kage", time.Hour, nil, shaderStyle)
	require.NoError(t, err)
	defer c.Close() //nolint:errcheck
	c.Resize(1, 1)
	assert.NotEqual(t, plain, key(c), "another program renders apart")
}

func TestComponentLoadsShader(t *testing.T) {
	defer goleak.VerifyNone(t)

	picture := encodedPNG(t)
	tests := []struct {
		name string
		// file is the name the source is written to, and suffix what
		// the URI adds to the file's path.
		file, suffix string
		src          []byte
		wantShader   bool
		wantImage    bool
	}{
		{name: "a .kage file", file: "a.kage", src: []byte(kage("")), wantShader: true},
		{name: "in any case", file: "a.KaGe", src: []byte(kage("")), wantShader: true},
		{name: "with a query", file: "a.kage", suffix: "?v=2", src: []byte(kage("")), wantShader: true},
		{name: "with a fragment", file: "a.kage", suffix: "#top", src: []byte(kage("")), wantShader: true},
		{name: "a picture named like a shader before its extension", file: "a.kage.png", src: picture, wantImage: true},
		{name: "a picture is not a shader", file: "a.kage", src: picture},
		{name: "a shader without the pixel unit", file: "a.kage", src: []byte("package main\n\nfunc Fragment() {}\n")},
		{name: "a shader without Fragment", file: "a.kage", src: []byte("//kage:unit pixels\n\npackage main\n")},
		{name: "a built-in uniform of the wrong type", file: "a.kage", src: []byte(kage("var OutsideSides float"))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tt.file)
			require.NoError(t, os.WriteFile(path, tt.src, 0o600))
			uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String() + tt.suffix
			assert.Equal(t, !tt.wantImage, imageuri.IsShaderURI(uri), "the path names a shader")

			c, err := imageuri.New(uri, time.Hour, storagestub.NewInMemoryService(), term.NopInterrupter(), shaderStyle)
			require.NoError(t, err)
			defer c.Close() //nolint:errcheck
			c.Start()
			require.Eventually(t, func() bool {
				_, settled := c.Size()
				return settled
			}, testTimeout, time.Millisecond)
			asset := c.Loaded()
			assert.Equal(t, tt.wantShader, asset.Program != nil)
			assert.Equal(t, tt.wantImage, asset.Image != nil)

			c.Resize(3, 1)
			w := &gshadertest.Writer{Ctx: (&gshadertest.Device{}).Context(context.Background())}
			c.Draw(w)
			if tt.wantShader || tt.wantImage {
				assert.Len(t, w.Images, 1)
				return
			}
			assert.Empty(t, w.Images)
			assert.Equal(t, map[term.Coordinates]rune{{X: 1, Y: 0}: '✗'}, runes(w), "a source that does not load shows the problem art")
		})
	}
}

func encodedPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	return buf.Bytes()
}

// runes returns the runes of the cells drawn on w.
func runes(w *gshadertest.Writer) map[term.Coordinates]rune {
	ret := make(map[term.Coordinates]rune, len(w.Cells))
	for pos, c := range w.Cells {
		ret[pos] = c.Ch
	}
	return ret
}
