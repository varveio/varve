// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "os"

const windowsTargetGrammar = true

func pathJunction(path string, mode os.FileMode) bool {
	if mode&os.ModeIrregular == 0 {
		return false
	}

	// Lstat can report a junction as irregular. Readlink recognizes its
	// reparse tag without opening the junction's destination.
	_, err := os.Readlink(path)
	return err == nil
}
