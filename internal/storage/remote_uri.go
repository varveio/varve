// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "strings"

// remoteDefaultPorts are the ports an address may leave out, by scheme.
var remoteDefaultPorts = map[string]string{
	"ftp":   "21",
	"hdfs":  "8020",
	"http":  "80",
	"https": "443",
}

// CanonicalRemoteURI is the one spelling the record holds of the address of
// a remote or import-only Filesystem, so that comparing two as text tells
// whether they are one Filesystem (api/v1/spec/api/addStorage.md). The
// scheme and host are in lowercase, the scheme's own port is left out, and
// the address does not end in "/". The rest of the path stays as given:
// its letter case, percent-encoding, dots and repeated slashes can each
// tell two sources apart, and only the source knows. Text that is no
// address is returned as it is.
func CanonicalRemoteURI(uri string) string {
	scheme, rest, found := strings.Cut(uri, "://")
	if !found {
		return uri
	}

	scheme = strings.ToLower(scheme)
	host, path, _ := strings.Cut(rest, "/")
	host = strings.ToLower(host)
	if at := strings.LastIndexByte(host, ':'); at >= 0 && !strings.HasSuffix(host, "]") {
		if port := host[at+1:]; port == "" || port == remoteDefaultPorts[scheme] {
			host = host[:at]
		}
	}
	if path = strings.TrimRight(path, "/"); path != "" || host == "" {
		path = "/" + path
	}

	return scheme + "://" + host + path
}
