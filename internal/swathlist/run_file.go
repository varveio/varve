// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/varveio/varve/internal/localfs"
)

// The most bytes this package reads of each file a listing child writes.
// A swath report and progress sample are a few KiB; a manifest's limit is
// SeekParquet's default (seekparquet.Limits.ManifestBytes).
const (
	reportLimit   = 1 << 20
	progressLimit = 1 << 20
	manifestLimit = 64 << 20
)

// errRunFileTooLarge is a file a listing child wrote that is larger than
// this package reads of it.
var errRunFileTooLarge = errors.New("the file is larger than Varve reads")

// readRunFile reads the regular file at the slash-separated name in root,
// of at most limit bytes. Each component is opened without following a
// symbolic link or junction, and the file without waiting on a named pipe
// (localfs.OpenMember), so that a file a child replaced with a link or a
// pipe is refused instead of read or waited on. A missing file is
// fs.ErrNotExist; a link, anything but a regular file or a file over limit
// is another error, as a file that cannot be read is.
func readRunFile(root *os.Root, name string, limit int64) ([]byte, error) {
	ctx := context.Background()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	for {
		component, rest, nested := strings.Cut(name, "/")
		if !nested {
			break
		}
		next, err := localfs.OpenMemberDirectory(ctx, dir, component)
		if err != nil {
			return nil, err
		}
		_ = dir.Close()
		dir, name = next, rest
	}

	file, err := localfs.OpenMember(ctx, dir, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > limit {
		return nil, fmt.Errorf("%s: %w", name, errRunFileTooLarge)
	}
	return content, nil
}

// readFileAt is readRunFile of the file name in the folder at directory.
func readFileAt(directory, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return readRunFile(root, name, limit)
}
