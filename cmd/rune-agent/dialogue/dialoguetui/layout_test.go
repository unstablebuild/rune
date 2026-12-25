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
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/handler/handlertest"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
)

func TestDialogueLayout(t *testing.T) {
	cases := []layoutCase{
		{
			name:   "default split",
			width:  24,
			height: 10,
			steps: []handlertest.SequenceTestCase{{
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "typed text fills the single box row",
			width:  24,
			height: 10,
			steps: []handlertest.SequenceTestCase{{
				InputSequence: "hello<space>there",
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │hello there▐      │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "wrapping grows the box upwards",
			width:  24,
			height: 10,
			steps: []handlertest.SequenceTestCase{{
				// the box is 20 columns wide, so 18 columns of content fit
				InputSequence: strings.Repeat("x", 18),
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │xxxxxxxxxxxxxxxxxx▐  \n" +
					"  └──────────────────┘  ",
			}, {
				InputSequence: "y",
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │xxxxxxxxxxxxxxxxxy▐  \n" +
					"  │                  │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "backspace shrinks the box back",
			width:  24,
			height: 10,
			steps: []handlertest.SequenceTestCase{{
				InputSequence: strings.Repeat("x", 19),
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │xxxxxxxxxxxxxxxxxx▐  \n" +
					"  │                  │  \n" +
					"  └──────────────────┘  ",
			}, {
				InputSequence: "<backspace>",
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │xxxxxxxxxxxxxxxxx▐│  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "box is capped so the conversation keeps two rows",
			width:  24,
			height: 8,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "first"},
				{Type: MessageEventBreak},
				{Type: MessageEventText, Text: "second"},
			},
			steps: []handlertest.SequenceTestCase{{
				InputSequence: strings.Repeat("z", 90),
				Expected: "second                  \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │zzzzzzzzzzzzzzzzzz▐  \n" +
					"  │                  │  \n" +
					"  │                  │  \n" +
					"  │                  │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "box keeps its three row floor on a short viewport",
			width:  24,
			height: 5,
			steps: []handlertest.SequenceTestCase{{
				InputSequence: strings.Repeat("z", 40),
				Expected: "                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │zzzzzzzzzzzzzzzzzz▐  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "viewport shorter than the box floor drops the frame",
			width:  24,
			height: 2,
			steps: []handlertest.SequenceTestCase{{
				InputSequence: "hi",
				Expected: "  hi▐                   \n" +
					"                        ",
			}},
		},
		{
			name:   "single row viewport",
			width:  24,
			height: 1,
			steps: []handlertest.SequenceTestCase{{
				InputSequence: "hi",
				Expected:      "  hi▐                   ",
			}},
		},
		{
			name:   "odd width keeps the box on the column grid",
			width:  25,
			height: 8,
			steps: []handlertest.SequenceTestCase{{
				InputSequence: "odd",
				Expected: "                         \n" +
					"                         \n" +
					"                         \n" +
					"                         \n" +
					"                         \n" +
					"  ┌──────────────────┐   \n" +
					"  │odd▐              │   \n" +
					"  └──────────────────┘   ",
			}},
		},
		{
			name:   "viewport too narrow for a frame",
			width:  3,
			height: 6,
			steps: []handlertest.SequenceTestCase{{
				InputSequence: "ab",
				Expected: "   \n" +
					"   \n" +
					"   \n" +
					"   \n" +
					"   \n" +
					"ab▐",
			}},
		},
		{
			name:   "full width input row",
			width:  24,
			height: 8,
			cfg:    ComponentConfig{InputRowColumns: component.MaxCols},
			steps: []handlertest.SequenceTestCase{{
				InputSequence: "wide",
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"┌──────────────────────┐\n" +
					"│wide▐                 │\n" +
					"└──────────────────────┘",
			}},
		},
		{
			name:   "single column input row",
			width:  24,
			height: 8,
			cfg:    ComponentConfig{InputRowColumns: 1},
			steps: []handlertest.SequenceTestCase{{
				InputSequence: "narrow",
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"          ow▐           \n" +
					"                        \n" +
					"                        ",
			}},
		},
		{
			// NOTE: the compose box wraps on rune count, not display width,
			// so ten double width runes (20 columns) still fit on the single
			// 18 column row and scroll horizontally instead of wrapping.
			name:   "wide runes overflow the box row",
			width:  24,
			height: 10,
			steps: []handlertest.SequenceTestCase{{
				InputSequence: "世界世界世界世界世界",
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │界 世 界 世 界 世 界 世 界 ▐  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "wide runes in the conversation",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "你好世界，這是一個比較長的回覆"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "你 好 世 界 ， 這 是 一 個 比 較 長 \n" +
					"的 回 覆                   \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "control runes in the conversation",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "a\tb\x00c\x07d"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "a b c d                 \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "empty message text",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: ""},
				{Type: MessageEventBreak},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "conversation taller than its region keeps the tail visible",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "one"},
				{Type: MessageEventBreak},
				{Type: MessageEventText, Text: "two"},
				{Type: MessageEventBreak},
				{Type: MessageEventText, Text: "three"},
				{Type: MessageEventBreak},
				{Type: MessageEventText, Text: "four"},
				{Type: MessageEventBreak},
				{Type: MessageEventText, Text: "five"},
				{Type: MessageEventBreak},
				{Type: MessageEventText, Text: "six"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "                        \n" +
					"four                    \n" +
					"                        \n" +
					"five                    \n" +
					"                        \n" +
					"six                     \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "a growing box takes rows from the conversation",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "one"},
				{Type: MessageEventBreak},
				{Type: MessageEventText, Text: "two"},
				{Type: MessageEventBreak},
				{Type: MessageEventText, Text: "three"},
			},
			steps: []handlertest.SequenceTestCase{{
				InputSequence: strings.Repeat("x", 19),
				Expected: "one                     \n" +
					"                        \n" +
					"two                     \n" +
					"                        \n" +
					"three                   \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │xxxxxxxxxxxxxxxxxx▐  \n" +
					"  │                  │  \n" +
					"  └──────────────────┘  ",
			}, {
				InputSequence: strings.Repeat("x", 18),
				Expected: "                        \n" +
					"two                     \n" +
					"                        \n" +
					"three                   \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │xxxxxxxxxxxxxxxxxx▐  \n" +
					"  │                  │  \n" +
					"  │                  │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "error message alongside a wrapped box",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventError, Text: "boom: something went wrong"},
			},
			steps: []handlertest.SequenceTestCase{{
				InputSequence: strings.Repeat("x", 19),
				Expected: "! boom: something went  \n" +
					"wrong                   \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │xxxxxxxxxxxxxxxxxx▐  \n" +
					"  │                  │  \n" +
					"  └──────────────────┘  ",
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runLayoutCase(t, tc)
		})
	}
}

func TestDialogueLayoutCursorFreshBeforeDraw(t *testing.T) {
	const width, height = 24, 10
	h := newLayoutHandler(t, layoutCase{width: width, height: height})
	w := term.NewStringWriter(width, height)
	h.Draw(w)

	top, _, ok := h.Cursor()
	require.True(t, ok)
	var grew bool
	for range 24 {
		h.Handle(term.Event{Type: term.EventKey, Ch: 'x'})

		preDraw, _, ok := h.Cursor()
		require.True(t, ok)
		h.Draw(w)
		postDraw, _, ok := h.Cursor()
		require.True(t, ok)

		assert.Equal(t, postDraw, preDraw,
			"cursor must not lag the frame the box grows in")
		if preDraw.Y < top.Y {
			grew = true
		}
	}
	assert.True(t, grew, "typing never wrapped the compose box")
}

func TestDialogueLayoutIdleDrawDoesNotResize(t *testing.T) {
	comp := NewComponent(ComponentConfig{})
	comp.Resize(24, 10)

	counter := new(resizeCounter)
	comp.AddCommandOutput(counter)

	w := term.NewStringWriter(24, 10)
	comp.Draw(w)
	settled := counter.resizes
	require.Positive(t, settled)

	for range 5 {
		comp.Draw(w)
	}
	assert.Equal(t, settled, counter.resizes, "idle frames must not resize messages")

	// content that grows must still be re-laid out
	counter.rows = 4
	comp.Draw(w)
	assert.Greater(t, counter.resizes, settled)
}

func TestDialogueHTML(t *testing.T) {
	for _, tc := range []layoutCase{
		{
			name:   "styles and line breaks",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<p>Press <kbd>q</kbd> to <b>quit</b><br>or <i>wait</i>.</p>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "Press q to quit         \n" +
					"or wait.                \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "headings and paragraphs",
			width:  24,
			height: 12,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<h2>Set up</h2><p>Install it.</p><p>Run it.</p>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "                        \n" +
					"Set up                  \n" +
					"                        \n" +
					"Install it.             \n" +
					"                        \n" +
					"Run it.                 \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "nested lists",
			width:  24,
			height: 12,
			events: []MessageEvent{
				{Type: MessageEventText, Text: `<ol start="9"><li>build<ul><li>fast<li>small</ul><li>ship</ol>`},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "9.  build               \n" +
					"    • fast              \n" +
					"    • small             \n" +
					"10. ship                \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "a table with a header and spans",
			width:  24,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<table><tr><th align=center>Key<th align=right>Does<tr><td>q<td align=center>quit<tr><td colspan=2>more</table>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "┌───────────┬──────────┐\n" +
					"│    Key    │      Does│\n" +
					"├───────────┼──────────┤\n" +
					"│     q     │      quit│\n" +
					"│   more    │          │\n" +
					"└───────────┴──────────┘\n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "a table wider than the chat",
			width:  24,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<table><tr><th>Command<th>What it does<tr><td>make test<td>runs every test</table>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "┌───────────┬──────────┐\n" +
					"│Command    │What it   │\n" +
					"│           │does      │\n" +
					"├───────────┼──────────┤\n" +
					"│make test  │runs every│\n" +
					"│           │test      │\n" +
					"└───────────┴──────────┘\n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "markdown in elements",
			width:  24,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<details>\n<summary>Log</summary>\n\n- ran *tests*\n- **ok**\n\n</details>\n\nDone."},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "Log                     \n" +
					"                        \n" +
					"• ran tests             \n" +
					"• ok                    \n" +
					"                        \n" +
					"Done.                   \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "code keeps its lines",
			width:  24,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<pre><code class=\"language-go\">a := 1\n\nb &lt;- a\n</code></pre>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "                        \n" +
					"  a := 1                \n" +
					"                        \n" +
					"  b <- a                \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "quotes",
			width:  24,
			height: 12,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<blockquote>Do <b>not</b> ship.<p>Ever.</p></blockquote>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "│ Do not ship.          \n" +
					"│ Ever.                 \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "an image that is not loaded",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: `<p align="center"><img src="logo.png" alt="Logo"></p>`},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "Logo                    \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "names in angle brackets are text",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "Use <esc> or cd <path>, then <b>go</b>."},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "Use <esc> or cd <path>, \n" +
					"then go.                \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "a script is shown as code",
			width:  24,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventText, Text: `<p>a</p><script>x("<b>")</script><p>b</p>`},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "a                       \n" +
					"                        \n" +
					"                        \n" +
					"  <script>x(\"<b>\")</sc  \n" +
					"  ript>                 \n" +
					"                        \n" +
					"                        \n" +
					"b                       \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "markup that is only text",
			width:  24,
			height: 12,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "&lt;b&gt;a&lt;/b&gt; `<b>`\n\n<p>&lt;br&gt; &amp;amp;</p>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "<b>a</b> <b>            \n" +
					"                        \n" +
					"<br> &amp;              \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "a narrow chat",
			width:  9,
			height: 20,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<h1>Title</h1><ul><li>first item</ul><table><tr><td>ab<td>cd</table>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "         \n" +
					" Title   \n" +
					"         \n" +
					"• first  \n" +
					"  item   \n" +
					"         \n" +
					"┌───┬───┐\n" +
					"│ab │cd │\n" +
					"└───┴───┘\n" +
					"         \n" +
					"         \n" +
					"         \n" +
					"         \n" +
					"         \n" +
					"         \n" +
					"         \n" +
					"         \n" +
					"┌─────┐  \n" +
					"│▐    │  \n" +
					"└─────┘  ",
			}},
		},
		{
			name:   "a wide chat",
			width:  48,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<h1>Title</h1><ul><li>first item</ul><table><tr><td>ab<td>cd</table>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "                                                \n" +
					" Title                                          \n" +
					"                                                \n" +
					"• first item                                    \n" +
					"                                                \n" +
					"┌───────────────────────┬──────────────────────┐\n" +
					"│ab                     │cd                    │\n" +
					"└───────────────────────┴──────────────────────┘\n" +
					"                                                \n" +
					"                                                \n" +
					"                                                \n" +
					"    ┌──────────────────────────────────────┐    \n" +
					"    │▐                                     │    \n" +
					"    └──────────────────────────────────────┘    ",
			}},
		},
		{
			name:   "an answer cut in the middle of a tag",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: `one <b>two</b> <a href="x`},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "one two <a href=\"x      \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "chunks that split tags, references and characters",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventText, Text: "<p>a <st"},
				{Type: MessageEventText, Text: "rong>b</str"},
				{Type: MessageEventText, Text: "ong> &a"},
				{Type: MessageEventText, Text: "mp; \xe2\x82"},
				{Type: MessageEventText, Text: "\xac</p>"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "a b & €                 \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "reasoning then an answer",
			width:  24,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventReasoning, Text: "<b>Check</b> it<br>twice"},
				{Type: MessageEventText, Text: "<b>Yes</b>."},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "Check it                \n" +
					"twice                   \n" +
					"                        \n" +
					"ctrl-o to collapse      \n" +
					"Yes.                    \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "what the user sends is as they wrote it",
			width:  24,
			height: 10,
			events: []MessageEvent{
				{Type: MessageEventUserMessage, Text: "<b>x</b> &lt; <br>y"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "<b>x</b> &lt; <br>y     \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "errors and warnings are as they came",
			width:  24,
			height: 12,
			events: []MessageEvent{
				{Type: MessageEventError, Text: "<b>x</b> &lt; <br>y"},
				{Type: MessageEventWarning, Text: "<b>x</b> &lt; <br>y"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "! <b>x</b> &lt; <br>y   \n" +
					"<b>x</b> &lt; <br>y     \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │▐                 │  \n" +
					"  └──────────────────┘  ",
			}},
		},
		{
			name:   "tool calls and their output are as they came",
			width:  32,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventToolCall, ToolCallID: "1", ToolName: "grep", ToolSummary: "<b>x</b>"},
				{Type: MessageEventToolResult, ToolCallID: "1", ToolName: "grep", ToolSummary: "<b>x</b>", ToolOutput: "<b>x</b> &lt; <br>y"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "✓ grep <b>x</b>                 \n" +
					"<b>x</b> &lt; <br>y             \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"  ┌────────────────────────┐    \n" +
					"  │▐                       │    \n" +
					"  └────────────────────────┘    ",
			}},
		},
		{
			name:   "a sub-agent's calls and result are as they came",
			width:  32,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventToolCall, ToolCallID: "1", ToolName: "agent"},
				{Type: MessageEventToolCall, ParentToolCallID: "1", ToolCallID: "2", ToolName: "grep", ToolSummary: "<i>x</i>"},
				{Type: MessageEventToolResult, ParentToolCallID: "1", ToolCallID: "2", ToolName: "grep", ToolSummary: "<i>x</i>"},
				{Type: MessageEventChildResult, ParentToolCallID: "1", ToolOutput: "<b>x</b> &lt;"},
				{Type: MessageEventToolResult, ToolCallID: "1", ToolName: "agent", ToolOutput: "<b>x</b> &lt;"},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "✓ agent                         \n" +
					"<b>x</b> &lt;                   \n" +
					"✓ grep <i>x</i>                 \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"  ┌────────────────────────┐    \n" +
					"  │▐                       │    \n" +
					"  └────────────────────────┘    ",
			}},
		},
		{
			name:   "memories are as they were saved",
			width:  32,
			height: 14,
			events: []MessageEvent{
				{Type: MessageEventMemoryRecall, Memories: []MemoryRecallEntry{{ID: "a", Content: "<b>x</b> &lt; <br>y"}}},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "󰍛  memory recall                \n" +
					"󰍛  a                            \n" +
					"<b>x</b> &lt; <br>y             \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"                                \n" +
					"  ┌────────────────────────┐    \n" +
					"  │▐                       │    \n" +
					"  └────────────────────────┘    ",
			}},
		},
		{
			name:   "a prompt has elements in its body only",
			width:  44,
			height: 18,
			events: []MessageEvent{
				{
					Type:          MessageEventPrompt,
					PromptTitle:   "Run <b>it</b>?",
					PromptBody:    "Runs <code>make</code>:<ul><li>a<li>b</ul>",
					PromptOptions: []PromptEventOption{{Label: "<b>Yes</b>", Description: "<i>Once</i>"}, {Label: "No"}},
					PromptResult:  make(chan []string, 1),
				},
			},
			steps: []handlertest.SequenceTestCase{{
				Expected: "Runs make:                                  \n" +
					"                                            \n" +
					"• a                                         \n" +
					"• b                                         \n" +
					"                                            \n" +
					"Run <b>it</b>?                              \n" +
					"                                            \n" +
					"> <b>Yes</b>                                \n" +
					"      <i>Once</i>                           \n" +
					"  No                                        \n" +
					"                                            \n" +
					"     <up/down> <c-j/k> move · <enter> submit\n" +
					"                                <esc> cancel\n" +
					"                                            \n" +
					"                                            \n" +
					"   ┌──────────────────────────────────┐     \n" +
					"   │                                  │     \n" +
					"   └──────────────────────────────────┘     ",
			}},
		},
		{
			name:   "what is typed is as it was typed",
			width:  24,
			height: 10,
			steps: []handlertest.SequenceTestCase{{
				InputSequence: `\<b\>x\</b\>&lt;`,
				Expected: "                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"                        \n" +
					"  ┌──────────────────┐  \n" +
					"  │<b>x</b>&lt;▐     │  \n" +
					"  └──────────────────┘  ",
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runLayoutCase(t, tc)
		})
	}
}

// layoutCase is a single dialogue layout scenario: a viewport size, the
// conversation events delivered before any input, and the input sequences
// whose resulting frames are pinned.
type layoutCase struct {
	name   string
	width  int
	height int
	cfg    ComponentConfig
	events []MessageEvent
	steps  []handlertest.SequenceTestCase
}

func runLayoutCase(t *testing.T, tc layoutCase) {
	t.Helper()
	h := newLayoutHandler(t, tc)
	if os.Getenv("DIALOGUE_LAYOUT_GOLDEN") == "" {
		handlertest.RunHandlerSequence(t, h, tc.width, tc.height, tc.steps)
		return
	}
	generateLayoutGolden(t, tc, h)
}

// newLayoutHandler builds a dialogue handler for tc, sizes it, and delivers
// tc.events through the real incoming-message channel.
func newLayoutHandler(t *testing.T, tc layoutCase) tui.Handler {
	t.Helper()

	interrupt := make(chan struct{})
	h, tx, rx := Handler(context.Background(), new(sync.Mutex),
		NewComponent(tc.cfg), term.FuncInterrupter(func(context.Context) error {
			interrupt <- struct{}{}
			return nil
		}))
	t.Cleanup(func() { close(tx) })

	// drain submissions so a sequence containing <enter> never blocks
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case <-rx:
			case <-done:
				return
			}
		}
	}()

	// size before delivering content so messages wrap against the real width
	h.Resize(tc.width, tc.height)
	for _, ev := range tc.events {
		tx <- ev
		<-interrupt
	}
	return h
}

func generateLayoutGolden(t *testing.T, tc layoutCase, h tui.Handler) {
	t.Helper()
	h.Resize(tc.width, tc.height)
	w := term.NewStringWriter(tc.width, tc.height)
	for _, step := range tc.steps {
		require.NoError(t, w.Clear(term.Attributes{}))
		keys, err := term.ParseKeys(step.InputSequence)
		require.NoError(t, err)
		for _, k := range keys {
			h.Handle(term.Event{Ch: k.Ch, Mod: k.Mod, Key: k.Key, Type: term.EventKey})
		}
		h.Draw(w)
		if cursor, _, ok := h.Cursor(); ok {
			w.SetCursor(cursor)
		}
		require.NoError(t, w.Flush())
		fmt.Printf("@@@STEP\n%s\n@@@END\n", w.String())
	}
}

// resizeCounter is a message stub that records how many times the layout
// resized it and can report a taller content height on demand.
type resizeCounter struct {
	rows    int
	resizes int
}

func (r *resizeCounter) Resize(int, int)  { r.resizes++ }
func (r *resizeCounter) Draw(term.Writer) {}
func (r *resizeCounter) Height(int) int   { return r.rows }

func TestDialogueLayoutStatusBarRow(t *testing.T) {
	const width, height = 40, 12

	tests := []struct {
		name    string
		cfg     ComponentConfig
		wantBar int
	}{
		{name: "bar disabled", cfg: ComponentConfig{}, wantBar: 0},
		{
			name:    "bar enabled",
			cfg:     ComponentConfig{StatusBar: StatusBarConfig{Enabled: true}},
			wantBar: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			comp := NewComponent(tt.cfg)
			t.Cleanup(func() { _ = comp.Close() })
			comp.Resize(width, height)

			assert.Equal(t, tt.wantBar, comp.barHeight())

			boxH := comp.boxHeight(comp.boxWidth(width))
			assert.Equal(t, height-tt.wantBar,
				comp.InputPosition().Y+boxH,
				"compose box must sit directly above the bar")

			if tt.wantBar > 0 {
				assert.Equal(t, height-1, comp.barArea.Position().Y)
				assert.Equal(t, width, comp.barArea.Width())
				assert.Equal(t, 1, comp.barArea.Height())
			}
		})
	}
}

func TestDialogueLayoutStatusBarYieldsToTranscript(t *testing.T) {
	for height := 1; height <= 12; height++ {
		comp := NewComponent(ComponentConfig{
			StatusBar: StatusBarConfig{Enabled: true},
		})
		comp.Resize(40, height)

		barH := comp.barHeight()
		if height <= minMessagesRows {
			assert.Zero(t, barH, "height %d", height)
		} else {
			assert.Equal(t, 1, barH, "height %d", height)
		}

		boxH := comp.boxHeight(comp.boxWidth(40))
		assert.LessOrEqual(t, boxH, max(3, height-minMessagesRows-barH),
			"compose box must yield rows at height %d", height)
		assert.Equal(t, height-barH, comp.InputPosition().Y+min(boxH, height-barH),
			"height %d", height)
		_ = comp.Close()
	}
}
