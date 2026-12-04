// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import "testing"

func substituteListingFolder(t *testing.T, record *v1Record, closeRecord *func() error, folder string) *v1Record {
	t.Helper()

	// Windows denies the rename while the record holds the listing open.
	closeListing := *closeRecord
	*closeRecord = nil
	if err := closeListing(); err != nil {
		t.Fatal(err)
	}
	linkListingFolder(t, folder)
	return openV1RecordAt(t, record.home)
}
