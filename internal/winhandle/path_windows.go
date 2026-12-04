// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package winhandle

import (
	"strings"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/fileuri"
)

// The volume name forms GetFinalPathNameByHandle can report a path in, for
// the flags argument of FinalPath. The system headers call them
// VOLUME_NAME_DOS and VOLUME_NAME_GUID.
const (
	// VolumeNameDOS reports the path from its drive letter or UNC share.
	VolumeNameDOS uint32 = 0x0
	// VolumeNameGUID reports the path from its volume's GUID name.
	VolumeNameGUID uint32 = 0x1
)

// Prefix says what FinalPath does with the \\?\ prefix the system writes.
type Prefix int

const (
	// KeepPrefix returns the path as the system writes it, for example
	// \\?\C:\work or \\?\UNC\server\share\work. Such a path passes through
	// Win32 calls without being parsed again.
	KeepPrefix Prefix = iota
	// StripPrefix returns a drive or UNC path in its ordinary spelling, for
	// example C:\work or \\server\share\work. A path that has no such
	// spelling, such as one from a volume GUID name, keeps its prefix.
	StripPrefix
)

// FinalPath returns the path the system reports for the open handle, in the
// form flags selects, with its \\?\ prefix kept or stripped as prefix says.
// The buffer grows as the path needs, so a path longer than MAX_PATH is
// returned whole. An error is the system's.
func FinalPath(handle windows.Handle, flags uint32, prefix Prefix) (string, error) {
	return finalPath(handle, flags, prefix, windows.MAX_PATH)
}

// finalPath is FinalPath starting from a buffer of size code units.
func finalPath(handle windows.Handle, flags uint32, prefix Prefix, size int) (string, error) {
	buffer := make([]uint16, max(size, 1))
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), flags)
		if err != nil {
			return "", err
		}
		if int(n) < len(buffer) {
			path := windows.UTF16ToString(buffer[:n])
			if prefix == StripPrefix {
				path = stripPrefix(path)
			}
			return path, nil
		}

		// n is the size the path needs, its terminating NUL included. Grow
		// by at least one so a path that changes length cannot stall us.
		buffer = make([]uint16, max(int(n), len(buffer)+1))
	}
}

// stripPrefix spells a \\?\ drive or UNC path in its ordinary form and
// leaves any other path as it is.
func stripPrefix(path string) string {
	if share, ok := strings.CutPrefix(path, `\\?\UNC\`); ok {
		return `\\` + share
	}
	if drive, ok := strings.CutPrefix(path, `\\?\`); ok &&
		len(drive) >= 3 && fileuri.IsDriveLetter(drive[0]) && drive[1] == ':' && drive[2] == '\\' {
		return drive
	}

	return path
}

// SplitVolumeGUIDPath splits a volume GUID path, \\?\Volume{GUID}\rest or
// its NT spelling \??\Volume{GUID}\rest, into the volume's root in the Win32
// spelling, \\?\Volume{GUID}\, and the rest after that root, "" for the
// root itself. It refuses a GUID that is not 8-4-4-4-12 hexadecimal digits
// and a volume name without the backslash that ends its root.
func SplitVolumeGUIDPath(path string) (volume, rest string, ok bool) {
	tail, ok := strings.CutPrefix(path, `\\?\`)
	if !ok {
		tail, ok = strings.CutPrefix(path, `\??\`)
	}
	if !ok {
		return "", "", false
	}
	tail, ok = strings.CutPrefix(tail, "Volume{")
	if !ok {
		return "", "", false
	}
	guid, rest, ok := strings.Cut(tail, `}\`)
	if !ok || !validGUID(guid) {
		return "", "", false
	}

	return `\\?\Volume{` + guid + `}\`, rest, true
}

// validGUID reports whether guid is spelled as 8-4-4-4-12 hexadecimal
// digits, the form a volume GUID name has between its braces.
func validGUID(guid string) bool {
	if len(guid) != 36 {
		return false
	}
	for i := range len(guid) {
		c := guid[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
				return false
			}
		}
	}

	return true
}
