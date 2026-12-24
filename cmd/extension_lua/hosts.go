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

package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

const libraryKey = "Lua.workspace.library"

// luaHost is a program embedding Lua whose API LuaLS can be taught: its
// type stubs and the settings its Lua dialect needs.
type luaHost struct {
	// name is what `lua host` takes, matched case-insensitively.
	name string
	// title describes the host in listings.
	title string
	// libraries are the Lua.workspace.library entries of the host. A
	// host whose libraries are all present counts as applied.
	libraries []string
	// changes is every setting applying the host makes, libraries
	// included.
	changes []configChange
}

// hostConfig is the config.json of a LuaLS built-in library or an
// LLS-Addons module.
type hostConfig struct {
	Name     string         `json:"name"`
	Settings map[string]any `json:"settings"`
}

// newHost builds the host for a config.json whose stubs are library,
// applying the settings the way LuaLS applies a library it detects
// itself: an object sets each property, a list adds each entry and any
// other value is set.
func newHost(name, library string, cfg hostConfig) luaHost {
	h := luaHost{name: name, title: cfg.Name, libraries: []string{library}}
	keys := make([]string, 0, len(cfg.Settings))
	for k := range cfg.Settings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		switch v := cfg.Settings[key].(type) {
		case map[string]any:
			props := make([]string, 0, len(v))
			for p := range v {
				props = append(props, p)
			}
			sort.Strings(props)
			for _, p := range props {
				h.changes = append(h.changes, configChange{Key: key, Action: "prop", Prop: p, Value: v[p]})
			}
		case []any:
			for _, e := range v {
				h.changes = append(h.changes, configChange{Key: key, Action: "add", Value: e})
			}
		default:
			h.changes = append(h.changes, configChange{Key: key, Action: "set", Value: v})
		}
	}
	h.changes = append(h.changes, configChange{Key: libraryKey, Action: "add", Value: library})
	return h
}

// nvimHost teaches LuaLS Neovim's API from the runtime of the nvim on
// the workspace host, which the server finds through $VIMRUNTIME. The
// runtime declares the vim global only from Neovim 0.10, so it is also
// listed as a global.
func nvimHost() luaHost {
	libs := []string{"${env:VIMRUNTIME}/lua", "${3rd}/luv/library"}
	h := luaHost{name: "nvim", title: "Neovim", libraries: libs, changes: []configChange{
		{Key: "Lua.runtime.version", Action: "set", Value: "LuaJIT"},
		{Key: globalsKey, Action: "add", Value: "vim"},
	}}
	for _, lib := range libs {
		h.changes = append(h.changes, configChange{Key: libraryKey, Action: "add", Value: lib})
	}
	return h
}

// thirdPartyDir finds LuaLS's built-in libraries (meta/3rd) next to the
// server: a release install, the lua package's libexec through its bin
// shim, or that shim linked into the flat Rune bin directory.
func thirdPartyDir(fs workspaceapi.FileSystem, server string) (string, bool) {
	if server == "" {
		return "", false
	}
	dir := filepath.Dir(server)
	for _, c := range []string{
		filepath.Join(dir, "..", "meta", "3rd"),
		filepath.Join(dir, "..", "libexec", "luals", "meta", "3rd"),
		filepath.Join(dir, "..", "lib", luaLanguageID, "libexec", "luals", "meta", "3rd"),
	} {
		if info, err := fs.Stat(c); err == nil && info.IsDir() {
			return c, true
		}
	}
	return "", false
}

// builtinHosts lists the libraries LuaLS ships, skipping any whose
// config.json does not parse.
func builtinHosts(fs workspaceapi.FileSystem, server string) []luaHost {
	dir, ok := thirdPartyDir(fs, server)
	if !ok {
		return nil
	}
	entries, err := fs.ReadDir(dir)
	if err != nil {
		return nil
	}
	var hosts []luaHost
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		cfg, err := readHostConfig(fs, filepath.Join(dir, e.Name(), "config.json"))
		if err != nil {
			continue
		}
		hosts = append(hosts, newHost(e.Name(), "${3rd}/"+e.Name()+"/library", cfg))
	}
	return hosts
}

// addonHosts lists the addons installed under dir. An addon without a
// config.json contributes only its library.
func addonHosts(fs workspaceapi.FileSystem, dir string) []luaHost {
	if dir == "" {
		return nil
	}
	entries, err := fs.ReadDir(dir)
	if err != nil {
		return nil
	}
	var hosts []luaHost
	for _, e := range entries {
		module := filepath.Join(dir, e.Name(), "module")
		if info, err := fs.Stat(module); err != nil || !info.IsDir() {
			continue
		}
		cfg, _ := readHostConfig(fs, filepath.Join(module, "config.json"))
		hosts = append(hosts, newHost(e.Name(), "${addons}/"+e.Name()+"/module/library", cfg))
	}
	return hosts
}

func readHostConfig(fs workspaceapi.FileSystem, path string) (hostConfig, error) {
	data, err := readFile(fs, path)
	if err != nil {
		return hostConfig{}, err
	}
	var cfg hostConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return hostConfig{}, err
	}
	return cfg, nil
}

// findHost returns the host named name, matched case-insensitively.
func findHost(hosts []luaHost, name string) (luaHost, bool) {
	for _, h := range hosts {
		if strings.EqualFold(h.name, name) {
			return h, true
		}
	}
	return luaHost{}, false
}

// appliedHosts returns the names of the hosts whose libraries are all in
// library.
func appliedHosts(hosts []luaHost, library []string) []string {
	var names []string
	for _, h := range hosts {
		if len(h.libraries) > 0 && !slices.ContainsFunc(h.libraries, func(l string) bool {
			return !slices.Contains(library, l)
		}) {
			names = append(names, h.name)
		}
	}
	return names
}

func sortHosts(hosts []luaHost) {
	sort.SliceStable(hosts, func(i, j int) bool {
		return strings.ToLower(hosts[i].name) < strings.ToLower(hosts[j].name)
	})
}

// vimRuntime finds Neovim's $VIMRUNTIME on the workspace host once, so
// every LuaLS server can resolve a Neovim library.
type vimRuntime struct {
	exec workspaceapi.Executor

	mu   sync.Mutex
	done bool
	dir  string
}

// get returns $VIMRUNTIME, or "" when nvim is not on PATH. A failed
// probe is retried on the next call.
func (v *vimRuntime) get(ctx context.Context) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.done {
		return v.dir
	}
	ctx, cancel := context.WithTimeout(ctx, toolResolutionTimeout)
	defer cancel()
	nvim, err := lookPath(ctx, v.exec, "nvim")
	if err != nil {
		v.done = true
		return ""
	}
	out, err := commandOutput(ctx, v.exec, nvim,
		"--clean", "--headless", "-c", "lua io.stdout:write(vim.env.VIMRUNTIME)", "-c", "qa!")
	if err != nil {
		slog.Warn("probe neovim runtime", "nvim", nvim, "error", err)
		return ""
	}
	// Only the runtime path is written to stdout, but nvim may report
	// on stderr too.
	for line := range strings.SplitSeq(out, "\n") {
		if line = strings.TrimSpace(line); filepath.IsAbs(line) {
			v.dir = line
		}
	}
	v.done = true
	return v.dir
}

// readFile reads the whole file at path on the workspace host.
func readFile(fs workspaceapi.FileSystem, path string) ([]byte, error) {
	f, err := fs.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}
