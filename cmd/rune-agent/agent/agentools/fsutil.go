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

package agentools

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/unstablebuild/rune-go-sdk/api/workspaceapi"
)

func readFile(wfs workspaceapi.FileSystem, path string) ([]byte, error) {
	f, err := wfs.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

func writeFile(wfs workspaceapi.FileSystem, path string, data []byte, perm os.FileMode) error {
	f, err := wfs.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// DirFS returns the directory root of a workspace file system as an fs.FS
// that can also read directories.
func DirFS(wfs workspaceapi.FileSystem, root string) fs.ReadDirFS {
	return dirFS{fs: wfs, root: root}
}

type dirFS struct {
	fs   workspaceapi.FileSystem
	root string
}

func (d dirFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return d.fs.OpenFile(filepath.Join(d.root, filepath.FromSlash(name)), os.O_RDONLY, 0)
}

func (d dirFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	return d.fs.ReadDir(filepath.Join(d.root, filepath.FromSlash(name)))
}
