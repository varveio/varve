// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !embedui

package ui

import (
	"embed"
	"io/fs"
)

// Without the embedui tag the binary carries a placeholder page instead of the
// frontend bundle, so an ordinary `go build` needs no Node toolchain and no
// checked-in build output. The API is unaffected.
//
//go:embed placeholder
var embedded embed.FS

func embeddedAssets() (fs.FS, error) {
	return fs.Sub(embedded, "placeholder")
}
