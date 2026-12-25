// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

// Limits exposes the unexported limits struct for external tests.
type Limits = limits

// ContractLimits returns the default production limits.
func ContractLimits() Limits { return contractLimits }

// WaitCleanups waits for background cleanups started by requests to finish.
func WaitCleanups(drops *DropOffs) { drops.cleanups.Wait() }

// NewLimited constructs DropOffs with custom limits for tests.
func NewLimited(options Options, is Limits) *DropOffs { return newLimited(options, is) }
