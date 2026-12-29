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
	"context"
	"slices"
	"time"

	"github.com/unstablebuild/rune-go-sdk/api/config"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/term"
	"unstable.build/rune/cmd/rune-agent/dialogue/dialoguetui"
	"unstable.build/rune/internal/browser"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/notifications"
	"unstable.build/rune/internal/component/template"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/handler"
	"unstable.build/rune/internal/ide/idestatus"
	"unstable.build/rune/internal/text"
)

// hudStyle is what a HUD reload re-applies to a running workspace.
type hudStyle struct {
	browser browser.Style
	// commandPromptFrame is nil when command.frame_charset is not set,
	// which draws the command prompt with the window frame charset.
	commandPromptFrame     *component.FrameCharSet
	commandPromptSeparator tcomponent.SeparatorCharSet
	// commandPromptShader plays over the command prompts opened from
	// then on.
	commandPromptShader commandPromptShaderConfig
	// loadingDiffview plays while the reviews load from then on.
	loadingDiffview loadingCardConfig
	// pendingTab plays over the tabs that wait for their extension,
	// those that wait already and those opened from then on.
	pendingTab       handler.TabEffect
	pendingTabReveal pendingTabRevealConfig
	// commandOverlay colours the command prompts opened from then on,
	// and whether they show the manual and progress hints.
	commandOverlay text.CommandOverlayConfig
	statusBar      text.StatusBarStyle
	bellSound      string
	notifications  notifications.Style
	// notifyStatus applies to every workspace, from the user's config
	// alone.
	notifyStatus idestatus.NotifyConfig
	// workspaceBar applies to every workspace, from the user's config
	// alone.
	workspaceBar workspaceBarStyle
	// statusInbox applies to every workspace, from the user's config
	// alone.
	statusInbox idestatus.InboxStyle
}

// workspaceBarStyle is how the workspace bar looks and sounds: the tab
// colours of the browser's tab bar, with a highlight character, images,
// sounds and an effect over working tabs of its own.
type workspaceBarStyle struct {
	focusTabAttr        term.Attributes
	nonFocusTabAttr     term.Attributes
	focusTabIconAttr    term.Attributes
	nonFocusTabIconAttr term.Attributes
	highlightAttr       term.Attributes
	hoverAttr           term.Attributes
	// highlightChar is 0 when the bar draws no highlight character.
	highlightChar rune
	images        browser.TabImages
	highlight     tcomponent.LineGraphics
	sounds        handler.TabSounds
	activeTab     handler.TabEffect
}

// imageURIs returns, sorted and once each, the URI of every image the
// frames, scroll bars, window bar, window backgrounds, command prompt,
// prompt buttons, tab bars, notifications and status inbox of s name.
func (s hudStyle) imageURIs() []string {
	wm := s.browser.WindowManager
	var uris []string
	frame := func(cs component.FrameCharSet) {
		g := cs.Graphics
		uris = append(uris, g.TopLeft, g.TopRight, g.BottomLeft, g.BottomRight,
			g.HorizontalTop, g.HorizontalBottom, g.VerticalLeft, g.VerticalRight)
	}
	scrollBar := func(cs component.ScrollBarCharSet) {
		uris = append(uris, cs.Graphics.Top, cs.Graphics.Middle, cs.Graphics.Bottom)
	}
	frame(wm.FrameCharSet)
	frame(wm.FocusFrameCharSet)
	if wm.FloatingFrameCharSet != nil {
		frame(*wm.FloatingFrameCharSet)
	}
	if wm.FocusFloatingFrameCharSet != nil {
		frame(*wm.FocusFloatingFrameCharSet)
	}
	frame(s.browser.FrameUnionCharSet.FrameCharSet)
	if s.commandPromptFrame != nil {
		frame(*s.commandPromptFrame)
	}
	frame(s.notifications.FrameCharSet)
	progress := s.notifications.ProgressRunes.Graphics
	uris = append(uris, progress.Start, progress.Current, progress.CurrentTip,
		progress.Remain, progress.End)
	scrollBar(wm.ScrollBarCharSet)
	scrollBar(wm.ScrollBarHoverCharSet)
	if wm.FocusScrollBarCharSet != nil {
		scrollBar(*wm.FocusScrollBarCharSet)
	}
	if wm.FocusScrollBarHoverCharSet != nil {
		scrollBar(*wm.FocusScrollBarHoverCharSet)
	}
	uris = append(uris, wm.Background.Graphics.URIs()...)
	if wm.FocusBackground != nil {
		uris = append(uris, wm.FocusBackground.Graphics.URIs()...)
	}
	bar, sep := wm.WindowBarCharSet.Graphics, s.commandPromptSeparator.Graphics
	uris = append(uris, bar.Left, bar.Horizontal, bar.Right, sep.Left, sep.Horizontal, sep.Right)
	if wm.FocusWindowBarCharSet != nil {
		g := wm.FocusWindowBarCharSet.Graphics
		uris = append(uris, g.Left, g.Horizontal, g.Right)
	}
	buttons := func(images browser.PromptImages) {
		for _, b := range []browser.PromptButtonImage{
			images.Idle, images.Selected, images.Hover, images.Pressed,
		} {
			uris = append(uris, b.URIs()...)
		}
	}
	buttons(s.browser.Prompt.Images)
	for _, tabs := range []browser.TabImages{s.browser.Tabs.Images, s.workspaceBar.images} {
		buttons(tabs.PromptImages)
		uris = append(uris, tabs.FocusWindow.URIs()...)
	}
	uris = append(uris, s.browser.Tabs.HighlightGraphics.URIs()...)
	uris = append(uris, s.workspaceBar.highlight.URIs()...)
	inboxes := []idestatus.InboxStyle{s.statusInbox}
	if s.statusInbox.Focus != nil {
		inboxes = append(inboxes, *s.statusInbox.Focus)
	}
	for _, inbox := range inboxes {
		buttons(inbox.Images)
		uris = append(uris, inbox.MarkerGraphics.URIs()...)
		uris = append(uris, inbox.ProgressBarGraphics.URIs()...)
	}
	slices.Sort(uris)
	uris = slices.Compact(uris)
	return slices.DeleteFunc(uris, func(uri string) bool { return uri == "" })
}

// statusBarImages returns the images of the editor status bar layout of
// s, in layout order, then those of its focus layout.
func (s hudStyle) statusBarImages() []template.Image {
	var ret []template.Image
	layouts := [][]text.StatusBarComponent{s.statusBar.Layout}
	if s.statusBar.Focus != nil {
		layouts = append(layouts, s.statusBar.Focus.Layout)
	}
	for _, layout := range layouts {
		for _, comp := range layout {
			if comp.Type == text.StatusBarImage {
				ret = append(ret, comp.Image)
			}
		}
	}
	return ret
}

// hudImages returns, once each, the images of the HUD of c whose style is
// s: those s names, those of the quick menu and those of the agent
// chats. An image named with several TTLs takes the shortest. It must
// run on the goroutine that owns c, as reading c records its errors.
func (c ideConfig) hudImages(s hudStyle) []imageuri.Spec {
	var specs []imageuri.Spec
	add := func(uri string, ttl time.Duration) {
		specs = append(specs, imageuri.Spec{URI: uri, TTL: ttl})
	}
	for _, uri := range s.imageURIs() {
		add(uri, template.DefaultImageTTL)
	}
	for _, img := range s.statusBarImages() {
		add(img.URI, img.TTL)
	}
	for _, button := range QuickMenuButtons(config.MapConfig(c.cfg)) {
		add(button.Sprite.Idle, template.DefaultImageTTL)
		add(button.Sprite.Hover, template.DefaultImageTTL)
		add(button.Sprite.Pressed, template.DefaultImageTTL)
	}
	specs = append(specs, dialoguetui.StyleImages(c.agentChatConfig())...)
	return uniqueImages(specs)
}

// uniqueImages returns specs once each by URI, in the order they first
// appear, each with the shortest TTL it is named with, and without those
// that name no URI.
func uniqueImages(specs []imageuri.Spec) []imageuri.Spec {
	at := make(map[string]int, len(specs))
	ret := make([]imageuri.Spec, 0, len(specs))
	for _, s := range specs {
		if s.URI == "" {
			continue
		}
		if i, ok := at[s.URI]; ok {
			ret[i].TTL = min(ret[i].TTL, s.TTL)
			continue
		}
		at[s.URI] = len(ret)
		ret = append(ret, s)
	}
	return ret
}

// prefetchImages loads specs into images, and returns a channel closed
// once they have settled, timeout passed or ctx ended. The loads outlive
// the wait.
func prefetchImages(
	ctx context.Context, images *imageuri.Cache, specs []imageuri.Spec, timeout time.Duration,
) <-chan struct{} {
	done := make(chan struct{})
	if len(specs) == 0 {
		close(done)
		return done
	}
	go debug.CapturePanicReport(func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		images.Prefetch(ctx, specs)
	})
	return done
}

// HUD holds what IDE.LoadHUD read from the config file for ApplyHUD to
// install: the keys of window frames, scroll bars, floating window bars,
// frame unions, the command prompt frame, separator, colours, manual and
// animation, prompt buttons, the tab bars and the effects over their
// working tabs, the editor status bar, the wallpaper, the terminal bell,
// notifications, the program status notifications and inbox, the loading
// and open workspace animations and the screensaver, and the images they
// name, and the config extensions fetch.
type HUD struct {
	// load orders HUDs by when their load started.
	load uint64
	base hudStyle
	// animations are the IDE's, from the user's config alone.
	animations ideAnimations
	// workspaces holds, by URI, the style of the workspaces whose own
	// config overlays the user's.
	workspaces map[string]hudStyle
	// skip holds the workspaces whose overlay failed to decode, which
	// keep their style.
	skip map[string]struct{}
	// images are the images of every style, read again, for applyHUD to
	// install.
	images     imageuri.Refreshed
	configErrs map[string]error
	// cfg is the user's config the HUD was read from.
	cfg map[string]any
	// workspaceCfgs holds, by URI, the config of the workspaces in
	// workspaces: the user's with their own overlaid.
	workspaceCfgs map[string]map[string]any
}

// Config returns the user's config h was read from, without the config
// of any workspace. Its errors are reported when h is applied.
func (h *HUD) Config() config.Config {
	return config.MapConfig(h.cfg)
}
