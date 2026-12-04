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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

const llsAddonsURL = "https://github.com/LuaLS/LLS-Addons"

var addonNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// addonInfo is an addon's entry in the LLS-Addons catalog.
type addonInfo struct {
	name        string
	title       string
	description string
}

// addonStore keeps a shallow clone of the LLS-Addons catalog and the
// addons installed from it on the workspace host. Installed addons live
// where LuaLS resolves ${addons}.
type addonStore struct {
	fs workspaceapi.FileSystem
	// git runs git with args in dir.
	git      func(ctx context.Context, dir string, args ...string) (string, error)
	stateDir string
}

func (s addonStore) catalogDir() string { return filepath.Join(s.stateDir, "lls-addons") }

func (s addonStore) installDir() string {
	return filepath.Join(s.stateDir, "storage", "addonManager", "addons")
}

// sync clones the catalog, or refreshes the clone. Its submodules, the
// addons themselves, are not fetched.
func (s addonStore) sync(ctx context.Context) error {
	return s.cloneOrRefresh(ctx, llsAddonsURL, s.catalogDir())
}

func (s addonStore) cloneOrRefresh(ctx context.Context, url, dir string) error {
	if _, err := s.fs.Stat(filepath.Join(dir, ".git")); err == nil {
		if _, err := s.git(ctx, dir, "fetch", "--depth", "1", "origin"); err != nil {
			return err
		}
		_, err := s.git(ctx, dir, "reset", "--hard", "FETCH_HEAD")
		return err
	}
	parent := filepath.Dir(dir)
	if err := s.fs.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", parent, err)
	}
	_, err := s.git(ctx, parent, "clone", "--depth", "1", url, dir)
	return err
}

// list returns the catalog's addons, sorted by name.
func (s addonStore) list() ([]addonInfo, error) {
	dir := filepath.Join(s.catalogDir(), "addons")
	entries, err := s.fs.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read the addon catalog: %w", err)
	}
	var addons []addonInfo
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info := addonInfo{name: e.Name()}
		if data, err := readFile(s.fs, filepath.Join(dir, e.Name(), "info.json")); err == nil {
			var raw struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			}
			if json.Unmarshal(data, &raw) == nil {
				info.title, info.description = raw.Name, raw.Description
			}
		}
		addons = append(addons, info)
	}
	sort.Slice(addons, func(i, j int) bool { return addons[i].name < addons[j].name })
	return addons, nil
}

// installed returns the names of the installed addons.
func (s addonStore) installed() []string {
	var names []string
	for _, h := range addonHosts(s.fs, s.installDir()) {
		names = append(names, h.name)
	}
	return names
}

// install clones, or refreshes, the addon's module from the repository
// the catalog points it at and returns it as a host.
func (s addonStore) install(ctx context.Context, name string) (luaHost, error) {
	if !addonNameRE.MatchString(name) {
		return luaHost{}, fmt.Errorf("invalid addon name %q", name)
	}
	url, err := s.moduleURL(name)
	if err != nil {
		return luaHost{}, err
	}
	if err := s.cloneOrRefresh(ctx, url, filepath.Join(s.installDir(), name, "module")); err != nil {
		return luaHost{}, err
	}
	h, ok := findHost(addonHosts(s.fs, s.installDir()), name)
	if !ok {
		return luaHost{}, fmt.Errorf("addon %s did not install a module", name)
	}
	return h, nil
}

// remove deletes the installed addon and returns its library entry.
func (s addonStore) remove(name string) (string, error) {
	if !addonNameRE.MatchString(name) {
		return "", fmt.Errorf("invalid addon name %q", name)
	}
	dir := filepath.Join(s.installDir(), name)
	if _, err := s.fs.Stat(dir); err != nil {
		return "", fmt.Errorf("addon %s is not installed", name)
	}
	if err := removeAll(s.fs, dir); err != nil {
		return "", fmt.Errorf("remove %s: %w", dir, err)
	}
	return "${addons}/" + name + "/module/library", nil
}

// moduleURL reads the repository of the addon's module from the
// catalog's .gitmodules.
func (s addonStore) moduleURL(name string) (string, error) {
	data, err := readFile(s.fs, filepath.Join(s.catalogDir(), ".gitmodules"))
	if err != nil {
		return "", fmt.Errorf("read the addon catalog: %w", err)
	}
	want := "addons/" + name + "/module"
	var path, url string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			path, url = "", ""
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "path":
			path = strings.TrimSpace(value)
		case "url":
			url = strings.TrimSpace(value)
		}
		if path == want && url != "" {
			return url, nil
		}
	}
	return "", fmt.Errorf("no addon named %s; `%s addon list` lists them", name, luaCommandName)
}

// removeAll deletes the directory dir and everything below it on the
// workspace host. Symbolic links are removed, never followed.
func removeAll(fs workspaceapi.FileSystem, dir string) error {
	entries, err := fs.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := filepath.Join(dir, e.Name())
		if e.IsDir() {
			err = removeAll(fs, child)
		} else {
			err = fs.Remove(child)
		}
		if err != nil {
			return err
		}
	}
	return fs.Remove(dir)
}
