// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package fileuri

import "strings"

// ValidWindowsPath checks the original spelling and its uncleaned volume and
// remainder, before cleaning can discard an ambiguous component.
func ValidWindowsPath(path, volume, remainder string) bool {
	return !strings.HasPrefix(slashed(path), "/??/") &&
		(!strings.HasPrefix(volume, `\\`) || validWindowsShare(volume)) &&
		ValidWindowsComponents(remainder)
}

// ValidWindowsComponents checks uncleaned Windows path components after
// the volume. Navigation is allowed, but names that Win32 could interpret
// as devices, streams or a different spelling are refused.
func ValidWindowsComponents(path string) bool {
	for component := range strings.FieldsFuncSeq(path, IsWindowsSeparator) {
		if component == "." || component == ".." {
			continue
		}
		if strings.ContainsAny(component, `:*?"<>|`) || strings.IndexFunc(component, func(r rune) bool { return r < 32 }) >= 0 || strings.HasSuffix(component, " ") || strings.HasSuffix(component, ".") {
			return false
		}

		base, _, _ := strings.Cut(component, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if digit, ok := strings.CutPrefix(base, "COM"); ok && reservedDeviceDigit(digit) {
			return false
		}
		if digit, ok := strings.CutPrefix(base, "LPT"); ok && reservedDeviceDigit(digit) {
			return false
		}
	}

	return true
}

func reservedDeviceDigit(digit string) bool {
	switch digit {
	case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
		return true
	default:
		return false
	}
}

// validWindowsShare reports whether volume names an ordinary UNC server
// and share, excluding Windows device namespaces, by the same rule as a
// file URI's authority and share.
func validWindowsShare(volume string) bool {
	tail, ok := strings.CutPrefix(slashed(volume), "//")
	if !ok {
		return false
	}
	host, share, ok := strings.Cut(tail, "/")

	return ok && !strings.Contains(share, "/") && ValidUNC(host, share)
}

// slashed spells a Windows path with forward slashes on any host, unlike
// filepath.ToSlash, which changes nothing outside Windows.
func slashed(path string) string {
	return strings.ReplaceAll(path, `\`, "/")
}
