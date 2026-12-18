// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build race

package service

// A randomized sequence costs several times as much under the race
// detector and gives it no more to find, so those tests run fewer.
const raceEnabled = true
