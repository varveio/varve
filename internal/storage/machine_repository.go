// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// MachineRepository stores machines and the record's own machine.
type MachineRepository interface {
	// GetRecordMachine returns the record's own machine, or nil.
	GetRecordMachine(context.Context) (*MachineRecord, error)
	ListMachines(context.Context) ([]MachineRecord, error)
	GetMachineByID(context.Context, extid.Payload) (MachineRecord, error)

	// UpdateMachine applies a checked update to one machine in one
	// transaction, the rewrite of varve.machine_slug a new slug brings
	// included. A machine the record does not hold is
	// ErrMachineNotFound; a slug in use is *SlugConflictError.
	UpdateMachine(context.Context, extid.Payload, MachineUpdate, time.Time) (MachineRecord, error)

	// AddMachine adds record, never the record's own machine, or finds the one
	// with record.Name, in one write transaction. For one found it returns
	// compare's error, or that machine and false. A name a Filesystem or a Bucket
	// holds is *SlugConflictError. compare may run more than once on transaction
	// retry and must be safe to rerun.
	AddMachine(ctx context.Context, record MachineRecord, compare func(recorded MachineRecord) error) (MachineRecord, bool, error)

	// UpdateRecordMachine is UpdateMachine on the record's own machine,
	// created first as own when the record has none, in the same
	// transaction.
	UpdateRecordMachine(context.Context, OwnMachine, MachineUpdate, time.Time) (MachineRecord, error)
}

// MachineRecord is the adapter-neutral persisted machine.
type MachineRecord struct {
	ID              extid.Payload
	Name            string
	Slug            *string
	Description     *string
	Tags            map[string]string
	FilesystemCount int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}
