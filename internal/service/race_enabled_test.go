// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build race

package service

// A randomized sequence costs several times as much under the race
// detector, so those tests run fewer of them.
const raceEnabled = true
