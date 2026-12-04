// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build embedui

package ui

import (
	"embed"
	"io/fs"
)

// The bundle under dist is build output and is not committed; `make build`
// produces it and compiles with the embedui tag.
//
//go:embed all:dist
var embedded embed.FS

func embeddedAssets() (fs.FS, error) {
	return fs.Sub(embedded, "dist")
}
