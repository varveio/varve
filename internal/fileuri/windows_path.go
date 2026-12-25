// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package fileuri

import "strings"

// WindowsVolume splits path into its volume and what follows it. A
// drive's letter is upper-cased; a share keeps its spelling. A path with
// no volume has the volume "".
func WindowsVolume(path string) (string, string) {
	if HasWindowsDrive(path) {
		return strings.ToUpper(path[:1]) + ":", path[2:]
	}
	if len(path) < 2 || !IsWindowsSeparator(rune(path[0])) || !IsWindowsSeparator(rune(path[1])) {
		return "", path
	}

	parts := WindowsComponents(path)
	if len(parts) < 2 {
		return "", path
	}
	share := `\\` + parts[0] + `\` + parts[1]

	return share, strings.Join(parts[2:], `\`)
}

// HasWindowsVolume reports whether path begins with a drive or a share,
// which is how a Windows machine's path is told from a POSIX one.
func HasWindowsVolume(path string) bool {
	volume, _ := WindowsVolume(path)
	return volume != ""
}

// IsWindowsAbsolute reports whether path names one folder whatever the
// working directory: a share, or a drive followed by a separator.
func IsWindowsAbsolute(path string) bool {
	if IsWindowsAbsoluteDrive(path) {
		return true
	}
	volume, _ := WindowsVolume(path)
	return strings.HasPrefix(volume, "\\\\")
}

// CleanWindowsPath cleans an absolute Windows path as text: its volume,
// then its components joined by `\`, with ".", ".." and empty components
// removed. ".." never climbs above the volume.
func CleanWindowsPath(path string) string {
	volume, rest := WindowsVolume(path)

	var kept []string
	for _, component := range WindowsComponents(rest) {
		switch component {
		case ".":
		case "..":
			if len(kept) > 0 {
				kept = kept[:len(kept)-1]
			}
		default:
			kept = append(kept, component)
		}
	}

	return volume + `\` + strings.Join(kept, `\`)
}

// WindowsComponents splits path on Windows separators, ignoring empty components.
func WindowsComponents(path string) []string {
	return strings.FieldsFunc(path, IsWindowsSeparator)
}

// FoldVolume spells the ASCII letters of a Windows volume, or of a server or
// share in it, in lower case. Two are one when these are equal: case does
// not matter for those letters alone.
func FoldVolume(volume string) string {
	return strings.Map(func(letter rune) rune {
		if letter >= 'A' && letter <= 'Z' {
			return letter + ('a' - 'A')
		}
		return letter
	}, volume)
}
