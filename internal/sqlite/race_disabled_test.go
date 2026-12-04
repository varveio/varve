// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !race

package sqlite

// Keep limit coverage enabled in ordinary test runs.
const raceEnabled = false
