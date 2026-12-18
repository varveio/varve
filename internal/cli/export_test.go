// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
)

// UseSpellPath makes spell stand for the disk that spells a path inside a
// Filesystem (localfs.SpellPath) until restore is called.
func UseSpellPath(spell func(ctx context.Context, root, filesystemID, path string) string) (restore func()) {
	previous := spellPath
	spellPath = spell
	return func() { spellPath = previous }
}

// UseTerminal makes the command line take standard output for a terminal
// of width columns and height lines until restore is called.
func UseTerminal(width, height int) (restore func()) {
	previous := readScreen
	readScreen = func(io.Writer, io.Writer) screen {
		return screen{width: width, height: height, outTerminal: true}
	}
	return func() { readScreen = previous }
}
