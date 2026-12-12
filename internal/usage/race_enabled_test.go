// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build race

package usage

// sync.Pool drops items at random in race builds, so reuse tests skip.
const raceEnabled = true
