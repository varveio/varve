// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package main

import "testing"

// skipUnixSocket lets a test of serve's Unix socket run: serve listens on
// one outside Windows.
func skipUnixSocket(*testing.T) {}
