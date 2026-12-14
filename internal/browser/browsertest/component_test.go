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

package browsertest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/storageapi/storagestub"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"github.com/unstablebuild/rune-go-sdk/component"
	"github.com/unstablebuild/rune-go-sdk/component/comptest"
	"github.com/unstablebuild/rune-go-sdk/handler"
	"github.com/unstablebuild/rune-go-sdk/handler/handlertest"
	"github.com/unstablebuild/rune-go-sdk/term"
	"github.com/unstablebuild/rune-go-sdk/tui"
	tcomponent "unstable.build/rune/internal/component"
	"unstable.build/rune/internal/component/imageuri"
	"unstable.build/rune/internal/component/imageuri/imageuritest"

	"unstable.build/rune/internal/browser"
)

func splitVerticalLeft(c *browser.Component, h browserapi.Handler) (browser.Window, bool) {
	return c.Split(browserapi.OrientationLeft, c.Focus(), h)
}
func splitVerticalRight(c *browser.Component, h browserapi.Handler) (browser.Window, bool) {
	return c.Split(browserapi.OrientationRight, c.Focus(), h)
}
func splitHorizontalAbove(c *browser.Component, h browserapi.Handler) (browser.Window, bool) {
	return c.Split(browserapi.OrientationTop, c.Focus(), h)
}
func splitHorizontalBelow(c *browser.Component, h browserapi.Handler) (browser.Window, bool) {
	return c.Split(browserapi.OrientationBottom, c.Focus(), h)
}

var splitSuite = []struct {
	method string
	split  func(c *browser.Component, h browserapi.Handler) (browser.Window, bool)
}{
	{"SplitVerticalLeft:", splitVerticalLeft},
	{"SplitVerticalRight:", splitVerticalRight},
	{"SplitHorizontalAbove:", splitHorizontalAbove},
	{"SplitHorizontalBelow:", splitHorizontalBelow},
}

func freeTabs(c *browser.Component) (ret int) {
	for _, t := range c.Tabs() {
		_, ok := t.Window()
		if !ok {
			ret++
		}
	}
	return
}

func TestComponentCloseWindow(t *testing.T) {

	t.Run("closing the last window returns error", func(t *testing.T) {
		c := browser.NewComponent(browserConfig())
		assert.Error(t, c.Focus().Close())

		// makes sure that window list is not corrupted
		c.RemoveAllTabs()
	})

	for _, _tcase := range splitSuite {
		tcase := _tcase
		t.Run(tcase.method+"closes window correctly", func(t *testing.T) {
			c := browser.NewComponent(browserConfig())
			uri, err := workspaceapi.ParseURI("file:///OAK")
			require.NoError(t, err)

			var h browserapi.Handler
			h = NewTestHandler()
			h = c.NewTab(uri, 'x', "OAK", h, nil)

			win, ok := tcase.split(c, h)
			require.True(t, ok)
			require.Equal(t, 2, c.Tiles())

			assert.NoError(t, win.Close())
			require.Equal(t, 1, c.Tiles())

			assert.Equal(t, 1, freeTabs(c))
		})

		t.Run(tcase.method+"Close is idempotent", func(t *testing.T) {
			c := browser.NewComponent(browserConfig())
			win, ok := tcase.split(c, NewTestHandler())
			require.True(t, ok)
			require.NoError(t, win.Close())
			assert.NoError(t, win.Close())
		})

		t.Run(tcase.method+"close window on handler exit", func(t *testing.T) {
			c := browser.NewComponent(browserConfig())
			var h browserapi.Handler
			h = NewTestHandler()
			h.(*TestHandler).Exit = true
			h.(*TestHandler).Handled = true
			win, ok := tcase.split(c, h)
			require.True(t, ok)

			assert.Equal(t, 0, len(c.Tabs()))
			assert.Equal(t, 2, c.Tiles())

			exit, handled := c.Handle(term.Event{})
			require.True(t, handled)
			require.False(t, exit)

			assert.Equal(t, 0, len(c.Tabs()))
			assert.Equal(t, 1, c.Tiles())
			assert.True(t, win.Closed())
			require.NoError(t, win.Close(), "closing a closed window is a no-op")
			assert.Equal(t, 1, c.Tiles())
		})

		t.Run(tcase.method+"trying to close last window does not corrupt state", func(t *testing.T) {
			c := browser.NewComponent(browserConfig())

			require.Error(t, c.Focus().Close())

			win, ok := tcase.split(c, NewTestHandler())
			require.True(t, ok)

			require.NoError(t, win.Close())
			require.Error(t, c.Focus().Close())
		})
	}
}

func updateWithNextFreeTab(c *browser.Component, win browser.Window) bool {
	return c.NextTab(win)
}

func TestComponentRemoveAllTabs(t *testing.T) {
	w1 := browser.NewComponent(browserConfig())
	w2 := browser.NewComponent(browserConfig())
	w2.Split(browserapi.OrientationDefault, w2.Focus(), NewTestHandler())

	tsuite := []struct {
		description string
		c           *browser.Component
		before      int
		after       int
	}{
		{"removes all tabs with one window", w1, 3, 0},
		{"removes all tabs with multiple windows", w2, 3, 0},
	}

	for _, tcase := range tsuite {
		c := tcase.c
		before := tcase.before
		after := tcase.after
		t.Run(tcase.description, func(t *testing.T) {
			uri1, err := workspaceapi.ParseURI("file:///a")
			require.NoError(t, err)
			uri2, err := workspaceapi.ParseURI("file:///b")
			require.NoError(t, err)
			uri3, err := workspaceapi.ParseURI("file:///c")
			require.NoError(t, err)

			handlers := [3]testCloser{}
			c.NewTab(uri1, 'x', "a", &handlers[0], &handlers[0])
			c.NewTab(uri2, 'x', "b", &handlers[1], &handlers[1])
			c.NewTab(uri3, 'x', "c", &handlers[2], &handlers[2])
			updateWithNextFreeTab(c, c.Focus())
			c.ShiftFocus()
			updateWithNextFreeTab(c, c.Focus())

			assert.Equal(t, before, len(c.Tabs()))

			for _, h := range handlers {
				assert.Equal(t, 0, h.closed)
			}

			c.RemoveAllTabs()

			assert.Equal(t, after, len(c.Tabs()))
			for _, h := range handlers {
				// closer + handler
				assert.Equal(t, 2, h.closed)
			}
		})
	}
}

type testCloser struct {
	handler.TestHandler
	closed int
}

func (t *testCloser) Close() error {
	t.closed++
	return nil
}

func assertFreeTab(t *testing.T, h tui.Handler, free bool) {
	_, ok := h.(*browser.Tab).Window()
	assert.Equal(t, free, !ok)
}

func assertWindowContent(t *testing.T, win browser.Window, expected browserapi.Handler) {
	content, err := win.Content()
	require.NoError(t, err)
	assert.Equal(t, expected, content)
}

func TestComponentSetContent(t *testing.T) {
	for _, _tcase := range splitSuite {
		tcase := _tcase
		t.Run(tcase.method, func(t *testing.T) {
			c := browser.NewComponent(browserConfig())
			win0 := c.Focus()
			uri, err := workspaceapi.ParseURI("file:///Merry_Christmas")
			require.NoError(t, err)

			christmasTab := c.NewTab(uri, 'x', "Merry Christmas", NewTestHandler(), nil)

			assertFreeTab(t, christmasTab, true)
			require.NoError(t, win0.SetContent(christmasTab))
			assertFreeTab(t, christmasTab, false)
			assertWindowContent(t, win0, christmasTab)
			assert.False(t, c.NextTab(win0))

			h2 := browser.NopHandler(&handler.TestHandler{})
			win1, ok := tcase.split(c, h2)
			require.True(t, ok)
			assertWindowContent(t, win1, h2)
			require.Error(t, win1.SetContent(christmasTab))
			assertWindowContent(t, win1, h2)
			assertFreeTab(t, christmasTab, false)

			h3 := browser.NopHandler(&handler.TestHandler{})
			require.NoError(t, win1.SetContent(h3))
			assertWindowContent(t, win1, h3)
			assertFreeTab(t, christmasTab, false)

			h4 := browser.NopHandler(&handler.TestHandler{})
			require.NoError(t, win0.SetContent(h4))
			assertWindowContent(t, win0, h4)
			assertFreeTab(t, christmasTab, true)
		})
	}
}

type testTabSubscriber struct {
	t browser.Tab
}

func (s *testTabSubscriber) OnFocus(t *browser.Tab) {
	s.t = *t
}

func (s *testTabSubscriber) OnFree(t *browser.Tab) {
	s.t = *t
}

func TestComponentEditWindowTab(t *testing.T) {
	for _, _tcase := range splitSuite {
		tcase := _tcase
		t.Run(tcase.method, func(t *testing.T) {
			c := browser.NewComponent(browserConfig())
			win0 := c.Focus()
			uri1, err := workspaceapi.ParseURI("file:///AMZN")
			require.NoError(t, err)
			uri2, err := workspaceapi.ParseURI("file:///TSLA")
			require.NoError(t, err)
			uri3, err := workspaceapi.ParseURI("file:///GOOG")
			require.NoError(t, err)

			amzn := c.NewTab(uri1, 'x', "AMZN", NewTestHandler(), nil)
			updateWithNextFreeTab(c, win0)
			tsla := c.NewTab(uri2, 'x', "TSLA", NewTestHandler(), nil)
			goog := c.NewTab(uri3, 'x', "GOOG", NewTestHandler(), nil)
			win, ok := tcase.split(c, goog)
			require.True(t, ok)

			googSubs := testTabSubscriber{}
			goog.Subscribe(&googSubs)

			assertFreeTab(t, amzn, false)
			assertFreeTab(t, tsla, true)
			assertFreeTab(t, goog, false)
			assertFreeTab(t, &googSubs.t, false)

			for range 3 {
				assert.True(t, c.NextTab(win))
			}

			assertFreeTab(t, amzn, false)
			assertFreeTab(t, tsla, false)
			assertFreeTab(t, goog, true)
			assertFreeTab(t, &googSubs.t, true)

			for range 3 {
				assert.True(t, c.PreviousTab(win0))
			}

			assertFreeTab(t, amzn, true)
			assertFreeTab(t, tsla, false)
			assertFreeTab(t, goog, false)
			assertFreeTab(t, &googSubs.t, false)

			assert.True(t, updateWithNextFreeTab(c, win0))

			assertFreeTab(t, amzn, false)
			assertFreeTab(t, tsla, false)
			assertFreeTab(t, goog, true)
			assertFreeTab(t, &googSubs.t, true)

			assert.True(t, updateWithNextFreeTab(c, win0))

			assertFreeTab(t, amzn, true)
			assertFreeTab(t, tsla, false)
			assertFreeTab(t, goog, false)
			assertFreeTab(t, &googSubs.t, false)

			assert.Error(t, win0.SetContent(tsla))
			assert.NoError(t, win0.SetContent(amzn))

			assertFreeTab(t, amzn, false)
			assertFreeTab(t, tsla, false)
			assertFreeTab(t, goog, true)
			assertFreeTab(t, &googSubs.t, true)

			assertWindowContent(t, win0, amzn)
			assertWindowContent(t, win, tsla)
		})
	}
}

func TestComponentSetContentUnmount(t *testing.T) {
	c := browser.NewComponent(browserConfig())
	win0 := c.Focus()
	h1 := NewTestHandler()
	h2 := NewTestHandler()
	var closed int
	h1.CloseCallback = func() error {
		closed++
		return nil
	}
	assert.NoError(t, win0.SetContent(h1))
	assertWindowContent(t, win0, h1)
	assert.NoError(t, win0.SetContent(h2))
	assertWindowContent(t, win0, h2)
	assert.Equal(t, 1, closed)

	assert.NoError(t, win0.SetContent(h1))
	assertWindowContent(t, win0, h1)
	assert.Equal(t, 1, closed)
	content1, err := win0.Content()
	require.NoError(t, err)

	assert.NoError(t, win0.SetContent(content1))
	assertWindowContent(t, win0, h1)
	// closed and mounted again
	assert.Equal(t, 2, closed)

	win1, ok := c.Split(browserapi.OrientationBottom, c.Focus(), h2)
	require.True(t, ok)
	assert.Equal(t, 2, closed)

	assert.NoError(t, win0.Close())
	assert.Equal(t, 3, closed)

	assert.Equal(t, c.Focus(), win1)
}

func TestComponentCloseReleasesEveryWindow(t *testing.T) {
	uri, err := workspaceapi.ParseURI("file:///tab")
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		open func(*testing.T, *browser.Component, func() func() error)
	}{{
		name: "the last tiled window",
		open: func(t *testing.T, c *browser.Component, closer func() func() error) {
			require.NoError(t, c.Focus().SetContent(closingHandler(closer())))
		},
	}, {
		name: "every tiled window",
		open: func(t *testing.T, c *browser.Component, closer func() func() error) {
			require.NoError(t, c.Focus().SetContent(closingHandler(closer())))
			_, ok := c.Split(browserapi.OrientationBottom, c.Focus(),
				closingHandler(closer()))
			require.True(t, ok)
			_, ok = c.Split(browserapi.OrientationRight, c.Focus(),
				closingHandler(closer()))
			require.True(t, ok)
		},
	}, {
		name: "a tab in the last tiled window",
		open: func(t *testing.T, c *browser.Component, closer func() func() error) {
			tab := c.NewTab(uri, 'x', "tab", closingHandler(closer()), nil)
			require.NoError(t, c.Focus().SetContent(tab))
		},
	}, {
		name: "tiled beside floating windows",
		open: func(t *testing.T, c *browser.Component, closer func() func() error) {
			require.NoError(t, c.Focus().SetContent(closingHandler(closer())))
			c.Floating(browser.FuncFloatingHandler(
				handler.NewTestFloating(10, 5), closer()),
				browserapi.FloatingConfig{})
		},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			c := browser.NewComponent(browserConfig())
			var closes []*int
			tc.open(t, c, func() func() error {
				n := new(int)
				closes = append(closes, n)
				return func() error {
					*n++
					return nil
				}
			})
			for _, n := range closes {
				require.Zero(t, *n)
			}
			require.NoError(t, c.Close())
			for i, n := range closes {
				assert.Equal(t, 1, *n, "handler %d", i)
			}
		})
	}
}

func closingHandler(closeFn func() error) *TestHandler {
	h := NewTestHandler()
	h.CloseCallback = closeFn
	return h
}

func TestComponentHandlerClose(t *testing.T) {
	cfg := browser.DefaultConfig()

	for _, _tcase := range splitSuite {
		split := _tcase.split
		t.Run(_tcase.method, func(t *testing.T) {
			tsuite := []struct {
				name string
				fn   func(*testing.T, *browser.Component, browser.Window, *testCloser)
			}{
				{
					"nextFreeTab",
					func(t *testing.T, c *browser.Component, win browser.Window, h *testCloser) {
						assert.True(t, updateWithNextFreeTab(c, win))
					},
				}, {
					"EditWindowTabNext",
					func(t *testing.T, c *browser.Component, win browser.Window, h *testCloser) {
						assert.True(t, c.NextTab(win))
					},
				}, {
					"EditWindowTabPrev",
					func(t *testing.T, c *browser.Component, win browser.Window, h *testCloser) {
						assert.True(t, c.PreviousTab(win))
					},
				}, {
					"Window.SetContent",
					func(t *testing.T, c *browser.Component, win browser.Window, h *testCloser) {
						assert.NoError(t, win.SetContent(NewTestHandler()))
					},
				}, {
					"Window.Close",
					func(t *testing.T, c *browser.Component, win browser.Window, h *testCloser) {
						assert.NoError(t, win.Close())
					},
				}, {
					"RemoveWindowContent",
					func(t *testing.T, c *browser.Component, win browser.Window, h *testCloser) {
						assert.True(t, c.RemoveWindowContent(win))
					},
				}, {
					"Handle(exit=true)",
					func(t *testing.T, c *browser.Component, win browser.Window, h *testCloser) {
						h.Exit = true
						h.Handled = true
						exit, handled := c.Handle(term.Event{})
						assert.False(t, exit)
						assert.True(t, handled)
					},
				},
			}

			for _, tcase := range tsuite {
				t.Run(tcase.name, func(t *testing.T) {
					mock := &testCloser{}
					c := browser.NewComponent(cfg)
					uri1, err := workspaceapi.ParseURI("file:///Robinhood")
					require.NoError(t, err)
					uri2, err := workspaceapi.ParseURI("file:///Stash")
					require.NoError(t, err)

					c.NewTab(uri1, 'x', "Robinhood", NewTestHandler(), nil)
					c.NewTab(uri2, 'x', "Stash", NewTestHandler(), nil)
					win, ok := split(c, mock)
					require.True(t, ok)

					tcase.fn(t, c, win, mock)
					assert.Equal(t, 1, mock.closed)
				})
			}
		})
	}
}

func TestComponentMultipleWindow(t *testing.T) {
	w := term.NewStringWriter(20, 8)

	cfg := browser.DefaultConfig()
	cfg.WindowManagerConfig.TopLeft = 'O'
	cfg.WindowManagerConfig.FocusFrameCharSet.TopLeft = 'X'
	c := browser.NewComponent(cfg)
	c.Resize(20, 8)

	// w1 := c.Focus()
	var w2 browser.Window
	var ok bool
	// var w3 Window
	h2 := NewTestHandler()
	h3 := NewTestHandler()
	h3.Ch = 'C'

	tests := []comptest.TestCase{
		{
			nil /* X on top left window is overriden by union */, `
O──────────────────┐
│                  │
├──────────────────┤
│                  │
│                  │
│                  │
│                  │
└──────────────────┘`,
		}, {func() {
			w2, ok = c.Split(browserapi.OrientationBottom, c.Focus(), h2)
			require.True(t, ok)
		}, `
O──────────────────┐
│                  │
├──────────────────┤
│                  │
└──────────────────┘
X──────────────────┐
│AAAAAAAAAAAAAAAAAA│
└──────────────────┘`,
		}, {func() {
			/*w3 =*/ c.Split(browserapi.OrientationRight, c.Focus(), h3)
		}, `
O──────────────────┐
│                  │
├──────────────────┤
│                  │
└──────────────────┘
O────────┐X────────┐
│AAAAAAAA││CCCCCCCC│
└────────┘└────────┘`,
		}, {func() {
			assert.True(t, c.FocusLeft())

			var closeCallbacked int
			h2.Exit = true
			h2.CloseCallback = func() error {
				assert.NoError(t, w2.Close())
				closeCallbacked++
				return nil
			}
			h2.Handled = true
			_, handled := c.Handle(term.Event{})
			assert.True(t, handled)
			assert.Equal(t, 1, closeCallbacked)
		}, /* same as case 1, topleft on window X is overriden */ `
O──────────────────┐
│                  │
├──────────────────┤
│                  │
└──────────────────┘
X──────────────────┐
│CCCCCCCCCCCCCCCCCC│
└──────────────────┘`,
		},
	}

	comptest.TestComponent(t, c, w, tests)
}

func TestComponentPrompt(t *testing.T) {
	t.Run("panics if options are zero in length", func(t *testing.T) {
		c := browser.NewComponent(browser.DefaultConfig())
		assert.Panics(t, func() {
			c.Prompt(browserapi.PromptConfig{Message: "bla", Options: []string{}}, nil)
		})

	})
	t.Run("panics if bindings and options are different lengths", func(t *testing.T) {
		c := browser.NewComponent(browser.DefaultConfig())
		assert.Panics(t, func() {
			c.Prompt(browserapi.PromptConfig{Message: "bla", Options: []string{"a", "b"}, Bindings: []term.KeyComb{{}}}, nil)
		})
	})
	t.Run("panics if message is empty", func(t *testing.T) {
		c := browser.NewComponent(browser.DefaultConfig())
		assert.Panics(t, func() {
			c.Prompt(browserapi.PromptConfig{Message: "", Options: []string{"a", "b"}, Bindings: []term.KeyComb{{}, {}}}, nil)
		})
	})
	t.Run("runs close callback when closed", func(t *testing.T) {
		c := browser.NewComponent(browser.DefaultConfig())
		c.Resize(20, 12)
		closeCalled := false
		c.Prompt(browserapi.PromptConfig{Message: "Albert Pla?", Options: []string{"Buah!", "Hmm"}},
			handler.FuncPromptHandler(
				func(idx int, option string) {},
				func() error {
					closeCalled = true
					return nil
				}))
		c.Close()
		assert.True(t, closeCalled)
	})
	t.Run("close callback can reopen the same prompt", func(t *testing.T) {
		c := browser.NewComponent(browser.DefaultConfig())
		c.Resize(20, 12)
		reopens := 0
		var open func()
		open = func() {
			c.Prompt(browserapi.PromptConfig{Message: "Stay?", Options: []string{"Ok"}},
				handler.FuncPromptHandler(
					func(int, string) {},
					func() error {
						if reopens == 0 {
							reopens++
							open()
						}
						return nil
					}))
		}
		open()
		require.Equal(t, 1, c.FloatingWindows())
		c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEsc})
		assert.Equal(t, 1, reopens, "Esc must run the close callback once")
		assert.Equal(t, 1, c.FloatingWindows(),
			"prompt reopened from its close callback must stay on screen")
	})
	t.Run("select callback can reopen the same prompt", func(t *testing.T) {
		// Mirrors the stay-in-this-prompt pattern (e.g. a "copy URL"
		// button): OnSelect reopens the same message and OnClose
		// reopens unless the select advanced past the prompt. The
		// reopen from OnSelect must survive the dying window's
		// OnClose without stacking a duplicate.
		c := browser.NewComponent(browser.DefaultConfig())
		c.Resize(20, 12)
		advanced := false
		var open func()
		open = func() {
			c.Prompt(browserapi.PromptConfig{Message: "Stay?", Options: []string{"Copy"}},
				handler.FuncPromptHandler(
					func(int, string) {
						advanced = false
						open()
					},
					func() error {
						if !advanced {
							open()
						}
						return nil
					}))
		}
		open()
		require.Equal(t, 1, c.FloatingWindows())
		c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
		assert.Equal(t, 1, c.FloatingWindows(),
			"exactly one prompt must remain after a stay-in-prompt select")
	})
	t.Run("Draw", func(t *testing.T) {
		w := term.NewStringWriter(24, 12)

		cfg := browser.DefaultConfig()
		cfg.WindowManagerConfig.NoMaxSize = false
		c := browser.NewComponent(cfg)
		c.Resize(20, 12)
		uri, err := workspaceapi.ParseURI("file:///Music")
		require.NoError(t, err)

		h := NewTestHandler()
		h.Ch = '8'
		tab := c.NewTab(uri, 'x', "music", h, nil)
		require.NoError(t, c.Focus().SetContent(tab))

		tests := []comptest.TestCase{
			{
				nil, `
┌━━━━━━━───────────┐    
│x music           │    
├──────────────────┤    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
└──────────────────┘    `,
			}, {func() {
				c.Prompt(browserapi.PromptConfig{Message: "Virgen Maria?", Options: []string{"Boh", "Meh"}}, handler.NopPromptHandler())
			}, `
┌──────────────────┐    
│x music           │    
├──────────────────┤    
█●██████████████████    
│                  │    
│  Virgen Maria?   │    
│                  │    
│                  │    
│    Boh    Meh    │    
└──────────────────┘    
│888888888888888888│    
└──────────────────┘    `,
			}, {func() {
				c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
			}, `
┌━━━━━━━───────────┐    
│x music           │    
├──────────────────┤    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
└──────────────────┘    `,
			}, {func() {
				c.Prompt(browserapi.PromptConfig{Message: "Tokischa?", Options: []string{"Yay", "Nay"}},
					handler.FuncPromptHandler(
						func(idx int, option string) {
							c.Prompt(browserapi.PromptConfig{Message: "Robert Love", Options: []string{"YAS!"}},
								handler.NopPromptHandler())
						},
						func() error { return nil }))
				c.Prompt(browserapi.PromptConfig{Message: "Rosalia?", Options: []string{"Yay", "Nay"}}, handler.NopPromptHandler())
			}, `
┌──────────────────┐    
│x music           │    
├──────────────────┤    
█●██████████████████    
│                  │    
│  Rosalia?        │    
│                  │    
│                  │    
│    Yay    Nay    │    
└──────────────────┘    
│888888888888888888│    
└──────────────────┘    `,
			}, {func() {
				c.Resize(10, 6)
			}, `
┌────────┐              
│x musi  │              
├●███████┤              
│  Yay   │              
│  Nay   │              
└────────┘              
                        
                        
                        
                        
                        
                        `,
			}, {func() {
				c.Resize(24, 8)
			}, `
┌──────────────────────┐
│x music               │
├●█████████████████████┤
│                      │
│  Rosalia?            │
│                      │
│     Yay      Nay     │
└──────────────────────┘
                        
                        
                        
                        `,
			}, {func() {
				c.Resize(20, 12)
			}, `
┌──────────────────┐    
│x music           │    
├──────────────────┤    
█●██████████████████    
│                  │    
│  Rosalia?        │    
│                  │    
│                  │    
│    Yay    Nay    │    
└──────────────────┘    
│888888888888888888│    
└──────────────────┘    `,
			}, {func() {
				c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEsc})
			}, `
┌──────────────────┐    
│x music           │    
├──────────────────┤    
█●██████████████████    
│                  │    
│  Tokischa?       │    
│                  │    
│                  │    
│    Yay    Nay    │    
└──────────────────┘    
│888888888888888888│    
└──────────────────┘    `,
			}, {func() {
				c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
			}, `
┌──────────────────┐    
│x music           │    
├──────────────────┤    
█●██████████████████    
│                  │    
│  Robert Love     │    
│                  │    
│                  │    
│       YAS!       │    
└──────────────────┘    
│888888888888888888│    
└──────────────────┘    `,
			}, {func() {
				c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
			}, `
┌━━━━━━━───────────┐    
│x music           │    
├──────────────────┤    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
└──────────────────┘    `,
			},
		}

		comptest.TestComponent(t, c, w, tests)
	})

	t.Run("does not open a prompt twice", func(t *testing.T) {
		w := term.NewStringWriter(24, 12)

		cfg := browser.DefaultConfig()
		cfg.NoMaxSize = false
		c := browser.NewComponent(cfg)
		c.Resize(20, 12)
		uri, err := workspaceapi.ParseURI("file:///Music")
		require.NoError(t, err)

		h := NewTestHandler()
		h.Ch = '8'
		tab := c.NewTab(uri, 'x', "music", h, nil)
		require.NoError(t, c.Focus().SetContent(tab))

		tests := []comptest.TestCase{
			{
				nil, `
┌━━━━━━━───────────┐    
│x music           │    
├──────────────────┤    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
└──────────────────┘    `,
			}, {func() {
				c.Prompt(browserapi.PromptConfig{Message: "Twitch Streaming?", Options: []string{"Yes", "No"}},
					handler.NopPromptHandler())
				c.Prompt(browserapi.PromptConfig{Message: "Twitch Streaming?", Options: []string{"Yes", "No"}},
					handler.NopPromptHandler())
				c.Prompt(browserapi.PromptConfig{Message: "Twitch Streaming?", Options: []string{"Yes", "No"}},
					handler.NopPromptHandler())
			}, `
┌──────────────────┐    
│x music           │    
├──────────────────┤    
█●██████████████████    
│                  │    
│  Twitch          │    
│  Streaming?      │    
│                  │    
│                  │    
│    Yes    No     │    
└──────────────────┘    
└──────────────────┘    `,
			}, {func() {
				c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
			}, `
┌━━━━━━━───────────┐    
│x music           │    
├──────────────────┤    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
└──────────────────┘    `,
			}, {func() {
				c.Prompt(browserapi.PromptConfig{Message: "Twitch Streaming?", Options: []string{"Yes", "No"}}, handler.NopPromptHandler())
				c.Prompt(browserapi.PromptConfig{Message: "Twitch Streaming?", Options: []string{"Yes", "No"}}, handler.NopPromptHandler())
				c.Prompt(browserapi.PromptConfig{Message: "Twitch Streaming?", Options: []string{"Yes", "No"}}, handler.NopPromptHandler())
			}, `
┌──────────────────┐    
│x music           │    
├──────────────────┤    
█●██████████████████    
│                  │    
│  Twitch          │    
│  Streaming?      │    
│                  │    
│                  │    
│    Yes    No     │    
└──────────────────┘    
└──────────────────┘    `,
			}, {func() {
				c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
			}, `
┌━━━━━━━───────────┐    
│x music           │    
├──────────────────┤    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
│888888888888888888│    
└──────────────────┘    `,
			},
		}

		comptest.TestComponent(t, c, w, tests)
	})
}

func TestComponentSetFocus(t *testing.T) {
	cfg := browser.DefaultConfig()
	c := browser.NewComponent(cfg)
	c.Resize(20, 8)
	win0 := c.Focus()
	win1, _ := c.Split(browserapi.OrientationDefault, c.Focus(), nil)
	assert.Equal(t, win1, c.Focus())

	prev := c.SetFocus(win0)
	assert.Equal(t, win1, prev)
	assert.Equal(t, win0, c.Focus())

	win2, _ := c.Split(browserapi.OrientationDefault, c.Focus(), nil)
	assert.Equal(t, win2, c.Focus())
	prev = c.SetFocus(win1)
	assert.Equal(t, win2, prev)
	assert.Equal(t, win1, c.Focus())
}

func TestComponentKeepsFrameImagesAtFocusedCorners(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frame.png")
	require.NoError(t, os.WriteFile(path, imageuritest.StatusBarLeftPNG, 0o600))
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	graphics := component.FrameCharSetGraphics{
		TopLeft: uri, TopRight: uri, BottomLeft: uri, BottomRight: uri,
		HorizontalTop: uri, HorizontalBottom: uri,
		VerticalLeft: uri, VerticalRight: uri,
	}

	for _, tcase := range []struct {
		name      string
		focusLeft bool
		tabOffset int
	}{
		{"left window focused", true, 0},
		{"right window focused", false, 0},
		{"tab bar offset", true, 4},
	} {
		t.Run(tcase.name, func(t *testing.T) {
			cfg := browser.DefaultConfig()
			cfg.FrameUnion = false
			cfg.TabBarOffset = tcase.tabOffset
			cfg.WindowManagerConfig.FrameCharSet.Graphics = graphics
			cfg.WindowManagerConfig.FocusFrameCharSet.Graphics = graphics
			cfg.WindowManagerConfig.FrameGraphicsImages = imageuri.NewCache(storagestub.NewInMemoryService())
			loaded := make(frameImageInterrupter, 1)
			cfg.Interrupter = loaded
			c := browser.NewComponent(cfg)
			defer func() { assert.NoError(t, c.Close()) }()
			c.Resize(30, 10)
			left := c.Focus()
			_, ok := c.Split(browserapi.OrientationRight, left, NewTestHandler())
			require.True(t, ok)
			if tcase.focusLeft {
				c.SetFocus(left)
			}

			c.Draw(newFrameImageScreen(30, 10))
			select {
			case <-loaded:
			case <-time.After(5 * time.Second):
				require.FailNow(t, "frame image did not load")
			}
			screen := newFrameImageScreen(30, 10)
			c.Draw(screen)

			assert.Empty(t, screen.covered, "cells drawn over frame images")
			pos := c.WindowManagerPosition()
			width, height := c.WindowManagerSize()
			x := pos.X + width - 1
			if tcase.focusLeft {
				x = pos.X
			}
			for _, corner := range []term.Coordinates{
				{X: x, Y: pos.Y}, {X: x, Y: pos.Y + height - 1},
			} {
				assert.True(t, screen.images[corner], "no frame image at %v", corner)
			}
		})
	}
}

// frameImageScreen records where images are drawn, and the cells written
// over them afterwards, which hide them.
type frameImageScreen struct {
	*term.StringWriter
	images  map[term.Coordinates]bool
	covered []term.Coordinates
}

func newFrameImageScreen(width, height int) *frameImageScreen {
	return &frameImageScreen{
		StringWriter: term.NewStringWriter(width, height),
		images:       make(map[term.Coordinates]bool),
	}
}

func (s *frameImageScreen) DrawImage(img term.Image) bool {
	s.images[img.Pos] = true
	return true
}

func (s *frameImageScreen) SetCell(pos term.Coordinates, c term.Cell) {
	if s.images[pos] {
		delete(s.images, pos)
		s.covered = append(s.covered, pos)
	}
	s.StringWriter.SetCell(pos, c)
}

type frameImageInterrupter chan struct{}

func (i frameImageInterrupter) Interrupt(context.Context) error {
	select {
	case i <- struct{}{}:
	default:
	}
	return nil
}

func TestComponentOnTabsClick(t *testing.T) {
	cfg := browser.DefaultConfig()
	var called int
	cfg.OnTabsClick = func(i int) bool {
		called++
		return true
	}
	c := browser.NewComponent(cfg)
	c.Resize(20, 8)

	require.Equal(t, 0, called)

	_, handled := c.Handle(term.Event{Type: term.EventMouse, Key: term.MouseLeft})
	assert.True(t, handled)
	assert.Equal(t, 1, called)
}

func TestComponentOnTabIconClick(t *testing.T) {
	const width, height = 30, 8
	type fixture struct {
		c       *browser.Component
		tabs    []*browser.Tab
		clicked []*browser.Tab
	}
	// setup opens tabs A, B and C, whose windows fill with 1, 2 and 3,
	// and shows A. onIconClick is installed as OnTabIconClick unless nil.
	setup := func(
		t *testing.T, cfg browser.Config, onIconClick func(*fixture, *browser.Tab),
	) *fixture {
		f := &fixture{}
		if onIconClick != nil {
			cfg.OnTabIconClick = func(tab *browser.Tab) {
				f.clicked = append(f.clicked, tab)
				onIconClick(f, tab)
			}
		}
		f.c = browser.NewComponent(cfg)
		f.c.Resize(width, height)
		for i, name := range []string{"one", "two", "three"} {
			uri, err := workspaceapi.ParseURI("file:///" + name)
			require.NoError(t, err)
			h := NewTestHandler()
			h.Ch = '1' + rune(i)
			f.tabs = append(f.tabs, f.c.NewTab(uri, 'A'+rune(i), name, h, nil))
		}
		require.NoError(t, f.c.Focus().SetContent(f.tabs[0]))
		return f
	}
	remove := func(f *fixture, tab *browser.Tab) { f.c.RemoveTab(tab) }
	record := func(*fixture, *browser.Tab) {}
	draw := func(c *browser.Component) *term.StringWriter {
		w := term.NewStringWriter(width, height)
		c.Draw(w)
		require.NoError(t, w.Flush())
		return w
	}
	// iconOf finds where the icon is drawn, like a user would.
	iconOf := func(t *testing.T, c *browser.Component, icon rune) term.Coordinates {
		t.Helper()
		var found []term.Coordinates
		for i, cell := range draw(c).Cells() {
			if cell.Ch == icon {
				found = append(found, term.Coordinates{X: i % width, Y: i / width})
			}
		}
		require.Len(t, found, 1, "icon %q", icon)
		return found[0]
	}
	mouse := func(c *browser.Component, key term.Key, pos term.Coordinates) {
		c.Handle(term.Event{Type: term.EventMouse, Key: key, MouseX: pos.X, MouseY: pos.Y})
		draw(c)
	}
	click := func(c *browser.Component, pos term.Coordinates) {
		mouse(c, term.MouseLeft, pos)
		mouse(c, term.MouseRelease, pos)
	}
	name := func(icon term.Coordinates) term.Coordinates {
		return term.Coordinates{X: icon.X + 2, Y: icon.Y}
	}
	window := term.Coordinates{X: 5, Y: 4}

	t.Run("closes a tab no window shows", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), remove)
		click(f.c, iconOf(t, f.c, 'B'))

		assert.Equal(t, []*browser.Tab{f.tabs[1]}, f.clicked)
		assert.Equal(t, []*browser.Tab{f.tabs[0], f.tabs[2]}, f.c.Tabs())
		assert.Equal(t, `┌━━━━━───────────────────────┐
│A one  C three              │
├────────────────────────────┤
│1111111111111111111111111111│
│1111111111111111111111111111│
│1111111111111111111111111111│
│1111111111111111111111111111│
└────────────────────────────┘`, draw(f.c).String())
	})

	t.Run("closes the tab the focused window shows", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), remove)
		click(f.c, iconOf(t, f.c, 'A'))

		assert.Equal(t, []*browser.Tab{f.tabs[0]}, f.clicked)
		assert.Equal(t, `┌━━━━━───────────────────────┐
│B two  C three              │
├────────────────────────────┤
│2222222222222222222222222222│
│2222222222222222222222222222│
│2222222222222222222222222222│
│2222222222222222222222222222│
└────────────────────────────┘`, draw(f.c).String())
	})

	t.Run("closes the tab an unfocused window shows", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), remove)
		focus := f.c.Focus()
		right, ok := f.c.Split(browserapi.OrientationRight, focus, f.tabs[1])
		require.True(t, ok)
		f.c.SetFocus(focus)

		click(f.c, iconOf(t, f.c, 'B'))

		assert.Equal(t, []*browser.Tab{f.tabs[1]}, f.clicked)
		assert.Equal(t, []*browser.Tab{f.tabs[0], f.tabs[2]}, f.c.Tabs())
		assert.Equal(t, focus, f.c.Focus())
		assertWindowContent(t, right, f.tabs[2])
	})

	t.Run("neither shows nor focuses the tab", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), record)
		focus := f.c.Focus()
		_, ok := f.c.Split(browserapi.OrientationRight, focus, f.tabs[1])
		require.True(t, ok)
		f.c.SetFocus(focus)

		click(f.c, iconOf(t, f.c, 'B'))
		assert.Equal(t, []*browser.Tab{f.tabs[1]}, f.clicked)
		assert.Equal(t, focus, f.c.Focus())
		click(f.c, iconOf(t, f.c, 'C'))
		assert.Equal(t, []*browser.Tab{f.tabs[1], f.tabs[2]}, f.clicked)
		assertWindowContent(t, focus, f.tabs[0])
		assertFreeTab(t, f.tabs[2], true)
	})

	t.Run("drag along the bar neither closes nor shows the tab", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), remove)
		icon := iconOf(t, f.c, 'B')
		mouse(f.c, term.MouseLeft, icon)
		mouse(f.c, term.MouseLeft, name(icon))
		mouse(f.c, term.MouseRelease, name(icon))

		assert.Empty(t, f.clicked)
		assert.Len(t, f.c.Tabs(), 3)
		assertWindowContent(t, f.c.Focus(), f.tabs[0])
	})

	t.Run("drag into a window does not close", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), remove)
		icon := iconOf(t, f.c, 'B')
		mouse(f.c, term.MouseLeft, icon)
		mouse(f.c, term.MouseLeft, window)
		mouse(f.c, term.MouseRelease, window)

		assert.Empty(t, f.clicked)
		assert.Len(t, f.c.Tabs(), 3)
		assertWindowContent(t, f.c.Focus(), f.tabs[0])
	})

	// The tab bar never sees the release of a drag that ends in a window.
	t.Run("click after a drag into a window", func(t *testing.T) {
		for _, hover := range []bool{false, true} {
			f := setup(t, browser.DefaultConfig(), remove)
			icon := iconOf(t, f.c, 'B')
			mouse(f.c, term.MouseLeft, icon)
			mouse(f.c, term.MouseLeft, window)
			mouse(f.c, term.MouseRelease, window)
			if hover {
				mouse(f.c, 0, icon)
			}
			click(f.c, icon)

			assert.Equal(t, []*browser.Tab{f.tabs[1]}, f.clicked, "hover: %v", hover)
		}
	})

	t.Run("drag from a window onto the icon does not close", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), remove)
		icon := iconOf(t, f.c, 'B')
		mouse(f.c, term.MouseLeft, window)
		mouse(f.c, term.MouseLeft, icon)
		mouse(f.c, term.MouseRelease, icon)

		assert.Empty(t, f.clicked)
		assert.Len(t, f.c.Tabs(), 3)
	})

	t.Run("tab bar offset", func(t *testing.T) {
		cfg := browser.DefaultConfig()
		cfg.TabBarOffset = 4
		f := setup(t, cfg, remove)
		icon := iconOf(t, f.c, 'C')
		require.GreaterOrEqual(t, icon.X, cfg.TabBarOffset)
		click(f.c, icon)

		assert.Equal(t, []*browser.Tab{f.tabs[2]}, f.clicked)
		assert.Equal(t, []*browser.Tab{f.tabs[0], f.tabs[1]}, f.c.Tabs())
	})

	t.Run("without frame", func(t *testing.T) {
		cfg := browser.DefaultConfig()
		cfg.Frame = false
		f := setup(t, cfg, remove)
		click(f.c, iconOf(t, f.c, 'C'))

		assert.Equal(t, []*browser.Tab{f.tabs[2]}, f.clicked)
		assert.Equal(t, []*browser.Tab{f.tabs[0], f.tabs[1]}, f.c.Tabs())
	})

	t.Run("clicks on the name still show the tab", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), remove)
		click(f.c, name(iconOf(t, f.c, 'B')))

		assert.Empty(t, f.clicked)
		assertWindowContent(t, f.c.Focus(), f.tabs[1])
	})

	t.Run("without OnTabIconClick the icon shows the tab", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), nil)
		click(f.c, iconOf(t, f.c, 'B'))

		assert.Len(t, f.c.Tabs(), 3)
		assertWindowContent(t, f.c.Focus(), f.tabs[1])
	})

	t.Run("the pointer is a finger over the tabs", func(t *testing.T) {
		f := setup(t, browser.DefaultConfig(), remove)
		hover := func(pos term.Coordinates) (term.PointerShape, bool) {
			p := new(term.Pointer)
			f.c.Handle(term.Event{
				Type: term.EventMouse, MouseX: pos.X, MouseY: pos.Y,
				Context: term.ContextWithPointer(context.Background(), p),
			})
			return p.Shape()
		}
		icon := iconOf(t, f.c, 'B')

		shape, _ := hover(icon)
		assert.Equal(t, term.PointerLink, shape)
		shape, _ = hover(name(icon))
		assert.Equal(t, term.PointerLink, shape, "over the name")
		_, set := hover(term.Coordinates{X: width - 3, Y: icon.Y})
		assert.False(t, set, "past the tabs")
	})
}

func TestComponentPromptPointerShape(t *testing.T) {
	const width, height = 60, 20
	c := browser.NewComponent(browser.DefaultConfig())
	c.Resize(width, height)
	c.Prompt(browserapi.PromptConfig{Message: "Proceed?", Options: []string{"Yes", "No"}}, handler.NopPromptHandler())
	w := term.NewStringWriter(width, height)
	c.Draw(w)
	require.NoError(t, w.Flush())
	at := func(ch rune) term.Coordinates {
		t.Helper()
		for i, cell := range w.Cells() {
			if cell.Ch == ch {
				return term.Coordinates{X: i % width, Y: i / width}
			}
		}
		require.Failf(t, "not drawn", "%q in:\n%s", ch, w.String())
		return term.Coordinates{}
	}
	hover := func(pos term.Coordinates) term.PointerShape {
		p := new(term.Pointer)
		c.Handle(term.Event{
			Type: term.EventMouse, MouseX: pos.X, MouseY: pos.Y,
			Context: term.ContextWithPointer(context.Background(), p),
		})
		shape, _ := p.Shape()
		return shape
	}

	assert.Equal(t, term.PointerLink, hover(at('Y')), "over a button")
	assert.Equal(t, term.PointerDefault, hover(at('P')), "over the message")
}

func TestComponentPrompting(t *testing.T) {
	tests := []struct {
		name  string
		close term.Event
	}{
		{name: "answered", close: term.Event{Type: term.EventKey, Key: term.KeyEnter}},
		{name: "dismissed", close: term.Event{Type: term.EventKey, Key: term.KeyEsc}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := browser.NewComponent(browser.DefaultConfig())
			c.Resize(60, 20)
			require.False(t, c.Prompting())

			c.Prompt(browserapi.PromptConfig{Message: "Proceed?", Options: []string{"Yes", "No"}},
				handler.NopPromptHandler())
			require.True(t, c.Prompting(), "an open prompt waits for an answer")

			c.Handle(tt.close)
			assert.False(t, c.Prompting())
		})
	}
}

func TestComponentPromptHoverMovesHighlight(t *testing.T) {
	const width, height = 60, 20
	style := browser.DefaultConfig().PromptConfig
	c := browser.NewComponent(browser.DefaultConfig())
	c.Resize(width, height)
	selected := -1
	c.Prompt(browserapi.PromptConfig{Message: "Proceed?", Options: []string{"Yes", "No"}}, handler.FuncPromptHandler(
		func(i int, _ string) { selected = i }, func() error { return nil }))
	draw := func() *term.StringWriter {
		w := term.NewStringWriter(width, height)
		c.Draw(w)
		require.NoError(t, w.Flush())
		return w
	}
	cellOf := func(w *term.StringWriter, ch rune) (term.Coordinates, term.Attributes) {
		t.Helper()
		for i, cell := range w.Cells() {
			if cell.Ch == ch {
				return term.Coordinates{X: i % width, Y: i / width}, cell.Attributes()
			}
		}
		require.Failf(t, "not drawn", "%q in:\n%s", ch, w.String())
		return term.Coordinates{}, term.Attributes{}
	}
	noPos, _ := cellOf(draw(), 'N')

	c.Handle(term.Event{Type: term.EventMouse, MouseX: noPos.X, MouseY: noPos.Y})
	w := draw()
	_, yes := cellOf(w, 'Y')
	_, no := cellOf(w, 'N')
	assert.Equal(t, style.TextAttr, yes, "the highlight leaves the keyboard's choice")
	assert.Equal(t, style.HighlightAttr, no, "the highlight follows the pointer")

	c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
	assert.Equal(t, 1, selected, "enter selects the hovered option")
}

func TestComponentOpenPreviewPrompt(t *testing.T) {
	c := browser.NewComponent(browser.DefaultConfig())
	c.Resize(80, 30)
	var focused []int
	selected := -1
	cfg := browserapi.PromptConfig{Message: "Pick one", Options: []string{"Aaa", "Bbb", "Ccc"}}
	_, opened, err := c.OpenPreviewPrompt(cfg, func(i int) { focused = append(focused, i) },
		handler.FuncPromptHandler(func(i int, _ string) { selected = i }, func() error { return nil }))
	require.NoError(t, err)
	require.True(t, opened)
	assert.True(t, c.Prompting())
	assert.Equal(t, []int{0}, focused, "opening reports the first option")

	_, opened, err = c.OpenPreviewPrompt(cfg, func(int) { t.Error("a deduplicated prompt reports nothing") },
		handler.NopPromptHandler())
	require.NoError(t, err)
	assert.False(t, opened, "the same message is open already")
	_, opened, err = c.OpenPrompt(cfg, handler.NopPromptHandler())
	require.NoError(t, err)
	assert.False(t, opened, "a prompt deduplicates against a preview prompt")

	c.Handle(term.Event{Type: term.EventKey, Key: term.KeyArrowRight})
	c.Handle(term.Event{Type: term.EventKey, Key: term.KeyArrowRight})
	c.Handle(term.Event{Type: term.EventKey, Key: term.KeyEnter})
	assert.Equal(t, []int{0, 1, 2}, focused)
	assert.Equal(t, 2, selected)
	assert.False(t, c.Prompting())

	_, _, err = c.OpenPreviewPrompt(browserapi.PromptConfig{Message: "Pick one"}, func(int) {},
		handler.NopPromptHandler())
	assert.Error(t, err, "a prompt needs an option")
}

func TestComponentPromptLinkClick(t *testing.T) {
	const width, height = 60, 20
	const link = "https://example.com/advisory"
	for _, tcase := range []struct {
		name   string
		at     string
		shape  term.PointerShape
		opened []string
	}{
		{"a click on a link opens it", "advisory", term.PointerLink, []string{link}},
		{"a click on plain text opens nothing", "See", term.PointerDefault, nil},
	} {
		t.Run(tcase.name, func(t *testing.T) {
			var opened []string
			cfg := browser.DefaultConfig()
			cfg.PromptConfig.OnLinkClick = func(u *url.URL) bool {
				opened = append(opened, u.String())
				return true
			}
			c := browser.NewComponent(cfg)
			c.Resize(width, height)
			selected := -1
			c.Prompt(browserapi.PromptConfig{
				Message: "See the [advisory](" + link + ") first.", Options: []string{"Yes", "No"},
			}, handler.FuncPromptHandler(func(i int, _ string) { selected = i }, func() error { return nil }))

			w := term.NewStringWriter(width, height)
			c.Draw(w)
			require.NoError(t, w.Flush())
			row, col, found := 0, 0, false
			for y, line := range strings.Split(w.String(), "\n") {
				if x := strings.Index(line, tcase.at); x >= 0 {
					row, col, found = y, len([]rune(line[:x])), true
					break
				}
			}
			require.True(t, found, "%q not drawn in:\n%s", tcase.at, w.String())
			mouse := func(key term.Key) term.PointerShape {
				p := new(term.Pointer)
				c.Handle(term.Event{
					Type: term.EventMouse, Key: key, MouseX: col, MouseY: row,
					Context: term.ContextWithPointer(context.Background(), p),
				})
				shape, _ := p.Shape()
				return shape
			}

			assert.Equal(t, tcase.shape, mouse(0))
			mouse(term.MouseLeft)
			mouse(term.MouseRelease)
			assert.Equal(t, tcase.opened, opened)
			assert.Equal(t, -1, selected, "no option is selected")
			assert.Equal(t, 1, c.FloatingWindows(), "the prompt stays open")
		})
	}

	t.Run("a click on a link after a press released on an option opens it", func(t *testing.T) {
		var opened []string
		cfg := browser.DefaultConfig()
		cfg.PromptConfig.OnLinkClick = func(u *url.URL) bool {
			opened = append(opened, u.String())
			return true
		}
		c := browser.NewComponent(cfg)
		c.Resize(width, height)
		c.Prompt(browserapi.PromptConfig{
			Message: "See the [advisory](" + link + ") first.", Options: []string{"Yes", "No"},
		}, handler.NopPromptHandler())
		w := term.NewStringWriter(width, height)
		c.Draw(w)
		require.NoError(t, w.Flush())
		at := func(s string) (pos term.Coordinates) {
			t.Helper()
			for y, line := range strings.Split(w.String(), "\n") {
				if x := strings.Index(line, s); x >= 0 {
					return term.Coordinates{X: len([]rune(line[:x])), Y: y}
				}
			}
			require.Failf(t, "not drawn", "%q in:\n%s", s, w.String())
			return
		}
		advisory, yes := at("advisory"), at("Yes")
		mouse := func(key term.Key, pos term.Coordinates) {
			c.Handle(term.Event{Type: term.EventMouse, Key: key, MouseX: pos.X, MouseY: pos.Y})
		}

		mouse(term.MouseLeft, advisory)
		mouse(term.MouseRelease, yes)
		mouse(term.MouseLeft, advisory)
		mouse(term.MouseRelease, advisory)
		assert.Equal(t, []string{link, link}, opened)
		assert.Equal(t, 1, c.FloatingWindows(), "the prompt stays open")
	})
}

func TestComponentPromptMarkdownMessageTakesTheMouseAnywhere(t *testing.T) {
	message := strings.Join([]string{
		"# A header with a [link](https://example.com/h)",
		"A paragraph with a [link](https://example.com/p), **bold** and 日本語 text that wraps.",
		"- an item with a [link](https://example.com/l)\n  - a nested item",
		"> a quote with a [link](https://example.com/q)",
		"| a | [b](https://example.com/t) |\n|---|---|\n| 日本 | d |",
		"```go\nfunc main() {}\n```",
		"---",
	}, "\n\n")
	// Each pass sends its events to every cell and to a cell beyond
	// each edge, in turn; the drag presses on every cell without a
	// release until the next pass.
	passes := [][]term.Key{
		{0},
		{term.MouseLeft, term.MouseRelease},
		{term.MouseLeft},
		{term.MouseRelease},
		{term.MouseRight, term.MouseRelease},
		{term.MouseMiddle, term.MouseRelease},
		{term.MouseWheelDown},
		{term.MouseWheelUp},
	}
	for _, size := range []struct {
		name          string
		width, height int
		// clicks is whether the clicks pass lands on a link.
		clicks bool
	}{
		{"a message with room to spare", 100, 50, true},
		{"a scrolled message", 100, 14, true},
		{"a prompt narrower than the message's padding", 3, 14, false},
		{"a prompt a row tall", 100, 1, false},
	} {
		t.Run(size.name, func(t *testing.T) {
			cfg := browser.DefaultConfig()
			clicks := 0
			cfg.PromptConfig.OnLinkClick = func(*url.URL) bool { clicks++; return true }
			c := browser.NewComponent(cfg)
			c.Resize(size.width, size.height)
			open := func() {
				if c.FloatingWindows() == 0 {
					c.Prompt(browserapi.PromptConfig{
						Message: message, Options: []string{"Yes", "No"},
					}, handler.NopPromptHandler())
				}
			}

			require.NotPanics(t, func() {
				for _, keys := range passes {
					for y := -1; y <= size.height; y++ {
						for x := -1; x <= size.width; x++ {
							for _, key := range keys {
								open()
								c.Handle(term.Event{Type: term.EventMouse, Key: key, MouseX: x, MouseY: y})
							}
						}
					}
					c.Draw(term.NewStringWriter(size.width, size.height))
				}
			})
			assert.Equal(t, size.clicks, clicks > 0, "%d clicks on links", clicks)
		})
	}
}

func TestComponentPromptClickedAttr(t *testing.T) {
	const width, height = 60, 20
	cfg := browser.DefaultConfig()
	cfg.PromptConfig.ClickedAttr = term.Attributes{Fg: term.ColorWhite, Bg: term.ColorPurple}
	c := browser.NewComponent(cfg)
	c.Resize(width, height)
	selected := -1
	c.Prompt(browserapi.PromptConfig{Message: "Proceed?", Options: []string{"Yes", "No"}}, handler.FuncPromptHandler(
		func(i int, _ string) { selected = i }, func() error { return nil }))
	noCell := func() (term.Coordinates, term.Attributes) {
		t.Helper()
		w := term.NewStringWriter(width, height)
		c.Draw(w)
		require.NoError(t, w.Flush())
		for i, cell := range w.Cells() {
			if cell.Ch == 'N' {
				return term.Coordinates{X: i % width, Y: i / width}, cell.Attributes()
			}
		}
		require.Failf(t, "not drawn", "No in:\n%s", w.String())
		return term.Coordinates{}, term.Attributes{}
	}
	pos, _ := noCell()
	mouse := func(key term.Key) {
		c.Handle(term.Event{Type: term.EventMouse, Key: key, MouseX: pos.X, MouseY: pos.Y})
	}

	mouse(term.MouseLeft)
	_, no := noCell()
	assert.Equal(t, cfg.PromptConfig.ClickedAttr, no, "a pressed button looks clicked")
	assert.Equal(t, -1, selected, "the press alone selects nothing")

	mouse(term.MouseRelease)
	assert.Equal(t, 1, selected, "the release selects the button")
}

func TestComponentPromptButtonImages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "button.png")
	require.NoError(t, os.WriteFile(path, imageuritest.StatusBarLeftPNG, 0o600))
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	images := browser.PromptImages{
		Idle:   browser.PromptButtonImage{Left: uri, Middle: uri, Right: uri},
		Outset: component.ButtonOutset{Top: 1, Bottom: 1, Sides: 1},
	}
	const width, height = 80, 24

	for _, tcase := range []struct {
		name    string
		images  browser.PromptImages
		storage bool
		drawn   bool
	}{
		{"no images", browser.PromptImages{}, true, false},
		{"no image cache", images, false, false},
		{"images", images, true, true},
	} {
		t.Run(tcase.name, func(t *testing.T) {
			cfg := browser.DefaultConfig()
			cfg.PromptConfig.Images = tcase.images
			loaded := make(frameImageInterrupter, 1)
			cfg.Interrupter = loaded
			if tcase.storage {
				cfg.WindowManagerConfig.FrameGraphicsImages = imageuri.NewCache(storagestub.NewInMemoryService())
			}
			c := browser.NewComponent(cfg)
			defer func() { assert.NoError(t, c.Close()) }()
			c.Resize(width, height)

			imgs := c.ButtonImages()
			if tcase.drawn {
				require.NotNil(t, imgs)
				assert.Equal(t, images.Outset, imgs.Outset)
				assert.Same(t, imgs.Idle.Left, imgs.Idle.Middle, "one image per URI")
				assert.True(t, imgs.Hover.Empty(), "a state without URIs has no images")
			} else {
				assert.Nil(t, imgs)
			}

			c.Prompt(browserapi.PromptConfig{
				Message: "Proceed?", Options: []string{"Yes", "No"},
			}, handler.NopPromptHandler())
			c.Draw(newButtonImageScreen(width, height))
			if tcase.drawn {
				select {
				case <-loaded:
				case <-time.After(5 * time.Second):
					require.FailNow(t, "button image did not load")
				}
			}
			screen := newButtonImageScreen(width, height)
			c.Draw(screen)
			require.NoError(t, screen.Flush())

			var yes term.Coordinates
			var label term.Attributes
			for i, cell := range screen.Cells() {
				if cell.Ch == 'Y' {
					yes, label = term.Coordinates{X: i % width, Y: i / width}, cell.Attributes()
					break
				}
			}
			if !tcase.drawn {
				assert.Empty(t, screen.images)
				assert.Equal(t, cfg.PromptConfig.HighlightAttr, label)
				return
			}
			require.NotEmpty(t, screen.images)
			top, bottom := height, 0
			covered := false
			for _, img := range screen.images {
				assert.Equal(t, term.ImageLayerBelowText, img.Layer)
				top, bottom = min(top, img.Pos.Y), max(bottom, img.Pos.Y+img.Height)
				covered = covered || (yes.X >= img.Pos.X && yes.X < img.Pos.X+img.Width &&
					yes.Y >= img.Pos.Y && yes.Y < img.Pos.Y+img.Height)
			}
			assert.True(t, covered, "no image under the label")
			assert.Equal(t, yes.Y-1, top, "the images reach the top outset")
			assert.Equal(t, yes.Y+2, bottom, "the images reach the bottom outset")
			assert.Equal(t, term.Attributes{
				Fg: cfg.PromptConfig.HighlightAttr.Fg,
				Bg: cfg.PromptConfig.BackgroundAttr.Bg,
			}, label, "the label keeps its color over the prompt's background")
		})
	}
}

// buttonImageScreen records the images drawn on it.
type buttonImageScreen struct {
	*term.StringWriter
	images []term.Image
}

func newButtonImageScreen(width, height int) *buttonImageScreen {
	return &buttonImageScreen{StringWriter: term.NewStringWriter(width, height)}
}

func (s *buttonImageScreen) DrawImage(img term.Image) bool {
	s.images = append(s.images, img)
	return true
}

func TestComponentPromptMaxWidth(t *testing.T) {
	// one line of 23*8+1 = 185 cells
	message := strings.Repeat("a rather long question ", 8) + "?"
	for _, tcase := range []struct {
		name               string
		bound              int
		minWidth, maxWidth int
	}{
		{name: "host proportions", bound: 0, minWidth: 31, maxWidth: 184},
		{name: "widest line", bound: 300, minWidth: 185, maxWidth: 200},
		{name: "wraps at the bound", bound: 30, minWidth: 1, maxWidth: 30},
	} {
		t.Run(tcase.name, func(t *testing.T) {
			cfg := browser.DefaultConfig()
			cfg.PromptConfig.MinWidth = 0
			c := browser.NewComponent(cfg)
			c.Resize(300, 60)
			win := c.Prompt(browserapi.PromptConfig{
				Message: message, Options: []string{"Yes", "No"}, MaxWidth: tcase.bound,
			}, handler.NopPromptHandler())
			content, err := win.Content()
			require.NoError(t, err)
			width, _ := content.(component.Floating).Dimensions()
			assert.GreaterOrEqual(t, width, tcase.minWidth)
			assert.LessOrEqual(t, width, tcase.maxWidth)
		})
	}
}

func TestComponentPromptFields(t *testing.T) {
	login := browserapi.PromptConfig{
		Message: "Log in to *db*", Options: []string{"OK", "Cancel"},
		Fields: []browserapi.Field{
			{Question: "User", Answer: "me"},
			{Question: "Password", Secret: true, Mandatory: true, Placeholder: "8+ characters"},
		},
	}
	withBindings := login
	withBindings.Bindings = []term.KeyComb{{Ch: 'o'}, {Ch: 'c'}}
	noFields := browserapi.PromptConfig{Message: "Log in to *db*", Options: []string{"OK", "Cancel"}}
	rename := browserapi.PromptConfig{
		Message: "Rename old to:", Options: []string{"Rename"},
		Fields: []browserapi.Field{{Answer: "old", Placeholder: "New name", Mandatory: true}},
	}

	// The writer draws the cells with a foreground color as ▓. Of the
	// default config, those are the cells of the focused windows'
	// frames, in the red FocusFrameAttr of the window manager, so the
	// frame of the field in focus is drawn as ▓ while the others are
	// not; and the highlighted option, and the gray placeholder.
	const (
		hidden      = '▓'
		blank       = "                                                "
		placeholder = "▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓"
		options     = "              ▓▓              Cancel            "
		browserTop  = "┌──────────────────────────────────────────────────────────┐\n" +
			"│                                                          │\n" +
			"├──────────────────────────────────────────────────────────┤\n" +
			"│                                                          │\n"
		browserBottom = "│                                                          │\n" +
			"│                                                          │\n" +
			"└──────────────────────────────────────────────────────────┘"
		promptEdge = "│    ▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓    │\n"
	)
	message := fmt.Sprintf("  %-46s", "Log in to db")
	// field is the rows of the field asking question, whose input reads
	// input inside its frame.
	field := func(question string, focused bool, input string) []string {
		top, middle, bottom := "┌──────────────────────────────┐", "│%-30s│", "└──────────────────────────────┘"
		if focused {
			edge := strings.Repeat("▓", 32)
			top, middle, bottom = edge, "▓%-30s▓", edge
		}
		return []string{
			"              " + top + "  ",
			fmt.Sprintf("  %-12s"+middle+"  ", question, input),
			"              " + bottom + "  ",
		}
	}
	// loginScreen is the login prompt with the field at index focus in
	// focus, or none on the row of options, and the inputs reading user
	// and password.
	loginScreen := func(focus int, user, password string) string {
		rows := []string{blank, message, blank, blank}
		rows = append(rows, field("User", focus == 0, user)...)
		rows = append(rows, blank)
		rows = append(rows, field("Password *", focus == 1, password)...)
		rows = append(rows, blank, options)
		screen := browserTop + promptEdge
		for _, row := range rows {
			screen += "│    ▓" + row + "▓    │\n"
		}
		return screen + promptEdge + browserBottom
	}
	// Without fields the prompt only asks to be as wide as its message.
	noFieldsScreen := browserTop +
		strings.Repeat("│                                                          │\n", 4) +
		"│                   ▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓                   │\n" +
		"│                   ▓                  ▓                   │\n" +
		"│                   ▓  Log in to db    ▓                   │\n" +
		"│                   ▓                  ▓                   │\n" +
		"│                   ▓                  ▓                   │\n" +
		"│                   ▓    ▓▓    Cancel  ▓                   │\n" +
		"│                   ▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓                   │\n" +
		strings.Repeat("│                                                          │\n", 4) +
		browserBottom
	closed := browserTop +
		strings.Repeat("│                                                          │\n", 15) +
		browserBottom
	// renameScreen is the rename prompt centered on the screen, as wide
	// as its input reading input asks it to be.
	renameScreen := func(input string) string {
		n := len([]rune(input))
		width := n + 6
		pad := func(s string) string { return s + strings.Repeat(" ", width-len([]rune(s))) }
		box := "  " + strings.Repeat("▓", n+2) + "  "
		rows := []string{
			pad(""), pad("  Rename old to:"), pad(""), pad(""),
			box, "  ▓" + input + "▓  ", box,
			pad(""), pad(strings.Repeat(" ", (width-6)/2) + "▓▓▓▓▓▓"),
		}
		left := (58 - width - 2) / 2
		line := func(s string) string {
			return "│" + strings.Repeat(" ", left) + s + strings.Repeat(" ", 58-width-2-left) + "│\n"
		}
		edge := line(strings.Repeat("▓", width+2))
		screen := browserTop + strings.Repeat("│                                                          │\n", 2) + edge
		for _, row := range rows {
			screen += line("▓" + row + "▓")
		}
		return screen + edge + strings.Repeat("│                                                          │\n", 2) + browserBottom
	}
	once := func(input, want string) []handlertest.SequenceTestCase {
		return []handlertest.SequenceTestCase{{InputSequence: input, Expected: want}}
	}

	tests := []struct {
		name string
		cfg  browserapi.PromptConfig
		// style changes the default config of the browser.
		style     func(*browser.Config)
		select_   bool
		steps     []handlertest.SequenceTestCase
		wantCalls []string
		wantNotes []string
		wantOpen  bool
	}{
		{
			name: "tab moves the focus frame through the fields and the options",
			cfg:  login,
			steps: []handlertest.SequenceTestCase{
				{Expected: loginScreen(0, "me▐", placeholder)},
				{InputSequence: "<tab>", Expected: loginScreen(1, "me", placeholder)},
				{InputSequence: "hunter2", Expected: loginScreen(1, "me", "*******▐")},
				{InputSequence: "<tab>", Expected: loginScreen(-1, "me", "*******")},
				{InputSequence: "<tab>", Expected: loginScreen(0, "me▐", "*******")},
				{InputSequence: "<s-tab>", Expected: loginScreen(-1, "me", "*******")},
				{InputSequence: "<s-tab>", Expected: loginScreen(1, "me", "*******▐")},
			},
			wantOpen: true,
		},
		{
			name: "the placeholder is styled with PlaceholderAttr",
			cfg:  login,
			style: func(cfg *browser.Config) {
				cfg.PromptConfig.PlaceholderAttr = term.Attributes{Attrs: term.AttrItalic}
			},
			steps:    once("<tab>", loginScreen(1, "me", "▐+ characters")),
			wantOpen: true,
		},
		{
			name: "the field frames are those of the window manager",
			cfg:  login,
			style: func(cfg *browser.Config) {
				cfg.WindowManagerConfig.FrameCharSet = component.FrameCharSet{
					TopLeft: '╭', TopRight: '╮', BottomLeft: '╰', BottomRight: '╯',
					HorizontalTop: '─', HorizontalBottom: '─', VerticalLeft: '│', VerticalRight: '│',
				}
				cfg.WindowManagerConfig.FocusFrameCharSet = component.FrameCharSetHighlight()
				cfg.WindowManagerConfig.FocusFrameAttr = term.Attributes{Attrs: term.AttrBold}
			},
			steps: once("", "╭──────────────────────────────────────────────────────────╮\n"+
				"│                                                          │\n"+
				"├──────────────────────────────────────────────────────────┤\n"+
				"│                                                          │\n"+
				"│    █▓████████████████████████████████████████████████    │\n"+
				"│    ┃                                                ┃    │\n"+
				"│    ┃  Log in to db                                  ┃    │\n"+
				"│    ┃                                                ┃    │\n"+
				"│    ┃                                                ┃    │\n"+
				"│    ┃              ┏━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓  ┃    │\n"+
				"│    ┃  User        ┃me▐                           ┃  ┃    │\n"+
				"│    ┃              ┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛  ┃    │\n"+
				"│    ┃                                                ┃    │\n"+
				"│    ┃              ╭──────────────────────────────╮  ┃    │\n"+
				"│    ┃  Password *  │▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓│  ┃    │\n"+
				"│    ┃              ╰──────────────────────────────╯  ┃    │\n"+
				"│    ┃                                                ┃    │\n"+
				"│    ┃              ▓▓              Cancel            ┃    │\n"+
				"│    ┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛    │\n"+
				"│                                                          │\n"+
				"│                                                          │\n"+
				"╰──────────────────────────────────────────────────────────╯"),
			wantOpen: true,
		},
		{
			name:      "an empty mandatory field is required",
			cfg:       login,
			steps:     once("<tab><tab><enter>", loginScreen(1, "me", placeholder)),
			wantNotes: []string{"Password is required"},
			wantOpen:  true,
		},
		{
			name:      "the answers with the option",
			cfg:       login,
			steps:     once("<c-u>you<enter>pw<tab><right><enter>", closed),
			wantCalls: []string{`answer 1 Cancel ["you" "pw"]`, "close"},
		},
		{
			name:      "a PromptHandler gets the option",
			cfg:       login,
			select_:   true,
			steps:     once("<tab>pw<enter>", closed),
			wantCalls: []string{"select 0 OK", "close"},
		},
		{
			name:     "a binding typed into a field is text",
			cfg:      withBindings,
			steps:    once("<c-u>oc", loginScreen(0, "oc▐", placeholder)),
			wantOpen: true,
		},
		{
			name:      "a binding picks on the row of options",
			cfg:       withBindings,
			steps:     once("<tab>pw<tab>c", closed),
			wantCalls: []string{`answer 1 Cancel ["me" "pw"]`, "close"},
		},
		{
			name:      "esc dismisses without answers",
			cfg:       login,
			steps:     once("<tab>pw<esc>", closed),
			wantCalls: []string{"close"},
		},
		{
			name:      "ctrl-c dismisses without answers",
			cfg:       login,
			steps:     once("<tab>pw<c-c>", closed),
			wantCalls: []string{"close"},
		},
		{
			name:      "a prompt without fields answers none",
			cfg:       noFields,
			steps:     once("<right><enter>", closed),
			wantCalls: []string{"answer 1 Cancel []", "close"},
		},
		{
			name:     "a prompt without fields ignores ctrl-c",
			cfg:      noFields,
			steps:    once("<c-c>", noFieldsScreen),
			wantOpen: true,
		},
		{
			name: "the prompt grows and shrinks with the answer",
			cfg:  rename,
			steps: []handlertest.SequenceTestCase{
				{Expected: renameScreen(fmt.Sprintf("%-30s", "old▐"))},
				{
					InputSequence: strings.Repeat("x", 40),
					Expected:      renameScreen("old" + strings.Repeat("x", 40) + "▐"),
				},
				{InputSequence: "<c-u>", Expected: renameScreen(placeholder)},
			},
			wantOpen: true,
		},
		{
			name:      "an empty field without a question is required",
			cfg:       rename,
			steps:     once("<c-u><enter>", renameScreen(placeholder)),
			wantNotes: []string{"An answer is required"},
			wantOpen:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			notes := new(recordingNotifications)
			cfg := browser.DefaultConfig()
			cfg.PromptConfig.MinWidth = 0
			cfg.Notifications = notes
			if tt.style != nil {
				tt.style(&cfg)
			}
			c := browser.NewComponent(cfg)
			c.Resize(60, 22)
			var calls []string
			h := handler.FuncAnswerHandler(func(idx int, option string, answers []string) {
				calls = append(calls, fmt.Sprintf("answer %d %s %q", idx, option, answers))
			}, func() error {
				calls = append(calls, "close")
				return nil
			})
			var ph handler.PromptHandler = h
			if tt.select_ {
				ph = handler.FuncPromptHandler(func(idx int, option string) {
					calls = append(calls, fmt.Sprintf("select %d %s", idx, option))
				}, h.OnClose)
			}
			c.Prompt(tt.cfg, ph)
			w := term.NewStringWriter(60, 22)
			w.ForegroundCh = hidden
			handlertest.RunHandlerSequenceWriter(t, w, c, 60, 22, tt.steps)
			assert.Equal(t, tt.wantCalls, calls)
			assert.Equal(t, tt.wantNotes, notes.notes)
			wantWindows := 0
			if tt.wantOpen {
				wantWindows = 1
			}
			assert.Equal(t, wantWindows, c.FloatingWindows())
		})
	}
}

// recordingNotifications records the notifications it is asked to
// deliver, formatted.
type recordingNotifications struct {
	notes []string
}

func (n *recordingNotifications) Notify(
	_ browserapi.NotificationLevel, msg string, args ...any,
) (string, error) {
	n.notes = append(n.notes, fmt.Sprintf(msg, args...))
	return "", nil
}

func (n *recordingNotifications) NotifyOnce(
	level browserapi.NotificationLevel, msg string, args ...any,
) (string, error) {
	return n.Notify(level, msg, args...)
}

func (n *recordingNotifications) UpdateNotificationProgress(string, string, int64, int64) error {
	return nil
}

func TestComponentSplitNil(t *testing.T) {
	t.Run("Split with nil sets a wallpaper", func(t *testing.T) {
		w := term.NewStringWriter(24, 8)
		cfg := browser.DefaultConfig()
		cfg.Wallpaper = browser.Wallpaper{
			NewComponent: func() browser.ComponentCloser {
				return browser.NopCloser(component.NewStringWithConfig("BART", component.StringConfig{
					Alignment: component.AlignmentCentered,
				}))
			},
		}
		c := browser.NewComponent(cfg)
		c.SetDefaultSplit(browserapi.OrientationLeft)
		c.Resize(20, 8)
		c.Split(browserapi.OrientationDefault, c.Focus(), nil)
		tests := []comptest.TestCase{
			{
				nil, `
┌──────────────────┐    
│                  │    
┌────────┐┌────────┤    
│        ││        │    
│  BART  ││  BART  │    
│        ││        │    
│        ││        │    
└────────┘└────────┘    `,
			},
		}
		comptest.TestComponent(t, c, w, tests)
	})
}

func TestComponentRestyle(t *testing.T) {
	plus := component.FrameCharSet{
		TopLeft: '+', TopRight: '+', BottomLeft: '+', BottomRight: '+',
		HorizontalTop: '-', HorizontalBottom: '-', VerticalLeft: '|', VerticalRight: '|',
	}
	wallpaper := func(text string) browser.Wallpaper {
		return browser.Wallpaper{NewComponent: func() browser.ComponentCloser {
			return browser.NopCloser(component.NewStringWithConfig(text, component.StringConfig{
				Alignment: component.AlignmentCentered,
			}))
		}}
	}
	path := filepath.Join(t.TempDir(), "button.png")
	require.NoError(t, os.WriteFile(path, imageuritest.StatusBarLeftPNG, 0o600))
	uri := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()

	cfg := browser.DefaultConfig()
	cfg.Wallpaper = wallpaper("BART")
	cfg.WindowManagerConfig.FrameGraphicsImages = imageuri.NewCache(storagestub.NewInMemoryService())
	cfg.Interrupter = make(frameImageInterrupter, 1)
	c := browser.NewComponent(cfg)
	defer func() { assert.NoError(t, c.Close()) }()
	c.SetDefaultSplit(browserapi.OrientationLeft)
	c.Resize(20, 8)
	wallpaperWin := c.Focus()
	tabURI, err := workspaceapi.ParseURI("file:///tab")
	require.NoError(t, err)
	tab := c.NewTab(tabURI, 'x', "tab", NewTestHandler(), nil)
	tabWin, ok := c.Split(browserapi.OrientationDefault, wallpaperWin, tab)
	require.True(t, ok)
	c.SetFocus(tabWin)

	highlight := term.Attributes{Fg: term.ColorBlack, Bg: term.ColorAqua}
	style := browser.Style{
		WindowManager:     cfg.WindowManagerConfig,
		FrameUnionCharSet: component.FrameUnionCharSet{FrameCharSet: plus, Left: 'L', Right: 'R', Top: 'T', Bottom: 'B'},
		Prompt:            cfg.PromptConfig,
		Wallpaper:         wallpaper("NEW!"),
		Tabs: browser.TabStyle{
			FocusTabAttr:          cfg.FocusTabAttr,
			NonFocusTabAttr:       cfg.NonFocusTabAttr,
			FocusTabHighlightAttr: cfg.FocusTabHighlightAttr,
			FocusTabHighlightChar: '=',
		},
	}
	style.WindowManager.FrameCharSet = plus
	style.WindowManager.FocusFrameCharSet = plus
	style.Prompt.HighlightAttr = highlight
	style.Prompt.Images = browser.PromptImages{Idle: browser.PromptButtonImage{Middle: uri}}
	require.Nil(t, c.ButtonImages())

	comptest.TestComponent(t, c, term.NewStringWriter(24, 8), []comptest.TestCase{
		{Expected: `
┌━━━━━─────────────┐    
│x tab             │    
┌────────┐┌────────┤    
│AAAAAAAA││        │    
│AAAAAAAA││  BART  │    
│AAAAAAAA││        │    
│AAAAAAAA││        │    
└────────┘└────────┘    `},
		{Action: func() { c.Restyle(style) }, Expected: `
+=====-------------+    
|x tab             |    
+--------++--------R    
|AAAAAAAA||        |    
|AAAAAAAA||  NEW!  |    
|AAAAAAAA||        |    
|AAAAAAAA||        |    
+--------++--------+    `},
	})

	content, err := tabWin.Content()
	require.NoError(t, err)
	assert.Same(t, tab, content, "the tab window keeps its tab")

	style.WindowManager.FocusBackground = &tcomponent.WindowBackground{
		Attr: term.Attributes{Bg: term.ColorNavy},
	}
	c.Restyle(style)
	w := term.NewStringWriter(20, 8)
	c.Draw(w)
	require.NoError(t, w.Flush())
	for y := 2; y < 8; y++ {
		for x := range 20 {
			want := term.ColorDefault
			if x < 10 {
				want = term.ColorNavy
			}
			assert.Equal(t, want, w.Cells()[y*20+x].Bg,
				"the focused window's cells, corners and junctions take its background at %d,%d", x, y)
		}
	}

	assert.NotNil(t, c.ButtonImages(), "prompts get the new images")
	c.Prompt(browserapi.PromptConfig{Message: "Proceed?", Options: []string{"Yes", "No"}},
		handler.NopPromptHandler())
	w = term.NewStringWriter(20, 8)
	c.Draw(w)
	require.NoError(t, w.Flush())
	var yes term.Attributes
	for _, cell := range w.Cells() {
		if cell.Ch == 'Y' {
			yes = cell.Attributes()
		}
	}
	assert.Equal(t, highlight, yes, "prompts get the new attributes")
}

func TestFloatingPanicWallpaper(t *testing.T) {
	cfg := browser.DefaultConfig()
	c := browser.NewComponent(cfg)
	c.Resize(20, 8)

	fw := c.Floating(browser.StaticFloating(NewTestHandler(), 10, 10), browserapi.FloatingConfig{})
	c.SetFocus(fw)
	assert.NotPanics(t, func() {
		c.RemoveWindowContent(c.Focus())
	})
}

func TestHandleExitAfterContentSetIssue(t *testing.T) {
	cfg := browser.DefaultConfig()
	c := browser.NewComponent(cfg)
	c.Resize(20, 8)

	uri, err := workspaceapi.ParseURI("my:///thing")
	require.NoError(t, err)

	tab := c.NewTab(uri, 'x', "bla", NewTestHandler(), nil)

	mockHandler := contentSwapper{c: c, tab: tab}
	require.NoError(t, c.Focus().SetContent(&mockHandler))

	c.Handle(term.Event{})

	_, ok := tab.Window()
	assert.False(t, ok)
}

func prepareFocusShift(c *browser.Component, cmdWin browser.Window) {
	//if cmd {
	c.Focus().Close()
	//}
	c.SetFocus(invokeWindow(c, cmdWin))
}

func invokeWindow(c *browser.Component, cmdWin browser.Window) browser.Window {
	//if cmd {
	return cmdWin
	//}
	//return c.Focus()
}

func TestExposedRootNodeIssue(t *testing.T) {
	/* configured the following alias which causes a panic
	   layoutWorkspace:
	       - newWindow
	       - changeSplitOrientation h
	       - newWindow
	       - changeSplitOrientation v
	       - newWindow
	       - focusPrevWindow
	       - focusPrevWindow
	*/
	cfg := browser.DefaultConfig()
	c := browser.NewComponent(cfg)
	c.Resize(20, 8)

	cmdWin := c.Focus()

	focus := invokeWindow(c, cmdWin)
	_, ok := c.Split(browserapi.OrientationDefault, focus, NewTestHandler())
	assert.True(t, ok)

	c.SetDefaultSplit(browserapi.OrientationBottom)

	focus = invokeWindow(c, cmdWin)
	_, ok = c.Split(browserapi.OrientationDefault, focus, NewTestHandler())
	assert.True(t, ok)

	c.SetDefaultSplit(browserapi.OrientationRight)

	focus = invokeWindow(c, cmdWin)
	_, ok = c.Split(browserapi.OrientationDefault, focus, NewTestHandler())
	assert.True(t, ok)

	prepareFocusShift(c, cmdWin)
	c.FocusLeft()

	assert.PanicsWithValue(t, "trying to set focus to a closed window", func() {
		prepareFocusShift(c, cmdWin)
		c.FocusLeft()
	})
}

type contentSwapper struct {
	TestHandler
	tab *browser.Tab
	c   *browser.Component
}

func (c *contentSwapper) Handle(ev term.Event) (bool, bool) {
	_ = c.c.Focus().SetContent(c.tab)
	return true, true
}

func (c *contentSwapper) Close() error {
	return nil
}

func browserConfig() browser.Config {
	return browser.Config{}
}

func TestComponentRestoreTileLayoutEmptyLayout(t *testing.T) {
	c := browser.NewComponent(browserConfig())
	c.Resize(40, 20)

	_ = c.RestoreTileLayout(tcomponent.TileLayout{}, func(windowID uint64) browserapi.Handler {
		return nil
	})

	require.NotNil(t, c.Focus())
}

func TestComponentTabAutoCloseOnExit(t *testing.T) {
	c := browser.NewComponent(browserConfig())
	c.Resize(40, 20)

	_, ok := c.Split(browserapi.OrientationRight, c.Focus(), NewTestHandler())
	require.True(t, ok)

	uri, err := workspaceapi.ParseURI("file:///exiting")
	require.NoError(t, err)

	h := NewTestHandler()
	h.Exit = true
	h.Handled = true
	tab := c.NewTab(uri, 'x', "exit-me", h, nil)
	require.NoError(t, c.Focus().SetContent(tab))

	require.Len(t, c.Tabs(), 1)

	exit, handled := c.Handle(term.Event{})
	require.True(t, handled)
	require.False(t, exit)

	assert.Empty(t, c.Tabs())
}

func TestComponentOnTabExit(t *testing.T) {
	deadURI, err := workspaceapi.ParseURI("terminal:///dead")
	require.NoError(t, err)
	liveURI, err := workspaceapi.ParseURI("terminal:///live")
	require.NoError(t, err)

	t.Run("free tab", func(t *testing.T) {
		c := browser.NewComponent(browserConfig())
		c.Resize(40, 20)

		live := c.NewTab(liveURI, 'x', "live", NewTestHandler(), nil)
		require.NoError(t, c.Focus().SetContent(live))
		c.NewTab(deadURI, 'x', "dead", NewTestHandler(), nil)

		require.True(t, c.OnTabExit(deadURI))
		assert.Equal(t, liveURI.String(), c.Tabs()[0].URI().String())
	})

	t.Run("direct window content", func(t *testing.T) {
		c := browser.NewComponent(browserConfig())
		c.Resize(80, 20)

		first := c.Focus()
		_, ok := c.Split(browserapi.OrientationRight, first, NewTestHandler())
		require.True(t, ok)

		dead := NewTestHandler()
		dead.URIVal = deadURI
		require.NoError(t, first.SetContent(dead))

		require.True(t, c.OnTabExit(deadURI))
		assert.Equal(t, 2, c.Tiles(), "window must survive with swapped content")
	})
}
