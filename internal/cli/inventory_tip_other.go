// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package cli

import (
	"io"
	"os"
)

// sameTerminal compares device identity because each stream may have its own descriptor.
func sameTerminal(stdout, stderr io.Writer) bool {
	out, outOK := stdout.(*os.File)
	errFile, errOK := stderr.(*os.File)
	if !outOK || !errOK {
		return false
	}
	outInfo, outErr := out.Stat()
	errInfo, errErr := errFile.Stat()
	return outErr == nil && errErr == nil && os.SameFile(outInfo, errInfo)
}
