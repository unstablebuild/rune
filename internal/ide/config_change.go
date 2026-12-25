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
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/browserapi"
)

// ConfigChange describes a reload of the user config: Old is the tree
// that was in effect, New the one just read, both with the defaults
// applied. Source names what caused the reload, for notices.
type ConfigChange struct {
	Old, New map[string]any
	// Files lists the paths of the keys naming a file, such as a shader,
	// whose contents differ from the ones in effect, even when the key
	// itself did not change.
	Files  [][]string
	Source string
	// Progress shows the user how far applying the change got. It is
	// never nil, and only to be used until the hook returns.
	Progress Progress
}

// Progress is told how far some work got. Its methods may be called from
// any goroutine, one at a time.
type Progress interface {
	// Report says that done of total units of work are, described by
	// message. done is at most total; a zero total reports nothing.
	Report(done, total int64, message string)
}

// configProgressMsg is the notice of a configProgress.
const configProgressMsg = "Reloading the config"

// configProgress shows in one notification how far a config reload got,
// until it is done. What is reported to it lies between reading the
// config and applying it, so the bar never fills before done.
type configProgress struct {
	notifications browserapi.Notifications
	schedule      func(func()) bool
	// id is the notification's, "" when it was not posted. Only the
	// event loop uses it.
	id string
}

// newConfigProgress posts the notification, which stays open until done.
// It notifies through schedule, which runs a closure on the event loop.
func newConfigProgress(
	notifications browserapi.Notifications, schedule func(func()) bool,
) *configProgress {
	p := &configProgress{notifications: notifications, schedule: schedule}
	p.schedule(func() {
		id, err := p.notifications.Notify(browserapi.LevelInfo, configProgressMsg)
		// Progress keeps it from closing by itself before the reload is
		// done.
		if err == nil && id != "" && p.notifications.UpdateNotificationProgress(id, "", 0, 1) == nil {
			p.id = id
		}
	})
	return p
}

// Report satisfies Progress.
func (p *configProgress) Report(done, total int64, message string) {
	if total == 0 {
		return
	}
	// A step for reading the config and one for applying it keep the
	// notification open when done reaches total.
	p.update(configProgressMsg+": "+message, done+1, total+2)
}

// done closes the notification.
func (p *configProgress) done() {
	p.update("", 1, 1)
}

func (p *configProgress) update(msg string, progress, total int64) {
	p.schedule(func() {
		if p.id != "" {
			_ = p.notifications.UpdateNotificationProgress(p.id, msg, progress, total)
		}
	})
}

// ConfigChangeResult is what a config change hook reports back.
type ConfigChangeResult struct {
	// LivePaths lists the config key paths whose new values the running
	// process picked up. Each entry covers the whole subtree under it;
	// changes not covered by any entry take workspacereload or a restart
	// to take effect. Paths are segment slices rather than dotted strings
	// because ids and names may contain dots.
	LivePaths [][]string
}

// HUDLivePaths are the config paths a HUD reload puts into effect, for a
// config change hook that reloads the HUD to report live: those
// IDE.LoadHUD then IDE.ApplyHUD apply, and the gui keys and
// animations.cursor of HUD.Config the host applies. The other keys of
// their sections take workspacereload or a restart.
var HUDLivePaths = [][]string{
	{"animations", "active_content_tab"},
	{"animations", "active_workspace_tab"},
	{"animations", "command_prompt"},
	{"animations", "cursor"},
	{"animations", "loading_workspace"},
	{"animations", "open_workspace"},
	{"animations", "screensaver"},
	{"browser", "focus_tab_attr"},
	{"browser", "focus_tab_highlight_attr"},
	{"browser", "focus_tab_highlight_char"},
	{"browser", "focus_tab_highlight_graphics"},
	{"browser", "focus_tab_icon_attr"},
	{"browser", "frameunion_charset"},
	{"browser", "hover_tab_attr"},
	{"browser", "non_focus_tab_attr"},
	{"browser", "non_focus_tab_icon_attr"},
	{"browser", "prompt", "background_attr"},
	{"browser", "prompt", "clicked_attr"},
	{"browser", "prompt", "field_attr"},
	{"browser", "prompt", "focus_field_attr"},
	{"browser", "prompt", "highlight_attr"},
	{"browser", "prompt", "hover_attr"},
	{"browser", "prompt", "images"},
	{"browser", "prompt", "placeholder_attr"},
	{"browser", "prompt", "text_attr"},
	{"browser", "tab_images"},
	{"browser", "tab_sounds"},
	{"browser", "window_manager", "background_attr"},
	{"browser", "window_manager", "background_graphics"},
	{"browser", "window_manager", "close_icon"},
	{"browser", "window_manager", "close_icon_attr"},
	{"browser", "window_manager", "floating_frame_charset"},
	{"browser", "window_manager", "focus_background_attr"},
	{"browser", "window_manager", "focus_background_graphics"},
	{"browser", "window_manager", "focus_floating_frame_charset"},
	{"browser", "window_manager", "focus_frame_attr"},
	{"browser", "window_manager", "focus_frame_charset"},
	{"browser", "window_manager", "focus_scroll_bar_charset"},
	{"browser", "window_manager", "focus_window_bar_charset"},
	{"browser", "window_manager", "frame_attr"},
	{"browser", "window_manager", "frame_charset"},
	{"browser", "window_manager", "scroll_bar_attr"},
	{"browser", "window_manager", "scroll_bar_char"},
	{"browser", "window_manager", "scroll_bar_charset"},
	{"browser", "window_manager", "scroll_bar_hover_char"},
	{"browser", "window_manager", "window_bar"},
	{"browser", "window_manager", "window_bar_charset"},
	{"command", "element_attr"},
	{"command", "focus_element_attr"},
	{"command", "frame_charset"},
	{"command", "manual_attr"},
	{"command", "matched_text_attr"},
	{"command", "separator_charset"},
	{"command", "show_manual"},
	{"command", "show_progress_hint"},
	{"editor", "status_bar", "background_attr"},
	{"editor", "status_bar", "focus"},
	{"editor", "status_bar", "foreground_error_attr"},
	{"editor", "status_bar", "layout"},
	{"gui", "app_icon"},
	{"gui", "default_theme"},
	{"gui", "quick_menu"},
	{"gui", "quick_menu_sounds"},
	{"gui", "sound_volume"},
	{"gui", "themes"},
	{"notifications", "attr"},
	{"notifications", "background_attr"},
	{"notifications", "frame_charset"},
	{"notifications", "padding"},
	{"notifications", "progress_bar"},
	{"notifications", "progress_format"},
	{"program_status"},
	{"terminal", "bell"},
	{"terminal", "status", "notify"},
	{"terminal", "status", "notify_interval"},
	{"workspace", "focus_tab_highlight_char"},
	{"workspace", "focus_tab_highlight_graphics"},
	{"workspace", "focus_wallpaper_ascii"},
	{"workspace", "focus_wallpaper_attr"},
	{"workspace", "focus_wallpaper_background_attr"},
	{"workspace", "focus_wallpaper_density_characters"},
	{"workspace", "focus_wallpaper_image"},
	{"workspace", "focus_wallpaper_image_ascii"},
	{"workspace", "focus_wallpaper_script"},
	{"workspace", "focus_wallpaper_shader"},
	{"workspace", "tab_images"},
	{"workspace", "tab_sounds"},
	{"workspace", "wallpaper"},
	{"workspace", "wallpaper_ascii"},
	{"workspace", "wallpaper_attr"},
	{"workspace", "wallpaper_background_attr"},
	{"workspace", "wallpaper_density_characters"},
	{"workspace", "wallpaper_image"},
	{"workspace", "wallpaper_image_ascii"},
	{"workspace", "wallpaper_script"},
	{"workspace", "wallpaper_shader"},
}

// workspaceReloadPaths are the config paths that opening a workspace
// reads, which workspacereload puts into effect in the workspace it
// opens again.
var workspaceReloadPaths = [][]string{
	{"authorizer", "auto_authorize_commands"},
	{"authorizer", "auto_authorize_extensions"},
	{"authorizer", "auto_authorize_verified"},
	{"browser"},
	{"command"},
	{"console"},
	{"debugger"},
	{"editor"},
	{"extensions"},
	{"lsp"},
	{"meta_open_url"},
	{"search"},
	{"terminal"},
}

// TouchesPath reports whether the subtree at path differs between Old
// and New, or holds a key in Files or is held by one.
func (c ConfigChange) TouchesPath(path ...string) bool {
	if slices.ContainsFunc(c.Files, func(file []string) bool {
		n := min(len(file), len(path))
		return slices.Equal(file[:n], path[:n])
	}) {
		return true
	}
	return !reflect.DeepEqual(configAt(c.Old, path), configAt(c.New, path))
}

// AddedExtensionIDs lists the extensions New gives a path and Old did
// not, sorted: the ones the change makes runnable.
func (c ConfigChange) AddedExtensionIDs() []string {
	oldExts, _ := configAt(c.Old, []string{"extensions"}).(map[string]any)
	newExts, _ := configAt(c.New, []string{"extensions"}).(map[string]any)
	var ids []string
	for id, newExt := range newExts {
		if extensionPath(newExt) != "" && extensionPath(oldExts[id]) == "" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

// AddedTutorialNames lists the tutorials New declares and Old did not,
// sorted.
func (c ConfigChange) AddedTutorialNames() []string {
	return c.addedKeys("tutorials")
}

// AddedColorThemes lists the color themes, the gui.themes entries, New
// declares and Old did not, sorted.
func (c ConfigChange) AddedColorThemes() []string {
	return c.addedKeys("gui", "themes")
}

// UnchangedExtensionPaths lists the extensions both trees give the same
// path, sorted: the ones a change touched only the config of.
func (c ConfigChange) UnchangedExtensionPaths() []string {
	oldExts, _ := configAt(c.Old, []string{"extensions"}).(map[string]any)
	newExts, _ := configAt(c.New, []string{"extensions"}).(map[string]any)
	var ids []string
	for id, newExt := range newExts {
		if path := extensionPath(newExt); path != "" && path == extensionPath(oldExts[id]) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func extensionPath(ext any) string {
	m, _ := ext.(map[string]any)
	path, _ := m["path"].(string)
	return path
}

func (c ConfigChange) addedKeys(path ...string) []string {
	oldMap, _ := configAt(c.Old, path).(map[string]any)
	newMap, _ := configAt(c.New, path).(map[string]any)
	var added []string
	for k := range newMap {
		if _, ok := oldMap[k]; !ok {
			added = append(added, k)
		}
	}
	slices.Sort(added)
	return added
}

// ChangedPaths lists, sorted, the paths of the values that differ
// between Old and New, down into the tables either has, and the keys in
// Files that are not on, above or under one of those paths. No path it
// lists is the prefix of another.
func (c ConfigChange) ChangedPaths() [][]string {
	var paths [][]string
	var walk func(oldVal, newVal any, path []string)
	walk = func(oldVal, newVal any, path []string) {
		if reflect.DeepEqual(oldVal, newVal) {
			return
		}
		oldMap, oldIsMap := oldVal.(map[string]any)
		newMap, newIsMap := newVal.(map[string]any)
		if (oldIsMap || oldVal == nil) && (newIsMap || newVal == nil) {
			keys := slices.Collect(maps.Keys(oldMap))
			for k := range newMap {
				if _, ok := oldMap[k]; !ok {
					keys = append(keys, k)
				}
			}
			for _, k := range keys {
				walk(oldMap[k], newMap[k], append(slices.Clip(path), k))
			}
			return
		}
		paths = append(paths, path)
	}
	walk(c.Old, c.New, nil)
	for _, file := range c.Files {
		if !slices.ContainsFunc(paths, func(path []string) bool {
			return isPathPrefix(path, file) || isPathPrefix(file, path)
		}) {
			paths = append(paths, file)
		}
	}
	slices.SortFunc(paths, slices.Compare)
	return paths
}

// configChangeGroup is what puts a changed config key into effect.
type configChangeGroup int

const (
	// changeInEffect is in effect already.
	changeInEffect configChangeGroup = iota
	// changeWorkspaceReload takes workspacereload.
	changeWorkspaceReload
	// changeRestart takes a restart.
	changeRestart
)

// changeGroupOf is the group of the changed key at path when live lists
// the paths the change put into effect.
func changeGroupOf(path []string, live [][]string) configChangeGroup {
	switch {
	case hasPathPrefix(path, live):
		return changeInEffect
	case hasPathPrefix(path, workspaceReloadPaths):
		return changeWorkspaceReload
	}
	return changeRestart
}

func hasPathPrefix(path []string, prefixes [][]string) bool {
	return slices.ContainsFunc(prefixes, func(prefix []string) bool {
		return isPathPrefix(prefix, path)
	})
}

func isPathPrefix(prefix, path []string) bool {
	return len(prefix) <= len(path) && slices.Equal(path[:len(prefix)], prefix)
}

// configChangeSummary names, as dotted key paths and sorted, the changes
// of a ConfigChange by what puts them into effect.
type configChangeSummary struct {
	inEffect, workspaceReload, restart []string
}

// changedKey is a changed config key and its group.
type changedKey struct {
	path  []string
	group configChangeGroup
}

// summarize names the changes of c two keys deep, as extensions.<id> or
// gui.env, by what puts them into effect when live lists the paths the
// change put into effect. A table whose changed keys are in more than one
// group is named by those keys, a level deeper, until each name is in one.
func (c ConfigChange) summarize(live [][]string) configChangeSummary {
	paths := c.ChangedPaths()
	keys := make([]changedKey, len(paths))
	for i, path := range paths {
		keys[i] = changedKey{path: path, group: changeGroupOf(path, live)}
	}
	var s configChangeSummary
	s.add(keys, 2)
	return s
}

// add names keys, sorted by path, by the first depth keys of their path.
func (s *configChangeSummary) add(keys []changedKey, depth int) {
	for len(keys) > 0 {
		prefix := keys[0].path[:min(depth, len(keys[0].path))]
		n := 1
		for n < len(keys) && isPathPrefix(prefix, keys[n].path) {
			n++
		}
		table := keys[:n]
		keys = keys[n:]
		if slices.ContainsFunc(table, func(k changedKey) bool { return k.group != table[0].group }) {
			s.add(table, depth+1)
			continue
		}
		name := strings.Join(prefix, ".")
		switch table[0].group {
		case changeInEffect:
			s.inEffect = append(s.inEffect, name)
		case changeWorkspaceReload:
			s.workspaceReload = append(s.workspaceReload, name)
		case changeRestart:
			s.restart = append(s.restart, name)
		}
	}
}

// notice is the notification that tells the user, after prefix, which
// changes of s are in effect and what puts the others into effect, and
// false when s names no change.
func (s configChangeSummary) notice(prefix string) (browserapi.NotificationLevel, string, bool) {
	switch {
	case len(s.inEffect) == 0 && len(s.workspaceReload) == 0 && len(s.restart) == 0:
		return 0, "", false
	case len(s.workspaceReload) == 0 && len(s.restart) == 0:
		return browserapi.LevelSuccess, fmt.Sprintf("%s. All changes are in effect now: %s.",
			prefix, strings.Join(s.inEffect, ", ")), true
	}
	sentences := []string{prefix}
	if len(s.inEffect) == 0 {
		sentences = append(sentences, "None of the changes are in effect yet")
	} else {
		sentences = append(sentences, "In effect now: "+strings.Join(s.inEffect, ", "))
	}
	if len(s.workspaceReload) > 0 {
		sentences = append(sentences,
			"Run workspacereload to load: "+strings.Join(s.workspaceReload, ", "))
	}
	if len(s.restart) > 0 {
		sentences = append(sentences, "Restart Rune to load: "+strings.Join(s.restart, ", "))
	}
	return browserapi.LevelInfo, strings.Join(sentences, ". ") + ".", true
}

func configAt(cfg map[string]any, path []string) any {
	var cur any = cfg
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[key]
		if !ok {
			return nil
		}
	}
	return cur
}
