// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !unix && !windows

package listingread

func isDiskFull(error) bool {
	return false
}
