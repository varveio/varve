// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package winhandle holds the raw Win32 handle plumbing other packages share
// on Windows: the final path of an open handle and its volume GUID name.
// Its code is in _windows.go files; on other systems the package is empty.
package winhandle
