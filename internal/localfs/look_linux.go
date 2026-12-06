// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package localfs

import (
	"context"
	"errors"
	"io"
)

func (look nativeLook) diskSpelling(ctx context.Context, folder directory, part string, info fileMetadata) string {
	return diskSpelling(ctx, look, folder, part, info)
}

// eachName reads a folder the look holds open for search only, by opening
// it again for reading, a few names at a time, which needs permission to
// list it.
func (nativeLook) eachName(ctx context.Context, folder directory, yield func(string) bool) error {
	listing, err := openDirectoryAt(int(folder.Fd()), ".")
	if err != nil {
		return err
	}
	defer listing.Close()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		names, err := listing.Readdirnames(256)
		for _, name := range names {
			if !yield(name) {
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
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
