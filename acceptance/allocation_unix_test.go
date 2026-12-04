// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package acceptance

import (
	"path/filepath"

	"github.com/rogpeppe/go-internal/testscript"
)

func measureAllocation(ts *testscript.TestScript, path string) error {
	return ts.Exec("sh", filepath.Join(ts.Getenv(helpersVariable), "du-total.sh"), ts.MkAbs(path))
}
