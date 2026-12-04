// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"os"
	"strings"

	swathlocal "github.com/varveio/swath/source/local"
	"golang.org/x/sys/windows"
)

// diskSpelling reads the name the folder stores for component from a
// handle to the same entry the look checked (local.StoredName). If a
// rename changes the name beyond case, keep it as given.
func (nativeLook) diskSpelling(ctx context.Context, folder directory, component string, info fileMetadata) string {
	handle, err := openRelative(int(folder.Fd()), component, 0, windows.FILE_OPEN, 0)
	if err != nil {
		return component
	}
	entry := os.NewFile(uintptr(handle), component)
	defer entry.Close()

	opened, err := statFile(int(handle))
	if err != nil || !sameEntry(info, opened) || info.Mode != opened.Mode {
		return component
	}

	name, err := swathlocal.StoredName(ctx, entry)
	if err != nil || !strings.EqualFold(component, name) {
		return component
	}
	return name
}
