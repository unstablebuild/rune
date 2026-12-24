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
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
	"unstable.build/rune/internal/debug"
	"unstable.build/rune/internal/ide/idepkg"
)

// colorThemePickerMax is how many color themes a picker offers as
// buttons; it leaves the rest of a large collection to guithemecolors.
const colorThemePickerMax = 10

// colorThemePicker offers the color themes a package install added,
// shows the one the user moves to, and makes the one picked
// gui.default_theme.
type colorThemePicker struct {
	h   *workspaceManagerHandler
	pkg string
	// themes are the buttons, the package's own default first.
	themes []string
	// more counts the added color themes left out of themes.
	more int
	// old is the gui.default_theme in effect before the install.
	old string
	// keepWrites reports that the install made the package's default the
	// one in effect, so keeping old takes writing it.
	keepWrites bool
	// restore shows what the GUI showed when the picker opened.
	restore  func()
	answered bool
	next     func()
}

// offerColorThemes opens, one after another, a picker for each of pkgs
// whose install added color themes in change. It may run on any
// goroutine.
func offerColorThemes(h *workspaceManagerHandler, pkgs []string, change ConfigChange) {
	if h.colorThemePreview == nil || len(pkgs) == 0 {
		return
	}
	added := change.AddedColorThemes()
	if len(added) == 0 {
		return
	}
	var pickers []*colorThemePicker
	for _, pkg := range pkgs {
		themes, pkgDefault := packageColorThemes(h.sixDir, pkg, change.Old)
		themes = slices.DeleteFunc(themes, func(name string) bool { return !slices.Contains(added, name) })
		if p, ok := newColorThemePicker(change, pkg, themes, pkgDefault); ok {
			p.h = h
			pickers = append(pickers, p)
		}
	}
	if len(pickers) == 0 {
		return
	}
	for i, p := range pickers[:len(pickers)-1] {
		p.next = pickers[i+1].open
	}
	h.scheduleNextTick(pickers[0].open)
}

// packageColorThemes returns the color themes of base with the etc
// config of pkg layered over it, sorted, and its gui.default_theme. A
// Starlark package config edits the tree under it, which base gives it.
func packageColorThemes(dataDir, pkg string, base map[string]any) ([]string, string) {
	for _, ext := range []string{".yaml", ".star"} {
		path := filepath.Join(idepkg.EtcDir(dataDir), pkg+ext)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		under, _ := copyConfigValue(base).(map[string]any)
		if under == nil {
			under = map[string]any{}
		}
		cfg, err := newIncludeLoader(dataDir, func(string, error) {}).overlayRoot(path, under)
		if err != nil {
			return nil, ""
		}
		themes, _ := configAt(cfg, []string{"gui", "themes"}).(map[string]any)
		pkgDefault, _ := configAt(cfg, []string{"gui", "default_theme"}).(string)
		return slices.Sorted(maps.Keys(themes)), pkgDefault
	}
	return nil, ""
}

// newColorThemePicker returns the picker of themes, sorted color themes
// pkg added in change, whose gui.default_theme is pkgDefault. It
// reports false when there is nothing to pick: no theme, or only the one
// gui.default_theme named already.
func newColorThemePicker(
	change ConfigChange, pkg string, themes []string, pkgDefault string,
) (*colorThemePicker, bool) {
	old, _ := configAt(change.Old, []string{"gui", "default_theme"}).(string)
	current, _ := configAt(change.New, []string{"gui", "default_theme"}).(string)
	if len(themes) == 0 || len(themes) == 1 && themes[0] == old {
		return nil, false
	}
	if i := slices.Index(themes, pkgDefault); i > 0 {
		themes = slices.Concat([]string{pkgDefault}, themes[:i], themes[i+1:])
	}
	shown := min(len(themes), colorThemePickerMax)
	return &colorThemePicker{
		pkg:        pkg,
		themes:     themes[:shown],
		more:       len(themes) - shown,
		old:        old,
		keepWrites: current != old,
	}, true
}

func (p *colorThemePicker) message() string {
	msg := fmt.Sprintf("**%s** added %d color themes. Pick the one to use:", p.pkg, len(p.themes)+p.more)
	if len(p.themes)+p.more == 1 {
		msg = fmt.Sprintf("**%s** added the color theme **%s**. Use it?", p.pkg, p.themes[0])
	}
	if p.more > 0 {
		msg += fmt.Sprintf("\n\nTry the other %d with `guithemecolors`, "+
			"and set the one you like as `gui.default_theme` in your config.", p.more)
	}
	return msg + "\n\n*←/→ or hover to preview · Enter to use · Esc to go back*"
}

func (p *colorThemePicker) options() []string {
	opts := make([]string, 0, len(p.themes)+2)
	for _, name := range p.themes {
		opts = append(opts, "  "+name+"  ")
	}
	if p.more > 0 {
		opts = append(opts, fmt.Sprintf("  %d more…  ", p.more))
	}
	keep := "Keep current"
	if p.old != "" {
		keep = "Keep " + p.old
	}
	return append(opts, "  "+keep+"  ")
}

// isMore reports whether option idx is the button for the color themes
// left out.
func (p *colorThemePicker) isMore(idx int) bool {
	return p.more > 0 && idx == len(p.themes)
}

// open must run on the event loop.
func (p *colorThemePicker) open() {
	_, opened, err := p.h.focusEx().comp.OpenPreviewPrompt(browserapi.PromptConfig{
		Message: p.message(),
		Options: p.options(),
	}, p.focus, p)
	if err != nil {
		p.notify(browserapi.LevelError, "Could not offer the color themes of %s: %v", p.pkg, err)
	}
	if err != nil || !opened {
		p.openNext()
	}
}

func (p *colorThemePicker) focus(idx int) {
	switch {
	case idx < len(p.themes):
		p.show(p.themes[idx])
	case p.isMore(idx):
		p.showBefore()
	default:
		p.show(p.old)
	}
}

func (p *colorThemePicker) show(name string) {
	if restore, ok := p.h.colorThemePreview(name); ok && p.restore == nil {
		p.restore = restore
	}
}

func (p *colorThemePicker) showBefore() {
	if p.restore != nil {
		p.restore()
	}
}

// OnSelect satisfies handler.PromptHandler.
func (p *colorThemePicker) OnSelect(idx int, _ string) {
	p.answered = true
	switch {
	case idx < len(p.themes):
		p.use(p.themes[idx])
	case p.isMore(idx):
		p.showBefore()
		p.h.scheduleNextTick(p.openConfig)
	case p.keepWrites:
		p.use(p.old)
	}
}

// OnClose satisfies handler.PromptHandler.
func (p *colorThemePicker) OnClose() error {
	if !p.answered {
		p.showBefore()
	}
	p.openNext()
	return nil
}

func (p *colorThemePicker) openNext() {
	if p.next != nil {
		p.h.scheduleNextTick(p.next)
	}
}

// use writes name as gui.default_theme. The write reloads the config,
// which must not run on the event loop.
func (p *colorThemePicker) use(name string) {
	go debug.CapturePanicReport(func() {
		err := p.h.pkgmanager.pkg.SetDefaultColorTheme(p.pkg, name)
		switch {
		case errors.Is(err, idepkg.ErrConfigNotEditable):
			p.h.scheduleNextTick(func() {
				p.notify(browserapi.LevelWarn, "Rune could not save %s in your config: %v. "+
					"To keep it, set `gui.default_theme: %s` there.", name, err, name)
			})
		case err != nil:
			p.h.scheduleNextTick(func() {
				p.notify(browserapi.LevelError, "Could not save gui.default_theme: %v", err)
			})
		}
	})
}

func (p *colorThemePicker) openConfig() {
	uri, err := workspaceapi.CurrentUserHostURI(p.h.configPath)
	if err == nil {
		err = p.h.openURI(uri, true)
	}
	if err != nil {
		p.notify(browserapi.LevelError, "Could not open your config: %v", err)
	}
}

func (p *colorThemePicker) notify(level browserapi.NotificationLevel, format string, args ...any) {
	_, _ = p.h.notifications.current().Notify(level, format, args...)
}
