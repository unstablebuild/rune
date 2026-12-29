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

package ide

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/unstablebuild/blue/iterator"
	"github.com/unstablebuild/rune-go-sdk/api/textapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/cell"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/gshader/kageshader"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/component/shader/glslshader"
	"unstable.build/rune/internal/component/shader/shaderloop"
	"unstable.build/rune/internal/component/shader/timeshader"
	"unstable.build/rune/internal/debug"
)

const (
	defaultShaderFPS             = 30
	defaultShaderDuration        = 1 * time.Second
	defaultLoadingShaderDuration = 10 * time.Second
	defaultOpenShaderDuration    = 1 * time.Second
	// defaultLoadingShaderRun is how long a loading shader that the
	// configuration sets plays before it holds its last frame.
	defaultLoadingShaderRun = 1 * time.Second

	defaultScreensaverIdleTimeout = 10 * time.Minute
	defaultScreensaverDuration    = time.Minute
	defaultScreensaverTimeShader  = "loop"

	// introShaderName plays the intro of the wallpaper from :shaderrun,
	// even when animations.intro keeps it from playing at startup.
	introShaderName = "intro"
	waterShaderName = "water"
	waterShaderLoop = 24 * time.Second
	warpShaderName  = "warp"
	warpShaderLoop  = 4 * time.Second
	arrivalDuration = 400 * time.Millisecond
	arrivalFPS      = 60
)

type initShaderConfig struct {
	fps      int
	duration time.Duration
}

func (c initShaderConfig) plays() bool { return c.duration > 0 }

type shutdownShaderConfig struct {
	shader   func(term.Attributes) shader.Shader
	fps      int
	duration time.Duration
}

func nopShutdownShaderConfig() shutdownShaderConfig {
	return shutdownShaderConfig{
		shader:   func(_ term.Attributes) shader.Shader { return shader.Nop() },
		fps:      defaultShaderFPS,
		duration: 100 * time.Millisecond,
	}
}

type loadingShaderConfig struct {
	shader func(term.Attributes) shader.Shader
	// kage, when set, plays in place of shader where it can run, and
	// shader, when set, elsewhere. It plays over run and then holds its
	// last frame, or plays over duration when run is not positive.
	kage     *kageAnimation
	run      time.Duration
	fps      int
	duration time.Duration
}

type openShaderConfig struct {
	shader func(term.Attributes, shader.Snapshot) shader.Shader
	// kage, when set, plays in place of shader where it can run, and
	// shader, when set, elsewhere.
	kage     *kageAnimation
	fps      int
	duration time.Duration
}

// withShader returns c playing spec in place of its own shader, over run
// and then holding its last frame. Its own shader stays as what plays in
// place of a Kage program where it cannot run, unless spec names another
// or none. fc is the frame of windows, which some cell shaders draw over.
func (c loadingShaderConfig) withShader(
	spec animationShaderSpec, run time.Duration, fc component.FrameCharSet,
) loadingShaderConfig {
	fps := cmp.Or(c.fps, defaultShaderFPS)
	frames := max(1, int(run*time.Duration(fps)/time.Second))
	named := func(name string) func(term.Attributes) shader.Shader {
		return func(defAttr term.Attributes) shader.Shader {
			s, _ := buildNamedShader(name, defAttr, fc, shader.Snapshot{}, fps)
			return holdCellShader{inner: s, frames: frames}
		}
	}
	switch {
	case spec.kage == nil:
		c.shader = named(spec.name)
	case spec.noFallback:
		c.shader = nil
	case spec.fallback != "":
		c.shader = named(spec.fallback)
	}
	c.kage, c.run = spec.kage, run
	return c
}

// plays reports whether c has a shader to play.
func (c loadingShaderConfig) plays() bool {
	return c.shader != nil || c.kage != nil
}

// play returns what plays c's shader, which it must have, over screen,
// and the cell shader it plays, nil for a Kage program.
func (c loadingShaderConfig) play(
	screen tui.Component, interrupter term.Interrupter, defAttr term.Attributes,
) (animation, shader.Shader) {
	duration := cmp.Or(max(0, c.duration), defaultLoadingShaderDuration)
	if c.kage == nil {
		s := c.shader(defAttr)
		return shader.New(screen, s, interrupter, c.fps, duration), s
	}
	sh := c.kage.shader()
	if c.run > 0 {
		fps := cmp.Or(c.fps, gshader.DefaultFPS)
		sh = holdShader{inner: sh, frames: max(1, int(c.run*time.Duration(fps)/time.Second))}
	}
	var fallback func() shader.Shader
	if c.shader != nil {
		fallback = func() shader.Shader { return c.shader(defAttr) }
	}
	return newKage(screen, interrupter, sh, c.kage.onError, c.fps, duration, fallback), nil
}

// withShader returns c playing spec in place of its own shader, which
// stays as what plays in place of a Kage program where it cannot run,
// unless spec names another or none. fc is the frame of windows, which
// some cell shaders draw over.
func (c openShaderConfig) withShader(spec animationShaderSpec, fc component.FrameCharSet) openShaderConfig {
	// shader.New plays it at the default fps when none is set.
	fps := cmp.Or(c.fps, defaultShaderFPS)
	named := func(name string) func(term.Attributes, shader.Snapshot) shader.Shader {
		// The showroom defaults exposed by :shaderrun, revealing the
		// screen the workspace takes over.
		return func(defAttr term.Attributes, from shader.Snapshot) shader.Shader {
			s, _ := buildNamedShader(name, defAttr, fc, from, fps)
			return s
		}
	}
	switch {
	case spec.kage == nil:
		c.shader = named(spec.name)
	case spec.noFallback:
		c.shader = nil
	case spec.fallback != "":
		c.shader = named(spec.fallback)
	}
	c.kage = spec.kage
	return c
}

// plays reports whether c has a shader to play.
func (c openShaderConfig) plays() bool {
	return c.shader != nil || c.kage != nil
}

// workspaceAnimation is how the config sets the animation that plays
// while a workspace loads, or as it opens, over the host's shader.
type workspaceAnimation struct {
	// off is set when the config turns the animation off.
	off bool
	// spec, when set, plays in place of the host's shader.
	spec *animationShaderSpec
	// duration, when set, is how long it plays.
	duration *time.Duration
}

// ideAnimations are the animations of the IDE as a whole, which a HUD
// reload replaces, from the user's config alone: those that play while a
// workspace loads and as it opens, and the screensaver.
type ideAnimations struct {
	loading, open workspaceAnimation
	screensaver   screensaverConfig
	// fc is the frame of windows, which some cell shaders draw over.
	fc component.FrameCharSet
}

// loadingShader returns builtIn, the host's loading shader, as a sets it.
func (a ideAnimations) loadingShader(builtIn loadingShaderConfig) loadingShaderConfig {
	switch {
	case a.loading.off:
		builtIn.shader, builtIn.kage = nil, nil
	case a.loading.spec != nil:
		run := defaultLoadingShaderRun
		if d := a.loading.duration; d != nil && *d > 0 {
			run = *d
		}
		builtIn = builtIn.withShader(*a.loading.spec, run, a.fc)
	}
	return builtIn
}

// openShader returns builtIn, the host's open shader, as a sets it.
func (a ideAnimations) openShader(builtIn openShaderConfig) openShaderConfig {
	if a.open.off {
		builtIn.shader, builtIn.kage = nil, nil
		return builtIn
	}
	if a.open.spec != nil {
		builtIn = builtIn.withShader(*a.open.spec, a.fc)
	}
	if d := a.open.duration; d != nil {
		builtIn.duration = *d
	}
	return builtIn
}

// animationShaderSpec is a shader an animation plays, as configured: a
// cell shader by name, or a Kage program, which plays in the GUI, with a
// cell shader to play in its place elsewhere.
type animationShaderSpec struct {
	// name is the cell shader, empty for a Kage program.
	name string
	kage *kageAnimation
	// fallback is the cell shader that plays in place of kage where it
	// cannot run, empty for the animation's own, or for none when
	// noFallback is set.
	fallback   string
	noFallback bool
}

// kageAnimation is a Kage program that an animation plays over the
// screen, which the program reads as imageSrc0.
type kageAnimation struct {
	program  *gshader.Program
	uniforms gshader.Uniforms
	// images are the inputs that follow those the animation fills, as the
	// configuration sets them.
	images []gshader.Node
	// onError reports the errors of the program as it runs.
	onError func(error)
}

// shader returns the shader that runs k's program over the screen, then
// over filled, the inputs the animation fills after it, and then over k's
// images.
func (k *kageAnimation) shader(filled ...gshader.Node) gshader.Shader {
	return gshader.FromProgramOver(k.program, k.uniforms, append(filled, k.images...)...)
}

// screensaverConfig is the screensaver that starts once the IDE has had
// no input for idleTimeout. Each one plays the next of shaders, a pass of
// duration at a time through the time shader named by timeShader, until
// input stops it. There is no screensaver without shaders.
type screensaverConfig struct {
	shaders     []animationShaderSpec
	idleTimeout time.Duration
	duration    time.Duration
	fps         int
	timeShader  string
}

// screensaverTimeShaders are the time shaders a pass of the screensaver
// can play through, by the name animations.screensaver.time_shader takes.
// Every pass is looped, so loop plays a pass as it is. Abs and Sine are
// left out: frames are never negative for Abs to change, and Sine turns
// half of them negative, which shaders draw nothing for.
var screensaverTimeShaders = map[string]func(shader.Shader) shader.Shader{
	"loop":       func(s shader.Shader) shader.Shader { return s },
	"ping_pong":  timeshader.PingPong,
	"reverse":    timeshader.Reverse,
	"accelerate": timeshader.Accelerate,
	"decelerate": timeshader.Decelerate,
	"boomerang":  timeshader.Boomerang,
}

// screensaverTimes are the times of the time shaders of
// screensaverTimeShaders, by the same names, for Kage programs to play
// through.
var screensaverTimes = map[string]func(frame, total int) int{
	"loop":       func(frame, _ int) int { return frame },
	"ping_pong":  timeshader.PingPongTime(),
	"reverse":    timeshader.ReverseTime(),
	"accelerate": timeshader.AccelerateTime(),
	"decelerate": timeshader.DecelerateTime(),
	"boomerang":  timeshader.BoomerangTime(),
}

// play returns s played through the time shader one pass of duration at
// a time, over and over for the shaderloop.Duration a screensaver lasts.
// Each pass sees the whole of the frames and total it is given, unless s
// plays a whole cycle of the given length a run, as the fires do: then a
// pass lasts the fewest whole cycles that cover duration, so that s
// plays at its pace and its passes join seamlessly. The screensaver
// fades in from the screen once, over fadeIn of duration, and the passes
// play as they are after it: a fade at every pass would flash the screen
// between them. defaultAttr are the default attributes of the screen.
func (c screensaverConfig) play(
	s shader.Shader, cycle time.Duration, fadeIn float64, defaultAttr term.Attributes,
) shader.Shader {
	frame := time.Second / time.Duration(c.fps)
	total := int(shaderloop.Duration / frame)
	duration := max(1, int(c.duration/frame))
	pass := duration
	if cycle > 0 {
		cycles := max(1, int((c.duration+cycle-1)/cycle))
		s = timeshader.Loop(s, cycles)
		pass = max(1, int(time.Duration(cycles)*cycle/frame))
	}
	passes := max(1, total/pass)
	looped := timeshader.Loop(screensaverTimeShaders[c.timeShader](s), passes)
	if fadeIn <= 0 {
		return looped
	}
	overlap := min(1, fadeIn*float64(duration)/float64(total))
	// Changing halfway through the overlap starts the fade on the first
	// frame, so the looped shader sees the frames and total it is given.
	return shader.TransitionCrossFade(
		shader.TransitionCrossFadeParams{ChangeAtPerc: overlap / 2, OverlapPerc: overlap},
		defaultAttr, shader.Nop(), looped,
	)
}

// playKage returns s played through the time shader one pass of duration
// at a time, as play plays a cell shader, but for the fade in, which a
// Kage program can draw itself.
func (c screensaverConfig) playKage(s gshader.Shader) gshader.Shader {
	frame := time.Second / time.Duration(c.fps)
	passes := max(1, int(shaderloop.Duration/frame)/max(1, int(c.duration/frame)))
	loop, through := timeshader.LoopTime(passes), screensaverTimes[c.timeShader]
	return gshader.Remap(s, func(frame, total int) int { return through(loop(frame, total), total) })
}

// animation is what the runner plays over the screen: the
// *shader.Component of a cell shader, or the *gshader.Component of a Kage
// program.
type animation interface {
	tui.Component
	io.Closer
	Done() bool
}

// resizedElsewhere is a component that its owner resizes, so that a cell
// shader over it leaves its size alone.
type resizedElsewhere struct{ tui.Component }

func (resizedElsewhere) Resize(int, int) {}

// holdShader plays inner over the first frames of a run, and holds its
// last frame, at a Progress of 1, for the rest.
type holdShader struct {
	inner  gshader.Shader
	frames int
}

func (s holdShader) Shade(frame, _ int, src gshader.Node) gshader.Node {
	return s.inner.Shade(min(frame, s.frames), s.frames, src)
}

// holdCellShader plays inner over the first frames of a run, and holds
// its last frame for the rest.
type holdCellShader struct {
	inner  shader.Shader
	frames int
}

func (s holdCellShader) Shade(frame, _ int, in [][]term.Cell) {
	s.inner.Shade(min(frame, s.frames-1), s.frames, in)
}

func (s holdCellShader) ShadeImages(frame, _ int, in [][]term.Cell, images []term.Image) []term.Image {
	return shader.ShadeImages(s.inner, min(frame, s.frames-1), s.frames, in, images)
}

// used as the root tui.Handler to dynamically run shaders
type shaderRunner struct {
	tui.Handler
	interrupter       term.Interrupter
	shader            animation
	defAttr           term.Attributes
	fc                component.FrameCharSet
	width, height     int
	initShaderCfg     initShaderConfig
	shutdownShaderCfg shutdownShaderConfig
	loadingShaderCfg  loadingShaderConfig
	openShaderCfg     openShaderConfig
	// builtInLoadingShaderCfg and builtInOpenShaderCfg are the host's
	// shaders, which setAnimations plays as the config sets them.
	builtInLoadingShaderCfg loadingShaderConfig
	builtInOpenShaderCfg    openShaderConfig
	openShaderCells         [][]term.Cell
	openShaderImages        []term.Image
	// loadingShaderInst is the cell shader that started to play when
	// loading started, nil for a Kage program.
	loadingShaderInst shader.Shader
	// isLoading is set from startLoading until stopLoading while a loading
	// shader plays.
	isLoading bool
	// notifyError reports the errors of the Kage programs that shaderrun
	// plays as they run.
	notifyError func(error)
	// pixelSize is the cell size of the writer last drawn into, which the
	// screen needs to draw its pictures.
	pixelSize cell.PixelSize

	screensaverCfg screensaverConfig
	afterFunc      func(time.Duration, func()) *time.Timer
	scheduleFn     func(func()) bool
	now            func() time.Time
	lastInput      time.Time
	idleTimer      *time.Timer
	// idleArmed is set from arming the idle timer until its check runs on
	// the event loop, so that input arms at most one timer at a time.
	idleArmed bool
	// screensaver is the shader started by the idle timer, nil once input
	// woke it.
	screensaver animation
	// screensaverNext indexes the shader the next screensaver plays.
	screensaverNext int
	closed          bool

	// cover plays the loading shader in place of the screen until images
	// is closed.
	cover  *loadingCover
	images <-chan struct{}
	// coverOver is the shader that played when the cover went up.
	coverOver animation
	// introDue is set when the intro was due while the cover was up, to
	// play once it is gone.
	introDue bool
}

func (r *shaderRunner) HandleCommand(ctx context.Context, cmd textapi.Command) (
	err error,
) {
	if len(cmd.Args) == 0 {
		err = errors.New("expected at least one argument with the shader name")
		return
	}

	if cmd.Args[0] == introShaderName {
		if !r.runInitShader() {
			err = errors.New("the wallpaper has no intro: " +
				"only the built-in logo has one")
		}
		return
	}

	d, fps := defaultShaderDuration, defaultShaderFPS
	switch cmd.Args[0] {
	case waterShaderName:
		d = waterShaderLoop
	case warpShaderName:
		d, fps = warpShaderLoop+arrivalDuration, arrivalFPS
	}
	if len(cmd.Args) > 1 {
		d, err = time.ParseDuration(cmd.Args[1])
		if err != nil {
			err = fmt.Errorf("parse duration: %v", err)
			return
		}
	}

	if len(cmd.Args) > 2 {
		fps, err = strconv.Atoi(cmd.Args[2])
		if err != nil {
			err = fmt.Errorf("parse fps: %v", err)
			return
		}
	}

	path, isFile, err := wallpaperShaderFile(cmd.Args[0])
	if err != nil {
		return err
	}
	var gpu gshader.Shader
	switch {
	case cmd.Args[0] == warpShaderName:
		gpu = warpPreview(d, fps)
	case cmd.Args[0] == waterShaderName:
		gpu = gshader.FromProgram(kageshader.WaterProgram(), nil)
	case isFile:
		program, err := shaderProgramFile(path)
		if err != nil {
			return err
		}
		gpu = gshader.FromProgram(program, nil)
	}
	if gpu != nil {
		var onError func(error)
		if notify := r.notifyError; notify != nil {
			onError = func(err error) { notify(fmt.Errorf("shaderrun %s: %w", cmd.Args[0], err)) }
		}
		r.runKage(gpu, onError, fps, d, nil)
		return nil
	}

	s, ok := buildNamedShader(cmd.Args[0], r.defAttr, r.fc, shader.Snapshot{}, fps)
	if !ok {
		err = errors.New("expected one of the available shaders or the path of a .kage file")
		return
	}

	r.runShader(s, fps, d)
	return
}

func (r *shaderRunner) Complete(ctx context.Context, cmd textapi.Command) (
	iterator.Iterator[string], string, error,
) {
	if len(cmd.Args) <= 1 {
		names := append(namedShaderNames(), waterShaderName, warpShaderName)
		if r.initShaderCfg.plays() {
			names = append([]string{introShaderName}, names...)
		}
		return iterator.FromSlice(names), "", nil
	}
	return iterator.Empty[string](), "", nil
}

// Preview both phases without needing a slow extension. The last warp frame
// is reproducible here because the preview's sky has no live message.
func warpPreview(d time.Duration, fps int) gshader.Shader {
	warp := gshader.Generator(kageshader.WarpProgram(), nil, gshader.Solid(term.ColorDefault))
	total := max(2, int(d.Seconds()*float64(fps)))
	split := max(1, total-max(1, int(arrivalDuration.Seconds()*float64(fps))))
	last := warp.Shade(split-1, split, gshader.Source())
	arrival := gshader.FromProgramOver(kageshader.ArrivalProgram(), nil, last)
	return gshader.Cut(gshader.CutParams{ChangeAtPerc: float64(split) / float64(total)}, warp, arrival)
}

// namedShaderNames returns the names accepted by buildNamedShader, in
// the order shown by the :shaderrun completer. The order is preserved
// for showroom UI stability.
func namedShaderNames() []string {
	return []string{
		"blaze",
		"blazeBlue",
		"bomb",
		"burn",
		"embers",
		"incendium",
		"flames",
		"inferno",
		"infernoBlue",
		"nop",
		"pulse",
		"shine",
		"shineFrame",
		"radarFrame",
		"grayFade",
		"beams",
		"binaryPath",
		"crumble",
		"decrypt",
		"expand",
		"matrix",
		"middleOut",
		"pour",
		"print",
		"rain",
		"rings",
		"slide",
		"spotlights",
		"thunderstorm",
		"unstable",
		"vhsTape",
	}
}

// buildNamedShader returns the shader namedShader returns played once at
// fps, as :shaderrun and the open-workspace animation do: faded in from
// and out to the screen it plays over, by showroomFades, and at the pace
// of its showroomCycle, if it has one, however long it plays.
func buildNamedShader(
	name string, defAttr term.Attributes, fc component.FrameCharSet, from shader.Snapshot, fps int,
) (shader.Shader, bool) {
	s, ok := namedShader(name, defAttr, fc, from)
	if !ok {
		return nil, false
	}
	if cycle := showroomCycle(name); cycle > 0 {
		s = timeshader.Period(s, max(1, int(cycle*time.Duration(fps)/time.Second)))
	}
	in, out := showroomFades(name)
	if in == 0 && out == 0 {
		return s, true
	}
	return wrapShaderCrossFadeInOut(s, in, out, defAttr), true
}

// showroomCycle returns how long a cycle of the shader named name lasts
// at the pace it was tuned to, for the fires, which play a whole cycle a
// run however long the run is: played for less than a cycle they would
// rush through all of it. It returns 0 for the others.
func showroomCycle(name string) time.Duration {
	switch name {
	case "blaze", "blazeBlue":
		return shaderloop.BlazeCycle
	case "inferno", "infernoBlue":
		return shaderloop.InfernoCycle
	}
	return 0
}

// showroomFades returns the fractions of a run of the shader named name
// over which it fades in from the screen it plays over and out to it.
// The shaders that paint over the whole screen fade, so that they do not
// pop in and out of view, and the others need not.
func showroomFades(name string) (in, out float64) {
	switch name {
	case "flames":
		return 0, 0.1
	case "blaze", "blazeBlue", "embers", "incendium", "inferno", "infernoBlue",
		"shine", "shineFrame", "pulseFrame", "radarFrame", "spotlights", "thunderstorm":
		return 0.1, 0.1
	}
	return 0, 0
}

// namedShader returns the shader registered under name with the default
// parameters of the :shaderrun showroom, as it is, to be played once or
// over and over. The reveal shaders start from from rather than a blank
// screen, or the screen shaded for burn, when it has cells. Returns
// ok=false when name does not match any known shader.
func namedShader(
	name string, defAttr term.Attributes, fc component.FrameCharSet, from shader.Snapshot,
) (shader.Shader, bool) {
	switch name {
	case "blaze":
		return glslshader.Blaze(glslshader.DefaultBlazeParams()), true
	case "blazeBlue":
		params := glslshader.DefaultBlazeParams()
		params.SwapRedBlue = true
		return glslshader.Blaze(params), true
	case "bomb":
		return shader.Bomb(shader.DefaultBombParams(), defAttr), true
	case "burn":
		params := shader.DefaultBurnParams()
		params.From = from
		return shader.Burn(params, defAttr), true
	case "embers":
		return glslshader.Embers(glslshader.DefaultEmbersParams(), defAttr), true
	case "incendium":
		return glslshader.Incendium(glslshader.DefaultIncendiumParams(), defAttr), true
	case "flames":
		return glslshader.Flames(glslshader.DefaultFlamesParams(), defAttr), true
	case "inferno":
		return glslshader.Inferno(glslshader.DefaultInfernoParams()), true
	case "infernoBlue":
		params := glslshader.DefaultInfernoParams()
		params.SwapRedBlue = true
		return glslshader.Inferno(params), true
	case "nop":
		return shader.Nop(), true
	case "pulse":
		return shader.Pulse(shader.DefaultPulseParams(), defAttr), true
	case "shine":
		return glslshader.Shine(glslshader.DefaultShineParams(), defAttr), true
	case "shineFrame":
		return glslshader.ShineFrame(glslshader.DefaultShineFrameParams(fc), defAttr), true
	case "pulseFrame":
		return glslshader.PulseFrame(glslshader.DefaultPulseFrameParams(fc), defAttr), true
	case "radarFrame":
		return glslshader.RadarFrame(glslshader.DefaultRadarFrameParams(fc), defAttr), true
	case "grayFade":
		return shader.GrayFade(shader.DefaultGrayFadeParams(), defAttr), true
	case "beams":
		params := shader.DefaultBeamsParams()
		params.From = from
		return shader.Beams(params, defAttr), true
	case "binaryPath":
		params := shader.DefaultBinaryPathParams()
		params.From = from
		return shader.BinaryPath(params, defAttr), true
	case "crumble":
		return shader.Crumble(shader.DefaultCrumbleParams(), defAttr), true
	case "decrypt":
		params := shader.DefaultDecryptParams()
		params.From = from
		return shader.Decrypt(params, defAttr), true
	case "expand":
		params := shader.DefaultExpandParams()
		params.From = from
		return shader.Expand(params, defAttr), true
	case "matrix":
		params := shader.DefaultMatrixParams()
		params.From = from
		return shader.Matrix(params, defAttr), true
	case "middleOut":
		params := shader.DefaultMiddleOutParams()
		params.From = from
		return shader.MiddleOut(params, defAttr), true
	case "pour":
		params := shader.DefaultPourParams()
		params.From = from
		return shader.Pour(params, defAttr), true
	case "print":
		params := shader.DefaultPrintParams()
		params.From = from
		return shader.Print(params, defAttr), true
	case "rain":
		params := shader.DefaultRainParams()
		params.From = from
		return shader.Rain(params, defAttr), true
	case "rings":
		return shader.Rings(shader.DefaultRingsParams(), defAttr), true
	case "slide":
		params := shader.DefaultSlideParams()
		params.From = from
		return shader.Slide(params, defAttr), true
	case "spotlights":
		return shader.Spotlights(shader.DefaultSpotlightsParams(), defAttr), true
	case "thunderstorm":
		return shader.Thunderstorm(shader.DefaultThunderstormParams(), defAttr), true
	case "unstable":
		return shader.Unstable(shader.DefaultUnstableParams(), defAttr), true
	case "vhsTape":
		return shader.VHSTape(shader.DefaultVHSTapeParams(), defAttr), true
	}
	return nil, false
}

func (r *shaderRunner) init(
	root tui.Handler,
	interrupter term.Interrupter,
	defAttr term.Attributes,
	shutdownShaderCfg shutdownShaderConfig,
	loadingShaderCfg loadingShaderConfig,
	openShaderCfg openShaderConfig,
	fc component.FrameCharSet,
) {
	r.Handler = root
	r.interrupter = interrupter
	r.defAttr = defAttr
	r.shutdownShaderCfg = shutdownShaderCfg
	r.loadingShaderCfg = loadingShaderCfg
	r.openShaderCfg = openShaderCfg
	r.builtInLoadingShaderCfg = loadingShaderCfg
	r.builtInOpenShaderCfg = openShaderCfg
	r.fc = fc
	r.now = time.Now

	// Initialize zero shader so we can treat field always as non-nil.
	//
	// Some duration > 0 is passed so the r.shader.done stays true,
	// that's something that happens after rendering any shader and
	// allows us to only use one variable (c.done) to determine if a
	// shader is running or not.
	r.shader = shader.New(r.Handler, shader.Nop(), r.interrupter, defaultShaderFPS, 100*time.Millisecond)
}

// setAnimations plays the loading and open shaders of a, over the host's
// that init was given, from the next workspace that loads on, and a's
// screensaver from the next idle timeout on. What plays already plays on
// as it was.
func (r *shaderRunner) setAnimations(a ideAnimations) {
	r.loadingShaderCfg = a.loadingShader(r.builtInLoadingShaderCfg)
	r.openShaderCfg = a.openShader(r.builtInOpenShaderCfg)
	r.fc = a.fc
	r.setScreensaver(a.screensaver)
}

// setScreensaver plays cfg's shaders as the screensaver once the idle
// timeout of cfg has passed since the last input, from its first shader.
// A screensaver that plays already plays on until input stops it.
func (r *shaderRunner) setScreensaver(cfg screensaverConfig) {
	r.screensaverCfg = cfg
	r.screensaverNext = 0
	if !r.screensaverEnabled() || r.closed {
		return
	}
	// A timer that fired already has scheduled checkIdle, which reads
	// cfg.
	if r.idleArmed && r.idleTimer != nil && r.idleTimer.Stop() {
		r.idleArmed = false
	}
	if !r.idleArmed && len(cfg.shaders) > 0 {
		r.armIdle(max(0, cfg.idleTimeout-r.now().Sub(r.lastInput)))
	}
}

// enableScreensaver starts counting idle time toward the screensaver of
// screensaverCfg, which plays once it has shaders. afterFunc runs a
// function after a duration, and scheduleFn runs one on the event loop.
func (r *shaderRunner) enableScreensaver(
	afterFunc func(time.Duration, func()) *time.Timer, scheduleFn func(func()) bool,
) {
	r.afterFunc = afterFunc
	r.scheduleFn = scheduleFn
	r.lastInput = r.now()
	if len(r.screensaverCfg.shaders) > 0 {
		r.armIdle(r.screensaverCfg.idleTimeout)
	}
}

func (r *shaderRunner) screensaverEnabled() bool {
	return r.afterFunc != nil
}

func (r *shaderRunner) armIdle(d time.Duration) {
	r.idleArmed = true
	r.idleTimer = r.afterFunc(d, func() {
		debug.CapturePanicReport(func() { r.scheduleFn(r.checkIdle) })
	})
}

// checkIdle starts the screensaver if there was no input for the idle
// timeout and no other shader is playing, and otherwise checks again
// later. It runs on the event loop.
func (r *shaderRunner) checkIdle() {
	r.idleArmed = false
	cfg := r.screensaverCfg
	if r.closed || len(cfg.shaders) == 0 {
		return
	}
	if idle := r.now().Sub(r.lastInput); idle < cfg.idleTimeout {
		r.armIdle(cfg.idleTimeout - idle)
		return
	}
	if !r.shader.Done() {
		r.armIdle(cfg.idleTimeout)
		return
	}
	r.playScreensaver()
	r.screensaver = r.shader
}

// playScreensaver plays the next of the configured shaders, so that
// screensavers take turns through them. A Kage program shows the screen
// as it is where it cannot run, unless its fallback names a cell shader
// to play instead.
func (r *shaderRunner) playScreensaver() {
	cfg := r.screensaverCfg
	spec := cfg.shaders[r.screensaverNext]
	r.screensaverNext = (r.screensaverNext + 1) % len(cfg.shaders)
	if spec.kage == nil {
		r.runShader(r.screensaverShader(spec.name), cfg.fps, shaderloop.Duration)
		return
	}
	var fallback func() shader.Shader
	if spec.fallback != "" && !spec.noFallback {
		fallback = func() shader.Shader { return r.screensaverShader(spec.fallback) }
	}
	r.runKage(cfg.playKage(spec.kage.shader()), spec.kage.onError, cfg.fps, shaderloop.Duration, fallback)
}

// screensaverShader returns the cell shader called name played as a
// screensaver.
func (r *shaderRunner) screensaverShader(name string) shader.Shader {
	s, _ := namedShader(name, r.defAttr, r.fc, shader.Snapshot{})
	fadeIn, _ := showroomFades(name)
	return r.screensaverCfg.play(s, showroomCycle(name), fadeIn, r.defAttr)
}

// Handle satisfies tui.Handler. Input stops the screensaver and puts off
// the next one, and is then handled as usual.
func (r *shaderRunner) Handle(ev term.Event) (exit, handled bool) {
	if r.screensaverEnabled() && isUserInput(ev) {
		r.lastInput = r.now()
		if r.shader == r.screensaver {
			r.cancel()
		}
		r.screensaver = nil
		if !r.idleArmed && len(r.screensaverCfg.shaders) > 0 {
			r.armIdle(r.screensaverCfg.idleTimeout)
		}
	}
	return r.Handler.Handle(ev)
}

func isUserInput(ev term.Event) bool {
	switch ev.Type {
	case term.EventKey, term.EventMouse, term.EventPasteStart, term.EventPasteEnd:
		return true
	}
	return false
}

// play replaces what plays with a.
func (r *shaderRunner) play(a animation) {
	_ = r.shader.Close()
	r.shader = a
	r.shader.Resize(r.width, r.height)
}

func (r *shaderRunner) runShader(s shader.Shader, fps int, duration time.Duration) {
	r.play(shader.New(r.Handler, s, r.interrupter, fps, duration))
}

// runKage plays sh, a Kage program's, over the screen as newKage does.
func (r *shaderRunner) runKage(
	sh gshader.Shader, onError func(error), fps int, duration time.Duration, fallback func() shader.Shader,
) {
	r.play(newKage(r.Handler, r.interrupter, sh, onError, fps, duration, fallback))
}

// newKage returns what plays sh, a Kage program's, over screen at fps for
// duration, reporting its errors to onError as it runs. Where it cannot
// run, it plays the cell shader that fallback makes instead, from the
// first frame that shows it, or shows screen as it is when fallback is
// nil.
func newKage(
	screen tui.Component, interrupter term.Interrupter, sh gshader.Shader, onError func(error),
	fps int, duration time.Duration, fallback func() shader.Shader,
) *gshader.Component {
	cfg := gshader.Config{FPS: fps, Duration: duration, Interrupter: interrupter, OnError: onError}
	if fallback != nil {
		cfg.Fallback = shader.NewLazy(func() *shader.Component {
			// The Kage program's component resizes the screen.
			return shader.New(resizedElsewhere{screen}, fallback(), interrupter, fps, duration)
		})
	}
	return gshader.New(screen, sh, cfg)
}

// captureOpenShaderCells keeps the screen as it shows for the open shader
// to start from. It keeps nothing unless the loading shader plays: only the
// end of a load starts the open shader, and the capture costs a draw.
func (r *shaderRunner) captureOpenShaderCells() {
	if !r.isLoading || r.width <= 0 || r.height <= 0 || r.Handler == nil {
		r.openShaderCells = nil
		r.openShaderImages = nil
		return
	}
	// The open shader picks up from where the loading shader got, which
	// stopLoading applies to the screen for the built-in gray fade alone.
	var screen tui.Component = r.Handler
	if _, gray := r.loadingShaderInst.(*shader.GrayFadeShader); !gray {
		screen = r.shader
	}
	// Drawn as on screen, so that it draws its pictures rather than what
	// it draws for writers without images, and the frames its shaders
	// showed rather than their fallbacks: the device that rendered them is
	// valid only during a draw, and this runs between draws.
	ctx := gshader.ContextWithReplay(cell.ContextWithPixelSize(context.Background(), r.pixelSize))
	buf := cell.NewBufferWriter(ctx, r.width, r.height)
	_ = buf.Clear(term.Attributes{})
	screen.Draw(buf)
	r.openShaderCells = term.CloneCells(buf.RawCells())
	r.openShaderImages = buf.Images()
}

func (r *shaderRunner) cancel() {
	r.runShader(shader.Nop(), defaultShaderFPS, 100*time.Millisecond)
}

// runInitShader runs the init shader, reporting false when there is none.
func (r *shaderRunner) runInitShader() bool {
	cfg := r.initShaderCfg
	if !cfg.plays() {
		return false
	}
	r.play(&wallpaperIntro{
		Component: r.Handler,
		now:       r.now,
		cfg: gshader.Config{
			FPS: cfg.fps, Duration: cfg.duration, Interrupter: r.interrupter, OnError: r.notifyError,
		},
	})
	return true
}

// The generator in each empty window owns its frames. Sharing only the
// clock keeps other panes and the chrome out of the animation.
type wallpaperIntro struct {
	tui.Component
	now func() time.Time
	cfg gshader.Config
}

type wallpaperIntroKey struct{}

type introWriter struct {
	term.Writer
	ctx context.Context
}

func (w introWriter) Context() context.Context { return w.ctx }

// WallpaperIntroFromContext returns the playback settings shared by the
// visible logos, or a zero config for the still wallpaper outside a run.
func WallpaperIntroFromContext(ctx context.Context) gshader.Config {
	cfg, _ := ctx.Value(wallpaperIntroKey{}).(gshader.Config)
	return cfg
}

func (i *wallpaperIntro) Draw(w term.Writer) {
	if i.cfg.Start.IsZero() {
		i.cfg.Start = i.now()
	}
	if !i.Done() {
		w = introWriter{w, context.WithValue(w.Context(), wallpaperIntroKey{}, i.cfg)}
	}
	i.Component.Draw(w)
}

func (i *wallpaperIntro) Done() bool {
	return !i.cfg.Start.IsZero() && i.now().Sub(i.cfg.Start) >= i.cfg.Duration
}

func (*wallpaperIntro) Close() error { return nil }

// runIntro runs the init shader, or, while the cover is up, once the
// cover is gone, when the screen shows.
func (r *shaderRunner) runIntro() {
	if r.cover != nil {
		r.introDue = true
		return
	}
	r.runInitShader()
}

// waitForImages plays the loading shader in place of the screen until
// done is closed, unless it is closed already or there is no loading
// shader.
func (r *shaderRunner) waitForImages(done <-chan struct{}) {
	if !r.loadingShaderCfg.plays() {
		return
	}
	select {
	case <-done:
		return
	default:
	}
	r.images = done
	r.coverOver = r.shader
	r.cover = newLoadingCover(r.interrupter, r.defAttr, r.loadingShaderCfg)
	r.cover.Resize(r.width, r.height)
}

// endCover takes the cover down for what it hid: a shader started under
// it, such as the loading shader of a workspace still opening, the intro
// that was due, or else the open shader revealing the screen from the
// cover, if the cover was seen, as it reveals a workspace that loaded.
func (r *shaderRunner) endCover() {
	cover := r.cover
	r.cover, r.images = nil, nil
	defer func() { _ = cover.Close() }()
	switch {
	case r.isLoading || (r.shader != r.coverOver && !r.shader.Done()):
	case r.introDue:
		r.introDue = false
		r.runInitShader()
	case cover.drawn() && r.openShaderCfg.plays():
		r.runOpenShader(cover.snapshot())
	}
}

func (r *shaderRunner) runShutdownShader() {
	r.runShader(
		r.shutdownShaderCfg.shader(r.defAttr),
		r.shutdownShaderCfg.fps,
		r.shutdownShaderCfg.duration)
}

// startLoading plays the loading shader, unless it plays already: the
// workspaces that open while others load share their transition.
func (r *shaderRunner) startLoading() {
	if r.isLoading {
		return
	}
	r.openShaderCells = nil
	r.openShaderImages = nil
	if !r.loadingShaderCfg.plays() {
		return
	}
	r.isLoading = true
	var a animation
	a, r.loadingShaderInst = r.loadingShaderCfg.play(r.Handler, r.interrupter, r.defAttr)
	r.play(a)
}

// stopLoading ends the loading shader with the open shader, from the
// screen captureOpenShaderCells kept. It does nothing unless the loading
// shader plays. A Kage program reads the screen it kept as imageSrc1.
func (r *shaderRunner) stopLoading() {
	if !r.isLoading {
		return
	}
	r.isLoading = false
	from := shader.Snapshot{Cells: r.openShaderCells, Images: r.openShaderImages}
	r.openShaderCells, r.openShaderImages = nil, nil
	if gf, ok := r.loadingShaderInst.(*shader.GrayFadeShader); ok {
		from.Desaturation = gf.Progress()
	}
	r.loadingShaderInst = nil
	if !r.openShaderCfg.plays() {
		r.cancel()
		return
	}
	r.runOpenShader(from)
}

// runOpenShader runs the open shader, which must play, revealing the
// screen from from. A Kage program reads from as imageSrc1.
func (r *shaderRunner) runOpenShader(from shader.Snapshot) {
	cfg := r.openShaderCfg
	duration := cmp.Or(max(0, cfg.duration), defaultOpenShaderDuration)
	if cfg.kage == nil {
		r.runShader(cfg.shader(r.defAttr, from), cfg.fps, duration)
		return
	}
	// Copied now, as the pictures on screen may be renderings of the
	// device, which are valid only until it renders them again.
	kept := from.Copied(r.defAttr)
	taken := gshader.Solid(term.ColorDefault)
	if len(kept.Cells) > 0 && len(kept.Cells[0]) > 0 {
		taken = gshader.Cells(&gshader.Snapshot{Cells: kept.Cells, Images: kept.Images}, term.NewImageID())
	}
	var fallback func() shader.Shader
	if cfg.shader != nil {
		fallback = func() shader.Shader {
			return cfg.shader(r.defAttr, shader.Snapshot{Cells: kept.Cells, Images: kept.Images})
		}
	}
	r.runKage(cfg.kage.shader(taken), cfg.kage.onError, cfg.fps, duration, fallback)
}

func (r *shaderRunner) Draw(w term.Writer) {
	r.pixelSize, _ = cell.PixelSizeFromContext(w.Context())
	// Checked as the screen is drawn, so that images that settle before
	// the first frame show no cover.
	if r.cover != nil {
		select {
		case <-r.images:
			r.endCover()
		default:
			r.cover.Draw(w)
			return
		}
	}
	r.shader.Draw(w)
}

func (r *shaderRunner) Resize(width, height int) {
	r.width = width
	r.height = height
	if r.cover != nil {
		r.cover.Resize(width, height)
	}
	r.shader.Resize(width, height)
}

func (r *shaderRunner) Close() error {
	r.closed = true
	if r.idleTimer != nil {
		r.idleTimer.Stop()
	}
	if r.cover != nil {
		_ = r.cover.Close()
		r.cover = nil
	}
	return r.shader.Close()
}

func wrapShaderCrossFadeInOut(
	sh shader.Shader, fadeInPerc, fadeOutPerc float64,
	defaultAttr term.Attributes,
) shader.Shader {
	return shader.TransitionCrossFade(
		shader.TransitionCrossFadeParams{
			ChangeAtPerc: fadeInPerc,
			OverlapPerc:  fadeInPerc,
		},
		defaultAttr,
		shader.Nop(),
		shader.TransitionCrossFade(
			shader.TransitionCrossFadeParams{
				ChangeAtPerc: 1.0 - fadeOutPerc,
				OverlapPerc:  fadeOutPerc,
			},
			defaultAttr,
			sh,
			shader.Nop(),
		),
	)
}
