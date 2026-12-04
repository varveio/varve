// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/varveio/varve/internal/mounts"
)

func fixtureNativeMounts(points ...string) func(context.Context, string) (mounts.Location, error) {
	return func(_ context.Context, directory string) (mounts.Location, error) {
		var found mounts.Location
		for _, point := range points {
			relative, err := filepath.Rel(point, directory)
			if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				continue
			}
			if len(point) <= len(found.Point) {
				continue
			}
			if relative == "." {
				relative = ""
			}
			found = mounts.Location{Point: point, Path: filepath.ToSlash(relative)}
		}
		if found.Point == "" {
			return mounts.Location{}, errors.New("no mount")
		}

		return found, nil
	}
}
