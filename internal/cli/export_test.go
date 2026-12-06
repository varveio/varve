// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "context"

// UseSpellPath makes spell stand for the disk that spells a path inside a
// Filesystem (localfs.SpellPath) until restore is called.
func UseSpellPath(spell func(ctx context.Context, root, filesystemID, path string) string) (restore func()) {
	previous := spellPath
	spellPath = spell
	return func() { spellPath = previous }
}
