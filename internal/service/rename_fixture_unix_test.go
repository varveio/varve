// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package service

import "testing"

func recordForHomeSwap(t *testing.T) (*v1Record, Home, string) {
	t.Helper()
	return openRecordInside(t)
}
