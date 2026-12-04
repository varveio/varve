// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"os"
	"path/filepath"
)

// renameHeldFixture uses a rooted rename, which on Windows can replace
// a file whose readers share delete access.
func renameHeldFixture(from, to string) error {
	for dir := filepath.Dir(from); ; dir = filepath.Dir(dir) {
		target, err := filepath.Rel(dir, to)
		if err == nil && filepath.IsLocal(target) {
			source, err := filepath.Rel(dir, from)
			if err != nil {
				return err
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				return err
			}
			defer root.Close()
			return root.Rename(source, target)
		}
		if filepath.Dir(dir) == dir {
			return fmt.Errorf("no common parent for %q and %q", from, to)
		}
	}
}
