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

package browser

import (
	"slices"

	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/term"
)

// previewPromptColumns is how many options a preview prompt makes room
// for side by side, so that many options wrap onto rows rather than ask
// for a row wider than the screen.
const previewPromptColumns = 4

// previewPrompt reports the option the keyboard or the pointer is on.
// handler.Prompt keeps the option it highlights to itself, so this
// follows it from the events passed on, mirroring handleOptionsKey and
// handleMouse of a prompt without a HoverAttr.
type previewPrompt struct {
	*handler.Prompt
	// probe holds previewPromptColumns copies of the widest option, so
	// its width is that of a row of them under the message.
	probe   *handler.Prompt
	n       int
	focus   int
	onFocus func(idx int)
}

func newPreviewPrompt(cfg handler.PromptConfig, onFocus func(idx int)) *previewPrompt {
	probe := cfg
	probe.Options = slices.Repeat([]string{widestOption(cfg.Options)},
		min(len(cfg.Options), previewPromptColumns))
	probe.OptionBindings = nil
	probe.PromptHandler = handler.NopPromptHandler()
	return &previewPrompt{
		Prompt:  handler.NewPrompt(cfg),
		probe:   handler.NewPrompt(probe),
		n:       len(cfg.Options),
		onFocus: onFocus,
	}
}

func widestOption(options []string) string {
	var widest string
	most := -1
	for _, opt := range options {
		width := 0
		for _, row := range term.StringToCells(opt) {
			width = max(width, len(row))
		}
		if width > most {
			widest, most = opt, width
		}
	}
	return widest
}

// Dimensions satisfies Floating.
func (p *previewPrompt) Dimensions() (int, int) {
	width, _ := p.probe.Dimensions()
	return width, p.Height(width)
}

// Handle satisfies tui.Handler.
func (p *previewPrompt) Handle(ev term.Event) (exit, handled bool) {
	if focus := p.focusAfter(ev); focus != p.focus {
		p.focus = focus
		p.onFocus(focus)
	}
	return p.Prompt.Handle(ev)
}

func (p *previewPrompt) focusAfter(ev term.Event) int {
	switch ev.Type {
	case term.EventMouse:
		if at := p.OptionAt(ev.MouseX, ev.MouseY); at >= 0 {
			return at
		}
	case term.EventKey:
		left := ev.Mod == term.ModCtrl && ev.Ch == 'h' || ev.Mod == 0 && ev.Key == term.KeyArrowLeft
		right := ev.Mod == term.ModCtrl && ev.Ch == 'l' || ev.Mod == 0 && ev.Key == term.KeyArrowRight
		switch {
		case left && p.focus > 0:
			return p.focus - 1
		case right && p.focus < p.n-1:
			return p.focus + 1
		}
	}
	return p.focus
}
