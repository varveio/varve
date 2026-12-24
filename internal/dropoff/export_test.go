// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

import "time"

// Limits are the limits a test shrinks; ContractLimits are those served.
type Limits struct {
	OpenOfStorage, Open, Files, Receiving, Committing, Step int
	HeldBytes                                               int64
	Life, LockWait                                          time.Duration
}

func ContractLimits() Limits {
	is := contractLimits
	return Limits{OpenOfStorage: is.openOfStorage, Open: is.open, Files: is.files, Receiving: is.receiving, Committing: is.committing,
		HeldBytes: is.heldBytes, Step: is.step, Life: is.life, LockWait: is.lockWait}
}

// WaitCleanups returns once no cleanup that a request started runs, so that
// a test sees what it did.
func WaitCleanups(drops *DropOffs) { drops.cleanups.Wait() }

// NewLimited is New with limits, for a test.
func NewLimited(options Options, is Limits) *DropOffs {
	return newLimited(options, limits{openOfStorage: is.OpenOfStorage, open: is.Open, files: is.Files, receiving: is.Receiving, committing: is.Committing,
		heldBytes: is.HeldBytes, step: is.Step, life: is.Life, lockWait: is.LockWait})
}
