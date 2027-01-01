// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"

	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storagepath"
)

// pathMap is VARVE_PATH_MAP (api/v1/spec/cli/the-path-map.md): folders
// of this machine that the record knows under another address. It is
// read by the client, sent nowhere and written nowhere.
type pathMap []pathMapEntry

// pathMapEntry is one LOCAL=TARGET.
type pathMapEntry struct {
	local  string
	target string
}

// parsePathMap reads the value of VARVE_PATH_MAP: entries separated by
// ",", each LOCAL=TARGET split at its first "=". An entry without "=", a
// LOCAL that is not absolute or is given twice, or a TARGET that is not
// HEAD:REST is a mistake of the command line.
func parsePathMap(g grammar, value string) (pathMap, error) {
	if value == "" {
		return nil, nil
	}

	var entries pathMap
	for _, text := range strings.Split(value, ",") {
		local, target, found := strings.Cut(text, "=")
		if !found {
			return nil, mistakef("VARVE_PATH_MAP: %q has no =", displayOperand(text))
		}
		if !g.isAbsolute(local) {
			return nil, mistakef("VARVE_PATH_MAP: %q is not an absolute path", displayPart(text, local))
		}
		local, err := g.absolute(local)
		if err != nil {
			return nil, err
		}
		if entries.has(local) {
			return nil, mistakef("VARVE_PATH_MAP: %s is given twice", displayPath(local))
		}

		typed, err := g.read(target)
		if err != nil || typed.form != formHeadRest {
			return nil, mistakef("VARVE_PATH_MAP: %q is not a HEAD:REST target", displayOperand(target))
		}
		entries = append(entries, pathMapEntry{local: local, target: target})
	}

	return entries, nil
}

// has reports whether local is the LOCAL of an entry: the same folder as
// containment compares them, so on Windows a drive or a share in another
// case is the same.
func (m pathMap) has(local string) bool {
	for _, entry := range m {
		if rest, ok := under(entry.local, local); ok && rest == "" {
			return true
		}
	}

	return false
}

// apply maps an absolute path on this machine. The LOCAL of the most
// components that holds the path wins; the rest of the path is joined to
// its TARGET by "/", or by nothing when TARGET ends in ":" or "/". It
// reports false when no entry holds the path.
func (m pathMap) apply(path string) (string, bool) {
	best, bestDepth := -1, -1
	for i, entry := range m {
		if _, ok := under(entry.local, path); ok {
			if depth := components(entry.local); depth > bestDepth {
				best, bestDepth = i, depth
			}
		}
	}
	if best < 0 {
		return "", false
	}

	entry := m[best]
	rest, _ := under(entry.local, path)
	switch {
	case rest == "":
		return entry.target, true
	case strings.HasSuffix(entry.target, ":"), strings.HasSuffix(entry.target, "/"):
		return entry.target + rest, true
	default:
		return entry.target + "/" + rest, true
	}
}

// under reports whether path is base or under it by whole components, and
// what follows base, joined by "/". Both are clean and absolute; a base
// with a drive or a share is a Windows machine's path.
func under(base, path string) (string, bool) {
	if fileuri.HasWindowsVolume(base) {
		return storagepath.WindowsRelative(base, path)
	}
	if base == "/" && strings.HasPrefix(path, "/") {
		return strings.TrimPrefix(path, "/"), true
	}
	if path == base {
		return "", true
	}
	if rest, found := strings.CutPrefix(path, base+"/"); found {
		return rest, true
	}

	return "", false
}

// components is the depth of a clean absolute path: a POSIX path's
// components between "/", or a Windows path's volume and its components.
func components(path string) int {
	if fileuri.HasWindowsVolume(path) {
		_, rest := fileuri.WindowsVolume(path)
		return 1 + len(fileuri.WindowsComponents(rest))
	}

	return len(strings.FieldsFunc(path, func(r rune) bool { return r == '/' }))
}
