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
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/component/comptest"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	"unstable.build/rune/internal/component/asciiart"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/imageuri/imageuritest"
	"unstable.build/rune/internal/component/markdown"
)

var (
	_ tui.Component        = (*Component)(nil)
	_ component.Responsive = (*Component)(nil)
)

func TestComponentImageLifetime(t *testing.T) {
	for _, dispose := range []string{"reset", "close"} {
		t.Run(dispose, func(t *testing.T) {
			var data bytes.Buffer
			require.NoError(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 10, 240))))
			cfg := DefaultMarkdownConfig()
			cfg.FS = turnImageFS{"/images/picture.png": data.Bytes(), "images/picture.png": data.Bytes()}
			cfg.Storage = storagestub.NewInMemoryService()
			cfg.Interrupter = term.NopInterrupter()
			comp := NewComponent(ComponentConfig{MarkdownConfig: cfg})
			t.Cleanup(func() { require.NoError(t, comp.Close()) })
			var previews []*markdown.Component
			for _, id := range []string{"first", "second"} {
				comp.AddToolCall(id, "capture", "", "")
				comp.AddToolCallImage(id, "/images/picture.png", "preview")
				previews = append(previews, comp.currentTurn.tools[id].images[0])
				comp.AddReceiveMessage("![assistant](/images/picture.png)")
			}
			comp.eachTranscriptMarkdown(func(md *markdown.Component, _ term.Coordinates) {
				previews = append(previews, md)
			})
			require.Len(t, previews, 4)
			w := term.NewStringWriter(30, 20)
			w.SetContext = term.ContextWithCellPixelSize(context.Background(), 10, 20)
			for _, md := range previews {
				require.Eventually(t, func() bool {
					md.Resize(30, 20)
					md.Draw(w)
					return md.Height(30) > 10
				}, time.Second, time.Millisecond, "replayed previews must load after answer breaks")
			}
			comp.AddReceiveMessage("later answer")
			for _, md := range previews {
				md.Draw(w)
				assert.Greater(t, md.Height(30), 10)
			}
			if dispose == "reset" {
				comp.Reset()
			} else {
				require.NoError(t, comp.Close())
			}
		})
	}
}

type componentImageFS func(string, int, os.FileMode) (workspaceapi.File, error)

func (fs componentImageFS) OpenFile(path string, flag int, mode os.FileMode) (workspaceapi.File, error) {
	return fs(path, flag, mode)
}

func TestComponentImageLoadingAcrossBreak(t *testing.T) {
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 10, 240))))
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	cfg := DefaultMarkdownConfig()
	cfg.FS = componentImageFS(func(path string, flag int, mode os.FileMode) (workspaceapi.File, error) {
		close(started)
		<-release
		return (turnImageFS{"/images/picture.png": data.Bytes()}).OpenFile(path, flag, mode)
	})
	cfg.Storage = storagestub.NewInMemoryService()
	cfg.Interrupter = term.NopInterrupter()
	comp := NewComponent(ComponentConfig{MarkdownConfig: cfg})
	t.Cleanup(func() { require.NoError(t, comp.Close()) })
	comp.AddToolCall("image", "capture", "", "")
	comp.AddToolCallImage("image", "/images/picture.png", "preview")
	turn := comp.currentTurn
	w := term.NewStringWriter(30, 20)
	w.SetContext = term.ContextWithCellPixelSize(context.Background(), 10, 20)
	turn.Resize(30, 20)
	turn.Draw(w)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("image load did not start")
	}
	comp.AddReceiveMessage("answer")
	comp.AddReceiveMessage("later answer")
	unblock()
	require.Eventually(t, func() bool {
		turn.Resize(30, 20)
		turn.Draw(w)
		return turn.tools["image"].images[0].Height(30) == 14
	}, time.Second, time.Millisecond)
}

func TestComponentDisposesDeferredImages(t *testing.T) {
	for _, dispose := range []string{"reset", "close"} {
		t.Run(dispose, func(t *testing.T) {
			var data bytes.Buffer
			require.NoError(t, png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 10, 240))))
			cfg := DefaultMarkdownConfig()
			cfg.FS = turnImageFS{"/images/picture.png": data.Bytes(), "images/picture.png": data.Bytes()}
			cfg.Storage = storagestub.NewInMemoryService()
			cfg.Interrupter = term.NopInterrupter()
			comp := NewComponent(ComponentConfig{MarkdownConfig: cfg})
			t.Cleanup(func() { require.NoError(t, comp.Close()) })
			comp.AddToolCall("image", "capture", "", "")
			comp.AddToolCallImage("image", "/images/picture.png", "preview")
			preview := comp.currentTurn.tools["image"].images[0]
			comp.AddReceiveMessageChunk("![assistant](/images/picture.png)")
			assistant := comp.tailMd
			if dispose == "reset" {
				comp.Reset()
			} else {
				require.NoError(t, comp.Close())
			}
			w := term.NewStringWriter(30, 20)
			w.SetContext = term.ContextWithCellPixelSize(context.Background(), 10, 20)
			for _, md := range []*markdown.Component{preview, assistant} {
				for deadline := time.Now().Add(100 * time.Millisecond); time.Now().Before(deadline); {
					md.Resize(30, 20)
					md.Draw(w)
					require.LessOrEqual(t, md.Height(30), 10, "disposed images must not start loading")
					time.Sleep(time.Millisecond)
				}
			}
		})
	}
}

func TestComponentDraw(t *testing.T) {
	for i := range 2 {
		var desc string
		if i == 0 {
			desc = "resize before adding history"
		} else {
			desc = "resize after adding history"
		}

		t.Run(desc, func(t *testing.T) {
			comp := NewComponent(ComponentConfig{})
			if i == 0 {
				comp.Resize(20, 10)
			}

			comp.AddSendMessage("wasup bro")
			comp.AddReceiveMessage("I am a AI assistant blabla.")
			comp.AddSendMessage("Speak in bro.")
			comp.AddReceiveMessage("Yo, wa'tup.")

			if i == 1 {
				comp.Resize(20, 10)
			}

			w := term.NewStringWriter(21, 11)
			tests := []comptest.TestCase{
				{
					Action:   func() {},
					Expected: "wasup bro            \nI am a AI assistant  \nblabla.              \n                     \nSpeak in bro.        \nYo, wa'tup.          \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
				},
				{
					Action: func() {
						comp.AddSendMessage("This is rather bore")
						comp.AddSendMessage("This is rather bore")
						comp.AddSendMessage("This is rather bore")
					},
					Expected: "                     \nSpeak in bro.        \nYo, wa'tup.          \n                     \nThis is rather bore  \nThis is rather bore  \nThis is rather bore  \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
				},
				{
					Action: func() {
						assert.True(t, comp.SeekUp())
						assert.True(t, comp.SeekUp())
						assert.True(t, comp.SeekUp())
						assert.False(t, comp.SeekUp())
					},
					Expected: "wasup bro            \nI am a AI assistant  \nblabla.              \n                     \nSpeak in bro.        \nYo, wa'tup.          \n         \uf063           \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
				},
				{
					Action: func() {
						assert.True(t, comp.SeekDown())
						assert.True(t, comp.SeekDown())
						assert.True(t, comp.SeekDown())
						assert.False(t, comp.SeekDown())
					},
					Expected: "                     \nSpeak in bro.        \nYo, wa'tup.          \n                     \nThis is rather bore  \nThis is rather bore  \nThis is rather bore  \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
				},
				{
					Action: func() {
						comp.AddReceiveMessageChunk("1234")
						comp.Reset()
						comp.AddReceiveMessageChunk("1234")
					},
					Expected: `1234                 
                     
                     
                     
                     
                     
                     
 ┌──────────────┐    
 │              │    
 └──────────────┘    
                     `,
				},
			}
			comptest.TestComponent(t, comp, w, tests)
		})
	}
}

func TestComponentScrollPreservedOnAppend(t *testing.T) {
	// 10 single-line messages in a 20x10 viewport.
	// Messages area = 7 rows (10 − 3 for input box).
	// MaxOffset = 10 − 7 = 3.
	type testCase struct {
		name                string
		seekUpCount         int
		expectedAfterScroll string
		expectedAfterAppend string
	}

	cases := []testCase{
		{
			name:        "at bottom",
			seekUpCount: 0,
			expectedAfterScroll: "" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			// Not scrolled up: viewport follows new content.
			expectedAfterAppend: "" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				"appended             \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name:        "mid scroll",
			seekUpCount: 2,
			expectedAfterScroll: "" +
				"line2                \n" +
				"line3                \n" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			// Scrolled up: viewport stays put.
			expectedAfterAppend: "" +
				"line2                \n" +
				"line3                \n" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name:        "max scroll",
			seekUpCount: 3,
			expectedAfterScroll: "" +
				"line1                \n" +
				"line2                \n" +
				"line3                \n" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			// Scrolled all the way up: viewport stays put.
			expectedAfterAppend: "" +
				"line1                \n" +
				"line2                \n" +
				"line3                \n" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			comp := NewComponent(ComponentConfig{})
			comp.Resize(20, 10)
			for i := range 10 {
				comp.AddSendMessage(fmt.Sprintf("line%d", i+1))
			}
			w := term.NewStringWriter(21, 11)

			comptest.TestComponent(t, comp, w, []comptest.TestCase{
				{
					Action: func() {
						for range tc.seekUpCount {
							assert.True(t, comp.SeekUp())
						}
					},
					Expected: tc.expectedAfterScroll,
				},
				{
					Action: func() {
						comp.AddSendMessage("appended")
					},
					Expected: tc.expectedAfterAppend,
				},
			})
		})
	}
}

func TestComponentScrollPreservedOnInPlaceGrowth(t *testing.T) {
	type testCase struct {
		name                string
		setup               func(*Component)
		seekUpCount         int
		mutate              func(*Component)
		expectedAfterScroll string
		expectedAfterMutate string
	}

	cases := []testCase{
		{
			name:        "streaming at bottom",
			setup:       func(c *Component) { c.AddReceiveMessageChunk("a") },
			seekUpCount: 0,
			mutate:      func(c *Component) { c.AddReceiveMessageChunk("\n\nb\n\nc") },
			expectedAfterScroll: "" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				"a                    \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"line10               \n" +
				"a                    \n" +
				"                     \n" +
				"b                    \n" +
				"                     \n" +
				"c                    \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name:        "streaming mid scroll",
			setup:       func(c *Component) { c.AddReceiveMessageChunk("a") },
			seekUpCount: 2,
			mutate:      func(c *Component) { c.AddReceiveMessageChunk("\n\nb\n\nc") },
			expectedAfterScroll: "" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name:        "reasoning at bottom",
			setup:       func(c *Component) { c.AddReasoningChunk("a") },
			seekUpCount: 0,
			mutate:      func(c *Component) { c.AddReasoningChunk("\n\nb\n\nc") },
			expectedAfterScroll: "" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				"a                    \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"a                    \n" +
				"                     \n" +
				"b                    \n" +
				"                     \n" +
				"c                    \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name:        "reasoning mid scroll",
			setup:       func(c *Component) { c.AddReasoningChunk("a") },
			seekUpCount: 2,
			mutate:      func(c *Component) { c.AddReasoningChunk("\n\nb\n\nc") },
			expectedAfterScroll: "" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name:        "tool call at bottom",
			setup:       func(c *Component) { c.AddToolCall("t1", "bash", "{}", "run") },
			seekUpCount: 0,
			mutate: func(c *Component) {
				c.CompleteToolCall("t1", "bash", "{}", "run", "out1\nout2\nout3", false)
			},
			expectedAfterScroll: "" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				"⚙ bash run           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				"✓ bash run           \n" +
				"out1                 \n" +
				"out2                 \n" +
				"out3                 \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name:        "tool call mid scroll",
			setup:       func(c *Component) { c.AddToolCall("t1", "bash", "{}", "run") },
			seekUpCount: 2,
			mutate: func(c *Component) {
				c.CompleteToolCall("t1", "bash", "{}", "run", "out1\nout2\nout3", false)
			},
			expectedAfterScroll: "" +
				"line3                \n" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"line3                \n" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name: "shrink at bottom",
			setup: func(c *Component) {
				c.AddQueuedMessage("q1")
				c.AddQueuedMessage("q2")
			},
			seekUpCount: 0,
			mutate:      func(c *Component) { c.RemoveLastQueuedMessage() },
			expectedAfterScroll: "" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				"󰄝  q1                \n" +
				"󰄝  q2                \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				"󰄝  q1                \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name: "shrink mid scroll",
			setup: func(c *Component) {
				c.AddQueuedMessage("q1")
				c.AddQueuedMessage("q2")
			},
			seekUpCount: 2,
			mutate:      func(c *Component) { c.RemoveLastQueuedMessage() },
			expectedAfterScroll: "" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name:        "compose box growth at bottom",
			setup:       func(*Component) {},
			seekUpCount: 0,
			mutate:      func(c *Component) { c.Input().SetText("x\ny\nz") },
			expectedAfterScroll: "" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"line6                \n" +
				"line7                \n" +
				"line8                \n" +
				"line9                \n" +
				"line10               \n" +
				" ┌──────────────┐    \n" +
				" │x             │    \n" +
				" │y             │    \n" +
				" │z             │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			name:        "compose box growth mid scroll",
			setup:       func(*Component) {},
			seekUpCount: 2,
			mutate:      func(c *Component) { c.Input().SetText("x\ny\nz") },
			expectedAfterScroll: "" +
				"line2                \n" +
				"line3                \n" +
				"line4                \n" +
				"line5                \n" +
				"line6                \n" +
				"line7                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
			expectedAfterMutate: "" +
				"line2                \n" +
				"line3                \n" +
				"line4                \n" +
				"line5                \n" +
				"         \uf063           \n" +
				" ┌──────────────┐    \n" +
				" │x             │    \n" +
				" │y             │    \n" +
				" │z             │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			comp := NewComponent(ComponentConfig{})
			comp.Resize(20, 10)
			for i := range 10 {
				comp.AddSendMessage(fmt.Sprintf("line%d", i+1))
			}
			tc.setup(comp)
			w := term.NewStringWriter(21, 11)
			// Settle the setup's own height change before scrolling, as a
			// frame would have been drawn before the user could scroll.
			comp.Draw(w)

			comptest.TestComponent(t, comp, w, []comptest.TestCase{
				{
					Action: func() {
						for range tc.seekUpCount {
							assert.True(t, comp.SeekUp())
						}
					},
					Expected: tc.expectedAfterScroll,
				},
				{
					Action:   func() { tc.mutate(comp) },
					Expected: tc.expectedAfterMutate,
				},
			})
		})
	}
}

func TestComponentQueuedMessagesRenderAndRemove(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddQueuedMessage("first")
				comp.AddQueuedMessage("second")
			},
			Expected: "󰄝  first             \n" +
				"󰄝  second            \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			Action: func() {
				comp.RemoveLastQueuedMessage()
			},
			Expected: "󰄝  first             \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
	assert.Equal(t, 1, comp.QueueLen())
}

func TestComponentToggleContractedPreservesVisibleAnchor(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(40, 12)
	for _, id := range []string{"c1", "c2", "c3"} {
		comp.AddToolCall(id, "read_file", `{}`, id+".go")
		comp.CompleteToolCall(id, "read_file", `{}`, id+".go", strings.Repeat("file data\n", 20), false)
	}

	w := term.NewStringWriter(41, 13)
	comptest.TestComponent(t, comp, w, []comptest.TestCase{
		{
			Action: func() {},
			Expected: "file data                                \n" +
				"...                                      \n" +
				"✓ read_file c3.go                        \n" +
				"file data                                \n" +
				"file data                                \n" +
				"file data                                \n" +
				"file data                                \n" +
				"file data                                \n" +
				"...                                      \n" +
				"   ┌───────────────────────────────┐     \n" +
				"   │                               │     \n" +
				"   └───────────────────────────────┘     \n" +
				"                                         ",
		},
		{
			Action: func() {
				for range 6 {
					assert.True(t, comp.SeekUp())
				}
			},
			Expected: "...                                      \n" +
				"✓ read_file c2.go                        \n" +
				"file data                                \n" +
				"file data                                \n" +
				"file data                                \n" +
				"file data                                \n" +
				"file data                                \n" +
				"...                                      \n" +
				"                   \uf063                     \n" +
				"   ┌───────────────────────────────┐     \n" +
				"   │                               │     \n" +
				"   └───────────────────────────────┘     \n" +
				"                                         ",
		},
		{
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "├─ ✓ read_file c1.go                     \n" +
				"├─ ✓ read_file c2.go                     \n" +
				"└─ ✓ read_file c3.go                     \n" +
				"Press <ctrl-o> to expand                 \n" +
				"                                         \n" +
				"                                         \n" +
				"                                         \n" +
				"                                         \n" +
				"                                         \n" +
				"   ┌───────────────────────────────┐     \n" +
				"   │                               │     \n" +
				"   └───────────────────────────────┘     \n" +
				"                                         ",
		},
		{
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "...                                      \n" +
				"✓ read_file c2.go                        \n" +
				"file data                                \n" +
				"file data                                \n" +
				"file data                                \n" +
				"file data                                \n" +
				"file data                                \n" +
				"...                                      \n" +
				"                   \uf063                     \n" +
				"   ┌───────────────────────────────┐     \n" +
				"   │                               │     \n" +
				"   └───────────────────────────────┘     \n" +
				"                                         ",
		},
	})
}

func TestComponentQueuedMessagesStayAtBottom(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			// Queue a message, then receive assistant content.
			// The queued message should stay below the assistant text.
			Action: func() {
				comp.AddQueuedMessage("follow up")
				comp.AddReceiveMessageChunk("hello world")
			},
			Expected: "hello world          \n" +
				"                     \n" +
				"󰄝  follow up         \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			// Add a tool call while queued message exists.
			// The queued message should stay below the tool call.
			Action: func() {
				comp.AddToolCall("c1", "read_file", "", "Reading file")
			},
			Expected: "hello world          \n" +
				"                     \n" +
				"⚙ read_file Reading  \n" +
				"󰄝  follow up         \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
	assert.Equal(t, 1, comp.QueueLen())
}

func TestComponentInputPosition(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	assert.Equal(t, term.Coordinates{Y: 7, X: 1}, comp.InputPosition())
}

func TestComponentMessagesPosition(t *testing.T) {
	comp := NewComponent(ComponentConfig{MessagesRowConfig: component.SpanConfig{
		PadVertical:      2,
		PadHorizontal:    2,
		ContentAlignment: component.AlignmentCentered,
	}})
	comp.Resize(20, 10)

	assert.Equal(t, term.Coordinates{Y: 1, X: 1}, comp.MessagesPosition())
}

func TestComponentResetWhileStreaming(t *testing.T) {
	comp := NewComponent(ComponentConfig{MessagesRowConfig: component.SpanConfig{
		ContentAlignment: component.AlignmentCentered,
	}})
	comp.Resize(20, 10)
	assert.NotPanics(t, func() {
		comp.AddReceiveMessageChunk("1234")
		comp.Reset()
		comp.AddReceiveMessageChunk("1234")
	})
}

func TestComponentApplyEvent(t *testing.T) {
	tests := []struct {
		name    string
		ev      MessageEvent
		applied bool
		shown   string
	}{
		{name: "text", ev: MessageEvent{Type: MessageEventText, Text: "streamed"}, applied: true, shown: "streamed"},
		{name: "warning", ev: MessageEvent{Type: MessageEventWarning, Text: "careful"}, applied: true, shown: "careful"},
		{name: "user message", ev: MessageEvent{Type: MessageEventUserMessage, Text: "asked"}, applied: true, shown: "asked"},
		{name: "detached tool call", ev: MessageEvent{
			Type: MessageEventToolCall, ToolCallID: "c1", ToolName: "talk_to_agent", Detached: true,
		}, applied: true, shown: "talk_to_agent"},
		{name: "prompt", ev: MessageEvent{Type: MessageEventPrompt, PromptTitle: "pick"}},
		{name: "prompt dismiss", ev: MessageEvent{Type: MessageEventPromptDismiss}},
		{name: "busy", ev: MessageEvent{Type: MessageEventBusy, Busy: true}},
		{name: "command", ev: MessageEvent{Type: MessageEventCommand, CommandName: "clear"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp := NewComponent(ComponentConfig{})
			comp.Resize(30, 10)

			assert.Equal(t, tt.applied, comp.ApplyEvent(tt.ev))

			w := term.NewStringWriter(30, 10)
			comp.Draw(w)
			require.NoError(t, w.Flush())
			if tt.shown != "" {
				assert.Contains(t, w.String(), tt.shown)
			} else {
				assert.False(t, comp.HasActivePrompt(), "a prompt is the handler's to show")
			}
		})
	}
}

func TestComponentToolCall(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReceiveMessageChunk("Let me read that.")
			},
			Expected: `Let me read that.    
                     
                     
                     
                     
                     
                     
 ┌──────────────┐    
 │              │    
 └──────────────┘    
                     `,
		},
		{
			Action: func() {
				comp.AddToolCall("c1", "read_file", "", "")
			},
			Expected: "Let me read that.    \n                     \n⚙ read_file          \n                     \n                     \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
		{
			Action: func() {
				comp.CompleteToolCall("c1", "read_file", "", "", "api_key: sk-123", false)
			},
			Expected: "Let me read that.    \n                     \n✓ read_file          \napi_key: sk-123      \n                     \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
		{
			Action: func() {
				comp.AddReceiveMessageChunk("Based on config.")
			},
			Expected: "Let me read that.    \n                     \n✓ read_file          \napi_key: sk-123      \nBased on config.     \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentToolCallBreaksTextStream(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReceiveMessageChunk("Hello ")
				comp.AddToolCall("c1", "read_file", "", "")
				comp.CompleteToolCall("c1", "read_file", "", "", "output", false)
				comp.AddReceiveMessageChunk("World")
			},
			Expected: "Hello                \n                     \n✓ read_file          \noutput               \nWorld                \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentDetachedToolCall(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReceiveMessageChunk("Hello ")
				comp.AddDetachedToolCall("peer", "talk_to_agent", "", "")
				comp.AddToolCall("c1", "read_file", "", "")
				comp.AddReceiveMessageBreak()
			},
			Expected: "Hello                \n                     \n⚙ talk_to_agent      \n✗ read_file          \ncanceled             \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
		{
			Action: func() {
				comp.CompleteToolCall("peer", "talk_to_agent", "", "", "agreed", false)
			},
			Expected: "Hello                \n                     \n✓ talk_to_agent      \nagreed               \n✗ read_file          \ncanceled             \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentAddAgentMessage(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddAgentMessage("quiet-owl", "Pick a name")
			},
			Expected: "\U000f06a9  quiet-owl         \nPick a name          \n                     \n                     \n                     \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentToolCallInsertedBeforeActivePrompt(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(40, 15)

	resultCh := make(chan []string, 1)
	w := term.NewStringWriter(41, 16)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddSendMessage("choose a db")
				comp.AddPrompt(
					"Which DB?",
					"DB",
					"questions=[...]",
					[]PromptEventOption{{Label: "Postgres"}, {Label: "SQLite"}},
					false,
					resultCh,
				)
				comp.AddToolCall("c1", "request_user_input", `{}`, "Which DB?")
			},
			Expected: "choose a db                              \n" +
				"? request_user_input Which DB?           \n" +
				"questions=[...]                          \n" +
				"                                         \n" +
				"Which DB?                           [DB] \n" +
				"                                         \n" +
				"> Postgres                               \n" +
				"  SQLite                                 \n" +
				"                                         \n" +
				" <up/down> <c-j/k> move · <enter> submit \n" +
				"                            <esc> cancel \n" +
				"                                         \n" +
				"   ┌───────────────────────────────┐     \n" +
				"   │                               │     \n" +
				"   └───────────────────────────────┘     \n" +
				"                                         ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentToolCallError(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddToolCall("c1", "read_file", "", "")
				comp.CompleteToolCall("c1", "read_file", "", "", "no such file", true)
			},
			Expected: `✗ read_file          
no such file         
                     
                     
                     
                     
                     
 ┌──────────────┐    
 │              │    
 └──────────────┘    
                     `,
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentToolOutputTruncation(t *testing.T) {
	comp := NewComponent(ComponentConfig{ToolResultMaxLines: 3})
	comp.Resize(20, 14)

	w := term.NewStringWriter(21, 15)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.CompleteToolCall("c1", "read_file", "", "", "line1111111111111111111"+
					"1111111111111111111111111111111111111111\nline2222222222"+
					"22222222222222222222222222\nline3\nline4\nline5", false)
			},
			Expected: "✓ read_file          \n" +
				"line1111111111111111 \n" +
				"11111111111111111111 \n" +
				"11111111111111111111 \n" +
				"111                  \n" +
				"line2222222222222222 \n" +
				"22222222222222222222 \n" +
				"line3                \n" +
				"...                  \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentResetWithActiveTool(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddToolCall("c1", "read_file", "", "\"y file\"")
			},
			Expected: `⚙ read_file "y file" 
                     
                     
                     
                     
                     
                     
 ┌──────────────┐    
 │              │    
 └──────────────┘    
                     `,
		},
		{
			Action: func() {
				comp.Reset()
			},
			Expected: `                     
                     
                     
                     
                     
                     
                     
 ┌──────────────┐    
 │              │    
 └──────────────┘    
                     `,
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentToolCallWithArgs(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddToolCall("c1", "read_file", `{"path":"/tmp/x"}`, "")
			},
			Expected: "⚙ read_file          \npath=/tmp/x          \n                     \n                     \n                     \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
		{
			Action: func() {
				comp.CompleteToolCall("c1", "read_file", `{"path":"/tmp/x"}`, "", "content", false)
			},
			Expected: "✓ read_file          \npath=/tmp/x          \ncontent              \n                     \n                     \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentToolCallArgsTruncated(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	longArgs := ""
	for i := range 110 {
		_ = i
		longArgs += "x"
	}

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddToolCall("c1", "rf", longArgs, "")
			},
			// 100 chars of args + "..." = 103 chars + "⚙ rf " = 108 chars
			// at width 21 this wraps across several lines
			Expected: "⚙ rf                 \nxxxxxxxxxxxxxxxxxxxx \nxxxxxxxxxxxxxxxxxxxx \nxxxxxxxxxxxxxxxxxxxx \nxxxxxxxxxxxxxxxxxxxx \nxxxxxxxxxxxxxxxxxxxx \n...                  \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentParallelToolCalls(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddToolCall("c1", "read_file", `{"path":"a"}`, "")
				comp.AddToolCall("c2", "read_file", `{"path":"b"}`, "")
			},
			Expected: "⚙ read_file          \npath=a               \n⚙ read_file          \npath=b               \n                     \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
		{
			// Tools stay in original order (in-place update).
			Action: func() {
				comp.CompleteToolCall("c1", "read_file", `{"path":"a"}`, "", "data_a", false)
			},
			Expected: "✓ read_file          \npath=a               \ndata_a               \n⚙ read_file          \npath=b               \n                     \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
		{
			Action: func() {
				comp.CompleteToolCall("c2", "read_file", `{"path":"b"}`, "", "data_b", false)
			},
			Expected: "✓ read_file          \npath=a               \ndata_a               \n✓ read_file          \npath=b               \ndata_b               \n                     \n ┌──────────────┐    \n │              │    \n └──────────────┘    \n                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentReasoningChunks(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReasoningChunk("Think")
			},
			Expected: "Think                \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			Action: func() {
				comp.AddReasoningChunk("ing hard")
			},
			Expected: "Thinking hard        \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentReasoningMarkdown(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			// Partial bold — markers not yet closed.
			Action: func() {
				comp.AddReasoningChunk("Plan **st")
			},
			Expected: "Plan **st            \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			// Complete bold — markers stripped.
			Action: func() {
				comp.AddReasoningChunk("eps** now")
			},
			Expected: "Plan steps now       \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentReasoningThenText(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReasoningChunk("Let me think...")
			},
			Expected: "Let me think...      \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			Action: func() {
				// Text arrival breaks reasoning; creates a new entry.
				comp.AddReceiveMessageChunk("Hello!")
			},
			Expected: "Let me think...      \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"Hello!               \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			Action: func() {
				// Subsequent text chunks append to text, not reasoning.
				comp.AddReceiveMessageChunk(" World")
			},
			Expected: "Let me think...      \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"Hello! World         \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentReasoningToolCallReasoning(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			// Iteration 1: reasoning before tool call
			Action: func() {
				comp.AddReasoningChunk("I should read")
				comp.AddReasoningChunk(" the file")
			},
			Expected: "I should read the    \n" +
				"file                 \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			// Tool call breaks reasoning
			Action: func() {
				comp.AddToolCall("c1", "read_file", "", "")
			},
			Expected: "I should read the    \n" +
				"file                 \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"⚙ read_file          \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			Action: func() {
				comp.CompleteToolCall("c1", "read_file", "", "", "data", false)
			},
			Expected: "I should read the    \n" +
				"file                 \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"✓ read_file          \n" +
				"data                 \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			// Iteration 2: new reasoning block after tool result
			Action: func() {
				comp.AddReasoningChunk("Now I know")
			},
			Expected: "file                 \n" +
				"                     \n" +
				"✓ read_file          \n" +
				"data                 \n" +
				"Now I know           \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			// Text breaks the second reasoning block
			Action: func() {
				comp.AddReceiveMessageChunk("The answer is 42.")
			},
			Expected: "✓ read_file          \n" +
				"data                 \n" +
				"Now I know           \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"The answer is 42.    \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentReasoningOnlyThenBreak(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReasoningChunk("Deep thought")
				// Break without any text (reasoning-only response + EventDone)
				comp.AddReceiveMessageBreak()
			},
			Expected: "Deep thought         \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			// New reasoning after break starts fresh
			Action: func() {
				comp.AddReasoningChunk("New thought")
			},
			Expected: "Deep thought         \n" +
				"                     \n" +
				"New thought          \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentResetDuringReasoning(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReasoningChunk("thinking")
			},
			Expected: "thinking             \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			Action: func() {
				comp.Reset()
			},
			Expected: "                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			// Reasoning after reset is independent
			Action: func() {
				comp.AddReasoningChunk("fresh")
			},
			Expected: "fresh                \n" +
				"                     \n" +
				"ctrl-o to collapse   \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentReasoningToggle(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(25, 10)

	w := term.NewStringWriter(26, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReasoningChunk("Thinking hard")
			},
			Expected: "Thinking hard             \n" +
				"                          \n" +
				"ctrl-o to collapse        \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
		{
			// Finalize reasoning, then add text
			Action: func() {
				comp.AddReceiveMessageChunk("Hello!")
			},
			Expected: "Thinking hard             \n" +
				"                          \n" +
				"ctrl-o to collapse        \n" +
				"Hello!                    \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
		{
			// Toggle to collapsed: reasoning hidden
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "Hello!                    \n" +
				"                          \n" +
				"ctrl-o to expand          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
		{
			// Toggle to expanded: reasoning reappears
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "Thinking hard             \n" +
				"                          \n" +
				"Hello!                    \n" +
				"                          \n" +
				"ctrl-o to collapse        \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentReasoningToggleDuringStream(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(25, 10)

	w := term.NewStringWriter(26, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReasoningChunk("Think")
			},
			Expected: "Think                     \n" +
				"                          \n" +
				"ctrl-o to collapse        \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
		{
			// Toggle hidden mid-stream
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "ctrl-o to expand          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
		{
			// Continue streaming while hidden
			Action: func() {
				comp.AddReasoningChunk("ing more")
			},
			Expected: "ctrl-o to expand          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
		{
			// Toggle to expanded: full accumulated text appears
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "Thinking more             \n" +
				"                          \n" +
				"ctrl-o to collapse        \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentReasoningToggleWithMixedContent(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(25, 10)

	w := term.NewStringWriter(26, 11)
	tests := []comptest.TestCase{
		{
			// Reasoning → text → tool call → reasoning → text
			Action: func() {
				comp.AddReasoningChunk("First thought")
				comp.AddReceiveMessageChunk("Response 1")
				comp.AddReceiveMessageBreak()
				comp.AddToolCall("c1", "read_file", "", "")
				comp.CompleteToolCall("c1", "read_file", "", "", "ok", false)
				comp.AddReasoningChunk("Second thought")
				comp.AddReceiveMessageChunk("Response 2")
				comp.AddReceiveMessageBreak()
			},
			Expected: "✓ read_file               \n" +
				"ok                        \n" +
				"Second thought            \n" +
				"                          \n" +
				"ctrl-o to collapse        \n" +
				"Response 2                \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
		{
			// Toggle to collapsed: reasoning hidden, tools collapsed
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "                          \n" +
				"└─ ✓ read_file            \n" +
				"Press <ctrl-o> to expand  \n" +
				"                          \n" +
				"Response 2                \n" +
				"                          \n" +
				"ctrl-o to expand          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
		{
			// Toggle to expanded
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "✓ read_file               \n" +
				"ok                        \n" +
				"Second thought            \n" +
				"                          \n" +
				"Response 2                \n" +
				"                          \n" +
				"ctrl-o to collapse        \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentReasoningAnnotationAppearsOnFirstChunk(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(25, 10)

	w := term.NewStringWriter(26, 11)
	tests := []comptest.TestCase{
		{
			// Before any reasoning: no annotation
			Action: func() {
				comp.AddSendMessage("Hello")
			},
			Expected: "Hello                     \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
		{
			// First reasoning chunk: annotation appears
			Action: func() {
				comp.AddReasoningChunk("Hmm")
			},
			Expected: "Hello                     \n" +
				"Hmm                       \n" +
				"                          \n" +
				"ctrl-o to collapse        \n" +
				"                          \n" +
				"                          \n" +
				"                          \n" +
				"  ┌──────────────────┐    \n" +
				"  │                  │    \n" +
				"  └──────────────────┘    \n" +
				"                          ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentMarkdownStreaming(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			// Partial bold — markers not yet closed.
			Action: func() {
				comp.AddReceiveMessageChunk("Hello **bo")
			},
			Expected: "Hello **bo           \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
		{
			// Complete bold — markers stripped.
			Action: func() {
				comp.AddReceiveMessageChunk("ld** world")
			},
			Expected: "Hello bold world     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentMarkdownCodeBlock(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReceiveMessage("```\nfoo\n```")
			},
			Expected: "                     \n" +
				"  foo                \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentMarkdownMultiParagraph(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReceiveMessage("Para 1\n\nPara 2")
			},
			Expected: "Para 1               \n" +
				"                     \n" +
				"Para 2               \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentShowsKeyNames(t *testing.T) {
	const text = "Press <esc> or <c-f>"
	for name, add := range map[string]func(*Component){
		"answer":    func(c *Component) { c.AddReceiveMessage(text) },
		"stream":    func(c *Component) { c.AddReceiveMessageChunk(text) },
		"sent":      func(c *Component) { c.AddSendMessageMarkdown(text) },
		"reasoning": func(c *Component) { c.AddReasoningChunk(text) },
	} {
		t.Run(name, func(t *testing.T) {
			comp := NewComponent(ComponentConfig{})
			comp.Resize(40, 12)
			add(comp)
			w := term.NewStringWriter(40, 12)
			require.NoError(t, w.Clear(term.Attributes{}))
			comp.Draw(w)
			require.NoError(t, w.Flush())
			assert.Contains(t, w.String(), text)
		})
	}
}

func TestComponentMarkdownCustomConfig(t *testing.T) {
	cfg := markdown.DefaultConfig()
	cfg.ParagraphSpacing = 0
	cfg.HeaderPrefix = false
	comp := NewComponent(ComponentConfig{
		MarkdownConfig: &cfg,
	})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			// With ParagraphSpacing: 0, no trailing blank line.
			Action: func() {
				comp.AddReceiveMessage("No spacing")
			},
			Expected: "No spacing           \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentErrorMessage(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddErrorMessage("something broke")
			},
			Expected: "! something broke    \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentToolCallOrderings(t *testing.T) {
	const (
		W = 30
		H = 20
	)
	mkW := func() *term.StringWriter { return term.NewStringWriter(W+1, H+1) }

	t.Run("single tool running", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a.go")
				},
				Expected: "⚙ read a.go                    \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("single tool complete", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a.go")
					comp.CompleteToolCall("t1", "read", "{}", "a.go", "data", false)
				},
				Expected: "✓ read a.go                    \n" +
					"data                           \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("single tool error", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a.go")
					comp.CompleteToolCall("t1", "read", "{}", "a.go", "fail", true)
				},
				Expected: "✗ read a.go                    \n" +
					"fail                           \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("two parallel tools running", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.AddToolCall("t2", "write", "{}", "b")
				},
				Expected: "⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("two parallel complete in order", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.AddToolCall("t2", "write", "{}", "b")
				},
				Expected: "⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteToolCall("t1", "read", "{}", "a", "r1", false)
				},
				Expected: "✓ read a                       \n" +
					"r1                             \n" +
					"⚙ write b                      \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteToolCall("t2", "write", "{}", "b", "r2", false)
				},
				Expected: "✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("two parallel complete in reverse", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.AddToolCall("t2", "write", "{}", "b")
					comp.CompleteToolCall("t2", "write", "{}", "b", "ok", false)
				},
				Expected: "⚙ read a                       \n" +
					"✓ write b                      \n" +
					"ok                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteToolCall("t1", "read", "{}", "a", "data", false)
				},
				Expected: "✓ read a                       \n" +
					"data                           \n" +
					"✓ write b                      \n" +
					"ok                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("three parallel complete in reverse", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.AddToolCall("t2", "write", "{}", "b")
					comp.AddToolCall("t3", "search", "{}", "c")
					comp.CompleteToolCall("t3", "search", "{}", "c", "r3", false)
					comp.CompleteToolCall("t1", "read", "{}", "a", "r1", false)
					comp.CompleteToolCall("t2", "write", "{}", "b", "r2", false)
				},
				Expected: "✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"✓ search c                     \n" +
					"r3                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("three parallel complete middle first", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.AddToolCall("t2", "write", "{}", "b")
					comp.AddToolCall("t3", "search", "{}", "c")
					comp.CompleteToolCall("t2", "write", "{}", "b", "r2", false)
				},
				Expected: "⚙ read a                       \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"⚙ search c                     \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("parent with 1 child both running", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "task")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "f")
				},
				Expected: "⚙ agent task                   \n" +
					"⚙ read f                       \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("parent with 1 child complete child then parent", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "task")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "f")
				},
				Expected: "⚙ agent task                   \n" +
					"⚙ read f                       \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "f", "ok", false)
				},
				Expected: "⚙ agent task                   \n" +
					"✓ read f                       \n" +
					"ok                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteToolCall("p1", "agent", "{}", "task", "done", false)
				},
				Expected: "✓ agent task                   \n" +
					"done                           \n" +
					"✓ read f                       \n" +
					"ok                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("parent with 2 children all running", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "task")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
					comp.AddChildToolCall("p1", "c2", "write", "{}", "b")
				},
				Expected: "⚙ agent task                   \n" +
					"⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("parent with 2 children complete second first", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "task")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
					comp.AddChildToolCall("p1", "c2", "write", "{}", "b")
					comp.CompleteChildToolCall("p1", "c2", "write", "{}", "b", "r2", false)
				},
				Expected: "⚙ agent task                   \n" +
					"⚙ read a                       \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "a", "r1", false)
				},
				Expected: "⚙ agent task                   \n" +
					"✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteToolCall("p1", "agent", "{}", "task", "done", false)
				},
				Expected: "✓ agent task                   \n" +
					"done                           \n" +
					"✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("parent with 2 children complete first first", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "task")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
					comp.AddChildToolCall("p1", "c2", "write", "{}", "b")
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "a", "r1", false)
					comp.CompleteChildToolCall("p1", "c2", "write", "{}", "b", "r2", false)
					comp.CompleteToolCall("p1", "agent", "{}", "task", "done", false)
				},
				Expected: "✓ agent task                   \n" +
					"done                           \n" +
					"✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("parent with 3 children all running", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "task")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
					comp.AddChildToolCall("p1", "c2", "write", "{}", "b")
					comp.AddChildToolCall("p1", "c3", "search", "{}", "c")
				},
				Expected: "⚙ agent task                   \n" +
					"⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"⚙ search c                     \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("parent with 3 children complete all reverse order", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "task")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
					comp.AddChildToolCall("p1", "c2", "write", "{}", "b")
					comp.AddChildToolCall("p1", "c3", "search", "{}", "c")
					comp.CompleteChildToolCall("p1", "c3", "search", "{}", "c", "r3", false)
					comp.CompleteChildToolCall("p1", "c2", "write", "{}", "b", "r2", false)
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "a", "r1", false)
					comp.CompleteToolCall("p1", "agent", "{}", "task", "done", false)
				},
				Expected: "✓ agent task                   \n" +
					"done                           \n" +
					"✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"✓ search c                     \n" +
					"r3                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("2 parents each 1 child all running", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "t1")
					comp.AddToolCall("p2", "agent", "{}", "t2")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
					comp.AddChildToolCall("p2", "c2", "write", "{}", "b")
				},
				Expected: "⚙ agent t1                     \n" +
					"⚙ read a                       \n" +
					"⚙ agent t2                     \n" +
					"⚙ write b                      \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("2 parents p1=1child p2=2children", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "t1")
					comp.AddToolCall("p2", "agent", "{}", "t2")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
					comp.AddChildToolCall("p2", "c2", "write", "{}", "b")
					comp.AddChildToolCall("p2", "c3", "search", "{}", "c")
				},
				Expected: "⚙ agent t1                     \n" +
					"⚙ read a                       \n" +
					"⚙ agent t2                     \n" +
					"⚙ write b                      \n" +
					"⚙ search c                     \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("2 parents each 2 children all complete", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "t1")
					comp.AddToolCall("p2", "agent", "{}", "t2")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
					comp.AddChildToolCall("p1", "c2", "write", "{}", "b")
					comp.AddChildToolCall("p2", "c3", "read", "{}", "c")
					comp.AddChildToolCall("p2", "c4", "write", "{}", "d")
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "a", "r1", false)
					comp.CompleteChildToolCall("p1", "c2", "write", "{}", "b", "r2", false)
					comp.CompleteChildToolCall("p2", "c3", "read", "{}", "c", "r3", false)
					comp.CompleteChildToolCall("p2", "c4", "write", "{}", "d", "r4", false)
					comp.CompleteToolCall("p1", "agent", "{}", "t1", "d1", false)
					comp.CompleteToolCall("p2", "agent", "{}", "t2", "d2", false)
				},
				Expected: "✓ agent t1                     \n" +
					"d1                             \n" +
					"✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"✓ agent t2                     \n" +
					"d2                             \n" +
					"✓ read c                       \n" +
					"r3                             \n" +
					"✓ write d                      \n" +
					"r4                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("2 parents each 3 children all running", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "t1")
					comp.AddToolCall("p2", "agent", "{}", "t2")
					comp.AddChildToolCall("p1", "c1", "r", "{}", "a")
					comp.AddChildToolCall("p1", "c2", "w", "{}", "b")
					comp.AddChildToolCall("p1", "c3", "s", "{}", "c")
					comp.AddChildToolCall("p2", "c4", "r", "{}", "d")
					comp.AddChildToolCall("p2", "c5", "w", "{}", "e")
					comp.AddChildToolCall("p2", "c6", "s", "{}", "f")
				},
				Expected: "⚙ agent t1                     \n" +
					"⚙ r a                          \n" +
					"⚙ w b                          \n" +
					"⚙ s c                          \n" +
					"⚙ agent t2                     \n" +
					"⚙ r d                          \n" +
					"⚙ w e                          \n" +
					"⚙ s f                          \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("text before tool call", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddReceiveMessageChunk("thinking")
					comp.AddToolCall("t1", "read", "{}", "a")
				},
				Expected: "thinking                       \n" +
					"                               \n" +
					"⚙ read a                       \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("text after tool call", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddReceiveMessageChunk("thinking")
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.CompleteToolCall("t1", "read", "{}", "a", "data", false)
					comp.AddReceiveMessageChunk(" more")
				},
				Expected: "thinking                       \n" +
					"                               \n" +
					"✓ read a                       \n" +
					"data                           \n" +
					"more                           \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("send then tool then recv then send", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddSendMessage("question")
					comp.AddReceiveMessageChunk("thinking")
					comp.AddToolCall("p1", "agent", "{}", "job")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "f")
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "f", "ok", false)
					comp.CompleteToolCall("p1", "agent", "{}", "job", "done", false)
					comp.AddReceiveMessageChunk(" reply")
					comp.AddSendMessage("thanks")
				},
				Expected: "question                       \n" +
					"thinking                       \n" +
					"                               \n" +
					"✓ agent job                    \n" +
					"done                           \n" +
					"✓ read f                       \n" +
					"ok                             \n" +
					"reply                          \n" +
					"                               \n" +
					"thanks                         \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("two turns separated by break", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.CompleteToolCall("t1", "read", "{}", "a", "d1", false)
				},
				Expected: "✓ read a                       \n" +
					"d1                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.AddReceiveMessageBreak()
					comp.AddToolCall("t2", "write", "{}", "b")
					comp.CompleteToolCall("t2", "write", "{}", "b", "d2", false)
				},
				Expected: "✓ read a                       \n" +
					"d1                             \n" +
					"✓ write b                      \n" +
					"d2                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("orphan child falls back to top-level", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddChildToolCall("missing", "c1", "read", "{}", "x")
				},
				Expected: "⚙ read x                       \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("children and completion after text detached the turn", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "task")
					comp.AddReceiveMessageChunk("waiting")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "f")
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "f", "ok", false)
					comp.CompleteToolCall("p1", "agent", "{}", "task", "done", false)
				},
				Expected: "✓ agent task                   \n" +
					"done                           \n" +
					"✓ read f                       \n" +
					"ok                             \n" +
					"waiting                        \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("result of a nested sub-agent", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{StartCollapsed: true})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "skill", "{}", "research")
					comp.AddChildToolCall("p1", "c1", "agent", "{}", "scout")
					comp.AddChildResult("c1", "found", false)
					comp.CompleteChildToolCall("p1", "c1", "agent", "{}", "scout", "found", false)
					comp.AddChildResult("p1", "done", false)
					comp.CompleteToolCall("p1", "skill", "{}", "research", "done", false)
				},
				Expected: "└─ ✓ skill research            \n" +
					"   ├─ ✓ agent scout            \n" +
					"   │  └─ 󰆈  found              \n" +
					"   └─ 󰆈  done                  \n" +
					"Press <ctrl-o> to expand       \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("events of a nested sub-agent that overtake its call", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{StartCollapsed: true})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					for _, ev := range []MessageEvent{
						{Type: MessageEventToolCall, ToolCallID: "p1", ToolName: "skill", ToolSummary: "research"},
						{Type: MessageEventToolCall, ParentToolCallID: "c1", ToolCallID: "g1",
							ToolName: "bash", ToolSummary: "rm notes.txt"},
						{Type: MessageEventToolResult, ParentToolCallID: "c1", ToolCallID: "g1",
							ToolName: "bash", ToolSummary: "rm notes.txt", ToolOutput: "denied", IsError: true},
						{Type: MessageEventChildResult, ParentToolCallID: "c1", ToolOutput: "found"},
						{Type: MessageEventToolCall, ParentToolCallID: "p1", ToolCallID: "c1",
							ToolName: "agent", ToolSummary: "scout"},
						{Type: MessageEventToolResult, ParentToolCallID: "p1", ToolCallID: "c1",
							ToolName: "agent", ToolSummary: "scout", ToolOutput: "found"},
						{Type: MessageEventChildResult, ParentToolCallID: "p1", ToolOutput: "done"},
						{Type: MessageEventToolResult, ToolCallID: "p1",
							ToolName: "skill", ToolSummary: "research", ToolOutput: "done"},
					} {
						require.True(t, comp.ApplyEvent(ev))
					}
				},
				Expected: "└─ ✓ skill research            \n" +
					"   ├─ ✓ agent scout            \n" +
					"   │  ├─ ✗ bash rm notes.txt   \n" +
					"   │  └─ 󰆈  found              \n" +
					"   └─ 󰆈  done                  \n" +
					"Press <ctrl-o> to expand       \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("child tool call error", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "t")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "f")
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "f", "not found", true)
				},
				Expected: "⚙ agent t                      \n" +
					"✗ read f                       \n" +
					"not found                      \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("parent error after child ok", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "t")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "f")
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "f", "ok", false)
					comp.CompleteToolCall("p1", "agent", "{}", "t", "fail", true)
				},
				Expected: "✗ agent t                      \n" +
					"fail                           \n" +
					"✓ read f                       \n" +
					"ok                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("complete tool without prior add (replay)", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.CompleteToolCall("t1", "read", "{}", "a", "data", false)
				},
				Expected: "✓ read a                       \n" +
					"data                           \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("tool with args vs tool with summary", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", `{"path":"x"}`, "")
					comp.AddToolCall("t2", "write", `{}`, "file.go")
				},
				Expected: "⚙ read                         \n" +
					"path=x                         \n" +
					"⚙ write file.go                \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("error message between tool turns", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.CompleteToolCall("t1", "read", "{}", "a", "d1", false)
					comp.AddErrorMessage("rate limit")
					comp.AddToolCall("t2", "write", "{}", "b")
				},
				Expected: "✓ read a                       \n" +
					"d1                             \n" +
					"⚙ write b                      \n" +
					"! rate limit                   \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("send recv tool child-error recv", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddSendMessage("help")
					comp.AddReceiveMessageChunk("sure")
					comp.AddToolCall("p1", "agent", "{}", "job")
					comp.AddChildToolCall("p1", "c1", "run", "{}", "cmd")
					comp.CompleteChildToolCall("p1", "c1", "run", "{}", "cmd", "exit 1", true)
					comp.CompleteToolCall("p1", "agent", "{}", "job", "fail", true)
					comp.AddReceiveMessageChunk(" sorry")
				},
				Expected: "help                           \n" +
					"sure                           \n" +
					"                               \n" +
					"✗ agent job                    \n" +
					"fail                           \n" +
					"✗ run cmd                      \n" +
					"exit 1                         \n" +
					"sorry                          \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("incremental child additions across steps", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "task")
				},
				Expected: "⚙ agent task                   \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
				},
				Expected: "⚙ agent task                   \n" +
					"⚙ read a                       \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.AddChildToolCall("p1", "c2", "write", "{}", "b")
				},
				Expected: "⚙ agent task                   \n" +
					"⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.AddChildToolCall("p1", "c3", "search", "{}", "c")
				},
				Expected: "⚙ agent task                   \n" +
					"⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"⚙ search c                     \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteChildToolCall("p1", "c2", "write", "{}", "b", "r2", false)
				},
				Expected: "⚙ agent task                   \n" +
					"⚙ read a                       \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"⚙ search c                     \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "a", "r1", false)
					comp.CompleteChildToolCall("p1", "c3", "search", "{}", "c", "r3", false)
				},
				Expected: "⚙ agent task                   \n" +
					"✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"✓ search c                     \n" +
					"r3                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.CompleteToolCall("p1", "agent", "{}", "task", "all done", false)
				},
				Expected: "✓ agent task                   \n" +
					"all done                       \n" +
					"✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"✓ search c                     \n" +
					"r3                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("2 parents each 2 children incremental completion", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("p1", "agent", "{}", "t1")
					comp.AddToolCall("p2", "agent", "{}", "t2")
					comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
					comp.AddChildToolCall("p1", "c2", "write", "{}", "b")
					comp.AddChildToolCall("p2", "c3", "read", "{}", "c")
					comp.AddChildToolCall("p2", "c4", "write", "{}", "d")
				},
				Expected: "⚙ agent t1                     \n" +
					"⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"⚙ agent t2                     \n" +
					"⚙ read c                       \n" +
					"⚙ write d                      \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				// Complete p2's children first
				Action: func() {
					comp.CompleteChildToolCall("p2", "c4", "write", "{}", "d", "r4", false)
					comp.CompleteChildToolCall("p2", "c3", "read", "{}", "c", "r3", false)
				},
				Expected: "⚙ agent t1                     \n" +
					"⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"⚙ agent t2                     \n" +
					"✓ read c                       \n" +
					"r3                             \n" +
					"✓ write d                      \n" +
					"r4                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				// Complete p2 parent
				Action: func() {
					comp.CompleteToolCall("p2", "agent", "{}", "t2", "d2", false)
				},
				Expected: "⚙ agent t1                     \n" +
					"⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"✓ agent t2                     \n" +
					"d2                             \n" +
					"✓ read c                       \n" +
					"r3                             \n" +
					"✓ write d                      \n" +
					"r4                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				// Now complete p1's children and parent
				Action: func() {
					comp.CompleteChildToolCall("p1", "c1", "read", "{}", "a", "r1", false)
					comp.CompleteChildToolCall("p1", "c2", "write", "{}", "b", "r2", false)
					comp.CompleteToolCall("p1", "agent", "{}", "t1", "d1", false)
				},
				Expected: "✓ agent t1                     \n" +
					"d1                             \n" +
					"✓ read a                       \n" +
					"r1                             \n" +
					"✓ write b                      \n" +
					"r2                             \n" +
					"✓ agent t2                     \n" +
					"d2                             \n" +
					"✓ read c                       \n" +
					"r3                             \n" +
					"✓ write d                      \n" +
					"r4                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("text tool text break text tool child text", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddReceiveMessageChunk("intro")
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.CompleteToolCall("t1", "read", "{}", "a", "d1", false)
					comp.AddReceiveMessageChunk(" middle")
				},
				Expected: "intro                          \n" +
					"                               \n" +
					"✓ read a                       \n" +
					"d1                             \n" +
					"middle                         \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.AddReceiveMessageBreak()
					comp.AddReceiveMessageChunk("continue")
					comp.AddToolCall("p1", "agent", "{}", "job")
					comp.AddChildToolCall("p1", "c1", "write", "{}", "f")
					comp.CompleteChildToolCall("p1", "c1", "write", "{}", "f", "ok", false)
					comp.CompleteToolCall("p1", "agent", "{}", "job", "done", false)
					comp.AddReceiveMessageChunk(" end")
				},
				Expected: "intro                          \n" +
					"                               \n" +
					"✓ read a                       \n" +
					"d1                             \n" +
					"middle                         \n" +
					"                               \n" +
					"continue                       \n" +
					"                               \n" +
					"✓ agent job                    \n" +
					"done                           \n" +
					"✓ write f                      \n" +
					"ok                             \n" +
					"end                            \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("complete child for nonexistent parent", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					// CompleteChildToolCall with no parent should be a no-op
					// (currentTurn is nil, so it returns early).
					comp.CompleteChildToolCall("missing", "c1", "read", "{}", "f", "data", false)
				},
				Expected: "                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("tool with empty output shows no result line", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.CompleteToolCall("t1", "read", "{}", "a", "", false)
				},
				Expected: "✓ read a                       \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("reset clears turn state", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.AddToolCall("t2", "write", "{}", "b")
				},
				Expected: "⚙ read a                       \n" +
					"⚙ write b                      \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				Action: func() {
					comp.Reset()
				},
				Expected: "                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
			{
				// After reset, new tools work correctly
				Action: func() {
					comp.AddToolCall("t3", "search", "{}", "c")
				},
				Expected: "⚙ search c                     \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("send message between two tool turns", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				// Tool calls are placed organically: text between
				// tools appears in chronological order.
				Action: func() {
					comp.AddToolCall("t1", "read", "{}", "a")
					comp.CompleteToolCall("t1", "read", "{}", "a", "d1", false)
					comp.AddReceiveMessageChunk(" answer")
					comp.AddSendMessage("followup")
					comp.AddToolCall("t2", "write", "{}", "b")
					comp.CompleteToolCall("t2", "write", "{}", "b", "d2", false)
				},
				Expected: "✓ read a                       \n" +
					"d1                             \n" +
					"answer                         \n" +
					"                               \n" +
					"followup                       \n" +
					"✓ write b                      \n" +
					"d2                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})

	t.Run("multiple replayed completions without adds", func(t *testing.T) {
		comp := NewComponent(ComponentConfig{})
		comp.Resize(W, H)
		w := mkW()
		tests := []comptest.TestCase{
			{
				Action: func() {
					comp.CompleteToolCall("t1", "read", "{}", "a", "d1", false)
					comp.CompleteToolCall("t2", "write", "{}", "b", "d2", false)
					comp.CompleteToolCall("t3", "search", "{}", "c", "d3", true)
				},
				Expected: "✓ read a                       \n" +
					"d1                             \n" +
					"✓ write b                      \n" +
					"d2                             \n" +
					"✗ search c                     \n" +
					"d3                             \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"                               \n" +
					"  ┌───────────────────────┐    \n" +
					"  │                       │    \n" +
					"  └───────────────────────┘    \n" +
					"                               ",
			},
		}
		comptest.TestComponent(t, comp, w, tests)
	})
}

func TestComponentErrorBreaksTextStream(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(20, 10)

	w := term.NewStringWriter(21, 11)
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddReceiveMessageChunk("Hello ")
				comp.AddErrorMessage("oops")
				// New text after error starts a fresh message.
				comp.AddReceiveMessageChunk("World")
			},
			Expected: "Hello                \n" +
				"                     \n" +
				"! oops               \n" +
				"World                \n" +
				"                     \n" +
				"                     \n" +
				"                     \n" +
				" ┌──────────────┐    \n" +
				" │              │    \n" +
				" └──────────────┘    \n" +
				"                     ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

// benchChunks returns nChunks small pieces of text that, concatenated,
// form valid markdown with occasional paragraph breaks.
func benchChunks(nChunks int) []string {
	chunks := make([]string, nChunks)
	for i := range chunks {
		if i%50 == 0 {
			chunks[i] = "\n\n"
		} else {
			chunks[i] = "word "
		}
	}
	return chunks
}

// BenchmarkAddReceiveMessageChunk measures the cost of streaming 500 chunks
// into a single message. The optimised path reuses the markdown component
// in-place via Init, so the majority of iterations should hit the fast path.
func BenchmarkAddReceiveMessageChunk(b *testing.B) {
	chunks := benchChunks(500)

	comp := NewComponent(ComponentConfig{})
	comp.Resize(80, 40)

	b.ResetTimer()
	b.ReportAllocs()
	for range b.N {
		for _, ch := range chunks {
			comp.AddReceiveMessageChunk(ch)
		}
		comp.AddReceiveMessageBreak()
	}
}

// BenchmarkAddReceiveMessageChunkReset measures a full stream-then-reset
// cycle, which is what happens between consecutive assistant turns.
func BenchmarkAddReceiveMessageChunkReset(b *testing.B) {
	chunks := benchChunks(500)

	comp := NewComponent(ComponentConfig{})
	comp.Resize(80, 40)

	b.ResetTimer()
	b.ReportAllocs()
	for range b.N {
		for _, ch := range chunks {
			comp.AddReceiveMessageChunk(ch)
		}
		comp.Reset()
	}
}

// BenchmarkAddReceiveMessageChunkDraw measures the full chunk+render cycle:
// each chunk is followed by a Resize and Draw, which is the pattern the
// real rendering pipeline exercises. The optimisation avoids list Remove/PushBack
// on the fast path, so the layout pass walks a stable list.
func BenchmarkAddReceiveMessageChunkDraw(b *testing.B) {
	chunks := benchChunks(500)
	w := term.NewStringWriter(80, 40)

	comp := NewComponent(ComponentConfig{})
	comp.Resize(80, 40)

	b.ResetTimer()
	b.ReportAllocs()
	for range b.N {
		for _, ch := range chunks {
			comp.AddReceiveMessageChunk(ch)
			comp.Resize(80, 40)
			comp.Draw(w)
		}
		comp.Reset()
	}
}

func TestFormatToolArgs(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{``, ""},
		{`{}`, ""},
		{`{"path":"/tmp/x"}`, "path=/tmp/x"},
		{`{"path":"a","content":"hello"}`, "content=hello path=a"},
		{`{"count":5}`, "count=5"},
		{`{"files":["a","b"]}`, `files=["a","b"]`},
		{`{"content":"line1\nline2"}`, "content=line1 line2"},
		{`{"command":"ls","timeout":null,"working_dir":null}`, "command=ls"},
		{`{"command":"ls","description":"","timeout":null}`, "command=ls"},
		{`{"a":null,"b":"","c":"val"}`, "c=val"},
		{`not json`, "not json"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			assert.Equal(t, tt.expected, formatToolArgs(tt.input))
		})
	}
}

func TestComponentToggleContracted(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(30, 10)
	w := term.NewStringWriter(31, 11)

	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddToolCall("c1", "read_file", `{}`, "a.go")
				comp.CompleteToolCall("c1", "read_file", `{}`, "a.go", "data", false)
				comp.AddToolCall("c2", "search", `{}`, "pattern")
				comp.CompleteToolCall("c2", "search", `{}`, "pattern", "found", true)
			},
			Expected: "✓ read_file a.go               \n" +
				"data                           \n" +
				"✗ search pattern               \n" +
				"found                          \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
		{
			// Toggle to collapsed
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "├─ ✓ read_file a.go            \n" +
				"└─ ✗ search pattern            \n" +
				"Press <ctrl-o> to expand       \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
		{
			// Toggle to expanded: tools back to full view
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "✓ read_file a.go               \n" +
				"data                           \n" +
				"✗ search pattern               \n" +
				"found                          \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentStartCollapsed(t *testing.T) {
	comp := NewComponent(ComponentConfig{StartCollapsed: true})
	comp.Resize(30, 10)
	w := term.NewStringWriter(31, 11)

	tests := []comptest.TestCase{
		{
			// Tools start in collapsed tree view
			Action: func() {
				comp.AddToolCall("c1", "read_file", `{}`, "a.go")
				comp.CompleteToolCall("c1", "read_file", `{}`, "a.go", "data", false)
				comp.AddToolCall("c2", "search", `{}`, "pattern")
				comp.CompleteToolCall("c2", "search", `{}`, "pattern", "found", true)
			},
			Expected: "├─ ✓ read_file a.go            \n" +
				"└─ ✗ search pattern            \n" +
				"Press <ctrl-o> to expand       \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
		{
			// ctrl-o expands to full view
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "✓ read_file a.go               \n" +
				"data                           \n" +
				"✗ search pattern               \n" +
				"found                          \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
		{
			// ctrl-o collapses back to collapsed
			Action: func() {
				comp.ToggleContracted()
			},
			Expected: "├─ ✓ read_file a.go            \n" +
				"└─ ✗ search pattern            \n" +
				"Press <ctrl-o> to expand       \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentBreakCompletesRunningChildTools(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(30, 20)
	w := term.NewStringWriter(31, 21)

	blank := "                               \n"
	tests := []comptest.TestCase{
		{
			// Parent tool with two children; only one child completes.
			Action: func() {
				comp.AddToolCall("p1", "agent", "{}", "task")
				comp.AddChildToolCall("p1", "c1", "read", "{}", "a")
				comp.AddChildToolCall("p1", "c2", "write", "{}", "b")
				comp.CompleteChildToolCall("p1", "c1", "read", "{}", "a", "ok", false)
				// c2 is still running, p1 is still running
			},
			Expected: "⚙ agent task                   \n" +
				"✓ read a                       \n" +
				"ok                             \n" +
				"⚙ write b                      \n" +
				blank + blank + blank + blank + blank + blank + blank + blank + blank + blank + blank + blank + blank +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
		{
			// Break resolves running child (c2) and parent (p1) as
			// canceled: their results never arrived.
			Action: func() {
				comp.AddReceiveMessageBreak()
			},
			Expected: "✗ agent task                   \n" +
				"canceled                       \n" +
				"✓ read a                       \n" +
				"ok                             \n" +
				"✗ write b                      \n" +
				"canceled                       \n" +
				blank + blank + blank + blank + blank + blank + blank + blank + blank + blank + blank +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentBreakCancelsRunningTool(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(30, 6)
	w := term.NewStringWriter(31, 7)

	blank := "                               \n"
	tests := []comptest.TestCase{
		{
			Action: func() {
				comp.AddToolCall("t1", "grep_files", "{}", "pattern")
				comp.AddReceiveMessageBreak()
			},
			Expected: "✗ grep_files pattern           \n" +
				"canceled                       \n" +
				blank +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentNewToolWhileCollapsed(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(30, 10)
	w := term.NewStringWriter(31, 11)

	tests := []comptest.TestCase{
		{
			// Start with one tool, collapse
			Action: func() {
				comp.AddToolCall("c1", "read_file", `{}`, "a.go")
				comp.CompleteToolCall("c1", "read_file", `{}`, "a.go", "data", false)
				comp.ToggleContracted()
			},
			Expected: "└─ ✓ read_file a.go            \n" +
				"Press <ctrl-o> to expand       \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
		{
			// Add new tool while collapsed — shows in collapsed view
			Action: func() {
				comp.AddReceiveMessageBreak()
				comp.AddToolCall("c2", "search", `{}`, "pat")
				comp.CompleteToolCall("c2", "search", `{}`, "pat", "", false)
			},
			Expected: "└─ ✓ read_file a.go            \n" +
				"Press <ctrl-o> to expand       \n" +
				"                               \n" +
				"└─ ✓ search pat                \n" +
				"Press <ctrl-o> to expand       \n" +
				"                               \n" +
				"                               \n" +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestComponentMessageSpacing(t *testing.T) {
	const (
		width  = 30
		height = 20
	)
	comp := NewComponent(ComponentConfig{
		SendMessageBottomPad: 1,
	})
	comp.Resize(width, height)

	w := term.NewStringWriter(width+1, height+1)
	tests := []comptest.TestCase{
		{
			Action: func() {
				// Turn 1: user → assistant text → tool → result → more text → break
				comp.AddSendMessage("What files exist?")
				comp.AddReceiveMessageChunk("Let me check.")
				comp.AddToolCall("t1", "list_dir", "", "")
				comp.CompleteToolCall("t1", "list_dir", "", "", "main.go", false)
				comp.AddReceiveMessageChunk("Found main.go.")
				comp.AddReceiveMessageBreak()

				// Turn 2: user → assistant text
				comp.AddSendMessage("How about tests?")
				comp.AddReceiveMessageChunk("Sure.")
			},
			// Uniform 1-cell spacing: markdown's trailing line provides
			// the gap after receive messages; SendMessageBottomPad
			// provides it after send messages. No double-padding.
			Expected: "" +
				"What files exist?              \n" +
				"                               \n" + // SendMessageBottomPad
				"Let me check.                  \n" +
				"                               \n" + // markdown trailing line
				"✓ list_dir                     \n" +
				"main.go                        \n" +
				"Found main.go.                 \n" +
				"                               \n" + // markdown trailing line
				"How about tests?               \n" +
				"                               \n" + // SendMessageBottomPad
				"Sure.                          \n" +
				"                               \n" + // markdown trailing line
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"                               \n" +
				"  ┌───────────────────────┐    \n" +
				"  │                       │    \n" +
				"  └───────────────────────┘    \n" +
				"                               ",
		},
	}
	comptest.TestComponent(t, comp, w, tests)
}

func TestSendMessageBackgroundDoesNotLeakIntoPadding(t *testing.T) {
	const (
		width  = 20
		height = 10
		bg     = term.ColorGray
	)
	comp := NewComponent(ComponentConfig{
		SendMessageStringConfig: component.StringConfig{
			Alignment:            component.AlignmentLeft,
			BackgroundAttributes: term.Attributes{Bg: bg},
		},
		SendMessageBottomPad: 1,
	})
	comp.Resize(width, height)

	comp.AddSendMessage("hello")

	w := term.NewStringWriter(width, height)
	comp.Draw(w)
	_ = w.Flush()

	cells := w.Cells()
	cell := func(x, y int) term.Cell { return cells[y*width+x] }

	// Row 0 should carry the send-message background.
	assert.Equal(t, bg, cell(0, 0).Bg, "text row should have send-message bg")

	// Row 1 is the spacer — it must NOT carry the background.
	assert.NotEqual(t, bg, cell(0, 1).Bg, "spacer row should not have send-message bg")
}

func TestComponentTaskActiveFormSuppressesVisibleProgress(t *testing.T) {
	comp := NewComponent(ComponentConfig{})

	assert.Equal(t, "", comp.TaskActiveForm())

	comp.UpdateTaskProgress(ProgressTaskEntry{
		ID:         "1",
		Subject:    "Write tests",
		ActiveForm: "Writing tests",
		Status:     "in_progress",
	})

	assert.Equal(t, "Writing tests", comp.progress.ActiveForm())
	assert.Equal(t, "", comp.TaskActiveForm())
}

func TestComponentAttachmentKeysAreStable(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(40, 10)

	first := comp.AddAttachment(NewWorkspaceFileAttachment("alpha.go"))
	second := comp.AddAttachment(NewWorkspaceFileAttachment("bravo.go"))
	require.NotEqual(t, first.Key, second.Key)

	comp.RemoveAttachment(0)
	require.Len(t, comp.Attachments(), 1)
	assert.Equal(t, second.Key, comp.Attachments()[0].Key,
		"removing an earlier chip must not renumber the later ones")

	third := comp.AddAttachment(NewWorkspaceFileAttachment("charlie.go"))
	assert.NotEqual(t, first.Key, third.Key,
		"a freed key must not be handed out again")
	assert.NotEqual(t, second.Key, third.Key)
}

func TestComponentRemoveAttachmentUnlinksButKeepsText(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(40, 10)

	a := comp.AddAttachment(NewWorkspaceFileAttachment("alpha.go"))
	comp.Input().SetDraft("check alpha.go",
		[]InlineAttachmentLink{{Key: a.Key, Start: 6, End: 14}})

	comp.RemoveAttachment(0)

	assert.Equal(t, "check alpha.go", comp.Input().Text(),
		"dropping a chip must not rewrite what the user typed")
	assert.Empty(t, comp.Input().Links())
	assert.Empty(t, comp.Attachments())
}

func TestComponentInlineLabelDeletionKeepsChip(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(40, 10)

	a := comp.AddAttachment(NewWorkspaceFileAttachment("alpha.go"))
	comp.Input().SetDraft("check alpha.go",
		[]InlineAttachmentLink{{Key: a.Key, Start: 6, End: 14}})

	in := comp.Input().(*textHandlerInput)
	edit(in, 6, 14, "")

	assert.Equal(t, "check ", comp.Input().Text())
	assert.Empty(t, comp.Input().Links())
	assert.Len(t, comp.Attachments(), 1,
		"deleting one inline label must not drop the attachment")
}

func TestComponentTakeAndRestoreDraft(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(40, 10)

	a := comp.AddAttachment(NewWorkspaceFileAttachment("alpha.go"))
	comp.Input().SetDraft("check alpha.go",
		[]InlineAttachmentLink{{Key: a.Key, Start: 6, End: 14}})

	d := comp.TakeDraft()

	assert.Equal(t, "check alpha.go", d.Text)
	assert.Equal(t, []Attachment{a}, d.Attachments)
	assert.Equal(t, []InlineAttachmentLink{{Key: a.Key, Start: 6, End: 14}}, d.Links)
	assert.Equal(t, "", comp.Input().Text())
	assert.Empty(t, comp.Attachments())
	assert.Empty(t, comp.Input().Links())

	comp.RestoreDraft(d)

	assert.Equal(t, d.Text, comp.Input().Text())
	assert.Equal(t, d.Attachments, comp.Attachments())
	assert.Equal(t, d.Links, comp.Input().Links(),
		"restoring must preserve the keys the links point at")
}

func TestComponentRestoreDraftDoesNotSynthesizeLinks(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(40, 10)

	comp.RestoreDraft(Draft{
		Text:        "check alpha.go",
		Attachments: []Attachment{NewWorkspaceFileAttachment("alpha.go")},
	})

	assert.Empty(t, comp.Input().Links(),
		"plain text that happens to match a chip must stay unlinked")
	assert.Len(t, comp.Attachments(), 1)
}

// newScrollOverlayComponent lays out a 20x14 chat whose transcript holds
// a long question and a one-row one, each followed by six replies.
func newScrollOverlayComponent(cfg ComponentConfig) *Component {
	comp := NewComponent(cfg)
	comp.Resize(20, 14)
	comp.AddSendMessage("first question that is long enough to wrap over several rows")
	for i := range 6 {
		comp.AddReceiveMessage(fmt.Sprintf("reply %d", i))
	}
	comp.AddSendMessage("second")
	for i := range 6 {
		comp.AddReceiveMessage(fmt.Sprintf("answer %d", i))
	}
	return comp
}

func TestComponentScrollOverlays(t *testing.T) {
	const width, height = 20, 14
	arrow := term.Coordinates{X: (width - 1) / 2, Y: 10}
	suite := []struct {
		desc      string
		maxRows   int
		up        int
		hover     bool
		wantRows  []string
		wantArrow term.Attributes
	}{
		{
			desc:     "at the bottom nothing is pinned and no arrow is drawn",
			maxRows:  2,
			wantRows: []string{"", "answer 1"},
		},
		{
			desc:      "a question at the top of the view is not pinned",
			maxRows:   2,
			up:        2,
			wantRows:  []string{"second", "answer 0"},
			wantArrow: term.Attributes{Fg: term.ColorSilver},
		},
		{
			desc:      "the next question pushes the pin out",
			maxRows:   2,
			up:        3,
			wantRows:  []string{"first question that…", "second"},
			wantArrow: term.Attributes{Fg: term.ColorSilver},
		},
		{
			desc:      "a long question is cut short after max rows",
			maxRows:   2,
			up:        5,
			wantRows:  []string{"first question that", "is long enough to w…", ""},
			wantArrow: term.Attributes{Fg: term.ColorSilver},
		},
		{
			desc:      "hovering the arrow highlights it",
			maxRows:   2,
			up:        5,
			hover:     true,
			wantRows:  []string{"first question that", "is long enough to w…", ""},
			wantArrow: term.Attributes{Fg: term.ColorWhite, Attrs: term.AttrBold},
		},
		{
			desc:      "zero max rows disables the pin",
			up:        5,
			wantRows:  []string{"", "reply 5", "", "second"},
			wantArrow: term.Attributes{Fg: term.ColorSilver},
		},
		{
			desc:      "nothing is pinned at the start of the transcript",
			maxRows:   2,
			up:        100,
			wantRows:  []string{"first question that", "is long enough to"},
			wantArrow: term.Attributes{Fg: term.ColorSilver},
		},
	}
	for _, tc := range suite {
		t.Run(tc.desc, func(t *testing.T) {
			comp := newScrollOverlayComponent(ComponentConfig{PinnedMessageMaxRows: tc.maxRows})
			for range tc.up {
				comp.SeekUp()
			}
			if tc.hover {
				require.True(t, comp.HoverScrollOverlays(arrow))
			}
			w := term.NewStringWriter(width, height)
			comp.Draw(w)
			require.NoError(t, w.Flush())

			rows := strings.Split(w.String(), "\n")
			for i, want := range tc.wantRows {
				assert.Equal(t, want, strings.TrimRight(rows[i], " "), "row %d", i)
			}
			cell := w.Cells()[arrow.Y*width+arrow.X]
			if tc.wantArrow == (term.Attributes{}) {
				assert.NotEqual(t, jumpToBottomArrow, cell.Ch)
				return
			}
			assert.Equal(t, jumpToBottomArrow, cell.Ch)
			assert.Equal(t, tc.wantArrow, cell.Attributes())
			assert.Equal(t, string(jumpToBottomArrow), strings.TrimSpace(rows[arrow.Y]),
				"the arrow takes its row over")
		})
	}
}

func TestComponentSendIcon(t *testing.T) {
	const width, height = 20, 14
	cfg := ComponentConfig{
		PinnedMessageMaxRows: 2,
		SendMessageIcon:      DefaultSendMessageIcon,
		MessagesRowConfig: component.SpanConfig{
			PadHorizontal:    6,
			ContentAlignment: component.AlignmentCentered,
		},
		SendMessageStringConfig: component.StringConfig{
			Attributes:           term.Attributes{Fg: term.ColorYellow},
			BackgroundAttributes: term.Attributes{Bg: term.ColorGray},
		},
	}
	type row struct {
		icon bool
		// textBg is the background where the message text starts.
		textBg term.Color
	}
	suite := []struct {
		desc   string
		noIcon bool
		up     int
		hover  bool
		want   map[int]row
	}{
		{
			desc: "sent messages have an icon left of their first row only",
			up:   18,
			want: map[int]row{
				0: {icon: true, textBg: term.ColorGray},
				1: {textBg: term.ColorGray},
				4: {},
			},
		},
		{
			desc: "the pinned message has the same icon",
			up:   5,
			want: map[int]row{
				0: {icon: true, textBg: term.ColorGray},
				1: {textBg: term.ColorGray},
				2: {},
				3: {icon: true, textBg: term.ColorGray},
			},
		},
		{
			desc:   "no icon leaves the padding blank",
			noIcon: true,
			up:     5,
			want: map[int]row{
				0: {textBg: term.ColorGray},
				3: {textBg: term.ColorGray},
			},
		},
		{
			desc:  "hovering the pinned message lightens its background",
			up:    5,
			hover: true,
			want: map[int]row{
				0: {icon: true, textBg: term.ColorSilver},
				1: {textBg: term.ColorSilver},
				3: {icon: true, textBg: term.ColorGray},
			},
		},
	}
	for _, tc := range suite {
		t.Run(tc.desc, func(t *testing.T) {
			cfg := cfg
			if tc.noIcon {
				cfg.SendMessageIcon = 0
			}
			comp := newScrollOverlayComponent(cfg)
			for range tc.up {
				comp.SeekUp()
			}
			if tc.hover {
				require.True(t, comp.HoverScrollOverlays(term.Coordinates{X: -3, Y: 0}))
			}
			w := term.NewStringWriter(width, height)
			comp.Draw(w)
			require.NoError(t, w.Flush())
			cells := w.Cells()
			for y, want := range tc.want {
				gutter := cells[y*width : y*width+3]
				if want.icon {
					assert.Equal(t, term.NewCell(DefaultSendMessageIcon, 1, term.Attributes{}), gutter[0],
						"row %d icon", y)
				} else {
					assert.NotEqual(t, DefaultSendMessageIcon, gutter[0].Ch, "row %d icon", y)
					assert.Contains(t, []rune{0, ' '}, gutter[0].Ch, "row %d icon", y)
				}
				for x, c := range gutter {
					assert.Equal(t, term.ColorDefault, c.Bg, "row %d gutter cell %d", y, x)
				}
				assert.Equal(t, want.textBg, cells[y*width+3].Bg, "row %d text", y)
			}
		})
	}
}

func TestComponentJumpToBottom(t *testing.T) {
	arrow := term.Coordinates{X: 9, Y: 10}
	comp := newScrollOverlayComponent(ComponentConfig{})
	for range 5 {
		comp.SeekUp()
	}
	require.True(t, comp.JumpArrowAt(arrow))
	require.True(t, comp.HoverScrollOverlays(arrow))

	comp.JumpToBottom()
	assert.Zero(t, comp.messages.Offset())
	assert.False(t, comp.JumpArrowAt(arrow))
	assert.False(t, comp.jumpHovered)

	comp.AddReceiveMessage("follows new content")
	assert.Zero(t, comp.messages.Offset())
}

func TestComponentScrollToPinnedMessage(t *testing.T) {
	comp := newScrollOverlayComponent(ComponentConfig{PinnedMessageMaxRows: 2})
	for range 8 {
		comp.SeekUp()
	}
	require.True(t, comp.PinnedMessageAt(term.Coordinates{X: 0, Y: 1}))
	require.False(t, comp.PinnedMessageAt(term.Coordinates{X: 0, Y: 2}))

	comp.ScrollToPinnedMessage()
	w := term.NewStringWriter(20, 14)
	comp.Draw(w)
	require.NoError(t, w.Flush())
	rows := strings.Split(w.String(), "\n")
	assert.Equal(t, []string{"first question that", "is long enough to", "wrap over several", "rows"},
		[]string{
			strings.TrimRight(rows[0], " "), strings.TrimRight(rows[1], " "),
			strings.TrimRight(rows[2], " "), strings.TrimRight(rows[3], " "),
		})
	assert.False(t, comp.PinnedMessageAt(term.Coordinates{X: 0, Y: 0}))
}

func TestComponentSetStatusBarConfig(t *testing.T) {
	const width, height = 40, 12
	modelOnly, err := ParseStatusBarLayout(`{{ .Model }}`)
	require.NoError(t, err)
	withEffort, err := ParseStatusBarLayout(`{{ .Model }} {{ .Effort }}`)
	require.NoError(t, err)
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	enabled := func(layout []StatusBarComponent, shader string) StatusBarConfig {
		return StatusBarConfig{Enabled: true, Layout: layout, Shader: shader}
	}
	tests := []struct {
		name string
		from StatusBarConfig
		// whileSet changes the state between the two configs.
		whileSet     func(*StatusBarState)
		to           StatusBarConfig
		wantBar      int
		wantEffect   bool
		wantModel    string
		wantRendered string
	}{
		{
			name: "a new layout", from: enabled(modelOnly, ""), to: enabled(withEffort, ""),
			wantBar: 1, wantModel: "opus", wantRendered: "opus high",
		},
		{
			name: "turning the bar off", from: enabled(modelOnly, ""), to: StatusBarConfig{},
			wantBar: 0,
		},
		{
			name: "turning the bar back on", from: StatusBarConfig{},
			whileSet: func(s *StatusBarState) { s.Model = "sonnet" },
			to:       enabled(modelOnly, ""), wantBar: 1, wantModel: "sonnet", wantRendered: "sonnet",
		},
		{
			name: "an effect during a turn", from: enabled(modelOnly, ""), to: enabled(modelOnly, "pulse"),
			wantBar: 1, wantEffect: true, wantModel: "opus", wantRendered: "opus",
		},
		{
			name: "an effect removed during a turn", from: enabled(modelOnly, "pulse"), to: enabled(modelOnly, ""),
			wantBar: 1, wantModel: "opus", wantRendered: "opus",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp := NewComponent(ComponentConfig{StatusBar: tt.from})
			h, tx, _ := Handler(context.Background(), new(sync.Mutex), comp, make(interrupts, 1))
			t.Cleanup(func() {
				close(tx)
				assert.NoError(t, comp.Close())
			})
			h.Resize(width, height)
			comp.SetStatusBarState(func(s *StatusBarState) {
				s.Active, s.TurnStart, s.Model, s.Effort = true, start, "opus", "high"
			})
			if tt.whileSet != nil {
				comp.SetStatusBarState(tt.whileSet)
			}

			comp.SetStatusBarConfig(tt.to)
			assert.Equal(t, tt.wantBar, comp.barHeight())
			boxH := comp.boxHeight(comp.boxWidth(width))
			assert.Equal(t, height-tt.wantBar, comp.InputPosition().Y+boxH,
				"the compose box sits right above the bar")
			if tt.wantBar == 0 {
				assert.Zero(t, comp.StatusBarState())
				return
			}
			state := comp.StatusBarState()
			assert.Equal(t, tt.wantModel, state.Model)
			assert.True(t, state.Active)
			assert.Equal(t, start, state.TurnStart, "the turn keeps its elapsed time")
			assert.Equal(t, tt.wantEffect, comp.shadedBar.shader != nil)
			assert.Equal(t, tt.wantRendered, strings.TrimSpace(render(t, comp.statusBar, width)))
		})
	}
}

func TestComponentFocusStyle(t *testing.T) {
	const width, height = 30, 10
	layout := func(s string) []StatusBarComponent {
		l, err := ParseStatusBarLayout(s)
		require.NoError(t, err)
		return l
	}
	focusFrame := component.FrameCharSetDefault()
	focusFrame.TopLeft = '╔'
	focusStyle := func() *ChatStyle {
		return &ChatStyle{
			StatusBar:            &StatusBarConfig{Enabled: true, Layout: layout(`<{{ .Model }}>`)},
			FrameCharSet:         focusFrame,
			FrameAttr:            term.Attributes{Fg: term.ColorAqua},
			InputBackgroundColor: term.ColorRed,
			BackgroundColor:      term.ColorNavy,
		}
	}
	focused := term.ContextWithWindowFocus(context.Background(), true)
	unfocused := term.ContextWithWindowFocus(context.Background(), false)
	// look is what the frames drawn show of the chat's look.
	type look struct {
		bar           string
		corner        rune
		frame         term.Attributes
		inputBg, fill term.Color
		// errorBg is the background of the error message, which the chat
		// writes in its own background.
		errorBg term.Color
	}
	own := look{bar: "opus", corner: '┌', fill: term.ColorBlue, errorBg: term.ColorBlue}
	focusLook := look{
		bar: "<opus>", corner: '╔', frame: term.Attributes{Fg: term.ColorAqua, Bg: term.ColorRed},
		inputBg: term.ColorRed, fill: term.ColorNavy, errorBg: term.ColorNavy,
	}
	tests := []struct {
		name  string
		focus func() *ChatStyle
		ctx   context.Context
		want  look
	}{
		{name: "the focus style while its window holds the focus", focus: focusStyle, ctx: focused, want: focusLook},
		{name: "its own look while it doesn't", focus: focusStyle, ctx: unfocused, want: own},
		{name: "its own look when the host doesn't tell", focus: focusStyle, want: own},
		{name: "its own look without a focus style", focus: func() *ChatStyle { return nil }, ctx: focused, want: own},
		{
			name: "the chat's status bar when the focus style has none",
			focus: func() *ChatStyle {
				s := focusStyle()
				s.StatusBar = nil
				return s
			},
			ctx: focused, want: func() look { l := focusLook; l.bar = "opus"; return l }(),
		},
		{
			name: "no status bar when the focus style disables it",
			focus: func() *ChatStyle {
				s := focusStyle()
				s.StatusBar = &StatusBarConfig{}
				return s
			},
			ctx: focused, want: func() look { l := focusLook; l.bar = ""; return l }(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp := NewComponent(ComponentConfig{
				StatusBar:       StatusBarConfig{Enabled: true, Layout: layout(`{{ .Model }}`)},
				BackgroundColor: term.ColorBlue,
				ErrorStringConfig: component.StringConfig{
					Attributes:           term.Attributes{Bg: term.ColorBlue},
					BackgroundAttributes: term.Attributes{Bg: term.ColorBlue},
				},
				Focus: tt.focus(),
			})
			h, tx, _ := Handler(context.Background(), new(sync.Mutex), comp, term.NopInterrupter())
			t.Cleanup(func() {
				close(tx)
				assert.NoError(t, comp.Close())
			})
			h.Resize(width, height)
			comp.SetStatusBarState(func(s *StatusBarState) { s.Model = "opus" })
			comp.AddErrorMessage("oops")
			typeText(h, "hi")

			w := term.NewStringWriter(width, height)
			w.SetContext = tt.ctx
			h.Draw(w)
			require.NoError(t, w.Flush())
			cells := w.Cells()
			rows := strings.Split(w.String(), "\n")
			var got look
			if comp.barHeight() > 0 {
				got.bar = strings.TrimSpace(rows[height-1])
			}
			pos := comp.InputPosition()
			corner := cells[pos.Y*width+pos.X]
			got.corner, got.frame = corner.Ch, corner.Attributes()
			got.inputBg = cells[(pos.Y+1)*width+pos.X+1].Bg
			// The error message takes the first row, and nothing the second.
			got.fill = cells[width].Bg
			for i, row := range rows {
				if before, _, ok := strings.Cut(row, "oops"); ok {
					got.errorBg = cells[i*width+len([]rune(before))].Bg
				}
			}
			assert.Equal(t, tt.want, got)
			assert.Equal(t, height-comp.barHeight(), pos.Y+comp.boxHeight(comp.boxWidth(width)),
				"the compose box sits right above the bar")
		})
	}
}

func TestComponentFocusStyleSwitches(t *testing.T) {
	const width, height = 30, 10
	layout := func(s string) []StatusBarComponent {
		l, err := ParseStatusBarLayout(s)
		require.NoError(t, err)
		return l
	}
	comp := NewComponent(ComponentConfig{
		StatusBar: StatusBarConfig{Enabled: true, Layout: layout(`{{ .Model }}`)},
		Focus: &ChatStyle{
			StatusBar: &StatusBarConfig{Enabled: true, Layout: layout(`<{{ .Model }}>`)},
		},
	})
	h, tx, _ := Handler(context.Background(), new(sync.Mutex), comp, term.NopInterrupter())
	t.Cleanup(func() {
		close(tx)
		assert.NoError(t, comp.Close())
	})
	h.Resize(width, height)
	bar := func(focused bool) string {
		t.Helper()
		w := term.NewStringWriter(width, height)
		w.SetContext = term.ContextWithWindowFocus(context.Background(), focused)
		h.Draw(w)
		require.NoError(t, w.Flush())
		rows := strings.Split(w.String(), "\n")
		return strings.TrimSpace(rows[height-1])
	}

	comp.SetStatusBarState(func(s *StatusBarState) { s.Model = "opus" })
	assert.Equal(t, "<opus>", bar(true))
	comp.SetStatusBarState(func(s *StatusBarState) { s.Model = "sonnet" })
	assert.Equal(t, "sonnet", bar(false), "the bar not drawn follows the state too")
	assert.Equal(t, "<sonnet>", bar(true))

	comp.SetStatusBarConfig(StatusBarConfig{Enabled: true, Layout: layout(`[{{ .Model }}]`)})
	assert.Equal(t, "<sonnet>", bar(true), "the focus style's bar stays drawn while the chat has the focus")
	assert.Equal(t, "[sonnet]", bar(false))

	comp.SetFocusStyle(&ChatStyle{StatusBar: &StatusBarConfig{Enabled: true, Layout: layout(`({{ .Model }})`)}})
	assert.Equal(t, "(sonnet)", bar(true))
	comp.SetFocusStyle(nil)
	assert.Equal(t, "[sonnet]", bar(true))
}

// fillRecorder is a string writer that records the fills drawn into it.
type fillRecorder struct {
	*term.StringWriter
	fills []recordedFill
}

type recordedFill struct {
	cells image.Rectangle
	color term.Color
	layer term.ImageLayer
}

func (w *fillRecorder) DrawImage(img term.Image) bool {
	if img.Fill {
		w.fills = append(w.fills, recordedFill{img.Visible(), img.FillColor, img.Layer})
	}
	return true
}

func TestComponentFillsTheGapAboveItsBar(t *testing.T) {
	const width, height = 30, 10
	layout, err := ParseStatusBarLayout(`{{ .Model }}`)
	require.NoError(t, err)
	bar := StatusBarConfig{Enabled: true, Layout: layout}
	gap := func(c term.Color) []recordedFill {
		return []recordedFill{
			{image.Rect(0, height-1, width, height), c, term.ImageLayerBelowBackground},
		}
	}
	tests := []struct {
		name    string
		cfg     ComponentConfig
		focused bool
		want    []recordedFill
	}{
		{
			name: "in the chat's background",
			cfg:  ComponentConfig{StatusBar: bar, BackgroundColor: term.ColorNavy},
			want: gap(term.ColorNavy),
		},
		{
			name: "in the focus style's background while the chat has the focus",
			cfg: ComponentConfig{
				StatusBar: bar, BackgroundColor: term.ColorNavy,
				Focus: &ChatStyle{BackgroundColor: term.ColorTeal},
			},
			focused: true,
			want:    gap(term.ColorTeal),
		},
		{name: "not without a background of its own", cfg: ComponentConfig{StatusBar: bar}},
		{name: "not without a bar", cfg: ComponentConfig{BackgroundColor: term.ColorNavy}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp := NewComponent(tt.cfg)
			t.Cleanup(func() { assert.NoError(t, comp.Close()) })
			comp.Resize(width, height)
			w := &fillRecorder{StringWriter: term.NewStringWriter(width, height)}
			w.SetContext = term.ContextWithWindowFocus(context.Background(), tt.focused)
			comp.Draw(w)
			assert.Equal(t, tt.want, w.fills)
		})
	}
}

func TestComponentInputBoxFrameGraphics(t *testing.T) {
	const width, height = 24, 4
	// Nothing is on disk at uri, so only a reloaded image can draw.
	const uri = "file:///nonexistent/frame.png"
	cs := component.FrameCharSetDefault()
	cs.TopLeft = '╓'
	cs.Graphics = component.FrameCharSetGraphics{TopLeft: uri, Overlay: true}
	// The asciiart writer draws the gray 128 pixel as 'a'.
	gray := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	gray.Set(0, 0, color.Gray{Y: 128})

	tests := []struct {
		name     string
		noImages bool
		expected string
	}{
		{
			name: "an image installed in the cache draws over the frame",
			expected: "                        \n" +
				"  a──────────────────┐  \n" +
				"  │                  │  \n" +
				"  └──────────────────┘  ",
		},
		{
			name:     "without a cache the frame shows its runes alone",
			noImages: true,
			expected: "                        \n" +
				"  ╓──────────────────┐  \n" +
				"  │                  │  \n" +
				"  └──────────────────┘  ",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			images := imageuri.NewCache(storagestub.NewInMemoryService())
			cfg := ComponentConfig{InputBox: InputBoxConfig{Images: images}}
			if tt.noImages {
				cfg.InputBox.Images = nil
			}
			comp := NewComponent(cfg)
			t.Cleanup(func() { assert.NoError(t, comp.Close()) })
			h, tx, _ := Handler(context.Background(), new(sync.Mutex), comp, term.NopInterrupter())
			defer close(tx)
			h.Resize(width, height)

			comp.SetInputBoxFrameCharSet(cs)
			h.Draw(term.NewStringWriter(width, height))
			images.Install(imageuri.Refreshed{
				Specs:  []imageuri.Spec{{URI: uri, TTL: time.Hour}},
				Images: map[string]imageuri.Asset{uri: {Image: gray}},
			})
			comp.SetInputBoxFrameCharSet(cs)
			w := asciiart.NewStringWriter(width, height, asciiart.DefaultConfig())
			h.Draw(w)
			require.NoError(t, w.Flush())
			assert.Equal(t, tt.expected, w.String())
		})
	}
}

func TestComponentInputBoxFrameInside(t *testing.T) {
	const width, height = 24, 6
	line := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for x := range 4 {
		line.Set(x, 1, color.NRGBA{R: 0x80, A: 0xff})
	}
	const uri = "file:///nonexistent/line.png"
	graphics := component.FrameCharSetDefault()
	graphics.Graphics = component.FrameCharSetGraphics{HorizontalTop: uri}
	tests := []struct {
		name    string
		cs      component.FrameCharSet
		frame   term.Attributes
		inputBg term.Color
		// wantFrame is the background of the frame's top edge, and fills
		// whether a fill paints the inside of its images.
		wantFrame term.Color
		fills     bool
	}{
		{
			name: "images keep the chat's background and fill their inside", cs: graphics,
			inputBg: term.ColorRed, wantFrame: term.ColorNavy, fills: true,
		},
		{
			name: "images take the frame's own background", cs: graphics,
			frame:   term.Attributes{Bg: term.ColorTeal},
			inputBg: term.ColorRed, wantFrame: term.ColorTeal, fills: true,
		},
		{
			name: "images without an input background fill nothing", cs: graphics,
			wantFrame: term.ColorNavy,
		},
		{
			name: "runes take the input's background", cs: component.FrameCharSetDefault(),
			inputBg: term.ColorRed, wantFrame: term.ColorRed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp := NewComponent(ComponentConfig{
				BackgroundColor:      term.ColorNavy,
				InputBackgroundColor: tt.inputBg,
				InputBox: InputBoxConfig{
					FrameAttr: tt.frame,
					Images:    imageuritest.NewCache(map[string]image.Image{uri: line}),
				},
			})
			t.Cleanup(func() { assert.NoError(t, comp.Close()) })
			h, tx, _ := Handler(context.Background(), new(sync.Mutex), comp, term.NopInterrupter())
			defer close(tx)
			h.Resize(width, height)
			comp.SetInputBoxFrameCharSet(tt.cs)
			h.Draw(term.NewStringWriter(width, height))

			w := &fillRecorder{StringWriter: term.NewStringWriter(width, height)}
			h.Draw(w)
			require.NoError(t, w.Flush())
			pos := comp.InputPosition()
			assert.Equal(t, tt.wantFrame, w.Cells()[pos.Y*width+pos.X+1].Bg)
			var masks []recordedFill
			for _, f := range w.fills {
				if f.layer == term.ImageLayerBelowText {
					masks = append(masks, f)
				}
			}
			if !tt.fills {
				assert.Empty(t, masks)
				return
			}
			boxW := comp.boxWidth(width)
			require.Len(t, masks, boxW-2, "a fill under each image of the top edge")
			for i, f := range masks {
				assert.Equal(t, term.ColorRed, f.color)
				assert.Equal(t, image.Rect(pos.X+1+i, pos.Y, pos.X+2+i, pos.Y+1), f.cells)
			}
		})
	}
}

func TestComponentSetInputBoxColors(t *testing.T) {
	const width, height = 24, 6
	tests := []struct {
		name           string
		opened         ComponentConfig
		frame, content term.Attributes
		bg             term.Color
		wantFrame      term.Attributes
		wantInputBg    term.Color
	}{
		{
			name:        "a new input background",
			opened:      ComponentConfig{InputBackgroundColor: term.ColorGray},
			frame:       term.Attributes{Fg: term.ColorAqua},
			content:     term.Attributes{Fg: term.ColorOlive},
			bg:          term.ColorRed,
			wantFrame:   term.Attributes{Fg: term.ColorAqua, Bg: term.ColorRed},
			wantInputBg: term.ColorRed,
		},
		{
			name:        "an input background where there was none",
			frame:       term.Attributes{Fg: term.ColorAqua, Bg: term.ColorNavy},
			bg:          term.ColorBlue,
			wantFrame:   term.Attributes{Fg: term.ColorAqua, Bg: term.ColorBlue},
			wantInputBg: term.ColorBlue,
		},
		{
			name: "no input background leaves the frame's",
			opened: ComponentConfig{
				InputBackgroundColor: term.ColorGray,
				InputBox:             InputBoxConfig{FrameAttr: term.Attributes{Fg: term.ColorAqua}},
			},
			frame:       term.Attributes{Bg: term.ColorNavy},
			wantFrame:   term.Attributes{Bg: term.ColorNavy},
			wantInputBg: term.ColorDefault,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp := NewComponent(tt.opened)
			t.Cleanup(func() { assert.NoError(t, comp.Close()) })
			h, tx, _ := Handler(context.Background(), new(sync.Mutex), comp, term.NopInterrupter())
			defer close(tx)
			h.Resize(width, height)
			typeText(h, "hi")

			comp.SetInputBoxColors(tt.frame, tt.content, tt.bg)
			w := term.NewStringWriter(width, height)
			h.Draw(w)
			pos := comp.InputPosition()
			corner := w.Cells()[pos.Y*width+pos.X]
			require.Equal(t, '┌', corner.Ch)
			assert.Equal(t, tt.wantFrame, corner.Attributes(), "the frame")
			typed := w.Cells()[(pos.Y+1)*width+pos.X+1]
			require.Equal(t, 'h', typed.Ch)
			assert.Equal(t, tt.wantInputBg, typed.Bg, "the input")
			assert.Equal(t, tt.content, comp.cfg.InputBox.ContentAttr, "the feedback inputboxes")
		})
	}
}

func TestComponentSetSendMessageStringConfig(t *testing.T) {
	const width, height = 20, 14
	opened := component.StringConfig{
		Attributes:           term.Attributes{Fg: term.ColorYellow, Bg: term.ColorGray},
		BackgroundAttributes: term.Attributes{Bg: term.ColorGray},
	}
	restyled := component.StringConfig{
		Attributes:           term.Attributes{Fg: term.ColorLime, Bg: term.ColorNavy},
		BackgroundAttributes: term.Attributes{Bg: term.ColorNavy},
	}
	tests := []struct {
		name string
		// before runs before the restyle and after after it.
		before, after func(c *Component)
		find          string
		pinned        bool
		want          term.Attributes
	}{
		{
			name:   "a sent message shown",
			before: func(c *Component) { c.AddSendMessage("hello") },
			find:   "hello",
			want:   restyled.Attributes,
		},
		{
			name:  "a message sent later",
			after: func(c *Component) { c.AddSendMessage("hello") },
			find:  "hello",
			want:  restyled.Attributes,
		},
		{
			name: "the attachments sent with a message",
			before: func(c *Component) {
				c.AddSendMessageAttachments("hello", []Attachment{{Name: "main.go"}})
			},
			find: "main.go",
			want: restyled.Attributes,
		},
		{
			name:   "the line naming the agent that sent a message",
			before: func(c *Component) { c.AddAgentMessage("quiet-owl", "hello") },
			find:   "quiet-owl",
			want:   restyled.Attributes,
		},
		{
			name: "the pinned message",
			before: func(c *Component) {
				c.AddSendMessage("pinned")
				for i := range 20 {
					c.AddReceiveMessage(fmt.Sprintf("reply %d", i))
				}
				for range 16 {
					c.SeekUp()
				}
			},
			find:   "pinned",
			pinned: true,
			want:   restyled.Attributes,
		},
		{
			name:   "a sent message shown as markdown keeps the markdown's style",
			before: func(c *Component) { c.AddSendMessageMarkdown("hello") },
			find:   "hello",
			want:   term.Attributes{},
		},
		{
			name: "a message sent after the transcript was reset",
			before: func(c *Component) {
				c.AddSendMessage("gone")
				c.Reset()
				c.AddSendMessage("hello")
			},
			find: "hello",
			want: restyled.Attributes,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp := NewComponent(ComponentConfig{
				PinnedMessageMaxRows:    2,
				SendMessageStringConfig: opened,
			})
			t.Cleanup(func() { assert.NoError(t, comp.Close()) })
			comp.Resize(width, height)
			if tt.before != nil {
				tt.before(comp)
			}
			comp.Draw(term.NewStringWriter(width, height))

			comp.SetSendMessageStringConfig(restyled)
			if tt.after != nil {
				tt.after(comp)
			}
			w := term.NewStringWriter(width, height)
			comp.Draw(w)
			require.NoError(t, w.Flush())
			pos := findText(t, w, width, tt.find)
			offset := comp.MessagesPosition()
			at := term.Coordinates{X: pos.X - offset.X, Y: pos.Y - offset.Y}
			require.Equal(t, tt.pinned, comp.PinnedMessageAt(at), "pinned")
			assert.Equal(t, tt.want, w.Cells()[pos.Y*width+pos.X].Attributes())
		})
	}
}
