// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"fmt"
	"strings"

	"github.com/rogpeppe/go-internal/testscript"
)

// allocatedSize is the script command "allocated [-pattern] PATH", which
// prints the space on disk of PATH and everything under it, folders
// included and each hard-linked file once, as the system reports it: du
// on Linux and macOS, and on Windows the allocation size of each entry,
// read through a handle. It prints the number of bytes, or with -pattern
// the size as varve du prints one, escaped to stand in a pattern:
// `8\.0 KiB`, `0 B`.
func allocatedSize(ts *testscript.TestScript, neg bool, args []string) {
	pattern := len(args) == 2 && args[0] == "-pattern"
	if neg || len(args) != 1 && !pattern {
		ts.Fatalf("usage: allocated [-pattern] PATH")
	}
	path := args[len(args)-1]

	bytes, err := measureAllocation(ts, path)
	if err != nil {
		ts.Fatalf("allocated %q: %v", path, err)
	}
	if pattern {
		fmt.Fprintln(ts.Stdout(), sizePattern(bytes))
		return
	}
	fmt.Fprintln(ts.Stdout(), bytes)
}

// sizePattern writes bytes as varve du prints a size, as a pattern: under
// 1 KiB in bytes, then in KiB or MiB with one decimal.
func sizePattern(bytes int64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}

	n, unit := float64(bytes)/1024, "KiB"
	if n >= 1023.95 {
		n, unit = n/1024, "MiB"
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", n, unit), ".", `\.`, 1)
}
