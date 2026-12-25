// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package cli

import "os"

const windowsTargetGrammar = false

func pathJunction(string, os.FileMode) bool {
	return false
}
