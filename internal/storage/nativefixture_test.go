// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/testtemp"
)

// nativeFixturePath gives an invented mount point the host's native spelling.
func nativeFixturePath(t *testing.T, path string) string {
	t.Helper()
	return filepath.VolumeName(testtemp.ResolvedDir(t)) + filepath.FromSlash(path)
}

func nativeFixtureURI(path string) string {
	return fileuri.FromPath(path)
}

func nativeFixtureMountTops(t *testing.T) func(context.Context) ([]mounts.Top, error) {
	t.Helper()
	tops, err := localAndShareTops(t.Context())
	for i := range tops {
		tops[i].Point = nativeFixturePath(t, tops[i].Point)
	}
	return func(context.Context) ([]mounts.Top, error) { return tops, err }
}
