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

package dialoguetui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/iterator"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/cell"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/markdown"
	"unstable.build/rune/internal/component/shader"
	"unstable.build/rune/internal/component/shader/glslshader"
	"unstable.build/rune/internal/component/shader/timeshader"
	"unstable.build/rune/internal/debug"
	mdhandler "unstable.build/rune/internal/handler/markdown"
	"unstable.build/rune/internal/text/standard"
)

// reasoningEntry tracks a finalized reasoning node for toggling visibility.
type reasoningEntry struct {
	node *component.ListNode  // position in messages list
	comp component.Responsive // the real reasoning component (for restore)
}

// completionList is the '#' context completion overlay drawn between the
// messages region and the attachment strip.
type completionList interface {
	tui.Component
	// InputHeight reports the rows taken by the list's own search bar,
	// which is clipped away so the compose box shows the query instead.
	InputHeight() int
}

// completionMaxRows caps the completion band so it cannot swallow the
// whole messages region.
const completionMaxRows = 10

const (
	completionRadarFPS      = 30
	completionRadarDuration = 24 * time.Hour
	completionRadarLoop     = 1200 * time.Millisecond
	// Wider than the radar default. The wedge fades to nothing at both
	// edges, so with a sweep this neutral a narrow one barely registers;
	// a broad wedge keeps enough of the frame lit to read as motion.
	completionRadarAngularWidth = 0.7
)

type loadingFrame struct {
	mu            sync.Mutex
	root          tui.Component
	shader        *shader.Component
	width, height int
}

func (f *loadingFrame) Draw(w term.Writer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.shader != nil {
		f.shader.Draw(w)
		return
	}
	f.root.Draw(w)
}

func (f *loadingFrame) Resize(width, height int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.width, f.height = width, height
	if f.shader != nil {
		f.shader.Resize(width, height)
		return
	}
	f.root.Resize(width, height)
}

func (f *loadingFrame) setLoading(
	loading bool, frame *handler.Frame, radarColor term.Color,
	interrupter term.Interrupter,
) {
	f.mu.Lock()
	if loading == (f.shader != nil) {
		f.mu.Unlock()
		return
	}
	var closing *shader.Component
	if loading {
		params := completionRadarParams(frame.FrameCharSet, radarColor)
		frameAttr := frame.Attributes
		if frameAttr.Fg == term.ColorDefault {
			frameAttr.Fg = term.ColorWhite
		}
		inner := glslshader.RadarFrame(params, frameAttr)
		cycles := int(completionRadarDuration / completionRadarLoop)
		f.shader = shader.New(f.root, timeshader.Loop(inner, cycles),
			interrupter, completionRadarFPS, completionRadarDuration)
		f.shader.Resize(f.width, f.height)
	} else {
		closing = f.shader
		f.shader = nil
	}
	f.mu.Unlock()
	if closing != nil {
		_ = closing.Close()
	}
}

// completionRadarParams builds the radar-frame parameters for the compose
// box shader, overriding the built-in sweep color only when a color is
// configured.
func completionRadarParams(
	charSet component.FrameCharSet, radarColor term.Color,
) glslshader.RadarFrameParams {
	params := glslshader.DefaultRadarFrameParams(charSet)
	params.AngularWidth = completionRadarAngularWidth
	if radarColor != term.ColorDefault {
		params.Color = radarColor
	}
	return params
}

// Component implements a dialogue tui.Component.
type Component struct {
	cfg          ComponentConfig
	messages     component.ResponsiveList
	spanMessages component.Span
	box          *handler.Frame
	// boxGraphics draws the images of the compose box frame. It is nil
	// until the frame names one.
	boxGraphics *tcomponent.FrameGraphics
	// boxMasks paints the inside of the lines of boxGraphics' images.
	boxMasks   tcomponent.FrameMasks
	loadingBox loadingFrame
	input      Input
	height     int
	width      int

	// layout: the viewport is split vertically between the messages region
	// (top, full width) and the compose box (bottom, horizontally centered
	// according to cfg.InputRowColumns). See relayout.
	msgArea component.Virtual[tui.Component]
	boxArea component.Virtual[tui.Component]
	// attachArea is a single-row strip between the two, shown only while
	// there are pending attachments.
	attachArea  component.Virtual[tui.Component]
	attachTabs  tcomponent.Tabs
	attachments []Attachment
	// barArea is the status bar's dedicated bottom row. It is empty
	// when the bar is disabled.
	barArea   component.Virtual[tui.Component]
	statusBar *StatusBar
	// barState is what the status bar reports. It is kept while the bar
	// is disabled, so that enabling it again shows the chat as it is.
	barState StatusBarState
	// shadedBar wraps the status bar so a configured effect can run
	// over it for as long as a turn does.
	shadedBar *shadedBar
	// otherBar is the status bar of the style not drawn while
	// ComponentConfig.Focus has one of its own, which is nil when that
	// style disables it, and otherShaded the effect over it. They swap
	// with statusBar and shadedBar as the chat takes and loses the focus.
	otherBar    *StatusBar
	otherShaded *shadedBar
	// focused is whether the chat is drawn with ComponentConfig.Focus.
	focused bool
	// nextKey allocates draft-local attachment keys. It only ever
	// advances, so removing a chip never hands its key to a later
	// attachment and re-targets a stale inline link.
	nextKey AttachmentKey
	// completion is the '#' completion overlay, nil when closed. It is
	// drawn directly rather than through a Virtual so its own search bar
	// can be clipped out of the band.
	completion     completionList
	completionRows int
	completionPos  term.Coordinates
	// layoutBoxH and layoutMsgH are the compose box height and the total
	// messages content height observed at the last relayout. A change in
	// either means the regions must be resized again; this makes the layout
	// self-correcting without every content mutator having to opt in.
	layoutBoxH int
	layoutMsgH int

	// streamed reasoning
	reasoningMsg  strings.Builder
	reasoningTail *component.ListNode
	// reusable markdown component/handler for the current reasoning stream
	reasoningTailMd      *markdown.Component
	reasoningTailHandler *mdhandler.Handler
	// streamed receives
	msg         strings.Builder
	tail        *component.ListNode
	tailMd      *markdown.Component // reusable markdown component
	tailHandler *mdhandler.Handler  // reusable handler wrapping tailMd
	// tool call tracking via Turn
	currentTurn *Turn
	turnNode    *component.ListNode
	// heldChildren are the events nested under a tool call that no turn
	// shows yet, by the ID of that call. A sub-agent's events reach the
	// chat on another goroutine than the call that runs it, so they can
	// overtake it.
	heldChildren map[string][]MessageEvent

	// reasoning visibility toggle
	reasoningVisible    bool                 // true = reasoning shown (default true)
	reasoningEntries    []reasoningEntry     // finalized reasoning entries
	reasoningStreamComp component.Responsive // comp for the current streaming entry
	reasoningAnnotation *component.ListNode  // annotation node ("ctrl-o to ...")

	// collapse mode for tool turns
	collapseMode       collapseMode
	hoveredToolTurn    *Turn
	hoveredTool        *toolNode
	toggleAnchor       component.ListNode
	toggleAnchorOffset int
	toggleAnchorValid  bool

	// prompt state
	activePrompt     *Selection
	activePromptNode *component.ListNode
	promptBodyNode   *component.ListNode // optional markdown body above prompt
	promptResult     chan<- []string
	// prompt text input state (active when user selects a RequiresInput
	// option), typed into the compose input
	promptInputMode bool   // true when text input is active
	promptLabel     string // label of the selected RequiresInput option
	// promptAnswer is what the user typed for the option promptAnswerOf
	// labels before going back to the options, given back if they pick
	// it again.
	promptAnswer   Draft
	promptAnswerOf string
	// free-form prompt state (active when prompt has zero options)
	freeInputPrompt bool // true when the active prompt uses the main inputbox for free-form text
	// stash holds what the compose input and the queue showed before a
	// prompt answered in the compose input took them over, given back
	// once the prompt goes; nil while no prompt took them.
	stash *composeStash

	// task progress tracking
	progressNode *component.ListNode
	progress     *PlanProgress

	// queued follow-up messages (displayed while agent is busy)
	queuedNodes []*component.ListNode

	// sentAttachments tracks the attachment chip grids rendered above
	// sent messages, paired with their list node so a mouse position can
	// be resolved back to a chip.
	sentAttachments []sentAttachmentGrid
	// sentText maps the transcript nodes of sent messages to their text,
	// for the newest one scrolled out of sight to be pinned.
	sentText map[component.ListNode]string
	// plainSent are the nodes of sentText shown as plain text rather than
	// markdown, in the style of ComponentConfig.SendMessageStringConfig.
	plainSent []component.ListNode
	// senders are the lines that name the chat whose agent sent the
	// message below each, drawn in the style of plainSent.
	senders []senderLine
	pin     pinnedMessage
	// jumpHovered is whether the pointer is over the jump-to-bottom arrow.
	jumpHovered bool

	interrupter term.Interrupter
	mu          sync.Locker // set by Handler; used by AddCommand for async locking
}

// NewComponent allocates storage for a new Component and initializes it.
func NewComponent(cfg ComponentConfig) *Component {
	ret := new(Component)
	ret.Init(cfg)
	return ret
}

// SetMarkdownDir changes the base directory for future transcript renders,
// including reasoning, without modifying caller-owned configs or filesystems.
func (c *Component) SetMarkdownDir(dir string) {
	md, reasoning := *c.cfg.MarkdownConfig, *c.cfg.ReasoningMarkdownConfig
	md.Dir, reasoning.Dir = dir, dir
	c.cfg.MarkdownConfig, c.cfg.ReasoningMarkdownConfig = &md, &reasoning
}

// Init initializes this Component with cfg.
func (c *Component) Init(cfg ComponentConfig) {
	if cfg.InputRowColumns == 0 {
		cfg.InputRowColumns = 10
	}
	if cfg.MarkdownConfig == nil {
		cfg.MarkdownConfig = DefaultMarkdownConfig()
	}
	if cfg.Clipboard != nil {
		// Copy so enabling the icon does not leak into the caller's config.
		md := *cfg.MarkdownConfig
		md.CodeBlockCopy = true
		cfg.MarkdownConfig = &md
	}
	if cfg.ReasoningMarkdownConfig == nil {
		cfg.ReasoningMarkdownConfig = reasoningMarkdownConfig(
			*cfg.MarkdownConfig, cfg.ReasoningStringConfig)
	}
	if cfg.InputRowColumns > component.MaxCols {
		panic(fmt.Sprintf("InputRowColumns must be > 0 and <= %d", component.MaxCols))
	}
	c.cfg = cfg
	c.reasoningVisible = true
	if cfg.StartCollapsed {
		c.collapseMode = collapseModeCollapsed
	}

	c.messages.Init()
	c.messages.Alignment = component.AlignmentBottom
	c.spanMessages.Init(&c.messages, c.cfg.MessagesRowConfig)
	c.msgArea.C = &c.spanMessages
	c.sentText = make(map[component.ListNode]string)
	c.pin.strCfg = component.StringResponsiveConfig{
		NoSplitWords: true,
		StringConfig: cfg.SendMessageStringConfig,
	}
	c.pin.spanCfg = cfg.SendMessageSpanConfig
	c.pin.hoverBg = cfg.PinnedMessageHoverBackground
	if c.pin.hoverBg == term.ColorDefault {
		c.pin.hoverBg = term.ColorSilver
	}
	if c.cfg.JumpToBottomAttr == (term.Attributes{}) {
		c.cfg.JumpToBottomAttr = term.Attributes{Fg: term.ColorSilver}
	}
	if c.cfg.JumpToBottomHoverAttr == (term.Attributes{}) {
		c.cfg.JumpToBottomHoverAttr = term.Attributes{Fg: term.ColorWhite, Attrs: term.AttrBold}
	}

	c.input = c.newInputBackend(cfg)
	c.box = handler.NewFrame(c.input)
	c.applyBoxStyle()
	c.loadingBox.root = &framedBox{c: c}
	c.boxArea.C = &c.loadingBox

	c.attachTabs.Init()
	c.attachTabs.SetBorder(false)
	c.attachArea.C = &c.attachTabs

	// The interrupter only reaches the Component once Handler wraps it,
	// which is where the bar starts repainting.
	c.shadedBar, c.otherShaded = new(shadedBar), new(shadedBar)
	c.installStatusBars()
}

// installStatusBars makes the status bars those c.cfg configures, for the
// style focused selects, showing barState. The bars they replace must be
// closed already.
func (c *Component) installStatusBars() {
	c.statusBar = c.newStatusBar(c.cfg.StatusBar, c.shadedBar)
	c.otherBar = nil
	focus := c.focusStatusBar()
	if focus != nil {
		c.otherBar = c.newStatusBar(*focus, c.otherShaded)
	}
	c.barArea.C = nil
	if c.focused && focus != nil {
		c.swapStatusBars()
	} else if c.statusBar != nil {
		c.barArea.C = c.shadedBar
	}
}

// newStatusBar returns the status bar cfg configures, showing barState,
// with shaded configured to run cfg's effect over it, or nil when cfg
// disables it.
func (c *Component) newStatusBar(cfg StatusBarConfig, shaded *shadedBar) *StatusBar {
	if !cfg.Enabled {
		return nil
	}
	bar := NewStatusBar(cfg, nil)
	state := c.barState
	bar.SetState(func(s *StatusBarState) { *s = state })
	shaded.configure(bar, cfg)
	return bar
}

// focusStatusBar returns the status bar of the focus style, or nil when
// it keeps the chat's.
func (c *Component) focusStatusBar() *StatusBarConfig {
	if c.cfg.Focus == nil || c.cfg.Focus.StatusBar == nil {
		return nil
	}
	cfg := *c.cfg.Focus.StatusBar
	if cfg.Images == nil {
		cfg.Images = c.cfg.StatusBar.Images
	}
	return &cfg
}

// swapStatusBars draws the status bar of the other style.
func (c *Component) swapStatusBars() {
	c.statusBar, c.otherBar = c.otherBar, c.statusBar
	c.shadedBar, c.otherShaded = c.otherShaded, c.shadedBar
	c.barArea.C = nil
	if c.statusBar != nil {
		c.barArea.C = c.shadedBar
	}
}

// startStatusBars hands the status bars the interrupter that repaints
// them.
func (c *Component) startStatusBars(interrupter term.Interrupter) {
	for _, bar := range []*StatusBar{c.statusBar, c.otherBar} {
		if bar != nil {
			bar.start(interrupter)
		}
	}
}

// closeStatusBars stops the effect over the status bar drawn and closes
// the status bars.
func (c *Component) closeStatusBars() error {
	if c.statusBar != nil {
		c.shadedBar.setRunning(false, c.interrupter)
	}
	var errs []error
	for _, bar := range []*StatusBar{c.statusBar, c.otherBar} {
		if bar != nil {
			errs = append(errs, bar.Close())
		}
	}
	return errors.Join(errs...)
}

// reinstallStatusBars replaces the status bars with those c.cfg
// configures, and lays the dialogue out again. The new bars report what
// the old ones did.
func (c *Component) reinstallStatusBars() {
	if err := c.closeStatusBars(); err != nil {
		slog.Warn("dialoguetui: close the replaced status bar", "error", err)
	}
	c.installStatusBars()
	c.startStatusBars(c.interrupter)
	c.relayout()
	if c.statusBar != nil {
		c.shadedBar.setRunning(c.barState.Active, c.interrupter)
	}
}

// SetStatusBarConfig replaces the status bar with the one cfg configures,
// or removes it when cfg disables it, and lays the dialogue out again. The
// new bar reports what the old one did: a running turn keeps its elapsed
// time, and the effect cfg names runs over it. The focus style's bar
// stays drawn while the chat has the focus.
func (c *Component) SetStatusBarConfig(cfg StatusBarConfig) {
	c.cfg.StatusBar = cfg
	c.reinstallStatusBars()
}

// SetFocusStyle draws the chat with focus while its window holds the
// focus, from the next Draw on, or with its own look when focus is nil.
func (c *Component) SetFocusStyle(focus *ChatStyle) {
	c.cfg.Focus = focus
	c.focused = c.focused && focus != nil
	c.reinstallStatusBars()
	c.applyBoxStyle()
}

// SetInputBoxFrameCharSet draws the compose box frame with cs from the
// next Draw on, or with component.FrameCharSetDefault when cs is zero.
// The frame takes its images from ComponentConfig.InputBox.Images again,
// so that it draws those installed there since. The focus style's frame
// stays drawn while the chat has the focus.
func (c *Component) SetInputBoxFrameCharSet(cs component.FrameCharSet) {
	c.cfg.InputBox.FrameCharSet = cs
	c.applyBoxStyle()
	if c.boxGraphics != nil {
		c.boxGraphics.Reload()
	}
}

// SetInputBoxColors draws the compose box frame with frame, and fills the
// box with bg, from the next Draw on. A bg of term.ColorDefault fills the
// frame with frame's background and leaves the input at the terminal
// default. The prompt feedback inputboxes opened from then on are drawn
// with content. The focus style's colours stay drawn while the chat has
// the focus.
func (c *Component) SetInputBoxColors(frame, content term.Attributes, bg term.Color) {
	c.cfg.InputBox.FrameAttr = frame
	c.cfg.InputBox.ContentAttr = content
	c.cfg.InputBackgroundColor = bg
	c.applyBoxStyle()
}

// SetSendMessageStringConfig draws the messages sent as plain text, those
// shown and those sent later, the pinned message and the chips of the
// attachments sent with them in cfg's style from the next Draw on. The
// messages sent as markdown keep the markdown's style.
func (c *Component) SetSendMessageStringConfig(cfg component.StringConfig) {
	c.cfg.SendMessageStringConfig = cfg
	for _, node := range c.plainSent {
		node.SetValue(c.plainSentMessage(c.sentText[node]))
	}
	for _, s := range c.senders {
		s.node.SetValue(c.senderLine(s.from))
	}
	for _, e := range c.sentAttachments {
		e.grid.setAttr(cfg.Attributes)
	}
	c.pin.setStyle(cfg)
}

// style returns the look the chat is drawn with: that of
// ComponentConfig.Focus while focused.
func (c *Component) style() ChatStyle {
	if c.focused {
		return *c.cfg.Focus
	}
	return ChatStyle{
		FrameCharSet:         c.cfg.InputBox.FrameCharSet,
		FrameAttr:            c.cfg.InputBox.FrameAttr,
		ContentAttr:          c.cfg.InputBox.ContentAttr,
		InputBackgroundColor: c.cfg.InputBackgroundColor,
		BackgroundColor:      c.cfg.BackgroundColor,
	}
}

// applyBoxStyle draws the compose box with the frame and colours of the
// style the chat is drawn with.
func (c *Component) applyBoxStyle() {
	s := c.style()
	cs := s.FrameCharSet
	if cs == (component.FrameCharSet{}) {
		cs = component.FrameCharSetDefault()
	}
	c.box.FrameCharSet = cs
	c.box.SetAttr(boxFrameAttr(s, !cs.Graphics.Empty()))
	c.input.SetDefaultAttributes(term.Attributes{Bg: s.InputBackgroundColor})
}

// boxFrameAttr returns the attributes of the cells of the compose box
// frame in style s. A frame of runes takes the input's background, which
// fills the box with it. A frame of images keeps the background under it
// unless its own attributes name one: a cell has a single background,
// which shows on both sides of a line drawn through it, so the side
// outside the box shows the chat around it and framedBox paints the side
// inside in the input's background.
func boxFrameAttr(s ChatStyle, images bool) term.Attributes {
	attr := s.FrameAttr
	switch {
	case images && attr.Bg == term.ColorDefault:
		attr.Attrs |= term.AttrKeepBackground
	case !images && s.InputBackgroundColor != term.ColorDefault:
		attr.Bg = s.InputBackgroundColor
	}
	return attr
}

// setFocused draws the chat with ComponentConfig.Focus, or without it,
// from now on.
func (c *Component) setFocused(focused bool) {
	c.focused = focused
	if c.focusStatusBar() != nil {
		if c.statusBar != nil {
			c.shadedBar.setRunning(false, c.interrupter)
		}
		c.swapStatusBars()
		if c.statusBar != nil {
			c.shadedBar.setRunning(c.barState.Active, c.interrupter)
		}
	}
	c.applyBoxStyle()
	c.relayout()
}

// frameGraphics returns what draws the images of the compose box frame,
// or nil when it names none or has nowhere to take them from.
func (c *Component) frameGraphics() *tcomponent.FrameGraphics {
	if c.box.Graphics.Empty() || c.cfg.InputBox.Images == nil || c.interrupter == nil {
		return nil
	}
	if c.boxGraphics == nil {
		c.boxGraphics = tcomponent.NewFrameGraphics(c.cfg.InputBox.Images, c.interrupter)
	}
	return c.boxGraphics
}

// framedBox draws the compose box of c, and over its border the images
// its frame charset names.
type framedBox struct {
	c             *Component
	width, height int
}

func (b *framedBox) Resize(width, height int) {
	b.width, b.height = width, height
	b.c.box.Resize(width, height)
}

func (b *framedBox) Draw(w term.Writer) {
	b.c.box.Draw(w)
	g := b.c.frameGraphics()
	if g == nil {
		return
	}
	if bg := b.c.style().InputBackgroundColor; bg != term.ColorDefault {
		w = &tcomponent.FrameInsideWriter{
			Writer: w, Area: image.Rect(0, 0, b.width, b.height),
			Inside: bg, Masks: &b.c.boxMasks,
		}
	}
	g.Draw(w, &b.c.box.Frame, b.width, b.height)
}

// backgroundSwapWriter writes the cells written to it with the background
// from in to instead, which is how the transcript, built with the chat's
// background, takes that of its focus style.
type backgroundSwapWriter struct {
	term.Writer
	from, to term.Color
}

func (w *backgroundSwapWriter) SetCell(pos term.Coordinates, c term.Cell) {
	// Those cells show some other background than theirs.
	if c.Bg == w.from && c.Attrs&(term.AttrKeepBackground|term.AttrReverse) == 0 {
		c.Bg = w.to
	}
	w.Writer.SetCell(pos, c)
}

func (w *backgroundSwapWriter) UnionAttributes(pos term.Coordinates, attr term.Attributes) {
	// A default background leaves the cell's in a union.
	if attr.Bg == w.from && w.from != term.ColorDefault {
		attr.Bg = w.to
	}
	w.Writer.UnionAttributes(pos, attr)
}

func (c *Component) newInputBackend(cfg ComponentConfig) Input {
	editor := cfg.Editor
	modal := cfg.EditorModal
	if editor == nil {
		editor = standard.Editor()
		modal = false
	}
	buf := cell.NewBuffer()
	h, err := editor.Edit(context.Background(),
		dialogueComposeURI, buf, false, false)
	if err != nil {
		slog.Error("dialoguetui: compose editor unavailable, using modeless editor", "err", err)
		buf = cell.NewBuffer()
		h, err = standard.Editor().Edit(context.Background(),
			dialogueComposeURI, buf, false, false)
		if err != nil {
			panic(fmt.Sprintf("dialoguetui: default compose editor unavailable: %v", err))
		}
		modal = false
	}
	if cfg.InputBackgroundColor != term.ColorDefault {
		h.SetDefaultAttributes(term.Attributes{Bg: cfg.InputBackgroundColor})
	}
	if modal && cfg.ModalStartInsert {
		h.Handle(term.Event{Type: term.EventKey, Ch: 'i'})
	}
	return newTextHandlerInput(h, buf, cfg.InlineAttachmentAttr)
}

// Draw satisfies tui.Component.
func (c *Component) Draw(w term.Writer) {
	focused, _ := term.WindowFocusFromContext(w.Context())
	if focused = focused && c.cfg.Focus != nil; focused != c.focused {
		c.setFocused(focused)
	}
	if c.messagesContentHeight() != c.layoutMsgH {
		c.relayout()
	} else {
		c.layoutIfDirty()
	}

	bg := c.style().BackgroundColor
	if bg != c.cfg.BackgroundColor {
		w = &backgroundSwapWriter{Writer: w, from: c.cfg.BackgroundColor, to: bg}
	}
	if bg != term.ColorDefault {
		fill := term.NewCell(0, 0, term.Attributes{Bg: bg})
		for y := range c.height {
			for x := range c.width {
				w.SetCell(term.Coordinates{X: x, Y: y}, fill)
			}
		}
	}
	vw := component.VirtualWriter{Writer: w, Height: c.height, Width: c.width}
	c.msgArea.Draw(&vw)
	c.drawScrollOverlays(&vw)
	if c.completion != nil && c.completionRows > 0 {
		cw := component.VirtualWriter{
			Writer: &vw,
			Offset: c.completionPos,
			Width:  c.boxWidth(c.width),
			Height: c.completionRows,
		}
		c.completion.Draw(&cw)
	}
	if len(c.attachments) > 0 {
		c.attachArea.Draw(&vw)
	}
	c.boxArea.Draw(&vw)
	if c.statusBar != nil {
		c.barArea.Draw(&vw)
		if bg != term.ColorDefault && c.barHeight() > 0 {
			// The renderer moves the bar half a cell down, which leaves
			// the top of its row showing the writer's default background
			// rather than the chat's.
			vw.DrawImage(term.Image{
				Fill: true, FillColor: bg,
				Pos:   term.Coordinates{Y: c.height - c.barHeight()},
				Width: c.width, Height: 1,
				Layer: term.ImageLayerBelowBackground,
			})
		}
	}
}

// SetCompletion installs the '#' completion overlay above the compose box.
func (c *Component) SetCompletion(l completionList) {
	c.completion = l
	c.relayout()
}

// ClearCompletion removes the '#' completion overlay.
func (c *Component) ClearCompletion() {
	c.completion = nil
	c.completionRows = 0
	c.relayout()
}

// CompletionOpen reports whether the '#' completion band is showing.
func (c *Component) CompletionOpen() bool {
	return c.completion != nil
}

func (c *Component) setCompletionLoading(loading bool) {
	c.loadingBox.setLoading(loading, c.box, c.cfg.CompletionRadarColor, c.interrupter)
	_ = c.interrupter.Interrupt(context.Background())
}

// Resize satisfies tui.Component.
func (c *Component) Resize(width, height int) {
	// store height for the messages/compose split computed by relayout
	c.height = height
	// store for calculating hint size upon AddReceiveMessageHint
	c.width = width
	c.relayout()
}

// relayout recomputes the messages/compose split and resizes both regions.
// The compose box is bottom-anchored and takes cfg.InputRowColumns of the
// available MaxCols; the messages region takes the remaining rows.
func (c *Component) relayout() {
	width, height := c.width, c.height
	barH := c.barHeight()
	boxW := c.boxWidth(width)
	boxH := c.boxHeight(boxW)
	c.layoutBoxH = boxH

	if boxH > height-barH {
		boxH = height - barH
	}
	if boxH < 0 {
		boxH = 0
	}
	boxX := int(float64((component.MaxCols-c.cfg.InputRowColumns)/2) *
		float64(width) / float64(component.MaxCols))
	if boxX+boxW > width {
		boxW = width - boxX
	}
	attachH := 0
	if len(c.attachments) > 0 && height-barH-boxH > 0 {
		attachH = 1
	}
	compH := 0
	if c.completion != nil {
		compH = max(0, min(completionMaxRows, height-barH-boxH-attachH-1))
	}
	c.completionRows = compH
	msgH := height - barH - boxH - attachH - compH

	// Content that grew or shrank in place and a changed messages area height
	// only show up in MaxOffset once Resize refreshes the list's cached total
	// height, so the scroll compensation for them has to happen here.
	maxOff, scrolled := c.scrollState()
	c.msgArea.Move(term.Coordinates{})
	c.msgArea.Resize(width, msgH)
	c.restoreScroll(maxOff, scrolled)
	c.completionPos = term.Coordinates{X: boxX, Y: msgH}
	if c.completion != nil {
		c.completion.Resize(boxW, compH+c.completion.InputHeight())
	}
	c.attachArea.Move(term.Coordinates{X: boxX, Y: msgH + compH})
	c.attachArea.Resize(boxW, attachH)
	c.boxArea.Move(term.Coordinates{X: boxX, Y: msgH + compH + attachH})
	c.boxArea.Resize(boxW, boxH)
	if c.statusBar != nil {
		c.barArea.Move(term.Coordinates{Y: height - barH})
		c.barArea.Resize(width, barH)
	}
	c.layoutMsgH = c.messagesContentHeight()
}

// layoutIfDirty recomputes the layout when the compose box grew or shrank
// since the last relayout. Positions are therefore fresh at query time,
// regardless of whether the host asks for the cursor before or after the draw.
func (c *Component) layoutIfDirty() {
	if c.boxHeight(c.boxWidth(c.width)) != c.layoutBoxH {
		c.relayout()
	}
}

// messagesContentHeight returns the total height the messages currently want
// at the width they were last laid out with. Message components mutate in
// place while content streams in, so this is what tells the layout that the
// rows need to be resized again.
func (c *Component) messagesContentHeight() int {
	return c.messages.Height(c.messages.SizeWidth())
}

// Input returns the compose input employed by this Component.
func (c *Component) Input() Input {
	return c.input
}

// Cursor returns the input.Box cursor.
func (c *Component) Cursor() (term.Coordinates, term.CursorStyle, bool) {
	c.layoutIfDirty()
	return c.box.Cursor()
}

// InputPosition returns the offset of the input component.
func (c *Component) InputPosition() term.Coordinates {
	c.layoutIfDirty()
	return c.boxArea.Position()
}

// MessagesPosition returns the offset of the messages component.
func (c *Component) MessagesPosition() term.Coordinates {
	c.layoutIfDirty()
	return c.spanMessages.ContentOffset()
}

// AddAttachment appends a pending attachment to the strip above the
// compose input. It returns the attachment with its draft key, which
// callers need to link it to a range of the compose text.
func (c *Component) AddAttachment(a Attachment) Attachment {
	if a.Key == 0 {
		c.nextKey++
		a.Key = c.nextKey
	} else if a.Key > c.nextKey {
		c.nextKey = a.Key
	}
	c.attachments = append(c.attachments, a)
	idx := c.attachTabs.Add(a.Icon, a.Name)
	c.attachTabs.SetTabAction(idx, removeAttachmentIcon,
		term.Attributes{Fg: term.ColorRed})
	// The strip is a passive list: nothing in it is selected, so no tab
	// should render with the focused attributes Tabs.Add assigns to the
	// first entry.
	c.attachTabs.ResetFocus()
	c.relayout()
	return a
}

// Attachments returns the pending attachments, oldest first.
func (c *Component) Attachments() []Attachment {
	return c.attachments
}

// UpsertAttachment adds a, replacing any pending attachment carrying the
// same non-empty ID so a virtual attachment can be refreshed in place.
func (c *Component) UpsertAttachment(a Attachment) {
	if a.ID != "" {
		for i, existing := range c.attachments {
			if existing.ID != a.ID {
				continue
			}
			// Preserve the existing key so inline links to the
			// attachment survive the refresh.
			a.Key = existing.Key
			c.attachments[i] = a
			c.attachTabs.SetTabIcon(i, a.Icon)
			c.attachTabs.SetTabName(i, a.Name)
			c.attachTabs.ResetFocus()
			c.relayout()
			return
		}
	}
	c.AddAttachment(a)
}

// Draft returns a snapshot of the composed message: its text, the
// pending attachments and the ranges of the text still linked to them.
func (c *Component) Draft() Draft {
	return Draft{
		Text:        c.input.Text(),
		Attachments: slices.Clone(c.attachments),
		Links:       c.input.Links(),
	}
}

// TakeDraft returns the composed draft and clears the compose input and
// the attachment strip together, so text, chips and links can never be
// submitted out of sync.
func (c *Component) TakeDraft() Draft {
	d := Draft{
		Text:        c.input.Text(),
		Attachments: c.attachments,
		Links:       c.input.Links(),
	}
	c.attachments = nil
	c.attachTabs.RemoveAll()
	c.input.Clear()
	c.relayout()
	return d
}

// RestoreDraft replaces the compose state with d, preserving the
// attachment keys its links refer to.
func (c *Component) RestoreDraft(d Draft) {
	c.attachments = nil
	c.attachTabs.RemoveAll()
	for _, a := range d.Attachments {
		c.AddAttachment(a)
	}
	c.input.SetDraft(d.Text, d.Links)
	c.relayout()
}

// RemoveAttachment drops the attachment at idx. Its inline labels stay
// in the compose text as ordinary words; only the links are dropped.
func (c *Component) RemoveAttachment(idx int) {
	if idx < 0 || idx >= len(c.attachments) {
		return
	}
	key := c.attachments[idx].Key
	c.attachments = append(c.attachments[:idx], c.attachments[idx+1:]...)
	c.attachTabs.Remove(idx)
	c.attachTabs.ResetFocus()
	c.input.Unlink(key)
	c.relayout()
}

// AttachmentsPosition returns the offset of the attachment strip and
// whether the strip is currently displayed.
func (c *Component) AttachmentsPosition() (term.Coordinates, bool) {
	if len(c.attachments) == 0 {
		return term.Coordinates{}, false
	}
	c.layoutIfDirty()
	return c.attachArea.Position(), true
}

// AttachmentAt returns the index of the attachment rendered at pos,
// which is relative to the attachment strip.
func (c *Component) AttachmentAt(pos term.Coordinates) (int, bool) {
	if len(c.attachments) == 0 {
		return -1, false
	}
	idx, ok := c.attachTabs.TabAt(pos)
	if !ok || idx < 0 || idx >= len(c.attachments) {
		return -1, false
	}
	return idx, true
}

// AttachmentRemoveAt returns the index of the attachment whose remove
// affordance is rendered at pos, which is relative to the strip.
func (c *Component) AttachmentRemoveAt(pos term.Coordinates) (int, bool) {
	if len(c.attachments) == 0 {
		return -1, false
	}
	idx, ok := c.attachTabs.TabActionAt(pos)
	if !ok || idx < 0 || idx >= len(c.attachments) {
		return -1, false
	}
	return idx, true
}

// SentAttachmentAt returns the attachment whose chip in a sent message's
// grid covers pos, which is relative to the messages content origin.
func (c *Component) SentAttachmentAt(pos term.Coordinates) (Attachment, bool) {
	for _, e := range c.sentAttachments {
		if idx, ok := e.grid.chipAt(term.CoordinatesDiff(pos, e.origin())); ok {
			return e.grid.attachments[idx], true
		}
	}
	return Attachment{}, false
}

// ToolCallAt resolves a messages-relative viewport coordinate to the
// invocation displayed there, including nested calls and result leaves.
func (c *Component) ToolCallAt(pos term.Coordinates) (ToolCallDetails, bool) {
	_, tn := c.toolAt(pos)
	if tn == nil {
		return ToolCallDetails{}, false
	}
	return tn.details(), true
}

// HoverToolCall changes the hovered tool row, clearing the previous row
// when the pointer moves to another message or outside the viewport.
func (c *Component) HoverToolCall(pos term.Coordinates) (changed bool) {
	turn, tn := c.toolAt(pos)
	if turn == c.hoveredToolTurn && tn == c.hoveredTool {
		return false
	}
	if c.hoveredToolTurn != nil {
		changed = c.hoveredToolTurn.setHovered(nil)
	}
	c.hoveredToolTurn, c.hoveredTool = turn, tn
	if turn != nil && turn.setHovered(tn) {
		changed = true
	}
	return
}

func (c *Component) toolAt(pos term.Coordinates) (*Turn, *toolNode) {
	width, height := c.messages.SizeWidth(), c.messages.SizeHeight()
	if pos.X < 0 || pos.X >= width || pos.Y < 0 || pos.Y >= height {
		return nil, nil
	}
	pos.Y += c.messages.MaxOffset() - c.messages.Offset()
	y := 0
	for node, ok := c.messages.Front(); ok; node, ok = node.Next() {
		v := node.Value().(component.Responsive)
		h := v.Height(width)
		if pos.Y >= y && pos.Y < y+h {
			if turn, ok := v.(*Turn); ok {
				return turn, turn.toolNodeAt(term.Coordinates{X: pos.X, Y: pos.Y - y})
			}
			break
		}
		y += h
	}
	return nil, nil
}

// HoverSentAttachment highlights the sent-message chip at pos, clearing
// any other highlight, and reports whether the rendering changed.
func (c *Component) HoverSentAttachment(pos term.Coordinates) (changed bool) {
	for _, e := range c.sentAttachments {
		idx, ok := e.grid.chipAt(term.CoordinatesDiff(pos, e.origin()))
		if !ok {
			idx = -1
		}
		if e.grid.setHovered(idx) {
			changed = true
		}
	}
	return
}

// codeCopyAt returns the source of the code block whose copy icon covers
// pos, in messages content coordinates.
func (c *Component) codeCopyAt(pos term.Coordinates) (code string, found bool) {
	c.eachTranscriptMarkdown(func(md *markdown.Component, origin term.Coordinates) {
		local := term.CoordinatesDiff(pos, origin)
		for _, t := range md.CodeBlockCopyTargets() {
			if !found && t.Contains(local) {
				code, found = t.Code, true
			}
		}
	})
	return code, found
}

// hoverCodeCopy highlights the copy icon at pos, in messages content
// coordinates, clearing any other, and reports whether rendering changed.
func (c *Component) hoverCodeCopy(pos term.Coordinates) (changed bool) {
	c.eachTranscriptMarkdown(func(md *markdown.Component, origin term.Coordinates) {
		if md.HoverCodeBlockCopy(term.CoordinatesDiff(pos, origin)) {
			changed = true
		}
	})
	return changed
}

// markCodeCopied shows the copied icon in place of the copy icon at pos,
// in messages content coordinates.
func (c *Component) markCodeCopied(pos term.Coordinates) {
	c.eachTranscriptMarkdown(func(md *markdown.Component, origin term.Coordinates) {
		md.MarkCodeBlockCopied(term.CoordinatesDiff(pos, origin))
	})
}

// eraseCodeCopyIcons blanks the copy icons in w, a render of the whole
// messages list in content coordinates, so text selected across a code
// block does not pick them up.
func (c *Component) eraseCodeCopyIcons(w term.Writer) {
	c.eachTranscriptMarkdown(func(md *markdown.Component, origin term.Coordinates) {
		for _, t := range md.CodeBlockCopyTargets() {
			pos := term.CoordinatesSum(origin, t.Pos)
			for x := range t.Width {
				w.SetCell(term.Coordinates{X: pos.X + x, Y: pos.Y}, term.Cell{})
			}
		}
	})
}

// eachTranscriptMarkdown calls fn with every markdown component in the
// messages list and its origin in content coordinates: rows of the whole
// conversation, independent of the scroll offset. Node positions are not
// used because the list only refreshes them for the nodes it draws.
func (c *Component) eachTranscriptMarkdown(
	fn func(md *markdown.Component, origin term.Coordinates),
) {
	width := c.messages.SizeWidth()
	y := 0
	for node, ok := c.messages.Front(); ok; node, ok = node.Next() {
		v := node.Value()
		if md, offset, ok := transcriptMarkdown(v); ok {
			fn(md, term.Coordinates{X: offset.X, Y: y + offset.Y})
		}
		y += v.(component.Responsive).Height(width)
	}
}

// transcriptMarkdown unwraps a messages list entry into the markdown
// component it renders and that component's offset within the entry.
func transcriptMarkdown(v tui.Component) (*markdown.Component, term.Coordinates, bool) {
	span, ok := v.(*component.Span)
	if !ok {
		return nil, term.Coordinates{}, false
	}
	switch content := span.Content().(type) {
	case *markdown.Component:
		return content, span.ContentOffset(), true
	case *mdhandler.Handler:
		return content.Component(), span.ContentOffset(), true
	}
	return nil, term.Coordinates{}, false
}

// InputSubmit submits the contents of the input buffer as a send message,
// and returns it for delivery or returns false if there's no text
// in the input buffer. There is no need to call AddSendMessage
// with the return value.
func (c *Component) InputSubmit() (string, bool) {
	text := c.input.Text()
	if len(text) == 0 {
		return "", false
	}

	c.input.Clear()
	c.AddSendMessage(text)
	return text, true
}

// AddSendMessage adds the following msg as a sent message.
func (c *Component) AddSendMessage(msg string) {
	c.AddSendMessageAttachments(msg, nil)
}

// AddSendMessageAttachments adds msg as a sent message, preceded by a
// grid of chips for the attachments that were sent with it.
func (c *Component) AddSendMessageAttachments(msg string, atts []Attachment) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.clearProgress()
	c.addSentMessage(msg, atts)
}

// AddAgentMessage adds msg as a message the agent of the chat from sent,
// under a line that names that chat.
func (c *Component) AddAgentMessage(from, msg string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.clearProgress()
	node := c.messages.PushBack(c.senderLine(from))
	c.senders = append(c.senders, senderLine{node: node, from: from})
	c.addSentMessage(msg, nil)
}

// senderLine is the line that names the chat from whose agent sent the
// message below it.
type senderLine struct {
	node component.ListNode
	from string
}

// senderLine returns the line that names the chat from, whose agent sent
// the message below it.
func (c *Component) senderLine(from string) component.Responsive {
	str := component.NewResponsiveString(string(ConversationIcon)+" "+from, component.StringResponsiveConfig{
		NoSplitWords: true,
		StringConfig: c.cfg.SendMessageStringConfig,
	})
	return component.NewSpan(str, c.cfg.SendMessageSpanConfig)
}

// addSentMessage adds msg as a sent message, preceded by a grid of chips
// for the attachments sent with it.
func (c *Component) addSentMessage(msg string, atts []Attachment) {
	if len(atts) > 0 {
		grid := newAttachmentGrid(atts, c.cfg.SendMessageStringConfig.Attributes)
		span := component.NewSpan(grid, c.cfg.SendMessageSpanConfig)
		node := c.messages.PushBack(span)
		c.sentAttachments = append(c.sentAttachments,
			sentAttachmentGrid{node: node, span: span, grid: grid})
	}
	node := c.messages.PushBack(c.plainSentMessage(msg))
	c.sentText[node] = msg
	c.plainSent = append(c.plainSent, node)
	if c.cfg.SendMessageBottomPad > 0 {
		c.messages.PushBack(spacer(c.cfg.SendMessageBottomPad))
	}
	c.moveTrailingToBack()
}

// plainSentMessage returns msg shown as a message sent as plain text.
func (c *Component) plainSentMessage(msg string) component.Responsive {
	str := component.NewResponsiveString(msg, component.StringResponsiveConfig{
		NoSplitWords: true,
		StringConfig: c.cfg.SendMessageStringConfig,
	})
	return component.NewSpan(str, c.cfg.SendMessageSpanConfig)
}

// queuedPrefix returns the prefix used for queued message rendering.
func (c *Component) queuedPrefix() string {
	if c.cfg.QueuedMessagePrefix != "" {
		return c.cfg.QueuedMessagePrefix
	}
	return "󰄝 "
}

// AddQueuedMessage adds msg to the message list with a pending indicator.
// The node is tracked so it can be removed or promoted later.
func (c *Component) AddQueuedMessage(msg string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	var strComp component.Responsive
	strComp = component.NewResponsiveString(c.queuedPrefix()+msg,
		component.StringResponsiveConfig{
			NoSplitWords: true,
			StringConfig: c.cfg.QueuedMessageStringConfig,
		})
	strComp = component.NewSpan(strComp, c.cfg.QueuedMessageSpanConfig)
	if c.stash != nil {
		c.stash.queued = append(c.stash.queued, strComp)
		return
	}
	node := new(component.ListNode)
	*node = c.messages.PushBack(strComp)
	c.queuedNodes = append(c.queuedNodes, node)
	c.moveTrailingToBack()
}

// RemoveLastQueuedMessage removes the most recently added queued message
// from the display. Called when the user recalls a queued message for editing.
func (c *Component) RemoveLastQueuedMessage() {
	if c.stash != nil {
		if n := len(c.stash.queued); n > 0 {
			c.stash.queued = c.stash.queued[:n-1]
		}
		return
	}
	if len(c.queuedNodes) == 0 {
		return
	}
	node := c.queuedNodes[len(c.queuedNodes)-1]
	c.queuedNodes = c.queuedNodes[:len(c.queuedNodes)-1]
	maxOff, scrolled := c.scrollState()
	c.messages.Remove(node)
	c.restoreScroll(maxOff, scrolled)
}

// PromoteFirstQueuedMessage converts the first (oldest) queued message
// from pending to sent by replacing its visual component. Called when
// the agent finishes and the queued message is injected.
func (c *Component) PromoteFirstQueuedMessage() {
	if c.stash != nil {
		if len(c.stash.queued) > 0 {
			c.clearProgress()
			c.stash.queued = c.stash.queued[1:]
		}
		return
	}
	if len(c.queuedNodes) == 0 {
		return
	}
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.clearProgress()
	node := c.queuedNodes[0]
	c.queuedNodes = c.queuedNodes[1:]
	// Replace the queued node content with a normal sent message style.
	// We need to extract the original text from the queued prefix.
	// Since we can't easily extract text from the component, we remove
	// the old node and insert a sent-style component in its place.
	c.messages.Remove(node)
}

// QueueLen returns the number of queued follow-up messages.
func (c *Component) QueueLen() int {
	n := len(c.queuedNodes)
	if c.stash != nil {
		n += len(c.stash.queued)
	}
	return n
}

// AddSendMessageMarkdown adds a sent message rendered as markdown.
// Falls back to plain text on parse errors.
func (c *Component) AddSendMessageMarkdown(msg string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.clearProgress()
	md, err := markdown.NewWithConfig(msg, *c.cfg.MarkdownConfig)
	var node component.ListNode
	if err != nil {
		node = c.messages.PushBack(c.plainSentMessage(msg))
		c.plainSent = append(c.plainSent, node)
	} else {
		node = c.messages.PushBack(component.NewSpan(md, c.cfg.SendMessageSpanConfig))
	}
	c.sentText[node] = msg
	if c.cfg.SendMessageBottomPad > 0 {
		c.messages.PushBack(spacer(c.cfg.SendMessageBottomPad))
	}
	c.moveTrailingToBack()
}

// AddReasoningChunk adds a reasoning text chunk. Reasoning is rendered
// as markdown styled with ReasoningMarkdownConfig (typically dim gray),
// falling back to plain text on parse errors. When text streaming begins
// via AddReceiveMessageChunk, any active reasoning stream is finalized
// automatically.
func (c *Component) AddReasoningChunk(chunk string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.reasoningMsg.WriteString(chunk)

	// Fast path: re-parse in-place on the existing markdown component.
	// Only valid while reasoning is visible; when hidden the tail node
	// holds a NopResponsive and must be re-attached below.
	if c.reasoningVisible && c.reasoningTailMd != nil {
		if err := c.reasoningTailMd.Init(c.reasoningMsg.String()); err == nil {
			c.moveTrailingToBack()
			return
		}
		// Parse error on previously-working content: fall through to recreate.
	}

	if c.reasoningTail != nil {
		c.messages.Remove(c.reasoningTail)
	} else {
		c.reasoningTail = new(component.ListNode)
	}

	var resp component.Responsive
	md, err := markdown.NewWithConfig(
		c.reasoningMsg.String(), *c.cfg.ReasoningMarkdownConfig)
	if err != nil {
		c.reasoningTailMd = nil
		c.reasoningTailHandler = nil
		resp = component.NewResponsiveString(c.reasoningMsg.String(),
			component.StringResponsiveConfig{
				NoSplitWords: true,
				StringConfig: c.cfg.ReasoningStringConfig,
			})
	} else {
		c.reasoningTailMd = md
		c.reasoningTailHandler = mdhandler.New(md)
		resp = c.reasoningTailHandler
	}
	resp = component.NewSpan(resp, c.cfg.ReasoningSpanConfig)
	c.reasoningStreamComp = resp

	if c.reasoningVisible {
		*c.reasoningTail = c.messages.PushBack(resp)
	} else {
		*c.reasoningTail = c.messages.PushBack(component.NopResponsive())
	}
	c.ensureReasoningAnnotation()
	c.moveTrailingToBack()
}

// reasoningMarkdownConfig derives a markdown config for reasoning text
// from the base config, restyling every element with the reasoning
// string config's attributes so the whole block reads as dim meta-text
// while still honoring markdown structure.
func reasoningMarkdownConfig(
	base markdown.Config, style component.StringConfig,
) *markdown.Config {
	attr := style.Attributes
	base.H1 = attr
	base.H2 = attr
	base.H3 = attr
	base.H4 = attr
	base.H5 = attr
	base.H6 = attr
	base.Paragraph = attr
	base.Bold = attr
	base.Italic = attr
	base.Strikethrough = attr
	base.CodeBlock = attr
	base.InlineCode = attr
	base.Link = attr
	base.LinkURL = attr
	base.Blockquote = attr
	base.HorizontalRuleAttr = attr
	base.ParagraphSpacing = 0
	base.Parser = nil
	return &base
}

// breakReasoning finalizes an active reasoning stream so subsequent
// content appears as a separate entry.
func (c *Component) breakReasoning() {
	if c.reasoningTail != nil {
		c.reasoningEntries = append(c.reasoningEntries, reasoningEntry{
			node: c.reasoningTail,
			comp: c.reasoningStreamComp,
		})
	}
	c.reasoningTail = nil
	c.reasoningMsg.Reset()
	c.reasoningStreamComp = nil
	c.reasoningTailMd = nil
	c.reasoningTailHandler = nil
}

// ensureReasoningAnnotation adds or replaces the reasoning toggle
// annotation at the back of the messages list.
func (c *Component) ensureReasoningAnnotation() {
	if c.reasoningAnnotation != nil {
		c.messages.Remove(c.reasoningAnnotation)
		c.reasoningAnnotation = nil
	}
	text := "ctrl-o to collapse"
	if c.collapseMode.isCollapsed() {
		text = "ctrl-o to expand"
	}
	var ann component.Responsive
	ann = component.NewResponsiveString(text,
		component.StringResponsiveConfig{
			StringConfig: c.cfg.ReasoningAnnotationStringConfig,
		})
	ann = component.FuncResponsive(ann, func(width int) int { return 1 })
	c.reasoningAnnotation = new(component.ListNode)
	*c.reasoningAnnotation = c.messages.PushBack(ann)
}

// setReasoningVisible sets the visibility of all reasoning entries.
func (c *Component) setReasoningVisible(visible bool) {
	c.reasoningVisible = visible
	for _, e := range c.reasoningEntries {
		if c.reasoningVisible {
			e.node.SetValue(e.comp)
		} else {
			e.node.SetValue(component.NopResponsive())
		}
	}
	if c.reasoningTail != nil {
		if c.reasoningVisible {
			c.reasoningTail.SetValue(c.reasoningStreamComp)
		} else {
			c.reasoningTail.SetValue(component.NopResponsive())
		}
	}
}

// ToggleReasoningVisible toggles the visibility of all reasoning entries.
// It returns the new visibility state.
func (c *Component) ToggleReasoningVisible() bool {
	c.setReasoningVisible(!c.reasoningVisible)
	c.ensureReasoningAnnotation()
	return c.reasoningVisible
}

// ToggleContracted toggles collapse mode:
// collapsed → expanded → collapsed.
// Reasoning is hidden in collapsed mode and visible when expanded.
func (c *Component) ToggleContracted() {
	anchor := component.ListNode{}
	anchorOffset := 0
	shouldPreserve := false
	if c.toggleAnchorValid {
		anchor = c.toggleAnchor
		anchorOffset = c.toggleAnchorOffset
		shouldPreserve = true
		c.toggleAnchorValid = false
	} else if c.messages.CanSeekUp() {
		var hasAnchor bool
		anchor, hasAnchor = c.topVisibleMessage()
		if hasAnchor {
			anchorOffset = c.messagesOffset(anchor)
			shouldPreserve = true
		}
	}
	c.collapseMode = c.collapseMode.next()
	c.setCollapseMode(c.collapseMode)
	c.setReasoningVisible(!c.collapseMode.isCollapsed())
	if c.reasoningAnnotation != nil {
		c.ensureReasoningAnnotation()
	}
	c.refreshMessagesLayout()
	if shouldPreserve {
		c.alignVisibleAnchorTop(anchor, anchorOffset)
		if c.collapseMode.isCollapsed() {
			c.toggleAnchor = anchor
			c.toggleAnchorOffset = anchorOffset
			c.toggleAnchorValid = true
		}
	} else {
		c.toggleAnchorValid = false
	}
}

// setCollapseMode propagates the collapse mode to all Turn entries.
func (c *Component) setCollapseMode(mode collapseMode) {
	node, ok := c.messages.Front()
	for ok {
		if turn, isTurn := node.Value().(*Turn); isTurn {
			turn.SetCollapseMode(mode)
		}
		node, ok = node.Next()
	}
}

// AddReceiveMessage adds the following message as a received message.
func (c *Component) AddReceiveMessage(msg string) {
	c.AddReceiveMessageChunk(msg)
	c.AddReceiveMessageBreak()
}

// AddReceiveMessageBreak breaks a receive message stream
// such that next call to AddReceiveMessageChunk will add
// a new chunk of data as a new message.
func (c *Component) AddReceiveMessageBreak() {
	c.breakReasoning()
	c.breakReceiveMessage()
	// Finalize all turns, not just the current one,
	// since text breaks may have detached earlier turns.
	node, ok := c.messages.Front()
	for ok {
		if turn, isTurn := node.Value().(*Turn); isTurn {
			turn.completeRunning()
		}
		node, ok = node.Next()
	}
	c.currentTurn = nil
	c.turnNode = nil
}

// breakReceiveMessage finalizes any in-progress receive message stream,
// inserting a bottom-padding spacer after the message when configured.
func (c *Component) breakReceiveMessage() {
	if c.tail != nil && c.cfg.ReceiveMessageBottomPad > 0 {
		c.messages.InsertAfter(spacer(c.cfg.ReceiveMessageBottomPad), *c.tail)
	}
	c.tail = nil
	c.tailMd = nil
	c.tailHandler = nil
	c.msg.Reset()
}

// AddReceiveMessageChunk adds the following message chunk
// as a received message. A new message is started
// by calling AddReceiveMessageBreak.
func (c *Component) AddReceiveMessageChunk(chunk string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.breakReasoning()
	// Detach the current turn so that subsequent tool calls create
	// a new Turn at the current position, preserving chronological
	// order of text and tool calls.
	c.currentTurn = nil
	c.turnNode = nil
	c.msg.WriteString(chunk)

	// Fast path: re-parse in-place on the existing component.
	if c.tailMd != nil {
		if err := c.tailMd.Init(c.msg.String()); err == nil {
			c.moveTrailingToBack()
			return
		}
		// Parse error on previously-working content: fall through to recreate.
	}

	// First chunk or error: create component, handler, span, list node.
	if c.tail != nil {
		c.messages.Remove(c.tail)
	} else {
		c.tail = new(component.ListNode)
	}

	var resp component.Responsive
	md, err := markdown.NewWithConfig(c.msg.String(), *c.cfg.MarkdownConfig)
	if err != nil {
		c.tailMd = nil
		c.tailHandler = nil
		resp = component.NewResponsiveString(c.msg.String(),
			component.StringResponsiveConfig{
				NoSplitWords: true,
				StringConfig: c.cfg.ReceiveMessageStringConfig,
			})
	} else {
		c.tailMd = md
		c.tailHandler = mdhandler.New(md)
		resp = c.tailHandler
	}
	resp = component.NewSpan(resp, c.cfg.ReceiveMessageSpanConfig)
	*c.tail = c.messages.PushBack(resp)
	c.moveTrailingToBack()
}

// AddErrorMessage adds an inline error message to the message list.
// It breaks any in-progress text and reasoning streams.
func (c *Component) AddErrorMessage(msg string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.breakReasoning()
	c.breakReceiveMessage()

	var errComp component.Responsive
	errComp = component.NewResponsiveString("! "+msg,
		component.StringResponsiveConfig{
			NoSplitWords: true,
			StringConfig: c.cfg.ErrorStringConfig,
		})
	errComp = component.NewSpan(errComp, c.cfg.ErrorSpanConfig)
	c.messages.PushBack(errComp)
	c.moveTrailingToBack()
}

// AddWarningMessage adds an inline warning message to the message list.
// It breaks any in-progress text and reasoning streams. Warnings are
// non-fatal and rendered with WarningStringConfig (typically amber/yellow).
func (c *Component) AddWarningMessage(msg string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.breakReasoning()

	var warnComp component.Responsive
	warnComp = component.NewResponsiveString(msg,
		component.StringResponsiveConfig{
			NoSplitWords: true,
			StringConfig: c.cfg.WarningStringConfig,
		})
	warnComp = component.NewSpan(warnComp, c.cfg.WarningSpanConfig)
	c.messages.PushBack(warnComp)
	c.moveTrailingToBack()
}

// AddCommand starts an asynchronous command output drain. It adds an
// animation node to the message list, spawns a goroutine to consume
// items from it, and cleans up when done. phase, when non-empty, is
// what the status bar reports for the duration of the drain. The caller
// must NOT hold mu.
func (c *Component) AddCommand(
	ctx context.Context, phase string, it iterator.Iterator[component.Responsive],
) {
	frames := []string{".  ", ".. ", "...", " ..", "  .", "   "}
	seq := []int{0, 1, 2, 3, 4, 5}
	anim := component.NewAnimation(c.interrupter, frames, seq, 8)
	animResp := component.FuncResponsive(anim, func(width int) int { return 1 })

	c.mu.Lock()
	c.breakReasoning()
	c.breakReceiveMessage()
	maxOff, scrolled := c.scrollState()
	animNode := new(component.ListNode)
	*animNode = c.messages.PushBack(animResp)
	c.restoreScroll(maxOff, scrolled)
	restorePhase := c.enterCommandPhase(phase)
	c.mu.Unlock()
	_ = c.interrupter.Interrupt(ctx)

	go debug.CapturePanicReport(func() {

		defer func() { _ = it.Close() }()
		defer func() {
			c.mu.Lock()
			c.messages.Remove(animNode)
			if it.Err() != nil && !errors.Is(it.Err(), context.Canceled) {
				c.AddErrorMessage(it.Err().Error())
			}
			restorePhase()
			c.mu.Unlock()
			_ = anim.Close()
			_ = c.interrupter.Interrupt(ctx)
		}()

		for {
			item, ok := it.Next(ctx)
			if !ok {
				break
			}
			c.mu.Lock()
			maxOff, scrolled := c.scrollState()
			wrapped := component.NewSpan(item, c.cfg.CommandOutputSpanConfig)
			c.messages.PushBack(wrapped)
			c.restoreScroll(maxOff, scrolled)
			c.mu.Unlock()
			_ = c.interrupter.Interrupt(ctx)
		}

	})
}

// enterCommandPhase makes the status bar report phase and returns the
// undo. Commands run off the turn loop, so a command that blocks on an
// LLM call would otherwise leave the bar reading IDLE throughout. The
// previous state is restored rather than cleared so a command issued
// mid-turn does not strand the bar.
func (c *Component) enterCommandPhase(phase string) func() {
	if phase == "" || c.statusBar == nil {
		return func() {}
	}
	prev := c.statusBar.State()
	c.SetStatusBarState(func(s *StatusBarState) {
		s.Active = true
		s.Phase = phase
		s.ActiveForm = ""
		s.TurnStart = time.Now()
	})
	return func() {
		c.SetStatusBarState(func(s *StatusBarState) {
			s.Active = prev.Active
			s.Phase = prev.Phase
			s.ActiveForm = prev.ActiveForm
			s.TurnStart = prev.TurnStart
		})
	}
}

// AddCommandOutput adds a single command output item to the message list.
func (c *Component) AddCommandOutput(item component.Responsive) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	wrapped := component.NewSpan(item, c.cfg.CommandOutputSpanConfig)
	c.messages.PushBack(wrapped)
	c.moveTrailingToBack()
}

func (c *Component) promptAnchorNode() *component.ListNode {
	if c.promptBodyNode != nil {
		return c.promptBodyNode
	}
	if c.activePromptNode != nil {
		return c.activePromptNode
	}
	return nil
}

// UpdateMemoryRecall shows the memory recall in progress, which started
// at start, at stage, as Turn.UpdateMemoryRecall does.
func (c *Component) UpdateMemoryRecall(stage string, start time.Time) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.ensureCurrentTurn()
	c.currentTurn.UpdateMemoryRecall(stage, start)
	c.moveTrailingToBack()
}

// AddMemoryRecall ends the memory recall in progress, as
// Turn.AddMemoryRecall does.
func (c *Component) AddMemoryRecall(r MemoryRecall) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.ensureCurrentTurn()
	c.currentTurn.AddMemoryRecall(r)
	c.moveTrailingToBack()
}

// UpdateTaskProgress upserts a task in the progress checklist.
// The progress node is created on first call and persists across
// message breaks (it is only cleared on conversation reset).
func (c *Component) UpdateTaskProgress(entry ProgressTaskEntry) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)

	if c.progress == nil {
		c.progress = NewPlanProgress(&c.cfg, c.interrupter)
		c.progressNode = new(component.ListNode)
		*c.progressNode = c.messages.PushBack(c.progress)
	}
	c.progress.UpdateTask(entry)
	c.moveTrailingToBack()
	c.SetStatusBarState(func(s *StatusBarState) {
		s.ActiveForm = c.TaskActiveForm()
	})
}

// TaskActiveForm returns the active task text to use in the status hint.
// When the progress checklist is visible, it returns an empty string so
// the hint falls back to the current phase label instead of duplicating
// the task subject already shown in the checklist.
func (c *Component) TaskActiveForm() string {
	if c.progress == nil {
		return ""
	}
	return ""
}

// AddToolCall adds a tool invocation indicator to the message list.
// It breaks any in-progress text stream. The id should be the unique
// tool call identifier from the LLM response.
func (c *Component) AddToolCall(id, name, args, summary string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	// break any in-progress streams
	c.breakReasoning()
	c.breakReceiveMessage()

	c.ensureCurrentTurn()
	c.currentTurn.AddToolCall(id, name, args, summary)
	c.moveTrailingToBack()
}

// AddDetachedToolCall adds a tool call that runs apart from the chat's
// turns, such as a conversation another chat's agent holds with a copy of
// this one, as a turn of its own. The end of a turn does not cancel it,
// and the tool calls that follow it go to the next turn.
func (c *Component) AddDetachedToolCall(id, name, args, summary string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.breakReasoning()
	c.breakReceiveMessage()
	c.currentTurn, c.turnNode = nil, nil
	c.ensureCurrentTurn()
	c.currentTurn.AddToolCall(id, name, args, summary)
	c.currentTurn.tools[id].detached = true
	c.currentTurn, c.turnNode = nil, nil
	c.moveTrailingToBack()
}

// CompleteToolCall replaces the running tool indicator with a completed
// header (✓ or ✗) and truncated output, in the newest turn holding id. If
// no turn holds it (e.g. when replaying stored messages), a new entry is
// created directly in a completed state.
func (c *Component) CompleteToolCall(id, name, args, summary, output string, isError bool) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	turn := c.toolTurn(id)
	if turn == nil {
		c.ensureCurrentTurn()
		turn = c.currentTurn
		turn.AddToolCall(id, name, args, summary)
	}
	turn.CompleteToolCall(id, name, args, summary, output, isError)
	c.moveTrailingToBack()
}

// AddToolCallImage appends an image to an existing tool in the current turn.
// Empty captions use the filename; unknown IDs are ignored.
func (c *Component) AddToolCallImage(id, path, caption string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	if c.currentTurn != nil {
		c.currentTurn.AddToolCallImage(id, path, caption)
	}
}

// AddChildToolCall adds a tool call nested under a parent tool call,
// in whichever turn holds the parent. A parent that no turn holds gets
// the call as a top-level tool call of the current turn.
func (c *Component) AddChildToolCall(parentID, id, name, args, summary string) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	turn := c.parentTurn(parentID)
	if turn == nil {
		c.ensureCurrentTurn()
		turn = c.currentTurn
	}
	turn.AddChildToolCall(parentID, id, name, args, summary)
	c.moveTrailingToBack()
}

// CompleteChildToolCall completes a child tool call nested under a
// parent tool call, in whichever turn holds the parent.
func (c *Component) CompleteChildToolCall(parentID, id, name, args, summary, output string, isError bool) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	turn := c.parentTurn(parentID)
	if turn == nil {
		turn = c.currentTurn
	}
	if turn == nil {
		return
	}
	turn.CompleteChildToolCall(parentID, id, name, args, summary, output, isError)
	c.moveTrailingToBack()
}

// AddChildResult adds a sub-agent result leaf node under a parent
// tool call, in whichever turn holds the parent.
func (c *Component) AddChildResult(parentID, output string, isError bool) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	turn := c.parentTurn(parentID)
	if turn == nil {
		return
	}
	turn.AddChildResult(parentID, output, isError)
	c.moveTrailingToBack()
}

// toolTurn returns the newest turn holding the top-level tool call id,
// or nil. Text detaches the current turn, and a sub-agent running in the
// background keeps calling tools after its parent's text moved on, so
// the parent need not be in the current turn.
func (c *Component) toolTurn(id string) *Turn {
	for node, ok := c.messages.Back(); ok; node, ok = node.Prev() {
		if turn, isTurn := node.Value().(*Turn); isTurn {
			if _, has := turn.tools[id]; has {
				return turn
			}
		}
	}
	return nil
}

// parentTurn is toolTurn for the parent of a child tool call, which may
// itself be nested, as when a sub-agent runs another one.
func (c *Component) parentTurn(id string) *Turn {
	for node, ok := c.messages.Back(); ok; node, ok = node.Prev() {
		if turn, isTurn := node.Value().(*Turn); isTurn {
			if tn, _ := turn.findTool(id); tn != nil {
				return turn
			}
		}
	}
	return nil
}

// callTurn returns the newest turn holding the tool call id, nested under
// parentID unless that is empty, or nil.
func (c *Component) callTurn(parentID, id string) *Turn {
	if parentID != "" {
		return c.parentTurn(parentID)
	}
	return c.toolTurn(id)
}

// SetToolStartTime sets the start time for a tool call, used for live
// elapsed display in collapsed mode.
func (c *Component) SetToolStartTime(id string, t time.Time) {
	turn := c.currentTurn
	if turn == nil {
		// A detached call is a turn of its own, which is never current.
		turn = c.toolTurn(id)
	}
	if turn == nil {
		return
	}
	turn.SetToolStartTime(id, t)
}

// SetToolDuration sets the final execution duration for a completed
// tool call. Call this before CompleteToolCall so the expanded-mode
// header includes the duration.
func (c *Component) SetToolDuration(id string, d time.Duration) {
	if c.currentTurn == nil {
		return
	}
	c.currentTurn.SetToolDuration(id, d)
}

// MarkToolsDropped marks tool calls whose results were dropped from
// conversation history, changing their icons to gray. It walks all
// Turn nodes in the messages list.
func (c *Component) MarkToolsDropped(ids []string) {
	node, ok := c.messages.Front()
	for ok {
		if turn, isTurn := node.Value().(*Turn); isTurn {
			turn.MarkDropped(ids)
		}
		node, ok = node.Next()
	}
}

// SeekDown seeks the history panel down.
func (c *Component) SeekDown() bool {
	c.toggleAnchorValid = false
	return c.messages.SeekDown()
}

// SeekUp seeks the history panel up.
func (c *Component) SeekUp() bool {
	c.toggleAnchorValid = false
	return c.messages.SeekUp()
}

// jumpToBottomArrow is nf-fa-arrow_down, as the tutorial uses to point
// at copy below the tile. The bundled Nerd Font draws it one cell wide.
const jumpToBottomArrow = '\uf063'

// DefaultSendMessageIcon is nf-fa-arrow_right. Marking sent messages
// from the gutter left of the transcript keeps their text aligned with
// the replies'.
const DefaultSendMessageIcon = '\uf061'

// sendGutterWidth is how many cells left of a sent message its icon is
// drawn, on the chat's own background, to stand apart from the message.
const sendGutterWidth = 3

// drawScrollOverlays draws the sent messages' icons, the pinned message
// and the jump-to-bottom row over the transcript. They are not part of
// the messages list, so copying a selection never picks them up.
func (c *Component) drawScrollOverlays(w term.Writer) {
	width, height := c.messages.SizeWidth(), c.messages.SizeHeight()
	if width <= 0 || height <= 0 {
		return
	}
	origin := c.spanMessages.ContentOffset()
	c.drawSendIcons(w, origin)
	if _, ok := c.pinnedLayout(); ok {
		for y := range c.pin.rows {
			c.clearRow(w, origin.Y+y)
		}
		c.drawSendIcon(w, origin)
		c.pin.draw(&component.VirtualWriter{
			Writer: w, Offset: origin, Width: width, Height: height,
		})
	}
	if pos, ok := c.jumpArrowPosition(); ok {
		c.clearRow(w, origin.Y+pos.Y)
		attr := c.cfg.JumpToBottomAttr
		if c.jumpHovered {
			attr = c.cfg.JumpToBottomHoverAttr
		}
		if attr.Bg == term.ColorDefault {
			attr.Bg = c.cfg.BackgroundColor
		}
		w.SetCell(term.CoordinatesSum(origin, pos), term.NewCell(jumpToBottomArrow, 1, attr))
	}
}

// clearRow blanks the chat's row y across its whole width, transcript
// padding included, for an overlay to take it over.
func (c *Component) clearRow(w term.Writer, y int) {
	blank := term.NewCell(' ', 1, term.Attributes{Bg: c.cfg.BackgroundColor})
	for x := range c.width {
		w.SetCell(term.Coordinates{X: x, Y: y}, blank)
	}
}

// gutterWidth is how far left of a sent message its icon is drawn, in
// the transcript's left padding. Panes too narrow to pad the transcript
// have no room for it.
func (c *Component) gutterWidth() int {
	return min(sendGutterWidth, c.spanMessages.ContentOffset().X)
}

// drawSendIcon draws the sent message icon left of the message whose
// first row starts at pos.
func (c *Component) drawSendIcon(w term.Writer, pos term.Coordinates) {
	if c.cfg.SendMessageIcon == 0 || c.gutterWidth() <= 0 {
		return
	}
	w.SetCell(term.Coordinates{X: pos.X - c.gutterWidth(), Y: pos.Y},
		term.NewCell(c.cfg.SendMessageIcon, 1, term.Attributes{Bg: c.cfg.BackgroundColor}))
}

// drawSendIcons draws the icons of the sent messages whose first row is
// in view.
func (c *Component) drawSendIcons(w term.Writer, origin term.Coordinates) {
	if c.cfg.SendMessageIcon == 0 || c.gutterWidth() <= 0 || len(c.sentText) == 0 {
		return
	}
	width, height := c.messages.SizeWidth(), c.messages.SizeHeight()
	y := c.messages.Offset() - c.messages.MaxOffset()
	for n, more := c.messages.Front(); more && y < height; n, more = n.Next() {
		resp, ok := n.Value().(component.Responsive)
		if !ok {
			continue
		}
		if _, sent := c.sentText[n]; sent && y >= 0 {
			c.drawSendIcon(w, term.Coordinates{X: origin.X, Y: origin.Y + y})
		}
		y += resp.Height(width)
	}
}

// jumpArrowPosition returns where, relative to the messages area, the
// jump-to-bottom arrow is drawn. It is only shown while scrolled up, and
// takes the transcript's last row over.
func (c *Component) jumpArrowPosition() (term.Coordinates, bool) {
	width, height := c.messages.SizeWidth(), c.messages.SizeHeight()
	if width <= 0 || height <= 0 || !c.messages.CanSeekUp() {
		return term.Coordinates{}, false
	}
	return term.Coordinates{X: (width - 1) / 2, Y: height - 1}, true
}

// JumpArrowAt reports whether the jump-to-bottom arrow is shown at the
// messages-relative pos.
func (c *Component) JumpArrowAt(pos term.Coordinates) bool {
	arrow, ok := c.jumpArrowPosition()
	return ok && arrow == pos
}

// JumpRowAt reports whether the messages-relative pos is on the row the
// jump-to-bottom arrow takes over, which hides the transcript beneath.
func (c *Component) JumpRowAt(pos term.Coordinates) bool {
	arrow, ok := c.jumpArrowPosition()
	return ok && arrow.Y == pos.Y
}

// ScrollOverlayAt reports whether a click at the messages-relative pos
// lands on the jump-to-bottom arrow or the pinned message.
func (c *Component) ScrollOverlayAt(pos term.Coordinates) bool {
	return c.JumpArrowAt(pos) || c.PinnedMessageAt(pos)
}

// HoverScrollOverlays highlights the jump-to-bottom arrow or the pinned
// message while the messages-relative pos is over it, and reports
// whether either highlight changed.
func (c *Component) HoverScrollOverlays(pos term.Coordinates) bool {
	jump, pin := c.JumpArrowAt(pos), c.PinnedMessageAt(pos)
	changed := jump != c.jumpHovered || pin != c.pin.hovered
	c.jumpHovered, c.pin.hovered = jump, pin
	return changed
}

// JumpToBottom scrolls the transcript to its end, from where it follows
// new content again.
func (c *Component) JumpToBottom() {
	c.toggleAnchorValid = false
	c.jumpHovered = false
	c.pin.hovered = false
	// SeekEnd cannot be used: on a bottom-aligned list it seeks to the
	// start of the transcript instead.
	for c.messages.SeekDown() {
	}
}

// pinnedSent returns the node of the newest sent message whose top has
// scrolled above the transcript's viewport, and how many of the rows it
// may be pinned to are free. The next sent message pushes the pin out as
// it scrolls up into those rows rather than being covered by it. Nothing
// is pinned at the end of the transcript, which is where replies are
// followed as they stream.
func (c *Component) pinnedSent() (node component.ListNode, rows int, ok bool) {
	// The pin takes at most half the transcript, for the conversation it
	// heads to stay readable on short panes.
	rows = min(c.cfg.PinnedMessageMaxRows, c.messages.SizeHeight()/2)
	if rows <= 0 || len(c.sentText) == 0 || !c.messages.CanSeekUp() {
		return component.ListNode{}, 0, false
	}
	viewTop := c.messages.MaxOffset() - c.messages.Offset()
	width := c.messages.SizeWidth()
	top := 0
	for n, more := c.messages.Front(); more && top < viewTop+rows; n, more = n.Next() {
		if _, sent := c.sentText[n]; sent {
			if top >= viewTop {
				return node, min(rows, top-viewTop), ok
			}
			node, ok = n, true
		}
		if resp, isResp := n.Value().(component.Responsive); isResp {
			top += resp.Height(width)
		}
	}
	return node, rows, ok
}

// pinnedLayout lays out the pinned message, if any, and returns its node.
func (c *Component) pinnedLayout() (component.ListNode, bool) {
	node, rows, ok := c.pinnedSent()
	if !ok || rows <= 0 {
		return component.ListNode{}, false
	}
	if c.pin.layout(c.sentText[node], c.messages.SizeWidth(), rows) <= 0 {
		return component.ListNode{}, false
	}
	return node, true
}

// PinnedMessageAt reports whether the pinned message, gutter included, is
// drawn at the messages-relative pos.
func (c *Component) PinnedMessageAt(pos term.Coordinates) bool {
	if _, ok := c.pinnedLayout(); !ok {
		return false
	}
	return pos.X >= -c.gutterWidth() && pos.X < c.pin.width &&
		pos.Y >= 0 && pos.Y < c.pin.rows
}

// ScrollToPinnedMessage scrolls the pinned message's top to the top of
// the transcript, which unpins it.
func (c *Component) ScrollToPinnedMessage() {
	node, ok := c.pinnedLayout()
	if !ok {
		return
	}
	c.toggleAnchorValid = false
	c.pin.hovered = false
	c.alignVisibleAnchorTop(node, c.messages.Offset())
}

func (c *Component) refreshMessagesLayout() {
	width, height := c.messages.SizeWidth(), c.messages.SizeHeight()
	if width <= 0 || height <= 0 {
		return
	}
	c.messages.Resize(width, height)
}

func (c *Component) topVisibleMessage() (component.ListNode, bool) {
	c.refreshMessagesLayout()
	width, height := c.messages.SizeWidth(), c.messages.SizeHeight()
	for node, ok := c.messages.Front(); ok; node, ok = node.Next() {
		resp, ok := node.Value().(component.Responsive)
		if !ok {
			continue
		}
		top := node.Position().Y
		bottom := top + resp.Height(width)
		if bottom > 0 && top < height {
			return node, true
		}
	}
	return component.ListNode{}, false
}

func (c *Component) nodeTop(target component.ListNode) (int, bool) {
	width := c.messages.SizeWidth()
	top := 0
	for node, ok := c.messages.Front(); ok; node, ok = node.Next() {
		if node == target {
			return top, true
		}
		resp, ok := node.Value().(component.Responsive)
		if !ok {
			continue
		}
		top += resp.Height(width)
	}
	return 0, false
}

func (c *Component) messagesOffset(anchor component.ListNode) int {
	top, ok := c.nodeTop(anchor)
	if !ok {
		return 0
	}
	return anchor.Position().Y - top + c.messages.MaxOffset()
}

func (c *Component) alignVisibleAnchorTop(anchor component.ListNode, offset int) {
	top, ok := c.nodeTop(anchor)
	if !ok {
		return
	}
	currentTop := top - c.messages.MaxOffset() + offset
	if currentTop > 0 {
		for range currentTop {
			if !c.messages.SeekDown() {
				return
			}
		}
		return
	}
	for range -currentTop {
		if !c.messages.SeekUp() {
			return
		}
	}
}

// LinkAt queries for a markdown link at the messages-relative coordinate pos.
// It searches visible message nodes in c.messages, unwrapping any outer spans
// or handlers to find the underlying markdown component, and returns the
// LinkInfo if a link is found.
func (c *Component) LinkAt(pos term.Coordinates) *markdown.LinkInfo {
	width, height := c.messages.SizeWidth(), c.messages.SizeHeight()
	if width <= 0 || height <= 0 {
		return nil
	}
	if pos.X < 0 || pos.X >= width || pos.Y < 0 || pos.Y >= height {
		return nil
	}
	// eachTranscriptMarkdown reports origins in content coordinates.
	pos.Y += c.messages.MaxOffset() - c.messages.Offset()
	var link *markdown.LinkInfo
	c.eachTranscriptMarkdown(func(md *markdown.Component, origin term.Coordinates) {
		local := term.CoordinatesDiff(pos, origin)
		if info := md.LinkAt(local.X, local.Y); link == nil && info != nil && info.URL != "" {
			link = info
		}
	})
	return link
}

// scrollState captures the current scroll position for later restoration.
func (c *Component) scrollState() (maxOffset int, scrolledUp bool) {
	return c.messages.MaxOffset(), c.messages.CanSeekUp()
}

// restoreScroll keeps the top visible row fixed while the user is scrolled
// up, whether MaxOffset grew or shrank since oldMaxOffset was captured. When
// the user was at the bottom the viewport keeps following the content. The
// offset is clamped to the list's seekable range.
func (c *Component) restoreScroll(oldMaxOffset int, wasScrolledUp bool) {
	if !wasScrolledUp {
		return
	}
	delta := c.messages.MaxOffset() - oldMaxOffset
	for ; delta > 0 && c.messages.SeekUp(); delta-- {
	}
	for ; delta < 0 && c.messages.SeekDown(); delta++ {
	}
}

// AddTranscriptRow appends a single-row component to the end of the
// transcript. It is the post-turn context record's entry point; the
// row is permanent and scrolls with the conversation.
func (c *Component) AddTranscriptRow(
	row tui.Component, config component.SpanConfig,
) {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	span := component.NewSpan(row, config)
	resp := component.FuncResponsive(span, func(width int) int {
		return 1
	})
	c.messages.PushBack(resp)
}

// Height satisfies component.Responsive.
func (c *Component) Height(width int) (height int) {
	// do not use container.Height, as first row (messages) is designed
	// to take the remaining space
	height = c.boxHeight(c.boxWidth(width))
	height += c.spanMessages.Height(width)
	return
}

// Reset resets the messages of this Component.
// This does not reset the InputBox, this
// can be performed, if desired, via Component.Input().Reset().
func (c *Component) Reset() {
	c.resetContent()
}

// ApplyEvent shows ev as the Handler of c shows the events sent to it.
// It reports false, changing nothing, for the events only a Handler acts
// on: prompts, prompt dismissals, busy and command events. An event
// nested under a tool call that is not shown yet is shown once that call
// is, and not at all if it never is. The caller must hold the lock that
// guards c.
func (c *Component) ApplyEvent(ev MessageEvent) bool {
	if c.holdChild(ev) {
		return true
	}
	switch ev.Type {
	case MessageEventReasoning:
		c.AddReasoningChunk(ev.Text)
	case MessageEventText:
		c.AddReceiveMessageChunk(ev.Text)
	case MessageEventBreak:
		c.AddReceiveMessageBreak()
	case MessageEventToolCall:
		if IsTaskTool(ev.ToolName) {
			break
		}
		switch {
		case ev.ParentToolCallID != "":
			c.AddChildToolCall(ev.ParentToolCallID, ev.ToolCallID, ev.ToolName, ev.ToolArgs, ev.ToolSummary)
		case ev.Detached:
			c.AddDetachedToolCall(ev.ToolCallID, ev.ToolName, ev.ToolArgs, ev.ToolSummary)
		default:
			c.AddToolCall(ev.ToolCallID, ev.ToolName, ev.ToolArgs, ev.ToolSummary)
		}
		if !ev.ToolStartTime.IsZero() {
			c.SetToolStartTime(ev.ToolCallID, ev.ToolStartTime)
		}
		if ev.ToolQueued {
			if turn := c.callTurn(ev.ParentToolCallID, ev.ToolCallID); turn != nil {
				turn.QueueToolCall(ev.ParentToolCallID, ev.ToolCallID)
			}
		}
		held := c.heldChildren[ev.ToolCallID]
		delete(c.heldChildren, ev.ToolCallID)
		for _, child := range held {
			c.ApplyEvent(child)
		}
	case MessageEventToolRunning:
		if turn := c.callTurn(ev.ParentToolCallID, ev.ToolCallID); turn != nil {
			turn.StartToolCall(ev.ParentToolCallID, ev.ToolCallID, ev.ToolStartTime)
		}
	case MessageEventToolResult:
		if IsTaskTool(ev.ToolName) {
			break
		}
		if ev.ToolDuration > 0 {
			c.SetToolDuration(ev.ToolCallID, ev.ToolDuration)
		}
		if ev.ParentToolCallID != "" {
			c.CompleteChildToolCall(ev.ParentToolCallID, ev.ToolCallID, ev.ToolName, ev.ToolArgs, ev.ToolSummary, ev.ToolOutput, ev.IsError)
		} else {
			c.CompleteToolCall(ev.ToolCallID, ev.ToolName, ev.ToolArgs, ev.ToolSummary, ev.ToolOutput, ev.IsError)
		}
		for _, path := range ev.ImagePaths {
			c.AddToolCallImage(ev.ToolCallID, path, ev.ToolSummary)
		}
	case MessageEventChildResult:
		c.AddChildResult(ev.ParentToolCallID, ev.ToolOutput, ev.IsError)
	case MessageEventError:
		c.AddErrorMessage(ev.Text)
	case MessageEventWarning:
		c.AddWarningMessage(ev.Text)
	case MessageEventToolsDropped:
		c.MarkToolsDropped(ev.DroppedToolCallIDs)
	case MessageEventMemoryRecall:
		r := MemoryRecall{Memories: ev.Memories, Duration: ev.MemoryDuration}
		if ev.IsError {
			r.Err = ev.Text
		} else {
			r.Note = ev.Text
		}
		c.AddMemoryRecall(r)
	case MessageEventMemoryRecallProgress:
		c.UpdateMemoryRecall(ev.Text, ev.ToolStartTime)
	case MessageEventTaskProgress:
		c.UpdateTaskProgress(ev.TaskProgress)
	case MessageEventAttachment:
		c.AddAttachment(ev.Attachment)
	case MessageEventUserMessage:
		if ev.Markdown {
			c.AddSendMessageMarkdown(ev.Text)
		} else {
			c.AddSendMessageAttachments(ev.Text, ev.Attachments)
		}
	default:
		return false
	}
	return true
}

// holdChild holds ev back when it is nested under a tool call that no
// turn shows yet, and reports whether it did.
func (c *Component) holdChild(ev MessageEvent) bool {
	switch ev.Type {
	case MessageEventToolCall, MessageEventToolRunning, MessageEventToolResult, MessageEventChildResult:
	default:
		return false
	}
	if ev.ParentToolCallID == "" || c.parentTurn(ev.ParentToolCallID) != nil {
		return false
	}
	if c.heldChildren == nil {
		c.heldChildren = make(map[string][]MessageEvent)
	}
	c.heldChildren[ev.ParentToolCallID] = append(c.heldChildren[ev.ParentToolCallID], ev)
	return true
}

// Close releases the resources owned by this Component.
func (c *Component) Close() error {
	c.closeTranscript()
	var errs []error
	if c.boxGraphics != nil {
		errs = append(errs, c.boxGraphics.Close())
		c.boxGraphics = nil
	}
	errs = append(errs, c.closeStatusBars())
	return errors.Join(errs...)
}

// resetContent clears turns, reasoning, progress, and the message list.
func (c *Component) resetContent() {
	c.closeTranscript()
	c.currentTurn = nil
	c.turnNode = nil
	clear(c.heldChildren)
	c.hoveredToolTurn = nil
	c.hoveredTool = nil
	c.breakReasoning()
	c.reasoningEntries = nil
	c.reasoningStreamComp = nil
	if c.reasoningAnnotation != nil {
		c.messages.Remove(c.reasoningAnnotation)
		c.reasoningAnnotation = nil
	}
	if c.progress != nil {
		c.progress.Close()
		c.progress = nil
		c.progressNode = nil
	}
	c.queuedNodes = nil
	if c.stash != nil {
		c.stash.queued = nil
	}
	c.sentAttachments = nil
	clear(c.sentText)
	c.plainSent = nil
	c.senders = nil
	c.jumpHovered = false
	c.pin.hovered = false
	c.msg.Reset()
	c.tail = nil
	c.tailMd = nil
	c.tailHandler = nil
	c.messages.Reset()
}

// AddPrompt creates a prompt in the messages list.
// When options is non-empty, a Selection widget is shown.
// When options is empty, the question title is rendered as a message and
// the main inputbox is used for free-form text entry (freeInputPrompt mode).
// If body is non-empty it is rendered as markdown above the prompt.
// If a prompt is already active, it is dismissed (nil sent on old channel)
// and the returned channel is the old one; otherwise it is nil.
func (c *Component) AddPrompt(
	title, header, body string,
	options []PromptEventOption,
	multiSelect bool,
	resultCh chan<- []string,
) chan<- []string {
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	var oldCh chan<- []string
	if c.activePromptNode != nil || c.freeInputPrompt {
		oldCh = c.promptResult
		c.removePrompt()
	}

	// Render optional body as markdown before the selection.
	if body != "" {
		var resp component.Responsive
		md, err := markdown.NewWithConfig(body, *c.cfg.MarkdownConfig)
		if err != nil {
			resp = component.NewResponsiveString(body,
				component.StringResponsiveConfig{
					NoSplitWords: true,
					StringConfig: c.cfg.ReceiveMessageStringConfig,
				})
		} else {
			resp = md
		}
		resp = component.NewSpan(resp, c.cfg.ReceiveMessageSpanConfig)
		c.promptBodyNode = new(component.ListNode)
		*c.promptBodyNode = c.messages.PushBack(resp)
	}

	if len(options) == 0 {
		// Free-form prompt: render the question as a receive message and
		// let the user type into the main inputbox.
		label := title
		if header != "" {
			label = header + ": " + title
		}
		c.activePromptNode = new(component.ListNode)
		*c.activePromptNode = c.messages.PushBack(c.promptQuestion(label))
		c.freeInputPrompt = true
		c.promptResult = resultCh
		c.moveTrailingToBack()
		c.stashCompose()
		return oldCh
	}

	selOptions := make([]SelectionOption, len(options))
	for i, o := range options {
		selOptions[i] = SelectionOption(o)
	}
	sel := NewSelection(title, header, selOptions, multiSelect, c.cfg.SelectionConfig)
	c.activePrompt = sel
	c.promptResult = resultCh
	c.activePromptNode = new(component.ListNode)
	*c.activePromptNode = c.messages.PushBack(sel)
	c.moveTrailingToBack()
	return oldCh
}

// removePrompt removes the active prompt node (and optional body node)
// from the messages list without touching the result channel.
func (c *Component) removePrompt() {
	if c.activePromptNode == nil && c.activePrompt == nil && !c.freeInputPrompt {
		return
	}
	if c.promptBodyNode != nil {
		c.messages.Remove(c.promptBodyNode)
		c.promptBodyNode = nil
	}
	if c.activePromptNode != nil {
		c.messages.Remove(c.activePromptNode)
	}
	c.activePrompt = nil
	c.activePromptNode = nil
	c.promptResult = nil
	c.freeInputPrompt = false
	c.promptAnswer, c.promptAnswerOf = Draft{}, ""
	c.restoreCompose()
}

// promptQuestion renders the question a prompt answered in the compose
// input asks.
func (c *Component) promptQuestion(label string) component.Responsive {
	return component.NewSpan(
		component.NewResponsiveString(label,
			component.StringResponsiveConfig{
				NoSplitWords: true,
				StringConfig: c.cfg.ReceiveMessageStringConfig,
			}),
		c.cfg.ReceiveMessageSpanConfig,
	)
}

// composeStash is the compose state a prompt answered in the compose
// input sets aside: the draft, and the queued follow-ups, which would
// otherwise read as part of the answer or be recalled into it.
type composeStash struct {
	draft  Draft
	queued []component.Responsive
}

// stashCompose empties the compose input and hides the queued messages
// for a prompt to be answered there. Only the first call before
// restoreCompose has effect.
func (c *Component) stashCompose() {
	if c.stash != nil {
		return
	}
	s := &composeStash{draft: c.TakeDraft()}
	for _, node := range c.queuedNodes {
		s.queued = append(s.queued, c.messages.Remove(node))
	}
	c.queuedNodes = nil
	c.stash = s
}

// restoreCompose gives back what stashCompose set aside, replacing
// whatever the prompt left in the compose input.
func (c *Component) restoreCompose() {
	s := c.stash
	if s == nil {
		return
	}
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.stash = nil
	c.RestoreDraft(s.draft)
	for _, resp := range s.queued {
		node := new(component.ListNode)
		*node = c.messages.PushBack(resp)
		c.queuedNodes = append(c.queuedNodes, node)
	}
	c.moveTrailingToBack()
}

// HasFreeInputPrompt returns true if a free-form text prompt is active.
func (c *Component) HasFreeInputPrompt() bool {
	return c.freeInputPrompt
}

// PrepareFreeInputSubmit extracts text from the main inputbox, removes the
// prompt, and returns the result channel and typed text.
// Returns (nil, "") if no free-form prompt is active or text is empty.
func (c *Component) PrepareFreeInputSubmit() (chan<- []string, string) {
	if !c.freeInputPrompt {
		return nil, ""
	}
	text := strings.TrimSpace(c.input.Text())
	if text == "" {
		return nil, ""
	}
	c.input.Clear()
	c.AddSendMessage(text)
	ch := c.promptResult
	c.removePrompt()
	return ch, text
}

// HasActivePrompt returns true if a prompt is currently active.
func (c *Component) HasActivePrompt() bool {
	return c.activePrompt != nil
}

// PromptMoveUp moves the prompt cursor up.
func (c *Component) PromptMoveUp() {
	if c.activePrompt != nil {
		c.activePrompt.MoveUp()
	}
}

// PromptMoveDown moves the prompt cursor down.
func (c *Component) PromptMoveDown() {
	if c.activePrompt != nil {
		c.activePrompt.MoveDown()
	}
}

// PromptToggle toggles the current item (multiSelect only).
func (c *Component) PromptToggle() {
	if c.activePrompt != nil {
		c.activePrompt.Toggle()
	}
}

// PreparePromptSelect removes the prompt and returns the result
// channel and selected values. The caller must send vals on ch
// outside the lock. Returns (nil, nil) if no prompt is active, or
// if nothing is selected: a multiSelect prompt with no boxes checked
// stays open rather than sending nil, which the prompter reads as a
// dismissal.
func (c *Component) PreparePromptSelect() (chan<- []string, []string) {
	if c.activePrompt == nil {
		return nil, nil
	}
	vals := c.activePrompt.Selected()
	if len(vals) == 0 {
		return nil, nil
	}
	ch := c.promptResult
	c.removePrompt()
	return ch, vals
}

// PreparePromptDismiss removes the prompt and returns the result
// channel. The caller must send nil on ch outside the lock.
// Returns nil if no prompt is active.
func (c *Component) PreparePromptDismiss() chan<- []string {
	if c.activePrompt == nil && !c.promptInputMode && !c.freeInputPrompt {
		return nil
	}
	c.removePromptInput()
	ch := c.promptResult
	c.removePrompt()
	return ch
}

// PromptInputMode returns true if the prompt is in text input mode.
func (c *Component) PromptInputMode() bool {
	return c.promptInputMode
}

// StartPromptInput transitions from selection mode to text input mode,
// in which the answer is typed into the compose input, with the draft
// and queued messages set aside until the prompt goes. Returns false if
// no prompt is active or the current option does not require input.
func (c *Component) StartPromptInput() bool {
	if c.activePrompt == nil || !c.activePrompt.CursorRequiresInput() {
		return false
	}
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)

	c.promptLabel = c.activePrompt.CursorLabel()
	label := c.promptLabel
	if c.activePrompt.header != "" {
		label = c.activePrompt.header + ": " + label
	}
	label += " (type below, Enter to send, Ctrl-C to go back)"

	// The selection gives way to the question it now asks, keeping
	// activePrompt so that HasActivePrompt still holds until dismissal.
	if c.activePromptNode != nil {
		c.messages.Remove(c.activePromptNode)
	}
	c.activePromptNode = new(component.ListNode)
	*c.activePromptNode = c.messages.PushBack(c.promptQuestion(label))
	c.moveTrailingToBack()
	c.stashCompose()
	if c.promptAnswerOf == c.promptLabel {
		c.RestoreDraft(c.promptAnswer)
	}
	c.promptInputMode = true
	return true
}

// CancelPromptInput leaves text input mode for the options of the
// prompt, keeping what was typed for when the same option is picked
// again. It reports whether the prompt was in text input mode.
func (c *Component) CancelPromptInput() bool {
	if !c.promptInputMode || c.activePrompt == nil {
		return false
	}
	maxOff, scrolled := c.scrollState()
	defer c.restoreScroll(maxOff, scrolled)
	c.promptAnswer, c.promptAnswerOf = c.TakeDraft(), c.promptLabel
	c.removePromptInput()
	if c.activePromptNode != nil {
		c.messages.Remove(c.activePromptNode)
	}
	c.activePromptNode = new(component.ListNode)
	*c.activePromptNode = c.messages.PushBack(c.activePrompt)
	c.moveTrailingToBack()
	c.restoreCompose()
	return true
}

// removePromptInput leaves text input mode.
func (c *Component) removePromptInput() {
	c.promptInputMode = false
	c.promptLabel = ""
}

// PreparePromptInputSubmit removes the prompt, giving the compose input
// back its draft, and returns the result channel, the selected label,
// and the typed text.
// Returns (nil, "", "") if not in input mode or text is empty.
func (c *Component) PreparePromptInputSubmit() (chan<- []string, string, string) {
	if !c.promptInputMode {
		return nil, "", ""
	}
	text := strings.TrimSpace(c.input.Text())
	if text == "" {
		return nil, "", ""
	}
	label := c.promptLabel
	ch := c.promptResult
	c.removePromptInput()
	c.removePrompt()
	return ch, label, text
}

func (c *Component) boxWidth(width int) int {
	return int(float64(width) * float64(c.cfg.InputRowColumns) / float64(component.MaxCols))
}

// minMessagesRows is the number of message rows the compose box must
// always leave visible so a growing input never hides the conversation.
const minMessagesRows = 2

// barHeight returns the rows reserved for the status bar. The bar
// yields its row rather than starving the transcript on tiny viewports.
func (c *Component) barHeight() int {
	if c.statusBar == nil || c.height <= minMessagesRows {
		return 0
	}
	return 1
}

// drawStatusBarImages draws the status bar's images over the dialogue
// drawn to w, cut off at its edges unless they overflow. Draw leaves
// them out.
func (c *Component) drawStatusBarImages(w term.Writer) {
	if c.barHeight() == 0 {
		return
	}
	c.statusBar.drawImages(term.BoundsCheckWriter(c.width, c.height, w), c.height)
}

// SetStatusBarState applies fn to the status bar state. A disabled bar
// shows the state once it is enabled.
func (c *Component) SetStatusBarState(fn func(*StatusBarState)) {
	fn(&c.barState)
	state := c.barState
	if c.otherBar != nil {
		c.otherBar.SetState(func(s *StatusBarState) { *s = state })
	}
	if c.statusBar == nil {
		return
	}
	c.statusBar.SetState(func(s *StatusBarState) { *s = state })
	if c.shadedBar.setRunning(state.Active, c.interrupter) {
		// The effect only repaints on its own ticker, so the frame
		// that starts or ends it needs a wakeup of its own.
		_ = c.interrupter.Interrupt(context.Background())
	}
}

// StatusBarState returns a copy of the status bar state, or the zero
// value when the bar is disabled.
func (c *Component) StatusBarState() StatusBarState {
	if c.statusBar == nil {
		return StatusBarState{}
	}
	return c.statusBar.State()
}

// boxHeight returns the compose box height capped so it never consumes
// the whole viewport. The editor's frame and content can report a height
// taller than the screen for long buffers; without a cap the messages row
// collapses to zero and stale conversation rows show through the input.
// The capped box scrolls its content internally instead.
func (c *Component) boxHeight(width int) int {
	h := c.box.Height(width)
	if c.height <= 0 {
		return h
	}
	maxH := c.height - minMessagesRows - c.barHeight()
	const minH = 3 // top border + one content row + bottom border
	if maxH < minH {
		maxH = minH
	}
	if h > maxH {
		return maxH
	}
	return h
}

const maxToolArgs = 100

// formatToolArgs converts a JSON arguments string into a human-readable
// key=value representation. Falls back to the raw string on parse error.
func formatToolArgs(jsonArgs string) string {
	if jsonArgs == "" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(jsonArgs), &m); err != nil {
		return jsonArgs
	}
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		v := m[k]
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok && s == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(k)
		b.WriteByte('=')
		switch v := v.(type) {
		case string:
			b.WriteString(strings.ReplaceAll(v, "\n", " "))
		default:
			data, _ := json.Marshal(v)
			b.Write(data)
		}
	}
	return b.String()
}

// moveTrailingToBack keeps the progress checklist and the queued
// messages at the end of the transcript as new content streams in.
func (c *Component) moveTrailingToBack() {
	c.moveProgressToBack()
	c.moveQueuedToBack()
}

func (c *Component) moveQueuedToBack() {
	for i, node := range c.queuedNodes {
		resp := c.messages.Remove(node)
		c.queuedNodes[i] = new(component.ListNode)
		*c.queuedNodes[i] = c.messages.PushBack(resp)
	}
}

func (c *Component) moveProgressToBack() {
	if c.progressNode == nil {
		return
	}
	progressResp := c.messages.Remove(c.progressNode)
	c.progressNode = new(component.ListNode)
	*c.progressNode = c.messages.PushBack(progressResp)
}

// clearProgress removes the task progress checklist from the message
// list. It is called when the user submits a new message so that
// completed tasks from the previous turn do not persist.
func (c *Component) clearProgress() {
	if c.progress == nil {
		return
	}
	c.messages.Remove(c.progressNode)
	c.progress.Close()
	c.progress = nil
	c.progressNode = nil
}

func (c *Component) closeTranscript() {
	node, ok := c.messages.Front()
	for ok {
		if turn, isTurn := node.Value().(*Turn); isTurn {
			turn.Close()
		}
		if md, _, isMarkdown := transcriptMarkdown(node.Value()); isMarkdown {
			_ = md.Close()
		}
		node, ok = node.Next()
	}
}

func (c *Component) ensureCurrentTurn() {
	if c.currentTurn != nil {
		return
	}
	c.currentTurn = NewTurn(&c.cfg, c.interrupter)
	c.currentTurn.root = true
	c.currentTurn.mode = c.collapseMode
	c.turnNode = new(component.ListNode)
	if anchor := c.promptAnchorNode(); anchor != nil {
		*c.turnNode = c.messages.InsertBefore(c.currentTurn, *anchor)
	} else {
		*c.turnNode = c.messages.PushBack(c.currentTurn)
	}
}

// spacer returns a Responsive component that occupies height rows
// and draws nothing. It is used to separate messages with visible
// backgrounds from their neighbours without leaking the background
// color into the gap.
func spacer(height int) component.Responsive {
	return component.FuncResponsive(nopDraw{}, func(int) int { return height })
}

type nopDraw struct{}

func (nopDraw) Resize(int, int)  {}
func (nopDraw) Draw(term.Writer) {}
