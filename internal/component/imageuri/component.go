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
	"context"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/unstablebuild/rune-go-sdk/api/storageapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/ide/hostenv"
)

var _ tui.Component = (*Component)(nil)

// shaderLoop is how long the animation of a shader image runs before it
// repeats.
const shaderLoop = 10 * time.Second

// shaderStart is when the animation of every shader image starts, so that
// all of them, wherever they are drawn, show the same frame.
var shaderStart = time.Now()

// maxShaderChildren bounds how many renderings of its shader a Component
// keeps, one for each canvas and answers it is drawn with: past it, the
// one drawn least recently is dropped.
const maxShaderChildren = 32

// Component is a tui.Component that displays an image scaled to fit its
// cell rectangle, or the picture a Kage shader renders over it.
type Component struct {
	name        string
	fetch       func(context.Context) (Asset, error)
	interrupter term.Interrupter
	style       Style
	id          term.ImageID
	// fragment is the escaped fragment of the URI, which sets uniforms
	// of a shader.
	fragment string
	// hostShader is the URI as written when it names a shader, which a
	// host renders for a writer that has no device to (see drawForHost).
	hostShader string

	ctx    context.Context
	cancel context.CancelFunc

	// Owned by the event loop.
	width, height int
	// draws counts the Draws of the shader, which order its children by
	// when they were last drawn.
	draws uint64
	// resolved are the children the Draws of the shader of the asset
	// numbered resolvedFor drew, for each answers and size they were
	// given, and last the one of the last Draw: a Draw given the same
	// draws them again without looking further.
	resolved    []shaderDraw
	resolvedFor uint64
	last        int
	// hostMerged are hostWith merged over hostFrom, the answers of the
	// last draw for a host that was drawn with some: the cells of a slot,
	// drawn one after another with the same, share them.
	hostFrom, hostWith, hostMerged *Answers
	sw                             shaderWriter
	reported                       map[string]bool

	mu      sync.Mutex
	started bool
	// loading is set while a fetch is in flight. anim is created by the
	// first Draw while loading, unless the style hides loading, and closed
	// by the fetch when it settles.
	loading bool
	anim    *component.Animation
	asset   Asset
	// preset are the uniforms fragment sets that the shader of asset
	// declares.
	preset   gshader.Uniforms
	err      error
	version  uint64
	children []*shaderChild
}

// shaderChild renders the shader of a Component over canvas cells with
// uniforms: those of the Component's fragment, and over them the answers
// it declares among those it was drawn with, or the part of that picture
// for under the text that part names.
type shaderChild struct {
	program  *gshader.Program
	canvas   image.Point
	uniforms gshader.Uniforms
	part     shaderPart
	comp     *gshader.Component
	// drawn is the Draw of the shader that last drew it.
	drawn uint64
}

// shaderDraw is what a Draw of the shader of program over size cells
// drew: child and, under the text first, under, if any. from are the
// answers of the context it was drawn in and with those it was drawn
// with, either nil for none, which no one modifies.
type shaderDraw struct {
	program      *gshader.Program
	size         image.Point
	from, with   *Answers
	child, under *shaderChild
	// drawn is the Draw of the shader that last drew it.
	drawn uint64
}

// shaderPart is the part of a shader's picture a shaderChild renders.
type shaderPart uint8

const (
	partWhole shaderPart = iota
	// partInside is what the uniforms' gshader.UniformInsideColor paints.
	partInside
	// partOutside is the mask of what is not inside the line, with the
	// uniforms' gshader.UniformInsideColor opaque.
	partOutside
)

// Style controls how a Component places its image and what it draws
// when it cannot.
type Style struct {
	// Fit selects how the image is scaled into the component's cells. A
	// shader renders over the cells instead, and Fit places its picture
	// only when it renders over a canvas that Answers make another size.
	Fit term.ImageFit
	// Layer selects where the image is composited relative to the
	// cells it covers.
	Layer term.ImageLayer
	// ProblemArt is drawn centered when the image cannot be loaded or
	// the writer cannot draw images, and when a shader cannot run: in a
	// writer whose context carries no gshader.Device, or when the device
	// fails to run it. An empty ProblemArt draws nothing. Like the
	// loading animation, it only writes the cells it occupies, so the
	// component can overlay other content.
	ProblemArt string
	// HideLoading leaves the cells untouched while the image loads
	// instead of drawing the progress animation.
	HideLoading bool
}

// New returns a component that displays the image at uri, or the picture
// of the Kage shader at uri when IsShaderURI reports it. Cached bytes
// younger than ttl are reused across instances. storage is used as-is
// (the caller owns partitioning and its lifetime). interrupter is
// signalled whenever the displayed state changes, including every frame
// of the loading animation, and requests the frames of an animated
// shader where the device does not play them itself. style selects how
// the image is placed.
//
// It fails when ValidateURI rejects uri, when ttl < 0, or when storage or
// interrupter is nil. The image is fetched on Start or the first Draw
// with a non-empty size, whichever comes first, and, unless
// style.HideLoading, the progress animation is drawn centered until the
// fetch settles. If the image cannot be loaded, or the writer cannot draw
// images, style.ProblemArt is drawn centered instead. A shader whose
// source is not valid Go, lacks the //kage:unit pixels directive or
// func Fragment, or declares a built-in uniform with the wrong type
// cannot be loaded. The fetch is not retried, and an expired image stays
// on screen until the component is recreated.
//
// A shader renders over the component's cells, or over the canvas that
// the Answers of the writer's context give, with the uniforms they set
// that it declares over those the fragment of uri sets (see
// WithUniforms), and is placed over the cells with style.Fit. The
// fragment is not part of what is fetched and cached: URIs that differ
// only in it share one file, and one program. A shader cannot be loaded
// when its fragment sets a uniform it declares to a value of the wrong
// type. One that declares the built-in uniform Frame or Progress loops a
// 10 second animation at gshader.DefaultFPS, in step with every other
// shader image; any other is a still.
//
// A shader above the text whose gshader.UniformInsideColor is set to a
// colour other than transparent paints the inside of a line with it,
// which is a background: what that colour paints goes under the text,
// and the rest of the picture, rendered with InsideColor unset, over it,
// so that together they show the picture (see gshader.Under).
// Over a picture that Answers.Backdrop tells of, such a shader is
// rendered with InsideColor unset over the text, and the default
// background fills under the text what is not inside its line, which
// Rune works out from its picture with an opaque InsideColor (see
// gshader.Outside).
//
// On a writer without a gshader.Device whose host renders shader images,
// as term.ShaderImagesFromContext reports, such as an extension's, a
// shader is drawn as a term.ShaderImage of uri as written, with the
// answers of the writer's context, for the host to render. The host reads
// the file, so the component never does.
func New(
	uri string, ttl time.Duration, storage storageapi.Service,
	interrupter term.Interrupter, style Style,
) (*Component, error) {
	if ttl < 0 {
		return nil, fmt.Errorf("imageuri: negative ttl %s", ttl)
	}
	if storage == nil {
		return nil, errors.New("imageuri: nil storage")
	}
	if interrupter == nil {
		return nil, errors.New("imageuri: nil interrupter")
	}
	u, err := parseURI(uri)
	if err != nil {
		return nil, err
	}
	res, fragment := withoutFragment(u)
	p := newCachedProvider(storage, ttl)
	fetch := func(ctx context.Context) (Asset, error) {
		if res.Scheme == "builtin" {
			img, err := readBuiltin(res)
			if err != nil {
				return Asset{}, err
			}
			return Asset{Image: img}, nil
		}
		return p.asset(ctx, res)
	}
	c := newComponent(u.Redacted(), fetch, interrupter, style)
	c.fragment, c.hostShader = fragment, hostShader(uri)
	return c, nil
}

// hostShader returns uri when it names a shader, and "" otherwise.
func hostShader(uri string) string {
	if !IsShaderURI(uri) {
		return ""
	}
	return uri
}

// withoutFragment returns a copy of u without its fragment, and the
// fragment, escaped.
func withoutFragment(u *url.URL) (*url.URL, string) {
	res := *u
	res.Fragment, res.RawFragment = "", ""
	return &res, u.EscapedFragment()
}

// setAsset shows asset, with the uniforms of the fragment. The caller
// holds mu, or is the only one to see c.
func (c *Component) setAsset(asset Asset) error {
	var preset gshader.Uniforms
	if asset.Program != nil {
		var err error
		if preset, err = fragmentUniforms(asset.Program, c.fragment); err != nil {
			return fmt.Errorf("%s: %w", asset.Program.Name(), err)
		}
	}
	c.asset, c.preset = asset, preset
	c.version++
	return nil
}

// ValidateURI returns the error New would fail with for uri: it must
// name a bundled image, a file URI with a path or an http or https URI
// with a host. In a file URI, $RUNE_DATADIR and ${RUNE_DATADIR} name the
// data directory in the process environment, so a package can name the
// images it ships; while that is unset they are left as written.
func ValidateURI(uri string) error {
	_, err := parseURI(uri)
	return err
}

// FileSystem is the subset of workspaceapi.FileSystem that
// NewFromFileSystem reads images through.
type FileSystem interface {
	OpenFile(path string, flag int, mode os.FileMode) (workspaceapi.File, error)
}

// NewFromFileSystem returns a component that displays the image at path
// in fs, for files that have no URI New can fetch, such as those in a
// remote workspace. Nothing is cached: path is opened read-only once, on
// Start or the first Draw with a non-empty size, and closed once it is
// read. Close does not interrupt a read that is already in progress, but
// its result is discarded. Drawing follows the same rules as New, but the
// file is always decoded as a picture.
func NewFromFileSystem(
	fs FileSystem, path string, interrupter term.Interrupter, style Style,
) *Component {
	fetch := func(context.Context) (Asset, error) {
		f, err := fs.OpenFile(path, os.O_RDONLY, 0)
		if err != nil {
			return Asset{}, err
		}
		defer f.Close()
		data, err := readLimited(f, defaultMaxBytes, path)
		if err != nil {
			return Asset{}, err
		}
		img, err := decode(data)
		if err != nil {
			return Asset{}, err
		}
		return Asset{Image: img}, nil
	}
	return newComponent(path, fetch, interrupter, style)
}

func newComponent(
	name string, fetch func(context.Context) (Asset, error),
	interrupter term.Interrupter, style Style,
) *Component {
	ctx, cancel := context.WithCancel(context.Background())
	return &Component{
		name:        name,
		fetch:       fetch,
		interrupter: interrupter,
		style:       style,
		id:          term.NewImageID(),
		ctx:         ctx,
		cancel:      cancel,
	}
}

func parseURI(raw string) (*url.URL, error) {
	if len(raw) >= len("file:") && strings.EqualFold(raw[:len("file:")], "file:") {
		raw = hostenv.ExpandDataDir(raw, os.Getenv(hostenv.DataDirVar))
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("imageuri: %w", err)
	}
	switch u.Scheme {
	case "builtin":
		if u.Host != "quickmenu" || u.User != nil || u.Opaque != "" ||
			u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("imageuri: invalid bundled image URI %q", u.Redacted())
		}
		info, err := fs.Stat(bundledImages, u.Host+u.Path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("imageuri: unknown bundled image %q", u.Redacted())
		}
	case "file":
		if u.Path == "" {
			return nil, fmt.Errorf("imageuri: %s has no path", u.Redacted())
		}
	case "http", "https":
		if u.Host == "" {
			return nil, fmt.Errorf("imageuri: %s has no host", u.Redacted())
		}
	default:
		return nil, fmt.Errorf("imageuri: unsupported scheme %q", u.Scheme)
	}
	return u, nil
}

// Resize satisfies tui.Component.
func (c *Component) Resize(width, height int) {
	c.width, c.height = width, height
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.anim != nil {
		c.anim.Resize(width, height)
	}
}

// Draw satisfies tui.Component.
func (c *Component) Draw(w term.Writer) {
	c.DrawWith(w, nil)
}

// DrawWith draws c as Draw does through a writer whose context carries a
// merged over the answers it carries already, as ContextWithAnswers
// merges them: it is for the parent that draws the image itself to answer
// it without deriving that context. a must not be modified afterwards. A
// nil a gives no answers.
func (c *Component) DrawWith(w term.Writer, a *Answers) {
	if c.width <= 0 || c.height <= 0 {
		return
	}
	if c.drawForHost(w, a) {
		return
	}
	c.Start()

	c.mu.Lock()
	asset, preset, version, err := c.asset, c.preset, c.version, c.err
	if asset.IsZero() && err == nil {
		if c.loading && !c.style.HideLoading {
			if c.anim == nil {
				c.anim = c.newAnimation()
			}
			c.anim.Draw(w)
		}
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	switch {
	case err != nil:
		c.drawProblem(w)
	case asset.Program != nil:
		if !c.drawShader(w, asset.Program, preset, version, a) {
			c.drawProblem(w)
		}
	case !w.DrawImage(term.Image{
		Src:     asset.Image,
		ID:      c.id,
		Version: version,
		Width:   c.width,
		Height:  c.height,
		Fit:     c.style.Fit,
		Layer:   c.style.Layer,
	}):
		c.drawProblem(w)
	}
}

// drawForHost draws the shader of c's URI as a term.ShaderImage, for the
// host of a writer that renders those and has no gshader.Device to render
// it itself, with the answers of w's context and, over them, with. It
// reports whether it did, and draws the problem art where the writer
// draws no image.
func (c *Component) drawForHost(w term.Writer, with *Answers) bool {
	// A picture has no use for the context, which a writer may derive.
	if c.hostShader == "" {
		return false
	}
	ctx := w.Context()
	if !term.ShaderImagesFromContext(ctx) {
		return false
	}
	if _, ok := gshader.DeviceFromContext(ctx); ok {
		return false
	}
	answers := c.hostAnswers(answersFromContext(ctx), with)
	size := image.Pt(c.width, c.height)
	canvas, fit := answers.Canvas, term.ImageFitFill
	if !validCanvas(canvas) {
		canvas = size
	}
	if canvas != size {
		fit = c.style.Fit
	}
	cw, ch, _ := term.CellPixelSizeFromContext(ctx)
	src := &term.ShaderImage{
		URI: c.hostShader, Uniforms: answers.Uniforms, Canvas: canvas,
		Size: image.Pt(int(math.Round(float64(canvas.X)*cw)), int(math.Round(float64(canvas.Y)*ch))),
	}
	if !w.DrawImage(term.Image{Src: src, Width: c.width, Height: c.height, Fit: fit, Layer: c.style.Layer}) {
		c.drawProblem(w)
	}
	return true
}

// hostAnswers returns with merged over from, as ContextWithAnswers merges
// them, either nil for none. Their Uniforms must not be modified.
func (c *Component) hostAnswers(from, with *Answers) Answers {
	switch {
	case with == nil && from == nil:
		return Answers{}
	case with == nil:
		return *from
	}
	if c.hostMerged == nil || !sameAnswers(c.hostFrom, from) || !sameAnswers(c.hostWith, with) {
		c.hostMerged = mergeAnswers(from, *with)
	}
	c.hostFrom, c.hostWith = from, with
	return *c.hostMerged
}

// drawShader draws the picture p, the shader of the asset numbered
// version, renders with preset, as the answers of w's context and, over
// them, with ask for it, and reports whether w placed it.
func (c *Component) drawShader(
	w term.Writer, p *gshader.Program, preset gshader.Uniforms, version uint64, with *Answers,
) bool {
	size := image.Pt(c.width, c.height)
	from := answersFromContext(w.Context())
	c.draws++
	if version != c.resolvedFor {
		// The renderings of the asset shown before are closed.
		clear(c.resolved)
		c.resolved, c.resolvedFor = c.resolved[:0], version
	}
	d := c.resolvedDraw(p, size, from, with)
	if d == nil {
		d = c.resolve(p, preset, size, from, with)
	}
	d.drawn = c.draws
	child, under := d.child, d.under
	c.sw = shaderWriter{Writer: w}
	if child.canvas != size {
		c.sw.resize, c.sw.width, c.sw.height, c.sw.fit = true, size.X, size.Y, c.style.Fit
	}
	if under != nil {
		under.drawn = c.draws
		c.sw.mask = under.part == partOutside
		under.comp.Draw(&c.sw)
		// The picture shows where its line does.
		c.sw.placed, c.sw.mask = false, false
	}
	child.drawn = c.draws
	child.comp.Draw(&c.sw)
	placed := c.sw.placed
	c.sw = shaderWriter{}
	return placed
}

// resolvedDraw returns the draw of p over size cells kept for the answers
// from and with, or for others that give the same as each, as those a
// parent merges anew for each frame do, and nil when none is kept.
func (c *Component) resolvedDraw(p *gshader.Program, size image.Point, from, with *Answers) *shaderDraw {
	if c.last < len(c.resolved) {
		if d := &c.resolved[c.last]; d.program == p && d.size == size && d.from == from && d.with == with {
			return d
		}
	}
	for i := range c.resolved {
		d := &c.resolved[i]
		if d.program == p && d.size == size && d.from == from && d.with == with {
			c.last = i
			return d
		}
	}
	for i := range c.resolved {
		d := &c.resolved[i]
		if d.program == p && d.size == size && sameAnswers(d.from, from) && sameAnswers(d.with, with) {
			d.from, d.with, c.last = from, with, i
			return d
		}
	}
	return nil
}

// resolve returns the draw of p with preset over size cells for the
// answers from and, over them, with. It keeps it, and once it keeps
// maxShaderChildren of them, in place of the one drawn least recently.
func (c *Component) resolve(
	p *gshader.Program, preset gshader.Uniforms, size image.Point, from, with *Answers,
) *shaderDraw {
	var a Answers
	switch {
	case with != nil:
		a = *mergeAnswers(from, *with)
	case from != nil:
		a = *from
	}
	canvas := a.Canvas
	if !validCanvas(canvas) {
		canvas = size
	}
	uniforms := shaderUniforms(p, preset, a.Uniforms)
	var under *shaderChild
	if c.style.Layer == term.ImageLayerAboveText {
		switch {
		case a.Backdrop && p.Declares(gshader.UniformInsideColor):
			uniforms = withoutInside(uniforms)
			opaque := maps.Clone(uniforms)
			if opaque == nil {
				opaque = make(gshader.Uniforms, 1)
			}
			opaque[gshader.UniformInsideColor] = [4]float32{1, 1, 1, 1}
			under = c.shaderChild(p, canvas, opaque, partOutside)
		case paintsInside(uniforms):
			under = c.shaderChild(p, canvas, uniforms, partInside)
			uniforms = withoutInside(uniforms)
		}
	}
	d := shaderDraw{
		program: p, size: size, from: from, with: with,
		child: c.shaderChild(p, canvas, uniforms, partWhole), under: under,
	}
	i := len(c.resolved)
	if i < maxShaderChildren {
		c.resolved = append(c.resolved, d)
	} else {
		i = 0
		for j := range c.resolved {
			if c.resolved[j].drawn < c.resolved[i].drawn {
				i = j
			}
		}
		c.resolved[i] = d
	}
	c.last = i
	return &c.resolved[i]
}

// shaderUniforms returns preset and, over them, the answers p declares
// among answers.
func shaderUniforms(p *gshader.Program, preset, answers gshader.Uniforms) gshader.Uniforms {
	var kept gshader.Uniforms
	if len(preset) > 0 {
		kept = maps.Clone(preset)
	}
	for name, v := range answers {
		if p.Declares(name) {
			if kept == nil {
				kept = make(gshader.Uniforms)
			}
			kept[name] = v
		}
	}
	return kept
}

// paintsInside reports whether u sets gshader.UniformInsideColor to a
// colour, rather than to the transparent one that tells a shader Rune
// paints nothing inside its line.
func paintsInside(u gshader.Uniforms) bool {
	v, ok := u[gshader.UniformInsideColor]
	return ok && v != any([4]float32{})
}

// withoutInside returns a copy of u without gshader.UniformInsideColor.
func withoutInside(u gshader.Uniforms) gshader.Uniforms {
	u = maps.Clone(u)
	delete(u, gshader.UniformInsideColor)
	return u
}

// shaderChild returns the child that renders p over canvas with uniforms,
// or the part of their picture part names, made now if there is none. It
// counts as drawn by the current Draw, so that making another child for
// it does not drop it.
func (c *Component) shaderChild(
	p *gshader.Program, canvas image.Point, uniforms gshader.Uniforms, part shaderPart,
) *shaderChild {
	c.mu.Lock()
	for _, child := range c.children {
		if child.program == p && child.canvas == canvas && child.part == part && child.uniforms.Equal(uniforms) {
			child.drawn = c.draws
			c.mu.Unlock()
			return child
		}
	}
	child := &shaderChild{
		program: p, canvas: canvas, uniforms: uniforms, part: part,
		comp: c.newShader(p, uniforms, part), drawn: c.draws,
	}
	child.comp.Resize(canvas.X, canvas.Y)
	var drop *shaderChild
	switch {
	case c.ctx.Err() != nil:
		// Close has taken the children to close them.
		drop = child
	case len(c.children) >= maxShaderChildren:
		i := 0
		for j, other := range c.children {
			if other.drawn < c.children[i].drawn {
				i = j
			}
		}
		drop = c.children[i]
		c.children = slices.Delete(c.children, i, i+1)
		fallthrough
	default:
		c.children = append(c.children, child)
	}
	c.mu.Unlock()
	if drop != nil {
		c.resolved = slices.DeleteFunc(c.resolved, func(d shaderDraw) bool {
			return d.child == drop || d.under == drop
		})
		_ = drop.comp.Close()
	}
	return child
}

func (c *Component) newShader(p *gshader.Program, uniforms gshader.Uniforms, part shaderPart) *gshader.Component {
	sh := gshader.Generator(p, uniforms)
	cfg := gshader.Config{
		Layer:       c.style.Layer,
		Key:         renderID(p, uniforms, part),
		Start:       shaderStart,
		Interrupter: c.interrupter,
		OnError:     c.reportShader,
	}
	switch part {
	case partInside:
		sh = gshader.Under(sh, gshader.Generator(p, withoutInside(uniforms)))
		cfg.Layer = term.ImageLayerBelowText
	case partOutside:
		sh = gshader.Outside(sh, gshader.Generator(p, withoutInside(uniforms)))
		cfg.Layer = term.ImageLayerBelowText
	}
	if p.Declares(gshader.UniformFrame) || p.Declares(gshader.UniformProgress) {
		cfg.Duration, cfg.Loop = shaderLoop, true
	}
	return gshader.New(nil, &lastShade{Shader: sh}, cfg)
}

// renders numbers the renderings of shader images by program and
// uniforms, so that images that render the same picture over a canvas of
// the same size share one rendering, whichever Component draws them, as
// the URIs of a file do that set uniforms the file does not declare.
var renders = struct {
	sync.Mutex
	m map[renderKey]term.ImageID
}{m: make(map[renderKey]term.ImageID)}

type renderKey struct {
	program  weak.Pointer[gshader.Program]
	uniforms string
	part     shaderPart
}

// renderID returns the number of the rendering of p with uniforms, or of
// the part of it part names.
func renderID(p *gshader.Program, uniforms gshader.Uniforms, part shaderPart) term.ImageID {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(uniforms)) {
		fmt.Fprintf(&b, "%s:%T=%v;", name, uniforms[name], uniforms[name])
	}
	k := renderKey{program: weak.Make(p), uniforms: b.String(), part: part}
	renders.Lock()
	defer renders.Unlock()
	id, ok := renders.m[k]
	if !ok {
		id = term.NewImageID()
		renders.m[k] = id
	}
	return id
}

// lastShade is Shader, which keeps the last frame it shaded: every cell a
// shader image covers asks for the same frame in turn, and shaders are
// pure. Devices shade on the goroutine that draws alone.
type lastShade struct {
	gshader.Shader
	frame, total int
	src, node    gshader.Node
}

// Shade satisfies gshader.Shader.
func (s *lastShade) Shade(frame, total int, src gshader.Node) gshader.Node {
	if s.node == nil || frame != s.frame || total != s.total || !gshader.Equal(src, s.src) {
		s.frame, s.total, s.src = frame, total, src
		s.node = s.Shader.Shade(frame, total, src)
	}
	return s.node
}

// reportShader logs each distinct error the device returns for the shader
// once, whichever child it ran for.
func (c *Component) reportShader(err error) {
	msg := err.Error()
	if c.reported[msg] {
		return
	}
	if c.reported == nil {
		c.reported = make(map[string]bool)
	}
	c.reported[msg] = true
	slog.Warn("imageuri: run shader", "name", c.name, "error", err)
}

// shaderWriter forwards everything to Writer, and records whether Writer
// placed a picture. With resize, it places each picture over width x
// height cells with fit instead, as a picture rendered over a canvas of
// another size goes. With mask, it places each picture as a fill of the
// default background over its coverage.
type shaderWriter struct {
	term.Writer
	resize        bool
	width, height int
	fit           term.ImageFit
	mask          bool
	placed        bool
}

// DrawImage satisfies term.Writer.
func (w *shaderWriter) DrawImage(img term.Image) bool {
	if w.resize {
		img.Width, img.Height, img.Fit = w.width, w.height, w.fit
	}
	if w.mask {
		img.Fill, img.FillColor = true, term.ColorDefault
	}
	ok := w.Writer.DrawImage(img)
	w.placed = w.placed || ok
	return ok
}

// Start begins loading the image without drawing it. It does nothing
// once loading has started or after Close.
func (c *Component) Start() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started || c.ctx.Err() != nil {
		return
	}
	c.started, c.loading = true, true
	go debug.CapturePanicReport(c.load)
}

// Size returns the natural size of the image in pixels. settled reports
// whether loading has finished; it stays false until then, and forever
// once Close cancels the load. size is zero until the image has loaded,
// so a settled zero size means loading failed, or that the URI names a
// shader, which has no size of its own.
func (c *Component) Size() (size image.Point, settled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.asset.Image != nil:
		return c.asset.Image.Bounds().Size(), true
	case c.asset.Program != nil || c.err != nil:
		return image.Point{}, true
	}
	return image.Point{}, false
}

// Loaded returns what the component shows: zero until it has loaded, and
// forever when loading fails or Close cancels it first.
func (c *Component) Loaded() Asset {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asset
}

// Close cancels an in-flight fetch and stops the loading animation and
// the shader's, without waiting for either. A cancelled fetch leaves the
// displayed state unchanged and does not signal the interrupter, and a
// shader drawn afterwards no longer animates.
func (c *Component) Close() error {
	c.cancel()
	c.mu.Lock()
	children := c.children
	c.children = nil
	c.mu.Unlock()
	var errs []error
	for _, child := range children {
		errs = append(errs, child.comp.Close())
	}
	return errors.Join(errs...)
}

// swap shows asset in place of what c shows, unless Close came first, and
// closes the renderings of the shader it replaces.
func (c *Component) swap(asset Asset) {
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	err := c.setAsset(asset)
	c.err = err
	children := c.children
	c.children = nil
	c.mu.Unlock()

	for _, child := range children {
		_ = child.comp.Close()
	}
	if err != nil {
		slog.Warn("imageuri: load image", "name", c.name, "error", err)
	}
	if err := c.interrupter.Interrupt(c.ctx); err != nil {
		slog.Debug("imageuri: interrupt", "error", err)
	}
}

func (c *Component) drawProblem(w term.Writer) {
	if c.style.ProblemArt == "" {
		return
	}
	art := centered(c.style.ProblemArt)
	art.Resize(c.width, c.height)
	art.Draw(w)
}

func (c *Component) newAnimation() *component.Animation {
	frames, sequence := component.ProgressAnimationFrames()
	comps := make([]component.WithAttributes, len(frames))
	for i, frame := range frames {
		comps[i] = centered(frame)
	}
	anim := new(component.Animation)
	anim.InitWithComponents(context.Background(), c.interrupter, comps, sequence, 0)
	anim.Resize(c.width, c.height)
	return anim
}

// centered leaves the cells around str untouched, unlike a centered
// component.String, which fills its whole rectangle.
func centered(str string) *component.Span {
	return component.NewSpan(component.NewString(str), component.SpanConfig{
		PadAutoFloating:  true,
		ContentAlignment: component.AlignmentCentered,
	})
}

func (c *Component) load() {
	asset, err := c.fetch(c.ctx)

	c.mu.Lock()
	anim := c.anim
	c.anim, c.loading = nil, false
	cancelled := c.ctx.Err() != nil
	if !cancelled {
		if err == nil {
			err = c.setAsset(asset)
		}
		if err != nil {
			c.err = err
		}
	}
	c.mu.Unlock()

	// Closed outside the lock: Close waits for the animation's pending
	// Interrupt, which may wait for a Draw that needs the lock.
	if anim != nil {
		_ = anim.Close()
	}
	if cancelled {
		return
	}
	if err != nil {
		slog.Warn("imageuri: load image", "name", c.name, "error", err)
	}
	if err := c.interrupter.Interrupt(c.ctx); err != nil {
		slog.Debug("imageuri: interrupt", "error", err)
	}
}
