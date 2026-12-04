// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

func createTokenForTest(home, _ string) error {
	directory, user, err := openTokenHome(home)
	if err != nil {
		return err
	}
	defer directory.Close()
	return publishWindowsToken(directory, user)
}
