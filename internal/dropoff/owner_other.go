// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package dropoff

import "github.com/varveio/varve/internal/localfs"

func checkFolderOwner(*localfs.Folder) error { return nil }
