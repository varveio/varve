// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package acceptance

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rogpeppe/go-internal/testscript"
)

// allocationTool is the program that allocated needs, which the preflight
// adds to what a scenario that uses it requires.
const allocationTool = "sh"

// measureAllocation asks du, through du-total.sh, which tells GNU du from
// the BSD du of macOS.
func measureAllocation(ts *testscript.TestScript, path string) (int64, error) {
	if err := ts.Exec("sh", filepath.Join(ts.Getenv(helpersVariable), "du-total.sh"), ts.MkAbs(path)); err != nil {
		return 0, err
	}

	return strconv.ParseInt(strings.TrimSpace(ts.ReadFile("stdout")), 10, 64)
}
