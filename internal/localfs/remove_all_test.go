// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

// TestRemoveAllReadsAFolderInBatches removes folders with more in them than one
// batch, which only the package can tell the size of. What cannot be removed is
// the error, and stays alone.
func TestRemoveAllReadsAFolderInBatches(t *testing.T) {
	for _, test := range []struct {
		name  string
		stuck bool
	}{
		{"all of it can be removed", false},
		{"a folder in it cannot be emptied", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.stuck && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("no folder's mode refuses this account a removal")
			}
			path := t.TempDir()
			one := filepath.Join(path, "one")
			for _, in := range []string{one, filepath.Join(one, "in"), filepath.Join(one, "stuck")} {
				if err := os.Mkdir(in, 0o700); err != nil {
					t.Fatal(err)
				}
				for i := range 2*removeBatch + 1 {
					if err := os.WriteFile(filepath.Join(in, strconv.Itoa(i)), nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if test.stuck {
				stuck := filepath.Join(one, "stuck")
				if err := os.Chmod(stuck, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(stuck, 0o700) })
			}
			top, err := OpenFolder(path)
			if err != nil {
				t.Fatal(err)
			}
			defer top.Close()

			err = top.RemoveAll("one")
			if !test.stuck {
				if _, there := os.Lstat(one); err != nil || !errors.Is(there, fs.ErrNotExist) {
					t.Fatalf("RemoveAll = %v, and the folder is there: %v", err, there)
				}
				return
			}
			if !errors.Is(err, fs.ErrPermission) {
				t.Errorf("RemoveAll = %v, want ErrPermission", err)
			}
			left, err := os.ReadDir(one)
			if err != nil || len(left) != 1 || left[0].Name() != "stuck" {
				t.Errorf("the folder holds %v, %v, want stuck alone", left, err)
			}
			if kept, err := os.ReadDir(filepath.Join(one, "stuck")); err != nil || len(kept) != 2*removeBatch+1 {
				t.Errorf("stuck holds %d names, %v, want %d", len(kept), err, 2*removeBatch+1)
			}
		})
	}
}
