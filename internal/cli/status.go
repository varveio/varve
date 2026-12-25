// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storagepath"
)

func (a *app) newStatus() *cobra.Command {
	command := &cobra.Command{
		Use:   "status",
		Short: "Show which record this is and where this folder is in it",
		Args:  operands(nil, 0, false),
	}
	operationCommand(command)
	setFormats(command, oneThingFormats)

	var examples statusExamples
	wordFlag(command, &examples.include, "include", "conventions", []string{"conventions"}, "Show placement examples")
	stringFlag(command, &examples.under, "under", "", "TARGET", "Limit placement examples to a find scope")
	arrayFlag(command, &examples.tags, "tag", "", formKeyValue, "Filter examples by effective tag as in find")

	command.RunE = func(command *cobra.Command, _ []string) error {
		if examples.under != "" {
			typed, err := a.readTarget(examples.under)
			if err != nil {
				return err
			}
			examples.scope = &typed
		}

		here, err := a.readHere()
		if err != nil {
			return err
		}
		return a.run(command, readRecord, readLimit, func(ctx context.Context, s *session) error {
			return examples.read(ctx, s, here)
		})
	}

	return command
}

// statusExamples holds the placement examples the command was asked to read.
type statusExamples struct {
	include string
	under   string
	scope   *typedTarget
	tags    []string
}

func (e statusExamples) read(ctx context.Context, s *session, here typedTarget) error {
	params := &apiv1.GetRecordParams{View: new(apiv1.RecordViewStatus)}
	if e.include != "" {
		params.Include = new(apiv1.GetRecordParamsInclude(e.include))
	}
	if e.scope != nil {
		under, err := s.recordScope(ctx, *e.scope)
		if err != nil {
			return err
		}
		params.Under = &under
	}
	if len(e.tags) > 0 {
		params.Tag = &e.tags
	}

	location, err := s.statusLocation(ctx, here)
	if err != nil {
		return err
	}
	params.Location = &location
	response, err := s.client.GetRecordWithResponse(ctx, params)
	if err != nil {
		return err
	}
	record, err := answered(response.JSON200, response.Status())
	if err != nil {
		return err
	}
	if s.app.format == formatJSON {
		return writeJSON(s.command.OutOrStdout(), response.Body)
	}

	where := "not in a recorded Filesystem"
	if status := record.Status; status != nil {
		switch {
		case status.Here.Target != nil:
			where = statusPlaceAddress(*status.Here.Target, status.Here.StorageSlug, status.Here.Address)
		case s.endpoint == "" && status.Here.State == apiv1.RecordStatusHereStateUnavailable && status.Counts.FilesystemCount > 0:
			where = "placement unavailable"
		}
	}
	return s.writeStatus(record, where)
}

func (s *session) statusLocation(ctx context.Context, typed typedTarget) (apiv1.RecordLocation, error) {
	var answer apiv1.RecordLocation
	var place location
	named, err := s.namedMachine(ctx)
	if err != nil {
		return answer, err
	}
	if typed.form == formLocal && named == nil {
		place, err = s.pathByMarker(ctx, typed.local)
	} else {
		place, err = s.locate(ctx, typed)
	}
	if err == nil && place.here {
		// A path that no Filesystem holds stays a path on its machine.
		placed, placeErr := s.place(ctx, place)
		switch {
		case placeErr == nil:
			place = placed
		case !isCode(placeErr, apierr.CodeStorageNotFound):
			return answer, placeErr
		}
	}
	if isCode(err, apierr.CodeStorageNotFound) {
		unplaced := apiv1.RecordLocation2UnplacedOutsideRecordedFilesystem
		if typed.form == formLocal && s.endpoint == "" {
			path := storagepath.NativeMachinePath(typed.local)
			if storagepath.ValidMachinePath(path) {
				err = answer.FromRecordLocation3(apiv1.RecordLocation3{ID: apiv1.RecordLocation3IDMinus, Path: path})
				return answer, err
			}
			unplaced = apiv1.RecordLocation2UnplacedUnavailable
		}
		err = answer.FromRecordLocation2(apiv1.RecordLocation2{Unplaced: unplaced})
		return answer, err
	}
	if err != nil {
		return answer, err
	}
	if place.storage != nil {
		s.learnOwnMachine(ctx)
		path, err := s.diskSpelling(ctx, place)
		if err != nil {
			return answer, err
		}
		err = answer.FromStoragePath(apiv1.StoragePath{StorageID: place.storage.ID, Path: path})
		return answer, err
	}
	if place.machinePath == "" {
		err = answer.FromRecordLocation2(apiv1.RecordLocation2{Unplaced: apiv1.RecordLocation2UnplacedUnavailable})
		return answer, err
	}
	path := place.machineScopePath()
	err = answer.FromMachineScope(apiv1.MachineScope{ID: place.machine.ID, Path: &path})

	return answer, err
}

// recordScope resolves a TARGET to the exact identities the status view
// takes: a storage's ID and a path inside it, or a machine's ID and an
// absolute path on it, as find scopes a query. The server is sent no TARGET.
func (s *session) recordScope(ctx context.Context, typed typedTarget) (apiv1.RecordScope, error) {
	var scope apiv1.RecordScope
	named, err := s.namedMachine(ctx)
	if err != nil {
		return scope, err
	}
	if named == nil && ((typed.form == formLocal && s.endpoint == "") || (typed.form == formURI && typed.scheme == "file")) {
		// The mount report identifies the own machine without another getRecord.
		response, err := s.client.ListMachineMountsWithResponse(ctx, "-", nil)
		if err != nil {
			return scope, err
		}
		report, err := answered(response.JSON200, response.Status())
		if err != nil {
			return scope, err
		}
		if report.MachineID == nil {
			return scope, s.notInFilesystem(ctx, typed.local, true)
		}
		path := storagepath.NativeMachinePath(typed.local)
		err = scope.FromMachineScope(apiv1.MachineScope{ID: *report.MachineID, Path: &path})
		return scope, err
	}

	resolved, err := s.resolveScope(ctx, typed, s.learnOwnMachine)
	if err != nil {
		return scope, err
	}
	if at := resolved.at; at.storage != nil {
		err = scope.FromStoragePath(apiv1.StoragePath{StorageID: at.storage.ID, Path: resolved.path})
		return scope, err
	}

	machine := apiv1.MachineScope{ID: resolved.at.machine.ID}
	if resolved.path != "" {
		machine.Path = &resolved.path
	}
	err = scope.FromMachineScope(machine)

	return scope, err
}

// writeFirstCommand writes what a record with no machine runs first, the
// command with the flags that chose this run's connection, as a step has
// them. A connection that no command can carry has no such line.
func (a *app) writeFirstCommand(command *cobra.Command, out io.Writer) error {
	mounts := a.connected(command, []step{{text: programName + " machine mounts"}})[0].text
	if mounts == untypable {
		return nil
	}

	_, err := fmt.Fprintf(out, "To see this machine's disks, run %s.\n", mounts)
	return err
}
