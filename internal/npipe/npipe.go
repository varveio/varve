// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package npipe is the Windows named pipe that serves the local API: the
// endpoint npipe:///NAME, a listener only the current account can open,
// and a dial that trusts a pipe only when the current account owns it.
// Only its Windows files import go-winio.
package npipe

import (
	"strings"
	"unicode/utf8"
)

const (
	scheme        = "npipe:///"
	maxNameLength = 200
)

// Path returns \\.\pipe\NAME for the endpoint npipe:///NAME, and false for
// any other spelling. NAME is 1 to 200 ASCII letters, digits, hyphens or
// underscores, so a host, a nested name, an escape, a query or a fragment
// is refused and no other path is ever built.
func Path(endpoint string) (string, bool) {
	name, ok := strings.CutPrefix(endpoint, scheme)
	if !ok || name == "" || len(name) > maxNameLength || strings.ContainsFunc(name, notNameRune) {
		return "", false
	}

	return `\\.\pipe\` + name, true
}

func notNameRune(r rune) bool {
	switch {
	case r >= utf8.RuneSelf:
		return true
	case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9', r == '-', r == '_':
		return false
	default:
		return true
	}
}
