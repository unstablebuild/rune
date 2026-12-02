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

package idepkg

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// createDirLink makes link a junction to the absolute directory target.
//
// A junction rather than a symlink: creating a symlink needs Developer Mode
// or an elevated process, a junction needs neither. Removing a junction
// leaves the directory it points at untouched.
func createDirLink(target, link string) error {
	if !filepath.IsAbs(target) {
		return fmt.Errorf("junction target %q is not absolute", target)
	}
	if err := os.Mkdir(link, 0o777); err != nil {
		return err
	}
	if err := setMountPoint(target, link); err != nil {
		_ = os.Remove(link)
		return err
	}
	return nil
}

// replaceDirLink renames newLink over link. Windows cannot rename a
// directory over another, so an existing link is moved aside first and put
// back when newLink cannot take its place: readers may briefly find link
// missing, but a failure leaves it as it was.
func replaceDirLink(newLink, link string) error {
	old := link + oldLinkSuffix
	_ = os.Remove(old)
	if err := os.Rename(link, old); err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		return os.Rename(newLink, link)
	}
	if err := os.Rename(newLink, link); err != nil {
		_ = os.Rename(old, link)
		return err
	}
	_ = os.Remove(old)
	return nil
}

func setMountPoint(target, link string) error {
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", link, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()

	buf := mountPointReparseData(target)
	var n uint32
	err = windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT,
		&buf[0], uint32(len(buf)), nil, 0, &n, nil)
	if err != nil {
		return fmt.Errorf("set reparse point on %s: %w", link, err)
	}
	return nil
}

// mountPointReparseHeader is the fixed part of the REPARSE_DATA_BUFFER of a
// junction. Offsets and lengths are in bytes into the path buffer that
// follows it.
type mountPointReparseHeader struct {
	Tag                  uint32
	DataLength           uint16 // bytes after Reserved
	Reserved             uint16
	SubstituteNameOffset uint16
	SubstituteNameLength uint16
	PrintNameOffset      uint16
	PrintNameLength      uint16
}

// mountPointReparseData encodes the REPARSE_DATA_BUFFER of a junction to
// target: its NT path as the substitute name and target as the print name,
// each followed by a NUL that the lengths leave out.
func mountPointReparseData(target string) []byte {
	substituteName := utf16.Encode([]rune(`\??\` + target))
	printName := utf16.Encode([]rune(target))
	path := make([]uint16, 0, len(substituteName)+len(printName)+2)
	path = append(path, substituteName...)
	path = append(path, 0)
	path = append(path, printName...)
	path = append(path, 0)

	const offsetsLen = 8 // the four offset and length fields
	header := mountPointReparseHeader{
		Tag:                  windows.IO_REPARSE_TAG_MOUNT_POINT,
		DataLength:           uint16(offsetsLen + 2*len(path)),
		SubstituteNameOffset: 0,
		SubstituteNameLength: uint16(2 * len(substituteName)),
		PrintNameOffset:      uint16(2 * (len(substituteName) + 1)),
		PrintNameLength:      uint16(2 * len(printName)),
	}
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, header)
	_ = binary.Write(&buf, binary.LittleEndian, path)
	return buf.Bytes()
}
