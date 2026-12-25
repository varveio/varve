// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/fileuri"
)

// SupportsLiveFilesystem reports whether this GOOS supports live Filesystem access.
func SupportsLiveFilesystem() bool {
	return runtime.GOOS == "linux" || runtime.GOOS == "darwin" || NativeWindows
}

// ValidMachinePath reports whether value is an absolute path on a machine:
// "/" alone, or "/" followed by components that are neither empty, "." nor
// "..", with no terminal slash, no NUL and valid UTF-8.
func ValidMachinePath(value string) bool {
	if value == "/" {
		return true
	}
	if !strings.HasPrefix(value, "/") || !utf8.ValidString(value) {
		return false
	}

	return validMachineBytes(value)
}

// MachinePath writes an absolute native path in the named machine's
// scope spelling. An invalid path is left for the scope validator.
func MachinePath(value string, windows bool) string {
	if windows {
		if path, ok := machineScopePath(value, true); ok {
			return path
		}
	}
	return value
}

func machineScopePath(value string, windows bool) (string, bool) {
	if windows {
		slashed := strings.ReplaceAll(value, "\\", "/")
		if share, ok := strings.CutPrefix(slashed, "//"); ok {
			host, rest, _ := strings.Cut(share, "/")
			if !fileuri.ValidUNC(host, rest) {
				return "", false
			}
			return shareMachinePath(host, rest)
		}
	}

	if windows && fileuri.IsWindowsAbsoluteDrive(value) {
		tail := value[3:]
		if !fileuri.ValidWindowsComponents(tail) {
			return "", false
		}
		parts := fileuri.WindowsComponents(tail)
		value = "/" + value[:2]
		if len(parts) != 0 {
			value += "/" + strings.Join(parts, "/")
		}
	}
	if !ValidMachinePath(value) {
		return "", false
	}
	if windows && len(value) >= 3 && fileuri.IsDriveLetter(value[1]) && value[2] == ':' &&
		(len(value) == 3 || value[3] == '/') {
		value = "/" + strings.ToUpper(value[1:2]) + value[2:]
	}

	return value, true
}

// validMachineBytes reports whether value has the component grammar of an
// absolute path on a machine, whatever its encoding: a locator may name a
// folder whose name is not UTF-8.
func validMachineBytes(value string) bool {
	if value == "/" {
		return true
	}

	return strings.HasPrefix(value, "/") && ValidFilesystemBytes(value[1:])
}

// MachineRelative reports whether path lies at or below base, both valid
// machine paths, comparing whole components as exact bytes, and returns path
// relative to base, which is "" when the two are equal.
func MachineRelative(base, path string) (string, bool) {
	switch {
	case base == "/":
		return strings.TrimPrefix(path, "/"), true
	case path == base:
		return "", true
	case strings.HasPrefix(path, base+"/"):
		return path[len(base)+1:], true
	}

	return "", false
}

// shareMachinePath spells a UNC volume as its server and share components
// followed by the path within the share. Windows folds the volume's case.
func shareMachinePath(host, rest string) (string, bool) {
	share, tail, _ := strings.Cut(rest, "/")
	path := "/" + fileuri.FoldVolume(host+"/"+share)
	if tail = strings.TrimRight(tail, "/"); tail != "" {
		path += "/" + tail
	}
	return path, ValidMachinePath(path)
}

// windowsTree is path, a Windows path as a machine scope spells it, with its
// drive in upper case, or its server and share as fileuri.FoldVolume has
// them.
func windowsTree(path string) string {
	parts := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 3)
	if len(parts[0]) == 2 && fileuri.HasWindowsDrive(parts[0]) {
		parts[0] = strings.ToUpper(parts[0])
	} else {
		for index := range min(len(parts), 2) {
			parts[index] = fileuri.FoldVolume(parts[index])
		}
	}

	return "/" + strings.Join(parts, "/")
}

// joinMachine joins a relative Filesystem path to an absolute machine path.
func joinMachine(base, relative string) string {
	switch {
	case relative == "":
		return base
	case base == "/":
		return "/" + relative
	default:
		return base + "/" + relative
	}
}
