// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package fileuri

import (
	"net/url"
	"strings"
)

// DecodeUNC decodes a hosted file URL into its server and slash-separated
// path within that server, beginning with the share name.
func DecodeUNC(u *url.URL) (host, sharePath string, ok bool) {
	if u.Scheme != "file" || u.Opaque != "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		strings.ContainsRune(u.Path, '\\') || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
		return "", "", false
	}
	sharePath, ok = strings.CutPrefix(u.Path, "/")
	if !ok || !ValidUNC(u.Host, sharePath) {
		return "", "", false
	}

	return u.Host, sharePath, true
}

// ValidUNC reports whether host and sharePath name an ordinary UNC server
// and share, with optional slash-separated components after the share.
func ValidUNC(host, sharePath string) bool {
	share, _, _ := strings.Cut(sharePath, "/")

	return validUNCName(host) && validUNCName(share) &&
		ValidWindowsComponents(host+"/"+sharePath)
}

func validUNCName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\:?#@\x00")
}
