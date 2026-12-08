// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

// newInventoryRemove is inventory remove over deleteInventory. It asks for
// no confirmation and has no --force: the contract gives it neither, and
// the operation itself refuses the inventory in use (INVENTORY_IN_USE)
// and one being listed (INVENTORY_ACTIVE).
func (a *app) newInventoryRemove() *cobra.Command {
	command := &cobra.Command{
		Use:   "remove INVENTORY",
		Short: "Delete an inventory",
		Args:  operands([]string{"INVENTORY"}, 0, false),
	}
	operationCommand(command)
	setFormats(command, oneThingFormats)

	command.RunE = func(command *cobra.Command, args []string) error {
		id, err := inventoryOperand(args[0])
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			response, err := s.client.DeleteInventoryWithResponse(ctx, id)
			if err != nil {
				return err
			}
			removed, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}

			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			return writeInventoryRemoved(ctx, s, *removed)
		})
	}

	return command
}

// writeInventoryRemoved writes "Removed inventory ID of SLUG", and for an
// external inventory, whose listing Varve never deletes, where it was left.
func writeInventoryRemoved(ctx context.Context, s *session, removed apiv1.Inventory) error {
	stdout := s.command.OutOrStdout()
	if _, err := fmt.Fprintf(stdout, "Removed inventory %s of %s\n", removed.ID, printable(s.storageLabel(ctx, removed.StorageID))); err != nil {
		return err
	}
	if removed.Ownership != apiv1.InventoryOwnershipExternal || removed.Location == nil {
		return nil
	}

	_, err := fmt.Fprintf(stdout, "  left where it is: %s\n", printable(*removed.Location))
	return err
}
