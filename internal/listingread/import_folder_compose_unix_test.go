// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestImportOfASpecialFile imports a listing with a named pipe that nothing
// writes to, which a plain open waits on, in the place of one of its files.
func TestImportOfASpecialFile(t *testing.T) {
	record := openV1Record(t)
	bucket := swathtest.StorageIDOf(t, record.SwathTestBucket(t, "fixture-bucket"))
	for _, name := range []string{"manifest.json", "data/part-00000.parquet"} {
		directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
		path := filepath.Join(directory, name)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		record.AssertImportRefused(t, bucket, directory, "not_a_regular_file")
	}
}
