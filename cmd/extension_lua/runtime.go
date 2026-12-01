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
	"fmt"
	"path/filepath"
	"strings"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

// defaultRuntime is the Lua.runtime.version LuaLS assumes when a project
// sets none.
const defaultRuntime = "Lua 5.4"

// runtimeVersions maps the `lua runtime` arguments to their
// Lua.runtime.version values.
var runtimeVersions = []struct{ arg, setting string }{
	{"5.1", "Lua 5.1"},
	{"5.2", "Lua 5.2"},
	{"5.3", "Lua 5.3"},
	{"5.4", "Lua 5.4"},
	{"5.5", "Lua 5.5"},
	{"luajit", "LuaJIT"},
}

func runtimeArgs() []string {
	args := make([]string, len(runtimeVersions))
	for i, v := range runtimeVersions {
		args[i] = v.arg
	}
	return args
}

// runtimeSetting returns the Lua.runtime.version value for a `lua
// runtime` argument, which may also be the value itself.
func runtimeSetting(arg string) (string, bool) {
	for _, v := range runtimeVersions {
		if strings.EqualFold(arg, v.arg) || strings.EqualFold(arg, v.setting) {
			return v.setting, true
		}
	}
	return "", false
}

// interpreterNames are the executables that may run setting, the
// versioned names first because a bare lua is often another version.
func interpreterNames(setting string) []string {
	if setting == "LuaJIT" {
		return []string{"luajit"}
	}
	v := strings.TrimPrefix(setting, "Lua ")
	return []string{"lua" + v, "lua" + strings.ReplaceAll(v, ".", ""), "lua"}
}

// runsVersion reports whether `<interpreter> -v` output names setting.
func runsVersion(out, setting string) bool {
	out = strings.TrimSpace(out)
	if setting == "LuaJIT" {
		return strings.HasPrefix(out, "LuaJIT")
	}
	return strings.HasPrefix(out, setting+".") || strings.HasPrefix(out, setting+" ")
}

// bundledRuntimeDir names the directory of lua-debug's interpreter for
// setting.
func bundledRuntimeDir(setting string) string {
	if setting == "LuaJIT" {
		return "luajit"
	}
	return "lua" + strings.ReplaceAll(strings.TrimPrefix(setting, "Lua "), ".", "")
}

// findInterpreter returns an interpreter for setting: one on the
// workspace host's PATH that reports that version, else the one
// lua-debug bundles for the host platform.
func findInterpreter(
	ctx context.Context, exec workspaceapi.Executor, fs workspaceapi.FileSystem,
	setting, debugDir string,
) (string, error) {
	for _, name := range interpreterNames(setting) {
		bin, err := lookPath(ctx, exec, name)
		if err != nil {
			continue
		}
		if out, err := commandOutput(ctx, exec, bin, "-v"); err == nil && runsVersion(out, setting) {
			return bin, nil
		}
	}
	if debugDir != "" {
		if platform, err := hostPlatform(ctx, exec); err == nil {
			bin := filepath.Join(debugDir, "runtime", platform, bundledRuntimeDir(setting), "lua")
			if info, err := fs.Stat(bin); err == nil && !info.IsDir() {
				return bin, nil
			}
		}
	}
	return "", fmt.Errorf("no %s interpreter found; install one on PATH or install the lua package", setting)
}

// hostPlatform returns lua-debug's name for the workspace host's
// platform, such as darwin-arm64 or linux-x64.
func hostPlatform(ctx context.Context, exec workspaceapi.Executor) (string, error) {
	uname, err := lookPath(ctx, exec, "uname")
	if err != nil {
		return "", err
	}
	out, err := commandOutput(ctx, exec, uname, "-s", "-m")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return "", fmt.Errorf("unexpected uname output %q", out)
	}
	system := map[string]string{"Darwin": "darwin", "Linux": "linux"}[fields[0]]
	arch := map[string]string{"arm64": "arm64", "aarch64": "arm64", "x86_64": "x64", "amd64": "x64"}[fields[1]]
	if system == "" || arch == "" {
		return "", fmt.Errorf("lua-debug bundles no interpreter for %s", strings.TrimSpace(out))
	}
	return system + "-" + arch, nil
}
