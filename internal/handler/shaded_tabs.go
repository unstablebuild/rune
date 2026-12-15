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

package handler

import (
	"image"
	"io"
	"slices"
	"time"

	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/component/gshader"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/component/shader/shaderloop"
)

var _ tui.Handler = (*ShadedTabs)(nil)

// TabEffect is the effect a ShadedTabs runs over its active tabs.
type TabEffect struct {
	// Shader names an effect from shaderloop.Names. An empty or unknown
	// name leaves the bar unshaded, but for Kage.
	Shader string
	// Kage, when set, runs over each active tab in place of the effect
	// Shader names, which plays instead where Kage cannot: without a
	// device to run it, as in a terminal, and once it fails. A run of
	// Kage lasts Loop, and plays over and over. It sees the tab's box, as
	// Tabs.TabBox returns it, and Outset cells around it, and reads where
	// the box lies as the uniform Tab.
	Kage gshader.Shader
	// Outset is how many cells past each side of an active tab a run of
	// Kage reaches, within the bar. Where two active tabs are close, each
	// reaches no further than half way to the other. With Kage, the bar
	// keeps Outset cells free before its first tab and after its last, so
	// that the tabs at its ends have as much room as the others.
	Outset int
	// OnError reports the errors of Kage as it runs.
	OnError func(error)
	// FPS and Loop tune the effect; zero values fall back to
	// shaderloop.DefaultFPS and shaderloop.DefaultLoop.
	FPS  int
	Loop time.Duration
	// Params tunes the colour and strength of the effects that blend
	// text toward a colour.
	Params shaderloop.Params
}

// padding returns how many cells the bar keeps free at its ends for e.
func (e TabEffect) padding() int {
	if e.Kage == nil {
		return 0
	}
	return e.Outset
}

// ShadedTabsConfig configures the effect a ShadedTabs runs.
type ShadedTabsConfig struct {
	TabEffect
	// DefAttr resolves term.ColorDefault cells for the effect.
	DefAttr term.Attributes
	// Interrupter drives the animation. Without one the bar is never
	// shaded.
	Interrupter term.Interrupter
	// Active returns the indices of the tabs to shade. It is called on
	// every frame, so the shaded cells follow tabs as they are added,
	// removed, moved or resized.
	Active func() []int
}

// ShadedTabs runs a continuous shader over the labels of some of its
// Tabs while SetRunning(true) is in effect. Everything other than Draw
// and Resize goes straight to the Tabs.
type ShadedTabs struct {
	*Tabs
	config ShadedTabsConfig
	// shader is the *shader.Component of the effect, or the
	// *gshader.Component of Kage, nil while the effect is stopped.
	shader interface {
		tui.Component
		io.Closer
	}
	width, height int
}

// NewShadedTabs wraps tabs so their active labels can be shaded. With
// config.Kage, it pads the ends of tabs as config.Outset tells.
func NewShadedTabs(tabs *Tabs, config ShadedTabsConfig) *ShadedTabs {
	if config.Kage != nil {
		tabs.SetPadding(config.padding())
	}
	return &ShadedTabs{Tabs: tabs, config: config}
}

// Running reports whether the effect is running.
func (s *ShadedTabs) Running() bool {
	return s.shader != nil
}

// SetDefAttr sets the attributes that resolve term.ColorDefault cells
// for the effect from the next time it starts.
func (s *ShadedTabs) SetDefAttr(attr term.Attributes) {
	s.config.DefAttr = attr
}

// SetEffect stops the effect, which is e from the next time it starts,
// and pads the ends of the tabs for e as NewShadedTabs does.
func (s *ShadedTabs) SetEffect(e TabEffect) {
	s.SetRunning(false)
	s.config.TabEffect = e
	s.SetPadding(e.padding())
}

// SetRunning starts or stops the effect. It reports whether the state
// changed, so callers can repaint only on the transition. Starting is a
// no-op without a known shader name or Kage, or without an interrupter.
func (s *ShadedTabs) SetRunning(running bool) bool {
	if running == s.Running() {
		return false
	}
	if !running {
		_ = s.shader.Close()
		s.shader = nil
		return true
	}
	if s.config.Interrupter == nil || s.config.Active == nil {
		return false
	}
	fps, loop := s.config.FPS, s.config.Loop
	if fps <= 0 {
		fps = shaderloop.DefaultFPS
	}
	if loop <= 0 {
		loop = shaderloop.DefaultLoop
	}
	inner, ok := shaderloop.New(s.config.Shader, s.config.DefAttr, s.config.Params, loop)
	cells := func() *shader.Component {
		return shader.New(s.Tabs, shader.Regions(inner, s.activeRects),
			s.config.Interrupter, fps, shaderloop.Duration)
	}
	switch {
	case s.config.Kage != nil:
		cfg := gshader.Config{
			FPS: fps, Duration: shaderloop.Duration,
			Interrupter: s.config.Interrupter, OnError: s.config.OnError,
		}
		if ok {
			cfg.Fallback = shader.NewLazy(cells)
		}
		frames := max(1, int(loop*time.Duration(fps)/time.Second))
		s.shader = gshader.New(s.Tabs,
			gshader.Period(gshader.Regions(s.config.Kage, s.activeRegions), frames), cfg)
	case ok:
		s.shader = cells()
	default:
		return false
	}
	s.shader.Resize(s.width, s.height)
	return true
}

func (s *ShadedTabs) activeRects() []shader.Rect {
	active := s.config.Active()
	rects := make([]shader.Rect, 0, len(active))
	for _, idx := range active {
		offset, width, ok := s.TabShadeRect(idx)
		if !ok {
			continue
		}
		rects = append(rects, shader.Rect{Offset: offset, Width: width, Height: 1})
	}
	return rects
}

// activeRegions returns where Kage runs, in the order of the bar, none
// of them over another.
func (s *ShadedTabs) activeRegions() []gshader.Region {
	active := s.config.Active()
	bar := image.Rect(0, 0, s.width, s.height)
	regions := make([]gshader.Region, 0, len(active))
	for _, idx := range active {
		box, ok := s.TabBox(idx)
		if !ok {
			continue
		}
		regions = append(regions, gshader.Region{
			Rect: box.Inset(-s.config.Outset).Intersect(bar), Tab: box,
		})
	}
	slices.SortFunc(regions, func(a, b gshader.Region) int { return a.Tab.Min.X - b.Tab.Min.X })
	for i := 1; i < len(regions); i++ {
		left, right := &regions[i-1], &regions[i]
		half := (left.Tab.Max.X + right.Tab.Min.X) / 2
		left.Rect.Max.X = min(left.Rect.Max.X, half)
		right.Rect.Min.X = max(right.Rect.Min.X, half)
	}
	return regions
}

// Draw satisfies tui.Component.
func (s *ShadedTabs) Draw(w term.Writer) {
	if s.shader != nil {
		s.shader.Draw(w)
		return
	}
	s.Tabs.Draw(w)
}

// Resize satisfies tui.Component.
func (s *ShadedTabs) Resize(width, height int) {
	s.width, s.height = width, height
	if s.shader != nil {
		s.shader.Resize(width, height)
		return
	}
	s.Tabs.Resize(width, height)
}
