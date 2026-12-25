// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mountreport"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// recordMachineParam is the one value of {machine}, on listMachineMounts
// alone, that names the record's own machine whether or not it exists
// (correction 1, pull request 299). It can be neither a slug nor an ID.
const recordMachineParam = "-"

// ListMachines answers the machines of the record in slug order, read in
// one statement.
func (ops *operations) ListMachines(ctx context.Context, request apiv1.ListMachinesRequestObject) (apiv1.ListMachinesResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	limit, err := storagePageLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	after, err := machineList(limit).after(request.Params.Cursor)
	if err != nil {
		return nil, err
	}

	records, err := ops.backend.Store.ListMachines(ctx)
	if err != nil {
		return nil, machineError(err, "")
	}

	return apiv1.ListMachines200JSONResponse(machinePage(records, after, limit)), nil
}

// GetMachine answers one machine, named by its ID or its slug.
func (ops *operations) GetMachine(ctx context.Context, request apiv1.GetMachineRequestObject) (apiv1.GetMachineResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	machine, err := ops.resolveMachine(ctx, request.Machine)
	if err != nil {
		return nil, err
	}

	return apiv1.GetMachine200JSONResponse(machineFromRecord(machine)), nil
}

// AddMachine adds a machine the server does not run on, or answers the
// one recorded with the request's slug. It reads no disk, and never makes
// the machine the record's own.
func (ops *operations) AddMachine(ctx context.Context, request apiv1.AddMachineRequestObject) (apiv1.AddMachineResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a machine to add is required", nil)
	}
	machine := storage.NewMachine{Slug: request.Body.Slug, Description: request.Body.Description}
	if request.Body.Tags != nil {
		machine.Tags = *request.Body.Tags
	}

	record, created, err := ops.backend.Service.AddMachine(ctx, machine)
	if err != nil {
		return nil, machineError(err, "")
	}

	result := apiv1.CreateMachineResult{Machine: machineFromRecord(record), Created: created}
	if created {
		return apiv1.AddMachine201JSONResponse(result), nil
	}
	return apiv1.AddMachine200JSONResponse(result), nil
}

// UpdateMachine applies a machine's patch whole in one transaction.
func (ops *operations) UpdateMachine(ctx context.Context, request apiv1.UpdateMachineRequestObject) (apiv1.UpdateMachineResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	update, err := machineUpdate(request.Body)
	if err != nil {
		return nil, err
	}
	machine, err := ops.resolveMachine(ctx, request.Machine)
	if err != nil {
		return nil, err
	}

	updated, err := ops.backend.Service.UpdateMachine(ctx, machine.ID, update)
	if err != nil {
		return nil, machineError(err, request.Machine)
	}

	return apiv1.UpdateMachine200JSONResponse(machineFromRecord(updated)), nil
}

// ListMachineMounts reports the mount table of the server's machine, each
// mount the mountreport package lists. It reads the table and the record
// and writes nothing; with "-" on a record that has no machine it reports with
// machine_id null and creates none.
func (ops *operations) ListMachineMounts(ctx context.Context, request apiv1.ListMachineMountsRequestObject) (apiv1.ListMachineMountsResponseObject, error) {
	if !ops.servesStorage() || ops.backend.Mounts == nil {
		return nil, errNotImplemented
	}
	own, err := ops.ownMachine(ctx, request.Machine)
	if err != nil {
		return nil, err
	}

	entries, err := ops.backend.Mounts(ctx)
	if errors.Is(err, errors.ErrUnsupported) {
		return nil, mountsUnsupported(err)
	}
	if err != nil {
		return nil, machineError(err, request.Machine)
	}
	places, err := ops.ownFilesystemPlaces(ctx, own)
	if err != nil {
		return nil, err
	}
	all := request.Params.All != nil && *request.Params.All
	listed, err := mountreport.Mounts(entries, places, storagepath.NativeWindows, all)
	if err != nil {
		return nil, err
	}
	report := apiv1.ListMachineMounts200JSONResponse{Mounts: listed}
	if own != nil {
		id := machineID(*own)
		report.MachineID = &id
	}

	return report, nil
}

// CheckMachineFilesystemMarkers reports which Filesystems of the server's
// machine that require their marker cannot be reached. It reads the mount
// table and the markers and writes nothing.
func (ops *operations) CheckMachineFilesystemMarkers(ctx context.Context, request apiv1.CheckMachineFilesystemMarkersRequestObject) (apiv1.CheckMachineFilesystemMarkersResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	machine, err := ops.resolveMachine(ctx, request.Machine)
	if err != nil {
		return nil, err
	}
	if err := ops.requireOwnMachine(ctx, machine); err != nil {
		return nil, err
	}

	report, err := ops.backend.Service.MachineMarkers(ctx)
	if err != nil {
		return nil, machineError(err, request.Machine)
	}
	check, err := filesystemMarkerCheck(machineID(machine), report)
	if err != nil {
		return nil, err
	}

	return apiv1.CheckMachineFilesystemMarkers200JSONResponse(check), nil
}

// resolveMachine reads the machine a route names by its mch_ ID or its
// slug; none is MACHINE_NOT_FOUND.
func (ops *operations) resolveMachine(ctx context.Context, param string) (storage.MachineRecord, error) {
	var machine storage.MachineRecord
	var err error
	if id, parseErr := extid.ParseMachineID(param); parseErr == nil {
		machine, err = ops.backend.Store.GetMachineByID(ctx, id.Payload)
	} else {
		machine, err = ops.backend.Store.GetMachineBySlug(ctx, param)
	}
	if err != nil {
		return storage.MachineRecord{}, machineError(err, param)
	}

	return machine, nil
}

// ownMachine is the record's own machine as listMachineMounts' {machine}
// names it: "-" is the record's own, nil when it has none; any other value
// must name a machine and that machine must be the server's.
func (ops *operations) ownMachine(ctx context.Context, param string) (*storage.MachineRecord, error) {
	if param == recordMachineParam {
		own, err := ops.backend.Store.GetRecordMachine(ctx)
		if err != nil {
			return nil, machineError(err, param)
		}
		return own, nil
	}

	machine, err := ops.resolveMachine(ctx, param)
	if err != nil {
		return nil, err
	}
	if err := ops.requireOwnMachine(ctx, machine); err != nil {
		return nil, err
	}

	return &machine, nil
}

// requireOwnMachine refuses a machine that is not the record's own, the
// one whose disks the server reads, with ON_OTHER_MACHINE.
func (ops *operations) requireOwnMachine(ctx context.Context, machine storage.MachineRecord) error {
	own, err := ops.backend.Store.GetRecordMachine(ctx)
	if err != nil {
		return machineError(err, "")
	}
	if own == nil || own.ID != machine.ID {
		return onOtherMachine(machineID(machine))
	}

	return nil
}

// ownFilesystemPlaces maps the place of each Filesystem of the machine own
// to its ID; a record with no machine has none.
func (ops *operations) ownFilesystemPlaces(ctx context.Context, own *storage.MachineRecord) (map[string]apiv1.StorageID, error) {
	places := map[string]apiv1.StorageID{}
	if own == nil {
		return places, nil
	}

	filesystems, err := ops.backend.Store.ListFilesystems(ctx)
	if err != nil {
		return nil, machineError(err, "")
	}
	for _, filesystem := range filesystems {
		if filesystem.Machine.ID != own.ID {
			continue
		}
		id := extid.ID{Type: extid.Filesystem, Payload: filesystem.ID}.String()
		path, err := checkedPath(id, filesystem.CurrentLocator)
		if err != nil {
			return nil, err
		}
		places[storagepath.MountKey(path, storagepath.NativeWindows)] = id
	}

	return places, nil
}
