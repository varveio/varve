// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package loopback

func createTokenForTest(home, path string) error {
	return createToken(home, path)
}
