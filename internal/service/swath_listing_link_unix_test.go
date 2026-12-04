// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package service

import "testing"

func substituteListingFolder(t *testing.T, record *v1Record, _ *func() error, folder string) *v1Record {
	t.Helper()
	linkListingFolder(t, folder)
	return record
}
