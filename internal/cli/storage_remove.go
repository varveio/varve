// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

func (a *app) newStorageRemove() *cobra.Command {
	var force bool
	command := &cobra.Command{
		Use:   "remove STORAGE",
		Short: "Remove a Filesystem or Bucket from the record",
		Args:  operands([]string{"STORAGE"}, 0, false),
	}
	operationCommand(command)
	setFormats(command, oneThingFormats)
	command.Flags().BoolVar(&force, "force", false, "Remove it with its registered paths and inventories")

	command.RunE = func(command *cobra.Command, args []string) error {
		storage, err := parseOperand(a.host, operandStorage, args[0])
		if err != nil {
			return err
		}

		// The operation refuses a storage that is not empty unless force is
		// sent, and force is sent only when --force was typed and not turned
		// off: there is no other confirmation.
		params := apiv1.RemoveStorageParams{}
		if force {
			params.Force = &force
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			storage, err := s.storageName(ctx, storage)
			if err != nil {
				return err
			}
			response, err := s.client.RemoveStorageWithResponse(ctx, storage, &params)
			if err != nil {
				return err
			}
			removal, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			return writeRemoval(command.OutOrStdout(), s.rooted(ctx, removal.Storage).label(), *removal)
		})
	}

	return command
}

// writeRemoval writes what storage remove did: the storage removed, then
// what went with it and what was left, each indented, left out when there
// is none.
func writeRemoval(writer io.Writer, label string, removal apiv1.StorageRemoval) error {
	lines := []string{fmt.Sprintf("Removed %s %s", storageKindWord(removal.Storage.Kind), printable(label))}
	if removal.PathCount > 0 {
		lines = append(lines, "  "+plural(removal.PathCount, "registered path"))
	}
	if removal.InventoryCount > 0 {
		lines = append(lines, "  "+inventories(removal.InventoryCount))
	}
	for _, location := range removal.ExternalInventoryLocations {
		lines = append(lines, "  left where it is: "+printable(location))
	}
	if removal.MarkerPath != nil {
		lines = append(lines,
			"  marker left at: "+printable(*removal.MarkerPath),
			"  remove that file before adding the disk again",
		)
	}

	for _, line := range lines {
		if _, err := fmt.Fprintln(writer, line); err != nil {
			return err
		}
	}
	return nil
}

func inventories(count int64) string {
	if count == 1 {
		return "1 inventory"
	}

	return FormatCount(count) + " inventories"
}

func (a *app) newStorageWriteMarker() *cobra.Command {
	var force bool
	command := &cobra.Command{
		Use:   "write-marker STORAGE",
		Short: "Write the file that lets a disk be recognized wherever it is mounted",
		Args:  operands([]string{"STORAGE"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	command.Flags().BoolVar(&force, "force", false, "Write it although the Filesystem requires one and the disk has none")

	command.RunE = func(command *cobra.Command, args []string) error {
		storage, err := parseOperand(a.host, operandStorage, args[0])
		if err != nil {
			return err
		}
		body := apiv1.WriteMarkerRequest{}
		if force {
			body.Force = &force
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			storage, err := s.storageName(ctx, storage)
			if err != nil {
				return err
			}
			response, err := s.client.WriteStorageMarkerWithResponse(ctx, storage, body)
			if err != nil {
				return err
			}
			result, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), storageColumns(ctx, s), result.Storage)
			}
			return writeMarkerOutcome(s, &result.Marker)
		})
	}

	return command
}
