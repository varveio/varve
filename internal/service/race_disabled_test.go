// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !race

package service

// Randomized sequences run in full in ordinary builds.
const raceEnabled = false
