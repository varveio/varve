// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package testtemp

import "testing"

// SkipOpenFolderRename leaves rename errors to the caller.
func SkipOpenFolderRename(t *testing.T, err error) {}
