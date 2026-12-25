// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/fileuri"
)

// machinePath is an absolute path on some machine. How the path begins, and
// never the machine this program runs on, says whether it is a Windows path
// (api/v1/spec/api/addStorage.md, The path on another machine): one with a
// drive or with a server and share. Any other is a POSIX path.
type machinePath struct {
	drive         string // "D:", upper-cased
	server, share string
	rest          string // the components after the volume or "/", joined by "/"
}

// MachinePathLocators reads path, an absolute path as its machine spells
// it, and returns the locator that identifies it on that machine and the
// locator that keeps its spelling. The two differ only in the case of a
// network share's server and share. It reports false for a path outside
// the accepted forms.
func MachinePathLocators(path string) (current, declared string, ok bool) {
	parsed, ok := parseMachinePath(path)
	if !ok {
		return "", "", false
	}

	return parsed.folded().locator(), parsed.locator(), true
}

// LocatorNativePath is the absolute path a file: locator names as its
// machine spells it: C:\data, \\server\share\data or /data. own says that
// the machine is the record's own, which this program runs on. A share's
// root keeps the locator's terminal separator. It reports false for a
// locator with no such path.
func LocatorNativePath(locator string, own bool) (string, bool) {
	parsed, ok := parseMachineLocator(locator, own)
	if !ok {
		return "", false
	}

	path := parsed.native()
	if parsed.server != "" && parsed.rest == "" && strings.HasSuffix(locator, "/") {
		path += `\`
	}
	return path, true
}

// RecordedMachinePath is the path of a Filesystem recorded at current, as
// its machine spells it: a network share's server and share in the case
// declared, the locator the Filesystem was added by, gives them.
func RecordedMachinePath(declared, current string, own bool) (string, bool) {
	first, ok := parseMachineLocator(declared, own)
	now, recorded := parseMachineLocator(current, own)
	if ok && recorded && first.server != "" && first.folded() == now.folded() {
		return LocatorNativePath(declared, own)
	}

	return LocatorNativePath(current, own)
}

func parseMachinePath(path string) (machinePath, bool) {
	if !utf8.ValidString(path) {
		return machinePath{}, false
	}

	switch {
	case strings.HasPrefix(path, `\\`), strings.HasPrefix(path, "//"):
		server, tail, _ := strings.Cut(strings.ReplaceAll(path[2:], `\`, "/"), "/")
		share, rest, _ := strings.Cut(tail, "/")
		rest, ok := windowsRest(rest)
		if !ok || !validShare(server, share) {
			return machinePath{}, false
		}
		return machinePath{server: server, share: share, rest: rest}, true

	case fileuri.IsWindowsAbsoluteDrive(path):
		rest, ok := windowsRest(strings.ReplaceAll(path[3:], `\`, "/"))
		if !ok {
			return machinePath{}, false
		}
		return machinePath{drive: strings.ToUpper(path[:2]), rest: rest}, true

	case strings.HasPrefix(path, "/") && ValidFilesystemBytes(path[1:]):
		return machinePath{rest: path[1:]}, true
	}

	return machinePath{}, false
}

// windowsRest checks what follows a Windows volume and its separator,
// slash-separated, and drops one separator at its end.
func windowsRest(rest string) (string, bool) {
	if rest != "/" {
		rest = strings.TrimSuffix(rest, "/")
	}

	return rest, ValidFilesystemBytes(rest) && fileuri.ValidWindowsComponents(rest)
}

func validShare(server, share string) bool {
	return !strings.Contains(share, "/") && fileuri.ValidUNC(server, share)
}

// LocatorSpellings lists the locators the record can hold another machine's
// Filesystem at current by, current first: a drive was once recorded with
// its letter as it was typed, and the letter's case does not matter.
func LocatorSpellings(current string) []string {
	letter, ok := strings.CutPrefix(current, "file:///")
	if ok && fileuri.HasWindowsDrive(letter) && (len(letter) == 2 || letter[2] == '/') {
		return []string{current, "file:///" + strings.ToLower(letter[:1]) + letter[1:]}
	}

	return []string{current}
}

// parseMachineLocator reads a locator of the record's own machine by the
// grammar of the system this program runs on, and any other by how it
// begins.
func parseMachineLocator(locator string, own bool) (machinePath, bool) {
	if own {
		return parseOwnLocator(locator)
	}
	if hosted, ok := strings.CutPrefix(locator, "file://"); ok && !strings.HasPrefix(hosted, "/") {
		return parseShareLocator(hosted)
	}

	parsed, err := url.Parse(locator)
	if err != nil {
		return machinePath{}, false
	}
	posix, ok := posixLocatorPath(parsed)
	if !ok {
		return machinePath{}, false
	}
	path := "/" + posix.rest

	// A POSIX path whose first component is a drive has an escaped colon
	// (fileuri.FromPOSIXPath).
	escaped := strings.TrimPrefix(parsed.EscapedPath(), "/")
	if fileuri.HasWindowsDrive(escaped) && (len(escaped) == 2 || escaped[2] == '/') &&
		!strings.Contains(strings.ToLower(escaped), "%2f") && !strings.Contains(path, `\`) {
		if rest := strings.TrimPrefix(path[3:], "/"); fileuri.ValidWindowsComponents(rest) {
			return machinePath{drive: strings.ToUpper(path[1:3]), rest: rest}, true
		}
	}

	return posix, true
}

// parseOwnLocator reads a locator as fileuri does on this system, where
// only Windows reads a path other than the locator's own.
func parseOwnLocator(locator string) (machinePath, bool) {
	parsed, err := url.Parse(locator)
	if err != nil {
		return machinePath{}, false
	}
	if native, ok := fileuri.NativePath(parsed); ok && native != parsed.Path {
		if path, ok := parseMachinePath(native); ok {
			return path, true
		}
	}

	return posixLocatorPath(parsed)
}

// posixLocatorPath reads a locator that names no server as a POSIX path.
func posixLocatorPath(parsed *url.URL) (machinePath, bool) {
	if parsed.Scheme != "file" || parsed.Opaque != "" || parsed.Host != "" || parsed.User != nil {
		return machinePath{}, false
	}
	path := parsed.Path
	if path != "/" {
		path = strings.TrimSuffix(path, "/")
	}
	if !validMachineBytes(path) {
		return machinePath{}, false
	}

	return machinePath{rest: path[1:]}, true
}

// parseShareLocator reads what follows file:// in the locator of a network
// share. It reads text, since net/url refuses an escaped space in a host.
func parseShareLocator(hosted string) (machinePath, bool) {
	decoded, err := url.PathUnescape(hosted)
	if err != nil || strings.ContainsAny(hosted, "?#") || strings.Contains(decoded, `\`) ||
		strings.Contains(strings.ToLower(hosted), "%2f") {
		return machinePath{}, false
	}
	server, tail, _ := strings.Cut(decoded, "/")
	share, rest, _ := strings.Cut(tail, "/")
	rest, ok := windowsRest(rest)
	if !ok || !validShare(server, share) || !utf8.ValidString(decoded) {
		return machinePath{}, false
	}

	return machinePath{server: server, share: share, rest: rest}, true
}

// folded is path with its server and share as fileuri.FoldVolume spells
// them, which Windows compares without regard to case.
func (path machinePath) folded() machinePath {
	path.server, path.share = fileuri.FoldVolume(path.server), fileuri.FoldVolume(path.share)
	return path
}

func (path machinePath) windows() bool {
	return path.drive != "" || path.server != ""
}

// native is path as its machine spells it.
func (path machinePath) native() string {
	rest := fileuri.BackslashPath(path.rest)
	switch {
	case path.drive != "":
		return path.drive + `\` + rest
	case path.server == "":
		return "/" + path.rest
	case rest == "":
		return `\\` + path.server + `\` + path.share
	default:
		return `\\` + path.server + `\` + path.share + `\` + rest
	}
}

// tree is path as a machine scope spells it: slash-separated, a drive as /D:
// and a network share as its server and share in lower case.
func (path machinePath) tree() string {
	volume := path.drive
	if path.server != "" {
		folded := path.folded()
		volume = folded.server + "/" + folded.share
	}

	return "/" + joinRelative(volume, path.rest)
}

// locator is path as a file: locator. A drive's root has no slash at its
// end, as the record has always kept another machine's /D:.
func (path machinePath) locator() string {
	switch {
	case path.drive != "":
		return (&url.URL{Scheme: "file", Path: "/" + joinRelative(path.drive, path.rest)}).String()
	case path.server != "":
		tail := url.URL{Path: "/" + joinRelative(path.share, path.rest)}
		return "file://" + url.PathEscape(path.server) + tail.EscapedPath()
	default:
		return fileuri.FromPOSIXPath("/" + path.rest)
	}
}
