// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/wire"
)

// newInventoryUse is inventory use over updateStorage: the inventory read
// first names its storage, whose patch then names the inventory.
func (a *app) newInventoryUse() *cobra.Command {
	command := &cobra.Command{
		Use:   "use INVENTORY",
		Short: "Put an inventory in use for its storage",
		Args:  operands([]string{"INVENTORY"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		id, err := inventoryOperand(args[0])
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			read, err := s.client.GetInventoryWithResponse(ctx, id, nil)
			if err != nil {
				return err
			}
			inventory, err := answered(read.JSON200, read.Status())
			if err != nil {
				return err
			}

			patch := apiv1.StoragePatch{InventoryID: wire.Of(id)}
			response, err := s.client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, inventory.StorageID, nil, patch)
			if err != nil {
				return err
			}
			updated, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}

			writer := command.OutOrStdout()
			switch a.format {
			case formatJSON:
				return writeJSON(writer, response.Body)
			case formatTSV:
				return writeOneTSV(a, writer, storageColumns(ctx, s), *updated)
			default:
				label := s.rooted(ctx, *updated).label()
				if _, err := fmt.Fprintf(writer, "Using %s for %s\n", id, printable(label)); err != nil {
					return err
				}
				return writeFields(writer, inventoryUseFields(updated.InventoryUse))
			}
		})
	}

	return command
}

func (a *app) newInventoryCancel() *cobra.Command {
	command := &cobra.Command{
		Use:   "cancel INVENTORY",
		Short: "Stop a listing, an import or an analysis",
		Args:  operands([]string{"INVENTORY"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		id, err := inventoryOperand(args[0])
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			response, err := s.client.CancelInventoryWithResponse(ctx, id)
			if err != nil {
				return err
			}
			canceled, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			stdout := command.OutOrStdout()
			inventory := canceled.Inventory
			switch a.format {
			case formatTSV:
				return s.writeInventoryListRow(ctx, stdout, inventory)
			case formatJSON:
				return writeJSON(stdout, response.Body)
			}

			receipt := inventory.ID + " is not active; nothing changed"
			analysis := inventory.Analysis
			switch {
			case canceled.Changed && inventory.Status == apiv1.InventoryStatusCompleted && analysis != nil:
				receipt = "Requested stop of the analysis of " + inventory.ID
			case canceled.Changed:
				receipt = "Requested stop of " + inventory.ID
			case inventory.Status == apiv1.InventoryStatusCanceling:
				receipt = inventory.ID + " is stopping already; nothing changed"
			case analysis != nil && analysis.Status == apiv1.InventoryStatusCanceling:
				receipt = "the analysis of " + inventory.ID + " is stopping already; nothing changed"
			}
			if _, err := fmt.Fprintln(stdout, receipt); err != nil {
				return err
			}
			if err := s.writeInventoryLine(ctx, stdout, nil, inventory); err != nil {
				return err
			}

			if err := s.writeInventory(ctx, stdout, nil, inventory); err != nil {
				return err
			}
			if s.endpoint == "" && !canceled.Changed && analysis == nil && inventory.InUse && strings.HasPrefix(inventory.StorageID, string(extid.Bucket)+"_") {
				a.note(command, "this command cannot see an analysis that a running server makes", step{"to stop one", a.commandLine(programName+" inventory cancel", inventory.ID, "--endpoint", "URL")})
			}
			return nil
		})
	}

	return command
}
