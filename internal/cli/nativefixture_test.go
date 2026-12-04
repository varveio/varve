// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/varveio/varve/internal/fileuri"
)

// nativeFixturePath spells an invented absolute disk path as the CLI host does.
func nativeFixturePath(path string) string {
	if runtime.GOOS == "windows" {
		return filepath.FromSlash("C:" + path)
	}
	return path
}

// nativeFixtureURI encodes an invented disk path for a file URI operand.
func nativeFixtureURI(path string) string {
	return fileuri.FromPath(nativeFixturePath(path))
}

func nativeFixtureQuote(s string) string {
	return strconv.Quote(s)
}

func nativeFixtureOnWindows() bool {
	return runtime.GOOS == "windows"
}
