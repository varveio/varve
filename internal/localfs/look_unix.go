// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import "context"

func (look nativeLook) diskSpelling(_ context.Context, folder directory, part string, info fileMetadata) string {
	return diskSpelling(look, folder, part, info)
}

// names lists a folder the look holds open for search only, by opening it
// again for reading, which needs permission to list it.
func (nativeLook) names(folder directory) ([]string, error) {
	listing, err := openDirectoryAt(int(folder.Fd()), ".")
	if err != nil {
		return nil, err
	}
	defer listing.Close()

	return listing.Readdirnames(-1)
}
